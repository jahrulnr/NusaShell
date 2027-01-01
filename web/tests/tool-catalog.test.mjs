// Settings → Tools (#422): three tabs — MCP servers, Browser (setup,
// profiles, logins), and the tool catalog. The catalog groups tools by
// their server, pages a group fifty rows at a time, and keeps what the
// owner left open across visits. toolcatalog.js keeps that state in the
// module, so each scenario imports it with a query string: a fresh copy of
// the state, the same components and stores.
import { mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';

installDOM();
mockApi({});

// settings.js pulls in the markdown sanitizer, whose vendor bundle degrades
// in this shim document; a no-op hook is enough to load it.
const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};

const { SettingsView, SettingsNav } = await import('../components/settings.js');
const { toolGroups } = await import('../components/toolcatalog.js');
const { McpServers, BrowserLogins } = await import('../components/mcp.js');
const { state } = await import('../lib/store.js');
const { skillsRouteState } = await import('../lib/skills.js');

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

let host = null;
const mount = (node) => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
afterEach(() => {
  if (host) { render(null, host); host.remove(); host = null; }
});

// A fresh copy of toolcatalog.js per scenario: its `kept` state (last read,
// search, open groups, page counts) starts empty while preact, the API
// client, and the components stay the shared instances.
let catalogSeq = 0;
const freshCatalog = () => import(`../components/toolcatalog.js?case=${++catalogSeq}`);

const tool = (name, over = {}) => ({
  name,
  description: over.description ?? `Does ${name}.`,
  parameters: over.parameters,
  permission: over.permission ?? 'agent',
  enabled: over.enabled ?? true,
  server: over.server,
  external: over.external ?? false,
});

const CATALOG = [
  tool('read_file', {
    description: 'Reads a file from the workspace.',
    parameters: { type: 'object', properties: { path: { type: 'string' } }, required: ['path'] },
  }),
  tool('board_cards', { server: 'board', description: 'Lists the board’s cards.' }),
  tool('board_card', { server: 'board', description: 'Shows one board card.' }),
  tool('gh_search', { server: 'github', external: true, description: 'Searches GitHub.' }),
];

const searchBox = () => [...host.querySelectorAll('input')]
  .find((el) => el.getAttribute('aria-label') === 'Search tools');
const type = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };
const headButton = (label) => [...host.querySelectorAll('button[aria-expanded]')]
  .find((b) => b.querySelector('.font-medium')?.textContent === label);
const rowButton = (name) => [...host.querySelectorAll('button[aria-expanded]')]
  .find((b) => b.querySelector('.font-mono')?.textContent.trim() === name);
const mountedRows = () => host.querySelectorAll('.break-all').length;
const groupLabels = () => [...host.querySelectorAll('.font-medium')].map((el) => el.textContent);
const retryButton = () => [...host.querySelectorAll('button')].find((b) => b.textContent === 'Retry');

// ---------- toolGroups ----------

test('toolGroups orders own tools, built-in servers, then the owner’s', () => {
  const groups = toolGroups([
    tool('t1'),
    tool('t2', { server: 'memory' }),
    tool('t3', { server: 'board' }),
    tool('t4', { server: 'github', external: true }),
  ]);
  assert.deepEqual(groups.map((g) => g.server || '(own)'), ['(own)', 'board', 'memory', 'github']);
  assert.deepEqual(groups.map((g) => g.external), [false, false, false, true]);
});

test('an external server named like a built-in is still its own group', () => {
  const groups = toolGroups([
    tool('a', { server: 'board' }),
    tool('b', { server: 'board', external: true }),
  ]);
  assert.equal(groups.length, 2);
  assert.deepEqual(groups.map((g) => g.external), [false, true]);
  assert.deepEqual(groups[0].tools.map((t) => t.name), ['a']);
  assert.deepEqual(groups[1].tools.map((t) => t.name), ['b']);
});

test('a group keeps the order its tools came in', () => {
  const groups = toolGroups([
    tool('second', { server: 'x' }),
    tool('first', { server: 'x' }),
    tool('own'),
  ]);
  const g = groups.find((g) => g.server === 'x');
  assert.deepEqual(g.tools.map((t) => t.name), ['second', 'first']);
});

