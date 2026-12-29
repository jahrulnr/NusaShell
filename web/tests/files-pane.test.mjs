// The Files pane end to end: server-paged listing through WindowedList,
// the kept path and dotfile toggle, select/copy/cut/paste/delete through
// the /api/fs action routes, inline create and rename, the conflict
// dialog, the upload queue, and the 5,000-row data-growth contract —
// bounded mounted rows, pages asked once, Ctrl+A over every loaded row,
// delete chunked at 500.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { FilesPane } = await import('../components/filespane.js');
const { state } = await import('../lib/store.js');
const { clearClipboard } = await import('../lib/files.js');

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  state.toasts = [];
  state.confirm = null;
  clearClipboard();
});

const until = async (check, message = '', tries = 400) => {
  for (let i = 0; i < tries; i++) {
    const found = check();
    if (found) return found;
    await sleep(10);
  }
  assert.fail(message || 'timed out waiting');
};

const fire = (el, type, props = {}) => {
  const e = new Ev(type, { bubbles: true });
  Object.assign(e, props);
  el.dispatchEvent(e);
  return e;
};

const entry = (dir, name, kind = 'file', size = 0) => ({
  name, path: dir + '/' + name, kind, size,
  modifiedAt: '2024-01-01T00:00:00Z',
});

// listing answers GET /api/fs/list for every folder from `table`
// ({ path: entries[] }); paging slices by offset/limit, hidden and q are
// honoured like the server does.
const listing = (table) => (call) => {
  const q = new URL(call.url, 'http://x').searchParams;
  const p = q.get('path');
  const all = table[p] || [];
  const hidden = q.get('hidden') === '1' || q.get('hidden') === 'true';
  const needle = (q.get('q') || '').toLowerCase();
  let rows = all.filter((e) => hidden || !e.name.startsWith('.'));
  if (needle) rows = rows.filter((e) => e.name.toLowerCase().includes(needle));
  const off = Number(q.get('offset') || 0);
  const lim = Number(q.get('limit') || 500);
  const slice = rows.slice(off, off + lim);
  return [200, {
    path: p, parent: p.replace(/\/[^/]+$/, '') || '/', roots: [],
    entries: slice, total: rows.length, offset: off, limit: lim,
    hasMore: off + slice.length < rows.length,
  }];
};

const mountPane = async (table, roomPanes = {}) => {
  mockApi({
    'GET /api/fs/list': listing(table),
    'POST /api/fs/transfer': { done: [], failed: null },
    'POST /api/fs/delete': { done: [], failed: null },
    'POST /api/fs/entries': [200, { name: 'x', path: '/w/x', kind: 'file' }],
    'POST /api/fs/rename': [200, { name: 'x', path: '/w/x', kind: 'file' }],
    'PUT /api/fs/upload': [200, { done: [], failed: null }],
  });
  const r = {
    id: 'c_f', sel: { runtime: 'harness', workspace: '/w' }, info: {},
    files: [], panes: { files: roomPanes }, view: null,
  };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${FilesPane} room=${r} place=${{ workspace: '/w' }}
    roots=${{ status: 'ready', list: ['/w'], error: null, reload: () => {} }} active=${true} />`, host);
  return { host, r };
};

const rows = (host) => [...host.querySelectorAll('[data-file-row]')];
const row = (host, path) => host.querySelector(`[data-file-row="${path}"]`);
const listEl = (host) => host.querySelector('[role="list"]');
const listCallsFor = (p, off) => calls.filter((c) => c.method === 'GET'
  && c.url.startsWith('/api/fs/list')
  && new URL(c.url, 'http://x').searchParams.get('path') === p
  && (off === undefined || Number(new URL(c.url, 'http://x').searchParams.get('offset')) === off));
const buttons = (host, label) => [...host.querySelectorAll('button')]
  .filter((b) => (b.getAttribute('aria-label') || b.textContent || '').trim().includes(label));
const click = (el) => el.dispatchEvent(new Ev('click', { bubbles: true }));
const key = (el, k, opts = {}) => fire(el, 'keydown', { key: k, ...opts });
const unmount = (host) => { render(null, host); host.remove(); };
const byLabel = (root, label) => [...root.querySelectorAll('[aria-label]')]
  .find((el) => el.getAttribute('aria-label') === label);

// scroll the windowed list to its end: the shim reports scrollTop, the
// list re-windows and reports the edge. The edge report is edge-triggered,
// so a second trip starts by scrolling back up — a real owner's next
// scroll does the same once appended rows extend the extent.
const scrollToEnd = async (host) => {
  const el = listEl(host);
  el.scrollTop = 0;
  fire(el, 'scroll');
  await sleep(10);
  el.scrollTop = 1e7;
  fire(el, 'scroll');
  await sleep(20);
};

test('pages arrive 500 at a time and scrolling never asks an earlier page again', async () => {
  const many = Array.from({ length: 1200 }, (_, i) => entry('/w', `f${String(i).padStart(4, '0')}.txt`));
  const { host } = await mountPane({ '/w': many });
  await until(() => rows(host).length > 0, 'first page never rendered');
  assert.equal(listCallsFor('/w', 0).length, 1, 'page 0 asked once');
  assert.equal(listCallsFor('/w', 500).length, 0, 'page 500 asked too early');

  await scrollToEnd(host);
  await until(() => listCallsFor('/w', 500).length === 1, 'page 500 never asked');
  await scrollToEnd(host);
  await until(() => listCallsFor('/w', 1000).length === 1, 'page 1000 never asked');
  assert.equal(listCallsFor('/w', 0).length, 1, 'page 0 was asked again');
  assert.equal(listCallsFor('/w', 500).length, 1, 'page 500 was asked again');
  unmount(host);
});

test('the filter and the dotfile toggle are server parameters', async () => {
  const files = [entry('/w', 'alpha.txt'), entry('/w', '.hidden.txt'), entry('/w', 'beta.log')];
  const { host } = await mountPane({ '/w': files });
  await until(() => row(host, '/w/alpha.txt'), 'the listing never rendered');

  const filter = [...host.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Filter this folder');
  assert.ok(filter, 'no filter input rendered');
  filter.value = 'alp';
  fire(filter, 'input');
  await sleep(250); // the ~150 ms debounce plus slack
  await until(() => listCallsFor('/w').some((c) => new URL(c.url, 'http://x').searchParams.get('q') === 'alp'),
    'the filter never reached the server');

  const dot = buttons(host, 'dot').concat(buttons(host, 'hidden'), buttons(host, 'Dotfiles'))[0]
    || [...host.querySelectorAll('button')].find((b) => /dot|hidden/i.test(b.getAttribute('aria-label') || b.textContent || ''));
  if (dot) {
    click(dot);
    await until(() => listCallsFor('/w').some((c) => ['1', 'true'].includes(new URL(c.url, 'http://x').searchParams.get('hidden'))),
      'the dotfile toggle never sent hidden');
  }
  unmount(host);
});

test('copy then paste sends one transfer into the shown folder', async () => {
  mockApi({
    'GET /api/fs/list': listing({ '/w': [entry('/w', 'a.txt')], '/dst': [entry('/dst', 'b.txt')] }),
    'POST /api/fs/transfer': { done: [{ name: 'a.txt', path: '/dst/a.txt', kind: 'file' }], failed: null },
  });
  const r = { id: 'c_f', sel: { runtime: 'harness', workspace: '/w' }, info: {}, files: [], panes: {}, view: null };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${FilesPane} room=${r} place=${{ workspace: '/w' }}
    roots=${{ status: 'ready', list: ['/w', '/dst'], error: null, reload: () => {} }} active=${true} />`, host);
  await until(() => row(host, '/w/a.txt'), 'the listing never rendered');

  // Copy through the row menu.
  click(byLabel(host, 'Actions for a.txt'));
  await until(() => buttons(host, 'Copy').length, 'the row menu never opened');
  click(buttons(host, 'Copy')[0]);
  await until(() => /items? to copy/.test(host.textContent), 'the clipboard bar never showed');

  // Open /dst through the path field and paste.
  const pathInput = [...host.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Folder path');
  pathInput.value = '/dst';
  fire(pathInput, 'input');
  await sleep(20);
  fire(pathInput, 'keydown', { key: 'Enter' });
  await until(() => row(host, '/dst/b.txt'), 'the /dst listing never rendered');
  click(buttons(host, 'Paste here')[0]);
  await until(() => calls.some((c) => c.method === 'POST' && c.url.startsWith('/api/fs/transfer')),
    'paste never sent a transfer');
  const t = calls.find((c) => c.url.startsWith('/api/fs/transfer'));
  assert.equal(t.body.action, 'copy');
  assert.deepEqual(t.body.paths, ['/w/a.txt']);
  assert.equal(t.body.dir, '/dst');
  unmount(host);
});

