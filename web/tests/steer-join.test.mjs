// #239: a steer part joins the user record it folded by the record's message
// id — the part's steerInput — never by request ids or position. The joined
// record draws once, at the part's position, with its whole provenance; a
// keyed part whose record is not loaded keeps a fallback bubble; a keyless
// part draws nothing. Live, the turn.steer frame's inputId names that same
// message id, so the replayed segment lands on the record row.
import './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
class FakeIntersectionObserver {
  static instances = [];
  constructor(call, options) {
    this.call = call;
    this.options = options;
    this.targets = new Set();
    FakeIntersectionObserver.instances.push(this);
  }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
  fire(target, isIntersecting) { this.call([{ target, isIntersecting }]); }
}
globalThis.IntersectionObserver = FakeIntersectionObserver;

const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
class FakeResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver = FakeResizeObserver;
globalThis.CSS = { highlights: undefined };

const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Transcript } = await import('../components/transcript.js');
const { historyItems, liveSegments } = await import('../lib/turn.js');

const tick = () => new Promise((res) => setTimeout(res, 10));
const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

beforeEach(() => {
  FakeIntersectionObserver.instances.length = 0;
  state.rooms = {};
  state.deleting = [];
});

// A room whose transcript is ready to draw: held messages, no live turn.
const roomWith = (id, messages, live = null) => {
  const r = chat.room(id);
  Object.assign(r, {
    messages,
    live,
    info: { runtime: 'agent' },
    infoStatus: 'ready',
    queue: [],
    hist: { status: 'ready', items: [], more: false },
  });
  return r;
};

const eventRecord = {
  id: 'm_ev', role: 'user', userType: 'event', steer: true,
  event: { source: 'board', title: 'Tickets you watch changed', severity: 'routine', key: 'tk_9' },
  content: 'Ticket #9 moved to review',
  // A recorded steer with no submitting request id carries its own id here —
  // deliberately equal, so a fixture that needs id != inputId says so itself.
  inputId: 'm_ev',
  createdAt: 1700000001000,
};
const assistantWithSteer = (steerPart, texts = ['checking the board', 'done']) => ({
  id: 'm_a', role: 'assistant', content: '',
  parts: [
    { kind: 'text', text: texts[0] },
    steerPart,
    ...(texts[1] ? [{ kind: 'text', text: texts[1] }] : []),
  ],
});

// --- historyItems: the join itself -------------------------------------

test('a keyed steer part joins its event record: one row at the part position, whole record', () => {
  const items = historyItems([
    { id: 'u0', role: 'user', content: 'start' },
    eventRecord,
    assistantWithSteer({ kind: 'steer', text: 'Ticket #9 moved to review', steerInput: 'm_ev' }),
  ]);
  assert.deepEqual(items.map((x) => x.id), ['u0', 'm_a:0', 'm_a:1', 'm_a:2']);
  const row = items[2];
  assert.equal(row.kind, 'event');
  assert.equal(row.msg, eventRecord, 'the row is the record itself — provenance, annotations, uploads and all');
  assert.equal(row.steer, true);
  assert.equal(row.event.source, 'board');
  assert.equal(items.filter((x) => x.msg?.id === 'm_ev').length, 1, 'the record draws once');
  assert.ok(!items.some((x) => x.id === 'm_ev'), 'its own history-position row is suppressed');
});

test('a keyed steer part joins a relay record by message id, not its request inputId', () => {
  const relay = {
    id: 'm_rl', role: 'user', userType: 'relay', steer: true,
    relay: { id: 'c_SENDER', label: 'bobcat', title: 'BE room' },
    content: 'please look at the flaky test',
    inputId: 'req-77', // the request/acceptance id — never the join key
  };
  const items = historyItems([
    relay,
    assistantWithSteer({ kind: 'steer', text: 'please look at the flaky test', steerInput: 'm_rl' }),
  ]);
  assert.deepEqual(items.map((x) => x.id), ['m_a:0', 'm_a:1', 'm_a:2']);
  const row = items[1];
  assert.equal(row.kind, 'user');
  assert.equal(row.msg, relay);
  assert.equal(row.userType, 'relay');
  assert.equal(row.relay.label, 'bobcat');
  assert.equal(row.steer, true);
  assert.equal(items.filter((x) => x.msg?.id === 'm_rl').length, 1);
});

