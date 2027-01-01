// The durable input queue as the owner sees it (ADR-0006): a busy room's
// send is a POST /inputs with a client-minted inputId, an idle room with
// an open queue queues instead of sending, the tray renders the server's
// list, Edit/✞/Resume/Cancel act on it, and the held banner names the
// rule that parked the messages.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
installDOM();
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Tray } = await import('../components/composer.js');

let ws;
const sentTurns = () => ws.sent.filter((c) => c.type === 'turn.send');
const inputCalls = () => calls.filter((c) => c.method === 'POST' && /\/inputs$/.test(c.url));
const inputLists = () => calls.filter((c) => c.method === 'GET' && /\/inputs$/.test(c.url));
const inputActions = () => calls.filter((c) => c.method === 'POST' && /\/inputs\/[^/]+\/(recall|resume)$/.test(c.url));

// serveThread answers the reads a thread view makes. Route order matters:
// mockApi matches by prefix, so the inputs list sits before the room read
// that would swallow it, and extra routes override by key. The queue's
// POST answers 201 by default; tests about its refusals override the route.
function serveThread(id, { messages = [], info = {} } = {}, extra = {}) {
  mockApi({
    [`POST /api/conversations/${id}/inputs`]: [201, { data: { inputId: 'in_q', position: 1 } }],
    [`GET /api/conversations/${id}/messages`]: [200, { messages, effectiveStart: 0, total: messages.length }],
    [`GET /api/conversations/${id}/inputs`]: { data: [] },
    [`GET /api/conversations/${id}`]: { id, title: 'Thread', workspace: '', ...info },
    ...extra,
  });
}

const opened = (cmd, conversationId, turnId = 't1', payload) =>
  ws.serve({ type: 'turn.opened', requestId: cmd.requestId, conversationId, turnId, seq: 0, ...(payload ? { payload } : {}) });

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};

// openBusyThread opens c_1 and leaves a steerable turn running on it.
async function openBusyThread(extra = {}, info = {}) {
  serveThread('c_1', { messages: [{ id: 'm1', role: 'user', content: 'first' }], info: { runtime: 'harness', providerId: 'p', modelId: 'm', ...info } }, extra);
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
  state.confirm = null;
  ws.sent.length = 0;
  chat.navigate('#/');
});

// ---------- routing: the composer decides queue vs send ----------

test('a send while the room is busy is a durable queue post carrying the turn.send payload', async () => {
  const { r } = await openBusyThread();
  calls.length = 0;
  ws.sent.length = 0;
  r.draft = '';
  assert.equal(chat.submit(r, 'queued words', [], [{ key: 'k', status: 'ready', id: 'u_1', name: 'a.txt' }]), true);
  await sleep(30);
  assert.equal(inputCalls().length, 1);
  const body = inputCalls()[0].body;
  assert.equal(body.content, 'queued words');
  assert.ok(body.inputId, 'the client mints the dedupe id');
  assert.deepEqual(body.uploads, ['u_1'], 'uploads ride the same field turn.send uses');
  assert.equal(body.providerId, 'p', 'the queue post carries the room binding the way turn.send would');
  assert.equal(sentTurns().length, 0, 'no turn.send while the room is busy');
  assert.equal(r.draft, '', 'the accepted post spends the draft — nothing is restored');
});

test('a refused queue post hands the draft back and says why', async () => {
  await openBusyThread({
    'POST /api/conversations/c_1/inputs': [429, { code: 'queue_full', detail: 'queue full' }],
  });
  const r = state.rooms.c_1;
  calls.length = 0;
  r.draft = '';
  assert.equal(chat.submit(r, 'do not lose me'), true);
  await sleep(40);
  assert.equal(inputCalls().length, 1);
  assert.equal(r.draft, 'do not lose me', 'the refused send keeps the draft');
  assert.equal(state.toasts.at(-1)?.message, "This room's queue is full.");
});

