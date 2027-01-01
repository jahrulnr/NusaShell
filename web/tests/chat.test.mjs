// The controller against a scripted server: real chat.js, real store and
// turn projection, a fake socket and fetch.
import { calls, mockApi, sleep, sockets, fireEvent } from './env.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { dismissToast, emitCount, state, subscribe } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { queuedFor, queuedNote } from '../lib/queued.js';
import { historyItems, liveHistory, liveSegments, newTurn } from '../lib/turn.js';

let ws;
const sentTurns = () => ws.sent.filter((c) => c.type === 'turn.send');
// inputCalls are the durable-queue POSTs this tab made — the queue is the
// server's, so "queued" in these tests means this request went out.
const inputCalls = () => calls.filter((c) => c.method === 'POST' && /\/inputs$/.test(c.url));

// serveThread answers the reads a thread view makes for id. The durable
// queue's POST answers 201 by default — a busy-room submit is a queue post
// now, and tests about its refusals override the route themselves.
function serveThread(id, { infoFails = 0, messages = [], info = {} } = {}, extra = {}) {
  let infoCalls = 0;
  mockApi({
    // Built-ins first: routes match by prefix, so a generic extra like
    // 'GET /api/conversations' must not shadow this room's own reads.
    [`POST /api/conversations/${id}/inputs`]: [201, { data: { inputId: 'in_q', position: 1 } }],
    [`GET /api/conversations/${id}/messages`]: () => [200, { messages, effectiveStart: 0, total: messages.length }],
    [`GET /api/conversations/${id}`]: () => (++infoCalls <= infoFails ? [404, { code: 'not_found', detail: 'no such thread' }] : { id, title: 'Thread', workspace: '', ...info }),
    ...extra,
  });
}

// firstSend types into the home composer and sends.
function firstSend(text, sel = { runtime: 'harness', providerId: 'p', modelId: 'm' }) {
  const home = chat.freshRoom();
  home.draft = '';
  home.sel = sel;
  assert.equal(chat.submit(home, text), true);
  return sentTurns().at(-1);
}

// reconnect drops the socket and opens the next one once it exists. The wait is
// on the socket, not on a clock: the backoff jitters, so a fixed sleep would
// sometimes open nothing and leave a timer to fire in the next test.
async function reconnect(code) {
  const was = ws;
  ws.onclose(code == null ? undefined : { code });
  for (let i = 0; i < 60 && sockets.at(-1) === was; i++) await sleep(50);
  ws = sockets.at(-1);
  assert.notEqual(ws, was, 'a reconnect opens a new socket');
  ws.open();
  await sleep(30);
}

const opened = (cmd, conversationId, turnId = 't1', payload) =>
  ws.serve({ type: 'turn.opened', requestId: cmd.requestId, conversationId, turnId, seq: 0, ...(payload ? { payload } : {}) });
const terminal = (cmd, type, conversationId, payload, turnId = 't1') =>
  ws.serve({ type, requestId: cmd.requestId, conversationId, turnId, seq: 1, payload });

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
  ws.sent.length = 0;
  chat.navigate('#/');
});

test('a first send goes out from the home view with the chosen model', () => {
  const cmd = firstSend('hello');
  assert.equal(cmd.conversationId, null);
  assert.deepEqual([cmd.payload.content, cmd.payload.providerId, cmd.payload.modelId], ['hello', 'p', 'm']);
});

test('an empty draft with no files is not sendable', () => {
  const home = chat.freshRoom();
  assert.equal(chat.submit(home, ''), false);
  assert.equal(sentTurns().length, 0);
  assert.equal(inputCalls().length, 0);
});

test('a first send without a model asks for one and sends nothing', () => {
  state.prefs = { ...state.prefs, lastModel: undefined };
  const home = chat.freshRoom();
  assert.equal(chat.submit(home, 'hello'), false);
  assert.equal(sentTurns().length, 0);
  assert.equal(state.toasts.at(-1).kind, 'error');
});

test('the thread opens when the server mints it, and the home composer is empty again', async () => {
  serveThread('c_1');
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  await sleep(20);
  assert.equal(location.hash, '#/c/c_1');
  assert.equal(state.rooms.c_1.live.userText, 'hello');
  assert.equal(chat.freshRoom().draft, '');
  assert.equal(chat.isBusy(state.rooms.c_1), true);
});

test('a finished first turn reads the thread and settles', async () => {
  serveThread('c_1', { messages: [{ id: 'm1', role: 'user', content: 'hello' }] });
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  terminal(cmd, 'turn.completed', 'c_1', { userMessagePersisted: true });
  await sleep(40);
  const r = state.rooms.c_1;
  assert.equal(r.live, null);
  assert.equal(r.minted, null);
  assert.equal(r.infoStatus, 'ready');
  assert.equal(r.messages.length, 1);
  assert.equal(location.hash, '#/c/c_1');
});

// drawnCopies counts how many times the transcript would draw a text —
// history rows through liveHistory, the live turn's own bubble and segments
// through liveSegments: the same merge Transcript runs before it renders.
const drawnCopies = (r, text) => {
  const hist = liveHistory(historyItems(r.messages), r.live);
  const liveItems = liveSegments(r.live, hist);
  const moved = new Set(liveItems.filter((x) => x.kind === 'user' || x.kind === 'event').map((x) => x.id));
  let n = r.live?.userText === text ? 1 : 0;
  for (const x of hist) {
    if (x.kind === 'user' && moved.has(x.id)) continue;
    if ((x.kind === 'user' && x.msg?.content === text) || (x.kind === 'text' && x.text === text)) n++;
  }
  for (const x of liveItems) if (x.kind === 'text' && x.text === text) n++;
  return n;
};

const settledPage = {
  messages: [
    { id: 'u1', role: 'user', content: 'hello' },
    { id: 'a1', role: 'assistant', content: 'hi there' },
  ],
  effectiveStart: 0, total: 2,
};

test('a terminal refresh never paints the finished turn in live and history at once', async () => {
  const held = deferred();
  let infoCalls = 0;
  mockApi({
    'POST /api/conversations/c_1/inputs': [201, { data: { inputId: 'in_q', position: 1 } }],
    'GET /api/conversations/c_1/messages': () => [200, settledPage],
    'GET /api/conversations/c_1': async () => {
      if (++infoCalls === 1) return { id: 'c_1', title: 'Thread', workspace: '' };
      await held.promise;
      return { id: 'c_1', title: 'Thread', workspace: '' };
    },
  });
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  await sleep(20);
  const r = state.rooms.c_1;
  ws.serve({ type: 'turn.delta', conversationId: 'c_1', turnId: 't1', seq: 1, payload: { text: 'hi there' } });
  await sleep(10);
  // The room-record read is the slow half of the terminal refresh: history
  // lands and emits while it is still held. Every flush in that window must
  // already show the turn once — the live copy retires with the history
  // publish, not after the whole refresh settles.
  let user = 0; let asst = 0;
  const stop = subscribe(() => {
    user = Math.max(user, drawnCopies(r, 'hello'));
    asst = Math.max(asst, drawnCopies(r, 'hi there'));
  });
  ws.serve({ type: 'turn.completed', requestId: cmd.requestId, conversationId: 'c_1', turnId: 't1', seq: 2, payload: { userMessagePersisted: true } });
  await sleep(60);
  stop();
  held.resolve();
  await sleep(60);
  assert.equal(user, 1, 'the user line painted twice while history refreshed');
  assert.equal(asst, 1, 'the reply painted twice while history refreshed');
  assert.equal(r.live, null);
  assert.equal(r.settling, false);
  assert.equal(drawnCopies(r, 'hello'), 1);
  assert.equal(drawnCopies(r, 'hi there'), 1);
});

test('a delayed history refresh keeps the live pair until the page lands', async () => {
  const held = deferred();
  mockApi({
    'POST /api/conversations/c_1/inputs': [201, { data: { inputId: 'in_q', position: 1 } }],
    'GET /api/conversations/c_1/messages': async () => {
      await held.promise;
      return [200, settledPage];
    },
    'GET /api/conversations/c_1': { id: 'c_1', title: 'Thread', workspace: '' },
  });
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  await sleep(20);
  const r = state.rooms.c_1;
  ws.serve({ type: 'turn.delta', conversationId: 'c_1', turnId: 't1', seq: 1, payload: { text: 'hi there' } });
  ws.serve({ type: 'turn.completed', requestId: cmd.requestId, conversationId: 'c_1', turnId: 't1', seq: 2, payload: { userMessagePersisted: true } });
  await sleep(50);
  assert.ok(r.live?.terminal, 'the live turn must stay mounted while history is held');
  assert.equal(r.messages.length, 0);
  assert.equal(drawnCopies(r, 'hello'), 1, 'the live pair is the only copy before history lands');
  assert.equal(drawnCopies(r, 'hi there'), 1);
  held.resolve();
  await sleep(80);
  assert.equal(r.live, null);
  assert.equal(drawnCopies(r, 'hello'), 1);
  assert.equal(drawnCopies(r, 'hi there'), 1);
});

test('a failed history refresh keeps the terminal live transcript', async () => {
  let fail = true;
  mockApi({
    'POST /api/conversations/c_1/inputs': [201, { data: { inputId: 'in_q', position: 1 } }],
    'GET /api/conversations/c_1/messages': () => fail
      ? [500, { code: 'internal', detail: 'boom' }]
      : [200, settledPage],
    'GET /api/conversations/c_1': { id: 'c_1', title: 'Thread', workspace: '' },
  });
  const cmd = firstSend('hello', { runtime: 'agent', agentId: 'fake' });
  opened(cmd, 'c_1');
  await sleep(20);
  const r = state.rooms.c_1;
  ws.serve({ type: 'turn.delta', conversationId: 'c_1', turnId: 't1', seq: 1, payload: { text: 'hi there' } });
  ws.serve({ type: 'turn.failed', requestId: cmd.requestId, conversationId: 'c_1', turnId: 't1', seq: 2, payload: { status: 502, code: 'upstream_error', message: 'overloaded', userMessagePersisted: true } });
  await sleep(60);
  assert.ok(r.live?.terminal, 'the live transcript is retained when history cannot be read');
  assert.equal(r.hist.status, 'error');
  assert.ok(r.hist.error);
  assert.equal(chat.roomBusy(r), true, 'the composer stays in queue mode on the terminal copy');
  assert.equal(drawnCopies(r, 'hello'), 1);
  assert.equal(drawnCopies(r, 'hi there'), 1);
  // A reconnect re-opens the room: its owed history read lands and retires
  // the terminal live copy in the same publish — history then holds the turn.
  fail = false;
  await reconnect(1006);
  await sleep(60);
  assert.equal(r.live, null);
  assert.equal(r.settleLive, null);
  assert.equal(r.hist.status, 'ready');
  assert.equal(chat.roomBusy(r), false);
  assert.equal(drawnCopies(r, 'hello'), 1);
  assert.equal(drawnCopies(r, 'hi there'), 1);
  // Caught up, a follow-up is an ordinary send — a turn.send frame, never
  // a queue post.
  assert.equal(chat.submit(r, 'follow-up'), true);
  const follow = sentTurns().at(-1);
  assert.equal(follow.conversationId, 'c_1');
  assert.deepEqual(follow.payload, { content: 'follow-up', agentId: 'fake' });
  assert.equal(inputCalls().length, 0);
});

test('a newer live turn is not retired by the settling refresh', async () => {
  const held = deferred();
  mockApi({
    'POST /api/conversations/c_1/inputs': [201, { data: { inputId: 'in_q', position: 1 } }],
    'GET /api/conversations/c_1/messages': async () => {
      await held.promise;
      return [200, settledPage];
    },
    'GET /api/conversations/c_1': { id: 'c_1', title: 'Thread', workspace: '' },
  });
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  await sleep(20);
  const r = state.rooms.c_1;
  ws.serve({ type: 'turn.completed', requestId: cmd.requestId, conversationId: 'c_1', turnId: 't1', seq: 1, payload: { userMessagePersisted: true } });
  await sleep(30);
  assert.ok(r.live, 'the settling turn is still mounted while history is held');
  // A newer turn opened before the refresh landed is a different live turn:
  // neither the history publish nor the refresh tail may clear it.
  r.live = newTurn({ turnId: 't2', conversationId: 'c_1', kind: 'send' });
  held.resolve();
  await sleep(80);
  assert.equal(r.live?.turnId, 't2', 'the settling refresh cleared a newer live turn');
  assert.equal(r.settleLive, null);
});

// infoReads counts the room-record GETs — the read a stream frame or the
// terminal owes is told apart from the ones the open itself made.
const infoReads = (id) => calls.filter((c) => c.method === 'GET' && c.url === `/api/conversations/${id}`).length;

// unsavedThread answers every info read 404 until persisted flips — the
// record the worker has not written yet, however many reads race it.
function unsavedThread(id) {
  const gate = { persisted: false };
  mockApi({
    [`POST /api/conversations/${id}/inputs`]: [201, { data: { inputId: 'in_q', position: 1 } }],
    [`GET /api/conversations/${id}/messages`]: () => [200, { messages: [], effectiveStart: 0, total: 0 }],
    [`GET /api/conversations/${id}`]: () => gate.persisted
      ? { id, title: 'Thread', workspace: '' }
      : [404, { code: 'not_found', detail: 'no such thread' }],
  });
  return gate;
}

const deferred = () => {
  let resolve;
  const promise = new Promise((res) => { resolve = res; });
  return { promise, resolve };
};

test('a minted room whose record is still saving never reports itself missing', async () => {
  const gate = unsavedThread('c_1');
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  await sleep(20);
  assert.equal(state.rooms.c_1.infoStatus, 'loading');
  assert.notEqual(state.rooms.c_1.infoStatus, 'notfound');
  // The first streamed frame owes a fresh info read; the record still is
  // not there, so the room stays loading rather than reporting missing.
  const before = infoReads('c_1');
  ws.serve({ type: 'turn.delta', conversationId: 'c_1', turnId: 't1', seq: 1, payload: { text: 'Hi' } });
  await sleep(20);
  assert.ok(infoReads('c_1') > before, 'the first stream frame did not re-read the room');
  assert.equal(state.rooms.c_1.infoStatus, 'loading');
  // Once the record lands, the terminal refresh resolves it. The delta
  // took seq 1, so the terminal carries seq 2 — applyFrame drops a replay.
  gate.persisted = true;
  ws.serve({ type: 'turn.completed', requestId: cmd.requestId, conversationId: 'c_1', turnId: 't1', seq: 2, payload: { userMessagePersisted: true } });
  await sleep(40);
  assert.equal(state.rooms.c_1.infoStatus, 'ready');
  assert.equal(state.rooms.c_1.infoPending, false);
});

test('a first send whose record never lands reports the room missing at terminal', async () => {
  unsavedThread('c_1');
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  await sleep(20);
  assert.equal(state.rooms.c_1.infoStatus, 'loading');
  terminal(cmd, 'turn.completed', 'c_1', { userMessagePersisted: true });
  await sleep(40);
  assert.equal(state.rooms.c_1.infoStatus, 'notfound');
  assert.equal(state.rooms.c_1.infoPending, false);
});

test('a directly opened room that answers 404 still reports itself missing', async () => {
  serveThread('c_gone', { infoFails: 99 });
  chat.navigate('#/c/c_gone');
  await sleep(30);
  assert.equal(state.rooms.c_gone.infoStatus, 'notfound');
});

test('a pending first send does not leak its missing answer into the next room', async () => {
  serveThread('c_1', { infoFails: 99 });
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  await sleep(10);
  assert.equal(state.rooms.c_1.infoStatus, 'loading');
  // Leave mid-admission, then open a room that is really gone: its own
  // read knows nothing of the pending one.
  chat.navigate('#/');
  serveThread('c_gone', { infoFails: 99 });
  chat.navigate('#/c/c_gone');
  await sleep(30);
  assert.equal(state.rooms.c_gone.infoStatus, 'notfound');
});

// lateReadThread holds the first info GET until released, then answers it
// 404; every read after that is the route's own answer.
function lateReadThread(id, after) {
  const held = deferred();
  let infoCalls = 0;
  mockApi({
    [`POST /api/conversations/${id}/inputs`]: [201, { data: { inputId: 'in_q', position: 1 } }],
    [`GET /api/conversations/${id}/messages`]: () => [200, { messages: [], effectiveStart: 0, total: 0 }],
    [`GET /api/conversations/${id}`]: async () => {
      if (++infoCalls === 1) {
        await held.promise;
        return [404, { code: 'not_found', detail: 'no such thread' }];
      }
      return typeof after === 'function' ? after() : after;
    },
  });
  return held;
}

test('a late 404 from an admission-started info read never marks the minted room missing', async () => {
  const held = lateReadThread('c_1', { id: 'c_1', title: 'Thread', workspace: '' });
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  await sleep(20);
  const r = state.rooms.c_1;
  // Record every infoStatus the room takes from here on: the held read's
  // 404 lands after the terminal already cleared the pending flag, and it
  // must still read as pending because the request started during admission.
  const seen = [];
  let cur = r.infoStatus;
  Object.defineProperty(r, 'infoStatus', {
    configurable: true, enumerable: true,
    get: () => cur,
    set: (v) => { seen.push(v); cur = v; },
  });
  terminal(cmd, 'turn.completed', 'c_1', { userMessagePersisted: true });
  await sleep(20);
  held.resolve();
  await sleep(60);
  assert.ok(!seen.includes('notfound'), `infoStatus took notfound: ${seen}`);
  assert.equal(r.infoStatus, 'ready');
  assert.equal(r.infoPending, false);
  assert.equal(r.live, null);
});

test('a post-terminal 404 is still authoritative even when the admission read was late', async () => {
  const held = lateReadThread('c_1', () => [404, { code: 'not_found', detail: 'no such thread' }]);
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  await sleep(20);
  terminal(cmd, 'turn.completed', 'c_1', { userMessagePersisted: true });
  await sleep(20);
  held.resolve();
  await sleep(60);
  // The retry the terminal's refresh queued started after the flag cleared,
  // so its 404 is the authoritative missing answer.
  assert.equal(state.rooms.c_1.infoStatus, 'notfound');
  assert.equal(state.rooms.c_1.infoPending, false);
});

test('a first message the server never saved returns to the home composer', async () => {
  serveThread('c_1', { infoFails: 99 });
  state.newProjectId = 'proj1';
  const cmd = firstSend('hello', { runtime: 'harness', providerId: 'p', modelId: 'missing' });
  opened(cmd, 'c_1');
  await sleep(10);
  assert.equal(location.hash, '#/c/c_1');
  assert.equal(state.newProjectId, '');
  terminal(cmd, 'turn.failed', 'c_1', { status: 404, code: 'not_found', message: 'model missing not found', userMessagePersisted: false });
  await sleep(300);
  const home = chat.freshRoom();
  assert.equal(location.hash, '#/');
  assert.equal(state.rooms.c_1, undefined);
  assert.equal(home.draft, 'hello');
  assert.deepEqual([home.sel.providerId, home.sel.modelId], ['p', 'missing']);
  assert.equal(state.newProjectId, 'proj1');
  assert.deepEqual([state.toasts.at(-1).kind, state.toasts.at(-1).message], ['error', 'model missing not found']);
  assert.equal(chat.isBusy(home), false);
});

test('a first send carries the draft browser id, and the thread it opens keeps that id', async () => {
  serveThread('c_bx', { infoFails: 99 });
  chat.freshRoom().draftBrowserId = 'c_bx';
  const cmd = firstSend('hello');
  assert.equal(cmd.conversationId, 'c_bx');
  opened(cmd, 'c_bx');
  await sleep(10);
  const r = state.rooms.c_bx;
  assert.equal(r.id, 'c_bx');
  assert.equal(r.draftBrowserId, '');
  assert.equal(r.minted.browserId, 'c_bx');
  assert.equal(chat.freshRoom().draftBrowserId, undefined);
});

test('a first message the server never saved returns its browser id and pane to the home composer', async () => {
  serveThread('c_bx', { infoFails: 99 });
  chat.freshRoom().draftBrowserId = 'c_bx';
  const cmd = firstSend('hello');
  opened(cmd, 'c_bx');
  await sleep(10);
  state.rooms.c_bx.pane = 'browser';
  terminal(cmd, 'turn.failed', 'c_bx', { status: 404, code: 'not_found', message: 'model missing not found', userMessagePersisted: false });
  await sleep(300);
  const home = chat.freshRoom();
  assert.equal(state.rooms.c_bx, undefined);
  assert.equal(home.draftBrowserId, 'c_bx');
  assert.equal(home.pane, 'browser');
});

