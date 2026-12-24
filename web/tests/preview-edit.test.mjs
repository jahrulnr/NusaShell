// The preview's edit mode is keyed by the preview: a replaced preview
// never mounts with the previous file's editing flag, and the footer's
// actions carry icon-button affordances (aria-label + tooltip) for
// phones.
import { installDOM, doc, Ev, Element } from './dom.mjs';
installDOM();
globalThis.HTMLElement = Element;
import { calls, mockApi, sleep } from './env.mjs';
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
const { openPreview, FilePreview } = await import('../components/preview.js');

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const click = (el) => { const e = new Ev('click', { bubbles: true }); e.button = 0; el.dispatchEvent(e); };
const byLabel = (root, label) => [...root.querySelectorAll('[aria-label]')]
  .find((el) => el.getAttribute('aria-label') === label);

const URL_A = '/api/files?path=%2Fw%2Fa.txt';
const URL_B = '/api/files?path=%2Fw%2Fb.txt';

beforeEach(() => {
  doc.body.innerHTML = '';
  state.preview = null;
  state.toasts = [];
  state.pendingReferences = {};
  state.lastRoomId = '';
  state.route = { view: 'chat', id: 'c_room' };
  state.rooms = {};
  mockApi({
    'GET /api/files': () => new Response('# note\n', { status: 200, headers: { 'content-type': 'text/markdown' } }),
    'GET /api/fs/text': [200, { path: '/w/a.txt', text: 'one\ntwo\n', digest: 'd1' }],
  });
});

test('a replaced preview does not inherit the previous file\'s editing state', async () => {
  openPreview(URL_A, 'a.txt', 0, null, null, { path: '/w/a.txt' });
  const pv = mount(html`<${FilePreview} />`);
  try {
    // Open the editor for a.txt.
    let editBtn = null;
    for (let i = 0; i < 200 && !(editBtn = byLabel(pv, 'Edit')); i++) await sleep(5);
    assert.ok(editBtn, 'the Edit action never rendered');
    click(editBtn);
    for (let i = 0; i < 200 && !pv.querySelector('textarea'); i++) await sleep(5);
    assert.ok(pv.querySelector('textarea'), 'the editor never mounted');

    // b.txt replaces the preview — still editable, but not `now`: it must
    // show the preview, not an editor it never asked for.
    openPreview(URL_B, 'b.txt', 0, null, null, { path: '/w/b.txt' });
    await sleep(30);
    assert.equal(pv.querySelector('textarea'), null, 'the new preview mounted the old editing state');
    for (let i = 0; i < 200 && !byLabel(pv, 'Edit'); i++) await sleep(5);
    assert.ok(byLabel(pv, 'Edit'), 'the Edit action is missing on the new preview');
    // The editor for b.txt was never asked for its text.
    const textReads = calls.filter((c) => c.url.includes('/api/fs/text'));
    assert.equal(textReads.length, 1, `the replaced preview read text ${textReads.length} times`);
  } finally {
    unmount(pv);
  }
});

test('the footer actions carry icon-button labels for phones', async () => {
  openPreview(URL_A, 'a.txt', 0, null, null, { path: '/w/a.txt' });
  const pv = mount(html`<${FilePreview} />`);
  try {
    for (let i = 0; i < 200 && !byLabel(pv, 'Edit'); i++) await sleep(5);
    for (const label of ['Edit', 'Open original', 'Download']) {
      const el = byLabel(pv, label);
      assert.ok(el, `the footer has no "${label}" action`);
      assert.equal(el.getAttribute('title'), label, `"${label}" lost its tooltip`);
      // The text label hides below sm; the icon carries the meaning.
      const hidden = [...el.querySelectorAll('span')].find((s) => (s.getAttribute('class') || '').includes('hidden'));
      assert.ok(hidden, `"${label}" shows text on phones`);
    }
  } finally {
    unmount(pv);
  }
});

test('an unreadable file offers Download but no Open original', async () => {
  mockApi({
    'GET /api/files': () => new Response(new Uint8Array([0x50, 0x4b, 0x03, 0x04, 0x00, 0x00, 0x00]), {
      status: 200,
      headers: { 'content-type': 'application/zip' },
    }),
  });
  openPreview('/api/files?path=%2Fw%2Fa.zip', 'a.zip', 0, null, null, { path: '/w/a.zip' });
  const pv = mount(html`<${FilePreview} />`);
  try {
    // The error state renders the message; the footer keeps Download only.
    for (let i = 0; i < 200 && !pv.textContent.includes('no preview'); i++) await sleep(5);
    assert.ok(pv.textContent.includes('This file is not text, so there is no preview. Download it instead.'), pv.textContent);
    assert.ok(byLabel(pv, 'Download'), 'the error state lost its Download action');
    assert.ok(!byLabel(pv, 'Open original'), 'the error state still offers Open original');
  } finally {
    unmount(pv);
  }
});

test('a ready preview keeps both Open original and Download', async () => {
  openPreview(URL_A, 'a.txt', 0, null, null, { path: '/w/a.txt' });
  const pv = mount(html`<${FilePreview} />`);
  try {
    for (let i = 0; i < 200 && !byLabel(pv, 'Open original'); i++) await sleep(5);
    assert.ok(byLabel(pv, 'Open original'), 'the ready state lost Open original');
    assert.ok(byLabel(pv, 'Download'), 'the ready state lost Download');
  } finally {
    unmount(pv);
  }
});
