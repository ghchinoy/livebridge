# Agent Instructions

`livebridge` provides paired Go (`github.com/ghchinoy/livebridge`) and TypeScript (`@ghchinoy/livebridge`) libraries for building real-time Gemini Live voice and talking-avatar applications without copying boilerplate across repositories.

## Issue Tracking (`bd`)

This repository uses **bd** (beads) for issue tracking. Run `bd prime` for workflow context.

```bash
bd ready              # Find unblocked work
bd show <id>          # Inspect issue & dependencies
bd update <id> --claim
bd close <id>
```

> **Git & Versioning:** `origin` points to `https://github.com/ghchinoy/livebridge.git`. Both `github.com/ghchinoy/livebridge` (`version.go`) and `@ghchinoy/livebridge` (`package.json`, `ts/index.ts`) share lockstep Semantic Versioning verified by `make check-version`.

## Architecture & Conventions

- **Root Go module (`github.com/ghchinoy/livebridge`):**
  - Core switchboard (`Bridge`, `SafeConn`, `TerminateGate`, `ClientPool`, `SessionSpec` / `BuildConnectConfig`, `NewFixedHandler`, `NewDynamicHandler`, `FuncRegistry`, `ToolRunner`, `AlertBusOf[T]` / `AlertBus`, `OriginPolicy`, `SniffMP4`, `ParseImageDimensions`).
  - Subpackage `github.com/ghchinoy/livebridge/browser` embeds `browser/dist/livebridge.esm.js` via `//go:embed` (`browser.Handler()` and `browser.JS()`) so single-binary Go apps work with zero Node/bundler dependencies. Keep `browser/dist/livebridge.esm.js` committed and verified via `make check-bundle`.
- **Root TypeScript package (`@ghchinoy/livebridge`):**
  - Core entry (`ts/index.ts` -> `dist/index.js`) has **zero runtime dependencies**.
  - Optional Lit 3 subpath (`@ghchinoy/livebridge/lit`, `ts/lit/index.ts` -> `dist/lit/index.js`) provides `ReactiveController`s with `lit` as an optional peer dependency.
- **Standalone examples (`examples/*`) & companion showcase (`../livebridge-examples`):**
  - In-repo `examples/*` are minimal single-concept API recipes linked via root `go.work` and `file:../../..` so `examples/*/go.mod` never contain relative `replace` directives and never copy `livebridge` source files.
  - Sibling repo `~/projects/livebridge-examples` (`https://github.com/ghchinoy/livebridge-examples`) hosts richer multi-framework external consumers (Lit 3, Vanilla TS, React 19, Zero-Node Go) against published Go/npm releases; run `make use-tarball && make verify` there before `npm publish` and `make use-npm && make verify` afterward.
- **Logging & Security:**
  - Use `log/slog` in Go; never log prompt or transcript text (log rune/byte counts only).
  - Every exit path in `Bridge` must funnel through idempotent `Bridge.Shutdown`.
- **Avatar fMP4 Playback Invariants:**
  - `populateBridgeConfig()` enables `BridgeConfig.EmitTurnComplete = true` automatically for `ModeAvatar` sessions, and `LiveSession` wires `onTurnComplete` to `fmp4Player.notifyTurnComplete()` so short single-fragment turns flush cleanly.
  - Avatar `<video>` elements should use `playsinline` **without `autoplay`** so browser autoplay does not race `Fmp4Player`'s jitter pre-roll cushion (`preRollMs` / `maxPreRollWaitMs`).
- **Non-Interactive Shell Commands:** Always pass non-interactive flags (`cp -f`, `mv -f`, `rm -f`, `rm -rf`, `cp -rf`) to avoid hanging on aliased `-i` prompts.

## Quality Gates & Release Checklist

```bash
npm ci             # Required once on a fresh checkout before bundle/lint/test
make bundle        # Build dist/ (NPM ESM + .d.ts) and browser/dist/livebridge.esm.js
make check-bundle  # Verify committed browser/dist/livebridge.esm.js is up to date & Lit-free
make lint          # check-version, check-bundle, check-license, check-skill, check-docs-loc, gofmt -s, go vet, golangci-lint, tsc, prettier
make test          # Go race tests + Vitest headless Chromium + all standalone examples
make test-live     # Optional real Gemini Live API smoke test (uses quota)
```

- **Prerequisites:** `make test` runs Vitest in headless Chromium (`npx playwright install chromium` once, or set `CHROMIUM_PATH`). `make license-check` enumerates tracked files via `git ls-files`, so `git add` newly created files before running `make lint`.
- **Lockstep Release Checklist:**
  1. Bump the lockstep version in `version.go`, `package.json`, `package-lock.json`, `ts/index.ts`, and `.agents/skills/livebridge/references/api-cheatsheet.md` (verified by `make check-version` and `make check-skill`), and move `[Unreleased]` entries in `CHANGELOG.md`.
  2. Run `make bundle && make lint && make test` (and `make vulncheck`).
  3. Validate `../livebridge-examples` (`make use-tarball && make verify`), publish/tag `vX.Y.Z`, then bump `examples/*/go.mod` requires and re-verify `../livebridge-examples` (`make use-npm && make verify`).
