// #203 chapter 3: the existing-kind surfaces on the shared affordance —
// every in-scope row is a ReferenceSource (draggable, data-reference-kind,
// R key) with "Reference in message" in its menu, and the queued candidate
// is the same one a drag carries.
import { readFileSync } from 'node:fs';
import { installDOM, doc, Ev, Element } from './dom.mjs';
installDOM();
// The shim has no HTMLElement global; board.js's pane keydown duck-types
// with instanceof, so the alias popover.test.mjs uses applies here too.
globalThis.HTMLElement = Element;
import { mockApi, sleep, calls } from './env.mjs';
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
const { room, freshRoom } = await import('../lib/chat.js');
const { ThreadRow, Sidebar } = await import('../components/sidebar.js');
const { SidePane } = await import('../components/sidepane.js');
const { GitPane } = await import('../components/git.js');
const { BoardPane } = await import('../components/board.js');
const { readDrag } = await import('../lib/dnd.js');
const { insertReference, referenceLabel } = await import('../lib/references.js');
const { ticketCandidate } = await import('../lib/board.js');

class FakeTransfer {
  constructor() { this.store = new Map(); this.effectAllowed = 'uninitialized'; }
  get types() { return [...this.store.keys()]; }
  setData(type, value) { this.store.set(type, String(value)); }
  getData(type) { return this.store.has(type) ? this.store.get(type) : ''; }
}

const iso = '2026-12-01T10:00:00Z';
const thread = (id, over = {}) => ({
  id, title: 'Thread ' + id, label: 'label-' + id,
  createdAt: iso, updatedAt: iso, pinned: false, lifecycle: 'idle', ...over,
});

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const keyR = (el) => fire(el, 'keydown', { key: 'r' });
const labelled = (root, label) => [...root.querySelectorAll('[aria-label]')].find((el) => el.getAttribute('aria-label') === label);
const menuRow = (root) => [...root.querySelectorAll('button')].find((b) => (b.textContent || '').trim() === 'Reference in message') || null;
const openMenu = async (host, what) => {
  const btn = labelled(host, what);
  assert.ok(btn, 'missing menu button: ' + what);
  btn.click();
  for (let i = 0; i < 200; i++) { if (menuRow(host)) return menuRow(host); await sleep(5); }
  assert.fail('the menu never opened for ' + what);
};

async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  state.toasts = [];
  state.pendingReferences = {};
  state.lastRoomId = '';
  state.route = { view: 'chat', id: 'c_room' };
  state.sidebarOpen = false;
  state.convs = { items: [], total: 0, hasMore: false, status: 'ready', error: null, more: false };
  state.projects = { items: [], status: 'ready', error: null };
  state.projectThreads = {};
  state.channelRooms = { status: 'ready', items: [], error: null, total: 0 };
  state.threadSearch = { q: '', status: 'idle', rows: [], total: 0, hasMore: false, more: false, error: null };
  state.prefs = { ...state.prefs, channelsOpen: undefined };
  state.rooms = {};
  state.boss = null;
  state.deleting = [];
  state.writing = {};
  state.gitRepos = {};
  mockApi({
    'GET /api/commands': { data: [] },
    'GET /api/references': { items: [] },
  });
});

// ---------- sidebar ----------

