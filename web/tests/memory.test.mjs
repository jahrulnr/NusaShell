// The Memory page's reset flow against the documented contract: stubbed
// fetch, the danger action under both tabs, the scope choice, and the
// three outcomes — confirmed, refused, unknown.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { ApiError } from '../lib/api.js';
import { dismissToast, state } from '../lib/store.js';
import { Memory } from '../components/memory.js';
import {
  RESET_NO_PROJECTS, RESET_UNKNOWN, resetBody, resetCountsLine, resetFailure, resetNotice, resetUnknown,
} from '../lib/memory.js';

installDOM();

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  for (;;) {
    const v = ok();
    if (v) return v;
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const resetButton = (root) => [...root.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Reset memories');
const enabled = (el) => (el && !el.hasAttribute('disabled') ? el : null);
const dialogButton = (text) => [...doc.querySelectorAll('dialog')].filter((d) => d.open)
  .flatMap((d) => [...d.querySelectorAll('button')]).find((el) => el.textContent.trim() === text);
const dialogText = () => [...doc.querySelectorAll('dialog')].filter((d) => d.open).map((d) => d.textContent).join('\n');
// confirmReset waits for the dialog's confirm to be usable, then clicks.
const confirmReset = async () => {
  const b = await until(() => { const el = dialogButton('Reset'); return el && !el.hasAttribute('disabled') ? el : null; }, 'confirm never enabled');
  b.click();
};

const summary = (over = {}) => ({ memories: 3, suggestions: 2, projects: [{ id: 'p1', name: 'Alpha', memories: 2, suggestions: 1 }], ...over });

// The reset-summary route must precede the list route: its path extends
// '/api/memories', and mockApi answers the first prefix that matches.
const memoryApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  'GET /api/memories/reset-summary': summary(),
  'GET /api/memories': { data: [], page: { total: 0, hasMore: false } },
  'GET /api/memory-suggestions': { data: [], pending: 0 },
  ...table,
});

let host;

