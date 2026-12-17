# 05 · Duplex WebRTC (Zero-Node Go + `/livebridge.js`)

Full-duplex Gemini Live voice and 1 FPS vision built on **`github.com/ghchinoy/livebridge/interactions`** and **`github.com/ghchinoy/livebridge/browser`** — zero Node.js, npm, or bundler required.

## Capabilities

- **Brokered Direct WebRTC (`interactions.NewWebRTCHandler`):** Server-proxied SDP exchange (`POST /api/live/duplex`), warm reconnect (`POST /api/live/duplex/reconnect`), and `DELETE` token revocation—`GEMINI_API_KEY` never reaches the browser.
- **Full-Duplex Steering (`BC` / `INT`):** Configures `LOW` / `HIGH` backchannel and interruption steering plus optional `silentSeedInput` context seeding.
- **Rolling Captions (`session.rollingCaptions`):** 3-row rolling caption window with concurrent user/model speech and live interim previews.
- **Unified Tools (`FuncRegistry` + `WebmcpToolHost`):** Go `get_server_time` executed via HMAC-authenticated `POST /api/live/duplex/tools` alongside browser `add_note` via W3C WebMCP.
- **Visual HUD (`session.createHudChannel()`):** Sends silent cue bursts (`SLOW DOWN`, `GO DEEPER`, `RED ALERT`) on `stream_id: "hud"`.
- **Multi-Leg Usage (`session.usage`):** Tracks cumulative audio, audio+video, token, and search counts across warm reconnect legs.

> [!NOTE]
> Live Interactions WebRTC (`gemini-live-duplex-1`, `gemini-live-1`) runs on the Gemini Developer API (`v1beta`, `GEMINI_API_KEY`).

## Quickstart

```bash
export GEMINI_API_KEY="your-api-key"
go run .
```

Open <http://localhost:8085>, choose `BC` / `INT` levels, and click **Start Duplex**.

## Verify

```bash
go test -race -v .
```
