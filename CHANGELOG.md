# Changelog

All notable changes to `livebridge` (`github.com/ghchinoy/livebridge` and `@ghchinoy/livebridge`) are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and both the Go module and TypeScript package follow lockstep [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.19.0] - 2027-01-01

### Added

- **First-Class React 18/19 Subpath (`@ghchinoy/livebridge/react`, `ts/react/`):** Exported `useLiveSession`, `LiveSessionProvider`, and `useLiveSessionContext` with optional `react >= 18` peer dependency, StrictMode-safe teardown, and unified reactive state snapshots (`agentState`, `isPlaybackBlocked`, `lastMediaError`, `audioInputs`, `audioOutputs`, `videoInputs`).
- **Auto-Reconnect with Exponential Backoff & Session Resumption (`ts/reconnect.ts`, `ts/live-socket.ts`, `ts/live-session.ts`, `ts/lit/live-session-controller.ts`):** Added `ReconnectPolicy`, `computeReconnectDelayMs()`, `isNonRetryableCloseCode()`, WebSocket close-code tracking (`lastCloseCode` / `lastCloseReason`), `'reconnecting'` lifecycle events, and automatic resumption-handle replay across transient disconnects.
- **Live Media Device Enumeration & Switching (`ts/media-devices.ts`, `ts/pcm-mic.ts`, `ts/pcm-player.ts`, `ts/vision-capture.ts`, `ts/live-webrtc.ts`, `ts/live-session.ts`, `ts/lit/live-session-controller.ts`):** Added `listMediaDevices()`, `watchMediaDevices()`, `applyAudioSinkId()`, and zero-reconnect `switchMicrophone(deviceId)`, `switchSpeaker(deviceId)`, and `switchCamera(deviceId)` across both Bidi WS and WebRTC transports.
- **On-Demand WebRTC Connection Quality Stats (`ts/live-webrtc.ts`, `ts/live-session.ts`, `ts/lit/live-session-controller.ts`):** Added zero-polling `getConnectionStats()` (`rttMs`, `jitterMs`, `packetLossRatio`, `bytesSent`, `bytesReceived`, `quality` tier) backed by `RTCPeerConnection.getStats()`.
- **Unified `AgentState` & Structured `MediaErrorCode` (`ts/media-errors.ts`, `ts/live-session.ts`):** Exported `AgentState` (`disconnected | connecting | reconnecting | listening | thinking | speaking`), `isAgentSpeaking`, `MediaErrorCode`, `classifyMediaError()`, and `lastMediaError` for deterministic UI state and actionable permission/device/autoplay prompts.
- **Playback Autoplay Recovery (`ts/pcm-player.ts`, `ts/fmp4-player.ts`, `ts/live-webrtc.ts`, `ts/live-session.ts`, `ts/lit/live-session-controller.ts`):** Added `isPlaybackBlocked`, `isPlaying`, `resumePlayback()`, and `Fmp4Player.recover()` / `recoverVideoPlayback()` so apps can detect and recover from browser autoplay locks or MediaSource errors cleanly.
- **Startup Credential Validation & Loopback 401 Hints (`clients.go`, `auth/loopback.go`):** Exported `(*ClientPool).ValidateCredentials()` and `(*ClientPool).BackendSummary()` for fail-fast startup diagnostics, and added actionable HTML/plain-text 401 recovery hints in `LoopbackBootstrap` (never leaking the bootstrap token).

### Fixed

- **WebRTC Lifecycle, Mic Recovery & Adaptive Vision Frames (`ts/live-webrtc.ts`, `ts/live-session.ts`, `ts/vision-capture.ts`, `ts/live-transport.ts`):** Kept `isConnecting` true across `Negotiating...`/`Reconnecting...`, added a configurable `disconnectGraceMs` window before surfacing transient ICE `disconnected` states, gated WebRTC `isRecording` on `hasMicTrack`, added `enableMic()`, added adaptive `maxBytes` JPEG compression in `canvasToJpegBase64()`, returned boolean acceptance from `sendVideoFrame()`, and detached video tracks on `stopVision()`.
- **Captions, Visual HUD & Transcript Scroll Ergonomics (`ts/rolling-captions.ts`, `ts/visual-hud.ts`, `ts/transcript-log.ts`):** Cleared stale interim captions on row split/stop, added character-level wrapping and non-overlapping 4-line + detail HUD layout, and preserved scrolled-up reader position in `syncTranscriptLog()`.
- **Quickstart Security Posture (`README.md`):** Updated the Go Quickstart to bind `127.0.0.1:8080`, call `ValidateCredentials()`, log `BackendSummary()`, and document `@ghchinoy/livebridge/react`.

## [0.18.0] - 2026-12-31

### Added

- **Composable HTTP CSRF Middleware (`security.go`):** Exported `(*OriginPolicy).ProtectMutation(requireJSON, next)` enforcing `Origin`/`Sec-Fetch-Site` validation (`403`), `Vary: Origin`, and strict `mime.ParseMediaType` `application/json` validation (`415`) on state-changing HTTP routes; expanded `WithCORS` to permit `GET, POST, PUT, PATCH, DELETE, OPTIONS` and `X-Livebridge-Session`.
- **Single-Call WebRTC Mount & `TransformSpec` Diagnostics (`interactions/handler.go`):** Exported `interactions.MountWebRTC(mux, basePath, handler)` to register both `<base>` and `<base>/` in one call, and surfaced bounded (200-rune) `TransformSpec` error reasons in server logs and HTTP `400` responses.
- **Zero-Dependency Typed Go Tool Registration (`tools_typed.go`):** Exported `livebridge.RegisterTyped[In, Out]` and `livebridge.RegisterTypedSpec[In, Out]` deriving JSON Schema directly from Go struct tags (`json`, `description`/`jsonschema_description`, typed `enum`, `omitempty`), flattening anonymous embedded structs, mapping `time.Time`/`encoding.TextMarshaler`, rejecting interface inputs via `reflect.TypeFor[In]()`, and allocating non-nil `*struct` pointers on empty/`null` payloads.
- **Multi-Tenant `OwnerAlertBuses` (`alerts.go`, `examples/04-ops-watchtower`):** Exported `OwnerAlertBusesOf[T]` / `OwnerAlertBuses` (`NewOwnerAlertBuses`, `ForOwner`, `Publish`) so multi-user IAP deployments isolate proactive alerts, model prompt injections, and backlogs per `auth.OwnerKey(ctx)`.
- **`LiveSession` Mic-Preserving Reconnect & `VisualHudChannel` Speech Gating (`ts/live-session.ts`, `ts/live-webrtc.ts`, `ts/visual-hud.ts`, `ts/lit/live-session-controller.ts`):** Added `LiveSession.disconnect({ preserveMic: true })` (forwarded by `LiveSessionController.disconnect`) + `LiveWebRTCTransport.detachMicStream()`, and added `deferWhileSpeaking` / `rmsThreshold` speech gating auto-wired to RMS on both `LiveSession` and direct `LiveWebRTCTransport.createHudChannel()`.
- **Typed `./worklet` Subpath & Lean npm Tarball (`ts/worklet.ts`, `package.json`, `.github/workflows/release.yml`):** Shipped `dist/worklet.d.ts` for `@ghchinoy/livebridge/worklet`, excluded raw `ts/` sources and `.map` files from published tarballs (`-46%` unpacked size, `118 → 54` files), and added OIDC Trusted Publisher provenance workflow (`release.yml`).

### Fixed

- **WebRTC Lifecycle, SDP Cancel Revocation & Autoplay Diagnostics (`ts/live-webrtc.ts`, `ts/live-session.ts`, `ts/visual-hud.ts`):** Revoked upstream Interactions immediately if `disconnect()` runs while the startup SDP `POST` is in flight (suppressing stale warnings and `directAnswer()`), stopped tracks on React StrictMode unmount during `getUserMedia()`, released replaced preserved mic streams on reconnect, drained queued `deferredBursts` on `VisualHudChannel.start()`, propagated `connect()` errors, and surfaced `audioEl.play()` autoplay rejections via `onWarning`.
- **`Fmp4Player` Busy Codec Changes & Playhead-Safe Quota Eviction (`ts/fmp4-player.ts`):** Queued `setCodec()` calls when `SourceBuffer.updating` is true and retried on `updateend`; clamped `QuotaExceededError` eviction strictly behind `currentTime - 0.5s` so the active playhead is never evicted and warned when a chunk must be dropped.
- **Setup Builder Tool Deduplication & Swapped Voice Guard (`config.go`, `switchboard.go`, `interactions/spec.go`):** Deduplicated colliding server and page tool declarations (server precedence) across Bidi setup, mid-session `context_update`, and Interactions, and rejected avatar preset names passed in `VoiceName`.
- **`LiveSocketClient` Endpoint Normalization & `fetchAuthConfig` HTML Fallback (`ts/live-socket.ts`, `ts/auth.ts`):** Accepted full `ws://`/`wss://`/`http://`/`https://` URLs and slashless relative paths in `LiveSocketClient.resolveEndpointUrl`, and returned `{ ticketAuth: false }` when `/api/auth-config` yields an HTML fallback page instead of throwing a raw JSON parse error.

### Security

- **`managedagent.ArtifactStore` Global Caps, `O(1)` Eviction & Per-Owner Isolation (`managedagent/coordinator.go`):** Scoped FIFO eviction and HTTP `GET`/`HEAD` authorization by `auth.OwnerKey(ctx)`, added global item (`256`) and byte (`320 MiB`) ceilings (`NewArtifactStoreWithConfig`, `TotalBytes()`), enforced per-owner caps on owner reassignment, replaced linear eviction scans with `O(1)` `container/list` (`6.5×` faster multi-owner `Put`), and exported `GetForOwner` / `ListForOwner`.

## [0.17.1] - 2026-12-29

### Fixed

- **Cross-Transport `auth.OwnerKey` Parity on WebSocket Tickets (`auth/ticket.go`, `examples/03-code-assistant`):** Preserved non-empty originating `Identity.Provider` (such as `"iap"`) inside `TicketStore.Issue` (defaulting to `"ticket"` only when `Identity.Provider` is empty) so `auth.OwnerKey(ctx)` and `auth.OwnerHash(ctx)` stay identical across IAP HTTP routes and ticket-upgraded WebSocket sessions; enabled `EnableAuthConfig: true` + `authConfigEndpoint: '/api/auth-config'` in `examples/03-code-assistant`.
- **Docs, Skill & npm Discovery Polish (`README.md`, `doc.go`, `auth/doc.go`, `package.json`, `.agents/skills/livebridge/SKILL.md`, `examples/06-managed-agent/README.md`):** Corrected `LiveSession` `connect({ transport: 'webrtc' })` snippet, `pkg.go.dev` indexing URL, and `BIND_ADDR` docs; updated `SKILL.md` to teach `ServerGuard` (`GuardMux`, `EnableAuthConfig`, `OwnerKey`/`OwnerHash`), `browser.WorkletHandler()`, `RegisterJSON`/`Use`, and `WebmcpToolHost.mount()`/`close()`; added WebRTC/duplex/voice/realtime/typescript npm keywords and `v0.16`–`v0.17` GoDoc summaries.

## [0.17.0] - 2026-12-27

### Added

