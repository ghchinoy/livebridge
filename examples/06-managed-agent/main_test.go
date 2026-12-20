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
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/managedagent"
)

func TestManagedAgentVoiceServer_RoutesAndToolDelegation(t *testing.T) {
	sess := &stubSession{
		ch:        make(chan *genai.LiveServerMessage, 8),
		toolResps: make(chan *genai.FunctionResponse, 4),
		done:      make(chan struct{}),
	}
	conn := &stubConnector{s: sess}
	srv := httptest.NewServer(newMux(conn, stubRunner{}, livebridge.DefaultModel, "Aoede", managedagent.DefaultAgent))
	defer srv.Close()

	for _, path := range []string{"/", "/livebridge.js"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("http.Get(%q) failed: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %q status = %d, want %d", path, resp.StatusCode, http.StatusOK)
		}
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live"
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial(%q) failed: %v", wsURL, err)
	}
	defer func() { _ = ws.Close() }()

	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := ws.ReadJSON(&info); err != nil || info["type"] != "session_info" {
		t.Fatalf("first frame = %+v (err=%v), want session_info", info, err)
	}

	sess.ch <- &genai.LiveServerMessage{SetupComplete: &genai.LiveServerSetupComplete{}}
	sess.ch <- &genai.LiveServerMessage{
		ToolCall: &genai.LiveServerToolCall{
			FunctionCalls: []*genai.FunctionCall{{
				ID:   "call-1",
				Name: managedagent.ToolDelegateSandboxTask,
				Args: map[string]any{"task": "compute 2+2"},
			}},
		},
	}

	select {
	case resp := <-sess.toolResps:
		if resp.Response["status"] != "completed" || resp.Response["output"] != "4" {
			t.Errorf("tool response = %+v, want status=completed output=4", resp.Response)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sandbox tool response")
	}

	steps := make(map[string]map[string]any)
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	for len(steps) < 3 {
		var frame map[string]any
		if err := ws.ReadJSON(&frame); err != nil {
			t.Fatalf("reading sandbox_step frames failed (got %v): %v", steps, err)
		}
		if frame["type"] != "sandbox_step" {
			continue
		}
		if kind, ok := frame["kind"].(string); ok {
			steps[kind] = frame
		}
	}

	if detail, _ := steps["queued"]["detail"].(string); !strings.Contains(detail, managedagent.DefaultAgent) {
		t.Errorf("queued sandbox_step = %+v, want detail containing %q", steps["queued"], managedagent.DefaultAgent)
	}
	if detail, _ := steps["running"]["detail"].(string); detail != "Running Python" {
		t.Errorf("running sandbox_step = %+v, want detail %q", steps["running"], "Running Python")
	}
	if detail, _ := steps["completed"]["detail"].(string); detail != "Sandbox interaction completed" {
		t.Errorf("completed sandbox_step = %+v, want detail %q", steps["completed"], "Sandbox interaction completed")
	}
	if out, _ := steps["completed"]["output"].(string); out != "4" {
		t.Errorf("completed sandbox_step output = %q, want %q", out, "4")
	}
}

type stubSession struct {
	ch        chan *genai.LiveServerMessage
	toolResps chan *genai.FunctionResponse
	done      chan struct{}
}

func (s *stubSession) SendRealtimeInput(genai.LiveSendRealtimeInputParameters) error { return nil }
func (s *stubSession) SendToolResponse(p genai.LiveSendToolResponseParameters) error {
	for _, r := range p.FunctionResponses {
		s.toolResps <- r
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
	select {
	case <-s.done:
	default:
		close(s.done)
	}
	return nil
}

type stubConnector struct{ s *stubSession }

func (c *stubConnector) Connect(context.Context, string, string, *genai.LiveConnectConfig) (livebridge.Session, error) {
	return c.s, nil
}

type stubRunner struct{}

func (stubRunner) RunStream(_ context.Context, _ managedagent.RunRequest, onStep managedagent.StepFunc) (managedagent.Result, error) {
	if onStep != nil {
		onStep(managedagent.Step{Kind: "running", Summary: "Running Python"})
	}
	return managedagent.Result{
		InteractionID: "int-1",
		EnvironmentID: "env-1",
		OutputText:    "4",
	}, nil
}

func (stubRunner) Cancel(context.Context, string) error { return nil }
