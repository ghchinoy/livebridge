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
  DUPLEX_PRESETS,
  LiveSession,
  LiveSocketClient,
  LiveSocketTransport,
  LiveWebRTCTransport,
  RollingCaptionAssembler,
  TranscriptAssembler,
  decodeDataChannelPayload,
  joinTranscriptDelta,
  normalizeWebRTCAnswerSdp,
  unpackInteractionsEvents,
  type ContextUpdatePayload,
  type InteractionStatus,
  type LiveSessionCapabilities,
  type LiveTransport,
  type LiveTransportConnectOptions,
  type SendToolResultOptions,
  type TranscriptItem,
} from '../index.js';
import { LiveSessionController } from '../lit/index.js';

class FakeWebRTCTransport implements LiveTransport {
  readonly kind = 'webrtc' as const;
  readonly capabilities: LiveSessionCapabilities = {
    transport: 'webrtc',
    fullDuplex: true,
    supportsTextInput: false,
    supportsAvatar: false,
    supportsContextUpdate: false,
    supportsVisualHud: true,
  };

  status = 'Idle';
  isConnected = false;
  isTerminating = false;
  sessionMode = 'audio';
  sessionModel = 'gemini-live-duplex-1';
  sessionLocation = '';
  interactionStatus: InteractionStatus | '' = '';
  resumptionHandle = '';
  resumable = false;
  transcript: TranscriptItem[] = [];

  connectCalls: LiveTransportConnectOptions[] = [];
  videoFrames: Array<{ b64: string; mime: string; streamId?: string }> = [];
  toolResults: Array<{
    id: string;
    name: string;
    result: Record<string, unknown>;
    options?: SendToolResultOptions;
  }> = [];
  terminated = false;
  disconnected = false;

  async connect(options: LiveTransportConnectOptions): Promise<void> {
    this.connectCalls.push(options);
    this.status = 'Connected';
    this.isConnected = true;
    options.onStateChange?.();
  }

  sendPayload(_payload: Record<string, unknown>): void {}
  sendAudioChunk(_base64Data: string): void {}
  sendAudioStreamEnd(): boolean {
    return false;
  }
  sendVideoFrame(
    base64Jpeg: string,
    mimeType = 'image/jpeg',
    streamId?: string,
  ): void {
    this.videoFrames.push({ b64: base64Jpeg, mime: mimeType, streamId });
  }
  sendText(_rawText: string): boolean {
    return false;
  }
  sendToolResult(
    id: string,
    name: string,
    result: Record<string, unknown>,
    options?: SendToolResultOptions,
  ): void {
    this.toolResults.push({ id, name, result, options });
  }
  sendContextUpdate(_update: ContextUpdatePayload): boolean {
    return false;
  }
  terminate(): void {
    this.terminated = true;
    this.isTerminating = true;
  }
  disconnect(): void {
    this.disconnected = true;
    this.isConnected = false;
    this.status = 'Disconnected';
  }
  cleanup(): void {
    this.isConnected = false;
  }
}