test('a keyed steer part joins an ordinary steered record even when inputId differs', () => {
  const typed = {
    id: 'm_ty', role: 'user', steer: true,
    content: 'go left instead',
    inputId: 'in_abc', // acceptance id — deliberately not the message id
    annotations: [{ marker: 1, comment: 'catatan' }],
  };
  const items = historyItems([
    typed,
    assistantWithSteer({ kind: 'steer', text: 'go left instead', steerInput: 'm_ty' }),
  ]);
  assert.deepEqual(items.map((x) => x.id), ['m_a:0', 'm_a:1', 'm_a:2']);
  const row = items[1];
  assert.equal(row.kind, 'user');
  assert.equal(row.msg, typed);
  assert.equal(row.steer, true);
  assert.equal(row.msg.annotations.length, 1, 'the record keeps its annotations');
  assert.equal(items.filter((x) => x.msg?.id === 'm_ty').length, 1);
});

test('a keyless steer part draws no row; its record stays in its own history place', () => {
  const old = { id: 'm_old', role: 'user', steer: true, content: 'old steer words', inputId: 'in_old' };
  const items = historyItems([
    old,
    { id: 'm_a', role: 'assistant', content: '', parts: [
      { kind: 'text', text: 'reply' },
      { kind: 'steer', text: 'old steer words' }, // written before the key existed
    ] },
  ]);
  assert.deepEqual(items.map((x) => x.id), ['m_old', 'm_a:0']);
  assert.equal(items.filter((x) => x.kind === 'steer').length, 0, 'keyless part produced a row');
  assert.equal(items[0].msg, old);
  assert.equal(items[0].steer, true);
});

test('a keyed part whose record is not loaded keeps a fallback bubble of its own text and uploads', () => {
  const items = historyItems([
    assistantWithSteer({
      kind: 'steer', text: 'orphan words', steerInput: 'm_gone',
      attachments: [{ uri: 'file:///a.png', mediaType: 'image/png', modality: 'image', name: 'a.png' }],
    }),
  ]);
  assert.deepEqual(items.map((x) => x.id), ['m_a:0', 'm_a:1', 'm_a:2']);
  const row = items[1];
  assert.equal(row.kind, 'steer');
  assert.equal(row.text, 'orphan words');
  assert.deepEqual(row.attachments.map((a) => a.name), ['a.png']);
});

test('when the record arrives on an earlier page the fallback joins under the same item id', () => {
  const part = { kind: 'steer', text: 'Ticket #9 moved to review', steerInput: 'm_ev' };
  const later = historyItems([assistantWithSteer(part)]);
  assert.equal(later[1].kind, 'steer', 'record not loaded yet — the fallback stands');
  const earlier = historyItems([eventRecord, assistantWithSteer(part)]);
  assert.equal(earlier[1].id, later[1].id, 'same rendered item key across the prepend');
  assert.equal(earlier[1].kind, 'event', 'the fallback upgraded into the joined row');
  assert.equal(earlier[1].msg, eventRecord);
  assert.equal(earlier.filter((x) => x.msg?.id === 'm_ev').length, 1, 'no duplicate');
});

test('two parts naming the same record draw it once', () => {
  const items = historyItems([
    eventRecord,
    { id: 'm_a', role: 'assistant', content: '', parts: [
      { kind: 'steer', text: 'Ticket #9 moved to review', steerInput: 'm_ev' },
      { kind: 'steer', text: 'Ticket #9 moved to review', steerInput: 'm_ev' },
    ] },
  ]);
  assert.equal(items.filter((x) => x.msg?.id === 'm_ev').length, 1);
  assert.equal(items.filter((x) => x.kind === 'steer').length, 0);
});

