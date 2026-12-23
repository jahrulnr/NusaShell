// Leaderboard page: the helpers' rules and what the owner actually sees —
// the never-fetched CTA, the one fetch-failure warning, the flat effort
// rows, the unrated section with its ambiguous candidates, and the single
// LMArena table's search, rating sort, and ambiguous badges. LMArena is
// the only benchmark source.
import { mockApi, calls, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
import { flushPagedCache } from './growth.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import * as chat from '../lib/chat.js';

// fmtStamp renders in the machine's zone; the fixtures below are +07:00, so
// the file pins the zone — the stamps the tests assert hold on any runner.
process.env.TZ = 'Asia/Jakarta';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { LeaderboardView } = await import('../components/leaderboard.js');
const lb = await import('../lib/leaderboard.js');

const AT = '2026-12-13T12:33:13+07:00';
const source = (id, name, url, patch = {}) => ({
  id, name, sourceUrl: url, fetchedAt: AT, upstreamDate: '', lastError: '', lastErrorAt: null, ...patch,
});
const ARENA_URL = 'https://huggingface.co/datasets/lmarena-ai/leaderboard-dataset';
const SOURCES = [
  source('arena', 'LMArena', ARENA_URL, { upstreamDate: '2026-11-22' }),
];

const arenaMatch = (rating, display, lo, hi, votes) => ({ rating, display, ratingLower: lo, ratingUpper: hi, voteCount: votes });

const MODELS = [
  // Anthropic claude-opus-5.5 — three effort rows, all judged on Arena.
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'Claude Opus 5.5', modelName: 'Claude Opus 5.5', effort: 'default',
    tier: 'frontier', reason: 'arena', source: 'arena', score: 1300, matchedDisplay: 'Claude Opus 5.5',
    arena: arenaMatch(1300, 'Claude Opus 5.5', 1290, 1310, 2311), candidates: [] },
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'Claude Opus 5.5', modelName: 'Claude Opus 5.5', effort: 'high',
    tier: 'frontier', reason: 'arena', source: 'arena', score: 1514, matchedDisplay: 'Claude Opus 5.5 (High)',
    arena: arenaMatch(1514, 'Claude Opus 5.5 (High)', 1498, 1530, 2311), candidates: [] },
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'Claude Opus 5.5', modelName: 'Claude Opus 5.5', effort: 'max',
    tier: 'mid', reason: 'arena', source: 'arena', score: 1600, matchedDisplay: 'Claude Opus 5.5 (Max)',
    arena: arenaMatch(1600, 'Claude Opus 5.5 (Max)', 1580, 1620, 987), candidates: [] },
  // Google gemini — an owner override that still carries its Arena match.
  { providerId: 'p2', providerName: 'Google', modelId: 'Gemini 2.5 Pro', modelName: 'Gemini 2.5 Pro', effort: 'default',
    tier: 'mid', reason: 'override', source: 'arena', score: 1420, matchedDisplay: 'Gemini 2.5 Pro',
    arena: arenaMatch(1420, 'Gemini 2.5 Pro', 1400, 1440, 512), candidates: [] },
  // Anthropic claude-twin — an ambiguous Arena match the owner must pin.
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'claude-twin', modelName: '', effort: 'high',
    tier: 'unknown', reason: 'ambiguous_match', source: 'arena', score: null, matchedDisplay: null, arena: null,
    candidates: [
      { source: 'arena', modelDisplay: 'Twin Model (High)', key: 'twin', score: 1500, effort: 'high', submitted: '2026-11-20', ratingLower: 1480, ratingUpper: 1520, voteCount: 412, ambiguous: true },
      { source: 'arena', modelDisplay: 'Twin Model Plus (High)', key: 'twin', score: 1480, effort: 'high', submitted: '2026-11-19', ratingLower: 1460, ratingUpper: 1500, voteCount: 388, ambiguous: true },
    ] },
  // Other unknown-model — two unmapped rows under one header.
  { providerId: 'p3', providerName: 'Other', modelId: 'unknown-model', modelName: '', effort: 'default',
    tier: 'unknown', reason: 'unmatched', source: null, score: null, matchedDisplay: null, arena: null, candidates: [] },
  { providerId: 'p3', providerName: 'Other', modelId: 'unknown-model', modelName: '', effort: 'high',
    tier: 'unknown', reason: 'alias_not_found', source: null, score: null, matchedDisplay: null, arena: null, candidates: [] },
];

const ARENA = [
  { source: 'arena', modelDisplay: 'Claude Opus 5.5', key: '5 5 claude opus', score: 1300, effort: '', submitted: '2026-11-22', ratingLower: 1290, ratingUpper: 1310, voteCount: 2311 },
  { source: 'arena', modelDisplay: 'Claude Opus 5.5 (High)', key: '5 5 claude opus', score: 1514, effort: 'high', submitted: '2026-11-22', ratingLower: 1498, ratingUpper: 1530, voteCount: 2311 },
  { source: 'arena', modelDisplay: 'Claude Opus 5.5 (Max)', key: '5 5 claude opus', score: 1600, effort: 'max', submitted: '2026-11-22', ratingLower: 1580, ratingUpper: 1620, voteCount: 987 },
  { source: 'arena', modelDisplay: 'Twin Model (High)', key: 'twin', score: 1500, effort: 'high', submitted: '2026-11-20', ratingLower: 1480, ratingUpper: 1520, voteCount: 412, ambiguous: true },
  { source: 'arena', modelDisplay: 'Twin Model Plus (High)', key: 'twin', score: 1480, effort: 'high', submitted: '2026-11-19', ratingLower: 1460, ratingUpper: 1500, voteCount: 388, ambiguous: true },
  { source: 'arena', modelDisplay: 'Gemini 2.5 Pro', key: '2 5 gemini pro', score: 1420, effort: '', submitted: '2026-11-21' },
];

