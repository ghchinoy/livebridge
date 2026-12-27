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
	"maps"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"
)

// SessionHooks holds per-session resources, tools, alerts, bridge callbacks,
// and teardown logic returned by FixedHandlerConfig.SessionSetup or
// DynamicHandlerConfig.SessionSetup.
type SessionHooks struct {
	// Registry supplies per-session server-side tools. When both a handler-level
	// Registry and SessionHooks.Registry are configured, they are merged into a
	// per-session registry (with SessionHooks.Registry taking precedence on name
	// collisions) and the combined declarations are attached to SessionSpec
	// before BuildConnectConfig runs.
	Registry *FuncRegistry

	// Tools optionally overrides the per-session ToolRunner constructed from
	// Registry and handler config.
	Tools *ToolRunner

	// ToolTimeout optionally overrides the handler-level ToolTimeout for this
	// session when constructing a ToolRunner.
	ToolTimeout time.Duration

	// AlertBus and FormatAlert optionally attach a per-session AlertBus
	// (isolated from other concurrent sessions) to BridgeConfig. When AlertBus
	// is non-nil and FormatAlert is nil, the handler-level FormatAlert is used
	// as a fallback.
	AlertBus    *AlertBus
	FormatAlert func(Alert) (prompt string, browserMsg any)

	// OnBridge is invoked immediately after NewBridge constructs the session's
	// Bridge and before bridge.Run() starts.
	OnBridge func(b *Bridge)

	// OnSetupComplete is invoked when upstream SetupComplete arrives for this
	// session. When the handler-level BridgeConfig.OnSetupComplete is also set,
	// both callbacks run (handler-level first, then per-session).
	OnSetupComplete func(b *Bridge)

	// OnSessionEnd is invoked once during Bridge.Shutdown with the session's
	// privacy-safe SessionStats summary. When the handler-level
	// BridgeConfig.OnSessionEnd is also set, both callbacks run (handler-level
	// first, then per-session).
	OnSessionEnd func(stats SessionStats)

	// Close releases per-session resources (for example, Coordinator.Close).
	// Guaranteed to run via defer on every exit path after SessionSetup
	// succeeds, including BuildConnectConfig errors, Connector.Connect errors,
	// and normal bridge.Run() exits (after bridge.Shutdown completes).
	Close func()
}

// FixedHandlerConfig configures an http.Handler that dials Gemini Live
// immediately on WebSocket upgrade without waiting for a client setup JSON frame.
type FixedHandlerConfig struct {
	Connector    Connector
	Spec         SessionSpec
	OriginPolicy *OriginPolicy

	// SpecFromRequest optionally customizes Spec per HTTP request (for example,
	// reading ?model= or ?avatar= query parameters). Returning an error closes
	// the WebSocket with 1007 before dialing.
	SpecFromRequest func(r *http.Request, base SessionSpec) (SessionSpec, error)

	// SessionSetup optionally constructs per-session tools, isolated alerts,
	// bridge callbacks, and teardown hooks. It runs after SpecFromRequest and
	// before BuildConnectConfig and Connector.Connect so per-session tool
	// declarations are registered before dialing Gemini Live. Returning an error
	// closes the WebSocket with 1007 before dialing.
	SessionSetup func(ctx context.Context, r *http.Request, spec SessionSpec) (SessionHooks, error)

	// Registry optionally supplies server-side tools; each session automatically
	// receives Registry.Declarations() and a per-session ToolRunner unless
	// NewTools or SessionHooks.Tools overrides it.
	Registry    *FuncRegistry
	ToolTimeout time.Duration
	NewTools    func(r *http.Request, spec SessionSpec) *ToolRunner

	AlertBus    *AlertBus
	FormatAlert func(Alert) (prompt string, browserMsg any)

	// Bridge provides template settings (AudioDelivery, Timings, EmitTurnComplete,
	// OnSetupComplete, OnCustomClientMessage, Logger). Mode, Model, Location,
	// GreetingPrompt, Tools, and Alerts are populated automatically when unset.
	Bridge             BridgeConfig
	DisableSessionInfo bool
}

