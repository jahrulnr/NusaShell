// #439 chapter B: an open screen follows the resource.changed notices —
// quiet, in-place re-reads with no skeleton flash, kept rows on a failed
// read, kept drafts, and status polls that sleep while the page is hidden.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { beforeEach, afterEach, mock, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
globalThis.innerHeight = 800;
globalThis.innerWidth = 1280;
// agents.js pulls the Markdown renderer through chat.js; patch before load.
const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { resourceChanged, revalidateResources } = await import('../lib/freshness.js');
const { state } = await import('../lib/store.js');
const { McpServers, BrowserLogins } = await import('../components/mcp.js');
const { BrowserProfiles } = await import('../components/browserprofiles.js');
const { Plugins } = await import('../components/plugins.js');
const { PluginAccounts } = await import('../components/pluginaccounts.js');
const { Channels } = await import('../components/channels.js');
const { Agents } = await import('../components/agents.js');

const until = async (ok, message, ms = 3500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

let host = null;
const mount = async (node) => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  await sleep(40);
  return host;
};
const unmount = () => { if (host) { render(null, host); host.remove(); host = null; } };

beforeEach(() => {
  doc.body.textContent = '';
  calls.length = 0;
  doc.hidden = false;
  state.toasts = [];
  state.personas = { items: [], status: 'loading', error: null };
  state.fusions = { items: [], status: 'loading', error: null };
  state.providers = { items: [], status: 'loading', error: null };
  state.projects = { items: [], status: 'loading', error: null };
  state.agents = { items: [], status: 'loading', error: null };
});
afterEach(() => {
  unmount();
  mock.timers.reset();
  doc.hidden = false;
  mockApi();
});

// ---- MCP servers and browser logins/profiles (mcp.js, browserprofiles.js) ----

const mcpServer = (name) => ({
  id: name, name, transport: 'stdio', command: 'run-' + name, args: [],
  enabled: true, status: { connected: true, tools: 2 },
});
const mcpGets = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/mcp-servers').length;

test('an mcp-server notice re-reads the list in place; a failed quiet read keeps the rows', async () => {
  let items = [mcpServer('srv-one')];
  let fail = false;
  mockApi({ 'GET /api/mcp-servers': () => fail ? [500, { code: 'x', detail: 'down' }] : { data: items } });
  const h = await mount(html`<${McpServers} />`);
  try {
    await until(() => h.textContent.includes('srv-one'), 'the server list never rendered');
    const before = mcpGets();
    items = [mcpServer('srv-two')];
    resourceChanged({ kind: 'mcp-server', id: 'srv-two' });
    await until(() => mcpGets() > before && h.textContent.includes('srv-two'), 'the notice never re-read the list', 4000);
    await sleep(30);
    assert.ok(!h.textContent.includes('srv-one'), 'the old row stayed after the re-read');
    assert.ok(!h.querySelector('.skeleton'), 'a skeleton flashed over held rows');

    fail = true;
    const kept = mcpGets();
    resourceChanged({ kind: 'mcp-server', id: 'srv-two' });
    await sleep(500); // past the 250 ms flush plus the fetch
    assert.equal(mcpGets(), kept + 1, 'the failed read never left');
    assert.ok(h.textContent.includes('srv-two'), 'the failed quiet read dropped the rows');
    assert.ok(!h.textContent.includes('Could not load MCP servers') && !h.textContent.includes('Could not refresh MCP servers'),
      'the failed quiet read surfaced an error');
    assert.ok(!h.querySelector('.skeleton'));
  } finally { unmount(); }
});

test('a notice during a pending first load, then a failed quiet read, shows the error — not a skeleton', async () => {
  // The bug the shared hook fixes: the quiet re-read supersedes the still
  // -pending first load, then fails. With nothing ever shown, that failure
  // is not quiet — the page must land on its error block, not wait on a
  // skeleton forever.
  const gates = [];
  let failQuiet = false;
  let n = 0;
  mockApi({
    'GET /api/mcp-servers': () => {
      n += 1;
      if (n === 1) return new Promise((resolve) => gates.push(() => resolve({ data: [] })));
      return failQuiet ? [500, { code: 'x', detail: 'quiet broke' }] : { data: [] };
    },
  });
  const h = await mount(html`<${McpServers} />`);
  try {
    assert.ok(h.querySelector('.skeleton'), 'the pending first load never skeletoned');
    await sleep(30); // let the mount effects subscribe before the notice
    failQuiet = true;
    resourceChanged({ kind: 'mcp-server', id: 'x' });
    await until(() => h.textContent.includes('Could not load MCP servers'), 'the failed quiet read left a skeleton', 4000);
    assert.ok(!h.querySelector('.skeleton'), 'the skeleton stayed over the error');
    // The stale first answer lands late and must stay dropped.
    gates[0]();
    await sleep(40);
    assert.ok(h.textContent.includes('Could not load MCP servers'), 'the stale first answer overwrote the error');
  } finally { unmount(); }
});

