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

package livebridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/gorilla/websocket"
	"google.golang.org/genai"
)

// fakeContextUpdateSession embeds *fakeLiveSession and implements ContextUpdateSession.
type fakeContextUpdateSession struct {
	*fakeLiveSession
	cuMu           sync.Mutex
	contextUpdates []genai.LiveClientContextUpdate
	cuCh           chan genai.LiveClientContextUpdate
	cuErr          error
}

func newFakeContextUpdateSession() *fakeContextUpdateSession {
	return &fakeContextUpdateSession{
		fakeLiveSession: newFakeLiveSession(),
		cuCh:            make(chan genai.LiveClientContextUpdate, 16),
	}
}

func (f *fakeContextUpdateSession) SendContextUpdate(u genai.LiveClientContextUpdate) error {
	f.cuMu.Lock()
	err := f.cuErr
	if err == nil {
		f.contextUpdates = append(f.contextUpdates, u)
	}
	f.cuMu.Unlock()
	if err != nil {
		return err
	}
	f.cuCh <- u
	return nil
}

func (f *fakeContextUpdateSession) updates() []genai.LiveClientContextUpdate {
	f.cuMu.Lock()
	defer f.cuMu.Unlock()
	return append([]genai.LiveClientContextUpdate(nil), f.contextUpdates...)
}

type stubConnector struct {
	mu      sync.Mutex
	session Session
	lastCfg *genai.LiveConnectConfig
}

func (c *stubConnector) Connect(_ context.Context, _, _ string, cfg *genai.LiveConnectConfig) (Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastCfg = cfg
	return c.session, nil
}

func readJSONFrame(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var m map[string]any
	if err := conn.ReadJSON(&m); err != nil {
		t.Fatalf("conn.ReadJSON() failed: %v", err)
	}
	return m
}

func TestBridge_ThoughtSeparationNeverLeaksToTranscriptOrLogs(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	fake := newFakeLiveSession()
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		upgrader := NewOriginPolicy("").Upgrader()
		raw, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		b := NewBridge(r.Context(), NewSafeConn(raw), fake, BridgeConfig{
			Mode:             ModeAudio,
			EmitTurnComplete: true,
			Logger:           logger,
		})
		b.Run()
	}))
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("websocket.Dial() failed: %v", err)
	}
	defer func() { _ = conn.Close() }()

	const secretThought = "TOP_SECRET_REASONING_CANARY_42"
	fake.recvCh <- &genai.LiveServerMessage{
		ServerContent: &genai.LiveServerContent{
			ModelTurn: &genai.Content{
				Parts: []*genai.Part{
					{Thought: true, Text: ""},
					{Thought: true, Text: secretThought},
					{Text: "Final spoken answer."},
				},
			},
			TurnComplete: true,
		},
	}

	var thoughts, transcripts []string
	for {
		m := readJSONFrame(t, conn)
		switch m["type"] {
		case "thought":
			thoughts = append(thoughts, m["text"].(string))
		case "transcript":
			transcripts = append(transcripts, m["text"].(string))
		case "turn_complete":
			goto doneReading
		}
	}
doneReading:

	if diff := cmp.Diff([]string{secretThought}, thoughts); diff != "" {
		t.Errorf("thought frames mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"Final spoken answer."}, transcripts); diff != "" {
		t.Errorf("transcript frames mismatch (-want +got):\n%s", diff)
	}

	_ = conn.Close()
	<-done

	if strings.Contains(logBuf.String(), secretThought) {
		t.Errorf("slog output leaked thought text:\n%s", logBuf.String())
	}
}

