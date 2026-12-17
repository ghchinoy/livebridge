# ADR 0001: Multi-Transport WebRTC & Full-Duplex Architecture (`gemini-live-duplex-1`)

- **Status:** Accepted (All 4 decision boxes settled by Batch 1 + Batch 2 empirical probes)
- **Date:** 2026-12-16
- **Tracking:** `livebridge-sjc` (Epic 9) → `livebridge-qgc` (Epic 10)
- **Scope:** Public Gemini Live Interactions API (`v1beta`, `gemini-live-duplex-1` and `gemini-live-1`)

---

## 1. Context

`livebridge` currently provides a hardened **WebSocket switchboard** (`Bridge`, `NewFixedHandler`, `NewDynamicHandler`) paired with a zero-dependency browser/Lit client (`LiveSession`, `LiveSocketClient`, `browser/dist/livebridge.esm.js`) targeting the turn-based `BidiGenerateContent` WebSocket protocol.

Google's full-duplex audio-visual model **`gemini-live-duplex-1`** runs exclusively on the **Live Interactions API (`v1beta`)** (`BidiGenerateContent` rejects it with WS `1007`), with **WebRTC** (`POST /v1beta/interactions/{id}:webrtc`) as its primary browser transport and **WebSocket** (`WSS /v1beta/interactions/live`) for server-to-server workloads.

Proxying full-duplex browser audio through Go over WebSocket adds latency, discards native browser AEC / Opus RTP jitter buffering / silence framing, forces manual 100 ms zero-PCM keepalives and shallow (~250 ms) client playback buffers, and complicates Cloud Run deployments if UDP termination were attempted in Go (Cloud Run ingress is HTTP/HTTPS/WebSocket only).

### Goals
1. **Zero-friction developer ergonomics:** Developers switch between WebSocket (`BidiGenerateContent`) and WebRTC (`gemini-live-duplex-1`) with a single `transport` option on `LiveSession` / `LiveSessionController`, keeping familiar hooks (`transcript`, `micRms`, `toggleMic()`, `toggleCamera()`, `toggleScreenShare()`, `WebmcpToolHost`, `terminate()`).
2. **Clean componentization & zero new runtime dependencies:** Keep core `@ghchinoy/livebridge` and `browser/dist/livebridge.esm.js` dependency-free (standard browser `RTCPeerConnection`, `AudioContext`/`AnalyserNode`, `<canvas>`). Keep Go free of WebRTC/CGO media-plane dependencies.
3. **Preserve `livebridge` security guardrails:** Master `GEMINI_API_KEY` never leaves the Go server; `OriginPolicy`, `ClientOverridePolicy` (safe default-deny), `AllowedModels`, `PageToolPolicy`, and `livebridge/auth` apply identically across transports.
4. **Backend extensibility:** Live Interactions (`gemini-live-duplex-1`, `gemini-live-1`) is currently available on the Gemini Developer API (`v1beta`, `GEMINI_API_KEY`). Keep the transport and broker abstractions cleanly extensible so if additional backends (such as Vertex AI) add Live Interactions or Duplex support in the future, they can slot in without breaking public Go/TS signatures.

---

## 2. Settled Architectural Decisions (Batch 1 Empirical Validation)

### 2.1 Mode A (Epic 10): Brokered Direct WebRTC vs. Mode B (Follow-Up): Server WS

```
Existing WebSocket Switchboard (BidiGenerateContent — Vertex AI & Gemini API):
  Browser (LiveSession -> LiveSocketTransport)
     │  WSS (PCM / fMP4 / JSON)
     ▼
  Go Server (NewFixedHandler / NewDynamicHandler -> Bridge)
     │  WSS (BidiGenerateContent)
     ▼
  Gemini Live API

Mode A — Brokered Direct WebRTC (Live Interactions v1beta — Epic 10):
  Browser (LiveSession -> LiveWebRTCTransport)
     ├── 1. HTTPS POST /api/live/duplex  ──► Go Server (livebridge/interactions)
     │      (OriginPolicy, auth, policy,     ├── enforces Defaults & ClientOverridePolicy
     │       optional SDP proxy)             ├── POST /v1beta/interactions (store: false)
     │                                       └── POST .../auth_tokens (API key stays on server)
     ├── 2. Direct WebRTC (Opus RTP + dual "events" DC) ─────────────► Google :webrtc
     └── 3. Optional HTTPS POST /api/live/duplex/tools ──► Go FuncRegistry (HMAC-scoped)
```

