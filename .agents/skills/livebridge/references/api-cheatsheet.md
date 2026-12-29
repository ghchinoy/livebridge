# `livebridge` Verified Go & TypeScript API Cheatsheet

Every symbol in this reference is exported verbatim by `github.com/ghchinoy/livebridge` and `@ghchinoy/livebridge` (`v0.17.1`).

---

## 1. Root Go Package (`github.com/ghchinoy/livebridge`)

### Session Configuration & Policy (`config.go`, `validation.go`, `presets.go`)

- **Pointer helpers:** `Bool(bool) *bool`, `Float32(float32) *float32`, `Int32(int32) *int32`
- **Modes & defaults:** `ModeAudio` (`"audio"`), `ModeAvatar` (`"avatar"`), `ModelGemini38Live` (`"gemini-3.8-live"`), `ModelGeminiLive1` (`"gemini-live-1"`), `ModelGeminiLiveDuplex1` (`"gemini-live-duplex-1"`), `ModelGemini4Live` (`"gemini-4-live"`), `DefaultVertexAIModel` (`"gemini-3.8-live"`), `DefaultGeminiAPIModel` (`"gemini-live-1"`), `DefaultModel` (`"gemini-3.8-live"`), `DefaultModelForBackend(genai.Backend) string`, `DefaultModelFromEnv() string`, `DefaultModelFromEnvForBackend(genai.Backend) string` (`GEMINI_LIVE_MODEL` fallback), `DefaultLocation` (`"us-central1"`), `DefaultGeminiAPIVersion` (`"v1beta"`), `DefaultSessionCap` (`9m55s`), `DefaultInitialConfigTimeout` (`10s`), `DefaultToolTimeout` (`2m`)
- **`SessionSpec`:**
  - Identity & media: `Mode`, `Model` (`json:"liveModel"`), `Location` (`json:"liveLocation"`), `AvatarType` (`"preset"` | `"custom"`), `AvatarData`, `ValidateAvatarDimensions`, `VideoBitrateBps`, `AudioBitrateBps`, `VoiceName`, `ReplicatedVoice`, `LanguageCode`
  - Persona & grounding: `WelcomeMessage`, `GreetingPrompt`, `SystemInstruction`, `GroundingContext`, `AdaptationPhrases`
  - VAD & realtime input: `SilenceDurationMs`, `PrefixPaddingMs`, `StartOfSpeechSensitivity`, `EndOfSpeechSensitivity`, `ActivityHandling`, `TurnCoverage`, `MediaResolution`, `Backend` (`genai.Backend`, `json:"-"`)
  - Sampling & context: `Temperature`, `TopP`, `TopK`, `MaxOutputTokens`, `EnableGoogleSearch`, `EnableToolCalling`, `ProactiveAudio`, `ContextWindowCompression`, `CompressionTriggerTokens`
  - Gemini 4 Live (`v1beta`): `ThinkingBudget`, `ThinkingLevel` (`"MINIMAL"` | `"LOW"` | `"MEDIUM"` | `"HIGH"`), `IncludeThoughts`, `SessionResumption`, `ResumptionHandle`, `ResumptionTransparent`
  - Tools: `PageTools` (`json:"tools"`), `ServerDeclarations`, `PageDeclarations`
- **`ClientOverridePolicy` (zero value = default-deny):**
  - `AllowMode`, `AllowAvatar`, `AllowVoiceAndLanguage`, `AllowSystemInstruction`, `AllowGroundingContext`, `AllowWelcomeMessage`, `AllowGoogleSearch`, `AllowToolCalling`, `AllowSamplingAndLimits`, `AllowVAD` (includes `TurnCoverage`), `AllowMediaResolution`, `AllowProactiveAudio`, `AllowThinking`, `AllowSessionResumption`, `RejectDisallowed`
- **Config builders & validators:**
  - `MergeSessionSpec(base, client SessionSpec, allowedModels, allowedLocations []string) SessionSpec`
  - `MergeSessionSpecWithPolicy(base, client SessionSpec, allowedModels, allowedLocations []string, policy ClientOverridePolicy) (SessionSpec, []string)`
  - `BuildConnectConfig(spec SessionSpec) (*genai.LiveConnectConfig, error)`
  - `IsDeepThinking(spec SessionSpec) bool`, `SupportsProactiveAudio(model, fallbackModel string) bool`, `SupportsThinkingLevel(model, fallbackModel string) bool`
  - `ValidTurnCoverage`, `ValidMediaResolution`, `ValidStartSensitivity`, `ValidEndSensitivity`, `ValidActivityHandling`
  - `PresetAvatars` (11), `PrebuiltVoices` (30), `PresetAvatarVoices`, `IsPresetAvatar`, `IsPrebuiltVoice`, `DefaultVoiceForAvatar`, `PresetAvatarImageURL`