test('a labelled thread row drags, answers R, and offers the shared menu row', async () => {
  const r = thread('c_t1');
  const host = mount(html`<${ThreadRow} thread=${r} projects=${[]} onDelete=${() => {}} />`);
  try {
    const wrap = host.querySelector('[data-reference-kind="conversation"]');
    assert.ok(wrap, 'the thread row is not a ReferenceSource');
    assert.equal(wrap.getAttribute('draggable'), 'true');
    assert.equal(wrap.getAttribute('data-tip'), 'Drag into the message, or press R');
    // The drag and the R key carry the same candidate the menu offers.
    const drag = new Ev('dragstart', { bubbles: true });
    drag.dataTransfer = new FakeTransfer();
    wrap.dispatchEvent(drag);
    const payload = readDrag(drag.dataTransfer);
    assert.equal(payload.kind, 'conversation');
    assert.equal(payload.id, 'c_t1');
    keyR(wrap.querySelector('a'));
    assert.deepEqual(state.pendingReferences['c_room'], [payload], 'R on the row link queued the drag candidate');
    // The existing row menu gained the shared row.
    await openMenu(host, 'Thread actions: Thread c_t1');
    menuRow(host).click();
    await sleep(10);
    assert.equal(state.pendingReferences['c_room'].length, 2, 'the menu row queued the same action');
  } finally { unmount(host); }
});

test('a thread with no label has no drag and no reference menu row', async () => {
  const r = thread('c_t2', { label: '' });
  const host = mount(html`<${ThreadRow} thread=${r} projects=${[]} onDelete=${() => {}} />`);
  try {
    assert.equal(host.querySelector('[data-reference-kind]'), null, 'a nameless thread must not wrap');
    assert.equal(host.querySelector('[draggable="true"]'), null, 'a nameless thread must not drag');
    const btn = labelled(host, 'Thread actions: Thread c_t2');
    assert.ok(btn, 'the row menu itself still exists');
    btn.click();
    await sleep(20);
    assert.ok([...host.querySelectorAll('button')].some((b) => (b.textContent || '').includes('Pin to top')), 'the row menu opened');
    assert.equal(menuRow(host), null, 'a nameless thread must not offer the action');
  } finally { unmount(host); }
});

test('a project row drags as project and its menu offers the shared row', async () => {
  state.projects = { status: 'ready', items: [{ id: 'p1', name: 'Alpha Team', pinned: false, folders: [] }] };
  state.projectThreads = { p1: [thread('c_t3')] };
  const host = mount(html`<${Sidebar} />`);
  try {
    await until('the project row', () => host.querySelector('[data-project-row="p1"]'));
    const wrap = host.querySelector('[data-project-row="p1"]');
    assert.equal(wrap.getAttribute('data-reference-kind'), 'project');
    assert.equal(wrap.getAttribute('draggable'), 'true');
    await openMenu(host, 'Project actions: Alpha Team');
    menuRow(host).click();
    await sleep(10);
    assert.deepEqual(state.pendingReferences['c_room'], [{ kind: 'project', id: 'p1', name: 'alpha-team', detail: 'Alpha Team' }]);
  } finally { unmount(host); }
});

// ---------- side pane files ----------

async function mountFiles(roomObj) {
  mockApi({
    'GET /api/roots': { roots: ['/w'] },
    'GET /api/fs/list': { path: '/w', parent: '/', roots: [], total: 2, offset: 0, limit: 500, hasMore: false,
      entries: [
        { name: 'sub', path: '/w/sub', kind: 'folder' },
        { name: 'notes.txt', path: '/w/notes.txt', kind: 'file', size: 3 },
      ] },
  });
  const host = mount(html`<${SidePane} room=${roomObj} browser=${{ open: false }} pane="files" setPane=${() => {}} />`);
  await until('the file row', () => host.querySelector('[data-file-row="/w/notes.txt"]'));
  return host;
}

