// #48: the new thread is a conversation with no messages yet. These tests hold
// the three things the owner's complaint rested on: the composer sits in the
// thread view's own bottom row before and after the first send, the fresh room
// asks its one question in one line, and the send lands as a pending bubble in
// the transcript the thread will draw — entering once, never replayed.
import { mockApi, sleep, sockets } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';

installDOM();

// The DOM harness has no sessionStorage; HomeView takes a parked key
// sign-in result once on mount, so the test gets a Map-backed one.
const sessionStore = new Map();
globalThis.sessionStorage = {
  getItem: (k) => (sessionStore.has(k) ? sessionStore.get(k) : null),
  setItem: (k, v) => { sessionStore.set(k, String(v)); },
  removeItem: (k) => { sessionStore.delete(k); },
  clear: () => sessionStore.clear(),
};

class FakeObserver {
  constructor() { this.targets = new Set(); }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
}
globalThis.ResizeObserver = FakeObserver;
globalThis.IntersectionObserver = FakeObserver;
globalThis.CSS = { highlights: undefined };

// Transcript draws Markdown, which wants a DOM-aware sanitizer.
const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, emit } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { HomeView, ChatView } = await import('../components/chat.js');

const tick = () => new Promise((res) => setTimeout(res, 10));
const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const messageField = (host) => [...host.querySelectorAll('textarea')].find((t) => t.getAttribute('aria-label') === 'Message');
// composerSlot walks up from the message field to the row that centers and
// sizes the composer — the element the thread view and the home must share.
const composerSlot = (host) => {
  for (let n = messageField(host); n; n = n.parentNode) {
    const cls = n.getAttribute?.('class') || '';
    if (cls.includes('max-w-3xl') && cls.includes('px-2')) return n;
  }
  return null;
};
const scrollerOf = (host) => [...host.querySelectorAll('.overflow-y-auto')].find((n) => composerSlot(host) && !n.contains(composerSlot(host)));

function catalog() {
  state.providers = { status: 'ready', error: null, items: [{ id: 'p', name: 'Provider', models: [
    { id: 'chat-1', name: 'Chat One', modelType: 'chat', listed: true },
  ] }] };
  state.agents = { status: 'ready', error: null, items: [] };
  state.modelRoles = {};
  state.personas = { status: 'ready', error: null, items: [{ id: 'default', name: 'Default', icon: 'spark' }, { id: 'pm', name: 'PM', icon: 'clipboard' }] };
  state.convs = { status: 'ready', error: null, items: [], total: 0, hasMore: false, more: false };
  state.prefs = {};
}

// threadRoom is a room as the thread view reads it: a loaded record, an empty
// history that finished loading, and no live turn.
function threadRoom(id) {
  const r = chat.room(id);
  Object.assign(r, {
    info: { id, title: 'Thread', runtime: 'harness' }, infoStatus: 'ready',
    hist: { status: 'ready', error: null, start: 0, total: 0, more: false }, messages: [],
  });
  return r;
}

let ws;

before(() => {
  mockApi();
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.mintingRoom = null;
  ws.sent.length = 0;
  state.toasts = [];
  state.newProjectId = '';
  state.personas = { status: 'ready', error: null, items: [] };
  catalog();
  chat.navigate('#/');
});

test('the new thread mounts its composer in the thread view’s own bottom row', async () => {
  const home = mount(html`<${HomeView} />`);
  const thread = mount(html`<${ChatView} id=${'c_row'} />`);
  try {
    const homeSlot = composerSlot(home);
    threadRoom('c_row');
    await tick();
    const roomSlot = composerSlot(thread);
    assert.ok(homeSlot, 'the home has no composer row');
    assert.ok(roomSlot, 'the thread has no composer row');
    assert.equal(homeSlot.getAttribute('class'), roomSlot.getAttribute('class'), 'the two rows do not share their classes');
    assert.equal(homeSlot.getAttribute('class'), 'mx-auto w-full max-w-3xl px-2 sm:px-4');
    // Outside the scroller, so the empty state can scroll away above it and
    // the row never moves when the transcript replaces that state.
    assert.equal(scrollerOf(home).contains(homeSlot), false, 'the composer sits inside the scrolling empty state');
  } finally { unmount(home); unmount(thread); }
});

