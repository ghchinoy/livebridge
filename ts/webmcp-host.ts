// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

import type { FunctionResponseScheduling } from './live-socket.js';

export type FunctionBehavior = 'BLOCKING' | 'NON_BLOCKING';

export type WebmcpSurface =
  'window.toolManager' | 'document.modelContext' | 'fallback';

export type WebmcpExecMethod = 'Tool.execute()' | 'executeTool()' | null;

export interface WebmcpAnnotations {
  readOnlyHint?: boolean;
  consequentialHint?: boolean;
  untrustedContentHint?: boolean;
  debugging?: boolean;
}

/**
 * Model-facing tool metadata nested under `naturalLanguageProperties` in the
 * December 2026 W3C WebMCP CG draft (PR #416).
 */
export interface WebmcpNaturalLanguageProperties {
  title?: string;
  description: string;
  inputSchema?: Record<string, unknown> | string | null;
  outputSchema?: Record<string, unknown> | string | null;
  annotations?: WebmcpAnnotations | null;
}

export interface WebmcpRegisteredTool {
  name: string;
  title?: string;
  description?: string;
  inputSchema?: Record<string, unknown> | string | null;
  outputSchema?: Record<string, unknown> | string | null;
  /** Dec 2026 W3C WebMCP CG draft (PR #416): metadata nested under naturalLanguageProperties. */
  naturalLanguageProperties?: WebmcpNaturalLanguageProperties | null;
  /** Dec 2026 W3C WebMCP CG draft (PR #420): Tool#execute() replaces ModelContext#executeTool(). */
  execute?: (
    input?: Record<string, unknown> | string,
    options?: { signal?: AbortSignal },
  ) => Promise<unknown>;
  /** WebMCP `Tool.source` (`WindowProxy?`; `null` if owner document is no longer fully active). */
  source?: Window | null;
  /** Legacy pre-PR #348 `RegisteredTool.window`. */
  window?: Window;
  origin?: string;
  annotations?: WebmcpAnnotations | null;
}

/**
 * Callback exposed by WebMCP clients (`client.requestUserInteraction`) so an
 * interactive tool (file picker, confirmation dialog) can pause and request
 * user activation cleanly when invoked by an external browser agent.
 */
export type WebmcpUserInteractionCallback = <T = unknown>(
  callback: () => Promise<T> | T,
) => Promise<T>;

/** Execution options / client object passed as the 2nd argument to WebMCP `execute()`. */
export interface WebmcpNativeExecuteOptions {
  signal?: AbortSignal;
  requestUserInteraction?: WebmcpUserInteractionCallback;
}

/** Registration descriptor for `window.toolManager.registerTool()` (W3C WebMCP PR #416). */
export interface ToolManagerToolDescriptor {
  name: string;
  naturalLanguageProperties: {
    title?: string;
    description: string;
    inputSchema?: Record<string, unknown>;
    outputSchema?: Record<string, unknown>;
    annotations?: WebmcpAnnotations;
  };
  execute: (
    input: Record<string, unknown> | string,
    options?: WebmcpNativeExecuteOptions,
  ) => Promise<unknown>;
}

/** Legacy flat registration descriptor for Chrome 154–159 `document.modelContext.registerTool()`. */
export interface LegacyModelContextToolDescriptor {
  name: string;
  title?: string;
  description: string;
  inputSchema?: Record<string, unknown>;
  outputSchema?: Record<string, unknown>;
  annotations?: WebmcpAnnotations;
  execute: (
    input: Record<string, unknown> | string,
    options?: WebmcpNativeExecuteOptions,
  ) => Promise<unknown>;
}

/**
 * Registration options for `ToolManager.registerTool()` (W3C WebMCP PR #433 & PR #439).
 * Supports both the Dec 24, 2026 spec-head names (`exposedToOrigins`,
 * `composedUnderAncestorOrigins`) and the earlier `exposedTo` alias.
 */
export interface ToolManagerRegisterToolOptions {
  signal?: AbortSignal;
  exposedToOrigins?: string[];
  composedUnderAncestorOrigins?: string[];
  /** @deprecated Renamed to `exposedToOrigins` in W3C WebMCP PR #439. */
  exposedTo?: string[];
}

/** Options passed to `new ToolSource(window, options)` (W3C WebMCP PR #435). */
export interface ToolSourceOptions {
  fromOrigins?: string[];
  signal?: AbortSignal;
}

/**
 * W3C WebMCP `ToolSource` observer interface (PR #435, replacing
 * `document.modelContext.getTools()`). Exposes a synchronous `tools` snapshot
 * and dispatches `'change'` whenever the active tool list updates.
 */
export interface ToolSourceLike extends EventTarget {
  readonly source: Window;
  readonly tools: readonly WebmcpRegisteredTool[];
}

/** Constructor signature for global `window.ToolSource` (W3C WebMCP PR #435). */
export interface ToolSourceConstructor {
  new (source: Window, options?: ToolSourceOptions): ToolSourceLike;
}

/**
 * December 2026 W3C WebMCP `window.toolManager` provider interface (PR #416 / PR #438).
 * Owns `registerTool()` and `waitForToolsUntil()`. Note that PR #438 removed
 * `EventTarget` inheritance and `toolactivated`/`toolcancel` events, so event
 * listener methods are optional.
 */
