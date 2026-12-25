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

// Command duplex-webrtc demonstrates Brokered Direct WebRTC with
// gemini-live-duplex-1 using github.com/ghchinoy/livebridge/interactions and
// the embedded /livebridge.js bundle — zero Node.js or bundler required.
package main

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/browser"
	"github.com/ghchinoy/livebridge/interactions"
	"google.golang.org/genai"
)

//go:embed index.html
var indexHTML []byte

var startTime = time.Now().UTC()

type serverConfig struct {
	Client                 *interactions.Client
	DefaultModel           string
	DefaultVoice           string
	AuthToken              string
	AllowSystemInstruction bool
	OriginPolicy           *livebridge.OriginPolicy
	HostGuard              *auth.HostGuard
	RateLimiter            *auth.IPRateLimiter
}

func main() {
	client, err := interactions.NewClientFromEnv()
	if err != nil {
		log.Fatal("GEMINI_API_KEY (or GOOGLE_API_KEY) is required for Live Interactions WebRTC (v1beta)")
	}

	addr := resolveListenAddr(os.Getenv("HOST"), os.Getenv("PORT"))
	authToken := strings.TrimSpace(os.Getenv("AUTH_TOKEN"))
	if err := validateBindSecurity(addr, authToken); err != nil {
		log.Fatal(err)
	}

	model := envOr("GEMINI_LIVE_MODEL", interactions.ModelDuplex)
	voice := envOr("GEMINI_VOICE", "Puck")
	allowSystemInstruction := parseBoolEnv("ALLOW_SYSTEM_INSTRUCTION")

	slog.Info("Duplex WebRTC listening",
		"url", "http://"+addr,
		"model", model,
		"voice", voice,
		"auth_enabled", authToken != "",
		"allow_system_instruction", allowSystemInstruction,
	)
	srv := livebridge.NewHTTPServer(addr, newMux(serverConfig{
		Client:                 client,
		DefaultModel:           model,
		DefaultVoice:           voice,
		AuthToken:              authToken,
		AllowSystemInstruction: allowSystemInstruction,
	}))
	log.Fatal(srv.ListenAndServe())
}

func resolveListenAddr(host, port string) string {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if h == "" {
		h = "127.0.0.1"
	}
	p := strings.TrimPrefix(strings.TrimSpace(port), ":")
	if p == "" {
		p = "8085"
	}
	return net.JoinHostPort(h, p)
}

func validateBindSecurity(addr, authToken string) error {
	host := livebridge.HostOnly(addr)
	if !livebridge.IsLoopbackHost(host) && strings.TrimSpace(authToken) == "" {
		return fmt.Errorf("AUTH_TOKEN is required when binding to non-loopback address %q", addr)
	}
	return nil
}

