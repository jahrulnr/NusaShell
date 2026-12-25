// The edit sheet's draft body and the studio result's "use as reference":
// buildEditBody turns the sheet's {text, refs, kept, added} into the
// turn.edit payload — or null when it would carry nothing — referenceAction
// names the offer a stored media file makes, and useAsReference routes it
// through the same intake and workspace-upload path the composer uses.
import { calls, mockApi, sleep } from './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import * as chat from '../lib/chat.js';
import { state } from '../lib/store.js';
import { intakeFor } from '../lib/studio-intake.js';
import * as studioCaps from '../lib/studio-capabilities.js';

const png = (name) => ({ mediaType: 'image/png', modality: 'image', uri: 'file:///' + name, name });

// A saved image studio room and a saved video studio room, bound to catalog
// models that declare their input modalities — the same binding the
// composer's intake reads.
const imageRoom = () => {
  const r = chat.room('c_img');
  r.info = { runtime: 'studio', studio: 'image', providerId: 'p', modelId: 'img-1' };
  r.files = [];
  return r;
};
const videoRoom = () => {
  const r = chat.room('c_vid');
  r.info = { runtime: 'studio', studio: 'video', providerId: 'p', modelId: 'vid-1' };
  r.files = [];
  return r;
};
const textOnlyImageRoom = () => {
  const r = imageRoom();
  r.info = { ...r.info, modelId: 'img-txt' };
  return r;
};

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.providers = { status: 'ready', error: null, items: [{ id: 'p', name: 'Provider', models: [
    { id: 'img-1', name: 'Image One', modelType: 'image', inputModalities: ['text', 'image'] },
    { id: 'img-txt', name: 'Text Image', modelType: 'image', inputModalities: ['text'] },
    { id: 'vid-1', name: 'Video One', modelType: 'video', inputModalities: ['text', 'image', 'audio'] },
  ] }] };
  studioCaps.clearStudioCaps();
  mockApi({});
});

// A stored prompt with three file attachments — the indexes kept[] names.
const msg = () => ({
  id: 'u1', role: 'user', content: 'look at these',
  attachments: [png('a.png'), png('b.png'), png('c.png')],
  annotations: [],
});

test('buildEditBody keeps stored indexes sorted and unique, uploads in order', () => {
  const body = chat.buildEditBody(msg(), {
    text: '  look at these  ', refs: [], kept: [2, 0, 2],
    added: [{ status: 'ready', id: 'u1' }, { status: 'ready', id: 'u2' }],
  });
  assert.deepEqual(body, { text: 'look at these', keep: [0, 2], uploads: ['u1', 'u2'] });
});

test('buildEditBody skips uploads that are not ready and clamps kept indexes', () => {
  const body = chat.buildEditBody(msg(), {
    text: 'x', refs: [], kept: [0, 1, 9, -1],
    added: [{ status: 'uploading', id: 'u1' }, { status: 'error', id: 'u2' }, { status: 'ready' }],
  });
  assert.deepEqual(body, { text: 'x', keep: [0, 1] });
  assert.equal('uploads' in body, false);
});

test('buildEditBody is null when text, keeps, and uploads are all empty', () => {
  assert.equal(chat.buildEditBody(msg(), { text: '   ', refs: [], kept: [], added: [] }), null);
  // A kept file is a body of its own — empty text still sends.
  const body = chat.buildEditBody(msg(), { text: '', refs: [], kept: [0], added: [] });
  assert.deepEqual(body, { text: '', keep: [0] });
});

test('buildEditBody omits references when empty and sends byte offsets', () => {
  const plain = chat.buildEditBody(msg(), { text: 'look', refs: [], kept: [0], added: [] });
  assert.equal('references' in plain, false);
  // 'é' is two bytes on the wire: '@ref' sits at UTF-16 6–10 but bytes 7–11.
  const body = chat.buildEditBody(msg(), {
    text: 'héllo @ref', refs: [{ kind: 'file', id: '/p/ref.png', label: '@ref', start: 6, end: 10 }], kept: [], added: [],
  });
  assert.deepEqual(body.references, [{ kind: 'file', id: '/p/ref.png', label: '@ref', start: 7, end: 11 }]);
});

test('referenceAction offers an image studio file as a reference', () => {
  const act = chat.referenceAction(imageRoom(), png('gen.png'));
  assert.deepEqual(act, { label: 'Use as reference', path: '/gen.png' });
});