test('a fresh composer asks one question in one line, without the persona picker', async () => {
  const home = mount(html`<${HomeView} />`);
  try {
    const ta = messageField(home);
    assert.equal(ta.getAttribute('placeholder'), 'What should we work on?');
    assert.equal(ta.getAttribute('rows'), '1');
    // PersonaChips in the empty state already carries the choice.
    assert.equal(home.querySelector('[aria-label^="Persona:"]'), null, 'the fresh composer still draws the persona picker');
    const groups = [...home.querySelectorAll('[role=radiogroup]')].map((g) => g.getAttribute('aria-label'));
    assert.ok(groups.includes('Thread type'), 'the empty state lost its mode choice');
    const typeGroup = [...home.querySelectorAll('[role=radiogroup]')].find((g) => g.getAttribute('aria-label') === 'Thread type');
    const pills = [...typeGroup.querySelectorAll('button')].map((b) => b.textContent);
    assert.deepEqual(pills, ['Agent', 'Image', 'Video', 'Speech', 'Music'], 'the studio tabs lost their order or the Music tab');
  } finally { unmount(home); }

  const id = 'c_room';
  const thread = mount(html`<${ChatView} id=${id} />`);
  try {
    threadRoom(id);
    await tick();
    const ta = messageField(thread);
    assert.equal(ta.getAttribute('placeholder'), 'Reply…');
    // The persona choice moved into the thread-settings chip's popover.
    const chip = [...thread.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') || '').startsWith('Thread settings'));
    assert.ok(chip, 'a thread lost its thread-settings chip');
    chip.click();
    await tick();
    const dialog = thread.querySelector('[role="dialog"]');
    assert.ok(dialog?.querySelector('[role="listbox"][aria-label="Persona"]'), 'the chip lost the persona section');
  } finally { unmount(thread); }
});

test('a pending send draws the transcript in place of the empty state, and the bubble enters', async () => {
  const home = chat.freshRoom();
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'chat-1' };
  assert.equal(chat.submit(home, 'hello thread'), true, 'the fresh send was refused');
  const host = mount(html`<${HomeView} />`);
  try {
    assert.equal(host.querySelector('[data-home-empty]'), null, 'the empty state stayed under the pending send');
    const bubbles = [...host.querySelectorAll('.msg-enter')];
    assert.equal(bubbles.length, 1, 'the pending bubble did not enter');
    assert.ok(bubbles[0].textContent.includes('hello thread'), 'the entering bubble is not the pending one');
    assert.ok(host.textContent.includes('Starting thread…') === false, 'the removed spinner line is still drawn');
    assert.ok(host.textContent.includes('Sending'), 'the transcript lost its status line');
  } finally { unmount(host); }
});

test('the live bubble that replaces it does not enter again', async () => {
  const home = chat.freshRoom();
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'chat-1' };
  chat.submit(home, 'hello thread');
  const host = mount(html`<${HomeView} />`);
  try {
    assert.equal(host.querySelectorAll('.msg-enter').length, 1);
    // What turn.opened leaves behind: the pending send becomes the live turn's
    // bubble, drawn in the same place, for the thread view to inherit.
    home.pendingOpen = null;
    home.live = {
      turnId: 't1', requestId: 'r1', conversationId: 'c_new', kind: 'send', lastSeq: 0,
      segments: [], phase: null, usage: null, startedAt: Date.now(), terminal: null, n: 0,
      userText: 'hello thread', userRefs: null, userFiles: null, userAnnotations: null, userRecording: null,
    };
    emit();
    await sleep(30);
    assert.ok(host.textContent.includes('hello thread'), 'the sent text left the transcript');
    assert.equal(host.querySelectorAll('.msg-enter').length, 0, 'the live bubble replayed the entrance');
    assert.equal(host.querySelector('[data-home-empty]'), null);
  } finally { unmount(host); }
});

test('the frame between the mint and the address change draws the new room, never the empty state', async () => {
  const host = mount(html`<${HomeView} />`);
  try {
    assert.ok(host.querySelector('[data-home-empty]'), 'the home did not start on its empty state');
    // What chat.js holds between turn.opened and the address change: the fresh
    // room is replaced by a blank one, and the room the turn created is named.
    const moved = chat.room('c_minted');
    Object.assign(moved, {
      hist: { status: 'ready', error: null, start: 0, total: 0, more: false }, messages: [], infoStatus: 'loading',
      live: {
        turnId: 't1', requestId: 'r1', conversationId: 'c_minted', kind: 'send', lastSeq: 0,
        segments: [], phase: null, usage: null, startedAt: Date.now(), terminal: null, n: 0,
        userText: 'hello minted', userRefs: null, userFiles: null, userAnnotations: null, userRecording: null,
      },
    });
    state.mintingRoom = moved;
    emit();
    await sleep(30);
    assert.equal(host.querySelector('[data-home-empty]'), null, 'the empty state flashed after the mint');
    assert.ok(host.textContent.includes('hello minted'), 'the minted room\'s transcript was not drawn');
  } finally { state.mintingRoom = null; unmount(host); }
});

test('the home transcript fades in, and reduced motion stops both new animations', async () => {
  const home = chat.freshRoom();
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'chat-1' };
  chat.submit(home, 'hello thread');
  const host = mount(html`<${HomeView} />`);
  try {
    assert.equal(host.querySelectorAll('.fade-in').length, 1, 'the home transcript container does not fade in');
  } finally { unmount(host); }

  const css = fs.readFileSync(new URL('../styles/app.css', import.meta.url), 'utf8');
  assert.match(css, /@keyframes msg-enter \{/, 'the entering-bubble keyframes are missing');
  assert.match(css, /\.msg-enter \{ animation: msg-enter 220ms/, 'the entering bubble is not animated');
  assert.match(css, /@keyframes fade-in \{/, 'the fade keyframes are missing');
  const reduced = [...css.matchAll(/@media \(prefers-reduced-motion: reduce\) \{([\s\S]*?)\n\}/g)].map((m) => m[1]).join('\n');
  assert.match(reduced, /\.msg-enter/, 'reduced motion still animates the entering bubble');
  assert.match(reduced, /\.fade-in/, 'reduced motion still animates the fade');
});
