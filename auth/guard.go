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
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
)

const (
	// EnvBindAddr is the optional environment variable read by
	// (*ServerGuard).ResolveBindAddr to override the default loopback bind
	// address (for example ":8080" in Cloud Run containers).
	EnvBindAddr = "BIND_ADDR"

	// DefaultTicketPath is the default route mounted by
	// (*ServerGuard).MountAuthRoutes for POST single-use WebSocket tickets.
	DefaultTicketPath = "/api/ticket"

	// DefaultBootstrapPath is the default route mounted by
	// (*ServerGuard).MountAuthRoutes for Vite/proxy loopback cookie redemption.
	DefaultBootstrapPath = "/api/bootstrap"
)

// AuthMode identifies the active authentication strategy selected by a
// ServerGuard.
type AuthMode string

const (
	// AuthModeLoopback enforces single-use startup bootstrap cookie auth
	// (LoopbackBootstrap) for local-first servers.
	AuthModeLoopback AuthMode = "loopback-bootstrap"

	// AuthModeIAP enforces Google Cloud IAP JWT assertions directly on HTTP
	// and WebSocket routes.
	AuthModeIAP AuthMode = "iap"

	// AuthModeIAPTicket enforces Google Cloud IAP on HTTP routes and accepts
	// either IAP or single-use HMAC WebSocket tickets (POST /api/ticket) on
	// WebSocket upgrades.
	AuthModeIAPTicket AuthMode = "iap+ticket"

	// AuthModeTicket enforces single-use HMAC WebSocket tickets configured via
	// TICKET_HMAC_SECRET.
	AuthModeTicket AuthMode = "ticket"
)

// ServerGuardConfig configures a composable ServerGuard.
type ServerGuardConfig struct {
	// Authenticator authenticates standard HTTP routes. When nil in
	// NewServerGuard, defaults to Bootstrap (creating a fresh LoopbackBootstrap
	// if Bootstrap is also nil).
	Authenticator Authenticator

	// WSAuthenticator authenticates WebSocket upgrade routes. When nil,
	// defaults to AnyAuthenticator(Authenticator, Tickets) if both are distinct
	// and non-nil, or Authenticator otherwise.
	WSAuthenticator Authenticator

	// Bootstrap holds the LoopbackBootstrap instance when running in local
	// loopback mode.
	Bootstrap *LoopbackBootstrap

	// Tickets holds the TicketStore used for single-use WebSocket upgrade
	// tickets (POST /api/ticket).
	Tickets *TicketStore

	// HostGuard validates HTTP Host headers against DNS rebinding. Defaults to
	// NewHostGuardFromEnv() when nil.
	HostGuard *HostGuard

	// RateLimiter enforces per-IP token-bucket rate limiting on WebSocket
	// upgrades and ticket issuance. Defaults to NewIPRateLimiter with
	// TrustProxyHeaders enabled in production modes (IAP / Ticket) and disabled
	// in loopback mode.
	RateLimiter *IPRateLimiter

	// SessionCap bounds concurrent active WebSocket sessions. Defaults to
	// NewSessionCap(MaxConcurrentSessions) when nil.
	SessionCap *SessionCap

	// MaxConcurrentSessions sets the SessionCap limit when SessionCap is nil.
	// Defaults to DefaultMaxConcurrentSessions (100) when <= 0.
	MaxConcurrentSessions int

	// RequireTicketSecretWithIAP causes NewServerGuardFromEnv to fail closed
	// when IAP_AUDIENCE is set without TICKET_HMAC_SECRET. Enable this for
	// multi-instance Cloud Run deployments that rely on POST /api/ticket.
	RequireTicketSecretWithIAP bool

	// TicketPath overrides the route mounted by MountAuthRoutes for ticket
	// issuance. Defaults to DefaultTicketPath ("/api/ticket").
	TicketPath string

	// BootstrapPath overrides the route mounted by MountAuthRoutes for
	// loopback bootstrap redemption. Defaults to DefaultBootstrapPath
	// ("/api/bootstrap").
	BootstrapPath string

	// Mode optionally overrides the reported AuthMode. When empty, NewServerGuard
	// infers it from the configured authenticators.
	Mode AuthMode
}

