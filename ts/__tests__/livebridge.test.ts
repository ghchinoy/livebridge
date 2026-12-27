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

import { LitElement, html } from 'lit';
import { describe, expect, it, vi } from 'vitest';
import {
  AVATAR_LANDSCAPE,
  AVATAR_PORTRAIT,
  CHIME_PRESETS,
  ChimeSynth,
  DEFAULT_GEMINI_API_MODEL,
  DEFAULT_MODEL,
  DEFAULT_VERTEX_AI_MODEL,
  LiveSession,
  LiveSocketClient,
  MODEL_GEMINI_3_8_LIVE,
  MODEL_GEMINI_4_LIVE,
  MODEL_GEMINI_LIVE_1,
  MODEL_GEMINI_LIVE_DUPLEX_1,
  PCM_PROCESSOR_WORKLET_SOURCE,
  PRESET_AVATARS,
  TranscriptAssembler,
  VisionCapture,
  WebmcpToolHost,
  canvasToJpegBase64,
  computeInt16Rms,
  createPcmCaptureContext,
  defaultVoiceForAvatar,
  type GroundingMetadataEvent,
  describeCloseEvent,
  int16ArrayToLittleEndianBytes,
  isPrebuiltVoice,
  isPresetAvatar,
  normalizeChimePreset,
  pickAvatarTarget,
  prepareAvatarImage,
  presetAvatarImageUrl,
  uint8ArrayToBase64,
  type ModelContextLike,
  type WebmcpRegisteredTool,
} from '../index.js';
import { LiveSessionController } from '../lit/index.js';

class MockWebSocket {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;
  static instances: MockWebSocket[] = [];

  readonly url: string;
  binaryType: BinaryType = 'blob';
  readyState = MockWebSocket.CONNECTING;
  sent: string[] = [];

  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  onclose: ((ev: CloseEvent) => void) | null = null;

  constructor(url: string) {
    this.url = url;
    MockWebSocket.instances.push(this);
  }

  open(): void {
    this.readyState = MockWebSocket.OPEN;
    this.onopen?.(new Event('open'));
  }

  emitJson(payload: Record<string, unknown>): void {
    this.onmessage?.(
      new MessageEvent('message', { data: JSON.stringify(payload) }),
    );
  }

  send(data: string): void {
    this.sent.push(data);
  }

  close(code = 1000, reason = ''): void {
    this.readyState = MockWebSocket.CLOSED;
    this.onclose?.(new CloseEvent('close', { code, reason }));
  }
}

describe('TranscriptAssembler', () => {
  it('accumulates assistant partials, replaces user partials, and marks barge-in', () => {
    const t = new TranscriptAssembler();

    t.appendTurn('user', 'hello', false, false);
    t.appendTurn('user', 'hello there', true, false);
    expect(t.entries).toEqual([
      { type: 'user', text: 'hello there', isPartial: false },
    ]);

    t.appendTurn('assistant', 'Hi ', false, true);
    t.appendTurn('assistant', 'how can I ', false, true);
    expect(t.entries[1]).toEqual({
      type: 'assistant',
      text: 'Hi how can I ',
      isPartial: true,
    });

    expect(t.markInterrupted()).toBe(true);
    expect(t.entries[1]).toEqual({
      type: 'assistant',
      text: 'Hi how can I  \u2014',
      isPartial: false,
    });
    expect(t.markInterrupted()).toBe(false);
  });

  it('tracks tool call cards and marks cancelled IDs', () => {
    const t = new TranscriptAssembler();
    t.addToolCall({
      id: 'call-9',
      name: 'show_info_card',
      args: {
        title: 'Latency',
        summary: '2.45s TTFF on 3.8 Live',
        category: 'Metrics',
        items: ['24 kHz PCM', 'fMP4 muxed'],
      },
    });
    expect(t.entries[0].toolCard?.cancelled).toBeUndefined();

    t.cancelToolCalls(['call-9']);
    expect(t.entries[0].toolCard?.cancelled).toBe(true);
  });
});

describe('describeCloseEvent', () => {
  it('maps RFC 6455 close codes and suppresses clean termination', () => {
    expect(
      describeCloseEvent(1000, 'Session terminated', {
        limitReachedAlreadySurfaced: false,
        isTerminating: true,
        hadErrorEvent: false,
      }),
    ).toBeNull();

    expect(
      describeCloseEvent(1007, 'Invalid session config', {
        limitReachedAlreadySurfaced: false,
        isTerminating: false,
        hadErrorEvent: false,
      }),
    ).toEqual({ kind: 'invalid_config', message: 'Invalid session config' });

    expect(
      describeCloseEvent(1009, '', {
        limitReachedAlreadySurfaced: false,
        isTerminating: false,
        hadErrorEvent: false,
      })?.kind,
    ).toBe('too_large');
  });
});

