// #48: the new thread is a conversation with no messages yet. These tests hold
// the three things the owner's complaint rested on: the composer sits in the
// thread view's own bottom row before and after the first send, the fresh room
// asks its one question in one line, and the send lands as a pending bubble in
// the transcript the thread will draw — entering once, never replayed.
import { mockApi, sleep, sockets } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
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

const tick = () => sleep(10);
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
const placeLine = (host) => host.querySelector('[data-place-line]');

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
  state.projects = { status: 'ready', error: null, items: [] };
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
    assert.deepEqual(pills, ['Agent', 'Studio'], 'the entry is the Agent path beside one Studio path');
    assert.equal(groups.includes('Studio task'), false, 'the task choice stays closed until Studio is entered');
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

// The fresh composer names where its first send lands — the project it was
// opened for, else its workspace — read from the same fields submit uses.
test('the fresh composer names its project, its workspace, or neither', async () => {
  state.projects = { status: 'ready', error: null, items: [{ id: 'p1', name: 'Website Redesign', folders: ['/work'] }] };
  const home = mount(html`<${HomeView} />`);
  try {
    assert.ok(placeLine(home), 'the fresh composer has no place line');
    assert.equal(placeLine(home).textContent.trim(), 'No project');
    assert.equal(home.querySelectorAll('[data-place-line]').length, 1, 'duplicate place lines');

    state.newProjectId = 'p1';
    emit();
    await tick();
    assert.equal(placeLine(home).textContent.trim(), 'Project: Website Redesign');

    // An id the catalog does not hold still says Project — never "No project".
    state.newProjectId = 'p_gone';
    emit();
    await tick();
    assert.equal(placeLine(home).textContent.trim(), 'Project: p_gone');

    state.newProjectId = '';
    emit();
    chat.freshRoom().sel.workspace = '/media/jahrulnr/storage/workspace/NusaShell';
    emit();
    await tick();
    assert.equal(placeLine(home).textContent.trim(), 'No project · /media/jahrulnr/storage/workspace/NusaShell');
    assert.equal(home.querySelectorAll('[data-place-line]').length, 1, 'duplicate place lines');
  } finally { unmount(home); }
});

test('switching the project off keeps the draft and updates the line', async () => {
  state.projects = { status: 'ready', error: null, items: [{ id: 'p1', name: 'Website Redesign' }] };
  state.newProjectId = 'p1';
  const home = mount(html`<${HomeView} />`);
  try {
    const ta = messageField(home);
    ta.value = 'draft survives';
    ta.dispatchEvent(new Ev('input', { bubbles: true }));
    await tick();
    assert.equal(placeLine(home).textContent.trim(), 'Project: Website Redesign');
    state.newProjectId = '';
    emit();
    await tick();
    assert.equal(placeLine(home).textContent.trim(), 'No project');
    assert.equal(ta.value, 'draft survives', 'the draft was cleared');
    assert.equal(home.querySelectorAll('[data-place-line]').length, 1, 'duplicate place lines');
  } finally { unmount(home); }
});

test('the place line shows in every studio mode and never on a started thread', async () => {
  state.projects = { status: 'ready', error: null, items: [{ id: 'p1', name: 'Website Redesign' }] };
  state.newProjectId = 'p1';
  const r = chat.freshRoom();
  const home = mount(html`<${HomeView} />`);
  try {
    for (const kind of ['image', 'video', 'speech', 'music']) {
      chat.setStudioMode(r, kind);
      await tick();
      assert.equal(placeLine(home)?.textContent.trim(), 'Project: Website Redesign', kind);
      assert.equal(home.querySelectorAll('[data-place-line]').length, 1, kind);
    }
    chat.setStudioMode(r, '');
    await tick();
    assert.equal(placeLine(home)?.textContent.trim(), 'Project: Website Redesign', 'agent mode');

    const id = 'c_place';
    const thread = mount(html`<${ChatView} id=${id} />`);
    try {
      threadRoom(id);
      await tick();
      assert.equal(thread.querySelector('[data-place-line]'), null, 'a started thread drew the place line');
    } finally { unmount(thread); }
  } finally { unmount(home); }
});

// mediaCatalog adds declared studio models beside the chat model, so task
// availability derives from modelType exactly as production seeds do.
function mediaCatalog() {
  catalog();
  state.providers.items[0].models.push(
    { id: 'img-1', name: 'Image One', modelType: 'image', listed: true },
    { id: 'vid-1', name: 'Video One', modelType: 'video', listed: true },
  );
}

