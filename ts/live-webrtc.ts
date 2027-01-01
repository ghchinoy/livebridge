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

import type {
  ContextUpdatePayload,
  GroundingMetadataEvent,
  InteractionStatus,
  SendToolResultOptions,
} from './live-socket.js';
import type {
  LiveRequestHeaders,
  LiveSessionCapabilities,
  LiveTransport,
  LiveTransportConnectOptions,
  LiveTransportKind,
} from './live-transport.js';
import { applyAudioSinkId } from './media-devices.js';
import {
  RollingCaptionAssembler,
  type InteractionsTranscriptEvent,
} from './rolling-captions.js';
import {
  TranscriptAssembler,
  type TranscriptItem,
} from './transcript-assembler.js';
import {
  VisualHudChannel,
  base64ByteLength,
  type VisualHudOptions,
} from './visual-hud.js';
import {
  decodeDataChannelPayload,
  normalizeWebRTCAnswerSdp,
  unpackInteractionsEvents,
} from './webrtc-sdp.js';

/** Model identifier of the full-duplex Live Interactions model. */
export const DUPLEX_MODEL = 'gemini-live-duplex-1';

/**
 * Cumulative usage across every WebRTC connection leg of an interaction.
 * Per-leg counters reset server-side on each warm reconnect, so prior legs are
 * committed and summed here.
 */
export interface WebRTCUsageStats {
  audioSeconds: number;
  audioVideoSeconds: number;
  inputTokens: number;
  outputTokens: number;
  thoughtTokens: number;
  googleSearches: number;
  /** Number of connection legs (1 for a session that never reconnected). */
  legs: number;
}

/** Derived connection quality tier from on-demand WebRTC `getStats()`. */
export type WebRTCConnectionQuality = 'excellent' | 'good' | 'poor' | 'unknown';

/** On-demand WebRTC audio/transport quality metrics sampled via `RTCPeerConnection.getStats()`. */
export interface WebRTCConnectionStats {
  quality: WebRTCConnectionQuality;
  rttMs: number | null;
  jitterMs: number | null;
  packetLossRatio: number | null;
  packetsReceived: number;
  packetsLost: number;
  timestampMs: number;
}

/** Callbacks shared by the constructor options and `connect()` options. */
export interface LiveWebRTCCallbacks {
  /** Microphone level in `[0, 1]` (same scale as `PcmMic`). */
  onRmsLevel?: (rms: number) => void;
  /** Fired with cumulative multi-leg usage after every `usage` event. */
  onUsage?: (usage: WebRTCUsageStats) => void;
  /** Fired for every `step.delta` event. */
  onStep?: (step: Record<string, unknown>) => void;
  /** Fired when remote audio playback is blocked or unblocked by autoplay policy. */
  onPlaybackBlocked?: (blocked: boolean, err?: unknown) => void;
}

export interface LiveWebRTCConnectOptions
  extends LiveTransportConnectOptions, LiveWebRTCCallbacks {}

export interface LiveWebRTCTransportOptions extends LiveWebRTCCallbacks {
  /** Remote-audio sink; an internal detached `<audio>` is created otherwise. */
  audioElement?: HTMLAudioElement;
  rtcConfiguration?: RTCConfiguration;
  /** Capture the microphone on connect (default `true`). */
  captureMic?: boolean;
  /**
   * Optional caller-owned microphone `MediaStream` (for example from a
   * persistent Web Audio `MediaStreamDestination`). When supplied, the
   * transport attaches it directly without calling `getUserMedia` and leaves
   * its tracks live on `disconnect()` / `cleanup()` so callers can reconnect
   * across two-layer sessions without recreating their audio graph.
   */
  micStream?: MediaStream;
  /**
   * Controls whether `disconnect()` / `cleanup()` calls `.stop()` on the
   * attached microphone stream's tracks. Defaults to `false` when `micStream`
   * is supplied (caller-owned) and `true` when acquired via `getUserMedia`.
   * Set to `false` when supplying a persistent stream via a custom
   * `getUserMedia` factory.
   */
  stopMicTracksOnDisconnect?: boolean;
  /**
   * Negotiate a send-only video transceiver so `setVideoTrack()` can attach a
   * native VP8 track via `RTCRtpSender.replaceTrack()` (default `true`).
   */
  videoTransceiver?: boolean;
  /** Max wait for ICE gathering before sending the offer (default 2500). */
  iceGatheringTimeoutMs?: number;
  /**
   * Grace window in ms for transient `connectionState === 'disconnected'`
   * events before treating the peer as dropped (default 5000). Set to 0 to
   * drop immediately on disconnected.
   */
  disconnectGraceMs?: number;
  /** Microphone level poll interval in ms (default 50). */
  rmsIntervalMs?: number;
  /** Fetch override (defaults to `globalThis.fetch`). */
  fetch?: typeof fetch;
  /** Optional static or async custom headers for broker HTTP requests. */
  headers?: LiveRequestHeaders;
  /** `RTCPeerConnection` factory override. */
  createPeerConnection?: (config?: RTCConfiguration) => RTCPeerConnection;
  /** `getUserMedia` override. */
  getUserMedia?: (constraints: MediaStreamConstraints) => Promise<MediaStream>;
}

interface Session {
  interactionId: string;
  model: string;
  sessionToken: string;
  toolEndpoint: string;
  reconnectEndpoint: string;
  closeEndpoint: string;
  serverTools: Set<string>;
  authToken: string;
  webrtcUrl: string;
}

const SESSION_HEADER = 'X-Livebridge-Session';
const DEFAULT_SCTP_MAX_MESSAGE_SIZE = 65536;
const SCTP_RAW_JPEG_RATIO = 0.72;
const MAX_BUFFERED_AMOUNT = 1 << 20;

function isPromiseLike<T>(value: unknown): value is PromiseLike<T> {
  return (
    value !== null &&
    (typeof value === 'object' || typeof value === 'function') &&
    typeof (value as { then?: unknown }).then === 'function'
  );
}

function str(value: unknown): string {
  return typeof value === 'string' ? value : '';
}

function num(value: unknown): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : 0;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

function emptyUsage(): WebRTCUsageStats {
  return {
    audioSeconds: 0,
    audioVideoSeconds: 0,
    inputTokens: 0,
    outputTokens: 0,
    thoughtTokens: 0,
    googleSearches: 0,
    legs: 0,
  };
}

function errMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/**
 * Zero-dependency `LiveTransport` for the Live Interactions API over WebRTC
 * (`gemini-live-duplex-1`, `gemini-live-1`).
 *
 * - Handshake: server-proxied SDP (`POST endpoint` with `{ offerSdp, ... }` ->
 *   `{ answerSdp, sessionToken, ... }`) or direct-token mode (broker returns
 *   `{ authToken, webrtcUrl }` and the browser POSTs `{ offer_sdp }` itself).
 * - Two `"events"` DataChannels: the client-created channel (id 0) carries
 *   outbound JSON; the server-initiated channel (id 1) carries inbound JSON as
 *   binary UTF-8. Both are decoded and unpacked.
 * - Opus RTP audio with native AEC/NS/AGC, `AnalyserNode` metering, and
 *   `track.enabled` muting (never `input.audio.stop`).
 * - Native VP8 video via `RTCRtpSender.replaceTrack()`; detaching always uses
 *   `replaceTrack(null)` + `track.stop()` so black frames are never billed.
 */