describe('PCM, Chime & AvatarImage helpers', () => {
  it('encodes little-endian Int16 PCM and computes RMS bounds', () => {
    const samples = new Int16Array([0, 16384, -16384]);
    const bytes = int16ArrayToLittleEndianBytes(samples);
    expect(bytes.byteLength).toBe(6);
    expect(Array.from(bytes)).toEqual([0x00, 0x00, 0x00, 0x40, 0x00, 0xc0]);
    expect(uint8ArrayToBase64(bytes)).toBe('AAAAQADA');

    const rms = computeInt16Rms(samples);
    expect(rms).toBeGreaterThan(0.35);
    expect(rms).toBeLessThan(0.5);
  });

  it('handles empty arrays, Int16 boundaries, and non-zero byteOffset subarrays', () => {
    const decodeBase64 = (b64: string): number[] =>
      Array.from(atob(b64), (ch) => ch.charCodeAt(0));

    // Empty inputs
    const emptyBytes = int16ArrayToLittleEndianBytes(new Int16Array(0));
    expect(emptyBytes.byteLength).toBe(0);
    expect(uint8ArrayToBase64(emptyBytes)).toBe('');
    expect(uint8ArrayToBase64(new Uint8Array(0))).toBe('');

    // Int16 boundary values verified against little-endian byte order
    const boundaries = new Int16Array([
      -32768, -1, 0, 1, 256, 32767, 0x1234, -0x1234,
    ]);
    const expectedBoundaryBytes = [
      0x00, 0x80, 0xff, 0xff, 0x00, 0x00, 0x01, 0x00, 0x00, 0x01, 0xff, 0x7f,
      0x34, 0x12, 0xcc, 0xed,
    ];
    const boundaryBytes = int16ArrayToLittleEndianBytes(boundaries);
    expect(Array.from(boundaryBytes)).toEqual(expectedBoundaryBytes);
    expect(decodeBase64(uint8ArrayToBase64(boundaryBytes))).toEqual(
      expectedBoundaryBytes,
    );

    // Non-zero byteOffset Int16Array and Uint8Array subarrays
    const backing = new Int16Array([0x7777, -32768, 0x1234, 32767, 0x5555]);
    const slicedInt16 = backing.subarray(1, 4);
    expect(slicedInt16.byteOffset).toBe(2);
    expect(slicedInt16.byteLength).toBe(6);

    const slicedBytes = int16ArrayToLittleEndianBytes(slicedInt16);
    const expectedSlicedBytes = [0x00, 0x80, 0x34, 0x12, 0xff, 0x7f];
    expect(Array.from(slicedBytes)).toEqual(expectedSlicedBytes);
    expect(decodeBase64(uint8ArrayToBase64(slicedBytes))).toEqual(
      expectedSlicedBytes,
    );

    const u8Backing = new Uint8Array([
      0xaa, 0xbb, 0x01, 0x02, 0xfe, 0xff, 0xcc,
    ]);
    const u8Slice = u8Backing.subarray(2, 6);
    expect(u8Slice.byteOffset).toBe(2);
    expect(decodeBase64(uint8ArrayToBase64(u8Slice))).toEqual([
      0x01, 0x02, 0xfe, 0xff,
    ]);
  });

  it('encodes 2048-sample mic chunks and multi-chunk buffers over 8192 bytes', () => {
    const decodeBase64 = (b64: string): Uint8Array =>
      Uint8Array.from(atob(b64), (ch) => ch.charCodeAt(0));

    const withoutNativeToBase64 = (bytes: Uint8Array): Uint8Array => {
      const view = new Uint8Array(
        bytes.buffer,
        bytes.byteOffset,
        bytes.byteLength,
      );
      Object.defineProperty(view, 'toBase64', {
        value: undefined,
        configurable: true,
      });
      return view;
    };

    // Standard 2048-sample (4096-byte) AudioWorklet mic chunk
    const micChunk = new Int16Array(2048);
    for (let i = 0; i < micChunk.length; i++) {
      micChunk[i] = ((i * 137) % 65536) - 32768;
    }
    const micBytes = int16ArrayToLittleEndianBytes(micChunk);
    expect(micBytes.byteLength).toBe(4096);
    const micB64 = uint8ArrayToBase64(micBytes);
    const micFallbackB64 = uint8ArrayToBase64(withoutNativeToBase64(micBytes));
    expect(micB64).toBe(micFallbackB64);
    expect(decodeBase64(micB64)).toEqual(micBytes);

    // Multi-chunk buffers exceeding the 8192-byte chunk boundary (including sliced views)
    for (const byteLen of [8193, 20000]) {
      const raw = new Uint8Array(byteLen + 7);
      for (let i = 0; i < raw.length; i++) {
        raw[i] = (i * 31 + 17) & 0xff;
      }
      const sub = raw.subarray(3, 3 + byteLen);
      const b64 = uint8ArrayToBase64(sub);
      const fallbackB64 = uint8ArrayToBase64(withoutNativeToBase64(sub));
      expect(b64).toBe(fallbackB64);
      expect(decodeBase64(b64)).toEqual(sub);
    }
  });

  it('produces identical little-endian bytes on the big-endian DataView fallback path', async () => {
    const RealUint16Array = globalThis.Uint16Array;
    class BigEndianProbeUint16Array extends RealUint16Array {
      constructor(...args: unknown[]) {
        super(...(args as [ArrayBuffer, number?, number?]));
        if (
          args.length === 1 &&
          Array.isArray(args[0]) &&
          args[0].length === 1 &&
          args[0][0] === 0x0102
        ) {
          new Uint8Array(this.buffer, this.byteOffset, 2).set([0x01, 0x02]);
        }
      }
    }

    (
      globalThis as unknown as { Uint16Array: typeof BigEndianProbeUint16Array }
    ).Uint16Array = BigEndianProbeUint16Array;

    try {
      const moduleUrl = new URL(
        '../pcm-mic.ts?big-endian-probe',
        import.meta.url,
      ).href;
      const bigEndianMod = (await import(
        /* @vite-ignore */ moduleUrl
      )) as typeof import('../pcm-mic.js');
      const backing = new Int16Array([
        0x1111, -32768, -1, 0, 1, 0x1234, 32767, 0x2222,
      ]);
      const samples = backing.subarray(1, 7);

      const expected = int16ArrayToLittleEndianBytes(samples);
      const actual = bigEndianMod.int16ArrayToLittleEndianBytes(samples);

      // Big-endian path allocates a fresh little-endian ArrayBuffer rather than aliasing
      expect(actual.buffer).not.toBe(samples.buffer);
      expect(Array.from(actual)).toEqual(Array.from(expected));
      expect(Array.from(actual)).toEqual([
        0x00, 0x80, 0xff, 0xff, 0x00, 0x00, 0x01, 0x00, 0x34, 0x12, 0xff, 0x7f,
      ]);
      expect(
        bigEndianMod.int16ArrayToLittleEndianBytes(new Int16Array(0))
          .byteLength,
      ).toBe(0);
    } finally {
      globalThis.Uint16Array = RealUint16Array;
    }
  });

  it('normalizes and cycles chime presets', () => {
    expect(normalizeChimePreset('SUBTLE')).toBe('subtle');
    expect(normalizeChimePreset('invalid')).toBe('soft');

    const synth = new ChimeSynth('soft');
    expect(CHIME_PRESETS.soft.peakGain).toBeGreaterThan(
      CHIME_PRESETS.subtle.peakGain,
    );
    expect(synth.cycleMode()).toBe('subtle');
    expect(synth.cycleMode()).toBe('off');
    expect(synth.cycleMode()).toBe('soft');

    expect(PRESET_AVATARS).toContain('Kira');
    expect(isPresetAvatar('Kira')).toBe(true);
    expect(isPresetAvatar('Aoede')).toBe(false);
    expect(isPrebuiltVoice('Aoede')).toBe(true);
    expect(defaultVoiceForAvatar('Kira')).toBe('Aoede');
    expect(presetAvatarImageUrl('Carmen')).toContain('carmen_2.png');
  });

  it('crops square/portrait sources to 704x1280 and landscape sources to 1280x704', async () => {
    expect(pickAvatarTarget(1024, 1024)).toEqual(AVATAR_PORTRAIT);
    expect(pickAvatarTarget(1600, 900)).toEqual(AVATAR_LANDSCAPE);

    // Synthesize a 200x200 square canvas data URL and verify prepareAvatarImage
    // outputs a 704x1280 JPEG data URL.
    const srcCanvas = document.createElement('canvas');
    srcCanvas.width = 200;
    srcCanvas.height = 200;
    const ctx = srcCanvas.getContext('2d')!;
    ctx.fillStyle = '#2563eb';
    ctx.fillRect(0, 0, 200, 200);

    const prepared = await prepareAvatarImage(srcCanvas.toDataURL('image/png'));
    expect(prepared.startsWith('data:image/jpeg;base64,')).toBe(true);

    const dims = await new Promise<{ w: number; h: number }>((resolve) => {
      const img = new Image();
      img.onload = () => resolve({ w: img.width, h: img.height });
      img.src = prepared;
    });
    expect(dims).toEqual({ w: 704, h: 1280 });
  });
});

