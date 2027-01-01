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

import { describe, expect, it, vi } from 'vitest';
import {
  DUPLEX_MODEL,
  LiveWebRTCTransport,
  type LiveWebRTCConnectOptions,
  type LiveWebRTCTransportOptions,
} from '../live-webrtc.js';
import { VisualHudChannel, type HudCue } from '../visual-hud.js';

// ---- Fakes -----------------------------------------------------------------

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
  connectionState = 'new';
  localDescription: { type: string; sdp: string } | null = null;
  remoteDescription: { type: string; sdp: string } | null = null;
  sctp = { maxMessageSize: 65536 };
  clientDC: FakeDC | null = null;
  serverDC: FakeDC | null = null;
  addedTracks: MediaStreamTrack[] = [];
  transceivers: {
    kind: string;
    init: unknown;
    sender: FakeSender;
  }[] = [];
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
    return { type: 'offer', sdp: 'v=0\r\no=offer\r\n' };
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
  /** Simulates the server-initiated "events" DataChannel (id=1). */
  openServerChannel(): FakeDC {
    const dc = new FakeDC('events', 1);
    this.serverDC = dc;
    const ev = new Event('datachannel') as Event & { channel: FakeDC };
    ev.channel = dc;
    this.dispatchEvent(ev);
    return dc;
  }
  emitTrack(track: MediaStreamTrack): void {
    const ev = new Event('track') as Event & {
      track: MediaStreamTrack;
      streams: MediaStream[];
    };
    ev.track = track;
    ev.streams = [new MediaStream([track])];
    this.dispatchEvent(ev);
  }
}

const enc = new TextEncoder();
const toBuf = (obj: unknown): ArrayBuffer =>
  enc.encode(JSON.stringify(obj)).buffer as ArrayBuffer;

const ANSWER_SDP =
  'v=0\r\na=candidate: 1 udp 2113937151 10.0.0.1 5000 typ host\r\n' +
  'a=candidate: 1 ssltcp 1 10.0.0.1 443 typ host\r\n';

