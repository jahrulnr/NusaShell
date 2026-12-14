// The leaderboard data layer: one paged collection per tab/query/mapped
// combination over GET /api/leaderboard, the response's page and counts
// exposed on getState, the LRU restoring rows on a revisit, and the view
// holder remembering the last tab, q, and mapped. Nothing here is a live
// server.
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
// row set, q/mapped narrow it, offset/limit page it, and page.total
// counts every match. mapped splits mine rows on arena != null.
const serveLeaderboard = ({ models = [], arena = [], counts } = {}) => (call) => {
  const url = new URL(call.url, 'http://local');
  const tab = url.searchParams.get('tab') || 'mine';
  const offset = +(url.searchParams.get('offset') || 0);
  const limit = +(url.searchParams.get('limit') || 50);
  const q = (url.searchParams.get('q') || '').toLowerCase();
  const mapped = url.searchParams.get('mapped') || 'all';
  let rows = tab === 'arena' ? arena : models;
  if (tab !== 'arena' && mapped === 'mapped') rows = rows.filter((m) => m.arena != null);
  if (tab !== 'arena' && mapped === 'unmapped') rows = rows.filter((m) => m.arena == null);
  if (q) {
    rows = tab === 'arena'
      ? rows.filter((e) => [e.modelDisplay, e.key].some((v) => String(v ?? '').toLowerCase().includes(q)))
      : rows.filter((m) => [m.modelName, m.modelId, m.providerName].some((v) => String(v ?? '').toLowerCase().includes(q)));
  }
  const items = rows.slice(offset, offset + limit);
  return {
    refreshing: false,
    sources: [{ id: 'arena', name: 'LMArena', sourceUrl: 'https://example.com', fetchedAt: null, upstreamDate: '', lastError: '', lastErrorAt: null }],
    tab,
    page: { offset, limit, total: rows.length, hasMore: offset + items.length < rows.length },
    counts: counts || {
      mine: models.length,
      mapped: models.filter((m) => m.arena != null).length,
      unmapped: models.filter((m) => m.arena == null).length,
      arena: arena.length,
    },
    models: tab === 'mine' ? items : [],
    arena: tab === 'arena' ? items : [],
  };
};

const lbCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/leaderboard'));
const param = (url, name) => new URL(url, 'http://x').searchParams.get(name);
const hasParam = (url, name) => new URL(url, 'http://x').searchParams.has(name);

beforeEach(async () => {
  await flushPagedCache();
  setLeaderboardView({ tab: 'mine', q: '', mapped: 'all' });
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

test('L8 the view holder restores the last tab, q, and mapped', async () => {
  assert.deepEqual(leaderboardView(), { tab: 'mine', q: '', mapped: 'all' });
  setLeaderboardView({ tab: 'all', q: 'gpt', mapped: 'unmapped' });
  // Simulated leave and return: the holder is module state, so a second
  // read — as a remounted page would do — sees the same values.
  assert.deepEqual(leaderboardView(), { tab: 'all', q: 'gpt', mapped: 'unmapped' });
  setLeaderboardView({ q: 'claude' });
  assert.deepEqual(leaderboardView(), { tab: 'all', q: 'claude', mapped: 'unmapped' });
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
