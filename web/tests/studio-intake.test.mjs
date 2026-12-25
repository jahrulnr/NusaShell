// The studio intake and reference-evidence rule: what a dropped or attached
// file becomes in a studio room's draft, which positive evidence refuses it,
// and the exact notice copy the owner reads. Unknown evidence may stage;
// explicit refusal and positive/structural count excesses block.
import { test } from 'node:test';
import assert from 'node:assert/strict';

// The batch helper toasts through the store, whose emit schedules a frame;
// this file is otherwise DOM-free.
globalThis.requestAnimationFrame ??= (fn) => setTimeout(fn, 0);
import {
  classifyStudioReferences,
  intakeFileBatch,
  intakeFor,
  mediaKindOf,
  nextReferenceKey,
  referenceEvidence,
  referenceLimit,
  studioReferenceAvailable,
  studioReferenceCounts,
  studioReferenceNoticeLines,
} from '../lib/studio-intake.js';

const chatRoom = { id: 'c1', info: { runtime: 'harness', providerId: 'p', modelId: 'm' } };
const imageRoom = { id: 's1', info: { runtime: 'studio', studio: 'image' } };
const videoRoom = { id: 's2', info: { runtime: 'studio', studio: 'video' } };
const speechRoom = { id: 's3', info: { runtime: 'studio', studio: 'speech' } };
const musicRoom = { id: 's4', info: { runtime: 'studio', studio: 'music' } };
// A fresh room carries the composer's mode instead of server info.
const freshImageRoom = { studio: 'image' };

const osFile = (mediaType, name) => ({ kind: 'files', mediaType, name });
const paneRow = (name, path) => ({ kind: 'file', name, path: path || '/w/' + name });
const chip = (mediaType, name) => ({ mediaType, name });
const images = (n) => Array.from({ length: n }, (_, i) => chip('image/png', `image-${i + 1}.png`));
const state = (files = [], inputs = ['text', 'image', 'audio'], references = undefined) => ({ files, inputs, references });

test('mediaKindOf reads a MIME top level and application/pdf', () => {
  assert.equal(mediaKindOf('image/png'), 'image');
  assert.equal(mediaKindOf('audio/mpeg'), 'audio');
  assert.equal(mediaKindOf('video/mp4'), 'video');
  assert.equal(mediaKindOf('application/pdf'), 'pdf');
  assert.equal(mediaKindOf('text/plain'), 'text');
  assert.equal(mediaKindOf('application/octet-stream'), 'file');
});

test('mediaKindOf reads a name or path by extension', () => {
  assert.equal(mediaKindOf('a.PNG'), 'image');
  assert.equal(mediaKindOf('clip.mov'), 'video');
  assert.equal(mediaKindOf('notes.md'), 'text');
  assert.equal(mediaKindOf('song.flac'), 'audio');
  assert.equal(mediaKindOf('/w/dir/report.pdf'), 'pdf');
  assert.equal(mediaKindOf('no-extension'), 'file');
  // A relative path with a slash is not a media type.
  assert.equal(mediaKindOf('tmp/a.png'), 'image');
});

test('an image studio attaches an image file when evidence is unknown', () => {
  assert.deepEqual(intakeFor(imageRoom, osFile('image/png', 'a.png'), state()), { action: 'attach' });
  assert.deepEqual(intakeFor(freshImageRoom, paneRow('b.webp'), state([], ['text', 'image'])), { action: 'attach' });
  // An empty catalog modality list is undeclared evidence, not refusal.
  assert.deepEqual(intakeFor(imageRoom, osFile('image/png', 'a.png'), state([], [])), { action: 'attach' });
});

test('an image studio refuses a non-image file with the exact words', () => {
  const verdict = intakeFor(imageRoom, osFile('application/pdf', 'spec.pdf'), state());
  assert.equal(verdict.action, 'refuse');
  assert.equal(verdict.message, 'An image studio takes image files as references.');
});

test('an image studio refuses positive modality and endpoint refusals', () => {
  const catalog = intakeFor(imageRoom, osFile('image/png', 'a.png'), state([], ['text']));
  assert.equal(catalog.action, 'refuse');
  assert.equal(catalog.message, 'This image model does not take reference images.');
  const endpoint = intakeFor(imageRoom, osFile('image/png', 'a.png'), state([], ['text', 'image'], { image: { status: 'unsupported' } }));
  assert.equal(endpoint.action, 'refuse');
  assert.equal(endpoint.message, 'This image model does not take reference images.');
});

