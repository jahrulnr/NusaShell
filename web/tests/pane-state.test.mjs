// The side panes' kept state: parentOf/nearestListable walk a gone folder
// up to the nearest listing ancestor, viewOf/applyView carry doc.panes
// under the write and restore rules, and the Files and Git panes read and
// write r.panes — all against the DOM shim and mockApi.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { parentOf, nearestListable } = await import('../lib/pane-state.js');
const { drivesAbove, rootOf } = await import('../lib/place.js');
const { viewOf, applyView, PANE_MESSAGE_MAX } = await import('../lib/views.js');
const { FilesPane } = await import('../components/filespane.js');
const { rootOptions } = await import('../components/pickers.js');
const { GitPane } = await import('../components/git.js');

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
});

// until waits, bounded, for the rendered state a check reads.
async function until(check, message = '') {
  for (let t = 0; t < 2000; t += 10) {
    const found = check();
    if (found) return found;
    await sleep(10);
  }
  const found = check();
  if (!found && message) assert.fail(message);
  return found;
}

const fire = (el, type, props = {}) => {
  const e = new Ev(type, { bubbles: true });
  Object.assign(e, props);
  el.dispatchEvent(e);
  return e;
};

// ---------- pane-state ----------

test('P1 parentOf strips the last segment on either separator and stops at the root', () => {
  assert.equal(parentOf('/a/b/c'), '/a/b');
  assert.equal(parentOf('C:\\x\\y'), 'C:\\x');
  assert.equal(parentOf('/a'), '');
  assert.equal(parentOf(''), '');
});

test('P2 nearestListable walks up past a missing folder and notes it', async () => {
  const list = async (p) => { if (p === '/a/b') return {}; throw new Error('gone'); };
  assert.deepEqual(await nearestListable('/a/b/c', list), { path: '/a/b', note: true });
});

test('P3 nearestListable answers the asked folder unnoted when it lists', async () => {
  const list = async () => ({});
  assert.deepEqual(await nearestListable('/a/b', list), { path: '/a/b', note: false });
});

test('P4 nearestListable answers an empty path with the note when nothing lists', async () => {
  const list = async () => { throw new Error('gone'); };
  assert.deepEqual(await nearestListable('/a/b', list), { path: '', note: true });
});

// ---------- views.js doc.panes ----------

// viewRoom is the minimum viewOf reads: composer fields empty, panes the
// subject.
const viewRoom = (panes) => ({
  draft: '', refs: [], quotes: [], files: [],
  pane: undefined, paneKept: '', browserUrl: '', panes,
});

test('V1 viewOf writes doc.panes.files only when the path is set', () => {
  const doc = viewOf(viewRoom({ files: { path: '/a/b', hidden: true } }));
  assert.deepEqual(doc.panes.files, { path: '/a/b', hidden: true });
  const empty = viewOf(viewRoom({ files: { path: '', hidden: true } }));
  assert.equal(empty.panes?.files, undefined, 'an empty path still wrote files');
});

test('V2 viewOf cuts a git.message at PANE_MESSAGE_MAX and keeps a shorter one whole', () => {
  const doc = viewOf(viewRoom({ git: { root: '/r', message: 'x'.repeat(PANE_MESSAGE_MAX + 1) } }));
  assert.equal(doc.panes.git.message.length, PANE_MESSAGE_MAX);
  const whole = viewOf(viewRoom({ git: { root: '/r', message: 'x'.repeat(PANE_MESSAGE_MAX) } }));
  assert.equal(whole.panes.git.message.length, PANE_MESSAGE_MAX);
});

test('V3 applyView(viewOf(room)) round-trips r.panes', () => {
  const panes = { files: { path: '/a/b', hidden: true }, git: { root: '/r', message: 'draft' } };
  const doc = viewOf(viewRoom(panes));
  const fresh = viewRoom(undefined);
  applyView(fresh, doc, true);
  assert.deepEqual(fresh.panes, panes);
});

