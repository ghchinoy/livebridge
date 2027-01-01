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

/** Default `stream_id` used for silent non-verbal cues / proactive alerts. */
export const HUD_STREAM_ID = 'hud';

/** Default raw-JPEG byte ceiling for a HUD card (conservative, < 48 KiB). */
export const DEFAULT_HUD_MAX_BYTES = 46_000;

/**
 * A silent non-verbal cue rendered as a high-contrast card and streamed to the
 * model on the independent `stream_id: "hud"` video channel.
 */
export interface HudCue {
  /** Primary cue text (wrapped onto up to 4 lines). */
  text: string;
  /** Optional small heading above the text (defaults to `ALERT` / `CUE`). */
  title?: string;
  /** Optional secondary line rendered beneath the text. */
  detail?: string;
  /** Renders urgent red styling. */
  urgent?: boolean;
  /** Cue category; `'alert'` implies urgent styling. */
  kind?: 'cue' | 'alert' | string;
}

/**
 * Caller-provided sender invoked with a base64 JPEG (no data-URL prefix) and
 * the HUD `stream_id`. Returns `true` when the frame was accepted for sending.
 */
export type HudFrameSender = (base64Jpeg: string, streamId: string) => boolean;

export interface VisualHudOptions {
  /** Independent video stream identifier (default `"hud"`). */
  streamId?: string;
  /** Card width in pixels (default 640). */
  width?: number;
  /** Card height in pixels (default 360). */
  height?: number;
  /** Raw JPEG byte ceiling (default 46_000). */
  maxBytes?: number;
  /** JPEG qualities tried in order until under `maxBytes` (default `[0.72, 0.5]`). */
  jpegQualities?: number[];
  /** Continuous-mode and default burst interval in ms (default 1000). */
  intervalMs?: number;
  /**
   * When true, non-urgent `sendBurst()` cues wait until the caller's reported
   * microphone RMS (`updateMicRms(rms)`) drops at or below `rmsThreshold`
   * (default `0.025`), preventing cue cards from colliding with active user
   * speech (Exp 36 guardrail). Urgent cues (`urgent: true` or `kind: 'alert'`)
   * always dispatch immediately.
   */
  deferWhileSpeaking?: boolean;
  /** Microphone RMS ceiling above which non-urgent bursts defer (default 0.025). */
  rmsThreshold?: number;
  /** Invoked when a card cannot be rendered under the byte ceiling. */
  onWarning?: (message: string) => void;
}

export interface HudBurstOptions {
  /** Number of frames to send (default 3). */
  frames?: number;
  /** Delay between frames in ms (default 1000). */
  intervalMs?: number;
}

/** Approximate decoded byte length of a base64 string. */
export function base64ByteLength(base64: string): number {
  const padding = base64.endsWith('==') ? 2 : base64.endsWith('=') ? 1 : 0;
  return Math.floor((base64.length * 3) / 4) - padding;
}

function isUrgent(cue: HudCue): boolean {
  return cue.urgent === true || cue.kind === 'alert';
}

function breakLongToken(
  ctx: CanvasRenderingContext2D,
  token: string,
  maxWidth: number,
): string[] {
  if (ctx.measureText(token).width <= maxWidth) {
    return [token];
  }
  const parts: string[] = [];
  let chunk = '';
  for (const ch of token) {
    const next = chunk + ch;
    if (chunk && ctx.measureText(next).width > maxWidth) {
      parts.push(chunk);
      chunk = ch;
    } else {
      chunk = next;
    }
  }
  if (chunk) parts.push(chunk);
  return parts;
}

function truncateLine(
  ctx: CanvasRenderingContext2D,
  line: string,
  maxWidth: number,
): string {
  const ellipsis = '\u2026';
  let trimmed = line.replace(/\s*\S*$/, '') || line;
  while (
    trimmed.length > 1 &&
    ctx.measureText(trimmed + ellipsis).width > maxWidth
  ) {
    trimmed = trimmed.slice(0, -1);
  }
  return trimmed + ellipsis;
}

