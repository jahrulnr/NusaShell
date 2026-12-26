// The automation editor uses the composer's model picker itself: an ACP
// runtime is a model pick, never just the agent's first/current choice. The
// save body carries the agent and the model the owner picked.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { api } from '../lib/api.js';
import { resourceChanged, revalidateResources } from '../lib/freshness.js';
import { Automations } from '../components/automations.js';

const MODELS = [
  { id: 'swe-2-1-medium', name: 'SWE-2.1', current: true },
  { id: 'swe-2-high', name: 'SWE-2', current: false },
];

const FUSIONS = [{
  id: 'fus_1', name: 'Lead + Helper',
  lead: { agentId: 'devin', modelId: 'swe-2-high' },
  sidekick: { providerId: 'or', modelId: 'side-1' },
}];

const fire = (el, type, props = {}) => {
  const e = new Ev(type, { bubbles: true });
  Object.assign(e, props);
  el.dispatchEvent(e);
  return e;
};
const byText = (root, tag, text) => [...root.querySelectorAll(tag)].find((el) => el.textContent.trim() === text);

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  mockApi({
    'GET /api/automations': { data: [], timezone: 'UTC' },
    'GET /api/chats': { data: [] },
    'GET /api/agents/devin/models': { status: 'known', data: MODELS },
    'POST /api/automations': (call) => ({
      id: 'au_1', ...call.body, updatedAt: '2026-11-29T00:00:00Z', createdAt: '2026-11-29T00:00:00Z', nextRunAt: '2026-11-30T09:00:00Z', enabled: true,
    }),
  });
  state.agents = { status: 'ready', error: null, items: [{ id: 'devin', name: 'Devin' }] };
  state.providers = { status: 'ready', error: null, items: [] };
  state.projects = { status: 'ready', error: null, items: [] };
  state.agentModels = { devin: { status: 'ready', report: 'known', list: MODELS, error: null } };
  state.fusions = { status: 'ready', error: null, items: [] };
});

