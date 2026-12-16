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
# Usage (from repository root):
#   docker build -f deploy/cloudrun/Dockerfile -t livebridge-server .
#
# Build a specific package or submodule example:
#   docker build -f deploy/cloudrun/Dockerfile \
#     --build-arg APP_DIR=examples/01-minimal-voice \
#     --build-arg APP_PKG=. \
#     -t minimal-voice .

# ── Optional Stage 0: Node.js Frontend Build (Vite / Lit / React) ─────────────
# Zero-Node servers using github.com/ghchinoy/livebridge/browser need no Node
# stage. If your app bundles a separate frontend/ directory (for example
# examples/02-avatar-desk/frontend), uncomment this stage and copy frontend/dist
# into the runtime stage (or embed it via //go:embed before the Go build).
#
# FROM node:22-slim AS frontend
# ARG FRONTEND_DIR=frontend
# WORKDIR /app
# COPY ${FRONTEND_DIR}/package*.json ./frontend/
# RUN npm --prefix frontend ci
# COPY ${FRONTEND_DIR}/ ./frontend/
# RUN npm --prefix frontend run build

# ── Stage 1: Static Go Builder ────────────────────────────────────────────────
FROM golang:1.26 AS builder

ARG APP_DIR=.
ARG APP_PKG=.

WORKDIR /src

# Pre-download standalone root module dependencies for faster rebuilds without
# requiring sibling go.work modules to be present yet.
COPY go.mod go.sum* ./
RUN if [ -f go.mod ]; then GOWORK=off go mod download; fi

COPY . .

# If embedding a Node-built dist/ via //go:embed, copy it here before go build:
# COPY --from=frontend /app/frontend/dist ./frontend/dist

RUN cd "${APP_DIR}" && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/server "${APP_PKG}"

# ── Stage 2: Minimal Distroless Runtime ───────────────────────────────────────
FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app

COPY --from=builder /out/server /server

# If serving static assets from disk (e.g. ./frontend/dist) instead of //go:embed:
# COPY --from=frontend /app/frontend/dist ./frontend/dist

USER nonroot:nonroot

ENV PORT=8080
EXPOSE 8080

ENTRYPOINT ["/server"]