export class LiveWebRTCTransport implements LiveTransport {
  readonly kind: LiveTransportKind = 'webrtc';
  readonly transcriptAssembler = new TranscriptAssembler();
  readonly rollingCaptions = new RollingCaptionAssembler();

  status = 'Idle';
  isTerminating = false;
  sessionMode = 'voice';
  sessionModel = '';
  sessionLocation = '';
  interactionStatus: InteractionStatus | '' = '';
  resumptionHandle = '';
  resumable = false;

  private readonly settings: LiveWebRTCTransportOptions;
  private options: LiveWebRTCConnectOptions = {};
  private session: Session | null = null;
  private pc: RTCPeerConnection | null = null;
  private clientDC: RTCDataChannel | null = null;
  private generation = 0;
  private connectToken = 0;
  private inbox: Promise<void> = Promise.resolve();

  private micStream: MediaStream | null = null;
  private micTrack: MediaStreamTrack | null = null;
  private ownsMicStream = false;
  private micMuted = false;
  private audioContext: AudioContext | null = null;
  private rmsTimer: ReturnType<typeof setInterval> | null = null;
  private audioEl: HTMLAudioElement | null = null;
  private muted = false;
  private playbackBlocked = false;
  private playing = false;
  private selectedInputDeviceId = '';
  private selectedOutputDeviceId = '';

  private videoSender: RTCRtpSender | null = null;
  private videoTrack: MediaStreamTrack | null = null;
  private audioSender: RTCRtpSender | null = null;
  private disconnectGraceTimer: ReturnType<typeof setTimeout> | null = null;

  private committedUsage = emptyUsage();
  private legUsage = emptyUsage();
  private legCount = 0;

  private reconnecting = false;
  private tokenRevoked = false;
  private finalized = false;
  private notifiedDisconnect = false;
  private completionWaiter: (() => void) | null = null;
  private terminateTimer: ReturnType<typeof setTimeout> | null = null;
  private readonly seenCalls = new Set<string>();
  private readonly hudChannels = new Set<VisualHudChannel>();

  constructor(options: LiveWebRTCTransportOptions = {}) {
    this.settings = options;
    if (options.audioElement) {
      this.audioEl = options.audioElement;
    }
  }

  // ---- LiveTransport state -------------------------------------------------

  get capabilities(): LiveSessionCapabilities {
    const duplex = this.sessionModel.trim().startsWith('gemini-live-duplex');
    return {
      transport: 'webrtc',
      fullDuplex: duplex,
      supportsTextInput: !duplex,
      supportsAvatar: false,
      supportsContextUpdate: false,
      supportsVisualHud: true,
    };
  }

  get isConnected(): boolean {
    return this.clientDC !== null && this.clientDC.readyState === 'open';
  }

  get isConnecting(): boolean {
    return (
      !this.isTerminating &&
      (this.status === 'Connecting...' ||
        this.status === 'Negotiating...' ||
        this.status === 'Reconnecting...')
    );
  }

  get hasMicTrack(): boolean {
    return this.micTrack !== null && this.micTrack.readyState !== 'ended';
  }

  get hasVideoTrack(): boolean {
    return this.videoTrack !== null && this.videoTrack.readyState !== 'ended';
  }

  get audioElement(): HTMLAudioElement | null {
    return this.audioEl;
  }

  get isPlaybackBlocked(): boolean {
    return this.playbackBlocked;
  }

  get isPlaying(): boolean {
    return this.playing;
  }

  /**
   * Samples on-demand WebRTC connection quality metrics (`rttMs`, `jitterMs`,
   * `packetLossRatio`, and derived `quality` tier) from `pc.getStats()` with
   * zero background polling overhead. Returns `null` when no peer connection
   * is active or `getStats()` is unavailable.
   */
  async getConnectionStats(): Promise<WebRTCConnectionStats | null> {
    if (!this.pc || typeof this.pc.getStats !== 'function') {
      return null;
    }
    const report = await this.pc.getStats();
    let rttMs: number | null = null;
    let jitterMs: number | null = null;
    let packetsReceived = 0;
    let packetsLost = 0;
    let hasInboundAudio = false;

    report.forEach((entry: Record<string, unknown>) => {
      const type = str(entry.type);
      if (
        type === 'candidate-pair' &&
        (entry.state === 'succeeded' || entry.nominated === true) &&
        typeof entry.currentRoundTripTime === 'number' &&
        Number.isFinite(entry.currentRoundTripTime)
      ) {
        rttMs = Math.round(entry.currentRoundTripTime * 1000);
      } else if (
        type === 'inbound-rtp' &&
        (entry.kind === 'audio' || entry.mediaType === 'audio')
      ) {
        hasInboundAudio = true;
        if (typeof entry.jitter === 'number' && Number.isFinite(entry.jitter)) {
          jitterMs = Math.round(entry.jitter * 1000 * 10) / 10;
        }
        if (typeof entry.packetsReceived === 'number') {
          packetsReceived += entry.packetsReceived;
        }
        if (typeof entry.packetsLost === 'number') {
          packetsLost += Math.max(0, entry.packetsLost);
        }
      }
    });

    const totalPackets = packetsReceived + packetsLost;
    const packetLossRatio =
      hasInboundAudio && totalPackets > 0
        ? Math.round((packetsLost / totalPackets) * 10000) / 10000
        : null;

    let quality: WebRTCConnectionQuality = 'unknown';
    if (rttMs !== null || jitterMs !== null || packetLossRatio !== null) {
      if (
        (rttMs !== null && rttMs > 400) ||
        (packetLossRatio !== null && packetLossRatio > 0.05) ||
        (jitterMs !== null && jitterMs > 60)
      ) {
        quality = 'poor';
      } else if (
        (rttMs !== null && rttMs > 180) ||
        (packetLossRatio !== null && packetLossRatio > 0.02) ||
        (jitterMs !== null && jitterMs > 30)
      ) {
        quality = 'good';
      } else {
        quality = 'excellent';
      }
    }

    return {
      quality,
      rttMs,
      jitterMs,
      packetLossRatio,
      packetsReceived,
      packetsLost,
      timestampMs: Date.now(),
    };
  }

  get transcript(): TranscriptItem[] {
    return this.transcriptAssembler.entries;
  }

  /** Cumulative usage across all connection legs. */
  get usage(): WebRTCUsageStats {
    const a = this.committedUsage;
    const b = this.legUsage;
    return {
      audioSeconds: a.audioSeconds + b.audioSeconds,
      audioVideoSeconds: a.audioVideoSeconds + b.audioVideoSeconds,
      inputTokens: a.inputTokens + b.inputTokens,
      outputTokens: a.outputTokens + b.outputTokens,
      thoughtTokens: a.thoughtTokens + b.thoughtTokens,
      googleSearches: a.googleSearches + b.googleSearches,
      legs: this.legCount,
    };
  }

  get interactionId(): string {
    return this.session?.interactionId ?? '';
  }

