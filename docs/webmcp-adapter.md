# Dual-Surface W3C WebMCP Adapter (`WebmcpToolHost`)

`@ghchinoy/livebridge` ships a zero-dependency, dual-surface [W3C WebMCP](https://github.com/webmachinelearning/webmcp) adapter (`ts/webmcp-host.ts`) that bridges browser page tools to Gemini Live (`LiveSession` / `LiveSessionController`) while remaining compatible with external browser agents across three browser eras:

1. **December 2026 W3C CG Draft (`window.toolManager` + `document.modelContext`, PR #416 & PR #420, Issue #419)** — split-surface provider/consumer API (or unified `window.toolManager` polyfills).
2. **Chrome 154–159 Origin Trial (`document.modelContext`)** — flat descriptors and `executeTool()`, including Chrome 154 JSON-string schemas and arguments.
3. **In-App Fallback Registry** — zero-configuration local execution when WebMCP is unavailable.

---

## Surface Detection Order (`detectWebmcpSurface`)

`new WebmcpToolHost()` automatically calls `detectWebmcpSurface(document, window)` in strict priority order:

| Priority | Detected Surface | `diagnostics.surface` | Registration (`registerTool`) | Discovery (`getTools`) | Default `diagnostics.execMethod` |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **1a** | Split-surface: `window.toolManager` (`registerTool`) + `document.modelContext` (`getTools`) | `'window.toolManager'` | `window.toolManager` (`naturalLanguageProperties`) | `document.modelContext` | `'Tool.execute()'` |
| **1b** | Unified: `window.toolManager` (`registerTool` + `getTools`) | `'window.toolManager'` | `window.toolManager` (`naturalLanguageProperties`) | `window.toolManager` | `'Tool.execute()'` |
| **1c** | Provider-only: `window.toolManager` (`registerTool`, no `getTools` on either surface) | `'window.toolManager'` | `window.toolManager` (`naturalLanguageProperties`) | In-app `defs` fallback | `null` |
| **2** | Legacy Chrome 154–159: `document.modelContext` (`registerTool` + `getTools`) | `'document.modelContext'` | `document.modelContext` (flat descriptor) | `document.modelContext` | `'executeTool()'` |
| **3** | Absent (or `new WebmcpToolHost(makeCtx, null)`) | `'fallback'` | In-app `defs` | In-app `defs` | `null` |

For testing or custom dependency injection, `new WebmcpToolHost(makeContext, surface)` accepts:
- `undefined` — auto-detect via `detectWebmcpSurface()`.
- `null` — force in-app `'fallback'` mode.
- A single `ToolManagerLike` or `ModelContextLike` handle.
- A split-surface `{ toolManager, modelContext, surface? }` init object (including the direct return value of `detectWebmcpSurface(doc, win)`).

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
   - Accepts both serialized JSON strings and parsed JSON objects/values from tool execution (Issue #419).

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
// On SPA unmount: unmount(); (pagehide/beforeunload cleanup is wired automatically)
```

---

## Lifecycle Events & Diagnostics

`WebmcpToolHost` subscribes to `toolactivated` and `toolcancel` on the active event target (`window.toolManager` when present, else `document.modelContext`) and re-emits normalized `WebmcpLifecycleEvent` instances with caller attribution (`'live' | 'app' | 'external'`):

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
- Pair `WebmcpToolHost` on the Go side with `livebridge.WebmcpHeaders(livebridge.NewWebmcpHeadersFromEnv(), mux)` (`Permissions-Policy: tools=(self)` + `Origin-Trial` headers from `WEBMCP_OT_TOKEN`) and `PageToolPolicy{AllowedNames: ...}` on `DynamicHandlerConfig`.
