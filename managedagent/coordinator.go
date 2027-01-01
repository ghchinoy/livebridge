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
	"cmp"
	"container/list"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"google.golang.org/genai"
	"google.golang.org/genai/interactions/models/interactions"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
)

const (
	// DefaultMaxArtifacts is the default per-owner ring-buffer capacity for stored sandbox artifacts.
	DefaultMaxArtifacts = 32
	// DefaultMaxTotalArtifacts is the default global item ceiling across all owners.
	DefaultMaxTotalArtifacts = 256
	// DefaultMaxTotalArtifactBytes is the default global memory ceiling (320 MiB,
	// equal to DefaultMaxArtifacts x 10 MiB) across all owners in a shared ArtifactStore.
	DefaultMaxTotalArtifactBytes = 320 << 20
	// DefaultArtifactURLPrefix is the default HTTP URL prefix returned for stored artifacts.
	DefaultArtifactURLPrefix = "/api/artifacts/"
	// DefaultJobTimeout bounds a single Managed Agent sandbox execution.
	DefaultJobTimeout = 4 * time.Minute
	// DefaultMaxAlertRunes caps untrusted sandbox output wrapped for AlertBus.
	DefaultMaxAlertRunes = 900

	defaultRemoteCancelTimeout = 5 * time.Second
	maxConcurrentRemoteCancels = 8

	defaultAlertInstruction     = "Summarize the Managed Agent sandbox update for the user in 1-2 clear sentences."
	defaultStepAlertInstruction = "Briefly note the ongoing Managed Agent sandbox step only if helpful; do not interrupt the user unnecessarily."
	wrappedAlertMetaKey         = "_managedagent_wrapped"
)

// trustedWrapToken is an unexported sentinel stored in Alert.Metadata by
// publishWrappedAlert so external AlertBus producers cannot bypass
// livebridge.FormatUntrustedAlert by spoofing delimiter substrings in Alert.Text.
type trustedWrapToken struct {
	text string
}

// Default server-side Gemini Live tool names registered by [Coordinator.RegisterTools].
const (
	ToolDelegateSandboxTask = "delegate_sandbox_task"
	ToolGetSandboxStatus    = "get_sandbox_status"
	ToolCancelSandboxTask   = "cancel_sandbox_task"
)

// Artifact represents a validated visual file downloaded from a Managed Agent sandbox.
type Artifact struct {
	ID            string    `json:"id"`
	JobID         string    `json:"jobId"`
	InteractionID string    `json:"interactionId,omitempty"`
	EnvironmentID string    `json:"environmentId,omitempty"`
	Path          string    `json:"path"`
	MIMEType      string    `json:"mimeType"`
	Data          []byte    `json:"-"`
	SizeBytes     int       `json:"sizeBytes"`
	CreatedAt     time.Time `json:"createdAt"`
	// OwnerKey optionally binds this artifact to an authenticated principal
	// (such as auth.OwnerKey(ctx)). When non-empty (and not "anonymous"),
	// ArtifactStore isolates FIFO eviction per owner and ArtifactStore.Handler
	// rejects cross-owner reads with 404 Not Found.
	OwnerKey string `json:"-"`
}

// ArtifactStoreConfig configures bounded per-owner and global capacity limits
// for [NewArtifactStoreWithConfig]. Zero or negative fields use package defaults.
type ArtifactStoreConfig struct {
	MaxItemsPerOwner int
	MaxTotalItems    int
	MaxTotalBytes    int
}

type artifactEntry struct {
	art        Artifact
	globalElem *list.Element
	ownerElem  *list.Element
}

// ArtifactStore is a concurrency-safe, bounded in-memory FIFO store and HTTP
// handler for visual sandbox artifacts. It may be used per-session via
// [Coordinator] or shared across sessions on a single HTTP route.
//
// When artifacts carry a non-empty OwnerKey (stamped automatically by
// [Coordinator] from authenticated request contexts via auth.OwnerKey), both
// bounded FIFO eviction and HTTP read authorization are isolated per owner,
// while global item and byte ceilings prevent unbounded multi-owner growth.
type ArtifactStore struct {
	mu            sync.RWMutex
	maxItems      int
	maxTotalItems int
	maxTotalBytes int
	totalBytes    int
	order         *list.List
	ownerOrder    map[string]*list.List
	items         map[string]*artifactEntry
}

// NewArtifactStore creates a bounded in-memory artifact store retaining at most
// maxItems artifacts per owner (defaulting to [DefaultMaxArtifacts] when
// maxItems <= 0), subject to global ceilings ([DefaultMaxTotalArtifacts] and
// [DefaultMaxTotalArtifactBytes]).
func NewArtifactStore(maxItems int) *ArtifactStore {
	if maxItems <= 0 {
		maxItems = DefaultMaxArtifacts
	}
	maxTotal := max(maxItems*8, DefaultMaxTotalArtifacts)
	return NewArtifactStoreWithConfig(ArtifactStoreConfig{
		MaxItemsPerOwner: maxItems,
		MaxTotalItems:    maxTotal,
		MaxTotalBytes:    DefaultMaxTotalArtifactBytes,
	})
}

