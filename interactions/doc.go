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

// Package interactions brokers browser WebRTC sessions against the public
// Gemini Live Interactions API (v1beta, gemini-live-duplex-1 and
// gemini-live-1) without ever exposing the server's API key to the browser.
//
// It complements the WebSocket switchboard in the parent package: media flows
// directly between the browser and Google over WebRTC, while this package
// owns the HTTPS control plane.
//
// # Components
//
//   - [Client] is a thin net/http client for POST /v1beta/interactions,
//     POST|DELETE /v1beta/interactions/{id}/auth_tokens, and the
//     POST /v1beta/interactions/{id}:webrtc SDP exchange.
//   - [BuildInteractionRequest] translates a [livebridge.SessionSpec] plus
//     [DuplexOptions] into a [CreateRequest] (store:false, array speech_config,
//     thinking_level guard, silent seeding, verbatim steering blocks, tools).
//   - [NewWebRTCHandler] returns an http.Handler that mirrors
//     [livebridge.NewDynamicHandler]'s security posture (OriginPolicy,
//     ClientOverridePolicy default-deny, AllowedModels, PageToolPolicy).
//
// # HTTP routes
//
// [NewWebRTCHandler] matches routes by the final path segment, so it can be
// mounted anywhere (directly on a ServeMux or behind http.StripPrefix).
// Mount the same handler on both the base path and the base path plus a
// trailing slash:
//
//	h := interactions.NewWebRTCHandler(cfg)
//	mux.Handle("/api/live/duplex", h)
//	mux.Handle("/api/live/duplex/", h)
//
//	POST   <base>            create a session (SDP proxy or direct-token mode)
//	POST   <base>/reconnect  warm WebRTC reconnect on the same interaction
//	POST   <base>/tools      relay a server-side FuncRegistry tool call
//	DELETE <base>            revoke the session's upstream auth_token
//
// Any path whose last segment is neither "reconnect" nor "tools" is treated
// as <base>.
//
// # Session tokens
//
// Every successful create returns an opaque sessionToken. It is an
// authenticated-encrypted (AES-256-GCM, key derived from the configured
// secret with HMAC-SHA256) envelope bound to the interaction ID, the upstream
// auth token, the authenticated subject (if any), and an expiry. Browsers
// present it as "Authorization: Bearer <sessionToken>" or, when the handler is
// wrapped in livebridge/auth.Middleware (which owns the Authorization header),
// as "X-Livebridge-Session: <sessionToken>". Set
// [WebRTCHandlerConfig.SessionSecret] to a stable secret when running more
// than one instance.
//
// # Logging and Telemetry
//
// Nothing in this package logs API keys, auth tokens, session tokens,
// prompts, SDP bodies, tool arguments, tool results, or transcripts; only
// counts, lengths, durations, status codes, and field names are logged via
// log/slog. Configure [WebRTCHandlerConfig.OnSessionStart],
// [WebRTCHandlerConfig.OnToolCall], and [WebRTCHandlerConfig.OnSessionEnd]
// to export privacy-safe lifecycle metrics (including stateless elapsed
// DurationMs computed from the encrypted session token) to Prometheus or
// Cloud Logging across stateless replicas.
package interactions