// ---------- the rendered catalog ----------

test('the catalog tab groups tools by server with counts and badges', async () => {
  mockApi({ 'GET /api/tools': { data: CATALOG } });
  state.route = { view: 'settings', section: 'catalog' };
  mount(html`<${SettingsView} />`);
  await until(() => skillsRouteState() !== 'loading', 'the skills probe did not settle');
  await until(() => !host.querySelector('.skeleton'), 'the catalog skeleton never cleared');

  const tab = host.querySelector('[role="tab"][aria-selected="true"]');
  assert.ok(tab?.textContent.includes('Tool catalog'), `the selected tab is "${tab?.textContent}"`);

  const heads = [...host.querySelectorAll('button[aria-expanded]')]
    .map((b) => ({ label: b.querySelector('.font-medium')?.textContent, text: b.textContent }))
    .filter((h) => h.label);
  assert.deepEqual(heads.map((h) => h.label), ['NusaShell', 'Board', 'github']);
  assert.ok(heads[0].text.includes('1 tool'), `NusaShell count: ${heads[0].text}`);
  assert.ok(heads[1].text.includes('2 tools'), `Board count: ${heads[1].text}`);
  assert.ok(heads[2].text.includes('Added by you'), 'the external group lost its badge');
  for (const name of ['read_file', 'board_cards', 'board_card', 'gh_search']) {
    assert.equal(host.textContent.includes(name), false, `${name} showed before its group opened`);
  }
});

test('opening a group lists its tools; opening a tool shows all of it', async () => {
  mockApi({ 'GET /api/tools': { data: CATALOG } });
  const { ToolCatalog } = await freshCatalog();
  mount(html`<${ToolCatalog} />`);
  await until(() => !host.querySelector('.skeleton'), 'the catalog skeleton never cleared');

  const head = headButton('NusaShell');
  assert.ok(head, 'no NusaShell group');
  assert.equal(head.getAttribute('aria-expanded'), 'false');
  head.click();
  await until(() => host.textContent.includes('read_file'), 'the group did not open');
  assert.equal(headButton('NusaShell').getAttribute('aria-expanded'), 'true');

  rowButton('read_file').click();
  await until(() => !!host.querySelector('.rawtext'), 'the parameters never showed');
  const full = [...host.querySelectorAll('p')].find((p) => p.textContent === 'Reads a file from the workspace.');
  assert.ok(full, 'the whole description never showed');
  const pre = host.querySelector('.rawtext');
  assert.equal(pre.getAttribute('aria-label'), 'Parameters');
  assert.ok(pre.textContent.includes('"path"'), 'the parameters are not the tool’s schema');
});

test('permission and enabled show only their badges', async () => {
  mockApi({
    'GET /api/tools': {
      data: [
        tool('sys_tool', { permission: 'system' }),
        tool('agent_tool', { permission: 'agent' }),
        tool('off_tool', { enabled: false }),
      ],
    },
  });
  const { ToolCatalog } = await freshCatalog();
  mount(html`<${ToolCatalog} />`);
  await until(() => !host.querySelector('.skeleton'), 'the catalog skeleton never cleared');
  headButton('NusaShell').click();
  await until(() => rowButton('sys_tool'), 'the group did not open');

  const sys = rowButton('sys_tool').textContent;
  assert.ok(sys.includes('App only'), 'a system tool lost its App only badge');
  assert.equal(sys.includes('Off'), false, 'a system tool showed Off');

  const agent = rowButton('agent_tool').textContent;
  assert.equal(agent.includes('App only'), false, 'an agent tool showed App only');
  assert.equal(agent.includes('Off'), false, 'an agent tool showed Off');

  const off = rowButton('off_tool').textContent;
  assert.ok(off.includes('Off'), 'a disabled tool lost its Off badge');
});

