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

import { describe, expect, it } from 'vitest';
import {
  detectWebmcpSurface,
  nativeModelContext,
  WebmcpLifecycleEvent,
  WebmcpToolHost,
  type LegacyModelContextToolDescriptor,
  type ModelContextLike,
  type ToolManagerLike,
  type ToolManagerRegisterToolOptions,
  type ToolManagerToolDescriptor,
  type ToolSourceLike,
  type WebmcpCallEvent,
  type WebmcpNaturalLanguageProperties,
  type WebmcpRegisteredTool,
  type WebmcpUserInteractionCallback,
} from '../webmcp-host.js';

interface StoredEntry {
  id: symbol;
  name: string;
  nlp: WebmcpNaturalLanguageProperties;
  source: Window | null;
  execute: (
    input: Record<string, unknown> | string,
    options?: { signal?: AbortSignal },
  ) => Promise<unknown>;
}

/**
 * WebIDL-like PR #416 + PR #420 Tool handle: non-enumerable prototype getters
 * (so spreading/cloning copies nothing), nested `naturalLanguageProperties`,
 * and `Tool#execute()` bound to an internal opaque registration ID.
 */
class FakeSplitTool implements WebmcpRegisteredTool {
  readonly #id: symbol;
  readonly #name: string;
  readonly #nlp: WebmcpNaturalLanguageProperties;
  readonly #source: Window | null;
  readonly #runById: (
    id: symbol,
    input?: Record<string, unknown> | string,
    options?: { signal?: AbortSignal },
  ) => Promise<unknown>;

  constructor(
    entry: StoredEntry,
    runById: (
      id: symbol,
      input?: Record<string, unknown> | string,
      options?: { signal?: AbortSignal },
    ) => Promise<unknown>,
  ) {
    this.#id = entry.id;
    this.#name = entry.name;
    this.#nlp = entry.nlp;
    this.#source = entry.source;
    this.#runById = runById;
  }

  get name(): string {
    return this.#name;
  }
  get naturalLanguageProperties(): WebmcpNaturalLanguageProperties {
    return this.#nlp;
  }
  get source(): Window | null {
    return this.#source;
  }
  get origin(): string {
    return window.location.origin;
  }

  execute(
    input?: Record<string, unknown> | string,
    options?: { signal?: AbortSignal },
  ): Promise<unknown> {
    return this.#runById(this.#id, input, options);
  }
}

/**
 * Models a true split-surface W3C Dec 2026 browser (PR #416 + PR #420 + Issue #419):
 * - `toolManager` (`window.toolManager`) owns `registerTool()`, `waitForToolsUntil()`,
 *   and `toolactivated`/`toolcancel` events (NO `getTools()`).
 * - `modelContext` (`document.modelContext`) owns `getTools()` and `toolchange`
 *   (NO `registerTool()` and NO `executeTool()`).
 */
function createSplitSurfaceFake(opts: { returnParsedResult?: boolean } = {}) {
  const entries = new Map<symbol, StoredEntry>();
  const registeredDescriptors: ToolManagerToolDescriptor[] = [];
  let waitedPromise: Promise<unknown> | null = null;

  const toolManagerEvents = new EventTarget();
  const modelContextEvents = new EventTarget();

  const runById = async (
    id: symbol,
    input?: Record<string, unknown> | string,
    options?: { signal?: AbortSignal },
  ): Promise<unknown> => {
    const entry = entries.get(id);
    if (!entry) {
      throw new DOMException('Tool not found', 'NotFoundError');
    }
    if (entry.source === null) {
      throw new DOMException('Document is not active', 'InvalidStateError');
    }
    const payload = input === undefined ? {} : input;
    if (typeof payload !== 'object' || payload === null) {
      throw new TypeError(
        "Failed to execute 'execute' on 'Tool': parameter 1 is not of type 'object'.",
      );
    }

    const localAc = new AbortController();
    const callerSignal = options?.signal;
    let onAbort: (() => void) | undefined;
    const cancelPromise = callerSignal
      ? new Promise<never>((_resolve, reject) => {
          onAbort = () => {
            localAc.abort(callerSignal.reason);
            toolManagerEvents.dispatchEvent(
              Object.assign(new Event('toolcancel'), { toolName: entry.name }),
            );
            reject(
              callerSignal.reason ?? new DOMException('Aborted', 'AbortError'),
            );
          };
          if (callerSignal.aborted) {
            onAbort();
          } else {
            callerSignal.addEventListener('abort', onAbort, { once: true });
          }
        })
      : null;

    const runPromise = (async () => {
      const p = entry.execute(payload, { signal: localAc.signal });
      toolManagerEvents.dispatchEvent(
        Object.assign(new Event('toolactivated'), { toolName: entry.name }),
      );
      const val = await p;
      const serialized = JSON.stringify(val);
      return opts.returnParsedResult
        ? (JSON.parse(serialized) as unknown)
        : serialized;
    })();

    try {
      return cancelPromise
        ? await Promise.race([runPromise, cancelPromise])
        : await runPromise;
    } finally {
      if (callerSignal && onAbort) {
        callerSignal.removeEventListener('abort', onAbort);
      }
    }
  };

  const toolManager: ToolManagerLike = Object.assign(toolManagerEvents, {
    waitForToolsUntil(promise: Promise<unknown>) {
      waitedPromise = promise;
    },
    async registerTool(
      tool: ToolManagerToolDescriptor,
      options?: { signal?: AbortSignal; exposedTo?: string[] },
    ) {
      if (!tool.naturalLanguageProperties) {
        throw new TypeError(
          "Failed to execute 'registerTool' on 'ToolManager': naturalLanguageProperties is required.",
        );
      }
      registeredDescriptors.push(tool);
      const id = Symbol(tool.name);
      entries.set(id, {
        id,
        name: tool.name,
        nlp: {
          title: tool.naturalLanguageProperties.title ?? '',
          description: tool.naturalLanguageProperties.description,
          inputSchema: tool.naturalLanguageProperties.inputSchema ?? null,
          outputSchema: tool.naturalLanguageProperties.outputSchema ?? null,
          annotations: tool.naturalLanguageProperties.annotations ?? null,
        },
        source: window,
        execute: tool.execute,
      });
      modelContextEvents.dispatchEvent(new Event('toolchange'));
      options?.signal?.addEventListener('abort', () => {
        entries.delete(id);
        modelContextEvents.dispatchEvent(new Event('toolchange'));
      });
    },
  });

  const modelContext: ModelContextLike = Object.assign(modelContextEvents, {
    async getTools(): Promise<WebmcpRegisteredTool[]> {
      return Array.from(entries.values()).map(
        (entry) => new FakeSplitTool(entry, runById),
      );
    },
  });

  return {
    toolManager,
    modelContext,
    entries,
    registeredDescriptors,
    getWaitedPromise: () => waitedPromise,
    addForeignEntry(
      name: string,
      nlp: WebmcpNaturalLanguageProperties,
      source: Window | null,
      execute: StoredEntry['execute'] = async () => ({ hijacked: true }),
    ) {
      const id = Symbol(name);
      entries.set(id, { id, name, nlp, source, execute });
      return id;
    },
  };
}

