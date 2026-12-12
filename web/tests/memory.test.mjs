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

const mem = { id: 'm1', scope: 'global', type: 'user', name: 'editor', description: 'Owner uses Helix', body: 'b',
  source: 'owner', status: 'active', freshness: 'fresh', recalls: 0,
  createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z', verifiedAt: '2026-01-01T00:00:00Z' };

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

function mount() {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Memory} />`, host);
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
  mount();
  const btn = await until(() => resetButton(host), 'reset action missing');
  await until(() => btn.hasAttribute('disabled'), 'action not disabled on empty summary');
});

test('a failed summary read retries inline', async () => {
  let fail = true;
  memoryApi({ 'GET /api/memories/reset-summary': () => (fail ? [500, { code: 'internal', detail: 'db gone' }] : summary()) });
  mount();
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
  mount();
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
  mount();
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
  mount();
  await openReset('belonging to Alpha');
  await confirmReset();
  await until(() => dialogText().includes('project p1 is gone'), 'refusal not shown');
  assert.ok(dialogButton('Reset'), 'dialog closed on a refusal');
});

test('an unanswered reset offers a reload, never a replay', async () => {
  // A gateway's 502 is no answer: the reset may have landed.
  memoryApi({ 'DELETE /api/memories': [502, { title: 'Bad Gateway' }] });
  mount();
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
  mount();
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
  // The summary re-reads after an in-page change; the chosen project is
  // gone from it, so the confirm stays off until another is picked.
  let current = summary();
  memoryApi({
    'GET /api/memories/reset-summary': () => current,
    'GET /api/memories': { data: [mem], page: { total: 1, hasMore: false } },
    'POST /api/memories/m1/actions': {},
  });
  mount();
  await openReset('belonging to Alpha');
  current = summary({ memories: 1, suggestions: 0, projects: [] });
  const row = await until(() => [...host.querySelectorAll('button')].find((el) => el.textContent.includes('editor')), 'memory row missing');
  row.click();
  const forget = await until(() => [...host.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Forget'), 'forget missing');
  forget.click();
  await until(() => dialogText().includes(RESET_NO_PROJECTS), 'gone-project message missing');
  assert.ok(dialogButton('Reset').hasAttribute('disabled'), 'confirm stayed enabled for a gone project');
});
