// Leaderboard page: the helpers' rules and what the owner actually sees —
// the never-fetched CTA, the stale banner, the effort rows under one model
// header, the unmapped section with its ambiguous candidates, the
// "All leaderboards" search narrowing rows, and the variants toggle.
import { mockApi, calls, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
import { test } from 'node:test';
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
const SWE_URL = 'https://www.swebench.com';
const ARENA_URL = 'https://huggingface.co/datasets/lmarena-ai/leaderboard-dataset';
const SOURCES = [
  source('swebench', 'SWE-bench', SWE_URL, { upstreamDate: '2026-02-26' }),
  source('arena', 'LMArena', ARENA_URL, { upstreamDate: '2026-11-22' }),
];

const sweMatch = (score, display, harness, submitted) => ({ score, display, harness, submitted });
const arenaMatch = (rating, display, lo, hi, votes) => ({ rating, display, ratingLower: lo, ratingUpper: hi, voteCount: votes });

// One model-level SWE match shared by every effort row of the model.
const OPUS_SWE = sweMatch(74.8, 'Claude Opus 5.5', 'Sonar Foundation Agent', '2025-10-15');
const MODELS = [
  // Anthropic claude-opus-5.5 — three effort rows, all judged.
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'claude-opus-5.5', modelName: 'Claude Opus 5.5', effort: 'default',
    tier: 'frontier', reason: 'arena', source: 'arena', score: 1300, harness: '', matchedDisplay: 'Claude Opus 5.5',
    swebench: OPUS_SWE, arena: arenaMatch(1300, 'Claude Opus 5.5', 1290, 1310, 2311), candidates: [] },
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'claude-opus-5.5', modelName: 'Claude Opus 5.5', effort: 'high',
    tier: 'frontier', reason: 'arena', source: 'arena', score: 1514, harness: '', matchedDisplay: 'Claude Opus 5.5 (High)',
    swebench: OPUS_SWE, arena: arenaMatch(1514, 'Claude Opus 5.5 (High)', 1498, 1530, 2311), candidates: [] },
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'claude-opus-5.5', modelName: 'Claude Opus 5.5', effort: 'max',
    tier: 'mid', reason: 'swebench', source: 'swebench', score: 74.8, harness: 'Sonar Foundation Agent', matchedDisplay: 'Claude Opus 5.5',
    swebench: OPUS_SWE, arena: arenaMatch(1600, 'Claude Opus 5.5 (Max)', 1580, 1620, 987), candidates: [] },
  // Google gemini — an owner override.
  { providerId: 'p2', providerName: 'Google', modelId: 'gemini-2.5-pro', modelName: 'Gemini 2.5 Pro', effort: 'default',
    tier: 'mid', reason: 'override', source: null, score: null, harness: '', matchedDisplay: null,
    swebench: null, arena: null, candidates: [] },
  // Anthropic claude-twin — an ambiguous Arena match the owner must pin.
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'claude-twin', modelName: '', effort: 'high',
    tier: 'unknown', reason: 'ambiguous_match', source: 'arena', score: null, harness: '', matchedDisplay: null,
    swebench: null, arena: null,
    candidates: [
      { source: 'arena', modelDisplay: 'Twin Model (High)', key: 'twin', score: 1500, effort: 'high', ratingLower: 1480, ratingUpper: 1520, voteCount: 412, ambiguous: true },
      { source: 'arena', modelDisplay: 'Twin Model Plus (High)', key: 'twin', score: 1480, effort: 'high', ratingLower: 1460, ratingUpper: 1500, voteCount: 388, ambiguous: true },
    ] },
  // Other unknown-model — two unmapped rows under one header.
  { providerId: 'p3', providerName: 'Other', modelId: 'unknown-model', modelName: '', effort: 'default',
    tier: 'unknown', reason: 'unmatched', source: null, score: null, harness: '', matchedDisplay: null, swebench: null, arena: null, candidates: [] },
  { providerId: 'p3', providerName: 'Other', modelId: 'unknown-model', modelName: '', effort: 'high',
    tier: 'unknown', reason: 'alias_not_found', source: null, score: null, harness: '', matchedDisplay: null, swebench: null, arena: null, candidates: [] },
];

