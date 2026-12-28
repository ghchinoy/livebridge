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
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
	"google.golang.org/genai"
)

// Default session guardrail timings.
const (
	DefaultSessionCap      = 9*time.Minute + 55*time.Second
	DefaultSessionCapGrace = 2 * time.Second
	DefaultGoodbyeBackstop = 12 * time.Second
	DefaultPCMRateHz       = 24000
	DefaultFrameMIME       = "image/jpeg"
	DefaultGoodbyePrompt   = "The user has clicked the 'End Session' button to disconnect. Please say a very brief, warm goodbye right now."
)

// Mode identifies whether a Live session streams muxed avatar fMP4 video or
// audio-only PCM.
type Mode string

const (
	ModeAvatar Mode = "avatar"
	ModeAudio  Mode = "audio"
)

// AudioDelivery controls how audio-mode InlineData chunks are sent over the
// browser WebSocket.
type AudioDelivery string

const (
	// AudioDeliveryBinary streams raw PCM bytes as binary WebSocket frames
	// preceded once by {"type": "media_config", "mimeType": "audio/pcm", "sampleRate": N}.
	AudioDeliveryBinary AudioDelivery = "binary"
	// AudioDeliveryBase64JSON sends {"type": "audio", "data": "<base64>"} JSON
	// text frames for lightweight single-file HTML clients.
	AudioDeliveryBase64JSON AudioDelivery = "base64_json"
)

// Timings configures session guardrail timers. Zero values use package defaults.
type Timings struct {
	SessionCap      time.Duration
	SessionCapGrace time.Duration
	GoodbyeBackstop time.Duration
}

// ErrContextUpdateUnsupported is returned by Bridge.SendContextUpdate when the
// underlying Session does not implement ContextUpdateSession.
var ErrContextUpdateUnsupported = errors.New("livebridge: upstream session does not support context updates")

// ContextUpdateSession is an optional extension of Session implemented by
// *genai.Session for mid-session systemInstruction and tool updates.
type ContextUpdateSession interface {
	SendContextUpdate(genai.LiveClientContextUpdate) error
}

var _ ContextUpdateSession = (*genai.Session)(nil)

// ClientMessage represents any runtime JSON frame sent by the browser after
// initial setup.
type ClientMessage struct {
	Type              string         `json:"type"`
	Action            string         `json:"action,omitempty"`
	Data              string         `json:"data,omitempty"`
	MimeType          string         `json:"mimeType,omitempty"`
	ID                string         `json:"id,omitempty"`
	Name              string         `json:"name,omitempty"`
	Response          map[string]any `json:"response,omitempty"`
	Result            map[string]any `json:"result,omitempty"`
	Image             string         `json:"image,omitempty"`
	Enabled           bool           `json:"enabled,omitempty"`
	ExecMs            int64          `json:"execMs,omitempty"`
	Scheduling        string         `json:"scheduling,omitempty"`
	WillContinue      *bool          `json:"willContinue,omitempty"`
	SystemInstruction *string        `json:"systemInstruction,omitempty"`
	Tools             *[]PageTool    `json:"tools,omitempty"`
}

// SessionStats is a privacy-safe telemetry snapshot for a Bridge session.
// It contains only structural counts, tool names, and elapsed duration—never
// prompt text, transcripts, tool arguments, tool results, or credentials.
type SessionStats struct {
	Turns             int            `json:"turns"`
	InterruptedTurns  int            `json:"interruptedTurns"`
	ToolCalls         int            `json:"toolCalls"`
	ToolCancellations int            `json:"toolCancellations"`
	ToolCounts        map[string]int `json:"toolCounts,omitempty"`
	DurationMs        int64          `json:"durationMs"`
}

