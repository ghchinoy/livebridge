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

import type { RollingCaptionRow } from './rolling-captions.js';
import type { TranscriptItem } from './transcript-assembler.js';

export type TranscriptSpeaker = TranscriptItem['type'];

export type SpeakerLabels = Partial<Record<TranscriptSpeaker, string>>;

export const DEFAULT_SPEAKER_LABELS: Readonly<
  Record<TranscriptSpeaker, string>
> = Object.freeze({
  user: 'You',
  assistant: 'Assistant',
  tool: 'Tool',
});

/**
 * Maps a `TranscriptItem.type` (`user`, `assistant`, or `tool`) to a visible,
 * human-readable speaker label (`You`, `Assistant`, or `Tool`), with optional
 * per-role overrides.
 */
export function getSpeakerLabel(
  type: TranscriptSpeaker,
  labels?: SpeakerLabels,
): string {
  const custom = labels?.[type]?.trim();
  if (custom) return custom;
  return DEFAULT_SPEAKER_LABELS[type] ?? 'Assistant';
}

export interface TranscriptLogItemContext {
  readonly index: number;
  readonly speakerLabel: string;
  readonly text: string;
}

export interface TranscriptTurnElements {
  /** Root element appended as a direct child of the transcript log container. */
  element: HTMLElement;
  /** Element whose `textContent` is updated in place when a partial turn streams. */
  textElement?: HTMLElement;
}

export interface SyncTranscriptLogOptions {
  /** Optional custom speaker labels overriding `You`, `Assistant`, and `Tool`. */
  labels?: SpeakerLabels;
  /** Accessible label for the transcript log (`aria-label`). Defaults to `"Conversation transcript"`. */
  ariaLabel?: string;
  /**
   * Whether to ensure `tabindex="0"` on the container so keyboard users can
   * focus and scroll it. Defaults to `true`. Set to `false` when an outer
   * wrapper (such as `<lustrous-scrollable-box>`) owns keyboard focus.
   */
  focusable?: boolean;
  /**
   * Whether to scroll to the bottom when turns are appended or updated while
   * the user is already near the bottom of the log. Defaults to `true`.
   */
  autoScroll?: boolean;
  /**
   * Pixel threshold from the bottom within which `autoScroll` sticks to the
   * latest message without interrupting users who scrolled up (default: 48).
   */
  autoScrollThresholdPx?: number;
  /** Optional scroll container element if scrolling is owned by an ancestor. */
  scrollContainer?: HTMLElement | null;
  /** Base CSS class for default turn elements. Defaults to `"turn"`. */
  turnClassName?: string;
  /** CSS class for default visible speaker headers. Defaults to `"turn-speaker"`. */
  speakerClassName?: string;
  /** CSS class for default turn text body elements. Defaults to `"turn-text"`. */
  textClassName?: string;
  /**
   * Optional custom node builder for preserving existing themes or design
   * system primitives (for example, Lustrous components).
   */
  renderItem?: (
    item: TranscriptItem,
    ctx: TranscriptLogItemContext,
  ) => HTMLElement | TranscriptTurnElements;
  /**
   * Optional in-place updater called when an already-rendered turn's text or
   * partial state changes.
   */
  updateItem?: (
    element: HTMLElement,
    item: TranscriptItem,
    ctx: TranscriptLogItemContext,
  ) => void;
}

interface RenderedTurn {
  element: HTMLElement;
  textElement: HTMLElement | null;
  type: TranscriptSpeaker;
  text: string;
  isPartial: boolean;
}

interface TranscriptLogState {
  rendered: RenderedTurn[];
}

const containerStates = new WeakMap<HTMLElement, TranscriptLogState>();

function formatTranscriptText(item: TranscriptItem): string {
  if (!item.interimText) return item.text;
  return item.text ? `${item.text} ${item.interimText}` : item.interimText;
}

