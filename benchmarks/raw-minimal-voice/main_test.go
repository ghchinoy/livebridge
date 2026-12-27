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

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"
)

func TestRawMinimalVoice_AudioBargeInAndFarewellTurnComplete(t *testing.T) {
	sess := newStubSession()
	connect := func(context.Context, string, *genai.LiveConnectConfig) (liveSession, error) {
		return sess, nil
	}
	srv := httptest.NewServer(newMux(connect, defaultModel, defaultVoice, 2*time.Second))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial failed: %v", err)
	}
	defer func() { _ = conn.Close() }()

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := conn.ReadJSON(&info); err != nil || info["type"] != "session_info" {
		t.Fatalf("first frame = %+v (err=%v), want session_info", info, err)
	}

	// Stream 24 kHz PCM audio chunk from upstream and verify media_config + binary frame.
	pcm := []byte{0x01, 0x02, 0x03, 0x04}
	sess.ch <- &genai.LiveServerMessage{
		ServerContent: &genai.LiveServerContent{
			ModelTurn: &genai.Content{
				Parts: []*genai.Part{{
					InlineData: &genai.Blob{MIMEType: "audio/pcm;rate=24000", Data: pcm},
				}},
			},
		},
	}

	var mediaCfg map[string]any
	if err := conn.ReadJSON(&mediaCfg); err != nil || mediaCfg["type"] != "media_config" || mediaCfg["sampleRate"] != float64(24000) {
		t.Fatalf("media_config = %+v (err=%v), want 24000 Hz audio/pcm", mediaCfg, err)
	}
	msgType, data, err := conn.ReadMessage()
	if err != nil || msgType != websocket.BinaryMessage || !bytes.Equal(data, pcm) {
		t.Fatalf("binary audio frame = (%d, %x, %v), want binary %x", msgType, data, err, pcm)
	}

	// Trigger graceful termination while simulating barge-in on an in-progress turn.
	if err := conn.WriteJSON(map[string]string{"type": "terminate"}); err != nil {
		t.Fatalf("WriteJSON terminate failed: %v", err)
	}
	waitForPrompt(t, sess, goodbyePrompt)

	// Interrupted + aborted turn's TurnComplete must NOT close the session yet.
	sess.ch <- &genai.LiveServerMessage{
		ServerContent: &genai.LiveServerContent{Interrupted: true},
	}
	var interrupted map[string]any
	if err := conn.ReadJSON(&interrupted); err != nil || interrupted["type"] != "interrupted" {
		t.Fatalf("interrupted frame = %+v (err=%v), want interrupted", interrupted, err)
	}

	sess.ch <- &genai.LiveServerMessage{
		ServerContent: &genai.LiveServerContent{TurnComplete: true},
	}
	var abortedTC map[string]any
	if err := conn.ReadJSON(&abortedTC); err != nil || abortedTC["type"] != "turn_complete" {
		t.Fatalf("aborted turn_complete = %+v (err=%v), want turn_complete", abortedTC, err)
	}
	if sess.closedCount.Load() != 0 {
		t.Fatalf("upstream closed prematurely on interrupted turn's TurnComplete")
	}

	// Farewell turn's TurnComplete must close both WebSocket (1000) and upstream session.
	sess.ch <- &genai.LiveServerMessage{
		ServerContent: &genai.LiveServerContent{
			OutputTranscription: &genai.Transcription{Text: "Goodbye!", Finished: true},
			TurnComplete:        true,
		},
	}

	var goodbye map[string]any
	if err := conn.ReadJSON(&goodbye); err != nil || goodbye["text"] != "Goodbye!" {
		t.Fatalf("goodbye transcript = %+v (err=%v), want Goodbye!", goodbye, err)
	}
	var finalTC map[string]any
	if err := conn.ReadJSON(&finalTC); err != nil || finalTC["type"] != "turn_complete" {
		t.Fatalf("farewell turn_complete = %+v (err=%v), want turn_complete", finalTC, err)
	}

	_, _, err = conn.ReadMessage()
	if !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
		t.Fatalf("expected 1000 normal closure after farewell TurnComplete, got %v", err)
	}
	waitClosed(t, sess)
}