- **Embedded Strict-CSP AudioWorklet Asset (`browser/`, `vite.bundle.config.ts`, `docs/deployment.md`):** Emitted `browser/dist/pcm-processor.js` directly from `PCM_PROCESSOR_WORKLET_SOURCE` during `make bundle` and exported `browser.WorkletHandler()`, `browser.WorkletJS()`, and `browser.WorkletETag()` (plus `@ghchinoy/livebridge/worklet` subpath) so Zero-Node Go apps enforce strict CSP without `blob:` workers in one line.
- **Canonical Provider-Namespaced Owner Keys (`auth/auth.go`, `examples/03-code-assistant`):** Exported `auth.OwnerKey(ctx)` (`<provider>:<subject>`, preventing cross-provider subject collisions) and `auth.OwnerHash(ctx)` (filesystem-safe 16-hex SHA-256 prefix), and adopted `auth.OwnerHash` in `examples/03-code-assistant`.
- **Empirical Duplex 1 Guidance & Telephony WS RFC (`docs/ws-webrtc-best-practices.md`, `docs/adr/0002-interactions-ws-telephony.md`):** Documented `thinkingLevel` × Google Search Pareto stalls (`5–16 s` `TTSb`), silent `VisualHudChannel` idle-wake vs. rhythmic-autopilot limits, proactive 1 FPS vision spotting (`~984 ms` on `duplex-1`), and authored ADR 0002 for a server-to-server `interactions` Live WebSocket Go transport (`v1beta/interactions/live`).

### Fixed

- **Caller-Owned `MediaStreamTrack` Preservation on WebRTC `disconnect()` (`ts/live-webrtc.ts`):** Added `micStream` and `stopMicTracksOnDisconnect` to `LiveWebRTCTransportOptions` so persistent Web Audio graphs (`MediaStreamDestination`) remain `readyState === 'live'` across two-layer WebRTC reconnects while transport-acquired `getUserMedia` tracks continue to stop cleanly.
- **WebRTC Google Search Grounding & `interaction.status_update` Usage Relay (`ts/live-webrtc.ts`):** Parsed `step.delta` (`google_search_call` → `webSearchQueries`, `google_search_result` → `searchEntryPoint`) into `onGroundingMetadata`, parsed `interaction.status_update.usage` (including `grounding_tool_count`) into `session.usage` without clobbering partial updates, and documented Bidi WS vs. WebRTC citation granularity.
- **Cloud Run `ALLOWED_HOSTS` Template Defaults (`deploy/cloudrun/deploy.sh`, `deploy/cloudrun/service.sidecar.yaml`, `deploy/cloudrun/verify.sh`, `docs/deployment.md`):** Derived default `ALLOWED_HOSTS` (`*.run.app` plus hostnames parsed from `ALLOWED_ORIGINS`) when `--allowed-hosts` is omitted and added `BIND_ADDR` + `ALLOWED_HOSTS` to `service.sidecar.yaml` so Cloud Run services do not reject browser traffic with `421 Misdirected Request`.
- **TypeScript `SessionSpec` Wire Parity (`ts/live-session.ts`):** Aligned `SessionSpec` 1:1 with Go `livebridge.SessionSpec` JSON wire tags (replacing `triggerTokens` with `compressionTriggerTokens`, removing non-wire/server-only fields, and adding `activityHandling`, `topP`, and `topK`).
- **`WebmcpToolHost.mount()` Teardown & `ToolSource` Cleanup (`ts/webmcp-host.ts`, `examples/04-ops-watchtower`, `docs/webmcp-adapter.md`):** Updated `mount()` to wire both `pagehide` and `beforeunload`, call `close()` (aborting internal `ToolSource` observers), and return `{ ready, dispose, unmount }` matching the docs; updated `04-ops-watchtower` to call `toolHost.close()`.
- **Local `npm pack` Build & `./browser` Types (`package.json`, `tools/skillcheck`, `README.md`):** Switched `prepublishOnly` to `prepack`, added TypeScript `types` to the `./browser` export, verified `dist/` + `browser/dist/` files in `tools/skillcheck`, and converted remaining relative `README.md` badge links to absolute GitHub URLs.
- **Code Assistant Inspector Accessibility (`examples/03-code-assistant/index.html`):** Added `role="region"` to `<pre id="inspector">` (WCAG 2.2 SC 4.1.2).

## [0.16.0] - 2026-12-27

### Added

- **JSON-Schema Tool Registration (`tools.go`):** Added `(*FuncRegistry).RegisterJSON(JSONToolSpec, JSONToolFunc)` and `NormalizeJSONSchema` so Genkit Go (`genkit.DefineTool`), MCP, and other JSON-Schema-native Go tools register directly via `ParametersJsonSchema` without hand-written `*genai.Schema` translators or new root dependencies.
- **Session/Call Context Propagation & Tool Middleware (`tools.go`, `switchboard.go`, `interactions/handler.go`, `docs/recipes.md`):**
  - Exported `ToolCallContext` (`SessionID`, `InteractionID`, `CallID`, `ToolName`, `Transport`), `WithToolCallContext`, `ToolCallContextFrom`, `BridgeConfig.SessionID` / `(*Bridge).SessionID()`, and `(*FuncRegistry).Use(...ToolMiddleware)` so OpenTelemetry / Genkit parent spans and per-call correlation propagate cleanly across both WebSocket `Bridge` and WebRTC `interactions` tool relays.
  - Documented Genkit Go tool bridging, OTel span parenting, and `signal.NotifyContext` + `RunHTTPServer` `SIGTERM` shutdown in `docs/recipes.md` (Recipe 8).

## [0.15.0] - 2026-12-26

### Added

- **W3C WebMCP Late-December 2026 Draft Support (`ts/webmcp-host.ts`, `security.go`, `docs/webmcp-adapter.md`):**
  - Added `ToolSource` consumer discovery (`new ToolSource(window, { signal })`, synchronous `toolSource.tools`, `'change'` event forwarding, and `host.close()` cleanup; W3C WebMCP PR `#435`), `exposedToOrigins` and `composedUnderAncestorOrigins` registration options (PR `#439`, with deprecated `exposedTo` alias), non-`EventTarget` `ToolManager` compatibility (PR `#438`), and `ToolExecutionError.cause` extraction (PR `#423`), while preserving full Chrome 154–159 `document.modelContext` backward compatibility.
  - Exported `ToolCompositionPermissionsPolicy` (`"tool-composition=(self)"`, PR `#433`) in Go `security.go`.
  - Forwarded browser-provided `requestUserInteraction(callback)` from native `execute(input, client)` into `WebmcpToolHost`'s `makeContext(signal, requestUserInteraction)` factory (`WebmcpUserInteractionCallback`).
- **Grounding Metadata Relay & Exported Connect-Error Classifier (`switchboard.go`, `handler.go`, `ts/live-socket.ts`, `ts/live-transport.ts`, `ts/live-session.ts`):**
  - Exported `ClassifyConnectError(err error) (int, string)` in Go so custom WebSocket handlers can reuse `livebridge`'s upstream close-code mapping.
  - Relayed `ServerContent.GroundingMetadata` from Gemini Live as `{"type": "grounding_metadata", ...}` frames and surfaced them via `onGroundingMetadata` / `'grounding'` `CustomEvent` (`GroundingMetadataEvent`).
- **Strict-CSP AudioWorklet & Thin-Consumer Ergonomics (`ts/pcm-mic.ts`, `ts/vision-capture.ts`, `ts/avatar-image.ts`, `ts/live-transport.ts`, `ts/live-webrtc.ts`, `interactions/handler.go`):**
  - Exported `PCM_PROCESSOR_WORKLET_SOURCE` and `workletUrl` on `PcmCaptureContextOptions`, `PcmMicCallbacks`, and `LiveSessionInit` so strict-CSP deployments (`script-src 'self'` without `blob:`) can host the AudioWorklet module as a static asset.
  - Exported async `canvasToJpegBase64(canvas, quality)` and adopted it in `prepareAvatarImage` and `resizeToMaxDimension`.
  - Exported typed `SessionSpec` for `LiveSessionConnectOptions.initialPayload`.
  - Added `CreateSessionResponse.RejectedOverrides` and `ToolResponse.ExecMs` in `livebridge/interactions` and wired `LiveWebRTCTransport` to surface `rejectedOverrides` (`onWarning`), `toolsRejected` (`onToolsRejected`), server tool timings (`onToolTiming`), server tool results on transcript cards (`TranscriptAssembler.setToolCallResult`), and prefix-based `gemini-live-duplex*` detection.

### Fixed

- **Per-Call Output Metadata Isolation in `WebmcpToolHost` (`ts/webmcp-host.ts`):** Attached `imageDataUrl`, `scheduling`, and `willContinue` directly to each invocation's `OwnCallToken` so concurrent overlapping calls to the same tool never clobber one another's visual snapshots or scheduling metadata.
- **Cloud Run & `BIND_ADDR` Parity (`auth/guard.go`, `deploy/cloudrun/deploy.sh`, `examples/01..02`, `benchmarks/raw-minimal-voice`):** Auto-bound `:<port>` in `(*ServerGuard).ResolveBindAddr` when running on Cloud Run (`K_SERVICE != ""`) in non-loopback mode, passed `BIND_ADDR=:${PORT}` in `deploy/cloudrun/deploy.sh`, and standardized starter `BIND_ADDR` defaults to `host:port` (`127.0.0.1:<port>`).
- **Accessibility Polish (`examples/04`, `05`, `06`):** Fixed `<h1>` before `<h2>` heading order in `04-ops-watchtower`, made the scrollable `#notes` list keyboard-focusable (`tabindex="0"` + `:focus-visible`) in `05-duplex-webrtc`, and added `role="region"` to `#artifacts` in `06-managed-agent`.

### Security

- **OriginPolicy Log Truncation (`security.go`):** Bounded rejected `Origin` and `Host` headers logged by `OriginPolicy.Upgrader` via `TruncateRunes(..., MaxLoggedValueRunes)`.
- **Loopback Starter & Raw Benchmark Hardening (`examples/01`, `02`, `benchmarks/raw-minimal-voice`):** Wrapped `examples/01-minimal-voice` and `examples/02-avatar-desk` with `auth.NewHostGuardFromEnv().Middleware`, and added Host-header DNS-rebinding (`421`) and canonical/TLS Origin validation to `benchmarks/raw-minimal-voice`.
- **Code Assistant DOT HTML-Label Bypass & Per-User Diagram Isolation (`examples/03-code-assistant`):** Tracked Graphviz HTML-like label depth (`<...>`) in `stripDOTComments` and `normalizeDOTForValidation` so unbalanced quotes inside HTML labels cannot suppress comment/concatenation stripping, and scoped rendered diagrams under per-identity hashed subdirectories.

## [0.14.0] - 2026-12-25

### Added

- **Graceful HTTP Server Shutdown & GoDoc Examples (`security.go`, `example_test.go`):**
  - Exported `RunHTTPServer(ctx, srv)` and `DefaultShutdownTimeout` (`10s`) for clean context/signal-driven HTTP server shutdown.
  - Added runnable GoDoc `ExampleOriginPolicy`, `ExampleNewFixedHandler`, `ExampleNewDynamicHandler`, and `ExampleRunHTTPServer` tests for `pkg.go.dev`.

### Changed

- **Core Performance & Non-Blocking Media Paths (`validation.go`, `conn.go`, `switchboard.go`, `managedagent/runner.go`, `ts/vision-capture.ts`):**
  - Eliminated full-string `utf8.RuneCountInString` pre-scan in `TruncateRunes` so truncation runs in O(min(N, maxRunes)).
  - Marshaled JSON outside `SafeConn.mu` in `SafeConn.WriteJSON` so large tool/artifact frames never block concurrent binary PCM or fMP4 writes.
  - Offloaded `Bridge` browser `tool_response` / `tool_result` handling onto a FIFO `pageResultLoop` worker so slow upstream sends or snapshot decoding never stall inbound audio, pings, or shutdown.
  - Cached per-environment image snapshots on `GenAIRunner` and skipped post-stream `Interactions.Get` when `EnvironmentID` and `OutputText` are already known.
  - Switched `VisionCapture` to async `canvas.toBlob` JPEG encoding (with `toDataURL` fallback), added re-entrancy + post-stop token guards, and avoided reallocating unchanged canvas dimensions.