test('delete asks, sends permanent=false, and a trash_unavailable failure asks again permanently', async () => {
  let deletes = 0;
  mockApi({
    'GET /api/fs/list': listing({ '/w': [entry('/w', 'a.txt'), entry('/w', 'b.txt')] }),
    'POST /api/fs/delete': () => {
      deletes++;
      return deletes === 1
        ? { done: [], failed: { path: '/w/a.txt', code: 'trash_unavailable', detail: 'no trash here' } }
        : { done: [{ name: 'a.txt', path: '/w/a.txt', kind: 'file' }], failed: null };
    },
  });
  const room = { id: 'c_f', sel: { runtime: 'harness', workspace: '/w' }, info: {}, files: [], panes: {}, view: null };
  const host2 = doc.createElement('div');
  doc.body.appendChild(host2);
  render(html`<${FilesPane} room=${room} place=${{ workspace: '/w' }} roots=${{ status: 'ready', list: ['/w'], error: null, reload: () => {} }} active=${true} />`, host2);
  await until(() => row(host2, '/w/a.txt'), 'the listing never rendered');

  click(byLabel(host2, 'Actions for a.txt'));
  await until(() => buttons(host2, 'Delete').length, 'the menu never opened');
  click(buttons(host2, 'Delete')[0]);
  await until(() => state.confirm, 'the trash question never asked');
  const first = state.confirm;
  assert.match(first.title, /trash/i);
  first.resolve(true);
  await until(() => deletes === 1, 'the first delete never went out');
  await until(() => state.confirm && state.confirm !== first, 'the permanent question never asked');
  assert.match(state.confirm.title, /permanently/i);
  state.confirm.resolve(true);
  await until(() => deletes === 2, 'the permanent delete never went out');
  const second = calls.filter((c) => c.url.startsWith('/api/fs/delete'))[1];
  assert.equal(second.body.permanent, true);
  unmount(host2);
});

test('rename saves on Enter and shows the server error under the input', async () => {
  mockApi({
    'GET /api/fs/list': listing({ '/w': [entry('/w', 'old.txt')] }),
    'POST /api/fs/rename': [409, { code: 'name_exists', detail: 'a file with that name exists' }],
  });
  const room = { id: 'c_f', sel: { runtime: 'harness', workspace: '/w' }, info: {}, files: [], panes: {}, view: null };
  const host2 = doc.createElement('div');
  doc.body.appendChild(host2);
  render(html`<${FilesPane} room=${room} place=${{ workspace: '/w' }} roots=${{ status: 'ready', list: ['/w'], error: null, reload: () => {} }} active=${true} />`, host2);
  await until(() => row(host2, '/w/old.txt'), 'the listing never rendered');
  key(listEl(host2), 'ArrowDown');
  await sleep(20);
  key(listEl(host2), 'F2');
  const input = await until(() => [...host2.querySelectorAll('input')].find((i) => (i.getAttribute('aria-label') || '').startsWith('Rename ')),
    'the rename input never opened');
  input.value = 'taken.txt';
  fire(input, 'input');
  fire(input, 'keydown', { key: 'Enter' });
  fire(input, 'Blur'); // preact+shim: onBlur listens under the raw 'Blur' name
  await until(() => calls.some((c) => c.url.startsWith('/api/fs/rename')), 'rename never sent');
  const ren = calls.find((c) => c.url.startsWith('/api/fs/rename'));
  assert.equal(ren.body.path, '/w/old.txt');
  assert.equal(ren.body.name, 'taken.txt');
  await until(() => host2.textContent.includes('already exists here'), 'the error line never showed');
  unmount(host2);
});

test('a refresh after the folder shrank and regrew still loads a full page', async () => {
  // The refresh rereads from offset 0 — but only up to the rows held. A
  // folder that shrank to 4 and regrew past that must not hide its tail:
  // there is no scrollbar to reach rows that were never fetched.
  const names = ['a.txt', 'b.txt', 'c.txt', 'd.txt', 'e.txt', 'f.txt'];
  const table = { '/w': names.map((n) => entry('/w', n)) };
  const { host } = await mountPane(table);
  await until(() => rows(host).length === 6, 'first page never rendered');

  table['/w'] = table['/w'].slice(0, 4);
  click(byLabel(host, 'Refresh'));
  await until(() => rows(host).length === 4, 'shrink never rendered');

  table['/w'] = names.map((n) => entry('/w', n));
  click(byLabel(host, 'Refresh'));
  await until(() => rows(host).length === 6, `regrown tail never rendered — ${rows(host).length} rows`);
  unmount(host);
});

