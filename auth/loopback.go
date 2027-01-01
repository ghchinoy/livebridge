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
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	// EnvAllowedHosts is the comma-separated environment variable read by
	// NewHostGuardFromEnv.
	EnvAllowedHosts = "ALLOWED_HOSTS"

	// DefaultBootstrapCookieName is the default session cookie set by
	// LoopbackBootstrap.
	DefaultBootstrapCookieName = "livebridge_session"

	// DefaultBootstrapQueryParam is the default query parameter carrying the
	// one-time startup bootstrap token.
	DefaultBootstrapQueryParam = "bootstrap"
)

// LoopbackAddr formats a loopback-only bind address ("127.0.0.1:<port>") so
// local-first servers do not accidentally expose tools or Gemini quota on
// 0.0.0.0. An empty port defaults to "8080"; a leading ":" (e.g. ":8083") is
// stripped automatically.
func LoopbackAddr(port string) string {
	p := strings.TrimSpace(port)
	p = strings.TrimPrefix(p, ":")
	if p == "" {
		p = "8080"
	}
	return net.JoinHostPort("127.0.0.1", p)
}

// HostGuardConfig configures DNS-rebinding Host header validation.
type HostGuardConfig struct {
	// AllowedHosts lists additional permitted hostnames (case-insensitive,
	// without port). Entries prefixed with "*." match any subdomain of the
	// suffix (for example "*.internal.example").
	AllowedHosts []string

	// AllowTailscale permits Tailscale MagicDNS "*.ts.net" hostnames.
	AllowTailscale bool
}

// HostGuard defends local and single-tenant servers against DNS-rebinding
// attacks by validating the HTTP Host header against a strict allowlist:
//
//   - "localhost" (case-insensitive)
//   - any valid IPv4 or IPv6 literal (including 127.0.0.1 and ::1)
//   - "*.ts.net" MagicDNS names when AllowTailscale is enabled (default true)
//   - explicit hostnames (or "*.domain" wildcards) from ALLOWED_HOSTS
//
// Disallowed hosts are rejected with 421 Misdirected Request.
type HostGuard struct {
	exact          map[string]bool
	wildcards      []string // lowercase ".suffix"
	allowTailscale bool
}

// NewHostGuard parses a comma-separated list of additional allowed hostnames
// and enables Tailscale *.ts.net hostnames by default.
func NewHostGuard(allowedHostsCSV string) *HostGuard {
	var hosts []string
	for _, h := range strings.Split(allowedHostsCSV, ",") {
		if trimmed := strings.TrimSpace(h); trimmed != "" {
			hosts = append(hosts, trimmed)
		}
	}
	return NewHostGuardWithConfig(HostGuardConfig{
		AllowedHosts:   hosts,
		AllowTailscale: true,
	})
}

// NewHostGuardWithConfig constructs a HostGuard with explicit configuration.
func NewHostGuardWithConfig(cfg HostGuardConfig) *HostGuard {
	g := &HostGuard{
		exact:          make(map[string]bool),
		allowTailscale: cfg.AllowTailscale,
	}
	for _, raw := range cfg.AllowedHosts {
		h := strings.ToLower(strings.TrimSpace(raw))
		if h == "" {
			continue
		}
		if strings.HasPrefix(h, "*.") {
			suffix := strings.TrimPrefix(h, "*") // ".example.com"
			if len(suffix) > 1 && !strings.ContainsAny(suffix, " \t\r\n/@") {
				g.wildcards = append(g.wildcards, suffix)
			}
			continue
		}
		if stripped, ok := extractHostname(h); ok {
			g.exact[strings.ToLower(stripped)] = true
		}
	}
	return g
}

// NewHostGuardFromEnv constructs a HostGuard using ALLOWED_HOSTS.
func NewHostGuardFromEnv() *HostGuard {
	return NewHostGuard(os.Getenv(EnvAllowedHosts))
}

// AllowsHost reports whether hostHeader (with or without port) is permitted.
func (g *HostGuard) AllowsHost(hostHeader string) bool {
	if g == nil {
		return false
	}
	host, ok := extractHostname(hostHeader)
	if !ok || host == "" {
		return false
	}
	lower := strings.ToLower(host)
	if lower == "localhost" {
		return true
	}
	if _, err := netip.ParseAddr(lower); err == nil {
		return true
	}
	if g.allowTailscale && strings.HasSuffix(lower, ".ts.net") && len(lower) > len(".ts.net") {
		return true
	}
	if g.exact[lower] {
		return true
	}
	for _, suffix := range g.wildcards {
		if strings.HasSuffix(lower, suffix) && len(lower) > len(suffix) {
			return true
		}
	}
	return false
}

// Allows reports whether r.Host is permitted by g.
func (g *HostGuard) Allows(r *http.Request) bool {
	return g.AllowsHost(r.Host)
}

