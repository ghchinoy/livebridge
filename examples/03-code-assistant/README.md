# 03 · Code Assistant

Voice-and-avatar codebase explorer and architecture diagram generator built directly on **`github.com/ghchinoy/livebridge`**, **`github.com/ghchinoy/livebridge/auth`**, and **`github.com/ghchinoy/livebridge/browser`**—zero copied switchboard or Web Audio boilerplate.

Verify exact application line counts (excluding `main_test.go` and this README) from the repository root with `make check-docs-loc`:

| File | Total Lines | Non-Empty Lines | Role |
| :--- | ---: | ---: | :--- |
| `main.go` | 185 | 166 | HTTP server, `livebridge.NewFixedHandler`, `auth.ServerGuard` (loopback/IAP/ticket auth, `HostGuard`, `IPRateLimiter`, `SessionCap`), confined diagram route |
| `tools.go` | 532 | 505 | `FuncRegistry` tools (`list_directory`, `read_file` via `os.OpenRoot`, `generate_diagram` with comment/concat/HTML-label DOT validation, per-user isolation, and pruning) |
| `index.html` | 200 | 189 | UI shell importing `LiveSession` from `/livebridge.js` |
| **Total (3 files)** | **917** | **860** | Complete single-binary Go + browser application |

## Capabilities

- **Sandboxed Workspace Tools (`FuncRegistry`):** `list_directory` and `read_file` (confined to `WORKSPACE_ROOT` via `os.OpenRoot`), plus `generate_diagram` (Graphviz DOT -> PNG; install `dot` via `brew install graphviz` for PNG rendering). Rendered PNGs are served over a confined `GET /diagrams/{name}` route (`os.OpenRoot` + `Cache-Control: no-store`), and `diagramsDir` automatically prunes the oldest `.png`/`.dot` pairs beyond the 50 most recent diagrams to bound disk growth during long-running local sessions.
- **Google Search Grounding:** Enabled alongside function declarations via `SessionSpec.EnableGoogleSearch`.
- **Voice or Talking Avatar (`?avatar=Kira`):** `SpecFromRequest` upgrades the session from 24 kHz binary PCM to muxed H.264/AAC fMP4 video on demand.

## Quickstart

```bash
export GOOGLE_CLOUD_PROJECT="your-gcp-project"
WORKSPACE_ROOT="../.." go run .
```

Open the one-time loopback bootstrap URL printed to stderr (for example `http://127.0.0.1:8083/?bootstrap=<token>`), click **Connect**, and try asking:
- *"List the files in the root directory and explain what `handler.go` does."*
- *"Generate an architecture diagram showing how `Bridge`, `ToolRunner`, and `AlertBus` interact."*

## Verify

```bash
go test -race -v .
```
