import { calls, mockApi, sleep, sockets } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');
const { FIELDS } = await import('../lib/settings-fields.js');
const { AUTO_CONTINUE_LIMIT } = await import('../lib/disclosures.js');

let ws;
const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const button = (root, text) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);
const interruptedRoom = (over = {}) => ({
  id: 'c_cut',
  messages: [{ id: 'u1', role: 'user', content: 'answer this' }],
  info: {
    runtime: 'harness', lifecycle: 'interrupted', autoContinue: 'inherit',
    interruption: { cause: 'restart', at: '2026-12-08T02:00:00Z' },
  },
  queue: [],
  hist: { items: [], more: false },
  ...over,
});

before(() => {
  mockApi({
    'GET /api/settings': { conversation: { auto_continue: false } },
    'PATCH /api/conversations': (call) => [200, { id: call.url.split('/').pop(), ...call.body }],
  });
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

test('each cause titles the card its own way', () => {
  const titles = { restart: 'Interrupted by a restart', transient: 'Interrupted by a network drop', 'no-answer': 'Interrupted — the model gave no answer', user: 'You stopped this turn', 'caller-gone': 'The turn was cut off' };
  for (const [cause, title] of Object.entries(titles)) {
    const r = chat.room('c_' + cause);
    Object.assign(r, interruptedRoom({ id: 'c_' + cause, info: { ...interruptedRoom().info, interruption: { cause, at: '2026-12-08T02:00:00Z' } } }));
    const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
    try {
      assert.match(host.textContent, new RegExp(title), cause);
    } finally { unmount(host); }
  }
});

test('the checkbox PATCHes the room autoContinue pick', async () => {
  const r = chat.room('c_cut');
  Object.assign(r, interruptedRoom());
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    const box = host.querySelector('[role="checkbox"]');
    assert.ok(box, 'provider room got no Auto continue checkbox');
    assert.equal(box.getAttribute('aria-checked'), 'false', 'inherit under a false global should read unchecked');
    box.click();
    await new Promise((res) => setTimeout(res, 0));
    const patch = calls.find((c) => c.method === 'PATCH' && c.url.includes('/api/conversations/'));
    assert.deepEqual(patch.body, { autoContinue: 'on' });
  } finally { unmount(host); }
});

test('Continue now sends turn.resume; Dismiss hides by interruption.at', () => {
  const r = chat.room('c_cut');
  Object.assign(r, interruptedRoom());
  const scroller = { current: doc.createElement('div') };
  const host = mount(html`<${Transcript} room=${r} scroller=${scroller} />`);
  try {
    button(host, 'Continue now').click();
    const resume = ws.sent.findLast((c) => c.type === 'turn.resume');
    assert.ok(resume, 'Continue now did not send turn.resume');
    assert.equal(resume.conversationId, 'c_cut');
    // The resume marks the room busy; clear it so the dismissal check
    // reads the card gate, not the busy gate.
    r.live = null; r.pendingOpen = false; r.settling = false;

    button(host, 'Dismiss').click();
    render(html`<${Transcript} room=${r} scroller=${scroller} />`, host);
    assert.equal(host.textContent.includes('Interrupted by a restart'), false, 'dismissed card redrew');

    r.info = { ...r.info, interruption: { ...r.info.interruption, at: '2026-12-08T03:00:00Z' } };
    render(html`<${Transcript} room=${r} scroller=${scroller} />`, host);
    assert.ok(host.textContent.includes('Interrupted by a restart'), 'a new interruption did not show again');
  } finally { unmount(host); }
});

test('an agent room gets no checkbox and no Continue now', () => {
  const r = chat.room('c_agent');
  Object.assign(r, interruptedRoom({
    id: 'c_agent',
    info: { runtime: 'agent', lifecycle: 'interrupted', autoContinue: 'inherit', interruption: { cause: 'restart', at: '2026-12-08T02:00:00Z' } },
  }));
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    assert.equal(host.querySelector('[role="checkbox"]'), null, 'agent room drew the checkbox');
    assert.equal(button(host, 'Continue now'), undefined, 'agent room drew Continue now');
    assert.ok(button(host, 'Dismiss'), 'agent room lost Dismiss');
  } finally { unmount(host); }
});

