// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package livebridge provides a reusable, credential-isolated WebSocket
// switchboard, configuration builder, and HTTP handler kit between browser
// voice/avatar clients and the Gemini Live Bidi API.
//
// Credentials (Google Cloud ADC via GOOGLE_CLOUD_PROJECT or a Gemini Developer
// API key via GEMINI_API_KEY) remain exclusively on the Go server via
// [ClientPool]. Browsers connect over a local or application WebSocket route
// using the paired @ghchinoy/livebridge TypeScript client (or the embedded
// single-binary bundle in [github.com/ghchinoy/livebridge/browser]).
//
// # HTTP WebSocket Handlers
//
// Choose between a server-locked session spec and a policy-gated dynamic spec:
//
//   - [NewFixedHandler] upgrades browser WebSockets and dials Gemini Live using
//     a server-defined [SessionSpec] with zero client configuration overrides.
//   - [NewDynamicHandler] accepts an initial JSON [SessionSpec] from the
//     browser (bounded by [DefaultInitialConfigTimeout] and
//     [MaxInitialConfigBytes]), merges it against a server base spec under a
//     safe-by-default [ClientOverridePolicy] ([MergeSessionSpecWithPolicy]),
//     and enforces model/location allowlists before dialing.
//
// Both handlers enforce [OriginPolicy] on WebSocket upgrades and pair cleanly
// with [NewHTTPServer] and [WebmcpHeaders].
//
// # Configuration & Switchboard
//
//   - [BuildConnectConfig] translates a [SessionSpec] into a validated
//     *genai.LiveConnectConfig, enforcing Gemini Live invariants pre-dial
//     ([VIDEO]-only modality for [ModeAvatar], PNG/JPEG aspect-ratio checks via
//     [ValidateCustomAvatarDimensions], model-gated [SessionSpec.ProactiveAudio],
//     [SessionSpec.ThinkingBudget]/[SessionSpec.ThinkingLevel] validation, and
//     context window compression).
//   - [Bridge] owns the bidirectional WebSocket ↔ Gemini Live pump with
//     serialized writes ([SafeConn]), graceful farewell coordination
//     ([TerminateGate]), fMP4 codec sniffing ([SniffMP4]), session duration
//     caps ([DefaultSessionCap]), privacy-safe session telemetry
//     ([Bridge.Stats], [SessionStats], [BridgeConfig.OnSessionEnd]), and
//     idempotent dual-socket teardown ([Bridge.Shutdown]).
//
// # Tools & Proactive Alerts
//
//   - [FuncRegistry] registers server-side Gemini Live function declarations
//     and Go handlers (including NON_BLOCKING [FuncSpec] tools and multimodal
//     [ToolResponseMeta] responses). [ToolRunner] executes server tools and
//     relays allowlisted WebMCP browser tools ([DeclarationsFromPageTools])
//     with optional same-turn visual grounding ([VisualResultInlineParts]).
//   - [AlertBus] (alias for [AlertBusOf][Alert]) fans out background
//     operational notifications to active sessions without blocking publishers,
//     and [FormatUntrustedAlert] wraps untrusted alert payloads in randomized
//     delimiter blocks to harden against prompt injection.
//
// # Subpackages
//
//   - [github.com/ghchinoy/livebridge/browser] embeds the compiled
//     @ghchinoy/livebridge ES module for zero-Node single-binary Go apps.
//   - [github.com/ghchinoy/livebridge/auth] provides zero-trust IAP JWT
//     verification, single-use WebSocket tickets, DNS-rebinding guards, and
//     per-IP / concurrency limits.
//   - [github.com/ghchinoy/livebridge/managedagent] bridges live sessions to
//     stateful Gemini Managed Agents sandboxes and write-only credentials.
//   - [github.com/ghchinoy/livebridge/interactions] brokers direct browser
//     WebRTC sessions against the Gemini Live Interactions API.
package livebridge
