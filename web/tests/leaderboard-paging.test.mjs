// The leaderboard data layer: one paged collection per tab/query/mapped/
// tier/sort combination over GET /api/leaderboard, the response's page
// and counts exposed on getState, the LRU restoring rows on a revisit,
// the view holder remembering the last tab/q/mapped/tier/sort, and the
// loaders replacing held rows when the snapshot stamp moves on either
// tab. Nothing here is a live server.
import { calls, mockApi } from './env.mjs';
import { flushPagedCache } from './growth.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import {
  LB_PAGE, createLeaderboardCollection, leaderboardKey, leaderboardView, setLeaderboardView,
} from '../lib/leaderboard.js';

const model = (i, over = {}) => ({
  providerId: 'prov_a',
  providerName: 'Provider A',
  modelId: `model-${i}`,
  modelName: `Model ${i}`,
  effort: 'default',
  tier: 'mid',
  reason: 'arena',
  source: 'arena',
  score: 1400,
  matchedDisplay: `Model ${i}`,
  arena: { rating: 1400, display: `Model ${i}`, ratingLower: null, ratingUpper: null, voteCount: null },
  candidates: [],
  ...over,
});

const entry = (i, over = {}) => ({
  source: 'arena',
  modelDisplay: `Arena ${i}`,
  key: `arena ${i}`,
  score: 1400 + i,
  ...over,
});

// serveLeaderboard answers the way the contract does: the tab picks the
// row set, q/mapped/tier narrow it, offset/limit page it, and page.total
// counts every match. mapped splits mine rows on arena != null; tier
// filters on the row's verdict tier and is never sent on arena; sort
// orders arena rows by score — 'rating' descending, 'rating-asc'
// ascending, anything else keeps the snapshot order. stamp (a value or
// () => value) becomes sources[0].fetchedAt so tests can land a new
// snapshot; arena may be a function for a mutable row set.
const serveLeaderboard = ({ models = [], arena = [], counts, stamp = null } = {}) => {
  const arenaRows = typeof arena === 'function' ? arena : () => arena;
  const stampOf = typeof stamp === 'function' ? stamp : () => stamp;
  return (call) => {
    const url = new URL(call.url, 'http://local');
    const tab = url.searchParams.get('tab') || 'mine';
    const offset = +(url.searchParams.get('offset') || 0);
    const limit = +(url.searchParams.get('limit') || 50);
    const q = (url.searchParams.get('q') || '').toLowerCase();
    const mapped = url.searchParams.get('mapped') || 'all';
    const tier = url.searchParams.get('tier') || '';
    const sort = url.searchParams.get('sort') || '';
    let rows = tab === 'arena' ? arenaRows() : models;
    if (tab !== 'arena' && mapped === 'mapped') rows = rows.filter((m) => m.arena != null);
    if (tab !== 'arena' && mapped === 'unmapped') rows = rows.filter((m) => m.arena == null);
    if (tab !== 'arena' && tier) rows = rows.filter((m) => (m.tier || 'unknown') === tier);
    if (q) {
      rows = tab === 'arena'
        ? rows.filter((e) => [e.modelDisplay, e.key].some((v) => String(v ?? '').toLowerCase().includes(q)))
        : rows.filter((m) => [m.modelName, m.modelId, m.providerName].some((v) => String(v ?? '').toLowerCase().includes(q)));
    }
    if (tab === 'arena' && (sort === 'rating' || sort === 'rating-asc')) {
      const sign = sort === 'rating' ? -1 : 1;
      rows = [...rows].sort((a, b) => sign * ((a.score || 0) - (b.score || 0)));
    }
    const items = rows.slice(offset, offset + limit);
    return {
      refreshing: false,
      sources: [{ id: 'arena', name: 'LMArena', sourceUrl: 'https://example.com', fetchedAt: stampOf(), upstreamDate: '', lastError: '', lastErrorAt: null }],
      tab,
      page: { offset, limit, total: rows.length, hasMore: offset + items.length < rows.length },
      counts: counts || {
        mine: models.length,
        mapped: models.filter((m) => m.arena != null).length,
        unmapped: models.filter((m) => m.arena == null).length,
        arena: arenaRows().length,
      },
      models: tab === 'mine' ? items : [],
      arena: tab === 'arena' ? items : [],
    };
  };
};

const lbCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/leaderboard'));
const param = (url, name) => new URL(url, 'http://x').searchParams.get(name);
const hasParam = (url, name) => new URL(url, 'http://x').searchParams.has(name);

beforeEach(async () => {
  await flushPagedCache();
  setLeaderboardView({ tab: 'mine', q: '', mapped: 'all', tier: '', sort: '' });
});