test('Ctrl+Enter in an idle room queues instead of sending', async () => {
  serveThread('c_1', { messages: [{ id: 'm1', role: 'user', content: 'first' }] });
  chat.navigate('#/c/c_1');
  await sleep(40);
  const r = state.rooms.c_1;
  calls.length = 0;
  r.draft = '';
  assert.equal(chat.submit(r, 'later', [], [], '', true), true);
  await sleep(30);
  assert.equal(inputCalls().length, 1, 'the explicit queue goes to POST /inputs');
  assert.equal(sentTurns().length, 0, 'an idle room still queues on request');
});

test('an idle room whose queue already holds inputs queues instead of sending', async () => {
  serveThread('c_1', {
    messages: [{ id: 'm1', role: 'user', content: 'first' }],
    info: { inputs: { waiting: 1 } },
  });
  chat.navigate('#/c/c_1');
  await sleep(60);
  const r = state.rooms.c_1;
  assert.equal(r.queueState?.waiting, 1, 'the room read seeded the projection');
  calls.length = 0;
  r.draft = '';
  assert.equal(chat.submit(r, 'behind it'), true);
  await sleep(30);
  assert.equal(inputCalls().length, 1, 'open inputs route the send to the queue');
  assert.equal(sentTurns().length, 0);
});

// ---------- the tray: server list, recall, edit ----------

const item = (over = {}) => ({
  inputId: 'in_1', status: 'waiting', text: 'queued words', origin: 'web',
  acceptedAt: '2025-01-01T00:00:00Z', input: {}, ...over,
});

