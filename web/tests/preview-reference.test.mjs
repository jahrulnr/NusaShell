// #355: the file preview footer carries "Reference in message" when the
// preview was opened with a reference candidate — the same action the
// attachment menu offers. Without a candidate (a diagram, a pending
// upload's blob) the button is not rendered. A click queues the candidate
// for the open room's composer and closes the popup; a refusal keeps it
// open with the toast's reason.
import { installDOM, doc, Ev, Element } from './dom.mjs';
installDOM();
globalThis.HTMLElement = Element;
import { mockApi, sleep } from './env.mjs';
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
const { openPreview, openDiagram, FilePreview } = await import('../components/preview.js');

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const click = (el) => { const e = new Ev('click', { bubbles: true }); e.button = 0; el.dispatchEvent(e); return e; };
const refButton = (host) => [...host.querySelectorAll('button')].find((b) => (b.textContent || '').includes('Reference in message')) || null;

const CANDIDATE = { kind: 'file', id: '/w/repo/docs/note.md', name: 'note.md', detail: 'docs/note.md' };
const URL_ = '/api/files?path=%2Fw%2Frepo%2Fdocs%2Fnote.md';

beforeEach(() => {
  doc.body.innerHTML = '';
  state.preview = null;
  state.toasts = [];
  state.pendingReferences = {};
  state.lastRoomId = '';
  state.route = { view: 'chat', id: 'c_room' };
  state.rooms = {};
  mockApi({ 'GET /api/files': () => new Response('# note\n', { status: 200, headers: { 'content-type': 'text/markdown' } }) });
});

test('a preview opened with a candidate shows Reference in message in the footer', async () => {
  openPreview(URL_, 'note.md', 0, null, CANDIDATE);
  const pv = mount(html`<${FilePreview} />`);
  try {
    const btn = await (async () => {
      for (let i = 0; i < 100 && !refButton(pv); i++) await sleep(5);
      return refButton(pv);
    })();
    assert.ok(btn, 'the footer has no Reference in message action');
    // It sits between Open original and Download, like the other actions —
    // the footer's own children are in order.
    const footer = pv.querySelector('footer');
    assert.ok(footer, 'the dialog has no footer');
    const labels = [...footer.children].map((el) => (el.textContent || '').trim());
    const at = labels.findIndex((t) => t.includes('Reference in message'));
    assert.ok(at > 0 && labels[at - 1].includes('Open original'), `Open original should precede it, got: ${JSON.stringify(labels)}`);
    assert.ok(labels[at + 1]?.includes('Download'), `Download should follow it, got: ${JSON.stringify(labels)}`);
  } finally {
    unmount(pv);
  }
});

test('a preview opened without a candidate has no Reference in message action', async () => {
  // A diagram carries no URL and no candidate — the footer must not offer
  // the action for it.
  openDiagram('graph TD\n  A-->B');
  const pv = mount(html`<${FilePreview} />`);
  try {
    for (let i = 0; i < 100 && !pv.textContent.includes('Diagram'); i++) await sleep(5);
    assert.equal(refButton(pv), null, 'a candidate-less preview must not offer the action');
  } finally {
    unmount(pv);
  }
});

test('clicking Reference in message queues the candidate and closes the popup', async () => {
  openPreview(URL_, 'note.md', 0, null, CANDIDATE);
  const pv = mount(html`<${FilePreview} />`);
  try {
    let btn = null;
    for (let i = 0; i < 100 && !(btn = refButton(pv)); i++) await sleep(5);
    assert.ok(btn, 'the footer action never rendered');
    click(btn);
    assert.deepEqual(state.pendingReferences['c_room'], [CANDIDATE], 'the click queued the preview\'s candidate');
    assert.equal(state.preview, null, 'the popup stayed open after a successful reference');
  } finally {
    unmount(pv);
  }
});
