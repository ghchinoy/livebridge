# ADR 0002: Server-to-Server Live Interactions WebSocket Transport for Telephony & SIP Bridges

- **Status:** Proposed (RFC backed by Spike S1 + Exp 26 empirical validation)
- **Date:** 2026-12-27
- **Tracking:** `livebridge-di1` (Follow-up Mode B deferred from [ADR 0001 §2.1](0001-webrtc-live-interactions.md#21-mode-a-epic-10-brokered-direct-webrtc-vs-mode-b-follow-up-server-ws))
- **Scope:** Server-to-server Go client for `wss://generativelanguage.googleapis.com/v1beta/interactions/live` (`gemini-live-duplex-1` and `gemini-live-1`)

---

## 1. Context

`livebridge` currently supports two browser-facing transports:
1. **`BidiGenerateContent` WebSocket switchboard** (`Bridge` + `NewFixedHandler`/`NewDynamicHandler`) for Vertex AI `v1beta1` and Gemini API `v1beta` turn-based voice/avatar sessions.
2. **Brokered Direct WebRTC** (`livebridge/interactions.NewWebRTCHandler` + `LiveWebRTCTransport`) for browser-to-Google full-duplex `gemini-live-duplex-1` sessions.

Non-browser telephony gateways—such as **Twilio Media Streams**, **Telnyx**, **Asterisk/FreeSWITCH**, or **SIP B2BUAs**—stream **8 kHz ITU-T G.711 μ-law** (or linear PCM) directly into a Go backend with no browser `RTCPeerConnection` available. They need a Go server-to-server transport for `gemini-live-duplex-1` over the **Live Interactions WebSocket API** (`wss://generativelanguage.googleapis.com/v1beta/interactions/live`).

---

## 2. Empirical Wire Requirements (Spike S1 & Exp 26)

Live probing against `v1beta/interactions/live` (`livebridge-tests` Spike S1 + Exp 26 PSTN 8 kHz G.711 μ-law shootout) established four non-negotiable invariants that any Go client must enforce:

### 2.1 Handshake & First-Frame Contract
- **Endpoint:** `wss://generativelanguage.googleapis.com/v1beta/interactions/live`
- **Auth:** `x-goog-api-key: <GEMINI_API_KEY>` HTTP upgrade header (server-to-server) or `?auth_token=auth_tokens/...` query parameter.
- **First Frame:** Must be `{"event_type": "interaction.create", ...}` (reusing `interactions.CreateRequest` with `store: false` and 1-element `speech_config` array) or `{"event_type": "interaction.connect", "interaction_id": "..."}`. Sending `input.audio.append` before `interaction.create` closes immediately with WS `1007`.

### 2.2 Mandatory Continuous 100 ms Zero-PCM Silence Pump (`gemini-live-duplex-1`)
- Halting `input.audio.append` after user speech causes `gemini-live-duplex-1` to drain 4 residual silent frames (`160 ms`, `0` voiced frames) and enter a **hard inference stall ("zombie socket") for >70 seconds** with no reply, error, or close frame.
- `100 ms` (`3,200 B` @ 16 kHz s16le mono), `200 ms`, and `500 ms` cadences all work, with **`100 ms`** providing the best balance of barge-in responsiveness without trailing quantization delay.
- **Design requirement:** Whenever `IsDuplexModel(model)` is true, the Go client MUST automatically drive a continuous `100 ms` silence pump (injecting zero-PCM `input.audio.append` frames whenever the caller has not written audio within the tick window—including during mute, hold, or upstream VAD silence). Explicit `input.audio.stop` flushes the active turn cleanly when closing a non-continuous session.

### 2.3 Model-Aware Output Framing & Playback Queue Policy
On the **exact same** `v1beta/interactions/live` endpoint, output audio timing differs fundamentally by model:

| Metric | `gemini-live-duplex-1` | `gemini-live-1` |
| :--- | :---: | :---: |
| **Stream Topology** | Continuous full-duplex clock (silence + voiced) | Turn-gated bursty speech |
| **Frame Size (`24 kHz` s16le)** | **`40 ms`** (`1,920 B`) | **`240 ms`** (`11,520 B` — 6× larger) |
| **Voiced-Burst Lead (`VoicedBurstMaxLead`)** | **`107 ms`** | **`1,472 ms`** (`1.52×–1.82×` realtime) |
| **`output.interrupted` Emitted?** | `false` (fades out acoustically in ~`515 ms`) | **`true`** (requires immediate client buffer flush) |
| **Recommended Playback Buffer** | Shallow `120–250 ms` jitter buffer (do not flush on VAD) | `>=1.5 s` buffer + **hard flush on `output.interrupted`** (capping at `250 ms` drops `2,432 ms` of speech) |

### 2.4 PSTN 8 kHz G.711 μ-law Performance Baseline (Exp 26)
- Upsampling PSTN-bandlimited (`300–3400 Hz`) 8 kHz G.711 μ-law → 16 kHz PCM over `v1beta/interactions/live` achieved **100% pass rate (7/7 assertions)** and **`0%` False Barge-In Rate** through `"mm-hmm"` / `"yeah, go on"` backchannels (`1,593 ms` TTFA, `1,494 ms` barge-in stop), whereas turn-based `gemini-live-1` over Bidi WS suffered `100%` FBR.
- Browser / native WebRTC gateways remain ~`200 ms` faster (`1,372 ms` TTFA, `1,303 ms` barge-in stop) and should remain preferred when WebRTC is available.

---

## 3. Proposed Go Package & API Shape (Zero New Dependencies)

Place the transport directly inside **`github.com/ghchinoy/livebridge/interactions`** (avoiding a separate Go module; `github.com/gorilla/websocket` is already a root dependency and `CreateRequest`, `BuildInteractionRequest`, `DuplexOptions`, `SteeringBlock`, and `IsDuplexModel` live here):

```go
// LiveDialConfig configures a server-to-server Live Interactions WebSocket session.
type LiveDialConfig struct {
    Client              *Client              // APIKey + BaseURL (https://... -> wss://...)
    Create              *CreateRequest       // Sent as first "interaction.create" frame
    InteractionID       string               // Optional: resume via "interaction.connect" instead of Create
    SilencePumpInterval time.Duration        // Default 100ms when IsDuplexModel(model); <0 disables
    Dialer              *websocket.Dialer    // Optional custom dialer
    Logger              *slog.Logger
}

// LiveOutputPolicy summarizes model-aware output playback expectations for
// telephony/gateway consumers.
type LiveOutputPolicy struct {
    ContinuousClock      bool          // true for gemini-live-duplex-*
    ExpectedFrameDur     time.Duration // 40ms (duplex) vs 240ms (live-1)
    RecommendedJitterBuf time.Duration // 200ms (duplex) vs 1500ms (live-1)
    FlushOnInterrupted   bool          // false (duplex) vs true (live-1)
}

// LiveEvent represents a decoded inbound event from v1beta/interactions/live.
type LiveEvent struct {
    EventType     string
    InteractionID string
    AudioPCM24k   []byte         // Decoded from output.audio.append
    Transcript    *TranscriptDelta
    ToolCall      *LiveToolCall  // output.tool_call / function_call
    Interrupted   bool           // output.interrupted (non-duplex models)
    Usage         map[string]any // usage or interaction.status_update.usage
    Raw           map[string]any
}

// LiveConn manages a serialized, keepalive-protected server-to-server
// v1beta/interactions/live WebSocket session.
type LiveConn struct { ... }

func DialLive(ctx context.Context, cfg LiveDialConfig) (*LiveConn, error)
func (c *LiveConn) InteractionID() string
func (c *LiveConn) OutputPolicy() LiveOutputPolicy
func (c *LiveConn) SendPCM16k(pcm []byte) error
func (c *LiveConn) SendVideoJPEG(jpeg []byte, streamID string) error
func (c *LiveConn) SendToolResult(callID, name string, result map[string]any) error
func (c *LiveConn) SendUpdate(patch map[string]any) error // API-key interaction.update
func (c *LiveConn) Receive(ctx context.Context) (LiveEvent, error)
func (c *LiveConn) Close() error
```

### Key Implementation Invariants
1. **Serialized writes + silence pump:** A single `writeMu` protects all `gorilla/websocket` writes. `SendPCM16k` updates an atomic `lastAudioWriteNano` timestamp; the background `100 ms` pump emits a pre-allocated 3,200-byte zero-PCM `input.audio.append` frame only when no caller audio was written during the interval.
2. **Idempotent teardown (`sync.Once`):** `Close()` stops the silence pump, best-effort sends `interaction.complete`, and closes the underlying WebSocket connection—mirroring `Bridge.Shutdown`.
3. **Privacy-safe logging:** Never log transcripts, prompts, API keys, or tool payloads; log event counts, frame bytes, and durations only.
4. **Optional `FuncRegistry` runner helper:** Follow-up helper `(*LiveConn).DispatchToolCall(ctx, reg, call)` can reuse `livebridge.FuncRegistry` (with `ToolCallContext{SessionID: id, InteractionID: id, CallID: call.ID, ToolName: call.Name, Transport: "interactions_ws"}` and `FuncRegistry.Use` OTel middleware!).

---

## 4. Non-Goals (Keep Core Thin)

- **No SIP / RTP / Twilio SDK dependencies in `livebridge`:** Codec transcoding (`8 kHz` G.711 μ-law ↔ `16 kHz`/`24 kHz` PCM) and provider-specific webhook framing belong in consumer apps or a standalone telephony example in `livebridge-examples` (with a small optional stdlib μ-law helper only if multiple samples need it).
- **No browser-facing SDP/UDP proxying:** Browser clients continue to use Mode A (`NewWebRTCHandler` + `LiveWebRTCTransport`).

---

## 5. Next Steps

1. Review and approve the `interactions.DialLive` / `LiveConn` API surface above.
2. Scope implementation + unit/mock-WS tests (covering `interaction.create` first-frame ordering, `100 ms` silence-pump keepalive, batched event unpacking, `OutputPolicy()`, and `FuncRegistry` tool dispatch) into a subsequent minor release (`v0.18.0`).
