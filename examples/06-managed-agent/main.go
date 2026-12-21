// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Command managed-agent-voice demonstrates wiring a stateful per-session
// managedagent.Coordinator into livebridge.NewFixedHandler via
// managedagent.NewSessionSetup — with isolated per-session AlertBus alerts,
// pre-connect tool declarations, aligned tool timeouts, and automatic teardown.
package main

import (
	"context"
	_ "embed"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/browser"
	"github.com/ghchinoy/livebridge/managedagent"
)

//go:embed index.html
var indexHTML []byte

const (
	defaultMaxConcurrentSessions = 16

	assistantPersona = `You are a voice assistant backed by an isolated Gemini Managed Agent Linux sandbox.
- Answer quick questions directly.
- For coding, data analysis, or chart generation, call delegate_sandbox_task.
- Keep spoken summaries concise and natural.`
)

type authConfig struct {
	Authenticator   auth.Authenticator
	WSAuthenticator auth.Authenticator
	Bootstrap       *auth.LoopbackBootstrap
	Tickets         *auth.TicketStore
	HostGuard       *auth.HostGuard
	RateLimiter     *auth.IPRateLimiter
	SessionCap      *auth.SessionCap
	Mode            string
}

func main() {
	ctx := context.Background()
	clients, err := livebridge.NewClientPoolFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	runner, err := managedagent.NewGenAIRunnerFromEnv(ctx)
	if err != nil {
		log.Fatal(err)
	}

	port := envOr("PORT", "8086")
	model := envOr("GEMINI_LIVE_MODEL", livebridge.DefaultModel)
	voice := envOr("GEMINI_VOICE", "Aoede")
	agent := envOr("GEMINI_MANAGED_AGENT", managedagent.DefaultAgent)

	addr := resolveBindAddr(port)
	authCfg, err := newAuthConfigFromEnv()
	if err != nil {
		log.Fatal(err)
	}

	slog.Info("Managed Agent Voice listening",
		"addr", addr,
		"auth", authCfg.Mode,
		"model", model,
		"voice", voice,
		"agent", agent,
	)
	if authCfg.Bootstrap != nil {
		// Print the single-use startup URL directly to stderr for the local
		// operator; never emit bootstrap tokens to shared structured logs.
		_, _ = fmt.Fprintf(os.Stderr, "Open local UI: %s\n", authCfg.Bootstrap.BootstrapURL(localBaseURL(addr)))
	}

	srv := livebridge.NewHTTPServer(addr, newMux(clients, runner, model, voice, agent, authCfg))
	log.Fatal(srv.ListenAndServe())
}

func resolveBindAddr(port string) string {
	if addr := strings.TrimSpace(os.Getenv("LISTEN_ADDR")); addr != "" {
		return addr
	}
	return auth.LoopbackAddr(port)
}

func localBaseURL(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "http://127.0.0.1" + addr
	}
	return "http://" + addr
}

func newAuthConfigFromEnv() (authConfig, error) {
	hostGuard := auth.NewHostGuardFromEnv()
	sessionCap := auth.NewSessionCap(defaultMaxConcurrentSessions)

	if strings.TrimSpace(os.Getenv(auth.EnvIAPAudience)) != "" {
		iapAuth, err := auth.NewIAPAuthenticatorFromEnv()
		if err != nil {
			return authConfig{}, err
		}
		tickets := auth.NewTicketStore(auth.TicketConfig{
			Secret: []byte(os.Getenv("TICKET_HMAC_SECRET")),
		})
		rateLimiter := auth.NewIPRateLimiter(auth.RateLimitConfig{
			TrustProxyHeaders: true,
			TrustedProxyHops:  1,
		})
		return authConfig{
			Authenticator:   iapAuth,
			WSAuthenticator: auth.AnyAuthenticator(iapAuth, tickets),
			Tickets:         tickets,
			HostGuard:       hostGuard,
			RateLimiter:     rateLimiter,
			SessionCap:      sessionCap,
			Mode:            "iap",
		}, nil
	}

	bootstrap := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
	rateLimiter := auth.NewIPRateLimiter(auth.RateLimitConfig{})
	return authConfig{
		Authenticator:   bootstrap,
		WSAuthenticator: bootstrap,
		Bootstrap:       bootstrap,
		HostGuard:       hostGuard,
		RateLimiter:     rateLimiter,
		SessionCap:      sessionCap,
		Mode:            "loopback-bootstrap",
	}, nil
}

func newMux(
	connector livebridge.Connector,
	runner managedagent.Runner,
	model, voice, agent string,
	cfg authConfig,
) http.Handler {
	artifacts := managedagent.NewArtifactStore(managedagent.DefaultMaxArtifacts)

	hostGuard := cfg.HostGuard
	if hostGuard == nil {
		hostGuard = auth.NewHostGuardFromEnv()
	}
	rateLimiter := cfg.RateLimiter
	if rateLimiter == nil {
		rateLimiter = auth.NewIPRateLimiter(auth.RateLimitConfig{})
	}
	sessionCap := cfg.SessionCap
	if sessionCap == nil {
		sessionCap = auth.NewSessionCap(defaultMaxConcurrentSessions)
	}
	authenticator := cfg.Authenticator
	if authenticator == nil && cfg.Bootstrap != nil {
		authenticator = cfg.Bootstrap
	}
	wsAuthenticator := cfg.WSAuthenticator
	if wsAuthenticator == nil {
		wsAuthenticator = authenticator
	}

	indexHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})

	mux := http.NewServeMux()
	mux.Handle("GET /{$}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cfg.Bootstrap != nil && r.URL.Query().Has(auth.DefaultBootstrapQueryParam) {
			cfg.Bootstrap.Middleware(indexHandler).ServeHTTP(w, r)
			return
		}
		indexHandler.ServeHTTP(w, r)
	}))
	mux.Handle("GET /livebridge.js", browser.Handler())
	if cfg.Tickets != nil {
		mux.Handle("POST /api/ticket",
			rateLimiter.Middleware(auth.Middleware(authenticator, cfg.Tickets.IssueHandler(nil))),
		)
	}
	mux.Handle("GET /api/artifacts/{id}", auth.Middleware(authenticator, artifacts.Handler()))

	wsHandler := livebridge.NewFixedHandler(livebridge.FixedHandlerConfig{
		Connector: connector,
		Spec: livebridge.SessionSpec{
			Mode:                     livebridge.ModeAudio,
			Model:                    model,
			VoiceName:                voice,
			WelcomeMessage:           "Managed Agent Voice is online. Ask me to run code, analyze data, or plot a chart.",
			SystemInstruction:        assistantPersona,
			ProactiveAudio:           livebridge.Bool(true),
			ContextWindowCompression: livebridge.Bool(true),
		},
		SessionSetup: managedagent.NewSessionSetup(managedagent.CoordinatorConfig{
			Runner:        runner,
			Agent:         agent,
			ArtifactStore: artifacts,
			NonBlocking:   true,
		}),
	})
	mux.Handle("GET /ws/live",
		rateLimiter.Middleware(
			auth.Middleware(wsAuthenticator, sessionCap.Middleware(wsHandler)),
		),
	)

	return hostGuard.Middleware(mux)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
