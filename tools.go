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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/genai"
)

// DefaultToolTimeout bounds server-side and page-relayed tool executions.
const DefaultToolTimeout = 2 * time.Minute

// Default validation caps for browser-advertised (WebMCP) page tools.
const (
	DefaultMaxPageTools       = 32
	DefaultMaxToolDescRunes   = 1024
	DefaultMaxToolSchemaBytes = 8 << 10

	maxPageToolScanMultiplier = 4
	defaultMaxPageToolScan    = DefaultMaxPageTools * maxPageToolScanMultiplier
)

func maxPageToolScanLimit(policy PageToolPolicy) int {
	maxTools := policy.MaxTools
	if maxTools <= 0 {
		maxTools = DefaultMaxPageTools
	}
	if maxTools > math.MaxInt/maxPageToolScanMultiplier {
		return math.MaxInt
	}
	return maxTools * maxPageToolScanMultiplier
}

var pageToolNamePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,63}$`)

// PageTool represents a browser-side tool advertisement (e.g. from
// WebmcpToolHost.list() / document.modelContext.getTools()).
type PageTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Behavior    string          `json:"behavior,omitempty"`
}

func parseFunctionBehavior(raw string) genai.Behavior {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	switch strings.ToUpper(trimmed) {
	case string(genai.BehaviorBlocking):
		return genai.BehaviorBlocking
	case string(genai.BehaviorNonBlocking):
		return genai.BehaviorNonBlocking
	default:
		slog.Warn("ignoring unrecognized function behavior", "behavior", TruncateRunes(raw, MaxLoggedValueRunes))
		return ""
	}
}

func parseFunctionResponseScheduling(raw string) genai.FunctionResponseScheduling {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	switch strings.ToUpper(trimmed) {
	case string(genai.FunctionResponseSchedulingWhenIdle):
		return genai.FunctionResponseSchedulingWhenIdle
	case string(genai.FunctionResponseSchedulingInterrupt):
		return genai.FunctionResponseSchedulingInterrupt
	case string(genai.FunctionResponseSchedulingSilent):
		return genai.FunctionResponseSchedulingSilent
	default:
		slog.Warn("ignoring unrecognized function response scheduling", "scheduling", TruncateRunes(raw, MaxLoggedValueRunes))
		return ""
	}
}

// PageToolPolicy bounds and optionally allowlists untrusted browser-advertised
// page tools before converting them into Gemini FunctionDeclarations.
type PageToolPolicy struct {
	// AllowedNames, when non-empty, restricts page tools to exact names in this map.
	AllowedNames        map[string]bool
	MaxTools            int
	MaxDescriptionRunes int
	MaxSchemaBytes      int
}

// DeclarationsFromPageTools validates browser-advertised PageTools (including
// unwrapping Chrome WebMCP stringified inputSchema payloads) and converts valid
// entries into []*genai.FunctionDeclaration. Invalid entries are returned in
// rejected rather than failing the entire session.
func DeclarationsFromPageTools(tools []PageTool, policy PageToolPolicy) (decls []*genai.FunctionDeclaration, rejected []string) {
	maxTools := policy.MaxTools
	if maxTools <= 0 {
		maxTools = DefaultMaxPageTools
	}
	maxDesc := policy.MaxDescriptionRunes
	if maxDesc <= 0 {
		maxDesc = DefaultMaxToolDescRunes
	}
	maxSchema := policy.MaxSchemaBytes
	if maxSchema <= 0 {
		maxSchema = DefaultMaxToolSchemaBytes
	}

	maxScan := maxPageToolScanLimit(policy)
	maxRejected := maxTools
	seen := make(map[string]bool, min(len(tools), maxTools))
	omitted := 0
	addRejected := func(reason string) {
		if len(rejected) < maxRejected {
			rejected = append(rejected, reason)
		} else {
			omitted++
		}
	}

	for i, t := range tools {
		if i >= maxScan || (len(decls) >= maxTools && len(rejected) >= maxRejected) {
			omitted += len(tools) - i
			break
		}
		if len(decls) >= maxTools {
			addRejected(TruncateRunes(t.Name, 64) + ": too many tools")
			continue
		}
		if !pageToolNamePattern.MatchString(t.Name) {
			addRejected(TruncateRunes(t.Name, 64) + ": invalid tool name")
			continue
		}
		if len(policy.AllowedNames) > 0 && !policy.AllowedNames[t.Name] {
			addRejected(t.Name + ": not on allowlist")
			continue
		}
		if seen[t.Name] {
			addRejected(t.Name + ": duplicate")
			continue
		}
		if utf8.RuneCountInString(t.Description) > maxDesc {
			addRejected(fmt.Sprintf("%s: description longer than %d runes", t.Name, maxDesc))
			continue
		}
		t.InputSchema = unwrapJSONSchema(t.InputSchema)
		if len(t.InputSchema) > maxSchema {
			addRejected(fmt.Sprintf("%s: schema larger than %d bytes", t.Name, maxSchema))
			continue
		}

		decl := &genai.FunctionDeclaration{
			Name:        t.Name,
			Description: t.Description,
			Behavior:    parseFunctionBehavior(t.Behavior),
		}
		if trimmed := bytes.TrimSpace(t.InputSchema); len(trimmed) > 0 && string(trimmed) != "null" {
			var schema map[string]any
			if err := json.Unmarshal(trimmed, &schema); err != nil {
				addRejected(t.Name + ": schema is not a JSON object")
				continue
			}
			if typ, _ := schema["type"].(string); typ != "object" {
				addRejected(t.Name + `: schema type must be "object"`)
				continue
			}
			decl.ParametersJsonSchema = schema
		}
		seen[t.Name] = true
		decls = append(decls, decl)
	}
	if omitted == 1 {
		rejected = append(rejected, "... and 1 more tool omitted")
	} else if omitted > 1 {
		rejected = append(rejected, fmt.Sprintf("... and %d more tools omitted", omitted))
	}
	return decls, rejected
}

// ToolFunc executes a server-side Gemini Live function call. Returning an error
// converts it into a structured {"error": ...} FunctionResponse payload rather
// than dropping the session.
type ToolFunc func(ctx context.Context, args map[string]any) (map[string]any, error)

// JSONToolFunc executes a server-side Gemini Live tool using raw JSON
// input/output payloads (for example Genkit Go ai.ToolAction.RunJSONWithTelemetry,
// MCP tool handlers, or typed JSON unmarshalers). Non-object JSON outputs are
// wrapped as {"result": value} so Gemini Live FunctionResponse payloads always
// remain valid JSON objects.
type JSONToolFunc func(ctx context.Context, input json.RawMessage) (json.RawMessage, error)

// JSONToolSpec describes a server-side tool declared with a standard JSON
// Schema map (passed via genai.FunctionDeclaration.ParametersJsonSchema) rather
// than a hand-constructed *genai.Schema tree.
type JSONToolSpec struct {
	Name        string
	Description string
	// InputSchema is a standard JSON Schema object (such as Genkit Go's
	// ToolDefinition.InputSchema or an MCP tool inputSchema). Empty/nil maps
	// default to {"type":"object","properties":{}} and top-level meta-keywords
	// ("$schema", "$id") are stripped automatically.
	InputSchema map[string]any
	// Behavior optionally sets Declaration.Behavior ("BLOCKING" or
	// "NON_BLOCKING", case-insensitive).
	Behavior string
	// Scheduling sets the default FunctionResponse.Scheduling ("WHEN_IDLE",
	// "INTERRUPT", or "SILENT", case-insensitive) applied to non-blocking
	// server responses when ToolRunnerConfig.OmitScheduling is false.
	Scheduling string
}

// Tool transport identifiers carried on ToolCallContext.Transport.
const (
	ToolTransportWebSocket = "websocket"
	ToolTransportWebRTC    = "webrtc"
)

// ToolCallContext carries per-session and per-call correlation metadata on the
// context.Context passed to FuncRegistry tool handlers and middleware.
type ToolCallContext struct {
	// SessionID identifies the live session (equal to InteractionID on WebRTC
	// sessions, or Bridge.SessionID() on WebSocket sessions).
	SessionID string
	// InteractionID is the Gemini Live Interactions API ID on WebRTC sessions
	// (empty on Bidi WebSocket sessions).
	InteractionID string
	// CallID is the model-assigned FunctionCall ID (or WebRTC callId).
	CallID string
	// ToolName is the registered tool name being invoked.
	ToolName string
	// Transport is ToolTransportWebSocket ("websocket") or
	// ToolTransportWebRTC ("webrtc").
	Transport string
}

type toolCallContextKey struct{}

// WithToolCallContext returns a child context carrying meta for downstream
// tool handlers, middleware, and OpenTelemetry span correlation.
func WithToolCallContext(ctx context.Context, meta ToolCallContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, toolCallContextKey{}, meta)
}

// ToolCallContextFrom extracts the ToolCallContext attached by ToolRunner or
// interactions.NewWebRTCHandler.
func ToolCallContextFrom(ctx context.Context) (ToolCallContext, bool) {
	if ctx == nil {
		return ToolCallContext{}, false
	}
	meta, ok := ctx.Value(toolCallContextKey{}).(ToolCallContext)
	return meta, ok
}

// NormalizeJSONSchema returns a deep-copied JSON Schema map ready for
// genai.FunctionDeclaration.ParametersJsonSchema and interactions.BuildTools:
// it strips top-level meta-keywords ("$schema", "$id"), normalizes uppercase
// genai Schema type enums ("OBJECT", "STRING", ...) to lowercase JSON Schema
// types, and ensures empty/object roots have {"type":"object","properties":{}}.
func NormalizeJSONSchema(schema map[string]any) map[string]any {
	out := cloneJSONSchemaMap(schema, true)
	if out == nil {
		out = map[string]any{}
	}
	if typ, _ := out["type"].(string); strings.TrimSpace(typ) == "" {
		out["type"] = "object"
	}
	if typ, _ := out["type"].(string); typ == "object" {
		if _, hasProps := out["properties"]; !hasProps {
			out["properties"] = map[string]any{}
		}
	}
	return out
}

func cloneJSONSchemaMap(in map[string]any, isRoot bool) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if isRoot && (k == "$schema" || k == "$id") {
			continue
		}
		if k == "type" {
			if s, ok := v.(string); ok {
				switch s {
				case "OBJECT", "STRING", "NUMBER", "INTEGER", "BOOLEAN", "ARRAY", "NULL":
					v = strings.ToLower(s)
				}
			}
		}
		out[k] = cloneJSONSchemaValue(v)
	}
	return out
}

func cloneJSONSchemaValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return cloneJSONSchemaMap(val, false)
	case []any:
		cp := make([]any, len(val))
		for i, elem := range val {
			cp[i] = cloneJSONSchemaValue(elem)
		}
		return cp
	default:
		return v
	}
}

// VisualResultDelivery controls how ToolRunner delivers page-relayed tool
// result images when SeeVisualResults is enabled.
type VisualResultDelivery string

const (
	// VisualResultInlineParts (default) embeds decoded PNG/JPEG tool snapshots
	// directly inside FunctionResponse.Parts (genai.NewFunctionResponsePartFromBytes)
	// for atomic same-turn visual grounding on gemini-3.8-live and gemini-4-live.
	VisualResultInlineParts VisualResultDelivery = "inline_parts"
	// VisualResultRealtimeVideo sends the decoded snapshot as a separate
	// SendRealtimeInput({Video}) frame immediately before SendToolResponse
	// (legacy fallback; arrives asynchronously on the video track and is
	// typically unseen until the next turn).
	VisualResultRealtimeVideo VisualResultDelivery = "realtime_video"
)

// ToolResponseMeta carries optional Gemini Live FunctionResponse metadata and
// multimodal inline parts for server-side tool responses.
type ToolResponseMeta struct {
	Scheduling   string // "WHEN_IDLE", "INTERRUPT", "SILENT" (case-insensitive)
	WillContinue *bool
	Parts        []*genai.FunctionResponsePart
}

// ToolFuncWithMeta executes a server-side Gemini Live function call and returns
// optional FunctionResponse metadata alongside the JSON response payload.
type ToolFuncWithMeta func(ctx context.Context, args map[string]any) (map[string]any, ToolResponseMeta, error)

// ToolMiddleware wraps server-side tool execution (for example to start and
// parent OpenTelemetry spans, emit metrics, or enforce per-tool policy) around
// the underlying ToolFuncWithMeta. Middleware registered via FuncRegistry.Use
// runs in FIFO order (first registered is outermost) and receives a context
// already populated with ToolCallContextFrom(ctx).
type ToolMiddleware func(next ToolFuncWithMeta) ToolFuncWithMeta

// FuncSpec describes a server-side Gemini Live tool declaration together with
// optional Behavior and default FunctionResponse.Scheduling.
type FuncSpec struct {
	Declaration *genai.FunctionDeclaration
	// Behavior optionally sets or overrides Declaration.Behavior ("BLOCKING" or
	// "NON_BLOCKING", case-insensitive).
	Behavior string
	// Scheduling sets the default FunctionResponse.Scheduling ("WHEN_IDLE",
	// "INTERRUPT", or "SILENT", case-insensitive) applied to non-blocking
	// server responses when ToolRunnerConfig.OmitScheduling is false.
	Scheduling string
}

// FuncRegistry stores server-side Gemini Live FunctionDeclarations and their
// corresponding Go handlers.
type FuncRegistry struct {
	mu          sync.RWMutex
	order       []string
	funcs       map[string]registeredFunc
	middlewares []ToolMiddleware
}

// NewFuncRegistry creates an empty server-side function registry.
func NewFuncRegistry() *FuncRegistry {
	return &FuncRegistry{funcs: make(map[string]registeredFunc)}
}

// Use appends one or more ToolMiddleware wrappers invoked around every tool
// executed through this registry (first registered runs outermost).
func (r *FuncRegistry) Use(mw ...ToolMiddleware) {
	if r == nil || len(mw) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range mw {
		if m != nil {
			r.middlewares = append(r.middlewares, m)
		}
	}
}

// Register adds or replaces a server-side tool handler.
func (r *FuncRegistry) Register(decl *genai.FunctionDeclaration, fn ToolFunc) {
	r.RegisterSpec(FuncSpec{Declaration: decl}, fn)
}

// RegisterJSON registers a server-side tool backed by a standard JSON Schema
// map (ParametersJsonSchema) and a raw JSON input/output handler. It eliminates
// hand-written JSON-Schema-to-genai.Schema converters when bridging Genkit Go,
// MCP, or other JSON-Schema-native tool frameworks.
func (r *FuncRegistry) RegisterJSON(spec JSONToolSpec, fn JSONToolFunc) {
	if r == nil || strings.TrimSpace(spec.Name) == "" || fn == nil {
		return
	}
	decl := &genai.FunctionDeclaration{
		Name:                 spec.Name,
		Description:          spec.Description,
		ParametersJsonSchema: NormalizeJSONSchema(spec.InputSchema),
	}
	r.RegisterSpec(FuncSpec{
		Declaration: decl,
		Behavior:    spec.Behavior,
		Scheduling:  spec.Scheduling,
	}, func(ctx context.Context, args map[string]any) (map[string]any, error) {
		var rawIn json.RawMessage
		if len(args) == 0 {
			rawIn = json.RawMessage(`{}`)
		} else {
			b, err := json.Marshal(args)
			if err != nil {
				return nil, fmt.Errorf("encoding tool input JSON: %w", err)
			}
			rawIn = b
		}
		rawOut, err := fn(ctx, rawIn)
		if err != nil {
			return nil, err
		}
		trimmed := bytes.TrimSpace(rawOut)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return map[string]any{}, nil
		}
		var decoded any
		if err := json.Unmarshal(trimmed, &decoded); err != nil {
			return nil, fmt.Errorf("decoding tool output JSON: %w", err)
		}
		if obj, ok := decoded.(map[string]any); ok {
			return obj, nil
		}
		return map[string]any{"result": decoded}, nil
	})
}

// RegisterSpec adds or replaces a server-side tool handler configured via spec.
func (r *FuncRegistry) RegisterSpec(spec FuncSpec, fn ToolFunc) {
	if fn == nil {
		return
	}
	r.RegisterWithMeta(spec, func(ctx context.Context, args map[string]any) (map[string]any, ToolResponseMeta, error) {
		res, err := fn(ctx, args)
		return res, ToolResponseMeta{}, err
	})
}

// RegisterWithMeta adds or replaces a server-side tool handler that returns
// per-call FunctionResponse metadata alongside its response map.
func (r *FuncRegistry) RegisterWithMeta(spec FuncSpec, fn ToolFuncWithMeta) {
	if spec.Declaration == nil || spec.Declaration.Name == "" || fn == nil {
		return
	}
	declCopy := *spec.Declaration
	if strings.TrimSpace(spec.Behavior) != "" {
		declCopy.Behavior = parseFunctionBehavior(spec.Behavior)
	} else {
		declCopy.Behavior = parseFunctionBehavior(string(declCopy.Behavior))
	}
	defaultSched := parseFunctionResponseScheduling(spec.Scheduling)

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.funcs[declCopy.Name]; !exists {
		r.order = append(r.order, declCopy.Name)
	}
	r.funcs[declCopy.Name] = registeredFunc{
		decl:              &declCopy,
		defaultScheduling: defaultSched,
		fn:                fn,
	}
}

// Has reports whether name is registered on the server.
func (r *FuncRegistry) Has(name string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.funcs[name]
	return ok
}

// Declarations returns the registered FunctionDeclarations in registration order.
func (r *FuncRegistry) Declarations() []*genai.FunctionDeclaration {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*genai.FunctionDeclaration, 0, len(r.order))
	for _, name := range r.order {
		declCopy := *r.funcs[name].decl
		out = append(out, &declCopy)
	}
	return out
}

// Execute invokes name and normalizes nil/error outputs into a non-nil response
// map suitable for genai.FunctionResponse.
func (r *FuncRegistry) Execute(ctx context.Context, name string, args map[string]any) map[string]any {
	res, _ := r.ExecuteWithMeta(ctx, name, args)
	return res
}

// ExecuteWithMeta invokes name and returns both the normalized response map
// and any FunctionResponse metadata (defaulted from FuncSpec.Scheduling for
// non-blocking tools when not overridden by the handler).
func (r *FuncRegistry) ExecuteWithMeta(ctx context.Context, name string, args map[string]any) (map[string]any, ToolResponseMeta) {
	if r == nil {
		return map[string]any{"status": "unknown_tool", "error": fmt.Sprintf("unrecognized tool %q", name)}, ToolResponseMeta{}
	}
	r.mu.RLock()
	entry, ok := r.funcs[name]
	var middlewares []ToolMiddleware
	if len(r.middlewares) > 0 {
		middlewares = make([]ToolMiddleware, len(r.middlewares))
		copy(middlewares, r.middlewares)
	}
	r.mu.RUnlock()
	if !ok {
		return map[string]any{"status": "unknown_tool", "error": fmt.Sprintf("unrecognized tool %q", name)}, ToolResponseMeta{}
	}
	if meta, hasMeta := ToolCallContextFrom(ctx); !hasMeta || meta.ToolName == "" {
		meta.ToolName = name
		ctx = WithToolCallContext(ctx, meta)
	}
	invoke := entry.fn
	for i := len(middlewares) - 1; i >= 0; i-- {
		invoke = middlewares[i](invoke)
	}
	res, meta, err := invoke(ctx, args)
	if err != nil {
		res = map[string]any{"error": err.Error()}
	} else if res == nil {
		res = map[string]any{}
	}
	if strings.TrimSpace(meta.Scheduling) == "" && entry.defaultScheduling != "" && entry.decl.Behavior != genai.BehaviorBlocking {
		meta.Scheduling = string(entry.defaultScheduling)
	}
	return res, meta
}

func mergeFuncRegistries(base, overlay *FuncRegistry) *FuncRegistry {
	if base == nil {
		return overlay
	}
	if overlay == nil {
		return base
	}
	merged := NewFuncRegistry()
	copyRegistryEntries(merged, base)
	copyRegistryEntries(merged, overlay)
	return merged
}

func copyRegistryEntries(dst, src *FuncRegistry) {
	if dst == nil || src == nil {
		return
	}
	src.mu.RLock()
	order := make([]string, len(src.order))
	copy(order, src.order)
	entries := make(map[string]registeredFunc, len(src.funcs))
	for k, v := range src.funcs {
		declCopy := *v.decl
		v.decl = &declCopy
		entries[k] = v
	}
	var mws []ToolMiddleware
	if len(src.middlewares) > 0 {
		mws = make([]ToolMiddleware, len(src.middlewares))
		copy(mws, src.middlewares)
	}
	src.mu.RUnlock()

	dst.mu.Lock()
	defer dst.mu.Unlock()
	for _, name := range order {
		if _, exists := dst.funcs[name]; !exists {
			dst.order = append(dst.order, name)
		}
		dst.funcs[name] = entries[name]
	}
	dst.middlewares = append(dst.middlewares, mws...)
}

func mergeFunctionDeclarations(base, overlay []*genai.FunctionDeclaration) []*genai.FunctionDeclaration {
	if len(overlay) == 0 {
		return base
	}
	if len(base) == 0 {
		out := make([]*genai.FunctionDeclaration, len(overlay))
		copy(out, overlay)
		return out
	}
	out := make([]*genai.FunctionDeclaration, len(base))
	index := make(map[string]int, len(base))
	for i, d := range base {
		out[i] = d
		if d != nil && d.Name != "" {
			index[d.Name] = i
		}
	}
	for _, d := range overlay {
		if d == nil {
			continue
		}
		if d.Name != "" {
			if idx, exists := index[d.Name]; exists {
				out[idx] = d
				continue
			}
			index[d.Name] = len(out)
		}
		out = append(out, d)
	}
	return out
}

// ToolRunnerConfig configures asynchronous server-side and page-relayed tool
// execution for a Live session.
type ToolRunnerConfig struct {
	// Registry holds server-side Go tools. Optional when AllowPageRelay is true.
	Registry *FuncRegistry
	// AllowPageRelay forwards unregistered FunctionCalls to the browser over
	// WebSocket (e.g. WebMCP page tools) and awaits a tool_response/tool_result.
	AllowPageRelay bool
	// Timeout bounds each server-side or page-relayed tool call. Defaults to 2m.
	Timeout time.Duration
	// SeeVisualResults forwards any PNG/JPEG data URL returned by a page tool
	// upstream so the model can inspect visual outputs. By default
	// (VisualResultInlineParts), the image is embedded inside
	// FunctionResponse.Parts for same-turn grounding; set VisualResultDelivery
	// to VisualResultRealtimeVideo to use the legacy SendRealtimeInput({Video})
	// fallback.
	SeeVisualResults bool
	// VisualResultDelivery selects how SeeVisualResults delivers decoded PNG/JPEG
	// snapshots. Empty defaults to VisualResultInlineParts.
	VisualResultDelivery VisualResultDelivery
	// EmitTiming sends a {"type": "tool_timing", ...} message after page tools complete.
	EmitTiming bool
	// ServerToolEventType overrides the JSON "type" sent to the browser when a
	// server-side tool completes (defaults to "tool_call").
	ServerToolEventType string
	// CancelEventType overrides the JSON "type" sent to the browser when tool
	// calls are cancelled (defaults to "tool_call_cancellation").
	CancelEventType string
	// OmitScheduling omits FunctionResponse.Scheduling on both server-side and
	// page-relayed tool responses even when a tool or page specifies one (e.g.
	// required for gemini-4-live deep-thinking modes to avoid upstream 1007 errors).
	OmitScheduling bool
	// Logger overrides the logger used for privacy-safe tool completion and
	// timeout logs (when nil, Bridge attaches its session logger or falls back
	// to slog.Default()).
	Logger *slog.Logger
}

// PageCallOptions configures optional Gemini Live FunctionResponse metadata and
// multimodal parts for a browser-relayed page tool result.
type PageCallOptions struct {
	Scheduling   string // "WHEN_IDLE", "INTERRUPT", "SILENT" (case-insensitive)
	WillContinue *bool
	Parts        []*genai.FunctionResponsePart
}

// ToolRunner dispatches FunctionCalls off the Live Receive() goroutine, tracks
// in-flight server and browser calls by ID, handles ToolCallCancellation on
// barge-in, and cleans up timers and goroutines on session shutdown.
type ToolRunner struct {
	cfg ToolRunnerConfig

	mu               sync.Mutex
	activeServer     map[string]context.CancelFunc
	pendingPage      map[string]*pendingPageCall
	nextPageSeq      uint64
	seeVisualResults bool
	closed           bool
	logger           *slog.Logger
	sessionID        string
	onTimeout        func()

	wg sync.WaitGroup
}

// NewToolRunner constructs a ToolRunner from cfg.
func NewToolRunner(cfg ToolRunnerConfig) *ToolRunner {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultToolTimeout
	}
	if cfg.ServerToolEventType == "" {
		cfg.ServerToolEventType = "tool_call"
	}
	if cfg.CancelEventType == "" {
		cfg.CancelEventType = "tool_call_cancellation"
	}
	if cfg.VisualResultDelivery == "" {
		cfg.VisualResultDelivery = VisualResultInlineParts
	}
	return &ToolRunner{
		cfg:              cfg,
		activeServer:     make(map[string]context.CancelFunc),
		pendingPage:      make(map[string]*pendingPageCall),
		seeVisualResults: cfg.SeeVisualResults,
		logger:           cfg.Logger,
	}
}

func (tr *ToolRunner) attachBridgeTelemetry(logger *slog.Logger, sessionID string, onTimeout func()) {
	if tr == nil {
		return
	}
	tr.mu.Lock()
	if tr.logger == nil && logger != nil {
		tr.logger = logger
	}
	if tr.sessionID == "" && sessionID != "" {
		tr.sessionID = sessionID
	}
	if onTimeout != nil {
		tr.onTimeout = onTimeout
	}
	tr.mu.Unlock()
}

func (tr *ToolRunner) getSessionID() string {
	tr.mu.Lock()
	id := tr.sessionID
	tr.mu.Unlock()
	return id
}

func (tr *ToolRunner) log() *slog.Logger {
	tr.mu.Lock()
	logger := tr.logger
	tr.mu.Unlock()
	if logger == nil {
		return slog.Default()
	}
	return logger
}

func (tr *ToolRunner) notifyTimeout() {
	tr.mu.Lock()
	fn := tr.onTimeout
	tr.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// SetSeeVisualResults toggles whether page-relayed tool image snapshots are
// forwarded upstream (inline in FunctionResponse.Parts by default, or as
// realtime Video frames when VisualResultDelivery is VisualResultRealtimeVideo).
func (tr *ToolRunner) SetSeeVisualResults(enabled bool) {
	tr.mu.Lock()
	tr.seeVisualResults = enabled
	tr.mu.Unlock()
}

// Dispatch handles a LiveServerToolCall without blocking the caller's Receive() loop.
func (tr *ToolRunner) Dispatch(
	sessionCtx context.Context,
	toolCall *genai.LiveServerToolCall,
	writeJSON func(any),
	sendRealtime func(genai.LiveSendRealtimeInputParameters) error,
	sendResponses func([]*genai.FunctionResponse) error,
	onSendErr func(what string, err error),
) {
	if tr == nil || toolCall == nil {
		return
	}
	for _, call := range toolCall.FunctionCalls {
		if call == nil {
			continue
		}
		if tr.cfg.AllowPageRelay && (tr.cfg.Registry == nil || !tr.cfg.Registry.Has(call.Name)) {
			tr.dispatchPageCall(call, writeJSON, sendResponses, onSendErr)
			continue
		}
		tr.dispatchServerCall(sessionCtx, call, writeJSON, sendResponses, onSendErr)
	}
}

// CompletePageCall processes a browser tool_response / tool_result frame for
// an active page-relayed call. It returns false without sending anything
// upstream when AllowPageRelay is disabled or id does not match a pending page
// call. When SeeVisualResults is enabled and imageDataURL holds a PNG/JPEG
// data URL, the decoded image is attached inline to FunctionResponse.Parts by
// default (same-turn visual grounding), or injected via
// sendRealtime({Video: ...}) before sendResponses when VisualResultDelivery is
// VisualResultRealtimeVideo.
func (tr *ToolRunner) CompletePageCall(
	id, fallbackName string,
	result map[string]any,
	imageDataURL string,
	execMs int64,
	writeJSON func(any),
	sendRealtime func(genai.LiveSendRealtimeInputParameters) error,
	sendResponses func([]*genai.FunctionResponse) error,
	onSendErr func(what string, err error),
) bool {
	return tr.CompletePageCallWithOptions(
		id, fallbackName, result, imageDataURL, execMs,
		writeJSON, sendRealtime, sendResponses, onSendErr,
		PageCallOptions{},
	)
}

// CompletePageCallWithOptions processes a browser tool_response / tool_result
// frame with optional FunctionResponse Scheduling and WillContinue generator
// semantics. When opts.WillContinue is true, the pending page call remains
// active for subsequent streamed responses until a call arrives with
// WillContinue nil or false (or the call is cancelled/timed out).
func (tr *ToolRunner) CompletePageCallWithOptions(
	id, fallbackName string,
	result map[string]any,
	imageDataURL string,
	execMs int64,
	writeJSON func(any),
	sendRealtime func(genai.LiveSendRealtimeInputParameters) error,
	sendResponses func([]*genai.FunctionResponse) error,
	onSendErr func(what string, err error),
	opts PageCallOptions,
) bool {
	if tr == nil || !tr.cfg.AllowPageRelay {
		return false
	}
	willContinue := opts.WillContinue != nil && *opts.WillContinue
	name, started, ok := tr.resolvePendingPage(id, fallbackName, willContinue, writeJSON, sendResponses, onSendErr)
	if !ok {
		return false
	}
	roundTripMs := time.Since(started).Milliseconds()
	if result == nil {
		result = map[string]any{}
	}

	tr.mu.Lock()
	see := tr.seeVisualResults
	tr.mu.Unlock()

	resp := &genai.FunctionResponse{
		ID:       id,
		Name:     name,
		Response: result,
	}
	if len(opts.Parts) > 0 {
		resp.Parts = append(resp.Parts, opts.Parts...)
	}

	if see && imageDataURL != "" {
		if mimeType, data, err := ParseImageDataURL(imageDataURL, RealtimeVideoMIMETypes); err == nil {
			if tr.cfg.VisualResultDelivery == VisualResultRealtimeVideo {
				if sendRealtime != nil {
					if err := sendRealtime(genai.LiveSendRealtimeInputParameters{
						Video: &genai.Blob{MIMEType: mimeType, Data: data},
					}); err != nil {
						if onSendErr != nil {
							onSendErr("tool result image", err)
						}
						return true
					}
				}
			} else {
				resp.Parts = append(resp.Parts, genai.NewFunctionResponsePartFromBytes(data, mimeType))
			}
		}
	}

	if !tr.cfg.OmitScheduling {
		resp.Scheduling = parseFunctionResponseScheduling(opts.Scheduling)
	}
	if opts.WillContinue != nil {
		wc := *opts.WillContinue
		resp.WillContinue = &wc
	}

	if err := sendResponses([]*genai.FunctionResponse{resp}); err != nil {
		if onSendErr != nil {
			onSendErr("tool response", err)
		}
		return true
	}

	if !willContinue {
		loggedExecMs := execMs
		if loggedExecMs <= 0 {
			loggedExecMs = roundTripMs
		}
		_, hasErr := result["error"]
		tr.log().Info("tool call completed",
			"tool", TruncateRunes(name, MaxLoggedValueRunes),
			"execMs", loggedExecMs,
			"ok", !hasErr,
		)
	}
	if !willContinue && tr.cfg.EmitTiming && writeJSON != nil {
		writeJSON(map[string]any{
			"type":        "tool_timing",
			"id":          id,
			"name":        name,
			"roundTripMs": roundTripMs,
			"execMs":      execMs,
		})
	}
	return true
}

// Cancel aborts in-flight server-side or page-relayed tool calls matching ids
// and notifies the browser.
func (tr *ToolRunner) Cancel(ids []string, writeJSON func(any)) {
	if tr == nil || len(ids) == 0 {
		return
	}
	var cancelledPageIDs []string

	tr.mu.Lock()
	for _, id := range ids {
		if cancel, ok := tr.activeServer[id]; ok {
			delete(tr.activeServer, id)
			cancel()
		}
		if p, ok := tr.pendingPage[id]; ok {
			p.timer.Stop()
			delete(tr.pendingPage, id)
			cancelledPageIDs = append(cancelledPageIDs, id)
		}
	}
	tr.mu.Unlock()

	if writeJSON == nil {
		return
	}
	if tr.cfg.AllowPageRelay {
		if len(cancelledPageIDs) > 0 {
			writeJSON(map[string]any{
				"type":   tr.cfg.CancelEventType,
				"ids":    cancelledPageIDs,
				"reason": "model",
			})
		}
		return
	}
	writeJSON(map[string]any{
		"type": tr.cfg.CancelEventType,
		"ids":  ids,
	})
}

// CancelAll aborts all active server-side tool contexts and stops all pending
// page-tool timers without waiting for goroutines (safe to call inside Shutdown).
func (tr *ToolRunner) CancelAll() {
	if tr == nil {
		return
	}
	tr.mu.Lock()
	tr.closed = true
	for id, cancel := range tr.activeServer {
		delete(tr.activeServer, id)
		cancel()
	}
	for id, p := range tr.pendingPage {
		p.timer.Stop()
		delete(tr.pendingPage, id)
	}
	tr.mu.Unlock()
}

// Close cancels all active server-side tool contexts, stops pending page-tool
// timers, and waits for server-side tool goroutines to return.
func (tr *ToolRunner) Close() {
	if tr == nil {
		return
	}
	tr.CancelAll()
	tr.wg.Wait()
}

type registeredFunc struct {
	decl              *genai.FunctionDeclaration
	defaultScheduling genai.FunctionResponseScheduling
	fn                ToolFuncWithMeta
}

type pendingPageCall struct {
	name    string
	started time.Time
	seq     uint64
	timer   *time.Timer
}

func unwrapJSONSchema(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return raw
	}
	var inner string
	if err := json.Unmarshal(trimmed, &inner); err != nil {
		return raw
	}
	return json.RawMessage(inner)
}

func (tr *ToolRunner) dispatchServerCall(
	sessionCtx context.Context,
	call *genai.FunctionCall,
	writeJSON func(any),
	sendResponses func([]*genai.FunctionResponse) error,
	onSendErr func(what string, err error),
) {
	callCtx, cancel := context.WithTimeout(sessionCtx, tr.cfg.Timeout)
	callCtx = WithToolCallContext(callCtx, ToolCallContext{
		SessionID: tr.getSessionID(),
		CallID:    call.ID,
		ToolName:  call.Name,
		Transport: ToolTransportWebSocket,
	})

	tr.mu.Lock()
	if tr.closed {
		tr.mu.Unlock()
		cancel()
		return
	}
	if call.ID != "" {
		if prev, ok := tr.activeServer[call.ID]; ok {
			prev()
		}
		tr.activeServer[call.ID] = cancel
	}
	tr.wg.Add(1)
	tr.mu.Unlock()

	go func(c *genai.FunctionCall) {
		defer tr.wg.Done()
		defer cancel()

		started := time.Now()
		result, meta := tr.cfg.Registry.ExecuteWithMeta(callCtx, c.Name, c.Args)
		execMs := time.Since(started).Milliseconds()
		timedOut := errors.Is(callCtx.Err(), context.DeadlineExceeded)
		if timedOut {
			tr.notifyTimeout()
		}

		tr.mu.Lock()
		_, stillActive := tr.activeServer[c.ID]
		if c.ID != "" {
			delete(tr.activeServer, c.ID)
		}
		closed := tr.closed
		tr.mu.Unlock()

		if closed || (c.ID != "" && !stillActive) || sessionCtx.Err() != nil {
			return
		}

		_, hasErr := result["error"]
		tr.log().Info("tool call completed",
			"tool", TruncateRunes(c.Name, MaxLoggedValueRunes),
			"execMs", execMs,
			"ok", !hasErr && !timedOut,
		)

		writeJSON(map[string]any{
			"type":   tr.cfg.ServerToolEventType,
			"id":     c.ID,
			"name":   c.Name,
			"args":   c.Args,
			"result": result,
		})
		resp := &genai.FunctionResponse{
			ID:       c.ID,
			Name:     c.Name,
			Response: result,
		}
		if len(meta.Parts) > 0 {
			resp.Parts = append(resp.Parts, meta.Parts...)
		}
		if !tr.cfg.OmitScheduling {
			resp.Scheduling = parseFunctionResponseScheduling(meta.Scheduling)
		}
		if meta.WillContinue != nil {
			wc := *meta.WillContinue
			resp.WillContinue = &wc
		}
		if err := sendResponses([]*genai.FunctionResponse{resp}); err != nil && onSendErr != nil {
			onSendErr("tool response", err)
		}
	}(call)
}

func (tr *ToolRunner) dispatchPageCall(
	call *genai.FunctionCall,
	writeJSON func(any),
	sendResponses func([]*genai.FunctionResponse) error,
	onSendErr func(what string, err error),
) {
	id, name := call.ID, call.Name

	tr.mu.Lock()
	if tr.closed {
		tr.mu.Unlock()
		return
	}
	if prev := tr.pendingPage[id]; prev != nil {
		prev.timer.Stop()
	}
	tr.nextPageSeq++
	seq := tr.nextPageSeq
	tr.pendingPage[id] = &pendingPageCall{
		name:    name,
		started: time.Now(),
		seq:     seq,
		timer:   tr.newPageTimeoutTimer(id, name, seq, writeJSON, sendResponses, onSendErr),
	}
	tr.mu.Unlock()

	writeJSON(map[string]any{
		"type": "tool_call",
		"id":   id,
		"name": name,
		"args": call.Args,
	})
}

func (tr *ToolRunner) newPageTimeoutTimer(
	id, name string,
	seq uint64,
	writeJSON func(any),
	sendResponses func([]*genai.FunctionResponse) error,
	onSendErr func(what string, err error),
) *time.Timer {
	return time.AfterFunc(tr.cfg.Timeout, func() {
		if tr.takePendingPageSeq(id, seq) != nil {
			tr.notifyTimeout()
			tr.log().Warn("page tool call timed out", "name", TruncateRunes(name, MaxLoggedValueRunes))
			if writeJSON != nil {
				writeJSON(map[string]any{
					"type":   tr.cfg.CancelEventType,
					"ids":    []string{id},
					"reason": "timeout",
				})
			}
			errResp := []*genai.FunctionResponse{{
				ID:       id,
				Name:     name,
				Response: map[string]any{"error": "the page did not answer in time"},
			}}
			if err := sendResponses(errResp); err != nil && onSendErr != nil {
				onSendErr("tool timeout response", err)
			}
		}
	})
}

func (tr *ToolRunner) resolvePendingPage(
	id, fallbackName string,
	willContinue bool,
	writeJSON func(any),
	sendResponses func([]*genai.FunctionResponse) error,
	onSendErr func(what string, err error),
) (name string, started time.Time, ok bool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()

	p := tr.pendingPage[id]
	if p == nil {
		return "", time.Time{}, false
	}
	name = p.name
	if name == "" {
		name = fallbackName
	}
	if name == "" {
		p.timer.Stop()
		delete(tr.pendingPage, id)
		return "", time.Time{}, false
	}
	started = p.started
	p.timer.Stop()
	if willContinue {
		tr.nextPageSeq++
		seq := tr.nextPageSeq
		p.seq = seq
		p.timer = tr.newPageTimeoutTimer(id, name, seq, writeJSON, sendResponses, onSendErr)
		return name, started, true
	}
	delete(tr.pendingPage, id)
	return name, started, true
}

func (tr *ToolRunner) takePendingPageSeq(id string, seq uint64) *pendingPageCall {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	p := tr.pendingPage[id]
	if p != nil && p.seq == seq {
		p.timer.Stop()
		delete(tr.pendingPage, id)
		return p
	}
	return nil
}
