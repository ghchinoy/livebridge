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
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"

	"google.golang.org/genai"
)

// DefaultLocation is the default Google Cloud regional endpoint for Gemini Live.
const DefaultLocation = "us-central1"

// Canonical Gemini Live model identifiers verified across Google Cloud
// (Vertex AI v1beta1) and the Gemini Developer API (v1beta).
const (
	// ModelGemini38Live is GA on Vertex AI (us-central1, supporting both audio
	// and talking video avatars) and also served on Gemini Developer API v1beta.
	ModelGemini38Live = "gemini-3.8-live"

	// ModelGeminiLive1 is the GA turn-based Gemini Live model on the Gemini
	// Developer API (v1beta), unifying Bidi WebSocket and Interactions WebRTC.
	ModelGeminiLive1 = "gemini-live-1"

	// ModelGeminiLiveDuplex1 is the full-duplex audio-visual Gemini Live model
	// on the Gemini Developer API (v1beta). It requires the Live Interactions
	// API (livebridge/interactions.NewWebRTCHandler) and is rejected on Bidi
	// WebSocket (1007).
	ModelGeminiLiveDuplex1 = "gemini-live-duplex-1"

	// ModelGemini4Live is served on the Gemini Developer API (v1beta) Bidi
	// WebSocket endpoint.
	ModelGemini4Live = "gemini-4-live"

	// DefaultVertexAIModel is the default model for Vertex AI (v1beta1) Bidi
	// sessions, including ModeAvatar.
	DefaultVertexAIModel = ModelGemini38Live

	// DefaultGeminiAPIModel is the default model for Gemini Developer API
	// (v1beta) Bidi WebSocket audio sessions.
	DefaultGeminiAPIModel = ModelGeminiLive1

	// DefaultModel is the backwards-compatible default Gemini Live model on
	// Google Cloud (Vertex AI / cross-endpoint safe default).
	DefaultModel = DefaultVertexAIModel
)

// DefaultModelForBackend returns the recommended default Bidi Live model for
// backend: DefaultGeminiAPIModel ("gemini-live-1") for BackendGeminiAPI, and
// DefaultVertexAIModel ("gemini-3.8-live") for BackendVertexAI or unspecified.
func DefaultModelForBackend(backend genai.Backend) string {
	if backend == genai.BackendGeminiAPI {
		return DefaultGeminiAPIModel
	}
	return DefaultVertexAIModel
}

// DefaultModelFromEnv returns the trimmed GEMINI_LIVE_MODEL environment
// variable when non-empty, or DefaultModel otherwise.
func DefaultModelFromEnv() string {
	return DefaultModelFromEnvForBackend(genai.BackendUnspecified)
}

// DefaultModelFromEnvForBackend returns the trimmed GEMINI_LIVE_MODEL
// environment variable when non-empty, or DefaultModelForBackend(backend)
// otherwise.
func DefaultModelFromEnvForBackend(backend genai.Backend) string {
	if model := strings.TrimSpace(os.Getenv("GEMINI_LIVE_MODEL")); model != "" {
		return model
	}
	return DefaultModelForBackend(backend)
}

// DefaultGeminiAPIVersion is the default API version for Gemini Developer API
// (BackendGeminiAPI) Live Bidi sessions. google.golang.org/genai defaults to
// v1 when unset, which does not serve BidiGenerateContent.
const DefaultGeminiAPIVersion = "v1beta"

// Session abstracts *genai.Session so the switchboard and tool runner can be
// tested hermetically without dialing the Gemini Live API.
type Session interface {
	SendRealtimeInput(genai.LiveSendRealtimeInputParameters) error
	SendToolResponse(genai.LiveSendToolResponseParameters) error
	Receive() (*genai.LiveServerMessage, error)
	Close() error
}

// Connector dials an upstream Gemini Live Bidi session.
type Connector interface {
	Connect(ctx context.Context, model, location string, config *genai.LiveConnectConfig) (Session, error)
}

// BackendReporter is an optional interface implemented by Connectors (including
// *ClientPool) so handlers can populate SessionSpec.Backend for backend-specific
// connect-config guardrails (such as omitting TurnCoverage values rejected on
// Vertex AI v1beta1).
type BackendReporter interface {
	Backend() genai.Backend
}

