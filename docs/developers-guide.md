# Developer Guide: Architecture & Implementor Walkthrough

Practical decision guide and architectural explanation for engineers building real-time voice, talking-avatar, tool-using, and proactive applications on **`github.com/ghchinoy/livebridge`** and **`@ghchinoy/livebridge`**.

> **Diátaxis navigation**
>
> - **Tutorial (First 60 Seconds):** [Quickstart](../README.md#quickstart)
> - **Explanation & Decision Guide:** *You are here*
> - **WebSocket vs. WebRTC Best Practices:** [Choosing and Operating a Transport](ws-webrtc-best-practices.md)
> - **How-To Guides (Copy-Paste Patterns):** [Recipes](recipes.md)
> - **Reference (Framing & Close Codes):** [Wire Protocol & API Reference](wire-protocol.md)
> - **Design Record:** [ADR 0001 — Multi-Transport WebRTC & Full-Duplex Architecture](adr/0001-webrtc-live-interactions.md)

## Contents

- [1. Architecture Decision Matrix](#1-architecture-decision-matrix)
- [2. Step-by-Step Implementor Walkthrough](#2-step-by-step-implementor-walkthrough)
- [3. Seven Gemini Live Sharp Edges Solved Under the Hood](#3-seven-gemini-live-sharp-edges-solved-under-the-hood)
- [4. Gemini 4 Live (`v1beta`) Protocol Features](#4-gemini-4-live-v1beta-protocol-features)
- [5. Testing Your Application Without Spending Quota](#5-testing-your-application-without-spending-quota)
- [6. Deploying to Cloud Run & Reverse Proxies](#6-deploying-to-cloud-run--reverse-proxies)
- [7. Pairing `livebridge` with Gemini Managed Agents](#7-pairing-livebridge-with-gemini-managed-agents)
- [8. Official Gemini Live & Reference Resources](#8-official-gemini-live--reference-resources)

---

## 1. Architecture Decision Matrix

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/livebridge-architecture-dark.webp">
  <img alt="LiveBridge switchboard architecture across Browser Tab, Go Server, and Gemini 3.8 Live" src="assets/livebridge-architecture-light.webp">
</picture>

Before writing code, pick a transport plane and one option from each axis below. Every WebSocket entry point speaks the exact same WebSocket wire protocol, while Brokered Direct WebRTC uses `livebridge/interactions` behind the same browser `LiveSession` API (`transport: 'webrtc'`, read `session.capabilities` for adaptive controls). See [WebSocket vs. WebRTC Best Practices](ws-webrtc-best-practices.md) for the complete transport comparison.

### A. Go Backend Entry Point

| Entry Point | When to Choose It | Example |
| :--- | :--- | :--- |
| **`livebridge.NewFixedHandler`** | Your server controls the persona, model, and tools (optionally varied via URL query params in `SpecFromRequest`). Dials Gemini Live immediately on WebSocket upgrade with zero setup frame. | [`01-minimal-voice`](../examples/01-minimal-voice/), [`03-code-assistant`](../examples/03-code-assistant/) |
| **`livebridge.NewDynamicHandler`** | Your UI lets users pick avatars, upload custom `704x1280` / `1280x704` portraits, edit system instructions, or advertise browser WebMCP tools on connect. Reads one `16 MiB` `SessionSpec` JSON frame, enforces server model/location allowlists and a safe-by-default `ClientOverridePolicy`, tightens the read limit to `8 MiB`, and dials. | [`02-avatar-desk`](../examples/02-avatar-desk/), [`04-ops-watchtower`](../examples/04-ops-watchtower/) |
| **`livebridge.NewBridge`** | You have custom pre-dial authentication, multi-step handshake messages, or custom session lifecycle hooks before handing the upgraded `*SafeConn` and upstream `Session` to the switchboard. | Custom BFF gateways |
| **`interactions.NewWebRTCHandler`** | You want full-duplex, overlapping voice & 1 FPS vision with `gemini-live-duplex-1` (or `gemini-live-1`) over the Live Interactions API (`v1beta`, `GEMINI_API_KEY`; Gemini Developer API only). Go brokers zero-token `:webrtc` SDP exchange, HMAC `POST /tools`, and `DELETE` revocation over HTTPS while Opus/VP8 RTP flows directly between browser and Google. | [`05-duplex-webrtc`](../examples/05-duplex-webrtc/) |

> [!NOTE]
> **Safe-by-Default `ClientOverridePolicy` (Breaking Behavior in `v0.2.0`):** `DynamicHandlerConfig.ClientOverridePolicy` (and direct calls to `MergeSessionSpec`) default to denying all policy-sensitive client overrides (`Mode`, `AvatarType`/`AvatarData`, `VoiceName`/`LanguageCode`/`AdaptationPhrases`, `SystemInstruction`, `GroundingContext`, `WelcomeMessage`, `EnableGoogleSearch`, `EnableToolCalling`, `ProactiveAudio`, VAD parameters, and sampling/compression/bitrate limits) while still honoring `AllowedModels`, `AllowedLocations`, and `AllowPageTools` / `PageToolPolicy`. Explicitly opt in to only the field groups your UI needs (`AllowMode`, `AllowAvatar`, `AllowVoiceAndLanguage`, `AllowSystemInstruction`, `AllowGroundingContext`, `AllowWelcomeMessage`, `AllowGoogleSearch`, `AllowToolCalling`, `AllowSamplingAndLimits`, `AllowVAD`, `AllowProactiveAudio`), or call `MergeSessionSpecWithPolicy` directly when using `NewBridge`. Optionally set `RejectDisallowed: true` to close with WebSocket `1007` instead of ignoring disallowed overrides with a structured warning. `NewDynamicHandler` also enforces `InitialConfigTimeout` (default `DefaultInitialConfigTimeout = 10s`, closing idle sockets with `1008` `"Initial session config timeout"` before clearing the deadline for long-lived streams).

### B. Browser Client Packaging

| Entry Point | Toolchain Needed | Best For |
| :--- | :--- | :--- |
| **`github.com/ghchinoy/livebridge/browser`** (`browser.Handler()`) | **None** (`go build` produces a single self-contained binary) | CLI companions, internal tools, Go-embedded HTML apps, portable agent skills (`<script type="module">import { LiveSession } from '/livebridge.js'</script>`). |
| **`@ghchinoy/livebridge`** | Vite / Rollup / esbuild / Webpack (`0` runtime dependencies) | Vanilla TypeScript, React, Vue, or Svelte apps subscribing to `LiveSession` (`EventTarget`) or composing `LiveSocketClient`, `PcmMic`, `PcmPlayer`, `Fmp4Player`, and `VisionCapture` directly. See [`ghchinoy/livebridge-examples`](https://github.com/ghchinoy/livebridge-examples) for complete React 19 (`bilingual-coach`) and Vanilla TS (`whiteboard-architect`) reference apps. |
| **`@ghchinoy/livebridge/lit`** | Vite + `lit ^3.0.0` | Lit 3 Web Component apps using `LiveSessionController` (or granular `ReactiveController`s) to trigger `host.requestUpdate()` automatically. See [`04-ops-watchtower`](../examples/04-ops-watchtower/) and `visual-concierge` in [`ghchinoy/livebridge-examples`](https://github.com/ghchinoy/livebridge-examples). |

### C. Tool Execution Location

| Pattern | How It Works | Best For |
| :--- | :--- | :--- |
| **Server Tools (`FuncRegistry`)** | On WebSocket (`Bridge`), Go functions run asynchronously off `Session.Receive()` with a per-call `context.Context` that cancels on barge-in. On WebRTC (`interactions.NewWebRTCHandler`), the browser relays server tool calls via HMAC-scoped `POST <base>/tools`. | Database queries, local filesystem/CLI tools, authenticated internal RPCs, secret-bearing APIs. |
| **Browser / WebMCP Tools (`WebmcpToolHost` + `AllowPageTools: true`)** | Browser advertises JSON Schema tools on connect and registers them via dual-surface W3C WebMCP detection (`window.toolManager` + `document.modelContext` split-surface with `naturalLanguageProperties` & `Tool#execute()`, Chrome 154–159 `document.modelContext` fallback, `waitForToolsUntil`, `toolactivated`/`toolcancel` `WebmcpLifecycleEvent`s, and `WebmcpDiagnostics.surface`/`execMethod`; see [Dual-Surface W3C WebMCP Adapter](webmcp-adapter.md)). When `SeeVisualResults: true`, any returned `imageDataUrl` (`canvas.toDataURL('image/jpeg')`) is embedded inline in `FunctionResponse.Parts` for same-turn visual grounding (or sent via `{Video}` when `VisualResultDelivery: VisualResultRealtimeVideo` is explicitly set). | Editing an HTML5 `<canvas>`, inspecting DOM state, opening a file picker (`coalesceInFlight: true`), interactive visual workspaces. |

### D. Upstream Authentication (`ClientPool`)

| Credential Source | Default API Version | Models & Audio (`ModeAudio`) | Voices Catalog | Talking Video Avatars (`ModeAvatar`) |
| :--- | :--- | :--- | :--- | :--- |
| **Google Cloud ADC (`GOOGLE_CLOUD_PROJECT`)** — [Guide](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/guides/gemini-3-8-live) · [Model Card](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/gemini/3-8-live) | `v1beta1` (SDK default) | `gemini-3.8-live` (`us-central1`) | Standard prebuilt voices (`Puck`, `Kore`, etc.); rejects extended Developer API names such as `Fola` | **Yes** (`gemini-3.8-live` in `us-central1`; custom avatars require project allowlisting) |
| **Gemini API Key (`GEMINI_API_KEY`)** — [AI Studio Docs](https://aistudio.google.com/docs/models/gemini-3.8-live) | `v1beta` (`DefaultGeminiAPIVersion`) | `gemini-4-live` & `gemini-3.8-live` (WS), plus `gemini-live-duplex-1` & `gemini-live-1` (WebRTC `interactions`) | Extended 2,000+ prebuilt catalog (e.g., `Fola`) via `client.Voices.List(...)` (`BidiGenerateContent`); standard prebuilt voices (`Puck`, `Kore`, etc.) on `interactions` | No (Google Cloud only; `AvatarConfig` returns `1007` on Developer API `v1beta`) |

> [!NOTE]
> **API Version Overrides:** `ClientPool` automatically sets `HTTPOptions.APIVersion = DefaultGeminiAPIVersion` (`"v1beta"`) for `BackendGeminiAPI` so `google.golang.org/genai` does not dial `v1`. Pass `ClientPoolOptions{APIVersion: ...}` if you need to target `v1alpha` or a future `v1` endpoint.

> [!IMPORTANT]
> **Hardened Client-Server Switchboard vs. Direct Browser Ephemeral Tokens:** `livebridge` is intentionally a **client-server hardened switchboard**, not a client-side-only convenience wrapper. Unlike direct browser-to-Gemini WebSockets authenticated with [ephemeral tokens](https://aistudio.google.com/docs/live-api/get-started-websocket), routing through the Go `Bridge` lets you: (1) authenticate with Google Cloud ADC / IAM (required for `ModeAvatar` and Vertex AI, where ephemeral tokens are not supported), (2) enforce `OriginPolicy`, payload caps, and model/location allowlists server-side, (3) execute secret-bearing server tools (`FuncRegistry`) and inject untrusted background alerts (`AlertBusOf[T]`) without exposing credentials to the browser, and (4) guarantee deterministic dual-socket teardown (`Bridge.Shutdown`) and race-free farewells (`TerminateGate`). Use direct browser ephemeral tokens only when you want a zero-proxy, client-only Gemini Developer API (`AUDIO`) app with no server-side tools or Vertex AI requirements.

---

## 2. Step-by-Step Implementor Walkthrough

### Step 1: Create the HTTP Server & Client Pool

Always construct your `*http.Server` with `livebridge.NewHTTPServer(addr, mux)` rather than `&http.Server{ReadTimeout: ..., WriteTimeout: ...}`: standard HTTP read/write timeouts kill upgraded WebSocket streams mid-conversation, whereas `NewHTTPServer` applies slowloris `ReadHeaderTimeout` (`10s`) and `IdleTimeout` (`120s`) while leaving upgraded streams uncapped.

```go
clients, err := livebridge.NewClientPoolFromEnv()
if err != nil {
  log.Fatal(err)
}
origins := livebridge.NewOriginPolicyFromEnv() // Honors ALLOWED_ORIGINS + loopback dev
mux := http.NewServeMux()
```

### Step 2: Configure `SessionSpec`

`SessionSpec` is the single declarative struct for both static (`NewFixedHandler`) and client-merged (`NewDynamicHandler`) sessions:

```go
spec := livebridge.SessionSpec{
  Mode:                     livebridge.ModeAudio,
  Model:                    livebridge.DefaultModel, // "gemini-3.8-live"
  Location:                 livebridge.DefaultLocation, // "us-central1"
  VoiceName:                "Puck",
  LanguageCode:             "en-US",
  WelcomeMessage:           "Hi! How can I help today?",
  SystemInstruction:        "You are a concise engineering advisor.",
  GroundingContext:         optionalReferenceDocs, // Auto-truncated safely by rune count
  EnableGoogleSearch:       livebridge.Bool(true),
  ProactiveAudio:           livebridge.Bool(true), // Auto-gated off on non-3.8/non-lite models
  ContextWindowCompression: livebridge.Bool(true), // SlidingWindow for long sessions
}
```

### Step 3: Bind the Browser Session (`LiveSession`) & Accessible Live Transcript

In the browser, `LiveSession` coordinates microphone capture, speaker/video playback, barge-in flushing, page tools, and procedural alert chimes behind a single `EventTarget`. Pair it with `syncTranscriptLog` (and `getSpeakerLabel` for custom speaker names or custom turn renderers) so streaming transcripts update in place on a `role="log"` / `aria-live="polite"` container without calling `replaceChildren()`, which would force screen readers to re-read the entire history on every delta:

```ts
import { LiveSession, syncTranscriptLog, getSpeakerLabel } from '@ghchinoy/livebridge';

const transcriptEl = document.querySelector<HTMLElement>('#transcript')!;
const session = new LiveSession({
  mode: 'audio',
  onWarning: (msg) => showBanner(msg), // Surfaces 1007, 1009, 1011, or 10m cap
});

session.addEventListener('change', () => {
  syncTranscriptLog(transcriptEl, session.transcript, {
    labels: { user: 'You', assistant: 'Advisor' }, // Optional overrides for getSpeakerLabel()
  });
  updateControls({
    connected: session.isConnected,
    recording: session.isRecording,
    muted: session.isMuted,
  });
});

await session.connect({ endpoint: '/ws/live' });
```

> [!TIP]
> For custom DOM templates (such as Lit or design-system cards), pass `renderItem` / `updateItem` to `syncTranscriptLog` and call `getSpeakerLabel(item.type, labels)` so speaker headers stay consistent across `user`, `assistant`, and `tool` turns. For full-duplex WebRTC rolling captions, key caption nodes by `RollingCaptionRow.id` and fall back to `syncTranscriptLog` when `rollingCaptions.rows` is empty (see [Recipe §6](recipes.md#6-brokered-direct-webrtc-with-gemini-live-duplex-1-full-duplex--visual-hud)).

### Step 4: Upgrade to Talking Video Avatars & Live Vision

To switch from raw 24 kHz PCM audio to a talking video avatar:

1. **Server:** Set `Mode: livebridge.ModeAvatar` and `AvatarData: "Kira"` (or use `NewDynamicHandler` with `ClientOverridePolicy{AllowMode: true, AllowAvatar: true, AllowVoiceAndLanguage: true}` so the client can pass either a preset name or a custom `data:image/jpeg;base64,...` portrait/landscape image).
2. **Browser:** Pass a `<video playsinline>` element (**without `autoplay`**, so browser autoplay does not race `Fmp4Player`'s jitter pre-roll cushion) to `session.connect({ mode: 'avatar', endpoint: '/ws', videoElement })`. If accepting user image uploads, run `const cropped = await prepareAvatarImage(fileDataUrl)` first so arbitrary square or phone photos are center-cropped to `704x1280` or `1280x704`.
3. **Live Camera / Screen Vision:** Call `await session.toggleCamera(() => pipVideoEl)` or `await session.toggleScreenShare(() => pipVideoEl)` during an active session to stream 1 FPS JPEG frames upstream alongside smooth native-FPS local preview.

### Step 5: Add Tools or Background Alerts

- **Server Go tools:** Create `reg := livebridge.NewFuncRegistry()`, call `reg.Register(decl, handlerFn)`, and pass `Registry: reg` to `FixedHandlerConfig` or `DynamicHandlerConfig`.
- **Browser WebMCP tools:** Create `const toolHost = new WebmcpToolHost()`, register tools with `const ready = toolHost.register([...]); toolHost.waitForToolsUntil(ready);` (cleaning up with `toolHost.unregisterAll()` on teardown), pass `toolHost` to `new LiveSession({ toolHost })`, connect with `advertisePageTools: true`, and enable `AllowPageTools: true` (plus `PageToolPolicy{AllowedNames: ...}` and `SeeVisualResults: true`) on `DynamicHandlerConfig`. See [Recipe §4 (WebMCP Best Practices)](recipes.md#4-browser-webmcp-page-tools-with-visual-snapshots--lit-3).
- **Background operational alerts:** Create `alerts := livebridge.NewAlertBus(16)`, pass `AlertBus: alerts` + `FormatAlert` (using `livebridge.FormatUntrustedAlert(...)`) to your handler config, and call `alerts.Publish(...)` from any webhook or background goroutine.
- **Privacy-safe lifecycle telemetry:**
  - **WebSocket (`Bridge` / `NewFixedHandler` / `NewDynamicHandler`):** Configure `BridgeConfig.OnSessionEnd` (handler-wide) and/or `SessionHooks.OnSessionEnd` (per-session via `SessionSetup`) to receive a privacy-safe `livebridge.SessionStats` summary (`Turns`, `InterruptedTurns`, `ToolCalls`, `ToolCancellations`, `ToolCounts`, `DurationMs`) once on `Bridge.Shutdown`, with zero prompt, transcript, or argument text. `ToolRunner` also emits structured `slog` entries with `execMs` and `ok`.
  - **Brokered Direct WebRTC (`interactions.NewWebRTCHandler`):** Configure `OnSessionStart`, `OnToolCall`, and `OnSessionEnd` on `interactions.WebRTCHandlerConfig` alongside a shared `SessionSecret` to export privacy-safe `SessionStartEvent`, `ToolCallEvent` (`execMs`, `timedOut`), and `SessionEndEvent` (`durationMs`, `revoked`) metrics statelessly across Cloud Run replicas. See [Recipe §7](recipes.md#7-privacy-safe-session-telemetry--accessible-live-transcripts) and [Deployment Guide](deployment.md).

---

## 3. Seven Gemini Live Sharp Edges Solved Under the Hood

1. **Deterministic Dual-Socket Teardown (`Bridge.Shutdown`):**
   `google.golang.org/genai`'s `Live.Connect` uses `ctx` only during the dial handshake—canceling `ctx` later leaves the upstream Bidi stream open. `Bridge.Shutdown` (`sync.Once`) cancels timers and in-flight tool contexts, sends an RFC 6455 close frame with a `1s` write deadline (`SafeConn.WriteClose`), and explicitly closes both `upstream` and `ws` on every exit path.
2. **Interrupted Farewell Turn Race (`TerminateGate`):**
   When `session.terminate()` injects a goodbye prompt while the model is mid-sentence, Gemini Live emits `Interrupted`, then `TurnComplete` for the *aborted* turn (~140 ms later), and finally a second `TurnComplete` for the spoken farewell. `TerminateGate` uses atomic state (`terminating` + `pendingInterrupt`) to skip the aborted turn's `TurnComplete` so farewells are never cut off.
3. **Ordered `SetupComplete` Greeting & Alert Gate:**
   `Bridge` waits for upstream `SetupComplete`, injects `GreetingPrompt` first, and only then unblocks `alertLoop` (`setupReady`) so pre-session `AlertBus` backlog items never collide with session setup.
4. **Asymmetric Transcript Accumulation (`TranscriptAssembler`):**
   Gemini Live sends `InputTranscription` partials as *replacement* strings for the current user utterance, whereas `OutputTranscription` partials arrive as *incremental deltas* to append. `TranscriptAssembler` handles both modes immutably and appends ` —` when `interrupted` fires.
5. **fMP4 Codec Sniffing, Jitter Pre-Roll & Inter-Turn PTS Gap Jumping (`SniffMP4` + `Fmp4Player`):**
   Avatar models emit fMP4 fragments only while speaking, creating presentation-timestamp gaps between turns that stall Chrome's MSE demuxer (`BUFFERING_HAVE_NOTHING`). `SniffMP4` parses `ftyp`/`avcC` from the first fragment, `populateBridgeConfig()` enables `EmitTurnComplete = true` automatically for `ModeAvatar`, and `Fmp4Player` applies a jitter pre-roll cushion (`preRollMs` / `maxPreRollWaitMs`, flushed immediately via `notifyTurnComplete()` on short turns), performs range-aware PTS gap recovery on `updateend`, trims buffered future audio/video on barge-in (`flushAndAbort`), and evicts old ranges on `QuotaExceededError`. Debug telemetry (`localStorage.setItem('ga_debug_fmp4', '1')` or `debugTelemetry: true`) is cached on `attach()` and synced across tabs via `storage` events (same-tab `localStorage` toggles take effect on the next `attach()`).
6. **Audio-Reactive Mute Graph (`PcmPlayer`):**
   `PcmPlayer` routes `BufferSource -> AnalyserNode -> OutputGainNode -> destination`. Muting sets `OutputGainNode.gain.value = 0` downstream of `AnalyserNode`, so waveform/frequency visualizers stay alive even while speaker audio is muted.
7. **Pre-Dial `1007` Validation (`BuildConnectConfig` + `ParseImageDimensions`):**
   Requesting `[AUDIO, VIDEO]` together, passing a square (`1024x1024`) custom avatar, enabling `ProactiveAudio` on `3.5-flash`, or sending an empty `AutomaticActivityDetection` struct all fail upstream with `1007`. `BuildConnectConfig` enforces every invariant in Go before dialing.

---

## 4. Gemini 4 Live (`v1beta`) Protocol Features

When targeting `gemini-4-live` on the Gemini Developer API (`v1beta`), `livebridge` exposes four protocol capabilities across both Go and TypeScript:

1. **Unified Thinking (`ThinkingConfig`):**
   Configure `SessionSpec.ThinkingLevel` (`"MINIMAL"`, `"LOW"`, `"MEDIUM"`, `"HIGH"`) **or** `SessionSpec.ThinkingBudget` (`*int32 >= 0`)—setting both or a negative budget fails pre-dial in `BuildConnectConfig` with `1007`. Set `IncludeThoughts: livebridge.Bool(true)` to stream model reasoning parts (`part.Thought == true`) as separate `"thought"` frames (`onThought` / `thought` event on `LiveSession`) without polluting `TranscriptAssembler`. Client overrides require `ClientOverridePolicy.AllowThinking: true`.
2. **Async `NON_BLOCKING` Tools & Scheduling:**
   Declare non-blocking server tools with `FuncSpec{Declaration, Behavior: "NON_BLOCKING", Scheduling: "WHEN_IDLE"}` via `FuncRegistry.RegisterSpec` or `RegisterWithMeta` (returning `ToolResponseMeta{Scheduling, WillContinue}`), and browser tools via `PageTool.Behavior` (`WebmcpToolDefinition.behavior` / `PageCallOptions` / `CompletePageCallWithOptions`). Setting `willContinue: true` keeps a pending page call active for streaming responses. When `IsDeepThinking(spec)` is true (`ThinkingLevel` of `LOW`/`MEDIUM`/`HIGH` or `ThinkingBudget > 0`), `ToolRunnerConfig.OmitScheduling` is automatically enabled so `FunctionResponse.Scheduling` is omitted on `gemini-4-live`. Track turn lifecycle via `interaction_status` (`"IN_PROGRESS"` / `"IDLE"`) and `generation_complete`.
3. **Session Resumption & `GoAway`:**
   Enable `SessionSpec.SessionResumption` (with optional `ResumptionHandle` and `ResumptionTransparent`)—gated for clients by `ClientOverridePolicy.AllowSessionResumption`—to receive `session_resumption_update` (`resumable`, `newHandle`, `lastConsumedClientMessageIndex`) and `go_away` (`timeLeftMs`) frames on `LiveSession` (`resumptionHandle`, `resumable`, `onSessionResumptionUpdate`, `onGoAway`). Session resumption is active on Gemini Developer API `v1beta` and currently dormant on Vertex AI `v1beta1`.
4. **Mid-Session `contextUpdate` (Zero-Reconnect Updates):**
   Call `session.updateContext({ systemInstruction, tools })` (`LiveSocketClient.sendContextUpdate` / `LiveSessionController.updateContext`) to push dynamic WebMCP `toolchange` updates or instruction changes over the open WebSocket without reconnecting. On the server, `Bridge.SendContextUpdate` enforces `ClientOverridePolicy.AllowSystemInstruction` and `AllowPageTools` + `PageToolPolicy` while preserving server-registered tools and Google Search.
5. **Turn Coverage, Media Resolution, & Hybrid VAD (`audio_stream_end`):**
   - `SessionSpec.TurnCoverage` (`ClientOverridePolicy.AllowVAD`) sets `RealtimeInputConfig.TurnCoverage` (`TURN_INCLUDES_ONLY_ACTIVITY`, `TURN_INCLUDES_ALL_INPUT`, or `TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO`). Because Vertex AI `v1beta1` rejects `TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO` with `1007`, `NewFixedHandler` and `NewDynamicHandler` populate `SessionSpec.Backend` automatically from `BackendReporter` (`*ClientPool`) and `BuildConnectConfig` omits it with a warning on Vertex AI / `ModeAvatar`.
   - `SessionSpec.MediaResolution` (`ClientOverridePolicy.AllowMediaResolution`, omitted by default) sets `LiveConnectConfig.MediaResolution` (`MEDIA_RESOLUTION_LOW` / `MEDIUM` / `HIGH`); keep omitted unless high-detail vision warrants the extra ~274 image tokens/frame.
   - `PcmMic.onAudioStreamEnd` automatically sends `{"type": "audio_stream_end"}` → `SendRealtimeInput({AudioStreamEnd: true})` when a live microphone stops or soft-mutes (skipped during `terminate()`/`disconnect()` and once `TerminateGate` is armed), cutting end-of-speech TTFA by ~650–960 ms without waiting out `SilenceDurationMs`. Also callable manually via `LiveSession.sendAudioStreamEnd()`.

---

## 5. Testing Your Application Without Spending Quota

Because `NewFixedHandler`, `NewDynamicHandler`, and `NewBridge` accept the small `livebridge.Connector` and `livebridge.Session` interfaces, your application's HTTP routes, origin checks, session configs, tools, and alert fan-out can be tested hermetically in milliseconds with `go test -race`:

```go
type fakeSession struct {
  recvCh chan *genai.LiveServerMessage
  done   chan struct{}
}

func (s *fakeSession) SendRealtimeInput(genai.LiveSendRealtimeInputParameters) error { return nil }
func (s *fakeSession) SendToolResponse(genai.LiveSendToolResponseParameters) error   { return nil }
func (s *fakeSession) Receive() (*genai.LiveServerMessage, error) {
  select {
  case m := <-s.recvCh:
    return m, nil
  case <-s.done:
    return nil, io.EOF
  }
}
func (s *fakeSession) Close() error {
  select {
  case <-s.done:
  default:
    close(s.done)
  }
  return nil
}

type fakeConnector struct{ s *fakeSession }

func (c fakeConnector) Connect(context.Context, string, string, *genai.LiveConnectConfig) (livebridge.Session, error) {
  return c.s, nil
}
```

Pass `fakeConnector{s}` into `NewFixedHandler` / `NewDynamicHandler`, wrap it in `httptest.NewServer`, and dial with `websocket.DefaultDialer.Dial(...)`—see [`examples/01-minimal-voice/main_test.go`](../examples/01-minimal-voice/main_test.go) and [`examples/04-ops-watchtower/main_test.go`](../examples/04-ops-watchtower/main_test.go) for complete working examples.

---

## 6. Deploying to Cloud Run & Reverse Proxies

1. **Request timeout (`>= 600s`):** Gemini Live sessions run up to 10 minutes (`9m55s` `DefaultSessionCap`). Set Cloud Run `--timeout=600` (or `900`) so the ingress proxy does not sever active WebSockets at 300 seconds.
2. **Origins (`ALLOWED_ORIGINS`):** Same-origin Cloud Run deployments work with zero configuration. If your frontend is hosted on a separate domain (such as Firebase Hosting), set `ALLOWED_ORIGINS="https://your-frontend.web.app"`.
3. **Multi-instance `AlertBus`:** `AlertBus` fans out across all WebSocket sessions connected to the same Go process. If scaling beyond a single Cloud Run instance and broadcasting webhooks via `AlertBus`, back the webhook publisher with Cloud Pub/Sub or Redis so every instance receives published alerts.

---

## 7. Pairing `livebridge` with Gemini Managed Agents

Google-hosted [Gemini Managed Agents](https://aistudio.google.com/docs/managed-agents-quickstart) sandboxes (`antigravity-preview-09-2026`) run inside isolated Linux VMs with **outbound-only** networking (`POST /v1beta/interactions` SSE data plane and a 15-minute idle auto-stop), so they do not accept inbound browser WebSockets directly.

Instead, pairing **`livebridge` as the thin, stateless Realtime Voice/Avatar Edge** with **Managed Agents as the Zero-Trust Code & Credential Sandbox** gives you sub-second voice/avatar responsiveness *and* isolated autonomous execution:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/managed-agents-split-dark.webp">
  <img alt="Fast voice edge (livebridge + gemini-3.8-live) paired with Gemini Managed Agents sandbox (antigravity-preview-09-2026 + write-only credentials egress proxy)" src="assets/managed-agents-split-light.webp">
</picture>

- **Zero shell or 3rd-party secrets on the `livebridge` server:** Your Go container stays distroless and stateless; GitHub PATs, OAuth2 refresh tokens, and API keys live in Managed Agents' write-only [Credentials API (`/v1beta/credentials`)](https://aistudio.google.com/docs/agent-credentials) and are injected on the wire by Google's egress proxy.
- **Async SSE progress via `AlertBus`:** Long-running sandbox tasks (`10–90s`) stream `InteractionSSEStreamEvent`s in a background goroutine, publishing milestone summaries to `AlertBus` (`ChimeSynth` + spoken updates) and downloading generated charts from `/v1beta/environments/{id}/files/...` for UI display and `SendRealtime({Video})` visual inspection. See `samples/antigravity-voice-desk` in [`ghchinoy/livebridge-examples`](https://github.com/ghchinoy/livebridge-examples).

---

## 8. Official Gemini Live & Reference Resources

- **[Gemini 4 Live & Gemini 4 Live Translate Announcement](https://blog.google/innovation-and-ai/models-and-research/gemini-models/gemini-4-live-gemini-4-live-translate/)** — Unified thinking, extended prebuilt voice catalog, proactive video, and real-time translation.
- **[Gemini Live API Documentation (Google AI Studio)](https://aistudio.google.com/docs/live-api)** — Using `gemini-live-1`, `gemini-live-duplex-1`, `gemini-4-live`, and `gemini-3.8-live` with a Gemini Developer API key (`GEMINI_API_KEY`, `v1beta`).
- **[Gemini 3.8 Live Developer Guide (Google Cloud)](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/guides/gemini-3-8-live)** — Authoritative guide to Bidi streaming, talking video avatars, custom avatar image requirements, replicated voice, and proactive audio.
- **[Gemini 3.8 Live Model Card (Google Cloud)](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/gemini/3-8-live)** — Endpoint regions, supported input/output modalities, and session caps.
- **[W3C WebMCP Specification & Best Practices](https://github.com/webmachinelearning/webmcp)** — Imperative `window.toolManager` + `document.modelContext` dual-surface tool registration (`naturalLanguageProperties`, `Tool#execute()`, `waitForToolsUntil`, `toolactivated`/`toolcancel`, annotations, security model; see [Dual-Surface W3C WebMCP Adapter](webmcp-adapter.md)) and [implementation status](https://github.com/webmachinelearning/webmcp/blob/main/implementation-status.md).
- **[Gemini Live Studio (`GoogleCloudPlatform/generative-ai`)](https://github.com/GoogleCloudPlatform/generative-ai/tree/main/gemini/multimodal-live-api/gemini-live-studio)** — Full-featured reference application showcasing `livebridge`'s switchboard and browser media architecture at scale.
- **[`ghchinoy/livebridge-examples`](https://github.com/ghchinoy/livebridge-examples)** — External multi-framework showcase apps (Lit 3, Vanilla TS, React 19, and Zero-Node Go).
