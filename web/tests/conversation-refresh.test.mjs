// The sidebar's thread list against a fake server that keeps the real
// ordered list: a refresh joins the head page to the rows held under it (or
// reads the held range again), Load more continues where the held rows end,
// and no thread a refresh did not prove gone may fall out of the list.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { state, emitCount } from '../lib/store.js';
import { loadConversations } from '../lib/chat.js';

installDOM();

const thread = (id, extra = {}) => ({ id, title: 'T ' + id, updatedAt: '2026-01-01T00:00:00Z', ...extra });
const threads = (n, prefix = 'c_') => Array.from({ length: n }, (_, i) => thread(prefix + i));
const ids = (rows) => rows.map((x) => x.id);
const offsets = () => calls
  .filter((c) => c.method === 'GET' && c.url.startsWith('/api/conversations'))
  .map((c) => {
    const url = new URL(c.url, 'http://x');
    return url.searchParams.has('offset') && !url.searchParams.has('channelLinked')
      && !url.searchParams.has('automationRooms') && !url.searchParams.has('skillBuilds')
      ? Number(url.searchParams.get('offset')) : null;
  })
  .filter((n) => n !== null);

// A fake server holding one ordered list. opts.before runs before each page
// is cut, so a test can change the list between two requests; opts.fail
// answers that offset with a 500. The sidebar's other list routes answer
// empty so a scheduled refresh does not read the thread list twice.
function serveList(list, opts = {}) {
  const srv = { list };
  mockApi({
    'GET /api/conversations': (call) => {
      const url = new URL(call.url, 'http://x');
      if (url.searchParams.has('channelLinked') || url.searchParams.has('automationRooms') || url.searchParams.has('skillBuilds')) {
        return { data: [], page: { offset: 0, limit: 30, total: 0, hasMore: false } };
      }
      const offset = Number(url.searchParams.get('offset') || 0);
      const limit = Number(url.searchParams.get('limit') || 30);
      opts.before?.(srv, offset, limit);
      if (opts.fail?.(offset)) return [500, { code: 'internal', detail: 'the page did not answer' }];
      const data = srv.list.slice(offset, offset + limit);
      return { data, page: { offset, limit, total: srv.list.length, hasMore: offset + data.length < srv.list.length } };
    },
    'GET /api/projects': { data: [] },
  });
  return srv;
}

const seed = (items, total = items.length) => {
  state.convs = { items, total, hasMore: items.length < total, status: 'ready', error: null, more: false, at: 0 };
};

beforeEach(() => {
  state.convs = { items: [], total: 0, hasMore: false, status: 'ready', error: null, more: false };
  state.toasts = [];
  state.channelRooms = { status: 'ready', items: [], error: null, total: 0 };
  state.projects = { items: [], status: 'ready', error: null };
  state.boss = null;
  state.bossLoad = { status: 'idle', error: null };
  state.projectThreads = {};
  state.route = { view: 'home' };
});

test('an insert at the head leaves 120 held threads whole, and Load more goes on from the end', async () => {
  const list = threads(120);
  const srv = serveList(list);
  seed(list);
  srv.list = [thread('c_new'), ...list];
  await loadConversations();
  await loadConversations(true);
  const rows = ids(state.convs.items);
  assert.equal(new Set(rows).size, rows.length, 'a thread was listed twice');
  assert.deepEqual(rows, ids(srv.list), 'the sidebar lost a thread or misordered one');
  assert.equal(state.convs.total, 121);
  assert.deepEqual(offsets(), [0, 121], 'the refresh and the Load more asked these offsets');
});

test('an insert while Load more is in flight loses nothing', async () => {
  const list = threads(120);
  let inserted = false;
  const srv = serveList(list, {
    before: (s, offset) => {
      if (offset === 120 && !inserted) {
        inserted = true;
        s.list = [thread('c_new'), ...list];
      }
    },
  });
  seed(list);
  await loadConversations(true);
  const rows = ids(state.convs.items);
  assert.equal(new Set(rows).size, rows.length, 'a thread was listed twice');
  assert.deepEqual(rows, ids(srv.list), 'the in-flight page was appended over a moved list');
  assert.deepEqual(offsets(), [120, 0, 100], 'the moved page was not read again from the head');
});

test('a thread deleted past the head page is gone after a refresh', async () => {
  const list = threads(120);
  const srv = serveList(list);
  seed(list);
  srv.list = list.filter((x) => x.id !== 'c_110');
  await loadConversations();
  const rows = ids(state.convs.items);
  assert.deepEqual(rows, ids(srv.list), 'the deleted thread stayed or another fell out');
  assert.equal(state.convs.total, 119);
});