test('a restart, death, no-answer reply, or network cut with its try unspent states the shared limit', () => {
  for (const cause of ['restart', 'died', 'no-answer', 'transient']) {
    const r = chat.room('c_' + cause);
    Object.assign(r, interruptedRoom({
      id: 'c_' + cause,
      info: { ...interruptedRoom().info, interruption: { cause, at: '2026-12-08T02:00:00Z' } },
    }));
    const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
    try {
      assert.ok(host.textContent.includes(AUTO_CONTINUE_LIMIT), cause + ' did not state the limit');
      assert.match(host.textContent, /cancels a pending attempt/, cause);
    } finally { unmount(host); }
  }
});

test('a user or caller-gone stop says auto continue does not apply', () => {
  for (const cause of ['user', 'caller-gone']) {
    const r = chat.room('c_' + cause);
    Object.assign(r, interruptedRoom({
      id: 'c_' + cause,
      info: { ...interruptedRoom().info, interruption: { cause, at: '2026-12-08T02:00:00Z' } },
    }));
    const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
    try {
      assert.equal(host.textContent.includes(AUTO_CONTINUE_LIMIT), false, cause + ' showed the auto-continue limit');
      assert.match(host.textContent, /does not apply to this kind of stop/, cause);
    } finally { unmount(host); }
  }
});

test('a spent automatic try says so instead of the limit', () => {
  const r = chat.room('c_spent');
  Object.assign(r, interruptedRoom({
    id: 'c_spent',
    info: { ...interruptedRoom().info, interruption: { cause: 'restart', at: '2026-12-08T02:00:00Z', attempted: true } },
  }));
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    assert.equal(host.textContent.includes(AUTO_CONTINUE_LIMIT), false, 'spent try still showed the limit');
    assert.match(host.textContent, /automatic try was already used/);
    assert.match(host.textContent, /Continue now resumes it/);
  } finally { unmount(host); }
});

test('agent and studio rooms say why no automatic resume runs', () => {
  for (const runtime of ['agent', 'studio']) {
    const r = chat.room('c_' + runtime);
    Object.assign(r, interruptedRoom({
      id: 'c_' + runtime,
      info: { runtime, lifecycle: 'interrupted', autoContinue: 'inherit', interruption: { cause: 'restart', at: '2026-12-08T02:00:00Z' } },
    }));
    const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
    try {
      assert.match(host.textContent, /cannot resume this runtime's turn/, runtime);
      assert.match(host.textContent, /repeat its side effects/, runtime);
      assert.equal(host.querySelector('[role="checkbox"]'), null, runtime + ' drew the checkbox');
      assert.equal(button(host, 'Continue now'), undefined, runtime + ' drew Continue now');
    } finally { unmount(host); }
  }
});

test('continuing says the harness is on it', () => {
  const r = chat.room('c_cont');
  Object.assign(r, interruptedRoom({
    id: 'c_cont',
    info: { ...interruptedRoom().info, continuing: true },
  }));
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    assert.match(host.textContent, /Continuing automatically/);
  } finally { unmount(host); }
});

test('the interrupted divider carries the transcript row gap as its bottom margin', () => {
  const r = chat.room('c_gap');
  Object.assign(r, interruptedRoom({
    id: 'c_gap',
    messages: [
      { id: 'u1', role: 'user', content: 'answer this' },
      { id: 'm2', role: 'assistant', content: 'partial', finishReason: 'interrupted' },
    ],
  }));
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    const line = [...host.querySelectorAll('div.text-xs.text-faint')]
      .find((el) => el.textContent.trim() === '— interrupted');
    assert.ok(line, 'the interrupted divider did not render');
    // mb-4 is the same 1rem the transcript's gap-4 puts between sibling rows,
    // matching the compacted block after the copy footer pulls itself up.
    assert.ok(line.classList.contains('mb-4'), 'the interrupted divider has no bottom margin');
  } finally { unmount(host); }
});

