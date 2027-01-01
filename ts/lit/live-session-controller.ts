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

import type { ReactiveController, ReactiveControllerHost } from 'lit';
import {
  LiveSession,
  type AgentState,
  type LiveSessionConnectOptions,
  type LiveSessionDisconnectOptions,
  type LiveSessionInit,
} from '../live-session.js';
import type { MediaDeviceSnapshot } from '../media-devices.js';
import type { LiveMediaError } from '../media-errors.js';
import type {
  ContextUpdatePayload,
  InteractionStatus,
} from '../live-socket.js';
import type { LiveSessionCapabilities } from '../live-transport.js';
import type {
  WebRTCConnectionStats,
  WebRTCUsageStats,
} from '../live-webrtc.js';
import type { RollingCaptionAssembler } from '../rolling-captions.js';
import type { TranscriptItem } from '../transcript-assembler.js';
import type { PreviewElementProvider } from '../vision-capture.js';
import type { VisualHudChannel, VisualHudOptions } from '../visual-hud.js';

/**
 * Lit 3 `ReactiveController` wrapping `LiveSession`, automatically scheduling
 * `host.requestUpdate()` on session, transcript, audio, video, and vision state
 * transitions and disconnecting cleanly when the host element leaves the DOM.
 */
export class LiveSessionController implements ReactiveController {
  readonly session: LiveSession;
  private readonly host: ReactiveControllerHost;

  constructor(host: ReactiveControllerHost, init: LiveSessionInit = {}) {
    this.host = host;
    this.session = new LiveSession({
      ...init,
      onStateChange: () => {
        init.onStateChange?.();
        this.host.requestUpdate();
      },
      onWarning: (message) => {
        init.onWarning?.(message);
        this.host.requestUpdate();
      },
    });
    host.addController(this);
  }

  get capabilities(): LiveSessionCapabilities {
    return this.session.capabilities;
  }

  get status(): string {
    return this.session.status;
  }

  get isConnected(): boolean {
    return this.session.isConnected;
  }

  get isConnecting(): boolean {
    return this.session.isConnecting;
  }

  get agentState(): AgentState {
    return this.session.agentState;
  }

  get isAgentSpeaking(): boolean {
    return this.session.isAgentSpeaking;
  }

  get isPlaying(): boolean {
    return this.session.isPlaying;
  }

  get isPlaybackBlocked(): boolean {
    return this.session.isPlaybackBlocked;
  }

  get hasVideoTrack(): boolean {
    return this.session.hasVideoTrack;
  }

  get lastMediaError(): LiveMediaError | null {
    return this.session.lastMediaError;
  }

  get isTerminating(): boolean {
    return this.session.isTerminating;
  }

  get isReconnecting(): boolean {
    return this.session.isReconnecting;
  }

  get reconnectAttempt(): number {
    return this.session.reconnectAttempt;
  }

  get transcript(): TranscriptItem[] {
    return this.session.transcript;
  }

  get rollingCaptions(): RollingCaptionAssembler | null {
    return this.session.rollingCaptions;
  }

  get usage(): WebRTCUsageStats | null {
    return this.session.usage;
  }

  get sessionModel(): string {
    return this.session.sessionModel;
  }

  get sessionLocation(): string {
    return this.session.sessionLocation;
  }

  get interactionStatus(): InteractionStatus | '' {
    return this.session.interactionStatus;
  }

  get resumptionHandle(): string {
    return this.session.resumptionHandle;
  }

  get resumable(): boolean {
    return this.session.resumable;
  }

  get isRecording(): boolean {
    return this.session.isRecording;
  }

  get isMuted(): boolean {
    return this.session.isMuted;
  }

  get isCameraActive(): boolean {
    return this.session.isCameraActive;
  }

  get isScreenShareActive(): boolean {
    return this.session.isScreenShareActive;
  }

  get micRms(): number {
    return this.session.micRms;
  }

  get lastWarning(): string {
    return this.session.lastWarning;
  }

  clearWarning(): void {
    this.session.clearWarning();
  }

  async resumePlayback(): Promise<boolean> {
    return this.session.resumePlayback();
  }

  recoverVideoPlayback(): boolean {
    return this.session.recoverVideoPlayback();
  }

  async listMediaDevices(): Promise<MediaDeviceSnapshot> {
    return this.session.listMediaDevices();
  }

  async setInputDevice(deviceId: string | null): Promise<boolean> {
    return this.session.setInputDevice(deviceId);
  }

  async setOutputDevice(deviceId: string | null): Promise<boolean> {
    return this.session.setOutputDevice(deviceId);
  }

  async setVideoDevice(deviceId: string | null): Promise<void> {
    return this.session.setVideoDevice(deviceId);
  }

  async getConnectionStats(): Promise<WebRTCConnectionStats | null> {
    return this.session.getConnectionStats();
  }

  hostConnected(): void {}

  hostDisconnected(): void {
    this.session.disconnect();
  }

  async connect(options?: LiveSessionConnectOptions): Promise<void> {
    await this.session.connect(options);
  }

  attachVideoElement(videoEl: HTMLVideoElement | null): void {
    this.session.attachVideoElement(videoEl);
  }

  createHudChannel(options?: VisualHudOptions): VisualHudChannel | null {
    return this.session.createHudChannel(options);
  }

  async setVideoTrack(track: MediaStreamTrack | null): Promise<void> {
    await this.session.setVideoTrack(track);
  }

  async toggleMic(): Promise<void> {
    await this.session.toggleMic();
  }

  toggleMute(): void {
    this.session.toggleMute();
  }

  async toggleCamera(getPreviewEl?: PreviewElementProvider): Promise<void> {
    await this.session.toggleCamera(getPreviewEl);
  }

  async toggleScreenShare(
    getPreviewEl?: PreviewElementProvider,
  ): Promise<void> {
    await this.session.toggleScreenShare(getPreviewEl);
  }

  sendText(text: string): boolean {
    return this.session.sendText(text);
  }

  sendVideoFrame(
    base64Jpeg: string,
    mimeType = 'image/jpeg',
    streamId?: string,
  ): boolean {
    return this.session.sendVideoFrame(base64Jpeg, mimeType, streamId);
  }

  updateContext(update: ContextUpdatePayload): boolean {
    return this.session.updateContext(update);
  }

  sendAudioStreamEnd(): boolean {
    return this.session.sendAudioStreamEnd();
  }

  terminate(): void {
    this.session.terminate();
  }

  disconnect(options?: LiveSessionDisconnectOptions): void {
    this.session.disconnect(options);
  }
}
