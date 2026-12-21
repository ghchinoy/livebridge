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

type watchtowerOptions struct {
	hostGuard  *auth.HostGuard
	sessionCap *auth.SessionCap
	tickets    *auth.TicketStore
	issueAuth  auth.Authenticator
}

func listenAddr(port string) string {
	return auth.LoopbackAddr(port)
}

func main() {
	clients, err := livebridge.NewClientPoolFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	alerts := livebridge.NewAlertBus(16)
	port := envOr("PORT", "8084")
	model := envOr("GEMINI_LIVE_MODEL", livebridge.DefaultModel)

	var opts watchtowerOptions
	if envBool("ENABLE_TICKET_AUTH") || strings.TrimSpace(os.Getenv(auth.EnvTicketHMACSecret)) != "" {
		tickets, err := auth.NewTicketStoreFromEnv()
		if err != nil {
			log.Fatal(err)
		}
		opts.tickets = tickets
		if strings.TrimSpace(os.Getenv(auth.EnvIAPAudience)) != "" {
			iapAuth, err := auth.NewIAPAuthenticatorFromEnv()
			if err != nil {
				log.Fatal(err)
			}
			opts.issueAuth = iapAuth
		}
	}

	addr := listenAddr(port)
	slog.Info("Ops Watchtower backend listening", "url", "http://"+addr, "model", model, "ticket_auth", opts.tickets != nil)
	log.Fatal(livebridge.NewHTTPServer(addr, newWatchtowerHandler(clients, alerts, model, opts)).ListenAndServe())
}

func newWatchtowerMux(connector livebridge.Connector, alerts *livebridge.AlertBus, defaultModel string) http.Handler {
	return newWatchtowerHandler(connector, alerts, defaultModel, watchtowerOptions{})
}

func newWatchtowerHandler(connector livebridge.Connector, alerts *livebridge.AlertBus, defaultModel string, opts watchtowerOptions) http.Handler {
	origins := livebridge.NewOriginPolicyFromEnv()
	hostGuard := opts.hostGuard
	if hostGuard == nil {
		hostGuard = auth.NewHostGuardFromEnv()
	}
	sessionCap := opts.sessionCap
	if sessionCap == nil {
		sessionCap = auth.NewSessionCap(defaultMaxSessions)
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/auth-config", origins.WithCORS(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ticketAuth": opts.tickets != nil,
		})
	}))

	if opts.tickets != nil {
		issueAuth := opts.issueAuth
		if issueAuth == nil {
			issueAuth = auth.AuthenticatorFunc(func(_ *http.Request) (auth.Identity, error) {
				return auth.Identity{Subject: "local-operator", Provider: "local"}, nil
			})
		}
		issueHandler := opts.tickets.IssueHandler(issueAuth)
		mux.HandleFunc("POST /api/ticket", origins.WithCORS(issueHandler.ServeHTTP))
	}

	var seq atomic.Uint64
	mux.HandleFunc("POST /api/incident", origins.WithCORS(func(w http.ResponseWriter, r *http.Request) {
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
		alerts.Publish(alert)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"published": true, "id": alert.ID})
	}))

	var wsHandler http.Handler = livebridge.NewDynamicHandler(livebridge.DynamicHandlerConfig{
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
		AlertBus:         alerts,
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
	if opts.tickets != nil {
		wsAuth := auth.Authenticator(opts.tickets)
		if opts.issueAuth != nil {
			wsAuth = auth.AnyAuthenticator(opts.issueAuth, opts.tickets)
		}
		wsHandler = auth.Middleware(wsAuth, sessionCap.Middleware(wsHandler))
	} else {
		wsHandler = sessionCap.Middleware(wsHandler)
	}
	// Scope SessionCap to the WebSocket route only so static assets and webhooks never consume session slots.
	mux.Handle("GET /ws/live", wsHandler)

	if _, err := os.Stat("frontend/dist"); err == nil {
		mux.Handle("/", http.FileServer(http.Dir("frontend/dist")))
	}
	return hostGuard.Middleware(livebridge.WebmcpHeaders(livebridge.NewWebmcpHeadersFromEnv(), mux))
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