### Handlers, Switchboard & Upstream Clients (`handler.go`, `switchboard.go`, `conn.go`, `clients.go`)

- **Handlers:**
  - `NewFixedHandler(FixedHandlerConfig) http.Handler` (`Connector`, `Spec`, `OriginPolicy`, `SpecFromRequest`, `SessionSetup`, `Registry`, `ToolTimeout`, `NewTools`, `AlertBus`, `FormatAlert`, `Bridge`, `DisableSessionInfo`)
  - `NewDynamicHandler(DynamicHandlerConfig) http.Handler` (`Connector`, `Defaults`, `AllowedModels`, `AllowedLocations`, `OriginPolicy`, `ClientOverridePolicy`, `InitialConfigTimeout`, `TransformSpec`, `SessionSetup`, `Registry`, `AllowPageTools`, `PageToolPolicy`, `ToolTimeout`, `SeeVisualResults`, `VisualResultDelivery`, `EmitToolTiming`, `NewTools`, `AlertBus`, `FormatAlert`, `Bridge`, `DisableSessionInfo`)
  - `SessionHooks` (returned by `SessionSetup`): `Registry`, `Tools`, `ToolTimeout`, `AlertBus`, `FormatAlert`, `OnBridge`, `OnSetupComplete`, `OnSessionEnd`, `Close`
  - `ClassifyConnectError(err error) (int, string)` (maps upstream dial errors to RFC 6455 close codes + sanitized reason)
- **Switchboard (`Bridge`):**
  - `NewBridge(parentCtx context.Context, ws *SafeConn, upstream Session, cfg BridgeConfig) *Bridge` (`BridgeConfig.SessionID`, `BridgeConfig.OnSessionEnd`)
  - Methods: `Run()`, `Shutdown(code int, reason string)`, `SessionID() string`, `Stats() SessionStats`, `Context()`, `WriteJSON(v any)`, `SendRealtime(...)`, `SendTextPrompt(text string)`, `SendToolResponses(...)`, `SendContextUpdate(genai.LiveClientContextUpdate) error`, `Forward(what string, send func() error)`
  - Telemetry & Helpers: `SessionStats{Turns, InterruptedTurns, ToolCalls, ToolCancellations, ToolCounts, DurationMs}`, `SafeConn` (`NewSafeConn`, `WriteJSON`, `WriteMessage`, `WriteClose`, `WriteCloseAndDrain`, `Close`), `TerminateGate` (`RequestTerminate`, `IsTerminating`, `OnInterrupted`, `OnTurnComplete`)
- **Clients (`ClientPool`):**
  - Interfaces: `Session` (`SendRealtimeInput`, `SendToolResponse`, `Receive`, `Close`), `Connector` (`Connect`), `BackendReporter` (`Backend() genai.Backend`), `ContextUpdateSession` (`SendContextUpdate`)
  - Pool: `NewClientPoolFromEnv() (*ClientPool, error)`, `NewClientPool(projectID, baseURL string, knownLocations ...string)`, `NewGeminiAPIClientPool(apiKey, baseURL string)`, `NewClientPoolWithOptions(ClientPoolOptions)`, `(*ClientPool).Backend()`, `(*ClientPool).ClientFor(location string)`, `(*ClientPool).Connect(...)`, `BaseURLForLocation(...)`

### Tools, Alerts, Media & Security (`tools.go`, `alerts.go`, `media.go`, `security.go`)