// countsFor is the contract's counts block: it ignores q and mapped —
// mine is every configured row, split on the Arena match; arena is every
// cache entry.
const countsFor = (models = MODELS, arena = ARENA) => ({
  mine: models.length,
  mapped: models.filter((m) => m.arena != null).length,
  unmapped: models.filter((m) => m.arena == null).length,
  arena: arena.length,
});

const modelHit = (m, q) => !q || [m.modelName, m.modelId, m.providerName].some((f) => String(f || '').toLowerCase().includes(q));
const arenaHit = (e, q) => !q || (e.modelDisplay || '').toLowerCase().includes(q) || (e.key || '').toLowerCase().includes(q);

// leaderboardMock answers GET /api/leaderboard the way the server does:
// tab picks the row set, q narrows it on the contract's fields, mapped
// splits mine on the Arena match, tier filters mine rows on the verdict
// tier (ANDed with q and mapped, never sent on arena), sort orders arena
// rows by score — 'rating' descending, 'rating-asc' ascending, anything
// else keeps the snapshot order — offset/limit page it, and the inactive
// tab's array is empty. patch.models / patch.arena replace the fixture
// sets (arena may be a function for a mutable snapshot); patch.stamp (a
// value or () => value) becomes sources[0].fetchedAt so a test can land
// a new snapshot; every other patch key lands on the response verbatim.
const leaderboardMock = (patch = {}) => {
  const { models: allModels = MODELS, arena: allArena = ARENA, stamp = null, ...rest } = patch;
  const arenaRows = typeof allArena === 'function' ? allArena : () => allArena;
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
    let models = allModels.filter((m) => modelHit(m, q));
    if (mapped === 'mapped') models = models.filter((m) => m.arena != null);
    if (mapped === 'unmapped') models = models.filter((m) => m.arena == null);
    if (tier) models = models.filter((m) => (m.tier || 'unknown') === tier);
    let arena = arenaRows().filter((e) => arenaHit(e, q));
    if (sort === 'rating' || sort === 'rating-asc') {
      const sign = sort === 'rating' ? -1 : 1;
      arena = [...arena].sort((a, b) => sign * ((a.score || 0) - (b.score || 0)));
    }
    const rows = tab === 'arena' ? arena : models;
    const items = rows.slice(offset, offset + limit);
    return {
      refreshing: false,
      sources: stamp == null ? SOURCES : SOURCES.map((s) => ({ ...s, fetchedAt: stampOf() })),
      tab,
      page: { offset, limit, total: rows.length, hasMore: offset + items.length < rows.length },
      counts: countsFor(allModels, arenaRows()),
      models: tab === 'mine' ? items : [],
      arena: tab === 'arena' ? items : [],
      ...rest,
    };
  };
};

const snapshot = (patch = {}) => leaderboardMock(patch);