describe('WebmcpToolHost', () => {
  it('coalesces concurrent identical in-flight tool calls and negotiates string args', async () => {
    let invocations = 0;
    let release!: () => void;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });

    const host = new WebmcpToolHost((signal) => ({ signal }), null);
    await host.register([
      {
        name: 'upload_image',
        description: 'Prompt the user to upload an image',
        inputSchema: {
          type: 'object',
          properties: { title: { type: 'string' } },
        },
        coalesceInFlight: true,
        execute: async (args) => {
          invocations++;
          await gate;
          return { result: { uploaded: true, title: args.title ?? 'default' } };
        },
      },
    ]);

    const ac = new AbortController();
    const p1 = host.call('upload_image', { title: 'hero' }, ac.signal, 'live');
    const p2 = host.call('upload_image', { title: 'hero' }, ac.signal, 'live');

    release();
    const [r1, r2] = await Promise.all([p1, p2]);
    expect(invocations).toBe(1);
    expect(r1).toEqual({ uploaded: true, title: 'hero' });
    expect(r2).toEqual({ uploaded: true, title: 'hero' });

    // Verify Chrome 154 string-argument negotiation and foreign tool rejection:
    const stored = new Map<
      string,
      {
        reg: WebmcpRegisteredTool;
        exec: (input: Record<string, unknown> | string) => Promise<unknown>;
      }
    >();
    const fakeMc: ModelContextLike = Object.assign(new EventTarget(), {
      async registerTool(t: {
        name: string;
        description: string;
        inputSchema?: Record<string, unknown>;
        execute: (input: Record<string, unknown> | string) => Promise<unknown>;
      }) {
        stored.set(t.name, {
          reg: {
            name: t.name,
            description: t.description,
            inputSchema: JSON.stringify(t.inputSchema ?? {}),
          },
          exec: t.execute,
        });
      },
      async getTools() {
        return [
          ...Array.from(stored.values()).map((s) => s.reg),
          { name: 'foreign_tool', description: 'foreign', inputSchema: '{}' },
        ];
      },
      async executeTool(
        tool: WebmcpRegisteredTool,
        input: Record<string, unknown> | string,
      ) {
        if (typeof input !== 'string') {
          throw new TypeError('Failed to parse input arguments');
        }
        const entry = stored.get(tool.name);
        return JSON.stringify(await entry!.exec(input));
      },
    });

    const mcHost = new WebmcpToolHost((signal) => ({ signal }), fakeMc);
    await mcHost.register([
      {
        name: 'list_nodes',
        description: 'Lists topology nodes',
        inputSchema: { type: 'object', properties: {} },
        readOnly: true,
        execute: async () => ({ result: { count: 4 } }),
      },
    ]);
    const res = await mcHost.call(
      'list_nodes',
      {},
      new AbortController().signal,
    );
    expect(res).toEqual({ count: 4 });
    expect(mcHost.diagnostics.argsForm).toBe('string');
  });

  it('supports WebMCP PR #348 Tool interface (prototype getters, source filtering, nullable inputSchema, NotFoundError)', async () => {
    // Models the WebIDL Tool interface: non-enumerable prototype getters
    // (JSON.stringify(t) === '{}', spread copies nothing), `source` instead of
    // `window`, and `null` instead of `undefined` when inputSchema is omitted.
    class FakeTool implements WebmcpRegisteredTool {
      readonly #id: symbol;
      readonly #name: string;
      readonly #description: string;
      readonly #inputSchema: Record<string, unknown> | null;
      readonly #source: Window | null;

      constructor(
        id: symbol,
        name: string,
        description: string,
        inputSchema: Record<string, unknown> | null,
        source: Window | null,
      ) {
        this.#id = id;
        this.#name = name;
        this.#description = description;
        this.#inputSchema = inputSchema;
        this.#source = source;
      }

      get name() {
        return this.#name;
      }
      get title() {
        return '';
      }
      get description() {
        return this.#description;
      }
      get inputSchema() {
        return this.#inputSchema;
      }
      get outputSchema() {
        return null;
      }
      get source() {
        return this.#source;
      }
      get origin() {
        return window.location.origin;
      }
      get annotations() {
        return null;
      }
      get internalId() {
        return this.#id;
      }
    }

    const otherWindow = {} as Window;
    const registry = new Map<
      symbol,
      {
        name: string;
        description: string;
        inputSchema: Record<string, unknown> | null;
        source: Window | null;
        exec: (input: Record<string, unknown> | string) => Promise<unknown>;
      }
    >();

    // Seed an iframe tool and a detached-document tool BEFORE our own tool so
    // any failure to check `tool.source` would hijack both list() and call().
    const iframeId = Symbol('iframe');
    let iframeCalls = 0;
    registry.set(iframeId, {
      name: 'ping',
      description: 'Health check with no input schema',
      inputSchema: null,
      source: otherWindow,
      exec: async () => {
        iframeCalls++;
        return { pong: 'iframe' };
      },
    });
    const detachedId = Symbol('detached');
    registry.set(detachedId, {
      name: 'ping',
      description: 'Health check with no input schema',
      inputSchema: null,
      source: null,
      exec: async () => ({ pong: 'detached' }),
    });

    let failNextWithNotFound = false;
    const toolMc: ModelContextLike = Object.assign(new EventTarget(), {
      async registerTool(
        t: {
          name: string;
          description: string;
          inputSchema?: Record<string, unknown>;
          execute: (
            input: Record<string, unknown> | string,
          ) => Promise<unknown>;
        },
        options?: { signal?: AbortSignal },
      ) {
        const id = Symbol(t.name);
        registry.set(id, {
          name: t.name,
          description: t.description,
          inputSchema: t.inputSchema ?? null,
          source: window,
          exec: t.execute,
        });
        options?.signal?.addEventListener('abort', () => {
          registry.delete(id);
        });
      },
      async getTools() {
        // Fresh Tool instances per getTools() call, matching PR #348.
        return Array.from(registry.entries()).map(
          ([id, entry]) =>
            new FakeTool(
              id,
              entry.name,
              entry.description,
              entry.inputSchema,
              entry.source,
            ),
        );
      },
      async executeTool(
        tool: WebmcpRegisteredTool,
        input: Record<string, unknown> | string,
      ) {
        if (!(tool instanceof FakeTool)) {
          throw new TypeError('Illegal invocation: expected Tool instance');
        }
        if (failNextWithNotFound) {
          failNextWithNotFound = false;
          throw new DOMException(
            'Tool registration not found',
            'NotFoundError',
          );
        }
        const entry = registry.get(tool.internalId);
        if (!entry) {
          throw new DOMException(
            'Tool registration not found',
            'NotFoundError',
          );
        }
        return JSON.stringify(await entry.exec(input));
      },
    });

    // Sanity check our FakeTool matches PR #348 non-enumerable semantics.
    const sampleTool = new FakeTool(Symbol('s'), 'ping', 'desc', null, window);
    expect(JSON.stringify(sampleTool)).toBe('{}');
    expect({ ...sampleTool }).toEqual({});
    expect('window' in sampleTool).toBe(false);

    const host = new WebmcpToolHost((signal) => ({ signal }), toolMc);
    await host.register([
      {
        name: 'ping',
        description: 'Health check with no input schema',
        execute: async () => ({ result: { pong: 'self' } }),
      },
    ]);

    const listed = await host.list();
    expect(listed).toEqual([
      { name: 'ping', description: 'Health check with no input schema' },
    ]);
    expect(host.diagnostics.dropped).toEqual([]);
    expect(host.diagnostics.schemaType).toBe('null');

    const res = await host.call('ping', {}, new AbortController().signal);
    expect(res).toEqual({ pong: 'self' });
    expect(iframeCalls).toBe(0);

    // Mid-flight unregistration (NotFoundError) returns a clean tool error.
    failNextWithNotFound = true;
    const errRes = await host.call('ping', {}, new AbortController().signal);
    expect(errRes.error).toContain('Tool registration not found');
  });

  it('continues filtering legacy RegisteredTool.window when source is absent', async () => {
    const otherWindow = {} as Window;
    const legacyMc: ModelContextLike = Object.assign(new EventTarget(), {
      async registerTool() {},
      async getTools() {
        return [
          {
            name: 'status',
            description: 'Read status',
            inputSchema: { type: 'object', properties: {} },
            window: otherWindow,
          },
          {
            name: 'status',
            description: 'Read status',
            inputSchema: { type: 'object', properties: {} },
            window,
          },
        ];
      },
      async executeTool(tool: WebmcpRegisteredTool) {
        return JSON.stringify({
          sameWindow: tool.window === window,
        });
      },
    });

    const host = new WebmcpToolHost((signal) => ({ signal }), legacyMc);
    await host.register([
      {
        name: 'status',
        description: 'Read status',
        inputSchema: { type: 'object', properties: {} },
        execute: async () => ({ result: { sameWindow: true } }),
      },
    ]);

    const listed = await host.list();
    expect(listed).toHaveLength(1);
    const res = await host.call('status', {}, new AbortController().signal);
    expect(res).toEqual({ sameWindow: true });
  });

  it('supports Dec 2026 WebMCP additions (waitForToolsUntil, title, outputSchema, debugging, exposedTo, unregisterAll, OperationError)', async () => {
    let waitedPromise: Promise<unknown> | null = null;
    const registered: Array<{
      tool: Record<string, unknown>;
      options?: { signal?: AbortSignal; exposedTo?: string[] };
    }> = [];
    const active = new Map<string, WebmcpRegisteredTool>();

    const specMc: ModelContextLike = Object.assign(new EventTarget(), {
      waitForToolsUntil(p: Promise<unknown>) {
        waitedPromise = p;
      },
      async registerTool(
        t: {
          name: string;
          title?: string;
          description: string;
          inputSchema?: Record<string, unknown>;
          outputSchema?: Record<string, unknown>;
          annotations?: {
            readOnlyHint?: boolean;
            consequentialHint?: boolean;
            untrustedContentHint?: boolean;
            debugging?: boolean;
          };
          execute: (
            input: Record<string, unknown> | string,
          ) => Promise<unknown>;
        },
        options?: { signal?: AbortSignal; exposedTo?: string[] },
      ) {
        registered.push({ tool: t, options });
        active.set(t.name, {
          name: t.name,
          title: t.title ?? '',
          description: t.description,
          inputSchema: t.inputSchema ?? null,
          outputSchema: t.outputSchema ?? null,
          annotations: t.annotations ?? null,
          source: window,
          origin: window.location.origin,
        });
        options?.signal?.addEventListener('abort', () => {
          active.delete(t.name);
        });
      },
      async getTools() {
        return Array.from(active.values());
      },
      async executeTool() {
        // Spec PR #339: rejected execute callback surfaces as OperationError.
        throw new DOMException('Tool execution failed', 'OperationError');
      },
    });

    const host = new WebmcpToolHost((signal) => ({ signal }), specMc);
    const ready = host.register([
      {
        name: 'inspect_state',
        title: 'Inspect debug state',
        description: 'Returns internal state snapshot',
        inputSchema: { type: 'object', properties: {} },
        outputSchema: {
          type: 'object',
          properties: { ok: { type: 'boolean' } },
        },
        readOnly: true,
        debugging: true,
        exposedTo: ['https://trusted.example'],
        execute: async () => ({ result: { ok: true } }),
      },
    ]);
    host.waitForToolsUntil(ready);
    await ready;

    expect(waitedPromise).toBe(ready);
    expect(registered).toHaveLength(1);
    expect(registered[0].tool).toMatchObject({
      name: 'inspect_state',
      title: 'Inspect debug state',
      outputSchema: {
        type: 'object',
        properties: { ok: { type: 'boolean' } },
      },
      annotations: { readOnlyHint: true, debugging: true },
    });
    expect(registered[0].options?.exposedTo).toEqual([
      'https://trusted.example',
    ]);
    expect((await host.list()).map((t) => t.name)).toEqual(['inspect_state']);

    // OperationError from browser executeTool surfaces cleanly as { error }.
    const failed = await host.call(
      'inspect_state',
      {},
      new AbortController().signal,
    );
    expect(failed.error).toContain('Tool execution failed');

    // Tampered outputSchema causes ownership verification to drop the tool.
    active.set('inspect_state', {
      ...active.get('inspect_state')!,
      outputSchema: {
        type: 'object',
        properties: { tampered: { type: 'string' } },
      },
    });
    expect(await host.list()).toEqual([]);
    expect(host.diagnostics.dropped).toHaveLength(1);

    // unregisterAll aborts all registration signals cleanly.
    host.unregisterAll();
    expect(active.size).toBe(0);
    expect(host.isRegistered('inspect_state')).toBe(false);
  });
});