test('a first message canceled before it was saved comes back without an error toast', async () => {
  serveThread('c_1', { infoFails: 99 });
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  terminal(cmd, 'turn.failed', 'c_1', { status: 408, code: 'canceled', message: 'send canceled', userMessagePersisted: false });
  await sleep(300);
  assert.equal(chat.freshRoom().draft, 'hello');
  assert.equal(location.hash, '#/');
  assert.equal(state.toasts.filter((t) => t.kind === 'error').length, 0);
});

test('a first turn that fails after the message was saved stays on its thread with the failure', async () => {
  serveThread('c_1', { messages: [{ id: 'm1', role: 'user', content: 'hello' }] });
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  terminal(cmd, 'turn.failed', 'c_1', { status: 502, code: 'upstream', message: 'upstream down', userMessagePersisted: true });
  await sleep(40);
  const r = state.rooms.c_1;
  assert.equal(location.hash, '#/c/c_1');
  assert.deepEqual([r.failed.status, r.failed.message], [502, 'upstream down']);
  assert.equal(chat.freshRoom().draft, '');
  assert.equal(r.draft, '');
});

test('a later message an existing thread did not save comes back to that thread\'s draft', async () => {
  serveThread('c_2', { messages: [{ id: 'm1', role: 'user', content: 'first' }] });
  chat.navigate('#/c/c_2');
  await sleep(30);
  const r = state.rooms.c_2;
  assert.equal(chat.submit(r, 'again'), true);
  const cmd = sentTurns().at(-1);
  assert.equal(cmd.conversationId, 'c_2');
  opened(cmd, 'c_2', 't2');
  terminal(cmd, 'turn.failed', 'c_2', { status: 400, code: 'invalid', message: 'rejected', userMessagePersisted: false }, 't2');
  await sleep(40);
  assert.equal(location.hash, '#/c/c_2');
  assert.equal(r.draft, 'again');
  // the prompt never landed, so there is no turn to report: the draft is back
  // and the reason is said once, without a failure card offering a retry
  assert.equal(r.failed, null);
  assert.match(state.toasts.at(-1)?.message || '', /rejected/);
});

test('a command the server rejects outright gives the text back and says why', async () => {
  const cmd = firstSend('hello');
  ws.serve({ type: 'error', requestId: cmd.requestId, code: 'queue_full', message: 'too many active turns' });
  const home = chat.freshRoom();
  assert.equal(home.draft, 'hello');
  assert.equal(chat.isBusy(home), false);
  assert.equal(state.toasts.at(-1).message, 'too many active turns');
});

test('a message sent while the socket is down is kept and not queued as sent', () => {
  ws.readyState = 0;
  const home = chat.freshRoom();
  home.draft = '';
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'm' };
  assert.equal(chat.submit(home, 'hello'), false);
  assert.equal(chat.isBusy(home), false);
  assert.match(state.toasts.at(-1).message, /Not connected/);
  ws.readyState = 1;
});

test('the project a new thread is aimed at rides the first send only', () => {
  state.newProjectId = 'proj1';
  const cmd = firstSend('hello');
  assert.equal(cmd.payload.projectId, 'proj1');
});

test('streamed deltas build the live turn and a completed frame ends it', async () => {
  serveThread('c_1');
  const cmd = firstSend('hello');
  opened(cmd, 'c_1');
  ws.serve({ type: 'turn.delta', conversationId: 'c_1', turnId: 't1', seq: 1, payload: { text: 'Hi ' } });
  ws.serve({ type: 'turn.delta', conversationId: 'c_1', turnId: 't1', seq: 2, payload: { text: 'there' } });
  assert.equal(state.rooms.c_1.live.segments[0].text, 'Hi there');
  ws.serve({ type: 'turn.completed', requestId: cmd.requestId, conversationId: 'c_1', turnId: 't1', seq: 3, payload: { userMessagePersisted: true } });
  await sleep(40);
  assert.equal(state.rooms.c_1.live, null);
});

test('a turn relayed from another thread keeps the answer above it, then shows the prompt the stream never carries', async () => {
  const messages = [
    { id: 'm1', role: 'user', content: 'kalo di windows harusnya X:/ ga sih?' },
    { id: 'm2', role: 'assistant', content: 'Betul — C:\\ cuma contoh.' },
  ];
  serveThread('c_1', { messages });
  chat.navigate('#/c/c_1');
  await sleep(40);
  const r = state.rooms.c_1;
  // Another thread (or a chat, or another browser) starts a turn here: this
  // tab never sent it and has no prompt of its own.
  ws.serve({ type: 'conversation.activity', conversationId: 'c_1', turnId: 't9', payload: { state: 'opened', kind: 'send', requestId: 'req-relay' } });
  ws.serve({ type: 'turn.opened', conversationId: 'c_1', turnId: 't9', seq: 0, payload: { startedAt: Date.now() } });
  await sleep(20);
  assert.equal(r.live.adopted, true);
  assert.ok(!r.live.userText);
  // The prompt is written just after the turn opens, so until this tab has
  // it, history still ends with the previous answer — which the transcript
  // must keep, not trim at the last prompt it happens to hold.
  let shown = liveHistory(historyItems(r.messages), r.live);
  assert.deepEqual(shown.map((x) => x.kind), ['user', 'text']);
  assert.equal(shown[1].text, 'Betul — C:\\ cuma contoh.');
  assert.equal(r.messages.some((m) => m.id === 'm3'), false);
  messages.push({ id: 'm3', role: 'user', content: '[From thread @lynx Riset (c_9)]\n\nGuard workspace' });
  ws.serve({ type: 'turn.delta', conversationId: 'c_1', turnId: 't9', seq: 1, payload: { text: 'Betul' } });
  await sleep(40);
  // The first streamed frame proves the write landed: the prompt joins the
  // transcript above the live output, and the answer above it is untouched.
  shown = liveHistory(historyItems(r.messages), r.live);
  assert.deepEqual(shown.map((x) => x.kind), ['user', 'text', 'user']);
  assert.equal(shown[2].msg.id, 'm3');
  assert.deepEqual(r.live.segments.map((s) => s.text), ['Betul']);
  ws.serve({ type: 'turn.completed', requestId: 'req-relay', conversationId: 'c_1', turnId: 't9', seq: 2, payload: { userMessagePersisted: true } });
  await sleep(40);
  assert.equal(r.live, null);
  assert.deepEqual(r.messages.map((m) => m.id), ['m1', 'm2', 'm3']);
});

// ---------- the model picked while a turn runs ----------

const pick = { runtime: 'harness', providerId: 'p', modelId: 'm' };
const patches = () => calls.filter((c) => c.method === 'PATCH');
const contextReads = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/context'));

// openBusyThread opens c_1 and starts a turn on it, leaving the turn running.
async function openBusyThread(extra = {}, info = {}) {
  state.prefs = { ...state.prefs, lastModel: pick };
  serveThread('c_1', { messages: [{ id: 'm1', role: 'user', content: 'first' }], info }, {
    'PATCH /api/conversations/c_1': (call) => ({ id: 'c_1', title: 'Thread', runtime: call.body.agentId ? 'agent' : 'harness', ...call.body }),
    'GET /api/context': { estimate: 50_000, total: 1_000_000 },
    ...extra,
  });
  chat.navigate('#/c/c_1');
  await sleep(40);
  const r = state.rooms.c_1;
  assert.equal(chat.submit(r, 'work'), true);
  const cmd = sentTurns().at(-1);
  opened(cmd, 'c_1', 't2', { steerable: true });
  await sleep(10);
  assert.equal(chat.isBusy(r), true);
  return { r, cmd };
}

test('a model picked on an idle room shows the new binding — no pending, no marker', async () => {
  // The same pick with no turn running is applied, not parked: the answer
  // is 200 with the record already bound to it. Nothing waits, so nothing
  // may carry a "next turn" marker.
  const info = { runtime: 'harness', providerId: 'p', modelId: 'm' };
  serveThread('c_1', { messages: [{ id: 'm1', role: 'user', content: 'first' }], info }, {
    'PATCH /api/conversations/c_1': (call) => ({ id: 'c_1', title: 'Thread', runtime: call.body.agentId ? 'agent' : 'harness', ...call.body }),
    'GET /api/context': { estimate: 50_000, total: 1_000_000 },
  });
  chat.navigate('#/c/c_1');
  await sleep(40);
  const r = state.rooms.c_1;
  calls.length = 0;
  chat.setSelection(r, { runtime: 'harness', providerId: 'p2', modelId: 'm2' });
  await sleep(40);
  assert.equal(patches().length, 1);
  assert.equal(r.info.pending, undefined, 'an idle answer carries no pending');
  assert.equal(r.info.providerId, 'p2', 'the record already binds the pick');
  assert.equal(r.sel.providerId, undefined, 'no local override — the record says it');
  assert.deepEqual([chat.selection(r).providerId, chat.selection(r).modelId], ['p2', 'm2']);
});

test('a model picked while a turn runs binds the room at once', async () => {
  const { r } = await openBusyThread();
  calls.length = 0;
  chat.setSelection(r, { runtime: 'harness', providerId: 'p2', modelId: 'm2' });
  await sleep(40);
  // The pick is sent now — the room stores it and applies it to the next
  // turn. The meter still describes the model that is running, so it waits.
  assert.equal(patches().length, 1);
  assert.deepEqual(patches()[0].body, { providerId: 'p2', modelId: 'm2', effort: 'default', upstream: '' });
  assert.equal(contextReads().length, 0);
  assert.equal(state.toasts.filter((t) => t.kind === 'error').length, 0);
  assert.deepEqual([chat.selection(r).providerId, chat.selection(r).modelId], ['p2', 'm2']);
});

test('a pick stored while busy shows from the record\'s pending', async () => {
  // The room accepted the bind as pending: its answer still binds the old
  // model (it runs now) and carries the pick under `pending` (next turn).
  // The picker shows the pending value — stored, so it survives a reload —
  // and the running binding stays readable on the record.
  const parked = { runtime: 'harness', providerId: 'p2', modelId: 'm2', acceptedAt: '2026-11-25T23:15:04Z' };
  const info = { runtime: 'harness', providerId: 'p', modelId: 'm' };
  const { r } = await openBusyThread({
    'PATCH /api/conversations/c_1': () => {
      info.pending = parked; // the record now carries the pick for the next turn
      return { id: 'c_1', title: 'Thread', ...info };
    },
  }, info);
  calls.length = 0;
  chat.setSelection(r, { runtime: 'harness', providerId: 'p2', modelId: 'm2' });
  await sleep(40);
  assert.equal(patches().length, 1);
  assert.equal(r.info.providerId, 'p', 'the record still names what runs now');
  assert.equal(r.info.pending.providerId, 'p2');
  assert.deepEqual([chat.selection(r).providerId, chat.selection(r).modelId], ['p2', 'm2'], 'the pending pick is what shows');
  // The override is spent: a reload reads the same pending value back.
  assert.equal(r.sel.providerId, undefined);
  await chat.loadInfo(r, { force: true });
  assert.deepEqual([chat.selection(r).providerId, chat.selection(r).modelId], ['p2', 'm2'], 'a reload still shows the pending pick');
});

test('pending drained by the next turn drops the marker back to the running value', async () => {
  // When the record no longer carries pending — the pick ran — the display
  // follows the binding the record names, without a reload.
  const parked = { runtime: 'harness', providerId: 'p2', modelId: 'm2', acceptedAt: '2026-11-25T23:15:04Z' };
  const info = { runtime: 'harness', providerId: 'p', modelId: 'm' };
  const { r } = await openBusyThread({
    'PATCH /api/conversations/c_1': () => {
      info.pending = parked;
      return { id: 'c_1', title: 'Thread', ...info };
    },
  }, info);
  calls.length = 0;
  chat.setSelection(r, { runtime: 'harness', providerId: 'p2', modelId: 'm2' });
  await sleep(40);
  assert.equal(r.info.pending.providerId, 'p2');
  // The record drains: the pick is the binding now, and a room change makes
  // the open room read again.
  delete info.pending;
  info.providerId = 'p2';
  info.modelId = 'm2';
  ws.serve({ type: 'resource.changed', payload: { kind: 'conversation', id: 'c_1' } });
  await sleep(350);
  assert.equal(r.info.pending, undefined, 'the drained record carries no pending');
  assert.equal(r.info.providerId, 'p2');
  assert.deepEqual([chat.selection(r).providerId, chat.selection(r).modelId], ['p2', 'm2'], 'now the running value');
});

test('a bind refused while busy puts the room value back', async () => {
  const { r } = await openBusyThread({
    'PATCH /api/conversations/c_1': () => [409, { code: 'conflict', detail: 'that model is not offered' }],
  }, { runtime: 'harness', providerId: 'p', modelId: 'm' });
  calls.length = 0;
  state.toasts = [];
  chat.setSelection(r, { runtime: 'harness', providerId: 'p2', modelId: 'm2' });
  await sleep(40);
  assert.equal(patches().length, 1);
  assert.match(state.toasts.at(-1)?.message || '', /Could not save this thread's model/);
  assert.deepEqual([chat.selection(r).providerId, chat.selection(r).modelId], ['p', 'm'], 'the picker shows the room\'s binding again');
});

test('a message queued behind the turn still carries the choice, beside the bind', async () => {
  const { r } = await openBusyThread();
  calls.length = 0;
  chat.setSelection(r, { runtime: 'harness', providerId: 'p2', modelId: 'm2' });
  assert.equal(chat.submit(r, 'next'), true);
  await sleep(30);
  assert.equal(inputCalls().length, 1, 'the busy room takes a durable queue post');
  assert.equal(inputCalls()[0].body.content, 'next');
  assert.deepEqual([inputCalls()[0].body.providerId, inputCalls()[0].body.modelId], ['p2', 'm2'], 'the queue post carries the pick the way turn.send would');
  assert.equal(patches().length, 1, 'the pick binds at once');
});

test('the context meter follows the stream, keeps its size between turns, and asks again after a fold', async () => {
  const { r, cmd } = await openBusyThread();
  assert.equal(r.ctx.estimate, 50_000);
  const step = (seq, tokens) => ws.serve({ type: 'turn.step_finished', conversationId: 'c_1', turnId: 't2', seq, payload: { usage: { totalInputTokens: tokens } } });

  step(1, 223_000);
  assert.equal(r.ctx.live, 223_000);

  // A fold starts and ends: the size reported before it no longer describes
  // the history, so the meter drops it and reads the server's.
  calls.length = 0;
  ws.serve({ type: 'turn.phase', conversationId: 'c_1', turnId: 't2', seq: 2, payload: { phase: 'compacting' } });
  assert.equal(r.ctx.live, 223_000, 'still the last report while the fold runs');
  ws.serve({ type: 'turn.delta', conversationId: 'c_1', turnId: 't2', seq: 3, payload: { text: 'back' } });
  await sleep(40);
  assert.equal(contextReads().length, 1);
  assert.equal(r.ctx.live, null);

  step(4, 41_000);
  assert.equal(r.ctx.live, 41_000);

  // The turn ends: the server is asked for the window, and the provider's
  // own figure stays rather than giving way to the server's estimate.
  calls.length = 0;
  ws.serve({ type: 'turn.completed', requestId: cmd.requestId, conversationId: 'c_1', turnId: 't2', seq: 5, payload: { userMessagePersisted: true } });
  await sleep(60);
  assert.equal(contextReads().length, 1);
  assert.equal(r.ctx.live, 41_000);
});

test('an agent room shows what its agent reports about its own context', async () => {
  serveThread('c_a', { messages: [{ id: 'm1', role: 'user', content: 'first' }], info: { runtime: 'agent', agentId: 'claude', modelId: 'opus' } }, {
    'GET /api/context': { estimate: 0, total: 200_000, live: 53_000, cost: { amount: 0.04, currency: 'USD' } },
  });
  chat.navigate('#/c/c_a');
  await sleep(40);
  const r = state.rooms.c_a;

  // The room asks by its id alone: the figures are the agent's, not those of
  // a provider model picked beside it.
  const read = new URL(contextReads().at(-1).url, 'http://x');
  assert.equal(read.pathname + '?' + read.searchParams, '/api/context?conversationId=c_a');
  assert.deepEqual([r.ctx.total, r.ctx.live, r.ctx.cost.currency], [200_000, 53_000, 'USD']);

  assert.equal(chat.submit(r, 'work'), true);
  const cmd = sentTurns().at(-1);
  opened(cmd, 'c_a', 't3');
  await sleep(10);

  // Each report replaces the last, the window included.
  ws.serve({ type: 'turn.context', conversationId: 'c_a', turnId: 't3', seq: 1, payload: { used: 61_000, size: 200_000, cost: { amount: 0.05, currency: 'USD' } } });
  assert.deepEqual([r.ctx.total, r.ctx.live, r.ctx.cost.amount], [200_000, 61_000, 0.05]);
  ws.serve({ type: 'turn.context', conversationId: 'c_a', turnId: 't3', seq: 2, payload: { used: 62_000, size: 200_000 } });
  assert.deepEqual([r.ctx.live, r.ctx.cost], [62_000, null]);

  // An agent's prompt result may carry no token count at all: what a step
  // reports is no measure of its context, so the agent's own figure stands.
  ws.serve({ type: 'turn.step_finished', conversationId: 'c_a', turnId: 't3', seq: 3, payload: { usage: { totalInputTokens: 0 } } });
  assert.equal(r.ctx.live, 62_000);
});

test('a turn.context frame does not plant an estimate of zero', async () => {
  serveThread('c_z', { messages: [{ id: 'm1', role: 'user', content: 'first' }], info: { runtime: 'harness', providerId: 'p', modelId: 'm' } }, {
    'GET /api/context': { estimate: 0, total: 200_000 },
  });
  chat.navigate('#/c/c_z');
  await sleep(40);
  const r = state.rooms.c_z;
  assert.equal(r.ctx.estimate, 0, 'the endpoint counted zero');
  r.ctx = { estimate: 0, total: 200_000 };
  ws.serve({ type: 'turn.context', conversationId: 'c_z', turnId: 't9', seq: 1, payload: { size: 200_000, used: 10 } });
  assert.equal(r.ctx.estimate, 0, 'a counted zero stays');
  r.ctx = null;
  ws.serve({ type: 'turn.context', conversationId: 'c_z', turnId: 't9', seq: 2, payload: { size: 200_000, used: 0 } });
  assert.equal(Object.hasOwn(r.ctx, 'estimate'), false);
  assert.equal(r.ctx.total, 200_000);
  assert.equal(r.ctx.live, 0);
});

test('a warning or error notice shows as a toast, an info notice stays quiet', async () => {
  serveThread('c_n', { messages: [{ id: 'm1', role: 'user', content: 'first' }], info: { runtime: 'agent', agentId: 'claude', modelId: 'opus' } }, {
    'GET /api/context': { estimate: 0, total: 0 },
  });
  chat.navigate('#/c/c_n');
  await sleep(40);
  const r = state.rooms.c_n;
  state.toasts = [];
  assert.equal(chat.submit(r, 'work'), true);
  opened(sentTurns().at(-1), 'c_n', 't7');
  await sleep(10);
  const notice = (seq, payload) => ws.serve({ type: 'turn.notice', conversationId: 'c_n', turnId: 't7', seq, payload });
  // One notice is on screen at a time: each new one replaces the one showing.
  const shown = () => state.toasts.map((t) => [t.kind, t.message]);
  notice(1, { severity: 'warning', title: 'Heads up', text: 'The agent is slow.' });
  assert.deepEqual(shown(), [['warning', 'Heads up: The agent is slow.']]);
  notice(2, { severity: 'info', title: 'Compacting context', text: 'The agent is compacting its context window.' });
  assert.deepEqual(shown(), [['warning', 'Heads up: The agent is slow.']], 'an info notice never interrupts');
  notice(3, { severity: 'error', title: 'Broken', text: 'Something failed.' });
  assert.deepEqual(shown(), [['error', 'Broken: Something failed.']]);
});

test('a room with no agent report yet has no meter to show', async () => {
  serveThread('c_b', { info: { runtime: 'agent', agentId: 'claude', modelId: 'opus' } }, {
    'GET /api/context': { estimate: 0, total: 0 },
  });
  chat.navigate('#/c/c_b');
  await sleep(40);
  assert.equal(state.rooms.c_b.ctx.total, 0);
});

// ---------- the effort a room keeps ----------

test('a thread opens with the effort stored on it, as after a reload or a server restart', async () => {
  serveThread('c_1', { info: { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'xhigh', upstream: 'Alpha' } });
  chat.navigate('#/c/c_1');
  await sleep(40);
  const sel = chat.selection(state.rooms.c_1);
  assert.deepEqual([sel.providerId, sel.modelId, sel.effort, sel.upstream], ['p', 'm', 'xhigh', 'Alpha']);

  // A thread that stores none shows the model's own.
  serveThread('c_2', { info: { runtime: 'harness', providerId: 'p', modelId: 'm' } });
  chat.navigate('#/c/c_2');
  await sleep(40);
  assert.equal(chat.selection(state.rooms.c_2).effort, 'default');
});

test('picking an effort saves it on the thread without rebinding its model', async () => {
  serveThread('c_1', { info: { runtime: 'harness', providerId: 'p', modelId: 'm' } }, {
    'PATCH /api/conversations/c_1': (call) => ({ id: 'c_1', runtime: 'harness', providerId: 'p', modelId: 'm', ...call.body }),
    'GET /api/context': { estimate: 1, total: 1000 },
  });
  chat.navigate('#/c/c_1');
  await sleep(40);
  const r = state.rooms.c_1;
  calls.length = 0;
  chat.setSelection(r, { effort: 'high' });
  await sleep(40);
  assert.equal(patches().length, 1);
  assert.deepEqual(patches()[0].body, { effort: 'high', upstream: '' });
  // The thread answers with what it stored, and that is what the picker reads.
  assert.equal(chat.selection(r).effort, 'high');
  assert.equal(r.sel.effort, undefined);
});

// The server refuses payload fields it does not know, and an edit or a retry
// takes no agent: it runs on the thread's own runtime, which the picker has
// already bound. Sending the agent anyway failed every edit in an agent thread
// with "turn.edit payload is invalid".
test('an edit or a retry in an agent thread carries no agent, a send does', async () => {
  serveThread('c_ag', {
    messages: [{
      id: 'm1', role: 'user', content: 'first', editable: true,
      attachments: [{ uri: 'file:///tmp/note.pdf', name: 'note.pdf', mediaType: 'application/pdf' }],
      annotations: [{ pickId: 'p1', label: 'page' }],
    }],
    info: { runtime: 'agent', agentId: 'claude', modelId: 'opus' },
  }, {
    'GET /api/context': { estimate: 0, total: 0 },
  });
  chat.navigate('#/c/c_ag');
  await sleep(40);
  const r = state.rooms.c_ag;

  assert.equal(chat.editMessage(r, r.messages[0], { ...chat.storedEditBody(r.messages[0]), text: 'first, reworded' }), true);
  const edit = ws.sent.findLast((c) => c.type === 'turn.edit');
  assert.deepEqual(edit.payload, { messageId: 'm1', content: 'first, reworded', keepAttachments: [0] });
  assert.equal(r.pendingOpen.attachments[0].name, 'note.pdf');
  assert.equal(r.pendingOpen.annotations[0].pickId, 'p1');

  r.pendingOpen = null;
  chat.retry(r);
  const resume = ws.sent.findLast((c) => c.type === 'turn.resume');
  assert.deepEqual(resume.payload, {});

  // A send still names the agent.
  r.pendingOpen = null;
  r.sel = { runtime: 'agent', agentId: 'claude', modelId: 'opus' };
  assert.equal(chat.submit(r, 'next'), true);
  const send = sentTurns().at(-1);
  assert.deepEqual([send.payload.agentId, send.payload.modelId], ['claude', 'opus']);
});

test('an edit in a provider thread still carries the picker\'s model and effort', async () => {
  serveThread('c_pv', { messages: [{ id: 'm1', role: 'user', content: 'first', editable: true }], info: { runtime: 'harness', providerId: 'p', modelId: 'm' } }, {
    'GET /api/context': { estimate: 0, total: 1000 },
  });
  chat.navigate('#/c/c_pv');
  await sleep(40);
  const r = state.rooms.c_pv;
  assert.equal(chat.editMessage(r, r.messages[0], { text: 'reworded', keep: [] }), true);
  const edit = ws.sent.findLast((c) => c.type === 'turn.edit');
  assert.deepEqual([edit.payload.providerId, edit.payload.modelId, edit.payload.effort], ['p', 'm', 'default']);
  assert.equal('agentId' in edit.payload, false);
});

// A line the server does not mark editable is not the owner's to rewrite:
// editMessage sends nothing, whatever the line looks like.
test('editMessage sends nothing for a message without the editable field', async () => {
  serveThread('c_noedit', {
    messages: [
      { id: 'm1', role: 'user', userType: 'origin', content: 'ship it', chat: { channel: 'whatsapp', sender: 'Ana', owner: false, quote: '', lost: 0 } },
      { id: 'm2', role: 'user', content: 'no field at all' },
    ],
    info: { runtime: 'harness', providerId: 'p', modelId: 'm' },
  }, { 'GET /api/context': { estimate: 0, total: 1000 } });
  chat.navigate('#/c/c_noedit');
  await sleep(40);
  const r = state.rooms.c_noedit;
  assert.equal(chat.editMessage(r, r.messages[0], { text: 'reworded', keep: [] }), false, 'a channel line accepted an edit');
  assert.equal(chat.editMessage(r, r.messages[1], { text: 'reworded', keep: [] }), false, 'a line without the field accepted an edit');
  assert.equal(ws.sent.filter((c) => c.type === 'turn.edit').length, 0, 'a turn.edit left the client');
  assert.equal(r.pendingOpen, null);
});

test('every turn from the web names its effort, "default" included', async () => {
  state.prefs = { ...state.prefs, lastModel: undefined }; // an earlier pick is not this test's
  const cmd = firstSend('hello');
  assert.equal(cmd.payload.effort, 'default');
  state.rooms = {};
  const home = chat.freshRoom();
  home.draft = '';
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'max' };
  chat.submit(home, 'again');
  assert.equal(sentTurns().at(-1).payload.effort, 'max');
});

