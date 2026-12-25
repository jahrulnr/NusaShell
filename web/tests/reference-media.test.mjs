// #203 chapter 4: transcript and studio media on the shared affordance —
// a stored file: URI makes the item a ReferenceSource with the RowMenu
// popover; a pending upload or a remote address gets neither. The action
// path asks the studio intake the same question a drop does.
import { readFileSync } from 'node:fs';
import { installDOM, doc, Ev, Element } from './dom.mjs';
installDOM();
// The shim has no HTMLElement global; popover.test.mjs's alias applies here.
globalThis.HTMLElement = Element;
import { mockApi, sleep, calls } from './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

class FakeObserver {
  constructor() { this.targets = new Set(); }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
}
globalThis.ResizeObserver = FakeObserver;

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { room } = await import('../lib/chat.js');
const { Media, Attachments } = await import('../components/media.js');
const { StudioReferences } = await import('../components/studio-references.js');
const { readDrag } = await import('../lib/dnd.js');
const studioCaps = await import('../lib/studio-capabilities.js');

class FakeTransfer {
  constructor() { this.store = new Map(); this.effectAllowed = 'uninitialized'; }
  get types() { return [...this.store.keys()]; }
  setData(type, value) { this.store.set(type, String(value)); }
  getData(type) { return this.store.has(type) ? this.store.get(type) : ''; }
}

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const keyR = (el) => fire(el, 'keydown', { key: 'r' });
const labelled = (root, label) => [...root.querySelectorAll('[aria-label]')].find((el) => el.getAttribute('aria-label') === label);
const menuRow = (root) => [...root.querySelectorAll('button')].find((b) => (b.textContent || '').trim() === 'Reference in message') || null;
const openMenu = async (host, what) => {
  const btn = labelled(host, what);
  assert.ok(btn, 'missing menu button: ' + what);
  btn.click();
  for (let i = 0; i < 200; i++) { if (menuRow(host)) return menuRow(host); await sleep(5); }
  assert.fail('the menu never opened for ' + what);
};

async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  state.toasts = [];
  state.pendingReferences = {};
  state.lastRoomId = '';
  state.route = { view: 'chat', id: 'c_room' };
  state.rooms = {};
  state.providers = { status: 'ready', error: null, items: [
    { id: 'p', name: 'Provider', models: [
      { id: 'img-1', name: 'Image One', modelType: 'image', inputModalities: ['text', 'image'] },
      { id: 'm1', name: 'Speech', modelType: 'speech', inputModalities: ['text'] },
    ] },
  ] };
  studioCaps.clearStudioCaps();
  mockApi({ 'POST /api/uploads': { upload: { id: 'u_1', name: 'photo.png', size: 10, mediaType: 'image/png' } } });
});

const chatRoom = () => {
  const r = room('c_room');
  r.info = { workspace: '/w/repo' };
  return r;
};

test('a transcript file with a workspace path drags, answers R, and offers the shared menu row', async () => {
  const r = chatRoom();
  const a = { uri: 'file:///w/repo/docs/note.md', name: 'note.md', mediaType: 'text/markdown', size: 10 };
  const host = mount(html`<${Attachments} room=${r} list=${[a]} />`);
  const wrap = host.querySelector('[data-reference-kind="file"]');
  assert.ok(wrap, 'the attachment is not a ReferenceSource');
  assert.equal(wrap.getAttribute('draggable'), 'true');
  assert.equal(wrap.getAttribute('data-tip'), 'Drag into the message, or press R');
  // The drag and the R key carry the same candidate the menu offers.
  const drag = new Ev('dragstart', { bubbles: true });
  drag.dataTransfer = new FakeTransfer();
  wrap.dispatchEvent(drag);
  const payload = readDrag(drag.dataTransfer);
  assert.deepEqual(payload, { kind: 'file', id: '/w/repo/docs/note.md', name: 'note.md', detail: 'docs/note.md' });
  keyR(wrap);
  assert.deepEqual(state.pendingReferences['c_room'], [payload], 'R on the item queued the drag candidate');
  // The "more" button sits outside the chip's box: its wrapper is a sibling
  // placed after the media view, never a child of the chip element itself.
  // (assert.ok, not assert.equal — the shim has no lastElementChild and a
  // failed element comparison would serialize a circular DOM.)
  const menuBtn = labelled(host, 'Attachment actions: note.md');
  assert.ok(menuBtn, 'missing attachment actions button');
  const nameEl = [...wrap.querySelectorAll('.truncate')].find((el) => el.textContent === 'note.md');
  const chipEl = nameEl?.parentElement;
  assert.ok(chipEl && chipEl !== wrap, 'the chip element was not found');
  assert.ok(!chipEl.contains(menuBtn), 'the menu button must not sit inside the chip');
  const menuWrap = menuBtn.parentElement;
  assert.ok(menuWrap && menuWrap.parentElement === wrap && menuWrap !== chipEl,
    'the menu wrapper is not a sibling of the media view');
  assert.ok(wrap.children.at(-1) === menuWrap, 'the menu wrapper is not placed after the media view');
  // A transform on the wrapper would make it the containing block for the
  // popover's fixed bottom sheet — the class must stay transform-free.
  assert.ok(!/translate|transform/.test(menuWrap.className), 'the menu wrapper must not carry a transform');
  await openMenu(host, 'Attachment actions: note.md');
  menuRow(host).click();
  assert.equal(state.pendingReferences['c_room'].length, 2, 'the menu row queued the same candidate again');
});