  get isMuted(): boolean {
    return this.muted;
  }

  get isMicMuted(): boolean {
    return this.micMuted;
  }

  // ---- Connection ----------------------------------------------------------

  async connect(options: LiveWebRTCConnectOptions): Promise<void> {
    this.release(false);
    const token = ++this.connectToken;
    this.options = options;
    this.finalized = false;
    this.notifiedDisconnect = false;
    this.tokenRevoked = false;
    this.isTerminating = false;
    this.status = 'Connecting...';
    this.sessionModel = '';
    this.interactionStatus = '';
    this.resumptionHandle = '';
    this.resumable = false;
    this.session = null;
    this.committedUsage = emptyUsage();
    this.legUsage = emptyUsage();
    this.legCount = 0;
    this.seenCalls.clear();
    this.transcriptAssembler.reset();
    this.rollingCaptions.reset();
    this.options.onStateChange?.();

    try {
      const endpoint = options.endpoint ?? options.url;
      if (!endpoint) {
        throw new Error('LiveWebRTCTransport requires an endpoint.');
      }
      await this.openPeer(async (offerSdp) => {
        const extra = asRecord(options.initialPayload) ?? {};
        const customHeaders = await this.resolveHeaders();
        const body = await this.postJson(
          endpoint,
          { ...extra, offerSdp },
          customHeaders,
        );
        const session: Session = {
          interactionId: str(body.interactionId),
          model: str(body.model),
          sessionToken: str(body.sessionToken),
          toolEndpoint: str(body.toolEndpoint),
          reconnectEndpoint: str(body.reconnectEndpoint),
          closeEndpoint: str(body.closeEndpoint),
          serverTools: new Set(
            Array.isArray(body.serverTools)
              ? body.serverTools.filter(
                  (t): t is string => typeof t === 'string',
                )
              : [],
          ),
          authToken: str(body.authToken),
          webrtcUrl: str(body.webrtcUrl),
        };
        // If disconnect()/cleanup() ran while the startup POST was in flight,
        // revoke the newly minted upstream session immediately and bail before
        // mutating state, firing callbacks, or starting directAnswer().
        if (token !== this.connectToken || this.finalized) {
          this.revokeSessionRecord(session);
          return '';
        }
        this.session = session;
        this.sessionModel = session.model;
        this.resumptionHandle = session.interactionId;
        this.resumable = Boolean(
          session.reconnectEndpoint || (session.authToken && session.webrtcUrl),
        );
        if (Array.isArray(body.rejectedOverrides)) {
          const fields = body.rejectedOverrides.filter(
            (f): f is string => typeof f === 'string' && f.length > 0,
          );
          if (fields.length > 0) {
            this.options.onWarning?.(
              `Ignored disallowed session overrides: ${fields.join(', ')}`,
            );
          }
        }
        if (Array.isArray(body.toolsRejected)) {
          const rejectedTools = body.toolsRejected.filter(
            (t): t is string => typeof t === 'string' && t.length > 0,
          );
          if (rejectedTools.length > 0) {
            this.options.onToolsRejected?.(rejectedTools);
          }
        }
        if (Array.isArray(body.warnings)) {
          for (const w of body.warnings) {
            if (typeof w === 'string' && w) this.options.onWarning?.(w);
          }
        }
        const answer = str(body.answerSdp);
        if (answer) return answer;
        if (session.authToken && session.webrtcUrl) {
          return this.directAnswer(offerSdp, session);
        }
        throw new Error('Broker response had no answerSdp or authToken.');
      }, token);
      if (token !== this.connectToken) return;
      this.legCount = 1;
      this.status = this.isConnected ? 'Connected' : 'Negotiating...';
      this.options.onStateChange?.();
    } catch (err) {
      if (token !== this.connectToken) return;
      this.status = 'Error connecting';
      this.options.onWarning?.(`WebRTC connection failed: ${errMessage(err)}`);
      this.finalize('Error connecting');
      throw err;
    }
  }

  /**
   * Builds a fresh `RTCPeerConnection`, creates the client `"events"` channel,
   * attaches media, produces an offer, exchanges it via `exchange`, and applies
   * the normalized answer.
   */
  private async openPeer(
    exchange: (offerSdp: string) => Promise<string>,
    token: number,
  ): Promise<void> {
    const create =
      this.settings.createPeerConnection ??
      ((config?: RTCConfiguration) => new RTCPeerConnection(config));
    const pc = create(this.settings.rtcConfiguration);
    const gen = ++this.generation;
    this.pc = pc;
    this.videoSender = null;

    const dc = pc.createDataChannel('events');
    this.clientDC = dc;
    this.wireChannel(dc, gen, true);
    pc.addEventListener('datachannel', (ev: RTCDataChannelEvent) => {
      if (gen !== this.generation) return;
      this.wireChannel(ev.channel, gen, false);
    });
    pc.addEventListener('track', (ev: RTCTrackEvent) => {
      if (gen !== this.generation || ev.track.kind !== 'audio') return;
      const el = this.ensureAudioElement();
      el.srcObject = ev.streams[0] ?? new MediaStream([ev.track]);
      el.muted = this.muted;
      void el
        .play?.()
        .then(() => {
          if (gen !== this.generation || this.finalized) return;
          this.setPlaybackBlocked(false);
        })
        .catch((err: unknown) => {
          if (gen !== this.generation || this.finalized) return;
          this.setPlaybackBlocked(true, err);
          this.options.onWarning?.(
            `Remote audio playback blocked: ${errMessage(err)}`,
          );
        });
    });
    pc.addEventListener('connectionstatechange', () => {
      if (gen !== this.generation) return;
      if (pc.connectionState === 'connected') {
        this.clearDisconnectGraceTimer();
        if (this.status === 'Reconnecting...' && this.isConnected) {
          this.status = 'Connected';
          this.options.onStateChange?.();
        }
      } else if (pc.connectionState === 'disconnected') {
        if (!this.finalized && !this.isTerminating && !this.reconnecting) {
          const graceMs = this.settings.disconnectGraceMs ?? 5000;
          if (graceMs <= 0) {
            this.handleUnexpectedDrop('WebRTC connection disconnected.');
            return;
          }
          this.status = 'Reconnecting...';
          this.options.onStateChange?.();
          this.clearDisconnectGraceTimer();
          this.disconnectGraceTimer = setTimeout(() => {
            this.disconnectGraceTimer = null;
            if (
              gen === this.generation &&
              this.pc === pc &&
              pc.connectionState === 'disconnected'
            ) {
              this.handleUnexpectedDrop('WebRTC connection timed out.');
            }
          }, graceMs);
        }
      } else if (pc.connectionState === 'failed') {
        this.clearDisconnectGraceTimer();
        this.handleUnexpectedDrop('WebRTC connection failed.');
      } else if (pc.connectionState === 'closed') {
        this.clearDisconnectGraceTimer();
        this.handleUnexpectedDrop('WebRTC connection closed.');
      }
    });

    await this.attachMic(pc, token, gen);
    if (token !== this.connectToken || gen !== this.generation) return;
    if (this.settings.videoTransceiver !== false) {
      const tr = pc.addTransceiver('video', { direction: 'sendonly' });
      this.videoSender = tr.sender;
      if (this.videoTrack) {
        await tr.sender.replaceTrack(this.videoTrack);
        if (token !== this.connectToken || gen !== this.generation) return;
      }
    }

    const offer = await pc.createOffer();
    if (token !== this.connectToken || gen !== this.generation) return;
    await pc.setLocalDescription(offer);
    if (token !== this.connectToken || gen !== this.generation) return;
    await this.waitForIce(pc);
    if (token !== this.connectToken || gen !== this.generation) return;
    const offerSdp = pc.localDescription?.sdp ?? offer.sdp ?? '';

    const answer = await exchange(offerSdp);
    if (token !== this.connectToken || gen !== this.generation) return;
    await pc.setRemoteDescription({
      type: 'answer',
      sdp: normalizeWebRTCAnswerSdp(answer),
    });
  }

