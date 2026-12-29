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
	"container/list"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultTicketTTL is the default lifetime of a single-use WebSocket ticket.
	DefaultTicketTTL = 60 * time.Second

	// DefaultMaxPendingTickets bounds unconsumed tickets held in memory.
	DefaultMaxPendingTickets = 10000

	// DefaultTicketQueryParam is the default query parameter checked for
	// WebSocket upgrade tickets.
	DefaultTicketQueryParam = "ticket"

	// EnvTicketHMACSecret is the environment variable read by
	// NewTicketStoreFromEnv.
	EnvTicketHMACSecret = "TICKET_HMAC_SECRET"

	// defaultTicketSweepLimit caps lazy expired-ticket evictions performed
	// under the TicketStore mutex on each Issue or VerifyAndConsume call so
	// simultaneous expirations cannot cause O(N) tail-latency spikes.
	defaultTicketSweepLimit = 64
)

// TicketConfig configures a TicketStore.
type TicketConfig struct {
	// Secret is the HMAC-SHA256 signing key. When empty, NewTicketStore
	// generates a cryptographically random 32-byte key suitable for
	// single-instance servers.
	Secret []byte

	// TTL is how long each issued ticket remains valid. Defaults to
	// DefaultTicketTTL (60s) when <= 0.
	TTL time.Duration

	// MaxPending caps the number of unconsumed tickets kept in memory.
	// When full after sweeping expired tickets, the oldest unconsumed ticket
	// is evicted. Defaults to DefaultMaxPendingTickets (10000) when <= 0.
	MaxPending int

	// QueryParam is the URL query parameter checked by Authenticate when no
	// Authorization: Bearer header is present. Defaults to
	// DefaultTicketQueryParam ("ticket").
	QueryParam string

	// Now optionally overrides time.Now for deterministic unit testing.
	Now func() time.Time
}

type ticketPayload struct {
	ID    string `json:"id"`
	Sub   string `json:"sub"`
	Email string `json:"email,omitempty"`
	Exp   int64  `json:"exp"`
}

type pendingTicket struct {
	id        string
	identity  Identity
	expiresAt time.Time
}

// TicketStore issues and verifies short-lived, single-use HMAC-SHA256
// WebSocket upgrade tickets.
//
// Because browser WebSocket constructors cannot attach arbitrary HTTP headers,
// a browser first exchanges its primary HTTP authentication (e.g. IAP or
// session cookie) at POST /api/ticket for a single-use ticket, then connects
// to wss://.../ws?ticket=<token>.
type TicketStore struct {
	secret     []byte
	ttl        time.Duration
	maxPending int
	queryParam string
	now        func() time.Time

	mu      sync.Mutex
	pending map[string]*list.Element
	order   *list.List // front = oldest / earliest expiry
}

// NewTicketStore creates a new TicketStore with defaults applied for unset
// fields.
func NewTicketStore(cfg TicketConfig) *TicketStore {
	var secret []byte
	if len(cfg.Secret) > 0 {
		secret = bytes.Clone(cfg.Secret)
	} else {
		secret = make([]byte, 32)
		_, _ = rand.Read(secret)
	}

	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = DefaultTicketTTL
	}
	maxPending := cfg.MaxPending
	if maxPending <= 0 {
		maxPending = DefaultMaxPendingTickets
	}
	queryParam := strings.TrimSpace(cfg.QueryParam)
	if queryParam == "" {
		queryParam = DefaultTicketQueryParam
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &TicketStore{
		secret:     secret,
		ttl:        ttl,
		maxPending: maxPending,
		queryParam: queryParam,
		now:        nowFn,
		pending:    make(map[string]*list.Element),
		order:      list.New(),
	}
}

// QueryParam returns the URL query parameter name checked by Authenticate
// (default DefaultTicketQueryParam, "ticket").
func (s *TicketStore) QueryParam() string {
	if s == nil || s.queryParam == "" {
		return DefaultTicketQueryParam
	}
	return s.queryParam
}

// NewTicketStoreFromEnv constructs a TicketStore using the TICKET_HMAC_SECRET
// environment variable. Unlike NewTicketStore, it fails closed with an error
// when TICKET_HMAC_SECRET is unset or contains only whitespace so multi-instance
// deployments (such as Cloud Run) fail fast instead of silently generating
// ephemeral per-process keys.
func NewTicketStoreFromEnv() (*TicketStore, error) {
	secret := strings.TrimSpace(os.Getenv(EnvTicketHMACSecret))
	if secret == "" {
		return nil, fmt.Errorf("auth: %s is required", EnvTicketHMACSecret)
	}
	return NewTicketStore(TicketConfig{
		Secret: []byte(secret),
	}), nil
}

// Issue mints a single-use HMAC-SHA256 ticket bound to id and returns the
// encoded token and its expiration timestamp.
func (s *TicketStore) Issue(id Identity) (string, time.Time, error) {
	sub := strings.TrimSpace(id.Subject)
	if sub == "" {
		return "", time.Time{}, errors.New("auth: cannot issue ticket for empty Identity.Subject")
	}

	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	nonceID := hex.EncodeToString(nonce[:])

	now := s.now().UTC()
	expiresAt := now.Add(s.ttl)

	payload := ticketPayload{
		ID:    nonceID,
		Sub:   sub,
		Email: strings.TrimSpace(id.Email),
		Exp:   expiresAt.Unix(),
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("auth: marshal ticket payload: %w", err)
	}
	encodedPayload := base64.RawURLEncoding.EncodeToString(rawPayload)
	sig := s.sign(encodedPayload)
	token := encodedPayload + "." + base64.RawURLEncoding.EncodeToString(sig)

	storedID := id.clone()
	storedID.Subject = sub
	storedID.Email = payload.Email
	if prov := strings.TrimSpace(id.Provider); prov != "" {
		storedID.Provider = prov
	} else {
		storedID.Provider = "ticket"
	}

	s.mu.Lock()
	s.sweepExpiredLocked(now, defaultTicketSweepLimit)
	for len(s.pending) >= s.maxPending && s.order.Len() > 0 {
		oldest := s.order.Front()
		entry := oldest.Value.(*pendingTicket)
		delete(s.pending, entry.id)
		s.order.Remove(oldest)
	}
	elem := s.order.PushBack(&pendingTicket{
		id:        nonceID,
		identity:  storedID,
		expiresAt: expiresAt,
	})
	s.pending[nonceID] = elem
	s.mu.Unlock()

	return token, expiresAt, nil
}

