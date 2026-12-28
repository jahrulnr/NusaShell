// The board data layer's pure mappings — filter state to query params,
// presets to status groups — and a render of the pane's list rows and empty
// state through the DOM harness.
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { calls, mockApi, sleep, fireEvent } from './env.mjs';
import { filterQuery, defaultFilters, statusGroups, activeFilterChips } from '../lib/board.js';
import { resourceChanged } from '../lib/freshness.js';
import { setDrag } from '../lib/dnd.js';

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

test('a projectless board pane writes no kept slice', async () => {
  mockApi({});
  const r = { id: 'c_noproj', info: {} };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId=${''} room=${r} />`, host);
  await until('the not-available state', () => host.textContent.includes('The board belongs to projects'));
  await sleep(50); // let the mount effects register their cleanups
  render(null, host);
  host.remove();
  assert.equal(r.panes?.board, undefined, 'a projectless pane wrote a board slice');
});

// ---------- kept scroll ----------

const scrollEl = (host) => {
  let el = host.querySelector('[data-ticket-row]');
  while (el && !el._evreg?.scroll) el = el.parentElement;
  return el;
};
const scrollTo = (host, top) => {
  const el = scrollEl(host);
  el.scrollTop = top;
  el.dispatchEvent(new Ev('scroll', { bubbles: true }));
};
const mountScroll = async () => {
  mockApi({
    'GET /api/projects/p1/tickets': { tickets: [ticket()], total: 1, counts: { live: 1, archived: 0, unread: 0, byStatus: { todo: 1 } } },
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  const r = { id: 'c_scroll', info: { projectId: 'p1' } };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId="p1" room=${r} />`, host);
  await until('the ticket row', () => host.querySelector('[data-ticket-row]'));
  return { r, host };
};

test('pagehide writes the list scroll into the kept slice', async () => {
  const { r, host } = await mountScroll();
  scrollTo(host, 300);
  fireEvent('pagehide');
  assert.equal(r.panes?.board?.scrollTop, 300, 'pagehide did not keep the scroll offset');
  render(null, host);
  host.remove();
});

test('beforeunload writes the list scroll into the kept slice', async () => {
  const { r, host } = await mountScroll();
  scrollTo(host, 420);
  fireEvent('beforeunload');
  assert.equal(r.panes?.board?.scrollTop, 420, 'beforeunload did not keep the scroll offset');
  render(null, host);
  host.remove();
});

test('a hidden visibilitychange writes the list scroll into the kept slice', async () => {
  const { r, host } = await mountScroll();
  scrollTo(host, 240);
  doc.visibilityState = 'hidden';
  doc.dispatchEvent(new Ev('visibilitychange'));
  doc.visibilityState = 'visible';
  assert.equal(r.panes?.board?.scrollTop, 240, 'hiding the tab did not keep the scroll offset');
  render(null, host);
  host.remove();
});

test('a visible visibilitychange writes nothing', async () => {
  const { r, host } = await mountScroll();
  scrollTo(host, 120);
  doc.visibilityState = 'visible';
  doc.dispatchEvent(new Ev('visibilitychange'));
  assert.equal(r.panes?.board?.scrollTop, undefined, 'a visible tab wrote the scroll offset');
  render(null, host);
  host.remove();
});