// NewArtifactStoreWithConfig creates a bounded in-memory artifact store with
// explicit per-owner and global capacity ceilings.
func NewArtifactStoreWithConfig(cfg ArtifactStoreConfig) *ArtifactStore {
	maxItems := cfg.MaxItemsPerOwner
	if maxItems <= 0 {
		maxItems = DefaultMaxArtifacts
	}
	maxTotalItems := cfg.MaxTotalItems
	if maxTotalItems <= 0 {
		maxTotalItems = max(maxItems*8, DefaultMaxTotalArtifacts)
	}
	maxTotalBytes := cfg.MaxTotalBytes
	if maxTotalBytes <= 0 {
		maxTotalBytes = DefaultMaxTotalArtifactBytes
	}
	return &ArtifactStore{
		maxItems:      maxItems,
		maxTotalItems: maxTotalItems,
		maxTotalBytes: maxTotalBytes,
		order:         list.New(),
		ownerOrder:    make(map[string]*list.List),
		items:         make(map[string]*artifactEntry, maxItems),
	}
}

// Put stores art in the bounded ring buffer, assigning a random unguessable ID
// when art.ID is empty and evicting oldest entries in O(1) to honor per-owner
// and global item/byte ceilings.
//
// Put defensively clones art.Data on ingress so subsequent caller mutations do
// not affect stored bytes. The returned Artifact.Data slice is a read-only view
// of the immutable stored bytes; callers needing a mutable copy should use
// [ArtifactStore.Get] or [slices.Clone].
func (s *ArtifactStore) Put(art Artifact) Artifact {
	if art.ID == "" {
		art.ID = newArtifactID()
	}
	if art.CreatedAt.IsZero() {
		art.CreatedAt = time.Now().UTC()
	}
	art.OwnerKey = strings.TrimSpace(art.OwnerKey)
	art.Data = bytesClone(art.Data)
	art.SizeBytes = len(art.Data)

	s.mu.Lock()
	if existing, exists := s.items[art.ID]; !exists {
		owner := art.OwnerKey
		s.evictOwnerIfFullLocked(owner, "")
		q := s.ownerQueueLocked(owner)
		entry := &artifactEntry{
			art:        art,
			globalElem: s.order.PushBack(art.ID),
			ownerElem:  q.PushBack(art.ID),
		}
		s.items[art.ID] = entry
		s.totalBytes += art.SizeBytes
	} else {
		s.totalBytes -= existing.art.SizeBytes
		if existing.art.OwnerKey != art.OwnerKey {
			s.removeOwnerElemLocked(existing.art.OwnerKey, existing.ownerElem)
			s.evictOwnerIfFullLocked(art.OwnerKey, art.ID)
			q := s.ownerQueueLocked(art.OwnerKey)
			existing.ownerElem = q.PushBack(art.ID)
		}
		existing.art = art
		s.totalBytes += art.SizeBytes
	}
	s.evictGlobalLocked(art.ID)
	s.mu.Unlock()
	return art
}

func (s *ArtifactStore) ownerQueueLocked(owner string) *list.List {
	q := s.ownerOrder[owner]
	if q == nil {
		q = list.New()
		s.ownerOrder[owner] = q
	}
	return q
}

func (s *ArtifactStore) removeOwnerElemLocked(owner string, elem *list.Element) {
	if elem == nil {
		return
	}
	q := s.ownerOrder[owner]
	if q == nil {
		return
	}
	q.Remove(elem)
	if q.Len() == 0 {
		delete(s.ownerOrder, owner)
	}
}

func (s *ArtifactStore) deleteEntryLocked(id string) {
	entry, ok := s.items[id]
	if !ok {
		return
	}
	delete(s.items, id)
	s.totalBytes -= entry.art.SizeBytes
	if entry.globalElem != nil {
		s.order.Remove(entry.globalElem)
	}
	s.removeOwnerElemLocked(entry.art.OwnerKey, entry.ownerElem)
}

func (s *ArtifactStore) evictOwnerIfFullLocked(owner, keepID string) {
	q := s.ownerOrder[owner]
	if q == nil {
		return
	}
	for q.Len() >= s.maxItems {
		front := q.Front()
		if front == nil {
			break
		}
		evictID, _ := front.Value.(string)
		if evictID == keepID {
			break
		}
		s.deleteEntryLocked(evictID)
	}
}

func (s *ArtifactStore) evictGlobalLocked(keepID string) {
	for len(s.items) > s.maxTotalItems || (s.totalBytes > s.maxTotalBytes && len(s.items) > 1) {
		front := s.order.Front()
		if front == nil {
			break
		}
		evictID, _ := front.Value.(string)
		if evictID == keepID {
			if front.Next() == nil {
				break
			}
			evictID, _ = front.Next().Value.(string)
		}
		s.deleteEntryLocked(evictID)
	}
}

// Get retrieves an artifact by ID, returning a defensive copy of Artifact.Data
// safe for caller mutation.
func (s *ArtifactStore) Get(id string) (Artifact, bool) {
	art, ok := s.get(id)
	if !ok {
		return Artifact{}, false
	}
	return cloneArtifact(art), true
}