function wrapLines(
  ctx: CanvasRenderingContext2D,
  text: string,
  maxWidth: number,
  maxLines: number,
): string[] {
  const rawWords = text.split(/\s+/).filter(Boolean);
  const words: string[] = [];
  for (const word of rawWords) {
    words.push(...breakLongToken(ctx, word, maxWidth));
  }
  const lines: string[] = [];
  let current = '';
  for (const word of words) {
    const candidate = current ? `${current} ${word}` : word;
    if (current && ctx.measureText(candidate).width > maxWidth) {
      lines.push(current);
      current = word;
    } else {
      current = candidate;
    }
  }
  if (current) lines.push(current);
  if (lines.length > maxLines) {
    const kept = lines.slice(0, maxLines);
    kept[maxLines - 1] = truncateLine(ctx, kept[maxLines - 1], maxWidth);
    return kept;
  }
  return lines;
}

/**
 * Zero-dependency canvas compositor and sender for non-verbal cues and
 * proactive alerts on an independent `stream_id: "hud"` video stream.
 *
 * Two modes are supported:
 *
 * - **Burst** (`sendBurst`): 2-3 frames on cue change so billing drops back
 *   from audio+video to audio-only after ~1 s.
 * - **Continuous** (`start` / `stop`): one frame per `intervalMs` (default
 *   1 FPS) for an always-visible cue.
 *
 * JPEG quality steps down (`0.72 -> 0.50` by default) until the card fits under
 * `maxBytes`.
 */
export class VisualHudChannel {
  readonly streamId: string;
  readonly width: number;
  readonly height: number;
  readonly maxBytes: number;
  readonly intervalMs: number;
  /** JPEG quality used for the most recently rendered frame (0 when none). */
  lastQuality = 0;
  /** Raw byte size of the most recently rendered frame. */
  lastBytes = 0;

  private readonly sender: HudFrameSender;
  private readonly qualities: number[];
  private readonly deferWhileSpeaking: boolean;
  private readonly rmsThreshold: number;
  private readonly onWarning?: (message: string) => void;
  private canvas: HTMLCanvasElement | null = null;
  private intervalId: ReturnType<typeof setInterval> | null = null;
  private burstToken = 0;
  private burstTimer: ReturnType<typeof setTimeout> | null = null;
  private burstResolve: (() => void) | null = null;
  private latestRms = 0;
  private deferredBursts: Array<{
    cue: HudCue;
    options: HudBurstOptions;
    resolve: (sent: number) => void;
  }> = [];
  private flushingDeferred = false;
  private continuousCue: HudCue | null = null;
  private continuousFrame: string | null = null;

  constructor(sender: HudFrameSender, options: VisualHudOptions = {}) {
    this.sender = sender;
    this.streamId = options.streamId ?? HUD_STREAM_ID;
    this.width = options.width ?? 640;
    this.height = options.height ?? 360;
    this.maxBytes = options.maxBytes ?? DEFAULT_HUD_MAX_BYTES;
    this.intervalMs = options.intervalMs ?? 1000;
    this.deferWhileSpeaking = options.deferWhileSpeaking === true;
    this.rmsThreshold = options.rmsThreshold ?? 0.025;
    this.qualities =
      options.jpegQualities && options.jpegQualities.length > 0
        ? [...options.jpegQualities]
        : [0.72, 0.5];
    this.onWarning = options.onWarning;
  }

  /**
   * Feeds the latest local microphone RMS level in `[0, 1]`. Wired
   * automatically by `LiveSession.createHudChannel()`. When `deferWhileSpeaking`
   * is enabled and RMS drops at or below `rmsThreshold`, any queued non-urgent
   * bursts flush automatically in FIFO order.
   */
  updateMicRms(rms: number): void {
    this.latestRms = Number.isFinite(rms) ? Math.max(0, rms) : 0;
    if (
      this.deferWhileSpeaking &&
      this.latestRms <= this.rmsThreshold &&
      this.deferredBursts.length > 0 &&
      !this.flushingDeferred
    ) {
      void this.flushDeferredBursts();
    }
  }

