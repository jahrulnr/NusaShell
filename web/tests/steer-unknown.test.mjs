// outcome_unknown is not a refusal: the steer stays on the tray in its
// non-sendable unknown state — the words, references, files, and inputId
// preserved — while the queue and history refresh decide what the record
// became. No draft restore, no queue post, no resend. A post-terminal
// ack's disposition drops the tray row the same way: refreshes show where
// the input landed.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';

let ws;
const inputCalls = () => calls.filter((c) => c.method === 'POST' && /\/inputs$/.test(c.url));
const inputReads = () => calls.filter((c) => c.method === 'GET' && /\/inputs$/.test(c.url));
const historyReads = () => calls.filter((c) => c.method === 'GET' && /\/messages(\?|$)/.test(c.url));

function serveRoom(id) {
  mockApi({
    [`GET /api/conversations/${id}/inputs`]: { data: [] },
    [`GET /api/conversations/${id}/messages`]: { messages: [], effectiveStart: 0, total: 0 },
    [`GET /api/conversations/${id}`]: { id, title: 'Thread' },
  });
}

function liveRoom(id) {
  const r = chat.room(id);
  r.id = r.key || id;
  r.draft = '';
  r.live = { turnId: 't1', kind: 'send', terminal: false, steerable: true };
  r.queueState = { waiting: 1, held: null };
  return r;
}

function submitSteer(r, text = 'steer words') {
  assert.equal(chat.submit(r, text, [], [], 't1'), true);
  const cmd = ws.sent.filter((c) => c.type === 'turn.steer').at(-1);
  assert.ok(cmd, 'the steer command went out');
  return cmd.requestId;
}

before(() => {
  mockApi();
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  ws.sent.length = 0;
  calls.length = 0;
  chat.navigate('#/');
});

test('outcome_unknown keeps the steer non-sendable on the tray and refreshes — never a draft or a queue post', async () => {
  const r = liveRoom('c_unknown');
  serveRoom(r.id);
  const inputId = submitSteer(r, 'maybe delivered');
  assert.equal(r.steers.length, 1);
  assert.equal(r.steers[0].state, 'sending');

  ws.serve({
    type: 'error', requestId: inputId, code: 'outcome_unknown',
    message: 'Could not confirm whether the steering input was accepted.',
    conversationId: r.id, turnId: 't1',
  });
  await sleep(30);

  assert.equal(r.steers.length, 1, 'the row stays — the outcome is unproven');
  assert.equal(r.steers[0].state, 'unknown');
  assert.equal(r.steers[0].inputId, inputId, 'the inputId is preserved for reconciliation');
  assert.equal(r.steers[0].text, 'maybe delivered');
  assert.equal(r.draft, '', 'no draft restore — the words are not offered as ready-to-send');
  assert.equal(inputCalls().length, 0, 'no queue fallback post');
  assert.ok(inputReads().length > 0, 'the accepted-input queue refreshed');
  assert.ok(historyReads().length > 0, 'history refreshed');
  assert.equal(ws.sent.filter((c) => c.type === 'turn.steer').length, 1, 'nothing resent');
});

test('a post-terminal steer_ack with disposition drops the tray row and refreshes — no draft, no resend', async () => {
  const r = liveRoom('c_late');
  serveRoom(r.id);
  const inputId = submitSteer(r, 'queued behind');
  assert.equal(r.steers[0].state, 'sending');

  ws.serve({
    type: 'turn.steer_ack', requestId: inputId,
    conversationId: r.id, turnId: 't1',
    payload: { inputId, disposition: 'queued' },
  });
  await sleep(30);

  assert.deepEqual(r.steers, [], 'the old turn’s tray row is gone');
  assert.equal(r.draft, '', 'no draft restore');
  assert.equal(inputCalls().length, 0, 'no queue post — the server already holds it');
  assert.ok(inputReads().length > 0, 'the queue refresh shows where it landed');
  assert.ok(historyReads().length > 0, 'history refresh shows the persisted line');
  assert.equal(ws.sent.filter((c) => c.type === 'turn.steer').length, 1, 'no second send');
});

test('a live steer_ack without disposition still marks the row pending', async () => {
  const r = liveRoom('c_live');
  const inputId = submitSteer(r, 'live words');

  ws.serve({
    type: 'turn.steer_ack', requestId: inputId,
    conversationId: r.id, turnId: 't1',
    payload: { inputId },
  });
  await sleep(30);

  assert.equal(r.steers.length, 1);
  assert.equal(r.steers[0].state, 'pending', 'the journaled-state ack keeps the tray row waiting on the fold');
});
