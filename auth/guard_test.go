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

package auth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestNewServerGuardFromEnv_Modes(t *testing.T) {
	t.Run("defaults to loopback-bootstrap when env unset", func(t *testing.T) {
		t.Setenv(EnvIAPAudience, "")
		t.Setenv(EnvTicketHMACSecret, "")

		g, err := NewServerGuardFromEnv(ServerGuardConfig{MaxConcurrentSessions: 12})
		if err != nil {
			t.Fatalf("NewServerGuardFromEnv() unexpected error: %v", err)
		}
		if g.Mode() != AuthModeLoopback || !g.IsLoopbackMode() {
			t.Fatalf("Mode=%q IsLoopbackMode=%v, want %q / true", g.Mode(), g.IsLoopbackMode(), AuthModeLoopback)
		}
		if g.Bootstrap() == nil || g.Tickets() != nil {
			t.Fatalf("Bootstrap=%v Tickets=%v, want non-nil / nil", g.Bootstrap(), g.Tickets())
		}
		if g.SessionCap().Max() != 12 {
			t.Errorf("SessionCap().Max() = %d, want 12", g.SessionCap().Max())
		}
	})

	t.Run("selects ticket mode when only TICKET_HMAC_SECRET is set", func(t *testing.T) {
		t.Setenv(EnvIAPAudience, "")
		t.Setenv(EnvTicketHMACSecret, "shared-secret")

		g, err := NewServerGuardFromEnv()
		if err != nil {
			t.Fatalf("NewServerGuardFromEnv() unexpected error: %v", err)
		}
		if g.Mode() != AuthModeTicket || g.IsLoopbackMode() {
			t.Fatalf("Mode=%q IsLoopbackMode=%v, want %q / false", g.Mode(), g.IsLoopbackMode(), AuthModeTicket)
		}
		if g.Tickets() == nil || g.Bootstrap() != nil {
			t.Fatalf("Tickets=%v Bootstrap=%v, want non-nil / nil", g.Tickets(), g.Bootstrap())
		}
	})

	t.Run("selects iap mode when only IAP_AUDIENCE is set", func(t *testing.T) {
		t.Setenv(EnvIAPAudience, "/projects/123/global/backendServices/456")
		t.Setenv(EnvTicketHMACSecret, "")

		g, err := NewServerGuardFromEnv()
		if err != nil {
			t.Fatalf("NewServerGuardFromEnv() unexpected error: %v", err)
		}
		if g.Mode() != AuthModeIAP || g.IsLoopbackMode() {
			t.Fatalf("Mode=%q IsLoopbackMode=%v, want %q / false", g.Mode(), g.IsLoopbackMode(), AuthModeIAP)
		}
		if g.Tickets() != nil {
			t.Errorf("Tickets = %v, want nil", g.Tickets())
		}
	})

	t.Run("fails closed when RequireTicketSecretWithIAP is set without TICKET_HMAC_SECRET", func(t *testing.T) {
		t.Setenv(EnvIAPAudience, "/projects/123/global/backendServices/456")
		t.Setenv(EnvTicketHMACSecret, "")

		if _, err := NewServerGuardFromEnv(ServerGuardConfig{RequireTicketSecretWithIAP: true}); err == nil {
			t.Fatal("expected error when RequireTicketSecretWithIAP=true and TICKET_HMAC_SECRET is unset")
		}
	})

	t.Run("selects iap+ticket when both IAP_AUDIENCE and TICKET_HMAC_SECRET are set", func(t *testing.T) {
		t.Setenv(EnvIAPAudience, "/projects/123/global/backendServices/456")
		t.Setenv(EnvTicketHMACSecret, "shared-secret")

		g, err := NewServerGuardFromEnv()
		if err != nil {
			t.Fatalf("NewServerGuardFromEnv() unexpected error: %v", err)
		}
		if g.Mode() != AuthModeIAPTicket || g.IsLoopbackMode() {
			t.Fatalf("Mode=%q IsLoopbackMode=%v, want %q / false", g.Mode(), g.IsLoopbackMode(), AuthModeIAPTicket)
		}
		if g.Tickets() == nil {
			t.Fatal("Tickets = nil, want non-nil")
		}
	})
}

