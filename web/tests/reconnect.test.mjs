// Reconnect and broadcast storms must not turn into request storms:
// a cheap reattach, visibility-gated broadcasts, and deduped loaders.
import { calls, fireEvent, mockApi, sleep, sockets } from './env.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { backoffDelay, wasStable } from '../lib/socket.js';

let ws;
const roomReads = (id) => calls.filter((c) => c.url.includes(`/${id}`));
const hits = (path) => calls.filter((c) => c.url.startsWith(path)).length;

// reconnect drops the socket and opens the next one once it exists. The
// retry's jittered backoff can outlast a fixed sleep, so the wait holds
// until the controller's next socket appears — a reconnect still pending
// when a test ends would fire inside the next one and strand its frames.
async function reconnect() {
  const was = ws;
  ws.onclose();
  await sleep(900); // first backoff step is ~0.5s
  for (let i = 0; i < 100 && sockets.at(-1) === was; i++) await sleep(20);
  ws = sockets.at(-1);
  ws.open();
  await sleep(30);
}

function serveRoom(id, { info = {}, messages = [], defer = false } = {}) {
  let release;
  const gate = defer ? new Promise((r) => { release = r; }) : null;
  mockApi({
    [`GET /api/conversations/${id}/messages`]: () => (gate ? gate.then(() => [200, { messages, effectiveStart: 0, total: messages.length }]) : [200, { messages, effectiveStart: 0, total: messages.length }]),
    [`GET /api/conversations/${id}`]: { id, title: 'T', workspace: '', ...info },
    'GET /api/conversations': { data: [{ id, title: 'T' }], page: { total: 1 } },
    'GET /api/context': { estimate: 10, total: 100 },
  });
  return { release: () => release?.() };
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
  state.route = { view: 'home' };
  ws.sent.length = 0;
  chat.navigate('#/');
});

test('reconnect with a loaded, idle room costs one catch-up read per window', async () => {
  serveRoom('c_vis', { messages: [{ id: 'm1', role: 'user', content: 'hi' }] });
  chat.navigate('#/c/c_vis');
  await sleep(50);
  assert.equal(state.rooms.c_vis.hist.status, 'ready');
  calls.length = 0;

  await reconnect();
  // Nothing immediate: the reconnect itself fires no room reads.
  assert.equal(roomReads('c_vis').length, 0, calls.map((c) => c.url));

  // Inside the refresh window the stale-marked visible room catches up
  // once — a reply that landed while the socket was down shows — and
  // the list read stays single.
  await sleep(5600);
  assert.equal(hits('/api/conversations/c_vis/messages'), 1, calls.map((c) => c.url));
  assert.equal(calls.filter((c) => c.url === '/api/conversations/c_vis').length, 1, calls.map((c) => c.url));
  assert.equal(state.rooms.c_vis.messages.at(-1).content, 'hi');
  // The refresh also re-reads the chats that answer rooms (#50): that read is
  // its own complete set, so it is not a second page of the main list.
  const listReads = calls.filter((c) => c.url.startsWith('/api/conversations?') && !c.url.includes('channelLinked') && !c.url.includes('automationRooms'));
  assert.ok(listReads.length <= 1, calls.map((c) => c.url).join(', '));
  assert.ok(calls.filter((c) => c.url === '/api/conversations?channelLinked=true').length <= 1, calls.map((c) => c.url).join(', '));
  assert.ok(calls.filter((c) => c.url.includes('automationRooms=true')).length <= 1, calls.map((c) => c.url).join(', '));
});

test('activity for another room reads nothing of that room', async () => {
  serveRoom('c_other');
  const other = chat.room('c_other');
  other.infoStatus = 'ready';
  other.hist.status = 'ready';
  calls.length = 0;

  ws.serve({ type: 'conversation.activity', conversationId: 'c_other', payload: { state: 'completed', turnId: 't_x' } });
  await sleep(50);
  assert.equal(roomReads('c_other').length, 0, calls.map((c) => c.url));
  assert.equal(other.histStale, true);

  ws.serve({ type: 'resource.changed', payload: { kind: 'conversation', id: 'c_other' } });
  await sleep(600); // the 250 ms batch plus the list refresh it schedules
  assert.equal(roomReads('c_other').length, 0, calls.map((c) => c.url));
});