test('stored attachments each reserve an in-flow menu slot beside the media', async () => {
  const r = chatRoom();
  const files = [
    { uri: 'file:///w/repo/a.png', name: 'a.png', mediaType: 'image/png', size: 10 },
    { uri: 'file:///w/repo/b.png', name: 'b.png', mediaType: 'image/png', size: 10 },
    { preview: 'blob:up', name: 'up.png', mediaType: 'image/png', size: 3 },
  ];
  const host = mount(html`<${Attachments} room=${r} list=${files} />`);
  const wraps = host.querySelectorAll('[data-reference-kind="file"]');
  assert.equal(wraps.length, 2, 'only the stored files are reference sources');
  assert.equal(host.querySelectorAll('img').length, 3, 'every attachment keeps its preview');
  for (const [i, name] of ['a.png', 'b.png'].entries()) {
    const wrap = wraps[i];
    assert.ok(wrap.classList.contains('flex'), name + ' source is not a flex line');
    const menuBtn = labelled(wrap, 'Attachment actions: ' + name);
    assert.ok(menuBtn, 'missing menu for ' + name);
    const slot = menuBtn.parentElement;
    assert.ok(slot.classList.contains('relative') && !slot.classList.contains('absolute'), name + ' menu must sit in flow');
    assert.equal(slot.parentElement, wrap);
    assert.equal(wrap.children.at(-1), slot, name + ' menu slot is not last in the row');
    keyR(wrap);
  }
  assert.deepEqual(state.pendingReferences['c_room'].map((c) => c.name), ['a.png', 'b.png']);
  state.pendingReferences = {};
  assert.ok(!labelled(host, 'Attachment actions: up.png'), 'the pending upload offers no menu');
  await openMenu(host, 'Attachment actions: a.png');
  menuRow(host).click();
  assert.equal(state.pendingReferences['c_room'].length, 1, 'the menu row queued the same candidate');
});

test('a transcript upload without a workspace path gets no affordance', () => {
  const r = chatRoom();
  const pending = { preview: 'blob:up', name: 'up.png', mediaType: 'image/png', size: 3 };
  const remote = { uri: 'https://example.com/y.png', name: 'y.png', mediaType: 'image/png' };
  const host = mount(html`<${Attachments} room=${r} list=${[pending]} />`);
  assert.equal(host.querySelector('[data-reference-kind]'), null, 'a pending upload must not be a reference source');
  assert.equal(host.querySelector('[draggable="true"]'), null);
  const host2 = mount(html`<${Media} room=${r} a=${remote} />`);
  assert.equal(host2.querySelector('[data-reference-kind]'), null, 'a remote address must not be a reference source');
});

test('a studio room attaches a path file through the action, the same write a drop makes', async () => {
  const r = room('c_img');
  r.info = { runtime: 'studio', studio: 'image', providerId: 'p', modelId: 'img-1' };
  r.files = [];
  state.route = { view: 'chat', id: 'c_img' };
  const a = { uri: 'file:///w/repo/photo.png', name: 'photo.png', mediaType: 'image/png' };
  const host = mount(html`<${Media} room=${r} a=${a} />`);
  keyR(host.querySelector('[data-reference-kind="file"]'));
  assert.equal(state.pendingReferences['c_img'], undefined, 'an attachable file is not queued as a reference');
  assert.equal(state.toasts.length, 0);
  assert.equal(r.files.length, 1, 'the action put the file in the draft');
  assert.equal(r.files[0].name, 'photo.png');
  await until('the workspace upload', () => calls.some((c) => c.method === 'POST' && c.url.startsWith('/api/uploads')));
  const up = calls.find((c) => c.method === 'POST' && c.url.startsWith('/api/uploads'));
  assert.deepEqual(up.body, { path: '/w/repo/photo.png' }, 'the same path a drop would send');
});