test('V4 applyView never overwrites an existing r.panes', () => {
  const kept = { files: { path: '/mine', hidden: false } };
  const fresh = viewRoom(kept);
  applyView(fresh, { panes: { files: { path: '/other', hidden: true }, git: { root: '/r', message: 'm' } } }, true);
  assert.deepEqual(fresh.panes, kept);
});

test('V5 applyView drops wrong types and unknown keys', () => {
  const fresh = viewRoom(undefined);
  applyView(fresh, { panes: {
    files: { path: 5, hidden: 'yes' },
    git: { root: '/r', message: 'm' },
    x: { anything: true },
  } }, true);
  assert.equal(fresh.panes.files, undefined, 'a non-string path kept files');
  assert.deepEqual(fresh.panes.git, { root: '/r', message: 'm' });
  assert.equal(fresh.panes.x, undefined, 'an unknown key survived');

  const badHidden = viewRoom(undefined);
  applyView(badHidden, { panes: { files: { path: '/a', hidden: 'yes' } } }, true);
  assert.deepEqual(badHidden.panes.files, { path: '/a', hidden: false });
});

test('V6 viewOf never writes an empty panes object', () => {
  assert.equal('panes' in viewOf(viewRoom({})), false);
  assert.equal('panes' in viewOf(viewRoom({ files: { path: '' }, git: { root: '', message: '' } })), false);
});

test('V7 a kept board slice survives the view landing before the project id is known', () => {
  const fresh = viewRoom(undefined);
  applyView(fresh, { panes: { board: { projectId: 'p_growth', ticket: '7', filters: { q: 'needle' }, scroll: 40 } } }, true);
  assert.equal(fresh.panes.board?.projectId, 'p_growth', 'the board slice was dropped while the project id was unknown');
  assert.deepEqual(fresh.panes.board?.view, { name: 'ticket', ref: '7' });
  assert.equal(fresh.panes.board?.filters.q, 'needle');
  assert.equal(fresh.panes.board?.scrollTop, 40);
});

// ---------- place.js ----------

// rootOf holds a path below a folder after either separator, so a Windows
// room folder matches the way a unix one does (#351).
test('R1 rootOf matches below a folder on either separator, never a sibling prefix', () => {
  assert.equal(rootOf(['C:\\work'], 'C:\\work\\src'), 'C:\\work');
  assert.equal(rootOf(['C:\\work'], 'C:\\workshop'), '');
  assert.equal(rootOf(['/work'], '/work/src'), '/work');
  assert.equal(rootOf(['/work'], '/workshop'), '');
  assert.equal(rootOf(['C:\\'], 'C:\\data'), 'C:\\');
  assert.equal(rootOf(['/'], '/etc'), '/');
});

// drivesAbove is the Up rule for a drive root: only a listing with no
// parent and more than one fs root has drives beside it (#351).
test('R2 drivesAbove holds only at a parentless listing with 2+ roots', () => {
  const two = [{ name: 'C:', path: 'C:\\' }, { name: 'D:', path: 'D:\\' }];
  assert.equal(drivesAbove({ parent: '', roots: two }), true);
  assert.equal(drivesAbove({ parent: 'C:\\', roots: two }), false);
  assert.equal(drivesAbove({ roots: [{ name: '/', path: '/' }] }), false);
});

// ---------- FilesPane ----------

const listing = (path, dirs = [], files = []) => ({
  path,
  parent: path.replace(/\/[^/]+$/, '') || '/',
  roots: [],
  entries: [
    ...dirs.map((name) => ({ name, path: path + '/' + name, kind: 'folder' })),
    ...files.map((f) => ({ name: f.name || f, path: f.path || path + '/' + (f.name || f), kind: 'file', size: f.size ?? 0 })),
  ],
  total: dirs.length + files.length,
  offset: 0,
  limit: 500,
  hasMore: false,
});

const fsList = (table) => (call) => {
  const p = new URL(call.url, 'http://localhost').searchParams.get('path');
  if (p in table) {
    const v = table[p];
    return Array.isArray(v) ? v : [200, v];
  }
  return [404, { code: 'not_found', detail: 'no such directory' }];
};