test('a projectless pane writes no scroll on pagehide', async () => {
  mockApi({});
  const r = { id: 'c_noscroll', info: {} };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId=${''} room=${r} />`, host);
  await until('the not-available state', () => host.textContent.includes('The board belongs to projects'));
  await sleep(50);
  fireEvent('pagehide');
  assert.equal(r.panes?.board, undefined, 'a projectless pane wrote a board slice on pagehide');
  render(null, host);
  host.remove();
});

// ---------- the search box ----------

const searchInput = (host) => [...host.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Search tickets');
const boxText = (host) => { const i = searchInput(host); return i?.value ?? i?.getAttribute('value') ?? ''; };
const clearSearchBtn = (host) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Clear search');
const backBtn = (host) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Back to the list');
const typeQuery = (host, value) => {
  const input = searchInput(host);
  input.value = value;
  input.dispatchEvent(new Ev('input', { bubbles: true }));
};

test('the search box shows the active query after opening a ticket and going back', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': () => detailDoc([]),
    'GET /api/projects/p1/tickets': { tickets: [ticket()], total: 1, counts: { live: 1, archived: 0, unread: 0, byStatus: { todo: 1 } } },
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  const host = mount();
  await until('the ticket row', () => host.querySelector('[data-ticket-row]'));
  assert.equal(clearSearchBtn(host), undefined, 'no clear control while the box is empty');

  typeQuery(host, 'needle');
  await until('the filtered request', () => calls.some((c) => c.url.includes('q=needle')));
  await until('the clear control', () => clearSearchBtn(host));

  host.querySelector('[data-ticket-row]').click();
  await until('the ticket detail', () => backBtn(host));
  backBtn(host).click();
  await until('the list again', () => host.querySelector('[data-ticket-row]'));
  assert.equal(boxText(host), 'needle', 'the remounted box shows the committed search');
  host.remove();
});

test('the clear control empties the box and the search without a debounce', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': { tickets: [ticket()], total: 1, counts: { live: 1, archived: 0, unread: 0, byStatus: { todo: 1 } } },
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  const host = mount();
  await until('the ticket row', () => host.querySelector('[data-ticket-row]'));

  typeQuery(host, 'needle');
  await until('the filtered request', () => calls.some((c) => c.url.includes('q=needle')));
  await until('the clear control', () => clearSearchBtn(host));

  const before = calls.length;
  clearSearchBtn(host).click();
  await until('the box emptied', () => boxText(host) === '');
  await until('the unfiltered request', () => calls.slice(before).some((c) =>
    c.method === 'GET' && c.url.startsWith('/api/projects/p1/tickets?') && !c.url.includes('q=')));
  assert.equal(boxText(host), '', 'the box stays empty');
  assert.equal(clearSearchBtn(host), undefined, 'the clear control hides with an empty box');
  host.remove();
});

test('a live board update reloads the list with the current filters, not the mount-time ones', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: { live: 0, archived: 0, unread: 0, byStatus: {} } },
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  const host = mount();
  const listCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/projects/p1/tickets?'));
  await until('the first list load', () => listCalls().length >= 1);

  typeQuery(host, 'needle');
  await until('the searched request', () => listCalls().some((c) => c.url.includes('q=needle')));

  const settledCalls = listCalls().length;
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1' });
  await until('the quiet reload', () => listCalls().length > settledCalls);
  const reload = listCalls().at(-1);
  assert.ok(reload.url.includes('q=needle'), 'the frame reload carries the current search');
  host.remove();
});

// ---------- ticket watchers ----------

const detailDoc = (watchers, over = {}) => ({
  ticket: ticket({ ownerUnread: false, ...over }),
  comments: [], activity: [], watchers,
});

const LIST_EMPTY = { tickets: [], total: 0, counts: { live: 0, archived: 0, unread: 0, byStatus: {} } };

function mountTicket(open = { ref: 1, at: 1 }) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId="p1" open=${open} />`, host);
  return host;
}

const unmount = (host) => { render(null, host); host.remove(); };

// The DOM shim splits selectors on whitespace, so an aria-label holding a
// space can never sit inside a selector — find by exact label in JS instead.
const pickerEl = (host) => [...host.querySelectorAll('select')].find((s) => s.getAttribute('aria-label') === 'Add watcher');
const removeBtn = (host, name) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Remove watcher ' + name);
const hasRemove = (host) => [...host.querySelectorAll('button')].some((b) => (b.getAttribute('aria-label') || '').startsWith('Remove watcher '));

