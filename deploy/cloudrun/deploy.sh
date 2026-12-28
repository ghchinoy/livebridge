#!/usr/bin/env bash
# Copyright 2026 Google LLC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Provisions a least-privilege IAM service account and deploys a livebridge
# server to Google Cloud Run with WebSocket-safe timeouts and session affinity.

set -euo pipefail

usage() {
  cat <<'EOF'
Usage: deploy.sh [options]

Deploy a livebridge Go service to Google Cloud Run with least-privilege IAM,
WebSocket session affinity, and a 900s request timeout matching DefaultSessionCap.

Options (or corresponding environment variables):
  --project ID                  GCP project ID (env: GOOGLE_CLOUD_PROJECT)
  --region REGION               Cloud Run / Vertex region (default: us-central1, env: REGION)
  --service NAME                Cloud Run service name (default: livebridge, env: SERVICE_NAME)
  --image URI                   Prebuilt container image URI (skips --source upload)
  --source DIR                  Source directory with Dockerfile or package main Go file (default: .)
  --backend MODE                Live API backend: vertex | gemini-api (default: gemini-api when --gemini-api-key-secret is set, else vertex; env: BACKEND)
  --sa-name NAME                Service account name without domain (default: livebridge-sa)
  --timeout SECONDS             Request timeout in seconds (default: 900; >= 600 for 9m55s sessions)
  --ingress MODE                all | internal | internal-and-cloud-load-balancing (default: all)
  --port PORT                   Container HTTP port (default: 8080)
  --concurrency N               Max concurrent requests per instance (default: 80)
  --min-instances N             Minimum Cloud Run instances (default: 0)
  --max-instances N             Maximum Cloud Run instances (default: 10)
  --enable-iap                  Enable Cloud Run IAP and require authentication
  --iap-audience AUD            Expected IAP JWT audience (env: IAP_AUDIENCE)
  --allowed-origins CSV         Comma-separated ALLOWED_ORIGINS (env: ALLOWED_ORIGINS)
  --allowed-hosts CSV           Comma-separated ALLOWED_HOSTS for auth.HostGuard (defaults to *.run.app + hosts from ALLOWED_ORIGINS; pin your exact service hostname or custom domain in production; env: ALLOWED_HOSTS)
  --webmcp-ot-token TOKENS      WEBMCP_OT_TOKEN value (or use --webmcp-ot-token-secret)
  --webmcp-ot-token-secret NAME Secret Manager secret name for WEBMCP_OT_TOKEN
  --gemini-api-key-secret NAME  Secret Manager secret name for GEMINI_API_KEY (optional)
  --ticket-hmac-secret NAME     Secret Manager secret name for TICKET_HMAC_SECRET (optional)
  --allow-unauthenticated       Allow unauthenticated public invocations (disabled when --enable-iap)
  --dry-run                     Print gcloud commands without mutating GCP resources
  -h, --help                    Show this help message
EOF
}

PROJECT_ID="${GOOGLE_CLOUD_PROJECT:-}"
REGION="${REGION:-us-central1}"
SERVICE_NAME="${SERVICE_NAME:-livebridge}"
IMAGE="${IMAGE:-}"
SOURCE_DIR="${SOURCE_DIR:-.}"
BACKEND="${BACKEND:-}"
SA_NAME="${SA_NAME:-livebridge-sa}"
TIMEOUT="${TIMEOUT:-900}"
INGRESS="${INGRESS:-all}"
PORT="${PORT:-8080}"
CONCURRENCY="${CONCURRENCY:-80}"
MIN_INSTANCES="${MIN_INSTANCES:-0}"
MAX_INSTANCES="${MAX_INSTANCES:-10}"
ENABLE_IAP="${ENABLE_IAP:-false}"
IAP_AUDIENCE="${IAP_AUDIENCE:-}"
ALLOWED_ORIGINS="${ALLOWED_ORIGINS:-}"
ALLOWED_HOSTS="${ALLOWED_HOSTS:-}"
WEBMCP_OT_TOKEN="${WEBMCP_OT_TOKEN:-}"
WEBMCP_OT_TOKEN_SECRET="${WEBMCP_OT_TOKEN_SECRET:-}"
GEMINI_API_KEY_SECRET="${GEMINI_API_KEY_SECRET:-}"
TICKET_HMAC_SECRET="${TICKET_HMAC_SECRET:-}"
ALLOW_UNAUTHENTICATED="${ALLOW_UNAUTHENTICATED:-false}"
DRY_RUN="${DRY_RUN:-false}"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --project) PROJECT_ID="$2"; shift 2 ;;
    --region) REGION="$2"; shift 2 ;;
    --service) SERVICE_NAME="$2"; shift 2 ;;
    --image) IMAGE="$2"; shift 2 ;;
    --source) SOURCE_DIR="$2"; shift 2 ;;
    --backend) BACKEND="$2"; shift 2 ;;
    --sa-name) SA_NAME="$2"; shift 2 ;;
    --timeout) TIMEOUT="$2"; shift 2 ;;
    --ingress) INGRESS="$2"; shift 2 ;;
    --port) PORT="$2"; shift 2 ;;
    --concurrency) CONCURRENCY="$2"; shift 2 ;;
    --min-instances) MIN_INSTANCES="$2"; shift 2 ;;
    --max-instances) MAX_INSTANCES="$2"; shift 2 ;;
    --enable-iap) ENABLE_IAP="true"; shift ;;
    --iap-audience) IAP_AUDIENCE="$2"; shift 2 ;;
    --allowed-origins) ALLOWED_ORIGINS="$2"; shift 2 ;;
    --allowed-hosts) ALLOWED_HOSTS="$2"; shift 2 ;;
    --webmcp-ot-token) WEBMCP_OT_TOKEN="$2"; shift 2 ;;
    --webmcp-ot-token-secret) WEBMCP_OT_TOKEN_SECRET="$2"; shift 2 ;;
    --gemini-api-key-secret) GEMINI_API_KEY_SECRET="$2"; shift 2 ;;
    --ticket-hmac-secret) TICKET_HMAC_SECRET="$2"; shift 2 ;;
    --allow-unauthenticated) ALLOW_UNAUTHENTICATED="true"; shift ;;
    --dry-run) DRY_RUN="true"; shift ;;
    -h|--help) usage; exit 0 ;;
    *)
      echo "Error: unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [[ -z "${PROJECT_ID}" ]]; then
  if [[ "${DRY_RUN}" != "true" ]] && command -v gcloud >/dev/null 2>&1; then
    PROJECT_ID="$(gcloud config get-value project 2>/dev/null || true)"
  fi
