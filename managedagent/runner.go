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

package managedagent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/genai"
	"google.golang.org/genai/interactions/models/interactions"
	"google.golang.org/genai/interactions/models/operations"

	"github.com/ghchinoy/livebridge"
)

const (
	// DefaultAgent is the default Gemini Managed Agent runtime identifier.
	DefaultAgent = "antigravity-preview-09-2026"
	// DefaultFilesBaseURL is the default Gemini API origin for v1beta environment file downloads.
	DefaultFilesBaseURL = "https://generativelanguage.googleapis.com"
	// DefaultMaxArtifactBytes caps downloaded sandbox artifact files (10 MiB).
	DefaultMaxArtifactBytes int64 = 10 << 20
	// DefaultHTTPTimeout bounds individual environment file listing and download requests.
	DefaultHTTPTimeout = 60 * time.Second

	maxFileListBodyBytes = 4 << 20
	maxFileListPages     = 10
)

var (
	// ErrInvalidSandboxPath is returned when an environment file path is empty,
	// contains traversal segments (".."), or points into excluded system paths.
	ErrInvalidSandboxPath = errors.New("managedagent: invalid sandbox file path")
	// ErrArtifactTooLarge is returned when a sandbox artifact exceeds MaxArtifactBytes.
	ErrArtifactTooLarge = errors.New("managedagent: sandbox artifact exceeds maximum size")
	// ErrUnsupportedArtifactMIME is returned when a sandbox file's MIME type or
	// magic bytes do not match an allowed visual format.
	ErrUnsupportedArtifactMIME = errors.New("managedagent: unsupported sandbox artifact MIME type")

	pngMagic  = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	jpegMagic = []byte{0xFF, 0xD8, 0xFF}

	excludedPathFragments = []string{
		"/.", "node_modules/", "site-packages/", "dist-packages/",
		"mpl-data/", "/usr/", "/lib/", "/etc/", "/var/", "/proc/", "/sys/", "/dev/", "__pycache__/",
	}
)

// Step represents a streaming progress event emitted during a Managed Agent interaction.
type Step struct {
	Kind          string `json:"kind"`
	Summary       string `json:"summary"`
	InteractionID string `json:"interactionId,omitempty"`
}

// StepFunc receives streaming progress updates during [Runner.RunStream].
type StepFunc func(Step)

// RunRequest configures a single Managed Agent interaction turn.
type RunRequest struct {
	// Agent identifies the Managed Agent (defaults to DefaultAgent when empty).
	Agent string
	// Prompt holds the task instructions sent to the agent.
	Prompt string
	// EnvironmentID reuses an existing remote or self-hosted sandbox environment
	// when non-empty. When both EnvironmentID and Environment are empty/nil,
	// "remote" on-demand provisioning is used.
	EnvironmentID string
	// Environment optionally supplies full environment configuration (such as
	// self_hosted mode, mounted repository sources, or write-only CredentialRef
	// egress bindings built via BuildCredentialEnvironment).
	Environment *interactions.Environment
	// PreviousInteractionID chains multi-turn reasoning state across interactions.
	PreviousInteractionID string
	// OutputFile optionally hints a preferred relative PNG/JPEG artifact path
	// inside the sandbox (for example "workspace/chart.png").
	OutputFile string
	// SystemInstruction optionally sets an interaction-level system instruction.
	SystemInstruction string
}

// Result holds the completed output and any auto-discovered or requested visual
// artifact downloaded from a Managed Agent sandbox.
type Result struct {
	InteractionID string
	EnvironmentID string
	OutputText    string
	ArtifactPath  string
	ArtifactMIME  string
	ArtifactBytes []byte
}

// Runner abstracts the Gemini Managed Agents Interactions and Environment Files
// APIs so [Coordinator] and callers can be tested hermetically without live
// sandbox quota.
type Runner interface {
	RunStream(ctx context.Context, req RunRequest, onStep StepFunc) (Result, error)
	Cancel(ctx context.Context, interactionID string) error
}