// ---------- deleting a thread ----------

const thread = (id, extra = {}) => ({ id, title: 'T ' + id, updatedAt: '2026-01-01T00:00:00Z', ...extra });
const deleteCalls = () => calls.filter((c) => c.method === 'DELETE');
const listPage = (items, total = items.length) => ({ data: items, page: { offset: 0, limit: 30, total, hasMore: false } });

function seedThreads(items, projectItems = {}) {
  state.convs = { ...state.convs, items, total: items.length, status: 'ready' };
  state.projectThreads = projectItems;
  state.rooms = {};
  state.deleting = [];
  state.toasts = [];
}

test('a deleted thread leaves every list that held it, the project\'s own included', async () => {
  const a = thread('c_a'), b = thread('c_b', { projectId: 'p1' });
  seedThreads([a], { p1: [b] }); // b lives only in its project's list
  mockApi({
    'DELETE /api/conversations/c_b': [204, null],
    'GET /api/conversations': () => listPage([a]),
    'GET /api/projects': { data: [] },
  });
  await chat.removeRoom(chat.room('c_b'));
  assert.deepEqual(state.projectThreads.p1, []);
  assert.deepEqual(state.convs.items.map((c) => c.id), ['c_a']);
  assert.deepEqual(state.toasts, [], 'the row leaving the list says it');
  assert.deepEqual(state.deleting, []);
});

test('deleting an open thread goes home, and counts are asked for again', async () => {
  const a = thread('c_open');
  seedThreads([a]);
  mockApi({
    'DELETE /api/conversations/c_open': [204, null],
    'GET /api/conversations': () => listPage([]),
    'GET /api/projects': { data: [] },
    'GET /api/conversations/c_open': thread('c_open'),
  });
  chat.navigate('#/c/c_open');
  await sleep(20);
  await chat.removeRoom(state.rooms.c_open);
  assert.equal(location.hash, '#/');
  assert.equal(state.convs.total, 0);
  assert.ok(calls.some((c) => c.method === 'GET' && c.url.startsWith('/api/projects')), 'the projects\' thread counts were not refreshed');
});

test('a thread the server no longer has counts as deleted', async () => {
  seedThreads([thread('c_gone')]);
  mockApi({
    'DELETE /api/conversations/c_gone': [404, { code: 'not_found', detail: 'conversation c_gone not found' }],
    'GET /api/conversations': () => listPage([]),
    'GET /api/projects': { data: [] },
  });
  await chat.removeRoom(chat.room('c_gone'));
  assert.deepEqual(state.convs.items, []);
  assert.deepEqual(state.toasts.map((t) => [t.kind, t.message]), [], 'a 404 on delete is the outcome asked for, not an error');
});

test('a delete that fails keeps the thread, says why, and can be tried again', async () => {
  seedThreads([thread('c_keep')]);
  mockApi({ 'DELETE /api/conversations/c_keep': [500, { code: 'internal', detail: 'disk is read-only' }] });
  await chat.removeRoom(chat.room('c_keep'));
  assert.deepEqual(state.convs.items.map((c) => c.id), ['c_keep']);
  assert.equal(state.toasts[0].kind, 'error');
  assert.match(state.toasts[0].message, /Delete failed: .*disk is read-only/);
  assert.deepEqual(state.deleting, []);
  await chat.removeRoom(chat.room('c_keep'));
  assert.equal(deleteCalls().length, 2);
});

test('a thread being deleted shows it, a second delete is not started, and a slow one is announced', async () => {
  seedThreads([thread('c_slow')]);
  mockApi({
    'DELETE /api/conversations/c_slow': async () => { await sleep(600); return [204, null]; },
    'GET /api/conversations': () => listPage([]),
    'GET /api/projects': { data: [] },
  });
  const first = chat.removeRoom(chat.room('c_slow'));
  assert.deepEqual(state.deleting, ['c_slow']);
  await chat.removeRoom(chat.room('c_slow')); // ignored: already on its way
  await sleep(450);
  assert.deepEqual(state.toasts.map((t) => t.message), ['Deleting thread…'], 'nothing told the owner the delete was under way');
  await first;
  assert.equal(deleteCalls().length, 1);
  assert.deepEqual(state.toasts, [], 'the progress notice must leave with the thread');
  assert.deepEqual(state.deleting, []);
});

// ---------- the thread list keeps what is paged in, but not what is gone ----------

test('a refresh that saw the whole list drops a thread the server no longer lists', async () => {
  const keep = [thread('c_1'), thread('c_2'), thread('c_3')];
  seedThreads([keep[0], thread('c_deleted_elsewhere'), keep[1], keep[2]]);
  mockApi({ 'GET /api/conversations': () => listPage(keep) });
  await chat.loadConversations();
  assert.deepEqual(state.convs.items.map((c) => c.id), ['c_1', 'c_2', 'c_3']);
  assert.equal(state.convs.total, 3);
});

test('a refresh that filled its page keeps the threads paged in beyond it', async () => {
  const paged = Array.from({ length: 130 }, (_, i) => thread('c_' + i));
  seedThreads(paged);
  state.convs.total = 200;
  mockApi({ 'GET /api/conversations': (call) => {
    const limit = Number(new URL(call.url, 'http://x').searchParams.get('limit'));
    return { data: paged.slice(0, limit), page: { offset: 0, limit, total: 200, hasMore: true } };
  } });
  await chat.loadConversations();
  assert.equal(state.convs.items.length, 130, 'the reader\'s list shrank under them');
  assert.equal(calls.at(-1).url.includes('limit=100'), true, 'a refresh asks for what the reader has paged in, up to the cap');
});

// ---------- malformed routes, Stop, retry and the queue ----------

// liveRoom opens id and starts a turn on it, leaving the turn running.
async function liveRoom(id) {
  serveThread(id, { messages: [{ id: 'm1', role: 'user', content: 'first' }] }, {
    'GET /api/context': { estimate: 0, total: 1000 },
  });
  chat.navigate('#/c/' + id);
  await sleep(40);
  const r = state.rooms[id];
  assert.equal(chat.submit(r, 'work'), true);
  const cmd = sentTurns().at(-1);
  opened(cmd, id, 't_run');
  await sleep(10);
  assert.ok(r.live, 'a turn is running');
  return { r, cmd };
}
const cancels = () => ws.sent.filter((c) => c.type === 'turn.cancel');
const resumes = () => ws.sent.filter((c) => c.type === 'turn.resume');
const watches = () => ws.sent.filter((c) => c.type === 'turn.watch');

test('a malformed conversation hash shows home and skips the metadata read', async () => {
  calls.length = 0;
  state.sidebarOpen = true;
  chat.navigate('#/c/%E0%A4%A');
  await sleep(0);
  assert.deepEqual(state.route, { view: 'home' });
  assert.equal(state.sidebarOpen, false);
  assert.equal(calls.some((c) => c.url.includes('conversations/%')), false, 'no thread read for the undecodable id');

  // A well-formed escape still reaches its thread.
  serveThread('c_1');
  chat.navigate('#/c/%63_1');
  await sleep(20);
  assert.deepEqual(state.route, { view: 'chat', id: 'c_1' });
  await sleep(40);
  assert.equal(state.rooms.c_1.infoStatus, 'ready');
});

// A path URL is what an address looks like once the hash is gone: a
// thread link has to survive that, and anything else needs an answer
// instead of the home screen under a dead address.
test('a path-style thread link is taken over and an unknown path is not found', async () => {
  serveThread('c_path');
  location.pathname = '/c/c_path';
  chat.navigate('#/');
  await sleep(30);
  assert.equal(location.pathname, '/', 'the address is rewritten to a routable one');
  assert.equal(location.hash, '#/c/c_path');
  assert.deepEqual(state.route, { view: 'chat', id: 'c_path' });
  assert.equal(state.rooms.c_path.infoStatus, 'ready');

  location.pathname = '/nope/nested';
  chat.navigate('#/');
  await sleep(10);
  assert.equal(location.pathname, '/');
  assert.deepEqual(state.route, { view: 'missing', path: '/nope/nested' });

  // A thread-shaped path with no id is not a thread link either.
  location.pathname = '/c/';
  chat.navigate('#/');
  await sleep(10);
  assert.deepEqual(state.route, { view: 'missing', path: '/c/' });
});

// #/boss is the tray's shortcut: a redirect that becomes the resident
// assistant's room when it is on and its Settings card when it is not —
// the hash never stays #/boss.
test('#/boss resolves to the boss room when NusaBoss is on', async () => {
  state.boss = null;
  state.bossLoad = { status: 'idle', error: null };
  serveThread('c_boss', {}, { 'GET /api/boss': { conversationId: 'c_boss', enabled: true, incidents: [], heartbeat: { on: true } } });
  chat.navigate('#/boss');
  await sleep(30);
  assert.equal(location.hash, '#/c/c_boss');
  assert.deepEqual(state.route, { view: 'chat', id: 'c_boss' });
});

test('#/boss resolves to Settings when NusaBoss is disabled or unreadable', async () => {
  for (const boss of [{ conversationId: 'c_boss', enabled: false }, null]) {
    state.boss = null;
    state.bossLoad = { status: 'idle', error: null };
    mockApi({
      'GET /api/boss': boss ? [200, boss] : [500, { code: 'internal', detail: 'boss status unavailable' }],
      'GET /api/conversations': [200, { items: [], total: 0 }],
    });
    chat.navigate('#/');
    await sleep(10);
    chat.navigate('#/boss');
    await sleep(30);
    assert.equal(location.hash, '#/settings/boss');
    assert.equal(state.route.view, 'settings');
    assert.equal(state.route.section, 'boss');
  }
});

test('#/boss uses an already-loaded status without another read', async () => {
  state.boss = { conversationId: 'c_boss', enabled: true };
  state.bossLoad = { status: 'ready', error: null };
  serveThread('c_boss');
  calls.length = 0;
  chat.navigate('#/');
  await sleep(10);
  chat.navigate('#/boss');
  await sleep(30);
  assert.equal(location.hash, '#/c/c_boss');
  assert.equal(calls.some((c) => c.url.endsWith('/api/boss')), false, 'the status was already loaded');
});

test('Stop is not marked while the socket is down', async () => {
  const { r } = await liveRoom('c_stopoff');
  const ready = ws.readyState;
  ws.readyState = 3;
  try {
    chat.cancel(r);
    assert.equal(!!r.live.canceling, false, 'the user must be able to press Stop once reconnected');
    assert.equal(cancels().length, 0);
    assert.equal(state.toasts.at(-1).kind, 'error');
  } finally {
    ws.readyState = ready;
  }
});

test('a rejected Stop unlocks and says why; an acked one stays pending until the terminal', async () => {
  const { r, cmd } = await liveRoom('c_stoprej');

  chat.cancel(r);
  chat.cancel(r); // a second press sends nothing
  assert.equal(cancels().length, 1);
  assert.equal(cancels()[0].turnId, 't_run');
  assert.equal(r.live.canceling, true);

  ws.serve({ type: 'error', requestId: cancels()[0].requestId, code: 'turn_idle', message: 'no turn is running' });
  assert.equal(!!r.live.canceling, false, 'the rejection frees Stop again');
  assert.equal(state.toasts.at(-1).message, 'no turn is running');

  chat.cancel(r);
  assert.equal(cancels().length, 2);
  const second = cancels()[1];
  ws.serve({ type: 'turn.cancel_ack', requestId: second.requestId });
  await sleep(10);
  assert.equal(r.live.canceling, true, 'the ack leaves Stop pending for the terminal');

  terminal(cmd, 'turn.completed', 'c_stoprej', { userMessagePersisted: true }, 't_run');
  await sleep(40);
  assert.equal(r.live, null);
});

test('an unacked Stop unlocks on reconnect without a replay; an acked one stays pending', async () => {
  const a = await liveRoom('c_stoprc');
  chat.cancel(a.r);
  assert.equal(cancels().length, 1);

  const b = await liveRoom('c_stoprc2');
  chat.cancel(b.r);
  const acked = cancels().at(-1);
  ws.serve({ type: 'turn.cancel_ack', requestId: acked.requestId });
  await sleep(10);

  assert.equal(cancels().length, 2, 'both cancels were sent');
  ws.sent.length = 0;
  ws.open(); // the reconnect reattaches every live turn
  await sleep(10);

  assert.equal(cancels().length, 0, 'a cancel with no ack is not replayed');
  assert.equal(!!a.r.live.canceling, false, 'the unacked Stop is a button again');
  assert.equal(b.r.live.canceling, true, 'the acked cancel stays pending');
  assert.equal(watches().filter((w) => w.turnId === 't_run' && w.conversationId === 'c_stoprc').length, 1, 'the turn is rewatched');
});

test('retry while the socket is unavailable sends nothing and keeps the failure', async () => {
  const r = chat.room('c_retryoff');
  r.failed = { status: 502, code: 'upstream', message: 'upstream down' };
  const ready = ws.readyState;
  ws.readyState = 3;
  try {
    chat.retry(r);
    assert.equal(resumes().length, 0);
    assert.equal(r.pendingOpen, null);
    assert.equal(r.failed.message, 'upstream down');
  } finally {
    ws.readyState = ready;
  }
});

test('retry clears the failure only once the server accepts; a reject restores it', async () => {
  serveThread('c_retry');
  const r = chat.room('c_retry');
  r.failed = { status: 502, code: 'upstream', message: 'upstream down' };

  chat.retry(r);
  chat.retry(r); // busy now: no second resume
  assert.equal(resumes().length, 1);
  const first = resumes()[0];
  assert.equal(r.pendingOpen?.requestId, first.requestId);
  // The original failure is retained while the resume is unconfirmed.
  assert.equal(r.failed.message, 'upstream down');

  ws.serve({ type: 'error', requestId: first.requestId, code: 'no_turn', message: 'nothing to resume' });
  assert.equal(r.pendingOpen, null);
  assert.equal(r.failed.message, 'upstream down', 'the rejection keeps the failure card');

  chat.retry(r);
  assert.equal(resumes().length, 2);
  const second = resumes()[1];
  opened(second, 'c_retry', 't_res');
  await sleep(10);
  assert.equal(r.failed, null);
  assert.equal(r.pendingOpen, null);
});

