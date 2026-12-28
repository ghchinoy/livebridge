# Building with `livebridge`: Recipes

Task-oriented recipes pairing **`github.com/ghchinoy/livebridge`** on the server with **`@ghchinoy/livebridge`** in the browser.

> **Diátaxis navigation**
>
> - **Tutorial (First 60 Seconds):** [Quickstart](../README.md#quickstart)
> - **Explanation & Decision Guide:** [Developer Guide](developers-guide.md)
> - **WebSocket vs. WebRTC Best Practices:** [Choosing and Operating a Transport](ws-webrtc-best-practices.md)
> - **How-To Guides (Copy-Paste Patterns):** *You are here*
> - **Reference (Framing & Close Codes):** [Wire Protocol & API Reference](wire-protocol.md)
> - **Design Record:** [ADR 0001 — Multi-Transport WebRTC & Full-Duplex Architecture](adr/0001-webrtc-live-interactions.md)

---

## 1. Fixed-Persona Voice Server + Embedded Browser Bundle (Zero Node)

Use `NewFixedHandler` + `browser.Handler()` when you want a single self-contained Go binary (`go build`) with zero npm/Vite build step:

```go
clients, _ := livebridge.NewClientPoolFromEnv()

mux := http.NewServeMux()
mux.Handle("GET /livebridge.js", browser.Handler())
mux.Handle("GET /ws/live", livebridge.NewFixedHandler(livebridge.FixedHandlerConfig{
  Connector: clients,
  Spec: livebridge.SessionSpec{
    Mode:                     livebridge.ModeAudio,
    VoiceName:                "Puck",
    WelcomeMessage:           "Hi! How can I help?",
    SystemInstruction:        "You are a concise voice assistant.",
    ProactiveAudio:           livebridge.Bool(true),
    ContextWindowCompression: livebridge.Bool(true),
  },
}))
```

See [`examples/01-minimal-voice/`](../examples/01-minimal-voice/).

---

## 2. Talking Video Avatars (Preset & Custom Uploaded Images) + 1 FPS Vision

### Backend (`NewDynamicHandler`)

Per the [Google Cloud Gemini 3.8 Live Guide](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/guides/gemini-3-8-live) ([Model Card](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/gemini/3-8-live)), `BuildConnectConfig` automatically sets `ResponseModalities: [VIDEO]` (never `[AUDIO, VIDEO]`) and validates custom avatar dimensions (`>=704x1280` portrait or `>=1280x704` landscape, non-square) before dialing:

```go
mux.Handle("GET /ws", livebridge.NewDynamicHandler(livebridge.DynamicHandlerConfig{
  Connector:     clients,
  AllowedModels: []string{livebridge.DefaultModel},
  ClientOverridePolicy: livebridge.ClientOverridePolicy{
    AllowMode:             true,
    AllowAvatar:           true,
    AllowVoiceAndLanguage: true,
  },
  Defaults: livebridge.SessionSpec{
    Mode:       livebridge.ModeAvatar,
    AvatarType: "preset",
    AvatarData: "Kira",
    VoiceName:  "Kore",
  },
}))
```

### Browser (`prepareAvatarImage` + `LiveSession`)

```ts
import { LiveSession, prepareAvatarImage } from '@ghchinoy/livebridge';

const session = new LiveSession({ mode: 'avatar' });

// Optional: crop any user-selected image to 704x1280 or 1280x704 JPEG
const customAvatar = await prepareAvatarImage(rawFileDataUrl);

await session.connect({
  mode: 'avatar',
  endpoint: '/ws',
  videoElement: document.querySelector<HTMLVideoElement>('#avatar')!,
  initialPayload: {
    mode: 'avatar',
    avatarData: customAvatar, // auto-detected as "custom" by MergeSessionSpec
  },
});

// Toggle 1 FPS webcam or screen-share vision with smooth native-FPS PiP preview:
await session.toggleCamera(() => document.querySelector<HTMLVideoElement>('#pip'));
```

See [`examples/02-avatar-desk/`](../examples/02-avatar-desk/).

---

## 3. Server-Side Function Calling (`FuncRegistry`)

Every tool registered on `FuncRegistry` runs off the `Session.Receive()` loop with its own cancelable `context.Context`. If the user barges in mid-call, `ToolRunner` cancels `ctx` and drops stale responses automatically:

```go
reg := livebridge.NewFuncRegistry()
reg.Register(
  &genai.FunctionDeclaration{
    Name:        "lookup_build",
    Description: "Fetches CI build status for a branch.",
    Parameters: &genai.Schema{
      Type: genai.TypeObject,
      Properties: map[string]*genai.Schema{
        "branch": {Type: genai.TypeString},
      },
      Required: []string{"branch"},
    },
  },
  func(ctx context.Context, args map[string]any) (map[string]any, error) {
    branch, _ := args["branch"].(string)
    return map[string]any{"branch": branch, "status": "passing"}, nil
  },
)

mux.Handle("GET /ws", livebridge.NewFixedHandler(livebridge.FixedHandlerConfig{
  Connector: clients,
  Registry:  reg,
  Spec: livebridge.SessionSpec{
    Mode:               livebridge.ModeAudio,
    EnableGoogleSearch: livebridge.Bool(true),
  },
}))
```

See [`examples/03-code-assistant/`](../examples/03-code-assistant/).

---

## 4. Browser WebMCP Page Tools with Visual Snapshots + Lit 3

When tools mutate browser UI state (such as an HTML5 `<canvas>`) or register on the W3C [WebMCP](https://webmachinelearning.github.io/webmcp/) API (`window.toolManager` + `document.modelContext` on the Dec 2026 CG draft, or legacy `document.modelContext` on Chrome 154–159 Origin Trial; supported in Chrome Origin Trial 149+, Edge Origin Trial 150+, Opera AI / Neon Chat, Brave Leo AI 1.102.2, ChatGPT Desktop, and Meta Ray-Ban Display, with an official [`@w3c/webmcp-polyfill`](https://www.npmjs.com/package/@w3c/webmcp-polyfill) and [`webmcp-types`](https://www.npmjs.com/package/webmcp-types)), attach a `WebmcpToolHost` to `LiveSession` / `LiveSessionController` and enable `AllowPageTools` + `SeeVisualResults` on `NewDynamicHandler` (see [Dual-Surface W3C WebMCP Adapter](webmcp-adapter.md) for the full compatibility matrix and `WebmcpLifecycleEvent` / `WebmcpDiagnostics` details):

```ts
import { WebmcpToolError, WebmcpToolHost } from '@ghchinoy/livebridge';
import { LiveSessionController } from '@ghchinoy/livebridge/lit';
import { LitElement, html } from 'lit';

export class StudioElement extends LitElement {
  private readonly toolHost = new WebmcpToolHost();
  private readonly live = new LiveSessionController(this, {
    mode: 'audio',
    toolHost: this.toolHost,
  });

  override connectedCallback(): void {
    super.connectedCallback();
    // Signal async tool registration readiness to browser agents (WebMCP PR #373/#400):
    const ready = this.toolHost.register([
      {
        name: 'paint_badge',
        title: 'Paint status badge',
        description: 'Draws a status badge on the canvas and returns a visual snapshot.',
        inputSchema: {
          type: 'object',
          properties: {
            label: {
              type: 'string',
              description: 'Short status text to render inside the badge.',
            },
          },
          required: ['label'],
        },
        outputSchema: {
          type: 'object',
          properties: {
            drawn: { type: 'string', description: 'Label rendered on the canvas.' },
          },
          required: ['drawn'],
        },
        coalesceInFlight: true,
        execute: async (args) => {
          const label = String(args.label ?? '').trim();
          if (!label) {
            throw new WebmcpToolError('label is required; pass a short status string.');
          }
          return {
            result: { drawn: label },
            imageDataUrl: this.drawAndCaptureCanvasJpeg(label),
          };
        },
      },
    ]);
    this.toolHost.waitForToolsUntil(ready);
    void ready;
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    // Always abort registration signals on teardown to avoid stale tools/collisions:
    this.toolHost.unregisterAll();
  }

  private start() {
    return this.live.connect({
      endpoint: '/ws/live',
      advertisePageTools: true,
    });
  }

  protected override render() {
    return html`<button @click=${this.start}>${this.live.status}</button>`;
  }
}
```

### WebMCP Best Practices Checklist

Aligned with the [W3C WebMCP Best Practices](https://github.com/webmachinelearning/webmcp#best-practices) and [Chrome WebMCP Best Practices](https://developer.chrome.com/docs/ai/webmcp/best-practices):

- **Keep tools atomic and budgeted:** Aim for single-responsibility tools well under ~40 per page; register statically on simple pages or dynamically via `AbortSignal` / `unregister()` on multi-view apps.
- **Signal async setup & clean up on teardown:** Call `toolHost.waitForToolsUntil(initPromise)` when tools register after async setup (IndexedDB, config fetch) and call `toolHost.unregisterAll()` in `disconnectedCallback()`.
- **Provide `title`, `outputSchema`, and per-parameter `description`s:** Browser agent UIs display `title`, and models rely on parameter descriptions to format arguments without redundant type/enum repetition.
- **Keep tool descriptions agent-agnostic:** Put voice-specific pacing ("tell the user it will take a few seconds") in your server `SystemInstruction`, not in shared WebMCP tool descriptions seen by text-based browser agents.
- **Return actionable errors as data:** Per WebMCP PR #339, rejected `execute()` callbacks reach callers as a bare `OperationError` (dropping the message across origins; Chrome 154 used `UnknownError`). Throw `WebmcpToolError` inside `WebmcpToolHost` handlers so the model receives `{ error: "..." }` and can self-correct.
- **Annotate and harden:** Mark side-effect-free tools `readOnly: true`, destructive actions `consequential: true`, user/model-text responses `untrusted: true`, and developer-only tools `debugging: true`. Pair server-side `PageToolPolicy{AllowedNames: ...}` with `livebridge.WebmcpHeaders(livebridge.NewWebmcpHeadersFromEnv(), mux)` (sets `Permissions-Policy: tools=(self)` and multi-origin `Origin-Trial` headers from `WEBMCP_OT_TOKEN`) plus a strict CSP so foreign scripts or cross-origin frames cannot hijack tools.

---

## 5. Multi-Tab Proactive Alerts (`AlertBus` + `FormatUntrustedAlert`)

`AlertBus` buffers up to `maxBacklog` alerts while zero tabs are connected, waits for `SetupComplete` (and the greeting turn) before flushing to the first subscriber, and fans out live events across all open tabs without blocking:

```go
alerts := livebridge.NewAlertBus(16)

// Background webhook / watcher goroutine:
alerts.Publish(livebridge.Alert{
  ID:     "inc-9",
  Source: "payments-db",
  Title:  "Replica lag > 4s",
  Text:   untrustedLogSnippet,
})

// Attach to NewFixedHandler or NewDynamicHandler:
FormatAlert: func(a livebridge.Alert) (string, any) {
  prompt := livebridge.FormatUntrustedAlert(
    "Summarize this alert in one calm sentence.",
    map[string]string{"service": a.Source, "title": a.Title},
    a.Text,
    600,
  )
  card := map[string]any{"type": "proactive_alert", "id": a.ID, "summary": a.Title}
  return prompt, card
}
```

On the browser side, `LiveSession` automatically plays a warm procedural Web Audio cue via `ChimeSynth` and calls `PcmPlayer.deferPlayback(cueSeconds)` so spoken audio never overlaps the notification tone. See [`examples/04-ops-watchtower/`](../examples/04-ops-watchtower/), the external showcase apps in [`ghchinoy/livebridge-examples`](https://github.com/ghchinoy/livebridge-examples), and the full [Gemini Live Studio reference app](https://github.com/GoogleCloudPlatform/generative-ai/tree/main/gemini/multimodal-live-api/gemini-live-studio) (plus [Google AI Studio `gemini-3.8-live` docs](https://aistudio.google.com/docs/models/gemini-3.8-live) for API-key audio deployments).

---

## 6. Brokered Direct WebRTC with `gemini-live-duplex-1` (Full-Duplex + Visual HUD)

Use `github.com/ghchinoy/livebridge/interactions` on the server and `transport: 'webrtc'` on `LiveSession` for overlapping full-duplex conversations over the Gemini Live Interactions API (`v1beta`, `GEMINI_API_KEY`). *(Currently available on the Gemini Developer API only; Vertex AI deployments use the `BidiGenerateContent` WebSocket transport.)*

### Backend (`interactions.NewWebRTCHandler`)

```go
h := interactions.NewWebRTCHandler(interactions.WebRTCHandlerConfig{
  AllowedModels: interactions.DefaultAllowedModels(),
  SessionSecret: []byte(os.Getenv("SESSION_SECRET")), // Shared across stateless replicas
  Registry:      reg, // Executed via HMAC-scoped POST /api/live/duplex/tools
  AllowPageTools: true,
  PageToolPolicy: livebridge.PageToolPolicy{
    AllowedNames: map[string]bool{"add_note": true},
  },
  ClientOverridePolicy: livebridge.ClientOverridePolicy{
    AllowVoiceAndLanguage:  true,
    AllowSystemInstruction: true,
    AllowGoogleSearch:      true,
  },
  ClientDuplexPolicy: interactions.ClientDuplexPolicy{
    AllowBackchannel:     true,
    AllowInterruption:    true,
    AllowSilentSeedInput: true,
    AllowVisualHUD:       true,
    AllowGreetFirst:      true,
  },
  // Privacy-safe stateless lifecycle telemetry (no prompts, args, or tokens):
  OnSessionStart: func(ev interactions.SessionStartEvent) {
    slog.Info("webrtc session started", "model", ev.Model, "mode", ev.Mode, "server_tools", ev.ServerTools)
  },
  OnToolCall: func(ev interactions.ToolCallEvent) {
    slog.Info("webrtc tool completed", "tool", ev.Tool, "execMs", ev.ExecMs, "is_error", ev.IsError, "timed_out", ev.TimedOut)
  },
  OnSessionEnd: func(ev interactions.SessionEndEvent) {
    slog.Info("webrtc session ended", "mode", ev.Mode, "durationMs", ev.DurationMs, "revoked", ev.Revoked)
  },
})

mux.Handle("/api/live/duplex", h)
mux.Handle("/api/live/duplex/", h)
```

### Browser (`LiveSession` + Keyed `RollingCaptionRow` + `VisualHudChannel`)

Avoid calling `replaceChildren()` on `aria-live="polite"` caption panes. Key rolling caption DOM nodes by `RollingCaptionRow.id` using `getSpeakerLabel`, and fall back to `syncTranscriptLog` when `rollingCaptions.rows` is empty:

```ts
import {
  LiveSession,
  getSpeakerLabel,
  syncTranscriptLog,
  type RollingCaptionRow,
} from '@ghchinoy/livebridge'; // or '/livebridge.js'

const session = new LiveSession({ mode: 'audio', toolHost });
const captionPane = document.querySelector<HTMLElement>('#captions')!;
const captionNodes = new Map<number, { el: HTMLElement; textEl: HTMLElement }>();
const labels = { user: 'You', assistant: 'Gemini' };

function renderCaptions(rows: readonly RollingCaptionRow[]) {
  if (rows.length === 0) {
    for (const entry of captionNodes.values()) entry.el.remove();
    captionNodes.clear();
    syncTranscriptLog(captionPane, session.transcript.slice(-3), { labels });
    return;
  }
  const active = new Set(rows.map((r) => r.id));
  for (const [id, entry] of captionNodes) {
    if (!active.has(id)) {
      entry.el.remove();
      captionNodes.delete(id);
    }
  }
  for (const row of rows) {
    let entry = captionNodes.get(row.id);
    if (!entry) {
      const el = document.createElement('div');
      el.className = `cap-row ${row.source}`;
      const who = document.createElement('span');
      who.textContent = getSpeakerLabel(row.source === 'user' ? 'user' : 'assistant', labels);
      const textEl = document.createElement('span');
      el.append(who, textEl);
      captionPane.appendChild(el);
      entry = { el, textEl };
      captionNodes.set(row.id, entry);
    }
    const nextText = row.interim ? `${row.text} ${row.interim}`.trim() : row.text;
    if (entry.textEl.textContent !== nextText) entry.textEl.textContent = nextText;
  }
}

session.addEventListener('change', () => {
  // 3-row rolling window for overlapping user & model speech
  renderCaptions(session.rollingCaptions?.rows ?? []);
});

await session.connect({
  transport: 'webrtc',
  endpoint: '/api/live/duplex',
  advertisePageTools: true,
  initialPayload: {
    liveModel: 'gemini-live-duplex-1',
    voiceName: 'Puck',
    languageCode: 'en-US',
    systemInstruction: 'You are a concise full-duplex voice partner.',
  },
  duplex: {
    backchannel: 'HIGH',
    interruption: 'LOW',
    enableVisualHud: true,
  },
  onUsage: (usage) => renderCumulativeUsage(usage),
});

// Burst 2-3 silent cue frames on stream_id: "hud" (returns to audio-only billing after ~1s)
const hud = session.createHudChannel();
await hud?.sendBurst({ text: 'SLOW DOWN', urgent: false });
```

See [`examples/05-duplex-webrtc/`](../examples/05-duplex-webrtc/) and [WebSocket vs. WebRTC Best Practices](ws-webrtc-best-practices.md).

---

## 7. Privacy-Safe Session Telemetry & Accessible Live Transcripts

### Backend WebSocket Telemetry (`SessionStats` + `BridgeConfig.OnSessionEnd` / `SessionHooks.OnSessionEnd`)

`Bridge` collects structural counters (`Turns`, `InterruptedTurns`, `ToolCalls`, `ToolCancellations`, `ToolCounts`, `DurationMs`) in `livebridge.SessionStats` without retaining prompts, transcripts, or tool arguments. Attach `BridgeConfig.OnSessionEnd` for handler-wide metrics and optionally `SessionHooks.OnSessionEnd` inside `SessionSetup` for request-scoped correlation (both callbacks run in order: handler-level first, then per-session):

```go
mux.Handle("GET /ws/live", livebridge.NewFixedHandler(livebridge.FixedHandlerConfig{
  Connector: clients,
  Spec:      spec,
  Bridge: livebridge.BridgeConfig{
    OnSessionEnd: func(stats livebridge.SessionStats) {
      slog.Info("live session ended",
        "turns", stats.Turns,
        "interruptedTurns", stats.InterruptedTurns,
        "toolCalls", stats.ToolCalls,
        "toolCancellations", stats.ToolCancellations,
        "toolCounts", stats.ToolCounts,
        "durationMs", stats.DurationMs,
      )
    },
  },
  SessionSetup: func(ctx context.Context, r *http.Request, spec livebridge.SessionSpec) (livebridge.SessionHooks, error) {
    traceID := r.Header.Get("X-Cloud-Trace-Context")
    return livebridge.SessionHooks{
      OnSessionEnd: func(stats livebridge.SessionStats) {
        slog.Info("session metrics",
          "trace", traceID,
          "turns", stats.Turns,
          "durationMs", stats.DurationMs,
        )
      },
    }, nil
  },
}))
```

### Browser Accessible Live Transcript (`syncTranscriptLog` + `getSpeakerLabel`)

`syncTranscriptLog` configures `role="log"`, `aria-live="polite"`, `aria-relevant="additions text"`, and `tabindex="0"`, preserves existing sibling DOM nodes across streaming deltas, and updates partial turns in place:

```ts
import { LiveSession, syncTranscriptLog, getSpeakerLabel } from '@ghchinoy/livebridge';

const transcriptEl = document.querySelector<HTMLElement>('#transcript')!;
const session = new LiveSession({ mode: 'audio' });

session.addEventListener('change', () => {
  syncTranscriptLog(transcriptEl, session.transcript, {
    labels: { user: 'You', assistant: 'Assistant', tool: 'Tool' },
    // Optional custom DOM builder using getSpeakerLabel():
    renderItem: (item, ctx) => {
      const card = document.createElement('div');
      card.className = `turn ${item.type}`;
      const speaker = document.createElement('div');
      speaker.className = 'turn-speaker';
      speaker.textContent = getSpeakerLabel(item.type, { assistant: 'Agent' });
      const body = document.createElement('div');
      body.className = 'turn-text';
      body.dataset.transcriptText = '';
      body.textContent = ctx.text;
      card.append(speaker, body);
      return { element: card, textElement: body };
    },
  });
});
```

See [`examples/01-minimal-voice/index.html`](../examples/01-minimal-voice/index.html) and [`examples/06-managed-agent/index.html`](../examples/06-managed-agent/index.html).

---

## 8. Genkit Go Tools, OpenTelemetry Trace Correlation & Graceful `SIGTERM` Shutdown

### Bridging Typed Genkit Go Tools (`FuncRegistry.RegisterJSON`)

`FuncRegistry.RegisterJSON` accepts standard JSON Schema maps directly via `genai.FunctionDeclaration.ParametersJsonSchema` (stripping `$schema`/`$id` meta-keywords and defaulting empty `struct{}` schemas to `{"type":"object","properties":{}}`) and executes raw JSON handlers—eliminating hand-written `*genai.Schema` converters on both WebSocket Bidi and WebRTC Interactions (`livebridge/interactions`):

```go
func registerGenkitTool[In, Out any](reg *livebridge.FuncRegistry, tool *ai.ToolAction[In, Out]) {
  def := tool.Definition()
  reg.RegisterJSON(livebridge.JSONToolSpec{
    Name:        def.Name,
    Description: def.Description,
    InputSchema: def.InputSchema,
  }, func(ctx context.Context, input json.RawMessage) (json.RawMessage, error) {
    out, err := tool.RunJSONWithTelemetry(ctx, input, nil)
    if err != nil {
      return nil, err
    }
    // Unwrap Genkit's {"output": ...} telemetry envelope when present.
    var env struct {
      Output json.RawMessage `json:"output"`
    }
    if json.Unmarshal(out.Result, &env) == nil && len(env.Output) > 0 {
      return env.Output, nil
    }
    return out.Result, nil
  })
}
```

### Parenting OpenTelemetry / Genkit Spans (`FuncRegistry.Use` + `ToolCallContextFrom`)

Both WebSocket (`ToolRunner`) and WebRTC (`interactions.NewWebRTCHandler`) automatically attach a `livebridge.ToolCallContext` (`SessionID`, `InteractionID`, `CallID`, `ToolName`, `Transport`) to `ctx` before invoking `FuncRegistry` middleware and handlers. Register an OpenTelemetry middleware once via `reg.Use(...)` so downstream `tool.RunJSONWithTelemetry(ctx, ...)` and `genkit.RunWithContext(ctx, ...)` spans automatically inherit the parent span:

```go
reg.Use(func(next livebridge.ToolFuncWithMeta) livebridge.ToolFuncWithMeta {
  return func(ctx context.Context, args map[string]any) (map[string]any, livebridge.ToolResponseMeta, error) {
    meta, _ := livebridge.ToolCallContextFrom(ctx)
    ctx, span := tracer.Start(ctx, "livebridge.tool."+meta.ToolName,
      trace.WithAttributes(
        attribute.String("livebridge.session_id", meta.SessionID),
        attribute.String("livebridge.interaction_id", meta.InteractionID),
        attribute.String("livebridge.call_id", meta.CallID),
        attribute.String("livebridge.transport", meta.Transport),
      ),
    )
    defer span.End()
    return next(ctx, args)
  }
})
```

### Graceful `SIGTERM` Shutdown with `genkit.Init(ctx)`

`genkit.Init(ctx)` registers OS `SIGINT`/`SIGTERM` signal handlers for its reflection/telemetry runtime, which overrides Go's default process exit on `SIGTERM` and can leave a bare `srv.ListenAndServe()` hanging on shutdown. Share a single `signal.NotifyContext` between `genkit.Init(ctx)` and `livebridge.RunHTTPServer(ctx, srv)`:

```go
ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
defer stop()

g := genkit.Init(ctx)
// Register Genkit flows and tools on g, bridge tools into reg via RegisterJSON...

srv := livebridge.NewHTTPServer(addr, handler)
if err := livebridge.RunHTTPServer(ctx, srv); err != nil {
  log.Fatal(err)
}
```
