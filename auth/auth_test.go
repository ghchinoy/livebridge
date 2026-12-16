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
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/api/idtoken"
)

func TestIdentityContextRoundTripAndClone(t *testing.T) {
	if _, ok := IdentityFromContext(context.TODO()); ok {
		t.Fatal("expected no identity in empty context")
	}

	orig := Identity{
		Subject:  "user-123",
		Email:    "alice@example.com",
		Provider: "iap",
		Claims:   map[string]any{"hd": "example.com"},
	}
	ctx := WithIdentity(context.Background(), orig)
	orig.Claims["hd"] = "mutated.example"

	got, ok := IdentityFromContext(ctx)
	if !ok {
		t.Fatal("expected identity from context")
	}
	if got.Subject != "user-123" || got.Email != "alice@example.com" || got.Provider != "iap" {
		t.Fatalf("unexpected identity: %+v", got)
	}
	if got.Claims["hd"] != "example.com" {
		t.Fatalf("expected cloned claims, got %v", got.Claims["hd"])
	}
	got.Claims["hd"] = "mutated-again.example"

	got2, _ := IdentityFromContext(ctx)
	if got2.Claims["hd"] != "example.com" {
		t.Fatalf("caller mutation leaked into stored context identity: %v", got2.Claims["hd"])
	}
}

func TestMiddlewareFailClosedAndSuccess(t *testing.T) {
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		id, ok := IdentityFromContext(r.Context())
		if !ok {
			t.Error("expected Identity in context")
		}
		_, _ = w.Write([]byte(id.Subject))
	})

	// Nil authenticator must fail closed with 500.
	rec := httptest.NewRecorder()
	Middleware(nil, next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on nil authenticator, got %d", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", rec.Header().Get("Cache-Control"))
	}
	if called {
		t.Fatal("next handler should not run when authenticator is nil")
	}

	// Failing authenticator must return 401.
	failAuth := AuthenticatorFunc(func(r *http.Request) (Identity, error) {
		return Identity{}, ErrUnauthenticated
	})
	rec = httptest.NewRecorder()
	Middleware(failAuth, next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
	if called {
		t.Fatal("next handler should not run on 401")
	}

	// Passing authenticator attaches Identity and runs next.
	okAuth := AuthenticatorFunc(func(r *http.Request) (Identity, error) {
		return Identity{Subject: "sub-42", Provider: "custom"}, nil
	})
	rec = httptest.NewRecorder()
	Middleware(okAuth, next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "sub-42" {
		t.Fatalf("expected 200 sub-42, got %d %q", rec.Code, rec.Body.String())
	}
}

func TestAnyAuthenticator(t *testing.T) {
	empty := AnyAuthenticator(nil)
	if _, err := empty.Authenticate(httptest.NewRequest(http.MethodGet, "/", nil)); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated, got %v", err)
	}

	first := AuthenticatorFunc(func(r *http.Request) (Identity, error) {
		return Identity{}, ErrUnauthenticated
	})
	second := AuthenticatorFunc(func(r *http.Request) (Identity, error) {
		return Identity{Subject: "bob", Provider: "fallback"}, nil
	})
	id, err := AnyAuthenticator(first, second).Authenticate(httptest.NewRequest(http.MethodGet, "/", nil))
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if id.Subject != "bob" {
		t.Fatalf("expected bob, got %+v", id)
	}
}

