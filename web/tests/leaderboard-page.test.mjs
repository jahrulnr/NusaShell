// The Leaderboard page's paged contract: one layout per width, a
// windowed row set, the unrated section collapsed until asked, a
// debounced search that is the server's q, tab/q/mapped restored on
// return, and the first-run/empty/ambiguous states. Nothing here is a
// live server — every response comes from the stub below.
import { calls, mockApi, sleep } from './env.mjs';
import { Ev, doc, installDOM } from './dom.mjs';
import { fixtureRows, flushPagedCache, mountedRowCount } from './growth.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import * as chat from '../lib/chat.js';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { LeaderboardView } = await import('../components/leaderboard.js');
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
// splits mine on the Arena match, tier filters mine rows on the verdict
// tier (ANDed with q and mapped), sort orders arena rows by score —
// 'rating' descending, 'rating-asc' ascending, anything else keeps the
// snapshot order — offset/limit page it, and the inactive tab's array is
// empty. arena may be a function for a mutable snapshot and stamp (a
// value or () => value) becomes sources[0].fetchedAt, so a test can land
// a new snapshot mid-scroll.
const serveLeaderboard = ({ models = [], arena = [], sources = SOURCES, refreshing = false, stamp = null } = {}) => {
  const arenaRows = typeof arena === 'function' ? arena : () => arena;
  const stampOf = typeof stamp === 'function' ? stamp : () => stamp;
  return (call) => {
    const url = new URL(call.url, 'http://local');
    const tab = url.searchParams.get('tab') || 'mine';
    const q = (url.searchParams.get('q') || '').toLowerCase();
    const mapped = url.searchParams.get('mapped') || 'all';
    const tier = url.searchParams.get('tier') || '';
    const sort = url.searchParams.get('sort') || '';
    const offset = +(url.searchParams.get('offset') || 0);
    const limit = +(url.searchParams.get('limit') || 100);
    let ms = models.filter((m) => !q || [m.modelName, m.modelId, m.providerName].some((f) => String(f || '').toLowerCase().includes(q)));
    if (mapped === 'mapped') ms = ms.filter((m) => m.arena != null);
    if (mapped === 'unmapped') ms = ms.filter((m) => m.arena == null);
    if (tier) ms = ms.filter((m) => (m.tier || 'unknown') === tier);
    let es = arenaRows().filter((e) => !q || (e.modelDisplay || '').toLowerCase().includes(q) || (e.key || '').toLowerCase().includes(q));
    if (sort === 'rating' || sort === 'rating-asc') {
      const sign = sort === 'rating' ? -1 : 1;
      es = [...es].sort((a, b) => sign * ((a.score || 0) - (b.score || 0)));
    }
    const rows = tab === 'arena' ? es : ms;
    const items = rows.slice(offset, offset + limit);
    return {
      refreshing,
      sources: stamp == null ? sources : sources.map((s) => ({ ...s, fetchedAt: stampOf() })),
      tab,
      page: { offset, limit, total: rows.length, hasMore: offset + items.length < rows.length },
      counts: countsFor(models, arenaRows()),
      models: tab === 'mine' ? items : [],
      arena: tab === 'arena' ? items : [],
    };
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
// unratedToggle finds the unrated section's expand/collapse button by
// its aria-label — its text is only Show or Hide.
const unratedToggle = (host) => [...host.querySelectorAll('button')]
  .find((b) => (b.getAttribute('aria-label') || '').includes('models without an LMArena rating'));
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
  lb.setLeaderboardView({ tab: 'mine', q: '', mapped: 'all', tier: '', sort: '' });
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

test('C2b a tier-filtered 5,000-row Mine collection stays bounded and keeps tier on paging', async () => {
  const models = fixtureRows(5000, (i) => model(i, { tier: i % 2 ? 'mid' : 'frontier' }));
  await mount(serveLeaderboard({ models }));
  await until(() => mountedRowCount(doc) > 0, 'the first page did not render');

  const chip = (label) => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === label && b.getAttribute('aria-pressed') !== null);
  chip('Mid').click();
  await until(() => lbCalls().some((c) => param(c.url, 'tier') === 'mid' && param(c.url, 'mapped') === null),
    'the tier-filtered read never fired');
  await until(() => mountedRowCount(doc) > 0, 'the tiered page did not render');
  assert.ok(mountedRowCount(doc) <= 40, `mounted ${mountedRowCount(doc)} rows under the tier filter`);

  // Paging under the filter asks the same offset with the same tier.
  const more = await until(() => button(host, 'Show more'), 'Show more missing');
  more.click();
  await until(() => lbCalls().some((c) => param(c.url, 'offset') === '100' && param(c.url, 'tier') === 'mid'),
    'the next page lost the tier');
  assert.ok(mountedRowCount(doc) <= 40, `mounted ${mountedRowCount(doc)} rows after paging`);
});

// ---------- C3–C4: Unmapped is collapsed and lazy ----------

test('C3 the unrated section is collapsed by default: no unmapped request, header shows the count', async () => {
  const models = [
    ...fixtureRows(4, (i) => model(i)),
    unmapped(10), unmapped(11), ambiguous(12),
  ];
  await mount(serveLeaderboard({ models }));
  await until(() => host.textContent.includes('No LMArena rating · 3'), 'the unrated header never rendered');
  assert.ok(!lbCalls().some((c) => param(c.url, 'mapped') === 'unmapped'), 'an unrated request fired before expanding');
  assert.ok(!host.textContent.includes('Model 10'), 'an unrated row rendered while collapsed');
  assert.ok(unratedToggle(host), 'the expand button is missing');
});

test('C4 the first expand sends exactly one request: mapped=unmapped at offset 0, no tier', async () => {
  const models = [...fixtureRows(4, (i) => model(i)), unmapped(10), unmapped(11)];
  await mount(serveLeaderboard({ models }));
  await until(() => host.textContent.includes('No LMArena rating · 2'), 'the unrated header never rendered');
  const before = lbCalls().length;
  unratedToggle(host).click();
  await until(() => lbCalls().length > before, 'the expand never fetched');
  await sleep(50);
  const unmappedCalls = lbCalls().filter((c) => param(c.url, 'mapped') === 'unmapped');
  assert.equal(unmappedCalls.length, 1, `expected one unmapped request, saw ${unmappedCalls.length}`);
  const c = unmappedCalls[0];
  assert.equal(param(c.url, 'tab'), 'mine');
  assert.equal(param(c.url, 'offset'), '0');
  assert.equal(param(c.url, 'limit'), '100');
  assert.ok(!param(c.url, 'q'), 'the unmapped request carried a q');
  assert.ok(!param(c.url, 'tier'), 'the unmapped request carried a tier');
  await until(() => host.textContent.includes('Model 10'), 'the unmapped rows never rendered');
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
  await until(() => host.textContent.includes('No LMArena rating · 1'), 'the unrated header never rendered');
  unratedToggle(host).click();
  await until(() => host.textContent.includes('Model 10'), 'the ambiguous row never rendered');
  assert.ok(!host.textContent.includes('Cand A 10'), 'a candidate rendered before expanding');
  const toggle = button(host, '2 candidates');
  assert.ok(toggle, 'the candidates toggle is missing');
  toggle.click();
  await until(() => host.textContent.includes('Cand A 10'), 'the candidates never opened');
  assert.ok(host.textContent.includes('Cand B 10'), 'the second candidate is missing');
  assert.ok(host.textContent.includes('High · 1480 · Published 2026-11-19'), 'the candidate detail is missing');
});

// ---------- C12–C13: arena sort and snapshot stamps ----------

test('C12 a 5,000-row Arena sorts globally on the server at both widths, bounded and restored', async () => {
  // Cache order puts both extrema deep: arenaRow scores run 1600 down to
  // -3399 in fixture order, then the halves rotate so position 0 holds a
  // middling row — only a server-side sort can surface them first.
  const full = fixtureRows(5000, (i) => arenaRow(i));
  const arena = [...full.slice(2500), ...full.slice(0, 2500)];
  const ratingBtn = (h) => [...h.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Rating');

  // Narrow first: the cards layout lost its own sort control, so the
  // shared toolbar button must carry the whole interaction there.
  setWide(false);
  let h = await mount(serveLeaderboard({ arena }), '/all');
  await until(() => cardRows(h).length > 0, 'the card rows never rendered at 390px');
  assert.ok(ratingBtn(h), 'the rating control is missing at 390px');
  assert.ok(!lbCalls().some((c) => param(c.url, 'sort')), 'a base arena read sent sort');
  assert.ok(cardRows(h)[0].textContent.includes('Arena Model 2500'), 'the cache order does not lead with the rotated head');

  ratingBtn(h).click();
  await until(() => lbCalls().some((c) => param(c.url, 'sort') === 'rating-asc' && param(c.url, 'offset') === '0'),
    'the low-first read never fired');
  // The global minimum sat at cache position 4999 — the server sort is
  // the only thing that can put it first.
  await until(() => cardRows(h)[0]?.textContent.includes('Arena Model 4999'), 'the lowest score did not lead');
  assert.equal(ratingBtn(h).getAttribute('aria-description'), 'Sorted by rating, lowest first');
  assert.ok(mountedRowCount(doc) <= 40, `mounted ${mountedRowCount(doc)} rows under the sort at 390px`);

  // Show more continues the same sorted snapshot at offset 100.
  const more = await until(() => button(h, 'Show more'), 'Show more missing');
  more.click();
  await until(() => lbCalls().some((c) => param(c.url, 'offset') === '100' && param(c.url, 'sort') === 'rating-asc'),
    'the next page lost the sort');
  await sleep(30);
  assert.ok(mountedRowCount(doc) <= 40, `mounted ${mountedRowCount(doc)} rows after Show more`);

  // Wide: the direction restores from the view holder, the dense header
  // carries aria-sort, and the sorted rows come back from the cache.
  render(null, h);
  setWide(true);
  h = await mount(serveLeaderboard({ arena }), '/all');
  await until(() => denseRows(h).length > 0, 'the dense rows never rendered at 1280px');
  assert.equal(ratingBtn(h)?.getAttribute('aria-description'), 'Sorted by rating, lowest first', 'the direction was not restored');
  const ratingTh = () => [...h.querySelectorAll('[role="columnheader"]')].find((x) => x.textContent.includes('Rating'));
  assert.equal(ratingTh().getAttribute('aria-sort'), 'ascending', 'aria-sort did not restore');
  await until(() => denseRows(h)[0]?.textContent.includes('Arena Model 4999'), 'the sorted rows did not restore');
  await until(() => lbCalls().some((c) => param(c.url, 'tab') === 'arena' && param(c.url, 'sort') === 'rating-asc' && param(c.url, 'offset') === '0'),
    'the return head read never carried the sort');
  assert.ok(mountedRowCount(doc) <= 40, `mounted ${mountedRowCount(doc)} rows at 1280px`);
  render(null, h);
});

test('C13 Show more discovering a new snapshot stamp restarts at offset 0, then continues on the new snapshot', async () => {
  const rows = fixtureRows(250, (i) => arenaRow(i));
  let stamp = 't1';
  await mount(serveLeaderboard({ arena: () => rows, stamp: () => stamp }), '/all');
  await until(() => denseRows(host).length > 0, 'the first page did not render');
  // Two pages under t1: offsets 0 and 100.
  button(host, 'Show more').click();
  await until(() => lbCalls().some((c) => param(c.url, 'offset') === '100'), 'the second page never fired');
  await sleep(30);

  // The snapshot lands between pages — same rows reversed, new stamp.
  // The offset-200 read discovers it, refuses its own stale slice, and
  // re-reads offset 0 as a replacement first page.
  rows.reverse();
  stamp = 't2';
  button(host, 'Show more').click();
  const offsets = () => lbCalls().map((c) => param(c.url, 'offset'));
  await until(() => offsets().join(',') === '0,100,200,0',
    `the discovery did not re-read offset 0 (saw ${offsets().join(',')})`);
  await until(() => denseRows(host)[0]?.textContent.includes('Arena Model 249'), 'the new snapshot head did not lead');
  assert.ok(mountedRowCount(doc) <= 40, `mounted ${mountedRowCount(doc)} rows after the swap`);

  // Paging continues on the NEW snapshot: the next page is offset 100
  // of t2, not a stale tail.
  button(host, 'Show more').click();
  await until(() => offsets().join(',') === '0,100,200,0,100',
    `paging did not continue at offset 100 of the new snapshot (saw ${offsets().join(',')})`);
});

// ---------- W1–W7: the My models rework ----------

const tierChips = (h) => [...h.querySelectorAll('button')].filter((b) => b.hasAttribute('aria-pressed'));

test('W1 the My models search says "Search models" and a burst sends q once after the debounce', async () => {
  const models = fixtureRows(60, (i) => model(i));
  await mount(serveLeaderboard({ models }));
  await until(() => mountedRowCount(doc) > 0, 'the first page did not render');
  const input = searchBox(host);
  assert.equal(input.getAttribute('placeholder'), 'Search models');
  assert.equal(input.getAttribute('aria-label'), 'Search models');
  // A query no earlier test used: zombie components from prior mounts
  // can hold their own q, so only this value proves the debounce fired.
  const qReads = () => lbCalls().filter((c) => param(c.url, 'q') === 'wone');
  for (const v of ['wo', 'won', 'wone']) {
    await type(host, v);
    await sleep(30);
  }
  await until(() => qReads().length === 1, 'the debounce did not collapse the burst');
  await sleep(300);
  assert.equal(qReads().length, 1, 'a second read fired after the burst settled');
});

test('W2 four tier chips; Mid reads one tiered list and hides the unrated section; All restores it', async () => {
  const models = [...fixtureRows(4, (i) => model(i)), unmapped(10), unmapped(11)];
  await mount(serveLeaderboard({ models }));
  await until(() => host.textContent.includes('No LMArena rating · 2'), 'the unrated header never rendered');
  unratedToggle(host).click();
  await until(() => host.textContent.includes('Model 10'), 'the unrated rows never rendered');

  const chips = tierChips(host);
  assert.deepEqual(chips.map((b) => b.textContent.trim()), ['All', 'Frontier', 'Mid', 'Small']);
  const pressed = () => chips.filter((b) => b.getAttribute('aria-pressed') === 'true').map((b) => b.textContent.trim());
  assert.deepEqual(pressed(), ['All'], 'All is not pressed initially');

  // Mid is a single read — tier=mid, no mapped — and the unrated
  // section, though remembered open, renders nothing and fetches nothing.
  button(host, 'Mid').click();
  await until(() => lbCalls().some((c) => param(c.url, 'tier') === 'mid' && param(c.url, 'mapped') === null),
    'the tier-filtered read never fired');
  await until(() => !host.textContent.includes('No LMArena rating'), 'the unrated section stayed under a tier');
  await sleep(50);
  assert.equal(lbCalls().filter((c) => param(c.url, 'mapped') === 'unmapped').length, 1,
    'the unrated collection fetched under a tier');
  assert.deepEqual(pressed(), ['Mid'], 'Mid is not the only pressed chip');

  // All clears the tier: the rated-only read returns, and the
  // remembered-open unrated section comes back with its own refresh.
  const before = lbCalls().length;
  button(host, 'All').click();
  await until(() => lbCalls().length > before, 'clearing the tier never re-read');
  const fresh = lbCalls().slice(before);
  assert.ok(fresh.some((c) => param(c.url, 'mapped') === 'mapped' && !param(c.url, 'tier')),
    'the mapped section kept the tier after All');
  await until(() => host.textContent.includes('No LMArena rating · 2'), 'the unrated section did not come back');
  await until(() => host.textContent.includes('Model 10'), 'the unrated rows did not come back');
  assert.deepEqual(pressed(), ['All']);
});

test('W3 a row shows mark, name, provider, rating, and tier — no group header, no bare rank, no basis on a rated row', async () => {
  const models = fixtureRows(6, (i) => model(i));
  await mount(serveLeaderboard({ models }));
  await until(() => mountedRowCount(doc) === 6, 'the rows never rendered');
  const row = host.querySelector('[data-windowed-row]');
  assert.ok(row.textContent.includes('Model 0'), 'the model name is missing');
  assert.ok(row.textContent.includes('by Prov 0'), 'the provider line is missing');
  assert.ok(row.textContent.includes(String(Math.round(1000))), 'the rating is missing');
  assert.ok(row.textContent.includes('Mid'), 'the tier badge is missing');
  assert.ok(!row.textContent.includes('LMArena ·'), 'a rated row grew a basis line');
  // No group headers: nothing renders the old "provider · model" header.
  assert.ok(!host.textContent.includes('Prov 0 · model-0'), 'a group header rendered');
  // No element's whole text is a bare number followed by a period.
  for (const el of host.querySelectorAll('*')) {
    assert.ok(!/^\d+\.$/.test(el.textContent.trim()), `bare rank text in <${el.tagName.toLowerCase()}>`);
  }
});

test('W4 an override row shows the override marker', async () => {
  const models = [model(0, { reason: 'override', tier: 'frontier' })];
  await mount(serveLeaderboard({ models }));
  await until(() => host.textContent.includes('override'), 'the override marker never rendered');
  assert.ok(host.textContent.includes('Owner override'), 'the override basis is missing');
});

test('W5 a 5,000-row Mine collection mounts at most 40 rows', async () => {
  const models = fixtureRows(5000, (i) => model(i));
  await mount(serveLeaderboard({ models }));
  await until(() => mountedRowCount(doc) > 0, 'the first page did not render');
  assert.ok(mountedRowCount(doc) <= 40, `mounted ${mountedRowCount(doc)} rows`);
});

test('W6 My models renders one row layout at wide and narrow — no dense/card pair', async () => {
  const models = fixtureRows(6, (i) => model(i));
  for (const wide of [true, false]) {
    setWide(wide);
    const h = await mount(serveLeaderboard({ models }));
    await until(() => mountedRowCount(doc) === 6, `the rows never rendered at ${wide ? 'wide' : 'narrow'}`);
    assert.equal(h.querySelectorAll('.lb-dense').length, 0, 'a dense container mounted on My models');
    assert.equal(h.querySelectorAll('.lb-cards').length, 0, 'a card container mounted on My models');
    render(null, h);
  }
});

test('W7 the mark is the logo for a known provider and a letter tile otherwise', async () => {
  const models = [
    model(0, { providerId: 'openai', providerName: 'OpenAI' }),
    model(1, { providerId: 'px', providerName: 'Prov 9' }),
  ];
  await mount(serveLeaderboard({ models }));
  await until(() => mountedRowCount(doc) === 2, 'the rows never rendered');
  const rows = [...host.querySelectorAll('[data-windowed-row]')];
  const markOf = (row) => row.querySelector('[aria-hidden="true"]');
  assert.ok(markOf(rows[0]).querySelector('svg'), 'the logo provider did not render its icon');
  const letter = markOf(rows[1]);
  assert.ok(!letter.querySelector('svg'), 'the unknown provider rendered an icon');
  assert.equal(letter.textContent.trim(), 'P', 'the letter tile does not show the initial');
});