// GetForOwner retrieves an artifact by ID only when it is unowned or owned by
// ownerKey (matching [ArtifactStore.Handler] isolation semantics), returning a
// defensive copy of Artifact.Data safe for caller mutation.
func (s *ArtifactStore) GetForOwner(ownerKey, id string) (Artifact, bool) {
	art, ok := s.get(id)
	if !ok {
		return Artifact{}, false
	}
	if art.OwnerKey != "" && art.OwnerKey != "anonymous" && art.OwnerKey != strings.TrimSpace(ownerKey) {
		return Artifact{}, false
	}
	return cloneArtifact(art), true
}

// get retrieves an artifact by ID without cloning Artifact.Data.
// Callers must treat the returned Data slice as read-only.
func (s *ArtifactStore) get(id string) (Artifact, bool) {
	if s == nil || id == "" {
		return Artifact{}, false
	}
	s.mu.RLock()
	entry, ok := s.items[id]
	var art Artifact
	if ok {
		art = entry.art
	}
	s.mu.RUnlock()
	return art, ok
}

// List returns all currently retained artifacts in insertion order (oldest to
// newest). Returned Artifact.Data slices are read-only views of immutable
// stored bytes; callers needing mutable copies should use [ArtifactStore.Get]
// or [slices.Clone].
func (s *ArtifactStore) List() []Artifact {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Artifact, 0, s.order.Len())
	for e := s.order.Front(); e != nil; e = e.Next() {
		id, _ := e.Value.(string)
		if entry, ok := s.items[id]; ok {
			out = append(out, entry.art)
		}
	}
	return out
}

// ListForOwner returns currently retained artifacts belonging to ownerKey in
// insertion order (oldest to newest). Returned Artifact.Data slices are
// read-only views; use [ArtifactStore.GetForOwner] or [slices.Clone] for
// mutable copies.
func (s *ArtifactStore) ListForOwner(ownerKey string) []Artifact {
	if s == nil {
		return nil
	}
	ownerKey = strings.TrimSpace(ownerKey)
	s.mu.RLock()
	defer s.mu.RUnlock()
	q := s.ownerOrder[ownerKey]
	if q == nil {
		return nil
	}
	out := make([]Artifact, 0, q.Len())
	for e := q.Front(); e != nil; e = e.Next() {
		id, _ := e.Value.(string)
		if entry, ok := s.items[id]; ok {
			out = append(out, entry.art)
		}
	}
	return out
}

// Len returns the number of currently retained artifacts.
func (s *ArtifactStore) Len() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.items)
}

// TotalBytes returns the total payload bytes currently retained across all owners.
func (s *ArtifactStore) TotalBytes() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.totalBytes
}

// Handler returns an [http.Handler] serving stored artifacts on GET/HEAD requests
// with strict Content-Security-Policy and X-Content-Type-Options: nosniff headers.
// It accepts both mounted prefixes (e.g. "/api/artifacts/{id}") and stripped paths ("/{id}").
func (s *ArtifactStore) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		id := extractArtifactID(r)
		if id == "" {
			http.NotFound(w, r)
			return
		}
		art, ok := s.get(id)
		if !ok || len(art.Data) == 0 {
			http.NotFound(w, r)
			return
		}
		if art.OwnerKey != "" && art.OwnerKey != "anonymous" {
			if auth.OwnerKey(r.Context()) != art.OwnerKey {
				http.NotFound(w, r)
				return
			}
		}
		h := w.Header()
		h.Set("Content-Type", art.MIMEType)
		h.Set("Content-Length", strconv.Itoa(len(art.Data)))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'")
		h.Set("Cache-Control", "private, max-age=300")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(art.Data)
		}
	})
}

func extractArtifactID(r *http.Request) string {
	if id := strings.TrimSpace(r.PathValue("id")); isSafeArtifactID(id) {
		return id
	}
	trimmed := strings.Trim(r.URL.Path, "/")
	if trimmed == "" {
		return ""
	}
	if idx := strings.LastIndexByte(trimmed, '/'); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	if !isSafeArtifactID(trimmed) {
		return ""
	}
	return trimmed
}

func isSafeArtifactID(id string) bool {
	if id == "" || len(id) > 128 || id == "." || id == ".." {
		return false
	}
	for i := range len(id) {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func newArtifactID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("art-%d", time.Now().UnixNano())
	}
	return "art-" + hex.EncodeToString(buf[:])
}

func bytesClone(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	return slices.Clone(b)
}

func cloneArtifact(a Artifact) Artifact {
	a.Data = bytesClone(a.Data)
	return a
}

// Status snapshots the current per-session state of a [Coordinator].
type Status struct {
	ActiveJob             string `json:"activeJob,omitempty"`
	EnvironmentID         string `json:"environmentId,omitempty"`
	PreviousInteractionID string `json:"previousInteractionId,omitempty"`
	StepsCompleted        int    `json:"stepsCompleted"`
	LatestStep            string `json:"latestStep,omitempty"`
	ArtifactCount         int    `json:"artifactCount"`
}

