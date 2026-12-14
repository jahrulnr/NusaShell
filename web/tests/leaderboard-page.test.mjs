// The Leaderboard page's paged contract: one layout per width, a
// windowed row set, Unmapped collapsed until asked, a debounced search
// that is the server's q, tab/q/mapped restored on return, grouping
// memoized on the loaded rows, later-page errors that keep the rows,
// and the first-run/empty/ambiguous states. Nothing here is a live
// server — every response comes from the stub below.
import { calls, mockApi, sleep } from './env.mjs';
import { Ev, doc, installDOM } from './dom.mjs';
import { fixtureRows, flushPagedCache, mountedRowCount } from './growth.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import * as chat from '../lib/chat.js';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { LeaderboardView, groupRowsStats } = await import('../components/leaderboard.js');
const lb = await import('../lib/leaderboard.js');

const AT = '2026-12-13T12:33:13+07:00';
const SOURCES = [{
  id: 'arena', name: 'LMArena', sourceUrl: 'https://example.com/arena',
  fetchedAt: AT, upstreamDate: '', lastError: '', lastErrorAt: null,
}];

const arenaMatch = (i) => ({ rating: 1000 + (i % 700), display: `Model ${i}`, ratingLower: 990, ratingUpper: 1010, voteCount: 100 + i });
const model = (i, over = {}) => ({
  providerId: `p${i % 3}`, providerName: `Prov ${i % 3}`, modelId: `model-${i}`, modelName: `Model ${i}`,
  effort: 'default', tier: 'mid', reason: 'arena', source: 'arena', score: 1000 + (i % 700),
  matchedDisplay: `Model ${i}`, arena: arenaMatch(i), candidates: [], ...over,
});
const unmapped = (i, over = {}) => model(i, {
  reason: 'unmatched', source: null, score: null, matchedDisplay: null, arena: null, candidates: [], ...over,
});
const ambiguous = (i) => unmapped(i, {
  reason: 'ambiguous_match',
  candidates: [
    { source: 'arena', modelDisplay: `Cand A ${i} (High)`, key: 'cand', score: 1500, effort: 'high', submitted: '2026-11-20', ratingLower: 1480, ratingUpper: 1520, voteCount: 412, ambiguous: true },
    { source: 'arena', modelDisplay: `Cand B ${i} (High)`, key: 'cand', score: 1480, effort: 'high', submitted: '2026-11-19', ratingLower: 1460, ratingUpper: 1500, voteCount: 388, ambiguous: true },
  ],
});
const arenaRow = (i, over = {}) => ({
  source: 'arena', modelDisplay: `Arena Model ${i}`, key: `key ${i}`, score: 1600 - i,
  effort: '', submitted: '2026-11-22', ratingLower: 1590, ratingUpper: 1610, voteCount: 500 + i, ...over,
});

const countsFor = (models, arena) => ({
  mine: models.length,
  mapped: models.filter((m) => m.arena != null).length,
  unmapped: models.filter((m) => m.arena == null).length,
  arena: arena.length,
});

// serveLeaderboard answers GET /api/leaderboard the way the server does:
// tab picks the row set, q narrows it on the contract's fields, mapped
// splits mine on the Arena match, offset/limit page it, and the inactive
// tab's array is empty.
const serveLeaderboard = ({ models = [], arena = [], sources = SOURCES, refreshing = false } = {}) => (call) => {
  const url = new URL(call.url, 'http://local');
  const tab = url.searchParams.get('tab') || 'mine';
  const q = (url.searchParams.get('q') || '').toLowerCase();
  const mapped = url.searchParams.get('mapped') || 'all';
  const offset = +(url.searchParams.get('offset') || 0);
  const limit = +(url.searchParams.get('limit') || 100);
  let ms = models.filter((m) => !q || [m.modelName, m.modelId, m.providerName].some((f) => String(f || '').toLowerCase().includes(q)));
  if (mapped === 'mapped') ms = ms.filter((m) => m.arena != null);
  if (mapped === 'unmapped') ms = ms.filter((m) => m.arena == null);
  const es = arena.filter((e) => !q || (e.modelDisplay || '').toLowerCase().includes(q) || (e.key || '').toLowerCase().includes(q));
  const rows = tab === 'arena' ? es : ms;
  const items = rows.slice(offset, offset + limit);
  return {
    refreshing, sources, tab,
    page: { offset, limit, total: rows.length, hasMore: offset + items.length < rows.length },
    counts: countsFor(models, arena),
    models: tab === 'mine' ? items : [],
    arena: tab === 'arena' ? items : [],
  };
};

const lbCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/leaderboard?'));
const param = (url, name) => new URL(url, 'http://x').searchParams.get(name);
const until = async (ok, message, ms = 2000) => {
  const end = Date.now() + ms;
  for (;;) {
    const v = ok();
    if (v) return v;
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const button = (root, text) => [...root.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const denseRows = (host) => [...host.querySelectorAll('.lb-dense [data-windowed-row]')];
const cardRows = (host) => [...host.querySelectorAll('.lb-cards [data-windowed-row]')];
const searchBox = (host) => host.querySelector('input');
const type = async (host, value) => {
  const input = searchBox(host);
  input.value = value;
  input.dispatchEvent(new Ev('input', { bubbles: true }));
};
const scrollToEnd = async () => {
  const list = doc.querySelector('.windowed-list');
  list.scrollTop = 0;
  list.dispatchEvent(new Ev('scroll'));
  await sleep(20);
  list.scrollTop = 1e7;
  list.dispatchEvent(new Ev('scroll'));
  await sleep(60);
};
const scrollToTop = async () => {
  const list = doc.querySelector('.windowed-list');
  list.scrollTop = 0;
  list.dispatchEvent(new Ev('scroll'));
  await sleep(20);
};

// setWide swaps the width hook's answer before a mount; useWide reads
// matchMedia once per component instance.
const setWide = (on) => { globalThis.matchMedia = () => ({ matches: on }); };

let host;
const mount = async (serve, tab = '') => {
  mockApi({
    'GET /api/leaderboard': serve,
    'POST /api/leaderboard/refresh': { joined: false, refreshing: true },
  });
  chat.navigate('#/leaderboard' + tab);
  await sleep(10);
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${LeaderboardView} />`, host);
  return host;
};

chat.start();

beforeEach(async () => {
  await flushPagedCache();
  lb.setLeaderboardView({ tab: 'mine', q: '', mapped: 'all' });
  setWide(true);
  doc.body.textContent = '';
});

// ---------- C1–C2: one layout, bounded window ----------

test('C1 at 390px the cards render alone; at 1280px the dense grid renders alone', async () => {
  const serve = serveLeaderboard({ arena: fixtureRows(6, (i) => arenaRow(i)) });
  setWide(false);
  let h = await mount(serve, '/all');
  await until(() => cardRows(h).length === 6, 'the card rows never rendered at 390px');
  assert.equal(denseRows(h).length, 0, 'the dense layout rendered at 390px');
  assert.equal(h.querySelectorAll('.lb-dense').length, 0, 'a dense container mounted at 390px');
  render(null, h);
  h = null;

  setWide(true);
  h = await mount(serve, '/all');
  await until(() => denseRows(h).length === 6, 'the dense rows never rendered at 1280px');
  assert.equal(cardRows(h).length, 0, 'the card layout rendered at 1280px');
  assert.equal(h.querySelectorAll('.lb-cards').length, 0, 'a card container mounted at 1280px');
  // The sum for the active width equals the row count; the other is 0.
  assert.equal(denseRows(h).length + cardRows(h).length, 6);
});

test('C2 a 5,000-row mapped collection mounts a bounded window at the top and the end', async () => {
  const models = fixtureRows(5000, (i) => model(i));
  await mount(serveLeaderboard({ models }));
  await until(() => mountedRowCount(doc) > 0, 'the first page did not render');
  assert.ok(mountedRowCount(doc) <= 40, `mounted ${mountedRowCount(doc)} rows at the top`);

  // Walk five more pages so the window has real scroll extent, then jump
  // to the end: the mount must stay bounded.
  for (let p = 0; p < 5; p++) {
    const btn = await until(() => button(host, 'Show more'), 'Show more missing');
    btn.click();
    await until(() => lbCalls().some((c) => param(c.url, 'offset') === String((p + 1) * 100)), `offset ${(p + 1) * 100} was not asked for`);
    await sleep(30);
  }
  await scrollToEnd();
  assert.ok(mountedRowCount(doc) <= 40, `mounted ${mountedRowCount(doc)} rows at the end`);
  await scrollToTop();
});

// ---------- C3–C4: Unmapped is collapsed and lazy ----------

test('C3 Unmapped is collapsed by default: no unmapped request, header shows the count', async () => {
  const models = [
    ...fixtureRows(4, (i) => model(i)),
    unmapped(10), unmapped(11), ambiguous(12),
  ];
  await mount(serveLeaderboard({ models }));
  await until(() => host.textContent.includes('Unmapped · 3'), 'the unmapped header never rendered');
  assert.ok(!lbCalls().some((c) => param(c.url, 'mapped') === 'unmapped'), 'an unmapped request fired before expanding');
  assert.ok(!host.textContent.includes('model-10'), 'an unmapped row rendered while collapsed');
  assert.ok(button(host, 'Show unmapped'), 'the expand button is missing');
});

test('C4 the first expand sends exactly one request: mapped=unmapped at offset 0', async () => {
  const models = [...fixtureRows(4, (i) => model(i)), unmapped(10), unmapped(11)];
  await mount(serveLeaderboard({ models }));
  await until(() => host.textContent.includes('Unmapped · 2'), 'the unmapped header never rendered');
  const before = lbCalls().length;
  button(host, 'Show unmapped').click();
  await until(() => lbCalls().length > before, 'the expand never fetched');
  await sleep(50);
  const unmappedCalls = lbCalls().filter((c) => param(c.url, 'mapped') === 'unmapped');
  assert.equal(unmappedCalls.length, 1, `expected one unmapped request, saw ${unmappedCalls.length}`);
  const c = unmappedCalls[0];
  assert.equal(param(c.url, 'tab'), 'mine');
  assert.equal(param(c.url, 'offset'), '0');
  assert.equal(param(c.url, 'limit'), '100');
  assert.ok(!param(c.url, 'q'), 'the unmapped request carried a q');
  await until(() => host.textContent.includes('model-10'), 'the unmapped rows never rendered');
});

// ---------- C5–C6: search and the way back ----------

test('C5 a burst of keystrokes inside 250ms sends one request carrying the last q', async () => {
  const models = fixtureRows(60, (i) => model(i));
  await mount(serveLeaderboard({ models }));
  await until(() => mountedRowCount(doc) > 0, 'the first page did not render');
  const qReads = () => lbCalls().filter((c) => param(c.url, 'q'));
  for (const v of ['mod', 'mode', 'model', 'model-', 'model-1']) {
    await type(host, v);
    await sleep(30);
  }
  await until(() => qReads().length === 1, 'the debounce did not collapse the burst');
  assert.equal(param(qReads()[0].url, 'q'), 'model-1', 'the read did not carry the last value');
  await sleep(300);
  assert.equal(qReads().length, 1, 'a second read fired after the burst settled');
});

test('C6 switching to LMArena and back keeps q, restores the rows, and refreshes only the head', async () => {
  const models = fixtureRows(120, (i) => model(i));
  const arena = fixtureRows(8, (i) => arenaRow(i));
  await mount(serveLeaderboard({ models, arena }));
  await until(() => mountedRowCount(doc) > 0, 'the mine page did not render');
  // 'model' matches both tabs' fields, so the shared q filters neither out.
  await type(host, 'model');
  await until(() => lbCalls().some((c) => param(c.url, 'q') === 'model'), 'the query never read');
  await sleep(50);

  const mineQCalls = () => lbCalls().filter((c) => param(c.url, 'tab') === 'mine' && param(c.url, 'q') === 'model');
  const mineBefore = mineQCalls().length;
  assert.equal(mineBefore, 1, 'the filtered first page was not the only mine read');

  chat.navigate('#/leaderboard/all');
  await until(() => lbCalls().some((c) => param(c.url, 'tab') === 'arena'), 'the arena tab never read');
  await until(() => host.textContent.includes('Arena Model'), 'the arena rows never rendered');

  chat.navigate('#/leaderboard/mine');
  // The cached rows and the query are back at once; the only new mine
  // read is the head refresh — one offset-0 request, nothing more.
  await until(() => mineQCalls().length === mineBefore + 1, 'the return did not refresh the head exactly once');
  assert.equal(param(mineQCalls().at(-1).url, 'offset'), '0', 'the return read more than the head');
  assert.equal(param(mineQCalls().at(-1).url, 'mapped'), 'mapped', 'the return lost the mapped filter');
  assert.equal(searchBox(host).getAttribute('value'), 'model', 'the search box lost the query');
  await until(() => host.textContent.includes('Model 1'), 'the restored rows never rendered');
});

// ---------- C7: grouping is memoized on the loaded rows ----------

test('C7 grouping runs once per loaded-rows identity: opening a row and a parent error do not regroup', async () => {
  const models = [
    ...fixtureRows(4, (i) => model(i)),
    ambiguous(10), unmapped(11),
  ];
  mockApi({
    'GET /api/leaderboard': serveLeaderboard({ models }),
    'POST /api/leaderboard/refresh': [500, { code: 'internal', detail: 'refresh broke' }],
  });
  chat.navigate('#/leaderboard');
  await sleep(10);
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${LeaderboardView} />`, host);

  await until(() => host.textContent.includes('Unmapped · 2'), 'the page never rendered');
  button(host, 'Show unmapped').click();
  await until(() => host.textContent.includes('model-10'), 'the unmapped rows never rendered');

  const callsBefore = groupRowsStats.calls;
  assert.ok(callsBefore > 0, 'grouping never ran for the loaded rows');

  // Opening one row — the candidates toggle — must not regroup.
  button(host, '2 candidates').click();
  await until(() => host.textContent.includes('Cand A 10'), 'the candidates never opened');
  await sleep(50);
  assert.equal(groupRowsStats.calls, callsBefore, 'opening a row regrouped the loaded rows');

  // A parent-level state change (the refresh action error) keeps the
  // rows' identity, so grouping must not run again either.
  const refreshBtn = [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Refresh leaderboard');
  refreshBtn.click();
  await until(() => host.textContent.includes('refresh broke'), 'the action error never rendered');
  await sleep(50);
  assert.equal(groupRowsStats.calls, callsBefore, 'an unrelated state change regrouped the loaded rows');
});

// ---------- C8–C11: paging tail and states ----------

test('C8 a later-page error keeps the loaded rows and Retry asks the same offset again', async () => {
  const models = fixtureRows(250, (i) => model(i));
  const serve = serveLeaderboard({ models });
  let failNext = true;
  mockApi({
    'GET /api/leaderboard': (call) => {
      const offset = +(new URL(call.url, 'http://x').searchParams.get('offset') || 0);
      if (offset === 100 && failNext) return [500, { code: 'internal', detail: 'page two broke' }];
      return serve(call);
    },
    'POST /api/leaderboard/refresh': { joined: false, refreshing: true },
  });
  chat.navigate('#/leaderboard');
  await sleep(10);
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${LeaderboardView} />`, host);

  await until(() => mountedRowCount(doc) > 0, 'the first page did not render');
  button(host, 'Show more').click();
  await until(() => host.textContent.includes('Could not load more rows'), 'the later-page error did not render');
  assert.ok(host.textContent.includes('page two broke'), 'the server sentence was not shown');
  assert.ok(mountedRowCount(doc) > 0, 'the loaded rows were dropped by the error');
  assert.ok(host.textContent.includes('Model 0'), 'a loaded row vanished');

  failNext = false;
  button(host, 'Retry').click();
  await until(() => lbCalls().filter((c) => param(c.url, 'offset') === '100').length === 2, 'Retry did not read the same offset again');
});

test('C9 an empty configured-models response shows "No configured models"', async () => {
  await mount(serveLeaderboard({ models: [] }));
  await until(() => host.textContent.includes('No configured models.'), 'the empty state never rendered');
  assert.equal(mountedRowCount(doc), 0, 'rows rendered for an empty catalog');
});

test('C10 a never-fetched page shows the first-run state, not an empty list', async () => {
  const never = SOURCES.map((s) => ({ ...s, fetchedAt: null }));
  await mount(serveLeaderboard({ models: [], arena: [], sources: never }));
  await until(() => host.textContent.includes('Run first fetch'), 'the first-run state never rendered');
  assert.ok(!host.textContent.includes('No configured models.'), 'the empty state showed instead of first-run');
  assert.equal(mountedRowCount(doc), 0, 'rows rendered before the first fetch');
  assert.ok(button(host, 'Run first fetch'), 'the fetch CTA is missing');
});

test('C11 an ambiguous row shows its candidates', async () => {
  const models = [model(0), ambiguous(10)];
  await mount(serveLeaderboard({ models }));
  await until(() => host.textContent.includes('Unmapped · 1'), 'the unmapped header never rendered');
  button(host, 'Show unmapped').click();
  await until(() => host.textContent.includes('model-10'), 'the ambiguous row never rendered');
  assert.ok(!host.textContent.includes('Cand A 10'), 'a candidate rendered before expanding');
  const toggle = button(host, '2 candidates');
  assert.ok(toggle, 'the candidates toggle is missing');
  toggle.click();
  await until(() => host.textContent.includes('Cand A 10'), 'the candidates never opened');
  assert.ok(host.textContent.includes('Cand B 10'), 'the second candidate is missing');
  assert.ok(host.textContent.includes('High · 1480 · Published 2026-11-19'), 'the candidate detail is missing');
});
