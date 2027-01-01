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

import { base64ByteLength } from './visual-hud.js';

/**
 * Encodes an HTMLCanvasElement as a raw base64 JPEG payload (without the
 * `data:image/jpeg;base64,` prefix) asynchronously via `canvas.toBlob` so
 * encoding avoids blocking the main UI thread, falling back to `toDataURL`
 * when `toBlob` is unavailable.
 *
 * When `maxBytes` is supplied and > 0, steps JPEG quality down (`quality`,
 * `0.5`, `0.35`) and finally downscales by 0.5x so frames stay under WebRTC
 * DataChannel ceilings instead of being dropped.
 */
export async function canvasToJpegBase64(
  canvas: HTMLCanvasElement,
  quality = 0.7,
  maxBytes?: number,
): Promise<string | null> {
  const encode = async (
    target: HTMLCanvasElement,
    q: number,
  ): Promise<string | null> => {
    if (typeof target.toBlob === 'function') {
      const blob = await new Promise<Blob | null>((resolve) => {
        target.toBlob((b) => resolve(b), 'image/jpeg', q);
      });
      if (blob) {
        return new Promise<string | null>((resolve) => {
          const reader = new FileReader();
          reader.onload = () => {
            if (typeof reader.result !== 'string') {
              resolve(null);
              return;
            }
            resolve(reader.result.split(',')[1] ?? null);
          };
          reader.onerror = () => resolve(null);
          reader.readAsDataURL(blob);
        });
      }
    }
    const dataUrl = target.toDataURL('image/jpeg', q);
    return dataUrl.split(',')[1] ?? null;
  };

  if (!maxBytes || maxBytes <= 0) {
    return encode(canvas, quality);
  }

  const qualities = [quality, 0.5, 0.35].filter(
    (q, idx, arr) => q > 0 && q <= 1 && arr.indexOf(q) === idx,
  );
  let last: string | null = null;
  for (const q of qualities) {
    const b64 = await encode(canvas, q);
    if (!b64) continue;
    last = b64;
    if (base64ByteLength(b64) <= maxBytes) {
      return b64;
    }
  }

  // Final fallback: halve canvas dimensions and encode at lowest quality.
  if (canvas.width > 16 && canvas.height > 16) {
    const scaled = document.createElement('canvas');
    scaled.width = Math.max(1, Math.round(canvas.width * 0.5));
    scaled.height = Math.max(1, Math.round(canvas.height * 0.5));
    const sctx = scaled.getContext('2d');
    if (sctx) {
      sctx.drawImage(canvas, 0, 0, scaled.width, scaled.height);
      const b64 = await encode(scaled, qualities.at(-1) ?? 0.35);
      if (b64) {
        return b64;
      }
    }
  }

  return last;
}

export type PreviewElementProvider = () =>
  | Promise<HTMLVideoElement | null | undefined>
  | HTMLVideoElement
  | null
  | undefined;

export interface VisionCaptureCallbacks {
  onStateChange?: () => void;
  onError?: (kind: 'camera' | 'screen', err: unknown) => void;
  /** Sampling interval in milliseconds (default 1000 = 1 FPS). */
  intervalMs?: number;
  /** JPEG encoder quality in [0, 1] (default 0.7). */
  jpegQuality?: number;
  /** Maximum dimension in pixels for screen-share frames (default 1280). */
  maxScreenDimension?: number;
  /** Optional raw JPEG byte ceiling resolver (e.g. WebRTC DataChannel limit). */
  getMaxFrameBytes?: () => number | undefined;
}

/**
 * Framework-agnostic 1 FPS camera and screen-share JPEG frame sampler.
 *
 * Captures the MediaStream at its native device frame rate so any attached
 * `<video>` PiP preview renders smoothly, while sampling JPEG frames on an
 * offscreen `<canvas>` at `intervalMs` (default 1 FPS) for Gemini Live vision.
 */
export class VisionCapture {
  isCameraActive = false;
  isScreenShareActive = false;
  selectedCameraDeviceId = '';

  private readonly callbacks: VisionCaptureCallbacks;
  private cameraStream: MediaStream | null = null;
  private cameraIntervalId: ReturnType<typeof setInterval> | null = null;
  private cameraInternalVideo: HTMLVideoElement | null = null;
  private lastCameraOnJpegFrame: ((base64Jpeg: string) => void) | null = null;
  private lastCameraPreviewElProvider: PreviewElementProvider | undefined;
  private screenStream: MediaStream | null = null;
  private screenIntervalId: ReturnType<typeof setInterval> | null = null;
  private screenInternalVideo: HTMLVideoElement | null = null;
  private cameraToken = 0;
  private screenToken = 0;