func TestBridge_InteractionStatusAndGenerationComplete(t *testing.T) {
	fake := newFakeLiveSession()
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		upgrader := NewOriginPolicy("").Upgrader()
		raw, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		b := NewBridge(r.Context(), NewSafeConn(raw), fake, BridgeConfig{
			Mode:             ModeAudio,
			EmitTurnComplete: true,
		})
		b.Run()
	}))
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("websocket.Dial() failed: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// Unspecified interaction status must be omitted; GenerationComplete + real statuses must be forwarded.
	fake.recvCh <- &genai.LiveServerMessage{
		ServerContent: &genai.LiveServerContent{
			InteractionStatus: genai.InteractionStatusUnspecified,
		},
	}
	fake.recvCh <- &genai.LiveServerMessage{
		ServerContent: &genai.LiveServerContent{
			InteractionStatus: genai.InteractionStatus("IN_PROGRESS"),
		},
	}
	fake.recvCh <- &genai.LiveServerMessage{
		ServerContent: &genai.LiveServerContent{
			GenerationComplete: true,
			InteractionStatus:  genai.InteractionStatus("IDLE"),
			TurnComplete:       true,
		},
	}

	var got []map[string]any
	for {
		m := readJSONFrame(t, conn)
		got = append(got, m)
		if m["type"] == "turn_complete" {
			break
		}
	}

	want := []map[string]any{
		{"type": "interaction_status", "status": "IN_PROGRESS"},
		{"type": "generation_complete"},
		{"type": "interaction_status", "status": "IDLE"},
		{"type": "turn_complete"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("server content control frames mismatch (-want +got):\n%s", diff)
	}

	_ = conn.Close()
	<-done
}

func TestBridge_SessionResumptionUpdateAndGoAway(t *testing.T) {
	fake := newFakeLiveSession()
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		upgrader := NewOriginPolicy("").Upgrader()
		raw, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		b := NewBridge(r.Context(), NewSafeConn(raw), fake, BridgeConfig{Mode: ModeAudio})
		b.Run()
	}))
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("websocket.Dial() failed: %v", err)
	}
	defer func() { _ = conn.Close() }()

	fake.recvCh <- &genai.LiveServerMessage{
		SessionResumptionUpdate: &genai.LiveServerSessionResumptionUpdate{
			NewHandle:                      "handle-abc-123",
			Resumable:                      true,
			LastConsumedClientMessageIndex: 7,
		},
	}
	fake.recvCh <- &genai.LiveServerMessage{
		SessionResumptionUpdate: &genai.LiveServerSessionResumptionUpdate{
			Resumable: false,
		},
	}
	fake.recvCh <- &genai.LiveServerMessage{
		GoAway: &genai.LiveServerGoAway{
			TimeLeft: 45 * time.Second,
		},
	}

	got := []map[string]any{
		readJSONFrame(t, conn),
		readJSONFrame(t, conn),
		readJSONFrame(t, conn),
	}
	want := []map[string]any{
		{
			"type":                           "session_resumption_update",
			"resumable":                      true,
			"newHandle":                      "handle-abc-123",
			"lastConsumedClientMessageIndex": float64(7),
		},
		{
			"type":      "session_resumption_update",
			"resumable": false,
		},
		{
			"type":       "go_away",
			"timeLeftMs": float64(45000),
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("resumption / go_away frames mismatch (-want +got):\n%s", diff)
	}

	_ = conn.Close()
	<-done
}

