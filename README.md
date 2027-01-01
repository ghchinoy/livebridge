# livebridge

[![Go Reference](https://pkg.go.dev/badge/github.com/ghchinoy/livebridge.svg)](https://pkg.go.dev/github.com/ghchinoy/livebridge)
[![Go 1.26+](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white)](https://github.com/ghchinoy/livebridge/blob/main/go.mod)
[![npm @ghchinoy/livebridge](https://img.shields.io/npm/v/@ghchinoy/livebridge?logo=npm&color=CB3837)](https://www.npmjs.com/package/@ghchinoy/livebridge)
[![TypeScript](https://img.shields.io/badge/TypeScript-ESM%20%7C%200%20Deps-3178C6?logo=typescript&logoColor=white)](https://github.com/ghchinoy/livebridge/blob/main/package.json)
[![License: Apache-2.0](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](https://github.com/ghchinoy/livebridge/blob/main/LICENSE)

Paired Go (`github.com/ghchinoy/livebridge`) and TypeScript (`@ghchinoy/livebridge`) libraries that bridge browser Web Audio, MSE avatar video, 1 FPS vision, and WebMCP page tools to the Gemini Live Bidi API through a credential-isolated WebSocket switchboard, plus Brokered Direct WebRTC (`livebridge/interactions`) for full-duplex `gemini-live-duplex-1` sessions.

## Contents

- [Installation](#installation)
- [Quickstart](#quickstart)
- [Architecture](#architecture)
- [Why `livebridge`?](#why-livebridge)
- [Stand-Alone Examples](#stand-alone-examples)
- [Local Development Setup](#local-development-setup)
- [Releasing & Publishing](#releasing--publishing)
- [Troubleshooting](#troubleshooting)
- [Documentation](#documentation)
- [Contributing](#contributing)
- [License](#license)

---

## Installation

### Go Backend (`go.mod`)

```bash
go get github.com/ghchinoy/livebridge@latest
```

### Browser Client (choose one)

- **Vite / Bundler TypeScript (0 runtime dependencies):**

  ```bash
  npm install @ghchinoy/livebridge
  # Optional framework bindings (zero impact on core bundle):
  npm install lit    # for @ghchinoy/livebridge/lit ReactiveControllers
  npm install react  # for @ghchinoy/livebridge/react hooks & LiveSessionProvider
  ```

- **Zero-Node Single-Binary Go (`//go:embed`):** Import `github.com/ghchinoy/livebridge/browser` and mount `browser.Handler()`—no `package.json`, `node_modules`, or bundler required.

---

## Quickstart

Spin up a complete 24 kHz Gemini Live voice server with barge-in, streaming transcripts, and graceful farewells in a single Go file:

```go
package main

import (
  "log"
  "net/http"

  "github.com/ghchinoy/livebridge"
  "github.com/ghchinoy/livebridge/browser"
)

func main() {
  clients, err := livebridge.NewClientPoolFromEnv() // GOOGLE_CLOUD_PROJECT or GEMINI_API_KEY
  if err != nil {
    log.Fatal(err)
  }
  if err := clients.ValidateCredentials(); err != nil {
    log.Fatal(err)
  }

  mux := http.NewServeMux()
  mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
    w.Header().Set("Content-Type", "text/html; charset=utf-8")
    _, _ = w.Write([]byte(`<!doctype html>
<button id="start">Start</button>
<script type="module">
  import { LiveSession } from '/livebridge.js';
  const session = new LiveSession({ mode: 'audio' });
  session.addEventListener('change', () => console.log(session.status, session.transcript));
  document.getElementById('start').addEventListener('click', () => session.connect({ endpoint: '/ws/live' }));
</script>`))
  })
  mux.Handle("GET /livebridge.js", browser.Handler())
  mux.Handle("GET /ws/live", livebridge.NewFixedHandler(livebridge.FixedHandlerConfig{
    Connector: clients,
    Spec: livebridge.SessionSpec{
      Mode:              livebridge.ModeAudio,
      VoiceName:         "Puck",
      WelcomeMessage:    "Hello! Ready when you are.",
      SystemInstruction: "You are a concise, helpful voice assistant.",
      ProactiveAudio:    livebridge.Bool(true),
    },
  }))

  log.Printf("Listening on http://127.0.0.1:8080 (%s)", clients.BackendSummary())
  log.Fatal(livebridge.NewHTTPServer("127.0.0.1:8080", mux).ListenAndServe())
}
```

Connect from plain HTML (via `/livebridge.js`) or TypeScript (`import { LiveSession } from '@ghchinoy/livebridge'`) inside a button click (user gesture) so `AudioContext` and microphone capture start cleanly:

```ts
import { LiveSession } from '@ghchinoy/livebridge'; // or '/livebridge.js'

const session = new LiveSession({ mode: 'audio' });
session.addEventListener('change', () => {
  console.log(session.status, session.transcript);
});

document.getElementById('start')?.addEventListener('click', () => {
  void session.connect({ endpoint: '/ws/live' });
});
// Later, trigger a spoken farewell via TerminateGate before closing with 1000:
// session.terminate();
```

Run it locally and open `http://localhost:8080/`:

```bash
export GOOGLE_CLOUD_PROJECT="your-gcp-project"   # or export GEMINI_API_KEY="..."
go run .
```

---

## Architecture

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/ghchinoy/livebridge/main/docs/assets/livebridge-architecture-dark.webp">
  <img alt="LiveBridge architecture: Browser tab (@ghchinoy/livebridge + WebmcpToolHost), stateless Go switchboard (OriginPolicy, Bridge, ToolRunner, AlertBus), and Gemini 3.8 Live Bidi stream" src="https://raw.githubusercontent.com/ghchinoy/livebridge/main/docs/assets/livebridge-architecture-light.webp">
</picture>

### Two Transport Planes: WebSocket Switchboard vs. Brokered Direct WebRTC

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/ghchinoy/livebridge/main/docs/assets/ws-vs-webrtc-planes-dark.webp">
  <img alt="Side-by-side comparison of BidiGenerateContent WebSocket switchboard and Brokered Direct WebRTC over Live Interactions v1beta" src="https://raw.githubusercontent.com/ghchinoy/livebridge/main/docs/assets/ws-vs-webrtc-planes-light.webp">
</picture>

- **WebSocket Switchboard (`github.com/ghchinoy/livebridge`):** Supports both Vertex AI `v1beta1` (`ModeAvatar` talking avatars, Cloud ADC/IAM) and Gemini Developer API `v1beta`. All media and tool calls flow through the Go `Bridge`.
- **Brokered Direct WebRTC (`github.com/ghchinoy/livebridge/interactions`):** Targets the Gemini Live Interactions API (`v1beta`, `gemini-live-duplex-1`, `gemini-live-1`, `GEMINI_API_KEY`; Gemini Developer API only). Go brokers session creation, zero-token SDP exchange, HMAC `POST /tools` relay, and token revocation over HTTPS while Opus/VP8 RTP and dual `"events"` DataChannels flow directly between the browser and Google.

See [WebSocket vs. WebRTC Best Practices](https://github.com/ghchinoy/livebridge/blob/main/docs/ws-webrtc-best-practices.md) and [ADR 0001](https://github.com/ghchinoy/livebridge/blob/main/docs/adr/0001-webrtc-live-interactions.md) for the full transport decision matrix.

### Package Entry Points

- **[`github.com/ghchinoy/livebridge`](https://pkg.go.dev/github.com/ghchinoy/livebridge)** — `NewFixedHandler`, `NewDynamicHandler`, `SessionHooks`, `SessionStats` ([observability recipe](https://github.com/ghchinoy/livebridge/blob/main/docs/recipes.md#7-privacy-safe-session-telemetry--accessible-live-transcripts)), `ClientOverridePolicy`, `SessionSpec`, `MergeSessionSpecWithPolicy`, `BuildConnectConfig`, `Bridge`, `ClientPool`, `FuncRegistry` (`RegisterJSON`, `NormalizeJSONSchema`, `Use`, `ToolCallContext`), `ToolRunner`, `DeclarationsFromPageTools`, `AlertBusOf[T]` / `AlertBus`, `FormatUntrustedAlert`, `OriginPolicy`, `NewHTTPServer`, `RunHTTPServer`, `WebmcpHeaders`, `SniffMP4`, `ParseImageDimensions`.
- **[`github.com/ghchinoy/livebridge/interactions`](https://pkg.go.dev/github.com/ghchinoy/livebridge/interactions)** — `NewWebRTCHandler` (`OnSessionStart`, `OnToolCall`, `OnSessionEnd` with `SessionStartEvent`, `ToolCallEvent`, `SessionEndEvent`; [WebRTC recipe](https://github.com/ghchinoy/livebridge/blob/main/docs/recipes.md#6-brokered-direct-webrtc-with-gemini-live-duplex-1-full-duplex--visual-hud)), `Client`, `NewClientFromEnv`, `BuildInteractionRequest`, `SteeringBlock`, `DuplexOptions`, `PresetResponsiveAssistant`, `PresetStoryteller`, `ClientDuplexPolicy`, `ModelDuplex` (`gemini-live-duplex-1`), `ModelLive` (`gemini-live-1`).
- **[`github.com/ghchinoy/livebridge/browser`](https://pkg.go.dev/github.com/ghchinoy/livebridge/browser)** — `browser.Handler()` / `browser.JS()` (embedded `@ghchinoy/livebridge` ES module) and `browser.WorkletHandler()` / `browser.WorkletJS()` (same-origin strict-CSP AudioWorklet) with SHA-256 `ETag` (`304 Not Modified`) caching.
- **[`github.com/ghchinoy/livebridge/auth`](https://pkg.go.dev/github.com/ghchinoy/livebridge/auth)** — Composable zero-trust HTTP and WebSocket authentication, DNS-rebinding defenses, tenant identity helpers, and quota guardrails (`ServerGuard` / `NewServerGuardFromEnv`, `OwnerKey`, `OwnerHash`, `IAPAuthenticator`, single-use HMAC `TicketStore` / `NewTicketStoreFromEnv`, `HostGuard`, `LoopbackBootstrap`, `IPRateLimiter`, `SessionCap`).
- **[`github.com/ghchinoy/livebridge/managedagent`](https://pkg.go.dev/github.com/ghchinoy/livebridge/managedagent)** — Stateful [Gemini Managed Agents](https://aistudio.google.com/docs/managed-agents-quickstart) bridge (`NewSessionSetup`, `GenAIRunner`, `Coordinator`, bounded HTTP `ArtifactStore`, and write-only egress-proxy `GenAICredentialsClient` / `BuildCredentialEnvironment`).
- **`@ghchinoy/livebridge`** *(0 runtime dependencies)* — `LiveSession` (built-in `authConfigEndpoint` / `ticketEndpoint` / `getTicket` + `headers`, `isConnecting`, `sendVideoFrame`, `clearWarning`, typed `onToolTiming`/`onSandboxStep`/`onSandboxArtifact`/`onToolsRejected`), `LiveSocketClient`, `LiveWebRTCTransport`, `DUPLEX_PRESETS`, `RollingCaptionAssembler`, `VisualHudChannel` (auto-stopped on disconnect), `normalizeWebRTCAnswerSdp`, `joinTranscriptDelta`, `syncTranscriptLog`, `syncRollingCaptions`, `getSpeakerLabel` ([accessible transcript recipe](https://github.com/ghchinoy/livebridge/blob/main/docs/recipes.md#7-privacy-safe-session-telemetry--accessible-live-transcripts)), `fetchAuthConfig`, `fetchWebSocketTicket`, `appendTicketToUrl`, `PcmMic`, `PcmPlayer`, `Fmp4Player`, `VisionCapture`, `prepareAvatarImage` (data URL or `Blob`/`File`), `WebmcpToolHost` (dual-surface `window.toolManager` + `document.modelContext`, `mount()`, `detectWebmcpSurface`, `WebmcpLifecycleEvent`), `TranscriptAssembler`, `ChimeSynth`.
- **`@ghchinoy/livebridge/lit`** *(optional `lit ^3.0.0` peer dependency)* — `LiveSessionController`, `LiveSocketController`, `PcmMicController`, `PcmPlayerController`, `Fmp4PlayerController`, `VisionCaptureController`.
- **[`.agents/skills/livebridge/SKILL.md`](https://github.com/ghchinoy/livebridge/blob/main/.agents/skills/livebridge/SKILL.md)** — Repository-mountable Agent Skill (`type: repository` in Gemini Managed Agents or local coding agents) for scaffolding, race-testing, hardening, and deploying `livebridge` apps.

---

## Why `livebridge`?

| Raw Gemini Live Failure Mode | How `livebridge` Solves It |
| :--- | :--- |
| **`genai.Live.Connect` ignores `ctx` after dial** | `Bridge.Shutdown` (`sync.Once`) explicitly closes both the upstream session and `SafeConn` on every exit path (`session_limit_reached`, farewell `TurnComplete`, backstop, error, client disconnect). |
| **`1007` setup errors** (`[AUDIO, VIDEO]`, square `1024x1024` avatars, `ProactiveAudio` on 3.5 Flash, `ThinkingLevel` on `3.8`, zeroed VAD) | `BuildConnectConfig` requests `[VIDEO]` alone for avatars, checks PNG/JPEG dimensions (`>=704x1280` or `>=1280x704`, non-square) pre-dial, gates `ProactiveAudio` and `ThinkingLevel` per model, and omits empty VAD structs. |
| **Farewell speech cut off on barge-in** | `TerminateGate` skips an interrupted turn's `TurnComplete` and closes only on the farewell turn's own `TurnComplete` (backed by a `12s` timer). |
| **Avatar video freezes or stutters between speech turns** | `SniffMP4` extracts `avcC` codecs on the first fragment; `Fmp4Player` buffers a jitter pre-roll cushion (`preRollMs` + `notifyTurnComplete()`), performs range-aware PTS gap recovery, trims buffered future media on barge-in, and evicts old ranges on `QuotaExceededError`. |
| **Untrusted clients overriding server persona / billing flags or pinning idle WebSockets** | `NewDynamicHandler` enforces a safe-by-default `ClientOverridePolicy` (explicit opt-ins per field group, optional `1007` rejection) and a `10s` `InitialConfigTimeout` (closing idle upgraded sockets with `1008`). |
| **Browser tools lack visual grounding** | `WebmcpToolHost` + `ToolRunner` (`SeeVisualResults: true`) embed `<canvas>` PNG/JPEG snapshots inline inside `FunctionResponse.Parts` for same-turn visual grounding (with `VisualResultRealtimeVideo` fallback). |
| **Full-duplex WebRTC interop & billing traps (`duplex-1`)** | `interactions.NewWebRTCHandler` + `LiveWebRTCTransport` keep `GEMINI_API_KEY` on Go, decode dual `"events"` DataChannels (`id=0`/`id=1`), normalize `:webrtc` SDP candidates, detach video via `replaceTrack(null)` (avoiding black-frame billing), stream `RollingCaptionAssembler` + `VisualHudChannel`, and accumulate multi-leg usage. |

Compared against the minimal, runnable raw `genai.Live.Connect` voice baseline in [`benchmarks/raw-minimal-voice`](https://github.com/ghchinoy/livebridge/tree/main/benchmarks/raw-minimal-voice), `livebridge` + `livebridge/browser` reduces minimal voice application code from **796 lines** to **244 lines** (**69% fewer lines**) while eliminating manual WebSocket write locking, `AudioWorklet` PCM capture/playback queues, barge-in flushes, farewell `TurnComplete` gating, and explicit upstream session teardown. Compared against the runnable raw `gemini-live-duplex-1` WebRTC baseline in [`benchmarks/raw-duplex-webrtc`](https://github.com/ghchinoy/livebridge/tree/main/benchmarks/raw-duplex-webrtc), `livebridge/interactions` + `livebridge/browser` reduces full-duplex WebRTC application code from **1545 lines** to **807 lines** (**48% fewer lines**), including a 68% Go server reduction from 792 to 257 lines, while adding zero-token SDP brokering, AES-256-GCM session/tool auth, `:webrtc` SDP normalization, dual DataChannel decoding, keyed rolling captions, and automatic HUD/video cleanup. Run `make check-docs-loc` (enforced by CI in `make lint`) to verify these counts locally:

| Application | Files | Total Lines | Non-Empty Lines | Notes |
| :--- | :--- | ---: | ---: | :--- |
| [`benchmarks/raw-minimal-voice`](https://github.com/ghchinoy/livebridge/tree/main/benchmarks/raw-minimal-voice) | 2 files | 796 | 738 | Raw `genai.Live.Connect` + `gorilla/websocket` + inline Web Audio (`main.go`, `index.html`). |
| [`examples/01-minimal-voice`](https://github.com/ghchinoy/livebridge/tree/main/examples/01-minimal-voice) | 2 files | 244 | 227 | Same 24 kHz voice assistant on `livebridge` + `livebridge/browser` (`main.go`, `index.html`). |
| [`examples/03-code-assistant`](https://github.com/ghchinoy/livebridge/tree/main/examples/03-code-assistant) | 3 files | 917 | 860 | Sandboxed workspace tools (`os.OpenRoot`), Graphviz diagrams, Google Search, `auth.ServerGuard`, and optional avatar mode (`main.go`, `tools.go`, `index.html`). |
| [`benchmarks/raw-duplex-webrtc`](https://github.com/ghchinoy/livebridge/tree/main/benchmarks/raw-duplex-webrtc) | 2 files | 1545 | 1454 | Raw Interactions `v1beta` REST/AES-GCM broker + direct `RTCPeerConnection`, `:webrtc` SDP normalizer, dual DataChannels, rolling captions, and HUD (`main.go`, `index.html`). |
| [`examples/05-duplex-webrtc`](https://github.com/ghchinoy/livebridge/tree/main/examples/05-duplex-webrtc) | 2 files | 807 | 753 | Same full-duplex `gemini-live-duplex-1` app on `livebridge/interactions` + `livebridge/browser` (`main.go`, `index.html`). |

---

## Stand-Alone Examples

Examples are split across two complementary repositories so core CI stays fast and zero-bloat while full multi-framework apps validate published Go and npm releases:

### 1. In-Repo API Reference Recipes ([`examples/`](https://github.com/ghchinoy/livebridge/tree/main/examples))

Minimal, single-concept modules wired into [`go.work`](https://github.com/ghchinoy/livebridge/blob/main/go.work) and verified on every CI run:

| Example | Ports | Stack & Capabilities Proven |
| :--- | :--- | :--- |
| **[`01-minimal-voice`](https://github.com/ghchinoy/livebridge/tree/main/examples/01-minimal-voice)** | `:8081` | Zero-Node Go binary (`NewFixedHandler` + `livebridge/browser` + `LiveSession`); 24 kHz PCM, `AudioWorklet` RMS meter, barge-in, farewells. |
| **[`02-avatar-desk`](https://github.com/ghchinoy/livebridge/tree/main/examples/02-avatar-desk)** | `:8082` / Vite `:5174` | `NewDynamicHandler` + Vite TS (`@ghchinoy/livebridge`); preset & custom `704x1280` / `1280x704` avatars (`prepareAvatarImage`), `Fmp4Player`, 1 FPS camera & screen `VisionCapture`. |
| **[`03-code-assistant`](https://github.com/ghchinoy/livebridge/tree/main/examples/03-code-assistant)** | `:8083` | `FuncRegistry` (`list_directory` & `read_file` confined via `os.OpenRoot`, `generate_diagram`) + `GoogleSearch` + `livebridge/browser`; voice or `?avatar=Kira` video mode. |
| **[`04-ops-watchtower`](https://github.com/ghchinoy/livebridge/tree/main/examples/04-ops-watchtower)** | `:8084` / Vite `:5175` | Lit 3 (`@ghchinoy/livebridge/lit` `LiveSessionController`), `WebmcpToolHost` `<canvas>` tools (`SeeVisualResults`), `AlertBus` + `FormatUntrustedAlert` + `ChimeSynth`. |
| **[`05-duplex-webrtc`](https://github.com/ghchinoy/livebridge/tree/main/examples/05-duplex-webrtc)** | `:8085` | Zero-Node Go (`interactions.NewWebRTCHandler` + `livebridge/browser`) + `LiveSession` (`connect({ transport: 'webrtc' })`); `gemini-live-duplex-1` full-duplex voice, `BC`/`INT` steering, `RollingCaptionAssembler` + `syncRollingCaptions`, `VisualHudChannel`, `FuncRegistry` HMAC `/tools` + WebMCP `add_note`, multi-leg usage. |
| **[`06-managed-agent`](https://github.com/ghchinoy/livebridge/tree/main/examples/06-managed-agent)** | `:8086` | Zero-Node Go (`managedagent.NewSessionSetup` + `auth.ServerGuard` + `livebridge/browser`); delegates Python/chart sandbox jobs via `delegate_sandbox_task`, streams `onSandboxStep` & `onSandboxArtifact` previews, and serves bounded HTTP artifacts. |

### 2. Companion Multi-Framework Showcase ([`ghchinoy/livebridge-examples`](https://github.com/ghchinoy/livebridge-examples))

Full external applications consuming published `github.com/ghchinoy/livebridge` and [`@ghchinoy/livebridge`](https://www.npmjs.com/package/@ghchinoy/livebridge) releases (with zero `go.work` or `replace` directives):

- **`visual-concierge` (Lit 3 + `/lit`):** Talking video avatar (`PRESET_AVATARS` + `prepareAvatarImage`), 1 FPS webcam/screen `VisionCapture`, and a live `upsert_checklist` drawer.
- **`whiteboard-architect` (Vanilla TypeScript):** Shared `640x400` `<canvas>` combining freehand pointer drawing, WebMCP diagram tools (`SeeVisualResults`), and a 60 FPS `PcmPlayer.analyser` spectrum visualizer.
- **`bilingual-coach` (React 19):** Idiomatic `useLiveSession` hook exercising multilingual `LanguageCode`, `AdaptationPhrases`, tunable VAD `SilenceDurationMs` pause patience, and live `score_turn` rubric cards.
- **`pocket-briefing` (Zero-Node Go):** Single-binary CLI voice briefing desk (`livebridge/browser`) watching `./inbox/*.{md,txt}` and `POST /api/memo` webhooks via `AlertBus` + `ChimeSynth`.
- **`antigravity-voice-desk` (Lit 3 + Gemini Managed Agents):** Stateless voice/avatar front-end (`gemini-3.8-live`) delegating code execution, file generation, and write-only egress-proxied API work to an isolated [Gemini Managed Agents](https://aistudio.google.com/docs/managed-agents-quickstart) Linux sandbox (`antigravity-preview-09-2026`) via SSE + `AlertBus`.
- **`tone-director` (Lit 3 + `/lit`):** Affective voice & vision studio showcasing `gemini-4-live` / `gemini-live-1` expression coaching, owner-scoped `MoodStore` telemetry, `auth.ServerGuard` hardening, and live fixture stages.

### 3. Full Studio Reference Application ([Gemini Live Studio](https://github.com/GoogleCloudPlatform/generative-ai/tree/main/gemini/multimodal-live-api/gemini-live-studio))

For a complete, end-to-end production reference application—including persona management, custom avatar image synthesis, settings persistence, and WCAG-audited components—see **[Gemini Live Studio in `GoogleCloudPlatform/generative-ai`](https://github.com/GoogleCloudPlatform/generative-ai/tree/main/gemini/multimodal-live-api/gemini-live-studio)**, where `livebridge`'s switchboard and browser media architecture originated.

---

## Local Development Setup

### Prerequisites

- **Go** `1.26` or newer (`go version`)
- **Node.js** `22.23.4` or newer and **npm** `10+` (`node -v`)
- **Authentication** (to run examples or `make test-live`):
  - **Google Cloud ([Gemini 3.8 Live Guide](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/guides/gemini-3-8-live); default `gemini-3.8-live`, required for video avatars):** `gcloud auth application-default login` and `export GOOGLE_CLOUD_PROJECT="your-project-id"`
  - **Gemini Developer API ([Gemini Live API Docs](https://aistudio.google.com/docs/live-api); default `gemini-live-1` on Bidi `v1beta`, `gemini-4-live` & `gemini-3.8-live`, plus Live Interactions WebRTC `gemini-live-duplex-1` / `gemini-live-1`):** `export GEMINI_API_KEY="your-api-key"`

### Clone, Install, Test & Run

```bash
git clone https://github.com/ghchinoy/livebridge.git
cd livebridge

# Install TypeScript dependencies and workspace links
npm install

# Build dist/ + embedded browser/dist/livebridge.esm.js
make bundle

# Run Go race tests, Vitest headless Chromium tests, and all 6 example builds
make lint
make test

# Run an example locally (e.g. Zero-Node Minimal Voice on http://localhost:8081)
cd examples/01-minimal-voice
GOOGLE_CLOUD_PROJECT="your-project-id" go run .
```

### Environment Variables

| Variable | Default | Description |
| :--- | :--- | :--- |
| `GOOGLE_CLOUD_PROJECT` | — | GCP project ID for Vertex AI Live Bidi sessions (`us-central1`). |
| `GEMINI_API_KEY` | — | Gemini Developer API key (used when `GOOGLE_CLOUD_PROJECT` is unset or `GOOGLE_GENAI_USE_VERTEXAI=false`). |
| `GEMINI_LIVE_MODEL` | *(per-backend)* | Override default Live model (`gemini-3.8-live` on Vertex AI, `gemini-live-1` on Gemini Developer API `v1beta`, or `gemini-4-live` via `GEMINI_API_KEY`). |
| `ALLOWED_ORIGINS` | *(same-origin + loopback)* | Comma-separated `scheme://host[:port]` origins allowed by `OriginPolicy`. |
| `WEBMCP_OT_TOKEN` | — | Optional comma/whitespace-separated WebMCP Origin Trial tokens emitted by `WebmcpHeaders`. |
| `IAP_AUDIENCE` | — | Expected Google Cloud IAP JWT `aud` claim for `auth.NewIAPAuthenticatorFromEnv()`. |
| `ALLOWED_HOSTS` | *(localhost + IP + `*.ts.net`)* | Comma-separated hostnames or `*.domain` wildcards permitted by `auth.NewHostGuardFromEnv()`. |
| `CHROMIUM_PATH` | *(Playwright cache)* | Optional path to a local Chrome/Chromium binary for `make test-ts`. |

---

## Releasing & Publishing

Maintainers release synchronized Go module tags and `@ghchinoy/livebridge` npm versions from a clean `main` branch:

```bash
# 1. Rebuild ESM + embedded browser bundle and run all quality gates
make bundle
make lint
make test

# 2. Tag and push the Go module release (browser/dist/livebridge.esm.js is committed)
git tag v0.17.0
git push origin main --tags

# 3. Trigger Go module proxy & pkg.go.dev indexing
GOPROXY=proxy.golang.org go list -m github.com/ghchinoy/livebridge@v0.17.0
curl -fsS -I "https://pkg.go.dev/github.com/ghchinoy/livebridge@v0.17.0"

# 4. Publish @ghchinoy/livebridge to npm (prepack runs build:esm + build:browser)
npm publish --access public
```

---

## Troubleshooting

- **WebSocket closes immediately with `1007 Invalid session config` on custom avatars:**
  Custom avatar images must be PNG or JPEG in portrait (`>=704x1280`) or landscape (`>=1280x704`) aspect ratio—square (`1024x1024`) images are rejected. Use `prepareAvatarImage(dataUrl)` in `@ghchinoy/livebridge` to auto-crop uploads on the client. Note that `CustomizedAvatar` also requires an allowlisted GCP project.
- **HTTP `403 Origin not allowed` when upgrading `/ws`:**
  `OriginPolicy` allows same-origin requests and loopback dev servers (`localhost:5173 -> localhost:8080`). When hosting the frontend on a separate non-loopback domain, set `ALLOWED_ORIGINS="https://app.example.com"`.
- **`make test-ts` cannot find a browser binary:**
  Run `npx playwright install chromium` once, or point `CHROMIUM_PATH` at an installed browser (for example, `CHROMIUM_PATH="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" make test-ts`).
- **Real API smoke verification:**
  Run `GOOGLE_CLOUD_PROJECT="your-project-id" make test-live` to test both `ModeAudio` and `ModeAvatar` (`Kira`) end-to-end against `gemini-3.8-live`, or `GEMINI_API_KEY="your-api-key" GOOGLE_GENAI_USE_VERTEXAI=false make test-live` to test `ModeAudio` against `gemini-live-1` (or pass `GEMINI_LIVE_MODEL=gemini-4-live`) over `v1beta`.

---

## Documentation

### `livebridge` Guides & Specs

- **[Go API Reference (`pkg.go.dev`)](https://pkg.go.dev/github.com/ghchinoy/livebridge)** — Rendered Go documentation and runnable examples for [`livebridge`](https://pkg.go.dev/github.com/ghchinoy/livebridge), [`interactions`](https://pkg.go.dev/github.com/ghchinoy/livebridge/interactions), [`browser`](https://pkg.go.dev/github.com/ghchinoy/livebridge/browser), [`auth`](https://pkg.go.dev/github.com/ghchinoy/livebridge/auth), and [`managedagent`](https://pkg.go.dev/github.com/ghchinoy/livebridge/managedagent).
- **[Developer Guide (Architecture & Implementor Walkthrough)](https://github.com/ghchinoy/livebridge/blob/main/docs/developers-guide.md)** — Decision matrix (`NewFixedHandler` vs `NewDynamicHandler` vs `interactions.NewWebRTCHandler`, `livebridge/browser` vs `@ghchinoy/livebridge` vs `/lit`), step-by-step build walkthrough, the 7 under-the-hood invariants, hermetic testing without quota, and Cloud Run deployment settings.
- **[WebSocket vs. WebRTC Best Practices](https://github.com/ghchinoy/livebridge/blob/main/docs/ws-webrtc-best-practices.md)** — Transport decision matrix, full-duplex UX (`RollingCaptionAssembler`, `BC`/`INT` steering), WebRTC wire interop sharp edges, black-frame billing trap (`replaceTrack(null)`), `VisualHudChannel`, and security posture.
- **[ADR 0001 — Multi-Transport WebRTC & Full-Duplex Architecture](https://github.com/ghchinoy/livebridge/blob/main/docs/adr/0001-webrtc-live-interactions.md)** — Settled empirical findings and architectural decisions for `livebridge/interactions` and `LiveWebRTCTransport`.
- **[Deployment & Zero-Trust Hardening Guide](https://github.com/ghchinoy/livebridge/blob/main/docs/deployment.md)** — Cloud Run packaging ([`deploy/cloudrun/`](https://github.com/ghchinoy/livebridge/tree/main/deploy/cloudrun) with `--timeout=900`), IAP + single-use WebSocket tickets (`livebridge/auth`), local loopback DNS-rebinding defenses, `WebmcpHeaders`, and Self-Hosted Environment sidecars.
- **[Recipes & How-To Guide](https://github.com/ghchinoy/livebridge/blob/main/docs/recipes.md)** — Voice, Talking Avatars, Server Tools, WebMCP Visual Snapshots, Proactive `AlertBus`, Brokered Direct WebRTC, and Lit 3 `ReactiveController`s.
- **[Dual-Surface W3C WebMCP Adapter](https://github.com/ghchinoy/livebridge/blob/main/docs/webmcp-adapter.md)** — `window.toolManager` + `document.modelContext` split-surface detection (PR #416 & PR #420, Issue #419), Chrome 154–159 Origin Trial fallback, `WebmcpLifecycleEvent`, and `WebmcpDiagnostics`.
- **[Wire Protocol & API Reference](https://github.com/ghchinoy/livebridge/blob/main/docs/wire-protocol.md)** — JSON control frames, binary PCM / fMP4 framing, RFC 6455 close codes, and `livebridge/interactions` HTTP + DataChannel summary.
- **[Mountable Agent Skill](https://github.com/ghchinoy/livebridge/blob/main/.agents/skills/livebridge/SKILL.md)** — Mount `github.com/ghchinoy/livebridge` into Gemini Managed Agents (`type: repository`) or load locally to scaffold, `-race`-test, harden, and package custom Go + TypeScript Live apps.

### Official Gemini Live & Reference Application Resources

- **[Gemini 4 Live & Gemini 4 Live Translate Announcement](https://blog.google/innovation-and-ai/models-and-research/gemini-models/gemini-4-live-gemini-4-live-translate/)** — Overview of `gemini-4-live` (unified thinking, extended voice catalog, proactive video) and `gemini-4-live-translate`.
- **[Gemini Live API Documentation (Google AI Studio)](https://aistudio.google.com/docs/live-api)** — Gemini Developer API (`GEMINI_API_KEY`, `v1beta`) guide for `gemini-live-1`, `gemini-live-duplex-1`, `gemini-4-live`, and `gemini-3.8-live` real-time voice and tool sessions.
- **[Gemini 3.8 Live Developer Guide (Google Cloud)](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/guides/gemini-3-8-live)** — Bidi streaming, talking video avatars, custom avatars, replicated voice, and proactivity on Google Cloud.
- **[Gemini 3.8 Live Model Card & Specifications (Google Cloud)](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/gemini/3-8-live)** — Regional availability (`us-central1`), supported modalities, and token/session limits.
- **[Gemini Live Studio (`GoogleCloudPlatform/generative-ai`)](https://github.com/GoogleCloudPlatform/generative-ai/tree/main/gemini/multimodal-live-api/gemini-live-studio)** — Full Google Cloud reference studio application from which `livebridge` was extracted.

---

## Contributing

Pull requests are welcome! For breaking changes to the WebSocket wire protocol or exported Go/TypeScript signatures, please open an issue first to discuss the design.

Before submitting a PR, ensure `make lint` and `make test` pass cleanly (including `make check-bundle` whenever files under `ts/` change).

---

## License

Apache License 2.0 — see [LICENSE](https://github.com/ghchinoy/livebridge/blob/main/LICENSE).