test('requests over 500 paths go in chunks of 500 and stop at the first failure', async () => {
  const paths = Array.from({ length: 1200 }, (_, i) => `/w/f${i}.txt`);
  const chunks = [];
  mockApi({
    'GET /api/fs/list': listing({ '/w': [] }),
    'POST /api/fs/transfer': (call) => {
      chunks.push(call.body.paths.length);
      if (chunks.length === 2) return { done: [], failed: { path: call.body.paths[0], code: 'internal', detail: 'boom' } };
      return { done: call.body.paths.map((p) => ({ name: p.split('/').pop(), path: p, kind: 'file' })), failed: null };
    },
  });
  const { moveEntries } = await import('../lib/files.js');
  await moveEntries({ action: 'move', paths, dir: '/dst', kinds: {}, refresh: async () => {} });
  assert.deepEqual(chunks, [500, 500], `chunks were ${chunks}`);
});

test('5,000 rows: bounded DOM, pages asked once, Ctrl+A selects all, delete chunks at 500', async () => {
  const total = 5000;
  const all = Array.from({ length: total }, (_, i) => entry('/w', `f${String(i).padStart(5, '0')}.txt`));
  const asked = [];
  const delChunks = [];
  mockApi({
    'GET /api/fs/list': (call) => {
      const q = new URL(call.url, 'http://x').searchParams;
      asked.push(Number(q.get('offset') || 0));
      const p = q.get('path');
      const off = Number(q.get('offset') || 0);
      const lim = Number(q.get('limit') || 500);
      const slice = all.slice(off, off + lim);
      return [200, { path: p, parent: '/', roots: [], entries: slice, total, offset: off, limit: lim, hasMore: off + slice.length < total }];
    },
    'POST /api/fs/delete': (call) => {
      delChunks.push(call.body.paths.length);
      return { done: call.body.paths.map((p) => ({ name: p.split('/').pop(), path: p, kind: 'file' })), failed: null };
    },
  });
  const room = { id: 'c_f', sel: { runtime: 'harness', workspace: '/w' }, info: {}, files: [], panes: {}, view: null };
  const host2 = doc.createElement('div');
  doc.body.appendChild(host2);
  render(html`<${FilesPane} room=${room} place=${{ workspace: '/w' }} roots=${{ status: 'ready', list: ['/w'], error: null, reload: () => {} }} active=${true} />`, host2);
  await until(() => listCallsFor('/w', 0).length === 1, 'page 0 never asked');

  // Scroll through every page; each offset is asked exactly once.
  for (let i = 0; i < 12; i++) { await scrollToEnd(host2); await sleep(30); }
  await until(() => asked.filter((o) => o === 4500).length === 1, 'the last page never loaded');
  const offsets = [...new Set(asked)].sort((a, b) => a - b);
  assert.deepEqual(offsets, [0, 500, 1000, 1500, 2000, 2500, 3000, 3500, 4000, 4500], `offsets ${offsets}`);

  // Bounded DOM however far the owner scrolls.
  await scrollToEnd(host2);
  await sleep(30);
  const mounted = host2.querySelectorAll('[data-file-row]').length;
  assert.ok(mounted < 200, `${mounted} rows mounted — the window is not bounded`);

  // Ctrl+A loads whatever is missing, then selects every match; the bar
  // reports the count and Delete goes out in 500-path chunks.
  const el = listEl(host2);
  el.focus?.();
  key(el, 'a', { ctrlKey: true });
  await until(() => /5000 selected|Selecting/.test(host2.textContent), 'the select-all bar never showed');
  await until(() => /5000 selected/.test(host2.textContent), 'select-all never finished');
  key(el, 'Delete');
  await until(() => state.confirm, 'the delete question never asked');
  assert.match(state.confirm.title, /5000 items/);
  state.confirm.resolve(true);
  await until(() => delChunks.length === 10, `delete chunks were ${delChunks}`);
  assert.deepEqual(delChunks, Array(10).fill(500));
  unmount(host2);
});

// ---------- rework coverage ----------

test('name-conflict questions queue one behind the other', async () => {
  const { askNameConflict, answerNameConflict } = await import('../lib/store.js');
  const p1 = askNameConflict({ title: 'a exists', paths: ['/w/a'], dir: '/w' });
  const p2 = askNameConflict({ title: 'b exists', paths: ['/w/b'], dir: '/w' });
  assert.equal(state.nameConflict.paths[0], '/w/a', 'the second question overwrote the first');
  answerNameConflict('keep_both');
  await sleep(0);
  assert.equal(state.nameConflict?.paths?.[0], '/w/b', 'the queued question never showed');
  answerNameConflict('replace');
  await sleep(0);
  assert.equal(state.nameConflict, null);
  assert.deepEqual(await p1, { choice: 'keep_both', all: false });
  assert.deepEqual(await p2, { choice: 'replace', all: false });
  state.nameConflict = null;
});

test('cut and paste into the same folder is a no-op', async () => {
  const { setClipboard, pasteClipboard, filesSnapshot } = await import('../lib/files.js');
  mockApi({ 'POST /api/fs/transfer': [200, { done: [], failed: null }] });
  setClipboard('move', ['/w/a.txt'], { '/w/a.txt': 'file' }, '/w');
  const res = await pasteClipboard('/w');
  assert.equal(res?.noOp, true, 'a same-folder paste was not a no-op');
  assert.equal(calls.filter((c) => c.url.includes('/api/fs/transfer')).length, 0, 'a same-folder paste sent a transfer');
  assert.equal(filesSnapshot().clipboard.paths.length, 1, 'the clipboard was emptied by a no-op');
});

test('paste keeps the un-attempted tail and the failed path in the clipboard', async () => {
  const { setClipboard, pasteClipboard, filesSnapshot } = await import('../lib/files.js');
  mockApi({
    'POST /api/fs/transfer': [200, {
      done: [{ path: '/w/a.txt', name: 'a.txt', kind: 'file' }],
      failed: { path: '/w/c/b.txt', code: 'internal', detail: 'boom' },
    }],
  });
  setClipboard('move', ['/w/c/a.txt', '/w/c/b.txt', '/w/c/d.txt'], {}, '/w/c');
  await pasteClipboard('/w');
  // a.txt landed (done is a prefix); b.txt failed and d.txt was never
  // attempted — both stay.
  assert.deepEqual(filesSnapshot().clipboard.paths, ['/w/c/b.txt', '/w/c/d.txt']);
});

test('delete drops done and not_found paths from the clipboard, keeps the rest', async () => {
  const { setClipboard, deleteFiles, filesSnapshot } = await import('../lib/files.js');
  mockApi({
    'GET /api/fs/list': listing({ '/w': [entry('/w', 'a.txt'), entry('/w', 'b.txt'), entry('/w', 'c.txt')] }),
    'POST /api/fs/delete': [200, {
      done: [{ path: '/w/a.txt', name: 'a.txt', kind: 'file' }],
      failed: { path: '/w/b.txt', code: 'internal', detail: 'nope' },
    }],
  });
  setClipboard('copy', ['/w/a.txt', '/w/b.txt', '/w/c.txt'], {}, '/w');
  await deleteFiles(['/w/a.txt', '/w/b.txt', '/w/c.txt']);
  // a.txt done, b.txt failed — c.txt was never asked so it stays too.
  assert.deepEqual(filesSnapshot().clipboard.paths.sort(), ['/w/b.txt', '/w/c.txt']);
});

