// #192b1: picker recents/pins in client prefs, recorded on accepted sends.
import { mockApi, sleep, sockets } from './env.mjs';
import { installDOM } from './dom.mjs';
installDOM();
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { state } from '../lib/store.js';
import {
  RECENT_LIMIT, PREF_RECENT, PREF_PINNED,
  recentModelIds, pinnedModelIds, recordRecentModel, togglePinnedModel,
} from '../lib/model-prefs.js';

const chat = await import('../lib/chat.js');

let ws;
const sentTurns = () => ws.sent.filter((c) => c.type === 'turn.send');

function serveThread(id, { messages = [], info = {} } = {}, extra = {}) {
  mockApi({
    [`POST /api/conversations/${id}/inputs`]: [201, { data: { inputId: 'in_q', position: 1 } }],
    [`GET /api/conversations/${id}/messages`]: [200, { messages, effectiveStart: 0, total: messages.length }],
    [`GET /api/conversations/${id}/inputs`]: { data: [] },
    [`GET /api/conversations/${id}`]: { id, title: 'Thread', workspace: '', ...info },
    ...extra,
  });
}

const opened = (cmd, conversationId, turnId = 't1') =>
  ws.serve({ type: 'turn.opened', requestId: cmd.requestId, conversationId, turnId, seq: 0 });

before(() => {
  mockApi();
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.newProjectId = '';
  state.prefs = {};
  ws.sent.length = 0;
  chat.navigate('#/');
});

// ---------- the prefs helpers ----------

test('P1 recording a, b, a gives recents [a, b]', () => {
  recordRecentModel('a');
  recordRecentModel('b');
  recordRecentModel('a');
  assert.deepEqual(recentModelIds(state.prefs), ['a', 'b']);
  assert.equal(state.prefs[PREF_RECENT].length, 2);
});

test('P2 more than eight distinct ids keeps the eight newest, newest first', () => {
  for (let i = 1; i <= RECENT_LIMIT + 2; i++) recordRecentModel(`m${i}`);
  assert.deepEqual(recentModelIds(state.prefs),
    ['m10', 'm9', 'm8', 'm7', 'm6', 'm5', 'm4', 'm3']);
});

test('P3 toggle pins and unpins; other pins keep their order', () => {
  togglePinnedModel('x');
  togglePinnedModel('y');
  togglePinnedModel('z');
  assert.deepEqual(pinnedModelIds(state.prefs), ['x', 'y', 'z']);
  togglePinnedModel('y');
  assert.deepEqual(pinnedModelIds(state.prefs), ['x', 'z']);
  togglePinnedModel('y');
  assert.deepEqual(pinnedModelIds(state.prefs), ['x', 'z', 'y'], 'a re-pin appends at the end');
});

test('P4 empty or non-string ids change nothing and write nothing', () => {
  const before = state.prefs;
  recordRecentModel('');
  recordRecentModel(null);
  recordRecentModel(undefined);
  recordRecentModel(42);
  togglePinnedModel('');
  togglePinnedModel(undefined);
  togglePinnedModel(null);
  togglePinnedModel({});
  assert.equal(state.prefs, before, 'setPref was never called — prefs identity is untouched');
  assert.deepEqual(recentModelIds(state.prefs), []);
  assert.deepEqual(pinnedModelIds(state.prefs), []);
});

test('P5 malformed stored values read as empty and never throw', () => {
  assert.deepEqual(recentModelIds({ [PREF_RECENT]: 'oops' }), []);
  assert.deepEqual(recentModelIds({ [PREF_RECENT]: 42 }), []);
  assert.deepEqual(recentModelIds({ [PREF_RECENT]: { a: 1 } }), []);
  assert.deepEqual(recentModelIds({ [PREF_RECENT]: [1, 'a'] }), [], 'not an array of strings');
  assert.deepEqual(pinnedModelIds({ [PREF_PINNED]: 'oops' }), []);
  assert.deepEqual(pinnedModelIds({ [PREF_PINNED]: [null] }), []);
  assert.deepEqual(recentModelIds(undefined), []);
  assert.deepEqual(pinnedModelIds(null), []);
  // duplicates collapse on read, recents stay capped and newest-first
  assert.deepEqual(recentModelIds({ [PREF_RECENT]: ['b', 'a', 'b', 'a'] }), ['b', 'a']);
  assert.deepEqual(pinnedModelIds({ [PREF_PINNED]: ['x', 'y', 'x'] }), ['x', 'y']);
});

// ---------- the send-path hook ----------

test('P6 a send refused by the server records nothing', async () => {
  const home = chat.freshRoom();
  home.draft = '';
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'm-refused' };
  assert.equal(chat.submit(home, 'hello'), true);
  const cmd = sentTurns().at(-1);
  assert.ok(cmd, 'the turn.send went out');
  ws.serve({ type: 'error', requestId: cmd.requestId, code: 'invalid', message: 'rejected' });
  await sleep(30);
  assert.deepEqual(recentModelIds(state.prefs), [], 'a refused send leaves recents empty');
  assert.equal(home.draft, 'hello', 'the refused send restored the draft');
});

test('P7 an accepted send records the model id once — turn.send and queue post', async () => {
  // turn.send accepted by turn.opened
  const home = chat.freshRoom();
  home.draft = '';
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'm-acc' };
  assert.equal(chat.submit(home, 'hello'), true);
  const cmd = sentTurns().at(-1);
  opened(cmd, 'c_1');
  await sleep(30);
  assert.deepEqual(recentModelIds(state.prefs), ['m-acc']);

  // a second accepted send with the same model does not duplicate it
  state.prefs = {};
  const home2 = chat.freshRoom();
  home2.draft = '';
  home2.sel = { runtime: 'harness', providerId: 'p', modelId: 'm-acc' };
  assert.equal(chat.submit(home2, 'again'), true);
  opened(sentTurns().at(-1), 'c_2');
  await sleep(30);
  assert.deepEqual(recentModelIds(state.prefs), ['m-acc'], 'the same model stays one recent entry');

  // a busy room's send is the durable queue post; its 2xx is the acceptance
  state.prefs = {};
  serveThread('c_9', {
    messages: [{ id: 'm1', role: 'user', content: 'first' }],
    info: { runtime: 'harness', providerId: 'p', modelId: 'm-queue' },
  });
  chat.navigate('#/c/c_9');
  await sleep(40);
  const r = state.rooms.c_9;
  assert.equal(chat.submit(r, 'work'), true);
  opened(sentTurns().at(-1), 'c_9', 't2');
  await sleep(20);
  assert.equal(chat.isBusy(r), true);
  state.prefs = {};
  assert.equal(chat.submit(r, 'queued words'), true);
  await sleep(40);
  assert.deepEqual(recentModelIds(state.prefs), ['m-queue'], 'the accepted queue post records the room model');
});