const typePills = (host) => {
  const group = [...host.querySelectorAll('[role=radiogroup]')].find((g) => g.getAttribute('aria-label') === 'Thread type');
  return group ? [...group.querySelectorAll('button')] : [];
};
const pill = (host, label) => typePills(host).find((b) => b.textContent === label);
const taskGroup = (host) => [...host.querySelectorAll('[role=radiogroup]')].find((g) => g.getAttribute('aria-label') === 'Studio task') || null;
const taskCards = (host) => {
  const group = taskGroup(host);
  return group ? [...group.querySelectorAll('button')] : [];
};
const taskCard = (host, label) => taskCards(host).find((b) => b.textContent.includes(label));

test('the Studio entry opens on the first capable task and shows each task\'s model', async () => {
  mediaCatalog();
  const home = mount(html`<${HomeView} />`);
  try {
    pill(home, 'Studio').click();
    await tick();
    const cards = taskCards(home);
    assert.equal(cards.length, 4, 'the four creation tasks are inside Studio');
    assert.deepEqual(cards.map((b) => b.textContent.includes('Image') ? 'image' : b.textContent.includes('Video') ? 'video' : b.textContent.includes('Speech') ? 'speech' : 'music'),
      ['image', 'video', 'speech', 'music'], 'the task order is fixed');
    assert.equal(taskCard(home, 'Image').getAttribute('aria-checked'), 'true', 'the first capable task opens active');
    assert.ok(taskCard(home, 'Image').textContent.includes('Image One'), 'the card names the model that would serve it');
    assert.ok(taskCard(home, 'Video').textContent.includes('Video One'), 'the video seed is visible before switching');
    assert.ok(taskCard(home, 'Speech').textContent.includes('No model'), 'a task without a serving model says so');
    assert.ok(taskCard(home, 'Music').textContent.includes('No model'));
    assert.equal(messageField(home).getAttribute('placeholder'), 'Describe the image…', 'the composer follows the active task');
  } finally { unmount(home); }
});

