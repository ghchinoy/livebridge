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
    options?: { signal?: AbortSignal },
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
    options?: { signal?: AbortSignal },
  ) => Promise<unknown>;
}

/**
 * December 2026 W3C WebMCP `window.toolManager` provider interface (PR #416).
 * Owns `registerTool()`, `waitForToolsUntil()`, and `toolactivated`/`toolcancel`
 * events. Unified hosts or polyfills may also expose `getTools()`.
 */
export interface ToolManagerLike extends EventTarget {
  registerTool(
    tool: ToolManagerToolDescriptor,
    options?: { signal?: AbortSignal; exposedTo?: string[] },
  ): Promise<void> | void;
  waitForToolsUntil?(promise: Promise<unknown>): void;
  /** Optional when a unified surface or polyfill also exposes `getTools()` on `window.toolManager`. */
  getTools?(options?: {
    fromOrigins?: string[];
  }): Promise<WebmcpRegisteredTool[]>;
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
    options?: { signal?: AbortSignal; exposedTo?: string[] },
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
  /** Discovery/execution surface (`document.modelContext`, or unified `window.toolManager`). */
  modelContext: ModelContextLike | null;
  /** Primary native handle (`window.toolManager` when present, else `document.modelContext`). */
  host: ToolManagerLike | ModelContextLike | null;
}

export interface WebmcpSurfaceInit {
  toolManager?: ToolManagerLike | null;
  modelContext?: ModelContextLike | null;
  surface?: WebmcpSurface;
}

/**
 * Probes the active native WebMCP surfaces in priority order:
 * 1. `window.toolManager` (+ `document.modelContext` for `getTools()` in split-surface mode,
 *    or unified `window.toolManager.getTools()` when present) — Dec 2026 W3C CG draft (PR #416/#420).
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
      host: tm,
    };
  }

  if (mc && typeof mc.registerTool === 'function') {
    return {
      surface: 'document.modelContext',
      toolManager: null,
      modelContext: mc,
      host: mc,
    };
  }

  return {
    surface: 'fallback',
    toolManager: null,
    modelContext: null,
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

export interface WebmcpToolDefinition<TCtx = { signal: AbortSignal }> {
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
  /** Optional secure origins permitted to discover/call this tool cross-origin. */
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
    ('toolManager' in value || 'modelContext' in value || 'surface' in value)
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
export class WebmcpToolHost<
  TCtx = { signal: AbortSignal },
