---
name: livebridge
description: >-
  Use when scaffolding, implementing, hardening, testing, or deploying
  real-time Gemini Live voice, talking-avatar, full-duplex WebRTC, 1 FPS vision,
  WebMCP page-tool, or Managed Agents sandbox applications in Go
  (github.com/ghchinoy/livebridge, livebridge/interactions, livebridge/browser,
  livebridge/auth, livebridge/managedagent) and TypeScript
  (@ghchinoy/livebridge, @ghchinoy/livebridge/lit). Mountable directly in
  Gemini Managed Agents (type: repository).
license: Apache-2.0
---

# `livebridge` Application Builder & Hardening Skill

Build, race-test, harden, and package real-time Gemini Live voice and talking-avatar applications using paired Go (`github.com/ghchinoy/livebridge`) and TypeScript (`@ghchinoy/livebridge`) libraries without copying WebSocket, Web Audio, MSE fMP4, or auth boilerplate.

For exact Go & TypeScript struct fields, constructors, and wire-frame names, consult [`references/api-cheatsheet.md`](./references/api-cheatsheet.md).

## Mounting in Gemini Managed Agents (`type: repository`)

Mount `github.com/ghchinoy/livebridge` into a Gemini Managed Agent (`antigravity-preview-09-2026` or a saved custom agent) so the sandbox discovers `.agents/skills/livebridge/SKILL.md` automatically:

```json
{
  "agent": "antigravity-preview-09-2026",
  "environment": {
    "mode": "on_demand",
    "sources": [
      {
        "type": "repository",
        "url": "https://github.com/ghchinoy/livebridge.git",
        "mount_path": "/workspace/livebridge"
      }
    ]
  }
}
```

---

## 1. Choose the Transport Plane & Stack Tier

Pick a **transport plane**, a **frontend packaging tier**, and a **Go handler entry point** before writing code (see `docs/ws-webrtc-best-practices.md` for the full comparison):

| Transport Plane | Upstream API & Models | Choose When |
| :--- | :--- | :--- |
| **WebSocket Switchboard (`livebridge`)** | `BidiGenerateContent` (`v1beta1` Vertex AI or `v1beta` Gemini API); `gemini-3.8-live`, `gemini-live-1`, `gemini-4-live` | You need `ModeAvatar` (fMP4 talking avatars), Vertex AI ADC/IAM (`GOOGLE_CLOUD_PROJECT`), server-side media mediation/`AlertBus`, or 70+ languages. |
| **Brokered Direct WebRTC (`livebridge/interactions`)** | Live Interactions `v1beta` (`GEMINI_API_KEY`, Gemini Developer API only); `gemini-live-duplex-1`, `gemini-live-1` | You want full-duplex overlapping voice (`BC`/`INT` steering), browser-native Opus AEC/jitter, and Cloud Run HTTPS-only ingress. |

| Frontend Tier | Packages | When to Choose |
| :--- | :--- | :--- |
| **Zero-Node Single-Binary Go** | `github.com/ghchinoy/livebridge` + `github.com/ghchinoy/livebridge/browser` | CLI companions, internal ops tools, embedded HTML apps. Mount `mux.Handle("GET /livebridge.js", browser.Handler())` (plus `mux.Handle("GET /pcm-processor.js", browser.WorkletHandler())` with `workletUrl: '/pcm-processor.js'` for strict CSP without `blob:` workers) and `import { LiveSession } from '/livebridge.js'`—zero `package.json` or bundler. |
| **Vite + Lit 3** | `@ghchinoy/livebridge` + `@ghchinoy/livebridge/lit` (`lit ^3.0.0`) | Web Component UIs using `LiveSessionController` (or granular `LiveSocketController`, `PcmMicController`, `PcmPlayerController`, `Fmp4PlayerController`, `VisionCaptureController`) for automatic `host.requestUpdate()` and `hostDisconnected()` cleanup. |
| **Vite + Vanilla TS / React / Svelte** | `@ghchinoy/livebridge` (`0` runtime deps) | Framework-idiomatic apps subscribing to `LiveSession` (`EventTarget`: `'change'`, `'rms'`, `'warning'`, `'alert'`, `'thought'`, `'usage'`, `'step'`, `'disconnect'`) or composing `LiveSocketClient`, `LiveWebRTCTransport`, `PcmMic`, `PcmPlayer`, `Fmp4Player`, and `VisionCapture`. |