test('referenceAction offers video studio frames and audio by their roles', () => {
  const video = videoRoom();
  assert.deepEqual(chat.referenceAction(video, png('frame.png')), { label: 'Use as first frame', path: '/frame.png' });
  assert.deepEqual(chat.referenceAction(video, { mediaType: 'audio/mpeg', name: 'score.mp3', uri: 'file:///score.mp3' }), { label: 'Use as audio reference', path: '/score.mp3' });
  assert.equal(chat.referenceAction(video, { mediaType: 'video/mp4', name: 'clip.mp4', uri: 'file:///clip.mp4' }), null);
});

test('referenceAction refuses what cannot feed the draft', () => {
  const chatRoom = chat.room('c_chat');
  chatRoom.info = { runtime: 'harness', providerId: 'p', modelId: 'm' };
  assert.equal(chat.referenceAction(chatRoom, png('gen.png')), null);
  assert.equal(chat.referenceAction(imageRoom(), { mediaType: 'image/png', name: 'x.png', uri: 'https://x/y.png' }), null);
  assert.equal(chat.referenceAction(textOnlyImageRoom(), png('gen.png')), null);
});

test('useAsReference refuses a third image on a video room without uploading', () => {
  const r = videoRoom();
  r.files = [
    { key: 'a', name: 'f1.png', mediaType: 'image/png', status: 'ready', id: 'u1' },
    { key: 'b', name: 'f2.png', mediaType: 'image/png', status: 'ready', id: 'u2' },
  ];
  // The refusal is intakeFor's own verdict for this room and file.
  const verdict = intakeFor(r, { kind: 'files', mediaType: 'image/png', name: 'third.png' },
    { inputs: ['text', 'image', 'audio'], files: r.files });
  assert.equal(verdict.action, 'refuse');
  chat.useAsReference(r, { mediaType: 'image/png', name: 'third.png', uri: 'file:///data/third.png' });
  assert.equal(calls.filter((c) => c.url.includes('/api/uploads')).length, 0, 'a refused result must not upload');
  assert.equal(state.toasts.at(-1).message, 'A video takes a first frame and a last frame, at most two images.');
  assert.equal(r.files.length, 2);
});

test('an upload that settles after evidence turns unsupported stays staged for the send gate', async () => {
  let answer;
  mockApi({
    'POST /api/uploads': () => new Promise((resolve) => { answer = resolve; }),
    'GET /api/providers/p/media-capabilities': {
      studio: { parameters: {}, references: { image: { status: 'unsupported' } } },
    },
  });
  const r = imageRoom();
  chat.useAsReference(r, { mediaType: 'image/png', name: 'gen.png', uri: 'file:///data/gen.png' });
  assert.equal(r.files.length, 1, 'the unknown-evidence reference did not stage');
  const entry = studioCaps.ensureStudioCaps('p', 'img-1', '');
  await entry.flight;
  answer([201, { upload: { id: 'u_late', name: 'gen.png', mediaType: 'image/png', size: 4 } }]);
  await sleep(10);
  assert.equal(r.files.length, 1, "evidence that landed after staging deleted the owner's file");
  assert.equal(r.files[0].status, 'ready');
});

test('an upload whose sniffed type cannot structurally reference the studio leaves', async () => {
  let answer;
  mockApi({ 'POST /api/uploads': () => new Promise((resolve) => { answer = resolve; }) });
  const r = imageRoom();
  chat.useAsReference(r, { mediaType: 'image/png', name: 'gen.png', uri: 'file:///data/gen.png' });
  assert.equal(r.files.length, 1);
  answer([201, { upload: { id: 'u_vid', name: 'gen.png', mediaType: 'video/mp4', size: 4 } }]);
  await sleep(10);
  assert.equal(r.files.length, 0, 'a sniffed video remained in an image studio');
  assert.equal(state.toasts.at(-1).message, 'An image studio takes image files as references.');
});

test('useAsReference adds the stored file through the workspace upload path', async () => {
  mockApi({ 'POST /api/uploads': [201, { upload: { id: 'u_9', name: 'gen.png', mediaType: 'image/png', size: 4 } }] });
  const r = imageRoom();
  chat.useAsReference(r, { mediaType: 'image/png', name: 'gen.png', uri: 'file:///data/gen.png' });
  const post = calls.find((c) => c.method === 'POST' && c.url.includes('/api/uploads'));
  assert.ok(post, 'the result file was not uploaded');
  assert.equal(post.url, '/api/uploads?conversationId=c_img');
  assert.deepEqual(post.body, { path: '/data/gen.png' });
  await sleep(10);
  assert.equal(r.files[0].status, 'ready');
  assert.equal(r.files[0].id, 'u_9');
  assert.equal(state.toasts.at(-1).message, 'Added as reference.');
});