// ServerGuard composes HostGuard, IPRateLimiter, authentication
// (LoopbackBootstrap locally, or IAPAuthenticator + TicketStore in production),
// and SessionCap into a single safe-by-default server helper so applications do
// not duplicate 100+ lines of auth and bind-address wiring.
type ServerGuard struct {
	mode            AuthMode
	authenticator   Authenticator
	wsAuthenticator Authenticator
	bootstrap       *LoopbackBootstrap
	tickets         *TicketStore
	hostGuard       *HostGuard
	rateLimiter     *IPRateLimiter
	sessionCap      *SessionCap
	ticketPath      string
	bootstrapPath   string
}

// NewServerGuard constructs a ServerGuard with safe defaults for any unset
// fields. When Authenticator, WSAuthenticator, Bootstrap, and Tickets are all
// nil, it defaults to a fresh LoopbackBootstrap authenticator.
func NewServerGuard(cfg ServerGuardConfig) *ServerGuard {
	hostGuard := cfg.HostGuard
	if hostGuard == nil {
		hostGuard = NewHostGuardFromEnv()
	}

	sessionCap := cfg.SessionCap
	if sessionCap == nil {
		sessionCap = NewSessionCap(cfg.MaxConcurrentSessions)
	}

	bootstrap := cfg.Bootstrap
	tickets := cfg.Tickets
	authenticator := cfg.Authenticator
	if authenticator == nil {
		switch {
		case bootstrap != nil:
			authenticator = bootstrap
		case tickets != nil:
			authenticator = tickets
		case cfg.WSAuthenticator == nil:
			bootstrap = NewLoopbackBootstrap(LoopbackBootstrapConfig{})
			authenticator = bootstrap
		default:
			authenticator = cfg.WSAuthenticator
		}
	}

	wsAuth := cfg.WSAuthenticator
	if wsAuth == nil {
		if tickets != nil && authenticator != tickets {
			wsAuth = AnyAuthenticator(authenticator, tickets)
		} else {
			wsAuth = authenticator
		}
	}

	mode := cfg.Mode
	if mode == "" {
		switch {
		case bootstrap != nil:
			mode = AuthModeLoopback
		case tickets != nil && authenticator == tickets:
			mode = AuthModeTicket
		case tickets != nil:
			mode = AuthModeIAPTicket
		default:
			mode = AuthModeIAP
		}
	}

	rateLimiter := cfg.RateLimiter
	if rateLimiter == nil {
		if bootstrap == nil {
			rateLimiter = NewIPRateLimiter(RateLimitConfig{
				TrustProxyHeaders: true,
				TrustedProxyHops:  1,
			})
		} else {
			rateLimiter = NewIPRateLimiter(RateLimitConfig{})
		}
	}

	ticketPath := normalizeRoutePath(cfg.TicketPath, DefaultTicketPath)
	bootstrapPath := normalizeRoutePath(cfg.BootstrapPath, DefaultBootstrapPath)

	return &ServerGuard{
		mode:            mode,
		authenticator:   authenticator,
		wsAuthenticator: wsAuth,
		bootstrap:       bootstrap,
		tickets:         tickets,
		hostGuard:       hostGuard,
		rateLimiter:     rateLimiter,
		sessionCap:      sessionCap,
		ticketPath:      ticketPath,
		bootstrapPath:   bootstrapPath,
	}
}