| Go Handler | Config Type | When to Choose |
| :--- | :--- | :--- |
| `livebridge.NewFixedHandler` | `FixedHandlerConfig` | Server owns persona, model, and tools (optionally adjusted per request via `SpecFromRequest`). Dials Gemini Live immediately on WebSocket upgrade with no client setup frame. |
| `livebridge.NewDynamicHandler` | `DynamicHandlerConfig` | Browser sends one `16 MiB` initial `SessionSpec` JSON frame (`InitialConfigTimeout` default `10s` -> `1008` on idle sockets) merged onto `Defaults` via safe-by-default `ClientOverridePolicy`, then drops read limit to `8 MiB`. |
| `interactions.NewWebRTCHandler` | `WebRTCHandlerConfig` | Mount with `interactions.MountWebRTC(mux, "/api/live/duplex", h)` (mounts both `<base>` and `<base>/`). Brokers zero-token `:webrtc` SDP exchange, `/reconnect`, HMAC-scoped `/tools`, and `DELETE` revocation without exposing `GEMINI_API_KEY`. |

---

## 2. Scaffold the Go Switchboard Backend

1. **Create `ClientPool` (`NewClientPoolFromEnv`) & `NewHTTPServer`:**
   - **Vertex AI (`GOOGLE_CLOUD_PROJECT`, SDK `v1beta1`):** Default `gemini-3.8-live` in `us-central1` (`DefaultVertexAIModel` / `DefaultModel`, `DefaultLocation`). Required for `ModeAvatar` (`PresetAvatars` and allowlisted `CustomizedAvatar`).
   - **Gemini Developer API (`GEMINI_API_KEY` / `GOOGLE_API_KEY`, `DefaultGeminiAPIVersion = "v1beta"`):** Default `gemini-live-1` (`DefaultGeminiAPIModel` via `DefaultModelForBackend`); also supports `gemini-4-live` and `gemini-3.8-live` `ModeAudio` + tool sessions (`v1` does not serve `BidiGenerateContent`; `ClientPool` forces `v1beta` automatically). Note: `gemini-live-duplex-1` is Interactions WebRTC-only and rejected pre-dial on Bidi WebSocket.
   - Always serve with `livebridge.NewHTTPServer(addr, handler)` and `livebridge.RunHTTPServer(ctx, srv)` (backed by `signal.NotifyContext`)—never set `http.Server.ReadTimeout` or `WriteTimeout`, which kill upgraded ~10-minute WebSockets.

2. **Opt in explicitly to `ClientOverridePolicy` (Default-Deny since `v0.2.0`):**
   `DynamicHandlerConfig.ClientOverridePolicy` (and `MergeSessionSpec`) denies all policy-sensitive client overrides by default. Enable only the groups your UI requires:

   ```go
   wsHandler := livebridge.NewDynamicHandler(livebridge.DynamicHandlerConfig{
     Connector:        clients, // *livebridge.ClientPool (implements Connector + BackendReporter)
     AllowedModels:    []string{livebridge.ModelGemini38Live, livebridge.ModelGeminiLive1, livebridge.ModelGemini4Live},
     AllowedLocations: []string{livebridge.DefaultLocation, "global"},
     Defaults: livebridge.SessionSpec{
       Mode:                     livebridge.ModeAudio,
       Location:                 livebridge.DefaultLocation,
       VoiceName:                "Puck",
       SystemInstruction:        "You are a concise voice advisor.",
       ProactiveAudio:           livebridge.Bool(true), // Supported on gemini-3.8-live, gemini-live-1, gemini-4-live, and lite
       ContextWindowCompression: livebridge.Bool(true),
     },
     ClientOverridePolicy: livebridge.ClientOverridePolicy{
       AllowMode:              true,
       AllowAvatar:            true,
       AllowVoiceAndLanguage:  true,
       AllowVAD:               true, // Includes SilenceDurationMs, ActivityHandling, TurnCoverage
       AllowThinking:          true, // ThinkingLevel OR ThinkingBudget + IncludeThoughts
       AllowSessionResumption: true, // SessionResumption, ResumptionHandle, ResumptionTransparent
       RejectDisallowed:       true, // Close pre-dial with 1007 on disallowed overrides
     },
     AllowPageTools:   true,
     SeeVisualResults: true, // VisualResultInlineParts default (FunctionResponse.Parts)
   })
   ```