test('two quick reconnects share one room load', async () => {
  const { release } = serveRoom('c_new', { defer: true });
  state.route = { view: 'chat', id: 'c_new' };
  chat.room('c_new'); // never loaded: statuses are 'loading'

  await reconnect();
  await reconnect();
  release();
  await sleep(50);

  // Each reconnect's stale marks may queue one follow-up read behind the
  // shared flight — two reconnects stay bounded at two reads, never a
  // storm of parallel fetches, and never zero: the room did reconnect.
  const msgReads = hits('/api/conversations/c_new/messages');
  const infoReads = calls.filter((c) => c.url === '/api/conversations/c_new').length;
  assert.ok(msgReads >= 1 && msgReads <= 2, calls.map((c) => c.url).join(' | '));
  assert.ok(infoReads >= 1 && infoReads <= 2, calls.map((c) => c.url).join(' | '));
});

test('a completed turn reloads history once even with the activity echo', async () => {
  serveRoom('c_vis', { messages: [{ id: 'm1', role: 'user', content: 'hi' }] });
  chat.navigate('#/c/c_vis');
  await sleep(50);
  await sleep(300); // let the room's own opening reads and any pending list refresh settle
  calls.length = 0;

  const r = state.rooms.c_vis;
  r.live = { turnId: 't1', lastSeq: 0, segments: [], terminal: null, phase: null, n: 0 };
  ws.serve({ type: 'turn.completed', requestId: 'req-t', conversationId: 'c_vis', turnId: 't1', seq: 1, payload: { userMessagePersisted: true } });
  ws.serve({ type: 'conversation.activity', conversationId: 'c_vis', payload: { state: 'completed', turnId: 't1' } });
  await sleep(80);
  assert.equal(hits('/api/conversations/c_vis/messages'), 1, calls.map((c) => c.url).join(', '));
  assert.ok(hits('/api/context') <= 1, calls.map((c) => c.url).join(', '));
});

test('a terminal during an in-flight history load refetches once more', async () => {
  // The first read hangs; the turn completes while it is in flight.
  let release;
  const gate = new Promise((r) => { release = r; });
  const page = { messages: [{ id: 'm1', role: 'user', content: 'hi' }, { id: 'm2', role: 'assistant', content: 'done' }], effectiveStart: 0, total: 2 };
  let msgsCalls = 0;
  mockApi({
    'GET /api/conversations/c_vis/messages': () => (msgsCalls++ === 0 ? gate.then(() => [200, page]) : [200, page]),
    'GET /api/conversations/c_vis': { id: 'c_vis', title: 'T' },
    'GET /api/conversations': { data: [{ id: 'c_vis', title: 'T' }], page: { total: 1 } },
    'GET /api/context': { estimate: 10, total: 100 },
  });
  chat.navigate('#/c/c_vis');
  await sleep(30);
  await sleep(300); // let the room's own opening reads and any pending list refresh settle
  const r = state.rooms.c_vis;
  r.live = { turnId: 't1', lastSeq: 0, segments: [], terminal: null, phase: null, n: 0, kind: 'send' };
  ws.serve({ type: 'turn.completed', requestId: 'req-t', conversationId: 'c_vis', turnId: 't1', seq: 1, payload: { userMessagePersisted: true } });
  await sleep(30);
  release();
  await sleep(80);

  // The stale need outlived the old flight: the follow-up fetched the
  // messages the terminal wrote.
  assert.equal(msgsCalls, 2, calls.map((c) => c.url).join(', '));
  assert.equal(r.messages.at(-1).content, 'done');
  assert.equal(r.histStale, false);
});

