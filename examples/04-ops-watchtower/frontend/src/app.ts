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
  WebmcpToolError,
  WebmcpToolHost,
  getSpeakerLabel,
} from '@ghchinoy/livebridge';
import { LiveSessionController } from '@ghchinoy/livebridge/lit';
import { LitElement, css, html } from 'lit';

type NodeHealth = 'healthy' | 'degraded' | 'down';

interface ServiceNode {
  id: string;
  label: string;
  status: NodeHealth;
  x: number;
  y: number;
}

const COLORS: Record<NodeHealth, string> = {
  healthy: '#22c55e',
  degraded: '#f59e0b',
  down: '#ef4444',
};

export class OpsWatchtowerApp extends LitElement {
  static override styles = css`
    :host {
      display: block;
      max-width: 1120px;
      margin: 0 auto;
      padding: 1.25rem;
    }
    .topbar {
      display: flex;
      justify-content: space-between;
      align-items: center;
      margin-bottom: 1rem;
    }
    .grid {
      display: grid;
      grid-template-columns: 500px 1fr;
      gap: 1.2rem;
    }
    @media (max-width: 900px) {
      .topbar {
      display: flex;
      justify-content: space-between;
      align-items: center;
      margin-bottom: 1rem;
    }
    .grid {
        grid-template-columns: 1fr;
      }
    }
    .card {
      background: #111827;
      border: 1px solid #1f2937;
      border-radius: 16px;
      padding: 1.1rem;
      display: flex;
      flex-direction: column;
      gap: 0.85rem;
    }
    canvas {
      width: 100%;
      border-radius: 12px;
      background: #030712;
      border: 1px solid #1f2937;
    }
    .row {
      display: flex;
      gap: 0.5rem;
      flex-wrap: wrap;
      align-items: center;
    }
    button {
      padding: 0.5rem 0.9rem;
      border-radius: 999px;
      border: 1px solid #64748b;
      background: #1e293b;
      color: #f8fafc;
      font-weight: 600;
      cursor: pointer;
    }
    button:focus-visible,
    input:focus-visible {
      outline: 2px solid #38bdf8;
      outline-offset: 2px;
    }
    input::placeholder {
      color: #cbd5e1;
      opacity: 1;
    }
    h1 {
      margin: 0;
      font-size: 1.2rem;
    }
    h2 {
      margin: 0;
      font-size: 1rem;
    }
    button.primary {
      background: #38bdf8;
      color: #082f49;
      border-color: transparent;
    }
    button.warn {
      background: #f59e0b;
      color: #451a03;
      border-color: transparent;
    }
    button:disabled {
      opacity: 0.45;
      cursor: not-allowed;
    }
    .transcript {
      height: 360px;
      overflow-y: auto;
      background: #030712;
      border-radius: 12px;
      padding: 0.85rem;
      display: flex;
      flex-direction: column;
      gap: 0.55rem;
    }
    .transcript:focus-visible {
      outline: 2px solid #38bdf8;
      outline-offset: 2px;
    }
    .turn {
      padding: 0.55rem 0.8rem;
      border-radius: 10px;
      max-width: 88%;
      font-size: 0.9rem;
    }
    .turn.user {
      align-self: flex-end;
      background: #1d4ed8;
    }
    .turn.assistant {
      align-self: flex-start;
      background: #1e293b;
    }
    .turn.tool {
      align-self: stretch;
      max-width: 100%;
      background: #0f172a;
      border: 1px solid #334155;
      font-family: ui-monospace, monospace;
      font-size: 0.78rem;
    }
    .turn-speaker {
      font-size: 0.68rem;
      font-weight: 700;
      text-transform: uppercase;
      letter-spacing: 0.06em;
      margin-bottom: 0.2rem;
      color: #94a3b8;
      font-family: ui-sans-serif, system-ui, sans-serif;
    }
    .turn.user .turn-speaker {
      color: #dbeafe;
    }
    .turn.tool .turn-speaker {
      color: #fbbf24;
    }
    .meta {
      font-size: 0.8rem;
      color: #94a3b8;
    }
    .warning {
      font-size: 0.84rem;
      color: #fde68a;
      background: #451a03;
      border: 1px solid #b45309;
      border-radius: 10px;
      padding: 0.55rem 0.75rem;
    }
    input {
      flex: 1;
      padding: 0.5rem 0.75rem;
      border-radius: 8px;
      border: 1px solid #334155;
      background: #030712;
      color: #f8fafc;
    }
  `;

  private readonly nodes: ServiceNode[] = [
    { id: 'api-gateway', label: 'API Gateway', status: 'healthy', x: 120, y: 90 },
    { id: 'auth-service', label: 'Auth Service', status: 'healthy', x: 360, y: 90 },
    { id: 'payments-db', label: 'Payments DB', status: 'healthy', x: 120, y: 230 },
    { id: 'live-relay', label: 'Live Relay', status: 'healthy', x: 360, y: 230 },
  ];