test('the tray renders the server list — preview, Edit, and remove', async () => {
  const r = chat.room('c_tray');
  r.id = 'c_tray';
  r.inputItems = [
    item({ inputId: 'in_1', text: 'first queued', input: { attachments: [{ id: 'u_1', name: 'spec.txt' }] } }),
    item({ inputId: 'in_2', status: 'held', text: 'held words', holdReason: 'failed' }),
  ];
  const host = mount(html`<${Tray} room=${r} />`);
  try {
    // Two rows collapse into the tray's one line; the owner opens it once.
    assert.equal(host.querySelectorAll('[data-tray-row="queued"]').length, 0, 'two queued rows must start folded');
    const fold = host.querySelector('[data-tray-fold]');
    assert.ok(fold, 'the fold control is missing');
    assert.match(fold.textContent, /1 held · 1 queued/);
    fold.click();
    await sleep(20);
    const text = host.textContent;
    assert.match(text, /first queued/);
    assert.match(text, /held words/);
    assert.match(text, /Queued/);
    assert.match(text, /Held/);
    assert.equal(host.querySelectorAll('[data-tray-row="queued"]').length, 2);
    assert.ok(host.textContent.includes('Edit'), 'the edit action is offered');
    assert.ok([...host.querySelectorAll('button')].some((b) => b.getAttribute('aria-label') === 'Remove from queue'), 'the recall action is offered');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('a foreign queued line names its sender and has no Edit', async () => {
  const cases = [
    [item({ inputId: 'in_a', text: 'run the watch', userType: 'dispatch', dispatch: { source: 'automation', id: 'au_1', name: 'WEC CVE watch' } }), /Automation · WEC CVE watch/, false],
    [item({ inputId: 'in_b', text: 'do the ticket', userType: 'dispatch', dispatch: { source: 'board', ref: '448', name: 'Title', projectId: 'p1' } }), /Board · #448/, false],
    [item({ inputId: 'in_c', text: 'from lion', userType: 'relay', relay: { id: 'c_lion', label: 'lion' } }), /Relayed · @lion/, false],
    [item({ inputId: 'in_d', text: 'brief', userType: 'relay', handoff: { kind: 'update' } }), /Fusion lead · Update from the lead/, false],
    [item({ inputId: 'in_e', text: 'from Ana', chat: { channel: 'whatsapp', sender: 'Ana', owner: false } }), /Ana · WhatsApp/, false],
    [item({ inputId: 'in_f', text: 'owner words' }), /owner words/, true],
  ];
  for (const [queued, label, editable] of cases) {
    const r = chat.room('c_tray_' + queued.inputId);
    r.id = r.id || ('c_tray_' + queued.inputId);
    r.info = { projectId: 'p1' };
    r.inputItems = [queued];
    const host = mount(html`<${Tray} room=${r} />`);
    try {
      const row = host.querySelector('[data-tray-row="queued"]');
      assert.ok(row, 'the queued row is missing for ' + queued.inputId);
      assert.match(row.textContent, label);
      assert.equal([...row.querySelectorAll('button')].some((b) => b.textContent === 'Edit'), editable);
      assert.ok([...row.querySelectorAll('button')].some((b) => b.getAttribute('aria-label') === 'Remove from queue'));
    } finally {
      render(null, host);
      host.remove();
    }
  }
});

test('editQueuedInput refuses a foreign item and leaves the draft alone', async () => {
  mockApi({
    'POST /api/conversations/c_tray/inputs/in_1/recall': 204,
    'GET /api/conversations/c_tray/inputs': { data: [] },
  });
  const r = chat.room('c_tray');
  r.id = 'c_tray';
  r.draft = 'keep me';
  r.queueState = { waiting: 1, held: null };
  const foreign = item({ inputId: 'in_1', text: 'run the watch', userType: 'dispatch', dispatch: { source: 'automation', name: 'Watch' } });
  r.inputItems = [foreign];
  assert.equal(await chat.editQueuedInput(r, foreign), false);
  assert.equal(r.draft, 'keep me');
  assert.equal(inputActions().length, 0, 'a refused edit does not recall');
});

test('✕ still removes a foreign queued line', async () => {
  mockApi({
    'POST /api/conversations/c_tray/inputs/in_1/recall': 204,
    'GET /api/conversations/c_tray/inputs': { data: [] },
  });
  const r = chat.room('c_tray');
  r.id = 'c_tray';
  r.queueState = { waiting: 1, held: null };
  r.inputItems = [item({ inputId: 'in_1', text: 'run the watch', userType: 'dispatch', dispatch: { source: 'automation', name: 'Watch' } })];
  assert.equal(await chat.recallQueuedInput(r, r.inputItems[0]), true);
  await sleep(20);
  assert.ok(inputActions().some((c) => c.url.endsWith('/inputs/in_1/recall')));
});

test('✕ recalls the acceptance without a confirm', async () => {
  // Action routes precede nothing here — there is no collection POST to
  // shadow them; the list read answers empty after the recall.
  mockApi({
    'POST /api/conversations/c_tray/inputs/in_1/recall': 204,
    'GET /api/conversations/c_tray/inputs': { data: [] },
  });
  const r = chat.room('c_tray');
  r.id = 'c_tray';
  r.queueState = { waiting: 1, held: null };
  r.inputItems = [item({ inputId: 'in_1' })];
  assert.equal(await chat.recallQueuedInput(r, r.inputItems[0]), true);
  await sleep(20);
  assert.ok(inputActions().some((c) => c.url.endsWith('/inputs/in_1/recall')), 'the recall post went out');
  assert.equal(state.confirm, null, 'discard asks nothing');
});

test('a recall answered 409 says the message already started and refetches', async () => {
  mockApi({
    'POST /api/conversations/c_tray/inputs/in_1/recall': [409, { code: 'conflict', detail: 'claimed' }],
    'GET /api/conversations/c_tray/inputs': { data: [item({ inputId: 'in_1' })] },
  });
  const r = chat.room('c_tray');
  r.id = 'c_tray';
  r.queueState = { waiting: 1, held: null };
  r.inputItems = [item({ inputId: 'in_1' })];
  const before = inputLists().length;
  assert.equal(await chat.recallQueuedInput(r, r.inputItems[0]), false);
  await sleep(30);
  assert.equal(state.toasts.at(-1)?.message, 'That message already started.');
  assert.ok(inputLists().length > before, 'the list refetches after the refusal');
});

test('Edit recalls, then restores text, references, chips — and says what is missing', async () => {
  mockApi({
    'POST /api/conversations/c_tray/inputs/in_1/recall': 204,
    'GET /api/conversations/c_tray/inputs': { data: [] },
  });
  const r = chat.room('c_tray');
  r.id = 'c_tray';
  r.sel = { runtime: 'harness', providerId: 'p', modelId: 'm' };
  r.queueState = { waiting: 1, held: null };
  r.inputItems = [item({
    inputId: 'in_1',
    text: 'look spec.txt',
    input: {
      references: [{ kind: 'file', id: 'f_1', label: 'spec.txt', start: 5, end: 13 }],
      attachments: [{ id: 'u_1', name: 'a.txt', mediaType: 'text/plain', size: 4 }],
      notes: [{ text: '[1] fix this — Save', screenshot: { id: 'u_2', name: 'element-1.png', mediaType: 'image/png', size: 9 } }],
      missing: ['gone.png'],
    },
  })];
  assert.equal(await chat.editQueuedInput(r, r.inputItems[0]), true);
  await sleep(20);
  assert.ok(inputActions().some((c) => c.url.endsWith('/inputs/in_1/recall')), 'edit recalls first');
  assert.equal(r.draft, 'look spec.txt\n[1] fix this — Save', 'the mark returns as a note line after the text');
  const ref = r.refs.find((x) => x.id === 'f_1');
  assert.ok(ref, 'the reference chip is back');
  assert.deepEqual([ref.start, ref.end], [5, 13]);
  assert.deepEqual(r.files.map((f) => f.id), ['u_1', 'u_2'], 'attachment and screenshot are file chips');
  assert.equal(r.files[0].name, 'a.txt');
  assert.equal(state.toasts.at(-1)?.message, "Some parts couldn't be restored: gone.png");
});

// ---------- the held banner ----------

test('the banner names the held count and the rule that parked them', async () => {
  const held = (id, reason) => item({ inputId: id, status: 'held', text: 'held ' + id, holdReason: reason });
  for (const [reason, line] of [['failed', 'Held because the last turn failed, was stopped, or could not start.'], ['aged', 'Held because it waited more than 12 hours.']]) {
    const r = chat.room('c_banner_' + reason);
    r.id = r.key;
    r.inputItems = [held('in_1', reason)];
    const host = mount(html`<${Tray} room=${r} />`);
    try {
      assert.match(host.textContent, /1 message is waiting for your decision/);
      assert.ok(host.textContent.includes(line), reason);
      assert.ok(host.textContent.includes('Resume'));
      assert.ok(host.textContent.includes('Cancel'));
    } finally {
      render(null, host);
      host.remove();
    }
  }
  const r = chat.room('c_banner_many');
  r.id = r.key;
  r.inputItems = [held('in_1', 'aged'), held('in_2', 'aged')];
  const host = mount(html`<${Tray} room=${r} />`);
  try {
    // Two rows fold: the line counts the held ones, and the banner waits
    // behind the one click that opens the tray.
    assert.equal(host.querySelector('[data-tray-row="held"]'), null, 'the held banner showed on a folded tray');
    const fold = host.querySelector('[data-tray-fold]');
    assert.ok(fold && /2 held/.test(fold.textContent), `folded line = ${fold?.textContent}`);
    fold.click();
    await sleep(20);
    assert.match(host.textContent, /2 messages are waiting for your decision/);
  } finally {
    render(null, host);
    host.remove();
  }
});

test('Resume posts resume for each held item in list order', async () => {
  mockApi({
    'POST /api/conversations/c_held/inputs/in_1/resume': 204,
    'POST /api/conversations/c_held/inputs/in_2/resume': 204,
    'GET /api/conversations/c_held/inputs': { data: [] },
  });
  const r = chat.room('c_held');
  r.id = 'c_held';
  r.queueState = { waiting: 0, held: item({ inputId: 'in_1', status: 'held' }) };
  r.inputItems = [
    item({ inputId: 'in_1', status: 'held', holdReason: 'failed' }),
    item({ inputId: 'in_2', status: 'held', holdReason: 'failed' }),
    item({ inputId: 'in_3', status: 'waiting' }),
  ];
  await chat.resumeHeldInputs(r);
  await sleep(30);
  const resumes = inputActions().filter((c) => c.url.endsWith('/resume')).map((c) => c.url);
  assert.deepEqual(resumes, [
    '/api/conversations/c_held/inputs/in_1/resume',
    '/api/conversations/c_held/inputs/in_2/resume',
  ], 'held items resume in sequence order — the waiting one is not resumed');
});

test('Cancel confirms, then recalls each held item', async () => {
  mockApi({
    'POST /api/conversations/c_held/inputs/in_1/recall': 204,
    'POST /api/conversations/c_held/inputs/in_2/recall': 204,
    'GET /api/conversations/c_held/inputs': { data: [] },
  });
  const r = chat.room('c_held');
  r.id = 'c_held';
  r.queueState = { waiting: 0, held: item({ inputId: 'in_1', status: 'held' }) };
  r.inputItems = [
    item({ inputId: 'in_1', status: 'held' }),
    item({ inputId: 'in_2', status: 'held' }),
    item({ inputId: 'in_3', status: 'waiting' }),
  ];
  const pending = chat.cancelHeldInputs(r);
  await sleep(10);
  assert.equal(state.confirm?.title, 'Cancel 2 held messages?');
  assert.equal(state.confirm?.danger, true);
  state.confirm.resolve(false);
  await pending;
  await sleep(10);
  assert.equal(inputActions().filter((c) => c.url.endsWith('/recall')).length, 0, 'declining recalls nothing');

  const again = chat.cancelHeldInputs(r);
  await sleep(10);
  state.confirm.resolve(true);
  await again;
  await sleep(30);
  const recalls = inputActions().filter((c) => c.url.endsWith('/recall')).map((c) => c.url);
  assert.deepEqual(recalls, [
    '/api/conversations/c_held/inputs/in_1/recall',
    '/api/conversations/c_held/inputs/in_2/recall',
  ], 'only the held items are recalled, in order');
});

// ---------- terminals and live frames ----------

test('a turn.queued terminal is accepted-and-deferred: no failure card, nothing restored', async () => {
  serveThread('c_1', { messages: [{ id: 'm1', role: 'user', content: 'first' }] });
  const home = chat.freshRoom();
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'm' };
  home.draft = '';
  assert.equal(chat.submit(home, 'deferred words'), true);
  const cmd = sentTurns().at(-1);
  opened(cmd, 'c_1', 't9');
  await sleep(10);
  ws.serve({
    type: 'turn.queued', requestId: cmd.requestId, conversationId: 'c_1', turnId: 't9', seq: 1,
    payload: { queued: true, inputId: 'in_d1', userMessagePersisted: false, resyncRequired: true },
  });
  await sleep(40);
  const room = state.rooms.c_1;
  assert.equal(room.failed, null, 'no failure card for an accepted input');
  assert.equal(room.live, null, 'the shell closes');
  assert.equal(room.pendingOpen, null);
  assert.equal(state.toasts.filter((t) => t.kind === 'error').length, 0, 'no error toast');
});

test('a conversation.queued frame carrying inputs refetches the open room\'s list', async () => {
  serveThread('c_1', {
    messages: [{ id: 'm1', role: 'user', content: 'first' }],
    info: { inputs: { waiting: 1 } },
  }, {
    'GET /api/conversations/c_1/inputs': { data: [item({ inputId: 'in_srv', text: 'from server' })] },
  });
  chat.navigate('#/c/c_1');
  await sleep(60);
  const r = state.rooms.c_1;
  assert.equal(r.queueState?.waiting, 1);
  await sleep(30);
  const listsBefore = inputLists().length;
  assert.ok(listsBefore > 0, 'the room read fetched the list once');
  r.inputItems = [];
  ws.serve({
    type: 'conversation.queued', conversationId: 'c_1',
    payload: { waiting: 1, inputs: { waiting: 2 } },
  });
  await sleep(40);
  assert.ok(inputLists().length > listsBefore, 'the frame refetched the list');
  assert.equal(r.inputItems[0]?.inputId, 'in_srv');
});

test('a read answered after the queue drained does not bring the retired row back', async () => {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  serveThread('c_1', { messages: [{ id: 'm1', role: 'user', content: 'first' }] }, {
    'GET /api/conversations/c_1/inputs': async () => {
      const answer = { data: [item({ inputId: 'in_late', text: 'retired words' })] };
      await gate;
      return answer;
    },
  });
  chat.navigate('#/c/c_1');
  await sleep(60);
  const r = state.rooms.c_1;
  ws.serve({ type: 'conversation.queued', conversationId: 'c_1', payload: { waiting: 1, inputs: { waiting: 1 } } });
  await sleep(10);
  ws.serve({ type: 'conversation.queued', conversationId: 'c_1', payload: { waiting: 0, inputs: { waiting: 0 } } });
  await sleep(10);
  release();
  await sleep(40);
  const host = mount(html`<${Tray} room=${r} />`);
  try {
    assert.equal(host.textContent.includes('retired words'), false, 'the drained message is not queued again');
  } finally {
    render(null, host);
    host.remove();
  }
});

// ---------- the drained turn's recent ----------
//
// A queued send runs later as a server-initiated turn: no requestId, no
// watcher needed. Its terminal conversation.activity names the durable
// input and the dispatched binding, which is how this tab records the
// recent after the owner left the room. Only inputs this tab queued
// match — another tab's, a channel's, an agent's never do.

const recentKeys = () => state.prefs['models.recent.bindings'] || [];
const activity = (conversationId, turnId, payload) =>
  ws.serve({ type: 'conversation.activity', conversationId, turnId, payload });
const BIND_A = { runtime: 'harness', providerId: 'p1', modelId: 'm1', service: 'openai_api' };
const BIND_B = { runtime: 'harness', providerId: 'p2', modelId: 'm2', service: 'chatgpt_plan' };
const keyOf = (b) => JSON.stringify([b.runtime, b.providerId || b.agentId, b.modelId, b.service]);

test('a queued send records its recent from the drained turn — after leaving the room', async () => {
  const { r } = await openBusyThread();
  calls.length = 0;
  r.draft = '';
  assert.equal(chat.submit(r, 'queued words'), true);
  await sleep(30);
  const inputId = inputCalls()[0].body.inputId;
  assert.ok(inputId, 'the post carried the client-minted id');
  state.prefs = { ...state.prefs, 'models.recent.bindings': [] };

  // The owner navigates away and the room is gone before the drain runs.
  chat.navigate('#/');
  delete state.rooms.c_1;
  activity('c_1', 't_main', { state: 'completed', kind: 'send', inputId, binding: BIND_A });
  await sleep(20);
  assert.deepEqual(recentKeys(), [keyOf(BIND_A)], 'the terminal activity recorded the actual route');
});

test('a turn.send deferred to the queue records its recent the same way', async () => {
  serveThread('c_1', { messages: [{ id: 'm1', role: 'user', content: 'first' }] });
  const home = chat.freshRoom();
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'm' };
  home.draft = '';
  state.prefs = { ...state.prefs, 'models.recent.bindings': [] };
  assert.equal(chat.submit(home, 'deferred words'), true);
  const cmd = sentTurns().at(-1);
  opened(cmd, 'c_1', 't9');
  await sleep(10);
  ws.serve({
    type: 'turn.queued', requestId: cmd.requestId, conversationId: 'c_1', turnId: 't9', seq: 1,
    payload: { queued: true, inputId: 'in_srv', userMessagePersisted: false, resyncRequired: true },
  });
  await sleep(20);
  assert.deepEqual(recentKeys(), [], 'the queue acceptance itself records nothing');

  // The drain runs it as its own turn; the room was never opened here.
  activity('c_1', 't_dq', { state: 'completed', kind: 'send', inputId: 'in_srv', binding: BIND_B });
  await sleep(20);
  assert.deepEqual(recentKeys(), [keyOf(BIND_B)]);
});

test('foreign inputs, opened edges, and binding-less terminals record nothing', async () => {
  const { r } = await openBusyThread();
  calls.length = 0;
  r.draft = '';
  assert.equal(chat.submit(r, 'queued words'), true);
  await sleep(30);
  const inputId = inputCalls()[0].body.inputId;
  state.prefs = { ...state.prefs, 'models.recent.bindings': [] };

  // Another tab's (or a channel's) input id never matches this tab's set.
  activity('c_1', 't_x', { state: 'completed', kind: 'send', inputId: 'in_foreign', binding: BIND_A });
  // The opened edge names no input and no binding.
  activity('c_1', 't_x', { state: 'opened', kind: 'send' });
  // A failed terminal for our input without a binding — the turn died
  // before dispatch — retires the id and records nothing.
  activity('c_1', 't_x', { state: 'failed', kind: 'send', inputId });
  await sleep(20);
  assert.deepEqual(recentKeys(), []);

  // A second queued input whose terminal completes with no binding —
  // same answer: the id retires, the recents stay empty.
  assert.equal(chat.submit(r, 'again'), true);
  await sleep(30);
  const inputId2 = inputCalls().at(-1).body.inputId;
  activity('c_1', 't_y', { state: 'completed', kind: 'send', inputId: inputId2 });
  await sleep(20);
  assert.deepEqual(recentKeys(), []);
});

test('a refused queue post leaves an id that can never record', async () => {
  await openBusyThread({
    'POST /api/conversations/c_1/inputs': [429, { code: 'queue_full', detail: 'queue full' }],
  });
  const r = state.rooms.c_1;
  calls.length = 0;
  r.draft = '';
  assert.equal(chat.submit(r, 'do not lose me'), true);
  await sleep(40);
  const inputId = inputCalls()[0].body.inputId;
  assert.ok(inputId);
  state.prefs = { ...state.prefs, 'models.recent.bindings': [] };
  // Even if a terminal activity somehow named the refused id, this tab
  // untracked it when the POST was refused.
  activity('c_1', 't_z', { state: 'completed', kind: 'send', inputId, binding: BIND_A });
  await sleep(20);
  assert.deepEqual(recentKeys(), []);
});

test('terminal and activity mirrors record once — replay cannot reorder recents', async () => {
  serveThread('c_1', { messages: [{ id: 'm1', role: 'user', content: 'first' }] });
  chat.navigate('#/c/c_1');
  await sleep(40);
  const r = state.rooms.c_1;
  state.prefs = { ...state.prefs, 'models.recent.bindings': [] };
  // Two explicit queue posts: the ids the drain's turns will name.
  assert.equal(chat.submit(r, 'first queued', [], [], '', true), true);
  await sleep(20);
  const in1 = inputCalls().at(-1).body.inputId;
  assert.equal(chat.submit(r, 'second queued', [], [], '', true), true);
  await sleep(20);
  const in2 = inputCalls().at(-1).body.inputId;

  const term = (turnId, binding) =>
    ws.serve({ type: 'turn.completed', requestId: '', conversationId: 'c_1', turnId, seq: 1,
      payload: { userMessagePersisted: true, binding } });

  // Turn 1: the activity mirror lands before the journaled terminal.
  activity('c_1', 'td1', { state: 'opened', kind: 'send' });
  await sleep(10);
  activity('c_1', 'td1', { state: 'completed', kind: 'send', inputId: in1, binding: BIND_A });
  term('td1', BIND_A);
  await sleep(20);
  assert.deepEqual(recentKeys(), [keyOf(BIND_A)]);

  // Turn 2: the journaled terminal lands first, the mirror after.
  activity('c_1', 'td2', { state: 'opened', kind: 'send' });
  await sleep(10);
  term('td2', BIND_B);
  activity('c_1', 'td2', { state: 'completed', kind: 'send', inputId: in2, binding: BIND_B });
  await sleep(20);
  assert.deepEqual(recentKeys(), [keyOf(BIND_B), keyOf(BIND_A)]);

  // A replayed pair for the older turn cannot move it ahead of the newer.
  activity('c_1', 'td1', { state: 'completed', kind: 'send', inputId: in1, binding: BIND_A });
  term('td1', BIND_A);
  await sleep(20);
  assert.deepEqual(recentKeys(), [keyOf(BIND_B), keyOf(BIND_A)]);
});
