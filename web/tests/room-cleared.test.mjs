// #529: a room emptied on the server — a /clear in another tab, or a
// fusion critic room wiped before its next review — must not leave its
// old messages on screen in a tab that has the room open. History positions
// restart at zero on a clear, so the merge can only trust a fresh page
// after checking the messages it overlaps by id, and probing the held
// tail when the page has regrown past it.
import { mockApi, sleep, sockets } from './env.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';

let ws;

const msg = (id, role = 'user') => ({ id, role, content: `content of ${id}` });
const msgs = (prefix, n, role = 'user') => Array.from({ length: n }, (_, i) => msg(`${prefix}${i + 1}`, role));

// page answers the messages route the way the server does: start may be
// negative (from the end), and the page reports the effective start and
// the room's whole total.
function page(all, call) {
  const url = new URL(call.url, 'http://localhost');
  const start = Number(url.searchParams.get('start') || 0);
  const limit = Number(url.searchParams.get('limit') || 60);
  const total = all.length;
  let effective = start < 0 ? start + total : start;
  effective = Math.max(0, Math.min(effective, total));
  const end = Math.min(effective + limit, total);
  return { messages: all.slice(effective, end), effectiveStart: effective, total };
}

// serveRoom wires one conversation whose message list `get` returns at
// call time, so a test can clear and rewrite it between reads.
function serveRoom(id, get, extra = {}) {
  mockApi({
    [`GET /api/conversations/${id}/messages`]: (call) => page(get(), call),
    [`GET /api/conversations/${id}`]: { id, title: 'Thread', workspace: '' },
    ...extra,
  });
}

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const ids = (r) => r.messages.map((m) => m.id);

before(() => {
  mockApi({});
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.newProjectId = '';
  ws.sent.length = 0;
  chat.navigate('#/');
});

async function openRoom(id, get) {
  serveRoom(id, get);
  chat.navigate(`#/c/${id}`);
  await until(() => state.rooms[id]?.messages.length > 0, `${id} never loaded its history`);
  return state.rooms[id];
}

test('a room cleared in another tab drops the messages it held', async () => {
  let all = msgs('old', 5);
  const r = await openRoom('c_clear', () => all);
  assert.deepEqual(ids(r), ['old1', 'old2', 'old3', 'old4', 'old5']);

  all = msgs('new', 2);
  ws.serve({ type: 'conversation.activity', conversationId: 'c_clear', turnId: 't9', payload: { state: 'message' } });
  await until(() => ids(r).join() === 'new1,new2', `stale messages survived the clear: ${ids(r)}`);
  assert.equal(r.hist.total, 2);
});

test('a rewrite that keeps the same count still replaces, not merges', async () => {
  let all = msgs('old', 5);
  const r = await openRoom('c_same', () => all);

  // The clear emptied the room and five new messages landed before this
  // tab read again: positions and total look unchanged, only the ids say
  // the held messages are gone.
  all = msgs('new', 5);
  await chat.loadHistory(r, { force: true });
  assert.deepEqual(ids(r), ['new1', 'new2', 'new3', 'new4', 'new5'],
    'the fresh page merged by id and kept the cleared room\'s ghosts');
});

test('a room regrown past the held range before the read drops the stale prefix', async () => {
  let all = msgs('old', 3);
  const r = await openRoom('c_regrow', () => all);

  // The clear emptied the room and enough new messages landed that the
  // newest page's start sits past the last held position, so no position
  // overlaps: only the probe at the held tail can tell the rewrite from a
  // plain append. Sixty-three messages put effectiveStart at 3.
  all = msgs('new', 63);
  await chat.loadHistory(r, { force: true });
  assert.equal(r.messages.length, 60, 'the room did not settle on the newest page');
  assert.equal(ids(r)[0], 'new4', `the page starts at new4, got ${ids(r)[0]}`);
  assert.ok(!ids(r).includes('old1'), 'a cleared message survived the regrow');
});

test('a genuine append still merges without re-reading or duplicating', async () => {
  let all = msgs('old', 3);
  const r = await openRoom('c_append', () => all);

  all = [...msgs('old', 3), ...msgs('add', 5)];
  await chat.loadHistory(r, { force: true });
  assert.deepEqual(ids(r), ['old1', 'old2', 'old3', 'add1', 'add2', 'add3', 'add4', 'add5'],
    'an append produced a hole or a duplicate');
});