// BridgeConfig configures a single bridged browser <-> Gemini Live session.
type BridgeConfig struct {
	// SessionID optionally overrides the auto-generated session identifier
	// propagated on ToolCallContext.SessionID and Bridge.SessionID().
	SessionID      string
	Mode           Mode
	Model          string
	Location       string
	GreetingPrompt string
	GoodbyePrompt  string
	Timings        Timings

	// EmitSessionInfo emits {"type": "session_info", ...} when Run starts.
	EmitSessionInfo bool
	// RejectedOverrides lists disallowed SessionSpec JSON field names dropped
	// by ClientOverridePolicy during dynamic setup. When non-empty, they are
	// attached to session_info as "rejectedOverrides" (or emitted as
	// {"type": "overrides_rejected", "fields": [...]} when EmitSessionInfo is
	// false) so browsers surface actionable warnings instead of silent drops.
	RejectedOverrides []string
	// EmitTurnComplete forwards {"type": "turn_complete"} on TurnComplete.
	EmitTurnComplete bool
	// StringifyTranscriptFinished emits "finished": "true"/"false" strings
	// instead of JSON booleans for legacy single-file HTML pages.
	StringifyTranscriptFinished bool
	// AllowPlainTextFrames treats non-JSON client text frames as {"type": "text"}.
	AllowPlainTextFrames bool
	// MaxClientTextRunes optionally truncates inbound client text messages (>0).
	MaxClientTextRunes int
	// AudioDelivery defaults to AudioDeliveryBinary.
	AudioDelivery AudioDelivery
	// AudioConfigEventType overrides the JSON "type" emitted once before audio
	// chunks (defaults to "media_config"; set "audio_config" when required).
	AudioConfigEventType string
	// ImmediateSessionCapClose closes the WebSocket immediately after sending the
	// session_limit_reached status message rather than waiting SessionCapGrace.
	ImmediateSessionCapClose bool

	// AllowClientSystemInstructionUpdate permits browser "context_update" frames
	// to replace the session's system instruction mid-session (safe default: false).
	AllowClientSystemInstructionUpdate bool
	// AllowClientToolUpdate permits browser "context_update" frames to replace
	// browser-advertised page tools mid-session (safe default: false).
	AllowClientToolUpdate bool
	// PageToolPolicy validates page tools supplied in mid-session "context_update"
	// frames when AllowClientToolUpdate is true.
	PageToolPolicy PageToolPolicy
	// ServerDeclarations holds server-side FunctionDeclarations preserved across
	// mid-session client tool updates.
	ServerDeclarations []*genai.FunctionDeclaration
	// EnableGoogleSearch preserves the GoogleSearch tool across mid-session
	// client tool updates.
	EnableGoogleSearch bool

	Tools  *ToolRunner
	Alerts <-chan Alert
	// FormatAlert converts an Alert from Alerts into the prompt text injected
	// upstream and an optional JSON payload sent to the browser.
	FormatAlert func(Alert) (prompt string, browserMsg any)

	// OnSetupComplete is an optional hook invoked when upstream SetupComplete arrives.
	OnSetupComplete func(b *Bridge)
	// OnSessionEnd is an optional hook invoked exactly once during Shutdown with
	// a privacy-safe SessionStats summary (turns, toolCalls, toolCounts,
	// durationMs) so hosts can attach session telemetry to trace-correlated logs.
	OnSessionEnd func(stats SessionStats)
	// OnCustomClientMessage handles app-specific client message types (e.g.
	// "see_results", "set_proactive"). Return true if handled.
	OnCustomClientMessage func(b *Bridge, msg ClientMessage) bool

	Logger *slog.Logger
}

// Bridge owns a single request-scoped browser WebSocket <-> Gemini Live session
// pair, guaranteeing serialized writes and race-free dual teardown on every
// exit path.
type Bridge struct {
	ws        *SafeConn
	upstream  Session
	cfg       BridgeConfig
	sessionID string
	ctx       context.Context
	cancel    context.CancelFunc
	logger    *slog.Logger

	sendMu         sync.Mutex
	shutdownOnce   sync.Once
	summaryEmitted atomic.Bool
	setupOnce      sync.Once
	setupReady     chan struct{}
	gate           TerminateGate

	statsMu           sync.Mutex
	startedAt         time.Time
	endedAt           time.Time
	turns             int
	interruptedTurns  int
	toolCalls         int
	toolCancellations int
	toolCounts        map[string]int

	timersMu      sync.Mutex
	capGraceTimer *time.Timer
	backstopTimer *time.Timer

	mediaConfigOnce sync.Once
	warnAudioMIME   sync.Once
	warnVideoMIME   sync.Once

	pageResults chan ClientMessage

	// Single-goroutine (receiveLoop) audio telemetry and mid-session MIME drift tracking.
	lastAudioMIME   string
	turnAudioChunks int
	turnAudioBytes  int
	turnAudioMIME   string
	turnInterrupted bool
}