3. **Configure Gemini 4 Live, Turn Coverage, Media Resolution & `context_update`:**
   - **Thinking (`ThinkingConfig`):** Set `ThinkingLevel` (`"MINIMAL"`, `"LOW"`, `"MEDIUM"`, `"HIGH"`) **or** `ThinkingBudget` (`*int32 >= 0`)—setting both fails pre-dial in `BuildConnectConfig` with `1007`. Set `IncludeThoughts: livebridge.Bool(true)` to emit `"thought"` frames (`onThought`) isolated from `TranscriptAssembler`. When `IsDeepThinking(spec)` is true, `NewFixedHandler`/`NewDynamicHandler` automatically set `ToolRunnerConfig.OmitScheduling: true`.
   - **Session Resumption (`v1beta`):** Enable `SessionResumption: livebridge.Bool(true)` (and `ResumptionTransparent: livebridge.Bool(true)`) to receive `"session_resumption_update"` and `"go_away"` frames (`session.resumptionHandle`, `session.resumable`, `connect({ onSessionResumptionUpdate, onGoAway })`, or `'sessionresumptionupdate'` / `'goaway'` events); pass `resumptionHandle` on reconnect.
   - **Backend-Guarded `TurnCoverage` & `MediaResolution`:** `ValidTurnCoverage` accepts `TURN_INCLUDES_ONLY_ACTIVITY`, `TURN_INCLUDES_ALL_INPUT`, and `TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO`. Because Vertex AI `v1beta1` rejects `TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO` with `1007`, handlers populate `SessionSpec.Backend` via `BackendReporter` (`ClientPool.Backend()`) and `BuildConnectConfig` omits it automatically on Vertex AI / `ModeAvatar`. Keep `MediaResolution` (`MEDIA_RESOLUTION_LOW` / `MEDIUM` / `HIGH`, gated by `AllowMediaResolution`) omitted unless needed (`HIGH` adds ~274 image tokens/frame).
   - **Mid-Session `context_update`:** Call `session.updateContext({ systemInstruction, tools })` (`LiveSessionController.updateContext`) to push instruction or WebMCP tool updates without reconnecting (`Bridge.SendContextUpdate` preserves `ServerDeclarations` and `EnableGoogleSearch`).

### Brokered Direct WebRTC (`github.com/ghchinoy/livebridge/interactions`)

1. **Go Broker (`interactions.NewWebRTCHandler`):** Mount with `interactions.MountWebRTC(mux, "/api/live/duplex", h)` (covers both `<base>` and `<base>/`). Enforce `OriginPolicy` (plus `origins.ProtectMutation(true, next)` on JSON `POST`/`PUT`/`PATCH`/`DELETE` routes), `AllowedModels` (`interactions.DefaultAllowedModels()`), `ClientOverridePolicy`, `ClientDuplexPolicy` (default-deny), and optional `Registry` (`FuncRegistry` with zero-dep `livebridge.RegisterTyped[In, Out]` / `RegisterTypedSpec`, executed via HMAC-scoped `POST <base>/tools`) + `AllowPageTools` / `PageToolPolicy`. For multi-tenant proactive alerts, use `livebridge.NewOwnerAlertBuses(16)` keyed by `auth.OwnerKey(r.Context())` via `SessionSetup`. See `examples/05-duplex-webrtc/main.go` and `examples/04-ops-watchtower/main.go`.
2. **Browser `LiveSession` (`transport: 'webrtc'`):** Use `session.disconnect({ preserveMic: true })` (also supported on `LiveSessionController.disconnect`) to keep live mic tracks across planned two-layer reconnects, `createHudChannel({ deferWhileSpeaking: true })` for RMS-gated non-urgent HUD cues, and `@ghchinoy/livebridge/worklet` (typed) when bundling the strict-CSP AudioWorklet in Vite:
   ```ts
   await session.connect({
     transport: 'webrtc',
     endpoint: '/api/live/duplex',
     advertisePageTools: true,
     initialPayload: { liveModel: 'gemini-live-duplex-1', voiceName: 'Puck', languageCode: 'en-US' },
     duplex: { backchannel: 'HIGH', interruption: 'LOW', enableVisualHud: true, greetFirst: true },
     onUsage: (usage) => renderUsage(usage),
   });
   ```
   - Read `session.capabilities` (`fullDuplex`, `supportsTextInput`, `supportsAvatar`, `supportsVisualHud`) to hide unsupported controls (e.g. mid-session text input is unsupported on `duplex-1`).
   - Render overlapping speech with `RollingCaptionAssembler` (`session.rollingCaptions?.rows` / `.history`).
   - Send non-verbal visual cues via `VisualHudChannel` (`const hud = session.createHudChannel(); await hud?.sendBurst({ text: 'SLOW DOWN', urgent: false });`) on `stream_id: "hud"`.
   - Pass a persistent caller-owned `MediaStream` via `webrtc: { micStream }` (or `stopMicTracksOnDisconnect: false`) to preserve live microphone tracks across two-layer WebRTC reconnects.
   - Read cumulative multi-leg stats from `session.usage` (`audioSeconds`, `audioVideoSeconds`, `inputTokens`, `outputTokens`, `thoughtTokens`, `googleSearches`, `legs`).