  /** True while continuous mode (`start`) is running. */
  get isActive(): boolean {
    return this.intervalId !== null;
  }

  /**
   * Draws `cue` on the internal 640x360 canvas and returns it (useful for
   * previews and tests). Does not send anything.
   */
  renderCanvas(cue: HudCue, scale = 1): HTMLCanvasElement {
    if (!this.canvas) {
      this.canvas = document.createElement('canvas');
    }
    const canvas = this.canvas;
    canvas.width = Math.max(1, Math.round(this.width * scale));
    canvas.height = Math.max(1, Math.round(this.height * scale));
    const ctx = canvas.getContext('2d');
    if (!ctx) return canvas;

    const urgent = isUrgent(cue);
    ctx.save();
    ctx.scale(scale, scale);
    const W = this.width;
    const H = this.height;

    ctx.fillStyle = urgent ? '#b3001b' : '#0b1220';
    ctx.fillRect(0, 0, W, H);
    ctx.lineWidth = 16;
    ctx.strokeStyle = urgent ? '#ffd7dc' : '#4cc9f0';
    ctx.strokeRect(8, 8, W - 16, H - 16);

    ctx.textBaseline = 'top';
    ctx.fillStyle = urgent ? '#ffffff' : '#9fe7ff';
    ctx.font = 'bold 28px sans-serif';
    const rawTitle = (cue.title ?? (urgent ? 'ALERT' : 'CUE')).toUpperCase();
    const titleLines = wrapLines(ctx, rawTitle, W - 80, 1);
    ctx.fillText(titleLines[0] ?? '', 40, 32, W - 80);

    ctx.fillStyle = '#ffffff';
    const hasDetail = Boolean(cue.detail);
    ctx.font = hasDetail ? 'bold 38px sans-serif' : 'bold 44px sans-serif';
    const lineHeight = hasDetail ? 48 : 54;
    const lines = wrapLines(ctx, cue.text, W - 80, 4);
    let y = hasDetail ? 78 : 86;
    for (const line of lines) {
      ctx.fillText(line, 40, y, W - 80);
      y += lineHeight;
    }

    if (cue.detail) {
      ctx.fillStyle = urgent ? '#ffe3e6' : '#b8c4d8';
      ctx.font = '26px sans-serif';
      const detail = wrapLines(ctx, cue.detail, W - 80, 1);
      ctx.fillText(detail[0] ?? '', 40, H - 62, W - 80);
    }
    ctx.restore();
    return canvas;
  }

  /**
   * Renders `cue` to a base64 JPEG (no data-URL prefix) under `maxBytes`,
   * stepping quality down (and finally halving resolution) as needed. Returns
   * `null` (after warning) if no setting fits the ceiling.
   */
  renderJpeg(cue: HudCue): string | null {
    let best: { base64: string; bytes: number; quality: number } | null = null;
    for (const scale of [1, 0.5]) {
      const canvas = this.renderCanvas(cue, scale);
      const qualities = scale === 1 ? this.qualities : [this.qualities.at(-1)!];
      for (const quality of qualities) {
        const url = canvas.toDataURL('image/jpeg', quality);
        const base64 = url.slice(url.indexOf(',') + 1);
        const bytes = base64ByteLength(base64);
        best = { base64, bytes, quality };
        if (bytes <= this.maxBytes) {
          this.lastQuality = quality;
          this.lastBytes = bytes;
          return base64;
        }
      }
    }
    this.onWarning?.(
      `HUD card is ${best?.bytes ?? 0} bytes, above the ${this.maxBytes} byte ceiling; frame dropped.`,
    );
    return null;
  }