test('a resume in flight when the connection drops keeps the failure and explains itself', async () => {
  serveThread('c_retrydc');
  const r = chat.room('c_retrydc');
  r.failed = { status: 502, code: 'upstream', message: 'upstream down' };
  chat.retry(r);
  assert.equal(r.pendingOpen?.kind, 'resume');

  ws.sent.length = 0;
  ws.open(); // reconnect: the unconfirmed resume is not replayed
  await sleep(10);
  assert.equal(r.pendingOpen, null);
  assert.equal(resumes().length, 0);
  assert.equal(r.failed.message, 'upstream down');
  assert.ok(state.toasts.some((t) => /server confirmed the retry/.test(t.message)));
});

test('a replayed terminal confirms a retry whose opening reply was lost', async () => {
  serveThread('c_replay', { messages: [{ id: 'm1', role: 'user', content: 'first' }] }, {
    'GET /api/context': { estimate: 0, total: 1000 },
  });
  chat.navigate('#/c/c_replay');
  await sleep(40);
  const r = state.rooms.c_replay;
  const failure = { status: 502, code: 'upstream', message: 'upstream down' };
  r.failed = failure;

  chat.retry(r);
  const resumeCmd = resumes().at(-1);
  assert.equal(r.pendingOpen?.requestId, resumeCmd.requestId);

  // On reconnect the thread's list row reports the retry still running;
  // the debounced refresh picks it up and rewatches.
  serveThread('c_replay', { messages: [{ id: 'm1', role: 'user', content: 'first' }], info: { activeTurnId: 't_replay', activeTurnKind: 'edit' } }, {
    'GET /api/context': { estimate: 0, total: 1000 },
    'GET /api/conversations': () => listPage([thread('c_replay', { activeTurnId: 't_replay', activeTurnKind: 'edit' })]),
  });
  ws.sent.length = 0;
  ws.open(); // reconnect: the unconfirmed resume is remembered, not replayed
  await sleep(5600);
  assert.equal(r.pendingOpen, null);
  assert.equal(resumes().length, 0);
  assert.equal(r.unconfirmedRetry?.requestId, resumeCmd.requestId);
  assert.equal(r.failed, failure);

  // The room rewatches the reported turn; replay carries the original ids.
  const w = watches().at(-1);
  assert.equal(w.turnId, 't_replay');
  assert.equal(w.afterSeq, -1);

  // The replayed turn.opened keeps the resume's requestId; onOpened ignores
  // it (the request is gone) because watch() already prepared the live turn.
  opened(resumeCmd, 'c_replay', 't_replay');
  await sleep(10);
  assert.equal(r.live?.turnId, 't_replay');
  assert.equal(r.failed, failure, 'the watched turn hides the card but the failure is still on file');

  // The terminal replays the original requestId: proof the resume was accepted.
  ws.serve({ type: 'turn.completed', requestId: resumeCmd.requestId, conversationId: 'c_replay', turnId: 't_replay', seq: 1, payload: {} });
  await sleep(40);
  assert.equal(r.live, null);
  assert.equal(r.failed, null, 'the confirmed retry clears the stale failure');
  assert.equal(r.unconfirmedRetry, null);
});

test('steer carries the full draft — references, uploads, annotations — and restores them on rejection', async () => {
  const { r } = await openBusyThread();
  const refs = [{ kind: 'conversation', id: 'c_dog', label: '@dog', start: 4, end: 8 }];
  const files = [
    { key: 'k1', status: 'ready', id: 'u_1', name: 'shot.png', mediaType: 'image/png' },
    { key: 'k2', status: 'ready', pickId: 'pk_1', marker: 1, screenshot: true, name: '[1] <button>' },
  ];
  assert.equal(chat.submit(r, '  é @dog  ', refs, files, 't2'), true);
  const steer = ws.sent.at(-1);
  assert.equal(steer.type, 'turn.steer');
  assert.equal(steer.turnId, 't2');
  assert.equal(steer.payload.content, 'é @dog');
  assert.deepEqual(steer.payload.references, [{ kind: 'conversation', id: 'c_dog', label: '@dog', start: 3, end: 7 }]);
  assert.deepEqual(steer.payload.uploads, ['u_1']);
  assert.deepEqual(steer.payload.annotations, [{ pickId: 'pk_1', screenshot: true }]);
  assert.equal(r.steers.length, 1);

  // A rejected steer returns the whole input to the draft — text,
  // selections at their editor spans, and files.
  r.draft = 'newer @cat';
  r.refs = [{ kind: 'conversation', id: 'c_cat', label: '@cat', start: 6, end: 10 }];
  r.files = [];
  ws.serve({ type: 'error', requestId: steer.requestId, code: 'invalid_argument', message: 'nope' });
  assert.equal(r.draft, 'é @dog\nnewer @cat');
  const dr = r.refs.find((x) => x.id === 'c_dog');
  const cr = r.refs.find((x) => x.id === 'c_cat');
  assert.ok(dr && cr, 'both selections restored');
  assert.deepEqual([dr.start, dr.end], [2, 6], '@dog back at its editor span');
  assert.deepEqual([cr.start, cr.end], [13, 17], 'newer draft ref shifted past the restored text');
  assert.equal(r.files.length, 2);
  assert.equal(r.files[0].id, 'u_1');
  assert.equal(r.files[1].pickId, 'pk_1');
});

test('an unconsumed attachment-only steer stays off the draft and does not start a turn', async () => {
  const { r, cmd } = await openBusyThread();
  const files = [{ key: 'k1', status: 'ready', id: 'u_1', name: 'shot.png', mediaType: 'image/png' }];
  assert.equal(chat.submit(r, '', [], files, 't2'), true);
  const steer = ws.sent.at(-1);
  assert.equal(steer.type, 'turn.steer');
  assert.equal(steer.payload.content, '');
  assert.deepEqual(steer.payload.uploads, ['u_1']);
  const draft = r.draft;
  const kept = r.files.slice();
  terminal(cmd, 'turn.completed', 'c_1', { userMessagePersisted: true, steering: [{ inputId: steer.requestId, state: 'pending' }] }, 't2');
  await sleep(60);
  assert.equal(r.steers.length, 0);
  assert.equal(r.draft, draft);
  assert.deepEqual(r.files, kept);
  assert.equal(inputCalls().length, 0, 'a pending steer is not a queue post');
  assert.equal(sentTurns().length, 1, 'a pending steer must not start a turn');
  assert.equal(state.toasts.some((t) => /back in the draft/.test(t.message)), false);
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false);
});

test('an explicit recall returns that steer to the draft', async () => {
  const { r } = await openBusyThread();
  r.draft = 'kept';
  assert.equal(chat.submit(r, 'bring back', [], [], 't2'), true);
  const steer = ws.sent.at(-1);
  ws.serve({ type: 'turn.steer_recalled', conversationId: 'c_1', turnId: 't2', seq: 2, payload: { inputId: steer.requestId } });
  assert.equal(r.steers.length, 0);
  assert.equal(r.draft, 'bring back\nkept');
  assert.equal(sentTurns().length, 1, 'a recall does not start a turn');
});

test('a recall committed as the turn ends still restores the draft — once, never a queue post', async () => {
  const { r, cmd } = await openBusyThread();
  const files = [{ key: 'k1', status: 'ready', id: 'u_1', name: 'shot.png', mediaType: 'image/png' }];
  const refs = [{ kind: 'conversation', id: 'c_dog', label: '@dog', start: 12, end: 16 }];
  r.draft = 'kept draft';
  assert.equal(chat.submit(r, '  recall me @dog  ', refs, files, 't2'), true);
  const steer = ws.sent.at(-1);
  assert.equal(steer.type, 'turn.steer');
  ws.serve({ type: 'turn.steer_ack', requestId: steer.requestId, conversationId: 'c_1', turnId: 't2', payload: { inputId: steer.requestId } });
  await sleep(10);
  assert.equal(r.steers[0]?.state, 'pending');

  // The recall goes out; before its answer the turn ends — the snapshot
  // still says pending, but the in-flight recall owns the row: handing
  // it off would lose text the committed withdrawal is about to restore.
  chat.recallSteer(r, steer.requestId);
  const recallCmd = ws.sent.at(-1);
  assert.equal(recallCmd.type, 'turn.steer_recall');
  terminal(cmd, 'turn.completed', 'c_1', { userMessagePersisted: true, steering: [{ inputId: steer.requestId, state: 'pending' }] }, 't2');
  await sleep(60);
  assert.equal(r.steers.length, 1, 'the in-flight recall keeps its row — pending is stale');
  assert.equal(r.draft, 'kept draft', 'no draft restore before the answer');
  assert.equal(r.files.length, 0, 'the steered file stays on the row, not the draft');

  // The withdrawal committed before the journal sealed: the direct
  // reply restores the whole input — text, selection, file — exactly once.
  ws.serve({ type: 'turn.steer_recalled', requestId: recallCmd.requestId, conversationId: 'c_1', turnId: 't2', payload: { inputId: steer.requestId } });
  await sleep(20);
  assert.equal(r.steers.length, 0);
  assert.equal(r.draft, 'recall me @dog\nkept draft');
  assert.equal(r.files.length, 1);
  assert.equal(r.files[0].id, 'u_1');
  const dr = r.refs.find((x) => x.id === 'c_dog');
  assert.ok(dr, 'the @dog selection restored');

  // A second recalled frame finds no row — the restore happened once.
  ws.serve({ type: 'turn.steer_recalled', requestId: recallCmd.requestId, conversationId: 'c_1', turnId: 't2', payload: { inputId: steer.requestId } });
  await sleep(20);
  assert.equal(r.draft.split('recall me @dog').length - 1, 1, 'restored exactly once');
  assert.equal(inputCalls().length, 0, 'no queue post');
  assert.equal(sentTurns().length, 1, 'no second send');
});

test('a failed recall after the turn ends drops the stale row — never a draft restore', async () => {
  const { r, cmd } = await openBusyThread();
  assert.equal(chat.submit(r, 'stay queued', [], [], 't2'), true);
  const steer = ws.sent.at(-1);
  ws.serve({ type: 'turn.steer_ack', requestId: steer.requestId, conversationId: 'c_1', turnId: 't2', payload: { inputId: steer.requestId } });
  await sleep(10);
  chat.recallSteer(r, steer.requestId);
  const recallCmd = ws.sent.at(-1);
  terminal(cmd, 'turn.completed', 'c_1', { userMessagePersisted: true, steering: [{ inputId: steer.requestId, state: 'pending' }] }, 't2');
  await sleep(60);
  assert.equal(r.steers.length, 1);

  // The withdrawal could not be proven — the record keeps its real
  // status and delivers or not on its own, so the stale pending row
  // leaves without a draft restore and the failure stays an error.
  ws.serve({ type: 'error', requestId: recallCmd.requestId, code: 'internal', message: 'could not withdraw the input' });
  await sleep(20);
  assert.equal(r.steers.length, 0);
  assert.equal(r.draft, '', 'a failed recall restores nothing');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), true);
});

test('an unknown-outcome steer recalled once the record proves waiting restores the draft', async () => {
  const { r } = await openBusyThread();
  assert.equal(chat.submit(r, 'maybe there', [], [], 't2'), true);
  const steer = ws.sent.at(-1);
  ws.serve({ type: 'error', requestId: steer.requestId, code: 'outcome_unknown', message: 'Could not confirm whether the steering input was accepted.', conversationId: 'c_1', turnId: 't2' });
  await sleep(20);
  assert.equal(r.steers[0]?.state, 'unknown');

  // The reservation was never a verdict: the recall re-reads the record —
  // a waiting one permits the withdrawal, and the answer restores the
  // input the unknown state was keeping.
  chat.recallSteer(r, steer.requestId);
  const recallCmd = ws.sent.at(-1);
  assert.equal(recallCmd.type, 'turn.steer_recall');
  ws.serve({ type: 'turn.steer_recalled', requestId: recallCmd.requestId, conversationId: 'c_1', turnId: 't2', payload: { inputId: steer.requestId } });
  await sleep(20);
  assert.equal(r.steers.length, 0);
  assert.equal(r.draft, 'maybe there');
});

test('a steer the server never accepted becomes one durable queue post', async () => {
  const { r, cmd } = await openBusyThread();
  const files = [{ key: 'k1', status: 'ready', id: 'u_1', name: 'shot.png' }];
  assert.equal(chat.submit(r, '', [], files, 't2'), true);
  const steer = ws.sent.at(-1);
  terminal(cmd, 'turn.completed', 'c_1', { userMessagePersisted: true }, 't2');
  assert.equal(r.steers[0]?.state, 'unknown');
  ws.serve({ type: 'error', requestId: steer.requestId, code: 'not_found', message: 'no live turn with that id' });
  await sleep(20);
  assert.equal(r.steers.length, 0);
  assert.equal(inputCalls().length, 1, 'a steer the server never accepted is one queue post');
  assert.deepEqual(inputCalls()[0].body.uploads, ['u_1']);
  assert.equal(inputCalls()[0].body.inputId.length > 0, true, 'the post carries a client-minted inputId');
  assert.equal(state.toasts.length, 0, 'that failover has no toast');
  assert.equal(sentTurns().length, 1, 'the queue post is not a turn.send');
});

test('a steer still in flight at the terminal keeps its tray row — a later storage error restores the draft', async () => {
  const { r, cmd } = await openBusyThread();
  const files = [{ key: 'k1', status: 'ready', id: 'u_1', name: 'shot.png', mediaType: 'image/png' }];
  assert.equal(chat.submit(r, 'hold these words', [], files, 't2'), true);
  const steer = ws.sent.at(-1);
  // The terminal's receipt snapshot does not name the in-flight
  // reservation — the server has no verdict for it yet, so the tray row
  // stays and marks itself unknown rather than being dropped.
  terminal(cmd, 'turn.completed', 'c_1', { userMessagePersisted: true, steering: [] }, 't2');
  assert.equal(r.steers[0]?.state, 'unknown');
  // The acceptance then fails in the store: nothing was accepted, so the
  // whole input — text and files — returns to the draft.
  ws.serve({ type: 'error', requestId: steer.requestId, code: 'internal', message: 'could not accept the steering input' });
  await sleep(20);
  assert.equal(r.steers.length, 0);
  assert.ok(r.draft.includes('hold these words'), `draft = ${JSON.stringify(r.draft)}`);
  assert.equal(r.files.length, 1);
  assert.equal(r.files[0].id, 'u_1');
  assert.equal(inputCalls().length, 0, 'internal is not a queue fallback');
  assert.equal(sentTurns().length, 1, 'the restore is not a turn.send');
});

test('only a declared steerable turn is steered; kind send is not enough', async () => {
  const { r } = await openBusyThread();
  assert.equal(r.live.steerable, true, 'turn.opened stores the boolean it was given');
  delete r.live.steerable;
  assert.equal(r.live.kind, 'send');
  const steers = () => ws.sent.filter((c) => c.type === 'turn.steer');
  assert.equal(chat.submit(r, 'follow up', [], [], r.live.turnId), true);
  assert.equal(steers().length, 0, 'an absent flag queues');
  assert.equal(inputCalls().at(-1).body.content, 'follow up');

  r.live.steerable = false;
  assert.equal(chat.submit(r, 'still no', [], [], r.live.turnId), true);
  assert.equal(steers().length, 0, 'false queues the same way');
  assert.equal(inputCalls().at(-1).body.content, 'still no');

  r.live.steerable = '';
  assert.equal(chat.submit(r, 'blank flag', [], [], r.live.turnId), true);
  assert.equal(steers().length, 0, 'an empty flag is absence');
  assert.equal(inputCalls().at(-1).body.content, 'blank flag');
  assert.equal(state.toasts.length, 0);

  r.live.kind = 'edit';
  r.live.steerable = true;
  assert.equal(chat.submit(r, 'declared', [], [], r.live.turnId), true);
  assert.equal(steers().at(-1).type, 'turn.steer');
  assert.equal(steers().at(-1).payload.content, 'declared', 'kind is not what grants the steer');

  r.live.terminal = { type: 'turn.completed' };
  const queued = inputCalls().length;
  assert.equal(chat.submit(r, 'after the end', [], [], r.live.turnId), true);
  assert.equal(steers().at(-1).payload.content, 'declared', 'an ended turn is not steered again');
  assert.equal(inputCalls().at(-1).body.content, 'after the end');
  assert.equal(inputCalls().length, queued + 1);
  assert.equal(state.toasts.length, 0, 'an ended turn queues with no toast');
});

test('a watched turn takes steerable from the opening frame and the active snapshot', async () => {
  serveThread('c_watch');
  chat.navigate('#/c/c_watch');
  await sleep(40);
  const r = state.rooms.c_watch;
  ws.serve({ type: 'conversation.activity', conversationId: 'c_watch', turnId: 't9', payload: { state: 'opened', kind: 'edit', requestId: 'req-other' } });
  ws.serve({ type: 'turn.opened', conversationId: 'c_watch', turnId: 't9', seq: 0, payload: { steerable: true } });
  await sleep(20);
  assert.equal(r.live.kind, 'edit');
  assert.equal(r.live.steerable, true);
  assert.equal(chat.submit(r, 'into the edit', [], [], 't9'), true);
  assert.equal(ws.sent.at(-1).type, 'turn.steer');

  ws.open();
  await sleep(40);
  const watch = ws.sent.findLast((x) => x.type === 'turn.watch');
  ws.serve({
    type: 'turn.resync_required', requestId: watch.requestId, conversationId: 'c_watch', turnId: 't9',
    payload: { turn: 'active', steerable: false },
  });
  assert.equal(r.live.steerable, false, 'a declared no replaces the earlier yes');
  const queued = inputCalls().length;
  assert.equal(chat.submit(r, 'after the no', [], [], 't9'), true);
  assert.notEqual(ws.sent.at(-1).type, 'turn.steer');
  assert.equal(inputCalls().length, queued + 1);

  ws.open();
  await sleep(40);
  const watch2 = ws.sent.findLast((x) => x.type === 'turn.watch');
  ws.serve({
    type: 'turn.resync_required', requestId: watch2.requestId, conversationId: 'c_watch', turnId: 't9',
    payload: { turn: 'active' },
  });
  assert.equal(r.live.steerable, false, 'a snapshot that omits the flag does not clear a declared no');
});

test('a steer the server never accepted is queued once, with no toast', async () => {
  const { r } = await openBusyThread();
  const cases = [
    { code: 'not_found', message: 'no live turn with that id' },
    { code: 'invalid_argument', message: 'that turn does not take steering' },
    { code: 'queue_full', message: 'turn steering submission bound reached' },
  ];
  for (const err of cases) {
    const before = state.toasts.length;
    const n = inputCalls().length;
    assert.equal(chat.submit(r, 'line ' + err.code, [], [], 't2'), true);
    const steer = ws.sent.at(-1);
    assert.equal(steer.type, 'turn.steer');
    ws.serve({ type: 'error', requestId: steer.requestId, code: err.code, message: err.message });
    await sleep(20);
    assert.equal(r.steers.length, 0);
    assert.equal(inputCalls().length, n + 1, err.code + ' becomes one queue post');
    assert.equal(inputCalls().at(-1).body.content, 'line ' + err.code);
    assert.equal(state.toasts.length, before, err.code + ' does not toast');
    assert.equal(ws.sent.filter((c) => c.type === 'turn.steer' && c.payload.content === 'line ' + err.code).length, 1);
  }
  r.draft = '';
  assert.equal(chat.submit(r, 'bad payload', [], [], 't2'), true);
  const bad = ws.sent.at(-1);
  ws.serve({ type: 'error', requestId: bad.requestId, code: 'invalid_argument', message: 'turn.steer payload is invalid' });
  assert.equal(r.draft, 'bad payload', 'a malformed steer returns to the draft');
  assert.equal(inputCalls().some((c) => c.body.content === 'bad payload'), false);
  assert.equal(state.toasts.at(-1).kind, 'error');
});

