// #460: the fusion lead's Critic row in the composer tray and its review
// dialog. latestReview reads the review calls the room already holds (live
// segments first, then stored messages, newest first); the row renders only
// in a fusion lead room and its dialog follows the review as it finishes.
import { mockApi, sleep, sockets } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
// Clip follows appended text through a ResizeObserver.
globalThis.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
// Components pull the Markdown renderer, which wants a DOM-aware sanitizer.
const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, emit } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Composer } = await import('../components/composer.js');
const { CriticConversation } = await import('../components/chat.js');
const { latestReview, reviewScan } = await import('../lib/turn.js');

let ws;

// ---- latestReview fixtures ----

const PLAN = JSON.stringify({ checkpoint: 'plan', message: 'Goal: greet a user by name. Plan: add greeting.py.' });
const RESULT = JSON.stringify({ checkpoint: 'result', message: 'Goal: greet a user. Result: greeting.py was written.' });
const answer = (o) => JSON.stringify({ checkpoint: 'plan', runtime: 'model fake/demo-critic · effort high', ...o });
const STARTED = Date.parse('2026-12-28T10:00:00Z');

// liveCall is one live tool segment of the running turn.
const liveCall = (over = {}) => ({
  id: 't_live:3', kind: 'tool', callId: 'call_1', name: 'critic', input: PLAN, output: '',
  status: 'requested', at: Date.now() - 5000, ...over,
});
// storedCall is one tool call a stored assistant message holds.
const storedCall = (over = {}) => ({
  id: 'call_1', name: 'critic', type: 'origin', input: PLAN, output: '', status: 'pending',
  calledAt: '2026-12-28T10:00:00Z', ...over,
});
const liveTurn = (segments, over = {}) => ({ turnId: 't_live', kind: 'send', startedAt: Date.now() - 4000, segments, ...over });
const assistant = (id, calls, over = {}) => ({ id, role: 'assistant', content: '', toolCalls: calls, finishReason: 'stop', ...over });

// ---- Tray fixtures ----

const FUSION = {
  id: 'fus_api', name: 'ApiPair',
  lead: { providerId: 'or', modelId: 'lead-m', effort: 'low' },
  sidekick: { providerId: 'or', modelId: 'side-m', effort: 'high' },
  critic: { providerId: 'or', modelId: 'critic-m', effort: 'high' },
};

function serveThread(id, { messages = [], info = {} } = {}, extra = {}) {
  mockApi({
    ...extra,
    [`GET /api/conversations/${id}/messages`]: [200, { messages, effectiveStart: 0, total: messages.length }],
    [`GET /api/conversations/${id}`]: { id, title: 'Thread', workspace: '', ...info },
  });
}

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const criticRow = (host) => host.querySelector('[data-tray-row="critic"]');
const summaryButton = (host) => criticRow(host)?.querySelector('button[aria-haspopup="dialog"]');
const dialog = (host) => host.querySelector('dialog[open]');
const foldBtn = (host) => host.querySelector('[data-tray-fold]');
// Two or more tray rows fold into the one fold line; open it to reach a row.
const expandTray = async (host) => {
  await until(() => foldBtn(host), 'no fold control');
  if (foldBtn(host).getAttribute('aria-expanded') === 'false') foldBtn(host).click();
  await until(() => foldBtn(host)?.getAttribute('aria-expanded') === 'true', 'the tray never expanded');
};
const trayRows = (host) => [...host.querySelectorAll('[data-tray-row]')].map((el) => el.getAttribute('data-tray-row'));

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
  state.steers = {};
  ws.sent.length = 0;
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [
      { id: 'lead-m', name: 'Lead Model', listed: true },
      { id: 'side-m', name: 'Side Model', listed: true },
      { id: 'critic-m', name: 'Demo Critic', listed: true },
    ] }],
    status: 'ready', error: null,
  };
  state.agents = { items: [], status: 'ready', error: null };
  state.fusions = { items: [FUSION], status: 'ready', error: null };
  state.route = { view: 'home', id: '' };
  chat.navigate('#/');
});

// ---- latestReview ----

