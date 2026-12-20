// #192a: normalizeSearchText + rankModels — the picker's pure search/rank helper.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { rankModels } from '../lib/models.js';
import { normalizeSearchText } from '../lib/search.js';

const mdl = (id, name, providerId = 'p1', providerName = 'Prov One') =>
  ({ id, name, providerId, providerName });
const ids = (rows) => rows.map((m) => m.id);

test('R1 "opus 5.5" matches an id and a name hit, not a Sonnet row', () => {
  const rows = [
    mdl('claude-opus-5-5', 'Claude flagship'),          // id carries the match
    mdl('other-1', 'Claude Opus 5.5'),                  // name carries the match
    mdl('claude-sonnet-5-5', 'Claude Sonnet 5.5'),      // no 'opus' token
  ];
  assert.deepEqual(ids(rankModels(rows, 'opus 5.5')), ['claude-opus-5-5', 'other-1']);
});

test('R2 provider-name hits rank below every name+id hit', () => {
  const rows = [
    mdl('gpt-a', 'GPT Four', 'or', 'OpenRouter'),        // provider-only
    mdl('or-auto', 'OpenRouter Auto', 'or', 'OpenRouter'), // name hit
    mdl('gpt-b', 'Claude Sonnet', 'or', 'OpenRouter'),   // provider-only
    mdl('or-pro', 'OpenRouter Pro', 'or', 'OpenRouter'), // name hit
    mdl('gpt-c', 'Llama Seventy', 'or', 'OpenRouter'),   // provider-only
  ];
  const out = rankModels(rows, 'openrouter');
  assert.deepEqual(ids(out).slice(0, 2), ['or-auto', 'or-pro']);
  assert.deepEqual(ids(out).slice(2), ['gpt-a', 'gpt-b', 'gpt-c']);
});

test('R3 exact tier before prefix tier before contains tier', () => {
  const rows = [
    mdl('c1', 'The Helper Model'),   // contains only — input first on purpose
    mdl('p1', 'Helper Pro'),         // prefix
    mdl('e1', 'Helper'),             // exact
  ];
  assert.deepEqual(ids(rankModels(rows, 'helper')), ['e1', 'p1', 'c1']);
});

test('R4 separator variants query the same rows', () => {
  const rows = [
    mdl('claude-opus-5-5', 'Claude Opus 5.5'),
    mdl('x-1', 'Something Else'),
    mdl('openai-gpt-5', 'GPT 5'),
  ];
  const want = ids(rankModels(rows, 'opus 5.5'));
  assert.ok(want.length > 0);
  assert.deepEqual(ids(rankModels(rows, 'opus-5.5')), want);
  assert.deepEqual(ids(rankModels(rows, 'opus/5_5')), want);
});

test('R5 every token must match — "opus haiku" drops opus-only rows', () => {
  const rows = [
    mdl('a', 'Claude Opus 5.5'),
    mdl('b', 'Claude Haiku 4.5'),
    mdl('c', 'Claude Opus Haiku Mix'),
  ];
  assert.deepEqual(ids(rankModels(rows, 'opus haiku')), ['c']);
});

test('R6 scope limits to one providerId; an unmatched scope is empty', () => {
  const rows = [
    mdl('a', 'Shared Name', 'pa', 'Alpha'),
    mdl('b', 'Shared Name', 'pb', 'Beta'),
    mdl('c', 'Other', 'pa', 'Alpha'),
  ];
  assert.deepEqual(ids(rankModels(rows, 'shared', { scope: 'pb' })), ['b']);
  assert.deepEqual(rankModels(rows, 'shared', { scope: 'nope' }), []);
});

test('R7 an empty query returns the input order exactly', () => {
  const rows = [mdl('c', 'Gamma'), mdl('a', 'Alpha'), mdl('b', 'Beta')];
  for (const q of ['', '   ', null, undefined]) {
    const out = rankModels(rows, q);
    assert.notEqual(out, rows, 'a new array is returned');
    assert.deepEqual(ids(out), ['c', 'a', 'b']);
  }
  // pins and recents do not reorder an empty query
  assert.deepEqual(ids(rankModels(rows, '', { pins: ['a'], recents: ['b'] })), ['c', 'a', 'b']);
});

test('R8 same tier and same pinned/recent class keeps input order', () => {
  const rows = [
    mdl('z', 'Xray Alpha Zed'),
    mdl('y', 'Xray Alpha Yon'),
    mdl('x', 'Xray Alpha Ex'),
  ];
  assert.deepEqual(ids(rankModels(rows, 'alpha')), ['z', 'y', 'x']);
  assert.deepEqual(ids(rankModels(rows, 'alpha', { pins: ['x', 'z'], recents: ['y'] })), ['z', 'x', 'y']);
});

test('R9 normalizeSearchText maps separators to spaces', () => {
  assert.equal(normalizeSearchText('Claude-Opus_5.5/x:y'), 'claude opus 5 5 x y');
  assert.equal(normalizeSearchText('  Mixed--CASE__Name  '), 'mixed case name');
});

test('R10 within a tier: pinned before recent before the rest', () => {
  const rows = [
    mdl('plain', 'Match Row Plain'),
    mdl('recent', 'Match Row Recent'),
    mdl('pinned', 'Match Row Pinned'),
  ];
  const out = rankModels(rows, 'match row', { pins: ['pinned'], recents: ['recent'] });
  assert.deepEqual(ids(out), ['pinned', 'recent', 'plain']);
});

test('R11 the input array and its rows are unchanged', () => {
  const rows = [
    mdl('a', 'Claude Opus 5.5', 'pa', 'Alpha'),
    mdl('b', 'GPT Four', 'or', 'OpenRouter'),
    mdl('c', 'Claude Sonnet 5.5', 'pa', 'Alpha'),
  ];
  const before = JSON.parse(JSON.stringify(rows));
  rankModels(rows, 'opus', { scope: '', pins: ['a'], recents: ['b'] });
  rankModels(rows, '', { pins: ['a'] });
  assert.deepEqual(rows, before);
});