const filesRoom = (panes) => ({
  id: 'c_f', sel: { runtime: 'harness', workspace: '/a' }, info: {},
  files: [], panes, view: null,
});
const filesRoots = (list) => ({ status: 'ready', list, error: null, reload: () => {} });
const mountFiles = (r, roots) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${FilesPane} room=${r} place=${{ workspace: '/a' }} roots=${roots} />`, host);
  return host;
};
const pathInput = (host) => [...host.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === 'Folder path');
const inputValue = (el) => el?.value ?? el?.getAttribute('value') ?? '';
const listCalls = (p) => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/fs/list')
  && new URL(c.url, 'http://localhost').searchParams.get('path') === p);
const isDisabled = (el) => el.disabled === true || el.hasAttribute('disabled');

test('F1 a restored folder inside a root is shown and listed', async () => {
  mockApi({ 'GET /api/fs/list': fsList({ '/a/sub': listing('/a/sub', ['inner']) }) });
  const r = filesRoom({ files: { path: '/a/sub', hidden: false } });
  const host = mountFiles(r, filesRoots(['/a']));
  await until(() => host.textContent.includes('inner'), 'the restored folder never listed');
  assert.equal(r.panes.files.path, '/a/sub');
  assert.equal(host.textContent.includes('That folder is gone'), false);
  host.remove();
});

test('F2 a missing restored folder shows the note and the nearest parent', async () => {
  mockApi({ 'GET /api/fs/list': fsList({ '/a': listing('/a', ['keep']) }) });
  const r = filesRoom({ files: { path: '/a/gone/deep', hidden: false } });
  const host = mountFiles(r, filesRoots(['/a']));
  await until(() => host.textContent.includes('That folder is gone. Showing its nearest parent.'), 'the gone note never showed');
  await until(() => host.querySelector('[data-file-row="/a/keep"]'), 'the parent listing never rendered');
  assert.equal(r.panes.files.path, '/a');
  host.remove();
});

// F3: at a drive root with other drives beside it, Up opens the drive
// list — the drives are folder rows, the field empties for typing, and
// no request fires until a row or a typed path picks a place (#351).
test('F3 Up at a drive root lists the drives; a row lists that drive', async () => {
  const roots = [{ name: 'C:', path: 'C:\\' }, { name: 'D:', path: 'D:\\' }];
  const win = (path) => ({ path, parent: '', roots, entries: [], total: 0, offset: 0, limit: 500, hasMore: false });
  mockApi({ 'GET /api/fs/list': fsList({ 'C:\\': win('C:\\'), 'D:\\': win('D:\\') }) });
  const r = filesRoom({});
  const host = mountFiles(r, filesRoots(['C:\\']));
  const up = () => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Up one folder');
  const box = () => pathInput(host);
  await until(() => inputValue(box()) === 'C:\\', 'the C:\\ listing never showed');
  assert.equal(isDisabled(up()), false, 'Up stays enabled at a drive root with drives beside it');
  const sent = calls.filter((c) => c.url.startsWith('/api/fs/list')).length;
  up().click();
  await until(() => [...host.querySelectorAll('button')].some((b) => b.textContent.trim() === 'D:'), 'the drive rows never rendered');
  assert.ok([...host.querySelectorAll('button')].some((b) => b.textContent.trim() === 'C:'), 'the C: row is missing');
  assert.equal(inputValue(box()), '', 'the path field empties in the drive list');
  assert.equal(box().getAttribute('placeholder'), 'Drives');
  assert.equal(isDisabled(up()), true, 'Up is disabled inside the drive list');
  assert.equal(calls.filter((c) => c.url.startsWith('/api/fs/list')).length, sent, 'opening the drive list sent a request');
  assert.equal(r.panes.files.path, 'C:\\', 'the kept path stays the real folder');
  [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'D:').click();
  await until(() => listCalls('D:\\').length === 1, 'the D: row never listed D:\\');
  host.remove();
});

// F4: a single fs root stops Up at /, and no drive or root button ever
// renders in the header — the drives live in the list, not the chrome
// (#351).
test('F4 Up stops at the unix root and the header has no drive buttons', async () => {
  mockApi({ 'GET /api/fs/list': fsList({ '/': { path: '/', parent: '', roots: [{ name: '/', path: '/' }], entries: [{ name: 'etc', path: '/etc', kind: 'folder' }], total: 1, offset: 0, limit: 500, hasMore: false } }) });
  const host = mountFiles(filesRoom({ files: { path: '/', hidden: false } }), filesRoots(['/']));
  const up = () => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Up one folder');
  await until(() => host.querySelector('[data-file-row="/etc"]'), 'the root listing never rendered');
  assert.equal(isDisabled(up()), true, 'Up is disabled at the single unix root');
  for (const t of ['C:', 'D:', '/']) {
    assert.equal([...host.querySelectorAll('button')].some((b) => b.textContent.trim() === t), false, `a "${t}" button rendered`);
  }
  host.remove();
});

// F5: the path field navigates on Enter and puts the shown path back on
// Escape, without a request for text that was never asked for (#351).
test('F5 a typed path lists on Enter; Escape restores the shown path', async () => {
  mockApi({ 'GET /api/fs/list': fsList({ '/a': listing('/a'), '/tmp/other': listing('/tmp/other') }) });
  const host = mountFiles(filesRoom({}), filesRoots(['/a']));
  await until(() => pathInput(host), 'the path input never rendered');
  const box = pathInput(host);
  box.value = '/tmp/other';
  fire(box, 'input');
  await sleep(10);
  fire(box, 'keydown', { key: 'Enter' });
  await until(() => listCalls('/tmp/other').length === 1, 'Enter never listed the typed path');
  await until(() => inputValue(pathInput(host)) === '/tmp/other', 'the field never showed the listed path');

  const box2 = pathInput(host);
  box2.value = '/tmp/elsewhere';
  fire(box2, 'input');
  await sleep(10);
  const sent = calls.length;
  fire(box2, 'keydown', { key: 'Escape' });
  await until(() => inputValue(pathInput(host)) === '/tmp/other', 'Escape did not restore the shown path');
  assert.equal(listCalls('/tmp/elsewhere').length, 0, 'Escape sent a request for the discarded text');
  assert.equal(calls.length, sent, 'Escape sent a request');
  host.remove();
});

// F6: the Folder select is the room-folder picker — only when the place
// has two folders to pick between (#351).
test('F6 the Folder select renders only when the place has two folders', async () => {
  const folderSelect = (host) => [...host.querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === 'Folder');
  mockApi({ 'GET /api/fs/list': fsList({ '/a': listing('/a'), '/b': listing('/b') }) });
  const two = mountFiles(filesRoom({}), filesRoots(['/a', '/b']));
  await until(() => folderSelect(two), 'the Folder select never rendered for two folders');
  two.remove();

  mockApi({ 'GET /api/fs/list': fsList({ '/a': listing('/a') }) });
  const one = mountFiles(filesRoom({}), filesRoots(['/a']));
  await until(() => one.textContent.includes('This folder is empty.'), 'the one-folder listing never rendered');
  assert.equal(folderSelect(one), undefined, 'a Folder select rendered for a single folder');
  one.remove();
});

// F7: rootOptions names each root by its last segment on either separator,
// with an "Other folder" row first when path sits outside every root.
test('F7 rootOptions leads with Other folder outside the roots and splits on both separators', () => {
  assert.deepEqual(rootOptions(['/a/b', 'D:\\data'], '/x').map((o) => o.text), ['Other folder', 'b', 'data']);
  assert.deepEqual(rootOptions(['/a/b', 'D:\\data'], '/a/b/c').map((o) => o.text), ['b', 'data']);
});

// F8: a Windows path inside a room folder marks that folder in the Folder
// select — rootOf's either-separator match is what keeps it off "Other
// folder" (#351).
test('F8 the Folder select marks the Windows root a listed path sits in', async () => {
  mockApi({ 'GET /api/fs/list': fsList({ 'D:\\data\\sub': { path: 'D:\\data\\sub', parent: 'D:\\data', roots: [], entries: [], total: 0, offset: 0, limit: 500, hasMore: false } }) });
  const r = filesRoom({ files: { path: 'D:\\data\\sub', hidden: false } });
  const host = mountFiles(r, filesRoots(['C:\\work', 'D:\\data']));
  const picked = await until(() => {
    const s = [...host.querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === 'Folder');
    return s?._slim?.data?.find((o) => o.selected)?.value;
  }, 'the Folder select never marked a root');
  assert.equal(picked, 'D:\\data');
  host.remove();
});

// F9: the drive list's empty field still navigates — a typed path lists
// on Enter and leaves the drive list (#351).
test('F9 a typed path from the drive list lists on Enter', async () => {
  const roots = [{ name: 'C:', path: 'C:\\' }, { name: 'D:', path: 'D:\\' }];
  const win = (path, parent = '') => ({ path, parent, roots, entries: [], total: 0, offset: 0, limit: 500, hasMore: false });
  mockApi({ 'GET /api/fs/list': fsList({ 'C:\\': win('C:\\'), 'D:\\x': win('D:\\x', 'D:\\') }) });
  const host = mountFiles(filesRoom({}), filesRoots(['C:\\']));
  const up = () => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Up one folder');
  const box = () => pathInput(host);
  await until(() => inputValue(box()) === 'C:\\', 'the C:\\ listing never showed');
  up().click();
  await until(() => box().getAttribute('placeholder') === 'Drives', 'the drive list never opened');
  box().value = 'D:\\x';
  fire(box(), 'input');
  await sleep(10);
  fire(box(), 'keydown', { key: 'Enter' });
  await until(() => listCalls('D:\\x').length === 1, 'Enter never listed the typed path');
  host.remove();
});

// ---------- GitPane ----------

const gitRoom = (panes) => ({
  id: 'c_g', sel: { runtime: 'harness' }, info: {}, files: [], panes, view: null,
});
const served = { roots: [{ path: '/w/repo', available: true, repoRoot: '/w/repo' }] };
const gitReading = (changes) => ({
  root: '/w/repo', repoRoot: '/w/repo', branch: 'main', upstream: '', ahead: 0, behind: 0, changes,
});
const mountGit = (r) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${GitPane} place=${{ workspace: '/w' }} room=${r} />`, host);
  return host;
};
const boxValue = (root) => {
  const box = root.querySelector('textarea');
  return box?.value ?? box?.getAttribute('value') ?? '';
};