test('Files rows drag as file/folder, answer R, and offer the shared menu row', async () => {
  const r = freshRoom();
  const host = await mountFiles(r);
  try {
    const fileRow = host.querySelector('[data-file-row="/w/notes.txt"]');
    const dirRow = host.querySelector('[data-file-row="/w/sub"]');
    assert.equal(fileRow.getAttribute('data-reference-kind'), 'file');
    assert.equal(fileRow.getAttribute('draggable'), 'true');
    assert.equal(dirRow.getAttribute('data-reference-kind'), 'folder');
    assert.equal(dirRow.getAttribute('draggable'), 'true');
    // R on the row's primary button queues the file candidate.
    keyR(fileRow.querySelector('button'));
    assert.deepEqual(state.pendingReferences['c_room'], [{
      kind: 'file', id: '/w/notes.txt', name: 'notes.txt', detail: 'notes.txt',
    }]);
    // The drop path and the action path write the same chip.
    const queued = state.pendingReferences['c_room'][0];
    const chip = insertReference('see ', 4, queued, []);
    assert.equal(chip.text, 'see ./notes.txt');
    assert.equal(referenceLabel(queued, '/'), './notes.txt');
    // The row's "more" menu carries the shared row.
    const menuBtn = fileRow.parentElement ? labelled(fileRow, 'Actions for notes.txt') : null;
    assert.ok(menuBtn, 'the file row lost its more button');
    menuBtn.click();
    await until('the menu row', () => menuRow(host));
    menuRow(host).click();
    await sleep(10);
    assert.equal(state.pendingReferences['c_room'].length, 2);
  } finally { unmount(host); }
});

// ---------- git ----------

test('a changed-file row drags as file with the repo-relative detail and offers the menu', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': { roots: [{ path: '/w/repo', available: true, repoRoot: '/w/repo' }] },
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': {
      root: '/w/repo', repoRoot: '/w/repo', branch: 'main', upstream: 'origin/main', ahead: 0, behind: 0,
      changes: [{ path: 'internal/service.go', worktree: 'M' }, { path: 'README.md', index: 'M' }],
    },
  });
  const host = mount(html`<${GitPane} place=${{ workspace: '/w' }} roots=${{ status: 'ready', list: ['/w/repo'], reload: () => {} }} />`);
  try {
    await until('the change rows', () => host.querySelectorAll('[data-reference-kind="file"]').length === 2);
    const row = labelled(host, 'Open the diff of internal/service.go').closest('[data-reference-kind]');
    assert.ok(row, 'the service.go row is not a ReferenceSource');
    assert.equal(row.getAttribute('draggable'), 'true');
    keyR(row.querySelector('button'));
    assert.deepEqual(state.pendingReferences['c_room'], [{
      kind: 'file', id: '/w/repo/internal/service.go', name: 'service.go', detail: 'internal/service.go',
    }], 'the git row names the file the Files pane would');
    const chip = insertReference('', 0, state.pendingReferences['c_room'][0], []);
    assert.equal(chip.text, './internal/service.go');
    const menuBtn = labelled(row, 'File actions');
    assert.ok(menuBtn, 'the change row lost its more button');
    menuBtn.click();
    await until('the menu row', () => menuRow(host));
    assert.ok(menuRow(host), 'the change row menu lacks Reference in message');
  } finally { unmount(host); }
});

// ---------- board ----------

const T0 = Date.now();
const isoAt = (s) => new Date(T0 + s * 1000).toISOString();
const ticket = (over = {}) => ({
  id: 'tk_1', number: 1, ref: '#1', title: 'Fix the login redirect', kind: 'bug', status: 'in_progress',
  priority: 'high', labels: [], blocked: false, blockedManual: false, blockedReason: '',
  blockedBy: [], blocks: [], archived: false, ownerUnread: false,
  assignee: null, reporter: { kind: 'owner', name: 'owner' }, files: [],
  createdAt: isoAt(0), updatedAt: isoAt(1), ...over,
});

