// Leaderboard page: the helpers' rules and what the owner actually sees —
// the never-fetched CTA, the one fetch-failure warning, the effort rows
// under one model header, the unmapped section with its ambiguous
// candidates, and the single LMArena table's search, rating sort, and
// ambiguous badges. LMArena is the only benchmark source.
import { mockApi, calls, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
import { flushPagedCache } from './growth.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import * as chat from '../lib/chat.js';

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
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'claude-opus-5.5', modelName: 'Claude Opus 5.5', effort: 'default',
    tier: 'frontier', reason: 'arena', source: 'arena', score: 1300, matchedDisplay: 'Claude Opus 5.5',
    arena: arenaMatch(1300, 'Claude Opus 5.5', 1290, 1310, 2311), candidates: [] },
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'claude-opus-5.5', modelName: 'Claude Opus 5.5', effort: 'high',
    tier: 'frontier', reason: 'arena', source: 'arena', score: 1514, matchedDisplay: 'Claude Opus 5.5 (High)',
    arena: arenaMatch(1514, 'Claude Opus 5.5 (High)', 1498, 1530, 2311), candidates: [] },
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'claude-opus-5.5', modelName: 'Claude Opus 5.5', effort: 'max',
    tier: 'mid', reason: 'arena', source: 'arena', score: 1600, matchedDisplay: 'Claude Opus 5.5 (Max)',
    arena: arenaMatch(1600, 'Claude Opus 5.5 (Max)', 1580, 1620, 987), candidates: [] },
  // Google gemini — an owner override that still carries its Arena match.
  { providerId: 'p2', providerName: 'Google', modelId: 'gemini-2.5-pro', modelName: 'Gemini 2.5 Pro', effort: 'default',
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
// splits mine on the Arena match, offset/limit page it, and the inactive
// tab's array is empty. patch.models / patch.arena replace the fixture
// sets; every other patch key lands on the response verbatim.
const leaderboardMock = (patch = {}) => {
  const { models: allModels = MODELS, arena: allArena = ARENA, ...rest } = patch;
  return (call) => {
    const url = new URL(call.url, 'http://local');
    const tab = url.searchParams.get('tab') || 'mine';
    const q = (url.searchParams.get('q') || '').toLowerCase();
    const mapped = url.searchParams.get('mapped') || 'all';
    const offset = +(url.searchParams.get('offset') || 0);
    const limit = +(url.searchParams.get('limit') || 100);
    let models = allModels.filter((m) => modelHit(m, q));
    if (mapped === 'mapped') models = models.filter((m) => m.arena != null);
    if (mapped === 'unmapped') models = models.filter((m) => m.arena == null);
    const arena = allArena.filter((e) => arenaHit(e, q));
    const rows = tab === 'arena' ? arena : models;
    const items = rows.slice(offset, offset + limit);
    return {
      refreshing: false,
      sources: SOURCES,
      tab,
      page: { offset, limit, total: rows.length, hasMore: offset + items.length < rows.length },
      counts: countsFor(allModels, allArena),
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
  lb.setLeaderboardView({ tab: 'mine', q: '', mapped: 'all' });
});

// ---------- helpers ----------

test('basisLabel names each verdict reason from server fields only', () => {
  assert.equal(lb.basisLabel({ reason: 'override' }), 'Owner override');
  assert.equal(lb.basisLabel({ reason: 'arena', score: 1514, effort: 'high' }), 'LMArena · 1514 · High');
  assert.equal(lb.basisLabel({ reason: 'arena', score: 1300, effort: 'default' }), 'LMArena · 1300 · Default effort');
  assert.equal(lb.basisLabel({ reason: 'threshold_unset', source: 'arena' }), 'LMArena: threshold not set');
  assert.equal(lb.basisLabel({ reason: 'threshold_unset', source: null }), 'Threshold not set');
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

test('sortByScore orders numerically both ways with a name tiebreak', () => {
  const rows = [
    { modelDisplay: 'B', score: 10 },
    { modelDisplay: 'A', score: 20 },
    { modelDisplay: 'C', score: 20 },
  ];
  assert.deepEqual(lb.sortByScore(rows, 'desc').map((r) => r.modelDisplay), ['A', 'C', 'B']);
  assert.deepEqual(lb.sortByScore(rows, 'asc').map((r) => r.modelDisplay), ['B', 'A', 'C']);
});

test('groupModels keeps effort order under one group per model per section', () => {
  const { mapped, unmapped } = lb.groupModels(MODELS);
  assert.equal(mapped.length, 2);
  assert.equal(unmapped.length, 2);
  const opus = mapped.find((g) => g.modelId === 'claude-opus-5.5');
  assert.ok(opus, 'the opus model group is missing');
  assert.deepEqual(opus.rows.map((r) => r.effort), ['default', 'high', 'max'], 'server effort order not kept');
  assert.equal(unmapped.reduce((n, g) => n + g.rows.length, 0), 3);
  assert.equal(lb.unmappedCount(unmapped), 3);
  assert.deepEqual(lb.groupModels([]), { mapped: [], unmapped: [] });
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

test('My models renders effort rows under one header with Arena provenance only', async () => {
  const host = await mount(snapshot());
  try {
    await settle(() => texts(host).includes('claude-opus-5.5'), 'model rows never rendered');
    // One layout only: the dense grid mounts, the cards do not.
    const grid = dense(host);
    assert.ok(grid, 'the dense layout did not render');
    assert.equal(cardRows(host).length, 0, 'the card layout rendered beside the dense one');
    assert.equal(grid.querySelectorAll('[role="columnheader"]').length, 4, 'the column count changed');
    const text = grid.textContent;
    assert.equal(text.split('claude-opus-5.5').length - 1, 1, 'the model header rendered more than once');
    assert.ok(text.includes('Anthropic · claude-opus-5.5'), 'the provider · model header is missing');
    assert.ok(text.includes('Claude Opus 5.5'), 'the catalog model name is missing');
    // Effort rows keep the server's order: default, then high, then max.
    const iDef = text.indexOf('Default effort');
    const iHigh = text.indexOf('High');
    const iMax = text.indexOf('Max');
    assert.ok(iDef >= 0 && iHigh > iDef && iMax > iHigh, `effort rows out of order: ${iDef}, ${iHigh}, ${iMax}`);
    // Provenance lines the owner reads: matched display, CI and votes, basis.
    assert.ok(text.includes('Matched as: Claude Opus 5.5 (High)'), 'the matchedDisplay line is missing');
    assert.ok(text.includes('1498–1530 · 2,311 votes'), 'the Arena CI/votes detail is missing');
    assert.ok(text.includes('LMArena · 1514 · High'), 'the arena basis line is missing');
    assert.ok(text.includes('Owner override'), 'the override basis line is missing');
    assert.ok(text.includes('1420'), 'the override row lost its Arena rating');
    // No benchmark but LMArena survives anywhere on the page.
    assert.ok(!texts(host).includes('SWE'), 'a SWE reference survived');
    // The Unmapped section is collapsed by default and counts effort rows.
    const page = texts(host);
    assert.ok(page.includes('Unmapped · 3'), 'the unmapped count header is missing');
    assert.ok(!texts(host).includes('claude-twin'), 'an unmapped row rendered before expanding');
    button(host, 'Show unmapped').click();
    await settle(() => texts(host).includes('claude-twin'), 'the unmapped rows never loaded');
    // The footer names the one source and its upstream date.
    assert.ok(page.includes('Data:'), 'the footer attribution is missing');
    assert.ok(page.includes('(2026-11-22)'), 'the upstream date is missing');
    assert.ok(page.includes('My models') && page.includes('LMArena'), 'the tab labels are missing');
  } finally {
    render(null, host);
  }
});

test('unmapped rows carry their reason and ambiguous candidates expand', async () => {
  const host = await mount(snapshot());
  try {
    await settle(() => texts(host).includes('Unmapped · 3'), 'the unmapped section never rendered');
    button(host, 'Show unmapped').click();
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
    // Rating sort: the one mounted layout's control drives the order —
    // descending puts 1600 first, a click flips it.
    const ratingBtns = () => [...host.querySelectorAll('button')].filter((b) => (b.getAttribute('aria-label') || '').includes('Sort by rating'));
    assert.equal(ratingBtns().length, 1, 'the rating sort is not rendered exactly once');
    const ratingTh = () => grid().querySelector('[role="columnheader"][aria-sort]');
    assert.equal(ratingTh().getAttribute('aria-sort'), 'descending', 'the rating column lacks aria-sort');
    const firstScore = () => denseRows(host)[0].textContent;
    assert.ok(firstScore().includes('1600'), 'the default order is not best-first');
    ratingBtns()[0].click();
    await settle(() => firstScore().includes('1300'), 'the rating sort did not reorder');
    assert.equal(ratingTh().getAttribute('aria-sort'), 'ascending', 'aria-sort did not follow the direction');
    ratingBtns()[0].click();
    await settle(() => firstScore().includes('1600'), 'the rating sort did not flip back');
    // The search box is the server's q: each settled value is a new
    // collection read, and sorting keeps working on the loaded rows.
    const arenaCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/leaderboard?') && c.url.includes('tab=arena'));
    const qReads = () => arenaCalls().filter((c) => new URL(c.url, 'http://x').searchParams.get('q'));
    const input = host.querySelector('input');
    input.value = 'claude';
    input.dispatchEvent(new Ev('input', { bubbles: true }));
    await settle(() => denseRows(host).length === 3, 'the query did not narrow the rows');
    assert.equal(qReads().length, 1, 'the debounced query was not one read');
    assert.equal(new URL(qReads()[0].url, 'http://x').searchParams.get('q'), 'claude', 'the read carried the wrong q');
    ratingBtns()[0].click();
    await sleep(30);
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
    await settle(() => texts(host).includes('claude-opus-5.5'), 'retry never recovered the page');
  } finally {
    render(null, host);
  }
});

test('a refreshing snapshot keeps its rows and blocks a duplicate refresh', async () => {
  const host = await mount(snapshot({ refreshing: true }));
  try {
    await settle(() => texts(host).includes('claude-opus-5.5'), 'model rows never rendered');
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