- **Accessibility & npm README Polish (`README.md`, `examples/*`):**
  - Converted `README.md` image and documentation links to absolute GitHub URLs so `@ghchinoy/livebridge` renders cleanly on npmjs.com, and added `tone-director` to the companion showcase list.
  - Adopted `isConnecting`, `clearWarning()`, `PRESET_AVATARS`, and WCAG 2.2 accessibility fixes (320px reflow, dark-mode `::placeholder` contrast, `:focus-visible`, `<main>` landmarks, `role="meter"`, `role="status"`/`role="alert"`, `<video>`/`<canvas>` labels) across `examples/01..06`.

### Security

- **Strict Canonical & TLS Scheme Validation in `OriginPolicy` (`security.go`):** Rejected malformed origins containing userinfo, paths, queries, or fragments, rejected `http://` origins on TLS / `X-Forwarded-Proto: https` requests, and echoed canonicalized `Access-Control-Allow-Origin` headers in `WithCORS`.
- **Bounded Client Input Logging (`validation.go`, `security.go`):** Truncated rejected MIME types in `ParseImageDataURL` and rejected client values in `ResolveAllowed` to `MaxLoggedValueRunes`.
- **Private Ephemeral Diagram Directory (`examples/03-code-assistant`):** Switched `generate_diagram` from a fixed world-readable `/tmp` path to `os.MkdirTemp` (`0o700`) with graceful-shutdown cleanup and explicit symlink rejection.
- **Loopback-by-Default Local Dev Binding (`examples/01-minimal-voice`, `examples/02-avatar-desk`, `benchmarks/raw-minimal-voice`):** Defaulted local starter servers to `127.0.0.1` (`BIND_ADDR` overridable) with didactic comments pointing to `auth.ServerGuard` (`livebridge/auth`) for deployed/multi-user hardening.

## [0.13.0] - 2026-12-24

### Added

- **`LiveSession` `isConnecting`, `sendVideoFrame`, and Cached/Parallel Auth Discovery (`ts/live-session.ts`, `ts/lit/live-session-controller.ts`):**
  - Exported `isConnecting` and `sendVideoFrame(base64Jpeg, mimeType?, streamId?)` on both `LiveSession` and `LiveSessionController` so UIs disable Start buttons cleanly during handshakes and send discrete canvas/image frames across both WebSocket and WebRTC transports without bypassing the session facade.
  - Cached resolved `AuthConfig` per `authConfigEndpoint` on `LiveSession` (with `clearAuthConfigCache()` and automatic eviction on `404` ticket failure) and parallelized `toolHost.list()` with `resolveAuthConfig()` via `Promise.all` to eliminate reconnect waterfall RTTs.

### Security

- **Loopback WebRTC Duplex DNS-Rebinding & Strict Same-Origin Hardening (`examples/05-duplex-webrtc/main.go`, `benchmarks/raw-duplex-webrtc/main.go`):**
  - Wrapped `examples/05-duplex-webrtc` with `auth.NewHostGuardFromEnv().Middleware(...)` and added equivalent Host-header DNS-rebinding validation (`421 Misdirected Request`) to `benchmarks/raw-duplex-webrtc`.
  - Tightened `benchmarks/raw-duplex-webrtc` `originAllowed` to require exact scheme + `host:port` (or explicit `ALLOWED_ORIGINS`), reject malformed origins with userinfo/path/query/fragment, and echo only canonicalized origins.

## [0.12.0] - 2026-12-23

### Added

- **`SupportsThinkingLevel` Capability Helper & Pre-Dial `ThinkingLevel` Guardrail (`validation.go`, `config.go`):**
  - Exported `SupportsThinkingLevel(model, fallbackModel string) bool` mirroring `SupportsProactiveAudio` (true for non-duplex `gemini-live-*`, `gemini-4-live`, `gemini-3.1-flash-live*`, and `*-extended-thinking`; false for base `gemini-3.8-live`, `gemini-4-live-translate`, older models, and `gemini-live-duplex-*`).
  - Updated `BuildConnectConfig` (`buildThinkingConfig`) to warn and drop `ThinkingLevel` (while preserving `IncludeThoughts` and omitting empty `ThinkingConfig{}`) when targeting models that reject `ThinkingLevel` with `1007` (such as `gemini-3.8-live` on Vertex AI and Gemini API `v1beta`), and aligned `IsDeepThinking(spec)` so `ToolRunner.OmitScheduling` stays accurate.
- **Race-Free Auth Discovery, Vite Dev Bootstrap URL & Canonical TS Model Constants (`auth/guard.go`, `auth/loopback.go`, `auth/ticket.go`, `ts/auth.ts`, `ts/live-session.ts`, `ts/lit/live-session-controller.ts`, `ts/presets.ts`):**
  - Added `auth.AuthConfig`, `DefaultAuthConfigPath` (`"/api/auth-config"`), `EnvDevFrontendURL` (`"DEV_FRONTEND_URL"`), `(*TicketStore).QueryParam()`, `(*LoopbackBootstrap).BootstrapURLWithPath()`, and `(*ServerGuard)` methods `CanIssueTickets()`, `AuthConfig()`, `AuthConfigHandler()`, `MountAuthConfig(mux)`, `AuthConfigPath()`, and `DevFrontendURL()` (plus opt-in `ServerGuardConfig.EnableAuthConfig`, `WrapAuthConfig`, `DevFrontendURL`). In standalone `AuthModeTicket` without a primary HTTP authenticator, `AuthConfig()` omits `ticketEndpoint` instead of advertising an unmounted `POST /api/ticket` route; in Vite dev proxy mode, `BootstrapURL` and `PrintStartupNotice` print `<DevFrontendURL>/api/bootstrap?bootstrap=<token>`.
  - Exported `fetchAuthConfig()`, `DEFAULT_AUTH_CONFIG_ENDPOINT`, `AuthConfig`, and `LiveSessionConnectOptions.authConfigEndpoint` / `authConfigFetchInit` in `@ghchinoy/livebridge` so hardened frontends await auth discovery pre-dial with zero race conditions.
  - Exported `LiveSession.clearWarning()` and `LiveSessionController.clearWarning()`, and exported canonical TypeScript model constants (`MODEL_GEMINI_3_8_LIVE`, `MODEL_GEMINI_LIVE_1`, `MODEL_GEMINI_LIVE_DUPLEX_1`, `MODEL_GEMINI_4_LIVE`, `DEFAULT_VERTEX_AI_MODEL`, `DEFAULT_GEMINI_API_MODEL`, `DEFAULT_MODEL`).

### Fixed

- **`WebmcpToolHost` Ref-Counted `running` State & Chrome 159 `toolactivated` Leak (`ts/webmcp-host.ts`):**
  - Removed `this.running` mutation from `toolactivated`/`toolcancel` listeners and switched `runSingle()` to a ref-counted `activeCounts` map so delayed Chrome 159 `toolactivated` events arriving after fast microtask tools resolve can no longer permanently leak tool names into `host.running`, and overlapping concurrent calls to the same tool remain accurately tracked until all invocations settle.
- **`LiveSession` `EventTarget` Dispatch & Warning Lifecycle (`ts/live-session.ts`, `ts/live-socket.ts`):**
  - Fixed `LiveSession` dropping `tooltiming`, `sandboxstep`, and `sandboxartifact` `EventTarget` events whenever matching `connect()` callbacks were omitted, while preserving `onCustomMessage` fallback.
  - Cleared stale `lastWarning` automatically at the start of `LiveSession.connect()` and surfaced microphone, camera/screen-share, and connect startup errors into `lastWarning` / `'warning'` events.
  - Adopted `DefaultModelFromEnvForBackend`, `guard.MountAuthConfig`, and `authConfigEndpoint` across in-repo examples (`01`, `02`, `03`, `04`, `06`).

### Security

- **Tool Metadata Log Truncation (`tools.go`):** Bounded unrecognized `behavior` and `scheduling` values in `parseFunctionBehavior` and `parseFunctionResponseScheduling` warnings to `MaxLoggedValueRunes` (`40`) via `TruncateRunes`.
- **Graphviz DOT Comment & Concatenation Validation (`examples/03-code-assistant/tools.go`):** Stripped DOT comments (`/*...*/`, `//...`, `#...`, HTML `<!--...-->`) and collapsed DOT quoted-string concatenation (`"a" + "b"`) before checking disallowed file-loading attributes (`image`, `shapefile`, `imagepath`, `<img>`).
- **Watchtower Local Ticket Mode Hardening (`examples/04-ops-watchtower/main.go`):** Preserved `LoopbackBootstrap` HTTP authentication and fail-closed loopback `BIND_ADDR` checks when `ENABLE_TICKET_AUTH=true` instead of using a no-op HTTP authenticator stub.
- **Raw Duplex Benchmark Session Token Encryption (`benchmarks/raw-duplex-webrtc/main.go`):** Upgraded `sealClaims` / `unsealClaims` from cleartext base64url + HMAC to AES-256-GCM authenticated encryption so upstream Gemini auth tokens are never exposed to the browser.

## [0.11.0] - 2026-12-22

### Added

- **Canonical Gemini Live Model Constants & Per-Endpoint Default Helpers (`clients.go`, `config.go`, `handler.go`, `interactions/spec.go`):**
  - Exported `ModelGeminiLive1` (`"gemini-live-1"`), `ModelGeminiLiveDuplex1` (`"gemini-live-duplex-1"`), `ModelGemini4Live` (`"gemini-4-live"`), `ModelGemini38Live` (`"gemini-3.8-live"`), `DefaultGeminiAPIModel` (`"gemini-live-1"`), and `DefaultVertexAIModel` (`"gemini-3.8-live"`), keeping `DefaultModel = DefaultVertexAIModel` for backwards compatibility and Vertex AI / `ModeAvatar` safety.
  - Added `DefaultModelForBackend(genai.Backend)` and `DefaultModelFromEnvForBackend(genai.Backend)` and wired `BackendReporter` detection ahead of model defaulting in `NewFixedHandler`, `NewDynamicHandler`, and `MergeSessionSpecWithPolicy` so unset `Model` resolves to `gemini-live-1` on `BackendGeminiAPI` and `gemini-3.8-live` on `BackendVertexAI` (while `GEMINI_LIVE_MODEL` always overrides both).

### Fixed

- **Gemini Live 1 / 4 Live `ProactiveAudio` & Pre-Dial `1007` Guardrails (`validation.go`, `config.go`):**
  - Expanded `SupportsProactiveAudio` to permit `gemini-live-1` (non-duplex `gemini-live-*`) and `gemini-4-live` alongside `3.8` and `lite` models so `ProactiveAudio: Bool(true)` is no longer silently stripped on `v1beta`.
  - Guarded `SessionResumptionConfig.Transparent` on `genai.BackendGeminiAPI` in `buildSessionResumptionConfig` (dropping `Transparent` with a structured warning while preserving standard session resumption) so Gemini Developer API sessions do not fail dial with upstream enterprise-only rejections.
  - Rejected `gemini-live-duplex-*` models pre-dial in `BuildConnectConfig` with an actionable error directing callers to `livebridge/interactions.NewWebRTCHandler`.

## [0.10.0] - 2026-12-21

### Added

