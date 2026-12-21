# Raw `gemini-live-duplex-1` WebRTC Baseline

Minimal, idiomatic Gemini Live Interactions WebRTC (`v1beta`, `gemini-live-duplex-1`) full-duplex voice assistant implemented directly on Go stdlib `net/http` + `crypto/hmac` and browser WebRTC APIs—without importing `livebridge`.

It provides an apples-to-apples parity baseline for [`examples/05-duplex-webrtc`](../../examples/05-duplex-webrtc/), implementing:

- Direct Live Interactions `v1beta` REST broker (`POST /interactions`, `POST /auth_tokens`, `POST :webrtc`, `DELETE /auth_tokens/{token}`) keeping `GEMINI_API_KEY` on Go
- Origin/loopback/bearer auth checks and stateless HMAC-SHA256 session tokens for `/reconnect`, `/tools`, and `DELETE` revocation
- Manual `:webrtc` SDP answer normalization (stripping `ssltcp` candidates, synthesizing missing ICE foundations, CRLF canonicalization)
- Dual `"events"` `RTCDataChannel` wiring (`id=0` client outbound JSON + `id=1` server binary UTF-8 decoder & batched event unpacker)
- 3-row rolling caption assembler, 1 FPS camera/screen capture with `replaceTrack(null)` detach, 640×360 Visual HUD canvas bursts, unified server/browser tool calls, and warm reconnect with cumulative usage tracking

## Run

```bash
export GEMINI_API_KEY="your-api-key"
go run .
```

Open <http://localhost:8086>.

## Compare Line Counts

From the repository root:

```bash
make check-docs-loc
```