// CoordinatorConfig configures a per-session [Coordinator].
type CoordinatorConfig struct {
	// Runner executes Managed Agent interactions (required).
	Runner Runner
	// Agent identifies the target Managed Agent (defaults to DefaultAgent).
	Agent string
	// InitialEnvironmentID optionally seeds the session with an existing remote
	// or self-hosted sandbox environment ID (for example GEMINI_ENVIRONMENT_ID).
	InitialEnvironmentID string
	// Environment optionally configures custom environment settings (such as
	// self_hosted mode, mounted sources, or write-only CredentialRef bindings).
	Environment *interactions.Environment
	// PinEnvironment prevents fresh_environment=true tool arguments from clearing
	// InitialEnvironmentID (recommended for dedicated self_hosted sidecars).
	PinEnvironment bool
	// SystemInstruction optionally sets an interaction-level system instruction.
	SystemInstruction string

	// Alerts optionally receives progress and completion summaries wrapped via
	// livebridge.FormatUntrustedAlert.
	Alerts *livebridge.AlertBus
	// EmitStepAlerts publishes SSE step progress milestones to Alerts in addition
	// to completion and error summaries.
	EmitStepAlerts bool
	// MaxAlertBodyRunes bounds untrusted sandbox text wrapped for AlertBus
	// (defaults to DefaultMaxAlertRunes = 900).
	MaxAlertBodyRunes int

	// JobTimeout bounds each Managed Agent interaction (defaults to DefaultJobTimeout = 4m).
	JobTimeout time.Duration

	// ArtifactStore optionally supplies a shared bounded artifact store across
	// sessions. When nil, a per-coordinator store of size MaxArtifacts is created.
	ArtifactStore *ArtifactStore
	// MaxArtifacts bounds the per-coordinator artifact store when ArtifactStore is nil
	// (defaults to DefaultMaxArtifacts = 32).
	MaxArtifacts int
	// ArtifactURLPrefix formats per-artifact HTTP URLs returned in tool results
	// and browser events (defaults to DefaultArtifactURLPrefix = "/api/artifacts/").
	ArtifactURLPrefix string

	// NonBlocking registers delegate_sandbox_task with FuncSpec{Behavior: "NON_BLOCKING"}
	// so Gemini 3.8+ and Gemini 4 Live can continue conversing while the sandbox
	// executes and still receive downloaded PNG/JPEG charts in FunctionResponse.Parts.
	NonBlocking bool
	// Scheduling sets default FunctionResponse.Scheduling when NonBlocking is true
	// (defaults to "WHEN_IDLE" when NonBlocking is true and Scheduling is empty).
	Scheduling string
	// AsyncDispatch switches delegate_sandbox_task to fire-and-forget background
	// mode (returning {"status": "running_in_sandbox"} immediately and delivering
	// visual artifacts via Bridge.SendRealtime + AlertBus) instead of awaiting
	// completion inside ToolFuncWithMeta and attaching ToolResponseMeta.Parts.
	AsyncDispatch bool

	// Logger optionally overrides slog.Default().
	Logger *slog.Logger
}

// Coordinator binds one Live session to a stateful Managed Agent sandbox
// (tracking EnvironmentID + PreviousInteractionID across turns), streams step
// progress and prompt-injection-safe [livebridge.AlertBus] summaries, manages a
// bounded HTTP-servable [ArtifactStore], and registers v0.3.0+ multimodal tools
// onto a [*livebridge.FuncRegistry].
type Coordinator struct {
	baseCtx    context.Context
	baseCancel context.CancelFunc
	cfg        CoordinatorConfig
	store      *ArtifactStore
	logger     *slog.Logger

	mu                    sync.Mutex
	bridge                *livebridge.Bridge
	environmentID         string
	previousInteractionID string
	activeJobID           string
	activeInteractionID   string
	activeCancel          context.CancelFunc
	stepsCompleted        int
	latestStep            string
	closed                bool
	seq                   atomic.Uint64
	cancelSem             chan struct{}

	wg sync.WaitGroup
}