- **Tools:**
  - `NewFuncRegistry() *FuncRegistry`: `Use(...ToolMiddleware)`, `Register(decl, ToolFunc)`, `RegisterJSON(JSONToolSpec, JSONToolFunc)`, `RegisterSpec(FuncSpec, ToolFunc)`, `RegisterWithMeta(FuncSpec, ToolFuncWithMeta)`, `Has(name)`, `Declarations()`, `Execute(ctx, name, args)`, `ExecuteWithMeta(ctx, name, args)`
  - `JSONToolSpec{Name, Description, InputSchema, Behavior, Scheduling}`, `JSONToolFunc`, `NormalizeJSONSchema(map[string]any) map[string]any`, `ToolMiddleware`
  - `ToolCallContext{SessionID, InteractionID, CallID, ToolName, Transport}` (`ToolTransportWebSocket`, `ToolTransportWebRTC`), `WithToolCallContext(ctx, meta)`, `ToolCallContextFrom(ctx) (ToolCallContext, bool)`
  - `FuncSpec{Declaration, Behavior, Scheduling}`, `ToolResponseMeta{Scheduling, WillContinue, Parts}`
  - `VisualResultDelivery`: `VisualResultInlineParts` (`"inline_parts"`, default) | `VisualResultRealtimeVideo` (`"realtime_video"`)
  - `NewToolRunner(ToolRunnerConfig) *ToolRunner`: `Dispatch`, `CompletePageCall`, `CompletePageCallWithOptions(..., PageCallOptions)`, `SetSeeVisualResults`, `Cancel`, `CancelAll`, `Close`
  - `PageTool{Name, Description, InputSchema, Behavior}`, `PageToolPolicy{AllowedNames, MaxTools, MaxDescriptionRunes, MaxSchemaBytes}`, `DeclarationsFromPageTools(tools, policy) ([]*genai.FunctionDeclaration, []string)`
- **Alerts:**
  - `Alert{ID, Source, Type, Title, Text, Metadata, CreatedAt}`, `AlertBusOf[T]`, `AlertBus = AlertBusOf[Alert]`, `NewAlertBus(maxBacklog int)`, `NewAlertBusOf[T](maxBacklog int)` (`Publish`, `Subscribe`, `SetEnabled`, `IsEnabled`)
  - `FormatUntrustedAlert(instruction string, fields map[string]string, untrustedBody string, maxBodyRunes int) string`
- **Security & HTTP:**
  - `NewOriginPolicy(allowedCSV string)`, `NewOriginPolicyFromEnv()`, `(*OriginPolicy).Allows(r)`, `WithCORS(next)`, `Upgrader()`
  - `NewHTTPServer(addr string, h http.Handler) *http.Server`, `RunHTTPServer(ctx context.Context, srv *http.Server) error`, `DefaultShutdownTimeout` (`10s`)
  - `DefaultWebmcpPermissionsPolicy` (`"tools=(self)"`), `ToolCompositionPermissionsPolicy` (`"tool-composition=(self)"`), `WebmcpHeadersConfig{PermissionsPolicy, DisablePermissionsPolicy, OriginTrialTokens}`, `ParseOriginTrialTokens(raw string)`, `NewWebmcpHeadersFromEnv()`, `WebmcpHeaders(cfg WebmcpHeadersConfig, next http.Handler) http.Handler`
- **Media:** `SniffMP4(data []byte) SniffedMediaInfo`, `ParseImageDimensions(data []byte) (int, int, error)`, `ValidateCustomAvatarDimensions(width, height int) error`, `ParseImageDataURL(s string, allowed map[string]bool)`

---

## 2. Subpackages (`browser`, `auth`, `managedagent`, `interactions`)

### `github.com/ghchinoy/livebridge/browser`

- `browser.Handler() http.Handler`, `browser.JS() []byte`, `browser.ETag() string`, `browser.WorkletHandler() http.Handler`, `browser.WorkletJS() []byte`, `browser.WorkletETag() string`

### `github.com/ghchinoy/livebridge/auth`

