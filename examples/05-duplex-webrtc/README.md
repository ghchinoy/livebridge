# 05 · Duplex WebRTC (Zero-Node Go + `/livebridge.js`)

Full-duplex Gemini Live voice, 1 FPS vision, unified Go + browser tools, and silent Visual HUD cues built on **`github.com/ghchinoy/livebridge/interactions`** and **`github.com/ghchinoy/livebridge/browser`** — zero Node.js, npm, or bundler required.

## Prerequisites

- **Go `1.26.12+`** (already satisfied if running inside this repo)
- **Gemini Developer API key** (`GEMINI_API_KEY` or `GOOGLE_API_KEY`) — Live Interactions WebRTC (`gemini-live-duplex-1`, `gemini-live-1`) runs on the Gemini Developer API (`v1beta`), not Vertex AI.
- **Browser on `localhost` or HTTPS** — required for `getUserMedia` microphone, camera, and screen-share access.

## Quickstart

```bash
cd examples/05-duplex-webrtc
export GEMINI_API_KEY="your-api-key"
go run .
```

Open **<http://localhost:8085>**, pick your `BC` / `INT` steering levels, and click **Start Duplex**.

## Configuration (Environment Variables)

| Variable | Default | Purpose |
| :--- | :--- | :--- |
| `GEMINI_API_KEY` | *(required)* | Gemini Developer API key (`GOOGLE_API_KEY` accepted as fallback). Stays strictly on the Go server. |
| `HOST` | `127.0.0.1` | Local HTTP bind host (loopback-only by default; non-loopback binds require `AUTH_TOKEN`). |
| `PORT` | `8085` | Local HTTP listen port. |
| `AUTH_TOKEN` | *(unset)* | Optional bearer token (`Authorization: Bearer <token>`) guarding `/api/live/duplex` and `/api/live/duplex/`. Required when `HOST` is non-loopback. |
| `ALLOW_SYSTEM_INSTRUCTION` | `false` | Opt-in flag (`true`/`1`) allowing clients to override the server's default `systemInstruction`. |
| `GEMINI_LIVE_MODEL` | `gemini-live-duplex-1` | Default Live Interactions model (`gemini-live-duplex-1` or `gemini-live-1`). |
| `GEMINI_VOICE` | `Puck` | Default speech voice (`Puck`, `Kore`, `Charon`, `Aoede`, `Fenrir`). |
| `ALLOWED_ORIGINS` | *(same-origin / loopback)* | Optional comma-separated CORS / Origin allowlist for non-localhost access (`NewOriginPolicyFromEnv`). |
| `WEBMCP_OT_TOKEN` | *(unset)* | Optional WebMCP `Origin-Trial` token(s) emitted by `WebmcpHeaders`. |

## UI Controls & Capabilities

### Pre-Session Setup

| Control | What It Does |
| :--- | :--- |
| **Model** | `gemini-live-duplex-1` (full-duplex overlapping speech) or `gemini-live-1` (turn-based WebRTC; supports `greetFirst`). |
| **Voice** | Selects the speech synthesis voice (`Puck`, `Kore`, `Charon`, `Aoede`, `Fenrir`). |
| **Backchannel (`BC`)** | `LOW` keeps the model completely silent while you speak; `HIGH` enables brief mid-turn verbal nods (*"mm-hmm"*, *"got it"*, *"yeah"*) while you talk. |
| **Interruption (`INT`)** | `LOW` makes the model wait until you finish your turn; `HIGH` makes it a collaborative partner that chimes in mid-sentence to flag errors, finish stalled words, or join countdowns. |
| **Thinking Level** | Optional reasoning depth (`Default`, `LOW`, `MEDIUM`, `HIGH`). |
| **System Instruction** | Base persona prompt; the Go broker automatically appends verbatim `BC`/`INT` steering rules and the Visual HUD note. |
| **Silent Seed Input** | Optional background context injected silently at session start (`input_mode: "silent"`) without triggering an immediate reply. |
| **Google Search** | Enables real-time Google Search grounding (`{"type": "google_search"}`). |

### Live Call Controls

