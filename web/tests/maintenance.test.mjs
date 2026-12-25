// The nightly pass's status line in Settings → Memory: the copy for every
// state the contract sends, and Run now's refetches — against the
// documented maintenance routes.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
installDOM();
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { Memory } from '../components/memory.js';
import { maintenanceLine, maintenanceTime } from '../lib/memory.js';
import { dismissToast, state } from '../lib/store.js';

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  for (;;) {
    const v = ok();
    if (v) return v;
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const memoryApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  'GET /api/memories/reset-summary': { memories: 0, suggestions: 0, projects: [] },
  'GET /api/memories': { data: [], page: { total: 0, hasMore: false } },
  'GET /api/memory-suggestions': { data: [], pending: 0 },
  'GET /api/memory/maintenance': { at: '03:00', lastRunAt: 0, lastRunStatus: 'never', lastRunError: '', nextRunAt: 0 },
  ...table,
});
const maintGets = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/memory/maintenance').length;
const runButton = (host) => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Run now');

let host;
function mount() {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Memory} arg="settings" />`, host);
  return host;
}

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

test('the status copy names every state the contract sends', () => {
  assert.equal(maintenanceLine({ at: 'off', lastRunStatus: 'ok', lastRunAt: 1, nextRunAt: 0 }), 'Nightly run is off');
  assert.equal(maintenanceLine({ at: '03:00', lastRunStatus: 'never', lastRunAt: 0, nextRunAt: 0 }), 'Has not run yet');
  assert.equal(maintenanceLine({ at: '03:00', lastRunStatus: 'skipped', lastRunAt: 0, nextRunAt: 0 }),
    'Skipped: memory is off or no utility model is set.');
  assert.equal(maintenanceLine({ at: '03:00', lastRunStatus: 'failed', lastRunError: 'model refused', nextRunAt: 0 }),
    'Failed: model refused');
  const ok = { at: '03:00', lastRunStatus: 'ok', lastRunAt: 1700000000000, nextRunAt: 0 };
  assert.equal(maintenanceLine(ok), `Last run ${maintenanceTime(1700000000000)}`);
  assert.equal(maintenanceLine({ ...ok, nextRunAt: 1700086400000 }),
    `Last run ${maintenanceTime(1700000000000)} · Next run ${maintenanceTime(1700086400000)}`);
  assert.equal(maintenanceLine({ at: '03:00', lastRunStatus: 'never', lastRunAt: 0, nextRunAt: 1700086400000 }),
    `Has not run yet · Next run ${maintenanceTime(1700086400000)}`);
});

test('the line reads the pass state, and Run now refetches after the run', async () => {
  let maint = { at: '03:00', lastRunAt: 0, lastRunStatus: 'never', lastRunError: '', nextRunAt: 0 };
  memoryApi({
    'GET /api/memory/maintenance': () => maint,
    'POST /api/memory/maintenance/run': [202, null],
  });
  mount();
  await until(() => host.textContent.includes('Has not run yet'), 'the never state did not render');
  const btn = await until(() => runButton(host), 'Run now missing');
  const before = maintGets();
  btn.click();
  await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/memory/maintenance/run'), 'Run now did not POST');
  maint = { at: '03:00', lastRunAt: 1700000000000, lastRunStatus: 'ok', lastRunError: '', nextRunAt: 1700086400000 };
  await sleep(2100);
  await until(() => host.textContent.includes('Last run'), 'the scheduled refetch did not land');
  assert.ok(maintGets() > before, 'no maintenance refetch after Run now');
  render(null, host);
});

test('a 409 on Run now refetches the status once', async () => {
  memoryApi({
    'GET /api/memory/maintenance': { at: '03:00', lastRunStatus: 'ok', lastRunAt: 1700000000000, lastRunError: '', nextRunAt: 0 },
    'POST /api/memory/maintenance/run': [409, { code: 'conflict', detail: 'the memory pass is already running' }],
  });
  mount();
  await until(() => host.textContent.includes('Last run'), 'the status line did not render');
  const before = maintGets();
  runButton(host).click();
  await until(() => maintGets() > before, 'the 409 did not refetch');
  render(null, host);
});

test('an off schedule says so, hides the next run, and keeps Run now', async () => {
  memoryApi({ 'GET /api/memory/maintenance': { at: 'off', lastRunStatus: 'ok', lastRunAt: 1700000000000, lastRunError: '', nextRunAt: 0 } });
  mount();
  await until(() => host.textContent.includes('Nightly run is off'), 'the off state did not render');
  assert.ok(!host.textContent.includes('Next run'), 'an off schedule shows no next run');
  assert.ok(runButton(host), 'Run now stays on an off schedule');
  render(null, host);
});
