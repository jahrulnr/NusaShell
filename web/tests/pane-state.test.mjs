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
const { viewOf, applyView, PANE_MESSAGE_MAX } = await import('../lib/views.js');
const { FilesPane } = await import('../components/sidepane.js');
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
  draft: '', refs: [], quotes: [], files: [], recording: null,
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

// ---------- FilesPane ----------

const listing = (path, dirs = []) => ({
  path,
  parent: path.replace(/\/[^/]+$/, '') || '/',
  dirs: dirs.map((name) => ({ name, path: path + '/' + name, hidden: false })),
  files: [],
  truncated: false,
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
