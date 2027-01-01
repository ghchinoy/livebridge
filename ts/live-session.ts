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

import {
  appendTicketToUrl,
  DEFAULT_TICKET_QUERY_PARAM,
  fetchAuthConfig,
  fetchWebSocketTicket,
  WebSocketTicketError,
  type AuthConfig,
} from './auth.js';
import { ChimeSynth, type ChimePreset } from './chime-synth.js';
import { Fmp4Player } from './fmp4-player.js';
import {
  LiveSocketClient,
  type ContextUpdatePayload,
  type GroundingMetadataEvent,
  type InteractionStatus,
  type MediaResolution,
  type SandboxArtifactEvent,
  type SandboxStepEvent,
  type SessionResumptionUpdate,
  type ThinkingLevel,
  type ToolTimingEvent,
  type TurnCoverage,
} from './live-socket.js';
import {
  LiveSocketTransport,
  type LiveRequestHeaders,
  type LiveSessionCapabilities,
  type LiveTransport,
  type LiveTransportKind,
} from './live-transport.js';
import {
  LiveWebRTCTransport,
  type LiveWebRTCConnectOptions,
  type LiveWebRTCTransportOptions,
  type WebRTCConnectionStats,
  type WebRTCUsageStats,
} from './live-webrtc.js';
import {
  applyAudioSinkId,
  listMediaDevices as listBrowserMediaDevices,
  watchMediaDevices as watchBrowserMediaDevices,
  type MediaDeviceSnapshot,
} from './media-devices.js';
import {
  classifyMediaError,
  type LiveMediaError,
  type MediaErrorSource,
} from './media-errors.js';
import { PcmMic } from './pcm-mic.js';
import { PcmPlayer } from './pcm-player.js';
import {
  computeReconnectDelayMs,
  isNonRetryableCloseCode,
  resolveReconnectPolicy,
  type ReconnectPolicy,
  type ReconnectingEventDetail,
} from './reconnect.js';
import type { RollingCaptionAssembler } from './rolling-captions.js';
import type { TranscriptItem } from './transcript-assembler.js';
import {
  VisionCapture,
  type PreviewElementProvider,
} from './vision-capture.js';
import type { VisualHudChannel, VisualHudOptions } from './visual-hud.js';
import type { PageToolSpec, WebmcpToolHost } from './webmcp-host.js';

/**
 * Typed initial session configuration mirroring Go `livebridge.SessionSpec`
 * JSON wire fields for `LiveSessionConnectOptions.initialPayload`.
 */
export interface SessionSpec {
  mode?: LiveSessionMode;
  liveModel?: string;
  liveLocation?: string;
  avatarType?: 'preset' | 'custom' | string;
  avatarData?: string;
  videoBitrateBps?: number;
  audioBitrateBps?: number;
  voiceName?: string;
  languageCode?: string;
  welcomeMessage?: string;
  systemInstruction?: string;
  groundingContext?: string;
  adaptationPhrases?: string[];
  silenceDurationMs?: number;
  prefixPaddingMs?: number;
  startOfSpeechSensitivity?: string;
  endOfSpeechSensitivity?: string;
  activityHandling?: string;
  turnCoverage?: TurnCoverage;
  mediaResolution?: MediaResolution;
  temperature?: number;
  topP?: number;
  topK?: number;
  maxOutputTokens?: number;
  enableGoogleSearch?: boolean;
  enableToolCalling?: boolean;
  proactiveAudio?: boolean;
  contextWindowCompression?: boolean;
  compressionTriggerTokens?: number;
  thinkingBudget?: number;
  thinkingLevel?: ThinkingLevel;
  includeThoughts?: boolean;
  sessionResumption?: boolean;
  resumptionHandle?: string;
  resumptionTransparent?: boolean;
  tools?: PageToolSpec[];
  [key: string]: unknown;
}

/** Session media mode: `'audio'` (24 kHz PCM) or `'avatar'` (muxed fMP4 video). */
export type LiveSessionMode = 'audio' | 'avatar';

/**
 * Unified high-level agent turn/connection state across both WebSocket and
 * WebRTC transports, enabling voice orbs and turn indicators without
 * transport-specific branching.
 */
export type AgentState =
  | 'disconnected'
  | 'connecting'
  | 'reconnecting'
  | 'listening'
  | 'thinking'
  | 'speaking';

/** Transport selector for `LiveSession.connect()`: WebSocket switchboard, WebRTC Interactions, or auto-detect. */
export type LiveSessionTransportMode = 'websocket' | 'webrtc' | 'auto';

/** Duplex backchannel/interruption steering level for `gemini-live-duplex-1`. */
export type DuplexSteeringLevel = 'LOW' | 'HIGH' | '';

/** Full-duplex steering and startup options forwarded to a WebRTC Live Interactions broker. */
export interface LiveSessionDuplexOptions {
  backchannel?: DuplexSteeringLevel;
  interruption?: DuplexSteeringLevel;
  silentSeedInput?: string;
  enableVisualHud?: boolean;
  greetFirst?: boolean;
  standbyIdleTimeoutSeconds?: number;
}

/** Constructor options for `LiveSession`. */
export interface LiveSessionInit {
  mode?: LiveSessionMode;
  chimePreset?: ChimePreset;
  toolHost?: WebmcpToolHost<any> | null;
  /**
   * Optional custom `LiveTransport` implementation (defaults to
   * `LiveSocketTransport` backed by `session.socket`).
   */
  transport?: LiveTransport;
  visionIntervalMs?: number;
  /**
   * Optional same-origin URL serving `PCM_PROCESSOR_WORKLET_SOURCE` for strict
   * CSP deployments that disallow `blob:` AudioWorklet URLs.
   */
  workletUrl?: string;
  onStateChange?: () => void;
  onRmsLevel?: (rms: number) => void;
  onWarning?: (message: string) => void;
  onMediaError?: (error: LiveMediaError) => void;
  onError?: (
    source: 'mic' | 'camera' | 'screen' | 'video',
    err: unknown,
  ) => void;
}

/** Per-connection options passed to `LiveSession.connect()`. */
export interface LiveSessionDisconnectOptions {
  /** Keep the active WebRTC microphone stream alive for the next connect(). */
  preserveMic?: boolean;
}

