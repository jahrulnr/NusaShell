// .code-workspace import/save in the project draft: workspace rows are an
// opt-in of the folder browser, imports append unique resolved roots and
// patch only the fields the file carries, and saving confirms a digest-bound
// replacement without touching the project API.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state, emit } from '../lib/store.js';
import { FolderBrowser } from '../components/folders.js';
import { ProjectDialog } from '../components/projects.js';

const fire = (el, type, props = {}) => {
  const e = new Ev(type, { bubbles: true });
  Object.assign(e, props);
  el.dispatchEvent(e);
  return e;
};
const click = (el) => fire(el, 'click', { detail: 0 });
const byText = (root, tag, text) => [...root.querySelectorAll(tag)].filter((el) => el.textContent.trim() === text);
const oneText = (root, tag, text) => byText(root, tag, text)[0];
const inputValue = (el) => el?.value ?? el?.getAttribute?.('value');
const setInput = (el, value) => { el.value = value; fire(el, 'input'); };
const host = () => {
  const h = doc.createElement('div');
  doc.body.appendChild(h);
  return h;
};
const project = (over = {}) => ({
  id: 'p_1', name: 'Site', folders: ['/work/site'], pinned: false, instructions: '',
  memoryGlobalEnabled: true, memoryProjectEnabled: true, localModelsOnly: false,
  threads: 0, createdAt: '2026-11-01T09:00:00Z', updatedAt: '2026-12-01T09:00:00Z', ...over,
});
const listing = (path, entries = []) => ({
  path,
  parent: '/',
  roots: [],
  truncated: false,
  entries,
});
const workspaceEntry = (path = '/work/team.code-workspace', hidden = false) => ({
  name: path.split('/').pop(), path, hidden, workspaceFile: true,
});
const folderEntry = (path) => ({ name: path.split('/').pop(), path, hidden: false });

function serveBrowse(entries = [workspaceEntry()]) {
  mockApi({
    'GET /api/fs/browse': (call) => {
      const u = new URL(call.url, 'http://localhost');
      return [200, listing(u.searchParams.get('path') || '/work', entries)];
    },
  });
}
function mountProject(p) {
  const h = host();
  render(html`<${ProjectDialog} project=${p} onClose=${() => {}} />`, h);
  return h;
}
function answerConfirm(yes) {
  const q = state.confirm;
  assert.ok(q, 'a confirmation is not open');
  state.confirm = null;
  emit();
  q.resolve(yes);
}

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  state.projects = { status: 'ready', error: null, items: [project()] };
  state.projectEdit = null;
  state.confirm = null;
  state.toasts = [];
});

test('legacy folder browsing stays directory-only while opt-in rows use a file icon and import on click', async () => {
  serveBrowse();
  const h = host();
  render(html`<${FolderBrowser} scroll="list" start="/work" onPick=${() => {}} onCancel=${() => {}} />`, h);
  await sleep(30);
  assert.equal(new URL(calls[0].url, 'http://localhost').searchParams.get('workspaceFiles'), null, 'legacy browsing sent the opt-in flag');
  assert.equal(h.textContent.includes('team.code-workspace'), true, 'the test fixture row renders when the server sends it, but legacy clients never ask for it');
  render(null, h);

  calls.length = 0;
  const imported = [];
  render(html`<${FolderBrowser} scroll="list" start="/work" onPick=${() => {}} onCancel=${() => {}} onWorkspace=${(r) => imported.push(r)} />`, h);
  await sleep(30);
  assert.equal(new URL(calls[0].url, 'http://localhost').searchParams.get('workspaceFiles'), 'true', 'the project picker did not opt in');
  const row = oneText(h, 'button', 'team.code-workspace');
  assert.ok(row, 'the workspace row is missing');
  assert.ok(row.querySelector('svg'), 'the row has no icon');
  mockApi({
    'GET /api/fs/browse': (call) => {
      const u = new URL(call.url, 'http://localhost');
      return [200, listing(u.searchParams.get('path') || '/work', [workspaceEntry()])];
    },
    'GET /api/fs/code-workspace': { folders: ['/work/one'], skipped: [] },
  });
  click(row);
  await sleep(40);
  assert.equal(calls.some((c) => c.url.startsWith('/api/fs/code-workspace')), true, 'clicking the file did not resolve it');
  assert.equal(imported.length, 1, 'the resolved import did not reach the caller');
  render(null, h);
});

