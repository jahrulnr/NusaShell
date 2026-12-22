// #353: the collapsed tool group's image strip hugs the picture — the
// frame is the image's own box plus its border. The strip img keeps a
// fixed thumbnail height (h-12) and an absolute max-width (max-w-24): a
// percentage inside max-width is cyclic against the frame it sizes, so
// intrinsic sizing ignores it and the frame stretches past the picture.
import { installDOM, doc, Element } from './dom.mjs';
installDOM();
globalThis.HTMLElement = Element;
import { mockApi } from './env.mjs';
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
const { ToolMedia, Attachments } = await import('../components/media.js');

const wide = {
  uri: 'file:///data/conversations/c_room/tool-output/shot-wide.jpg',
  name: 'shot-wide.jpg',
  mediaType: 'image/jpeg',
  modality: 'image',
};

beforeEach(() => {
  doc.body.innerHTML = '';
  state.toasts = [];
  state.rooms = {};
  mockApi({ 'GET /api/commands': { data: [] }, 'GET /api/references': { items: [] } });
});

test('a strip-size image frame is sized by the picture, not the container', () => {
  const r = room('c_room');
  r.id = r.key;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ToolMedia} room=${r} list=${[wide]} size="strip" />`, host);

  const wrap = host.querySelector('[data-reference-kind="file"]');
  assert.ok(wrap, 'the strip image is a reference source');
  const img = wrap.querySelector('img');
  assert.ok(img, 'the strip renders the image, not a chip');
  const frame = img.closest('button');
  assert.ok(frame, 'the image sits in its bordered frame');

  // The owner sees a 48px-tall thumbnail capped at 6rem wide; the cap must
  // be an absolute length — a min(…,100%) percentage is cyclic against the
  // frame and lets the frame size itself past the picture.
  assert.ok(img.className.includes('h-12'), `strip img keeps its fixed height, got: ${img.className}`);
  assert.ok(img.className.includes('max-w-24'), `strip img keeps its absolute width cap, got: ${img.className}`);
  assert.ok(!img.className.includes('100%'), `strip img max-width must not be container-relative, got: ${img.className}`);
  assert.ok(img.className.includes('object-cover'), `the picture fills its box, got: ${img.className}`);

  // The frame wraps the image box: block, bordered, clipped — nothing that
  // can stretch it past the picture.
  for (const cls of ['relative', 'block', 'border', 'overflow-hidden']) {
    assert.ok(frame.className.includes(cls), `frame keeps ${cls}, got: ${frame.className}`);
  }
  render(null, host); host.remove();
});

test('a message-size image frame is sized by the picture, not the container', () => {
  const r = room('c_room');
  r.id = r.key;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Attachments} room=${r} list=${[wide]} />`, host);

  const wrap = host.querySelector('[data-reference-kind="file"]');
  assert.ok(wrap, 'the message image is a reference source');
  const img = wrap.querySelector('img');
  assert.ok(img, 'the message renders the image, not a chip');
  const frame = img.closest('button');
  assert.ok(frame, 'the image sits in its bordered frame');

  // Same cyclic max-width defect as the strip: h-28 pins the height, and a
  // min(…,100%) cap is ignored during intrinsic sizing, so the frame sized
  // itself past the picture. The cap must be an absolute length.
  assert.ok(img.className.includes('h-28'), `message img keeps its fixed height, got: ${img.className}`);
  assert.ok(img.className.includes('max-w-56'), `message img keeps its absolute width cap, got: ${img.className}`);
  assert.ok(!img.className.includes('100%'), `message img max-width must not be container-relative, got: ${img.className}`);
  assert.ok(img.className.includes('object-cover'), `the picture fills its box, got: ${img.className}`);

  for (const cls of ['relative', 'block', 'border', 'overflow-hidden']) {
    assert.ok(frame.className.includes(cls), `frame keeps ${cls}, got: ${frame.className}`);
  }
  render(null, host); host.remove();
});
