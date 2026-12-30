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

export const DEFAULT_TICKET_QUERY_PARAM = 'ticket';

export const DEFAULT_AUTH_CONFIG_ENDPOINT = '/api/auth-config';

/**
 * Auth discovery metadata returned by Go `(*auth.ServerGuard).AuthConfigHandler`
 * (`GET /api/auth-config`).
 */
export interface AuthConfig {
  mode?: string;
  ticketAuth: boolean;
  ticketEndpoint?: string;
  ticketQueryParam?: string;
}

/**
 * Fetches server authentication discovery metadata from `endpoint` (default
 * `GET /api/auth-config`). Returns `{ ticketAuth: false }` when the endpoint
 * responds with HTTP 404 (servers without auth discovery), and throws on
 * network/abort or unexpected HTTP/JSON errors.
 */
export async function fetchAuthConfig(
  endpoint = DEFAULT_AUTH_CONFIG_ENDPOINT,
  init?: RequestInit,
): Promise<AuthConfig> {
  const target = endpoint.trim();
  if (!target) {
    throw new Error('Auth config endpoint must be non-empty.');
  }
  const res = await fetch(target, {
    ...init,
    method: init?.method ?? 'GET',
    cache: init?.cache ?? 'no-store',
  });
  if (res.status === 404) {
    return { ticketAuth: false };
  }
  if (!res.ok) {
    throw new Error(`Auth config request failed (${res.status}).`);
  }
  const contentType = (res.headers.get('content-type') ?? '').toLowerCase();
  if (contentType.includes('text/html')) {
    // Vite SPA fallbacks or unmounted auth-config routes often return 200 HTML.
    return { ticketAuth: false };
  }
  let parsed: unknown;
  try {
    parsed = await res.json();
  } catch {
    throw new Error(
      `Auth config response was not valid JSON${contentType ? ` (content-type: ${contentType})` : ''}.`,
    );
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new Error('Auth config response must be a JSON object.');
  }
  const record = parsed as Record<string, unknown>;
  const ticketAuth = record.ticketAuth === true;
  const mode =
    typeof record.mode === 'string' && record.mode.trim()
      ? record.mode.trim()
      : undefined;
  const ticketEndpoint =
    typeof record.ticketEndpoint === 'string' && record.ticketEndpoint.trim()
      ? record.ticketEndpoint.trim()
      : undefined;
  const ticketQueryParam =
    typeof record.ticketQueryParam === 'string' &&
    record.ticketQueryParam.trim()
      ? record.ticketQueryParam.trim()
      : undefined;
  return {
    ticketAuth,
    ...(mode !== undefined ? { mode } : {}),
    ...(ticketEndpoint !== undefined ? { ticketEndpoint } : {}),
    ...(ticketQueryParam !== undefined ? { ticketQueryParam } : {}),
  };
}

export interface WebSocketTicketResponse {
  ticket: string;
  expiresAt?: string;
}

/**
 * Error raised when acquiring or validating a single-use WebSocket upgrade
 * ticket fails. Never includes raw ticket material in its message.
 */
export class WebSocketTicketError extends Error {
  readonly status?: number;
  readonly endpoint: string;

  constructor(message: string, endpoint: string, status?: number) {
    super(message);
    this.name = 'WebSocketTicketError';
    this.endpoint = endpoint;
    this.status = status;
  }
}

/**
 * Exchanges primary HTTP authentication (e.g. IAP or session cookie) at
 * `endpoint` (default `POST /api/ticket`) for a single-use WebSocket upgrade
 * ticket (`{ ticket, expiresAt }`).
 */
export async function fetchWebSocketTicket(
  endpoint = '/api/ticket',
  init?: RequestInit,
): Promise<WebSocketTicketResponse> {
  const target = endpoint.trim();
  if (!target) {
    throw new WebSocketTicketError(
      'WebSocket ticket endpoint must be non-empty.',
      endpoint,
    );
  }

  const res = await fetch(target, {
    ...init,
    method: init?.method ?? 'POST',
  });

  if (!res.ok) {
    const message =
      res.status === 401 || res.status === 403
        ? `WebSocket ticket authentication failed (${res.status}).`
        : `WebSocket ticket request failed (${res.status}).`;
    throw new WebSocketTicketError(message, target, res.status);
  }

  let parsed: unknown;
  try {
    parsed = await res.json();
  } catch {
    throw new WebSocketTicketError(
      'WebSocket ticket response was not valid JSON.',
      target,
      res.status,
    );
  }

  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new WebSocketTicketError(
      'WebSocket ticket response must be a JSON object.',
      target,
      res.status,
    );
  }

  const record = parsed as Record<string, unknown>;
  const rawTicket =
    typeof record.ticket === 'string' ? record.ticket.trim() : '';
  if (!rawTicket) {
    throw new WebSocketTicketError(
      'WebSocket ticket response did not include a non-empty ticket.',
      target,
      res.status,
    );
  }

  const expiresAt =
    typeof record.expiresAt === 'string' && record.expiresAt.trim()
      ? record.expiresAt.trim()
      : undefined;

  return expiresAt !== undefined
    ? { ticket: rawTicket, expiresAt }
    : { ticket: rawTicket };
}

/**
 * Attaches a single-use `ticket` to a relative WebSocket path (e.g.
 * `'/ws?avatar=Kira'`) or absolute WebSocket URL (`'wss://host/ws?model=foo'`),
 * preserving all existing query parameters and URL fragments.
 */
export function appendTicketToUrl(
  wsUrl: string,
  ticket: string,
  queryParam = DEFAULT_TICKET_QUERY_PARAM,
): string {
  const cleanTicket = ticket.trim();
  if (!cleanTicket) {
    throw new Error('WebSocket ticket must be non-empty.');
  }
  const param = queryParam.trim() || DEFAULT_TICKET_QUERY_PARAM;

  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(wsUrl)) {
    const parsed = new URL(wsUrl);
    parsed.searchParams.set(param, cleanTicket);
    return parsed.toString();
  }

  const parsed = new URL(wsUrl, 'http://livebridge.invalid');
  parsed.searchParams.set(param, cleanTicket);
  return `${parsed.pathname}${parsed.search}${parsed.hash}`;
}
