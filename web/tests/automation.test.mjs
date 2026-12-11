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
import { Automations } from '../components/automations.js';

const MODELS = [
  { id: 'swe-2-1-medium', name: 'SWE-2.1', current: true },
  { id: 'swe-2-high', name: 'SWE-2', current: false },
];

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