func TestBridge_ToolResultForwardsSchedulingAndWillContinue(t *testing.T) {
	fake := newFakeLiveSession()
	runner := NewToolRunner(ToolRunnerConfig{
		AllowPageRelay: true,
		EmitTiming:     true,
		Timeout:        2 * time.Second,
	})
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		upgrader := NewOriginPolicy("").Upgrader()
		raw, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		b := NewBridge(r.Context(), NewSafeConn(raw), fake, BridgeConfig{
			Mode:  ModeAudio,
			Tools: runner,
		})
		b.Run()
	}))
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("websocket.Dial() failed: %v", err)
	}
	defer func() { _ = conn.Close() }()

	fake.recvCh <- &genai.LiveServerMessage{
		ToolCall: &genai.LiveServerToolCall{
			FunctionCalls: []*genai.FunctionCall{{
				ID:   "gen-1",
				Name: "stream_metrics",
				Args: map[string]any{"metric": "cpu"},
			}},
		},
	}

	callFrame := readJSONFrame(t, conn)
	if callFrame["type"] != "tool_call" || callFrame["id"] != "gen-1" {
		t.Fatalf("unexpected tool_call frame: %+v", callFrame)
	}

	// First chunk: willContinue=true + scheduling=SILENT.
	if err := conn.WriteJSON(map[string]any{
		"type":         "tool_result",
		"id":           "gen-1",
		"name":         "stream_metrics",
		"result":       map[string]any{"progress": 50},
		"scheduling":   "SILENT",
		"willContinue": true,
	}); err != nil {
		t.Fatalf("WriteJSON(chunk 1) failed: %v", err)
	}

	// Final chunk: willContinue=false + scheduling=WHEN_IDLE.
	if err := conn.WriteJSON(map[string]any{
		"type":         "tool_response",
		"id":           "gen-1",
		"name":         "stream_metrics",
		"response":     map[string]any{"progress": 100},
		"scheduling":   "WHEN_IDLE",
		"willContinue": false,
		"execMs":       15,
	}); err != nil {
		t.Fatalf("WriteJSON(chunk 2) failed: %v", err)
	}

	timing := readJSONFrame(t, conn)
	if timing["type"] != "tool_timing" || timing["id"] != "gen-1" {
		t.Fatalf("unexpected timing frame: %+v", timing)
	}

	_ = conn.Close()
	<-done

	fake.mu.Lock()
	resps := append([]genai.LiveSendToolResponseParameters(nil), fake.toolResp...)
	fake.mu.Unlock()

	if len(resps) != 2 {
		t.Fatalf("upstream tool responses = %d, want 2", len(resps))
	}
	r0 := resps[0].FunctionResponses[0]
	if r0.Scheduling != genai.FunctionResponseSchedulingSilent || r0.WillContinue == nil || !*r0.WillContinue {
		t.Errorf("chunk 1 FunctionResponse = %+v, want Scheduling=SILENT WillContinue=true", r0)
	}
	r1 := resps[1].FunctionResponses[0]
	if r1.Scheduling != genai.FunctionResponseSchedulingWhenIdle || r1.WillContinue == nil || *r1.WillContinue {
		t.Errorf("chunk 2 FunctionResponse = %+v, want Scheduling=WHEN_IDLE WillContinue=false", r1)
	}
}

