// Telemetry pure rules (lib/telemetry.js) and the #/telemetry route
// through the real chat controller.
import { mockApi, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import {
  fmtCount, fmtUsd, fmtUsdExact, fmtCost, costBasis, unitText, tokensReported, fmtBytes, fmtMs, fmtUptime, fmtRate, totalsMetric, delta, speed,
  seriesColors, seriesColor, resetSeriesColors, foldSeries, breakdownSeries, bucketTotals,
  bucketLabel, modelValue, parseModelValue, usageParams, callsParams, filters,
  niceAxis, dayTime, setFilters, setModelsQuery,
  modelKey, modelTripleKey, serviceAmbiguous, serviceLabel, serviceNamed, serviceOf, serviceVisible, SERVICE_LABELS, PURPOSE_LABELS,
} from '../lib/telemetry.js';

installDOM();

const T = (patch = {}) => ({
  requests: 0, failed: 0, input: 0, cacheRead: 0, cacheWrite: 0, output: 0,
  costUsd: null, pricedRequests: 0, avgDurationMs: 0, avgTtftMs: 0, ...patch,
});

test('fmtCount compacts at K/M/B', () => {
  assert.equal(fmtCount(0), '0');
  assert.equal(fmtCount(999), '999');
  assert.equal(fmtCount(1000), '1K');
  assert.equal(fmtCount(1234), '1.2K');
  assert.equal(fmtCount(1_000_000), '1M');
  assert.equal(fmtCount(3_400_000), '3.4M');
  assert.equal(fmtCount(null), '—');
});

test('fmtUsd: null, sub-cent, and the hundred-dollar rule', () => {
  assert.equal(fmtUsd(null), '—');
  assert.equal(fmtUsd(0), '$0.00');
  assert.equal(fmtUsd(0.005), '<$0.01');
  assert.equal(fmtUsd(1.5), '$1.50');
  assert.equal(fmtUsd(12.345), '$12.35');
  assert.equal(fmtUsd(123.4), '$123');
  assert.equal(fmtUsd(1234.5), '$1,235');
});

test('fmtCost marks an estimate with ~', () => {
  assert.equal(fmtCost(1.5, true), '~$1.50');
  assert.equal(fmtCost(1.5, false), '$1.50');
  assert.equal(fmtCost(0.00147, true), '~$0.00147');
  assert.equal(fmtCost(null, true), '—');
  assert.equal(fmtCost(null, false), '—');
});

test('fmtUsdExact keeps the digits of a fraction of a cent', () => {
  assert.equal(fmtUsdExact(0.0000024), '$0.0000024');
  assert.equal(fmtUsdExact(0.00123456), '$0.00123');
  assert.equal(fmtUsdExact(1.5), '$1.50');
  assert.equal(fmtUsdExact(0), '$0.00');
  assert.equal(fmtUsdExact(null), '—');
});

test('costBasis never lets an estimate read as a bill', () => {
  assert.match(costBasis({ costUsd: null }), /^Unknown/);
  assert.match(costBasis({ costUsd: 1 }), /^Reported/);
  assert.match(costBasis({ costUsd: 1, costEstimated: true, service: 'chatgpt_plan' }), /^Estimate.*ChatGPT plan does not bill it/);
  assert.match(costBasis({ costUsd: 1, costEstimated: true, service: 'other' }), /^Estimate.*on this machine does not bill it/);
});

test('unitText names what was counted besides tokens', () => {
  assert.equal(unitText({ images: 1 }), '1 image');
  assert.equal(unitText({ characters: 1200, seconds: 45 }), '1.2K characters · 45 s');
  assert.equal(unitText({ searches: 2, images: 0 }), '2 searches');
  assert.equal(unitText({ output: 9 }), '');
  assert.equal(unitText(null), '');
});

test('tokensReported tells an absent count from a zero', () => {
  assert.equal(tokensReported({ purpose: 'turn' }), true, 'a text row keeps its zero');
  assert.equal(tokensReported({ purpose: 'speech', rawUsage: { input: null } }), false);
  assert.equal(tokensReported({ purpose: 'embedding', input: 8 }), true);
  assert.equal(tokensReported({ purpose: 'image', rawUsage: { output: 0 } }), true, 'a reported zero');
});

test('fmtBytes / fmtMs / fmtUptime / fmtRate', () => {
  assert.equal(fmtBytes(0), '0 B');
  assert.equal(fmtBytes(512), '512 B');
  assert.equal(fmtBytes(1024), '1.0 KB');
  assert.equal(fmtBytes(1536), '1.5 KB');
  assert.equal(fmtBytes(2 * 1024 * 1024), '2.0 MB');

  assert.equal(fmtMs(850), '850 ms');
  assert.equal(fmtMs(1000), '1 s');
  assert.equal(fmtMs(1200), '1.2 s');
  assert.equal(fmtMs(60_000), '1m 00s');
  assert.equal(fmtMs(65_000), '1m 05s');

  assert.equal(fmtUptime(45), '45s');
  assert.equal(fmtUptime(125), '2m 05s');
  assert.equal(fmtUptime(3725), '1h 2m');
  assert.equal(fmtUptime(90_061), '1d 1h');

  assert.equal(fmtRate(0.25), '25%');
  assert.equal(fmtRate(null), '—');
});

test('totalsMetric: tokens, cache hit rate, error rate (null cases)', () => {
  const t = T({ requests: 4, failed: 1, input: 100, cacheRead: 300, cacheWrite: 100, output: 50 });
  assert.equal(totalsMetric(t, 'tokens'), 550);
  assert.equal(totalsMetric(t, 'cacheHitRate'), 300 / 500);
  assert.equal(totalsMetric(t, 'errorRate'), 0.25);
  assert.equal(totalsMetric(T(), 'cacheHitRate'), null);
  assert.equal(totalsMetric(T(), 'errorRate'), null);
  assert.equal(totalsMetric(T({ costUsd: 1.5 }), 'cost'), 1.5);
  assert.equal(totalsMetric(T(), 'cost'), 0);
});

test('delta: flat, new, up, down', () => {
  assert.deepEqual(delta(0, 0), { pct: 0, dir: 'flat' });
  assert.deepEqual(delta(5, 5), { pct: 0, dir: 'flat' });
  assert.deepEqual(delta(5, 0), { pct: null, dir: 'new' });
  assert.deepEqual(delta(150, 100), { pct: 50, dir: 'up' });
  assert.deepEqual(delta(50, 100), { pct: -50, dir: 'down' });
  assert.deepEqual(delta(0, 100), { pct: -100, dir: 'down' });
});

test('speed is output over the model time', () => {
  assert.equal(speed({ output: 100, modelMs: 2000, ttftMs: 1900, durationMs: 60000 }), 50);
  assert.equal(speed({ runtime: 'agent', output: 60, modelMs: 2000, durationMs: 60000 }), 30);
  assert.equal(speed({ output: 0, modelMs: 2000 }), null);
  assert.equal(speed({ output: 10, modelMs: 0, durationMs: 500 }), null);
  assert.equal(speed(null), null);
  assert.equal(speed({ purpose: 'embedding', input: 400, output: 0, modelMs: 200 }), 2000, 'an embedding only reads');
});

test('series colours stick to the entity when a filter drops a series', () => {
  resetSeriesColors();
  const first = seriesColors(['p1/m1', 'p2/m2', 'p3/m3']);
  assert.equal(first['p1/m1'], 'var(--series-1)');
  assert.equal(first['p2/m2'], 'var(--series-2)');
  assert.equal(first['p3/m3'], 'var(--series-3)');
  // p1 filtered away: survivors keep their slots, no repainting.
  const second = seriesColors(['p2/m2', 'p3/m3']);
  assert.equal(second['p2/m2'], 'var(--series-2)');
  assert.equal(second['p3/m3'], 'var(--series-3)');
  // A newcomer takes the next slot, not a survivor's.
  assert.equal(seriesColor('p4/m4'), 'var(--series-4)');
  assert.equal(seriesColor('__other'), 'var(--series-other)');
});

const B1 = '2026-12-08T17:00:00+07:00';
const B2 = '2026-12-09T17:00:00+07:00';
function usageFixture() {
  const row = (at, runtimeId, model, t, runtime = 'harness') => ({ at, runtime, runtimeId, model, ...T(t) });
  return {
    range: '7d', zone: 'Asia/Jakarta', bucket: 'day', buckets: [B1, B2],
    totals: T({ requests: 10 }),
    previous: T(),
    series: [
      row(B1, 'p1', 'm1', { requests: 3, input: 100, cacheRead: 0, cacheWrite: 0, output: 10 }),
      row(B2, 'p1', 'm1', { requests: 2, input: 200, output: 20, costUsd: 0.5, pricedRequests: 2 }),
      row(B1, 'p2', 'm2', { requests: 4, input: 50, output: 5 }),
      row(B2, 'claude', 'opus', { requests: 1, input: 70, output: 7 }, 'agent'),
      // p3/m3 has a models row but no series rows in B2 and none priced.
      row(B1, 'p3', 'm3', { requests: 1, input: 30, output: 3 }),
    ],
    models: [
      { runtime: 'harness', runtimeId: 'p2', model: 'm2', ...T({ requests: 4, input: 50, output: 5 }) },
      { runtime: 'harness', runtimeId: 'p1', model: 'm1', ...T({ requests: 5, input: 300, output: 30, costUsd: 0.5, pricedRequests: 2 }) },
      { runtime: 'agent', runtimeId: 'claude', model: 'opus', ...T({ requests: 1, input: 70, output: 7 }) },
      { runtime: 'harness', runtimeId: 'p3', model: 'm3', ...T({ requests: 1, input: 30, output: 3 }) },
    ],
    purposes: [], threads: [],
  };
}

test('foldSeries aligns to buckets, folds the tail into Other, colours by models order', () => {
  resetSeriesColors();
  const usage = usageFixture();
  const series = foldSeries(usage, 'tokens', 2);
  // Tokens: m1 330, opus 77, m2 55, m3 33 → top2 = m1, opus; Other = m2+m3.
  assert.equal(series.length, 3);
  assert.deepEqual(series.map((s) => s.key), ['["harness","p1","m1","unknown"]', '["agent","claude","opus","unknown"]', '__other']);
  assert.deepEqual(series[0].values, [110, 220]);
  assert.deepEqual(series[1].values, [0, 77]); // missing bucket → 0
  assert.deepEqual(series[2].values, [88, 0]);
  assert.equal(series[2].label, 'Other');
  assert.equal(series[2].color, 'var(--series-other)');
  // Colours registered in usage.models order (m2 first), not rank order.
  assert.equal(series[0].color, 'var(--series-2)');
  assert.equal(series[1].color, 'var(--series-3)');
});

test('foldSeries cost treats null prices as zero', () => {
  resetSeriesColors();
  const usage = usageFixture();
  const series = foldSeries(usage, 'cost', 6);
  const total = series.reduce((acc, s) => acc + s.values.reduce((a, v) => a + v, 0), 0);
  assert.equal(total, 0.5);
  // Unpriced models carry no cost signal: they leave the stack and the
  // legend, and the priced survivor keeps the colour its entity owns.
  assert.deepEqual(series.map((s) => s.key), ['["harness","p1","m1","unknown"]']);
  assert.equal(series[0].color, seriesColor('["harness","p1","m1","unknown"]'));
});

// A harness call and an agent turn on the same runtime id and model are
// two usage groups on the wire; the chart must keep them as two series
// with their own values and labels that tell them apart.
test('foldSeries keeps harness and agent runtimes of one model apart', () => {
  resetSeriesColors();
  const srow = (at, runtime, t) => ({ at, runtime, runtimeId: 'prov', model: 'shared', ...T(t) });
  const usage = {
    range: '7d', zone: 'Asia/Jakarta', bucket: 'day', buckets: [B1, B2],
    totals: T(), previous: T(), purposes: [], threads: [],
    models: [
      { runtime: 'harness', runtimeId: 'prov', model: 'shared', ...T({ requests: 3, input: 30, output: 12 }) },
      { runtime: 'agent', runtimeId: 'prov', model: 'shared', ...T({ requests: 2, input: 20, output: 8 }) },
      { runtime: 'harness', runtimeId: 'prov', model: 'solo', ...T({ requests: 1, input: 10, output: 4 }) },
    ],
    series: [
      srow(B1, 'harness', { requests: 2, input: 20, output: 8 }),
      srow(B2, 'harness', { requests: 1, input: 10, output: 4 }),
      srow(B1, 'agent', { requests: 1, input: 10, output: 4 }),
      srow(B2, 'agent', { requests: 1, input: 10, output: 4 }),
      { at: B1, runtime: 'harness', runtimeId: 'prov', model: 'solo', ...T({ requests: 1, input: 10, output: 4 }) },
    ],
  };
  const series = foldSeries(usage, 'tokens', 2);
  // Tokens: harness/shared 42, agent/shared 28, solo 14 → top2 shown,
  // solo folds into Other.
  assert.equal(series.length, 3);
  assert.deepEqual(series.map((s) => s.key), [
    '["harness","prov","shared","unknown"]',
    '["agent","prov","shared","unknown"]',
    '__other',
  ]);
  assert.deepEqual(series.map((s) => s.label), ['shared · prov · harness', 'shared · prov · agent', 'Other']);
  assert.deepEqual(series[0].values, [28, 14]);
  assert.deepEqual(series[1].values, [14, 14]);
  assert.deepEqual(series[2].values, [14, 0]);
  assert.equal(series[0].color, 'var(--series-1)');
  assert.equal(series[1].color, 'var(--series-2)');
});

// Same model name under different runtime ids keeps the "name · id"
// label; a pair that also shares the id differs only by runtime, so the
// runtime joins the label — while a third row with its own id does not.
test('foldSeries labels same-name models by runtime id, adding runtime on id ties', () => {
  resetSeriesColors();
  const drow = (runtime, runtimeId, t) => ({ at: B1, runtime, runtimeId, model: 'dup', ...T(t) });
  const usage = {
    range: '7d', zone: 'Asia/Jakarta', bucket: 'day', buckets: [B1],
    totals: T(), previous: T(), purposes: [], threads: [],
    models: [
      { runtime: 'harness', runtimeId: 'p1', model: 'dup', ...T({ requests: 3, input: 25, output: 15 }) },
      { runtime: 'agent', runtimeId: 'p1', model: 'dup', ...T({ requests: 2, input: 15, output: 10 }) },
      { runtime: 'harness', runtimeId: 'p2', model: 'dup', ...T({ requests: 1, input: 8, output: 2 }) },
    ],
    series: [
      drow('harness', 'p1', { requests: 3, input: 25, output: 15 }),
      drow('agent', 'p1', { requests: 2, input: 15, output: 10 }),
      drow('harness', 'p2', { requests: 1, input: 8, output: 2 }),
    ],
  };
  const series = foldSeries(usage, 'tokens', 6);
  assert.deepEqual(series.map((s) => s.key), [
    '["harness","p1","dup","unknown"]',
    '["agent","p1","dup","unknown"]',
    '["harness","p2","dup","unknown"]',
  ]);
  assert.deepEqual(series.map((s) => s.label), ['dup · p1 · harness', 'dup · p1 · agent', 'dup · p2']);
  assert.deepEqual(series.map((s) => s.values), [[40], [25], [10]]);
});

// ---------- service identity ----------

test('serviceOf normalizes a missing service to unknown; serviceLabel names the closed set', () => {
  assert.equal(serviceOf({}), 'unknown');
  assert.equal(serviceOf({ service: 'chatgpt_plan' }), 'chatgpt_plan');
  assert.equal(serviceOf(null), 'unknown');
  assert.deepEqual(SERVICE_LABELS, {
    openai_api: 'OpenAI API', chatgpt_plan: 'ChatGPT plan', other: 'Other', unknown: 'Unknown',
  });
  assert.equal(serviceLabel('openai_api'), 'OpenAI API');
  assert.equal(serviceLabel('chatgpt_plan'), 'ChatGPT plan');
  assert.equal(serviceLabel('other'), 'Other');
  assert.equal(serviceLabel('unknown'), 'Unknown');
  assert.equal(serviceLabel('bogus'), 'Unknown');
  assert.equal(serviceLabel(undefined), 'Unknown');
});

test('modelKey carries the service tuple; modelTripleKey groups without it', () => {
  const api = { runtime: 'harness', runtimeId: 'p', model: 'm', service: 'openai_api' };
  const plan = { runtime: 'harness', runtimeId: 'p', model: 'm', service: 'chatgpt_plan' };
  const legacy = { runtime: 'harness', runtimeId: 'p', model: 'm' };
  assert.notEqual(modelKey(api), modelKey(plan));
  assert.notEqual(modelKey(api), modelKey(legacy)); // missing service → unknown, never merges
  assert.equal(modelKey(legacy), modelKey({ ...legacy, service: 'unknown' }));
  assert.equal(modelTripleKey(api), modelTripleKey(plan));
  assert.equal(modelTripleKey(api), modelTripleKey(legacy));
});

test('serviceAmbiguous flags only triples carrying more than one service', () => {
  const rows = [
    { runtime: 'harness', runtimeId: 'p', model: 'm', service: 'openai_api' },
    { runtime: 'harness', runtimeId: 'p', model: 'm', service: 'chatgpt_plan' },
    { runtime: 'harness', runtimeId: 'p', model: 'solo', service: 'openai_api' },
    { runtime: 'harness', runtimeId: 'p', model: 'solo', service: 'openai_api' }, // dup, same service
    { runtime: 'agent', runtimeId: 'p', model: 'm', service: 'unknown' }, // different runtime → own triple
  ];
  const amb = serviceAmbiguous(rows);
  assert.equal(amb.size, 1);
  assert.ok(amb.has(modelTripleKey(rows[0])));
  assert.ok(!amb.has(modelTripleKey(rows[2])));
  assert.ok(!amb.has(modelTripleKey(rows[4])));
  assert.equal(serviceAmbiguous([]).size, 0);
  assert.equal(serviceAmbiguous(null).size, 0);
});

test('foldSeries keeps one model\'s ChatGPT-plan and OpenAI-API rows apart and labels them', () => {
  resetSeriesColors();
  const srow = (service, t) => ({ at: B1, runtime: 'harness', runtimeId: 'prov', model: 'shared', service, ...T(t) });
  const usage = {
    range: '7d', zone: 'Asia/Jakarta', bucket: 'day', buckets: [B1],
    totals: T(), previous: T(), purposes: [], threads: [],
    models: [
      { runtime: 'harness', runtimeId: 'prov', model: 'shared', service: 'openai_api', ...T({ requests: 3, input: 30, output: 12 }) },
      { runtime: 'harness', runtimeId: 'prov', model: 'shared', service: 'chatgpt_plan', ...T({ requests: 2, input: 20, output: 8 }) },
      { runtime: 'harness', runtimeId: 'prov', model: 'solo', service: 'other', ...T({ requests: 1, input: 10, output: 4 }) },
    ],
    series: [
      srow('openai_api', { requests: 3, input: 30, output: 12 }),
      srow('chatgpt_plan', { requests: 2, input: 20, output: 8 }),
      { at: B1, runtime: 'harness', runtimeId: 'prov', model: 'solo', service: 'other', ...T({ requests: 1, input: 10, output: 4 }) },
    ],
  };
  const series = foldSeries(usage, 'tokens', 6);
  assert.deepEqual(series.map((s) => s.key), [
    '["harness","prov","shared","openai_api"]',
    '["harness","prov","shared","chatgpt_plan"]',
    '["harness","prov","solo","other"]',
  ]);
  // Same runtime id + model, same runtime: only the service tells them
  // apart, so each label carries its service name.
  assert.deepEqual(series.map((s) => s.label), [
    'shared · prov · OpenAI API',
    'shared · prov · ChatGPT plan',
    'solo',
  ]);
  assert.deepEqual(series.map((s) => s.values), [[42], [28], [14]]);
});

test('foldSeries does not label service when it is not what tells rows apart', () => {
  resetSeriesColors();
  // Two non-named services on DIFFERENT models: the model name already
  // differs and neither service always labels, so no service suffix
  // appears.
  const usage = {
    range: '7d', zone: 'Asia/Jakarta', bucket: 'day', buckets: [B1],
    totals: T(), previous: T(), purposes: [], threads: [],
    models: [
      { runtime: 'harness', runtimeId: 'prov', model: 'alpha', service: 'other', ...T({ requests: 1, input: 10, output: 4 }) },
      { runtime: 'harness', runtimeId: 'prov', model: 'beta', service: 'unknown', ...T({ requests: 1, input: 8, output: 2 }) },
    ],
    series: [
      { at: B1, runtime: 'harness', runtimeId: 'prov', model: 'alpha', service: 'other', ...T({ requests: 1, input: 10, output: 4 }) },
      { at: B1, runtime: 'harness', runtimeId: 'prov', model: 'beta', service: 'unknown', ...T({ requests: 1, input: 8, output: 2 }) },
    ],
  };
  const series = foldSeries(usage, 'tokens', 6);
  assert.deepEqual(series.map((s) => s.label), ['alpha', 'beta']);
});

test('foldSeries labels the named billing services even as the only series', () => {
  resetSeriesColors();
  // The plan/API choice is why service identity exists: a lone
  // openai_api or chatgpt_plan series still names its billing route,
  // while other and unknown stay quiet without a same-triple peer.
  const row = (model, service, input, output) =>
    ({ runtime: 'harness', runtimeId: 'prov', model, service, ...T({ requests: 1, input, output }) });
  const usage = {
    range: '7d', zone: 'Asia/Jakarta', bucket: 'day', buckets: [B1],
    totals: T(), previous: T(), purposes: [], threads: [],
    models: [
      row('solo-api', 'openai_api', 10, 4),
      row('solo-plan', 'chatgpt_plan', 8, 2),
      row('solo-other', 'other', 6, 1),
      { runtime: 'agent', runtimeId: 'ag', model: 'solo-agent', service: 'unknown', ...T({ requests: 1, input: 5, output: 1 }) },
    ],
    series: [
      { at: B1, ...row('solo-api', 'openai_api', 10, 4) },
      { at: B1, ...row('solo-plan', 'chatgpt_plan', 8, 2) },
      { at: B1, ...row('solo-other', 'other', 6, 1) },
      { at: B1, runtime: 'agent', runtimeId: 'ag', model: 'solo-agent', service: 'unknown', ...T({ requests: 1, input: 5, output: 1 }) },
    ],
  };
  const series = foldSeries(usage, 'tokens', 6);
  assert.deepEqual(series.map((s) => s.label), [
    'solo-api · OpenAI API',
    'solo-plan · ChatGPT plan',
    'solo-other',
    'solo-agent',
  ]);
});

test('serviceVisible labels named services always; others only when ambiguous', () => {
  const amb = serviceAmbiguous([
    { runtime: 'harness', runtimeId: 'p', model: 'm', service: 'openai_api' },
    { runtime: 'harness', runtimeId: 'p', model: 'm', service: 'other' },
  ]);
  const api = { runtime: 'harness', runtimeId: 'p', model: 'm', service: 'openai_api' };
  const other = { runtime: 'harness', runtimeId: 'p', model: 'm', service: 'other' };
  const lonePlan = { runtime: 'harness', runtimeId: 'p', model: 'solo', service: 'chatgpt_plan' };
  const loneOther = { runtime: 'harness', runtimeId: 'p', model: 'solo2', service: 'other' };
  const agent = { runtime: 'agent', runtimeId: 'a', model: 'x' };
  assert.equal(serviceNamed(api), true);
  assert.equal(serviceNamed(lonePlan), true);
  assert.equal(serviceNamed(other), false);
  assert.equal(serviceNamed(agent), false);
  assert.equal(serviceVisible(api, amb), true);        // named
  assert.equal(serviceVisible(other, amb), true);      // ambiguous triple
  assert.equal(serviceVisible(lonePlan, amb), true);   // named, not ambiguous
  assert.equal(serviceVisible(loneOther, amb), false); // not named, not ambiguous
  assert.equal(serviceVisible(agent, amb), false);     // unknown, not ambiguous
  assert.equal(serviceVisible(api, new Set()), true);  // named needs no ambiguity set
});

test('breakdownSeries sums the four token fields into slots 1–4', () => {
  const series = breakdownSeries(usageFixture());
  assert.deepEqual(series.map((s) => s.key), ['input', 'cacheRead', 'cacheWrite', 'output']);
  assert.deepEqual(series.map((s) => s.color), ['var(--series-1)', 'var(--series-2)', 'var(--series-3)', 'var(--series-4)']);
  assert.deepEqual(series[0].values, [180, 270]);
  assert.deepEqual(series[3].values, [18, 27]);
});

test('bucketTotals aligns buckets and weights the average duration', () => {
  const usage = usageFixture();
  usage.series = [
    { at: B1, runtime: 'harness', runtimeId: 'p1', model: 'm1', ...T({ requests: 3, avgDurationMs: 1000 }) },
    { at: B1, runtime: 'agent', runtimeId: 'claude', model: 'opus', ...T({ requests: 1, avgDurationMs: 3000 }) },
  ];
  const totals = bucketTotals(usage);
  assert.equal(totals.length, 2);
  assert.equal(totals[0].requests, 4);
  assert.equal(totals[0].avgDurationMs, 1500);
  assert.equal(totals[1].requests, 0);
  assert.equal(totals[1].avgDurationMs, 0);
});

test('bucketLabel honours the zone for hour and day buckets', () => {
  // 17:30Z is 00:30 the next day in Asia/Jakarta.
  assert.equal(bucketLabel('2026-12-09T17:30:00Z', 'day', 'Asia/Jakarta'), 'Dec 10');
  assert.equal(bucketLabel('2026-12-09T17:30:00Z', 'hour', 'Asia/Jakarta'), '00:30');
  assert.equal(bucketLabel('2026-12-09T07:00:00Z', 'hour', 'Asia/Jakarta'), '14:00');
});

test('modelValue round-trips through parseModelValue', () => {
  const v = modelValue({ runtime: 'harness', runtimeId: 'open router', model: 'vendor/model:x' });
  assert.deepEqual(parseModelValue(v), { runtime: 'harness', runtimeId: 'open router', model: 'vendor/model:x', service: 'unknown' });
  assert.deepEqual(parseModelValue(modelValue({ runtime: 'harness', runtimeId: 'p', model: 'm', service: 'chatgpt_plan' })),
    { runtime: 'harness', runtimeId: 'p', model: 'm', service: 'chatgpt_plan' });
  assert.deepEqual(parseModelValue(''), { runtime: '', runtimeId: '', model: '', service: '' });
});

test('usageParams/callsParams map the shared filters, omitting empties', () => {
  const f = { ...filters, range: '30d', runtime: 'agent', runtimeId: 'claude', model: 'opus', service: 'chatgpt_plan', purpose: 'turn', status: 'error', conversation: 'c_1' };
  // The thread filter belongs to the requests listing: /usage never sees
  // it unless a caller passes it explicitly.
  assert.deepEqual(usageParams(f), { range: '30d', runtime: 'agent', runtimeId: 'claude', model: 'opus', service: 'chatgpt_plan', purpose: 'turn' });
  assert.equal('conversation' in usageParams(f), false);
  assert.equal(usageParams(f, { conversation: 'c_1' }).conversation, 'c_1');
  assert.deepEqual(callsParams(f, { before: 7 }), { range: '30d', runtime: 'agent', runtimeId: 'claude', model: 'opus', service: 'chatgpt_plan', purpose: 'turn', conversation: 'c_1', status: 'error', before: 7 });
  const bare = usageParams({ ...filters, range: '', runtime: '', runtimeId: '', model: '', service: '', purpose: '', conversation: '' });
  assert.deepEqual(Object.entries(bare).filter(([, v]) => v !== undefined), []);
});

test('niceAxis picks round steps with 4–5 ticks and tops at the data max', () => {
  assert.deepEqual(niceAxis(1_000_000), { step: 250000, max: 1000000, ticks: [0, 250000, 500000, 750000, 1000000] });
  assert.deepEqual(niceAxis(900_000).ticks, [0, 250000, 500000, 750000, 1000000]);
  assert.deepEqual(niceAxis(0.9), { step: 0.25, max: 1, ticks: [0, 0.25, 0.5, 0.75, 1] });
  assert.deepEqual(niceAxis(3), { step: 1, max: 3, ticks: [0, 1, 2, 3] });
  assert.deepEqual(niceAxis(83).ticks, [0, 25, 50, 75, 100]);
  assert.deepEqual(niceAxis(0), { step: 1, max: 1, ticks: [0, 1] });
  // Every tick is a clean step multiple — no 667K-style thirds.
  for (const max of [7, 42, 1234, 999999, 0.37, 12.5]) {
    const { ticks, step } = niceAxis(max);
    assert.ok(ticks.length >= 4 && ticks.length <= 5, `max ${max}: ${ticks.length} ticks`);
    assert.ok(ticks[ticks.length - 1] >= max, `max ${max}: axis top below data`);
    for (const t of ticks) assert.ok(Math.abs(t / step - Math.round(t / step)) < 1e-9, `tick ${t} not a multiple of ${step}`);
  }
});

test('dayTime shows the day only outside today (local)', () => {
  const now = new Date(2026, 11, 9, 15, 0, 0); // Dec 9 local
  assert.equal(dayTime(new Date(2026, 11, 9, 14, 45, 30).toISOString(), now), '14:45:30');
  assert.equal(dayTime(new Date(2026, 11, 8, 23, 18, 0).toISOString(), now), 'Dec 8 23:18:00');
  assert.equal(dayTime('not-a-date', now), '');
});

// ---------- route through the real controller ----------

mockApi();
chat.start();

test('#/telemetry/<tab> routes; unknown tab falls back to overview', async () => {
  chat.navigate('#/telemetry/requests');
  await sleep(20);
  assert.deepEqual(state.route, { view: 'telemetry', tab: 'requests' });
  chat.navigate('#/telemetry');
  await sleep(20);
  assert.deepEqual(state.route, { view: 'telemetry', tab: 'overview' });
  chat.navigate('#/telemetry/bogus');
  await sleep(20);
  assert.deepEqual(state.route, { view: 'telemetry', tab: 'overview' });
  chat.navigate('#/telemetry/system');
  await sleep(20);
  assert.deepEqual(state.route, { view: 'telemetry', tab: 'system' });
});

// ---------- Top models layout ----------

// The Overview's Top models card renders through the real route and
// component: one model row plus the folded Other row must share the
// container-query grid, so a narrow card gives the name its own line.
test('Top models: name carries a title, header labels align on the shared grid', async () => {
  const { html, render } = await import('/vendor/preact/htm-preact.mjs');
  const { TelemetryView } = await import('../components/telemetry.js');
  setFilters({
    range: '7d', runtime: '', runtimeId: '', model: '', purpose: '', status: '',
    conversation: '', conversationTitle: '', guardContact: '', guardCheckpoint: '', guardVerdict: '',
    modelQuery: '',
  });
  setModelsQuery('');
  mockApi({
    'GET /api/telemetry/usage': {
      range: '7d', from: '', to: '', zone: 'UTC', bucket: 'day', buckets: [],
      totals: T({ requests: 15 }), previous: T(),
      series: [], purposes: [], threads: [],
      models: [{
        runtime: 'harness', runtimeId: 'prov-x', model: 'deepseek-v4.1-flash',
        ...T({ requests: 11, input: 100, output: 50 }),
      }],
      modelsOther: { count: 3, ...T({ requests: 4, input: 40, output: 20 }) },
    },
  });
  chat.navigate('#/telemetry/overview');
  await sleep(10);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${TelemetryView} />`, host);
  try {
    for (let i = 0; i < 150 && !host.textContent.includes('deepseek-v4.1-flash'); i++) await sleep(10);
    assert.ok(host.textContent.includes('deepseek-v4.1-flash'), 'model row never rendered');
    const title = [...host.querySelectorAll('span')].find((s) => s.textContent === 'Top models');
    const card = title.closest('.bg-panel');
    assert.ok(card, 'Top models card missing');
    const wrapper = [...card.querySelectorAll('div')].find((d) => d.className.includes('@container'));
    assert.ok(wrapper, 'the rows have no @container wrapper');
    const head = wrapper.querySelector('div');
    const row = card.querySelector('button');
    const other = [...wrapper.querySelectorAll('div')].find((d) => d.textContent.includes('Other ·'));
    assert.ok(head && row && other, 'head, row, or Other row missing');
    for (const el of [head, row, other]) {
      assert.equal(el.parentNode, wrapper, 'a grid element sits outside the @container wrapper');
      assert.ok(el.className.includes('grid-cols-5'), `${el.tagName} lost the narrow grid`);
      assert.ok(el.className.includes('@xl:grid-cols-[minmax(0,1fr)_3.25rem_3.5rem_3.5rem_3.75rem_4rem]'),
        `${el.tagName} lost the wide grid`);
    }
    for (const label of ['Requests', 'Tokens', 'Cost', 'Latency', 'Errors']) {
      assert.ok(head.textContent.includes(label), `header lost the ${label} label`);
    }
    const name = [...row.querySelectorAll('span')].find((s) => s.getAttribute('title') === 'deepseek-v4.1-flash');
    assert.ok(name, 'the model name has no title attribute');
    assert.ok(name.textContent.includes('deepseek-v4.1-flash'));
    assert.ok(row.textContent.includes('deepseek-v4.1-flash'));
  } finally {
    render(null, host);
  }
});

// The keepalive purpose is a first-class label: the Purpose filter offers
// "Cache keep-alive" and the Requests by purpose card prints it in full —
// the row's span is wide enough not to truncate it.
test('the keepalive purpose reads "Cache keep-alive" in the filter and the list', async () => {
  const { html, render } = await import('/vendor/preact/htm-preact.mjs');
  const { TelemetryView } = await import('../components/telemetry.js');
  setFilters({
    range: '7d', runtime: '', runtimeId: '', model: '', purpose: '', status: '',
    conversation: '', conversationTitle: '', guardContact: '', guardCheckpoint: '', guardVerdict: '',
    modelQuery: '',
  });
  setModelsQuery('');
  mockApi({
    'GET /api/telemetry/usage': {
      range: '7d', from: '', to: '', zone: 'UTC', bucket: 'day', buckets: [],
      totals: T({ requests: 3, input: 300, output: 60 }), previous: T(),
      series: [], threads: [], models: [],
      purposes: [{ purpose: 'keepalive', ...T({ requests: 3, input: 300, cacheRead: 290, output: 60 }) }],
    },
  });
  chat.navigate('#/telemetry/overview');
  await sleep(10);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${TelemetryView} />`, host);
  try {
    for (let i = 0; i < 150 && !host.textContent.includes('Requests by purpose'); i++) await sleep(10);
    const purposeSelect = [...doc.querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === 'Purpose');
    assert.ok(purposeSelect?._slim, 'the Purpose select never mounted');
    const option = purposeSelect._slim.data.find((o) => o.value === 'keepalive');
    assert.equal(option?.text, 'Cache keep-alive', 'the filter does not offer the keepalive label');
    const card = [...host.querySelectorAll('span')].find((s) => s.textContent === 'Requests by purpose')?.closest('.bg-panel');
    assert.ok(card, 'Requests by purpose card missing');
    const label = [...card.querySelectorAll('span')].find((s) => s.textContent === 'Cache keep-alive');
    assert.ok(label, 'the purpose row does not read "Cache keep-alive"');
    assert.ok(label.className.includes('w-32'), 'the label span is too narrow for the full text');
  } finally {
    render(null, host);
  }
});

