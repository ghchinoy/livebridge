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

package interactions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/ghchinoy/livebridge"
)

// DefaultBaseURL is the public Gemini Developer API v1beta endpoint.
const DefaultBaseURL = "https://generativelanguage.googleapis.com/v1beta"

const (
	apiKeyHeader     = "x-goog-api-key"
	maxResponseBytes = 4 << 20
	defaultTimeout   = 30 * time.Second
)

var (
	// ErrMissingAPIKey is returned when a call needs Client.APIKey but it is empty.
	ErrMissingAPIKey = errors.New("interactions: client has no API key")

	interactionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,255}$`)
	tokenPattern         = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.~+=-]*$`)
)

func validToken(tok string) bool {
	return len(tok) > 0 && len(tok) <= 2048 && !strings.Contains(tok, "..") && tokenPattern.MatchString(tok)
}

var defaultHTTPClient = &http.Client{Timeout: defaultTimeout}

// Client is a thin stdlib client for the Live Interactions v1beta REST API.
// The zero value is usable once APIKey is set.
type Client struct {
	// BaseURL overrides DefaultBaseURL (it must include the version segment,
	// e.g. "https://generativelanguage.googleapis.com/v1beta").
	BaseURL string
	// APIKey is sent as x-goog-api-key. It never leaves the server.
	APIKey string
	// HTTPClient overrides the default client (30s timeout).
	HTTPClient *http.Client
	// Logger receives debug-level request summaries (method, path, status).
	// Defaults to slog.Default().
	Logger *slog.Logger
}

// NewClientFromEnv constructs a Client using GEMINI_API_KEY (falling back to
// GOOGLE_API_KEY). Returns ErrMissingAPIKey when neither variable is set.
func NewClientFromEnv() (*Client, error) {
	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
	}
	if apiKey == "" {
		return nil, ErrMissingAPIKey
	}
	return &Client{APIKey: apiKey}, nil
}

// Interaction is the subset of the create response used by livebridge.
type Interaction struct {
	ID     string `json:"id"`
	Model  string `json:"model,omitempty"`
	Status string `json:"status,omitempty"`
}

// AuthToken is a short-lived upstream credential scoped to one interaction.
type AuthToken struct {
	// Token is the opaque token value (hex string) used in the :webrtc
	// auth_token query parameter and the auth_tokens/{hex} revoke path.
	Token string `json:"token"`
	// ExpiresAt is zero when the API did not report an expiry.
	ExpiresAt time.Time `json:"expiresAt,omitempty"`
}

// APIError is returned for non-2xx upstream responses.
type APIError struct {
	StatusCode int
	// Message is the (truncated) upstream error message. It may quote request
	// fields, so callers should avoid logging it verbatim.
	Message string
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("interactions: upstream returned HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("interactions: upstream returned HTTP %d: %s", e.StatusCode, e.Message)
}

func (c *Client) baseURL() string {
	if b := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/"); b != "" {
		return b
	}
	return DefaultBaseURL
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return defaultHTTPClient
}

func (c *Client) logger() *slog.Logger {
	if c.Logger != nil {
		return c.Logger
	}
	return slog.Default()
}

// Create starts a new interaction (POST /interactions).
func (c *Client) Create(ctx context.Context, req *CreateRequest) (*Interaction, error) {
	if req == nil {
		return nil, errors.New("interactions: nil CreateRequest")
	}
	var raw struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Model  string `json:"model"`
		Status string `json:"status"`
	}
	if err := c.do(ctx, http.MethodPost, "/interactions", nil, true, req, &raw); err != nil {
		return nil, err
	}
	id := raw.ID
	if id == "" {
		id = strings.TrimPrefix(raw.Name, "interactions/")
	}
	if !interactionIDPattern.MatchString(id) {
		return nil, errors.New("interactions: create response had no usable interaction id")
	}
	return &Interaction{ID: id, Model: raw.Model, Status: raw.Status}, nil
}

// MintAuthToken creates an ephemeral auth token for interactionID
// (POST /interactions/{id}/auth_tokens). The ttl argument is retained for API
// compatibility; the v1beta endpoint rejects a "ttl" request field and assigns
// its own token expiry.
func (c *Client) MintAuthToken(ctx context.Context, interactionID string, ttl time.Duration) (*AuthToken, error) {
	if !interactionIDPattern.MatchString(interactionID) {
		return nil, errors.New("interactions: invalid interaction id")
	}
	_ = ttl
	var raw map[string]any
	path := "/interactions/" + url.PathEscape(interactionID) + "/auth_tokens"
	if err := c.do(ctx, http.MethodPost, path, nil, true, map[string]any{}, &raw); err != nil {
		return nil, err
	}
	tok := extractAuthToken(raw)
	if !validToken(tok) {
		return nil, fmt.Errorf("interactions: auth token response had no usable token (keys=%v)", sortedKeys(raw))
	}
	out := &AuthToken{Token: tok}
	if exp := firstString(raw, "expire_time", "expireTime", "expires_at", "expiresAt"); exp != "" {
		if t, err := time.Parse(time.RFC3339, exp); err == nil {
			out.ExpiresAt = t
		}
	}
	return out, nil
}