test('a failed send that persisted nothing does not reload history or context', async () => {
  serveRoom('c_vis');
  chat.navigate('#/c/c_vis');
  await sleep(50);
  await sleep(300); // let the room's own opening reads and any pending list refresh settle
  calls.length = 0;

  const r = state.rooms.c_vis;
  r.live = { turnId: 't1', lastSeq: 0, segments: [], terminal: null, phase: null, n: 0, kind: 'send' };
  ws.serve({ type: 'turn.failed', requestId: 'req-t', conversationId: 'c_vis', turnId: 't1', seq: 1, payload: { status: 500, code: 'internal', message: 'boom', userMessagePersisted: false } });
  await sleep(80);
  assert.equal(hits('/api/conversations/c_vis/messages'), 0, calls.map((c) => c.url));
  assert.equal(hits('/api/context'), 0, calls.map((c) => c.url));
});

// #437 — a live turn whose terminal never arrived is confirmed against
// the room record, then retired through the history publish, never a
// synthetic terminal.

test('an idle row and idle record retire a live whose terminal was lost', async () => {
  serveRoom('c_lost', {
    info: { lifecycle: 'idle' },
    messages: [
      { id: 'm1', role: 'user', content: 'hi' },
      { id: 'm2', role: 'assistant', content: 'the answer that landed' },
    ],
  });
  chat.navigate('#/c/c_lost');
  await sleep(50);
  await sleep(300); // let any pending list-refresh debounce fire harmlessly
  const r = state.rooms.c_lost;
  assert.equal(r.hist.status, 'ready');
  r.live = { turnId: 't_lost', lastSeq: 0, segments: [], terminal: null, phase: null, n: 0 };
  r.draft = 'still unsent';
  calls.length = 0;

  await chat.loadConversations();
  await sleep(80);

  // The idle list row cost exactly one forced detail read; its idle
  // record marked the live for retirement, and the history publish
  // dropped the live copy in the same update that landed the messages.
  assert.equal(calls.filter((c) => c.method === 'GET' && c.url === '/api/conversations/c_lost').length, 1, calls.map((c) => c.url));
  assert.equal(r.live, null);
  assert.equal(r.messages.at(-1).content, 'the answer that landed');
  assert.equal(r.draft, 'still unsent');
  assert.equal(chat.roomBusy(r), false);
  assert.equal(chat.watching(r), false);
});

test('retiring a lost live settles its steers: folded ones leave the tray, the rest can be dismissed', async () => {
  serveRoom('c_steer', {
    info: { lifecycle: 'idle' },
    messages: [
      { id: 'm1', role: 'user', content: 'hi' },
      { id: 'm2', role: 'user', content: 'folded', inputId: 'in_folded' },
      { id: 'm3', role: 'assistant', content: 'done' },
    ],
  });
  chat.navigate('#/c/c_steer');
  await sleep(350);
  const r = state.rooms.c_steer;
  r.live = { turnId: 't_steer', lastSeq: 0, segments: [], terminal: null, phase: null, n: 0 };
  r.steers = [
    { inputId: 'in_folded', turnId: 't_steer', text: 'folded', state: 'pending' },
    { inputId: 'in_lost', turnId: 't_steer', text: 'never landed', state: 'pending' },
    { inputId: 'in_other', turnId: 't_next', text: 'another turn', state: 'pending' },
  ];

  await chat.loadConversations();
  await sleep(80);

  assert.equal(r.live, null, 'the lost live is retired');
  assert.deepEqual(r.steers.map((s) => [s.inputId, s.state]), [['in_lost', 'unknown'], ['in_other', 'pending']]);
});

test('a wake confirms a possibly-lost terminal on the visible room', async () => {
  serveRoom('c_wake', {
    info: { lifecycle: 'idle' },
    messages: [{ id: 'm1', role: 'assistant', content: 'woke' }],
  });
  chat.navigate('#/c/c_wake');
  await sleep(50);
  await sleep(300); // let any pending list-refresh debounce fire harmlessly
  const r = state.rooms.c_wake;
  r.live = { turnId: 't_wake', lastSeq: 0, segments: [], terminal: null, phase: null, n: 0 };
  calls.length = 0;

  fireEvent('focus');
  await sleep(350); // the wake coalesces into one pass 250 ms out

  assert.equal(calls.filter((c) => c.url === '/api/conversations/c_wake').length, 1, calls.map((c) => c.url));
  assert.equal(r.live, null);
});

