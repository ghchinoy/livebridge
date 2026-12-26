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

import type { DuplexSteeringLevel } from './live-session.js';

const PRESET_AVATAR_CDN_BASE =
  'https://www.gstatic.com/pantheon/images/aiplatform/vertex_ai_studio/avatars';

/**
 * Canonical Gemini Live model identifiers mirroring Go `livebridge.Model*`
 * constants across Vertex AI (`v1beta1`) and the Gemini Developer API (`v1beta`).
 */
/** Canonical Gemini 3.8 Live model ID (Vertex AI default, supports `ModeAvatar`). */
export const MODEL_GEMINI_3_8_LIVE = 'gemini-3.8-live';
/** Canonical Gemini Live 1 model ID (Gemini Developer API default). */
export const MODEL_GEMINI_LIVE_1 = 'gemini-live-1';
/** Canonical full-duplex WebRTC Live Interactions model ID. */
export const MODEL_GEMINI_LIVE_DUPLEX_1 = 'gemini-live-duplex-1';
/** Canonical Gemini 4 Live model ID. */
export const MODEL_GEMINI_4_LIVE = 'gemini-4-live';

/** Default Bidi Live model on Vertex AI (`v1beta1`, supports `ModeAvatar`). */
export const DEFAULT_VERTEX_AI_MODEL = MODEL_GEMINI_3_8_LIVE;
/** Default Bidi Live model on the Gemini Developer API (`v1beta`). */
export const DEFAULT_GEMINI_API_MODEL = MODEL_GEMINI_LIVE_1;
/** Backwards-compatible cross-endpoint default Live model. */
export const DEFAULT_MODEL = DEFAULT_VERTEX_AI_MODEL;

/**
 * Built-in Gemini Live talking avatar preset identifiers accepted by
 * `AvatarConfig.avatarName` (distinct from `PREBUILT_VOICES`).
 */
export const PRESET_AVATARS = [
  'Ben',
  'Carmen',
  'Ingrid',
  'Jay',
  'Kai',
  'Kira',
  'Leo',
  'Paul',
  'Piper',
  'Sam',
  'Vera',
] as const;

/** Union of built-in Gemini Live talking avatar preset names. */
export type PresetAvatarName = (typeof PRESET_AVATARS)[number];

/**
 * Gemini Live prebuilt speech voice identifiers accepted by `voiceName`.
 */
export const PREBUILT_VOICES = [
  'Achernar',
  'Achird',
  'Algenib',
  'Algieba',
  'Alnilam',
  'Aoede',
  'Autonoe',
  'Callirrhoe',
  'Charon',
  'Despina',
  'Enceladus',
  'Erinome',
  'Fenrir',
  'Gacrux',
  'Iapetus',
  'Kore',
  'Laomedeia',
  'Leda',
  'Orus',
  'Puck',
  'Pulcherrima',
  'Rasalgethi',
  'Sadachbia',
  'Sadaltager',
  'Schedar',
  'Sulafat',
  'Umbriel',
  'Vindemiatrix',
  'Zephyr',
  'Zubenelgenubi',
] as const;

/** Union of Gemini Live prebuilt speech voice names. */
export type PrebuiltVoiceName = (typeof PREBUILT_VOICES)[number];

/**
 * Recommended companion `voiceName` for each built-in `PresetAvatarName`.
 */
export const PRESET_AVATAR_VOICES: Readonly<
  Record<PresetAvatarName, PrebuiltVoiceName>
> = {
  Ben: 'Puck',
  Carmen: 'Laomedeia',
  Ingrid: 'Kore',
  Jay: 'Puck',
  Kai: 'Fenrir',
  Kira: 'Aoede',
  Leo: 'Orus',
  Paul: 'Charon',
  Piper: 'Autonoe',
  Sam: 'Schedar',
  Vera: 'Erinome',
};

/** Type guard returning true when `name` matches a built-in `PRESET_AVATARS` entry. */
export function isPresetAvatar(name: string): name is PresetAvatarName {
  return (PRESET_AVATARS as readonly string[]).includes(name.trim());
}

/** Type guard returning true when `name` matches a `PREBUILT_VOICES` entry. */
export function isPrebuiltVoice(name: string): name is PrebuiltVoiceName {
  return (PREBUILT_VOICES as readonly string[]).includes(name.trim());
}

/** Returns the recommended prebuilt `voiceName` for a built-in preset avatar, or `""`. */
export function defaultVoiceForAvatar(avatarName: string): string {
  return (
    (PRESET_AVATAR_VOICES as Readonly<Record<string, string>>)[
      avatarName.trim()
    ] ?? ''
  );
}

/** Returns the static portrait preview CDN URL for a built-in preset avatar name. */
export function presetAvatarImageUrl(name: string): string {
  const key = name.trim().toLowerCase();
  const file = key === 'carmen' ? 'carmen_2.png' : `${key}.png`;
  return `${PRESET_AVATAR_CDN_BASE}/${file}`;
}

/** Named `(backchannel, interruption)` steering pair matching `LiveSessionDuplexOptions`. */
export interface DuplexSteeringPreset {
  readonly backchannel: Exclude<DuplexSteeringLevel, ''>;
  readonly interruption: Exclude<DuplexSteeringLevel, ''>;
}

/**
 * Empirically validated persona presets for `gemini-live-duplex-1` steering.
 *
 * - `responsiveAssistant` (`BC=LOW, INT=HIGH`): fastest barge-in stop latency
 *   (~752–973 ms) with zero false interrupts and no mid-prompt chatter.
 * - `storyteller` (`BC=HIGH, INT=LOW`): strongest sustained narration
 *   continuity with warm backchannels and passive recall of overlapping speech.
 * - `quietListener` (`BC=LOW, INT=LOW`): silent while the user speaks; waits
 *   for turn completion.
 * - `collaborativePair` (`BC=HIGH, INT=HIGH`): active backchannels and
 *   proactive mid-sentence collaboration (higher barge-in latency vs
 *   `responsiveAssistant`).
 */
export const DUPLEX_PRESETS = Object.freeze({
  responsiveAssistant: Object.freeze({
    backchannel: 'LOW',
    interruption: 'HIGH',
  }),
  storyteller: Object.freeze({
    backchannel: 'HIGH',
    interruption: 'LOW',
  }),
  quietListener: Object.freeze({
    backchannel: 'LOW',
    interruption: 'LOW',
  }),
  collaborativePair: Object.freeze({
    backchannel: 'HIGH',
    interruption: 'HIGH',
  }),
} as const satisfies Record<string, DuplexSteeringPreset>);

/** Named key in `DUPLEX_PRESETS`. */
export type DuplexPresetName = keyof typeof DUPLEX_PRESETS;