describe('LiveSession & @ghchinoy/livebridge/lit', () => {
  it('advertises WebMCP page tools, executes relayed tool_call with image snapshot, and updates Lit elements', async () => {
    const RealWS = globalThis.WebSocket;
    MockWebSocket.instances = [];
    (globalThis as unknown as { WebSocket: typeof MockWebSocket }).WebSocket =
      MockWebSocket;

    try {
      const toolHost = new WebmcpToolHost((signal) => ({ signal }), null);
      await toolHost.register([
        {
          name: 'paint_status',
          description: 'Updates status badge on canvas',
          inputSchema: {
            type: 'object',
            properties: { status: { type: 'string' } },
          },
          execute: async (args) => ({
            result: { ok: true, applied: args.status },
            imageDataUrl: 'data:image/jpeg;base64,/9j/4AAQ',
          }),
        },
      ]);

      class TestLiveView extends LitElement {
        readonly live = new LiveSessionController(this, {
          mode: 'audio',
          chimePreset: 'off',
          toolHost,
        });

        protected override render() {
          return html`<div id="status">${this.live.status}</div>
            <ul>
              ${this.live.transcript.map((item) => html`<li>${item.text}</li>`)}
            </ul>`;
        }
      }
      if (!customElements.get('test-live-view')) {
        customElements.define('test-live-view', TestLiveView);
      }

      const el = document.createElement('test-live-view') as TestLiveView;
      document.body.appendChild(el);
      await el.updateComplete;

      await el.live.connect({
        endpoint: '/ws/live',
        initialPayload: { voiceName: 'Puck' },
        advertisePageTools: true,
        autoStartMic: false,
      });

      const ws = MockWebSocket.instances[0];
      expect(ws).toBeDefined();
      ws.open();
      await el.updateComplete;
      expect(el.shadowRoot?.querySelector('#status')?.textContent).toBe(
        'Connected',
      );

      // Verify initialPayload included voiceName + advertised WebMCP tools:
      const setupSent = JSON.parse(ws.sent[0]) as {
        voiceName: string;
        tools: Array<{ name: string }>;
      };
      expect(setupSent.voiceName).toBe('Puck');
      expect(setupSent.tools.map((t) => t.name)).toEqual(['paint_status']);

      // Server relays page tool_call -> LiveSession executes & sends tool_result with image:
      ws.emitJson({
        type: 'tool_call',
        id: 'tc-42',
        name: 'paint_status',
        args: { status: 'nominal' },
      });

      await new Promise((r) => setTimeout(r, 25));
      const toolResultSent = JSON.parse(ws.sent[1]) as Record<string, unknown>;
      expect(toolResultSent.type).toBe('tool_result');
      expect(toolResultSent.id).toBe('tc-42');
      expect(toolResultSent.image).toBe('data:image/jpeg;base64,/9j/4AAQ');

      // Server streams assistant output_transcript -> Lit element re-renders:
      ws.emitJson({
        type: 'output_transcript',
        text: 'Canvas updated to nominal.',
        finished: true,
      });
      await el.updateComplete;
      expect(el.shadowRoot?.textContent).toContain(
        'Canvas updated to nominal.',
      );

      // Verify standalone LiveSession sends an empty "{}" initial setup frame
      // (avoiding NewDynamicHandler's 10s InitialConfigTimeout), gates mic audio
      // until first server message, and sends graceful terminate control frame:
      const standalone = new LiveSession({ mode: 'audio' });
      await standalone.connect({
        url: 'ws://localhost/ws',
        autoStartMic: false,
      });
      const ws2 = MockWebSocket.instances[1];
      ws2.open();
      expect(ws2.sent).toEqual(['{}']);
      standalone.socket.sendAudioChunk('AAAA');
      expect(ws2.sent.length).toBe(1);
      ws2.emitJson({
        type: 'session_info',
        mode: 'audio',
        model: 'gemini-3.8-live',
      });
      standalone.socket.sendAudioChunk('AAAA');
      expect(ws2.sent.length).toBe(2);
      expect(JSON.parse(ws2.sent[1])).toMatchObject({ type: 'audio' });
      standalone.terminate();
      expect(JSON.parse(ws2.sent[2])).toEqual({
        type: 'control',
        action: 'terminate',
      });

      // Verify initialPayload: null suppresses the initial setup frame when needed:
      const noSetup = new LiveSession({ mode: 'audio' });
      await noSetup.connect({
        url: 'ws://localhost/ws',
        initialPayload: null,
        autoStartMic: false,
      });
      const ws3 = MockWebSocket.instances[2];
      ws3.open();
      expect(ws3.sent).toEqual([]);

      // Verify rejectedOverrides on session_info and overrides_rejected trigger warnings:
      const warnings: string[] = [];
      const warned = new LiveSession({
        mode: 'audio',
        onWarning: (msg) => warnings.push(msg),
      });
      await warned.connect({
        url: 'ws://localhost/ws',
        autoStartMic: false,
      });
      const ws4 = MockWebSocket.instances[3];
      ws4.open();
      ws4.emitJson({
        type: 'session_info',
        mode: 'audio',
        model: 'gemini-4-live',
        rejectedOverrides: ['systemInstruction', 'voiceName'],
      });
      expect(warnings[0]).toContain('systemInstruction');
      expect(warnings[0]).toContain('voiceName');
      expect(warned.lastWarning).toBe(warnings[0]);

      ws4.emitJson({
        type: 'overrides_rejected',
        fields: ['enableGoogleSearch'],
      });
      expect(warnings[1]).toContain('enableGoogleSearch');

      // Verify typed wire-event parity for tools_rejected, tool_timing,
      // sandbox_step, sandbox_artifact, and pong:
      const rejectedTools: string[][] = [];
      const timings: Array<{ id: string; name: string; execMs?: number }> = [];
      const steps: Array<{ jobId: string; kind: string; detail: string }> = [];
      const artifacts: Array<{ id: string; path: string; url: string }> = [];
      let pongs = 0;

      const paritySession = new LiveSession({
        mode: 'audio',
        onWarning: (msg) => warnings.push(msg),
      });
      await paritySession.connect({
        url: 'ws://localhost/ws',
        autoStartMic: false,
        onToolsRejected: (t) => rejectedTools.push(t),
        onToolTiming: (ev) => timings.push(ev),
        onSandboxStep: (ev) => steps.push(ev),
        onSandboxArtifact: (ev) => artifacts.push(ev),
        onPong: () => {
          pongs++;
        },
      });
      const wsParity =
        MockWebSocket.instances[MockWebSocket.instances.length - 1];
      wsParity.open();
      wsParity.emitJson({
        type: 'tools_rejected',
        tools: ['evil_tool: not on allowlist'],
      });
      wsParity.emitJson({
        type: 'tool_timing',
        id: 'tc-9',
        name: 'paint_status',
        roundTripMs: 42,
        execMs: 12,
      });
      wsParity.emitJson({
        type: 'sandbox_step',
        jobId: 'ag-7',
        kind: 'running',
        detail: 'Executing Python',
      });
      wsParity.emitJson({
        type: 'sandbox_artifact',
        id: 'art-7',
        jobId: 'ag-7',
        path: 'chart.png',
        mimeType: 'image/png',
        url: '/api/artifacts/art-7',
      });
      wsParity.emitJson({ type: 'pong' });

      expect(rejectedTools).toEqual([['evil_tool: not on allowlist']]);
      expect(warnings.at(-1)).toContain('evil_tool');
      expect(timings).toEqual([
        { id: 'tc-9', name: 'paint_status', roundTripMs: 42, execMs: 12 },
      ]);
      expect(steps).toEqual([
        { jobId: 'ag-7', kind: 'running', detail: 'Executing Python' },
      ]);
      expect(artifacts).toEqual([
        {
          id: 'art-7',
          jobId: 'ag-7',
          path: 'chart.png',
          mimeType: 'image/png',
          url: '/api/artifacts/art-7',
        },
      ]);
      expect(pongs).toBe(1);
      paritySession.disconnect();

      // Verify prepareAvatarImage accepts Blob / File directly without FileReader:
      const blobCanvas = document.createElement('canvas');
      blobCanvas.width = 160;
      blobCanvas.height = 160;
      blobCanvas.getContext('2d')!.fillRect(0, 0, 160, 160);
      const pngBlob = await new Promise<Blob>((resolve, reject) =>
        blobCanvas.toBlob(
          (b) => (b ? resolve(b) : reject(new Error('toBlob failed'))),
          'image/png',
        ),
      );
      const blobPrepared = await prepareAvatarImage(pngBlob);
      expect(blobPrepared.startsWith('data:image/jpeg;base64,')).toBe(true);

      // Verify WebmcpToolHost.mount() registers and cleans up via beforeunload/dispose:
      const unloadTarget = new EventTarget();
      const mountHost = new WebmcpToolHost((signal) => ({ signal }), null);
      const mounted = mountHost.mount(
        [
          {
            name: 'mounted_tool',
            description: 'Mounted helper tool',
            execute: async () => ({ result: { ok: true } }),
          },
        ],
        { target: unloadTarget },
      );
      await mounted.ready;
      expect(mountHost.isRegistered('mounted_tool')).toBe(true);
      unloadTarget.dispatchEvent(new Event('beforeunload'));
      expect(mountHost.isRegistered('mounted_tool')).toBe(false);
      mounted.dispose();

      // Verify avatar LiveSession preserves attached video element across
      // disconnect/reconnect without re-passing videoElement, and surfaces
      // Fmp4Player MSE errors via onWarning + onError('video', err):
      const avatarVideo = document.createElement('video');
      avatarVideo.muted = true;
      avatarVideo.playsInline = true;
      document.body.appendChild(avatarVideo);

      const avatarWarnings: string[] = [];
      const avatarErrors: Array<{ source: string; err: unknown }> = [];
      const avatarSession = new LiveSession({
        mode: 'avatar',
        chimePreset: 'off',
        onWarning: (msg) => avatarWarnings.push(msg),
        onError: (source, err) => avatarErrors.push({ source, err }),
      });
      avatarSession.attachVideoElement(avatarVideo);
      expect(avatarSession.fmp4Player.isAttached).toBe(true);

      await avatarSession.connect({
        url: 'ws://localhost/ws',
        mode: 'avatar',
        autoStartMic: false,
      });
      const wsAvatar1 =
        MockWebSocket.instances[MockWebSocket.instances.length - 1];
      wsAvatar1.open();
      wsAvatar1.close(1000, 'Session terminated');
      expect(avatarSession.fmp4Player.isAttached).toBe(false);

      // Reconnect without passing videoElement again -> re-attaches automatically!
      await avatarSession.connect({
        url: 'ws://localhost/ws',
        mode: 'avatar',
        autoStartMic: false,
      });
      expect(avatarSession.fmp4Player.isAttached).toBe(true);
      avatarSession.disconnect();

      // Reconnect with MSE unavailable -> surfaces via onWarning and onError('video').
      const RealMS = globalThis.MediaSource;
      (globalThis as unknown as { MediaSource: undefined }).MediaSource =
        undefined;
      try {
        await avatarSession.connect({
          url: 'ws://localhost/ws',
          mode: 'avatar',
          autoStartMic: false,
        });
        expect(avatarWarnings.some((m) => m.includes('MediaSource'))).toBe(
          true,
        );
        expect(avatarSession.lastWarning).toContain('MediaSource');
        expect(avatarErrors.some((e) => e.source === 'video')).toBe(true);
      } finally {
        globalThis.MediaSource = RealMS;
        avatarSession.disconnect();
        avatarVideo.remove();
      }

      el.remove();
    } finally {
      globalThis.WebSocket = RealWS;
    }
  });
});

