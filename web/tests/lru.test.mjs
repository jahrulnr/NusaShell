import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createLru } from '../lib/lru.js';

test('L1 get marks a key most recent and set evicts the least recent', () => {
  const lru = createLru(2);
  lru.set('a', 1);
  lru.set('b', 2);
  assert.equal(lru.get('a'), 1);
  lru.set('c', 3);
  assert.equal(lru.has('a'), true);
  assert.equal(lru.has('b'), false);
  assert.equal(lru.has('c'), true);
  assert.equal(lru.size, 2);
});

test('has does not change recency', () => {
  const lru = createLru(2);
  lru.set('a', 1);
  lru.set('b', 2);
  assert.equal(lru.has('a'), true);
  lru.set('c', 3);
  assert.equal(lru.has('a'), false);
  assert.equal(lru.has('b'), true);
});

test('get misses return undefined, set replaces, delete removes', () => {
  const lru = createLru(50);
  assert.equal(lru.get('missing'), undefined);
  lru.set('x', 1);
  lru.set('x', 2);
  assert.equal(lru.get('x'), 2);
  assert.equal(lru.size, 1);
  assert.equal(lru.delete('x'), true);
  assert.equal(lru.has('x'), false);
});
