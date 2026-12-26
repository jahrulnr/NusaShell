// Agent session options: one list per room, one writer, two controls that read
// it — the composer's chip and the picker's Session Mode. These tests hold the
// controller to that shape, because the bug being fixed was two copies drifting
// apart, not a single control misbehaving.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { state, subscribe } from '../lib/store.js';
import * as chat from '../lib/chat.js';

let ws;

const MODE = (current) => ({
  id: 'mode', name: 'Session Mode', category: 'mode', type: 'select', current,
  choices: [{ value: 'plan', name: 'Plan' }, { value: 'code', name: 'Code' }, { value: 'bypass', name: 'Bypass Permissions' }],
});
const LIST = (current = 'code') => [MODE(current), { id: 'thinking', name: 'Thinking', type: 'boolean', current: 'false' }];

// serveRoom answers the reads a room view makes, plus its agent options. The
// option routes answer with the list a write produced, so the controller can be
// checked against what the server would really say next.
function serveRoom(id, { current = 'code', put = null, info = {}, get = null, options = null } = {}) {
  let mode = current;
  // mockApi matches a path prefix, so the longer paths come first: the option
  // routes live under the conversation route, not beside it.
  mockApi({
    [`GET /api/conversations/${id}/agent-options`]: options || (() => [200, { data: LIST(mode) }]),
    [`PUT /api/conversations/${id}/agent-options`]: (call) => {
      if (put) return put(call, mode);
      mode = call.body.value;
      return [200, { data: LIST(mode) }];
    },
    [`GET /api/conversations/${id}/messages`]: { messages: [{ id: 'm1', role: 'user', content: 'hi' }], effectiveStart: 0, total: 1 },
    [`PATCH /api/conversations/${id}`]: (call) => ({ id, title: 'Agent room', workspace: '', runtime: 'agent', agentId: 'claude', ...info, ...call.body }),
    [`GET /api/conversations/${id}`]: get || { id, title: 'Agent room', workspace: '', runtime: 'agent', agentId: 'claude', ...info },
    'GET /api/approval-rules': { data: [] },
  });
}

const optionReads = (id) => calls.filter((c) => c.method === 'GET' && c.url.includes(`/${id}/agent-options`)).length;
const optionWrites = (id) => calls.filter((c) => c.method === 'PUT' && c.url.includes(`/${id}/agent-options`)).length;
// refreshNotices are the toasts a failed read of the list announces.
const refreshNotices = () => state.toasts.filter((t) => t.message.startsWith('Could not refresh agent options'));

before(() => {
  mockApi();
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.route = { view: 'home', id: '' };
  ws.sent.length = 0;
  chat.navigate('#/');
});

test('one write changes the list both controls read, and both name the same mode', async () => {
  serveRoom('c_ao1');
  chat.navigate('#/c/c_ao1');
  await sleep(40);
  const r = state.rooms.c_ao1;
  assert.equal(chat.sessionModeName(r), 'Code');
  calls.length = 0;

  const outcome = await chat.setSessionOption(r, 'mode', 'bypass');
  assert.equal(outcome, 'saved');
  assert.equal(optionWrites('c_ao1'), 1);

  // the room's list is what both controls read: the chip names it from
  // sessionModeName, the picker reads sessionOptionValue — same value, same list
  const mode = r.agentOptions.list.find((o) => o.id === 'mode');
  assert.equal(mode.current, 'bypass');
  assert.equal(chat.sessionOptionValue(r, mode), 'bypass');
  assert.equal(chat.sessionModeName(r), 'Bypass Permissions');
  assert.equal(r.agentOptions.list.length, 2, 'the write answers with the whole list');
  // an idle room applies the pick, not parks it: no pending, no marker
  await chat.loadInfo(r, { force: true });
  assert.equal(r.info.pending, undefined);
});

test('a refused write keeps the value the server stored, and says why once', async () => {
  serveRoom('c_ao2', {
    current: 'code',
    put: () => [502, { code: 'upstream_error', detail: 'the agent did not answer' }],
  });
  chat.navigate('#/c/c_ao2');
  await sleep(40);
  const r = state.rooms.c_ao2;
  calls.length = 0;
  state.toasts = [];

  const outcome = await chat.setSessionOption(r, 'mode', 'bypass');
  assert.equal(outcome, 'unknown', 'a 502 does not say whether it landed');
  assert.equal(state.toasts.length, 1, 'one reason, said once');
  assert.match(state.toasts[0].message, /Could not confirm Session Mode/);
  assert.ok(optionReads('c_ao2') >= 1, 'the list was read again from the server');
  assert.equal(chat.sessionModeName(r), 'Code', 'the stored value is what both controls show');

  // a refusal the server states is the other branch: it says why, and still
  // shows what is stored
  serveRoom('c_ao2', { current: 'code', put: () => [409, { code: 'conflict', detail: 'that mode is not offered now' }] });
  await chat.setSessionOption(r, 'mode', 'bypass');
  assert.equal(chat.sessionModeName(r), 'Code');
});

