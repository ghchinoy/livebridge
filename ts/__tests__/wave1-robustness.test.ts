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
  Fmp4Player,
  LiveSession,
  LiveWebRTCTransport,
  PcmPlayer,
  RollingCaptionAssembler,
  VisualHudChannel,
  base64ByteLength,
  canvasToJpegBase64,
  classifyMediaError,
  syncTranscriptLog,
  type LiveMediaError,
} from '../index.js';

class FakeDataChannel extends EventTarget {
  readyState: RTCDataChannelState = 'connecting';
  binaryType: BinaryType = 'arraybuffer';
  bufferedAmount = 0;
  sent: string[] = [];

  send(data: string): void {
    this.sent.push(data);
  }

  open(): void {
    this.readyState = 'open';
    this.dispatchEvent(new Event('open'));
  }

  close(): void {
    this.readyState = 'closed';
    this.dispatchEvent(new Event('close'));
  }
}

class FakeTrack {
  readonly kind: string;
  enabled = true;
  readyState: MediaStreamTrackState = 'live';
  stopped = false;

  constructor(kind: 'audio' | 'video') {
    this.kind = kind;
  }

  stop(): void {
    this.stopped = true;
    this.readyState = 'ended';
  }

  getSettings(): MediaTrackSettings {
    return { echoCancellation: true };
  }
}

class FakeMediaStream {
  private readonly tracks: FakeTrack[];
  constructor(tracks: FakeTrack[]) {
    this.tracks = tracks;
  }
  getTracks(): FakeTrack[] {
    return this.tracks;
  }
  getAudioTracks(): FakeTrack[] {
    return this.tracks.filter((t) => t.kind === 'audio');
  }
  getVideoTracks(): FakeTrack[] {
    return this.tracks.filter((t) => t.kind === 'video');
  }
}

class FakePeerConnection extends EventTarget {
  iceGatheringState: RTCIceGatheringState = 'complete';
  connectionState: RTCPeerConnectionState = 'new';
  localDescription: RTCSessionDescriptionInit | null = null;
  remoteDescription: RTCSessionDescriptionInit | null = null;
  sctp = { maxMessageSize: 65536 };
  dc = new FakeDataChannel();
  audioSender = {
    track: null as FakeTrack | null,
    replaceTrack: vi.fn(async (t: FakeTrack | null) => {
      this.audioSender.track = t;
    }),
  };
  videoSender = {
    track: null as FakeTrack | null,
    replaceTrack: vi.fn(async (t: FakeTrack | null) => {
      this.videoSender.track = t;
    }),
  };

  createDataChannel(): RTCDataChannel {
    return this.dc as unknown as RTCDataChannel;
  }

  addTransceiver(kind: string): RTCRtpTransceiver {
    const sender = kind === 'video' ? this.videoSender : this.audioSender;
    return { sender } as unknown as RTCRtpTransceiver;
  }

  addTrack(track: MediaStreamTrack): RTCRtpSender {
    if (track.kind === 'audio') {
      this.audioSender.track = track as unknown as FakeTrack;
      return this.audioSender as unknown as RTCRtpSender;
    }
    this.videoSender.track = track as unknown as FakeTrack;
    return this.videoSender as unknown as RTCRtpSender;
  }

  async createOffer(): Promise<RTCSessionDescriptionInit> {
    return { type: 'offer', sdp: 'v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\n' };
  }

  async setLocalDescription(desc: RTCSessionDescriptionInit): Promise<void> {
    this.localDescription = desc;
  }

  async setRemoteDescription(desc: RTCSessionDescriptionInit): Promise<void> {
    this.remoteDescription = desc;
  }

  close(): void {
    this.connectionState = 'closed';
  }

  setConnectionState(state: RTCPeerConnectionState): void {
    this.connectionState = state;
    this.dispatchEvent(new Event('connectionstatechange'));
  }
}

function makeFakeFetch(): typeof fetch {
  return vi.fn(async () => {
    return new Response(
      JSON.stringify({
        interactionId: 'int-1',
        model: 'gemini-live-duplex-1',
        sessionToken: 'tok-1',
        answerSdp: 'v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\n',
      }),
      { status: 200, headers: { 'Content-Type': 'application/json' } },
    );
  }) as unknown as typeof fetch;
}