// RunnerConfig customizes [GenAIRunner] environment file downloads and logging.
type RunnerConfig struct {
	// APIKey authenticates v1beta environment file listing and download requests.
	// When empty, NewGenAIRunnerWithClient falls back to client.ClientConfig().APIKey.
	APIKey string
	// FilesBaseURL overrides DefaultFilesBaseURL (for example in httptest servers).
	FilesBaseURL string
	// HTTPClient overrides the *http.Client used for environment file listing/downloads.
	HTTPClient *http.Client
	// MaxArtifactBytes caps downloaded sandbox artifact files (defaults to DefaultMaxArtifactBytes).
	MaxArtifactBytes int64
	// AllowedArtifactMIMEs restricts accepted artifact MIME types (defaults to image/png and image/jpeg).
	AllowedArtifactMIMEs map[string]bool
	// Logger optionally overrides slog.Default().
	Logger *slog.Logger
}

// RunnerOption mutates a [RunnerConfig] during [GenAIRunner] construction.
type RunnerOption func(*RunnerConfig)

// WithAPIKey sets the API key used for v1beta environment file listing and downloads.
func WithAPIKey(apiKey string) RunnerOption {
	return func(c *RunnerConfig) { c.APIKey = strings.TrimSpace(apiKey) }
}

// WithFilesBaseURL overrides the base URL for v1beta environment file endpoints.
func WithFilesBaseURL(baseURL string) RunnerOption {
	return func(c *RunnerConfig) { c.FilesBaseURL = strings.TrimSpace(baseURL) }
}

// WithHTTPClient overrides the HTTP client used for environment file requests.
func WithHTTPClient(hc *http.Client) RunnerOption {
	return func(c *RunnerConfig) { c.HTTPClient = hc }
}

// WithMaxArtifactBytes overrides [DefaultMaxArtifactBytes] when positive.
func WithMaxArtifactBytes(maxBytes int64) RunnerOption {
	return func(c *RunnerConfig) { c.MaxArtifactBytes = maxBytes }
}

// WithAllowedArtifactMIMEs overrides the allowed artifact MIME types map.
func WithAllowedArtifactMIMEs(allowed map[string]bool) RunnerOption {
	return func(c *RunnerConfig) { c.AllowedArtifactMIMEs = allowed }
}

// WithRunnerLogger sets the structured logger used by [GenAIRunner].
func WithRunnerLogger(logger *slog.Logger) RunnerOption {
	return func(c *RunnerConfig) { c.Logger = logger }
}

// GenAIRunner implements [Runner] on top of google.golang.org/genai's native
// Interactions service plus the v1beta environment files endpoint.
type GenAIRunner struct {
	client       *genai.Client
	apiKey       string
	filesBaseURL string
	httpClient   *http.Client
	maxBytes     int64
	allowedMIMEs map[string]bool
	logger       *slog.Logger

	envSnapMu         sync.Mutex
	envImageSnapshots map[string]map[string]string
}