// NewCoordinator constructs a per-session [Coordinator] bound to sessionCtx.
// Call [Coordinator.Close] when the Live session ends to cancel any in-flight
// interaction and wait for background goroutines to exit cleanly.
func NewCoordinator(sessionCtx context.Context, cfg CoordinatorConfig) (*Coordinator, error) {
	if cfg.Runner == nil {
		return nil, errors.New("managedagent: CoordinatorConfig.Runner is required")
	}
	if sessionCtx == nil {
		sessionCtx = context.Background()
	}
	cfg.Agent = cmp.Or(strings.TrimSpace(cfg.Agent), DefaultAgent)
	cfg.InitialEnvironmentID = strings.TrimSpace(cfg.InitialEnvironmentID)
	if cfg.JobTimeout <= 0 {
		cfg.JobTimeout = DefaultJobTimeout
	}
	if cfg.MaxAlertBodyRunes <= 0 {
		cfg.MaxAlertBodyRunes = DefaultMaxAlertRunes
	}
	if strings.TrimSpace(cfg.ArtifactURLPrefix) == "" {
		cfg.ArtifactURLPrefix = DefaultArtifactURLPrefix
	}
	if cfg.NonBlocking && strings.TrimSpace(cfg.Scheduling) == "" {
		cfg.Scheduling = string(genai.FunctionResponseSchedulingWhenIdle)
	}
	store := cfg.ArtifactStore
	if store == nil {
		store = NewArtifactStore(cfg.MaxArtifacts)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	baseCtx, baseCancel := context.WithCancel(sessionCtx)
	return &Coordinator{
		baseCtx:       baseCtx,
		baseCancel:    baseCancel,
		cfg:           cfg,
		store:         store,
		logger:        logger,
		environmentID: cfg.InitialEnvironmentID,
		cancelSem:     make(chan struct{}, maxConcurrentRemoteCancels),
	}, nil
}

// BindBridge attaches a live [*livebridge.Bridge] so step progress and artifact
// notifications stream to the browser (and realtime video frames can be injected
// in AsyncDispatch mode).
func (c *Coordinator) BindBridge(b *livebridge.Bridge) {
	c.mu.Lock()
	c.bridge = b
	c.mu.Unlock()
}

// ArtifactStore returns the bounded [ArtifactStore] backing this coordinator.
func (c *Coordinator) ArtifactStore() *ArtifactStore { return c.store }

// Artifact retrieves a stored sandbox artifact by ID.
func (c *Coordinator) Artifact(id string) (Artifact, bool) { return c.store.Get(id) }

// Artifacts returns all retained artifacts in insertion order. Returned
// Artifact.Data slices are read-only views of immutable stored bytes.
func (c *Coordinator) Artifacts() []Artifact { return c.store.List() }

// ArtifactHandler returns an [http.Handler] serving stored sandbox artifacts.
func (c *Coordinator) ArtifactHandler() http.Handler { return c.store.Handler() }

// Status returns a thread-safe snapshot of the coordinator's current session state.
func (c *Coordinator) Status() Status {
	c.mu.Lock()
	st := Status{
		ActiveJob:             c.activeJobID,
		EnvironmentID:         c.environmentID,
		PreviousInteractionID: c.previousInteractionID,
		StepsCompleted:        c.stepsCompleted,
		LatestStep:            c.latestStep,
	}
	c.mu.Unlock()
	st.ArtifactCount = c.store.Len()
	return st
}

// CancelActive aborts any currently running Managed Agent interaction and returns
// its job ID (or "" when idle). Best-effort remote cancellation via
// Runner.Cancel runs asynchronously with a bounded timeout and concurrency cap
// so tool replies, job superseding, and session teardown never stall.
func (c *Coordinator) CancelActive() string {
	c.mu.Lock()
	cancel := c.activeCancel
	intID := c.activeInteractionID
	jobID := c.activeJobID
	c.activeCancel = nil
	c.activeJobID = ""
	c.activeInteractionID = ""
	if jobID != "" {
		c.latestStep = "Cancelled"
	}
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if intID != "" {
		c.dispatchRemoteCancel(intID)
	}
	return jobID
}

func (c *Coordinator) dispatchRemoteCancel(intID string) {
	select {
	case c.cancelSem <- struct{}{}:
		go func() {
			defer func() { <-c.cancelSem }()
			cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(c.baseCtx), defaultRemoteCancelTimeout)
			defer stop()
			if err := c.cfg.Runner.Cancel(cleanupCtx, intID); err != nil {
				c.logger.Debug("cancelling managed agent interaction", "interactionID", intID, "err", err)
			}
		}()
	default:
		c.logger.Debug("dropping remote managed agent cancel: concurrent cancel limit reached", "interactionID", intID)
	}
}

// Close cancels the coordinator context, aborts any in-flight Managed Agent
// interaction, and waits for all tracked goroutines to finish.
func (c *Coordinator) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()

	c.baseCancel()
	c.CancelActive()
	c.wg.Wait()
}

// Registry creates a new [*livebridge.FuncRegistry] and registers the sandbox
// tool suite via [Coordinator.RegisterTools].
func (c *Coordinator) Registry() *livebridge.FuncRegistry {
	reg := livebridge.NewFuncRegistry()
	c.RegisterTools(reg)
	return reg
}