- **Core:** `Identity{Subject, Email, Provider, Claims}`, `WithIdentity(ctx, id)`, `IdentityFromContext(ctx) (Identity, bool)`, `OwnerKey(ctx) string`, `OwnerHash(ctx) string`, `Authenticator`, `AuthenticatorFunc`, `AnyAuthenticator(...Authenticator)`, `Middleware(Authenticator, http.Handler) http.Handler`, `ErrUnauthenticated`, `ErrInvalidToken`, `ErrTokenExpired`, `ErrTokenReplayed`
- **Cloud IAP:** `IAPConfig{Audience, Header, ExpectedIssuer, DisableIssuerCheck, Validator}`, `IAPValidator`, `IAPAuthenticator`, `NewIAPAuthenticator(IAPConfig)`, `NewIAPAuthenticatorFromEnv()`, `(*IAPAuthenticator).Authenticate`, `(*IAPAuthenticator).Middleware`, `DefaultIAPHeader` (`"X-Goog-IAP-JWT-Assertion"`), `DefaultIAPIssuer` (`"https://cloud.google.com/iap"`), `EnvIAPAudience` (`"IAP_AUDIENCE"`)
- **Single-Use WebSocket Tickets:** `TicketConfig{Secret, TTL, MaxPending, QueryParam, Now}`, `TicketStore`, `NewTicketStore(TicketConfig)`, `NewTicketStoreFromEnv() (*TicketStore, error)`, `(*TicketStore).QueryParam()`, `(*TicketStore).Issue(Identity)`, `VerifyAndConsume(token)`, `PendingCount()`, `Authenticate(r)`, `Middleware(next)`, `IssueHandler(issueAuth Authenticator) http.Handler` (`POST /api/ticket` -> `{"ticket","expiresAt"}`), `DefaultTicketTTL` (`60s`), `DefaultTicketQueryParam` (`"ticket"`), `EnvTicketHMACSecret` (`"TICKET_HMAC_SECRET"`)
- **Loopback & DNS-Rebinding:** `LoopbackAddr(port string) string` (`"127.0.0.1:<port>"`), `HostGuardConfig{AllowedHosts, AllowTailscale}`, `HostGuard`, `NewHostGuard(csv)`, `NewHostGuardWithConfig(HostGuardConfig)`, `NewHostGuardFromEnv()`, `AllowsHost`, `Allows`, `Middleware` (`421 Misdirected Request`), `EnvAllowedHosts` (`"ALLOWED_HOSTS"`); `LoopbackBootstrapConfig{BootstrapToken, CookieName, QueryParam, RedirectPath, Subject, SessionTTL, SecureCookie, Now}`, `LoopbackBootstrap`, `NewLoopbackBootstrap(LoopbackBootstrapConfig)`, `BootstrapToken()`, `BootstrapURL(baseURL)`, `BootstrapURLWithPath(baseURL, path)`, `Authenticate(r)`, `Middleware(next)` (`303 See Other` + `HttpOnly; SameSite=Strict` cookie)
- **Composable Server Guard (`auth/guard.go`):** `ServerGuardConfig{Authenticator, WSAuthenticator, Bootstrap, Tickets, HostGuard, RateLimiter, SessionCap, MaxConcurrentSessions, RequireTicketSecretWithIAP, TicketPath, BootstrapPath, AuthConfigPath, EnableAuthConfig, WrapAuthConfig, DevFrontendURL, Mode}`, `AuthConfig{Mode, TicketAuth, TicketEndpoint, TicketQueryParam}`, `ServerGuard`, `NewServerGuard(ServerGuardConfig)`, `NewServerGuardFromEnv(...ServerGuardConfig)`, `AuthMode` (`AuthModeLoopback`, `AuthModeIAP`, `AuthModeIAPTicket`, `AuthModeTicket`), `EnvBindAddr` (`"BIND_ADDR"`), `EnvDevFrontendURL` (`"DEV_FRONTEND_URL"`), `DefaultTicketPath` (`"/api/ticket"`), `DefaultBootstrapPath` (`"/api/bootstrap"`), `DefaultAuthConfigPath` (`"/api/auth-config"`), `LocalBaseURL(addr)`, methods: `Mode`, `IsLoopbackMode`, `CanIssueTickets`, `AuthConfig`, `AuthConfigHandler`, `AuthConfigPath`, `DevFrontendURL`, `ResolveBindAddr`, `BootstrapURL`, `PrintStartupNotice`, `GuardMux`, `ProtectHTTP`, `ProtectWS`, `MountAuthRoutes`, `MountAuthConfig`
- **Quota Guardrails:** `RateLimitConfig{RequestsPerMinute, Burst, MaxTrackedIPs, IdleTTL, TrustProxyHeaders, TrustedProxyHops, Now}`, `IPRateLimiter`, `NewIPRateLimiter(RateLimitConfig)` (`Allow`, `ClientIP`, `TrackedIPs`, `Middleware` -> `429`); `SessionCap`, `NewSessionCap(maxConcurrent int)` (`Active`, `Max`, `Middleware` -> `503`), `SessionCapMiddleware(maxConcurrent int, next http.Handler)`

### `github.com/ghchinoy/livebridge/managedagent`