---

## 3. Wire Server Tools, Dec 2026 WebMCP & Hybrid VAD

### Server-Side Go Tools (`FuncRegistry`, `RegisterJSON`, `Use` Middleware & `NON_BLOCKING`)

Register synchronous or `NON_BLOCKING` server tools on `livebridge.NewFuncRegistry()`. Use `RegisterJSON` + `NormalizeJSONSchema` to bridge JSON-Schema-native frameworks (Genkit Go `genkit.DefineTool`, MCP) without manual `*genai.Schema` translators, and attach cross-cutting telemetry/OTel spans via `reg.Use(...)` + `livebridge.ToolCallContextFrom(ctx)`. Confine filesystem tools with `os.OpenRoot`, `filepath.IsLocal`, and `io.LimitReader`:

```go
reg := livebridge.NewFuncRegistry()
reg.RegisterWithMeta(livebridge.FuncSpec{
  Behavior:   "NON_BLOCKING",
  Scheduling: "WHEN_IDLE", // WHEN_IDLE | INTERRUPT | SILENT (auto-omitted in deep thinking)
  Declaration: &genai.FunctionDeclaration{
    Name:        "render_report",
    Description: "Renders a PNG status chart.",
    Parameters:  &genai.Schema{Type: genai.TypeObject},
  },
}, func(ctx context.Context, args map[string]any) (map[string]any, livebridge.ToolResponseMeta, error) {
  pngBytes, err := buildPNG(ctx, args)
  if err != nil {
    return nil, livebridge.ToolResponseMeta{}, err
  }
  return map[string]any{"status": "ok"}, livebridge.ToolResponseMeta{
    Parts: []*genai.FunctionResponsePart{
      genai.NewFunctionResponsePartFromBytes(pngBytes, "image/png"),
    },
  }, nil
})
```

### Browser Dec 2026 W3C WebMCP (`WebmcpToolHost` + `WebmcpHeaders`)

1. **Go HTTP Middleware:** Wrap your mux with `livebridge.WebmcpHeaders(livebridge.NewWebmcpHeadersFromEnv(), mux)` to emit `Permissions-Policy: tools=(self)` (`DefaultWebmcpPermissionsPolicy`) and multi-origin `Origin-Trial` headers from `WEBMCP_OT_TOKEN`. Restrict accepted tool names on `DynamicHandlerConfig` via `PageToolPolicy{AllowedNames: map[string]bool{...}}`.
2. **Dual-Surface Browser Registration & Visual Grounding:** `WebmcpToolHost` automatically probes `window.toolManager` + `document.modelContext` + W3C `ToolSource` (Dec 2026 W3C CG split-surface draft: `naturalLanguageProperties`, `exposedToOrigins`, `Tool#execute()`, `ToolExecutionError.cause`, `toolactivated`/`toolcancel` `WebmcpLifecycleEvent`s) first, falling back to legacy Chrome 154–159 `document.modelContext` and the in-app registry. Inspect `toolHost.diagnostics.surface` (`'window.toolManager' | 'document.modelContext' | 'fallback'`) and `toolHost.diagnostics.execMethod` (`'Tool.execute()' | 'executeTool()' | null`). Prefer `const { ready, dispose } = toolHost.mount([...])` (which registers tools, wires `waitForToolsUntil`, and automatically calls `close()` on `pagehide`/`beforeunload`) and always call `dispose()` / `toolHost.close()` on component teardown so internal `ToolSource` observers are aborted cleanly. When `SeeVisualResults: true`, returning `imageDataUrl` (`canvas.toDataURL('image/jpeg', 0.85)`) embeds the snapshot inline in `FunctionResponse.Parts` (`VisualResultInlineParts` default; set `VisualResultDelivery: VisualResultRealtimeVideo` only for legacy `{Video}` fallback):