// Middleware wraps next and rejects requests whose Host header is not
// permitted with 421 Misdirected Request.
func (g *HostGuard) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !g.Allows(r) {
			slog.Warn("rejected request with disallowed Host header; set ALLOWED_HOSTS to permit it",
				"host_len", len(r.Host), "path", r.URL.Path)
			http.Error(w, "Host not allowed", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func extractHostname(hostport string) (string, bool) {
	hostport = strings.TrimSpace(hostport)
	if hostport == "" || strings.ContainsAny(hostport, " \t\r\n/@\\") {
		return "", false
	}
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		if h == "" {
			return "", false
		}
		return h, true
	}
	if strings.HasPrefix(hostport, "[") {
		if !strings.HasSuffix(hostport, "]") {
			return "", false
		}
		inner := hostport[1 : len(hostport)-1]
		if _, err := netip.ParseAddr(inner); err != nil {
			return "", false
		}
		return inner, true
	}
	// Bare IPv6 without brackets is invalid in HTTP Host headers, and any
	// remaining colon indicates a malformed host:port.
	if strings.Contains(hostport, ":") {
		if _, err := netip.ParseAddr(hostport); err == nil {
			return hostport, true
		}
		return "", false
	}
	return hostport, true
}

// LoopbackBootstrapConfig configures single-use startup bootstrap session
// authentication for local-first servers.
type LoopbackBootstrapConfig struct {
	// BootstrapToken is the single-use startup token. When empty,
	// NewLoopbackBootstrap generates a 32-byte crypto/rand hex token (64 hex
	// characters).
	BootstrapToken string

	// CookieName is the HTTP session cookie name. Defaults to
	// DefaultBootstrapCookieName ("livebridge_session").
	CookieName string

	// QueryParam is the query parameter checked for the startup bootstrap
	// token. Defaults to DefaultBootstrapQueryParam ("bootstrap").
	QueryParam string

	// RedirectPath is the destination of the 303 See Other redirect issued
	// after consuming the bootstrap token. Defaults to "/".
	RedirectPath string

	// Subject is the Identity.Subject assigned to authenticated loopback
	// sessions. Defaults to "loopback".
	Subject string

	// SessionTTL optionally bounds how long the issued session cookie remains
	// valid. When <= 0, the cookie is a browser session cookie valid for the
	// lifetime of the server process.
	SessionTTL time.Duration

	// SecureCookie forces the Secure attribute on the session cookie even over
	// plain HTTP. When false, Secure is automatically enabled when r.TLS != nil.
	SecureCookie bool

	// Now optionally overrides time.Now for deterministic unit testing.
	Now func() time.Time
}

// LoopbackBootstrap protects a local server across the loopback process
// boundary. On startup, the server prints a one-time URL containing
// ?bootstrap=<hex>. Visiting that URL validates the token in constant time,
// burns it atomically, sets an HttpOnly, SameSite=Strict session cookie, and
// responds with 303 See Other to RedirectPath (stripping the token from browser
// history). All subsequent HTTP and WebSocket requests must present that cookie.
type LoopbackBootstrap struct {
	bootstrapToken []byte
	cookieName     string
	queryParam     string
	redirectPath   string
	subject        string
	sessionTTL     time.Duration
	secureCookie   bool
	now            func() time.Time

	mu               sync.Mutex
	consumed         bool
	sessionToken     []byte
	sessionExpiresAt time.Time
}

// NewLoopbackBootstrap initializes a LoopbackBootstrap authenticator.
func NewLoopbackBootstrap(cfg LoopbackBootstrapConfig) *LoopbackBootstrap {
	tok := strings.TrimSpace(cfg.BootstrapToken)
	if tok == "" {
		var raw [32]byte
		_, _ = rand.Read(raw[:])
		tok = hex.EncodeToString(raw[:])
	}
	cookieName := strings.TrimSpace(cfg.CookieName)
	if cookieName == "" {
		cookieName = DefaultBootstrapCookieName
	}
	queryParam := strings.TrimSpace(cfg.QueryParam)
	if queryParam == "" {
		queryParam = DefaultBootstrapQueryParam
	}
	redirectPath := strings.TrimSpace(cfg.RedirectPath)
	if redirectPath == "" || !strings.HasPrefix(redirectPath, "/") || strings.HasPrefix(redirectPath, "//") {
		redirectPath = "/"
	}
	subject := strings.TrimSpace(cfg.Subject)
	if subject == "" {
		subject = "loopback"
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &LoopbackBootstrap{
		bootstrapToken: []byte(tok),
		cookieName:     cookieName,
		queryParam:     queryParam,
		redirectPath:   redirectPath,
		subject:        subject,
		sessionTTL:     cfg.SessionTTL,
		secureCookie:   cfg.SecureCookie,
		now:            nowFn,
	}
}

// BootstrapToken returns the single-use startup token to display to the local
// user. Never log this value in shared production logs.
func (b *LoopbackBootstrap) BootstrapToken() string {
	return string(b.bootstrapToken)
}

// BootstrapURL builds the one-time startup URL for baseURL (for example
// "http://127.0.0.1:8083").
func (b *LoopbackBootstrap) BootstrapURL(baseURL string) string {
	return b.BootstrapURLWithPath(baseURL, b.redirectPath)
}

// BootstrapURLWithPath builds the one-time startup URL for baseURL using an
// explicit redemption path (for example "/api/bootstrap" when proxied behind a
// Vite dev server).
func (b *LoopbackBootstrap) BootstrapURLWithPath(baseURL, path string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	p := normalizeRoutePath(path, b.redirectPath)
	return base + p + "?" + url.QueryEscape(b.queryParam) + "=" + url.QueryEscape(string(b.bootstrapToken))
}

// Authenticate implements Authenticator by validating the HttpOnly session
// cookie in constant time.
func (b *LoopbackBootstrap) Authenticate(r *http.Request) (Identity, error) {
	if b == nil {
		return Identity{}, ErrUnauthenticated
	}
	cookie, err := r.Cookie(b.cookieName)
	if err != nil || cookie.Value == "" {
		return Identity{}, ErrUnauthenticated
	}

	b.mu.Lock()
	sessionToken := b.sessionToken
	expiresAt := b.sessionExpiresAt
	ttl := b.sessionTTL
	b.mu.Unlock()

	if len(sessionToken) == 0 {
		return Identity{}, ErrInvalidToken
	}
	if subtle.ConstantTimeCompare([]byte(cookie.Value), sessionToken) != 1 {
		return Identity{}, ErrInvalidToken
	}
	if ttl > 0 && b.now().UTC().After(expiresAt) {
		return Identity{}, ErrTokenExpired
	}
	return Identity{
		Subject:  b.subject,
		Provider: "loopback-cookie",
	}, nil
}

// Middleware handles single-use ?bootstrap=<hex> redemption (303 See Other +
// HttpOnly SameSite=Strict cookie) and requires the session cookie on all other
// requests, injecting the authenticated Identity into r.Context().
func (b *LoopbackBootstrap) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.Query().Has(b.queryParam) {
			candidate := r.URL.Query().Get(b.queryParam)
			sessionValue, ok := b.redeemBootstrap(candidate)
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			if !ok {
				b.writeUnauthorized(w, r, true)
				return
			}
			cookie := &http.Cookie{
				Name:     b.cookieName,
				Value:    sessionValue,
				Path:     "/",
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
				Secure:   b.secureCookie || r.TLS != nil,
			}
			if b.sessionTTL > 0 {
				cookie.MaxAge = int(b.sessionTTL.Seconds())
			}
			http.SetCookie(w, cookie)
			http.Redirect(w, r, b.redirectPath, http.StatusSeeOther)
			return
		}

		id, err := b.Authenticate(r)
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			b.writeUnauthorized(w, r, false)
			return
		}
		next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), id)))
	})
}

