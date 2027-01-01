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

/** Categorized snapshot of available browser media input and output devices. */
export interface MediaDeviceSnapshot {
  audioInputs: MediaDeviceInfo[];
  audioOutputs: MediaDeviceInfo[];
  videoInputs: MediaDeviceInfo[];
}

/**
 * Enumerates available microphones, speakers, and cameras via
 * `navigator.mediaDevices.enumerateDevices()`. Returns empty lists when media
 * device enumeration is unavailable.
 */
export async function listMediaDevices(): Promise<MediaDeviceSnapshot> {
  if (
    typeof navigator === 'undefined' ||
    !navigator.mediaDevices ||
    typeof navigator.mediaDevices.enumerateDevices !== 'function'
  ) {
    return { audioInputs: [], audioOutputs: [], videoInputs: [] };
  }
  const all = await navigator.mediaDevices.enumerateDevices();
  return {
    audioInputs: all.filter((d) => d.kind === 'audioinput'),
    audioOutputs: all.filter((d) => d.kind === 'audiooutput'),
    videoInputs: all.filter((d) => d.kind === 'videoinput'),
  };
}

/**
 * Subscribes to hot-plug `devicechange` events on `navigator.mediaDevices` and
 * invokes `onChange` with a fresh `MediaDeviceSnapshot`. Returns a cleanup
 * function to remove the listener.
 */
export function watchMediaDevices(
  onChange: (snapshot: MediaDeviceSnapshot) => void,
): () => void {
  if (
    typeof navigator === 'undefined' ||
    !navigator.mediaDevices ||
    typeof navigator.mediaDevices.addEventListener !== 'function'
  ) {
    return () => {};
  }
  const handleChange = (): void => {
    void listMediaDevices()
      .then((snap) => onChange(snap))
      .catch(() => {});
  };
  navigator.mediaDevices.addEventListener('devicechange', handleChange);
  return () => {
    navigator.mediaDevices?.removeEventListener('devicechange', handleChange);
  };
}

interface SinkIdTarget {
  setSinkId?: (sinkId: string) => Promise<void>;
}

/**
 * Applies an audio output `deviceId` via `setSinkId()` on an `HTMLMediaElement`
 * or `AudioContext` when supported by the browser. Returns `true` when applied,
 * `false` when `setSinkId` is unavailable.
 */
export async function applyAudioSinkId(
  target: SinkIdTarget | null | undefined,
  deviceId: string,
): Promise<boolean> {
  if (!target || typeof target.setSinkId !== 'function') {
    return false;
  }
  await target.setSinkId(deviceId);
  return true;
}
