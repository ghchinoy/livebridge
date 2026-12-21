# Live Wire Protocol & API Reference

Specification for the WebSocket wire protocol shared between **`github.com/ghchinoy/livebridge`** and **`@ghchinoy/livebridge`**.

> **Diátaxis navigation**
>
> - **Tutorial (First 60 Seconds):** [Quickstart](../README.md#quickstart)
> - **Explanation & Decision Guide:** [Developer Guide](developers-guide.md)
> - **WebSocket vs. WebRTC Best Practices:** [Choosing and Operating a Transport](ws-webrtc-best-practices.md)
> - **How-To Guides (Copy-Paste Patterns):** [Recipes](recipes.md)
> - **Reference (Framing & Close Codes):** *You are here*
> - **Design Record:** [ADR 0001 — Multi-Transport WebRTC & Full-Duplex Architecture](adr/0001-webrtc-live-interactions.md)

---

## 1. Transport & Security Envelope

| Control | Constant / Default | Purpose |
| :--- | :--- | :--- |
| Origin check | `OriginPolicy` (`ALLOWED_ORIGINS` + loopback dev) | Blocks cross-site HTTP & WebSocket upgrades (`403 Forbidden`) while allowing local Vite dev (`localhost:5173 -> localhost:8080`) |
| Setup frame cap | `16 MiB` (`MaxInitialConfigBytes`) | Accommodates a 2K `9:16` base64 custom avatar data URL + persona/grounding text in `NewDynamicHandler` |
| Setup read timeout | `10s` (`DefaultInitialConfigTimeout`) | Bounds how long `NewDynamicHandler` waits for the initial `SessionSpec` JSON frame before closing idle connections with `1008`; cleared immediately once received |
| Runtime frame cap | `8 MiB` (`MaxClientMessageBytes`) | Bounds 16 kHz PCM chunks, 1 FPS JPEG vision frames, and browser tool results |
| Session cap | `9m55s` (`DefaultSessionCap`) + `2s` grace | Emits `session_limit_reached` status and closes cleanly with `1000` before the 10-minute upstream cap |
| Goodbye backstop | `12s` (`DefaultGoodbyeBackstop`) | Bounds graceful farewell turns if `TurnComplete` never arrives |
| Tool timeout | `2m` (`DefaultToolTimeout`) | Bounds async server-side and page-relayed tool executions |
| HTTP server | `10s` `ReadHeaderTimeout`, `120s` `IdleTimeout` | Protects HTTP endpoints while leaving stream read/write timeouts unset for long-lived WebSockets |

### RFC 6455 WebSocket Close Codes

| Code | Reason | Meaning |
| :--- | :--- | :--- |
| `1000` | `"Session terminated"` | Clean user-requested end of session (`TerminateGate` farewell complete or backstop) |
| `1000` | `"Session limit reached"` | Proactive `9m55s` session cap reached |
| `1007` | `"Invalid session config"` | Malformed setup JSON, `ModeAvatar` on Gemini Developer API (`BackendGeminiAPI`), unknown avatar preset, square/undersized custom avatar, or upstream `400`/`404`/`1007` rejection |
| `1007` | `"Disallowed session override: ..."` | Client attempted to override disallowed `SessionSpec` field(s) when `RejectDisallowed: true` (closed pre-dial) |
| `1008` | `"Initial session config timeout"` | Upgraded `NewDynamicHandler` WebSocket did not send its initial `SessionSpec` JSON frame within `InitialConfigTimeout` (default `10s`) |
| `1008` | `"Upstream authentication failed"` / `"Upstream permission denied"` / *(upstream `1008` reason)* | Upstream Gemini Live rejected credentials, IAM permissions, or session policy during dial |
| `1009` | *(message too big)* | Frame exceeded `SetReadLimit` (`16 MiB` setup / `8 MiB` runtime) or upstream `1009` |
| `1013` | `"Upstream rate limit or quota exceeded"` / `"Upstream Gemini Live dial timed out"` / `"Upstream Gemini Live temporarily unavailable"` | Transient upstream `429`/`503`/`504`, dial timeout, or `1013` close (safe to retry with backoff) |
| `1011` | `"Failed to connect"` / `"Session disconnected"` | Unclassified upstream Gemini Live dial or stream error |

---

## 2. Client-to-Server Frames

### Initial Setup Frame (`NewDynamicHandler` only)

When connecting to an endpoint backed by `NewDynamicHandler`, the client sends one JSON `SessionSpec` object on `WebSocket.onopen` (handled automatically via `LiveSession.connect({ initialPayload, advertisePageTools })`).

By default, `DynamicHandlerConfig.ClientOverridePolicy` denies all policy-sensitive overrides on top of server `Defaults`—only `liveModel` / `liveLocation` (validated via `AllowedModels` / `AllowedLocations`) and `tools` (when `AllowPageTools: true`, filtered by `PageToolPolicy`) are honored unless the server explicitly opts in to specific override groups (`AllowMode`, `AllowAvatar`, `AllowVoiceAndLanguage`, `AllowSystemInstruction`, `AllowGroundingContext`, `AllowWelcomeMessage`, `AllowGoogleSearch`, `AllowToolCalling`, `AllowSamplingAndLimits`, `AllowVAD`, `AllowMediaResolution`, `AllowProactiveAudio`, `AllowThinking`, `AllowSessionResumption`). Disallowed overrides are logged as structured warnings and ignored, or rejected pre-dial with WebSocket `1007` when `ClientOverridePolicy.RejectDisallowed` is enabled:

```json
{
  "mode": "avatar",
  "avatarType": "preset",
  "avatarData": "Kira",
  "voiceName": "Kore",
  "languageCode": "en-US",
  "systemInstruction": "You are an architecture advisor.",
  "enableGoogleSearch": true,
  "proactiveAudio": true,
  "thinkingLevel": "LOW",
  "includeThoughts": true,
  "sessionResumption": true,
  "tools": [
    {
      "name": "set_node_status",
      "description": "Updates a node on the canvas.",
      "behavior": "NON_BLOCKING",
      "inputSchema": { "type": "object", "properties": { "node": { "type": "string" } } }
    }
  ]
}
```

Additional Gemini 4 Live (`v1beta`) `SessionSpec` fields:

| Field | Type / Values | Policy Gate & Notes |
| :--- | :--- | :--- |
| `thinkingBudget` | `int32` (`>= 0`) | `AllowThinking`. Token budget for thinking; mutually exclusive with `thinkingLevel` (fails pre-dial with `1007` if both are set or negative). |
| `thinkingLevel` | `"MINIMAL"` \| `"LOW"` \| `"MEDIUM"` \| `"HIGH"` | `AllowThinking`. Discrete thinking effort (case-insensitive); mutually exclusive with `thinkingBudget`. |
| `includeThoughts` | `bool` | `AllowThinking`. Enables streaming `part.Thought == true` parts as `"thought"` frames. |
| `sessionResumption` | `bool` | `AllowSessionResumption`. Requests upstream `session_resumption_update` handles (active on Gemini API `v1beta`; dormant on Vertex AI `v1beta1`). |
| `resumptionHandle` | `string` | `AllowSessionResumption`. Resumes a prior session from a previously issued `newHandle`. |
| `resumptionTransparent` | `bool` | `AllowSessionResumption`. Requests `lastConsumedClientMessageIndex` in resumption updates. |
| `tools[i].behavior` | `"BLOCKING"` \| `"NON_BLOCKING"` | `AllowPageTools` + `PageToolPolicy`. Controls whether a browser WebMCP tool runs synchronously or asynchronously (`NON_BLOCKING`). |
| `turnCoverage` | `"TURN_INCLUDES_ONLY_ACTIVITY"` \| `"TURN_INCLUDES_ALL_INPUT"` \| `"TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO"` | `AllowVAD`. Controls which realtime inputs join the user's turn. `TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO` is supported on Gemini API `v1beta` only and automatically omitted with a warning on Vertex AI `v1beta1` / `ModeAvatar`. |
| `mediaResolution` | `"MEDIA_RESOLUTION_LOW"` \| `"MEDIA_RESOLUTION_MEDIUM"` \| `"MEDIA_RESOLUTION_HIGH"` (or `"LOW"`/`"MEDIUM"`/`"HIGH"`) | `AllowMediaResolution`. Opt-in token-sampling cost knob for input frames (omitted by default; `HIGH` adds ~274 image tokens/frame). |

### Runtime Frames (`livebridge.ClientMessage`)

| `type` | Fields | Switchboard Action |
| :--- | :--- | :--- |
| `"audio"` | `mimeType` (`"audio/pcm;rate=16000"`), `data` (base64 Int16 LE) | Validates MIME, decodes base64, calls `SendRealtimeInput({Audio: Blob})` |
| `"audio_stream_end"` | — | Calls `SendRealtimeInput({AudioStreamEnd: true})` to flush server-side VAD immediately on mic mute/stop (skipped once `TerminateGate` is armed) |
| `"video"` | `mimeType` (`"image/jpeg"` \| `"image/png"`), `data` (base64) | Validates MIME, decodes base64, calls `SendRealtimeInput({Video: Blob})` |
| `"text"` | `data` (UTF-8 string) | Optional rune cap (`MaxClientTextRunes`), calls `SendRealtimeInput({Text})` |
| `"control"` | `action: "terminate"` | Arms `TerminateGate`, sends `GoodbyePrompt`, starts `GoodbyeBackstop` timer |
| `"tool_result"` / `"tool_response"` | `id`, `name`, `result` / `response`, optional `image` (PNG/JPEG data URL), `execMs`, `scheduling` (`"WHEN_IDLE"` \| `"INTERRUPT"` \| `"SILENT"`), `willContinue` (`bool`) | Requires an active `ToolRunner` with `AllowPageRelay: true` and a matching in-flight pending page call (unsolicited/duplicate frames are dropped); when `SeeVisualResults: true`, embeds the decoded PNG/JPEG inline in `FunctionResponse.Parts` for same-turn visual grounding (or injects `{Video: Blob}` before `SendToolResponse` when `VisualResultDelivery: VisualResultRealtimeVideo`), then calls `SendToolResponse`. `scheduling` is automatically omitted when deep thinking (`IsDeepThinking`) is active on `gemini-4-live`; `willContinue: true` keeps the pending call active for streaming tool responses. |
| `"context_update"` | optional `systemInstruction` (`string`), optional `tools` (`PageTool[]`) | Mid-session `Bridge.SendContextUpdate` (`ContextUpdateSession.SendContextUpdate(genai.LiveClientContextUpdate)`) update enforced by `ClientOverridePolicy.AllowSystemInstruction` and `AllowPageTools` + `PageToolPolicy`, preserving server-registered tools and Google Search (explicit `tools: []` clears browser page tools; omitted `tools` leaves existing tools unchanged). |
| `"ping"` | — | Replies `{"type": "pong"}` |

---

## 3. Server-to-Client Frames

### Binary Media Frames

Preceded once by `{"type": "media_config", ...}`, media streams down as raw binary WebSocket frames:

- **Audio (`ModeAudio`):** Signed 16-bit little-endian mono PCM at `sampleRate` (default `24000` Hz).
- **Avatar (`ModeAvatar`):** ISO BMFF fragmented MP4 (`ftyp`/`moov` + `moof`/`mdat`) with muxed H.264 video and AAC audio (`avc1.*, mp4a.40.2`).

### JSON Control Frames

| `type` | Fields | Description |
| :--- | :--- | :--- |
| `"session_info"` | `mode`, `model`, `location`, optional `rejectedOverrides` (`string[]`) | Emitted when `Bridge.Run()` starts (`EmitSessionInfo: true`); includes `rejectedOverrides` when `ClientOverridePolicy` drops disallowed client overrides |
| `"overrides_rejected"` | `fields` (`string[]`) | Emitted when `DisableSessionInfo: true` and `ClientOverridePolicy` drops disallowed client overrides |
| `"media_config"` | `mimeType` (`"audio/pcm"` \| `"video/mp4"`), `sampleRate` or `codecs` | Emitted once before binary media; fMP4 `codecs` are sniffed via `SniffMP4` |
| `"input_transcript"` | `text`, `finished` (`bool`) | User speech transcription (partials replace active user bubble) |
| `"output_transcript"` | `text`, `finished` (`bool`) | Model speech transcription (partials concatenate onto active assistant bubble) |
| `"transcript"` | `text` | Complete text part from `ModelTurn.Parts` (`part.Thought == false`) |
| `"thought"` | `text` | Model reasoning part from `ModelTurn.Parts` (`part.Thought == true`), separated from `"transcript"` |
| `"interrupted"` | — | User barged in; client flushes PCM/MSE buffers and marks partial turn `—` |
| `"turn_complete"` | — | Model turn finished (`EmitTurnComplete: true`) |
| `"generation_complete"` | — | Upstream model generation finished for the current turn |
| `"interaction_status"` | `status` (`"IN_PROGRESS"` \| `"IDLE"`) | Upstream interaction lifecycle state for thinking / async tool turns |
| `"session_resumption_update"` | `resumable` (`bool`), optional `newHandle` (`string`), optional `lastConsumedClientMessageIndex` (`number`) | Upstream session resumption checkpoint emitted when `sessionResumption` is enabled |
| `"go_away"` | `timeLeftMs` (`number`) | Upstream disconnect warning giving milliseconds remaining before connection closure |
| `"tool_call"` | `id`, `name`, `args`, optional `result` | Server tool completion (`result` set) or browser-relayed invocation (`result` omitted) |
| `"tool_call_cancellation"` | `ids` (`string[]`), optional `reason` | Cancels in-flight server or browser tool calls on barge-in or timeout |
| `"tool_timing"` | `id`, `name`, `roundTripMs`, `execMs` | Emitted after page-relayed tools complete (`EmitTiming: true`) |
| `"tools_rejected"` | `tools` (`string[]`) | Reports any browser-advertised tools dropped by `PageToolPolicy` |
| `"proactive_alert"` | Application-defined (`id`, `source`, `summary`, ...) | Browser payload returned by `FormatAlert` alongside an upstream alert prompt |
| `"status"` | `error: "session_limit_reached"`, `message: "session_limit_reached"` | Announces impending `9m55s` session cap closure |
| `"pong"` | — | Heartbeat response to `"ping"` |

---

## 4. Brokered Direct WebRTC (`livebridge/interactions`)

`github.com/ghchinoy/livebridge/interactions` brokers browser WebRTC sessions against the Gemini Live Interactions API (`v1beta`, `gemini-live-duplex-1` and `gemini-live-1`, `GEMINI_API_KEY`; Gemini Developer API only). See [WebSocket vs. WebRTC Best Practices](ws-webrtc-best-practices.md) and [ADR 0001](adr/0001-webrtc-live-interactions.md) for wire invariants and billing behavior.

### HTTPS Control Plane (`NewWebRTCHandler`)

Mount `h := interactions.NewWebRTCHandler(cfg)` on both `<base>` and `<base>/`. All responses carry `Cache-Control: no-store` and enforce `OriginPolicy`, `ClientOverridePolicy`, `ClientDuplexPolicy`, `AllowedModels`, and `PageToolPolicy`.

| Endpoint | Auth | Request Body | Response (`200 OK`) |
| :--- | :--- | :--- | :--- |
| `POST <base>` | `OriginPolicy` (+ optional `livebridge/auth`) | Flattened `SessionSpec` + `{ offerSdp?, backchannel?, interruption?, silentSeedInput?, enableVisualHud?, greetFirst?, standbyIdleTimeoutSeconds? }` | `{ interactionId, model, answerSdp?, authToken?, webrtcUrl?, sessionToken, expiresAt, serverTools?, toolsRejected?, warnings?, toolEndpoint?, reconnectEndpoint?, closeEndpoint? }` |
| `POST <base>/reconnect` | `X-Livebridge-Session` or `Authorization: Bearer <sessionToken>` | `{ interactionId?, offerSdp }` | `{ interactionId, answerSdp }` |
| `POST <base>/tools` | Same HMAC `sessionToken` (requires `Registry != nil`) | `{ interactionId?, callId?, name, args? }` | `{ callId, name, isError, result }` |
| `DELETE <base>` | Same HMAC `sessionToken` | Optional `{ interactionId? }` | `{"revoked": true}` |

### Dual `"events"` DataChannel Summary

1. **Client-created `"events"` (`id=0`, outbound JSON):**
   - `input.video.append` (`stream_id: "media"` for 1 FPS `VisionCapture` JPEGs, or `stream_id: "hud"` for `VisualHudChannel` cue bursts; raw JPEG capped at `Math.floor((pc.sctp?.maxMessageSize ?? 65536) * 0.72)`).
   - `function_result` (browser `WebmcpToolHost` and Go `POST /tools` relay results).
   - `interaction.complete` (session teardown; `input.audio.stop` is **never** sent on `gemini-live-duplex-1` because it stalls inference).
   - `interaction.update` (only accepted upstream when the broker explicitly opts into `AllowTrustedAPIKeySDPProxy: true`).
2. **Server-initiated `"events"` (`id=1`, inbound binary UTF-8 JSON / batched `{"events": [...]}`):**
   - `output.transcript.start` / `output.transcript.delta` / `output.transcript.stop` (keyed by `transcript_id` + `source` into `TranscriptAssembler` and `RollingCaptionAssembler`).
   - `function_call` (dispatched concurrently to `POST <base>/tools` for server tools or `WebmcpToolHost` for page tools).
   - `usage` (per-leg `total_audio_seconds`, `total_audio_video_seconds`, token, and search counts accumulated across warm reconnect legs).
   - `interaction.requires_reconnection` / `interaction.disconnect` (triggers warm `POST <base>/reconnect` on the same `interactionId`).
