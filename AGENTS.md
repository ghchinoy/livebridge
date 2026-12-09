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
make lint          # check-version, check-bundle, gofmt -s, go vet, golangci-lint, addlicense, tsc, prettier
make test          # Go race tests + Vitest headless Chromium + all standalone examples
make test-live     # Optional real Gemini Live API smoke test (uses quota)
```

- **Prerequisites:** `make test` runs Vitest in headless Chromium (`npx playwright install chromium` once, or set `CHROMIUM_PATH`). `make license-check` enumerates tracked files via `git ls-files`, so `git add` newly created files before running `make lint`.
- **Lockstep Release Checklist:**
  1. Bump the lockstep version in `version.go`, `package.json`, and `ts/index.ts`, and move `[Unreleased]` entries in `CHANGELOG.md`.
  2. Run `make bundle && make lint && make test` (and `make vulncheck`).
  3. Validate `../livebridge-examples` (`make use-tarball && make verify`), publish/tag `vX.Y.Z`, then bump `examples/*/go.mod` requires and re-verify `../livebridge-examples` (`make use-npm && make verify`).
- **Session Completion:** Before ending a session, ensure quality gates pass, update `bd` issue state, commit all changes, run `git pull --rebase && git push`, and confirm `git status` is up to date with `origin`.