- **Runner:** `DefaultAgent` (`"antigravity-preview-09-2026"`), `DefaultFilesBaseURL`, `DefaultMaxArtifactBytes` (`10 MiB`), `Step{Kind, Summary, InteractionID}`, `StepFunc`, `RunRequest{Agent, Prompt, EnvironmentID, Environment, PreviousInteractionID, OutputFile, SystemInstruction}`, `Result{InteractionID, EnvironmentID, OutputText, ArtifactPath, ArtifactMIME, ArtifactBytes}`, `Runner` (`RunStream`, `Cancel`), `GenAIRunner`, `NewGenAIRunnerWithClient(*genai.Client, ...RunnerOption)`, `NewGenAIRunnerFromEnv(ctx, ...RunnerOption)`, `WithAPIKey`, `WithFilesBaseURL`, `WithHTTPClient`, `WithMaxArtifactBytes`, `WithAllowedArtifactMIMEs`, `WithRunnerLogger`, `ValidateSandboxPath(raw string)`
- **Coordinator & Artifacts:** `Artifact{ID, JobID, InteractionID, EnvironmentID, Path, MIMEType, Data, SizeBytes, CreatedAt}`, `ArtifactStore`, `NewArtifactStore(maxItems int)` (`Put`, `Get`, `List`, `Len`, `Handler() http.Handler`), `Status`, `CoordinatorConfig{Runner, Agent, InitialEnvironmentID, Environment, PinEnvironment, SystemInstruction, Alerts, EmitStepAlerts, MaxAlertBodyRunes, JobTimeout, ArtifactStore, MaxArtifacts, ArtifactURLPrefix, NonBlocking, Scheduling, AsyncDispatch, Logger}`, `Coordinator`, `NewCoordinator(sessionCtx, CoordinatorConfig)`, `(*Coordinator).BindBridge(*livebridge.Bridge)`, `RegisterTools(*livebridge.FuncRegistry)`, `Registry() *livebridge.FuncRegistry`, `StartAsync(task, outputFile string, fresh bool)`, `CancelActive()`, `Close()`, `Status()`, `ArtifactStore()`, `Artifact(id)`, `Artifacts()`, `ArtifactHandler()`, `FormatAlert(livebridge.Alert) (string, any)`, `ToolDelegateSandboxTask` (`"delegate_sandbox_task"`), `ToolGetSandboxStatus` (`"get_sandbox_status"`), `ToolCancelSandboxTask` (`"cancel_sandbox_task"`)
- **Per-Session Handler Wiring (`SessionSetup`):** `NewSessionSetup(baseCfg CoordinatorConfig, opts ...SessionSetupOption)` (returns `SessionSetup` hook for `NewFixedHandler` / `NewDynamicHandler` with isolated per-session `AlertBus`, tool registration, `ToolTimeout` alignment, `BindBridge`, and deferred `Close`), `SessionSetupOption`, `DefaultSessionAlertBuffer` (`16`), `WithAlertBuffer(size int)`, `WithFormatAlert(fn)`, `WithCoordinatorConfigFunc(fn)`, `WithOnCoordinator(fn)`
- **Write-Only Credentials:** `CredentialKind` (`CredentialKindBearerToken`, `CredentialKindEnvVar`, `CredentialKindOAuth2`), `InjectionLocation` (`InjectHeader`, `InjectQuery`, `InjectBody`), `CredentialRef{ID, Kind, Status, CreateTime, UpdateTime}`, `BearerCredentialInput`, `EnvCredentialInput`, `OAuth2CredentialInput` (implement `slog.LogValuer`), `CredentialsStore` (`CreateBearer`, `CreateEnvVar`, `CreateOAuth2`, `Get`, `List`, `Delete`), `GenAICredentialsClient`, `NewGenAICredentialsClient`, `NewGenAICredentialsClientFromEnv`, `ValidateCredentialID`, `EgressRule{Domain, CredentialID}`, `CredentialEnvironmentConfig{EnvironmentID, Mode, EnvCredentials, PlainEnv, EgressRules}`, `BuildCredentialEnvironment(CredentialEnvironmentConfig) (*interactions.Environment, error)`

### `github.com/ghchinoy/livebridge/interactions`