func TestIAPAuthenticator(t *testing.T) {
	if _, err := NewIAPAuthenticator(IAPConfig{}); err == nil {
		t.Fatal("expected error for empty IAPConfig.Audience")
	}

	t.Setenv(EnvIAPAudience, "/projects/123/global/backendServices/456")
	fromEnv, err := NewIAPAuthenticatorFromEnv()
	if err != nil {
		t.Fatalf("NewIAPAuthenticatorFromEnv failed: %v", err)
	}
	if fromEnv.audience != "/projects/123/global/backendServices/456" {
		t.Fatalf("unexpected audience: %q", fromEnv.audience)
	}

	const wantAud = "/projects/111/global/backendServices/222"
	const rawSecretJWT = "eyJhbGciOiJFUzI1NiJ9.super-secret-jwt-payload.signature"

	var gotToken, gotAud string
	iap, err := NewIAPAuthenticator(IAPConfig{
		Audience: wantAud,
		Validator: func(ctx context.Context, token, audience string) (*idtoken.Payload, error) {
			gotToken = token
			gotAud = audience
			if token == "bad-token" {
				return nil, errors.New("signature invalid for " + token)
			}
			if token == "wrong-issuer" {
				return &idtoken.Payload{
					Issuer:  "https://evil.example",
					Subject: "accounts.google.com:1",
				}, nil
			}
			if token == "missing-sub" {
				return &idtoken.Payload{Issuer: DefaultIAPIssuer}, nil
			}
			return &idtoken.Payload{
				Issuer:   DefaultIAPIssuer,
				Audience: audience,
				Subject:  "accounts.google.com:999",
				Claims: map[string]any{
					"email": "dev@example.com",
					"hd":    "example.com",
				},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewIAPAuthenticator failed: %v", err)
	}

	// Missing header -> ErrUnauthenticated.
	req := httptest.NewRequest(http.MethodGet, "/api/ticket", nil)
	if _, err := iap.Authenticate(req); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected ErrUnauthenticated, got %v", err)
	}

	// Valid assertion -> extracts sub and email.
	req = httptest.NewRequest(http.MethodGet, "/api/ticket", nil)
	req.Header.Set(DefaultIAPHeader, rawSecretJWT)
	id, err := iap.Authenticate(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotToken != rawSecretJWT || gotAud != wantAud {
		t.Fatalf("validator received token=%q aud=%q", gotToken, gotAud)
	}
	if id.Subject != "accounts.google.com:999" || id.Email != "dev@example.com" || id.Provider != "iap" {
		t.Fatalf("unexpected identity: %+v", id)
	}

	// Validator error -> ErrInvalidToken and never leaks raw JWT.
	req = httptest.NewRequest(http.MethodGet, "/api/ticket", nil)
	req.Header.Set(DefaultIAPHeader, "bad-token")
	_, err = iap.Authenticate(req)
	if !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken, got %v", err)
	}
	if strings.Contains(err.Error(), "bad-token") {
		t.Fatalf("error leaked raw token: %v", err)
	}

	// Wrong issuer -> ErrInvalidToken.
	req = httptest.NewRequest(http.MethodGet, "/api/ticket", nil)
	req.Header.Set(DefaultIAPHeader, "wrong-issuer")
	if _, err := iap.Authenticate(req); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for wrong issuer, got %v", err)
	}

	// Missing subject -> ErrInvalidToken.
	req = httptest.NewRequest(http.MethodGet, "/api/ticket", nil)
	req.Header.Set(DefaultIAPHeader, "missing-sub")
	if _, err := iap.Authenticate(req); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for missing sub, got %v", err)
	}

	// Convenience Middleware wrapper attaches Identity.
	rec := httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set(DefaultIAPHeader, rawSecretJWT)
	iap.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := IdentityFromContext(r.Context())
		if !ok || id.Email != "dev@example.com" {
			t.Errorf("unexpected context identity: ok=%v id=%+v", ok, id)
		}
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from IAP Middleware, got %d", rec.Code)
	}
}