test('liveSegments joins the replayed frame to the record row by message id', () => {
  const relay = {
    id: 'm_rl', role: 'user', userType: 'relay', steer: true,
    relay: { id: 'c_S', label: 'bob' }, content: 'relay words', inputId: 'req-9',
  };
  const items = historyItems([
    relay,
    assistantWithSteer({ kind: 'steer', text: 'relay words', steerInput: 'm_rl' }),
  ]);
  const live = { segments: [
    { id: 't:1', kind: 'text', text: 'before' },
    // The frame names the folded record's message id — m_rl, not the
    // request id req-9 the record carries as its own inputId.
    { id: 't:2', kind: 'steer', inputId: 'm_rl', text: 'relay words', final: true },
    { id: 't:3', kind: 'text', text: 'after' },
  ] };
  const segs = liveSegments(live, items);
  assert.deepEqual(segs.map((s) => s.id), ['t:1', 'm_a:1', 't:3'], 'the record row takes the live segment’s place');
  assert.equal(segs[1].kind, 'user');
  assert.equal(segs[1].msg, relay);
  // A steer frame naming no loaded record keeps its live bubble.
  const stray = liveSegments({ segments: [{ id: 't:9', kind: 'steer', inputId: 'in_none', text: 'x' }] }, items);
  assert.equal(stray[0].kind, 'steer');
  assert.equal(stray[0].id, 't:9');
});

// --- Transcript: what the owner actually sees ----------------------------

test('a persisted board steer event and its keyed part render one event card, mid-turn marked, at the part position', async () => {
  const r = roomWith('c_ev', [
    { id: 'u0', role: 'user', content: 'start' },
    eventRecord,
    assistantWithSteer({ kind: 'steer', text: 'Ticket #9 moved to review', steerInput: 'm_ev' }),
  ]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    const cards = host.querySelectorAll('[data-event-card]');
    assert.equal(cards.length, 1, 'exactly one event card — no plain steered duplicate');
    assert.match(cards[0].textContent, /arrived mid-turn/);
    assert.match(cards[0].textContent, /Tickets you watch changed/);
    assert.equal(host.querySelectorAll('[data-user-meta]').length, 0, 'no UserMessage bubble for the folded input');
    const keys = [...host.querySelectorAll('[data-row-key]')].map((el) => el.dataset.rowKey);
    assert.deepEqual(keys.filter((k) => k.startsWith('hist:')), ['hist:u0', 'hist:m_a:0', 'hist:m_a:1', 'hist:m_a:2'],
      'the joined row sits at the part’s position inside the assistant reply');
    assert.ok(!keys.includes('hist:m_ev'), 'the record’s own row is not drawn');
  } finally { unmount(host); }
});

test('a persisted relay steer and its keyed part render one row with its relay head', async () => {
  const relay = {
    id: 'm_rl', role: 'user', userType: 'relay', steer: true,
    relay: { id: 'c_SENDER', label: 'bobcat', title: 'BE room' },
    content: 'please look at the flaky test',
    inputId: 'req-77',
  };
  const r = roomWith('c_rl', [
    relay,
    assistantWithSteer({ kind: 'steer', text: 'please look at the flaky test', steerInput: 'm_rl' }),
  ]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    const heads = host.querySelectorAll('[data-relay-head]');
    assert.equal(heads.length, 1, 'one relay head — the record’s provenance, not a plain bubble');
    assert.match(heads[0].textContent, /@bobcat/);
    const metas = host.querySelectorAll('[data-user-meta]');
    assert.equal(metas.length, 1);
    assert.match(metas[0].textContent, /steered/);
    assert.equal(host.querySelectorAll('[data-event-card]').length, 0);
    const keys = [...host.querySelectorAll('[data-row-key]')].map((el) => el.dataset.rowKey);
    assert.ok(keys.includes('hist:m_a:1'), 'the joined row keeps the part’s item id');
    assert.ok(!keys.includes('hist:m_rl'));
  } finally { unmount(host); }
});

test('an ordinary typed steer joins once even when the record’s inputId differs from its id', async () => {
  const typed = {
    id: 'm_ty', role: 'user', steer: true,
    content: 'go left instead',
    inputId: 'in_abc',
  };
  const r = roomWith('c_ty', [
    typed,
    assistantWithSteer({ kind: 'steer', text: 'go left instead', steerInput: 'm_ty' }),
  ]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    const metas = host.querySelectorAll('[data-user-meta]');
    assert.equal(metas.length, 1, 'one steered bubble');
    assert.match(metas[0].textContent, /steered/);
    assert.equal(host.querySelectorAll('[data-relay-head]').length, 0);
    assert.equal(host.querySelectorAll('[data-event-card]').length, 0);
    assert.equal(host.textContent.split('go left instead').length - 1, 1, 'the words draw once');
  } finally { unmount(host); }
});

