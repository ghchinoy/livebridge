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

import { afterEach, describe, expect, it, vi } from 'vitest';
import { server } from 'vitest/browser';
import { LiveSession, syncTranscriptLog, getSpeakerLabel } from '../index.js';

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

async function waitFor(
  predicate: () => boolean,
  timeoutMs = 2000,
): Promise<void> {
  const deadline = performance.now() + timeoutMs;
  while (performance.now() < deadline) {
    if (predicate()) return;
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
  throw new Error('Timed out waiting for condition');
}

async function mountManagedAgentPage(): Promise<void> {
  const rawHtml = await server.commands.readFile(
    'examples/06-managed-agent/index.html',
  );
  const parsed = new DOMParser().parseFromString(rawHtml, 'text/html');

  const scriptEl = parsed.querySelector('script[type="module"]');
  expect(scriptEl).not.toBeNull();
  const scriptSrc = scriptEl!.textContent ?? '';
  expect(scriptSrc).toContain(
    "import { LiveSession, syncTranscriptLog, getSpeakerLabel } from '/livebridge.js';",
  );

  // Remove the inline module script before mounting DOM, then execute it
  // against the real LiveSession, syncTranscriptLog, and getSpeakerLabel exports from this repo.
  scriptEl!.remove();
  document.body.innerHTML = parsed.body.innerHTML;

  const runnableSrc = scriptSrc.replace(
    /^\s*import\s+\{\s*LiveSession\s*,\s*syncTranscriptLog\s*,\s*getSpeakerLabel\s*\}\s+from\s+['"]\/livebridge\.js['"];?\s*$/m,
    '',
  );
  const run = new Function(
    'LiveSession',
    'syncTranscriptLog',
    'getSpeakerLabel',
    runnableSrc,
  ) as (
    ctor: typeof LiveSession,
    syncFn: typeof syncTranscriptLog,
    labelFn: typeof getSpeakerLabel,
  ) => void;
  run(LiveSession, syncTranscriptLog, getSpeakerLabel);
}

class FakeAudioContext {
  state: AudioContextState = 'running';
  currentTime = 0;
  destination = {};
  audioWorklet = {
    addModule: async (): Promise<void> => {},
  };
  createAnalyser(): {
    fftSize: number;
    smoothingTimeConstant: number;
    connect: () => void;
    disconnect: () => void;
  } {
    return {
      fftSize: 256,
      smoothingTimeConstant: 0.8,
      connect: () => {},
      disconnect: () => {},
    };
  }
  createGain(): {
    gain: { value: number };
    connect: () => void;
    disconnect: () => void;
  } {
    return {
      gain: { value: 1 },
      connect: () => {},
      disconnect: () => {},
    };
  }
  createMediaStreamSource(): { connect: () => void } {
    return { connect: () => {} };
  }
  async resume(): Promise<void> {
    this.state = 'running';
  }
  async close(): Promise<void> {
    this.state = 'closed';
  }
}

class FakeAudioWorkletNode {
  port: { onmessage: ((ev: MessageEvent) => void) | null } = {
    onmessage: null,
  };
  disconnect(): void {}
}

describe('examples/06-managed-agent/index.html', () => {
  const RealWS = globalThis.WebSocket;
  const RealAudioContext = globalThis.AudioContext;
  const RealAudioWorkletNode = globalThis.AudioWorkletNode;

  afterEach(() => {
    vi.restoreAllMocks();
    (globalThis as unknown as { WebSocket: typeof WebSocket }).WebSocket =
      RealWS;
    (
      globalThis as unknown as { AudioContext: typeof AudioContext }
    ).AudioContext = RealAudioContext;
    (
      globalThis as unknown as { AudioWorkletNode: typeof AudioWorkletNode }
    ).AudioWorkletNode = RealAudioWorkletNode;
    MockWebSocket.instances = [];
    document.body.innerHTML = '';
  });

  it('wires LiveSession change events, mic toggling, transcripts, sandbox frames, and reconnect reset', async () => {
    MockWebSocket.instances = [];
    (globalThis as unknown as { WebSocket: typeof MockWebSocket }).WebSocket =
      MockWebSocket;
    (
      globalThis as unknown as { AudioContext: typeof FakeAudioContext }
    ).AudioContext = FakeAudioContext;
    (
      globalThis as unknown as {
        AudioWorkletNode: typeof FakeAudioWorkletNode;
      }
    ).AudioWorkletNode = FakeAudioWorkletNode;

    const getUserMediaSpy = vi
      .spyOn(navigator.mediaDevices, 'getUserMedia')
      .mockImplementation(
        async () =>
          ({
            getTracks: () => [{ stop: vi.fn() }],
          }) as unknown as MediaStream,
      );

    await mountManagedAgentPage();

    const status = document.getElementById('status') as HTMLElement;
    const startBtn = document.getElementById('start') as HTMLButtonElement;
    const micBtn = document.getElementById('mic') as HTMLButtonElement;
    const endBtn = document.getElementById('end') as HTMLButtonElement;
    const sendBtn = document.getElementById('send') as HTMLButtonElement;
    const transcript = document.getElementById('transcript') as HTMLElement;
    const artifacts = document.getElementById('artifacts') as HTMLElement;
    const textForm = document.getElementById('text-form') as HTMLFormElement;
    const textInput = document.getElementById('text-input') as HTMLInputElement;

    // Initial idle state.
    expect(status.textContent).toBe('Idle');
    expect(startBtn.disabled).toBe(false);
    expect(micBtn.disabled).toBe(true);
    expect(endBtn.disabled).toBe(true);
    expect(sendBtn.disabled).toBe(true);

    // Submitting text while disconnected should not clear the input.
    textInput.value = 'still waiting';
    textForm.dispatchEvent(
      new Event('submit', { bubbles: true, cancelable: true }),
    );
    expect(textInput.value).toBe('still waiting');

    // Start Voice -> Connecting... -> Connected.
    startBtn.click();
    expect(status.textContent).toBe('Connecting...');
    expect(startBtn.disabled).toBe(true);

    await waitFor(() => MockWebSocket.instances.length === 1);
    const ws = MockWebSocket.instances[0];
    expect(ws.url).toMatch(/\/ws\/live$/);
    ws.open();

    expect(status.textContent).toBe('Connected');
    expect(startBtn.disabled).toBe(true);
    expect(micBtn.disabled).toBe(false);
    expect(endBtn.disabled).toBe(false);
    expect(sendBtn.disabled).toBe(false);

    // session_info updates status with model name and gates mic recording on.
    ws.emitJson({
      type: 'session_info',
      mode: 'audio',
      model: 'gemini-3.8-live',
    });
    expect(status.textContent).toBe('Connected · gemini-3.8-live');

    await waitFor(() => getUserMediaSpy.mock.calls.length === 1);
    await waitFor(() => micBtn.textContent === 'Mute Mic');

    // Toggle mic off and back on via session.toggleMic().
    micBtn.click();
    await waitFor(() => micBtn.textContent === 'Unmute Mic');
    micBtn.click();
    await waitFor(() => micBtn.textContent === 'Mute Mic');
    expect(getUserMediaSpy).toHaveBeenCalledTimes(2);

    // Send text while connected: transmits frame and clears input.
    textInput.value = 'Plot a sine wave';
    textForm.dispatchEvent(
      new Event('submit', { bubbles: true, cancelable: true }),
    );
    expect(textInput.value).toBe('');
    expect(
      ws.sent.some((raw) => {
        const msg = JSON.parse(raw) as Record<string, unknown>;
        return msg.type === 'text' && msg.data === 'Plot a sine wave';
      }),
    ).toBe(true);

    // Receive sandbox_step and sandbox_artifact custom frames.
    ws.emitJson({
      type: 'sandbox_step',
      jobId: 'ag-1',
      kind: 'queued',
      detail: 'Dispatching task to antigravity-preview-09-2026',
    });
    ws.emitJson({
      type: 'sandbox_step',
      jobId: 'ag-1',
      kind: 'running',
      detail: 'Running Python',
    });
    ws.emitJson({
      type: 'sandbox_artifact',
      id: 'art-1',
      jobId: 'ag-1',
      path: 'sine.png',
      mimeType: 'image/png',
      url: '/api/artifacts/art-1',
    });

    // Subsequent transcript updates must preserve sandbox_step rows.
    ws.emitJson({
      type: 'output_transcript',
      text: 'Here is your sine wave chart.',
      finished: true,
    });

    const turns = Array.from(transcript.querySelectorAll('.turn'));
    expect(
      turns.map((node) => ({
        cls: node.className,
        speaker: node.querySelector('.turn-speaker')?.textContent,
        text: node.querySelector('.turn-text')?.textContent,
      })),
    ).toEqual([
      { cls: 'turn user', speaker: 'You', text: 'Plot a sine wave' },
      {
        cls: 'turn sandbox',
        speaker: 'Tool',
        text: '[queued] Dispatching task to antigravity-preview-09-2026',
      },
      {
        cls: 'turn sandbox',
        speaker: 'Tool',
        text: '[running] Running Python',
      },
      {
        cls: 'turn assistant',
        speaker: 'Assistant',
        text: 'Here is your sine wave chart.',
      },
    ]);

    const imgs = Array.from(artifacts.querySelectorAll('img'));
    expect(imgs).toHaveLength(1);
    expect(imgs[0].getAttribute('src')).toBe('/api/artifacts/art-1');
    expect(imgs[0].alt).toBe('sine.png');

    // End Session -> terminating -> closed -> controls reset.
    endBtn.click();
    expect(endBtn.disabled).toBe(true);
    expect(micBtn.disabled).toBe(true);
    expect(sendBtn.disabled).toBe(true);

    ws.close(1000, 'Session terminated');
    expect(startBtn.disabled).toBe(false);
    expect(micBtn.disabled).toBe(true);
    expect(micBtn.textContent).toBe('Unmute Mic');
    expect(endBtn.disabled).toBe(true);
    expect(sendBtn.disabled).toBe(true);

    // Reconnecting clears previous artifacts and sandbox step entries.
    startBtn.click();
    expect(artifacts.querySelectorAll('img')).toHaveLength(0);
    expect(transcript.querySelectorAll('.turn.sandbox')).toHaveLength(0);
    await waitFor(() => MockWebSocket.instances.length === 2);
    MockWebSocket.instances[1].close(1000, 'Done');
  });
});
