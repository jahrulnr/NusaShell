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
  change('drafts/', { untracked: true }),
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
  assert.deepEqual(changes.map((c) => c.path), ['README.md', 'old.txt', 'notes.md', 'drafts/', 'conflict.go']);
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
  assert.deepEqual(changeName('drafts/'), { dir: '', name: 'drafts/' });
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
  for (const label of ['Unstage internal/service.go', 'Stage README.md', 'Discard README.md', 'Delete notes.md', 'Delete drafts/']) {
    assert.ok(labelled(host, label), 'missing control: ' + label);
  }
  assert.ok(host.textContent.includes('One conflicted file'), 'the conflict strip renders');
  // Badge letters and group counts: what the owner reads on each row. The
  // name comes before its folder inside the row's button; the status letter
  // is the row's last element, toned by what it says.
  assert.ok(host.textContent.includes('Staged Changes1') && host.textContent.includes('Changes5'), 'the group counts show 1 and 5');
  const openBtn = (path) => labelled(host, 'Open the diff of ' + path);
  const letterOf = (path) => {
    const row = openBtn(path)?.parentElement;
    return row?.children[row.children.length - 1];
  };
  assert.equal(openBtn('internal/service.go')?.textContent, 'service.gointernal', 'the name renders before its folder');
  assert.equal(openBtn('README.md')?.textContent, 'README.md', 'a root-level file has no folder');
  assert.equal(openBtn('drafts/')?.textContent, 'drafts/', 'an untracked folder keeps its slash as its name');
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
  assert.equal(letter('drafts/'), '??');
  assert.equal(letter('conflict.go'), 'U');
  assert.equal(tone('old.txt'), 'text-bad', 'a delete reads bad');
  assert.equal(tone('conflict.go'), 'text-bad', 'a conflict reads bad');
  assert.equal(tone('notes.md'), 'text-ok', 'an untracked path reads ok');
  assert.equal(tone('README.md'), 'text-warn', 'a modification reads warn');
  const commit = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Commit'));
  assert.notEqual(commit.getAttribute('disabled'), null, 'Commit waits for a message and a conflict-free index');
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
        change('drafts/', { untracked: true }),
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
  assert.ok(state.toasts.some((t) => String(t.message).includes('Committed abc1234')), 'the commit is announced');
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
  host.remove();
});

test('two served folders render the repository switcher', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': { roots: [served.roots[0], { path: '/w/lib', available: true, repoRoot: '/w/lib' }] },
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([]),
  });
  const host = mountPane();
  await until(() => labelled(host, 'Folder'));
  assert.ok(labelled(host, 'Folder'), 'the switcher names the folder it shows');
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

test('scrolling one diff panel moves the other on both axes without echoing back', async () => {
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
  await until(() => host.querySelectorAll('pre').length === 2, 'the two panels did not render');
  const [before, after] = host.querySelectorAll('pre');

  before.scrollLeft = 120;
  before.scrollTop = 40;
  before.dispatchEvent(new Ev('scroll'));
  assert.equal(after.scrollLeft, 120, 'horizontal scroll did not follow');
  assert.equal(after.scrollTop, 40, 'vertical scroll did not follow');

  // The write's own scroll event comes back on the other panel; it must not
  // pull the panel the owner scrolled back to where it was.
  after.dispatchEvent(new Ev('scroll'));
  assert.equal(before.scrollLeft, 120, 'the echo pulled Before back horizontally');
  assert.equal(before.scrollTop, 40, 'the echo pulled Before back vertically');

  after.scrollLeft = 60;
  after.scrollTop = 10;
  after.dispatchEvent(new Ev('scroll'));
  assert.equal(before.scrollLeft, 60, 'the other direction did not follow horizontally');
  assert.equal(before.scrollTop, 10, 'the other direction did not follow vertically');
  host.remove();
});

test('diff rows make the code block span the full scroll width so markers cover it', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': reading([change('a.txt', { worktree: 'M' })]),
    'GET /api/git/diff?workspace=%2Fw&root=%2Fw%2Frepo&path=a.txt': {
      path: 'a.txt', staged: false, before: { text: 'a\nb\n' }, after: { text: 'a\nc\n' },
    },
  });
  const host = mountPane();
  await until(() => labelled(host, 'Open the diff of a.txt'));
  labelled(host, 'Open the diff of a.txt').click();
  await until(() => host.querySelectorAll('pre code').length === 2, 'the two panels did not render');
  const [before, after] = host.querySelectorAll('pre code');
  for (const code of [before, after]) {
    assert.ok(code.classList.contains('block'), 'the code block is not block-level');
    assert.ok(code.classList.contains('w-max'), 'the code block does not size to the widest row');
    assert.ok(code.classList.contains('min-w-full'), 'the code block does not cover the panel width');
  }
  const toned = (code, cls) => [...code.querySelectorAll('span')].some((s) => s.classList.contains(cls));
  assert.ok(toned(before, 'bg-bad/10'), 'the before block lost its deleted-row tint');
  assert.ok(toned(after, 'bg-ok/10'), 'the after block lost its added-row tint');
  host.remove();
});
