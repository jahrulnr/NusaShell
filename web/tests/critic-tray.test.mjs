// #529: the fusion lead's Critic row is the same peer row as the
// sidekick's — the critic room's own record says what it is doing, the
// row appears once the lead's info names the room, and the owner's Stop
// goes through the sides route with the critic's own copy. The strip and
// the pickers read the same SIDES table, so a table test pins both rows
// to one behavior.
import { mockApi, sleep, sockets, calls } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
// Components pull the Markdown renderer, which wants a DOM-aware sanitizer.
const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, emit } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { Composer } = await import('../components/composer.js');
const { SIDES } = await import('../lib/fusions.js');

let ws;

const FUSION = {
  id: 'fus_api', name: 'ApiPair',
  lead: { providerId: 'or', modelId: 'lead-m', effort: 'low' },
  sidekick: { providerId: 'or', modelId: 'side-m', effort: 'high' },
  critic: { providerId: 'or', modelId: 'critic-m', effort: 'high' },
};
const FUSION_NO_CRITIC = { ...FUSION, id: 'fus_plain', critic: null };

const iso = (msAgo) => new Date(Date.now() - msAgo).toISOString();

// serveThread answers the reads a thread view makes for id; peers is the
// room-record map the side rows read through GET /api/conversations/<id>.
function serveThread(id, { messages = [], info = {} } = {}, extra = {}) {
  mockApi({
    [`GET /api/conversations/${id}/messages`]: [200, { messages, effectiveStart: 0, total: messages.length }],
    [`GET /api/conversations/${id}`]: { id, title: 'Thread', workspace: '', ...info },
    ...extra,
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

const row = (host, kind) => host.querySelector(`[data-tray-row="${kind}"]`);
const foldBtn = (host) => host.querySelector('[data-tray-fold]');
const trayRows = (host) => [...host.querySelectorAll('[data-tray-row]')].map((el) => el.getAttribute('data-tray-row'));
// Two or more tray rows fold into the one fold line; open it to reach a row.
const expandTray = async (host) => {
  await until(() => foldBtn(host), 'no fold control');
  if (foldBtn(host).getAttribute('aria-expanded') === 'false') foldBtn(host).click();
  await until(() => foldBtn(host)?.getAttribute('aria-expanded') === 'true', 'the tray never expanded');
};
const getCount = (path) => calls.filter((c) => c.method === 'GET' && c.url === path).length;
const postCount = (path) => calls.filter((c) => c.method === 'POST' && c.url === path).length;
const answer = (yes) => { const q = state.confirm; state.confirm = null; q?.resolve(yes); };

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
  state.fusions = { items: [FUSION, FUSION_NO_CRITIC], status: 'ready', error: null };
  state.route = { view: 'home', id: '' };
  chat.navigate('#/');
});

// ---- the peer rows ----

test('a lead room with both sides shows the sidekick row then the critic row', async () => {
  serveThread('c_lead_both', { info: { fusionId: 'fus_api', sidekickId: 'c_side', criticId: 'c_crit' } }, {
    'GET /api/conversations/c_side': { id: 'c_side', title: 'Side thread', lifecycle: 'idle' },
    'GET /api/conversations/c_crit': { id: 'c_crit', title: 'Critic thread', lifecycle: 'idle' },
    'GET /api/conversations/c_lead_both/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_lead_both');
  await sleep(40);
  const r = state.rooms.c_lead_both;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    // Two rows fold into one line naming both peers; opening it shows the
    // sidekick row then the critic row.
    await until(() => /Sidekick idle · Critic idle/.test(foldBtn(host)?.textContent || ''),
      `the folded line never named both peers: ${foldBtn(host)?.textContent}`);
    assert.equal(trayRows(host).length, 0, 'the folded tray mounted rows');
    await expandTray(host);
    await until(() => row(host, 'critic'), 'no critic row');
    const rows = trayRows(host);
    assert.deepEqual(rows.slice(0, 2), ['sidekick', 'critic'], `rows = ${rows.join(',')}; the critic row follows the sidekick row`);
    const critic = row(host, 'critic');
    assert.ok(critic.textContent.includes('Critic'), 'the row does not name the critic');
    assert.ok(critic.textContent.includes('Idle'), `the state word is missing: ${critic.textContent}`);
    const open = [...critic.querySelectorAll('a')].find((a) => a.textContent.trim() === 'Open');
    assert.equal(open?.getAttribute('href'), '#/c/c_crit');
    assert.equal(open?.getAttribute('title'), "Open the critic's thread");
    assert.equal(row(host, 'sidekick').querySelector('a')?.getAttribute('href'), '#/c/c_side');
  } finally { render(null, host); host.remove(); }
});

test('the critic row states, clock, and Stop follow its room record', async () => {
  let peer = { id: 'c_crit', title: 'Critic thread', lifecycle: 'idle', turnActive: true, activeTurnId: 't_rev', activeTurnStartedAt: iso(65_000) };
  const stops = [];
  serveThread('c_lead_stop', { info: { fusionId: 'fus_api', sidekickId: 'c_side', criticId: 'c_crit' } }, {
    'GET /api/conversations/c_side': { id: 'c_side', title: 'Side thread', lifecycle: 'idle' },
    'GET /api/conversations/c_crit': () => peer,
    'GET /api/conversations/c_lead_stop/exec-sessions': { items: [] },
    'POST /api/conversations/c_lead_stop/sides/c_crit/stop': () => { stops.push(1); return [204]; },
  });
  chat.navigate('#/c/c_lead_stop');
  await sleep(40);
  const r = state.rooms.c_lead_stop;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await expandTray(host);
    await until(() => row(host, 'critic')?.textContent.includes('Working'), 'the working state never rendered');
    const working = row(host, 'critic');
    assert.match(working.textContent, /\d+:\d{2}/, 'the elapsed clock is missing while the review runs');
    assert.ok(working.querySelector('svg.animate-spin'), 'the working row has no spinner');
    const stop = working.querySelector('button[aria-label="Stop critic"]');
    assert.ok(stop, 'no Stop while the critic works');

    // One click asks first, with the critic's own copy; a no answer sends
    // nothing, a yes posts the sides route for exactly this room.
    stop.click();
    await until(() => state.confirm?.title === 'Stop the critic?', 'the stop question never asked');
    assert.equal(state.confirm.body, 'This review ends here and the lead goes on without it.');
    assert.equal(stops.length, 0, 'the click stopped the critic without asking');
    answer(false);
    await sleep(20);
    assert.equal(stops.length, 0, 'a no answer stopped the critic');
    row(host, 'critic').querySelector('button[aria-label="Stop critic"]').click();
    await until(() => state.confirm?.title === 'Stop the critic?', 'the second question never asked');
    answer(true);
    await until(() => stops.length === 1, 'the confirmed stop never ran');
    assert.equal(postCount('/api/conversations/c_lead_stop/sides/c_crit/stop'), 1, 'the stop did not address room and critic room');

    // Waiting on the owner keeps Stop and the clock; idle drops both.
    peer = { id: 'c_crit', title: 'Critic thread', lifecycle: 'approval', activeTurnId: 't_rev', activeTurnStartedAt: iso(65_000) };
    await chat.loadSide(r, 'critic');
    await until(() => row(host, 'critic')?.textContent.includes('Waiting on you'), 'the waiting state never rendered');
    assert.ok(row(host, 'critic').querySelector('button[aria-label="Stop critic"]'), 'Stop vanished while the critic waits');
    peer = { id: 'c_crit', title: 'Critic thread', lifecycle: 'idle' };
    await chat.loadSide(r, 'critic');
    await until(() => row(host, 'critic')?.textContent.includes('Idle'), 'the idle state never rendered');
    assert.equal(row(host, 'critic').querySelector('button[aria-label="Stop critic"]'), null, 'Stop showed on an idle critic');
    assert.equal(row(host, 'critic').textContent.match(/\d+:\d{2}/), null, 'the clock stayed on an idle critic');
  } finally { render(null, host); host.remove(); state.confirm?.resolve(false); state.confirm = null; }
});