test('latestReview: no review call answers null', () => {
  assert.equal(latestReview(null), null);
  assert.equal(latestReview({ messages: [], live: null }), null);
  const other = { messages: [assistant('a1', [{ id: 'c1', name: 'exec', input: '{"command":"ls"}', output: 'ok', status: 'completed' }])], live: null };
  assert.equal(latestReview(other), null, 'a room with no critic call has no review');
  const sideless = { messages: [], live: liveTurn([{ id: 't:1', kind: 'tool', callId: 'c1', name: 'sidekick', input: '{"message":"go"}', output: '', status: 'requested' }]) };
  assert.equal(latestReview(sideless), null, 'a sidekick call is not a review');
});

test('latestReview: a live running plan call is running with its start time', () => {
  const at = Date.now() - 7000;
  const room = { messages: [], live: liveTurn([liveCall({ at })]) };
  const r = latestReview(room);
  assert.ok(r, 'no review found');
  assert.equal(r.id, 't_live:3');
  assert.equal(r.state, 'running');
  assert.equal(r.startedAt, at);
  assert.equal(r.view.verb, 'Critic is reviewing the plan');
  assert.equal(r.view.checkpoint, 'plan');
  assert.equal(r.view.message, 'Goal: greet a user by name. Plan: add greeting.py.');
});

test('latestReview: live and stored completed reviews are completed', () => {
  const live = latestReview({ messages: [], live: liveTurn([liveCall({ status: 'success', output: answer({ status: 'completed', critique: 'No findings.' }) })]) });
  assert.equal(live.state, 'completed');
  assert.equal(live.view.critique, 'No findings.');
  assert.equal(live.view.verb, 'Critic reviewed the plan');

  const stored = latestReview({ messages: [assistant('a1', [storedCall({ status: 'completed', input: RESULT, output: answer({ checkpoint: 'result', status: 'completed', critique: 'Looks good.' }) })])], live: null });
  assert.ok(stored, 'no stored review found');
  assert.equal(stored.id, 'a1:call_1');
  assert.equal(stored.state, 'completed');
  assert.equal(stored.view.critique, 'Looks good.');
  assert.equal(stored.view.verb, 'Critic reviewed the result');
  assert.equal(stored.startedAt, STARTED);
});

test('latestReview: a stored call without a result is running while the turn runs and stopped after', () => {
  const messages = [assistant('a1', [storedCall({ status: 'pending', output: '' })])];
  const running = latestReview({ messages, live: liveTurn([]) });
  assert.equal(running.state, 'running', 'a call of the last stored assistant message belongs to the running turn');
  const ended = latestReview({ messages, live: null });
  assert.equal(ended.state, 'stopped', 'the turn that made it has ended');
  const terminal = latestReview({ messages, live: liveTurn([], { terminal: { type: 'turn.completed' } }) });
  assert.equal(terminal.state, 'stopped', 'a terminated live turn is over');
  // The same pending call in an older assistant message belongs to an ended turn.
  const older = { messages: [assistant('a0', [storedCall({ id: 'old', status: 'pending' })]), assistant('a1', [storedCall({ id: 'newer', name: 'exec', output: 'ok', status: 'completed' })])], live: liveTurn([]) };
  assert.equal(latestReview(older).state, 'stopped');
});

test('latestReview: a released wait is running with its live turn and stopped after it', () => {
  const released = answer({ status: 'running', released: 'wait_window' });
  const live = latestReview({ messages: [], live: liveTurn([liveCall({ status: 'success', output: released })]) });
  assert.equal(live.state, 'running');
  assert.equal(live.view.status, 'running');
  const stored = [assistant('a1', [storedCall({ status: 'completed', output: released })])];
  assert.equal(latestReview({ messages: stored, live: liveTurn([]) }).state, 'running');
  assert.equal(latestReview({ messages: stored, live: null }).state, 'stopped');
  assert.equal(latestReview({ messages: stored, live: liveTurn([], { terminal: { type: 'turn.completed' } }) }).state, 'stopped');
});

