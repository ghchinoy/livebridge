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

# Multi-stage production Dockerfile for any Go server built on
# github.com/ghchinoy/livebridge (with optional Vite/Lit/React frontend stage).
#
# Usage (from repository root — defaults to examples/01-minimal-voice):
#   docker build -f deploy/cloudrun/Dockerfile -t livebridge-server .
#
# Build another example or a standalone package main app:
#   docker build -f deploy/cloudrun/Dockerfile \
#     --build-arg APP_DIR=examples/03-code-assistant \
#     --build-arg APP_PKG=. \
#     -t code-assistant .

# ── Optional Stage 0: Node.js Frontend Build (Vite / Lit / React) ─────────────
# Zero-Node servers using github.com/ghchinoy/livebridge/browser need no Node
# stage. If your app bundles a separate frontend/ directory, uncomment this
# stage and copy the built dist/ into the runtime stage (or embed it via
# //go:embed before the Go build).
#
# Handles both:
#   1. Standalone consumer apps with their own ${FRONTEND_DIR}/package-lock.json.
#   2. Monorepo examples (e.g. FRONTEND_DIR=examples/02-avatar-desk/frontend)
#      that depend on "@ghchinoy/livebridge": "file:../../.." and share the
#      root package-lock.json via npm workspaces.
#
# FROM node:22-slim AS frontend
# ARG FRONTEND_DIR=frontend
# WORKDIR /src
# COPY . .
# RUN if [ -f "${FRONTEND_DIR}/package-lock.json" ]; then \
#       npm --prefix "${FRONTEND_DIR}" ci && \
#       npm --prefix "${FRONTEND_DIR}" run build; \
#     else \
#       npm ci && \
#       npm run build:esm && \
#       npm --prefix "${FRONTEND_DIR}" run build; \
#     fi

# ── Stage 1: Static Go Builder ────────────────────────────────────────────────
ARG GO_BUILDER_IMAGE=golang:1.26
FROM ${GO_BUILDER_IMAGE} AS builder

ARG APP_DIR=examples/01-minimal-voice
ARG APP_PKG=.

WORKDIR /src

# Pre-download standalone root module dependencies for faster rebuilds without
# requiring sibling go.work modules to be present yet.
COPY go.mod go.sum* ./
RUN if [ -f go.mod ]; then GOWORK=off go mod download; fi

COPY . .

# If embedding a Node-built dist/ via //go:embed, copy it here before go build:
# COPY --from=frontend /src/frontend/dist ./frontend/dist

RUN cd "${APP_DIR}" && \
    pkg_name="$(go list -f '{{.Name}}' "${APP_PKG}")" && \
    if [ "${pkg_name}" != "main" ]; then \
      echo "ERROR: target package '${APP_PKG}' in APP_DIR='${APP_DIR}' is package '${pkg_name}', not 'main'." >&2; \
      echo "Pass --build-arg APP_DIR=<dir> --build-arg APP_PKG=<pkg> pointing to a package main server (default: APP_DIR=examples/01-minimal-voice)." >&2; \
      exit 1; \
    fi && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/server "${APP_PKG}"

# ── Stage 2: Minimal Distroless Runtime ───────────────────────────────────────
FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app

COPY --from=builder /out/server /server

# If serving static assets from disk (e.g. ./frontend/dist) instead of //go:embed:
# COPY --from=frontend /src/frontend/dist ./frontend/dist

USER nonroot:nonroot

ENV PORT=8080
EXPOSE 8080

ENTRYPOINT ["/server"]