const loginGets = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/browser/logins')).length;

test('a browser-login notice re-reads the logins in place; a failed quiet read keeps them', async () => {
  let items = [{ id: 'l1', username: 'old@example.com', profile: 'work' }];
  let fail = false;
  mockApi({ 'GET /api/browser/logins': () => fail ? [500, { code: 'x', detail: 'down' }] : { data: items } });
  const h = await mount(html`<${BrowserLogins} />`);
  try {
    await until(() => h.textContent.includes('old@example.com'), 'the logins never rendered');
    const before = loginGets();
    items = [{ id: 'l1', username: 'new@example.com', profile: 'work' }];
    resourceChanged({ kind: 'browser-login', id: 'l1' });
    await until(() => loginGets() > before && h.textContent.includes('new@example.com'), 'the notice never re-read the logins', 4000);
    await sleep(30);
    assert.ok(!h.querySelector('.skeleton'), 'a skeleton flashed over held rows');

    fail = true;
    const kept = loginGets();
    resourceChanged({ kind: 'browser-login', id: 'l1' });
    await sleep(500);
    assert.equal(loginGets(), kept + 1, 'the failed read never left');
    assert.ok(h.textContent.includes('new@example.com'), 'the failed quiet read dropped the rows');
    assert.ok(!h.textContent.includes('Could not load logins') && !h.textContent.includes('Could not refresh logins'));
  } finally { unmount(); }
});

const profileGets = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/browser/profiles').length;

test('a browser-profile notice re-reads the profiles in place; a failed quiet read keeps them', async () => {
  let items = [{ name: 'work', running: false, tabs: 0, settings: {} }];
  let fail = false;
  mockApi({ 'GET /api/browser/profiles': () => fail ? [500, { code: 'x', detail: 'down' }] : { data: items } });
  const h = await mount(html`<${BrowserProfiles} />`);
  try {
    await until(() => h.textContent.includes('work'), 'the profiles never rendered');
    assert.ok(!h.textContent.includes('running'), 'the stopped profile already claimed to run');
    const before = profileGets();
    items = [{ name: 'work', running: true, tabs: 2, settings: {} }];
    resourceChanged({ kind: 'browser-profile', id: 'work' });
    await until(() => profileGets() > before && h.textContent.includes('running'), 'the notice never re-read the profiles', 4000);
    await sleep(30);
    assert.ok(h.textContent.includes('2 tabs'), 'the row did not take the new state');
    assert.ok(!h.querySelector('.skeleton'), 'a skeleton flashed over held rows');

    fail = true;
    const kept = profileGets();
    resourceChanged({ kind: 'browser-profile', id: 'work' });
    await sleep(500);
    assert.equal(profileGets(), kept + 1, 'the failed read never left');
    assert.ok(h.textContent.includes('running'), 'the failed quiet read dropped the rows');
    assert.ok(!h.textContent.includes('Could not load profiles') && !h.textContent.includes('Could not refresh profiles'));
  } finally { unmount(); }
});

// ---- plugins and plugin accounts ----

const plugin = (over = {}) => ({
  id: 'demo@direct', name: 'demo', marketplace: 'direct', version: '1.0.0', format: 'claude',
  title: 'Demo Plugin', description: 'before', problem: '', enabled: true,
  source: { kind: 'git', url: 'https://github.com/example/demo.git' },
  components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [], userConfig: [], unsupported: [], missing: [] },
  config: [], installedAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z',
  ...over,
});
const pluginGets = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/plugins').length;
const marketGets = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/plugin-marketplaces').length;
const skillGets = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/skills')).length;

test('a plugin notice re-reads plugins, marketplaces, and the catalog quietly', async () => {
  let items = [plugin()];
  let fail = false;
  mockApi({
    'GET /api/plugins': () => fail ? [500, { code: 'x', detail: 'down' }] : { data: items },
    'GET /api/git/install': { installed: true, canInstall: false },
    'GET /api/plugin-marketplaces': { data: [], suggested: [] },
    'GET /api/skills': { data: [] },
    'GET /api/mcp-runtime': { data: {} },
  });
  const h = await mount(html`<${Plugins} />`);
  try {
    await until(() => h.textContent.includes('Demo Plugin') && h.textContent.includes('before'), 'the plugins page never rendered');
    const bp = pluginGets(), bm = marketGets(), bs = skillGets();
    items = [plugin({ description: 'after' })];
    resourceChanged({ kind: 'plugin', id: 'demo@direct' });
    await until(() => pluginGets() > bp && marketGets() > bm && skillGets() > bs
      && h.textContent.includes('after'), 'the notice never re-read the page', 4000);
    await sleep(30);
    assert.ok(!h.textContent.includes('before'), 'the old description stayed');
    assert.ok(!h.querySelector('.skeleton'), 'a skeleton flashed over held rows');

    fail = true;
    const fp = pluginGets(), fm = marketGets(), fs = skillGets();
    resourceChanged({ kind: 'plugin', id: 'demo@direct' });
    await sleep(500);
    assert.equal(pluginGets(), fp + 1, 'the plugins re-read never left');
    assert.equal(marketGets(), fm + 1, 'the marketplaces re-read never left');
    assert.equal(skillGets(), fs + 1, 'the catalog re-read never left');
    assert.ok(h.textContent.includes('Demo Plugin'), 'the failed quiet read dropped the rows');
    assert.ok(!h.textContent.includes('Could not load plugins'), 'the failed quiet read surfaced an error');
  } finally { unmount(); }
});