// The overview says how much of the cost is an estimate, why it is one, and
// what a purpose counted when it did not count tokens.
test('the overview marks estimates and shows units per purpose', async () => {
  const { html, render } = await import('/vendor/preact/htm-preact.mjs');
  const { TelemetryView } = await import('../components/telemetry.js');
  setFilters({
    range: '7d', runtime: '', runtimeId: '', model: '', purpose: '', status: '',
    conversation: '', conversationTitle: '', guardContact: '', guardCheckpoint: '', guardVerdict: '',
    modelQuery: '',
  });
  setModelsQuery('');
  mockApi({
    'GET /api/telemetry/usage': {
      range: '7d', from: '', to: '', zone: 'UTC', bucket: 'day', buckets: [],
      totals: T({ requests: 4, input: 300, costUsd: 5, pricedRequests: 3, estimatedRequests: 2, estimatedCostUsd: 3 }), previous: T(),
      series: [], threads: [], models: [],
      purposes: [
        { purpose: 'image', ...T({ requests: 2, images: 3, costUsd: 0.12, pricedRequests: 2, estimatedRequests: 2 }) },
        { purpose: 'rerank', ...T({ requests: 1, searches: 1 }) },
      ],
    },
  });
  chat.navigate('#/telemetry/overview');
  await sleep(10);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${TelemetryView} />`, host);
  try {
    for (let i = 0; i < 150 && !host.textContent.includes('Requests by purpose'); i++) await sleep(10);
    const text = host.textContent;
    assert.ok(text.includes('~ marks an estimate at public API prices, not a bill: $3.00 of this cost.'), `the estimate is not explained: ${text}`);
    assert.ok(text.includes('2 · 3 images · ~$0.12'), 'the image purpose lost its units or cost');
    assert.ok(text.includes('1 · 1 search'), 'an unpriced purpose must not show a price');
  } finally {
    render(null, host);
  }
});

// Each one-shot text task records its own purpose; the page names every one
// instead of printing the raw value.
test('the one-shot text task purposes have labels', () => {
  assert.deepEqual(
    ['title', 'hello', 'commit_message', 'enhance', 'memory', 'agent_search'].map((p) => PURPOSE_LABELS[p]),
    ['Title', 'Model check', 'Commit message', 'Enhance', 'Memory', 'Agent web search'],
  );
});
