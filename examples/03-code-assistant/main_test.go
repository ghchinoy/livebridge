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
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"

	"github.com/ghchinoy/livebridge"
)

func TestCodeAssistant_ConfinementToolsAndAvatarQuery(t *testing.T) {
	root := t.TempDir()
	diagrams := t.TempDir()
	outside := t.TempDir()

	if err := os.WriteFile(filepath.Join(root, "hello.go"), []byte("package demo\n"), 0o644); err != nil {
		t.Fatalf("os.WriteFile(hello.go) failed: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0o755); err != nil {
		t.Fatalf("os.MkdirAll(pkg) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "util.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatalf("os.WriteFile(pkg/util.go) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(strings.Repeat("a", maxReadBytes+50)), 0o644); err != nil {
		t.Fatalf("os.WriteFile(large.txt) failed: %v", err)
	}
	if err := os.Symlink("hello.go", filepath.Join(root, "in_root_link")); err != nil {
		t.Fatalf("os.Symlink(in_root_link) failed: %v", err)
	}

	const canarySecret = "OUTSIDE_CANARY_SECRET_TOKEN"
	outsideFile := filepath.Join(outside, "canary.txt")
	if err := os.WriteFile(outsideFile, []byte(canarySecret), 0o644); err != nil {
		t.Fatalf("os.WriteFile(canary.txt) failed: %v", err)
	}
	outsideSub := filepath.Join(outside, "secret_dir")
	if err := os.MkdirAll(outsideSub, 0o755); err != nil {
		t.Fatalf("os.MkdirAll(secret_dir) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outsideSub, "hidden.txt"), []byte(canarySecret), 0o644); err != nil {
		t.Fatalf("os.WriteFile(hidden.txt) failed: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(root, "canary_link")); err != nil {
		t.Fatalf("os.Symlink(canary_link) failed: %v", err)
	}
	if err := os.Symlink(outsideSub, filepath.Join(root, "outside_dir_link")); err != nil {
		t.Fatalf("os.Symlink(outside_dir_link) failed: %v", err)
	}

	reg, err := buildCodebaseRegistry(root, diagrams)
	if err != nil {
		t.Fatalf("buildCodebaseRegistry(%q, %q) failed: %v", root, diagrams, err)
	}

	for _, badPath := range []string{"../secret.txt", "/etc/passwd", `\etc\passwd`, `C:\Windows\win.ini`} {
		escapeRes := reg.Execute(t.Context(), "read_file", map[string]any{"path": badPath})
		if _, hasErr := escapeRes["error"]; !hasErr {
			t.Errorf("FuncRegistry.Execute(read_file, %q) = %+v, want error key", badPath, escapeRes)
		}
		listEscapeRes := reg.Execute(t.Context(), "list_directory", map[string]any{"path": badPath})
		if _, hasErr := listEscapeRes["error"]; !hasErr {
			t.Errorf("FuncRegistry.Execute(list_directory, %q) = %+v, want error key", badPath, listEscapeRes)
		}
	}

	inRootLinkRes := reg.Execute(t.Context(), "read_file", map[string]any{"path": "in_root_link"})
	if got := inRootLinkRes["content"]; got != "package demo\n" {
		t.Errorf("read_file(\"in_root_link\").content = %+v, want %q", inRootLinkRes, "package demo\n")
	}

	truncRes := reg.Execute(t.Context(), "read_file", map[string]any{"path": "large.txt"})
	if truncRes["truncated"] != true {
		t.Errorf("read_file(\"large.txt\").truncated = %v, want true", truncRes["truncated"])
	}
	if content, _ := truncRes["content"].(string); !strings.HasSuffix(content, "\n...[truncated]") {
		t.Errorf("read_file(\"large.txt\").content missing truncation suffix")
	}

	sess := &toolFakeSession{recvCh: make(chan *genai.LiveServerMessage, 8), done: make(chan struct{})}
	fc := &toolFakeConnector{session: sess}
	mux, err := newAppMux(fc, root, diagrams, livebridge.DefaultModel)
	if err != nil {
		t.Fatalf("newAppMux(%q) failed: %v", root, err)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?avatar=Kira"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial(%q) failed: %v", wsURL, err)
	}
	defer func() { _ = conn.Close() }()

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := conn.ReadJSON(&info); err != nil || info["mode"] != "avatar" {
		t.Fatalf("newAppMux(/ws?avatar=Kira) session_info = %+v (err=%v), want mode=\"avatar\"", info, err)
	}

	callTool := func(id, name string, args map[string]any) map[string]any {
		t.Helper()
		sess.recvCh <- &genai.LiveServerMessage{
			ToolCall: &genai.LiveServerToolCall{
				FunctionCalls: []*genai.FunctionCall{{
					ID:   id,
					Name: name,
					Args: args,
				}},
			},
		}
		var toolEvt map[string]any
		if err := conn.ReadJSON(&toolEvt); err != nil || toolEvt["type"] != "tool_call" {
			t.Fatalf("newAppMux(%s %v) frame = %+v (err=%v), want type=\"tool_call\"", name, args, toolEvt, err)
		}
		resMap, _ := toolEvt["result"].(map[string]any)
		return resMap
	}

	resMap := callTool("call-read-1", "read_file", map[string]any{"path": "hello.go"})
	if got := resMap["content"]; got != "package demo\n" {
		t.Errorf("read_file(\"hello.go\").content = %q, want %q", got, "package demo\n")
	}

	listRootRes := callTool("call-list-root", "list_directory", map[string]any{"path": "."})
	if _, hasErr := listRootRes["error"]; hasErr {
		t.Errorf("list_directory(\".\") returned unexpected error: %+v", listRootRes)
	}

	listSubRes := callTool("call-list-sub", "list_directory", map[string]any{"path": "pkg"})
	if _, hasErr := listSubRes["error"]; hasErr {
		t.Errorf("list_directory(\"pkg\") returned unexpected error: %+v", listSubRes)
	}

	readSymlinkRes := callTool("call-read-symlink", "read_file", map[string]any{"path": "canary_link"})
	if _, hasErr := readSymlinkRes["error"]; !hasErr {
		t.Errorf("read_file(\"canary_link\") = %+v, want error key", readSymlinkRes)
	}
	if content, _ := readSymlinkRes["content"].(string); strings.Contains(content, canarySecret) {
		t.Errorf("read_file(\"canary_link\") leaked outside canary content")
	}

	listSymlinkRes := callTool("call-list-symlink", "list_directory", map[string]any{"path": "outside_dir_link"})
	if _, hasErr := listSymlinkRes["error"]; !hasErr {
		t.Errorf("list_directory(\"outside_dir_link\") = %+v, want error key", listSymlinkRes)
	}
	if entries, ok := listSymlinkRes["entries"].([]any); ok && len(entries) > 0 {
		t.Errorf("list_directory(\"outside_dir_link\") leaked outside directory entries: %+v", entries)
	}
}

type toolFakeSession struct {
	mu       sync.Mutex
	recvCh   chan *genai.LiveServerMessage
	toolResp []*genai.FunctionResponse
	done     chan struct{}
}

func (s *toolFakeSession) SendRealtimeInput(genai.LiveSendRealtimeInputParameters) error {
	return nil
}

func (s *toolFakeSession) SendToolResponse(p genai.LiveSendToolResponseParameters) error {
	s.mu.Lock()
	s.toolResp = append(s.toolResp, p.FunctionResponses...)
	s.mu.Unlock()
	return nil
}

func (s *toolFakeSession) Receive() (*genai.LiveServerMessage, error) {
	select {
	case m := <-s.recvCh:
		return m, nil
	case <-s.done:
		return nil, io.EOF
	}
}

func (s *toolFakeSession) Close() error {
	select {
	case <-s.done:
	default:
		close(s.done)
	}
	return nil
}

type toolFakeConnector struct {
	mu      sync.Mutex
	session *toolFakeSession
	lastCfg *genai.LiveConnectConfig
}

func (c *toolFakeConnector) Connect(_ context.Context, _, _ string, cfg *genai.LiveConnectConfig) (livebridge.Session, error) {
	c.mu.Lock()
	c.lastCfg = cfg
	c.mu.Unlock()
	return c.session, nil
}
