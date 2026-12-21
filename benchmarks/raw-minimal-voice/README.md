# Raw `genai.Live.Connect` Minimal Voice Baseline

Minimal, idiomatic Gemini Live 24 kHz voice assistant implemented directly on `google.golang.org/genai`, `github.com/gorilla/websocket`, and browser Web Audio APIs—without importing `livebridge`.

It provides an apples-to-apples parity baseline for [`examples/01-minimal-voice`](../../examples/01-minimal-voice/), implementing:

- 24 kHz binary PCM audio streaming + 16 kHz `AudioWorklet` mic capture with RMS meter
- Write-serialized WebSocket relay with same-origin/loopback check and live transcripts
- Barge-in handling (`Interrupted` flushing queued browser playback)
- Graceful farewell `TurnComplete` gating (skipping an aborted turn's `TurnComplete` + 12s backstop)
- Explicit `sync.Once` teardown closing both upstream `*genai.Session` and WebSocket on every exit path

## Run

```bash
export GOOGLE_CLOUD_PROJECT="your-gcp-project"   # or export GEMINI_API_KEY="..."
go run .
```

Open <http://localhost:8089>.

## Compare Line Counts

From the repository root:

```bash
make check-docs-loc
```
