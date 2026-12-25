// #203 chapter 2: the shared drag-to-reference layer — ReferenceSource's
// wrapper and R key, ReferenceMenuItem's row, referenceInMessage's room
// targeting, and the composer spending each queued candidate exactly once,
// into the same chip a drop writes.
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { mockApi, sleep, calls } from './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

// The composer registers its measure on a ResizeObserver; the double needs
// the observer to exist.
class FakeObserver {
  constructor() { this.targets = new Set(); }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
}
globalThis.ResizeObserver = FakeObserver;

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { room, freshRoom } = await import('../lib/chat.js');
const { referenceInMessage } = await import('../lib/reference-target.js');
const { ReferenceSource, ReferenceMenuItem } = await import('../components/reference-source.js');
const { Composer } = await import('../components/composer.js');
const { readDrag } = await import('../lib/dnd.js');
const { insertReference } = await import('../lib/references.js');

// A DataTransfer as a drag handler sees it: types listed, data kept per type.
class FakeTransfer {
  constructor() { this.store = new Map(); this.effectAllowed = 'uninitialized'; }
  get types() { return [...this.store.keys()]; }
  setData(type, value) { this.store.set(type, String(value)); }
  getData(type) { return this.store.has(type) ? this.store.get(type) : ''; }
}

const providerSel = {
  sel: { runtime: 'harness', providerId: 'p', modelId: 'm1', effort: 'default', upstream: '', workspace: '' },
  info: { runtime: 'harness', providerId: 'p', modelId: 'm1' },
};

const chatRoom = (key, patch = {}) => {
  const r = room(key);
  r.id = r.key;
  r.draft = '';
  r.refs = [];
  Object.assign(r, providerSel, patch);
  return r;
};

