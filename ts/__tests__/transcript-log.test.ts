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

import { describe, expect, it } from 'vitest';
import {
  DEFAULT_SPEAKER_LABELS,
  getSpeakerLabel,
  syncRollingCaptions,
  syncTranscriptLog,
  type RollingCaptionRow,
  type TranscriptItem,
} from '../index.js';

describe('getSpeakerLabel', () => {
  it('maps user, assistant, and tool roles to visible default labels', () => {
    expect(DEFAULT_SPEAKER_LABELS).toEqual({
      user: 'You',
      assistant: 'Assistant',
      tool: 'Tool',
    });
    expect(getSpeakerLabel('user')).toBe('You');
    expect(getSpeakerLabel('assistant')).toBe('Assistant');
    expect(getSpeakerLabel('tool')).toBe('Tool');
  });

  it('supports optional per-role label overrides while ignoring blank values', () => {
    expect(getSpeakerLabel('assistant', { assistant: 'Coach' })).toBe('Coach');
    expect(getSpeakerLabel('user', { user: '  ' })).toBe('You');
    expect(getSpeakerLabel('tool', { assistant: 'Copilot' })).toBe('Tool');
  });
});

describe('syncTranscriptLog', () => {
  it('configures accessible log attributes without aria-atomic', () => {
    const container = document.createElement('div');
    container.setAttribute('aria-atomic', 'true');

    syncTranscriptLog(container, []);

    expect(container.getAttribute('role')).toBe('log');
    expect(container.getAttribute('aria-live')).toBe('polite');
    expect(container.getAttribute('aria-relevant')).toBe('additions text');
    expect(container.getAttribute('aria-label')).toBe(
      'Conversation transcript',
    );
    expect(container.getAttribute('tabindex')).toBe('0');
    expect(container.hasAttribute('aria-atomic')).toBe(false);
  });

  it('appends new turns without replacing existing sibling DOM nodes', () => {
    const container = document.createElement('div');
    const firstTurn: TranscriptItem = { type: 'user', text: 'List the files.' };

    syncTranscriptLog(container, [firstTurn]);
    expect(container.children).toHaveLength(1);
    const firstNode = container.children[0] as HTMLElement;
    expect(firstNode.querySelector('.turn-speaker')?.textContent).toBe('You');
    expect(firstNode.querySelector('.turn-text')?.textContent).toBe(
      'List the files.',
    );

    const secondTurn: TranscriptItem = {
      type: 'tool',
      text: 'list_directory: 18 files',
    };
    const thirdTurn: TranscriptItem = {
      type: 'assistant',
      text: 'I found 18 files in the root directory.',
    };

    syncTranscriptLog(container, [firstTurn, secondTurn, thirdTurn]);
    expect(container.children).toHaveLength(3);
    expect(container.children[0]).toBe(firstNode);
    expect(
      container.children[1].querySelector('.turn-speaker')?.textContent,
    ).toBe('Tool');
    expect(
      container.children[2].querySelector('.turn-speaker')?.textContent,
    ).toBe('Assistant');
  });

  it('updates streaming partial turns in place without detaching nodes', () => {
    const container = document.createElement('div');

    syncTranscriptLog(container, [
      { type: 'user', text: 'Hello' },
      { type: 'assistant', text: 'Hi', isPartial: true },
    ]);

    const userNode = container.children[0] as HTMLElement;
    const assistantNode = container.children[1] as HTMLElement;
    const assistantTextEl = assistantNode.querySelector('.turn-text');
    expect(assistantNode.dataset.partial).toBe('true');
    expect(assistantTextEl?.textContent).toBe('Hi');

    syncTranscriptLog(container, [
      { type: 'user', text: 'Hello' },
      { type: 'assistant', text: 'Hi there!', isPartial: false },
    ]);

    expect(container.children).toHaveLength(2);
    expect(container.children[0]).toBe(userNode);
    expect(container.children[1]).toBe(assistantNode);
    expect(assistantNode.querySelector('.turn-text')).toBe(assistantTextEl);
    expect(assistantTextEl?.textContent).toBe('Hi there!');
    expect(assistantNode.dataset.partial).toBeUndefined();
  });

  it('renders interimText for full-duplex partial turns and clears on finalize', () => {
    const container = document.createElement('div');

    syncTranscriptLog(container, [
      {
        type: 'assistant',
        text: 'Working on',
        interimText: 'that now',
        isPartial: true,
      },
    ]);

    const turnNode = container.children[0] as HTMLElement;
    expect(turnNode.querySelector('.turn-text')?.textContent).toBe(
      'Working on that now',
    );

    syncTranscriptLog(container, [
      {
        type: 'assistant',
        text: 'Working on that now.',
        isPartial: false,
      },
    ]);

    expect(container.children[0]).toBe(turnNode);
    expect(turnNode.querySelector('.turn-text')?.textContent).toBe(
      'Working on that now.',
    );
  });

  it('clears nodes only when the transcript resets', () => {
    const container = document.createElement('div');

    syncTranscriptLog(container, [
      { type: 'user', text: 'First session' },
      { type: 'assistant', text: 'Reply' },
    ]);
    expect(container.children).toHaveLength(2);

    syncTranscriptLog(container, []);
    expect(container.children).toHaveLength(0);

    syncTranscriptLog(container, [{ type: 'user', text: 'Second session' }]);
    expect(container.children).toHaveLength(1);
    expect(container.children[0].querySelector('.turn-text')?.textContent).toBe(
      'Second session',
    );
  });

  it('supports custom renderItem builders, custom labels, and focusable=false', () => {
    const container = document.createElement('div');

    syncTranscriptLog(
      container,
      [{ type: 'assistant', text: 'Hola', isPartial: true }],
      {
        focusable: false,
        labels: { assistant: 'Coach' },
        renderItem: (item, ctx) => {
          const article = document.createElement('article');
          article.className = `custom-${item.type}`;
          const header = document.createElement('header');
          header.textContent = ctx.speakerLabel;
          const body = document.createElement('p');
          body.textContent = ctx.text;
          article.append(header, body);
          return { element: article, textElement: body };
        },
      },
    );

    expect(container.hasAttribute('tabindex')).toBe(false);
    const article = container.children[0] as HTMLElement;
    expect(article.tagName).toBe('ARTICLE');
    expect(article.querySelector('header')?.textContent).toBe('Coach');
    expect(article.querySelector('p')?.textContent).toBe('Hola');

    syncTranscriptLog(
      container,
      [{ type: 'assistant', text: 'Hola, como estas?', isPartial: false }],
      {
        focusable: false,
        labels: { assistant: 'Coach' },
      },
    );
    expect(container.children[0]).toBe(article);
    expect(article.querySelector('p')?.textContent).toBe('Hola, como estas?');
  });

  it('syncRollingCaptions updates keyed caption rows and interim spans in place without replaceChildren churn', () => {
    const container = document.createElement('div');
    document.body.appendChild(container);

    const rows1: RollingCaptionRow[] = [
      { id: 1, source: 'user', text: 'Check', interim: 'status' },
      { id: 2, source: 'model', text: 'All systems nominal.', interim: '' },
    ];
    syncRollingCaptions(container, rows1, {
      labels: { user: 'You', assistant: 'Gemini' },
    });

    expect(container.getAttribute('role')).toBe('log');
    expect(container.getAttribute('aria-live')).toBe('polite');
    expect(container.getAttribute('aria-relevant')).toBe('additions text');
    expect(container.children).toHaveLength(2);

    const firstRowEl = container.children[0] as HTMLElement;
    const secondRowEl = container.children[1] as HTMLElement;
    expect(firstRowEl.querySelector('.who')?.textContent).toBe('You');
    expect(firstRowEl.querySelector('.interim')?.textContent).toBe(' status');

    const rows2: RollingCaptionRow[] = [
      { id: 1, source: 'user', text: 'Check status', interim: '' },
      { id: 2, source: 'model', text: 'All systems nominal.', interim: '' },
      { id: 3, source: 'user', text: '', interim: 'Thanks' },
    ];
    syncRollingCaptions(container, rows2, {
      labels: { user: 'You', assistant: 'Gemini' },
    });

    expect(container.children).toHaveLength(3);
    expect(container.children[0]).toBe(firstRowEl);
    expect(container.children[1]).toBe(secondRowEl);
    expect(firstRowEl.querySelector('.interim')).toBeNull();
    expect(firstRowEl.textContent).toContain('Check status');
    expect(container.children[2].querySelector('.interim')?.textContent).toBe(
      'Thanks',
    );

    syncRollingCaptions(container, rows2.slice(1), {
      labels: { user: 'You', assistant: 'Gemini' },
    });
    expect(container.children).toHaveLength(2);
    expect(container.children[0]).toBe(secondRowEl);

    container.remove();
  });
});
