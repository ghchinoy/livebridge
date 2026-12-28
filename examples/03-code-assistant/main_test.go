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
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
)

func redeemBootstrapClient(t *testing.T, srv *httptest.Server, guard *auth.ServerGuard) (*http.Client, http.Header) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New failed: %v", err)
	}
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Get(guard.BootstrapURL(srv.URL))
	if err != nil {
		t.Fatalf("bootstrap GET failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("bootstrap status = %d, want %d", resp.StatusCode, http.StatusSeeOther)
	}
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("url.Parse failed: %v", err)
	}
	var pairs []string
	for _, c := range jar.Cookies(u) {
		pairs = append(pairs, c.Name+"="+c.Value)
	}
	if len(pairs) == 0 {
		t.Fatal("expected bootstrap cookie")
	}
	return client, http.Header{"Cookie": {strings.Join(pairs, "; ")}}
}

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
	guard := auth.NewServerGuard(auth.ServerGuardConfig{MaxConcurrentSessions: defaultMaxSessions})
	mux, err := newAppHandler(fc, root, diagrams, livebridge.DefaultModel, guard)
	if err != nil {
		t.Fatalf("newAppHandler(%q) failed: %v", root, err)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()

	_, wsHeaders := redeemBootstrapClient(t, srv, guard)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?avatar=Kira"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, wsHeaders)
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

	wsBlockedDOT := `digraph G { n [shape=box, label="", image="/outside/canary.png"] }`
	wsBlockedRes := callTool("call-diagram-blocked", "generate_diagram", map[string]any{
		"dot_code": wsBlockedDOT,
		"filename": "ws_blocked",
	})
	if _, hasErr := wsBlockedRes["error"]; !hasErr {
		t.Errorf("newAppMux generate_diagram(image=) = %+v, want error key", wsBlockedRes)
	}

	wsAllowedDOT := `digraph G { a [label="Docker image service"]; a -> b; }`
	wsAllowedRes := callTool("call-diagram-allowed", "generate_diagram", map[string]any{
		"dot_code": wsAllowedDOT,
		"filename": "ws_allowed",
	})
	if _, hasErr := wsAllowedRes["error"]; hasErr {
		t.Errorf("newAppMux generate_diagram(valid DOT) returned unexpected error: %+v", wsAllowedRes)
	}
}

