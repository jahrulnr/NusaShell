// The thread-settings chip: its label, its sections in order, the warn
// dot, the project branch, and close-on-pick — over the same DOM double
// and store fixtures the picker tests use.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { threadSettingsLabel, ThreadSettingsChip, ContextBar } from '../components/threadsettings.js';
import { WorkspaceBody } from '../components/pickers.js';

let ws;

const MODE = { id: 'mode', name: 'Mode', type: 'boolean', current: 'false', choices: [{ value: 'plan', name: 'Plan' }, { value: 'code', name: 'Code' }] };

before(() => {
  mockApi({
    'GET /api/providers/or/upstreams': { data: [{ slug: 'up-a', name: 'Upstream A' }] },
    'GET /api/providers/or/media-capabilities': { media: 'image', status: 'unsupported', aggregated: false, endpoint: '', endpoints: [], options: [], providerOptions: [], unavailable: [], fetchedAt: '' },
    'GET /api/commands': { data: [] },
    'GET /api/fs/browse': { path: '', parent: '', entries: [], roots: [] },
    'GET /api/approval-rules': { data: [] },
    'GET /api/conversations/c_ts/agent-options': { data: [MODE], status: 'ready' },
    'PATCH /api/conversations/c_ts': (call) => ({ id: 'c_ts', title: 'Room', workspace: '', ...call.body }),
    'GET /api/conversations/c_ts': { id: 'c_ts', title: 'Room', workspace: '', runtime: 'harness', providerId: 'or', modelId: '' },
    'GET /api/conversations/c_ts/messages': { messages: [], effectiveStart: 0, total: 0 },
    'GET /api/providers': { data: [] },
    'GET /api/agents': { data: [] },
    'GET /api/context': { estimate: 0, total: 0 },
  });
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
// Section headings are the small faint labels the chip draws; the bodies'
// own titles use other classes, so this picks out exactly the chip's.
const headings = (root) => [...root.querySelectorAll('div')]
  .filter((el) => /\btext-xs\b/.test(el.className || '') && /\btext-faint\b/.test(el.className || '') && !el.children.length)
  .map((el) => el.textContent.trim());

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

test('T6 sections in order on an agent room', async () => {
  state.agentModels = { devin: { status: 'ready', report: 'ready', list: [{ id: 'devin-model[high]', name: 'Devin Model', current: true }] } };
  const host = await mountChip(agentRoom());
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  assert.ok(dlg, 'the popover opened');
  const got = headings(dlg).filter((h) => ['Model', 'Effort', 'Agent options', 'Persona', 'Workspace', 'Context'].includes(h));
  const want = ['Model', 'Effort', 'Agent options', 'Persona', 'Workspace', 'Context'];
  assert.deepEqual([...new Set(got)], want);
  render(null, host);
  host.remove();
});

test('T7 fresh room drops Persona; studio room swaps Model for Generation', async () => {
  const fresh = { id: '', sel: {}, info: {}, agentOptions: { status: 'idle', list: [], report: 'ready', error: null }, ctx: {} };
  let host = await mountChip(fresh, { fresh: true });
  chipButton(host).click();
  await sleep(60);
  let got = headings(panel());
  assert.ok(!got.includes('Persona'), 'no Persona section on a fresh thread');
  assert.ok(!panel().textContent.includes('New persona'), 'no New persona link on a fresh thread');
  render(null, host);
  host.remove();

  host = await mountChip(studioRoom(), { studio: 'image' });
  chipButton(host).click();
  await sleep(60);
  got = headings(panel());
  assert.ok(got.includes('Generation'), 'the studio section is Generation');
  assert.ok(!got.includes('Model'), 'no Model section on a studio room');
  assert.ok(!got.includes('Persona'), 'no Persona section on a studio room');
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
  assert.ok(dlg.textContent.includes('Proj One'), 'the project is named');
  const edit = [...dlg.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Edit project');
  assert.ok(edit, 'the Edit project button is present');
  assert.equal(calls.filter((c) => c.url.includes('/api/fs/browse')).length, browsed, 'no folder browser mounted');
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
test('T12 popover panel and section wrappers carry the height classes', async () => {
  const host = await mountChip(providerRoom());
  chipButton(host).click();
  await sleep(60);
  const dlg = panel();
  assert.ok(dlg, 'the popover opened');
  assert.ok(/\bh-\[min\(75dvh,640px\)\]/.test(dlg.className), 'the panel has a definite height');
  assert.ok(/\bflex\b/.test(dlg.className) && /\bflex-col\b/.test(dlg.className), 'the panel is a flex column');
  assert.ok(!/\boverflow-y-auto\b/.test(dlg.className), 'the panel itself does not scroll');
  const primary = [...dlg.children].find((el) => /\bflex-1\b/.test(el.className || '') && /\bmin-h-0\b/.test(el.className || ''));
  assert.ok(primary, 'the Model section wrapper takes the remaining room');
  assert.ok(/\bflex-col\b/.test(primary.className), 'the Model section wrapper is a flex column');
  const tail = [...dlg.children].find((el) => /\boverflow-y-auto\b/.test(el.className || '') && /\bmax-h-\[45%\]/.test(el.className || ''));
  assert.ok(tail, 'the tail region is the one bounded scroller');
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
  // ModelBody fragment children → the flex-1 min-h-0 primary wrapper → panel.
  let el = list.parentElement;
  let sawFlexGrow = false;
  while (el && el !== dlg) {
    if (/\bflex-1\b/.test(el.className || '') && /\bmin-h-0\b/.test(el.className || '')) sawFlexGrow = true;
    el = el.parentElement;
  }
  assert.ok(sawFlexGrow, 'an ancestor gives the list a definite height (flex-1 min-h-0)');
  const wrap = list.closest('div.grid');
  assert.ok(wrap && /\bmin-h-0\b/.test(wrap.className || ''), 'the list grid row can shrink');
  render(null, host);
  host.remove();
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
