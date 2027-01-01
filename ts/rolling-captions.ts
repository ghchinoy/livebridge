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

import { joinTranscriptDelta } from './transcript-assembler.js';

export type CaptionSource = 'user' | 'model';

export interface RollingCaptionRow {
  id: number;
  source: CaptionSource;
  text: string;
  interim: string;
}

export interface RollingCaptionHistoryItem {
  timestampMs: number;
  source: CaptionSource;
  text: string;
}

export interface RollingCaptionOptions {
  /** Maximum simultaneous visible caption rows (default: 3). */
  maxRows?: number;
  /** Intra-speaker silence gap in ms that starts a fresh row (default: 900). */
  silenceSplitMs?: number;
  /** Word-count threshold per row before wrapping to a new row (default: 13). */
  maxWordsPerRow?: number;
  /** Optional clock override for deterministic unit testing. */
  now?: () => number;
}

export interface InteractionsTranscriptEvent {
  event_type:
    | 'output.transcript.start'
    | 'output.transcript.delta'
    | 'output.transcript.stop'
    | string;
  transcript_id?: string;
  source?: string;
  transcription_type?: 'interim' | 'final' | string;
  text?: string;
}

interface OpenCaptionStream {
  source: CaptionSource;
  parts: string[];
}

interface SpeakerRowAnchor {
  rowId: number;
  timestampMs: number;
}

function normalizeCaptionSource(source?: string): CaptionSource {
  return source === 'user' ? 'user' : 'model';
}

/**
 * Zero-dependency rolling-caption assembler designed for overlapping
 * full-duplex speech (`gemini-live-duplex-1`).
 *
 * Keys concurrent streams by `transcript_id` and `source` (`'user'` | `'model'`),
 * maintains a bounded rolling window (default 3 rows), splits rows after
 * `silenceSplitMs` (default 900 ms) or `maxWordsPerRow` (default 13 words),
 * surfaces live interim previews without fragmenting rows, and preserves a
 * full committed history log.
 */
export class RollingCaptionAssembler {
  private readonly maxRows: number;
  private readonly silenceSplitMs: number;
  private readonly maxWordsPerRow: number;
  private readonly now: () => number;

  private readonly openStreams = new Map<string, OpenCaptionStream>();
  private readonly lastBySpeaker = new Map<CaptionSource, SpeakerRowAnchor>();
  private readonly rowList: RollingCaptionRow[] = [];
  private readonly historyList: RollingCaptionHistoryItem[] = [];
  private nextRowId = 1;

  constructor(options: RollingCaptionOptions = {}) {
    this.maxRows = Math.max(1, options.maxRows ?? 3);
    this.silenceSplitMs = Math.max(0, options.silenceSplitMs ?? 900);
    this.maxWordsPerRow = Math.max(1, options.maxWordsPerRow ?? 13);
    this.now = options.now ?? (() => Date.now());
  }

  get rows(): RollingCaptionRow[] {
    return this.rowList.map((r) => ({ ...r }));
  }

  get history(): RollingCaptionHistoryItem[] {
    return this.historyList.map((h) => ({ ...h }));
  }

  reset(): void {
    this.openStreams.clear();
    this.lastBySpeaker.clear();
    this.rowList.length = 0;
    this.historyList.length = 0;
  }

  handleEvent(event: InteractionsTranscriptEvent): RollingCaptionRow[] {
    const et = event?.event_type;
    const id = event?.transcript_id;
    if (!et || !id) {
      return this.rows;
    }

    if (et === 'output.transcript.start') {
      this.openStreams.set(id, {
        source: normalizeCaptionSource(event.source),
        parts: [],
      });
    } else if (et === 'output.transcript.delta' && event.text) {
      let stream = this.openStreams.get(id);
      if (!stream) {
        stream = {
          source: normalizeCaptionSource(event.source),
          parts: [],
        };
        this.openStreams.set(id, stream);
      }
      if (event.transcription_type === 'interim') {
        this.setInterim(stream.source, event.text);
      } else {
        stream.parts.push(event.text);
        this.appendFinal(stream.source, event.text);
      }
    } else if (et === 'output.transcript.stop') {
      const stream = this.openStreams.get(id);
      if (stream) {
        const committed = stream.parts.reduce(joinTranscriptDelta, '').trim();
        if (committed) {
          this.historyList.push({
            timestampMs: this.now(),
            source: stream.source,
            text: committed,
          });
        }
        this.clearInterim(stream.source);
        this.openStreams.delete(id);
      }
    }

    return this.rows;
  }

  private appendFinal(source: CaptionSource, text: string): number {
    const ts = this.now();
    const prev = this.lastBySpeaker.get(source);
    const existing = prev
      ? this.rowList.find((r) => r.id === prev.rowId)
      : undefined;
    const wordCount = existing
      ? existing.text.trim().split(/\s+/).filter(Boolean).length
      : 0;

    if (
      existing &&
      prev &&
      ts - prev.timestampMs < this.silenceSplitMs &&
      wordCount < this.maxWordsPerRow
    ) {
      existing.text = joinTranscriptDelta(existing.text, text);
      existing.interim = '';
      this.lastBySpeaker.set(source, { rowId: existing.id, timestampMs: ts });
      return existing.id;
    }

    if (existing) {
      existing.interim = '';
    }

    const row: RollingCaptionRow = {
      id: this.nextRowId++,
      source,
      text: text.trimStart(),
      interim: '',
    };
    this.rowList.push(row);
    while (this.rowList.length > this.maxRows) {
      this.rowList.shift();
    }
    this.lastBySpeaker.set(source, { rowId: row.id, timestampMs: ts });
    return row.id;
  }

  private setInterim(source: CaptionSource, text: string): void {
    const ts = this.now();
    const prev = this.lastBySpeaker.get(source);
    const existing = prev
      ? this.rowList.find((r) => r.id === prev.rowId)
      : undefined;
    if (existing) {
      existing.interim = text;
    } else {
      const row: RollingCaptionRow = {
        id: this.nextRowId++,
        source,
        text: '',
        interim: text,
      };
      this.rowList.push(row);
      while (this.rowList.length > this.maxRows) {
        this.rowList.shift();
      }
      this.lastBySpeaker.set(source, { rowId: row.id, timestampMs: ts });
    }
  }

  private clearInterim(source: CaptionSource): void {
    const prev = this.lastBySpeaker.get(source);
    if (!prev) return;
    const idx = this.rowList.findIndex((r) => r.id === prev.rowId);
    if (idx === -1) return;
    const row = this.rowList[idx];
    if (!row.interim) return;
    row.interim = '';
    if (!row.text.trim()) {
      this.rowList.splice(idx, 1);
      this.lastBySpeaker.delete(source);
    }
  }
}