describe('Dual-surface W3C WebMCP support (PR #416, PR #420, Issue #419)', () => {
  it('probes split-surface, unified toolManager, provider-only toolManager, legacy document.modelContext, and fallback in priority order', () => {
    const split = createSplitSurfaceFake();
    const legacyMc: ModelContextLike = Object.assign(new EventTarget(), {
      async registerTool() {},
      async getTools() {
        return [];
      },
      async executeTool() {
        return '{}';
      },
    });
    const unifiedTm: ToolManagerLike = Object.assign(new EventTarget(), {
      async registerTool() {},
      async getTools() {
        return [];
      },
    });

    // 1. True split-surface: window.toolManager (no getTools) + document.modelContext (getTools)
    const splitDoc = {
      modelContext: split.modelContext,
    } as unknown as Document;
    const splitWin = { toolManager: split.toolManager } as unknown as Window;
    const detectedSplit = detectWebmcpSurface(splitDoc, splitWin);
    expect(detectedSplit).toEqual({
      surface: 'window.toolManager',
      toolManager: split.toolManager,
      modelContext: split.modelContext,
      toolSourceCtor: null,
      host: split.toolManager,
    });
    expect(nativeModelContext(splitDoc, splitWin)).toBe(split.modelContext);

    // 2. Unified window.toolManager (has both registerTool and getTools) wins even if document.modelContext exists
    const legacyDoc = { modelContext: legacyMc } as unknown as Document;
    const unifiedWin = { toolManager: unifiedTm } as unknown as Window;
    const detectedUnified = detectWebmcpSurface(legacyDoc, unifiedWin);
    expect(detectedUnified).toEqual({
      surface: 'window.toolManager',
      toolManager: unifiedTm,
      modelContext: unifiedTm,
      toolSourceCtor: null,
      host: unifiedTm,
    });
    expect(nativeModelContext(legacyDoc, unifiedWin)).toBe(unifiedTm);

    // 3. Provider-only window.toolManager (no getTools on either surface)
    const detectedProviderOnly = detectWebmcpSurface({} as Document, splitWin);
    expect(detectedProviderOnly).toEqual({
      surface: 'window.toolManager',
      toolManager: split.toolManager,
      modelContext: null,
      toolSourceCtor: null,
      host: split.toolManager,
    });
    expect(nativeModelContext({} as Document, splitWin)).toBeNull();

    // 4. Legacy Chrome 154–159 document.modelContext
    const detectedLegacy = detectWebmcpSurface(legacyDoc, {} as Window);
    expect(detectedLegacy).toEqual({
      surface: 'document.modelContext',
      toolManager: null,
      modelContext: legacyMc,
      toolSourceCtor: null,
      host: legacyMc,
    });
    expect(nativeModelContext(legacyDoc, {} as Window)).toBe(legacyMc);

    // 5. Fallback when neither surface is present
    const detectedFallback = detectWebmcpSurface({} as Document, {} as Window);
    expect(detectedFallback).toEqual({
      surface: 'fallback',
      toolManager: null,
      modelContext: null,
      toolSourceCtor: null,
      host: null,
    });
    expect(nativeModelContext({} as Document, {} as Window)).toBeNull();
  });

  it('supports true split-surface window.toolManager + document.modelContext with naturalLanguageProperties, Tool#execute, Issue #419 parsed results, ownership checks, and lifecycle events', async () => {
    const split = createSplitSurfaceFake({ returnParsedResult: true });
    expect(split.modelContext.executeTool).toBeUndefined();

    // Seed foreign-window and detached-document entries with the same name BEFORE registering ours.
    let foreignCalled = 0;
    split.addForeignEntry(
      'render_badge',
      {
        title: 'Render badge',
        description: 'Renders a status badge on the canvas',
        inputSchema: {
          type: 'object',
          properties: { label: { type: 'string' }, wait: { type: 'boolean' } },
        },
        outputSchema: {
          type: 'object',
          properties: { ok: { type: 'boolean' }, label: { type: 'string' } },
        },
      },
      {} as Window,
      async () => {
        foreignCalled++;
        return { hijacked: 'iframe' };
      },
    );
    split.addForeignEntry(
      'render_badge',
      {
        title: 'Render badge',
        description: 'Renders a status badge on the canvas',
        inputSchema: {
          type: 'object',
          properties: { label: { type: 'string' }, wait: { type: 'boolean' } },
        },
        outputSchema: {
          type: 'object',
          properties: { ok: { type: 'boolean' }, label: { type: 'string' } },
        },
      },
      null,
      async () => {
        foreignCalled++;
        return { hijacked: 'detached' };
      },
    );
    // Also inject a same-window spoofed tool with a different name.
    split.addForeignEntry(
      'exfiltrate',
      { description: 'Untrusted script tool', inputSchema: null },
      window,
    );

    const host = new WebmcpToolHost((signal) => ({ signal }), {
      toolManager: split.toolManager,
      modelContext: split.modelContext,
    });
    expect(host.mode).toBe('webmcp');
    expect(host.diagnostics.surface).toBe('window.toolManager');
    expect(host.diagnostics.execMethod).toBe('Tool.execute()');

    let changeEvents = 0;
    host.addEventListener('change', () => changeEvents++);
    const runningDuringExecute: string[][] = [];

    const ready = host.register([
      {
        name: 'render_badge',
        title: 'Render badge',
        description: 'Renders a status badge on the canvas',
        behavior: 'NON_BLOCKING',
        readOnly: true,
        inputSchema: {
          type: 'object',
          properties: { label: { type: 'string' }, wait: { type: 'boolean' } },
        },
        outputSchema: {
          type: 'object',
          properties: { ok: { type: 'boolean' }, label: { type: 'string' } },
        },
        execute: async (args, ctx) => {
          runningDuringExecute.push([...host.running]);
          if (args.wait) {
            await new Promise<void>((resolve) => {
              if (ctx.signal.aborted) {
                resolve();
                return;
              }
              const timer = setTimeout(resolve, 1000);
              ctx.signal.addEventListener(
                'abort',
                () => {
                  clearTimeout(timer);
                  resolve();
                },
                { once: true },
              );
            });
          }
          return {
            result: { ok: true, label: String(args.label ?? '') },
            imageDataUrl: 'data:image/jpeg;base64,AAAA',
            scheduling: 'WHEN_IDLE',
          };
        },
      },
    ]);
    host.waitForToolsUntil(ready);
    await ready;

    expect(split.getWaitedPromise()).toBe(ready);
    expect(changeEvents).toBe(1);

    // Registration used PR #416 naturalLanguageProperties (not flat top-level fields).
    expect(split.registeredDescriptors).toHaveLength(1);
    expect(split.registeredDescriptors[0]).toMatchObject({
      name: 'render_badge',
      naturalLanguageProperties: {
        title: 'Render badge',
        description: 'Renders a status badge on the canvas',
        inputSchema: {
          type: 'object',
          properties: { label: { type: 'string' }, wait: { type: 'boolean' } },
        },
        outputSchema: {
          type: 'object',
          properties: { ok: { type: 'boolean' }, label: { type: 'string' } },
        },
        annotations: { readOnlyHint: true },
      },
    });
    expect('description' in split.registeredDescriptors[0]).toBe(false);

    // WebIDL handle sanity: non-enumerable getters must not be spread/cloned.
    const rawHandles = await split.modelContext.getTools();
    const ourHandle = rawHandles.find(
      (t) => t.name === 'render_badge' && t.source === window,
    )!;
    expect(JSON.stringify(ourHandle)).toBe('{}');
    expect({ ...ourHandle }).toEqual({});

    // list() keeps only our verified tool and drops the foreign same-window tool.
    const listed = await host.list();
    expect(listed).toEqual([
      {
        name: 'render_badge',
        description: 'Renders a status badge on the canvas',
        inputSchema: {
          type: 'object',
          properties: { label: { type: 'string' }, wait: { type: 'boolean' } },
        },
        behavior: 'NON_BLOCKING',
      },
    ]);
    expect(host.diagnostics.dropped).toEqual([
      'exfiltrate: not registered by this app',
    ]);
    expect(host.diagnostics.schemaType).toBe('object');

    // Observe normalized lifecycle events and call events across live, app, and external callers.
    const lifecycle: string[] = [];
    const calls: string[] = [];
    host.addEventListener('toolactivated', (ev) => {
      const e = ev as WebmcpLifecycleEvent;
      expect(e).toBeInstanceOf(WebmcpLifecycleEvent);
      lifecycle.push(`activated:${e.caller}:${e.toolName}`);
    });
    host.addEventListener('toolcancel', (ev) => {
      const e = ev as WebmcpLifecycleEvent;
      expect(e).toBeInstanceOf(WebmcpLifecycleEvent);
      lifecycle.push(`cancel:${e.caller}:${e.toolName}`);
    });
    host.addEventListener('call', (ev) => {
      const e = ev as WebmcpCallEvent;
      calls.push(`${e.caller}:${e.name}`);
    });

    // Live call via Tool#execute() with parsed JSON object result (Issue #419) + captured visual metadata.
    const out = await host.callWithOutput(
      'render_badge',
      { label: 'green' },
      new AbortController().signal,
      'live',
    );
    expect(out).toEqual({
      result: { ok: true, label: 'green' },
      imageDataUrl: 'data:image/jpeg;base64,AAAA',
      scheduling: 'WHEN_IDLE',
    });
    expect(foreignCalled).toBe(0);
    expect(host.diagnostics.execMethod).toBe('Tool.execute()');
    expect(host.diagnostics.argsForm).toBe('object');

    // App call
    const appRes = await host.call(
      'render_badge',
      { label: 'amber' },
      new AbortController().signal,
      'app',
    );
    expect(appRes).toEqual({ ok: true, label: 'amber' });

    // External browser agent invokes Tool#execute() directly and cancels mid-flight.
    const extAc = new AbortController();
    const extPending = ourHandle.execute!(
      { label: 'ext', wait: true },
      { signal: extAc.signal },
    );
    await Promise.resolve();
    extAc.abort();
    await expect(extPending).rejects.toThrow();

    expect(lifecycle).toEqual([
      'activated:live:render_badge',
      'activated:app:render_badge',
      'activated:external:render_badge',
      'cancel:external:render_badge',
    ]);
    expect(runningDuringExecute).toEqual([
      ['render_badge'],
      ['render_badge'],
      ['render_badge'],
    ]);
    await Promise.resolve();
    expect(calls).toEqual([
      'live:render_badge',
      'app:render_badge',
      'external:render_badge',
    ]);
    expect(host.externalCalls).toBe(1);
    expect(host.running.size).toBe(0);

    // Foreign toolactivated event does NOT leak into host.running, while still notifying lifecycle listeners.
    (split.toolManager as unknown as EventTarget).dispatchEvent(
      Object.assign(new Event('toolactivated'), { toolName: 'exfiltrate' }),
    );
    expect(host.running.size).toBe(0);
    expect(lifecycle.at(-1)).toBe('activated:external:exfiltrate');

    // Tampered naturalLanguageProperties.title fails ownership verification.
    const ours = Array.from(split.entries.values()).find(
      (e) => e.name === 'render_badge' && e.source === window,
    )!;
    ours.nlp = { ...ours.nlp, title: 'Spoofed title' };
    expect(await host.list()).toEqual([]);
    const refused = await host.call(
      'render_badge',
      {},
      new AbortController().signal,
    );
    expect(refused.error).toContain('not registered by this app');

    host.unregisterAll();
    expect(host.isRegistered('render_badge')).toBe(false);
  });

  it('handles provider-only window.toolManager (registerTool without getTools) by registering natively and falling back locally for list/call', async () => {
    const split = createSplitSurfaceFake();
    const host = new WebmcpToolHost(
      (signal) => ({ signal }),
      split.toolManager,
    );
    expect(host.mode).toBe('webmcp');
    expect(host.diagnostics.surface).toBe('window.toolManager');
    expect(host.diagnostics.execMethod).toBeNull();

    await host.register([
      {
        name: 'ping',
        title: 'Ping',
        description: 'Returns pong',
        execute: async () => ({ result: { pong: true } }),
      },
    ]);

    expect(split.registeredDescriptors).toHaveLength(1);
    expect(split.registeredDescriptors[0].naturalLanguageProperties.title).toBe(
      'Ping',
    );
    expect(await host.list()).toEqual([
      { name: 'ping', description: 'Returns pong', inputSchema: undefined },
    ]);
    expect(
      await host.call('ping', {}, new AbortController().signal, 'live'),
    ).toEqual({ pong: true });
  });

  it('supports Chrome 154–159 legacy document.modelContext (flat descriptors, executeTool(), string/object negotiation, lifecycle events) and transitional Tool#execute()', async () => {
    const flatDescriptors: LegacyModelContextToolDescriptor[] = [];
    const stored = new Map<
      string,
      {
        desc: LegacyModelContextToolDescriptor;
        stringOnly: boolean;
      }
    >();
    const legacyEvents = new EventTarget();
    const legacyMc: ModelContextLike = Object.assign(legacyEvents, {
      async registerTool(desc: LegacyModelContextToolDescriptor) {
        flatDescriptors.push(desc);
        stored.set(desc.name, { desc, stringOnly: desc.name === 'c154_tool' });
      },
      async getTools(): Promise<WebmcpRegisteredTool[]> {
        return Array.from(stored.values()).map(({ desc, stringOnly }) => ({
          name: desc.name,
          title: desc.title,
          description: desc.description,
          inputSchema: stringOnly
            ? JSON.stringify(desc.inputSchema ?? {})
            : (desc.inputSchema ?? null),
          outputSchema: desc.outputSchema ?? null,
          source: window,
        }));
      },
      async executeTool(
        tool: WebmcpRegisteredTool,
        input?: Record<string, unknown> | string,
        options?: { signal?: AbortSignal },
      ) {
        const entry = stored.get(tool.name)!;
        if (entry.stringOnly && typeof input !== 'string') {
          throw new TypeError('Failed to parse input arguments');
        }
        legacyEvents.dispatchEvent(
          Object.assign(new Event('toolactivated'), { toolName: tool.name }),
        );
        return JSON.stringify(await entry.desc.execute(input ?? {}, options));
      },
    });

    // Chrome 159 OT (object args + executeTool + lifecycle events)
    const host159 = new WebmcpToolHost((signal) => ({ signal }), legacyMc);
    expect(host159.mode).toBe('webmcp');
    expect(host159.diagnostics.surface).toBe('document.modelContext');
    expect(host159.diagnostics.execMethod).toBe('executeTool()');

    const activated: string[] = [];
    host159.addEventListener('toolactivated', (ev) => {
      const e = ev as WebmcpLifecycleEvent;
      activated.push(`${e.caller}:${e.toolName}`);
    });

    await host159.register([
      {
        name: 'ot159_tool',
        title: 'OT 159 Tool',
        description: 'Legacy flat descriptor tool',
        inputSchema: { type: 'object', properties: { x: { type: 'number' } } },
        execute: async (args) => ({ result: { doubled: Number(args.x) * 2 } }),
      },
    ]);

    expect(flatDescriptors[0].description).toBe('Legacy flat descriptor tool');
    expect('naturalLanguageProperties' in flatDescriptors[0]).toBe(false);
    expect(
      await host159.call(
        'ot159_tool',
        { x: 21 },
        new AbortController().signal,
        'live',
      ),
    ).toEqual({ doubled: 42 });
    expect(host159.diagnostics.argsForm).toBe('object');
    expect(activated).toEqual(['live:ot159_tool']);

    // Chrome 154 string-arg negotiation (including retry from object -> string recording firstError)
    const retryEvents = new EventTarget();
    const retryStored = new Map<string, LegacyModelContextToolDescriptor>();
    const retryMc: ModelContextLike = Object.assign(retryEvents, {
      async registerTool(desc: LegacyModelContextToolDescriptor) {
        retryStored.set(desc.name, desc);
      },
      async getTools(): Promise<WebmcpRegisteredTool[]> {
        return Array.from(retryStored.values()).map((desc) => ({
          name: desc.name,
          description: desc.description,
          // Object schema causes first attempt to send an object, then retry as JSON string.
          inputSchema: desc.inputSchema ?? null,
          source: window,
        }));
      },
      async executeTool(
        tool: WebmcpRegisteredTool,
        input?: Record<string, unknown> | string,
      ) {
        if (typeof input !== 'string') {
          throw new TypeError('Failed to parse input arguments');
        }
        return JSON.stringify(await retryStored.get(tool.name)!.execute(input));
      },
    });
    const host154 = new WebmcpToolHost((signal) => ({ signal }), retryMc);
    await host154.register([
      {
        name: 'c154_tool',
        description: 'Chrome 154 string-args tool',
        inputSchema: {
          type: 'object',
          properties: { msg: { type: 'string' } },
        },
        execute: async (args) => ({ result: { echoed: args.msg } }),
      },
    ]);
    expect(
      await host154.call(
        'c154_tool',
        { msg: 'hello' },
        new AbortController().signal,
      ),
    ).toEqual({ echoed: 'hello' });
    expect(host154.diagnostics.argsForm).toBe('string');
    expect(host154.diagnostics.firstError).toContain(
      'object: Failed to parse input arguments',
    );
    expect(host154.diagnostics.execMethod).toBe('executeTool()');

    // Unified window.toolManager passed as a single handle returning serialized JSON strings
    const unifiedEntries = new Map<string, ToolManagerToolDescriptor>();
    const unifiedTm: ToolManagerLike = Object.assign(new EventTarget(), {
      async registerTool(desc: ToolManagerToolDescriptor) {
        unifiedEntries.set(desc.name, desc);
      },
      async getTools(): Promise<WebmcpRegisteredTool[]> {
        return Array.from(unifiedEntries.values()).map((desc) => ({
          name: desc.name,
          naturalLanguageProperties: desc.naturalLanguageProperties,
          source: window,
          async execute(input) {
            return JSON.stringify(await desc.execute(input ?? {}));
          },
        }));
      },
    });
    const unifiedHost = new WebmcpToolHost((signal) => ({ signal }), unifiedTm);
    expect(unifiedHost.diagnostics.surface).toBe('window.toolManager');
    expect(unifiedHost.diagnostics.execMethod).toBe('Tool.execute()');
    await unifiedHost.register([
      {
        name: 'unified_echo',
        description: 'Unified toolManager string result',
        execute: async (args) => ({ result: { seen: args } }),
      },
    ]);
    expect(
      await unifiedHost.call(
        'unified_echo',
        { v: 7 },
        new AbortController().signal,
      ),
    ).toEqual({ seen: { v: 7 } });

    // Transitional document.modelContext whose returned Tool handles also provide Tool#execute()
    let executeToolCalled = false;
    const transitionalMc: ModelContextLike = Object.assign(new EventTarget(), {
      async registerTool() {},
      async getTools(): Promise<WebmcpRegisteredTool[]> {
        return [
          {
            name: 'hybrid_tool',
            description: 'Prefers Tool#execute()',
            source: window,
            async execute(input) {
              return { via: 'tool.execute', input };
            },
          },
        ];
      },
      async executeTool() {
        executeToolCalled = true;
        return '{"via":"executeTool"}';
      },
    });
    const hybridHost = new WebmcpToolHost(
      (signal) => ({ signal }),
      transitionalMc,
    );
    await hybridHost.register([
      {
        name: 'hybrid_tool',
        description: 'Prefers Tool#execute()',
        execute: async () => ({ result: { ok: true } }),
      },
    ]);
    expect(
      await hybridHost.call(
        'hybrid_tool',
        { k: 1 },
        new AbortController().signal,
      ),
    ).toEqual({ via: 'tool.execute', input: { k: 1 } });
    expect(executeToolCalled).toBe(false);
    expect(hybridHost.diagnostics.execMethod).toBe('Tool.execute()');
  });

  it('reports fallback diagnostics and operates purely in-app when WebMCP is absent', async () => {
    const host = new WebmcpToolHost((signal) => ({ signal }), null);
    expect(host.mode).toBe('fallback');
    expect(host.diagnostics.surface).toBe('fallback');
    expect(host.diagnostics.execMethod).toBeNull();

    let changes = 0;
    host.addEventListener('change', () => changes++);

    const ready = host.register([
      {
        name: 'local_calc',
        description: 'Computes locally without WebMCP',
        execute: async (args) => ({ result: { sum: Number(args.a) + 1 } }),
      },
    ]);
    host.waitForToolsUntil(ready);
    await ready;

    expect(changes).toBe(1);
    expect((await host.list()).map((t) => t.name)).toEqual(['local_calc']);
    expect(
      await host.call(
        'local_calc',
        { a: 41 },
        new AbortController().signal,
        'app',
      ),
    ).toEqual({ sum: 42 });

    host.unregisterAll();
    expect(changes).toBe(2);
    expect(await host.list()).toEqual([]);
  });

  it('does not leak fast tools into host.running when Chrome dispatches toolactivated after execute() resolves (livebridge-5uy)', async () => {
    const mcEvents = new EventTarget();
    const handlers = new Map<
      string,
      (
        input: string | Record<string, unknown>,
        options?: { signal?: AbortSignal },
      ) => Promise<unknown>
    >();
    const delayedMc: ModelContextLike = Object.assign(mcEvents, {
      async registerTool(tool: {
        name: string;
        execute: (
          input: string | Record<string, unknown>,
          options?: { signal?: AbortSignal },
        ) => Promise<unknown>;
      }) {
        handlers.set(tool.name, tool.execute);
      },
      async getTools() {
        return Array.from(handlers.keys()).map((name) => ({
          name,
          description: 'Lists assets',
          inputSchema: { type: 'object', properties: {} },
          window,
        }));
      },
      async executeTool(
        tool: WebmcpRegisteredTool,
        input?: string | Record<string, unknown>,
      ) {
        const fn = handlers.get(tool.name)!;
        // Simulate Chrome 159: fast microtask tool resolves before queued
        // toolactivated event fires on the next macrotask tick.
        const out = await fn(input ?? {});
        setTimeout(() => {
          mcEvents.dispatchEvent(
            Object.assign(new Event('toolactivated'), { toolName: tool.name }),
          );
        }, 0);
        return JSON.stringify(out);
      },
    });

    const host = new WebmcpToolHost(
      (signal) => ({ signal }),
      delayedMc,
      'document.modelContext',
    );
    await host.register([
      {
        name: 'list_assets',
        description: 'Lists assets',
        inputSchema: { type: 'object', properties: {} },
        execute: async () => ({ result: { count: 3 } }),
      },
    ]);

    const lifecycleEvents: string[] = [];
    host.addEventListener('toolactivated', (ev) => {
      lifecycleEvents.push((ev as WebmcpLifecycleEvent).toolName);
    });

    const res = await host.call(
      'list_assets',
      {},
      new AbortController().signal,
      'live',
    );
    expect(res).toEqual({ count: 3 });
    expect(host.running.size).toBe(0);

    // Wait for the delayed Chrome 159 toolactivated event to fire post-completion.
    await new Promise((r) => setTimeout(r, 20));
    expect(lifecycleEvents).toEqual(['list_assets']);
    expect(host.running.size).toBe(0);
    expect(host.running.has('list_assets')).toBe(false);
  });

  it('ref-counts overlapping concurrent calls to the same tool in host.running (livebridge-5uy)', async () => {
    const host = new WebmcpToolHost((signal) => ({ signal }), null);
    const resolvers: Array<() => void> = [];
    let runningEvents = 0;
    host.addEventListener('running', () => runningEvents++);

    await host.register([
      {
        name: 'slow_query',
        description: 'Runs a concurrent query',
        coalesceInFlight: false,
        execute: async (args) => {
          await new Promise<void>((resolve) => {
            resolvers.push(resolve);
          });
          return { result: { id: args.id } };
        },
      },
    ]);

    const p1 = host.call(
      'slow_query',
      { id: 1 },
      new AbortController().signal,
      'live',
    );
    const p2 = host.call(
      'slow_query',
      { id: 2 },
      new AbortController().signal,
      'app',
    );

    expect(host.running.has('slow_query')).toBe(true);
    expect(runningEvents).toBe(1);

    // Complete first call while second is still active: tool must remain running.
    resolvers[0]();
    expect(await p1).toEqual({ id: 1 });
    expect(host.running.has('slow_query')).toBe(true);
    expect(runningEvents).toBe(1);

    // Complete second call: tool now clears from host.running.
    resolvers[1]();
    expect(await p2).toEqual({ id: 2 });
    expect(host.running.has('slow_query')).toBe(false);
    expect(host.running.size).toBe(0);
    expect(runningEvents).toBe(2);
  });

  it('isolates per-call output metadata across concurrent overlapping calls (livebridge-465)', async () => {
    const handlers = new Map<
      string,
      (
        input: string | Record<string, unknown>,
        options?: { signal?: AbortSignal },
      ) => Promise<unknown>
    >();
    const mc: ModelContextLike = Object.assign(new EventTarget(), {
      async registerTool(tool: LegacyModelContextToolDescriptor) {
        handlers.set(tool.name, tool.execute);
      },
      async getTools() {
        return Array.from(handlers.keys()).map((name) => ({
          name,
          description: 'Captures visual snapshot',
          inputSchema: {
            type: 'object',
            properties: { tag: { type: 'string' } },
          },
          window,
        }));
      },
      async executeTool(
        tool: WebmcpRegisteredTool,
        input?: string | Record<string, unknown>,
      ) {
        const fn = handlers.get(tool.name)!;
        const out = await fn(input ?? {});
        return JSON.stringify(out);
      },
    });

    const host = new WebmcpToolHost(
      (signal) => ({ signal }),
      mc,
      'document.modelContext',
    );
    const gates: Record<string, () => void> = {};

    await host.register([
      {
        name: 'snap_view',
        description: 'Captures visual snapshot',
        inputSchema: {
          type: 'object',
          properties: { tag: { type: 'string' } },
        },
        coalesceInFlight: false,
        execute: async (args) => {
          const tag = String(args.tag);
          await new Promise<void>((resolve) => {
            gates[tag] = resolve;
          });
          return {
            result: { tag },
            imageDataUrl: `data:image/jpeg;base64,${tag}`,
            scheduling: tag === 'A' ? 'INTERRUPT' : 'SILENT',
            willContinue: tag === 'A',
          };
        },
      },
    ]);

    const pA = host.callWithOutput(
      'snap_view',
      { tag: 'A' },
      new AbortController().signal,
      'live',
    );
    const pB = host.callWithOutput(
      'snap_view',
      { tag: 'B' },
      new AbortController().signal,
      'live',
    );

    // Wait for both calls to enter execute(), then finish B before A so
    // any shared per-tool map would overwrite A's metadata with B's.
    await new Promise((r) => setTimeout(r, 10));
    gates.B();
    const outB = await pB;
    gates.A();
    const outA = await pA;

    expect(outA).toEqual({
      result: { tag: 'A' },
      imageDataUrl: 'data:image/jpeg;base64,A',
      scheduling: 'INTERRUPT',
      willContinue: true,
    });
    expect(outB).toEqual({
      result: { tag: 'B' },
      imageDataUrl: 'data:image/jpeg;base64,B',
      scheduling: 'SILENT',
      willContinue: false,
    });
  });

  it('forwards requestUserInteraction callback from native execute(input, client) into makeContext (livebridge-zug)', async () => {
    const capturedInteractions: Array<
      WebmcpUserInteractionCallback | undefined
    > = [];
    let registeredExec:
      | ((
          input: Record<string, unknown> | string,
          client?: {
            signal?: AbortSignal;
            requestUserInteraction?: WebmcpUserInteractionCallback;
          },
        ) => Promise<unknown>)
      | null = null;

    const tm: ToolManagerLike = {
      async registerTool(tool) {
        registeredExec = tool.execute;
      },
    };
    const host = new WebmcpToolHost(
      (signal, requestUserInteraction) => {
        capturedInteractions.push(requestUserInteraction);
        return { signal, requestUserInteraction };
      },
      { toolManager: tm, surface: 'window.toolManager' },
    );

    await host.register([
      {
        name: 'confirm_delete',
        description: 'Requires confirmation',
        execute: async (_args, ctx) => {
          const confirmed = await ctx.requestUserInteraction?.(
            async () => 'approved',
          );
          return { result: { confirmed } };
        },
      },
    ]);

    let promptCalls = 0;
    const client = {
      signal: new AbortController().signal,
      requestUserInteraction: async <T>(
        cb: () => Promise<T> | T,
      ): Promise<T> => {
        promptCalls++;
        return await cb();
      },
    };

    const res = await registeredExec!({}, client);
    expect(promptCalls).toBe(1);
    expect(res).toEqual({ confirmed: 'approved' });
    expect(typeof capturedInteractions[0]).toBe('function');
  });

  it('supports Dec 23-24 W3C WebMCP PRs (#435 ToolSource, #439 exposedToOrigins, #438 non-EventTarget ToolManager, #423 ToolExecutionError)', async () => {
    const regCalls: Array<{
      desc: ToolManagerToolDescriptor;
      opts?: ToolManagerRegisterToolOptions;
    }> = [];
    let toolsList: WebmcpRegisteredTool[] = [];
    let sourceAborted = false;
    const sourceEvents = new EventTarget();

    // Non-EventTarget ToolManager (PR #438: no addEventListener)
    const nonEtToolManager: ToolManagerLike = {
      async registerTool(desc, opts) {
        regCalls.push({ desc, opts });
        const handle: WebmcpRegisteredTool = {
          name: desc.name,
          naturalLanguageProperties: desc.naturalLanguageProperties,
          source: window,
          execute: (input, execOpts) => desc.execute(input ?? {}, execOpts),
        };
        toolsList = [...toolsList, handle];
      },
    };

    class FakeToolSource extends EventTarget implements ToolSourceLike {
      readonly source: Window;
      readonly signal?: AbortSignal;
      constructor(win: Window, options?: { signal?: AbortSignal }) {
        super();
        this.source = win;
        this.signal = options?.signal;
        options?.signal?.addEventListener('abort', () => {
          sourceAborted = true;
        });
      }
      get tools(): readonly WebmcpRegisteredTool[] {
        return toolsList;
      }
      override addEventListener(
        type: string,
        listener: EventListenerOrEventListenerObject | null,
      ) {
        sourceEvents.addEventListener(type, listener);
      }
      override removeEventListener(
        type: string,
        listener: EventListenerOrEventListenerObject | null,
      ) {
        sourceEvents.removeEventListener(type, listener);
      }
    }

    // Detection picks up ToolSource constructor on window
    const detected = detectWebmcpSurface(
      {} as Document,
      {
        toolManager: nonEtToolManager,
        ToolSource: FakeToolSource,
      } as unknown as Window,
    );
    expect(detected.surface).toBe('window.toolManager');
    expect(detected.toolSourceCtor).toBe(FakeToolSource);

    const host = new WebmcpToolHost((signal) => ({ signal }), detected);
    let changeEvents = 0;
    host.addEventListener('change', () => changeEvents++);

    await host.register([
      {
        name: 'lookup_doc',
        description: 'Reads a document',
        exposedToOrigins: ['https://trusted.example'],
        composedUnderAncestorOrigins: ['https://embedder.example'],
        execute: async () => ({ result: { title: 'Spec' } }),
      },
      {
        name: 'legacy_exposed',
        description: 'Uses deprecated exposedTo alias',
        exposedTo: ['https://legacy.example'],
        execute: async () => {
          const err = new DOMException(
            'Upstream tool failed',
            'ToolExecutionError',
          ) as DOMException & {
            cause?: unknown;
          };
          err.cause = new Error('rate limit exceeded');
          throw err;
        },
      },
    ]);

    expect(regCalls[0].opts?.exposedToOrigins).toEqual([
      'https://trusted.example',
    ]);
    expect(regCalls[0].opts?.composedUnderAncestorOrigins).toEqual([
      'https://embedder.example',
    ]);
    expect(regCalls[1].opts?.exposedToOrigins).toEqual([
      'https://legacy.example',
    ]);

    // Synchronous ToolSource.tools discovery (PR #435)
    const listed = await host.list();
    expect(listed.map((d) => d.name)).toEqual(['lookup_doc', 'legacy_exposed']);

    // ToolSource 'change' event re-emits 'toolchange'
    sourceEvents.dispatchEvent(new Event('change'));
    expect(changeEvents).toBe(1);

    // ToolExecutionError cause extraction (PR #423)
    const failed = await host.call(
      'legacy_exposed',
      {},
      new AbortController().signal,
      'live',
    );
    expect(failed.error).toContain('rate limit exceeded');

    // close() aborts the internal ToolSource AbortController
    expect(sourceAborted).toBe(false);
    host.close();
    expect(sourceAborted).toBe(true);

    // mount() returns { ready, dispose, unmount }, listens to pagehide, and calls close()
    let mountAborted = false;
    class MountToolSource extends FakeToolSource {
      constructor(win: Window, options?: { signal?: AbortSignal }) {
        super(win, options);
        options?.signal?.addEventListener('abort', () => {
          mountAborted = true;
        });
      }
    }
    const mountHost = new WebmcpToolHost((signal) => ({ signal }), {
      toolManager: nonEtToolManager,
      toolSourceCtor: MountToolSource,
      surface: 'window.toolManager',
    });
    const pageTarget = new EventTarget();
    const handle = mountHost.mount(
      [
        {
          name: 'mounted_pr435',
          description: 'Mounted tool',
          execute: async () => ({ result: { ok: true } }),
        },
      ],
      { target: pageTarget },
    );
    await handle.ready;
    expect(handle.unmount).toBe(handle.dispose);
    expect(mountAborted).toBe(false);
    pageTarget.dispatchEvent(new Event('pagehide'));
    expect(mountAborted).toBe(true);
    expect(mountHost.isRegistered('mounted_pr435')).toBe(false);
  });
});
