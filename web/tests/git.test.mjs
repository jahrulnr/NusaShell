// The Git tab: the two-list split and badge letters, the pane's rows, its
// operations and their confirmations, the diff dialog's two panels, and the
// tab's visibility — all rendered through the DOM harness against the
// server's own document shapes.
import { calls, mockApi, sleep } from './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { doc, installDOM } from './dom.mjs';
import { Ev } from './dom.mjs';

installDOM();
globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} };

// A browser gives every textarea a value property; the shim keeps Preact's
// value as an attribute until a script assigns the property. Model the
// property, so the commit box reads its text the way the owner sees it.
Object.defineProperty(Object.getPrototypeOf(doc.createElement('div')), 'value', {
  configurable: true,
  get() { return this._value ?? this.getAttribute('value') ?? ''; },
  set(v) { this._value = v == null ? '' : String(v); },
});

// The shim has no layout, so offsetTop is computed for the diff's cells: a
// cell reports the summed heights of the rows above it. A row is 20px —
// times the visual lines a long line wraps to when charsPerRow is set, which
// is how a test gives the wrapped layout a tall row.
let charsPerRow = 0;

function diffRowUnitsHeight(unit) {
  let lines = 1;
  for (const cell of unit.children) {
    const text = cell.children[1]?.textContent ?? '';
    const v = charsPerRow ? Math.max(1, Math.ceil(text.length / charsPerRow)) : 1;
    if (v > lines) lines = v;
  }
  return lines * 20;
}

function diffCellTop(el) {
  const parent = el.parentElement;
  if (!parent) return 0;
  if (parent.classList.contains('contents')) {
    // A grid row: the contents wrappers above it are the rows before it.
    let top = 0;
    for (const sib of parent.parentElement ? [...parent.parentElement.children] : []) {
      if (sib === parent) break;
      if (sib.classList.contains('contents')) top += diffRowUnitsHeight(sib);
    }
    return top;
  }
  if (parent.localName === 'code') {
    // A pair row: the cell is the row, and every element sibling above it
    // is a fixed 20px row.
    let top = 0;
    for (const sib of parent.children) {
      if (sib === el) break;
      top += 20;
    }
    return top;
  }
  return 0;
}

Object.defineProperty(Object.getPrototypeOf(doc.createElement('div')), 'offsetTop', {
  configurable: true,
  get() { return diffCellTop(this); },
});

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, emit } = await import('../lib/store.js');
const { splitChanges, changeBadge, changeName, changeTone, changeDeleted, commitBlock, repoChoices, gitPlaceKey } = await import('../lib/git.js');
const { diffSides } = await import('../lib/gitdiff.js');
const { paneTabs, PaneButtons } = await import('../components/sidepane.js');
const { GitPane } = await import('../components/git.js');

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  state.gitRepos = {};
  state.confirm = null;
  state.toasts = [];
});

// until waits, bounded, for the rendered state a check reads. When the check is
// still false at the end and a message is given, the test fails with it.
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

// labelled finds the control named by its aria-label. The shim's selector
// splits on spaces, so a label with a space is matched by its value.
const labelled = (root, label) => [...root.querySelectorAll('[aria-label]')].find((el) => el.getAttribute('aria-label') === label);

// boxValue is the commit box's text as the browser shows it: the value property
// once the pane has set it, else the value attribute the pane rendered.
const boxValue = (root) => {
  const box = root.querySelector('textarea');
  return box?.value ?? box?.getAttribute('value') ?? '';
};

const fire = (el, type, props = {}) => {
  const e = new Ev(type, { bubbles: true });
  Object.assign(e, props);
  el.dispatchEvent(e);
  return e;
};

// change builds one status record the way the server sends it.
const change = (path, over = {}) => ({ path, ...over });

const reading = (changes, over = {}) => ({
  root: '/w/repo', repoRoot: '/w/repo', branch: 'main', upstream: 'origin/main', ahead: 1, behind: 2,
  changes, ...over,
});

const workingChanges = () => [
  change('internal/service.go', { index: 'M' }),
  change('README.md', { worktree: 'M' }),
  change('old.txt', { worktree: 'D' }),
  change('notes.md', { untracked: true }),
  change('drafts/one.md', { untracked: true }),
  change('drafts/two.md', { untracked: true }),
  change('conflict.go', { conflict: true }),
];

const served = {
  roots: [
    { path: '/w/repo', available: true, repoRoot: '/w/repo' },
    { path: '/w/plain', available: false, reason: 'not_a_repository' },
  ],
};