const mountComposer = async (r) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Composer} room=${r} />`, host);
  await sleep(40);
  return host;
};

beforeEach(() => {
  calls.length = 0;
  state.toasts = [];
  state.pendingReferences = {};
  state.lastRoomId = '';
  state.route = { view: 'home' };
  state.sidebarOpen = false;
  mockApi({
    'GET /api/commands': { data: [] },
    'GET /api/references': { items: [] },
  });
});

test('ReferenceSource is a draggable, tooltip-labelled wrapper whose R key references', async () => {
  chatRoom('c_src');
  state.route = { view: 'chat', id: 'c_src' };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const candidate = { kind: 'memory', id: 'm_1', name: 'deploy-notes' };
  render(html`<${ReferenceSource} candidate=${candidate}><button type="button">memory row</button></${ReferenceSource}>`, host);
  const wrap = host.querySelector('[data-reference-kind="memory"]');
  assert.ok(wrap, 'the wrapper did not render');
  assert.equal(wrap.getAttribute('draggable'), 'true');
  assert.equal(wrap.getAttribute('tabindex'), null, 'the wrapper never takes a tab stop');
  assert.equal(wrap.getAttribute('title'), null, 'no native title attribute');
  assert.equal(wrap.getAttribute('data-tip'), 'Drag into the message, or press R');
  // A dragstart on the wrapper writes the candidate payload.
  const drag = new Ev('dragstart', { bubbles: true });
  drag.dataTransfer = new FakeTransfer();
  wrap.dispatchEvent(drag);
  assert.equal(readDrag(drag.dataTransfer).kind, 'memory');
  assert.equal(readDrag(drag.dataTransfer).id, 'm_1');
  // R on a child of the wrapper — its primary button — queues the reference.
  const btn = wrap.querySelector('button');
  const key = new Ev('keydown', { bubbles: true });
  key.key = 'r';
  btn.dispatchEvent(key);
  assert.deepEqual(state.pendingReferences['c_src'], [candidate]);
  // A chorded key, another key, and R inside a field do nothing.
  const chord = new Ev('keydown', { bubbles: true });
  chord.key = 'r'; chord.ctrlKey = true;
  btn.dispatchEvent(chord);
  const other = new Ev('keydown', { bubbles: true });
  other.key = 'x';
  btn.dispatchEvent(other);
  const field = doc.createElement('input');
  wrap.appendChild(field);
  const inField = new Ev('keydown', { bubbles: true });
  inField.key = 'R';
  field.dispatchEvent(inField);
  assert.equal(state.pendingReferences['c_src'].length, 1, 'only the bare R key outside a field referenced');
  render(null, host);
  host.remove();
});

test('ReferenceSource with drag=false offers the action only', () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const candidate = { kind: 'skill', id: 's_1', name: 'review' };
  render(html`<${ReferenceSource} candidate=${candidate} drag=${false}><span>global row</span></${ReferenceSource}>`, host);
  const wrap = host.querySelector('[data-reference-kind="skill"]');
  assert.ok(wrap, 'the wrapper did not render');
  assert.equal(wrap.getAttribute('draggable'), null, 'drag=false must not be draggable');
  assert.equal(wrap.getAttribute('data-tip'), 'Press R to reference in message');
  render(null, host);
  host.remove();
});

test('the queued reference lands as the same chip a drop writes, once', async () => {
  const r = chatRoom('c_queue', { draft: 'see ' });
  state.route = { view: 'chat', id: 'c_queue' };
  const c = { kind: 'memory', id: 'm_1', name: 'deploy-notes' };
  assert.equal(referenceInMessage(c), true);
  assert.deepEqual(state.pendingReferences['c_queue'], [c]);
  const host = await mountComposer(r);
  try {
    await sleep(60);
    const drop = insertReference('see ', 4, c, []);
    assert.equal(r.draft, drop.text, 'the action path did not write the drop text');
    assert.deepEqual(r.refs, drop.refs, 'the action path did not write the drop refs');
    assert.equal(r.draft, 'see memory:deploy-notes');
    assert.equal(r.refs.length, 1);
    assert.equal(r.refs[0].kind, 'memory');
    assert.equal(state.pendingReferences['c_queue'], undefined, 'the queue entry was not removed');
    // A second pass over the room does not insert again.
    render(html`<${Composer} room=${r} />`, host);
    await sleep(30);
    assert.equal(r.draft, 'see memory:deploy-notes');
    assert.equal(r.refs.length, 1);
  } finally {
    render(null, host);
    host.remove();
  }
});

test('a kind the target room refuses toasts its reason and queues nothing', () => {
  const r = chatRoom('c_speech');
  r.info = { runtime: 'studio', studio: 'speech', providerId: 'p', modelId: 'm1' };
  state.route = { view: 'chat', id: 'c_speech' };
  const c = { kind: 'file', id: '/w/a.png', name: 'a.png' };
  assert.equal(referenceInMessage(c), false);
  assert.equal(state.pendingReferences['c_speech'], undefined, 'a refused kind was queued');
  assert.equal(state.toasts.at(-1)?.message, 'A speech studio takes text only.');
});

test('off a chat room the reference targets the last room, then the new-thread draft', () => {
  state.route = { view: 'settings', section: 'providers' };
  state.lastRoomId = 'c_last';
  room('c_last');
  const c = { kind: 'automation', id: 'a_1', name: 'nightly' };
  assert.equal(referenceInMessage(c), true);
  assert.deepEqual(state.pendingReferences['c_last'], [c]);
  assert.equal(location.hash, '#/c/c_last');
  // With no last room the new-thread draft takes it.
  state.lastRoomId = '';
  const c2 = { kind: 'skill', id: 's_1', name: 'review' };
  assert.equal(referenceInMessage(c2), true);
  assert.deepEqual(state.pendingReferences['new'], [c2]);
  assert.equal(location.hash, '#/');
});

test('on the home draft the reference stays with it, never the last room', () => {
  state.lastRoomId = 'c_last';
  const last = chatRoom('c_last');
  const c = { kind: 'memory', id: 'm_1', name: 'deploy-notes' };
  const hash = location.hash;
  assert.equal(referenceInMessage(c), true);
  assert.deepEqual(state.pendingReferences['new'], [c]);
  assert.equal(state.pendingReferences['c_last'], undefined, 'the old room was queued instead');
  assert.equal(last.draft, '');
  assert.equal(location.hash, hash, 'the action navigated away from home');
});

test('a fresh Studio draft on home takes the file reference itself', async () => {
  mockApi({ 'POST /api/uploads': { upload: { id: 'up_1', mediaType: 'image/png', name: 'fixture.png', size: 68 } } });
  state.lastRoomId = 'c_last';
  const last = chatRoom('c_last');
  const home = freshRoom();
  home.studio = 'image';
  home.sel = { runtime: 'studio', providerId: 'p', modelId: 'm1' };
  state.providers = { status: 'ready', error: null, items: [{ id: 'p', name: 'P', models: [{ id: 'm1', name: 'Img', inputModalities: ['image', 'text'] }] }] };
  const c = { kind: 'file', id: '/w/fixture.png', name: 'fixture.png' };
  assert.equal(referenceInMessage(c), true);
  await sleep(40);
  assert.equal(home.files.length, 1, 'the file did not land on the home draft');
  assert.equal(home.files[0].name, 'fixture.png');
  assert.equal(home.files[0].status, 'ready');
  assert.equal(last.files.length, 0, 'the old room was mutated instead');
  assert.equal(state.pendingReferences['new'], undefined);
  assert.equal(state.pendingReferences['c_last'], undefined);
});

test('during the mint frame the reference targets the room being opened', () => {
  state.mintingRoom = room('c_minted');
  try {
    const c = { kind: 'skill', id: 's_1', name: 'review' };
    assert.equal(referenceInMessage(c), true);
    assert.deepEqual(state.pendingReferences['c_minted'], [c]);
    assert.equal(state.pendingReferences['new'], undefined);
  } finally {
    state.mintingRoom = null;
  }
});

test('ReferenceMenuItem runs the same action and reports done', () => {
  chatRoom('c_menu');
  state.route = { view: 'chat', id: 'c_menu' };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const c = { kind: 'skill', id: 's_1', name: 'review' };
  let done = 0;
  render(html`<${ReferenceMenuItem} candidate=${c} onDone=${() => { done++; }} />`, host);
  const btn = [...host.querySelectorAll('button')].find((b) => (b.textContent || '').includes('Reference in message'));
  assert.ok(btn, 'the menu row did not render');
  btn.click();
  assert.equal(done, 1, 'onDone did not run');
  assert.deepEqual(state.pendingReferences['c_menu'], [c]);
  render(null, host);
  host.remove();
});