test('a keyless part is omitted and its user record remains in its own place', async () => {
  const old = { id: 'm_old', role: 'user', steer: true, content: 'old steer words', inputId: 'in_old' };
  const r = roomWith('c_old', [
    old,
    { id: 'm_a', role: 'assistant', content: '', parts: [
      { kind: 'text', text: 'reply' },
      { kind: 'steer', text: 'old steer words' },
    ] },
  ]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    const keys = [...host.querySelectorAll('[data-row-key]')].map((el) => el.dataset.rowKey);
    assert.deepEqual(keys.filter((k) => k.startsWith('hist:')), ['hist:m_old', 'hist:m_a:0'],
      'the record row and the reply text — nothing for the keyless part');
    assert.equal(host.textContent.split('old steer words').length - 1, 1, 'the record’s words draw once');
  } finally { unmount(host); }
});

test('a keyed part with no loaded record draws its fallback; the record’s arrival replaces it without duplication', async () => {
  const part = { kind: 'steer', text: 'orphan words', steerInput: 'm_late' };
  const assistant = assistantWithSteer(part);
  const r = roomWith('c_late', [assistant]);
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    let metas = host.querySelectorAll('[data-user-meta]');
    assert.equal(metas.length, 1, 'the fallback bubble stands in for the missing record');
    assert.match(metas[0].textContent, /steered/);
    assert.match(host.textContent, /orphan words/);

    // An earlier page lands carrying the record: same item id, joined row.
    const record = {
      id: 'm_late', role: 'user', userType: 'event', steer: true,
      event: { source: 'board', title: 'Board notice', severity: 'routine' },
      content: 'orphan words', inputId: 'm_late',
    };
    r.messages = [record, assistant];
    render(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`, host);
    await tick();
    const cards = host.querySelectorAll('[data-event-card]');
    assert.equal(cards.length, 1, 'the joined record draws as its event card');
    assert.match(cards[0].textContent, /arrived mid-turn/);
    assert.equal(host.querySelectorAll('[data-user-meta]').length, 0, 'the fallback bubble is gone — no duplicate');
    assert.equal(host.textContent.split('orphan words').length - 1, 1, 'the words still draw once');
    const keys = [...host.querySelectorAll('[data-row-key]')].map((el) => el.dataset.rowKey);
    assert.ok(keys.includes('hist:m_a:1'), 'the row kept the part’s item id across the join');
    assert.ok(!keys.includes('hist:m_late'));
  } finally { unmount(host); }
});

test('a replayed live steer frame lands on the joined record row — one card, in the live position', async () => {
  const r = roomWith('c_live', [
    eventRecord,
    { id: 'm_a', role: 'assistant', content: '', parts: [
      { kind: 'steer', text: 'Ticket #9 moved to review', steerInput: 'm_ev' },
    ] },
  ], {
    segments: [
      { id: 't:1', kind: 'text', text: 'checking the board' },
      { id: 't:2', kind: 'steer', inputId: 'm_ev', text: 'Ticket #9 moved to review', final: true },
      { id: 't:3', kind: 'text', text: 'done' },
    ],
    terminal: null,
  });
  const host = mount(html`<${Transcript} room=${r} scroller=${{ current: doc.createElement('div') }} />`);
  try {
    await tick();
    const cards = host.querySelectorAll('[data-event-card]');
    assert.equal(cards.length, 1, 'the record row wins the replay — drawn once');
    assert.match(cards[0].textContent, /arrived mid-turn/);
    const keys = [...host.querySelectorAll('[data-row-key]')].map((el) => el.dataset.rowKey);
    // The joined row rides the live segment's slot between the two texts;
    // its history-position row is suppressed.
    assert.deepEqual(keys.filter((k) => k.startsWith('live:')), ['live:t:1', 'live:m_a:0', 'live:t:3']);
    assert.ok(!keys.includes('hist:m_a:0'), 'no second copy in the history rows');
    assert.ok(!keys.includes('hist:m_ev'));
  } finally { unmount(host); }
});