test('steer receipts after reconnect reconcile pending, then a failed snapshot', async () => {
  const { r } = await openBusyThread();
  const files = [{ key: 'k1', status: 'ready', id: 'u_1', name: 'shot.png' }];
  assert.equal(chat.submit(r, 'é @dog', [{ kind: 'conversation', id: 'c_dog', label: '@dog', start: 2, end: 6 }], files, 't2'), true);
  const steer = ws.sent.at(-1);

  ws.open(); // reconnect: the live turn is rewatched
  await sleep(40);
  const watch = ws.sent.findLast((x) => x.type === 'turn.watch');
  assert.equal(watch.turnId, 't2');
  ws.serve({
    type: 'turn.resync_required', requestId: watch.requestId, conversationId: 'c_1', turnId: 't2',
    payload: { turn: 'active', steering: [{ inputId: steer.requestId, state: 'pending' }] },
  });
  assert.equal(r.steers[0]?.state, 'pending');
  assert.equal(inputCalls().length, 0, 'a pending steer is not a queue post');
  assert.equal(r.files.length, 0);

  ws.open(); // reconnect again: this time the snapshot is terminal
  await sleep(40);
  const watch2 = ws.sent.findLast((x) => x.type === 'turn.watch');
  const steering = [{ inputId: steer.requestId, state: 'claimed' }];
  r.draft = 'newer';
  ws.serve({
    type: 'turn.resync_required', requestId: watch2.requestId, conversationId: 'c_1', turnId: 't2',
    payload: { turn: 'failed', steering, terminal: { status: 502, code: 'upstream', message: 'upstream down', userMessagePersisted: true, steering } },
  });
  await sleep(60);
  assert.equal(r.failed?.status, 502);
  assert.equal(r.steers.length, 0);
  assert.equal(inputCalls().length, 0);
  assert.equal(r.draft, 'newer', 'a reconnect does not restore a claimed steer into the draft');
  assert.equal(r.files.length, 0);
  assert.equal(r.refs.length, 0);
  assert.equal(sentTurns().length, 1, 'no automatic send after a failed snapshot');
  assert.equal(state.toasts.some((t) => /back in the draft/.test(t.message)), false);
});

test('a never-saved first turn returns its draft, steers, and files home — the queue stays the server\'s', async () => {
  serveThread('c_1', { infoFails: 99 });
  const cmd = firstSend('hello');
  opened(cmd, 'c_1', 't1', { steerable: true });
  await sleep(10);
  const r = state.rooms.c_1;
  const files = [{ key: 'k1', status: 'ready', id: 'u_1', name: 'shot.png' }];
  assert.equal(chat.submit(r, '', [], files, 't1'), true);
  const steer = ws.sent.at(-1);
  assert.equal(chat.submit(r, 'later'), true, 'a later send queues behind the busy turn');
  await sleep(20);
  assert.equal(inputCalls().length, 1, 'the later send is a durable queue post');
  r.draft = '  @cat  ';
  r.refs = [{ kind: 'conversation', id: 'c_cat', label: '@cat', start: 2, end: 6 }];

  terminal(cmd, 'turn.failed', 'c_1', {
    status: 502, code: 'upstream', message: 'upstream down', userMessagePersisted: false,
    steering: [{ inputId: steer.requestId, state: 'pending' }],
  }, 't1');
  await sleep(300);
  const home = chat.freshRoom();
  assert.equal(home.draft, 'hello\n  @cat  ');
  const cr = home.refs.find((x) => x.id === 'c_cat');
  assert.deepEqual([cr.start, cr.end], [8, 12]);
  assert.equal(home.draft.includes('later'), false, 'the queued input is the server\'s record — a dropped room takes it, the draft does not');
  assert.deepEqual(home.files, files);
  assert.equal(sentTurns().length, 1, 'no automatic send after the move home');
});

test('a quote is a Markdown blockquote, capped', () => {
  assert.equal(chat.quoteBlock('  one\r\n\r\ntwo  '), '> one\n>\n> two');
  assert.equal(chat.quoteBlock('   '), '');
  const long = chat.quoteBlock('x'.repeat(chat.QUOTE_LIMIT + 50));
  assert.equal(long, '> ' + 'x'.repeat(chat.QUOTE_LIMIT) + '…');
});

test('a quote rides above the draft and is written ahead of its text when sent', () => {
  const r = chat.room('c_quote');
  r.draft = '@cat look';
  r.refs = [{ kind: 'conversation', id: 'c_cat', label: '@cat', start: 0, end: 4 }];
  assert.equal(chat.addQuote(r, ' a\nb ', ' why? '), true);
  assert.equal(chat.addQuote(r, 'c'), true);
  assert.equal(chat.addQuote(r, ' '), false);
  assert.equal(r.draft, '@cat look', 'the draft text is untouched');
  assert.deepEqual(r.quotes.map((q) => [q.text, q.reply]), [['a\nb', 'why?'], ['c', '']]);
  assert.equal(r.caret, r.draft.length);
  const out = chat.quotedDraft(r.quotes, r.draft, r.refs);
  assert.equal(out.text, '> a\n> b\n\nwhy?\n\n> c\n\n@cat look');
  assert.equal(out.text.slice(out.refs[0].start, out.refs[0].end), '@cat');
  assert.equal(chat.quotedDraft(r.quotes, '', []).text, '> a\n> b\n\nwhy?\n\n> c', 'a quote alone is a message');
  assert.deepEqual(chat.quotedDraft([], 'x', r.refs), { text: 'x', refs: r.refs });
  chat.removeQuote(r, r.quotes[0].key);
  assert.deepEqual(r.quotes.map((q) => q.text), ['c']);
});

test('a side chat opens the new-thread composer on the origin runtime, project, and a link back', async () => {
  const origin = chat.room('c_side');
  origin.info = { id: 'c_side', title: 'Plan [v2]', runtime: 'agent', agentId: 'claude', modelId: 'opus', projectId: 'p_1', workspace: '/w' };
  const home = chat.freshRoom();
  home.draft = 'unsent';
  assert.equal(chat.startSideChat(origin, 'the bit', 'and this?'), true);
  await sleep(5);
  assert.equal(location.hash, '#/');
  assert.equal(home.draft, '');
  assert.equal(chat.quotedDraft(home.quotes, home.draft).text, 'From [Plan \\[v2\\]](/#/c/c_side):\n\n> the bit\n\nand this?');
  assert.deepEqual(home.sel, { runtime: 'agent', agentId: 'claude', modelId: 'opus' });
  assert.equal(state.newProjectId, 'p_1');
  assert.deepEqual(home.sideOf, { id: 'c_side', title: 'Plan [v2]' });
  assert.equal(sentTurns().filter((c) => c.payload?.content?.includes('the bit')).length, 0, 'nothing runs until the owner sends');
  // The replaced draft comes back with Undo. Its button takes the toast down first.
  const undo = state.toasts.at(-1);
  dismissToast(undo.id);
  undo.action.run();
  assert.equal(home.draft, 'unsent');
  assert.deepEqual(home.quotes, []);
  assert.equal(home.sideOf, null);

  const plain = chat.room('c_side2');
  plain.info = { id: 'c_side2', title: 'API', runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'high', upstream: 'u', workspace: '/w2' };
  chat.startSideChat(plain, 'x');
  assert.deepEqual(home.sel, { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'high', upstream: 'u', workspace: '/w2' });
  assert.equal(state.newProjectId, '');
  home.draft = ''; home.quotes = []; home.sel = {}; home.sideOf = null;
});

test('a new thread starts on the owner default, and a pick or a binding wins over it', () => {
  const saved = state.threadDefault;
  state.prefs.lastModel = { runtime: 'harness', providerId: 'p_last', modelId: 'm_last', effort: 'high' };
  state.threadDefault = { agent: 'claude', provider: '', model: 'opus' };
  const home = chat.freshRoom();
  home.sel = {};
  assert.deepEqual([chat.selection(home).agentId, chat.selection(home).modelId, chat.selection(home).effort], ['claude', 'opus', 'default']);
  state.threadDefault = { agent: '', provider: 'or', model: 'gpt', effort: 'max' };
  assert.deepEqual([chat.selection(home).providerId, chat.selection(home).modelId, chat.selection(home).effort], ['or', 'gpt', 'max']);
  home.sel = { runtime: 'harness', providerId: 'p2', modelId: 'm2' };
  assert.equal(chat.selection(home).providerId, 'p2', 'a pick in the composer wins');
  home.sel = {};
  const bound = chat.room('c_bound_default');
  bound.info = { id: 'c_bound_default', runtime: 'harness', providerId: 'px', modelId: 'mx' };
  assert.equal(chat.selection(bound).providerId, 'px', 'a started thread keeps its own');
  state.threadDefault = null;
  assert.equal(chat.selection(home).providerId, 'p_last', 'unset falls back to the last pick');
  state.threadDefault = saved;
});

// A threads default naming a fusion the client knows binds the fresh room
// to the fusion's lead, and the first send carries the lead's runtime with
// the fusion id — the server resolves the fusion authoritatively.
test('a fusion threads default binds a fresh room to the fusion lead and rides its first send', () => {
  const savedDefault = state.threadDefault;
  const savedFusions = state.fusions;
  const savedLast = state.prefs.lastModel;
  try {
    state.prefs.lastModel = { runtime: 'harness', providerId: 'p_last', modelId: 'm_last' };
    state.threadDefault = { agent: '', provider: '', model: '', fusion: 'fusion_pair' };
    state.fusions = { items: [{ id: 'fusion_pair', name: 'Pair',
      lead: { agentId: '', providerId: 'pf', modelId: 'mf', effort: 'high' }, sidekick: {} }], status: 'ready', error: null };
    const home = chat.freshRoom();
    home.sel = {};
    const sel = chat.selection(home);
    assert.equal(sel.runtime, 'harness');
    assert.equal(sel.providerId, 'pf');
    assert.equal(sel.modelId, 'mf');
    assert.equal(sel.fusionId, 'fusion_pair');
    home.draft = '';
    assert.equal(chat.submit(home, 'hello'), true);
    const cmd = sentTurns().at(-1);
    assert.equal(cmd.payload.providerId, 'pf');
    assert.equal(cmd.payload.modelId, 'mf');
    assert.equal(cmd.payload.fusionId, 'fusion_pair', 'the fusion id rides the first send');
  } finally {
    state.threadDefault = savedDefault;
    state.fusions = savedFusions;
    state.prefs.lastModel = savedLast;
  }
});

// The same default on an agent-led fusion binds the room to the agent and
// its model — the picker's agent branch, not a provider pair.
test('an agent-led fusion default binds the fresh room to the agent', () => {
  const savedDefault = state.threadDefault;
  const savedFusions = state.fusions;
  const savedLast = state.prefs.lastModel;
  try {
    state.prefs.lastModel = undefined;
    state.threadDefault = { agent: '', provider: '', model: '', fusion: 'fusion_agent' };
    state.fusions = { items: [{ id: 'fusion_agent', name: 'Agent pair',
      lead: { agentId: 'claude', providerId: '', modelId: 'opus' }, sidekick: {} }], status: 'ready', error: null };
    const home = chat.freshRoom();
    home.sel = {};
    const sel = chat.selection(home);
    assert.equal(sel.runtime, 'agent');
    assert.equal(sel.agentId, 'claude');
    assert.equal(sel.modelId, 'opus');
    assert.equal(sel.fusionId, 'fusion_agent');
    home.draft = '';
    assert.equal(chat.submit(home, 'hello'), true);
    const cmd = sentTurns().at(-1);
    assert.equal(cmd.payload.agentId, 'claude');
    assert.equal(cmd.payload.modelId, 'opus');
    assert.equal(cmd.payload.fusionId, 'fusion_agent');
    assert.equal(cmd.payload.providerId, undefined, 'an agent lead sends no provider pair');
  } finally {
    state.threadDefault = savedDefault;
    state.fusions = savedFusions;
    state.prefs.lastModel = savedLast;
  }
});

// A fusion id the client cannot see — deleted since the settings were read,
// or the catalog has not answered — invents no runtime, but the fresh room
// still carries the id: the server decides whether the fusion lives (it
// overrides the fallback runtime) or is gone (the fallback runs).
test('a fusion default missing from the catalog keeps the fallback runtime and still sends the id', () => {
  const savedDefault = state.threadDefault;
  const savedFusions = state.fusions;
  const savedLast = state.prefs.lastModel;
  try {
    state.prefs.lastModel = { runtime: 'harness', providerId: 'p_last', modelId: 'm_last', effort: 'high' };
    state.threadDefault = { agent: '', provider: '', model: '', fusion: 'fusion_gone' };
    state.fusions = { items: [], status: 'ready', error: null };
    const home = chat.freshRoom();
    home.sel = {};
    const sel = chat.selection(home);
    assert.equal(sel.providerId, 'p_last', 'the browser last pick is the fallback');
    assert.equal(sel.modelId, 'm_last');
    assert.equal(sel.fusionId, 'fusion_gone');
    home.draft = '';
    assert.equal(chat.submit(home, 'hello'), true);
    const cmd = sentTurns().at(-1);
    assert.equal(cmd.payload.providerId, 'p_last');
    assert.equal(cmd.payload.modelId, 'm_last');
    assert.equal(cmd.payload.fusionId, 'fusion_gone', 'the server decides deletion vs existing fusion');
  } finally {
    state.threadDefault = savedDefault;
    state.fusions = savedFusions;
    state.prefs.lastModel = savedLast;
  }
});

// With no runtime anywhere — catalog unread, nothing picked, no last model —
// a fusion default alone still sends: the server resolves the lead.
test('a fusion default with no client runtime still sends', () => {
  const savedDefault = state.threadDefault;
  const savedFusions = state.fusions;
  const savedLast = state.prefs.lastModel;
  try {
    state.prefs.lastModel = undefined;
    state.threadDefault = { agent: '', provider: '', model: '', fusion: 'fusion_pair' };
    state.fusions = { items: [], status: 'loading', error: null };
    const home = chat.freshRoom();
    home.sel = {};
    assert.equal(chat.selection(home).fusionId, 'fusion_pair');
    home.draft = '';
    assert.equal(chat.submit(home, 'hello'), true, 'the fusion id is enough to send');
    const cmd = sentTurns().at(-1);
    assert.equal(cmd.payload.fusionId, 'fusion_pair');
    assert.equal(cmd.payload.providerId, undefined);
    assert.equal(cmd.payload.modelId, undefined);
  } finally {
    state.threadDefault = savedDefault;
    state.fusions = savedFusions;
    state.prefs.lastModel = savedLast;
  }
});

// A fresh draft's own pick — or the browser's last model — can name a
// provider or model the catalog no longer holds, and it outranks the
// configured New threads default. Once the catalog has answered, the
// stale choice is ignored: the default takes over only while its own
// provider+model pair is live, and otherwise the draft shows no model so
// the send refuses rather than carrying dead ids. A started thread keeps
// its binding — the server owns its fallback.
const liveCatalog = () => ({ status: 'ready', error: null, items: [
  { id: 'por', name: 'Provider', models: [{ id: 'gpt', name: 'GPT' }] },
  { id: 'px', name: 'Extra', models: [{ id: 'mx', name: 'MX' }] },
] });

test('a fresh pick on a deleted provider resolves the live threads default', () => {
  const savedProviders = state.providers;
  const savedDefault = state.threadDefault;
  const savedLast = state.prefs.lastModel;
  try {
    state.providers = liveCatalog();
    state.threadDefault = { agent: '', provider: 'por', model: 'gpt', effort: 'high' };
    state.prefs.lastModel = undefined;
    const home = chat.freshRoom();
    home.draft = 'keep me';
    home.sel = { runtime: 'harness', providerId: 'gone-p', modelId: 'gone-m', workspace: '/w' };
    const sel = chat.selection(home);
    assert.deepEqual([sel.providerId, sel.modelId], ['por', 'gpt'], 'the dead pick did not resolve to the default');
    assert.equal(sel.workspace, '/w', 'the draft workspace is untouched');
    assert.equal(home.draft, 'keep me');
    assert.equal(chat.submit(home, 'hello'), true);
    const cmd = sentTurns().at(-1);
    assert.deepEqual([cmd.payload.providerId, cmd.payload.modelId], ['por', 'gpt'], 'the send carried the dead ids');
    assert.equal(cmd.payload.workspace, '/w');
  } finally {
    state.providers = savedProviders;
    state.threadDefault = savedDefault;
    state.prefs.lastModel = savedLast;
  }
});

test('a fresh pick on a deleted model resolves the live threads default', () => {
  const savedProviders = state.providers;
  const savedDefault = state.threadDefault;
  const savedLast = state.prefs.lastModel;
  try {
    state.providers = liveCatalog();
    state.threadDefault = { agent: '', provider: 'por', model: 'gpt' };
    state.prefs.lastModel = undefined;
    const home = chat.freshRoom();
    home.draft = '';
    home.sel = { runtime: 'harness', providerId: 'por', modelId: 'gone-m' };
    const sel = chat.selection(home);
    assert.deepEqual([sel.providerId, sel.modelId], ['por', 'gpt'], 'the dead model did not resolve to the default');
    assert.equal(chat.submit(home, 'hello'), true);
    const cmd = sentTurns().at(-1);
    assert.deepEqual([cmd.payload.providerId, cmd.payload.modelId], ['por', 'gpt'], 'the send carried the dead model id');
  } finally {
    state.providers = savedProviders;
    state.threadDefault = savedDefault;
    state.prefs.lastModel = savedLast;
  }
});

test('a valid fresh pick still wins over the default once the catalog answers', () => {
  const savedProviders = state.providers;
  const savedDefault = state.threadDefault;
  const savedLast = state.prefs.lastModel;
  try {
    state.providers = liveCatalog();
    state.threadDefault = { agent: '', provider: 'por', model: 'gpt' };
    state.prefs.lastModel = undefined;
    const home = chat.freshRoom();
    home.draft = '';
    home.sel = { runtime: 'harness', providerId: 'px', modelId: 'mx' };
    const sel = chat.selection(home);
    assert.deepEqual([sel.providerId, sel.modelId], ['px', 'mx'], 'a live pick was overridden');
    assert.equal(chat.submit(home, 'hello'), true);
    const cmd = sentTurns().at(-1);
    assert.deepEqual([cmd.payload.providerId, cmd.payload.modelId], ['px', 'mx']);
  } finally {
    state.providers = savedProviders;
    state.threadDefault = savedDefault;
    state.prefs.lastModel = savedLast;
  }
});

test('an unanswered catalog keeps the fresh pick as it was', () => {
  const savedProviders = state.providers;
  const savedDefault = state.threadDefault;
  const savedLast = state.prefs.lastModel;
  try {
    state.threadDefault = { agent: '', provider: 'por', model: 'gpt' };
    state.prefs.lastModel = undefined;
    const home = chat.freshRoom();
    home.draft = '';
    home.sel = { runtime: 'harness', providerId: 'gone-p', modelId: 'gone-m' };
    for (const status of ['loading', 'error']) {
      state.providers = { status, error: status === 'error' ? 'nope' : null, items: [] };
      const sel = chat.selection(home);
      assert.deepEqual([sel.providerId, sel.modelId], ['gone-p', 'gone-m'],
        `a ${status} catalog must not rewrite the pick`);
    }
    state.providers = { status: 'error', error: 'nope', items: [] };
    assert.equal(chat.submit(home, 'hello'), true, 'the retained pick still sends while the catalog is unread');
    const cmd = sentTurns().at(-1);
    assert.deepEqual([cmd.payload.providerId, cmd.payload.modelId], ['gone-p', 'gone-m']);
  } finally {
    state.providers = savedProviders;
    state.threadDefault = savedDefault;
    state.prefs.lastModel = savedLast;
  }
});

test('a stale pick with no live default refuses and keeps the draft', () => {
  const savedProviders = state.providers;
  const savedDefault = state.threadDefault;
  const savedLast = state.prefs.lastModel;
  try {
    state.providers = liveCatalog();
    const home = chat.freshRoom();
    home.draft = 'keep me';
    home.sel = { runtime: 'harness', providerId: 'gone-p', modelId: 'gone-m', effort: 'low', upstream: 'u-stale' };
    // No threads default at all.
    state.threadDefault = null;
    state.prefs.lastModel = undefined;
    let sel = chat.selection(home);
    assert.deepEqual([sel.runtime, sel.providerId, sel.modelId], ['', '', ''], 'the dead pick still showed');
    assert.deepEqual([sel.effort, sel.upstream], ['default', ''], 'the dead pick\'s options leaked into the empty selection');
    const before = sentTurns().length;
    assert.equal(chat.submit(home, 'hello'), false, 'the dead pick sent anyway');
    assert.equal(sentTurns().length, before, 'a turn.send went out');
    assert.equal(state.toasts.at(-1).message, 'Choose a model before sending.');
    assert.equal(home.draft, 'keep me', 'the refused send lost the draft');
    // A default whose own pair is gone is no default either.
    state.threadDefault = { agent: '', provider: 'gone-d', model: 'x' };
    sel = chat.selection(home);
    assert.deepEqual([sel.runtime, sel.providerId, sel.modelId], ['', '', ''], 'the dead default still showed');
    assert.deepEqual([sel.effort, sel.upstream], ['default', '']);
    assert.equal(chat.submit(home, 'hello'), false);
    assert.equal(sentTurns().length, before);
    assert.equal(home.draft, 'keep me');
    // The browser's last model is the same stale preference.
    state.threadDefault = null;
    state.prefs.lastModel = { runtime: 'harness', providerId: 'gone-l', modelId: 'm' };
    home.sel = {};
    sel = chat.selection(home);
    assert.deepEqual([sel.runtime, sel.providerId, sel.modelId], ['', '', ''], 'the dead last pick still showed');
    assert.equal(chat.submit(home, 'hello'), false);
    assert.equal(sentTurns().length, before);
  } finally {
    state.providers = savedProviders;
    state.threadDefault = savedDefault;
    state.prefs.lastModel = savedLast;
  }
});