// VerifyAndConsume verifies token's HMAC-SHA256 signature in constant time,
// checks expiration, and atomically consumes its single-use nonce so replays
// are rejected with ErrTokenReplayed.
func (s *TicketStore) VerifyAndConsume(token string) (Identity, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return Identity{}, ErrUnauthenticated
	}

	encodedPayload, encodedSig, ok := strings.Cut(token, ".")
	if !ok || encodedPayload == "" || encodedSig == "" || strings.Contains(encodedSig, ".") {
		return Identity{}, ErrInvalidToken
	}

	gotSig, err := base64.RawURLEncoding.DecodeString(encodedSig)
	if err != nil {
		return Identity{}, ErrInvalidToken
	}
	expectedSig := s.sign(encodedPayload)
	if !hmac.Equal(gotSig, expectedSig) {
		return Identity{}, ErrInvalidToken
	}

	rawPayload, err := base64.RawURLEncoding.DecodeString(encodedPayload)
	if err != nil {
		return Identity{}, ErrInvalidToken
	}
	var payload ticketPayload
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return Identity{}, ErrInvalidToken
	}
	if payload.ID == "" || payload.Sub == "" || payload.Exp <= 0 {
		return Identity{}, ErrInvalidToken
	}

	now := s.now().UTC()

	s.mu.Lock()
	elem, exists := s.pending[payload.ID]
	if !exists {
		s.sweepExpiredLocked(now, defaultTicketSweepLimit)
		s.mu.Unlock()
		if now.Unix() > payload.Exp {
			return Identity{}, ErrTokenExpired
		}
		return Identity{}, ErrTokenReplayed
	}
	entry := elem.Value.(*pendingTicket)
	delete(s.pending, payload.ID)
	s.order.Remove(elem)
	s.sweepExpiredLocked(now, defaultTicketSweepLimit)
	s.mu.Unlock()

	if now.After(entry.expiresAt) || now.Unix() > payload.Exp {
		return Identity{}, ErrTokenExpired
	}
	if entry.identity.Subject != payload.Sub {
		return Identity{}, ErrInvalidToken
	}
	return entry.identity.clone(), nil
}

// PendingCount returns the number of currently tracked unconsumed tickets.
func (s *TicketStore) PendingCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepExpiredLocked(s.now().UTC(), 0)
	return len(s.pending)
}

// Authenticate implements Authenticator by reading a ticket from either an
// Authorization: Bearer <token> header or the configured URL query parameter
// (default ?ticket=), then verifying and consuming it.
func (s *TicketStore) Authenticate(r *http.Request) (Identity, error) {
	token := extractBearerToken(r.Header.Get("Authorization"))
	if token == "" {
		token = strings.TrimSpace(r.URL.Query().Get(s.queryParam))
	}
	if token == "" {
		return Identity{}, ErrUnauthenticated
	}
	return s.VerifyAndConsume(token)
}

// Middleware wraps next with single-use ticket authentication.
func (s *TicketStore) Middleware(next http.Handler) http.Handler {
	return Middleware(s, next)
}

// IssueHandler returns an http.Handler serving POST /api/ticket.
//
// If issueAuth is non-nil, IssueHandler authenticates the request using
// issueAuth; if issueAuth is nil, it reads an already-authenticated Identity
// from r.Context() (for routes already wrapped in auth.Middleware) and fails
// closed with 401 Unauthorized when none is present.
//
// Successful responses return 200 OK with Cache-Control: no-store and JSON
// body {"ticket":"...","expiresAt":"2026-...Z"}.
func (s *TicketStore) IssueHandler(issueAuth Authenticator) http.Handler {
	type ticketResponse struct {
		Ticket    string `json:"ticket"`
		ExpiresAt string `json:"expiresAt"`
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")

		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}

		var (
			id  Identity
			err error
		)
		if issueAuth != nil {
			id, err = issueAuth.Authenticate(r)
			if err != nil {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
		} else {
			var ok bool
			id, ok = IdentityFromContext(r.Context())
			if !ok {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
		}

		token, expiresAt, err := s.Issue(id)
		if err != nil {
			http.Error(w, "Failed to issue ticket", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(ticketResponse{
			Ticket:    token,
			ExpiresAt: expiresAt.UTC().Format(time.RFC3339),
		})
	})
}

func (s *TicketStore) sign(encodedPayload string) []byte {
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(encodedPayload))
	return mac.Sum(nil)
}

func (s *TicketStore) sweepExpiredLocked(now time.Time, limit int) {
	for swept := 0; (limit <= 0 || swept < limit) && s.order.Len() > 0; swept++ {
		front := s.order.Front()
		entry := front.Value.(*pendingTicket)
		if !now.After(entry.expiresAt) {
			return
		}
		delete(s.pending, entry.id)
		s.order.Remove(front)
	}
}

func extractBearerToken(authHeader string) string {
	authHeader = strings.TrimSpace(authHeader)
	if len(authHeader) < len("Bearer ") {
		return ""
	}
	if !strings.EqualFold(authHeader[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(authHeader[7:])
}