// RegisterTools registers delegate_sandbox_task, get_sandbox_status, and
// cancel_sandbox_task onto reg. When CoordinatorConfig.NonBlocking is true,
// delegate_sandbox_task is registered with Behavior: "NON_BLOCKING" and default
// Scheduling; when AsyncDispatch is false (the default), any downloaded PNG/JPEG
// artifact is attached directly to ToolResponseMeta.Parts via
// genai.NewFunctionResponsePartFromBytes for v0.3.0+ same-turn visual grounding.
func (c *Coordinator) RegisterTools(reg *livebridge.FuncRegistry) {
	if c == nil || reg == nil {
		return
	}

	var behavior, scheduling string
	if c.cfg.NonBlocking {
		behavior = string(genai.BehaviorNonBlocking)
		scheduling = c.cfg.Scheduling
	}

	reg.RegisterWithMeta(livebridge.FuncSpec{
		Behavior:   behavior,
		Scheduling: scheduling,
		Declaration: &genai.FunctionDeclaration{
			Name:        ToolDelegateSandboxTask,
			Description: "Dispatches a coding, data analysis, chart generation, file manipulation, or web research task to the isolated Managed Agent Linux sandbox. Any newly generated PNG/JPEG chart is automatically validated and returned for visual inspection.",
			Parameters: &genai.Schema{
				Type: genai.TypeObject,
				Properties: map[string]*genai.Schema{
					"task": {
						Type:        genai.TypeString,
						Description: "Clear instructions for the Managed Agent.",
					},
					"output_file": {
						Type:        genai.TypeString,
						Description: "Optional preferred relative PNG/JPEG path inside the sandbox (e.g. 'workspace/chart.png'). If omitted, any newly generated PNG/JPEG chart is auto-detected.",
					},
					"fresh_environment": {
						Type:        genai.TypeBoolean,
						Description: "When true, starts a brand-new sandbox environment instead of reusing the current environment_id.",
					},
				},
				Required: []string{"task"},
			},
		},
	}, func(ctx context.Context, args map[string]any) (map[string]any, livebridge.ToolResponseMeta, error) {
		task, _ := args["task"].(string)
		task = strings.TrimSpace(task)
		if task == "" {
			return nil, livebridge.ToolResponseMeta{}, errors.New("task is required")
		}
		outputFile, _ := args["output_file"].(string)
		outputFile = strings.TrimSpace(outputFile)
		if outputFile != "" {
			clean, err := ValidateSandboxPath(outputFile)
			if err != nil {
				return nil, livebridge.ToolResponseMeta{}, err
			}
			outputFile = clean
		}
		fresh, _ := args["fresh_environment"].(bool)

		if c.cfg.AsyncDispatch {
			jobID, envID, err := c.StartAsync(task, outputFile, fresh)
			if err != nil {
				return nil, livebridge.ToolResponseMeta{}, err
			}
			return map[string]any{
				"status":         "running_in_sandbox",
				"job_id":         jobID,
				"agent":          c.cfg.Agent,
				"environment_id": envID,
				"note":           "Briefly tell the user the sandbox task has started; you will receive a background alert and visual frame when it finishes.",
			}, livebridge.ToolResponseMeta{}, nil
		}

		return c.executeInlineToolCall(ctx, task, outputFile, fresh)
	})

	reg.Register(&genai.FunctionDeclaration{
		Name:        ToolGetSandboxStatus,
		Description: "Returns current Managed Agent sandbox job progress, environment_id, previous_interaction_id, and artifact count.",
		Parameters:  &genai.Schema{Type: genai.TypeObject, Properties: map[string]*genai.Schema{}},
	}, func(_ context.Context, _ map[string]any) (map[string]any, error) {
		st := c.Status()
		return map[string]any{
			"active_job":              st.ActiveJob,
			"environment_id":          st.EnvironmentID,
			"previous_interaction_id": st.PreviousInteractionID,
			"steps_completed":         st.StepsCompleted,
			"latest_step":             st.LatestStep,
			"artifact_count":          st.ArtifactCount,
		}, nil
	})

	reg.Register(&genai.FunctionDeclaration{
		Name:        ToolCancelSandboxTask,
		Description: "Cancels the currently running Managed Agent sandbox task.",
		Parameters:  &genai.Schema{Type: genai.TypeObject, Properties: map[string]*genai.Schema{}},
	}, func(_ context.Context, _ map[string]any) (map[string]any, error) {
		cancelled := c.CancelActive()
		if cancelled == "" {
			return map[string]any{"status": "idle", "message": "No active sandbox task."}, nil
		}
		return map[string]any{"status": "cancelled", "job_id": cancelled}, nil
	})
}

// StartAsync launches a Managed Agent task in a tracked background goroutine and
// returns its assigned jobID and starting environmentID immediately.
func (c *Coordinator) StartAsync(task, outputFile string, fresh bool) (string, string, error) {
	task = strings.TrimSpace(task)
	if task == "" {
		return "", "", errors.New("managedagent: task is required")
	}
	if strings.TrimSpace(outputFile) != "" {
		clean, err := ValidateSandboxPath(outputFile)
		if err != nil {
			return "", "", err
		}
		outputFile = clean
	}

	jobID, envID, prevID, jobCtx, cancel, err := c.prepareJob(c.baseCtx, fresh)
	if err != nil {
		return "", "", err
	}

	go func() {
		defer c.wg.Done()
		defer cancel()
		_, _, _ = c.runPreparedJob(jobCtx, jobID, task, envID, prevID, outputFile, true)
	}()
	return jobID, envID, nil
}

func (c *Coordinator) executeInlineToolCall(
	callCtx context.Context,
	task, outputFile string,
	fresh bool,
) (map[string]any, livebridge.ToolResponseMeta, error) {
	mergedCtx, stopLink := linkContexts(callCtx, c.baseCtx)
	defer stopLink()

	jobID, envID, prevID, jobCtx, cancel, err := c.prepareJob(mergedCtx, fresh)
	if err != nil {
		return nil, livebridge.ToolResponseMeta{}, err
	}

	defer c.wg.Done()
	defer cancel()

	res, storedArt, runErr := c.runPreparedJob(jobCtx, jobID, task, envID, prevID, outputFile, false)
	if runErr != nil {
		return nil, livebridge.ToolResponseMeta{}, runErr
	}

	payload := map[string]any{
		"status":         "completed",
		"job_id":         jobID,
		"agent":          c.cfg.Agent,
		"interaction_id": res.InteractionID,
		"environment_id": res.EnvironmentID,
		"output":         res.OutputText,
	}
	var meta livebridge.ToolResponseMeta
	if storedArt.ID != "" {
		artURL := c.artifactURL(storedArt.ID)
		payload["artifact_id"] = storedArt.ID
		payload["artifact_path"] = storedArt.Path
		payload["artifact_mime"] = storedArt.MIMEType
		payload["artifact_url"] = artURL
		if len(storedArt.Data) > 0 && livebridge.RealtimeVideoMIMETypes[storedArt.MIMEType] {
			meta.Parts = []*genai.FunctionResponsePart{
				genai.NewFunctionResponsePartFromBytes(storedArt.Data, storedArt.MIMEType),
			}
		}
	}
	return payload, meta, nil
}

