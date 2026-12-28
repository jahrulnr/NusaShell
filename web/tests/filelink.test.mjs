// Local file links in rendered Markdown open the preview overlay at their
// editor line on every surface, instead of leaving the app for raw text.
import './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test, beforeEach } from 'node:test';
import assert from 'node:assert/strict';
import { mockApi, calls, sleep } from './env.mjs';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, emit } = await import('../lib/store.js');
const { openFileLink, openPreview, FilePreview } = await import('../components/preview.js');
const { Markdown } = await import('../components/transcript.js');
const { MdEditor } = await import('../components/mdeditor.js');
const { room } = await import('../lib/chat.js');
const { FilesPane } = await import('../components/filespane.js');
const { renderInto, disposeTree } = await import('../lib/markdown.js');
const { linkedFileURL } = await import('../lib/api.js');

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

// until waits, bounded, for the rendered state a check reads; a timeout
// fails the test rather than returning falsy for the next assert to trip
// over.
async function until(check, message = '', ms = 2000) {
  for (let t = 0; t < ms; t += 20) {
    const found = check();
    if (found) return found;
    await sleep(20);
  }
  assert.fail(message || 'timed out waiting');
}

function clearPreview(host) {
  state.preview = null;
  emit();
  unmount(host);
}

test('openFileLink strips the editor position and keeps the room file endpoint', async () => {
  mockApi({
    'GET /api/conversations/c1/files': { kind: 'file', path: '/w/web/a.go' },
    'GET /api/files': { kind: 'file', path: '/w/x' },
  });
  const a = doc.createElement('a');
  a.setAttribute('href', '/api/conversations/c1/files?path=web%2Fa.go%3A12');
  a.setAttribute('data-file', 'web/a.go:12');
  const e = new Ev('click', { bubbles: true });
  e.button = 0;
  e.target = a;
  assert.equal(openFileLink(e), true);
  assert.equal(e.defaultPrevented, true);
  await until(() => state.preview?.url === '/api/conversations/c1/files?path=%2Fw%2Fweb%2Fa.go');
  assert.equal(state.preview?.name, 'a.go');
  assert.equal(state.preview?.line, 12);
  // The resolve read asked the same endpoint with resolve=1.
  const resolve = calls.find((c) => c.url.includes('resolve=1'));
  assert.ok(resolve, 'the click resolved the link kind first');
  assert.ok(resolve.url.startsWith('/api/conversations/c1/files?'));

  const plain = doc.createElement('a');
  plain.setAttribute('href', '/api/files?path=x');
  plain.setAttribute('data-file', 'x');
  const e2 = new Ev('click', { bubbles: true });
  e2.button = 0;
  e2.target = plain;
  assert.equal(openFileLink(e2), true);
  await until(() => state.preview?.url === '/api/files?path=%2Fw%2Fx');
  assert.equal(state.preview?.line, 0);
});

test('a transcript file link opens the room file preview at its line', async () => {
  state.route = { view: 'chat', id: 'c1' };
  mockApi({ 'GET /api/conversations/c1/files': { kind: 'file', path: '/w/web/c.go' } });
  const host = mount(html`<${Markdown} room=${{ id: 'c1' }} text="[c.go:7](web/c.go:7)" />`);
  try {
    const a = await until(() => host.querySelector('a[data-file]'));
    assert.ok(a, 'the transcript renders the local file link');
    assert.equal(a.getAttribute('href'), '/api/conversations/c1/files?path=web%2Fc.go%3A7');
    click(a);
    await until(() => state.preview?.url === '/api/conversations/c1/files?path=%2Fw%2Fweb%2Fc.go');
    assert.equal(state.preview?.name, 'c.go');
    assert.equal(state.preview?.line, 7);
  } finally {
    clearPreview(host);
  }
});

