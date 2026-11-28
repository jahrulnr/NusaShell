// B-136: pinned threads lead inside a project and in the loose list's
// Pinned group; within a group the relative order is the sorted input.
import './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { byPinThenRecent, groups, mergeProjectThreads } from '../components/sidebar.js';

const t = (id, updatedAt, pinned = false, projectId = 'p1') => ({
  id, title: id, updatedAt, pinned, projectId,
});

test('an older pinned project thread stays above a newer unpinned one', () => {
  const olderPinned = t('c_lead', '2026-11-28T10:00:00Z', true);
  const newer = t('c_new', '2026-11-28T22:00:00Z', false);
  const ordered = mergeProjectThreads([[newer, olderPinned]]);
  assert.deepEqual(ordered.map((x) => x.id), ['c_lead', 'c_new']);
});

test('among pinned project threads, newest updatedAt still wins', () => {
  const a = t('c_a', '2026-11-28T10:00:00Z', true);
  const b = t('c_b', '2026-11-28T12:00:00Z', true);
  assert.deepEqual(mergeProjectThreads([[a, b]]).map((x) => x.id), ['c_b', 'c_a']);
});

test('merging pages dedupes by id and keeps the later copy', () => {
  const page = [t('c_1', '2026-11-28T10:00:00Z', true)];
  const newer = [{ ...t('c_1', '2026-11-28T11:00:00Z', true), title: 'Lead' }];
  const ordered = mergeProjectThreads([page, newer]);
  assert.equal(ordered.length, 1);
  assert.equal(ordered[0].title, 'Lead');
});

test('loose pinned threads land in Pinned; within-group order is unchanged', () => {
  const now = new Date('2026-11-28T18:00:00Z').getTime();
  const pinnedOld = t('c_pin', '2026-11-20T00:00:00Z', true, '');
  const pinnedNew = t('c_pin2', '2026-11-28T12:00:00Z', true, '');
  const today = t('c_today', '2026-11-28T17:00:00Z', false, '');
  // Same rule as the sidebar: pin-then-recent, then groups buckets.
  const sorted = [today, pinnedOld, pinnedNew].sort(byPinThenRecent);
  const g = Object.fromEntries(groups(sorted, now));
  assert.deepEqual(g.Pinned.map((x) => x.id), ['c_pin2', 'c_pin']);
  assert.deepEqual(g.Today.map((x) => x.id), ['c_today']);
  // groups does not re-sort inside a bucket — order is the sorted input.
  const again = groups([pinnedOld, pinnedNew, today], now);
  assert.deepEqual(again[0][1].map((x) => x.id), ['c_pin', 'c_pin2']);
});

test('byPinThenRecent is the shared comparator', () => {
  assert.ok(byPinThenRecent(t('a', '2026-01-01', false), t('b', '2026-01-02', true)) > 0);
  assert.ok(byPinThenRecent(t('a', '2026-01-02', true), t('b', '2026-01-01', true)) < 0);
});