// NewBridge constructs a Bridge bound to parentCtx (typically r.Context() inside
// the WebSocket HTTP handler).
func NewBridge(parentCtx context.Context, ws *SafeConn, upstream Session, cfg BridgeConfig) *Bridge {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if cfg.Timings.SessionCap <= 0 {
		cfg.Timings.SessionCap = DefaultSessionCap
	}
	if cfg.Timings.SessionCapGrace <= 0 {
		cfg.Timings.SessionCapGrace = DefaultSessionCapGrace
	}
	if cfg.Timings.GoodbyeBackstop <= 0 {
		cfg.Timings.GoodbyeBackstop = DefaultGoodbyeBackstop
	}
	if cfg.GoodbyePrompt == "" {
		cfg.GoodbyePrompt = DefaultGoodbyePrompt
	}
	if cfg.AudioDelivery == "" {
		cfg.AudioDelivery = AudioDeliveryBinary
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	sessionID := strings.TrimSpace(cfg.SessionID)
	if sessionID == "" {
		sessionID = newBridgeSessionID()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	b := &Bridge{
		ws:         ws,
		upstream:   upstream,
		cfg:        cfg,
		sessionID:  sessionID,
		ctx:        ctx,
		cancel:     cancel,
		logger:     logger,
		setupReady: make(chan struct{}),
		startedAt:  time.Now(),
	}
	if cfg.Tools != nil {
		cfg.Tools.attachBridgeTelemetry(logger, sessionID, func() {
			b.recordToolCancellations(1)
		})
	}
	return b
}

// SessionID returns the session identifier for this Bridge (either
// BridgeConfig.SessionID or an auto-generated random identifier).
func (b *Bridge) SessionID() string {
	return b.sessionID
}

func newBridgeSessionID() string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return "sess_" + hex.EncodeToString(buf[:])
}

// Stats returns a thread-safe, privacy-safe telemetry snapshot for the session.
func (b *Bridge) Stats() SessionStats {
	b.statsMu.Lock()
	defer b.statsMu.Unlock()
	return b.snapshotStatsLocked(time.Now())
}

func (b *Bridge) snapshotStatsLocked(now time.Time) SessionStats {
	end := b.endedAt
	if end.IsZero() {
		end = now
	}
	durMs := end.Sub(b.startedAt).Milliseconds()
	if durMs < 0 {
		durMs = 0
	}
	var counts map[string]int
	if len(b.toolCounts) > 0 {
		counts = maps.Clone(b.toolCounts)
	}
	return SessionStats{
		Turns:             b.turns,
		InterruptedTurns:  b.interruptedTurns,
		ToolCalls:         b.toolCalls,
		ToolCancellations: b.toolCancellations,
		ToolCounts:        counts,
		DurationMs:        durMs,
	}
}

func (b *Bridge) recordTurnComplete() {
	b.statsMu.Lock()
	b.turns++
	b.statsMu.Unlock()
}

func (b *Bridge) recordInterruptedTurn() {
	b.statsMu.Lock()
	b.interruptedTurns++
	b.statsMu.Unlock()
}

func (b *Bridge) recordToolCalls(names []string) {
	if len(names) == 0 {
		return
	}
	b.statsMu.Lock()
	if b.toolCounts == nil {
		b.toolCounts = make(map[string]int, len(names))
	}
	b.toolCalls += len(names)
	for _, name := range names {
		if name != "" {
			b.toolCounts[name]++
		}
	}
	b.statsMu.Unlock()
}

func (b *Bridge) recordToolCancellations(n int) {
	if n <= 0 {
		return
	}
	b.statsMu.Lock()
	b.toolCancellations += n
	b.statsMu.Unlock()
}

func (b *Bridge) emitSessionSummary() {
	if !b.summaryEmitted.CompareAndSwap(false, true) {
		return
	}
	now := time.Now()
	b.statsMu.Lock()
	if b.endedAt.IsZero() {
		b.endedAt = now
	}
	stats := b.snapshotStatsLocked(now)
	b.statsMu.Unlock()

	logCounts := stats.ToolCounts
	if logCounts == nil {
		logCounts = map[string]int{}
	}
	b.logger.Info("Live session ended",
		"turns", stats.Turns,
		"interruptedTurns", stats.InterruptedTurns,
		"toolCalls", stats.ToolCalls,
		"toolCancellations", stats.ToolCancellations,
		"toolCounts", logCounts,
		"durationMs", stats.DurationMs,
	)
	if b.cfg.OnSessionEnd != nil {
		b.cfg.OnSessionEnd(stats)
	}
}

func toolCallNames(calls []*genai.FunctionCall) []string {
	if len(calls) == 0 {
		return nil
	}
	names := make([]string, 0, len(calls))
	for _, c := range calls {
		if c == nil {
			continue
		}
		names = append(names, TruncateRunes(strings.TrimSpace(c.Name), MaxLoggedValueRunes))
	}
	return names
}

// Context returns the session's cancellation context.
func (b *Bridge) Context() context.Context { return b.ctx }

// WriteJSON sends a JSON control message to the browser.
func (b *Bridge) WriteJSON(v any) {
	_ = b.ws.WriteJSON(v)
}

// SendRealtime sends a serialized RealtimeInput payload to the upstream Live session.
func (b *Bridge) SendRealtime(params genai.LiveSendRealtimeInputParameters) error {
	b.sendMu.Lock()
	defer b.sendMu.Unlock()
	return b.upstream.SendRealtimeInput(params)
}

// SendTextPrompt injects a text turn upstream via SendRealtimeInput.
func (b *Bridge) SendTextPrompt(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	return b.SendRealtime(genai.LiveSendRealtimeInputParameters{Text: text})
}

// SendToolResponses sends serialized FunctionResponses to the upstream Live session.
func (b *Bridge) SendToolResponses(responses []*genai.FunctionResponse) error {
	b.sendMu.Lock()
	defer b.sendMu.Unlock()
	return b.upstream.SendToolResponse(genai.LiveSendToolResponseParameters{FunctionResponses: responses})
}

// SendContextUpdate sends a serialized LiveClientContextUpdate to the upstream
// Live session when it implements ContextUpdateSession.
func (b *Bridge) SendContextUpdate(update genai.LiveClientContextUpdate) error {
	cs, ok := b.upstream.(ContextUpdateSession)
	if !ok {
		return ErrContextUpdateUnsupported
	}
	b.sendMu.Lock()
	defer b.sendMu.Unlock()
	return cs.SendContextUpdate(update)
}

// Forward executes send and triggers Shutdown(1011) if the upstream session failed.
func (b *Bridge) Forward(what string, send func() error) {
	if err := send(); err != nil {
		b.onUpstreamSendErr(what, err)
	}
}

// Run pumps messages in both directions until either side ends the session or a
// guardrail timer fires. Run blocks until all background loops and tool
// goroutines have exited.
func (b *Bridge) Run() {
	b.logger.Info("Live session established")
	if b.cfg.EmitSessionInfo {
		info := map[string]any{
			"type":     "session_info",
			"mode":     string(b.cfg.Mode),
			"model":    b.cfg.Model,
			"location": b.cfg.Location,
		}
		if len(b.cfg.RejectedOverrides) > 0 {
			info["rejectedOverrides"] = b.cfg.RejectedOverrides
		}
		b.WriteJSON(info)
	} else if len(b.cfg.RejectedOverrides) > 0 {
		b.WriteJSON(map[string]any{
			"type":   "overrides_rejected",
			"fields": b.cfg.RejectedOverrides,
		})
	}

	capTimer := time.AfterFunc(b.cfg.Timings.SessionCap, b.onSessionCap)
	watchDone := make(chan struct{})
	stopCtxWatch := context.AfterFunc(b.ctx, func() {
		defer close(watchDone)
		b.Shutdown(websocket.CloseGoingAway, "Server shutting down")
	})
	defer func() {
		capTimer.Stop()
		b.stopTimers()
		if !stopCtxWatch() {
			<-watchDone
		}
	}()

	var loops sync.WaitGroup
	loops.Add(1)
	go func() {
		defer loops.Done()
		b.receiveLoop()
	}()

	if b.cfg.Alerts != nil && b.cfg.FormatAlert != nil {
		loops.Add(1)
		go func() {
			defer loops.Done()
			b.alertLoop()
		}()
	}

	if b.cfg.Tools != nil {
		b.pageResults = make(chan ClientMessage, 32)
		loops.Add(1)
		go func() {
			defer loops.Done()
			b.pageResultLoop()
		}()
	}

	b.clientLoop()
	if b.pageResults != nil {
		close(b.pageResults)
	}
	b.Shutdown(0, "")
	loops.Wait()
	if b.cfg.Tools != nil {
		b.cfg.Tools.Close()
	}
}

// Shutdown is the single idempotent exit path. Because genai's Live.Connect
// ignores context cancellation after dialing, both the upstream Live session
// and the browser WebSocket are closed explicitly to unblock Receive() and
// ReadMessage(). Pass code == 0 to close without sending a close control frame.
func (b *Bridge) Shutdown(code int, reason string) {
	b.shutdownOnce.Do(func() {
		b.cancel()
		if b.cfg.Tools != nil {
			b.cfg.Tools.CancelAll()
		}
		if code != 0 {
			_ = b.ws.WriteClose(code, reason)
		}
		_ = b.upstream.Close()
		_ = b.ws.Close()
	})
	b.emitSessionSummary()
}

func (b *Bridge) markSetupReady() {
	b.setupOnce.Do(func() {
		close(b.setupReady)
	})
}

func (b *Bridge) onUpstreamSendErr(what string, err error) {
	if b.ctx.Err() == nil {
		b.logger.Warn("sending to Live session", "what", what, "err", err)
	}
	b.Shutdown(websocket.CloseInternalServerErr, "Session disconnected")
}

func (b *Bridge) stopTimers() {
	b.timersMu.Lock()
	defer b.timersMu.Unlock()
	if b.capGraceTimer != nil {
		b.capGraceTimer.Stop()
	}
	if b.backstopTimer != nil {
		b.backstopTimer.Stop()
	}
}

func (b *Bridge) onSessionCap() {
	b.logger.Info("session cap reached; closing gracefully")
	b.WriteJSON(map[string]string{
		"type":    "status",
		"error":   "session_limit_reached",
		"message": "session_limit_reached",
	})
	if b.cfg.ImmediateSessionCapClose {
		b.Shutdown(websocket.CloseNormalClosure, "Session limit reached")
		return
	}
	b.timersMu.Lock()
	defer b.timersMu.Unlock()
	b.capGraceTimer = time.AfterFunc(b.cfg.Timings.SessionCapGrace, func() {
		b.Shutdown(websocket.CloseNormalClosure, "Session limit reached")
	})
}

func (b *Bridge) alertLoop() {
	for {
		select {
		case <-b.ctx.Done():
			return
		case alert, ok := <-b.cfg.Alerts:
			if !ok {
				return
			}
			select {
			case <-b.setupReady:
			case <-b.ctx.Done():
				return
			}
			prompt, browserMsg := b.cfg.FormatAlert(alert)
			if browserMsg != nil {
				b.WriteJSON(browserMsg)
			}
			if strings.TrimSpace(prompt) != "" {
				b.Forward("proactive alert", func() error {
					return b.SendRealtime(genai.LiveSendRealtimeInputParameters{Text: prompt})
				})
			}
		}
	}
}

func (b *Bridge) receiveLoop() {
	for {
		msg, err := b.upstream.Receive()
		if err != nil {
			if b.ctx.Err() == nil {
				b.logger.Warn("Live session receive failed", "err", err)
			}
			b.Shutdown(websocket.CloseInternalServerErr, "Session disconnected")
			return
		}

		if msg.SetupComplete != nil {
			b.handleSetupComplete()
		}
		if msg.SessionResumptionUpdate != nil {
			b.handleSessionResumptionUpdate(msg.SessionResumptionUpdate)
		}
		if msg.GoAway != nil {
			b.handleGoAway(msg.GoAway)
		}
		if msg.ServerContent != nil && !b.handleServerContent(msg.ServerContent) {
			return
		}
		if msg.ToolCall != nil && b.cfg.Tools != nil {
			names := toolCallNames(msg.ToolCall.FunctionCalls)
			b.recordToolCalls(names)
			b.logger.Info("tool call", "calls", len(names), "tools", names)
			b.cfg.Tools.Dispatch(b.ctx, msg.ToolCall, b.WriteJSON, b.SendRealtime, b.SendToolResponses, b.onUpstreamSendErr)
		}
		if msg.ToolCallCancellation != nil && len(msg.ToolCallCancellation.IDs) > 0 {
			b.handleToolCancellation(msg.ToolCallCancellation.IDs)
		}
	}
}

func (b *Bridge) handleSetupComplete() {
	if b.cfg.OnSetupComplete != nil {
		b.cfg.OnSetupComplete(b)
	}
	if b.cfg.GreetingPrompt == "" {
		b.markSetupReady()
		return
	}
	b.logger.Debug("setup complete; sending greeting prompt")
	prompt := b.cfg.GreetingPrompt
	go func() {
		b.Forward("greeting prompt", func() error {
			return b.SendRealtime(genai.LiveSendRealtimeInputParameters{Text: prompt})
		})
		b.markSetupReady()
	}()
}

func (b *Bridge) handleSessionResumptionUpdate(u *genai.LiveServerSessionResumptionUpdate) {
	payload := map[string]any{
		"type":      "session_resumption_update",
		"resumable": u.Resumable,
	}
	if u.NewHandle != "" {
		payload["newHandle"] = u.NewHandle
	}
	if u.LastConsumedClientMessageIndex > 0 {
		payload["lastConsumedClientMessageIndex"] = u.LastConsumedClientMessageIndex
	}
	b.WriteJSON(payload)
}

func (b *Bridge) handleGoAway(g *genai.LiveServerGoAway) {
	timeLeftMs := g.TimeLeft.Milliseconds()
	b.logger.Info("upstream go_away received", "timeLeftMs", timeLeftMs)
	b.WriteJSON(map[string]any{
		"type":       "go_away",
		"timeLeftMs": timeLeftMs,
	})
}

func (b *Bridge) handleToolCancellation(ids []string) {
	b.recordToolCancellations(len(ids))
	b.logger.Info("tool calls cancelled", "ids", ids)
	if b.cfg.Tools != nil {
		b.cfg.Tools.Cancel(ids, b.WriteJSON)
		return
	}
	b.WriteJSON(map[string]any{"type": "tool_call_cancellation", "ids": ids})
}

func (b *Bridge) handleServerContent(content *genai.LiveServerContent) bool {
	if content.ModelTurn != nil {
		for _, part := range content.ModelTurn.Parts {
			if part == nil {
				continue
			}
			if part.Thought {
				if part.Text != "" {
					b.logger.Debug("thought", "runes", utf8.RuneCountInString(part.Text))
					b.WriteJSON(map[string]string{"type": "thought", "text": part.Text})
				}
				continue
			}
			if part.InlineData != nil {
				if !b.relayInlineMedia(part.InlineData) {
					return false
				}
				continue
			}
			if part.Text != "" {
				b.WriteJSON(map[string]string{"type": "transcript", "text": part.Text})
			}
		}
	}
	b.relayTranscription("input_transcript", content.InputTranscription)
	b.relayTranscription("output_transcript", content.OutputTranscription)
	if content.GroundingMetadata != nil {
		b.relayGroundingMetadata(content.GroundingMetadata)
	}

	if content.GenerationComplete {
		b.WriteJSON(map[string]string{"type": "generation_complete"})
	}
	if content.InteractionStatus != "" && content.InteractionStatus != genai.InteractionStatusUnspecified {
		b.WriteJSON(map[string]string{
			"type":   "interaction_status",
			"status": string(content.InteractionStatus),
		})
	}
	if content.Interrupted {
		b.turnInterrupted = true
		b.recordInterruptedTurn()
		b.logger.Debug("model turn interrupted", "audioChunks", b.turnAudioChunks, "audioBytes", b.turnAudioBytes)
		b.WriteJSON(map[string]string{"type": "interrupted"})
		b.gate.OnInterrupted()
	}
	if content.TurnComplete {
		b.recordTurnComplete()
		b.flushAudioTurnTelemetry()
		if b.cfg.EmitTurnComplete {
			b.WriteJSON(map[string]string{"type": "turn_complete"})
		}
		if b.gate.OnTurnComplete() {
			b.logger.Info("goodbye turn complete; closing session")
			b.Shutdown(websocket.CloseNormalClosure, "Session terminated")
			return false
		}
	}
	return true
}

func (b *Bridge) flushAudioTurnTelemetry() {
	if b.cfg.Mode != ModeAudio || b.turnAudioChunks == 0 {
		b.turnInterrupted = false
		return
	}
	mime := b.turnAudioMIME
	if mime == "" {
		mime = b.lastAudioMIME
	}
	sampleRate := ParsePCMSampleRate(mime)
	if sampleRate == 0 {
		sampleRate = DefaultPCMRateHz
	}
	// 16-bit mono PCM = 2 bytes per sample.
	approxMs := int64(b.turnAudioBytes) * 1000 / (int64(sampleRate) * 2)
	b.logger.Debug("model audio turn complete",
		"chunks", b.turnAudioChunks,
		"bytes", b.turnAudioBytes,
		"mimeType", mime,
		"sampleRate", sampleRate,
		"approxMs", approxMs,
		"interrupted", b.turnInterrupted,
	)
	b.turnAudioChunks = 0
	b.turnAudioBytes = 0
	b.turnAudioMIME = ""
	b.turnInterrupted = false
}

func (b *Bridge) relayInlineMedia(media *genai.Blob) bool {
	if len(media.Data) == 0 {
		return true
	}
	if b.cfg.Mode == ModeAudio {
		b.trackAudioChunk(media)
		if b.cfg.AudioDelivery == AudioDeliveryBase64JSON {
			if b.cfg.AudioConfigEventType != "" {
				b.ensureAudioConfig(media, true)
			} else {
				b.ensureAudioConfig(media, false)
			}
			mime := media.MIMEType
			if mime == "" {
				mime = "audio/pcm;rate=24000"
			}
			if err := b.ws.WriteJSON(map[string]any{
				"type":     "audio",
				"data":     base64.StdEncoding.EncodeToString(media.Data),
				"mimeType": mime,
			}); err != nil {
				b.Shutdown(0, "")
				return false
			}
			return true
		}
		b.ensureAudioConfig(media, true)
	} else {
		b.sendMediaConfigOnce(media)
	}
	if err := b.ws.WriteMessage(websocket.BinaryMessage, media.Data); err != nil {
		if b.ctx.Err() == nil {
			b.logger.Warn("writing media to browser", "err", err)
		}
		b.Shutdown(0, "")
		return false
	}
	return true
}

func (b *Bridge) trackAudioChunk(media *genai.Blob) {
	b.turnAudioChunks++
	b.turnAudioBytes += len(media.Data)
	if mime := strings.TrimSpace(media.MIMEType); mime != "" {
		b.turnAudioMIME = mime
	}
}

func (b *Bridge) ensureAudioConfig(media *genai.Blob, emitEvent bool) {
	mime := strings.TrimSpace(media.MIMEType)
	effectiveMIME := mime
	if effectiveMIME == "" {
		effectiveMIME = "audio/pcm;rate=24000"
	}
	sampleRate := ParsePCMSampleRate(effectiveMIME)
	if sampleRate == 0 {
		sampleRate = DefaultPCMRateHz
	}

	if b.lastAudioMIME == "" {
		b.lastAudioMIME = effectiveMIME
		b.logger.Debug("initial upstream audio format", "mimeType", effectiveMIME, "sampleRate", sampleRate)
		if emitEvent {
			b.emitAudioConfig(mime, sampleRate)
		}
		return
	}
	if mime != "" && mime != b.lastAudioMIME {
		b.logger.Warn("upstream audio MIME type changed mid-session",
			"prev", b.lastAudioMIME,
			"next", mime,
			"sampleRate", sampleRate,
		)
		b.lastAudioMIME = mime
		if emitEvent {
			b.emitAudioConfig(mime, sampleRate)
		}
	}
}

func (b *Bridge) emitAudioConfig(rawMIME string, sampleRate int) {
	evtType := b.cfg.AudioConfigEventType
	if evtType == "" {
		evtType = "media_config"
	}
	mime := "audio/pcm"
	if b.cfg.AudioConfigEventType != "" && rawMIME != "" {
		mime = rawMIME
	}
	b.WriteJSON(map[string]any{"type": evtType, "mimeType": mime, "sampleRate": sampleRate})
}

func (b *Bridge) relayTranscription(messageType string, transcription *genai.Transcription) {
	if transcription == nil || transcription.Text == "" {
		return
	}
	b.logger.Debug("transcript", "type", messageType, "chars", len(transcription.Text), "finished", transcription.Finished)
	var finished any = transcription.Finished
	if b.cfg.StringifyTranscriptFinished {
		finished = strconv.FormatBool(transcription.Finished)
	}
	b.WriteJSON(map[string]any{
		"type":     messageType,
		"text":     transcription.Text,
		"finished": finished,
	})
}

func (b *Bridge) relayGroundingMetadata(gm *genai.GroundingMetadata) {
	if gm == nil {
		return
	}
	payload := map[string]any{"type": "grounding_metadata"}
	hasData := false
	if len(gm.WebSearchQueries) > 0 {
		payload["webSearchQueries"] = gm.WebSearchQueries
		hasData = true
	}
	if len(gm.ImageSearchQueries) > 0 {
		payload["imageSearchQueries"] = gm.ImageSearchQueries
		hasData = true
	}
	if len(gm.GroundingChunks) > 0 {
		payload["groundingChunks"] = gm.GroundingChunks
		hasData = true
	}
	if gm.SearchEntryPoint != nil && (gm.SearchEntryPoint.RenderedContent != "" || len(gm.SearchEntryPoint.SDKBlob) > 0) {
		payload["searchEntryPoint"] = gm.SearchEntryPoint
		hasData = true
	}
	if !hasData {
		return
	}
	b.WriteJSON(payload)
}

func (b *Bridge) sendMediaConfigOnce(media *genai.Blob) {
	b.mediaConfigOnce.Do(func() {
		if b.cfg.Mode == ModeAudio {
			sampleRate := ParsePCMSampleRate(media.MIMEType)
			if sampleRate == 0 {
				sampleRate = DefaultPCMRateHz
			}
			evtType := b.cfg.AudioConfigEventType
			if evtType == "" {
				evtType = "media_config"
			}
			mime := "audio/pcm"
			if b.cfg.AudioConfigEventType != "" && media.MIMEType != "" {
				mime = media.MIMEType
			}
			b.WriteJSON(map[string]any{"type": evtType, "mimeType": mime, "sampleRate": sampleRate})
			return
		}
		codecs := DefaultVideoCodecs
		if sniff := SniffMP4(media.Data); len(sniff.Codecs) > 0 {
			codecs = strings.Join(sniff.Codecs, ", ")
		}
		b.WriteJSON(map[string]string{"type": "media_config", "mimeType": "video/mp4", "codecs": codecs})
	})
}

func (b *Bridge) clientLoop() {
	for b.ctx.Err() == nil {
		_, data, err := b.ws.ReadMessage()
		if err != nil {
			if b.ctx.Err() == nil && websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure, websocket.CloseNormalClosure) {
				b.logger.Warn("reading from browser", "err", err)
			}
			return
		}
		msg, ok := b.decodeClientFrame(data)
		if !ok {
			return
		}
		b.handleClientMessage(msg)
	}
}