test('the markdown editor Preview surface opens a file link in the overlay', async () => {
  mockApi({ 'GET /api/files': { kind: 'file', path: '/w/web/d.go' } });
  const host = mount(html`<${MdEditor} value="[d.go:3](web/d.go:3)" onInput=${() => {}} />`);
  try {
    const tab = await until(() => [...host.querySelectorAll('[role="tab"]')].find((b) => b.textContent === 'Preview'));
    assert.ok(tab, 'the editor has a Preview tab');
    click(tab);
    const a = await until(() => host.querySelector('a[data-file]'));
    assert.ok(a, 'Preview renders the local file link');
    click(a);
    await until(() => state.preview?.url === '/api/files?path=%2Fw%2Fweb%2Fd.go');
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

// ---------- folder links → the Files tab ----------

// A folder answer never opens the preview: the link's one pending
// navigation lands on the room's Files tab instead, listing the folder
// through the pane's normal flow.
const entry = (dir, name, kind = 'file') => ({
  name, path: dir + '/' + name, kind, size: 0, modifiedAt: '2024-01-01T00:00:00Z',
});
const listing = (table) => (call) => {
  const q = new URL(call.url, 'http://x').searchParams;
  const p = q.get('path');
  const all = table[p] || [];
  const hidden = q.get('hidden') === '1' || q.get('hidden') === 'true';
  const rows = all.filter((e) => hidden || !e.name.startsWith('.'));
  const off = Number(q.get('offset') || 0);
  const lim = Number(q.get('limit') || 500);
  const slice = rows.slice(off, off + lim);
  return [200, {
    path: p, parent: p.replace(/\/[^/]+$/, '') || '/', roots: [],
    entries: slice, total: rows.length, offset: off, limit: lim,
    hasMore: off + slice.length < rows.length,
  }];
};
const listCallsFor = (p) => calls.filter((c) => c.method === 'GET'
  && c.url.startsWith('/api/fs/list')
  && new URL(c.url, 'http://x').searchParams.get('path') === p);
const paneRoots = { status: 'ready', list: ['/w'], error: null, reload: () => {} };
const fileAnchor = (href, dataFile) => {
  const a = doc.createElement('a');
  a.setAttribute('href', href);
  a.setAttribute('data-file', dataFile);
  return a;
};
const primaryClick = (a) => {
  const e = new Ev('click', { bubbles: true });
  e.button = 0;
  e.target = a;
  return e;
};

test('a folder link switches the mounted Files tab to the folder and never previews', async () => {
  state.route = { view: 'chat', id: 'c_fnav' };
  const r = room('c_fnav');
  r.panes = { files: { path: '/w/old', hidden: false } };
  mockApi({
    'GET /api/conversations/c_fnav/files': { kind: 'folder', path: '/w/sub' },
    'GET /api/fs/list': listing({
      '/w/old': [entry('/w/old', 'old.txt')],
      '/w/sub': [entry('/w/sub', 'a.txt'), entry('/w/sub', 'b.txt')],
    }),
  });
  // A fresh vnode each draw: the pane is not a store subscriber, the chat
  // view around it is — the emit's re-render, done by hand.
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const draw = () => render(html`<${FilesPane} room=${r} place=${{ workspace: '/w' }} roots=${paneRoots} active=${true} />`, host);
  draw();
  try {
    // The kept folder decides first, the way a revisited tab does.
    await until(() => host.querySelector('[data-file-row="/w/old/old.txt"]'), 'the saved folder never listed');
    assert.equal(openFileLink(primaryClick(fileAnchor('/api/conversations/c_fnav/files?path=sub', 'sub'))), true);
    await until(() => r.filesNav !== undefined || r.pane === 'files', 'the folder navigation never landed');
    draw();
    await until(() => host.querySelector('[data-file-row="/w/sub/a.txt"]'), 'the linked folder never listed');
    assert.equal(host.querySelector('[data-file-row="/w/old/old.txt"]'), null, 'the old folder is gone');
    assert.equal(r.pane, 'files', 'the Files tab is the active pane');
    assert.equal(r.panes.files.path, '/w/sub', 'the kept view carries the linked folder');
    assert.equal(state.preview, null, 'a folder never opens the preview');
    assert.equal(listCallsFor('/w/old').length > 0, true, 'the saved folder listed before the link');
    // The only read the link made was the resolve — no file stream.
    const streams = calls.filter((c) => c.url.startsWith('/api/conversations/c_fnav/files') && !c.url.includes('resolve=1'));
    assert.equal(streams.length, 0, 'a folder link never streams the file endpoint');
  } finally {
    unmount(host);
    state.preview = null;
  }
});

test('a folder link landing before the pane mounts wins over the saved path', async () => {
  state.route = { view: 'chat', id: 'c_fnav2' };
  const r = room('c_fnav2');
  r.panes = { files: { path: '/w/old', hidden: false } };
  mockApi({
    'GET /api/conversations/c_fnav2/files': { kind: 'folder', path: '/w/sub' },
    'GET /api/fs/list': listing({
      '/w/old': [entry('/w/old', 'old.txt')],
      '/w/sub': [entry('/w/sub', 'a.txt')],
    }),
  });
  assert.equal(openFileLink(primaryClick(fileAnchor('/api/conversations/c_fnav2/files?path=sub', 'sub'))), true);
  await until(() => r.pane === 'files', 'the Files tab was never armed');
  const host = mount(html`<${FilesPane} room=${r} place=${{ workspace: '/w' }} roots=${paneRoots} active=${true} />`);
  try {
    await until(() => host.querySelector('[data-file-row="/w/sub/a.txt"]'), 'the linked folder never listed');
    assert.equal(listCallsFor('/w/old').length, 0, 'the saved folder never listed — the link won at mount');
    assert.equal(r.panes.files.path, '/w/sub');
    assert.equal(state.preview, null);
  } finally {
    unmount(host);
    state.preview = null;
  }
});

test('a folder link pinned to another thread navigates to its room', async () => {
  state.route = { view: 'chat', id: 'c_src' };
  mockApi({ 'GET /api/conversations/c_dst/files': { kind: 'folder', path: '/w/dst' } });
  const src = room('c_src');
  const dst = room('c_dst');
  assert.equal(openFileLink(primaryClick(fileAnchor('/api/conversations/c_dst/files?path=dst', 'dst'))), true);
  await until(() => dst.pane === 'files', 'the destination room never armed its Files tab');
  assert.equal(location.hash, '#/c/c_dst', 'the click navigated to the link\'s own room');
  assert.deepEqual(dst.filesNav, { path: '/w/dst' }, 'the pending navigation waits on the destination room');
  assert.notEqual(src.pane, 'files', 'the source room kept its own pane');
  assert.equal(state.preview, null);
});

test('a link the server cannot resolve toasts and never previews', async () => {
  state.route = { view: 'chat', id: 'c_err' };
  const r = room('c_err');
  mockApi({
    'GET /api/conversations/c_err/files': [404, { code: 'not_found', detail: 'The linked path is missing, unreadable, or outside the workspace folders.' }],
  });
  assert.equal(openFileLink(primaryClick(fileAnchor('/api/conversations/c_err/files?path=gone', 'gone'))), true);
  const toast = await until(() => state.toasts[0]);
  assert.ok(toast.message.startsWith('Could not open link: The linked path is missing'), `toast = ${toast.message}`);
  assert.equal(toast.kind, 'error');
  assert.equal(state.preview, null);
  assert.notEqual(r.pane, 'files');
  assert.equal(r.filesNav, undefined);
});

test('a slow resolve never lands over a newer click or another room', async () => {
  state.route = { view: 'chat', id: 'c_slow' };
  const slow = room('c_slow');
  let release;
  const gate = new Promise((res) => { release = res; });
  mockApi({
    'GET /api/conversations/c_slow/files': () => gate.then(() => ({ kind: 'folder', path: '/w/dirA' })),
    'GET /api/conversations/c_fast/files': { kind: 'file', path: '/w/fB.txt' },
  });
  assert.equal(openFileLink(primaryClick(fileAnchor('/api/conversations/c_slow/files?path=dirA', 'dirA'))), true);
  assert.equal(openFileLink(primaryClick(fileAnchor('/api/conversations/c_fast/files?path=fB.txt', 'fB.txt'))), true);
  await until(() => state.preview?.name === 'fB.txt', 'the newer file link never previewed');
  release();
  await sleep(30);
  assert.equal(state.preview?.name, 'fB.txt', 'the stale folder answer never replaced the newer preview');
  assert.equal(slow.filesNav, undefined, 'the stale folder never navigated its room');
  assert.notEqual(slow.pane, 'files');
  state.preview = null;
});

test('a resolve that lands after the route changed is dropped', async () => {
  state.route = { view: 'chat', id: 'c_gone' };
  const r = room('c_gone');
  let release;
  const gate = new Promise((res) => { release = res; });
  mockApi({
    'GET /api/conversations/c_gone/files': () => gate.then(() => ({ kind: 'folder', path: '/w/dir' })),
  });
  assert.equal(openFileLink(primaryClick(fileAnchor('/api/conversations/c_gone/files?path=dir', 'dir'))), true);
  // The owner navigated away while the read was out — no second click.
  state.route = { view: 'chat', id: 'c_elsewhere' };
  release();
  await sleep(30);
  assert.equal(r.filesNav, undefined, 'the late folder answer never navigated its room');
  assert.notEqual(r.pane, 'files');
  assert.equal(state.preview, null);
  assert.equal(state.toasts.length, 0, 'a dropped answer never toasts');
});

test('the preview keeps the link\'s place query and swaps only the path', async () => {
  state.route = { view: 'chat', id: 'c_keep' };
  mockApi({ 'GET /api/files': { kind: 'file', path: '/w/x.txt' } });
  assert.equal(openFileLink(primaryClick(fileAnchor('/api/files?path=x.txt', 'x.txt'))), true);
  await until(() => state.preview?.name === 'x.txt');
  const u = new URL(state.preview.url, 'http://x');
  assert.equal(u.pathname, '/api/files');
  assert.equal(u.searchParams.get('path'), '/w/x.txt', 'the preview opens the resolved absolute path');
  assert.equal(u.searchParams.get('conversationId'), 'c_keep', 'the room on screen stayed bound');
  assert.equal(u.searchParams.get('resolve'), null, 'resolve never reaches the preview');
  state.preview = null;
});

test('an unpinned link resolves against the room or draft on screen', async () => {
  state.route = { view: 'chat', id: 'c_place' };
  let seen = '';
  mockApi({
    'GET /api/files': (call) => { seen = call.url; return { kind: 'file', path: '/w/x.txt' }; },
  });
  assert.equal(openFileLink(primaryClick(fileAnchor('/api/files?path=x.txt', 'x.txt'))), true);
  await until(() => state.preview?.name === 'x.txt');
  assert.ok(seen.includes('resolve=1'), `resolve read = ${seen}`);
  assert.ok(seen.includes('conversationId=c_place'), `the room on screen bound the place: ${seen}`);
  state.preview = null;

  // A draft names its project instead of a conversation.
  state.route = { view: 'home' };
  state.newProjectId = 'proj_1';
  try {
    seen = '';
    assert.equal(openFileLink(primaryClick(fileAnchor('/api/files?path=y.txt', 'y.txt'))), true);
    await until(() => state.preview?.name === 'x.txt', 'the draft link never previewed');
    assert.ok(seen.includes('projectId=proj_1'), `the draft's project bound the place: ${seen}`);
    state.preview = null;
  } finally {
    state.newProjectId = '';
    state.preview = null;
  }
});

// ---------- links inside a previewed document (#475) ----------

test('linkedFileURL keeps the document route and place, drops download and resolve', () => {
  assert.equal(
    linkedFileURL('/api/conversations/c1/files?path=%2Fw%2Fdocs%2Fguide.md', '../README.md'),
    '/api/conversations/c1/files?path=..%2FREADME.md&from=%2Fw%2Fdocs%2Fguide.md');
  assert.equal(
    linkedFileURL('/api/files?projectId=p1&path=docs%2Fguide.md&download=1&resolve=1', 'img/a.png'),
    '/api/files?projectId=p1&path=img%2Fa.png&from=docs%2Fguide.md');
  // A docURL that is not a files-API URL names no document folder.
  for (const doc of ['blob:abc', '/api/projects/p1/tickets/t1/files/f1', '', '/api/fs/list?path=x']) {
    assert.equal(linkedFileURL(doc, 'x'), '', doc);
  }
});

test('renderInto docURL resolves document-relative links and media from the document folder', () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    renderInto(host, '[readme](../README.md)\n\n![pic](../img/a.png)', {
      docURL: '/api/conversations/c1/files?path=/w/docs/guide.md',
    });
    const a = host.querySelector('a[data-file]');
    assert.ok(a, 'the relative link rendered as a file link');
    const href = new URL(a.getAttribute('href'), 'http://x');
    assert.equal(href.pathname, '/api/conversations/c1/files');
    assert.equal(href.searchParams.get('path'), '../README.md');
    assert.equal(href.searchParams.get('from'), '/w/docs/guide.md');
    const media = host.querySelector('[data-media-url]');
    assert.ok(media, 'the relative picture rendered as an embed');
    const src = new URL(media.dataset.mediaUrl, 'http://x');
    assert.equal(src.searchParams.get('path'), '../img/a.png');
    assert.equal(src.searchParams.get('from'), '/w/docs/guide.md');
  } finally {
    disposeTree(host);
    host.remove();
  }
});

test('renderInto re-renders hrefs when the document changes and falls back without a files URL', () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    const text = '[readme](../README.md)';
    renderInto(host, text, { docURL: '/api/files?path=/w/docs/guide.md' });
    let href = new URL(host.querySelector('a[data-file]').getAttribute('href'), 'http://x');
    assert.equal(href.searchParams.get('from'), '/w/docs/guide.md');
    // Identical text under another document re-resolves against it.
    renderInto(host, text, { docURL: '/api/files?path=/w/other/deep.md' });
    href = new URL(host.querySelector('a[data-file]').getAttribute('href'), 'http://x');
    assert.equal(href.searchParams.get('from'), '/w/other/deep.md');
    // A blob or ticket document has no folder to name: the plain file href.
    renderInto(host, text, { docURL: 'blob:abc' });
    href = new URL(host.querySelector('a[data-file]').getAttribute('href'), 'http://x');
    assert.equal(href.pathname, '/api/files');
    assert.equal(href.searchParams.get('from'), null);
    assert.equal(href.searchParams.get('path'), '../README.md');
    // A thread render with no document keeps the conversation route, no from.
    renderInto(host, text, { conversationId: 'c1' });
    href = new URL(host.querySelector('a[data-file]').getAttribute('href'), 'http://x');
    assert.equal(href.pathname, '/api/conversations/c1/files');
    assert.equal(href.searchParams.get('from'), null);
  } finally {
    disposeTree(host);
    host.remove();
  }
});

