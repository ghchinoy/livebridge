# 06 · Managed Agent Voice (Standard Handler + `SessionSetup`)

Demonstrates wiring a stateful per-session `managedagent.Coordinator` into `livebridge.NewFixedHandler` via `managedagent.NewSessionSetup` — zero custom WebSocket handler boilerplate, isolated per-session `AlertBus`, pre-connect tool declarations, aligned `ToolTimeout` (`DefaultJobTimeout = 4m`), and automatic deferred `Coordinator.Close()`.

## Quickstart

```bash
export GEMINI_API_KEY="your-api-key"
go run .
```

Open <http://localhost:8086>, click **Start Voice**, and ask the assistant to write Python code, analyze data, or plot a chart in the Managed Agent sandbox.

## Verify

```bash
go test -race -v .
```
