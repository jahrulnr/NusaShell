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
const { Sidebar } = await import('../components/sidebar.js');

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
  r.hist = { items: [], more: false };
  r.info = { runtime: 'harness', lifecycle: 'running' };
  r.live = { turnId: 't_live', segments: [], phase: { phase: 'offline', at: Date.now() }, startedAt: Date.now() };
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    assert.match(host.textContent, /Waiting for internet connection…/);
    assert.ok(host.querySelector('.orb'), 'the waiting line lost its live orb');
  } finally { unmount(host); }
});

// A turn that failed after it started answering leaves a real but incomplete
// answer in history: the card names that instead of offering an empty retry.
// On a provider room Continue resumes the turn; on an agent room rerunning
// could repeat side effects, so the card offers nothing but Dismiss.
const answeredRoom = (runtime) => failedRoom({
  messages: [
    { id: 'u1', role: 'user', content: 'work' },
    { id: 'a1', role: 'assistant', content: 'half an answer' },
  ],
  info: { runtime, lifecycle: 'failed', failure: { status: 502, code: 'upstream_error', message: 'stream broke', at: '2026-12-07T02:00:00Z', afterText: true } },
});

test('a failure after the answer started offers Continue on a provider room', () => {
  const r = chat.room('c_failed');
  Object.assign(r, answeredRoom('harness'));
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    assert.match(host.textContent, /Turn failed after it started answering/);
    assert.match(host.textContent, /The answer above is incomplete\./);
    assert.equal(button(host, 'Retry'), undefined, 'an answered prompt must not offer Retry');
    const continueBtn = button(host, 'Continue');
    assert.ok(continueBtn, 'the incomplete answer did not offer Continue');
    continueBtn.click();
    const resume = ws.sent.findLast((c) => c.type === 'turn.resume');
    assert.ok(resume, 'Continue did not send turn.resume');
    assert.equal(resume.conversationId, 'c_failed');
  } finally { unmount(host); }
});

test('a failure after the answer started offers no Continue on an agent room', () => {
  const r = chat.room('c_failed');
  Object.assign(r, answeredRoom('agent'));
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    assert.match(host.textContent, /Turn failed after it started answering/);
    assert.match(host.textContent, /The answer above is incomplete\./);
    assert.equal(button(host, 'Continue'), undefined, 'an agent room must not offer Continue — a rerun can repeat side effects');
    assert.equal(button(host, 'Retry'), undefined);
    assert.ok(button(host, 'Dismiss'), 'the card lost its Dismiss');
  } finally { unmount(host); }
});

// An agent room whose last turn failed after it wrote text: the honesty card
// is the card — it names the class, says the answer above is incomplete, and
// offers no Retry, because rerunning an agent turn can repeat side effects.
const agentAfterText = (infoOver = {}, roomOver = {}) => failedRoom({
  messages: [
    { id: 'u1', role: 'user', content: 'work' },
    { id: 'a1', role: 'assistant', content: 'half an answer' },
  ],
  info: {
    runtime: 'agent', lifecycle: 'failed', agentClass: 'quota_exhausted', retry: 'none',
    failure: { status: 402, code: 'quota', message: 'quota used up', at: '2026-12-07T02:00:00Z', afterText: true },
    ...infoOver,
  },
  ...roomOver,
});

test('a stored failed-after-text agent turn renders the honesty card as incomplete', () => {
  const r = chat.room('c_failed');
  Object.assign(r, agentAfterText());
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    const alert = host.querySelector('[role="alert"]');
    assert.ok(alert, 'the failed-after-text agent room drew no card');
    assert.match(alert.textContent, /Agent quota used up/);
    assert.match(alert.textContent, /answer above is incomplete/);
    assert.equal(button(host, 'Retry'), undefined, 'an incomplete agent answer must not offer Retry');
    assert.equal(button(host, 'Continue'), undefined);
    assert.ok(button(host, 'Dismiss'), 'the card lost its Dismiss');
  } finally { unmount(host); }
});