test('a stale pick meets the 400: the server\'s reason reaches the owner and the vanished value leaves the list', async () => {
  // B-030: a tab whose list predates an agent change can still show a value
  // the session no longer offers. PUT answers 400 naming the option and the
  // value; the read that follows no longer offers it either.
  const stale = LIST('code');
  const fresh = [
    { ...MODE('code'), choices: MODE('code').choices.filter((c) => c.value !== 'bypass') },
    { id: 'thinking', name: 'Thinking', type: 'boolean', current: 'false' },
  ];
  let list = stale;
  mockApi({
    'GET /api/conversations/c_ao6/agent-options': () => [200, { data: list }],
    'PUT /api/conversations/c_ao6/agent-options': () => {
      list = fresh;
      return [400, { code: 'invalid_argument', detail: 'option "mode" does not offer "bypass"' }];
    },
    'GET /api/conversations/c_ao6/messages': { messages: [{ id: 'm1', role: 'user', content: 'hi' }], effectiveStart: 0, total: 1 },
    'GET /api/conversations/c_ao6': { id: 'c_ao6', title: 'Stale tab', workspace: '', agentId: 'claude' },
    'GET /api/approval-rules': { data: [] },
  });
  chat.navigate('#/c/c_ao6');
  await sleep(40);
  const r = state.rooms.c_ao6;
  calls.length = 0;
  state.toasts = [];

  const outcome = await chat.setSessionOption(r, 'mode', 'bypass');
  assert.equal(outcome, 'refused');
  assert.equal(state.toasts.length, 1, 'one reason, said once');
  assert.ok(
    state.toasts[0].message.includes('option "mode" does not offer "bypass"'),
    'the server\'s words reach the owner, not a generic sentence',
  );
  assert.ok(optionReads('c_ao6') >= 1, 'the list was read again from the server');
  assert.equal(chat.sessionModeName(r), 'Code', 'the stored value is what both controls show');
  const mode = r.agentOptions.list.find((o) => o.id === 'mode');
  assert.ok(!mode.choices.some((c) => c.value === 'bypass'), 'the vanished value is out of the list the controls draw');
});

test('one outage, one notice: reads that fail again while the first failure stands add no toast', async () => {
  let up = true;
  serveRoom('c_ao7', {
    options: () => (up ? [200, { data: LIST('code') }] : [503, { code: 'upstream_error', detail: 'the agent is not answering' }]),
  });
  chat.navigate('#/c/c_ao7');
  await sleep(40);
  const r = state.rooms.c_ao7;
  up = false;
  state.toasts = [];
  calls.length = 0;

  await chat.loadAgentOptions(r, { force: true });
  await chat.loadAgentOptions(r, { force: true });
  r.agentOptions.at = 0; // the TTL has passed: a read on mount asks again
  await chat.loadAgentOptions(r);
  assert.ok(optionReads('c_ao7') >= 3, 'every read still asked the server');
  assert.equal(refreshNotices().length, 1, 'one outage, one notice');
  assert.equal(r.agentOptions.list.length, 2, 'the last good list stays');
  assert.ok(r.agentOptions.error, 'the failure still stands for the panel to say');
});

test('a failed read is an attempt too: a read on mount within the TTL does not ask the agent again', async () => {
  let up = true;
  serveRoom('c_ao12', {
    options: () => (up ? [200, { data: LIST('code') }] : [503, { code: 'upstream_error', detail: 'the agent is not answering' }]),
  });
  chat.navigate('#/c/c_ao12');
  await sleep(40);
  const r = state.rooms.c_ao12;
  r.agentOptions.at = 0; // the good read is older than the TTL
  up = false;
  await chat.loadAgentOptions(r, { force: true });
  calls.length = 0;

  await chat.loadAgentOptions(r); // the second mounted control, a moment later
  assert.equal(optionReads('c_ao12'), 0, 'the attempt just made stands for the TTL');
});

test('a first read that fails is an attempt too: a control mounting within the TTL does not ask again', async () => {
  serveRoom('c_ao13', {
    options: () => [503, { code: 'upstream_error', detail: 'the agent is not answering' }],
  });
  chat.navigate('#/c/c_ao13'); // the room's own read: there is no list yet to show
  await sleep(40);
  const r = state.rooms.c_ao13;
  assert.equal(r.agentOptions.status, 'error', 'the first read failed and has no list');
  calls.length = 0;

  await chat.loadAgentOptions(r); // the chip mounting a moment later
  assert.equal(optionReads('c_ao13'), 0, 'the failed attempt stands for the TTL');
});

test('a read queued behind a failing read adds no second notice', async () => {
  let up = true;
  serveRoom('c_ao8', {
    options: () => (up ? [200, { data: LIST('code') }] : [503, { code: 'upstream_error', detail: 'the agent is not answering' }]),
  });
  chat.navigate('#/c/c_ao8');
  await sleep(40);
  const r = state.rooms.c_ao8;
  up = false;
  state.toasts = [];
  calls.length = 0;

  await Promise.all([
    chat.loadAgentOptions(r, { force: true }),
    chat.loadAgentOptions(r, { force: true }), // queues one follow-up behind the first
  ]);
  assert.equal(optionReads('c_ao8'), 2, 'the follow-up asked again');
  assert.equal(refreshNotices().length, 1, 'the follow-up fails inside the same outage');
});

