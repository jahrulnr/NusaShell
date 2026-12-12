// The board data layer's pure mappings — filter state to query params,
// presets to status groups — and a render of the pane's list rows and empty
// state through the DOM harness.
import { installDOM, doc } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mockApi, sleep } from './env.mjs';
import { filterQuery, defaultFilters, statusGroups, activeFilterChips, onBoardChanged, boardChanged } from '../lib/board.js';

test('filterQuery omits every default', () => {
  assert.deepEqual(filterQuery(defaultFilters()), { status: 'backlog,todo,in_progress,review' });
});

test('the open preset expands to its working statuses; all sends no constraint', () => {
  assert.equal(statusGroups.open.join(','), 'backlog,todo,in_progress,review');
  assert.deepEqual(statusGroups.canceled, ['canceled']);
  assert.deepEqual(filterQuery({ ...defaultFilters(), preset: 'all' }), {});
  assert.deepEqual(filterQuery({ ...defaultFilters(), preset: 'done' }), { status: 'done' });
  assert.deepEqual(filterQuery({ ...defaultFilters(), preset: 'canceled' }), { status: 'canceled' });
});

test('the archived preset flips the archived flag, not a status', () => {
  assert.deepEqual(filterQuery({ ...defaultFilters(), preset: 'archived' }), { archived: '1' });
});

test('an explicit status multi-select overrides the preset', () => {
  const f = { ...defaultFilters(), preset: 'archived', status: ['todo', 'review'] };
  assert.equal(filterQuery(f).status, 'todo,review');
  assert.equal(filterQuery(f).archived, undefined);
});

test('non-default narrowings serialize and defaults stay out', () => {
  const f = {
    ...defaultFilters(), q: '  needle  ', kind: ['bug'], priority: ['high', 'urgent'],
    assignee: 'owner', label: ' infra ', unread: true, sort: 'priority',
  };
  assert.deepEqual(filterQuery(f), {
    q: 'needle', status: 'backlog,todo,in_progress,review', kind: 'bug',
    priority: 'high,urgent', assignee: 'owner', label: 'infra', unread: '1', sort: 'priority',
  });
  assert.equal(filterQuery({ ...defaultFilters(), sort: 'updated' }).sort, undefined);
});

test('activeFilterChips names each narrowing and skips defaults', () => {
  assert.deepEqual(activeFilterChips(defaultFilters()), []);
  const chips = activeFilterChips({
    ...defaultFilters(), status: ['todo'], kind: ['bug'], assignee: 'owner', label: 'x', unread: true, sort: 'created',
  });
  assert.equal(chips.length, 6);
  assert.deepEqual(chips.map((c) => c.key), ['status', 'kind', 'assignee', 'label', 'unread', 'sort']);
});

test('boardChanged fans out to subscribers and tolerates one failing', () => {
  const seen = [];
  const off1 = onBoardChanged((p) => seen.push(['a', p.projectId]));
  const off2 = onBoardChanged(() => { throw new Error('broken pane'); });
  const off3 = onBoardChanged((p) => seen.push(['b', p.projectId]));
  boardChanged({ projectId: 'p1', ticketId: 't1' });
  assert.deepEqual(seen, [['a', 'p1'], ['b', 'p1']]);
  off1(); off2(); off3();
  boardChanged({ projectId: 'p2' });
  assert.equal(seen.length, 2, 'unsubscribed panes hear nothing');
  boardChanged(null);
  boardChanged({});
});

// ---------- the pane's render ----------

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { BoardPane } = await import('../components/board.js');

const ticket = (over = {}) => ({
  id: 'tk_1', number: 1, ref: '#1', title: 'Fix the login redirect', kind: 'bug', status: 'in_progress',
  priority: 'high', labels: ['auth', 'web', 'extra'], blocked: false, archived: false, ownerUnread: true,
  assignee: null, reporter: { kind: 'owner', name: 'owner' },
  createdAt: new Date(Date.now() - 3600e3).toISOString(), updatedAt: new Date(Date.now() - 60e3).toISOString(),
  ...over,
});

