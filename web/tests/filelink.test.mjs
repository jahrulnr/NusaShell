// Local file links in rendered Markdown open the preview overlay at their
// editor line on every surface, instead of leaving the app for raw text.
import './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test, beforeEach } from 'node:test';
import assert from 'node:assert/strict';
import { mockApi, sleep } from './env.mjs';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, emit } = await import('../lib/store.js');
const { openFileLink, openPreview, FilePreview } = await import('../components/preview.js');
const { Markdown } = await import('../components/transcript.js');
const { MdEditor } = await import('../components/mdeditor.js');

beforeEach(() => {
  state.preview = null;
  state.route = { view: 'home' };
  state.toasts = [];
});

function mount(vnode) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(vnode, host);
  return host;
}

function unmount(host) {
  render(null, host);
  host.remove();
}

// click dispatches the primary-button click a browser sends; the shim's
// event object has no button field of its own.
function click(el) {
  const e = new Ev('click', { bubbles: true });
  e.button = 0;
  el.dispatchEvent(e);
  return e;
}

// until waits, bounded, for the rendered state a check reads.
async function until(check, ms = 2000) {
  for (let t = 0; t < ms; t += 20) {
    const found = check();
    if (found) return found;
    await sleep(20);
  }
  return check();
}

function clearPreview(host) {
  state.preview = null;
  emit();
  unmount(host);
}

test('openFileLink strips the editor position and keeps the room file endpoint', () => {
  const a = doc.createElement('a');
  a.setAttribute('href', '/api/conversations/c1/files?path=web%2Fa.go%3A12');
  a.setAttribute('data-file', 'web/a.go:12');
  const e = new Ev('click', { bubbles: true });
  e.button = 0;
  e.target = a;
  assert.equal(openFileLink(e), true);
  assert.equal(e.defaultPrevented, true);
  assert.equal(state.preview?.url, '/api/conversations/c1/files?path=web%2Fa.go');
  assert.equal(state.preview?.name, 'a.go');
  assert.equal(state.preview?.line, 12);

  const plain = doc.createElement('a');
  plain.setAttribute('href', '/api/files?path=x');
  plain.setAttribute('data-file', 'x');
  const e2 = new Ev('click', { bubbles: true });
  e2.button = 0;
  e2.target = plain;
  assert.equal(openFileLink(e2), true);
  assert.equal(state.preview?.url, '/api/files?path=x');
  assert.equal(state.preview?.line, 0);
});

test('a transcript file link opens the room file preview at its line', async () => {
  state.route = { view: 'chat', id: 'c1' };
  const host = mount(html`<${Markdown} room=${{ id: 'c1' }} text="[c.go:7](web/c.go:7)" />`);
  try {
    const a = await until(() => host.querySelector('a[data-file]'));
    assert.ok(a, 'the transcript renders the local file link');
    assert.equal(a.getAttribute('href'), '/api/conversations/c1/files?path=web%2Fc.go%3A7');
    click(a);
    assert.equal(state.preview?.url, '/api/conversations/c1/files?path=web%2Fc.go');
    assert.equal(state.preview?.name, 'c.go');
    assert.equal(state.preview?.line, 7);
  } finally {
    clearPreview(host);
  }
});

test('the markdown editor Preview surface opens a file link in the overlay', async () => {
  const host = mount(html`<${MdEditor} value="[d.go:3](web/d.go:3)" onInput=${() => {}} />`);
  try {
    const tab = await until(() => [...host.querySelectorAll('[role="tab"]')].find((b) => b.textContent === 'Preview'));
    assert.ok(tab, 'the editor has a Preview tab');
    click(tab);
    const a = await until(() => host.querySelector('a[data-file]'));
    assert.ok(a, 'Preview renders the local file link');
    click(a);
    assert.equal(state.preview?.url, '/api/files?path=web%2Fd.go');
    assert.equal(state.preview?.name, 'd.go');
    assert.equal(state.preview?.line, 3);
  } finally {
    clearPreview(host);
  }
});

test('the preview marks the requested line and names it in the title', async () => {
  mockApi({
    'GET /api/conversations/c1/files': () => new Response('one\ntwo\nthree\nfour\n', {
      status: 206,
      headers: { 'content-type': 'text/plain' },
    }),
  });
  state.preview = { url: '/api/conversations/c1/files?path=%2Fw%2Fa.go', name: 'a.go', line: 3, key: 1, back: [] };
  const host = mount(html`<${FilePreview} />`);
  try {
    const row = await until(() => host.querySelector('[data-selected]'));
    assert.ok(row, 'the requested row is marked');
    assert.equal(row.textContent, '3three');
    assert.ok(row.classList.contains('border-accent'), 'the row carries the accent boundary');
    const title = host.querySelector('dialog h2')?.textContent || '';
    assert.ok(title.includes('line 3'), 'the title names the requested line');
  } finally {
    clearPreview(host);
  }
});

test('a line past the loaded file says so instead of marking nothing', async () => {
  mockApi({
    'GET /api/conversations/c1/files': () => new Response('one\ntwo\nthree\nfour\n', {
      status: 206,
      headers: { 'content-type': 'text/plain' },
    }),
  });
  state.preview = { url: '/api/conversations/c1/files?path=%2Fw%2Fa.go', name: 'a.go', line: 99, key: 1, back: [] };
  const host = mount(html`<${FilePreview} />`);
  try {
    const seen = await until(() => host.textContent.includes('past the end of the file'));
    assert.equal(seen, true);
    assert.equal(host.querySelector('[data-selected]'), null, 'no row is marked beyond the end');
    assert.ok(host.textContent.includes('Line 99 is past the end of the file (4 lines).'));
  } finally {
    clearPreview(host);
  }
});

test('Back returns to the preview a nested file link was opened over', async () => {
  mockApi({
    'GET /api/files': () => new Response('text\n', {
      status: 206,
      headers: { 'content-type': 'text/plain' },
    }),
  });
  openPreview('/api/files?path=one.txt', 'one.txt');
  openPreview('/api/files?path=two.txt', 'two.txt');
  const host = mount(html`<${FilePreview} />`);
  try {
    const back = await until(() => [...host.querySelectorAll('dialog footer button')].find((b) => b.textContent.includes('one.txt')));
    assert.ok(back, 'the footer offers Back to the first preview');
    click(back);
    await until(() => state.preview?.name === 'one.txt');
    assert.equal(state.preview?.url, '/api/files?path=one.txt');
    assert.deepEqual(state.preview?.back, []);
  } finally {
    clearPreview(host);
  }
});