function mountPane() {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${GitPane} place=${{ workspace: '/w' }} />`, host);
  return host;
}

// ---------- the pure mappings ----------

test('splitChanges separates the index from the working tree', () => {
  const { staged, changes } = splitChanges(workingChanges());
  assert.deepEqual(staged.map((c) => c.path), ['internal/service.go']);
  assert.deepEqual(changes.map((c) => c.path), ['README.md', 'old.txt', 'notes.md', 'drafts/one.md', 'drafts/two.md', 'conflict.go']);
});

test('a path git reports twice lands in both lists', () => {
  const { staged, changes } = splitChanges([change('gone.txt', { index: 'D' }), change('gone.txt', { untracked: true })]);
  assert.deepEqual(staged.map((c) => c.path), ['gone.txt']);
  assert.deepEqual(changes.map((c) => c.path), ['gone.txt']);
});

test('changeBadge letters follow git and the list a row is in', () => {
  assert.equal(changeBadge(change('a', { index: 'M' }), true), 'M');
  assert.equal(changeBadge(change('a', { worktree: 'D' }), false), 'D');
  assert.equal(changeBadge(change('a', { untracked: true }), false), '??');
  assert.equal(changeBadge(change('a', { conflict: true }), false), 'U');
  assert.equal(changeBadge(change('a', {}), false), '');
});

test('changeName keeps the file name and mutes the folder without its slash', () => {
  assert.deepEqual(changeName('internal/service.go'), { dir: 'internal', name: 'service.go' });
  assert.deepEqual(changeName('a/b/c.txt'), { dir: 'a/b', name: 'c.txt' });
  assert.deepEqual(changeName('drafts/one.md'), { dir: 'drafts', name: 'one.md' });
  assert.deepEqual(changeName('README.md'), { dir: '', name: 'README.md' });
});

test('changeTone colors the letter by what it says', () => {
  assert.equal(changeTone(change('a', { conflict: true }), false), 'text-bad');
  assert.equal(changeTone(change('a', { worktree: 'D' }), false), 'text-bad');
  assert.equal(changeTone(change('a', { index: 'D' }), true), 'text-bad');
  assert.equal(changeTone(change('a', { index: 'A' }), true), 'text-ok');
  assert.equal(changeTone(change('a', { untracked: true }), false), 'text-ok');
  assert.equal(changeTone(change('a', { worktree: 'M' }), false), 'text-warn');
  assert.equal(changeTone(change('a', { index: 'M' }), true), 'text-warn');
});

test('changeDeleted strikes only a real delete, never a conflict or an untracked path', () => {
  assert.equal(changeDeleted(change('a', { worktree: 'D' }), false), true);
  assert.equal(changeDeleted(change('a', { index: 'D' }), true), true);
  assert.equal(changeDeleted(change('a', { index: 'D', worktree: 'M' }), true), true);
  assert.equal(changeDeleted(change('a', { conflict: true }), false), false);
  assert.equal(changeDeleted(change('a', { untracked: true }), false), false);
  assert.equal(changeDeleted(change('a', { worktree: 'M' }), false), false);
});

test('commitBlock names the first thing standing between the owner and a commit', () => {
  const status = (changes) => ({ changes });
  const groups = (staged, changes = []) => ({ staged, changes });
  assert.equal(commitBlock(status([change('a', { conflict: true })]), groups([change('b', { index: 'M' })]), 'msg'), 'Resolve the conflicts first');
  assert.equal(commitBlock(status([]), groups([]), 'msg'), 'Stage changes to commit');
  assert.equal(commitBlock(status([]), groups([change('b', { index: 'M' })]), '   '), 'Write a commit message');
  assert.equal(commitBlock(status([]), groups([change('b', { index: 'M' })]), 'msg'), '');
  assert.equal(commitBlock(null, groups([]), ''), '');
});

test('repoChoices keeps the served folders in the place order', () => {
  assert.deepEqual(repoChoices(served.roots).map((r) => r.path), ['/w/repo']);
  assert.deepEqual(repoChoices(undefined), []);
});

test('diffSides marks what changed on each side', () => {
  const same = diffSides('a\nb\n', 'a\nb\n');
  assert.equal(same.compared, true);
  assert.deepEqual(same.left, [
    { text: 'a', kind: 'same', line: 1 }, { text: 'b', kind: 'same', line: 2 },
  ]);
  assert.deepEqual(same.right, same.left);

  const added = diffSides('a\n', 'a\nb\n');
  assert.deepEqual(added.right, [
    { text: 'a', kind: 'same', line: 1 }, { text: 'b', kind: 'add', line: 2 },
  ]);
  assert.deepEqual(added.left, [
    { text: 'a', kind: 'same', line: 1 }, { text: '', kind: 'pad', line: null },
  ]);

  const removed = diffSides('a\nb\n', 'a\n');
  assert.deepEqual(removed.left, [
    { text: 'a', kind: 'same', line: 1 }, { text: 'b', kind: 'del', line: 2 },
  ]);
  assert.deepEqual(removed.right, [
    { text: 'a', kind: 'same', line: 1 }, { text: '', kind: 'pad', line: null },
  ]);

  const replaced = diffSides('a\n', 'b\n');
  assert.deepEqual(replaced.left, [{ text: 'a', kind: 'del', line: 1 }]);
  assert.deepEqual(replaced.right, [{ text: 'b', kind: 'add', line: 1 }]);

  const changedHunk = diffSides('a\nb\nc\nd\n', 'a\nx\nd\n');
  assert.deepEqual(changedHunk.left.map((r) => [r.text, r.kind, r.line]), [
    ['a', 'same', 1], ['b', 'del', 2], ['c', 'del', 3], ['d', 'same', 4],
  ]);
  assert.deepEqual(changedHunk.right.map((r) => [r.text, r.kind, r.line]), [
    ['a', 'same', 1], ['x', 'add', 2], ['', 'pad', null], ['d', 'same', 3],
  ]);
});

test('diffSides gives up on a pair too large to compare and keeps the text', () => {
  const big = Array.from({ length: 12 }, (_, i) => 'line ' + i).join('\n');
  const out = diffSides(big, big + '\nadded', 10);
  assert.equal(out.compared, false);
  assert.ok(out.left.length === 13 && out.right.length === 13);
  assert.ok(out.left.slice(0, 12).every((r) => r.kind === 'same'));
  assert.deepEqual(out.left[12], { text: '', kind: 'pad', line: null });
  assert.ok(out.right.every((r) => r.kind === 'same'));
});

// ---------- the tab ----------

test('paneTabs offers Git only when the server serves a folder, and Board only in a project', () => {
  const ids = (pid, roots) => paneTabs(pid, { roots }).map((t) => t.id);
  assert.deepEqual(ids('', served.roots), ['browser', 'files', 'git', 'terminal']);
  assert.deepEqual(ids('p1', served.roots), ['browser', 'files', 'git', 'board', 'terminal']);
  assert.deepEqual(ids('', [served.roots[1]]), ['browser', 'files', 'terminal']);
  assert.deepEqual(ids('', undefined), ['browser', 'files', 'terminal']);
});

test('five nested repositories are five choices, and Git stays offered', () => {
  const nested = ['repo1', 'repo2', 'repo3', 'repo4', 'repo5'].map((n) => ({ path: `/w/${n}`, available: true, repoRoot: `/w/${n}` }));
  const roots = [{ path: '/w', available: true, repoRoot: '/w' }, ...nested];
  assert.deepEqual(repoChoices(roots).map((r) => r.path), ['/w', '/w/repo1', '/w/repo2', '/w/repo3', '/w/repo4', '/w/repo5']);
  assert.ok(paneTabs('', { roots }).some((t) => t.id === 'git'));
});

test('the pane buttons show Git only when a folder is served', async () => {
  mockApi({ 'GET /api/git?workspace=%2Fw': served });
  const withRepo = doc.createElement('div');
  doc.body.appendChild(withRepo);
  render(html`<${PaneButtons} pane=${null} setPane=${() => {}} room=${{ sel: { workspace: '/w' } }} />`, withRepo);
  assert.ok(await until(() => labelled(withRepo, 'Git')), 'a served folder shows the Git button');
  withRepo.remove();

  state.gitRepos = {};
  mockApi({ 'GET /api/git?workspace=%2Fw': { roots: [served.roots[1]] } });
  const without = doc.createElement('div');
  doc.body.appendChild(without);
  render(html`<${PaneButtons} pane=${null} setPane=${() => {}} room=${{ sel: { workspace: '/w' } }} />`, without);
  await until(() => calls.some((c) => c.url.startsWith('/api/git')));
  await sleep(20);
  assert.equal(labelled(without, 'Git'), undefined, 'no repository means no Git button');
  assert.ok(labelled(without, 'Files'), 'the other buttons stay');
  without.remove();
});

// ---------- the pane ----------

test('untracked files in a folder render as file rows not the folder', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([
      change('drafts/one.md', { untracked: true }),
      change('drafts/two.md', { untracked: true }),
    ]),
  });
  const host = mountPane();
  await until(() => labelled(host, 'Open the diff of drafts/one.md'));
  const openBtn = (path) => labelled(host, 'Open the diff of ' + path);
  assert.equal(openBtn('drafts/'), undefined, 'no row names the folder');
  assert.equal(openBtn('drafts/one.md')?.children[1]?.textContent, 'one.md');
  assert.ok(openBtn('drafts/one.md')?.textContent.includes('drafts'), 'the folder mutes beside the file name');
  assert.equal(openBtn('drafts/two.md')?.children[1]?.textContent, 'two.md');
  host.remove();
});

test('the pane renders the branch, its position, and both groups with badges', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading(workingChanges()),
  });
  const host = mountPane();
  await until(() => host.textContent.includes('Staged Changes'));
  const text = host.textContent;
  assert.ok(text.includes('main'), 'the branch shows');
  assert.ok(labelled(host, 'Pull 2 commits')?.textContent.includes('2') && labelled(host, 'Push 1 commit')?.textContent.includes('1'), 'the upstream position shows');
  assert.ok(text.includes('Staged Changes') && text.includes('Changes'), 'both groups render');
  assert.ok(labelled(host, 'Open the diff of internal/service.go') && labelled(host, 'Open the diff of README.md'), 'rows render their paths');
  for (const label of ['Unstage internal/service.go', 'Stage README.md', 'Discard README.md', 'Delete notes.md', 'Delete drafts/one.md', 'Delete drafts/two.md']) {
    assert.ok(labelled(host, label), 'missing control: ' + label);
  }
  assert.ok(host.textContent.includes('One conflicted file'), 'the conflict strip renders');
  // Badge letters and group counts: what the owner reads on each row. The
  // name comes before its folder inside the row's button; the status letter
  // is the row's last element, toned by what it says.
  assert.ok(host.textContent.includes('Staged Changes1') && host.textContent.includes('Changes6'), 'the group counts show 1 and 6');
  const openBtn = (path) => labelled(host, 'Open the diff of ' + path);
  const letterOf = (path) => {
    const row = openBtn(path)?.parentElement;
    return row?.children[row.children.length - 1];
  };
  assert.equal(openBtn('internal/service.go')?.textContent, 'service.gointernal', 'the name renders before its folder');
  assert.equal(openBtn('README.md')?.textContent, 'README.md', 'a root-level file has no folder');
  assert.equal(openBtn('drafts/one.md')?.children[1]?.textContent, 'one.md', 'a file in a folder shows its name');
  const nameOf = (path) => openBtn(path)?.children[1];
  assert.equal(nameOf('old.txt')?.classList.contains('line-through'), true, 'a deleted file’s name is struck');
  assert.equal(nameOf('internal/service.go')?.classList.contains('line-through'), false, 'a modified file is not');
  const letter = (path) => letterOf(path)?.textContent;
  const tone = (path) => ['text-bad', 'text-ok', 'text-warn', 'text-faint', 'text-muted', 'text-accent']
    .find((c) => letterOf(path)?.classList.contains(c));
  assert.equal(letter('internal/service.go'), 'M');
  assert.equal(letter('README.md'), 'M');
  assert.equal(letter('old.txt'), 'D');
  assert.equal(letter('notes.md'), '??');
  assert.equal(letter('drafts/one.md'), '??');
  assert.equal(letter('drafts/two.md'), '??');
  assert.equal(letter('conflict.go'), 'U');
  assert.equal(tone('old.txt'), 'text-bad', 'a delete reads bad');
  assert.equal(tone('conflict.go'), 'text-bad', 'a conflict reads bad');
  assert.equal(tone('notes.md'), 'text-ok', 'an untracked path reads ok');
  assert.equal(tone('README.md'), 'text-warn', 'a modification reads warn');
  const commit = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Commit'));
  assert.notEqual(commit.getAttribute('disabled'), null, 'Commit waits for a message and a conflict-free index');
  host.remove();
});

test('a scan the server cut short says some repositories may be missing', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': { roots: served.roots, truncated: true },
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([]),
  });
  const host = mountPane();
  await until(() => host.textContent.includes('This folder is too large to scan fully — some repositories may be missing.'));
  host.remove();
});

test('a truncated scan with no repository says so in the empty state', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': { roots: [served.roots[1]], truncated: true },
  });
  const host = mountPane();
  await until(() => host.textContent.includes('This folder is too large to scan fully — no repository was found in the part that was scanned.'));
  // Check again re-reads the place's discovery instead of waiting out the TTL.
  const again = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Check again');
  assert.ok(again, 'the empty state offers Check again');
  const reads = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/git?')).length;
  const had = reads();
  again.click();
  await until(() => reads() > had, 'Check again did not re-read /api/git');
  host.remove();
});

test('staging a path posts it and shows the answering reading', async () => {
  let staged = reading(workingChanges());
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': () => staged,
    'POST /api/git/stage?workspace=%2Fw': () => {
      staged = reading([
        change('internal/service.go', { index: 'M' }),
        change('README.md', { index: 'M' }),
        change('old.txt', { worktree: 'D' }),
        change('notes.md', { untracked: true }),
        change('drafts/one.md', { untracked: true }),
        change('drafts/two.md', { untracked: true }),
        change('conflict.go', { conflict: true }),
      ]);
      return staged;
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Stage README.md'));
  labelled(host, 'Stage README.md').click();
  await until(() => labelled(host, 'Unstage README.md'));
  const post = calls.find((c) => c.method === 'POST');
  assert.equal(post.url, '/api/git/stage?workspace=%2Fw');
  assert.deepEqual(post.body, { root: '/w/repo', paths: ['README.md'] });
  assert.ok(labelled(host, 'Unstage README.md'), 'the answered reading moved the row');
  assert.ok(host.textContent.includes('Staged Changes'), 'the group is still there');
  host.remove();
});

test('unstage posts the staged path', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([
      change('internal/service.go', { index: 'M' }),
      change('README.md', { index: 'M', worktree: 'M' }),
    ]),
    'POST /api/git/unstage?workspace=%2Fw': reading([change('README.md', { worktree: 'M' })]),
  });
  const host = mountPane();
  await until(() => labelled(host, 'Unstage internal/service.go'));
  labelled(host, 'Unstage internal/service.go').click();
  await until(() => calls.some((c) => c.method === 'POST'));
  const post = calls.find((c) => c.method === 'POST');
  assert.equal(post.url, '/api/git/unstage?workspace=%2Fw');
  assert.deepEqual(post.body, { root: '/w/repo', paths: ['internal/service.go'] });
  host.remove();
});

test('discarding an untracked file asks first and says it deletes', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('notes.md', { untracked: true })]),
    'POST /api/git/discard?workspace=%2Fw': reading([]),
  });
  const host = mountPane();
  await until(() => labelled(host, 'Delete notes.md'));
  labelled(host, 'Delete notes.md').click();
  await until(() => state.confirm);
  assert.match(state.confirm.title, /Delete untracked file notes\.md\?/);
  assert.match(state.confirm.body, /deletes the file from disk/);
  state.confirm.resolve(false);
  await sleep(20);
  assert.equal(calls.some((c) => c.method === 'POST'), false, 'a refused question posts nothing');

  labelled(host, 'Delete notes.md').click();
  await until(() => state.confirm);
  state.confirm.resolve(true);
  await until(() => calls.some((c) => c.method === 'POST'));
  const post = calls.find((c) => c.method === 'POST');
  assert.equal(post.url, '/api/git/discard?workspace=%2Fw');
  assert.deepEqual(post.body, { root: '/w/repo', paths: ['notes.md'], untracked: true });
  host.remove();
});

test('discarding a tracked change names the file and restores only after a yes', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('README.md', { worktree: 'M' })]),
    'POST /api/git/discard?workspace=%2Fw': reading([]),
  });
  const host = mountPane();
  await until(() => labelled(host, 'Discard README.md'));
  labelled(host, 'Discard README.md').click();
  await until(() => state.confirm);
  assert.match(state.confirm.title, /Discard changes to README\.md\?/);
  assert.equal(state.confirm.danger, true, 'the question is destructive');
  state.confirm.resolve(true);
  await until(() => calls.some((c) => c.method === 'POST'));
  assert.deepEqual(calls.find((c) => c.method === 'POST').body, { root: '/w/repo', paths: ['README.md'], untracked: false });
  host.remove();
});

test('the commit button waits for a message, then posts it and clears the box', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('main.go', { index: 'M' })]),
    'POST /api/git/commit?workspace=%2Fw': { hash: 'abc1234', subject: 'Add the thing', status: reading([]) },
  });
  const host = mountPane();
  await until(() => host.querySelector('textarea'));
  const commit = () => [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Commit'));
  assert.notEqual(commit().getAttribute('disabled'), null, 'no message yet');
  const area = host.querySelector('textarea');
  area.value = 'Add the thing';
  fire(area, 'input');
  await sleep(10);
  assert.equal(commit().getAttribute('disabled'), null, 'a message and a staged path enable it');
  commit().click();
  await until(() => calls.some((c) => c.method === 'POST' && c.url.startsWith('/api/git/commit')));
  assert.deepEqual(calls.find((c) => c.url.startsWith('/api/git/commit')).body, { root: '/w/repo', message: 'Add the thing' });
  await until(() => host.textContent.includes('Nothing to commit'));
  // The shim writes a textarea's value as an attribute; a property write is
  // the browser's path. Both must read empty.
  const spent = host.querySelector('textarea');
  assert.equal(spent.value ?? '', '', 'the box is spent');
  assert.equal(spent.getAttribute('value') ?? '', '', 'the box is spent (its value attribute)');
  assert.ok(!state.toasts.some((t) => String(t.message).includes('Committed')), 'the cleared box says it; no toast on top');
  host.remove();
});

test('Generate fills the message with what the utility model answered and never commits', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('main.go', { index: 'M' })]),
    'POST /api/git/message?workspace=%2Fw': { message: 'Refactor the greeting\n\nKeep the empty-name behaviour.' },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Generate message'));
  labelled(host, 'Generate message').click();
  await until(() => host.querySelector('textarea').value);
  assert.equal(host.querySelector('textarea').value, 'Refactor the greeting\n\nKeep the empty-name behaviour.');
  assert.equal(calls.some((c) => c.url.startsWith('/api/git/commit')), false, 'nothing was committed');
  host.remove();
});

test('no utility model shows the server sentence and leaves the message alone', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('main.go', { index: 'M' })]),
    'POST /api/git/message?workspace=%2Fw': [409, { code: 'conflict', detail: 'no utility model is assigned — Settings → Models' }],
  });
  const host = mountPane();
  await until(() => labelled(host, 'Generate message'));
  labelled(host, 'Generate message').click();
  await until(() => host.querySelector('[role="alert"]'));
  assert.ok(host.textContent.includes('Settings → Models'), 'the guidance is shown');
  assert.equal(host.querySelector('textarea').value ?? '', '', 'the message is untouched');
  host.remove();
});

test('a refused reading shows the server detail with a retry', async () => {
  let tries = 0;
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': () => {
      tries++;
      return tries === 1
        ? [409, { code: 'conflict', detail: 'this folder is not inside a git repository' }]
        : reading([]);
    },
  });
  const host = mountPane();
  await until(() => host.textContent.includes('Could not read the repository'));
  assert.ok(host.textContent.includes('not inside a git repository'), 'git’s own words are shown');
  [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Retry').click();
  await until(() => host.textContent.includes('Nothing to commit'));
  host.remove();
});

test('a clean tree says so', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([]),
  });
  const host = mountPane();
  await until(() => host.textContent.includes('Nothing to commit'));
  assert.ok(host.textContent.includes('the working tree is clean'));
  host.remove();
});

test('a place with no repository explains itself', async () => {
  mockApi({ 'GET /api/git?workspace=%2Fw': { roots: [served.roots[1]] } });
  const host = mountPane();
  await until(() => host.textContent.includes('No folder of this thread is a git repository'));
  host.remove();
});

// ---------- the pane's sections, commit box, and transfers ----------

// sectionButton finds a section's collapse control by the title it shows.
const sectionButton = (host, title) => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === title);

test('a section header collapses its rows and keeps the state across a refresh', async () => {
  let reads = 0;
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': () => { reads++; return reading(workingChanges()); },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Open the diff of README.md'));
  const staged = sectionButton(host, 'Staged Changes');
  const changes = sectionButton(host, 'Changes');
  assert.equal(staged.getAttribute('aria-expanded'), 'true', 'sections start open');
  staged.click();
  await sleep(10);
  assert.equal(staged.getAttribute('aria-expanded'), 'false');
  assert.equal(Boolean(labelled(host, 'Open the diff of internal/service.go')), false, 'the staged rows are hidden');
  assert.ok(labelled(host, 'Open the diff of README.md'), 'the other section is untouched');
  changes.click();
  await sleep(10);
  assert.equal(Boolean(labelled(host, 'Open the diff of README.md')), false, 'the changes rows are hidden too');
  labelled(host, 'Refresh').click();
  await until(() => reads > 1, 'the refresh did not re-read the repository');
  await sleep(20);
  assert.equal(sectionButton(host, 'Staged Changes').getAttribute('aria-expanded'), 'false', 'a fresh reading keeps the collapse');
  assert.equal(Boolean(labelled(host, 'Open the diff of internal/service.go')), false, 'and the rows stay hidden');
  sectionButton(host, 'Staged Changes').click();
  await sleep(10);
  assert.ok(labelled(host, 'Open the diff of internal/service.go'), 'a second click reopens the section');
  host.remove();
});

test('Staged Changes is absent while nothing is staged', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('README.md', { worktree: 'M' })]),
  });
  const host = mountPane();
  await until(() => host.textContent.includes('Changes1'));
  assert.equal(host.textContent.includes('Staged Changes'), false, 'no empty staged section');
  assert.ok(labelled(host, 'Stage all changes'), 'the changes section still offers stage all');
  host.remove();
});

test('Ctrl+Enter commits when the gate is open and does nothing when it is closed', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('main.go', { index: 'M' })]),
    'POST /api/git/commit?workspace=%2Fw': { hash: 'abc1234', subject: 'x', status: reading([]) },
  });
  const host = mountPane();
  await until(() => host.querySelector('textarea'));
  const area = host.querySelector('textarea');
  fire(area, 'keydown', { key: 'Enter', ctrlKey: true });
  await sleep(30);
  assert.equal(calls.some((c) => c.url.startsWith('/api/git/commit')), false, 'an empty message posts nothing');
  area.value = 'Add the thing';
  fire(area, 'input');
  await sleep(10);
  fire(area, 'keydown', { key: 'Enter', ctrlKey: true });
  await until(() => calls.some((c) => c.url.startsWith('/api/git/commit')), 'Ctrl+Enter did not commit');
  assert.deepEqual(calls.find((c) => c.url.startsWith('/api/git/commit')).body, { root: '/w/repo', message: 'Add the thing' });
  host.remove();
});

test('the Generate button sits inside the message box and asks for a message', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('main.go', { index: 'M' })]),
    'POST /api/git/message?workspace=%2Fw': { message: 'A generated message' },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Generate message'));
  const box = host.querySelector('textarea');
  const generate = labelled(host, 'Generate message');
  assert.equal(generate.parentElement.parentElement.parentElement, box.parentElement, 'the button is inside the message container');
  assert.ok(generate.textContent.includes('Generate'), 'the button says Generate');
  generate.click();
  await until(() => calls.some((c) => c.url.startsWith('/api/git/message')));
  assert.deepEqual(calls.find((c) => c.url.startsWith('/api/git/message')).body, { root: '/w/repo' });
  host.remove();
});

test('Pull and Push carry the ahead/behind counts, and plain icons without them', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([], { ahead: 1, behind: 2 }),
  });
  const host = mountPane();
  await until(() => labelled(host, 'Pull 2 commits'));
  assert.ok(labelled(host, 'Push 1 commit'), 'the ahead count is on Push');
  assert.equal(labelled(host, 'Pull 2 commits').textContent.trim(), '2', 'Pull shows the behind count next to its icon');
  assert.equal(labelled(host, 'Push 1 commit').textContent.trim(), '1', 'Push shows the ahead count next to its icon');
  assert.equal(/[↓↑]/.test(labelled(host, 'Pull 2 commits').textContent + labelled(host, 'Push 1 commit').textContent), false, 'the count carries no arrow glyph — the icon is the arrow');
  host.remove();

  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([], { ahead: 0, behind: 0, upstream: '' }),
  });
  const clean = mountPane();
  await until(() => labelled(clean, 'Pull'));
  assert.ok(labelled(clean, 'Push'), 'the buttons stay without counts');
  assert.equal(labelled(clean, 'Pull').textContent.trim(), '', 'no count shows without a count');
  assert.equal(labelled(clean, 'Push').textContent.trim(), '', 'no count shows without a count');
  clean.remove();
});

test('Stage all posts all:true, not a path list, and shows the answered reading', async () => {
  let staged = reading([change('README.md', { worktree: 'M' }), change('old.txt', { worktree: 'D' })]);
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': () => staged,
    'POST /api/git/stage?workspace=%2Fw': () => {
      staged = reading([
        change('README.md', { index: 'M' }),
        change('old.txt', { index: 'D' }),
      ]);
      return staged;
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Stage all changes'));
  labelled(host, 'Stage all changes').click();
  await until(() => labelled(host, 'Unstage all'));
  const post = calls.find((c) => c.method === 'POST');
  assert.equal(post.url, '/api/git/stage?workspace=%2Fw');
  assert.deepEqual(post.body, { root: '/w/repo', all: true }, 'the whole index is asked for, not paths');
  assert.ok(labelled(host, 'Unstage README.md'), 'the answered reading moved the rows');
  host.remove();
});

test('Unstage all posts all:true and drops every index change', async () => {
  let staged = reading([change('a.go', { index: 'M' }), change('b.go', { index: 'A' })]);
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': () => staged,
    'POST /api/git/unstage?workspace=%2Fw': () => {
      staged = reading([]);
      return staged;
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Unstage all'));
  labelled(host, 'Unstage all').click();
  await until(() => host.textContent.includes('Nothing to commit'));
  const post = calls.find((c) => c.method === 'POST');
  assert.equal(post.url, '/api/git/unstage?workspace=%2Fw');
  assert.deepEqual(post.body, { root: '/w/repo', all: true });
  host.remove();
});

test('Stage all is disabled while a conflict is unresolved, and says why', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('README.md', { worktree: 'M' }), change('conflict.go', { conflict: true })]),
  });
  const host = mountPane();
  await until(() => labelled(host, 'Stage all changes'));
  const button = labelled(host, 'Stage all changes');
  assert.notEqual(button.getAttribute('disabled'), null, 'the conflict vetoes stage all');
  assert.equal(button.parentElement.getAttribute('title'), 'Resolve the conflicts first', 'the reason is on the wrapper a disabled button cannot tooltip');
  host.remove();
});

test('the section action runs its mutation without collapsing the section', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('README.md', { worktree: 'M' }), change('notes.md', { untracked: true })]),
    'POST /api/git/stage?workspace=%2Fw': reading([change('README.md', { index: 'M' }), change('notes.md', { untracked: true })]),
  });
  const host = mountPane();
  await until(() => labelled(host, 'Stage all changes'));
  labelled(host, 'Stage all changes').click();
  await until(() => labelled(host, 'Unstage README.md'));
  assert.equal(calls.find((c) => c.method === 'POST').body.all, true);
  assert.equal(sectionButton(host, 'Changes').getAttribute('aria-expanded'), 'true', 'the section did not collapse');
  assert.ok(labelled(host, 'Open the diff of notes.md'), 'the rows that remain are still there');
  host.remove();
});

test('a disabled Commit carries its reason on the wrapper', async () => {
  const commitWrap = (host) => [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Commit'))?.parentElement;
  const cases = [
    ['a conflict outranks everything', reading([change('a.go', { index: 'M' }), change('c.go', { conflict: true })]), true, 'Resolve the conflicts first'],
    ['nothing staged', reading([change('a.go', { worktree: 'M' })]), true, 'Stage changes to commit'],
    ['an empty message', reading([change('a.go', { index: 'M' })]), false, 'Write a commit message'],
  ];
  for (const [name, status, type, reason] of cases) {
    mockApi({
      'GET /api/git?workspace=%2Fw': served,
      'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': status,
    });
    const host = mountPane();
    await until(() => labelled(host, 'Open the diff of a.go'), name);
    if (type) {
      const area = host.querySelector('textarea');
      area.value = 'A message';
      fire(area, 'input');
      await sleep(10);
    }
    assert.equal(commitWrap(host).getAttribute('title'), reason, name);
    host.remove();
  }
});

test('the commit message grows with its text, restored or typed, up to 40% of the window', async () => {
  const prevHeight = globalThis.innerHeight;
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  const prevScroll = Object.getOwnPropertyDescriptor(proto, 'scrollHeight');
  // The shim lays nothing out: a textarea measures 20px a line of its value.
  Object.defineProperty(proto, 'scrollHeight', { configurable: true, get() { return this.tagName === 'TEXTAREA' ? 20 * String(this.value).split('\n').length : 0; } });
  globalThis.innerHeight = 1000;
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('a.go', { index: 'M' })]),
  });
  const room = { id: 'c_grow', panes: { git: { root: '', message: 'one\ntwo\nthree\nfour\nfive' } } };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${GitPane} place=${{ workspace: '/w' }} room=${room} />`, host);
  try {
    const box = await until(() => host.querySelector('textarea'), 'the commit box did not render');
    await until(() => box.style.height === '100px', 'a restored five-line message did not grow the box');
    box.value = 'one\ntwo\nthree\nfour\nfive\nsix\nseven';
    fire(box, 'input');
    await until(() => box.style.height === '140px', 'typing seven lines did not grow the box');
    box.value = Array.from({ length: 60 }, (_, i) => 'line ' + i).join('\n');
    fire(box, 'input');
    await until(() => box.style.height === '400px', 'the box did not stop at 40% of the window');
  } finally {
    globalThis.innerHeight = prevHeight;
    Object.defineProperty(proto, 'scrollHeight', prevScroll);
    render(null, host);
    host.remove();
  }
});