test('a detail that is missing, unknown, failed, or active never clears the live', async () => {
  const ids = ['c_gone', 'c_unknown', 'c_active', 'c_err', 'c_approval'];
  mockApi({
    'GET /api/conversations': { data: ids.map((id) => ({ id, title: 'T' })), page: { total: ids.length } },
    'GET /api/conversations/c_gone/messages': { messages: [], effectiveStart: 0, total: 0 },
    'GET /api/conversations/c_gone': [404, { code: 'not_found', detail: 'gone' }],
    'GET /api/conversations/c_unknown/messages': { messages: [], effectiveStart: 0, total: 0 },
    'GET /api/conversations/c_unknown': { id: 'c_unknown', title: 'T', lifecycle: 'unknown' },
    'GET /api/conversations/c_active/messages': { messages: [], effectiveStart: 0, total: 0 },
    'GET /api/conversations/c_active': { id: 'c_active', title: 'T', lifecycle: 'idle', activeTurnId: 't_live', turnActive: true },
    'GET /api/conversations/c_err/messages': { messages: [], effectiveStart: 0, total: 0 },
    'GET /api/conversations/c_err': [500, { code: 'internal', detail: 'boom' }],
    'GET /api/conversations/c_approval/messages': { messages: [], effectiveStart: 0, total: 0 },
    'GET /api/conversations/c_approval': { id: 'c_approval', title: 'T', lifecycle: 'approval' },
    'GET /api/context': { estimate: 10, total: 100 },
  });
  for (const id of ids) {
    chat.navigate('#/c/' + id);
    await sleep(40);
    state.rooms[id].live = { turnId: 't_' + id, lastSeq: 0, segments: [], terminal: null, phase: null, n: 0 };
  }
  calls.length = 0;

  await chat.loadConversations();
  await sleep(100);

  for (const id of ids) {
    assert.ok(state.rooms[id].live, id + ' kept its unconfirmed live');
    assert.equal(state.rooms[id].reconcileLive, null, id + ' marked nothing');
  }
});

test('a live that advances while the idle answer is in flight is never cleared', async () => {
  let releaseMsgs;
  const msgsGate = new Promise((r) => { releaseMsgs = r; });
  let armed = false;
  let msgsGated = false;
  mockApi({
    'GET /api/conversations/c_adv/messages': () => {
      if (armed && !msgsGated) {
        msgsGated = true;
        return msgsGate.then(() => [200, { messages: [{ id: 'm1', role: 'assistant', content: ' landed' }], effectiveStart: 0, total: 1 }]);
      }
      return [200, { messages: [], effectiveStart: 0, total: 0 }];
    },
    'GET /api/conversations/c_adv': { id: 'c_adv', title: 'T', lifecycle: 'idle' },
    'GET /api/conversations': { data: [{ id: 'c_adv', title: 'T' }], page: { total: 1 } },
    'GET /api/context': { estimate: 10, total: 100 },
  });
  chat.navigate('#/c/c_adv');
  await sleep(80);
  await sleep(300); // let any pending list-refresh debounce fire harmlessly
  const r = state.rooms.c_adv;
  r.live = { turnId: 't_adv', lastSeq: 0, segments: [], terminal: null, phase: null, n: 0 };
  r.draft = 'still unsent';
  armed = true;

  void chat.loadConversations();
  await sleep(50); // the idle detail marked the live; history is parked
  assert.ok(r.reconcileLive, 'the idle answer left its marker');

  r.live.lastSeq = 7; // the turn proves itself alive while history is out
  releaseMsgs();
  await sleep(60);

  assert.ok(msgsGated, 'the retirement history read ran');
  assert.equal(r.live?.turnId, 't_adv', 'the advanced live is kept');
  assert.equal(r.live.lastSeq, 7);
  assert.equal(r.reconcileLive, null, 'the spent marker cleared');
  assert.equal(r.draft, 'still unsent');
  assert.equal(r.messages.at(-1).content, ' landed');
});