test('a pick the server cannot confirm is said once, even when the read after it fails too', async () => {
  let up = true;
  serveRoom('c_ao9', {
    put: () => [502, { code: 'upstream_error', detail: 'the agent did not answer' }],
    options: () => (up ? [200, { data: LIST('code') }] : [503, { code: 'upstream_error', detail: 'the agent is not answering' }]),
  });
  chat.navigate('#/c/c_ao9');
  await sleep(40);
  const r = state.rooms.c_ao9;
  up = false;
  state.toasts = [];

  const outcome = await chat.setSessionOption(r, 'mode', 'bypass');
  assert.equal(outcome, 'unknown');
  assert.equal(state.toasts.length, 1, 'the pick says it could not confirm; the read it triggers adds nothing');
  assert.match(state.toasts[0].message, /Could not confirm Session Mode/);
  assert.equal(chat.sessionModeName(r), 'Code', 'the stored value is what both controls show');
});

test('an outage that starts after a good read announces again', async () => {
  let up = true;
  serveRoom('c_ao10', {
    options: () => (up ? [200, { data: LIST('code') }] : [503, { code: 'upstream_error', detail: 'the agent is not answering' }]),
  });
  chat.navigate('#/c/c_ao10');
  await sleep(40);
  const r = state.rooms.c_ao10;
  state.toasts = [];

  up = false;
  await chat.loadAgentOptions(r, { force: true });
  const first = refreshNotices();
  assert.equal(first.length, 1, 'the first outage is announced');
  up = true;
  await chat.loadAgentOptions(r, { force: true });
  up = false;
  await chat.loadAgentOptions(r, { force: true });
  // One notice is on screen at a time, so the second outage's notice replaces
  // the first: the test reads its id, not a count of two on screen.
  const second = refreshNotices();
  assert.equal(second.length, 1, 'one notice on screen at a time');
  assert.notEqual(second[0].id, first[0].id, 'the second outage is announced again, in its own notice');
});

test('an open panel carries the outage inline, so no toast repeats it', async () => {
  let up = true;
  serveRoom('c_ao14', {
    options: () => (up ? [200, { data: LIST('code') }] : [503, { code: 'upstream_error', detail: 'the agent is not answering' }]),
  });
  chat.navigate('#/c/c_ao14');
  await sleep(40);
  const r = state.rooms.c_ao14;
  up = false;
  state.toasts = [];

  chat.showOptionsInline(r, true); // a panel showing the room's options is on screen
  await chat.loadAgentOptions(r, { force: true });
  assert.equal(refreshNotices().length, 0, 'the panel says it inline; no toast repeats it');
  assert.equal(r.agentOptions.failures, 1, 'the failure is counted for the panel to show');
  chat.showOptionsInline(r, false);
});

test('a toast already up comes down when a panel opens over the outage', async () => {
  let up = true;
  serveRoom('c_ao15', {
    options: () => (up ? [200, { data: LIST('code') }] : [503, { code: 'upstream_error', detail: 'the agent is not answering' }]),
  });
  chat.navigate('#/c/c_ao15');
  await sleep(40);
  const r = state.rooms.c_ao15;
  up = false;
  state.toasts = [];

  await chat.loadAgentOptions(r, { force: true });
  assert.equal(refreshNotices().length, 1, 'with no panel open, the outage is announced once');
  chat.showOptionsInline(r, true);
  assert.equal(refreshNotices().length, 0, 'the panel that opens says the same, so the toast comes down');
  chat.showOptionsInline(r, false);
});

test('the toast waits for the last open panel to close, and a good read starts the count over', async () => {
  let up = true;
  serveRoom('c_ao16', {
    options: () => (up ? [200, { data: LIST('code') }] : [503, { code: 'upstream_error', detail: 'the agent is not answering' }]),
  });
  chat.navigate('#/c/c_ao16');
  await sleep(40);
  const r = state.rooms.c_ao16;
  up = false;
  state.toasts = [];

  chat.showOptionsInline(r, true);
  chat.showOptionsInline(r, true); // two panels: the chip's and the drawer's
  await chat.loadAgentOptions(r, { force: true });
  await chat.loadAgentOptions(r, { force: true });
  assert.equal(r.agentOptions.failures, 2, 'each failed read counts');
  assert.equal(refreshNotices().length, 0, 'no toast while a panel shows the outage');
  chat.showOptionsInline(r, false);
  assert.equal(chat.optionsShownInline(r), true, 'one panel is still open');
  chat.showOptionsInline(r, false);
  assert.equal(chat.optionsShownInline(r), false, 'no panel shows the outage now');

  up = true;
  await chat.loadAgentOptions(r, { force: true });
  assert.equal(r.agentOptions.failures, 0, 'a good read starts the count over');
  up = false;
  await chat.loadAgentOptions(r, { force: true });
  assert.equal(refreshNotices().length, 1, 'a new outage with no panel open is announced');
});

test('a thread that does not exist yet stages the pick and carries it on its first turn', async () => {
  mockApi({
    'GET /api/agents/claude/options': { data: LIST('code') },
    'GET /api/providers': { items: [], page: { total: 0 } },
    'GET /api/agents': { items: [{ id: 'claude', name: 'Claude' }], page: { total: 1 } },
  });
  const home = chat.freshRoom();
  chat.setSelection(home, { runtime: 'agent', agentId: 'claude' });
  await chat.loadAgentOptions(home);
  assert.equal(home.agentOptions.list.length, 2, 'the agent probe stands in for the room');

  calls.length = 0;
  const outcome = await chat.setSessionOption(home, 'mode', 'plan');
  assert.equal(outcome, 'staged');
  assert.equal(calls.filter((c) => c.method === 'PUT').length, 0, 'nothing to write on the server yet');
  assert.equal(home.sel.agentOptions.mode, 'plan');

  // the first turn carries the staged picks in the wire's ordered form
  chat.submit(home, 'hello');
  const sent = ws.sent.filter((c) => c.type === 'turn.send').at(-1);
  assert.deepEqual(sent.payload.agentOptions, [{ id: 'mode', value: 'plan' }]);
});