// ---------- the diff dialog ----------

test('a row opens the two panels of its diff, named by the baseline it shows', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('README.md', { worktree: 'M' })]),
    'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=README.md': {
      path: 'README.md', staged: false,
      before: { text: '# Sample\n' },
      after: { text: '# Sample\n\nMore notes.\n' },
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Open the diff of README.md'));
  labelled(host, 'Open the diff of README.md').click();
  await until(() => host.textContent.includes('Before') && host.textContent.includes('After'));
  assert.ok(host.textContent.includes('index → working tree'), 'the baseline is spelled out');
  assert.ok(host.textContent.includes('# Sample'), 'the before text renders');
  assert.ok(host.textContent.includes('More notes.'), 'the after text renders');
  assert.equal(calls.find((c) => c.url.startsWith('/api/git/diff')).url, '/api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=README.md');
  host.remove();
});

test('an untracked file’s dialog says there is no file before it', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('notes.md', { untracked: true })]),
    'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=notes.md': {
      path: 'notes.md', staged: false, before: { text: '', missing: true }, after: { text: 'TODO\n' },
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Open the diff of notes.md'));
  labelled(host, 'Open the diff of notes.md').click();
  // 'No file' alone is the baseline line, which renders while the diff is
  // still loading; wait for the After text only a ready dialog shows.
  await until(() => host.textContent.includes('TODO') && host.textContent.includes('No file → working tree (untracked)'), 'the untracked diff did not render');
  assert.ok(host.textContent.includes('No file → working tree (untracked)'));
  assert.ok(host.textContent.includes('TODO'));
  assert.equal(host.querySelectorAll('pre').length, 1, 'a new file still draws two boxes');
  assert.equal(host.textContent.includes('Before'), false, 'the missing side still has a column');
  host.remove();
});