// NewFixedHandler returns an http.Handler implementing a fixed-persona Gemini
// Live WebSocket endpoint.
func NewFixedHandler(cfg FixedHandlerConfig) http.Handler {
	origins := cfg.OriginPolicy
	if origins == nil {
		origins = NewOriginPolicyFromEnv()
	}
	upgrader := origins.Upgrader()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawConn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			slog.Warn("upgrading WebSocket", "err", err)
			return
		}
		ws := NewSafeConn(rawConn)
		defer func() { _ = ws.Close() }()
		ws.SetReadLimit(MaxClientMessageBytes)

		spec := cfg.Spec
		if cfg.SpecFromRequest != nil {
			spec, err = cfg.SpecFromRequest(r, spec)
			if err != nil {
				slog.Warn("invalid session request", "err", err)
				ws.WriteCloseAndDrain(websocket.CloseInvalidFramePayloadData, sanitizeCloseReason(err.Error(), "Invalid session config"))
				return
			}
		}
		if spec.Backend == genai.BackendUnspecified {
			if br, ok := cfg.Connector.(BackendReporter); ok {
				spec.Backend = br.Backend()
			}
		}
		if spec.Mode == "" {
			spec.Mode = ModeAudio
		}
		if spec.Model == "" {
			spec.Model = DefaultModelFromEnvForBackend(spec.Backend)
		}
		if spec.Location == "" {
			spec.Location = DefaultLocation
		}
		if cfg.Registry != nil && len(spec.ServerDeclarations) == 0 {
			spec.ServerDeclarations = cfg.Registry.Declarations()
		}

		logger := cfg.Bridge.Logger
		if logger == nil {
			logger = slog.Default()
		}

		logger = logger.With("mode", spec.Mode, "model", spec.Model, "location", spec.Location)

		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()

		var hooks SessionHooks
		if cfg.SessionSetup != nil {
			hooks, err = cfg.SessionSetup(ctx, r, spec)
			if err != nil {
				logger.Warn("setting up session hooks", "err", err)
				ws.WriteCloseAndDrain(websocket.CloseInvalidFramePayloadData, sanitizeCloseReason(err.Error(), "Invalid session config"))
				return
			}
			if hooks.Close != nil {
				defer hooks.Close()
			}
			if hooks.Registry != nil {
				spec.ServerDeclarations = mergeFunctionDeclarations(spec.ServerDeclarations, hooks.Registry.Declarations())
			}
		}

		liveCfg, err := BuildConnectConfig(spec)
		if err != nil {
			logger.Warn("invalid session config", "err", err)
			ws.WriteCloseAndDrain(websocket.CloseInvalidFramePayloadData, sanitizeCloseReason(err.Error(), "Invalid session config"))
			return
		}
		if voice := resolvedVoiceName(liveCfg); voice != "" {
			logger = logger.With("voice", voice)
		}

		upstream, err := cfg.Connector.Connect(ctx, spec.Model, spec.Location, liveCfg)
		if err != nil {
			logger.Error("connecting to Gemini Live", "err", err)
			code, reason := ClassifyConnectError(err)
			ws.WriteCloseAndDrain(code, reason)
			return
		}
		handedOff := false
		defer func() {
			if !handedOff {
				_ = upstream.Close()
			}
		}()

		toolRunner := buildFixedToolRunner(cfg, hooks, r, spec)
		bCfg := populateBridgeConfig(cfg.Bridge, spec, !cfg.DisableSessionInfo, toolRunner, logger)
		bCfg.AllowClientSystemInstructionUpdate = false
		bCfg.AllowClientToolUpdate = false
		if hooks.OnSetupComplete != nil {
			bCfg.OnSetupComplete = chainBridgeCallbacks(bCfg.OnSetupComplete, hooks.OnSetupComplete)
		}
		if hooks.OnSessionEnd != nil {
			bCfg.OnSessionEnd = chainSessionEndCallbacks(bCfg.OnSessionEnd, hooks.OnSessionEnd)
		}
		alertBus, formatAlert := resolveAlertConfig(cfg.AlertBus, cfg.FormatAlert, hooks)
		if alertBus != nil && formatAlert != nil {
			alerts, unsub := alertBus.Subscribe()
			defer unsub()
			bCfg.Alerts = alerts
			bCfg.FormatAlert = formatAlert
		}

		bridge := NewBridge(ctx, ws, upstream, bCfg)
		handedOff = true
		defer bridge.Shutdown(0, "")
		if hooks.OnBridge != nil {
			hooks.OnBridge(bridge)
		}
		bridge.Run()
	})
}