// ClientPoolOptions configures a ClientPool for either Google Cloud (Vertex AI)
// or the Gemini Developer API (API key).
type ClientPoolOptions struct {
	// Backend selects genai.BackendVertexAI (default when ProjectID != "" or
	// APIKey == "") or genai.BackendGeminiAPI.
	Backend   genai.Backend
	ProjectID string
	APIKey    string
	BaseURL   string
	// APIVersion overrides genai.HTTPOptions.APIVersion. When empty,
	// BackendGeminiAPI defaults to DefaultGeminiAPIVersion ("v1beta") because
	// BidiGenerateContent is not served on v1, while BackendVertexAI keeps the
	// SDK default ("v1beta1").
	APIVersion     string
	KnownLocations []string
}

// ClientPool caches *genai.Client instances per location (or a single API-key
// client when configured with BackendGeminiAPI).
type ClientPool struct {
	mu             sync.Mutex
	backend        genai.Backend
	projectID      string
	apiKey         string
	baseURL        string
	apiVersion     string
	knownLocations []string
	clients        map[string]*genai.Client
}

// NewClientPool creates a per-location Google Cloud *genai.Client cache.
func NewClientPool(projectID, baseURL string, knownLocations ...string) *ClientPool {
	return NewClientPoolWithOptions(ClientPoolOptions{
		Backend:        genai.BackendVertexAI,
		ProjectID:      projectID,
		BaseURL:        baseURL,
		KnownLocations: knownLocations,
	})
}

// NewGeminiAPIClientPool creates a *genai.Client pool authenticated with a
// Gemini Developer API key (audio & tool sessions without a GCP project).
func NewGeminiAPIClientPool(apiKey, baseURL string) *ClientPool {
	return NewClientPoolWithOptions(ClientPoolOptions{
		Backend: genai.BackendGeminiAPI,
		APIKey:  apiKey,
		BaseURL: baseURL,
	})
}

// NewClientPoolFromEnv constructs a ClientPool from standard environment
// variables: GOOGLE_CLOUD_PROJECT (preferred, Vertex AI) or GEMINI_API_KEY /
// GOOGLE_API_KEY when GOOGLE_CLOUD_PROJECT is unset or GOOGLE_GENAI_USE_VERTEXAI=false.
func NewClientPoolFromEnv() (*ClientPool, error) {
	projectID := strings.TrimSpace(os.Getenv("GOOGLE_CLOUD_PROJECT"))
	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
	}
	baseURL := strings.TrimSpace(os.Getenv("GOOGLE_VERTEX_BASE_URL"))
	useVertex := strings.TrimSpace(os.Getenv("GOOGLE_GENAI_USE_VERTEXAI"))

	if strings.EqualFold(useVertex, "false") || (projectID == "" && apiKey != "") {
		if apiKey == "" {
			return nil, errors.New("livebridge: GEMINI_API_KEY or GOOGLE_CLOUD_PROJECT is required")
		}
		return NewGeminiAPIClientPool(apiKey, baseURL), nil
	}
	if projectID == "" {
		return nil, errors.New("livebridge: GOOGLE_CLOUD_PROJECT (or GEMINI_API_KEY) is required")
	}
	return NewClientPool(projectID, baseURL), nil
}

// NewClientPoolWithOptions constructs a ClientPool from explicit options.
func NewClientPoolWithOptions(opts ClientPoolOptions) *ClientPool {
	backend := opts.Backend
	if backend == genai.BackendUnspecified {
		backend = genai.BackendVertexAI
		if opts.ProjectID == "" && opts.APIKey != "" {
			backend = genai.BackendGeminiAPI
		}
	}
	known := opts.KnownLocations
	if len(known) == 0 {
		known = []string{DefaultLocation, "global"}
	}
	return &ClientPool{
		backend:        backend,
		projectID:      opts.ProjectID,
		apiKey:         opts.APIKey,
		baseURL:        opts.BaseURL,
		apiVersion:     strings.TrimSpace(opts.APIVersion),
		knownLocations: append([]string(nil), known...),
		clients:        make(map[string]*genai.Client),
	}
}

// Backend returns the configured genai.Backend for this pool.
func (p *ClientPool) Backend() genai.Backend {
	return p.backend
}

// BackendSummary returns a human-readable summary of the active backend and
// credential source (never including raw API keys).
func (p *ClientPool) BackendSummary() string {
	if p == nil {
		return "unconfigured"
	}
	if p.backend == genai.BackendGeminiAPI {
		return fmt.Sprintf("Gemini Developer API (%s, API key configured=%t)", p.effectiveAPIVersion(), strings.TrimSpace(p.apiKey) != "")
	}
	return fmt.Sprintf("Vertex AI (project=%q)", strings.TrimSpace(p.projectID))
}