const settle = async (ready, what) => {
  for (let i = 0; i < 100 && !ready(); i++) await sleep(10);
  assert.ok(ready(), what);
};
const mount = async (snap, tab = '') => {
  mockApi({
    'GET /api/leaderboard': snap,
    'POST /api/leaderboard/refresh': { joined: false, refreshing: true },
  });
  chat.navigate('#/leaderboard' + tab);
  await sleep(10);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${LeaderboardView} />`, host);
  return host;
};
const texts = (host) => host.textContent;
const button = (host, label) => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === label);
// One layout mounts at a time: the dense grid at md and up (the shim's
// matchMedia is wide), the cards below it — never both.
const dense = (host) => host.querySelector('.lb-dense');
const denseRows = (host) => [...host.querySelectorAll('.lb-dense [data-windowed-row]')];
const cardRows = (host) => [...host.querySelectorAll('.lb-cards [data-windowed-row]')];

chat.start();

beforeEach(async () => {
  // The paged LRU, the collection metas, and the view holder are
  // module-level: each test starts from an empty cache and the default
  // view, or a mount restores the previous test's rows and filters.
  await flushPagedCache();
  lb.setLeaderboardView({ tab: 'mine', q: '', mapped: 'all', tier: '', sort: '' });
});

// ---------- helpers ----------

test('basisLabel names each verdict reason from server fields only', () => {
  assert.equal(lb.basisLabel({ reason: 'override' }), 'Owner override');
  // A rated row needs no basis line — the rating and effort show in the row.
  assert.equal(lb.basisLabel({ reason: 'arena', score: 1514, effort: 'high' }), '');
  assert.equal(lb.basisLabel({ reason: 'arena', score: 1300, effort: 'default' }), '');
  assert.equal(lb.basisLabel({ reason: 'unmatched' }), 'No benchmark match');
  assert.equal(lb.basisLabel({ reason: 'not_fetched' }), 'Never fetched');
  assert.equal(lb.basisLabel({ reason: 'ambiguous_match', candidates: [{}, {}, {}] }), 'Ambiguous: 3 candidates. Check leaderboard.aliases.');
  assert.equal(lb.basisLabel({ reason: 'alias_not_found' }), 'Pinned name not in the latest fetch. Check leaderboard.aliases.');
  assert.equal(lb.basisLabel({ reason: 'something_else' }), '');
});

test('effortLabel names every wire effort value', () => {
  const cases = [
    ['', 'Default effort'], ['default', 'Default effort'], ['none', 'None'], ['minimal', 'Minimal'],
    ['low', 'Low'], ['medium', 'Medium'], ['high', 'High'], ['xhigh', 'xHigh'], ['max', 'Max'],
  ];
  for (const [value, label] of cases) assert.equal(lb.effortLabel(value), label, `effort ${JSON.stringify(value)}`);
});

test('arenaDetail renders the rating interval and votes as display text', () => {
  assert.equal(lb.arenaDetail({ ratingLower: 1498, ratingUpper: 1530, voteCount: 2311 }), '1498–1530 · 2,311 votes');
  assert.equal(lb.arenaDetail({ ratingLower: 1498, ratingUpper: 1530 }), '1498–1530');
  assert.equal(lb.arenaDetail({ voteCount: 42 }), '42 votes');
  assert.equal(lb.arenaDetail({}), '');
  assert.equal(lb.arenaDetail(null), '');
});

test('entryDetail subtitles Arena rows with effort, interval, and votes', () => {
  assert.equal(lb.entryDetail({ effort: 'high', ratingLower: 1498, ratingUpper: 1530, voteCount: 2311 }), 'High · 1498–1530 · 2,311 votes');
  assert.equal(lb.entryDetail({ effort: '', ratingLower: 1290, ratingUpper: 1310, voteCount: 2311 }), 'Default effort · 1290–1310 · 2,311 votes');
  assert.equal(lb.entryDetail({ effort: 'high' }), 'High');
  assert.equal(lb.entryDetail({}), 'Default effort');
});

test('candidateDetail tells rival rows apart by effort, rating, and publish date', () => {
  assert.equal(lb.candidateDetail({ effort: 'high', score: 1500 }), 'High · 1500');
  assert.equal(lb.candidateDetail({ effort: '', score: 1400, submitted: '2026-11-20' }), 'Default effort · 1400 · Published 2026-11-20');
});

test('fmtRating rounds the Arena rating and dashes a missing one', () => {
  assert.equal(lb.fmtRating(1450.4), '1450');
  assert.equal(lb.fmtRating(1450.5), '1451');
  assert.equal(lb.fmtRating(1300), '1300');
  assert.equal(lb.fmtRating(null), '—');
  assert.equal(lb.fmtRating(undefined), '—');
});

test('fmtStamp renders an English short date and rejects bad input', () => {
  assert.equal(lb.fmtStamp('2026-12-13T13:19:00+07:00'), 'Dec 13, 13:19');
  assert.equal(lb.fmtStamp(''), '');
  assert.equal(lb.fmtStamp('not a date'), '');
});

test('searchEntries narrows rows by display name, case-insensitive', () => {
  const rows = [{ modelDisplay: 'Claude Opus 5.5' }, { modelDisplay: 'GPT-5' }, { modelDisplay: 'Gemini 2.5 Pro' }];
  assert.equal(lb.searchEntries(rows, 'gpt').length, 1);
  assert.equal(lb.searchEntries(rows, 'GPT')[0].modelDisplay, 'GPT-5');
  assert.equal(lb.searchEntries(rows, '  ').length, 3);
  assert.equal(lb.searchEntries(rows, 'zzz').length, 0);
  assert.deepEqual(lb.searchEntries(null, 'x'), []);
});

test('neverFetched reports whether the one source has a snapshot', () => {
  const fresh = source('arena', 'LMArena', ARENA_URL);
  const never = source('arena', 'LMArena', ARENA_URL, { fetchedAt: null });
  assert.equal(lb.neverFetched(never), true);
  assert.equal(lb.neverFetched(fresh), false);
  assert.equal(lb.neverFetched(undefined), true);
});

test('pollStep stops when refreshing clears and notes after the bound', () => {
  assert.equal(lb.pollStep(false, 0), 'stop');
  assert.equal(lb.pollStep(true, 0), 'poll');
  assert.equal(lb.pollStep(true, lb.POLL_LIMIT_MS - 1), 'poll');
  assert.equal(lb.pollStep(true, lb.POLL_LIMIT_MS), 'note');
});

// ---------- rendered page ----------

test('never fetched shows the explanation and the "Run first fetch" CTA', async () => {
  const emptySources = SOURCES.map((s) => ({ ...s, fetchedAt: null, upstreamDate: '' }));
  const host = await mount(snapshot({ sources: emptySources, arena: [], models: [] }));
  try {
    await settle(() => texts(host).includes('Run first fetch'), 'first-run state never rendered');
    const text = texts(host);
    assert.ok(text.includes('LMArena'), 'the page does not name its benchmark');
    assert.ok(text.includes('no snapshot has been cached yet'), 'the cache wording is missing');
    const cta = button(host, 'Run first fetch');
    assert.ok(cta, 'the fetch CTA is missing');
    cta.click();
    await settle(() => calls.some((c) => c.method === 'POST' && c.url.startsWith('/api/leaderboard/refresh')), 'refresh POST never fired');
  } finally {
    render(null, host);
  }
});

test('a failed fetch keeps its cached rows under one warning', async () => {
  const stale = { ...SOURCES[0], lastError: 'upstream timeout', lastErrorAt: AT };
  const host = await mount(snapshot({ sources: [stale] }));
  try {
    await settle(() => texts(host).includes('last fetch failed'), 'the fetch warning never rendered');
    const text = texts(host);
    assert.ok(text.includes('LMArena: last fetch failed'), 'the warning title is missing');
    assert.ok(text.includes('Dec 13, 12:33 — upstream timeout'), 'the error line is missing');
    assert.ok(text.includes('Showing data from Dec 13, 12:33.'), 'the kept-data line is missing');
    assert.ok(!text.includes('http'), 'a URL leaked into the warning copy');
    assert.ok(text.includes('1514'), 'the cached rating is gone');
    assert.equal(text.split('last fetch failed').length - 1, 1, 'the warning rendered more than once');
  } finally {
    render(null, host);
  }
});

test('a first-fetch failure warns and still shows the first-run CTA', async () => {
  const failed = { ...SOURCES[0], fetchedAt: null, lastError: 'arena: page 2 failed: context deadline exceeded (after 3 attempts)', lastErrorAt: AT };
  const host = await mount(snapshot({ sources: [failed], arena: [], models: [] }));
  try {
    await settle(() => texts(host).includes('Run first fetch'), 'the first-run state never rendered');
    const text = texts(host);
    assert.ok(text.includes('LMArena: last fetch failed'), 'the fetch warning is missing');
    assert.ok(text.includes('context deadline exceeded'), 'the error detail is missing');
    assert.ok(!text.includes('Showing data from'), 'a stale-data line rendered with no snapshot');
    assert.ok(text.includes('no snapshot has been cached yet'), 'the CTA copy is missing');
  } finally {
    render(null, host);
  }
});

test('My models renders flat effort rows with provider, rating, tier, and basis', async () => {
  const host = await mount(snapshot());
  try {
    await settle(() => texts(host).includes('Claude Opus 5.5'), 'model rows never rendered');
    // One flat layout at every width: no dense/card pair, no group headers.
    assert.equal(host.querySelectorAll('.lb-dense').length, 0, 'a dense container rendered on My models');
    assert.equal(host.querySelectorAll('.lb-cards').length, 0, 'a card container rendered on My models');
    assert.ok(!texts(host).includes('Anthropic · claude-opus-5.5'), 'a group header rendered');
    const rows = [...host.querySelectorAll('[data-windowed-row]')];
    assert.equal(rows.length, 4, 'the mapped effort rows did not all render');
    const opus = rows.filter((r) => r.textContent.includes('Claude Opus 5.5'));
    assert.equal(opus.length, 3, 'the opus effort rows did not all render');
    // Server effort order: default, then high, then max — the default row
    // carries no effort suffix, the others append it to the name line.
    assert.ok(!opus[0].textContent.includes('· High') && !opus[0].textContent.includes('· Max'), 'the default row gained an effort suffix');
    assert.ok(opus[1].textContent.includes('· High'), 'the high row lost its effort suffix');
    assert.ok(opus[2].textContent.includes('· Max'), 'the max row lost its effort suffix');
    for (const r of opus) assert.ok(r.textContent.includes('by Anthropic'), 'the provider line is missing');
    // Provenance lines the owner reads: matched display, CI and votes.
    // A rated row carries no basis line — its rating and effort already
    // show — while the override row keeps its marker.
    const text = texts(host);
    assert.ok(text.includes('Matched as: Claude Opus 5.5 (High)'), 'the matchedDisplay line is missing');
    assert.ok(text.includes('1498–1530 · 2,311 votes'), 'the Arena CI/votes detail is missing');
    assert.ok(!text.includes('LMArena ·'), 'a rated row grew a basis line');
    assert.ok(text.includes('Owner override'), 'the override basis line is missing');
    assert.ok(text.includes('1420'), 'the override row lost its Arena rating');
    // Rows render in the server's order — never re-sorted by rating:
    // 1300, 1514, 1600, then the 1420 override last.
    const order = [...host.querySelectorAll('[data-windowed-row]')].map((r) => r.textContent);
    assert.equal(order.length, 4, 'the mapped effort rows did not all render');
    assert.ok(order[0].includes('1300') && order[1].includes('1514') && order[2].includes('1600') && order[3].includes('Gemini 2.5 Pro'),
      'the rows are not in the server order');
    // No benchmark but LMArena survives anywhere on the page.
    assert.ok(!texts(host).includes('SWE'), 'a SWE reference survived');
    // The unrated section is collapsed by default and counts effort rows.
    const page = texts(host);
    assert.ok(page.includes('No LMArena rating · 3'), 'the unrated count header is missing');
    assert.ok(!texts(host).includes('claude-twin'), 'an unrated row rendered before expanding');
    unratedToggle(host).click();
    await settle(() => texts(host).includes('claude-twin'), 'the unrated rows never loaded');
    // The footer names the one source and its upstream date.
    assert.ok(page.includes('Data:'), 'the footer attribution is missing');
    assert.ok(page.includes('(2026-11-22)'), 'the upstream date is missing');
    assert.ok(page.includes('My models') && page.includes('LMArena'), 'the tab labels are missing');
  } finally {
    render(null, host);
  }
});

test('unrated rows carry their reason and ambiguous candidates expand', async () => {
  const host = await mount(snapshot());
  try {
    await settle(() => texts(host).includes('No LMArena rating · 3'), 'the unrated section never rendered');
    unratedToggle(host).click();
    await settle(() => texts(host).includes('claude-twin'), 'the unmapped rows never rendered');
    const text = texts(host);
    assert.ok(text.includes('Ambiguous: 2 candidates. Check leaderboard.aliases.'), 'the ambiguous basis is missing');
    assert.ok(text.includes('Pinned name not in the latest fetch. Check leaderboard.aliases.'), 'the alias basis is missing');
    assert.ok(text.includes('No benchmark match'), 'the unmatched basis is missing');
    assert.ok(!text.includes('Twin Model Plus (High)'), 'a candidate rendered before expanding');
    const toggle = button(host, '2 candidates');
    assert.ok(toggle, 'the candidates toggle is missing');
    toggle.click();
    await settle(() => texts(host).includes('Twin Model Plus (High)'), 'the candidates list never opened');
    assert.ok(texts(host).includes('Twin Model (High)'), 'the first candidate is missing');
    assert.ok(texts(host).includes('High · 1480 · Published 2026-11-19'), 'the candidate detail is missing');
  } finally {
    render(null, host);
  }
});

test('LMArena lists every upstream row, searchable and sortable by rating', async () => {
  const host = await mount(snapshot(), '/all');
  try {
    await settle(() => texts(host).includes('Twin Model'), 'leaderboard rows never rendered');
    // One layout only: the dense grid mounts, the cards do not. The grid
    // element is re-queried after every collection change — a new query
    // remounts it, so a held reference goes stale.
    const grid = () => dense(host);
    assert.ok(grid(), 'the dense layout did not render');
    assert.equal(cardRows(host).length, 0, 'the card layout rendered beside the dense one');
    assert.equal(grid().querySelectorAll('[role="columnheader"]').length, 2, 'the column count changed');
    const head = grid().querySelector('[role="row"]').textContent;
    assert.ok(head.includes('Rating'), 'the rating column label is missing');
    assert.ok(!head.includes('Score'), 'a generic score label survived');
    // Every upstream row renders; ambiguous rows keep their server badge.
    assert.equal(denseRows(host).length, 6, 'not every upstream row rendered');
    assert.ok(texts(host).includes('Ambiguous'), 'the ambiguous badge is missing');
    assert.ok(grid().textContent.includes('Twin Model (High)'), 'an ambiguous row vanished');
    assert.ok(grid().textContent.includes('Twin Model Plus (High)'), 'its rival row vanished');
    assert.ok(grid().textContent.includes('Default effort · 1290–1310 · 2,311 votes'), 'the detail line is missing');
    // The speculative variant/rival expansion is retired on this tab.
    assert.ok(![...host.querySelectorAll('button')].some((b) => /candidates for|variants for/.test(b.getAttribute('aria-label') || '')), 'a speculative toggle rendered');
    // The rating control asks the server for the order: one button above
    // both layouts, no sort on the wire until it is touched, and the
    // rendered rows are exactly the order each response carried.
    const ratingBtns = () => [...host.querySelectorAll('button')].filter((b) => b.getAttribute('aria-label') === 'Rating');
    assert.equal(ratingBtns().length, 1, 'the rating control is not rendered exactly once');
    const ratingBtn = () => ratingBtns()[0];
    const ratingTh = () => [...grid().querySelectorAll('[role="columnheader"]')].find((h) => h.textContent.includes('Rating'));
    assert.equal(ratingBtn().getAttribute('aria-description'), 'Sortable', 'the untouched control does not read Sortable');
    assert.equal(ratingTh().getAttribute('aria-sort'), null, 'aria-sort rendered before an explicit sort');
    const arenaCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/leaderboard?') && c.url.includes('tab=arena'));
    const arenaSort = () => {
      const c = arenaCalls().at(-1);
      return c ? new URL(c.url, 'http://x').searchParams.get('sort') : null;
    };
    assert.ok(arenaCalls().length > 0 && arenaCalls().every((c) => !new URL(c.url, 'http://x').searchParams.has('sort')), 'a base arena read sent sort');
    // Cache order is the server's order: the fixture's first row leads —
    // 1300, not a local best-first 1600.
    const rowText = (i) => denseRows(host)[i].textContent;
    assert.ok(rowText(0).includes('1300') && rowText(0).includes('Default effort'), 'the cache order does not lead with the first served row');
    assert.ok(rowText(1).includes('1514'), 'the second served row is not second');
    // First touch: low-first. The request carries sort=rating-asc and the
    // rows come back in the server's ascending order — Gemini 1420 is
    // now second, the 1600 Max row last.
    ratingBtn().click();
    await settle(() => arenaSort() === 'rating-asc', 'the low-first read never fired');
    await settle(() => rowText(1).includes('Gemini 2.5 Pro'), 'the ascending order did not land');
    assert.ok(rowText(5).includes('1600'), 'the highest score is not last under rating-asc');
    assert.equal(ratingBtn().getAttribute('aria-description'), 'Sorted by rating, lowest first');
    assert.equal(ratingTh().getAttribute('aria-sort'), 'ascending', 'aria-sort did not follow the direction');
    // Second touch: high-first — 1600 leads again, this time from the
    // server, and the description and aria-sort follow.
    ratingBtn().click();
    await settle(() => arenaSort() === 'rating', 'the high-first read never fired');
    await settle(() => rowText(0).includes('1600'), 'the descending order did not land');
    assert.ok(rowText(1).includes('1514'), 'the second-highest score is not second');
    assert.equal(ratingBtn().getAttribute('aria-description'), 'Sorted by rating, highest first');
    assert.equal(ratingTh().getAttribute('aria-sort'), 'descending');
    // Third touch toggles back to low-first — the two explicit
    // directions only; there is no way back to cache once chosen.
    ratingBtn().click();
    await settle(() => arenaSort() === 'rating-asc', 'the direction did not toggle back');
    await settle(() => rowText(1).includes('Gemini 2.5 Pro'), 'the toggled order did not land');
    // The search box is the server's q: each settled value is a new
    // collection read, and the chosen direction rides along — sorting
    // under a query re-reads with both params, never drops the query.
    const qReads = () => arenaCalls().filter((c) => new URL(c.url, 'http://x').searchParams.get('q'));
    const input = host.querySelector('input');
    input.value = 'claude';
    input.dispatchEvent(new Ev('input', { bubbles: true }));
    await settle(() => denseRows(host).length === 3, 'the query did not narrow the rows');
    assert.equal(qReads().length, 1, 'the debounced query was not one read');
    const qUrl = new URL(qReads()[0].url, 'http://x');
    assert.equal(qUrl.searchParams.get('q'), 'claude', 'the read carried the wrong q');
    assert.equal(qUrl.searchParams.get('sort'), 'rating-asc', 'the query read lost the chosen sort');
    ratingBtn().click();
    await settle(() => arenaSort() === 'rating', 'the sorted re-read never fired');
    await settle(() => rowText(0).includes('1600'), 'the sorted query order did not land');
    assert.equal(denseRows(host).length, 3, 'sorting dropped the query');
    assert.ok(!grid().textContent.includes('Gemini 2.5 Pro'), 'a filtered-out row returned after sorting');
    input.value = 'gemini';
    input.dispatchEvent(new Ev('input', { bubbles: true }));
    await settle(() => denseRows(host).length === 1, 'the second query did not narrow the rows');
    assert.ok(grid().textContent.includes('Gemini 2.5 Pro'), 'the matching row vanished');
    assert.ok(!texts(host).includes('Twin Model'), 'a filtered-out row stayed');
    input.value = 'zzz';
    input.dispatchEvent(new Ev('input', { bubbles: true }));
    await settle(() => texts(host).includes('No models match the search.'), 'the empty state never rendered');
  } finally {
    render(null, host);
  }
});

test('a failed load shows the friendly error and retry recovers', async () => {
  mockApi({ 'GET /api/leaderboard': [500, { code: 'internal', detail: 'boom' }] });
  chat.navigate('#/leaderboard');
  await sleep(10);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${LeaderboardView} />`, host);
  try {
    await settle(() => texts(host).includes('Could not load the leaderboard'), 'the error state never rendered');
    const retry = button(host, 'Retry');
    assert.ok(retry, 'the retry action is missing');
    mockApi({ 'GET /api/leaderboard': snapshot() });
    retry.click();
    await settle(() => texts(host).includes('Claude Opus 5.5'), 'retry never recovered the page');
  } finally {
    render(null, host);
  }
});

