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

// Package browser embeds the compiled, zero-dependency @ghchinoy/livebridge ES
// module bundle so single-binary Go applications can serve LiveSession,
// LiveSocketClient, LiveWebRTCTransport, PcmMic, PcmPlayer, Fmp4Player,
// VisionCapture, and WebmcpToolHost directly without Node, npm, or a frontend
// bundler.
//
// # HTTP Serving & Caching
//
// Mount [Handler] on any Go [net/http.ServeMux] route and import it from plain
// HTML as an ES module:
//
//	mux := http.NewServeMux()
//	mux.Handle("GET /livebridge.js", browser.Handler())
//
//	// In index.html:
//	// <script type="module">
//	//   import { LiveSession } from '/livebridge.js';
//	// </script>
//
// [Handler] serves the embedded bundle with Content-Type
// "text/javascript; charset=utf-8", Cache-Control "no-cache", and a strong
// SHA-256 [ETag]. Repeat browser requests carrying a matching If-None-Match
// header receive an immediate 304 Not Modified response without re-transmitting
// the bundle body. Only GET and HEAD requests are permitted; other HTTP methods
// receive 405 Method Not Allowed with an Allow header.
//
// # Raw Access
//
//   - [JS] returns a defensive copy of the raw embedded ES module bytes for
//     custom asset pipelines, content hashing, or in-memory inspection.
//   - [ETag] returns the quoted SHA-256 ETag string computed once at package
//     initialization.
package browser