func TestRawMinimalVoice_ClientDisconnectClosesUpstream(t *testing.T) {
	sess := newStubSession()
	connect := func(context.Context, string, *genai.LiveConnectConfig) (liveSession, error) {
		return sess, nil
	}
	srv := httptest.NewServer(newMux(connect, defaultModel, defaultVoice, 2*time.Second))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial failed: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := conn.ReadJSON(&info); err != nil {
		t.Fatalf("ReadJSON session_info failed: %v", err)
	}

	_ = conn.Close()
	waitClosed(t, sess)
}

func TestRawMinimalVoice_RejectsForeignHostAndStrictOrigin(t *testing.T) {
	sess := newStubSession()
	connect := func(context.Context, string, *genai.LiveConnectConfig) (liveSession, error) {
		return sess, nil
	}
	srv := httptest.NewServer(newMux(connect, defaultModel, defaultVoice, time.Second))
	defer srv.Close()

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/", nil)
	if err != nil {
		t.Fatalf("http.NewRequest failed: %v", err)
	}
	req.Host = "evil.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET / foreign host failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("foreign Host status = %d, want %d", resp.StatusCode, http.StatusMisdirectedRequest)
	}

	cases := []struct {
		name   string
		host   string
		origin string
		tls    bool
		want   bool
	}{
		{name: "empty_origin", host: "127.0.0.1:8089", origin: "", want: true},
		{name: "same_host", host: "127.0.0.1:8089", origin: "http://127.0.0.1:8089", want: true},
		{name: "loopback_cross_port", host: "127.0.0.1:8089", origin: "http://localhost:5173", want: true},
		{name: "loopback_origin_non_loopback_host", host: "app.example.com", origin: "http://localhost:5173", want: false},
		{name: "malformed_path", host: "127.0.0.1:8089", origin: "http://127.0.0.1:8089/extra", want: false},
		{name: "malformed_userinfo", host: "127.0.0.1:8089", origin: "http://user@127.0.0.1:8089", want: false},
		{name: "http_downgrade_on_tls", host: "127.0.0.1:8089", origin: "http://127.0.0.1:8089", tls: true, want: false},
		{name: "https_on_tls", host: "127.0.0.1:8089", origin: "https://127.0.0.1:8089", tls: true, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/ws/live", nil)
			r.Host = tc.host
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.tls {
				r.TLS = &tls.ConnectionState{}
			}
			if got := sameOriginOrLoopback(r); got != tc.want {
				t.Errorf("sameOriginOrLoopback(%q, host=%q, tls=%v) = %v, want %v", tc.origin, tc.host, tc.tls, got, tc.want)
			}
		})
	}
}

type stubSession struct {
	ch          chan *genai.LiveServerMessage
	done        chan struct{}
	closedCount atomic.Int32
	mu          sync.Mutex
	sentTexts   []string
}

func newStubSession() *stubSession {
	return &stubSession{
		ch:   make(chan *genai.LiveServerMessage, 8),
		done: make(chan struct{}),
	}
}

func (s *stubSession) SendRealtimeInput(p genai.LiveSendRealtimeInputParameters) error {
	if p.Text != "" {
		s.mu.Lock()
		s.sentTexts = append(s.sentTexts, p.Text)
		s.mu.Unlock()
	}
	return nil
}

func (s *stubSession) Receive() (*genai.LiveServerMessage, error) {
	select {
	case m := <-s.ch:
		return m, nil
	case <-s.done:
		return nil, io.EOF
	}
}

func (s *stubSession) Close() error {
	if s.closedCount.Add(1) == 1 {
		close(s.done)
	}
	return nil
}

func waitForPrompt(t *testing.T, s *stubSession, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		for _, txt := range s.sentTexts {
			if txt == want {
				s.mu.Unlock()
				return
			}
		}
		s.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for upstream text %q", want)
}

func waitClosed(t *testing.T, s *stubSession) {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for upstream session Close()")
	}
}