test('a ticket row and its ref chip drag as ticket and offer the shared menu row', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': {
      ticket: ticket(), comments: [], commentsPage: { total: 0, returned: 0, remaining: 0, hasMore: false },
      activity: [], activityPage: { total: 0, returned: 0, remaining: 0, hasMore: false }, watchers: [],
    },
    'GET /api/projects/p1/tickets': { tickets: [ticket()], total: 1, counts: { live: 1, archived: 0, unread: 0, byStatus: {} } },
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  const r = room('c_board');
  const host = mount(html`<${BoardPane} projectId="p1" room=${r} />`);
  try {
    await until('the ticket row', () => host.querySelector('[data-ticket-row="#1"]'));
    const wrap = host.querySelector('[data-ticket-row="#1"]').closest('[data-reference-kind]');
    assert.ok(wrap, 'the ticket row is not a ReferenceSource');
    assert.equal(wrap.getAttribute('data-reference-kind'), 'ticket');
    assert.equal(wrap.getAttribute('draggable'), 'true');
    // The drop path and the action path write the same chip.
    const want = insertReference('', 0, ticketCandidate(ticket()), []);
    keyR(host.querySelector('[data-ticket-row="#1"]'));
    assert.deepEqual(state.pendingReferences['c_room'], [ticketCandidate(ticket())]);
    const chip = insertReference('', 0, state.pendingReferences['c_room'][0], []);
    assert.deepEqual(chip, want, 'the queued ticket writes the drop chip');
    // The row's "more" menu carries the shared row.
    const menuBtn = labelled(wrap, 'Ticket actions: #1');
    assert.ok(menuBtn, 'the ticket row lost its more button');
    menuBtn.click();
    await until('the menu row', () => menuRow(host));
    menuRow(host).click();
    await sleep(10);
    assert.equal(state.pendingReferences['c_room'].length, 2);
  } finally { unmount(host); }
});

test('the ticket detail ref chip is a ReferenceSource too', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': {
      ticket: ticket(), comments: [], commentsPage: { total: 0, returned: 0, remaining: 0, hasMore: false },
      activity: [], activityPage: { total: 0, returned: 0, remaining: 0, hasMore: false }, watchers: [],
    },
    'GET /api/projects/p1/tickets': { tickets: [ticket()], total: 1, counts: { live: 1, archived: 0, unread: 0, byStatus: {} } },
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  const r = room('c_board2');
  const host = mount(html`<${BoardPane} projectId="p1" open=${{ ref: 1, at: 1 }} room=${r} />`);
  try {
    await until('the detail chip', () => host.querySelector('[data-reference-kind="ticket"]'));
    const chip = host.querySelector('[data-reference-kind="ticket"]');
    assert.equal(chip.getAttribute('draggable'), 'true');
    keyR(chip.querySelector('span'));
    assert.deepEqual(state.pendingReferences['c_room'], [ticketCandidate(ticket())]);
    // The detail's own actions menu offers the shared row as well.
    const menuBtn = labelled(host, 'Ticket actions');
    assert.ok(menuBtn);
    menuBtn.click();
    await until('the detail menu row', () => menuRow(host));
  } finally { unmount(host); }
});

// ---------- source-level contract ----------

const SURFACES = ['sidebar.js', 'sidepane.js', 'git.js', 'board.js', 'browser.js'];
const src = (name) => readFileSync(new URL('../components/' + name, import.meta.url), 'utf8');

test('no surface file keeps an ad-hoc drag hint or drag wiring', () => {
  for (const name of SURFACES) {
    const s = src(name);
    assert.equal(/title=\{?['"`]?(Drag|Drop)/.test(s), false, name + ' still has a native Drag/Drop title');
    assert.equal(/\bonDragStart=/.test(s), false, name + ' still wires its own drag');
    assert.equal(/draggable=\$\{?true|draggable="true"/.test(s), false, name + ' still sets draggable itself');
    // The dnd payload writer may only be imported by the shared wrapper.
    assert.equal(/import\s*\{[^}]*\bsetDrag\b[^}]*\}\s*from\s*'\.\.\/lib\/dnd\.js'/.test(s), false, name + ' still imports setDrag');
  }
  // browser.js only opts out: the live image and a tab's site icon are
  // pictures the browser would otherwise drag on its own.
  assert.deepEqual([...new Set(src('browser.js').match(/draggable=\S+/g))], ['draggable="false"'], 'browser.js gained another draggable attribute');
});