// NewGenAIRunnerWithClient constructs a [GenAIRunner] around an existing
// [*genai.Client].
func NewGenAIRunnerWithClient(client *genai.Client, opts ...RunnerOption) (*GenAIRunner, error) {
	if client == nil {
		return nil, errors.New("managedagent: genai client is required")
	}
	cc := client.ClientConfig()
	cfg := RunnerConfig{
		APIKey:       strings.TrimSpace(cc.APIKey),
		FilesBaseURL: strings.TrimSpace(cc.HTTPOptions.BaseURL),
		HTTPClient:   cc.HTTPClient,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.FilesBaseURL == "" {
		cfg.FilesBaseURL = DefaultFilesBaseURL
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: DefaultHTTPTimeout}
	}
	if cfg.MaxArtifactBytes <= 0 {
		cfg.MaxArtifactBytes = DefaultMaxArtifactBytes
	}
	allowed := cfg.AllowedArtifactMIMEs
	if len(allowed) == 0 {
		allowed = map[string]bool{
			"image/png":  true,
			"image/jpeg": true,
		}
	} else {
		cloned := make(map[string]bool, len(allowed))
		for k, v := range allowed {
			if v {
				cloned[strings.ToLower(strings.TrimSpace(k))] = true
			}
		}
		allowed = cloned
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &GenAIRunner{
		client:       client,
		apiKey:       cfg.APIKey,
		filesBaseURL: strings.TrimRight(cfg.FilesBaseURL, "/"),
		httpClient:   cfg.HTTPClient,
		maxBytes:     cfg.MaxArtifactBytes,
		allowedMIMEs: allowed,
		logger:       logger,
	}, nil
}

// NewGenAIRunnerFromEnv constructs a [GenAIRunner] preferring GEMINI_API_KEY or
// GOOGLE_API_KEY (Gemini Developer API v1beta) and falling back to Google Cloud
// ADC (GOOGLE_CLOUD_PROJECT, global v1beta1) when unset.
func NewGenAIRunnerFromEnv(ctx context.Context, opts ...RunnerOption) (*GenAIRunner, error) {
	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
	}
	baseURL := strings.TrimSpace(os.Getenv("GEMINI_FILES_BASE_URL"))
	if apiKey != "" {
		client, err := genai.NewClient(ctx, &genai.ClientConfig{
			Backend: genai.BackendGeminiAPI,
			APIKey:  apiKey,
			HTTPOptions: genai.HTTPOptions{
				BaseURL:    baseURL,
				APIVersion: "v1beta",
			},
		})
		if err != nil {
			return nil, fmt.Errorf("managedagent: creating Gemini API interactions client: %w", err)
		}
		combined := append([]RunnerOption{WithAPIKey(apiKey)}, opts...)
		if baseURL != "" {
			combined = append([]RunnerOption{WithAPIKey(apiKey), WithFilesBaseURL(baseURL)}, opts...)
		}
		return NewGenAIRunnerWithClient(client, combined...)
	}

	projectID := strings.TrimSpace(os.Getenv("GOOGLE_CLOUD_PROJECT"))
	if projectID == "" {
		return nil, errors.New("managedagent: GEMINI_API_KEY or GOOGLE_CLOUD_PROJECT is required")
	}
	slog.Warn("GEMINI_API_KEY is unset; Managed Agents environment file downloads require GEMINI_API_KEY",
		"fallbackBackend", "VertexAI",
		"project", projectID,
	)
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		Backend:     genai.BackendVertexAI,
		Project:     projectID,
		Location:    "global",
		HTTPOptions: genai.HTTPOptions{APIVersion: "v1beta1"},
	})
	if err != nil {
		return nil, fmt.Errorf("managedagent: creating Cloud interactions client: %w", err)
	}
	if baseURL != "" {
		opts = append([]RunnerOption{WithFilesBaseURL(baseURL)}, opts...)
	}
	return NewGenAIRunnerWithClient(client, opts...)
}

// ValidateSandboxPath normalizes a relative sandbox file path and rejects empty
// paths, control characters, backslashes, URL-encoded traversal sequences, ".."
// segments, and sensitive Linux system paths.
func ValidateSandboxPath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ErrInvalidSandboxPath
	}
	if strings.ContainsAny(s, "\\\x00\r\n") {
		return "", ErrInvalidSandboxPath
	}
	lowerRaw := strings.ToLower(s)
	if strings.Contains(lowerRaw, "%2e") || strings.Contains(lowerRaw, "%2f") || strings.Contains(lowerRaw, "%5c") {
		return "", ErrInvalidSandboxPath
	}
	s = strings.TrimPrefix(s, "/")
	if s == "" || s == "." {
		return "", ErrInvalidSandboxPath
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", ErrInvalidSandboxPath
		}
	}
	cleaned := path.Clean(s)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", ErrInvalidSandboxPath
	}
	wrapped := "/" + cleaned
	for _, skip := range excludedPathFragments {
		if strings.Contains(wrapped, skip) {
			return "", ErrInvalidSandboxPath
		}
	}
	return cleaned, nil
}