fi
if [[ -z "${PROJECT_ID}" ]]; then
  echo "Error: GCP project ID is required (--project or GOOGLE_CLOUD_PROJECT)." >&2
  exit 1
fi

case "${INGRESS}" in
  all|internal|internal-and-cloud-load-balancing) ;;
  *)
    echo "Error: --ingress must be one of: all, internal, internal-and-cloud-load-balancing (got: ${INGRESS})" >&2
    exit 2
    ;;
esac

if [[ -z "${BACKEND}" ]]; then
  if [[ -n "${GEMINI_API_KEY_SECRET}" ]]; then
    BACKEND="gemini-api"
  else
    BACKEND="vertex"
  fi
fi

case "${BACKEND}" in
  vertex|gemini-api) ;;
  *)
    echo "Error: --backend must be one of: vertex, gemini-api (got: ${BACKEND})" >&2
    exit 2
    ;;
esac

has_package_main() {
  local dir="$1"
  local f
  while IFS= read -r -d '' f; do
    [[ "${f}" == *_test.go ]] && continue
    if grep -Eq '^[[:space:]]*package[[:space:]]+main([[:space:]]|$|//|/\*)' "${f}"; then
      return 0
    fi
  done < <(find "${dir}" -maxdepth 1 -type f -name '*.go' -print0)
  return 1
}

if [[ -z "${IMAGE}" ]]; then
  if [[ ! -d "${SOURCE_DIR}" ]]; then
    echo "Error: --source directory does not exist: ${SOURCE_DIR}" >&2
    exit 2
  fi
  if [[ ! -f "${SOURCE_DIR}/Dockerfile" ]] && ! has_package_main "${SOURCE_DIR}"; then
    echo "Error: --source '${SOURCE_DIR}' contains neither a Dockerfile nor a 'package main' Go file." >&2
    echo "Pass --image <uri> (built with deploy/cloudrun/Dockerfile) or --source <dir> pointing to a runnable app (for example: --source examples/01-minimal-voice)." >&2
    exit 2
  fi
fi

if [[ -n "${WEBMCP_OT_TOKEN}" && -n "${WEBMCP_OT_TOKEN_SECRET}" ]]; then
  echo "Error: specify either --webmcp-ot-token or --webmcp-ot-token-secret, not both." >&2
  exit 2
fi

if [[ "${ENABLE_IAP}" == "true" ]]; then
  ALLOW_UNAUTHENTICATED="false"
fi

SA_EMAIL="${SA_NAME}@${PROJECT_ID}.iam.gserviceaccount.com"

run_cmd() {
  if [[ "${DRY_RUN}" == "true" ]]; then
    printf '[dry-run]'
    printf ' %q' "$@"
    printf '\n'
    return 0
  fi
  "$@"
}

grant_secret_access() {
  local secret_name="$1"
  if [[ -z "${secret_name}" ]]; then
    return 0
  fi
  run_cmd gcloud secrets add-iam-policy-binding "${secret_name}" \
    --project="${PROJECT_ID}" \
    --member="serviceAccount:${SA_EMAIL}" \
    --role="roles/secretmanager.secretAccessor" \
    --quiet
}

echo "==> Configuring least-privilege service account ${SA_EMAIL}"
if [[ "${DRY_RUN}" == "true" ]]; then
  run_cmd gcloud iam service-accounts create "${SA_NAME}" \
    --project="${PROJECT_ID}" \
    --display-name="livebridge Cloud Run runtime (${SERVICE_NAME})"
