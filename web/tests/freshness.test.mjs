// freshness.js is the resource.changed registry: notices coalesce into
// one batch per kind per 250 ms window, a full revalidation reaches every
// kind, and one subscriber's failure never silences another.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { onResourceChange, resourceChanged, revalidateResources } from '../lib/freshness.js';

const tick = (t, ms = 250) => t.mock.timers.tick(ms);

test('notices coalesce into one batch per kind; the last notice per item wins', (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const seen = [];
  const off = onResourceChange('conversation', (b) => seen.push(b));
  resourceChanged({ kind: 'conversation', id: 'c1' });
  resourceChanged({ kind: 'conversation', id: 'c2' });
  resourceChanged({ kind: 'conversation', id: 'c1', deleted: true });
  assert.equal(seen.length, 0, 'nothing flushes before the window');
  tick(t);
  assert.equal(seen.length, 1, 'one flush for the burst');
  assert.equal(seen[0].all, false);
  assert.deepEqual(seen[0].changes.map((c) => c.id), ['c1', 'c2'], 'first-seen order, deduped by item');
  assert.equal(seen[0].changes[0].deleted, true, 'the later notice replaced the earlier');
  off();
});

test('kinds flush independently and an unsubscribed kind is dropped', (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const conv = [];
  const prov = [];
  const offC = onResourceChange('conversation', (b) => conv.push(b));
  const offP = onResourceChange('provider', (b) => prov.push(b));
  resourceChanged({ kind: 'conversation', id: 'c1' });
  tick(t);
  assert.equal(conv.length, 1);
  assert.equal(prov.length, 0, 'the provider kind saw nothing');
  offC();
  offP();
  resourceChanged({ kind: 'conversation', id: 'c2' });
  tick(t);
  assert.equal(conv.length, 1, 'an unsubscribed kind drops the notice');
});

test('a full revalidation reaches every kind and keeps targeted changes', (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const conv = [];
  const prov = [];
  const offC = onResourceChange('conversation', (b) => conv.push(b));
  const offP = onResourceChange('provider', (b) => prov.push(b));
  revalidateResources();
  resourceChanged({ kind: 'conversation', id: 'c1' });
  tick(t);
  assert.equal(conv.length, 1);
  assert.equal(conv[0].all, true);
  assert.deepEqual(conv[0].changes.map((c) => c.id), ['c1'], 'the overlapping targeted notice still arrives');
  assert.equal(prov.length, 1, 'every registered kind gets the pass');
  assert.deepEqual(prov[0], { all: true, changes: [] });
  // The flag resets: the next window is targeted again.
  resourceChanged({ kind: 'provider', id: 'or' });
  tick(t);
  assert.equal(prov.length, 2);
  assert.equal(prov[1].all, false);
  offC();
  offP();
});

test('unsubscribe stops delivery and a failing subscriber never silences another', (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const good = [];
  const offBad = onResourceChange('ticket', () => { throw new Error('broken pane'); });
  const offGood = onResourceChange('ticket', (b) => good.push(b));
  const offReject = onResourceChange('ticket', () => Promise.reject(new Error('async pane')));
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1' });
  tick(t);
  assert.equal(good.length, 1, 'the throw and the rejection did not stop the good subscriber');
  offBad();
  offGood();
  offReject();
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_2' });
  tick(t);
  assert.equal(good.length, 1, 'unsubscribed subscribers hear nothing');
});

test('comment changes dedupe per comment, not per ticket', (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const seen = [];
  const off = onResourceChange('ticket', (b) => seen.push(b));
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1', commentChange: { id: 'c1' } });
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1', commentChange: { id: 'c2' } });
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1', commentChange: { id: 'c1', deleted: true } });
  tick(t);
  assert.equal(seen.length, 1);
  assert.deepEqual(
    seen[0].changes.map((c) => c.commentChange.id),
    ['c1', 'c2'],
    'each comment keeps its own last notice',
  );
  assert.equal(seen[0].changes[0].commentChange.deleted, true);
  off();
});