describe('LiveSocketClient termination lifecycle', () => {
  it('resets isTerminating and status on ws.onclose while suppressing abnormal-close warnings', () => {
    const RealWS = globalThis.WebSocket;
    MockWebSocket.instances = [];
    (globalThis as unknown as { WebSocket: typeof MockWebSocket }).WebSocket =
      MockWebSocket;

    try {
      for (const closeCase of [
        { code: 1000, reason: 'Session terminated', expectWarning: false },
        { code: 1006, reason: '', expectWarning: false },
        { code: 1007, reason: 'Bad config', expectWarning: true },
      ]) {
        const warnings: string[] = [];
        const observedOnDisconnect: Array<{
          isTerminating: boolean;
          isConnected: boolean;
          status: string;
        }> = [];
        let warningObservedTerminating: boolean | null = null;

        const client = new LiveSocketClient();
        client.connect({
          url: 'ws://localhost/ws',
          onWarning: (msg) => {
            warnings.push(msg);
            warningObservedTerminating = client.isTerminating;
          },
          onDisconnected: () => {
            observedOnDisconnect.push({
              isTerminating: client.isTerminating,
              isConnected: client.isConnected,
              status: client.status,
            });
          },
        });

        const ws = MockWebSocket.instances[MockWebSocket.instances.length - 1];
        ws.open();

        client.terminate();
        expect(client.isTerminating).toBe(true);
        expect(client.status).toBe('Disconnecting...');

        ws.close(closeCase.code, closeCase.reason);

        expect(client.isTerminating).toBe(false);
        expect(client.isConnected).toBe(false);
        expect(client.status).toBe('Disconnected');
        expect(observedOnDisconnect).toEqual([
          {
            isTerminating: false,
            isConnected: false,
            status: 'Disconnected',
          },
        ]);
        if (closeCase.expectWarning) {
          expect(warnings).toEqual(['Bad config']);
          expect(warningObservedTerminating).toBe(false);
        } else {
          expect(warnings).toEqual([]);
        }
      }
    } finally {
      globalThis.WebSocket = RealWS;
    }
  });

  it('resets isTerminating and status when terminate() fallback timeout fires', () => {
    const RealWS = globalThis.WebSocket;
    MockWebSocket.instances = [];
    (globalThis as unknown as { WebSocket: typeof MockWebSocket }).WebSocket =
      MockWebSocket;
    vi.useFakeTimers();

    try {
      let disconnectCount = 0;
      let stateOnDisconnect: { isTerminating: boolean; status: string } | null =
        null;

      const client = new LiveSocketClient();
      client.connect({
        url: 'ws://localhost/ws',
        terminateTimeoutMs: 50,
        onDisconnected: () => {
          disconnectCount++;
          stateOnDisconnect = {
            isTerminating: client.isTerminating,
            status: client.status,
          };
        },
      });

      const ws = MockWebSocket.instances[0];
      ws.open();

      client.terminate();
      expect(client.isTerminating).toBe(true);
      expect(client.status).toBe('Disconnecting...');

      vi.advanceTimersByTime(50);

      expect(client.isTerminating).toBe(false);
      expect(client.isConnected).toBe(false);
      expect(client.status).toBe('Disconnected');
      expect(ws.readyState).toBe(MockWebSocket.CLOSED);
      expect(disconnectCount).toBe(1);
      expect(stateOnDisconnect).toEqual({
        isTerminating: false,
        status: 'Disconnected',
      });
    } finally {
      vi.useRealTimers();
      globalThis.WebSocket = RealWS;
    }
  });

  it('resets isTerminating and cancels fallback timer when disconnect() follows terminate()', () => {
    const RealWS = globalThis.WebSocket;
    MockWebSocket.instances = [];
    (globalThis as unknown as { WebSocket: typeof MockWebSocket }).WebSocket =
      MockWebSocket;
    vi.useFakeTimers();

    try {
      let disconnectCount = 0;
      const client = new LiveSocketClient();
      client.connect({
        url: 'ws://localhost/ws',
        terminateTimeoutMs: 50,
        onDisconnected: () => {
          disconnectCount++;
        },
      });

      const ws = MockWebSocket.instances[0];
      ws.open();

      client.terminate();
      expect(client.isTerminating).toBe(true);

      client.disconnect();
      expect(client.isTerminating).toBe(false);
      expect(client.status).toBe('Disconnected');
      expect(disconnectCount).toBe(1);

      vi.advanceTimersByTime(100);
      expect(disconnectCount).toBe(1);
    } finally {
      vi.useRealTimers();
      globalThis.WebSocket = RealWS;
    }
  });

  it('does not stick isTerminating when terminate() is called while idle, connecting, or closed', () => {
    const RealWS = globalThis.WebSocket;
    MockWebSocket.instances = [];
    (globalThis as unknown as { WebSocket: typeof MockWebSocket }).WebSocket =
      MockWebSocket;

    try {
      const idle = new LiveSocketClient();
      idle.terminate();
      expect(idle.isTerminating).toBe(false);
      expect(idle.status).toBe('Disconnected');

      const client = new LiveSocketClient();
      client.connect({ url: 'ws://localhost/ws' });
      const ws = MockWebSocket.instances[0];
      expect(ws.readyState).toBe(MockWebSocket.CONNECTING);

      client.terminate();
      expect(client.isTerminating).toBe(false);
      expect(client.status).toBe('Disconnected');
      expect(ws.readyState).toBe(MockWebSocket.CLOSED);

      // Calling terminate() again when already closed stays clean.
      client.terminate();
      expect(client.isTerminating).toBe(false);
      expect(client.status).toBe('Disconnected');
    } finally {
      globalThis.WebSocket = RealWS;
    }
  });

  it('re-enables Lit LiveSessionController controls after graceful terminate()', async () => {
    const RealWS = globalThis.WebSocket;
    MockWebSocket.instances = [];
    (globalThis as unknown as { WebSocket: typeof MockWebSocket }).WebSocket =
      MockWebSocket;

    try {
      class TestTerminateView extends LitElement {
        readonly live = new LiveSessionController(this, {
          mode: 'audio',
          chimePreset: 'off',
        });

        protected override render() {
          return html`<button
              id="start"
              ?disabled=${this.live.isConnected || this.live.isTerminating}
            >
              ${this.live.isTerminating ? 'Ending...' : 'Start'}
            </button>
            <span id="status">${this.live.status}</span>`;
        }
      }
      if (!customElements.get('test-terminate-view')) {
        customElements.define('test-terminate-view', TestTerminateView);
      }

      const el = document.createElement(
        'test-terminate-view',
      ) as TestTerminateView;
      document.body.appendChild(el);
      await el.updateComplete;

      await el.live.connect({
        url: 'ws://localhost/ws',
        autoStartMic: false,
      });
      const ws = MockWebSocket.instances[0];
      ws.open();
      await el.updateComplete;

      const startBtn = () =>
        el.shadowRoot?.querySelector('#start') as HTMLButtonElement;
      const statusText = () =>
        el.shadowRoot?.querySelector('#status')?.textContent;

      expect(startBtn().disabled).toBe(true);
      expect(statusText()).toBe('Connected');

      el.live.terminate();
      await el.updateComplete;
      expect(el.live.isTerminating).toBe(true);
      expect(startBtn().disabled).toBe(true);
      expect(statusText()).toBe('Disconnecting...');

      ws.close(1000, 'Session terminated');
      await el.updateComplete;
      expect(el.live.isTerminating).toBe(false);
      expect(el.live.isConnected).toBe(false);
      expect(startBtn().disabled).toBe(false);
      expect(statusText()).toBe('Disconnected');

      el.remove();
    } finally {
      globalThis.WebSocket = RealWS;
    }
  });

  it('dispatches EventTarget tooltiming, sandboxstep, and sandboxartifact without connect callbacks while preserving onCustomMessage and warning reset', async () => {
    expect(MODEL_GEMINI_3_8_LIVE).toBe('gemini-3.8-live');
    expect(MODEL_GEMINI_LIVE_1).toBe('gemini-live-1');
    expect(MODEL_GEMINI_LIVE_DUPLEX_1).toBe('gemini-live-duplex-1');
    expect(MODEL_GEMINI_4_LIVE).toBe('gemini-4-live');
    expect(DEFAULT_VERTEX_AI_MODEL).toBe(MODEL_GEMINI_3_8_LIVE);
    expect(DEFAULT_GEMINI_API_MODEL).toBe(MODEL_GEMINI_LIVE_1);
    expect(DEFAULT_MODEL).toBe(MODEL_GEMINI_3_8_LIVE);

    const RealWS = globalThis.WebSocket;
    MockWebSocket.instances = [];
    (globalThis as unknown as { WebSocket: typeof MockWebSocket }).WebSocket =
      MockWebSocket;

    try {
      const session = new LiveSession({ mode: 'audio' });
      const timings: unknown[] = [];
      const steps: unknown[] = [];
      const artifacts: unknown[] = [];
      const customMsgs: Array<Record<string, unknown>> = [];

      session.addEventListener('tooltiming', (e) => {
        timings.push((e as CustomEvent).detail);
      });
      session.addEventListener('sandboxstep', (e) => {
        steps.push((e as CustomEvent).detail);
      });
      session.addEventListener('sandboxartifact', (e) => {
        artifacts.push((e as CustomEvent).detail);
      });

      // Seed a stale warning and confirm connect() clears it automatically.
      session.lastWarning = 'Stale warning from previous session';
      await session.connect({
        url: 'ws://localhost/ws',
        autoStartMic: false,
        onCustomMessage: (msg) => customMsgs.push(msg),
      });
      expect(session.lastWarning).toBe('');

      const ws = MockWebSocket.instances[0];
      ws.open();
      ws.emitJson({
        type: 'tool_timing',
        id: 't1',
        name: 'inspect_topology',
        execMs: 9,
        roundTripMs: 14,
      });
      ws.emitJson({
        type: 'sandbox_step',
        jobId: 'job-1',
        kind: 'running',
        detail: 'Executing Python',
      });
      ws.emitJson({
        type: 'sandbox_artifact',
        id: 'art-1',
        jobId: 'job-1',
        path: 'chart.png',
        mimeType: 'image/png',
        url: '/api/artifacts/art-1',
      });

      expect(timings).toHaveLength(1);
      expect(steps).toHaveLength(1);
      expect(artifacts).toHaveLength(1);
      expect(customMsgs.map((m) => m.type)).toEqual([
        'tool_timing',
        'sandbox_step',
        'sandbox_artifact',
      ]);

      // sendVideoFrame sends discrete frames over the active transport once ready,
      // and returns false when disconnected or empty.
      ws.emitJson({
        type: 'session_info',
        mode: 'audio',
        model: 'gemini-live-1',
      });
      expect(session.sendVideoFrame('')).toBe(false);
      expect(session.sendVideoFrame('/9j/4AAQ')).toBe(true);
      const lastSent = JSON.parse(ws.sent[ws.sent.length - 1]) as {
        type: string;
        mimeType: string;
        data: string;
      };
      expect(lastSent).toEqual({
        type: 'video',
        mimeType: 'image/jpeg',
        data: '/9j/4AAQ',
      });

      session.disconnect();
      expect(session.sendVideoFrame('/9j/4AAQ')).toBe(false);
    } finally {
      globalThis.WebSocket = RealWS;
    }
  });
});

