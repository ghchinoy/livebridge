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
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
)

// Handler limits and defaults.
const (
	// DefaultSessionTTL bounds both the minted upstream auth token and the
	// session token.
	DefaultSessionTTL = 30 * time.Minute

	maxCreateBodyBytes = 4 << 20
	maxSDPBytes        = 128 << 10
	maxToolBodyBytes   = 1 << 20

	// SessionHeader carries the session token when the Authorization header
	// is owned by livebridge/auth.Middleware.
	SessionHeader = "X-Livebridge-Session"

	sessionModeProxy  = "proxy"
	sessionModeAPIKey = "apikey"
	sessionModeDirect = "direct"
)

// ClientDuplexPolicy controls which DuplexOptions an untrusted client may set
// on top of WebRTCHandlerConfig.Duplex. The zero value denies everything.
type ClientDuplexPolicy struct {
	AllowBackchannel     bool
	AllowInterruption    bool
	AllowSilentSeedInput bool
	AllowVisualHUD       bool
	AllowGreetFirst      bool
	AllowStandbyTimeout  bool
}

// SessionStartEvent is a privacy-safe telemetry snapshot emitted by
// WebRTCHandlerConfig.OnSessionStart after a WebRTC session is created.
// It contains only structural metadata—never prompt text, transcripts, SDP
// payloads, or credentials.
type SessionStartEvent struct {
	InteractionID string `json:"interactionId"`
	Model         string `json:"model"`
	Mode          string `json:"mode"`
	ServerTools   int    `json:"serverTools"`
	ToolsRejected int    `json:"toolsRejected"`
	Warnings      int    `json:"warnings"`
	OfferBytes    int    `json:"offerBytes"`
}

// ToolCallEvent is a privacy-safe telemetry snapshot emitted by
// WebRTCHandlerConfig.OnToolCall after POST <base>/tools finishes executing a
// server-side tool. It contains only structural metadata and latency—never tool
// arguments, results, or credentials.
type ToolCallEvent struct {
	InteractionID string `json:"interactionId"`
	CallID        string `json:"callId,omitempty"`
	Tool          string `json:"tool"`
	ExecMs        int64  `json:"execMs"`
	IsError       bool   `json:"isError"`
	TimedOut      bool   `json:"timedOut"`
}

// SessionEndEvent is a privacy-safe telemetry snapshot emitted by
// WebRTCHandlerConfig.OnSessionEnd after DELETE <base> completes. It contains
// only structural metadata and stateless elapsed duration—never prompt text,
// transcripts, or credentials.
type SessionEndEvent struct {
	InteractionID string `json:"interactionId"`
	Mode          string `json:"mode"`
	DurationMs    int64  `json:"durationMs"`
	Revoked       bool   `json:"revoked"`
}

