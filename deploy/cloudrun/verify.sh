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

# Verifies Cloud Run deployment templates without requiring live GCP
# credentials or pushing images to Artifact Registry. Invoked by
# `make check-deploy` and `.github/workflows/ci.yml`.

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${ROOT_DIR}"

IMAGE_TAG="livebridge-deploy-check:default"
GO_BUILDER_IMAGE="${GO_BUILDER_IMAGE:-mirror.gcr.io/library/golang:1.26}"
TMP_DIR="$(mktemp -d)"
CONTAINER_ID=""

cleanup() {
  if [[ -n "${CONTAINER_ID}" ]]; then
    docker rm -f "${CONTAINER_ID}" >/dev/null 2>&1 || true
  fi
  docker rmi -f "${IMAGE_TAG}" >/dev/null 2>&1 || true
  rm -rf "${TMP_DIR}"
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

echo "==> [1/5] Checking shell syntax of deploy/cloudrun scripts"
bash -n deploy/cloudrun/deploy.sh
bash -n deploy/cloudrun/verify.sh

echo "==> [2/5] Building default deploy/cloudrun/Dockerfile target and verifying ELF binary"
docker build -f deploy/cloudrun/Dockerfile \
  --build-arg GO_BUILDER_IMAGE="${GO_BUILDER_IMAGE}" \
  -t "${IMAGE_TAG}" .
CONTAINER_ID="$(docker create "${IMAGE_TAG}")"
docker cp "${CONTAINER_ID}:/server" "${TMP_DIR}/server"
docker rm -f "${CONTAINER_ID}" >/dev/null
CONTAINER_ID=""

# Check ELF magic bytes (\x7fELF) and file(1) output if available.
magic="$(od -An -tx1 -N4 "${TMP_DIR}/server" | tr -d ' \n')"
if [[ "${magic}" != "7f454c46" ]]; then
  fail "expected /server to be an ELF binary (magic 7f454c46), got: ${magic}"
fi
if command -v file >/dev/null 2>&1; then
  file_out="$(file "${TMP_DIR}/server")"
  echo "    ${file_out}"
  if ! grep -qi "ELF" <<<"${file_out}" || grep -qi "ar archive" <<<"${file_out}"; then
    fail "expected /server to be an ELF executable, got: ${file_out}"
  fi
fi

echo "==> [3/5] Verifying Dockerfile build guard fails fast on non-main package (APP_DIR=.)"
set +e
guard_out="$(docker build --progress=plain -f deploy/cloudrun/Dockerfile \
  --build-arg GO_BUILDER_IMAGE="${GO_BUILDER_IMAGE}" \
  --build-arg APP_DIR=. \
  --build-arg APP_PKG=. . 2>&1)"
guard_rc=$?
set -e
if [[ ${guard_rc} -eq 0 ]]; then
  fail "expected docker build with APP_DIR=. to fail, but it succeeded"
fi
if ! grep -q "not 'main'" <<<"${guard_out}"; then
  echo "${guard_out}" >&2
  fail "expected docker build error to state target package must be 'main'"
fi

echo "==> [4/5] Verifying deploy/cloudrun/deploy.sh --dry-run validation & backend routing"

# 4a. Root directory without --image or valid --source must fail fast.
set +e
root_out="$(./deploy/cloudrun/deploy.sh --dry-run --project my-gcp-project 2>&1)"
root_rc=$?
set -e
if [[ ${root_rc} -eq 0 ]]; then
  fail "expected deploy.sh --dry-run from repo root without --image/--source to fail"
fi
if ! grep -q "neither a Dockerfile nor a 'package main' Go file" <<<"${root_out}"; then
  echo "${root_out}" >&2
  fail "unexpected error message for invalid --source: ${root_out}"
fi

# 4b. Vertex AI default mode with runnable --source and comma-separated ALLOWED_ORIGINS.
vertex_out="$(./deploy/cloudrun/deploy.sh \
  --dry-run \
  --project my-gcp-project \
  --source examples/01-minimal-voice \
  --allowed-origins "https://voice.example.com,https://staging.example.com")"
grep -q -- "--source=examples/01-minimal-voice" <<<"${vertex_out}" || fail "missing --source=examples/01-minimal-voice"
grep -q -- "--timeout=900" <<<"${vertex_out}" || fail "missing --timeout=900"
grep -q -- "--session-affinity" <<<"${vertex_out}" || fail "missing --session-affinity"
grep -q "GOOGLE_CLOUD_PROJECT=my-gcp-project" <<<"${vertex_out}" || fail "missing GOOGLE_CLOUD_PROJECT"
grep -q "BIND_ADDR=:8080" <<<"${vertex_out}" || fail "missing BIND_ADDR=:8080"
grep -Eq 'ALLOWED_ORIGINS=https://voice\.example\.com\\?,https://staging\.example\.com' <<<"${vertex_out}" || fail "missing ALLOWED_ORIGINS"
grep -Eq 'ALLOWED_HOSTS=voice\.example\.com\\?,staging\.example\.com\\?,\*\.run\.app' <<<"${vertex_out}" || fail "missing derived ALLOWED_HOSTS"
if grep -q "GOOGLE_GENAI_USE_VERTEXAI=false" <<<"${vertex_out}"; then
  fail "Vertex AI default mode should not set GOOGLE_GENAI_USE_VERTEXAI=false"
fi

# 4c. Gemini Developer API mode via --gemini-api-key-secret + explicit --allowed-hosts.
gemini_out="$(./deploy/cloudrun/deploy.sh \
  --dry-run \
  --project my-gcp-project \
  --source examples/01-minimal-voice \
  --allowed-hosts "voice.example.com,my-svc-abc.a.run.app" \
  --gemini-api-key-secret gemini-api-key)"
grep -q "GOOGLE_GENAI_USE_VERTEXAI=false" <<<"${gemini_out}" || fail "missing GOOGLE_GENAI_USE_VERTEXAI=false in Gemini API mode"
grep -Eq 'ALLOWED_HOSTS=voice\.example\.com\\?,my-svc-abc\.a\.run\.app' <<<"${gemini_out}" || fail "missing explicit ALLOWED_HOSTS"
grep -q "GEMINI_API_KEY=gemini-api-key:latest" <<<"${gemini_out}" || fail "missing GEMINI_API_KEY secret binding"

# 4d. Explicit --backend vertex with --gemini-api-key-secret preserves Vertex AI Live routing.
hybrid_out="$(./deploy/cloudrun/deploy.sh \
  --dry-run \
  --project my-gcp-project \
  --source examples/01-minimal-voice \
  --gemini-api-key-secret gemini-api-key \
  --backend vertex)"
if grep -q "GOOGLE_GENAI_USE_VERTEXAI=false" <<<"${hybrid_out}"; then
  fail "--backend vertex should not emit GOOGLE_GENAI_USE_VERTEXAI=false"
fi
grep -q "GEMINI_API_KEY=gemini-api-key:latest" <<<"${hybrid_out}" || fail "missing GEMINI_API_KEY secret in hybrid mode"

# 4e. Prebuilt --image bypasses --source validation.
image_out="$(./deploy/cloudrun/deploy.sh \
  --dry-run \
  --project my-gcp-project \
  --image us-central1-docker.pkg.dev/my-gcp-project/livebridge/server:v1)"
grep -q -- "--image=us-central1-docker.pkg.dev/my-gcp-project/livebridge/server:v1" <<<"${image_out}" || fail "missing --image flag"
if grep -q -- "--source=" <<<"${image_out}"; then
  fail "--image mode should not emit --source"
fi

# 4f. Invalid --backend fails fast.
set +e
./deploy/cloudrun/deploy.sh --dry-run --project my-gcp-project --source examples/01-minimal-voice --backend invalid >/dev/null 2>&1
bad_backend_rc=$?
set -e
if [[ ${bad_backend_rc} -eq 0 ]]; then
  fail "expected invalid --backend value to fail"
fi

echo "==> [5/5] Verifying deploy/cloudrun/service.sidecar.yaml and Dockerfile.sidecar"
test -f deploy/cloudrun/Dockerfile.sidecar || fail "deploy/cloudrun/Dockerfile.sidecar is missing"
grep -q "^USER nonroot" deploy/cloudrun/Dockerfile.sidecar || fail "Dockerfile.sidecar must run as nonroot"
grep -q "^ENTRYPOINT " deploy/cloudrun/Dockerfile.sidecar || fail "Dockerfile.sidecar must define ENTRYPOINT"

if command -v ruby >/dev/null 2>&1; then
  ruby -ryaml -e '
    doc = YAML.safe_load(File.read("deploy/cloudrun/service.sidecar.yaml"))
    raise "apiVersion mismatch" unless doc["apiVersion"] == "serving.knative.dev/v1"
    raise "kind mismatch" unless doc["kind"] == "Service"

    tmpl = doc.dig("spec", "template") || {}
    ann = tmpl.dig("metadata", "annotations") || {}
    raise "sessionAffinity must be true" unless ann["run.googleapis.com/sessionAffinity"] == "true"

    spec = tmpl["spec"] || {}
    raise "timeoutSeconds must be 900" unless spec["timeoutSeconds"] == 900

    containers = spec["containers"] || []
    lb = containers.find { |c| c["name"] == "livebridge" } or raise "missing livebridge container"
    sc = containers.find { |c| c["name"] == "managed-agent-env" } or raise "missing managed-agent-env container"

    lb_env = (lb["env"] || []).each_with_object({}) { |e, h| h[e["name"]] = e }
    raise "livebridge must set BIND_ADDR=:8080" unless lb_env.dig("BIND_ADDR", "value") == ":8080"
    raise "livebridge must set ALLOWED_HOSTS" unless lb_env.dig("ALLOWED_HOSTS", "value") && !lb_env.dig("ALLOWED_HOSTS", "value").empty?
    raise "livebridge must set GOOGLE_GENAI_USE_VERTEXAI=false" unless lb_env.dig("GOOGLE_GENAI_USE_VERTEXAI", "value") == "false"
    raise "livebridge must mount GEMINI_API_KEY from secretKeyRef" unless lb_env.dig("GEMINI_API_KEY", "valueFrom", "secretKeyRef", "name")
    raise "livebridge must not set MANAGED_AGENT_ENVIRONMENT_ID" if lb_env.key?("MANAGED_AGENT_ENVIRONMENT_ID")
    raise "livebridge must not set MANAGED_AGENT_ENVIRONMENT_MODE" if lb_env.key?("MANAGED_AGENT_ENVIRONMENT_MODE")

    probe = lb["startupProbe"] || {}
    raise "livebridge startupProbe must not probe /healthz" if probe.key?("httpGet")
    raise "livebridge startupProbe must use tcpSocket on port 8080" unless probe.dig("tcpSocket", "port") == 8080

    sc_env = (sc["env"] || []).each_with_object({}) { |e, h| h[e["name"]] = e }
    raise "managed-agent-env must set MANAGED_AGENT_ENVIRONMENT_ID" unless sc_env.key?("MANAGED_AGENT_ENVIRONMENT_ID")
    raise "managed-agent-env must mount GEMINI_API_KEY from secretKeyRef" unless sc_env.dig("GEMINI_API_KEY", "valueFrom", "secretKeyRef", "name")
  '
elif python3 -c "import yaml" >/dev/null 2>&1; then
  python3 - <<'PY'
import yaml
with open("deploy/cloudrun/service.sidecar.yaml", "r", encoding="utf-8") as f:
    doc = yaml.safe_load(f)
assert doc["apiVersion"] == "serving.knative.dev/v1"
assert doc["kind"] == "Service"
tmpl = doc["spec"]["template"]
assert tmpl["metadata"]["annotations"]["run.googleapis.com/sessionAffinity"] == "true"
spec = tmpl["spec"]
assert spec["timeoutSeconds"] == 900
containers = {c["name"]: c for c in spec["containers"]}
lb = containers["livebridge"]
sc = containers["managed-agent-env"]
lb_env = {e["name"]: e for e in lb["env"]}
assert lb_env["BIND_ADDR"]["value"] == ":8080"
assert lb_env["ALLOWED_HOSTS"]["value"]
assert lb_env["GOOGLE_GENAI_USE_VERTEXAI"]["value"] == "false"
assert lb_env["GEMINI_API_KEY"]["valueFrom"]["secretKeyRef"]["name"]
assert "MANAGED_AGENT_ENVIRONMENT_ID" not in lb_env
assert "MANAGED_AGENT_ENVIRONMENT_MODE" not in lb_env
probe = lb["startupProbe"]
assert "httpGet" not in probe
assert probe["tcpSocket"]["port"] == 8080
sc_env = {e["name"]: e for e in sc["env"]}
assert "MANAGED_AGENT_ENVIRONMENT_ID" in sc_env
assert sc_env["GEMINI_API_KEY"]["valueFrom"]["secretKeyRef"]["name"]
PY
else
  fail "neither ruby nor python3+PyYAML is available to validate service.sidecar.yaml"
fi

echo "PASS: all Cloud Run deployment template checks succeeded."