test('latestReview: a wait call takes its message, checkpoint, and start from the call that began the review', () => {
  const first = { id: 't_live:3', kind: 'tool', callId: 'call_1', name: 'critic', input: PLAN, output: answer({ status: 'running', released: 'wait_window' }), status: 'success', at: 1700000000000 };
  const wait = { id: 't_live:9', kind: 'tool', callId: 'call_2', name: 'critic', input: '{}', output: '', status: 'requested', at: 1700000060000 };
  const r = latestReview({ messages: [], live: liveTurn([first, wait]) });
  assert.equal(r.id, 't_live:9', 'the newest call is the review');
  assert.equal(r.state, 'running');
  assert.equal(r.view.message, 'Goal: greet a user by name. Plan: add greeting.py.', 'the wait took the first call\'s message');
  assert.equal(r.view.checkpoint, 'plan', 'the wait took the first call\'s checkpoint');
  assert.equal(r.view.verb, 'Critic is reviewing the plan');
  assert.equal(r.startedAt, 1700000000000, 'the clock runs from the call that began the review');

  // The same when the wait call completes the review.
  const done = { ...wait, status: 'success', output: answer({ status: 'completed', critique: 'No findings.' }) };
  const finished = latestReview({ messages: [], live: liveTurn([first, done]) });
  assert.equal(finished.state, 'completed');
  assert.equal(finished.view.critique, 'No findings.');
  assert.equal(finished.view.message, 'Goal: greet a user by name. Plan: add greeting.py.');
  assert.equal(finished.startedAt, 1700000000000);

  // A live wait continuing a review begun in a stored message reads the same.
  const storedFirst = assistant('a1', [storedCall({ id: 'c1', status: 'completed', output: answer({ status: 'running', released: 'wait_window' }) })]);
  const continued = latestReview({ messages: [storedFirst], live: liveTurn([{ ...wait, id: 't_live:1', input: JSON.stringify({ checkpoint: 'plan' }) }]) });
  assert.equal(continued.view.message, 'Goal: greet a user by name. Plan: add greeting.py.');
  assert.equal(continued.startedAt, STARTED);
});

test('latestReview: a failed result is failed, and a refused call is failed', () => {
  const failed = latestReview({ messages: [], live: liveTurn([liveCall({ status: 'success', output: answer({ status: 'failed', error: 'the provider is down' }) })]) });
  assert.equal(failed.state, 'failed');
  assert.equal(failed.view.note, 'the provider is down');
  assert.equal(failed.view.verb, 'Critic could not review the plan');

  const refused = latestReview({ messages: [assistant('a1', [storedCall({ status: 'failed', output: 'error: tool not permitted' })])], live: null });
  assert.equal(refused.state, 'failed');
  assert.equal(refused.view.status, 'refused');
  assert.equal(refused.view.note, 'error: tool not permitted');
});

test('latestReview: an owner stop reads stopped, live and stored', () => {
  const live = latestReview({ messages: [], live: liveTurn([liveCall({ status: 'failed', output: '' })], { terminal: { type: 'turn.failed', payload: { status: 408, code: 'interrupted' } } }) });
  assert.equal(live.state, 'stopped', 'the live turn the owner stopped ends its review as stopped');
  const stored = latestReview({ messages: [assistant('a1', [storedCall({ status: 'failed', output: 'interrupted by user' })], { finishReason: 'interrupted' })], live: null });
  assert.equal(stored.state, 'stopped');
  // Another failure on an interrupted turn is not the owner's stop.
  const other = latestReview({ messages: [assistant('a1', [storedCall({ status: 'failed', output: 'error: boom' })], { finishReason: 'interrupted' })], live: null });
  assert.equal(other.state, 'failed');
});