> extends EventTarget {
  readonly mode: 'webmcp' | 'fallback';
  readonly running = new Set<string>();
  externalCalls = 0;
  readonly diagnostics: WebmcpDiagnostics;

  private readonly registrar: ToolManagerLike | ModelContextLike | null;
  private readonly reader: ModelContextLike | null;
  private readonly defs = new Map<string, WebmcpToolDefinition<TCtx>>();
  private readonly activeCounts = new Map<string, number>();
  private readonly registrations = new Map<string, AbortController>();
  private readonly makeContext: (signal: AbortSignal) => TCtx;
  private readonly pendingOwn = new Map<string, { caller: WebmcpCaller }[]>();
  private readonly activeOwn = new Map<string, { caller: WebmcpCaller }[]>();
  private readonly inFlight = new Map<
    string,
    Promise<WebmcpToolExecutionOutput>
  >();
  private readonly lastOutputMetaByTool = new Map<
    string,
    Omit<WebmcpToolExecutionOutput, 'result'>
  >();

  constructor(
    makeContext: (signal: AbortSignal) => TCtx = (signal: AbortSignal) =>
      ({ signal }) as unknown as TCtx,
    mc?: ModelContextLike | ToolManagerLike | WebmcpSurfaceInit | null,
    surface?: WebmcpSurface,
  ) {
    super();
    this.makeContext = makeContext;

    let detectedSurface: WebmcpSurface;
    let registrar: ToolManagerLike | ModelContextLike | null = null;
    let reader: ModelContextLike | null = null;

    if (mc === undefined) {
      const detected = detectWebmcpSurface();
      detectedSurface = surface ?? detected.surface;
      registrar = detected.toolManager ?? detected.modelContext;
      reader = detected.modelContext;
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
      if (tm) {
        detectedSurface = surface ?? mc.surface ?? 'window.toolManager';
        registrar = tm;
        reader =
          dm ??
          (typeof tm.getTools === 'function'
            ? (tm as unknown as ModelContextLike)
            : null);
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
    this.mode = registrar || reader ? 'webmcp' : 'fallback';

    const execMethod: WebmcpExecMethod = !reader
      ? null
      : detectedSurface === 'window.toolManager' ||
          typeof reader.executeTool !== 'function'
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

    const changeTarget = reader ?? registrar;
    if (changeTarget) {
      changeTarget.addEventListener('toolchange', () =>
        this.dispatchEvent(new Event('change')),
      );
    }

    const lifecycleTarget = registrar ?? reader;
    if (lifecycleTarget) {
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
   * wires automatic `unregisterAll()` teardown on `beforeunload` (or via the
   * returned idempotent `dispose()` callback).
   */
  mount(
    defs: readonly WebmcpToolDefinition<TCtx>[],
    options?: { target?: EventTarget | null },
  ): { ready: Promise<void>; dispose: () => void } {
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
      unloadTarget?.removeEventListener('beforeunload', dispose);
      this.unregisterAll();
    };
    unloadTarget?.addEventListener('beforeunload', dispose, { once: true });
    return { ready, dispose };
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
            options?: { signal?: AbortSignal },
          ) => {
            const out = await this.run(
              def,
              input === undefined || input === null
                ? {}
                : (asObject(input) ?? (input as Record<string, unknown>)),
              options?.signal ?? new AbortController().signal,
              this.pendingOwn.get(def.name)?.shift()?.caller ?? 'external',
            );
            if (
              out.imageDataUrl !== undefined ||
              out.scheduling !== undefined ||
              out.willContinue !== undefined
            ) {
              this.lastOutputMetaByTool.set(def.name, {
                ...(out.imageDataUrl !== undefined
                  ? { imageDataUrl: out.imageDataUrl }
                  : {}),
                ...(out.scheduling !== undefined
                  ? { scheduling: out.scheduling }
                  : {}),
                ...(out.willContinue !== undefined
                  ? { willContinue: out.willContinue }
                  : {}),
              });
            }
            return out.result;
          };
          const registerOptions = {
            signal: ac.signal,
            ...(def.exposedTo?.length ? { exposedTo: def.exposedTo } : {}),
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
    if (!this.reader || this.diagnostics.conflicts.length > 0) {
      this.dispatchEvent(new Event('change'));
    }
  }

  unregister(names: readonly string[]): void {
    for (const name of names) {
      this.registrations.get(name)?.abort();
      this.registrations.delete(name);
      this.defs.delete(name);
    }
    if (!this.reader) this.dispatchEvent(new Event('change'));
  }

  unregisterAll(): void {
    this.unregister([...this.registrations.keys()]);
  }

  isRegistered(name: string): boolean {
    return this.registrations.has(name);
  }

  async list(): Promise<WebmcpToolInfo[]> {
    if (this.reader) {
      const currentWindow = typeof window !== 'undefined' ? window : undefined;
      const tools = (await this.reader.getTools()).filter((t) =>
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
    const token = { caller };
    try {
      if (this.reader) {
        const currentWindow =
          typeof window !== 'undefined' ? window : undefined;
        const tool = (await this.reader.getTools()).find(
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
        this.lastOutputMetaByTool.delete(name);
        const queue = this.pendingOwn.get(name) ?? [];
        queue.push(token);
        this.pendingOwn.set(name, queue);
        const active = this.activeOwn.get(name) ?? [];
        active.push(token);
        this.activeOwn.set(name, active);
        const raw = await this.executeViaNative(tool, args, signal);
        const capturedMeta = this.lastOutputMetaByTool.get(name);
        this.lastOutputMetaByTool.delete(name);
        return { result: parseToolResult(raw), ...capturedMeta };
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
          error: `Tool failed: ${(err as Error).message || String(err)}`,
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
    const reader = this.reader!;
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
      if (typeof reader.executeTool === 'function') {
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

    const execPromise = this.runSingle(def, args, signal, caller);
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
      const out = await def.execute(args, this.makeContext(signal));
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
          error: `Internal error in ${def.name}: ${(err as Error).message}`,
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