// DefaultInitialConfigTimeout bounds how long NewDynamicHandler waits for the
// browser's initial SessionSpec JSON frame after WebSocket upgrade. Matches
// NewHTTPServer's ReadHeaderTimeout.
const DefaultInitialConfigTimeout = 10 * time.Second

// DynamicHandlerConfig configures an http.Handler that reads a 16 MiB initial
// SessionSpec JSON frame from the browser on connect, merges permitted fields
// onto server Defaults according to ClientOverridePolicy (safe default-deny)
// with model/location allowlist checks, tightens the WebSocket read limit to
// 8 MiB, and bridges the session.
type DynamicHandlerConfig struct {
	Connector            Connector
	Defaults             SessionSpec
	AllowedModels        []string
	AllowedLocations     []string
	OriginPolicy         *OriginPolicy
	ClientOverridePolicy ClientOverridePolicy

	// InitialConfigTimeout bounds how long the handler waits for the initial
	// SessionSpec JSON frame after WebSocket upgrade before closing the
	// connection. Non-positive values default to DefaultInitialConfigTimeout.
	InitialConfigTimeout time.Duration

	// TransformSpec optionally inspects or adjusts the merged SessionSpec before
	// BuildConnectConfig runs. Returning an error closes with 1007.
	TransformSpec func(r *http.Request, merged SessionSpec) (SessionSpec, error)

	// SessionSetup optionally constructs per-session tools, isolated alerts,
	// bridge callbacks, and teardown hooks. It runs after TransformSpec and
	// before BuildConnectConfig and Connector.Connect so per-session tool
	// declarations are registered before dialing Gemini Live. Returning an error
	// closes the WebSocket with 1007 before dialing.
	SessionSetup func(ctx context.Context, r *http.Request, spec SessionSpec) (SessionHooks, error)

	// Registry optionally supplies server-side tools.
	Registry *FuncRegistry
	// AllowPageTools enables browser-advertised WebMCP page tools from the
	// initial setup payload ("tools": [...]) and relays calls over WebSocket.
	AllowPageTools       bool
	PageToolPolicy       PageToolPolicy
	ToolTimeout          time.Duration
	SeeVisualResults     bool
	VisualResultDelivery VisualResultDelivery
	EmitToolTiming       bool
	NewTools             func(r *http.Request, spec SessionSpec) *ToolRunner

	AlertBus    *AlertBus
	FormatAlert func(Alert) (prompt string, browserMsg any)

	Bridge             BridgeConfig
	DisableSessionInfo bool
}