else
  if ! gcloud iam service-accounts describe "${SA_EMAIL}" --project="${PROJECT_ID}" >/dev/null 2>&1; then
    run_cmd gcloud iam service-accounts create "${SA_NAME}" \
      --project="${PROJECT_ID}" \
      --display-name="livebridge Cloud Run runtime (${SERVICE_NAME})"
  fi
fi

run_cmd gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="serviceAccount:${SA_EMAIL}" \
  --role="roles/aiplatform.user" \
  --condition=None \
  --quiet

grant_secret_access "${GEMINI_API_KEY_SECRET}"
grant_secret_access "${WEBMCP_OT_TOKEN_SECRET}"
grant_secret_access "${TICKET_HMAC_SECRET}"

# Build a safe default ALLOWED_HOSTS for auth.HostGuard when not explicitly
# pinned: include hostnames from ALLOWED_ORIGINS plus *.run.app so Cloud Run
# traffic is not rejected with 421 Misdirected Request. Pin your exact
# <service>-<hash>.a.run.app or custom domain via --allowed-hosts in production.
if [[ -z "${ALLOWED_HOSTS}" ]]; then
  derived_hosts=()
  if [[ -n "${ALLOWED_ORIGINS}" ]]; then
    IFS=',' read -r -a _origins <<<"${ALLOWED_ORIGINS}"
    for _o in "${_origins[@]}"; do
      _h="${_o#http://}"
      _h="${_h#https://}"
      _h="${_h%%/*}"
      _h="${_h%%:*}"
      if [[ -n "${_h}" ]]; then
        derived_hosts+=("${_h}")
      fi
    done
  fi
  derived_hosts+=("*.run.app")
  ALLOWED_HOSTS="$(IFS=','; echo "${derived_hosts[*]}")"
fi

# Use '@' as delimiter because ALLOWED_ORIGINS / ALLOWED_HOSTS contain commas.
env_pairs=(
  "GOOGLE_CLOUD_PROJECT=${PROJECT_ID}"
  "GOOGLE_CLOUD_LOCATION=${REGION}"
  "BIND_ADDR=:${PORT}"
  "ALLOWED_HOSTS=${ALLOWED_HOSTS}"
)
if [[ "${BACKEND}" == "gemini-api" ]]; then
  env_pairs+=("GOOGLE_GENAI_USE_VERTEXAI=false")
fi
[[ -n "${IAP_AUDIENCE}" ]] && env_pairs+=("IAP_AUDIENCE=${IAP_AUDIENCE}")
[[ -n "${ALLOWED_ORIGINS}" ]] && env_pairs+=("ALLOWED_ORIGINS=${ALLOWED_ORIGINS}")
[[ -n "${WEBMCP_OT_TOKEN}" ]] && env_pairs+=("WEBMCP_OT_TOKEN=${WEBMCP_OT_TOKEN}")

env_arg="^@^$(IFS='@'; echo "${env_pairs[*]}")"

secret_pairs=()
[[ -n "${GEMINI_API_KEY_SECRET}" ]] && secret_pairs+=("GEMINI_API_KEY=${GEMINI_API_KEY_SECRET}:latest")
[[ -n "${WEBMCP_OT_TOKEN_SECRET}" ]] && secret_pairs+=("WEBMCP_OT_TOKEN=${WEBMCP_OT_TOKEN_SECRET}:latest")
[[ -n "${TICKET_HMAC_SECRET}" ]] && secret_pairs+=("TICKET_HMAC_SECRET=${TICKET_HMAC_SECRET}:latest")

deploy_args=(
  gcloud run deploy "${SERVICE_NAME}"
  --project="${PROJECT_ID}"
  --region="${REGION}"
  --service-account="${SA_EMAIL}"
  --timeout="${TIMEOUT}"
  --session-affinity
  --ingress="${INGRESS}"
  --port="${PORT}"
  --concurrency="${CONCURRENCY}"
  --min-instances="${MIN_INSTANCES}"
  --max-instances="${MAX_INSTANCES}"
  --set-env-vars="${env_arg}"
)

if [[ -n "${IMAGE}" ]]; then
  deploy_args+=(--image="${IMAGE}")
else
  deploy_args+=(--source="${SOURCE_DIR}")
fi

if [[ ${#secret_pairs[@]} -gt 0 ]]; then
  secrets_arg="$(IFS=','; echo "${secret_pairs[*]}")"
  deploy_args+=(--set-secrets="${secrets_arg}")
fi

if [[ "${ENABLE_IAP}" == "true" ]]; then
  deploy_args+=(--iap --no-allow-unauthenticated)
elif [[ "${ALLOW_UNAUTHENTICATED}" == "true" ]]; then
  deploy_args+=(--allow-unauthenticated)
else
  deploy_args+=(--no-allow-unauthenticated)
fi

echo "==> Deploying Cloud Run service ${SERVICE_NAME} in ${REGION}"
run_cmd "${deploy_args[@]}"