export interface ToolManagerLike {
  registerTool(
    tool: ToolManagerToolDescriptor,
    options?: ToolManagerRegisterToolOptions,
  ): Promise<void> | void;
  waitForToolsUntil?(promise: Promise<unknown>): void;
  /** Optional when a unified surface or polyfill also exposes `getTools()` on `window.toolManager`. */
  getTools?(options?: {
    fromOrigins?: string[];
  }): Promise<WebmcpRegisteredTool[]>;
  addEventListener?: EventTarget['addEventListener'];
  removeEventListener?: EventTarget['removeEventListener'];
}

/**
 * W3C WebMCP `document.modelContext` interface.
 * - On Dec 2026 split-surface drafts (PR #416 + PR #420): exposes `getTools()`
 *   and `toolchange` while returning live `Tool` handles with `Tool#execute()`.
 * - On Chrome 154–159 Origin Trial: also exposes flat `registerTool()`,
 *   `executeTool()`, `waitForToolsUntil()`, `toolactivated`, and `toolcancel`.
 */
export interface ModelContextLike extends EventTarget {
  registerTool?(
    tool: LegacyModelContextToolDescriptor,
    options?: ToolManagerRegisterToolOptions,
  ): Promise<void> | void;
  waitForToolsUntil?(promise: Promise<unknown>): void;
  getTools(options?: {
    fromOrigins?: string[];
  }): Promise<WebmcpRegisteredTool[]>;
  /** Present on Chrome 154–159 `document.modelContext`; removed on PR #420 (`Tool#execute()`). */
  executeTool?(
    tool: WebmcpRegisteredTool,
    input?: Record<string, unknown> | string,
    options?: { signal?: AbortSignal },
  ): Promise<unknown>;
}

export interface DetectedWebmcpSurface {
  surface: WebmcpSurface;
  /** Provider surface (`window.toolManager` on Dec 2026 CG draft, else `null`). */
  toolManager: ToolManagerLike | null;
  /** Legacy discovery/execution surface (`document.modelContext`, or unified `window.toolManager`). */
  modelContext: ModelContextLike | null;
  /** PR #435 `ToolSource` constructor when exposed on `window`, else `null`. */
  toolSourceCtor: ToolSourceConstructor | null;
  /** Primary native handle (`window.toolManager` when present, else `document.modelContext`). */
  host: ToolManagerLike | ModelContextLike | null;
}

export interface WebmcpSurfaceInit {
  toolManager?: ToolManagerLike | null;
  modelContext?: ModelContextLike | null;
  /** Pre-constructed `ToolSource` observer (PR #435) for discovery/testing. */
  toolSource?: ToolSourceLike | null;
  /** Optional `ToolSource` constructor (PR #435) to instantiate against `window`. */
  toolSourceCtor?: ToolSourceConstructor | null;
  surface?: WebmcpSurface;
}

/**
 * Probes the active native WebMCP surfaces in priority order:
 * 1. `window.toolManager` (+ `window.ToolSource` on PR #435, or
 *    `document.modelContext` for `getTools()` in PR #416/#420 split-surface mode,
 *    or unified `window.toolManager.getTools()` when present).
 * 2. Legacy `document.modelContext` (`registerTool` + `getTools`) — Chrome 154–159 Origin Trial.
 * 3. `fallback` when neither surface is present.
 */
export function detectWebmcpSurface(
  doc: Document | undefined = typeof document !== 'undefined'
    ? document
    : undefined,
  win: Window | undefined = typeof window !== 'undefined' ? window : undefined,
): DetectedWebmcpSurface {
  const rawTm = win
    ? (win as unknown as { toolManager?: ToolManagerLike }).toolManager
    : undefined;
  const tm =
    rawTm && typeof rawTm.registerTool === 'function' ? rawTm : undefined;

  const rawToolSource = win
    ? (win as unknown as { ToolSource?: ToolSourceConstructor }).ToolSource
    : undefined;
  const toolSourceCtor =
    typeof rawToolSource === 'function' ? rawToolSource : null;

  const rawMc = doc
    ? (doc as unknown as { modelContext?: ModelContextLike }).modelContext
    : undefined;
  const mc = rawMc && typeof rawMc.getTools === 'function' ? rawMc : undefined;

  if (tm) {
    const reader: ModelContextLike | null =
      typeof tm.getTools === 'function'
        ? (tm as unknown as ModelContextLike)
        : (mc ?? null);
    return {
      surface: 'window.toolManager',
      toolManager: tm,
      modelContext: reader,
      toolSourceCtor,
      host: tm,
    };
  }

  if (mc && typeof mc.registerTool === 'function') {
    return {
      surface: 'document.modelContext',
      toolManager: null,
      modelContext: mc,
      toolSourceCtor,
      host: mc,
    };
  }

  return {
    surface: 'fallback',
    toolManager: null,
    modelContext: null,
    toolSourceCtor: null,
    host: null,
  };
}

/**
 * Returns the native WebMCP discovery surface (`window.toolManager` when unified,
 * or `document.modelContext` on split-surface / Chrome 154–159) when available,
 * else `null`. Prefer `detectWebmcpSurface()` when you need both handles.
 */
export function nativeModelContext(
  doc: Document | undefined = typeof document !== 'undefined'
    ? document
    : undefined,
  win: Window | undefined = typeof window !== 'undefined' ? window : undefined,
): ModelContextLike | null {
  return detectWebmcpSurface(doc, win).modelContext;
}

export interface WebmcpToolInfo {
  name: string;
  description: string;
  inputSchema?: Record<string, unknown>;
  behavior?: FunctionBehavior;
}

export type PageToolSpec = WebmcpToolInfo;