test('the folder switcher offers only repositories and the pane has no scan warning', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': { roots: [
      { path: '/tmp', available: false },
      { path: '/tmp/clone', available: true, repoRoot: '/tmp/clone' },
      { path: '/w', available: true, repoRoot: '/w' },
    ] },
    'GET /api/git/status?workspace=%2Fw&root=%2Ftmp%2Fclone': reading([]),
  });
  const host = mountPane();
  await until(() => doc.querySelector('select[aria-label="Folder"]')?._slim?.data?.length);
  const picker = doc.querySelector('select[aria-label="Folder"]');
  assert.deepEqual(picker._slim.data.map((o) => o.value), ['/tmp/clone', '/w']);
  assert.equal(host.querySelector('[data-git-scan]'), null, 'the pane does not render scan warnings');
  host.remove();
});

test('Commit stays disabled when nothing is staged, even with a message typed', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('README.md', { worktree: 'M' })]),
  });
  const host = mountPane();
  await until(() => host.textContent.includes('Changes1'));
  const area = host.querySelector('textarea');
  area.value = 'Add the thing';
  fire(area, 'input');
  await sleep(10);
  const commit = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Commit'));
  assert.notEqual(commit.getAttribute('disabled'), null, 'a message alone does not enable Commit');
  host.remove();
});