test('an image studio enforces a positive endpoint maximum before upload', () => {
  const report = { image: { status: 'supported', maxCount: 2 } };
  assert.deepEqual(intakeFor(imageRoom, osFile('image/png', 'c.png'), state(images(2), ['text', 'image'], report)), {
    action: 'refuse',
    message: 'This model accepts at most 2 reference images.',
  });
  assert.deepEqual(intakeFor(imageRoom, osFile('image/png', 'b.png'), state(images(1), ['text', 'image'], { image: { status: 'supported', maxCount: 1 } })), {
    action: 'refuse',
    message: 'This model accepts at most 1 reference image.',
  });
  // Zero is no known endpoint bound.
  assert.deepEqual(intakeFor(imageRoom, osFile('image/png', 'c.png'), state(images(2), ['text', 'image'], { image: { status: 'supported', maxCount: 0 } })), { action: 'attach' });
});

test('a video studio attaches audio and positional frames when evidence is unknown', () => {
  assert.deepEqual(intakeFor(videoRoom, osFile('audio/wav', 'score.wav'), state()), { action: 'attach' });
  assert.deepEqual(intakeFor(videoRoom, paneRow('first.png'), state()), { action: 'attach' });
  assert.deepEqual(intakeFor(videoRoom, paneRow('last.png'), state(images(1))), { action: 'attach' });
});

test('a video studio refuses a third image and a video file', () => {
  const third = intakeFor(videoRoom, osFile('image/png', 'third.png'), state(images(2)));
  assert.equal(third.action, 'refuse');
  assert.equal(third.message, 'A video takes a first frame and a last frame, at most two images.');
  const video = intakeFor(videoRoom, osFile('video/mp4', 'clip.mp4'), state());
  assert.equal(video.action, 'refuse');
  assert.equal(video.message, 'A video studio takes image frames and audio only.');
});

test('a video studio refuses roles and audio only on positive evidence', () => {
  const first = intakeFor(videoRoom, osFile('image/png', 'first.png'), state([], ['text', 'image', 'audio'], {
    firstFrame: { status: 'unsupported' }, lastFrame: { status: 'supported', maxCount: 1 },
  }));
  assert.equal(first.action, 'refuse');
  assert.equal(first.message, 'This video model does not take a first frame.');
  const second = intakeFor(videoRoom, osFile('image/png', 'last.png'), state(images(1), ['text', 'image', 'audio'], {
    firstFrame: { status: 'supported', maxCount: 1 }, lastFrame: { status: 'unsupported' },
  }));
  assert.equal(second.action, 'refuse');
  assert.equal(second.message, 'This video model does not take a last frame.');
  const audio = intakeFor(videoRoom, osFile('audio/wav', 'score.wav'), state([], ['text', 'image', 'audio'], {
    audio: { status: 'unsupported' },
  }));
  assert.equal(audio.action, 'refuse');
  assert.equal(audio.message, 'This video model does not take audio references.');
});

test('a video studio enforces a positive audio maximum', () => {
  const files = [chip('audio/wav', 'one.wav')];
  const verdict = intakeFor(videoRoom, osFile('audio/wav', 'two.wav'), state(files, ['text', 'image', 'audio'], {
    audio: { status: 'supported', maxCount: 1 },
  }));
  assert.deepEqual(verdict, { action: 'refuse', message: 'This model accepts at most 1 audio reference.' });
});

test('a music studio attaches one reference image and keeps its structural cap', () => {
  assert.deepEqual(intakeFor(musicRoom, osFile('image/png', 'cover.png'), state()), { action: 'attach' });
  assert.deepEqual(intakeFor(musicRoom, paneRow('style.webp'), state()), { action: 'attach' });
  const second = intakeFor(musicRoom, osFile('image/png', 'b.png'), state(images(1)));
  assert.equal(second.action, 'refuse');
  assert.equal(second.message, 'A music studio takes one reference image.');
  const audio = intakeFor(musicRoom, osFile('audio/mpeg', 'loop.mp3'), state());
  assert.equal(audio.action, 'refuse');
  assert.equal(audio.message, 'A music studio takes an image file as a reference.');
});

test('a speech studio refuses every file', () => {
  for (const item of [osFile('image/png', 'a.png'), paneRow('notes.txt'), osFile('', 'voice.mp3')]) {
    const verdict = intakeFor(speechRoom, item, state());
    assert.equal(verdict.action, 'refuse');
    assert.equal(verdict.message, 'A speech studio takes text only.');
  }
});

test('a studio room refuses a folder drop but takes mentions', () => {
  const folder = intakeFor(imageRoom, { kind: 'folder', name: 'src', path: '/w/src' }, state());
  assert.equal(folder.action, 'refuse');
  assert.equal(folder.message, 'Drop a file, not a folder.');
  for (const kind of ['conversation', 'project', 'ticket']) {
    assert.deepEqual(intakeFor(videoRoom, { kind, name: 'x', id: '1' }, state()), { action: 'reference' });
  }
});

