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

// Package auth provides composable zero-trust HTTP and WebSocket upgrade
// authentication, DNS-rebinding defenses, loopback session bootstrapping, and
// quota guardrails for livebridge servers.
//
// All middlewares follow standard http.Handler composition conventions so
// deployments can assemble layered protection cleanly—either manually or via
// the one-line ServerGuard helper (NewServerGuardFromEnv):
//
//	guard, err := auth.NewServerGuardFromEnv()
//	addr, err := guard.ResolveBindAddr("8080")
//	guard.MountAuthRoutes(mux)
//	mux.Handle("GET /{$}", guard.ProtectHTTP(indexHandler))
//	mux.Handle("GET /ws/live", guard.ProtectWS(wsHandler))
//	srv := livebridge.NewHTTPServer(addr, guard.GuardMux(mux))
//
// # Public / Cloud Run Zero-Trust Deployments
//
//   - IAPAuthenticator verifies Google Cloud Identity-Aware Proxy JWT
//     assertions from the X-Goog-IAP-JWT-Assertion header (configured via
//     IAPConfig or the IAP_AUDIENCE environment variable).
//   - TicketStore issues short-lived, single-use HMAC-SHA256 WebSocket tickets
//     via POST /api/ticket (IssueHandler) and validates them on WebSocket
//     upgrade via ?ticket= or Authorization: Bearer headers while preserving
//     the originating Identity.Provider for cross-transport OwnerKey parity.
//   - OwnerKey and OwnerHash derive canonical provider-namespaced tenant keys
//     and filesystem-safe 16-hex SHA-256 directory prefixes from ctx.
//   - IPRateLimiter enforces bounded per-IP token-bucket rate limits without
//     unbounded memory growth under IP churn.
//   - SessionCap bounds concurrent active HTTP/WebSocket sessions with
//     panic-safe release.
//
// # Localhost / CLI Companion Deployments
//
//   - LoopbackAddr defaults server bindings to 127.0.0.1:<port> rather than
//     all interfaces.
//   - HostGuard mitigates DNS-rebinding attacks by permitting only localhost,
//     IP literals, optional *.ts.net MagicDNS names, and explicit ALLOWED_HOSTS
//     entries.
//   - LoopbackBootstrap issues a single-use ?bootstrap=<hex> URL that upgrades
//     to an HttpOnly, SameSite=Strict session cookie via 303 See Other.
package auth