test('a live turn.failed frame with afterText renders the same honesty card', () => {
  const r = chat.room('c_failed');
  Object.assign(r, agentAfterText(
    // The live frame is the only carrier: the stored info has no quartet.
    { agentClass: undefined, failure: undefined },
    { failed: { status: 402, agentClass: 'quota_exhausted', retry: 'none', afterText: true, message: 'quota used up' } },
  ));
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    const alert = host.querySelector('[role="alert"]');
    assert.ok(alert, 'the live failed-after-text frame drew no card');
    assert.match(alert.textContent, /Agent quota used up/);
    assert.match(alert.textContent, /answer above is incomplete/);
    assert.equal(button(host, 'Retry'), undefined);
  } finally { unmount(host); }
});

// The thread list marks a room whose last turn failed until the next turn
// runs: a bad dot in the orb slot and a bad-toned status line.
test('a failed thread row shows the bad dot and bad-toned status', async () => {
  state.route = { view: 'home' };
  state.projects = { items: [], status: 'ready', error: null };
  state.deleting = [];
  state.writing = {};
  state.projectThreads = {};
  state.boss = undefined;
  state.convs = {
    status: 'ready', error: null, total: 2, hasMore: false, more: false,
    items: [
      { id: 'c_bad', title: 'Quota room', updatedAt: new Date().toISOString(), lifecycle: 'failed', runtime: 'agent', agentClass: 'quota_exhausted', bindingStatus: 'ok', messageCount: 4 },
      { id: 'c_ok', title: 'Quiet room', updatedAt: new Date().toISOString(), lifecycle: 'idle', runtime: 'harness', bindingStatus: 'ok', messageCount: 4 },
    ],
  };
  const host = mount(html`<${Sidebar} />`);
  try {
    await new Promise((r) => setTimeout(r, 20));
    const bad = host.querySelector('[data-thread-row="c_bad"]');
    assert.ok(bad, 'the failed row is missing');
    const dot = bad.querySelector('.bg-bad.rounded-full');
    assert.ok(dot, 'the failed row lost its bad dot');
    assert.equal(dot.getAttribute('title'), 'Last turn failed');
    const status = [...bad.querySelectorAll('span.truncate')].find((s) => s.textContent.includes('failed'));
    assert.ok(status, 'the failed row shows no status');
    assert.ok(status.classList.contains('text-bad'), 'the failed status is not bad-toned');
    const ok = host.querySelector('[data-thread-row="c_ok"]');
    assert.ok(ok, 'the idle row is missing');
    assert.equal(ok.querySelector('.bg-bad.rounded-full'), null, 'the idle row drew a failure dot');
  } finally { unmount(host); }
});

// An agent quota failure dismissed once stays gone: no second card underneath,
// and none while the next message is running.
test('one Dismiss closes an agent failure, and a running turn draws no card', () => {
  const r = chat.room('c_failed');
  Object.assign(r, failedRoom({
    failed: { status: 429, code: 'upstream_error', message: 'quota', agentClass: 'quota_exhausted', retry: 'none' },
    info: {
      runtime: 'agent', lifecycle: 'failed', agentClass: 'quota_exhausted', retry: 'none', agentMessage: 'usage limit',
      failure: { status: 429, code: 'upstream_error', message: 'quota', at: '2026-12-07T02:00:00Z' },
    },
  }));
  const scroller = { current: doc.createElement('div') };
  const host = mount(html`<${Transcript} room=${r} scroller=${scroller} />`);
  try {
    assert.match(host.textContent, /Agent quota used up/);
    button(host, 'Dismiss').click();
    render(html`<${Transcript} room=${r} scroller=${scroller} />`, host);
    assert.equal(host.querySelector('[role="alert"]'), null, 'a second card took the dismissed one\'s place');

    r.failureDismissed = null;
    r.pendingOpen = { requestId: 'q_1', text: 'lanjut', kind: 'send' };
    render(html`<${Transcript} room=${r} scroller=${scroller} />`, host);
    assert.equal(host.querySelector('[role="alert"]'), null, 'the previous failure showed over a running turn');
  } finally { unmount(host); }
});