test('a deferred idle answer leaves a settled or replaced live alone', async () => {
  const gates = {};
  const releases = {};
  const armed = {};
  for (const id of ['c_term', 'c_repl']) {
    gates[id] = new Promise((r) => { releases[id] = r; });
    armed[id] = false;
  }
  const idle = (id) => ({ id, title: 'T', lifecycle: 'idle' });
  const detail = (id) => (call) => {
    if (call.url !== `/api/conversations/${id}`) return [200, {}];
    if (!armed[id]) return [200, idle(id)];
    return gates[id].then(() => [200, idle(id)]);
  };
  mockApi({
    'GET /api/conversations/c_term/messages': { messages: [{ id: 'm_t', role: 'assistant', content: 'term done' }], effectiveStart: 0, total: 1 },
    'GET /api/conversations/c_repl/messages': { messages: [{ id: 'm_r', role: 'assistant', content: 'repl done' }], effectiveStart: 0, total: 1 },
    'GET /api/conversations/c_term': detail('c_term'),
    'GET /api/conversations/c_repl': detail('c_repl'),
    'GET /api/conversations': { data: [{ id: 'c_term', title: 'T' }, { id: 'c_repl', title: 'T' }], page: { total: 2 } },
    'GET /api/context': { estimate: 10, total: 100 },
  });
  chat.navigate('#/c/c_term');
  await sleep(60);
  chat.navigate('#/c/c_repl');
  await sleep(60);
  await sleep(300); // let any pending list-refresh debounce fire harmlessly
  const term = state.rooms.c_term;
  const repl = state.rooms.c_repl;
  term.live = { turnId: 't_term', lastSeq: 0, segments: [], terminal: null, phase: null, n: 0 };
  repl.live = { turnId: 't_repl', lastSeq: 0, segments: [], terminal: null, phase: null, n: 0 };
  calls.length = 0;
  armed.c_term = true;
  armed.c_repl = true;

  void chat.loadConversations();
  await sleep(50); // both gated detail reads are in flight

  // The first room's turn really ends while its idle answer is out; the
  // second room's live is replaced by a newer turn.
  ws.serve({ type: 'turn.completed', requestId: 'req-term', conversationId: 'c_term', turnId: 't_term', seq: 1, payload: { userMessagePersisted: true } });
  repl.live = { turnId: 't_new', lastSeq: 0, segments: [], terminal: null, phase: null, n: 0 };
  releases.c_term();
  releases.c_repl();
  await sleep(120);

  assert.equal(term.live, null, 'the settled turn retired through its own path');
  assert.equal(term.reconcileLive, null);
  assert.equal(repl.live?.turnId, 't_new', 'the replaced live is kept');
  assert.equal(repl.reconcileLive, null);
});

test('a failed history read keeps the live, and the next good read retires it', async () => {
  // 'open' answers the room's own reads empty; 'fail' spends one 500 on
  // the retirement read; 'good' serves the landed answer afterwards.
  let mode = 'open';
  mockApi({
    'GET /api/conversations/c_hfail/messages': () => {
      if (mode === 'fail') { mode = 'good'; return [500, { code: 'internal', detail: 'boom' }]; }
      const landed = mode === 'good';
      return [200, { messages: landed ? [{ id: 'm9', role: 'assistant', content: 'the landed answer' }] : [], effectiveStart: 0, total: landed ? 1 : 0 }];
    },
    'GET /api/conversations/c_hfail': { id: 'c_hfail', title: 'T', lifecycle: 'idle' },
    'GET /api/conversations': { data: [{ id: 'c_hfail', title: 'T' }], page: { total: 1 } },
    'GET /api/context': { estimate: 10, total: 100 },
    'GET /api/commands': { commands: [] },
  });
  chat.navigate('#/c/c_hfail');
  await sleep(80);
  await sleep(300); // let any pending list-refresh debounce fire harmlessly
  const r = state.rooms.c_hfail;
  r.live = { turnId: 't_h', lastSeq: 0, segments: [], terminal: null, phase: null, n: 0 };
  calls.length = 0;
  mode = 'fail';

  await chat.loadConversations();
  await sleep(80);
  assert.ok(r.live, 'a failed history read never clears the live');
  assert.ok(r.reconcileLive, 'the marker survives for the next read');
  assert.ok(r.hist.error, 'the retirement read failed');

  await chat.loadHistory(r);
  await sleep(50);
  assert.equal(r.live, null, 'the retry publish retires the exact live');
  assert.equal(r.messages.at(-1).content, 'the landed answer');
});

