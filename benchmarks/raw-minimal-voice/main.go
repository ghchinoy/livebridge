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

// Command raw-minimal-voice is a minimal, idiomatic raw google.golang.org/genai
// baseline matching examples/01-minimal-voice without using livebridge.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"
)

//go:embed index.html
var indexHTML []byte

const (
	defaultModel     = "gemini-3.8-live"
	defaultLocation  = "us-central1"
	defaultVoice     = "Puck"
	defaultPCMRateHz = 24000
	goodbyeBackstop  = 12 * time.Second
	welcomePrompt    = "Proactively introduce yourself now. Say exactly this: Hi! Minimal Voice is connected. What would you like to explore?"
	goodbyePrompt    = "The user has clicked the 'End Session' button to disconnect. Please say a very brief, warm goodbye right now."
	systemPrompt     = "You are a crisp, friendly real-time voice assistant. Keep spoken answers concise and natural."
)

type liveSession interface {
	SendRealtimeInput(genai.LiveSendRealtimeInputParameters) error
	Receive() (*genai.LiveServerMessage, error)
	Close() error
}

var _ liveSession = (*genai.Session)(nil)

type liveConnector func(ctx context.Context, model string, cfg *genai.LiveConnectConfig) (liveSession, error)

func main() {
	client, err := newGenAIClientFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	port := envOr("PORT", "8089")
	model := envOr("GEMINI_LIVE_MODEL", defaultModel)
	voice := envOr("GEMINI_VOICE", defaultVoice)

	connect := func(ctx context.Context, m string, cfg *genai.LiveConnectConfig) (liveSession, error) {
		return client.Live.Connect(ctx, m, cfg)
	}

	// Bind to loopback by default so billable Gemini Live sessions are not exposed on
	// your LAN during local dev; production servers should add authentication, rate
	// limits, and session caps (e.g. auth.ServerGuard in livebridge/auth).
	addr := envOr("BIND_ADDR", "127.0.0.1:"+port)
	logURL := "http://" + addr
	if strings.HasPrefix(addr, ":") {
		logURL = "http://localhost" + addr
	}
	slog.Info("Raw Minimal Voice listening", "url", logURL, "model", model, "voice", voice)
	srv := &http.Server{
		Addr:              addr,
		Handler:           newMux(connect, model, voice, goodbyeBackstop),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}

func newGenAIClientFromEnv() (*genai.Client, error) {
	project := strings.TrimSpace(os.Getenv("GOOGLE_CLOUD_PROJECT"))
	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
	}
	useVertex := strings.TrimSpace(os.Getenv("GOOGLE_GENAI_USE_VERTEXAI"))

	if strings.EqualFold(useVertex, "false") || (project == "" && apiKey != "") {
		if apiKey == "" {
			return nil, errors.New("GEMINI_API_KEY or GOOGLE_CLOUD_PROJECT is required")
		}
		return genai.NewClient(context.Background(), &genai.ClientConfig{
			Backend:     genai.BackendGeminiAPI,
			APIKey:      apiKey,
			HTTPOptions: genai.HTTPOptions{APIVersion: "v1beta"},
		})
	}
	if project == "" {
		return nil, errors.New("GOOGLE_CLOUD_PROJECT (or GEMINI_API_KEY) is required")
	}
	return genai.NewClient(context.Background(), &genai.ClientConfig{
		Backend:  genai.BackendVertexAI,
		Project:  project,
		Location: envOr("GOOGLE_CLOUD_LOCATION", defaultLocation),
	})
}

func buildLiveConnectConfig(model, voice string) *genai.LiveConnectConfig {
	proactive := true
	cfg := &genai.LiveConnectConfig{
		ResponseModalities: []genai.Modality{genai.ModalityAudio},
		SpeechConfig: &genai.SpeechConfig{
			VoiceConfig: &genai.VoiceConfig{
				PrebuiltVoiceConfig: &genai.PrebuiltVoiceConfig{VoiceName: voice},
			},
		},
		SystemInstruction:        genai.NewContentFromText(systemPrompt, genai.RoleUser),
		InputAudioTranscription:  &genai.AudioTranscriptionConfig{},
		OutputAudioTranscription: &genai.AudioTranscriptionConfig{},
		ContextWindowCompression: &genai.ContextWindowCompressionConfig{
			SlidingWindow: &genai.SlidingWindow{},
		},
	}
	lower := strings.ToLower(model)
	if strings.Contains(lower, "3.8") || strings.Contains(lower, "lite") {
		cfg.Proactivity = &genai.ProactivityConfig{ProactiveAudio: &proactive}
	}
	return cfg
}