| Button | What It Does |
| :--- | :--- |
| **Start Duplex** | Starts Brokered Direct WebRTC (`POST /api/live/duplex`) with server-proxied SDP exchange (`GEMINI_API_KEY` and upstream `auth_token` never reach browser JS). |
| **Mute Mic** | Mutes the local microphone track (`track.enabled = false`) instead of sending `input.audio.stop` (which stalls `duplex-1` inference). |
| **Mute Audio** | Mutes remote Gemini audio playback locally. |
| **Camera 1 FPS / Screen 1 FPS** | Streams 1 FPS JPEGs over the `"events"` DataChannel on `stream_id: "media"` via `VisionCapture` (`session.toggleCamera()` / `session.toggleScreenShare()`) with a live preview beneath the captions. For native VP8 RTP video tracks instead of DataChannel JPEGs, use `setVideoTrack()` (which detaches cleanly via `replaceTrack(null)` + `track.stop()` to avoid black-frame video billing). |
| **End Session** | Tears down the `RTCPeerConnection` and revokes the ephemeral upstream token via `DELETE /api/live/duplex`. |

### Visual HUD Cue Bursts (`stream_id: "hud"`)

Because `gemini-live-duplex-1` rejects mid-session text messages, **`VisualHudChannel`** (`session.createHudChannel()`) silently steers the model by rendering a high-contrast 640×360 canvas card and bursting **3 JPEG frames (1 second apart)** over the DataChannel on a separate `stream_id: "hud"` video stream. Once the burst finishes, billing drops back from audio+video to audio-only after ~1 second.

Try clicking a cue button **while Gemini is mid-explanation**:

| Button | Card Sent | Intended Effect |
| :--- | :--- | :--- |
| **SLOW DOWN** | Cyan `CUE` card: *"SLOW DOWN — Pause briefly after each point"* | Nudges Gemini to pace slower without verbal interruption. |
| **GO DEEPER** | Cyan `CUE` card: *"GO DEEPER — Give a concrete technical example"* | Steers Gemini to add technical depth on the fly. |
| **RED ALERT** | Red `ALERT` card: *"RED ALERT — Check error budget immediately"* | Demonstrates urgent proactive visual alerts alongside live audio. |

### Live Panels & Unified Tools

- **Rolling Captions:** 3-row rolling caption window (`session.rollingCaptions`) displaying overlapping user and Gemini speech simultaneously, with italicized live interim previews.
- **WebMCP Scratchpad (`add_note`) & Go `FuncRegistry` (`get_server_time`):**
  - Say *"Add a note to pick up coffee"* to invoke the browser-side WebMCP tool `add_note` and populate the Scratchpad list.
  - Say *"What's the server time?"* to invoke the Go-side `get_server_time` tool via HMAC-authenticated `POST /api/live/duplex/tools`.
- **Cumulative Multi-Leg Usage:** Tracks warm-reconnect leg count, audio seconds, audio+video seconds, input/output/thought tokens, and Google Search counts across `interaction.requires_reconnection` handoffs (`session.usage`).

## HTTP Routes

| Route | Purpose |
| :--- | :--- |
| `GET /` | Embedded single-file UI (`index.html`). |
| `GET /livebridge.js` | Embedded zero-dependency browser bundle (`browser.Handler()`). |
| `POST /api/live/duplex` | Creates Live Interaction (`store: false`), mints ephemeral token, and proxies `:webrtc` SDP exchange. |
| `POST /api/live/duplex/reconnect` | HMAC-authenticated warm WebRTC reconnect on the same `interactionId`. |
| `POST /api/live/duplex/tools` | HMAC-authenticated Go `FuncRegistry` tool relay (`get_server_time`). |
| `DELETE /api/live/duplex` | Revokes the session's ephemeral upstream auth token. |

## Verify

```bash
# Offline handler, proxy, tool-relay, reconnect & revocation tests
go test -race -v .

# Optional live API smoke test (from repo root, requires GEMINI_API_KEY)
GEMINI_LIVE_SMOKE=1 go test -v -count=1 -run TestLiveDuplexSmoke ./interactions/...
```

## Troubleshooting

- **Mic or camera blocked in browser:** Open the app via `http://localhost:8085` (not a raw LAN IP over plain HTTP) so the browser treats it as a secure context.
- **Upstream HTTP 400 on session start:** Check the Go terminal log's `detail="..."` field — `interactions.NewWebRTCHandler` logs Google's truncated error detail server-side without echoing it to the browser.
- **Want deeper architecture & billing notes?** See [docs/ws-webrtc-best-practices.md](../../docs/ws-webrtc-best-practices.md).
