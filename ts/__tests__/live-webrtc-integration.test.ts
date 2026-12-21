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
  DUPLEX_MODEL,
  LiveSession,
  LiveSocketTransport,
  LiveWebRTCTransport,
  VisualHudChannel,
  WebmcpToolHost,
  type LiveWebRTCTransportOptions,
  type WebRTCUsageStats,
} from '../index.js';
import { LiveSessionController } from '../lit/index.js';

// ---- Test Fakes ------------------------------------------------------------

class FakeDC extends EventTarget {
  binaryType = 'blob';
  readyState: RTCDataChannelState = 'open';
  bufferedAmount = 0;
  sent: string[] = [];
  readonly label: string;
  readonly id: number;

  constructor(label: string, id: number) {
    super();
    this.label = label;
    this.id = id;
  }

  send(data: string): void {
    this.sent.push(data);
  }

  close(): void {
    this.readyState = 'closed';
  }

  emit(data: unknown): void {
    this.dispatchEvent(new MessageEvent('message', { data }));
  }

  get events(): Record<string, unknown>[] {
    return this.sent.map((s) => JSON.parse(s) as Record<string, unknown>);
  }
}

interface FakeSender {
  track: MediaStreamTrack | null;
  replaceTrack: ReturnType<typeof vi.fn>;
}

class FakePC extends EventTarget {
  static instances: FakePC[] = [];
  iceGatheringState = 'complete';
  connectionState = 'connected';
  localDescription: { type: string; sdp: string } | null = null;
  remoteDescription: { type: string; sdp: string } | null = null;
  sctp = { maxMessageSize: 65536 };
  clientDC: FakeDC | null = null;
  serverDC: FakeDC | null = null;
  addedTracks: MediaStreamTrack[] = [];
  transceivers: { kind: string; init: unknown; sender: FakeSender }[] = [];
  closed = false;

  constructor() {
    super();
    FakePC.instances.push(this);
  }

  createDataChannel(label: string): FakeDC {
    this.clientDC = new FakeDC(label, 0);
    return this.clientDC;
  }

  addTrack(track: MediaStreamTrack): object {
    this.addedTracks.push(track);
    return {};
  }

  addTransceiver(kind: string, init: unknown): { sender: FakeSender } {
    const sender: FakeSender = {
      track: null,
      replaceTrack: vi.fn(async (t: MediaStreamTrack | null) => {
        sender.track = t;
      }),
    };
    this.transceivers.push({ kind, init, sender });
    return { sender };
  }

  async createOffer(): Promise<{ type: string; sdp: string }> {
    return { type: 'offer', sdp: 'v=0\r\no=livebridge-offer\r\n' };
  }

  async setLocalDescription(d: { type: string; sdp: string }): Promise<void> {
    this.localDescription = d;
  }

  async setRemoteDescription(d: { type: string; sdp: string }): Promise<void> {
    this.remoteDescription = d;
  }

  close(): void {
    this.closed = true;
  }

  openServerChannel(): FakeDC {
    const dc = new FakeDC('events', 1);
    this.serverDC = dc;
    const ev = new Event('datachannel') as Event & { channel: FakeDC };
    ev.channel = dc;
    this.dispatchEvent(ev);
    return dc;
  }

  emitAudioTrack(track: MediaStreamTrack): void {
    const ev = new Event('track') as Event & {
      track: MediaStreamTrack;
      streams: MediaStream[];
    };
    ev.track = track;
    ev.streams = [new MediaStream([track])];
    this.dispatchEvent(ev);
  }
}

class FakeWebSocket extends EventTarget {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;
  static instances: FakeWebSocket[] = [];

