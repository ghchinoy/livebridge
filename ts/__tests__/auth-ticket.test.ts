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

import { LitElement, html } from 'lit';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  DEFAULT_AUTH_CONFIG_ENDPOINT,
  LiveSession,
  WebSocketTicketError,
  appendTicketToUrl,
  fetchAuthConfig,
  fetchWebSocketTicket,
} from '../index.js';
import { LiveSessionController } from '../lit/index.js';

class TicketMockWebSocket {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;
  static instances: TicketMockWebSocket[] = [];

  readonly url: string;
  binaryType: BinaryType = 'blob';
  readyState = TicketMockWebSocket.CONNECTING;
  sent: string[] = [];

  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  onclose: ((ev: CloseEvent) => void) | null = null;

  constructor(url: string) {
    this.url = url;
    TicketMockWebSocket.instances.push(this);
  }

  send(data: string): void {
    this.sent.push(data);
  }

  close(code = 1000, reason = ''): void {
    this.readyState = TicketMockWebSocket.CLOSED;
    this.onclose?.(new CloseEvent('close', { code, reason }));
  }
}

describe('WebSocket ticket helpers (ts/auth.ts)', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    TicketMockWebSocket.instances = [];
  });

  it('appendTicketToUrl preserves existing query params and encodes values', () => {
    expect(appendTicketToUrl('/ws', 'abc.def')).toBe('/ws?ticket=abc.def');
    expect(appendTicketToUrl('/ws?avatar=Kira&model=live', 'tok+1/2=3')).toBe(
      '/ws?avatar=Kira&model=live&ticket=tok%2B1%2F2%3D3',
    );
    expect(
      appendTicketToUrl('wss://example.com/ws?foo=bar#frag', 't1', 'auth'),
    ).toBe('wss://example.com/ws?foo=bar&auth=t1#frag');
    expect(appendTicketToUrl('/ws?ticket=old', 'new-tok')).toBe(
      '/ws?ticket=new-tok',
    );
    expect(() => appendTicketToUrl('/ws', '   ')).toThrow(
      /ticket must be non-empty/i,
    );
  });

  it('fetchWebSocketTicket posts to endpoint and parses ticket + expiresAt', async () => {
    const fetchSpy = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          ticket: 'payload.signature',
          expiresAt: '2026-12-20T15:00:00Z',
        }),
        {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        },
      ),
    );
    vi.stubGlobal('fetch', fetchSpy);

    const res = await fetchWebSocketTicket('/api/ticket', {
      headers: { 'X-Test': '1' },
    });
    expect(res).toEqual({
      ticket: 'payload.signature',
      expiresAt: '2026-12-20T15:00:00Z',
    });
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    const [url, init] = fetchSpy.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/ticket');
    expect(init.method).toBe('POST');
    expect(init.headers).toEqual({ 'X-Test': '1' });
  });

  it('fetchWebSocketTicket surfaces 401/403 and malformed JSON as WebSocketTicketError', async () => {
    vi.stubGlobal(
      'fetch',
      vi
        .fn()
        .mockResolvedValueOnce(new Response('Unauthorized', { status: 401 }))
        .mockResolvedValueOnce(new Response('Forbidden', { status: 403 }))
        .mockResolvedValueOnce(
          new Response(JSON.stringify({ ticket: '' }), { status: 200 }),
        ),
    );

    await expect(fetchWebSocketTicket('/api/ticket')).rejects.toMatchObject({
      name: 'WebSocketTicketError',
      status: 401,
    });
    await expect(fetchWebSocketTicket('/api/ticket')).rejects.toBeInstanceOf(
      WebSocketTicketError,
    );
    await expect(fetchWebSocketTicket('/api/ticket')).rejects.toThrow(
      /non-empty ticket/i,
    );
  });
});

