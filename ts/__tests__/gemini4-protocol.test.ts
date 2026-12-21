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
import { afterEach, describe, expect, it } from 'vitest';
import {
  LiveSession,
  LiveSocketClient,
  PcmMic,
  WebmcpToolHost,
  type ContextUpdatePayload,
  type FunctionBehavior,
  type FunctionResponseScheduling,
  type InteractionStatus,
  type MediaResolution,
  type ModelContextLike,
  type PageToolSpec,
  type SessionResumptionUpdate,
  type ThinkingLevel,
  type TurnCoverage,
  type WebmcpRegisteredTool,
} from '../index.js';
import { LiveSessionController, LiveSocketController } from '../lit/index.js';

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

const RealWS = globalThis.WebSocket;

function installMockWebSocket(): void {
  MockWebSocket.instances = [];
  (globalThis as unknown as { WebSocket: typeof MockWebSocket }).WebSocket =
    MockWebSocket;
}

afterEach(() => {
  globalThis.WebSocket = RealWS;
});

describe('Gemini 4 Live & WebMCP protocol extensions', () => {
  it('routes inbound thought, interaction_status, generation_complete, session_resumption_update, and go_away without polluting transcript', () => {
    installMockWebSocket();

    const thoughts: string[] = [];
    const statuses: InteractionStatus[] = [];
    let genCompleteCount = 0;
    const resumptions: SessionResumptionUpdate[] = [];
    const goAways: number[] = [];

    const client = new LiveSocketClient();
    client.connect({
      url: 'ws://localhost/ws',
      onThought: (text) => thoughts.push(text),
      onInteractionStatus: (status) => statuses.push(status),
      onGenerationComplete: () => genCompleteCount++,
      onSessionResumptionUpdate: (u) => resumptions.push(u),
      onGoAway: (ms) => goAways.push(ms),
    });

    const ws = MockWebSocket.instances[0];
    ws.open();

    // Thought frames stay completely isolated from TranscriptAssembler even mid-turn.
    ws.emitJson({ type: 'output_transcript', text: 'Hello ', finished: false });
    ws.emitJson({ type: 'thought', text: 'Checking calendar constraints...' });
    ws.emitJson({ type: 'output_transcript', text: 'world.', finished: true });

    expect(thoughts).toEqual(['Checking calendar constraints...']);
    expect(client.transcript).toEqual([
      { type: 'assistant', text: 'Hello world.', isPartial: false },
    ]);

    ws.emitJson({ type: 'interaction_status', status: 'IN_PROGRESS' });
    expect(client.interactionStatus).toBe('IN_PROGRESS');
    ws.emitJson({ type: 'interaction_status', status: 'IDLE' });
    expect(client.interactionStatus).toBe('IDLE');
    expect(statuses).toEqual(['IN_PROGRESS', 'IDLE']);

    ws.emitJson({ type: 'generation_complete' });
    expect(genCompleteCount).toBe(1);

    ws.emitJson({
      type: 'session_resumption_update',
      newHandle: 'handle-abc-123',
      resumable: true,
      lastConsumedClientMessageIndex: 42,
    });
    expect(client.resumptionHandle).toBe('handle-abc-123');
    expect(client.resumable).toBe(true);

    ws.emitJson({
      type: 'session_resumption_update',
      resumable: false,
    });
    expect(client.resumptionHandle).toBe('handle-abc-123');
    expect(client.resumable).toBe(false);
    expect(resumptions).toEqual([
      {
        newHandle: 'handle-abc-123',
        resumable: true,
        lastConsumedClientMessageIndex: 42,
      },
      { resumable: false },
    ]);

    ws.emitJson({ type: 'go_away', timeLeftMs: 15000 });
    expect(goAways).toEqual([15000]);
  });

  it('sends context_update frames with instruction, tools, explicit empty tools: [], or both', () => {
    installMockWebSocket();

    const client = new LiveSocketClient();
    expect(client.sendContextUpdate({ systemInstruction: 'too early' })).toBe(
      false,
    );

    client.connect({ url: 'ws://localhost/ws' });
    const ws = MockWebSocket.instances[0];
    ws.open();

    expect(client.sendContextUpdate({})).toBe(false);
    expect(ws.sent).toHaveLength(0);

    // Instruction only (omits tools key)
    expect(client.sendContextUpdate({ systemInstruction: 'Be concise.' })).toBe(
      true,
    );
    const frame1 = JSON.parse(ws.sent[0]) as Record<string, unknown>;
    expect(frame1).toEqual({
      type: 'context_update',
      systemInstruction: 'Be concise.',
    });
    expect('tools' in frame1).toBe(false);

    // Tools only (omits systemInstruction key)
    const tools: PageToolSpec[] = [
      {
        name: 'lookup_order',
        description: 'Fetches order status',
        inputSchema: { type: 'object', properties: {} },
        behavior: 'NON_BLOCKING',
      },
    ];
    expect(client.sendContextUpdate({ tools })).toBe(true);
    const frame2 = JSON.parse(ws.sent[1]) as Record<string, unknown>;
    expect(frame2).toEqual({
      type: 'context_update',
      tools,
    });
    expect('systemInstruction' in frame2).toBe(false);

    // Explicit empty tools array is preserved to clear advertised page tools
    expect(client.sendContextUpdate({ tools: [] })).toBe(true);
    const frame3 = JSON.parse(ws.sent[2]) as Record<string, unknown>;
    expect(frame3).toEqual({
      type: 'context_update',
      tools: [],
    });

    // Both instruction and tools together
    const both: ContextUpdatePayload = {
      systemInstruction: 'Switch to triage mode.',
      tools,
    };
    expect(client.sendContextUpdate(both)).toBe(true);
    expect(JSON.parse(ws.sent[3])).toEqual({
      type: 'context_update',
      systemInstruction: 'Switch to triage mode.',
      tools,
    });
  });

  it('includes optional scheduling and willContinue on sendToolResult without breaking legacy callers', () => {
    installMockWebSocket();

    const client = new LiveSocketClient();
    client.connect({ url: 'ws://localhost/ws' });
    const ws = MockWebSocket.instances[0];
    ws.open();

    // Legacy call (no scheduling/willContinue)
    client.sendToolResult(
      'call-1',
      'get_time',
      { iso: '2026-12-15T00:00:00Z' },
      { execMs: 12 },
    );
    const legacyFrame = JSON.parse(ws.sent[0]) as Record<string, unknown>;
    expect(legacyFrame).toEqual({
      type: 'tool_result',
      id: 'call-1',
      name: 'get_time',
      result: { iso: '2026-12-15T00:00:00Z' },
      execMs: 12,
    });
    expect('scheduling' in legacyFrame).toBe(false);
    expect('willContinue' in legacyFrame).toBe(false);

    const sched: FunctionResponseScheduling = 'WHEN_IDLE';
    client.sendToolResult(
      'call-2',
      'stream_logs',
      { line: 'step 1' },
      { scheduling: sched, willContinue: true },
    );
    expect(JSON.parse(ws.sent[1])).toEqual({
      type: 'tool_result',
      id: 'call-2',
      name: 'stream_logs',
      result: { line: 'step 1' },
      scheduling: 'WHEN_IDLE',
      willContinue: true,
    });

    client.sendToolResult(
      'call-2',
      'stream_logs',
      { done: true },
      { scheduling: 'SILENT', willContinue: false },
    );
    expect(JSON.parse(ws.sent[2])).toEqual({
      type: 'tool_result',
      id: 'call-2',
      name: 'stream_logs',
      result: { done: true },
      scheduling: 'SILENT',
      willContinue: false,
    });
  });

  it('forwards WebmcpToolHost behavior in fallback and native ModelContext modes', async () => {
    const behavior: FunctionBehavior = 'NON_BLOCKING';
    const fallbackHost = new WebmcpToolHost((signal) => ({ signal }), null);
    await fallbackHost.register([
      {
        name: 'async_search',
        description: 'Searches docs asynchronously',
        behavior,
        execute: async () => ({ result: { hits: 3 } }),
      },
      {
        name: 'sync_ping',
        description: 'Pings server',
        execute: async () => ({ result: { ok: true } }),
      },
    ]);

    const fallbackList = await fallbackHost.list();
    expect(fallbackList).toEqual([
      {
        name: 'async_search',
        description: 'Searches docs asynchronously',
        inputSchema: undefined,
        behavior: 'NON_BLOCKING',
      },
      {
        name: 'sync_ping',
        description: 'Pings server',
        inputSchema: undefined,
      },
    ]);
    expect('behavior' in fallbackList[1]).toBe(false);

    const stored = new Map<string, WebmcpRegisteredTool>();
    const fakeMc: ModelContextLike = Object.assign(new EventTarget(), {
      async registerTool(t: {
        name: string;
        description: string;
        inputSchema?: Record<string, unknown>;
      }) {
        stored.set(t.name, {
          name: t.name,
          description: t.description,
          inputSchema: t.inputSchema ?? null,
          source: window,
        });
      },
      async getTools() {
        return Array.from(stored.values());
      },
      async executeTool() {
        return '{}';
      },
    });

    const mcHost = new WebmcpToolHost((signal) => ({ signal }), fakeMc);
    await mcHost.register([
      {
        name: 'blocking_confirm',
        description: 'Confirms action',
        behavior: 'BLOCKING',
        execute: async () => ({ result: { confirmed: true } }),
      },
    ]);
    expect(await mcHost.list()).toEqual([
      {
        name: 'blocking_confirm',
        description: 'Confirms action',
        behavior: 'BLOCKING',
      },
    ]);
  });

  it('merges setup fields on LiveSession.connect, forwards tool scheduling, and updates Lit controllers', async () => {
    installMockWebSocket();

    const toolHost = new WebmcpToolHost((signal) => ({ signal }), null);
    await toolHost.register([
      {
        name: 'run_job',
        description: 'Runs background job',
        behavior: 'NON_BLOCKING',
        execute: async () => ({
          result: { started: true },
          scheduling: 'INTERRUPT',
          willContinue: true,
        }),
      },
    ]);

    const thinkingLevel: ThinkingLevel = 'MEDIUM';
    const session = new LiveSession({ mode: 'audio', toolHost });

    const observedEvents: string[] = [];
    session.addEventListener('thought', (ev) => {
      observedEvents.push(`thought:${(ev as CustomEvent<string>).detail}`);
    });
    session.addEventListener('interactionstatus', (ev) => {
      observedEvents.push(
        `status:${(ev as CustomEvent<InteractionStatus>).detail}`,
      );
    });
    session.addEventListener('generationcomplete', () => {
      observedEvents.push('gen_complete');
    });
    session.addEventListener('sessionresumptionupdate', (ev) => {
      const u = (ev as CustomEvent<SessionResumptionUpdate>).detail;
      observedEvents.push(`resume:${u.newHandle ?? ''}:${u.resumable}`);
    });
    session.addEventListener('goaway', (ev) => {
      observedEvents.push(`goaway:${(ev as CustomEvent<number>).detail}`);
    });

    await session.connect({
      url: 'ws://localhost/ws/live',
      autoStartMic: false,
      advertisePageTools: true,
      initialPayload: { voiceName: 'Aoede' },
      thinkingBudget: 1024,
      thinkingLevel,
      includeThoughts: true,
      sessionResumption: true,
      resumptionHandle: 'prev-handle-0',
      resumptionTransparent: true,
    });

    const ws1 = MockWebSocket.instances[0];
    ws1.open();

    const setup = JSON.parse(ws1.sent[0]) as Record<string, unknown>;
    expect(setup).toMatchObject({
      voiceName: 'Aoede',
      thinkingBudget: 1024,
      thinkingLevel: 'MEDIUM',
      includeThoughts: true,
      sessionResumption: true,
      resumptionHandle: 'prev-handle-0',
      resumptionTransparent: true,
    });
    expect(
      (setup.tools as PageToolSpec[]).map((t) => ({
        name: t.name,
        behavior: t.behavior,
      })),
    ).toEqual([{ name: 'run_job', behavior: 'NON_BLOCKING' }]);

    // Relayed page tool executes and propagates scheduling & willContinue.
    ws1.emitJson({ type: 'tool_call', id: 'tc-7', name: 'run_job', args: {} });
    await new Promise((r) => setTimeout(r, 25));
    const toolResult = JSON.parse(ws1.sent[1]) as Record<string, unknown>;
    expect(toolResult.type).toBe('tool_result');
    expect(toolResult.id).toBe('tc-7');
    expect(toolResult.scheduling).toBe('INTERRUPT');
    expect(toolResult.willContinue).toBe(true);

    ws1.emitJson({ type: 'thought', text: 'Planning step 2' });
    ws1.emitJson({ type: 'interaction_status', status: 'IN_PROGRESS' });
    ws1.emitJson({ type: 'generation_complete' });
    ws1.emitJson({
      type: 'session_resumption_update',
      newHandle: 'new-handle-9',
      resumable: true,
    });
    ws1.emitJson({ type: 'go_away', timeLeftMs: 5000 });

    expect(session.interactionStatus).toBe('IN_PROGRESS');
    expect(session.resumptionHandle).toBe('new-handle-9');
    expect(session.resumable).toBe(true);
    expect(observedEvents).toEqual([
      'thought:Planning step 2',
      'status:IN_PROGRESS',
      'gen_complete',
      'resume:new-handle-9:true',
      'goaway:5000',
    ]);

    expect(
      session.updateContext({
        systemInstruction: 'Updated instructions',
        tools: [],
      }),
    ).toBe(true);
    expect(JSON.parse(ws1.sent[2])).toEqual({
      type: 'context_update',
      systemInstruction: 'Updated instructions',
      tools: [],
    });

    // Lit LiveSessionController & LiveSocketController reactive bindings:
    class TestGemini4View extends LitElement {
      readonly live = new LiveSessionController(this, {
        mode: 'audio',
        chimePreset: 'off',
      });
      readonly sock = new LiveSocketController(this);

      protected override render() {
        return html`<span id="ix">${this.live.interactionStatus}</span
          ><span id="rh">${this.live.resumptionHandle}</span
          ><span id="resumable">${String(this.live.resumable)}</span
          ><span id="sock-ix">${this.sock.interactionStatus}</span>`;
      }
    }
    if (!customElements.get('test-gemini4-view')) {
      customElements.define('test-gemini4-view', TestGemini4View);
    }

    const el = document.createElement('test-gemini4-view') as TestGemini4View;
    document.body.appendChild(el);
    await el.updateComplete;

    await el.live.connect({ url: 'ws://localhost/ws', autoStartMic: false });
    const ws2 = MockWebSocket.instances[1];
    ws2.open();

    el.sock.connect({ url: 'ws://localhost/ws2' });
    const ws3 = MockWebSocket.instances[2];
    ws3.open();

    ws2.emitJson({ type: 'interaction_status', status: 'IN_PROGRESS' });
    ws2.emitJson({
      type: 'session_resumption_update',
      newHandle: 'lit-handle-1',
      resumable: true,
    });
    ws3.emitJson({ type: 'interaction_status', status: 'IDLE' });
    await el.updateComplete;

    expect(el.shadowRoot?.querySelector('#ix')?.textContent).toBe(
      'IN_PROGRESS',
    );
    expect(el.shadowRoot?.querySelector('#rh')?.textContent).toBe(
      'lit-handle-1',
    );
    expect(el.shadowRoot?.querySelector('#resumable')?.textContent).toBe(
      'true',
    );
    expect(el.shadowRoot?.querySelector('#sock-ix')?.textContent).toBe('IDLE');

    expect(el.live.updateContext({ systemInstruction: 'Lit update' })).toBe(
      true,
    );
    expect(el.sock.updateContext({ tools: [] })).toBe(true);
    expect(JSON.parse(ws2.sent[0])).toEqual({});
    expect(JSON.parse(ws2.sent[1])).toEqual({
      type: 'context_update',
      systemInstruction: 'Lit update',
    });
    expect(JSON.parse(ws3.sent[0])).toEqual({
      type: 'context_update',
      tools: [],
    });

    el.remove();
  });

  it('merges turnCoverage and mediaResolution into setup payload and wires hybrid VAD audio_stream_end', async () => {
    installMockWebSocket();

    const session = new LiveSession({ mode: 'audio', chimePreset: 'off' });
    const turnCoverage: TurnCoverage = 'TURN_INCLUDES_ALL_INPUT';
    const mediaResolution: MediaResolution = 'MEDIA_RESOLUTION_HIGH';

    await session.connect({
      url: 'ws://localhost/ws/live',
      autoStartMic: false,
      turnCoverage,
      mediaResolution,
    });

    const ws = MockWebSocket.instances[0];
    ws.open();
    expect(JSON.parse(ws.sent[0])).toEqual({
      turnCoverage: 'TURN_INCLUDES_ALL_INPUT',
      mediaResolution: 'MEDIA_RESOLUTION_HIGH',
    });

    // sendAudioStreamEnd gates on upstreamReady before first server frame.
    expect(session.sendAudioStreamEnd()).toBe(false);
    expect(ws.sent.length).toBe(1);

    ws.emitJson({
      type: 'session_info',
      mode: 'audio',
      model: 'gemini-4-live',
    });

    // Simulate actively recording mic -> soft-mute flushes once; subsequent stop does not double-fire.
    session.mic.isRecording = true;
    session.mic.setSoftMuted(true);
    expect(ws.sent.length).toBe(2);
    expect(JSON.parse(ws.sent[1])).toEqual({ type: 'audio_stream_end' });

    session.mic.stop();
    expect(ws.sent.length).toBe(2);

    // Unmuted recording stop flushes once.
    session.mic.isSoftMuted = false;
    session.mic.isRecording = true;
    session.stopMic();
    expect(ws.sent.length).toBe(3);
    expect(JSON.parse(ws.sent[2])).toEqual({ type: 'audio_stream_end' });

    // Terminate skips audio_stream_end even if mic is actively recording.
    session.mic.isRecording = true;
    session.terminate();
    const sentAfterTerminate = ws.sent.slice(3).map((s) => JSON.parse(s));
    expect(sentAfterTerminate).toEqual([
      { type: 'control', action: 'terminate' },
    ]);
    expect(session.sendAudioStreamEnd()).toBe(false);

    // Standalone PcmMic stop({ emitAudioStreamEnd: false }) suppresses callback.
    let endCount = 0;
    const standaloneMic = new PcmMic({
      onAudioStreamEnd: () => {
        endCount++;
      },
    });
    standaloneMic.isRecording = true;
    standaloneMic.stop({ emitAudioStreamEnd: false });
    expect(endCount).toBe(0);
    standaloneMic.isRecording = true;
    standaloneMic.stop();
    expect(endCount).toBe(1);
  });
});