  private async directAnswer(
    offerSdp: string,
    session: Session,
  ): Promise<string> {
    const url = new URL(session.webrtcUrl, globalThis.location?.href);
    if (!url.searchParams.has('auth_token')) {
      url.searchParams.set('auth_token', session.authToken);
    }
    const body = await this.postJson(url.toString(), { offer_sdp: offerSdp });
    const answer = str(body.answer_sdp) || str(body.answerSdp);
    if (!answer) throw new Error(':webrtc response had no answer_sdp.');
    return answer;
  }

  private fetcher(): typeof fetch {
    return (
      this.settings.fetch ?? ((input, init) => globalThis.fetch(input, init))
    );
  }

  private resolveHeaders(
    settingsHeaders = this.settings.headers,
    optionHeaders = this.options.headers,
  ): Record<string, string> | Promise<Record<string, string>> {
    const fromSettings =
      typeof settingsHeaders === 'function'
        ? settingsHeaders()
        : settingsHeaders;
    const fromOptions =
      typeof optionHeaders === 'function' ? optionHeaders() : optionHeaders;
    if (isPromiseLike(fromSettings) || isPromiseLike(fromOptions)) {
      return Promise.all([fromSettings, fromOptions]).then(([a, b]) => ({
        ...(a ?? {}),
        ...(b ?? {}),
      }));
    }
    return { ...(fromSettings ?? {}), ...(fromOptions ?? {}) };
  }