test('a chat room attaches OS files and references named selections', () => {
  assert.deepEqual(intakeFor(chatRoom, osFile('image/png', 'a.png'), {}), { action: 'attach' });
  assert.deepEqual(intakeFor(chatRoom, paneRow('a.png'), {}), { action: 'reference' });
  assert.deepEqual(intakeFor(chatRoom, { kind: 'folder', name: 'src', path: '/w/src' }, {}), { action: 'reference' });
  assert.deepEqual(intakeFor(chatRoom, { kind: 'ticket', name: '#12', id: '12' }, {}), { action: 'reference' });
});

test('a saved studio room attaches a Files-pane row — intake has no id rule', () => {
  assert.equal(imageRoom.id, 's1');
  assert.deepEqual(intakeFor(imageRoom, paneRow('ref.png'), state()), { action: 'attach' });
  assert.deepEqual(intakeFor(videoRoom, paneRow('score.wav'), state()), { action: 'attach' });
});

test('reference counts follow positional frame roles and ignore annotations', () => {
  const files = [...images(3), chip('audio/wav', 'a.wav'), { pickId: 'p', mediaType: 'image/png', name: 'mark.png' }];
  assert.deepEqual(studioReferenceCounts('video', files), { image: 0, firstFrame: 1, lastFrame: 1, audio: 1, frames: 3 });
  assert.equal(nextReferenceKey('video', 'image', []), 'firstFrame');
  assert.equal(nextReferenceKey('video', 'image', images(1)), 'lastFrame');
  assert.equal(nextReferenceKey('video', 'audio', []), 'audio');
  assert.equal(nextReferenceKey('image', 'image', []), 'image');
});

test('reference evidence composes catalog refusal, endpoint status, and count shape', () => {
  assert.deepEqual(referenceEvidence('image', { inputs: [] }), { status: 'unknown', maxCount: 0 });
  assert.deepEqual(referenceEvidence('image', { inputs: ['text'] }), { status: 'unsupported', maxCount: 0 });
  assert.deepEqual(referenceEvidence('image', { inputs: ['text', 'image'], references: { image: { status: 'unsupported' } } }), { status: 'unsupported', maxCount: 0 });
  assert.deepEqual(referenceEvidence('image', { inputs: ['text', 'image'], references: { image: { status: 'supported', maxCount: 4 } } }), { status: 'supported', maxCount: 4 });
  // A malformed supported count is not positive evidence.
  assert.deepEqual(referenceEvidence('image', { inputs: ['image'], references: { image: { status: 'supported', maxCount: -1 } } }), { status: 'unknown', maxCount: 0 });
  assert.equal(referenceLimit('music', 'image', { inputs: ['image'], references: { image: { status: 'supported', maxCount: 4 } } }), 1);
  assert.equal(referenceLimit('image', 'image', { inputs: ['image'], references: { image: { status: 'supported', maxCount: 4 } } }), 4);
});

test('classifyStudioReferences splits unknown warnings from positive refusals and count excesses', () => {
  const videoFiles = [...images(1), chip('audio/wav', 'score.wav')];
  assert.deepEqual(classifyStudioReferences('video', videoFiles, { inputs: ['text', 'image', 'audio'] }), {
    unverified: ['firstFrame', 'audio'], blocked: [],
  });
  const unsupported = classifyStudioReferences('video', videoFiles, {
    inputs: ['text', 'image', 'audio'],
    references: { firstFrame: { status: 'unsupported' }, audio: { status: 'unsupported' } },
  });
  assert.deepEqual(unsupported.unverified, []);
  assert.deepEqual(unsupported.blocked, [
    { key: 'firstFrame', reason: 'unsupported', count: 1 },
    { key: 'audio', reason: 'unsupported', count: 1 },
  ]);
  const over = classifyStudioReferences('image', images(3), {
    inputs: ['text', 'image'], references: { image: { status: 'supported', maxCount: 2 } },
  });
  assert.deepEqual(over.blocked, [{ key: 'image', reason: 'over', count: 3, maxCount: 2 }]);
  // Music's wire maximum blocks even while endpoint evidence is unknown —
  // and it reads as the wire's shape, never as the model's own limit.
  assert.deepEqual(classifyStudioReferences('music', images(2), { inputs: ['text', 'image'] }).blocked, [
    { key: 'image', reason: 'over', count: 2, maxCount: 1, structural: true },
  ]);
  // A third video frame is structurally impossible even with unknown evidence.
  assert.deepEqual(classifyStudioReferences('video', images(3), { inputs: ['text', 'image'] }).blocked, [
    { key: 'frames', reason: 'over', count: 3, maxCount: 2, structural: true },
  ]);
  // Catalog text-only is positive refusal evidence even when endpoint evidence is absent.
  assert.deepEqual(classifyStudioReferences('image', images(1), { inputs: ['text'] }).blocked, [
    { key: 'image', reason: 'unsupported', count: 1 },
  ]);
});