// The stored pick list changed wire form: an ordered [{id, value}] array is
// what the server writes now, while the {id: value} object still decodes.
// A turn carries the array in the order the picker draws, and both forms
// read into the same values for the controls.
test('staged picks ride the first turn as the ordered array the picker shows', async () => {
  mockApi({
    'GET /api/agents/claude/options': { data: LIST('code') },
    'GET /api/providers': { items: [], page: { total: 0 } },
    'GET /api/agents': { items: [{ id: 'claude', name: 'Claude' }], page: { total: 1 } },
  });
  const home = chat.freshRoom();
  chat.setSelection(home, { runtime: 'agent', agentId: 'claude' });
  await chat.loadAgentOptions(home);

  // picked in reverse of the display order on purpose: the map's own order
  // is thinking-then-mode, the picker's list is mode-then-thinking
  await chat.setSessionOption(home, 'thinking', 'true');
  await chat.setSessionOption(home, 'mode', 'plan');

  chat.submit(home, 'hello');
  const sent = ws.sent.filter((c) => c.type === 'turn.send').at(-1);
  assert.deepEqual(sent.payload.agentOptions, [
    { id: 'mode', value: 'plan' },
    { id: 'thinking', value: 'true' },
  ], 'the body is an array in the order the picker draws, not the order clicked');
});

test('a stored pick list reads the same in array form and in object form', async () => {
  mockApi({
    'GET /api/agents/claude/options': { data: LIST('code') },
    'GET /api/providers': { items: [], page: { total: 0 } },
    'GET /api/agents': { items: [{ id: 'claude', name: 'Claude' }], page: { total: 1 } },
  });
  const home = chat.freshRoom();
  chat.setSelection(home, { runtime: 'agent', agentId: 'claude' });
  await chat.loadAgentOptions(home);
  const mode = home.agentOptions.list.find((o) => o.id === 'mode');

  // the array the server writes now
  chat.setSelection(home, { agentOptions: [{ id: 'mode', value: 'plan' }] });
  assert.equal(chat.sessionOptionValue(home, mode), 'plan');
  assert.equal(chat.sessionModeName(home), 'Plan');

  // the object older state carries — a tab staged before this change, for one
  chat.setSelection(home, { agentOptions: { mode: 'bypass' } });
  assert.equal(chat.sessionOptionValue(home, mode), 'bypass');
  assert.equal(chat.sessionModeName(home), 'Bypass Permissions');
});

test('a pick while a turn runs is written at once and shown from the record\'s pending', async () => {
  // The room was busy, so the pick parks in the record's pending: the list
  // the write answers with still reports the running session's value, and
  // the read that follows carries the pick under pending.options. The
  // controls show the pending value — stored, so a reload shows it too.
  let parked = null;
  serveRoom('c_ao4', {
    put: (call, mode) => {
      parked = { id: 'c_ao4', title: 'Agent room', workspace: '', agentId: 'claude',
        pending: { options: [{ id: 'mode', value: call.body.value }], acceptedAt: '2026-11-25T23:15:04Z' } };
      return [202, { data: LIST(mode) }];
    },
    get: () => parked || { id: 'c_ao4', title: 'Agent room', workspace: '', agentId: 'claude' },
  });
  chat.navigate('#/c/c_ao4');
  await sleep(40);
  const r = state.rooms.c_ao4;
  r.settling = true; // a turn owns this room right now
  calls.length = 0;

  const outcome = await chat.setSessionOption(r, 'mode', 'bypass');
  assert.equal(outcome, 'saved');
  assert.equal(optionWrites('c_ao4'), 1, 'the write is sent while the room is busy');
  await sleep(40); // the record read the write asked for
  const opt = r.agentOptions.list.find((o) => o.id === 'mode');
  assert.equal(opt.current, 'code', 'the running session still reports its value');
  assert.equal(r.info.pending.options[0].value, 'bypass', 'the record carries the pick as pending');
  assert.equal(chat.sessionOptionValue(r, opt), 'bypass', 'the pending pick is what shows');
  assert.equal(chat.sessionModeName(r), 'Bypass Permissions');

  // A reload shows the same value — it comes from the record, not this tab.
  const fresh = { ...state.rooms.c_ao4, sel: {}, id: 'c_ao4', info: r.info, agentOptions: r.agentOptions };
  assert.equal(chat.sessionOptionValue(fresh, opt), 'bypass');

  // The next turn drains it: the record no longer carries pending, the list
  // reports the pick, and the controls keep naming it off the list alone.
  parked = null;
  serveRoom('c_ao4', { current: 'bypass' });
  await chat.loadAgentOptions(r, { force: true });
  await chat.loadInfo(r, { force: true });
  const after = r.agentOptions.list.find((o) => o.id === 'mode');
  assert.equal(after.current, 'bypass');
  assert.equal(r.info.pending, undefined, 'pending drained');
  assert.equal(chat.sessionOptionValue(r, after), 'bypass');
  r.settling = false;
});

