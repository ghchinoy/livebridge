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
	"context"
	"errors"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/gorilla/websocket"
)

// Default request and WebSocket frame size limits.
const (
	MaxInitialConfigBytes = 16 << 20 // 16 MiB (2K 9:16 base64 avatar + persona/grounding)
	MaxClientMessageBytes = 8 << 20  // 8 MiB (16 kHz PCM chunks, 1 FPS JPEG vision frames, tool results)
	MaxGenerateAvatarBody = 16 << 20 // 16 MiB (/api/generate-avatar reference image body)
	MaxDescribeImageBody  = 8 << 20  // 8 MiB (/api/describe-image upload body)
)

// OriginPolicy decides which browser origins may call HTTP APIs and upgrade
// Live WebSockets, preventing cross-site WebSocket hijacking.
//
// Permitted requests:
//   - requests with no Origin header (unless Sec-Fetch-Site explicitly reports cross-site);
//   - same-origin requests (Origin host == request Host);
//   - loopback origins when the server itself was reached on a loopback interface
//     (allowing local Vite dev servers such as localhost:5173 -> localhost:8080);
//   - exact scheme://host[:port] matches listed in ALLOWED_ORIGINS.
type OriginPolicy struct {
	allowed map[string]bool
}

// NewOriginPolicy parses a comma-separated list of allowed origins
// (e.g. "https://avatar.example.com,http://partner.test:3000").
func NewOriginPolicy(allowedCSV string) *OriginPolicy {
	p := &OriginPolicy{allowed: map[string]bool{}}
	for _, o := range strings.Split(allowedCSV, ",") {
		o = strings.TrimRight(strings.ToLower(strings.TrimSpace(o)), "/")
		if o != "" {
			p.allowed[o] = true
		}
	}
	return p
}

// NewOriginPolicyFromEnv constructs an OriginPolicy from ALLOWED_ORIGINS.
func NewOriginPolicyFromEnv() *OriginPolicy {
	return NewOriginPolicy(os.Getenv("ALLOWED_ORIGINS"))
}

// AllowedCount returns the number of explicitly configured ALLOWED_ORIGINS entries.
func (p *OriginPolicy) AllowedCount() int {
	if p == nil {
		return 0
	}
	return len(p.allowed)
}

// parseCanonicalOrigin validates that raw is a well-formed HTTP(S) origin
// containing only scheme and host[:port] (no userinfo, path, query, or fragment)
// and returns its canonical lowercase scheme://host[:port] representation.
func parseCanonicalOrigin(raw string) (string, *url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", nil, false
	}
	if u.User != nil || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", nil, false
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), u, true
}

func requestIsTLS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

// Allows reports whether r is permitted by this policy.
func (p *OriginPolicy) Allows(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return !strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site")
	}
	canonical, u, ok := parseCanonicalOrigin(origin)
	if !ok {
		return false
	}
	if p != nil && p.allowed[canonical] {
		return true
	}
	if requestIsTLS(r) && !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	return IsLoopbackHost(u.Hostname()) && IsLoopbackHost(HostOnly(r.Host))
}