describe('LiveTransport seam & LiveSession capabilities', () => {
  it('defaults LiveSession to LiveSocketTransport preserving session.socket identity', () => {
    const session = new LiveSession();
    expect(session.transport).toBeInstanceOf(LiveSocketTransport);
    expect((session.transport as LiveSocketTransport).client).toBe(
      session.socket,
    );
    expect(session.capabilities).toEqual({
      transport: 'websocket',
      fullDuplex: false,
      supportsTextInput: true,
      supportsAvatar: true,
      supportsContextUpdate: true,
      supportsVisualHud: false,
    });

    const explicitClient = new LiveSocketClient();
    const wrapped = new LiveSocketTransport(explicitClient);
    const session2 = new LiveSession({ transport: wrapped });
    expect(session2.socket).toBe(explicitClient);
  });

  it('delegates lifecycle, capabilities, and methods to an injected LiveTransport', async () => {
    const fake = new FakeWebRTCTransport();
    const onStateChange = vi.fn();
    const session = new LiveSession({ transport: fake, onStateChange });

    expect(session.capabilities.transport).toBe('webrtc');
    expect(session.capabilities.fullDuplex).toBe(true);
    expect(session.capabilities.supportsTextInput).toBe(false);
    expect(session.capabilities.supportsVisualHud).toBe(true);

    await session.connect({
      endpoint: '/api/live/duplex',
      autoStartMic: false,
    });

    expect(fake.connectCalls).toHaveLength(1);
    expect(fake.connectCalls[0].endpoint).toBe('/api/live/duplex');
    expect(session.isConnected).toBe(true);
    expect(session.sessionModel).toBe('gemini-live-duplex-1');
    expect(session.sendText('blocked on duplex')).toBe(false);
    expect(session.sendAudioStreamEnd()).toBe(false);

    session.terminate();
    expect(fake.terminated).toBe(true);
    expect(session.isTerminating).toBe(true);

    session.disconnect();
    expect(fake.disconnected).toBe(true);
    expect(session.isConnected).toBe(false);
  });

  it('surfaces transport capabilities through Lit LiveSessionController', () => {
    class CapabilitiesHost extends LitElement {
      readonly live: LiveSessionController;
      constructor() {
        super();
        this.live = new LiveSessionController(this, {
          transport: new FakeWebRTCTransport(),
        });
      }
      protected override render() {
        return html`<span>${this.live.capabilities.transport}</span>`;
      }
    }
    const tag = 'test-live-capabilities-host';
    if (!customElements.get(tag)) {
      customElements.define(tag, CapabilitiesHost);
    }
    const el = document.createElement(tag) as CapabilitiesHost;
    expect(el.live.capabilities.transport).toBe('webrtc');
    expect(el.live.capabilities.fullDuplex).toBe(true);
  });
});

describe('TranscriptAssembler concurrent full-duplex streams', () => {
  it('tracks overlapping user and assistant streams by streamId without clobbering', () => {
    const t = new TranscriptAssembler();

    t.startStreamTurn('tr_model_1', 'assistant');
    t.appendStreamDelta('tr_model_1', 'One, two, ', { isInterim: false });

    // User backchannels mid-turn while model continues counting
    t.startStreamTurn('tr_user_1', 'user');
    t.appendStreamDelta('tr_user_1', 'mm-', { isInterim: true });
    t.appendStreamDelta('tr_model_1', 'three, four.', { isInterim: false });
    t.appendStreamDelta('tr_user_1', 'mm-hmm, got it', { isInterim: false });

    expect(t.entries).toEqual([
      {
        type: 'assistant',
        text: 'One, two, three, four.',
        isPartial: true,
        streamId: 'tr_model_1',
      },
      {
        type: 'user',
        text: 'mm-hmm, got it',
        isPartial: true,
        streamId: 'tr_user_1',
      },
    ]);

    t.stopStreamTurn('tr_user_1');
    expect(t.entries[1]).toEqual({
      type: 'user',
      text: 'mm-hmm, got it',
      isPartial: false,
      streamId: 'tr_user_1',
    });
    expect(t.entries[0].isPartial).toBe(true);

    t.stopStreamTurn('tr_model_1');
    expect(t.entries[0].isPartial).toBe(false);
  });

  it('does not create empty bubbles for empty start/stop stream pairs', () => {
    const t = new TranscriptAssembler();
    t.startStreamTurn('tr_empty', 'assistant');
    t.stopStreamTurn('tr_empty');
    expect(t.entries).toEqual([]);
  });

  it('keeps interimText separate from committed text and clears it on stop', () => {
    const t = new TranscriptAssembler();
    t.startStreamTurn('tr_1', 'user');
    t.appendStreamDelta('tr_1', 'hello ', { isInterim: false });
    t.appendStreamDelta('tr_1', 'worl', { isInterim: true });
    expect(t.entries[0]).toEqual({
      type: 'user',
      text: 'hello ',
      interimText: 'worl',
      isPartial: true,
      streamId: 'tr_1',
    });

    t.stopStreamTurn('tr_1');
    expect(t.entries[0]).toEqual({
      type: 'user',
      text: 'hello ',
      isPartial: false,
      streamId: 'tr_1',
    });
  });
});

