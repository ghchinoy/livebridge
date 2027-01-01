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
  TranscriptAssembler,
  type TranscriptItem,
} from './transcript-assembler.js';
import type { PageToolSpec } from './webmcp-host.js';

export type ThinkingLevel = 'MINIMAL' | 'LOW' | 'MEDIUM' | 'HIGH';
export type FunctionResponseScheduling = 'WHEN_IDLE' | 'INTERRUPT' | 'SILENT';
export type InteractionStatus = 'IN_PROGRESS' | 'IDLE' | string;
export type TurnCoverage =
  | 'TURN_INCLUDES_ONLY_ACTIVITY'
  | 'TURN_INCLUDES_ALL_INPUT'
  | 'TURN_INCLUDES_AUDIO_ACTIVITY_AND_ALL_VIDEO';
export type MediaResolution =
  'MEDIA_RESOLUTION_LOW' | 'MEDIA_RESOLUTION_MEDIUM' | 'MEDIA_RESOLUTION_HIGH';

export interface SessionResumptionUpdate {
  newHandle?: string;
  resumable: boolean;
  lastConsumedClientMessageIndex?: number;
}

export interface ContextUpdatePayload {
  systemInstruction?: string;
  tools?: PageToolSpec[];
}

export interface ToolTimingEvent {
  id: string;
  name: string;
  roundTripMs?: number;
  execMs?: number;
}

export interface SandboxStepEvent {
  jobId: string;
  kind: string;
  detail: string;
  interactionId?: string;
  output?: string;
}

export interface SandboxArtifactEvent {
  id: string;
  jobId: string;
  path: string;
  mimeType: string;
  url: string;
  interactionId?: string;
  environmentId?: string;
}

/** Grounding citations and search suggestions emitted when Google Search grounding is enabled. */
export interface GroundingMetadataEvent {
  webSearchQueries?: string[];
  imageSearchQueries?: string[];
  groundingChunks?: Array<Record<string, unknown>>;
  searchEntryPoint?: {
    renderedContent?: string;
    sdkBlob?: string;
  };
}

export interface SendToolResultOptions {
  imageDataUrl?: string;
  execMs?: number;
  scheduling?: FunctionResponseScheduling;
  willContinue?: boolean;
}

export interface CloseDiagnostic {
  kind: 'limit' | 'invalid_config' | 'too_large' | 'abnormal';
  message: string;
}

/**
 * Classifies a WebSocket CloseEvent into a user-facing diagnostic message, or
 * `null` when the close was a normal user-requested termination (1000) or an
 * already-announced 10-minute session cap.
 */
export function describeCloseEvent(
  code: number,
  rawReason: string | undefined,
  state: {
    limitReachedAlreadySurfaced: boolean;
    isTerminating: boolean;
    hadErrorEvent: boolean;
  },
): CloseDiagnostic | null {
  const reason = rawReason?.trim() || '';
  if (state.limitReachedAlreadySurfaced || reason === 'Session limit reached') {
    if (state.limitReachedAlreadySurfaced) {
      return null;
    }
    return { kind: 'limit', message: '10-minute session limit reached.' };
  }
  if (code === 1007) {
    return {
      kind: 'invalid_config',
      message: reason || 'Invalid session configuration.',
    };
  }
  if (code === 1009) {
    return {
      kind: 'too_large',
      message: reason || 'Message too large \u2014 session disconnected.',
    };
  }
  if (!state.isTerminating && (code !== 1000 || state.hadErrorEvent)) {
    return {
      kind: 'abnormal',
      message: reason
        ? `Session closed: ${reason}`
        : 'Connection to Gemini Live failed or was lost.',
    };
  }
  return null;
}

/**
 * Decodes a standard Base64 string into an ArrayBuffer.
 */