const SWE = [
  { source: 'swebench', modelDisplay: 'Claude Sonnet 4.5', key: '4 5 claude sonnet', score: 74.8, agent: 'Sonar Foundation Agent', submitted: '2025-10-15',
    variants: [{ source: 'swebench', modelDisplay: 'Claude Sonnet 4.5', key: '4 5 claude sonnet', score: 71.2, agent: 'Mini-SWE-Agent' }] },
  { source: 'swebench', modelDisplay: 'GPT-5', key: '5 gpt', score: 72.5, submitted: '2025-09-01' },
];
const ARENA = [
  { source: 'arena', modelDisplay: 'Claude Opus 5.5', key: '5 5 claude opus', score: 1300, effort: '', ratingLower: 1290, ratingUpper: 1310, voteCount: 2311 },
  { source: 'arena', modelDisplay: 'Claude Opus 5.5 (High)', key: '5 5 claude opus', score: 1514, effort: 'high', ratingLower: 1498, ratingUpper: 1530, voteCount: 2311 },
  { source: 'arena', modelDisplay: 'Claude Opus 5.5 (Max)', key: '5 5 claude opus', score: 1600, effort: 'max', ratingLower: 1580, ratingUpper: 1620, voteCount: 987 },
  { source: 'arena', modelDisplay: 'Twin Model (High)', key: 'twin', score: 1500, effort: 'high', ratingLower: 1480, ratingUpper: 1520, voteCount: 412, ambiguous: true },
  { source: 'arena', modelDisplay: 'Twin Model Plus (High)', key: 'twin', score: 1480, effort: 'high', ratingLower: 1460, ratingUpper: 1500, voteCount: 388, ambiguous: true },
  { source: 'arena', modelDisplay: 'Gemini 2.5 Pro', key: '2 5 gemini pro', score: 1420 },
];

const snapshot = (patch = {}) => ({ refreshing: false, sources: SOURCES, swebench: SWE, arena: ARENA, models: MODELS, ...patch });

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
// The shim renders both layouts; the dense table is the desktop one.
const tables = (host) => [...host.querySelectorAll('table')];

chat.start();

// ---------- helpers ----------