  readyState = FakeWebSocket.OPEN;
  binaryType: BinaryType = 'arraybuffer';
  sent: Array<string | ArrayBuffer> = [];
  readonly url: string;
  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onclose: ((ev: CloseEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;

  constructor(url: string | URL) {
    super();
    this.url = String(url);
    FakeWebSocket.instances.push(this);
    queueMicrotask(() => {
      this.onopen?.(new Event('open'));
    });
  }

  send(data: string | ArrayBuffer): void {
    this.sent.push(data);
  }

  close(): void {
    if (this.readyState === FakeWebSocket.CLOSED) return;
    this.readyState = FakeWebSocket.CLOSED;
    this.onclose?.(new CloseEvent('close'));
  }
}

const enc = new TextEncoder();
const toBuf = (obj: unknown): ArrayBuffer =>
  enc.encode(JSON.stringify(obj)).buffer as ArrayBuffer;

const ANSWER_SDP =
  'v=0\r\na=candidate: 1 udp 2113937151 10.0.0.1 5000 typ host\r\n';

const tick = (ms = 10) => new Promise((r) => setTimeout(r, ms));

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

interface MockWebRTCEnv {
  webrtcOptions: LiveWebRTCTransportOptions;
  fetchCalls: Array<{
    url: string;
    method: string;
    headers: Record<string, string>;
    body: Record<string, unknown> | null;
  }>;
  audioEl: HTMLAudioElement;
  pc: () => FakePC;
  micTrack: () => MediaStreamTrack;
  gum: ReturnType<typeof vi.fn>;
}

function makeWebRTCEnv(
  brokerOverrides: Record<string, unknown> = {},
  extraOptions: Partial<LiveWebRTCTransportOptions> = {},
): MockWebRTCEnv {
  FakePC.instances = [];
  const fetchCalls: MockWebRTCEnv['fetchCalls'] = [];
  let micTrack: MediaStreamTrack | null = null;

  const audioEl = document.createElement('audio');
  audioEl.play = vi.fn(async () => {});

  const gum = vi.fn(async () => {
    const ctx = new AudioContext();
    const dest = ctx.createMediaStreamDestination();
    micTrack = dest.stream.getAudioTracks()[0];
    return dest.stream;
  });

  const broker = {
    interactionId: 'int-duplex-42',
    model: DUPLEX_MODEL,
    answerSdp: ANSWER_SDP,
    sessionToken: 'hmac-session-tok-1',
    expiresAt: '2026-12-17T04:00:00Z',
    serverTools: ['lookup_ticket'],
    toolEndpoint: '/api/live/duplex/tools',
    reconnectEndpoint: '/api/live/duplex/reconnect',
    closeEndpoint: '/api/live/duplex',
    ...brokerOverrides,
  };

  const fetchMock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = (init?.method ?? 'GET').toUpperCase();
      const headers: Record<string, string> = {};
      if (init?.headers && !(init.headers instanceof Headers)) {
        Object.assign(headers, init.headers as Record<string, string>);
      }
      let parsedBody: Record<string, unknown> | null = null;
      if (typeof init?.body === 'string' && init.body.length > 0) {
        parsedBody = JSON.parse(init.body) as Record<string, unknown>;
      }
      fetchCalls.push({ url, method, headers, body: parsedBody });

      if (url.endsWith('/tools') && method === 'POST') {
        return jsonResponse({
          callId: parsedBody?.callId ?? '',
          name: parsedBody?.name ?? '',
          isError: false,
          result: { status: 'open', ticket: parsedBody?.args },
        });
      }
      if (method === 'DELETE') {
        return jsonResponse({ revoked: true });
      }
      return jsonResponse(broker);
    },
  );

  return {
    webrtcOptions: {
      audioElement: audioEl,
      createPeerConnection: () => new FakePC() as unknown as RTCPeerConnection,
      getUserMedia:
        gum as unknown as LiveWebRTCTransportOptions['getUserMedia'],
      fetch: fetchMock as unknown as typeof fetch,
      rmsIntervalMs: 10,
      ...extraOptions,
    },
    fetchCalls,
    audioEl,
    pc: () => FakePC.instances[FakePC.instances.length - 1],
    micTrack: () => micTrack!,
    gum,
  };
}

// ---- Integration Tests -----------------------------------------------------