const FOX = { id: 'c_a', label: 'fox', title: 'Fox room' };
const BEAR = { id: 'c_b', label: 'bear', title: 'Bear room' };

test('watcher controls use confirmed detail and restrict the picker to unwatched threads', async () => {
  state.projectThreads = { p1: [FOX, BEAR] };
  let detailReads = 0;
  const heldReads = [];
  mockApi({
    // The detail route must precede the list prefix: /tickets/1 starts with /tickets.
    'GET /api/projects/p1/tickets/1': () => {
      detailReads++;
      if (detailReads === 1) return detailDoc(['c_a']);
      // Every later read stays in flight: the watcher answers are the
      // confirmed detail, so nothing here waits on a socket-driven reload.
      return new Promise((resolve) => heldReads.push(resolve));
    },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'POST /api/projects/p1/tickets/tk_1/watch': (call) => detailDoc(call.body.threadId === 'c_b' ? ['c_a', 'c_b'] : ['c_a']),
    'DELETE /api/projects/p1/tickets/tk_1/watch': (call) => {
      const thread = new URL(call.url, 'http://x').searchParams.get('thread');
      return detailDoc(thread === 'c_a' ? ['c_b'] : []);
    },
  });
  const host = mountTicket();
  await until('the watcher chips', () => host.textContent.includes('Watched by'));
  assert.ok(removeBtn(host, '@fox'), 'the watching thread gets a remove control');

  const picker = () => pickerEl(host);
  await until('the watcher picker data', () => picker()?._slim?.data?.length);
  const values = picker()._slim.data.filter((o) => !o.placeholder).map((o) => o.value);
  assert.deepEqual(values, ['c_b'], 'the picker offers only threads not already watching');

  picker()._slim.events.beforeChange([{ value: 'c_b' }]);
  await until('the confirmed second watcher', () => removeBtn(host, '@bear'));
  const post = calls.find((c) => c.method === 'POST' && c.url === '/api/projects/p1/tickets/tk_1/watch');
  assert.deepEqual(post?.body, { threadId: 'c_b' }, 'the add sends the picked thread id');
  assert.ok(removeBtn(host, '@fox'), 'the first watcher keeps its chip');

  removeBtn(host, '@fox').click();
  await until('one watcher left', () => !removeBtn(host, '@fox'));
  const delA = calls.find((c) => c.method === 'DELETE' && c.url === '/api/projects/p1/tickets/tk_1/watch?thread=c_a');
  assert.ok(delA, 'the remove sends the watcher id as the thread query');

  removeBtn(host, '@bear').click();
  await until('the empty watcher copy', () => host.textContent.includes('No thread watches this ticket'));
  const delB = calls.find((c) => c.method === 'DELETE' && c.url === '/api/projects/p1/tickets/tk_1/watch?thread=c_b');
  assert.ok(delB, 'the second remove reaches the same route');
  assert.ok(detailReads >= 2, 'each confirmed write asked for a fresh read, still unanswered');
  for (const resolve of heldReads) resolve(detailDoc([]));
  unmount(host);
});