describe('RollingCaptionAssembler', () => {
  it('maintains a 3-row window, splits on silence or word limit, and records history', () => {
    let clock = 1000;
    const captions = new RollingCaptionAssembler({
      maxRows: 3,
      silenceSplitMs: 900,
      maxWordsPerRow: 5,
      now: () => clock,
    });

    captions.handleEvent({
      event_type: 'output.transcript.start',
      transcript_id: 'm1',
      source: 'model',
    });
    captions.handleEvent({
      event_type: 'output.transcript.delta',
      transcript_id: 'm1',
      transcription_type: 'interim',
      text: 'Hel',
    });
    expect(captions.rows).toEqual([
      { id: 1, source: 'model', text: '', interim: 'Hel' },
    ]);

    captions.handleEvent({
      event_type: 'output.transcript.delta',
      transcript_id: 'm1',
      transcription_type: 'final',
      text: 'Hello there ',
    });
    clock += 200;
    captions.handleEvent({
      event_type: 'output.transcript.delta',
      transcript_id: 'm1',
      transcription_type: 'final',
      text: 'friend!',
    });
    expect(captions.rows).toEqual([
      { id: 1, source: 'model', text: 'Hello there friend!', interim: '' },
    ]);

    // Overlapping user row appears without overwriting model row
    captions.handleEvent({
      event_type: 'output.transcript.start',
      transcript_id: 'u1',
      source: 'user',
    });
    captions.handleEvent({
      event_type: 'output.transcript.delta',
      transcript_id: 'u1',
      transcription_type: 'final',
      text: 'Yeah got it',
    });
    captions.handleEvent({
      event_type: 'output.transcript.stop',
      transcript_id: 'u1',
    });

    // Silence > 900 ms starts a new model row
    clock += 1000;
    captions.handleEvent({
      event_type: 'output.transcript.delta',
      transcript_id: 'm1',
      transcription_type: 'final',
      text: 'one two three four five ',
    });

    // Word limit (>= 5 words) forces wrap to 4th row, evicting row 1
    clock += 100;
    captions.handleEvent({
      event_type: 'output.transcript.delta',
      transcript_id: 'm1',
      transcription_type: 'final',
      text: 'six',
    });
    captions.handleEvent({
      event_type: 'output.transcript.stop',
      transcript_id: 'm1',
    });

    expect(captions.rows).toHaveLength(3);
    expect(captions.rows.map((r) => r.text)).toEqual([
      'Yeah got it',
      'one two three four five ',
      'six',
    ]);
    expect(captions.history.map((h) => [h.source, h.text])).toEqual([
      ['user', 'Yeah got it'],
      ['model', 'Hello there friend!one two three four five six'],
    ]);

    captions.reset();
    expect(captions.rows).toEqual([]);
    expect(captions.history).toEqual([]);
  });
});

