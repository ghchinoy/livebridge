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
	_ "embed"
	"log"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/browser"
	"github.com/ghchinoy/livebridge/interactions"
	"google.golang.org/genai"
)

//go:embed index.html
var indexHTML []byte

var startTime = time.Now().UTC()

func main() {
	apiKey := os.Getenv("GEMINI_API_KEY")
	if apiKey == "" {
		apiKey = os.Getenv("GOOGLE_API_KEY")
	}
	if apiKey == "" {
		log.Fatal("GEMINI_API_KEY (or GOOGLE_API_KEY) is required for Live Interactions WebRTC (v1beta)")
	}

	port := envOr("PORT", "8085")
	model := envOr("GEMINI_LIVE_MODEL", interactions.ModelDuplex)
	voice := envOr("GEMINI_VOICE", "Puck")

	client := &interactions.Client{APIKey: apiKey}
	addr := ":" + port
	slog.Info("Duplex WebRTC listening", "url", "http://localhost"+addr, "model", model, "voice", voice)
	srv := livebridge.NewHTTPServer(addr, newMux(client, model, voice))
	log.Fatal(srv.ListenAndServe())
}

func newMux(client *interactions.Client, defaultModel, defaultVoice string) http.Handler {
	origins := livebridge.NewOriginPolicyFromEnv()
	reg := buildDemoRegistry()

	webrtcHandler := interactions.NewWebRTCHandler(interactions.WebRTCHandlerConfig{
		Client:        client,
		OriginPolicy:  origins,
		AllowedModels: interactions.DefaultAllowedModels(),
		Defaults: livebridge.SessionSpec{
			Mode:               livebridge.ModeAudio,
			Model:              defaultModel,
			VoiceName:          defaultVoice,
			LanguageCode:       "en-US",
			WelcomeMessage:     "Hi! Full-duplex WebRTC is connected. Ask me the server time or have me jot a note.",
			SystemInstruction:  "You are a concise, natural full-duplex voice collaborator. Use get_server_time for live server clock questions and add_note to save scratchpad notes.",
			EnableGoogleSearch: livebridge.Bool(true),
		},
		Duplex: interactions.DuplexOptions{
			BackchannelLevel:  interactions.LevelLow,
			InterruptionLevel: interactions.LevelLow,
			EnableVisualHUD:   true,
			GreetFirst:        defaultModel != interactions.ModelDuplex,
		},
		ClientOverridePolicy: livebridge.ClientOverridePolicy{
			AllowVoiceAndLanguage:  true,
			AllowSystemInstruction: true,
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

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})
	mux.Handle("GET /livebridge.js", browser.Handler())
	mux.Handle("/api/live/duplex", webrtcHandler)
	mux.Handle("/api/live/duplex/", webrtcHandler)

	return livebridge.WebmcpHeaders(livebridge.NewWebmcpHeadersFromEnv(), mux)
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
