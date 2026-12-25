import { test } from 'node:test';
import assert from 'node:assert/strict';
import { normalizeSearchText, searchItems, searchMatches } from '../lib/search.js';

test('S1 normalizeSearchText folds case and separator runs into single spaces', () => {
  assert.equal(normalizeSearchText('Model-Name_v1.2/x:y'), 'model name v1 2 x y');
  assert.equal(normalizeSearchText('  GPT   4o\tmini  '), 'gpt 4o mini');
  assert.equal(normalizeSearchText(''), '');
});

test('S2 every query token must appear in the item text', () => {
  const items = [{ name: 'GPT-4o mini' }, { name: 'gpt-3 turbo' }];
  const out = searchItems(items, 'gpt 4', { text: (i) => i.name });
  assert.deepEqual(out.map((i) => i.name), ['GPT-4o mini']);
});

test('S3 exact hits rank before prefix hits before the rest', () => {
  const items = [{ n: 'my claude helper' }, { n: 'claudette' }, { n: 'claude' }];
  const out = searchItems(items, 'claude', { text: (i) => i.n });
  assert.deepEqual(out.map((i) => i.n), ['claude', 'claudette', 'my claude helper']);
});

test('S4 inside one tier pinned comes first, then higher recency', () => {
  const items = [
    { n: 'the model b', pinned: false, recency: 99 },
    { n: 'the model a', pinned: true, recency: 1 },
    { n: 'the model c', pinned: false, recency: 50 },
  ];
  const out = searchItems(items, 'model', {
    text: (i) => i.n,
    pinned: (i) => i.pinned,
    recency: (i) => i.recency,
  });
  assert.deepEqual(out.map((i) => i.n), ['the model a', 'the model b', 'the model c']);
});

test('S5 an empty query returns every item, pinned first then recency, without mutating input', () => {
  const items = [
    { n: 'x', pinned: false, recency: 5 },
    { n: 'y', pinned: true, recency: 1 },
    { n: 'z', pinned: false, recency: 9 },
  ];
  const out = searchItems(items, '   ', {
    text: (i) => i.n,
    pinned: (i) => i.pinned,
    recency: (i) => i.recency,
  });
  assert.deepEqual(out.map((i) => i.n), ['y', 'z', 'x']);
  assert.notEqual(out, items);
  assert.deepEqual(items.map((i) => i.n), ['x', 'y', 'z']);
});

test('S6 the normalized text is computed once per item per text function', () => {
  const items = [{ n: 'alpha' }, { n: 'beta' }, { n: 'gamma' }];
  let calls = 0;
  const text = (i) => {
    calls++;
    return i.n;
  };
  searchItems(items, 'a', { text });
  searchItems(items, 'b', { text });
  assert.equal(calls, 3);
});

test('searchMatches AND-matches each normalized query token in any order', () => {
  const yes = [
    ['DeepSeek V4 Flash', 'deepseek flash'],
    ['DeepSeek V4 Flash', 'flash deepseek'],
    ['DeepSeek V4.1 Flash', 'v4.1 flash'],
    ['TypeSafe: Jev 1.13 typesafe/jev-1.13', 'typesafe/jev-1.13'],
    ['TypeSafe: Jev 1.13', 'typesafe/jev-1.13'],
    ['anything', ''],
    ['anything', '   '],
  ];
  for (const [text, q] of yes) assert.equal(searchMatches(text, q), true, `"${q}" should match "${text}"`);
  const no = [
    ['DeepSeek V3', 'deepseek flash'],
    ['TypeSafe: Jev 1.13', 'typesafe/jev-2'],
  ];
  for (const [text, q] of no) assert.equal(searchMatches(text, q), false, `"${q}" should not match "${text}"`);
});

test('S6b a different text function identity gets its own cache', () => {
  const items = [{ n: 'alpha' }, { n: 'beta' }, { n: 'gamma' }];
  let calls = 0;
  const makeText = () => (i) => {
    calls++;
    return i.n;
  };
  searchItems(items, 'a', { text: makeText() });
  searchItems(items, 'a', { text: makeText() });
  assert.equal(calls, 6);
});