// NewDynamicHandler returns an http.Handler implementing a dynamic-setup Gemini
// Live WebSocket endpoint.
func NewDynamicHandler(cfg DynamicHandlerConfig) http.Handler {
	origins := cfg.OriginPolicy
	if origins == nil {
		origins = NewOriginPolicyFromEnv()
	}
	upgrader := origins.Upgrader()
	initialTimeout := resolveInitialConfigTimeout(cfg.InitialConfigTimeout)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawConn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			slog.Warn("upgrading WebSocket", "err", err)
			return
		}
		ws := NewSafeConn(rawConn)
		defer func() { _ = ws.Close() }()

		ws.SetReadLimit(MaxInitialConfigBytes)
		_ = ws.Conn().SetReadDeadline(time.Now().Add(initialTimeout))
		var clientSpec SessionSpec
		if err := ws.ReadJSON(&clientSpec); err != nil {
			slog.Warn("reading initial session config", "err", err)
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				ws.WriteCloseAndDrain(websocket.ClosePolicyViolation, "Initial session config timeout")
			} else {
				ws.WriteCloseAndDrain(websocket.CloseInvalidFramePayloadData, "Invalid session config")
			}
			return
		}
		_ = ws.Conn().SetReadDeadline(time.Time{})
		ws.SetReadLimit(MaxClientMessageBytes)

		logger := cfg.Bridge.Logger
		if logger == nil {
			logger = slog.Default()
		}

		defaults := cfg.Defaults
		if defaults.Backend == genai.BackendUnspecified {
			if br, ok := cfg.Connector.(BackendReporter); ok {
				defaults.Backend = br.Backend()
			}
		}

		spec, rejectedOverrides := MergeSessionSpecWithPolicy(defaults, clientSpec, cfg.AllowedModels, cfg.AllowedLocations, cfg.ClientOverridePolicy)
		if len(rejectedOverrides) > 0 {
			logger.Warn("client attempted to override disallowed SessionSpec fields",
				"fields", rejectedOverrides,
				"reject", cfg.ClientOverridePolicy.RejectDisallowed,
			)
			if cfg.ClientOverridePolicy.RejectDisallowed {
				reason := sanitizeCloseReason("Disallowed session override: "+strings.Join(rejectedOverrides, ", "), "Disallowed session override")
				ws.WriteCloseAndDrain(websocket.CloseInvalidFramePayloadData, reason)
				return
			}
		}
		if cfg.Registry != nil && len(spec.ServerDeclarations) == 0 {
			spec.ServerDeclarations = cfg.Registry.Declarations()
		}

		var rejectedTools []string
		if cfg.AllowPageTools {
			if maxScan := maxPageToolScanLimit(cfg.PageToolPolicy); len(clientSpec.PageTools) > maxScan {
				logger.Warn("client sent too many page tools",
					"count", len(clientSpec.PageTools),
					"max", maxScan,
				)
				ws.WriteCloseAndDrain(websocket.CloseInvalidFramePayloadData, "Too many page tools")
				return
			}
			if len(spec.PageTools) > 0 {
				spec.PageDeclarations, rejectedTools = DeclarationsFromPageTools(spec.PageTools, cfg.PageToolPolicy)
			}
		}

		if cfg.TransformSpec != nil {
			spec, err = cfg.TransformSpec(r, spec)
			if err != nil {
				logger.Warn("transforming session config", "err", err)
				ws.WriteCloseAndDrain(websocket.CloseInvalidFramePayloadData, sanitizeCloseReason(err.Error(), "Invalid session config"))
				return
			}
		}

		if spec.Backend == genai.BackendUnspecified {
			if br, ok := cfg.Connector.(BackendReporter); ok {
				spec.Backend = br.Backend()
			}
		}

		logger = logger.With("mode", spec.Mode, "model", spec.Model, "location", spec.Location)

		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()

		var hooks SessionHooks
		if cfg.SessionSetup != nil {
			hooks, err = cfg.SessionSetup(ctx, r, spec)
			if err != nil {
				logger.Warn("setting up session hooks", "err", err)
				ws.WriteCloseAndDrain(websocket.CloseInvalidFramePayloadData, sanitizeCloseReason(err.Error(), "Invalid session config"))
				return
			}
			if hooks.Close != nil {
				defer hooks.Close()
			}
			if hooks.Registry != nil {
				spec.ServerDeclarations = mergeFunctionDeclarations(spec.ServerDeclarations, hooks.Registry.Declarations())
			}
		}

		liveCfg, err := BuildConnectConfig(spec)
		if err != nil {
			logger.Warn("invalid session config", "err", err)
			ws.WriteCloseAndDrain(websocket.CloseInvalidFramePayloadData, sanitizeCloseReason(err.Error(), "Invalid session config"))
			return
		}
		if voice := resolvedVoiceName(liveCfg); voice != "" {
			logger = logger.With("voice", voice)
		}

		if len(rejectedTools) > 0 {
			_ = ws.WriteJSON(map[string]any{
				"type":  "tools_rejected",
				"tools": rejectedTools,
			})
		}

		upstream, err := cfg.Connector.Connect(ctx, spec.Model, spec.Location, liveCfg)
		if err != nil {
			logger.Error("connecting to Gemini Live", "err", err)
			code, reason := ClassifyConnectError(err)
			ws.WriteCloseAndDrain(code, reason)
			return
		}
		handedOff := false
		defer func() {
			if !handedOff {
				_ = upstream.Close()
			}
		}()

		toolRunner := buildDynamicToolRunner(cfg, hooks, r, spec)
		bCfg := populateBridgeConfig(cfg.Bridge, spec, !cfg.DisableSessionInfo, toolRunner, logger)
		if len(rejectedOverrides) > 0 {
			bCfg.RejectedOverrides = rejectedOverrides
		}
		bCfg.AllowClientSystemInstructionUpdate = cfg.ClientOverridePolicy.AllowSystemInstruction
		bCfg.AllowClientToolUpdate = cfg.AllowPageTools && (spec.EnableToolCalling == nil || *spec.EnableToolCalling)
		bCfg.PageToolPolicy = cfg.PageToolPolicy
		if hooks.OnSetupComplete != nil {
			bCfg.OnSetupComplete = chainBridgeCallbacks(bCfg.OnSetupComplete, hooks.OnSetupComplete)
		}
		if hooks.OnSessionEnd != nil {
			bCfg.OnSessionEnd = chainSessionEndCallbacks(bCfg.OnSessionEnd, hooks.OnSessionEnd)
		}
		alertBus, formatAlert := resolveAlertConfig(cfg.AlertBus, cfg.FormatAlert, hooks)
		if alertBus != nil && formatAlert != nil {
			alerts, unsub := alertBus.Subscribe()
			defer unsub()
			bCfg.Alerts = alerts
			bCfg.FormatAlert = formatAlert
		}

		bridge := NewBridge(ctx, ws, upstream, bCfg)
		handedOff = true
		defer bridge.Shutdown(0, "")
		if hooks.OnBridge != nil {
			hooks.OnBridge(bridge)
		}
		bridge.Run()
	})
}

func resolveInitialConfigTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultInitialConfigTimeout
	}
	return d
}

// ClassifyConnectError maps an upstream Gemini Live dial, auth, quota, or
// WebSocket handshake error to a client-safe RFC 6455 close code (1003, 1007,
// 1008, 1009, 1011, 1013) and sanitized close reason without leaking raw
// credentials or internal endpoint details.
func ClassifyConnectError(err error) (int, string) {
	return classifyConnectError(err)
}

func classifyConnectError(err error) (int, string) {
	if err == nil {
		return websocket.CloseInternalServerErr, "Failed to connect"
	}

	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		return classifyUpstreamCloseCode(closeErr.Code, closeErr.Text)
	}

	var apiErr genai.APIError
	if errors.As(err, &apiErr) {
		return classifyAPIError(apiErr.Code, apiErr.Message)
	}
	var apiErrPtr *genai.APIError
	if errors.As(err, &apiErrPtr) && apiErrPtr != nil {
		return classifyAPIError(apiErrPtr.Code, apiErrPtr.Message)
	}

	msg := err.Error()
	for _, candidate := range []struct {
		marker   string
		code     int
		fallback string
	}{
		{"close 1007", websocket.CloseInvalidFramePayloadData, "Invalid session config"},
		{"close 1008", websocket.ClosePolicyViolation, "Session rejected by upstream policy"},
		{"close 1003", websocket.CloseUnsupportedData, "Unsupported upstream data"},
		{"close 1009", websocket.CloseMessageTooBig, "Setup payload too large"},
		{"close 1013", websocket.CloseTryAgainLater, "Upstream Gemini Live temporarily unavailable"},
		{"close 1011", websocket.CloseInternalServerErr, "Upstream Gemini Live error"},
	} {
		if idx := strings.Index(msg, candidate.marker); idx != -1 {
			tail := msg[idx+len(candidate.marker):]
			if _, after, ok := strings.Cut(tail, ":"); ok {
				return candidate.code, sanitizeConnectReason(after, candidate.fallback)
			}
			return candidate.code, candidate.fallback
		}
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return websocket.CloseTryAgainLater, "Upstream Gemini Live dial timed out"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return websocket.CloseTryAgainLater, "Upstream Gemini Live dial timed out"
	}

	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "could not find default credentials") ||
		strings.Contains(lower, "api key not valid") ||
		strings.Contains(lower, "invalid api key") ||
		strings.Contains(lower, "unauthenticated") ||
		strings.Contains(lower, "401 unauthorized") ||
		strings.Contains(lower, "status 401"):
		return websocket.ClosePolicyViolation, "Upstream authentication failed"
	case strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "403 forbidden") ||
		strings.Contains(lower, "status 403"):
		return websocket.ClosePolicyViolation, "Upstream permission denied"
	case strings.Contains(lower, "404 not found") ||
		strings.Contains(lower, "status 404") ||
		strings.Contains(lower, "model not found"):
		return websocket.CloseInvalidFramePayloadData, "Requested Gemini Live model or location not found"
	case strings.Contains(lower, "429") ||
		strings.Contains(lower, "resource exhausted") ||
		strings.Contains(lower, "quota exceeded") ||
		strings.Contains(lower, "too many requests"):
		return websocket.CloseTryAgainLater, "Upstream rate limit or quota exceeded"
	case strings.Contains(lower, "503") ||
		strings.Contains(lower, "service unavailable"):
		return websocket.CloseTryAgainLater, "Upstream Gemini Live temporarily unavailable"
	case errors.Is(err, websocket.ErrBadHandshake):
		return websocket.CloseInternalServerErr, "Upstream WebSocket handshake failed"
	}

	return websocket.CloseInternalServerErr, "Failed to connect"
}