test('archived ticket shows watchers without editing controls', async () => {
  state.projectThreads = { p1: [FOX, BEAR] };
  mockApi({
    'GET /api/projects/p1/tickets/1': () => detailDoc(['c_a'], { archived: true, archivedAt: new Date().toISOString() }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
  });
  const host = mountTicket();
  await until('the watcher chip', () => host.textContent.includes('Watched by'));
  assert.ok(host.textContent.includes('@fox'), 'the watcher name still renders');
  assert.equal(hasRemove(host), false, 'an archived ticket offers no remove control');
  assert.equal(pickerEl(host), undefined, 'an archived ticket offers no picker');
  unmount(host);
});

test('watcher picker includes eligible threads beyond the sidebar page', async () => {
  const page = Array.from({ length: 100 }, (_, i) => ({ id: 'c_' + i, label: 't' + i, title: 'Thread ' + i }));
  page[0] = { id: 'c_w', label: 'watched', title: 'Watched thread' };
  state.projectThreads = { p1: page };
  mockApi({
    'GET /api/projects/p1/tickets/1': () => detailDoc(['c_w']),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/conversations?offset=0&limit=100&projectId=p1': {
      data: [{ id: 'c_arrived', label: 'arrived', title: 'Arrived thread' }, ...page.slice(0, -1)],
      page: { hasMore: true },
    },
    'GET /api/conversations?offset=100&limit=100&projectId=p1': {
      data: [page.at(-1), { id: 'c_last', label: 'last', title: 'Last thread' }],
      page: { hasMore: false },
    },
  });
  const host = mountTicket();
  const picker = () => pickerEl(host);
  await until('the paged thread option', () => picker()?._slim?.data?.some((o) => o.value === 'c_last'));
  const values = picker()._slim.data.map((o) => o.value);
  assert.ok(values.includes('c_arrived'), 'a thread that moved into the fresh first page is pickable');
  assert.ok(values.includes('c_last'), 'a thread past the sidebar page is pickable');
  assert.equal(values.includes('c_w'), false, 'the watching thread is not offered again');
  assert.ok(host.textContent.includes('@watched'), 'the watcher chip names its thread');
  unmount(host);
});

test('a failed watcher write keeps the chips and frees the controls for a retry', async () => {
  state.projectThreads = { p1: [FOX, BEAR] };
  let watchers = ['c_a'];
  let fail = true;
  let hold = null;
  mockApi({
    'GET /api/projects/p1/tickets/1': () => detailDoc(watchers),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'DELETE /api/projects/p1/tickets/tk_1/watch': (call) => {
      const answer = () => {
        if (fail) return [500, { code: 'boom', detail: 'no' }];
        const thread = new URL(call.url, 'http://x').searchParams.get('thread');
        watchers = thread === 'c_a' ? [] : ['c_a'];
        return detailDoc(watchers);
      };
      if (hold) { const h = hold; hold = null; return h.then(answer); }
      return answer();
    },
  });
  const host = mountTicket();
  await until('the watcher chip', () => removeBtn(host, '@fox'));
  const removes = () => calls.filter((c) => c.method === 'DELETE' && c.url.startsWith('/api/projects/p1/tickets/tk_1/watch'));

  let release;
  hold = new Promise((resolve) => { release = resolve; });
  const chip = () => removeBtn(host, '@fox');
  chip().click();
  chip().click();
  await until('the watcher write is pending', () => host.textContent.includes('Saving watchers'));
  assert.equal(removes().length, 1, 'a second click while the write is in flight sends nothing');
  release();
  await until('the failed write settles', () => !host.textContent.includes('Saving watchers'));
  assert.ok(chip(), 'a refused remove keeps the watcher chip');

  fail = false;
  chip().click();
  await until('the retried remove lands', () => host.textContent.includes('No thread watches this ticket'));
  assert.equal(removes().length, 2, 'the retry sends one more remove');
  unmount(host);
});

// ---------- detail paging ----------

const tlComment = (id, body, at) => ({ id, seq: 1, author: { kind: 'owner' }, body, files: [], createdAt: at });
const tlActivity = (kind, field, from, to, at, seq = 1) => ({ seq, actor: { kind: 'owner' }, kind, field, from, to, at });
const pageInfo = (total, returned, hasMore, nextCursor = 0) => ({
  total, returned, remaining: total - returned, hasMore, ...(hasMore ? { nextCursor } : {}),
});

