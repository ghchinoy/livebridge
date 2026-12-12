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
import { PcmPlayer } from '../pcm-player.js';

function createPcmBuffer(
  samples: number[],
  trailingByte?: number,
): ArrayBuffer {
  const byteLength = samples.length * 2 + (trailingByte === undefined ? 0 : 1);
  const buffer = new ArrayBuffer(byteLength);
  const view = new DataView(buffer);
  for (let i = 0; i < samples.length; i++) {
    view.setInt16(i * 2, samples[i], true);
  }
  if (trailingByte !== undefined) {
    view.setUint8(samples.length * 2, trailingByte);
  }
  return buffer;
}

describe('PcmPlayer', () => {
  const activePlayers: PcmPlayer[] = [];

  function trackPlayer(player: PcmPlayer): PcmPlayer {
    activePlayers.push(player);
    return player;
  }

  afterEach(() => {
    while (activePlayers.length > 0) {
      activePlayers.pop()?.destroy();
    }
    vi.restoreAllMocks();
  });

  it('converts boundary Int16 samples to exact Float32 values', () => {
    const player = trackPlayer(new PcmPlayer());
    player.init(24000);

    const ctx = player.context!;
    const createdBuffers: AudioBuffer[] = [];
    const origCreateBuffer = ctx.createBuffer.bind(ctx);
    vi.spyOn(ctx, 'createBuffer').mockImplementation(
      (channels, length, sampleRate) => {
        const buf = origCreateBuffer(channels, length, sampleRate);
        createdBuffers.push(buf);
        return buf;
      },
    );

    const samples = [-32768, -1, 0, 1, 32767];
    player.feed(createPcmBuffer(samples));

    expect(createdBuffers).toHaveLength(1);
    const buffer = createdBuffers[0];
    expect(buffer.numberOfChannels).toBe(1);
    expect(buffer.length).toBe(samples.length);
    expect(buffer.sampleRate).toBe(24000);

    const channelData = buffer.getChannelData(0);
    expect(channelData[0]).toBe(-1);
    expect(channelData[1]).toBe(Math.fround(-1 / 32768.0));
    expect(channelData[2]).toBe(0);
    expect(channelData[3]).toBe(Math.fround(1 / 32768.0));
    expect(channelData[4]).toBe(Math.fround(32767 / 32768.0));
  });

  it('truncates odd trailing bytes without throwing', () => {
    const player = trackPlayer(new PcmPlayer());
    player.init(24000);

    const ctx = player.context!;
    const createdBuffers: AudioBuffer[] = [];
    const origCreateBuffer = ctx.createBuffer.bind(ctx);
    vi.spyOn(ctx, 'createBuffer').mockImplementation(
      (channels, length, sampleRate) => {
        const buf = origCreateBuffer(channels, length, sampleRate);
        createdBuffers.push(buf);
        return buf;
      },
    );

    player.feed(createPcmBuffer([-32768, 32767], 0x7f));

    expect(createdBuffers).toHaveLength(1);
    const buffer = createdBuffers[0];
    expect(buffer.length).toBe(2);
    const channelData = buffer.getChannelData(0);
    expect(channelData[0]).toBe(-1);
    expect(channelData[1]).toBe(Math.fround(32767 / 32768.0));
  });

  it('ignores empty and 1-byte chunks without initializing AudioContext or firing callbacks', () => {
    const onStateChange = vi.fn();
    const onPlayingChange = vi.fn();
    const player = trackPlayer(
      new PcmPlayer({ onStateChange, onPlayingChange }),
    );

    player.feed(new ArrayBuffer(0));
    player.feed(new ArrayBuffer(1));

    expect(player.context).toBeNull();
    expect(player.hasReceivedAudio).toBe(false);
    expect(player.isPlaying).toBe(false);
    expect(onStateChange).not.toHaveBeenCalled();
    expect(onPlayingChange).not.toHaveBeenCalled();
  });

  it('tracks hasReceivedAudio and invokes onStateChange and onPlayingChange callbacks', () => {
    const onStateChange = vi.fn();
    const onPlayingChange = vi.fn();
    const player = trackPlayer(
      new PcmPlayer({ onStateChange, onPlayingChange }),
    );

    expect(player.hasReceivedAudio).toBe(false);
    expect(player.isPlaying).toBe(false);

    player.feed(createPcmBuffer([0, 16384, -16384, 32767]));

    expect(player.hasReceivedAudio).toBe(true);
    expect(player.isPlaying).toBe(true);
    // Called once for lazy init() and once when hasReceivedAudio flips true.
    expect(onStateChange).toHaveBeenCalledTimes(2);
    expect(onPlayingChange).toHaveBeenCalledTimes(1);
    expect(onPlayingChange).toHaveBeenLastCalledWith(true);

    // Feeding a second chunk while playing should not re-trigger hasReceivedAudio or onPlayingChange(true).
    player.feed(createPcmBuffer([100, -100]));
    expect(onStateChange).toHaveBeenCalledTimes(2);
    expect(onPlayingChange).toHaveBeenCalledTimes(1);

    player.flushAndInterrupt();
    expect(player.isPlaying).toBe(false);
    expect(onPlayingChange).toHaveBeenCalledTimes(2);
    expect(onPlayingChange).toHaveBeenLastCalledWith(false);
  });

  it('writes directly into AudioBuffer channel without temporary Float32Array allocation or channelData.set copy', () => {
    const player = trackPlayer(new PcmPlayer());
    player.init(24000);

    const ctx = player.context!;
    const origCreateBuffer = ctx.createBuffer.bind(ctx);
    let capturedChannelData: Float32Array | null = null;
    let channelSetSpy: ReturnType<typeof vi.spyOn> | null = null;

    vi.spyOn(ctx, 'createBuffer').mockImplementation(
      (channels, length, sampleRate) => {
        const buf = origCreateBuffer(channels, length, sampleRate);
        const channelData = buf.getChannelData(0);
        capturedChannelData = channelData;
        channelSetSpy = vi.spyOn(channelData, 'set');
        vi.spyOn(buf, 'getChannelData').mockReturnValue(channelData);
        return buf;
      },
    );

    const protoSetSpy = vi.spyOn(Float32Array.prototype, 'set');
    const OriginalFloat32Array = globalThis.Float32Array;
    let float32Allocations = 0;
    const TrackedFloat32Array = new Proxy(OriginalFloat32Array, {
      construct(target, args, newTarget) {
        float32Allocations++;
        return Reflect.construct(target, args, newTarget);
      },
    });
    vi.stubGlobal('Float32Array', TrackedFloat32Array);

    try {
      player.feed(createPcmBuffer([-32768, 0, 32767]));
    } finally {
      vi.unstubAllGlobals();
    }

    expect(float32Allocations).toBe(0);
    expect(channelSetSpy).not.toBeNull();
    expect(channelSetSpy).not.toHaveBeenCalled();
    expect(protoSetSpy).not.toHaveBeenCalled();
    expect(capturedChannelData).not.toBeNull();
    expect(capturedChannelData![0]).toBe(-1);
    expect(capturedChannelData![1]).toBe(0);
    expect(capturedChannelData![2]).toBe(Math.fround(32767 / 32768.0));
  });
});
