// #468 chapter B2: the composer tray's background-work rows — the room's
// live exec sessions from GET /exec-sessions with owner Stop, and the
// sidekick row's Stop while its turn runs or waits on the owner. The
// roster is the server's list: notices and reconnects re-read it, the
// mount stays bounded at 5,000 rows, and a refused stop keeps its row.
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
const { Composer, Tray } = await import('../components/composer.js');
const { resourceChanged, revalidateResources } = await import('../lib/freshness.js');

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

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const iso = (msAgo) => new Date(Date.now() - msAgo).toISOString();
const getCount = (method, path) => calls.filter((c) => c.method === method && c.url === path).length;
const execRows = (host) => [...host.querySelectorAll('[data-tray-row="exec"]')];
const foldButton = (host) => host.querySelector('[data-tray-fold]');
const expand = async (host) => {
  await until(() => foldButton(host), 'no fold control');
  if (foldButton(host).getAttribute('aria-expanded') === 'false') foldButton(host).click();
  await until(() => foldButton(host)?.getAttribute('aria-expanded') === 'true', 'the tray never expanded');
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

test('the tray renders the room\'s exec roster and follows only its own notices', async () => {
  let items = [
    { id: 1, label: 'npm test', startedAt: iso(65_000) },
    { id: 2, label: 'cargo build', startedAt: iso(5_000) },
  ];
  let reads = 0;
  serveThread('c_bg', { info: {} }, {
    'GET /api/conversations/c_bg/exec-sessions': () => { reads++; return { items }; },
  });
  chat.navigate('#/c/c_bg');
  await sleep(40);
  const r = state.rooms.c_bg;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await until(() => foldButton(host)?.textContent.includes('2 running'), 'the folded line never counted the roster');
    assert.equal(execRows(host).length, 0, 'a folded tray mounted exec rows');
    await expand(host);
    await until(() => execRows(host).length === 2, 'the exec rows never rendered');
    assert.ok(host.textContent.includes('npm test'), 'the first session label is missing');
    assert.ok(host.textContent.includes('cargo build'), 'the second session label is missing');
    // Elapsed clocks render in the m:ss shape under an hour.
    assert.match(host.textContent, /\d+:\d{2}/);
    const first = reads;
    assert.equal(first, 1, 'the mount did not read the roster once');

    // Another room's notice is ignored; this room's re-reads.
    resourceChanged({ kind: 'exec-sessions', id: 'c_other' });
    await sleep(400);
    assert.equal(reads, first, "another room's notice re-read the roster");

    items = [items[1], { id: 3, label: 'go vet', startedAt: iso(2_000) }];
    resourceChanged({ kind: 'exec-sessions', id: 'c_bg' });
    await until(() => reads === first + 1 && host.textContent.includes('go vet'), 'the own-room notice never re-read');
    assert.ok(!host.textContent.includes('npm test'), 'a session the roster dropped stayed on screen');

    // A reconnect's full revalidation re-reads the roster too.
    revalidateResources();
    await until(() => reads === first + 2, 'the reconnect revalidation never re-read');
    assert.ok(host.textContent.includes('go vet'), 'the roster lost its rows on revalidation');
  } finally { render(null, host); host.remove(); }
});

test('a failed first roster read shows the retry row, and Retry recovers', async () => {
  let fail = true;
  serveThread('c_roster_err', { info: {} }, {
    'GET /api/conversations/c_roster_err/exec-sessions': () => (fail ? [500, { code: 'internal', detail: 'boom' }] : { items: [{ id: 9, label: 'make', startedAt: iso(3_000) }] }),
  });
  chat.navigate('#/c/c_roster_err');
  await sleep(40);
  const r = state.rooms.c_roster_err;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await until(() => host.querySelector('[data-tray-row="exec-error"]'), 'the failure row never rendered');
    assert.ok(host.textContent.includes('Could not load background work'), 'the failure text is missing');
    assert.equal(execRows(host).length, 0, 'a failed read drew session rows');
    fail = false;
    const retry = [...host.querySelectorAll('button')].find((b) => b.textContent === 'Retry');
    assert.ok(retry, 'the Retry button is missing');
    retry.click();
    await until(() => execRows(host).length === 1 && host.textContent.includes('make'), 'Retry never loaded the roster');
    assert.equal(host.querySelector('[data-tray-row="exec-error"]'), null, 'the failure row stayed after recovery');
  } finally { render(null, host); host.remove(); }
});