export type WebmcpToolResult = Record<string, unknown>;
export type WebmcpCaller = 'live' | 'app' | 'external';

export interface WebmcpToolExecutionOutput {
  result: WebmcpToolResult;
  imageDataUrl?: string;
  scheduling?: FunctionResponseScheduling;
  willContinue?: boolean;
}

export interface WebmcpToolDefinition<
  TCtx = {
    signal: AbortSignal;
    requestUserInteraction?: WebmcpUserInteractionCallback;
  },
> {
  name: string;
  /** Human-readable, localized label for browser agent UIs (`title` / `naturalLanguageProperties.title`). */
  title?: string;
  description: string;
  inputSchema?: Record<string, unknown>;
  outputSchema?: Record<string, unknown>;
  behavior?: FunctionBehavior;
  readOnly?: boolean;
  consequential?: boolean;
  untrusted?: boolean;
  debugging?: boolean;
  /** Optional secure origins permitted to discover/call this tool cross-origin (W3C WebMCP PR #439). */
  exposedToOrigins?: string[];
  /** Optional ancestor origins allowed to compose this document's tool in iframes (W3C WebMCP PR #433/#439). */
  composedUnderAncestorOrigins?: string[];
  /** @deprecated Alias for `exposedToOrigins` (kept for backward compatibility). */
  exposedTo?: string[];
  coalesceInFlight?: boolean;
  execute: (
    args: Record<string, unknown>,
    ctx: TCtx,
  ) => Promise<WebmcpToolExecutionOutput>;
}

export class WebmcpToolError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'WebmcpToolError';
  }
}

export class WebmcpCallEvent extends Event {
  readonly caller: WebmcpCaller;
  readonly name: string;
  readonly args: Record<string, unknown>;
  readonly result: WebmcpToolResult;
  readonly imageDataUrl: string | undefined;
  readonly ms: number;

  constructor(
    caller: WebmcpCaller,
    name: string,
    args: Record<string, unknown>,
    result: WebmcpToolResult,
    ms: number,
    imageDataUrl?: string,
  ) {
    super('call');
    this.caller = caller;
    this.name = name;
    this.args = args;
    this.result = result;
    this.ms = ms;
    this.imageDataUrl = imageDataUrl;
  }
}

/**
 * Normalized WebMCP tool lifecycle event (`toolactivated` or `toolcancel`)
 * emitted by `WebmcpToolHost` with caller attribution (`live` | `app` | `external`).
 */
export class WebmcpLifecycleEvent extends Event {
  readonly toolName: string;
  readonly caller: WebmcpCaller;

  constructor(
    type: 'toolactivated' | 'toolcancel',
    toolName: string,
    caller: WebmcpCaller,
  ) {
    super(type);
    this.toolName = toolName;
    this.caller = caller;
  }
}

export interface WebmcpDiagnostics {
  surface: WebmcpSurface;
  execMethod: WebmcpExecMethod;
  schemaType: string;
  argsForm: 'object' | 'string' | null;
  firstError: string;
  dropped: string[];
  conflicts: string[];
}

/** Deterministic key-sorted JSON serialization for schema and argument comparison. */
export function canonicalJSON(value: unknown): string {
  return JSON.stringify(value, (_k, v: unknown) =>
    v && typeof v === 'object' && !Array.isArray(v)
      ? Object.fromEntries(
          Object.entries(v as Record<string, unknown>).sort(([a], [b]) =>
            a < b ? -1 : a > b ? 1 : 0,
          ),
        )
      : v,
  );
}

export function annotationsFor(
  def: Pick<
    WebmcpToolDefinition<unknown>,
    'readOnly' | 'consequential' | 'untrusted' | 'debugging'
  >,
): WebmcpAnnotations | undefined {
  const a: WebmcpAnnotations = {
    ...(def.readOnly ? { readOnlyHint: true } : {}),
    ...(def.consequential ? { consequentialHint: true } : {}),
    ...(def.untrusted ? { untrustedContentHint: true } : {}),
    ...(def.debugging ? { debugging: true } : {}),
  };
  return Object.keys(a).length ? a : undefined;
}

export function asObject(value: unknown): Record<string, unknown> | null {
  let v = value;
  if (typeof v === 'string') {
    try {
      v = JSON.parse(v) as unknown;
    } catch {
      return null;
    }
  }
  return v && typeof v === 'object' && !Array.isArray(v)
    ? (v as Record<string, unknown>)
    : null;
}

const PARSE_ERROR = /parse input arguments|not of type 'object'/i;

function isFromCurrentWindow(
  tool: WebmcpRegisteredTool,
  currentWindow: Window | undefined,
): boolean {
  if (tool.source !== undefined) return tool.source === currentWindow;
  if (tool.window !== undefined) return tool.window === currentWindow;
  return true;
}

function toolMeta(tool: WebmcpRegisteredTool): {
  title?: string;
  description: string;
  inputSchema?: Record<string, unknown> | string | null;
  outputSchema?: Record<string, unknown> | string | null;
  annotations?: WebmcpAnnotations | null;
} {
  const nlp = tool.naturalLanguageProperties;
  if (nlp !== undefined && nlp !== null) {
    return {
      title: nlp.title ?? tool.title,
      description: nlp.description ?? tool.description ?? '',
      inputSchema: nlp.inputSchema,
      outputSchema: nlp.outputSchema,
      annotations: nlp.annotations,
    };
  }
  return {
    title: tool.title,
    description: tool.description ?? '',
    inputSchema: tool.inputSchema,
    outputSchema: tool.outputSchema,
    annotations: tool.annotations,
  };
}