beforeEach(() => {
  doc.body.textContent = '';
  state.projects = { items: [{ id: 'p1', name: 'Alpha', folders: ['/w/a'] }], status: 'ready', error: null };
  state.convs = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

afterEach(() => {
  if (host) render(null, host);
  host = null;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

function mount(arg) {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Memory} arg=${arg} />`, host);
  return host;
}

// openReset clicks the danger action and waits for the dialog's counts —
// the confirm stays disabled until the summary is in.
async function openReset(readyText) {
  const btn = await until(() => enabled(resetButton(host)), 'reset action never enabled');
  btn.click();
  await until(() => dialogButton('Reset') && (!readyText || dialogText().includes(readyText)), 'dialog did not open with counts');
}

test('the helpers name counts, scopes, and outcomes', () => {
  assert.equal(resetCountsLine({ memories: 2, suggestions: 1 }), '2 memories and 1 suggestion');
  assert.equal(resetCountsLine({ memories: 1, suggestions: 0 }), '1 memory and 0 suggestions');
  assert.match(resetBody('all', '', '3 memories and 2 suggestions'), /3 memories and 2 suggestions in every scope/);
  assert.ok(resetBody('all', '', '3 memories and 2 suggestions').endsWith('The deleted memories and suggestions cannot be restored.'));
  assert.match(resetBody('project', 'Alpha', '2 memories and 1 suggestion'), /belonging to Alpha/);
  assert.ok(resetBody('project', 'Alpha', '2 memories and 1 suggestion').endsWith('The deleted memories and suggestions cannot be restored.'));
  assert.equal(resetUnknown(new ApiError(0, 'network', 'down')), true);
  assert.equal(resetUnknown(new ApiError(0, 'timeout', 'slow')), true);
  assert.equal(resetUnknown(new ApiError(502, 'bad_gateway', 'gw')), true);
  assert.equal(resetUnknown(new ApiError(502, 'upstream', 'gw', true)), false);
  assert.equal(resetUnknown(new ApiError(400, 'invalid', 'no')), false);
  assert.equal(resetFailure(new ApiError(0, 'network', 'down')).kind, 'unknown');
  assert.equal(resetFailure(new ApiError(404, 'not_found', 'gone')).kind, 'refused');
  assert.equal(resetNotice({ scope: 'all', memoriesRemoved: 3, suggestionsCleared: 1 }), 'Reset all memory: 3 memories and 1 suggestion removed.');
  assert.equal(resetNotice({ scope: 'project:p1', memoriesRemoved: 1, suggestionsCleared: 0 }, 'Alpha'), 'Reset Alpha: 1 memory and 0 suggestions removed.');
});

test('the action waits for a ready, non-empty summary', async () => {
  memoryApi({ 'GET /api/memories/reset-summary': summary({ memories: 0, suggestions: 0, projects: [] }) });
  mount('settings');
  const btn = await until(() => resetButton(host), 'reset action missing');
  await until(() => btn.hasAttribute('disabled'), 'action not disabled on empty summary');
});

test('a failed summary read retries inline', async () => {
  let fail = true;
  memoryApi({ 'GET /api/memories/reset-summary': () => (fail ? [500, { code: 'internal', detail: 'db gone' }] : summary()) });
  mount('settings');
  const retry = await until(() => [...host.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Retry'), 'no inline retry');
  assert.ok(resetButton(host).hasAttribute('disabled'), 'action enabled on a failed summary');
  fail = false;
  retry.click();
  await until(() => enabled(resetButton(host)), 'retry did not recover the action');
});

test('reset everything asks once, then reloads', async () => {
  let deleted = null;
  memoryApi({
    'DELETE /api/memories': (call) => {
      deleted = call.url;
      return { scope: 'all', memoriesRemoved: 3, suggestionsCleared: 2 };
    },
  });
  mount('settings');
  await openReset('belonging to Alpha');
  // The default is the narrow choice: this project, with its counts — the
  // option text lives in slim-select's data, not the DOM.
  const select = [...doc.querySelectorAll('dialog')].filter((d) => d.open)
    .flatMap((d) => [...d.querySelectorAll('select')])[0];
  assert.deepEqual(select._slim.data.map((o) => o.text), ['Alpha — 2 memories and 1 suggestion']);
  dialogButton('Everything (all scopes)').click();
  await until(() => dialogText().includes('3 memories and 2 suggestions in every scope'), 'all-scope totals missing');
  const before = calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/memories')).length;
  await confirmReset();
  await until(() => deleted !== null, 'reset was not sent');
  assert.equal(deleted, '/api/memories?scope=all');
  await until(() => state.toasts[0]?.message.includes('Reset all memory'), 'no toast');
  await until(() => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/memories')).length > before, 'lists did not reload');
});

test('a suggestion-only project can be reset without widening the scope', async () => {
  let deleted = null;
  memoryApi({
    'GET /api/memories/reset-summary': summary({ memories: 0, suggestions: 1, projects: [{ id: 'p1', name: 'Alpha', memories: 0, suggestions: 1 }] }),
    'DELETE /api/memories': (call) => {
      deleted = call.url;
      return { scope: 'project:p1', memoriesRemoved: 0, suggestionsCleared: 1 };
    },
  });
  mount('settings');
  await openReset('0 memories and 1 suggestion belonging to Alpha');
  // The project branch stays the narrow choice: its option names the
  // suggestion-only counts, and the body says what it deletes.
  const select = [...doc.querySelectorAll('dialog')].filter((d) => d.open)
    .flatMap((d) => [...d.querySelectorAll('select')])[0];
  assert.deepEqual(select._slim.data.map((o) => o.text), ['Alpha — 0 memories and 1 suggestion']);
  await confirmReset();
  await until(() => deleted !== null, 'reset was not sent');
  assert.equal(deleted, '/api/memories?scope=project&project=p1');
  await until(() => state.toasts[0]?.message.includes('Reset Alpha: 0 memories and 1 suggestion removed.'), 'no toast');
});

test('a refused reset keeps the dialog and its sentence', async () => {
  memoryApi({ 'DELETE /api/memories': [404, { code: 'not_found', detail: 'project p1 is gone' }] });
  mount('settings');
  await openReset('belonging to Alpha');
  await confirmReset();
  await until(() => dialogText().includes('project p1 is gone'), 'refusal not shown');
  assert.ok(dialogButton('Reset'), 'dialog closed on a refusal');
});

test('an unanswered reset offers a reload, never a replay', async () => {
  // A gateway's 502 is no answer: the reset may have landed.
  memoryApi({ 'DELETE /api/memories': [502, { title: 'Bad Gateway' }] });
  mount('settings');
  await openReset('belonging to Alpha');
  await confirmReset();
  await until(() => dialogText().includes(RESET_UNKNOWN), 'unknown outcome not shown');
  assert.equal(calls.filter((c) => c.method === 'DELETE').length, 1, 'reset was replayed');
  // The outcome is unknown: the confirm cannot fire again and the scope
  // inputs are frozen until the owner reloads or cancels.
  assert.ok(dialogButton('Reset').hasAttribute('disabled'), 'confirm stayed enabled after an unknown outcome');
  assert.ok(dialogButton('Everything (all scopes)').hasAttribute('disabled'), 'scope choice not frozen');
  dialogButton('Reload lists').click();
  await until(() => !dialogButton('Reset'), 'dialog still open after reload');
});

test('with no eligible project, everything takes an explicit choice', async () => {
  // Projects exist but hold nothing: the summary lists none, so the
  // project branch explains itself and everything waits for a click.
  let deleted = null;
  memoryApi({
    'GET /api/memories/reset-summary': summary({ memories: 0, suggestions: 1, projects: [] }),
    'DELETE /api/memories': (call) => { deleted = call.url; return { scope: 'all', memoriesRemoved: 0, suggestionsCleared: 1 }; },
  });
  mount('settings');
  await openReset(RESET_NO_PROJECTS);
  assert.ok(dialogButton('This project'), 'project branch missing');
  assert.ok(dialogButton('Everything (all scopes)'), 'all branch missing');
  assert.ok(dialogButton('Reset').hasAttribute('disabled'), 'confirm enabled with no eligible project');
  dialogButton('Everything (all scopes)').click();
  await until(() => dialogText().includes('0 memories and 1 suggestion in every scope'), 'all totals wrong');
  await confirmReset();
  await until(() => deleted !== null, 'reset was not sent');
  assert.equal(deleted, '/api/memories?scope=all');
});

test('a project that leaves the summary cannot be confirmed', async () => {
  // The strip reads the summary with Alpha in it; the dialog's own read
  // finds the project gone, so the confirm stays off until another is
  // picked.
  let current = summary();
  memoryApi({ 'GET /api/memories/reset-summary': () => current });
  mount('settings');
  const btn = await until(() => enabled(resetButton(host)), 'reset action never enabled');
  current = summary({ memories: 1, suggestions: 0, projects: [] });
  btn.click();
  await until(() => dialogText().includes(RESET_NO_PROJECTS), 'gone-project message missing');
  assert.ok(dialogButton('Reset').hasAttribute('disabled'), 'confirm stayed enabled for a gone project');
});

// The rerank switch writes the same single-key settings path the Models
// page's backfill switch uses: it shows memory.rerank, each flip sends
// PATCH /api/settings { values: { 'memory.rerank': <bool> } }, and the
// answered document is what the switch keeps showing.
test('the rerank switch writes memory.rerank on and off', async () => {
  const settings = { memory: { enabled: 'on', rerank: false }, models: { rerank: { provider: 'p', model: 'm' } } };
  memoryApi({
    'GET /api/settings': settings,
    'PATCH /api/settings': (call) => [200, { memory: { ...settings.memory, rerank: call.body.values['memory.rerank'] }, models: settings.models }],
  });
  mount('settings');
  // The shim's selector splitter is whitespace-naive: a quoted aria-label
  // with spaces never matches, so the switch is found by role + label read.
  const rerank = () => [...host.querySelectorAll('[role="switch"]')]
    .find((el) => el.getAttribute('aria-label') === 'Rerank memory search') ?? null;
  const switchEl = await until(() => rerank(), 'the rerank switch did not render');
  assert.equal(switchEl.getAttribute('aria-checked'), 'false', 'the switch did not show the stored off');

  rerank().click();
  await until(() => calls.some((c) => c.method === 'PATCH' && c.url === '/api/settings'), 'the on write never ran');
  assert.deepEqual(calls.find((c) => c.method === 'PATCH').body, { values: { 'memory.rerank': true } });
  await until(() => rerank()?.getAttribute('aria-checked') === 'true', 'the switch did not take the on answer');
  await until(() => !rerank()?.hasAttribute('disabled'), 'the switch stayed busy after the save');

  rerank().click();
  await until(() => calls.filter((c) => c.method === 'PATCH').length === 2, 'the off write never ran');
  assert.deepEqual(calls.at(-1).body, { values: { 'memory.rerank': false } });
  await until(() => rerank()?.getAttribute('aria-checked') === 'false', 'the switch did not take the off answer');
});

// ---- tabs, the off notice, and the settings switches ----

const memoryTabs = () => [...doc.querySelectorAll('a[role="tab"]')];
const selectedTab = () => memoryTabs().find((el) => el.getAttribute('aria-selected') === 'true');
const switchEl = (label) => [...host.querySelectorAll('[role="switch"]')]
  .find((el) => el.getAttribute('aria-label') === label) ?? null;

test('each route arg opens its tab, and an unknown arg opens Memories', async () => {
  memoryApi();
  for (const [arg, label] of [['suggested', 'Suggested'], ['short', 'Short'], ['settings', 'Settings'], ['bogus', 'Memories'], [undefined, 'Memories']]) {
    if (host) { render(null, host); host = null; }
    mount(arg);
    await until(() => selectedTab()?.textContent.trim().startsWith(label), `arg ${arg} did not select ${label}`);
  }
});

test('the Suggested tab carries the pending count as a badge', async () => {
  memoryApi({ 'GET /api/memory-suggestions': { data: [], page: { total: 3, hasMore: false }, pending: 3 } });
  mount();
  const tab = await until(() => memoryTabs().find((el) => el.textContent.includes('Suggested') && el.textContent.includes('3')), 'the pending badge is missing');
  assert.ok(tab, 'no Suggested tab with a count');
});

test('the off notice shows on the list tabs only while memory is off', async () => {
  const offSettings = { memory: { enabled: 'off' }, models: {} };
  memoryApi({ 'GET /api/settings': offSettings });
  for (const arg of [undefined, 'suggested']) {
    if (host) { render(null, host); host = null; }
    mount(arg);
    await until(() => doc.body.textContent.includes('Memory is off, so threads do not read or save any of this.'), `arg ${arg} lost the off notice`);
    const link = [...doc.querySelectorAll('a')].find((el) => el.textContent.trim() === 'Turn it on');
    assert.equal(link?.getAttribute('href'), '#/settings/memory/settings', 'the off notice lost its link');
  }
  if (host) { render(null, host); host = null; }
  mount('settings');
  await sleep(30);
  assert.equal(doc.body.textContent.includes('Memory is off, so threads'), false, 'the settings tab grew the off notice');

  // On again: no notice on the list tabs.
  if (host) { render(null, host); host = null; }
  memoryApi({ 'GET /api/settings': { memory: { enabled: 'on' }, models: {} } });
  mount();
  await until(() => calls.some((c) => c.method === 'GET' && c.url === '/api/settings'), 'the settings read did not run');
  await sleep(30);
  assert.equal(doc.body.textContent.includes('Memory is off, so threads'), false, 'the notice stayed while memory was on');
});

// The three switches write the same single-key settings path: each flip
// sends PATCH /api/settings { values: { <key>: <value> } } and the answered
// document is what the switch keeps showing.
test('the settings switches write memory.enabled, memory.consolidation, and memory.rerank', async () => {
  let doc1 = { memory: { enabled: 'on', consolidation: 'suggest', rerank: false }, models: { utility: { model: 'u' }, rerank: { provider: 'p', model: 'm' } } };
  memoryApi({
    'GET /api/settings': () => doc1,
    'PATCH /api/settings': (call) => {
      const [k, v] = Object.entries(call.body.values)[0];
      doc1 = { ...doc1, memory: { ...doc1.memory, [k.replace('memory.', '')]: v } };
      return doc1;
    },
  });
  mount('settings');
  await until(() => switchEl('Use memory'), 'the switches did not render');
  assert.equal(switchEl('Suggest memories after compaction')?.getAttribute('aria-checked'), 'true');
  assert.equal(switchEl('Rerank memory search')?.getAttribute('aria-checked'), 'false');

  switchEl('Suggest memories after compaction').click();
  await until(() => calls.some((c) => c.method === 'PATCH'), 'the consolidation write never ran');
  assert.deepEqual(calls.find((c) => c.method === 'PATCH').body, { values: { 'memory.consolidation': 'off' } });
  await until(() => switchEl('Suggest memories after compaction')?.getAttribute('aria-checked') === 'false', 'the suggest switch did not take the answer');

  switchEl('Rerank memory search').click();
  await until(() => calls.filter((c) => c.method === 'PATCH').length === 2, 'the rerank write never ran');
  assert.deepEqual(calls.at(-1).body, { values: { 'memory.rerank': true } });
  await until(() => switchEl('Rerank memory search')?.getAttribute('aria-checked') === 'true', 'the rerank switch did not take the answer');

  // Off hides the two dependent switches; the master switch stays.
  switchEl('Use memory').click();
  await until(() => calls.filter((c) => c.method === 'PATCH').length === 3, 'the enabled write never ran');
  assert.deepEqual(calls.at(-1).body, { values: { 'memory.enabled': 'off' } });
  await until(() => switchEl('Suggest memories after compaction') === null, 'the suggest switch stayed while memory was off');
  assert.equal(switchEl('Rerank memory search'), null, 'the rerank switch stayed while memory was off');
  assert.ok(switchEl('Use memory'), 'the master switch left with the others');
  assert.equal(switchEl('Use memory').getAttribute('aria-checked'), 'false');
});

test('a refused switch write leaves the switch where it was', async () => {
  memoryApi({
    'GET /api/settings': { memory: { enabled: 'on', consolidation: 'suggest', rerank: false }, models: { utility: { model: 'u' }, rerank: { provider: 'p', model: 'm' } } },
    'PATCH /api/settings': [400, { code: 'invalid_argument', detail: 'memory.rerank' }],
  });
  mount('settings');
  await until(() => switchEl('Rerank memory search'), 'the rerank switch did not render');
  switchEl('Rerank memory search').click();
  await until(() => calls.some((c) => c.method === 'PATCH'), 'the write never ran');
  await until(() => state.toasts.some((t) => t.kind === 'error'), 'the refusal was not toasted');
  assert.equal(switchEl('Rerank memory search')?.getAttribute('aria-checked'), 'false', 'the switch took a write the server refused');
});

test('a failed settings read shows Retry and keeps the switches away', async () => {
  let fail = true;
  memoryApi({ 'GET /api/settings': () => (fail ? [500, { code: 'internal', detail: 'settings down' }] : { memory: { enabled: 'on' }, models: {} }) });
  mount('settings');
  await until(() => doc.body.textContent.includes('Could not read the memory settings'), 'the read failure did not render');
  assert.equal(switchEl('Use memory'), null, 'a switch rendered over a failed read');
  const retry = [...host.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Retry');
  assert.ok(retry, 'the retry is missing');
  fail = false;
  retry.click();
  await until(() => switchEl('Use memory'), 'the retry did not load the switches');
});