func TestDynamicHandler_DeepThinkingOmitsToolScheduling(t *testing.T) {
	tests := []struct {
		name           string
		thinkingLevel  string
		wantScheduling genai.FunctionResponseScheduling
	}{
		{
			name:           "deep_thinking_high_omits_scheduling",
			thinkingLevel:  "HIGH",
			wantScheduling: "",
		},
		{
			name:           "minimal_thinking_preserves_scheduling",
			thinkingLevel:  "MINIMAL",
			wantScheduling: genai.FunctionResponseSchedulingInterrupt,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeContextUpdateSession()
			reg := NewFuncRegistry()
			reg.RegisterSpec(FuncSpec{
				Declaration: &genai.FunctionDeclaration{Name: "server_ping"},
				Behavior:    "NON_BLOCKING",
				Scheduling:  "WHEN_IDLE",
			}, func(_ context.Context, _ map[string]any) (map[string]any, error) {
				return map[string]any{"ok": true}, nil
			})

			handler := NewDynamicHandler(DynamicHandlerConfig{
				Connector:            &stubConnector{session: fake},
				Defaults:             SessionSpec{Mode: ModeAudio, Model: "gemini-4-live"},
				AllowedModels:        []string{"gemini-4-live"},
				ClientOverridePolicy: ClientOverridePolicy{AllowThinking: true},
				Registry:             reg,
				AllowPageTools:       true,
				EmitToolTiming:       true,
			})

			srv := httptest.NewServer(handler)
			defer srv.Close()

			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
			if err != nil {
				t.Fatalf("websocket.Dial() failed: %v", err)
			}
			defer func() { _ = conn.Close() }()

			if err := conn.WriteJSON(map[string]any{
				"liveModel":     "gemini-4-live",
				"thinkingLevel": tc.thinkingLevel,
				"tools": []map[string]any{{
					"name":        "page_action",
					"description": "runs in browser",
					"behavior":    "NON_BLOCKING",
				}},
			}); err != nil {
				t.Fatalf("WriteJSON(setup) failed: %v", err)
			}

			info := readJSONFrame(t, conn)
			if info["type"] != "session_info" {
				t.Fatalf("first frame = %+v, want session_info", info)
			}

			// Trigger both a server-side tool call and a page-relayed tool call.
			fake.recvCh <- &genai.LiveServerMessage{
				ToolCall: &genai.LiveServerToolCall{
					FunctionCalls: []*genai.FunctionCall{
						{ID: "srv-1", Name: "server_ping"},
						{ID: "page-1", Name: "page_action"},
					},
				},
			}

			seenPage := false
			seenServer := false
			for !seenPage || !seenServer {
				f := readJSONFrame(t, conn)
				if f["type"] == "tool_call" && f["id"] == "page-1" {
					seenPage = true
				}
				if f["type"] == "tool_call" && f["id"] == "srv-1" {
					seenServer = true
				}
			}

			if err := conn.WriteJSON(map[string]any{
				"type":       "tool_result",
				"id":         "page-1",
				"name":       "page_action",
				"result":     map[string]any{"done": true},
				"scheduling": "INTERRUPT",
			}); err != nil {
				t.Fatalf("WriteJSON(tool_result) failed: %v", err)
			}
			timing := readJSONFrame(t, conn)
			if timing["type"] != "tool_timing" {
				t.Fatalf("expected tool_timing, got %+v", timing)
			}

			_ = conn.Close()
			deadline := time.Now().Add(2 * time.Second)
			for !fake.isClosed() && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}

			fake.mu.Lock()
			resps := append([]genai.LiveSendToolResponseParameters(nil), fake.toolResp...)
			fake.mu.Unlock()

			gotByID := make(map[string]*genai.FunctionResponse)
			for _, batch := range resps {
				for _, r := range batch.FunctionResponses {
					gotByID[r.ID] = r
				}
			}
			pageResp := gotByID["page-1"]
			if pageResp == nil {
				t.Fatalf("missing page-1 FunctionResponse in %+v", gotByID)
			}
			if pageResp.Scheduling != tc.wantScheduling {
				t.Errorf("page-1 FunctionResponse.Scheduling = %q, want %q", pageResp.Scheduling, tc.wantScheduling)
			}

			srvResp := gotByID["srv-1"]
			if srvResp == nil {
				t.Fatalf("missing srv-1 FunctionResponse in %+v", gotByID)
			}
			wantServerSched := genai.FunctionResponseSchedulingWhenIdle
			if tc.wantScheduling == "" {
				wantServerSched = ""
			}
			if srvResp.Scheduling != wantServerSched {
				t.Errorf("srv-1 FunctionResponse.Scheduling = %q, want %q", srvResp.Scheduling, wantServerSched)
			}
		})
	}
}