test('L1 the first mine request carries tab=mine, offset=0, limit=100, and no q or mapped', async () => {
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ models: [model(0), model(1)] }) });
  const c = createLeaderboardCollection({ tab: 'mine' });
  await c.loadFirst();
  assert.equal(lbCalls().length, 1, 'the first load did not read once');
  const url = lbCalls()[0].url;
  assert.equal(param(url, 'tab'), 'mine');
  assert.equal(param(url, 'offset'), '0');
  assert.equal(param(url, 'limit'), String(LB_PAGE));
  assert.equal(hasParam(url, 'q'), false, 'an empty q was sent');
  assert.equal(hasParam(url, 'mapped'), false, 'an empty mapped was sent');
  assert.equal(c.getState().rows.length, 2);
});

test('L2 loadNext walks offsets 100, 200 — each once; refreshHead re-reads only the head', async () => {
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ models: Array.from({ length: 250 }, (_, i) => model(i)) }) });
  const c = createLeaderboardCollection({ tab: 'mine' });
  await c.loadFirst();
  await c.loadNext();
  await c.loadNext();
  const offsets = lbCalls().map((c2) => param(c2.url, 'offset'));
  assert.deepEqual(offsets, ['0', '100', '200']);
  assert.equal(c.getState().rows.length, 250);
  await c.refreshHead();
  assert.deepEqual(lbCalls().map((c2) => param(c2.url, 'offset')), ['0', '100', '200', '0']);
  assert.equal(c.getState().rows.length, 250, 'the head refresh dropped held rows');
});

test('L3 a mapped change opens a separate collection; coming back refetches nothing', async () => {
  const models = [model(0), model(1, { arena: null, reason: 'unmatched', source: null, score: null, matchedDisplay: null }), model(2, { arena: null, reason: 'unmatched', source: null, score: null, matchedDisplay: null })];
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ models }) });
  const all = createLeaderboardCollection({ tab: 'mine', mapped: 'all' });
  await all.loadFirst();
  assert.equal(all.getState().rows.length, 3);

  const unmapped = createLeaderboardCollection({ tab: 'mine', mapped: 'unmapped' });
  await unmapped.loadFirst();
  assert.equal(param(lbCalls().at(-1).url, 'mapped'), 'unmapped');
  assert.equal(unmapped.getState().rows.length, 2);

  // Back on 'all': a fresh controller restores the LRU rows at once and
  // fires no request — the held collection was never reloaded.
  const back = createLeaderboardCollection({ tab: 'mine', mapped: 'all' });
  assert.equal(back.getState().rows.length, 3, 'the cached rows did not restore');
  assert.equal(lbCalls().length, 2, 'coming back fired a request');
});

test('L4 the arena tab never sends mapped, even when the view carries one', async () => {
  setLeaderboardView({ tab: 'all', q: '', mapped: 'unmapped' });
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ arena: [entry(0), entry(1)] }) });
  const c = createLeaderboardCollection({ tab: 'all', mapped: 'unmapped' });
  await c.loadFirst();
  const url = lbCalls()[0].url;
  assert.equal(param(url, 'tab'), 'arena', "the page's 'all' tab did not map to arena");
  assert.equal(hasParam(url, 'mapped'), false, 'mapped leaked onto the arena request');
  assert.equal(c.getState().rows.length, 2);
  assert.equal(c.getState().rows[0].modelDisplay, 'Arena 0');
});

test('L5 counts come through unchanged: mine, mapped, unmapped, arena', async () => {
  const counts = { mine: 5, mapped: 2, unmapped: 3, arena: 7 };
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ models: [model(0)], counts }) });
  const c = createLeaderboardCollection({ tab: 'mine' });
  await c.loadFirst();
  assert.deepEqual(c.getState().counts, counts);
});

test('L6 a cache hit restores rows at once; refreshHead merges the head only', async () => {
  const models = Array.from({ length: 150 }, (_, i) => model(i));
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ models }) });
  const first = createLeaderboardCollection({ tab: 'mine', q: 'model' });
  await first.loadFirst();
  await first.loadNext();
  assert.equal(first.getState().rows.length, 150);
  first.dispose();

  // A new controller on the same key holds the rows before any fetch.
  const again = createLeaderboardCollection({ tab: 'mine', q: 'model' });
  assert.equal(again.getState().rows.length, 150, 'the cached rows did not restore at once');
  assert.equal(lbCalls().length, 2, 'the cache hit itself fetched');

  await again.refreshHead();
  const headCalls = lbCalls().filter((c2) => param(c2.url, 'offset') === '0');
  assert.equal(headCalls.length, 2, 'refreshHead did not read exactly the head once');
  assert.equal(again.getState().rows.length, 150, 'the head merge dropped held rows');
});