test('a newer active answer spends the idle marker before history lands', async () => {
  let releaseMsgs;
  const msgsGate = new Promise((r) => { releaseMsgs = r; });
  let armed = false;
  let msgsGated = false;
  let activeNext = false;
  mockApi({
    'GET /api/conversations/c_race/messages': () => {
      if (armed && !msgsGated) {
        msgsGated = true;
        return msgsGate.then(() => [200, { messages: [{ id: 'm1', role: 'assistant', content: ' landed' }], effectiveStart: 0, total: 1 }]);
      }
      return [200, { messages: [], effectiveStart: 0, total: 0 }];
    },
    'GET /api/conversations/c_race': (call) => {
      if (call.url !== '/api/conversations/c_race') return [200, {}];
      if (activeNext) {
        activeNext = false;
        return [200, { id: 'c_race', title: 'T', lifecycle: 'idle', activeTurnId: 't_new', turnActive: true }];
      }
      return [200, { id: 'c_race', title: 'T', lifecycle: 'idle' }];
    },
    'GET /api/conversations': { data: [{ id: 'c_race', title: 'T' }], page: { total: 1 } },
    'GET /api/context': { estimate: 10, total: 100 },
  });
  chat.navigate('#/c/c_race');
  await sleep(80);
  await sleep(300); // let any pending list-refresh debounce fire harmlessly
  const r = state.rooms.c_race;
  r.live = { turnId: 't_race', lastSeq: 0, segments: [], terminal: null, phase: null, n: 0 };
  r.draft = 'keep me';
  armed = true;

  void chat.loadConversations();
  await sleep(50); // the idle detail marked the live; history is parked
  assert.ok(r.reconcileLive, 'the idle answer left its marker');

  // A newer detail read says the room is active again: the marker is
  // spent before the gated history can publish.
  activeNext = true;
  await chat.loadInfo(r, { force: true });
  assert.equal(r.reconcileLive, null, 'the newer answer cleared the marker');
  releaseMsgs();
  await sleep(60);

  assert.equal(r.live?.turnId, 't_race', 'the watched live survives');
  assert.equal(r.draft, 'keep me');
  assert.equal(r.messages.at(-1).content, ' landed');
});

test('backoff resets only after a stable link, grows, and caps', () => {
  // A link that lived past the stable mark restarts the streak.
  for (let i = 0; i < 50; i++) {
    const d = backoffDelay(9, 20_000);
    assert.ok(d >= 375 && d <= 750, `stable link delay ${d}`);
  }
  // Short-lived links escalate.
  assert.ok(backoffDelay(0, 100) <= 750);
  assert.ok(backoffDelay(3, 100) >= 3000, 'streak 3 pays ~4s');
  for (let i = 0; i < 50; i++) assert.ok(backoffDelay(30, 0) <= 18_750, 'capped');
});

test('a socket that closed before opening proves no stability', () => {
  // openedAt 0 is the never-opened marker: it must count against the
  // streak, or a refused connection reconnects at 500 ms forever.
  assert.equal(wasStable(0, 5000), false);
  assert.equal(wasStable(Date.now(), 5000), false);
  assert.equal(wasStable(Date.now() - 6000, 5000), true);
});