// RunStream executes a streaming Managed Agent interaction, invokes onStep on
// progress events, fetches final Interaction metadata for EnvironmentID, and
// downloads any explicit or newly generated visual artifact within MaxArtifactBytes.
func (r *GenAIRunner) RunStream(ctx context.Context, req RunRequest, onStep StepFunc) (Result, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return Result{}, errors.New("managedagent: prompt is required")
	}
	agentID := strings.TrimSpace(req.Agent)
	if agentID == "" {
		agentID = DefaultAgent
	}
	envID := strings.TrimSpace(req.EnvironmentID)

	var cleanOutputFile string
	if strings.TrimSpace(req.OutputFile) != "" {
		validated, err := ValidateSandboxPath(req.OutputFile)
		if err != nil {
			return Result{}, err
		}
		cleanOutputFile = validated
	}

	var beforeImages map[string]string
	if envID != "" && r.apiKey != "" {
		if cached, ok := r.cachedImageSnapshot(envID); ok {
			beforeImages = cached
		} else {
			beforeImages = r.snapshotImageFiles(ctx, envID)
		}
	}

	effectivePrompt := prompt
	if cleanOutputFile != "" {
		effectivePrompt += "\n\nIf you generate a chart or image, save it to " + cleanOutputFile + "."
	}

	body := interactions.CreateAgentInteraction{
		Agent:       interactions.AgentOption(agentID),
		Input:       genai.Ptr(interactions.NewInteractionsInput(effectivePrompt)),
		Environment: genai.Ptr(buildInteractionEnvironment(envID, req.Environment)),
		Stream:      genai.Ptr(true),
	}
	if prev := strings.TrimSpace(req.PreviousInteractionID); prev != "" {
		body.PreviousInteractionID = genai.Ptr(prev)
	}
	if sys := strings.TrimSpace(req.SystemInstruction); sys != "" {
		body.SystemInstruction = genai.Ptr(sys)
	}

	r.logger.Debug("starting managed agent interaction",
		"agent", agentID,
		"promptRunes", utf8.RuneCountInString(prompt),
		"hasEnvironmentID", envID != "",
		"hasPreviousInteractionID", strings.TrimSpace(req.PreviousInteractionID) != "",
	)

	res, err := r.client.Interactions.Create(ctx, operations.CreateInteractionRequest{
		Body: operations.NewCreateInteractionRequestBody(body),
	})
	if err != nil {
		return Result{}, fmt.Errorf("managedagent: starting interaction: %w", err)
	}

	interactionID, streamedEnvID, outputText, err := consumeInteractionResponse(res, envID, onStep)
	if err != nil {
		return Result{}, err
	}

	out := Result{
		InteractionID: interactionID,
		EnvironmentID: streamedEnvID,
		OutputText:    outputText,
	}

	if interactionID != "" && (out.EnvironmentID == "" || out.OutputText == "") {
		full, getErr := r.client.Interactions.Get(ctx, operations.GetInteractionByIDRequest{
			ID: interactionID,
		})
		if getErr == nil && full != nil && full.Interaction != nil {
			if full.Interaction.EnvironmentID != nil && *full.Interaction.EnvironmentID != "" {
				out.EnvironmentID = *full.Interaction.EnvironmentID
			}
			if out.OutputText == "" && full.Interaction.OutputText != nil {
				out.OutputText = strings.TrimSpace(*full.Interaction.OutputText)
			}
		}
	}

	if out.EnvironmentID != "" && r.apiKey != "" {
		artPath, artMIME, artBytes := r.resolveAndDownloadArtifact(ctx, out.EnvironmentID, cleanOutputFile, beforeImages)
		out.ArtifactPath = artPath
		out.ArtifactMIME = artMIME
		out.ArtifactBytes = artBytes
	}

	r.logger.Debug("completed managed agent interaction",
		"agent", agentID,
		"interactionID", out.InteractionID,
		"environmentID", out.EnvironmentID,
		"outputRunes", utf8.RuneCountInString(out.OutputText),
		"artifactBytes", len(out.ArtifactBytes),
	)
	return out, nil
}