function isSurfaceInit(
  value: ModelContextLike | ToolManagerLike | WebmcpSurfaceInit,
): value is WebmcpSurfaceInit {
  return (
    typeof value === 'object' &&
    value !== null &&
    typeof (value as ModelContextLike).registerTool !== 'function' &&
    typeof (value as ModelContextLike).getTools !== 'function' &&
    ('toolManager' in value ||
      'modelContext' in value ||
      'toolSource' in value ||
      'toolSourceCtor' in value ||
      'surface' in value)
  );
}

function inferSingleSurface(
  handle: ModelContextLike | ToolManagerLike,
  explicit?: WebmcpSurface,
): WebmcpSurface {
  if (explicit) return explicit;
  if (typeof window !== 'undefined') {
    const tm = (window as unknown as { toolManager?: unknown }).toolManager;
    if (tm && handle === tm) return 'window.toolManager';
  }
  if (typeof document !== 'undefined') {
    const dm = (document as unknown as { modelContext?: unknown }).modelContext;
    if (dm && handle === dm) return 'document.modelContext';
  }
  // PR #420 removes executeTool() on ToolManager in favor of Tool#execute().
  return typeof (handle as ModelContextLike).executeTool === 'function'
    ? 'document.modelContext'
    : 'window.toolManager';
}

/**
 * Framework-agnostic dual-surface WebMCP and fallback tool host:
 * - Supports Dec 2026 W3C WebMCP CG draft (`window.toolManager` + `document.modelContext`
 *   split-surface or unified `window.toolManager`, `naturalLanguageProperties`,
 *   `Tool#execute()`, parsed JSON or JSON string results, and `toolactivated`/`toolcancel`).
 * - Preserves full compatibility with Chrome 154–159 Origin Trial (`document.modelContext`,
 *   flat descriptors, `executeTool()`, and automatic JSON-string/object argument negotiation).
 * - Falls back seamlessly to an in-app registry when WebMCP is unavailable.
 * - Verifies tool ownership (name, title, description, canonical input/output schemas,
 *   and `Tool.source === window` / legacy `RegisteredTool.window`) without cloning live handles.
 * - Optionally coalesces concurrent identical calls (`coalesceInFlight: true`).
 */
interface OwnCallToken {
  caller: WebmcpCaller;
  outputMeta?: Omit<WebmcpToolExecutionOutput, 'result'>;
}

export class WebmcpToolHost<
  TCtx = {
    signal: AbortSignal;
    requestUserInteraction?: WebmcpUserInteractionCallback;
  },