- **Models & Steering:** `ModelDuplex` (`"gemini-live-duplex-1"`), `ModelLive` (`"gemini-live-1"`), `DefaultAllowedModels()`, `IsDuplexModel(model)`, `LevelLow` (`"LOW"`), `LevelHigh` (`"HIGH"`), `NormalizeLevel(name, v)`, `SteeringBlock(backchannel, interruption)`, `DuplexOptions{BackchannelLevel, InterruptionLevel, SilentSeedInput, EnableVisualHUD, GreetFirst, StandbyIdleTimeoutSeconds}`, `PresetResponsiveAssistant()`, `PresetStoryteller()`, `PresetQuietListener()`, `PresetCollaborativePair()`
- **WebRTC Broker Handler:** `NewWebRTCHandler(WebRTCHandlerConfig) http.Handler` (mount on `<base>` and `<base>/`; handles `POST <base>`, `POST <base>/reconnect`, `POST <base>/tools`, `DELETE <base>`), `WebRTCHandlerConfig{Client, Defaults, Duplex, ClientDuplexPolicy, ClientOverridePolicy, AllowedModels, OriginPolicy, TransformSpec, Registry, ToolTimeout, AllowPageTools, PageToolPolicy, AllowTrustedAPIKeySDPProxy, ExposeAuthToken, SessionSecret, SessionTTL, PublicBasePath, OnSessionStart, OnToolCall, OnSessionEnd, Logger, Now}`, `ClientDuplexPolicy{AllowBackchannel, AllowInterruption, AllowSilentSeedInput, AllowVisualHUD, AllowGreetFirst, AllowStandbyTimeout}`, `SessionStartEvent{InteractionID, Model, Mode, ServerTools, ToolsRejected, Warnings, OfferBytes}`, `ToolCallEvent{InteractionID, CallID, Tool, ExecMs, IsError, TimedOut}`, `SessionEndEvent{InteractionID, Mode, DurationMs, Revoked}`, `DefaultSessionTTL` (`30m`), `SessionHeader` (`"X-Livebridge-Session"`), `CreateSessionRequest`, `CreateSessionResponse`, `ReconnectRequest`, `ReconnectResponse`, `ToolRequest`, `ToolResponse`
- **REST Client & Request Builder:** `DefaultBaseURL`, `ErrMissingAPIKey`, `Client{BaseURL, APIKey, HTTPClient, Logger}`, `NewClientFromEnv() (*Client, error)`, `Interaction`, `AuthToken`, `APIError`, `CreateRequest`, `GenerationConfig`, `SpeechConfig`, `BuildInteractionRequest(spec livebridge.SessionSpec, opts DuplexOptions)`, `BuildTools(spec)`, `FunctionTools(groups...)`

---

## 3. TypeScript Packages (`@ghchinoy/livebridge` & `@ghchinoy/livebridge/lit`)

### `@ghchinoy/livebridge` (0 runtime dependencies)

- **`LiveSession` (`EventTarget`):**
  - Constructor: `new LiveSession(init?: LiveSessionInit)` (`mode`, `chimePreset`, `toolHost`, `visionIntervalMs`, `workletUrl`, `onStateChange`, `onRmsLevel`, `onWarning`, `onError`)
  - Methods: `connect(LiveSessionConnectOptions)`, `attachVideoElement(el)`, `startMic()`, `stopMic()`, `toggleMic()`, `setMuted(muted)`, `toggleMute()`, `toggleCamera(getPreviewEl?)`, `toggleScreenShare(getPreviewEl?)`, `stopVision()`, `sendText(text)`, `sendVideoFrame(base64Jpeg, mimeType?, streamId?)`, `sendPayload(payload)`, `updateContext(ContextUpdatePayload)`, `sendAudioStreamEnd()`, `clearAuthConfigCache()`, `clearWarning()`, `terminate()`, `disconnect()`
  - `LiveSessionConnectOptions` auth & callbacks: `authConfigEndpoint`, `authConfigFetchInit`, `ticketEndpoint`, `ticketQueryParam`, `ticketFetchInit`, `getTicket`, `onProactiveAlert`, `onToolCall`, `onToolsRejected`, `onToolTiming`, `onSandboxStep`, `onSandboxArtifact`, `onGroundingMetadata`, `onPong`, `onCustomMessage`, `onDisconnected`, `onFirstVideoChunk`, `onTurnComplete`, `onThought`, `onInteractionStatus`, `onGenerationComplete`, `onSessionResumptionUpdate`, `onGoAway`, `onUsage`, `onStep`
  - `EventTarget` events: `'change'`, `'rms'`, `'warning'`, `'alert'`, `'toolsrejected'`, `'tooltiming'`, `'sandboxstep'`, `'sandboxartifact'`, `'grounding'`, `'thought'`, `'interactionstatus'`, `'generationcomplete'`, `'sessionresumptionupdate'`, `'goaway'`, `'usage'`, `'step'`, `'disconnect'`
  - State getters: `status`, `isConnected`, `isConnecting`, `isTerminating`, `transcript`, `rollingCaptions`, `usage`, `sessionModel`, `sessionLocation`, `interactionStatus`, `resumptionHandle`, `resumable`, `isRecording`, `isMuted`, `isCameraActive`, `isScreenShareActive`, `micRms`, `lastWarning`
