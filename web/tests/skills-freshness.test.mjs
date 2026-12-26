// #439 chapter C: the Skills page follows skill/plugin/setting notices —
// the catalog re-reads its head quietly in place, an open detail keeps its
// document (the skeleton is first-load only), the change list survives a
// failed quiet read, and an open revert sheet keeps its draft.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
import { flushPagedCache } from './growth.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { ConfirmHost } from '../components/ui.js';
import { Skills } from '../components/skills.js';
import { resetSkillsRoute } from '../lib/skills.js';
import { resourceChanged } from '../lib/freshness.js';

installDOM();
globalThis.innerHeight = 800;
globalThis.innerWidth = 1280;

const until = async (ok, message, ms = 3500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const button = (root, text) => [...root.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const rowOf = (name) => [...doc.querySelectorAll('[data-windowed-row]')].find((el) => el.dataset.key === name);

const skill = (over = {}) => ({
  name: 'release-notes',
  description: 'Use when writing release notes',
  source: 'nusashell',
  group: 'learned',
  path: '/data/skills/release-notes/SKILL.md',
  level: 'agent',
  tracked: true,
  changed: false,
  changedCause: '',
  ...over,
});
const detail = (over = {}) => ({
  name: 'release-notes',
  description: 'Use when writing release notes',
  source: 'nusashell',
  group: 'learned',
  digest: 'd1',
  level: 'agent',
  command: false,
  body: '',
  frontmatter: [],
  tree: [],
  truncated: false,
  ...over,
});
const page = (items) => ({
  data: items,
  total: items.length,
  catalog: items.length,
  counts: { learned: items.filter((r) => r.group === 'learned').length },
  offset: 0,
  limit: 100,
  diagnostics: [],
});
const change = (over = {}) => ({
  id: 'sprop_patch',
  op: 'patch',
  kind: 'method',
  skill: 'release-notes',
  description: 'Use when writing release notes',
  tool: '',
  reason: 'the owner corrected the order',
  evidence: { kind: 'quote', quote: 'group them by area', date: null },
  status: 'applied',
  appliedAt: '2026-12-09T10:00:00Z',
  revertedAt: null,
  revertReason: '',
  revertable: true,
  revertBlock: '',
  ...over,
});

// live is the server side a test rewrites between reads: rows for the
// catalog, doc for the detail, changes for the list. The detail route
// precedes the catalog path so the prefix match lands on it, and every
// answer carries the envelope api.* unwraps.
const liveApi = (live) => ({
  'GET /api/skills/release-notes': () => (live.docFail ? [500, { code: 'x', detail: 'detail down' }] : { data: live.doc }),
  'GET /api/skill-changes': () => (live.changesFail ? [500, { code: 'x', detail: 'changes down' }] : { data: live.changes }),
  'GET /api/skills': () => page(live.rows),
  'GET /api/settings': {},
});

let host = null;
const mount = (arg = 'browse') => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Skills} arg=${arg} /><${ConfirmHost} />`, host);
  return host;
};
const unmount = () => { if (host) { render(null, host); host.remove(); host = null; } };

const pickSkill = async (name) => {
  await until(() => rowOf(name), `${name} did not render`);
  rowOf(name).querySelector('button').click();
};
const listCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/skills?'));
const changeCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/skill-changes'));
const changesSection = () => [...doc.querySelectorAll('section')].find((el) => el.getAttribute('aria-label') === 'Changes the loop made');
const changeRow = (title) => [...(changesSection()?.querySelectorAll('li') || [])].find((el) => el.textContent.includes(title));

let proto;
beforeEach(async () => {
  await flushPagedCache();
  proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  proto.onsubmit = null;
  doc.body.textContent = '';
  calls.length = 0;
  state.sidebarOpen = false;
  state.projects = { items: [{ id: 'p1', name: 'NusaShell', folders: ['/w/proj'] }], status: 'ready', error: null };
  state.personas = { items: [], status: 'ready', error: null };
  state.fusions = { items: [], status: 'ready', error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.agents = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  resetSkillsRoute();
  history.replaceState(null, '', '/');
  state.route = { view: 'home' };
});
afterEach(() => {
  unmount();
  state.sidebarOpen = false;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  if (state.confirm) { state.confirm.resolve(false); state.confirm = null; }
  resetSkillsRoute();
});

test('a skill notice re-reads the catalog head in place — no skeleton, rows swap', async () => {
  const live = { rows: [skill(), skill({ name: 'deploy-check', description: 'Use before deploys' })], doc: detail(), changes: [], changesFail: false, docFail: false };
  mockApi(liveApi(live));
  const h = mount();
  try {
    await until(() => h.textContent.includes('release-notes') && h.textContent.includes('deploy-check'), 'the catalog never rendered');
    const before = listCalls().length;
    live.rows = [skill({ description: 'Use when writing release notes — v2' }), skill({ name: 'deploy-check', description: 'Use before deploys' })];
    resourceChanged({ kind: 'skill', id: 'release-notes' });
    await until(() => listCalls().length > before && rowOf('release-notes')?.textContent.includes('v2'), 'the notice never re-read the catalog', 4000);
    await sleep(30);
    assert.ok(!h.querySelector('.skeleton'), 'a skeleton flashed over held rows');
    assert.ok(rowOf('deploy-check'), 'the untouched row vanished');
  } finally { unmount(); }
});

test('an open detail quiet re-read keeps its document — the skeleton is first-load only', async () => {
  const live = { rows: [skill()], doc: detail(), changes: [], changesFail: false, docFail: false };
  const gates = [];
  let reads = 0;
  const table = liveApi(live);
  table['GET /api/skills/release-notes'] = () => {
    reads += 1;
    if (reads === 1) return { data: live.doc };
    return new Promise((resolve) => gates.push(() => resolve({ data: live.doc })));
  };
  mockApi(table);
  mount();
  try {
    await pickSkill('release-notes');
    // The detail's own path text proves the detail read landed, not just
    // the catalog row behind it.
    await until(() => doc.body.textContent.includes('/data/skills/release-notes/SKILL.md'), 'the detail never opened', 4000);
    live.doc = detail({ description: 'Use when writing release notes — remote edit', digest: 'd2' });
    resourceChanged({ kind: 'skill', id: 'release-notes' });
    await until(() => reads > 1, 'the detail never re-read', 4000);
    await sleep(60);
    // Mid-flight the old document still stands: no skeleton, no error,
    // and the fresh answer has not landed early.
    assert.equal(doc.body.textContent.includes('remote edit'), false, 'the fresh doc landed before its read settled');
    assert.ok(!doc.body.querySelector('.skeleton'), 'a skeleton flashed over the held document');
    gates.splice(0).forEach((g) => g());
    await until(() => doc.body.textContent.includes('remote edit'), 'the fresh doc never landed', 4000);
    await sleep(30);
    assert.ok(!doc.body.querySelector('.skeleton'), 'a skeleton flashed after the fresh doc landed');
  } finally { unmount(); }
});

test('a revert sheet keeps its draft reason across a notice', async () => {
  const live = { rows: [skill()], doc: detail(), changes: [change()], changesFail: false, docFail: false };
  mockApi(liveApi(live));
  mount('changes');
  try {
    await until(() => changeRow('Updated release-notes'), 'the changes list never rendered', 4000);
    const row = changeRow('Updated release-notes');
    button(row, 'Revert').click();
    await until(() => doc.querySelector('textarea[id="revert-reason"]'), 'the revert sheet never opened', 4000);
    const field = doc.querySelector('textarea[id="revert-reason"]');
    field.value = 'the owner wants this wording kept';
    fire(field, 'input');
    await sleep(30);
    const before = changeCalls().length;
    resourceChanged({ kind: 'skill', id: 'release-notes' });
    await until(() => changeCalls().length > before, 'the notice never re-read the changes', 4000);
    await sleep(40);
    const again = doc.querySelector('textarea[id="revert-reason"]');
    assert.ok(again, 'the notice closed the revert sheet');
    assert.equal(again.value ?? again.getAttribute('value'), 'the owner wants this wording kept', 'the notice wiped the draft reason');
    assert.ok(changeRow('Updated release-notes'), 'the change row vanished on the quiet re-read');
  } finally { unmount(); }
});

test('a failed quiet read of the changes list keeps its items', async () => {
  const live = { rows: [skill()], doc: detail(), changes: [change()], changesFail: false, docFail: false };
  mockApi(liveApi(live));
  const h = mount('changes');
  try {
    await until(() => changeRow('Updated release-notes'), 'the changes list never rendered', 4000);
    const before = changeCalls().length;
    live.changesFail = true;
    resourceChanged({ kind: 'skill', id: 'release-notes' });
    await until(() => changeCalls().length > before, 'the notice never re-read the changes', 4000);
    await sleep(50);
    assert.ok(changeRow('Updated release-notes'), 'the failed quiet read dropped the change items');
    assert.ok(!h.textContent.includes('Could not load'), 'the failed quiet read surfaced an error');
    assert.ok(!h.querySelector('.skeleton'), 'a skeleton flashed over the held changes');
  } finally { unmount(); }
});
