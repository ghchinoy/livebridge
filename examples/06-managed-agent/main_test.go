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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
	"github.com/ghchinoy/livebridge/managedagent"
)

func redeemBootstrapCookie(t *testing.T, srvURL string, bootstrap *auth.LoopbackBootstrap) *http.Cookie {
	t.Helper()
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Get(bootstrap.BootstrapURL(srvURL))
	if err != nil {
		t.Fatalf("bootstrap GET failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("bootstrap status = %d, want %d", resp.StatusCode, http.StatusSeeOther)
	}
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Errorf("bootstrap Location = %q, want %q", loc, "/")
	}
	for _, c := range resp.Cookies() {
		if c.Name == auth.DefaultBootstrapCookieName {
			if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
				t.Errorf("cookie flags HttpOnly=%v SameSite=%v, want HttpOnly=true SameSite=Strict", c.HttpOnly, c.SameSite)
			}
			return c
		}
	}
	t.Fatalf("bootstrap response missing %q cookie", auth.DefaultBootstrapCookieName)
	return nil
}

func TestManagedAgentVoiceServer_RoutesAndToolDelegation(t *testing.T) {
	sess := &stubSession{
		ch:        make(chan *genai.LiveServerMessage, 8),
		toolResps: make(chan *genai.FunctionResponse, 4),
		done:      make(chan struct{}),
	}
	conn := &stubConnector{s: sess}
	guard := auth.NewServerGuard(auth.ServerGuardConfig{MaxConcurrentSessions: defaultMaxConcurrentSessions})
	bootstrap := guard.Bootstrap()
	srv := httptest.NewServer(newMux(conn, stubRunner{}, livebridge.DefaultModel, "Aoede", managedagent.DefaultAgent, guard))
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

	sessionCookie := redeemBootstrapCookie(t, srv.URL, bootstrap)

	// Authenticated artifact fetch should pass auth.Middleware and reach ArtifactStore (404 for unknown ID).
	artReq, err := http.NewRequest(http.MethodGet, srv.URL+"/api/artifacts/art-00000000000000000000000000000000", nil)
	if err != nil {
		t.Fatalf("http.NewRequest failed: %v", err)
	}
	artReq.AddCookie(sessionCookie)
	artResp, err := http.DefaultClient.Do(artReq)
	if err != nil {
		t.Fatalf("authenticated GET /api/artifacts failed: %v", err)
	}
	_ = artResp.Body.Close()
	if artResp.StatusCode != http.StatusNotFound {
		t.Errorf("authenticated GET /api/artifacts status = %d, want %d", artResp.StatusCode, http.StatusNotFound)
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live"
	wsHeaders := http.Header{"Cookie": {sessionCookie.String()}}
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, wsHeaders)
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

func TestManagedAgentVoiceServer_UnauthenticatedRejected(t *testing.T) {
	conn := &stubConnector{s: &stubSession{
		ch:        make(chan *genai.LiveServerMessage, 4),
		toolResps: make(chan *genai.FunctionResponse, 4),
		done:      make(chan struct{}),
	}}
	guard := auth.NewServerGuard(auth.ServerGuardConfig{MaxConcurrentSessions: defaultMaxConcurrentSessions})
	bootstrap := guard.Bootstrap()
	srv := httptest.NewServer(newMux(conn, stubRunner{}, livebridge.DefaultModel, "Aoede", managedagent.DefaultAgent, guard))
	defer srv.Close()

	// Unauthenticated WebSocket upgrade must fail with 401 Unauthorized.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live"
	_, wsResp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		t.Fatal("unauthenticated websocket.Dial unexpectedly succeeded")
	}
	if wsResp == nil || wsResp.StatusCode != http.StatusUnauthorized {
		status := 0
		if wsResp != nil {
			status = wsResp.StatusCode
		}
		t.Errorf("unauthenticated GET /ws/live status = %d, want %d", status, http.StatusUnauthorized)
	}

	// Unauthenticated artifact fetch must fail with 401 Unauthorized (never reaching ArtifactStore).
	artResp, err := http.Get(srv.URL + "/api/artifacts/art-00000000000000000000000000000000")
	if err != nil {
		t.Fatalf("GET /api/artifacts failed: %v", err)
	}
	_ = artResp.Body.Close()
	if artResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated GET /api/artifacts status = %d, want %d", artResp.StatusCode, http.StatusUnauthorized)
	}

	// Invalid bootstrap token must be rejected with 401 Unauthorized.
	badResp, err := http.Get(srv.URL + "/?bootstrap=invalid-token")
	if err != nil {
		t.Fatalf("GET /?bootstrap=invalid-token failed: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("invalid bootstrap status = %d, want %d", badResp.StatusCode, http.StatusUnauthorized)
	}

	// Redeeming the bootstrap token once succeeds, and replaying it must fail with 401.
	_ = redeemBootstrapCookie(t, srv.URL, bootstrap)
	replayResp, err := http.Get(bootstrap.BootstrapURL(srv.URL))
	if err != nil {
		t.Fatalf("replayed bootstrap GET failed: %v", err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Errorf("replayed bootstrap status = %d, want %d", replayResp.StatusCode, http.StatusUnauthorized)
	}
}

func TestManagedAgentVoiceServer_HostGuardRateLimitAndSessionCap(t *testing.T) {
	sess := &stubSession{
		ch:        make(chan *genai.LiveServerMessage, 8),
		toolResps: make(chan *genai.FunctionResponse, 4),
		done:      make(chan struct{}),
	}
	conn := &stubConnector{s: sess}
	bootstrap := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})

	t.Run("HostGuard rejects DNS-rebinding Host", func(t *testing.T) {
		handler := newMux(conn, stubRunner{}, livebridge.DefaultModel, "Aoede", managedagent.DefaultAgent,
			auth.NewServerGuard(auth.ServerGuardConfig{Bootstrap: bootstrap}),
		)
		req := httptest.NewRequest(http.MethodGet, "http://evil.example/ws/live", nil)
		req.Host = "evil.example"
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusMisdirectedRequest {
			t.Errorf("disallowed Host status = %d, want %d", rr.Code, http.StatusMisdirectedRequest)
		}
	})

	t.Run("SessionCap bounds concurrent WebSocket sessions", func(t *testing.T) {
		bs := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
		srv := httptest.NewServer(newMux(conn, stubRunner{}, livebridge.DefaultModel, "Aoede", managedagent.DefaultAgent,
			auth.NewServerGuard(auth.ServerGuardConfig{
				Bootstrap:             bs,
				MaxConcurrentSessions: 1,
			}),
		))
		defer srv.Close()

		cookie := redeemBootstrapCookie(t, srv.URL, bs)
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live"
		headers := http.Header{"Cookie": {cookie.String()}}

		ws1, _, err := websocket.DefaultDialer.Dial(wsURL, headers)
		if err != nil {
			t.Fatalf("first websocket.Dial failed: %v", err)
		}
		defer func() { _ = ws1.Close() }()

		_ = ws1.SetReadDeadline(time.Now().Add(2 * time.Second))
		var info map[string]any
		if err := ws1.ReadJSON(&info); err != nil {
			t.Fatalf("first ws ReadJSON failed: %v", err)
		}

		_, ws2Resp, err := websocket.DefaultDialer.Dial(wsURL, headers)
		if err == nil {
			t.Fatal("second concurrent websocket.Dial unexpectedly succeeded")
		}
		if ws2Resp == nil || ws2Resp.StatusCode != http.StatusServiceUnavailable {
			status := 0
			if ws2Resp != nil {
				status = ws2Resp.StatusCode
			}
			t.Errorf("second concurrent /ws/live status = %d, want %d", status, http.StatusServiceUnavailable)
		}
	})

	t.Run("IPRateLimiter throttles /ws/live bursts", func(t *testing.T) {
		bs := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
		handler := newMux(conn, stubRunner{}, livebridge.DefaultModel, "Aoede", managedagent.DefaultAgent,
			auth.NewServerGuard(auth.ServerGuardConfig{
				Bootstrap: bs,
				RateLimiter: auth.NewIPRateLimiter(auth.RateLimitConfig{
					RequestsPerMinute: 1,
					Burst:             1,
				}),
			}),
		)

		// First unauthenticated request consumes the single burst token and fails auth (401).
		req1 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8086/ws/live", nil)
		req1.RemoteAddr = "127.0.0.1:12345"
		rr1 := httptest.NewRecorder()
		handler.ServeHTTP(rr1, req1)
		if rr1.Code != http.StatusUnauthorized {
			t.Fatalf("first /ws/live status = %d, want %d", rr1.Code, http.StatusUnauthorized)
		}

		// Immediate second request from the same IP is rate limited (429).
		req2 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8086/ws/live", nil)
		req2.RemoteAddr = "127.0.0.1:12345"
		rr2 := httptest.NewRecorder()
		handler.ServeHTTP(rr2, req2)
		if rr2.Code != http.StatusTooManyRequests {
			t.Errorf("second /ws/live status = %d, want %d", rr2.Code, http.StatusTooManyRequests)
		}
	})
}