test('G1 a typed commit message survives an unmount and remount', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': gitReading([]),
  });
  const r = gitRoom({ git: { root: '', message: '' } });
  const host = mountGit(r);
  await until(() => host.querySelector('textarea'));
  const area = host.querySelector('textarea');
  area.value = 'draft message';
  fire(area, 'input');
  await sleep(10);
  assert.equal(r.panes.git.message, 'draft message', 'the draft never reached r.panes');
  render(null, host);
  const again = mountGit(r);
  await until(() => boxValue(again) === 'draft message', 'the remounted pane lost the draft');
  again.remove();
  host.remove();
});

test('G2 a successful commit clears r.panes.git.message', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': () => gitReading([{ path: 'a.txt', index: 'M' }]),
    'POST /api/git/commit?workspace=%2Fw': { hash: 'abc1234', subject: 'Add the thing', status: gitReading([]) },
  });
  const r = gitRoom({ git: { root: '', message: '' } });
  const host = mountGit(r);
  await until(() => host.querySelector('textarea'));
  const area = host.querySelector('textarea');
  area.value = 'Add the thing';
  fire(area, 'input');
  await sleep(10);
  const commit = () => [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Commit'));
  await until(() => commit() && commit().getAttribute('disabled') === null, 'Commit never enabled');
  commit().click();
  await until(() => calls.some((c) => c.method === 'POST' && c.url.startsWith('/api/git/commit')), 'the commit never posted');
  await until(() => r.panes.git.message === '', 'the draft survived the commit');
  host.remove();
});