test('latestReview: two reviews answer the newest, in one message or across messages', () => {
  const messages = [
    assistant('a1', [storedCall({ id: 'c1', status: 'completed', output: answer({ status: 'completed', critique: 'first review' }) })]),
    assistant('a2', [storedCall({ id: 'c2', input: RESULT, status: 'completed', output: answer({ checkpoint: 'result', status: 'completed', critique: 'second review' }) })]),
  ];
  const r = latestReview({ messages, live: null });
  assert.equal(r.id, 'a2:c2');
  assert.equal(r.view.critique, 'second review');
  const inOne = latestReview({ messages: [assistant('a1', [
    storedCall({ id: 'c1', status: 'completed', output: answer({ status: 'completed', critique: 'first' }) }),
    storedCall({ id: 'c2', input: RESULT, status: 'completed', output: answer({ checkpoint: 'result', status: 'completed', critique: 'second' }) }),
  ])], live: null });
  assert.equal(inOne.id, 'a1:c2');
  assert.equal(inOne.view.critique, 'second');
  // A live review outranks every stored call.
  const live = latestReview({ messages, live: liveTurn([liveCall({ id: 't_live:1', input: RESULT, output: answer({ checkpoint: 'result', status: 'completed', critique: 'live review' }) })]) });
  assert.equal(live.id, 't_live:1');
  assert.equal(live.view.critique, 'live review');
});

test('latestReview: the agent tool name mcp__fusion__critic reads as a review', () => {
  const stored = latestReview({ messages: [assistant('a1', [storedCall({ name: 'mcp__fusion__critic', status: 'completed', output: answer({ status: 'completed', critique: 'No findings.' }) })])], live: null });
  assert.ok(stored, 'the agent critic call was not recognised');
  assert.equal(stored.state, 'completed');
  assert.equal(stored.view.critique, 'No findings.');
  const live = latestReview({ messages: [], live: liveTurn([liveCall({ name: 'mcp__fusion__critic' })]) });
  assert.equal(live.state, 'running');
  assert.equal(live.view.verb, 'Critic is reviewing the plan');
});

// ---- Tray ----

const peerInfo = { id: 'c_side', title: 'Side thread', lifecycle: 'idle' };

