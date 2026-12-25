// A Files row attaches a file the place holds to a draft Studio message: the
// chip is in the draft at once, the server reads and stores the file, the chip
// settles to its stored receipt, and removing it while it uploads cancels it.
import { calls, mockApi, sleep } from './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import * as chat from '../lib/chat.js';
import { state } from '../lib/store.js';
import { placeFileURL } from '../lib/api.js';
import { doc, installDOM } from './dom.mjs';

installDOM();
globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} };

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { SidePane } = await import('../components/sidepane.js');

const photo = { path: '/w/photo.png', name: 'photo.png', size: 6 };

// The intake rule reads the bound model's inputModalities, so every room
// here is bound to a catalog model that declares them.
const MODELS = { image: 'img-1', video: 'vid-1', speech: 'tts-1' };
const catalog = () => {
  state.providers = { status: 'ready', error: null, items: [{ id: 'p', name: 'Provider', models: [
    { id: 'img-1', name: 'Image One', modelType: 'image', inputModalities: ['text', 'image'] },
    { id: 'vid-1', name: 'Video One', modelType: 'video', inputModalities: ['text', 'image', 'audio'] },
    { id: 'tts-1', name: 'Speech One', modelType: 'speech', inputModalities: ['text'] },
  ] }] };
};

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.providers = { status: 'idle', error: null, items: [] };
  calls.length = 0;
  catalog();
});

test('an attached workspace file is a chip at once, and settles to its stored receipt', async () => {
  let answer;
  mockApi({ 'POST /api/uploads': () => new Promise((resolve) => { answer = resolve; }) });
  const r = chat.freshRoom();
  chat.setStudioMode(r, 'image');
  assert.equal(chat.attachWorkspaceFile(r, photo, { workspace: '/w' }), true);
  const chip = r.files[0];
  assert.deepEqual([chip.name, chip.status], ['photo.png', 'uploading']);
  assert.equal(chip.preview, placeFileURL(r, photo.path, { workspace: '/w' }), 'the chip previews through the Files pane URL');
  const post = calls.find((c) => c.method === 'POST');
  assert.equal(post.url, '/api/uploads?workspace=%2Fw');
  assert.deepEqual(post.body, { path: '/w/photo.png' });
  answer([201, { upload: { id: 'u_1', name: 'photo.png', mediaType: 'image/png', size: 9 } }]);
  await sleep(10);
  assert.deepEqual([chip.status, chip.id, chip.mediaType, chip.size, chip.abort], ['ready', 'u_1', 'image/png', 9, null]);
  assert.equal(chat.freshRoom().files.length, 1);
});

test('a workspace file the server refuses settles to an error that names the reason', async () => {
  mockApi({ 'POST /api/uploads': [404, { code: 'not_found', detail: 'the file is missing, unreadable, or not a regular file' }] });
  const r = chat.freshRoom();
  chat.setStudioMode(r, 'image');
  chat.attachWorkspaceFile(r, photo, { workspace: '/w' });
  await sleep(10);
  assert.equal(r.files[0].status, 'error');
  assert.match(r.files[0].error, /missing/);
});

test('removing a workspace file while it uploads cancels it and leaves no chip', async () => {
  mockApi({ 'POST /api/uploads': () => new Promise(() => {}) });
  const r = chat.freshRoom();
  chat.setStudioMode(r, 'image');
  chat.attachWorkspaceFile(r, photo, {});
  const chip = r.files[0];
  assert.equal(typeof chip.abort, 'function');
  chat.removeFile(r, chip.key);
  assert.equal(r.files.length, 0);
});

test('the draft takes at most ten files, workspace files included', () => {
  const r = chat.freshRoom();
  chat.setStudioMode(r, 'image');
  r.files = Array.from({ length: 10 }, (_, i) => ({ key: `k${i}`, name: `x${i}.png`, status: 'ready' }));
  assert.equal(chat.attachWorkspaceFile(r, photo, {}), false);
  assert.equal(r.files.length, 10);
  assert.equal(state.toasts.at(-1).message, 'A message carries at most 10 files.');
});

// labelled finds the control named by its aria-label. The shim's selector
// splits on spaces, so a label with a space is matched by its value.
const labelled = (root, label) => [...root.querySelectorAll('[aria-label]')].find((el) => el.getAttribute('aria-label') === label);

// until waits, bounded, for the rendered state a check reads.
async function until(check, ms = 2000) {
  for (let t = 0; t < ms; t += 20) {
    const found = check();
    if (found) return found;
    await sleep(20);
  }
  return check();
}

// rowsFor renders the Files pane of a draft in one studio and reports the
// attach controls it offers over the folder's files. A fresh room binds its
// model through setStudioMode; a saved one carries the binding in info.
async function rowsFor(studio, room = chat.freshRoom()) {
  mockApi({
    'GET /api/roots': { roots: ['/w'] },
    'GET /api/fs/list': { path: '/w', parent: '/', roots: [], total: 3, offset: 0, limit: 500, hasMore: false,
      entries: [
        { name: 'a.png', path: '/w/a.png', kind: 'file', size: 1 },
        { name: 'song.mp3', path: '/w/song.mp3', kind: 'file', size: 2 },
        { name: 'notes.txt', path: '/w/notes.txt', kind: 'file', size: 3 },
      ] },
  });
  const r = room;
  if (r.id) r.info = { ...r.info, runtime: 'studio', studio, providerId: 'p', modelId: MODELS[studio] };
  else { chat.setStudioMode(r, studio); r.sel = { ...r.sel, workspace: '/w' }; }
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SidePane} room=${r} browser=${{ open: false }} pane="files" setPane=${() => {}} />`, host);
  await until(() => host.querySelector('[data-file-row="/w/notes.txt"]'));
  const attached = ['a.png', 'song.mp3', 'notes.txt'].filter((n) => labelled(host, `Attach ${n}`));
  const rows = ['a.png', 'song.mp3', 'notes.txt'].map((n) => host.querySelector(`[data-file-row="/w/${n}"]`));
  return { host, attached, rows, end: () => { render(null, host); host.remove(); } };
}

test('an image studio attaches image rows only, beside the preview row and not inside it', async () => {
  const { host, attached, rows, end } = await rowsFor('image');
  try {
    assert.deepEqual(attached, ['a.png']);
    assert.ok(rows.every((row) => row && row.getAttribute('draggable') === 'true' && row.querySelector('button')), 'a file row lost its preview or drag');
    const attach = labelled(host, 'Attach a.png');
    assert.equal(attach.tagName, 'BUTTON');
    assert.equal(attach.parentNode, rows[0], 'Attach is not beside the row');
    assert.ok(!rows[0].querySelector('button').contains(attach), 'Attach is nested inside the preview row');
  } finally { end(); }
});

test('a video studio attaches image and audio rows, and speech attaches nothing', async () => {
  const video = await rowsFor('video');
  try {
    assert.deepEqual(video.attached, ['a.png', 'song.mp3']);
  } finally { video.end(); }
  const speech = await rowsFor('speech');
  try {
    assert.deepEqual(speech.attached, []);
  } finally { speech.end(); }
});

test('a saved studio room attaches the rows its medium takes', async () => {
  const room = chat.room('c_1');
  const { attached, end } = await rowsFor('image', room);
  try {
    assert.deepEqual(attached, ['a.png']);
  } finally { end(); }
});