function configureLogAttributes(
  container: HTMLElement,
  options: SyncTranscriptLogOptions,
): void {
  if (container.getAttribute('role') !== 'log') {
    container.setAttribute('role', 'log');
  }
  if (container.getAttribute('aria-live') !== 'polite') {
    container.setAttribute('aria-live', 'polite');
  }
  if (container.getAttribute('aria-relevant') !== 'additions text') {
    container.setAttribute('aria-relevant', 'additions text');
  }
  if (container.hasAttribute('aria-atomic')) {
    container.removeAttribute('aria-atomic');
  }
  const ariaLabel = options.ariaLabel ?? 'Conversation transcript';
  if (
    options.ariaLabel !== undefined ||
    !container.hasAttribute('aria-label')
  ) {
    container.setAttribute('aria-label', ariaLabel);
  }
  if (options.focusable !== false && !container.hasAttribute('tabindex')) {
    container.setAttribute('tabindex', '0');
  }
}

function buildDefaultTurn(
  doc: Document,
  item: TranscriptItem,
  ctx: TranscriptLogItemContext,
  options: SyncTranscriptLogOptions,
): TranscriptTurnElements {
  const turnClass = options.turnClassName ?? 'turn';
  const speakerClass = options.speakerClassName ?? 'turn-speaker';
  const textClass = options.textClassName ?? 'turn-text';

  const element = doc.createElement('div');
  element.className = `${turnClass} ${item.type}`;
  element.dataset.speaker = item.type;
  if (item.isPartial) {
    element.dataset.partial = 'true';
  }

  const speakerEl = doc.createElement('div');
  speakerEl.className = speakerClass;
  speakerEl.textContent = ctx.speakerLabel;

  const textElement = doc.createElement('div');
  textElement.className = textClass;
  textElement.dataset.transcriptText = '';
  textElement.textContent = ctx.text;

  element.append(speakerEl, textElement);
  return { element, textElement };
}

function resolveTurnElements(
  built: HTMLElement | TranscriptTurnElements,
): TranscriptTurnElements {
  if (built instanceof HTMLElement) {
    const textElement =
      built.querySelector<HTMLElement>('[data-transcript-text]') ?? built;
    return { element: built, textElement };
  }
  return {
    element: built.element,
    textElement:
      built.textElement ??
      built.element.querySelector<HTMLElement>('[data-transcript-text]') ??
      built.element,
  };
}

/**
 * Incrementally synchronizes a `LiveSession` transcript array into a DOM
 * container configured as an accessible `role="log"` live region.
 *
 * Unlike `replaceChildren()`, this helper preserves existing sibling DOM nodes
 * across updates, updates streaming partial turns in place, and clears the
 * container only when the transcript resets.
 */
export function syncTranscriptLog(
  container: HTMLElement,
  items: readonly TranscriptItem[],
  options: SyncTranscriptLogOptions = {},
): void {
  configureLogAttributes(container, options);

  let state = containerStates.get(container);
  if (!state) {
    state = { rendered: [] };
    containerStates.set(container, state);
  }

  const scroller = options.scrollContainer ?? container;
  const thresholdPx = Math.max(0, options.autoScrollThresholdPx ?? 48);
  const wasEmpty = state.rendered.length === 0;
  const wasNearBottom =
    wasEmpty ||
    scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight <=
      thresholdPx;

  const shouldReset =
    items.length < state.rendered.length ||
    state.rendered.some((entry, idx) => entry.type !== items[idx]?.type);

  if (shouldReset) {
    for (const entry of state.rendered) {
      entry.element.remove();
    }
    state.rendered = [];
  }

  let mutated = shouldReset && items.length > 0;

  for (let i = 0; i < state.rendered.length; i++) {
    const item = items[i];
    const existing = state.rendered[i];
    const displayText = formatTranscriptText(item);
    const isPartial = Boolean(item.isPartial);

    if (existing.text !== displayText || existing.isPartial !== isPartial) {
      const ctx: TranscriptLogItemContext = {
        index: i,
        speakerLabel: getSpeakerLabel(item.type, options.labels),
        text: displayText,
      };
      if (options.updateItem) {
        options.updateItem(existing.element, item, ctx);
      } else if (existing.textElement) {
        existing.textElement.textContent = displayText;
      }
      if (isPartial) {
        existing.element.dataset.partial = 'true';
      } else {
        delete existing.element.dataset.partial;
      }
      existing.text = displayText;
      existing.isPartial = isPartial;
      mutated = true;
    }
  }

  for (let i = state.rendered.length; i < items.length; i++) {
    const item = items[i];
    const displayText = formatTranscriptText(item);
    const ctx: TranscriptLogItemContext = {
      index: i,
      speakerLabel: getSpeakerLabel(item.type, options.labels),
      text: displayText,
    };

    const built = options.renderItem
      ? resolveTurnElements(options.renderItem(item, ctx))
      : buildDefaultTurn(container.ownerDocument, item, ctx, options);

    if (item.isPartial) {
      built.element.dataset.partial = 'true';
    } else {
      delete built.element.dataset.partial;
    }

    container.appendChild(built.element);
    state.rendered.push({
      element: built.element,
      textElement: built.textElement ?? null,
      type: item.type,
      text: displayText,
      isPartial: Boolean(item.isPartial),
    });
    mutated = true;
  }

  if (mutated && options.autoScroll !== false && wasNearBottom) {
    scroller.scrollTop = scroller.scrollHeight;
  }
}