test('a lead room with a running review shows the sidekick row then the critic row', async () => {
  serveThread('c_lead_run', { info: { fusionId: 'fus_api', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': peerInfo,
    'GET /api/conversations/c_lead_run/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_lead_run');
  await sleep(40);
  const r = state.rooms.c_lead_run;
  r.live = liveTurn([liveCall({ at: Date.now() - 5000 })]);
  emit();
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    // Two rows fold into one line that names the running review; opening it
    // shows the sidekick row then the critic row.
    await until(() => foldBtn(host)?.textContent.includes('Critic reviewing'), 'the folded line never named the running review');
    await until(() => /Sidekick idle/.test(foldBtn(host).textContent), 'the sidekick state never landed');
    assert.equal(trayRows(host).length, 0, 'the folded tray mounted rows');
    assert.match(foldBtn(host).textContent, /^Sidekick idle · Critic reviewing$/, `folded line = ${foldBtn(host).textContent}`);
    await expandTray(host);
    await until(() => criticRow(host), 'no critic row');
    const rows = trayRows(host);
    assert.deepEqual(rows.slice(0, 2), ['sidekick', 'critic'], `rows = ${rows.join(',')}; the critic row follows the sidekick row`);
    const row = criticRow(host);
    assert.ok(row.textContent.includes('Critic'), 'the row does not name the critic');
    assert.ok(row.textContent.includes('Demo Critic'), 'the row does not show the critic model');
    assert.ok(row.textContent.includes('Reviewing the plan'), `the state word is missing: ${row.textContent}`);
    assert.match(row.textContent, /\d+:\d{2}/, 'the elapsed clock is missing while running');
    assert.ok(row.querySelector('svg.animate-spin'), 'the running row has no spinner');
    const open = row.querySelector('a');
    assert.equal(open?.textContent.trim(), 'Open');
    assert.equal(open.getAttribute('href'), '#/c/c_lead_run/critic');
    assert.equal(host.querySelector('[data-tray-row="sidekick"] a').getAttribute('href'), '#/c/c_side');
    assert.equal(summaryButton(host)?.textContent, 'Reviewing the plan');
    const stop = [...row.querySelectorAll('button')].find((b) => /Stop/i.test(b.textContent));
    assert.equal(stop, undefined, 'the critic row has no Stop control');
  } finally { render(null, host); host.remove(); }
});

test('an ordinary room and a sidekick room show no critic row even with a review in the messages', async () => {
  const messages = [
    { id: 'u1', role: 'user', userType: 'origin', content: 'Please add a greeting' },
    assistant('a1', [storedCall({ status: 'completed', output: answer({ status: 'completed', critique: 'No findings.' }) })]),
  ];
  serveThread('c_plain', { messages, info: {} }, { 'GET /api/conversations/c_plain/exec-sessions': { items: [] } });
  chat.navigate('#/c/c_plain');
  await sleep(40);
  const plain = state.rooms.c_plain;
  const host = mount(html`<${Composer} room=${plain} />`);
  try {
    await sleep(60);
    assert.equal(criticRow(host), null, 'an ordinary room grew a critic row');
  } finally { render(null, host); host.remove(); }

  serveThread('c_side_room', { messages, info: { sidekickOf: 'c_lead_x', sidekickFusionId: 'fus_api' } }, {
    'GET /api/conversations/c_lead_x': { id: 'c_lead_x', title: 'Lead', lifecycle: 'idle' },
    'GET /api/conversations/c_side_room/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_side_room');
  await sleep(40);
  const side = state.rooms.c_side_room;
  const host2 = mount(html`<${Composer} room=${side} />`);
  try {
    await sleep(60);
    assert.equal(criticRow(host2), null, 'a sidekick room grew a critic row');
  } finally { render(null, host2); host2.remove(); }
});

test('a lead room shows no critic row before the first review, then shows it when one starts', async () => {
  serveThread('c_lead_first', { info: { fusionId: 'fus_api', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': peerInfo,
    'GET /api/conversations/c_lead_first/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_lead_first');
  await sleep(40);
  const r = state.rooms.c_lead_first;
  r.messages = [{ id: 'u1', role: 'user', userType: 'origin', content: 'Hi' }, assistant('a0', [{ id: 'e1', name: 'exec', input: '{"command":"ls"}', output: 'ok', status: 'completed' }])];
  emit();
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await until(() => host.querySelector('[data-tray-row="sidekick"]'), 'the sidekick row never rendered');
    assert.equal(foldBtn(host), null, 'one row folded');
    assert.equal(criticRow(host), null, 'a critic row rendered before any review call');
    r.live = liveTurn([liveCall()]);
    emit();
    // The critic row makes two: the tray folds and its line names the review.
    await until(() => foldBtn(host)?.textContent.includes('Critic reviewing'), 'the folded line never named the started review');
    assert.equal(criticRow(host), null, 'a folded tray mounted the critic row');
    await expandTray(host);
    await until(() => criticRow(host), 'the critic row never appeared when the review started');
  } finally { render(null, host); host.remove(); }
});

test('The review status opens the summary with the findings, and a review that completes while open shows them', async () => {
  serveThread('c_lead_dialog', { info: { fusionId: 'fus_api', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': peerInfo,
    'GET /api/conversations/c_lead_dialog/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_lead_dialog');
  await sleep(40);
  const r = state.rooms.c_lead_dialog;
  r.live = liveTurn([liveCall()]);
  emit();
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await expandTray(host);
    await until(() => summaryButton(host), 'the Summary control never rendered');
    assert.equal(dialog(host), null, 'the dialog opened before Open was clicked');
    summaryButton(host).click();
    await until(() => dialog(host)?.textContent.includes('The critic is still working'), 'the running dialog never showed');
    assert.equal(dialog(host).querySelector('h2').textContent, 'Critic is reviewing the plan');
    assert.ok(dialog(host).textContent.includes('Sent to the critic'), 'the dialog does not show what the critic was sent');

    // The review completes while the dialog is open: the findings land there.
    r.live.segments[0].status = 'success';
    r.live.segments[0].output = answer({ status: 'completed', critique: '### [major] The empty name is not handled' });
    emit();
    await until(() => dialog(host)?.textContent.includes('The empty name is not handled'), 'the finished findings never reached the open dialog');
    assert.equal(dialog(host).querySelector('h2').textContent, 'Critic reviewed the plan');
    assert.ok(dialog(host).querySelector('h3'), 'the findings are not rendered as Markdown');
    assert.ok(!dialog(host).textContent.includes('"critique"'), 'raw JSON leaked into the dialog');

    // Native close keeps the element in place until the browser leaves the
    // top layer and restores focus to the status button.
    const summary = dialog(host);
    summary.querySelector('button[aria-label="Close"]').click();
    await until(() => !summary.open, 'the dialog never closed natively');
    assert.equal(host.querySelector('dialog'), summary);
    assert.equal(summary.querySelector('h2'), null, 'closed findings stayed mounted');
  } finally { render(null, host); host.remove(); }
});

// #460 follow-up: the dialog reads in the order it happened — what the
// critic was sent, then the review — like the transcript's card.
test('the summary dialog shows the sent message before the review', async () => {
  const messages = [
    { id: 'u1', role: 'user', userType: 'origin', content: 'Please add a greeting' },
    assistant('a1', [storedCall({ status: 'completed', output: answer({ status: 'completed', critique: '### [major] The empty name is not handled' }) })]),
  ];
  serveThread('c_lead_order', { messages, info: { fusionId: 'fus_api', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': peerInfo,
    'GET /api/conversations/c_lead_order/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_lead_order');
  await sleep(40);
  const r = state.rooms.c_lead_order;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await expandTray(host);
    await until(() => summaryButton(host), 'the Summary control never rendered');
    summaryButton(host).click();
    await until(() => dialog(host)?.textContent.includes('Sent to the critic'), 'the dialog never showed the sent message');
    const text = dialog(host).textContent;
    const sent = text.indexOf('Sent to the critic');
    const reviewHead = text.indexOf('Review · ');
    const message = text.indexOf('Goal: greet a user by name. Plan: add greeting.py.');
    const critique = text.indexOf('The empty name is not handled');
    assert.ok(reviewHead !== -1 && message !== -1 && critique !== -1, `dialog text = ${text}`);
    assert.ok(sent < reviewHead, '"Sent to the critic" must come before "Review · "');
    assert.ok(sent < message && message < critique, 'the sent message must come before the critique');
  } finally { render(null, host); host.remove(); }
});

test('two rows fold into one line, a third keeps it expanded, and an open dialog survives folding', async () => {
  serveThread('c_lead_fold', { info: { fusionId: 'fus_api', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': peerInfo,
    'GET /api/conversations/c_lead_fold/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_lead_fold');
  await sleep(40);
  const r = state.rooms.c_lead_fold;
  r.live = liveTurn([liveCall()]);
  emit();
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    // Two rows: one line and nothing else.
    await until(() => /Sidekick idle/.test(foldBtn(host)?.textContent ?? ''), 'the tray never folded with the peer state');
    assert.equal(trayRows(host).length, 0, 'the folded tray mounted rows');
    assert.equal(foldBtn(host).getAttribute('aria-expanded'), 'false');
    assert.match(foldBtn(host).textContent, /^Sidekick idle · Critic reviewing$/, `folded line = ${foldBtn(host).textContent}`);
    assert.ok(foldBtn(host).querySelector('svg.animate-spin'), 'the folded line does not spin while the critic runs');

    // One click opens: every row, the fold control at the bottom saying Show less.
    await expandTray(host);
    assert.deepEqual(trayRows(host), ['sidekick', 'critic'], 'the expanded tray did not show both rows');
    assert.equal(foldBtn(host).getAttribute('aria-expanded'), 'true');
    assert.match(foldBtn(host).textContent, /^Show less$/, `expanded fold line = ${foldBtn(host).textContent}`);
    assert.equal(foldBtn(host).parentNode, host.querySelector('[data-tray]'), 'the fold control is not the tray\'s own bottom row');

    summaryButton(host).click();
    await until(() => dialog(host), 'the dialog never opened');

    // A third row keeps the tray open, still naming what it holds.
    r.steers = [{ inputId: 'in_1', turnId: 't_live', text: 'one more thing', state: 'pending' }];
    emit();
    await until(() => trayRows(host).includes('steer'), 'a third row did not join the open tray');
    assert.equal(foldBtn(host).getAttribute('aria-expanded'), 'true', 'a new row collapsed the open tray');

    // The second click folds it again, in the same place; the dialog stays.
    foldBtn(host).click();
    await until(() => trayRows(host).length === 0, 'the tray never folded again');
    assert.match(foldBtn(host).textContent, /^Sidekick idle · Critic reviewing · 1 steered$/, `folded line = ${foldBtn(host).textContent}`);
    assert.ok(dialog(host), 'folding the tray closed the open dialog');
    assert.equal(dialog(host).querySelector('h2').textContent, 'Critic is reviewing the plan');

    // The review completes while folded: the line says so, muted.
    r.live.segments[0].status = 'success';
    r.live.segments[0].output = answer({ status: 'completed', critique: 'No findings.' });
    emit();
    await until(() => /Critic reviewed/.test(foldBtn(host).textContent), 'the folded line kept critic reviewing after it finished');
    assert.match(foldBtn(host).textContent, /^Sidekick idle · Critic reviewed · 1 steered$/, `folded line = ${foldBtn(host).textContent}`);
    assert.ok(!foldBtn(host).querySelector('svg.animate-spin'), 'a finished review still spins');
  } finally { render(null, host); host.remove(); }
});

test('a stopped review shows the stopped word and the stopped dialog text', async () => {
  serveThread('c_lead_stop', { info: { fusionId: 'fus_api', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': peerInfo,
    'GET /api/conversations/c_lead_stop/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_lead_stop');
  await sleep(40);
  const r = state.rooms.c_lead_stop;
  r.live = liveTurn([liveCall({ status: 'failed', output: '' })], { terminal: { type: 'turn.failed', payload: { status: 408, code: 'interrupted' } } });
  emit();
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await until(() => /Sidekick idle/.test(foldBtn(host)?.textContent ?? '') && foldBtn(host).textContent.includes('Critic stopped'), 'the folded line never named the stopped review');
    assert.equal(dialog(host), null, 'a dialog opened by itself');
    await expandTray(host);
    await until(() => criticRow(host), 'the critic row never rendered');
    const row = criticRow(host);
    const wordEl = [...row.children].find((el) => el.textContent === 'Stopped');
    assert.ok(wordEl, `the stopped word is missing: ${row.textContent}`);
    assert.ok(wordEl.classList.contains('text-warn'), 'the stopped word is not in the warn tone');
    assert.equal(row.querySelector('svg.animate-spin'), null, 'a stopped review still spins');
    summaryButton(host).click();
    await until(() => dialog(host), 'the dialog never opened');
    assert.equal(dialog(host).querySelector('h2').textContent, 'Critic: the plan');
    assert.equal(dialog(host).querySelector('p')?.textContent, 'The review stopped when the turn ended.');
    assert.ok(!dialog(host).textContent.includes('Sent to the critic'), 'a stopped review without a critique showed the card body');
  } finally { render(null, host); host.remove(); }
});

test('an ordinary room with 5,000 stored messages never runs the scan', async () => {
  const messages = Array.from({ length: 5000 }, (_, i) => assistant(`a${i}`, [storedCall({
    id: `c${i}`, name: i % 5 === 0 ? 'critic' : 'exec', input: i % 5 === 0 ? RESULT : '{"command":"ls"}',
    output: i % 5 === 0 ? answer({ status: 'completed', critique: 'old review' }) : 'ok', status: 'completed',
  })]));
  serveThread('c_huge', { messages, info: {} }, { 'GET /api/conversations/c_huge/exec-sessions': { items: [] } });
  chat.navigate('#/c/c_huge');
  await sleep(40);
  const r = state.rooms.c_huge;
  assert.equal(r.messages.length, 5000, 'the room did not hold its 5,000 messages');
  const scansBefore = reviewScan.calls;
  const stepsBefore = reviewScan.steps;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await sleep(80);
    emit();
    await sleep(40);
    assert.equal(reviewScan.calls, scansBefore, 'an ordinary room ran the review scan');
    assert.equal(reviewScan.steps, stepsBefore, 'an ordinary room scanned stored calls');
    assert.equal(criticRow(host), null, 'an ordinary room grew a critic row');
  } finally { render(null, host); host.remove(); }
});

test('the critic label is left out when the fusion has no critic now, and the row still shows the review', async () => {
  state.fusions = { items: [{ ...FUSION, critic: null }], status: 'ready', error: null };
  const messages = [assistant('a1', [storedCall({ status: 'completed', output: answer({ status: 'completed', critique: 'No findings.' }) })])];
  serveThread('c_lead_nocritic', { messages, info: { fusionId: 'fus_api', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': peerInfo,
    'GET /api/conversations/c_lead_nocritic/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_lead_nocritic');
  await sleep(40);
  const r = state.rooms.c_lead_nocritic;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await until(() => /Sidekick idle/.test(foldBtn(host)?.textContent ?? ''), 'the tray never folded with the peer state');
    assert.match(foldBtn(host).textContent, /^Sidekick idle · Critic reviewed$/, 'the folded line is missing the review');
    await expandTray(host);
    await until(() => criticRow(host), 'the critic row never rendered');
    const row = criticRow(host);
    assert.ok(row.textContent.includes('Reviewed the plan'), 'the review state is missing');
    assert.ok(!row.textContent.includes('Demo Critic') && !row.textContent.includes('critic-m'), `the removed critic is still named: ${row.textContent}`);
    assert.equal(row.querySelector('span.font-mono'), null, 'the critic model label rendered without a critic');
  } finally { render(null, host); host.remove(); }
});

test('a room change closes the user\'s review dialog, and returning to the room keeps it closed', async () => {
  serveThread('c_lead_a', { info: { fusionId: 'fus_api' } }, { 'GET /api/conversations/c_lead_a/exec-sessions': { items: [] } });
  chat.navigate('#/c/c_lead_a');
  await sleep(40);
  const a = state.rooms.c_lead_a;
  a.live = liveTurn([liveCall()]);
  emit();
  const host = mount(html`<${Composer} room=${a} />`);
  try {
    await until(() => summaryButton(host), 'the Summary control never rendered');
    summaryButton(host).click();
    await until(() => dialog(host), 'the dialog never opened');

    // Another room takes the composer's place; back in the first, the dialog
    // did not reopen on its own.
    const b = chat.room('c_lead_b');
    b.info = { id: 'c_lead_b' };
    render(html`<${Composer} room=${b} />`, host);
    await sleep(40);
    assert.equal(dialog(host), null, 'the dialog stayed open over another room');
    render(html`<${Composer} room=${a} />`, host);
    await sleep(40);
    assert.equal(dialog(host), null, 'returning to the room reopened the dialog');
    assert.ok(criticRow(host), 'the critic row is gone after returning');
  } finally { render(null, host); host.remove(); }
});


test('the Critic route follows the lead’s review without exposing a composer', async () => {
  const id = 'c_review_route';
  serveThread(id, { info: { fusionId: 'fus_api' } });
  chat.navigate('#/c/' + id + '/critic');
  await until(() => state.rooms[id]?.hist.status === 'ready', 'the review route did not load its lead');
  assert.deepEqual(state.route, { view: 'chat', id, critic: true });
  const r = state.rooms[id];
  r.draft = 'Keep my draft';
  r.live = liveTurn([liveCall()]);
  const host = mount(html`<${CriticConversation} id=${id} />`);
  try {
    await until(() => host.textContent.includes('The critic is still working'), 'the conversation does not show the live review');
    assert.match(host.textContent, /Plan: add greeting.py/);
    assert.equal(host.querySelector('textarea'), null);
    assert.equal(host.querySelector('a').getAttribute('href'), '#/c/' + id);
    const header = host.querySelector('header');
    r.live.segments[0].status = 'success';
    r.live.segments[0].output = answer({ status: 'completed', critique: 'No findings.' });
    emit();
    await until(() => host.textContent.includes('No findings.'), 'the reply did not update in the conversation');
    assert.equal(host.querySelector('header'), header);
    assert.equal(r.draft, 'Keep my draft');
    chat.navigate('#/c/' + id);
    await until(() => state.route.critic === undefined, 'the lead link did not leave the Critic route');
    assert.equal(state.rooms[id], r);
  } finally { render(null, host); host.remove(); }
});