// ---- plugin accounts (pluginaccounts.js mounted on its own) ----

const SCOPED = {
  id: 'email@nusashell-recommended', name: 'email', marketplace: 'nusashell-recommended',
  title: 'Email', description: '', version: '1.0.0', format: 'claude',
  config: [{ key: 'address', title: 'Email address', type: 'string', required: true }],
  presets: { setting: '', options: [] }, requiredWhen: [],
};
const APIPID = '/api/plugins/email%40nusashell-recommended/accounts';
const accountRow = (id, address) => ({
  id, state: 'ready',
  config: [{ key: 'address', value: address, type: 'string' }],
});
const accountGets = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith(APIPID)).length;

test('plugin accounts follow only their own plugin’s notices, quietly', async () => {
  let rows = [accountRow('work', 'old@example.com')];
  let fail = false;
  mockApi({
    [`GET ${APIPID}`]: () => fail ? [500, { code: 'x', detail: 'down' }] : { data: rows },
  });
  const h = await mount(html`<${PluginAccounts} plugin=${SCOPED} />`);
  try {
    await until(() => h.textContent.includes('work') && h.textContent.includes('old@example.com'), 'the accounts never rendered');
    const before = accountGets();
    // Another plugin's notice is none of this list's business.
    resourceChanged({ kind: 'plugin', id: 'other@market' });
    resourceChanged({ kind: 'plugin' }); // a marketplace write carries no id
    await sleep(500);
    assert.equal(accountGets(), before, 'a foreign plugin notice re-read the accounts');

    rows = [accountRow('work', 'new@example.com')];
    resourceChanged({ kind: 'plugin', id: 'email@nusashell-recommended' });
    await until(() => accountGets() > before && h.textContent.includes('new@example.com'), 'the plugin notice never re-read the accounts', 4000);
    await sleep(30);
    assert.ok(!h.querySelector('.skeleton'), 'a skeleton flashed over held rows');

    // A full revalidation re-reads too.
    const seen = accountGets();
    revalidateResources();
    await until(() => accountGets() > seen, 'the revalidation never re-read the accounts', 4000);

    // A failed quiet read keeps the rows and shows no error.
    fail = true;
    const kept = accountGets();
    resourceChanged({ kind: 'plugin', id: 'email@nusashell-recommended' });
    await sleep(500);
    assert.equal(accountGets(), kept + 1, 'the failed read never left');
    assert.ok(h.textContent.includes('new@example.com'), 'the failed quiet read dropped the rows');
    assert.ok(!h.textContent.includes('Could not load accounts'), 'the failed quiet read surfaced an error');
  } finally { unmount(); }
});