export interface LiveSessionConnectOptions {
  mode?: LiveSessionMode;
  /**
   * Transport selection for this connection.
   *
   * - `'websocket'` (default unless `init.transport` is already WebRTC): uses
   *   `LiveSocketTransport` over the Go WebSocket switchboard.
   * - `'webrtc'`: uses `LiveWebRTCTransport` against a Live Interactions
   *   broker (default endpoint `'/api/live/duplex'`).
   * - `'auto'`: selects `'webrtc'` when `duplex` or `webrtc` is provided,
   *   `endpoint` starts with `'/api/'`, or `initialPayload.liveModel` is
   *   `'gemini-live-duplex-1'`, otherwise `'websocket'`.
   */
  transport?: LiveSessionTransportMode;
  /** Live Interactions duplex steering and startup options. */
  duplex?: LiveSessionDuplexOptions;
  /** Optional `LiveWebRTCTransport` configuration overrides. */
  webrtc?: LiveWebRTCTransportOptions;
  url?: string;
  endpoint?: string;
  /** Optional static or async custom headers for broker HTTP requests. */
  headers?: LiveRequestHeaders;
  /**
   * Optional HTTP endpoint (for example `'/api/auth-config'`) queried before
   * WebSocket connect when neither `ticketEndpoint` nor `getTicket` is set.
   * Eliminates race conditions between startup auth probes and user connects
   * by awaiting server `AuthConfig` before dialing.
   */
  authConfigEndpoint?: string;
  /** Optional `fetch` options forwarded when fetching `authConfigEndpoint`. */
  authConfigFetchInit?: RequestInit;
  /**
   * Optional HTTP endpoint (for example `'/api/ticket'`) posted to before each
   * WebSocket connect/reconnect to acquire a single-use upgrade ticket.
   */
  ticketEndpoint?: string;
  /**
   * Query parameter name used when attaching a single-use ticket to the
   * WebSocket URL (default `'ticket'`).
   */
  ticketQueryParam?: string;
  /** Optional `fetch` options forwarded when posting to `ticketEndpoint`. */
  ticketFetchInit?: RequestInit;
  /**
   * Optional custom async ticket provider invoked before each WebSocket
   * connect/reconnect. Takes precedence over `ticketEndpoint` when both are
   * specified.
   */
  getTicket?: () => Promise<string>;
  /**
   * Optional initial `SessionSpec` JSON frame sent on WebSocket open (or merged
   * into the WebRTC broker `POST` body). When omitted on WebSocket sessions,
   * `LiveSession.connect()` sends `{}` so `NewDynamicHandler` endpoints accept
   * server defaults immediately instead of hanging for `InitialConfigTimeout`
   * (10s), while `NewFixedHandler` ignores the empty setup frame. Pass `null`
   * to suppress the initial WebSocket frame completely for custom servers.
   */
  initialPayload?: SessionSpec | Record<string, unknown> | null;
  /**
   * When true and a `toolHost` is attached, merges `tools: await toolHost.list()`
   * into `initialPayload` before opening the connection.
   */
  advertisePageTools?: boolean;
  /** Starts the microphone automatically (default: true). */
  autoStartMic?: boolean;
  /** Optional `<video>` element to attach for `mode === 'avatar'`. */
  videoElement?: HTMLVideoElement | null;
  /**
   * Automatic reconnection policy for unexpected network/transport drops.
   * Pass `true` for sensible jittered exponential backoff defaults (5 attempts,
   * 500 ms–15 s) or a `ReconnectPolicy` object. Non-retryable close codes
   * (1000, 1007, 1008, 1009, session limit) never retry.
   */
  reconnect?: boolean | ReconnectPolicy;
  onReconnecting?: (detail: ReconnectingEventDetail) => void;
  terminateTimeoutMs?: number;
  thinkingBudget?: number;
  thinkingLevel?: ThinkingLevel;
  includeThoughts?: boolean;
  sessionResumption?: boolean;
  resumptionHandle?: string;
  resumptionTransparent?: boolean;
  turnCoverage?: TurnCoverage;
  mediaResolution?: MediaResolution;
  onProactiveAlert?: (alert: Record<string, unknown>) => void;
  onToolCall?: (msg: Record<string, unknown>) => void;
  onToolsRejected?: (tools: string[]) => void;
  onToolTiming?: (timing: ToolTimingEvent) => void;
  onSandboxStep?: (step: SandboxStepEvent) => void;
  onSandboxArtifact?: (artifact: SandboxArtifactEvent) => void;
  onGroundingMetadata?: (metadata: GroundingMetadataEvent) => void;
  onPong?: () => void;
  onCustomMessage?: (msg: Record<string, unknown>) => void;
  onDisconnected?: () => void;
  onFirstVideoChunk?: () => void;
  onTurnComplete?: () => void;
  onThought?: (text: string) => void;
  onInteractionStatus?: (status: InteractionStatus) => void;
  onGenerationComplete?: () => void;
  onSessionResumptionUpdate?: (update: SessionResumptionUpdate) => void;
  onGoAway?: (timeLeftMs: number) => void;
  onUsage?: (usage: WebRTCUsageStats) => void;
  onStep?: (step: Record<string, unknown>) => void;
}

/**
 * High-level framework-agnostic coordinator combining `LiveSocketClient` /
 * `LiveWebRTCTransport`, `PcmMic`, `PcmPlayer`, `Fmp4Player`, `VisionCapture`,
 * `ChimeSynth`, and an optional `WebmcpToolHost` into a single reactive
 * `EventTarget`.
 *
 * Dispatches `'change'`, `'rms'`, `'warning'`, `'alert'`, `'usage'`, `'step'`,
 * and `'disconnect'` events so Vanilla JS, Lit, React, or Svelte UIs can
 * subscribe with minimal glue code.
 */
export class LiveSession extends EventTarget {
  mode: LiveSessionMode;
  micRms = 0;
  lastWarning = '';
  lastMediaError: LiveMediaError | null = null;

  readonly socket: LiveSocketClient;
  readonly mic: PcmMic;
  readonly pcmPlayer: PcmPlayer;
  readonly fmp4Player: Fmp4Player;
  readonly vision: VisionCapture;
  readonly chime: ChimeSynth;
  readonly toolHost: WebmcpToolHost<any> | null;

  private readonly initOpts: LiveSessionInit;
  private readonly socketTransport: LiveSocketTransport;
  private activeTransport: LiveTransport;
  private attachedVideoEl: HTMLVideoElement | null = null;
  private onFirstVideoChunkCb: (() => void) | undefined;
  private readonly inFlightPageTools = new Map<string, AbortController>();
  private readonly hudChannels = new Set<VisualHudChannel>();
  private preservedMicStream: MediaStream | null = null;
  private connectGeneration = 0;
  private preConnectStatus = '';
  private ticketAbortController: AbortController | null = null;
  private readonly authConfigCache = new Map<string, AuthConfig>();
  private lastConnectOptions: LiveSessionConnectOptions | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private reconnectAttempts = 0;
  private userInitiatedDisconnect = false;
  private lastResumptionHandle = '';
  private lastResumable = false;
  selectedInputDeviceId = '';
  selectedOutputDeviceId = '';
  selectedVideoDeviceId = '';

