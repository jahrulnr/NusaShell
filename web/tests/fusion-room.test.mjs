// Ticket #25: a fusion sidekick's composer tray carries the way back to its
// lead, the mirror of the lead's sidekick row. These tests hold the shared
// state helper, the lead peer loader, and the rendered tray row.
import { mockApi, sleep, sockets } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
// Components pull the Markdown renderer, which wants a DOM-aware sanitizer.
const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Composer } = await import('../components/composer.js');

let ws;

// serveThread answers the reads a thread view makes for id.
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

test('fusionPeerState maps the peer record to the row word', () => {
  assert.equal(chat.fusionPeerState(null).word, '');
  assert.deepEqual(chat.fusionPeerState({ turnActive: true, waiting: 2 }), { word: 'Working', tone: 'accent', busy: true });
  assert.deepEqual(chat.fusionPeerState({ activeTurnId: 't1' }), { word: 'Working', tone: 'accent', busy: true });
  assert.deepEqual(chat.fusionPeerState({ lifecycle: 'approval', turnActive: true }), { word: 'Waiting on you', tone: 'warn' });
  assert.equal(chat.fusionPeerState({ waiting: 2, lifecycle: 'interrupted' }).word, '2 waiting');
  assert.equal(chat.fusionPeerState({ lifecycle: 'interrupted' }).word, 'Stopped');
  assert.equal(chat.fusionPeerState({ lifecycle: 'idle' }).word, 'Idle');
});

test('a sidekick room reads its lead record and reads it again when the lead moves', async () => {
  let leadReads = 0;
  let busy = false;
  serveThread('c_side', { info: { sidekickOf: 'c_lead' } }, {
    'GET /api/conversations/c_lead': () => { leadReads++; return { id: 'c_lead', title: 'Lead', label: 'leadfox', turnActive: busy }; },
  });
  chat.navigate('#/c/c_side');
  await sleep(40);
  const r = state.rooms.c_side;
  await chat.loadLead(r);
  assert.equal(r.lead.id, 'c_lead');
  assert.equal(chat.fusionPeerState(r.lead).word, 'Idle');
  const before = leadReads;
  busy = true;
  ws.serve({ type: 'conversation.activity', conversationId: 'c_lead', turnId: 't1', payload: { state: 'opened', kind: 'send' } });
  await sleep(30);
  assert.equal(leadReads, before + 1, 'the lead moving reads its record once');
  assert.equal(chat.fusionPeerState(r.lead).word, 'Working');
});

test('a lead answer for an id the sidekick no longer names is dropped', async () => {
  let release;
  serveThread('c_side2', { info: { sidekickOf: 'c_oldlead' } }, {
    'GET /api/conversations/c_oldlead': () => new Promise((res) => { release = () => res({ id: 'c_oldlead' }); }),
  });
  chat.navigate('#/c/c_side2');
  await sleep(40);
  const r = state.rooms.c_side2;
  const read = chat.loadLead(r);
  await sleep(10);
  r.info.sidekickOf = 'c_newlead';
  release();
  await read;
  assert.notEqual(r.lead?.id, 'c_oldlead');
});

test('a sidekick room tray rows back to its lead', async () => {
  serveThread('c_side3', { info: { sidekickOf: 'c_lead3' } }, {
    'GET /api/conversations/c_lead3': { id: 'c_lead3', title: 'Lead Thread', label: 'leadfox', turnActive: true },
  });
  chat.navigate('#/c/c_side3');
  await sleep(40);
  const r = state.rooms.c_side3;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await sleep(60);
    const row = host.querySelector('[data-tray-row="lead"]');
    assert.ok(row, 'the sidekick room has no lead row in the tray');
    assert.ok(row.textContent.includes('Lead'), 'the row does not name the lead');
    assert.ok(row.textContent.includes('@leadfox'), 'the row does not show the lead label');
    assert.ok(row.textContent.includes('Working'), 'the row does not show the lead state');
    assert.equal(row.querySelector('a')?.getAttribute('href'), '#/c/c_lead3');
  } finally { render(null, host); host.remove(); }
});

test('the lead row falls back to the lead title, keeps state after a failed read, and an ordinary room has no fusion row', async () => {
  mockApi({});
  const side = chat.room('c_side4');
  side.info = { id: 'c_side4', sidekickOf: 'c_lead4' };
  side.lead = { id: 'c_lead4', title: 'Lead Title', lifecycle: 'idle' };
  // The roster read would 404 and draw its failure row beside the lead row.
  side.execSessions = { status: 'ready', items: [], error: '', stopping: {}, stopErrors: {} };
  const host = mount(html`<${Composer} room=${side} />`);
  try {
    await sleep(60);
    // The lead read fails (no route), so the row keeps the state it was given.
    const row = host.querySelector('[data-tray-row="lead"]');
    assert.ok(row, 'the sidekick room has no lead row in the tray');
    assert.ok(row.textContent.includes('Lead Title'), 'the row does not fall back to the lead title');
    assert.ok(!row.textContent.includes('@'), 'the row shows a label the lead does not have');
    assert.ok(row.textContent.includes('Idle'), 'the row does not show the lead state');
    assert.equal(row.querySelector('a')?.getAttribute('href'), '#/c/c_lead4');

    const plain = chat.room('c_plain');
    plain.info = { id: 'c_plain' };
    plain.execSessions = { status: 'ready', items: [], error: '', stopping: {}, stopErrors: {} };
    const host2 = mount(html`<${Composer} room=${plain} />`);
    try {
      await sleep(20);
      assert.equal(host2.querySelector('[data-tray-row="lead"]'), null, 'an ordinary room grew a lead row');
      assert.equal(host2.querySelector('[data-tray-row="sidekick"]'), null, 'an ordinary room grew a sidekick row');
    } finally { render(null, host2); host2.remove(); }
  } finally { render(null, host); host.remove(); }
});