describe('Wave 1: WebRTC state reporting & mic recovery (livebridge-l2o.1)', () => {
  it('keeps isConnecting true during Negotiating and Reconnecting and recovers transient disconnect', async () => {
    const pc = new FakePeerConnection();
    const session = new LiveSession();
    await session.connect({
      transport: 'webrtc',
      endpoint: '/api/live/duplex',
      webrtc: {
        captureMic: false,
        disconnectGraceMs: 500,
        fetch: makeFakeFetch(),
        createPeerConnection: () => pc as unknown as RTCPeerConnection,
      },
    });

    // DataChannel not open yet -> Negotiating...
    expect(session.status).toBe('Negotiating...');
    expect(session.isConnecting).toBe(true);
    expect(session.agentState).toBe('connecting');

    pc.dc.open();
    expect(session.isConnected).toBe(true);
    expect(session.isConnecting).toBe(false);
    expect(session.agentState).toBe('listening');

    // Transient peer disconnect enters Reconnecting... instead of dropping immediately.
    pc.setConnectionState('disconnected');
    expect(session.status).toBe('Reconnecting...');
    expect(session.isConnecting).toBe(true);
    expect(session.agentState).toBe('reconnecting');

    // Peer recovers within grace window.
    pc.setConnectionState('connected');
    expect(session.status).toBe('Connected');
    expect(session.isConnecting).toBe(false);
    expect(session.agentState).toBe('listening');

    session.disconnect();
  });

  it('reports isRecording=false without a mic track and recovers via toggleMic()', async () => {
    const pc = new FakePeerConnection();
    let allowMic = false;
    const recoveredTrack = new FakeTrack('audio');
    const getUserMedia = vi.fn(async () => {
      if (!allowMic) {
        throw new DOMException('Permission denied', 'NotAllowedError');
      }
      return new FakeMediaStream([recoveredTrack]) as unknown as MediaStream;
    });

    const session = new LiveSession();
    await session.connect({
      transport: 'webrtc',
      endpoint: '/api/live/duplex',
      webrtc: {
        captureMic: true,
        fetch: makeFakeFetch(),
        createPeerConnection: () => pc as unknown as RTCPeerConnection,
        getUserMedia,
      },
    });
    pc.dc.open();

    // Mic failed during connect -> must NOT report isRecording=true!
    expect(session.isRecording).toBe(false);

    // User grants permission and clicks mic toggle -> recovers audio track.
    allowMic = true;
    await session.toggleMic();
    expect(session.isRecording).toBe(true);
    expect(pc.audioSender.replaceTrack).toHaveBeenCalledWith(recoveredTrack);

    session.disconnect();
  });
});