export interface SyncRollingCaptionsOptions {
  /** Optional custom speaker labels overriding `You` and `Assistant`. */
  labels?: SpeakerLabels;
  /** Accessible label for the caption log (`aria-label`). Defaults to `"Live captions"`. */
  ariaLabel?: string;
  /** Whether to ensure `tabindex="0"` on the container. Defaults to `true`. */
  focusable?: boolean;
  /** CSS class for each caption row element. Defaults to `"cap-row"`. */
  rowClassName?: string;
  /** CSS class for the speaker badge inside each row. Defaults to `"who"`. */
  speakerClassName?: string;
  /** CSS class for the italicized interim suffix span. Defaults to `"interim"`. */
  interimClassName?: string;
}

interface RenderedCaptionRow {
  element: HTMLElement;
  textEl: HTMLElement;
  interimEl: HTMLElement | null;
}

const captionContainerStates = new WeakMap<
  HTMLElement,
  Map<number, RenderedCaptionRow>
>();

/**
 * Incrementally synchronizes `RollingCaptionAssembler.rows` into a DOM
 * container configured as an accessible `role="log"` live region.
 *
 * Rows are keyed by `row.id` so active sibling DOM nodes are updated in place
 * without `replaceChildren()` churn, evicted rows are removed cleanly, and
 * live interim text appears inside an inline `<span class="interim">` node.
 */
export function syncRollingCaptions(
  container: HTMLElement,
  rows: readonly RollingCaptionRow[],
  options: SyncRollingCaptionsOptions = {},
): void {
  configureLogAttributes(container, {
    ariaLabel: options.ariaLabel ?? 'Live captions',
    focusable: options.focusable,
  });

  let rendered = captionContainerStates.get(container);
  if (!rendered) {
    rendered = new Map();
    captionContainerStates.set(container, rendered);
  }

  const rowClass = options.rowClassName ?? 'cap-row';
  const speakerClass = options.speakerClassName ?? 'who';
  const interimClass = options.interimClassName ?? 'interim';
  const doc = container.ownerDocument;

  const activeIds = new Set(rows.map((r) => r.id));
  for (const [id, entry] of rendered) {
    if (!activeIds.has(id)) {
      entry.element.remove();
      rendered.delete(id);
    }
  }

  for (const row of rows) {
    let entry = rendered.get(row.id);
    if (!entry) {
      const element = doc.createElement('div');
      element.className = `${rowClass} ${row.source}`;
      element.dataset.rowId = String(row.id);

      const who = doc.createElement('span');
      who.className = speakerClass;
      who.textContent = getSpeakerLabel(
        row.source === 'user' ? 'user' : 'assistant',
        options.labels,
      );

      const textEl = doc.createElement('span');
      textEl.textContent = row.text;

      element.append(who, textEl);
      container.appendChild(element);
      entry = { element, textEl, interimEl: null };
      rendered.set(row.id, entry);
    } else if (entry.textEl.textContent !== row.text) {
      entry.textEl.textContent = row.text;
    }

    if (row.interim) {
      const interimText = (row.text ? ' ' : '') + row.interim;
      if (!entry.interimEl) {
        const interimEl = doc.createElement('span');
        interimEl.className = interimClass;
        interimEl.textContent = interimText;
        entry.element.appendChild(interimEl);
        entry.interimEl = interimEl;
      } else if (entry.interimEl.textContent !== interimText) {
        entry.interimEl.textContent = interimText;
      }
    } else if (entry.interimEl) {
      entry.interimEl.remove();
      entry.interimEl = null;
    }
  }
}
