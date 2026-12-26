import { sleep } from './env.mjs';
// A chat turn the assistant chose not to answer draws "No reply sent" from
// the message's noReply field — never from the reserved word in the text.
import { doc, installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
class FakeIntersectionObserver {
  static instances = [];
  constructor(call, options) {
    this.call = call;
    this.options = options;
    this.targets = new Set();
  }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
  fire(target, isIntersecting) { this.call([{ target, isIntersecting }]); }
}
globalThis.IntersectionObserver = FakeIntersectionObserver;

const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
class FakeResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver = FakeResizeObserver;
globalThis.CSS = { highlights: undefined };

const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');

const tick = () => sleep(10);
const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const copies = (host) => [...host.querySelectorAll('button')].filter((b) => b.getAttribute('aria-label') === 'Copy response');
const ratings = (host) => [...host.querySelectorAll('button')].filter((b) => {
  const label = b.getAttribute('aria-label') || '';
  return label === 'Good answer' || label === 'Bad answer';
});
const markers = (host) => host.querySelectorAll('[data-no-reply]');

const toolCall = (id) => ({
  id, name: 'exec', input: '{}', output: 'ok', status: 'completed',
});

function roomWith(id, messages, live = null) {
  const r = chat.room(id);
  Object.assign(r, {
    messages,
    info: { runtime: 'harness' },
    infoStatus: 'ready',
    queue: [],
    hist: { items: [], more: false },
    live,
    sel: r.sel || { workspace: '' },
  });
  return r;
}

beforeEach(() => {
  state.rooms = {};
  state.deleting = [];
});

test('a noReply turn with work shows the marker, not the word, and offers no copy or rating', async () => {
  const r = roomWith('c_nr_work', [
    { id: 'u0', role: 'user', content: '👍' },
    {
      id: 'm0', role: 'assistant', content: 'NO_REPLY', noReply: true,
      toolCalls: [toolCall('t0')],
      parts: [
        { kind: 'reasoning', text: 'nothing to add' },
        { kind: 'tool_call', toolCallId: 't0' },
        { kind: 'text', text: 'NO_REPLY' },
      ],
    },
  ]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    assert.equal(markers(host).length, 1);
    assert.match(host.textContent, /No reply sent/);
    assert.equal(host.textContent.includes('NO_REPLY'), false);
    assert.match(host.textContent, /Used 1 tool/);
    assert.equal(copies(host).length, 0);
    assert.equal(ratings(host).length, 0);
  } finally { unmount(host); }
});

test('earlier spoken text stays visible and the silent close still offers no copy', async () => {
  const r = roomWith('c_nr_check', [
    { id: 'u0', role: 'user', content: 'status?' },
    {
      id: 'm0', role: 'assistant', content: 'Checking.\n\nNO_REPLY', noReply: true,
      toolCalls: [toolCall('t0')],
      parts: [
        { kind: 'text', text: 'Checking.' },
        { kind: 'tool_call', toolCallId: 't0' },
        { kind: 'text', text: 'NO_REPLY' },
      ],
    },
  ]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    assert.match(host.textContent, /Checking\./);
    assert.equal(markers(host).length, 1);
    assert.equal(host.textContent.includes('NO_REPLY'), false);
    assert.equal(copies(host).length, 0);
  } finally { unmount(host); }
});

test('content-only no_reply with the field draws the marker', async () => {
  const r = roomWith('c_nr_plain', [
    { id: 'u0', role: 'user', content: 'ok' },
    { id: 'm0', role: 'assistant', content: 'no_reply', noReply: true },
  ]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    assert.equal(markers(host).length, 1);
    assert.match(host.textContent, /No reply sent/);
    assert.equal(/\bno_reply\b/i.test(host.textContent.replace(/No reply sent/g, '')), false);
  } finally { unmount(host); }
});

test('HEARTBEAT_OK with noReply draws No reply sent, not All clear', async () => {
  const r = roomWith('c_nr_hbword', [
    { id: 'u0', role: 'user', content: 'ping' },
    { id: 'm0', role: 'assistant', content: 'HEARTBEAT_OK', noReply: true },
  ]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    assert.match(host.textContent, /No reply sent/);
    assert.equal(host.textContent.includes('All clear'), false);
    assert.equal(host.querySelector('[data-quiet-reply]'), null);
  } finally { unmount(host); }
});

test('NO_REPLY without the field stays ordinary text with Copy response', async () => {
  const r = roomWith('c_nr_web', [
    { id: 'u0', role: 'user', content: 'say the word' },
    { id: 'm0', role: 'assistant', content: 'NO_REPLY' },
  ]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    assert.equal(markers(host).length, 0);
    assert.match(host.textContent, /NO_REPLY/);
    assert.equal(copies(host).length, 1);
  } finally { unmount(host); }
});

test('noReply with a media part hides the word and draws the file', async () => {
  const att = { uri: 'file:///tmp/note.txt', mediaType: 'text/plain', name: 'note.txt' };
  const r = roomWith('c_nr_media', [
    { id: 'u0', role: 'user', content: 'send the file' },
    {
      id: 'm0', role: 'assistant', content: 'NO_REPLY', noReply: true,
      parts: [
        { kind: 'media', text: JSON.stringify(att) },
        { kind: 'text', text: 'NO_REPLY' },
      ],
    },
  ]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    assert.equal(markers(host).length, 0);
    assert.equal(host.textContent.includes('NO_REPLY'), false);
    assert.match(host.textContent, /note\.txt/);
  } finally { unmount(host); }
});

test('a heartbeat followed by a noReply message folds into the heartbeat row', async () => {
  const beat = { key: 'heartbeat', source: 'heartbeat', severity: 'routine', title: 'Scheduled heartbeat check' };
  const r = roomWith('c_nr_fold', [
    { id: 'e1', role: 'user', userType: 'event', event: beat, content: 'snapshot', createdAt: '2026-12-26T09:00:00Z' },
    { id: 'a1', role: 'assistant', content: 'NO_REPLY', noReply: true },
  ]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    assert.ok(host.querySelector('[data-heartbeat-fold]'), 'the silent heartbeat did not fold');
    assert.equal(host.textContent.includes('NO_REPLY'), false);
  } finally { unmount(host); }
});

test('live work then history with noReply draws the marker once', async () => {
  const r = roomWith('c_nr_live', [
    { id: 'u0', role: 'user', content: '👍' },
  ], {
    turnId: 't_nr',
    kind: 'send',
    terminal: { type: 'turn.completed' },
    segments: [
      { id: 's0', kind: 'reasoning', text: 'thinking' },
      { id: 's1', kind: 'tool', callId: 't0', name: 'exec', input: '{}', output: 'ok', status: 'success' },
    ],
  });
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    r.messages = [
      { id: 'u0', role: 'user', content: '👍' },
      {
        id: 'm0', role: 'assistant', content: 'NO_REPLY', noReply: true,
        toolCalls: [toolCall('t0')],
        parts: [
          { kind: 'reasoning', text: 'thinking' },
          { kind: 'tool_call', toolCallId: 't0' },
          { kind: 'text', text: 'NO_REPLY' },
        ],
      },
    ];
    r.live = null;
    render(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`, host);
    await tick();
    assert.equal(markers(host).length, 1);
    assert.equal((host.textContent.match(/No reply sent/g) || []).length, 1);
    assert.equal(host.textContent.includes('NO_REPLY'), false);
    const used = (host.textContent.match(/Used 1 tool/g) || []).length;
    assert.equal(used, 1, 'the tool work was drawn twice');
  } finally { unmount(host); }
});

test('an older answered turn keeps its own Copy response above a silent one', async () => {
  const r = roomWith('c_nr_older', [
    { id: 'u0', role: 'user', content: 'hello' },
    { id: 'm0', role: 'assistant', content: 'Hi there.' },
    { id: 'u1', role: 'user', content: '👍' },
    { id: 'm1', role: 'assistant', content: 'NO_REPLY', noReply: true },
  ]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    assert.equal(copies(host).length, 1);
    assert.equal(markers(host).length, 1);
    assert.match(host.textContent, /Hi there\./);
  } finally { unmount(host); }
});