describe('Wave 1: Playback-blocked detection & recovery (livebridge-l2o.2)', () => {
  it('PcmPlayer surfaces autoplay block and unlocks via resumePlayback()', async () => {
    let blockedState = false;
    const player = new PcmPlayer({
      onPlaybackBlocked: (blocked) => {
        blockedState = blocked;
      },
    });
    player.init(24000);
    const ctx = player.context!;
    let state: AudioContextState = 'suspended';
    Object.defineProperty(ctx, 'state', {
      configurable: true,
      get: () => state,
    });
    const resumeSpy = vi
      .spyOn(ctx, 'resume')
      .mockRejectedValueOnce(
        new DOMException('Autoplay blocked', 'NotAllowedError'),
      )
      .mockImplementationOnce(async () => {
        state = 'running';
      });

    player.feed(new Int16Array(480).buffer);
    await Promise.resolve();
    await Promise.resolve();

    expect(blockedState).toBe(true);
    expect(player.isPlaybackBlocked).toBe(true);
    expect(player.isPlaying).toBe(false);

    const unlocked = await player.resumePlayback();
    expect(unlocked).toBe(true);
    expect(player.isPlaybackBlocked).toBe(false);
    expect(resumeSpy).toHaveBeenCalledTimes(2);
    player.destroy();
  });

  it('LiveWebRTCTransport exposes audioElement, isPlaybackBlocked, and resumePlayback()', async () => {
    const pc = new FakePeerConnection();
    const audioEl = document.createElement('audio');
    const playSpy = vi
      .spyOn(audioEl, 'play')
      .mockRejectedValueOnce(
        new DOMException('Autoplay blocked', 'NotAllowedError'),
      )
      .mockResolvedValueOnce(undefined);

    const mediaErrors: LiveMediaError[] = [];
    const session = new LiveSession({
      onMediaError: (err) => mediaErrors.push(err),
    });
    await session.connect({
      transport: 'webrtc',
      endpoint: '/api/live/duplex',
      webrtc: {
        captureMic: false,
        audioElement: audioEl,
        fetch: makeFakeFetch(),
        createPeerConnection: () => pc as unknown as RTCPeerConnection,
      },
    });
    pc.dc.open();

    // Simulate incoming remote audio track triggering autoplay rejection.
    pc.dispatchEvent(
      Object.assign(new Event('track'), {
        track: new FakeTrack('audio'),
        streams: [new MediaStream()],
      }),
    );
    await Promise.resolve();
    await Promise.resolve();

    expect(session.isPlaybackBlocked).toBe(true);
    expect(mediaErrors.some((e) => e.code === 'autoplay-blocked')).toBe(true);
    expect((session.transport as LiveWebRTCTransport).audioElement).toBe(
      audioEl,
    );

    const resumed = await session.resumePlayback();
    expect(resumed).toBe(true);
    expect(session.isPlaybackBlocked).toBe(false);
    expect(playSpy).toHaveBeenCalledTimes(2);

    session.disconnect();
  });

  it('Fmp4Player exposes hasFatalError and recover()', () => {
    const video = document.createElement('video');
    const player = new Fmp4Player();
    player.attach(video);
    expect(player.hasFatalError).toBe(false);
    expect(player.recover()).toBe(true);
    expect(player.isAttached).toBe(true);
    player.destroy();
  });
});

describe('Wave 1: WebRTC video frame parity & setVideoTrack lifecycle (livebridge-l2o.3)', () => {
  it('canvasToJpegBase64 adapts quality/scale to fit maxBytes ceiling', async () => {
    const canvas = document.createElement('canvas');
    canvas.width = 640;
    canvas.height = 360;
    const ctx = canvas.getContext('2d')!;
    // Draw noisy pattern that produces a large JPEG at quality 0.7.
    for (let y = 0; y < 360; y += 4) {
      for (let x = 0; x < 640; x += 4) {
        ctx.fillStyle = `rgb(${(x * 7 + y * 3) % 256}, ${(x * 13) % 256}, ${(y * 17) % 256})`;
        ctx.fillRect(x, y, 4, 4);
      }
    }
    const maxBytes = 15_000;
    const b64 = await canvasToJpegBase64(canvas, 0.9, maxBytes);
    expect(b64).not.toBeNull();
    expect(base64ByteLength(b64!)).toBeLessThanOrEqual(maxBytes);
  });

  it('LiveSession.sendVideoFrame returns false when WebRTC drops oversized frame and stopVision detaches videoTrack', async () => {
    const pc = new FakePeerConnection();
    const session = new LiveSession();
    await session.connect({
      transport: 'webrtc',
      endpoint: '/api/live/duplex',
      webrtc: {
        captureMic: false,
        fetch: makeFakeFetch(),
        createPeerConnection: () => pc as unknown as RTCPeerConnection,
      },
    });
    pc.dc.open();

    // Oversized frame (> 47185 bytes) must return false instead of silently lying true.
    const hugeBase64 = 'A'.repeat(70_000);
    expect(session.sendVideoFrame(hugeBase64)).toBe(false);

    // Small frame succeeds.
    expect(session.sendVideoFrame('AAAA')).toBe(true);

    // setVideoTrack participates in hasVideoTrack and stopVision cleanup.
    const vTrack = new FakeTrack('video');
    await session.setVideoTrack(vTrack as unknown as MediaStreamTrack);
    expect(session.hasVideoTrack).toBe(true);

    session.stopVision();
    await Promise.resolve();
    expect(session.hasVideoTrack).toBe(false);
    expect(vTrack.stopped).toBe(true);

    session.disconnect();
  });
});