// ValidateCredentials performs a fast, non-network startup check on the pool's
// credential configuration so applications can fail fast with an actionable
// error before serving their first WebSocket connection.
func (p *ClientPool) ValidateCredentials() error {
	if p == nil {
		return errors.New("livebridge: ClientPool is nil")
	}
	if p.backend == genai.BackendGeminiAPI {
		if strings.TrimSpace(p.apiKey) == "" {
			return errors.New("livebridge: BackendGeminiAPI requires GEMINI_API_KEY (or GOOGLE_API_KEY)")
		}
		return nil
	}
	if strings.TrimSpace(p.projectID) == "" {
		return errors.New("livebridge: BackendVertexAI requires GOOGLE_CLOUD_PROJECT (or set GOOGLE_GENAI_USE_VERTEXAI=false with GEMINI_API_KEY)")
	}
	return nil
}

// ClientFor returns the cached *genai.Client for location, creating it on first
// use without holding the cache mutex across genai.NewClient. A process-wide
// background context is used intentionally so cloud.google.com/go/auth ADC
// token refresh outlives individual HTTP request contexts.
func (p *ClientPool) ClientFor(location string) (*genai.Client, error) {
	key := p.cacheKey(location)

	p.mu.Lock()
	cached, ok := p.clients[key]
	p.mu.Unlock()
	if ok {
		return cached, nil
	}

	created, err := genai.NewClient(context.Background(), p.clientConfig(key))
	if err != nil {
		return nil, fmt.Errorf("creating genai client for %q: %w", key, err)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if existing, ok := p.clients[key]; ok {
		return existing, nil
	}
	p.clients[key] = created
	return created, nil
}

// Connect dials a Gemini Live session for model and location. Note that
// genai's Live.Connect ignores ctx after dialing; callers must Close the
// returned Session explicitly.
func (p *ClientPool) Connect(ctx context.Context, model, location string, config *genai.LiveConnectConfig) (Session, error) {
	client, err := p.ClientFor(location)
	if err != nil {
		return nil, err
	}
	session, err := client.Live.Connect(ctx, model, config)
	if err != nil {
		return nil, fmt.Errorf("connecting to Live model %q in %q: %w", model, location, err)
	}
	return session, nil
}

// BaseURLForLocation rewrites the regional host prefix on *.googleapis.com
// endpoints ("us-central1-aiplatform.googleapis.com" <-> "aiplatform.googleapis.com")
// while leaving custom proxy hosts, ports, and URL paths untouched.
func BaseURLForLocation(base, location string, knownLocations ...string) string {
	if base == "" {
		return ""
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return base
	}
	host := u.Hostname()
	if !strings.HasSuffix(strings.ToLower(host), ".googleapis.com") {
		return base
	}
	if len(knownLocations) == 0 {
		knownLocations = []string{DefaultLocation, "global"}
	}
	bareHost := host
	for _, loc := range append([]string{location}, knownLocations...) {
		if loc != "" && strings.HasPrefix(bareHost, loc+"-") {
			bareHost = strings.TrimPrefix(bareHost, loc+"-")
			break
		}
	}
	newHost := bareHost
	if location != "global" {
		newHost = location + "-" + bareHost
	}
	if port := u.Port(); port != "" {
		newHost += ":" + port
	}
	u.Host = newHost
	return u.String()
}

func (p *ClientPool) cacheKey(location string) string {
	if p.backend == genai.BackendGeminiAPI {
		return "gemini-api"
	}
	if location == "" {
		return DefaultLocation
	}
	return location
}

func (p *ClientPool) effectiveAPIVersion() string {
	if p.apiVersion != "" {
		return p.apiVersion
	}
	if p.backend == genai.BackendGeminiAPI {
		return DefaultGeminiAPIVersion
	}
	return "v1beta1"
}

func (p *ClientPool) clientConfig(key string) *genai.ClientConfig {
	if p.backend == genai.BackendGeminiAPI {
		apiVersion := p.apiVersion
		if apiVersion == "" {
			apiVersion = DefaultGeminiAPIVersion
		}
		return &genai.ClientConfig{
			Backend: genai.BackendGeminiAPI,
			APIKey:  p.apiKey,
			HTTPOptions: genai.HTTPOptions{
				BaseURL:    p.baseURL,
				APIVersion: apiVersion,
			},
		}
	}
	return &genai.ClientConfig{
		Backend:  genai.BackendVertexAI,
		Project:  p.projectID,
		Location: key,
		HTTPOptions: genai.HTTPOptions{
			BaseURL:    BaseURLForLocation(p.baseURL, key, p.knownLocations...),
			APIVersion: p.apiVersion,
		},
	}
}