func TestBridge_ContextUpdatePermissionsAndToolPreservation(t *testing.T) {
	t.Run("denied_by_default_logs_warning_without_prompt_text", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

		fake := newFakeContextUpdateSession()
		done := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(done)
			upgrader := NewOriginPolicy("").Upgrader()
			raw, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			b := NewBridge(r.Context(), NewSafeConn(raw), fake, BridgeConfig{
				Mode:   ModeAudio,
				Logger: logger,
			})
			b.Run()
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		const secretPrompt = "DO_NOT_LOG_THIS_PROMPT_OVERRIDE"
		if err := conn.WriteJSON(map[string]any{
			"type":              "context_update",
			"systemInstruction": secretPrompt,
			"tools":             []map[string]any{{"name": "p1", "description": "d"}},
		}); err != nil {
			t.Fatalf("WriteJSON(context_update) failed: %v", err)
		}
		if err := conn.WriteJSON(map[string]string{"type": "ping"}); err != nil {
			t.Fatalf("WriteJSON(ping) failed: %v", err)
		}
		pong := readJSONFrame(t, conn)
		if pong["type"] != "pong" {
			t.Fatalf("expected pong, got %+v", pong)
		}

		_ = conn.Close()
		<-done

		if got := fake.updates(); len(got) != 0 {
			t.Errorf("disallowed context_update forwarded %d updates, want 0", len(got))
		}
		logs := logBuf.String()
		if strings.Contains(logs, secretPrompt) {
			t.Errorf("slog leaked denied systemInstruction text:\n%s", logs)
		}
		if !strings.Contains(logs, "ignoring disallowed client context_update systemInstruction") {
			t.Errorf("logs missing systemInstruction warning:\n%s", logs)
		}
		if !strings.Contains(logs, "ignoring disallowed client context_update tools") {
			t.Errorf("logs missing tools warning:\n%s", logs)
		}
	})

	t.Run("dynamic_handler_allows_updates_rejects_bad_tools_and_clears_page_tools_preserving_server_and_search", func(t *testing.T) {
		fake := newFakeContextUpdateSession()
		reg := NewFuncRegistry()
		reg.Register(&genai.FunctionDeclaration{Name: "srv_lookup", Description: "server tool"}, func(_ context.Context, _ map[string]any) (map[string]any, error) {
			return map[string]any{"ok": true}, nil
		})

		handler := NewDynamicHandler(DynamicHandlerConfig{
			Connector: &stubConnector{session: fake},
			Defaults: SessionSpec{
				Mode:               ModeAudio,
				Model:              "gemini-4-live",
				EnableGoogleSearch: Bool(true),
			},
			AllowedModels:        []string{"gemini-4-live"},
			ClientOverridePolicy: ClientOverridePolicy{AllowSystemInstruction: true},
			Registry:             reg,
			AllowPageTools:       true,
			PageToolPolicy: PageToolPolicy{
				AllowedNames: map[string]bool{"allowed_page_tool": true},
			},
		})
		srv := httptest.NewServer(handler)
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		if err := conn.WriteJSON(map[string]any{"liveModel": "gemini-4-live"}); err != nil {
			t.Fatalf("WriteJSON(setup) failed: %v", err)
		}
		if info := readJSONFrame(t, conn); info["type"] != "session_info" {
			t.Fatalf("first frame = %+v, want session_info", info)
		}

		// 1. Update systemInstruction ONLY (tools omitted => cu.Tools must be nil).
		if err := conn.WriteJSON(map[string]any{
			"type":              "context_update",
			"systemInstruction": "Speak in haiku.",
		}); err != nil {
			t.Fatalf("WriteJSON(context_update 1) failed: %v", err)
		}
		select {
		case u := <-fake.cuCh:
			if u.SystemInstruction == nil || len(u.SystemInstruction.Parts) != 1 || u.SystemInstruction.Parts[0].Text != "Speak in haiku." {
				t.Errorf("update 1 SystemInstruction = %+v, want 'Speak in haiku.'", u.SystemInstruction)
			}
			if u.Tools != nil {
				t.Errorf("update 1 Tools = %+v, want nil when omitted", u.Tools)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for context_update 1")
		}

		// 2. Update tools with one allowed page tool + one disallowed page tool.
		if err := conn.WriteJSON(map[string]any{
			"type": "context_update",
			"tools": []map[string]any{
				{"name": "allowed_page_tool", "description": "valid page tool", "behavior": "NON_BLOCKING"},
				{"name": "evil_tool", "description": "blocked"},
			},
		}); err != nil {
			t.Fatalf("WriteJSON(context_update 2) failed: %v", err)
		}

		rejFrame := readJSONFrame(t, conn)
		if rejFrame["type"] != "tools_rejected" {
			t.Fatalf("expected tools_rejected frame, got %+v", rejFrame)
		}
		rejectedList, _ := rejFrame["tools"].([]any)
		if len(rejectedList) != 1 || !strings.Contains(rejectedList[0].(string), "evil_tool") {
			t.Errorf("tools_rejected.tools = %+v, want [evil_tool: ...]", rejFrame["tools"])
		}

		select {
		case u := <-fake.cuCh:
			if u.SystemInstruction != nil {
				t.Errorf("update 2 SystemInstruction = %+v, want nil", u.SystemInstruction)
			}
			if u.Tools == nil || len(u.Tools.Tools) != 1 {
				t.Fatalf("update 2 Tools = %+v, want 1 genai.Tool", u.Tools)
			}
			tool := u.Tools.Tools[0]
			if tool.GoogleSearch == nil {
				t.Errorf("update 2 GoogleSearch = nil, want preserved non-nil")
			}
			var gotNames []string
			for _, d := range tool.FunctionDeclarations {
				gotNames = append(gotNames, d.Name)
			}
			if diff := cmp.Diff([]string{"srv_lookup", "allowed_page_tool"}, gotNames); diff != "" {
				t.Errorf("update 2 FunctionDeclarations names mismatch (-want +got):\n%s", diff)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for context_update 2")
		}

		// 3. Explicit empty tools: [] clears page tools while preserving server tools + GoogleSearch.
		if err := conn.WriteJSON(map[string]any{
			"type":  "context_update",
			"tools": []map[string]any{},
		}); err != nil {
			t.Fatalf("WriteJSON(context_update 3) failed: %v", err)
		}
		select {
		case u := <-fake.cuCh:
			if u.Tools == nil || len(u.Tools.Tools) != 1 {
				t.Fatalf("update 3 Tools = %+v, want 1 genai.Tool preserving server + search", u.Tools)
			}
			tool := u.Tools.Tools[0]
			if tool.GoogleSearch == nil {
				t.Errorf("update 3 GoogleSearch = nil, want preserved non-nil")
			}
			var gotNames []string
			for _, d := range tool.FunctionDeclarations {
				gotNames = append(gotNames, d.Name)
			}
			if diff := cmp.Diff([]string{"srv_lookup"}, gotNames); diff != "" {
				t.Errorf("update 3 FunctionDeclarations names mismatch (-want +got):\n%s", diff)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for context_update 3")
		}

		_ = conn.Close()
	})

	t.Run("empty_tools_without_server_tools_or_search_sends_empty_wrapper", func(t *testing.T) {
		fake := newFakeContextUpdateSession()
		done := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(done)
			upgrader := NewOriginPolicy("").Upgrader()
			raw, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			b := NewBridge(r.Context(), NewSafeConn(raw), fake, BridgeConfig{
				Mode:                  ModeAudio,
				AllowClientToolUpdate: true,
			})
			b.Run()
		}))
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		if err := conn.WriteJSON(map[string]any{
			"type":  "context_update",
			"tools": []json.RawMessage{},
		}); err != nil {
			t.Fatalf("WriteJSON(context_update) failed: %v", err)
		}

		select {
		case u := <-fake.cuCh:
			if u.Tools == nil {
				t.Fatalf("Tools = nil, want non-nil empty LiveClientContextUpdateTools")
			}
			if len(u.Tools.Tools) != 0 {
				t.Errorf("Tools.Tools = %+v, want empty", u.Tools.Tools)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for empty tools context_update")
		}

		_ = conn.Close()
		<-done
	})

	t.Run("fixed_handler_always_denies_client_context_updates", func(t *testing.T) {
		fake := newFakeContextUpdateSession()
		handler := NewFixedHandler(FixedHandlerConfig{
			Connector: &stubConnector{session: fake},
			Spec:      SessionSpec{Mode: ModeAudio, Model: "gemini-4-live"},
			Bridge: BridgeConfig{
				// Even if template BridgeConfig sets these, FixedHandler enforces false.
				AllowClientSystemInstructionUpdate: true,
				AllowClientToolUpdate:              true,
			},
		})
		srv := httptest.NewServer(handler)
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		if info := readJSONFrame(t, conn); info["type"] != "session_info" {
			t.Fatalf("first frame = %+v, want session_info", info)
		}
		if err := conn.WriteJSON(map[string]any{
			"type":              "context_update",
			"systemInstruction": "hijack",
			"tools":             []map[string]any{},
		}); err != nil {
			t.Fatalf("WriteJSON(context_update) failed: %v", err)
		}
		if err := conn.WriteJSON(map[string]string{"type": "ping"}); err != nil {
			t.Fatalf("WriteJSON(ping) failed: %v", err)
		}
		if pong := readJSONFrame(t, conn); pong["type"] != "pong" {
			t.Fatalf("expected pong, got %+v", pong)
		}
		_ = conn.Close()

		if got := fake.updates(); len(got) != 0 {
			t.Errorf("FixedHandler forwarded %d context_updates, want 0", len(got))
		}
	})

	t.Run("dynamic_handler_denies_tool_update_when_enable_tool_calling_false", func(t *testing.T) {
		var (
			logMu  sync.Mutex
			rawBuf bytes.Buffer
		)
		logBuf := &lockedLogBuffer{mu: &logMu, buf: &rawBuf}
		logger := slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

		fake := newFakeContextUpdateSession()
		handler := NewDynamicHandler(DynamicHandlerConfig{
			Connector: &stubConnector{session: fake},
			Defaults: SessionSpec{
				Mode:              ModeAudio,
				Model:             "gemini-4-live",
				EnableToolCalling: Bool(false),
			},
			AllowedModels:  []string{"gemini-4-live"},
			AllowPageTools: true,
			Bridge:         BridgeConfig{Logger: logger},
		})
		srv := httptest.NewServer(handler)
		defer srv.Close()

		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatalf("websocket.Dial() failed: %v", err)
		}
		defer func() { _ = conn.Close() }()

		if err := conn.WriteJSON(map[string]any{"liveModel": "gemini-4-live"}); err != nil {
			t.Fatalf("WriteJSON(setup) failed: %v", err)
		}
		if info := readJSONFrame(t, conn); info["type"] != "session_info" {
			t.Fatalf("first frame = %+v, want session_info", info)
		}
		if err := conn.WriteJSON(map[string]any{
			"type": "context_update",
			"tools": []map[string]any{
				{"name": "page_tool", "description": "blocked because EnableToolCalling=false"},
			},
		}); err != nil {
			t.Fatalf("WriteJSON(context_update) failed: %v", err)
		}
		if err := conn.WriteJSON(map[string]string{"type": "ping"}); err != nil {
			t.Fatalf("WriteJSON(ping) failed: %v", err)
		}
		if pong := readJSONFrame(t, conn); pong["type"] != "pong" {
			t.Fatalf("expected pong, got %+v", pong)
		}
		_ = conn.Close()
		srv.Close()

		if got := fake.updates(); len(got) != 0 {
			t.Errorf("DynamicHandler(EnableToolCalling=false) forwarded %d context_updates, want 0", len(got))
		}
		if !strings.Contains(logBuf.String(), "ignoring disallowed client context_update tools") {
			t.Errorf("logs missing disallowed tools warning:\n%s", logBuf.String())
		}
	})
}