func (b *LoopbackBootstrap) redeemBootstrap(candidate string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	match := subtle.ConstantTimeCompare([]byte(candidate), b.bootstrapToken) == 1
	if !match || b.consumed {
		return "", false
	}

	var raw [32]byte
	_, _ = rand.Read(raw[:])
	session := hex.EncodeToString(raw[:])

	b.consumed = true
	b.sessionToken = []byte(session)
	if b.sessionTTL > 0 {
		b.sessionExpiresAt = b.now().UTC().Add(b.sessionTTL)
	}
	return session, true
}

func (b *LoopbackBootstrap) writeUnauthorized(w http.ResponseWriter, r *http.Request, invalidBootstrap bool) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	reason := "This local server requires a one-time bootstrap URL to establish a browser session."
	if invalidBootstrap {
		reason = "This one-time bootstrap URL is invalid or has already been used."
	}

	if strings.Contains(r.Header.Get("Accept"), "text/html") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\">" +
			"<title>401 Unauthorized — Local Bootstrap Required</title>" +
			"<style>body{font-family:system-ui,-apple-system,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1.25rem;line-height:1.5;color:#111;background:#fafafa}" +
			"code{background:#eee;padding:.15rem .35rem;border-radius:4px}</style></head><body>" +
			"<h1>Local Session Required (401)</h1><p>" + reason + "</p>" +
			"<p>Open the <code>?" + b.queryParam + "=...</code> URL printed in your server terminal. " +
			"If that one-time link was already consumed in another browser or tab, restart the local server to print a fresh bootstrap URL.</p>" +
			"</body></html>"))
		return
	}

	http.Error(w, "Unauthorized: "+reason+" Open the one-time ?"+b.queryParam+"=... URL printed in your server terminal (or restart the server for a fresh link).", http.StatusUnauthorized)
}