  constructor(callbacks: VisionCaptureCallbacks = {}) {
    this.callbacks = callbacks;
  }

  stopAll(): void {
    this.stopCamera();
    this.stopScreenShare();
  }

  async toggleCamera(
    onJpegFrame: (base64Jpeg: string) => void,
    getPreviewEl?: PreviewElementProvider,
  ): Promise<void> {
    if (this.isCameraActive) {
      this.stopCamera();
    } else {
      await this.startCamera(onJpegFrame, getPreviewEl);
    }
  }

  /**
   * Selects a camera `deviceId` (or `''` / `null` for the system default).
   * When camera capture is currently active, restarts capture on the new
   * camera seamlessly.
   */
  async setCameraDevice(deviceId: string | null): Promise<void> {
    const normalized = (deviceId ?? '').trim();
    if (this.selectedCameraDeviceId === normalized && this.isCameraActive) {
      return;
    }
    this.selectedCameraDeviceId = normalized;
    if (this.isCameraActive && this.lastCameraOnJpegFrame) {
      await this.startCamera(
        this.lastCameraOnJpegFrame,
        this.lastCameraPreviewElProvider,
      );
    }
  }

  async startCamera(
    onJpegFrame: (base64Jpeg: string) => void,
    getPreviewEl?: PreviewElementProvider,
  ): Promise<void> {
    this.lastCameraOnJpegFrame = onJpegFrame;
    this.lastCameraPreviewElProvider = getPreviewEl;
    if (this.isScreenShareActive) {
      this.stopScreenShare();
    }
    const token = ++this.cameraToken;
    try {
      const videoConstraints: MediaTrackConstraints = {
        width: { ideal: 640 },
        height: { ideal: 480 },
        ...(this.selectedCameraDeviceId
          ? { deviceId: { exact: this.selectedCameraDeviceId } }
          : {}),
      };
      const stream = await navigator.mediaDevices.getUserMedia({
        video: videoConstraints,
      });
      if (token !== this.cameraToken) {
        stream.getTracks().forEach((t) => t.stop());
        return;
      }
      if (this.cameraStream) {
        this.cameraStream.getTracks().forEach((t) => t.stop());
      }
      this.cameraStream = stream;
      this.isCameraActive = true;
      this.callbacks.onStateChange?.();

      const previewEl =
        (await getPreviewEl?.()) ?? this.createHeadlessVideoElement('camera');
      if (token !== this.cameraToken) {
        this.stopCamera();
        return;
      }
      previewEl.srcObject = this.cameraStream;
      await previewEl.play().catch(() => {});
      if (token !== this.cameraToken) {
        this.stopCamera();
        return;
      }

      const canvas = document.createElement('canvas');
      const ctx = canvas.getContext('2d');
      const intervalMs = this.callbacks.intervalMs ?? 1000;
      const quality = this.callbacks.jpegQuality ?? 0.7;
      let inFlight = false;

      this.cameraIntervalId = setInterval(async () => {
        if (inFlight || token !== this.cameraToken) return;
        inFlight = true;
        try {
          const videoEl = (await getPreviewEl?.()) ?? previewEl;
          if (token !== this.cameraToken) return;
          if (!videoEl || !videoEl.videoWidth || !videoEl.videoHeight) return;

          const w = videoEl.videoWidth;
          const h = videoEl.videoHeight;
          if (canvas.width !== w) canvas.width = w;
          if (canvas.height !== h) canvas.height = h;
          ctx?.drawImage(videoEl, 0, 0, w, h);

          const base64Data = await canvasToJpegBase64(
            canvas,
            quality,
            this.callbacks.getMaxFrameBytes?.(),
          );
          if (token !== this.cameraToken) return;
          if (base64Data) {
            onJpegFrame(base64Data);
          }
        } finally {
          inFlight = false;
        }
      }, intervalMs);
    } catch (err) {
      this.stopCamera();
      this.callbacks.onError?.('camera', err);
    }
  }

  stopCamera(): void {
    this.cameraToken++;
    if (this.cameraIntervalId) {
      clearInterval(this.cameraIntervalId);
      this.cameraIntervalId = null;
    }
    if (this.cameraInternalVideo) {
      this.cameraInternalVideo.srcObject = null;
      this.cameraInternalVideo = null;
    }
    if (this.cameraStream) {
      this.cameraStream.getTracks().forEach((t) => t.stop());
      this.cameraStream = null;
    }
    if (this.isCameraActive) {
      this.isCameraActive = false;
      this.callbacks.onStateChange?.();
    }
  }