// RevokeAuthToken revokes tokenHex (DELETE /interactions/{id}/auth_tokens/{hex}).
func (c *Client) RevokeAuthToken(ctx context.Context, interactionID, tokenHex string) error {
	if !interactionIDPattern.MatchString(interactionID) {
		return errors.New("interactions: invalid interaction id")
	}
	if !validToken(tokenHex) {
		return errors.New("interactions: invalid auth token")
	}
	path := "/interactions/" + url.PathEscape(interactionID) + "/auth_tokens/" + url.PathEscape(tokenHex)
	return c.do(ctx, http.MethodDelete, path, nil, true, nil, nil)
}

// ExchangeWebRTCSDP posts offerSDP to POST /interactions/{id}:webrtc
// authenticated by an ephemeral authToken (query parameter; no API key is
// sent) and returns the answer SDP. The body is always application/json.
func (c *Client) ExchangeWebRTCSDP(ctx context.Context, interactionID, authToken, offerSDP string) (string, error) {
	if !validToken(authToken) {
		return "", errors.New("interactions: invalid auth token")
	}
	return c.exchangeSDP(ctx, interactionID, url.Values{"auth_token": {authToken}}, false, offerSDP)
}

// ExchangeWebRTCSDPWithAPIKey is like ExchangeWebRTCSDP but authenticates the
// :webrtc POST with the server's API key. Use it only for trusted first-party
// apps; it enables interaction.update steering over the data channel.
func (c *Client) ExchangeWebRTCSDPWithAPIKey(ctx context.Context, interactionID, offerSDP string) (string, error) {
	return c.exchangeSDP(ctx, interactionID, nil, true, offerSDP)
}

func (c *Client) exchangeSDP(ctx context.Context, interactionID string, query url.Values, useAPIKey bool, offerSDP string) (string, error) {
	if !interactionIDPattern.MatchString(interactionID) {
		return "", errors.New("interactions: invalid interaction id")
	}
	if strings.TrimSpace(offerSDP) == "" {
		return "", errors.New("interactions: empty offer SDP")
	}
	var out struct {
		AnswerSDP string `json:"answer_sdp"`
	}
	path := "/interactions/" + url.PathEscape(interactionID) + ":webrtc"
	if err := c.do(ctx, http.MethodPost, path, query, useAPIKey, map[string]string{"offer_sdp": offerSDP}, &out); err != nil {
		return "", err
	}
	if out.AnswerSDP == "" {
		return "", errors.New("interactions: :webrtc response had no answer_sdp")
	}
	return out.AnswerSDP, nil
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, useAPIKey bool, body, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("interactions: encoding request: %w", err)
		}
		rdr = bytes.NewReader(b)
	}
	target := c.baseURL() + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rdr)
	if err != nil {
		return redactURLError(method, path, err)
	}
	if useAPIKey {
		if c.APIKey == "" {
			return ErrMissingAPIKey
		}
		req.Header.Set(apiKeyHeader, c.APIKey)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")

	start := time.Now()
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return redactURLError(method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return redactURLError(method, path, err)
	}
	c.logger().Debug("interactions upstream call",
		"method", method, "path", path, "status", resp.StatusCode,
		"response_bytes", len(data), "elapsed", time.Since(start))

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &APIError{StatusCode: resp.StatusCode, Message: upstreamMessage(data)}
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("interactions: decoding %s %s response: %w", method, path, err)
	}
	return nil
}

// redactURLError strips the request URL (which may carry an auth_token query
// parameter) from transport errors.
func redactURLError(method, path string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("interactions: %s %s: %w", method, path, err)
}

func upstreamMessage(data []byte) string {
	var env struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &env) == nil && env.Error.Message != "" {
		return livebridge.TruncateRunes(env.Error.Message, 200)
	}
	return ""
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func extractAuthToken(raw map[string]any) string {
	tok := firstString(raw, "auth_token", "authToken", "token", "secret", "hex", "name", "id", "value")
	if _, after, ok := strings.Cut(tok, "auth_tokens/"); ok {
		tok = after
	}
	return tok
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