test('L7 a later-page error keeps every loaded row; retry asks the same offset', async () => {
  const models = Array.from({ length: 150 }, (_, i) => model(i));
  const serve = serveLeaderboard({ models });
  let failNext = true;
  mockApi({
    'GET /api/leaderboard': (call) => {
      const offset = +(new URL(call.url, 'http://x').searchParams.get('offset') || 0);
      if (offset > 0 && failNext) return [500, { code: 'internal', detail: 'page two broke' }];
      return serve(call);
    },
  });
  const c = createLeaderboardCollection({ tab: 'mine' });
  await c.loadFirst();
  await c.loadNext();
  assert.equal(c.getState().status, 'error');
  assert.equal(c.getState().rows.length, 100, 'the error dropped loaded rows');

  failNext = false;
  await c.loadNext();
  const offsets = lbCalls().map((c2) => param(c2.url, 'offset'));
  assert.deepEqual(offsets, ['0', '100', '100'], 'the retry did not re-ask the same offset');
  assert.equal(c.getState().rows.length, 150);
});

test('L8 the view holder restores the last tab, q, mapped, tier, and sort', async () => {
  assert.deepEqual(leaderboardView(), { tab: 'mine', q: '', mapped: 'all', tier: '', sort: '' });
  setLeaderboardView({ tab: 'all', q: 'gpt', mapped: 'unmapped', tier: 'mid', sort: 'rating-asc' });
  // Simulated leave and return: the holder is module state, so a second
  // read — as a remounted page would do — sees the same values.
  assert.deepEqual(leaderboardView(), { tab: 'all', q: 'gpt', mapped: 'unmapped', tier: 'mid', sort: 'rating-asc' });
  setLeaderboardView({ q: 'claude' });
  assert.deepEqual(leaderboardView(), { tab: 'all', q: 'claude', mapped: 'unmapped', tier: 'mid', sort: 'rating-asc' });
});

test('L9 an empty q is never sent as q=', async () => {
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ models: [model(0)] }) });
  const c = createLeaderboardCollection({ tab: 'mine', q: '' });
  await c.loadFirst();
  assert.equal(hasParam(lbCalls()[0].url, 'q'), false);
  const keyed = createLeaderboardCollection({ tab: 'mine', q: 'gpt' });
  await keyed.loadFirst();
  assert.equal(param(lbCalls().at(-1).url, 'q'), 'gpt');
  assert.notEqual(leaderboardKey('mine', '', 'all'), leaderboardKey('mine', 'gpt', 'all'));
});

// ---------- tier ----------

test('L10 a nonempty tier keys its own collection and rides the request', async () => {
  const models = [
    model(0, { tier: 'mid' }),
    model(1, { tier: 'frontier' }),
    model(2, { tier: 'unknown', arena: null, reason: 'unmatched', source: null, score: null, matchedDisplay: null }),
  ];
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ models }) });
  const c = createLeaderboardCollection({ tab: 'mine', mapped: 'mapped', tier: 'mid' });
  await c.loadFirst();
  const url = lbCalls().at(-1).url;
  assert.equal(param(url, 'tier'), 'mid');
  assert.equal(param(url, 'mapped'), 'mapped');
  assert.equal(c.getState().rows.length, 1, 'the tier filter did not reach the server');
  assert.equal(c.getState().rows[0].modelId, 'model-0');

  // The tier is part of the key: same tab/q/mapped under another tier is
  // a different collection, and the no-tier key is untouched.
  assert.notEqual(
    leaderboardKey('mine', '', 'mapped', 'mid'),
    leaderboardKey('mine', '', 'mapped', 'frontier'));
  assert.notEqual(
    leaderboardKey('mine', '', 'mapped', 'mid'),
    leaderboardKey('mine', '', 'mapped'));
  assert.notEqual(
    leaderboardKey('mine', '', 'unmapped', 'mid'),
    leaderboardKey('mine', '', 'mapped', 'mid'), 'the unmapped tier shares the mapped key');
  // A query that literally reads tier=… cannot collide with the tier key.
  assert.notEqual(
    leaderboardKey('mine', 'tier=mid', 'mapped'),
    leaderboardKey('mine', '', 'mapped', 'mid'));
});