test('a refreshing snapshot keeps its rows and blocks a duplicate refresh', async () => {
  const host = await mount(snapshot({ refreshing: true }));
  try {
    await settle(() => texts(host).includes('Claude Opus 5.5'), 'model rows never rendered');
    assert.ok(texts(host).includes('Refreshing'), 'the refreshing indicator is missing');
    const refreshBtn = [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Refresh leaderboard');
    assert.ok(refreshBtn, 'the refresh control is missing');
    assert.ok(refreshBtn.disabled === true || refreshBtn.hasAttribute('disabled'), 'the refresh control is not disabled while refreshing');
    const posts = () => calls.filter((c) => c.method === 'POST').length;
    const before = posts();
    refreshBtn.click();
    await sleep(20);
    assert.equal(posts(), before, 'a duplicate refresh fired');
  } finally {
    render(null, host);
  }
});

// ---------- tier filter ----------

// The tier filter is a chip row: each chip is a button carrying
// aria-pressed, labelled All plus the server's three classifying tiers.
const TIER_CHIP = { '': 'All', frontier: 'Frontier', mid: 'Mid', small: 'Small' };
const tierChips = (host) => [...host.querySelectorAll('button')].filter((b) => b.hasAttribute('aria-pressed'));
const lbCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/leaderboard?'));
const lbParam = (url, name) => new URL(url, 'http://x').searchParams.get(name);
const lbHas = (url, name) => new URL(url, 'http://x').searchParams.has(name);
const pickTier = (host, value) => {
  const chip = tierChips(host).find((b) => b.textContent.trim() === TIER_CHIP[value]);
  assert.ok(chip, `the ${TIER_CHIP[value]} tier chip is missing`);
  chip.click();
};
// unratedToggle finds the collapsed section's expand/collapse button by
// its aria-label — its text is only Show or Hide.
const unratedToggle = (host) => [...host.querySelectorAll('button')]
  .find((b) => (b.getAttribute('aria-label') || '').includes('models without an LMArena rating'));

test('the tier picker sends one tiered read, hides the unrated section, and restores on re-entry', async () => {
  const host = await mount(snapshot());
  try {
    await settle(() => texts(host).includes('Claude Opus 5.5'), 'model rows never rendered');
    // The chips are All plus the three classifying tiers — 'unknown'
    // has no chip: unrated rows live in their own section.
    assert.deepEqual(tierChips(host).map((b) => b.textContent.trim()),
      ['All', 'Frontier', 'Mid', 'Small'], 'the tier chips are not the contract values');

    // Open the unrated section first so its state is remembered.
    unratedToggle(host).click();
    await settle(() => texts(host).includes('claude-twin'), 'the unrated rows never loaded');
    const unmappedReads = () => lbCalls().filter((c) => lbParam(c.url, 'mapped') === 'unmapped');
    assert.equal(unmappedReads().length, 1, 'the expand did not read once');

    // Mid is one read — tier=mid with no mapped param, so override rows
    // without a rating could join — and the unrated section leaves the
    // page with its collection neither loaded nor refreshed.
    pickTier(host, 'mid');
    await settle(() => lbCalls().some((c) => lbParam(c.url, 'tier') === 'mid' && !lbHas(c.url, 'mapped')),
      'the tier-filtered read never fired');
    await settle(() => !texts(host).includes('No LMArena rating'), 'the unrated section stayed under a tier');
    await sleep(50);
    assert.equal(unmappedReads().length, 1, 'the unrated collection fetched under a tier');
    // Only the rows the API selected render: the opus max and gemini
    // rows are mid; the frontier opus rows and the unrated ones are gone.
    await settle(() => [...host.querySelectorAll('[data-windowed-row]')].length === 2, 'the mid rows never rendered');
    assert.ok(texts(host).includes('· Max') && texts(host).includes('Gemini 2.5 Pro'), 'the mid rows are wrong');
    assert.ok(!texts(host).includes('1514'), 'a frontier row rendered under mid');

    // The arena tab never receives tier, whatever the Mine filter holds,
    // and no collection fetches while it is up.
    chat.navigate('#/leaderboard/all');
    await settle(() => lbCalls().some((c) => lbParam(c.url, 'tab') === 'arena'), 'the arena tab never read');
    assert.ok(!lbCalls().some((c) => lbParam(c.url, 'tab') === 'arena' && lbHas(c.url, 'tier')),
      'tier leaked onto an arena read');
    const unmappedBeforeArena = unmappedReads().length;
    await sleep(50);
    assert.equal(unmappedReads().length, unmappedBeforeArena, 'the unrated collection fetched while the arena tab was active');

    // Re-entry: the selection and the cached rows come back at once; the
    // only new Mine reads are head refreshes, still carrying the tier —
    // and still no mapped=unmapped read, the section staying hidden.
    // mockApi resets the call log on mount, so every recorded call here
    // is a post-remount one.
    render(null, host);
    const back = await mount(snapshot(), '/mine');
    try {
      await settle(() => texts(back).includes('Gemini 2.5 Pro') && !texts(back).includes('1514'),
        'the tier-filtered rows never restored');
      assert.equal(tierChips(back).find((b) => b.textContent.trim() === 'Mid')?.getAttribute('aria-pressed'), 'true', 'the tier selection was not restored');
      const mineReads = () => lbCalls().filter((c) => lbParam(c.url, 'tab') === 'mine');
      // The cached rows render at once; the head refreshes land after.
      await settle(() => mineReads().length > 0, 'the return fired no Mine head reads');
      for (const c of mineReads()) {
        assert.equal(lbParam(c.url, 'offset'), '0', 'the return read more than the head');
        assert.equal(lbParam(c.url, 'tier'), 'mid', 'a return read lost the tier');
        assert.ok(!lbHas(c.url, 'mapped'), 'a return read carried mapped');
      }
      assert.ok(!lbCalls().some((c) => lbParam(c.url, 'mapped') === 'unmapped'),
        'the unrated collection fetched under the restored tier');
      assert.ok(!texts(back).includes('No LMArena rating'), 'the unrated section rendered under a tier');

      // All clears the tier: the rated-only read returns, and the
      // remembered-open unrated section comes back with it.
      pickTier(back, '');
      await settle(() => lbCalls().some((c) => lbParam(c.url, 'mapped') === 'mapped' && !lbHas(c.url, 'tier') && lbParam(c.url, 'offset') === '0'),
        'the cleared-tier read never fired');
      await settle(() => texts(back).includes('1514'), 'the unfiltered rows never returned');
      await settle(() => texts(back).includes('claude-twin'), 'the unrated section did not come back open');
      assert.ok(texts(back).includes('No LMArena rating · 3'), 'the unrated header lost its count');
    } finally {
      render(null, back);
    }
  } finally {
    render(null, host);
  }
});

test('an override row without a rating shows in the main list under its tier', async () => {
  const override = {
    providerId: 'p2', providerName: 'Google', modelId: 'gemini-pinned', modelName: 'Gemini Pinned', effort: 'default',
    tier: 'frontier', reason: 'override', source: null, score: null, matchedDisplay: null, arena: null, candidates: [],
  };
  const host = await mount(snapshot({ models: [override] }));
  try {
    // With no tier the row is unrated, so it sits in the collapsed
    // section — the mapped read selects on the Arena match alone.
    await settle(() => texts(host).includes('No LMArena rating · 1'), 'the unrated section never rendered');
    pickTier(host, 'frontier');
    await settle(() => lbCalls().some((c) => lbParam(c.url, 'tier') === 'frontier' && !lbHas(c.url, 'mapped')),
      'the tier-filtered read never fired');
    await settle(() => texts(host).includes('Gemini Pinned'), 'the override row never rendered');
    assert.ok(texts(host).includes('Owner override'), 'the override basis is missing');
    assert.ok(!texts(host).includes('No LMArena rating'), 'the unrated section rendered under a tier');
  } finally {
    render(null, host);
  }
});

test('the empty list names the active filters', async () => {
  const host = await mount(snapshot());
  try {
    await settle(() => texts(host).includes('Claude Opus 5.5'), 'model rows never rendered');
    const input = host.querySelector('input');
    const type = async (v) => {
      input.value = v;
      input.dispatchEvent(new Ev('input', { bubbles: true }));
    };

    // A tier with an empty search.
    pickTier(host, 'small');
    await settle(() => texts(host).includes('No models in this tier.'), 'the tier-only empty text never rendered');
    assert.ok(!texts(host).includes('match the search'), 'the tier-only text mentions a search');

    // A tier plus a query nothing matches.
    await type('zzz-no-match');
    await settle(() => texts(host).includes('No models in this tier match the search.'), 'the tier+search empty text never rendered');

    // No tier plus the same query — the rated-only list is empty.
    pickTier(host, '');
    await settle(() => texts(host).includes('No rated models match the search.'), 'the search empty text never rendered');
  } finally {
    render(null, host);
  }
});

test('a row with an empty provider name falls back to the provider id', async () => {
  const row = {
    providerId: 'glm', providerName: '', modelId: 'glm-4', modelName: 'GLM 4', effort: 'default',
    tier: 'mid', reason: 'arena', source: 'arena', score: 1400, matchedDisplay: 'GLM 4',
    arena: arenaMatch(1400, 'GLM 4', 1390, 1410, 100), candidates: [],
  };
  const host = await mount(snapshot({ models: [row] }));
  try {
    await settle(() => texts(host).includes('by glm'), 'the providerId fallback never rendered');
    const tile = host.querySelector('[data-windowed-row] [aria-hidden="true"]');
    assert.ok(tile, 'the provider tile is missing');
    assert.equal(tile.textContent.trim(), 'G', 'the letter tile does not use the provider id');
    assert.ok(!tile.querySelector('svg'), 'a logo rendered for a provider without one');
  } finally {
    render(null, host);
  }
});

test('the tier filter renders only what the API selected — no client verdict math', async () => {
  // The stub ignores tier: it answers a mid request with every model
  // plus a frontier-tiered probe the unfiltered page never had — unrated
  // rows included, since a tiered read carries no mapped filter. The
  // probe and an unrated row rendering proves the tiered response
  // landed whole, and nothing proves the client recomputes a verdict.
  const probe = {
    providerId: 'p9', providerName: 'Probe', modelId: 'tier-probe', modelName: '', effort: 'default',
    tier: 'frontier', reason: 'arena', source: 'arena', score: 1500, matchedDisplay: 'Tier Probe',
    arena: arenaMatch(1500, 'Tier Probe', 1490, 1510, 10), candidates: [],
  };
  const ignoreTier = (call) => {
    const u = new URL(call.url, 'http://x');
    const tiered = u.searchParams.has('tier');
    u.searchParams.delete('tier');
    return leaderboardMock({ models: tiered ? [...MODELS, probe] : MODELS })({ ...call, url: u.pathname + u.search });
  };
  const host = await mount(ignoreTier);
  try {
    await settle(() => texts(host).includes('Claude Opus 5.5'), 'model rows never rendered');
    pickTier(host, 'mid');
    await settle(() => lbCalls().some((c) => lbParam(c.url, 'tier') === 'mid' && !lbHas(c.url, 'mapped')),
      'the tier-filtered read never fired');
    await settle(() => texts(host).includes('tier-probe'), 'the tiered response never rendered');
    assert.ok(texts(host).includes('Claude Opus 5.5'), 'the client filtered rows the API returned');
    assert.ok(texts(host).includes('claude-twin'), 'the client dropped the unrated rows the API returned');
    assert.ok(!texts(host).includes('LMArena ·'), 'a returned rated row grew a basis line');
    assert.ok(!texts(host).includes('No LMArena rating'), 'the unrated section rendered under a tier');
  } finally {
    render(null, host);
  }
});

// ---------- arena sort restore ----------

test('the rating direction restores on re-entry with its sorted rows and head refresh', async () => {
  const host = await mount(snapshot(), '/all');
  try {
    await settle(() => texts(host).includes('Twin Model'), 'leaderboard rows never rendered');
    const ratingBtn = () => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Rating');
    ratingBtn().click();
    await settle(() => ratingBtn().getAttribute('aria-description') === 'Sorted by rating, lowest first', 'the direction never applied');
    // Ascending order on screen: Gemini 1420 is the second row.
    await settle(() => denseRows(host)[1]?.textContent.includes('Gemini 2.5 Pro'), 'the ascending rows never rendered');

    // Leave for Mine and come back: the direction, the sorted cache, and
    // a head refresh carrying the sort all return. mockApi resets the
    // call log on mount, so every recorded call is a post-remount one.
    chat.navigate('#/leaderboard/mine');
    await settle(() => texts(host).includes('Claude Opus 5.5'), 'the mine tab never rendered');
    render(null, host);
    const back = await mount(snapshot(), '/all');
    try {
      await settle(() => texts(back).includes('Twin Model'), 'the arena rows never restored');
      const backBtn = () => [...back.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Rating');
      assert.equal(backBtn().getAttribute('aria-description'), 'Sorted by rating, lowest first', 'the direction was not restored');
      await settle(() => denseRows(back)[1]?.textContent.includes('Gemini 2.5 Pro'), 'the sorted rows did not restore');
      await settle(() => lbCalls().some((c) => lbParam(c.url, 'tab') === 'arena' && lbParam(c.url, 'sort') === 'rating-asc' && lbParam(c.url, 'offset') === '0'),
        'the return head read never carried the sort');
      const arenaReads = () => lbCalls().filter((c) => lbParam(c.url, 'tab') === 'arena');
      for (const c of arenaReads()) assert.equal(lbParam(c.url, 'offset'), '0', 'the return read more than the head');
    } finally {
      render(null, back);
    }
  } finally {
    render(null, host);
  }
});
