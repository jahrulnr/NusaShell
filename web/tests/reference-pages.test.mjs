// #203 chapter 5: the global Settings pages offer the reference action
// only — every row is a ReferenceSource with drag=false (R key + tooltip,
// no draggable, no grip) and "Reference in message" in a "more" popover.
// The action routes through referenceInMessage to the last open thread.
import { readFileSync } from 'node:fs';
import { installDOM, doc, Ev, Element } from './dom.mjs';
installDOM();
globalThis.HTMLElement = Element;
import { mockApi, sleep, calls } from './env.mjs';
import { flushPagedCache } from './growth.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

class FakeObserver {
  constructor() { this.targets = new Set(); }
  observe(el) { this.targets.add(el); }
  unobserve(el) { this.targets.delete(el); }
  disconnect() { this.targets.clear(); }
}
globalThis.ResizeObserver = FakeObserver;

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, dismissToast } = await import('../lib/store.js');
const { room } = await import('../lib/chat.js');
const { McpServers } = await import('../components/mcp.js');
const { Skills } = await import('../components/skills.js');
const { Memory } = await import('../components/memory.js');
const { Automations } = await import('../components/automations.js');
const { resetSkillsRoute } = await import('../lib/skills.js');

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const keyR = (el) => fire(el, 'keydown', { key: 'r' });
const labelled = (root, label) => [...root.querySelectorAll('[aria-label]')].find((el) => el.getAttribute('aria-label') === label);
const menuRow = (root) => [...root.querySelectorAll('button')].find((b) => (b.textContent || '').trim() === 'Reference in message') || null;
const openMenu = async (host, what) => {
  const btn = labelled(host, what);
  assert.ok(btn, 'missing menu button: ' + what);
  btn.click();
  for (let i = 0; i < 200; i++) { if (menuRow(host)) return menuRow(host); await sleep(5); }
  assert.fail('the menu never opened for ' + what);
};

async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}

const iso = '2026-12-01T10:00:00Z';