test('the detail opens with one read and pages comments and history through their cursors', async () => {
  const t0 = Date.now();
  const iso = (ms) => new Date(t0 + ms).toISOString();
  const first = {
    ticket: ticket({ ownerUnread: false }),
    comments: [tlComment('c1', 'first page comment', iso(1000))],
    activity: [tlActivity('created', '', '', '', iso(500), 5)],
    commentsPage: pageInfo(2, 1, true, 7),
    activityPage: pageInfo(2, 1, true, 9),
    watchers: [],
  };
  const commentPage = {
    ...first,
    comments: [tlComment('c2', 'older page comment', iso(2000))],
    commentsPage: pageInfo(2, 1, false),
    activity: [], activityPage: pageInfo(0, 0, false),
  };
  const activityPage = {
    ...first,
    comments: [], commentsPage: pageInfo(0, 0, false),
    activity: [tlActivity('edited', 'title', 'a', 'b', iso(3000), 4)],
    activityPage: pageInfo(2, 1, false),
  };
  mockApi({
    'GET /api/projects/p1/tickets/1': (call) => {
      const q = new URL(call.url, 'http://x').searchParams;
      if (q.has('commentsBefore')) return commentPage;
      if (q.has('activityBefore')) return activityPage;
      return first;
    },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
  });
  const host = mountTicket();
  // One open read primes both lists: the first comment page is on screen
  // and comments wait for ‹ Earlier — nothing pages ahead on its own.
  await until('the first comment', () => host.textContent.includes('first page comment'));
  let detailCalls = calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/projects/p1/tickets/1'));
  assert.equal(detailCalls.length, 1, 'open is exactly one read');
  assert.ok(detailCalls[0].url.includes('seen=1') && detailCalls[0].url.includes('limit=20'), 'the opening read marks the ticket seen');

  // History shows newest first; its guard follows the cursor while fewer
  // than ten visible rows remain and pages are left.
  const historyTab = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'History');
  historyTab.click();
  await until('the older activity row', () => host.textContent.includes('edited the ticket'));
  detailCalls = calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/projects/p1/tickets/1'));
  assert.equal(detailCalls.length, 2, 'one open read plus the history guard page');
  assert.ok(detailCalls[1].url.includes('activityBefore=9') && detailCalls[1].url.includes('limit=20'), 'history resumes at its cursor');
  assert.equal(detailCalls.some((c) => c.url.includes('commentsBefore') || c.url.includes('commentsAfter')), false, 'comments are not fetched ahead');
  for (const c of detailCalls.slice(1)) assert.equal(c.url.includes('seen='), false, 'paging reads do not re-mark seen');

  const commentsTab = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Comments');
  commentsTab.click();
  await until('the comments view', () => host.textContent.includes('first page comment'));
  unmount(host);
});

// ---------- blocked-by links ----------