func classifyUpstreamCloseCode(code int, text string) (int, string) {
	switch code {
	case websocket.CloseInvalidFramePayloadData:
		return websocket.CloseInvalidFramePayloadData, sanitizeConnectReason(text, "Invalid session config")
	case websocket.ClosePolicyViolation:
		return websocket.ClosePolicyViolation, sanitizeConnectReason(text, "Session rejected by upstream policy")
	case websocket.CloseUnsupportedData:
		return websocket.CloseUnsupportedData, sanitizeConnectReason(text, "Unsupported upstream data")
	case websocket.CloseMessageTooBig:
		return websocket.CloseMessageTooBig, sanitizeConnectReason(text, "Setup payload too large")
	case websocket.CloseTryAgainLater:
		return websocket.CloseTryAgainLater, sanitizeConnectReason(text, "Upstream Gemini Live temporarily unavailable")
	default:
		return websocket.CloseInternalServerErr, sanitizeConnectReason(text, "Upstream Gemini Live error")
	}
}

func classifyAPIError(httpCode int, message string) (int, string) {
	switch httpCode {
	case http.StatusBadRequest:
		return websocket.CloseInvalidFramePayloadData, sanitizeConnectReason(message, "Invalid session config")
	case http.StatusUnauthorized:
		return websocket.ClosePolicyViolation, "Upstream authentication failed"
	case http.StatusForbidden:
		return websocket.ClosePolicyViolation, "Upstream permission denied"
	case http.StatusNotFound:
		return websocket.CloseInvalidFramePayloadData, sanitizeConnectReason(message, "Requested Gemini Live model or location not found")
	case http.StatusTooManyRequests:
		return websocket.CloseTryAgainLater, "Upstream rate limit or quota exceeded"
	case http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return websocket.CloseTryAgainLater, "Upstream Gemini Live temporarily unavailable"
	default:
		return websocket.CloseInternalServerErr, "Failed to connect"
	}
}

// sanitizeConnectReason strips newlines, query strings (preventing accidental
// ?key=... leakage), and bounds the reason to RFC 6455's 123-byte payload cap.
func sanitizeConnectReason(raw, fallback string) string {
	if idx := strings.IndexAny(raw, "?&"); idx != -1 {
		lower := strings.ToLower(raw[idx:])
		if strings.Contains(lower, "key=") || strings.Contains(lower, "token=") {
			raw = raw[:idx]
		}
	}
	return sanitizeCloseReason(raw, fallback)
}

func sanitizeCloseReason(raw, fallback string) string {
	cleaned := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\n", " "), "\r", " "))
	if cleaned == "" {
		return fallback
	}
	return truncateUTF8Bytes(cleaned, maxCloseReasonBytes)
}