interface Harness {
  t: LiveWebRTCTransport;
  fetchMock: ReturnType<typeof vi.fn>;
  gum: ReturnType<typeof vi.fn>;
  micTrack: () => MediaStreamTrack;
  pc: () => FakePC;
  warnings: string[];
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeHarness(
  broker: Record<string, unknown>,
  extra: Partial<LiveWebRTCTransportOptions> = {},
  routes: Record<string, (init: RequestInit) => Response> = {},
): Harness {
  FakePC.instances = [];
  const warnings: string[] = [];
  let mic: MediaStreamTrack | null = null;
  const gum = vi.fn(async () => {
    const ctx = new AudioContext();
    const dest = ctx.createMediaStreamDestination();
    mic = dest.stream.getAudioTracks()[0];
    return dest.stream;
  });
  const fetchMock = vi.fn(
    async (url: RequestInfo | URL, init?: RequestInit) => {
      const u = String(url);
      for (const [prefix, handler] of Object.entries(routes)) {
        if (u.startsWith(prefix)) return handler(init ?? {});
      }
      if (u.startsWith('/api/live/duplex/reconnect')) {
        return jsonResponse({ answerSdp: ANSWER_SDP, sessionToken: 'tok-2' });
      }
      if (u.includes(':webrtc')) {
        return jsonResponse({ answer_sdp: ANSWER_SDP });
      }
      if (init?.method === 'DELETE') return new Response(null, { status: 204 });
      return jsonResponse(broker);
    },
  );
  const t = new LiveWebRTCTransport({
    createPeerConnection: () => new FakePC() as unknown as RTCPeerConnection,
    getUserMedia: gum as unknown as LiveWebRTCTransportOptions['getUserMedia'],
    fetch: fetchMock as unknown as typeof fetch,
    rmsIntervalMs: 10,
    ...extra,
  });
  return {
    t,
    fetchMock,
    gum,
    micTrack: () => mic!,
    pc: () => FakePC.instances[FakePC.instances.length - 1],
    warnings,
  };
}

const PROXIED = {
  interactionId: 'int-1',
  model: DUPLEX_MODEL,
  answerSdp: ANSWER_SDP,
  sessionToken: 'tok-1',
  toolEndpoint: '/api/live/duplex/tools',
  reconnectEndpoint: '/api/live/duplex/reconnect',
  closeEndpoint: '/api/live/duplex/close',
  serverTools: ['lookup'],
};

async function connect(
  h: Harness,
  opts: Partial<LiveWebRTCConnectOptions> = {},
): Promise<void> {
  await h.t.connect({
    endpoint: '/api/live/duplex',
    initialPayload: { systemInstruction: 'be brief' },
    onWarning: (m) => h.warnings.push(m),
    ...opts,
  });
}

const tick = (ms = 0) => new Promise((r) => setTimeout(r, ms));

// ---- VisualHudChannel ------------------------------------------------------

describe('VisualHudChannel', () => {
  const cue: HudCue = { text: 'Door is open', detail: 'Front entrance' };

  it('sends a burst of frames on the hud stream', async () => {
    const frames: [string, string][] = [];
    const hud = new VisualHudChannel(
      (b64, id) => {
        frames.push([b64, id]);
        return true;
      },
      { intervalMs: 5 },
    );
    const sent = await hud.sendBurst(cue, { frames: 3, intervalMs: 5 });
    expect(sent).toBe(3);
    expect(frames).toHaveLength(3);
    expect(frames.every(([, id]) => id === 'hud')).toBe(true);
    expect(frames[0][0].startsWith('/9j/')).toBe(true);
  });

  it('cancels an in-flight burst when stopped', async () => {
    const sender = vi.fn(() => true);
    const hud = new VisualHudChannel(sender);
    const pending = hud.sendBurst(cue, { frames: 3, intervalMs: 10_000 });
    await tick(5);
    hud.stop();
    expect(await pending).toBe(1);
    expect(sender).toHaveBeenCalledTimes(1);
  });

  it('renders urgent cues red and normal cues dark', () => {
    const hud = new VisualHudChannel(() => true);
    const sample = (c: HudCue) => {
      const canvas = hud.renderCanvas(c);
      expect([canvas.width, canvas.height]).toEqual([640, 360]);
      return canvas.getContext('2d')!.getImageData(24, 180, 1, 1).data;
    };
    const urgent = sample({ text: 'Smoke detected', urgent: true });
    expect(urgent[0]).toBeGreaterThan(150);
    expect(urgent[1]).toBeLessThan(40);
    const alertKind = sample({ text: 'Smoke detected', kind: 'alert' });
    expect(alertKind[0]).toBeGreaterThan(150);
    const normal = sample(cue);
    expect(normal[0]).toBeLessThan(40);
    expect(normal[2]).toBeGreaterThan(normal[0]);
  });

  it('stays under the byte ceiling and steps quality down', () => {
    const hud = new VisualHudChannel(() => true);
    expect(hud.renderJpeg(cue)).not.toBeNull();
    expect(hud.lastBytes).toBeLessThan(46_000);
    expect(hud.lastQuality).toBe(0.72);

    const q72 = new VisualHudChannel(() => true, { jpegQualities: [0.72] });
    q72.renderJpeg(cue);
    const stepped = new VisualHudChannel(() => true, {
      maxBytes: q72.lastBytes - 1,
    });
    expect(stepped.renderJpeg(cue)).not.toBeNull();
    expect(stepped.lastQuality).toBe(0.5);
    expect(stepped.lastBytes).toBeLessThan(q72.lastBytes);
  });

  it('drops and warns when no setting fits the ceiling', () => {
    const sender = vi.fn(() => true);
    const onWarning = vi.fn();
    const hud = new VisualHudChannel(sender, { maxBytes: 50, onWarning });
    expect(hud.sendOnce(cue)).toBe(false);
    expect(sender).not.toHaveBeenCalled();
    expect(onWarning).toHaveBeenCalledOnce();
  });

  it('streams continuously until stopped', async () => {
    const sender = vi.fn(() => true);
    const hud = new VisualHudChannel(sender, { intervalMs: 15 });
    hud.start(cue);
    expect(hud.isActive).toBe(true);
    expect(sender).toHaveBeenCalledTimes(1);
    await tick(80);
    expect(sender.mock.calls.length).toBeGreaterThanOrEqual(3);
    hud.stop();
    expect(hud.isActive).toBe(false);
    const n = sender.mock.calls.length;
    await tick(50);
    expect(sender).toHaveBeenCalledTimes(n);
  });
});

// ---- LiveWebRTCTransport ---------------------------------------------------

describe('LiveWebRTCTransport handshake', () => {
  it('uses the server-proxied SDP mode with a normalized answer', async () => {
    const h = makeHarness(PROXIED);
    await connect(h);

    const [url, init] = h.fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/live/duplex');
    expect(init.method).toBe('POST');
    const body = JSON.parse(init.body as string);
    expect(body.offerSdp).toContain('o=offer');
    expect(body.systemInstruction).toBe('be brief');

    const pc = h.pc();
    expect(pc.remoteDescription?.type).toBe('answer');
    expect(pc.remoteDescription?.sdp).not.toContain('ssltcp');
    expect(pc.remoteDescription?.sdp).toMatch(/a=candidate:f\d+ 1 udp/);

    expect(h.t.sessionModel).toBe(DUPLEX_MODEL);
    expect(h.t.interactionId).toBe('int-1');
    expect(h.t.isConnected).toBe(true);
    expect(h.t.status).toBe('Connected');
    expect(h.t.capabilities).toEqual({
      transport: 'webrtc',
      fullDuplex: true,
      supportsTextInput: false,
      supportsAvatar: false,
      supportsContextUpdate: false,
      supportsVisualHud: true,
    });
    expect(pc.transceivers.map((t) => [t.kind, t.init])).toEqual([
      ['video', { direction: 'sendonly' }],
    ]);
    h.t.disconnect();
  });

  it('captures the mic with AEC/NS/AGC and attaches the track', async () => {
    const h = makeHarness(PROXIED);
    await connect(h);
    expect(h.gum).toHaveBeenCalledWith({
      audio: {
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
      },
    });
    expect(h.pc().addedTracks).toEqual([h.micTrack()]);
    h.t.disconnect();
  });

  it('supports direct-token mode against webrtcUrl', async () => {
    const h = makeHarness({
      interactionId: 'int-2',
      model: 'gemini-live-1',
      authToken: 'auth-xyz',
      webrtcUrl: 'https://example.test/v1beta/interactions/int-2:webrtc',
    });
    await connect(h);

    const [url, init] = h.fetchMock.mock.calls[1] as [string, RequestInit];
    expect(url).toContain(
      'https://example.test/v1beta/interactions/int-2:webrtc',
    );
    expect(init.method).toBe('POST');
    expect((init.headers as Record<string, string>)['Content-Type']).toBe(
      'application/json',
    );
    expect(Object.keys(JSON.parse(init.body as string))).toEqual(['offer_sdp']);
    expect(h.pc().remoteDescription?.sdp).not.toContain('ssltcp');
    expect(h.t.capabilities.fullDuplex).toBe(false);
    expect(h.t.capabilities.supportsTextInput).toBe(true);
    h.t.disconnect();
  });

  it('reports a warning and preserves Error connecting on broker failure', async () => {
    const h = makeHarness(
      PROXIED,
      {},
      {
        '/api/live/duplex': () => jsonResponse({ error: 'denied' }, 403),
      },
    );
    const onDisconnected = vi.fn();
    await expect(connect(h, { onDisconnected })).rejects.toThrow('HTTP 403');
    expect(h.warnings.join()).toContain('HTTP 403');
    expect(h.t.status).toBe('Error connecting');
    expect(onDisconnected).toHaveBeenCalledOnce();
    expect(h.pc().closed).toBe(true);
  });

  it('sends static custom headers alongside X-Livebridge-Session on all broker routes', async () => {
    const toolHeaders: Record<string, string>[] = [];
    const h = makeHarness(
      PROXIED,
      {},
      {
        '/api/live/duplex/tools': (init) => {
          toolHeaders.push({ ...(init.headers as Record<string, string>) });
          return jsonResponse({ result: { ok: true } });
        },
      },
    );
    await connect(h, {
      headers: {
        Authorization: 'Bearer app-jwt-static',
        'X-App-Client': 'web',
      },
    });

    // 1. Create session POST
    const createHeaders = (h.fetchMock.mock.calls[0][1] as RequestInit)
      .headers as Record<string, string>;
    expect(createHeaders.Authorization).toBe('Bearer app-jwt-static');
    expect(createHeaders['X-App-Client']).toBe('web');

    // 2. Server tool relay POST
    const server = h.pc().openServerChannel();
    server.emit(
      toBuf({
        event_type: 'function_call',
        call_id: 'c-hdr-1',
        name: 'lookup',
        arguments: {},
      }),
    );
    await vi.waitFor(() => expect(toolHeaders).toHaveLength(1));
    expect(toolHeaders[0].Authorization).toBe('Bearer app-jwt-static');
    expect(toolHeaders[0]['X-App-Client']).toBe('web');
    expect(toolHeaders[0]['X-Livebridge-Session']).toBe('tok-1');

    // 3. Warm reconnect POST
    server.emit(toBuf({ event_type: 'interaction.requires_reconnection' }));
    await vi.waitFor(() => expect(h.t.usage.legs).toBe(2));
    const reconCall = h.fetchMock.mock.calls.find(
      (c) => c[0] === '/api/live/duplex/reconnect',
    )!;
    const reconHeaders = (reconCall[1] as RequestInit).headers as Record<
      string,
      string
    >;
    expect(reconHeaders.Authorization).toBe('Bearer app-jwt-static');
    expect(reconHeaders['X-App-Client']).toBe('web');
    expect(reconHeaders['X-Livebridge-Session']).toBe('tok-1');

    // 4. Revoke DELETE (uses refreshed sessionToken tok-2)
    h.t.disconnect();
    const delCall = h.fetchMock.mock.calls.find(
      (c) => (c[1] as RequestInit | undefined)?.method === 'DELETE',
    )!;
    const delHeaders = (delCall[1] as RequestInit).headers as Record<
      string,
      string
    >;
    expect(delHeaders.Authorization).toBe('Bearer app-jwt-static');
    expect(delHeaders['X-App-Client']).toBe('web');
    expect(delHeaders['X-Livebridge-Session']).toBe('tok-2');
  });

  it('invokes an async headers provider on each broker call to refresh credentials', async () => {
    let seq = 0;
    const headersProvider = vi.fn(async () => ({
      Authorization: `Bearer refreshed-jwt-${++seq}`,
    }));
    const toolHeaders: Record<string, string>[] = [];
    const h = makeHarness(
      PROXIED,
      {},
      {
        '/api/live/duplex/tools': (init) => {
          toolHeaders.push({ ...(init.headers as Record<string, string>) });
          return jsonResponse({ result: { ok: true } });
        },
      },
    );
    await connect(h, { headers: headersProvider });

    const createHeaders = (h.fetchMock.mock.calls[0][1] as RequestInit)
      .headers as Record<string, string>;
    expect(createHeaders.Authorization).toBe('Bearer refreshed-jwt-1');

    const server = h.pc().openServerChannel();
    server.emit(
      toBuf({
        event_type: 'function_call',
        call_id: 'c-async-1',
        name: 'lookup',
        arguments: {},
      }),
    );
    await vi.waitFor(() => expect(toolHeaders).toHaveLength(1));
    expect(toolHeaders[0].Authorization).toBe('Bearer refreshed-jwt-2');
    expect(toolHeaders[0]['X-Livebridge-Session']).toBe('tok-1');

    server.emit(toBuf({ event_type: 'interaction.requires_reconnection' }));
    await vi.waitFor(() => expect(h.t.usage.legs).toBe(2));
    const reconCall = h.fetchMock.mock.calls.find(
      (c) => c[0] === '/api/live/duplex/reconnect',
    )!;
    const reconHeaders = (reconCall[1] as RequestInit).headers as Record<
      string,
      string
    >;
    expect(reconHeaders.Authorization).toBe('Bearer refreshed-jwt-3');
    expect(reconHeaders['X-Livebridge-Session']).toBe('tok-1');

    h.t.disconnect();
    await vi.waitFor(() =>
      expect(
        h.fetchMock.mock.calls.some(
          (c) => (c[1] as RequestInit | undefined)?.method === 'DELETE',
        ),
      ).toBe(true),
    );
    const delCall = h.fetchMock.mock.calls.find(
      (c) => (c[1] as RequestInit | undefined)?.method === 'DELETE',
    )!;
    const delHeaders = (delCall[1] as RequestInit).headers as Record<
      string,
      string
    >;
    expect(delHeaders.Authorization).toBe('Bearer refreshed-jwt-4');
    expect(delHeaders['X-Livebridge-Session']).toBe('tok-2');
    expect(headersProvider).toHaveBeenCalledTimes(4);
  });

  it('does not leak custom application headers to external Google URLs in directAnswer()', async () => {
    const h = makeHarness({
      interactionId: 'int-2',
      model: 'gemini-live-1',
      authToken: 'auth-xyz',
      webrtcUrl: 'https://example.test/v1beta/interactions/int-2:webrtc',
    });
    await connect(h, {
      headers: {
        Authorization: 'Bearer secret-app-jwt',
        'X-Internal-Tenant': 'acme',
      },
    });

    // Broker call receives custom headers
    const brokerHeaders = (h.fetchMock.mock.calls[0][1] as RequestInit)
      .headers as Record<string, string>;
    expect(brokerHeaders.Authorization).toBe('Bearer secret-app-jwt');
    expect(brokerHeaders['X-Internal-Tenant']).toBe('acme');

    // Direct Google :webrtc call must NOT receive custom application headers
    const [directUrl, directInit] = h.fetchMock.mock.calls[1] as [
      string,
      RequestInit,
    ];
    expect(directUrl).toContain(
      'https://example.test/v1beta/interactions/int-2:webrtc',
    );
    const directHeaders = directInit.headers as Record<string, string>;
    expect(directHeaders.Authorization).toBeUndefined();
    expect(directHeaders['X-Internal-Tenant']).toBeUndefined();
    expect(directHeaders['Content-Type']).toBe('application/json');
    h.t.disconnect();
  });
});

describe('LiveWebRTCTransport events', () => {
  it('decodes both events DataChannels (binary, Blob, string, batched)', async () => {
    const h = makeHarness(PROXIED);
    const custom: Record<string, unknown>[] = [];
    await connect(h, { onCustomMessage: (m) => custom.push(m) });
    const pc = h.pc();
    const server = pc.openServerChannel();
    expect(server.binaryType).toBe('arraybuffer');
    expect(pc.clientDC!.binaryType).toBe('arraybuffer');

    server.emit(toBuf({ event_type: 'custom.one' }));
    server.emit(
      toBuf({
        events: [{ event_type: 'custom.two' }, { event_type: 'custom.three' }],
      }),
    );
    pc.clientDC!.emit(JSON.stringify({ event_type: 'custom.four' }));
    server.emit(new Blob([JSON.stringify({ event_type: 'custom.five' })]));
    await vi.waitFor(() => expect(custom).toHaveLength(5));
    expect(custom.map((c) => c.event_type)).toEqual([
      'custom.one',
      'custom.two',
      'custom.three',
      'custom.four',
      'custom.five',
    ]);
    h.t.disconnect();
  });

  it('routes concurrent transcripts into the assembler and rolling captions', async () => {
    const h = makeHarness(PROXIED);
    await connect(h);
    const server = h.pc().openServerChannel();
    server.emit(
      toBuf({
        events: [
          {
            event_type: 'output.transcript.start',
            transcript_id: 'u1',
            source: 'user',
          },
          {
            event_type: 'output.transcript.start',
            transcript_id: 'm1',
            source: 'model',
          },
          {
            event_type: 'output.transcript.delta',
            transcript_id: 'u1',
            source: 'user',
            text: 'hello there',
          },
          {
            event_type: 'output.transcript.delta',
            transcript_id: 'm1',
            source: 'model',
            text: 'hi!',
          },
          {
            event_type: 'output.transcript.delta',
            transcript_id: 'u1',
            source: 'user',
            text: ' friend',
            transcription_type: 'interim',
          },
        ],
      }),
    );
    await vi.waitFor(() => expect(h.t.transcript).toHaveLength(2));
    expect(h.t.transcript.map((e) => [e.type, e.text, e.streamId])).toEqual([
      ['user', 'hello there', 'u1'],
      ['assistant', 'hi!', 'm1'],
    ]);
    expect(h.t.transcript[0].interimText).toBe(' friend');
    const rows = h.t.rollingCaptions.rows;
    expect(rows.map((r) => [r.source, r.text])).toEqual([
      ['user', 'hello there'],
      ['model', 'hi!'],
    ]);

    server.emit(
      toBuf({ event_type: 'output.transcript.stop', transcript_id: 'u1' }),
    );
    server.emit(
      toBuf({ event_type: 'output.transcript.stop', transcript_id: 'm1' }),
    );
    await vi.waitFor(() => expect(h.t.transcript[1].isPartial).toBe(false));
    expect(h.t.transcript[0].isPartial).toBe(false);
    expect(h.t.rollingCaptions.history.map((x) => x.text)).toEqual([
      'hello there',
      'hi!',
    ]);
    h.t.disconnect();
  });

  it('ignores empty step wrappers and surfaces step.delta and usage', async () => {
    const h = makeHarness(PROXIED);
    const onStep = vi.fn();
    const onUsage = vi.fn();
    const onCustom = vi.fn();
    await connect(h, { onStep, onUsage, onCustomMessage: onCustom });
    const server = h.pc().openServerChannel();
    server.emit(toBuf({ event_type: 'step.start', index: 0 }));
    server.emit(toBuf({ event_type: 'step.delta', delta: { text: 'x' } }));
    server.emit(toBuf({ event_type: 'step.stop', index: 0 }));
    server.emit(toBuf({ event_type: 'output.interrupted' }));
    server.emit(
      toBuf({
        event_type: 'usage',
        total_audio_seconds: 4,
        total_input_tokens: 10,
        total_output_tokens: 20,
        total_thought_tokens: 3,
      }),
    );
    await vi.waitFor(() => expect(onUsage).toHaveBeenCalled());
    expect(onStep).toHaveBeenCalledOnce();
    expect(onCustom).not.toHaveBeenCalled();
    expect(onUsage.mock.calls[0][0]).toMatchObject({
      audioSeconds: 4,
      inputTokens: 10,
      outputTokens: 20,
      thoughtTokens: 3,
      legs: 1,
    });
    h.t.disconnect();
  });

  it('accumulates usage across a warm reconnect', async () => {
    const h = makeHarness(PROXIED);
    const onCustom = vi.fn();
    await connect(h, { onCustomMessage: onCustom });
    const first = h.pc();
    const server = first.openServerChannel();
    server.emit(
      toBuf({
        event_type: 'usage',
        total_audio_seconds: 10,
        total_audio_video_seconds: 2,
        total_input_tokens: 100,
        total_google_searches: 1,
      }),
    );
    await vi.waitFor(() => expect(h.t.usage.audioSeconds).toBe(10));

    server.emit(toBuf({ event_type: 'interaction.requires_reconnection' }));
    await vi.waitFor(() => expect(FakePC.instances).toHaveLength(2));
    await vi.waitFor(() => expect(h.t.usage.legs).toBe(2));

    expect(first.closed).toBe(true);
    expect(first.clientDC!.events.map((e) => e.event_type)).toContain(
      'interaction.disconnect',
    );
    const recon = h.fetchMock.mock.calls.find(
      (c) => c[0] === '/api/live/duplex/reconnect',
    )!;
    const reconInit = recon[1] as RequestInit;
    const reconHeaders = reconInit.headers as Record<string, string>;
    expect(reconHeaders['X-Livebridge-Session']).toBe('tok-1');
    expect(reconHeaders.Authorization).toBeUndefined();
    expect(JSON.parse(reconInit.body as string)).toMatchObject({
      interactionId: 'int-1',
    });
    // Reusing the mic: no second getUserMedia.
    expect(h.gum).toHaveBeenCalledTimes(1);

    const second = h.pc().openServerChannel();
    second.emit(
      toBuf({
        event_type: 'usage',
        total_audio_seconds: 5,
        total_audio_video_seconds: 1,
        total_input_tokens: 40,
        total_google_searches: 2,
      }),
    );
    await vi.waitFor(() => expect(h.t.usage.audioSeconds).toBe(15));
    expect(h.t.usage).toEqual({
      audioSeconds: 15,
      audioVideoSeconds: 3,
      inputTokens: 140,
      outputTokens: 0,
      thoughtTokens: 0,
      googleSearches: 3,
      legs: 2,
    });
    // Old-leg channels are ignored after reconnect.
    first.serverDC!.emit(toBuf({ event_type: 'custom.stale' }));
    await tick(10);
    expect(onCustom).not.toHaveBeenCalled();
    h.t.disconnect();
  });
});

describe('LiveWebRTCTransport media', () => {
  it('guards oversize video frames using the SCTP max message size', async () => {
    const h = makeHarness(PROXIED);
    await connect(h);
    const pc = h.pc();
    const dc = pc.clientDC!;
    expect(h.t.maxVideoFrameBytes).toBe(Math.floor(65536 * 0.72));

    const big = btoa('x'.repeat(50_000));
    h.t.sendVideoFrame(big);
    expect(dc.sent).toHaveLength(0);
    expect(h.warnings.join()).toContain('exceeds');

    const ok = btoa('y'.repeat(10_000));
    h.t.sendVideoFrame(ok);
    h.t.sendVideoFrame(ok, 'image/jpeg', 'hud');
    expect(dc.events).toEqual([
      {
        event_type: 'input.video.append',
        stream_id: 'media',
        mime_type: 'image/jpeg',
        data: ok,
      },
      {
        event_type: 'input.video.append',
        stream_id: 'hud',
        mime_type: 'image/jpeg',
        data: ok,
      },
    ]);

    pc.sctp.maxMessageSize = 262_144;
    expect(h.t.maxVideoFrameBytes).toBe(Math.floor(262_144 * 0.72));
    h.t.sendVideoFrame(big);
    expect(dc.sent).toHaveLength(3);
    h.t.disconnect();
  });

  it('sends HUD cards on stream_id hud via createHudChannel', async () => {
    const h = makeHarness(PROXIED);
    await connect(h);
    const hud = h.t.createHudChannel({ intervalMs: 5 });
    const sent = await hud.sendBurst(
      { text: 'Stop', urgent: true },
      { frames: 2, intervalMs: 5 },
    );
    expect(sent).toBe(2);
    const events = h.pc().clientDC!.events;
    expect(events).toHaveLength(2);
    expect(events[0]).toMatchObject({
      event_type: 'input.video.append',
      stream_id: 'hud',
    });
    h.t.disconnect();
  });

  it('swaps tracks and detaches with replaceTrack(null) + stop()', async () => {
    const h = makeHarness(PROXIED);
    await connect(h);
    const sender = h.pc().transceivers[0].sender;
    const canvas = document.createElement('canvas');
    canvas.width = 16;
    canvas.height = 16;
    canvas.getContext('2d')!.fillRect(0, 0, 16, 16);
    const cam = canvas.captureStream(1).getVideoTracks()[0];
    const screen = canvas.captureStream(1).getVideoTracks()[0];

    await h.t.setVideoTrack(cam);
    expect(sender.replaceTrack).toHaveBeenLastCalledWith(cam);
    await h.t.setVideoTrack(screen);
    expect(sender.replaceTrack).toHaveBeenLastCalledWith(screen);
    expect(cam.readyState).toBe('live');

    await h.t.setVideoTrack(null);
    expect(sender.replaceTrack).toHaveBeenLastCalledWith(null);
    expect(screen.readyState).toBe('ended');
    expect(screen.enabled).toBe(true);
    h.t.disconnect();
  });

  it('mutes the mic via track.enabled and never sends input.audio.stop', async () => {
    const h = makeHarness(PROXIED);
    const levels: number[] = [];
    await connect(h, { onRmsLevel: (r) => levels.push(r) });
    h.t.setMicMuted(true);
    expect(h.micTrack().enabled).toBe(false);
    expect(h.t.isMicMuted).toBe(true);
    expect(levels[levels.length - 1]).toBe(0);
    expect(h.t.sendAudioStreamEnd()).toBe(false);
    h.t.setMicMuted(false);
    expect(h.micTrack().enabled).toBe(true);
    await vi.waitFor(() => expect(levels.length).toBeGreaterThan(1));
    expect(levels.every((l) => l >= 0 && l <= 1)).toBe(true);
    const types = h.pc().clientDC!.events.map((e) => e.event_type);
    expect(types).not.toContain('input.audio.stop');
    h.t.disconnect();
  });

  it('attaches remote audio and toggles mute', async () => {
    const audio = document.createElement('audio');
    const h = makeHarness(PROXIED, { audioElement: audio });
    await connect(h);
    const ctx = new AudioContext();
    const remote = ctx
      .createMediaStreamDestination()
      .stream.getAudioTracks()[0];
    h.pc().emitTrack(remote);
    expect(audio.srcObject).toBeInstanceOf(MediaStream);
    h.t.setMuted(true);
    expect(audio.muted).toBe(true);
    expect(h.t.isMuted).toBe(true);
    h.t.setMuted(false);
    expect(audio.muted).toBe(false);
    h.t.disconnect();
  });
});

describe('LiveWebRTCTransport tools', () => {
  it('dispatches page tools to onToolCall and returns function_result', async () => {
    const h = makeHarness(PROXIED);
    const onToolCall = vi.fn();
    await connect(h, { onToolCall });
    const server = h.pc().openServerChannel();
    server.emit(
      toBuf({
        event_type: 'function_call',
        call_id: 'c1',
        name: 'page_tool',
        arguments: { q: 1 },
      }),
    );
    await vi.waitFor(() => expect(onToolCall).toHaveBeenCalledOnce());
    expect(onToolCall).toHaveBeenCalledWith({
      id: 'c1',
      name: 'page_tool',
      args: { q: 1 },
    });
    expect(h.t.transcript.at(-1)?.type).toBe('tool');

    h.t.sendToolResult('c1', 'page_tool', { ok: true });
    expect(h.pc().clientDC!.events).toEqual([
      {
        event_type: 'function_result',
        call_id: 'c1',
        name: 'page_tool',
        result: { ok: true },
      },
    ]);
    h.t.disconnect();
  });

  it('relays broker-advertised server tools to toolEndpoint', async () => {
    const toolCalls: RequestInit[] = [];
    const h = makeHarness(
      PROXIED,
      {},
      {
        '/api/live/duplex/tools': (init) => {
          toolCalls.push(init);
          return jsonResponse({ result: { answer: 42 } });
        },
      },
    );
    const onToolCall = vi.fn();
    await connect(h, { onToolCall });
    h.pc()
      .openServerChannel()
      .emit(
        toBuf({
          event_type: 'function_call',
          call_id: 'c2',
          name: 'lookup',
          arguments: { key: 'k' },
        }),
      );
    const dc = h.pc().clientDC!;
    await vi.waitFor(() => expect(dc.sent).toHaveLength(1));
    expect(onToolCall).not.toHaveBeenCalled();
    const toolHeaders = toolCalls[0].headers as Record<string, string>;
    expect(toolHeaders['X-Livebridge-Session']).toBe('tok-1');
    expect(toolHeaders.Authorization).toBeUndefined();
    expect(JSON.parse(toolCalls[0].body as string)).toEqual({
      interactionId: 'int-1',
      callId: 'c2',
      name: 'lookup',
      args: { key: 'k' },
    });
    expect(dc.events[0]).toEqual({
      event_type: 'function_result',
      call_id: 'c2',
      name: 'lookup',
      result: { answer: 42 },
    });
    h.t.disconnect();
  });

  it('returns an error result when the server tool relay fails', async () => {
    const h = makeHarness(
      PROXIED,
      {},
      {
        '/api/live/duplex/tools': () => jsonResponse({ error: 'no' }, 500),
      },
    );
    await connect(h);
    h.pc()
      .openServerChannel()
      .emit(
        toBuf({
          event_type: 'function_call',
          call_id: 'c3',
          name: 'lookup',
          arguments: {},
        }),
      );
    const dc = h.pc().clientDC!;
    await vi.waitFor(() => expect(dc.sent).toHaveLength(1));
    expect(dc.events[0].result).toMatchObject({
      error: expect.stringContaining('500'),
    });
    h.t.disconnect();
  });
});

describe('LiveWebRTCTransport teardown', () => {
  it('sends interaction.complete, revokes via DELETE and releases media', async () => {
    const h = makeHarness(PROXIED);
    const onDisconnected = vi.fn();
    await connect(h, { onDisconnected });
    const pc = h.pc();
    const server = pc.openServerChannel();
    const mic = h.micTrack();

    h.t.terminate();
    expect(h.t.status).toBe('Disconnecting...');
    expect(pc.clientDC!.events.at(-1)).toEqual({
      event_type: 'interaction.complete',
    });
    expect(pc.closed).toBe(false);

    server.emit(toBuf({ event_type: 'interaction.completed' }));
    await vi.waitFor(() => expect(onDisconnected).toHaveBeenCalledOnce());

    const del = h.fetchMock.mock.calls.find(
      (c) => (c[1] as RequestInit | undefined)?.method === 'DELETE',
    )!;
    expect(del[0]).toBe('/api/live/duplex/close');
    const delHeaders = (del[1] as RequestInit).headers as Record<
      string,
      string
    >;
    expect(delHeaders['X-Livebridge-Session']).toBe('tok-1');
    expect(delHeaders.Authorization).toBeUndefined();
    expect(pc.closed).toBe(true);
    expect(mic.readyState).toBe('ended');
    expect(h.t.status).toBe('Disconnected');
    expect(h.t.isConnected).toBe(false);
  });

  it('falls back to a bounded timeout when no completion arrives', async () => {
    const h = makeHarness(PROXIED);
    const onDisconnected = vi.fn();
    await connect(h, { terminateTimeoutMs: 30, onDisconnected });
    h.t.terminate();
    expect(onDisconnected).not.toHaveBeenCalled();
    await vi.waitFor(() => expect(onDisconnected).toHaveBeenCalledOnce());
    expect(h.pc().closed).toBe(true);
    expect(
      h.fetchMock.mock.calls.filter(
        (c) => (c[1] as RequestInit | undefined)?.method === 'DELETE',
      ),
    ).toHaveLength(1);
  });

  it('finalizes and fires onDisconnected on unexpected pc closed or DataChannel close/error', async () => {
    // 1. pc.connectionState === 'closed'
    const hPc = makeHarness(PROXIED);
    const onDiscPc = vi.fn();
    await connect(hPc, { onDisconnected: onDiscPc });
    hPc.pc().connectionState = 'closed';
    hPc.pc().dispatchEvent(new Event('connectionstatechange'));
    expect(hPc.t.status).toBe('Disconnected');
    expect(onDiscPc).toHaveBeenCalledOnce();
    expect(hPc.warnings.some((w) => w.includes('closed'))).toBe(true);

    // 2. Client DataChannel 'close'
    const hClientClose = makeHarness(PROXIED);
    const onDiscClient = vi.fn();
    await connect(hClientClose, { onDisconnected: onDiscClient });
    hClientClose.pc().clientDC!.dispatchEvent(new Event('close'));
    expect(hClientClose.t.status).toBe('Disconnected');
    expect(onDiscClient).toHaveBeenCalledOnce();
    expect(hClientClose.warnings.some((w) => w.includes('DataChannel'))).toBe(
      true,
    );

    // 3. Server DataChannel 'close'
    const hServerClose = makeHarness(PROXIED);
    const onDiscServer = vi.fn();
    await connect(hServerClose, { onDisconnected: onDiscServer });
    const serverDC = hServerClose.pc().openServerChannel();
    serverDC.dispatchEvent(new Event('close'));
    expect(hServerClose.t.status).toBe('Disconnected');
    expect(onDiscServer).toHaveBeenCalledOnce();
    expect(hServerClose.warnings.some((w) => w.includes('DataChannel'))).toBe(
      true,
    );

    // 4. DataChannel 'error'
    const hErr = makeHarness(PROXIED);
    const onDiscErr = vi.fn();
    await connect(hErr, { onDisconnected: onDiscErr });
    const errEv = new Event('error') as Event & { error?: { message: string } };
    errEv.error = { message: 'sctp reset' };
    hErr.pc().clientDC!.dispatchEvent(errEv);
    expect(hErr.t.status).toBe('Disconnected');
    expect(onDiscErr).toHaveBeenCalledOnce();
    expect(hErr.warnings.some((w) => w.includes('sctp reset'))).toBe(true);
  });

  it('does not emit false disconnect warnings on stale peer/DC events during warm reconnect or intentional teardown', async () => {
    const h = makeHarness(PROXIED);
    const onDisconnected = vi.fn();
    await connect(h, { onDisconnected });
    const firstPC = h.pc();
    const firstServer = firstPC.openServerChannel();

    // Warm reconnect closes old peer; stale events on old peer/DC must be ignored
    firstServer.emit(
      toBuf({ event_type: 'interaction.requires_reconnection' }),
    );
    await vi.waitFor(() => expect(h.t.usage.legs).toBe(2));
    firstPC.connectionState = 'closed';
    firstPC.dispatchEvent(new Event('connectionstatechange'));
    firstPC.clientDC!.dispatchEvent(new Event('close'));
    firstServer.dispatchEvent(new Event('close'));
    expect(h.warnings).toHaveLength(0);
    expect(onDisconnected).not.toHaveBeenCalled();

    // Intentional terminate + remote DC close must not emit a warning
    const secondPC = h.pc();
    h.t.terminate();
    secondPC.clientDC!.dispatchEvent(new Event('close'));
    expect(h.warnings).toHaveLength(0);
    expect(h.t.status).toBe('Disconnected');
    expect(onDisconnected).toHaveBeenCalledOnce();
  });

  it('disconnect() is idempotent and fires onDisconnected once', async () => {
    const h = makeHarness(PROXIED);
    const onDisconnected = vi.fn();
    await connect(h, { onDisconnected });
    h.t.disconnect();
    h.t.disconnect();
    h.t.cleanup();
    expect(onDisconnected).toHaveBeenCalledOnce();
    expect(
      h.fetchMock.mock.calls.filter(
        (c) => (c[1] as RequestInit | undefined)?.method === 'DELETE',
      ),
    ).toHaveLength(1);
  });

  it('only allows text input on non-duplex models', async () => {
    const live1 = makeHarness({ ...PROXIED, model: 'gemini-live-1' });
    await connect(live1);
    expect(live1.t.sendText(' hi ')).toBe(true);
    expect(live1.pc().clientDC!.events[0]).toMatchObject({ text: 'hi' });
    expect(live1.t.transcript[0]).toMatchObject({ type: 'user', text: 'hi' });
    live1.t.disconnect();

    const duplex = makeHarness(PROXIED);
    await connect(duplex);
    expect(duplex.t.sendText('hi')).toBe(false);
    expect(duplex.t.sendContextUpdate({ systemInstruction: 'x' })).toBe(false);
    duplex.t.disconnect();
  });

  it('warns when a custom getUserMedia stream disables echoCancellation', async () => {
    const fakeStream = (settings: MediaTrackSettings): MediaStream => {
      const ctx = new AudioContext();
      const dest = ctx.createMediaStreamDestination();
      const track = dest.stream.getAudioTracks()[0];
      vi.spyOn(track, 'getSettings').mockReturnValue(settings);
      return dest.stream;
    };

    const disabled = makeHarness(PROXIED, {
      getUserMedia: vi.fn(async () => fakeStream({ echoCancellation: false })),
    });
    await connect(disabled);
    expect(
      disabled.warnings.some((w) => w.includes('echoCancellation disabled')),
    ).toBe(true);
    disabled.t.disconnect();

    const enabled = makeHarness(PROXIED, {
      getUserMedia: vi.fn(async () => fakeStream({ echoCancellation: true })),
    });
    await connect(enabled);
    expect(
      enabled.warnings.some((w) => w.includes('echoCancellation disabled')),
    ).toBe(false);
    enabled.t.disconnect();

    const omitted = makeHarness(PROXIED, {
      getUserMedia: vi.fn(async () => fakeStream({})),
    });
    await connect(omitted);
    expect(
      omitted.warnings.some((w) => w.includes('echoCancellation disabled')),
    ).toBe(false);
    omitted.t.disconnect();
  });

  it('normalizes hyphen+space delta splits across WebRTC transcript streams', async () => {
    const h = makeHarness(PROXIED);
    await connect(h);
    const server = h.pc().openServerChannel();

    server.emit(
      toBuf({
        events: [
          {
            event_type: 'output.transcript.start',
            transcript_id: 'tr-hyph',
            source: 'model',
          },
          {
            event_type: 'output.transcript.delta',
            transcript_id: 'tr-hyph',
            source: 'model',
            transcription_type: 'final',
            text: 'forty-',
          },
          {
            event_type: 'output.transcript.delta',
            transcript_id: 'tr-hyph',
            source: 'model',
            transcription_type: 'final',
            text: ' four',
          },
          {
            event_type: 'output.transcript.stop',
            transcript_id: 'tr-hyph',
            source: 'model',
          },
        ],
      }),
    );

    await vi.waitFor(() =>
      expect(h.t.rollingCaptions.history[0]?.text).toBe('forty-four'),
    );
    expect(h.t.rollingCaptions.rows[0]?.text).toBe('forty-four');
    expect(h.t.transcript[0]?.text).toBe('forty-four');
    h.t.disconnect();
  });

  it('surfaces rejectedOverrides, toolsRejected, duplex prefix, and server tool timing/results', async () => {
    const h = makeHarness({
      ...PROXIED,
      model: 'gemini-live-duplex-2',
      serverTools: ['get_weather'],
      toolEndpoint: '/api/live/duplex/tools',
      rejectedOverrides: ['systemInstruction'],
      toolsRejected: ['rogue_tool: not on allowlist'],
    });
    const prevFetch = h.fetchMock.getMockImplementation() as (
      url: string,
      init?: RequestInit,
    ) => Promise<Response>;
    h.fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url === '/api/live/duplex/tools') {
        return new Response(
          JSON.stringify({
            callId: 'srv-1',
            name: 'get_weather',
            result: { city: 'Oslo', temp_c: 21 },
            execMs: 14,
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return prevFetch(url, init);
    });

    const rejected: string[][] = [];
    const timings: Array<{
      name: string;
      execMs?: number;
      roundTripMs?: number;
    }> = [];

    await connect(h, {
      onToolsRejected: (r) => rejected.push(r),
      onToolTiming: (t) => timings.push(t),
    });

    expect(h.t.capabilities.fullDuplex).toBe(true);
    expect(h.warnings.some((w) => w.includes('systemInstruction'))).toBe(true);
    expect(rejected).toEqual([['rogue_tool: not on allowlist']]);

    const server = h.pc().openServerChannel();
    server.emit(
      toBuf({
        event_type: 'function_call',
        call_id: 'srv-1',
        name: 'get_weather',
        arguments: { city: 'Oslo' },
      }),
    );

    await vi.waitFor(() => expect(timings).toHaveLength(1));
    expect(timings[0].name).toBe('get_weather');
    expect(timings[0].execMs).toBe(14);
    expect(timings[0].roundTripMs).toBeGreaterThanOrEqual(0);
    expect(h.t.transcript[0]?.toolCard?.result).toEqual({
      city: 'Oslo',
      temp_c: 21,
    });
    h.t.disconnect();
  });

  it('preserves caller-owned micStream and stopMicTracksOnDisconnect:false tracks across disconnect (livebridge-jtu)', async () => {
    const audioCtx = new AudioContext();
    const dest = audioCtx.createMediaStreamDestination();
    const callerTrack = dest.stream.getAudioTracks()[0];
    expect(callerTrack.readyState).toBe('live');

    // 1. Caller-owned micStream is attached without calling getUserMedia and stays live after disconnect().
    const h1 = makeHarness(PROXIED, { micStream: dest.stream });
    await connect(h1);
    expect(h1.gum).not.toHaveBeenCalled();
    h1.t.disconnect();
    expect(callerTrack.readyState).toBe('live');

    // Reconnecting a second transport on the same MediaStreamDestination works cleanly.
    const h2 = makeHarness(PROXIED, { micStream: dest.stream });
    await connect(h2);
    expect(callerTrack.readyState).toBe('live');
    h2.t.disconnect();
    expect(callerTrack.readyState).toBe('live');

    // 2. Explicit stopMicTracksOnDisconnect:false also preserves custom getUserMedia tracks.
    const h3 = makeHarness(PROXIED, {
      getUserMedia: vi.fn(async () => dest.stream),
      stopMicTracksOnDisconnect: false,
    });
    await connect(h3);
    h3.t.disconnect();
    expect(callerTrack.readyState).toBe('live');

    callerTrack.stop();
    await audioCtx.close();
  });

  it('relays step.delta Google Search grounding and interaction.status_update usage (livebridge-mbv)', async () => {
    const h = makeHarness(PROXIED);
    const grounding: Array<Record<string, unknown>> = [];
    const steps: Array<Record<string, unknown>> = [];
    const usages: Array<Record<string, unknown>> = [];
    await connect(h, {
      onGroundingMetadata: (m) =>
        grounding.push(m as unknown as Record<string, unknown>),
      onStep: (s) => steps.push(s),
      onUsage: (u) => usages.push(u as unknown as Record<string, unknown>),
    });

    const server = h.pc().openServerChannel();
    server.emit(
      toBuf({
        event_type: 'step.delta',
        index: 0,
        delta: {
          type: 'google_search_call',
          arguments: { queries: ['Mount Fuji height meters'] },
        },
      }),
    );
    server.emit(
      toBuf({
        event_type: 'step.delta',
        index: 1,
        delta: {
          type: 'google_search_result',
          result: [{ search_suggestions: '<div>Search Chip</div>' }],
        },
      }),
    );
    server.emit(
      toBuf({
        event_type: 'interaction.status_update',
        status: 'in_progress',
        usage: {
          grounding_tool_count: [{ type: 'google_search', count: 1 }],
          total_audio_seconds: 15,
        },
      }),
    );
    server.emit(
      toBuf({
        event_type: 'interaction.status_update',
        status: 'in_progress',
        usage: {
          total_input_tokens: 1787,
          total_output_tokens: 105,
          total_thought_tokens: 157,
          grounding_tool_count: [{ type: 'google_search', count: 2 }],
        },
      }),
    );

    await vi.waitFor(() => expect(grounding).toHaveLength(2));
    expect(steps).toHaveLength(2);
    expect(grounding[0]).toEqual({
      webSearchQueries: ['Mount Fuji height meters'],
    });
    expect(grounding[1]).toEqual({
      searchEntryPoint: { renderedContent: '<div>Search Chip</div>' },
    });

    await vi.waitFor(() => expect(usages.length).toBeGreaterThanOrEqual(2));
    expect(h.t.usage).toEqual({
      audioSeconds: 15,
      audioVideoSeconds: 0,
      inputTokens: 1787,
      outputTokens: 105,
      thoughtTokens: 157,
      googleSearches: 2,
      legs: 1,
    });
    h.t.disconnect();
  });

  it('stops acquired mic tracks when disconnected during pending getUserMedia and surfaces autoplay rejections', async () => {
    let resolveGum!: (stream: MediaStream) => void;
    const pendingCtx = new AudioContext();
    const pendingStream = pendingCtx.createMediaStreamDestination().stream;
    const h = makeHarness(PROXIED, {
      getUserMedia: () =>
        new Promise<MediaStream>((resolve) => {
          resolveGum = resolve;
        }),
    });

    const connectPromise = connect(h);
    // Simulate React StrictMode unmount while getUserMedia is still resolving.
    h.t.disconnect();
    resolveGum(pendingStream);
    await connectPromise;
    expect(pendingStream.getAudioTracks()[0].readyState).toBe('ended');
    await pendingCtx.close();

    // Verify autoplay rejection surfaces a warning instead of silent failure.
    const fakeAudio = {
      autoplay: true,
      muted: false,
      srcObject: null as MediaStream | null,
      setAttribute: vi.fn(),
      play: vi.fn().mockRejectedValue(new Error('NotAllowedError')),
    } as unknown as HTMLAudioElement;
    const h2 = makeHarness(PROXIED, { audioElement: fakeAudio });
    await connect(h2);
    const remoteCtx = new AudioContext();
    const remoteTrack = remoteCtx
      .createMediaStreamDestination()
      .stream.getAudioTracks()[0];
    h2.pc().emitTrack(remoteTrack);
    await vi.waitFor(() =>
      expect(h2.warnings.join()).toContain('Remote audio playback blocked'),
    );
    remoteTrack.stop();
    await remoteCtx.close();
    h2.t.disconnect();
  });

  it('defers non-urgent VisualHudChannel bursts while speaking and flushes on silence', async () => {
    const sent: string[] = [];
    const hud = new VisualHudChannel(
      (b64) => {
        sent.push(b64);
        return true;
      },
      { deferWhileSpeaking: true, rmsThreshold: 0.025 },
    );

    hud.updateMicRms(0.12);
    const deferredPromise = hud.sendBurst(
      { text: 'Non-urgent cue', title: 'INFO' },
      { frames: 1, intervalMs: 1 },
    );
    expect(sent).toHaveLength(0);

    // Urgent cues bypass speech gating immediately.
    const urgentSent = await hud.sendBurst(
      { text: 'Urgent alert', urgent: true },
      { frames: 1, intervalMs: 1 },
    );
    expect(urgentSent).toBe(1);
    expect(sent).toHaveLength(1);

    // Dropping RMS below threshold flushes the queued non-urgent cue.
    hud.updateMicRms(0.01);
    expect(await deferredPromise).toBe(1);
    expect(sent).toHaveLength(2);

    // Entering continuous mode via start() cancels queued deferred bursts.
    hud.updateMicRms(0.12);
    const staleDeferred = hud.sendBurst(
      { text: 'Stale cue', title: 'INFO' },
      { frames: 1, intervalMs: 1 },
    );
    hud.start({ text: 'Continuous cue' });
    expect(await staleDeferred).toBe(0);
    hud.stop();
  });

  it('revokes upstream session and suppresses callbacks if disconnect() runs during SDP POST', async () => {
    let resolvePost!: (res: Response) => void;
    const deleted: Array<{ url: string; token: string | null }> = [];
    const customFetch = vi.fn(
      (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
        const url = String(input);
        if (init?.method === 'DELETE') {
          const headers = new Headers(init.headers);
          deleted.push({
            url,
            token: headers.get('X-Livebridge-Session'),
          });
          return Promise.resolve(new Response(null, { status: 204 }));
        }
        return new Promise<Response>((resolve) => {
          resolvePost = resolve;
        });
      },
    );
    const h = makeHarness(PROXIED, {
      fetch: customFetch as unknown as typeof fetch,
    });
    const connectPromise = connect(h);
    await vi.waitFor(() => expect(customFetch).toHaveBeenCalledTimes(1));

    // Disconnect while startup POST is still in flight.
    h.t.disconnect();
    resolvePost(
      new Response(
        JSON.stringify({
          ...PROXIED,
          warnings: ['stale warning that must not fire'],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    await connectPromise;

    await vi.waitFor(() => expect(deleted).toHaveLength(1));
    expect(deleted[0]).toEqual({
      url: PROXIED.closeEndpoint,
      token: PROXIED.sessionToken,
    });
    expect(h.warnings).toHaveLength(0);
    expect(h.t.interactionId).toBe('');
  });
});