```ts
import { LiveSession, WebmcpToolHost, WebmcpToolError } from '@ghchinoy/livebridge';

const toolHost = new WebmcpToolHost();
const mounted = toolHost.mount([
  {
    name: 'update_canvas',
    title: 'Update Canvas Diagram',
    description: 'Draws a node on the shared canvas and returns a snapshot.',
    behavior: 'NON_BLOCKING',
    readOnly: false,
    inputSchema: {
      type: 'object',
      properties: { label: { type: 'string', description: 'Node label.' } },
      required: ['label'],
    },
    outputSchema: {
      type: 'object',
      properties: { updated: { type: 'boolean' } },
      required: ['updated'],
    },
    execute: async (args) => {
      if (typeof args.label !== 'string' || !args.label.trim()) {
        throw new WebmcpToolError('label must be a non-empty string');
      }
      drawNode(canvasEl, args.label);
      return {
        result: { updated: true },
        imageDataUrl: canvasEl.toDataURL('image/jpeg', 0.85),
        scheduling: 'WHEN_IDLE',
      };
    },
  },
]);
await mounted.ready;

const session = new LiveSession({
  mode: 'audio',
  toolHost,
  workletUrl: '/pcm-processor.js', // Optional: strict CSP same-origin worklet
});
await session.connect({
  endpoint: '/ws/live',
  authConfigEndpoint: '/api/auth-config',
  advertisePageTools: true,
});
// On component disconnectedCallback / unmount:
// mounted.dispose(); // Calls toolHost.close() (unregisters tools + aborts ToolSource observers)
// session.disconnect();
```

### Hybrid VAD (`audio_stream_end`)

`LiveSession` wires `PcmMicCallbacks.onAudioStreamEnd` to `LiveSocketClient.sendAudioStreamEnd()` automatically whenever an active mic stops (`session.stopMic()`) or soft-mutes (`session.mic.setSoftMuted(true)`), sending `{"type": "audio_stream_end"}` -> `SendRealtimeInput({AudioStreamEnd: true})` so server VAD flushes immediately without waiting out `SilenceDurationMs`. During `terminate()` or `disconnect()`, `LiveSession` passes `stop({ emitAudioStreamEnd: false })` (and `Bridge` skips `audio_stream_end` once `TerminateGate.IsTerminating()` is true).

---

## 4. Zero-Trust Auth (`livebridge/auth`) & Managed Agents (`livebridge/managedagent`)

### A. Zero-Trust Auth & DNS-Rebinding Guard (`auth.NewServerGuardFromEnv`)

Prefer `auth.NewServerGuardFromEnv` over hand-wiring `IAPAuthenticator`, `TicketStore`, `IPRateLimiter`, `SessionCap`, `HostGuard`, and `LoopbackBootstrap` individually. It automatically selects `AuthModeIAPTicket` (Cloud Run with `IAP_AUDIENCE` + `TICKET_HMAC_SECRET`), `AuthModeIAP`, `AuthModeTicket`, or `AuthModeLoopback` (local `127.0.0.1` + one-time bootstrap URL). Always set `EnableAuthConfig: true` when browser clients use `authConfigEndpoint: '/api/auth-config'`, wrap the entire mux with `guard.GuardMux(mux)` (DNS-rebinding `421` defense including `/healthz`), and scope per-tenant state with `auth.OwnerKey(ctx)` / `auth.OwnerHash(ctx)` (consistent across IAP HTTP and ticket-upgraded WebSockets):

```go
guard, err := auth.NewServerGuardFromEnv(auth.ServerGuardConfig{
  MaxConcurrentSessions: 32,
  EnableAuthConfig:      true, // Exposes GET /api/auth-config for LiveSession authConfigEndpoint
})
if err != nil {
  log.Fatal(err)
}
addr, err := guard.ResolveBindAddr(os.Getenv("PORT"))
if err != nil {
  log.Fatal(err)
}
guard.MountAuthRoutes(mux) // Mounts bootstrap/ticket/auth-config routes
mux.Handle("GET /ws/live", guard.ProtectWS(wsHandler))
guard.PrintStartupNotice(os.Stderr, "My Live App", addr)

srv := livebridge.NewHTTPServer(addr, guard.GuardMux(mux))
log.Fatal(livebridge.RunHTTPServer(ctx, srv))
```