function mount(projectId = 'p1') {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId=${projectId} room=${{ id: 'c1', info: { projectId } }} />`, host);
  return host;
}

// until waits for what the pane renders next instead of guessing how long
// it takes: a fixed pause loses the race when the whole suite loads the
// machine.
async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}

test('the list renders rows with kind, ref, title, priority, and the second line', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': { tickets: [ticket()], total: 1, counts: { live: 1, archived: 0, unread: 1, byStatus: { in_progress: 1 } } },
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  const host = mount();
  await until('the ticket row', () => host.querySelector('[data-ticket-row]'));
  const text = host.textContent;
  assert.ok(text.includes('Fix the login redirect'), 'row title renders');
  assert.ok(text.includes('#1'), 'row ref renders');
  assert.ok(text.includes('High'), 'high priority marker renders');
  assert.ok(text.includes('Unassigned'), 'assignee fallback renders');
  assert.ok(text.includes('In progress'), 'status pill renders');
  assert.ok(text.includes('auth'), 'a label renders');
  assert.ok(text.includes('+1'), 'extra labels collapse');
  assert.ok(host.querySelector('[data-ticket-row]'), 'rows are focusable buttons');
  host.remove();
});

test('a canceled ticket renders its preset count and pill', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': { tickets: [ticket({ status: 'canceled', title: 'Dropped idea' })], total: 1, counts: { live: 1, archived: 0, unread: 0, byStatus: { canceled: 1 } } },
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  const host = mount();
  await until('the canceled row', () => host.querySelector('[data-ticket-row]'));
  const preset = [...host.querySelectorAll('button')].find((b) => b.textContent.trim().startsWith('Canceled'));
  assert.ok(preset, 'the Canceled preset renders');
  assert.ok(preset.textContent.includes('1'), 'the preset count renders');
  const row = host.querySelector('[data-ticket-row]');
  assert.ok(row.textContent.includes('Canceled'), 'the row shows the Canceled pill');
  host.remove();
});

test('an empty board invites the first ticket', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: { live: 0, archived: 0, unread: 0, byStatus: {} } },
    'GET /api/projects/p1/conversations': [],
  });
  const host = mount();
  await until('the empty board copy', () => host.textContent.includes('No tickets yet'));
  assert.ok(host.textContent.includes('No tickets yet'), 'empty state renders');
  host.remove();
});

test('a filtered empty result offers to clear the filters', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: { live: 3, archived: 0, unread: 0, byStatus: { todo: 3 } } },
    'GET /api/projects/p1/conversations': [],
  });
  const host = mount();
  // The default open preset matches nothing here only when counts disagree;
  // the list is empty either way, but the "no match" copy needs a narrowing —
  // the done preset is one.
  const done = [...host.querySelectorAll('button')].find((b) => b.textContent.trim().startsWith('Done'));
  assert.ok(done, 'the Done preset renders');
  done.click();
  await until('the no-match copy', () => host.textContent.includes('No tickets match these filters'));
  assert.ok(host.textContent.includes('No tickets match these filters'), 'no-match copy renders');
  host.remove();
});

test('an open preset whose work is all closed says so, not "no tickets yet"', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: { live: 2, archived: 0, unread: 0, byStatus: { done: 1, canceled: 1 } } },
    'GET /api/projects/p1/conversations': [],
  });
  const host = mount();
  await until('the closed-board copy', () => host.textContent.includes('Nothing is open'));
  assert.ok(host.textContent.includes('Nothing is open'), 'the closed-board copy renders');
  assert.equal(host.textContent.includes('No tickets yet'), false, 'a closed board is not an empty one');
  const showAll = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Show all');
  assert.ok(showAll, 'Show all is offered');
  showAll.click();
  await until('the All preset', () => [...host.querySelectorAll('[role=radio]')]
    .find((b) => b.textContent.trim() === 'All')?.getAttribute('aria-checked') === 'true');
  assert.equal(host.textContent.includes('Nothing is open'), false, 'switching to All leaves the closed-board copy');
  host.remove();
});

test('without a project the pane explains itself', async () => {
  mockApi({});
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId=${''} room=${{ id: 'c1', info: {} }} />`, host);
  await until('the not-available state', () => host.textContent.includes('The board belongs to projects'));
  assert.ok(host.textContent.includes('The board belongs to projects'), 'not-available state renders');
  host.remove();
});