describe('LiveSession WebRTC integration', () => {
  it('sends CreateSessionRequest with duplex fields + advertised page tools, relays WebMCP & server tools, and drives captions/usage/HUD/media', async () => {
    const env = makeWebRTCEnv();

    const pageExec = vi.fn(async (args: Record<string, unknown>) => ({
      result: { highlighted: args.panel, ok: true },
    }));
    const toolHost = new WebmcpToolHost((signal) => ({ signal }), null);
    await toolHost.register([
      {
        name: 'highlight_panel',
        description: 'Highlight a UI panel',
        inputSchema: {
          type: 'object',
          properties: { panel: { type: 'string' } },
          required: ['panel'],
        },
        execute: pageExec,
      },
    ]);

    const rmsValues: number[] = [];
    const rmsEvents: number[] = [];
    const usageUpdates: WebRTCUsageStats[] = [];
    const usageEvents: WebRTCUsageStats[] = [];
    const stepEvents: Record<string, unknown>[] = [];
    let changeCount = 0;

    const session = new LiveSession({
      toolHost,
      onRmsLevel: (rms) => rmsValues.push(rms),
      onStateChange: () => {
        changeCount++;
      },
    });
    session.addEventListener('rms', (ev) => {
      rmsEvents.push((ev as CustomEvent<number>).detail);
    });
    session.addEventListener('usage', (ev) => {
      usageEvents.push((ev as CustomEvent<WebRTCUsageStats>).detail);
    });
    session.addEventListener('step', (ev) => {
      stepEvents.push((ev as CustomEvent<Record<string, unknown>>).detail);
    });

    await session.connect({
      transport: 'webrtc',
      endpoint: '/api/live/duplex',
      headers: { Authorization: 'Bearer app-session-jwt' },
      initialPayload: {
        systemInstruction: 'Be concise.',
        voiceName: 'Puck',
      },
      duplex: {
        backchannel: 'HIGH',
        interruption: 'LOW',
        silentSeedInput: 'Customer tier: Enterprise',
        enableVisualHud: true,
        greetFirst: false,
        standbyIdleTimeoutSeconds: 120,
      },
      advertisePageTools: true,
      webrtc: env.webrtcOptions,
      onUsage: (u) => usageUpdates.push(u),
      onStep: (s) => stepEvents.push(s),
    });

    // 1. Exact POST /api/live/duplex payload matching interactions.CreateSessionRequest
    expect(session.transport).toBeInstanceOf(LiveWebRTCTransport);
    expect(session.capabilities).toEqual({
      transport: 'webrtc',
      fullDuplex: true,
      supportsTextInput: false,
      supportsAvatar: false,
      supportsContextUpdate: false,
      supportsVisualHud: true,
    });
    expect(env.fetchCalls).toHaveLength(1);
    const createCall = env.fetchCalls[0];
    expect(createCall.url).toBe('/api/live/duplex');
    expect(createCall.method).toBe('POST');
    expect(createCall.headers.Authorization).toBe('Bearer app-session-jwt');
    expect(createCall.body).toMatchObject({
      systemInstruction: 'Be concise.',
      voiceName: 'Puck',
      backchannel: 'HIGH',
      interruption: 'LOW',
      silentSeedInput: 'Customer tier: Enterprise',
      enableVisualHud: true,
      greetFirst: false,
      standbyIdleTimeoutSeconds: 120,
      offerSdp: 'v=0\r\no=livebridge-offer\r\n',
    });
    const tools = createCall.body?.tools as Array<{ name: string }>;
    expect(Array.isArray(tools)).toBe(true);
    expect(tools.map((t) => t.name)).toEqual(['highlight_panel']);

    // 2. Seamless media parity: PcmMic & PcmPlayer NOT started!
    expect(session.mic.isRecording).toBe(false);
    expect(session.pcmPlayer.context).toBeNull();
    expect(session.isConnected).toBe(true);
    expect(session.isRecording).toBe(true);
    expect(env.micTrack().enabled).toBe(true);

    // Toggle mic mutes WebRTC mic track and emits change
    const beforeMicChanges = changeCount;
    await session.toggleMic();
    expect(session.isRecording).toBe(false);
    expect(env.micTrack().enabled).toBe(false);
    expect(session.mic.isRecording).toBe(false);
    expect(changeCount).toBeGreaterThan(beforeMicChanges);

    await session.startMic();
    expect(session.isRecording).toBe(true);
    expect(env.micTrack().enabled).toBe(true);

    session.stopMic();
    expect(session.isRecording).toBe(false);
    expect(env.micTrack().enabled).toBe(false);

    await session.startMic();
    expect(session.isRecording).toBe(true);

    // Remote audio mute parity
    const remoteCtx = new AudioContext();
    const remoteTrack = remoteCtx
      .createMediaStreamDestination()
      .stream.getAudioTracks()[0];
    env.pc().emitAudioTrack(remoteTrack);
    expect(session.isMuted).toBe(false);
    session.setMuted(true);
    expect(session.isMuted).toBe(true);
    expect(env.audioEl.muted).toBe(true);
    session.toggleMute();
    expect(session.isMuted).toBe(false);
    expect(env.audioEl.muted).toBe(false);

    // Wait briefly for WebRTC RMS metering to fire through LiveSession
    await tick(35);
    expect(rmsValues.length).toBeGreaterThan(0);
    expect(rmsEvents.length).toBeGreaterThan(0);

    // 3. Server DataChannel events: WebMCP page tool + Go HMAC server tool relay
    const serverDC = env.pc().openServerChannel();
    const clientDC = env.pc().clientDC!;

    // 3a. Browser-registered WebMCP page tool
    serverDC.emit(
      toBuf({
        event_type: 'function_call',
        call_id: 'call-page-1',
        name: 'highlight_panel',
        arguments: { panel: 'billing' },
      }),
    );
    await tick(20);
    expect(pageExec).toHaveBeenCalledTimes(1);
    expect(clientDC.events).toContainEqual({
      event_type: 'function_result',
      call_id: 'call-page-1',
      name: 'highlight_panel',
      result: { highlighted: 'billing', ok: true },
    });

    // 3b. Go server tool relay via POST /api/live/duplex/tools
    serverDC.emit(
      toBuf({
        event_type: 'function_call',
        call_id: 'call-srv-1',
        name: 'lookup_ticket',
        arguments: { ticketId: 'INC-99' },
      }),
    );
    await tick(25);
    const toolPost = env.fetchCalls.find((c) => c.url.endsWith('/tools'));
    expect(toolPost).toBeDefined();
    expect(toolPost?.headers['X-Livebridge-Session']).toBe(
      'hmac-session-tok-1',
    );
    expect(toolPost?.headers.Authorization).toBe('Bearer app-session-jwt');
    expect(toolPost?.body).toEqual({
      interactionId: 'int-duplex-42',
      callId: 'call-srv-1',
      name: 'lookup_ticket',
      args: { ticketId: 'INC-99' },
    });
    expect(clientDC.events).toContainEqual({
      event_type: 'function_result',
      call_id: 'call-srv-1',
      name: 'lookup_ticket',
      result: { status: 'open', ticket: { ticketId: 'INC-99' } },
    });

    // 4. Rolling captions & transcript
    serverDC.emit(
      toBuf({
        events: [
          {
            event_type: 'output.transcript.start',
            transcript_id: 'm1',
            source: 'model',
          },
          {
            event_type: 'output.transcript.delta',
            transcript_id: 'm1',
            source: 'model',
            transcription_type: 'final',
            text: 'Checking ticket INC-99 now.',
          },
          {
            event_type: 'output.transcript.stop',
            transcript_id: 'm1',
            source: 'model',
          },
        ],
      }),
    );
    await tick(15);
    expect(session.rollingCaptions).not.toBeNull();
    expect(session.rollingCaptions?.rows).toHaveLength(1);
    expect(session.rollingCaptions?.rows[0].text).toBe(
      'Checking ticket INC-99 now.',
    );
    expect(session.transcript.some((e) => e.type === 'assistant')).toBe(true);

    // 5. Usage stats & step events
    serverDC.emit(
      toBuf({
        event_type: 'usage',
        usage: {
          total_audio_seconds: 12.5,
          total_audio_video_seconds: 3.0,
          total_input_tokens: 400,
          total_output_tokens: 150,
          total_thought_tokens: 25,
          total_google_searches: 1,
        },
      }),
    );
    serverDC.emit(
      toBuf({
        event_type: 'step.delta',
        step_id: 's1',
        kind: 'tool',
      }),
    );
    await tick(15);
    expect(session.usage).toEqual({
      audioSeconds: 12.5,
      audioVideoSeconds: 3.0,
      inputTokens: 400,
      outputTokens: 150,
      thoughtTokens: 25,
      googleSearches: 1,
      legs: 1,
    });
    expect(usageUpdates).toHaveLength(1);
    expect(usageEvents).toHaveLength(1);
    expect(usageEvents[0]).toEqual(session.usage);
    // Both onStep callback and 'step' CustomEvent fired
    expect(stepEvents).toHaveLength(2);
    expect(stepEvents[0]).toMatchObject({
      event_type: 'step.delta',
      step_id: 's1',
    });

    // 6. Visual HUD channel burst over DataChannel
    const hud = session.createHudChannel({ intervalMs: 5 });
    expect(hud).toBeInstanceOf(VisualHudChannel);
    const sentFrames = await hud!.sendBurst(
      { text: 'SLA breach in 5m', urgent: true },
      { frames: 3, intervalMs: 5 },
    );
    expect(sentFrames).toBe(3);
    const hudEvents = clientDC.events.filter(
      (e) => e.event_type === 'input.video.append' && e.stream_id === 'hud',
    );
    expect(hudEvents).toHaveLength(3);
    expect(hudEvents[0].mime_type).toBe('image/jpeg');
    expect(String(hudEvents[0].data).startsWith('/9j/')).toBe(true);

    // 7. Native VP8 setVideoTrack + replaceTrack(null)
    const videoStop = vi.fn();
    const fakeVideoTrack = {
      kind: 'video',
      stop: videoStop,
    } as unknown as MediaStreamTrack;
    await session.setVideoTrack(fakeVideoTrack);
    const videoTr = env.pc().transceivers.find((t) => t.kind === 'video');
    expect(videoTr?.sender.replaceTrack).toHaveBeenCalledWith(fakeVideoTrack);
    await session.setVideoTrack(null);
    expect(videoTr?.sender.replaceTrack).toHaveBeenLastCalledWith(null);
    expect(videoStop).toHaveBeenCalledTimes(1);

    session.disconnect();
    await remoteCtx.close();
  });

  it('defaults WebRTC endpoint to /api/live/duplex, supports transport: auto, and switches cleanly back to WebSocket', async () => {
    const origWS = globalThis.WebSocket;
    FakeWebSocket.instances = [];
    (globalThis as unknown as { WebSocket: typeof FakeWebSocket }).WebSocket =
      FakeWebSocket;

    try {
      const env1 = makeWebRTCEnv();
      const session = new LiveSession();
      const originalSocket = session.socket;

      // Default endpoint when transport: 'webrtc'
      await session.connect({
        transport: 'webrtc',
        autoStartMic: false,
        webrtc: env1.webrtcOptions,
      });
      expect(env1.fetchCalls[0].url).toBe('/api/live/duplex');
      // autoStartMic: false starts muted on WebRTC
      expect(session.isRecording).toBe(false);
      expect(env1.micTrack().enabled).toBe(false);
      await session.startMic();
      expect(session.isRecording).toBe(true);
      expect(env1.micTrack().enabled).toBe(true);

      const firstPc = env1.pc();

      // Switch cleanly back to WebSocket: cleans up WebRTC and restores session.socket
      await session.connect({
        transport: 'websocket',
        endpoint: '/ws/live',
        autoStartMic: false,
      });
      expect(firstPc.closed).toBe(true);
      expect(env1.fetchCalls.some((c) => c.method === 'DELETE')).toBe(true);
      expect(session.transport).toBeInstanceOf(LiveSocketTransport);
      expect((session.transport as LiveSocketTransport).client).toBe(
        originalSocket,
      );
      expect(session.socket).toBe(originalSocket);
      expect(session.capabilities.transport).toBe('websocket');
      expect(session.rollingCaptions).toBeNull();
      expect(session.usage).toBeNull();
      expect(session.createHudChannel()).toBeNull();
      expect(FakeWebSocket.instances).toHaveLength(1);
      expect(FakeWebSocket.instances[0].url).toContain('/ws/live');

      // 'auto' selects WebRTC for /api/* endpoint
      const envAutoApi = makeWebRTCEnv();
      await session.connect({
        transport: 'auto',
        endpoint: '/api/custom/duplex',
        webrtc: envAutoApi.webrtcOptions,
      });
      expect(session.transport).toBeInstanceOf(LiveWebRTCTransport);
      expect(envAutoApi.fetchCalls[0].url).toBe('/api/custom/duplex');

      // 'auto' selects WebSocket for /ws/live without duplex or duplex model
      await session.connect({
        transport: 'auto',
        endpoint: '/ws/live',
        autoStartMic: false,
      });
      expect(session.transport).toBeInstanceOf(LiveSocketTransport);
      expect(session.capabilities.transport).toBe('websocket');

      // 'auto' selects WebRTC when initialPayload.liveModel === 'gemini-live-duplex-1'
      const envAutoModel = makeWebRTCEnv();
      await session.connect({
        transport: 'auto',
        initialPayload: { liveModel: DUPLEX_MODEL },
        webrtc: envAutoModel.webrtcOptions,
      });
      expect(session.transport).toBeInstanceOf(LiveWebRTCTransport);
      expect(envAutoModel.fetchCalls[0].url).toBe('/api/live/duplex');

      // 'auto' selects WebRTC when duplex option is provided
      const envAutoDuplex = makeWebRTCEnv();
      await session.connect({
        transport: 'auto',
        duplex: { backchannel: 'LOW' },
        webrtc: envAutoDuplex.webrtcOptions,
      });
      expect(session.transport).toBeInstanceOf(LiveWebRTCTransport);
      expect(envAutoDuplex.fetchCalls[0].body?.backchannel).toBe('LOW');

      session.disconnect();
    } finally {
      globalThis.WebSocket = origWS;
    }
  });

  it('wires WebRTC rollingCaptions, usage, HUD, setVideoTrack, and reactive updates through Lit LiveSessionController', async () => {
    const env = makeWebRTCEnv();
    const requestUpdateSpy = vi.fn();

    class DuplexHost extends LitElement {
      readonly live: LiveSessionController;

      constructor() {
        super();
        this.live = new LiveSessionController(this);
      }

      override requestUpdate(
        name?: PropertyKey,
        oldValue?: unknown,
        options?: unknown,
      ): void {
        requestUpdateSpy();
        super.requestUpdate(name, oldValue, options as undefined);
      }

      protected override render() {
        return html`<span>${this.live.status}</span>`;
      }
    }

    const tag = 'test-live-duplex-controller-host';
    if (!customElements.get(tag)) {
      customElements.define(tag, DuplexHost);
    }
    const el = document.createElement(tag) as DuplexHost;
    document.body.appendChild(el);

    try {
      expect(el.live.rollingCaptions).toBeNull();
      expect(el.live.usage).toBeNull();
      expect(el.live.createHudChannel()).toBeNull();

      await el.live.connect({
        transport: 'webrtc',
        duplex: { backchannel: 'HIGH', enableVisualHud: true },
        webrtc: env.webrtcOptions,
      });

      expect(el.live.capabilities.transport).toBe('webrtc');
      expect(el.live.capabilities.fullDuplex).toBe(true);
      expect(el.live.isRecording).toBe(true);
      expect(el.live.rollingCaptions).not.toBeNull();
      expect(el.live.usage?.legs).toBe(1);

      const updatesBeforeUsage = requestUpdateSpy.mock.calls.length;
      const serverDC = env.pc().openServerChannel();
      serverDC.emit(
        toBuf({
          event_type: 'usage',
          usage: { total_audio_seconds: 5, total_output_tokens: 42 },
        }),
      );
      await tick(15);
      expect(el.live.usage?.audioSeconds).toBe(5);
      expect(el.live.usage?.outputTokens).toBe(42);
      expect(requestUpdateSpy.mock.calls.length).toBeGreaterThan(
        updatesBeforeUsage,
      );

      // HUD channel via controller
      const hud = el.live.createHudChannel({ intervalMs: 5 });
      expect(hud).toBeInstanceOf(VisualHudChannel);
      expect(hud!.sendOnce({ text: 'Controller HUD cue' })).toBe(true);

      // setVideoTrack via controller
      const videoStop = vi.fn();
      const fakeTrack = {
        kind: 'video',
        stop: videoStop,
      } as unknown as MediaStreamTrack;
      await el.live.setVideoTrack(fakeTrack);
      await el.live.setVideoTrack(null);
      expect(videoStop).toHaveBeenCalledTimes(1);

      // Removing host from DOM triggers hostDisconnected -> disconnect()
      el.remove();
      expect(el.live.isConnected).toBe(false);
    } finally {
      el.remove();
    }
  });
});