func TestServerGuard_ResolveBindAddr(t *testing.T) {
	loopbackGuard := NewServerGuard(ServerGuardConfig{})
	prodGuard := NewServerGuard(ServerGuardConfig{
		Authenticator: AuthenticatorFunc(func(*http.Request) (Identity, error) {
			return Identity{Subject: "user"}, nil
		}),
	})

	t.Run("defaults to loopback addr with explicit port or PORT env", func(t *testing.T) {
		t.Setenv(EnvBindAddr, "")
		t.Setenv("PORT", "9091")

		got, err := loopbackGuard.ResolveBindAddr("8083")
		if err != nil || got != "127.0.0.1:8083" {
			t.Fatalf("ResolveBindAddr(8083) = (%q, %v), want (127.0.0.1:8083, nil)", got, err)
		}
		gotEnv, err := loopbackGuard.ResolveBindAddr("")
		if err != nil || gotEnv != "127.0.0.1:9091" {
			t.Fatalf("ResolveBindAddr(\"\") = (%q, %v), want (127.0.0.1:9091, nil)", gotEnv, err)
		}
	})

	t.Run("allows explicit loopback BIND_ADDR without prod auth", func(t *testing.T) {
		for _, addr := range []string{"127.0.0.1:9000", "[::1]:9000", "localhost:9000"} {
			t.Setenv(EnvBindAddr, addr)
			got, err := loopbackGuard.ResolveBindAddr("8080")
			if err != nil || got != addr {
				t.Errorf("ResolveBindAddr(%q) = (%q, %v), want (%q, nil)", addr, got, err, addr)
			}
		}
	})

	t.Run("rejects non-loopback BIND_ADDR in loopback mode", func(t *testing.T) {
		for _, addr := range []string{":8080", "0.0.0.0:8080", "[::]:8080", "192.168.1.5:8080"} {
			t.Setenv(EnvBindAddr, addr)
			if _, err := loopbackGuard.ResolveBindAddr("8080"); err == nil {
				t.Errorf("ResolveBindAddr(%q) in loopback mode succeeded, want error", addr)
			}
		}
	})

	t.Run("allows non-loopback BIND_ADDR with prod auth", func(t *testing.T) {
		t.Setenv(EnvBindAddr, ":8080")
		got, err := prodGuard.ResolveBindAddr("8080")
		if err != nil || got != ":8080" {
			t.Fatalf("ResolveBindAddr(:8080) in prod mode = (%q, %v), want (:8080, nil)", got, err)
		}
	})
}