// NewServerGuardFromEnv constructs a safe-by-default ServerGuard from
// environment variables:
//
//   - IAP_AUDIENCE + TICKET_HMAC_SECRET -> AuthModeIAPTicket (IAP on HTTP,
//     IAP or single-use tickets on WebSocket, POST /api/ticket enabled)
//   - IAP_AUDIENCE alone -> AuthModeIAP (or an error when
//     RequireTicketSecretWithIAP is true)
//   - TICKET_HMAC_SECRET alone -> AuthModeTicket
//   - Neither set -> AuthModeLoopback (LoopbackBootstrap single-use startup
//     cookie)
//
// Optional base configuration may be supplied via cfg (such as
// MaxConcurrentSessions, RequireTicketSecretWithIAP, or custom HostGuard /
// RateLimiter / SessionCap).
func NewServerGuardFromEnv(cfg ...ServerGuardConfig) (*ServerGuard, error) {
	var base ServerGuardConfig
	if len(cfg) > 0 {
		base = cfg[0]
	}

	hasIAP := strings.TrimSpace(os.Getenv(EnvIAPAudience)) != ""
	hasTicketSecret := strings.TrimSpace(os.Getenv(EnvTicketHMACSecret)) != ""

	if hasIAP {
		iapAuth, err := NewIAPAuthenticatorFromEnv()
		if err != nil {
			return nil, err
		}
		base.Authenticator = iapAuth
		if hasTicketSecret || base.RequireTicketSecretWithIAP {
			tickets, err := NewTicketStoreFromEnv()
			if err != nil {
				return nil, err
			}
			base.Tickets = tickets
			base.WSAuthenticator = AnyAuthenticator(iapAuth, tickets)
			base.Mode = AuthModeIAPTicket
		} else {
			base.WSAuthenticator = iapAuth
			base.Mode = AuthModeIAP
		}
		return NewServerGuard(base), nil
	}

	if hasTicketSecret {
		tickets, err := NewTicketStoreFromEnv()
		if err != nil {
			return nil, err
		}
		base.Authenticator = tickets
		base.WSAuthenticator = tickets
		base.Tickets = tickets
		base.Mode = AuthModeTicket
		return NewServerGuard(base), nil
	}

	if base.Bootstrap == nil {
		base.Bootstrap = NewLoopbackBootstrap(LoopbackBootstrapConfig{})
	}
	base.Authenticator = base.Bootstrap
	base.WSAuthenticator = base.Bootstrap
	base.Mode = AuthModeLoopback
	return NewServerGuard(base), nil
}

// Mode returns the active AuthMode.
func (g *ServerGuard) Mode() AuthMode { return g.mode }

// IsLoopbackMode reports whether the guard is operating in local-only
// LoopbackBootstrap mode (as opposed to IAP or Ticket production auth).
func (g *ServerGuard) IsLoopbackMode() bool { return g.bootstrap != nil }

// Bootstrap returns the active LoopbackBootstrap authenticator, or nil in
// production modes.
func (g *ServerGuard) Bootstrap() *LoopbackBootstrap { return g.bootstrap }

// Tickets returns the active TicketStore, or nil when ticket auth is not
// enabled.
func (g *ServerGuard) Tickets() *TicketStore { return g.tickets }

// HostGuard returns the DNS-rebinding HostGuard.
func (g *ServerGuard) HostGuard() *HostGuard { return g.hostGuard }

// RateLimiter returns the per-IP rate limiter.
func (g *ServerGuard) RateLimiter() *IPRateLimiter { return g.rateLimiter }

// SessionCap returns the concurrent WebSocket session limiter.
func (g *ServerGuard) SessionCap() *SessionCap { return g.sessionCap }

// Authenticator returns the HTTP route authenticator.
func (g *ServerGuard) Authenticator() Authenticator { return g.authenticator }

// WSAuthenticator returns the WebSocket upgrade authenticator.
func (g *ServerGuard) WSAuthenticator() Authenticator { return g.wsAuthenticator }

// TicketPath returns the configured ticket issuance route (default
// "/api/ticket").
func (g *ServerGuard) TicketPath() string { return g.ticketPath }

// BootstrapPath returns the configured loopback bootstrap redemption route
// (default "/api/bootstrap").
func (g *ServerGuard) BootstrapPath() string { return g.bootstrapPath }

// ResolveBindAddr resolves the server bind address from BIND_ADDR and port
// (falling back to PORT, then "8080"). When BIND_ADDR is unset, it returns
// LoopbackAddr(port) ("127.0.0.1:<port>"). When BIND_ADDR specifies a
// non-loopback address (such as ":8080" or "0.0.0.0:8080") while the guard is
// in loopback-only mode, ResolveBindAddr fails closed with an error requiring
// IAP_AUDIENCE or TICKET_HMAC_SECRET.
func (g *ServerGuard) ResolveBindAddr(port string) (string, error) {
	bindAddr := strings.TrimSpace(os.Getenv(EnvBindAddr))
	if bindAddr == "" {
		p := strings.TrimSpace(port)
		if p == "" {
			p = strings.TrimSpace(os.Getenv("PORT"))
		}
		return LoopbackAddr(p), nil
	}
	if !isLoopbackBindAddr(bindAddr) && g.IsLoopbackMode() {
		return "", fmt.Errorf("auth: non-loopback %s %q requires %s or %s to be configured",
			EnvBindAddr, bindAddr, EnvIAPAudience, EnvTicketHMACSecret)
	}
	return bindAddr, nil
}