test('a page that repeats a path does not duplicate the row', async () => {
  const { createFileListing } = await import('../lib/files.js');
  const rows = Array.from({ length: 600 }, (_, i) => entry('/w', `f${i}.txt`));
  // Offset 500 hands back f0 again — the folder changed mid-scroll.
  rows[500] = rows[0];
  mockApi({ 'GET /api/fs/list': listing({ '/w': rows }) });
  const l = createFileListing();
  l.open('/w', {});
  await until(() => l.snapshot().status === 'ready');
  await l.loadMore();
  const paths = l.snapshot().entries.map((e) => e.path);
  assert.equal(new Set(paths).size, paths.length, 'a path mounted twice');
  l.dispose();
});

test('a refresh that answers 404 shows the folder error; other failures keep the rows', async () => {
  const { createFileListing } = await import('../lib/files.js');
  let failWith = null;
  mockApi({
    'GET /api/fs/list': (call) => {
      if (failWith) return failWith;
      return listing({ '/w': [entry('/w', 'a.txt')] })(call);
    },
  });
  const l = createFileListing();
  l.open('/w', {});
  await until(() => l.snapshot().status === 'ready');
  failWith = [404, { error: { code: 'not_found', message: 'gone' } }];
  await l.refresh();
  assert.equal(l.snapshot().status, 'error', 'a 404 refresh kept the ready state');
  // Back to ready, then a 500 keeps the rows and only toasts.
  failWith = null;
  l.open('/w', {});
  await until(() => l.snapshot().status === 'ready');
  failWith = [500, { error: { code: 'internal', message: 'boom' } }];
  await l.refresh();
  const st = l.snapshot();
  assert.equal(st.status, 'ready');
  assert.equal(st.entries.length, 1, 'a 500 refresh dropped the rows');
  l.dispose();
});

test('opening a folder sends exactly one list request', async () => {
  const { host } = await mountPane({ '/w': [entry('/w', 'a.txt')] });
  await until(() => listEl(host)?.querySelector('[data-file-row]'), 'the row never rendered');
  await sleep(250); // past the 150 ms filter debounce
  assert.equal(listCallsFor('/w', 0).length, 1, `list asked ${listCallsFor('/w', 0).length} times`);
  unmount(host);
});

test('a create error keeps the input, its text and the message under it', async () => {
  const { host } = await mountPane({ '/w': [] });
  // The refused name needs the 409 route; mountPane's defaults stay for
  // the rest by re-registering the whole table.
  mockApi({
    'GET /api/fs/list': listing({ '/w': [] }),
    'POST /api/fs/entries': [409, { code: 'name_exists', detail: 'already there' }],
    'POST /api/fs/transfer': { done: [], failed: null },
    'POST /api/fs/delete': { done: [], failed: null },
    'POST /api/fs/rename': [200, { name: 'x', path: '/w/x', kind: 'file' }],
    'PUT /api/fs/upload': [200, { done: [], failed: null }],
  });
  await until(() => listEl(host), 'the list never mounted');
  click(buttons(host, 'New')[0]);
  await sleep(30);
  const item = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'New file');
  click(item);
  // The shim's selector engine cannot match a quoted attribute holding a
  // space, so find the input by its placeholder property instead.
  const createInput = () => [...host.querySelectorAll('input')]
    .find((i) => i.getAttribute('placeholder') === 'File name');
  await until(createInput, 'the create input never opened');
  const input = createInput();
  // The create row is NOT an item of the windowed list.
  assert.equal(input.closest('[role="list"]'), null, 'the create row lives inside the list');
  input.value = 'taken.txt';
  fire(input, 'input');
  fire(input, 'keydown', { key: 'Enter' });
  fire(input, 'Blur');
  await until(() => /already exists here/.test(host.textContent), 'the error line never showed');
  const again = createInput();
  assert.ok(again, 'the failed create closed instead of keeping the input');
  assert.equal(again.value, 'taken.txt', 'the typed name was thrown away');
  // Blurring again with the unchanged refused name cancels quietly.
  fire(again, 'Blur');
  await until(() => !createInput(), 'the cancelled create never closed');
  unmount(host);
});

test('ctrl+V pastes into the shown folder even with nothing selected', async () => {
  const { setClipboard, clearClipboard } = await import('../lib/files.js');
  mockApi({
    'GET /api/fs/list': listing({ '/w': [entry('/w', 'a.txt')] }),
    'POST /api/fs/transfer': [200, { done: [], failed: null }],
  });
  const { host } = await mountPane({ '/w': [entry('/w', 'a.txt')] });
  await until(() => listEl(host)?.querySelector('[data-file-row]'), 'the row never rendered');
  clearClipboard();
  setClipboard('copy', ['/elsewhere/x.txt'], { '/elsewhere/x.txt': 'file' }, '/elsewhere');
  const el = listEl(host);
  el.focus?.();
  key(el, 'v', { ctrlKey: true });
  await until(() => calls.some((c) => c.method === 'POST' && c.url.includes('/api/fs/transfer')), 'paste sent nothing');
  const body = calls.find((c) => c.url.includes('/api/fs/transfer'))?.body || {};
  assert.equal(body.dir, '/w', `paste went to ${JSON.stringify(body)}`);
  unmount(host);
});

test('a row click focuses the list root and keys still work from a row control', async () => {
  const { host } = await mountPane({ '/w': [entry('/w', 'a.txt'), entry('/w', 'b.txt')] });
  await until(() => row(host, '/w/a.txt'), 'rows never rendered');
  const nameBtn = row(host, '/w/a.txt').querySelector('button');
  click(nameBtn); // opens the file preview; FilePreview is not mounted here
  await sleep(10);
  assert.equal(doc.activeElement, listEl(host), 'the list root did not take focus after the click');
  // A key bubbled from inside the row still reaches the list's handler.
  key(nameBtn, 'Delete');
  await until(() => state.confirm, 'Delete from a row control never asked');
  assert.match(state.confirm.title, /trash/i);
  state.confirm.resolve(false);
  unmount(host);
});