test('an empty box leaves Commit disabled, and a click that reaches it posts nothing', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('main.go', { index: 'M' })]),
    'POST /api/git/commit?workspace=%2Fw': { hash: 'abc1234', subject: 'x', status: reading([]) },
  });
  const host = mountPane();
  await until(() => host.textContent.includes('Staged Changes1'));
  const commit = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Commit'));
  assert.notEqual(commit.getAttribute('disabled'), null, 'an empty box leaves Commit disabled');
  commit.click();
  await sleep(30);
  assert.equal(calls.some((c) => c.method === 'POST'), false, 'the handler refuses while the gate is closed');
  host.remove();
});

// The message survives a folder check that fails: the pane leaves its form for
// the error, and returns to the same message, which Commit then posts.
test('the message stays in the box across a failed folder check, and Commit posts the text the box shows', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git?workspace=%2Ferr': [500, { code: 'internal', detail: 'git failed' }],
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('main.go', { index: 'M' })]),
    'POST /api/git/commit?workspace=%2Fw': { hash: 'abc1234', subject: 'Add the thing', status: reading([]) },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${GitPane} place=${{ workspace: '/w' }} />`, host);
  await until(() => host.querySelector('textarea'));
  const typed = host.querySelector('textarea');
  typed.value = 'Add the thing';
  fire(typed, 'input');
  await sleep(10);
  render(html`<${GitPane} place=${{ workspace: '/err' }} />`, host);
  await until(() => host.textContent.includes('Could not check this thread'));
  render(html`<${GitPane} place=${{ workspace: '/w' }} />`, host);
  await until(() => host.querySelector('textarea') && host.textContent.includes('Staged Changes1'));
  assert.equal(boxValue(host), 'Add the thing', 'the owner still sees the message in the box');
  const commit = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Commit'));
  assert.equal(commit.getAttribute('disabled'), null, 'Commit is enabled for the text the box shows');
  commit.click();
  await until(() => calls.some((c) => c.url.startsWith('/api/git/commit')));
  assert.equal(calls.find((c) => c.url.startsWith('/api/git/commit')).body.message, 'Add the thing');
  host.remove();
});

test('a conflicted row offers a diff and a stage, and no discard', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('conflict.go', { conflict: true })]),
  });
  const host = mountPane();
  await until(() => labelled(host, 'Stage conflict.go'));
  assert.equal(Boolean(labelled(host, 'Open the diff of conflict.go')), true, 'the conflict opens its diff');
  assert.equal(Boolean(labelled(host, 'Discard conflict.go')), false, 'no Discard for an unresolved conflict');
  assert.equal(Boolean(labelled(host, 'Delete conflict.go')), false, 'and no Delete either');
  host.remove();
});

// A first answer with one repository, then a failed re-read: the tab row keeps
// the tab, the pane shows the error, and Retry reads the folder again.
test('a failed re-read keeps the Git tab and shows the error with a working retry', async () => {
  let reads = 0;
  mockApi({
    'GET /api/git?workspace=%2Fw': () => {
      reads += 1;
      return reads === 2 ? [500, { code: 'internal', detail: 'git failed' }] : served;
    },
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([]),
  });
  const tabs = doc.createElement('div');
  doc.body.appendChild(tabs);
  render(html`<${PaneButtons} pane=${null} setPane=${() => {}} room=${{ sel: { workspace: '/w' } }} />`, tabs);
  const body = doc.createElement('div');
  doc.body.appendChild(body);
  render(html`<${GitPane} place=${{ workspace: '/w' }} />`, body);
  await until(() => body.textContent.includes('Nothing to commit'));
  const key = gitPlaceKey({ workspace: '/w' });
  state.gitRepos[key].at = 0;
  emit();
  await until(() => body.textContent.includes("Could not check this thread's folders"));
  assert.equal(paneTabs('', { roots: state.gitRepos[key].roots }).some((t) => t.id === 'git'), true, 'the tab is still offered');
  assert.equal(Boolean(labelled(tabs, 'Git')), true, 'the tab row keeps the Git button');
  [...body.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Retry').click();
  await until(() => body.textContent.includes('Nothing to commit') && !body.textContent.includes("Could not check this thread's folders"));
  assert.equal(body.textContent.includes("Could not check this thread's folders"), false, 'the retry cleared the error');
  tabs.remove();
  body.remove();
});

test('switching the folder reads and shows the second repository', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': { roots: [
      { path: '/w/app', available: true, repoRoot: '/w/app' },
      { path: '/w/lib', available: true, repoRoot: '/w/lib' },
    ] },
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Fapp': reading([], { root: '/w/app', repoRoot: '/w/app', branch: 'main', upstream: '', ahead: 0, behind: 0 }),
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Flib': reading([change('a.go', { worktree: 'M' })], { root: '/w/lib', repoRoot: '/w/lib', branch: 'lib-branch', upstream: '', ahead: 0, behind: 0 }),
  });
  const host = mountPane();
  await until(() => host.textContent.includes('Nothing to commit'));
  await until(() => doc.querySelector('select[aria-label="Folder"]')?._slim, 'no folder switcher');
  const select = doc.querySelector('select[aria-label="Folder"]');
  // The picker reports a pick through the SlimSelect instance, as the browser does.
  select._slim.events.afterChange([{ value: '/w/lib' }]);
  await until(() => calls.some((c) => c.url === '/api/git/status?workspace=%2Fw&root=%2Fw%2Flib'), 'the second folder was not read');
  await until(() => host.textContent.includes('lib-branch'), 'the second repository is not shown');
  assert.equal(host.textContent.includes('Nothing to commit'), false, 'the first repository is no longer shown');
  host.remove();
});

// Generate holds the box while the model writes, so the owner cannot type into
// text that is about to be replaced; the answer then fills it.
test('Generate locks the box while it writes, then fills it', async () => {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('main.go', { index: 'M' })]),
    'POST /api/git/message?workspace=%2Fw': async () => { await gate; return { message: 'Refactor the greeting' }; },
  });
  const host = mountPane();
  await until(() => host.textContent.includes('Staged Changes1'));
  labelled(host, 'Generate message').click();
  await until(() => labelled(host, 'Writing…'), 'Generate does not say it is writing');
  assert.notEqual(host.querySelector('textarea').getAttribute('disabled'), null, 'the box is locked while the model writes');
  release();
  await until(() => boxValue(host) === 'Refactor the greeting', 'the answer did not fill the box');
  assert.equal(boxValue(host), 'Refactor the greeting', 'the answer is in the box');
  assert.equal(host.querySelector('textarea').getAttribute('disabled'), null, 'the box is open again');
  host.remove();
});

// A refresh that began before a stage cannot overwrite the stage's own answer.
test('a refresh that began before a stage cannot overwrite the stage answer', async () => {
  let releaseRefresh;
  const refreshGate = new Promise((resolve) => { releaseRefresh = resolve; });
  let statusReads = 0;
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': async () => {
      statusReads++;
      if (statusReads === 1) return reading([change('README.md', { worktree: 'M' })]);
      await refreshGate;
      return reading([change('README.md', { worktree: 'M' })]);
    },
    'POST /api/git/stage?workspace=%2Fw': reading([change('README.md', { index: 'M' })]),
  });
  const host = mountPane();
  await until(() => labelled(host, 'Stage README.md'));
  labelled(host, 'Refresh').click();
  await sleep(10);
  labelled(host, 'Stage README.md').click();
  await until(() => labelled(host, 'Unstage README.md'));
  releaseRefresh();
  await sleep(60);
  assert.ok(labelled(host, 'Unstage README.md'), 'the stage answer is not replaced by the older refresh');
  host.remove();
});

// A mutation answered after the owner moved to another folder is dropped: the
// pane keeps the folder it is on, and is not left reading.
test('an answer for a folder the owner has left is dropped, not shown under the new one', async () => {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('README.md', { worktree: 'M' })]),
    'GET /api/git?workspace=%2Fx': { roots: [{ path: '/x/lib', available: true, repoRoot: '/x/lib' }] },
    'GET /api/git/status?workspace=%2Fx&root=%2Fx%2Flib': reading([], { root: '/x/lib', repoRoot: '/x/lib', branch: 'lib-branch', upstream: '', ahead: 0, behind: 0 }),
    'POST /api/git/stage?workspace=%2Fw': async () => { await gate; return reading([change('README.md', { index: 'M' })]); },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${GitPane} place=${{ workspace: '/w' }} />`, host);
  await until(() => labelled(host, 'Stage README.md'));
  labelled(host, 'Stage README.md').click();
  await sleep(10);
  render(html`<${GitPane} place=${{ workspace: '/x' }} />`, host);
  await until(() => host.textContent.includes('lib-branch'));
  release();
  await sleep(60);
  assert.equal(host.textContent.includes('Reading the repository'), false, 'the pane is not left reading');
  assert.equal(host.textContent.includes('lib-branch'), true, 'the pane keeps the folder the owner is on');
  host.remove();
});

