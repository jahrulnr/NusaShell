// The studio intake rule: what a dropped or attached file becomes in a
// studio room's draft — a reference attachment, a prompt mention, or a
// refusal with the exact words the owner reads. Chat rooms keep their
// routing: OS files attach, named selections reference.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { STUDIO_ACCEPTS, mediaKindOf, intakeFor } from '../lib/studio-intake.js';

const chatRoom = { id: 'c1', info: { runtime: 'harness', providerId: 'p', modelId: 'm' } };
const imageRoom = { id: 's1', info: { runtime: 'studio', studio: 'image' } };
const videoRoom = { id: 's2', info: { runtime: 'studio', studio: 'video' } };
const speechRoom = { id: 's3', info: { runtime: 'studio', studio: 'speech' } };
const musicRoom = { id: 's4', info: { runtime: 'studio', studio: 'music' } };
// A fresh room carries the composer's mode instead of server info.
const freshImageRoom = { studio: 'image' };

const VISION = { inputs: ['text', 'image'], held: 0 };
const TEXT_ONLY = { inputs: ['text'], held: 0 };

const osFile = (mediaType, name) => ({ kind: 'files', mediaType, name });
const paneRow = (name, path) => ({ kind: 'file', name, path: path || '/w/' + name });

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

test('an image studio attaches an image file', () => {
  assert.deepEqual(intakeFor(imageRoom, osFile('image/png', 'a.png'), VISION), { action: 'attach' });
  assert.deepEqual(intakeFor(freshImageRoom, paneRow('b.webp'), VISION), { action: 'attach' });
});

test('an image studio refuses a non-image file with the exact words', () => {
  const verdict = intakeFor(imageRoom, osFile('application/pdf', 'spec.pdf'), VISION);
  assert.equal(verdict.action, 'refuse');
  assert.equal(verdict.message, 'An image studio takes image files as references.');
});

test('an image studio checks the model inputs before the file kind', () => {
  const verdict = intakeFor(imageRoom, osFile('image/png', 'a.png'), TEXT_ONLY);
  assert.equal(verdict.action, 'refuse');
  assert.equal(verdict.message, 'This image model makes images from text only.');
});

test('a video studio attaches audio and frames', () => {
  assert.deepEqual(intakeFor(videoRoom, osFile('audio/wav', 'score.wav'), VISION), { action: 'attach' });
  assert.deepEqual(intakeFor(videoRoom, paneRow('first.png'), { inputs: VISION.inputs, held: 0 }), { action: 'attach' });
  assert.deepEqual(intakeFor(videoRoom, paneRow('last.png'), { inputs: VISION.inputs, held: 1 }), { action: 'attach' });
});

test('a video studio refuses a third image', () => {
  const verdict = intakeFor(videoRoom, osFile('image/png', 'third.png'), { inputs: VISION.inputs, held: 2 });
  assert.equal(verdict.action, 'refuse');
  assert.equal(verdict.message, 'A video takes a first frame and a last frame, at most two images.');
});

test('a video studio refuses a video file', () => {
  const verdict = intakeFor(videoRoom, osFile('video/mp4', 'clip.mp4'), VISION);
  assert.equal(verdict.action, 'refuse');
  assert.equal(verdict.message, 'A video studio takes image frames and audio only.');
});

test('a music studio attaches one reference image', () => {
  assert.deepEqual(intakeFor(musicRoom, osFile('image/png', 'cover.png'), VISION), { action: 'attach' });
  assert.deepEqual(intakeFor(musicRoom, paneRow('style.webp'), { inputs: VISION.inputs, held: 0 }), { action: 'attach' });
});

test('a music studio refuses a second image, a non-image, and a text-only model', () => {
  const second = intakeFor(musicRoom, osFile('image/png', 'b.png'), { inputs: VISION.inputs, held: 1 });
  assert.equal(second.action, 'refuse');
  assert.equal(second.message, 'A music studio takes one reference image.');
  const audio = intakeFor(musicRoom, osFile('audio/mpeg', 'loop.mp3'), VISION);
  assert.equal(audio.action, 'refuse');
  assert.equal(audio.message, 'A music studio takes an image file as a reference.');
  const textOnly = intakeFor(musicRoom, osFile('image/png', 'a.png'), TEXT_ONLY);
  assert.equal(textOnly.action, 'refuse');
  assert.equal(textOnly.message, 'This music model makes music from text only.');
});

test('a speech studio refuses every file', () => {
  for (const item of [osFile('image/png', 'a.png'), paneRow('notes.txt'), osFile('', 'voice.mp3')]) {
    const verdict = intakeFor(speechRoom, item, VISION);
    assert.equal(verdict.action, 'refuse');
    assert.equal(verdict.message, 'A speech studio takes text only.');
  }
});

test('a studio room refuses a folder drop but takes mentions', () => {
  const folder = intakeFor(imageRoom, { kind: 'folder', name: 'src', path: '/w/src' }, VISION);
  assert.equal(folder.action, 'refuse');
  assert.equal(folder.message, 'Drop a file, not a folder.');
  for (const kind of ['conversation', 'project', 'ticket']) {
    assert.deepEqual(intakeFor(videoRoom, { kind, name: 'x', id: '1' }, VISION), { action: 'reference' });
  }
});

test('a chat room attaches OS files and references named selections', () => {
  assert.deepEqual(intakeFor(chatRoom, osFile('image/png', 'a.png'), {}), { action: 'attach' });
  assert.deepEqual(intakeFor(chatRoom, paneRow('a.png'), {}), { action: 'reference' });
  assert.deepEqual(intakeFor(chatRoom, { kind: 'folder', name: 'src', path: '/w/src' }, {}), { action: 'reference' });
  assert.deepEqual(intakeFor(chatRoom, { kind: 'ticket', name: '#12', id: '12' }, {}), { action: 'reference' });
});

test('a saved studio room attaches a Files-pane row — intake has no id rule', () => {
  // The room carries an id, the way every saved thread does: the old
  // !r.id gate is gone, so the pane's Attach and a row drop both attach.
  assert.equal(imageRoom.id, 's1');
  assert.deepEqual(intakeFor(imageRoom, paneRow('ref.png'), VISION), { action: 'attach' });
  assert.deepEqual(intakeFor(videoRoom, paneRow('score.wav'), VISION), { action: 'attach' });
});

test('STUDIO_ACCEPTS names each medium its file kinds', () => {
  assert.deepEqual(STUDIO_ACCEPTS, { image: ['image'], video: ['image', 'audio'], speech: [], music: ['image'] });
});