func buildFixedToolRunner(cfg FixedHandlerConfig, hooks SessionHooks, r *http.Request, spec SessionSpec) *ToolRunner {
	if hooks.Tools != nil {
		return hooks.Tools
	}
	if cfg.NewTools != nil {
		return cfg.NewTools(r, spec)
	}
	reg := mergeFuncRegistries(cfg.Registry, hooks.Registry)
	if reg != nil {
		return NewToolRunner(ToolRunnerConfig{
			Registry:       reg,
			Timeout:        resolveToolTimeout(cfg.ToolTimeout, hooks.ToolTimeout),
			OmitScheduling: IsDeepThinking(spec),
		})
	}
	return nil
}

func buildDynamicToolRunner(cfg DynamicHandlerConfig, hooks SessionHooks, r *http.Request, spec SessionSpec) *ToolRunner {
	if hooks.Tools != nil {
		return hooks.Tools
	}
	if cfg.NewTools != nil {
		return cfg.NewTools(r, spec)
	}
	reg := mergeFuncRegistries(cfg.Registry, hooks.Registry)
	if reg != nil || cfg.AllowPageTools {
		return NewToolRunner(ToolRunnerConfig{
			Registry:             reg,
			AllowPageRelay:       cfg.AllowPageTools,
			Timeout:              resolveToolTimeout(cfg.ToolTimeout, hooks.ToolTimeout),
			SeeVisualResults:     cfg.SeeVisualResults,
			VisualResultDelivery: cfg.VisualResultDelivery,
			EmitTiming:           cfg.EmitToolTiming,
			OmitScheduling:       IsDeepThinking(spec),
		})
	}
	return nil
}

func resolveToolTimeout(base, override time.Duration) time.Duration {
	if override > 0 {
		return override
	}
	return base
}

func resolveAlertConfig(
	baseBus *AlertBus,
	baseFormat func(Alert) (string, any),
	hooks SessionHooks,
) (*AlertBus, func(Alert) (string, any)) {
	bus := baseBus
	format := baseFormat
	if hooks.AlertBus != nil {
		bus = hooks.AlertBus
	}
	if hooks.FormatAlert != nil {
		format = hooks.FormatAlert
	}
	return bus, format
}

func chainBridgeCallbacks(first, second func(*Bridge)) func(*Bridge) {
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	return func(b *Bridge) {
		first(b)
		second(b)
	}
}

func chainSessionEndCallbacks(first, second func(SessionStats)) func(SessionStats) {
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	return func(stats SessionStats) {
		firstCopy := stats
		if stats.ToolCounts != nil {
			firstCopy.ToolCounts = maps.Clone(stats.ToolCounts)
		}
		first(firstCopy)
		second(stats)
	}
}

func resolvedVoiceName(cfg *genai.LiveConnectConfig) string {
	if cfg == nil || cfg.SpeechConfig == nil || cfg.SpeechConfig.VoiceConfig == nil {
		return ""
	}
	if cfg.SpeechConfig.VoiceConfig.PrebuiltVoiceConfig != nil {
		return cfg.SpeechConfig.VoiceConfig.PrebuiltVoiceConfig.VoiceName
	}
	if cfg.SpeechConfig.VoiceConfig.ReplicatedVoiceConfig != nil {
		return "replicated"
	}
	return ""
}

func populateBridgeConfig(base BridgeConfig, spec SessionSpec, emitInfo bool, tools *ToolRunner, logger *slog.Logger) BridgeConfig {
	out := base
	out.Mode = spec.Mode
	out.Model = spec.Model
	out.Location = spec.Location
	if out.GreetingPrompt == "" {
		out.GreetingPrompt = spec.EffectiveGreetingPrompt()
	}
	if emitInfo {
		out.EmitSessionInfo = true
	}
	if spec.Mode == ModeAvatar {
		out.EmitTurnComplete = true
	}
	if out.Tools == nil {
		out.Tools = tools
	}
	if len(out.ServerDeclarations) == 0 && len(spec.ServerDeclarations) > 0 {
		if spec.EnableToolCalling == nil || *spec.EnableToolCalling {
			out.ServerDeclarations = spec.ServerDeclarations
		}
	}
	if spec.EnableGoogleSearch != nil {
		out.EnableGoogleSearch = *spec.EnableGoogleSearch
	}
	out.Logger = logger
	return out
}