// Cancel aborts an in-flight Managed Agent interaction by ID.
func (r *GenAIRunner) Cancel(ctx context.Context, interactionID string) error {
	id := strings.TrimSpace(interactionID)
	if id == "" {
		return nil
	}
	_, err := r.client.Interactions.Cancel(ctx, operations.CancelInteractionByIDRequest{
		ID: id,
	})
	return err
}

func buildInteractionEnvironment(envID string, custom *interactions.Environment) interactions.CreateAgentInteractionEnvironment {
	if custom != nil {
		cfgCopy := *custom
		if envID != "" && (cfgCopy.EnvironmentID == nil || strings.TrimSpace(*cfgCopy.EnvironmentID) == "") {
			cfgCopy.EnvironmentID = genai.Ptr(envID)
		}
		return interactions.NewCreateAgentInteractionEnvironment(cfgCopy)
	}
	target := "remote"
	if envID != "" {
		target = envID
	}
	return interactions.NewCreateAgentInteractionEnvironment(target)
}

func consumeInteractionResponse(
	res *operations.CreateInteractionResponse,
	initialEnvID string,
	onStep StepFunc,
) (interactionID, envID, outputText string, err error) {
	envID = initialEnvID
	emit := func(kind, summary, intID string) {
		if onStep != nil {
			onStep(Step{Kind: kind, Summary: summary, InteractionID: intID})
		}
	}
	if res == nil {
		return "", envID, "", errors.New("managedagent: empty interaction response")
	}

	if stream := res.InteractionSSEStreamEvent; stream != nil {
		defer func() { _ = stream.Close() }()
		var textBuilder strings.Builder
		for stream.Next() {
			evt := stream.Value()
			if errEvt := evt.GetDataError(); errEvt != nil {
				msg := "interaction stream error"
				if e := errEvt.GetError(); e != nil && e.Message != nil && strings.TrimSpace(*e.Message) != "" {
					msg = strings.TrimSpace(*e.Message)
				}
				return "", "", "", fmt.Errorf("managedagent: %s", msg)
			}
			if created := evt.GetDataInteractionCreated(); created != nil {
				interactionID = created.Interaction.ID
				emit("created", "Provisioned sandbox interaction "+interactionID, interactionID)
			}
			if start := evt.GetDataStepStart(); start != nil {
				kind, detail := summarizeStepStart(start)
				emit(kind, detail, interactionID)
			}
			if delta := evt.GetDataStepDelta(); delta != nil {
				if td := delta.GetDeltaText(); td != nil {
					textBuilder.WriteString(td.GetText())
				}
			}
			if done := evt.GetDataInteractionCompleted(); done != nil && interactionID == "" {
				interactionID = done.Interaction.ID
			}
		}
		if streamErr := stream.Err(); streamErr != nil {
			return "", "", "", fmt.Errorf("managedagent: reading interaction stream: %w", streamErr)
		}
		return interactionID, envID, strings.TrimSpace(textBuilder.String()), nil
	}

	if res.Interaction != nil {
		if res.Interaction.ID != nil {
			interactionID = *res.Interaction.ID
		}
		if res.Interaction.OutputText != nil {
			outputText = strings.TrimSpace(*res.Interaction.OutputText)
		}
		if res.Interaction.EnvironmentID != nil && *res.Interaction.EnvironmentID != "" {
			envID = *res.Interaction.EnvironmentID
		}
	}
	return interactionID, envID, outputText, nil
}