func TestCodeAssistant_GenerateDiagramRestrictsFileLoading(t *testing.T) {
	root := t.TempDir()
	diagrams := t.TempDir()

	reg, err := buildCodebaseRegistry(root, diagrams)
	if err != nil {
		t.Fatalf("buildCodebaseRegistry(%q, %q) failed: %v", root, diagrams, err)
	}

	blockedCases := []struct {
		name    string
		dotCode string
	}{
		{
			name:    "image_attribute",
			dotCode: `digraph G { n [shape=box, label="", image="/outside/canary.png"] }`,
		},
		{
			name:    "image_attribute_mixed_case_and_spaces",
			dotCode: `digraph G { n [IMAGE   =   "/outside/canary.png"] }`,
		},
		{
			name:    "image_attribute_quoted_name",
			dotCode: `digraph G { n ["image" = "/outside/canary.png"] }`,
		},
		{
			name:    "shapefile_attribute",
			dotCode: `digraph G { n [shape=epsf, shapefile="/outside/canary.ps"] }`,
		},
		{
			name:    "shapefile_attribute_mixed_case",
			dotCode: `digraph G { n [ShapeFile = "/outside/canary.ps"] }`,
		},
		{
			name:    "imagepath_attribute",
			dotCode: `digraph G { imagepath="/outside"; a -> b }`,
		},
		{
			name:    "imagepath_attribute_mixed_case",
			dotCode: `digraph G { IMAGEPATH = "/outside"; a -> b }`,
		},
		{
			name:    "html_img_tag_uppercase",
			dotCode: `digraph G { n [label=<<TABLE><TR><TD><IMG SRC="/outside/canary.png"/></TD></TR></TABLE>>] }`,
		},
		{
			name:    "html_img_tag_lowercase_with_space",
			dotCode: `digraph G { n [label=< < img src="/outside/canary.png" /> >] }`,
		},
		{
			name:    "image_attribute_block_comment_before_equals",
			dotCode: `digraph G { n [image /* bypass */ = "/outside/canary.png"] }`,
		},
		{
			name:    "image_attribute_line_comment_before_equals",
			dotCode: "digraph G { n [image // bypass\n= \"/outside/canary.png\"] }",
		},
		{
			name:    "image_attribute_quoted_string_concat",
			dotCode: `digraph G { n ["im" + "age" = "/outside/canary.png"] }`,
		},
		{
			name:    "image_attribute_quoted_concat_with_comment",
			dotCode: `digraph G { n ["ima" /* split */ + "ge" /* eq */ = "/outside/canary.png"] }`,
		},
		{
			name:    "html_img_tag_with_html_comment",
			dotCode: `digraph G { n [label=<<!-- c --><img src="/outside/canary.png"/> >] }`,
		},
		{
			name:    "html_label_unbalanced_quote_before_comment_bypass",
			dotCode: `digraph G { a [label=<" >]; n [image /* bypass */ = "/outside/canary.png"] }`,
		},
		{
			name:    "html_label_unbalanced_quote_before_concat_bypass",
			dotCode: `digraph G { a [label=<" >]; n ["im" + "age" = "/outside/canary.png"] }`,
		},
		{
			name:    "html_comment_with_quote_before_img",
			dotCode: `digraph G { a [label=<<!-- " --><img src="/outside/canary.png"/>>] }`,
		},
	}

	for _, tc := range blockedCases {
		t.Run(tc.name, func(t *testing.T) {
			res := reg.Execute(t.Context(), "generate_diagram", map[string]any{
				"dot_code": tc.dotCode,
				"filename": tc.name,
			})
			if _, hasErr := res["error"]; !hasErr {
				t.Fatalf("generate_diagram(%s) = %+v, want error key", tc.name, res)
			}
			dotFile := filepath.Join(diagrams, tc.name+".dot")
			if _, statErr := os.Stat(dotFile); !os.IsNotExist(statErr) {
				t.Errorf("generate_diagram(%s) wrote %s despite validation failure", tc.name, dotFile)
			}
		})
	}

	allowedCases := []struct {
		name    string
		dotCode string
	}{
		{
			name:    "basic_digraph",
			dotCode: `digraph G { a -> b; b -> c; }`,
		},
		{
			name:    "prose_mentioning_image",
			dotCode: `digraph G { api [label="Docker image builder"]; api -> registry; }`,
		},
		{
			name:    "html_table_label_with_quoted_attrs",
			dotCode: `digraph G { a [label=<<TABLE BORDER="0"><TR><TD>API Gateway</TD></TR></TABLE>>]; a -> b; }`,
		},
	}

	for _, tc := range allowedCases {
		t.Run(tc.name, func(t *testing.T) {
			res := reg.Execute(t.Context(), "generate_diagram", map[string]any{
				"dot_code": tc.dotCode,
				"filename": tc.name,
			})
			if _, hasErr := res["error"]; hasErr {
				t.Fatalf("generate_diagram(%s) returned unexpected error: %+v", tc.name, res)
			}
			if got, _ := res["dot_code"].(string); got != tc.dotCode {
				t.Errorf("generate_diagram(%s).dot_code = %q, want %q", tc.name, got, tc.dotCode)
			}
		})
	}
}