- **Mode A (Epic 10)** is the primary browser experience for `gemini-live-duplex-1` and `gemini-live-1` over WebRTC, fully compatible with Cloud Run HTTPS ingress.
- **Mode B (Follow-Up)** — a server-to-server Go `InteractionsBridge` over `WSS /v1beta/interactions/live` (100 ms zero-PCM keepalive, batched frame unpacking, warm reconnect, and API-key `interaction.update` custom-tool `AlertBus` injection) — is intentionally deferred to a clean follow-up epic so Mode A ships without delaying browser developers.

### 2.2 TypeScript `LiveTransport` Seam & `session.capabilities`

- Extract a first-class **`LiveTransport`** interface ([`ts/live-transport.ts`](../../ts/live-transport.ts)) and **`LiveSocketTransport`** adapter wrapping [`LiveSocketClient`](../../ts/live-socket.ts) + `PcmMic` + `PcmPlayer` + `Fmp4Player` + `VisionCapture`.
- [`LiveSession`](../../ts/live-session.ts) delegates transport operations through `LiveTransport` while **preserving `session.socket`** for 100% backwards compatibility.
- Expose **`session.capabilities`** (`LiveSessionCapabilities`):
  ```ts
  export interface LiveSessionCapabilities {
    transport: 'websocket' | 'webrtc';
    fullDuplex: boolean;
    supportsTextInput: boolean;
    supportsAvatar: boolean;
    supportsContextUpdate: boolean;
    supportsVisualHud: boolean;
  }
  ```
  UIs can adaptively hide/disable unsupported controls (for example, hiding a text composer on `gemini-live-duplex-1`, where mid-session text `input` is rejected with `invalid_request`).

### 2.3 Dual `"events"` DataChannel & Wire Interop Contract

Empirical probing against `POST /v1beta/interactions/{id}:webrtc` established five non-negotiable wire invariants for `LiveWebRTCTransport`:
1. **Dual `"events"` DataChannels:** The client creates `pc.createDataChannel('events')` (`id=0`) for outbound JSON (`input.video.append`, `function_result`, `interaction.complete`), **and** must attach `pc.addEventListener('datachannel', ...)` for the separate server-initiated `"events"` channel (`id=1`), which delivers all server JSON events as **binary UTF-8 frames** (`ArrayBuffer`/`Blob`/`string`).
2. **Batched Event Framing:** Unpack both single JSON objects and batched `{"events": [...]}` envelopes on every DataChannel message.
3. **SDP Candidate Normalization:** Google's `:webrtc` answer emits ICE candidates with empty foundations (`a=candidate: 1 udp ...`) and non-standard `ssltcp` transport lines (`a=candidate: 1 ssltcp ... 443`). Provide a pure, zero-dependency `normalizeWebRTCAnswerSdp()` helper that strips `ssltcp` and synthesizes RFC 8839 foundation tokens whenever needed for cross-browser / strict-parser interop.
4. **No `output.interrupted` or `input.audio.stop` on `duplex-1`:** Never hard-flush remote audio on client VAD, and map `stopMic()` / `toggleMic()` to `track.enabled = false` rather than sending `input.audio.stop` (which silently stalls inference). Ignore empty `step.start` / `step.stop` wrappers.
5. **Multi-Leg Usage Accumulation:** On `interaction.requires_reconnection` → `interaction.disconnect` → warm reconnect using the same `interaction.id`, `output.audio.start` is not re-emitted and `total_audio_seconds` / `total_audio_video_seconds` **reset per leg**. `LiveWebRTCTransport` must accumulate committed prior-leg usage across reconnects.

### 2.4 Full-Duplex Transcripts, `RollingCaptionAssembler` & `VisualHudChannel`

- **Concurrent ID-Keyed [`TranscriptAssembler`](../../ts/transcript-assembler.ts):** Extend `TranscriptAssembler` with `startStreamTurn(id, role)`, `appendStreamDelta(id, text, isInterim)`, and `stopStreamTurn(id)` so simultaneous user + model utterances update their own bubbles immutably in `TranscriptItem[]` without clobbering each other, preserving 100% compatibility with existing UIs and turn-based `BidiGenerateContent`.
- **`RollingCaptionAssembler`** ([`ts/rolling-captions.ts`](../../ts/rolling-captions.ts)): Export an opt-in 3-row rolling caption primitive (`900 ms` intra-speaker silence split, `13`-word row wrap, live `interim` preview, full committed `history` log) tailored for overlapping full-duplex calls.
- **`VisualHudChannel` (Epic 10 `qgc.4`):** Support an optional `stream_id` field on `input.video.append` so apps can stream camera/screen video on `stream_id: "media"` and silent non-verbal cues / proactive alerts on an independent `stream_id: "hud"` channel (bursting 2–3 frames on cue change so billing drops back from audio+video to audio-only after ~1 s).