- **Stateless WebRTC Telemetry Hooks (`interactions/handler.go`, PR #31):**
  - Added `CreatedAt` (`cat`, Unix ms) to encrypted `sessionClaims` so `DELETE <base>` computes elapsed `DurationMs` statelessly across Cloud Run replicas sharing `SessionSecret` (backward-compatible with existing tokens).
  - Exported privacy-safe `SessionStartEvent`, `ToolCallEvent` (`ExecMs`, `IsError`, `TimedOut`), and `SessionEndEvent` (`DurationMs`, `Revoked`) plus optional `OnSessionStart`, `OnToolCall`, and `OnSessionEnd` callbacks on `WebRTCHandlerConfig`, paired with structured `slog` output and zero-PII guarantees.
- **Bundled Agent Skill in npm & `make check-skill` CI Gate (`package.json`, `tools/skillcheck/`, PR #32):**
  - Included `.agents/skills/livebridge` in the `@ghchinoy/livebridge` npm package `files` allowlist and added a hermetic `make check-skill` gate (wired into `make lint` and CI) validating npm tarball packaging, `api-cheatsheet.md` version lockstep, portable links, and Go snippet compilation in `SKILL.md`.
- **Composable Safe-by-Default `auth.ServerGuard` & Bounded `TicketStore` Sweep (`auth/guard.go`, `auth/ticket.go`, `ts/lit/live-session-controller.ts`, `examples/03..06`):**
  - Added `auth.ServerGuard` (`NewServerGuard`, `NewServerGuardFromEnv`, `ResolveBindAddr`, `GuardMux`, `ProtectHTTP`, `ProtectWS`, `MountAuthRoutes`, `PrintStartupNotice`, `LocalBaseURL`) to collapse ~100+ lines of duplicated per-app `HostGuard` / `IPRateLimiter` / `SessionCap` / `LoopbackBootstrap` / `IAP` + `TicketStore` wiring into ~10 lines with fail-closed non-loopback `BIND_ADDR` checks, and adopted it across `examples/03-code-assistant`, `04-ops-watchtower`, and `06-managed-agent` (enforcing `LoopbackBootstrap` by default locally).
  - Bounded `TicketStore` lazy expired-ticket eviction to 64 entries per `Issue` / `VerifyAndConsume` call (matching `IPRateLimiter`) so burst expirations cannot stall concurrent WebSocket auth under the global mutex.
  - Exposed `lastWarning` and reactive `onWarning` host updates on `LiveSessionController` (`@ghchinoy/livebridge/lit`) and wired hardened UI auth flows across `04-ops-watchtower` (401 warning banner), `05-duplex-webrtc` (optional `AUTH_TOKEN` bearer header input), and `06-managed-agent` (`/api/auth-config` → `ticketEndpoint: '/api/ticket'` + warning banner).
- **TypeScript Wire-Event Parity, Blob Avatar & WebMCP Lifecycle Helpers (`ts/live-socket.ts`, `ts/live-session.ts`, `ts/avatar-image.ts`, `ts/webmcp-host.ts`, `examples/01..06`):**
  - Added first-class typed callbacks and `EventTarget` events for `tools_rejected` (`onToolsRejected` + automatic `onWarning`), `tool_timing` (`ToolTimingEvent` / `onToolTiming`), `sandbox_step` (`SandboxStepEvent` / `onSandboxStep`), `sandbox_artifact` (`SandboxArtifactEvent` / `onSandboxArtifact`), and `pong` (`onPong`) while preserving `onCustomMessage` fallback when typed handlers are omitted; adopted `onSandboxStep` / `onSandboxArtifact` in `examples/06-managed-agent`.
  - Extended `prepareAvatarImage` and `resizeToMaxDimension` to accept `Blob` / `File` directly (eliminating per-app `FileReader` wrappers, adopted in `examples/02-avatar-desk`) and added `WebmcpToolHost.mount()` for one-line registration + `waitForToolsUntil` + `beforeunload` teardown (adopted in `examples/05-duplex-webrtc`, bringing Duplex WebRTC down to `798` lines).
  - Adopted `livebridge.DefaultModelFromEnv()` across `examples/01`, `02`, `03`, `04`, `06` and synced `README.md` (including `06-managed-agent`) and `.agents/skills/livebridge/references/api-cheatsheet.md` with all new exports.
- **Reproducible 4-Pillar Metrics & Before/After Scorecard Harness (`tools/metrics/`, `bench_test.go`, `auth/bench_test.go`, `benchmarks/scorecards/`):**
  - Added `make metrics`, `make metrics-diff BASELINE=...`, and `make bench` (`benchstat`-compatible 6-sample Go perf output) to capture and diff boilerplate LOC & gzipped bundle footprint, 7 live hermetic safety/reliability guardrail probes (pre-dial `1007` traps, idle `Bridge` shutdown latency, non-blocking `Coordinator.CancelActive`, fail-closed `auth.ServerGuard`, bounded 100k page-tool heap allocation), Go hot-path benchmarks (`MergeSessionSpecWithPolicy`, `BuildConnectConfig`, `DeclarationsFromPageTools`, `SniffMP4`, `ParseImageDimensions`, `TicketStore` steady & 10k expired-burst sweep, `IPRateLimiter`, `ArtifactStore`), and headless Chromium Vitest results.
- **Raw `gemini-live-duplex-1` WebRTC Baseline, Duplex Helpers & Expanded `check-docs-loc` (`benchmarks/raw-duplex-webrtc/`, `interactions/client.go`, `ts/transcript-log.ts`, `ts/live-session.ts`, `tools/docsloc/`):**
  - Added a runnable, `-race`-tested stdlib raw Interactions WebRTC parity baseline in `benchmarks/raw-duplex-webrtc/` (zero `livebridge` imports) and extended `make check-docs-loc` + `README.md` to verify Duplex WebRTC LOC reduction (`1470 → 800` total lines, `46%` fewer lines; `717 → 252` Go lines).
  - Promoted `interactions.NewClientFromEnv()`, `syncRollingCaptions()` (accessible keyed DOM updates for `RollingCaptionAssembler`), and automatic `VisualHudChannel` teardown on `LiveSession` `terminate()`/`disconnect()`, adopting them in `examples/05-duplex-webrtc`.
- **Core `GEMINI_LIVE_MODEL` Fallback & Raw `genai.Live.Connect` LOC Baseline (`clients.go`, `config.go`, `handler.go`, `benchmarks/raw-minimal-voice/`, `tools/docsloc/`, PRs #33 & #34):**
  - Added `DefaultModelFromEnv()` and wired it into `NewFixedHandler` and `MergeSessionSpecWithPolicy` when `Model` is empty (preserving explicit model overrides and `AllowedModels` enforcement).
  - Added a runnable, `-race`-tested raw `genai.Live.Connect` parity baseline in `benchmarks/raw-minimal-voice/` alongside a deterministic `make check-docs-loc` (`tools/docsloc/`) gate verifying exact README line-count tables (`753 → 235` total lines, `69%` fewer lines).

### Fixed

- **Pre-Dial `1007` Trap Prevention & Explicit Setup Error Surfacing (`config.go`, `handler.go`, `switchboard.go`, `ts/live-socket.ts`, `ts/live-session.ts`):**
  - Rejected `ModeAvatar` on `genai.BackendGeminiAPI` pre-dial in `BuildConnectConfig` with an actionable Vertex AI error (`1007`) instead of dialing upstream.
  - Resolved VAD sensitivity strings before allocating `AutomaticActivityDetection` so invalid or whitespace-only sensitivity values never emit empty `AutomaticActivityDetection{}` / `RealtimeInputConfig{}` structs upstream.
  - Surfaced disallowed `ClientOverridePolicy` overrides via `session_info.rejectedOverrides` (or `overrides_rejected` when `DisableSessionInfo: true`), included disallowed field names in strict `RejectDisallowed` `1007` close reasons, and wired `LiveSocketClient` to route them to `onWarning`.
  - Upgraded `classifyConnectError` to map `*websocket.CloseError`, `genai.APIError` (`400`/`401`/`403`/`404`/`429`/`503`/`504`), dial timeouts, and auth/quota handshake errors onto accurate RFC 6455 close codes (`1007`/`1008`/`1009`/`1013`) with API-key query redaction instead of collapsing all failures into opaque `1011`.
  - Defaulted `LiveSession.connect()` to send `{}` on WebSocket open (pass `initialPayload: null` to opt out) and ignored empty `{}` frames in `Bridge.handleClientMessage`, eliminating the 10-second `InitialConfigTimeout` hang when connecting to `NewDynamicHandler` without an explicit `initialPayload`.
- **Idle Context Shutdown, Panic-Safe Upstream Cleanup & Non-Blocking Sandbox Cancel (`switchboard.go`, `handler.go`, `managedagent/coordinator.go`):**
  - Watched `b.ctx.Done()` via `context.AfterFunc` in `Bridge.Run` so cancelling the parent context closes idle Live sessions promptly (`1001 Going Away`) instead of waiting for `SessionCap` (`9m55s`).
  - Deferred `upstream.Close()` immediately after `Connector.Connect` before `NewTools` / `NewBridge` in `NewFixedHandler` and `NewDynamicHandler` so panics in user-supplied `NewTools` callbacks cannot leak upstream sessions.
  - Dispatched `Coordinator.CancelActive`'s best-effort remote `Runner.Cancel` asynchronously with a bounded concurrency cap (8) and 5s timeout so cancelling/superseding a sandbox job or closing a session never stalls for up to 5s.
- **Avatar `Fmp4Player` Reconnect, Late Attachment & Failure Surfacing (`ts/fmp4-player.ts`, `ts/live-session.ts`):**
  - Re-attached `LiveSession`'s preserved `attachedVideoEl` automatically on avatar reconnect (and on dynamic `video/mp4` `media_config`) so callers do not have to re-pass `videoElement` after disconnect.
  - Preserved queued fMP4 init/media segments across late `Fmp4Player.attach(videoEl)` calls so early `ftyp`/`moov` segments arriving before `<video>` mount are flushed cleanly on `sourceopen`.
  - Added `Fmp4PlayerCallbacks.onWarning` / `onError` (wired into `LiveSession.lastWarning`, `onWarning`, and `onError('video', err)`) to surface missing MSE, unsupported codecs, SourceBuffer/video errors, and deduplicated `NotAllowedError` autoplay blocks without throwing uncaught exceptions.
- **Accessible Live-Region Examples & Skill Recipes (`examples/05-duplex-webrtc/`, `examples/06-managed-agent/`, `.agents/skills/livebridge/SKILL.md`, PRs #31 & #32):**
  - Replaced `replaceChildren()` on `aria-live="polite"` panes with keyed `RollingCaptionRow` updates (`05-duplex-webrtc`) and `syncTranscriptLog` (`06-managed-agent`), replaced the `renderTranscript` doc stub in `docs/developers-guide.md`, and updated `SKILL.md`'s Cloud Run recipe to fail-closed `auth.NewTicketStoreFromEnv()` with canonical GitHub links.
  - Distinguished client request cancellations (`context.Canceled`) from server `ToolTimeout` expirations (`context.DeadlineExceeded`) in `interactions` `POST <base>/tools` so client disconnects are not reported as `TimedOut: true`.

## [0.9.0] - 2026-12-20

### Added

- **Dual-Surface W3C WebMCP Support (`ts/webmcp-host.ts`, `docs/webmcp-adapter.md`):**
  - Added `detectWebmcpSurface()`, `ToolManagerLike`, `ToolManagerToolDescriptor`, `LegacyModelContextToolDescriptor`, `WebmcpNaturalLanguageProperties`, `WebmcpSurface`, `WebmcpExecMethod`, `DetectedWebmcpSurface`, `WebmcpSurfaceInit`, and `WebmcpLifecycleEvent` exports.
  - Updated `WebmcpToolHost` to probe `window.toolManager` + `document.modelContext` (Dec 2026 W3C CG split-surface draft, PR #416 & PR #420, plus unified `window.toolManager` polyfills) first, falling back to Chrome 154–159 `document.modelContext` and the in-app fallback registry when unavailable.
  - Registers tools with `naturalLanguageProperties` on `window.toolManager` and flat descriptors on legacy `document.modelContext`, reads metadata from `tool.naturalLanguageProperties ?? tool` while preserving `Tool.source === window` ownership verification, executes via `Tool#execute()` before falling back to `executeTool()`, and accepts both serialized JSON strings and parsed JSON objects (Issue #419).
  - Subscribes to `toolactivated` and `toolcancel` on the active event target to emit caller-attributed `WebmcpLifecycleEvent`s (`'live' | 'app' | 'external'`), and exposes `surface` and `execMethod` on `WebmcpDiagnostics`.

## [0.8.0] - 2026-12-20

### Added

- **Built-In `LiveSession` Ticket Auth Lifecycle & Fail-Closed `NewTicketStoreFromEnv()` (`ts/auth.ts`, `ts/live-session.ts`, `auth/ticket.go`, PR #30):**
  - Exported `fetchWebSocketTicket()`, `appendTicketToUrl()`, and `WebSocketTicketError` from `@ghchinoy/livebridge` and `/livebridge.js`.
  - Extended `LiveSessionConnectOptions` with `ticketEndpoint`, `ticketQueryParam`, `ticketFetchInit`, and `getTicket` to acquire fresh single-use WebSocket upgrade tickets before every connect/reconnect with stale-fetch cancellation and clean `401`/`403` error surfacing.
  - Added fail-closed `auth.NewTicketStoreFromEnv()` (`EnvTicketHMACSecret = "TICKET_HMAC_SECRET"`), fixed `SessionCap` scoping in `docs/deployment.md`, and hardened `examples/03-code-assistant` and `examples/04-ops-watchtower` with loopback binding, `HostGuard`, WS-scoped `SessionCap`, and opt-in bootstrap/ticket auth.
- **Accessible Transcript Helpers (`ts/transcript-log.ts`, PR #29):**
  - Exported zero-dependency `syncTranscriptLog()`, `getSpeakerLabel()`, and `DEFAULT_SPEAKER_LABELS` from `@ghchinoy/livebridge` and `/livebridge.js` for WCAG 2.2 incremental `role="log"` transcript reconciliation (`aria-relevant="additions text"`, visible speaker labels, keyboard focus rings) and adopted them across in-repo examples.
- **WebRTC `X-Livebridge-Session`, Custom Request Headers & Disconnect Handling (`ts/live-webrtc.ts`, `ts/live-transport.ts`, `ts/live-session.ts`, PR #24):**
  - Switched `LiveWebRTCTransport` session tokens from `Authorization: Bearer` to `X-Livebridge-Session` so brokered WebRTC composes cleanly behind bearer-based `auth.Middleware`, exported `LiveRequestHeaders` (`headers` scoped strictly to broker URLs), preserved `'Error connecting'` on setup failures, detected unexpected `pc.connectionState === 'closed'` and DataChannel drops, and added a warning banner + zero-warning default `duplex-1` startup to `examples/05-duplex-webrtc`.

### Security

- **Multi-Header `X-Forwarded-For` Rate-Limit Bypass Fix (`auth/limits.go`, PR #25):**
  - Updated `IPRateLimiter.ClientIP` to join all `r.Header.Values("X-Forwarded-For")` lines before applying `TrustedProxyHops`, blocking spoofed first-header rotation bypasses behind appending proxies.
- **Hardened Duplex & Managed-Agent Examples (`examples/05-duplex-webrtc/`, `examples/06-managed-agent/`, PRs #23 & #28):**
  - Hardened `examples/05-duplex-webrtc` with `127.0.0.1` default binding, `IPRateLimiter`, `Origin` header check, optional `AUTH_TOKEN` (required on non-loopback binds), and opt-in `ALLOW_SYSTEM_INSTRUCTION=true` (omitting `systemInstruction` from UI payloads unless edited).
  - Hardened `examples/06-managed-agent` with `auth.LoopbackAddr` default binding, `HostGuard`, `IPRateLimiter`, `SessionCap`, default `LoopbackBootstrap` startup token auth, and fail-closed `IAP_AUDIENCE` + `auth.NewTicketStoreFromEnv()` mode.

### Performance

- **Zero-Clone `ArtifactStore` Reads (`managedagent/coordinator.go`, PR #27):**
  - Eliminated redundant 10 MiB `Artifact.Data` clones inside `ArtifactStore.Put`, `List`, and `Handler` (`GET`/`HEAD` 8.0 ms → 1.2 µs, `List` 1.87 s → 24 µs) while retaining defensive input cloning on `Put` and output cloning on `Get`.

### Fixed

- **Managed Agent Example UI Wiring (`examples/06-managed-agent/index.html`, `ts/__tests__/managed-agent-ui.test.ts`, PR #26):**
  - Wired `examples/06-managed-agent/index.html` to real `LiveSession` `change` events, `onCustomMessage`, and `session.toggleMic()`, backed by headless Chromium regression coverage.

## [0.7.0] - 2026-12-20

### Added

- **Privacy-Safe Tool-Name Logging & `Bridge` Session Telemetry (`switchboard.go`, `tools.go`, `handler.go`):**
  - `Bridge` now logs the slice of dispatched tool names (`"tools", []string{...}`) alongside `"calls"` at `INFO` level on `ToolCall` dispatch, and `ToolRunner` logs `"tool call completed"` (`"tool"`, `"execMs"`, `"ok"`) at `INFO` level using the session's trace-correlated logger — strictly without ever logging prompt text, transcripts, tool arguments, tool results, or credentials.
  - Added thread-safe `SessionStats` (`Turns`, `InterruptedTurns`, `ToolCalls`, `ToolCancellations`, `ToolCounts`, `DurationMs`), `Bridge.Stats()`, `BridgeConfig.OnSessionEnd(SessionStats)`, and `SessionHooks.OnSessionEnd(SessionStats)` (chained across handler-level and per-session callbacks with defensive `ToolCounts` cloning).
  - Emits a single structured `INFO` `"Live session ended"` summary log on `Bridge.Shutdown` (reentrant-safe via `atomic.Bool`, firing strictly once on every exit path) while preserving existing `DEBUG` per-turn audio telemetry unchanged.

## [0.6.0] - 2026-12-17

### Added

- **Per-Session Lifecycle Hooks & Managed Agents Adapter (`handler.go`, `tools.go`, `managedagent/session.go`, `examples/06-managed-agent/`, PR #18):**
  - Added `SessionHooks` (`Registry`, `Tools`, `ToolTimeout`, `AlertBus`, `FormatAlert`, `OnBridge`, `OnSetupComplete`, `Close`) and `SessionSetup` to both `FixedHandlerConfig` and `DynamicHandlerConfig` — runs before `BuildConnectConfig`/`Connector.Connect`, merges per-session `FuncRegistry` tools cleanly without mutating either registry, and guarantees deferred `Close` across all exit paths.
  - Added `managedagent.NewSessionSetup` (`WithAlertBuffer`, `WithFormatAlert`, `WithCoordinatorConfigFunc`, `WithOnCoordinator`) providing one-line stateful per-session `Coordinator` wiring with strictly isolated per-session `AlertBus`, pre-connect sandbox declarations, `ToolTimeout` aligned to `CoordinatorConfig.JobTimeout` (`4m` default), and automatic `BindBridge`/`Close`.
  - Added runnable `examples/06-managed-agent` wired into `go.work` and `Makefile`.
- **Persona-Oriented Duplex Steering Presets (`interactions/spec.go`, `ts/presets.ts`, #19):**
  - Added `interactions.PresetResponsiveAssistant()`, `PresetStoryteller()`, `PresetQuietListener()`, and `PresetCollaborativePair()` in Go alongside frozen `DUPLEX_PRESETS` in `@ghchinoy/livebridge`, plus the empirically validated 2×2 `(BC, INT)` tradeoff matrix in `docs/ws-webrtc-best-practices.md`.
- **Duplex AEC Warning & Streaming Transcript Normalization (`ts/live-webrtc.ts`, `ts/transcript-assembler.ts`, `ts/rolling-captions.ts`, #20 & #22):**
  - `LiveWebRTCTransport` now inspects `track.getSettings().echoCancellation` after mic acquisition and emits a non-fatal `onWarning` when a custom `getUserMedia` stream explicitly sets `echoCancellation: false`.
  - Added `joinTranscriptDelta()` and wired it into `RollingCaptionAssembler` (live rows & history) and `TranscriptAssembler.appendStreamDelta` to collapse upstream hyphen+space delta splits (`"forty-"` + `" four"` → `"forty-four"`) while preserving spaced dashes (`"alpha - beta"`).
- **Go API Docs, Runnable Examples & Isolated License CI Gate (`doc.go`, `browser/doc.go`, `*/example_test.go`, `tools/licensecheck/`, PR #17):**
  - Restored canonical 201-line Apache-2.0 `LICENSE` (`100.0%` coverage in `github.com/google/licensecheck` for `pkg.go.dev`), added package overviews and 12 hermetic runnable `Example` tests across all 5 Go packages, and added `make check-license` + CI verification.
- **Hardened Cloud Run Templates & CI Verification (`deploy/cloudrun/`, PR #16):**
  - Defaulted `deploy/cloudrun/Dockerfile` to `APP_DIR=examples/01-minimal-voice` with a fail-fast `package main` build guard, added `--backend vertex|gemini-api` and `--source` validation to `deploy.sh`, fixed `service.sidecar.yaml` (`GOOGLE_GENAI_USE_VERTEXAI=false`, `tcpSocket :8080` startup probe), added `Dockerfile.sidecar`, and added `make check-deploy` (`deploy/cloudrun/verify.sh`) + CI job.

### Documentation

- Documented duplex `output_transcript` numeral caveats, non-Latin (CJK) overlapping ASR caveats when `languageCode` is unset, `echoCancellation` cold-start guidance, and rhythmic autopilot inertia (#21) in `docs/ws-webrtc-best-practices.md`.

## [0.5.2] - 2026-12-16

### Security

- **Bounded Page Tool Validation & `tools_rejected` Output (`tools.go`, `config.go`, `handler.go`, PR #14):**
  - Hardened `DeclarationsFromPageTools`, `MergeSessionSpecWithPolicy`, and `NewDynamicHandler` against pre-dial and mid-session `context_update` memory exhaustion and WebSocket response amplification (CWE-770): bounds `seen` map pre-allocation, caps scanned entries at `4×maxTools` with early exit, caps `tools_rejected` output with a single omitted-count summary, defers JSON schema unwrapping until after cheap checks, and closes oversized initial `SessionSpec.PageTools` pre-dial with WebSocket `1007` (`"Too many page tools"`). Automatically protects `interactions.NewWebRTCHandler` as well.
- **Graphviz File-Loading Restriction & Confined Diagram Serving in `03-code-assistant` (`examples/03-code-assistant/`, PRs #13 & #15):**
  - Added `validateDOTCode` blocking Graphviz external file-loading directives (`image=`, `shapefile=`, `imagepath=`, `<img ...>`), isolated `dot` execution to a cleaned empty temporary sandbox directory (stripping deprecated `GV_FILE_PATH` so Graphviz ≥ 10 renders cleanly), and replaced inline base64 PNG responses with an `os.OpenRoot`-confined `GET /diagrams/{name}` route (`Cache-Control: no-store`, `X-Content-Type-Options: nosniff`) and 50-file retention pruning (`pruneDiagramsDir`).

## [0.5.1] - 2026-12-16

### Fixed

- **Live Interactions `v1beta` Auth Token Minting & Parsing (`interactions/client.go`):**
  - Stopped sending the rejected `"ttl"` field on `POST /v1beta/interactions/{id}/auth_tokens` (sending `{}` so the API assigns its own token expiry).
  - Expanded `MintAuthToken` token extraction to read AIP `name` responses (stripping any `auth_tokens/` prefix), accept base64/URL-safe token characters, and report response key names (never secret values) on parse failure.
- **Duplex `GreetFirst` Guard & JSON Schema Normalization (`interactions/spec.go`):**
  - Dropped `GreetFirst` create-time `input` with a `"greetFirst"` warning on `gemini-live-duplex-*` models (which reject non-silent create-time `input` with HTTP 400: `"input_mode must be 'silent' when providing input for this model."`) while preserving `GreetFirst` on `gemini-live-1`.
  - Normalized uppercase `google.golang.org/genai` `Schema.Type` enums (`"OBJECT"`, `"STRING"`, `"ARRAY"`, etc.) to standard lowercase JSON Schema types when translating `FuncRegistry` declarations in `FunctionTools`.
- **Upstream Error Server Diagnostics (`interactions/handler.go`):**
  - Fixed `upstreamError` logging to emit the real error type (`*interactions.APIError` instead of `<nil>`) and truncated upstream `detail` in server logs while still preventing upstream error messages from echoing in HTTP error responses.

### Changed

- **Duplex WebRTC Example Documentation (`examples/05-duplex-webrtc/README.md`):**
  - Expanded with prerequisites, environment variable reference, full UI controls and Visual HUD cue burst tables, HTTP route summary, and troubleshooting guidance.

## [0.5.0] - 2026-12-16

### Added

- **Brokered Direct WebRTC & Full-Duplex Go Subpackage (`interactions/`):**
  - Added `github.com/ghchinoy/livebridge/interactions` providing a zero-external-dependency HTTPS broker (`Client`, `BuildInteractionRequest`, `DuplexOptions`, `NewWebRTCHandler`) for the Gemini Live Interactions API (`v1beta`, `gemini-live-duplex-1` and `gemini-live-1`, `GEMINI_API_KEY`).
  - Defaults to **zero-token server-proxied SDP exchange** (`POST <base>`) so neither `GEMINI_API_KEY` nor upstream ephemeral `auth_tokens` ever reach browser JavaScript (with opt-in `ExposeAuthToken` direct-token mode and explicit `AllowTrustedAPIKeySDPProxy` opt-in).
  - Enforces `OriginPolicy`, safe default-deny `ClientOverridePolicy` / `ClientDuplexPolicy`, `AllowedModels`, `PageToolPolicy`, and `livebridge/auth` middleware compatibility; enforces `store: false`, 1-element `speech_config` array serialization, `thinking_level != "minimal"` guards for `gemini-live-duplex-1`, plain-string `input_mode: "silent"` seeding, and verbatim `BC`/`INT` steering blocks.
  - Added HMAC-authenticated warm WebRTC reconnect (`POST <base>/reconnect`), server-side `FuncRegistry` tool relay (`POST <base>/tools`), and session token revocation (`DELETE <base>`), plus an opt-in live smoke test (`interactions/live_duplex_smoke_test.go`).
- **Zero-Dependency TypeScript WebRTC Transport & Full-Duplex Primitives (`ts/`, `browser/`):**
  - Extracted the `LiveTransport` interface, `LiveSessionCapabilities`, and `LiveSocketTransport` adapter (`ts/live-transport.ts`) behind `LiveSession` and `@ghchinoy/livebridge/lit` `LiveSessionController` with 100% backwards compatibility (`session.socket` preserved).
  - Added `LiveWebRTCTransport` (`ts/live-webrtc.ts`) supporting single-option `session.connect({ transport: 'webrtc' | 'websocket' | 'auto', duplex: { ... } })`, dual `"events"` DataChannels (`id=0` outbound JSON + `pc.ondatachannel` `id=1` binary UTF-8 inbound with batched `{"events": [...]}` unpacking), defensive RFC 8839 SDP candidate normalization (`ts/webrtc-sdp.ts`), native `getUserMedia` AEC + `AnalyserNode` RMS metering, native `RTCRtpSender` VP8 track swapping (`setVideoTrack`) with `replaceTrack(null)` + `track.stop()` black-frame billing protection, dynamic `0.72 * maxMessageSize` SCTP DataChannel video guard, cumulative multi-leg usage tracking across `interaction.requires_reconnection`, and unified `WebmcpToolHost` + Go HMAC server-tool execution.
  - Added `VisualHudChannel` (`ts/visual-hud.ts`) for non-verbal cues and proactive visual alerts over an independent `stream_id: "hud"` DataChannel feed (burst and 1 FPS modes under `< 46 KiB`).
  - Upgraded `TranscriptAssembler` (`ts/transcript-assembler.ts`) with concurrent ID-keyed stream turns (`startStreamTurn`, `appendStreamDelta` with `interimText`, `stopStreamTurn`) and added `RollingCaptionAssembler` (`ts/rolling-captions.ts`, 3-row rolling window + committed history log).
  - Rebuilt the zero-dependency embedded browser bundle (`browser/dist/livebridge.esm.js`, `94.18 kB` / `23.82 kB` gzip, verified Lit-free).
- **Standalone Duplex WebRTC Example, Best Practices Guide & Diagrams (`examples/05-duplex-webrtc/`, `docs/`):**
  - Added zero-Node standalone example [`examples/05-duplex-webrtc`](examples/05-duplex-webrtc/) (`livebridge/interactions` + `/livebridge.js`, Go `FuncRegistry` tool + browser `WebmcpToolHost` tool, `BC`/`INT` steering, Rolling Captions, 1 FPS camera/screen, and Visual HUD cues).
  - Added [`docs/ws-webrtc-best-practices.md`](docs/ws-webrtc-best-practices.md), [`docs/adr/0001-webrtc-live-interactions.md`](docs/adr/0001-webrtc-live-interactions.md), and two Luminous Graphviz light/dark architecture diagram sets (`docs/assets/webrtc-duplex-architecture.*` and `docs/assets/ws-vs-webrtc-planes.*`), and updated `README.md`, `docs/developers-guide.md`, `docs/wire-protocol.md`, `docs/recipes.md`, and `.agents/skills/livebridge/SKILL.md`.

### Security

- **Go Stdlib & Module Vulnerability Remediation (`go.mod`, `go.work`, `examples/*/go.mod`):**
  - Raised minimum Go floor from `go 1.26.10` to **`go 1.26.12`** and upgraded `golang.org/x/net` (`v0.63.0 -> v0.65.0`), `google.golang.org/grpc` (`v1.85.0 -> v1.86.0`), and `golang.org/x/crypto` (`v0.59.0 -> v0.62.0`), resolving 6 reachable stdlib/`x/net` advisories (`GO-2026-7052`, `GO-2026-7051`, `GO-2026-7049`, `GO-2026-7039`, `GO-2026-7038`, `GO-2026-7037`; `govulncheck` `0 / 0 / 0` across all 6 Go modules).

### Changed

- **Dependency Freshness (`go.mod`, `package.json`, `package-lock.json`):**
  - Upgraded `google.golang.org/genai` (`v1.79.1 -> v1.84.0`) and `google.golang.org/api` (`v0.316.0 -> v0.319.0`).
  - Upgraded Node devDependencies (`vite 8.3.8 -> 8.4.4`, `vitest` / `@vitest/browser-playwright 5.1.1 -> 5.1.2`, `prettier 3.10.1 -> 3.10.3`, `playwright 1.65.1 -> 1.66.0`) with `0` `npm audit` findings.

## [0.4.0] - 2026-12-15

### Added

- **Zero-Trust Session Authentication, Loopback & Quota Guardrails (`auth/`):**
  - Added `github.com/ghchinoy/livebridge/auth` with composable `http.Handler` middleware (`Identity`, `WithIdentity`, `IdentityFromContext`, `Authenticator`, `AnyAuthenticator`, `Middleware`, and sentinel errors `ErrUnauthenticated`, `ErrInvalidToken`, `ErrTokenExpired`, `ErrTokenReplayed`).
  - Added Google Cloud IAP JWT verification (`IAPAuthenticator`, `NewIAPAuthenticatorFromEnv` via `IAP_AUDIENCE` / `X-Goog-IAP-JWT-Assertion`), single-use HMAC-SHA256 WebSocket upgrade tickets (`TicketStore`, `IssueHandler` at `POST /api/ticket`), local-first loopback & DNS-rebinding defenses (`LoopbackAddr`, `HostGuard` via `ALLOWED_HOSTS`, `LoopbackBootstrap` `303 See Other` + `HttpOnly; SameSite=Strict` cookie), and bounded quota protection (`IPRateLimiter` with LRU/TTL eviction and `TrustedProxyHops`, plus panic-safe `SessionCap`).
- **Gemini Managed Agents Runner, Coordinator & Write-Only Credentials (`managedagent/`):**
  - Added `github.com/ghchinoy/livebridge/managedagent` bridging stateless `livebridge` voice/avatar sessions to stateful Gemini Managed Agents (`DefaultAgent = "antigravity-preview-09-2026"`) over the `v1beta` Interactions, Environment Files, and Credentials APIs.
  - Added `Runner` / `GenAIRunner` (`NewGenAIRunnerFromEnv`, `NewGenAIRunnerWithClient`, `ValidateSandboxPath`, and PNG/JPEG magic-byte + header dimension checks), per-session `Coordinator` (`RegisterTools` / `Registry` registering `NON_BLOCKING` `delegate_sandbox_task` with same-turn `FunctionResponse.Parts` visual grounding, `get_sandbox_status`, `cancel_sandbox_task`, and `FormatAlert` wrapping untrusted sandbox output via `livebridge.FormatUntrustedAlert`), bounded HTTP `ArtifactStore` (`X-Content-Type-Options: nosniff` + strict `Content-Security-Policy`), and write-only egress-proxy `CredentialsStore` / `GenAICredentialsClient` (`CreateBearer`, `CreateEnvVar`, `CreateOAuth2` implementing `slog.LogValuer` secret redaction, plus `BuildCredentialEnvironment`).
- **Cloud Run Packaging, Self-Hosted Sidecar & Deployment Guide (`deploy/cloudrun/`, `docs/deployment.md`):**
  - Added multi-stage non-root distroless [`deploy/cloudrun/Dockerfile`](deploy/cloudrun/Dockerfile), `--dry-run`-capable [`deploy/cloudrun/deploy.sh`](deploy/cloudrun/deploy.sh) (least-privilege IAM, Secret Manager bindings, `--timeout=900` matching `DefaultSessionCap = 9m55s`, `--session-affinity`), Cloud Run v2 multi-container [`deploy/cloudrun/service.sidecar.yaml`](deploy/cloudrun/service.sidecar.yaml) for VPC-scoped `self_hosted` Managed Agents environments, and [`docs/deployment.md`](docs/deployment.md).
- **Mountable Agent Skill (`.agents/skills/livebridge/`):**
  - Added [`.agents/skills/livebridge/SKILL.md`](.agents/skills/livebridge/SKILL.md) and [`references/api-cheatsheet.md`](.agents/skills/livebridge/references/api-cheatsheet.md) for mounting `github.com/ghchinoy/livebridge` as a `type: repository` source in Gemini Managed Agents (or local coding agents) to scaffold, `-race`-test, harden, and deploy Go + TypeScript Gemini Live applications.

## [0.3.1] - 2026-12-15

### Added

- **Turn Coverage, Media Resolution, & Hybrid VAD `audio_stream_end` (`config.go`, `validation.go`, `clients.go`, `conn.go`, `handler.go`, `switchboard.go`, `ts/pcm-mic.ts`, `ts/live-socket.ts`, `ts/live-session.ts`, `ts/lit/`):**
  - Added `SessionSpec.{TurnCoverage, MediaResolution, Backend}`, `ValidTurnCoverage`, `ValidMediaResolution`, `ClientOverridePolicy.AllowMediaResolution` (and `AllowVAD` gating `TurnCoverage`), `ClientPool.Backend()`, and optional `BackendReporter` so `BuildConnectConfig` automatically omits `TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO` on Vertex AI `v1beta1` / `ModeAvatar` (preventing `1007` rejections) while preserving it on Gemini Developer API `v1beta`.
  - Added client `{"type": "audio_stream_end"}` → `SendRealtimeInput({AudioStreamEnd: true})` (skipped once `TerminateGate.IsTerminating()` is armed), `PcmMicCallbacks.onAudioStreamEnd` / `PcmMicStopOptions`, `LiveSocketClient.sendAudioStreamEnd`, and `LiveSession` / Lit controller wiring that flushes server VAD on mic mute/stop while skipping terminate/teardown.

## [0.3.0] - 2026-12-15

### Added

- **Same-Turn Multimodal `FunctionResponse.Parts` for `SeeVisualResults` (`tools.go`, `handler.go`, `docs/wire-protocol.md`, `docs/developers-guide.md`):**
  - Added `VisualResultDelivery` (`VisualResultInlineParts` default, `VisualResultRealtimeVideo` legacy fallback) on `ToolRunnerConfig` and `DynamicHandlerConfig`, plus `ToolResponseMeta.Parts` and `PageCallOptions.Parts` (`[]*genai.FunctionResponsePart`).
  - By default, `SeeVisualResults` now embeds decoded PNG/JPEG page-tool snapshots directly inside `FunctionResponse.Parts` via `genai.NewFunctionResponsePartFromBytes` for atomic same-turn visual grounding (verified across `gemini-4-live` `v1beta` and `gemini-3.8-live` `v1beta` / Vertex `v1beta1`); set `VisualResultDelivery: VisualResultRealtimeVideo` to retain the legacy `SendRealtimeInput({Video})` path.

- **Gemini 4 Live (`v1beta`) `ThinkingConfig` & Thought Stream (`config.go`, `switchboard.go`, `ts/live-socket.ts`, `ts/live-session.ts`, `docs/wire-protocol.md`, `docs/developers-guide.md`):**
  - Added `SessionSpec.{ThinkingBudget, ThinkingLevel, IncludeThoughts}`, `ClientOverridePolicy.AllowThinking`, `IsDeepThinking`, and pre-dial validation in `BuildConnectConfig` (mutual exclusion of `ThinkingBudget` and `ThinkingLevel`, non-negative budget, case-insensitive `MINIMAL`/`LOW`/`MEDIUM`/`HIGH` normalization).
  - Emits `part.Thought == true` parts as dedicated `"thought"` frames, surfaced in TypeScript via `ThinkingLevel`, `LiveSocketClientOptions.onThought`, and `LiveSession` `onThought` / `thought` events.
- **Async `NON_BLOCKING` Tools, `Scheduling`, & `WillContinue` (`tools.go`, `switchboard.go`, `ts/webmcp-host.ts`, `ts/live-socket.ts`, `ts/live-session.ts`):**
  - Added `FuncSpec`, `ToolResponseMeta`, `ToolFuncWithMeta`, `FuncRegistry.{RegisterSpec, RegisterWithMeta, ExecuteWithMeta}`, `PageTool.Behavior`, `PageCallOptions`, and `ToolRunner.CompletePageCallWithOptions`.
  - Added `FunctionBehavior`, `PageToolSpec`, `FunctionResponseScheduling`, `InteractionStatus`, `SendToolResultOptions`, `WebmcpToolDefinition.behavior`, and `WebmcpToolExecutionOutput.{scheduling, willContinue}`, plus `"interaction_status"` and `"generation_complete"` frames on `LiveSocketClient` and `LiveSession`.
- **Session Resumption & `GoAway` Lifecycle (`config.go`, `switchboard.go`, `ts/live-socket.ts`, `ts/live-session.ts`, `ts/lit/live-session-controller.ts`, `ts/lit/controllers.ts`):**
  - Added `SessionSpec.{SessionResumption, ResumptionHandle, ResumptionTransparent}` and `ClientOverridePolicy.AllowSessionResumption` (active on Gemini Developer API `v1beta`).
  - Added `"session_resumption_update"` and `"go_away"` frames, `SessionResumptionUpdate`, `LiveSession.{resumptionHandle, resumable, onSessionResumptionUpdate, onGoAway}`, and corresponding Lit controller properties.
- **Mid-Session `context_update` (`switchboard.go`, `handler.go`, `ts/live-socket.ts`, `ts/live-session.ts`, `ts/lit/live-session-controller.ts`, `ts/lit/controllers.ts`):**
  - Added `ContextUpdatePayload`, `LiveSocketClient.sendContextUpdate`, and `LiveSession.updateContext` / `LiveSessionController.updateContext` sending `"context_update"` frames (`systemInstruction`, `tools`) to `Bridge.SendContextUpdate`, gated by `ClientOverridePolicy.AllowSystemInstruction` and `AllowPageTools` + `PageToolPolicy` while preserving server tools and Google Search.
- **Per-Turn Audio Telemetry, Mid-Session MIME Drift Guard, & Thought-Part Filtering (`switchboard.go`, `handler.go`):**
  - `Bridge` now tracks upstream `ModeAudio` `InlineData.MIMEType` across chunks, logging a `WARN` and re-emitting `media_config`/`audio_config` if the PCM rate/MIME ever shifts mid-session.
  - Added `slog.LevelDebug` per-turn audio telemetry (`chunks`, `bytes`, `mimeType`, `sampleRate`, `approxMs`, `interrupted`) on `TurnComplete` and `Interrupted`, and added `voice` to structured session logs in `NewFixedHandler` and `NewDynamicHandler`.
  - Filtered `part.Thought == true` parts in `Bridge.handleServerContent` so Gemini 4 Live reasoning text never leaks into spoken transcript frames.

### Fixed

- **Deep-Thinking `FunctionResponse.Scheduling` Guard (`config.go`, `tools.go`, `handler.go`):**
  - Added `ToolRunnerConfig.OmitScheduling` (enabled automatically when `IsDeepThinking(spec)` is true) so `FunctionResponse.Scheduling` is omitted when deep thinking is active on `gemini-4-live`.
- **Thought Isolation in `TranscriptAssembler` (`ts/live-socket.ts`, `ts/live-session.ts`):**
  - Isolated `"thought"` frames from `TranscriptAssembler` so model reasoning never mixes into assistant spoken/text transcript turns.

## [0.2.2] - 2026-12-13

### Security

- **Strict Client Tool Result Trust Boundary (`switchboard.go`, `tools.go`, PR #10):**
  - `Bridge.handleClientMessage` and `ToolRunner.CompletePageCall` now require an active `ToolRunner` with `AllowPageRelay: true` and a matching in-flight pending page call before forwarding any browser-supplied `tool_result` / `tool_response` frame (or `SeeVisualResults` image payload) upstream. Unsolicited, unknown, or duplicate frames are dropped without closing the WebSocket.
- **Randomized Delimiters & Field Isolation in `FormatUntrustedAlert` (`alerts.go`, PR #9):**
  - Confines sorted alert metadata `fields` inside the untrusted payload block alongside `untrustedBody`, embeds per-call 16-byte `crypto/rand` hex nonces in `--- BEGIN/END UNTRUSTED PAYLOAD <nonce> ---`, strips control and Unicode line-break characters from field keys/values (capped at 200 UTF-8 runes), and neutralizes static and dynamic delimiter markers.

### Performance

- **Zero-Copy MP4 Box Slicing in `SniffMP4` (`media.go`, PR #12):**
  - Replaced `bytes.NewReader` + per-box `make([]byte, payloadSize)` copies with an overflow-checked offset cursor, reducing 4 MiB fMP4 chunk inspection from `4.19 MB/op` (`4.1 ms`) to `210 B/op` (`1.7 µs`).
- **Faster Mic PCM Byte & Base64 Encoding (`ts/pcm-mic.ts`, `browser/dist/livebridge.esm.js`, PR #11):**
  - `int16ArrayToLittleEndianBytes` now returns a zero-copy `Uint8Array` view on little-endian hosts (retaining the `DataView` fallback on big-endian hosts), and `uint8ArrayToBase64` uses native `Uint8Array.prototype.toBase64()` when available with an 8 KiB chunked `String.fromCharCode.apply` fallback (~3.2× faster mic hot path).

## [0.2.1] - 2026-12-13

### Added

- **Dec 2026 W3C WebMCP CG Draft Parity (`ts/webmcp-host.ts`, `browser/dist/livebridge.esm.js`):**
  - Added `WebmcpToolHost.waitForToolsUntil(promise)` (WebMCP PRs #373/#395/#400) for signaling async tool-registration readiness to browser agents.
  - Added `title`, `outputSchema` (PR #254, verified in `isOurs()` when exposed by the browser), `annotations.debugging`, `exposedTo` (PR #404), `fromOrigins` on `ModelContextLike`, and `WebmcpToolHost.unregisterAll()` for component teardown cleanup.
  - Upgraded `examples/04-ops-watchtower` and `docs/recipes.md` / `docs/developers-guide.md` to current WebMCP Best Practices (`waitForToolsUntil`, `disconnectedCallback` teardown, `title`, `outputSchema`, per-parameter descriptions, `OperationError` handling per PR #339, and multi-browser support).
- **WebMCP HTTP Security Headers Middleware (`security.go`, `examples/04-ops-watchtower/main.go`):**
  - Added `WebmcpHeaders`, `WebmcpHeadersConfig`, `NewWebmcpHeadersFromEnv`, `ParseOriginTrialTokens`, and `DefaultWebmcpPermissionsPolicy` (`"tools=(self)"`) to emit `Permissions-Policy: tools=(self)` (preserving existing outer directives) and multi-origin `Origin-Trial` headers parsed from `WEBMCP_OT_TOKEN`.

## [0.2.0] - 2026-12-12

### Changed (Breaking Behavior)

- **Safe-by-Default `ClientOverridePolicy` for `NewDynamicHandler` & `MergeSessionSpec` (`config.go`, `handler.go`, PR #8):**
  - Added `ClientOverridePolicy` to `DynamicHandlerConfig` and `MergeSessionSpecWithPolicy(base, client, allowedModels, allowedLocations, policy) (SessionSpec, []string)` with explicit opt-in booleans (`AllowMode`, `AllowAvatar`, `AllowVoiceAndLanguage`, `AllowSystemInstruction`, `AllowGroundingContext`, `AllowWelcomeMessage`, `AllowGoogleSearch`, `AllowToolCalling`, `AllowSamplingAndLimits`, `AllowVAD`, `AllowProactiveAudio`, `RejectDisallowed`).
  - Both `DynamicHandlerConfig.ClientOverridePolicy` (zero value) and `MergeSessionSpec` now deny policy-sensitive client overrides by default (logging structured warnings with field names only, or closing pre-dial with WebSocket `1007` `"Disallowed session override"` when `RejectDisallowed: true`) while preserving `AllowedModels`, `AllowedLocations`, and `AllowPageTools` / `PageToolPolicy`.
  - **Migration:** Apps using `NewDynamicHandler` (or `MergeSessionSpec` directly) whose browsers send `mode`, `avatarData`, `voiceName`, `languageCode`, `systemInstruction`, `welcomeMessage`, or VAD overrides must opt in explicitly via `DynamicHandlerConfig.ClientOverridePolicy` or `MergeSessionSpecWithPolicy`.

### Security

- **Initial Config Read Deadline in `NewDynamicHandler` (`handler.go`, PR #6):**
  - Added `DefaultInitialConfigTimeout` (`10s`) and `DynamicHandlerConfig.InitialConfigTimeout`, bounding the wait for the initial `SessionSpec` JSON frame after WebSocket upgrade and closing idle sockets with RFC 6455 `1008` (`"Initial session config timeout"`) before clearing the deadline for long-lived streams.
- **Symlink-Safe Workspace Confinement in `03-code-assistant` (`examples/03-code-assistant/tools.go`, PR #5):**
  - Replaced lexical `confineToRoot` with Go `os.OpenRoot`, `filepath.IsLocal` validation, and `io.LimitReader(f, maxReadBytes+1)` to block symlink traversal, TOCTOU escapes, and unbounded file reads.

### Fixed

- **Avatar fMP4 Playback Stutter (`ts/fmp4-player.ts`, `ts/live-session.ts`, `ts/lit/controllers.ts`, `handler.go`, `browser/dist/livebridge.esm.js`):**
  - Replaced single-range `Fmp4Player` jump logic with range-aware inter-turn PTS gap recovery, configurable jitter pre-roll cushioning (`preRollMs` / `maxPreRollWaitMs`), `notifyTurnComplete()` short-turn release, Chromium rebuffer tail-drain nudging, and `getTelemetry()` / `onTelemetry` diagnostics.
  - Wired `LiveSession` `onTurnComplete` to `fmp4Player.notifyTurnComplete()` in avatar mode, enabled `EmitTurnComplete: true` by default for `ModeAvatar` in `populateBridgeConfig()`, removed `autoplay` on `examples/02-avatar-desk` `#avatar-video` so browser autoplay does not race pre-roll buffering, and added MSE browser tests in `ts/__tests__/fmp4-player.test.ts`.
  - Removed retired `gemini-3.5-flash-lite-live-preview` from `examples/02-avatar-desk` `allowedModels`.

### Performance

- **Zero-Allocation Audio MIME Parsing (`validation.go`, PR #3):**
  - Replaced `strings.ToLower` + `fmt.Sscanf` in `ValidRealtimeAudioMIME` and `ParsePCMSampleRate` with UTF-8-safe ASCII scanning and `strconv.Atoi` (`1710 ns` / `4 allocs` → `83 ns` / `0 allocs` per inbound audio frame).
- **Direct `AudioBuffer` PCM Writes (`ts/pcm-player.ts`, PR #4):**
  - Eliminated the temporary per-chunk `Float32Array` allocation and `.set()` copy in `PcmPlayer.feed`, writing converted `Int16` samples directly into `buffer.getChannelData(0)` (-34% runtime, -50% `Float32Array` allocations).
- **Cached `Fmp4Player` Debug Telemetry Flag (`ts/fmp4-player.ts`, PR #7):**
  - Cached `localStorage.getItem('ga_debug_fmp4')` on construction/`attach()` and synced cross-tab changes via the `window` `storage` event (cleaned up in `destroy()`), removing synchronous storage polling from the video fragment hot path.

## [0.1.5] - 2026-12-03

### Fixed

- **Gemini Developer API `v1beta` Default (`clients.go`, PR #2 / Issue #1):**
  - Added `DefaultGeminiAPIVersion = "v1beta"` and optional `ClientPoolOptions.APIVersion`.
  - Defaulted `ClientPool.clientConfig` to `HTTPOptions.APIVersion = "v1beta"` for `genai.BackendGeminiAPI` so `gemini-4-live` and `gemini-3.8-live` Live Bidi sessions no longer fail handshake against `v1`, while preserving the Vertex AI SDK default (`v1beta1`) unless explicitly overridden.
  - Added `TestClientPool_APIVersionDefaultsAndOverrides` and updated `TestLiveSmoke/avatar_preset` to skip cleanly on `BackendGeminiAPI`.

### Documentation

- Documented backend API version defaults (`v1beta` vs `v1beta1`), `gemini-4-live` support via `GEMINI_API_KEY`, the `client.Voices.List` extended voice catalog, and the hardened client-server switchboard vs. direct browser ephemeral-tokens distinction in `README.md` and `docs/developers-guide.md`.

## [0.1.4] - 2026-11-24

### Fixed

- **WebMCP PR #348 `Tool` Interface Compatibility (`ts/webmcp-host.ts`, `browser/dist/livebridge.esm.js`):**
  - Updated `WebmcpToolHost.list()` and `callWithOutput()` to enforce same-window ownership via `tool.source` (`WindowProxy | null`, rejecting cross-frame tools and detached `null` sources) while preserving fallback support for legacy pre-PR #348 `RegisteredTool.window`.
  - Treated nullable `tool.inputSchema === null` as absent alongside `undefined` and `''` so tools registered without an `inputSchema` are no longer dropped as `"unparseable inputSchema"`, and recorded `'null'` in `diagnostics.schemaType`.
  - Extended `WebmcpRegisteredTool` types (`source`, nullable `inputSchema`/`outputSchema`/`annotations`, `title`) and added Vitest coverage for non-enumerable `Tool` prototype getters, `source` filtering, nullable `inputSchema`, and `NotFoundError` handling on mid-flight unregistration.

## [0.1.3] - 2026-11-22

### Security & Dependencies

- **Go Stdlib Floor & Transitive Vulnerability Remediation (`go.mod`, `go.work`):**
  - Raised minimum `go` directive from `1.26.1` to `1.26.10` so `GOTOOLCHAIN=auto` and CI builds receive patched Go 1.26 standard-library security fixes without requiring Go 1.27.
  - Upgraded `google.golang.org/genai` (`v1.77.0` → `v1.79.1`), `github.com/google/go-cmp` (`v0.6.0` → `v0.7.0`), and transitive networking/crypto modules (`golang.org/x/net` → `v0.63.0`, `google.golang.org/grpc` → `v1.85.0`, `golang.org/x/text` → `v0.44.0`, `golang.org/x/crypto` → `v0.59.0`, `cloud.google.com/go/auth` → `v0.24.4`), eliminating all 10 reachable `govulncheck` advisories (`GO-2026-4918` through `GO-2026-6617`).
- **CI, Node Floor & Test Tooling (`.github/workflows/ci.yml`, `Makefile`, `package.json`):**
  - Pinned CI Node.js to `22.23.4`, declared `engines.node >= 22.23.4` in example frontends, added `make vulncheck`, and bumped `vitest` / `@vitest/browser-playwright` to `^5.1.1`.

## [0.1.2] - 2026-11-22

### Fixed

- **Sticky `LiveSocketClient.isTerminating` After Graceful Close / Timeout (`ts/live-socket.ts`, `browser/dist/livebridge.esm.js`):**
  - Reset `isTerminating` (and `upstreamReady`) inside `LiveSocketClient.cleanup()`, and invoke `cleanup()` immediately after `describeCloseEvent()` in `ws.onclose` so post-close `onWarning`, `onStateChange`, and `onDisconnected` callbacks (and Lit `LiveSessionController` / `LiveSocketController` renders) observe `isTerminating === false` while preserving abnormal-close warning suppression during termination.
  - Set `status = 'Disconnected'` in `terminate()`'s fallback timeout and non-OPEN branches so controls disabled by `isConnected || isTerminating` re-enable reliably after graceful close, timeout, `disconnect()`, or calling `terminate()` when not open.

## [0.1.1] - 2026-11-15

### Added

- **Built-in Avatar & Voice Registries (`presets.go`, `ts/presets.ts`):** Exported `PresetAvatars` / `PRESET_AVATARS` (11 built-in avatars), `PrebuiltVoices` / `PREBUILT_VOICES` (30 voices), `PresetAvatarVoices` / `PRESET_AVATAR_VOICES`, `DefaultVoiceForAvatar` / `defaultVoiceForAvatar`, and `PresetAvatarImageURL` / `presetAvatarImageUrl`.
- **Pre-Dial Voice/Avatar Guardrail (`BuildConnectConfig`):** Passing a `PrebuiltVoice` name (such as `"Aoede"` or `"Puck"`) as a preset `AvatarData` now fails immediately in Go before dialing with a descriptive `1007` diagnostic, and preset avatars automatically default `VoiceName` to their companion voice when unset.

### Fixed

- **Vite Dev Proxy `Socket.writeAfterFIN` & Upstream `1007` Diagnostics (`conn.go`, `handler.go`, `ts/live-socket.ts`):**
  - `LiveSocketClient` gates outbound `sendAudioChunk` and `sendVideoFrame` frames until the server's first frame (`session_info` / `media_config`) confirms upstream session readiness.
  - `NewFixedHandler` and `NewDynamicHandler` extract and forward upstream `close 1007` reasons to the browser and drain inbound frames briefly (`SafeConn.WriteCloseAndDrain`) before closing the TCP socket.

## [0.1.0] - 2026-11-15

### Added

- **Go Switchboard & Handlers (`github.com/ghchinoy/livebridge`):**
  - `Bridge`, `SafeConn`, and `TerminateGate` providing serialized WebSocket framing, `9m55s` session caps, race-free interrupted farewell turns, and idempotent dual-socket teardown (`Bridge.Shutdown`).
  - `ClientPool` supporting both Google Cloud Vertex AI (`GOOGLE_CLOUD_PROJECT` with regional & `global` `BaseURLForLocation` rewriting) and Gemini Developer API (`GEMINI_API_KEY`).
  - `SessionSpec`, `MergeSessionSpec`, and `BuildConnectConfig` enforcing `[VIDEO]`-only avatar modality, pre-dial PNG/JPEG dimension checks (`ValidateCustomAvatarDimensions`), model-gated `ProactiveAudio`, `ReplicatedVoice`, transcriptions, and `SlidingWindow` context compression.
  - `NewFixedHandler` and `NewDynamicHandler` (`16 MiB` setup -> `8 MiB` runtime read limits, allowlists, `1007`/`1011` close codes), `OriginPolicy`, and `NewHTTPServer`.
  - `FuncRegistry`, `ToolRunner` (`AllowPageRelay`, `SeeVisualResults` injecting `{Video}` snapshots before `SendToolResponse`), `DeclarationsFromPageTools`, `AlertBusOf[T]` / `AlertBus`, `FormatUntrustedAlert`, and `SniffMP4`.
- **Go Embedded Browser Subpackage (`github.com/ghchinoy/livebridge/browser`):**
  - `browser.Handler()` and `browser.JS()` embedding the compiled `11.9 kB` gzipped zero-dependency `@ghchinoy/livebridge` ES module with SHA-256 `ETag` (`304 Not Modified`) caching.
- **TypeScript Client Kit (`@ghchinoy/livebridge` & `@ghchinoy/livebridge/lit`):**
  - Framework-free `LiveSession`, `LiveSocketClient`, `PcmMic` (`AudioWorklet`), `PcmPlayer` (`AnalyserNode -> GainNode` mute graph), `Fmp4Player` (MSE `SourceBuffer` PTS gap jump & barge-in trim), `VisionCapture` (1 FPS camera & screen share), `prepareAvatarImage` (`704x1280` / `1280x704`), `WebmcpToolHost`, `TranscriptAssembler`, and `ChimeSynth`.
  - Optional Lit 3 subpath (`@ghchinoy/livebridge/lit`) with `LiveSessionController` and granular `ReactiveController`s.
- **Stand-Alone Validation Examples & Documentation:**
  - `01-minimal-voice`, `02-avatar-desk`, `03-code-assistant`, and `04-ops-watchtower` plus full Diátaxis documentation (`README.md`, `docs/developers-guide.md`, `docs/recipes.md`, `docs/wire-protocol.md`).

[0.19.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.19.0
[0.18.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.18.0
[0.17.1]: https://github.com/ghchinoy/livebridge/releases/tag/v0.17.1
[0.17.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.17.0
[0.16.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.16.0
[0.15.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.15.0
[0.14.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.14.0
[0.13.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.13.0
[0.12.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.12.0
[0.11.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.11.0
[0.10.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.10.0
[0.9.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.9.0
[0.8.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.8.0
[0.7.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.7.0
[0.6.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.6.0
[0.5.2]: https://github.com/ghchinoy/livebridge/releases/tag/v0.5.2
[0.5.1]: https://github.com/ghchinoy/livebridge/releases/tag/v0.5.1
[0.5.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.5.0
[0.4.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.4.0
[0.3.1]: https://github.com/ghchinoy/livebridge/releases/tag/v0.3.1
[0.3.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.3.0
[0.2.2]: https://github.com/ghchinoy/livebridge/releases/tag/v0.2.2
[0.2.1]: https://github.com/ghchinoy/livebridge/releases/tag/v0.2.1
[0.2.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.2.0
[0.1.5]: https://github.com/ghchinoy/livebridge/releases/tag/v0.1.5
[0.1.4]: https://github.com/ghchinoy/livebridge/releases/tag/v0.1.4
[0.1.3]: https://github.com/ghchinoy/livebridge/releases/tag/v0.1.3
[0.1.2]: https://github.com/ghchinoy/livebridge/releases/tag/v0.1.2
[0.1.1]: https://github.com/ghchinoy/livebridge/releases/tag/v0.1.1
[0.1.0]: https://github.com/ghchinoy/livebridge/releases/tag/v0.1.0