- **`LiveSocketClient`:** `connect(LiveSocketClientOptions)`, `sendAudioChunk`, `sendAudioStreamEnd`, `sendVideoFrame`, `sendText`, `sendToolResult(id, name, result, SendToolResultOptions?)`, `sendContextUpdate(ContextUpdatePayload)`, `terminate()`, `disconnect()`, `cleanup()`, `describeCloseEvent`
- **`LiveWebRTCTransport`:** `new LiveWebRTCTransport(LiveWebRTCTransportOptions)` (`audioElement`, `captureMic`, `micStream`, `stopMicTracksOnDisconnect`, `videoTransceiver`, `headers`, `onUsage`, `onStep`), `connect`, `setMicMuted`, `setMuted`, `setVideoTrack`, `sendVideoFrame`, `createHudChannel`, `terminate`, `disconnect`, `cleanup`
- **Protocol types:** `SessionSpec`, `ThinkingLevel`, `FunctionBehavior`, `FunctionResponseScheduling`, `InteractionStatus`, `TurnCoverage`, `MediaResolution`, `SessionResumptionUpdate`, `ContextUpdatePayload`, `PageToolSpec`, `ToolTimingEvent`, `SandboxStepEvent`, `SandboxArtifactEvent`, `GroundingMetadataEvent`
- **Dec 2026 Dual-Surface `WebmcpToolHost` (`window.toolManager` + `ToolSource` / `document.modelContext`):**
  - Methods: `mount(defs, options?)` (registers + `waitForToolsUntil` + `pagehide`/`beforeunload` auto-`close()`, returning `{ ready, dispose, unmount }`), `waitForToolsUntil(promise)`, `register(defs)`, `unregister(names)`, `unregisterAll()`, `close()`, `isRegistered(name)`, `list()`, `call(name, args, signal, caller?)`, `callWithOutput(name, args, signal, caller?)`
  - Events & Diagnostics: `'change'`, `'running'`, `'call'` (`WebmcpCallEvent`), `'toolactivated'` / `'toolcancel'` (`WebmcpLifecycleEvent` with `toolName` and `caller: 'live' | 'app' | 'external'`); `diagnostics: WebmcpDiagnostics` (`surface: 'window.toolManager' | 'document.modelContext' | 'fallback'`, `execMethod: 'Tool.execute()' | 'executeTool()' | null`, `schemaType`, `argsForm`, `firstError`, `dropped`, `conflicts`)
  - Types & helpers: `detectWebmcpSurface(doc?, win?)`, `nativeModelContext(doc?, win?)`, `ToolManagerLike`, `ToolManagerRegisterToolOptions`, `ToolSourceLike`, `ToolSourceConstructor`, `ToolSourceOptions`, `ModelContextLike`, `ToolManagerToolDescriptor`, `LegacyModelContextToolDescriptor`, `WebmcpNaturalLanguageProperties`, `WebmcpUserInteractionCallback`, `WebmcpSurface`, `WebmcpExecMethod`, `DetectedWebmcpSurface`, `WebmcpSurfaceInit`, `WebmcpToolDefinition` (`name`, `title`, `description`, `inputSchema`, `outputSchema`, `behavior`, `readOnly`, `consequential`, `untrusted`, `debugging`, `exposedToOrigins`, `composedUnderAncestorOrigins`, `exposedTo`, `coalesceInFlight`, `execute`), `WebmcpToolExecutionOutput` (`result`, `imageDataUrl`, `scheduling`, `willContinue`), `WebmcpToolError`, `WebmcpCallEvent`, `WebmcpLifecycleEvent`, `canonicalJSON`