func TestCodeAssistant_GenerateDiagramHardensDotSubprocess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake dot helper requires POSIX /bin/sh")
	}

	root := t.TempDir()
	diagrams := t.TempDir()
	binDir := t.TempDir()
	recordFile := filepath.Join(t.TempDir(), "dot_env.txt")

	fakeDot := filepath.Join(binDir, "dot")
	script := `#!/bin/sh
set -eu
out=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "-o" ]; then
    out="$arg"
  fi
  prev="$arg"
done
printf 'GV_FILE_PATH=%s\nPWD=%s\nENTRIES=%s\n' "${GV_FILE_PATH:-}" "$(pwd)" "$(ls -A "$(pwd)" | wc -l | tr -d ' ')" > "` + recordFile + `"
printf '\211PNG\r\n\032\n' > "$out"
`
	if err := os.WriteFile(fakeDot, []byte(script), 0o755); err != nil {
		t.Fatalf("os.WriteFile(fake dot) failed: %v", err)
	}

	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GV_FILE_PATH", "/tmp/should-be-overridden")

	reg, err := buildCodebaseRegistry(root, diagrams)
	if err != nil {
		t.Fatalf("buildCodebaseRegistry failed: %v", err)
	}

	res := reg.Execute(t.Context(), "generate_diagram", map[string]any{
		"dot_code": `digraph G { client -> server; }`,
		"filename": "sandbox_check",
	})
	if _, hasErr := res["error"]; hasErr {
		t.Fatalf("generate_diagram returned unexpected error: %+v", res)
	}
	if imgURL, _ := res["image_url"].(string); !strings.HasPrefix(imgURL, "/diagrams/sandbox_check.png?v=") {
		t.Errorf("generate_diagram image_url = %q, want /diagrams/sandbox_check.png?v=... URL", imgURL)
	}
	if _, hasB64 := res["image_base64"]; hasB64 {
		t.Errorf("generate_diagram must not embed image_base64 in FunctionResponse")
	}

	raw, err := os.ReadFile(recordFile)
	if err != nil {
		t.Fatalf("reading fake dot record failed: %v", err)
	}
	kv := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			kv[k] = v
		}
	}

	if got := kv["GV_FILE_PATH"]; got != "" {
		t.Errorf("dot GV_FILE_PATH = %q, want empty (stripped so modern Graphviz does not abort)", got)
	}
	sandboxPWD := kv["PWD"]
	if sandboxPWD == "" || sandboxPWD == diagrams || sandboxPWD == root {
		t.Fatalf("dot working directory = %q, want dedicated sandbox directory", sandboxPWD)
	}
	if kv["ENTRIES"] != "0" {
		t.Errorf("sandbox directory entry count = %q, want \"0\"", kv["ENTRIES"])
	}
	if _, err := os.Stat(sandboxPWD); !os.IsNotExist(err) {
		t.Errorf("sandbox directory %q was not cleaned up after generate_diagram", sandboxPWD)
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

func (s *toolFakeSession) waitForToolResponses(t *testing.T, want int) []*genai.FunctionResponse {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		n := len(s.toolResp)
		if n >= want {
			out := make([]*genai.FunctionResponse, n)
			copy(out, s.toolResp)
			s.mu.Unlock()
			return out
		}
		s.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("timed out waiting for %d upstream FunctionResponses (got %d)", want, len(s.toolResp))
	return nil
}

func makeFakePNG(size int) []byte {
	// Valid 8-byte PNG signature followed by deterministic bytes.
	sig := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	if size < len(sig) {
		size = len(sig)
	}
	buf := make([]byte, size)
	copy(buf, sig)
	for i := len(sig); i < size; i++ {
		buf[i] = byte(i%251 + 1)
	}
	return buf
}

func installFakeDot(t testing.TB, scriptBody string) {
	t.Helper()
	binDir := t.TempDir()
	dotPath := filepath.Join(binDir, "dot")
	if err := os.WriteFile(dotPath, []byte("#!/bin/sh\n"+scriptBody+"\n"), 0o755); err != nil {
		t.Fatalf("os.WriteFile(fake dot) failed: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

const fakeDotCopyScript = `
out=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-o" ]; then
    shift
    out="$1"
  fi
  shift
done
cp -f "$FAKE_DOT_SRC" "$out"
`

func TestCodeAssistant_GenerateDiagramRouteAndPayload(t *testing.T) {
	root := t.TempDir()
	diagrams := t.TempDir()

	dotBytes, err := os.ReadFile(filepath.Join("..", "..", "docs", "assets", "livebridge-architecture.dot"))
	if err != nil {
		t.Fatalf("os.ReadFile(livebridge-architecture.dot) failed: %v", err)
	}
	dotCode := string(dotBytes)

	png20K := makeFakePNG(20 * 1024)
	png500K := makeFakePNG(500 * 1024)
	src20K := filepath.Join(t.TempDir(), "20k.png")
	src500K := filepath.Join(t.TempDir(), "500k.png")
	if err := os.WriteFile(src20K, png20K, 0o644); err != nil {
		t.Fatalf("write src20K: %v", err)
	}
	if err := os.WriteFile(src500K, png500K, 0o644); err != nil {
		t.Fatalf("write src500K: %v", err)
	}

	installFakeDot(t, fakeDotCopyScript)

	sess := &toolFakeSession{recvCh: make(chan *genai.LiveServerMessage, 8), done: make(chan struct{})}
	fc := &toolFakeConnector{session: sess}
	guard := auth.NewServerGuard(auth.ServerGuardConfig{MaxConcurrentSessions: defaultMaxSessions})
	mux, err := newAppHandler(fc, root, diagrams, livebridge.DefaultModel, guard)
	if err != nil {
		t.Fatalf("newAppHandler failed: %v", err)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client, wsHeaders := redeemBootstrapClient(t, srv, guard)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, wsHeaders)
	if err != nil {
		t.Fatalf("websocket.Dial(%q) failed: %v", wsURL, err)
	}
	defer func() { _ = conn.Close() }()

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var info map[string]any
	if err := conn.ReadJSON(&info); err != nil {
		t.Fatalf("read session_info: %v", err)
	}

	runCase := func(callID, srcFile string, wantPNG []byte, wantRespCount int) string {
		t.Helper()
		t.Setenv("FAKE_DOT_SRC", srcFile)
		sess.recvCh <- &genai.LiveServerMessage{
			ToolCall: &genai.LiveServerToolCall{
				FunctionCalls: []*genai.FunctionCall{{
					ID:   callID,
					Name: "generate_diagram",
					Args: map[string]any{
						"dot_code": dotCode,
						"title":    "LiveBridge Architecture",
						"filename": "arch",
					},
				}},
			},
		}

		var toolEvt map[string]any
		if err := conn.ReadJSON(&toolEvt); err != nil || toolEvt["type"] != "tool_call" {
			t.Fatalf("read tool_call frame = %+v (err=%v), want type=\"tool_call\"", toolEvt, err)
		}
		resMap, _ := toolEvt["result"].(map[string]any)
		if _, hasBase64 := resMap["image_base64"]; hasBase64 {
			t.Errorf("browser tool_call frame unexpectedly includes image_base64")
		}
		if resMap["title"] != "LiveBridge Architecture" {
			t.Errorf("browser result.title = %v, want %q", resMap["title"], "LiveBridge Architecture")
		}
		if resMap["dot_code"] != dotCode {
			t.Errorf("browser result.dot_code mismatch")
		}
		imageURL, _ := resMap["image_url"].(string)
		if !strings.HasPrefix(imageURL, "/diagrams/arch.png?v=") {
			t.Fatalf("browser result.image_url = %q, want prefix /diagrams/arch.png?v=", imageURL)
		}

		resps := sess.waitForToolResponses(t, wantRespCount)
		upResp := resps[wantRespCount-1]
		if _, hasBase64 := upResp.Response["image_base64"]; hasBase64 {
			t.Errorf("upstream FunctionResponse unexpectedly includes image_base64")
		}
		if upResp.Response["image_url"] != imageURL {
			t.Errorf("upstream FunctionResponse.image_url = %v, want %q", upResp.Response["image_url"], imageURL)
		}
		marshaled, err := json.Marshal(upResp)
		if err != nil {
			t.Fatalf("json.Marshal(FunctionResponse) failed: %v", err)
		}
		if len(marshaled) >= 4096 {
			t.Errorf("upstream FunctionResponse JSON size = %d bytes, want < 4096 bytes", len(marshaled))
		}

		httpResp, err := client.Get(srv.URL + imageURL)
		if err != nil {
			t.Fatalf("GET %s failed: %v", imageURL, err)
		}
		defer func() { _ = httpResp.Body.Close() }()
		if httpResp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", imageURL, httpResp.StatusCode)
		}
		if ct := httpResp.Header.Get("Content-Type"); ct != "image/png" {
			t.Errorf("GET %s Content-Type = %q, want image/png", imageURL, ct)
		}
		if cc := httpResp.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("GET %s Cache-Control = %q, want no-store", imageURL, cc)
		}
		gotBody, err := io.ReadAll(httpResp.Body)
		if err != nil {
			t.Fatalf("read PNG body: %v", err)
		}
		if !bytes.Equal(gotBody, wantPNG) {
			t.Errorf("GET %s returned %d bytes, want exact %d-byte PNG", imageURL, len(gotBody), len(wantPNG))
		}
		return imageURL
	}

	url1 := runCase("call-diag-20k", src20K, png20K, 1)
	url2 := runCase("call-diag-500k", src500K, png500K, 2)
	if url1 == url2 {
		t.Errorf("repeated generate_diagram with same filename returned identical URL %q, want cache-busted distinct URLs", url1)
	}
}

func TestCodeAssistant_DiagramRouteConfinement(t *testing.T) {
	root := t.TempDir()
	diagrams := t.TempDir()
	outside := t.TempDir()

	const outsideSecret = "OUTSIDE_DIAGRAM_CANARY_SECRET"
	const dotSecret = "digraph secret { a -> b; }"

	outsidePNG := filepath.Join(outside, "canary.png")
	if err := os.WriteFile(outsidePNG, []byte(outsideSecret), 0o644); err != nil {
		t.Fatalf("write outside canary: %v", err)
	}
	validPNG := makeFakePNG(128)
	ownerDiagrams := diagramOwnerDir(diagrams, auth.WithIdentity(t.Context(), auth.Identity{Subject: "loopback", Provider: "loopback-cookie"}))
	if err := os.MkdirAll(ownerDiagrams, 0o700); err != nil {
		t.Fatalf("mkdir ownerDiagrams: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ownerDiagrams, "ok.png"), validPNG, 0o644); err != nil {
		t.Fatalf("write ok.png: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ownerDiagrams, "ok.dot"), []byte(dotSecret), 0o644); err != nil {
		t.Fatalf("write ok.dot: %v", err)
	}
	if err := os.Symlink(outsidePNG, filepath.Join(ownerDiagrams, "escape.png")); err != nil {
		t.Fatalf("symlink escape.png: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(ownerDiagrams, "subdir.png"), 0o755); err != nil {
		t.Fatalf("mkdir subdir.png: %v", err)
	}

	sess := &toolFakeSession{recvCh: make(chan *genai.LiveServerMessage, 1), done: make(chan struct{})}
	fc := &toolFakeConnector{session: sess}
	guard := auth.NewServerGuard(auth.ServerGuardConfig{MaxConcurrentSessions: defaultMaxSessions})
	mux, err := newAppHandler(fc, root, diagrams, livebridge.DefaultModel, guard)
	if err != nil {
		t.Fatalf("newAppHandler failed: %v", err)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client, _ := redeemBootstrapClient(t, srv, guard)

	// Valid PNG succeeds.
	resp, err := client.Get(srv.URL + "/diagrams/ok.png")
	if err != nil {
		t.Fatalf("GET /diagrams/ok.png failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, validPNG) {
		t.Fatalf("GET /diagrams/ok.png = %d (%d bytes), want 200 (%d bytes)", resp.StatusCode, len(body), len(validPNG))
	}

	badPaths := []struct {
		name string
		path string
	}{
		{"dot file", "/diagrams/ok.dot"},
		{"missing png", "/diagrams/nonexistent.png"},
		{"symlink escape", "/diagrams/escape.png"},
		{"directory named png", "/diagrams/subdir.png"},
		{"encoded traversal", "/diagrams/..%2Fcanary.png"},
		{"encoded backslash", "/diagrams/..%5Ccanary.png"},
		{"encoded absolute", "/diagrams/%2Fetc%2Fpasswd.png"},
		{"raw traversal", "/diagrams/../canary.png"},
		{"nested path", "/diagrams/sub/ok.png"},
		{"directory listing", "/diagrams/"},
	}
	for _, tc := range badPaths {
		t.Run(tc.name, func(t *testing.T) {
			r, err := client.Get(srv.URL + tc.path)
			if err != nil {
				t.Fatalf("GET %s failed: %v", tc.path, err)
			}
			b, _ := io.ReadAll(r.Body)
			_ = r.Body.Close()
			if r.StatusCode == http.StatusOK {
				t.Errorf("GET %s returned 200, want error status", tc.path)
			}
			if bytes.Contains(b, []byte(outsideSecret)) || bytes.Contains(b, []byte(dotSecret)) {
				t.Errorf("GET %s leaked forbidden file contents", tc.path)
			}
		})
	}
}

func TestCodeAssistant_GenerateDiagramFallbackAndError(t *testing.T) {
	root := t.TempDir()
	diagrams := t.TempDir()
	reg, err := buildCodebaseRegistry(root, diagrams)
	if err != nil {
		t.Fatalf("buildCodebaseRegistry failed: %v", err)
	}

	t.Run("dot missing fallback", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		res := reg.Execute(t.Context(), "generate_diagram", map[string]any{
			"dot_code": "digraph G { a -> b; }",
			"title":    "Fallback Test",
			"filename": "fallback",
		})
		if _, hasErr := res["error"]; hasErr {
			t.Errorf("unexpected error key: %+v", res)
		}
		if _, hasURL := res["image_url"]; hasURL {
			t.Errorf("unexpected image_url when dot is missing: %+v", res)
		}
		if _, hasB64 := res["image_base64"]; hasB64 {
			t.Errorf("unexpected image_base64 when dot is missing: %+v", res)
		}
		if res["dot_code"] != "digraph G { a -> b; }" {
			t.Errorf("dot_code = %v, want original DOT", res["dot_code"])
		}
	})

	t.Run("graphviz error path", func(t *testing.T) {
		installFakeDot(t, `echo "syntax error in line 1" >&2; exit 1`)
		res := reg.Execute(t.Context(), "generate_diagram", map[string]any{
			"dot_code": "not valid dot",
			"filename": "broken",
		})
		errMsg, _ := res["error"].(string)
		if !strings.Contains(errMsg, "graphviz failed: syntax error in line 1") {
			t.Errorf("error = %q, want graphviz failed message", errMsg)
		}
		if _, hasURL := res["image_url"]; hasURL {
			t.Errorf("unexpected image_url on graphviz failure: %+v", res)
		}
		if res["dot_code"] != "not valid dot" {
			t.Errorf("dot_code = %v, want original DOT", res["dot_code"])
		}
	})
}

func TestCodeAssistant_DiagramPerUserIsolation(t *testing.T) {
	root := t.TempDir()
	diagrams := t.TempDir()
	pngBytes := makeFakePNG(256)
	srcPNG := filepath.Join(t.TempDir(), "user_a.png")
	if err := os.WriteFile(srcPNG, pngBytes, 0o644); err != nil {
		t.Fatalf("write srcPNG: %v", err)
	}
	installFakeDot(t, fakeDotCopyScript)
	t.Setenv("FAKE_DOT_SRC", srcPNG)

	multiUserAuth := auth.AuthenticatorFunc(func(r *http.Request) (auth.Identity, error) {
		user := strings.TrimSpace(r.Header.Get("X-Test-User"))
		if user == "" {
			return auth.Identity{}, auth.ErrUnauthenticated
		}
		return auth.Identity{Subject: user, Provider: "test"}, nil
	})
	guard := auth.NewServerGuard(auth.ServerGuardConfig{
		Authenticator:         multiUserAuth,
		MaxConcurrentSessions: defaultMaxSessions,
	})
	sess := &toolFakeSession{recvCh: make(chan *genai.LiveServerMessage, 4), done: make(chan struct{})}
	fc := &toolFakeConnector{session: sess}
	h, err := newAppHandler(fc, root, diagrams, livebridge.DefaultModel, guard)
	if err != nil {
		t.Fatalf("newAppHandler failed: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	// User A connects and generates private_arch.png.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	connA, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"X-Test-User": {"alice"}})
	if err != nil {
		t.Fatalf("alice websocket.Dial failed: %v", err)
	}
	defer func() { _ = connA.Close() }()
	_ = connA.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := connA.ReadJSON(&info); err != nil {
		t.Fatalf("read session_info: %v", err)
	}
	sess.recvCh <- &genai.LiveServerMessage{
		ToolCall: &genai.LiveServerToolCall{
			FunctionCalls: []*genai.FunctionCall{{
				ID:   "alice-diag",
				Name: "generate_diagram",
				Args: map[string]any{
					"dot_code": "digraph G { alice -> vault; }",
					"filename": "private_arch",
				},
			}},
		},
	}
	var toolEvt map[string]any
	if err := connA.ReadJSON(&toolEvt); err != nil || toolEvt["type"] != "tool_call" {
		t.Fatalf("alice tool_call = %+v (err=%v)", toolEvt, err)
	}
	resMap, _ := toolEvt["result"].(map[string]any)
	imgURL, _ := resMap["image_url"].(string)
	if !strings.HasPrefix(imgURL, "/diagrams/private_arch.png?v=") {
		t.Fatalf("alice image_url = %q, want /diagrams/private_arch.png?v=...", imgURL)
	}

	// Alice can fetch her own diagram (200).
	reqA, _ := http.NewRequest(http.MethodGet, srv.URL+imgURL, nil)
	reqA.Header.Set("X-Test-User", "alice")
	respA, err := http.DefaultClient.Do(reqA)
	if err != nil {
		t.Fatalf("alice GET diagram failed: %v", err)
	}
	_ = respA.Body.Close()
	if respA.StatusCode != http.StatusOK {
		t.Errorf("alice GET %s status = %d, want 200", imgURL, respA.StatusCode)
	}

	// Bob must get 404 when requesting Alice's diagram.
	reqB, _ := http.NewRequest(http.MethodGet, srv.URL+imgURL, nil)
	reqB.Header.Set("X-Test-User", "bob")
	respB, err := http.DefaultClient.Do(reqB)
	if err != nil {
		t.Fatalf("bob GET diagram failed: %v", err)
	}
	_ = respB.Body.Close()
	if respB.StatusCode != http.StatusNotFound {
		t.Errorf("bob GET alice's diagram status = %d, want 404", respB.StatusCode)
	}
}

func TestPruneDiagramsDir(t *testing.T) {
	dir := t.TempDir()
	baseTime := time.Now().Add(-10 * time.Minute)
	names := []string{"d1", "d2", "d3", "d4"}
	for i, name := range names {
		png := filepath.Join(dir, name+".png")
		dot := filepath.Join(dir, name+".dot")
		if err := os.WriteFile(png, makeFakePNG(32), 0o644); err != nil {
			t.Fatalf("write %s: %v", png, err)
		}
		if err := os.WriteFile(dot, []byte("digraph {}"), 0o644); err != nil {
			t.Fatalf("write %s: %v", dot, err)
		}
		mt := baseTime.Add(time.Duration(i) * time.Minute)
		_ = os.Chtimes(png, mt, mt)
		_ = os.Chtimes(dot, mt, mt)
	}

	pruneDiagramsDir(dir, 2)

	for _, removed := range []string{"d1.png", "d1.dot", "d2.png", "d2.dot"} {
		if _, err := os.Stat(filepath.Join(dir, removed)); !os.IsNotExist(err) {
			t.Errorf("expected %s to be pruned, stat err = %v", removed, err)
		}
	}
	for _, kept := range []string{"d3.png", "d3.dot", "d4.png", "d4.dot"} {
		if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
			t.Errorf("expected %s to be kept, stat err = %v", kept, err)
		}
	}
}

func BenchmarkGenerateDiagramFunctionResponseMarshal(b *testing.B) {
	dotBytes, err := os.ReadFile(filepath.Join("..", "..", "docs", "assets", "livebridge-architecture.dot"))
	if err != nil {
		b.Fatalf("read dot: %v", err)
	}
	dotCode := string(dotBytes)
	installFakeDot(b, fakeDotCopyScript)

	for _, tc := range []struct {
		name string
		size int
	}{
		{"20KiB_PNG", 20 * 1024},
		{"500KiB_PNG", 500 * 1024},
	} {
		b.Run(tc.name, func(b *testing.B) {
			src := filepath.Join(b.TempDir(), tc.name+".png")
			if err := os.WriteFile(src, makeFakePNG(tc.size), 0o644); err != nil {
				b.Fatalf("write png: %v", err)
			}
			b.Setenv("FAKE_DOT_SRC", src)

			reg, err := buildCodebaseRegistry(b.TempDir(), b.TempDir())
			if err != nil {
				b.Fatalf("buildCodebaseRegistry: %v", err)
			}
			res := reg.Execute(b.Context(), "generate_diagram", map[string]any{
				"dot_code": dotCode,
				"title":    "LiveBridge Architecture",
				"filename": "livebridge-architecture",
			})
			fr := &genai.FunctionResponse{
				ID:       "call-bench",
				Name:     "generate_diagram",
				Response: res,
			}
			var lastLen int
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				data, err := json.Marshal(fr)
				if err != nil {
					b.Fatal(err)
				}
				lastLen = len(data)
			}
			b.ReportMetric(float64(lastLen), "payload_bytes")
		})
	}
}

func TestCodeAssistant_AuthLoopbackHostGuardAndScopedSessionCap(t *testing.T) {
	t.Setenv(auth.EnvBindAddr, "")
	root := t.TempDir()
	diagrams := t.TempDir()
	sess := &toolFakeSession{recvCh: make(chan *genai.LiveServerMessage, 4), done: make(chan struct{})}
	fc := &toolFakeConnector{session: sess}

	guard := auth.NewServerGuard(auth.ServerGuardConfig{MaxConcurrentSessions: 1})
	if got, err := guard.ResolveBindAddr("8083"); err != nil || got != "127.0.0.1:8083" {
		t.Fatalf("ResolveBindAddr(\"8083\") = (%q, %v), want (127.0.0.1:8083, nil)", got, err)
	}

	handler, err := newAppHandler(fc, root, diagrams, livebridge.DefaultModel, guard)
	if err != nil {
		t.Fatalf("newAppHandler failed: %v", err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()

	// Foreign Host header must be rejected with 421 Misdirected Request.
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/", nil)
	if err != nil {
		t.Fatalf("http.NewRequest failed: %v", err)
	}
	req.Host = "evil.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET / with foreign host failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("foreign Host status = %d, want %d", resp.StatusCode, http.StatusMisdirectedRequest)
	}

	// Default LoopbackBootstrap rejects unauthenticated HTTP and WS requests with 401 without consuming SessionCap.
	for _, path := range []string{"/", "/livebridge.js"} {
		unauthResp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("unauthenticated GET %s failed: %v", path, err)
		}
		_ = unauthResp.Body.Close()
		if unauthResp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s = %d, want 401", path, unauthResp.StatusCode)
		}
	}
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	_, unauthWS, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil || unauthWS == nil || unauthWS.StatusCode != http.StatusUnauthorized {
		status := 0
		if unauthWS != nil {
			status = unauthWS.StatusCode
		}
		t.Fatalf("unauthenticated WS status = %d (err=%v), want 401", status, err)
	}

	// Redeem single-use bootstrap cookie, then open 1 WebSocket session to saturate SessionCap(1).
	client, wsHeaders := redeemBootstrapClient(t, srv, guard)
	conn1, _, err := websocket.DefaultDialer.Dial(wsURL, wsHeaders)
	if err != nil {
		t.Fatalf("first websocket.Dial failed: %v", err)
	}
	defer func() { _ = conn1.Close() }()

	_ = conn1.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := conn1.ReadJSON(&info); err != nil {
		t.Fatalf("read session_info: %v", err)
	}

	// Second concurrent authenticated WebSocket upgrade must be rejected with 503 Service Unavailable.
	_, wsResp, err := websocket.DefaultDialer.Dial(wsURL, wsHeaders)
	if err == nil {
		t.Fatal("expected second concurrent WebSocket dial to fail under SessionCap(1)")
	}
	if wsResp == nil || wsResp.StatusCode != http.StatusServiceUnavailable {
		status := 0
		if wsResp != nil {
			status = wsResp.StatusCode
		}
		t.Fatalf("second WS status = %d, want %d", status, http.StatusServiceUnavailable)
	}

	// Authenticated static routes must NOT consume SessionCap slots while WS is saturated.
	for _, path := range []string{"/", "/livebridge.js"} {
		r, err := client.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Errorf("GET %s while WS cap saturated = %d, want 200", path, r.StatusCode)
		}
	}
}

func TestGenerateDiagram_RejectsSymlinkTarget(t *testing.T) {
	root := t.TempDir()
	diagrams := t.TempDir()
	outside := filepath.Join(t.TempDir(), "canary.txt")
	if err := os.WriteFile(outside, []byte("untouched"), 0o600); err != nil {
		t.Fatalf("write canary: %v", err)
	}
	ownerDir := diagramOwnerDir(diagrams, t.Context())
	if err := os.MkdirAll(ownerDir, 0o700); err != nil {
		t.Fatalf("mkdir ownerDir: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(ownerDir, "escape.dot")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	reg, err := buildCodebaseRegistry(root, diagrams)
	if err != nil {
		t.Fatalf("buildCodebaseRegistry: %v", err)
	}
	res := reg.Execute(t.Context(), "generate_diagram", map[string]any{
		"dot_code": "digraph G { a -> b; }",
		"filename": "escape",
	})
	if errMsg, _ := res["error"].(string); !strings.Contains(errMsg, "symlink") {
		t.Fatalf("generate_diagram symlink result = %+v, want symlink rejection error", res)
	}
	got, err := os.ReadFile(outside)
	if err != nil {
		t.Fatalf("read canary: %v", err)
	}
	if string(got) != "untouched" {
		t.Fatalf("canary file overwritten: got %q, want %q", string(got), "untouched")
	}
}