  private readonly toolHost = new WebmcpToolHost((signal) => ({ signal }));
  private readonly live = new LiveSessionController(this, {
    mode: 'audio',
    chimePreset: 'soft',
    toolHost: this.toolHost,
  });

  private lastTiming = '';
  private lastAlert = '';
  override connectedCallback(): void {
    super.connectedCallback();
    const ready = this.registerTools();
    this.toolHost.waitForToolsUntil(ready);
    void ready;
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    this.toolHost.unregisterAll();
  }

  private async registerTools(): Promise<void> {
    await this.toolHost.register([
      {
        name: 'inspect_topology',
        title: 'Inspect service topology',
        description:
          'Returns current health status of all services on the topology canvas and captures a visual snapshot.',
        inputSchema: { type: 'object', properties: {} },
        outputSchema: {
          type: 'object',
          properties: {
            nodes: {
              type: 'array',
              description: 'Current status of each service node on the board.',
              items: {
                type: 'object',
                properties: {
                  id: { type: 'string', description: 'Service node ID.' },
                  status: {
                    type: 'string',
                    enum: ['healthy', 'degraded', 'down'],
                    description: 'Current health state of the service node.',
                  },
                },
                required: ['id', 'status'],
              },
            },
          },
          required: ['nodes'],
        },
        readOnly: true,
        execute: async () => ({
          result: {
            nodes: this.nodes.map(({ id, status }) => ({ id, status })),
          },
          imageDataUrl: this.renderCanvasSnapshot(),
        }),
      },
      {
        name: 'set_node_status',
        title: 'Update service node status',
        description:
          'Updates a service node status on the topology canvas and captures a visual snapshot.',
        inputSchema: {
          type: 'object',
          properties: {
            node: {
              type: 'string',
              description:
                'Service node identifier (for example, payments-db, api-gateway, auth-service, or live-relay).',
            },
            status: {
              type: 'string',
              enum: ['healthy', 'degraded', 'down'],
              description: 'Target health state to apply to the service node.',
            },
          },
          required: ['node', 'status'],
        },
        outputSchema: {
          type: 'object',
          properties: {
            updated: { type: 'string', description: 'Updated node ID.' },
            status: {
              type: 'string',
              enum: ['healthy', 'degraded', 'down'],
              description: 'New health state applied to the node.',
            },
          },
          required: ['updated', 'status'],
        },
        execute: async (args) => {
          const id = String(args.node ?? '').trim();
          const st = String(args.status ?? '') as NodeHealth;
          const target = this.nodes.find((n) => n.id === id);
          if (!target) {
            throw new WebmcpToolError(
              `Unknown node "${id}". Call inspect_topology to list valid node IDs.`,
            );
          }
          if (!COLORS[st]) {
            throw new WebmcpToolError(
              `Invalid status "${st}". Use healthy, degraded, or down.`,
            );
          }
          target.status = st;
          const snapshot = this.renderCanvasSnapshot();
          this.requestUpdate();
          return {
            result: { updated: id, status: st },
            imageDataUrl: snapshot,
          };
        },
      },
    ]);
    if (!this.isConnected) {
      this.toolHost.unregisterAll();
    }
  }

  protected override firstUpdated(): void {
    this.renderCanvasSnapshot();
  }

  private renderCanvasSnapshot(): string {
    const canvas = this.renderRoot.querySelector('canvas');
    if (!canvas) return '';
    const ctx = canvas.getContext('2d');
    if (!ctx) return '';

    ctx.fillStyle = '#030712';
    ctx.fillRect(0, 0, canvas.width, canvas.height);

    // Edges
    ctx.strokeStyle = '#334155';
    ctx.lineWidth = 2;
    const pairs: Array<[number, number]> = [
      [0, 1],
      [0, 2],
      [1, 3],
      [2, 3],
    ];
    for (const [a, b] of pairs) {
      ctx.beginPath();
      ctx.moveTo(this.nodes[a].x, this.nodes[a].y);
      ctx.lineTo(this.nodes[b].x, this.nodes[b].y);
      ctx.stroke();
    }

    // Nodes
    for (const node of this.nodes) {
      ctx.fillStyle = '#111827';
      ctx.strokeStyle = COLORS[node.status];
      ctx.lineWidth = 3;
      ctx.beginPath();
      ctx.roundRect(node.x - 85, node.y - 34, 170, 68, 12);
      ctx.fill();
      ctx.stroke();

      ctx.fillStyle = '#f8fafc';
      ctx.font = 'bold 14px ui-sans-serif, system-ui, sans-serif';
      ctx.textAlign = 'center';
      ctx.fillText(node.label, node.x, node.y - 4);

      ctx.fillStyle = COLORS[node.status];
      ctx.font = '12px ui-monospace, monospace';
      ctx.fillText(node.status.toUpperCase(), node.x, node.y + 18);
    }

    return canvas.toDataURL('image/jpeg', 0.82);
  }

