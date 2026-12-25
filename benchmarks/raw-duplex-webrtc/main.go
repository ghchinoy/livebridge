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

// Command raw-duplex-webrtc is an idiomatic raw Gemini Live Interactions WebRTC
// baseline matching examples/05-duplex-webrtc without importing livebridge.
// It implements the direct v1beta REST broker, zero-token SDP proxy, AES-256-GCM
// session tokens, Origin/loopback/bearer guards, BC/INT steering, server tool
// execution, warm reconnect, and ephemeral token revocation using only stdlib.
package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed index.html
var indexHTML []byte

const (
	defaultBaseURL      = "https://generativelanguage.googleapis.com/v1beta"
	defaultDuplexModel  = "gemini-live-duplex-1"
	defaultLiveModel    = "gemini-live-1"
	defaultVoice        = "Puck"
	defaultSystemPrompt = "You are a concise, natural full-duplex voice collaborator. Use get_server_time for live server clock questions and add_note to save scratchpad notes."
	sessionHeader       = "X-Duplex-Session"
	sessionTTL          = 35 * time.Minute
	maxCreateBodyBytes  = 512 << 10
	maxSDPBytes         = 256 << 10
	maxToolBodyBytes    = 256 << 10
	maxResponseBytes    = 4 << 20
)

var (
	startTime        = time.Now().UTC()
	safeIDPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,255}$`)
	safeTokenPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.~+=-]*$`)
	allowedModels    = map[string]bool{
		defaultDuplexModel: true,
		defaultLiveModel:   true,
	}
	allowedVoices = map[string]bool{
		"Puck": true, "Kore": true, "Charon": true, "Aoede": true, "Fenrir": true,
	}
)

type brokerConfig struct {
	BaseURL                string
	APIKey                 string
	DefaultModel           string
	DefaultVoice           string
	AuthToken              string
	AllowedOrigins         []string
	AllowSystemInstruction bool
	SessionSecret          []byte
	HTTPClient             *http.Client
}

type sessionClaims struct {
	InteractionID string `json:"iid"`
	AuthToken     string `json:"tok"`
	Model         string `json:"mdl"`
	ExpiresAt     int64  `json:"exp"`
}

type pageTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

type createRequest struct {
	OfferSDP           string     `json:"offerSdp"`
	Model              string     `json:"liveModel"`
	VoiceName          string     `json:"voiceName"`
	SystemInstruction  string     `json:"systemInstruction"`
	EnableGoogleSearch *bool      `json:"enableGoogleSearch"`
	ThinkingLevel      string     `json:"thinkingLevel"`
	Backchannel        string     `json:"backchannel"`
	Interruption       string     `json:"interruption"`
	SilentSeedInput    string     `json:"silentSeedInput"`
	EnableVisualHUD    *bool      `json:"enableVisualHud"`
	GreetFirst         *bool      `json:"greetFirst"`
	Tools              []pageTool `json:"tools"`
}

type createResponse struct {
	InteractionID string   `json:"interactionId"`
	Model         string   `json:"model"`
	AnswerSDP     string   `json:"answerSdp"`
	SessionToken  string   `json:"sessionToken"`
	ExpiresAt     string   `json:"expiresAt"`
	ServerTools   []string `json:"serverTools"`
}

type reconnectRequest struct {
	InteractionID string `json:"interactionId"`
	OfferSDP      string `json:"offerSdp"`
}

type toolRequest struct {
	InteractionID string         `json:"interactionId"`
	CallID        string         `json:"callId"`
	Name          string         `json:"name"`
	Args          map[string]any `json:"args"`
}

type duplexBroker struct {
	cfg        brokerConfig
	httpClient *http.Client
	secret     []byte
}