test('a pending pick the turn drops goes back to the running value', async () => {
  // The parked pick was dropped as invalid — the record drains without the
  // option ever reporting it — and the controls name the running value again.
  const room = { id: 'c_ao6', title: 'Agent room', workspace: '', agentId: 'claude' };
  serveRoom('c_ao6', { get: () => ({ ...room, pending: { options: [{ id: 'mode', value: 'plan' }], acceptedAt: '2026-11-25T23:15:04Z' } }) });
  chat.navigate('#/c/c_ao6');
  await sleep(40);
  const r = state.rooms.c_ao6;
  const opt = r.agentOptions.list.find((o) => o.id === 'mode');
  assert.equal(chat.sessionOptionValue(r, opt), 'plan', 'pending shows while parked');

  serveRoom('c_ao6');
  await chat.loadInfo(r, { force: true });
  assert.equal(r.info.pending, undefined);
  assert.equal(chat.sessionOptionValue(r, opt), 'code', 'the running value shows again once pending is gone');
});

test('an idle pick supersedes the parked one: the record drops it and the controls name the pick', async () => {
  // A pick parked while a turn ran ('plan'). The turn ended, and the owner picked
  // 'bypass' while the room is idle: the server applies it and drops the parked
  // pick for that option. Nothing may keep showing the superseded 'plan' as the
  // value, or as a pick that still applies next turn.
  let mode = 'code';
  let parked = { options: [{ id: 'mode', value: 'plan' }], acceptedAt: '2026-11-25T23:15:04Z' };
  serveRoom('c_ao9', {
    options: () => [200, { data: LIST(mode) }],
    put: (call) => { mode = call.body.value; parked = null; return [200, { data: LIST(mode) }]; },
    get: () => ({ id: 'c_ao9', title: 'Agent room', workspace: '', agentId: 'claude', ...(parked ? { pending: parked } : {}) }),
  });
  chat.navigate('#/c/c_ao9');
  await sleep(40);
  const r = state.rooms.c_ao9;
  const opt = () => r.agentOptions.list.find((o) => o.id === 'mode');
  assert.equal(chat.sessionOptionValue(r, opt()), 'plan', 'the parked pick shows while it waits');

  assert.equal(await chat.setSessionOption(r, 'mode', 'bypass'), 'saved');
  await sleep(40); // the record read the write asked for
  assert.equal(r.info.pending, undefined, 'the superseded pick is dropped from the record');
  assert.equal(chat.sessionOptionValue(r, opt()), 'bypass', 'the controls name the running pick');
  assert.equal(chat.sessionModeName(r), 'Bypass Permissions');
});

test('a change announced by the server is read once, not once per control', async () => {
  serveRoom('c_ao5');
  chat.navigate('#/c/c_ao5');
  await sleep(40);
  calls.length = 0;
  let flushes = 0;
  const off = subscribe(() => { flushes += 1; });

  ws.serve({ type: 'resource.changed', payload: { kind: 'conversation', id: 'c_ao5' } });
  await sleep(350);
  assert.equal(optionReads('c_ao5'), 1, 'one read for the change, however many controls show it');
  assert.ok(flushes > 0, 'and the list the controls read was announced');
  off();
});

// The wire carries a status beside the list: 'ready' is definitive (an empty
// list means the agent truly offers nothing), 'empty' is transient (nothing
// right now — a later read may fill it). The report is the status, never a
// guess from data.length.
test('wire status empty reads as transient; a refresh can fill the list', async () => {
  let payload = { data: [], status: 'empty' };
  serveRoom('c_ao6', { options: () => [200, payload] });
  chat.navigate('#/c/c_ao6');
  await sleep(40);
  const r = state.rooms.c_ao6;
  assert.equal(r.agentOptions.status, 'ready');
  assert.equal(r.agentOptions.list.length, 0);
  assert.equal(r.agentOptions.report, 'empty', 'transient — the permanent sentence does not apply');

  payload = { data: LIST('code'), status: 'ready' };
  await chat.loadAgentOptions(r, { force: true });
  assert.equal(r.agentOptions.report, 'ready');
  assert.equal(r.agentOptions.list.length, 2, 'a transient empty fills again with nothing changing but time');
});

test('wire status ready with an empty list is the definitive empty', async () => {
  serveRoom('c_ao7', { options: () => [200, { data: [], status: 'ready' }] });
  chat.navigate('#/c/c_ao7');
  await sleep(40);
  const r = state.rooms.c_ao7;
  assert.equal(r.agentOptions.list.length, 0);
  assert.equal(r.agentOptions.report, 'ready', 'the agent truly offers no session options');
});

test('the report is the wire status, never a guess from data.length', async () => {
  serveRoom('c_ao8', { options: () => [200, { data: LIST('code'), status: 'empty' }] });
  chat.navigate('#/c/c_ao8');
  await sleep(40);
  const r = state.rooms.c_ao8;
  assert.equal(r.agentOptions.list.length, 2, 'the data still rides');
  assert.equal(r.agentOptions.report, 'empty', 'a filled list does not rewrite the wire status');
});