func newMux(connect liveConnector, model, voice string, backstop time.Duration) http.Handler {
	upgrader := websocket.Upgrader{CheckOrigin: sameOriginOrLoopback}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})
	mux.HandleFunc("GET /ws/live", func(w http.ResponseWriter, r *http.Request) {
		rawWS, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			slog.Error("WebSocket upgrade failed", "err", err)
			return
		}
		ws := &safeConn{conn: rawWS}
		ws.conn.SetReadLimit(1 << 20)

		upstream, err := connect(r.Context(), model, buildLiveConnectConfig(model, voice))
		if err != nil {
			slog.Error("Live connect failed", "err", err)
			_ = ws.writeClose(websocket.CloseInternalServerErr, "upstream connect failed")
			_ = ws.close()
			return
		}

		b := &rawBridge{
			ws:       ws,
			upstream: upstream,
			model:    model,
			backstop: backstop,
		}
		b.run()
	})
	return rejectForeignHost(mux)
}

type safeConn struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (s *safeConn) writeJSON(v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn.WriteJSON(v)
}

func (s *safeConn) writeMessage(messageType int, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn.WriteMessage(messageType, data)
}

func (s *safeConn) writeClose(code int, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(code, reason),
		time.Now().Add(time.Second),
	)
}

func (s *safeConn) close() error { return s.conn.Close() }

type clientMsg struct {
	Type string `json:"type"`
	Data string `json:"data,omitempty"`
}

type rawBridge struct {
	ws       *safeConn
	upstream liveSession
	model    string
	backstop time.Duration

	sendMu           sync.Mutex
	shutdownOnce     sync.Once
	mediaConfigOnce  sync.Once
	setupOnce        sync.Once
	terminating      atomic.Bool
	pendingInterrupt atomic.Bool

	timerMu       sync.Mutex
	backstopTimer *time.Timer
}

func (b *rawBridge) run() {
	_ = b.ws.writeJSON(map[string]string{
		"type":  "session_info",
		"mode":  "audio",
		"model": b.model,
	})

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		b.receiveLoop()
	}()

	b.clientLoop()
	b.shutdown(0, "")
	wg.Wait()
}

// shutdown explicitly closes both the upstream genai.Session and the browser
// WebSocket because genai.Live.Connect ignores ctx cancellation after dial.
func (b *rawBridge) shutdown(code int, reason string) {
	b.shutdownOnce.Do(func() {
		b.timerMu.Lock()
		if b.backstopTimer != nil {
			b.backstopTimer.Stop()
		}
		b.timerMu.Unlock()

		if code != 0 {
			_ = b.ws.writeClose(code, reason)
		}
		_ = b.upstream.Close()
		_ = b.ws.close()
	})
}

func (b *rawBridge) sendRealtime(params genai.LiveSendRealtimeInputParameters) error {
	b.sendMu.Lock()
	defer b.sendMu.Unlock()
	return b.upstream.SendRealtimeInput(params)
}