// LocalBaseURL formats a bind address as a local http:// base URL suitable for
// startup notices and LoopbackBootstrap.BootstrapURL.
func LocalBaseURL(addr string) string {
	trimmed := strings.TrimSpace(addr)
	if strings.HasPrefix(trimmed, ":") {
		return "http://127.0.0.1" + trimmed
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		return strings.TrimRight(trimmed, "/")
	}
	return "http://" + trimmed
}

// BootstrapURL returns the one-time startup bootstrap URL for addr when in
// loopback mode, or an empty string in production modes.
func (g *ServerGuard) BootstrapURL(addr string) string {
	if g.bootstrap == nil {
		return ""
	}
	return g.bootstrap.BootstrapURL(LocalBaseURL(addr))
}

// PrintStartupNotice writes the one-time startup bootstrap URL directly to w
// (typically os.Stderr) when running in loopback mode so bootstrap tokens are
// never emitted to shared structured logs. It is a no-op in production modes or
// when w is nil.
func (g *ServerGuard) PrintStartupNotice(w io.Writer, appName, addr string) {
	if w == nil || g.bootstrap == nil {
		return
	}
	label := strings.TrimSpace(appName)
	if label == "" {
		label = "local UI"
	}
	_, _ = fmt.Fprintf(w, "Open %s (one-time bootstrap URL): %s\n", label, g.BootstrapURL(addr))
}

// GuardMux wraps mux with DNS-rebinding HostGuard protection (421 Misdirected
// Request for disallowed Host headers).
func (g *ServerGuard) GuardMux(mux http.Handler) http.Handler {
	return g.hostGuard.Middleware(mux)
}

// ProtectHTTP protects an HTTP route. In loopback mode it uses
// LoopbackBootstrap.Middleware so visiting GET /?bootstrap=<token> redeems the
// single-use token into an HttpOnly SameSite=Strict cookie; in production modes
// it enforces auth.Middleware(g.authenticator, next).
func (g *ServerGuard) ProtectHTTP(next http.Handler) http.Handler {
	if g.bootstrap != nil {
		return g.bootstrap.Middleware(next)
	}
	return Middleware(g.authenticator, next)
}

// ProtectWS protects a WebSocket upgrade route in fail-closed order:
// IPRateLimiter -> auth.Middleware(WSAuthenticator) -> SessionCap -> next.
// Enforcing authentication outside SessionCap guarantees unauthenticated
// callers return 401 Unauthorized without consuming concurrent session slots.
func (g *ServerGuard) ProtectWS(next http.Handler) http.Handler {
	return g.rateLimiter.Middleware(
		Middleware(g.wsAuthenticator, g.sessionCap.Middleware(next)),
	)
}

// MountAuthRoutes registers the guard's auxiliary auth endpoints on mux:
//
//   - POST <TicketPath> (default "/api/ticket") when both a primary HTTP
//     authenticator (e.g. IAP) and a TicketStore are configured.
//   - GET <BootstrapPath> (default "/api/bootstrap") when LoopbackBootstrap is
//     active (supporting Vite dev proxy cookie redemption).
func (g *ServerGuard) MountAuthRoutes(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	if g.tickets != nil && g.authenticator != nil && g.authenticator != g.tickets {
		mux.Handle("POST "+g.ticketPath,
			g.rateLimiter.Middleware(
				Middleware(g.authenticator, g.tickets.IssueHandler(nil)),
			),
		)
	}
	if g.bootstrap != nil {
		mux.Handle("GET "+g.bootstrapPath, g.bootstrap.Middleware(http.NotFoundHandler()))
	}
}

func normalizeRoutePath(raw, fallback string) string {
	p := strings.TrimSpace(raw)
	if p == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return fallback
	}
	return p
}

func isLoopbackBindAddr(bindAddr string) bool {
	trimmed := strings.TrimSpace(bindAddr)
	if trimmed == "" {
		return false
	}
	host := trimmed
	if h, _, err := net.SplitHostPort(trimmed); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}