func main() {
	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
	}
	if apiKey == "" {
		log.Fatal("GEMINI_API_KEY (or GOOGLE_API_KEY) is required for Live Interactions WebRTC (v1beta)")
	}

	addr := resolveListenAddr(os.Getenv("HOST"), os.Getenv("PORT"))
	authToken := strings.TrimSpace(os.Getenv("AUTH_TOKEN"))
	if err := validateBindSecurity(addr, authToken); err != nil {
		log.Fatal(err)
	}

	model := envOr("GEMINI_LIVE_MODEL", defaultDuplexModel)
	voice := envOr("GEMINI_VOICE", defaultVoice)
	allowInst := parseBoolEnv("ALLOW_SYSTEM_INSTRUCTION")

	slog.Info("raw Duplex WebRTC listening",
		"url", "http://"+addr,
		"model", model,
		"voice", voice,
		"auth_enabled", authToken != "",
	)

	srv := &http.Server{
		Addr:              addr,
		Handler:           newMux(brokerConfig{APIKey: apiKey, DefaultModel: model, DefaultVoice: voice, AuthToken: authToken, AllowSystemInstruction: allowInst}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}

func newMux(cfg brokerConfig) http.Handler {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = defaultBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.DefaultModel == "" {
		cfg.DefaultModel = defaultDuplexModel
	}
	if cfg.DefaultVoice == "" {
		cfg.DefaultVoice = defaultVoice
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	secret := cfg.SessionSecret
	if len(secret) < 32 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			panic("raw-duplex-webrtc: generate session secret: " + err.Error())
		}
	}

	b := &duplexBroker{cfg: cfg, httpClient: client, secret: secret}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})
	mux.Handle("/api/live/duplex", b)
	mux.Handle("/api/live/duplex/", b)
	return b.hostGuardMiddleware(mux)
}

func (b *duplexBroker) hostGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAllowedHost(r.Host, os.Getenv("ALLOWED_HOSTS")) {
			http.Error(w, "Host not allowed", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (b *duplexBroker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	hdr := w.Header()
	hdr.Set("Cache-Control", "no-store")
	hdr.Set("Pragma", "no-cache")
	hdr.Add("Vary", "Origin")

	canonicalOrigin, ok := b.originAllowed(r)
	if !ok {
		writeJSONError(w, http.StatusForbidden, "origin not allowed")
		return
	}
	if canonicalOrigin != "" {
		hdr.Set("Access-Control-Allow-Origin", canonicalOrigin)
		hdr.Set("Access-Control-Allow-Methods", "POST, DELETE, OPTIONS")
		hdr.Set("Access-Control-Allow-Headers", "Accept, Content-Type, Authorization, "+sessionHeader)
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !b.checkBearerAuth(r) {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	p := strings.TrimRight(r.URL.Path, "/")
	switch {
	case strings.HasSuffix(p, "/reconnect"):
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		b.handleReconnect(w, r)
	case strings.HasSuffix(p, "/tools"):
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		b.handleTools(w, r)
	case r.Method == http.MethodPost:
		b.handleCreate(w, r)
	case r.Method == http.MethodDelete:
		b.handleDelete(w, r)
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (b *duplexBroker) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if !decodeJSONBody(w, r, &req, maxCreateBodyBytes) {
		return
	}
	if strings.TrimSpace(req.OfferSDP) == "" {
		writeJSONError(w, http.StatusBadRequest, "offerSdp is required")
		return
	}
	if len(req.OfferSDP) > maxSDPBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "offerSdp too large")
		return
	}

	model := b.cfg.DefaultModel
	if allowedModels[req.Model] {
		model = req.Model
	}
	voice := b.cfg.DefaultVoice
	if allowedVoices[req.VoiceName] {
		voice = req.VoiceName
	}
	instruction := defaultSystemPrompt
	if b.cfg.AllowSystemInstruction && strings.TrimSpace(req.SystemInstruction) != "" {
		instruction = strings.TrimSpace(req.SystemInstruction)
	}
	instruction = appendSteeringBlock(instruction, req.Backchannel, req.Interruption, req.EnableVisualHUD == nil || *req.EnableVisualHUD)

	payload := buildUpstreamInteractionPayload(model, voice, instruction, req)
	interactionID, err := b.createUpstreamInteraction(r.Context(), payload)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream interaction creation failed")
		return
	}
	authTok, expiresAt, err := b.mintAuthToken(r.Context(), interactionID)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream auth token failed")
		return
	}
	answerSDP, err := b.exchangeSDP(r.Context(), interactionID, authTok, req.OfferSDP)
	if err != nil {
		_ = b.revokeAuthToken(r.Context(), interactionID, authTok)
		writeJSONError(w, http.StatusBadGateway, "upstream WebRTC SDP exchange failed")
		return
	}

	if expiresAt.IsZero() {
		expiresAt = time.Now().UTC().Add(sessionTTL)
	}
	sealed := b.sealClaims(sessionClaims{
		InteractionID: interactionID,
		AuthToken:     authTok,
		Model:         model,
		ExpiresAt:     expiresAt.Unix(),
	})

	writeJSON(w, http.StatusOK, createResponse{
		InteractionID: interactionID,
		Model:         model,
		AnswerSDP:     answerSDP,
		SessionToken:  sealed,
		ExpiresAt:     expiresAt.UTC().Format(time.RFC3339),
		ServerTools:   []string{"get_server_time"},
	})
}

func (b *duplexBroker) handleReconnect(w http.ResponseWriter, r *http.Request) {
	claims, ok := b.authenticateSession(w, r)
	if !ok {
		return
	}
	var req reconnectRequest
	if !decodeJSONBody(w, r, &req, maxCreateBodyBytes) {
		return
	}
	if req.InteractionID != "" && req.InteractionID != claims.InteractionID {
		writeJSONError(w, http.StatusForbidden, "interactionId mismatch")
		return
	}
	if strings.TrimSpace(req.OfferSDP) == "" || len(req.OfferSDP) > maxSDPBytes {
		writeJSONError(w, http.StatusBadRequest, "invalid offerSdp")
		return
	}
	answerSDP, err := b.exchangeSDP(r.Context(), claims.InteractionID, claims.AuthToken, req.OfferSDP)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream reconnect failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"interactionId": claims.InteractionID,
		"answerSdp":     answerSDP,
	})
}

