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

/**
 * Policy configuring automatic reconnection with jittered exponential backoff
 * after unexpected WebSocket or WebRTC transport drops.
 */
export interface ReconnectPolicy {
  /** Enable automatic reconnection (default `true` when an object is supplied). */
  enabled?: boolean;
  /** Maximum consecutive reconnect attempts before giving up (default `5`). */
  maxAttempts?: number;
  /** Base backoff delay in milliseconds for attempt 1 (default `500`). */
  initialDelayMs?: number;
  /** Maximum backoff delay cap in milliseconds (default `15000`). */
  maxDelayMs?: number;
  /** Exponential growth multiplier per attempt (default `2`). */
  backoffMultiplier?: number;
  /** Symmetric random jitter fraction in `[0, 1]` (default `0.25`). */
  jitterRatio?: number;
  /** Optional deterministic RNG in `[0, 1)` for unit testing. */
  random?: () => number;
}

export interface ReconnectingEventDetail {
  attempt: number;
  maxAttempts: number;
  delayMs: number;
}

export interface ResolvedReconnectPolicy {
  enabled: boolean;
  maxAttempts: number;
  initialDelayMs: number;
  maxDelayMs: number;
  backoffMultiplier: number;
  jitterRatio: number;
  random: () => number;
}

export function resolveReconnectPolicy(
  input?: boolean | ReconnectPolicy,
): ResolvedReconnectPolicy {
  if (!input) {
    return {
      enabled: false,
      maxAttempts: 0,
      initialDelayMs: 500,
      maxDelayMs: 15000,
      backoffMultiplier: 2,
      jitterRatio: 0.25,
      random: Math.random,
    };
  }
  const cfg = input === true ? {} : input;
  return {
    enabled: cfg.enabled !== false,
    maxAttempts: Math.max(0, Math.floor(cfg.maxAttempts ?? 5)),
    initialDelayMs: Math.max(0, cfg.initialDelayMs ?? 500),
    maxDelayMs: Math.max(cfg.initialDelayMs ?? 500, cfg.maxDelayMs ?? 15000),
    backoffMultiplier: Math.max(1, cfg.backoffMultiplier ?? 2),
    jitterRatio: Math.min(1, Math.max(0, cfg.jitterRatio ?? 0.25)),
    random: cfg.random ?? Math.random,
  };
}

/**
 * Computes the jittered exponential backoff delay in milliseconds for a
 * 1-indexed reconnect `attempt`.
 */
export function computeReconnectDelayMs(
  attempt: number,
  policy: ResolvedReconnectPolicy,
): number {
  const exp = Math.max(0, attempt - 1);
  const base = Math.min(
    policy.maxDelayMs,
    policy.initialDelayMs * Math.pow(policy.backoffMultiplier, exp),
  );
  if (policy.jitterRatio <= 0 || base <= 0) {
    return Math.round(base);
  }
  const spread = base * policy.jitterRatio;
  const offset = (policy.random() * 2 - 1) * spread;
  return Math.max(0, Math.round(base + offset));
}

/**
 * Returns whether a WebSocket close code represents a non-retryable terminal
 * failure (normal close, invalid setup config, auth/policy violation, or
 * message too large).
 */
export function isNonRetryableCloseCode(
  code?: number,
  reason?: string,
): boolean {
  if (reason && reason.trim() === 'Session limit reached') {
    return true;
  }
  return code === 1000 || code === 1007 || code === 1008 || code === 1009;
}
