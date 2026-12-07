import { mockApi, sockets } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');

let ws;
const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const button = (root, text) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);
const failedRoom = (over = {}) => ({
  id: 'c_failed',
  messages: [{ id: 'u1', role: 'user', content: 'answer this' }],
  info: { runtime: 'harness', lifecycle: 'failed', failure: { status: 503, code: 'offline', message: 'no internet connection', at: '2026-12-07T02:00:00Z' } },
  queue: [],
  hist: { items: [], more: false },
  ...over,
});

before(() => {
  mockApi();
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  ws.sent.length = 0;
  chat.navigate('#/');
});

test('a reloaded failed lifecycle renders the stored failure with Retry, and Retry resumes', () => {
  const r = chat.room('c_failed');
  Object.assign(r, failedRoom());
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    assert.match(host.textContent, /No internet connection/);
    assert.match(host.textContent, /no internet connection/);
    const retry = button(host, 'Retry');
    assert.ok(retry, 'the unanswered prompt did not offer Retry');
    retry.click();
    const resume = ws.sent.findLast((c) => c.type === 'turn.resume');
    assert.ok(resume, 'Retry did not send turn.resume');
    assert.equal(resume.conversationId, 'c_failed');
  } finally { unmount(host); }
});


test('dismissing a persisted failure keeps the reloaded card hidden', () => {
  const r = chat.room('c_failed');
  Object.assign(r, failedRoom());
  const scroller = { current: doc.createElement('div') };
  const host = mount(html`<${Transcript} room=${r} scroller=${scroller} />`);
  try {
    assert.ok(button(host, 'Retry'), 'the reloaded failure did not render');
    button(host, 'Dismiss').click();
    assert.equal(r.failed, null, 'the exact old regression state');
    render(html`<${Transcript} room=${r} scroller=${scroller} />`, host);
    assert.equal(host.querySelector('[role="alert"]'), null, 'the persisted fallback drew the dismissed failure again');

    r.info = { ...r.info, failure: { ...r.info.failure, at: '2026-12-07T02:01:00Z' } };
    render(html`<${Transcript} room=${r} scroller=${scroller} />`, host);
    assert.ok(host.querySelector('[role="alert"]'), 'a new failure occurrence did not show again');
  } finally { unmount(host); }
});

test('a newly opened turn clears the dismissal marker', () => {
  const r = chat.room('c_failed');
  Object.assign(r, failedRoom({ failureDismissed: '2026-12-07T02:00:00Z' }));
  ws.serve({ type: 'conversation.activity', conversationId: 'c_failed', turnId: 't_new', payload: { state: 'opened', kind: 'send' } });
  assert.equal(r.failureDismissed, null);
});

test('the stored failure card stays hidden while the room is busy', () => {
  const r = chat.room('c_failed');
  Object.assign(r, failedRoom({ live: { turnId: 't_live', segments: [] } }));
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    assert.equal(host.textContent.includes('No internet connection'), false, 'a busy room drew a stale failure card');
  } finally { unmount(host); }
});

test('an agent honesty card wins over the stored failure card', () => {
  const r = chat.room('c_failed');
  Object.assign(r, failedRoom({
    info: {
      runtime: 'agent', lifecycle: 'failed', agentClass: 'unknown', retry: 'none', agentMessage: 'agent exploded',
      failure: { status: 500, code: 'internal', message: 'provider failed', at: '2026-12-07T02:00:00Z' },
    },
  }));
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    assert.match(host.textContent, /agent exploded/);
    assert.equal(host.textContent.includes('provider failed'), false, 'the generic failure drew beside the honesty card');
  } finally { unmount(host); }
});

test('the offline phase uses its waiting sentence and amber orb', () => {
  const r = chat.room('c_live');
  r.id = 'c_live';
  r.messages = [];
  r.queue = [];
  r.hist = { items: [], more: false };
  r.info = { runtime: 'harness', lifecycle: 'running' };
  r.live = { turnId: 't_live', segments: [], phase: { phase: 'offline', at: Date.now() }, startedAt: Date.now() };
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    assert.match(host.textContent, /Waiting for internet connection…/);
    assert.ok(host.querySelector('.orb'), 'the waiting line lost its live orb');
  } finally { unmount(host); }
});