  private async startSession(): Promise<void> {
    try {
      await this.live.connect({
        endpoint: '/ws/live',
        authConfigEndpoint: '/api/auth-config',
        advertisePageTools: true,
        onProactiveAlert: (alert) => {
          this.lastAlert = `${String(alert.source ?? 'ops')}: ${String(alert.summary ?? '')}`;
          this.requestUpdate();
        },
        onToolTiming: (timing) => {
          this.lastTiming = `${timing.name}: ${String(timing.execMs ?? 0)}ms page / ${String(timing.roundTripMs ?? 0)}ms RTT`;
          this.requestUpdate();
        },
      });
    } catch {
      // LiveSession surfaces connect/ticket errors via lastWarning.
    }
  }

  private async simulateIncident(): Promise<void> {
    await fetch('/api/incident', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        service: 'payments-db',
        title: 'Replication lag spiked to 4.8s',
        logs: 'WARN primary->replica-2 wal_lag_ms=4810 conn_pool=98%',
      }),
    });
  }

  private cycleChime(): void {
    this.live.session.chime.cycleMode();
    this.requestUpdate();
  }

  private handlePrompt(e: SubmitEvent): void {
    e.preventDefault();
    const input = this.renderRoot.querySelector('input');
    if (input && this.live.sendText(input.value)) {
      input.value = '';
    }
  }

  protected override render() {
    const active = this.live.isConnected && !this.live.isTerminating;
    const topologySummary = this.nodes
      .map((n) => `${n.label}: ${n.status}`)
      .join(', ');
    return html`
      <main>
        <header class="topbar">
          <h1>04 · Ops Watchtower</h1>
          <span class="meta" role="status" aria-live="polite"
            >${this.live.status}</span
          >
        </header>
        <div class="grid">
          <section class="card">
            <div style="display:flex;justify-content:space-between;align-items:center">
              <h2>Live Service Topology (WebMCP + SeeVisualResults)</h2>
              <span class="meta">Mode: ${this.toolHost.mode}</span>
            </div>
            <canvas
              width="480"
              height="320"
              role="img"
              aria-label=${`Service topology: ${topologySummary}`}
            >
              ${topologySummary}
            </canvas>
            <div class="row">
              <button class="warn" @click=${() => void this.simulateIncident()}>
                Simulate Incident Webhook
              </button>
              <button @click=${() => this.cycleChime()}>
                Chime: ${this.live.session.chime.mode}
              </button>
            </div>
            ${this.lastTiming
              ? html`<div class="meta" role="status" aria-live="polite">
                  Last page tool: ${this.lastTiming}
                </div>`
              : null}
            ${this.lastAlert
              ? html`<div class="meta" role="alert" style="color:#fcd34d">
                  Alert: ${this.lastAlert}
                </div>`
              : null}
          </section>

          <section class="card">
            <div style="display:flex;justify-content:space-between;align-items:center">
              <h2>Operations Copilot</h2>
            </div>
          ${this.live.lastWarning
            ? html`<div class="warning" role="alert">
                ${this.live.lastWarning}
              </div>`
            : null}
          <div class="row">
            <button
              class="primary"
              ?disabled=${this.live.isConnecting ||
              this.live.isConnected ||
              this.live.isTerminating}
              @click=${() => void this.startSession()}
            >
              Connect Copilot
            </button>
            <button
              ?disabled=${!active}
              @click=${() => void this.live.toggleMic()}
            >
              ${this.live.isRecording ? 'Mute Mic' : 'Unmute Mic'}
            </button>
            <button ?disabled=${!active} @click=${() => this.live.terminate()}>
              End Session
            </button>
          </div>
          <div
            class="transcript"
            role="log"
            aria-live="polite"
            aria-relevant="additions text"
            aria-label="Conversation transcript"
            tabindex="0"
          >
            ${this.live.transcript.map(
              (item) => html`
                <div class="turn ${item.type}">
                  <div class="turn-speaker">${getSpeakerLabel(item.type)}</div>
                  <div class="turn-text">${item.text}</div>
                </div>
              `,
            )}
          </div>
          <form class="row" @submit=${(e: SubmitEvent) => this.handlePrompt(e)}>
            <input
              aria-label="Operations prompt"
              placeholder="e.g. Mark payments-db degraded and inspect topology"
            />
            <button type="submit" ?disabled=${!active}>Send</button>
          </form>
        </section>
        </div>
      </main>
    `;
  }
}

if (!customElements.get('ops-watchtower-app')) {
  customElements.define('ops-watchtower-app', OpsWatchtowerApp);
}