beforeEach(async () => {
  await flushPagedCache();
  doc.body.innerHTML = '';
  calls.length = 0;
  state.toasts = [];
  state.pendingReferences = {};
  state.lastRoomId = 'c_last';
  state.route = { view: 'settings', section: 'skills' };
  state.rooms = {};
  room('c_last');
  state.projects = { items: [], status: 'ready', error: null };
  state.convs = { items: [], status: 'ready', error: null };
  state.providers = { status: 'ready', error: null, items: [] };
  state.agents = { status: 'ready', error: null, items: [{ id: 'devin', name: 'Devin' }] };
  state.fusions = { status: 'ready', error: null, items: [] };
  state.agentModels = {};
  resetSkillsRoute();
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  proto.onsubmit = null;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

// Every page row must be a ReferenceSource in action-only mode: the kind
// is on the wrapper, there is no draggable, and the tooltip offers R.
const assertActionOnly = (wrap, kind) => {
  assert.equal(wrap.getAttribute('data-reference-kind'), kind);
  assert.equal(wrap.getAttribute('draggable'), null, kind + ' row must not drag');
  assert.equal(wrap.getAttribute('data-tip'), 'Press R to reference in message');
};

test('an MCP server row offers the action and R, never a drag', async () => {
  mockApi({
    'GET /api/mcp-servers': { data: [
      { id: 's1', name: 'github', transport: 'stdio', command: 'npx', args: ['-y', 'srv'], enabled: true, status: { connected: true, tools: 2 } },
    ] },
  });
  const host = mount(html`<${McpServers} />`);
  try {
    await until('the server row', () => host.querySelector('[data-reference-kind="mcp"]'));
    const wrap = host.querySelector('[data-reference-kind="mcp"]');
    assertActionOnly(wrap, 'mcp');
    keyR(wrap.querySelector('button'));
    assert.deepEqual(state.pendingReferences['c_last'], [{ kind: 'mcp', id: 'github', name: 'github', detail: 'MCP server' }]);
    state.pendingReferences = {};
    await openMenu(host, 'Server actions: github');
    menuRow(host).click();
    assert.deepEqual(state.pendingReferences['c_last'], [{ kind: 'mcp', id: 'github', name: 'github', detail: 'MCP server' }]);
  } finally { unmount(host); }
});

test('the MCP reference menu sits in the row flow beside the toggle, which still enables', async () => {
  mockApi({
    'GET /api/mcp-servers': { data: [
      { id: 's1', name: 'github', transport: 'stdio', command: 'npx', args: ['-y', 'srv'], enabled: true, status: { connected: true, tools: 2 } },
    ] },
    'PATCH /api/mcp-servers/s1': {},
  });
  const host = mount(html`<${McpServers} />`);
  try {
    await until('the server row', () => host.querySelector('[data-reference-kind="mcp"]'));
    const menus = [...host.querySelectorAll('[aria-label]')].filter((el) => el.getAttribute('aria-label') === 'Server actions: github');
    assert.equal(menus.length, 1, 'one reference menu per server row');
    const toggle = labelled(host, 'Enable github');
    assert.ok(toggle, 'missing enable toggle');
    const slot = menus[0].parentElement;
    assert.ok(slot.classList.contains('relative'), 'the menu wrapper stays the popover anchor');
    assert.ok(!slot.classList.contains('absolute'), 'the menu must not overlay the row');
    const row = slot.parentElement;
    assert.equal(row, toggle.parentElement, 'menu and toggle share the row');
    assert.ok(row.classList.contains('flex'), 'they sit in the row flex layout');
    const kids = [...row.children];
    const edit = kids.find((k) => k.classList.contains('flex-1'));
    assert.ok(edit && kids.indexOf(edit) < kids.indexOf(slot) && kids.indexOf(slot) < kids.indexOf(toggle),
      'the menu sits between the edit button and the toggle');
    toggle.click();
    await until('the enable call', () => calls.some((c) => c.method === 'PATCH' && c.url === '/api/mcp-servers/s1'));
    const patch = calls.find((c) => c.method === 'PATCH' && c.url === '/api/mcp-servers/s1');
    assert.deepEqual(patch.body, { enabled: false });
  } finally { unmount(host); }
});

test('an MCP server without a name keeps its toggle but offers no reference action', async () => {
  mockApi({
    'GET /api/mcp-servers': { data: [
      { id: 's2', name: '', transport: 'http', url: 'https://mcp.example.com', enabled: true, status: { connected: true, tools: 1 } },
    ] },
    'PATCH /api/mcp-servers/s2': {},
  });
  const host = mount(html`<${McpServers} />`);
  try {
    await until('the server row', () => [...host.querySelectorAll('[role="switch"]')].length === 1);
    assert.equal(host.querySelector('[data-reference-kind]'), null, 'a nameless server is not a reference source');
    const menus = [...host.querySelectorAll('[aria-label]')].filter((el) => (el.getAttribute('aria-label') || '').startsWith('Server actions'));
    assert.equal(menus.length, 0, 'no reference menu without a name');
    const toggle = host.querySelector('[role="switch"]');
    assert.ok(toggle, 'the toggle still renders');
    toggle.click();
    await until('the enable call', () => calls.some((c) => c.method === 'PATCH' && c.url === '/api/mcp-servers/s2'));
    const patch = calls.find((c) => c.method === 'PATCH' && c.url === '/api/mcp-servers/s2');
    assert.deepEqual(patch.body, { enabled: false });
  } finally { unmount(host); }
});

test('an enabled server that is still starting says Connecting, not an error', async () => {
  mockApi({
    'GET /api/mcp-servers': { data: [
      { id: 's3', name: 'github', transport: 'http', url: 'https://mcp.example.com', enabled: true, status: { starting: true } },
    ] },
  });
  const host = mount(html`<${McpServers} />`);
  try {
    await until('the server row', () => host.querySelector('[data-reference-kind="mcp"]'));
    const row = host.querySelector('[data-reference-kind="mcp"]');
    const note = [...row.querySelectorAll('div')].map((d) => d.textContent).find((t) => t.includes('Connecting'));
    assert.ok(note, 'starting server must say Connecting…');
    assert.ok(!row.textContent.includes('Not connected'), 'a starting server is not an error');
  } finally { unmount(host); }
});

const skillRow = (over = {}) => ({
  name: 'release-notes', description: 'Use when writing release notes',
  source: 'nusashell', group: 'learned', path: '/data/skills/release-notes/SKILL.md',
  level: 'agent', tracked: true, changed: false, changedCause: '', ...over,
});
const skillsPage = (items) => ({
  data: items, total: items.length, catalog: items.length,
  counts: { learned: items.length }, offset: 0, limit: 100,
  diagnostics: [], budget: { limit: 0, used: 0, remaining: 0 },
  reset: { learnedSkills: 0, proposals: 0, available: false },
});

test('a skill row with a path offers the action and R; one without renders plain', async () => {
  mockApi({
    'GET /api/skills': skillsPage([skillRow(), skillRow({ name: 'nopath', path: '' })]),
    'GET /api/skill-changes': { data: [] },
    'GET /api/settings': {},
  });
  const host = mount(html`<${Skills} />`);
  try {
    await until('the catalog rows', () => host.querySelectorAll('[data-catalog-row]').length === 2);
    const wraps = host.querySelectorAll('[data-reference-kind="skill"]');
    assert.equal(wraps.length, 1, 'only the row with a path is a reference source');
    assertActionOnly(wraps[0], 'skill');
    keyR(wraps[0].querySelector('button'));
    assert.deepEqual(state.pendingReferences['c_last'], [
      { kind: 'skill', id: '/data/skills/release-notes/SKILL.md', name: 'release-notes', detail: 'Use when writing release notes' },
    ]);
    state.pendingReferences = {};
    await openMenu(host, 'Skill actions: release-notes');
    menuRow(host).click();
    assert.equal(state.pendingReferences['c_last'].length, 1);
    const plain = [...host.querySelectorAll('[data-catalog-row]')].find((b) => b.dataset.catalogRow === 'nopath');
    assert.ok(plain, 'the path-less row still renders');
    assert.equal(plain.closest('[data-reference-kind]'), null, 'a skill without a path gets no wrapper');
  } finally { unmount(host); }
});

test('the skill reference menu sits in the row flow beside the selection button', async () => {
  mockApi({
    'GET /api/skills/release-notes': { data: { name: 'release-notes', digest: 'd1', tree: [] } },
    'GET /api/skills': skillsPage([skillRow(), skillRow({ name: 'nopath', path: '' })]),
    'GET /api/skill-changes': { data: [] },
    'GET /api/settings': {},
  });
  const host = mount(html`<${Skills} />`);
  try {
    await until('the catalog rows', () => host.querySelectorAll('[data-catalog-row]').length === 2);
    const wrap = host.querySelector('[data-reference-kind="skill"]');
    const select = wrap.querySelector('[data-catalog-row="release-notes"]');
    assert.ok(select, 'missing selection button');
    const menus = [...host.querySelectorAll('[aria-label]')].filter((el) => el.getAttribute('aria-label') === 'Skill actions: release-notes');
    assert.equal(menus.length, 1, 'one reference menu per skill row');
    const slot = menus[0].parentElement;
    assert.ok(slot.classList.contains('relative'), 'the menu wrapper stays the popover anchor');
    assert.ok(!slot.classList.contains('absolute'), 'the menu must not overlay the row');
    assert.equal(slot.parentElement, wrap);
    assert.equal(select.parentElement, wrap, 'selection button and menu share the row');
    assert.ok(wrap.classList.contains('flex'), 'they sit in the row flex layout');
    const kids = [...wrap.children];
    assert.ok(kids.indexOf(select) < kids.indexOf(slot), 'the menu sits after the selection button');
    select.click();
    await until('the selection', () => wrap.querySelector('[data-catalog-row="release-notes"]')?.getAttribute('aria-current') === 'true');
    keyR(select);
    assert.deepEqual(state.pendingReferences['c_last'], [
      { kind: 'skill', id: '/data/skills/release-notes/SKILL.md', name: 'release-notes', detail: 'Use when writing release notes' },
    ]);
    state.pendingReferences = {};
    await openMenu(host, 'Skill actions: release-notes');
    menuRow(host).click();
    assert.equal(state.pendingReferences['c_last'].length, 1, 'the menu row queued the same candidate');
  } finally { unmount(host); }
});

const mem = (over = {}) => ({
  id: 'm1', scope: 'global', type: 'user', name: 'editor', description: 'Owner uses Helix', body: 'b',
  source: 'owner', status: 'active', freshness: 'fresh', recalls: 0,
  createdAt: iso, updatedAt: iso, verifiedAt: iso, ...over,
});

test('a live memory row offers the action and R; an archived one does not', async () => {
  mockApi({
    'GET /api/settings': {},
    'GET /api/memories/reset-summary': { learnedSkills: 0, proposals: 0, available: false },
    'GET /api/memories': { data: [mem(), mem({ id: 'm2', name: 'old-note', status: 'archived' })], page: { total: 2, hasMore: false } },
    'GET /api/memory-suggestions': { data: [], pending: 0 },
  });
  const host = mount(html`<${Memory} />`);
  try {
    await until('the memory rows', () => host.querySelectorAll('[data-reference-kind="memory"]').length === 1);
    const wrap = host.querySelector('[data-reference-kind="memory"]');
    assertActionOnly(wrap, 'memory');
    keyR(wrap.querySelector('button'));
    assert.deepEqual(state.pendingReferences['c_last'], [{ kind: 'memory', id: 'm1', name: 'editor', detail: 'Owner uses Helix' }]);
    state.pendingReferences = {};
    await openMenu(host, 'Memory actions: editor');
    menuRow(host).click();
    assert.equal(state.pendingReferences['c_last'].length, 1);
    assert.ok(host.textContent.includes('old-note'), 'the archived row still renders');
  } finally { unmount(host); }
});

const auto = (over = {}) => ({
  id: 'au_1', name: 'Morning', prompt: 'Summarize.', agentId: 'devin', schedule: 'cron', cron: '0 9 * * *',
  timezone: 'UTC', thread: 'new', enabled: true, expired: false,
  createdAt: iso, updatedAt: iso, lastRun: null, ...over,
});

test('an automation row offers the action and R through its more popover', async () => {
  mockApi({
    'GET /api/automations': { data: [auto()], timezone: 'UTC' },
    'GET /api/chats': { data: [] },
  });
  const host = mount(html`<${Automations} arg="" />`);
  try {
    await until('the automation row', () => host.querySelector('[data-reference-kind="automation"]'));
    const wrap = host.querySelector('[data-reference-kind="automation"]');
    assertActionOnly(wrap, 'automation');
    keyR(wrap.querySelector('button'));
    assert.deepEqual(state.pendingReferences['c_last'], [{ kind: 'automation', id: 'au_1', name: 'Morning' }]);
    state.pendingReferences = {};
    await openMenu(host, 'Automation actions: Morning');
    menuRow(host).click();
    assert.deepEqual(state.pendingReferences['c_last'], [{ kind: 'automation', id: 'au_1', name: 'Morning' }]);
  } finally { unmount(host); }
});

test('the global pages carry no ad-hoc drag wiring', () => {
  for (const f of ['skills.js', 'mcp.js', 'memory.js', 'automations.js']) {
    const src = readFileSync(new URL('../components/' + f, import.meta.url), 'utf8');
    assert.ok(!/draggable|onDragStart|\bsetDrag\b/.test(src), f + ' has ad-hoc drag wiring');
  }
});

test('an MCP server still on its first connect says Connecting', async () => {
  mockApi({
    'GET /api/mcp-servers': { data: [
      { id: 's1', name: 'github', transport: 'stdio', command: 'npx', args: ['-y', 'srv'], enabled: true, status: { starting: true, tools: 0 } },
    ] },
  });
  const host = mount(html`<${McpServers} />`);
  try {
    await until('the server row', () => host.textContent.includes('github'));
    assert.ok(host.textContent.includes('Connecting…'), `starting server does not say Connecting: ${host.textContent}`);
    assert.ok(!host.textContent.includes('Not connected'), 'a starting server must not read as dropped');
  } finally { unmount(host); }
});
