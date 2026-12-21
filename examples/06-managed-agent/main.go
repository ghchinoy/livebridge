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
	"encoding/json"
	"log"
	"log/slog"
	"net/http"
	"os"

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

	model := envOr("GEMINI_LIVE_MODEL", livebridge.DefaultModel)
	voice := envOr("GEMINI_VOICE", "Aoede")
	agent := envOr("GEMINI_MANAGED_AGENT", managedagent.DefaultAgent)

	guard, err := auth.NewServerGuardFromEnv(auth.ServerGuardConfig{
		MaxConcurrentSessions:      defaultMaxConcurrentSessions,
		RequireTicketSecretWithIAP: true,
	})
	if err != nil {
		log.Fatal(err)
	}
	addr, err := guard.ResolveBindAddr(envOr("PORT", "8086"))
	if err != nil {
		log.Fatal(err)
	}

	guard.PrintStartupNotice(os.Stderr, "Managed Agent Voice", addr)
	slog.Info("Managed Agent Voice listening",
		"addr", addr,
		"auth", guard.Mode(),
		"model", model,
		"voice", voice,
		"agent", agent,
	)

	srv := livebridge.NewHTTPServer(addr, newMux(clients, runner, model, voice, agent, guard))
	log.Fatal(srv.ListenAndServe())
}

func newMux(
	connector livebridge.Connector,
	runner managedagent.Runner,
	model, voice, agent string,
	guard *auth.ServerGuard,
) http.Handler {
	artifacts := managedagent.NewArtifactStore(managedagent.DefaultMaxArtifacts)
	if guard == nil {
		guard = auth.NewServerGuard(auth.ServerGuardConfig{
			MaxConcurrentSessions: defaultMaxConcurrentSessions,
		})
	}

	indexHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})

	mux := http.NewServeMux()
	guard.MountAuthRoutes(mux)
	mux.Handle("GET /{$}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if guard.Bootstrap() != nil && r.URL.Query().Has(auth.DefaultBootstrapQueryParam) {
			guard.Bootstrap().Middleware(indexHandler).ServeHTTP(w, r)
			return
		}
		indexHandler.ServeHTTP(w, r)
	}))
	mux.Handle("GET /livebridge.js", browser.Handler())
	mux.HandleFunc("GET /api/auth-config", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ticketAuth": guard.Tickets() != nil,
			"mode":       guard.Mode(),
		})
	})
	mux.Handle("GET /api/artifacts/{id}", guard.ProtectHTTP(artifacts.Handler()))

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
	mux.Handle("GET /ws/live", guard.ProtectWS(wsHandler))

	return guard.GuardMux(mux)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