### 2.5 Go `github.com/ghchinoy/livebridge/interactions` Subpackage

Do not overload [`switchboard.go`](../../switchboard.go) (`Bridge`) with Live Interactions conditionals. Create a dedicated subpackage `livebridge/interactions`:
- **Thin stdlib REST client** for `POST /v1beta/interactions`, `POST /v1beta/interactions/{id}/auth_tokens`, `DELETE .../auth_tokens/{hex}`, and optional `:webrtc` SDP exchange (swappable when `google.golang.org/genai` adds `interactions.auth_tokens`).
- **`BuildInteractionRequest(spec livebridge.SessionSpec, opts DuplexOptions)`:**
  - Enforces `store: false` and guards `thinking_level != "minimal"` for `gemini-live-duplex-1`.
  - Serializes `generation_config.speech_config` as the required 1-element array `[{"voice": ..., "language": ...}]` (raw REST rejects flat objects with `HTTP 400`).
  - Serializes create-time silent seeding (`input_mode: "silent"`) as a plain string or `step_list` content array (never `turn_list`, which returns `HTTP 400`).
  - Composes verbatim `BC` + `\n\n` + `INT` steering blocks in exact documented order (preserving em-dashes).
  - Applies `ClientOverridePolicy`, `AllowedModels`, `PageToolPolicy`, and structured warnings for Bidi-only fields (e.g., `SilenceDurationMs`).
- **`NewWebRTCHandler`:** Mirrors `NewDynamicHandler` with `OriginPolicy` and `livebridge/auth` middleware, serving `POST <base>` (session/SDP broker), optional `POST <base>/tools` (HMAC session-scoped `FuncRegistry` relay), and `DELETE <base>` (token revocation).

---

## 3. Settled Decision Boxes (Batch 2 Empirical Validation — Complete)

All four architectural questions are now empirically settled against the public Live Interactions API (`v1beta`, `gemini-live-duplex-1`):

### Box 1: Cross-Browser SDP Normalization & Real Chrome 159 Interop
- **Finding:** Real Chrome 159 accepts raw `:webrtc` `answer_sdp`, connects ICE in ~130 ms (30 ms RTT, 0% loss, ~20 kbps Opus), negotiates `pc.sctp.maxMessageSize = 262,144` (256 KiB), confirms **dual `"events"` DataChannels** (`clientDC` `id=0` received `0/32`; `pc.ondatachannel` `id=1` received `32/32` as `ArrayBuffer`), negotiates 48 kHz mono `getUserMedia` AEC/NS/AGC, and drops `AnalyserNode` RMS cleanly (`0.1523 -> 0.0000`) on `audioTrack.enabled = false`.
- **Decision:** Run `normalizeWebRTCAnswerSdp()` defensively by default (strips `ssltcp`, synthesizes RFC 8839 foundations, CRLF-normalizes) so Chromium, Safari, Firefox, and non-browser strict RFC 8839 stacks all work seamlessly.

### Box 2: Primary Video Transport & Black-Frame Billing Invariant
- **Finding:** Native `RTCRtpSender` negotiates `VP8/90000`, and `sender.replaceTrack()` switches 640×360 camera → 1280×720 dense code screen in **0.0 ms** (zero SDP renegotiation) with verbatim OCR. **Critical billing trap:** setting `videoTrack.enabled = false` still emits black frames billed at `total_audio_video_seconds` (`$0.105/min`). Over DataChannel `input.video.append`, raw JPEGs succeed up to **190 KB** (`259,491 B` JSON < `262,144 B` SCTP cap; `210 KB` fails client-side without closing the channel).
- **Decision:**
  - Support **native `RTCRtpSender` VP8 track + `sender.replaceTrack()`** when a video track is attached, and **always detach on stop via `sender.replaceTrack(null)` + `track.stop()`** (never `track.enabled = false`) so billing drops back to `$0.09/min` after ~1 s.
  - For mid-call audio-only → video upgrades, `VisionCapture` JPEG callbacks, and `VisualHudChannel` (`stream_id: "hud"`), send `input.video.append` over client DataChannel `id=0` with a dynamic raw-JPEG ceiling of `Math.floor((pc.sctp?.maxMessageSize ?? 65536) * 0.72)` (plus conservative default `< 48 KiB` for HUD cards).

