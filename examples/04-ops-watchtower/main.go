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

// Command ops-watchtower demonstrates Lit 3 (@ghchinoy/livebridge/lit),
// browser-hosted WebMCP canvas tools with pre-response visual snapshots
// (SeeVisualResults), and multi-tab proactive background alerts (AlertBus +
// FormatUntrustedAlert).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
)

var allowedPageTools = map[string]bool{
	"set_node_status":  true,
	"inspect_topology": true,
}

type incidentRequest struct {
	Service string `json:"service"`
	Title   string `json:"title"`
	Logs    string `json:"logs"`
}

const defaultMaxSessions = 16

func main() {
	clients, err := livebridge.NewClientPoolFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	alerts := livebridge.NewOwnerAlertBuses(16)
	model := livebridge.DefaultModelFromEnvForBackend(clients.Backend())

	guard, err := newWatchtowerGuardFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	addr, err := guard.ResolveBindAddr(envOr("PORT", "8084"))
	if err != nil {
		log.Fatal(err)
	}

	guard.PrintStartupNotice(os.Stderr, "Ops Watchtower", addr)
	slog.Info("Ops Watchtower backend listening",
		"url", auth.LocalBaseURL(addr),
		"auth", guard.Mode(),
		"model", model,
		"ticket_auth", guard.Tickets() != nil,
	)
	log.Fatal(livebridge.NewHTTPServer(addr, newWatchtowerHandler(clients, alerts, model, guard)).ListenAndServe())
}

func newWatchtowerGuardFromEnv() (*auth.ServerGuard, error) {
	devFrontend := strings.TrimSpace(os.Getenv(auth.EnvDevFrontendURL))
	if devFrontend == "" {
		if _, err := os.Stat("frontend/dist"); err != nil {
			devFrontend = "http://localhost:5175"
		}
	}
	if envBool("ENABLE_TICKET_AUTH") && strings.TrimSpace(os.Getenv(auth.EnvIAPAudience)) == "" {
		// Explicit local ticket-auth demo mode: keep LoopbackBootstrap on HTTP
		// routes (preventing unauthenticated alert injection, ticket minting,
		// and non-loopback BIND_ADDR bypasses) while requiring single-use HMAC
		// tickets on WebSocket upgrades.
		tickets, err := auth.NewTicketStoreFromEnv()
		if err != nil {
			return nil, err
		}
		bootstrap := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
		return auth.NewServerGuard(auth.ServerGuardConfig{
			Authenticator:         bootstrap,
			Bootstrap:             bootstrap,
			WSAuthenticator:       tickets,
			Tickets:               tickets,
			MaxConcurrentSessions: defaultMaxSessions,
			DevFrontendURL:        devFrontend,
			Mode:                  auth.AuthModeTicket,
		}), nil
	}
	return auth.NewServerGuardFromEnv(auth.ServerGuardConfig{
		MaxConcurrentSessions: defaultMaxSessions,
		DevFrontendURL:        devFrontend,
	})
}

func newWatchtowerHandler(connector livebridge.Connector, alerts *livebridge.OwnerAlertBuses, defaultModel string, guard *auth.ServerGuard) http.Handler {
	origins := livebridge.NewOriginPolicyFromEnv()
	if guard == nil {
		guard = auth.NewServerGuard(auth.ServerGuardConfig{
			MaxConcurrentSessions: defaultMaxSessions,
		})
	}

	mux := http.NewServeMux()
	guard.MountAuthRoutes(mux)
	mux.HandleFunc("GET /api/auth-config", origins.WithCORS(guard.AuthConfigHandler().ServeHTTP))

	var seq atomic.Uint64
	incidentHandler := guard.ProtectHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		var req incidentRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
		if req.Service == "" {
			req.Service = "payments-db"
		}
		if req.Title == "" {
			req.Title = "Elevated p99 latency"
		}
		alert := livebridge.Alert{
			ID:        fmt.Sprintf("inc-%d", seq.Add(1)),
			Source:    req.Service,
			Type:      "incident",
			Title:     req.Title,
			Text:      req.Logs,
			CreatedAt: time.Now().UTC(),
		}
		alerts.Publish(auth.OwnerKey(r.Context()), alert)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"published": true, "id": alert.ID})
	}))
	mux.HandleFunc("POST /api/incident", origins.WithCORS(origins.ProtectMutation(true, incidentHandler).ServeHTTP))
	mux.HandleFunc("OPTIONS /api/incident", origins.WithCORS(func(http.ResponseWriter, *http.Request) {}))

	wsHandler := livebridge.NewDynamicHandler(livebridge.DynamicHandlerConfig{
		Connector:    connector,
		OriginPolicy: origins,
		Defaults: livebridge.SessionSpec{
			Mode:                     livebridge.ModeAudio,
			Model:                    defaultModel,
			Location:                 livebridge.DefaultLocation,
			VoiceName:                "Charon",
			WelcomeMessage:           "Watchtower online. I can inspect or update the topology canvas and summarize incoming alerts.",
			SystemInstruction:        "You are an SRE incident copilot. Use inspect_topology and set_node_status to read or update the live topology canvas. Keep spoken briefings calm and under two sentences.",
			ProactiveAudio:           livebridge.Bool(true),
			ContextWindowCompression: livebridge.Bool(true),
		},
		AllowPageTools: true,
		PageToolPolicy: livebridge.PageToolPolicy{
			AllowedNames: allowedPageTools,
		},
		SeeVisualResults: true,
		EmitToolTiming:   true,
		SessionSetup: func(_ context.Context, r *http.Request, _ livebridge.SessionSpec) (livebridge.SessionHooks, error) {
			return livebridge.SessionHooks{
				AlertBus: alerts.ForOwner(auth.OwnerKey(r.Context())),
			}, nil
		},
		FormatAlert: func(a livebridge.Alert) (string, any) {
			prompt := livebridge.FormatUntrustedAlert(
				"Briefly alert the operator in one calm sentence and ask if you should mark the service degraded on the topology canvas.",
				map[string]string{"service": a.Source, "title": a.Title},
				a.Text,
				600,
			)
			card := map[string]any{
				"type":    "proactive_alert",
				"id":      a.ID,
				"source":  a.Source,
				"summary": a.Title,
			}
			return prompt, card
		},
	})
	mux.Handle("GET /ws/live", guard.ProtectWS(wsHandler))

	if _, err := os.Stat("frontend/dist"); err == nil {
		mux.Handle("/", guard.ProtectHTTP(http.FileServer(http.Dir("frontend/dist"))))
	}
	return guard.GuardMux(livebridge.WebmcpHeaders(livebridge.NewWebmcpHeadersFromEnv(), mux))
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