  constructor(init: LiveSessionInit = {}) {
    super();
    this.initOpts = init;
    this.mode = init.mode ?? 'audio';
    if (init.transport) {
      this.activeTransport = init.transport;
      if (init.transport instanceof LiveSocketTransport) {
        this.socket = init.transport.client;
        this.socketTransport = init.transport;
      } else {
        this.socket = new LiveSocketClient();
        this.socketTransport = new LiveSocketTransport(this.socket);
      }
    } else {
      this.socket = new LiveSocketClient();
      this.socketTransport = new LiveSocketTransport(this.socket);
      this.activeTransport = this.socketTransport;
    }
    this.chime = new ChimeSynth(init.chimePreset ?? 'soft');
    this.toolHost = init.toolHost ?? null;

    this.mic = new PcmMic({
      workletUrl: init.workletUrl,
      onStateChange: () => {
        if (!this.mic.isRecording) {
          this.micRms = 0;
        }
        this.emitChange();
      },
      onRmsLevel: (rms) => {
        this.handleRmsLevel(rms);
      },
      onError: (err) => {
        const classified = this.recordMediaError('mic', err);
        this.emitWarning(classified.message);
        this.initOpts.onError?.('mic', err);
      },
      onAudioStreamEnd: () => {
        if (
          this.activeTransport.isConnected &&
          !this.activeTransport.isTerminating
        ) {
          this.activeTransport.sendAudioStreamEnd();
        }
      },
    });

    this.pcmPlayer = new PcmPlayer({
      onStateChange: () => this.emitChange(),
      onPlayingChange: () => this.emitChange(),
      onPlaybackBlocked: (blocked, err) => {
        if (blocked) {
          const classified = this.recordMediaError(
            'audio',
            err ?? new DOMException('Autoplay blocked', 'NotAllowedError'),
          );
          this.emitWarning(classified.message);
        }
        this.emitChange();
      },
    });

    this.fmp4Player = new Fmp4Player({
      onFirstChunk: () => {
        this.onFirstVideoChunkCb?.();
        this.emitChange();
      },
      onPlayingChange: () => this.emitChange(),
      onPlaybackBlocked: (blocked, err) => {
        if (blocked) {
          this.recordMediaError(
            'video',
            err ?? new DOMException('Autoplay blocked', 'NotAllowedError'),
          );
        }
        this.emitChange();
      },
      onWarning: (message) => {
        this.emitWarning(message);
      },
      onError: (err) => {
        this.recordMediaError('video', err);
        this.initOpts.onError?.('video', err);
      },
    });

    this.vision = new VisionCapture({
      intervalMs: init.visionIntervalMs ?? 1000,
      getMaxFrameBytes: () =>
        this.activeTransport instanceof LiveWebRTCTransport
          ? this.activeTransport.maxVideoFrameBytes
          : undefined,
      onStateChange: () => this.emitChange(),
      onError: (kind, err) => {
        const classified = this.recordMediaError(kind, err);
        this.emitWarning(classified.message);
        this.initOpts.onError?.(kind, err);
      },
    });
  }

  get transport(): LiveTransport {
    return this.activeTransport;
  }

  get capabilities(): LiveSessionCapabilities {
    return this.activeTransport.capabilities;
  }

  get status(): string {
    return this.preConnectStatus || this.activeTransport.status;
  }

  get isConnected(): boolean {
    return this.activeTransport.isConnected;
  }

  /**
   * True while an initial connection or reconnect handshake (including async
   * page-tool enumeration, auth discovery, ticket acquisition, or WebSocket /
   * WebRTC setup) is in progress.
   */
  get isConnecting(): boolean {
    if (this.preConnectStatus) {
      return true;
    }
    if (this.activeTransport.isTerminating) {
      return false;
    }
    const status = this.activeTransport.status;
    if (status === 'Reconnecting...') {
      return true;
    }
    return (
      !this.activeTransport.isConnected &&
      (status === 'Connecting...' || status === 'Negotiating...')
    );
  }