  /** Renders and sends a single frame. Returns whether it was accepted. */
  sendOnce(cue: HudCue): boolean {
    const frame = this.renderJpeg(cue);
    return frame !== null && this.sender(frame, this.streamId) === true;
  }

  /**
   * Sends `frames` copies of the cue card `intervalMs` apart (default 3 frames,
   * 1 s apart) so video billing drops back to audio-only about a second after
   * the cue. Resolves with the number of accepted frames; a newer burst,
   * `start`, or `stop` cancels a burst in flight.
   */
  async sendBurst(cue: HudCue, options: HudBurstOptions = {}): Promise<number> {
    if (
      this.deferWhileSpeaking &&
      !isUrgent(cue) &&
      this.latestRms > this.rmsThreshold
    ) {
      return new Promise<number>((resolve) => {
        this.deferredBursts.push({ cue, options, resolve });
      });
    }
    return this.executeBurst(cue, options);
  }

  private async flushDeferredBursts(): Promise<void> {
    if (this.flushingDeferred) return;
    this.flushingDeferred = true;
    try {
      while (
        this.deferredBursts.length > 0 &&
        this.latestRms <= this.rmsThreshold
      ) {
        const next = this.deferredBursts.shift()!;
        const sent = await this.executeBurst(next.cue, next.options);
        next.resolve(sent);
      }
    } finally {
      this.flushingDeferred = false;
    }
  }

  private async executeBurst(
    cue: HudCue,
    options: HudBurstOptions = {},
  ): Promise<number> {
    const frames = Math.max(1, options.frames ?? 3);
    const gap = Math.max(0, options.intervalMs ?? this.intervalMs);
    this.cancelBurst();
    const token = ++this.burstToken;
    const frame = this.renderJpeg(cue);
    if (frame === null) return 0;

    let sent = 0;
    for (let i = 0; i < frames; i++) {
      if (token !== this.burstToken) break;
      if (this.sender(frame, this.streamId) === true) sent++;
      if (i < frames - 1) {
        const alive = await new Promise<boolean>((resolve) => {
          this.burstResolve = () => resolve(false);
          this.burstTimer = setTimeout(() => {
            this.burstTimer = null;
            this.burstResolve = null;
            resolve(true);
          }, gap);
        });
        if (!alive) break;
      }
    }
    return sent;
  }

  /**
   * Starts continuous mode: sends the cue immediately and then once every
   * `intervalMs`. Calling `start` again swaps the displayed cue.
   */
  start(cue: HudCue): void {
    while (this.deferredBursts.length > 0) {
      this.deferredBursts.shift()!.resolve(0);
    }
    this.cancelBurst();
    this.continuousCue = cue;
    this.continuousFrame = this.renderJpeg(cue);
    this.pushContinuous();
    if (this.intervalId === null) {
      this.intervalId = setInterval(
        () => this.pushContinuous(),
        this.intervalMs,
      );
    }
  }

  /** Stops continuous mode, cancels any burst in flight, and clears deferred cues. */
  stop(): void {
    if (this.intervalId !== null) {
      clearInterval(this.intervalId);
      this.intervalId = null;
    }
    this.continuousCue = null;
    this.continuousFrame = null;
    while (this.deferredBursts.length > 0) {
      this.deferredBursts.shift()!.resolve(0);
    }
    this.cancelBurst();
  }

  /** Alias for `stop()`. */
  dispose(): void {
    this.stop();
  }

  private pushContinuous(): void {
    if (this.continuousCue === null) return;
    if (this.continuousFrame !== null) {
      this.sender(this.continuousFrame, this.streamId);
    }
  }

  private cancelBurst(): void {
    this.burstToken++;
    if (this.burstTimer !== null) {
      clearTimeout(this.burstTimer);
      this.burstTimer = null;
    }
    if (this.burstResolve) {
      const resolve = this.burstResolve;
      this.burstResolve = null;
      resolve();
    }
  }
}
