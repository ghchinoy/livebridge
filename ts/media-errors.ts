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

/**
 * Typed media/device error categories enabling applications to show targeted
 * recovery UI without parsing raw browser exception strings.
 */
export type MediaErrorCode =
  | 'permission-denied'
  | 'device-not-found'
  | 'device-in-use'
  | 'autoplay-blocked'
  | 'insecure-context'
  | 'overconstrained'
  | 'unsupported'
  | 'unknown';

export type MediaErrorSource = 'mic' | 'camera' | 'screen' | 'audio' | 'video';

export interface LiveMediaError {
  source: MediaErrorSource;
  code: MediaErrorCode;
  message: string;
  cause?: unknown;
}

const SOURCE_LABELS: Record<MediaErrorSource, string> = {
  mic: 'Microphone',
  camera: 'Camera',
  screen: 'Screen share',
  audio: 'Audio playback',
  video: 'Video playback',
};

/**
 * Classifies a browser media/device/autoplay error into a typed
 * `LiveMediaError` with a plain-language recovery message.
 */
export function classifyMediaError(
  err: unknown,
  source: MediaErrorSource = 'mic',
): LiveMediaError {
  const label = SOURCE_LABELS[source] ?? 'Media';
  const name =
    err && typeof err === 'object' && 'name' in err
      ? String((err as { name?: unknown }).name ?? '')
      : '';
  const rawMessage =
    err instanceof Error
      ? err.message
      : typeof err === 'string'
        ? err
        : String(err ?? '');
  const lowerMsg = rawMessage.toLowerCase();

  if (
    (source === 'audio' || source === 'video') &&
    (name === 'NotAllowedError' || lowerMsg.includes('autoplay'))
  ) {
    return {
      source,
      code: 'autoplay-blocked',
      message: `${label} was blocked by browser autoplay rules. Click or tap the page to enable audio.`,
      cause: err,
    };
  }

  if (
    name === 'SecurityError' ||
    (typeof globalThis !== 'undefined' &&
      'isSecureContext' in globalThis &&
      globalThis.isSecureContext === false &&
      (source === 'mic' || source === 'camera' || source === 'screen'))
  ) {
    return {
      source,
      code: 'insecure-context',
      message: `${label} requires HTTPS or localhost.`,
      cause: err,
    };
  }

  switch (name) {
    case 'NotAllowedError':
    case 'PermissionDeniedError':
      return {
        source,
        code: 'permission-denied',
        message: `${label} permission was denied. Allow access in your browser site settings and try again.`,
        cause: err,
      };
    case 'NotFoundError':
    case 'DevicesNotFoundError':
      return {
        source,
        code: 'device-not-found',
        message: `No ${label.toLowerCase()} device was found. Connect a device and try again.`,
        cause: err,
      };
    case 'NotReadableError':
    case 'TrackStartError':
    case 'AbortError':
      return {
        source,
        code: 'device-in-use',
        message: `${label} is unavailable or already in use by another app.`,
        cause: err,
      };
    case 'OverconstrainedError':
    case 'ConstraintNotSatisfiedError':
      return {
        source,
        code: 'overconstrained',
        message: `Selected ${label.toLowerCase()} does not support the requested settings.`,
        cause: err,
      };
    case 'NotSupportedError':
    case 'TypeError':
      if (
        name === 'NotSupportedError' ||
        lowerMsg.includes('mediadevices') ||
        lowerMsg.includes('getusermedia') ||
        lowerMsg.includes('getdisplaymedia') ||
        lowerMsg.includes('setsinkid') ||
        lowerMsg.includes('mediasource')
      ) {
        return {
          source,
          code: 'unsupported',
          message: `${label} is not supported in this browser.`,
          cause: err,
        };
      }
      break;
    default:
      break;
  }

  return {
    source,
    code: 'unknown',
    message: rawMessage
      ? `${label} error: ${rawMessage}`
      : `${label} access failed.`,
    cause: err,
  };
}