func (c *Coordinator) prepareJob(parentCtx context.Context, fresh bool) (jobID, envID, prevID string, jobCtx context.Context, cancel context.CancelFunc, err error) {
	c.CancelActive()

	c.mu.Lock()
	if c.closed || c.baseCtx.Err() != nil {
		c.mu.Unlock()
		return "", "", "", nil, nil, errors.New("managedagent: coordinator is closed")
	}
	c.wg.Add(1)
	jobID = fmt.Sprintf("ag-%d", c.seq.Add(1))
	jobCtx, cancel = context.WithTimeout(parentCtx, c.cfg.JobTimeout)
	if fresh {
		if c.cfg.PinEnvironment && c.cfg.InitialEnvironmentID != "" {
			c.environmentID = c.cfg.InitialEnvironmentID
		} else {
			c.environmentID = ""
		}
		c.previousInteractionID = ""
	}
	envID = c.environmentID
	prevID = c.previousInteractionID
	c.activeJobID = jobID
	c.activeCancel = cancel
	c.stepsCompleted = 0
	c.latestStep = "Starting Managed Agent sandbox..."
	c.mu.Unlock()

	c.emitBrowserJSON(map[string]any{
		"type":   "sandbox_step",
		"jobId":  jobID,
		"kind":   "queued",
		"detail": "Dispatching task to " + c.cfg.Agent,
	})
	return jobID, envID, prevID, jobCtx, cancel, nil
}

func (c *Coordinator) runPreparedJob(
	jobCtx context.Context,
	jobID, task, envID, prevID, outputFile string,
	sendRealtimeVideo bool,
) (Result, Artifact, error) {
	c.logger.Info("sandbox job started",
		"jobID", jobID,
		"agent", c.cfg.Agent,
		"taskRunes", utf8.RuneCountInString(task),
		"hasEnvironmentID", envID != "",
	)

	res, err := c.cfg.Runner.RunStream(jobCtx, RunRequest{
		Agent:                 c.cfg.Agent,
		Prompt:                task,
		EnvironmentID:         envID,
		Environment:           c.cfg.Environment,
		PreviousInteractionID: prevID,
		OutputFile:            outputFile,
		SystemInstruction:     c.cfg.SystemInstruction,
	}, func(step Step) {
		c.mu.Lock()
		if c.activeJobID != jobID {
			c.mu.Unlock()
			return
		}
		if step.InteractionID != "" {
			c.activeInteractionID = step.InteractionID
		}
		c.stepsCompleted++
		stepNum := c.stepsCompleted
		c.latestStep = step.Summary
		c.mu.Unlock()

		c.emitBrowserJSON(map[string]any{
			"type":          "sandbox_step",
			"jobId":         jobID,
			"interactionId": step.InteractionID,
			"kind":          step.Kind,
			"detail":        step.Summary,
		})

		if c.cfg.Alerts != nil && c.cfg.EmitStepAlerts {
			title := fmt.Sprintf("Sandbox %s step %d (%s)", jobID, stepNum, step.Kind)
			c.publishWrappedAlert(
				fmt.Sprintf("%s-step-%d", jobID, stepNum),
				"sandbox_step",
				title,
				defaultStepAlertInstruction,
				map[string]string{
					"job_id": jobID,
					"kind":   step.Kind,
				},
				step.Summary,
			)
		}
	})

	if jobCtx.Err() != nil {
		c.clearActiveIfMatches(jobID)
		return Result{}, Artifact{}, jobCtx.Err()
	}

	b := c.recordOutcome(jobID, res, err)
	if err != nil {
		c.logger.Warn("sandbox job failed", "jobID", jobID, "err", err)
		c.emitBrowserJSON(map[string]any{
			"type":   "sandbox_step",
			"jobId":  jobID,
			"kind":   "error",
			"detail": err.Error(),
		})
		if c.cfg.Alerts != nil {
			c.publishWrappedAlert(
				jobID,
				"sandbox_error",
				"Sandbox task failed",
				defaultAlertInstruction,
				map[string]string{"job_id": jobID, "status": "error"},
				err.Error(),
			)
		}
		return Result{}, Artifact{}, err
	}

	var stored Artifact
	if len(res.ArtifactBytes) > 0 && livebridge.RealtimeVideoMIMETypes[res.ArtifactMIME] {
		ownerKey := ""
		if _, hasIdentity := auth.IdentityFromContext(c.baseCtx); hasIdentity {
			ownerKey = auth.OwnerKey(c.baseCtx)
		}
		stored = c.store.Put(Artifact{
			JobID:         jobID,
			InteractionID: res.InteractionID,
			EnvironmentID: res.EnvironmentID,
			Path:          res.ArtifactPath,
			MIMEType:      res.ArtifactMIME,
			Data:          res.ArtifactBytes,
			OwnerKey:      ownerKey,
		})
		artURL := c.artifactURL(stored.ID)
		c.emitBrowserJSON(map[string]any{
			"type":          "sandbox_artifact",
			"id":            stored.ID,
			"jobId":         jobID,
			"interactionId": res.InteractionID,
			"environmentId": res.EnvironmentID,
			"path":          stored.Path,
			"mimeType":      stored.MIMEType,
			"url":           artURL,
		})
		if sendRealtimeVideo && b != nil {
			_ = b.SendRealtime(genai.LiveSendRealtimeInputParameters{
				Video: &genai.Blob{MIMEType: stored.MIMEType, Data: stored.Data},
			})
		}
	}

	c.emitBrowserJSON(map[string]any{
		"type":          "sandbox_step",
		"jobId":         jobID,
		"interactionId": res.InteractionID,
		"environmentId": res.EnvironmentID,
		"kind":          "completed",
		"detail":        "Sandbox interaction completed",
		"output":        livebridge.TruncateRunes(res.OutputText, 1200),
	})

	if c.cfg.Alerts != nil {
		fields := map[string]string{
			"job_id":         jobID,
			"environment_id": res.EnvironmentID,
			"interaction_id": res.InteractionID,
		}
		if stored.Path != "" {
			fields["artifact_path"] = stored.Path
		}
		c.publishWrappedAlert(
			jobID,
			"sandbox_completed",
			fmt.Sprintf("Sandbox job %s finished", jobID),
			defaultAlertInstruction,
			fields,
			res.OutputText,
		)
	}

	c.logger.Info("sandbox job completed",
		"jobID", jobID,
		"interactionID", res.InteractionID,
		"environmentID", res.EnvironmentID,
		"outputRunes", utf8.RuneCountInString(res.OutputText),
		"artifactID", stored.ID,
		"artifactBytes", stored.SizeBytes,
	)
	return res, stored, nil
}

