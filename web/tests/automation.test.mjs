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
