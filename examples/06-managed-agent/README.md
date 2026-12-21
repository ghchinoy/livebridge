# 06 · Managed Agent Voice (Standard Handler + `SessionSetup`)

Demonstrates wiring a stateful per-session `managedagent.Coordinator` into `livebridge.NewFixedHandler` via `managedagent.NewSessionSetup` — zero custom WebSocket handler boilerplate, isolated per-session `AlertBus`, pre-connect tool declarations, aligned `ToolTimeout` (`DefaultJobTimeout = 4m`), and automatic deferred `Coordinator.Close()`.

## Quickstart

```bash
export GEMINI_API_KEY="your-api-key"
go run .
```

By default, the server binds only to loopback (`127.0.0.1:8086`) and prints a single-use startup bootstrap URL to stderr:

```text
Open local UI: http://127.0.0.1:8086/?bootstrap=<one-time-hex-token>
```

Open that URL in your browser to redeem the one-time token into an `HttpOnly; SameSite=Strict` session cookie (`livebridge_session`), click **Start Voice**, and ask the assistant to write Python code, analyze data, or plot a chart in the Managed Agent sandbox.

## Security & Configuration

- **Loopback default:** Uses `auth.LoopbackAddr(port)` (`127.0.0.1:<PORT>`) by default. Set `LISTEN_ADDR` (for example `LISTEN_ADDR=:8086`) only when intentionally exposing the server behind a reverse proxy or load balancer.
- **DNS-rebinding defense:** Wrapped with `auth.NewHostGuardFromEnv()`, allowing `localhost`, IP literals, `*.ts.net`, and any comma-separated hosts in `ALLOWED_HOSTS`.
- **Authenticated routes & quota limits:** `GET /ws/live` and `GET /api/artifacts/{id}` require authentication via `livebridge/auth`, and `GET /ws/live` is additionally protected by `auth.IPRateLimiter` and `auth.SessionCap`.
- **Cloud Run / IAP mode:** When `IAP_AUDIENCE` is set, the server switches from `auth.LoopbackBootstrap` to `auth.IAPAuthenticator` + `auth.NewTicketStoreFromEnv()` (exposing `POST /api/ticket`; requires `TICKET_HMAC_SECRET`).

## Verify

```bash
go test -race -v .
```