describe('LiveSession & LiveSessionController ticket lifecycle', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    TicketMockWebSocket.instances = [];
  });

  it('posts to ticketEndpoint, preserves existing query params, and fetches fresh ticket on reconnect', async () => {
    vi.stubGlobal('WebSocket', TicketMockWebSocket);
    let seq = 0;
    const fetchSpy = vi.fn().mockImplementation(async () => {
      seq++;
      return new Response(
        JSON.stringify({
          ticket: `tok+${seq}/sig`,
          expiresAt: '2026-12-20T15:00:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    });
    vi.stubGlobal('fetch', fetchSpy);

    const session = new LiveSession({ mode: 'audio' });
    await session.connect({
      endpoint: '/ws/live?avatar=Kira',
      ticketEndpoint: '/api/ticket',
      autoStartMic: false,
    });

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(fetchSpy.mock.calls[0][0]).toBe('/api/ticket');
    expect((fetchSpy.mock.calls[0][1] as RequestInit).method).toBe('POST');
    expect(TicketMockWebSocket.instances).toHaveLength(1);
    expect(TicketMockWebSocket.instances[0].url).toContain(
      '/ws/live?avatar=Kira&ticket=tok%2B1%2Fsig',
    );

    // Reconnect must acquire a fresh ticket (never cache/reuse single-use ticket).
    session.disconnect();
    await session.connect({
      endpoint: '/ws/live?avatar=Kira',
      ticketEndpoint: '/api/ticket',
      autoStartMic: false,
    });

    expect(fetchSpy).toHaveBeenCalledTimes(2);
    expect(TicketMockWebSocket.instances).toHaveLength(2);
    expect(TicketMockWebSocket.instances[1].url).toContain(
      '/ws/live?avatar=Kira&ticket=tok%2B2%2Fsig',
    );
    session.disconnect();
  });

  it('supports custom getTicket callback and ticketQueryParam with absolute url', async () => {
    vi.stubGlobal('WebSocket', TicketMockWebSocket);
    const getTicket = vi.fn().mockResolvedValue('custom-tok-1');

    const session = new LiveSession({ mode: 'audio' });
    await session.connect({
      url: 'wss://relay.example.com/ws?mode=audio',
      getTicket,
      ticketQueryParam: 'ws_ticket',
      autoStartMic: false,
    });

    expect(getTicket).toHaveBeenCalledTimes(1);
    expect(TicketMockWebSocket.instances).toHaveLength(1);
    expect(TicketMockWebSocket.instances[0].url).toBe(
      'wss://relay.example.com/ws?mode=audio&ws_ticket=custom-tok-1',
    );
    session.disconnect();
  });

  it('surfaces non-2xx ticket failure as warning and does not open WebSocket', async () => {
    vi.stubGlobal('WebSocket', TicketMockWebSocket);
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(new Response('Unauthorized', { status: 401 })),
    );

    const warnings: string[] = [];
    const session = new LiveSession({
      mode: 'audio',
      onWarning: (msg) => warnings.push(msg),
    });

    await expect(
      session.connect({
        endpoint: '/ws/live',
        ticketEndpoint: '/api/ticket',
        autoStartMic: false,
      }),
    ).rejects.toBeInstanceOf(WebSocketTicketError);

    expect(TicketMockWebSocket.instances).toHaveLength(0);
    expect(warnings).toHaveLength(1);
    expect(warnings[0]).toContain('401');
    expect(session.lastWarning).toContain('401');
  });

  it('ignores stale in-flight ticket fetch when disconnect() is called before resolution', async () => {
    vi.stubGlobal('WebSocket', TicketMockWebSocket);
    let resolveFetch!: (res: Response) => void;
    let capturedSignal: AbortSignal | undefined;
    const fetchSpy = vi.fn().mockImplementation((_url, init?: RequestInit) => {
      capturedSignal = init?.signal ?? undefined;
      return new Promise<Response>((resolve) => {
        resolveFetch = resolve;
      });
    });
    vi.stubGlobal('fetch', fetchSpy);

    const warnings: string[] = [];
    const session = new LiveSession({
      mode: 'audio',
      onWarning: (msg) => warnings.push(msg),
    });

    const connectPromise = session.connect({
      endpoint: '/ws/live',
      ticketEndpoint: '/api/ticket',
      autoStartMic: false,
    });

    // Disconnect while POST /api/ticket is still in flight.
    session.disconnect();
    expect(capturedSignal?.aborted).toBe(true);

    // Resolve the stale fetch after disconnect; socket must NOT open.
    resolveFetch(
      new Response(JSON.stringify({ ticket: 'stale-ticket' }), { status: 200 }),
    );
    await connectPromise;

    expect(TicketMockWebSocket.instances).toHaveLength(0);
    expect(warnings).toHaveLength(0);
  });

  it('LiveSessionController delegates ticketEndpoint options transparently', async () => {
    vi.stubGlobal('WebSocket', TicketMockWebSocket);
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ ticket: 'lit-ticket-1' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      ),
    );

    class TicketTestHost extends LitElement {
      readonly ctrl = new LiveSessionController(this, { mode: 'audio' });
      override render() {
        return html`<span>${this.ctrl.status}</span>`;
      }
    }
    const tag = 'ticket-test-host';
    if (!customElements.get(tag)) {
      customElements.define(tag, TicketTestHost);
    }
    const el = document.createElement(tag) as TicketTestHost;
    document.body.appendChild(el);
    try {
      await el.ctrl.connect({
        endpoint: '/ws/live',
        ticketEndpoint: '/api/ticket',
        autoStartMic: false,
      });
      expect(TicketMockWebSocket.instances).toHaveLength(1);
      expect(TicketMockWebSocket.instances[0].url).toContain(
        '/ws/live?ticket=lit-ticket-1',
      );
    } finally {
      el.remove();
    }
  });

  it('LiveSessionController exposes lastWarning and requests host update on 401 ticket failure', async () => {
    vi.stubGlobal('WebSocket', TicketMockWebSocket);
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(new Response('Unauthorized', { status: 401 })),
    );

    class TicketWarnHost extends LitElement {
      readonly ctrl = new LiveSessionController(this, { mode: 'audio' });
      override render() {
        return html`<div class="warn">${this.ctrl.lastWarning}</div>`;
      }
    }
    const tag = 'ticket-warn-host';
    if (!customElements.get(tag)) {
      customElements.define(tag, TicketWarnHost);
    }
    const el = document.createElement(tag) as TicketWarnHost;
    document.body.appendChild(el);
    try {
      await expect(
        el.ctrl.connect({
          endpoint: '/ws/live',
          ticketEndpoint: '/api/ticket',
          autoStartMic: false,
        }),
      ).rejects.toBeInstanceOf(WebSocketTicketError);

      await el.updateComplete;
      expect(el.ctrl.lastWarning).toContain('401');
      expect(el.shadowRoot?.querySelector('.warn')?.textContent).toContain(
        '401',
      );

      // clearWarning() clears lastWarning and updates the Lit host.
      el.ctrl.clearWarning();
      await el.updateComplete;
      expect(el.ctrl.lastWarning).toBe('');
      expect(el.shadowRoot?.querySelector('.warn')?.textContent).toBe('');
    } finally {
      el.remove();
    }
  });

  it('fetchAuthConfig and LiveSession authConfigEndpoint await discovery before dialing without racing', async () => {
    vi.stubGlobal('WebSocket', TicketMockWebSocket);
    const fetchSpy = vi.fn().mockImplementation((url: string) => {
      if (url === DEFAULT_AUTH_CONFIG_ENDPOINT) {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              mode: 'iap+ticket',
              ticketAuth: true,
              ticketEndpoint: '/api/ticket',
              ticketQueryParam: 'tok',
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          ),
        );
      }
      if (url === '/api/ticket') {
        return Promise.resolve(
          new Response(JSON.stringify({ ticket: 'discovered-99' }), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          }),
        );
      }
      return Promise.resolve(new Response('not found', { status: 404 }));
    });
    vi.stubGlobal('fetch', fetchSpy);

    const cfg = await fetchAuthConfig();
    expect(cfg).toEqual({
      mode: 'iap+ticket',
      ticketAuth: true,
      ticketEndpoint: '/api/ticket',
      ticketQueryParam: 'tok',
    });

    const session = new LiveSession({ mode: 'audio' });
    await session.connect({
      endpoint: '/ws/live',
      authConfigEndpoint: DEFAULT_AUTH_CONFIG_ENDPOINT,
      autoStartMic: false,
    });
    expect(TicketMockWebSocket.instances).toHaveLength(1);
    expect(TicketMockWebSocket.instances[0].url).toContain(
      '/ws/live?tok=discovered-99',
    );
    session.disconnect();
  });

  it('authConfigEndpoint warns without 404 POST when server requires ticketAuth without ticketEndpoint', async () => {
    vi.stubGlobal('WebSocket', TicketMockWebSocket);
    const fetchSpy = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ mode: 'ticket', ticketAuth: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    vi.stubGlobal('fetch', fetchSpy);

    const session = new LiveSession({ mode: 'audio' });
    await expect(
      session.connect({
        endpoint: '/ws/live',
        authConfigEndpoint: '/api/auth-config',
        autoStartMic: false,
      }),
    ).rejects.toThrow(/no ticket issuer endpoint/i);

    expect(fetchSpy).toHaveBeenCalledTimes(1);
    expect(TicketMockWebSocket.instances).toHaveLength(0);
    expect(session.lastWarning).toContain('no ticket issuer endpoint');
  });

  it('caches authConfigEndpoint across reconnects and exposes isConnecting during async discovery', async () => {
    vi.stubGlobal('WebSocket', TicketMockWebSocket);
    let authConfigFetches = 0;
    let ticketFetches = 0;
    let resolveAuthConfig!: (res: Response) => void;

    vi.stubGlobal(
      'fetch',
      vi.fn().mockImplementation((url: string) => {
        if (url === DEFAULT_AUTH_CONFIG_ENDPOINT) {
          authConfigFetches++;
          return new Promise<Response>((resolve) => {
            resolveAuthConfig = resolve;
          });
        }
        if (url === '/api/ticket') {
          ticketFetches++;
          return Promise.resolve(
            new Response(
              JSON.stringify({ ticket: `cached-tok-${ticketFetches}` }),
              { status: 200, headers: { 'Content-Type': 'application/json' } },
            ),
          );
        }
        return Promise.resolve(new Response('not found', { status: 404 }));
      }),
    );

    const session = new LiveSession({ mode: 'audio' });
    expect(session.isConnecting).toBe(false);

    const firstConnect = session.connect({
      endpoint: '/ws/live',
      authConfigEndpoint: DEFAULT_AUTH_CONFIG_ENDPOINT,
      autoStartMic: false,
    });
    expect(session.isConnecting).toBe(true);

    resolveAuthConfig(
      new Response(
        JSON.stringify({
          mode: 'iap+ticket',
          ticketAuth: true,
          ticketEndpoint: '/api/ticket',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    await firstConnect;

    const ws1 = TicketMockWebSocket.instances[0];
    expect(ws1.url).toContain('/ws/live?ticket=cached-tok-1');
    ws1.readyState = TicketMockWebSocket.OPEN;
    ws1.onopen?.(new Event('open'));
    expect(session.isConnected).toBe(true);
    expect(session.isConnecting).toBe(false);

    // Reconnect reuses cached AuthConfig (0 extra GET /api/auth-config RTTs) while minting a fresh ticket.
    session.disconnect();
    await session.connect({
      endpoint: '/ws/live',
      authConfigEndpoint: DEFAULT_AUTH_CONFIG_ENDPOINT,
      autoStartMic: false,
    });
    expect(authConfigFetches).toBe(1);
    expect(ticketFetches).toBe(2);
    expect(TicketMockWebSocket.instances[1].url).toContain(
      '/ws/live?ticket=cached-tok-2',
    );
    session.disconnect();
  });

  it('fetchAuthConfig treats HTML SPA fallbacks as ticketAuth=false and LiveSocketClient resolves full or slashless endpoints', async () => {
    vi.stubGlobal('WebSocket', TicketMockWebSocket);
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response('<!doctype html><html></html>', {
          status: 200,
          headers: { 'Content-Type': 'text/html; charset=utf-8' },
        }),
      ),
    );

    await expect(fetchAuthConfig('/api/auth-config')).resolves.toEqual({
      ticketAuth: false,
    });

    const s1 = new LiveSession({ mode: 'audio' });
    await s1.connect({ endpoint: 'ws/custom', autoStartMic: false });
    expect(TicketMockWebSocket.instances[0].url).toMatch(
      /^wss?:\/\/[^/]+\/ws\/custom$/,
    );
    s1.disconnect();

    const s2 = new LiveSession({ mode: 'audio' });
    await s2.connect({
      endpoint: 'wss://gateway.example.com/ws/live',
      autoStartMic: false,
    });
    expect(TicketMockWebSocket.instances[1].url).toBe(
      'wss://gateway.example.com/ws/live',
    );
    s2.disconnect();
  });
});