test('a 5,000-session roster keeps the mount bounded and Show more grows by tens', async () => {
  const items = Array.from({ length: 5000 }, (_, i) => ({ id: i + 1, label: `job-${i + 1}`, startedAt: iso(1_000 + i) }));
  serveThread('c_big', { info: {} }, {
    'GET /api/conversations/c_big/exec-sessions': { items },
  });
  chat.navigate('#/c/c_big');
  await sleep(40);
  const r = state.rooms.c_big;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await until(() => host.querySelector('[data-tray]'), 'the tray never rendered');
    // Folded, nothing but the one line renders: no exec row mounts, and the
    // line counts every session — mounted or not — as running.
    assert.equal(execRows(host).length, 0, 'the folded tray mounted exec rows');
    const fold = foldButton(host);
    assert.ok(fold, 'the fold line is missing');
    assert.equal(fold.getAttribute('aria-expanded'), 'false');
    assert.match(fold.textContent, /^5000 running$/, `fold words wrong: ${fold.textContent}`);
    fold.click();
    await until(() => execRows(host).length === 10, 'the expanded window did not mount its first ten');
    // One click must fold it again, so a long list never scrolls Show less away.
    assert.equal(foldButton(host).closest('.overflow-y-auto'), null, 'Show less sits inside the scrolled rows');
    const more = [...host.querySelectorAll('button')].find((b) => b.textContent === 'Show more');
    assert.ok(more, 'the Show more affordance is missing');
    more.click();
    await until(() => execRows(host).length === 20, 'Show more did not grow the window by ten');
    assert.ok(!host.textContent.includes('job-21'), 'a row past the window mounted anyway');
  } finally { render(null, host); host.remove(); }
});

test('stopping an exec session addresses room and id; a refusal keeps the row', async () => {
  let items = [{ id: 7, label: 'deploy job', startedAt: iso(9_000) }];
  let refuse = true;
  let hold = null;
  serveThread('c_stop', { info: {} }, {
    'GET /api/conversations/c_stop/exec-sessions': () => ({ items }),
    'DELETE /api/conversations/c_stop/exec-sessions/7': () => {
      if (hold) { const p = hold; hold = null; return p; }
      if (refuse) return [500, { code: 'internal', detail: 'kill refused' }];
      items = [];
      return [204];
    },
  });
  chat.navigate('#/c/c_stop');
  await sleep(40);
  const r = state.rooms.c_stop;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await until(() => execRows(host).length === 1, 'the exec row never rendered');
    const stop = () => execRows(host)[0].querySelector('button');
    assert.equal(stop().getAttribute('aria-label'), 'Stop deploy job', 'the stop name does not carry the session label');
    // A held answer shows the pending state until it lands.
    let release;
    hold = new Promise((res) => { release = () => res([500, { code: 'internal', detail: 'kill refused' }]); });
    stop().click();
    await until(() => execRows(host)[0]?.textContent.includes('Stopping…'), 'the pending state never showed');
    release();
    await until(() => host.textContent.includes('Could not stop: kill refused'), 'the refusal never surfaced');
    assert.equal(getCount('DELETE', '/api/conversations/c_stop/exec-sessions/7'), 1, 'the stop did not address room and id');
    assert.equal(execRows(host).length, 1, 'a refused stop dropped the row');

    refuse = false;
    stop().click();
    await until(() => execRows(host).length === 0, 'the accepted stop never retired the row');
    assert.equal(getCount('DELETE', '/api/conversations/c_stop/exec-sessions/7'), 2, 'the retry never ran');
    assert.ok(!host.textContent.includes('Could not stop'), 'the old refusal stayed after the stop landed');
  } finally { render(null, host); host.remove(); }
});