func newMux(cfg serverConfig) http.Handler {
	origins := cfg.OriginPolicy
	if origins == nil {
		origins = livebridge.NewOriginPolicyFromEnv()
	}
	hostGuard := cfg.HostGuard
	if hostGuard == nil {
		hostGuard = auth.NewHostGuardFromEnv()
	}
	rateLimiter := cfg.RateLimiter
	if rateLimiter == nil {
		rateLimiter = auth.NewIPRateLimiter(auth.RateLimitConfig{})
	}
	reg := buildDemoRegistry()

	webrtcHandler := interactions.NewWebRTCHandler(interactions.WebRTCHandlerConfig{
		Client:        cfg.Client,
		OriginPolicy:  origins,
		AllowedModels: interactions.DefaultAllowedModels(),
		Defaults: livebridge.SessionSpec{
			Mode:               livebridge.ModeAudio,
			Model:              cfg.DefaultModel,
			VoiceName:          cfg.DefaultVoice,
			LanguageCode:       "en-US",
			WelcomeMessage:     "Hi! Full-duplex WebRTC is connected. Ask me the server time or have me jot a note.",
			SystemInstruction:  "You are a concise, natural full-duplex voice collaborator. Use get_server_time for live server clock questions and add_note to save scratchpad notes.",
			EnableGoogleSearch: livebridge.Bool(true),
		},
		Duplex: interactions.DuplexOptions{
			BackchannelLevel:  interactions.LevelLow,
			InterruptionLevel: interactions.LevelLow,
			EnableVisualHUD:   true,
			GreetFirst:        cfg.DefaultModel != interactions.ModelDuplex,
		},
		ClientOverridePolicy: livebridge.ClientOverridePolicy{
			AllowVoiceAndLanguage:  true,
			AllowSystemInstruction: cfg.AllowSystemInstruction,
			AllowGoogleSearch:      true,
			AllowThinking:          true,
		},
		ClientDuplexPolicy: interactions.ClientDuplexPolicy{
			AllowBackchannel:     true,
			AllowInterruption:    true,
			AllowSilentSeedInput: true,
			AllowVisualHUD:       true,
			AllowGreetFirst:      true,
		},
		Registry:       reg,
		AllowPageTools: true,
		PageToolPolicy: livebridge.PageToolPolicy{
			AllowedNames: map[string]bool{
				"add_note": true,
			},
		},
	})

	duplexHandler := requireOrigin(origins, webrtcHandler)
	if token := strings.TrimSpace(cfg.AuthToken); token != "" {
		duplexHandler = auth.Middleware(newBearerTokenAuthenticator(token), duplexHandler)
	}
	duplexHandler = rateLimiter.Middleware(duplexHandler)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})
	mux.Handle("GET /livebridge.js", browser.Handler())
	mux.Handle("/api/live/duplex", duplexHandler)
	mux.Handle("/api/live/duplex/", duplexHandler)

	return hostGuard.Middleware(livebridge.WebmcpHeaders(livebridge.NewWebmcpHeadersFromEnv(), mux))
}

func requireOrigin(origins *livebridge.OriginPolicy, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origins != nil && strings.TrimSpace(r.Header.Get("Origin")) == "" {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Add("Vary", "Origin")
			http.Error(w, "Origin header required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func newBearerTokenAuthenticator(expected string) auth.Authenticator {
	expectedBytes := []byte(expected)
	return auth.AuthenticatorFunc(func(r *http.Request) (auth.Identity, error) {
		hdr := strings.TrimSpace(r.Header.Get("Authorization"))
		if hdr == "" {
			return auth.Identity{}, auth.ErrUnauthenticated
		}
		const prefix = "Bearer "
		if len(hdr) < len(prefix) || !strings.EqualFold(hdr[:len(prefix)], prefix) {
			return auth.Identity{}, auth.ErrInvalidToken
		}
		presented := strings.TrimSpace(hdr[len(prefix):])
		if presented == "" {
			return auth.Identity{}, auth.ErrUnauthenticated
		}
		if subtle.ConstantTimeCompare([]byte(presented), expectedBytes) != 1 {
			return auth.Identity{}, auth.ErrInvalidToken
		}
		return auth.Identity{
			Subject:  "bearer-token",
			Provider: "bearer-token",
		}, nil
	})
}

func parseBoolEnv(key string) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return false
	}
	b, err := strconv.ParseBool(v)
	return err == nil && b
}

func buildDemoRegistry() *livebridge.FuncRegistry {
	reg := livebridge.NewFuncRegistry()
	reg.Register(
		&genai.FunctionDeclaration{
			Name:        "get_server_time",
			Description: "Returns the current Go server UTC timestamp and process uptime.",
			Parameters: &genai.Schema{
				Type:       genai.TypeObject,
				Properties: map[string]*genai.Schema{},
			},
		},
		func(_ context.Context, _ map[string]any) (map[string]any, error) {
			now := time.Now().UTC()
			return map[string]any{
				"rfc3339":       now.Format(time.RFC3339),
				"uptimeSeconds": int64(now.Sub(startTime).Seconds()),
			}, nil
		},
	)
	return reg
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
