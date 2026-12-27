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

export interface TranscriptToolCard {
  id?: string;
  name: string;
  title: string;
  summary: string;
  category?: string;
  items?: string[];
  result?: Record<string, unknown>;
  cancelled?: boolean;
}

export interface TranscriptItem {
  type: 'user' | 'assistant' | 'tool';
  text: string;
  isPartial?: boolean;
  /** Optional stream identifier for concurrent full-duplex transcripts. */
  streamId?: string;
  /** Live non-final preview text for concurrent full-duplex transcripts. */
  interimText?: string;
  toolCard?: TranscriptToolCard;
}

export interface StreamDeltaOptions {
  isInterim?: boolean;
  role?: 'user' | 'assistant';
}

const TRAILING_WORD_HYPHEN_RE = /[\p{L}\p{N}]-$/u;
const LEADING_SPACE_WORD_RE = /^[ \t]+[\p{L}\p{N}]/u;

/**
 * Joins a streaming transcript delta onto previously accumulated text,
 * collapsing upstream hyphen+space splits across chunk boundaries (for
 * example, `"forty-"` + `" four"` -> `"forty-four"`) while preserving
 * standalone spaced dashes such as `"alpha - beta"`.
 */
export function joinTranscriptDelta(prev: string, delta: string): string {
  if (!prev) return delta;
  if (!delta) return prev;
  if (TRAILING_WORD_HYPHEN_RE.test(prev) && LEADING_SPACE_WORD_RE.test(delta)) {
    return prev + delta.replace(/^[ \t]+/, '');
  }
  return prev + delta;
}

/**
 * Parses a server `tool_call` or `tool_execution` JSON message into a
 * structured `TranscriptItem`.
 */
export function parseToolCallItem(
  msg: Record<string, unknown>,
): TranscriptItem {
  const name = typeof msg.name === 'string' ? msg.name : 'tool';
  const id = typeof msg.id === 'string' ? msg.id : undefined;
  const args =
    msg.args && typeof msg.args === 'object'
      ? (msg.args as Record<string, unknown>)
      : {};
  const result =
    msg.result && typeof msg.result === 'object' && !Array.isArray(msg.result)
      ? (msg.result as Record<string, unknown>)
      : undefined;
  const title =
    typeof args.title === 'string' && args.title.trim()
      ? args.title.trim()
      : name;
  const summary =
    typeof args.summary === 'string' && args.summary.trim()
      ? args.summary.trim()
      : JSON.stringify(args);
  const category =
    typeof args.category === 'string' && args.category.trim()
      ? args.category.trim()
      : undefined;
  const items = Array.isArray(args.items)
    ? args.items
        .filter(
          (it): it is string => typeof it === 'string' && it.trim() !== '',
        )
        .map((it) => it.trim())
    : undefined;

  return {
    type: 'tool',
    text: `${title}: ${summary}`,
    toolCard: {
      id,
      name,
      title,
      summary,
      category,
      items,
      result,
    },
  };
}

/**
 * Pure, immutable streaming transcript accumulator for Gemini Live user and
 * model speech turns plus tool cards and barge-in markers.
 */
export class TranscriptAssembler {
  entries: TranscriptItem[] = [];
  private readonly activeStreams = new Map<
    string,
    { role: 'user' | 'assistant'; entryIndex: number | null }
  >();

  reset(): TranscriptItem[] {
    this.entries = [];
    this.activeStreams.clear();
    return this.entries;
  }

  /**
   * Registers a concurrent transcript stream keyed by `streamId` (such as
   * Live Interactions `output.transcript.start`). No visible entry is created
   * until the first non-empty delta arrives so empty start/stop pairs do not
   * leave blank bubbles.
   */
  startStreamTurn(
    streamId: string,
    role: 'user' | 'assistant',
  ): TranscriptItem[] {
    if (!streamId) return this.entries;
    if (!this.activeStreams.has(streamId)) {
      this.activeStreams.set(streamId, { role, entryIndex: null });
    }
    return this.entries;
  }

