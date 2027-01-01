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
  LiveSession,
  computeReconnectDelayMs,
  isNonRetryableCloseCode,
  listMediaDevices,
  resolveReconnectPolicy,
  type ReconnectingEventDetail,
} from '../index.js';

class FakeDataChannel extends EventTarget {
  readyState: RTCDataChannelState = 'connecting';
  binaryType: BinaryType = 'arraybuffer';
  bufferedAmount = 0;

  send(_data: string): void {}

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
  readonly id: string;
  enabled = true;
  readyState: MediaStreamTrackState = 'live';
  stopped = false;

  constructor(kind: 'audio' | 'video', id = 'track-1') {
    this.kind = kind;
    this.id = id;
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
}

function makeFakeFetch(): typeof fetch {
  return vi.fn(async () => {
    return new Response(
      JSON.stringify({
        interactionId: 'int-reconnect-1',
        model: 'gemini-live-duplex-1',
        sessionToken: 'tok-1',
        answerSdp: 'v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\n',
      }),
      { status: 200, headers: { 'Content-Type': 'application/json' } },
    );
  }) as unknown as typeof fetch;
}

describe('Wave 2: Auto-reconnect with backoff & resumption (livebridge-mg5.1)', () => {
  it('computes jittered exponential backoff delays with cap and classifies close codes', () => {
    const policy = resolveReconnectPolicy({
      maxAttempts: 5,
      initialDelayMs: 100,
      maxDelayMs: 500,
      backoffMultiplier: 2,
      jitterRatio: 0.2,
      random: () => 0.5, // zero jitter offset
    });
    expect(computeReconnectDelayMs(1, policy)).toBe(100);
    expect(computeReconnectDelayMs(2, policy)).toBe(200);
    expect(computeReconnectDelayMs(3, policy)).toBe(400);
    expect(computeReconnectDelayMs(4, policy)).toBe(500);

    expect(isNonRetryableCloseCode(1000)).toBe(true);
    expect(isNonRetryableCloseCode(1007)).toBe(true);
    expect(isNonRetryableCloseCode(1008)).toBe(true);
    expect(isNonRetryableCloseCode(1009)).toBe(true);
    expect(isNonRetryableCloseCode(1006, 'Session limit reached')).toBe(true);
    expect(isNonRetryableCloseCode(1006, 'Abnormal closure')).toBe(false);
    expect(isNonRetryableCloseCode(1011, 'Server error')).toBe(false);
  });

  it('auto-reconnects a dropped WebRTC session with backoff and resets attempt counter on recovery', async () => {
    const pcs: FakePeerConnection[] = [];
    const events: ReconnectingEventDetail[] = [];
    const session = new LiveSession();
    session.addEventListener('reconnecting', (e) => {
      events.push((e as CustomEvent<ReconnectingEventDetail>).detail);
    });

    await session.connect({
      transport: 'webrtc',
      endpoint: '/api/live/duplex',
      reconnect: {
        maxAttempts: 3,
        initialDelayMs: 15,
        maxDelayMs: 50,
        jitterRatio: 0,
      },
      webrtc: {
        captureMic: false,
        fetch: makeFakeFetch(),
        createPeerConnection: () => {
          const pc = new FakePeerConnection();
          pcs.push(pc);
          return pc as unknown as RTCPeerConnection;
        },
      },
    });
    expect(pcs).toHaveLength(1);
    pcs[0].dc.open();
    expect(session.isConnected).toBe(true);

    // Simulate unexpected drop on first peer.
    pcs[0].dc.close();
    expect(session.isReconnecting).toBe(true);
    expect(session.agentState).toBe('reconnecting');
    expect(session.reconnectAttempt).toBe(1);
    expect(events).toHaveLength(1);
    expect(events[0].attempt).toBe(1);

    // Wait for backoff timer to dial second peer.
    await new Promise((r) => setTimeout(r, 60));
    expect(pcs).toHaveLength(2);
    pcs[1].dc.open();
    expect(session.isConnected).toBe(true);
    expect(session.isReconnecting).toBe(false);
    expect(session.reconnectAttempt).toBe(0);

    // User-initiated disconnect must not trigger reconnect.
    session.disconnect();
    expect(session.isReconnecting).toBe(false);
  });
});

describe('Wave 2: Media device enumeration & live switching (livebridge-mg5.2)', () => {
  it('enumerates categorized devices and live-switches WebRTC mic & speaker without dropping session', async () => {
    const fakeDevices: MediaDeviceInfo[] = [
      {
        deviceId: 'mic-1',
        groupId: 'g1',
        kind: 'audioinput',
        label: 'Built-in Mic',
        toJSON: () => ({}),
      },
      {
        deviceId: 'mic-2',
        groupId: 'g2',
        kind: 'audioinput',
        label: 'USB Mic',
        toJSON: () => ({}),
      },
      {
        deviceId: 'spk-1',
        groupId: 'g3',
        kind: 'audiooutput',
        label: 'Headphones',
        toJSON: () => ({}),
      },
      {
        deviceId: 'cam-1',
        groupId: 'g4',
        kind: 'videoinput',
        label: 'Webcam',
        toJSON: () => ({}),
      },
    ];
    if (navigator.mediaDevices) {
      vi.spyOn(navigator.mediaDevices, 'enumerateDevices').mockResolvedValue(
        fakeDevices,
      );
    }

    const snap = await listMediaDevices();
    expect(snap.audioInputs).toHaveLength(2);
    expect(snap.audioOutputs).toHaveLength(1);
    expect(snap.videoInputs).toHaveLength(1);

    const pc = new FakePeerConnection();
    const track1 = new FakeTrack('audio', 'mic-1');
    const track2 = new FakeTrack('audio', 'mic-2');
    const constraintsSeen: MediaStreamConstraints[] = [];
    const getUserMedia = vi.fn(async (c: MediaStreamConstraints) => {
      constraintsSeen.push(c);
      const t = constraintsSeen.length === 1 ? track1 : track2;
      return new FakeMediaStream([t]) as unknown as MediaStream;
    });
    const setSinkId = vi.fn(async (_id: string) => {});
    const audioEl = Object.assign(document.createElement('audio'), {
      setSinkId,
    });

    const session = new LiveSession();
    await session.connect({
      transport: 'webrtc',
      endpoint: '/api/live/duplex',
      webrtc: {
        captureMic: true,
        audioElement: audioEl,
        fetch: makeFakeFetch(),
        createPeerConnection: () => pc as unknown as RTCPeerConnection,
        getUserMedia,
      },
    });
    pc.dc.open();
    expect(session.isConnected).toBe(true);

    // Hot-swap microphone to mic-2 without dropping the session.
    const swapped = await session.setInputDevice('mic-2');
    expect(swapped).toBe(true);
    expect(session.isConnected).toBe(true);
    expect(session.selectedInputDeviceId).toBe('mic-2');
    expect(pc.audioSender.replaceTrack).toHaveBeenCalledWith(track2);
    expect(track1.stopped).toBe(true);
    expect(
      (constraintsSeen[1].audio as MediaTrackConstraints).deviceId,
    ).toEqual({ exact: 'mic-2' });

    // Switch output speaker via setSinkId.
    const sinkApplied = await session.setOutputDevice('spk-1');
    expect(sinkApplied).toBe(true);
    expect(setSinkId).toHaveBeenCalledWith('spk-1');

    // Select camera device.
    await session.setVideoDevice('cam-1');
    expect(session.selectedVideoDeviceId).toBe('cam-1');

    session.disconnect();
    vi.restoreAllMocks();
  });
});