  private async postJson(
    url: string,
    payload: unknown,
    extraHeaders: Record<string, string> = {},
  ): Promise<Record<string, unknown>> {
    const res = await this.fetcher()(url, {
      method: 'POST',
      headers: { ...extraHeaders, 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    if (!res.ok) {
      let detail = '';
      try {
        detail = (await res.text()).slice(0, 200);
      } catch {
        // ignore
      }
      throw new Error(`HTTP ${res.status}${detail ? `: ${detail}` : ''}`);
    }
    return asRecord(await res.json()) ?? {};
  }

  private waitForIce(pc: RTCPeerConnection): Promise<void> {
    if (pc.iceGatheringState === 'complete') return Promise.resolve();
    return new Promise((resolve) => {
      const done = () => {
        clearTimeout(timer);
        pc.removeEventListener('icegatheringstatechange', onChange);
        resolve();
      };
      const onChange = () => {
        if (pc.iceGatheringState === 'complete') done();
      };
      const timer = setTimeout(
        done,
        this.settings.iceGatheringTimeoutMs ?? 2500,
      );
      pc.addEventListener('icegatheringstatechange', onChange);
    });
  }

  private wireChannel(
    dc: RTCDataChannel,
    gen: number,
    isClient: boolean,
  ): void {
    dc.binaryType = 'arraybuffer';
    dc.addEventListener('message', (ev: MessageEvent) => {
      if (gen !== this.generation) return;
      this.enqueue(ev.data as string | ArrayBuffer | Blob);
    });
    if (isClient) {
      dc.addEventListener('open', () => {
        if (gen !== this.generation || this.finalized) return;
        if (!this.isTerminating) this.status = 'Connected';
        this.options.onStateChange?.();
      });
    }
    dc.addEventListener('close', () => {
      if (gen !== this.generation) return;
      this.handleUnexpectedDrop('WebRTC DataChannel closed.');
    });
    dc.addEventListener('error', (ev: Event) => {
      if (gen !== this.generation) return;
      const err = (ev as Event & { error?: { message?: string } }).error;
      const detail = err?.message ? `: ${err.message}` : '';
      this.handleUnexpectedDrop(`WebRTC DataChannel error${detail}.`);
    });
  }

  private handleUnexpectedDrop(warning: string): void {
    if (this.finalized || this.reconnecting) return;
    if (!this.isTerminating) {
      this.options.onWarning?.(warning);
    }
    this.finalize();
  }

  // ---- Inbound events ------------------------------------------------------

  private enqueue(data: string | ArrayBuffer | Blob): void {
    this.inbox = this.inbox.then(async () => {
      try {
        const text = await decodeDataChannelPayload(data);
        for (const ev of unpackInteractionsEvents(text)) {
          this.handleEvent(ev);
        }
      } catch (err) {
        console.error('Error handling WebRTC event', err);
      }
    });
  }

  private handleEvent(ev: Record<string, unknown>): void {
    const type = str(ev.event_type);
    switch (type) {
      case 'output.transcript.start':
      case 'output.transcript.delta':
      case 'output.transcript.stop':
        this.handleTranscript(type, ev);
        break;
      case 'function_call':
        this.handleFunctionCall(ev);
        break;
      case 'usage':
        this.handleUsage(ev);
        break;
      case 'step.delta':
        (this.options.onStep ?? this.settings.onStep)?.(ev);
        this.handleStepGrounding(ev);
        break;
      case 'interaction.requires_reconnection':
        void this.warmReconnect();
        break;
      case 'interaction.completed':
        this.completionWaiter?.();
        break;
      case 'interaction.status_update': {
        const status = str(ev.status);
        if (status) {
          this.interactionStatus = status;
          this.options.onInteractionStatus?.(status);
          this.options.onStateChange?.();
        }
        if (asRecord(ev.usage)) {
          this.handleUsage(ev);
        }
        break;
      }
      case 'proactive_alert':
        this.options.onProactiveAlert?.(ev);
        break;
      case 'error': {
        const detail = asRecord(ev.error);
        this.options.onWarning?.(
          str(detail?.message) || str(ev.message) || 'Live interaction error.',
        );
        break;
      }
      // Empty wrappers and events with no client-visible effect. Notably,
      // `output.interrupted` is never used to hard-flush audio on duplex.
      case 'step.start':
      case 'step.stop':
      case 'output.audio.start':
      case 'output.interrupted':
        break;
      default:
        if (type) this.options.onCustomMessage?.(ev);
    }
  }

  private handleTranscript(type: string, ev: Record<string, unknown>): void {
    const id = str(ev.transcript_id);
    const role = ev.source === 'user' ? 'user' : 'assistant';
    if (id) {
      if (type === 'output.transcript.start') {
        this.transcriptAssembler.startStreamTurn(id, role);
      } else if (type === 'output.transcript.delta') {
        this.transcriptAssembler.appendStreamDelta(id, str(ev.text), {
          isInterim: ev.transcription_type === 'interim',
          role,
        });
      } else {
        this.transcriptAssembler.stopStreamTurn(id);
      }
    }
    this.rollingCaptions.handleEvent(
      ev as unknown as InteractionsTranscriptEvent,
    );
    this.options.onStateChange?.();
  }

  private handleStepGrounding(ev: Record<string, unknown>): void {
    const delta = asRecord(ev.delta);
    if (!delta) return;
    const deltaType = str(delta.type);
    if (deltaType === 'google_search_call') {
      const args = asRecord(delta.arguments);
      const rawQueries = Array.isArray(args?.queries) ? args.queries : [];
      const webSearchQueries = rawQueries.filter(
        (q): q is string => typeof q === 'string' && q.length > 0,
      );
      if (webSearchQueries.length > 0) {
        this.options.onGroundingMetadata?.({ webSearchQueries }, ev);
      }
      return;
    }
    if (deltaType === 'google_search_result') {
      const results = Array.isArray(delta.result) ? delta.result : [];
      const meta: GroundingMetadataEvent = {};
      const chunks: Array<{ web?: { title?: string; uri?: string } }> = [];
      for (const entry of results) {
        const item = asRecord(entry);
        if (!item) continue;
        const suggestions =
          str(item.search_suggestions) || str(item.rendered_content);
        if (suggestions && !meta.searchEntryPoint) {
          meta.searchEntryPoint = { renderedContent: suggestions };
        }
        const uri = str(item.uri) || str(item.url);
        const title = str(item.title);
        if (uri || title) {
          chunks.push({
            web: {
              ...(title ? { title } : {}),
              ...(uri ? { uri } : {}),
            },
          });
        }
      }
      if (chunks.length > 0) {
        meta.groundingChunks = chunks;
      }
      if (meta.searchEntryPoint || meta.groundingChunks) {
        this.options.onGroundingMetadata?.(meta, ev);
      }
    }
  }

  private handleUsage(ev: Record<string, unknown>): void {
    const u = asRecord(ev.usage) ?? ev;
    const pick = (fallback: number, ...keys: string[]): number => {
      for (const k of keys) {
        if (typeof u[k] === 'number') return num(u[k]);
      }
      return fallback;
    };
    let googleSearches = pick(
      -1,
      'total_google_searches',
      'google_searches',
      'total_google_search_calls',
    );
    if (googleSearches < 0 && Array.isArray(u.grounding_tool_count)) {
      let sum = 0;
      let matched = false;
      for (const entry of u.grounding_tool_count) {
        const rec = asRecord(entry);
        if (
          rec &&
          str(rec.type) === 'google_search' &&
          typeof rec.count === 'number'
        ) {
          sum += num(rec.count);
          matched = true;
        }
      }
      if (matched) googleSearches = sum;
    }
    this.legUsage = {
      audioSeconds: pick(
        this.legUsage.audioSeconds,
        'total_audio_seconds',
        'audio_seconds',
      ),
      audioVideoSeconds: pick(
        this.legUsage.audioVideoSeconds,
        'total_audio_video_seconds',
        'audio_video_seconds',
      ),
      inputTokens: pick(
        this.legUsage.inputTokens,
        'total_input_tokens',
        'input_tokens',
      ),
      outputTokens: pick(
        this.legUsage.outputTokens,
        'total_output_tokens',
        'output_tokens',
      ),
      thoughtTokens: pick(
        this.legUsage.thoughtTokens,
        'total_thought_tokens',
        'thought_tokens',
      ),
      googleSearches:
        googleSearches >= 0 ? googleSearches : this.legUsage.googleSearches,
      legs: 0,
    };
    const snapshot = this.usage;
    (this.options.onUsage ?? this.settings.onUsage)?.(snapshot);
  }

  // ---- Tools ---------------------------------------------------------------

  private handleFunctionCall(ev: Record<string, unknown>): void {
    const id = str(ev.call_id) || str(ev.id);
    const name = str(ev.name);
    if (!id || !name) return;
    if (this.seenCalls.has(id)) return;
    this.seenCalls.add(id);

    let args = asRecord(ev.arguments);
    if (!args && typeof ev.arguments === 'string') {
      try {
        args = asRecord(JSON.parse(ev.arguments));
      } catch {
        args = null;
      }
    }
    args ??= {};

    this.transcriptAssembler.addToolCall({ id, name, args });
    this.options.onStateChange?.();

    const session = this.session;
    if (session && session.toolEndpoint && session.serverTools.has(name)) {
      void this.relayServerTool(session, id, name, args);
    } else {
      this.options.onToolCall?.({ id, name, args });
    }
  }

  private async relayServerTool(
    session: Session,
    id: string,
    name: string,
    args: Record<string, unknown>,
  ): Promise<void> {
    const started = performance.now();
    let result: Record<string, unknown>;
    let serverExecMs: number | undefined;
    try {
      const headers: Record<string, string> = {
        ...(await this.resolveHeaders()),
      };
      if (session.sessionToken) {
        headers[SESSION_HEADER] = session.sessionToken;
      }
      const body = await this.postJson(
        session.toolEndpoint,
        {
          interactionId: session.interactionId,
          callId: id,
          name,
          args,
        },
        headers,
      );
      if (typeof body.execMs === 'number' && Number.isFinite(body.execMs)) {
        serverExecMs = body.execMs;
      }
      result = asRecord(body.result) ?? body;
    } catch (err) {
      result = { error: errMessage(err) };
    }
    const roundTripMs = Math.max(0, Math.round(performance.now() - started));
    this.transcriptAssembler.setToolCallResult(id, result);
    this.options.onStateChange?.();
    this.options.onToolTiming?.({
      id,
      name,
      roundTripMs,
      ...(serverExecMs !== undefined ? { execMs: serverExecMs } : {}),
    });
    this.sendToolResult(id, name, result);
  }

  sendToolResult(
    id: string,
    name: string,
    result: Record<string, unknown>,
    _options?: SendToolResultOptions,
  ): void {
    this.sendPayload({
      event_type: 'function_result',
      call_id: id,
      name,
      result,
    });
  }

  // ---- Outbound ------------------------------------------------------------

  sendPayload(payload: Record<string, unknown>): void {
    this.sendJson(payload);
  }

  private sendJson(payload: Record<string, unknown>): boolean {
    const dc = this.clientDC;
    if (!dc || dc.readyState !== 'open') return false;
    dc.send(JSON.stringify(payload));
    return true;
  }

  /** Audio flows over RTP; PCM chunks are ignored on this transport. */
  sendAudioChunk(_base64Data: string): void {}

  /** Never sends `input.audio.stop` (it silently stalls duplex inference). */
  sendAudioStreamEnd(): boolean {
    return false;
  }

  sendVideoFrame(
    base64Jpeg: string,
    mimeType = 'image/jpeg',
    streamId = 'media',
  ): boolean {
    return this.trySendVideoFrame(base64Jpeg, mimeType, streamId);
  }

  /** Maximum raw JPEG byte size accepted over the events DataChannel. */
  get maxVideoFrameBytes(): number {
    const max = this.pc?.sctp?.maxMessageSize ?? DEFAULT_SCTP_MAX_MESSAGE_SIZE;
    return Math.floor(max * SCTP_RAW_JPEG_RATIO);
  }

  private trySendVideoFrame(
    base64Jpeg: string,
    mimeType: string,
    streamId: string,
  ): boolean {
    const dc = this.clientDC;
    if (!dc || dc.readyState !== 'open') return false;
    const bytes = base64ByteLength(base64Jpeg);
    const ceiling = this.maxVideoFrameBytes;
    if (bytes > ceiling) {
      this.options.onWarning?.(
        `Dropped ${streamId} video frame: ${bytes} bytes exceeds the ${ceiling} byte DataChannel ceiling.`,
      );
      return false;
    }
    if (dc.bufferedAmount > MAX_BUFFERED_AMOUNT) return false;
    return this.sendJson({
      event_type: 'input.video.append',
      stream_id: streamId,
      mime_type: mimeType,
      data: base64Jpeg,
    });
  }

  /**
   * Creates a `VisualHudChannel` that sends cue cards on `stream_id: "hud"`
   * over this transport's events DataChannel and automatically receives
   * microphone RMS updates for `deferWhileSpeaking` speech gating.
   */
  createHudChannel(options: VisualHudOptions = {}): VisualHudChannel {
    const streamId = options.streamId ?? 'hud';
    const channel = new VisualHudChannel(
      (base64Jpeg, id) =>
        this.trySendVideoFrame(base64Jpeg, 'image/jpeg', id || streamId),
      { ...options, streamId },
    );
    this.hudChannels.add(channel);
    const origStop = channel.stop.bind(channel);
    channel.stop = () => {
      this.hudChannels.delete(channel);
      origStop();
    };
    return channel;
  }

  /** Text input is only supported on non-duplex models. */
  sendText(rawText: string): boolean {
    const text = rawText.trim();
    if (!text || !this.capabilities.supportsTextInput) return false;
    if (!this.sendJson({ event_type: 'input.text.append', text })) {
      return false;
    }
    this.transcriptAssembler.addUserText(text);
    this.options.onStateChange?.();
    return true;
  }

  /** Mid-session context updates are not supported over WebRTC. */
  sendContextUpdate(_update: ContextUpdatePayload): boolean {
    return false;
  }

  // ---- Media ---------------------------------------------------------------

  private async attachMic(
    pc: RTCPeerConnection,
    token: number,
    gen: number,
  ): Promise<void> {
    if (this.settings.captureMic === false) {
      const tr = pc.addTransceiver('audio', { direction: 'recvonly' });
      this.audioSender = tr.sender;
      return;
    }
    try {
      if (!this.micStream) {
        if (this.settings.micStream) {
          this.micStream = this.settings.micStream;
          this.ownsMicStream = false;
        } else {
          const getUserMedia =
            this.settings.getUserMedia ??
            ((c: MediaStreamConstraints) =>
              navigator.mediaDevices.getUserMedia(c));
          const acquired = await getUserMedia({
            audio: {
              echoCancellation: true,
              noiseSuppression: true,
              autoGainControl: true,
              ...(this.selectedInputDeviceId
                ? { deviceId: { exact: this.selectedInputDeviceId } }
                : {}),
            },
          });
          // Guard against disconnect/unmount while getUserMedia was pending
          // (e.g. React StrictMode double-mount) so tracks never leak live.
          if (
            token !== this.connectToken ||
            gen !== this.generation ||
            this.finalized
          ) {
            if (this.settings.stopMicTracksOnDisconnect ?? true) {
              for (const t of acquired.getTracks()) t.stop();
            }
            return;
          }
          this.micStream = acquired;
          this.ownsMicStream = true;
        }
        this.micTrack = this.micStream.getAudioTracks()[0] ?? null;
        if (this.micTrack) {
          this.micTrack.enabled = !this.micMuted;
          const trackSettings =
            typeof this.micTrack.getSettings === 'function'
              ? this.micTrack.getSettings()
              : undefined;
          if (trackSettings?.echoCancellation === false) {
            this.options.onWarning?.(
              'Microphone track has echoCancellation disabled; speakerphone echo may leak into USER_ASR during the opening seconds before server-side AEC converges.',
            );
          }
        }
        this.startMeter();
      }
      if (!this.micTrack) throw new Error('no audio track');
      this.audioSender = pc.addTrack(this.micTrack, this.micStream);
    } catch (err) {
      this.options.onWarning?.(`Microphone unavailable: ${errMessage(err)}`);
      const tr = pc.addTransceiver('audio', { direction: 'recvonly' });
      this.audioSender = tr.sender;
    }
  }

  /**
   * Acquires or unmutes the microphone on an active WebRTC session. When
   * initial mic capture was disabled or failed, requests `getUserMedia` and
   * attaches the new audio track via `RTCRtpSender.replaceTrack()`.
   */
  async enableMic(): Promise<boolean> {
    if (this.hasMicTrack) {
      this.setMicMuted(false);
      return true;
    }
    const pc = this.pc;
    if (!pc || this.finalized) {
      return false;
    }
    const token = this.connectToken;
    const gen = this.generation;
    const getUserMedia =
      this.settings.getUserMedia ??
      ((c: MediaStreamConstraints) => navigator.mediaDevices.getUserMedia(c));
    const acquired = await getUserMedia({
      audio: {
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
        ...(this.selectedInputDeviceId
          ? { deviceId: { exact: this.selectedInputDeviceId } }
          : {}),
      },
    });
    if (
      token !== this.connectToken ||
      gen !== this.generation ||
      this.finalized
    ) {
      if (this.settings.stopMicTracksOnDisconnect ?? true) {
        for (const t of acquired.getTracks()) t.stop();
      }
      return false;
    }
    const track = acquired.getAudioTracks()[0] ?? null;
    if (!track) {
      for (const t of acquired.getTracks()) t.stop();
      throw new Error('No audio track returned by microphone.');
    }
    this.micStream = acquired;
    this.micTrack = track;
    this.ownsMicStream = true;
    this.micMuted = false;
    track.enabled = true;
    if (this.audioSender) {
      await this.audioSender.replaceTrack(track);
    } else {
      this.audioSender = pc.addTrack(track, acquired);
    }
    this.startMeter();
    this.options.onStateChange?.();
    return true;
  }

  /**
   * Switches the active microphone input device (or `''` / `null` for default)
   * on an active WebRTC session via `RTCRtpSender.replaceTrack()` without
   * renegotiation or dropping the session.
   */
  async setInputDevice(deviceId: string | null): Promise<boolean> {
    const normalized = (deviceId ?? '').trim();
    this.selectedInputDeviceId = normalized;
    if (!this.pc || this.finalized) {
      return true;
    }
    const token = this.connectToken;
    const gen = this.generation;
    const getUserMedia =
      this.settings.getUserMedia ??
      ((c: MediaStreamConstraints) => navigator.mediaDevices.getUserMedia(c));
    const acquired = await getUserMedia({
      audio: {
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
        ...(normalized ? { deviceId: { exact: normalized } } : {}),
      },
    });
    if (
      token !== this.connectToken ||
      gen !== this.generation ||
      this.finalized
    ) {
      for (const t of acquired.getTracks()) t.stop();
      return false;
    }
    const track = acquired.getAudioTracks()[0] ?? null;
    if (!track) {
      for (const t of acquired.getTracks()) t.stop();
      throw new Error('No audio track returned by selected microphone.');
    }
    const prevStream = this.micStream;
    const prevOwned = this.ownsMicStream;
    track.enabled = !this.micMuted;
    if (this.audioSender) {
      await this.audioSender.replaceTrack(track);
    } else {
      this.audioSender = this.pc.addTrack(track, acquired);
    }
    if (this.rmsTimer !== null) {
      clearInterval(this.rmsTimer);
      this.rmsTimer = null;
    }
    if (this.audioContext) {
      void this.audioContext.close().catch(() => {});
      this.audioContext = null;
    }
    this.micStream = acquired;
    this.micTrack = track;
    this.ownsMicStream = true;
    if (prevStream && (this.settings.stopMicTracksOnDisconnect ?? prevOwned)) {
      prevStream.getTracks().forEach((t) => t.stop());
    }
    this.startMeter();
    this.options.onStateChange?.();
    return true;
  }

  /**
   * Routes remote WebRTC audio output to the specified speaker `deviceId` (or
   * `''` / `null` for default) via `HTMLAudioElement.setSinkId()` when
   * supported by the browser.
   */
  async setOutputDevice(deviceId: string | null): Promise<boolean> {
    const normalized = (deviceId ?? '').trim();
    this.selectedOutputDeviceId = normalized;
    if (!this.audioEl) {
      return true;
    }
    return applyAudioSinkId(
      this.audioEl as unknown as { setSinkId?: (id: string) => Promise<void> },
      normalized,
    );
  }

  /**
   * Attempts to unlock remote WebRTC `<audio>` playback (typically from a user
   * gesture after browser autoplay policy blocked initial playback).
   */
  async resumePlayback(): Promise<boolean> {
    if (!this.audioEl) return false;
    try {
      await this.audioEl.play();
      this.setPlaybackBlocked(false);
      return true;
    } catch (err) {
      this.setPlaybackBlocked(true, err);
      return false;
    }
  }

  private startMeter(): void {
    if (!this.micStream || this.rmsTimer !== null) return;
    try {
      const ctx = new AudioContext();
      this.audioContext = ctx;
      void ctx.resume().catch(() => {});
      const analyser = ctx.createAnalyser();
      analyser.fftSize = 1024;
      ctx.createMediaStreamSource(this.micStream).connect(analyser);
      const buf = new Float32Array(analyser.fftSize);
      this.rmsTimer = setInterval(() => {
        let rms = 0;
        if (!this.micMuted) {
          analyser.getFloatTimeDomainData(buf);
          let sumSq = 0;
          for (let i = 0; i < buf.length; i++) sumSq += buf[i] * buf[i];
          rms = Math.min(1, Math.sqrt(sumSq / buf.length));
        }
        this.emitRms(rms);
      }, this.settings.rmsIntervalMs ?? 50);
    } catch (err) {
      this.options.onWarning?.(`Mic metering unavailable: ${errMessage(err)}`);
    }
  }

  /**
   * Mutes or unmutes the microphone via `track.enabled`. Never sends
   * `input.audio.stop`.
   */
  setMicMuted(muted: boolean): void {
    this.micMuted = muted;
    if (this.micTrack) this.micTrack.enabled = !muted;
    if (muted) this.emitRms(0);
  }

  private emitRms(rms: number): void {
    for (const ch of this.hudChannels) {
      ch.updateMicRms(rms);
    }
    (this.options.onRmsLevel ?? this.settings.onRmsLevel)?.(rms);
  }

  /** Mutes or unmutes remote model audio playback. */
  setMuted(muted: boolean): void {
    this.muted = muted;
    if (this.audioEl) this.audioEl.muted = muted;
  }

  /**
   * Attaches, swaps (`replaceTrack`, zero renegotiation) or detaches the native
   * video track. `null` calls `replaceTrack(null)` and stops the previous track
   * so audio+video billing drops back to audio-only; `track.enabled = false` is
   * deliberately never used because it still emits billed black frames.
   */
  async setVideoTrack(track: MediaStreamTrack | null): Promise<void> {
    const previous = this.videoTrack;
    this.videoTrack = track;
    if (this.videoSender) {
      await this.videoSender.replaceTrack(track);
    } else if (track) {
      this.options.onWarning?.(
        'No video transceiver is negotiated; the track will attach on the next connection.',
      );
    }
    if (track === null && previous) {
      previous.stop();
    }
  }

  private ensureAudioElement(): HTMLAudioElement {
    if (!this.audioEl) {
      const el = document.createElement('audio');
      el.autoplay = true;
      el.setAttribute('playsinline', '');
      this.audioEl = el;
    }
    if (this.selectedOutputDeviceId) {
      void applyAudioSinkId(
        this.audioEl as unknown as {
          setSinkId?: (id: string) => Promise<void>;
        },
        this.selectedOutputDeviceId,
      ).catch(() => {});
    }
    this.bindAudioElementListeners(this.audioEl);
    return this.audioEl;
  }

  private boundAudioEl: HTMLAudioElement | null = null;
  private readonly handleAudioPlaying = (): void => {
    this.setPlaybackBlocked(false);
    if (!this.playing) {
      this.playing = true;
      this.options.onStateChange?.();
    }
  };
  private readonly handleAudioPause = (): void => {
    if (this.playing) {
      this.playing = false;
      this.options.onStateChange?.();
    }
  };

  private bindAudioElementListeners(el: HTMLAudioElement): void {
    if (this.boundAudioEl === el) return;
    if (
      this.boundAudioEl &&
      typeof this.boundAudioEl.removeEventListener === 'function'
    ) {
      this.boundAudioEl.removeEventListener('playing', this.handleAudioPlaying);
      this.boundAudioEl.removeEventListener('pause', this.handleAudioPause);
      this.boundAudioEl.removeEventListener('ended', this.handleAudioPause);
    }
    this.boundAudioEl = el;
    if (typeof el.addEventListener === 'function') {
      el.addEventListener('playing', this.handleAudioPlaying);
      el.addEventListener('pause', this.handleAudioPause);
      el.addEventListener('ended', this.handleAudioPause);
    }
  }

  private setPlaybackBlocked(blocked: boolean, err?: unknown): void {
    if (this.playbackBlocked === blocked) return;
    this.playbackBlocked = blocked;
    (this.options.onPlaybackBlocked ?? this.settings.onPlaybackBlocked)?.(
      blocked,
      err,
    );
    this.options.onStateChange?.();
  }

  private clearDisconnectGraceTimer(): void {
    if (this.disconnectGraceTimer !== null) {
      clearTimeout(this.disconnectGraceTimer);
      this.disconnectGraceTimer = null;
    }
  }

  // ---- Reconnect -----------------------------------------------------------

  private async warmReconnect(): Promise<void> {
    const session = this.session;
    if (!session || this.reconnecting || this.isTerminating || this.finalized) {
      return;
    }
    this.reconnecting = true;
    const token = this.connectToken;
    try {
      this.sendJson({ event_type: 'interaction.disconnect' });
      this.commitLegUsage();
      this.status = 'Reconnecting...';
      this.options.onStateChange?.();
      this.closePeer();

      await this.openPeer(async (offerSdp) => {
        if (session.reconnectEndpoint) {
          const headers: Record<string, string> = {
            ...(await this.resolveHeaders()),
          };
          if (session.sessionToken) {
            headers[SESSION_HEADER] = session.sessionToken;
          }
          const body = await this.postJson(
            session.reconnectEndpoint,
            { interactionId: session.interactionId, offerSdp },
            headers,
          );
          const refreshed = str(body.sessionToken);
          if (refreshed) session.sessionToken = refreshed;
          const answer = str(body.answerSdp);
          if (!answer) throw new Error('Reconnect response had no answerSdp.');
          return answer;
        }
        if (session.authToken && session.webrtcUrl) {
          return this.directAnswer(offerSdp, session);
        }
        throw new Error('No reconnect route available.');
      }, token);
      if (token !== this.connectToken) return;
      this.legCount++;
      this.status = this.isConnected ? 'Connected' : 'Negotiating...';
      this.options.onStateChange?.();
    } catch (err) {
      if (token !== this.connectToken) return;
      this.options.onWarning?.(`WebRTC reconnect failed: ${errMessage(err)}`);
      this.finalize();
    } finally {
      this.reconnecting = false;
    }
  }

  private commitLegUsage(): void {
    const a = this.committedUsage;
    const b = this.legUsage;
    this.committedUsage = {
      audioSeconds: a.audioSeconds + b.audioSeconds,
      audioVideoSeconds: a.audioVideoSeconds + b.audioVideoSeconds,
      inputTokens: a.inputTokens + b.inputTokens,
      outputTokens: a.outputTokens + b.outputTokens,
      thoughtTokens: a.thoughtTokens + b.thoughtTokens,
      googleSearches: a.googleSearches + b.googleSearches,
      legs: 0,
    };
    this.legUsage = emptyUsage();
  }

  // ---- Teardown ------------------------------------------------------------

  /**
   * Requests a clean shutdown: sends `interaction.complete`, waits (bounded by
   * `terminateTimeoutMs`, default 5000) for `interaction.completed`, revokes the
   * session via `DELETE closeEndpoint`, releases media, and closes the peer.
   */
  terminate(): void {
    if (this.isTerminating || this.finalized) return;
    this.isTerminating = true;
    this.status = 'Disconnecting...';
    this.options.onStateChange?.();
    this.options.onBeforeTerminate?.();
    if (this.micTrack) this.micTrack.enabled = false;

    if (!this.sendJson({ event_type: 'interaction.complete' })) {
      this.finalize();
      return;
    }
    const timeoutMs = this.options.terminateTimeoutMs ?? 5000;
    const done = () => {
      this.completionWaiter = null;
      if (this.terminateTimer !== null) {
        clearTimeout(this.terminateTimer);
        this.terminateTimer = null;
      }
      this.finalize();
    };
    this.completionWaiter = done;
    this.terminateTimer = setTimeout(done, timeoutMs);
  }

  /** Immediately tears down the session without waiting for a farewell. */
  disconnect(): void {
    if (!this.finalized) {
      this.sendJson({ event_type: 'interaction.complete' });
    }
    this.finalize();
  }

  /** Releases all local resources (and revokes the session best-effort). */
  cleanup(): void {
    this.release();
  }

  private finalize(status = 'Disconnected'): void {
    this.release();
    this.status = status;
    this.options.onStateChange?.();
    if (!this.notifiedDisconnect) {
      this.notifiedDisconnect = true;
      this.options.onDisconnected?.();
    }
  }

  private release(stopVideo = true): void {
    this.connectToken++;
    this.clearDisconnectGraceTimer();
    if (this.terminateTimer !== null) {
      clearTimeout(this.terminateTimer);
      this.terminateTimer = null;
    }
    this.completionWaiter = null;
    this.isTerminating = false;
    this.finalized = true;
    this.playing = false;
    this.setPlaybackBlocked(false);
    this.audioSender = null;
    this.revokeSession();
    this.hudChannels.clear();
    if (stopVideo) this.detachVideo();
    this.closePeer();
    this.releaseMic();
    if (this.audioEl) {
      this.audioEl.srcObject = null;
    }
  }

  private revokeSession(): void {
    const session = this.session;
    if (!session || this.tokenRevoked || !session.closeEndpoint) return;
    this.tokenRevoked = true;
    this.revokeSessionRecord(session);
  }

  private revokeSessionRecord(session: Session): void {
    if (!session.closeEndpoint) return;
    const fetcher = this.fetcher();
    const closeEndpoint = session.closeEndpoint;
    const sessionToken = session.sessionToken;
    const sendDelete = (customHeaders: Record<string, string>): void => {
      const headers: Record<string, string> = { ...customHeaders };
      if (sessionToken) {
        headers[SESSION_HEADER] = sessionToken;
      }
      try {
        void Promise.resolve(
          fetcher(closeEndpoint, {
            method: 'DELETE',
            headers,
            keepalive: true,
          }),
        ).catch(() => {});
      } catch {
        // best-effort
      }
    };
    try {
      const resolved = this.resolveHeaders();
      if (isPromiseLike(resolved)) {
        void resolved.then(sendDelete, () => {
          // best-effort
        });
      } else {
        sendDelete(resolved);
      }
    } catch {
      // best-effort
    }
  }

  private detachVideo(): void {
    const track = this.videoTrack;
    this.videoTrack = null;
    if (track) {
      void this.videoSender?.replaceTrack(null).catch(() => {});
      track.stop();
    }
    this.videoSender = null;
  }

  private closePeer(): void {
    this.generation++;
    const pc = this.pc;
    this.pc = null;
    this.clientDC = null;
    if (pc) {
      try {
        pc.close();
      } catch {
        // already closed
      }
    }
  }

  /**
   * Detaches and returns the currently active microphone `MediaStream` without
   * stopping its tracks, so callers (including `LiveSession.disconnect({
   * preserveMic: true })`) can reuse live tracks across two-layer reconnects.
   */
  detachMicStream(): MediaStream | null {
    const stream = this.micStream;
    if (this.rmsTimer !== null) {
      clearInterval(this.rmsTimer);
      this.rmsTimer = null;
      this.emitRms(0);
    }
    if (this.audioContext) {
      void this.audioContext.close().catch(() => {});
      this.audioContext = null;
    }
    this.micStream = null;
    this.micTrack = null;
    this.ownsMicStream = false;
    return stream;
  }

  private releaseMic(): void {
    if (this.rmsTimer !== null) {
      clearInterval(this.rmsTimer);
      this.rmsTimer = null;
      this.emitRms(0);
    }
    if (this.audioContext) {
      void this.audioContext.close().catch(() => {});
      this.audioContext = null;
    }
    const shouldStopTracks =
      this.settings.stopMicTracksOnDisconnect ?? this.ownsMicStream;
    if (this.micStream && shouldStopTracks) {
      this.micStream.getTracks().forEach((t) => t.stop());
    }
    this.micStream = null;
    this.micTrack = null;
    this.ownsMicStream = false;
  }
}
