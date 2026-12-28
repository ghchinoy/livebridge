# Deployment & Security Hardening Guide

Production deployment patterns, zero-trust authentication middleware, and VPC-scoped Managed Agent sidecar architecture for **`github.com/ghchinoy/livebridge`**.

> **Diátaxis navigation**
>
> - **Tutorial (First 60 Seconds):** [Quickstart](../README.md#quickstart)
> - **Explanation & Decision Guide:** [Developer Guide](developers-guide.md)
> - **How-To Guides (Copy-Paste Patterns):** [Recipes](recipes.md) · **Deployment & Hardening:** *You are here*
> - **Reference (Framing & Close Codes):** [Wire Protocol & API Reference](wire-protocol.md)

## Contents

- [1. Deployment Topologies at a Glance](#1-deployment-topologies-at-a-glance)
- [2. Containerizing `livebridge` Apps](#2-containerizing-livebridge-apps)
- [3. Deploying to Cloud Run (`deploy/cloudrun`)](#3-deploying-to-cloud-run-deploycloudrun)
- [4. Zero-Trust Authentication & Quota Guardrails (`livebridge/auth`)](#4-zero-trust-authentication--quota-guardrails-livebridgeauth)
- [5. WebMCP Security & Origin Trial Headers (`WebmcpHeaders`)](#5-webmcp-security--origin-trial-headers-webmcpheaders)
- [6. Managed Agents: Write-Only Credentials & Self-Hosted VPC Sidecars](#6-managed-agents-write-only-credentials--self-hosted-vpc-sidecars)
- [7. Production Observability & Privacy-Safe Telemetry](#7-production-observability--privacy-safe-telemetry)
- [8. Production Hardening Checklist](#8-production-hardening-checklist)

---

## 1. Deployment Topologies at a Glance

| Topology | Primary Auth & Network Boundary | Reference Assets |
| :--- | :--- | :--- |
| **Cloud Run Public / CORS** | `OriginPolicy` (`ALLOWED_ORIGINS`) + `IPRateLimiter` + `SessionCap` + `WebmcpHeaders`; Vertex AI ADC (`roles/aiplatform.user`) or `GEMINI_API_KEY` in Secret Manager | [`deploy/cloudrun/Dockerfile`](../deploy/cloudrun/Dockerfile), [`deploy/cloudrun/deploy.sh`](../deploy/cloudrun/deploy.sh) |
| **Cloud Run Zero-Trust (IAP + Tickets)** | Google Cloud IAP (`IAPAuthenticator`) on HTTP + `POST /api/ticket` (`TicketStore` single-use HMAC-SHA256) for `wss://.../ws?ticket=` upgrade | [`auth/iap.go`](../auth/iap.go), [`auth/ticket.go`](../auth/ticket.go), [`deploy/cloudrun/deploy.sh`](../deploy/cloudrun/deploy.sh) |
| **Cloud Run + Self-Hosted Managed Agent Sidecar** | Multi-container service pairing `livebridge` ingress with `gemini-api environments connect` (`mode: self_hosted`) over Serverless VPC Access / Direct VPC | [`deploy/cloudrun/service.sidecar.yaml`](../deploy/cloudrun/service.sidecar.yaml), [`managedagent/credentials.go`](../managedagent/credentials.go) |
| **Local Loopback / CLI Companion** | `LoopbackAddr` (`127.0.0.1:<port>`) + `HostGuard` (`421` DNS-rebinding defense) + `LoopbackBootstrap` (`?bootstrap=<hex>` → `HttpOnly; SameSite=Strict` cookie) | [`auth/loopback.go`](../auth/loopback.go), [`auth/limits.go`](../auth/limits.go) |

---

## 2. Containerizing `livebridge` Apps

[`deploy/cloudrun/Dockerfile`](../deploy/cloudrun/Dockerfile) provides a reusable two-stage build:

1. **Builder (`golang:1.26`):** Compiles a static binary (`CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w"`) configured via `ARG APP_DIR=examples/01-minimal-voice` and `ARG APP_PKG=.`, with a pre-build `go list` guard that fails fast if the target package is not `package main`.
2. **Runtime (`gcr.io/distroless/static-debian12:nonroot`):** Runs as `USER nonroot:nonroot` (`65532:65532`), includes Mozilla CA certificates for TLS connections to `*.googleapis.com` and Metadata Server ADC, and exposes port `8080`.
3. **Optional Frontend Stage:** Zero-Node apps embedding [`github.com/ghchinoy/livebridge/browser`](../browser/) need no Node toolchain. Apps with a Vite/Lit/React `frontend/` (both standalone apps with a local `package-lock.json` and monorepo workspace examples like `examples/02-avatar-desk/frontend`) can uncomment the `node:22-slim` stage in [`Dockerfile`](../deploy/cloudrun/Dockerfile) and embed or copy `frontend/dist`.

Always create your Go `*http.Server` with `livebridge.NewHTTPServer(addr, handler)` rather than setting `ReadTimeout` or `WriteTimeout`: standard HTTP read/write deadlines sever 10-minute WebSocket streams, while `NewHTTPServer` applies slowloris `ReadHeaderTimeout: 10s`, `IdleTimeout: 120s`, and `MaxHeaderBytes: 64 KiB` without truncating upgraded WebSockets.

---

## 3. Deploying to Cloud Run (`deploy/cloudrun`)

[`deploy/cloudrun/deploy.sh`](../deploy/cloudrun/deploy.sh) automates least-privilege provisioning and deployment:

```bash
# Preview every gcloud command safely with --dry-run
GOOGLE_CLOUD_PROJECT=my-gcp-project \
  ALLOWED_ORIGINS="https://voice.example.com" \
  ALLOWED_HOSTS="voice.example.com,my-svc-hash.a.run.app" \
  ./deploy/cloudrun/deploy.sh \
    --source examples/01-minimal-voice \
    --dry-run
```

Key Cloud Run invariants enforced by `deploy.sh`:

1. **900-second request timeout (`--timeout=900`):** `livebridge` enforces a proactive `DefaultSessionCap` of `9m55s` (+ `DefaultSessionCapGrace` `2s`) before Gemini Live's 10-minute connection limit. Cloud Run defaults to `300s`, which would drop sessions mid-conversation; `--timeout=900` leaves comfortable headroom.
2. **Session affinity (`--session-affinity`):** Keeps browser HTTP requests (`POST /api/ticket`, `/api/artifacts/...`) and WebSocket upgrades pinned to the same Cloud Run instance.
3. **Least-privilege IAM:** Creates a dedicated runtime service account (`livebridge-sa@<project>.iam.gserviceaccount.com`) granted only `roles/aiplatform.user` and per-secret `roles/secretmanager.secretAccessor` bindings (never `roles/editor` or project-wide secret access).
4. **Comma-safe env vars, `BIND_ADDR` / `ALLOWED_HOSTS`, backend routing & Secret Manager injection:** Uses `--set-env-vars="^@^..."` so comma-separated `ALLOWED_ORIGINS` and `ALLOWED_HOSTS` values are preserved, sets `BIND_ADDR=:${PORT}` so containers bind externally, configures `ALLOWED_HOSTS` (defaulting to hosts parsed from `ALLOWED_ORIGINS` plus `*.run.app` so `auth.HostGuard` does not return `421 Misdirected Request`; pin your exact `<service>-<hash>.a.run.app` or custom domain via `--allowed-hosts` in production), mounts `GEMINI_API_KEY`, `WEBMCP_OT_TOKEN`, and `TICKET_HMAC_SECRET` via `--set-secrets`, and automatically sets `GOOGLE_GENAI_USE_VERTEXAI=false` when `--gemini-api-key-secret` is provided without `--backend vertex` so `livebridge.NewClientPoolFromEnv` routes Live sessions to Gemini Developer API.
5. **Fail-fast source validation:** When `--image` is omitted, `deploy.sh` rejects `--source` directories that lack both a `Dockerfile` and a `package main` Go file.

See [`deploy/cloudrun/README.md`](../deploy/cloudrun/README.md) for full flag documentation.

---

## 4. Zero-Trust Authentication & Quota Guardrails (`livebridge/auth`)

[`github.com/ghchinoy/livebridge/auth`](../auth/doc.go) provides composable `http.Handler` middlewares that wrap `livebridge.NewFixedHandler` or `livebridge.NewDynamicHandler` without coupling authentication to Gemini Live's WebSocket switchboard.

### 4a. Cloud Run with IAP & Single-Use WebSocket Tickets

Browser `WebSocket` constructors cannot attach custom `Authorization` or `X-Goog-IAP-JWT-Assertion` headers during the upgrade handshake. When IAP protects the origin or when a frontend exchanges an authenticated HTTP session for a WebSocket connection, pair `IAPAuthenticator` with `TicketStore`:

1. Browser calls `POST /api/ticket` (authenticated by IAP via `X-Goog-IAP-JWT-Assertion`) and receives `{"ticket":"<payload>.<sig>","expiresAt":"..."}` with `Cache-Control: no-store`.
2. Browser immediately opens `wss://host/ws?ticket=<token>`.
3. `TicketStore.Authenticate` verifies the HMAC-SHA256 signature in constant time, checks expiry (`DefaultTicketTTL = 60s`), and atomically consumes the nonce (`DefaultMaxPendingTickets = 10000`) so any replay fails with `auth.ErrTokenReplayed` (`401 Unauthorized`).

For most Go apps, `auth.NewServerGuardFromEnv()` wires all four layers (`HostGuard`, `IPRateLimiter`, `LoopbackBootstrap` locally or `IAPAuthenticator` + `TicketStore` in Cloud Run, and `SessionCap`) plus fail-closed `BIND_ADDR` checks and `POST /api/ticket` / `GET /api/bootstrap` routes in ~10 lines:

```go
guard, err := auth.NewServerGuardFromEnv(auth.ServerGuardConfig{
	MaxConcurrentSessions:      100,
	RequireTicketSecretWithIAP: true, // Fail closed on Cloud Run if TICKET_HMAC_SECRET is unset
})
if err != nil {
	log.Fatal(err)
}
addr, err := guard.ResolveBindAddr(os.Getenv("PORT"))
if err != nil {
	log.Fatal(err)
}
guard.PrintStartupNotice(os.Stderr, "Live App", addr)

mux := http.NewServeMux()
guard.MountAuthRoutes(mux) // POST /api/ticket (IAP+ticket) or GET /api/bootstrap (loopback)
mux.Handle("GET /ws", guard.ProtectWS(wsHandler)) // RateLimit -> Auth -> SessionCap -> wsHandler
mux.Handle("/", livebridge.WebmcpHeaders(livebridge.NewWebmcpHeadersFromEnv(), guard.ProtectHTTP(uiHandler)))
log.Fatal(livebridge.NewHTTPServer(addr, guard.GuardMux(mux)).ListenAndServe())
```

For fine-grained manual wiring, you can also compose each `auth` primitive directly:

```go
package main

import (
	"log"
	"net/http"
	"os"

	"github.com/ghchinoy/livebridge"
	"github.com/ghchinoy/livebridge/auth"
)

func main() {
	clients, err := livebridge.NewClientPoolFromEnv()
	if err != nil {
		log.Fatal(err)
	}

	iapAuth, err := auth.NewIAPAuthenticatorFromEnv() // reads IAP_AUDIENCE
	if err != nil {
		log.Fatal(err)
	}
	tickets, err := auth.NewTicketStoreFromEnv() // reads TICKET_HMAC_SECRET (fails closed if unset)
	if err != nil {
		log.Fatal(err)
	}
	rateLimiter := auth.NewIPRateLimiter(auth.RateLimitConfig{
		TrustProxyHeaders: true, // Cloud Run / Cloud Load Balancing appends client IP
		TrustedProxyHops:  1,
	})
	sessionCap := auth.NewSessionCap(auth.DefaultMaxConcurrentSessions) // 100
	origins := livebridge.NewOriginPolicyFromEnv()

	wsHandler := livebridge.NewDynamicHandler(livebridge.DynamicHandlerConfig{
		Connector:    clients,
		OriginPolicy: origins,
	})

	mux := http.NewServeMux()
	// Step 1: Exchange IAP identity for a single-use 60s WebSocket ticket.
	mux.Handle("POST /api/ticket",
		rateLimiter.Middleware(iapAuth.Middleware(tickets.IssueHandler(nil))),
	)
	// Step 2: Accept either direct IAP headers (non-browser clients) or ?ticket=.
	wsAuth := auth.AnyAuthenticator(iapAuth, tickets)
	mux.Handle("GET /ws",
		rateLimiter.Middleware(auth.Middleware(wsAuth, sessionCap.Middleware(wsHandler))),
	)
	// Step 3: Serve UI behind IAP + WebMCP security/Origin-Trial headers.
	ui := livebridge.WebmcpHeaders(
		livebridge.NewWebmcpHeadersFromEnv(),
		iapAuth.Middleware(http.FileServer(http.Dir("dist"))),
	)
	mux.Handle("/", rateLimiter.Middleware(ui))

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Fatal(livebridge.NewHTTPServer(":"+port, mux).ListenAndServe())
}
```

On the browser side, pass `ticketEndpoint` to `session.connect()` so `LiveSession` automatically posts to `/api/ticket` and attaches `?ticket=` on every connect or reconnect:

```ts
import { LiveSession } from '@ghchinoy/livebridge';

const session = new LiveSession({ mode: 'audio' });
await session.connect({
  mode: 'audio',
  endpoint: '/ws',
  ticketEndpoint: '/api/ticket',
});
```

> [!IMPORTANT]
> **Multi-Instance Cloud Run Notes:**
> - `TicketStore` tracks unconsumed single-use nonces in process memory. Deploy with `--session-affinity` (set automatically by `deploy.sh`) and inject a shared `TICKET_HMAC_SECRET` via Secret Manager so `POST /api/ticket` and `GET /ws?ticket=` land on the same instance.
> - `livebridge.AlertBus` broadcasts within a single Go process. If scaling across multiple instances with webhook-driven proactive alerts, back the publisher with Cloud Pub/Sub or Redis so every instance receives each alert.

### 4b. Local Loopback & CLI Companion Daemons

For local developer tools, desktop companions, or Tailscale-reachable agents running on a user's workstation, combine three primitives from [`auth/loopback.go`](../auth/loopback.go) with `IPRateLimiter` and `SessionCap`:

1. **`auth.LoopbackAddr(port)`:** Binds `127.0.0.1:<port>` instead of `:port` (`0.0.0.0`), preventing accidental LAN exposure.
2. **`auth.HostGuard` (`NewHostGuardFromEnv()`):** Blocks DNS-rebinding attacks (`421 Misdirected Request`) by permitting only `localhost`, IP literals (`127.0.0.1`, `::1`), `*.ts.net` MagicDNS names (when `AllowTailscale: true`), and explicit `ALLOWED_HOSTS` entries.
3. **`auth.LoopbackBootstrap`:** Generates a 32-byte `crypto/rand` one-time startup URL (`?bootstrap=<hex>`). Visiting it in a browser atomically burns the token, sets an `HttpOnly; SameSite=Strict` cookie (`livebridge_session`), adds `Referrer-Policy: no-referrer` and `Cache-Control: no-store`, and redirects via `303 See Other` to `/` so the token never lingers in browser history.

```go
addr := auth.LoopbackAddr(os.Getenv("PORT")) // "127.0.0.1:8080"
hostGuard := auth.NewHostGuardFromEnv()
bootstrap := auth.NewLoopbackBootstrap(auth.LoopbackBootstrapConfig{})
rateLimiter := auth.NewIPRateLimiter(auth.RateLimitConfig{}) // TrustProxyHeaders: false
sessionCap := auth.NewSessionCap(16)

// Print the single-use URL directly to stderr for the local operator; never emit bootstrap tokens to shared structured logs.
fmt.Fprintf(os.Stderr, "Open local UI: %s\n", bootstrap.BootstrapURL("http://"+addr))

// Scope SessionCap to the WebSocket route only so parallel static asset loads never consume session slots.
mux.Handle("GET /ws", sessionCap.Middleware(wsHandler))

protected := hostGuard.Middleware(
	rateLimiter.Middleware(
		bootstrap.Middleware(mux),
	),
)
log.Fatal(livebridge.NewHTTPServer(addr, protected).ListenAndServe())
```

---

## 5. WebMCP Security & Origin Trial Headers (`WebmcpHeaders`)

When browser clients register page tools via `@ghchinoy/livebridge`'s `WebmcpToolHost`, wrap your HTML/asset handler with [`livebridge.WebmcpHeaders`](../security.go):

- **`Permissions-Policy: tools=(self)` (`DefaultWebmcpPermissionsPolicy`) / `tool-composition=(self)` (`ToolCompositionPermissionsPolicy`):** Restricts cross-origin `<iframe>` embeds from accessing `document.modelContext` (Chrome 154–159) or composing tools across origins (W3C WebMCP PR #433). If an upstream proxy already sets `Permissions-Policy`, `WebmcpHeaders` appends the directive rather than overwriting existing directives.
- **Dynamic `Origin-Trial` headers (`WEBMCP_OT_TOKEN`):** `livebridge.NewWebmcpHeadersFromEnv()` parses comma- or whitespace-separated tokens from `WEBMCP_OT_TOKEN` and emits one `Origin-Trial` response header per token, allowing a single container image to serve both `*.run.app` staging URLs and custom production domains without rebuilding HTML.
- **Strict Content Security Policy (AudioWorklet & Media):** By default, `PcmMic` loads its AudioWorklet processor from a short-lived `blob:` URL (requiring `worker-src 'self' blob:` or `script-src 'self' blob:`), and `Fmp4Player` / `prepareAvatarImage` use `media-src 'self' blob:` / `img-src 'self' data: blob:`. For strict CSP deployments without `blob:` workers, Zero-Node Go servers can mount the embedded worklet in one line (`mux.Handle("GET /pcm-processor.js", browser.WorkletHandler())`) and bundler apps can serve `PCM_PROCESSOR_WORKLET_SOURCE` from a same-origin static route, then pass `workletUrl: '/pcm-processor.js'` to `new LiveSession({ workletUrl })` or `new PcmMic({ workletUrl })`.

---

## 6. Managed Agents: Write-Only Credentials & Self-Hosted VPC Sidecars

Pairing `livebridge` with [`github.com/ghchinoy/livebridge/managedagent`](../managedagent/doc.go) keeps shell execution and third-party API secrets completely off the public voice/avatar server:

1. **Write-Only Egress Credentials (`CredentialsStore`):** Register GitHub PATs, bearer tokens, or OAuth2 refresh tokens via `GenAICredentialsClient` (`CreateBearer`, `CreateEnvVar`, `CreateOAuth2`) and wire them into sandbox environments with `managedagent.BuildCredentialEnvironment(managedagent.CredentialEnvironmentConfig{...})`. `BearerCredentialInput`, `EnvCredentialInput`, and `OAuth2CredentialInput` implement `slog.LogValuer`, `String()`, and `GoString()` to redact secret material automatically.
2. **Self-Hosted Environment Sidecar (`deploy/cloudrun/service.sidecar.yaml`):** When Managed Agents need access to private VPC databases, internal gRPC services, or on-premises MCP servers, build the `gemini-api-cli` sidecar image with [`deploy/cloudrun/Dockerfile.sidecar`](../deploy/cloudrun/Dockerfile.sidecar) and run `gemini-api environments connect --environment $(MANAGED_AGENT_ENVIRONMENT_ID) --mode self_hosted` as a Cloud Run sidecar container alongside `livebridge`:
   - `run.googleapis.com/container-dependencies` ensures `managed-agent-env` starts before the `livebridge` ingress container.
   - `run.googleapis.com/vpc-access-connector` + `private-ranges-only` egress keeps private traffic inside your VPC while allowing the sidecar to maintain its outbound session to the Managed Agents control plane.
   - The `livebridge` container sets `GOOGLE_GENAI_USE_VERTEXAI=false` alongside `GEMINI_API_KEY` (so `livebridge.NewClientPoolFromEnv` and `managedagent.NewGenAIRunnerFromEnv` consistently use Gemini Developer API) and uses a `tcpSocket` startup probe on port `8080`.
   - All secrets (`GEMINI_API_KEY`, `TICKET_HMAC_SECRET`, `WEBMCP_OT_TOKEN`) are mounted via Secret Manager `secretKeyRef` entries with zero hardcoded credentials.
   - `managedagent.Coordinator` streams progress via `livebridge.AlertBus` (sanitized through `livebridge.FormatUntrustedAlert`) and exposes generated visual charts over `ArtifactStore.Handler()` with `X-Content-Type-Options: nosniff` and `Content-Security-Policy: default-src 'none'; img-src 'self'`.

---

## 7. Production Observability & Privacy-Safe Telemetry

Both transports expose privacy-safe lifecycle callbacks that emit structural counts, tool latencies (`execMs`), and session durations (`durationMs`) without ever recording prompts, transcripts, tool arguments, tool results, or credentials.

### WebSocket Deployments (`SessionStats` + `OnSessionEnd`)

Wire `BridgeConfig.OnSessionEnd` (handler-wide) or `SessionHooks.OnSessionEnd` (per-session via `SessionSetup`) to export `livebridge.SessionStats` to Cloud Logging or Prometheus on every `Bridge.Shutdown`:

```go
wsHandler := livebridge.NewDynamicHandler(livebridge.DynamicHandlerConfig{
	Connector:    clients,
	OriginPolicy: origins,
	Bridge: livebridge.BridgeConfig{
		OnSessionEnd: func(stats livebridge.SessionStats) {
			slog.Info("ws_session_end",
				"turns", stats.Turns,
				"interruptedTurns", stats.InterruptedTurns,
				"toolCalls", stats.ToolCalls,
				"toolCancellations", stats.ToolCancellations,
				"toolCounts", stats.ToolCounts,
				"durationMs", stats.DurationMs,
			)
		},
	},
	SessionSetup: func(ctx context.Context, r *http.Request, spec livebridge.SessionSpec) (livebridge.SessionHooks, error) {
		return livebridge.SessionHooks{
			OnSessionEnd: func(stats livebridge.SessionStats) {
				// Optional request-scoped correlation (runs after BridgeConfig.OnSessionEnd).
				recordSessionMetrics(ctx, stats)
			},
		}, nil
	},
})
```

### Stateless Multi-Instance WebRTC Deployments (`interactions.WebRTCHandlerConfig`)

`interactions.NewWebRTCHandler` keeps zero per-session state in memory. Configure a shared `SessionSecret` (mounted from Secret Manager) so any Cloud Run replica can decrypt the session token's `CreatedAt` timestamp on `DELETE` and emit `durationMs` + `revoked`:

```go
webrtcHandler := interactions.NewWebRTCHandler(interactions.WebRTCHandlerConfig{
	SessionSecret: []byte(os.Getenv("SESSION_SECRET")),
	Registry:      reg,
	OnSessionStart: func(ev interactions.SessionStartEvent) {
		webrtcStarts.WithLabelValues(ev.Model, ev.Mode).Inc()
	},
	OnToolCall: func(ev interactions.ToolCallEvent) {
		webrtcToolLatencyMs.WithLabelValues(ev.Tool, strconv.FormatBool(ev.IsError), strconv.FormatBool(ev.TimedOut)).Observe(float64(ev.ExecMs))
	},
	OnSessionEnd: func(ev interactions.SessionEndEvent) {
		webrtcSessionDurationMs.WithLabelValues(ev.Mode, strconv.FormatBool(ev.Revoked)).Observe(float64(ev.DurationMs))
	},
})
```

---

## 8. Production Hardening Checklist

| Layer | Control | Verification |
| :--- | :--- | :--- |
| **HTTP Server** | Use `livebridge.NewHTTPServer` | `ReadHeaderTimeout: 10s`, `IdleTimeout: 120s`, no `ReadTimeout`/`WriteTimeout` |
| **Container** | `gcr.io/distroless/static-debian12:nonroot` | `USER nonroot:nonroot`, `CGO_ENABLED=0`, zero shell in runtime image |
| **Cloud Run** | `--timeout=900`, `--session-affinity` | Matches `DefaultSessionCap` (`9m55s`); pins `POST /api/ticket` + `/ws` |
| **Authentication** | `IAPAuthenticator` + `TicketStore` (or `LoopbackBootstrap`) | `auth.Middleware` fails closed (`500` on nil auth, `401` + `Cache-Control: no-store`) |
| **Origins & Hosts** | `OriginPolicy` (`ALLOWED_ORIGINS`) + `HostGuard` (`ALLOWED_HOSTS`) | Blocks cross-site WS (`403`) and DNS rebinding (`421`) |
| **WebMCP** | `WebmcpHeaders(NewWebmcpHeadersFromEnv(), ...)` | Emits `Permissions-Policy: tools=(self)` and `Origin-Trial` headers |
| **Quota & DoS** | `IPRateLimiter` (`TrustProxyHeaders: true` on Cloud Run) + `SessionCap` | Returns `429` / `503` with `Retry-After`; bounded LRU IP map |
| **Observability** | `SessionStats` (`OnSessionEnd`) + `WebRTCHandlerConfig` telemetry hooks | Exports `durationMs` / `execMs` / `timed_out` with shared `SessionSecret` and zero PII |
| **Secrets & Logs** | Secret Manager `--set-secrets` + `CredentialsStore` | Never log prompt/transcript text, JWTs, tickets, or bootstrap tokens |