test('a diff side cut at its bound says so under its own text', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('big.txt', { worktree: 'M' })]),
    'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=big.txt': {
      path: 'big.txt', staged: false, before: { text: 'one\n', truncated: true }, after: { text: 'one\ntwo\n' },
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Open the diff of big.txt'));
  labelled(host, 'Open the diff of big.txt').click();
  await until(() => host.textContent.includes('Showing the first 256 KiB.'), 'the cut is not named');
  assert.equal(host.textContent.includes('Showing the first 256 KiB.'), true);
  host.remove();
});

test('two unwrapped sides split the width and keep their rows level', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('wide.txt', { worktree: 'M' })]),
    'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=wide.txt': {
      path: 'wide.txt', staged: false,
      before: { text: 'a'.repeat(200) + '\nsame\n' },
      after: { text: 'same\nadded\n' },
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Open the diff of wide.txt'));
  labelled(host, 'Open the diff of wide.txt').click();
  const section = await until(() => host.querySelector('section'), 'the diff did not render');
  const pres = section.querySelectorAll('pre');
  assert.equal(pres.length, 2, 'the two sides do not each get a scroller');
  const grid = [...section.querySelectorAll('div')].find((d) => d.style.gridTemplateColumns === 'repeat(2, minmax(0, 1fr))');
  assert.ok(grid, 'the sides are not two equal columns of one section');
  const codes = [...section.querySelectorAll('pre code')];
  assert.equal(codes[0].children.length, codes[1].children.length, 'the sides do not hold the same number of rows');
  const beforeRow = [...codes[0].querySelectorAll('span')].find((s) => s.textContent === 'a'.repeat(200))?.parentNode;
  assert.ok(beforeRow?.classList.contains('bg-bad/10'), 'the removed row lost its tint');
  const afterRow = [...codes[1].querySelectorAll('span')].find((s) => s.textContent === 'added')?.parentNode;
  assert.ok(afterRow?.classList.contains('bg-ok/10'), 'the added row lost its tint');
  host.remove();
});