func TestServerGuard_LoopbackFlowHostGuardAndScopedSessionCap(t *testing.T) {
	guard := NewServerGuard(ServerGuardConfig{
		MaxConcurrentSessions: 1,
	})

	var notice bytes.Buffer
	guard.PrintStartupNotice(&notice, "Demo App", "127.0.0.1:8083")
	if !strings.Contains(notice.String(), "http://127.0.0.1:8083/?bootstrap=") {
		t.Errorf("PrintStartupNotice output = %q, want bootstrap URL", notice.String())
	}

	wsEntered := make(chan struct{})
	wsRelease := make(chan struct{})
	var closeOnce sync.Once
	releaseWS := func() { closeOnce.Do(func() { close(wsRelease) }) }
	defer releaseWS()

	mux := http.NewServeMux()
	guard.MountAuthRoutes(mux)
	mux.Handle("GET /{$}", guard.ProtectHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("index"))
	})))
	mux.Handle("GET /ws", guard.ProtectWS(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case wsEntered <- struct{}{}:
		default:
		}
		<-wsRelease
		w.WriteHeader(http.StatusOK)
	})))

	srv := httptest.NewServer(guard.GuardMux(mux))
	defer srv.Close()

	// 1. Disallowed Host header rejected with 421 Misdirected Request.
	badHostReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/", nil)
	badHostReq.Host = "evil.example"
	badHostResp, err := http.DefaultClient.Do(badHostReq)
	if err != nil {
		t.Fatalf("bad host request failed: %v", err)
	}
	_ = badHostResp.Body.Close()
	if badHostResp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("disallowed Host status = %d, want %d", badHostResp.StatusCode, http.StatusMisdirectedRequest)
	}

	// 2. Unauthenticated GET / and GET /ws fail with 401 without consuming SessionCap.
	for _, path := range []string{"/", "/ws"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("unauthenticated GET %s failed: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s status = %d, want %d", path, resp.StatusCode, http.StatusUnauthorized)
		}
	}
	if guard.SessionCap().Active() != 0 {
		t.Fatalf("SessionCap().Active() = %d after unauthenticated requests, want 0", guard.SessionCap().Active())
	}

	// 3. Redeem single-use bootstrap token via /api/bootstrap (Vite proxy path).
	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	bootResp, err := client.Get(srv.URL + guard.BootstrapPath() + "?" + DefaultBootstrapQueryParam + "=" + guard.Bootstrap().BootstrapToken())
	if err != nil {
		t.Fatalf("GET /api/bootstrap failed: %v", err)
	}
	_ = bootResp.Body.Close()
	if bootResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("bootstrap status = %d, want %d", bootResp.StatusCode, http.StatusSeeOther)
	}

	// Replaying the consumed token fails with 401.
	replayResp, err := http.Get(guard.BootstrapURL(srv.URL))
	if err != nil {
		t.Fatalf("replay GET failed: %v", err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bootstrap replay status = %d, want %d", replayResp.StatusCode, http.StatusUnauthorized)
	}

	// 4. Hold 1 active authenticated WS session; 2nd WS gets 503 while GET / stays 200.
	wsDone := make(chan int, 1)
	go func() {
		r, err := client.Get(srv.URL + "/ws")
		if err != nil {
			wsDone <- 0
			return
		}
		_ = r.Body.Close()
		wsDone <- r.StatusCode
	}()
	<-wsEntered

	// Unauthenticated WS while saturated must STILL return 401 (auth outside SessionCap).
	unauthSat, err := http.Get(srv.URL + "/ws")
	if err != nil {
		t.Fatalf("unauthenticated saturated GET /ws failed: %v", err)
	}
	_ = unauthSat.Body.Close()
	if unauthSat.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated saturated GET /ws status = %d, want %d", unauthSat.StatusCode, http.StatusUnauthorized)
	}

	// Authenticated 2nd WS must return 503 Service Unavailable.
	satResp, err := client.Get(srv.URL + "/ws")
	if err != nil {
		t.Fatalf("second authenticated GET /ws failed: %v", err)
	}
	_ = satResp.Body.Close()
	if satResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("second authenticated GET /ws status = %d, want %d", satResp.StatusCode, http.StatusServiceUnavailable)
	}

	// Authenticated HTTP route does not consume SessionCap.
	okResp, err := client.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("authenticated GET / failed: %v", err)
	}
	_ = okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated GET / status = %d, want %d", okResp.StatusCode, http.StatusOK)
	}

	releaseWS()
	if code := <-wsDone; code != http.StatusOK {
		t.Fatalf("first WS status = %d, want %d", code, http.StatusOK)
	}
}

