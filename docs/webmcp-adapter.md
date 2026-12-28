# Dual-Surface W3C WebMCP Adapter (`WebmcpToolHost`)

`@ghchinoy/livebridge` ships a zero-dependency, dual-surface [W3C WebMCP](https://github.com/webmachinelearning/webmcp) adapter (`ts/webmcp-host.ts`) that bridges browser page tools to Gemini Live (`LiveSession` / `LiveSessionController`) while remaining compatible with external browser agents across three browser eras:

1. **Late-December 2026 W3C CG Draft (`window.toolManager` + `new ToolSource(window)` / `document.modelContext`, PRs #416, #420, #423, #426, #433, #435, #438, #439)** — split-surface provider/consumer API, `ToolSource` synchronous discovery, `exposedToOrigins` / `composedUnderAncestorOrigins`, non-`EventTarget` `ToolManager`, and `ToolExecutionError.cause`.
2. **Chrome 154–159 Origin Trial (`document.modelContext`)** — flat descriptors and `executeTool()`, including Chrome 154 JSON-string schemas and arguments.
3. **In-App Fallback Registry** — zero-configuration local execution when WebMCP is unavailable.

---

## Surface Detection Order (`detectWebmcpSurface`)

`new WebmcpToolHost()` automatically calls `detectWebmcpSurface(document, window)` in strict priority order:

| Priority | Detected Surface | `diagnostics.surface` | Registration (`registerTool`) | Discovery (`tools` / `getTools`) | Default `diagnostics.execMethod` |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **1a** | Split-surface (`ToolSource`): `window.toolManager` (`registerTool`) + `new ToolSource(window)` (PR #435) | `'window.toolManager'` | `window.toolManager` (`naturalLanguageProperties`, `exposedToOrigins`, `composedUnderAncestorOrigins`) | `ToolSource.tools` + `'change'` event | `'Tool.execute()'` |
| **1b** | Split-surface (`modelContext`): `window.toolManager` (`registerTool`) + `document.modelContext` (`getTools`) | `'window.toolManager'` | `window.toolManager` (`naturalLanguageProperties`) | `document.modelContext` | `'Tool.execute()'` |
| **1c** | Unified: `window.toolManager` (`registerTool` + `getTools`) | `'window.toolManager'` | `window.toolManager` (`naturalLanguageProperties`) | `window.toolManager` | `'Tool.execute()'` |
| **1d** | Provider-only: `window.toolManager` (`registerTool`, no consumer surface) | `'window.toolManager'` | `window.toolManager` (`naturalLanguageProperties`) | In-app `defs` fallback | `null` |
| **2** | Legacy Chrome 154–159: `document.modelContext` (`registerTool` + `getTools`) | `'document.modelContext'` | `document.modelContext` (flat descriptor) | `document.modelContext` | `'executeTool()'` |
| **3** | Absent (or `new WebmcpToolHost(makeCtx, null)`) | `'fallback'` | In-app `defs` | In-app `defs` | `null` |

For testing or custom dependency injection, `new WebmcpToolHost(makeContext, surface)` accepts:
- `undefined` — auto-detect via `detectWebmcpSurface()`.
- `null` — force in-app `'fallback'` mode.
- A single `ToolManagerLike` or `ModelContextLike` handle.
- A split-surface `{ toolManager, modelContext, toolSource, toolSourceCtor, surface? }` init object (including the direct return value of `detectWebmcpSurface(doc, win)`). Call `host.close()` (or `unmount()` returned by `host.mount()`) when tearing down a host backed by an internally created `ToolSource` so its `AbortController` releases browser observers.

---

## Browser Compatibility Matrix

| Capability | Chrome 154 (`#enable-webmcp-testing`) | Chrome 159 Origin Trial (`document.modelContext`) | Dec 2026 CG Draft (`window.toolManager`, PR #416 / #420) |
| :--- | :--- | :--- | :--- |
| **Registration descriptor** | Flat `{ name, description, inputSchema, execute }` | Flat `{ name, title, description, inputSchema, outputSchema, annotations, execute }` | `{ name, naturalLanguageProperties: { title, description, inputSchema, outputSchema, annotations }, execute }` |
| **Async readiness** | No-op | `document.modelContext.waitForToolsUntil(p)` (feature-detected) | `window.toolManager.waitForToolsUntil(p)` |
| **`getTools()` handle** | Plain `RegisteredTool` (`window`) | `Tool` WebIDL interface (`source`, prototype getters, flat fields) | `Tool` WebIDL interface (`source`, prototype getters, `naturalLanguageProperties`, `Tool#execute()`) |
| **`inputSchema` shape** | JSON string (`undefined` if omitted) | `object \| null` | `tool.naturalLanguageProperties.inputSchema` (`object \| null`) |
| **Execution** | `executeTool(tool, JSON.stringify(args), { signal })` | `executeTool(tool, args, { signal })` | `tool.execute(args, { signal })` (live handle unmodified) |
| **Return value (Issue #419)** | Serialized JSON string | Serialized JSON string | Parsed JSON object or serialized JSON string |
| **Events** | `toolchange` | `toolchange`, `toolactivated`, `toolcancel` on `document.modelContext` | `toolchange` on `document.modelContext`; `toolactivated` & `toolcancel` on `window.toolManager` |

---

## Key Invariants

1. **Live WebIDL Handle Preservation (PR #348 / PR #420):**
   `Tool` instances returned by `getTools()` use non-enumerable prototype getters and opaque internal registration IDs. `WebmcpToolHost` never spreads (`{ ...tool }`), clones, or mutates handles; it invokes `tool.execute(payload, { signal })` or `modelContext.executeTool(tool, payload, { signal })` on the exact returned handle.
2. **Ownership & Same-Window Verification:**
   Before advertising (`list()`) or invoking (`call()` / `callWithOutput()`), `WebmcpToolHost` reads metadata from `tool.naturalLanguageProperties ?? tool` and verifies:
   - `Tool.source === window` (falling back to legacy `RegisteredTool.window === window`).
   - Exact `name`, `description`, `title` (when provided), canonical key-sorted `inputSchema`, and canonical `outputSchema` match the app's own registered `WebmcpToolDefinition`.
   - Any foreign or tampered tool is dropped and recorded in `host.diagnostics.dropped`.
3. **Automatic Execution, Argument, and Result Negotiation:**
   - Prefers `tool.execute()` whenever `typeof tool.execute === 'function'`, falling back to `modelContext.executeTool()` otherwise and updating `host.diagnostics.execMethod`.
   - Automatically retries between object and JSON-string payloads on `PARSE_ERROR` (`/parse input arguments|not of type 'object'/i`), recording `host.diagnostics.argsForm` and `host.diagnostics.firstError`.
   - Accepts both serialized JSON strings and parsed JSON objects/values from tool execution (PR #426 / Issue #419), extracts structured `ToolExecutionError.cause` details (PR #423), and isolates per-invocation output metadata (`imageDataUrl`, `scheduling`, `willContinue`) across concurrent calls to the same tool.
   - Forwards browser-provided `requestUserInteraction(callback)` from native `execute(input, client)` into `makeContext(signal, requestUserInteraction)` so interactive confirmation tools work seamlessly across Chrome WebMCP and external agents.

---

## Single-Call Registration & Lifecycle (`WebmcpToolHost.mount`)

For zero-boilerplate page-tool registration with automatic `pagehide` / `beforeunload` teardown (and an explicit `unmount()` handle for SPA components), call `host.mount(tools)`:

```ts
import { LiveSession, WebmcpToolHost } from '@ghchinoy/livebridge';

const host = new WebmcpToolHost();
const { ready, unmount } = host.mount([
  {
    name: 'add_note',
    title: 'Add Scratchpad Note',
    description: 'Saves a concise note to the scratchpad.',
    inputSchema: {
      type: 'object',
      properties: { text: { type: 'string' } },
      required: ['text'],
    },
    execute: async ({ text }) => ({ result: { saved: true, text } }),
  },
]);

await ready; // resolves once all tools are registered with waitForToolsUntil
const session = new LiveSession({ mode: 'audio', toolHost: host });
// On SPA unmount: unmount() (alias: dispose()); pagehide/beforeunload cleanup
// automatically unregisters tools and aborts any internal ToolSource observer.
```

---

## Lifecycle Events & Diagnostics

When the detected event target implements `addEventListener` (`document.modelContext` or pre-PR #438 `window.toolManager`; PR #438 removed `EventTarget` inheritance from `ToolManager`), `WebmcpToolHost` subscribes to `toolactivated` and `toolcancel` and re-emits normalized `WebmcpLifecycleEvent` instances with caller attribution (`'live' | 'app' | 'external'`):

```ts
import {
  WebmcpToolHost,
  type WebmcpLifecycleEvent,
} from '@ghchinoy/livebridge';

const host = new WebmcpToolHost();

host.addEventListener('toolactivated', (ev) => {
  const e = ev as WebmcpLifecycleEvent;
  if (e.caller === 'external') {
    console.log(`External browser agent activated ${e.toolName}`);
  }
});

host.addEventListener('toolcancel', (ev) => {
  const e = ev as WebmcpLifecycleEvent;
  console.log(`Tool ${e.toolName} cancelled (caller=${e.caller})`);
});

// Inspect detected browser capabilities for badges or diagnostics panels:
const { surface, execMethod, schemaType, argsForm, dropped, conflicts } =
  host.diagnostics;
```

- `host.running` tracks active in-flight invocations via ref-counted `runSingle()` ownership (so delayed Chrome 159 `toolactivated` events arriving after fast tools resolve can never leak stale entries into `host.running`).
- Pair `WebmcpToolHost` on the Go side with `livebridge.WebmcpHeaders(livebridge.NewWebmcpHeadersFromEnv(), mux)` (`Permissions-Policy: tools=(self)` by default, or `livebridge.ToolCompositionPermissionsPolicy` = `"tool-composition=(self)"` for PR #433 browsers, plus `Origin-Trial` headers from `WEBMCP_OT_TOKEN`) and `PageToolPolicy{AllowedNames: ...}` on `DynamicHandlerConfig`.
