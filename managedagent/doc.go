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

// Package managedagent bridges stateless Gemini Live voice and talking-avatar
// sessions ([github.com/ghchinoy/livebridge.Bridge], [github.com/ghchinoy/livebridge.FuncRegistry],
// and [github.com/ghchinoy/livebridge.AlertBus]) to stateful Gemini Managed
// Agents (such as antigravity-preview-09-2026 or custom saved agents) over the
// v1beta Interactions, Environment Files, and Credentials APIs.
//
// Key capabilities:
//   - [Runner] and [GenAIRunner] stream Managed Agent SSE steps, chain multi-turn
//     sandbox state via EnvironmentID and PreviousInteractionID, and auto-discover
//     newly generated PNG/JPEG charts with path-traversal validation, size caps
//     ([DefaultMaxArtifactBytes]), and image header verification.
//   - [Coordinator] registers sandbox tools onto a [github.com/ghchinoy/livebridge.FuncRegistry]
//     (supporting v0.3.0+ NON_BLOCKING execution and inline FunctionResponse.Parts
//     visual grounding), publishes prompt-injection-hardened progress and
//     completion summaries to [github.com/ghchinoy/livebridge.AlertBus] via
//     [github.com/ghchinoy/livebridge.FormatUntrustedAlert], and serves bounded
//     in-memory artifacts over HTTP via [ArtifactStore].
//   - [CredentialsStore] and [GenAICredentialsClient] manage write-only
//     v1beta/credentials references on the Managed Agents egress proxy so zero
//     third-party secret values ever reside on or get logged by a livebridge server.
package managedagent