test('an account open for editing keeps its draft across a plugin notice', async () => {
  const rows = [accountRow('work', 'work@example.com')];
  mockApi({ [`GET ${APIPID}`]: { data: rows } });
  const h = await mount(html`<${PluginAccounts} plugin=${SCOPED} />`);
  try {
    await until(() => h.textContent.includes('work@example.com'), 'the accounts never rendered');
    const edit = [...h.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Edit');
    assert.ok(edit, 'the account row has no Edit');
    edit.click();
    await sleep(40);
    const field = [...h.querySelectorAll('label')].find((l) => l.textContent.includes('Email address'))?.querySelector('input');
    assert.ok(field, 'the account form never opened');
    field.value = 'typed-draft@example.com';
    field.dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(30);
    const before = accountGets();
    resourceChanged({ kind: 'plugin', id: 'email@nusashell-recommended' });
    await until(() => accountGets() > before, 'the plugin notice never re-read the accounts', 4000);
    await sleep(40);
    const again = [...h.querySelectorAll('label')].find((l) => l.textContent.includes('Email address'))?.querySelector('input');
    assert.ok(again, 'the editor closed on the notice');
    assert.equal(again.value ?? again.getAttribute('value'), 'typed-draft@example.com', 'the notice wiped the draft');
  } finally { unmount(); }
});

// ---- channels and agents: polls sleep while hidden ----

const waSettings = {
  enabled: true, ingestOnly: false, groupPolicy: 'mention',
  readReceipts: true, sendTyping: true, retentionDays: 0, sendPacing: 5, queueCap: 20,
};
const tgSettings = { enabled: false, tokenSet: false, botUsername: '', groupPolicy: 'mention' };
const waStatus = { name: 'whatsapp', label: 'WhatsApp', enabled: true, connected: false, state: 'offline' };
const tgStatus = { name: 'telegram', label: 'Telegram', enabled: false, connected: false, state: 'unpaired' };
const channelGets = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/channels').length;

test('channels polls only while visible, with one read the moment it is', async () => {
  mock.timers.enable({ apis: ['setInterval'] });
  try {
    mockApi({
      'GET /api/channels': { data: [waStatus, tgStatus] },
      'GET /api/settings': {},
      'GET /api/channels/whatsapp/settings': waSettings,
      'GET /api/channels/telegram/settings': tgSettings,
    });
    await mount(html`<${Channels} />`);
    try {
      await until(() => channelGets() === 1, 'the first channels read never landed');
      doc.hidden = true;
      doc.dispatchEvent(new Ev('visibilitychange'));
      mock.timers.tick(2500);
      await sleep(30);
      assert.equal(channelGets(), 1, 'a hidden page kept polling channels');
      doc.hidden = false;
      doc.dispatchEvent(new Ev('visibilitychange'));
      await until(() => channelGets() === 2, 'becoming visible owed no channels read');
      mock.timers.tick(2500);
      await until(() => channelGets() === 3, 'the visible poll never resumed');
    } finally { unmount(); }
  } finally { mock.timers.reset(); doc.hidden = false; }
});

const AGENT = { id: 'claude', name: 'Claude', command: 'claude-agent', args: [], policy: 'ask' };
const STATUS = { state: 'stopped', logs: [], authMethods: [], authNeeded: false, canLogout: false };
const updateDoc = (state) => ({ state, installedVersion: '', latestVersion: '', message: '', progress: null, elapsedSeconds: 0 });
const statusGets = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/agents/claude/status').length;
const updateGets = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/agents/claude/update').length;
const seedAgent = (update) => {
  state.agents = { items: [AGENT], status: 'ready', error: null };
  mockApi({
    'GET /api/agents/claude/update': update,
    'GET /api/agents/claude/status': STATUS,
    'GET /api/agents/detect': [],
  });
};

test('the agent runtime poll sleeps hidden and catches up on visible', async () => {
  mock.timers.enable({ apis: ['setInterval'] });
  try {
    seedAgent(updateDoc('current'));
    await mount(html`<${Agents} arg="claude" />`);
    try {
      await until(() => statusGets() === 1, 'the first status read never landed');
      doc.hidden = true;
      doc.dispatchEvent(new Ev('visibilitychange'));
      mock.timers.tick(3000);
      await sleep(30);
      assert.equal(statusGets(), 1, 'a hidden page kept polling the agent status');
      doc.hidden = false;
      doc.dispatchEvent(new Ev('visibilitychange'));
      await until(() => statusGets() === 2, 'becoming visible owed no status read');
      mock.timers.tick(3000);
      await until(() => statusGets() === 3, 'the visible status poll never resumed');
    } finally { unmount(); }
  } finally { mock.timers.reset(); doc.hidden = false; }
});

test('the agent update poll sleeps hidden and catches up on visible', async () => {
  mock.timers.enable({ apis: ['setTimeout'] });
  try {
    seedAgent(updateDoc('checking'));
    await mount(html`<${Agents} arg="claude" />`);
    try {
      // Fake timers are on before mount — Preact flushes effects through a
      // setTimeout fallback — then one tick lets the mount effects run.
      await sleep(30);
      mock.timers.tick(1);
      await until(() => updateGets() === 1, 'the first update read never landed');
      await sleep(30); // let arm() schedule the 2000 ms poll on the mock clock
      doc.hidden = true;
      doc.dispatchEvent(new Ev('visibilitychange'));
      mock.timers.tick(2000);
      await sleep(30);
      assert.equal(updateGets(), 1, 'a hidden page kept polling the update status');
      doc.hidden = false;
      doc.dispatchEvent(new Ev('visibilitychange'));
      await until(() => updateGets() === 2, 'becoming visible owed no update read');
      await sleep(30);
      mock.timers.tick(2000);
      await until(() => updateGets() === 3, 'the visible update poll never resumed');
    } finally { unmount(); }
  } finally { mock.timers.reset(); doc.hidden = false; }
});