  async toggleScreenShare(
    onJpegFrame: (base64Jpeg: string) => void,
    getPreviewEl?: PreviewElementProvider,
  ): Promise<void> {
    if (this.isScreenShareActive) {
      this.stopScreenShare();
    } else {
      await this.startScreenShare(onJpegFrame, getPreviewEl);
    }
  }

  async startScreenShare(
    onJpegFrame: (base64Jpeg: string) => void,
    getPreviewEl?: PreviewElementProvider,
  ): Promise<void> {
    if (this.isCameraActive) {
      this.stopCamera();
    }
    const token = ++this.screenToken;
    try {
      const stream = await navigator.mediaDevices.getDisplayMedia({
        video: { width: { ideal: 1280 }, height: { ideal: 720 } },
        audio: false,
      });
      if (token !== this.screenToken) {
        stream.getTracks().forEach((t) => t.stop());
        return;
      }
      if (this.screenStream) {
        this.screenStream.getTracks().forEach((t) => t.stop());
      }
      this.screenStream = stream;
      this.isScreenShareActive = true;
      this.callbacks.onStateChange?.();

      const track = this.screenStream.getVideoTracks()[0];
      if (track) {
        track.onended = () => {
          this.stopScreenShare();
        };
      }

      const previewEl =
        (await getPreviewEl?.()) ?? this.createHeadlessVideoElement('screen');
      if (token !== this.screenToken) {
        this.stopScreenShare();
        return;
      }
      previewEl.srcObject = this.screenStream;
      await previewEl.play().catch(() => {});
      if (token !== this.screenToken) {
        this.stopScreenShare();
        return;
      }

      const canvas = document.createElement('canvas');
      const ctx = canvas.getContext('2d');
      const intervalMs = this.callbacks.intervalMs ?? 1000;
      const quality = this.callbacks.jpegQuality ?? 0.7;
      const maxDim = this.callbacks.maxScreenDimension ?? 1280;
      let inFlight = false;

      this.screenIntervalId = setInterval(async () => {
        if (inFlight || token !== this.screenToken) return;
        inFlight = true;
        try {
          const videoEl = (await getPreviewEl?.()) ?? previewEl;
          if (token !== this.screenToken) return;
          if (!videoEl || !videoEl.videoWidth || !videoEl.videoHeight) return;

          let w = videoEl.videoWidth;
          let h = videoEl.videoHeight;
          if (w > maxDim || h > maxDim) {
            if (w > h) {
              h = Math.round((h * maxDim) / w);
              w = maxDim;
            } else {
              w = Math.round((w * maxDim) / h);
              h = maxDim;
            }
          }

          if (canvas.width !== w) canvas.width = w;
          if (canvas.height !== h) canvas.height = h;
          ctx?.drawImage(videoEl, 0, 0, w, h);

          const base64Data = await canvasToJpegBase64(
            canvas,
            quality,
            this.callbacks.getMaxFrameBytes?.(),
          );
          if (token !== this.screenToken) return;
          if (base64Data) {
            onJpegFrame(base64Data);
          }
        } finally {
          inFlight = false;
        }
      }, intervalMs);
    } catch (err) {
      this.stopScreenShare();
      this.callbacks.onError?.('screen', err);
    }
  }

  stopScreenShare(): void {
    this.screenToken++;
    if (this.screenIntervalId) {
      clearInterval(this.screenIntervalId);
      this.screenIntervalId = null;
    }
    if (this.screenInternalVideo) {
      this.screenInternalVideo.srcObject = null;
      this.screenInternalVideo = null;
    }
    if (this.screenStream) {
      this.screenStream.getTracks().forEach((t) => {
        t.onended = null;
        t.stop();
      });
      this.screenStream = null;
    }
    if (this.isScreenShareActive) {
      this.isScreenShareActive = false;
      this.callbacks.onStateChange?.();
    }
  }

  private createHeadlessVideoElement(
    kind: 'camera' | 'screen',
  ): HTMLVideoElement {
    const v = document.createElement('video');
    v.muted = true;
    v.playsInline = true;
    if (kind === 'camera') {
      this.cameraInternalVideo = v;
    } else {
      this.screenInternalVideo = v;
    }
    return v;
  }
}