func summarizeStepStart(s *interactions.StepStart) (string, string) {
	if s.GetStepCodeExecutionCall() != nil {
		return "code_execution", fmt.Sprintf("Step %d: executing code in Linux sandbox", s.Index+1)
	}
	if s.GetStepGoogleSearchCall() != nil {
		return "google_search", fmt.Sprintf("Step %d: searching the web", s.Index+1)
	}
	if s.GetStepURLContextCall() != nil {
		return "url_context", fmt.Sprintf("Step %d: fetching URL context", s.Index+1)
	}
	if s.GetStepMcpServerToolCall() != nil {
		return "mcp_tool", fmt.Sprintf("Step %d: calling external MCP server", s.Index+1)
	}
	if s.GetStepThought() != nil {
		return "reasoning", fmt.Sprintf("Step %d: planning next step", s.Index+1)
	}
	return "step", fmt.Sprintf("Step %d: working", s.Index+1)
}

type sandboxFileEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Type      string `json:"type"`
	MimeType  string `json:"mime_type"`
	SizeBytes int64  `json:"size_bytes,string"`
	Created   string `json:"created"`
	Modified  string `json:"modified"`
}

type sandboxFilesEnvelope struct {
	Files         []sandboxFileEntry `json:"files"`
	NextPageToken string             `json:"next_page_token"`
}

func (r *GenAIRunner) resolveAndDownloadArtifact(
	ctx context.Context,
	envID, cleanRequestedFile string,
	beforeImages map[string]string,
) (string, string, []byte) {
	var reqCandidates []string
	if cleanRequestedFile != "" {
		reqCandidates = append(reqCandidates, cleanRequestedFile)
		if !strings.HasPrefix(cleanRequestedFile, "workspace/") {
			reqCandidates = append(reqCandidates, "workspace/"+cleanRequestedFile)
		}
	}

	entries, err := r.listSandboxFilesRecursive(ctx, envID)
	if err != nil {
		r.logger.Debug("listing sandbox files for artifact auto-discovery failed", "environmentID", envID, "err", err)
	} else {
		r.storeImageSnapshot(envID, r.buildImageSnapshot(entries))
		chosen := r.pickNewestArtifactPath(entries, beforeImages, reqCandidates)
		if chosen != "" {
			mimeType, data, dlErr := r.downloadSandboxFile(ctx, envID, chosen)
			if dlErr == nil && len(data) > 0 {
				return chosen, mimeType, data
			}
			r.logger.Warn("downloading auto-discovered sandbox artifact failed",
				"environmentID", envID,
				"path", chosen,
				"err", dlErr,
			)
		}
	}

	for _, candidate := range reqCandidates {
		if _, existedUnchanged := beforeImages[candidate]; existedUnchanged {
			continue
		}
		if mimeType, data, dlErr := r.downloadSandboxFile(ctx, envID, candidate); dlErr == nil && len(data) > 0 {
			return candidate, mimeType, data
		}
	}
	return "", "", nil
}

const maxCachedEnvSnapshots = 64

func (r *GenAIRunner) cachedImageSnapshot(envID string) (map[string]string, bool) {
	r.envSnapMu.Lock()
	defer r.envSnapMu.Unlock()
	snap, ok := r.envImageSnapshots[envID]
	if !ok {
		return nil, false
	}
	cloned := make(map[string]string, len(snap))
	for k, v := range snap {
		cloned[k] = v
	}
	return cloned, true
}

func (r *GenAIRunner) storeImageSnapshot(envID string, snap map[string]string) {
	if envID == "" {
		return
	}
	r.envSnapMu.Lock()
	defer r.envSnapMu.Unlock()
	if r.envImageSnapshots == nil {
		r.envImageSnapshots = make(map[string]map[string]string)
	} else if len(r.envImageSnapshots) >= maxCachedEnvSnapshots {
		if _, exists := r.envImageSnapshots[envID]; !exists {
			clear(r.envImageSnapshots)
		}
	}
	r.envImageSnapshots[envID] = snap
}