- **Auth, Media & UI helpers:** `fetchAuthConfig`, `DEFAULT_AUTH_CONFIG_ENDPOINT`, `AuthConfig`, `fetchWebSocketTicket`, `appendTicketToUrl`, `WebSocketTicketError`, `PcmMic` (`start`, `stop(PcmMicStopOptions?)`, `toggle`, `setSoftMuted`, `PcmMicCallbacks.onAudioStreamEnd`/`workletUrl`, `PCM_PROCESSOR_WORKLET_SOURCE`, `createPcmCaptureContext`), `PcmPlayer` (`init`, `feed`, `flushAndInterrupt`, `setMuted`, `analyser`), `Fmp4Player` (`isAttached`, `attach`, `setCodec`, `appendChunk`, `flushAndAbort`, `notifyTurnComplete`, `getTelemetry`, `destroy`, `Fmp4PlayerCallbacks.onWarning`/`onError`), `VisionCapture` (`toggleCamera`, `toggleScreenShare`, `stopAll`), `canvasToJpegBase64`, `prepareAvatarImage(string | Blob)` (`AVATAR_PORTRAIT` `704x1280`, `AVATAR_LANDSCAPE` `1280x704`), `resizeToMaxDimension(string | Blob)`, `TranscriptAssembler` (`setToolCallResult`), `RollingCaptionAssembler`, `syncTranscriptLog`, `syncRollingCaptions`, `getSpeakerLabel`, `VisualHudChannel`, `ChimeSynth`, `MODEL_GEMINI_3_8_LIVE`, `MODEL_GEMINI_LIVE_1`, `MODEL_GEMINI_LIVE_DUPLEX_1`, `MODEL_GEMINI_4_LIVE`, `DEFAULT_VERTEX_AI_MODEL`, `DEFAULT_GEMINI_API_MODEL`, `DEFAULT_MODEL`, `PRESET_AVATARS`, `PREBUILT_VOICES`, `defaultVoiceForAvatar`, `presetAvatarImageUrl`

### `@ghchinoy/livebridge/lit` (`lit ^3.0.0` optional peer)

- `LiveSessionController` (wraps `LiveSession`, mirrors getters including `isConnecting` + `connect`, `attachVideoElement`, `toggleMic`, `toggleMute`, `toggleCamera`, `toggleScreenShare`, `sendText`, `sendVideoFrame`, `updateContext`, `sendAudioStreamEnd`, `clearWarning`, `terminate`, `disconnect`)
- Granular controllers: `LiveSocketController`, `PcmMicController`, `PcmPlayerController`, `Fmp4PlayerController`, `VisionCaptureController`

---

## 4. Environment Variables

| Variable | Package | Purpose |
| :--- | :--- | :--- |
| `GOOGLE_CLOUD_PROJECT` | `livebridge` / `managedagent` | Vertex AI project ID (`us-central1` Live Bidi + `ModeAvatar`; `global` Managed Agents fallback). |
| `GEMINI_API_KEY` / `GOOGLE_API_KEY` | `livebridge` / `managedagent` | Gemini Developer API key (`v1beta` `gemini-live-1` default, `gemini-4-live`, `gemini-3.8-live`, Interactions `gemini-live-duplex-1`, `/v1beta/credentials`). |
| `GOOGLE_GENAI_USE_VERTEXAI` | `livebridge` | Set `"false"` to prefer `GEMINI_API_KEY` even when `GOOGLE_CLOUD_PROJECT` is set. |
| `GEMINI_LIVE_MODEL` | `livebridge` | Explicit model override (otherwise `gemini-3.8-live` on Vertex AI, `gemini-live-1` on Gemini Developer API `v1beta`). |
| `ALLOWED_ORIGINS` | `livebridge` | Comma-separated `scheme://host[:port]` allowlist for `NewOriginPolicyFromEnv()`. |
| `WEBMCP_OT_TOKEN` | `livebridge` | Comma/whitespace-separated Origin Trial tokens emitted by `NewWebmcpHeadersFromEnv()`. |
| `IAP_AUDIENCE` | `livebridge/auth` | Expected Google Cloud IAP JWT `aud` claim for `NewIAPAuthenticatorFromEnv()`. |
| `TICKET_HMAC_SECRET` | `livebridge/auth` | Shared HMAC-SHA256 signing key read by `NewTicketStoreFromEnv()` (required in multi-instance Cloud Run with `--session-affinity`; inject via Secret Manager). |
| `ALLOWED_HOSTS` | `livebridge/auth` | Additional hostnames / `*.domain` wildcards permitted by `NewHostGuardFromEnv()`. |
| `GEMINI_FILES_BASE_URL` | `livebridge/managedagent` | Optional base URL override for `v1beta` environment file downloads and credentials. |
