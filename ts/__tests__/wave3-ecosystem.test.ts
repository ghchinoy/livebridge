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

import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { describe, expect, it, vi } from 'vitest';
import { LiveSession } from '../index.js';
import {
  LiveSessionProvider,
  useLiveSession,
  useLiveSessionContext,
  type UseLiveSessionResult,
} from '../react/index.js';

class FakeDataChannel extends EventTarget {
  readyState: RTCDataChannelState = 'connecting';
  binaryType: BinaryType = 'arraybuffer';
  bufferedAmount = 0;
  send(_data: string): void {}
  open(): void {
    this.readyState = 'open';
    this.dispatchEvent(new Event('open'));
  }
}

class FakePeerConnection extends EventTarget {
  iceGatheringState: RTCIceGatheringState = 'complete';
  connectionState: RTCPeerConnectionState = 'connected';
  localDescription: RTCSessionDescriptionInit | null = null;
  remoteDescription: RTCSessionDescriptionInit | null = null;
  sctp = { maxMessageSize: 65536 };
  dc = new FakeDataChannel();
  statsEntries: Array<Record<string, unknown>> = [];

  createDataChannel(): RTCDataChannel {
    return this.dc as unknown as RTCDataChannel;
  }
  addTransceiver(): RTCRtpTransceiver {
    return {
      sender: { replaceTrack: vi.fn(async () => {}) },
    } as unknown as RTCRtpTransceiver;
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
  async getStats(): Promise<RTCStatsReport> {
    const entries = this.statsEntries;
    return {
      forEach: (cb: (val: Record<string, unknown>) => void) => {
        for (const e of entries) cb(e);
      },
    } as unknown as RTCStatsReport;
  }
  close(): void {
    this.connectionState = 'closed';
  }
}

function makeFakeFetch(): typeof fetch {
  return vi.fn(async () => {
    return new Response(
      JSON.stringify({
        interactionId: 'int-stats-1',
        model: 'gemini-live-duplex-1',
        sessionToken: 'tok-1',
        answerSdp: 'v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\n',
      }),
      { status: 200, headers: { 'Content-Type': 'application/json' } },
    );
  }) as unknown as typeof fetch;
}

describe('Wave 3: @ghchinoy/livebridge/react hooks & provider (livebridge-7ar.1)', () => {
  it('shares reactive LiveSession state via LiveSessionProvider and cleans up on unmount', async () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);

    let captured: UseLiveSessionResult | null = null;
    function Consumer() {
      const ctx = useLiveSessionContext();
      captured = ctx;
      return createElement(
        'div',
        { 'data-testid': 'status' },
        `${ctx.agentState}:${ctx.isMuted ? 'muted' : 'unmuted'}`,
      );
    }

    await act(async () => {
      root.render(
        createElement(
          LiveSessionProvider,
          { init: { mode: 'audio' } },
          createElement(Consumer),
        ),
      );
    });

    expect(captured).not.toBeNull();
    expect(container.textContent).toBe('disconnected:unmuted');

    // Mutating mute state triggers reactive React re-render.
    await act(async () => {
      captured!.setMuted(true);
    });
    expect(container.textContent).toBe('disconnected:muted');

    // Unmounting calls session.disconnect() cleanly.
    const disconnectSpy = vi.spyOn(captured!.session, 'disconnect');
    await act(async () => {
      root.unmount();
    });
    expect(disconnectSpy).toHaveBeenCalledTimes(1);
    container.remove();
  });

  it('useLiveSession works standalone and exposes all state & actions', async () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);
    let hookResult: UseLiveSessionResult | null = null;

    function Standalone() {
      hookResult = useLiveSession({ mode: 'audio' });
      return createElement('span', null, hookResult.status);
    }

    await act(async () => {
      root.render(createElement(Standalone));
    });
    expect(hookResult).not.toBeNull();
    expect(hookResult!.status).toBe('Idle');
    expect(hookResult!.agentState).toBe('disconnected');

    await act(async () => {
      root.unmount();
    });
    container.remove();
  });
});

describe('Wave 3: On-demand WebRTC connection quality stats (livebridge-7ar.1)', () => {
  it('derives excellent, good, and poor quality tiers from pc.getStats() without background timers', async () => {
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

    // Excellent: 45 ms RTT, 8 ms jitter, 0% loss
    pc.statsEntries = [
      {
        type: 'candidate-pair',
        state: 'succeeded',
        nominated: true,
        currentRoundTripTime: 0.045,
      },
      {
        type: 'inbound-rtp',
        kind: 'audio',
        jitter: 0.008,
        packetsReceived: 1000,
        packetsLost: 0,
      },
    ];
    const excellent = await session.getConnectionStats();
    expect(excellent?.quality).toBe('excellent');
    expect(excellent?.rttMs).toBe(45);
    expect(excellent?.jitterMs).toBe(8);
    expect(excellent?.packetLossRatio).toBe(0);

    // Good: 240 ms RTT
    pc.statsEntries[0].currentRoundTripTime = 0.24;
    const good = await session.getConnectionStats();
    expect(good?.quality).toBe('good');

    // Poor: 10% packet loss
    pc.statsEntries[1].packetsLost = 111;
    const poor = await session.getConnectionStats();
    expect(poor?.quality).toBe('poor');
    expect(poor?.packetLossRatio).toBeGreaterThan(0.05);

    session.disconnect();
  });
});