// The composer's chip shows when there is something to act on and hides only
// for the definitive empty — the wire report decides, not the bare list.
test('the composer chip hides only for a definitive empty', () => {
  assert.equal(chat.agentChipVisible({ status: 'ready', list: [], report: 'empty' }), true, 'transient empty stays — the refresh is actionable');
  assert.equal(chat.agentChipVisible({ status: 'ready', list: [], report: 'ready' }), false, 'definitive empty hides — nothing a click changes');
  assert.equal(chat.agentChipVisible({ status: 'ready', list: [{ id: 'mode' }], report: 'ready' }), true, 'options to pick show as before');
});

test('on the same agent, a model pick to a different model base clears the previous list immediately, then after the PATCH a new GET agent-options runs', async () => {
  let modelId = 'grok-4.7';
  const grokList = LIST('code');
  const composerList = [{ id: 'fast', name: 'Fast', type: 'boolean', current: 'false' }];
  const order = [];
  mockApi({
    'GET /api/conversations/c_ao_model/agent-options': () => {
      order.push('get');
      return [200, { data: modelId === 'composer-2.5' ? composerList : grokList }];
    },
    'GET /api/conversations/c_ao_model/messages': { messages: [{ id: 'm1', role: 'user', content: 'hi' }], effectiveStart: 0, total: 1 },
    'PATCH /api/conversations/c_ao_model': (call) => {
      order.push('patch');
      if (call.body.modelId) modelId = call.body.modelId;
      return { id: 'c_ao_model', title: 'Agent room', workspace: '', runtime: 'agent', agentId: 'claude', modelId };
    },
    'GET /api/conversations/c_ao_model': () => ({ id: 'c_ao_model', title: 'Agent room', workspace: '', runtime: 'agent', agentId: 'claude', modelId }),
    'GET /api/approval-rules': { data: [] },
  });
  chat.navigate('#/c/c_ao_model');
  await sleep(40);
  const r = state.rooms.c_ao_model;
  assert.equal(r.agentOptions.status, 'ready');
  assert.equal(r.agentOptions.list.length, 2);
  calls.length = 0;
  order.length = 0;

  chat.setSelection(r, { runtime: 'agent', agentId: 'claude', providerId: '', modelId: 'composer-2.5', effort: 'default', upstream: '' });
  assert.equal(r.agentOptions.status, 'idle', 'the previous model list is cleared at once');
  assert.equal(r.agentOptions.list.length, 0, 'the previous model rows leave the screen');
  assert.equal(r.agentOptions.key, '');

  await sleep(40);
  assert.deepEqual(order, ['patch', 'get'], 'the new list is read only after the model bind lands');
  assert.equal(r.agentOptions.status, 'ready');
  assert.equal(r.agentOptions.list.length, 1);
  assert.equal(r.agentOptions.list[0].id, 'fast', 'the list is the GET answer for the new model');
});

test('a staged pick on a thread with no id is dropped when the model base changes, and the agent options are read again', async () => {
  mockApi({
    'GET /api/agents/claude/options': { data: LIST('code') },
    'GET /api/providers': { items: [], page: { total: 0 } },
    'GET /api/agents': { items: [{ id: 'claude', name: 'Claude' }], page: { total: 1 } },
  });
  const home = chat.freshRoom();
  chat.setSelection(home, { runtime: 'agent', agentId: 'claude', modelId: 'grok-4.7' });
  await chat.loadAgentOptions(home);
  await chat.setSessionOption(home, 'mode', 'plan');
  assert.equal(home.sel.agentOptions.mode, 'plan');
  calls.length = 0;

  chat.setSelection(home, { modelId: 'composer-2.5' });
  assert.equal(home.sel.agentOptions, undefined, 'the previous model staged picks are gone');
  await sleep(40);
  assert.ok(calls.some((c) => c.method === 'GET' && c.url.includes('/api/agents/claude/options') && c.url.includes('modelId=composer-2.5')),
    'the agent probe is read again for the new model');
});

test('a pick whose modelRowId stays the same does not clear the list or read agent-options again', async () => {
  serveRoom('c_ao_same', { info: { modelId: 'grok-4.7' } });
  chat.navigate('#/c/c_ao_same');
  await sleep(40);
  const r = state.rooms.c_ao_same;
  assert.equal(r.agentOptions.status, 'ready');
  assert.equal(r.agentOptions.list.length, 2);
  calls.length = 0;

  chat.setSelection(r, { runtime: 'agent', agentId: 'claude', providerId: '', modelId: 'grok-4.7[fast=true]', effort: 'default', upstream: '' });
  assert.equal(r.agentOptions.status, 'ready', 'the same model base keeps the list mounted');
  assert.equal(r.agentOptions.list.length, 2);
  await sleep(40);
  assert.equal(optionReads('c_ao_same'), 0, 'no extra agent-options GET for a same-base pick');
});

test('a pick that lands on a different agent still resets the options', async () => {
  serveRoom('c_ao_swap');
  chat.navigate('#/c/c_ao_swap');
  await sleep(40);
  const r = state.rooms.c_ao_swap;
  assert.equal(r.agentOptions.list.length, 2);

  chat.setSelection(r, { runtime: 'agent', agentId: 'other', providerId: '', modelId: 'm', effort: 'default', upstream: '' });
  assert.equal(r.agentOptions.status !== 'ready' || r.agentOptions.list.length === 0, true,
    'another agent offers another list: nothing of this one may show');
});

// ---- session-default model picker (OptionSearch over rankModels) ----

import { installDOM, doc, Ev } from './dom.mjs';

