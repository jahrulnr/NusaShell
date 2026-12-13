// Leaderboard page: the helpers' rules and what the owner actually sees —
// the never-fetched CTA, the stale banner, the unmatched section, the
// variants toggle, and the "Semua leaderboard" search narrowing rows.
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

const MODELS = [
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'claude-sonnet-4.5', modelName: 'Claude Sonnet 4.5',
    tier: 'frontier', reason: 'swebench', score: 74.8, source: 'swebench', harness: 'Sonar Foundation Agent', swebench: 74.8, arena: null },
  { providerId: 'p1', providerName: 'Anthropic', modelId: 'claude-opus-4.1', modelName: '', tier: 'unknown',
    reason: 'unmatched', score: null, source: null, harness: '', swebench: null, arena: null },
  { providerId: 'p2', providerName: 'Google', modelId: 'gemini-2.5-pro', modelName: 'Gemini 2.5 Pro',
    tier: 'mid', reason: 'override', score: null, source: null, harness: '', swebench: null, arena: 1450 },
];

const SWE = [
  { source: 'swebench', modelDisplay: 'Claude Sonnet 4.5', key: '4 5 claude sonnet', score: 74.8, agent: 'Sonar Foundation Agent',
    variants: [{ source: 'swebench', modelDisplay: 'Claude Sonnet 4.5', key: '4 5 claude sonnet', score: 71.2, agent: 'Mini-SWE-Agent' }] },
  { source: 'swebench', modelDisplay: 'GPT-5', key: '5 gpt', score: 72.5 },
];
const ARENA = [
  { source: 'arena', modelDisplay: 'Claude Sonnet 4.5', key: '4 5 claude sonnet', score: 1450 },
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

chat.start();

// ---------- helpers ----------

test('basisLabel names each verdict reason from server fields only', () => {
  assert.equal(lb.basisLabel({ reason: 'override' }), 'Owner override');
  assert.equal(lb.basisLabel({ reason: 'swebench', score: 74.8, harness: 'Sonar Foundation Agent' }), 'SWE-bench · 74.8% · Sonar Foundation Agent');
  assert.equal(lb.basisLabel({ reason: 'swebench', score: 72.5, harness: '' }), 'SWE-bench · 72.5%');
  assert.equal(lb.basisLabel({ reason: 'arena', score: 1450 }), 'LMArena · 1450');
  assert.equal(lb.basisLabel({ reason: 'threshold_unset', source: 'swebench', score: 60 }), 'SWE-bench 60% · ambang belum disetel');
  assert.equal(lb.basisLabel({ reason: 'threshold_unset', source: 'arena', score: 1300 }), 'LMArena 1300 · ambang belum disetel');
  assert.equal(lb.basisLabel({ reason: 'unmatched' }), 'Tidak terpetakan');
  assert.equal(lb.basisLabel({ reason: 'not_fetched' }), 'Belum pernah fetch');
});

test('fmtScore renders each source in its own unit and dashes a missing score', () => {
  assert.equal(lb.fmtScore('swebench', 74.75), '74.8%');
  assert.equal(lb.fmtScore('swebench', 72), '72%');
  assert.equal(lb.fmtScore('arena', 1450.4), '1450');
  assert.equal(lb.fmtScore('swebench', null), '—');
  assert.equal(lb.fmtScore('arena', undefined), '—');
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

test('groupModels keeps unmatched rows in their own group, never dropped', () => {
  const { mapped, unmatched } = lb.groupModels(MODELS);
  assert.equal(mapped.length, 2);
  assert.equal(unmatched.length, 1);
  assert.equal(unmatched[0].reason, 'unmatched');
  assert.deepEqual(lb.groupModels([]), { mapped: [], unmatched: [] });
});

test('source state helpers separate never-fetched, unfetched, and stale', () => {
  const fresh = source('swebench', 'SWE-bench', SWE_URL);
  const never = source('arena', 'LMArena', ARENA_URL, { fetchedAt: null });
  const stale = source('arena', 'LMArena', ARENA_URL, { lastError: 'timeout', lastErrorAt: AT });
  assert.equal(lb.neverFetched([never, source('x', 'X', 'u', { fetchedAt: null })]), true);
  assert.equal(lb.neverFetched([fresh, never]), false);
  assert.deepEqual(lb.unfetchedSources([fresh, never]).map((s) => s.id), ['arena']);
  assert.deepEqual(lb.staleSources([fresh, stale]).map((s) => s.id), ['arena']);
  assert.deepEqual(lb.staleSources([fresh, never]), []);
});

test('pollStep stops when refreshing clears and notes after the bound', () => {
  assert.equal(lb.pollStep(false, 0), 'stop');
  assert.equal(lb.pollStep(true, 0), 'poll');
  assert.equal(lb.pollStep(true, lb.POLL_LIMIT_MS - 1), 'poll');
  assert.equal(lb.pollStep(true, lb.POLL_LIMIT_MS), 'note');
});

// ---------- rendered page ----------

test('never fetched shows the explanation and the "Fetch pertama" CTA', async () => {
  const emptySources = SOURCES.map((s) => ({ ...s, fetchedAt: null, upstreamDate: '' }));
  const host = await mount(snapshot({ sources: emptySources, swebench: [], arena: [], models: [] }));
  try {
    await settle(() => texts(host).includes('Fetch pertama'), 'first-run state never rendered');
    assert.ok(texts(host).includes('SWE-bench'), 'the page does not say what it is');
    const cta = button(host, 'Fetch pertama');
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
    await settle(() => texts(host).includes('data mungkin basi'), 'stale banner never rendered');
    assert.ok(texts(host).includes('upstream timeout'), 'the lastError text is missing');
    assert.ok(texts(host).includes('74.8%'), 'the old swebench rows are gone');
    assert.ok(texts(host).includes('1450'), 'the healthy source still renders');
  } finally {
    render(null, host);
  }
});

test('Model saya groups unmatched rows and marks overrides', async () => {
  const host = await mount(snapshot());
  try {
    await settle(() => texts(host).includes('Claude Sonnet 4.5'), 'model rows never rendered');
    assert.ok(texts(host).includes('Tidak terpetakan'), 'the unmatched section header is missing');
    assert.ok(texts(host).includes('Owner override'), 'the override basis line is missing');
    assert.ok(texts(host).includes('74.8%'), 'the swebench score column is empty');
    assert.ok(texts(host).includes('SWE-bench · 74.8% · Sonar Foundation Agent'), 'the swebench basis is missing');
    const text = texts(host);
    assert.ok(text.indexOf('Claude Sonnet 4.5') < text.indexOf('Tidak terpetakan'), 'the unmatched group did not follow the mapped rows');
  } finally {
    render(null, host);
  }
});

test('Semua leaderboard expands variants and search narrows both sections', async () => {
  const host = await mount(snapshot(), '/all');
  try {
    await settle(() => texts(host).includes('Mini-SWE-Agent') === false && texts(host).includes('GPT-5'), 'leaderboard rows never rendered');
    // The variant harness is detail behind the toggle, not a rival row.
    assert.ok(!texts(host).includes('Mini-SWE-Agent'), 'a variant rendered before expanding');
    const toggle = [...host.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') || '').includes('Claude Sonnet 4.5'));
    assert.ok(toggle, 'the variants toggle is missing');
    toggle.click();
    await settle(() => texts(host).includes('Mini-SWE-Agent'), 'the variant detail never opened');

    // One search narrows both sections: "gemini" keeps only its rows.
    const input = host.querySelector('input');
    input.value = 'gemini';
    input.dispatchEvent(new Ev('input', { bubbles: true }));
    await settle(() => !texts(host).includes('GPT-5'), 'search did not narrow the rows');
    assert.ok(texts(host).includes('Gemini 2.5 Pro'), 'the matching row vanished');
    assert.ok(!texts(host).includes('Claude Sonnet 4.5'), 'a non-matching row stayed');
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
    await settle(() => texts(host).includes('Claude Sonnet 4.5'), 'retry never recovered the page');
  } finally {
    render(null, host);
  }
});

test('an unfetched source notes itself while the other still renders', async () => {
  const partial = SOURCES.map((s) => (s.id === 'arena' ? { ...s, fetchedAt: null } : s));
  const host = await mount(snapshot({ sources: partial, arena: [] }));
  try {
    await settle(() => texts(host).includes('belum pernah fetch'), 'the unfetched note never rendered');
    assert.ok(texts(host).includes('LMArena'), 'the note does not name its source');
    assert.ok(texts(host).includes('74.8%'), 'the fetched source lost its data');
  } finally {
    render(null, host);
  }
});