For multi-instance Cloud Run deployments, inject a shared `TICKET_HMAC_SECRET` from Secret Manager and deploy with `--session-affinity` so `POST /api/ticket` and `GET /ws/live?ticket=` land on the same instance.

### B. Stateful Sandbox Delegation (`import "github.com/ghchinoy/livebridge/managedagent"`)

Keep the `livebridge` voice/avatar server stateless and distroless while delegating code execution, chart generation, and 3rd-party API calls to Gemini Managed Agents:

1. **Write-Only Credentials Egress Proxy (`CredentialsStore`):** Register 3rd-party tokens via `NewGenAICredentialsClientFromEnv` (`CreateBearer`, `CreateEnvVar`, `CreateOAuth2`—all inputs implement `slog.LogValuer` redacting secrets as `[REDACTED]`) and bind `CredentialRef.ID` values with `BuildCredentialEnvironment(CredentialEnvironmentConfig{...})` so zero 3rd-party secrets reside on `livebridge`.
2. **Per-Session `Coordinator` & Shared `ArtifactStore` via `SessionSetup`:**

```go
runner, err := managedagent.NewGenAIRunnerFromEnv(ctx)
if err != nil {
  log.Fatal(err)
}
artifacts := managedagent.NewArtifactStore(32)

// Serve validated PNG/JPEG sandbox charts (CSP: default-src 'none'; img-src 'self' + nosniff):
mux.Handle("GET /api/artifacts/{id}", artifacts.Handler())

// Wire per-session Coordinator into NewFixedHandler (or NewDynamicHandler) via SessionSetup.
// NewSessionSetup creates an isolated per-session AlertBus (never share one AlertBus across
// sessions), registers delegate_sandbox_task / get_sandbox_status / cancel_sandbox_task
// before BuildConnectConfig, aligns ToolTimeout with CoordinatorConfig.JobTimeout (4m default),
// calls coord.BindBridge(b), and defers coord.Close() on every exit path:
mux.Handle("GET /ws/live", livebridge.NewFixedHandler(livebridge.FixedHandlerConfig{
  Connector: clients,
  Spec: livebridge.SessionSpec{
    Mode:              livebridge.ModeAudio,
    SystemInstruction: "Use delegate_sandbox_task for code, analysis, and charts.",
  },
  SessionSetup: managedagent.NewSessionSetup(managedagent.CoordinatorConfig{
    Runner:        runner,
    ArtifactStore: artifacts,
    NonBlocking:   true, // Registers delegate_sandbox_task as NON_BLOCKING + FunctionResponse.Parts
  }),
}))
```

---

## 5. Hermetic `-race` Testing & Cloud Run Packaging

### Hermetic Go Race Tests (Zero API Quota)

Implement the 4-method `livebridge.Session` and 1-method `livebridge.Connector` interfaces (and `managedagent.Runner` when testing sandbox delegation) and run `go test -race ./...`:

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

Verification commands:
- Go backend: `gofmt -s -l . && go vet ./... && go test -race ./...`
- TypeScript / Vitest (headless Chromium): `npm run lint && npm test`
- Full `livebridge` repo gate: `make bundle && make lint && make test`

### Cloud Run Deployment (`deploy/cloudrun/` & `docs/deployment.md`)