test('L11 an empty tier is never sent and the arena tab never carries one', async () => {
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ models: [model(0)], arena: [entry(0)] }) });
  const all = createLeaderboardCollection({ tab: 'mine', mapped: 'all', tier: '' });
  await all.loadFirst();
  assert.equal(hasParam(lbCalls().at(-1).url, 'tier'), false, 'an empty tier was sent');

  // Even a caller that hands the arena tab a tier gets the arena key and
  // no tier param — the wire contract rejects it there.
  const arena = createLeaderboardCollection({ tab: 'all', tier: 'mid' });
  await arena.loadFirst();
  const url = lbCalls().at(-1).url;
  assert.equal(param(url, 'tab'), 'arena');
  assert.equal(hasParam(url, 'tier'), false, 'tier leaked onto the arena request');
  assert.equal(leaderboardKey('all', '', 'all', 'mid'), leaderboardKey('all', '', 'all'), 'the arena key changed with tier');
});

test('L12 the unmapped collection carries the same tier and restores under it', async () => {
  const models = [
    model(0, { tier: 'mid' }),
    model(1, { tier: 'unknown', arena: null, reason: 'unmatched', source: null, score: null, matchedDisplay: null }),
    model(2, { tier: 'unknown', arena: null, reason: 'alias_not_found', source: null, score: null, matchedDisplay: null }),
  ];
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ models }) });
  const u = createLeaderboardCollection({ tab: 'mine', mapped: 'unmapped', tier: 'unknown' });
  await u.loadFirst();
  const url = lbCalls().at(-1).url;
  assert.equal(param(url, 'mapped'), 'unmapped');
  assert.equal(param(url, 'tier'), 'unknown', 'tier=unknown was not sent verbatim');
  assert.equal(u.getState().rows.length, 2);

  // A fresh controller on the tiered key restores the LRU rows at once.
  const again = createLeaderboardCollection({ tab: 'mine', mapped: 'unmapped', tier: 'unknown' });
  assert.equal(again.getState().rows.length, 2, 'the tiered cache did not restore');
  assert.equal(lbCalls().length, 1, 'the cache hit fetched');
});

// ---------- arena sort and snapshot stamps ----------

test('L13 an arena sort keys its own collection and rides every page; mine never sends it', async () => {
  const arena = Array.from({ length: 150 }, (_, i) => entry(i, { score: 1000 + i }));
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ arena, models: [model(0)] }) });
  const c = createLeaderboardCollection({ tab: 'all', sort: 'rating-asc' });
  await c.loadFirst();
  await c.loadNext();
  const urls = lbCalls().map((c2) => c2.url);
  assert.equal(param(urls[0], 'sort'), 'rating-asc');
  assert.equal(param(urls[1], 'sort'), 'rating-asc', 'the sort was not sent on the next page');
  // Ascending: the lowest score leads, and the order is the server's —
  // the client never re-sorts.
  assert.equal(c.getState().rows[0].key, 'arena 0');
  assert.equal(c.getState().rows[1].key, 'arena 1');

  // The sort is part of the key: each direction and the cache order are
  // distinct collections, and a literal query cannot collide.
  assert.equal(leaderboardKey('all', '', 'all', '', 'rating-asc'), 'leaderboard:arena-sort:rating-asc:');
  assert.notEqual(leaderboardKey('all', '', 'all', '', 'rating-asc'), leaderboardKey('all', '', 'all'));
  assert.notEqual(leaderboardKey('all', '', 'all', '', 'rating'), leaderboardKey('all', '', 'all', '', 'rating-asc'));
  assert.notEqual(
    leaderboardKey('all', 'rating-asc', 'all'),
    leaderboardKey('all', '', 'all', '', 'rating-asc'), 'a query spelled like a sort collided with the sort key');

  // The default arena request omits sort entirely.
  const def = createLeaderboardCollection({ tab: 'all' });
  await def.loadFirst();
  assert.equal(hasParam(lbCalls().at(-1).url, 'sort'), false, 'the default arena request sent sort');

  // Mine ignores sort even when a caller hands one over.
  const m = createLeaderboardCollection({ tab: 'mine', sort: 'rating-asc' });
  await m.loadFirst();
  const mUrl = lbCalls().at(-1).url;
  assert.equal(param(mUrl, 'tab'), 'mine');
  assert.equal(hasParam(mUrl, 'sort'), false, 'sort leaked onto the mine request');
  assert.equal(leaderboardKey('mine', '', 'all', '', 'rating-asc'), leaderboardKey('mine', '', 'all'), 'the mine key changed with sort');
});