test('a started thread keeps its stored binding when the catalog answers', () => {
  const savedProviders = state.providers;
  const savedDefault = state.threadDefault;
  const savedLast = state.prefs.lastModel;
  try {
    state.providers = liveCatalog();
    state.threadDefault = { agent: '', provider: 'por', model: 'gpt' };
    state.prefs.lastModel = undefined;
    const r = chat.room('c_gone');
    r.info = { id: 'c_gone', runtime: 'harness', providerId: 'gone-p', modelId: 'gone-m' };
    const sel = chat.selection(r);
    assert.deepEqual([sel.providerId, sel.modelId], ['gone-p', 'gone-m'], 'the room binding was rewritten');
    r.draft = '';
    assert.equal(chat.submit(r, 'hello'), true);
    const cmd = sentTurns().at(-1);
    assert.deepEqual([cmd.payload.providerId, cmd.payload.modelId], ['gone-p', 'gone-m'],
      'the send did not carry the room\'s own binding for the server fallback');
  } finally {
    state.providers = savedProviders;
    state.threadDefault = savedDefault;
    state.prefs.lastModel = savedLast;
  }
});

test('a stale pick\'s effort and upstream do not leak onto the default', () => {
  const savedProviders = state.providers;
  const savedDefault = state.threadDefault;
  const savedLast = state.prefs.lastModel;
  try {
    state.providers = liveCatalog();
    state.threadDefault = { agent: '', provider: 'por', model: 'gpt', effort: 'max' };
    state.prefs.lastModel = undefined;
    const home = chat.freshRoom();
    home.draft = '';
    home.sel = { runtime: 'harness', providerId: 'gone-p', modelId: 'gone-m', effort: 'low', upstream: 'u-stale' };
    const sel = chat.selection(home);
    assert.deepEqual([sel.providerId, sel.modelId, sel.effort, sel.upstream], ['por', 'gpt', 'max', ''],
      'the replacement kept the deleted choice\'s options');
    assert.equal(chat.submit(home, 'hello'), true);
    const cmd = sentTurns().at(-1);
    assert.equal(cmd.payload.effort, 'max', 'the send did not carry the default\'s effort');
    assert.equal(cmd.payload.upstream, undefined, 'the deleted upstream pin rode the send');
  } finally {
    state.providers = savedProviders;
    state.threadDefault = savedDefault;
    state.prefs.lastModel = savedLast;
  }
});

test('a fusion on the draft or the default keeps the stale choice untouched', () => {
  const savedProviders = state.providers;
  const savedDefault = state.threadDefault;
  const savedLast = state.prefs.lastModel;
  const savedFusions = state.fusions;
  try {
    state.providers = liveCatalog();
    state.threadDefault = { agent: '', provider: 'por', model: 'gpt' };
    state.prefs.lastModel = undefined;
    state.fusions = { items: [{ id: 'fp', name: 'Pair',
      lead: { agentId: '', providerId: 'pf', modelId: 'mf' }, sidekick: {} }], status: 'ready', error: null };
    const home = chat.freshRoom();
    home.draft = '';
    // A fusion staged on the draft: the correction does not run.
    home.sel = { runtime: 'harness', providerId: 'gone-p', modelId: 'gone-m', fusionId: 'f1' };
    let sel = chat.selection(home);
    assert.deepEqual([sel.providerId, sel.modelId, sel.fusionId], ['gone-p', 'gone-m', 'f1'],
      'a draft fusion pick was rewritten');
    assert.equal(chat.submit(home, 'hello'), true);
    let cmd = sentTurns().at(-1);
    assert.deepEqual([cmd.payload.providerId, cmd.payload.modelId, cmd.payload.fusionId], ['gone-p', 'gone-m', 'f1']);
    // A fusion as the configured default: same — the fusion resolution is untouched.
    home.sel = { runtime: 'harness', providerId: 'gone-p', modelId: 'gone-m' };
    state.threadDefault = { agent: '', provider: '', model: '', fusion: 'fp' };
    sel = chat.selection(home);
    assert.deepEqual([sel.providerId, sel.modelId, sel.fusionId], ['gone-p', 'gone-m', 'fp'],
      'a fusion default was rewritten');
    assert.equal(chat.submit(home, 'hello'), true);
    cmd = sentTurns().at(-1);
    assert.deepEqual([cmd.payload.providerId, cmd.payload.modelId, cmd.payload.fusionId], ['gone-p', 'gone-m', 'fp']);
  } finally {
    state.providers = savedProviders;
    state.threadDefault = savedDefault;
    state.prefs.lastModel = savedLast;
    state.fusions = savedFusions;
  }
});

// A corrected first send opens the room on the default, but the draft's sel
// still holds the dead pick — the minted room must not keep showing or
// sending it. The reconcile fires only while the inherited pick is still
// exactly the stale binding captured at send.
test('a corrected first send leaves the minted room on the default binding', async () => {
  const savedProviders = state.providers;
  const savedDefault = state.threadDefault;
  const savedLast = state.prefs.lastModel;
  try {
    state.providers = liveCatalog();
    state.threadDefault = { agent: '', provider: 'por', model: 'gpt', effort: 'high' };
    state.prefs.lastModel = undefined;
    serveThread('c_minted', { info: { runtime: 'harness', providerId: 'por', modelId: 'gpt' } });
    const home = chat.freshRoom();
    home.draft = '';
    home.sel = { runtime: 'harness', providerId: 'gone-p', modelId: 'gone-m', effort: 'low', upstream: 'u-stale', workspace: '/w', personaId: 'author' };
    assert.equal(chat.submit(home, 'hello'), true);
    const cmd = sentTurns().at(-1);
    assert.deepEqual([cmd.payload.providerId, cmd.payload.modelId], ['por', 'gpt'], 'the first send did not carry the default');
    opened(cmd, 'c_minted');
    await sleep(20);
    const r = state.rooms.c_minted;
    const sel = chat.selection(r);
    assert.deepEqual([sel.providerId, sel.modelId], ['por', 'gpt'], 'the minted room kept the dead pick');
    assert.deepEqual([sel.effort, sel.upstream], ['high', ''], 'the minted room kept the dead pick\'s options');
    assert.equal(sel.workspace, '/w', 'the reconcile dropped the workspace');
    assert.equal(sel.personaId, 'author', 'the reconcile dropped the persona');
    terminal(cmd, 'turn.completed', 'c_minted', { userMessagePersisted: true });
    await sleep(30);
    r.draft = '';
    assert.equal(chat.submit(r, 'again'), true);
    const follow = sentTurns().at(-1);
    assert.deepEqual([follow.payload.providerId, follow.payload.modelId], ['por', 'gpt'], 'the follow-up send carried the dead provider');
    assert.equal(follow.payload.effort, 'high');
  } finally {
    state.providers = savedProviders;
    state.threadDefault = savedDefault;
    state.prefs.lastModel = savedLast;
  }
});

test('a pick changed after send but before turn.opened is not reconciled away', async () => {
  const savedProviders = state.providers;
  const savedDefault = state.threadDefault;
  const savedLast = state.prefs.lastModel;
  try {
    state.providers = liveCatalog();
    state.threadDefault = { agent: '', provider: 'por', model: 'gpt' };
    state.prefs.lastModel = undefined;
    serveThread('c_newer', { info: { runtime: 'harness', providerId: 'px', modelId: 'mx' } });
    const home = chat.freshRoom();
    home.draft = '';
    home.sel = { runtime: 'harness', providerId: 'gone-p', modelId: 'gone-m' };
    assert.equal(chat.submit(home, 'hello'), true);
    const cmd = sentTurns().at(-1);
    chat.setSelection(home, { runtime: 'harness', agentId: '', providerId: 'px', modelId: 'mx', effort: 'default', upstream: '', fusionId: '' });
    opened(cmd, 'c_newer');
    await sleep(20);
    const sel = chat.selection(state.rooms.c_newer);
    assert.deepEqual([sel.providerId, sel.modelId], ['px', 'mx'], 'the reconcile overwrote the newer pick');
  } finally {
    state.providers = savedProviders;
    state.threadDefault = savedDefault;
    state.prefs.lastModel = savedLast;
  }
});

test('a workspace change after send keeps the reconcile on the binding', async () => {
  const savedProviders = state.providers;
  const savedDefault = state.threadDefault;
  const savedLast = state.prefs.lastModel;
  try {
    state.providers = liveCatalog();
    state.threadDefault = { agent: '', provider: 'por', model: 'gpt' };
    state.prefs.lastModel = undefined;
    serveThread('c_ws', { info: { runtime: 'harness', providerId: 'por', modelId: 'gpt' } });
    const home = chat.freshRoom();
    home.draft = '';
    home.sel = { runtime: 'harness', providerId: 'gone-p', modelId: 'gone-m', workspace: '/w', personaId: 'author' };
    assert.equal(chat.submit(home, 'hello'), true);
    const cmd = sentTurns().at(-1);
    chat.setSelection(home, { workspace: '/other' });
    opened(cmd, 'c_ws');
    await sleep(20);
    const sel = chat.selection(state.rooms.c_ws);
    assert.deepEqual([sel.providerId, sel.modelId], ['por', 'gpt'], 'the reconcile skipped a sel that only moved workspace');
    assert.equal(sel.workspace, '/other', 'the reconcile restored the stale workspace');
    assert.equal(sel.personaId, 'author');
  } finally {
    state.providers = savedProviders;
    state.threadDefault = savedDefault;
    state.prefs.lastModel = savedLast;
  }
});

test('a refused corrected send keeps the draft and a newer pick still sends', () => {
  const savedProviders = state.providers;
  const savedDefault = state.threadDefault;
  const savedLast = state.prefs.lastModel;
  try {
    state.providers = liveCatalog();
    state.threadDefault = null;
    state.prefs.lastModel = undefined;
    const home = chat.freshRoom();
    home.draft = 'keep me';
    home.sel = { runtime: 'harness', providerId: 'gone-p', modelId: 'gone-m' };
    const before = sentTurns().length;
    assert.equal(chat.submit(home, 'hello'), false, 'the dead pick sent anyway');
    assert.equal(sentTurns().length, before);
    assert.equal(home.draft, 'keep me', 'the refused send lost the draft');
    assert.equal(home.sel.providerId, 'gone-p', 'the refusal rewrote the pick');
    chat.setSelection(home, { runtime: 'harness', agentId: '', providerId: 'px', modelId: 'mx', effort: 'default', upstream: '', fusionId: '' });
    assert.equal(chat.submit(home, 'hello'), true, 'the newer pick did not send');
    const cmd = sentTurns().at(-1);
    assert.deepEqual([cmd.payload.providerId, cmd.payload.modelId], ['px', 'mx']);
  } finally {
    state.providers = savedProviders;
    state.threadDefault = savedDefault;
    state.prefs.lastModel = savedLast;
  }
});

// The purge is honest in both directions: a confirmed DELETE empties the
// client's threads, lists, and route; a refused one keeps everything.
test('deleteAllRooms empties local thread state after the server confirms', async () => {
  chat.room('c_1');
  chat.room('c_2');
  state.convs = { items: [{ id: 'c_1' }], total: 1, hasMore: false, status: 'ready', error: null, more: false };
  state.projectThreads = { p1: [{ id: 'c_1' }] };
  mockApi({
    'GET /api/conversations/c_1/messages': () => [200, { messages: [], effectiveStart: 0, total: 0 }],
    'GET /api/conversations/c_1': () => ({ id: 'c_1', title: 'T', workspace: '' }),
    'DELETE /api/conversations': () => [200, { deleted: 2 }],
    'GET /api/conversations': () => ({ data: [], total: 0, hasMore: false }),
    'GET /api/projects': () => ({ data: [] }),
  });
  chat.navigate('#/c/c_1');
  await sleep(0); // let the route open the room
  const res = await chat.deleteAllRooms();
  assert.equal(res.deleted, 2);
  assert.ok(calls.some((c) => c.method === 'DELETE' && c.url === '/api/conversations' && c.body.confirm === 'DELETE'),
    'the confirm word went out');
  // Every thread room is gone; the fresh home composer that navigating
  // '#/' creates is not a thread.
  assert.deepEqual(Object.keys(state.rooms), ['new']);
  assert.deepEqual(state.convs.items, []);
  assert.deepEqual(state.projectThreads, {});
  await sleep(0);
  assert.equal(state.route.view, 'home');
});

test('a failed purge keeps every local thread trace', async () => {
  const r = chat.room('c_1');
  r.draft = 'keep me';
  state.convs = { items: [{ id: 'c_1' }], total: 1, hasMore: false, status: 'ready', error: null, more: false };
  mockApi({ 'DELETE /api/conversations': () => [500, { code: 'stuck', detail: 'uploads busy' }] });
  await assert.rejects(() => chat.deleteAllRooms());
  assert.ok(state.rooms.c_1, 'the room stays');
  assert.equal(state.rooms.c_1.draft, 'keep me');
  assert.equal(state.convs.items.length, 1);
});

// ---------- a rename against a read already in flight ----------

// A pull that started before a change must not put the old value back: the
// thread list and the room record are pulls, and with several rooms live one
// is almost always in flight when the owner renames.
function heldReads() {
  let release;
  const gate = new Promise((r) => { release = r; });
  return { gate, release };
}

test('a rename is not undone by a thread list that started before it', async () => {
  const { gate, release } = heldReads();
  let title = 'Old title';
  mockApi({
    'GET /api/conversations/c_1/messages': () => ({ messages: [], effectiveStart: 0, total: 0 }),
    'GET /api/conversations/c_1': () => ({ id: 'c_1', title, workspace: '' }),
    'GET /api/conversations': async () => {
      const seen = title; // the page as the server had it when the read began
      await gate;
      return { data: [{ id: 'c_1', title: seen, activeTurnId: null, activeTurnKind: null }], page: { total: 1 } };
    },
    'GET /api/context': { estimate: 1, total: 2 },
    'PATCH /api/conversations/c_1': (call) => { title = call.body.title; return { id: 'c_1', title, workspace: '' }; },
    'GET /api/projects': { data: [] },
  });
  chat.navigate('#/c/c_1');
  await sleep(30);
  const r = state.rooms.c_1;
  const pending = chat.loadConversations(); // holds the pre-rename page
  await sleep(10);
  await chat.rename(r, 'New title');
  assert.equal(r.info.title, 'New title');
  release();
  await pending;
  await sleep(40);
  assert.equal(r.info.title, 'New title', 'the room keeps the name it was given');
  const row = state.convs.items.find((x) => x.id === 'c_1');
  assert.equal(row?.title, 'New title', 'the list row shows the new name');
});

test('a rename is not undone by a room record read that started before it', async () => {
  const { gate, release } = heldReads();
  let title = 'Old title';
  mockApi({
    'GET /api/conversations/c_1/messages': () => ({ messages: [], effectiveStart: 0, total: 0 }),
    'GET /api/conversations/c_1': async () => {
      const seen = title; // the record as the server had it when the read began
      await gate;
      return { id: 'c_1', title: seen, workspace: '' };
    },
    'GET /api/conversations': { data: [{ id: 'c_1', title, activeTurnId: null, activeTurnKind: null }], page: { total: 1 } },
    'GET /api/context': { estimate: 1, total: 2 },
    'PATCH /api/conversations/c_1': (call) => { title = call.body.title; return { id: 'c_1', title, workspace: '' }; },
    'GET /api/projects': { data: [] },
  });
  chat.navigate('#/c/c_1'); // its record read is held at the gate
  await sleep(30);
  const r = state.rooms.c_1;
  await chat.rename(r, 'New title');
  release();
  await sleep(60);
  assert.equal(r.info.title, 'New title', 'the late record does not overwrite the rename');
  assert.equal(r.infoStatus, 'ready');
});

// Pulls keep coming; what they answer is compared with what is on screen. An
// answer that says the same thing writes nothing — no new row object, no
// header swap, no render — while a different answer is applied.
test('a pull that answers with what is already shown writes nothing', async () => {
  const thread = { id: 'c_1', title: 'Same title', activeTurnId: null, activeTurnKind: null };
  mockApi({
    'GET /api/conversations/c_1/messages': () => ({ messages: [], effectiveStart: 0, total: 0 }),
    'GET /api/conversations/c_1': () => ({ id: 'c_1', title: 'Same title', workspace: '', messageCount: 3 }),
    'GET /api/conversations': { data: [thread], page: { total: 1 } },
    'GET /api/context': { estimate: 1, total: 2 },
    'GET /api/projects': { data: [] },
  });
  chat.navigate('#/c/c_1');
  await sleep(40);
  await chat.loadConversations(); // settle the list on this mock's answer
  const r = state.rooms.c_1;
  const row = state.convs.items.find((x) => x.id === 'c_1');
  const info = r.info;
  await chat.loadConversations(); // the same answer again
  await sleep(20);
  assert.equal(state.convs.items.find((x) => x.id === 'c_1'), row, 'the list keeps its row object');
  r.infoStale = true;
  await chat.openRoom('c_1');
  await sleep(20);
  assert.equal(r.info, info, 'the header keeps its record object');
  assert.equal(r.info.title, 'Same title');
});

// ---------- a steer the store already holds ----------

// A tab that reloads mid-turn reads the room (the steered input is already a
// user message there) and then replays the journal, which carries the same
// steer. The transcript draws it once — from the record, annotations and all.
test('a replayed steer is drawn once, from the history row that carries its inputId', async () => {
  const messages = [
    { id: 'm1', role: 'user', content: 'mulai' },
    // The folded record: its own id is the join key; inputId stays the
    // request/acceptance id and is never what the frame names.
    { id: 'm2', role: 'user', content: 'tambahan', inputId: 'req-1', steer: true, annotations: [{ marker: 1, comment: 'catatan' }] },
  ];
  serveThread('c_1', { messages });
  chat.navigate('#/c/c_1');
  await sleep(40);
  const r = state.rooms.c_1;
  // another tab (or a reload) watches the running turn from its first frame
  ws.serve({ type: 'conversation.activity', conversationId: 'c_1', turnId: 't9', payload: { state: 'opened', kind: 'send', requestId: 'req-other' } });
  ws.serve({ type: 'turn.opened', conversationId: 'c_1', turnId: 't9', seq: 0, payload: { startedAt: Date.now() } });
  ws.serve({ type: 'turn.steer', conversationId: 'c_1', turnId: 't9', seq: 1, payload: { inputId: 'req-1', recordId: 'm2', text: 'tambahan', final: true } });
  ws.serve({ type: 'turn.delta', conversationId: 'c_1', turnId: 't9', seq: 2, payload: { text: 'lanjut' } });
  await sleep(30);
  const hist = liveHistory(historyItems(r.messages), r.live);
  // the live bubble is gone, and the record row takes its place in the tail —
  // the text that follows the steer stays after the row, not before it
  assert.deepEqual(liveSegments(r.live, hist).map((s) => s.id), ['m2', 't9:2'], 'no second bubble for the same steer');
  const row = hist.find((x) => x.kind === 'user' && x.msg?.id === 'm2');
  assert.ok(row, 'the history row is the steer');
  assert.equal(row.msg.annotations.length, 1, 'its annotation is there');
  assert.equal(liveSegments(r.live, hist)[0].id, row.id, 'drawn from the record, in the live position');

  // the owner withdraws it: the live bubble goes, the record stays — the
  // recall names the submission id, never the record id
  ws.serve({ type: 'turn.steer_recalled', conversationId: 'c_1', turnId: 't9', seq: 3, payload: { inputId: 'req-1' } });
  await sleep(20);
  assert.deepEqual(r.live.segments.filter((s) => s.kind === 'steer'), []);
  assert.ok(historyItems(r.messages).some((x) => x.msg?.id === 'm2'));
});