func TestBridge_ContextUpdateUnsupportedSessionFailsGracefully(t *testing.T) {
	// fakeLiveSession intentionally implements only Session, NOT ContextUpdateSession.
	fake := newFakeLiveSession()
	done := make(chan struct{})
	var bridgeRef *Bridge
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		upgrader := NewOriginPolicy("").Upgrader()
		raw, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		b := NewBridge(r.Context(), NewSafeConn(raw), fake, BridgeConfig{
			Mode:                               ModeAudio,
			AllowClientSystemInstructionUpdate: true,
		})
		mu.Lock()
		bridgeRef = b
		mu.Unlock()
		b.Run()
	}))
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("websocket.Dial() failed: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// Direct SendContextUpdate must return ErrContextUpdateUnsupported without panicking.
	if err := conn.WriteJSON(map[string]string{"type": "ping"}); err != nil {
		t.Fatalf("WriteJSON(ping) failed: %v", err)
	}
	if pong := readJSONFrame(t, conn); pong["type"] != "pong" {
		t.Fatalf("expected pong, got %+v", pong)
	}
	mu.Lock()
	b := bridgeRef
	mu.Unlock()
	if err := b.SendContextUpdate(genai.LiveClientContextUpdate{}); !errors.Is(err, ErrContextUpdateUnsupported) {
		t.Errorf("Bridge.SendContextUpdate() on unsupported Session err = %v, want ErrContextUpdateUnsupported", err)
	}

	// Browser context_update frame must fail gracefully via Forward -> Shutdown(1011) without crashing.
	if err := conn.WriteJSON(map[string]any{
		"type":              "context_update",
		"systemInstruction": "new instruction",
	}); err != nil {
		t.Fatalf("WriteJSON(context_update) failed: %v", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, closeErr := conn.ReadMessage()
	var ce *websocket.CloseError
	if !errors.As(closeErr, &ce) || ce.Code != websocket.CloseInternalServerErr {
		t.Errorf("unsupported context_update closeErr = %v, want CloseInternalServerErr (1011)", closeErr)
	}

	<-done
	if !fake.isClosed() {
		t.Errorf("upstream session not closed after unsupported context_update failure")
	}
}

func TestBridge_AudioStreamEndForwardedAndSkippedDuringTerminate(t *testing.T) {
	fake := newFakeLiveSession()
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		b := NewBridge(r.Context(), NewSafeConn(c), fake, BridgeConfig{
			Mode: ModeAudio,
		})
		defer b.Shutdown(0, "")
		b.Run()
		close(done)
	}))
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatalf("websocket.Dial() failed: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// 1. Active session forwards {"type": "audio_stream_end"} -> AudioStreamEnd: true.
	if err := conn.WriteJSON(map[string]string{"type": "audio_stream_end"}); err != nil {
		t.Fatalf("WriteJSON(audio_stream_end) failed: %v", err)
	}
	if err := conn.WriteJSON(map[string]string{"type": "ping"}); err != nil {
		t.Fatalf("WriteJSON(ping) failed: %v", err)
	}
	if pong := readJSONFrame(t, conn); pong["type"] != "pong" {
		t.Fatalf("expected pong, got %+v", pong)
	}

	countAudioStreamEnd := func() int {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		n := 0
		for _, rt := range fake.realtime {
			if rt.AudioStreamEnd {
				n++
			}
		}
		return n
	}
	if got := countAudioStreamEnd(); got != 1 {
		t.Fatalf("AudioStreamEnd upstream count before terminate = %d, want 1", got)
	}

	// 2. After control:terminate arms TerminateGate, audio_stream_end is ignored.
	if err := conn.WriteJSON(map[string]string{"type": "control", "action": "terminate"}); err != nil {
		t.Fatalf("WriteJSON(terminate) failed: %v", err)
	}
	if err := conn.WriteJSON(map[string]string{"type": "audio_stream_end"}); err != nil {
		t.Fatalf("WriteJSON(audio_stream_end during terminate) failed: %v", err)
	}
	if err := conn.WriteJSON(map[string]string{"type": "ping"}); err != nil {
		t.Fatalf("WriteJSON(ping 2) failed: %v", err)
	}
	if pong := readJSONFrame(t, conn); pong["type"] != "pong" {
		t.Fatalf("expected second pong, got %+v", pong)
	}
	if got := countAudioStreamEnd(); got != 1 {
		t.Errorf("AudioStreamEnd upstream count after terminate = %d, want 1 (skipped during terminate)", got)
	}

	_ = conn.Close()
	<-done
}
