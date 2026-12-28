# ADR 0002: Server-to-Server Live Interactions WebSocket Transport for Telephony & SIP Bridges

- **Status:** Accepted (RFC reviewed & approved; pending live wire verification of `interaction.connect` and `interaction.complete` before `v0.18.0` implementation)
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
- **First Frame:** Must be `{"event_type": "interaction.create", ...}` (reusing `interactions.CreateRequest` with `store: false` and 1-element `speech_config` array) or an `interaction.connect` frame. Sending `input.audio.append` before the first handshake frame closes immediately with WS `1007`.
  - **Pre-implementation wire check:** Phase 2 probing confirmed `{"event_type": "interaction.connect", "interaction_id": "..."}` is rejected with WS `1007` (`Unknown parameter 'interaction_id'`). Verify exact `interaction.connect` fields live (e.g., `id` with `x-goog-api-key` vs. empty/token-bound payload with `?auth_token=`) before shipping reconnect support.

### 2.2 Mandatory Continuous 100 ms Zero-PCM Silence Pump (`gemini-live-duplex-1`)
- Halting `input.audio.append` after user speech causes `gemini-live-duplex-1` to drain 4 residual silent frames (`160 ms`, `0` voiced frames) and enter a **hard inference stall ("zombie socket") for >70 seconds** with no reply, error, or close frame.
- `100 ms` (`3,200 B` @ 16 kHz s16le mono), `200 ms`, and `500 ms` cadences all work, with **`100 ms`** providing the best balance of barge-in responsiveness without trailing quantization delay.
- **Design requirement:** Whenever `IsDuplexModel(model)` is true, the Go client MUST automatically drive a continuous `100 ms` silence pump using **byte-budget accounting** (targeting `3,200 B` per `100 ms` window at `16 kHz` s16le mono and padding any shortfall with zero-PCM, rather than skipping the entire tick whenever any packet was sent—which would under-feed `duplex-1` on telephony gateways emitting `20 ms` / `640 B` frames or intermittent comfort noise every `80–90 ms`). Explicit `SendAudioStop()` (`input.audio.stop`) flushes the active turn cleanly when closing a non-continuous session.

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
    AuthToken           string               // Optional: ephemeral ?auth_token= dial instead of x-goog-api-key
    Create              *CreateRequest       // Sent as first "interaction.create" frame
    InteractionID       string               // Optional: resume via "interaction.connect" instead of Create
    SilencePumpInterval time.Duration        // Default 100ms when IsDuplexModel(model); <0 disables
    ReceiveBufferSize   int                  // Bounded readLoop channel capacity (default e.g. 64)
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
    AudioPCM24k   []byte             // Decoded from output.audio.append
    Transcript    *TranscriptDelta   // Source resolved via internal transcript_id -> source map
    Grounding     *GroundingMetadata // Mirrored from step.delta google_search_call / google_search_result
    ToolCall      *LiveToolCall      // output.tool_call / function_call
    Interrupted   bool               // output.interrupted (non-duplex models)
    Usage         map[string]any     // usage or interaction.status_update.usage
    Raw           map[string]any
}

// LiveConn manages a serialized, keepalive-protected server-to-server
// v1beta/interactions/live WebSocket session.
type LiveConn struct { ... }

