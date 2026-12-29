// The preview picks its viewer off the file routes' X-Viewer-Kind header —
// the one kind rule the document page shares — so a CSV previews as the
// same table, HTML as its source, and office or unsupported files get
// their message plus the download the footer already offers. "Open in
// browser" appears only when the preview names a saved thread's file.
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
const text = (root) => root.textContent || '';

const fileRes = (kind, body, type = 'application/octet-stream') => new Response(body, {
  status: 200,
  headers: { 'content-type': type, 'x-viewer-kind': kind, 'content-length': String(body.length) },
});

const CONV_URL = '/api/conversations/c1/files?path=%2Fw%2Fa.csv';
const DRAFT_URL = '/api/files?workspace=%2Fw&path=%2Fw%2Fa.csv';

beforeEach(() => {
  doc.body.innerHTML = '';
  state.preview = null;
  state.toasts = [];
  state.pendingReferences = {};
  state.lastRoomId = '';
  state.route = { view: 'chat', id: 'c1' };
  state.rooms = { c1: { id: 'c1', pane: null, paneLast: null } };
  calls.length = 0;
});

test('a CSV previews as the table the document page shows', async () => {
  mockApi({ 'GET /api/conversations/c1/files': () => fileRes('table', 'name,age\nAna,3\nBo,5\n', 'text/csv') });
  openPreview(CONV_URL, 'a.csv');
  const pv = mount(html`<${FilePreview} />`);
  try {
    for (let i = 0; i < 200 && !pv.querySelector('.csv-table'); i++) await sleep(5);
    assert.ok(pv.querySelector('.csv-table'), 'the CSV table never rendered');
    assert.ok(text(pv).includes('Ana'), 'the table rows are missing');
    assert.equal(pv.querySelector('[aria-label="Find in table"]') !== null, true, 'the find box is missing');
  } finally { unmount(pv); }
});

test('an HTML file previews as its source text', async () => {
  mockApi({ 'GET /api/conversations/c1/files': () => fileRes('html', '<h1>Hi</h1>\n', 'text/html') });
  openPreview('/api/conversations/c1/files?path=%2Fw%2Fa.html', 'a.html');
  const pv = mount(html`<${FilePreview} />`);
  try {
    for (let i = 0; i < 200 && !text(pv).includes('<h1>Hi</h1>'); i++) await sleep(5);
    assert.ok(text(pv).includes('<h1>Hi</h1>'), 'the HTML source never rendered as text');
    assert.equal(pv.querySelector('.csv-table'), null);
  } finally { unmount(pv); }
});

test('an office file shows its message and the download, not a viewer', async () => {
  mockApi({ 'GET /api/conversations/c1/files': () => fileRes('office', 'PK\x03\x04', 'application/vnd.openxmlformats-officedocument.wordprocessingml.document') });
  openPreview('/api/conversations/c1/files?path=%2Fw%2Fa.docx', 'a.docx');
  const pv = mount(html`<${FilePreview} />`);
  try {
    for (let i = 0; i < 200 && !text(pv).includes('no viewer here yet'); i++) await sleep(5);
    assert.ok(text(pv).includes('This Word, Excel, or PowerPoint file has no viewer here yet. Download it to open it.'));
    assert.ok(byLabel(pv, 'Download'), 'the download action is missing');
    assert.equal(pv.querySelector('.csv-table'), null);
  } finally { unmount(pv); }
});

test('an unsupported file shows its message and the download', async () => {
  mockApi({ 'GET /api/conversations/c1/files': () => fileRes('unsupported', '\x00\x01\x02', 'application/x-weird') });
  openPreview('/api/conversations/c1/files?path=%2Fw%2Fa.bin', 'a.bin');
  const pv = mount(html`<${FilePreview} />`);
  try {
    for (let i = 0; i < 200 && !text(pv).includes('no viewer for this kind'); i++) await sleep(5);
    assert.ok(text(pv).includes('There is no viewer for this kind of file. Download it to open it.'));
    assert.ok(byLabel(pv, 'Download'), 'the download action is missing');
  } finally { unmount(pv); }
});

test('Open in browser posts the path form and brings the Browser pane forward', async () => {
  mockApi({
    'GET /api/conversations/c1/files': () => fileRes('table', 'name\nAna\n', 'text/csv'),
    'POST /api/conversations/c1/browser/tabs': [201, { data: { open: true, page: { url: '/w/a.csv', file: '/w/a.csv' } } }],
  });
  openPreview(CONV_URL, 'a.csv');
  const pv = mount(html`<${FilePreview} />`);
  try {
    let btn = null;
    for (let i = 0; i < 200 && !(btn = byLabel(pv, 'Open in browser')); i++) await sleep(5);
    assert.ok(btn, 'the Open in browser action never rendered');
    click(btn);
    await until(() => state.rooms.c1.pane === 'browser');
    const post = calls.find((c) => c.method === 'POST' && c.url.endsWith('/browser/tabs'));
    assert.ok(post, 'the tabs route was never called');
    assert.deepEqual(post.body, { path: '/w/a.csv', reuse: true });
    assert.equal(state.rooms.c1.paneLast, 'browser');
  } finally { unmount(pv); }
});

test('a draft room\'s place-scoped preview offers no Open in browser', async () => {
  mockApi({ 'GET /api/files': () => fileRes('table', 'name\nAna\n', 'text/csv') });
  state.rooms = {};
  openPreview(DRAFT_URL, 'a.csv');
  const pv = mount(html`<${FilePreview} />`);
  try {
    for (let i = 0; i < 200 && !pv.querySelector('.csv-table'); i++) await sleep(5);
    assert.ok(pv.querySelector('.csv-table'), 'the table never rendered');
    assert.equal(byLabel(pv, 'Open in browser'), undefined, 'a draft offered the browser action');
  } finally { unmount(pv); }
});

test('a blob preview keeps the content-type check and offers no browser action', async () => {
  // A blob: URL has no file route behind it: no X-Viewer-Kind arrives, so
  // the content type alone picks the viewer — and there is no thread file
  // to send to the browser. The env's fetch has no blob: route, so the
  // preview errors; the footer must still offer no browser action.
  mockApi({});
  openPreview('blob:mock', 'note.md');
  const pv = mount(html`<${FilePreview} />`);
  try {
    for (let i = 0; i < 200 && !text(pv).includes('note.md'); i++) await sleep(5);
    assert.equal(byLabel(pv, 'Open in browser'), undefined);
  } finally { unmount(pv); }
});

async function until(ok) {
  for (let i = 0; i < 200; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail('timed out waiting');
}