func TestTicketStoreLifecycleExpiryEvictionAndRace(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	store := NewTicketStore(TicketConfig{
		TTL:        30 * time.Second,
		MaxPending: 3,
		Now:        clock,
	})

	if _, _, err := store.Issue(Identity{}); err == nil {
		t.Fatal("expected error issuing ticket for empty subject")
	}

	// Issue & verify once, then verify replay rejection.
	tok, exp, err := store.Issue(Identity{Subject: "u1", Email: "u1@example.com"})
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	if !exp.Equal(now.Add(30 * time.Second)) {
		t.Fatalf("unexpected expiresAt: %v", exp)
	}

	// Tampered signature must fail.
	parts := strings.Split(tok, ".")
	if len(parts) != 2 {
		t.Fatalf("expected payload.sig format, got %q", tok)
	}
	tampered := parts[0] + ".AAAA" + parts[1][4:]
	if _, err := store.VerifyAndConsume(tampered); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken on tampered sig, got %v", err)
	}

	// Valid consumption succeeds.
	id, err := store.VerifyAndConsume(tok)
	if err != nil {
		t.Fatalf("VerifyAndConsume failed: %v", err)
	}
	if id.Subject != "u1" || id.Email != "u1@example.com" || id.Provider != "ticket" {
		t.Fatalf("unexpected identity: %+v", id)
	}

	// Replay fails with ErrTokenReplayed.
	if _, err := store.VerifyAndConsume(tok); !errors.Is(err, ErrTokenReplayed) {
		t.Fatalf("expected ErrTokenReplayed, got %v", err)
	}

	// Concurrent replay race: strictly 1 of 32 goroutines succeeds.
	raceTok, _, err := store.Issue(Identity{Subject: "race-user"})
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := store.VerifyAndConsume(raceTok); err == nil {
				wins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("expected exactly 1 winner in concurrent replay race, got %d", wins.Load())
	}

	// TTL expiry test.
	expTok, _, err := store.Issue(Identity{Subject: "exp-user"})
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	advance(31 * time.Second)
	if _, err := store.VerifyAndConsume(expTok); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired, got %v", err)
	}
	if got := store.PendingCount(); got != 0 {
		t.Fatalf("expected 0 pending after expiry sweep, got %d", got)
	}

	// Bounded MaxPending eviction test (MaxPending = 3).
	var issued []string
	for i := 0; i < 5; i++ {
		tk, _, err := store.Issue(Identity{Subject: "u"})
		if err != nil {
			t.Fatalf("Issue %d failed: %v", i, err)
		}
		issued = append(issued, tk)
	}
	if got := store.PendingCount(); got != 3 {
		t.Fatalf("expected bounded PendingCount=3, got %d", got)
	}
	// Oldest two should have been evicted.
	for i := 0; i < 2; i++ {
		if _, err := store.VerifyAndConsume(issued[i]); !errors.Is(err, ErrTokenReplayed) {
			t.Fatalf("expected evicted ticket %d to fail with ErrTokenReplayed, got %v", i, err)
		}
	}
	// Newest three should still be valid.
	for i := 2; i < 5; i++ {
		if _, err := store.VerifyAndConsume(issued[i]); err != nil {
			t.Fatalf("expected newest ticket %d to succeed, got %v", i, err)
		}
	}

	// Explicit secret mismatch rejects tokens signed by another secret.
	storeA := NewTicketStore(TicketConfig{Secret: []byte("secret-key-A-32-bytes-minimum-ok")})
	storeB := NewTicketStore(TicketConfig{Secret: []byte("secret-key-B-32-bytes-minimum-ok")})
	tokA, _, err := storeA.Issue(Identity{Subject: "alice"})
	if err != nil {
		t.Fatalf("storeA.Issue: %v", err)
	}
	if _, err := storeB.VerifyAndConsume(tokA); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken across distinct secrets, got %v", err)
	}
}