test('a thread unpinned to below the head page keeps the whole list in the server order', async () => {
  const list = threads(120).map((x, i) => (i === 5 ? { ...x, pinned: true } : x));
  const srv = serveList(list);
  seed(list);
  const unpinned = { ...list[5], pinned: false };
  srv.list = [...list.slice(0, 5), ...list.slice(6), unpinned];
  await loadConversations();
  const rows = ids(state.convs.items);
  assert.deepEqual(rows, ids(srv.list), 'a row that moved below the page was lost or misplaced');
  assert.equal(state.convs.items.at(-1).pinned, false);
});

test('a held thread bumped to the head costs one request and nothing is lost', async () => {
  const list = threads(120);
  const srv = serveList(list);
  seed(list);
  srv.list = [list[110], ...list.filter((x) => x.id !== 'c_110')];
  await loadConversations();
  const rows = ids(state.convs.items);
  assert.deepEqual(offsets(), [0], 'a deep bump was not proved by the page, so it re-read');
  assert.deepEqual(rows, ids(srv.list), 'a thread the page never spoke about was dropped');
});

test('5,000 threads page to the end with each offset asked once, then one quiet refresh costs one request', async () => {
  const list = threads(5000);
  const srv = serveList(list);
  seed([], 0);
  await loadConversations();
  while (state.convs.hasMore) await loadConversations(true);
  const asked = offsets();
  const expected = [0];
  for (let at = 30; at < 5000; at += 30) expected.push(at);
  assert.deepEqual(asked, expected, 'an offset was asked twice or skipped');
  const rows = ids(state.convs.items);
  assert.equal(new Set(rows).size, 5000, 'a thread was unreachable or listed twice');
  assert.deepEqual(rows, ids(list), 'the loaded rows are not the server order');

  srv.list = [thread('c_new'), ...list];
  calls.length = 0;
  await loadConversations();
  assert.deepEqual(offsets(), [0], 'a quiet refresh after an insert read more than the head page');
  assert.deepEqual(ids(state.convs.items), ids(srv.list), 'the fresh insert cost a row');
});

test('a list that changes on every page of a held-range read stops after three tries and keeps the rows', async () => {
  const list = threads(120);
  let changing = true;
  let extra = 0;
  const srv = serveList(list, {
    before: (s) => {
      if (changing) s.list = [...s.list, thread('x' + extra++)];
    },
  });
  // A held row deleted inside the head range: the page cannot prove the join.
  srv.list = list.filter((x) => x.id !== 'c_1');
  seed(list);
  const held = state.convs.items;
  await loadConversations();
  assert.equal(state.convs.items, held, 'rows changed while the read never settled');
  assert.deepEqual(offsets(), [0, 0, 100, 0, 100, 0, 100], 'the head read then three attempts of two pages');

  // The read never settled, so the list asked for the next refresh later.
  changing = false;
  await sleep(400);
  assert.deepEqual(ids(state.convs.items), ids(srv.list), 'the scheduled refresh did not settle the list');
});

test('a failure on the second page of a held-range read keeps the old rows and says so', async () => {
  const list = threads(120);
  const srv = serveList(list, { fail: (offset) => offset === 100 });
  srv.list = list.filter((x) => x.id !== 'c_1');
  seed(list);
  const held = state.convs.items;
  await loadConversations();
  assert.equal(state.convs.items, held, 'a failed page dropped the held rows');
  assert.equal(state.convs.total, 120);
  assert.equal(state.toasts.at(-1).kind, 'error');
  assert.match(state.toasts.at(-1).message, /Could not refresh threads/);
});

test('a refresh that changes nothing keeps the same rows and asks for no render', async () => {
  const list = threads(120);
  serveList(list);
  seed(list);
  const items = state.convs.items;
  const asked = emitCount();
  await loadConversations();
  assert.equal(state.convs.items, items, 'the rows array was replaced for an identical answer');
  assert.equal(emitCount(), asked, 'an identical refresh asked for a render');
  assert.deepEqual(offsets(), [0], 'an identical refresh read past the head page');
});

test('a thread deleted here leaves the list one shorter and Load more skips nothing', async () => {
  const list = threads(120);
  const srv = serveList(list);
  seed(list);
  // What forgetThread leaves behind: the row gone, the count one lower.
  srv.list = list.filter((x) => x.id !== 'c_5');
  state.convs.items = list.filter((x) => x.id !== 'c_5');
  state.convs.total = 119;
  await loadConversations(true);
  const rows = ids(state.convs.items);
  assert.equal(new Set(rows).size, rows.length, 'a thread was listed twice');
  assert.deepEqual(rows, ids(srv.list), 'Load more skipped a thread after the local delete');
});
