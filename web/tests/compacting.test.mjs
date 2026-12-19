// One compaction word and one mapping: a room folding its history reads
// "Compacting" in the list row, the room line, and the transcript status, from
// the server's `compacting` field; and a silent model step between two tool
// calls no longer ends the work group that holds them.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import * as chat from '../lib/chat.js';
import { COMPACTING, group } from '../lib/turn.js';

test('a folding room reads Compacting in the room line, queue and all', () => {
  const folding = { info: { runtime: 'harness', turnActive: true, compacting: true } };
  assert.equal(chat.roomLine(folding, 1).text, 'Compacting · 1 waiting to run', 'the held message names what it waits for');
  assert.equal(chat.roomLine(folding, 1).blind, false, 'a fold is not the blind clause');
  assert.equal(chat.roomLine(folding, null).text, 'Compacting · waiting to run');
  assert.match(chat.roomLine(folding, 0).tip, /folding its history/);
});

test('a folding room with no live view says Compacting, not Working', () => {
  assert.equal(chat.roomLine({ info: { runtime: 'harness', turnActive: true, compacting: false } }, 0).text, 'Working — no live view');
  assert.equal(chat.roomLine({ info: { runtime: 'harness', turnActive: true, compacting: true } }, 0).text, COMPACTING);
});

test('the list row and its orb title take the same word', () => {
  assert.equal(chat.rowStatus({ compacting: true, turnActive: true, runtime: 'harness' }), COMPACTING);
  assert.equal(chat.rowWorkTitle({ compacting: true, turnActive: true, runtime: 'harness' }), COMPACTING);
  assert.equal(chat.rowStatus({ turnActive: true, runtime: 'harness' }), 'Working — no live view');
  assert.equal(chat.rowWorkTitle({ turnActive: true, runtime: 'harness' }), 'Working — no live view');
});

test('a silent text between two tool calls keeps them in one work group', () => {
  const items = [
    { id: 'n', kind: 'note', msg: { role: 'user', userType: 'harness' }, text: 'context' },
    { id: 't0', kind: 'text', text: '' },
    { id: 'r', kind: 'reasoning', text: 'plan' },
    { id: 'tool', kind: 'tool', callId: 'c1' },
  ];
  const out = group(items);
  assert.equal(out.length, 1, 'the empty text ended the group');
  assert.equal(out[0].kind, 'activity');
  assert.deepEqual(out[0].items.map((x) => x.id), ['n', 'r', 'tool']);
});

test('a text with words still ends the work group', () => {
  const items = [
    { id: 'r', kind: 'reasoning', text: 'plan' },
    { id: 'says', kind: 'text', text: 'Here is the answer.' },
    { id: 'tool', kind: 'tool', callId: 'c1' },
  ];
  const out = group(items);
  assert.equal(out.length, 3, 'a non-empty reply splits the work');
  assert.equal(out[1].kind, 'text');
});

test('a withheld or heartbeat text with no words still draws its mark', () => {
  const items = [
    { id: 'r', kind: 'reasoning', text: 'plan' },
    { id: 'w', kind: 'text', text: '', withheld: true },
  ];
  assert.equal(group(items).at(-1).id, 'w', 'a withheld record keeps its row');
});