test('the sidekick row offers Stop while its turn waits on the owner, never while idle', async () => {
  let peer = { id: 'c_side', title: 'Side thread', lifecycle: 'approval', activeTurnId: 't_1', activeTurnStartedAt: iso(42_000) };
  const stops = [];
  serveThread('c_lead_stop', { info: { fusionId: 'f1', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': () => peer,
    'POST /api/conversations/c_lead_stop/sidekick/c_side/stop': () => { stops.push(1); return [204]; },
  });
  chat.navigate('#/c/c_lead_stop');
  await sleep(40);
  const r = state.rooms.c_lead_stop;
  const host = mount(html`<${Composer} room=${r} />`);
  const stopButton = () => host.querySelector('[data-tray-row="sidekick"] button[aria-label="Stop sidekick"]');
  const answer = (yes) => { const q = state.confirm; state.confirm = null; q?.resolve(yes); };
  try {
    await until(() => host.querySelector('[data-tray-row="sidekick"]')?.textContent.includes('Waiting on you'), 'the waiting state never rendered');
    const row = host.querySelector('[data-tray-row="sidekick"]');
    // The live turn's clock rides the waiting state.
    assert.match(row.textContent, /0:[0-9]{2}/, 'the elapsed clock is missing while waiting');
    const stop = stopButton();
    assert.ok(stop, 'no Stop while the sidekick waits on the owner');
    // Stop sits by the name, before the state word — never beside Open.
    const kids = [...row.children];
    const open = [...row.querySelectorAll('a')].find((a) => a.textContent === 'Open');
    const word = kids.find((el) => el.textContent === 'Waiting on you');
    assert.ok(open && word, 'the state word or the Open link is missing');
    assert.ok(kids.indexOf(stop) > -1 && kids.indexOf(stop) < kids.indexOf(word), 'Stop must come before the state word');
    assert.ok(kids.indexOf(open) - kids.indexOf(stop) > 1, 'Stop and Open must not be adjacent siblings');
    // One click asks first; a no answer sends nothing.
    stop.click();
    await until(() => state.confirm?.title === 'Stop the sidekick?', 'the stop question never asked');
    assert.equal(stops.length, 0, 'the click stopped the sidekick without asking');
    assert.equal(getCount('POST', '/api/conversations/c_lead_stop/sidekick/c_side/stop'), 0);
    answer(false);
    await sleep(20);
    assert.equal(stops.length, 0, 'a no answer stopped the sidekick');
    // A yes stops exactly the room's named sidekick.
    stopButton().click();
    await until(() => state.confirm?.title === 'Stop the sidekick?', 'the second question never asked');
    answer(true);
    await until(() => stops.length === 1, 'the confirmed stop never ran');
    assert.equal(getCount('POST', '/api/conversations/c_lead_stop/sidekick/c_side/stop'), 1, 'the stop did not address room and sidekick');

    // Idle: no live turn, no Stop — and no clock.
    peer = { id: 'c_side', title: 'Side thread', lifecycle: 'idle' };
    await chat.loadSidekick(r);
    await until(() => host.querySelector('[data-tray-row="sidekick"]')?.textContent.includes('Idle'), 'the idle state never rendered');
    const idleRow = host.querySelector('[data-tray-row="sidekick"]');
    assert.equal(idleRow.querySelector('button[aria-label="Stop sidekick"]'), null, 'Stop showed on an idle sidekick');
    assert.equal(stops.length, 1, 'an idle sidekick was stopped');
  } finally { render(null, host); host.remove(); state.confirm?.resolve(false); state.confirm = null; }
});

test('a yes answered after the room names another sidekick stops nothing', async () => {
  const peer = { id: 'c_side', title: 'Side thread', lifecycle: 'approval', activeTurnId: 't_1', activeTurnStartedAt: iso(42_000) };
  const stops = [];
  serveThread('c_rebind', { info: { fusionId: 'f1', sidekickId: 'c_side' } }, {
    'GET /api/conversations/c_side': () => peer,
    'GET /api/conversations/c_other': () => ({ id: 'c_other', title: 'Other', lifecycle: 'idle' }),
    'POST /api/conversations/c_rebind/sidekick/c_side/stop': () => { stops.push(1); return [204]; },
  });
  chat.navigate('#/c/c_rebind');
  await sleep(40);
  const r = state.rooms.c_rebind;
  const host = mount(html`<${Composer} room=${r} />`);
  try {
    await until(() => host.querySelector('[data-tray-row="sidekick"]')?.textContent.includes('Waiting on you'), 'the waiting state never rendered');
    host.querySelector('[data-tray-row="sidekick"] button[aria-label="Stop sidekick"]').click();
    await until(() => state.confirm?.title === 'Stop the sidekick?', 'the stop question never asked');
    // The room rebinds while the question is open; the stale row's yes
    // must not stop the sidekick it no longer names.
    r.info.sidekickId = 'c_other';
    emit();
    const q = state.confirm;
    state.confirm = null;
    q.resolve(true);
    await sleep(30);
    assert.equal(stops.length, 0, 'a stale yes stopped the previous sidekick');
    assert.equal(getCount('POST', '/api/conversations/c_rebind/sidekick/c_side/stop'), 0);
  } finally { render(null, host); host.remove(); state.confirm?.resolve(false); state.confirm = null; }
});

// ---------- the one-line fold (composer tray) ----------

// trayRoom is a room the Tray mounts alone: no Composer, its own roster seed.
const trayRoom = (key, patch = {}) => {
  const r = chat.room(key);
  r.id = r.key;
  r.execSessions = { status: 'ready', items: [], error: '', stopping: {}, stopErrors: {} };
  return Object.assign(r, patch);
};
const session = (id, label) => ({ id, label, startedAt: iso(65_000 + id) });
const queuedItem = (id, over = {}) => ({ inputId: id, status: 'waiting', text: 'queued ' + id, origin: 'web', acceptedAt: '2025-01-01T00:00:00Z', input: {}, ...over });
// foldWords reads the folded line's word spans in order: text and tone class.
const foldWords = (host) => [...foldButton(host).querySelectorAll('span')]
  .filter((el) => /^(text-warn|text-bad|text-muted)$/.test(el.getAttribute('class') || ''))
  .map((el) => [el.textContent, el.getAttribute('class')]);

test('one tray row shows as it is, with its buttons and no fold control', async () => {
  mockApi({});
  const r = trayRoom('c_fold_one', { execSessions: { status: 'ready', items: [session(1, 'npm test')], error: '', stopping: {}, stopErrors: {} } });
  const host = mount(html`<${Tray} room=${r} />`);
  try {
    await sleep(20);
    assert.equal(execRows(host).length, 1, 'the single row did not render');
    assert.equal(foldButton(host), null, 'one row folded');
    assert.ok(host.textContent.includes('npm test'), 'the row label is missing');
    assert.ok(execRows(host)[0].querySelector('button[aria-label="Stop npm test"]'), 'the row lost its Stop');
  } finally { render(null, host); host.remove(); }
});

test('two rows fold into the one line: nothing else renders until a click opens them, one more closes', async () => {
  mockApi({});
  const r = trayRoom('c_fold_two', { execSessions: { status: 'ready', items: [session(1, 'npm test'), session(2, 'cargo build')], error: '', stopping: {}, stopErrors: {} } });
  const host = mount(html`<${Tray} room=${r} />`);
  try {
    await until(() => foldButton(host), 'no fold control');
    assert.equal(host.querySelectorAll('[data-tray-row]').length, 0, 'the folded tray rendered rows');
    assert.equal(foldButton(host).getAttribute('aria-expanded'), 'false');
    assert.equal(foldButton(host).textContent.trim(), '2 running');
    foldButton(host).click();
    await until(() => execRows(host).length === 2, 'one click did not show both rows');
    assert.equal(foldButton(host).getAttribute('aria-expanded'), 'true');
    assert.equal(foldButton(host).textContent.trim(), 'Show less');
    assert.ok(execRows(host)[0].querySelector('button[aria-label="Stop npm test"]'), 'the expanded row lost its Stop');
    foldButton(host).click();
    await until(() => host.querySelectorAll('[data-tray-row]').length === 0, 'one more click did not fold the rows away');
    assert.equal(foldButton(host).getAttribute('aria-expanded'), 'false');
  } finally { render(null, host); host.remove(); }
});

test('the folded line names what the room has: attention words warn first, then what is working', async () => {
  mockApi({ 'GET /api/conversations/c_side_wait': { id: 'c_side_wait', lifecycle: 'approval' } });
  const r = trayRoom('c_fold_words', {
    info: { id: 'c_fold_words', sidekickId: 'c_side_wait' },
    sidekick: { id: 'c_side_wait', lifecycle: 'approval' },
    inputItems: [queuedItem('in_h', { status: 'held', holdReason: 'failed', text: 'held words' }), queuedItem('in_q')],
    steers: [{ inputId: 's1', text: 'never landed', state: 'unknown', turnId: 't1' }],
    execSessions: { status: 'ready', items: [session(1, 'npm test'), session(2, 'cargo build')], error: '', stopping: {}, stopErrors: {} },
  });
  const host = mount(html`<${Tray} room=${r} />`);
  try {
    await until(() => foldButton(host)?.textContent.includes('Sidekick waiting on you'), 'the folded line never named the waiting sidekick');
    assert.deepEqual(foldWords(host), [
      ['Sidekick waiting on you', 'text-warn'],
      ['1 held', 'text-warn'],
      ['1 undelivered', 'text-warn'],
      ['2 running', 'text-muted'],
      ['1 queued', 'text-muted'],
    ], 'the folded words are out of order or in the wrong tone');
    assert.equal(foldButton(host).textContent.trim(), 'Sidekick waiting on you · 1 held · 1 undelivered · 2 running · 1 queued');
    assert.ok(foldButton(host).querySelector('svg.animate-spin'), 'the folded line does not spin while background work runs');
  } finally { render(null, host); host.remove(); }
});

test('the held banner waits behind the fold, and one held item alone keeps it above its row', async () => {
  mockApi({});
  const many = trayRoom('c_fold_banner', {
    inputItems: [queuedItem('in_h', { status: 'held', holdReason: 'failed', text: 'held words' }), queuedItem('in_q')],
  });
  let host = mount(html`<${Tray} room=${many} />`);
  try {
    await until(() => foldButton(host), 'no fold control');
    assert.equal(host.querySelector('[data-tray-row="held"]'), null, 'the held banner showed on a folded tray');
    assert.match(foldButton(host).textContent, /^1 held · 1 queued$/);
    foldButton(host).click();
    await until(() => host.querySelector('[data-tray-row="held"]'), 'the held banner never showed on the open tray');
    assert.match(host.textContent, /1 message is waiting for your decision/);
    assert.equal(host.querySelectorAll('[data-tray-row="queued"]').length, 2);
  } finally { render(null, host); host.remove(); }

  const single = trayRoom('c_fold_banner_one', {
    inputItems: [queuedItem('in_h', { status: 'held', holdReason: 'aged', text: 'held words' })],
  });
  host = mount(html`<${Tray} room=${single} />`);
  try {
    await sleep(20);
    assert.ok(host.querySelector('[data-tray-row="held"]'), 'one held item lost its banner');
    assert.match(host.textContent, /1 message is waiting for your decision/);
    assert.equal(host.querySelectorAll('[data-tray-row="queued"]').length, 1, 'the held row itself is missing');
    assert.equal(foldButton(host), null, 'one held row folded');
  } finally { render(null, host); host.remove(); }
});

test('a tray that drops to one row folds again for the next second row, and changing room folds', async () => {
  mockApi({});
  const a = trayRoom('c_fold_a', { execSessions: { status: 'ready', items: [session(1, 'one'), session(2, 'two')], error: '', stopping: {}, stopErrors: {} } });
  const b = trayRoom('c_fold_b', { execSessions: { status: 'ready', items: [session(3, 'three'), session(4, 'four')], error: '', stopping: {}, stopErrors: {} } });
  const host = mount(html`<${Tray} room=${a} />`);
  try {
    await until(() => foldButton(host), 'the tray never folded');
    foldButton(host).click();
    await until(() => execRows(host).length === 2, 'the tray never expanded');

    // Down to one row: single row as it is. Back to two: folded again.
    a.execSessions.items = [session(1, 'one')];
    emit();
    await until(() => execRows(host).length === 1 && !foldButton(host), 'the single row did not show as it is');
    a.execSessions.items = [session(1, 'one'), session(2, 'two')];
    emit();
    await until(() => foldButton(host)?.getAttribute('aria-expanded') === 'false', 'the returning second row did not fold');
    assert.equal(execRows(host).length, 0, 'the re-folded tray mounted rows');

    // Expanded in A, then another room takes the tray: it starts folded, and
    // coming back to A it is folded too.
    foldButton(host).click();
    await until(() => execRows(host).length === 2, 'the tray never re-expanded');
    render(html`<${Tray} room=${b} />`, host);
    await until(() => host.querySelectorAll('[data-tray-row="exec"]').length === 0 && foldButton(host)?.textContent.includes('2 running'), 'another room inherited the open tray');
    assert.equal(foldButton(host).getAttribute('aria-expanded'), 'false', "another room's tray started expanded");
    render(html`<${Tray} room=${a} />`, host);
    await sleep(30);
    assert.equal(foldButton(host)?.getAttribute('aria-expanded'), 'false', 'returning to the room reopened the tray');
    assert.equal(execRows(host).length, 0, 'the folded tray mounted rows after returning');
  } finally { render(null, host); host.remove(); }
});

test('no clock interval runs while the tray is folded; expanding starts the one clock', async () => {
  mockApi({});
  const r = trayRoom('c_fold_clock', { execSessions: { status: 'ready', items: [session(1, 'one'), session(2, 'two')], error: '', stopping: {}, stopErrors: {} } });
  const realSetInterval = globalThis.setInterval;
  const realClearInterval = globalThis.clearInterval;
  const live = new Set();
  const delays = [];
  globalThis.setInterval = (fn, ms, ...rest) => { delays.push(ms); const id = realSetInterval(fn, ms, ...rest); live.add(id); return id; };
  globalThis.clearInterval = (id) => { live.delete(id); realClearInterval(id); };
  const host = mount(html`<${Tray} room=${r} />`);
  try {
    await until(() => foldButton(host), 'the tray never folded');
    await sleep(60);
    assert.equal(live.size, 0, 'a clock interval ran while the tray was folded');
    assert.deepEqual(delays, [], 'the folded tray asked for an interval');
    foldButton(host).click();
    await until(() => live.size === 1, 'expanding did not start the tray clock');
    assert.deepEqual(delays, [1000], 'the tray clock is not the one-second interval');
    foldButton(host).click();
    await until(() => live.size === 0, 'folding did not clear the clock interval');
  } finally {
    globalThis.setInterval = realSetInterval;
    globalThis.clearInterval = realClearInterval;
    for (const id of live) realClearInterval(id);
    render(null, host); host.remove();
  }
});
