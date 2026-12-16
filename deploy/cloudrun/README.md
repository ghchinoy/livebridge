# Deploying `livebridge` to Cloud Run

Production deployment templates for `github.com/ghchinoy/livebridge` on Google Cloud Run. For full architectural rationale, `livebridge/auth` middleware snippets, and local loopback daemon hardening, see [the Deployment & Hardening Guide](../../docs/deployment.md).

## Files in This Directory

| File | Purpose |
| :--- | :--- |
| [`Dockerfile`](Dockerfile) | Multi-stage `golang:1.26` (`CGO_ENABLED=0`) + `gcr.io/distroless/static-debian12:nonroot` build (`APP_PKG` / `APP_DIR` configurable, optional Node 22 frontend stage). |
| [`deploy.sh`](deploy.sh) | Idempotent provisioning script: creates a least-privilege service account (`roles/aiplatform.user` + per-secret `roles/secretmanager.secretAccessor`) and deploys Cloud Run with `--timeout=900` and `--session-affinity`. |
| [`service.sidecar.yaml`](service.sidecar.yaml) | Multi-container Cloud Run v2 / Knative manifest pairing a `livebridge` ingress container with a VPC-scoped `gemini-api environments connect` (`mode: self_hosted`) Managed Agents sidecar. |

---

## 1. Direct Cloud Run Deploy (Vertex AI ADC or Secret Manager)

Validate the deployment commands without modifying any GCP resources using `--dry-run`:

```bash
GOOGLE_CLOUD_PROJECT=my-gcp-project \
  ALLOWED_ORIGINS="https://voice.example.com" \
  ./deploy/cloudrun/deploy.sh --dry-run
```

Deploy an app (for example, building from the repository or a prebuilt container image pushed from [`Dockerfile`](Dockerfile)):

```bash
# Build & push container image (override APP_DIR / APP_PKG for any Go app)
docker build -f deploy/cloudrun/Dockerfile \
  --build-arg APP_DIR=examples/01-minimal-voice \
  --build-arg APP_PKG=. \
  -t us-central1-docker.pkg.dev/my-gcp-project/livebridge/server:v1 .
docker push us-central1-docker.pkg.dev/my-gcp-project/livebridge/server:v1

# Provision SA and deploy with 900s WebSocket timeout + session affinity
./deploy/cloudrun/deploy.sh \
  --project my-gcp-project \
  --region us-central1 \
  --service livebridge-voice \
  --image us-central1-docker.pkg.dev/my-gcp-project/livebridge/server:v1 \
  --allowed-origins "https://voice.example.com" \
  --allow-unauthenticated
```

If using Gemini Developer API (`v1beta`, e.g., `gemini-4-live` or Managed Agents) in addition to or instead of Vertex AI ADC, pass Secret Manager secret names rather than literal tokens:

```bash
./deploy/cloudrun/deploy.sh \
  --project my-gcp-project \
  --gemini-api-key-secret gemini-api-key \
  --webmcp-ot-token-secret webmcp-ot-token
```

**Why these defaults matter:**
- `--timeout=900` gives Cloud Run 15 minutes of WebSocket lifetime, comfortably above `livebridge.DefaultSessionCap` (`9m55s` + `2s` grace).
- `--session-affinity` keeps browser `POST /api/ticket` and subsequent `wss://.../ws?ticket=` upgrades pinned to the same Cloud Run instance.
- `livebridge.NewHTTPServer` leaves `ReadTimeout` and `WriteTimeout` unset so long-lived streams are not dropped while keeping slowloris `ReadHeaderTimeout` (`10s`) active.

---

## 2. IAP + `livebridge/auth` Zero-Trust Wiring

For authenticated internal or enterprise apps:

1. Deploy behind Cloud Run IAP (`--enable-iap`) or an External Application Load Balancer with IAP (`--ingress=internal-and-cloud-load-balancing`) and set `IAP_AUDIENCE`:
   ```bash
   ./deploy/cloudrun/deploy.sh \
     --project my-gcp-project \
     --enable-iap \
     --iap-audience "/projects/123456789/locations/us-central1/services/livebridge" \
     --ticket-hmac-secret livebridge-ticket-hmac
   ```
2. Compose `auth.IAPAuthenticator` + `auth.TicketStore` + `auth.IPRateLimiter` (`TrustProxyHeaders: true`) + `auth.SessionCap` + `livebridge.WebmcpHeaders` in Go so HTTP requests verify `X-Goog-IAP-JWT-Assertion` and browser WebSockets exchange an authenticated `POST /api/ticket` response for a single-use `?ticket=` token.

See [Deployment & Hardening Guide — Zero-Trust Middleware](../../docs/deployment.md#4-zero-trust-authentication--quota-guardrails-livebridgeauth) for the complete server and browser wiring snippet.

---

## 3. Self-Hosted Managed Agent Sidecar (VPC-Scoped)

When your voice/avatar agent delegates sandbox work to Gemini Managed Agents that must reach private VPC resources (internal databases, private APIs, or on-prem MCP servers):

1. Create a `self_hosted` environment (`managedagent.BuildCredentialEnvironment` with `Mode: interactions.EnvironmentModeSelfHosted` or via the `gemini-api` CLI) and store `GEMINI_API_KEY`, `TICKET_HMAC_SECRET`, and `WEBMCP_OT_TOKEN` in Secret Manager.
2. Replace placeholders (`PROJECT_ID`, `PROJECT_NUMBER`, `REGION`, `BACKEND_SERVICE_ID`, `VPC_CONNECTOR`, `ENVIRONMENT_ID`) in [`service.sidecar.yaml`](service.sidecar.yaml).
3. Apply the multi-container service:
   ```bash
   gcloud run services replace deploy/cloudrun/service.sidecar.yaml --region=us-central1
   ```

The `managed-agent-env` sidecar starts first (`run.googleapis.com/container-dependencies`) and connects outbound over the VPC connector (`gemini-api environments connect --environment ... --mode self_hosted`), while the `livebridge` container handles public/IAP browser WebSockets and streams progress via `managedagent.Coordinator` and `livebridge.AlertBus`.
