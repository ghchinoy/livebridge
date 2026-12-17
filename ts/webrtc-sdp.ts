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

const UTF8_DECODER = new TextDecoder('utf-8');

/**
 * Normalizes a Live Interactions `:webrtc` SDP answer for strict RFC 8839 ICE
 * candidate parsers:
 *
 * 1. Strips non-standard `ssltcp` transport candidates (e.g.
 *    `a=candidate: 1 ssltcp ... 443`).
 * 2. Synthesizes deterministic foundation tokens (`f<lineIndex>`) when a
 *    candidate omits its foundation (`a=candidate: 1 udp ...`), while leaving
 *    already-valid `a=candidate:<foundation> <component> <transport> ...`
 *    lines intact.
 * 3. Canonicalizes line endings to CRLF (`\r\n`) per RFC 4566.
 */
export function normalizeWebRTCAnswerSdp(sdp: string): string {
  const rawLines = sdp.replace(/\r\n/g, '\n').replace(/\r/g, '\n').split('\n');
  const out: string[] = [];

  for (let idx = 0; idx < rawLines.length; idx++) {
    let line = rawLines[idx];
    // Preserve trailing empty split entry by skipping only the final empty tail
    // and appending a single trailing CRLF at the end.
    if (idx === rawLines.length - 1 && line === '') {
      continue;
    }

    if (line.startsWith('a=candidate:')) {
      const afterPrefix = line.slice('a=candidate:'.length);
      const trimmed = afterPrefix.trim();
      const parts = trimmed.split(/\s+/);

      // Standard RFC 8839 candidate: <foundation> <component-id> <transport> ...
      // Empty-foundation candidate from :webrtc: " 1 udp ..." or " 1 ssltcp ..."
      const transportWhenMissingFoundation = parts[1]?.toLowerCase();
      const transportWhenPresent = parts[2]?.toLowerCase();

      if (
        transportWhenMissingFoundation === 'ssltcp' ||
        transportWhenPresent === 'ssltcp'
      ) {
        continue;
      }

      if (
        afterPrefix.startsWith(' ') &&
        (transportWhenMissingFoundation === 'udp' ||
          transportWhenMissingFoundation === 'tcp')
      ) {
        line = `a=candidate:f${idx} ${trimmed}`;
      }
    }

    out.push(line);
  }

  return out.length > 0 ? out.join('\r\n') + '\r\n' : '';
}

/**
 * Decodes a Live Interactions `"events"` `RTCDataChannel` message payload into
 * a UTF-8 string. Server-initiated `"events"` DataChannels (`id=1`) deliver
 * JSON payloads as binary UTF-8 frames (`ArrayBuffer` or `Blob`).
 */
export async function decodeDataChannelPayload(
  data: string | ArrayBuffer | ArrayBufferView | Blob,
): Promise<string> {
  if (typeof data === 'string') {
    return data;
  }
  if (data instanceof ArrayBuffer) {
    return UTF8_DECODER.decode(data);
  }
  if (ArrayBuffer.isView(data)) {
    return UTF8_DECODER.decode(
      new Uint8Array(data.buffer, data.byteOffset, data.byteLength),
    );
  }
  if (typeof Blob !== 'undefined' && data instanceof Blob) {
    return await data.text();
  }
  return String(data);
}

/**
 * Unpacks a Live Interactions JSON text frame into an array of event objects,
 * supporting both single event objects and batched `{"events": [...]}` frames.
 */
export function unpackInteractionsEvents(
  rawText: string,
): Record<string, unknown>[] {
  const parsed: unknown = JSON.parse(rawText);
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return [];
  }
  const obj = parsed as Record<string, unknown>;
  if (Array.isArray(obj.events)) {
    return obj.events.filter(
      (ev): ev is Record<string, unknown> =>
        Boolean(ev) && typeof ev === 'object' && !Array.isArray(ev),
    );
  }
  return [obj];
}