### Box 3: `:webrtc` Content-Type, Server-Proxied SDP & DataChannel Tools
- **Finding:** `:webrtc` **strictly requires `Content-Type: application/json`** with `{"offer_sdp": "..."}` (`application/sdp` returns `HTTP 400: Invalid JSON payload`). **Server-proxied `:webrtc` SDP exchange works end-to-end with zero `auth_token` exposed to the browser.** Security nuance: proxying upstream with a server-minted `auth_token` blocks client `interaction.update` (safe default for untrusted public browsers; rejected `interaction.update` emits an error event without closing the WebRTC DC), while opt-in `x-goog-api-key` proxying enables WebRTC DC `interaction.update` custom-tool steering for trusted first-party apps. Concurrent DataChannel tools (`id=1` `function_call` → `id=0` `function_result`) and warm WebRTC reconnect (preserving full memory, resetting per-leg usage) are both verified.
- **Decision:** `livebridge/interactions.NewWebRTCHandler` supports **both** modes cleanly:
  - **Default (Zero-Token SDP Proxy):** Browser posts `{ offerSdp, ...sessionSpecOverrides }` to `POST <base>` (or reconnects via `POST <base>/reconnect` with `{ interactionId, offerSdp }` authenticated by an HMAC session token); Go creates the interaction, mints an ephemeral `auth_token` (or uses `x-goog-api-key` only when explicit opt-in `AllowTrustedAPIKeySDPProxy: true` is set), exchanges `offer_sdp` → `answer_sdp` via `application/json`, and returns `{ interactionId, answerSdp, sessionToken, toolEndpoint?, ... }`—zero Google credentials ever touch browser JS!
  - **Direct-Token Mode (Optional):** When `ExposeAuthToken: true` is opted into (or when `offerSdp` is omitted from `POST <base>`), Go returns `{ interactionId, authToken, expiresAt, webrtcUrl, sessionToken }` so browser clients can perform direct `:webrtc` POSTs.

### Box 4: Dual-Attach Mutually Exclusive → HMAC `POST /tools` Relay & `VisualHudChannel`
- **Finding:** A backend WS `interaction.connect` **cannot** co-attach to an active WebRTC `interaction.id` (rejected with `WS 1007: another client is already connected`; the WebRTC peer remains open and undisturbed). WebRTC Opus barge-in pivots mid-sentence in +560 ms post-speech (`-400 ms` ASR tail overlap, 0 `output.interrupted`).
- **Decision:**
  - Server-side `FuncRegistry` tools on WebRTC sessions execute via a browser-relayed, HMAC-authenticated **`POST <base>/tools`** endpoint (bound to `interactionId` + per-session HMAC token reusing the `livebridge/auth` pattern, with strict allowlist against registered server tool names).
  - Non-verbal `AlertBus` cues on Mode A WebRTC sessions flow through `VisualHudChannel` (`stream_id: "hud"`, 2–3 frame burst on cue change) or opt-in API-key-proxied `interaction.update`.

---

## 4. Implementation Plan (Epic 10 — `livebridge-qgc`)

- **Completed foundation:** `livebridge-qgc.1` (`LiveTransport` seam + `LiveSocketTransport`) and `livebridge-qgc.2` (concurrent `TranscriptAssembler` + `RollingCaptionAssembler` + `webrtc-sdp.ts`).
- **Wave 1 (Parallel):**
  - `livebridge-qgc.3`: Go `github.com/ghchinoy/livebridge/interactions` (`Client`, `BuildInteractionRequest`, `NewWebRTCHandler`, HMAC `POST /tools` relay, `DELETE` revocation, hermetic `httptest` suite).
  - `livebridge-qgc.4`: Zero-dep TS `LiveWebRTCTransport` (`ts/live-webrtc.ts`) + `VisualHudChannel` (`ts/visual-hud.ts`).
  - `livebridge-qgc.8`: `docs/ws-webrtc-best-practices.md` + Luminous Graphviz `.dot` / light+dark `.webp` diagrams in `docs/assets/`.
- **Wave 2 (Wiring & Bundle):**
  - `livebridge-qgc.5`: Wire `transport: 'websocket' | 'webrtc' | 'auto'` into `LiveSession` + Lit `LiveSessionController`, export new symbols, rebuild `browser/dist/livebridge.esm.js`.
- **Wave 3 (Tests, Example & Docs):**
  - `livebridge-qgc.6`: Comprehensive hermetic Go + Vitest headless-Chromium WebRTC test suites + optional live Duplex smoke test.
  - `livebridge-qgc.7`: Standalone `examples/05-duplex-webrtc` + updates to `README.md`, `docs/developers-guide.md`, `docs/wire-protocol.md`, `docs/recipes.md`, and `.agents/skills/livebridge/SKILL.md`.
- **Wave 4 (Verifier Gate):** Full `make bundle && make lint && make test` + Go ↔ TS contract check + public-repo leak audit.