test('the settings page carries the global auto-continue toggle', () => {
  const convo = FIELDS.find((g) => g.group === 'Turns');
  const leaf = convo.items.find((f) => f.key === 'conversation.auto_continue');
  assert.ok(leaf, 'conversation.auto_continue missing from settings');
  assert.equal(leaf.type, 'bool');
  assert.match(leaf.desc, /Off by default/);
  assert.ok(leaf.desc.includes(AUTO_CONTINUE_LIMIT), 'setting lost the shared limit sentence');
  assert.match(leaf.desc, /Each room can override it from its interruption card/);
  assert.equal(convo.items.some((f) => f.key === 'conversation.auto_continue_window'), false, 'the retired window setting still renders');
});

const settle = () => sleep(20);
const agentRoom = (id, interruption) => {
  state.agents.items = [{ id: 'codex', name: 'Codex' }];
  const r = chat.room(id);
  Object.assign(r, interruptedRoom({ id, info: { id, runtime: 'agent', agentId: 'codex', lifecycle: 'interrupted', interruption: { cause: 'died', at: '2027-01-02T02:00:00Z', ...interruption } } }));
  const view = html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`;
  const host = mount(view);
  return Object.assign(host, { redraw: async () => { await settle(); render(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`, host); } });
};
const looks = () => calls.filter((c) => c.url.endsWith('/catch-up')).map((c) => c.body);

test('an agent thread the server died under looks for missed work once', async () => {
  mockApi({
    'POST /api/conversations/c_missed/catch-up': { state: 'added', messages: 1, results: 1, agentId: 'codex', sessionId: 's1' },
    'GET /api/conversations/c_missed/messages': { messages: [{ id: 'u1', role: 'user', content: 'answer this' }, { id: 'a1', role: 'assistant', content: 'Fixed unseen.' }], effectiveStart: 0, total: 2 },
  });
  const host = agentRoom('c_missed');
  try {
    assert.match(host.textContent, /Checking what Codex did/);
    await host.redraw();
    assert.deepEqual(looks(), [{ again: false }]);
    assert.match(host.textContent, /Codex went on after that/);
    assert.match(host.textContent, /Fixed unseen\./, 'the added work is not shown');
    button(host, 'Check again').click();
    await settle();
    assert.deepEqual(looks(), [{ again: false }, { again: true }]);
  } finally { unmount(host); }
});

test('a cut that was looked into, or that ended the agent too, asks nothing', async () => {
  mockApi({});
  for (const [id, over, text] of [['c_known', { caughtUp: 'current' }, /nothing more/], ['c_plain', { cause: 'restart' }, /cannot resume/]]) {
    const host = agentRoom(id, over);
    try {
      await settle();
      assert.match(host.textContent, text);
      assert.deepEqual(looks(), []);
    } finally { unmount(host); }
  }
});

test('a history that does not line up opens as a thread of its own', async () => {
  mockApi({
    'POST /api/conversations/c_other/catch-up': { state: 'unmatched', messages: 0, results: 0, agentId: 'codex', sessionId: 's1' },
    'POST /api/agents/codex/sessions/import': { id: 'c_copy', title: 'x', messageCount: 2 },
  });
  const host = agentRoom('c_other', { caughtUp: 'unmatched' });
  try {
    button(host, 'Open it as a thread').click();
    await settle();
    assert.equal(location.hash, '#/c/c_copy');
  } finally { unmount(host); }
});

test('a failed look says so and can be repeated', async () => {
  mockApi({ 'POST /api/conversations/c_fail/catch-up': () => [502, { title: 'agent failed to start' }] });
  const host = agentRoom('c_fail');
  try {
    await host.redraw();
    assert.match(host.textContent, /could not be read/);
    assert.ok(button(host, 'Try again'));
  } finally { unmount(host); }
});