func (b *duplexBroker) handleTools(w http.ResponseWriter, r *http.Request) {
	claims, ok := b.authenticateSession(w, r)
	if !ok {
		return
	}
	var req toolRequest
	if !decodeJSONBody(w, r, &req, maxToolBodyBytes) {
		return
	}
	if req.InteractionID != "" && req.InteractionID != claims.InteractionID {
		writeJSONError(w, http.StatusForbidden, "interactionId mismatch")
		return
	}
	if req.Name != "get_server_time" {
		writeJSON(w, http.StatusOK, map[string]any{
			"callId":  req.CallID,
			"name":    req.Name,
			"isError": true,
			"result":  map[string]any{"error": "unknown server tool"},
		})
		return
	}
	now := time.Now().UTC()
	writeJSON(w, http.StatusOK, map[string]any{
		"callId":  req.CallID,
		"name":    req.Name,
		"isError": false,
		"result": map[string]any{
			"rfc3339":       now.Format(time.RFC3339),
			"uptimeSeconds": int64(now.Sub(startTime).Seconds()),
		},
	})
}

func (b *duplexBroker) handleDelete(w http.ResponseWriter, r *http.Request) {
	claims, ok := b.authenticateSession(w, r)
	if !ok {
		return
	}
	if err := b.revokeAuthToken(r.Context(), claims.InteractionID, claims.AuthToken); err != nil {
		slog.Warn("revoking upstream auth token", "err", err)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func buildUpstreamInteractionPayload(model, voice, instruction string, req createRequest) map[string]any {
	tools := []map[string]any{
		{
			"type":        "function",
			"name":        "get_server_time",
			"description": "Returns the current Go server UTC timestamp and process uptime.",
			"parameters":  map[string]any{"type": "object", "properties": map[string]any{}},
		},
	}
	if req.EnableGoogleSearch == nil || *req.EnableGoogleSearch {
		tools = append(tools, map[string]any{"type": "google_search"})
	}
	for _, pt := range req.Tools {
		if pt.Name != "add_note" {
			continue
		}
		var schema any = map[string]any{"type": "object", "properties": map[string]any{}}
		if len(pt.InputSchema) > 0 {
			_ = json.Unmarshal(pt.InputSchema, &schema)
		}
		tools = append(tools, map[string]any{
			"type":        "function",
			"name":        pt.Name,
			"description": pt.Description,
			"parameters":  schema,
		})
	}

	genCfg := map[string]any{
		"speech_config": []map[string]any{
			{"voice": voice, "language": "en-US"},
		},
	}
	if lvl := strings.ToLower(strings.TrimSpace(req.ThinkingLevel)); lvl == "low" || lvl == "medium" || lvl == "high" {
		genCfg["thinking_level"] = lvl
	}

	body := map[string]any{
		"model":               model,
		"store":               false,
		"system_instruction":  instruction,
		"response_modalities": []string{"audio"},
		"generation_config":   genCfg,
		"tools":               tools,
	}
	if seed := strings.TrimSpace(req.SilentSeedInput); seed != "" {
		body["input"] = seed
		body["input_mode"] = "silent"
	} else if model != defaultDuplexModel && (req.GreetFirst == nil || *req.GreetFirst) {
		body["input"] = "Greet the user warmly and briefly."
	}
	return body
}

func appendSteeringBlock(base, bc, intr string, visualHUD bool) string {
	bc = strings.ToUpper(strings.TrimSpace(bc))
	if bc != "HIGH" {
		bc = "LOW"
	}
	intr = strings.ToUpper(strings.TrimSpace(intr))
	if intr != "HIGH" {
		intr = "LOW"
	}
	var sb strings.Builder
	sb.WriteString(base)
	sb.WriteString("\n\nInteraction steering: backchannel=")
	sb.WriteString(bc)
	sb.WriteString(", interruption=")
	sb.WriteString(intr)
	sb.WriteString(".")
	if visualHUD {
		sb.WriteString(" Treat brief high-contrast HUD cue cards on stream_id=hud as silent director notes without reading them aloud.")
	}
	return sb.String()
}

func (b *duplexBroker) createUpstreamInteraction(ctx context.Context, payload map[string]any) (string, error) {
	var resp struct {
		ID string `json:"id"`
	}
	if err := b.doJSON(ctx, http.MethodPost, b.cfg.BaseURL+"/interactions", payload, &resp); err != nil {
		return "", err
	}
	if !safeIDPattern.MatchString(resp.ID) {
		return "", errors.New("invalid upstream interaction id")
	}
	return resp.ID, nil
}

func (b *duplexBroker) mintAuthToken(ctx context.Context, interactionID string) (string, time.Time, error) {
	var resp struct {
		AuthToken  string `json:"auth_token"`
		ExpireTime string `json:"expire_time"`
	}
	endpoint := b.cfg.BaseURL + "/interactions/" + url.PathEscape(interactionID) + "/auth_tokens"
	if err := b.doJSON(ctx, http.MethodPost, endpoint, map[string]any{}, &resp); err != nil {
		return "", time.Time{}, err
	}
	if !safeTokenPattern.MatchString(resp.AuthToken) {
		return "", time.Time{}, errors.New("invalid upstream auth token")
	}
	var exp time.Time
	if resp.ExpireTime != "" {
		exp, _ = time.Parse(time.RFC3339, resp.ExpireTime)
	}
	return resp.AuthToken, exp, nil
}

func (b *duplexBroker) exchangeSDP(ctx context.Context, interactionID, authTok, offerSDP string) (string, error) {
	var resp struct {
		AnswerSDP string `json:"answer_sdp"`
	}
	endpoint := b.cfg.BaseURL + "/interactions/" + url.PathEscape(interactionID) + ":webrtc?auth_token=" + url.QueryEscape(authTok)
	if err := b.doJSON(ctx, http.MethodPost, endpoint, map[string]string{"offer_sdp": offerSDP}, &resp); err != nil {
		return "", err
	}
	if strings.TrimSpace(resp.AnswerSDP) == "" {
		return "", errors.New("empty answer_sdp from upstream")
	}
	return resp.AnswerSDP, nil
}

func (b *duplexBroker) revokeAuthToken(ctx context.Context, interactionID, authTok string) error {
	endpoint := b.cfg.BaseURL + "/interactions/" + url.PathEscape(interactionID) + "/auth_tokens/" + url.PathEscape(authTok)
	return b.doJSON(ctx, http.MethodDelete, endpoint, nil, nil)
}

func (b *duplexBroker) doJSON(ctx context.Context, method, target string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return err
	}
	req.Header.Set("x-goog-api-key", b.cfg.APIKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("upstream HTTP %d", resp.StatusCode)
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (b *duplexBroker) sealClaims(c sessionClaims) string {
	payload, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	key := sha256.Sum256(b.secret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ""
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return ""
	}
	sealed := gcm.Seal(nonce, nonce, payload, nil)
	return "v1." + base64.RawURLEncoding.EncodeToString(sealed)
}

func (b *duplexBroker) unsealClaims(token string) (sessionClaims, error) {
	encoded, ok := strings.CutPrefix(strings.TrimSpace(token), "v1.")
	if !ok || encoded == "" {
		return sessionClaims{}, errors.New("malformed token")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return sessionClaims{}, err
	}
	key := sha256.Sum256(b.secret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return sessionClaims{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return sessionClaims{}, err
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return sessionClaims{}, errors.New("malformed token")
	}
	payload, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return sessionClaims{}, errors.New("invalid token")
	}
	var c sessionClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		return sessionClaims{}, err
	}
	if time.Now().Unix() > c.ExpiresAt {
		return sessionClaims{}, errors.New("token expired")
	}
	return c, nil
}

func (b *duplexBroker) authenticateSession(w http.ResponseWriter, r *http.Request) (sessionClaims, bool) {
	tok := strings.TrimSpace(r.Header.Get(sessionHeader))
	if tok == "" {
		hdr := strings.TrimSpace(r.Header.Get("Authorization"))
		if len(hdr) > 7 && strings.EqualFold(hdr[:7], "Bearer ") {
			tok = strings.TrimSpace(hdr[7:])
		}
	}
	claims, err := b.unsealClaims(tok)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "invalid session token")
		return sessionClaims{}, false
	}
	return claims, true
}