// WebRTCHandlerConfig configures NewWebRTCHandler.
type WebRTCHandlerConfig struct {
	// Client talks to the Live Interactions API. When nil, a Client using
	// GEMINI_API_KEY (or GOOGLE_API_KEY) is created.
	Client *Client

	// Defaults is the server-side SessionSpec; clients may override fields only
	// as permitted by ClientOverridePolicy. An empty Model defaults to
	// gemini-live-duplex-1.
	Defaults livebridge.SessionSpec
	// Duplex holds server-side DuplexOptions defaults.
	Duplex DuplexOptions
	// ClientDuplexPolicy gates client-supplied DuplexOptions (default-deny).
	ClientDuplexPolicy ClientDuplexPolicy
	// ClientOverridePolicy gates client-supplied SessionSpec fields
	// (default-deny, identical to NewDynamicHandler).
	ClientOverridePolicy livebridge.ClientOverridePolicy
	// AllowedModels defaults to DefaultAllowedModels().
	AllowedModels []string
	// OriginPolicy defaults to livebridge.NewOriginPolicyFromEnv().
	OriginPolicy *livebridge.OriginPolicy

	// TransformSpec optionally inspects or adjusts the merged SessionSpec
	// before BuildInteractionRequest. Returning an error yields HTTP 400.
	TransformSpec func(r *http.Request, merged livebridge.SessionSpec) (livebridge.SessionSpec, error)

	// Registry optionally supplies server-side tools: its declarations are sent
	// upstream and POST <base>/tools executes them.
	Registry    *livebridge.FuncRegistry
	ToolTimeout time.Duration
	// AllowPageTools accepts browser-advertised (WebMCP) page tools, filtered
	// by PageToolPolicy. They execute in the browser, not on the server.
	AllowPageTools bool
	PageToolPolicy livebridge.PageToolPolicy

	// AllowTrustedAPIKeySDPProxy makes the SDP proxy authenticate :webrtc with
	// the server API key instead of a minted auth_token. This enables
	// interaction.update over the data channel but lets the browser steer the
	// session; enable it only for trusted first-party apps.
	AllowTrustedAPIKeySDPProxy bool
	// ExposeAuthToken enables direct-token mode: a create request without
	// offerSdp returns the ephemeral auth token to the browser.
	ExposeAuthToken bool

	// SessionSecret keys session tokens. When empty a random per-process key is
	// used (tokens then do not survive restarts or span instances).
	SessionSecret []byte
	// SessionTTL defaults to DefaultSessionTTL.
	SessionTTL time.Duration

	// PublicBasePath overrides the base path advertised in toolEndpoint,
	// reconnectEndpoint and closeEndpoint. By default it is derived from the
	// original request URI.
	PublicBasePath string

	// OnSessionStart is an optional privacy-safe callback invoked after a
	// WebRTC session is created and its session token is sealed.
	OnSessionStart func(SessionStartEvent)
	// OnToolCall is an optional privacy-safe callback invoked after a
	// server-side tool call completes (including errors and timeouts).
	OnToolCall func(ToolCallEvent)
	// OnSessionEnd is an optional privacy-safe callback invoked after
	// DELETE <base> completes with the stateless elapsed DurationMs and
	// whether an upstream auth token was revoked.
	OnSessionEnd func(SessionEndEvent)

	Logger *slog.Logger
	// Now overrides time.Now (tests).
	Now func() time.Time
}

// CreateSessionRequest is the JSON body of POST <base>.
type CreateSessionRequest struct {
	// SessionSpec fields (voiceName, systemInstruction, tools, liveModel, ...)
	// are flattened into the same object and filtered by ClientOverridePolicy.
	livebridge.SessionSpec
	// OfferSDP selects zero-token SDP proxy mode when non-empty.
	OfferSDP                  string `json:"offerSdp,omitempty"`
	Backchannel               string `json:"backchannel,omitempty"`
	Interruption              string `json:"interruption,omitempty"`
	SilentSeedInput           string `json:"silentSeedInput,omitempty"`
	EnableVisualHUD           *bool  `json:"enableVisualHud,omitempty"`
	GreetFirst                *bool  `json:"greetFirst,omitempty"`
	StandbyIdleTimeoutSeconds int    `json:"standbyIdleTimeoutSeconds,omitempty"`
}

