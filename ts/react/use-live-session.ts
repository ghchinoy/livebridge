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
  createContext,
  createElement,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import {
  LiveSession,
  type AgentState,
  type LiveSessionConnectOptions,
  type LiveSessionDisconnectOptions,
  type LiveSessionInit,
} from '../live-session.js';
import type { InteractionStatus } from '../live-socket.js';
import type { LiveSessionCapabilities } from '../live-transport.js';
import type {
  WebRTCConnectionStats,
  WebRTCUsageStats,
} from '../live-webrtc.js';
import type { MediaDeviceSnapshot } from '../media-devices.js';
import type { LiveMediaError } from '../media-errors.js';
import type { RollingCaptionAssembler } from '../rolling-captions.js';
import type { TranscriptItem } from '../transcript-assembler.js';
import type { PreviewElementProvider } from '../vision-capture.js';

/** Reactive state and bound actions returned by `useLiveSession()`. */
export interface UseLiveSessionResult {
  readonly session: LiveSession;
  readonly capabilities: LiveSessionCapabilities;
  readonly status: string;
  readonly agentState: AgentState;
  readonly isConnected: boolean;
  readonly isConnecting: boolean;
  readonly isReconnecting: boolean;
  readonly reconnectAttempt: number;
  readonly isTerminating: boolean;
  readonly isRecording: boolean;
  readonly isMuted: boolean;
  readonly isPlaying: boolean;
  readonly isPlaybackBlocked: boolean;
  readonly isAgentSpeaking: boolean;
  readonly isCameraActive: boolean;
  readonly isScreenShareActive: boolean;
  readonly hasVideoTrack: boolean;
  readonly micRms: number;
  readonly transcript: TranscriptItem[];
  readonly rollingCaptions: RollingCaptionAssembler | null;
  readonly usage: WebRTCUsageStats | null;
  readonly sessionModel: string;
  readonly sessionLocation: string;
  readonly interactionStatus: InteractionStatus | '';
  readonly lastWarning: string;
  readonly lastMediaError: LiveMediaError | null;

  connect(options?: LiveSessionConnectOptions): Promise<void>;
  disconnect(options?: LiveSessionDisconnectOptions): void;
  terminate(): void;
  toggleMic(): Promise<void>;
  startMic(): Promise<void>;
  stopMic(): void;
  toggleMute(): void;
  setMuted(muted: boolean): void;
  toggleCamera(getPreviewEl?: PreviewElementProvider): Promise<void>;
  toggleScreenShare(getPreviewEl?: PreviewElementProvider): Promise<void>;
  stopVision(): void;
  sendText(text: string): boolean;
  sendVideoFrame(
    base64Jpeg: string,
    mimeType?: string,
    streamId?: string,
  ): boolean;
  resumePlayback(): Promise<boolean>;
  recoverVideoPlayback(): boolean;
  listMediaDevices(): Promise<MediaDeviceSnapshot>;
  setInputDevice(deviceId: string | null): Promise<boolean>;
  setOutputDevice(deviceId: string | null): Promise<boolean>;
  setVideoDevice(deviceId: string | null): Promise<void>;
  getConnectionStats(): Promise<WebRTCConnectionStats | null>;
  attachVideoElement(videoEl: HTMLVideoElement | null): void;
  clearWarning(): void;
}

/**
 * React 18/19 hook wrapping `LiveSession` with automatic event subscription
 * and StrictMode-safe unmount cleanup.
 */