  /**
   * Appends a final delta or replaces the live `interimText` preview for the
   * stream identified by `streamId`, updating its own bubble even when other
   * speakers have interleaved entries concurrently.
   */
  appendStreamDelta(
    streamId: string,
    text: string,
    options: StreamDeltaOptions = {},
  ): TranscriptItem[] {
    if (!streamId || !text) return this.entries;
    let stream = this.activeStreams.get(streamId);
    if (!stream) {
      stream = { role: options.role ?? 'assistant', entryIndex: null };
      this.activeStreams.set(streamId, stream);
    }

    const isInterim = options.isInterim === true;
    const next = [...this.entries];

    if (
      stream.entryIndex === null ||
      stream.entryIndex >= next.length ||
      next[stream.entryIndex].streamId !== streamId
    ) {
      const created: TranscriptItem = {
        type: stream.role,
        text: isInterim ? '' : text,
        isPartial: true,
        streamId,
        ...(isInterim ? { interimText: text } : {}),
      };
      stream.entryIndex = next.length;
      next.push(created);
    } else {
      const current = next[stream.entryIndex];
      if (isInterim) {
        next[stream.entryIndex] = {
          ...current,
          isPartial: true,
          interimText: text,
        };
      } else {
        const updated: TranscriptItem = {
          type: current.type,
          text: joinTranscriptDelta(current.text, text),
          isPartial: true,
          streamId,
        };
        next[stream.entryIndex] = updated;
      }
    }

    this.entries = next;
    return this.entries;
  }

  /**
   * Finalizes the concurrent stream identified by `streamId`, clearing any
   * trailing `interimText` and setting `isPartial: false`.
   */
  stopStreamTurn(streamId: string): TranscriptItem[] {
    const stream = this.activeStreams.get(streamId);
    if (!stream) return this.entries;
    this.activeStreams.delete(streamId);

    if (
      stream.entryIndex !== null &&
      stream.entryIndex < this.entries.length &&
      this.entries[stream.entryIndex].streamId === streamId
    ) {
      const current = this.entries[stream.entryIndex];
      const next = [...this.entries];
      next[stream.entryIndex] = {
        type: current.type,
        text: current.text,
        isPartial: false,
        streamId,
      };
      this.entries = next;
    }
    return this.entries;
  }

  addUserText(text: string): TranscriptItem[] {
    this.entries = [...this.entries, { type: 'user', text }];
    return this.entries;
  }

  appendTurn(
    role: 'user' | 'assistant',
    text: string,
    isFinished: boolean,
    concatenatePartials: boolean,
  ): TranscriptItem[] {
    const lastIdx = this.entries.length - 1;
    if (
      lastIdx >= 0 &&
      this.entries[lastIdx].type === role &&
      this.entries[lastIdx].isPartial
    ) {
      const next = [...this.entries];
      next[lastIdx] = {
        type: role,
        text: concatenatePartials ? next[lastIdx].text + text : text,
        isPartial: !isFinished,
      };
      this.entries = next;
    } else {
      this.entries = [
        ...this.entries,
        { type: role, text, isPartial: !isFinished },
      ];
    }
    return this.entries;
  }

  addToolCall(msg: Record<string, unknown>): TranscriptItem[] {
    this.entries = [...this.entries, parseToolCallItem(msg)];
    return this.entries;
  }

  /**
   * Attaches a completed tool result to an existing tool card matching `id`.
   */
  setToolCallResult(
    id: string,
    result: Record<string, unknown>,
  ): TranscriptItem[] {
    if (!id) return this.entries;
    let updated = false;
    this.entries = this.entries.map((entry) => {
      if (entry.type === 'tool' && entry.toolCard?.id === id) {
        updated = true;
        return {
          ...entry,
          toolCard: { ...entry.toolCard, result },
        };
      }
      return entry;
    });
    return updated ? this.entries : this.entries;
  }

  cancelToolCalls(ids: readonly string[]): TranscriptItem[] {
    const cancelledIds = new Set<string>(ids);
    this.entries = this.entries.map((entry) =>
      entry.type === 'tool' &&
      entry.toolCard?.id &&
      cancelledIds.has(entry.toolCard.id)
        ? {
            ...entry,
            toolCard: { ...entry.toolCard, cancelled: true },
          }
        : entry,
    );
    return this.entries;
  }

  markToolCallsCancelled(ids: readonly string[]): TranscriptItem[] {
    return this.cancelToolCalls(ids);
  }

  markInterrupted(): boolean {
    if (this.entries.length === 0) return false;
    const last = this.entries[this.entries.length - 1];
    if (last.type !== 'assistant' || !last.isPartial) return false;
    const next = [...this.entries];
    next[next.length - 1] = {
      type: 'assistant',
      text: last.text + ' \u2014',
      isPartial: false,
    };
    this.entries = next;
    return true;
  }

  interruptPartialAssistantTurn(): boolean {
    return this.markInterrupted();
  }

  sealActiveTurns(): boolean {
    let changed = false;
    const next = this.entries.map((entry) => {
      if (entry.isPartial) {
        changed = true;
        return { ...entry, isPartial: false };
      }
      return entry;
    });
    if (changed) {
      this.entries = next;
    }
    return changed;
  }

  finalizeAssistantTurn(): boolean {
    return this.sealActiveTurns();
  }
}