test('hidden workspace files follow the Hidden toggle and the empty copy names both kinds', async () => {
  mockApi({
    'GET /api/fs/browse': (call) => {
      const u = new URL(call.url, 'http://localhost');
      return [200, listing(u.searchParams.get('path') || '/work', [workspaceEntry('/work/.hidden.code-workspace', true)])];
    },
  });
  const h = host();
  render(html`<${FolderBrowser} scroll="list" start="/work" onPick=${() => {}} onCancel=${() => {}} onWorkspace=${() => {}} />`, h);
  await sleep(30);
  assert.equal(h.textContent.includes('.hidden.code-workspace'), false, 'a hidden workspace file showed before Hidden was on');
  assert.ok(h.textContent.includes('No subfolders or workspace files here.'), 'the empty copy still names only folders');
  const hidden = [...h.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Hidden');
  click(hidden);
  await sleep(20);
  assert.equal(h.textContent.includes('.hidden.code-workspace'), true, 'Hidden did not reveal the workspace file');
  render(null, h);
});

test('import appends roots in file order without duplicates and patches only present nusashell fields', async () => {
  mockApi({
    'GET /api/fs/browse': (call) => {
      const u = new URL(call.url, 'http://localhost');
      return [200, listing(u.searchParams.get('path') || '/work', [workspaceEntry()])];
    },
    'GET /api/fs/code-workspace': {
      folders: ['/work/one', '/work/two', '/work/existing', '/work/one'],
      nusashell: { name: '', pinned: true, memoryGlobalEnabled: false },
      skipped: ['missing', 'https://example.test/x'],
    },
  });
  const h = mountProject({ isNew: true, name: 'Keep me', folders: ['/work/existing'], instructions: 'Original', pinned: false });
  await sleep(30);
  click(oneText(h, 'button', 'team.code-workspace'));
  await sleep(50);
  const rows = [...h.querySelectorAll('[title^="/work/"]')].map((el) => el.getAttribute('title'));
  assert.deepEqual(rows, ['/work/existing', '/work/one', '/work/two'], 'roots did not append atomically in deduplicated file order');
  assert.equal(rows.filter((x) => x === '/work/existing').length, 1, 'the existing root duplicated');
  const nameInput = h.querySelector('input');
  assert.equal(inputValue(nameInput), '', 'present empty project name was not applied');
  const pin = [...h.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Pin project');
  assert.equal(pin.getAttribute('aria-checked'), 'true', 'present pinned did not apply');
  const globalMemory = [...h.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Enable global memory');
  assert.equal(globalMemory.getAttribute('aria-checked'), 'false', 'present false memory flag did not apply');
  const projectMemory = [...h.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Enable project memory');
  assert.equal(projectMemory.getAttribute('aria-checked'), 'true', 'absent project memory flag was changed');
  const area = h.querySelector('textarea');
  assert.equal(inputValue(area), 'Original', 'absent instructions were cleared');
  assert.ok(h.textContent.includes('Skipped: missing, https://example.test/x'), 'skipped entries are not surfaced in the draft');
  assert.equal(h.textContent.includes('No subfolders or workspace files here.'), false, 'the browser did not close after a successful import');
  render(null, h);
});

test('a malformed or unreadable workspace leaves folders unchanged and keeps the error in the browser', async () => {
  mockApi({
    'GET /api/fs/browse': (call) => {
      const u = new URL(call.url, 'http://localhost');
      return [200, listing(u.searchParams.get('path') || '/work', [workspaceEntry()])];
    },
    'GET /api/fs/code-workspace': [400, { code: 'invalid_argument', detail: 'the workspace file is malformed' }],
  });
  const h = mountProject({ isNew: true, name: '', folders: ['/work/existing'] });
  await sleep(30);
  click(oneText(h, 'button', 'team.code-workspace'));
  await sleep(50);
  assert.ok(h.textContent.includes('the workspace file is malformed'), 'the import error is not local to the browser');
  assert.equal((h.textContent.match(/\/work\/existing/g) || []).length > 0, true, 'the existing folder disappeared');
  assert.equal(h.textContent.includes('/work/one'), false, 'a failed import partially changed the folder list');
  assert.ok(oneText(h, 'button', 'team.code-workspace'), 'the browser closed on failure');
  render(null, h);
});

test('save workspace conflict cancel writes nothing, confirm retries with the digest, and no project API is called', async () => {
  let writes = 0;
  mockApi({
    'GET /api/fs/browse': (call) => {
      const u = new URL(call.url, 'http://localhost');
      return [200, listing(u.searchParams.get('path') || '/work/site', [])];
    },
    'PUT /api/fs/code-workspace': () => {
      writes++;
      if (writes <= 2) return [409, { code: 'name_exists', detail: 'the name is taken', digest: 'digest-1' }];
      return { path: '/work/site/Site.code-workspace' };
    },
    'PUT /api/projects/p_1': [500, { code: 'internal', detail: 'must not be called' }],
    'POST /api/projects': [500, { code: 'internal', detail: 'must not be called' }],
  });
  const h = mountProject(project());
  await sleep(30);
  click(oneText(h, 'button', 'Save workspace'));
  await sleep(30);
  click(oneText(h, 'button', 'Choose folder'));
  await sleep(30);
  const fileInput = [...h.querySelectorAll('input')].find((i) => inputValue(i)?.endsWith('.code-workspace'));
  assert.ok(fileInput, 'the editable File name field is missing');
  assert.equal(inputValue(fileInput), 'Site.code-workspace');

  click(byText(h, 'button', 'Save workspace').at(-1));
  await sleep(50);
  assert.equal(writes, 1, 'the no-clobber write did not run first');
  assert.equal(state.confirm?.title, 'Replace workspace file?');
  assert.equal(state.confirm?.body, 'Site.code-workspace');
  answerConfirm(false);
  await sleep(30);
  assert.equal(writes, 1, 'cancel still wrote over the existing file');

  click(byText(h, 'button', 'Save workspace').at(-1));
  await sleep(50);
  assert.equal(writes, 2, 'the explicit retry did not run');
  answerConfirm(true);
  await sleep(50);
  assert.equal(writes, 3, 'confirmation did not retry with the digest');
  const confirmed = calls.filter((c) => c.method === 'PUT' && c.url === '/api/fs/code-workspace').at(-1);
  assert.equal(confirmed.body.digest, 'digest-1');
  assert.equal(confirmed.body.folders.length, 1);
  assert.equal(confirmed.body.nusashell.pinned, false, 'false project scalar was not sent');
  assert.equal(confirmed.body.nusashell.instructions, '', 'empty instructions were not sent');
  assert.equal(calls.some((c) => c.url.startsWith('/api/projects') && c.method !== 'GET'), false, 'saving a workspace mutated the project');
  assert.equal(state.toasts[0]?.message, 'Saved workspace file /work/site/Site.code-workspace.');
  render(null, h);
});

test('a stale confirmed digest shows an error, preserves the draft, and does not write again', async () => {
  let writes = 0;
  mockApi({
    'GET /api/fs/browse': (call) => {
      const u = new URL(call.url, 'http://localhost');
      return [200, listing(u.searchParams.get('path') || '/work/site', [])];
    },
    'PUT /api/fs/code-workspace': () => {
      writes++;
      if (writes === 1) return [409, { code: 'name_exists', detail: 'the name is taken', digest: 'digest-1' }];
      return [409, { code: 'file_changed', detail: 'the file changed since it was read' }];
    },
  });
  const h = mountProject(project());
  await sleep(30);
  click(oneText(h, 'button', 'Save workspace'));
  await sleep(30);
  click(oneText(h, 'button', 'Choose folder'));
  await sleep(30);
  click(byText(h, 'button', 'Save workspace').at(-1));
  await sleep(50);
  answerConfirm(true);
  await sleep(50);
  assert.equal(writes, 2);
  assert.ok(h.textContent.includes('the file changed since it was read'), 'the stale digest error is not shown');
  const fileInput = [...h.querySelectorAll('input')].find((i) => inputValue(i)?.endsWith('.code-workspace'));
  assert.ok(fileInput, 'the failed write discarded the workspace filename draft');
  assert.equal(writes, 2, 'a stale digest retried itself');
  render(null, h);
});

test('navigation clears a workspace import error', async () => {
  mockApi({
    'GET /api/fs/browse': (call) => {
      const u = new URL(call.url, 'http://localhost');
      const path = u.searchParams.get('path') || '/work';
      return [200, listing(path, path === '/work' ? [workspaceEntry(), folderEntry('/work/sub')] : [])];
    },
    'GET /api/fs/code-workspace': [400, { code: 'invalid_argument', detail: 'the workspace file is malformed' }],
  });
  const h = host();
  render(html`<${FolderBrowser} scroll="list" start="/work" onPick=${() => {}} onCancel=${() => {}} onWorkspace=${() => {}} />`, h);
  await sleep(30);
  click(oneText(h, 'button', 'team.code-workspace'));
  await sleep(40);
  assert.ok(h.textContent.includes('the workspace file is malformed'), 'the import error did not render');
  click(oneText(h, 'button', 'sub'));
  await sleep(40);
  assert.equal(h.textContent.includes('the workspace file is malformed'), false, 'navigation kept the old workspace error');
  render(null, h);
});

test('a pending workspace import disables Parent and cannot land after typed navigation', async () => {
  let release;
  const imported = [];
  mockApi({
    'GET /api/fs/browse': (call) => {
      const u = new URL(call.url, 'http://localhost');
      const path = u.searchParams.get('path') || '/work';
      return [200, listing(path, path === '/work' ? [workspaceEntry()] : [])];
    },
    'GET /api/fs/code-workspace': () => new Promise((resolve) => { release = () => resolve({ folders: ['/work/late'], skipped: [] }); }),
  });
  const h = host();
  render(html`<${FolderBrowser} scroll="list" start="/work" onPick=${() => {}} onCancel=${() => {}} onWorkspace=${(r) => imported.push(r)} />`, h);
  await sleep(30);
  click(oneText(h, 'button', 'team.code-workspace'));
  await sleep(20);
  const parent = [...h.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Parent folder');
  assert.ok(parent.getAttribute('disabled') !== null, 'Parent stayed enabled during the workspace import');
  const input = [...h.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Folder path');
  setInput(input, '/elsewhere');
  fire(input, 'keydown', { key: 'Enter' });
  await sleep(40);
  release();
  await sleep(40);
  assert.equal(imported.length, 0, 'the pre-navigation workspace answer still imported');
  render(null, h);
});