test('a studio room the intake refuses toasts the drop\'s reason and queues nothing', () => {
  const r = room('c_speech');
  r.info = { runtime: 'studio', studio: 'speech', providerId: 'p', modelId: 'm1' };
  r.files = [];
  state.route = { view: 'chat', id: 'c_speech' };
  const a = { uri: 'file:///w/repo/voice.mp3', name: 'voice.mp3', mediaType: 'audio/mpeg' };
  const host = mount(html`<${Media} room=${r} a=${a} />`);
  keyR(host.querySelector('[data-reference-kind="file"]'));
  assert.equal(state.pendingReferences['c_speech'], undefined);
  assert.equal(r.files.length, 0);
  assert.equal(state.toasts.at(-1)?.message, 'A speech studio takes text only.');
});

test('a studio reference strip warns unverified, then clears on positive evidence', async () => {
  const r = room('c_img_notice');
  r.info = { runtime: 'studio', studio: 'image', providerId: 'p', modelId: 'img-1' };
  const files = [{ key: 'k1', name: 'kept.png', mediaType: 'image/png', status: 'ready', uri: 'file:///w/repo/kept.png' }];
  mockApi({
    'GET /api/providers/p/media-capabilities': {
      studio: { parameters: {}, references: { image: { status: 'supported', maxCount: 1 } } },
    },
  });
  const host = mount(html`<${StudioReferences} room=${r} files=${files} kind="image" />`);
  const warning = () => [...host.querySelectorAll('[role="status"]')].map((el) => el.textContent).join(' ');
  assert.ok(warning().includes('Unverified for this model: Image reference. The provider decides whether to accept them.'),
    'unknown reference evidence did not render the unverified warning');
  const entry = studioCaps.ensureStudioCaps('p', 'img-1', '');
  await entry.flight;
  await until('the positive capability render', () => !warning().includes('Unverified for this model'));
  assert.equal(host.querySelector('[role="alert"]'), null, 'supported evidence must not render a blocked notice');
});

test('a studio reference strip renders positive count excess as a blocked notice', async () => {
  const r = room('c_img_over');
  r.info = { runtime: 'studio', studio: 'image', providerId: 'p', modelId: 'img-1' };
  const files = [
    { key: 'k1', name: 'one.png', mediaType: 'image/png', status: 'ready' },
    { key: 'k2', name: 'two.png', mediaType: 'image/png', status: 'ready' },
  ];
  mockApi({
    'GET /api/providers/p/media-capabilities': {
      studio: { parameters: {}, references: { image: { status: 'supported', maxCount: 1 } } },
    },
  });
  const entry = studioCaps.ensureStudioCaps('p', 'img-1', '');
  await entry.flight;
  const host = mount(html`<${StudioReferences} room=${r} files=${files} kind="image" />`);
  const alerts = [...host.querySelectorAll('[role="alert"]')].map((el) => el.textContent);
  assert.ok(alerts.some((text) => text.includes('Too many for this model: Image references (2 attached; at most 1). Remove the extra references before sending.')),
    JSON.stringify(alerts));
});

test('a studio reference tile with a path is a source; a pending upload tile is not', () => {
  const r = chatRoom();
  const files = [
    { key: 'k1', name: 'kept.png', mediaType: 'image/png', status: 'ready', uri: 'file:///w/repo/kept.png' },
    { key: 'k2', name: 'up.png', mediaType: 'image/png', status: 'ready', preview: 'blob:up' },
  ];
  const host = mount(html`<${StudioReferences} room=${r} files=${files} kind="image" />`);
  const wraps = host.querySelectorAll('[data-reference-kind="file"]');
  assert.equal(wraps.length, 1, 'only the tile with a workspace path is a reference source');
  assert.equal(wraps[0].getAttribute('draggable'), 'true');
});

test('the transcript and studio surfaces carry no ad-hoc drag wiring', () => {
  for (const f of ['media.js', 'studio-references.js', 'toolcard.js', 'studio.js', 'transcript.js']) {
    const src = readFileSync(new URL('../components/' + f, import.meta.url), 'utf8');
    assert.ok(!/draggable|onDragStart|\bsetDrag\b/.test(src), f + ' has ad-hoc drag wiring');
  }
});
