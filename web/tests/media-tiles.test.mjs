// Reference tile sources and the fresh-room medium switch: sourceOf is the
// one rule a tile's picture comes from — a local preview, else the files
// API for a stored file: URI — setStudioKindDraft drops the draft's files
// on every medium change, to or from a studio, while keeping marks,
// keptFileChip carries the stored attachment's uri into the edit sheet,
// and a workspace attach borrows the Files pane's preview URL.
import { calls, mockApi, sleep } from './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import * as chat from '../lib/chat.js';
import { state } from '../lib/store.js';
import { sourceOf, fileURL, placeFileURL } from '../lib/api.js';

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.providers = { status: 'idle', error: null, items: [] };
  calls.length = 0;
});

const pick = { key: 'pk', pickId: 'p1', marker: 1, status: 'ready', name: '[1] button' };
const file = (key, name = 'a.png') => ({ key, name, mediaType: 'image/png', status: 'ready', id: 'u_' + key });

test('sourceOf is the one rule a tile picture comes from', () => {
  const room = { id: 'c1' };
  assert.equal(sourceOf(room, { uri: 'file:///x/a.png' }), fileURL('c1', 'file:///x/a.png'), 'a stored file: uri resolves through the files API');
  assert.equal(sourceOf(room, { preview: 'blob:one', uri: 'file:///x/a.png' }), 'blob:one', 'a local preview wins over the stored uri');
  assert.equal(sourceOf(room, {}), '', 'neither preview nor uri is the icon');
  assert.equal(sourceOf(room, { uri: 'https://example.com/a.png' }), '', 'a remote address is never fetched');
  assert.equal(sourceOf({}, { uri: 'file:///x/a.png' }), '', 'a draft room has no conversation files API');
  assert.equal(sourceOf(undefined, { preview: 'blob:x' }), 'blob:x');
});

test('setStudioKindDraft clears a studio draft\'s references when the kind changes', () => {
  const r = chat.freshRoom();
  r.files = [file('k1'), file('k2'), pick];
  const note = chat.setStudioKindDraft(r, 'image', '');
  assert.equal(note, 'References from the Image studio were cleared.');
  assert.deepEqual(r.files.map((f) => f.key), ['pk'], 'the mark stays — it annotates the page, not the medium');
});

test('setStudioKindDraft names the previous studio, studio to studio included', () => {
  const r = chat.freshRoom();
  r.files = [file('k1', 'first.png'), { key: 'k2', name: 'song.mp3', mediaType: 'audio/mpeg', status: 'ready' }];
  assert.equal(chat.setStudioKindDraft(r, 'video', 'image'), 'References from the Video studio were cleared.');
  assert.equal(r.files.length, 0);
});

test('setStudioKindDraft clears agent-draft files on the way into a studio', () => {
  const r = chat.freshRoom();
  r.files = [{ key: 'k1', name: 'notes.txt', mediaType: 'text/plain', status: 'ready', id: 'u_k1' }];
  const note = chat.setStudioKindDraft(r, '', 'image');
  assert.equal(note, 'Files from the Agent draft were cleared.');
  assert.equal(r.files.length, 0, 'a generic file is not an image studio reference');
});

test('setStudioKindDraft clears on every studio-to-studio change too', () => {
  const r = chat.freshRoom();
  r.files = [file('k1'), file('k2')];
  assert.equal(chat.setStudioKindDraft(r, 'image', 'video'), 'References from the Image studio were cleared.');
  assert.equal(r.files.length, 0);
});

test('setStudioKindDraft returns null when the kind did not change', () => {
  const r = chat.freshRoom();
  r.files = [file('k1')];
  assert.equal(chat.setStudioKindDraft(r, 'image', 'image'), null);
  assert.equal(r.files.length, 1);
});

test('setStudioKindDraft leaves a sent room alone', () => {
  const saved = chat.room('c_saved');
  saved.info = { runtime: 'studio', studio: 'image' };
  saved.files = [file('k1')];
  assert.equal(chat.setStudioKindDraft(saved, 'image', ''), null);
  assert.equal(saved.files.length, 1, 'a live room keeps its draft');
});

test('setStudioKindDraft returns null when there is nothing to clear', () => {
  assert.equal(chat.setStudioKindDraft(chat.freshRoom(), 'image', ''), null, 'an empty draft says nothing');
  const marks = chat.freshRoom();
  marks.files = [pick];
  assert.equal(chat.setStudioKindDraft(marks, 'image', 'video'), null, 'marks alone are not references');
  assert.deepEqual(marks.files.map((f) => f.key), ['pk']);
});

test('keptFileChip carries the stored attachment\'s uri for the tile', () => {
  const chip = chat.keptFileChip({ name: 'ref.png', mediaType: 'image/png', uri: 'file:///data/ref.png', size: 12 }, 1);
  assert.deepEqual([chip.key, chip.kept, chip.status, chip.uri], ['keep:1', 1, 'ready', 'file:///data/ref.png']);
  assert.equal(chat.keptFileChip(null, 0), null);
});

test('a workspace attach previews through the same URL the Files pane uses', async () => {
  mockApi({ 'POST /api/uploads': [201, { upload: { id: 'u_1', name: 'photo.png', mediaType: 'image/png', size: 9 } }] });
  const draft = chat.freshRoom();
  chat.setStudioMode(draft, 'image');
  const place = { workspace: '/w' };
  chat.attachWorkspaceFile(draft, { name: 'photo.png', path: '/w/photo.png', size: 6 }, place);
  assert.equal(draft.files[0].preview, placeFileURL(draft, '/w/photo.png', place));
  assert.match(draft.files[0].preview, /^\/api\/files\?/);
  const saved = chat.room('c_ws');
  saved.info = { runtime: 'studio', studio: 'image' };
  chat.attachWorkspaceFile(saved, { name: 'photo.png', path: '/w/photo.png', size: 6 }, { conversationId: 'c_ws' });
  assert.equal(saved.files[0].preview, fileURL('c_ws', '/w/photo.png'));
  await sleep(10);
});