func (b *duplexBroker) originAllowed(r *http.Request) (string, bool) {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return "", false
	}
	u, err := url.Parse(origin)
	if err != nil ||
		(u.Scheme != "http" && u.Scheme != "https") ||
		u.Host == "" ||
		u.User != nil ||
		u.Path != "" ||
		u.RawPath != "" ||
		u.RawQuery != "" ||
		u.Fragment != "" {
		return "", false
	}
	canonical := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	for _, allowed := range b.cfg.AllowedOrigins {
		if strings.EqualFold(strings.TrimSpace(allowed), canonical) {
			return canonical, true
		}
	}
	reqScheme := "http"
	if r.TLS != nil {
		reqScheme = "https"
	}
	if strings.EqualFold(u.Scheme, reqScheme) && strings.EqualFold(u.Host, r.Host) {
		return canonical, true
	}
	return "", false
}

func isAllowedHost(hostHeader, allowedCSV string) bool {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(hostOnly(hostHeader)), "[]"))
	if h == "" {
		return false
	}
	if h == "localhost" || net.ParseIP(h) != nil {
		return true
	}
	if strings.HasSuffix(h, ".ts.net") && len(h) > len(".ts.net") {
		return true
	}
	for _, raw := range strings.Split(allowedCSV, ",") {
		entry := strings.ToLower(strings.TrimSpace(raw))
		if entry == "" {
			continue
		}
		if strings.HasPrefix(entry, "*.") {
			suffix := entry[1:]
			if len(suffix) > 1 && strings.HasSuffix(h, suffix) && len(h) > len(suffix) {
				return true
			}
			continue
		}
		if h == strings.ToLower(strings.Trim(hostOnly(entry), "[]")) {
			return true
		}
	}
	return false
}