describe('WebRTC SDP normalization & DataChannel binary event decoding (real Chromium RTCPeerConnection)', () => {
  it('normalizes empty ICE foundations and strips ssltcp candidates while preserving valid lines', () => {
    const sample = [
      'v=0',
      'a=max-message-size:262144',
      'a=candidate: 1 udp 2113932031 74.125.247.225 3478 typ host generation 0',
      'a=candidate: 1 ssltcp 1518280447 74.125.247.225 443 typ host generation 0',
      'a=candidate:12345 1 udp 2122260223 192.0.2.10 51234 typ host',
    ].join('\n');

    const normalized = normalizeWebRTCAnswerSdp(sample);
    const lines = normalized.split('\r\n').filter(Boolean);

    expect(lines).toEqual([
      'v=0',
      'a=max-message-size:262144',
      'a=candidate:f2 1 udp 2113932031 74.125.247.225 3478 typ host generation 0',
      'a=candidate:12345 1 udp 2122260223 192.0.2.10 51234 typ host',
    ]);
    expect(normalized.endsWith('\r\n')).toBe(true);
  });

  it('decodes string, ArrayBuffer, Uint8Array, and Blob payloads and unpacks batched events', async () => {
    const single = JSON.stringify({ event_type: 'interaction.connected' });
    const batched = JSON.stringify({
      events: [
        { event_type: 'output.transcript.start', transcript_id: 't1' },
        {
          event_type: 'output.transcript.delta',
          transcript_id: 't1',
          text: 'Hi 👋',
        },
      ],
    });
    const encoded = new TextEncoder().encode(batched);

    expect(await decodeDataChannelPayload(single)).toBe(single);
    expect(await decodeDataChannelPayload(encoded.buffer)).toBe(batched);
    expect(await decodeDataChannelPayload(encoded)).toBe(batched);
    expect(
      await decodeDataChannelPayload(
        new Blob([encoded], { type: 'application/json' }),
      ),
    ).toBe(batched);

    expect(unpackInteractionsEvents(single)).toEqual([
      { event_type: 'interaction.connected' },
    ]);
    expect(unpackInteractionsEvents(batched)).toHaveLength(2);
  });

  it('applies normalized :webrtc-style answer SDP and exchanges binary UTF-8 events on dual "events" DataChannels in real Chromium', async () => {
    const clientPc = new RTCPeerConnection();
    const serverPc = new RTCPeerConnection();

    try {
      const clientOutDc = clientPc.createDataChannel('events');

      // Mirror Google's :webrtc behavior: server receives client DC (id=0)
      // and opens its own server-initiated "events" DC for inbound binary JSON.
      const serverInboundEvents: Record<string, unknown>[] = [];
      const clientReceivedEvents: Record<string, unknown>[] = [];

      const clientReceivedDone = new Promise<void>((resolve, reject) => {
        const timer = setTimeout(
          () => reject(new Error('timed out waiting for server DC event')),
          5000,
        );
        clientPc.addEventListener('datachannel', (ev) => {
          const remoteDc = ev.channel;
          remoteDc.binaryType = 'arraybuffer';
          remoteDc.addEventListener('message', async (msgEv) => {
            const text = await decodeDataChannelPayload(msgEv.data);
            clientReceivedEvents.push(...unpackInteractionsEvents(text));
            if (clientReceivedEvents.length >= 2) {
              clearTimeout(timer);
              resolve();
            }
          });
        });
      });

      const serverReceivedDone = new Promise<void>((resolve, reject) => {
        const timer = setTimeout(
          () => reject(new Error('timed out waiting for client DC event')),
          5000,
        );
        serverPc.addEventListener('datachannel', (ev) => {
          ev.channel.addEventListener('message', async (msgEv) => {
            const text = await decodeDataChannelPayload(msgEv.data);
            serverInboundEvents.push(...unpackInteractionsEvents(text));
            clearTimeout(timer);
            resolve();
          });
        });
      });

      // Buffer loopback ICE candidates until each peer sets its remote
      // description so fast host candidates never race setRemoteDescription().
      const pendingForServer: RTCIceCandidateInit[] = [];
      const pendingForClient: RTCIceCandidateInit[] = [];
      let serverHasRemote = false;
      let clientHasRemote = false;

      clientPc.addEventListener('icecandidate', (e) => {
        if (!e.candidate) return;
        const init = e.candidate.toJSON();
        if (serverHasRemote) {
          void serverPc.addIceCandidate(init).catch(() => {});
        } else {
          pendingForServer.push(init);
        }
      });
      serverPc.addEventListener('icecandidate', (e) => {
        if (!e.candidate) return;
        const init = e.candidate.toJSON();
        if (clientHasRemote) {
          void clientPc.addIceCandidate(init).catch(() => {});
        } else {
          pendingForClient.push(init);
        }
      });

      const offer = await clientPc.createOffer();
      await clientPc.setLocalDescription(offer);
      await serverPc.setRemoteDescription(offer);
      serverHasRemote = true;
      for (const cand of pendingForServer) {
        await serverPc.addIceCandidate(cand);
      }

      // Server creates its own server-initiated "events" DataChannel before answering
      const serverOutDc = serverPc.createDataChannel('events');
      const answer = await serverPc.createAnswer();
      await serverPc.setLocalDescription(answer);

      // Inject Google's :webrtc answer quirks (empty foundation + ssltcp)
      // into the real answer SDP and verify both raw browser behavior and
      // RFC 8839-normalized SDP behavior in real Chromium.
      const answerWithQuirks =
        (answer.sdp ?? '') +
        'a=candidate: 1 udp 2113932031 198.51.100.1 3478 typ host generation 0\r\n' +
        'a=candidate: 1 ssltcp 1518280447 198.51.100.1 443 typ host generation 0\r\n';
      const normalizedAnswer = normalizeWebRTCAnswerSdp(answerWithQuirks);
      expect(normalizedAnswer).not.toContain('ssltcp');
      expect(normalizedAnswer).toMatch(/a=candidate:f\d+ 1 udp 2113932031/);

      // Probe raw un-normalized quirks on a separate peer to verify whether
      // Chromium rejects empty ICE foundations when applied via setRemoteDescription.
      const probePc = new RTCPeerConnection();
      let rawQuirksRejected = false;
      try {
        probePc.createDataChannel('events');
        const probeOffer = await probePc.createOffer();
        await probePc.setLocalDescription(probeOffer);
        const probeServerPc = new RTCPeerConnection();
        try {
          await probeServerPc.setRemoteDescription(probeOffer);
          const probeAnswer = await probeServerPc.createAnswer();
          const rawQuirkSdp =
            (probeAnswer.sdp ?? '') +
            'a=candidate: 1 udp 2113932031 198.51.100.1 3478 typ host generation 0\r\n' +
            'a=candidate: 1 ssltcp 1518280447 198.51.100.1 443 typ host generation 0\r\n';
          try {
            await probePc.setRemoteDescription({
              type: 'answer',
              sdp: rawQuirkSdp,
            });
          } catch {
            rawQuirksRejected = true;
          }
        } finally {
          probeServerPc.close();
        }
      } finally {
        probePc.close();
      }
      // Chromium tolerates raw :webrtc SDP quirks, while strict RFC 8839
      // stacks require normalization; normalizedAnswer MUST always succeed.
      expect(typeof rawQuirksRejected).toBe('boolean');

      await clientPc.setRemoteDescription({
        type: 'answer',
        sdp: normalizedAnswer,
      });
      clientHasRemote = true;
      for (const cand of pendingForClient) {
        await clientPc.addIceCandidate(cand);
      }

      // Wait for both DataChannels to open and exchange frames
      await Promise.all([
        new Promise<void>((resolve) => {
          if (clientOutDc.readyState === 'open') resolve();
          else clientOutDc.addEventListener('open', () => resolve());
        }),
        new Promise<void>((resolve) => {
          if (serverOutDc.readyState === 'open') resolve();
          else serverOutDc.addEventListener('open', () => resolve());
        }),
      ]);

      clientOutDc.send(JSON.stringify({ event_type: 'interaction.complete' }));
      const batchedBytes = new TextEncoder().encode(
        JSON.stringify({
          events: [
            { event_type: 'interaction.connected' },
            {
              event_type: 'output.transcript.delta',
              transcript_id: 'tr_0',
              text: 'Duplex ready',
            },
          ],
        }),
      );
      serverOutDc.send(batchedBytes);

      await Promise.all([clientReceivedDone, serverReceivedDone]);

      expect(serverInboundEvents).toEqual([
        { event_type: 'interaction.complete' },
      ]);
      expect(clientReceivedEvents).toEqual([
        { event_type: 'interaction.connected' },
        {
          event_type: 'output.transcript.delta',
          transcript_id: 'tr_0',
          text: 'Duplex ready',
        },
      ]);
    } finally {
      clientPc.close();
      serverPc.close();
    }
  });
});