test('L14 a new snapshot stamp replaces the collection on refreshHead even when keys overlap', async () => {
  // 150 rows in snapshot order; reversing keeps every key but moves the
  // head page to the old tail.
  const rows = Array.from({ length: 150 }, (_, i) => entry(i, { score: 2000 - i }));
  let stamp = 't1';
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ arena: () => rows, stamp: () => stamp }) });
  const c = createLeaderboardCollection({ tab: 'all' });
  await c.loadFirst();
  await c.loadNext();
  assert.equal(c.getState().rows.length, 150);
  assert.equal(c.getState().rows[0].key, 'arena 0');

  // Same stamp, reordered page: the page shares keys with the held rows but
  // cannot prove the join (the held head is now the page's tail), so the
  // held range is read again and the server's order wins — no loaded row
  // falls out of the list.
  rows.reverse();
  await c.refreshHead();
  let s = c.getState();
  assert.equal(s.rows.length, 150, 'the reordered refresh dropped rows the server still lists');
  assert.equal(s.rows[0].key, 'arena 149', 'the re-read did not take the server order');
  assert.equal(s.rows[149].key, 'arena 0');

  // New stamp: the whole snapshot moved, so the page is a replacement —
  // page order leads and nothing stale survives behind it.
  stamp = 't2';
  const genBefore = s.generation;
  await c.refreshHead();
  s = c.getState();
  assert.equal(s.rows.length, 100, 'the replaced collection kept stale tail rows');
  assert.equal(s.rows[0].key, 'arena 149', 'the new snapshot head did not lead in page order');
  assert.equal(s.rows[99].key, 'arena 50');
  assert.equal(s.hasMore, true);
  assert.equal(s.generation, genBefore + 1, 'the replacement did not start a new generation');
});

test('L15 loadNext discovering a new stamp re-reads offset 0; the next page continues on the new snapshot', async () => {
  const rows = Array.from({ length: 150 }, (_, i) => entry(i, { score: 2000 - i }));
  let stamp = 't1';
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ arena: () => rows, stamp: () => stamp }) });
  const c = createLeaderboardCollection({ tab: 'all' });
  await c.loadFirst();
  assert.equal(c.getState().rows.length, 100);
  assert.equal(c.getState().rows[0].key, 'arena 0');

  // The snapshot lands between pages: the offset-100 read sees the new
  // stamp, refuses its own slice, and re-reads offset 0 as a replacement.
  rows.reverse();
  stamp = 't2';
  await c.loadNext();
  let s = c.getState();
  assert.equal(s.rows.length, 100, 'the stale tail survived the snapshot swap');
  assert.equal(s.rows[0].key, 'arena 149', 'the new snapshot head did not lead');
  assert.equal(s.rows[99].key, 'arena 50');

  // The following page continues on the NEW snapshot at offset 100.
  await c.loadNext();
  s = c.getState();
  assert.equal(s.rows.length, 150);
  assert.deepEqual(s.rows.map((r) => r.key), rows.map((r) => r.key), 'the tail is not the new snapshot order');
  const offsets = lbCalls().map((c2) => param(c2.url, 'offset'));
  assert.deepEqual(offsets, ['0', '100', '0', '100'], 'the discovery did not re-read offset 0 before continuing');
});

test('L16 a new snapshot stamp replaces a mine collection on refreshHead; the same stamp keeps later pages', async () => {
  // 150 mine rows in server order; reversing keeps every key but moves
  // the head page to the old tail — My models orders by rating too, so
  // a landed fetch reorders it exactly like the arena tab.
  const rows = Array.from({ length: 150 }, (_, i) => model(i, { score: 2000 - i }));
  let stamp = 't1';
  mockApi({ 'GET /api/leaderboard': serveLeaderboard({ models: rows, stamp: () => stamp }) });
  const c = createLeaderboardCollection({ tab: 'mine', mapped: 'mapped' });
  await c.loadFirst();
  await c.loadNext();
  assert.equal(c.getState().rows.length, 150);
  assert.equal(c.getState().rows[0].modelId, 'model-0');

  // Same stamp: the head merge applies and the loaded later pages stay.
  await c.refreshHead();
  let s = c.getState();
  assert.equal(s.rows.length, 150, 'the same-stamp refresh dropped held rows');
  assert.equal(s.rows[100].modelId, 'model-100', 'the same-stamp refresh reordered held rows');

  // New stamp and a reordered page: the collection restarts from the
  // new head — the new page in the new order, no old-order row left.
  rows.reverse();
  stamp = 't2';
  await c.refreshHead();
  s = c.getState();
  assert.equal(s.rows.length, 100, 'the replaced collection kept stale tail rows');
  assert.deepEqual(s.rows.map((r) => r.modelId),
    Array.from({ length: 100 }, (_, i) => `model-${149 - i}`),
    'the new snapshot head did not lead in page order');
  assert.equal(s.hasMore, true);
});