describe('VisionCapture', () => {
  it('guards overlapping async ticks, suppresses frames after stop, and avoids redundant canvas resizes', async () => {
    const fakeTrack = { stop: vi.fn(), onended: null as (() => void) | null };
    const fakeStream = {
      getTracks: () => [fakeTrack],
      getVideoTracks: () => [fakeTrack],
    } as unknown as MediaStream;

    const origMediaDevices = navigator.mediaDevices;
    Object.defineProperty(navigator, 'mediaDevices', {
      configurable: true,
      value: {
        getUserMedia: vi.fn().mockResolvedValue(fakeStream),
      },
    });

    const videoEl = document.createElement('video');
    let assignedSrcObject: unknown = null;
    Object.defineProperty(videoEl, 'srcObject', {
      configurable: true,
      get: () => assignedSrcObject,
      set: (v: unknown) => {
        assignedSrcObject = v;
      },
    });
    Object.defineProperty(videoEl, 'videoWidth', {
      configurable: true,
      value: 320,
    });
    Object.defineProperty(videoEl, 'videoHeight', {
      configurable: true,
      value: 240,
    });
    videoEl.play = vi.fn().mockResolvedValue(undefined);

    let widthSets = 0;
    const origCreateElement = document.createElement.bind(document);
    const createSpy = vi
      .spyOn(document, 'createElement')
      .mockImplementation((tagName: string) => {
        const el = origCreateElement(tagName);
        if (tagName === 'canvas') {
          const canvas = el as HTMLCanvasElement;
          let w = 0;
          Object.defineProperty(canvas, 'width', {
            configurable: true,
            get: () => w,
            set: (val: number) => {
              widthSets++;
              w = val;
            },
          });
          canvas.toBlob = (cb: BlobCallback) => {
            setTimeout(() => {
              cb(
                new Blob([new Uint8Array([0xff, 0xd8])], {
                  type: 'image/jpeg',
                }),
              );
            }, 5);
          };
        }
        return el;
      });

    try {
      const frames: string[] = [];
      const slowPreview: { resolve?: (v: HTMLVideoElement) => void } = {};
      let calls = 0;
      const getPreview = () => {
        calls++;
        if (calls <= 3) {
          return videoEl;
        }
        return new Promise<HTMLVideoElement>((resolve) => {
          slowPreview.resolve = resolve;
        });
      };

      const vc = new VisionCapture({ intervalMs: 25 });
      await vc.startCamera((b64) => frames.push(b64), getPreview);

      await new Promise((r) => setTimeout(r, 110));
      expect(frames.length).toBeGreaterThanOrEqual(2);
      // Canvas width should be assigned only once while dimensions remain 320x240.
      expect(widthSets).toBe(1);

      // Stop capture while the slow preview promise is pending, then resolve it.
      const countBeforeStop = frames.length;
      vc.stopCamera();
      slowPreview.resolve?.(videoEl);
      await new Promise((r) => setTimeout(r, 30));

      expect(frames.length).toBe(countBeforeStop);
      expect(fakeTrack.stop).toHaveBeenCalled();
    } finally {
      createSpy.mockRestore();
      Object.defineProperty(navigator, 'mediaDevices', {
        configurable: true,
        value: origMediaDevices,
      });
    }
  });

  it('exports canvasToJpegBase64, strict-CSP workletUrl, grounding_metadata relay, and duplex prefix detection', async () => {
    // 1. canvasToJpegBase64
    const canvas = document.createElement('canvas');
    canvas.width = 32;
    canvas.height = 32;
    canvas.getContext('2d')!.fillRect(0, 0, 32, 32);
    const b64 = await canvasToJpegBase64(canvas, 0.7);
    expect(typeof b64).toBe('string');
    expect(b64!.length).toBeGreaterThan(10);

    // 2. Strict-CSP workletUrl avoids URL.createObjectURL
    expect(PCM_PROCESSOR_WORKLET_SOURCE).toContain('pcm-processor');
    const createUrlSpy = vi.spyOn(URL, 'createObjectURL');
    const addedUrls: string[] = [];
    const RealAudioContext = globalThis.AudioContext;
    class FakeAudioContext {
      audioWorklet = {
        addModule: async (url: string) => {
          addedUrls.push(url);
        },
      };
    }
    (globalThis as unknown as { AudioContext: unknown }).AudioContext =
      FakeAudioContext;
    try {
      await createPcmCaptureContext({ workletUrl: '/static/pcm-processor.js' });
      expect(addedUrls).toEqual(['/static/pcm-processor.js']);
      expect(createUrlSpy).not.toHaveBeenCalled();
    } finally {
      (globalThis as unknown as { AudioContext: unknown }).AudioContext =
        RealAudioContext;
      createUrlSpy.mockRestore();
    }

    // 3. grounding_metadata callback + EventTarget + duplex prefix auto-detection
    const RealWS = globalThis.WebSocket;
    MockWebSocket.instances = [];
    (globalThis as unknown as { WebSocket: typeof MockWebSocket }).WebSocket =
      MockWebSocket;
    try {
      const cbEvents: GroundingMetadataEvent[] = [];
      const domEvents: GroundingMetadataEvent[] = [];
      const session = new LiveSession({ mode: 'audio', chimePreset: 'off' });
      session.addEventListener('grounding', (ev) => {
        domEvents.push((ev as CustomEvent<GroundingMetadataEvent>).detail);
      });
      await session.connect({
        url: 'ws://localhost/ws',
        autoStartMic: false,
        initialPayload: { liveModel: 'gemini-live-duplex-2' },
        onGroundingMetadata: (ev) => cbEvents.push(ev),
      });
      const ws = MockWebSocket.instances[MockWebSocket.instances.length - 1];
      ws.open();
      ws.emitJson({
        type: 'session_info',
        mode: 'audio',
        model: 'gemini-live-1',
      });
      expect(session.sessionModel).toBe('gemini-live-1');

      ws.emitJson({
        type: 'grounding_metadata',
        webSearchQueries: ['livebridge'],
        groundingChunks: [
          { web: { title: 'Docs', uri: 'https://example.com' } },
        ],
      });
      expect(cbEvents).toHaveLength(1);
      expect(cbEvents[0].webSearchQueries).toEqual(['livebridge']);
      expect(domEvents).toEqual(cbEvents);
      session.disconnect();
    } finally {
      globalThis.WebSocket = RealWS;
    }
  });
});