test('basisLabel names each verdict reason from server fields only', () => {
  assert.equal(lb.basisLabel({ reason: 'override' }), 'Owner override');
  assert.equal(lb.basisLabel({ reason: 'swebench', score: 74.8, harness: 'Sonar Foundation Agent' }), 'SWE-bench · 74.8% · Sonar Foundation Agent');
  assert.equal(lb.basisLabel({ reason: 'swebench', score: 72.5, harness: '' }), 'SWE-bench · 72.5%');
  assert.equal(lb.basisLabel({ reason: 'arena', score: 1514, effort: 'high' }), 'LMArena · 1514 · High');
  assert.equal(lb.basisLabel({ reason: 'arena', score: 1300, effort: 'default' }), 'LMArena · 1300 · Default effort');
  assert.equal(lb.basisLabel({ reason: 'threshold_unset', source: 'swebench' }), 'SWE-bench: threshold not set');
  assert.equal(lb.basisLabel({ reason: 'threshold_unset', source: 'arena' }), 'LMArena: threshold not set');
  assert.equal(lb.basisLabel({ reason: 'threshold_unset', source: null }), 'Threshold not set');
  assert.equal(lb.basisLabel({ reason: 'unmatched' }), 'No benchmark match');
  assert.equal(lb.basisLabel({ reason: 'not_fetched' }), 'Never fetched');
  assert.equal(lb.basisLabel({ reason: 'ambiguous_match', candidates: [{}, {}, {}] }), 'Ambiguous: 3 candidates. Pin one with leaderboard.aliases.');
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

test('entryDetail subtitles SWE submit dates and Arena effort with CI', () => {
  assert.equal(lb.entryDetail({ submitted: '2025-10-15' }, 'swebench'), 'Submitted 2025-10-15');
  assert.equal(lb.entryDetail({}, 'swebench'), '');
  assert.equal(lb.entryDetail({ effort: 'high', ratingLower: 1498, ratingUpper: 1530, voteCount: 2311 }, 'arena'), 'High · 1498–1530 · 2,311 votes');
  assert.equal(lb.entryDetail({ effort: '' }, 'arena'), 'Default effort');
});

test('candidateDetail tells rival rows apart by effort, score, and date', () => {
  assert.equal(lb.candidateDetail({ source: 'arena', effort: 'high', score: 1500 }), 'High · 1500');
  assert.equal(lb.candidateDetail({ source: 'arena', effort: '', score: 1400 }), 'Default effort · 1400');
  assert.equal(lb.candidateDetail({ source: 'swebench', score: 74.8, submitted: '2025-10-15' }), '74.8% · Submitted 2025-10-15');
});

test('fmtScore renders each source in its own unit and dashes a missing score', () => {
  assert.equal(lb.fmtScore('swebench', 74.75), '74.8%');
  assert.equal(lb.fmtScore('swebench', 72), '72%');
  assert.equal(lb.fmtScore('arena', 1450.4), '1450');
  assert.equal(lb.fmtScore('swebench', null), '—');
  assert.equal(lb.fmtScore('arena', undefined), '—');
});

test('fmtStamp renders an English short date and rejects bad input', () => {
  assert.equal(lb.fmtStamp('2026-12-13T13:19:00+07:00'), 'Dec 13, 13:19');
  assert.equal(lb.fmtStamp(''), '');
  assert.equal(lb.fmtStamp('not a date'), '');
});

test('searchEntries narrows rows by display name, case-insensitive', () => {
  const rows = [{ modelDisplay: 'Claude Sonnet 4.5' }, { modelDisplay: 'GPT-5' }, { modelDisplay: 'Gemini 2.5 Pro' }];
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

test('ambiguousGroups buckets flagged entries by key and effort', () => {
  const groups = lb.ambiguousGroups(ARENA);
  const twins = groups.get(lb.ambigKey(ARENA[3]));
  assert.equal(twins.length, 2);
  assert.ok(!groups.has(lb.ambigKey(ARENA[0])), 'a plain row was bucketed');
});

test('source state helpers separate never-fetched, unfetched, and stale', () => {
  const fresh = source('swebench', 'SWE-bench', SWE_URL);
  const never = source('arena', 'LMArena', ARENA_URL, { fetchedAt: null });
  const stale = source('arena', 'LMArena', ARENA_URL, { lastError: 'timeout', lastErrorAt: AT });
  const errNever = source('arena', 'LMArena', ARENA_URL, { fetchedAt: null, lastError: 'x' });
  assert.equal(lb.neverFetched([never, source('x', 'X', 'u', { fetchedAt: null })]), true);
  assert.equal(lb.neverFetched([fresh, never]), false);
  assert.deepEqual(lb.unfetchedSources([fresh, never, errNever]).map((s) => s.id), ['arena', 'arena']);
  assert.deepEqual(lb.staleSources([fresh, stale, errNever]).map((s) => s.id), ['arena']);
  assert.deepEqual(lb.staleSources([fresh, never]), []);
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
  const host = await mount(snapshot({ sources: emptySources, swebench: [], arena: [], models: [] }));
  try {
    await settle(() => texts(host).includes('Run first fetch'), 'first-run state never rendered');
    assert.ok(texts(host).includes('SWE-bench'), 'the page does not say what it is');
    const cta = button(host, 'Run first fetch');
    assert.ok(cta, 'the fetch CTA is missing');
    cta.click();
    await settle(() => calls.some((c) => c.method === 'POST' && c.url.startsWith('/api/leaderboard/refresh')), 'refresh POST never fired');
  } finally {
    render(null, host);
  }
});

test('a failing source keeps its old rows under a stale banner', async () => {
  const staleSwe = { ...SOURCES[0], lastError: 'upstream timeout', lastErrorAt: AT };
  const host = await mount(snapshot({ sources: [staleSwe, SOURCES[1]] }));
  try {
    await settle(() => texts(host).includes('last fetch failed'), 'stale banner never rendered');
    const text = texts(host);
    assert.ok(text.includes('SWE-bench: last fetch failed'), 'the banner title is missing');
    assert.ok(text.includes('Dec 13, 12:33 — upstream timeout'), 'the error line is missing');
    assert.ok(text.includes('Showing data from Dec 13, 12:33.'), 'the kept-data line is missing');
    assert.ok(!text.includes('http'), 'a URL leaked into the banner copy');
    assert.ok(text.includes('74.8%'), 'the old model rows are gone');
    assert.ok(text.includes('1514'), 'the healthy source still renders');
  } finally {
    render(null, host);
  }
});

test('a never-fetched source with an error shows the note, not a banner', async () => {
  const errArena = { ...SOURCES[1], fetchedAt: null, lastError: 'arena: page 2 failed: context deadline exceeded (after 3 attempts)', lastErrorAt: AT };
  const host = await mount(snapshot({ sources: [SOURCES[0], errArena], arena: [] }));
  try {
    await settle(() => texts(host).includes('has not been fetched yet'), 'the unfetched note never rendered');
    const text = texts(host);
    assert.ok(text.includes('LMArena has not been fetched yet. Last fetch failed Dec 13, 12:33: arena: page 2 failed: context deadline exceeded (after 3 attempts)'), 'the one-line error note is missing');
    assert.ok(!text.includes('Showing data from'), 'a stale banner rendered for a never-fetched source');
    assert.ok(!text.includes(': last fetch failed'), 'the banner title rendered for a never-fetched source');
  } finally {
    render(null, host);
  }
});

test('My models renders effort rows under one header and the model-level SWE once', async () => {
  const host = await mount(snapshot());
  try {
    await settle(() => texts(host).includes('claude-opus-5.5'), 'model rows never rendered');
    const table = tables(host)[0];
    assert.ok(table, 'the models table never rendered');
    const text = table.textContent;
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
    assert.ok(text.includes('SWE-bench · 74.8% · Sonar Foundation Agent'), 'the swebench basis line is missing');
    assert.ok(text.includes('Owner override'), 'the override basis line is missing');
    // SWE-bench is model-level: the value renders on the first sub-row only.
    const sweCells = [...host.querySelectorAll('td')].filter((td) => td.textContent.trim() === '74.8%');
    assert.equal(sweCells.length, 1, 'the model-level SWE value must render exactly once');
    // The unmapped section counts effort rows, not models.
    assert.ok(texts(host).includes('Unmapped'), 'the unmapped section header is missing');
    assert.ok(texts(host).includes('3 rows'), 'the unmapped row count is missing');
  } finally {
    render(null, host);
  }
});

test('unmapped rows carry their reason and ambiguous candidates expand', async () => {
  const host = await mount(snapshot());
  try {
    await settle(() => texts(host).includes('claude-twin'), 'the unmapped rows never rendered');
    const text = texts(host);
    assert.ok(text.includes('Ambiguous: 2 candidates. Pin one with leaderboard.aliases.'), 'the ambiguous basis is missing');
    assert.ok(text.includes('Pinned name not in the latest fetch. Check leaderboard.aliases.'), 'the alias basis is missing');
    assert.ok(text.includes('No benchmark match'), 'the unmatched basis is missing');
    assert.ok(!text.includes('Twin Model Plus (High)'), 'a candidate rendered before expanding');
    const toggle = button(host, '2 candidates');
    assert.ok(toggle, 'the candidates toggle is missing');
    toggle.click();
    await settle(() => texts(host).includes('Twin Model Plus (High)'), 'the candidates list never opened');
    assert.ok(texts(host).includes('Twin Model (High)'), 'the first candidate is missing');
    assert.ok(texts(host).includes('High · 1480'), 'the candidate detail is missing');
  } finally {
    render(null, host);
  }
});

test('All leaderboards expands variants and ambiguous candidates; search narrows', async () => {
  const host = await mount(snapshot(), '/all');
  try {
    await settle(() => texts(host).includes('GPT-5'), 'leaderboard rows never rendered');
    const arenaTable = () => tables(host)[1];
    // Ambiguous rows are shown, marked, never hidden.
    assert.ok(texts(host).includes('Ambiguous'), 'the ambiguous marker is missing');
    assert.ok(arenaTable().textContent.includes('Twin Model (High)'), 'an ambiguous row vanished');
    assert.ok(arenaTable().textContent.includes('Twin Model Plus (High)'), 'its rival row vanished');
    assert.ok(arenaTable().textContent.includes('Default effort · 1290–1310 · 2,311 votes'), 'the Arena detail line is missing');
    assert.ok(tables(host)[0].textContent.includes('Submitted 2025-10-15'), 'the SWE submit date is missing');
    // The variant harness is detail behind the toggle, not a rival row.
    assert.ok(!texts(host).includes('Mini-SWE-Agent'), 'a variant rendered before expanding');
    const variantsToggle = [...host.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') || '').includes('variants for Claude Sonnet 4.5'));
    assert.ok(variantsToggle, 'the variants toggle is missing');
    variantsToggle.click();
    await settle(() => texts(host).includes('Mini-SWE-Agent'), 'the variant detail never opened');
    // An ambiguous row's candidates expand the same way.
    const before = arenaTable().textContent.split('Twin Model Plus (High)').length - 1;
    const candsToggle = [...host.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') || '').includes('candidates for Twin Model (High)'));
    assert.ok(candsToggle, 'the candidates toggle is missing');
    candsToggle.click();
    await settle(() => arenaTable().textContent.split('Twin Model Plus (High)').length - 1 === before + 1, 'the candidates list never opened');
    // One search narrows both sections: "gemini" keeps only its rows —
    // the emptied SWE-bench section swaps its table for the empty note.
    const input = host.querySelector('input');
    input.value = 'gemini';
    input.dispatchEvent(new Ev('input', { bubbles: true }));
    await settle(() => !texts(host).includes('Twin Model'), 'search did not narrow the arena rows');
    const after = texts(host);
    assert.ok(after.includes('Gemini 2.5 Pro'), 'the matching row vanished');
    assert.ok(!after.includes('Ambiguous'), 'an ambiguous row stayed after search');
    assert.ok(after.includes('No models match'), 'the swebench section did not narrow');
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

test('an unfetched source notes itself while the other still renders', async () => {
  const partial = SOURCES.map((s) => (s.id === 'arena' ? { ...s, fetchedAt: null } : s));
  const host = await mount(snapshot({ sources: partial, arena: [] }));
  try {
    await settle(() => texts(host).includes('has not been fetched yet'), 'the unfetched note never rendered');
    assert.ok(texts(host).includes('LMArena'), 'the note does not name its source');
    assert.ok(texts(host).includes('74.8%'), 'the fetched source lost its data');
  } finally {
    render(null, host);
  }
});