> extends EventTarget {
  readonly mode: 'webmcp' | 'fallback';
  readonly running = new Set<string>();
  externalCalls = 0;
  readonly diagnostics: WebmcpDiagnostics;

  private readonly registrar: ToolManagerLike | ModelContextLike | null;
  private readonly reader: ModelContextLike | null;
  private readonly toolSource: ToolSourceLike | null;
  private readonly toolSourceAbort: AbortController | null;
  private readonly defs = new Map<string, WebmcpToolDefinition<TCtx>>();
  private readonly activeCounts = new Map<string, number>();
  private readonly registrations = new Map<string, AbortController>();
  private readonly makeContext: (
    signal: AbortSignal,
    requestUserInteraction?: WebmcpUserInteractionCallback,
  ) => TCtx;
  private readonly pendingOwn = new Map<string, OwnCallToken[]>();
  private readonly activeOwn = new Map<string, OwnCallToken[]>();
  private readonly inFlight = new Map<
    string,
    Promise<WebmcpToolExecutionOutput>
  >();

  constructor(
    makeContext: (
      signal: AbortSignal,
      requestUserInteraction?: WebmcpUserInteractionCallback,
    ) => TCtx = (
      signal: AbortSignal,
      requestUserInteraction?: WebmcpUserInteractionCallback,
    ) =>
      ({
        signal,
        ...(requestUserInteraction ? { requestUserInteraction } : {}),
      }) as unknown as TCtx,
    mc?: ModelContextLike | ToolManagerLike | WebmcpSurfaceInit | null,
    surface?: WebmcpSurface,
  ) {
    super();
    this.makeContext = makeContext;

    let detectedSurface: WebmcpSurface;
    let registrar: ToolManagerLike | ModelContextLike | null = null;
    let reader: ModelContextLike | null = null;
    let toolSource: ToolSourceLike | null = null;
    let toolSourceAbort: AbortController | null = null;

    const createToolSource = (
      ctor: ToolSourceConstructor | null | undefined,
    ): ToolSourceLike | null => {
      if (!ctor || typeof window === 'undefined') return null;
      try {
        toolSourceAbort = new AbortController();
        return new ctor(window, { signal: toolSourceAbort.signal });
      } catch (err) {
        toolSourceAbort = null;
        console.warn('new ToolSource(window) failed', err);
        return null;
      }
    };

    if (mc === undefined) {
      const detected = detectWebmcpSurface();
      detectedSurface = surface ?? detected.surface;
      registrar = detected.toolManager ?? detected.modelContext;
      reader = detected.modelContext;
      if (detectedSurface === 'window.toolManager' && detected.toolSourceCtor) {
        toolSource = createToolSource(detected.toolSourceCtor);
      }
    } else if (mc === null) {
      detectedSurface = surface ?? 'fallback';
    } else if (isSurfaceInit(mc)) {
      const tm =
        mc.toolManager && typeof mc.toolManager.registerTool === 'function'
          ? mc.toolManager
          : null;
      const dm =
        mc.modelContext && typeof mc.modelContext.getTools === 'function'
          ? mc.modelContext
          : null;
      if (mc.toolSource) {
        toolSource = mc.toolSource;
      } else if (mc.toolSourceCtor) {
        toolSource = createToolSource(mc.toolSourceCtor);
      }
      if (tm) {
        detectedSurface = surface ?? mc.surface ?? 'window.toolManager';
        registrar = tm;
        reader =
          dm ??
          (typeof tm.getTools === 'function'
            ? (tm as unknown as ModelContextLike)
            : null);
      } else if (toolSource) {
        detectedSurface = surface ?? mc.surface ?? 'window.toolManager';
        registrar = null;
        reader = dm;
      } else if (dm) {
        detectedSurface = surface ?? mc.surface ?? 'document.modelContext';
        registrar = typeof dm.registerTool === 'function' ? dm : null;
        reader = dm;
      } else {
        detectedSurface = surface ?? mc.surface ?? 'fallback';
      }
    } else {
      detectedSurface = inferSingleSurface(mc, surface);
      registrar = typeof mc.registerTool === 'function' ? mc : null;
      reader =
        typeof (mc as ModelContextLike).getTools === 'function'
          ? (mc as ModelContextLike)
          : null;
    }

    this.registrar = registrar;
    this.reader = reader;
    this.toolSource = toolSource;
    this.toolSourceAbort = toolSourceAbort;
    this.mode = registrar || reader || toolSource ? 'webmcp' : 'fallback';

    const hasDiscovery = Boolean(toolSource || reader);
    const execMethod: WebmcpExecMethod = !hasDiscovery
      ? null
      : toolSource ||
          detectedSurface === 'window.toolManager' ||
          typeof reader?.executeTool !== 'function'
        ? 'Tool.execute()'
        : 'executeTool()';

    this.diagnostics = {
      surface: detectedSurface,
      execMethod,
      schemaType: '',
      argsForm: null,
      firstError: '',
      dropped: [],
      conflicts: [],
    };

    if (toolSource && typeof toolSource.addEventListener === 'function') {
      toolSource.addEventListener('change', () =>
        this.dispatchEvent(new Event('change')),
      );
    } else {
      const changeTarget = reader ?? registrar;
      if (changeTarget && typeof changeTarget.addEventListener === 'function') {
        changeTarget.addEventListener('toolchange', () =>
          this.dispatchEvent(new Event('change')),
        );
      }
    }

    // PR #438 removed EventTarget inheritance from ToolManager; guard
    // addEventListener so spec-head ToolManager hosts do not throw while
    // Chrome 154–159 document.modelContext keeps emitting lifecycle events.
    const lifecycleTarget = registrar ?? reader;
    if (
      lifecycleTarget &&
      typeof lifecycleTarget.addEventListener === 'function'
    ) {
      lifecycleTarget.addEventListener('toolactivated', (ev) => {
        const toolName = (ev as Event & { toolName?: string }).toolName;
        if (!toolName) return;
        const caller = this.callerForLifecycle(toolName);
        this.dispatchEvent(
          new WebmcpLifecycleEvent('toolactivated', toolName, caller),
        );
      });
      lifecycleTarget.addEventListener('toolcancel', (ev) => {
        const toolName = (ev as Event & { toolName?: string }).toolName;
        if (!toolName) return;
        const caller = this.callerForLifecycle(toolName);
        this.dispatchEvent(
          new WebmcpLifecycleEvent('toolcancel', toolName, caller),
        );
      });
    }
  }

  /**
   * Unregisters all tools and aborts any internal `ToolSource` observer
   * created by this host.
   */
  close(): void {
    this.unregisterAll();
    this.toolSourceAbort?.abort();
  }

  private callerForLifecycle(toolName: string): WebmcpCaller {
    const own = this.activeOwn.get(toolName);
    if (own && own.length > 0) return own[0].caller;
    const pending = this.pendingOwn.get(toolName);
    if (pending && pending.length > 0) return pending[0].caller;
    return 'external';
  }

  /**
   * Signals to browser agents that the page is asynchronously registering or
   * updating tools until `promise` settles (`waitForToolsUntil`).
   * Safe no-op in fallback mode or browsers predating WebMCP PR #373.
   */
  waitForToolsUntil(promise: Promise<unknown>): void {
    try {
      if (this.registrar?.waitForToolsUntil) {
        this.registrar.waitForToolsUntil(promise);
      } else if (this.reader?.waitForToolsUntil) {
        this.reader.waitForToolsUntil(promise);
      }
    } catch (err) {
      console.warn('waitForToolsUntil failed', err);
    }
  }

  /**
   * Registers `defs`, notifies the browser via `waitForToolsUntil(ready)`, and
   * wires automatic `close()` teardown (unregistering tools and aborting any
   * internal `ToolSource` observer) on `pagehide` and `beforeunload` (or via
   * the returned idempotent `dispose()` / `unmount()` callback).
   */
  mount(
    defs: readonly WebmcpToolDefinition<TCtx>[],
    options?: { target?: EventTarget | null },
  ): { ready: Promise<void>; dispose: () => void; unmount: () => void } {
    const ready = this.register(defs);
    this.waitForToolsUntil(ready);
    const unloadTarget =
      options && 'target' in options
        ? options.target
        : typeof window !== 'undefined'
          ? window
          : null;
    let disposed = false;
    const dispose = (): void => {
      if (disposed) return;
      disposed = true;
      unloadTarget?.removeEventListener('pagehide', dispose);
      unloadTarget?.removeEventListener('beforeunload', dispose);
      this.close();
    };
    unloadTarget?.addEventListener('pagehide', dispose, { once: true });
    unloadTarget?.addEventListener('beforeunload', dispose, { once: true });
    return { ready, dispose, unmount: dispose };
  }

  async register(defs: readonly WebmcpToolDefinition<TCtx>[]): Promise<void> {
    const useToolManager = this.diagnostics.surface === 'window.toolManager';
    for (const def of defs) {
      if (this.registrations.has(def.name)) continue;
      const ac = new AbortController();
      this.defs.set(def.name, def);
      this.registrations.set(def.name, ac);
      if (this.registrar?.registerTool) {
        try {
          const annotations = annotationsFor(def);
          const execute = async (
            input: Record<string, unknown> | string,
            options?: WebmcpNativeExecuteOptions,
          ) => {
            const ownToken = this.pendingOwn.get(def.name)?.shift();
            const requestUserInteraction =
              typeof options?.requestUserInteraction === 'function'
                ? options.requestUserInteraction.bind(options)
                : undefined;
            const out = await this.run(
              def,
              input === undefined || input === null
                ? {}
                : (asObject(input) ?? (input as Record<string, unknown>)),
              options?.signal ?? new AbortController().signal,
              ownToken?.caller ?? 'external',
              requestUserInteraction,
            );
            if (
              ownToken &&
              (out.imageDataUrl !== undefined ||
                out.scheduling !== undefined ||
                out.willContinue !== undefined)
            ) {
              ownToken.outputMeta = {
                ...(out.imageDataUrl !== undefined
                  ? { imageDataUrl: out.imageDataUrl }
                  : {}),
                ...(out.scheduling !== undefined
                  ? { scheduling: out.scheduling }
                  : {}),
                ...(out.willContinue !== undefined
                  ? { willContinue: out.willContinue }
                  : {}),
              };
            }
            return out.result;
          };
          const exposedOrigins = def.exposedToOrigins ?? def.exposedTo;
          const registerOptions: ToolManagerRegisterToolOptions = {
            signal: ac.signal,
            ...(exposedOrigins?.length
              ? useToolManager
                ? { exposedToOrigins: exposedOrigins }
                : { exposedTo: exposedOrigins }
              : {}),
            ...(useToolManager && def.composedUnderAncestorOrigins?.length
              ? {
                  composedUnderAncestorOrigins:
                    def.composedUnderAncestorOrigins,
                }
              : {}),
          };
          if (useToolManager) {
            const descriptor: ToolManagerToolDescriptor = {
              name: def.name,
              naturalLanguageProperties: {
                ...(def.title !== undefined ? { title: def.title } : {}),
                description: def.description,
                ...(def.inputSchema !== undefined
                  ? { inputSchema: def.inputSchema }
                  : {}),
                ...(def.outputSchema !== undefined
                  ? { outputSchema: def.outputSchema }
                  : {}),
                ...(annotations !== undefined ? { annotations } : {}),
              },
              execute,
            };
            await (this.registrar as ToolManagerLike).registerTool(
              descriptor,
              registerOptions,
            );
          } else {
            const descriptor: LegacyModelContextToolDescriptor = {
              name: def.name,
              ...(def.title !== undefined ? { title: def.title } : {}),
              description: def.description,
              inputSchema: def.inputSchema,
              ...(def.outputSchema !== undefined
                ? { outputSchema: def.outputSchema }
                : {}),
              annotations,
              execute,
            };
            await (this.registrar as ModelContextLike).registerTool!(
              descriptor,
              registerOptions,
            );
          }
          this.diagnostics.conflicts = this.diagnostics.conflicts.filter(
            (c) => !c.startsWith(`${def.name}:`),
          );
        } catch (err) {
          this.registrations.delete(def.name);
          this.defs.delete(def.name);
          const why =
            err instanceof Error ? err.message || err.name : String(err);
          this.diagnostics.conflicts.push(`${def.name}: ${why}`);
          console.error(`registerTool(${def.name}) failed`, err);
        }
      }
    }
    if (!this.toolSource && !this.reader) {
      this.dispatchEvent(new Event('change'));
    } else if (this.diagnostics.conflicts.length > 0) {
      this.dispatchEvent(new Event('change'));
    }
  }

  unregister(names: readonly string[]): void {
    for (const name of names) {
      this.registrations.get(name)?.abort();
      this.registrations.delete(name);
      this.defs.delete(name);
    }
    if (!this.toolSource && !this.reader) {
      this.dispatchEvent(new Event('change'));
    }
  }

  unregisterAll(): void {
    this.unregister([...this.registrations.keys()]);
  }

  isRegistered(name: string): boolean {
    return this.registrations.has(name);
  }

  private async discoverNativeTools(): Promise<
    readonly WebmcpRegisteredTool[] | null
  > {
    if (this.toolSource) {
      return this.toolSource.tools;
    }
    if (this.reader) {
      return await this.reader.getTools();
    }
    return null;
  }

  async list(): Promise<WebmcpToolInfo[]> {
    const discovered = await this.discoverNativeTools();
    if (discovered !== null) {
      const currentWindow = typeof window !== 'undefined' ? window : undefined;
      const tools = discovered.filter((t) =>
        isFromCurrentWindow(t, currentWindow),
      );
      if (tools.length) {
        const sample =
          tools
            .map((t) => toolMeta(t).inputSchema)
            .find((s) => s !== null && s !== undefined) ??
          toolMeta(tools[0]).inputSchema;
        this.diagnostics.schemaType = sample === null ? 'null' : typeof sample;
      }
      const out: WebmcpToolInfo[] = [];
      this.diagnostics.dropped = [];
      for (const t of tools) {
        const meta = toolMeta(t);
        const info: WebmcpToolInfo = {
          name: t.name,
          description: meta.description,
        };
        if (
          meta.inputSchema !== undefined &&
          meta.inputSchema !== null &&
          meta.inputSchema !== ''
        ) {
          const schema = asObject(meta.inputSchema);
          if (!schema) {
            this.diagnostics.dropped.push(`${t.name}: unparseable inputSchema`);
            continue;
          }
          info.inputSchema = schema;
        }
        if (!this.isOurs(t, info.inputSchema)) {
          this.diagnostics.dropped.push(
            `${t.name}: not registered by this app${this.defs.has(t.name) ? ' (description or schema differs)' : ''}`,
          );
          continue;
        }
        const def = this.defs.get(t.name);
        if (def?.behavior !== undefined) {
          info.behavior = def.behavior;
        }
        out.push(info);
      }
      return out;
    }
    return [...this.defs.values()]
      .map((d) => ({
        name: d.name,
        description: d.description,
        inputSchema: d.inputSchema,
        ...(d.behavior !== undefined ? { behavior: d.behavior } : {}),
      }))
      .sort((a, b) => a.name.localeCompare(b.name));
  }

  async call(
    name: string,
    args: Record<string, unknown>,
    signal: AbortSignal,
    caller: Exclude<WebmcpCaller, 'external'> = 'app',
  ): Promise<WebmcpToolResult> {
    const out = await this.callWithOutput(name, args, signal, caller);
    return out.result;
  }

  async callWithOutput(
    name: string,
    args: Record<string, unknown>,
    signal: AbortSignal,
    caller: Exclude<WebmcpCaller, 'external'> = 'app',
  ): Promise<WebmcpToolExecutionOutput> {
    const token: OwnCallToken = { caller };
    try {
      const discovered =
        this.toolSource || this.reader
          ? await this.discoverNativeTools()
          : null;
      if (discovered !== null) {
        const currentWindow =
          typeof window !== 'undefined' ? window : undefined;
        const tool = discovered.find(
          (t) => t.name === name && isFromCurrentWindow(t, currentWindow),
        );
        if (!tool) {
          return {
            result: { error: `Tool ${name} is not available right now.` },
          };
        }
        const meta = toolMeta(tool);
        const schema =
          meta.inputSchema === undefined ||
          meta.inputSchema === null ||
          meta.inputSchema === ''
            ? undefined
            : (asObject(meta.inputSchema) ?? undefined);
        if (!this.isOurs(tool, schema)) {
          return {
            result: {
              error: `Tool ${name} on this page was not registered by this app; refusing to run it.`,
            },
          };
        }
        const queue = this.pendingOwn.get(name) ?? [];
        queue.push(token);
        this.pendingOwn.set(name, queue);
        const active = this.activeOwn.get(name) ?? [];
        active.push(token);
        this.activeOwn.set(name, active);
        const raw = await this.executeViaNative(tool, args, signal);
        return { result: parseToolResult(raw), ...token.outputMeta };
      }
      const def = this.defs.get(name);
      if (!def) {
        return {
          result: { error: `Tool ${name} is not available right now.` },
        };
      }
      return await this.run(def, args, signal, caller);
    } catch (err) {
      if (signal.aborted) return { result: { error: 'cancelled' } };
      return {
        result: {
          error: `Tool failed: ${formatToolErrorMessage(err)}`,
        },
      };
    } finally {
      const queue = this.pendingOwn.get(name);
      const i = queue?.indexOf(token) ?? -1;
      if (queue && i >= 0) queue.splice(i, 1);
      const active = this.activeOwn.get(name);
      const j = active?.indexOf(token) ?? -1;
      if (active && j >= 0) active.splice(j, 1);
    }
  }

  private isOurs(
    t: WebmcpRegisteredTool,
    schema: Record<string, unknown> | undefined,
  ): boolean {
    const def = this.defs.get(t.name);
    const meta = toolMeta(t);
    if (
      !def ||
      def.description !== meta.description ||
      canonicalJSON(def.inputSchema ?? null) !== canonicalJSON(schema ?? null)
    ) {
      return false;
    }
    if (
      def.title !== undefined &&
      meta.title !== undefined &&
      meta.title !== '' &&
      meta.title !== def.title
    ) {
      return false;
    }
    if (meta.outputSchema !== undefined) {
      const outSchema =
        meta.outputSchema === null || meta.outputSchema === ''
          ? null
          : asObject(meta.outputSchema);
      if (
        canonicalJSON(def.outputSchema ?? null) !==
        canonicalJSON(outSchema ?? null)
      ) {
        return false;
      }
    }
    return true;
  }

  private async executeViaNative(
    tool: WebmcpRegisteredTool,
    args: Record<string, unknown>,
    signal: AbortSignal,
  ): Promise<unknown> {
    const reader = this.reader;
    const d = this.diagnostics;
    const meta = toolMeta(tool);
    const first =
      d.argsForm ??
      (typeof meta.inputSchema === 'string' ? 'string' : 'object');
    const useToolExecute = typeof tool.execute === 'function';
    d.execMethod = useToolExecute ? 'Tool.execute()' : 'executeTool()';

    const invoke = (form: 'object' | 'string') => {
      const payload = form === 'string' ? JSON.stringify(args) : args;
      if (useToolExecute) {
        return tool.execute!(payload, { signal });
      }
      if (reader && typeof reader.executeTool === 'function') {
        return reader.executeTool(tool, payload, { signal });
      }
      throw new TypeError(
        'Neither Tool.execute() nor ModelContext.executeTool() is available.',
      );
    };

    try {
      const r = await invoke(first);
      d.argsForm = first;
      return r;
    } catch (err) {
      const msg = (err as Error)?.message || String(err);
      if (d.argsForm !== null || signal.aborted || !PARSE_ERROR.test(msg)) {
        throw err;
      }
      d.firstError = `${first}: ${msg}`;
      const other = first === 'string' ? 'object' : 'string';
      const r = await invoke(other);
      d.argsForm = other;
      return r;
    }
  }

  private async run(
    def: WebmcpToolDefinition<TCtx>,
    args: Record<string, unknown>,
    signal: AbortSignal,
    caller: WebmcpCaller,
    requestUserInteraction?: WebmcpUserInteractionCallback,
  ): Promise<WebmcpToolExecutionOutput> {
    const isObj =
      typeof args === 'object' && args !== null && !Array.isArray(args);
    const coalesceKey =
      isObj && def.coalesceInFlight
        ? `${def.name}:${canonicalJSON(args)}`
        : null;
    if (coalesceKey) {
      const existing = this.inFlight.get(coalesceKey);
      if (existing) {
        return existing;
      }
    }

    const execPromise = this.runSingle(
      def,
      args,
      signal,
      caller,
      requestUserInteraction,
    );
    if (coalesceKey) {
      this.inFlight.set(coalesceKey, execPromise);
      execPromise.finally(() => {
        if (this.inFlight.get(coalesceKey) === execPromise) {
          this.inFlight.delete(coalesceKey);
        }
      });
    }
    return execPromise;
  }

  private async runSingle(
    def: WebmcpToolDefinition<TCtx>,
    args: Record<string, unknown>,
    signal: AbortSignal,
    caller: WebmcpCaller,
    requestUserInteraction?: WebmcpUserInteractionCallback,
  ): Promise<WebmcpToolExecutionOutput> {
    const prevCount = this.activeCounts.get(def.name) ?? 0;
    this.activeCounts.set(def.name, prevCount + 1);
    if (prevCount === 0) {
      this.running.add(def.name);
      this.dispatchEvent(new Event('running'));
    }
    if (caller === 'external') this.externalCalls++;
    const started = performance.now();
    let result: WebmcpToolResult;
    let imageDataUrl: string | undefined;
    let scheduling: FunctionResponseScheduling | undefined;
    let willContinue: boolean | undefined;
    try {
      if (typeof args !== 'object' || args === null || Array.isArray(args)) {
        throw new WebmcpToolError('Arguments must be a JSON object.');
      }
      const out = await def.execute(
        args,
        this.makeContext(signal, requestUserInteraction),
      );
      if (signal.aborted) {
        result = { error: 'cancelled' };
      } else {
        result = out.result;
        imageDataUrl = out.imageDataUrl;
        scheduling = out.scheduling;
        willContinue = out.willContinue;
      }
    } catch (err) {
      if (signal.aborted) result = { error: 'cancelled' };
      else if (err instanceof WebmcpToolError) result = { error: err.message };
      else {
        console.error(`tool ${def.name}`, err);
        result = {
          error: `Internal error in ${def.name}: ${formatToolErrorMessage(err)}`,
        };
      }
    } finally {
      const nextCount = (this.activeCounts.get(def.name) ?? 1) - 1;
      if (nextCount <= 0) {
        this.activeCounts.delete(def.name);
        if (this.running.delete(def.name)) {
          this.dispatchEvent(new Event('running'));
        }
      } else {
        this.activeCounts.set(def.name, nextCount);
      }
    }
    this.dispatchEvent(
      new WebmcpCallEvent(
        caller,
        def.name,
        args,
        result,
        Math.round(performance.now() - started),
        imageDataUrl,
      ),
    );
    return {
      result,
      imageDataUrl,
      ...(scheduling !== undefined ? { scheduling } : {}),
      ...(willContinue !== undefined ? { willContinue } : {}),
    };
  }
}

function formatToolErrorMessage(err: unknown): string {
  if (
    err &&
    typeof err === 'object' &&
    (err as { name?: unknown }).name === 'ToolExecutionError' &&
    'cause' in err &&
    (err as { cause?: unknown }).cause !== undefined
  ) {
    const cause = (err as { cause: unknown }).cause;
    if (cause instanceof Error && cause.message) return cause.message;
    if (typeof cause === 'string' && cause) return cause;
  }
  if (err instanceof Error && err.message) return err.message;
  return String(err);
}

function parseToolResult(raw: unknown): WebmcpToolResult {
  if (raw === null || raw === undefined || raw === '') return {};
  if (typeof raw === 'object') {
    return Array.isArray(raw) ? { result: raw } : (raw as WebmcpToolResult);
  }
  if (typeof raw !== 'string') return { result: raw };
  try {
    const v = JSON.parse(raw) as unknown;
    return v && typeof v === 'object' && !Array.isArray(v)
      ? (v as WebmcpToolResult)
      : { result: v };
  } catch {
    return { result: raw };
  }
}