func TestManagedAgentVoiceServer_IAPTicketMode(t *testing.T) {
	sess := &stubSession{
		ch:        make(chan *genai.LiveServerMessage, 8),
		toolResps: make(chan *genai.FunctionResponse, 4),
		done:      make(chan struct{}),
	}
	conn := &stubConnector{s: sess}

	stubIAP := auth.AuthenticatorFunc(func(r *http.Request) (auth.Identity, error) {
		if r.Header.Get(auth.DefaultIAPHeader) == "valid-iap-jwt" {
			return auth.Identity{Subject: "user-123", Email: "user@example.com", Provider: "iap"}, nil
		}
		return auth.Identity{}, auth.ErrUnauthenticated
	})
	tickets := auth.NewTicketStore(auth.TicketConfig{})

	srv := httptest.NewServer(newMux(conn, stubRunner{}, livebridge.DefaultModel, "Aoede", managedagent.DefaultAgent,
		auth.NewServerGuard(auth.ServerGuardConfig{
			Authenticator: stubIAP,
			Tickets:       tickets,
		}),
	))
	defer srv.Close()

	// /api/auth-config advertises ticketAuth: true in IAP+ticket mode.
	cfgResp, err := http.Get(srv.URL + "/api/auth-config")
	if err != nil {
		t.Fatalf("GET /api/auth-config failed: %v", err)
	}
	var cfgBody map[string]any
	_ = json.NewDecoder(cfgResp.Body).Decode(&cfgBody)
	_ = cfgResp.Body.Close()
	if cfgResp.StatusCode != http.StatusOK || cfgBody["ticketAuth"] != true {
		t.Fatalf("GET /api/auth-config = %d %+v, want 200 ticketAuth=true", cfgResp.StatusCode, cfgBody)
	}

	// Unauthenticated POST /api/ticket fails with 401.
	unauthResp, err := http.Post(srv.URL+"/api/ticket", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /api/ticket failed: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/ticket status = %d, want %d", unauthResp.StatusCode, http.StatusUnauthorized)
	}

	// Authenticated POST /api/ticket issues a single-use WS ticket.
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/ticket", nil)
	if err != nil {
		t.Fatalf("http.NewRequest failed: %v", err)
	}
	req.Header.Set(auth.DefaultIAPHeader, "valid-iap-jwt")
	ticketResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("authenticated POST /api/ticket failed: %v", err)
	}
	defer func() { _ = ticketResp.Body.Close() }()
	if ticketResp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated POST /api/ticket status = %d, want %d", ticketResp.StatusCode, http.StatusOK)
	}
	var payload struct {
		Ticket string `json:"ticket"`
	}
	if err := json.NewDecoder(ticketResp.Body).Decode(&payload); err != nil || payload.Ticket == "" {
		t.Fatalf("ticket response = %+v (err=%v), want non-empty ticket", payload, err)
	}

	// Connect using ?ticket=<token>.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/live?ticket=" + payload.Ticket
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ticket websocket.Dial failed: %v", err)
	}
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	var info map[string]any
	if err := ws.ReadJSON(&info); err != nil || info["type"] != "session_info" {
		t.Fatalf("first frame = %+v (err=%v), want session_info", info, err)
	}
	_ = ws.Close()

	// Replaying the consumed ticket must fail with 401.
	_, replayResp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		t.Fatal("replayed ticket websocket.Dial unexpectedly succeeded")
	}
	if replayResp == nil || replayResp.StatusCode != http.StatusUnauthorized {
		status := 0
		if replayResp != nil {
			status = replayResp.StatusCode
		}
		t.Errorf("replayed ticket status = %d, want %d", status, http.StatusUnauthorized)
	}
}

func TestResolveBindAddr(t *testing.T) {
	loopbackGuard := auth.NewServerGuard(auth.ServerGuardConfig{})
	t.Setenv(auth.EnvBindAddr, "")
	if got, err := loopbackGuard.ResolveBindAddr("8086"); err != nil || got != "127.0.0.1:8086" {
		t.Errorf("ResolveBindAddr(\"8086\") = (%q, %v), want (127.0.0.1:8086, nil)", got, err)
	}

	t.Setenv(auth.EnvBindAddr, ":9090")
	if _, err := loopbackGuard.ResolveBindAddr("8086"); err == nil {
		t.Error("ResolveBindAddr(:9090) in loopback mode succeeded, want fail-closed error")
	}

	prodGuard := auth.NewServerGuard(auth.ServerGuardConfig{
		Authenticator: auth.AuthenticatorFunc(func(*http.Request) (auth.Identity, error) {
			return auth.Identity{Subject: "user"}, nil
		}),
	})
	if got, err := prodGuard.ResolveBindAddr("8086"); err != nil || got != ":9090" {
		t.Errorf("ResolveBindAddr(:9090) in prod mode = (%q, %v), want (:9090, nil)", got, err)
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
