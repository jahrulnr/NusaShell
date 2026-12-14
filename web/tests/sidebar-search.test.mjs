// #229 chapter 2: the sidebar's thread search asks the server (q=), keeps
// the answers in their own slice, pages them, and restores the unfiltered
// list — rows and scroll — when the query clears. The client never matches
// titles itself.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { Sidebar } = await import('../components/sidebar.js');

const room = (id, title, extra = {}) => ({ id, title, updatedAt: extra.updatedAt || '2026-12-01T10:00:00Z', pinned: false, ...extra });
const page = (data, total = data.length) => ({ data, page: { offset: 0, limit: 30, total, hasMore: data.length < total } });

const mount = () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Sidebar} />`, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const byLabel = (root, tag, label) => root.querySelectorAll(tag).find((el) => el.getAttribute('aria-label') === label);
const rowIds = (root) => [...root.querySelectorAll('[data-thread-row]')].map((el) => el.getAttribute('data-thread-row'));
const searchCalls = () => calls.filter((c) => c.method === 'GET' && c.url.includes('/api/conversations') && c.url.includes('q='));
const scrollBox = (host) => [...host.querySelectorAll('div')].find((d) => (d.className || '').includes('overflow-y-auto'));

beforeEach(() => {
  state.convs = {
    items: [room('c_a', 'Alpha thread'), room('c_b', 'Beta thread'), room('c_c', 'Gamma thread')],
    total: 3, hasMore: false, status: 'ready', error: null, more: false,
  };
  state.threadSearch = { q: '', status: 'idle', rows: [], total: 0, hasMore: false, more: false, error: null };
  state.projects = { items: [], status: 'ready', error: null };
  state.projectThreads = {};
  state.channelRooms = { status: 'ready', items: [], error: null, total: 0 };
  state.prefs = { ...state.prefs, channelsOpen: undefined };
  state.rooms = {};
  state.boss = null;
  state.deleting = [];
  state.writing = {};
  state.route = { view: 'home' };
});

const openSearch = async (host) => {
  byLabel(host, 'button', 'Search threads and projects').click();
  await sleep(10);
  return byLabel(host, 'input', 'Search threads and projects');
};
const type = async (input, value) => { input.value = value; fire(input, 'input'); };

test('Q1 typing sends exactly one q request after the 250 ms debounce', async () => {
  mockApi({ 'GET /api/conversations': page([room('c_hit', 'Hit')]) });
  const host = mount();
  try {
    const input = await openSearch(host);
    await type(input, '00042');
    await sleep(200); // inside the debounce window
    assert.equal(searchCalls().length, 0, 'a request fired before the debounce');
    await sleep(150); // past it
    assert.equal(searchCalls().length, 1, 'exactly one debounced request');
    assert.ok(searchCalls()[0].url.includes('q=00042'), searchCalls()[0].url);
    await sleep(20);
    assert.deepEqual(rowIds(host), ['c_hit']);
  } finally { unmount(host); }
});

test('Q2 results render in server order and the loaded list is unchanged', async () => {
  // The server ranks; the client draws its order as given.
  mockApi({ 'GET /api/conversations': page([room('c_second', 'Second'), room('c_first', 'First')]) });
  const host = mount();
  try {
    const input = await openSearch(host);
    const before = state.convs.items;
    await type(input, 'thread');
    await sleep(320);
    assert.deepEqual(rowIds(host), ['c_second', 'c_first'], 'server rank order, not client-sorted');
    assert.equal(state.convs.items, before, 'the loaded pages object is untouched');
    assert.equal(state.convs.items.length, 3);
  } finally { unmount(host); }
});

test('Q3 clearing restores the unfiltered rows and the recorded scroll', async () => {
  mockApi({ 'GET /api/conversations': page([room('c_hit', 'Hit')]) });
  const host = mount();
  try {
    const box = scrollBox(host);
    assert.ok(box, 'the list scroll container exists');
    box.scrollTop = 240;
    const input = await openSearch(host);
    await type(input, 'hit');
    await sleep(320);
    assert.deepEqual(rowIds(host), ['c_hit']);
    box.scrollTop = 0; // what a shrinking result list does to the scroll in a browser
    await type(input, '');
    await sleep(20);
    assert.deepEqual(rowIds(host), ['c_a', 'c_b', 'c_c'], 'the unfiltered rows are back');
    assert.equal(box.scrollTop, 240, 'the scroll position recorded before the search is restored');
  } finally { unmount(host); }
});

test('Q4 a stale response for an older query does not replace the newer results', async () => {
  mockApi({
    'GET /api/conversations': async (call) => {
      const q = new URL(call.url, 'http://x').searchParams.get('q');
      if (q === 'alpha') {
        await sleep(400); // lands after the newer query already owns the slice
        return page([room('c_alpha', 'Alpha hit')]);
      }
      return page([room('c_beta', 'Beta hit')]);
    },
  });
  const host = mount();
  try {
    const input = await openSearch(host);
    await type(input, 'alpha');
    await sleep(300); // alpha's request is in flight (still inside its 400 ms)
    await type(input, 'beta');
    await sleep(400); // beta answers, then alpha's late answer arrives and must drop
    assert.deepEqual(rowIds(host), ['c_beta'], 'the newer query owns the results');
    assert.equal(state.threadSearch.q, 'beta');
  } finally { unmount(host); }
});

test('Q5 Load more requests the next offset with the same q and appends', async () => {
  mockApi({
    'GET /api/conversations': (call) => {
      const offset = new URL(call.url, 'http://x').searchParams.get('offset');
      return offset === '1'
        ? { data: [room('c_r2', 'Result two')], page: { offset: 1, limit: 30, total: 2, hasMore: false } }
        : { data: [room('c_r1', 'Result one')], page: { offset: 0, limit: 30, total: 2, hasMore: true } };
    },
  });
  const host = mount();
  try {
    const input = await openSearch(host);
    await type(input, 'result');
    await sleep(320);
    assert.deepEqual(rowIds(host), ['c_r1']);
    const more = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Load more'));
    assert.ok(more, 'the search Load more shows while rows < total');
    more.click();
    await sleep(30);
    const last = searchCalls().at(-1);
    assert.ok(last.url.includes('offset=1') && last.url.includes('q=result'), last.url);
    await sleep(10);
    assert.deepEqual(rowIds(host), ['c_r1', 'c_r2'], 'the next page appended in order');
    assert.equal([...host.querySelectorAll('button')].find((b) => b.textContent.includes('Load more')), undefined, 'Load more hides at total');
  } finally { unmount(host); }
});

test('Q6 a project thread appears flat and names its project', async () => {
  state.projects = { items: [{ id: 'p_1', name: 'Field kit', folders: [], threads: 1, pinned: false }], status: 'ready', error: null };
  mockApi({ 'GET /api/conversations': page([room('c_proj', 'Project thread', { projectId: 'p_1' })]) });
  const host = mount();
  try {
    const input = await openSearch(host);
    await type(input, 'project');
    await sleep(320);
    assert.deepEqual(rowIds(host), ['c_proj']);
    const row = host.querySelector('[data-thread-row="c_proj"]');
    assert.match(row.textContent, /Project thread/);
    assert.match(row.textContent, /Field kit/, 'the project name shows in muted text');
    // Flat: no project grouping headers in search mode.
    assert.equal([...host.querySelectorAll('button')].some((b) => b.getAttribute('aria-expanded') !== null && b.textContent.includes('Field kit')), false);
  } finally { unmount(host); }
});

test('Q7 the client does not filter result rows — the server owns matching', async () => {
  // The server answered this row for q=zzz; its title does not contain it,
  // and it still renders — no client-side title match.
  mockApi({ 'GET /api/conversations': page([room('c_odd', 'Completely unrelated title')]) });
  const host = mount();
  try {
    const input = await openSearch(host);
    await type(input, 'zzz');
    await sleep(320);
    assert.deepEqual(rowIds(host), ['c_odd'], 'a non-matching title the server returned still renders');
  } finally { unmount(host); }
});
