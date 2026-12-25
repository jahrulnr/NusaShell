// One compaction word and one mapping: a room folding its history reads
// "Compacting" in the list row, the room line, and the transcript status, from
// the server's `compacting` field; and a silent model step between two tool
// calls no longer ends the work group that holds them.
import './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import * as chat from '../lib/chat.js';
import { COMPACTING, group } from '../lib/turn.js';
import { installDOM, doc } from './dom.mjs';
installDOM();

const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { Transcript } = await import('../components/transcript.js');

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

// The mount pattern from web/tests/context-note-fold.test.mjs: one room over
// its stored messages, rendered through the real Transcript.
const roomForTranscript = (messages) => ({
  id: 'c_1', key: 'c_1', messages, live: null, pendingOpen: null, settling: false, failed: null,
  hist: { status: 'ready', more: false, earlierError: null, loadingEarlier: false },
  sel: { workspace: '' }, info: { workspace: '' },
});

test('the compacted block carries the transcript row gap as its bottom margin', () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const scroller = { current: doc.createElement('div') };
  render(html`<${Transcript} room=${roomForTranscript([
    { id: 'u1', role: 'user', content: 'Do the thing' },
    { id: 'a1', role: 'assistant', content: 'Done.' },
    { id: 'c1', role: 'user', userType: 'compaction', content: '[COMPACTION CHECKPOINT]\n\n…summary…' },
    { id: 'u2', role: 'user', content: 'What next?' },
  ])} scroller=${scroller} />`, host);
  try {
    const details = [...host.querySelectorAll('details')]
      .find((d) => d.querySelector('summary')?.textContent.includes('Compacted'));
    assert.ok(details, 'the checkpoint divider did not render');
    // mb-4 is the same 1rem the transcript's gap-4 puts between sibling rows.
    assert.ok(details.classList.contains('mb-4'), 'the compacted block has no bottom margin');
  } finally {
    render(null, host);
    host.remove();
  }
});