test('a refused critic stop toasts the server reason and keeps the row', async () => {
  const peer = { id: 'c_crit', title: 'Critic thread', lifecycle: 'idle', turnActive: true, activeTurnId: 't_rev', activeTurnStartedAt: iso(10_000) };
  serveThread('c_lead_refuse', { info: { fusionId: 'fus_api', sidekickId: 'c_side', criticId: 'c_crit' } }, {
    'GET /api/conversations/c_side': { id: 'c_side', title: 'Side thread', lifecycle: 'idle' },
    'GET /api/conversations/c_crit': peer,
    'GET /api/conversations/c_lead_refuse/exec-sessions': { items: [] },
    'POST /api/conversations/c_lead_refuse/sides/c_crit/stop': [409, { code: 'conflict', detail: 'the review already ended' }],
  });
  chat.navigate('#/c/c_lead_refuse');
  await sleep(40);
  const r = state.rooms.c_lead_refuse;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await expandTray(host);
    await until(() => row(host, 'critic')?.textContent.includes('Working'), 'the working state never rendered');
    row(host, 'critic').querySelector('button[aria-label="Stop critic"]').click();
    await until(() => state.confirm?.title === 'Stop the critic?', 'the stop question never asked');
    answer(true);
    await until(() => state.toasts.some((t) => /Could not stop the critic/.test(t.message || '')), 'the refusal never toasted');
    assert.ok(state.toasts.at(-1).message.includes('the review already ended'), `toast = ${state.toasts.at(-1).message}`);
    assert.ok(row(host, 'critic'), 'a refused stop dropped the critic row');
  } finally { render(null, host); host.remove(); state.confirm?.resolve(false); state.confirm = null; }
});