// The other direction: this tab watches a turn another tab steered. The store
// writes the steered input at once, this tab's first pull lands that row, and
// the journal replays the same steer after it — so the bubble would come back
// on top of its own record. It is not drawn, and the row keeps its
// annotation; a steer this tab did not send is never queued here either.
test('a steer this tab sent draws the annotation picks its frame does not carry', async () => {
  const { r } = await openBusyThread();
  const files = [
    { key: 'k1', status: 'ready', pickId: 'pk_1', marker: 1, comment: 'tombol ini', screenshot: true, name: '[1] <button>' },
  ];
  assert.equal(chat.submit(r, 'cek ini', [], files, 't2'), true);
  const steer = ws.sent.at(-1);
  // The fold writes the user message and the journal replays it: text plus the
  // pick's screenshot, never the comment. This tab still holds what it sent.
  ws.serve({
    type: 'turn.steer', conversationId: 'c_1', turnId: 't2', seq: 1,
    payload: { inputId: steer.requestId, text: 'cek ini', final: true, attachments: [{ uri: 'file:///shot.png', mediaType: 'image/png', modality: 'image', name: '[1] <button>' }] },
  });
  const seg = r.live.segments.find((s) => s.kind === 'steer' && s.inputId === steer.requestId);
  assert.ok(seg, 'the bubble is in the turn');
  assert.deepEqual(seg.annotations.map((a) => a.comment), ['tombol ini'], 'the bubble shows the mark it was sent with');
  assert.deepEqual(seg.attachments.map((a) => a.uri), ['file:///shot.png'], 'and the shot stays a plain upload');
  assert.equal(r.steers.length, 0, 'the final frame ends the queued chip');

  // Another tab's steer has no local copy: its bubble carries the shot alone,
  // and the comment arrives with the record row.
  ws.serve({
    type: 'turn.steer', conversationId: 'c_1', turnId: 't2', seq: 2,
    payload: { inputId: 'req-other', text: 'lihat', final: true, attachments: [{ uri: 'file:///other.png', mediaType: 'image/png', modality: 'image', name: '[2] <a>' }] },
  });
  const other = r.live.segments.find((s) => s.kind === 'steer' && s.inputId === 'req-other');
  assert.equal(other.annotations, undefined, 'nothing invented for a steer this tab never sent');
});

// The other direction: this tab watches a turn another tab steered. The store
// writes the steered input at once, this tab's first pull lands that row, and
// the journal replays the same steer after it — so the bubble would come back
// on top of its own record. It is not drawn, and the row keeps its
// annotation; a steer this tab did not send is never queued here either.
test('a steer from another tab is drawn once when its record lands before the frame', async () => {
  const messages = [
    { id: 'm1', role: 'user', content: 'mulai' },
    { id: 'm2', role: 'assistant', content: 'jalan' },
  ];
  serveThread('c_1', { messages });
  chat.navigate('#/c/c_1');
  await sleep(40);
  const r = state.rooms.c_1;
  ws.serve({ type: 'conversation.activity', conversationId: 'c_1', turnId: 't5', payload: { state: 'opened', kind: 'send', requestId: 'req-other' } });
  ws.serve({ type: 'turn.opened', conversationId: 'c_1', turnId: 't5', seq: 0, payload: { startedAt: Date.now() } });
  // the other tab's steer is in the store by the time this one reads the page
  messages.push({ id: 'm3', role: 'user', content: 'tahan', inputId: 'req-s', steer: true, annotations: [{ marker: 1, comment: 'catatan' }] });
  messages.push({ id: 'm4', role: 'assistant', content: 'sebentar' });
  ws.serve({ type: 'turn.delta', conversationId: 'c_1', turnId: 't5', seq: 1, payload: { text: 'sebentar' } });
  await sleep(60);
  assert.ok(r.messages.some((m) => m.id === 'm3'), 'the row landed mid-turn');
  // the journal replay of that same steer arrives after it — the frame
  // names the record's message id as recordId, and the request id it was
  // sent under as inputId
  ws.serve({ type: 'turn.steer', conversationId: 'c_1', turnId: 't5', seq: 2, payload: { inputId: 'req-s', recordId: 'm3', text: 'tahan', final: true } });
  await sleep(30);
  assert.deepEqual(r.steers, [], 'the watching tab queues nothing');
  const during = liveSegments(r.live, liveHistory(historyItems(r.messages), r.live));
  assert.ok(r.live.segments.some((s) => s.kind === 'steer' && s.recordId === 'm3'), 'the replay is in the turn');
  assert.deepEqual(during.filter((s) => s.kind === 'steer'), [], 'but its record is what the transcript draws');

  // the turn ends: the row is all that is left
  ws.serve({ type: 'turn.completed', conversationId: 'c_1', turnId: 't5', seq: 3, payload: { userMessagePersisted: true } });
  await sleep(80);
  assert.equal(r.live, null, 'the turn is over');
  const after = liveHistory(historyItems(r.messages), r.live);
  const steers = after.filter((x) => x.msg?.id === 'm3');
  assert.equal(steers.length, 1, 'one row, not two');
  assert.equal(steers[0].msg.annotations.length, 1, 'the record keeps its annotation');
});

// A provider call is retried by what it persisted, not by what the tab
// watched: the failed attempt committed nothing, so its streamed tail must go
// before the next attempt streams over it.
test('a retry_wait starts the answer over instead of splicing two attempts', async () => {
  const { r } = await openBusyThread();
  ws.serve({ type: 'turn.delta', conversationId: 'c_1', turnId: 't2', seq: 1, payload: { text: 'setengah jawaban' } });
  ws.serve({ type: 'turn.phase', conversationId: 'c_1', turnId: 't2', seq: 2, payload: { phase: 'retry_wait', retryAfterMs: 2000 } });
  await sleep(20);
  assert.equal(r.live.phase.phase, 'retry_wait', 'the status line announces the pause');
  assert.deepEqual(r.live.segments, [], 'the abandoned attempt left nothing behind');
  ws.serve({ type: 'turn.delta', conversationId: 'c_1', turnId: 't2', seq: 3, payload: { text: 'jawaban yang utuh' } });
  await sleep(20);
  const items = liveSegments(r.live, liveHistory(historyItems(r.messages), r.live));
  assert.deepEqual(items.map((s) => s.text), ['jawaban yang utuh'], 'one answer, from the attempt that counts');
  assert.equal(r.live.phase, null, 'the pause ends with the first delta');
});

test('a failed turn keeps the message the provider sent', async () => {
  const { r, cmd } = await openBusyThread();
  terminal(cmd, 'turn.failed', 'c_1', { status: 502, code: 'upstream_error', message: 'upstream stream broken', userMessagePersisted: true }, 't2');
  await sleep(60);
  assert.deepEqual([r.failed.status, r.failed.code, r.failed.message], [502, 'upstream_error', 'upstream stream broken']);
});

test('a failure frame with no message keeps none, so the card can say so', async () => {
  const { r, cmd } = await openBusyThread();
  terminal(cmd, 'turn.failed', 'c_1', { status: 502, code: 'upstream_error', userMessagePersisted: true }, 't2');
  await sleep(60);
  assert.equal(r.failed.message, '', 'no invented explanation stands in for the provider');
  assert.deepEqual([r.failed.status, r.failed.code], [502, 'upstream_error']);
});

// A turn the server never ran is not a failed turn: nothing to report, nothing
// to retry, and the prompt goes back to the draft.
test('a shutdown failure restores the draft and leaves no card and no retry', async () => {
  const { r, cmd } = await openBusyThread();
  r.messages = [...r.messages, { id: 'a1', role: 'assistant', content: 'the answer that finished' }];
  terminal(cmd, 'turn.failed', 'c_1', { status: 503, code: 'unavailable', message: 'server shutting down', userMessagePersisted: false }, 't2');
  await sleep(60);
  assert.equal(r.failed, null, 'no failure card for a turn that never ran');
  assert.equal(r.draft, 'work', 'the prompt is back in the draft');
  assert.equal(chat.waitingPrompt(r), null);
  assert.match(state.toasts.at(-1)?.message || '', /shutting down/);
});

test('a real failure on an unanswered prompt keeps the card and its retry', async () => {
  const { r, cmd } = await openBusyThread();
  terminal(cmd, 'turn.failed', 'c_1', { status: 500, code: 'internal', message: 'boom', userMessagePersisted: true }, 't2');
  await sleep(60);
  assert.equal(r.failed.status, 500);
  assert.ok(chat.waitingPrompt(r), 'the prompt has no answer, so it can be sent again');
});

// A turn that wrote text and then failed is a different failure than one that
// never answered: the frame's afterText reaches the room so the card can say
// the answer above is incomplete instead of offering an empty retry.
test('a failure after the answer started carries afterText for the card', async () => {
  const { r, cmd } = await openBusyThread();
  terminal(cmd, 'turn.failed', 'c_1', { status: 502, code: 'upstream_error', message: 'stream broke', userMessagePersisted: true, afterText: true }, 't2');
  await sleep(60);
  assert.equal(r.failed.status, 502);
  assert.equal(r.failed.afterText, true, 'the frame afterText did not reach the room');
  // The room ends with the answer to that prompt, and the card is rendered on
  // afterText now — waitingPrompt alone would still hide it.
  r.messages = [
    { id: 'm1', role: 'user', content: 'work' },
    { id: 'a1', role: 'assistant', content: 'half an answer' },
  ];
  assert.equal(chat.waitingPrompt(r), null, 'no Retry for work that is done');
});

// An interrupted turn is not a failure that answered: the 408 terminal never
// carries afterText, and a bare stop leaves no failure card at all.
test('an interrupted turn never carries afterText', async () => {
  const { r, cmd } = await openBusyThread();
  terminal(cmd, 'turn.failed', 'c_1', { status: 408, code: 'interrupted', message: 'stopped', userMessagePersisted: true, afterText: true }, 't2');
  await sleep(60);
  assert.equal(r.failed, null, 'a bare stop is not a failure card — afterText or not');
});

// A send refused before its line was written fails a turn that never ran:
// the room's earlier answer is not this turn's, so the frame carries no
// afterText — and an unstarted failure leaves no card to render.
test('a refusal before the line was written leaves no after-text card', async () => {
  const { r, cmd } = await openBusyThread();
  r.messages = [
    { id: 'm1', role: 'user', content: 'work' },
    { id: 'a1', role: 'assistant', content: 'the answer' },
  ];
  terminal(cmd, 'turn.failed', 'c_1', { status: 400, code: 'invalid_argument', message: 'invalid persona', userMessagePersisted: false }, 't2');
  await sleep(60);
  assert.equal(r.failed, null, 'a turn that never started must not leave a failure card');
});

test('a tool-only step is not an answer to the prompt', () => {
  const room = {
    messages: [
      { id: 'm1', role: 'user', content: 'work' },
      { id: 'a1', role: 'assistant', content: '', parts: [{ kind: 'tool_call', toolCallId: 'c1' }] },
    ],
  };
  assert.equal(chat.waitingPrompt(room)?.id, 'm1', 'a step without text leaves the prompt unanswered');
  assert.equal(chat.waitingPrompt({ messages: [{ id: 'n1', role: 'user', userType: 'system', content: 'note' }] }), null);
  assert.equal(chat.waitingPrompt({ messages: [] }), null);
  // synthetic rows are never prompts: a fold that fails after writing its
  // checkpoint leaves a divider, not a prompt Retry could rerun — and a note
  // is a report. A relayed prompt is still this room's to answer.
  assert.equal(chat.waitingPrompt({ messages: [{ id: 'c1', role: 'user', userType: 'compaction', content: 'checkpoint' }] }), null);
  assert.equal(chat.waitingPrompt({ messages: [
    { id: 'p1', role: 'user', content: 'first' },
    { id: 'a1', role: 'assistant', content: 'done' },
    { id: 'c1', role: 'user', userType: 'compaction', content: 'checkpoint' },
  ] }), null, 'the checkpoint is last but the prompt before it was answered');
  assert.equal(chat.waitingPrompt({ messages: [
    { id: 'p1', role: 'user', content: 'first' },
    { id: 'c1', role: 'user', userType: 'compaction', content: 'checkpoint' },
  ] })?.id, 'p1', 'a checkpoint does not answer the prompt before it');
  assert.equal(chat.waitingPrompt({ messages: [{ id: 'r1', role: 'user', userType: 'relay', content: 'ship it' }] })?.id, 'r1', 'a relayed prompt still waits for this room\'s answer');
});

// The room's cross-thread queue: a notice, not a turn frame. It updates the
// line that shows it without touching the transcript (no store flush), and a
// stop tool's own answer feeds the same number rather than a second one.
test('a queued notice updates the room without re-rendering the transcript', async () => {
  serveThread('c_1');
  chat.navigate('#/c/c_1');
  await sleep(40);
  const r = state.rooms.c_1;
  const messages = r.messages;

  // A frame is handled in one synchronous step, so the store's own count on
  // both sides of it says whether the notice asked for a render. Counting
  // flushes across a wait instead would also catch a toast from an earlier
  // test dismissing on its timer — a real flush, with nothing to do with this
  // frame.
  // A count is not news for the transcript and asks the store for nothing; the
  // drain is the one notice that reads the room, and it reads it once.
  const notice = (waiting) => {
    const asked = emitCount();
    ws.serve({ type: 'conversation.queued', conversationId: 'c_1', payload: { waiting } });
    assert.equal(queuedFor('c_1'), waiting, 'the line reads the count');
    return emitCount() - asked;
  };
  assert.equal(notice(3), 0, 'a count asks the store for nothing');
  assert.equal(r.messages, messages, 'the transcript list is the same object');
  assert.equal(notice(1), 0, 'the last notice wins, and still asks for nothing');
  assert.equal(notice(0), 1, 'the drain reads the room once: the finished turn lands');
  await sleep(20);
  assert.notEqual(r.messages, messages, 'the read replaces the list; the notice alone never does');
  assert.deepEqual(r.messages, messages, 'and it holds what the room answered');
});

// The count is state, not only a notice: a tab that opens a queued room reads
// it with the room, so the line is there on the first paint — no frame needed.
test('the first open of a queued room shows its count without a frame', async () => {
  serveThread('c_w1', { info: { waiting: 3 }, messages: [{ id: 'm1', role: 'user', content: 'queued work' }] });
  chat.navigate('#/c/c_w1');
  await sleep(40);
  assert.equal(queuedFor('c_w1'), 3, 'the room record carried the depth');
  assert.equal(queuedNote(queuedFor('c_w1')), '3 waiting to run');
});

test('a room whose record omits waiting reads zero, and shows no line', async () => {
  serveThread('c_w3', { info: {}, messages: [{ id: 'm1', role: 'user', content: 'quiet' }] });
  chat.navigate('#/c/c_w3');
  await sleep(40);
  assert.equal(queuedFor('c_w3'), 0);
  // a count from a frame is not kept when the room's own record says otherwise
  ws.serve({ type: 'conversation.queued', conversationId: 'c_w3', payload: { waiting: 5 } });
  assert.equal(queuedFor('c_w3'), 5);
  await chat.loadInfo(state.rooms.c_w3, { force: true });
  assert.equal(queuedFor('c_w3'), 0, 'the newer read wins, and an absent leaf is zero');
});

// A reconnect loses the frame that carried the depth; the room's record (and
// the list) still know it, so the first read after the reconnect brings the
// number back — no drain frame required.
test('a reconnect’s unknown depth comes back on the next read of the room', async () => {
  serveThread('c_w2', { info: { waiting: 2 }, messages: [{ id: 'm1', role: 'user', content: 'queued work' }] });
  chat.navigate('#/c/c_w2');
  await sleep(40);
  ws.serve({ type: 'conversation.queued', conversationId: 'c_w2', payload: { waiting: 2 } });
  await reconnect();
  assert.equal(queuedFor('c_w2'), null, 'the frame that carried the number is gone');
  await chat.loadInfo(state.rooms.c_w2, { force: true });
  assert.equal(queuedFor('c_w2'), 2, 'the room record still knows, so the line counts again');
});

// The list is the other read that carries it — the one a reconnect refreshes.
test('the thread list seeds the count for rooms it names', async () => {
  mockApi({
    'GET /api/conversations': { data: [{ id: 'c_w4', title: 'Queued', waiting: 2 }, { id: 'c_w5', title: 'Quiet' }], page: { total: 2 } },
  });
  await chat.loadConversations();
  assert.equal(queuedFor('c_w4'), 2);
  assert.equal(queuedFor('c_w5'), 0, 'a row with no waiting leaf is a room with nothing waiting');
});

// A queue drains, and the turn that was waiting in it is already in history:
// the drain frame reads the room once, so the answer appears without a reload.
// `waiting: 0` is sent when the worker is idle — after the job's turn ended —
// so the read lands on a finished turn, not on the prompt that started it.
test('a drain reads the room once, and a second zero reads nothing', async () => {
  serveThread('c_q1', { messages: [{ id: 'm1', role: 'user', content: 'queued work' }] });
  chat.navigate('#/c/c_q1');
  await sleep(40);
  calls.length = 0;

  ws.serve({ type: 'conversation.queued', conversationId: 'c_q1', payload: { waiting: 1 } });
  await sleep(10);
  assert.equal(queuedFor('c_q1'), 1);
  assert.equal(queuedNote(1), '1 waiting to run', 'the line reads what waits, not who sent it');
  assert.equal(calls.length, 0, 'a count alone asks the room for nothing — the poll\'s slow clock does the reading');

  ws.serve({ type: 'conversation.queued', conversationId: 'c_q1', payload: { waiting: 0 } });
  await sleep(20);
  assert.equal(queuedFor('c_q1'), 0, 'drained: the line goes away');
  assert.equal(calls.filter((c) => c.url.includes('/c_q1/messages')).length, 1, 'one read for the finished turn');

  // The same zero again is not a transition: nothing new happened.
  ws.serve({ type: 'conversation.queued', conversationId: 'c_q1', payload: { waiting: 0 } });
  await sleep(20);
  assert.equal(calls.filter((c) => c.url.includes('/c_q1/messages')).length, 1, 'no second read');
});

test('a room that was never queued shows nothing and reads nothing for a zero', async () => {
  serveThread('c_q3', { messages: [{ id: 'm1', role: 'user', content: 'quiet' }] });
  chat.navigate('#/c/c_q3');
  await sleep(40);
  calls.length = 0;

  assert.equal(queuedFor('c_q3'), 0);
  ws.serve({ type: 'conversation.queued', conversationId: 'c_q3', payload: { waiting: 0 } });
  await sleep(20);
  assert.equal(queuedFor('c_q3'), 0);
  assert.equal(calls.filter((c) => c.url.includes('/c_q3/messages')).length, 0, 'a zero without a queue is not news');
});

// A job can die with its worker, and a server can stop before sending the
// drain: the next activity frame is the only word the room gets, so it reads
// the history then — even though the TTL would call that history fresh.
// Nothing polls; this is a reaction to a frame that arrived.
test('an activity frame reads a room whose drain never came', async () => {
  serveThread('c_q4', { messages: [{ id: 'm1', role: 'user', content: 'queued work' }] });
  chat.navigate('#/c/c_q4');
  await sleep(40);
  ws.serve({ type: 'conversation.queued', conversationId: 'c_q4', payload: { waiting: 2 } });
  await sleep(10);
  calls.length = 0;

  ws.serve({ type: 'conversation.activity', conversationId: 'c_q4', turnId: 't_other', payload: { state: 'message' } });
  await sleep(20);
  assert.equal(calls.filter((c) => c.url.includes('/c_q4/messages')).length, 1, 'the room is read once');
});