- **Container:** Reuse [`deploy/cloudrun/Dockerfile`](https://github.com/ghchinoy/livebridge/blob/main/deploy/cloudrun/Dockerfile) (`golang:1.26` `CGO_ENABLED=0` builder -> `gcr.io/distroless/static-debian12:nonroot`, `USER nonroot:nonroot`, `EXPOSE 8080`, configurable `--build-arg APP_PKG=...`).
- **Deploy Script:** Validate with `deploy/cloudrun/deploy.sh --dry-run` before deploying. Always set `--timeout=900` (exceeding `DefaultSessionCap = 9m55s`) and `--session-affinity`, bind secrets from Secret Manager (`GEMINI_API_KEY`, `WEBMCP_OT_TOKEN`, `TICKET_HMAC_SECRET`), and use a least-privilege service account (`roles/aiplatform.user`).
- **VPC Sidecar (`mode: self_hosted`):** For VPC-scoped Managed Agents workloads, deploy [`deploy/cloudrun/service.sidecar.yaml`](https://github.com/ghchinoy/livebridge/blob/main/deploy/cloudrun/service.sidecar.yaml) pairing the `livebridge` ingress container with a `gemini-api environments connect` sidecar (`PinEnvironment: true`). See [`docs/deployment.md`](https://github.com/ghchinoy/livebridge/blob/main/docs/deployment.md).

---

## 6. Key Invariants & Gotchas

1. **Never Log Prompts, Transcripts, or Secrets:** Use `log/slog` and log rune/byte counts only (`utf8.RuneCountInString`). Never log raw IAP JWTs, `TicketStore` tokens, `LoopbackBootstrap.BootstrapToken()`, or 3rd-party credentials.
2. **Idempotent Dual Teardown (`Bridge.Shutdown`):** `genai.Live.Connect` ignores `ctx` cancellation after dialing; every custom bridge exit path must call `Bridge.Shutdown` so both `upstream` and `SafeConn` close cleanly.
3. **Avatar `<video playsinline>` Without `autoplay`:** Never put `autoplay` on an avatar `<video>` element—browser autoplay races `Fmp4Player`'s jitter pre-roll cushion (`preRollMs` / `maxPreRollWaitMs`). `populateBridgeConfig` sets `EmitTurnComplete = true` automatically in `ModeAvatar`, and `LiveSession` wires `onTurnComplete` to `fmp4Player.notifyTurnComplete()` so short single-fragment turns flush cleanly.
4. **`[VIDEO]`-Only Avatar Modality & Non-Square Dimensions:** `ModeAvatar` requests `[VIDEO]` alone (`[AUDIO, VIDEO]` fails upstream with `1007` because speech audio is muxed in fMP4). Custom avatars must be PNG or JPEG in portrait (`>=704x1280`) or landscape (`>=1280x704`)—square (`1024x1024`) images fail with `1007` and WebP fails with `1011`. Always run `await prepareAvatarImage(dataUrl)` on user uploads.
5. **Backend Feature Matrix (`v1beta` vs Vertex AI `v1beta1`):**
   - `ModeAvatar` (`PresetAvatars`, `CustomizedAvatar`) and `ResumptionTransparent: true` require Vertex AI (`GOOGLE_CLOUD_PROJECT`, `us-central1`, `gemini-3.8-live`); `BuildConnectConfig` rejects `ModeAvatar` on `BackendGeminiAPI` and drops `ResumptionTransparent` with a warning. Base `gemini-3.8-live` rejects `ThinkingLevel` (`1007`), so `BuildConnectConfig` automatically drops `ThinkingLevel` (preserving `IncludeThoughts`) on models where `SupportsThinkingLevel` is false.
   - `TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO`, `gemini-live-1` / `gemini-4-live` Bidi sessions, `/v1beta/credentials`, and `livebridge/interactions` WebRTC (`gemini-live-duplex-1`, `gemini-live-1`) require Gemini Developer API `v1beta` (`GEMINI_API_KEY`). `BuildConnectConfig` rejects `gemini-live-duplex-*` pre-dial on Bidi WebSocket.
6. **Prompt-Injection Defense on Background Alerts:** Wrap all external webhook, log, or Managed Agent sandbox text in `livebridge.FormatUntrustedAlert` (or `managedagent.FormatAlert`) before publishing to `AlertBus`.
7. **Full-Duplex WebRTC Invariants (`gemini-live-duplex-1`):**
   - **Never send `input.audio.stop`:** `LiveWebRTCTransport` maps `stopMic()` / `toggleMic()` to `track.enabled = false`; never hard-flush remote audio on client VAD (`output.interrupted` is not emitted).
   - **Avoid the black-frame billing trap:** When stopping native VP8 video (`session.setVideoTrack(null)`), always detach via `sender.replaceTrack(null)` + `track.stop()`, never `videoTrack.enabled = false` (which continues billing `audio+video` black frames).
   - **DataChannel JPEG ceiling:** `input.video.append` caps raw JPEGs at `Math.floor((pc.sctp?.maxMessageSize ?? 65536) * 0.72)` and keeps `VisualHudChannel` bursts to 2–3 frames (< 48 KiB) so billing drops back to audio-only after ~1 s.