test('the Blocked by section renders chips and a chip opens that ticket', async () => {
  state.projectThreads = { p1: [] };
  const blocker = { id: 'tk_9', number: 9, ref: '#9', title: 'The blocker ticket', status: 'in_progress' };
  mockApi({
    'GET /api/projects/p1/tickets/2': () => detailDoc([], {
      id: 'tk_2', number: 2, ref: '#2', title: 'The waiter', blocked: true,
      blockedBy: [blocker], blocks: [],
    }),
    'GET /api/projects/p1/tickets/9': () => detailDoc([], {
      id: 'tk_9', number: 9, ref: '#9', title: 'The blocker ticket',
    }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
  });
  const host = mountTicket({ ref: 2, at: 1 });
  await until('the Blocked by heading', () => host.textContent.includes('Blocked by'));
  assert.ok(host.textContent.includes('#9'), 'the blocker chip shows its ref');
  assert.ok(host.textContent.includes('The blocker ticket'), 'the chip names the blocker');
  assert.ok(host.textContent.includes('In progress'), 'the chip shows the blocker status');

  const chip = [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Open ticket #9');
  assert.ok(chip, 'the chip is a button that opens the blocker');
  chip.click();
  await until('the blocker detail read', () => calls.some((c) => c.method === 'GET' && c.url.startsWith('/api/projects/p1/tickets/9')));
  await until('the blocker title', () => host.textContent.includes('The blocker ticket') && !host.textContent.includes('The waiter'));
  unmount(host);
});

test('the Blocked by section adds and removes through PATCH blockedBy', async () => {
  state.projectThreads = { p1: [] };
  const blocker = { id: 'tk_9', number: 9, ref: '#9', title: 'The blocker ticket', status: 'in_progress' };
  mockApi({
    'GET /api/projects/p1/tickets/2': () => detailDoc([], {
      id: 'tk_2', number: 2, ref: '#2', title: 'The waiter',
      blockedBy: [blocker], blocks: [],
    }),
    'PATCH /api/projects/p1/tickets/2': (call) => ticket({
      id: 'tk_2', number: 2, ref: '#2', title: 'The waiter',
      blockedBy: call.body.blockedBy?.map((r) => ({ ...blocker, ref: r })) ?? [],
    }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
  });
  const host = mountTicket({ ref: 2, at: 1 });
  await until('the remove control', () => [...host.querySelectorAll('button')].some((b) => b.getAttribute('aria-label') === 'Remove blocker #9'));

  [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Remove blocker #9').click();
  await until('the remove PATCH', () => calls.some((c) => c.method === 'PATCH' && c.url === '/api/projects/p1/tickets/2' && JSON.stringify(c.body?.blockedBy) === '[]'));
  // The confirming read re-renders the pane — wait for it before touching
  // the input, or the events land on a detached node.
  await until('the confirming read', () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/projects/p1/tickets/2')).length >= 2);

  const input = [...host.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Add a blocker');
  assert.ok(input, 'the add input renders');
  input.value = '#7';
  input.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(10); // let the controlled input's state settle before Enter
  const key = new Ev('keydown', { bubbles: true });
  key.key = 'Enter';
  input.dispatchEvent(key);
  await until('the add PATCH', () => calls.some((c) => c.method === 'PATCH' && c.url === '/api/projects/p1/tickets/2' && JSON.stringify(c.body?.blockedBy) === '["#9","#7"]'));
  unmount(host);
});

test('the list blocked badge tooltip names the active blockers', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': {
      tickets: [ticket({
        blocked: true, blockedManual: false,
        blockedBy: [{ id: 'tk_9', number: 9, ref: '#9', title: 'Auth rework', status: 'in_progress' }],
      })],
      total: 1,
      counts: { live: 1, archived: 0, unread: 0, byStatus: { in_progress: 1 } },
    },
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  const host = mount();
  await until('the blocked badge', () => [...host.querySelectorAll('span')].some((s) => s.textContent === 'blocked' && (s.getAttribute('title') || '').includes('#9')));
  const badge = [...host.querySelectorAll('span')].find((s) => s.textContent === 'blocked');
  assert.equal(badge.getAttribute('title'), 'Blocked by #9', 'the tooltip names the active blocker');
  host.remove();
});

// ---------- dropped selections in ticket text ----------

// A DataTransfer as a drop sees it: the dragstart writes, the drop reads.
class FakeTransfer {
  constructor() { this.store = new Map(); }
  get types() { return [...this.store.keys()]; }
  setData(type, value) { this.store.set(type, String(value)); }
  getData(type) { return this.store.has(type) ? this.store.get(type) : ''; }
}

const commentBox = (host) => [...host.querySelectorAll('textarea')].find((a) => a.getAttribute('aria-label') === 'Comment');
// The composer's own card: the drop handlers sit on it, not on the field.
const composerCard = (el) => {
  let node = el;
  while (node && !(node.getAttribute?.('class') || '').includes('shrink-0 border-t')) node = node.parentNode;
  return node;
};
const dragOf = (candidate) => {
  const dt = new FakeTransfer();
  setDrag({ dataTransfer: dt }, candidate);
  return dt;
};

test('a dropped selection writes its reference text into the ticket comment box', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': () => detailDoc([]),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'POST /api/projects/p1/tickets/1/comments': () => detailDoc([]),
  });
  const host = mountTicket();
  try {
    await until('the comment box', () => commentBox(host));
    const area = commentBox(host);
    const card = composerCard(area);
    assert.ok(card, 'the comment card did not render');

    // A tab lands as its Markdown link, a file as its full path.
    area.setSelectionRange(0, 0);
    const tab = dragOf({ kind: 'browser_tab', id: 't1', label: 'Alpha', url: 'https://x.test/' });
    const over = new Ev('DragOver', { bubbles: true });
    over.dataTransfer = tab;
    card.dispatchEvent(over);
    assert.equal(over.defaultPrevented, true, 'the comment box refused a dragged tab');
    const drop = new Ev('Drop', { bubbles: true });
    drop.dataTransfer = tab;
    card.dispatchEvent(drop);
    await until('the dropped link', () => commentBox(host).value === '[Alpha](https://x.test/)');
    const afterTab = commentBox(host);
    afterTab.setSelectionRange(afterTab.value.length, afterTab.value.length);
    const file = dragOf({ kind: 'file', id: '/w/a b.md', name: 'a b.md', detail: 'a b.md' });
    const drop2 = new Ev('Drop', { bubbles: true });
    drop2.dataTransfer = file;
    card.dispatchEvent(drop2);
    await until('the dropped path', () => commentBox(host).value === '[Alpha](https://x.test/) `/w/a b.md`');

    // What the box says is what the comment carries.
    const send = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Send');
    assert.ok(send, 'the comment box has no Send');
    send.click();
    await until('the comment POST', () => calls.some((c) => c.method === 'POST' && c.url === '/api/projects/p1/tickets/1/comments'));
    const post = calls.find((c) => c.method === 'POST' && c.url === '/api/projects/p1/tickets/1/comments');
    assert.equal(post.body.get('body'), '[Alpha](https://x.test/) `/w/a b.md`');

    // A drag the box cannot take keeps the browser's own cursor: no
    // preventDefault for a plain text drag.
    const plain = new Ev('DragOver', { bubbles: true });
    plain.dataTransfer = { types: ['text/plain'], getData: () => 'hello' };
    card.dispatchEvent(plain);
    assert.equal(plain.defaultPrevented, false, 'a text drag was taken for a comment');
  } finally { unmount(host); }
});

test('the description view takes a file drag and nothing else', async () => {
  const over = (view, dt) => {
    const e = new Ev('DragOver', { bubbles: true });
    e.dataTransfer = dt;
    view.dispatchEvent(e);
    return e.defaultPrevented;
  };
  const descriptionView = (host) => {
    const label = [...host.querySelectorAll('span')].find((s) => s.textContent === 'Description');
    return label?.parentNode?.parentNode || null;
  };
  mockApi({
    'GET /api/projects/p1/tickets/1': () => detailDoc([]),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
  });
  let host = mountTicket();
  try {
    await until('the description', () => descriptionView(host));
    const view = descriptionView(host);
    assert.equal(over(view, { types: ['Files'] }), true, 'the description refused a file drag');
    // A dragged selection is not a file: the browser keeps its own cursor.
    assert.equal(over(view, dragOf({ kind: 'file', id: '/w/a.md', name: 'a.md', detail: 'a.md' })), false, 'the description took a reference drag');
    assert.equal(over(view, { types: ['text/plain'], getData: () => 'hello' }), false, 'the description took a text drag');
  } finally { unmount(host); }

  // An archived ticket's description is read-only: it takes nothing.
  mockApi({
    'GET /api/projects/p1/tickets/1': () => detailDoc([], { archived: true }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
  });
  host = mountTicket();
  try {
    await until('the description', () => descriptionView(host));
    assert.equal(over(descriptionView(host), { types: ['Files'] }), false, 'a read-only description took a file drag');
  } finally { unmount(host); }
});
