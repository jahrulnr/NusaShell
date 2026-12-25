// The Memory page's paged contract: memories and suggestions each page
// in the database, the windowed list mounts only what is on screen, Show
// more appends the next offset, filters are part of the collection key,
// and leaving the page restores the view. Nothing here is a live server.
import { calls, mockApi, sleep } from './env.mjs';
import { Ev, doc, installDOM } from './dom.mjs';
import { fixtureRows, flushPagedCache, mountedRowCount } from './growth.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { Memory } from '../components/memory.js';
import { memoryView } from '../lib/memory.js';

installDOM();

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  for (;;) {
    const v = ok();
    if (v) return v;
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const mem = (i, over = {}) => ({
  id: `m-${i}`,
  scope: 'global',
  type: 'user',
  name: `growth-memory-${String(i).padStart(5, '0')}`,
  description: `memory ${i} description`,
  body: `memory ${i} body`,
  source: 'agent',
  status: 'active',
  freshness: 'fresh',
  recalls: 0,
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
  verifiedAt: '2026-01-01T00:00:00Z',
  ...over,
});

const sug = (i, over = {}) => ({
  id: `s-${i}`,
  op: 'add',
  name: `suggestion-${i}`,
  type: 'user',
  description: `suggestion ${i} description`,
  body: `suggestion ${i} body`,
  reason: '',
  scope: 'global',
  status: 'pending',
  evidence: `evidence ${i}`,
  conversationId: 'c1',
  changed: false,
  createdAt: '2026-01-01T00:00:00Z',
  decidedAt: null,
  ...over,
});

// serveMemories answers GET /api/memories the way the server does: the
// filters narrow the fixture, the page is offset/limit, and page.total
// counts every match — never just the loaded rows.
const serveMemories = (rows) => (call) => {
  const url = new URL(call.url, 'http://local');
  const offset = +(url.searchParams.get('offset') || 0);
  const limit = +(url.searchParams.get('limit') || 50);
  const status = url.searchParams.get('status') || '';
  const q = (url.searchParams.get('q') || '').trim().toLowerCase();
  // The contract: active is active-only, stale is stale-only, archived is
  // archived-only, and an empty status is every non-archived row.
  let matched = rows.filter((r) => (status === 'archived' ? r.status === 'archived' : status === 'stale' ? r.status === 'stale' : status === 'active' ? r.status === 'active' : r.status !== 'archived'));
  if (q) matched = matched.filter((r) => [r.name, r.description, r.body].some((v) => String(v ?? '').toLowerCase().includes(q)));
  const items = matched.slice(offset, offset + limit);
  return { data: items, page: { offset, limit, total: matched.length, hasMore: offset + items.length < matched.length } };
};

// serveSuggestions does the same for /api/memory-suggestions; a call
// without offset is the pending badge's limit=1 read.
const serveSuggestions = (pendingRows, decidedRows = []) => (call) => {
  const url = new URL(call.url, 'http://local');
  const pending = pendingRows.length;
  if (!url.searchParams.has('offset')) return { data: [], page: { offset: 0, limit: 1, total: pending, hasMore: false }, pending };
  const status = url.searchParams.get('status') || 'pending';
  const rows = status === 'decided' ? decidedRows : pendingRows;
  const offset = +(url.searchParams.get('offset') || 0);
  const limit = +(url.searchParams.get('limit') || 50);
  const items = rows.slice(offset, offset + limit);
  return { data: items, page: { offset, limit, total: rows.length, hasMore: offset + items.length < rows.length }, pending };
};

const memoryApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  'GET /api/memories/reset-summary': { memories: 0, suggestions: 0, projects: [] },
  'GET /api/memories': serveMemories([]),
  'GET /api/memory-suggestions': serveSuggestions([]),
  ...table,
});

const listCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/memories?'));
const suggestionCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/memory-suggestions?') && new URL(c.url, 'http://x').searchParams.has('offset'));
const badgeCalls = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/memory-suggestions?limit=1');
const param = (url, name) => new URL(url, 'http://x').searchParams.get(name);