// CreateSessionResponse is the JSON response of POST <base>.
type CreateSessionResponse struct {
	InteractionID string `json:"interactionId"`
	Model         string `json:"model"`
	// AnswerSDP is set in SDP proxy mode.
	AnswerSDP string `json:"answerSdp,omitempty"`
	// AuthToken and WebRTCURL are set only in direct-token mode. POST the
	// offer to WebRTCURL + "?auth_token=" + AuthToken.
	AuthToken         string   `json:"authToken,omitempty"`
	WebRTCURL         string   `json:"webrtcUrl,omitempty"`
	SessionToken      string   `json:"sessionToken"`
	ExpiresAt         string   `json:"expiresAt"`
	ServerTools       []string `json:"serverTools,omitempty"`
	ToolsRejected     []string `json:"toolsRejected,omitempty"`
	RejectedOverrides []string `json:"rejectedOverrides,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
	ToolEndpoint      string   `json:"toolEndpoint,omitempty"`
	ReconnectEndpoint string   `json:"reconnectEndpoint,omitempty"`
	CloseEndpoint     string   `json:"closeEndpoint,omitempty"`
}

// ReconnectRequest is the JSON body of POST <base>/reconnect.
type ReconnectRequest struct {
	InteractionID string `json:"interactionId,omitempty"`
	OfferSDP      string `json:"offerSdp"`
}

// ReconnectResponse is the JSON response of POST <base>/reconnect.
type ReconnectResponse struct {
	InteractionID string `json:"interactionId"`
	AnswerSDP     string `json:"answerSdp"`
}

// ToolRequest is the JSON body of POST <base>/tools.
type ToolRequest struct {
	InteractionID string         `json:"interactionId,omitempty"`
	CallID        string         `json:"callId,omitempty"`
	Name          string         `json:"name"`
	Args          map[string]any `json:"args,omitempty"`
}

// ToolResponse is the JSON response of POST <base>/tools.
type ToolResponse struct {
	CallID  string         `json:"callId"`
	Name    string         `json:"name"`
	IsError bool           `json:"isError"`
	ExecMs  int64          `json:"execMs,omitempty"`
	Result  map[string]any `json:"result"`
}

type webrtcHandler struct {
	cfg     WebRTCHandlerConfig
	client  *Client
	origins *livebridge.OriginPolicy
	models  []string
	sealer  *sessionSealer
	ttl     time.Duration
	logger  *slog.Logger
	now     func() time.Time
}

// MountWebRTC registers handler on both basePath (exact create/delete endpoint)
// and basePath + "/" (sub-routes such as /tools and /reconnect) on mux in a
// single call, preventing delayed 404s when callers forget the trailing-slash
// registration. handler may be the raw result of NewWebRTCHandler or wrapped in
// middleware such as auth.ServerGuard.ProtectHTTP.
func MountWebRTC(mux *http.ServeMux, basePath string, handler http.Handler) {
	if mux == nil || handler == nil {
		return
	}
	clean := "/" + strings.Trim(strings.TrimSpace(basePath), "/")
	if clean == "/" {
		mux.Handle("/", handler)
		return
	}
	mux.Handle(clean, handler)
	mux.Handle(clean+"/", handler)
}

// NewWebRTCHandler returns an http.Handler brokering Live Interactions WebRTC
// sessions. See the package documentation for the route table.
func NewWebRTCHandler(cfg WebRTCHandlerConfig) http.Handler {
	h := &webrtcHandler{cfg: cfg}
	h.client = cfg.Client
	if h.client == nil {
		key := os.Getenv("GEMINI_API_KEY")
		if key == "" {
			key = os.Getenv("GOOGLE_API_KEY")
		}
		h.client = &Client{APIKey: key}
	}
	h.origins = cfg.OriginPolicy
	if h.origins == nil {
		h.origins = livebridge.NewOriginPolicyFromEnv()
	}
	h.models = cfg.AllowedModels
	if len(h.models) == 0 {
		h.models = DefaultAllowedModels()
	}
	h.ttl = cfg.SessionTTL
	if h.ttl <= 0 {
		h.ttl = DefaultSessionTTL
	}
	h.logger = cfg.Logger
	if h.logger == nil {
		h.logger = slog.Default()
	}
	h.now = cfg.Now
	if h.now == nil {
		h.now = time.Now
	}
	h.sealer = newSessionSealer(cfg.SessionSecret)
	return h
}

func (h *webrtcHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	hdr := w.Header()
	hdr.Set("Cache-Control", "no-store")
	hdr.Set("Pragma", "no-cache")
	hdr.Add("Vary", "Origin")
	if !h.origins.Allows(r) {
		writeError(w, http.StatusForbidden, "origin not allowed")
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		hdr.Set("Access-Control-Allow-Origin", origin)
		hdr.Set("Access-Control-Allow-Methods", "POST, DELETE, OPTIONS")
		hdr.Set("Access-Control-Allow-Headers", "Accept, Content-Type, Authorization, "+SessionHeader)
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	p := strings.TrimRight(r.URL.Path, "/")
	switch {
	case strings.HasSuffix(p, "/reconnect"):
		h.requireMethod(w, r, http.MethodPost, h.reconnect)
	case strings.HasSuffix(p, "/tools"):
		h.requireMethod(w, r, http.MethodPost, h.tools)
	default:
		switch r.Method {
		case http.MethodPost:
			h.create(w, r)
		case http.MethodDelete:
			h.closeSession(w, r)
		default:
			hdr.Set("Allow", "POST, DELETE, OPTIONS")
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	}
}

func (h *webrtcHandler) requireMethod(w http.ResponseWriter, r *http.Request, method string, fn http.HandlerFunc) {
	if r.Method != method {
		w.Header().Set("Allow", method+", OPTIONS")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	fn(w, r)
}

// create handles POST <base>.
func (h *webrtcHandler) create(w http.ResponseWriter, r *http.Request) {
	var body CreateSessionRequest
	if !decodeJSON(w, r, &body, maxCreateBodyBytes) {
		return
	}
	if len(body.OfferSDP) > maxSDPBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "offerSdp too large")
		return
	}
	mode := ""
	switch {
	case body.OfferSDP != "" && h.cfg.AllowTrustedAPIKeySDPProxy:
		mode = sessionModeAPIKey
	case body.OfferSDP != "":
		mode = sessionModeProxy
	case h.cfg.ExposeAuthToken:
		mode = sessionModeDirect
	default:
		writeError(w, http.StatusBadRequest, "offerSdp is required")
		return
	}

	defaults := h.cfg.Defaults
	if strings.TrimSpace(defaults.Model) == "" {
		defaults.Model = ModelDuplex
	}
	spec, rejected := livebridge.MergeSessionSpecWithPolicy(defaults, body.SessionSpec, h.models, nil, h.cfg.ClientOverridePolicy)
	opts, rejectedDuplex := h.mergeDuplex(body)
	rejected = append(rejected, rejectedDuplex...)
	if len(rejected) > 0 {
		h.logger.Warn("client attempted to override disallowed session fields",
			"fields", rejected, "reject", h.cfg.ClientOverridePolicy.RejectDisallowed)
		if h.cfg.ClientOverridePolicy.RejectDisallowed {
			writeError(w, http.StatusBadRequest, "disallowed session override")
			return
		}
	}
	if spec.Mode == "" {
		spec.Mode = livebridge.ModeAudio
	}

	if h.cfg.Registry != nil && len(spec.ServerDeclarations) == 0 {
		spec.ServerDeclarations = h.cfg.Registry.Declarations()
	}
	var toolsRejected []string
	if h.cfg.AllowPageTools && len(spec.PageTools) > 0 {
		spec.PageDeclarations, toolsRejected = livebridge.DeclarationsFromPageTools(spec.PageTools, h.cfg.PageToolPolicy)
	} else {
		spec.PageTools = nil
	}
	if h.cfg.TransformSpec != nil {
		var err error
		if spec, err = h.cfg.TransformSpec(r, spec); err != nil {
			msg := strings.TrimSpace(livebridge.TruncateRunes(err.Error(), 200))
			h.logger.Warn("transforming session config", "err_type", fmt.Sprintf("%T", err), "err", msg)
			if msg == "" {
				msg = "invalid session config"
			}
			writeError(w, http.StatusBadRequest, msg)
			return
		}
	}

	createReq, err := BuildInteractionRequest(spec, opts)
	if err != nil {
		h.logger.Warn("invalid session config", "err", err)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	serverTools := h.serverToolNames(spec)

	ctx := r.Context()
	inter, err := h.client.Create(ctx, createReq)
	if err != nil {
		h.upstreamError(w, "create interaction", err)
		return
	}

	now := h.now()
	exp := now.Add(h.ttl)
	claims := sessionClaims{
		V:             1,
		InteractionID: inter.ID,
		Mode:          mode,
		Tools:         len(serverTools) > 0,
		CreatedAt:     now.UnixMilli(),
		Expires:       exp.Unix(),
	}
	if id, ok := auth.IdentityFromContext(ctx); ok {
		claims.Subject = id.Subject
	}

	resp := CreateSessionResponse{
		InteractionID:     inter.ID,
		Model:             firstNonEmpty(inter.Model, createReq.Model),
		ServerTools:       serverTools,
		ToolsRejected:     toolsRejected,
		RejectedOverrides: rejected,
		Warnings:          createReq.Warnings,
	}

	if mode != sessionModeAPIKey {
		tok, err := h.client.MintAuthToken(ctx, inter.ID, h.ttl)
		if err != nil {
			h.upstreamError(w, "mint auth token", err)
			return
		}
		claims.AuthToken = tok.Token
		if !tok.ExpiresAt.IsZero() && tok.ExpiresAt.Before(exp) {
			exp = tok.ExpiresAt
			claims.Expires = exp.Unix()
		}
		if mode == sessionModeDirect {
			resp.AuthToken = tok.Token
			resp.WebRTCURL = h.client.baseURL() + "/interactions/" + url.PathEscape(inter.ID) + ":webrtc"
		}
	}

	if mode != sessionModeDirect {
		answer, err := h.exchange(ctx, claims, body.OfferSDP)
		if err != nil {
			h.revokeQuietly(claims)
			h.upstreamError(w, "exchange SDP", err)
			return
		}
		resp.AnswerSDP = answer
	}

	sessionToken, err := h.sealer.seal(claims)
	if err != nil {
		h.revokeQuietly(claims)
		writeError(w, http.StatusInternalServerError, "failed to issue session token")
		return
	}
	resp.SessionToken = sessionToken
	resp.ExpiresAt = exp.UTC().Format(time.RFC3339)

	base := h.basePath(r)
	resp.CloseEndpoint = base
	if mode != sessionModeDirect {
		resp.ReconnectEndpoint = base + "/reconnect"
	}
	if h.cfg.Registry != nil {
		resp.ToolEndpoint = base + "/tools"
	}

	h.logger.Info("created live interactions session",
		"model", resp.Model, "mode", mode,
		"server_tools", len(serverTools), "tools_rejected", len(toolsRejected),
		"warnings", len(createReq.Warnings), "offer_bytes", len(body.OfferSDP))
	if h.cfg.OnSessionStart != nil {
		h.cfg.OnSessionStart(SessionStartEvent{
			InteractionID: resp.InteractionID,
			Model:         resp.Model,
			Mode:          mode,
			ServerTools:   len(serverTools),
			ToolsRejected: len(toolsRejected),
			Warnings:      len(createReq.Warnings),
			OfferBytes:    len(body.OfferSDP),
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *webrtcHandler) mergeDuplex(body CreateSessionRequest) (DuplexOptions, []string) {
	opts := h.cfg.Duplex
	p := h.cfg.ClientDuplexPolicy
	var rejected []string
	if body.Backchannel != "" {
		if p.AllowBackchannel {
			opts.BackchannelLevel = body.Backchannel
		} else if !strings.EqualFold(body.Backchannel, opts.BackchannelLevel) {
			rejected = append(rejected, "backchannel")
		}
	}
	if body.Interruption != "" {
		if p.AllowInterruption {
			opts.InterruptionLevel = body.Interruption
		} else if !strings.EqualFold(body.Interruption, opts.InterruptionLevel) {
			rejected = append(rejected, "interruption")
		}
	}
	if body.SilentSeedInput != "" {
		if p.AllowSilentSeedInput {
			opts.SilentSeedInput = livebridge.TruncateRunes(body.SilentSeedInput, livebridge.MaxGroundingContextChars)
		} else if body.SilentSeedInput != opts.SilentSeedInput {
			rejected = append(rejected, "silentSeedInput")
		}
	}
	if body.EnableVisualHUD != nil {
		if p.AllowVisualHUD {
			opts.EnableVisualHUD = *body.EnableVisualHUD
		} else if *body.EnableVisualHUD != opts.EnableVisualHUD {
			rejected = append(rejected, "enableVisualHud")
		}
	}
	if body.GreetFirst != nil {
		if p.AllowGreetFirst {
			opts.GreetFirst = *body.GreetFirst
		} else if *body.GreetFirst != opts.GreetFirst {
			rejected = append(rejected, "greetFirst")
		}
	}
	if body.StandbyIdleTimeoutSeconds > 0 {
		if p.AllowStandbyTimeout {
			opts.StandbyIdleTimeoutSeconds = body.StandbyIdleTimeoutSeconds
		} else if body.StandbyIdleTimeoutSeconds != opts.StandbyIdleTimeoutSeconds {
			rejected = append(rejected, "standbyIdleTimeoutSeconds")
		}
	}
	return opts, rejected
}

func (h *webrtcHandler) serverToolNames(spec livebridge.SessionSpec) []string {
	if h.cfg.Registry == nil || (spec.EnableToolCalling != nil && !*spec.EnableToolCalling) {
		return nil
	}
	var names []string
	for _, d := range spec.ServerDeclarations {
		if d != nil && h.cfg.Registry.Has(d.Name) {
			names = append(names, d.Name)
		}
	}
	return names
}

// exchange performs the :webrtc SDP exchange for the session's mode.
func (h *webrtcHandler) exchange(ctx context.Context, c sessionClaims, offer string) (string, error) {
	if c.Mode == sessionModeAPIKey {
		return h.client.ExchangeWebRTCSDPWithAPIKey(ctx, c.InteractionID, offer)
	}
	return h.client.ExchangeWebRTCSDP(ctx, c.InteractionID, c.AuthToken, offer)
}

func (h *webrtcHandler) revokeQuietly(c sessionClaims) {
	if c.AuthToken == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.client.RevokeAuthToken(ctx, c.InteractionID, c.AuthToken); err != nil {
		h.logger.Warn("revoking auth token after failed session setup", "status", apiStatus(err))
	}
}

// reconnect handles POST <base>/reconnect.
func (h *webrtcHandler) reconnect(w http.ResponseWriter, r *http.Request) {
	var body ReconnectRequest
	if !decodeJSON(w, r, &body, maxSDPBytes+4096) {
		return
	}
	claims, ok := h.authorize(w, r, body.InteractionID)
	if !ok {
		return
	}
	if claims.Mode == sessionModeDirect {
		writeError(w, http.StatusConflict, "reconnect is not available in direct-token mode")
		return
	}
	if body.OfferSDP == "" || len(body.OfferSDP) > maxSDPBytes {
		writeError(w, http.StatusBadRequest, "offerSdp is required")
		return
	}
	answer, err := h.exchange(r.Context(), claims, body.OfferSDP)
	if err != nil {
		h.upstreamError(w, "reconnect SDP", err)
		return
	}
	h.logger.Info("reconnected live interactions session", "offer_bytes", len(body.OfferSDP))
	writeJSON(w, http.StatusOK, ReconnectResponse{InteractionID: claims.InteractionID, AnswerSDP: answer})
}

// tools handles POST <base>/tools.
func (h *webrtcHandler) tools(w http.ResponseWriter, r *http.Request) {
	if h.cfg.Registry == nil {
		writeError(w, http.StatusNotFound, "server tools are not enabled")
		return
	}
	var body ToolRequest
	if !decodeJSON(w, r, &body, maxToolBodyBytes) {
		return
	}
	claims, ok := h.authorize(w, r, body.InteractionID)
	if !ok {
		return
	}
	if !claims.Tools {
		writeError(w, http.StatusForbidden, "server tools are disabled for this session")
		return
	}
	name := strings.TrimSpace(body.Name)
	if !h.cfg.Registry.Has(name) {
		writeError(w, http.StatusNotFound, "unknown tool")
		return
	}
	callID := livebridge.TruncateRunes(body.CallID, 128)
	timeout := h.cfg.ToolTimeout
	if timeout <= 0 {
		timeout = livebridge.DefaultToolTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	ctx = livebridge.WithToolCallContext(ctx, livebridge.ToolCallContext{
		SessionID:     claims.InteractionID,
		InteractionID: claims.InteractionID,
		CallID:        callID,
		ToolName:      name,
		Transport:     livebridge.ToolTransportWebRTC,
	})

	start := h.now()
	type outcome struct{ res map[string]any }
	done := make(chan outcome, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				done <- outcome{map[string]any{"error": "tool panicked"}}
			}
		}()
		done <- outcome{h.cfg.Registry.Execute(ctx, name, body.Args)}
	}()

	var res map[string]any
	var timedOut bool
	select {
	case o := <-done:
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			timedOut = true
			res = map[string]any{"error": "tool timed out"}
		} else {
			res = o.res
		}
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			timedOut = true
			res = map[string]any{"error": "tool timed out"}
		} else {
			res = map[string]any{"error": "tool cancelled"}
		}
	}
	execMs := max(int64(0), h.now().Sub(start).Milliseconds())
	_, isErr := res["error"]
	h.logger.Info("relayed server tool call",
		"tool", livebridge.TruncateRunes(name, livebridge.MaxLoggedValueRunes),
		"execMs", execMs,
		"is_error", isErr,
		"timed_out", timedOut,
	)
	if h.cfg.OnToolCall != nil {
		h.cfg.OnToolCall(ToolCallEvent{
			InteractionID: claims.InteractionID,
			CallID:        callID,
			Tool:          name,
			ExecMs:        execMs,
			IsError:       isErr,
			TimedOut:      timedOut,
		})
	}
	writeJSON(w, http.StatusOK, ToolResponse{CallID: callID, Name: name, IsError: isErr, ExecMs: execMs, Result: res})
}

// closeSession handles DELETE <base>.
func (h *webrtcHandler) closeSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		InteractionID string `json:"interactionId,omitempty"`
	}
	if r.ContentLength != 0 {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
	}
	claims, ok := h.authorize(w, r, body.InteractionID)
	if !ok {
		return
	}
	revoked := false
	if claims.AuthToken != "" {
		err := h.client.RevokeAuthToken(r.Context(), claims.InteractionID, claims.AuthToken)
		var apiErr *APIError
		if err != nil && (!errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound) {
			h.upstreamError(w, "revoke auth token", err)
			return
		}
		revoked = true
	}
	var durationMs int64
	if claims.CreatedAt > 0 {
		durationMs = max(int64(0), h.now().UnixMilli()-claims.CreatedAt)
	}
	h.logger.Info("closed live interactions session",
		"mode", claims.Mode,
		"durationMs", durationMs,
		"revoked", revoked,
	)
	if h.cfg.OnSessionEnd != nil {
		h.cfg.OnSessionEnd(SessionEndEvent{
			InteractionID: claims.InteractionID,
			Mode:          claims.Mode,
			DurationMs:    durationMs,
			Revoked:       revoked,
		})
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": revoked})
}

// authorize verifies the session token and the optional claimed interaction ID.
func (h *webrtcHandler) authorize(w http.ResponseWriter, r *http.Request, claimedID string) (sessionClaims, bool) {
	token := strings.TrimSpace(r.Header.Get(SessionHeader))
	if token == "" {
		token = bearerToken(r.Header.Get("Authorization"))
	}
	if token == "" {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "missing session token")
		return sessionClaims{}, false
	}
	claims, err := h.sealer.open(token, h.now())
	if err != nil {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "invalid or expired session token")
		return sessionClaims{}, false
	}
	if claimedID != "" && subtle.ConstantTimeCompare([]byte(claimedID), []byte(claims.InteractionID)) != 1 {
		writeError(w, http.StatusForbidden, "session token does not match interaction")
		return sessionClaims{}, false
	}
	if id, ok := auth.IdentityFromContext(r.Context()); ok && claims.Subject != "" && id.Subject != claims.Subject {
		writeError(w, http.StatusForbidden, "session token belongs to a different user")
		return sessionClaims{}, false
	}
	return claims, true
}

func (h *webrtcHandler) basePath(r *http.Request) string {
	if b := strings.TrimRight(h.cfg.PublicBasePath, "/"); b != "" {
		return b
	}
	p := r.URL.Path
	if r.RequestURI != "" {
		if u, err := url.ParseRequestURI(r.RequestURI); err == nil {
			p = u.Path
		}
	}
	return strings.TrimRight(p, "/")
}

func (h *webrtcHandler) upstreamError(w http.ResponseWriter, op string, err error) {
	errType := fmt.Sprintf("%T", err)
	if inner := errors.Unwrap(err); inner != nil {
		errType = fmt.Sprintf("%T", inner)
	}
	attrs := []any{"op", op, "status", apiStatus(err), "err_type", errType}
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Message != "" {
		attrs = append(attrs, "detail", livebridge.TruncateRunes(apiErr.Message, 200))
	}
	h.logger.Warn("live interactions upstream error", attrs...)
	switch {
	case errors.Is(err, ErrMissingAPIKey):
		writeError(w, http.StatusInternalServerError, "server is missing a Gemini API key")
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "upstream timed out")
	default:
		msg := "upstream error"
		if s := apiStatus(err); s != 0 {
			msg = fmt.Sprintf("upstream error (HTTP %d)", s)
		}
		writeError(w, http.StatusBadGateway, msg)
	}
}

func apiStatus(err error) int {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode
	}
	return 0
}

// --- session tokens ---------------------------------------------------------

type sessionClaims struct {
	V             int    `json:"v"`
	InteractionID string `json:"iid"`
	AuthToken     string `json:"ath,omitempty"`
	Mode          string `json:"m"`
	Tools         bool   `json:"tl,omitempty"`
	Subject       string `json:"sub,omitempty"`
	CreatedAt     int64  `json:"cat,omitempty"`
	Expires       int64  `json:"exp"`
}

var errInvalidSession = errors.New("interactions: invalid session token")

// sessionSealer issues opaque, tamper-proof session tokens. The upstream auth
// token is embedded for stateless revocation and reconnect, so tokens are
// encrypted (AES-256-GCM) rather than merely signed: the browser must never be
// able to read the Google credential. The key is derived from the secret with
// HMAC-SHA256.
type sessionSealer struct{ aead cipher.AEAD }

const sessionAAD = "livebridge/interactions/session/v1"

func newSessionSealer(secret []byte) *sessionSealer {
	if len(secret) == 0 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			panic("interactions: reading random bytes: " + err.Error())
		}
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(sessionAAD))
	block, err := aes.NewCipher(mac.Sum(nil))
	if err != nil {
		panic("interactions: building session cipher: " + err.Error())
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic("interactions: building session AEAD: " + err.Error())
	}
	return &sessionSealer{aead: aead}
}

func (s *sessionSealer) seal(c sessionClaims) (string, error) {
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := s.aead.Seal(nonce, nonce, payload, []byte(sessionAAD))
	return base64.RawURLEncoding.EncodeToString(out), nil
}

func (s *sessionSealer) open(token string, now time.Time) (sessionClaims, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) <= s.aead.NonceSize() {
		return sessionClaims{}, errInvalidSession
	}
	nonce, ct := raw[:s.aead.NonceSize()], raw[s.aead.NonceSize():]
	payload, err := s.aead.Open(nil, nonce, ct, []byte(sessionAAD))
	if err != nil {
		return sessionClaims{}, errInvalidSession
	}
	var c sessionClaims
	if err := json.Unmarshal(payload, &c); err != nil || c.V != 1 || c.InteractionID == "" {
		return sessionClaims{}, errInvalidSession
	}
	if now.Unix() > c.Expires {
		return sessionClaims{}, errInvalidSession
	}
	return c, nil
}

// --- helpers ----------------------------------------------------------------

func bearerToken(header string) string {
	header = strings.TrimSpace(header)
	if len(header) < 7 || !strings.EqualFold(header[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(header[7:])
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		} else {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
		}
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
