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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"strings"
)

// Sentinel authentication errors returned by Authenticator implementations.
var (
	// ErrUnauthenticated indicates that no credential was presented on the request.
	ErrUnauthenticated = errors.New("auth: unauthenticated")
	// ErrInvalidToken indicates that a presented credential failed verification.
	ErrInvalidToken = errors.New("auth: invalid token")
	// ErrTokenExpired indicates that a presented credential has passed its expiry.
	ErrTokenExpired = errors.New("auth: token expired")
	// ErrTokenReplayed indicates that a single-use credential was already consumed.
	ErrTokenReplayed = errors.New("auth: token already used")
)

// Identity represents an authenticated principal attached to a request context.
type Identity struct {
	// Subject is the stable unique identifier for the principal (for example
	// the IAP JWT "sub" claim or "loopback" for local bootstrap sessions).
	Subject string

	// Email is the optional verified email address for the principal.
	Email string

	// Provider identifies the mechanism that authenticated the request
	// (for example "iap", "ticket", or "loopback-cookie").
	Provider string

	// Claims carries optional non-secret attributes extracted from the credential.
	Claims map[string]any
}

// clone returns a shallow copy of Identity with a cloned Claims map so callers
// cannot mutate stored state across requests.
func (id Identity) clone() Identity {
	out := id
	if id.Claims != nil {
		out.Claims = maps.Clone(id.Claims)
	}
	return out
}

type identityContextKey struct{}

// WithIdentity returns a child context carrying id.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityContextKey{}, id.clone())
}

// IdentityFromContext extracts the authenticated Identity stored by WithIdentity
// or Middleware.
func IdentityFromContext(ctx context.Context) (Identity, bool) {
	if ctx == nil {
		return Identity{}, false
	}
	id, ok := ctx.Value(identityContextKey{}).(Identity)
	if !ok {
		return Identity{}, false
	}
	return id.clone(), true
}

// OwnerKey returns a canonical, provider-namespaced principal key suitable for
// per-user in-memory stores (for example "iap:accounts.google.com:123" or
// "loopback-cookie:loopback"). Namespacing Provider alongside Subject prevents
// cross-provider collisions when multiple authenticators are active. Returns
// "anonymous" when no authenticated Identity with a non-empty Subject is
// attached to ctx.
func OwnerKey(ctx context.Context) string {
	id, ok := IdentityFromContext(ctx)
	if !ok {
		return "anonymous"
	}
	sub := strings.TrimSpace(id.Subject)
	if sub == "" {
		return "anonymous"
	}
	prov := strings.TrimSpace(id.Provider)
	if prov == "" {
		prov = "unknown"
	}
	return prov + ":" + sub
}

// OwnerHash returns a deterministic, filesystem-safe 16-character lowercase
// hex digest of OwnerKey(ctx) (first 64 bits of SHA-256), suitable for naming
// per-user subdirectories inside an os.OpenRoot-confined storage root.
func OwnerHash(ctx context.Context) string {
	sum := sha256.Sum256([]byte(OwnerKey(ctx)))
	return hex.EncodeToString(sum[:8])
}

// Authenticator validates an incoming HTTP or WebSocket upgrade request and
// returns the authenticated Identity. Implementations must never log raw
// credentials, tokens, or session cookies.
type Authenticator interface {
	Authenticate(r *http.Request) (Identity, error)
}

// AuthenticatorFunc adapts an ordinary function into an Authenticator.
type AuthenticatorFunc func(r *http.Request) (Identity, error)

// Authenticate invokes f(r).
func (f AuthenticatorFunc) Authenticate(r *http.Request) (Identity, error) {
	return f(r)
}

// AnyAuthenticator returns an Authenticator that tries each non-nil
// authenticator in order and succeeds on the first valid Identity. If all
// authenticators fail, the last error (or ErrUnauthenticated when none are
// provided) is returned.
func AnyAuthenticator(auths ...Authenticator) Authenticator {
	var list []Authenticator
	for _, a := range auths {
		if a != nil {
			list = append(list, a)
		}
	}
	return AuthenticatorFunc(func(r *http.Request) (Identity, error) {
		if len(list) == 0 {
			return Identity{}, ErrUnauthenticated
		}
		var lastErr error
		for _, a := range list {
			id, err := a.Authenticate(r)
			if err == nil {
				return id, nil
			}
			lastErr = err
		}
		return Identity{}, lastErr
	})
}

// Middleware wraps next with request authentication using authenticator.
//
// On success, the authenticated Identity is attached to the request context
// (retrievable via IdentityFromContext). On failure, Middleware responds with
// 401 Unauthorized and Cache-Control: no-store without invoking next.
//
// Passing a nil authenticator fails closed with 500 Internal Server Error so
// misconfiguration never silently bypasses authentication.
func Middleware(authenticator Authenticator, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authenticator == nil {
			slog.Error("auth.Middleware invoked with nil authenticator; failing closed",
				"method", r.Method, "path", r.URL.Path)
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Authentication misconfigured", http.StatusInternalServerError)
			return
		}
		id, err := authenticator.Authenticate(r)
		if err != nil {
			slog.Warn("authentication rejected",
				"method", r.Method, "path", r.URL.Path, "reason", authErrorCategory(err))
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), id)))
	})
}

func authErrorCategory(err error) string {
	switch {
	case errors.Is(err, ErrUnauthenticated):
		return "unauthenticated"
	case errors.Is(err, ErrTokenExpired):
		return "expired"
	case errors.Is(err, ErrTokenReplayed):
		return "replayed"
	case errors.Is(err, ErrInvalidToken):
		return "invalid"
	default:
		return "rejected"
	}
}