- **Session Completion:** Before ending a session, ensure quality gates pass, update `bd` issue state, commit all changes, run `git pull --rebase && git push`, and confirm `git status` is up to date with `origin`.

## §0 Coordinator Startup Checklist (`/swarm` + `bd`)

Before spawning any worker:
1. Run `swarm(action="models", all=true)` to verify exact model identifiers.
2. Verify canonical Dolt server is running (check stdout for `Dolt server: running`; `bd dolt status` always exits `0`).
3. Inspect `bd ready --json` (unsandboxed) and group leaf tasks into conflict-free waves with **strictly disjoint owned file paths**.
4. Write `<appData>/brain/<conversation-id>/.system_generated/swarm/plan.json` and update it as waves shift.
5. Route models intentionally: fast/focused model for spec-complete leaf tasks; stronger reasoning model for Coordinator, `verifier`, cross-module wiring, and protocol integration.
6. Keep final-wave authors parked (`waiting`) until `verifier` signs off, then merge, close finished tasks/epic as appropriate, export `.beads/issues.jsonl`, post a single `[done] <summary>` (no `@mention`), and kill finished workers.

## Swarm + Beads (`bd`) Protocol

When executing epics via `/swarm` with `bd`, all agents follow these rules:

1. **Single Dolt Server Topology (Always Unsandboxed, `zsh`-Safe):**
   - `.beads/dolt/` and `.beads/dolt-server.port` are gitignored and live **only** in the canonical repo root (`/Users/ghchinoy/projects/livebridge`).
   - Every agent MUST run `bd` **unsandboxed** (`BypassSandbox: true`) against the canonical root using a shell function (never `BD="..."`, which breaks word-splitting in `zsh`):
     ```bash
     export BEADS_ACTOR="swarm:<roster-name>"
     export BEADS_DOLT_AUTO_START=false
     export BEADS_DOLT_SERVER_PORT="$(cat /Users/ghchinoy/projects/livebridge/.beads/dolt-server.port)"
     bd_repo() { bd -C /Users/ghchinoy/projects/livebridge "$@"; }
     ```
   - Never run bare `bd` inside a `share`/`branch` worktree, never start a second `dolt sql-server`, and never run `bd` inside a sandbox (sandboxed `EPERM` probes delete `.beads/dolt-server.pid`/`.port` and lock out sibling workers).
2. **Task Lifecycle (Option A: Self-Closing Leaf Tasks + Verifier Gate):**
   - **Author workers (`workspace: "share"`):** Claim before coding (`bd_repo update <id> --claim`). File discovered bugs under `<epic-id>` with `--deps "discovered-from:<id>"`. When local gates pass, commit cleanly (excluding `.beads/` and `browser/dist/livebridge.esm.js` unless you own the bundle step), comment branch/SHA/commands, close your leaf task (`bd_repo close <id> --reason "..."`), and `@coordinator [done]` (or leave `in_progress` when Wave 2 owns closure).
   - **Prompt-timeout fallback:** If an unsandboxed `bd_repo` call times out waiting for approval, commit cleanly on your branch and post `@coordinator [done]` with the task ID and commit SHA so the Coordinator can close it under `BEADS_ACTOR="swarm:<roster-name>"`.
   - **Verifier (`workspace: "inherit"`, `BEADS_ACTOR="swarm:verifier"`):** Runs full repo gates (`make bundle && make lint && make test`) plus an explicit **Go Switchboard ↔ TypeScript Wire Protocol Contract Check** on the merged canonical tree. Files blocking P1 bugs (`--deps "blocks:<epic-id>"`) and `@mentions` the responsible parked author, or comments sign-off on `<epic-id>` and `@coordinator`.
   - **Coordinator (`workspace: "inherit"`):** Dispatches waves with strictly disjoint owned paths, merges branches, runs `make bundle`, triggers `verifier`, and is the only agent that exports `.beads/` or closes parent epics.
3. **Single-Writer Rule for `.beads/` & `browser/dist/livebridge.esm.js`:**
   - Workers MUST NOT modify, stage, or commit `.beads/` files, and MUST NOT run `bd sync` or `bd export`. Only the Coordinator exports `.beads/issues.jsonl` and syncs at wave checkpoints.
   - Only the Coordinator (or a single designated final-wave TS owner) rebuilds and commits `browser/dist/livebridge.esm.js` via `make bundle` so parallel workers never conflict on minified bundle output.
4. **Dual-Channel Etiquette:**
   - Swarm board = real-time wakeup (`@coordinator`, `@verifier`, `@<worker>`); `bd` = durable ledger. Update both on every handoff.
5. **Project Quality Gates:**
   - Go authors: `gofmt -s -l`, `go vet . ./browser/...`, `golangci-lint run .`, `go test -race . ./browser/...` (unsandboxed for loopback WebSocket tests).
   - TypeScript authors: `npm run lint` (`tsc --noEmit` + `prettier --check`), `npm test` (Vitest headless Chromium).
   - Verifier / Coordinator full gate: `make bundle && make lint && make test`.
