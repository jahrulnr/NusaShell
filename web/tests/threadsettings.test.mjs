// The thread-settings chip: its label, its tabs, the warn dot, the
// project branch, and close-on-pick — over the same DOM double and store
// fixtures the picker tests use.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { threadSettingsLabel, ThreadSettingsChip, ContextBar } from '../components/threadsettings.js';
import { AgentOptions } from '../components/agentbar.js';
import { WorkspaceBody } from '../components/pickers.js';

let ws;

const MODE = { id: 'mode', name: 'Mode', type: 'boolean', current: 'false', choices: [{ value: 'plan', name: 'Plan' }, { value: 'code', name: 'Code' }] };

// The base routes every test in this file answers from. A test that needs a
// route the base does not carry calls mockApi itself, naming its own keys
// first — routes match by path prefix in key order — and restores API after.
const API = {
    'GET /api/providers/or/upstreams': { data: [{ slug: 'up-a', name: 'Upstream A' }] },
    'GET /api/providers/or/media-capabilities': { media: 'image', status: 'unsupported', aggregated: false, endpoint: '', endpoints: [], options: [], providerOptions: [], unavailable: [], fetchedAt: '' },
    'GET /api/commands': { data: [] },
    'GET /api/fs/browse': (call) => {
      const p = new URL(call.url, 'http://localhost').searchParams.get('path') || '/ws';
      if (p === '/gone') return [404, { code: 'not_found', detail: 'no such folder' }];
      return { path: p, parent: '/', roots: [], truncated: false,
        entries: p === '/ws' ? [{ name: 'sub', path: '/ws/sub', hidden: false }] : [] };
    },
    'GET /api/approval-rules': { data: [] },
    'GET /api/conversations/c_ts/agent-options': { data: [MODE], status: 'ready' },
    'PATCH /api/conversations/c_ts': (call) => ({ id: 'c_ts', title: 'Room', workspace: '', ...call.body }),
    'GET /api/conversations/c_ts': { id: 'c_ts', title: 'Room', workspace: '', runtime: 'harness', providerId: 'or', modelId: '' },
    'GET /api/conversations/c_ts/messages': { messages: [], effectiveStart: 0, total: 0 },
    'GET /api/providers': { data: [] },
    'GET /api/agents': { data: [] },
    'GET /api/context': { estimate: 0, total: 0 },
};

before(() => {
  mockApi(API);
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.agentModels = {};
  state.agents = { items: [{ id: 'devin', name: 'Devin' }], status: 'ready', error: null };
  state.providers = {
    items: [{
      id: 'or', name: 'OpenRouter', broken: false,
      models: [
        { id: 'demo-model', name: 'demo-model', listed: true, supportedEfforts: ['low', 'high'] },
        { id: 'demo-image', name: 'demo-image', modelType: 'image', listed: true },
      ],
    }],
    status: 'ready', error: null,
  };
  state.fusions = { items: [], status: 'ready', error: null };
  state.personas = { items: [{ id: 'p1', name: 'Peer', icon: 'spark' }], status: 'ready', error: null };
  state.projects = { items: [] };
  state.modelRoles = {};
  state.prefs = {};
  state.threadDefault = null;
  state.newProjectId = '';
  state.route = { view: 'home', id: '' };
  ws.sent.length = 0;
  chat.navigate('#/');
});

const room = (sel = {}, info = {}, extra = {}) => ({
  id: 'c_ts',
  sel: { runtime: 'harness', providerId: 'or', modelId: '', effort: 'default', upstream: '', workspace: '', ...sel },
  info: { runtime: 'harness', providerId: 'or', modelId: '', ...info },
  agentOptions: { status: 'ready', list: [], report: 'ready', error: null, at: 0, key: '', failures: 0, toastId: null },
  catalog: { status: 'idle', items: [], error: null }, catalogAt: 0,
  ctx: {},
  ...extra,
});

const providerRoom = (sel = {}, info = {}) => room(
  { providerId: 'or', modelId: 'demo-model', ...sel },
  { providerId: 'or', modelId: 'demo-model', ...info },
);

const agentRoom = (sel = {}, info = {}, opts = {}) => room(
  { runtime: 'agent', agentId: 'devin', providerId: '', modelId: 'devin-model', ...sel },
  { runtime: 'agent', agentId: 'devin', providerId: '', modelId: '', ...info },
  { agentOptions: { status: 'ready', list: [MODE], report: 'ready', error: null, at: 0, key: '', failures: 0, toastId: null, ...opts } },
);

const studioRoom = () => {
  const r = room(
    { runtime: 'studio', providerId: 'or', modelId: 'demo-image' },
    { runtime: 'studio', studio: 'image', providerId: 'or', modelId: 'demo-image' },
    { studio: 'image' },
  );
  r.sel = { runtime: 'studio', providerId: 'or', modelId: 'demo-image', studioParams: {}, studioOptions: {} };
  return r;
};