test('an automation saves the ACP model picked from the composer picker', async () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="new" />`, host);
  try {
    await sleep(30);
    const trigger = host.querySelector('button[aria-haspopup="dialog"]');
    assert.ok(trigger, 'the Runs on field is the model picker trigger');
    assert.equal(trigger.textContent.includes('Choose model'), true, 'a new automation does not silently pick the first model');

    fire(trigger, 'click', { detail: 0 });
    await sleep(30);
    const row = [...doc.querySelectorAll('[role="dialog"] button')].find((el) => el.textContent.trim() === 'SWE-2');
    assert.ok(row, 'the agent catalog rows are in the picker');
    fire(row, 'click', { detail: 0 });
    await sleep(30);
    assert.equal(trigger.textContent.includes('SWE-2'), true, 'the field names the picked model');

    fire(byText(host, 'button', 'Create'), 'click', { detail: 0 });
    await sleep(30);
    const write = calls.find((c) => c.method === 'POST' && c.url === '/api/automations');
    assert.ok(write, 'the dialog saved');
    assert.equal(write.body.agentId, 'devin');
    assert.equal(write.body.providerId, '');
    assert.equal(write.body.modelId, 'swe-2-high', 'the explicit pick, not the agent default');
    assert.equal(write.body.fusionId, '', 'a plain runtime sends no fusion');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('an automation saves the fusion picked from the composer picker', async () => {
  state.fusions = { status: 'ready', error: null, items: FUSIONS };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="new" />`, host);
  try {
    await sleep(30);
    const trigger = host.querySelector('button[aria-haspopup="dialog"]');
    assert.ok(trigger, 'the Runs on field is the model picker trigger');

    fire(trigger, 'click', { detail: 0 });
    await sleep(30);
    const dialog = doc.querySelector('[role="dialog"]');
    assert.ok(dialog, 'the picker opened');
    const row = [...dialog.querySelectorAll('button')].find((el) => el.textContent.includes('Lead + Helper'));
    assert.ok(row, 'the ready fusion is a picker row');
    fire(row, 'click', { detail: 0 });
    await sleep(30);
    assert.equal(trigger.textContent.includes('Lead + Helper'), true, 'the field names the picked fusion');

    fire(byText(host, 'button', 'Create'), 'click', { detail: 0 });
    await sleep(30);
    const write = calls.find((c) => c.method === 'POST' && c.url === '/api/automations');
    assert.ok(write, 'the dialog saved');
    assert.equal(write.body.fusionId, 'fus_1');
    assert.equal(write.body.agentId, '');
    assert.equal(write.body.providerId, '');
    assert.equal(write.body.modelId, '');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('moving from a fusion to a plain runtime clears the fusion id', async () => {
  state.fusions = { status: 'ready', error: null, items: FUSIONS };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="new" />`, host);
  try {
    await sleep(30);
    const trigger = host.querySelector('button[aria-haspopup="dialog"]');
    fire(trigger, 'click', { detail: 0 });
    await sleep(30);
    const fusionRow = [...doc.querySelector('[role="dialog"]').querySelectorAll('button')].find((el) => el.textContent.includes('Lead + Helper'));
    fire(fusionRow, 'click', { detail: 0 });
    await sleep(30);

    fire(trigger, 'click', { detail: 0 });
    await sleep(30);
    const agentRow = [...doc.querySelector('[role="dialog"]').querySelectorAll('button')].find((el) => el.textContent.trim() === 'SWE-2');
    assert.ok(agentRow, 'the agent catalog rows are still offered');
    fire(agentRow, 'click', { detail: 0 });
    await sleep(30);
    assert.equal(trigger.textContent.includes('SWE-2'), true, 'the field names the agent model');

    fire(byText(host, 'button', 'Create'), 'click', { detail: 0 });
    await sleep(30);
    const write = calls.find((c) => c.method === 'POST' && c.url === '/api/automations');
    assert.ok(write, 'the dialog saved');
    assert.equal(write.body.agentId, 'devin');
    assert.equal(write.body.fusionId, '', 'leaving the fusion clears its id');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('fusion rows come from the ready catalog only, and a gone fusion is named as such', async () => {
  state.fusions = { status: 'error', error: 'fusions down', items: FUSIONS };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="new" />`, host);
  try {
    await sleep(30);
    assert.ok(host.textContent.includes('fusions down'), 'the failed fusion read shows below the field');
    assert.ok(byText(host, 'button', 'Retry'), 'the failed fusion read offers Retry');
    const trigger = host.querySelector('button[aria-haspopup="dialog"]');
    fire(trigger, 'click', { detail: 0 });
    await sleep(30);
    const dialog = doc.querySelector('[role="dialog"]');
    assert.ok(!dialog.textContent.includes('Lead + Helper'), 'cached items are not clickable rows on a failed read');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('a saved fusion the catalog no longer offers keeps its raw id marked', async () => {
  mockApi({
    'GET /api/automations': { data: [{
      id: 'au_f', name: 'Fusion job', prompt: 'Go.', fusionId: 'fus_gone', schedule: 'cron', cron: '0 9 * * *',
      timezone: 'UTC', thread: 'new', enabled: true, expired: false,
      createdAt: '2026-11-29T00:00:00Z', updatedAt: '2026-11-29T00:00:00Z',
    }], timezone: 'UTC' },
    'GET /api/chats': { data: [] },
  });
  state.fusions = { status: 'ready', error: null, items: [] };
  state.agents = { status: 'ready', error: null, items: [] };
  state.providers = { status: 'ready', error: null, items: [] };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="au_f" />`, host);
  try {
    await sleep(40);
    assert.ok(host.textContent.includes('fus_gone (no longer offered)'), 'the list names the missing fusion');
    const trigger = host.querySelector('button[aria-haspopup="dialog"]');
    assert.ok(trigger, 'the editor still renders the picker for the saved binding');
    assert.equal(trigger.textContent.includes('fus_gone (no longer offered)'), true, 'the field marks the gone fusion');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('a quiet chained automation shows its markers in the list and history', async () => {
  mockApi({
    // Route order matters: paths match by prefix, so the runs route must
    // precede the list route that would swallow it.
    'GET /api/automations/au_1/runs': { data: [
      { id: 'run_2', scheduledAt: '2026-11-30T09:00:00Z', startedAt: '2026-11-30T09:00:06Z', endedAt: '2026-11-30T09:00:09Z', status: 'completed', quiet: true, causeRunId: 'run_1' },
      { id: 'run_1', scheduledAt: '2026-11-30T09:00:00Z', startedAt: '2026-11-30T09:00:00Z', endedAt: '2026-11-30T09:00:05Z', status: 'completed', skipped: true, quiet: true, nextRunId: 'run_2' },
    ] },
    'GET /api/automations': { data: [{
      id: 'au_1', name: 'Watch', prompt: 'Watch.', agentId: 'devin', schedule: 'cron', cron: '0 9 * * *',
      timezone: 'UTC', thread: 'new', next: 'au_2', gate: { when: 'changed' }, quiet: true,
      enabled: true, expired: false, createdAt: '2026-11-29T00:00:00Z', updatedAt: '2026-11-29T00:00:00Z',
      lastRun: { id: 'run_1', scheduledAt: '2026-11-30T09:00:00Z', startedAt: '2026-11-30T09:00:00Z', endedAt: '2026-11-30T09:00:05Z', status: 'completed', skipped: true, quiet: true },
    }], timezone: 'UTC' },
    'GET /api/chats': { data: [] },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} />`, host);
  try {
    await sleep(30);
    const text = host.textContent;
    assert.ok(text.includes('chains on success'), 'the row names the chain');
    assert.ok(text.includes('(skipped)'), 'the last run shows the gate marker');
    assert.ok(text.includes('(quiet)'), 'the last run shows the quiet marker');
    const history = byText(host, 'button', 'History');
    assert.ok(history, 'the row offers its history');
    fire(history, 'click', { detail: 0 });
    await sleep(30);
    const markers = [...host.querySelectorAll('span')].map((el) => el.textContent).filter((t) => ['skipped', 'quiet', 'chained'].includes(t));
    assert.deepEqual(markers.sort(), ['chained', 'chained', 'quiet', 'quiet', 'skipped']);
  } finally {
    render(null, host);
    host.remove();
  }
});

test('the editor sends quiet and the default gate with the save body', async () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="new" />`, host);
  try {
    await sleep(30);
    const quiet = host.querySelector('button[role="switch"][aria-label="Quiet"]');
    assert.ok(quiet, 'the editor has a Quiet switch');
    fire(quiet, 'click', { detail: 0 });
    await sleep(10);
    fire(byText(host, 'button', 'Create'), 'click', { detail: 0 });
    await sleep(30);
    const write = calls.find((c) => c.method === 'POST' && c.url === '/api/automations');
    assert.ok(write, 'the dialog saved');
    assert.equal(write.body.quiet, true);
    assert.equal(write.body.gate.when, 'always');
    assert.equal(write.body.next, '');
  } finally {
    render(null, host);
    host.remove();
  }
});

// ---- result-chat picker (paged, searchable GET /api/chats) ----

const CHAT = (key, display, over = {}) => ({
  channel: 'telegram', chatId: '1', thread: '', key, display, group: false,
  since: '2026-11-01T00:00:00Z', ...over,
});
const chatPage = (items, { offset = 0, limit = 30, total, hasMore } = {}) => ({
  data: items, page: { offset, limit, total: total ?? items.length, hasMore: hasMore ?? false },
});
const AUTO_NOTIFY = {
  id: 'au_n', name: 'Notify me', prompt: 'Go.', agentId: 'devin', providerId: '', modelId: 'swe-2-high',
  schedule: 'cron', cron: '0 9 * * *', timezone: 'UTC', thread: 'new',
  notify: { channel: 'telegram', chatId: '123', thread: '' },
  next: '', gate: { when: 'always' }, quiet: false, enabled: true, expired: false,
  createdAt: '2026-11-29T00:00:00Z', updatedAt: '2026-11-29T00:00:00Z',
};
const chatTrigger = (host) => host.querySelector('button[aria-haspopup="listbox"]');
const chatInput = () => [...doc.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Result chat');
const chatOptions = () => [...doc.querySelectorAll('[role="option"]')].map((el) => el.textContent);
const chatCalls = () => calls.filter((c) => c.url.startsWith('/api/chats'));
const pickModel = async (host) => {
  const trigger = host.querySelector('button[aria-haspopup="dialog"]');
  fire(trigger, 'click', { detail: 0 });
  await sleep(40);
  const row = [...doc.querySelectorAll('[role="dialog"] button')].find((el) => el.textContent.trim() === 'SWE-2');
  fire(row, 'click', { detail: 0 });
  await sleep(30);
};

test('C1 api.chats builds the query strings for list, search, and key', async () => {
  mockApi({ 'GET /api/chats': chatPage([]) });
  await api.chats({ q: 'a b', limit: 30 });
  await api.chats({ key: 'telegram:1:' });
  await api.chats();
  assert.equal(calls[0].url, '/api/chats?q=a+b&limit=30');
  assert.equal(calls[1].url, '/api/chats?key=telegram%3A1%3A');
  assert.equal(calls[2].url, '/api/chats');
});

test('C2 five quick keystrokes produce one debounced list request', async () => {
  mockApi({
    'GET /api/automations': { data: [], timezone: 'UTC' },
    'GET /api/chats': () => chatPage([]),
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="new" />`, host);
  try {
    await sleep(40);
    await pickModel(host);
    fire(chatTrigger(host), 'click', { detail: 0 });
    await sleep(60);
    assert.equal(chatCalls().length, 1, 'opening the picker made the first list request');
    const input = chatInput();
    assert.ok(input, 'the search input is in the picker');
    let q = '';
    for (const ch of 'abcde') { q += ch; input.value = q; fire(input, 'input'); await sleep(30); }
    await sleep(320);
    const searchCalls = chatCalls().filter((c) => c.url.includes('q='));
    assert.equal(searchCalls.length, 1, 'the keystrokes debounced into one request');
    assert.ok(searchCalls[0].url.includes('q=abcde'), 'it carries the final query');
    assert.equal(chatCalls().length, 2, 'no request per keystroke');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('C3 a slow answer to a superseded query is dropped', async () => {
  const fast = CHAT('telegram:1:', 'Fast chat', { chatId: '1' });
  const slow = CHAT('telegram:2:', 'Slow chat', { chatId: '2' });
  let resolveSlow;
  const slowP = new Promise((r) => { resolveSlow = r; });
  mockApi({
    'GET /api/automations': { data: [], timezone: 'UTC' },
    'GET /api/chats': (call) => {
      if (call.url.includes('q=slow')) return slowP.then(() => chatPage([slow]));
      if (call.url.includes('q=fast')) return chatPage([fast]);
      return chatPage([]);
    },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="new" />`, host);
  try {
    await sleep(40);
    await pickModel(host);
    fire(chatTrigger(host), 'click', { detail: 0 });
    await sleep(60);
    const input = chatInput();
    input.value = 'slow';
    fire(input, 'input');
    await sleep(320);
    input.value = 'fast';
    fire(input, 'input');
    await sleep(320);
    assert.ok(chatOptions().some((t) => t.includes('Fast chat')), 'the newer query results are shown');
    resolveSlow(chatPage([slow]));
    await sleep(40);
    const texts = chatOptions();
    assert.ok(texts.some((t) => t.includes('Fast chat')), 'the fast answer stayed');
    assert.ok(!texts.some((t) => t.includes('Slow chat')), 'the stale slow answer was dropped');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('C4 a saved notify key resolves once; the list waits for the picker', async () => {
  mockApi({
    'GET /api/automations': { data: [AUTO_NOTIFY], timezone: 'UTC' },
    'GET /api/chats': (call) => call.url.includes('key=')
      ? chatPage([CHAT('telegram:123:', 'Family', { chatId: '123', display: 'Family' })], { limit: 1, total: 1 })
      : chatPage([]),
    'PUT /api/automations/au_n': (call) => ({ ...AUTO_NOTIFY, ...call.body }),
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="au_n" />`, host);
  try {
    await sleep(60);
    assert.equal(chatCalls().length, 1, 'the dialog open made exactly one chats request');
    assert.equal(chatCalls()[0].url, '/api/chats?key=telegram%3A123%3A', 'it is the key lookup');
    const trigger = chatTrigger(host);
    assert.ok(trigger.textContent.includes('Family · Telegram'), `the trigger names the resolved chat: ${trigger.textContent}`);
    fire(trigger, 'click', { detail: 0 });
    await sleep(60);
    const listCalls = chatCalls().filter((c) => !c.url.includes('key='));
    assert.equal(listCalls.length, 1, 'the picker open made the first list request');
    assert.ok(listCalls[0].url.includes('limit=30'), 'it is a paged list read');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('C5 an unresolved saved key names the id and save keeps the key split', async () => {
  mockApi({
    'GET /api/automations': { data: [AUTO_NOTIFY], timezone: 'UTC' },
    'GET /api/chats': () => chatPage([], { limit: 1, total: 0 }),
    'PUT /api/automations/au_n': (call) => call.body,
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="au_n" />`, host);
  try {
    await sleep(60);
    const trigger = chatTrigger(host);
    assert.ok(trigger.textContent.includes('123 (no longer linked)'), `the trigger marks the gone chat: ${trigger.textContent}`);
    fire(byText(host, 'button', 'Save'), 'click', { detail: 0 });
    await sleep(50);
    const write = calls.find((c) => c.method === 'PUT' && c.url === '/api/automations/au_n');
    assert.ok(write, 'the dialog saved');
    assert.deepEqual(write.body.notify, { channel: 'telegram', chatId: '123', thread: '' }, 'the unresolved key splits as before');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('C6 a picked row saves its notify fields with no list request', async () => {
  const row = CHAT('telegram:777:thr9', 'Ops chat', { chatId: '777', thread: 'thr9' });
  mockApi({
    'GET /api/automations': { data: [], timezone: 'UTC' },
    'GET /api/chats': () => chatPage([row]),
    'POST /api/automations': (call) => ({
      id: 'au_1', ...call.body, updatedAt: '2026-11-29T00:00:00Z', createdAt: '2026-11-29T00:00:00Z',
      nextRunAt: '2026-11-30T09:00:00Z', enabled: true,
    }),
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="new" />`, host);
  try {
    await sleep(40);
    await pickModel(host);
    fire(chatTrigger(host), 'click', { detail: 0 });
    await sleep(60);
    const rowEl = [...doc.querySelectorAll('[role="option"]')].find((el) => el.textContent.includes('Ops chat'));
    assert.ok(rowEl, 'the chat row is listed');
    fire(rowEl, 'click', { detail: 0 });
    await sleep(40);
    assert.ok(chatTrigger(host).textContent.includes('Ops chat · Telegram'), 'the trigger names the pick');
    const before = chatCalls().length;
    fire(byText(host, 'button', 'Create'), 'click', { detail: 0 });
    await sleep(50);
    const write = calls.find((c) => c.method === 'POST' && c.url === '/api/automations');
    assert.ok(write, 'the dialog saved');
    assert.deepEqual(write.body.notify, { channel: 'telegram', chatId: '777', thread: 'thr9' }, 'notify comes from the picked row');
    assert.equal(chatCalls().length, before, 'the save made no chats request');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('C7 onMore appends the next page at offset=items.length without duplicate keys', async () => {
  const ALL = Array.from({ length: 60 }, (_, i) => CHAT(`telegram:${2000 + i}:`, `Chat ${2000 + i}`, { chatId: String(2000 + i) }));
  const dup = { ...ALL[0] };
  mockApi({
    'GET /api/automations': { data: [], timezone: 'UTC' },
    'GET /api/chats': (call) => {
      const url = new URL(call.url, 'http://test');
      const offset = +(url.searchParams.get('offset') || 0);
      const limit = +(url.searchParams.get('limit') || 30);
      const data = offset === 0 ? ALL.slice(0, 30) : [dup, ...ALL.slice(30, 60)];
      return { data, page: { offset, limit, total: 60, hasMore: offset + data.length < 60 } };
    },
    'POST /api/automations': (call) => ({
      id: 'au_1', ...call.body, updatedAt: '2026-11-29T00:00:00Z', createdAt: '2026-11-29T00:00:00Z',
      nextRunAt: '2026-11-30T09:00:00Z', enabled: true,
    }),
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="new" />`, host);
  try {
    await sleep(40);
    await pickModel(host);
    fire(chatTrigger(host), 'click', { detail: 0 });
    await sleep(60);
    const scroller = doc.querySelector('.windowed-list');
    assert.ok(scroller, 'the picker list is windowed');
    scroller.scrollTop = 1e9;
    fire(scroller, 'scroll');
    await sleep(80);
    const moreCall = chatCalls().find((c) => c.url.includes('offset=30'));
    assert.ok(moreCall, 'reaching the end requested the next page');
    assert.ok(moreCall.url.includes('limit=30'), 'the page keeps the limit');
    scroller.scrollTop = 1100;
    fire(scroller, 'scroll');
    await sleep(40);
    const texts = chatOptions();
    assert.ok(!texts.some((t) => t.includes('Chat 2000')), 'a key already listed was not appended again');
    assert.ok(texts.some((t) => t.includes('Chat 2030')), 'the appended page rows are listed');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('C8 the empty-chats hint waits for the first unfiltered page', async () => {
  mockApi({
    'GET /api/automations': { data: [], timezone: 'UTC' },
    'GET /api/chats': () => chatPage([], { total: 0 }),
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="new" />`, host);
  try {
    await sleep(40);
    await pickModel(host);
    assert.equal(chatCalls().length, 0, 'the dialog open made no chats request');
    assert.ok(host.textContent.includes('The final reply only'), 'the default hint shows before any page');
    assert.ok(!host.textContent.includes('Chats appear here'), 'the empty hint waits for the first page');
    fire(chatTrigger(host), 'click', { detail: 0 });
    await sleep(80);
    assert.ok(host.textContent.includes('Chats appear here after they message NusaShell once.'), 'total 0 flips the hint');
  } finally {
    render(null, host);
    host.remove();
  }

  mockApi({
    'GET /api/automations': { data: [], timezone: 'UTC' },
    'GET /api/chats': () => chatPage([CHAT('telegram:9:', 'Nine', { chatId: '9' })], { total: 1 }),
  });
  const host2 = doc.createElement('div');
  doc.body.appendChild(host2);
  render(html`<${Automations} arg="new" />`, host2);
  try {
    await sleep(40);
    await pickModel(host2);
    fire(chatTrigger(host2), 'click', { detail: 0 });
    await sleep(80);
    assert.ok(host2.textContent.includes('The final reply only'), 'a non-empty first page keeps the default hint');
    assert.ok(!host2.textContent.includes('Chats appear here'), 'the empty hint stays off');
  } finally {
    render(null, host2);
    host2.remove();
  }
});

// ---- pre-run check (#393) ----

const CHECKED_AUTO = {
  id: 'au_1', name: 'Feed watch', prompt: 'Summarize', agentId: 'devin', modelId: 'swe-2-1-medium',
  schedule: 'cron', cron: '* * * * *', timezone: 'UTC', thread: 'new', enabled: true,
  createdAt: '2026-11-29T00:00:00Z', updatedAt: '2026-11-29T00:00:00Z',
};

const pick = (root, label, value) => {
  const sel = [...root.querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === label);
  assert.ok(sel?._slim, `select ${label} mounted`);
  sel._slim.events.afterChange([{ value }]);
};
const setInput = (root, placeholder, value) => {
  const input = [...root.querySelectorAll('input')].find((i) => i.getAttribute('placeholder') === placeholder);
  assert.ok(input, `input ${placeholder} mounted`);
  input.value = value;
  fire(input, 'input');
};
const saveBody = () => {
  const write = calls.find((c) => (c.method === 'PUT' || c.method === 'POST') && c.url.startsWith('/api/automations'));
  assert.ok(write, 'the dialog saved');
  return write.body;
};

async function openEditor(auto) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg=${auto.id} />`, host);
  await sleep(30);
  return host;
}

test('the editor sends the check the form describes', async () => {
  mockApi({
    'GET /api/automations': { data: [CHECKED_AUTO], timezone: 'UTC' },
    'GET /api/chats': { data: [] },
    'PUT /api/automations/au_1': (call) => ({ ...call.body, id: 'au_1' }),
  });
  const host = await openEditor(CHECKED_AUTO);
  try {
    // The selects carry visible captions, not only accessible names.
    assert.ok(host.textContent.includes('Before each run'), 'the kind caption rendered');
    // A web-address check that matches a pattern.
    pick(host, 'Before each run', 'url');
    await sleep(30);
    assert.ok(host.textContent.includes('Run when'), 'the condition caption rendered');
    setInput(host, 'https://example.com/feed.xml', 'https://example.com/feed.xml');
    pick(host, 'Run when', 'match');
    await sleep(30);
    // The pattern goes out as typed: edge spaces are part of the regex.
    setInput(host, 'HTTP 5\\d\\d|ERROR', '  HTTP 5\\d\\d|ERROR  ');
    await sleep(30);
    fire(byText(host, 'button', 'Save'), 'click', { detail: 0 });
    await sleep(30);
    let body = saveBody();
    assert.deepEqual(body.check, { kind: 'url', target: 'https://example.com/feed.xml', when: 'match', pattern: '  HTTP 5\\d\\d|ERROR  ' });

    // Always run sends check: null.
    calls.length = 0;
    pick(host, 'Before each run', '');
    await sleep(30);
    fire(byText(host, 'button', 'Save'), 'click', { detail: 0 });
    await sleep(30);
    body = saveBody();
    assert.equal(body.check, null);
  } finally {
    render(null, host);
    host.remove();
  }
});

test('a TCP check and a non-cron schedule send their own check document', async () => {
  mockApi({
    'GET /api/automations': { data: [CHECKED_AUTO], timezone: 'UTC' },
    'GET /api/chats': { data: [] },
    'PUT /api/automations/au_1': (call) => ({ ...call.body, id: 'au_1' }),
  });
  const host = await openEditor(CHECKED_AUTO);
  try {
    pick(host, 'Before each run', 'tcp');
    await sleep(30);
    setInput(host, '127.0.0.1:5432', 'db.internal:5432');
    await sleep(30);
    fire(byText(host, 'button', 'Save'), 'click', { detail: 0 });
    await sleep(30);
    let body = saveBody();
    assert.deepEqual(body.check, { kind: 'tcp', target: 'db.internal:5432', when: 'change' });

    // Switching to Once keeps the entered values in the form but sends
    // check: null.
    calls.length = 0;
    fire(byText(host, 'button', 'Once'), 'click', { detail: 0 });
    await sleep(30);
    fire(byText(host, 'button', 'Save'), 'click', { detail: 0 });
    await sleep(30);
    body = saveBody();
    assert.equal(body.schedule, 'once');
    assert.equal(body.check, null);
  } finally {
    render(null, host);
    host.remove();
  }
});

test('changing the check kind clears the target, pattern, and condition', async () => {
  mockApi({
    'GET /api/automations': { data: [CHECKED_AUTO], timezone: 'UTC' },
    'GET /api/chats': { data: [] },
    'PUT /api/automations/au_1': (call) => ({ ...call.body, id: 'au_1' }),
  });
  const host = await openEditor(CHECKED_AUTO);
  try {
    pick(host, 'Before each run', 'url');
    await sleep(30);
    setInput(host, 'https://example.com/feed.xml', 'https://example.com/feed.xml');
    pick(host, 'Run when', 'match');
    await sleep(30);
    setInput(host, 'HTTP 5\\d\\d|ERROR', 'ERROR');
    await sleep(30);
    // Web address → Always run → TCP: nothing of the URL check may survive.
    pick(host, 'Before each run', '');
    await sleep(30);
    pick(host, 'Before each run', 'tcp');
    await sleep(30);
    fire(byText(host, 'button', 'Save'), 'click', { detail: 0 });
    await sleep(30);
    const body = saveBody();
    assert.deepEqual(body.check, { kind: 'tcp', target: '', when: 'change' });
  } finally {
    render(null, host);
    host.remove();
  }
});

test('the card reports each check state', async () => {
  const at = '2026-11-29T08:00:00Z';
  const base = { ...CHECKED_AUTO };
  const items = [
    { ...base, id: 'au_new', name: 'new one', check: { kind: 'url', target: 'https://x', when: 'change' }, checkState: { status: 'new' } },
    { ...base, id: 'au_idle', name: 'idle one', check: { kind: 'url', target: 'https://x', when: 'change' }, checkState: { status: 'idle', checkedAt: at } },
    { ...base, id: 'au_started', name: 'started one', check: { kind: 'tcp', target: 'h:1', when: 'fail' }, checkState: { status: 'started', checkedAt: at } },
    { ...base, id: 'au_broken', name: 'broken one', check: { kind: 'url', target: 'https://x', when: 'change' }, checkState: { status: 'broken', detail: 'dns lookup failed', checkedAt: at } },
  ];
  mockApi({ 'GET /api/automations': { data: items, timezone: 'UTC' }, 'GET /api/chats': { data: [] } });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg=${null} />`, host);
  try {
    await sleep(30);
    const text = host.textContent;
    assert.ok(text.includes('Check: not run yet'), text);
    assert.ok(text.includes('Check: nothing new'), text);
    assert.ok(text.includes('Check: started a run'), text);
    assert.ok(text.includes('Check could not look: dns lookup failed'), text);
    const broken = [...host.querySelectorAll('div')].filter((el) => el.textContent.includes('Check could not look'))
      .find((el) => el.className.includes('truncate'));
    assert.ok(broken, 'the broken check line rendered');
    assert.ok(broken.className.includes('text-warn'), 'the broken line warns');
    assert.equal(broken.getAttribute('title'), 'dns lookup failed', 'the full detail is the title');
  } finally {
    render(null, host);
    host.remove();
  }
});

// ---- the sandbox switch (#395) ----

const SANDBOX_AUTO = {
  id: 'au_sb', name: 'Boxed', prompt: 'Go.', providerId: 'gw', modelId: 'm-1',
  projectId: 'p_1', schedule: 'cron', cron: '0 9 * * *', timezone: 'UTC', thread: 'new',
  enabled: true, createdAt: '2026-11-29T00:00:00Z', updatedAt: '2026-11-29T00:00:00Z',
};
const sandboxSwitch = (host) => [...host.querySelectorAll('[role="switch"]')].find((b) => b.getAttribute('aria-label') === 'Run in a sandbox');
const sandboxApi = (sandbox, autos = [SANDBOX_AUTO]) => ({
  'GET /api/automations': { data: autos, timezone: 'UTC', sandbox },
  'GET /api/chats': { data: [] },
  'PUT /api/automations/au_sb': (call) => ({ ...call.body, id: 'au_sb' }),
});

test('a new automation shows the sandbox switch off, with its helper line', async () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="new" />`, host);
  try {
    await sleep(30);
    const sw = sandboxSwitch(host);
    assert.ok(sw, 'the form has the Run in a sandbox switch');
    assert.equal(sw.getAttribute('aria-checked'), 'false', 'the switch starts off');
    assert.equal(sw.getAttribute('disabled') !== null, true, 'no project yet — the switch waits');
    assert.ok(host.textContent.includes('Commands and file tools reach only this project'), 'the helper line renders');
    assert.ok(!host.textContent.includes('Suggested here'), 'the webhook hint waits for a webhook schedule');
    assert.ok(host.textContent.includes('Pick a project first'), 'the block reason names the missing project');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('the webhook hint offers the sandbox only while the switch is off', async () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg="new" />`, host);
  try {
    await sleep(30);
    fire(byText(host, 'button', 'Webhook'), 'click', { detail: 0 });
    await sleep(30);
    assert.ok(host.textContent.includes('Suggested here: a webhook brings in text from outside.'), 'the webhook hint shows');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('the switch disables with the reason for each impossible shape', async () => {
  // Agent runtime: the sandbox cannot cover it.
  mockApi(sandboxApi({ available: true }, [{ ...SANDBOX_AUTO, id: 'au_agent', agentId: 'devin', providerId: '', modelId: 'm' }]));
  let host = await openEditor({ ...SANDBOX_AUTO, id: 'au_agent' });
  try {
    const sw = sandboxSwitch(host);
    assert.equal(sw.getAttribute('disabled') !== null, true, 'agent runtime disables the switch');
    assert.ok(host.textContent.includes('agent runs its own tools'), 'the reason names the runtime');
  } finally { render(null, host); host.remove(); }

  // Harness runtime without a project.
  mockApi(sandboxApi({ available: true }, [{ ...SANDBOX_AUTO, id: 'au_noproj', projectId: '' }]));
  host = await openEditor({ ...SANDBOX_AUTO, id: 'au_noproj' });
  try {
    const sw = sandboxSwitch(host);
    assert.equal(sw.getAttribute('disabled') !== null, true, 'no project disables the switch');
    assert.ok(host.textContent.includes('Pick a project first'), 'the reason names the project');
  } finally { render(null, host); host.remove(); }

  // A host that cannot confine: the server's reason shows.
  mockApi(sandboxApi({ available: false, reason: 'no landlock on this kernel' }, [SANDBOX_AUTO]));
  host = await openEditor(SANDBOX_AUTO);
  try {
    const sw = sandboxSwitch(host);
    assert.equal(sw.getAttribute('disabled') !== null, true, 'an unavailable host disables the switch');
    assert.ok(host.textContent.includes('no landlock on this kernel'), "the server's reason shows");
  } finally { render(null, host); host.remove(); }
});

test('a stored sandboxed automation keeps its switch so it can be turned off', async () => {
  mockApi(sandboxApi({ available: false, reason: 'no landlock on this kernel' }, [{ ...SANDBOX_AUTO, sandboxed: true }]));
  const host = await openEditor({ ...SANDBOX_AUTO, sandboxed: true });
  try {
    const sw = sandboxSwitch(host);
    assert.equal(sw.getAttribute('aria-checked'), 'true', 'the stored mark shows on');
    assert.equal(sw.getAttribute('disabled'), null, 'the owner can still turn it off');
    assert.ok(host.textContent.includes('no landlock on this kernel'), 'the reason still shows');
  } finally { render(null, host); host.remove(); }
});

test('the save body carries sandboxed and the chain warning names an unconfined next', async () => {
  const nextAuto = { ...SANDBOX_AUTO, id: 'au_next', name: 'Plain next', sandboxed: false };
  const self = { ...SANDBOX_AUTO, sandboxed: true, next: 'au_next' };
  mockApi(sandboxApi({ available: true }, [self, nextAuto]));
  const host = await openEditor(self);
  try {
    assert.ok(host.textContent.includes('The next automation is not sandboxed and will receive this one'), 'the chain warning shows');
    const sw = sandboxSwitch(host);
    fire(sw, 'click', { detail: 0 });
    await sleep(30);
    fire(byText(host, 'button', 'Save'), 'click', { detail: 0 });
    await sleep(30);
    assert.equal(saveBody().sandboxed, false, 'turning the switch off saves false');
  } finally { render(null, host); host.remove(); }
});

// ---- resource.changed freshness ----
// The list subscribes to the registry: a notice or a reconnect re-reads
// quietly; the interval that used to poll is gone.

const AUTO = {
  id: 'au_1', name: 'Morning', prompt: 'Summarize the night.', agentId: 'devin', modelId: '',
  providerId: '', fusionId: '', schedule: 'cron', cron: '0 9 * * *', timezone: 'UTC', events: [],
  thread: 'new', projectId: '', notify: null, next: '', gate: { when: 'always' }, quiet: false,
  sandboxed: false, check: null, enabled: true, expired: false,
  nextRunAt: '2026-11-30T09:00:00Z', lastRun: null,
  createdAt: '2026-11-29T00:00:00Z', updatedAt: '2026-11-29T00:00:00Z',
};

const until = async (ok, message, ms = 2500) => {
  const end = Date.now() + ms;
  for (;;) {
    const v = ok();
    if (v) return v;
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

test('a resource notice and a wake re-read the list; nothing polls', async () => {
  mockApi({
    'GET /api/automations': { data: [AUTO], timezone: 'UTC' },
    'GET /api/chats': { data: [] },
    'GET /api/agents/devin/models': { status: 'known', data: MODELS },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} />`, host);
  try {
    await until(() => host.textContent.includes('Morning'), 'the automation row did not render');
    const reads = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/automations').length;
    const before = reads();
    resourceChanged({ kind: 'automation', id: 'au_1' });
    await until(() => reads() === before + 1, 'the notice did not re-read the list', 3000);
    revalidateResources();
    await until(() => reads() === before + 2, 'the wake did not re-read the list', 3000);
    await sleep(400);
    assert.equal(reads(), before + 2, 'the list kept polling without a notice');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('History keeps its rows when a notice-triggered read fails', async () => {
  const RUN = {
    id: 'run_1', automationId: 'au_1', scheduledAt: '2026-11-30T09:00:00Z',
    startedAt: '2026-11-30T09:00:01Z', endedAt: '2026-11-30T09:00:31Z',
    conversationId: 'c_1', event: '', status: 'completed', note: '', quiet: false,
    skipped: false, finalHash: '', causeRunId: '', nextRunId: '',
  };
  let failRuns = false;
  mockApi({
    // The runs route must precede the list route: both share the prefix.
    'GET /api/automations/au_1/runs': () => (failRuns ? [500, { code: 'internal', detail: 'runs broke' }] : { data: [RUN] }),
    'GET /api/automations': { data: [AUTO], timezone: 'UTC' },
    'GET /api/chats': { data: [] },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} />`, host);
  try {
    await until(() => host.textContent.includes('Morning'), 'the automation row did not render');
    const historyBtn = byText(host, 'button', 'History');
    assert.ok(historyBtn, 'the card has no History button');
    historyBtn.click();
    await sleep(30);
    await until(() => host.textContent.includes('completed'), 'the run row did not render');
    const runsReads = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/automations/au_1/runs').length;
    const before = runsReads();
    failRuns = true;
    resourceChanged({ kind: 'automation', id: 'au_1' });
    await until(() => runsReads() === before + 1, 'the notice did not re-read the runs', 3000);
    await sleep(50);
    assert.ok(host.textContent.includes('completed'), 'the failed read dropped the run rows');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('a failed quiet read during the first load still lands an error', async () => {
  let releaseInitial;
  const initial = new Promise((r) => { releaseInitial = r; });
  let listCalls = 0;
  mockApi({
    'GET /api/automations': () => {
      listCalls += 1;
      return listCalls === 1
        ? initial.then(() => ({ data: [AUTO], timezone: 'UTC' }))
        : [500, { code: 'internal', detail: 'list broke' }];
    },
    'GET /api/chats': { data: [] },
    'GET /api/agents/devin/models': { status: 'known', data: MODELS },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} />`, host);
  try {
    await sleep(20);
    assert.equal(listCalls, 1, 'the first read is still in flight');
    // A notice supersedes the gated first read with a quiet one that fails;
    // the stale first answer must not resurrect the spinner.
    resourceChanged({ kind: 'automation', id: 'au_1' });
    await until(() => listCalls === 2, 'the notice did not re-read the list', 3000);
    releaseInitial();
    await until(() => host.textContent.includes('Could not load automations'), 'the failed quiet read left the page loading', 3000);
  } finally {
    render(null, host);
    host.remove();
  }
});