test('a search opens only the groups that match, rows already showing', async () => {
  mockApi({ 'GET /api/tools': { data: CATALOG } });
  const { ToolCatalog } = await freshCatalog();
  mount(html`<${ToolCatalog} />`);
  await until(() => !host.querySelector('.skeleton'), 'the catalog skeleton never cleared');

  type(searchBox(), 'read file');
  await until(() => host.textContent.includes('read_file'), 'the match never showed');
  const labels = groupLabels();
  assert.ok(labels.includes('NusaShell'), 'the matching group is gone');
  assert.equal(labels.includes('Board'), false, 'a group without a match stayed');
  assert.equal(labels.includes('github'), false, 'a group without a match stayed');
  for (const name of ['board_cards', 'board_card', 'gh_search']) {
    assert.equal(host.textContent.includes(name), false, `${name} showed without a match`);
  }
});

test('a search with no match says so', async () => {
  mockApi({ 'GET /api/tools': { data: CATALOG } });
  const { ToolCatalog } = await freshCatalog();
  mount(html`<${ToolCatalog} />`);
  await until(() => !host.querySelector('.skeleton'), 'the catalog skeleton never cleared');

  type(searchBox(), 'zzzz');
  await until(() => host.textContent.includes('No tools match'), 'the empty answer never showed');
  assert.ok(host.textContent.includes('No tools match “zzzz”'), `unexpected text: ${host.textContent.slice(0, 200)}`);
});

test('a huge group pages its rows, and a matching search still pages', async () => {
  const bulk = Array.from({ length: 5000 }, (_, i) =>
    tool('bulk_' + String(i).padStart(4, '0'), { server: 'bulk', description: `Bulk tool ${i}` }));
  mockApi({ 'GET /api/tools': { data: bulk } });
  const { ToolCatalog } = await freshCatalog();
  mount(html`<${ToolCatalog} />`);
  await until(() => !host.querySelector('.skeleton'), 'the catalog skeleton never cleared');

  assert.equal(mountedRows(), 0, 'a closed group mounted rows');
  headButton('Bulk').click();
  await until(() => mountedRows() === 50, 'the first page did not mount fifty rows');

  const more = () => [...host.querySelectorAll('button')].find((b) => b.textContent === 'Show 50 more');
  assert.ok(more(), 'no Show more button under the first page');
  more().click();
  await until(() => mountedRows() === 100, 'the second page did not mount one hundred rows');

  type(searchBox(), 'bulk');
  await until(() => mountedRows() === 50, 'a search matching all did not page to fifty');
});

test('a missing catalog has no retry; a failed read offers one that works', async () => {
  mockApi({ 'GET /api/tools': [404, { code: 'not_found', detail: 'no catalog' }] });
  const { ToolCatalog: Missing } = await freshCatalog();
  mount(html`<${Missing} />`);
  await until(() => host.textContent.includes('No tool catalog'), 'the 404 state never showed');
  assert.equal(retryButton(), undefined, 'the 404 offered a retry');
  render(null, host); host.remove(); host = null;

  let gets = 0;
  mockApi({
    'GET /api/tools': () => (++gets === 1 ? [500, { code: 'boom', detail: 'read failed' }] : { data: CATALOG }),
  });
  const { ToolCatalog: Failing } = await freshCatalog();
  mount(html`<${Failing} />`);
  await until(() => host.textContent.includes('Could not load tools'), 'the 500 state never showed');
  const retry = retryButton();
  assert.ok(retry, 'the 500 offered no retry');
  retry.click();
  await until(() => headButton('NusaShell'), 'the retry never loaded the list');
});

test('an empty catalog says no tools are registered', async () => {
  mockApi({ 'GET /api/tools': { data: [] } });
  const { ToolCatalog } = await freshCatalog();
  mount(html`<${ToolCatalog} />`);
  await until(() => host.textContent.includes('No tools are registered'), 'the empty state never showed');
});

