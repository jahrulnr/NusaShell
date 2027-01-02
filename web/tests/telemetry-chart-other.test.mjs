// Telemetry → Usage chart: the server's folded series row (model
// "other", empty runtime id) feeds the chart's "Other" bucket instead
// of rendering as a model named "other".
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { foldSeries } from '../lib/telemetry.js';
import { forgetColors } from '../lib/modelcolors.js';

const T = (patch = {}) => ({
  requests: 0, failed: 0, input: 0, cacheRead: 0, cacheWrite: 0, output: 0,
  costUsd: null, pricedRequests: 0, avgDurationMs: 0, avgTtftMs: 0, ...patch,
});
const B1 = '2026-12-08T17:00:00+07:00';
const B2 = '2026-12-09T17:00:00+07:00';
const srow = (at, runtimeId, model, t) => ({ at, runtime: 'harness', runtimeId, model, ...T(t) });

test('C1: the server other row joins the Other bucket, not the model list', () => {
  forgetColors();
  const usage = {
    range: '7d', zone: 'Asia/Jakarta', bucket: 'day', buckets: [B1, B2],
    totals: T(), previous: T(), purposes: [], threads: [],
    models: [
      { runtime: 'harness', runtimeId: 'p1', model: 'm1', ...T({ requests: 2, input: 10, output: 4 }) },
      { runtime: 'harness', runtimeId: 'p1', model: 'm2', ...T({ requests: 1, input: 20, output: 8 }) },
      { runtime: 'harness', runtimeId: 'p2', model: 'm3', ...T({ requests: 1, input: 30, output: 12 }) },
    ],
    series: [
      srow(B1, 'p1', 'm1', { requests: 1, input: 5, output: 2 }),
      srow(B2, 'p1', 'm1', { requests: 1, input: 5, output: 2 }),
      srow(B1, 'p1', 'm2', { requests: 1, input: 20, output: 8 }),
      srow(B1, 'p2', 'm3', { requests: 1, input: 30, output: 12 }),
      // The server's fold: model "other", no runtime id — not a model.
      srow(B1, '', 'other', { requests: 7, input: 70, output: 28 }),
      srow(B2, '', 'other', { requests: 3, input: 30, output: 12 }),
    ],
  };
  const series = foldSeries(usage, 'tokens', 6);
  assert.ok(!series.some((s) => s.label === 'other'), 'no series labelled "other"');
  const other = series.find((s) => s.key === '__other');
  assert.ok(other, 'Other series missing');
  assert.equal(other.label, 'Other');
  // Tokens per bucket: B1 = 70+28 = 98, B2 = 30+12 = 42 — the server
  // row's own values; no client fold exists (top 6 ≥ 3 models).
  assert.deepEqual(other.values, [98, 42]);
  // The three real models keep their own entries.
  for (const name of ['m1', 'm2', 'm3']) {
    assert.ok(series.some((s) => s.label === name), `${name} lost its series`);
  }
  assert.equal(series.length, 4);
});

test('C2: no other row and no folded models means no Other entry', () => {
  forgetColors();
  const usage = {
    range: '7d', zone: 'Asia/Jakarta', bucket: 'day', buckets: [B1],
    totals: T(), previous: T(), purposes: [], threads: [],
    models: [{ runtime: 'harness', runtimeId: 'p1', model: 'm1', ...T({ requests: 1, input: 5, output: 2 }) }],
    series: [srow(B1, 'p1', 'm1', { requests: 1, input: 5, output: 2 })],
  };
  const series = foldSeries(usage, 'tokens', 6);
  assert.equal(series.length, 1);
  assert.equal(series[0].label, 'm1');
});