const fire = (el, type, props = {}) => {
  const e = new Ev(type, { bubbles: true });
  Object.assign(e, props);
  el.dispatchEvent(e);
  return e;
};
const optionTexts = () => [...doc.querySelectorAll('[role="option"]')].map((el) => el.textContent.trim());
// The shim's selector engine splits on whitespace, so an attribute value
// with a space cannot be selected — match it by hand.
const modelInput = () => [...doc.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Model');

async function mountDefaults(models) {
  const restore = installDOM();
  const { html, render } = await import('/vendor/preact/htm-preact.mjs');
  const { DefaultOptions } = await import('../components/agent-options.js');
  mockApi({
    'GET /api/agents/agent1/options': { data: [] },
    'GET /api/agents/agent1/models': { status: 'known', data: models },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${DefaultOptions} id="agent1" value=${[]} onChange=${() => {}} />`, host);
  await sleep(40);
  const load = [...host.querySelectorAll('button')].find((el) => el.textContent.includes('Choose defaults'));
  assert.ok(load, 'the defaults editor offers its load action');
  fire(load, 'click', { detail: 0 });
  await sleep(80);
  const trigger = host.querySelector('button[aria-haspopup="listbox"]');
  assert.ok(trigger, 'the model row is the searchable picker');
  fire(trigger, 'click', { detail: 0 });
  await sleep(60);
  return { restore, host, render, html, DefaultOptions };
}

test('A1 the model query ranks rows by rankModels tiers and matches every word', async () => {
  const mounted = await mountDefaults([
    { id: 'm-exact', name: 'GPT 4' },
    { id: 'm-prefix', name: 'GPT 4o' },
    { id: 'm-contains', name: 'Run GPT 4 Fast' },
    { id: 'm-gpt', name: 'GPT' },
    { id: 'm-other', name: 'Claude' },
  ]);
  try {
    const input = modelInput();
    assert.ok(input, 'the model search input is in the picker');
    input.value = 'gpt 4';
    fire(input, 'input');
    await sleep(40);
    assert.deepEqual(optionTexts(), [
      'Agent’s default',
      'GPT 4',
      'GPT 4o',
      'Run GPT 4 Fast',
    ], 'exact, then prefix, then contains; non-matches drop out');
  } finally {
    mounted.render(null, mounted.host);
    mounted.host.remove();
    mounted.restore();
  }
});

test('A2 an empty model query lists every model in input order, bounded at 5,000', async () => {
  const models = Array.from({ length: 5000 }, (_, i) => ({ id: `mod-${i}`, name: `Model ${i}` }));
  const mounted = await mountDefaults(models);
  try {
    const texts = optionTexts();
    assert.ok(texts.length <= 40, `mounted ${texts.length} options`);
    assert.equal(texts[0], 'Agent’s default', 'the none row leads');
    assert.equal(texts[1], 'Model 0', 'the first catalog row is first');
    assert.equal(texts[2], 'Model 1', 'input order is kept');
    assert.ok(texts.includes('Model 16') || texts.length > 15, 'the window reaches into the list');
  } finally {
    mounted.render(null, mounted.host);
    mounted.host.remove();
    mounted.restore();
  }
});

test('A3 changing the model reloads that model list and drops unoffered picks', async () => {
  const restore = installDOM();
  const { html, render, useState } = await import('/vendor/preact/htm-preact.mjs');
  const { DefaultOptions } = await import('../components/agent-options.js');
  const grok = [
    { id: 'mode', name: 'Mode', type: 'select', choices: [{ value: 'plan', name: 'Plan' }] },
    { id: 'effort', name: 'Effort', type: 'select', choices: [{ value: 'high', name: 'High' }] },
  ];
  const composer = [
    { id: 'mode', name: 'Mode', type: 'select', choices: [{ value: 'plan', name: 'Plan' }] },
    { id: 'fast', name: 'Fast', type: 'boolean' },
  ];
  mockApi({
    'GET /api/agents/agent1/options': (call) => {
      const model = new URL(call.url, 'http://localhost').searchParams.get('modelId');
      return { data: model === 'composer-2.5' ? composer : grok, status: 'ready' };
    },
    'GET /api/agents/agent1/models': {
      status: 'known',
      data: [{ id: 'grok-4.7', name: 'Grok' }, { id: 'composer-2.5', name: 'Composer' }],
    },
  });
  let latest = [];
  function Harness() {
    const [value, setValue] = useState([]);
    return html`<${DefaultOptions} id="agent1" value=${value} onChange=${(v) => { latest = v; setValue(v); }} />`;
  }
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const labelled = (text) => [...host.querySelectorAll('span')].some((el) => el.textContent.trim() === text);
  const until = async (ok, message) => {
    const end = Date.now() + 1500;
    while (!ok()) {
      if (Date.now() > end) assert.fail(message);
      await sleep(10);
    }
  };
  const pickModel = async (name) => {
    const trigger = host.querySelector('button[aria-haspopup="listbox"]');
    assert.ok(trigger, 'the model row is the searchable picker');
    fire(trigger, 'click', { detail: 0 });
    await sleep(40);
    const row = [...doc.querySelectorAll('[role="option"]')].find((el) => el.textContent.trim() === name);
    assert.ok(row, `the model list offers ${name}`);
    fire(row, 'click', { detail: 0 });
    await until(() => host.textContent.includes(name), `the model pick ${name} did not land`);
  };
  try {
    render(html`<${Harness} />`, host);
    await sleep(40);
    const load = [...host.querySelectorAll('button')].find((el) => el.textContent.includes('Choose defaults'));
    assert.ok(load, 'the defaults editor offers its load action');
    fire(load, 'click', { detail: 0 });
    await until(() => labelled('Effort'), 'the first load did not show Effort');

    await pickModel('Grok');
    await until(() => calls.some((c) => c.url.includes('/api/agents/agent1/options') && c.url.includes('modelId=grok-4.7')),
      'picking Grok did not read that model list');
    await until(() => labelled('Effort'), 'Grok did not show Effort');

    const effort = host.querySelector('select[aria-label="Effort"]');
    assert.ok(effort?._slim, 'the Effort select mounted');
    effort._slim.events.afterChange([{ value: 'high' }]);
    await until(() => latest.some((p) => p.id === 'effort' && p.value === 'high'), 'the Effort pick was not stored');

    await pickModel('Composer');
    await until(() => calls.some((c) => c.url.includes('modelId=composer-2.5')),
      'picking Composer did not read that model list');
    await until(() => labelled('Fast') && !labelled('Effort'), 'Composer still showed Effort or hid Fast');
    assert.equal(labelled('Effort'), false, 'the Effort row stayed after the model change');
    assert.equal(labelled('Fast'), true, 'the Fast row is missing for Composer');
    assert.equal(latest.some((p) => p.id === 'effort'), false, 'onChange still carries effort');
    assert.equal(latest.some((p) => p.id === 'model' && p.value === 'composer-2.5'), true, 'the model pick was dropped');
  } finally {
    render(null, host);
    host.remove();
    restore();
  }
});

test('A4 a transient empty answer keeps stored picks until a definitive list arrives', async () => {
  const restore = installDOM();
  const { html, render, useState } = await import('/vendor/preact/htm-preact.mjs');
  const { DefaultOptions } = await import('../components/agent-options.js');
  const ready = [
    { id: 'mode', name: 'Mode', type: 'select', choices: [{ value: 'plan', name: 'Plan' }] },
    { id: 'effort', name: 'Effort', type: 'select', choices: [{ value: 'high', name: 'High' }] },
  ];
  const composer = [
    { id: 'mode', name: 'Mode', type: 'select', choices: [{ value: 'plan', name: 'Plan' }] },
    { id: 'fast', name: 'Fast', type: 'boolean' },
  ];
  let phase = 'ready';
  mockApi({
    'GET /api/agents/agent1/options': () => {
      if (phase === 'empty') return { data: [], status: 'empty' };
      if (phase === 'composer') return { data: composer, status: 'ready' };
      return { data: ready, status: 'ready' };
    },
    'GET /api/agents/agent1/models': {
      status: 'known',
      data: [{ id: 'grok-4.7', name: 'Grok' }, { id: 'composer-2.5', name: 'Composer' }],
    },
  });
  let latest = [];
  function Harness() {
    const [value, setValue] = useState([]);
    return html`<${DefaultOptions} id="agent1" value=${value} onChange=${(v) => { latest = v; setValue(v); }} />`;
  }
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const labelled = (text) => [...host.querySelectorAll('span')].some((el) => el.textContent.trim() === text);
  const until = async (ok, message) => {
    const end = Date.now() + 1500;
    while (!ok()) {
      if (Date.now() > end) assert.fail(message);
      await sleep(10);
    }
  };
  try {
    render(html`<${Harness} />`, host);
    await sleep(40);
    const load = [...host.querySelectorAll('button')].find((el) => el.textContent.includes('Choose defaults'));
    assert.ok(load, 'the defaults editor offers its load action');
    fire(load, 'click', { detail: 0 });
    await until(() => labelled('Effort'), 'the first load did not show Effort');

    const effort = host.querySelector('select[aria-label="Effort"]');
    assert.ok(effort?._slim, 'the Effort select mounted');
    effort._slim.events.afterChange([{ value: 'high' }]);
    await until(() => latest.some((p) => p.id === 'effort' && p.value === 'high'), 'the Effort pick was not stored');

    phase = 'empty';
    const trigger = host.querySelector('button[aria-haspopup="listbox"]');
    assert.ok(trigger, 'the model row is the searchable picker');
    fire(trigger, 'click', { detail: 0 });
    await sleep(40);
    const row = [...doc.querySelectorAll('[role="option"]')].find((el) => el.textContent.trim() === 'Composer');
    assert.ok(row, 'the model list offers Composer');
    fire(row, 'click', { detail: 0 });
    await until(() => host.textContent.includes('The agent reports no options right now.'),
      'the transient empty answer did not show');
    assert.equal(latest.some((p) => p.id === 'effort' && p.value === 'high'), true,
      'a transient empty answer dropped the stored Effort pick');

    phase = 'composer';
    const refresh = [...host.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Refresh');
    assert.ok(refresh, 'the empty answer offers Refresh');
    fire(refresh, 'click', { detail: 0 });
    await until(() => labelled('Fast'), 'the later ready list did not show Fast');
    assert.equal(latest.some((p) => p.id === 'effort'), false, 'the definitive composer list kept effort');
  } finally {
    render(null, host);
    host.remove();
    restore();
  }
});