test('the two sides scroll together and a late echo cannot pull the owner back', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('wide.txt', { worktree: 'M' })]),
    'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=wide.txt': {
      path: 'wide.txt', staged: false,
      before: { text: 'a'.repeat(200) + '\nsame\n' },
      after: { text: 'same\nadded\n' },
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Open the diff of wide.txt'));
  labelled(host, 'Open the diff of wide.txt').click();
  const section = await until(() => host.querySelector('section'), 'the diff did not render');
  const [before, after] = section.querySelectorAll('pre');
  const scroll = (el, top, left) => {
    el.scrollTop = top;
    el.scrollLeft = left;
    fire(el, 'scroll');
  };
  scroll(before, 100, 40);
  assert.equal(after.scrollTop, 100, 'After did not follow Before down');
  assert.equal(after.scrollLeft, 40, 'After did not follow Before sideways');
  // The owner keeps scrolling Before while its event is still queued; the
  // echo of the first write arrives meanwhile and must not pull Before back.
  before.scrollTop = 140;
  fire(after, 'scroll');
  assert.equal(before.scrollTop, 140, 'a stale echo pulled the owner back');
  fire(before, 'scroll');
  assert.equal(after.scrollTop, 140, 'After did not follow the second scroll');
  fire(after, 'scroll');
  assert.equal(before.scrollTop, 140, 'the echo of the second write pulled Before back');
  scroll(after, 200, 10);
  assert.equal(before.scrollTop, 200, 'Before did not follow After');
  assert.equal(before.scrollLeft, 10, 'Before did not follow After sideways');
  fire(before, 'scroll');
  assert.equal(after.scrollTop, 200, 'the echo pulled After back');
  host.remove();
});

test('a clamped side still has its echo recognised', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('wide.txt', { worktree: 'M' })]),
    'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=wide.txt': {
      path: 'wide.txt', staged: false,
      before: { text: 'a'.repeat(200) + '\nsame\n' },
      after: { text: 'same\nadded\n' },
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Open the diff of wide.txt'));
  labelled(host, 'Open the diff of wide.txt').click();
  const section = await until(() => host.querySelector('section'), 'the diff did not render');
  const [before, after] = section.querySelectorAll('pre');
  // After cannot scroll past 30: the write clamps, and the echo that comes
  // back carries 30 — the mark must hold what After really took, not 40.
  let stored = 0;
  Object.defineProperty(after, 'scrollLeft', {
    configurable: true,
    get: () => Math.min(stored, 30),
    set: (x) => { stored = x; },
  });
  before.scrollLeft = 40;
  fire(before, 'scroll');
  assert.equal(after.scrollLeft, 30, 'After did not take the write');
  fire(after, 'scroll');
  assert.equal(before.scrollLeft, 40, 'the clamped echo pulled Before back');
  host.remove();
});

test('the pair sides take the wider side’s content width', async () => {
  const proto = Object.getPrototypeOf(doc.createElement('code'));
  const prev = Object.getOwnPropertyDescriptor(proto, 'scrollWidth');
  Object.defineProperty(proto, 'scrollWidth', { configurable: true, get() { return this.textContent.length; } });
  const host = mountPane();
  try {
    mockApi({
      'GET /api/git?workspace=%2Fw': served,
      'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('wide.txt', { worktree: 'M' })]),
      'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=wide.txt': {
        path: 'wide.txt', staged: false,
        before: { text: 'a'.repeat(200) + '\nsame\n' },
        after: { text: 'same\nb\n' },
      },
    });
    await until(() => labelled(host, 'Open the diff of wide.txt'));
    labelled(host, 'Open the diff of wide.txt').click();
    await until(() => host.querySelectorAll('pre code').length === 2, 'the diff did not render');
    const pair = [...host.querySelectorAll('pre code')];
    assert.notEqual(pair[0].scrollWidth, pair[1].scrollWidth, 'the test DOM gave both sides the same width');
    const widest = Math.max(pair[0].scrollWidth, pair[1].scrollWidth);
    for (const code of pair) assert.equal(code.style.width, `max(100%, ${widest}px)`, 'a side did not take the wider width');
  } finally {
    if (prev) Object.defineProperty(proto, 'scrollWidth', prev); else delete proto.scrollWidth;
    host.remove();
  }
});

test('the diff opens at its first change with three rows of context', async () => {
  const head = Array.from({ length: 30 }, (_, i) => 'line ' + i).join('\n') + '\n';
  const open = async (path, before, after, want) => {
    mockApi({
      'GET /api/git?workspace=%2Fw': served,
      'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change(path, { worktree: 'M' })]),
      ['GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=' + path]: { path, staged: false, before: { text: before }, after: { text: after } },
    });
    const host = mountPane();
    await until(() => labelled(host, 'Open the diff of ' + path));
    labelled(host, 'Open the diff of ' + path).click();
    const section = await until(() => host.querySelector('section'), 'the diff did not render');
    for (const pre of section.querySelectorAll('pre')) assert.equal(pre.scrollTop, want, path + ' did not open at its first change');
    host.remove();
  };
  await open('deep.txt', head + 'old\n', head + 'new\n', 540);
  await open('shallow.txt', 'x\ny\nold\n', 'x\ny\nnew\n', 0);
});