const mountChip = async (r, props = {}) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ThreadSettingsChip} room=${r} ...${props} />`, host);
  await sleep(40);
  return host;
};

const chipButton = (host) => host.querySelector('button[aria-haspopup="dialog"]');
const panel = () => doc.querySelector('[role="dialog"]');
// Panel headings are the small faint labels inside a tab panel; the
// bodies' own titles use other classes, so this picks out exactly the
// chip's.
const headings = (root) => [...root.querySelectorAll('div')]
  .filter((el) => /\btext-xs\b/.test(el.className || '') && /\btext-faint\b/.test(el.className || '') && !el.children.length)
  .map((el) => el.textContent.trim());
// The popover's tabs and panels. The shim has no CSS, so a panel the owner
// cannot see is one carrying the hidden class — "shown" reads that class.
// WorkspaceBody draws its own Browse/Recent tablist inside the Workspace
// panel, so the chip's tabs are read through its "Thread settings" strip —
// the aria-label carries a space, which the shim's selector split cannot
// express, so it is matched as an attribute.
const tablist = (root) => [...root.querySelectorAll('[role="tablist"]')]
  .find((el) => el.getAttribute('aria-label') === 'Thread settings');
const tabs = (root) => [...(tablist(root)?.querySelectorAll('[role="tab"]') || [])];
const tabLabels = (root) => tabs(root).map((t) => t.textContent.trim());
const tabpanel = (root, label) => [...root.querySelectorAll('[role="tabpanel"]')]
  .find((p) => p.getAttribute('aria-label') === label);
const shown = (el) => !!el && !/\bhidden\b/.test(el.className || '');
const tabIndex = (t) => t.getAttribute('tabIndex') ?? t.getAttribute('tabindex') ?? (t.tabIndex === undefined ? null : String(t.tabIndex));
const clickTab = async (root, label) => {
  const t = tabs(root).find((b) => b.textContent.trim() === label);
  assert.ok(t, `no ${label} tab`);
  t.click();
  await sleep(40);
};

test('T1 label: provider model with effort', () => {
  const r = providerRoom({ effort: 'high' });
  const l = threadSettingsLabel(r, {});
  assert.equal(l.model, 'demo-model');
  assert.equal(l.detail, 'high');
  assert.equal(l.text, 'demo-model · high');
  const plain = threadSettingsLabel(providerRoom(), {});
  assert.equal(plain.detail, '');
  assert.equal(plain.text, 'demo-model');
});

test('T2 label: studio room carries the generation summary', () => {
  const r = studioRoom();
  r.sel.studioParams = { aspectRatio: '16:9' };
  const l = threadSettingsLabel(r, { studio: 'image' });
  assert.equal(l.model, 'demo-image');
  assert.equal(l.detail, '16:9');
  assert.equal(l.text, 'demo-image · 16:9');
});

test('T3 label: fresh room with no model', () => {
  const r = { id: '', sel: {}, info: {}, agentOptions: { status: 'idle', list: [], report: 'ready', error: null }, ctx: {} };
  const l = threadSettingsLabel(r, {});
  assert.equal(l.model, 'Choose model');
  assert.equal(l.text, 'Choose model');
});

test('T4 label: agent room effort from the session option', () => {
  state.agentModels = { devin: { status: 'ready', report: 'ready', list: [{ id: 'devin-model', name: 'Devin Model', current: true }] } };
  const r = agentRoom({ agentOptions: { reasoning_effort: 'high' } });
  const l = threadSettingsLabel(r, {});
  assert.equal(l.detail, 'high');
  assert.equal(l.text, `${l.model} · high`);
});

test('T5 chip button aria', async () => {
  const host = await mountChip(providerRoom());
  const b = chipButton(host);
  assert.equal(b.getAttribute('aria-haspopup'), 'dialog');
  assert.equal(b.getAttribute('aria-expanded'), 'false');
  b.click();
  await sleep(40);
  assert.equal(chipButton(host).getAttribute('aria-expanded'), 'true');
  render(null, host);
  host.remove();
});

test('T6 an agent room shows Model, Workspace, Persona tabs with Model selected', async () => {
  state.agentModels = { devin: { status: 'ready', report: 'ready', list: [{ id: 'devin-model[high]', name: 'Devin Model', current: true }] } };
  const host = await mountChip(agentRoom());
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  assert.ok(dlg, 'the popover opened');
  assert.deepEqual(tabLabels(dlg), ['Model', 'Workspace', 'Persona'], 'the agent room lost a tab or gained one');
  const selected = tabs(dlg).filter((t) => t.getAttribute('aria-selected') === 'true');
  assert.equal(selected.length, 1, 'exactly one tab should be selected');
  assert.ok(selected[0].textContent.includes('Model'), 'the Model tab is not selected on open');
  assert.equal(tabIndex(selected[0]), '0', 'the selected tab is not in the tab order');
  assert.ok(tabs(dlg).filter((t) => t !== selected[0]).every((t) => tabIndex(t) === '-1'),
    'an unselected tab is still in the tab order');
  render(null, host);
  host.remove();
});

// A fresh thread has no persona to switch — the chip offers only the tabs
// it can fill, and no Persona panel mounts behind them.
test('T6b a fresh room shows only the Model and Workspace tabs', async () => {
  const fresh = { id: '', sel: {}, info: {}, agentOptions: { status: 'idle', list: [], report: 'ready', error: null }, ctx: {} };
  const host = await mountChip(fresh, { fresh: true });
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  assert.ok(dlg, 'the popover opened');
  assert.deepEqual(tabLabels(dlg), ['Model', 'Workspace'], 'a fresh room kept the Persona tab');
  assert.equal(tabpanel(dlg, 'Persona'), undefined, 'a fresh room still mounts the Persona panel');
  render(null, host);
  host.remove();
});

test('T7 a studio room shows Generation and Output tabs', async () => {
  const host = await mountChip(studioRoom(), { studio: 'image' });
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  assert.ok(dlg, 'the popover opened');
  assert.deepEqual(tabLabels(dlg), ['Generation', 'Output'], 'a studio room lost its Generation/Output tabs');
  const selected = tabs(dlg).filter((t) => t.getAttribute('aria-selected') === 'true');
  assert.equal(selected.length, 1, 'exactly one tab should be selected');
  assert.ok(selected[0].textContent.includes('Generation'), 'Generation is not selected on open');
  assert.ok(shown(tabpanel(dlg, 'Generation')), 'the Generation panel is not shown');
  assert.ok(!shown(tabpanel(dlg, 'Output')), 'the Output panel is shown on open');
  render(null, host);
  host.remove();
});

test('T8 project room shows Edit project instead of the folder browser', async () => {
  state.projects = { items: [{ id: 'prj1', name: 'Proj One', folders: ['/srv/one'] }] };
  const r = providerRoom({}, { projectId: 'prj1' });
  const host = await mountChip(r);
  const browsed = calls.filter((c) => c.url.includes('/api/fs/browse')).length;
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  await clickTab(dlg, 'Workspace');
  assert.ok(dlg.textContent.includes('Proj One'), 'the project is named');
  const edit = [...dlg.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Edit project');
  assert.ok(edit, 'the Edit project button is present');
  assert.equal(calls.filter((c) => c.url.includes('/api/fs/browse')).length, browsed, 'no folder browser mounted');
  render(null, host);
  host.remove();
});

// The project branch's folder list: read-only rows under the header bar,
// the first folder marked Primary. The shim's selector split cannot hold
// a quoted attribute value with a space, so the list is found by its
// aria-label through getAttribute.
const foldersList = (root) => [...root.querySelectorAll('ul')]
  .find((el) => el.getAttribute('aria-label') === 'Project folders');
const folderPaths = (ul) => [...ul.querySelectorAll('li')]
  .map((li) => [...li.querySelectorAll('span')].find((s) => s.getAttribute('title'))?.getAttribute('title'));
const openWorkspaceTab = async (host) => {
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  await clickTab(dlg, 'Workspace');
  return dlg;
};

test('T8b a project room lists its folders in order, primary first', async () => {
  state.projects = { items: [{ id: 'prj1', name: 'Proj One', folders: ['/work/alpha', '/work/beta'] }] };
  const host = await mountChip(providerRoom({}, { projectId: 'prj1' }));
  const dlg = await openWorkspaceTab(host);
  const list = foldersList(dlg);
  assert.ok(list, 'the project folders list did not render');
  assert.deepEqual(folderPaths(list), ['/work/alpha', '/work/beta']);
  const primaries = [...list.querySelectorAll('li')].filter((li) => li.textContent.includes('Primary'));
  assert.equal(primaries.length, 1, 'Primary is not shown exactly once');
  assert.ok(primaries[0].textContent.includes('/work/alpha'), 'Primary is not next to the first folder');
  render(null, host);
  host.remove();
});

test('T8c the folders list holds no button, input, or link', async () => {
  state.projects = { items: [{ id: 'prj1', name: 'Proj One', folders: ['/work/alpha', '/work/beta'] }] };
  const host = await mountChip(providerRoom({}, { projectId: 'prj1' }));
  const dlg = await openWorkspaceTab(host);
  const list = foldersList(dlg);
  assert.ok(list, 'the project folders list did not render');
  assert.equal(list.querySelectorAll('button, input, a, select, textarea').length, 0, 'the list carries a control');
  const edit = [...dlg.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Edit project');
  assert.ok(edit && !list.contains(edit), 'Edit project is missing or sits inside the list');
  render(null, host);
  host.remove();
});

test('T8d a one-folder project shows its path with Primary', async () => {
  state.projects = { items: [{ id: 'prj1', name: 'Proj One', folders: ['/work/alpha'] }] };
  const host = await mountChip(providerRoom({}, { projectId: 'prj1' }));
  const dlg = await openWorkspaceTab(host);
  const list = foldersList(dlg);
  assert.ok(list, 'the project folders list did not render');
  assert.deepEqual(folderPaths(list), ['/work/alpha']);
  const li = list.querySelector('li');
  assert.ok(li.textContent.includes('/work/alpha') && li.textContent.includes('Primary'), 'the single folder lost its path or Primary mark');
  render(null, host);
  host.remove();
});

test('T8e an empty folders list renders no list; the header bar stays', async () => {
  state.projects = { items: [{ id: 'prj1', name: 'Proj One', folders: [] }] };
  const host = await mountChip(providerRoom({}, { projectId: 'prj1' }));
  const dlg = await openWorkspaceTab(host);
  assert.equal(foldersList(dlg), undefined, 'an empty folders list still rendered');
  assert.ok(dlg.textContent.includes('Proj One'), 'the project name is missing');
  assert.ok([...dlg.querySelectorAll('button')].some((el) => el.textContent.trim() === 'Edit project'), 'Edit project is missing');
  render(null, host);
  host.remove();
});

test('T8f Edit project still opens the project editor', async () => {
  state.projects = { items: [{ id: 'prj1', name: 'Proj One', folders: ['/work/alpha'] }] };
  state.projectEdit = null;
  const host = await mountChip(providerRoom({}, { projectId: 'prj1' }));
  const dlg = await openWorkspaceTab(host);
  const edit = [...dlg.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Edit project');
  assert.ok(edit, 'the Edit project button is present');
  edit.click();
  await sleep(20);
  assert.equal(state.projectEdit?.id, 'prj1', 'the editor did not open on the project');
  state.projectEdit = null;
  render(null, host);
  host.remove();
});

test('T8g a project room offers no Runs on even with machines saved', async () => {
  // #480: a project thread only ever runs on this computer, so the
  // Workspace tab names the project and its folders alone — the Runs-on
  // select and the machine folder field never render for it.
  state.projects = { items: [{ id: 'prj1', name: 'Proj One', folders: ['/work/alpha'] }] };
  state.sshTargets = { items: [{ id: 't1', name: 'Build box', host: '192.168.1.20' }], status: 'ready', error: null };
  const host = await mountChip(providerRoom({}, { projectId: 'prj1' }));
  const dlg = await openWorkspaceTab(host);
  assert.equal(dlg.querySelector('select[aria-label="Runs on"]'), null, 'Runs on rendered for a project room');
  assert.equal(dlg.textContent.includes('Runs on'), false, 'the Workspace tab named Runs on');
  assert.equal(dlg.textContent.includes('Folder on'), false, 'the machine folder field rendered for a project room');
  render(null, host);
  host.remove();
});

test('T9 warn dot on agent options error', async () => {
  const r = agentRoom({}, {}, { status: 'error', error: 'the agent is not answering', list: [MODE] });
  const host = await mountChip(r);
  const dot = [...chipButton(host).querySelectorAll('span')]
    .find((el) => /\bbg-warn\b/.test(el.className || '') && el.getAttribute('aria-hidden') === 'true');
  assert.ok(dot, 'the warn dot is on the chip');
  assert.equal(dot.getAttribute('title'), "Session options can't be read right now");
  render(null, host);
  host.remove();
});

test('T10 a model pick keeps the popover open', async () => {
  const host = await mountChip(providerRoom(), {});
  chipButton(host).click();
  await sleep(60);
  assert.ok(panel(), 'the popover opened');
  const row = [...panel().querySelectorAll('[data-model-row]')][0];
  assert.ok(row, 'a model row is listed');
  row.click();
  await sleep(60);
  assert.ok(panel(), 'the popover stayed open on the pick');
  render(null, host);
  host.remove();
});

// The row meter that replaced the ring: same aria-label/tooltip parity,
// a hollow report reads as a dash with an empty bar, and a room with no
// window draws nothing at all.
test('T11 ContextBar: percent text, tooltip parity, hollow and empty', () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const draw = (r) => { render(html`<${ContextBar} room=${r} />`, host); };

  draw(agentRoom());
  let bar = host.querySelector('[role="img"]');
  assert.ok(bar, 'the bar is drawn for an agent room');
  assert.equal(bar.getAttribute('aria-label'), host.querySelector('[role="tooltip"]').textContent);
  assert.equal(bar.getAttribute('aria-label'), 'Context not reported by Devin. Nothing has arrived from it yet.');
  assert.ok(bar.textContent.includes('—'), 'a hollow report shows a dash, not a percent');

  draw(room({}, {}, { ctx: { estimate: 224_000, total: 200_000 } }));
  bar = host.querySelector('[role="img"]');
  assert.ok(bar.textContent.includes('112%'), 'the percent is the ratio, not capped');
  assert.equal(bar.getAttribute('aria-label'), host.querySelector('[role="tooltip"]').textContent);
  assert.equal(bar.getAttribute('aria-label').startsWith('112%'), true);

  draw(providerRoom());
  assert.equal(host.querySelector('[role="img"]'), null, 'no window, no bar');
  render(null, host);
  host.remove();
});

// T12/T13 are class checks only: the DOM shim has no layout, so they prove
// the height chain exists in the markup — the visual proof is the evidence
// screenshot, not these assertions.
test('T12 popover panel, tab strip, and panel area carry the height classes', async () => {
  const host = await mountChip(providerRoom());
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  assert.ok(dlg, 'the popover opened');
  assert.ok(/\bh-\[min\(75dvh,640px\)\]/.test(dlg.className), 'the panel has a definite height');
  assert.ok(/\bflex\b/.test(dlg.className) && /\bflex-col\b/.test(dlg.className), 'the panel is a flex column');
  assert.ok(!/\boverflow-y-auto\b/.test(dlg.className), 'the panel itself does not scroll');
  const strip = [...dlg.children].find((el) => /\bshrink-0\b/.test(el.className || '') && el.querySelector('[role="tablist"]'));
  assert.ok(strip, 'the tab strip row is missing');
  assert.ok([...strip.querySelectorAll('button')].some((b) => b.getAttribute('aria-label') === 'Close thread settings'),
    'the close button left the strip row');
  const area = [...dlg.children].find((el) => /\bflex-1\b/.test(el.className || '') && /\bmin-h-0\b/.test(el.className || ''));
  assert.ok(area, 'the panel area does not take the remaining room');
  const model = tabpanel(dlg, 'Model');
  assert.ok(model && /\bflex-1\b/.test(model.className) && /\bmin-h-0\b/.test(model.className) && /\bflex-col\b/.test(model.className),
    'the Model panel is not a flex-1 min-h-0 flex column');
  const tail = [...model.querySelectorAll('div')]
    .find((el) => /\boverflow-y-auto\b/.test(el.className || '') && /\bmax-h-\[45%\]/.test(el.className || ''));
  assert.ok(tail, 'the Model tail region is the one bounded scroller');
  assert.ok(/\bshrink-0\b/.test(tail.className), 'the tail region keeps its content size');
  render(null, host);
  host.remove();
});

test('T13 the model list container sits inside the definite-height chain', async () => {
  const host = await mountChip(providerRoom());
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  assert.ok(dlg, 'the popover opened');
  const list = dlg.querySelector('[data-scroll="list"]');
  assert.ok(list, 'the WindowedList mounted');
  // The chain the list's height="100%" resolves through: list wrap →
  // ModelBody fragment children → the Model tabpanel → the panel area → panel.
  let el = list.parentElement;
  let sawFlexGrow = false;
  while (el && el !== dlg) {
    if (/\bflex-1\b/.test(el.className || '') && /\bmin-h-0\b/.test(el.className || '')) sawFlexGrow = true;
    el = el.parentElement;
  }
  assert.ok(sawFlexGrow, 'an ancestor gives the list a definite height (flex-1 min-h-0)');
  const wrap = list.closest('div.grid');
  assert.ok(wrap && /\bmin-h-0\b/.test(wrap.className || ''), 'the list grid row can shrink');
  const model = tabpanel(dlg, 'Model');
  assert.ok(model && /\bflex-1\b/.test(model.className) && /\bmin-h-0\b/.test(model.className),
    'the Model tabpanel is not part of the definite-height chain');
  render(null, host);
  host.remove();
});

// T19–T22 cover the tab contract: panels stay mounted so a tab switch
// keeps the model search and the list scroll, the strip's arrow keys move
// the selection and the focus, the Model tab owns the effort/agent/context
// controls, and room.pickAgents lands on Model.
test('T19 switching to Workspace hides the Model panel; switching back keeps the search text', async () => {
  const host = await mountChip(providerRoom());
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  const modelPanel = tabpanel(dlg, 'Model');
  const wsPanel = tabpanel(dlg, 'Workspace');
  assert.ok(shown(modelPanel), 'the Model panel is not shown on open');
  assert.ok(!shown(wsPanel), 'the Workspace panel is shown on open');
  const search = [...dlg.querySelectorAll('input')].find((i) => i.getAttribute('placeholder') === 'Search models');
  assert.ok(search, 'the model search field is missing');
  search.value = 'demo';
  search.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(30);
  await clickTab(dlg, 'Workspace');
  assert.ok(!shown(modelPanel), 'the Model panel stayed visible on the Workspace tab');
  assert.ok(shown(wsPanel), 'the Workspace panel did not take over');
  await clickTab(dlg, 'Model');
  assert.ok(shown(modelPanel), 'the Model panel did not come back');
  const search2 = [...dlg.querySelectorAll('input')].find((i) => i.getAttribute('placeholder') === 'Search models');
  assert.equal(search2, search, 'the model search field remounted with the panel');
  assert.equal(search2.value, 'demo', 'the model search lost its text');
  render(null, host);
  host.remove();
});

test('T20 ArrowRight and ArrowLeft move the selected tab; Home and End jump to the ends', async () => {
  const host = await mountChip(providerRoom());
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  const byLabel = (l) => tabs(dlg).find((t) => t.textContent.trim() === l);
  const press = (el, k) => { const e = new Ev('keydown', { bubbles: true }); e.key = k; el.dispatchEvent(e); };
  const selected = () => tabs(dlg).find((t) => t.getAttribute('aria-selected') === 'true')?.textContent.trim();
  byLabel('Model').focus();
  press(byLabel('Model'), 'ArrowRight');
  await sleep(40);
  assert.equal(selected(), 'Workspace', 'ArrowRight did not select Workspace');
  assert.equal(doc.activeElement, byLabel('Workspace'), 'focus did not follow ArrowRight');
  assert.equal(tabIndex(byLabel('Workspace')), '0', 'the newly selected tab is not in the tab order');
  assert.equal(tabIndex(byLabel('Model')), '-1', 'the old tab is still in the tab order');
  press(byLabel('Workspace'), 'ArrowLeft');
  await sleep(40);
  assert.equal(selected(), 'Model', 'ArrowLeft did not return to Model');
  assert.equal(doc.activeElement, byLabel('Model'), 'focus did not follow ArrowLeft');
  press(byLabel('Model'), 'End');
  await sleep(40);
  assert.equal(selected(), 'Persona', 'End did not reach the last tab');
  press(byLabel('Persona'), 'Home');
  await sleep(40);
  assert.equal(selected(), 'Model', 'Home did not reach the first tab');
  render(null, host);
  host.remove();
});

test('T21 Effort, Agent options, and Context sit inside the Model panel only', async () => {
  state.agentModels = { devin: { status: 'ready', report: 'ready', list: [{ id: 'devin-model[high]', name: 'Devin Model', current: true }] } };
  const counted = agentRoom();
  counted.ctx = { live: 50_000, total: 200_000 };
  const host = await mountChip(counted);
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  const names = ['Effort', 'Agent options', 'Context'];
  const inPanel = (p) => headings(p).filter((h) => names.includes(h)).sort();
  assert.deepEqual(inPanel(tabpanel(dlg, 'Model')), ['Agent options', 'Context', 'Effort'].sort(),
    'the Model panel lost one of its controls');
  for (const label of ['Workspace', 'Persona']) {
    assert.deepEqual(inPanel(tabpanel(dlg, label)), [], `the ${label} panel carries a Model control`);
  }
  // The tab labels say these names now — no text heading repeats them.
  for (const gone of ['Model', 'Workspace', 'Persona', 'Output directory']) {
    assert.ok(!headings(dlg).includes(gone), `a ${gone} text heading is still drawn`);
  }
  render(null, host);
  host.remove();
});

// A thread that does not exist yet has no room id, so its Model panel asks
// the agent for its own option list (GET /api/agents/:id/options) — the same
// probe an existing room reads, keyed by the agent instead of the thread. A
// pick stages on the draft and rides the first message. The section used to
// be gated on a room id, so a fresh ACP thread showed no Agent options at all.
test('T21b a fresh agent thread shows the options its probe answers', async () => {
  mockApi({
    'GET /api/agents/devin/options': { data: [MODE], status: 'ready' },
    'GET /api/agents/devin/models': { status: 'known', data: [{ id: 'devin-model', name: 'Devin Model', current: true }] },
    ...API,
  });
  try {
    const fresh = {
      id: '', sel: { runtime: 'agent', agentId: 'devin', providerId: '', modelId: 'devin-model' }, info: {},
      agentOptions: { status: 'idle', list: [], report: 'ready', error: null, at: 0, key: '', failures: 0, toastId: null },
      ctx: {},
    };
    const host = await mountChip(fresh, { fresh: true });
    chipButton(host).click();
    await sleep(100);
    const dlg = panel();
    assert.ok(dlg, 'the popover opened');
    const model = tabpanel(dlg, 'Model');
    assert.ok(headings(model).includes('Agent options'), 'a fresh agent thread hid its Agent options section');
    assert.ok(calls.some((c) => c.url.includes('/api/agents/devin/options') && c.url.includes('modelId=devin-model')), 'the panel did not ask the agent for its options');
    assert.ok(!calls.some((c) => c.url.startsWith('/api/conversations/')), 'a fresh thread read a conversation endpoint');
    assert.ok(!calls.some((c) => c.url.startsWith('/api/approval-rules')), 'a fresh thread read thread approval rules');
    assert.match(dlg.textContent, /Applies to the thread this message starts\./,
      'the footer does not say the pick rides the first message');
    const toggle = model.querySelector('button[role="switch"]');
    assert.ok(toggle, 'the probed option control is missing');
    toggle.click();
    await sleep(60);
    assert.equal(fresh.sel.agentOptions?.mode, 'true', 'the pick was not staged on the draft');
    assert.ok(panel(), 'the popover closed on a staged pick');
    assert.ok(!calls.some((c) => c.method === 'PUT' || c.method === 'POST'), 'a staged pick wrote to the server');
    render(null, host);
    host.remove();
  } finally {
    mockApi(API);
  }
});

// A fusion owns its room's agent options (Settings → Fusions), so the Model
// panel's Agent options section stays hidden for a fusion-owned thread. The
// gate reads the effective fusion id: a fresh thread stages its pick in
// sel.fusionId before any room info exists, and an existing room's pick sits
// there until the annotate write lands.
test('T21c a fusion-owned agent thread hides Agent options before the server echoes the fusion', async () => {
  state.fusions = { items: [{ id: 'fusion_agent', name: 'Agent pair',
    lead: { agentId: 'devin', providerId: '', modelId: 'devin-model' }, sidekick: {} }], status: 'ready', error: null };
  const fresh = {
    id: '', sel: { runtime: 'agent', agentId: 'devin', providerId: '', modelId: 'devin-model', fusionId: 'fusion_agent' }, info: {},
    agentOptions: { status: 'ready', list: [MODE], report: 'ready', error: null, at: 0, key: '', failures: 0, toastId: null },
    ctx: {},
  };
  const host = await mountChip(fresh, { fresh: true });
  chipButton(host).click();
  await sleep(60);
  assert.ok(!headings(tabpanel(panel(), 'Model')).includes('Agent options'),
    'a fresh fusion-owned thread showed Agent options');
  render(null, host);
  host.remove();

  // The same gate for an existing room with a fusion pick still in flight.
  const r = agentRoom({ fusionId: 'fusion_agent' });
  const host2 = await mountChip(r);
  chipButton(host2).click();
  await sleep(60);
  assert.ok(!headings(tabpanel(panel(), 'Model')).includes('Agent options'),
    'a fusion pick in flight showed Agent options');
  render(null, host2);
  host2.remove();
});

test('T22 room.pickAgents lands on the Model tab', async () => {
  const r = agentRoom();
  const host = await mountChip(r);
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  await clickTab(dlg, 'Workspace');
  assert.equal(tabs(dlg).find((t) => t.textContent.trim() === 'Workspace').getAttribute('aria-selected'), 'true');
  r.pickAgents = true;
  render(html`<${ThreadSettingsChip} room=${r} />`, host);
  await sleep(60);
  assert.ok(panel(), 'the popover closed on pickAgents');
  assert.equal(tabs(panel()).find((t) => t.textContent.trim() === 'Model').getAttribute('aria-selected'), 'true',
    'pickAgents did not land on the Model tab');
  render(null, host);
  host.remove();
});

// #306: the Context subsection is a report, not a placeholder. An agent
// room whose figures never arrived and a provider room with no window both
// drop the whole section — the hollow sentence belongs to the footer bar.
test('T23 an agent room with no context report shows no Context section', async () => {
  const host = await mountChip(agentRoom());
  chipButton(host).click();
  await sleep(60);
  const model = tabpanel(panel(), 'Model');
  assert.ok(model, 'the Model panel is missing');
  assert.ok(!headings(model).includes('Context'), 'the Context heading rendered for an unreported room');
  assert.ok(!model.textContent.includes('Context not reported'), 'the hollow sentence leaked into settings');
  render(null, host);
  host.remove();
});

test('T24 a provider room with no context window shows no Context section', async () => {
  const host = await mountChip(providerRoom());
  chipButton(host).click();
  await sleep(60);
  const model = tabpanel(panel(), 'Model');
  assert.ok(model, 'the Model panel is missing');
  assert.ok(!headings(model).includes('Context'), 'the Context heading rendered with nothing reported');
  assert.ok(!model.textContent.includes('Context not reported yet'), 'the placeholder sentence rendered');
  render(null, host);
  host.remove();
});

test('T25 a reported context still renders its figures', async () => {
  const r = agentRoom();
  r.ctx = { live: 50_000, total: 200_000 };
  const host = await mountChip(r);
  chipButton(host).click();
  await sleep(60);
  const model = tabpanel(panel(), 'Model');
  assert.ok(headings(model).includes('Context'), 'a reported context lost its heading');
  assert.ok(model.textContent.includes('25% (50K / 200K) context used · live'), 'the reported figures did not render');
  render(null, host);
  host.remove();
});

// #306: the embedded options keep the panel's own "Agent options" heading —
// the body's "Agent session" title belongs to the standalone popover alone.
test('T26 the embedded options drop the duplicate heading; the standalone popover keeps it', async () => {
  const r = agentRoom();
  const host = await mountChip(r);
  chipButton(host).click();
  await sleep(60);
  const model = tabpanel(panel(), 'Model');
  assert.ok(headings(model).includes('Agent options'), 'the Agent options heading is missing');
  assert.ok(!headings(model).includes('Agent session'), 'the embedded body repeated its own heading');
  render(null, host);
  host.remove();

  const standalone = doc.createElement('div');
  doc.body.appendChild(standalone);
  render(html`<${AgentOptions} room=${r} />`, standalone);
  await sleep(60);
  const chip = standalone.querySelector('button[aria-expanded]');
  assert.ok(chip, 'the standalone options chip is missing');
  chip.click();
  await sleep(60);
  const dlg = panel();
  assert.ok(dlg, 'the standalone popover did not open');
  assert.ok(headings(dlg).includes('Agent session'), 'the standalone popover lost its heading');
  render(null, standalone);
  standalone.remove();
});

// T14–T18 cover the stay-open contract (#188 ch.2d): model, effort,
// upstream, and agent-option picks leave the popover open; only persona,
// workspace, the light dismiss, Escape, and the header close button close
// it. onClosed fires once per open→close transition.
const slimPick = async (select, value) => {
  for (let i = 0; i < 40 && !select._slim; i++) await sleep(25);
  assert.ok(select._slim, 'the select never mounted slim-select');
  select._slim.events.afterChange([{ value }]);
  await sleep(40);
};
// The shim splits selectors on whitespace, so an aria-label with a space
// is matched by reading the attribute, not by a selector string.
const labeledSelect = (root, label) => [...root.querySelectorAll('select')]
  .find((s) => s.getAttribute('aria-label') === label);

test('T14 a model pick leaves the popover open; onClosed not called', async () => {
  let closed = 0;
  const host = await mountChip(providerRoom(), { onClosed: () => { closed++; } });
  chipButton(host).click();
  await sleep(60);
  assert.ok(panel(), 'the popover opened');
  const row = [...panel().querySelectorAll('[data-model-row]')][0];
  assert.ok(row, 'a model row is listed');
  row.click();
  await sleep(60);
  assert.ok(panel(), 'the popover closed on a model pick');
  assert.equal(closed, 0, 'onClosed ran while the popover stayed open');
  render(null, host);
  host.remove();
});

test('T15 effort and upstream picks leave the popover open', async () => {
  const host = await mountChip(providerRoom(), {});
  chipButton(host).click();
  await sleep(60);
  assert.ok(panel(), 'the popover opened');
  const effort = labeledSelect(panel(), 'Reasoning effort');
  assert.ok(effort, 'the effort select is not in the popover');
  await slimPick(effort, 'high');
  assert.ok(panel(), 'the popover closed on an effort pick');
  const upstream = labeledSelect(panel(), 'Upstream');
  assert.ok(upstream, 'the upstream select is not in the popover');
  await slimPick(upstream, 'up-a');
  assert.ok(panel(), 'the popover closed on an upstream pick');
  render(null, host);
  host.remove();
});

test('T16 an agent options pick leaves the popover open', async () => {
  const host = await mountChip(agentRoom(), {});
  chipButton(host).click();
  await sleep(60);
  assert.ok(panel(), 'the popover opened');
  const toggle = panel().querySelector('button[role="switch"]');
  assert.ok(toggle, 'the agent option toggle is not in the popover');
  toggle.click();
  await sleep(60);
  assert.ok(panel(), 'the popover closed on an agent options pick');
  render(null, host);
  host.remove();
});

test('T17 Escape, the close button, and a click outside each close once', async () => {
  let closed = 0;
  const host = await mountChip(providerRoom(), { onClosed: () => { closed++; } });
  const reopen = async () => {
    chipButton(host).click();
    await sleep(60);
    assert.ok(panel(), 'the popover did not reopen');
  };
  await reopen();
  // Escape: the flow-mode Popover listens for it on the document; the
  // event bubbles up from the panel to it.
  const esc = new Ev('keydown', { bubbles: true });
  esc.key = 'Escape';
  panel().dispatchEvent(esc);
  await sleep(40);
  assert.equal(panel(), null, 'Escape did not close the popover');
  assert.equal(closed, 1, 'onClosed did not run exactly once for Escape');
  // The header close button.
  await reopen();
  const x = [...panel().querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Close thread settings');
  assert.ok(x, 'the close button is missing');
  x.click();
  await sleep(40);
  assert.equal(panel(), null, 'the close button did not close the popover');
  assert.equal(closed, 2, 'onClosed did not run exactly once for the close button');
  // A click outside: pointerdown on the document body.
  await reopen();
  doc.body.dispatchEvent(new Ev('pointerdown', { bubbles: true }));
  await sleep(40);
  assert.equal(panel(), null, 'a click outside did not close the popover');
  assert.equal(closed, 3, 'onClosed did not run exactly once for the outside click');
  render(null, host);
  host.remove();
});

test('T18 a persona pick closes the popover and calls onClosed once', async () => {
  let closed = 0;
  const host = await mountChip(providerRoom(), { onClosed: () => { closed++; } });
  chipButton(host).click();
  await sleep(60);
  assert.ok(panel(), 'the popover opened');
  const option = panel().querySelector('[role="listbox"][aria-label="Persona"] [role="option"] button');
  assert.ok(option, 'no persona row is listed');
  option.click();
  await sleep(60);
  assert.equal(panel(), null, 'the popover stayed open on a persona pick');
  assert.equal(closed, 1, 'onClosed did not run exactly once');
  render(null, host);
  host.remove();
});

// P4: the persona section header is one link, not a title plus a link.
test('P4 PersonaList header is a single Manage personas link', async () => {
  const host = await mountChip(providerRoom(), {});
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  assert.ok(dlg, 'the popover opened');
  const link = [...dlg.querySelectorAll('a')].find((a) => a.textContent.trim() === 'Manage personas');
  assert.ok(link, 'the Manage personas link is missing');
  assert.equal(link.getAttribute('href'), '#/settings/personas');
  assert.equal([...dlg.querySelectorAll('a')].filter((a) => a.textContent.trim() === 'Manage').length, 0,
    'the old Manage link is still there');
  render(null, host);
  host.remove();
});

// S1/S2: the studio output hint names the default folder under the line.
const drawWorkspace = (r, studio) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${WorkspaceBody} room=${r} studio=${studio} onDone=${() => {}} />`, host);
  return host;
};