test('switching tasks re-seeds the composer and the card selection follows', async () => {
  mediaCatalog();
  const home = mount(html`<${HomeView} />`);
  try {
    pill(home, 'Studio').click();
    await tick();
    taskCard(home, 'Video').click();
    await tick();
    assert.equal(taskCard(home, 'Video').getAttribute('aria-checked'), 'true');
    assert.equal(taskCard(home, 'Image').getAttribute('aria-checked'), 'false');
    assert.equal(messageField(home).getAttribute('placeholder'), 'Describe the video…');
    assert.equal(chat.freshRoom().sel.modelId, 'vid-1', 'the seed for the new task is the video model');
    const ta = messageField(home);
    ta.value = 'a short clip';
    ta.dispatchEvent(new Ev('input', { bubbles: true }));
    await tick();
    const send = [...home.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Send');
    assert.equal(send.hasAttribute('disabled'), false, 'a capable task offers its send');
  } finally { unmount(home); }
});

test('an unavailable task explains itself with a linked next step, once', async () => {
  mediaCatalog();
  const home = mount(html`<${HomeView} />`);
  try {
    pill(home, 'Studio').click();
    await tick();
    taskCard(home, 'Music').click();
    await tick();
    assert.equal(taskCard(home, 'Music').getAttribute('aria-checked'), 'true', 'an unavailable task is still a legible choice');
    const link = [...home.querySelectorAll('a')].find((a) => a.textContent.includes('Configure one in Settings'));
    assert.ok(link, 'the linked next step is missing');
    assert.equal(link.getAttribute('href'), '#/settings/models/audio', 'music points at the audio models tab');
    assert.ok(home.textContent.includes('No music model is available.'), 'the unavailable state is spelled out');
    assert.equal(home.querySelector('[data-binding-line]'), null,
      'the composer does not repeat the notice the entry already owns');
    assert.equal(messageField(home).getAttribute('placeholder'), 'Describe the music…');
    const ta = messageField(home);
    ta.value = 'a fanfare';
    ta.dispatchEvent(new Ev('input', { bubbles: true }));
    await tick();
    const send = [...home.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Send');
    assert.equal(send.hasAttribute('disabled'), true, 'a task with no model must not offer a working send');
    taskCard(home, 'Speech').click();
    await tick();
    const speechLink = [...home.querySelectorAll('a')].find((a) => a.textContent.includes('Configure one in Settings'));
    assert.equal(speechLink.getAttribute('href'), '#/settings/models/audio', 'speech shares the audio models tab');
    taskCard(home, 'Video').click();
    await tick();
    assert.equal([...home.querySelectorAll('a')].some((a) => a.textContent.includes('Configure one in Settings')), false,
      'an available task carries no setup notice');
  } finally { unmount(home); }
});

test('the Agent round trip restores the last studio task and keeps the draft text', async () => {
  mediaCatalog();
  const home = mount(html`<${HomeView} />`);
  try {
    const ta = messageField(home);
    ta.value = 'draft text survives';
    ta.dispatchEvent(new Ev('input', { bubbles: true }));
    await tick();
    pill(home, 'Studio').click();
    await tick();
    taskCard(home, 'Video').click();
    await tick();
    assert.equal(taskGroup(home) !== null, true);
    pill(home, 'Agent').click();
    await tick();
    assert.equal(taskGroup(home), null, 'the task choice closes outside Studio');
    assert.equal(messageField(home).value, 'draft text survives', 'the draft text never reset');
    pill(home, 'Studio').click();
    await tick();
    assert.equal(taskCard(home, 'Video').getAttribute('aria-checked'), 'true', 'Studio reopens on the task the room last ran');
    assert.equal(messageField(home).value, 'draft text survives', 'the draft text survives both directions');
  } finally { unmount(home); }
});

test('entering Studio explains the agent files it must clear', async () => {
  mediaCatalog();
  const r = chat.freshRoom();
  r.files.push({ key: 'f1', status: 'ready', mediaType: 'image/png', name: 'shot.png' });
  const home = mount(html`<${HomeView} />`);
  try {
    pill(home, 'Studio').click();
    await tick();
    assert.equal(r.files.length, 0, 'agent files cannot be studio references');
    assert.ok(state.toasts.some((t) => t.message === 'Files from the Agent draft were cleared.'),
      'the clearing is explained, not silent');
  } finally { unmount(home); }
});

test('with no serving models at all Studio still opens and every task is honest', async () => {
  catalog();
  const home = mount(html`<${HomeView} />`);
  try {
    pill(home, 'Studio').click();
    await tick();
    const cards = taskCards(home);
    assert.equal(cards.length, 4, 'the entry itself is never refused');
    for (const card of cards) assert.ok(card.textContent.includes('No model'), card.textContent);
    assert.ok([...home.querySelectorAll('a')].some((a) => a.textContent.includes('Configure one in Settings')),
      'the empty-catalog state still offers the next step');
  } finally { unmount(home); }
});

test('a model pick updates the active task card', async () => {
  mediaCatalog();
  state.providers.items[0].models.push({ id: 'img-2', name: 'Image Two', modelType: 'image', listed: true });
  const r = chat.freshRoom();
  const home = mount(html`<${HomeView} />`);
  try {
    pill(home, 'Studio').click();
    await tick();
    assert.ok(taskCard(home, 'Image').textContent.includes('Image One'));
    chat.setStudioModel(r, 'p', 'img-2');
    await tick();
    assert.ok(taskCard(home, 'Image').textContent.includes('Image Two'), 'the card follows the explicit pick');
    assert.ok(!taskCard(home, 'Video').textContent.includes('Image Two'), 'the pick never leaks onto another task');
  } finally { unmount(home); }
});

// #347: the header's one pane control replaces the per-pane buttons. It
// closes an open side pane and reopens it on the last tab used — browser
// when the thread never opened one, and never a tab the place stopped
// offering.
test('the header toggle opens the side pane on the last-used tab and closes it', async () => {
  const id = 'c_pane';
  const r = threadRoom(id);
  const thread = mount(html`<${ChatView} id=${id} />`);
  try {
    await tick();
    const toggle = () => [...thread.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Toggle right panel');
    assert.ok(toggle(), 'the header has no right-panel toggle');
    assert.equal(toggle().getAttribute('title'), 'Right panel');
    assert.equal(toggle().getAttribute('aria-pressed'), 'false', 'a closed pane reads unpressed');
    assert.equal(thread.querySelector('[id="thread-sidepane"]'), null, 'the side pane is open before the first click');
    toggle().click();
    await tick();
    assert.equal(r.pane, 'browser', 'with no last-used tab the toggle opens the browser');
    assert.equal(toggle().getAttribute('aria-pressed'), 'true', 'an open pane reads pressed');
    assert.ok(thread.querySelector('[id="thread-sidepane"]'), 'the side pane did not open');

    const filesTab = () => thread.querySelector('[role="tab"][aria-label="Files"]');
    assert.ok(filesTab(), 'the side pane has no Files tab');
    filesTab().click();
    await tick();
    assert.equal(r.pane, 'files');
    toggle().click();
    await tick();
    assert.equal(r.pane, null, 'the toggle did not close the open pane');
    assert.equal(toggle().getAttribute('aria-pressed'), 'false');
    assert.equal(thread.querySelector('[id="thread-sidepane"]'), null, 'the side pane stayed mounted after close');
    toggle().click();
    await tick();
    assert.equal(r.pane, 'files', 'the toggle reopened a tab other than the last-used one');
    assert.equal(toggle().getAttribute('aria-pressed'), 'true');
  } finally { unmount(thread); }
});

test('the Board stays selected when the first send opens the thread before its project record arrives', async () => {
  const id = 'c_board_mint';
  const pid = 'p_board_mint';
  const info = { id, title: 'New Board thread', projectId: pid };
  const held = Promise.withResolvers();
  mockApi({
    [`GET /api/conversations/${id}/messages`]: { messages: [], effectiveStart: 0, total: 0 },
    [`GET /api/conversations/${id}/view`]: { view: { document: {} } },
    [`GET /api/conversations/${id}`]: () => held.promise,
    [`GET /api/projects/${pid}/tickets`]: { tickets: [], total: 0 },
  });
  const home = chat.freshRoom();
  state.newProjectId = pid;
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'chat-1' };
  home.pane = home.paneLast = 'board';
  const selected = (host) => host.querySelector('[role="tab"][aria-selected="true"]')?.getAttribute('aria-label');
  const draft = mount(html`<${HomeView} />`);
  let thread;
  try {
    assert.equal(selected(draft), 'Board');
    assert.equal(chat.submit(home, 'Work on #1'), true);
    const send = ws.sent.find((f) => f.type === 'turn.send');
    assert.equal(send.payload.projectId, pid);
    ws.serve({ type: 'turn.opened', requestId: send.requestId, conversationId: id, turnId: 't_board', seq: 0, payload: {} });
    await sleep(30);
    thread = mount(html`<${ChatView} id=${id} />`);
    await sleep(30);
    assert.equal(state.rooms[id].info, null, 'metadata was not held');
    assert.equal(selected(thread), 'Board', 'switched away from Board during the first thread render');
    ws.serve({ type: 'turn.completed', requestId: send.requestId, conversationId: id, turnId: 't_board', seq: 1, payload: { userMessagePersisted: true } });
    await sleep(30);
    assert.equal(selected(thread), 'Board', 'dropped Board when the turn ended before its metadata arrived');
    held.resolve(info);
    await sleep(30);
    assert.equal(state.rooms[id].info?.projectId, pid);
    assert.equal(selected(thread), 'Board');
    assert.equal(state.rooms[id].paneLast, 'board');
  } finally {
    held.resolve(info);
    unmount(draft);
    if (thread) unmount(thread);
  }
});

// #521 follow-up: the draft's own browser was already open when the first
// send minted the thread. The minted room inherits the draft, so the seen
// flag must ride on the room — a fresh useBrowser mount must not mistake the
// owner's browser for one the turn just opened and pull the pane off Board.
test('the Board stays selected when the draft browser was already open at the first send', async () => {
  const id = 'c_board_browser';
  const pid = 'p_board_browser';
  const info = { id, title: 'New Board thread', projectId: pid };
  const held = Promise.withResolvers();
  mockApi({
    [`GET /api/conversations/${id}/browser`]: { open: true, page: { url: 'https://example.com/' } },
    [`GET /api/conversations/${id}/messages`]: { messages: [], effectiveStart: 0, total: 0 },
    [`GET /api/conversations/${id}/view`]: { view: { document: {} } },
    [`GET /api/conversations/${id}`]: () => held.promise,
    [`GET /api/projects/${pid}/tickets`]: { tickets: [], total: 0 },
  });
  const home = chat.freshRoom();
  state.newProjectId = pid;
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'chat-1' };
  home.draftBrowserId = id;
  home.pane = home.paneLast = 'board';
  const selected = (host) => host.querySelector('[role="tab"][aria-selected="true"]')?.getAttribute('aria-label');
  const draft = mount(html`<${HomeView} />`);
  let thread;
  try {
    await sleep(30); // the draft's browser read lands: the session is seen open
    assert.equal(selected(draft), 'Board');
    assert.equal(chat.submit(home, 'Work on #1'), true);
    const send = ws.sent.find((f) => f.type === 'turn.send');
    assert.equal(send.payload.projectId, pid);
    ws.serve({ type: 'turn.opened', requestId: send.requestId, conversationId: id, turnId: 't_bb', seq: 0, payload: {} });
    await sleep(30);
    thread = mount(html`<${ChatView} id=${id} />`);
    await sleep(30);
    assert.equal(state.rooms[id].info, null, 'metadata was not held');
    assert.equal(selected(thread), 'Board', 'the already-seen draft browser pulled the pane to Browser');
    held.resolve(info);
    await sleep(30);
    assert.equal(state.rooms[id].info?.projectId, pid);
    assert.equal(selected(thread), 'Board');
  } finally {
    held.resolve(info);
    unmount(draft);
    if (thread) unmount(thread);
  }
});

// The same seen flag must not swallow the legitimate jump: a session the
// running turn opens for the first time still selects the Browser tab.
test('a browser session the running turn opens still selects the Browser tab', async () => {
  const id = 'c_browser_turn';
  const r = threadRoom(id);
  r.live = {
    turnId: 't1', requestId: 'r1', conversationId: id, kind: 'send', lastSeq: 0,
    segments: [], phase: null, usage: null, startedAt: Date.now(), terminal: null, n: 0,
    userText: 'hi', userRefs: null, userFiles: null, userAnnotations: null, userRecording: null,
  };
  let open = false;
  mockApi({
    [`GET /api/conversations/${id}/browser`]: () => ({ open, ...(open ? { page: { url: 'https://a.test/' } } : {}) }),
    [`GET /api/conversations/${id}/messages`]: { messages: [], effectiveStart: 0, total: 0 },
    [`GET /api/conversations/${id}/view`]: { view: { document: {} } },
  });
  const thread = mount(html`<${ChatView} id=${id} />`);
  try {
    await tick(); // first read: no session yet, so nothing is "seen"
    open = true;  // the turn opens one while it runs
    await sleep(3000); // the busy poll reads it on its next tick
    assert.equal(r.pane, 'browser', 'the turn-opened session did not bring up the Browser tab');
    assert.equal(thread.querySelector('[role="tab"][aria-label="Browser"]')?.getAttribute('aria-selected'), 'true');
  } finally { unmount(thread); }
});

// #521 follow-up: with the pane closed and Board remembered, the header
// toggle must keep Board while the thread record is still loading — the
// project is unknown, not absent, so Board is not "no longer offered" yet.
test('the panel toggle keeps a remembered Board while the thread record is still loading', async () => {
  const id = 'c_board_wait';
  const pid = 'p_board_wait';
  const info = { id, title: 'Board wait', projectId: pid };
  const held = Promise.withResolvers();
  mockApi({
    [`GET /api/conversations/${id}/messages`]: { messages: [], effectiveStart: 0, total: 0 },
    [`GET /api/conversations/${id}/view`]: { view: { document: {} } },
    [`GET /api/conversations/${id}`]: () => held.promise,
    [`GET /api/projects/${pid}/tickets`]: { tickets: [], total: 0 },
  });
  const r = chat.room(id);
  r.paneLast = 'board';
  chat.loadInfo(r); // the record read is in flight, held open below
  const selected = (host) => host.querySelector('[role="tab"][aria-selected="true"]')?.getAttribute('aria-label');
  const thread = mount(html`<${ChatView} id=${id} />`);
  try {
    await tick();
    const toggle = () => [...thread.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Toggle right panel');
    assert.ok(toggle(), 'the header has no right-panel toggle');
    toggle().click();
    await tick();
    assert.equal(r.pane, 'board', 'the toggle swapped the remembered Board for Browser while the project was unknown');
    assert.equal(r.paneLast, 'board');
    held.resolve(info);
    await sleep(30);
    assert.equal(state.rooms[id].info?.projectId, pid);
    assert.equal(selected(thread), 'Board', 'the pane did not land on Board once the record arrived');
    assert.equal(r.pane, 'board');
  } finally {
    held.resolve(info);
    unmount(thread);
  }
});