test('an errored file holds no positional role while it awaits removal', () => {
  const failed = { ...chip('image/png', 'failed.png'), status: 'error' };
  const ready = chip('image/png', 'ready.png');
  const counts = studioReferenceCounts('video', [failed, ready]);
  assert.equal(counts.frames, 1, 'the errored image never reaches the wire, so it is not a frame');
  assert.equal(counts.firstFrame, 1, 'the surviving image is the first frame');
  assert.equal(counts.lastFrame, 0, 'nothing is mislabeled the last frame');
  // Intake reads the same counts: one more image joins as the last frame.
  assert.equal(nextReferenceKey('video', 'image', [failed, ready]), 'lastFrame');
  // An errored image in a music draft does not spend the one structural slot.
  assert.deepEqual(intakeFor(musicRoom, osFile('image/png', 'new.png'), state([{ ...chip('image/png', 'old.png'), status: 'error' }])), { action: 'attach' });
});

test('a structural music excess names the wire shape, not the model', () => {
  const classes = classifyStudioReferences('music', images(2), state().references ? {} : {});
  assert.deepEqual(classes.blocked, [{ key: 'image', reason: 'over', count: 2, maxCount: 1, structural: true }]);
  const lines = studioReferenceNoticeLines(classes);
  assert.equal(lines.length, 1);
  assert.equal(lines[0].text, 'A music generation carries at most one image reference; 2 are attached. Remove the extra references before sending.');
});

test('a file batch counts each accepted file for the next verdict and dedupes refusals', () => {
  const attached = [];
  const files = [
    { type: 'image/png', name: 'one.png' }, { type: 'image/png', name: 'two.png' },
    { type: 'image/png', name: 'three.png' }, { type: 'image/png', name: 'four.png' },
  ];
  const draft = { files: [] };
  const refused = intakeFileBatch(videoRoom, files,
    () => ({ files: draft.files, inputs: [], references: undefined }),
    (file) => { draft.files.push(chip(file.type, file.name)); attached.push(file.name); });
  assert.deepEqual(attached, ['one.png', 'two.png'], 'the first two images take the frame roles');
  assert.deepEqual(refused, ['A video takes a first frame and a last frame, at most two images.'],
    'two structural refusals collapse to one reason');
  // A batch refused for one positive-evidence reason repeats it no further.
  draft.files = [];
  const again = intakeFileBatch(imageRoom, [
    { type: 'image/png', name: 'a.png' }, { type: 'image/png', name: 'b.png' },
  ], () => ({ files: draft.files, inputs: ['text'], references: undefined }), () => {});
  assert.deepEqual(again, ['This image model does not take reference images.']);
});

test('reference notice lines use the exact two-class copy', () => {
  const lines = studioReferenceNoticeLines({
    unverified: ['firstFrame', 'audio'],
    blocked: [
      { key: 'lastFrame', reason: 'unsupported', count: 1 },
      { key: 'image', reason: 'over', count: 4, maxCount: 2 },
    ],
  });
  assert.deepEqual(lines, [
    { type: 'blocked', text: 'Not supported by this model: Last frame. Remove them before sending.' },
    { type: 'blocked', text: 'Too many for this model: Image references (4 attached; at most 2). Remove the extra references before sending.' },
    { type: 'unverified', text: 'Unverified for this model: First frame, Audio. The provider decides whether to accept them.' },
  ]);
  assert.deepEqual(studioReferenceNoticeLines({ unverified: [], blocked: [{ key: 'frames', reason: 'over', count: 3, maxCount: 2, structural: true }] }), [
    { type: 'blocked', text: 'A video carries at most two frame images; 3 are attached. Remove the extra references before sending.' },
  ]);
});

test('reference availability keeps unknown attachable and hides only positive refusal', () => {
  assert.equal(studioReferenceAvailable('image', { inputs: [] }), true);
  assert.equal(studioReferenceAvailable('image', { inputs: ['text', 'image'], references: { image: { status: 'unsupported' } } }), false);
  assert.equal(studioReferenceAvailable('video', {
    inputs: ['text', 'image', 'audio'],
    references: { firstFrame: { status: 'unsupported' }, lastFrame: { status: 'unsupported' } },
  }), true, 'audio remains unknown even when frames are refused');
  assert.equal(studioReferenceAvailable('video', {
    inputs: ['text'],
    references: {},
  }), false, 'a declared text-only catalog refuses every video reference modality');
  assert.equal(studioReferenceAvailable('speech', { inputs: [] }), false);
});