test('S1 studio speech room names the audio default', () => {
  const r = room();
  state.boss = { workspace: '/data/boss' };
  let host = drawWorkspace(r, 'speech');
  assert.ok(host.textContent.includes('Default: /data/boss/audio'), `boss workspace hint missing: ${host.textContent}`);
  render(null, host); host.remove();
  state.boss = { workspace: '' };
  host = drawWorkspace(r, 'speech');
  assert.ok(host.textContent.includes('Default: NusaBoss workspace/audio'), `fallback hint missing: ${host.textContent}`);
  render(null, host); host.remove();
  state.boss = null;
});

test('S2 studio image room names the image default', () => {
  const r = room();
  state.boss = { workspace: '/data/boss' };
  let host = drawWorkspace(r, 'image');
  assert.ok(host.textContent.includes('Default: /data/boss/image'), `boss workspace hint missing: ${host.textContent}`);
  render(null, host); host.remove();
  state.boss = { workspace: '' };
  host = drawWorkspace(r, 'image');
  assert.ok(host.textContent.includes('Default: NusaBoss workspace/image'), `fallback hint missing: ${host.textContent}`);
  render(null, host); host.remove();
  state.boss = null;
});

// #268: the Workspace picker's Recent tab shares the working-directory and
// studio output lists — one localStorage key, newest first, removable rows,
// and a pick that validates the folder before it binds.
const RECENT_KEY = 'nusashell.recentFolders';
const seedRecent = (paths) => localStorage.setItem(RECENT_KEY, JSON.stringify(paths));
const recentStored = () => JSON.parse(localStorage.getItem(RECENT_KEY) || 'null');
const drawWorkspacePick = (r, studio, onDone = () => {}) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${WorkspaceBody} room=${r} studio=${studio} onDone=${onDone} />`, host);
  return host;
};
const tab = (host, label) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('role') === 'tab' && b.textContent.trim() === label);
const removeButtons = (host) => [...host.querySelectorAll('button')].filter((b) => b.getAttribute('aria-label') === 'Remove from recent');

test('W1 Recent tab lists stored folders newest-first with a remove button each', async () => {
  seedRecent(['/one', '/two']);
  const host = drawWorkspacePick(room());
  await sleep(30);
  tab(host, 'Recent').click();
  await sleep(20);
  const rows = [...host.querySelectorAll('button')].filter((b) => (b.getAttribute('title') || '').startsWith('/'));
  assert.deepEqual(rows.map((b) => b.getAttribute('title')), ['/one', '/two'], 'rows show the full path in stored order');
  assert.equal(removeButtons(host).length, 2, 'each row has a remove button');
  localStorage.removeItem(RECENT_KEY);
  render(null, host); host.remove();
});

test('W2 Recent tab empty state says exactly "No recent folders yet."', async () => {
  localStorage.removeItem(RECENT_KEY);
  const host = drawWorkspacePick(room());
  await sleep(30);
  tab(host, 'Recent').click();
  await sleep(20);
  assert.ok(host.textContent.includes('No recent folders yet.'), `empty state missing: ${host.textContent}`);
  render(null, host); host.remove();
});

test('W3 removing a Recent row drops it from the list and from storage', async () => {
  seedRecent(['/one', '/two']);
  const host = drawWorkspacePick(room());
  await sleep(30);
  tab(host, 'Recent').click();
  await sleep(20);
  removeButtons(host)[0].click();
  await sleep(20);
  assert.deepEqual(recentStored(), ['/two'], 'storage dropped the removed path');
  assert.equal(removeButtons(host).length, 1, 'the row is gone');
  localStorage.removeItem(RECENT_KEY);
  render(null, host); host.remove();
});

test('W4 picking a Recent folder validates it, binds the workspace, and closes', async () => {
  seedRecent(['/ws/keep']);
  const r = room();
  let done = 0;
  const host = drawWorkspacePick(r, undefined, () => { done++; });
  await sleep(30);
  tab(host, 'Recent').click();
  await sleep(20);
  const row = [...host.querySelectorAll('button')].find((b) => b.getAttribute('title') === '/ws/keep');
  row.click();
  await sleep(50);
  assert.equal(r.sel.workspace, '/ws/keep', 'the workspace bound the picked path');
  assert.equal(done, 1, 'the popover closed');
  assert.deepEqual(recentStored(), ['/ws/keep'], 'the pick stayed recorded');
  localStorage.removeItem(RECENT_KEY);
  render(null, host); host.remove();
});

test('W5 a missing Recent folder shows the not-found error and the row stays', async () => {
  seedRecent(['/gone']);
  const r = room();
  const host = drawWorkspacePick(r);
  await sleep(30);
  tab(host, 'Recent').click();
  await sleep(20);
  const row = [...host.querySelectorAll('button')].find((b) => b.getAttribute('title') === '/gone');
  row.click();
  await sleep(50);
  assert.ok(host.textContent.includes('Folder not found'), `not-found error missing: ${host.textContent}`);
  assert.equal(r.sel.workspace, '', 'nothing bound');
  assert.equal(removeButtons(host).length, 1, 'the row stays removable');
  localStorage.removeItem(RECENT_KEY);
  render(null, host); host.remove();
});

test('W6 "Use this folder" records the pick into the shared recent list', async () => {
  localStorage.removeItem(RECENT_KEY);
  const r = room();
  let done = 0;
  const host = drawWorkspacePick(r, undefined, () => { done++; });
  await sleep(50);
  const use = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Use this folder');
  assert.ok(use && !use.disabled, 'Use this folder is ready after the browse lands');
  use.click();
  await sleep(30);
  assert.equal(r.sel.workspace, '/ws', 'the browsed folder bound');
  assert.equal(done, 1, 'the popover closed');
  assert.deepEqual(recentStored(), ['/ws'], 'the pick was recorded');
  localStorage.removeItem(RECENT_KEY);
  render(null, host); host.remove();
});

// #351: the Workspace picker fills its fixed-height popover — the Recent
// list grows between the tablist and the footer and scrolls itself, so the
// footer sits at the panel's bottom.
test('W7 the Recent tab list fills the panel between the tablist and footer and scrolls itself', async () => {
  seedRecent(['/one', '/two']);
  const host = drawWorkspacePick(room());
  await sleep(30);
  tab(host, 'Recent').click();
  await sleep(20);
  const list = [...host.querySelectorAll('*')].find((n) => /\boverflow-y-auto\b/.test(n.className || ''));
  assert.ok(list, 'the Recent list is the scroll owner');
  assert.match(list.className, /\bflex-1\b/, 'the list grows');
  assert.match(list.className, /\bmin-h-0\b/, 'the list can shrink');
  assert.doesNotMatch(list.className, /\bh-72\b/, 'the list has no fixed height');
  localStorage.removeItem(RECENT_KEY);
  render(null, host); host.remove();
});