func (b *Bridge) decodeClientFrame(data []byte) (ClientMessage, bool) {
	var msg ClientMessage
	err := json.Unmarshal(data, &msg)
	if err == nil {
		return msg, true
	}
	if b.cfg.AllowPlainTextFrames {
		return ClientMessage{Type: "text", Data: string(data)}, true
	}
	if b.ctx.Err() == nil {
		b.logger.Warn("reading JSON from browser", "err", err)
	}
	return ClientMessage{}, false
}

func (b *Bridge) handleClientMessage(msg ClientMessage) {
	switch msg.Type {
	case "ping":
		b.WriteJSON(map[string]string{"type": "pong"})
	case "control":
		if msg.Action == "terminate" {
			b.requestTerminate()
		}
	case "text":
		text := strings.TrimSpace(msg.Data)
		if text == "" {
			return
		}
		if b.cfg.MaxClientTextRunes > 0 {
			text = TruncateRunes(text, b.cfg.MaxClientTextRunes)
		}
		b.Forward("text", func() error {
			return b.SendRealtime(genai.LiveSendRealtimeInputParameters{Text: text})
		})
	case "audio":
		b.forwardAudio(msg)
	case "audio_stream_end":
		if b.gate.IsTerminating() {
			return
		}
		b.Forward("audio stream end", func() error {
			return b.SendRealtime(genai.LiveSendRealtimeInputParameters{AudioStreamEnd: true})
		})
	case "video":
		b.forwardVideoFrame(msg)
	case "tool_response", "tool_result":
		if b.cfg.Tools == nil || b.gate.IsTerminating() {
			return
		}
		if b.pageResults != nil {
			select {
			case b.pageResults <- msg:
			case <-b.ctx.Done():
			}
			return
		}
		b.completePageCall(msg)
	case "context_update":
		b.handleContextUpdate(msg)
	case "":
		// Ignore empty setup frames (for example "{}") sent by browser clients
		// whose default initialPayload targets NewDynamicHandler compatibility.
		return
	default:
		if b.cfg.OnCustomClientMessage != nil {
			b.cfg.OnCustomClientMessage(b, msg)
		}
	}
}

