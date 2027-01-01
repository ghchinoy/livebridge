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
  LiveSocketClient,
  type ContextUpdatePayload,
  type GroundingMetadataEvent,
  type InteractionStatus,
  type LiveSocketClientOptions,
  type SandboxArtifactEvent,
  type SandboxStepEvent,
  type SendToolResultOptions,
  type SessionResumptionUpdate,
  type ToolTimingEvent,
} from './live-socket.js';
import type { TranscriptItem } from './transcript-assembler.js';

export type LiveTransportKind = 'websocket' | 'webrtc';

/**
 * Custom HTTP headers attached to broker requests (for example, an application
 * `Authorization: Bearer <jwt>` header). May be a static key-value map or a
 * sync/async provider function invoked before each request so expiring
 * credentials can be refreshed.
 */
export type LiveRequestHeaders =
  | Record<string, string>
  | (() => Record<string, string> | Promise<Record<string, string>>);

/**
 * Capability flags advertised by an active `LiveTransport` so UIs can
 * adaptively enable or hide transport- and model-specific controls (for
 * example, hiding a text composer on full-duplex sessions where mid-session
 * text input is unsupported).
 */
export interface LiveSessionCapabilities {
  transport: LiveTransportKind;
  fullDuplex: boolean;
  supportsTextInput: boolean;
  supportsAvatar: boolean;
  supportsContextUpdate: boolean;
  supportsVisualHud: boolean;
}

export interface LiveTransportConnectOptions {
  url?: string;
  endpoint?: string;
  /** Optional static or async custom headers for broker HTTP requests. */
  headers?: LiveRequestHeaders;
  initialPayload?: unknown;
  terminateTimeoutMs?: number;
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
 * Transport abstraction consumed by `LiveSession`, decoupling high-level
 * microphone, playback, vision, tool, and reactive UI coordination from the
 * underlying wire protocol (WebSocket switchboard vs. direct WebRTC).
 */
export interface LiveTransport {
  readonly kind: LiveTransportKind;
  readonly capabilities: LiveSessionCapabilities;
  readonly status: string;
  readonly isConnected: boolean;
  readonly isTerminating: boolean;
  readonly sessionMode: string;
  readonly sessionModel: string;
  readonly sessionLocation: string;
  readonly interactionStatus: InteractionStatus | '';
  readonly resumptionHandle: string;
  readonly resumable: boolean;
  readonly transcript: TranscriptItem[];

  connect(options: LiveTransportConnectOptions): void | Promise<void>;
  sendPayload(payload: Record<string, unknown>): void;
  sendAudioChunk(base64Data: string): void;
  sendAudioStreamEnd(): boolean;
  sendVideoFrame(
    base64Jpeg: string,
    mimeType?: string,
    streamId?: string,
  ): boolean | void;
  sendText(rawText: string): boolean;
  sendToolResult(
    id: string,
    name: string,
    result: Record<string, unknown>,
    options?: SendToolResultOptions,
  ): void;
  sendContextUpdate(update: ContextUpdatePayload): boolean;
  terminate(): void;
  disconnect(): void;
  cleanup(): void;
}

const WEBSOCKET_CAPABILITIES: LiveSessionCapabilities = Object.freeze({
  transport: 'websocket',
  fullDuplex: false,
  supportsTextInput: true,
  supportsAvatar: true,
  supportsContextUpdate: true,
  supportsVisualHud: false,
});

/**
 * `LiveTransport` adapter backed by `LiveSocketClient` for the `livebridge`
 * WebSocket switchboard (`BidiGenerateContent`).
 */
export class LiveSocketTransport implements LiveTransport {
  readonly kind: LiveTransportKind = 'websocket';
  readonly client: LiveSocketClient;

  constructor(client: LiveSocketClient = new LiveSocketClient()) {
    this.client = client;
  }

  get capabilities(): LiveSessionCapabilities {
    return WEBSOCKET_CAPABILITIES;
  }

  get status(): string {
    return this.client.status;
  }

  get isConnected(): boolean {
    return this.client.isConnected;
  }

  get isTerminating(): boolean {
    return this.client.isTerminating;
  }

  get sessionMode(): string {
    return this.client.sessionMode;
  }

  get sessionModel(): string {
    return this.client.sessionModel;
  }

  get sessionLocation(): string {
    return this.client.sessionLocation;
  }

  get interactionStatus(): InteractionStatus | '' {
    return this.client.interactionStatus;
  }

  get resumptionHandle(): string {
    return this.client.resumptionHandle;
  }

  get resumable(): boolean {
    return this.client.resumable;
  }

  get transcript(): TranscriptItem[] {
    return this.client.transcript;
  }

  connect(options: LiveTransportConnectOptions): void {
    const socketOpts: LiveSocketClientOptions = options;
    this.client.connect(socketOpts);
  }

  sendPayload(payload: Record<string, unknown>): void {
    this.client.sendPayload(payload);
  }

  sendAudioChunk(base64Data: string): void {
    this.client.sendAudioChunk(base64Data);
  }

  sendAudioStreamEnd(): boolean {
    return this.client.sendAudioStreamEnd();
  }

  sendVideoFrame(base64Jpeg: string, mimeType = 'image/jpeg'): void {
    this.client.sendVideoFrame(base64Jpeg, mimeType);
  }

  sendText(rawText: string): boolean {
    return this.client.sendText(rawText);
  }

  sendToolResult(
    id: string,
    name: string,
    result: Record<string, unknown>,
    options?: SendToolResultOptions,
  ): void {
    this.client.sendToolResult(id, name, result, options);
  }

  sendContextUpdate(update: ContextUpdatePayload): boolean {
    return this.client.sendContextUpdate(update);
  }

  terminate(): void {
    this.client.terminate();
  }

  disconnect(): void {
    this.client.disconnect();
  }

  cleanup(): void {
    this.client.cleanup();
  }
}