func (b *rawBridge) receiveLoop() {
	for {
		msg, err := b.upstream.Receive()
		if err != nil {
			b.shutdown(websocket.CloseInternalServerErr, "upstream closed")
			return
		}
		if msg.SetupComplete != nil {
			b.setupOnce.Do(func() {
				go func() {
					if err := b.sendRealtime(genai.LiveSendRealtimeInputParameters{Text: welcomePrompt}); err != nil {
						b.shutdown(websocket.CloseInternalServerErr, "greeting failed")
					}
				}()
			})
		}
		sc := msg.ServerContent
		if sc == nil {
			continue
		}
		if sc.InputTranscription != nil && sc.InputTranscription.Text != "" {
			_ = b.ws.writeJSON(map[string]any{
				"type":     "input_transcript",
				"text":     sc.InputTranscription.Text,
				"finished": sc.InputTranscription.Finished,
			})
		}
		if sc.OutputTranscription != nil && sc.OutputTranscription.Text != "" {
			_ = b.ws.writeJSON(map[string]any{
				"type":     "output_transcript",
				"text":     sc.OutputTranscription.Text,
				"finished": sc.OutputTranscription.Finished,
			})
		}
		if sc.Interrupted {
			b.pendingInterrupt.Store(true)
			_ = b.ws.writeJSON(map[string]string{"type": "interrupted"})
		}
		if sc.ModelTurn != nil {
			for _, part := range sc.ModelTurn.Parts {
				if part == nil || part.InlineData == nil || len(part.InlineData.Data) == 0 {
					continue
				}
				if strings.HasPrefix(part.InlineData.MIMEType, "audio/") {
					b.mediaConfigOnce.Do(func() {
						_ = b.ws.writeJSON(map[string]any{
							"type":       "media_config",
							"mimeType":   "audio/pcm",
							"sampleRate": defaultPCMRateHz,
						})
					})
					if err := b.ws.writeMessage(websocket.BinaryMessage, part.InlineData.Data); err != nil {
						b.shutdown(0, "")
						return
					}
				}
			}
		}
		if sc.TurnComplete {
			_ = b.ws.writeJSON(map[string]string{"type": "turn_complete"})
			// Skip the aborted turn's TurnComplete if the farewell interrupted active speech.
			if b.pendingInterrupt.CompareAndSwap(true, false) {
				continue
			}
			if b.terminating.Load() {
				b.shutdown(websocket.CloseNormalClosure, "session ended")
				return
			}
		}
	}
}

func (b *rawBridge) clientLoop() {
	for {
		msgType, data, err := b.ws.conn.ReadMessage()
		if err != nil {
			return
		}
		if msgType == websocket.BinaryMessage {
			if b.terminating.Load() {
				continue
			}
			err := b.sendRealtime(genai.LiveSendRealtimeInputParameters{
				Audio: &genai.Blob{Data: data, MIMEType: "audio/pcm;rate=16000"},
			})
			if err != nil {
				b.shutdown(websocket.CloseInternalServerErr, "upstream audio send failed")
				return
			}
			continue
		}
		var cm clientMsg
		if err := json.Unmarshal(data, &cm); err != nil {
			continue
		}
		switch cm.Type {
		case "text":
			if b.terminating.Load() {
				continue
			}
			text := strings.TrimSpace(cm.Data)
			if text == "" {
				continue
			}
			if err := b.sendRealtime(genai.LiveSendRealtimeInputParameters{Text: text}); err != nil {
				b.shutdown(websocket.CloseInternalServerErr, "upstream text send failed")
				return
			}
		case "terminate":
			if !b.terminating.CompareAndSwap(false, true) {
				continue
			}
			b.timerMu.Lock()
			b.backstopTimer = time.AfterFunc(b.backstop, func() {
				b.shutdown(websocket.CloseNormalClosure, "goodbye timeout")
			})
			b.timerMu.Unlock()
			if err := b.sendRealtime(genai.LiveSendRealtimeInputParameters{Text: goodbyePrompt}); err != nil {
				b.shutdown(websocket.CloseInternalServerErr, "goodbye send failed")
				return
			}
		}
	}
}

func rejectForeignHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := requestHostname(r.Host)
		if host == "" || (!strings.EqualFold(host, "localhost") && net.ParseIP(host) == nil) {
			http.Error(w, "Misdirected Request", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sameOriginOrLoopback(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if r.TLS != nil && scheme != "https" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	return isLoopbackHost(u.Hostname()) && isLoopbackHost(requestHostname(r.Host))
}

func requestHostname(hostport string) string {
	hostport = strings.TrimSpace(hostport)
	if hostport == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return strings.Trim(hostport, "[]")
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