const rowOf = (id) => [...doc.querySelectorAll('[data-windowed-row]')].find((el) => el.dataset.key === id);
const button = (root, text) => [...root.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const radio = (text) => [...doc.querySelectorAll('button[role="radio"]')].find((el) => el.textContent.trim() === text);
const searchBox = () => [...doc.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === 'Search memories');

// scrollToEnd walks the windowed list to its far edge so the edge-triggered
// onEndReached can fire; scrollToTop returns it to the head.
const scrollToEnd = async () => {
  const list = doc.querySelector('.windowed-list');
  list.scrollTop = 0;
  list.dispatchEvent(new Ev('scroll'));
  await sleep(20);
  list.scrollTop = 1e7;
  list.dispatchEvent(new Ev('scroll'));
};
const scrollToTop = async () => {
  const list = doc.querySelector('.windowed-list');
  list.scrollTop = 0;
  list.dispatchEvent(new Ev('scroll'));
  await sleep(20);
};

let host;

beforeEach(async () => {
  await flushPagedCache();
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.projects = { items: [{ id: 'p1', name: 'Alpha', folders: ['/w/a'] }], status: 'ready', error: null };
  state.convs = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  // The page's module-level view state survives mounts; each test starts
  // from the unfiltered defaults.
  memoryView.filters = null;
  memoryView.openKey = null;
  memoryView.openId = null;
  memoryView.suggestStatus = null;
});

afterEach(() => {
  if (host) render(null, host);
  host = null;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

function mount(arg) {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Memory} arg=${arg} />`, host);
  return host;
}

// toTop waits for the windowed list, then returns it to the head: the
// restore store is module-level, so a test that scrolled to the end
// leaves that offset for the next mount of the same collection key.
const toTop = async () => {
  await until(() => doc.querySelector('.windowed-list'), 'the list never mounted');
  await scrollToTop();
};

test('P1 a 5,000-memory list mounts a bounded window at the top and the end', async () => {
  const rows = fixtureRows(5000, (i) => mem(i));
  memoryApi({ 'GET /api/memories': serveMemories(rows) });
  mount();
  await toTop();
  await until(() => rowOf('m-0'), 'the first page did not render');
  assert.ok(mountedRowCount(doc) <= 40, `mounted ${mountedRowCount(doc)} rows at the top`);

  await scrollToEnd();
  await sleep(80);
  assert.ok(mountedRowCount(doc) <= 40, `mounted ${mountedRowCount(doc)} rows at the end`);
  // Leave the shared restore store at the head so the next mount of this
  // collection key does not open at the far edge and auto-page.
  await scrollToTop();
});

test('P2 scrolling to the end appends offsets 0, 50, 100 — each once, never above the page size', async () => {
  const rows = fixtureRows(300, (i) => mem(i));
  memoryApi({ 'GET /api/memories': serveMemories(rows) });
  mount();
  await toTop();
  await until(() => rowOf('m-0'), 'the first page did not render');

  const offsetsOf = () => listCalls().map((c) => param(c.url, 'offset'));
  for (const off of ['50', '100']) {
    await scrollToEnd();
    await until(() => offsetsOf().includes(off), `offset ${off} was not asked for`);
    await sleep(30);
  }
  assert.deepEqual(offsetsOf().slice(0, 3), ['0', '50', '100'], 'the page walk was not one pass over the offsets');
  for (const c of listCalls()) {
    assert.equal(param(c.url, 'limit'), '50', 'a request did not use the page size');
    assert.ok(+param(c.url, 'limit') <= 200, 'a request exceeded the contract limit');
  }
});

test('P3 a filter change loads the first page of the new combination only', async () => {
  // In use is active-only, so m-0 (active) renders under it and m-1
  // (stale) does not; only m-1 survives the Stale filter.
  const rows = fixtureRows(80, (i) => mem(i, { status: i % 2 ? 'stale' : 'active' }));
  memoryApi({ 'GET /api/memories': serveMemories(rows) });
  mount();
  await toTop();
  await until(() => rowOf('m-0'), 'the In use page did not render');
  assert.ok(!rowOf('m-1'), 'a stale row rendered under In use');

  radio('Stale').click();
  await until(() => listCalls().some((c) => param(c.url, 'status') === 'stale' && param(c.url, 'offset') === '0'), 'the stale first page was not asked for');
  await until(() => rowOf('m-1'), 'the stale page did not render');
  assert.ok(!rowOf('m-0'), 'an active row stayed under the stale filter');
});

test('P4 a burst of keystrokes is one debounced read carrying the last value', async () => {
  const rows = fixtureRows(60, (i) => mem(i));
  memoryApi({ 'GET /api/memories': serveMemories(rows) });
  mount();
  await toTop();
  await until(() => rowOf('m-0'), 'the first page did not render');

  const qReads = () => listCalls().filter((c) => param(c.url, 'q'));
  for (const v of ['gro', 'grow', 'growth']) {
    searchBox().value = v;
    searchBox().dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(30);
  }
  await until(() => qReads().length === 1, 'the debounce did not collapse the burst');
  assert.equal(param(qReads()[0].url, 'q'), 'growth', 'the read did not carry the last value');
  await sleep(300);
  assert.equal(qReads().length, 1, 'a second read fired after the burst settled');
});

test('P5 one row is open at a time', async () => {
  const rows = fixtureRows(20, (i) => mem(i));
  memoryApi({ 'GET /api/memories': serveMemories(rows) });
  mount();
  await toTop();
  await until(() => rowOf('m-0') && rowOf('m-1'), 'the first page did not render');
  await scrollToTop();

  rowOf('m-0').querySelector('button').click();
  await until(() => doc.body.textContent.includes('memory 0 body'), 'the first row did not open');
  rowOf('m-1').querySelector('button').click();
  await until(() => doc.body.textContent.includes('memory 1 body'), 'the second row did not open');
  assert.equal(doc.body.textContent.includes('memory 0 body'), false, 'the first row stayed open');
});

test('P6 leaving and returning restores the filters and rows, then refreshes the head', async () => {
  const rows = fixtureRows(120, (i) => mem(i, { status: i % 2 === 0 ? 'stale' : 'active' }));
  let release = null;
  let gated = false;
  const serve = serveMemories(rows);
  memoryApi({
    'GET /api/memories': (call) => (gated ? new Promise((res) => { release = () => res(serve(call)); }) : serve(call)),
  });
  const staleCalls = () => listCalls().filter((c) => param(c.url, 'status') === 'stale');
  mount();
  await toTop();
  await until(() => rowOf('m-1'), 'the live page did not render');
  radio('Stale').click();
  await until(() => staleCalls().length >= 1, 'the stale filter never read');
  // m-1 is active: its absence proves the stale page replaced the live one.
  await until(() => !rowOf('m-1'), 'the stale page did not render');
  assert.ok(rowOf('m-0'), 'the stale page lost a stale row');

  render(null, host);
  host = null;
  gated = true;
  mount();
  await toTop();
  // The cached rows and the restored filter show while the head read is
  // still in flight — proof nothing waited on a fetch.
  await until(() => rowOf('m-0'), 'the cached stale rows did not restore at once');
  await until(() => staleCalls().length === 2, 'the head refresh was not asked for');
  assert.equal(param(staleCalls()[1].url, 'offset'), '0', 'the revisit read more than the head');
  release();
  await sleep(30);
});

test('P7 a zero result offers Clear filters, which clears every filter', async () => {
  const rows = fixtureRows(40, (i) => mem(i, { status: i % 2 ? 'stale' : 'active' }));
  memoryApi({ 'GET /api/memories': serveMemories(rows) });
  mount();
  await toTop();
  await until(() => rowOf('m-0'), 'the first page did not render');

  // Set every filter: type and scope through their selects, status
  // through the segmented control, then a query that matches nothing.
  const pick = async (label, value) => {
    const el = await until(() => {
      const n = doc.querySelector(`select[aria-label="${label}"]`);
      return n?._slim ? n : null;
    }, `the ${label} select never mounted`);
    el._slim.events.afterChange([{ value }]);
  };
  await pick('Type', 'user');
  await pick('Scope', 'global');
  radio('Stale').click();
  searchBox().value = 'zzz-no-such-memory';
  searchBox().dispatchEvent(new Ev('input', { bubbles: true }));

  await until(() => doc.body.textContent.includes('Nothing matches'), 'the zero-result state did not render');
  button(host, 'Clear filters').click();
  await until(() => rowOf('m-0'), 'the cleared list did not render');
  await sleep(30);
  const last = listCalls().at(-1);
  for (const name of ['q', 'type', 'scope']) {
    assert.equal(param(last.url, name), null, `Clear left ${name} on the request`);
  }
  assert.equal(param(last.url, 'status'), 'active', 'Clear did not return the tab to In use');
});

test('P8 a later-page error keeps the loaded rows and Retry reads the next page', async () => {
  const rows = fixtureRows(120, (i) => mem(i));
  const serve = serveMemories(rows);
  let failNext = true;
  memoryApi({
    'GET /api/memories': (call) => {
      const offset = +(new URL(call.url, 'http://x').searchParams.get('offset') || 0);
      if (offset > 0 && failNext) return [500, { code: 'internal', detail: 'page two broke' }];
      return serve(call);
    },
  });
  mount();
  await toTop();
  await until(() => rowOf('m-0'), 'the first page did not render');

  await scrollToEnd();
  await until(() => doc.body.textContent.includes('Could not load more memories'), 'the later-page error did not render');
  assert.ok(doc.body.textContent.includes('page two broke'), 'the server sentence was not shown');

  failNext = false;
  button(host, 'Retry').click();
  await until(() => listCalls().filter((c) => param(c.url, 'offset') === '50').length === 2, 'Retry did not read the next page again');
  // The window sits at the end; the held rows prove themselves back at
  // the head once the scroll returns.
  await scrollToTop();
  await until(() => rowOf('m-0'), 'the loaded rows were dropped by the error');
});

test('P9 the count line shows page.total, not the rows loaded', async () => {
  const rows = fixtureRows(5000, (i) => mem(i));
  memoryApi({ 'GET /api/memories': serveMemories(rows) });
  mount();
  await toTop();
  await until(() => rowOf('m-0'), 'the first page did not render');
  await until(() => doc.body.textContent.includes('5000 memories'), 'the count line did not show the server total');
  assert.ok(mountedRowCount(doc) <= 40, 'the bounded window was not held');
});

test('P10 suggestions page by status, and the badge still reads limit=1', async () => {
  const pending = fixtureRows(80, (i) => sug(i));
  const decided = fixtureRows(30, (i) => sug(100 + i, { status: 'accepted', decidedAt: '2026-01-02T00:00:00Z' }));
  memoryApi({ 'GET /api/memory-suggestions': serveSuggestions(pending, decided) });
  mount('suggested');
  // The badge read fires on every tab.
  await until(() => badgeCalls().length >= 1, 'the badge read did not fire');

  // Waiting is the first status collection.
  await until(() => suggestionCalls().some((c) => param(c.url, 'status') === 'pending' && param(c.url, 'offset') === '0'), 'the pending first page was not asked for');
  await until(() => rowOf('s-0'), 'the pending rows did not render');

  // Decided is its own collection key: switching loads its first page.
  radio('Decided').click();
  await until(() => suggestionCalls().some((c) => param(c.url, 'status') === 'decided' && param(c.url, 'offset') === '0'), 'the decided first page was not asked for');
  await until(() => rowOf('s-100'), 'the decided rows did not render');
  for (const c of suggestionCalls()) assert.equal(param(c.url, 'limit'), '50', 'a suggestions read did not use the page size');
  assert.ok(badgeCalls().length >= 1, 'the pending badge stopped reading limit=1');
});

test('P11 In use is the default tab: the first request carries status=active and stale rows stay out', async () => {
  const rows = fixtureRows(40, (i) => mem(i, { status: i % 2 ? 'stale' : 'active' }));
  memoryApi({ 'GET /api/memories': serveMemories(rows) });
  mount();
  await toTop();
  await until(() => rowOf('m-0'), 'the In use page did not render');
  assert.equal(param(listCalls()[0].url, 'status'), 'active', 'the first request did not carry status=active');
  assert.ok(!rowOf('m-1'), 'a stale row rendered under In use');
});

test('P12 a freshness-stale row badges Not verified, never Stale', async () => {
  const rows = fixtureRows(10, (i) => mem(i, { freshness: 'stale' }));
  memoryApi({ 'GET /api/memories': serveMemories(rows) });
  mount();
  await toTop();
  const row = await until(() => rowOf('m-0'), 'the row did not render');
  assert.ok(row.textContent.includes('Not verified'), 'the badge did not read Not verified');
  assert.ok(![...row.querySelectorAll('span')].some((el) => el.textContent.trim() === 'Stale'), 'the badge still read Stale');
  // No element in the row carries the warn frame: the badge is text and a dot.
  assert.equal([...row.querySelectorAll('*')].some((el) => (el.getAttribute('class') || '').includes('border-warn')), false, 'a stale row grew a warn frame');
});

test('P13 the Show more row loads the next page on click but is never keyboard-selected', async () => {
  const rows = fixtureRows(120, (i) => mem(i));
  memoryApi({ 'GET /api/memories': serveMemories(rows) });
  mount();
  await toTop();
  await until(() => rowOf('m-0'), 'the first page did not render');

  // The '/more' row mounts only when the window reaches the end.
  await scrollToEnd();
  const more = await until(() => [...doc.querySelectorAll('[data-windowed-row]')].find((el) => el.dataset.key === '/more'), 'the Show more row never mounted');
  const showMore = button(more, 'Show more');
  assert.ok(showMore, 'the Show more button is missing');

  // Arrow-key activation walks only selectable rows: '/more' is skipped.
  const list = doc.querySelector('.windowed-list');
  const press = (key) => { const e = new Ev('keydown', { bubbles: true }); e.key = key; list.dispatchEvent(e); };
  for (let i = 0; i < 60; i++) press('ArrowDown');
  await sleep(30);
  const active = doc.querySelector('[data-active="true"]');
  assert.ok(active === null || active.dataset.key !== '/more', 'arrow keys reached the Show more row');

  // A click on Show more still loads the next page for a pointer user.
  showMore.click();
  await until(() => listCalls().some((c) => param(c.url, 'offset') === '50'), 'Show more did not read the next page');
});