func (b *Bridge) pageResultLoop() {
	for {
		select {
		case <-b.ctx.Done():
			return
		case msg, ok := <-b.pageResults:
			if !ok {
				return
			}
			b.completePageCall(msg)
		}
	}
}

func (b *Bridge) completePageCall(msg ClientMessage) {
	if b.cfg.Tools == nil || b.gate.IsTerminating() {
		return
	}
	payload := msg.Response
	if payload == nil {
		payload = msg.Result
	}
	b.cfg.Tools.CompletePageCallWithOptions(
		msg.ID, msg.Name, payload, msg.Image, msg.ExecMs,
		b.WriteJSON, b.SendRealtime, b.SendToolResponses, b.onUpstreamSendErr,
		PageCallOptions{
			Scheduling:   msg.Scheduling,
			WillContinue: msg.WillContinue,
		},
	)
}

func (b *Bridge) handleContextUpdate(msg ClientMessage) {
	var cu genai.LiveClientContextUpdate
	hasUpdate := false

	if msg.SystemInstruction != nil {
		if !b.cfg.AllowClientSystemInstructionUpdate {
			b.logger.Warn("ignoring disallowed client context_update systemInstruction",
				"runes", utf8.RuneCountInString(*msg.SystemInstruction))
		} else if text := TruncateRunes(strings.TrimSpace(*msg.SystemInstruction), MaxSystemInstructionChars); text != "" {
			cu.SystemInstruction = &genai.Content{
				Parts: []*genai.Part{{Text: text}},
			}
			hasUpdate = true
		}
	}

	if msg.Tools != nil {
		if !b.cfg.AllowClientToolUpdate {
			b.logger.Warn("ignoring disallowed client context_update tools", "count", len(*msg.Tools))
		} else {
			pageDecls, rejected := DeclarationsFromPageTools(*msg.Tools, b.cfg.PageToolPolicy)
			if len(rejected) > 0 {
				b.WriteJSON(map[string]any{
					"type":  "tools_rejected",
					"tools": rejected,
				})
			}
			var decls []*genai.FunctionDeclaration
			decls = append(decls, b.cfg.ServerDeclarations...)
			decls = append(decls, pageDecls...)

			var tools []*genai.Tool
			if b.cfg.EnableGoogleSearch || len(decls) > 0 {
				tool := &genai.Tool{}
				if b.cfg.EnableGoogleSearch {
					tool.GoogleSearch = &genai.GoogleSearch{}
				}
				if len(decls) > 0 {
					tool.FunctionDeclarations = decls
				}
				tools = []*genai.Tool{tool}
			}
			cu.Tools = &genai.LiveClientContextUpdateTools{Tools: tools}
			hasUpdate = true
		}
	}

	if !hasUpdate {
		return
	}
	b.Forward("context update", func() error {
		return b.SendContextUpdate(cu)
	})
}