// WithCORS wraps next with strict origin validation, rejecting disallowed
// origins with 403 Forbidden and echoing canonical Access-Control-Allow-Origin
// only for permitted origins.
func (p *OriginPolicy) WithCORS(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		if !p.Allows(r) {
			http.Error(w, "Origin not allowed", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			if canonical, _, ok := parseCanonicalOrigin(origin); ok {
				w.Header().Set("Access-Control-Allow-Origin", canonical)
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type, Content-Length, Accept-Encoding, Authorization, X-Livebridge-Session")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next(w, r)
	}
}

// ProtectMutation wraps a state-changing HTTP handler (such as POST, PUT,
// PATCH, or DELETE) with strict same-origin/ALLOWED_ORIGINS CSRF validation.
// It always sets "Vary: Origin", rejects disallowed origins with 403 Forbidden,
// and—when requireJSON is true—requires a Content-Type starting with
// "application/json" (rejecting non-JSON bodies with 415 Unsupported Media
// Type). A nil OriginPolicy enforces the default same-origin + loopback policy.
func (p *OriginPolicy) ProtectMutation(requireJSON bool, next http.Handler) http.Handler {
	policy := p
	if policy == nil {
		policy = NewOriginPolicy("")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		if !policy.Allows(r) {
			http.Error(w, "Origin not allowed", http.StatusForbidden)
			return
		}
		if requireJSON {
			mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mediaType != "application/json" {
				http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Upgrader returns a websocket.Upgrader enforcing p.Allows on every upgrade.
func (p *OriginPolicy) Upgrader() websocket.Upgrader {
	return websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool {
			if p.Allows(r) {
				return true
			}
			slog.Warn("rejected WebSocket upgrade; set ALLOWED_ORIGINS to permit it",
				"origin", TruncateRunes(r.Header.Get("Origin"), MaxLoggedValueRunes),
				"host", TruncateRunes(r.Host, MaxLoggedValueRunes),
			)
			return false
		},
	}
}

// HostOnly strips any port or IPv6 brackets from hostport.
func HostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return strings.Trim(hostport, "[]")
}

// IsLoopbackHost reports whether h is "localhost" or a loopback IP address.
func IsLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// NewHTTPServer returns an *http.Server configured with slowloris header and
// idle timeouts, intentionally leaving ReadTimeout and WriteTimeout unset so
// long-lived (~10 minute) Live WebSocket streams and image syntheses are not
// prematurely terminated.
func NewHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
}

// DefaultShutdownTimeout bounds graceful HTTP server shutdown in RunHTTPServer.
const DefaultShutdownTimeout = 10 * time.Second

// RunHTTPServer starts srv.ListenAndServe and gracefully shuts srv down with
// DefaultShutdownTimeout when ctx is canceled (for example via
// signal.NotifyContext). It returns nil on clean context-triggered shutdown.
func RunHTTPServer(ctx context.Context, srv *http.Server) error {
	if ctx == nil {
		ctx = context.Background()
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), DefaultShutdownTimeout)
		defer cancel()
		shutdownErr := srv.Shutdown(shutdownCtx)
		serveErr := <-errCh
		if shutdownErr != nil {
			return shutdownErr
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		return nil
	}
}

// AllowedValues returns registry with def prepended when def is non-empty and
// not already present.
func AllowedValues(def string, registry []string) []string {
	if def == "" || slices.Contains(registry, def) {
		return slices.Clone(registry)
	}
	return append([]string{def}, registry...)
}

// DefaultWebmcpPermissionsPolicy restricts WebMCP's document.modelContext API
// to same-origin documents so cross-origin iframes cannot register or invoke
// page tools (Chrome 154–159 Origin Trial).
const DefaultWebmcpPermissionsPolicy = "tools=(self)"

// ToolCompositionPermissionsPolicy is the W3C WebMCP PR #433 Permissions-Policy
// directive replacing "tools=(self)" on Dec 2026+ spec-head browsers. Set
// WebmcpHeadersConfig.PermissionsPolicy to ToolCompositionPermissionsPolicy (or
// combine both directives during the transition window).
const ToolCompositionPermissionsPolicy = "tool-composition=(self)"

// WebmcpHeadersConfig configures HTTP response headers added by WebmcpHeaders.
type WebmcpHeadersConfig struct {
	// PermissionsPolicy sets the Permissions-Policy header value. When empty
	// and DisablePermissionsPolicy is false, defaults to
	// DefaultWebmcpPermissionsPolicy ("tools=(self)").
	PermissionsPolicy string

	// DisablePermissionsPolicy disables setting Permissions-Policy (for example
	// when an outer proxy or middleware owns the full Permissions-Policy header).
	DisablePermissionsPolicy bool

	// OriginTrialTokens lists Chrome/Edge WebMCP Origin Trial tokens. Each
	// token is sent as its own Origin-Trial header so multi-origin deployments
	// (such as a Cloud Run *.run.app URL plus a custom domain) work without
	// hardcoding tokens into HTML.
	OriginTrialTokens []string
}

// ParseOriginTrialTokens splits comma- or whitespace-separated Origin Trial
// tokens (for example from the WEBMCP_OT_TOKEN environment variable). Base64
// Origin Trial tokens contain neither commas nor whitespace.
func ParseOriginTrialTokens(raw string) []string {
	tokens := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
	if len(tokens) == 0 {
		return nil
	}
	return tokens
}

// NewWebmcpHeadersFromEnv constructs a WebmcpHeadersConfig with
// DefaultWebmcpPermissionsPolicy and Origin Trial tokens parsed from
// WEBMCP_OT_TOKEN.
func NewWebmcpHeadersFromEnv() WebmcpHeadersConfig {
	return WebmcpHeadersConfig{
		PermissionsPolicy: DefaultWebmcpPermissionsPolicy,
		OriginTrialTokens: ParseOriginTrialTokens(os.Getenv("WEBMCP_OT_TOKEN")),
	}
}

// WebmcpHeaders wraps next to emit WebMCP security and Origin Trial headers
// (Permissions-Policy: tools=(self) and one Origin-Trial header per configured
// token). If an outer middleware has already set Permissions-Policy, the
// configured directive is appended rather than overwriting existing directives.
func WebmcpHeaders(cfg WebmcpHeadersConfig, next http.Handler) http.Handler {
	var policy string
	if !cfg.DisablePermissionsPolicy {
		policy = strings.TrimSpace(cfg.PermissionsPolicy)
		if policy == "" {
			policy = DefaultWebmcpPermissionsPolicy
		}
	}

	var tokens []string
	for _, raw := range cfg.OriginTrialTokens {
		tok := strings.TrimSpace(raw)
		if tok == "" || strings.ContainsAny(tok, "\r\n") {
			continue
		}
		tokens = append(tokens, tok)
	}

	if policy == "" && len(tokens) == 0 {
		return next
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		if policy != "" {
			if existing := h.Get("Permissions-Policy"); existing == "" {
				h.Set("Permissions-Policy", policy)
			} else if !strings.Contains(existing, policy) {
				h.Set("Permissions-Policy", existing+", "+policy)
			}
		}
		for _, tok := range tokens {
			h.Add("Origin-Trial", tok)
		}
		next.ServeHTTP(w, r)
	})
}

// ResolveAllowed returns requested if it equals def or appears in registry,
// falling back to def and logging a warning otherwise.
func ResolveAllowed(kind, requested, def string, registry []string) string {
	requested = strings.TrimSpace(requested)
	if requested == "" || requested == def {
		return def
	}
	if slices.Contains(registry, requested) {
		return requested
	}
	slog.Warn("rejected client-requested value not in allowlist; using default",
		"kind", kind,
		"requested", TruncateRunes(requested, MaxLoggedValueRunes),
		"default", def,
	)
	return def
}