func (b *duplexBroker) checkBearerAuth(r *http.Request) bool {
	if strings.TrimSpace(b.cfg.AuthToken) == "" {
		return true
	}
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(hdr) < 7 || !strings.EqualFold(hdr[:7], "Bearer ") {
		return false
	}
	presented := strings.TrimSpace(hdr[7:])
	return subtle.ConstantTimeCompare([]byte(presented), []byte(b.cfg.AuthToken)) == 1
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) bool {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "read body failed")
		return false
	}
	if int64(len(raw)) > maxBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return false
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func resolveListenAddr(host, port string) string {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if h == "" {
		h = "127.0.0.1"
	}
	p := strings.TrimPrefix(strings.TrimSpace(port), ":")
	if p == "" {
		p = "8086"
	}
	return net.JoinHostPort(h, p)
}

func validateBindSecurity(addr, authToken string) error {
	if !isLoopbackHost(hostOnly(addr)) && strings.TrimSpace(authToken) == "" {
		return fmt.Errorf("AUTH_TOKEN is required when binding to non-loopback address %q", addr)
	}
	return nil
}

func hostOnly(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return strings.Trim(addr, "[]")
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func parseBoolEnv(key string) bool {
	b, err := strconv.ParseBool(strings.TrimSpace(os.Getenv(key)))
	return err == nil && b
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