test('a wrapped line above the first change counts its real height', async () => {
  charsPerRow = 100;
  try {
    const lines = Array.from({ length: 12 }, (_, i) => (i === 2 ? 'x'.repeat(250) : 'ctx ' + i));
    const after = [...lines.slice(0, 10), 'new', ...lines.slice(11)].join('\n') + '\n';
    mockApi({
      'GET /api/git?workspace=%2Fw': served,
      'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('a.txt', { worktree: 'M' }), change('b.txt', { worktree: 'M' })]),
      'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=a.txt': { path: 'a.txt', staged: false, before: { text: 'a\n' }, after: { text: 'b\n' } },
      'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=b.txt': { path: 'b.txt', staged: false, before: { text: lines.join('\n') + '\n' }, after: { text: after } },
    });
    const host = mountPane();
    await until(() => labelled(host, 'Open the diff of a.txt'));
    labelled(host, 'Open the diff of a.txt').click();
    await until(() => host.querySelector('section'), 'the first diff did not render');
    const wrap = await until(() => labelled(host, 'Wrap long lines'), 'the Wrap control did not render');
    wrap.click();
    await until(() => wrap.getAttribute('aria-pressed') === 'true', 'Wrap did not press');
    // Wrap stays on while the pane is open: the next file's diff opens in the
    // wrapped layout, where the tall row above the change is not 20px.
    labelled(host, 'Open the diff of b.txt').click();
    await until(() => [...host.querySelectorAll('pre span')].some((s) => s.textContent === 'x'.repeat(250)), 'the second diff did not render');
    const pre = host.querySelector('pre');
    // Rows 0-6 above the target row: 20 + 20 + 60 (the wrapped line) + 4×20 = 180,
    // not 7 × 20 = 140.
    assert.equal(pre.scrollTop, 180, 'the open did not measure the wrapped rows');
    host.remove();
  } finally {
    charsPerRow = 0;
  }
});

test('a re-render with the same diff does not write the scroller', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('wide.txt', { worktree: 'M' })]),
    'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=wide.txt': {
      path: 'wide.txt', staged: false,
      before: { text: 'a'.repeat(200) + '\nsame\n' },
      after: { text: 'same\nadded\n' },
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Open the diff of wide.txt'));
  labelled(host, 'Open the diff of wide.txt').click();
  const section = await until(() => host.querySelector('section'), 'the diff did not render');
  const [before, after] = section.querySelectorAll('pre');
  before.scrollTop = 100;
  before.scrollLeft = 40;
  fire(before, 'scroll');
  assert.equal(after.scrollTop, 100, 'the pair did not sync first');
  const statusCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/git/status')).length;
  const before2 = statusCalls();
  // Count every scroll write from here on: a re-render with the same diff
  // must leave the owner's place alone.
  const writes = [];
  for (const el of [before, after]) {
    for (const prop of ['scrollTop', 'scrollLeft']) {
      let v = el[prop];
      Object.defineProperty(el, prop, {
        configurable: true,
        get: () => v,
        set: (x) => { writes.push(el.getAttribute('aria-label') + '.' + prop); v = x; },
      });
    }
  }
  labelled(host, 'Refresh').click();
  await until(() => statusCalls() > before2, 'the refresh did not run');
  await sleep(30);
  assert.deepEqual(writes, [], 'a re-render wrote the scroller');
  assert.equal(before.scrollTop, 100);
  assert.equal(after.scrollTop, 100);
  host.remove();
});

test('the Wrap control wraps long lines and the sides stay level', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('wide.txt', { worktree: 'M' })]),
    'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=wide.txt': {
      path: 'wide.txt', staged: false,
      before: { text: 'a'.repeat(200) + '\nshort\n' },
      after: { text: 'b'.repeat(200) + '\nshort\n' },
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Open the diff of wide.txt'));
  labelled(host, 'Open the diff of wide.txt').click();
  const wrap = await until(() => labelled(host, 'Wrap long lines'), 'the Wrap control did not render');
  const scroller = () => host.querySelector('pre');
  assert.equal(host.querySelectorAll('pre').length, 2, 'unwrapped sides did not split');
  assert.equal(wrap.getAttribute('aria-pressed'), 'false', 'wrap starts off');
  assert.ok(!scroller().classList.contains('wrap'), 'long lines start wrapped');
  wrap.click();
  await until(() => wrap.getAttribute('aria-pressed') === 'true', 'Wrap did not press');
  assert.ok(scroller().classList.contains('wrap'), 'long lines did not wrap');
  const code = host.querySelector('pre code');
  assert.equal(code.classList.contains('w-max'), false, 'the grid still sizes to its widest line');
  assert.equal(code.style.gridTemplateColumns, 'repeat(2, minmax(0, 1fr))', 'wrapped columns do not split the width');
  assert.equal(host.querySelectorAll('pre').length, 1, 'wrapping split the sides');
  wrap.click();
  await until(() => wrap.getAttribute('aria-pressed') === 'false' && host.querySelectorAll('pre').length === 2, 'Wrap off did not restore the pair');
  host.remove();
});

test('a deleted file shows its Before side alone, at full width', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('old.txt', { worktree: 'D' })]),
    'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=old.txt': {
      path: 'old.txt', staged: false, before: { text: 'gone\n' }, after: { text: '', missing: true },
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Open the diff of old.txt'));
  labelled(host, 'Open the diff of old.txt').click();
  await until(() => host.textContent.includes('gone'), 'the deleted file did not render');
  assert.equal(host.querySelectorAll('pre').length, 1, 'a deleted file still draws two boxes');
  assert.equal(host.querySelector('pre code').style.gridTemplateColumns, 'repeat(1, minmax(max-content, 1fr))', 'the one side does not take the full width');
  assert.equal(host.textContent.includes('After'), false, 'the missing side still has a column');
  host.remove();
});

test('a long untracked section mounts 200 rows at a time', async () => {
  const many = Array.from({ length: 2000 }, (_, i) => change(`bulk/f${String(i).padStart(4, '0')}.txt`, { untracked: true }));
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading(many),
  });
  const host = mountPane();
  await until(() => host.textContent.includes('Changes2000'));
  const openPaths = () => [...host.querySelectorAll('[aria-label^="Open the diff of bulk/"]')].map((el) => el.getAttribute('aria-label'));
  assert.equal(openPaths().length, 200, 'the first page mounts 200 rows');
  const more = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Show 200 more'));
  assert.ok(more, 'the show-more control renders');
  more.click();
  await until(() => openPaths().length === 400, 'show more did not mount another page');
  assert.ok(host.textContent.includes('Changes2000'), 'the section count still names every path');
  assert.ok(more.textContent.includes('1600 left'), 'the remainder updates');
  host.remove();
});

test('below md each side of a text diff is its own box, stacked', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('README.md', { worktree: 'M' })]),
    'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=README.md': {
      path: 'README.md', staged: false,
      before: { text: '# Sample\n' },
      after: { text: '# Sample\n\nMore notes.\n' },
    },
  });
  const prevMatch = globalThis.matchMedia;
  globalThis.matchMedia = () => ({ matches: false });
  const host = mountPane();
  try {
    await until(() => labelled(host, 'Open the diff of README.md'));
    labelled(host, 'Open the diff of README.md').click();
    await until(() => host.querySelectorAll('pre').length === 2, 'the narrow diff did not stack two boxes');
    for (const code of host.querySelectorAll('pre code')) assert.equal(code.style.gridTemplateColumns, 'repeat(1, minmax(max-content, 1fr))');
    assert.ok(host.textContent.includes('More notes.'), 'the after side did not render');
  } finally {
    globalThis.matchMedia = prevMatch;
    host.remove();
  }
});