test('leaving and returning keeps the tools and the search, with no skeleton', async () => {
  mockApi({ 'GET /api/tools': { data: CATALOG } });
  const mod = await freshCatalog();
  mount(html`<${mod.ToolCatalog} />`);
  await until(() => !host.querySelector('.skeleton'), 'the first load never settled');
  type(searchBox(), 'read file');
  await until(() => host.textContent.includes('read_file'), 'the search never showed');

  render(null, host); host.remove(); host = null;
  mount(html`<${mod.ToolCatalog} />`);
  assert.equal(host.querySelector('.skeleton'), null, 'the skeleton came back over held tools');
  const input = searchBox();
  assert.ok(input, 'the search box never came back');
  assert.equal(input.getAttribute('value'), 'read file', 'the search text was lost');
  assert.ok(host.textContent.includes('read_file'), 'the tools did not come back at once');
});

// ---------- routes and the nav ----------

test('the three sections pick their tab and all highlight Tools in the nav', async () => {
  mockApi({
    'GET /api/tools': { data: CATALOG },
    'GET /api/mcp-servers': { data: [] },
    'GET /api/browser/install': { missing: false, execPath: '/usr/bin/chromium', verified: true, methods: [], searched: '/usr/bin' },
    'GET /api/browser/profiles': { data: [] },
    'GET /api/browser/logins': { data: [] },
  });
  for (const [section, label] of [['tools', 'MCP servers'], ['browser', 'Browser'], ['catalog', 'Tool catalog']]) {
    state.route = { view: 'settings', section };
    mount(html`<div class="flex"><${SettingsNav} /><${SettingsView} /></div>`);
    await until(() => {
      const t = host.querySelector('[role="tab"][aria-selected="true"]');
      return !!t && t.textContent.includes(label);
    }, `the ${section} section never selected "${label}"`);
    const current = host.querySelector('a[aria-current="page"]');
    assert.equal(current?.getAttribute('href'), '#/settings/tools', `${section} did not highlight Tools`);
    render(null, host); host.remove(); host = null;
  }
});

// ---------- MCP servers and browser logins ----------

test('no MCP servers shows the empty state with one add button', async () => {
  mockApi({ 'GET /api/mcp-servers': { data: [] } });
  mount(html`<${McpServers} />`);
  await until(() => host.textContent.includes('No MCP servers yet'), 'the empty state never showed');
  const adds = [...host.querySelectorAll('button')].filter((b) => b.textContent.includes('Add server'));
  assert.equal(adds.length, 1, `expected one Add server button, saw ${adds.length}`);
});

test('a failed MCP servers re-read keeps the rows and says so', async () => {
  const srv = {
    id: 'srv1', name: 'github', transport: 'http', url: 'https://mcp.example.com/mcp',
    enabled: true, status: { connected: true, tools: 3 }, updatedAt: '2025-01-01T00:00:00Z',
  };
  let gets = 0;
  mockApi({
    'GET /api/mcp-servers': () => (++gets === 1 ? { data: [srv] } : [500, { code: 'boom', detail: 'read failed' }]),
    'PATCH /api/mcp-servers/srv1': { ok: true },
  });
  mount(html`<${McpServers} />`);
  await until(() => host.textContent.includes('github'), 'the server row never showed');

  const sw = [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Enable github');
  assert.ok(sw, 'no enable toggle for the server');
  sw.click();
  await until(() => host.textContent.includes('Could not refresh MCP servers'), 'the refresh failure never showed');
  assert.ok(host.textContent.includes('github'), 'the server row was lost on the failed re-read');
});

test('a failed logins re-read keeps the rows and says so', async () => {
  const login = { id: 'lg1', username: 'me@example.com', origin: 'https://example.com', profile: 'default' };
  let gets = 0;
  mockApi({
    'GET /api/browser/logins': () => (++gets === 1 ? { data: [login] } : [500, { code: 'boom', detail: 'read failed' }]),
    'DELETE /api/browser/logins/lg1': { ok: true },
  });
  mount(html`<${BrowserLogins} />`);
  await until(() => host.textContent.includes('me@example.com'), 'the login row never showed');

  const del = [...host.querySelectorAll('button')]
    .find((b) => (b.getAttribute('aria-label') || '').startsWith('Remove the login for'));
  assert.ok(del, 'no remove button for the login');
  del.click();
  await until(() => host.textContent.includes('Could not refresh logins'), 'the refresh failure never showed');
  assert.ok(host.textContent.includes('me@example.com'), 'the login row was lost on the failed re-read');
});