export function useLiveSession(
  init: LiveSessionInit = {},
): UseLiveSessionResult {
  const sessionRef = useRef<LiveSession | null>(null);
  if (sessionRef.current === null) {
    sessionRef.current = new LiveSession(init);
  }
  const session = sessionRef.current;

  const [, setVersion] = useState(0);
  const bump = useCallback(() => {
    setVersion((v) => v + 1);
  }, []);

  useEffect(() => {
    const events = [
      'change',
      'warning',
      'mediaerror',
      'reconnecting',
      'disconnect',
    ];
    for (const ev of events) {
      session.addEventListener(ev, bump);
    }
    return () => {
      for (const ev of events) {
        session.removeEventListener(ev, bump);
      }
      session.disconnect();
    };
  }, [session, bump]);

  const connect = useCallback(
    (options?: LiveSessionConnectOptions) => session.connect(options),
    [session],
  );
  const disconnect = useCallback(
    (options?: LiveSessionDisconnectOptions) => session.disconnect(options),
    [session],
  );
  const terminate = useCallback(() => session.terminate(), [session]);
  const toggleMic = useCallback(() => session.toggleMic(), [session]);
  const startMic = useCallback(() => session.startMic(), [session]);
  const stopMic = useCallback(() => session.stopMic(), [session]);
  const toggleMute = useCallback(() => session.toggleMute(), [session]);
  const setMuted = useCallback(
    (muted: boolean) => session.setMuted(muted),
    [session],
  );
  const toggleCamera = useCallback(
    (getPreviewEl?: PreviewElementProvider) =>
      session.toggleCamera(getPreviewEl),
    [session],
  );
  const toggleScreenShare = useCallback(
    (getPreviewEl?: PreviewElementProvider) =>
      session.toggleScreenShare(getPreviewEl),
    [session],
  );
  const stopVision = useCallback(() => session.stopVision(), [session]);
  const sendText = useCallback(
    (text: string) => session.sendText(text),
    [session],
  );
  const sendVideoFrame = useCallback(
    (base64Jpeg: string, mimeType?: string, streamId?: string) =>
      session.sendVideoFrame(base64Jpeg, mimeType, streamId),
    [session],
  );
  const resumePlayback = useCallback(() => session.resumePlayback(), [session]);
  const recoverVideoPlayback = useCallback(
    () => session.recoverVideoPlayback(),
    [session],
  );
  const listMediaDevices = useCallback(
    () => session.listMediaDevices(),
    [session],
  );
  const setInputDevice = useCallback(
    (deviceId: string | null) => session.setInputDevice(deviceId),
    [session],
  );
  const setOutputDevice = useCallback(
    (deviceId: string | null) => session.setOutputDevice(deviceId),
    [session],
  );
  const setVideoDevice = useCallback(
    (deviceId: string | null) => session.setVideoDevice(deviceId),
    [session],
  );
  const getConnectionStats = useCallback(
    () => session.getConnectionStats(),
    [session],
  );
  const attachVideoElement = useCallback(
    (videoEl: HTMLVideoElement | null) => session.attachVideoElement(videoEl),
    [session],
  );
  const clearWarning = useCallback(() => session.clearWarning(), [session]);

  return {
    session,
    capabilities: session.capabilities,
    status: session.status,
    agentState: session.agentState,
    isConnected: session.isConnected,
    isConnecting: session.isConnecting,
    isReconnecting: session.isReconnecting,
    reconnectAttempt: session.reconnectAttempt,
    isTerminating: session.isTerminating,
    isRecording: session.isRecording,
    isMuted: session.isMuted,
    isPlaying: session.isPlaying,
    isPlaybackBlocked: session.isPlaybackBlocked,
    isAgentSpeaking: session.isAgentSpeaking,
    isCameraActive: session.isCameraActive,
    isScreenShareActive: session.isScreenShareActive,
    hasVideoTrack: session.hasVideoTrack,
    micRms: session.micRms,
    transcript: session.transcript,
    rollingCaptions: session.rollingCaptions,
    usage: session.usage,
    sessionModel: session.sessionModel,
    sessionLocation: session.sessionLocation,
    interactionStatus: session.interactionStatus,
    lastWarning: session.lastWarning,
    lastMediaError: session.lastMediaError,
    connect,
    disconnect,
    terminate,
    toggleMic,
    startMic,
    stopMic,
    toggleMute,
    setMuted,
    toggleCamera,
    toggleScreenShare,
    stopVision,
    sendText,
    sendVideoFrame,
    resumePlayback,
    recoverVideoPlayback,
    listMediaDevices,
    setInputDevice,
    setOutputDevice,
    setVideoDevice,
    getConnectionStats,
    attachVideoElement,
    clearWarning,
  };
}

const LiveSessionContext = createContext<UseLiveSessionResult | null>(null);

export interface LiveSessionProviderProps {
  init?: LiveSessionInit;
  children?: ReactNode;
}

/**
 * React Context provider sharing a single `useLiveSession()` instance across a
 * component subtree.
 */
export function LiveSessionProvider({
  init,
  children,
}: LiveSessionProviderProps) {
  const value = useLiveSession(init);
  return createElement(LiveSessionContext.Provider, { value }, children);
}

/**
 * Reads the nearest `LiveSessionProvider` context value. Throws when called
 * outside a `<LiveSessionProvider>`.
 */
export function useLiveSessionContext(): UseLiveSessionResult {
  const ctx = useContext(LiveSessionContext);
  if (!ctx) {
    throw new Error(
      'useLiveSessionContext must be used within a <LiveSessionProvider>.',
    );
  }
  return ctx;
}