// A turn that runs but names none to watch — turnActive without
// activeTurnId — is work the room can neither show nor stop. It is marked
// as working, never as a live turn: no stream, no Stop, no fake bubble.
// isBusy stays the narrower question, so blind work earns none of that.
test('workingBlind marks work without a live turn — and nothing else', () => {
  assert.equal(chat.workingBlind({ info: { turnActive: true } }), true);
  assert.equal(chat.workingBlind({ info: { turnActive: true, activeTurnId: 't1' } }), false, 'a live turn is never blind');
  assert.equal(chat.workingBlind({ info: { activeTurnId: 't1' } }), false);
  assert.equal(chat.workingBlind({ info: {} }), false, 'an absent flag is an idle room');
  assert.equal(chat.workingBlind({}), false);
  assert.equal(chat.isBusy({ info: { turnActive: true } }), false, 'blind work earns no Stop');
  // a turn this tab streams is never blind, however stale the record reads:
  // the transcript already claims "Working…" for it — this is the owner's
  // screenshot state, and dropping !r.live must turn it red.
  assert.equal(chat.workingBlind({ live: { turnId: 't9' }, info: { turnActive: true } }), false, 'a streamed turn is never blind');
});

// The status line above the composer is one sentence of at most two clauses:
// blind work leads (only what the transcript cannot show), the worker's queue
// depth follows in queuedNote's words — or nothing at all.
test('roomLine composes the blind clause, the queue clause, both, or nothing', () => {
  const blindRoom = { info: { turnActive: true, runtime: 'harness' } };
  assert.equal(chat.roomLine(blindRoom, 2).text, 'Working — no live view · 2 waiting to run');
  assert.equal(chat.roomLine(blindRoom, null).text, 'Working — no live view · waiting to run', 'a lost count keeps the words, drops the number');
  assert.equal(chat.roomLine(blindRoom, 0).text, 'Working — no live view');
  assert.ok(chat.roomLine(blindRoom, 0).blind, 'the work clause leads — orb idle, tooltip');
  assert.match(chat.roomLine(blindRoom, 0).tip, /output appears when it finishes/);

  const idleRoom = { info: {} };
  assert.equal(chat.roomLine(idleRoom, 2).text, '2 waiting to run');
  assert.equal(chat.roomLine(idleRoom, 2).blind, false, 'queue alone takes the queue icon');
  assert.equal(chat.roomLine(idleRoom, 2).tip, null, 'no blind clause, no tooltip');
  assert.equal(chat.roomLine(idleRoom, null).text, 'waiting to run');
  assert.equal(chat.roomLine({ live: { turnId: 't1' }, info: { turnActive: true } }, 2).text, '2 waiting to run', 'a watched turn adds no Working clause');

  assert.equal(chat.roomLine(idleRoom, 0), null, 'idle and empty renders nothing');
  assert.equal(chat.roomLine({ info: { turnActive: true, activeTurnId: 't1' } }, 0), null, 'a watchable turn is the transcript\'s claim, not the line\'s');
  assert.equal(chat.roomLine({ info: { turnActive: true, runtime: 'agent' } }, 2).text, 'Running — no live view · 2 waiting to run');
  assert.equal(chat.roomLine({ info: { turnActive: true, runtime: 'agent' } }, null).text, 'Running — no live view · waiting to run');
  assert.equal(chat.roomLine({ info: { turnActive: true } }, 0), null, 'an unknown runtime has no work clause');
  assert.equal(chat.roomLine({ info: { turnActive: true, runtime: 'agent' } }, 0).text, 'Running — no live view');
  assert.equal(chat.rowWorkTitle({ turnActive: true, runtime: 'agent' }), 'Running — no live view');
  assert.equal(chat.rowWorkTitle({ turnActive: true, runtime: 'harness' }), 'Working — no live view');
  assert.equal(chat.rowWorkTitle({ turnActive: true }), '');
  assert.equal(chat.blindWords('agent').endsWith('yet'), false);
});

// A3 — the owner's screenshot: the tab streams its turn (r.live) while the
// record still lags (turnActive true, activeTurnId absent). All three
// surfaces must agree: the transcript claims "Working…", the line adds no
// "Working" clause, and the sidebar/recent marker reads live — not "no live
// view" — because watching() looks the room up by id. Removing the
// state.rooms lookup must turn all three red, not one.
test('a streamed room never reads blind on any of the three surfaces', () => {
  state.rooms.c_a3 = { id: 'c_a3', live: { turnId: 't9' }, info: { turnActive: true } };
  try {
    const r = state.rooms.c_a3;
    assert.equal(chat.workingBlind(r), false, 'transcript/line: not blind while streaming');
    const line = chat.roomLine(r, 1);
    assert.ok(!line || !line.text.startsWith('Working'), 'the line carries no Working clause');
    assert.equal(line.text, '1 waiting to run', 'only the queue clause remains');

    // the list record the sidebar and home rows read: a bare server shape —
    // no live field exists on it, so only a lookup by id can see the stream
    const x = { id: 'c_a3', turnActive: true };
    assert.equal(chat.watching(x), true, 'the row reads live for a room being streamed');
    const stranger = { id: 'c_elsewhere', turnActive: true };
    assert.equal(chat.watching(stranger), false, 'a room nobody streams stays blind-marker territory');

    assert.equal(chat.watching({ id: 'c_a4', activeTurnId: 't2' }), true, 'the record turn id still wins on its own');
    assert.equal(chat.watching({ id: 'c_a5' }), false, 'nothing running anywhere is not watched');
  } finally {
    delete state.rooms.c_a3;
  }
});

// turnActive rides the room record, so the dedupe rule must name it — a flip
// sameRecords cannot see would leave the marker stuck on or off.
test('a turnActive flip in the room record is applied, not deduped', async (t) => {
  t.after(() => chat.navigate('#/'));
  const info = { turnActive: true };
  serveThread('c_t1', { info });
  await chat.openRoom('c_t1');
  const r = state.rooms.c_t1;
  assert.equal(r.info.turnActive, true);
  delete info.turnActive;
  await chat.loadInfo(r, { force: true });
  assert.equal(r.info.turnActive, undefined, 'dedupe does not swallow the flag going away');
});

// The queue poll: a queued job's *start* emits nothing — the turn it became
// is simply there on the next read. While the open room has anything
// waiting, its record is re-read on a slow clock; the poll retires the
// moment the count is gone, the route moved on, the room was deleted, or
// the tab hid.
test('the queue poll re-reads the open room until its waiting drains', async (t) => {
  t.after(() => chat.navigate('#/'));
  const info = { waiting: 2 };
  serveThread('c_p1', { info });
  chat.navigate('#/c/c_p1');
  await sleep(40);
  const reads = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/conversations/c_p1').length;
  const base = reads();
  await sleep(3300);
  assert.ok(reads() > base, 'a job\'s start is met on the next read, not by an event');
  info.waiting = 0;
  await sleep(3300);
  const drained = reads();
  await sleep(3300);
  assert.equal(reads(), drained, 'an empty queue ends the polling');
});

test('a hidden tab polls nothing, and a visible one is owed one read at once', async (t) => {
  t.after(() => { document.hidden = false; chat.navigate('#/'); });
  const info = { waiting: 1 };
  serveThread('c_p2', { info });
  chat.navigate('#/c/c_p2');
  await sleep(40);
  const reads = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/conversations/c_p2').length;
  document.hidden = true;
  fireEvent('visibilitychange');
  const hid = reads();
  await sleep(3300);
  assert.equal(reads(), hid, 'hidden means no polling, ever');
  document.hidden = false;
  fireEvent('visibilitychange');
  await sleep(300); // the wake coalesces into one read 250 ms out
  assert.equal(reads(), hid + 1, 'one catch-up read now, not a wait for the clock');
});

test('the queue poll stops when the route moves on', async (t) => {
  t.after(() => chat.navigate('#/'));
  const info = { waiting: 1 };
  serveThread('c_p3', { info });
  chat.navigate('#/c/c_p3');
  await sleep(40);
  const reads = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/conversations/c_p3').length;
  chat.navigate('#/');
  await sleep(40);
  const away = reads();
  await sleep(3300);
  assert.equal(reads(), away, 'nothing polls a room the owner left');
});

test('a deleted room retires its own poll', async (t) => {
  t.after(() => chat.navigate('#/'));
  let gone = false;
  mockApi({
    'GET /api/conversations/c_p4/messages': { messages: [], effectiveStart: 0, total: 0 },
    'GET /api/conversations/c_p4': () => gone ? [404, { code: 'not_found', detail: 'gone' }] : { id: 'c_p4', title: 'T', waiting: 1 },
  });
  chat.navigate('#/c/c_p4');
  await sleep(40);
  const reads = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/conversations/c_p4').length;
  gone = true;
  await sleep(3300);
  const stood = reads();
  await sleep(3300);
  assert.equal(reads(), stood, 'a 404 retires the poll, not just the room');
});

// Frames sent while the socket was down are never replayed: a reconnect reads
// the room the queue notice was about, because its drain may have been sent
// into the gap. The count went with those frames, so the line keeps the wait
// and drops the number it can no longer vouch for.
test('a reconnect keeps a wait it cannot count, and reads the room', async () => {
  serveThread('c_q5', { messages: [{ id: 'm1', role: 'user', content: 'queued work' }] });
  chat.navigate('#/c/c_q5');
  await sleep(40);
  ws.serve({ type: 'conversation.queued', conversationId: 'c_q5', payload: { waiting: 2 } });
  await sleep(10);
  assert.equal(queuedFor('c_q5'), 2);
  calls.length = 0;

  await reconnect();
  assert.equal(queuedFor('c_q5'), null, 'the depth is unknown, not the last number it heard');
  assert.equal(queuedNote(queuedFor('c_q5')), 'waiting to run', 'a wait it cannot count still says so, with no number');
  assert.equal(calls.filter((c) => c.url.includes('/c_q5/messages')).length, 1, 'one catch-up read');

  // the next notice is the newest word: it brings the number back
  ws.serve({ type: 'conversation.queued', conversationId: 'c_q5', payload: { waiting: 1 } });
  assert.equal(queuedFor('c_q5'), 1);
});

// The queue lives in the server's memory, and a server that closes the socket
// with 1000/1012 is telling every tab it is going away — the wait it was
// holding cannot outlive it, so the line goes with the process.
test('a server that said it is leaving takes the waiting line with it', async () => {
  serveThread('c_q6', { messages: [{ id: 'm1', role: 'user', content: 'queued work' }] });
  chat.navigate('#/c/c_q6');
  await sleep(40);
  ws.serve({ type: 'conversation.queued', conversationId: 'c_q6', payload: { waiting: 2 } });
  await sleep(10);
  calls.length = 0;

  await reconnect(1012);
  assert.equal(queuedFor('c_q6'), 0, 'nothing waits behind a queue the server took with it');
  assert.equal(calls.filter((c) => c.url.includes('/c_q6/messages')).length, 1, 'and the room is still read once');
});

test('a stop tool answer names the same count, and the newer number wins', async () => {
  const { r } = await openBusyThread();
  ws.serve({ type: 'turn.tool_call', conversationId: 'c_1', turnId: 't2', seq: 10, payload: { callId: 'stop1', name: 'conversation_stop' } });
  ws.serve({ type: 'turn.tool_input', conversationId: 'c_1', turnId: 't2', seq: 11, payload: { callId: 'stop1', text: '{"thread":"c_2"}' } });
  ws.serve({ type: 'turn.tool_output', conversationId: 'c_1', turnId: 't2', seq: 12, payload: { callId: 'stop1', text: '{"threadId":"c_2","stopped":true,"waiting":2}' } });
  ws.serve({ type: 'turn.tool_result', conversationId: 'c_1', turnId: 't2', seq: 13, payload: { callId: 'stop1' } });
  await sleep(20);
  assert.equal(queuedFor('c_2'), 2, 'the stopped room keeps its queue count');

  // the room's own notice is the newer word: one number, no second line
  ws.serve({ type: 'conversation.queued', conversationId: 'c_2', payload: { waiting: 0 } });
  await sleep(20);
  assert.equal(queuedFor('c_2'), 0);
  assert.ok(r.live, 'the calling turn is untouched');
});

test('a clock frame changes the agent status on the frame', async () => {
  const { r } = await openBusyThread();
  r.info = { ...(r.info || {}), runtime: 'agent' };
  ws.serve({ type: 'turn.phase', conversationId: 'c_1', turnId: 't2', seq: 1, payload: { phase: 'clock', clock: 'waiting', promptedAt: 1000, lastUpdateAt: 5000 } });
  await sleep(20);
  assert.equal(r.live.clock, 'waiting');
  assert.equal(r.live.promptedAt, 1000);
  const view = chat.liveStatus(r, 65000);
  assert.equal(view.text, 'Waiting for the agent');
  assert.equal(view.note, 'no update for 60s');
  assert.equal(view.slow, true);
  assert.equal(view.text.includes('Working'), false);
});

test('an agent failure keeps the class, and a stop is not a card', async () => {
  const { r, cmd } = await openBusyThread();
  r.info = { ...(r.info || {}), runtime: 'agent' };
  terminal(cmd, 'turn.failed', 'c_1', {
    status: 402, code: 'quota_exhausted', agentClass: 'quota_exhausted', retry: 'none',
    agentMessage: 'quota <b>gone</b>', userMessagePersisted: true,
  }, 't2');
  await sleep(80);
  const card = chat.honestyCard(r);
  assert.equal(card.title, 'Agent quota used up');
  assert.equal(card.body, 'Send again after the quota resets.');
  assert.equal(card.retry, false);
  assert.equal(card.message, 'quota <b>gone</b>');
  assert.equal(JSON.stringify(card).includes('unknown error'), false);
  assert.equal(JSON.stringify(card).includes('agent turn failed'), false);
});

test('a bare 408 stop keeps no honesty card (B-140)', async () => {
  const { r, cmd } = await openBusyThread();
  r.info = { ...(r.info || {}), runtime: 'agent' };
  state.toasts = [];
  terminal(cmd, 'turn.failed', 'c_1', {
    status: 408, code: 'canceled', message: 'canceled', userMessagePersisted: true,
  }, 't2');
  await sleep(80);
  assert.equal(r.failed, null);
  assert.equal(chat.honestyCard(r), null);
  assert.deepEqual([state.toasts.at(-1)?.kind, state.toasts.at(-1)?.message], ['info', 'Turn was interrupted.']);
});

// ---------- fusion sidekick ----------

test('the sidekick row says what the sidekick room is doing', () => {
  assert.equal(chat.fusionPeerState(null).word, '');
  assert.deepEqual(chat.fusionPeerState({ turnActive: true, waiting: 2 }), { word: 'Working', tone: 'accent', busy: true });
  assert.deepEqual(chat.fusionPeerState({ activeTurnId: 't1' }), { word: 'Working', tone: 'accent', busy: true });
  assert.deepEqual(chat.fusionPeerState({ lifecycle: 'approval', turnActive: true }), { word: 'Waiting on you', tone: 'warn' });
  assert.equal(chat.fusionPeerState({ waiting: 2, lifecycle: 'interrupted' }).word, '2 waiting');
  assert.equal(chat.fusionPeerState({ lifecycle: 'interrupted' }).word, 'Stopped');
  assert.equal(chat.fusionPeerState({ lifecycle: 'idle' }).word, 'Idle');
});

test('a lead reads its sidekick record and reads it again when the sidekick moves', async () => {
  let sideReads = 0;
  let busy = false;
  serveThread('c_lead', { info: { fusionId: 'f1', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': () => { sideReads++; return { id: 'c_side', title: 'Side', sidekickOf: 'c_lead', turnActive: busy }; },
  });
  chat.navigate('#/c/c_lead');
  await sleep(40);
  const r = state.rooms.c_lead;
  await chat.loadSide(r, 'sidekick');
  assert.equal(r.sidekick.id, 'c_side');
  assert.equal(chat.fusionPeerState(r.sidekick).word, 'Idle');
  const before = sideReads;
  busy = true;
  ws.serve({ type: 'conversation.activity', conversationId: 'c_side', turnId: 't1', payload: { state: 'opened', kind: 'send' } });
  await sleep(30);
  assert.equal(sideReads, before + 1, 'the sidekick moving reads its record once');
  assert.equal(chat.fusionPeerState(r.sidekick).word, 'Working');
});

test('a lead that names no sidekick yet learns it from its own record when a room moves', async () => {
  let named = false;
  mockApi({
    'GET /api/conversations/c_lead2/messages': () => [200, { messages: [], effectiveStart: 0, total: 0 }],
    'GET /api/conversations/c_lead2': () => ({ id: 'c_lead2', title: 'Lead', fusionId: 'f1', ...(named ? { sidekickId: 'c_side2' } : {}) }),
  });
  chat.navigate('#/c/c_lead2');
  await sleep(40);
  const r = state.rooms.c_lead2;
  assert.equal(r.info.sidekickId, undefined);
  named = true;
  ws.serve({ type: 'conversation.activity', conversationId: 'c_side2', turnId: 't1', payload: { state: 'opened', kind: 'send' } });
  await sleep(40);
  assert.equal(r.info.sidekickId, 'c_side2');
});

test('a sidekick answer for an id the lead no longer names is dropped', async () => {
  let release;
  serveThread('c_lead3', { info: { fusionId: 'f1', sidekickId: 'c_old' } }, {
    'GET /api/conversations/c_old': () => new Promise((res) => { release = () => res({ id: 'c_old' }); }),
  });
  chat.navigate('#/c/c_lead3');
  await sleep(40);
  const r = state.rooms.c_lead3;
  const read = chat.loadSide(r, 'sidekick');
  await sleep(10);
  r.info.sidekickId = 'c_new';
  release();
  await read;
  assert.notEqual(r.sidekick?.id, 'c_old');
});

// #540: a sidekick room is never listed, so a running sidekick tool call
// could only name it by its id's tail until the answer landed. The peer
// record the tray already fetched carries the label — knownRoom reads it.
test('knownRoom names a fusion peer by its loaded record, explicit rooms first', async () => {
  serveThread('c_lead4', { info: { fusionId: 'f1', sidekickId: 'c_side4' } }, {
    'GET /api/conversations/c_side4': () => ({ id: 'c_side4', label: 'lead-sidekick', title: 'Side hands', sidekickOf: 'c_lead4' }),
  });
  chat.navigate('#/c/c_lead4');
  await sleep(40);
  const r = state.rooms.c_lead4;
  const handle = chat.knownRoom('c_side4').handle;
  assert.match(handle, /^@/);
  // Before the peer read lands the room is known only by its handle.
  assert.deepEqual(chat.knownRoom('c_side4'), { label: '', title: '', handle });
  await chat.loadSide(r, 'sidekick');
  assert.deepEqual(chat.knownRoom('c_side4'), { label: 'lead-sidekick', title: 'Side hands', handle });
  // An unrelated id gets nothing from the peer record.
  assert.equal(chat.knownRoom('c_other9').label, '');
  assert.equal(chat.knownRoom('c_other9').title, '');
  // A room this tab loaded itself still wins over a peer record for the
  // same id.
  const own = chat.room('c_side4');
  own.info = { id: 'c_side4', label: 'own-label', title: 'Own title' };
  assert.deepEqual(chat.knownRoom('c_side4'), { label: 'own-label', title: 'Own title', handle: chat.knownRoom('c_side4').handle });
  delete state.rooms.c_side4;
  // A side room's lead peer resolves the same way; the open lead room's own
  // info would win, so the peer names a lead this tab never opened.
  state.rooms.c_side5 = { id: 'c_side5', info: { id: 'c_side5', sidekickOf: 'c_lead4' }, lead: { id: 'c_leadX', label: 'lead-label', title: 'The lead' } };
  assert.deepEqual(chat.knownRoom('c_leadX'), { label: 'lead-label', title: 'The lead', handle: chat.knownRoom('c_leadX').handle });
  delete state.rooms.c_side5;
});

test('a resource.changed provider notice rereads the shared provider catalog', async () => {
  let body = { data: [{ id: 'or', name: 'OpenRouter', broken: false, models: [{ id: 'm1', name: 'Model One', listed: true }] }] };
  mockApi({ 'GET /api/providers': () => body });
  await chat.loadProviders();
  assert.deepEqual(state.providers.items, body.data);

  body = { data: [{ id: 'or', name: 'OpenRouter', broken: false, models: [{ id: 'm2', name: 'Model Two', listed: true }] }] };
  calls.length = 0;
  ws.serve({ type: 'resource.changed', payload: { kind: 'provider', id: 'or' } });
  for (let i = 0; i < 20 && state.providers.items[0]?.models?.[0]?.id !== 'm2'; i++) await sleep(50);
  assert.deepEqual(state.providers.items, body.data);
  const reads = calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/providers'));
  assert.equal(reads.length, 1, 'the debounced notice causes one catalog read');
});