test('a previewed markdown document opens its relative links from its own folder', async () => {
  mockApi({
    'GET /api/conversations/c1/files': (call) => {
      const u = new URL(call.url, 'http://x');
      if (u.searchParams.get('resolve') === '1') return { kind: 'file', path: '/w/README.md' };
      return new Response('# Guide\n\n[readme](../README.md)\n\n![pic](../img/a.png)\n', {
        status: 200,
        headers: { 'content-type': 'text/markdown' },
      });
    },
  });
  state.preview = {
    url: '/api/conversations/c1/files?path=' + encodeURIComponent('/w/docs/guide.md'),
    name: 'guide.md', line: 0, key: 1, back: [],
  };
  const host = mount(html`<${FilePreview} />`);
  try {
    const a = await until(() => host.querySelector('a[data-file="../README.md"]'), 'the document link never rendered');
    const href = new URL(a.getAttribute('href'), 'http://x');
    assert.equal(href.searchParams.get('path'), '../README.md');
    assert.equal(href.searchParams.get('from'), '/w/docs/guide.md');
    const media = await until(() => host.querySelector('[data-media-url]'), 'the document image never rendered');
    const src = new URL(media.dataset.mediaUrl, 'http://x');
    assert.equal(src.searchParams.get('path'), '../img/a.png');
    assert.equal(src.searchParams.get('from'), '/w/docs/guide.md');

    // The click resolves through the document's from, then opens the
    // absolute path the server answered — from is spent, not carried.
    click(a);
    await until(() => state.preview?.url?.includes('path=%2Fw%2FREADME.md'), 'the linked document never previewed');
    const opened = new URL(state.preview.url, 'http://x');
    assert.equal(opened.searchParams.get('from'), null, 'the opened document carries no from');
    assert.equal(state.preview.name, 'README.md');
    // Links inside the opened document resolve from its own folder now.
    const inner = await until(() => {
      const el = host.querySelector('a[data-file="../README.md"]');
      return el && new URL(el.getAttribute('href'), 'http://x').searchParams.get('from') === '/w/README.md' ? el : null;
    }, 'the opened document kept the old from');
    assert.ok(inner);
  } finally {
    clearPreview(host);
  }
});