test('no critic row before the lead names a critic room, and none for other rooms', async () => {
  serveThread('c_lead_first', { info: { fusionId: 'fus_api', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': { id: 'c_side', title: 'Side thread', lifecycle: 'idle' },
    'GET /api/conversations/c_crit': { id: 'c_crit', title: 'Critic thread', lifecycle: 'idle' },
    'GET /api/conversations/c_lead_first/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_lead_first');
  await sleep(40);
  const r = state.rooms.c_lead_first;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await until(() => row(host, 'sidekick'), 'the sidekick row never rendered');
    assert.equal(row(host, 'critic'), null, 'a critic row rendered before the lead named a critic room');
    assert.equal(getCount('/api/conversations/c_crit'), 0, 'the tray read a critic room the lead never named');

    // The critic room appears on the record: the row follows it — and two
    // rows fold, so the line has to open before the row mounts.
    r.info.criticId = 'c_crit';
    emit();
    await until(() => foldBtn(host)?.textContent.includes('Critic'), 'the folded line never named the critic');
    await expandTray(host);
    await until(() => row(host, 'critic'), 'the critic row never appeared once named');
    await until(() => getCount('/api/conversations/c_crit') >= 1, 'the named critic room was never read');
  } finally { render(null, host); host.remove(); }
});

test('an ordinary room and a side room show no critic row', async () => {
  serveThread('c_plain2', { info: {} }, { 'GET /api/conversations/c_plain2/exec-sessions': { items: [] } });
  chat.navigate('#/c/c_plain2');
  await sleep(40);
  const plain = state.rooms.c_plain2;
  const host = mount(html`<${Composer} room=${plain} />`);
  try {
    await sleep(60);
    assert.equal(row(host, 'critic'), null, 'an ordinary room grew a critic row');
    assert.equal(row(host, 'sidekick'), null, 'an ordinary room grew a sidekick row');
  } finally { render(null, host); host.remove(); }

  serveThread('c_side_room2', { info: { sidekickOf: 'c_lead_x', sideFusionId: 'fus_api' } }, {
    'GET /api/conversations/c_lead_x': { id: 'c_lead_x', title: 'Lead', lifecycle: 'idle' },
    'GET /api/conversations/c_side_room2/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_side_room2');
  await sleep(40);
  const side = state.rooms.c_side_room2;
  const host2 = mount(html`<${Composer} room=${side} />`);
  try {
    await until(() => row(host2, 'lead'), 'the side room never showed its lead row');
    assert.equal(row(host2, 'critic'), null, 'a sidekick room grew a critic row');
  } finally { render(null, host2); host2.remove(); }
});

test('an activity notice for the critic room refreshes its row', async () => {
  let peer = { id: 'c_crit', title: 'Critic thread', lifecycle: 'idle' };
  let reads = 0;
  serveThread('c_lead_act', { info: { fusionId: 'fus_api', sidekickId: 'c_side', criticId: 'c_crit' } }, {
    'GET /api/conversations/c_side': { id: 'c_side', title: 'Side thread', lifecycle: 'idle' },
    'GET /api/conversations/c_crit': () => { reads++; return peer; },
    'GET /api/conversations/c_lead_act/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_lead_act');
  await sleep(40);
  const r = state.rooms.c_lead_act;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await expandTray(host);
    await until(() => reads >= 1 && row(host, 'critic'), 'the critic room was never read');
    const before = reads;
    peer = { id: 'c_crit', title: 'Critic thread', lifecycle: 'idle', turnActive: true, activeTurnId: 't_rev', activeTurnStartedAt: iso(5_000) };
    ws.serve({ type: 'conversation.activity', conversationId: 'c_crit', turnId: 't_rev', payload: { state: 'message' } });
    await until(() => reads > before, 'the critic activity never re-read its room');
    await until(() => row(host, 'critic')?.textContent.includes('Working'), 'the row never followed the new state');
  } finally { render(null, host); host.remove(); }
});

test('a lead re-reads its own record for a missing side only when the fusion has that side', async () => {
  // The critic's fusion has one but the room is not named yet: any other
  // room's activity re-reads the lead's record so the row can appear.
  let leadReads = 0;
  serveThread('c_lead_miss', { info: { fusionId: 'fus_api', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': { id: 'c_side', title: 'Side thread', lifecycle: 'idle' },
    'GET /api/conversations/c_lead_miss': () => { leadReads++; return { id: 'c_lead_miss', title: 'Lead', workspace: '', fusionId: 'fus_api', sidekickId: 'c_side' }; },
    'GET /api/conversations/c_lead_miss/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_lead_miss');
  await sleep(40);
  await until(() => leadReads >= 1, 'the lead record never loaded');
  const before = leadReads;
  ws.serve({ type: 'conversation.activity', conversationId: 'c_unrelated', turnId: 't_x', payload: { state: 'message' } });
  await until(() => leadReads > before, 'a lead whose fusion has a critic never re-read for the missing room');

  // A fusion without a critic owes no such read: the sidekick is named,
  // the critic can never exist, and other rooms' activity stays quiet.
  serveThread('c_lead_plain', { info: { fusionId: 'fus_plain', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': { id: 'c_side', title: 'Side thread', lifecycle: 'idle' },
    'GET /api/conversations/c_lead_plain': () => { leadReads++; return { id: 'c_lead_plain', title: 'Lead', workspace: '', fusionId: 'fus_plain', sidekickId: 'c_side' }; },
    'GET /api/conversations/c_lead_plain/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_lead_plain');
  await sleep(40);
  const plain = state.rooms.c_lead_plain;
  const mark = leadReads;
  await sleep(60);
  ws.serve({ type: 'conversation.activity', conversationId: 'c_unrelated2', turnId: 't_y', payload: { state: 'message' } });
  await sleep(120);
  assert.equal(leadReads, mark, 'a lead without a critic re-read its record on unrelated activity');
  assert.ok(plain.info, 'the plain lead lost its record');
});

// ---- one behavior for both sides ----

test('a table over SIDES: both peer rows read, stop, and open the same way', async () => {
  const peers = {
    c_side: { id: 'c_side', title: 'Side thread', lifecycle: 'idle', turnActive: true, activeTurnId: 't_s', activeTurnStartedAt: iso(30_000) },
    c_crit: { id: 'c_crit', title: 'Critic thread', lifecycle: 'idle', turnActive: true, activeTurnId: 't_c', activeTurnStartedAt: iso(30_000) },
  };
  const stops = [];
  serveThread('c_lead_table', { info: { fusionId: 'fus_api', sidekickId: 'c_side', criticId: 'c_crit' } }, {
    'GET /api/conversations/c_side': () => peers.c_side,
    'GET /api/conversations/c_crit': () => peers.c_crit,
    'GET /api/conversations/c_lead_table/exec-sessions': { items: [] },
    'POST /api/conversations/c_lead_table/sides/c_side/stop': () => { stops.push('sidekick'); return [204]; },
    'POST /api/conversations/c_lead_table/sides/c_crit/stop': () => { stops.push('critic'); return [204]; },
  });
  chat.navigate('#/c/c_lead_table');
  await sleep(40);
  const r = state.rooms.c_lead_table;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await expandTray(host);
    for (const role of ['sidekick', 'critic']) {
      const side = SIDES[role];
      const el = row(host, role);
      assert.ok(el, `no ${role} row`);
      assert.ok(el.textContent.includes(side.noun), `the ${role} row does not name ${side.noun}`);
      assert.ok(el.textContent.includes('Working'), `the ${role} row lost its state word`);
      const open = [...el.querySelectorAll('a')].find((a) => a.textContent.trim() === 'Open');
      assert.equal(open?.getAttribute('href'), `#/c/${role === 'sidekick' ? 'c_side' : 'c_crit'}`);
      assert.equal(open?.getAttribute('title'), side.openHint);
      const stop = el.querySelector(`button[aria-label="Stop ${side.noun.toLowerCase()}"]`);
      assert.ok(stop, `the ${role} row has no Stop`);
      stop.click();
      await until(() => state.confirm?.title === side.stopTitle, `the ${role} stop never asked`);
      assert.equal(state.confirm.body, side.stopBody);
      answer(true);
      await until(() => stops.includes(role), `the ${role} stop never ran`);
      await until(() => postCount(`/api/conversations/c_lead_table/sides/${role === 'sidekick' ? 'c_side' : 'c_crit'}/stop`) === 1,
        `the ${role} stop posted to the wrong path`);
      // Let the re-read land before the next role's question.
      await sleep(30);
    }
    assert.deepEqual(stops.sort(), ['critic', 'sidekick']);
  } finally { render(null, host); host.remove(); state.confirm?.resolve(false); state.confirm = null; }
});

test('the heartbeat watch room shows a row back to NusaBoss', async () => {
  let boss = { id: 'c_boss', title: 'NusaBoss', label: 'nusaboss', lifecycle: 'idle' };
  serveThread('c_watch', { info: { label: 'nusaboss-heartbeat', watchOf: 'c_boss' } }, {
    'GET /api/conversations/c_boss': () => boss,
    'GET /api/conversations/c_watch/exec-sessions': { items: [] },
  });
  chat.navigate('#/c/c_watch');
  await sleep(40);
  const host = mount(html`<${Composer} room=${state.rooms.c_watch} />`);
  try {
    await until(() => /Idle/.test(row(host, 'lead')?.textContent || ''), 'no row back to NusaBoss');
    const back = row(host, 'lead').querySelector('a');
    assert.ok(row(host, 'lead').textContent.includes('NusaBoss'), 'the row does not name NusaBoss');
    assert.equal(back.textContent.trim(), 'Back');
    assert.equal(back.getAttribute('href'), '#/c/c_boss');
    assert.equal(back.getAttribute('title'), 'Back to NusaBoss');
    // The row follows NusaBoss's own activity.
    boss = { ...boss, turnActive: true, activeTurnId: 't_1' };
    ws.serve({ type: 'conversation.activity', conversationId: 'c_boss', turnId: 't_1', payload: { state: 'message' } });
    await until(() => /Working/.test(row(host, 'lead')?.textContent || ''), 'the row did not follow NusaBoss');
  } finally { render(null, host); host.remove(); }
});