func (c *Coordinator) publishWrappedAlert(
	id, alertType, title, instruction string,
	extraFields map[string]string,
	untrustedBody string,
) {
	fields := map[string]string{
		"agent": c.cfg.Agent,
		"event": alertType,
		"title": title,
	}
	for k, v := range extraFields {
		if v != "" {
			fields[k] = v
		}
	}
	wrapped := livebridge.FormatUntrustedAlert(instruction, fields, untrustedBody, c.cfg.MaxAlertBodyRunes)
	c.cfg.Alerts.Publish(livebridge.Alert{
		ID:        id,
		Source:    c.cfg.Agent,
		Type:      alertType,
		Title:     title,
		Text:      wrapped,
		Metadata:  map[string]any{wrappedAlertMetaKey: trustedWrapToken{text: wrapped}},
		CreatedAt: time.Now().UTC(),
	})
}

// FormatAlert is a ready-to-use [livebridge.BridgeConfig.FormatAlert] adapter
// for alerts emitted by [Coordinator]. Alerts wrapped by [Coordinator] carry an
// unexported sentinel in Metadata so they are forwarded without double wrapping,
// while any external or mutated Alert on a shared AlertBus is always wrapped via
// [livebridge.FormatUntrustedAlert].
func FormatAlert(alert livebridge.Alert) (prompt string, browserMsg any) {
	prompt = alert.Text
	tok, ok := alert.Metadata[wrappedAlertMetaKey].(trustedWrapToken)
	if !ok || tok.text != prompt {
		prompt = livebridge.FormatUntrustedAlert(
			defaultAlertInstruction,
			map[string]string{
				"agent": alert.Source,
				"event": alert.Type,
				"title": alert.Title,
			},
			alert.Text,
			DefaultMaxAlertRunes,
		)
	}
	card := map[string]any{
		"type":    "proactive_alert",
		"id":      alert.ID,
		"source":  alert.Source,
		"event":   alert.Type,
		"summary": alert.Title,
	}
	return prompt, card
}

func (c *Coordinator) artifactURL(id string) string {
	prefix := c.cfg.ArtifactURLPrefix
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return prefix + id
}

func (c *Coordinator) clearActiveIfMatches(jobID string) {
	c.mu.Lock()
	if c.activeJobID == jobID {
		c.activeJobID = ""
		c.activeInteractionID = ""
		c.activeCancel = nil
	}
	c.mu.Unlock()
}

func (c *Coordinator) recordOutcome(jobID string, res Result, err error) *livebridge.Bridge {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.activeJobID == jobID {
		c.activeJobID = ""
		c.activeInteractionID = ""
		c.activeCancel = nil
	}
	if err != nil {
		c.latestStep = "Failed"
		return c.bridge
	}
	if res.EnvironmentID != "" {
		c.environmentID = res.EnvironmentID
	}
	if res.InteractionID != "" {
		c.previousInteractionID = res.InteractionID
	}
	c.latestStep = "Completed"
	return c.bridge
}

func (c *Coordinator) emitBrowserJSON(v any) {
	c.mu.Lock()
	b := c.bridge
	c.mu.Unlock()
	if b != nil {
		b.WriteJSON(v)
	}
}

func linkContexts(a, b context.Context) (context.Context, func()) {
	if a == nil {
		a = context.Background()
	}
	if b == nil {
		return a, func() {}
	}
	ctx, cancel := context.WithCancel(a)
	stop := context.AfterFunc(b, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}