test('a draft place query survives into document-relative links', async () => {
  mockApi({
    'GET /api/files': (call) => {
      const u = new URL(call.url, 'http://x');
      if (u.searchParams.get('resolve') === '1') return { kind: 'file', path: '/w/README.md' };
      return new Response('[readme](../README.md)\n', { status: 200, headers: { 'content-type': 'text/markdown' } });
    },
  });
  state.preview = {
    url: '/api/files?projectId=proj_1&path=' + encodeURIComponent('/w/docs/guide.md'),
    name: 'guide.md', line: 0, key: 1, back: [],
  };
  const host = mount(html`<${FilePreview} />`);
  try {
    const a = await until(() => host.querySelector('a[data-file="../README.md"]'), 'the document link never rendered');
    const href = new URL(a.getAttribute('href'), 'http://x');
    assert.equal(href.pathname, '/api/files');
    assert.equal(href.searchParams.get('projectId'), 'proj_1', 'the draft place stayed bound');
    assert.equal(href.searchParams.get('path'), '../README.md');
    assert.equal(href.searchParams.get('from'), '/w/docs/guide.md');
  } finally {
    clearPreview(host);
  }
});

test('a replaced preview never draws the previous document from the new folder', async () => {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  mockApi({
    'GET /api/files': async (call) => {
      const path = new URL(call.url, 'http://x').searchParams.get('path');
      if (path === '/w/b/two.md') await gate;
      return new Response(path === '/w/a/one.md' ? '![pic](one.png)\n' : '![pic](two.png)\n', {
        status: 200, headers: { 'content-type': 'text/plain' },
      });
    },
  });
  // Every picture the page starts loading, whether or not it stays on screen.
  const pictures = [];
  const create = doc.createElement;
  doc.createElement = function (tag, ...rest) {
    const el = create.call(this, tag, ...rest);
    if (String(tag).toLowerCase() === 'img') pictures.push(el);
    return el;
  };
  const asked = (name, from) => pictures.some((el) => {
    const q = new URL(el.src || el.getAttribute('src') || '', 'http://x').searchParams;
    return q.get('path') === name && q.get('from') === from;
  });
  openPreview('/api/files?path=%2Fw%2Fa%2Fone.md', 'one.md');
  const host = mount(html`<${FilePreview} />`);
  try {
    await until(() => asked('one.png', '/w/a/one.md'), 'the first document never drew its picture');
    await sleep(5); // the next preview's key is the clock's
    openPreview('/api/files?path=%2Fw%2Fb%2Ftwo.md', 'two.md');
    await sleep(60);
    assert.equal(asked('one.png', '/w/b/two.md'), false, 'the old picture was asked for in the new folder');
    release();
    await until(() => asked('two.png', '/w/b/two.md'), 'the second document never drew its picture');
  } finally {
    doc.createElement = create;
    clearPreview(host);
  }
});