func TestTicketIssueHandlerAndWebSocketUpgrade(t *testing.T) {
	store := NewTicketStore(TicketConfig{TTL: time.Minute})
	iap, err := NewIAPAuthenticator(IAPConfig{
		Audience: "/projects/1/global/backendServices/2",
		Validator: func(ctx context.Context, token, audience string) (*idtoken.Payload, error) {
			if token != "valid-iap" {
				return nil, errors.New("bad")
			}
			return &idtoken.Payload{
				Issuer:  DefaultIAPIssuer,
				Subject: "iap-user-1",
				Claims:  map[string]any{"email": "user@example.com"},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewIAPAuthenticator: %v", err)
	}

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	mux := http.NewServeMux()
	mux.Handle("/api/ticket", store.IssueHandler(iap))
	mux.Handle("/api/ticket-ctx", Middleware(iap, store.IssueHandler(nil)))
	mux.Handle("/ws", store.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := IdentityFromContext(r.Context())
		if !ok {
			http.Error(w, "missing identity", http.StatusInternalServerError)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.WriteMessage(websocket.TextMessage, []byte("hello:"+id.Subject+":"+id.Email))
	})))

	srv := httptest.NewServer(mux)
	defer srv.Close()

	// GET /api/ticket -> 405.
	resp, err := http.Get(srv.URL + "/api/ticket")
	if err != nil {
		t.Fatalf("GET /api/ticket: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", resp.StatusCode)
	}

	// POST /api/ticket without IAP header -> 401.
	resp, err = http.Post(srv.URL+"/api/ticket", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /api/ticket unauth: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// POST /api/ticket with IAP header -> 200 JSON + Cache-Control: no-store.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/ticket", nil)
	req.Header.Set(DefaultIAPHeader, "valid-iap")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/ticket: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", resp.Header.Get("Cache-Control"))
	}
	var ticketResp struct {
		Ticket    string `json:"ticket"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ticketResp); err != nil {
		t.Fatalf("decode ticket response: %v", err)
	}
	_ = resp.Body.Close()
	if ticketResp.Ticket == "" || ticketResp.ExpiresAt == "" {
		t.Fatalf("unexpected ticket response: %+v", ticketResp)
	}

	// Dial WebSocket with ?ticket= succeeds.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?ticket=" + ticketResp.Ticket
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("WebSocket dial with valid ticket failed: %v", err)
	}
	_, msg, err := conn.ReadMessage()
	_ = conn.Close()
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	if string(msg) != "hello:iap-user-1:user@example.com" {
		t.Fatalf("unexpected WS greeting: %q", string(msg))
	}

	// Replaying the same ticket on a second WebSocket dial must be rejected with 401.
	_, replayResp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		t.Fatal("expected replay WebSocket dial to fail")
	}
	if replayResp == nil || replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on ticket replay, got %+v", replayResp)
	}

	// Verify context-based IssueHandler(nil) + Authorization: Bearer ticket auth.
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/ticket-ctx", nil)
	req.Header.Set(DefaultIAPHeader, "valid-iap")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/ticket-ctx: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /api/ticket-ctx, got %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&ticketResp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	_ = resp.Body.Close()

	bearerReq := httptest.NewRequest(http.MethodGet, "/ws", nil)
	bearerReq.Header.Set("Authorization", "Bearer "+ticketResp.Ticket)
	id, err := store.Authenticate(bearerReq)
	if err != nil || id.Subject != "iap-user-1" {
		t.Fatalf("expected Bearer ticket auth to succeed, got id=%+v err=%v", id, err)
	}
}

func TestLoopbackAddr(t *testing.T) {
	cases := map[string]string{
		"":      "127.0.0.1:8080",
		"8083":  "127.0.0.1:8083",
		":8083": "127.0.0.1:8083",
		" 9000": "127.0.0.1:9000",
		"0":     "127.0.0.1:0",
	}
	for in, want := range cases {
		if got := LoopbackAddr(in); got != want {
			t.Errorf("LoopbackAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHostGuardDNSRebinding(t *testing.T) {
	t.Setenv(EnvAllowedHosts, "console.internal.test, *.preview.example")
	guard := NewHostGuardFromEnv()

	allowed := []string{
		"localhost",
		"localhost:8083",
		"LOCALHOST:8083",
		"127.0.0.1:8083",
		"127.0.0.1",
		"[::1]:8083",
		"[::1]",
		"100.64.10.2:8083",
		"workstation.tail1234.ts.net:8083",
		"console.internal.test:8083",
		"pr-42.preview.example:443",
	}
	for _, host := range allowed {
		if !guard.AllowsHost(host) {
			t.Errorf("expected Host %q to be allowed", host)
		}
	}

	blocked := []string{
		"",
		"evil.example:8083",
		"evil.example",
		"localhost.evil.example:8083",
		"ts.net",
		".ts.net",
		"preview.example",
		"[::1",
		"localhost/evil",
		"user@localhost:8083",
	}
	handler := guard.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for _, host := range blocked {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusMisdirectedRequest {
			t.Errorf("Host %q: expected 421 Misdirected Request, got %d", host, rec.Code)
		}
	}

	// Tailscale disabled explicitly.
	noTS := NewHostGuardWithConfig(HostGuardConfig{AllowTailscale: false})
	if noTS.AllowsHost("workstation.tail1234.ts.net:8083") {
		t.Fatal("expected *.ts.net to be rejected when AllowTailscale=false")
	}
}

func TestLoopbackBootstrapLifecycle(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	boot := NewLoopbackBootstrap(LoopbackBootstrapConfig{
		SessionTTL: 5 * time.Minute,
		Now:        clock,
	})
	if len(boot.BootstrapToken()) != 64 {
		t.Fatalf("expected 64-char hex bootstrap token, got len=%d", len(boot.BootstrapToken()))
	}
	if !strings.Contains(boot.BootstrapURL("http://127.0.0.1:8083"), "/?bootstrap="+boot.BootstrapToken()) {
		t.Fatalf("unexpected BootstrapURL: %q", boot.BootstrapURL("http://127.0.0.1:8083"))
	}

	handler := boot.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := IdentityFromContext(r.Context())
		if !ok {
			http.Error(w, "no identity", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(id.Provider + ":" + id.Subject))
	}))

	// Unauthenticated request -> 401.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without cookie, got %d", rec.Code)
	}

	// Wrong bootstrap token -> 401.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?bootstrap=deadbeef", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong bootstrap token, got %d", rec.Code)
	}

	// Concurrent bootstrap redemption race: strictly 1 succeeds with 303.
	var (
		redeemWins atomic.Int32
		sessionCk  *http.Cookie
		ckMu       sync.Mutex
		wg         sync.WaitGroup
		start      = make(chan struct{})
	)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r := httptest.NewRecorder()
			handler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/?bootstrap="+boot.BootstrapToken(), nil))
			if r.Code == http.StatusSeeOther {
				redeemWins.Add(1)
				if cks := r.Result().Cookies(); len(cks) > 0 {
					ckMu.Lock()
					sessionCk = cks[0]
					ckMu.Unlock()
				}
				if r.Header().Get("Location") != "/" {
					t.Errorf("expected Location /, got %q", r.Header().Get("Location"))
				}
				if r.Header().Get("Referrer-Policy") != "no-referrer" {
					t.Errorf("expected Referrer-Policy: no-referrer, got %q", r.Header().Get("Referrer-Policy"))
				}
			} else if r.Code != http.StatusUnauthorized {
				t.Errorf("expected 303 or 401, got %d", r.Code)
			}
		}()
	}
	close(start)
	wg.Wait()
	if redeemWins.Load() != 1 || sessionCk == nil {
		t.Fatalf("expected exactly 1 bootstrap winner with cookie, got wins=%d cookie=%v", redeemWins.Load(), sessionCk)
	}
	if !sessionCk.HttpOnly || sessionCk.SameSite != http.SameSiteStrictMode || sessionCk.Path != "/" {
		t.Fatalf("expected HttpOnly SameSite=Strict Path=/ cookie, got %+v", sessionCk)
	}

	// Replay bootstrap token -> 401.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?bootstrap="+boot.BootstrapToken(), nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bootstrap replay, got %d", rec.Code)
	}

	// Authenticated request with cookie -> 200.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(sessionCk)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "loopback-cookie:loopback" {
		t.Fatalf("expected 200 loopback-cookie:loopback, got %d %q", rec.Code, rec.Body.String())
	}

	// Session expiry -> 401.
	clockMu.Lock()
	now = now.Add(6 * time.Minute)
	clockMu.Unlock()
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(sessionCk)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after SessionTTL expiry, got %d", rec.Code)
	}
}

func TestIPRateLimiter(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	lim := NewIPRateLimiter(RateLimitConfig{
		RequestsPerMinute: 60, // 1 req/sec
		Burst:             2,
		MaxTrackedIPs:     4,
		IdleTTL:           2 * time.Minute,
		Now:               clock,
	})
	handler := lim.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Burst of 2 succeeds, 3rd returns 429 + Retry-After.
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "198.51.100.10:55555"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("req %d: expected 200, got %d", i, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "198.51.100.10:55555"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429")
	}

	// Different IP is unaffected.
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.RemoteAddr = "198.51.100.11:55555"
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected other IP to succeed, got %d", rec2.Code)
	}

	// Refill after 1 second allows another request.
	now = now.Add(1 * time.Second)
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 after token refill, got %d", rec3.Code)
	}

	// Bounded eviction under attacker IP churn.
	for i := 0; i < 50; i++ {
		lim.Allow("203.0.113." + string(rune('0'+i%10)) + "." + string(rune('a'+i%26)))
	}
	if got := lim.TrackedIPs(); got > 4 {
		t.Fatalf("expected TrackedIPs <= 4, got %d", got)
	}

	// Idle TTL sweep cleans up all buckets.
	now = now.Add(3 * time.Minute)
	if got := lim.TrackedIPs(); got != 0 {
		t.Fatalf("expected 0 TrackedIPs after IdleTTL, got %d", got)
	}
}

func TestIPRateLimiterProxyHeaders(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.5:1234"
	req.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.20")

	direct := NewIPRateLimiter(RateLimitConfig{TrustProxyHeaders: false})
	if got := direct.ClientIP(req); got != "10.0.0.5" {
		t.Fatalf("expected RemoteAddr when TrustProxyHeaders=false, got %q", got)
	}

	behindOneProxy := NewIPRateLimiter(RateLimitConfig{TrustProxyHeaders: true, TrustedProxyHops: 1})
	if got := behindOneProxy.ClientIP(req); got != "203.0.113.20" {
		t.Fatalf("expected rightmost XFF IP (anti-spoof), got %q", got)
	}

	behindTwoProxies := NewIPRateLimiter(RateLimitConfig{TrustProxyHeaders: true, TrustedProxyHops: 2})
	if got := behindTwoProxies.ClientIP(req); got != "1.2.3.4" {
		t.Fatalf("expected 2nd-from-right XFF IP, got %q", got)
	}

	xriReq := httptest.NewRequest(http.MethodGet, "/", nil)
	xriReq.RemoteAddr = "10.0.0.5:1234"
	xriReq.Header.Set("X-Real-IP", "198.51.100.77")
	if got := behindOneProxy.ClientIP(xriReq); got != "198.51.100.77" {
		t.Fatalf("expected X-Real-IP fallback, got %q", got)
	}
}

func TestSessionCapDefaultsAndWebSocketLoopbackCookie(t *testing.T) {
	defCap := NewSessionCap(0)
	if defCap.Max() != DefaultMaxConcurrentSessions {
		t.Fatalf("expected default cap %d, got %d", DefaultMaxConcurrentSessions, defCap.Max())
	}

	rec := httptest.NewRecorder()
	SessionCapMiddleware(1, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 from SessionCapMiddleware, got %d", rec.Code)
	}

	// Verify LoopbackBootstrap cookie authenticates real WebSocket upgrades.
	boot := NewLoopbackBootstrap(LoopbackBootstrapConfig{})
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(boot.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := IdentityFromContext(r.Context())
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(id.Provider+":"+id.Subject))
	})))
	defer srv.Close()

	noRedirect := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := noRedirect.Get(boot.BootstrapURL(srv.URL))
	if err != nil {
		t.Fatalf("bootstrap GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || len(resp.Cookies()) == 0 {
		t.Fatalf("expected 303 with session cookie, got %d cookies=%d", resp.StatusCode, len(resp.Cookies()))
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	// Without cookie -> 401.
	if _, wsResp, err := websocket.DefaultDialer.Dial(wsURL, nil); err == nil || wsResp == nil || wsResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without loopback cookie, got err=%v resp=%+v", err, wsResp)
	}
	// With HttpOnly session cookie -> succeeds.
	hdr := http.Header{"Cookie": []string{resp.Cookies()[0].Name + "=" + resp.Cookies()[0].Value}}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("WS dial with loopback cookie failed: %v", err)
	}
	_, msg, err := conn.ReadMessage()
	_ = conn.Close()
	if err != nil || string(msg) != "loopback-cookie:loopback" {
		t.Fatalf("unexpected WS message: %q err=%v", string(msg), err)
	}
}

func TestSessionCapConcurrencyAndPanicRelease(t *testing.T) {
	capMW := NewSessionCap(2)
	entered := make(chan struct{}, 2)
	release := make(chan struct{})

	handler := capMW.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/panic" {
			panic("boom")
		}
		entered <- struct{}{}
		<-release
		w.WriteHeader(http.StatusOK)
	}))

	// Panic must still release the active slot via defer.
	func() {
		defer func() {
			if recover() == nil {
				t.Error("expected panic to propagate")
			}
		}()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/panic", nil))
	}()
	if got := capMW.Active(); got != 0 {
		t.Fatalf("expected Active() == 0 after panic, got %d", got)
	}

	// Occupy both slots concurrently.
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/hold", nil))
			if rec.Code != http.StatusOK {
				t.Errorf("expected 200, got %d", rec.Code)
			}
		}()
	}
	<-entered
	<-entered
	if got := capMW.Active(); got != 2 {
		t.Fatalf("expected Active() == 2, got %d", got)
	}

	// Third concurrent request must receive 503 Service Unavailable.
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/overflow", nil))
	if rec3.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when session cap reached, got %d", rec3.Code)
	}
	if rec3.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 503")
	}

	// Release active slots and confirm Active() returns to 0.
	close(release)
	wg.Wait()
	if got := capMW.Active(); got != 0 {
		t.Fatalf("expected Active() == 0 after release, got %d", got)
	}
}

func TestComposedZeroTrustStack(t *testing.T) {
	guard := NewHostGuard("")
	limiter := NewIPRateLimiter(RateLimitConfig{RequestsPerMinute: 120, Burst: 10})
	store := NewTicketStore(TicketConfig{TTL: time.Minute})
	capMW := NewSessionCap(1)

	iap, err := NewIAPAuthenticator(IAPConfig{
		Audience: "/projects/1/global/backendServices/2",
		Validator: func(ctx context.Context, token, audience string) (*idtoken.Payload, error) {
			if token == "good-jwt" {
				return &idtoken.Payload{Issuer: DefaultIAPIssuer, Subject: "sub-1", Claims: map[string]any{"email": "a@example.com"}}, nil
			}
			return nil, errors.New("invalid")
		},
	})
	if err != nil {
		t.Fatalf("NewIAPAuthenticator: %v", err)
	}

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	wsHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := IdentityFromContext(r.Context())
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.WriteMessage(websocket.TextMessage, []byte(id.Subject))
		// Keep session open until client closes so SessionCap holds slot.
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	})

	mux := http.NewServeMux()
	mux.Handle("/api/ticket", guard.Middleware(limiter.Middleware(store.IssueHandler(iap))))
	mux.Handle("/ws", guard.Middleware(limiter.Middleware(Middleware(store, capMW.Middleware(wsHandler)))))

	srv := httptest.NewServer(mux)
	defer srv.Close()

	issueTicket := func() string {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/ticket", nil)
		req.Header.Set(DefaultIAPHeader, "good-jwt")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /api/ticket: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		var body struct {
			Ticket string `json:"ticket"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return body.Ticket
	}

	// Open first WebSocket session (occupies the single SessionCap slot).
	t1 := issueTicket()
	wsBase := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?ticket="
	conn1, _, err := websocket.DefaultDialer.Dial(wsBase+t1, nil)
	if err != nil {
		t.Fatalf("first WS dial failed: %v", err)
	}
	_, msg, err := conn1.ReadMessage()
	if err != nil || string(msg) != "sub-1" {
		t.Fatalf("unexpected first WS message: %q err=%v", string(msg), err)
	}

	// Second concurrent WebSocket session with valid ticket hits SessionCap -> 503.
	t2 := issueTicket()
	_, resp2, err := websocket.DefaultDialer.Dial(wsBase+t2, nil)
	if err == nil {
		t.Fatal("expected second concurrent WS dial to be rejected by SessionCap")
	}
	if resp2 == nil || resp2.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 from SessionCap, got %+v", resp2)
	}

	_ = conn1.Close()
}