func TestServerGuard_IAPTicketFlow(t *testing.T) {
	stubIAP := AuthenticatorFunc(func(r *http.Request) (Identity, error) {
		if r.Header.Get(DefaultIAPHeader) == "valid-jwt" {
			return Identity{Subject: "user-1", Email: "user@example.com", Provider: "iap"}, nil
		}
		return Identity{}, ErrUnauthenticated
	})
	tickets := NewTicketStore(TicketConfig{Secret: []byte("test-secret")})
	guard := NewServerGuard(ServerGuardConfig{
		Authenticator: stubIAP,
		Tickets:       tickets,
	})

	if guard.Mode() != AuthModeIAPTicket || guard.IsLoopbackMode() {
		t.Fatalf("Mode=%q IsLoopbackMode=%v, want %q / false", guard.Mode(), guard.IsLoopbackMode(), AuthModeIAPTicket)
	}
	var notice bytes.Buffer
	guard.PrintStartupNotice(&notice, "Prod App", ":8080")
	if notice.Len() != 0 {
		t.Errorf("PrintStartupNotice wrote %q in prod mode, want empty", notice.String())
	}

	mux := http.NewServeMux()
	guard.MountAuthRoutes(mux)
	mux.Handle("GET /ws", guard.ProtectWS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := IdentityFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(id.Subject + ":" + id.Provider))
	})))

	srv := httptest.NewServer(guard.GuardMux(mux))
	defer srv.Close()

	// Unauthenticated POST /api/ticket fails with 401.
	resp, err := http.Post(srv.URL+"/api/ticket", "application/json", nil)
	if err != nil {
		t.Fatalf("unauthenticated POST /api/ticket failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/ticket status = %d, want %d", resp.StatusCode, http.StatusUnauthorized)
	}

	// Authenticated POST /api/ticket issues a single-use WS ticket.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/ticket", nil)
	req.Header.Set(DefaultIAPHeader, "valid-jwt")
	tResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("authenticated POST /api/ticket failed: %v", err)
	}
	defer func() { _ = tResp.Body.Close() }()
	if tResp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated POST /api/ticket status = %d, want %d", tResp.StatusCode, http.StatusOK)
	}
	var body struct {
		Ticket string `json:"ticket"`
	}
	if err := json.NewDecoder(tResp.Body).Decode(&body); err != nil || body.Ticket == "" {
		t.Fatalf("ticket decode = %+v (err=%v)", body, err)
	}

	// First use of ?ticket= succeeds; replay returns 401.
	wsResp, err := http.Get(srv.URL + "/ws?ticket=" + body.Ticket)
	if err != nil {
		t.Fatalf("GET /ws?ticket= failed: %v", err)
	}
	_ = wsResp.Body.Close()
	if wsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /ws?ticket= status = %d, want %d", wsResp.StatusCode, http.StatusOK)
	}

	replayResp, err := http.Get(srv.URL + "/ws?ticket=" + body.Ticket)
	if err != nil {
		t.Fatalf("replay GET /ws?ticket= failed: %v", err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replay GET /ws?ticket= status = %d, want %d", replayResp.StatusCode, http.StatusUnauthorized)
	}
}