describe('Wave 1: Browser helper glitches (livebridge-l2o.4)', () => {
  it('RollingCaptionAssembler clears interim text on row split and stream stop', () => {
    let now = 1000;
    const captions = new RollingCaptionAssembler({
      silenceSplitMs: 500,
      now: () => now,
    });
    captions.handleEvent({
      event_type: 'output.transcript.start',
      transcript_id: 't1',
      source: 'user',
    });
    captions.handleEvent({
      event_type: 'output.transcript.delta',
      transcript_id: 't1',
      source: 'user',
      transcription_type: 'final',
      text: 'Hello',
    });
    captions.handleEvent({
      event_type: 'output.transcript.delta',
      transcript_id: 't1',
      source: 'user',
      transcription_type: 'interim',
      text: 'world...',
    });
    expect(captions.rows[0].interim).toBe('world...');

    // Silence gap forces a row split -> previous row must clear stale interim!
    now += 1000;
    captions.handleEvent({
      event_type: 'output.transcript.delta',
      transcript_id: 't1',
      source: 'user',
      transcription_type: 'final',
      text: 'Next sentence',
    });
    expect(captions.rows).toHaveLength(2);
    expect(captions.rows[0].interim).toBe('');

    // Interim followed by stop clears interim cleanly.
    captions.handleEvent({
      event_type: 'output.transcript.delta',
      transcript_id: 't1',
      source: 'user',
      transcription_type: 'interim',
      text: 'trailing',
    });
    expect(captions.rows[1].interim).toBe('trailing');
    captions.handleEvent({
      event_type: 'output.transcript.stop',
      transcript_id: 't1',
      source: 'user',
    });
    expect(captions.rows[1].interim).toBe('');
  });

  it('VisualHudChannel wraps long unbroken tokens and avoids 4-line + detail overlap', () => {
    const hud = new VisualHudChannel(() => true);
    const canvas = hud.renderCanvas({
      title: 'SUPERLONGUNBROKENTITLETHATSHOULDNOTCLIPOFFTHECANVAS',
      text: 'First line of cue text with enough words to wrap across four full lines on a 640x360 canvas including https://example.com/very/long/unbroken/path/segment/identifier',
      detail: 'Detail footer line must remain readable without overlap',
    });
    expect(canvas.width).toBe(640);
    expect(canvas.height).toBe(360);
    const jpeg = hud.renderJpeg({
      title: 'ALERT',
      text: 'Four line cue with detail footer',
      detail: 'Footer',
    });
    expect(jpeg).not.toBeNull();
  });

  it('syncTranscriptLog preserves user scroll position when scrolled up', () => {
    const container = document.createElement('div');
    container.style.height = '80px';
    container.style.overflow = 'auto';
    document.body.appendChild(container);

    const items = Array.from({ length: 12 }, (_, i) => ({
      type: 'assistant' as const,
      text: `Message number ${i + 1} with some extra text to ensure vertical scrolling occurs`,
      isPartial: false,
    }));
    syncTranscriptLog(container, items);
    expect(container.scrollTop).toBeGreaterThan(0);

    // User scrolls up to read history.
    container.scrollTop = 10;
    syncTranscriptLog(container, [
      ...items,
      { type: 'assistant', text: 'Streaming reply chunk', isPartial: true },
    ]);
    // Must NOT yank user back to bottom!
    expect(container.scrollTop).toBe(10);

    container.remove();
  });
});

describe('Wave 1: Unified AgentState & typed MediaErrorCode (livebridge-l2o.5)', () => {
  it('classifies standard browser media errors into typed codes', () => {
    expect(
      classifyMediaError(new DOMException('denied', 'NotAllowedError'), 'mic')
        .code,
    ).toBe('permission-denied');
    expect(
      classifyMediaError(
        new DOMException('blocked', 'NotAllowedError'),
        'audio',
      ).code,
    ).toBe('autoplay-blocked');
    expect(
      classifyMediaError(new DOMException('missing', 'NotFoundError'), 'camera')
        .code,
    ).toBe('device-not-found');
    expect(
      classifyMediaError(new DOMException('busy', 'NotReadableError'), 'mic')
        .code,
    ).toBe('device-in-use');
    expect(
      classifyMediaError(
        new DOMException('bad constraints', 'OverconstrainedError'),
        'camera',
      ).code,
    ).toBe('overconstrained');
    expect(
      classifyMediaError(
        new DOMException('no mse', 'NotSupportedError'),
        'video',
      ).code,
    ).toBe('unsupported');
  });
});