export function base64ToArrayBuffer(base64: string): ArrayBuffer {
  const binary = atob(base64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes.buffer;
}

export interface LiveSocketClientOptions {
  url?: string;
  endpoint?: string;
  initialPayload?: unknown;
  terminateTimeoutMs?: number;
  /**
   * When true (default), outbound `sendAudioChunk` and `sendVideoFrame` calls
   * are dropped until the server confirms upstream setup by sending its first
   * frame (`session_info` or `media_config`). Prevents mic/camera traffic from
   * racing pre-dial validation or upstream `1007` rejections through proxies.
   */
  gateRealtimeMediaOnReady?: boolean;
  onBinaryFrame?: (data: ArrayBuffer) => void;
  onMediaConfig?: (msg: Record<string, unknown>) => void;
  onToolCall?: (msg: Record<string, unknown>) => void;
  onToolCallCancellation?: (
    ids: string[],
    msg: Record<string, unknown>,
  ) => void;
  onToolsRejected?: (tools: string[]) => void;
  onToolTiming?: (
    timing: ToolTimingEvent,
    raw?: Record<string, unknown>,
  ) => void;
  onSandboxStep?: (
    step: SandboxStepEvent,
    raw?: Record<string, unknown>,
  ) => void;
  onSandboxArtifact?: (
    artifact: SandboxArtifactEvent,
    raw?: Record<string, unknown>,
  ) => void;
  onGroundingMetadata?: (
    metadata: GroundingMetadataEvent,
    raw?: Record<string, unknown>,
  ) => void;
  onPong?: () => void;
  onInterrupted?: () => void;
  onTurnComplete?: () => void;
  onThought?: (text: string) => void;
  onInteractionStatus?: (status: InteractionStatus) => void;
  onGenerationComplete?: () => void;
  onSessionResumptionUpdate?: (update: SessionResumptionUpdate) => void;
  onGoAway?: (timeLeftMs: number) => void;
  onBeforeTerminate?: () => void;
  onProactiveAlert?: (msg: Record<string, unknown>) => void;
  onCustomMessage?: (msg: Record<string, unknown>) => void;
  onStateChange?: () => void;
  onWarning?: (message: string) => void;
  onDisconnected?: () => void;
}

/**
 * Framework-agnostic WebSocket switchboard client handling initial setup,
 * binary and base64-JSON media routing, partial/final transcript assembly,
 * tool call cards and cancellations, graceful farewell termination, and
 * RFC 6455 close diagnostics.
 */
export class LiveSocketClient {
  status = 'Idle';
  isTerminating = false;
  sessionMode = '';
  sessionModel = '';
  sessionLocation = '';
  interactionStatus: InteractionStatus | '' = '';
  resumptionHandle = '';
  resumable = false;
  lastCloseCode = 0;
  lastCloseReason = '';

  readonly transcriptAssembler = new TranscriptAssembler();

  private ws: WebSocket | null = null;
  private options: LiveSocketClientOptions | null = null;
  private terminateTimeoutId: ReturnType<typeof setTimeout> | null = null;
  private hasNotifiedDisconnect = false;
  private limitReached = false;
  private hadErrorEvent = false;
  private upstreamReady = false;

  get isConnected(): boolean {
    return this.ws !== null && this.ws.readyState === WebSocket.OPEN;
  }

  get transcript(): TranscriptItem[] {
    return this.transcriptAssembler.entries;
  }

  connect(options: LiveSocketClientOptions): void {
    this.cleanup();
    this.options = options;
    this.status = 'Connecting...';
    this.transcriptAssembler.reset();
    this.isTerminating = false;
    this.sessionMode = '';
    this.sessionModel = '';
    this.sessionLocation = '';
    this.interactionStatus = '';
    this.resumptionHandle = '';
    this.resumable = false;
    this.lastCloseCode = 0;
    this.lastCloseReason = '';
    this.hasNotifiedDisconnect = false;
    this.limitReached = false;
    this.hadErrorEvent = false;
    this.upstreamReady = options.gateRealtimeMediaOnReady === false;
    this.options.onStateChange?.();

    const wsUrl = options.url ?? this.resolveEndpointUrl(options.endpoint);
    const ws = new WebSocket(wsUrl);
    ws.binaryType = 'arraybuffer';
    this.ws = ws;

    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.status = 'Connected';
      this.options?.onStateChange?.();
      if (
        options.initialPayload !== undefined &&
        options.initialPayload !== null
      ) {
        ws.send(JSON.stringify(options.initialPayload));
      }
    };

    ws.onmessage = (event) => {
      if (this.ws !== ws) return;
      this.upstreamReady = true;
      if (event.data instanceof ArrayBuffer) {
        options.onBinaryFrame?.(event.data);
        return;
      }
      try {
        const msg = JSON.parse(event.data as string) as Record<string, unknown>;
        this.handleJsonMessage(msg);
      } catch (e) {
        console.error('Error parsing WebSocket message JSON', e);
      }
    };

    ws.onerror = (err) => {
      if (this.ws !== ws) return;
      console.error('WebSocket Error:', err);
      this.hadErrorEvent = true;
      this.status = 'Error connecting';
      this.options?.onStateChange?.();
    };

    ws.onclose = (event: CloseEvent) => {
      if (this.ws !== ws) return;
      this.lastCloseCode = event.code;
      this.lastCloseReason = event.reason ?? '';
      this.status = 'Disconnected';
      const diag = describeCloseEvent(event.code, event.reason, {
        limitReachedAlreadySurfaced: this.limitReached,
        isTerminating: this.isTerminating,
        hadErrorEvent: this.hadErrorEvent,
      });
      this.cleanup();
      if (diag) {
        this.options?.onWarning?.(diag.message);
      }
      this.options?.onStateChange?.();
      this.notifyDisconnect();
    };
  }

  sendPayload(payload: Record<string, unknown>): void {
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify(payload));
    }
  }

  sendAudioChunk(base64Data: string): void {
    if (!this.upstreamReady) return;
    this.sendPayload({
      type: 'audio',
      mimeType: 'audio/pcm;rate=16000',
      data: base64Data,
    });
  }

  /**
   * Signals that the realtime microphone audio stream has paused or stopped so
   * server-side VAD flushes the current turn immediately without waiting out
   * `silenceDurationMs`. No-ops before upstream setup or during termination.
   */
  sendAudioStreamEnd(): boolean {
    if (!this.upstreamReady || this.isTerminating || !this.isConnected) {
      return false;
    }
    this.sendPayload({ type: 'audio_stream_end' });
    return true;
  }

  sendVideoFrame(base64Jpeg: string, mimeType = 'image/jpeg'): void {
    if (!this.upstreamReady) return;
    this.sendPayload({
      type: 'video',
      mimeType,
      data: base64Jpeg,
    });
  }

  sendText(rawText: string): boolean {
    const text = rawText.trim();
    if (!text || !this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return false;
    }
    this.sendPayload({ type: 'text', data: text });
    this.transcriptAssembler.addUserText(text);
    this.options?.onStateChange?.();
    return true;
  }

  sendToolResult(
    id: string,
    name: string,
    result: Record<string, unknown>,
    options?: SendToolResultOptions,
  ): void {
    this.sendPayload({
      type: 'tool_result',
      id,
      name,
      result,
      ...(options?.imageDataUrl ? { image: options.imageDataUrl } : {}),
      ...(options?.execMs !== undefined ? { execMs: options.execMs } : {}),
      ...(options?.scheduling !== undefined
        ? { scheduling: options.scheduling }
        : {}),
      ...(options?.willContinue !== undefined
        ? { willContinue: options.willContinue }
        : {}),
    });
  }

  /**
   * Sends a mid-session `context_update` frame (`systemInstruction` and/or
   * `tools`, preserving `tools: []` when explicitly passed).
   */
  sendContextUpdate(update: ContextUpdatePayload): boolean {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return false;
    }
    if (update.systemInstruction === undefined && update.tools === undefined) {
      return false;
    }
    this.sendPayload({
      type: 'context_update',
      ...(update.systemInstruction !== undefined
        ? { systemInstruction: update.systemInstruction }
        : {}),
      ...(update.tools !== undefined ? { tools: update.tools } : {}),
    });
    return true;
  }

  /**
   * Requests a graceful spoken farewell via the server's `TerminateGate`,
   * falling back to hard socket closure after `terminateTimeoutMs` (default 15s).
   */
  terminate(): void {
    if (this.isTerminating) return;
    this.isTerminating = true;
    this.status = 'Disconnecting...';
    this.options?.onStateChange?.();

    this.options?.onBeforeTerminate?.();

    const timeoutMs = this.options?.terminateTimeoutMs ?? 15000;
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify({ type: 'control', action: 'terminate' }));
      this.terminateTimeoutId = setTimeout(() => {
        this.terminateTimeoutId = null;
        this.status = 'Disconnected';
        this.cleanup();
        this.options?.onStateChange?.();
        this.notifyDisconnect();
      }, timeoutMs);
    } else {
      this.status = 'Disconnected';
      this.cleanup();
      this.options?.onStateChange?.();
      this.notifyDisconnect();
    }
  }

  /** Alias for `terminate()`. */
  requestGracefulTermination(): void {
    this.terminate();
  }

  /** Immediately closes the WebSocket without waiting for a farewell turn. */
  disconnect(): void {
    this.status = 'Disconnected';
    this.cleanup();
    this.options?.onStateChange?.();
    this.notifyDisconnect();
  }

  cleanup(): void {
    if (this.terminateTimeoutId !== null) {
      clearTimeout(this.terminateTimeoutId);
      this.terminateTimeoutId = null;
    }
    this.isTerminating = false;
    this.upstreamReady = false;
    this.options?.onBeforeTerminate?.();
    if (this.ws) {
      const ws = this.ws;
      this.ws = null;
      if (
        ws.readyState === WebSocket.OPEN ||
        ws.readyState === WebSocket.CONNECTING
      ) {
        ws.close();
      }
    }
  }

  private resolveEndpointUrl(endpoint = '/ws'): string {
    const trimmed = endpoint.trim() || '/ws';
    if (/^wss?:\/\//i.test(trimmed)) {
      return trimmed;
    }
    if (/^https?:\/\//i.test(trimmed)) {
      return trimmed.replace(/^http/i, 'ws');
    }
    const path = trimmed.startsWith('/') ? trimmed : `/${trimmed}`;
    const wsProtocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    return `${wsProtocol}//${window.location.host}${path}`;
  }

  private handleJsonMessage(msg: Record<string, unknown>): void {
    const type = msg.type;
    if (type === 'session_info') {
      if (typeof msg.mode === 'string' && msg.mode) {
        this.sessionMode = msg.mode;
      }
      if (typeof msg.model === 'string' && msg.model) {
        this.sessionModel = msg.model;
      }
      if (typeof msg.location === 'string' && msg.location) {
        this.sessionLocation = msg.location;
      }
      if (Array.isArray(msg.rejectedOverrides)) {
        const fields = msg.rejectedOverrides.filter(
          (f): f is string => typeof f === 'string' && f.length > 0,
        );
        if (fields.length > 0) {
          this.options?.onWarning?.(
            `Ignored disallowed session overrides: ${fields.join(', ')}`,
          );
        }
      }
      this.options?.onStateChange?.();
    } else if (type === 'overrides_rejected' && Array.isArray(msg.fields)) {
      const fields = msg.fields.filter(
        (f): f is string => typeof f === 'string' && f.length > 0,
      );
      if (fields.length > 0) {
        this.options?.onWarning?.(
          `Ignored disallowed session overrides: ${fields.join(', ')}`,
        );
      }
    } else if (type === 'media_config' || type === 'audio_config') {
      this.options?.onMediaConfig?.(msg);
    } else if (type === 'audio' && typeof msg.data === 'string') {
      this.options?.onBinaryFrame?.(base64ToArrayBuffer(msg.data));
    } else if (type === 'transcript' || type === 'output_transcript') {
      const isFinished =
        msg.finished === true ||
        msg.finished === 'true' ||
        type === 'transcript';
      const text = typeof msg.text === 'string' ? msg.text : '';
      this.transcriptAssembler.appendTurn('assistant', text, isFinished, true);
      this.options?.onStateChange?.();
    } else if (type === 'input_transcript') {
      const isFinished = msg.finished === true || msg.finished === 'true';
      const text = typeof msg.text === 'string' ? msg.text : '';
      this.transcriptAssembler.appendTurn('user', text, isFinished, false);
      this.options?.onStateChange?.();
    } else if (type === 'tool_call' || type === 'tool_execution') {
      this.transcriptAssembler.addToolCall(msg);
      this.options?.onToolCall?.(msg);
      this.options?.onStateChange?.();
    } else if (type === 'tool_call_cancellation' && Array.isArray(msg.ids)) {
      const ids = msg.ids.filter((id): id is string => typeof id === 'string');
      this.transcriptAssembler.cancelToolCalls(ids);
      this.options?.onToolCallCancellation?.(ids, msg);
      this.options?.onStateChange?.();
    } else if (type === 'interrupted') {
      this.options?.onInterrupted?.();
      if (this.transcriptAssembler.markInterrupted()) {
        this.options?.onStateChange?.();
      }
    } else if (type === 'turn_complete') {
      if (this.transcriptAssembler.sealActiveTurns()) {
        this.options?.onStateChange?.();
      }
      this.options?.onTurnComplete?.();
    } else if (type === 'thought') {
      const text = typeof msg.text === 'string' ? msg.text : '';
      this.options?.onThought?.(text);
    } else if (
      type === 'interaction_status' &&
      typeof msg.status === 'string'
    ) {
      this.interactionStatus = msg.status;
      this.options?.onInteractionStatus?.(msg.status);
      this.options?.onStateChange?.();
    } else if (type === 'generation_complete') {
      this.options?.onGenerationComplete?.();
    } else if (type === 'session_resumption_update') {
      const update: SessionResumptionUpdate = {
        resumable: msg.resumable === true,
        ...(typeof msg.newHandle === 'string' && msg.newHandle
          ? { newHandle: msg.newHandle }
          : {}),
        ...(typeof msg.lastConsumedClientMessageIndex === 'number'
          ? {
              lastConsumedClientMessageIndex:
                msg.lastConsumedClientMessageIndex,
            }
          : {}),
      };
      this.resumable = update.resumable;
      if (update.newHandle !== undefined) {
        this.resumptionHandle = update.newHandle;
      }
      this.options?.onSessionResumptionUpdate?.(update);
      this.options?.onStateChange?.();
    } else if (type === 'go_away') {
      const timeLeftMs =
        typeof msg.timeLeftMs === 'number' && Number.isFinite(msg.timeLeftMs)
          ? msg.timeLeftMs
          : 0;
      this.options?.onGoAway?.(timeLeftMs);
    } else if (type === 'proactive_alert') {
      this.options?.onProactiveAlert?.(msg);
    } else if (type === 'tools_rejected' && Array.isArray(msg.tools)) {
      const tools = msg.tools.filter(
        (t): t is string => typeof t === 'string' && t.length > 0,
      );
      if (tools.length > 0) {
        this.options?.onToolsRejected?.(tools);
        this.options?.onWarning?.(`Rejected page tools: ${tools.join(', ')}`);
      }
    } else if (type === 'tool_timing') {
      const timing: ToolTimingEvent = {
        id: typeof msg.id === 'string' ? msg.id : '',
        name: typeof msg.name === 'string' ? msg.name : '',
        ...(typeof msg.roundTripMs === 'number'
          ? { roundTripMs: msg.roundTripMs }
          : {}),
        ...(typeof msg.execMs === 'number' ? { execMs: msg.execMs } : {}),
      };
      if (this.options?.onToolTiming) {
        this.options.onToolTiming(timing, msg);
      } else {
        this.options?.onCustomMessage?.(msg);
      }
    } else if (type === 'sandbox_step') {
      const step: SandboxStepEvent = {
        jobId: typeof msg.jobId === 'string' ? msg.jobId : '',
        kind: typeof msg.kind === 'string' ? msg.kind : 'sandbox',
        detail: typeof msg.detail === 'string' ? msg.detail : '',
        ...(typeof msg.interactionId === 'string' && msg.interactionId
          ? { interactionId: msg.interactionId }
          : {}),
        ...(typeof msg.output === 'string' && msg.output
          ? { output: msg.output }
          : {}),
      };
      if (this.options?.onSandboxStep) {
        this.options.onSandboxStep(step, msg);
      } else {
        this.options?.onCustomMessage?.(msg);
      }
    } else if (type === 'sandbox_artifact') {
      const artifact: SandboxArtifactEvent = {
        id: typeof msg.id === 'string' ? msg.id : '',
        jobId: typeof msg.jobId === 'string' ? msg.jobId : '',
        path: typeof msg.path === 'string' ? msg.path : '',
        mimeType: typeof msg.mimeType === 'string' ? msg.mimeType : '',
        url: typeof msg.url === 'string' ? msg.url : '',
        ...(typeof msg.interactionId === 'string' && msg.interactionId
          ? { interactionId: msg.interactionId }
          : {}),
        ...(typeof msg.environmentId === 'string' && msg.environmentId
          ? { environmentId: msg.environmentId }
          : {}),
      };
      if (this.options?.onSandboxArtifact) {
        this.options.onSandboxArtifact(artifact, msg);
      } else {
        this.options?.onCustomMessage?.(msg);
      }
    } else if (type === 'grounding_metadata') {
      const metadata: GroundingMetadataEvent = {
        ...(Array.isArray(msg.webSearchQueries)
          ? {
              webSearchQueries: msg.webSearchQueries.filter(
                (q): q is string => typeof q === 'string',
              ),
            }
          : {}),
        ...(Array.isArray(msg.imageSearchQueries)
          ? {
              imageSearchQueries: msg.imageSearchQueries.filter(
                (q): q is string => typeof q === 'string',
              ),
            }
          : {}),
        ...(Array.isArray(msg.groundingChunks)
          ? {
              groundingChunks: msg.groundingChunks.filter(
                (c): c is Record<string, unknown> =>
                  Boolean(c) && typeof c === 'object' && !Array.isArray(c),
              ),
            }
          : {}),
        ...(msg.searchEntryPoint &&
        typeof msg.searchEntryPoint === 'object' &&
        !Array.isArray(msg.searchEntryPoint)
          ? {
              searchEntryPoint: msg.searchEntryPoint as {
                renderedContent?: string;
                sdkBlob?: string;
              },
            }
          : {}),
      };
      if (this.options?.onGroundingMetadata) {
        this.options.onGroundingMetadata(metadata, msg);
      } else {
        this.options?.onCustomMessage?.(msg);
      }
    } else if (type === 'pong') {
      this.options?.onPong?.();
    } else if (
      type === 'status' &&
      (msg.error === 'session_limit_reached' ||
        msg.message === 'session_limit_reached')
    ) {
      this.limitReached = true;
      this.status = '10m Session Limit Reached';
      this.options?.onWarning?.('10-minute session limit reached.');
      this.options?.onStateChange?.();
    } else {
      this.options?.onCustomMessage?.(msg);
    }
  }

  private notifyDisconnect(): void {
    if (this.hasNotifiedDisconnect) return;
    this.hasNotifiedDisconnect = true;
    this.options?.onDisconnected?.();
  }
}