func TestServerGuard_AuthConfigAndTicketOnlyMode(t *testing.T) {
	t.Run("loopback_mode_reports_no_ticket_auth", func(t *testing.T) {
		g := NewServerGuard(ServerGuardConfig{EnableAuthConfig: true})
		if g.CanIssueTickets() {
			t.Fatalf("CanIssueTickets() = true, want false in loopback mode")
		}
		cfg := g.AuthConfig()
		if cfg.Mode != AuthModeLoopback || cfg.TicketAuth || cfg.TicketEndpoint != "" {
			t.Fatalf("AuthConfig() = %+v, want loopback without ticketAuth", cfg)
		}

		mux := http.NewServeMux()
		g.MountAuthRoutes(mux)
		srv := httptest.NewServer(g.GuardMux(mux))
		defer srv.Close()

		resp, err := http.Get(srv.URL + DefaultAuthConfigPath)
		if err != nil {
			t.Fatalf("GET /api/auth-config failed: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("GET /api/auth-config status=%d cache=%q", resp.StatusCode, resp.Header.Get("Cache-Control"))
		}
		var got AuthConfig
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatalf("decode AuthConfig: %v", err)
		}
		if got != cfg {
			t.Errorf("GET /api/auth-config = %+v, want %+v", got, cfg)
		}
	})

	t.Run("ticket_only_mode_omits_ticket_endpoint_and_skips_unauth_issuer", func(t *testing.T) {
		t.Setenv(EnvIAPAudience, "")
		t.Setenv(EnvTicketHMACSecret, "standalone-ticket-secret-key")
		g, err := NewServerGuardFromEnv(ServerGuardConfig{EnableAuthConfig: true})
		if err != nil {
			t.Fatalf("NewServerGuardFromEnv() failed: %v", err)
		}
		if g.Mode() != AuthModeTicket {
			t.Fatalf("Mode() = %q, want %q", g.Mode(), AuthModeTicket)
		}
		if g.CanIssueTickets() {
			t.Fatalf("CanIssueTickets() = true in ticket-only mode, want false")
		}
		cfg := g.AuthConfig()
		if !cfg.TicketAuth || cfg.TicketEndpoint != "" || cfg.TicketQueryParam != DefaultTicketQueryParam {
			t.Fatalf("AuthConfig() = %+v, want ticketAuth=true and empty ticketEndpoint", cfg)
		}

		mux := http.NewServeMux()
		g.MountAuthRoutes(mux)
		srv := httptest.NewServer(g.GuardMux(mux))
		defer srv.Close()

		postResp, err := http.Post(srv.URL+DefaultTicketPath, "application/json", nil)
		if err != nil {
			t.Fatalf("POST /api/ticket failed: %v", err)
		}
		_ = postResp.Body.Close()
		if postResp.StatusCode != http.StatusNotFound {
			t.Errorf("ticket-only POST /api/ticket status = %d, want 404", postResp.StatusCode)
		}
	})

	t.Run("iap_ticket_mode_advertises_ticket_endpoint", func(t *testing.T) {
		stubIAP := AuthenticatorFunc(func(*http.Request) (Identity, error) {
			return Identity{Subject: "u1", Provider: "iap"}, nil
		})
		tickets := NewTicketStore(TicketConfig{Secret: []byte("sec"), QueryParam: "ws_tok"})
		g := NewServerGuard(ServerGuardConfig{
			Authenticator: stubIAP,
			Tickets:       tickets,
			TicketPath:    "/api/ws-ticket",
		})
		if !g.CanIssueTickets() {
			t.Fatalf("CanIssueTickets() = false, want true")
		}
		cfg := g.AuthConfig()
		if !cfg.TicketAuth || cfg.TicketEndpoint != "/api/ws-ticket" || cfg.TicketQueryParam != "ws_tok" {
			t.Fatalf("AuthConfig() = %+v, want ticketEndpoint=/api/ws-ticket queryParam=ws_tok", cfg)
		}
	})
}

func TestServerGuard_DevFrontendURLNotice(t *testing.T) {
	t.Setenv(EnvIAPAudience, "")
	t.Setenv(EnvTicketHMACSecret, "")
	t.Setenv(EnvDevFrontendURL, "http://localhost:5175/")

	g, err := NewServerGuardFromEnv()
	if err != nil {
		t.Fatalf("NewServerGuardFromEnv() failed: %v", err)
	}
	got := g.BootstrapURL("127.0.0.1:8084")
	wantPrefix := "http://localhost:5175/api/bootstrap?bootstrap="
	if !strings.HasPrefix(got, wantPrefix) {
		t.Errorf("BootstrapURL() = %q, want prefix %q", got, wantPrefix)
	}
	var buf bytes.Buffer
	g.PrintStartupNotice(&buf, "Watchtower", "127.0.0.1:8084")
	if !strings.Contains(buf.String(), wantPrefix) {
		t.Errorf("PrintStartupNotice() = %q, want substring %q", buf.String(), wantPrefix)
	}
}