func (r *GenAIRunner) buildImageSnapshot(entries []sandboxFileEntry) map[string]string {
	snap := make(map[string]string)
	for _, f := range entries {
		if r.isCandidateArtifact(f) {
			if cleanPath, pathErr := ValidateSandboxPath(f.Path); pathErr == nil {
				snap[cleanPath] = cmp.Or(f.Modified, f.Created)
			}
		}
	}
	return snap
}

func (r *GenAIRunner) snapshotImageFiles(ctx context.Context, envID string) map[string]string {
	entries, err := r.listSandboxFilesRecursive(ctx, envID)
	if err != nil {
		return nil
	}
	return r.buildImageSnapshot(entries)
}

func (r *GenAIRunner) listSandboxFilesRecursive(ctx context.Context, envID string) ([]sandboxFileEntry, error) {
	base := cmp.Or(r.filesBaseURL, DefaultFilesBaseURL)
	var all []sandboxFileEntry
	pageToken := ""

	for range maxFileListPages {
		q := url.Values{
			"recursive": {"true"},
			"page_size": {"500"},
		}
		if pageToken != "" {
			q.Set("page_token", pageToken)
		}
		listURL := fmt.Sprintf("%s/v1beta/environments/%s/files?%s", base, url.PathEscape(envID), q.Encode())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("x-goog-api-key", r.apiKey)

		resp, err := r.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("managedagent: list sandbox files status %d", resp.StatusCode)
		}
		var env sandboxFilesEnvelope
		decErr := json.NewDecoder(io.LimitReader(resp.Body, maxFileListBodyBytes)).Decode(&env)
		_ = resp.Body.Close()
		if decErr != nil {
			return nil, decErr
		}
		all = append(all, env.Files...)
		if env.NextPageToken == "" {
			break
		}
		pageToken = env.NextPageToken
	}
	return all, nil
}

func (r *GenAIRunner) pickNewestArtifactPath(entries []sandboxFileEntry, before map[string]string, preferred []string) string {
	var fresh []sandboxFileEntry
	for _, f := range entries {
		if !r.isCandidateArtifact(f) {
			continue
		}
		cleanPath, err := ValidateSandboxPath(f.Path)
		if err != nil {
			continue
		}
		f.Path = cleanPath
		stamp := cmp.Or(f.Modified, f.Created)
		if prev, existed := before[cleanPath]; existed && prev == stamp {
			continue
		}
		fresh = append(fresh, f)
	}
	if len(fresh) == 0 {
		return ""
	}
	for _, want := range preferred {
		for _, f := range fresh {
			if f.Path == want {
				return f.Path
			}
		}
	}
	slices.SortFunc(fresh, func(a, b sandboxFileEntry) int {
		ta := parseFileTime(cmp.Or(a.Modified, a.Created))
		tb := parseFileTime(cmp.Or(b.Modified, b.Created))
		if !ta.Equal(tb) {
			if ta.After(tb) {
				return -1
			}
			return 1
		}
		aw := strings.HasPrefix(a.Path, "workspace/")
		bw := strings.HasPrefix(b.Path, "workspace/")
		if aw != bw {
			if aw {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Path, b.Path)
	})
	return fresh[0].Path
}

func (r *GenAIRunner) isCandidateArtifact(f sandboxFileEntry) bool {
	if !strings.EqualFold(f.Type, "FILE") && f.Type != "" {
		return false
	}
	if f.SizeBytes > r.maxBytes {
		return false
	}
	cleanPath, err := ValidateSandboxPath(f.Path)
	if err != nil {
		return false
	}
	lower := strings.ToLower(cleanPath)
	if strings.HasSuffix(lower, ".png") && r.allowedMIMEs["image/png"] {
		return true
	}
	if (strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg")) && r.allowedMIMEs["image/jpeg"] {
		return true
	}
	mt := strings.ToLower(strings.TrimSpace(f.MimeType))
	return r.allowedMIMEs[mt]
}

func parseFileTime(raw string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}
	}
	return t
}

