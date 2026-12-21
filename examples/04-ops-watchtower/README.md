# 04 · Ops Watchtower (Lit 3 + WebMCP Visual Canvas Relay + AlertBus)

Showcases the full agentic surface of **`github.com/ghchinoy/livebridge`** and **`@ghchinoy/livebridge/lit`**.

1. **Lit 3 Reactive Controller (`LiveSessionController`):** Declarative `<ops-watchtower-app>` custom element powered by `@ghchinoy/livebridge/lit`.
2. **Browser WebMCP Page Tools with Same-Turn Multimodal Vision (`SeeVisualResults: true`):** `inspect_topology` and `set_node_status` repaint an HTML5 `<canvas>` and return a JPEG snapshot (`imageDataUrl`). `livebridge.ToolRunner` embeds that JPEG directly inside `FunctionResponse.Parts` so Gemini sees the updated diagram in the same turn before speaking.
3. **Proactive Multi-Tab Operational Alerts (`AlertBus` + `FormatUntrustedAlert` + `ChimeSynth`):** `POST /api/incident` buffers pre-session alerts and fans out live alerts across all open tabs with prompt-injection delimiters and non-overlapping Web Audio chimes (`deferPlayback`).

## Quickstart

One-time setup from the repository root (installs workspace dependencies and builds `@ghchinoy/livebridge` into `./dist/`):

```bash
npm install && make bundle
```

Then run the backend and Vite frontend from `examples/04-ops-watchtower`:

```bash
# Terminal 1: Go backend (:8084)
export GOOGLE_CLOUD_PROJECT="your-gcp-project"
go run .

# Terminal 2: Vite dev server (:5175, proxies /ws & /api to :8084)
cd frontend && npm run dev
```

Open <http://localhost:5175> (try opening two tabs!), click **Connect Copilot**, then:
- Click **Simulate Incident Webhook** to trigger `POST /api/incident` -> `AlertBus` -> `ChimeSynth` + spoken alert summary.
- Say *"Mark `payments-db` degraded on the topology canvas and confirm how the diagram looks now."*

### Opt-In Single-Use Ticket Auth (`POST /api/ticket`)

To enable `auth.TicketStore` protection paired with `LiveSession.connect({ ticketEndpoint: '/api/ticket' })`, set `TICKET_HMAC_SECRET` (or `ENABLE_TICKET_AUTH=1` with `TICKET_HMAC_SECRET`):

```bash
export TICKET_HMAC_SECRET="replace-with-a-random-32-byte-secret"
go run .
```

The backend binds `127.0.0.1:8084` (`auth.LoopbackAddr`), enforces `auth.NewHostGuardFromEnv()`, scopes `auth.SessionCap` to `/ws/live`, and advertises ticket mode to the Lit 3 frontend via `GET /api/auth-config`.

## Verify

```bash
go test -race -v .
cd frontend && npm run build
```