test('the row menu marks the row active without selecting it; a coarse tap opens', async () => {
  const { host } = await mountPane({ '/w': [entry('/w', 'a.txt')] });
  await until(() => row(host, '/w/a.txt'), 'rows never rendered');
  const r = row(host, '/w/a.txt');
  // env matchMedia reports coarse — a plain tap with nothing selected opens.
  click(r.querySelector('button'));
  await sleep(10);
  assert.ok(state.preview, 'a coarse tap did not open the file');
  state.preview = null;
  // The ⋯ menu marks the row, it does not select it.
  const more = [...r.querySelectorAll('button')]
    .find((b) => (b.getAttribute('aria-label') || '').startsWith('Actions for'));
  click(more);
  await sleep(10);
  assert.ok(!/\b\d+ selected\b/.test(host.textContent), 'the menu selected the row');
  assert.ok(host.querySelector('[data-active="true"]'), 'the menu did not mark the row active');
  unmount(host);
});

test('metaKey alone does not make a drag a copy', async () => {
  const { host } = await mountPane({ '/w': [entry('/w', 'dir', 'folder'), entry('/w', 'a.txt')] });
  await until(() => row(host, '/w/dir'), 'rows never rendered');
  const dir = row(host, '/w/dir');
  const dt = { types: ['application/x-nusashell-rows'], dropEffect: '' };
  const over = (opts) => {
    const e = new Ev('DragOver', { bubbles: true });
    e.dataTransfer = dt;
    Object.assign(e, opts);
    dir.dispatchEvent(e);
    return dt.dropEffect;
  };
  // A pane drag is needed for the row to accept the drop at all.
  const { notePaneDrag } = await import('../lib/dnd.js');
  notePaneDrag({ paths: ['/w/a.txt'], kinds: { '/w/a.txt': 'file' } });
  assert.equal(over({ metaKey: true }), 'move', 'metaKey became a copy');
  assert.equal(over({ ctrlKey: true }), 'copy', 'ctrlKey did not copy');
  assert.equal(over({}), 'move');
  unmount(host);
});

test('a dragged row of a multi-row selection carries the rest, in list order', async () => {
  const { host } = await mountPane({ '/w': [entry('/w', 'a.txt'), entry('/w', 'b.txt'), entry('/w', 'c.txt'), entry('/w', 'd.txt')] });
  await until(() => rows(host).length === 4, 'rows never rendered');
  const { readDrag, paneDragInfo, clearPaneDrag } = await import('../lib/dnd.js');
  const transfer = () => {
    const store = new Map();
    return { get types() { return [...store.keys()]; }, setData: (t, v) => store.set(t, String(v)), getData: (t) => store.get(t) || '' };
  };
  const dragStart = (p) => {
    const e = new Ev('dragstart', { bubbles: true });
    e.dataTransfer = transfer();
    row(host, p).dispatchEvent(e);
    return readDrag(e.dataTransfer);
  };
  // Select a, b and c — d stays out of it.
  for (const p of ['/w/a.txt', '/w/b.txt', '/w/c.txt']) {
    const e = new Ev('click', { bubbles: true });
    e.ctrlKey = true;
    row(host, p).querySelector('button').dispatchEvent(e);
  }
  await sleep(10);

  // Dragging b takes a and c along, in list order; the dragged row leads.
  const dragged = dragStart('/w/b.txt');
  assert.equal(dragged.id, '/w/b.txt');
  assert.deepEqual(dragged.also, [
    { kind: 'file', id: '/w/a.txt', name: 'a.txt', detail: 'a.txt' },
    { kind: 'file', id: '/w/c.txt', name: 'c.txt', detail: 'c.txt' },
  ]);
  // The pane's own move keeps carrying every selected path.
  assert.deepEqual(paneDragInfo().paths, ['/w/a.txt', '/w/b.txt', '/w/c.txt']);
  clearPaneDrag();

  // A row outside the selection drags alone.
  const alone = dragStart('/w/d.txt');
  assert.equal(alone.id, '/w/d.txt');
  assert.equal('also' in alone, false, 'an unselected row carried the selection');
  clearPaneDrag();
  unmount(host);
});

// ---------- second review ----------

test('dirOf keeps the root of posix and drive paths', async () => {
  const { dirOf } = await import('../lib/files.js');
  assert.equal(dirOf('/x'), '/');
  assert.equal(dirOf('/a/b/c'), '/a/b');
  assert.equal(dirOf('C:\\x'), 'C:\\');
  assert.equal(dirOf('C:\\a\\b'), 'C:\\a');
  assert.equal(dirOf('C:/x'), 'C:/');
  assert.equal(dirOf('rel/dir/file.txt'), 'rel/dir');
  assert.equal(dirOf('file.txt'), '');
});

test('a refresh that repeats a path across pages does not duplicate rows', async () => {
  const { createFileListing } = await import('../lib/files.js');
  const page0 = Array.from({ length: 500 }, (_, i) => entry('/w', `f${i}.txt`));
  const tail = Array.from({ length: 100 }, (_, i) => entry('/w', `f${500 + i}.txt`));
  const all = [...page0, ...tail];
  let shifted = false;
  mockApi({
    'GET /api/fs/list': (call) => {
      const off = Number(new URL(call.url, 'http://x').searchParams.get('offset') || 0);
      if (!shifted || off === 0) return listing({ '/w': all })(call);
      // A file created mid-refresh shifted the offsets: the second page
      // hands back ten paths page 0 already carried.
      return [200, {
        path: '/w', parent: '/', roots: [],
        entries: page0.slice(490).concat(tail.slice(0, 90)),
        total: 600, offset: off, limit: 100, hasMore: false,
      }];
    },
  });
  const l = createFileListing();
  l.open('/w', {});
  await until(() => l.snapshot().status === 'ready');
  await l.loadMore();
  assert.equal(l.snapshot().entries.length, 600);
  shifted = true;
  await l.refresh();
  const paths = l.snapshot().entries.map((e) => e.path);
  assert.equal(new Set(paths).size, paths.length, 'the refresh mounted a path twice');
  l.dispose();
});

test('only upload signals throttle; every other folder change refreshes at once', async () => {
  const { createFileListing, noteFolderChanged } = await import('../lib/files.js');
  mockApi({ 'GET /api/fs/list': listing({ '/w': [entry('/w', 'a.txt')] }) });
  const l = createFileListing();
  l.open('/w', {});
  await until(() => l.snapshot().status === 'ready');
  const count = () => listCallsFor('/w').length;
  const base = count();
  noteFolderChanged(['/w'], { upload: true });
  await until(() => count() === base + 1, 'the first upload signal never refreshed');
  noteFolderChanged(['/w'], { upload: true });
  await sleep(60);
  assert.equal(count(), base + 1, 'a second upload signal inside the second was not throttled');
  noteFolderChanged(['/w']); // a create, rename, delete, transfer, or save
  await until(() => count() === base + 2, 'a non-upload signal was throttled');
  noteFolderChanged(['/w'], { upload: true, final: true });
  await until(() => count() === base + 3, 'the queue-final signal was throttled');
  l.dispose();
});