  /** True when the active audio/avatar output player is actively rendering media. */
  get isPlaying(): boolean {
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      return this.activeTransport.isPlaying;
    }
    return this.mode === 'avatar'
      ? this.fmp4Player.isPlaying
      : this.pcmPlayer.isPlaying;
  }

  /** True when browser autoplay policy is currently blocking audio or video output. */
  get isPlaybackBlocked(): boolean {
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      return this.activeTransport.isPlaybackBlocked;
    }
    return this.mode === 'avatar'
      ? this.fmp4Player.isPlaybackBlocked
      : this.pcmPlayer.isPlaybackBlocked;
  }

  /** True when the model is currently outputting audio/video or streaming an assistant turn. */
  get isAgentSpeaking(): boolean {
    if (!this.isConnected) {
      return false;
    }
    if (this.isPlaying) {
      return true;
    }
    const last = this.transcript.at(-1);
    return Boolean(last && last.type === 'assistant' && last.isPartial);
  }

  /** Unified agent turn and connection state across WebSocket and WebRTC transports. */
  get agentState(): AgentState {
    if (this.isReconnecting) {
      return 'reconnecting';
    }
    if (this.isConnecting) {
      return 'connecting';
    }
    if (!this.isConnected) {
      return 'disconnected';
    }
    if (this.isAgentSpeaking) {
      return 'speaking';
    }
    if (
      this.inFlightPageTools.size > 0 ||
      this.interactionStatus === 'in_progress'
    ) {
      return 'thinking';
    }
    return 'listening';
  }

  get isTerminating(): boolean {
    return this.activeTransport.isTerminating;
  }

  get reconnectAttempt(): number {
    return this.reconnectAttempts;
  }

  get isReconnecting(): boolean {
    return (
      this.reconnectTimer !== null ||
      this.preConnectStatus === 'Reconnecting...' ||
      this.activeTransport.status === 'Reconnecting...'
    );
  }

  get transcript(): TranscriptItem[] {
    return this.activeTransport.transcript;
  }

  get rollingCaptions(): RollingCaptionAssembler | null {
    return this.activeTransport instanceof LiveWebRTCTransport
      ? this.activeTransport.rollingCaptions
      : null;
  }

  get usage(): WebRTCUsageStats | null {
    return this.activeTransport instanceof LiveWebRTCTransport
      ? this.activeTransport.usage
      : null;
  }

  get sessionModel(): string {
    return this.activeTransport.sessionModel;
  }

  get sessionLocation(): string {
    return this.activeTransport.sessionLocation;
  }

  get interactionStatus(): InteractionStatus | '' {
    return this.activeTransport.interactionStatus;
  }

  get resumptionHandle(): string {
    return this.activeTransport.resumptionHandle;
  }

  get resumable(): boolean {
    return this.activeTransport.resumable;
  }

  get isRecording(): boolean {
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      return (
        this.activeTransport.isConnected &&
        this.activeTransport.hasMicTrack &&
        !this.activeTransport.isMicMuted
      );
    }
    return this.mic.isRecording;
  }

  get isMuted(): boolean {
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      return this.activeTransport.isMuted;
    }
    return this.mode === 'avatar'
      ? (this.attachedVideoEl?.muted ?? false)
      : this.pcmPlayer.isMuted;
  }

  get isCameraActive(): boolean {
    return this.vision.isCameraActive;
  }

  get isScreenShareActive(): boolean {
    return this.vision.isScreenShareActive;
  }

  get hasVideoTrack(): boolean {
    return this.activeTransport instanceof LiveWebRTCTransport
      ? this.activeTransport.hasVideoTrack
      : false;
  }

  /**
   * Attempts to unlock browser autoplay-blocked audio/video playback for the
   * active transport and media mode (call from a user click/tap handler).
   */
  async resumePlayback(): Promise<boolean> {
    let ok = false;
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      ok = await this.activeTransport.resumePlayback();
    } else if (this.mode === 'avatar') {
      ok = await this.fmp4Player.resumePlayback();
    } else {
      ok = await this.pcmPlayer.resumePlayback();
    }
    this.emitChange();
    return ok;
  }

  /**
   * Re-initializes the avatar `Fmp4Player` MediaSource pipeline after a fatal
   * MSE or video decoder error.
   */
  recoverVideoPlayback(): boolean {
    const ok = this.fmp4Player.recover();
    this.emitChange();
    return ok;
  }

  /**
   * Samples on-demand WebRTC connection quality metrics (RTT, jitter, packet
   * loss, and quality tier) when running on `LiveWebRTCTransport`. Returns
   * `null` on WebSocket sessions or when disconnected.
   */
  async getConnectionStats(): Promise<WebRTCConnectionStats | null> {
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      return this.activeTransport.getConnectionStats();
    }
    return null;
  }

  attachVideoElement(videoEl: HTMLVideoElement | null): void {
    this.attachedVideoEl = videoEl;
    if (videoEl) {
      this.fmp4Player.attach(videoEl);
      if (this.selectedOutputDeviceId) {
        void applyAudioSinkId(
          videoEl as unknown as { setSinkId?: (id: string) => Promise<void> },
          this.selectedOutputDeviceId,
        ).catch(() => {});
      }
    } else {
      this.fmp4Player.destroy();
    }
  }

  /** Lists available microphones, speakers, and cameras. */
  async listMediaDevices(): Promise<MediaDeviceSnapshot> {
    return listBrowserMediaDevices();
  }

  /**
   * Subscribes to hot-plug `devicechange` updates and invokes `onChange` with
   * a fresh `MediaDeviceSnapshot`. Returns an unsubscribe function.
   */
  watchMediaDevices(
    onChange: (snapshot: MediaDeviceSnapshot) => void,
  ): () => void {
    return watchBrowserMediaDevices((snap) => {
      onChange(snap);
      this.dispatchEvent(
        new CustomEvent<MediaDeviceSnapshot>('deviceschange', { detail: snap }),
      );
    });
  }

  /**
   * Selects or live-switches the microphone input device (pass `''` or `null`
   * for the system default) without tearing down an active session.
   */
  async setInputDevice(deviceId: string | null): Promise<boolean> {
    const normalized = (deviceId ?? '').trim();
    this.selectedInputDeviceId = normalized;
    this.mic.selectedDeviceId = normalized;
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      const ok = await this.activeTransport.setInputDevice(normalized);
      this.emitChange();
      return ok;
    }
    await this.mic.setDeviceId(normalized);
    this.emitChange();
    return true;
  }

  /**
   * Selects or live-switches the speaker output device via `setSinkId()` (pass
   * `''` or `null` for the system default). Returns `false` when the browser
   * does not support `setSinkId`.
   */
  async setOutputDevice(deviceId: string | null): Promise<boolean> {
    const normalized = (deviceId ?? '').trim();
    this.selectedOutputDeviceId = normalized;
    let applied = false;
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      applied = await this.activeTransport.setOutputDevice(normalized);
    } else if (this.mode === 'avatar' && this.attachedVideoEl) {
      applied = await applyAudioSinkId(
        this.attachedVideoEl as unknown as {
          setSinkId?: (id: string) => Promise<void>;
        },
        normalized,
      );
    } else {
      applied = await this.pcmPlayer.setOutputDevice(normalized);
    }
    this.emitChange();
    return applied;
  }

  /**
   * Selects or live-switches the camera device (pass `''` or `null` for the
   * system default).
   */
  async setVideoDevice(deviceId: string | null): Promise<void> {
    const normalized = (deviceId ?? '').trim();
    this.selectedVideoDeviceId = normalized;
    await this.vision.setCameraDevice(normalized);
    this.emitChange();
  }

  createHudChannel(options?: VisualHudOptions): VisualHudChannel | null {
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      const channel = this.activeTransport.createHudChannel(options);
      this.hudChannels.add(channel);
      return channel;
    }
    return null;
  }

  async setVideoTrack(track: MediaStreamTrack | null): Promise<void> {
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      await this.activeTransport.setVideoTrack(track);
      this.emitChange();
    }
  }

  private resolveTransportKind(
    options: LiveSessionConnectOptions,
  ): LiveTransportKind {
    if (options.transport === 'webrtc' || options.transport === 'websocket') {
      return options.transport;
    }
    if (options.transport === 'auto') {
      if (
        options.duplex !== undefined ||
        options.webrtc !== undefined ||
        (typeof options.endpoint === 'string' &&
          options.endpoint.startsWith('/api/')) ||
        (typeof options.initialPayload?.liveModel === 'string' &&
          options.initialPayload.liveModel
            .trim()
            .startsWith('gemini-live-duplex'))
      ) {
        return 'webrtc';
      }
      return 'websocket';
    }
    return this.initOpts.transport?.kind === 'webrtc' ? 'webrtc' : 'websocket';
  }

  private handleRmsLevel(rms: number): void {
    this.micRms = rms;
    for (const channel of this.hudChannels) {
      channel.updateMicRms(rms);
    }
    this.initOpts.onRmsLevel?.(rms);
    this.dispatchEvent(new CustomEvent<number>('rms', { detail: rms }));
  }

  /** Clears cached `authConfigEndpoint` responses so the next connect re-fetches. */
  clearAuthConfigCache(): void {
    this.authConfigCache.clear();
  }

  /** Clears `lastWarning` and notifies state listeners if non-empty. */
  clearWarning(): void {
    if (!this.lastWarning) {
      return;
    }
    this.lastWarning = '';
    this.emitChange();
  }

  async connect(options: LiveSessionConnectOptions = {}): Promise<void> {
    this.clearReconnectTimer();
    this.userInitiatedDisconnect = false;
    this.reconnectAttempts = 0;
    this.lastConnectOptions = options;
    await this.connectAttempt(options, 'Connecting...');
  }

  private async connectAttempt(
    options: LiveSessionConnectOptions,
    initialStatus: 'Connecting...' | 'Reconnecting...',
  ): Promise<void> {
    const gen = ++this.connectGeneration;
    this.preConnectStatus = initialStatus;
    if (initialStatus === 'Connecting...') {
      this.clearWarning();
    }
    this.abortTicketFetch();
    this.abortInFlightTools();
    if (options.mode) {
      this.mode = options.mode;
    }
    this.onFirstVideoChunkCb = options.onFirstVideoChunk;
    this.emitChange();

    try {
      await this.connectInternal(options, gen);
    } finally {
      if (gen === this.connectGeneration && this.preConnectStatus) {
        this.preConnectStatus = '';
        this.emitChange();
      }
    }
  }

  private async connectInternal(
    options: LiveSessionConnectOptions,
    gen: number,
  ): Promise<void> {
    const onRmsLevel = (rms: number): void => {
      options.webrtc?.onRmsLevel?.(rms);
      this.handleRmsLevel(rms);
    };
    const onUsage = (usage: WebRTCUsageStats): void => {
      options.webrtc?.onUsage?.(usage);
      options.onUsage?.(usage);
      this.dispatchEvent(
        new CustomEvent<WebRTCUsageStats>('usage', { detail: usage }),
      );
      this.emitChange();
    };
    const onStep = (step: Record<string, unknown>): void => {
      options.webrtc?.onStep?.(step);
      options.onStep?.(step);
      this.dispatchEvent(
        new CustomEvent<Record<string, unknown>>('step', { detail: step }),
      );
    };

    const targetKind = this.resolveTransportKind(options);
    if (targetKind === 'webrtc') {
      if (
        this.preservedMicStream &&
        (options.webrtc?.captureMic === false ||
          (options.webrtc?.micStream !== undefined &&
            options.webrtc.micStream !== this.preservedMicStream))
      ) {
        this.releasePreservedMic();
      }
      const reusableMic =
        options.webrtc?.micStream ??
        (this.preservedMicStream &&
        this.preservedMicStream
          .getAudioTracks()
          .some((t) => t.readyState !== 'ended')
          ? this.preservedMicStream
          : undefined);
      if (
        this.activeTransport.kind !== 'webrtc' ||
        options.webrtc !== undefined ||
        reusableMic !== undefined
      ) {
        this.activeTransport.cleanup();
        this.activeTransport = new LiveWebRTCTransport({
          ...options.webrtc,
          ...(reusableMic !== undefined ? { micStream: reusableMic } : {}),
          onRmsLevel,
          onUsage,
          onStep,
          onPlaybackBlocked: (blocked, err) => {
            options.webrtc?.onPlaybackBlocked?.(blocked, err);
            if (blocked) {
              this.recordMediaError(
                'audio',
                err ?? new DOMException('Autoplay blocked', 'NotAllowedError'),
              );
            }
            this.emitChange();
          },
        });
      }
    } else if (this.activeTransport.kind !== 'websocket') {
      this.releasePreservedMic();
      this.activeTransport.cleanup();
      this.activeTransport = this.socketTransport;
    }

    const webrtcTransport =
      this.activeTransport instanceof LiveWebRTCTransport
        ? this.activeTransport
        : null;
    if (webrtcTransport) {
      this.mic.stop({ emitAudioStreamEnd: false });
      webrtcTransport.setMicMuted(options.autoStartMic === false);
    }

    if (options.videoElement !== undefined) {
      this.attachVideoElement(options.videoElement);
    } else if (
      !webrtcTransport &&
      this.mode === 'avatar' &&
      this.attachedVideoEl
    ) {
      this.fmp4Player.attach(this.attachedVideoEl);
    }
    if (!webrtcTransport && this.mode === 'audio') {
      this.pcmPlayer.init(24000);
    }

    const setupFields: Record<string, unknown> = {};
    if (options.thinkingBudget !== undefined) {
      setupFields.thinkingBudget = options.thinkingBudget;
    }
    if (options.thinkingLevel !== undefined) {
      setupFields.thinkingLevel = options.thinkingLevel;
    }
    if (options.includeThoughts !== undefined) {
      setupFields.includeThoughts = options.includeThoughts;
    }
    if (options.sessionResumption !== undefined) {
      setupFields.sessionResumption = options.sessionResumption;
    }
    if (options.resumptionHandle !== undefined) {
      setupFields.resumptionHandle = options.resumptionHandle;
    }
    if (options.resumptionTransparent !== undefined) {
      setupFields.resumptionTransparent = options.resumptionTransparent;
    }
    if (options.turnCoverage !== undefined) {
      setupFields.turnCoverage = options.turnCoverage;
    }
    if (options.mediaResolution !== undefined) {
      setupFields.mediaResolution = options.mediaResolution;
    }
    if (options.duplex) {
      if (options.duplex.backchannel) {
        setupFields.backchannel = options.duplex.backchannel;
      }
      if (options.duplex.interruption) {
        setupFields.interruption = options.duplex.interruption;
      }
      if (options.duplex.silentSeedInput !== undefined) {
        setupFields.silentSeedInput = options.duplex.silentSeedInput;
      }
      if (options.duplex.enableVisualHud !== undefined) {
        setupFields.enableVisualHud = options.duplex.enableVisualHud;
      }
      if (options.duplex.greetFirst !== undefined) {
        setupFields.greetFirst = options.duplex.greetFirst;
      }
      if (options.duplex.standbyIdleTimeoutSeconds !== undefined) {
        setupFields.standbyIdleTimeoutSeconds =
          options.duplex.standbyIdleTimeoutSeconds;
      }
    }

    let initialPayload: Record<string, unknown> | undefined =
      options.initialPayload === null
        ? Object.keys(setupFields).length > 0
          ? { ...setupFields }
          : undefined
        : { ...(options.initialPayload ?? {}), ...setupFields };

    const defaultEndpoint =
      this.activeTransport.kind === 'webrtc'
        ? '/api/live/duplex'
        : this.mode === 'avatar'
          ? '/ws'
          : '/ws/live';

    let resolvedUrl = options.url;
    let resolvedEndpoint = options.endpoint ?? defaultEndpoint;

    let effectiveTicketEndpoint = options.ticketEndpoint;
    let effectiveTicketQueryParam = options.ticketQueryParam;

    const needPageTools = Boolean(options.advertisePageTools && this.toolHost);
    const needAuthConfig =
      this.activeTransport.kind === 'websocket' &&
      options.getTicket === undefined &&
      effectiveTicketEndpoint === undefined &&
      options.authConfigEndpoint !== undefined;

    let tools: Awaited<ReturnType<WebmcpToolHost['list']>> | undefined;
    let authCfg: AuthConfig | null | undefined;
    if (needPageTools && needAuthConfig && this.toolHost) {
      [tools, authCfg] = await Promise.all([
        this.toolHost.list(),
        this.resolveAuthConfig(options, gen),
      ]);
    } else if (needPageTools && this.toolHost) {
      tools = await this.toolHost.list();
    } else if (needAuthConfig) {
      authCfg = await this.resolveAuthConfig(options, gen);
    }
    if (gen !== this.connectGeneration) {
      return;
    }

    if (tools !== undefined) {
      initialPayload = {
        ...(initialPayload ?? {}),
        tools,
      };
    }

    let discoveredAuthKey: string | null = null;
    if (needAuthConfig) {
      if (authCfg === null || authCfg === undefined) {
        return;
      }
      discoveredAuthKey = (options.authConfigEndpoint ?? '').trim();
      if (authCfg.ticketAuth) {
        if (authCfg.ticketEndpoint) {
          effectiveTicketEndpoint = authCfg.ticketEndpoint;
          effectiveTicketQueryParam =
            effectiveTicketQueryParam ?? authCfg.ticketQueryParam;
        } else {
          const message =
            'Server requires a WebSocket authentication ticket, but no ticket issuer endpoint is configured.';
          this.emitWarning(message);
          throw new Error(message);
        }
      }
    }

    if (
      this.activeTransport.kind === 'websocket' &&
      (options.getTicket !== undefined || effectiveTicketEndpoint !== undefined)
    ) {
      let ticket: string | null;
      try {
        ticket = await this.acquireWebSocketTicket(
          {
            ...options,
            ticketEndpoint: effectiveTicketEndpoint,
            ticketQueryParam: effectiveTicketQueryParam,
          },
          gen,
        );
      } catch (err) {
        if (
          discoveredAuthKey &&
          err instanceof WebSocketTicketError &&
          err.status === 404
        ) {
          this.authConfigCache.delete(discoveredAuthKey);
        }
        throw err;
      }
      if (ticket === null || gen !== this.connectGeneration) {
        return;
      }
      const queryParam =
        effectiveTicketQueryParam ?? DEFAULT_TICKET_QUERY_PARAM;
      if (resolvedUrl !== undefined) {
        resolvedUrl = appendTicketToUrl(resolvedUrl, ticket, queryParam);
      } else {
        resolvedEndpoint = appendTicketToUrl(
          resolvedEndpoint,
          ticket,
          queryParam,
        );
      }
    }

    if (gen !== this.connectGeneration) {
      return;
    }

    const connectOpts: LiveWebRTCConnectOptions = {
      url: resolvedUrl,
      endpoint: resolvedEndpoint,
      headers: options.headers,
      initialPayload,
      terminateTimeoutMs: options.terminateTimeoutMs,
      onRmsLevel,
      onUsage,
      onStep,
      onMediaConfig: (msg) => {
        if (msg.mimeType === 'video/mp4') {
          this.mode = 'avatar';
          if (this.attachedVideoEl && !this.fmp4Player.isAttached) {
            this.fmp4Player.attach(this.attachedVideoEl);
          }
          if (typeof msg.codecs === 'string') {
            this.fmp4Player.setCodec(msg.codecs);
          }
        } else if (
          typeof msg.mimeType === 'string' &&
          msg.mimeType.startsWith('audio/pcm')
        ) {
          this.mode = 'audio';
          const rate =
            typeof msg.sampleRate === 'number' ? msg.sampleRate : 24000;
          this.pcmPlayer.init(rate);
        }
        this.emitChange();
      },
      onBinaryFrame: (data) => {
        if (this.mode === 'avatar') {
          this.fmp4Player.appendChunk(new Uint8Array(data));
        } else {
          this.pcmPlayer.feed(data);
        }
      },
      onToolCall: (msg) => {
        options.onToolCall?.(msg);
        void this.maybeExecutePageTool(msg);
      },
      onToolCallCancellation: (ids) => {
        for (const id of ids) {
          this.inFlightPageTools.get(id)?.abort();
          this.inFlightPageTools.delete(id);
        }
      },
      onToolsRejected: (tools) => {
        options.onToolsRejected?.(tools);
        this.dispatchEvent(
          new CustomEvent<string[]>('toolsrejected', { detail: tools }),
        );
      },
      onToolTiming: (timing, raw) => {
        if (options.onToolTiming) {
          options.onToolTiming(timing);
        } else if (raw) {
          options.onCustomMessage?.(raw);
        }
        this.dispatchEvent(
          new CustomEvent<ToolTimingEvent>('tooltiming', {
            detail: timing,
          }),
        );
      },
      onSandboxStep: (step, raw) => {
        if (options.onSandboxStep) {
          options.onSandboxStep(step);
        } else if (raw) {
          options.onCustomMessage?.(raw);
        }
        this.dispatchEvent(
          new CustomEvent<SandboxStepEvent>('sandboxstep', {
            detail: step,
          }),
        );
      },
      onSandboxArtifact: (artifact, raw) => {
        if (options.onSandboxArtifact) {
          options.onSandboxArtifact(artifact);
        } else if (raw) {
          options.onCustomMessage?.(raw);
        }
        this.dispatchEvent(
          new CustomEvent<SandboxArtifactEvent>('sandboxartifact', {
            detail: artifact,
          }),
        );
      },
      onGroundingMetadata: (metadata, raw) => {
        if (options.onGroundingMetadata) {
          options.onGroundingMetadata(metadata);
        } else if (raw) {
          options.onCustomMessage?.(raw);
        }
        this.dispatchEvent(
          new CustomEvent<GroundingMetadataEvent>('grounding', {
            detail: metadata,
          }),
        );
      },
      onPong: options.onPong,
      onInterrupted: () => {
        if (this.mode === 'avatar') {
          this.fmp4Player.flushAndAbort();
        } else {
          this.pcmPlayer.flushAndInterrupt();
        }
      },
      onTurnComplete: () => {
        if (this.mode === 'avatar') {
          this.fmp4Player.notifyTurnComplete();
        }
        options.onTurnComplete?.();
      },
      onThought: (text) => {
        options.onThought?.(text);
        this.dispatchEvent(
          new CustomEvent<string>('thought', { detail: text }),
        );
      },
      onInteractionStatus: (status) => {
        options.onInteractionStatus?.(status);
        this.dispatchEvent(
          new CustomEvent<InteractionStatus>('interactionstatus', {
            detail: status,
          }),
        );
      },
      onGenerationComplete: () => {
        options.onGenerationComplete?.();
        this.dispatchEvent(new Event('generationcomplete'));
      },
      onSessionResumptionUpdate: (update) => {
        if (update.resumable && update.newHandle) {
          this.lastResumptionHandle = update.newHandle;
          this.lastResumable = true;
        } else if (!update.resumable) {
          this.lastResumable = false;
        }
        options.onSessionResumptionUpdate?.(update);
        this.dispatchEvent(
          new CustomEvent<SessionResumptionUpdate>('sessionresumptionupdate', {
            detail: update,
          }),
        );
      },
      onGoAway: (timeLeftMs) => {
        options.onGoAway?.(timeLeftMs);
        this.dispatchEvent(
          new CustomEvent<number>('goaway', { detail: timeLeftMs }),
        );
      },
      onProactiveAlert: (alert) => {
        if (
          this.mode === 'audio' &&
          !(this.activeTransport instanceof LiveWebRTCTransport)
        ) {
          this.pcmPlayer.init(24000);
          if (this.pcmPlayer.context) {
            const cueSec = this.chime.playAmbientCue(this.pcmPlayer.context);
            this.pcmPlayer.deferPlayback(cueSec);
          }
        }
        options.onProactiveAlert?.(alert);
        this.dispatchEvent(
          new CustomEvent<Record<string, unknown>>('alert', { detail: alert }),
        );
        this.emitChange();
      },
      onCustomMessage: options.onCustomMessage,
      onBeforeTerminate: () => {
        this.mic.stop({ emitAudioStreamEnd: false });
        this.vision.stopAll();
        this.stopHudChannels();
        this.abortInFlightTools();
      },
      onWarning: (warning) => {
        this.emitWarning(warning);
      },
      onStateChange: () => {
        if (this.activeTransport.isConnected) {
          this.reconnectAttempts = 0;
        }
        if (
          this.activeTransport.sessionMode === 'avatar' ||
          this.activeTransport.sessionMode === 'audio'
        ) {
          this.mode = this.activeTransport.sessionMode;
        }
        this.emitChange();
      },
      onDisconnected: () => {
        this.mic.stop({ emitAudioStreamEnd: false });
        this.micRms = 0;
        this.vision.stopAll();
        this.stopHudChannels();
        this.abortInFlightTools();
        this.pcmPlayer.destroy();
        this.fmp4Player.destroy();
        if (this.maybeScheduleReconnect(options)) {
          return;
        }
        options.onDisconnected?.();
        this.dispatchEvent(new Event('disconnect'));
        this.emitChange();
      },
    };
    if (gen === this.connectGeneration) {
      this.preConnectStatus = '';
    }
    try {
      await this.activeTransport.connect(connectOpts);
    } catch (err) {
      if (gen === this.connectGeneration && !this.lastWarning) {
        const message =
          err instanceof Error && err.message
            ? err.message
            : 'Failed to connect to Gemini Live.';
        this.emitWarning(message);
      }
      throw err;
    }

    if (gen !== this.connectGeneration) {
      return;
    }

    if (!webrtcTransport && options.autoStartMic !== false) {
      await this.startMic();
    }
  }

  async startMic(): Promise<void> {
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      try {
        await this.activeTransport.enableMic();
      } catch (err) {
        const classified = this.recordMediaError('mic', err);
        this.emitWarning(classified.message);
        this.initOpts.onError?.('mic', err);
      }
      this.emitChange();
      return;
    }
    await this.mic.start((b64) => this.activeTransport.sendAudioChunk(b64));
  }

  stopMic(): void {
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      this.activeTransport.setMicMuted(true);
      this.emitChange();
      return;
    }
    this.mic.stop();
  }

  async toggleMic(): Promise<void> {
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      if (this.isRecording) {
        this.activeTransport.setMicMuted(true);
        this.emitChange();
      } else {
        await this.startMic();
      }
      return;
    }
    await this.mic.toggle((b64) => this.activeTransport.sendAudioChunk(b64));
  }

  setMuted(muted: boolean): void {
    if (this.activeTransport instanceof LiveWebRTCTransport) {
      this.activeTransport.setMuted(muted);
    }
    this.pcmPlayer.setMuted(muted);
    if (this.attachedVideoEl) {
      this.attachedVideoEl.muted = muted;
    }
    this.emitChange();
  }

  toggleMute(): void {
    this.setMuted(!this.isMuted);
  }

  async toggleCamera(getPreviewEl?: PreviewElementProvider): Promise<void> {
    await this.vision.toggleCamera(
      (jpeg) => this.activeTransport.sendVideoFrame(jpeg),
      getPreviewEl,
    );
  }

  async toggleScreenShare(
    getPreviewEl?: PreviewElementProvider,
  ): Promise<void> {
    await this.vision.toggleScreenShare(
      (jpeg) => this.activeTransport.sendVideoFrame(jpeg),
      getPreviewEl,
    );
  }

  stopVision(): void {
    this.vision.stopAll();
    if (
      this.activeTransport instanceof LiveWebRTCTransport &&
      this.activeTransport.hasVideoTrack
    ) {
      void this.activeTransport.setVideoTrack(null);
      this.emitChange();
    }
  }

  sendText(text: string): boolean {
    return this.activeTransport.sendText(text);
  }

  /**
   * Sends a discrete base64-encoded image frame (for example a `<canvas>`
   * snapshot) over the active transport without bypassing `LiveSession`.
   * Returns `false` when disconnected, terminating, `base64Jpeg` is empty,
   * or the transport rejected/dropped the frame.
   */
  sendVideoFrame(
    base64Jpeg: string,
    mimeType = 'image/jpeg',
    streamId?: string,
  ): boolean {
    if (!base64Jpeg || !this.isConnected || this.isTerminating) {
      return false;
    }
    const accepted = this.activeTransport.sendVideoFrame(
      base64Jpeg,
      mimeType,
      streamId,
    );
    return accepted !== false;
  }

  sendPayload(payload: Record<string, unknown>): void {
    this.activeTransport.sendPayload(payload);
  }

  updateContext(update: ContextUpdatePayload): boolean {
    return this.activeTransport.sendContextUpdate(update);
  }

  sendAudioStreamEnd(): boolean {
    return this.activeTransport.sendAudioStreamEnd();
  }

  terminate(): void {
    this.userInitiatedDisconnect = true;
    this.clearReconnectTimer();
    this.connectGeneration++;
    this.preConnectStatus = '';
    this.abortTicketFetch();
    this.stopHudChannels();
    this.releasePreservedMic();
    this.activeTransport.terminate();
  }

  /**
   * Disconnects the active transport and stops media. Pass
   * `{ preserveMic: true }` during planned two-layer WebRTC reconnects to keep
   * the active microphone `MediaStream` live and automatically reattach it on
   * the next `connect({ transport: 'webrtc' })` call.
   */
  disconnect(options?: LiveSessionDisconnectOptions): void {
    this.userInitiatedDisconnect = true;
    this.clearReconnectTimer();
    this.connectGeneration++;
    this.preConnectStatus = '';
    this.abortTicketFetch();
    this.stopHudChannels();
    if (
      options?.preserveMic &&
      this.activeTransport instanceof LiveWebRTCTransport
    ) {
      const detached = this.activeTransport.detachMicStream();
      if (detached) {
        if (this.preservedMicStream && this.preservedMicStream !== detached) {
          this.releasePreservedMic();
        }
        this.preservedMicStream = detached;
      }
    } else {
      this.releasePreservedMic();
    }
    this.activeTransport.disconnect();
  }

  private clearReconnectTimer(): void {
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
  }

  private maybeScheduleReconnect(options: LiveSessionConnectOptions): boolean {
    if (this.userInitiatedDisconnect) {
      return false;
    }
    const policy = resolveReconnectPolicy(options.reconnect);
    if (!policy.enabled || this.reconnectAttempts >= policy.maxAttempts) {
      return false;
    }
    if (
      this.activeTransport.kind === 'websocket' &&
      isNonRetryableCloseCode(
        this.socket.lastCloseCode,
        this.socket.lastCloseReason,
      )
    ) {
      return false;
    }

    const attempt = ++this.reconnectAttempts;
    const delayMs = computeReconnectDelayMs(attempt, policy);
    const detail: ReconnectingEventDetail = {
      attempt,
      maxAttempts: policy.maxAttempts,
      delayMs,
    };
    this.preConnectStatus = 'Reconnecting...';
    options.onReconnecting?.(detail);
    this.dispatchEvent(
      new CustomEvent<ReconnectingEventDetail>('reconnecting', { detail }),
    );
    this.emitChange();

    const baseOpts = this.lastConnectOptions ?? options;
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (this.userInitiatedDisconnect) {
        return;
      }
      const nextOpts: LiveSessionConnectOptions =
        this.lastResumable && this.lastResumptionHandle
          ? { ...baseOpts, resumptionHandle: this.lastResumptionHandle }
          : { ...baseOpts };
      void this.connectAttempt(nextOpts, 'Reconnecting...').catch(() => {
        if (this.userInitiatedDisconnect) {
          return;
        }
        if (!this.maybeScheduleReconnect(baseOpts)) {
          this.preConnectStatus = '';
          baseOpts.onDisconnected?.();
          this.dispatchEvent(new Event('disconnect'));
          this.emitChange();
        }
      });
    }, delayMs);

    return true;
  }

  private releasePreservedMic(): void {
    if (!this.preservedMicStream) return;
    for (const track of this.preservedMicStream.getTracks()) {
      track.stop();
    }
    this.preservedMicStream = null;
  }

  private async resolveAuthConfig(
    options: LiveSessionConnectOptions,
    gen: number,
  ): Promise<AuthConfig | null> {
    const cacheKey = (options.authConfigEndpoint ?? '').trim();
    const cached = cacheKey ? this.authConfigCache.get(cacheKey) : undefined;
    if (cached) {
      return cached;
    }

    const ac = new AbortController();
    this.ticketAbortController = ac;

    const callerSignal = options.authConfigFetchInit?.signal;
    const onCallerAbort = (): void => {
      ac.abort(callerSignal?.reason);
    };
    if (callerSignal) {
      if (callerSignal.aborted) {
        ac.abort(callerSignal.reason);
      } else {
        callerSignal.addEventListener('abort', onCallerAbort, { once: true });
      }
    }

    try {
      const cfg = await fetchAuthConfig(options.authConfigEndpoint, {
        ...options.authConfigFetchInit,
        signal: ac.signal,
      });
      if (gen !== this.connectGeneration || ac.signal.aborted) {
        return null;
      }
      if (cacheKey) {
        this.authConfigCache.set(cacheKey, cfg);
      }
      return cfg;
    } catch (err) {
      if (gen !== this.connectGeneration || ac.signal.aborted) {
        return null;
      }
      const message =
        err instanceof Error && err.message
          ? err.message
          : 'Failed to fetch authentication configuration.';
      this.emitWarning(message);
      throw err;
    } finally {
      if (callerSignal) {
        callerSignal.removeEventListener('abort', onCallerAbort);
      }
      if (this.ticketAbortController === ac) {
        this.ticketAbortController = null;
      }
    }
  }

  private async acquireWebSocketTicket(
    options: LiveSessionConnectOptions,
    gen: number,
  ): Promise<string | null> {
    const ac = new AbortController();
    this.ticketAbortController = ac;

    const callerSignal = options.ticketFetchInit?.signal;
    const onCallerAbort = (): void => {
      ac.abort(callerSignal?.reason);
    };
    if (callerSignal) {
      if (callerSignal.aborted) {
        ac.abort(callerSignal.reason);
      } else {
        callerSignal.addEventListener('abort', onCallerAbort, { once: true });
      }
    }

    try {
      let rawTicket: string;
      if (options.getTicket) {
        rawTicket = await options.getTicket();
      } else {
        const res = await fetchWebSocketTicket(options.ticketEndpoint, {
          ...options.ticketFetchInit,
          signal: ac.signal,
        });
        rawTicket = res.ticket;
      }

      if (gen !== this.connectGeneration || ac.signal.aborted) {
        return null;
      }

      const trimmed = typeof rawTicket === 'string' ? rawTicket.trim() : '';
      if (!trimmed) {
        throw new Error('WebSocket ticket provider returned an empty ticket.');
      }
      return trimmed;
    } catch (err) {
      if (gen !== this.connectGeneration || ac.signal.aborted) {
        return null;
      }
      const message =
        err instanceof Error && err.message
          ? err.message
          : 'Failed to acquire WebSocket authentication ticket.';
      this.emitWarning(message);
      throw err;
    } finally {
      if (callerSignal) {
        callerSignal.removeEventListener('abort', onCallerAbort);
      }
      if (this.ticketAbortController === ac) {
        this.ticketAbortController = null;
      }
    }
  }

  private abortTicketFetch(): void {
    if (this.ticketAbortController) {
      this.ticketAbortController.abort();
      this.ticketAbortController = null;
    }
  }

  private async maybeExecutePageTool(
    msg: Record<string, unknown>,
  ): Promise<void> {
    // Server-completed tool events already carry `result`; only execute tools
    // registered on our browser `toolHost` that await a client `tool_result`.
    if (!this.toolHost || msg.result !== undefined) {
      return;
    }
    const id = typeof msg.id === 'string' ? msg.id : '';
    const name = typeof msg.name === 'string' ? msg.name : '';
    if (!name || !this.toolHost.isRegistered(name)) {
      return;
    }
    const args =
      msg.args && typeof msg.args === 'object' && !Array.isArray(msg.args)
        ? (msg.args as Record<string, unknown>)
        : {};

    const ac = new AbortController();
    if (id) {
      this.inFlightPageTools.get(id)?.abort();
      this.inFlightPageTools.set(id, ac);
    }

    const started = performance.now();
    const out = await this.toolHost.callWithOutput(
      name,
      args,
      ac.signal,
      'live',
    );
    if (ac.signal.aborted) {
      return;
    }
    if (id && !this.inFlightPageTools.delete(id)) {
      return;
    }
    this.activeTransport.sendToolResult(id, name, out.result, {
      imageDataUrl: out.imageDataUrl,
      execMs: Math.round(performance.now() - started),
      ...(out.scheduling !== undefined ? { scheduling: out.scheduling } : {}),
      ...(out.willContinue !== undefined
        ? { willContinue: out.willContinue }
        : {}),
    });
  }

  private stopHudChannels(): void {
    for (const ch of this.hudChannels) {
      ch.stop();
    }
    this.hudChannels.clear();
  }

  private abortInFlightTools(): void {
    for (const ac of this.inFlightPageTools.values()) {
      ac.abort();
    }
    this.inFlightPageTools.clear();
  }

  private recordMediaError(
    source: MediaErrorSource,
    err: unknown,
  ): LiveMediaError {
    const classified = classifyMediaError(err, source);
    this.lastMediaError = classified;
    this.initOpts.onMediaError?.(classified);
    this.dispatchEvent(
      new CustomEvent<LiveMediaError>('mediaerror', { detail: classified }),
    );
    return classified;
  }

  private emitWarning(message: string): void {
    this.lastWarning = message;
    this.initOpts.onWarning?.(message);
    this.dispatchEvent(new CustomEvent<string>('warning', { detail: message }));
    this.emitChange();
  }

  private emitChange(): void {
    this.initOpts.onStateChange?.();
    this.dispatchEvent(new Event('change'));
  }
}
