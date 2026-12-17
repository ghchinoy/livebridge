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
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"
)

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

	// Registry optionally supplies server-side tools; each session automatically
	// receives Registry.Declarations() and a per-session ToolRunner unless
	// NewTools overrides it.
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
		if spec.Mode == "" {
			spec.Mode = ModeAudio
		}
		if spec.Model == "" {
			spec.Model = DefaultModel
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
		if spec.Backend == genai.BackendUnspecified {
			if br, ok := cfg.Connector.(BackendReporter); ok {
				spec.Backend = br.Backend()
			}
		}

		logger = logger.With("mode", spec.Mode, "model", spec.Model, "location", spec.Location)

		liveCfg, err := BuildConnectConfig(spec)
		if err != nil {
			logger.Warn("invalid session config", "err", err)
			ws.WriteCloseAndDrain(websocket.CloseInvalidFramePayloadData, sanitizeCloseReason(err.Error(), "Invalid session config"))
			return
		}
		if voice := resolvedVoiceName(liveCfg); voice != "" {
			logger = logger.With("voice", voice)
		}

		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()

		upstream, err := cfg.Connector.Connect(ctx, spec.Model, spec.Location, liveCfg)
		if err != nil {
			logger.Error("connecting to Gemini Live", "err", err)
			code, reason := classifyConnectError(err)
			ws.WriteCloseAndDrain(code, reason)
			return
		}

		toolRunner := buildFixedToolRunner(cfg, r, spec)
		bCfg := populateBridgeConfig(cfg.Bridge, spec, !cfg.DisableSessionInfo, toolRunner, logger)
		bCfg.AllowClientSystemInstructionUpdate = false
		bCfg.AllowClientToolUpdate = false
		if cfg.AlertBus != nil && cfg.FormatAlert != nil {
			alerts, unsub := cfg.AlertBus.Subscribe()
			defer unsub()
			bCfg.Alerts = alerts
			bCfg.FormatAlert = cfg.FormatAlert
		}

		bridge := NewBridge(ctx, ws, upstream, bCfg)
		defer bridge.Shutdown(0, "")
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

		spec, rejectedOverrides := MergeSessionSpecWithPolicy(cfg.Defaults, clientSpec, cfg.AllowedModels, cfg.AllowedLocations, cfg.ClientOverridePolicy)
		if len(rejectedOverrides) > 0 {
			logger.Warn("client attempted to override disallowed SessionSpec fields",
				"fields", rejectedOverrides,
				"reject", cfg.ClientOverridePolicy.RejectDisallowed,
			)
			if cfg.ClientOverridePolicy.RejectDisallowed {
				ws.WriteCloseAndDrain(websocket.CloseInvalidFramePayloadData, "Disallowed session override")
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

		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()

		upstream, err := cfg.Connector.Connect(ctx, spec.Model, spec.Location, liveCfg)
		if err != nil {
			logger.Error("connecting to Gemini Live", "err", err)
			code, reason := classifyConnectError(err)
			ws.WriteCloseAndDrain(code, reason)
			return
		}

		toolRunner := buildDynamicToolRunner(cfg, r, spec)
		bCfg := populateBridgeConfig(cfg.Bridge, spec, !cfg.DisableSessionInfo, toolRunner, logger)
		bCfg.AllowClientSystemInstructionUpdate = cfg.ClientOverridePolicy.AllowSystemInstruction
		bCfg.AllowClientToolUpdate = cfg.AllowPageTools && (spec.EnableToolCalling == nil || *spec.EnableToolCalling)
		bCfg.PageToolPolicy = cfg.PageToolPolicy
		if cfg.AlertBus != nil && cfg.FormatAlert != nil {
			alerts, unsub := cfg.AlertBus.Subscribe()
			defer unsub()
			bCfg.Alerts = alerts
			bCfg.FormatAlert = cfg.FormatAlert
		}

		bridge := NewBridge(ctx, ws, upstream, bCfg)
		defer bridge.Shutdown(0, "")
		bridge.Run()
	})
}

func resolveInitialConfigTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultInitialConfigTimeout
	}
	return d
}

func classifyConnectError(err error) (int, string) {
	if err == nil {
		return websocket.CloseInternalServerErr, "Failed to connect"
	}
	msg := err.Error()
	const marker1007 = "close 1007"
	if idx := strings.Index(msg, marker1007); idx != -1 {
		tail := msg[idx+len(marker1007):]
		if _, after, ok := strings.Cut(tail, ":"); ok {
			return websocket.CloseInvalidFramePayloadData, sanitizeCloseReason(after, "Invalid session config")
		}
		return websocket.CloseInvalidFramePayloadData, "Invalid session config"
	}
	return websocket.CloseInternalServerErr, "Failed to connect"
}

func sanitizeCloseReason(raw, fallback string) string {
	cleaned := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\n", " "), "\r", " "))
	if cleaned == "" {
		return fallback
	}
	return truncateUTF8Bytes(cleaned, maxCloseReasonBytes)
}

func buildFixedToolRunner(cfg FixedHandlerConfig, r *http.Request, spec SessionSpec) *ToolRunner {
	if cfg.NewTools != nil {
		return cfg.NewTools(r, spec)
	}
	if cfg.Registry != nil {
		return NewToolRunner(ToolRunnerConfig{
			Registry:       cfg.Registry,
			Timeout:        cfg.ToolTimeout,
			OmitScheduling: IsDeepThinking(spec),
		})
	}
	return nil
}

func buildDynamicToolRunner(cfg DynamicHandlerConfig, r *http.Request, spec SessionSpec) *ToolRunner {
	if cfg.NewTools != nil {
		return cfg.NewTools(r, spec)
	}
	if cfg.Registry != nil || cfg.AllowPageTools {
		return NewToolRunner(ToolRunnerConfig{
			Registry:             cfg.Registry,
			AllowPageRelay:       cfg.AllowPageTools,
			Timeout:              cfg.ToolTimeout,
			SeeVisualResults:     cfg.SeeVisualResults,
			VisualResultDelivery: cfg.VisualResultDelivery,
			EmitTiming:           cfg.EmitToolTiming,
			OmitScheduling:       IsDeepThinking(spec),
		})
	}
	return nil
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