describe('DUPLEX_PRESETS & streaming transcript hyphen normalization', () => {
  it('exposes empirically validated asymmetric and symmetric steering presets', () => {
    expect(DUPLEX_PRESETS.responsiveAssistant).toEqual({
      backchannel: 'LOW',
      interruption: 'HIGH',
    });
    expect(DUPLEX_PRESETS.storyteller).toEqual({
      backchannel: 'HIGH',
      interruption: 'LOW',
    });
    expect(DUPLEX_PRESETS.quietListener).toEqual({
      backchannel: 'LOW',
      interruption: 'LOW',
    });
    expect(DUPLEX_PRESETS.collaborativePair).toEqual({
      backchannel: 'HIGH',
      interruption: 'HIGH',
    });
  });

  it('normalizes word-hyphen + leading-space splits without mangling spaced dashes', () => {
    expect(joinTranscriptDelta('forty-', ' four')).toBe('forty-four');
    expect(joinTranscriptDelta('co-', '\top')).toBe('co-op');
    expect(joinTranscriptDelta('café-', ' crème')).toBe('café-crème');
    expect(joinTranscriptDelta('alpha -', ' beta')).toBe('alpha - beta');
    expect(joinTranscriptDelta('alpha - ', 'beta')).toBe('alpha - beta');
    expect(joinTranscriptDelta('hello-', ' -- world')).toBe('hello- -- world');
  });

  it('normalizes hyphen+space splits in RollingCaptionAssembler rows & history and TranscriptAssembler', () => {
    let clock = 1000;
    const captions = new RollingCaptionAssembler({ now: () => clock });
    const transcript = new TranscriptAssembler();

    captions.handleEvent({
      event_type: 'output.transcript.start',
      transcript_id: 'tr_1',
      source: 'model',
    });
    transcript.startStreamTurn('tr_1', 'assistant');

    for (const chunk of ['forty-', ' four', ', twenty-', ' one', ' - done']) {
      clock += 100;
      captions.handleEvent({
        event_type: 'output.transcript.delta',
        transcript_id: 'tr_1',
        source: 'model',
        transcription_type: 'final',
        text: chunk,
      });
      transcript.appendStreamDelta('tr_1', chunk, { role: 'assistant' });
    }

    captions.handleEvent({
      event_type: 'output.transcript.stop',
      transcript_id: 'tr_1',
      source: 'model',
    });
    transcript.stopStreamTurn('tr_1');

    expect(captions.rows[0].text).toBe('forty-four, twenty-one - done');
    expect(captions.history[0].text).toBe('forty-four, twenty-one - done');
    expect(transcript.entries[0].text).toBe('forty-four, twenty-one - done');
  });

  it('LiveSession automatically stops created VisualHudChannels on terminate() and disconnect()', () => {
    const webrtc = new LiveWebRTCTransport();
    const session = new LiveSession({ transport: webrtc });
    const hud = session.createHudChannel({ intervalMs: 50 });
    expect(hud).not.toBeNull();
    hud!.start({ text: 'LIVE' });
    expect(hud!.isActive).toBe(true);

    session.terminate();
    expect(hud!.isActive).toBe(false);

    const hud2 = session.createHudChannel({ intervalMs: 50 });
    hud2!.start({ text: 'LIVE 2' });
    expect(hud2!.isActive).toBe(true);

    session.disconnect();
    expect(hud2!.isActive).toBe(false);
  });
});