func (b *Bridge) requestTerminate() {
	b.logger.Info("client requested end of session; sending goodbye prompt")
	b.gate.RequestTerminate()
	b.Forward("goodbye prompt", func() error {
		return b.SendRealtime(genai.LiveSendRealtimeInputParameters{Text: b.cfg.GoodbyePrompt})
	})

	b.timersMu.Lock()
	defer b.timersMu.Unlock()
	if b.backstopTimer != nil {
		return
	}
	b.backstopTimer = time.AfterFunc(b.cfg.Timings.GoodbyeBackstop, func() {
		if b.ctx.Err() == nil {
			b.logger.Info("goodbye backstop expired; closing session")
		}
		b.Shutdown(websocket.CloseNormalClosure, "Session terminated")
	})
}

func (b *Bridge) forwardAudio(msg ClientMessage) {
	audio, err := base64.StdEncoding.DecodeString(msg.Data)
	if err != nil {
		b.logger.Warn("dropping audio chunk with invalid base64", "err", err)
		return
	}
	if !ValidRealtimeAudioMIME(msg.MimeType) {
		b.warnAudioMIME.Do(func() {
			b.logger.Warn("dropping audio with unsupported MIME type (want audio/pcm[;rate=N])", "mimeType", TruncateRunes(msg.MimeType, MaxLoggedValueRunes))
		})
		return
	}
	b.Forward("audio", func() error {
		return b.SendRealtime(genai.LiveSendRealtimeInputParameters{Audio: &genai.Blob{MIMEType: msg.MimeType, Data: audio}})
	})
}

func (b *Bridge) forwardVideoFrame(msg ClientMessage) {
	frame, err := base64.StdEncoding.DecodeString(msg.Data)
	if err != nil {
		b.logger.Warn("dropping video frame with invalid base64", "err", err)
		return
	}
	mimeType := msg.MimeType
	if mimeType == "" {
		mimeType = DefaultFrameMIME
	}
	if !RealtimeVideoMIMETypes[mimeType] {
		b.warnVideoMIME.Do(func() {
			b.logger.Warn("dropping video frames with unsupported MIME type (want image/jpeg or image/png)", "mimeType", TruncateRunes(mimeType, MaxLoggedValueRunes))
		})
		return
	}
	b.Forward("video frame", func() error {
		return b.SendRealtime(genai.LiveSendRealtimeInputParameters{Video: &genai.Blob{MIMEType: mimeType, Data: frame}})
	})
}