func DialLive(ctx context.Context, cfg LiveDialConfig) (*LiveConn, error)
func (c *LiveConn) InteractionID() string
func (c *LiveConn) OutputPolicy() LiveOutputPolicy
func (c *LiveConn) SendPCM16k(pcm []byte) error
func (c *LiveConn) SendAudioStop() error // Explicit input.audio.stop turn flush
func (c *LiveConn) SendVideoJPEG(jpeg []byte, streamID string) error
func (c *LiveConn) SendToolResult(callID, name string, result map[string]any) error
func (c *LiveConn) SendUpdate(patch map[string]any) error // API-key interaction.update
func (c *LiveConn) Receive(ctx context.Context) (LiveEvent, error)
func (c *LiveConn) Close() error
```

### Key Implementation Invariants
1. **Serialized writes + byte-budget silence pump:** A single `writeMu` protects all `gorilla/websocket` writes. `SendPCM16k` adds `len(pcm)` to a window byte counter (capped to bounded burst credit so normal `5 × 20 ms` = `3,200 B` emits zero padding while intermittent `20 ms` / `640 B` frames pad the `2,560 B` shortfall, aligned to 2-byte s16le samples). This guarantees `duplex-1` always receives `~1.0×` realtime audio regardless of upstream telephony packetization.
2. **Internal `readLoop` goroutine for `Receive(ctx)`:** Never call `SetReadDeadline` on `gorilla/websocket.Conn` to implement per-call `ctx` cancellation (a read timeout permanently poisons a `gorilla/websocket` socket). Instead, run a single internal `readLoop` goroutine that reads frames, unpacks batched `events[]` arrays, resolves stateful fields, and delivers `LiveEvent`s over a bounded channel while selecting on `c.done` so `Close()` cleanly terminates the goroutine without leaking. `Receive(ctx)` selects on the channel, `c.done`, and `ctx.Done()`.
3. **Stateful `transcript_id → source` resolution & `step.delta` grounding parity:** On Interactions WS, `output.transcript.delta` omits `source` (`"user"` | `"model"`), which is only carried on `output.transcript.start`. `readLoop` maintains a bounded `transcriptSources` map (evicting on `output.transcript.complete` and capping total entries on long calls) so `LiveEvent.Transcript.Source` is always populated. `readLoop` also parses `step.delta` (`google_search_call` → `WebSearchQueries`, `google_search_result` → `SearchEntryPoint` / any `uri`+`title` chunks) into `LiveEvent.Grounding` for parity with `v0.17.0` `LiveWebRTCTransport`.
4. **Idempotent teardown (`sync.Once`):** `Close()` cancels `c.done`, stops the silence pump, optionally sends a graceful close frame (verify live whether `interaction.complete` is accepted on `v1beta/interactions/live` before emitting it), and closes the underlying WebSocket connection—mirroring `Bridge.Shutdown`.
5. **Privacy-safe logging:** Never log transcripts, prompts, API keys, auth tokens, or tool payloads; log event counts, frame bytes, and durations only.
6. **Optional `FuncRegistry` runner helper:** Follow-up helper `(*LiveConn).DispatchToolCall(ctx, reg, call)` can reuse `livebridge.FuncRegistry` (with `ToolCallContext{SessionID: id, InteractionID: id, CallID: call.ID, ToolName: call.Name, Transport: "interactions_ws"}` and `FuncRegistry.Use` OTel middleware!).

---

## 4. Non-Goals (Keep Core Thin)

- **No SIP / RTP / Twilio SDK dependencies in `livebridge`:** Codec transcoding (`8 kHz` G.711 μ-law ↔ `16 kHz`/`24 kHz` PCM) and provider-specific webhook framing belong in consumer apps or a standalone telephony example in `livebridge-examples` (with a small optional stdlib μ-law helper only if multiple samples need it).
- **No browser-facing SDP/UDP proxying:** Browser clients continue to use Mode A (`NewWebRTCHandler` + `LiveWebRTCTransport`).

---

## 5. Next Steps

1. Run two quick live wire probes against `wss://generativelanguage.googleapis.com/v1beta/interactions/live` before coding:
   - Exact `interaction.connect` fields (`id` with API key vs. token-bound empty payload with `?auth_token=`).
   - Whether `interaction.complete` is accepted on the live WebSocket or closes with `1007`.
2. Implement `interactions.DialLive` / `LiveConn` + unit/mock-WS tests (covering `interaction.create` first-frame ordering, byte-budget `100 ms` silence-pump padding on `20 ms` frames, `readLoop` batched `events[]` unpacking + safe `Receive(ctx)` cancellation, `transcript_id → source` resolution, `step.delta` grounding parity, `SendAudioStop()`, `OutputPolicy()`, and `FuncRegistry` tool dispatch) for **`v0.18.0`**.