func escapePathSegments(cleanPath string) string {
	parts := strings.Split(cleanPath, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

func (r *GenAIRunner) downloadSandboxFile(ctx context.Context, envID, filePath string) (string, []byte, error) {
	cleaned, err := ValidateSandboxPath(filePath)
	if err != nil {
		return "", nil, err
	}
	base := cmp.Or(r.filesBaseURL, DefaultFilesBaseURL)
	dlURL := fmt.Sprintf(
		"%s/v1beta/environments/%s/files/%s?alt=media",
		strings.TrimRight(base, "/"),
		url.PathEscape(strings.TrimSpace(envID)),
		escapePathSegments(cleaned),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("x-goog-api-key", r.apiKey)

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("managedagent: sandbox file GET status %d", resp.StatusCode)
	}
	if resp.ContentLength > r.maxBytes {
		return "", nil, fmt.Errorf("%w (%d > %d bytes)", ErrArtifactTooLarge, resp.ContentLength, r.maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, r.maxBytes+1))
	if err != nil {
		return "", nil, err
	}
	if int64(len(data)) > r.maxBytes {
		return "", nil, fmt.Errorf("%w (> %d bytes)", ErrArtifactTooLarge, r.maxBytes)
	}
	if len(data) == 0 {
		return "", nil, errors.New("managedagent: downloaded sandbox artifact is empty")
	}

	resolvedMIME, err := r.validateArtifactMIME(cleaned, resp.Header.Get("Content-Type"), data)
	if err != nil {
		return "", nil, err
	}
	return resolvedMIME, data, nil
}

func (r *GenAIRunner) validateArtifactMIME(cleanPath, headerContentType string, data []byte) (string, error) {
	var headerMIME string
	if raw := strings.TrimSpace(headerContentType); raw != "" {
		if parsed, _, err := mime.ParseMediaType(raw); err == nil {
			headerMIME = strings.ToLower(strings.TrimSpace(parsed))
		}
	}

	sniffed := strings.ToLower(http.DetectContentType(data))
	if parsed, _, err := mime.ParseMediaType(sniffed); err == nil {
		sniffed = parsed
	}

	// Verify PNG/JPEG magic bytes and decodable header dimensions so an untrusted
	// sandbox script cannot spoof image/png with HTML/SVG/text content.
	var contentMIME string
	switch {
	case bytes.HasPrefix(data, pngMagic):
		if _, _, err := livebridge.ParseImageDimensions(data); err != nil {
			return "", fmt.Errorf("%w: invalid PNG header: %w", ErrUnsupportedArtifactMIME, err)
		}
		contentMIME = "image/png"
	case bytes.HasPrefix(data, jpegMagic):
		if _, _, err := livebridge.ParseImageDimensions(data); err != nil {
			return "", fmt.Errorf("%w: invalid JPEG header: %w", ErrUnsupportedArtifactMIME, err)
		}
		contentMIME = "image/jpeg"
	default:
		contentMIME = sniffed
	}

	// Reject explicit non-generic Content-Type headers that conflict with the
	// verified payload type or are disallowed.
	if headerMIME != "" && headerMIME != "application/octet-stream" && headerMIME != contentMIME {
		return "", fmt.Errorf("%w: header %q conflicts with content %q for %q", ErrUnsupportedArtifactMIME, headerMIME, contentMIME, cleanPath)
	}
	if !r.allowedMIMEs[contentMIME] {
		return "", fmt.Errorf("%w: %q for %q", ErrUnsupportedArtifactMIME, contentMIME, cleanPath)
	}
	return contentMIME, nil
}