func TestServerGuard_ResolveBindAddrCloudRunAutoBind(t *testing.T) {
	t.Run("cloud_run_non_loopback_auto_binds_all_interfaces", func(t *testing.T) {
		t.Setenv(EnvBindAddr, "")
		t.Setenv("K_SERVICE", "my-livebridge-service")
		g := NewServerGuard(ServerGuardConfig{
			Authenticator: AuthenticatorFunc(func(*http.Request) (Identity, error) {
				return Identity{Subject: "u1", Provider: "iap"}, nil
			}),
		})
		addr, err := g.ResolveBindAddr("8080")
		if err != nil {
			t.Fatalf("ResolveBindAddr() error = %v, want nil", err)
		}
		if addr != ":8080" {
			t.Errorf("ResolveBindAddr(\"8080\") = %q, want %q", addr, ":8080")
		}
	})

	t.Run("cloud_run_loopback_mode_stays_loopback", func(t *testing.T) {
		t.Setenv(EnvBindAddr, "")
		t.Setenv("K_SERVICE", "my-livebridge-service")
		g := NewServerGuard(ServerGuardConfig{})
		addr, err := g.ResolveBindAddr("8080")
		if err != nil {
			t.Fatalf("ResolveBindAddr() error = %v, want nil", err)
		}
		if addr != "127.0.0.1:8080" {
			t.Errorf("ResolveBindAddr(\"8080\") in loopback mode = %q, want %q", addr, "127.0.0.1:8080")
		}
	})

	t.Run("local_non_loopback_defaults_to_loopback", func(t *testing.T) {
		t.Setenv(EnvBindAddr, "")
		t.Setenv("K_SERVICE", "")
		g := NewServerGuard(ServerGuardConfig{
			Authenticator: AuthenticatorFunc(func(*http.Request) (Identity, error) {
				return Identity{Subject: "u1", Provider: "iap"}, nil
			}),
		})
		addr, err := g.ResolveBindAddr("8080")
		if err != nil {
			t.Fatalf("ResolveBindAddr() error = %v, want nil", err)
		}
		if addr != "127.0.0.1:8080" {
			t.Errorf("ResolveBindAddr(\"8080\") locally = %q, want %q", addr, "127.0.0.1:8080")
		}
	})
}

func TestOwnerKeyAndOwnerHash(t *testing.T) {
	if got := OwnerKey(t.Context()); got != "anonymous" {
		t.Errorf("OwnerKey(empty) = %q, want %q", got, "anonymous")
	}
	iapCtx := WithIdentity(t.Context(), Identity{Subject: "alice", Provider: "iap"})
	ticketCtx := WithIdentity(t.Context(), Identity{Subject: "alice", Provider: "ticket"})
	noProvCtx := WithIdentity(t.Context(), Identity{Subject: "alice"})

	if got := OwnerKey(iapCtx); got != "iap:alice" {
		t.Errorf("OwnerKey(iap) = %q, want %q", got, "iap:alice")
	}
	if got := OwnerKey(ticketCtx); got != "ticket:alice" {
		t.Errorf("OwnerKey(ticket) = %q, want %q", got, "ticket:alice")
	}
	if got := OwnerKey(noProvCtx); got != "unknown:alice" {
		t.Errorf("OwnerKey(no provider) = %q, want %q", got, "unknown:alice")
	}
	if OwnerHash(iapCtx) == OwnerHash(ticketCtx) {
		t.Errorf("OwnerHash collided across providers for same subject: %q", OwnerHash(iapCtx))
	}
	if h := OwnerHash(iapCtx); len(h) != 16 || strings.ContainsAny(h, "/\\.") {
		t.Errorf("OwnerHash(iap) = %q, want 16-char hex digest", h)
	}
}