test('fileErrorText words failures by code, with the path naming the file', async () => {
  const { fileErrorText } = await import('../lib/files.js');
  const { ApiError } = await import('../lib/api.js');
  assert.equal(fileErrorText({ code: 'name_exists', path: '/w/a.txt' }), '“a.txt” already exists here.');
  assert.equal(fileErrorText({ code: 'access_denied', path: '/w/a.txt' }), 'You do not have permission to do this with “a.txt”.');
  assert.equal(fileErrorText({ code: 'not_found', path: '/w/a.txt' }), '“a.txt” no longer exists.');
  assert.equal(fileErrorText({ code: 'no_space', path: '/w/a.txt' }), 'The disk is full.');
  assert.equal(fileErrorText({ code: 'protected_path', path: '/w/a.txt' }), '“a.txt” is protected and cannot be changed here.');
  assert.equal(fileErrorText({ code: 'unsupported_file', path: '/w/a.txt' }), '“a.txt” is not a regular file or folder.');
  assert.equal(fileErrorText({ code: 'not_text', path: '/w/a.txt' }), '“a.txt” is not a text file.');
  assert.equal(fileErrorText({ code: 'folder_conflict', path: '/w/a.txt' }), "A folder can't be replaced. Use Keep both, or rename one of them.");
  assert.equal(fileErrorText({ code: 'source_kept', path: '/w/a.txt' }), '“a.txt” was copied, but the original could not be removed.');
  // Anything else keeps the server's own words.
  assert.equal(fileErrorText({ code: 'internal', detail: 'could not move a.txt', path: '/w/a.txt' }), 'could not move a.txt');
  assert.equal(fileErrorText(new ApiError(400, 'invalid_argument', 'bad name'), 'x.txt'), 'bad name');
  // An explicit name wins over the path's base.
  assert.equal(fileErrorText({ code: 'name_exists', path: '/w/a.txt' }, 'b.txt'), '“b.txt” already exists here.');
});

test('a folder_conflict transfer failure toasts exactly once', async () => {
  const { moveEntries } = await import('../lib/files.js');
  const { toast } = await import('../lib/store.js');
  mockApi({
    'GET /api/fs/list': listing({ '/w': [entry('/w', 'a.txt')] }),
    'POST /api/fs/transfer': [409, { code: 'folder_conflict', detail: 'a folder is in the way' }],
  });
  const marker = toast('marker');
  const res = await moveEntries({ action: 'copy', paths: ['/w/a.txt'], dir: '/dst', kinds: {} });
  assert.equal(res.failed?.code, 'folder_conflict');
  await sleep(10);
  const shown = state.toasts[0];
  assert.equal(shown?.id, marker + 1, `expected one toast after the marker, saw id ${shown?.id}`);
  assert.match(shown.message, /folder can't be replaced/i);
});

test('a second transfer is refused while one runs, with one toast and no request', async () => {
  const { moveEntries, filesSnapshot } = await import('../lib/files.js');
  const { toast } = await import('../lib/store.js');
  let release;
  mockApi({
    'GET /api/fs/list': listing({ '/w': [] }),
    'POST /api/fs/transfer': () => new Promise((r) => {
      release = () => r({ done: [], failed: null });
    }),
  });
  const p1 = moveEntries({ action: 'copy', paths: ['/w/a.txt'], dir: '/d1', kinds: {} });
  await until(() => filesSnapshot().action, 'the first action never started');
  const sent = calls.filter((c) => c.url.includes('/api/fs/transfer')).length;
  const marker = toast('marker');
  const res2 = await moveEntries({ action: 'copy', paths: ['/w/b.txt'], dir: '/d2', kinds: {} });
  assert.equal(res2.refused, true, 'the second action was not refused');
  await sleep(10);
  assert.equal(state.toasts[0]?.id, marker + 1, 'the refusal did not toast once');
  assert.match(state.toasts[0].message, /Wait for the current file action/);
  assert.equal(calls.filter((c) => c.url.includes('/api/fs/transfer')).length, sent, 'the refused action sent a request');
  release();
  await p1;
});

test('cancelling between chunks keeps what landed and sends no next chunk', async () => {
  const { moveEntries, cancelFileAction } = await import('../lib/files.js');
  let release;
  let sentPaths = [];
  mockApi({
    'GET /api/fs/list': listing({ '/src': [], '/dst': [] }),
    'POST /api/fs/transfer': (call) => {
      sentPaths = call.body.paths;
      return new Promise((r) => {
        release = () => r({ done: sentPaths.map((p) => ({ name: p.split('/').pop(), path: p, kind: 'file' })), failed: null });
      });
    },
  });
  const paths = Array.from({ length: 600 }, (_, i) => `/src/f${i}.txt`);
  const p = moveEntries({ action: 'move', paths, dir: '/dst', srcDir: '/src', kinds: {} });
  await until(() => sentPaths.length === 500, 'the first chunk never went out');
  cancelFileAction();
  release();
  const res = await p;
  assert.equal(res.cancelled, true);
  assert.equal(res.done.length, 500, `done was ${res.done.length}`);
  assert.equal(calls.filter((c) => c.url.includes('/api/fs/transfer')).length, 1, 'the cancelled action sent the next chunk');
});

test('a cancel while the name-conflict question is open sends nothing more', async () => {
  const { moveEntries, cancelFileAction } = await import('../lib/files.js');
  const { answerNameConflict } = await import('../lib/store.js');
  mockApi({
    'GET /api/fs/list': listing({ '/w': [] }),
    'POST /api/fs/transfer': [409, { code: 'name_exists', detail: 'taken' }],
  });
  const p = moveEntries({ action: 'copy', paths: ['/w/a.txt'], dir: '/dst', kinds: {} });
  await until(() => state.nameConflict, 'the conflict question never asked');
  cancelFileAction();
  answerNameConflict('keep_both');
  const res = await p;
  assert.equal(res.cancelled, true, 'the answered question sent the chunk anyway');
  assert.equal(calls.filter((c) => c.url.includes('/api/fs/transfer')).length, 1);
  state.nameConflict = null;
});

test('a cancelled cut paste keeps the unmoved tail in the clipboard', async () => {
  const { setClipboard, pasteClipboard, filesSnapshot, cancelFileAction } = await import('../lib/files.js');
  let release;
  let sentPaths = [];
  mockApi({
    'GET /api/fs/list': listing({ '/src': [], '/dst': [] }),
    'POST /api/fs/transfer': (call) => {
      sentPaths = call.body.paths;
      return new Promise((r) => {
        release = () => r({ done: sentPaths.map((p) => ({ name: p.split('/').pop(), path: p, kind: 'file' })), failed: null });
      });
    },
  });
  const paths = Array.from({ length: 600 }, (_, i) => `/src/f${i}.txt`);
  setClipboard('move', paths, {}, '/src');
  const p = pasteClipboard('/dst');
  await until(() => sentPaths.length === 500, 'the first chunk never went out');
  cancelFileAction();
  release();
  const res = await p;
  assert.equal(res.cancelled, true);
  assert.equal(res.done.length, 500);
  assert.deepEqual(filesSnapshot().clipboard.paths, paths.slice(500), 'the moved prefix stayed in the cut clipboard');
});

test('a source_kept failure drops the path from a cut clipboard', async () => {
  const { setClipboard, pasteClipboard, filesSnapshot } = await import('../lib/files.js');
  mockApi({
    'GET /api/fs/list': listing({ '/src': [entry('/src', 'a.txt')], '/dst': [] }),
    'POST /api/fs/transfer': [200, {
      done: [],
      failed: { path: '/src/a.txt', code: 'source_kept', detail: 'copied, but the original could not be removed: a.txt' },
    }],
  });
  setClipboard('move', ['/src/a.txt', '/src/b.txt'], { '/src/a.txt': 'file', '/src/b.txt': 'file' }, '/src');
  await pasteClipboard('/dst');
  // a.txt's copy exists at the destination; pasting again would make a
  // second one. b.txt was never attempted and stays.
  assert.deepEqual(filesSnapshot().clipboard.paths, ['/src/b.txt']);
});

test('folder actions do nothing while the listing is not ready', async () => {
  const { setClipboard } = await import('../lib/files.js');
  mockApi({
    'GET /api/fs/list': [404, { code: 'not_found', detail: 'gone' }],
    'POST /api/fs/transfer': [200, { done: [], failed: null }],
    'POST /api/fs/delete': [200, { done: [], failed: null }],
    'POST /api/fs/entries': [200, { name: 'x', path: '/w/x', kind: 'file' }],
    'POST /api/fs/upload': [200, {}],
  });
  const r = { id: 'c_f', sel: { runtime: 'harness', workspace: '/w' }, info: {}, files: [], panes: {}, view: null };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${FilesPane} room=${r} place=${{ workspace: '/w' }}
    roots=${{ status: 'ready', list: ['/w'], error: null, reload: () => {} }} active=${true} />`, host);
  await until(() => host.textContent.includes('Could not open this folder'), 'the error state never rendered');
  assert.equal(listEl(host), null, 'a list rendered in the error state');
  setClipboard('copy', ['/w/a.txt'], { '/w/a.txt': 'file' }, '/w');

  // The empty-space menu must not open.
  const area = host.querySelector('.files-pane .relative');
  fire(area, 'ContextMenu', { clientX: 10, clientY: 10 });
  await sleep(20);
  assert.equal(buttons(host, 'Select all').length, 0, 'the empty-space menu opened in the error state');

  // An OS-file drop must not upload.
  const dt = { types: ['Files'], items: [], files: [{ name: 'x.txt' }] };
  const over = new Ev('DragOver', { bubbles: true });
  over.dataTransfer = dt;
  area.dispatchEvent(over);
  const drop = new Ev('Drop', { bubbles: true });
  drop.dataTransfer = dt;
  area.dispatchEvent(drop);
  await sleep(20);
  assert.ok(!host.textContent.includes('Drop to upload'), 'the drop overlay showed in the error state');
  assert.ok(!host.textContent.includes('Uploading'), 'an upload started in the error state');

  // New file / New folder through the toolbar menu do nothing.
  click(buttons(host, 'New')[0]);
  await sleep(20);
  const newFile = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'New file');
  click(newFile);
  await sleep(20);
  assert.equal([...host.querySelectorAll('input')].filter((i) => i.getAttribute('placeholder') === 'File name').length, 0,
    'the create row opened in the error state');
  unmount(host);
});

test('a selected row keeps its accent tint on hover', async () => {
  const { host } = await mountPane({ '/w': [entry('/w', 'a.txt')] });
  await until(() => row(host, '/w/a.txt'), 'rows never rendered');
  const r = row(host, '/w/a.txt');
  const nameBtn = r.querySelector('button');
  // env reports a coarse pointer, so a plain tap opens — ctrl+click selects.
  const e = new Ev('click', { bubbles: true });
  e.ctrlKey = true;
  nameBtn.dispatchEvent(e);
  await sleep(10);
  const cls = r.getAttribute('class') || '';
  assert.ok(cls.includes('bg-[color-mix(in_srgb,var(--accent)_14%,transparent)]'), `selected row lost its tint: ${cls}`);
  assert.ok(cls.includes('hover:bg-[color-mix(in_srgb,var(--accent)_22%,transparent)]'), `selected row has no tinted hover: ${cls}`);
  unmount(host);
});

test('the clipboard bar hides while a file action runs', async () => {
  const { setClipboard, filesSnapshot } = await import('../lib/files.js');
  const { host } = await mountPane({ '/w': [entry('/w', 'a.txt')] });
  await until(() => listEl(host)?.querySelector('[data-file-row]'), 'the row never rendered');
  let release;
  mockApi({
    'GET /api/fs/list': listing({ '/w': [entry('/w', 'a.txt')] }),
    'POST /api/fs/transfer': () => new Promise((r) => {
      release = () => r({ done: [{ name: 'a.txt', path: '/w/a.txt', kind: 'file' }], failed: null });
    }),
  });
  clearClipboard();
  setClipboard('copy', ['/w/a.txt'], { '/w/a.txt': 'file' }, '/w');
  const el = listEl(host);
  el.focus?.();
  key(el, 'v', { ctrlKey: true });
  await until(() => /Copying|Moving/.test(host.textContent), 'the action bar never showed');
  assert.equal(buttons(host, 'Paste here').length, 0, 'the clipboard bar stayed under the action bar');
  assert.ok(filesSnapshot().action, 'no action was running');
  release();
  await until(() => buttons(host, 'Paste here').length === 1, 'the clipboard bar never came back');
  unmount(host);
});

test('Delete during a running action toasts the refusal instead of silently returning', async () => {
  const { setClipboard, filesSnapshot } = await import('../lib/files.js');
  const { host } = await mountPane({ '/w': [entry('/w', 'a.txt'), entry('/w', 'b.txt')] });
  await until(() => row(host, '/w/a.txt'), 'rows never rendered');
  let release;
  mockApi({
    'GET /api/fs/list': listing({ '/w': [entry('/w', 'a.txt'), entry('/w', 'b.txt')] }),
    'POST /api/fs/transfer': () => new Promise((r) => {
      release = () => r({ done: [], failed: null });
    }),
  });
  clearClipboard();
  setClipboard('copy', ['/elsewhere/x.txt'], { '/elsewhere/x.txt': 'file' }, '/elsewhere');
  const el = listEl(host);
  el.focus?.();
  key(el, 'v', { ctrlKey: true });
  await until(() => filesSnapshot().action, 'the paste action never started');
  // The pane's own busy flag is set too — the refusal must still toast.
  key(el, 'ArrowDown');
  await until(() => host.querySelector('[data-active="true"]'), 'no active row');
  state.toasts = [];
  key(el, 'Delete');
  await until(() => state.toasts.some((t) => /Wait for the current file action/.test(t.message)), 'Delete during the action stayed silent');
  release();
  await until(() => !filesSnapshot().action, 'the action never finished');
  unmount(host);
});

// ---------- context menu waits for the button release (ticket #401) ----------

// Linux and macOS fire contextmenu on press; the menu is a popover="auto",
// so one opened while the button is still down is light-dismissed by the
// release that follows. The pane opens it on pointerup instead; Windows
// and the keyboard report buttons: 0 and open at once.

// areaEl is the list container carrying the empty-space onContextMenu —
// the role="list" node sits inside it.
const areaEl = (host) => listEl(host).closest('.relative');
const pointer = (type) => doc.dispatchEvent(new Ev(type, { bubbles: true }));

test('a row right-click with the button held opens the menu on release', async () => {
  const { host } = await mountPane({ '/w': [entry('/w', 'a.txt')] });
  await until(() => row(host, '/w/a.txt'), 'rows never rendered');
  fire(row(host, '/w/a.txt'), 'ContextMenu', { buttons: 2, clientX: 8, clientY: 8 });
  await sleep(20);
  assert.equal(buttons(host, 'Rename').length, 0, 'the menu opened while the button was still down');
  pointer('pointerup');
  await until(() => buttons(host, 'Rename').length === 1, 'the menu never opened on release');
  unmount(host);
});

test('a row right-click with no button down opens the menu at once', async () => {
  const { host } = await mountPane({ '/w': [entry('/w', 'a.txt')] });
  await until(() => row(host, '/w/a.txt'), 'rows never rendered');
  fire(row(host, '/w/a.txt'), 'ContextMenu', { buttons: 0, clientX: 8, clientY: 8 });
  await until(() => buttons(host, 'Rename').length === 1, 'the menu never opened');
  unmount(host);
});

test('the empty-space menu also waits for the release', async () => {
  const { host } = await mountPane({ '/w': [entry('/w', 'a.txt')] });
  await until(() => row(host, '/w/a.txt'), 'rows never rendered');
  fire(areaEl(host), 'ContextMenu', { buttons: 2, clientX: 8, clientY: 8 });
  await sleep(20);
  assert.equal(buttons(host, 'New folder').length, 0, 'the empty menu opened while the button was still down');
  pointer('pointerup');
  await until(() => buttons(host, 'New folder').length === 1, 'the empty menu never opened on release');
  unmount(host);
});

test('a pointercancel instead of pointerup opens no menu', async () => {
  const { host } = await mountPane({ '/w': [entry('/w', 'a.txt')] });
  await until(() => row(host, '/w/a.txt'), 'rows never rendered');
  fire(row(host, '/w/a.txt'), 'ContextMenu', { buttons: 2, clientX: 8, clientY: 8 });
  await sleep(20);
  pointer('pointercancel');
  pointer('pointerup');
  await sleep(30);
  assert.equal(buttons(host, 'Rename').length, 0, 'the menu opened after a cancel');
  unmount(host);
});

// ---------- Open in browser (chapter 2b) ----------

test('a file row offers Open in browser, which opens the document tab and brings the pane forward', async () => {
  mockApi({
    'GET /api/fs/list': listing({ '/w': [entry('/w', 'a.txt'), entry('/w', 'docs', 'folder')] }),
    'POST /api/conversations/c_f/browser/tabs': [201, { data: { open: true, page: { url: '/w/a.txt', file: '/w/a.txt' } } }],
    'POST /api/fs/transfer': { done: [], failed: null },
    'POST /api/fs/delete': { done: [], failed: null },
    'POST /api/fs/entries': [200, { name: 'x', path: '/w/x', kind: 'file' }],
    'POST /api/fs/rename': [200, { name: 'x', path: '/w/x', kind: 'file' }],
    'PUT /api/fs/upload': [200, { done: [], failed: null }],
  });
  const r = { id: 'c_f', sel: { runtime: 'harness', workspace: '/w' }, info: {}, files: [], panes: {}, view: null };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${FilesPane} room=${r} place=${{ workspace: '/w' }}
    roots=${{ status: 'ready', list: ['/w'], error: null, reload: () => {} }} active=${true} />`, host);
  try {
    await until(() => row(host, '/w/a.txt'), 'the listing never rendered');
    click(byLabel(host, 'Actions for a.txt'));
    await until(() => buttons(host, 'Open in browser').length === 1, 'the Open in browser item never rendered');
    // A folder's menu does not offer it.
    click(byLabel(host, 'Actions for docs'));
    await until(() => buttons(host, 'Rename').length === 1, 'the folder menu never opened');
    assert.equal(buttons(host, 'Open in browser').length, 0, 'a folder offered Open in browser');
    // Back to the file's menu and take the action.
    fire(doc.body, 'pointerdown', { bubbles: true });
    await sleep(20);
    click(byLabel(host, 'Actions for a.txt'));
    await until(() => buttons(host, 'Open in browser').length === 1, 'the file menu never reopened');
    click(buttons(host, 'Open in browser')[0]);
    await until(() => r.pane === 'browser', 'the Browser pane did not come forward');
    const post = calls.find((c) => c.method === 'POST' && c.url.endsWith('/browser/tabs'));
    assert.ok(post, 'the tabs route was never called');
    assert.deepEqual(post.body, { path: '/w/a.txt', reuse: true });
    assert.equal(r.paneLast, 'browser');
  } finally { unmount(host); }
});

test('a draft room\'s file menu offers no Open in browser', async () => {
  mockApi({
    'GET /api/fs/list': listing({ '/w': [entry('/w', 'a.txt')] }),
    'POST /api/fs/transfer': { done: [], failed: null },
    'POST /api/fs/delete': { done: [], failed: null },
    'POST /api/fs/entries': [200, { name: 'x', path: '/w/x', kind: 'file' }],
    'POST /api/fs/rename': [200, { name: 'x', path: '/w/x', kind: 'file' }],
    'PUT /api/fs/upload': [200, { done: [], failed: null }],
  });
  const r = { id: null, sel: { runtime: 'harness', workspace: '/w' }, info: {}, files: [], panes: {}, view: null };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${FilesPane} room=${r} place=${{ workspace: '/w' }}
    roots=${{ status: 'ready', list: ['/w'], error: null, reload: () => {} }} active=${true} />`, host);
  try {
    await until(() => row(host, '/w/a.txt'), 'the listing never rendered');
    click(byLabel(host, 'Actions for a.txt'));
    await until(() => buttons(host, 'Rename').length === 1, 'the row menu never opened');
    assert.equal(buttons(host, 'Open in browser').length, 0, 'a draft offered Open in browser');
  } finally { unmount(host); }
});
