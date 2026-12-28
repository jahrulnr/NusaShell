// #398: the Plugins page — section order, entry action states from server
// fields, suggested marketplaces fetched only on Browse, the one setup
// dialog (install → settings → review → connecting), search across the
// three origins, and the failure independence of the two loads.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { Plugins } from '../components/plugins.js';

installDOM();

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

let host = null;
beforeEach(() => { doc.body.textContent = ''; state.toasts = []; });
afterEach(() => {
  if (host) { render(null, host); host.remove(); host = null; }
  mockApi();
});

const plugin = (over = {}) => ({
  id: 'demo@direct', name: 'demo', marketplace: 'direct', version: '1.0.0', format: 'claude',
  description: '', problem: '', enabled: false,
  source: { kind: 'git', url: 'https://github.com/example/demo.git' },
  components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [], userConfig: [], unsupported: [], missing: [] },
  config: [], installedAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z',
  ...over,
});

const entry = (over = {}) => ({
  name: 'demo', title: 'Demo Plugin', description: 'Does demo things.', version: '1.0.0',
  category: 'tools', publisher: 'Example', homepage: 'https://example.com/demo',
  source: { kind: 'git', url: 'https://github.com/example/demo.git', sha: '0123456789abcdef' },
  needs: [], systems: [], installable: true, reason: '',
  missing: [], installed: false, installedVersion: '', enabled: false,
  updateAvailable: false, otherInstalls: [],
  ...over,
});

const recommended = (entries) => ({ name: 'nusashell-recommended', title: 'Recommended', builtin: true, entries });

const addedMarket = (over = {}) => ({
  name: 'cli-anything', title: 'CLI Anything', description: 'Wraps command line tools.',
  source: { kind: 'git', url: 'https://github.com/example/cli-anything' },
  entries: [], addedAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-02T00:00:00Z',
  ...over,
});

const SUGGESTED = {
  name: 'claude-plugins-official', title: "Anthropic's official marketplace",
  description: 'Official Anthropic plugins.', url: 'https://github.com/anthropics/claude-plugins-official',
  plugins: 316, downloadMB: 10,
};

// mount renders the page against a table the test shapes: `plugins` and
// `markets` are the list answers, `pluginDetails` answers GET /api/plugins/:id,
// and `extra` routes override or add (order matters — a '/api/plugins/'
// prefix route must precede '/api/plugins' when both exist).
const mount = async ({ plugins = [], markets = [], suggested = [], pluginDetails = {}, pluginsError = false, marketsError = false, extra = {} } = {}) => {
  mockApi({
    'GET /api/git/install': { installed: true, canInstall: false },
    'GET /api/plugin-marketplaces': marketsError
      ? [500, { code: 'boom', detail: 'marketplaces down' }]
      : { data: markets, suggested },
    'GET /api/plugins': (call) => {
      if (call.url === '/api/plugins') {
        return pluginsError ? [500, { code: 'boom', detail: 'plugins down' }] : { data: plugins };
      }
      const pid = decodeURIComponent(call.url.slice('/api/plugins/'.length));
      const one = pluginDetails[pid] || plugins.find((p) => p.id === pid);
      return one || [404, { code: 'not_found', detail: 'no such plugin' }];
    },
    'GET /api/skills': { data: [] },
    'GET /api/mcp-runtime': { data: {} },
    ...extra,
  });
  if (host) { render(null, host); host.remove(); host = null; }
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Plugins} />`, host);
  // Wait for both loads: skeletons are gone and the header is up.
  await until(() => !doc.querySelector('.skeleton') && doc.body.textContent.includes('Plugins'), 'the plugins page never loaded');
};

const buttonByText = (text, root = doc) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);

test('missing Git blocks Git URLs and opens the platform guide while folder installs remain available', async () => {
  await mount({ suggested: [SUGGESTED], extra: { 'GET /api/git/install': {
    installed: false, canInstall: false, guide: 'Run this in Terminal on the Mac.', commands: ['xcode-select --install'],
  } } });
  await until(() => buttonByText('Installation guide'), 'the Git guide action never appeared');
  assert.notEqual(buttonByText('Browse').getAttribute('disabled'), null);
  buttonByText('Installation guide').click();
  await until(() => doc.body.textContent.includes('xcode-select --install'), 'the host command never appeared');
  assert.equal(buttonByText('Install Git'), undefined);
  assert.ok(buttonByText('Paste a folder path'));
});
const cardWith = (text) => [...doc.querySelectorAll('div.rounded-xl')]
  .filter((el) => el.textContent.includes(text))
  .sort((a, b) => a.textContent.length - b.textContent.length)[0];
// rowWith finds an installed PluginRow — its root is the px-4 py-3 block,
// not a rounded card, so cardWith would return the whole section instead.
const rowWith = (text) => [...doc.querySelectorAll('div.px-4.py-3')]
  .filter((el) => el.textContent.includes(text))
  .sort((a, b) => a.textContent.length - b.textContent.length)[0];
const sectionTitles = () => [...doc.querySelectorAll('h2')].map((h) => h.textContent.trim());
const dialogOpen = () => !!doc.querySelector('dialog')?.open;
// The shim's selector engine splits on whitespace, so attribute values with
// spaces (aria-label, placeholder) are found by getAttribute instead.
const searchInput = () => [...doc.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Search plugins');
const toggleFor = (name) => [...doc.querySelectorAll('button[role="switch"]')].find((b) => b.getAttribute('aria-label') === 'Enable ' + name);
const inputByPlaceholder = (ph) => [...doc.querySelectorAll('input')].find((i) => i.getAttribute('placeholder') === ph);
const setInput = (input, value) => {
  input.value = value;
  input.dispatchEvent(new Ev('input', { bubbles: true }));
};
const fieldInput = (labelText) => {
  const label = [...doc.querySelectorAll('label')].find((l) => l.textContent.includes(labelText));
  return label ? label.querySelector('input') : null;
};
const postsTo = (path) => calls.filter((c) => c.method === 'POST' && c.url === path);
const anyCall = (method, path) => calls.some((c) => c.method === method && c.url === path);

test('section order: fresh page leads with Recommended; an installed plugin leads with Installed', async () => {
  await mount({ markets: [recommended([entry()])] });
  let titles = sectionTitles();
  assert.ok(!titles.includes('Installed'), `fresh page shows Installed: ${titles}`);
  assert.ok(titles.indexOf('Recommended') < titles.indexOf('More plugins'), `order wrong: ${titles}`);
  assert.ok(titles.indexOf('More plugins') < titles.indexOf('Install from a link or folder'), `order wrong: ${titles}`);

  await mount({ plugins: [plugin({ enabled: true })], markets: [recommended([entry()])] });
  titles = sectionTitles();
  assert.equal(titles[0], 'Installed', `installed page does not lead with Installed: ${titles}`);
  assert.ok(titles.indexOf('Installed') < titles.indexOf('Recommended'), `order wrong: ${titles}`);
});

test('recommended cards show only what is not installed, with server-driven actions', async () => {
  const pid = (name) => name + '@nusashell-recommended';
  const needs = [
    { kind: 'service', name: 'Home Assistant 2026.8 or later', hint: 'Update Home Assistant.' },
    { kind: 'key', name: 'a long-lived access token', hint: 'Create one in your profile.' },
  ];
  await mount({
    plugins: [
      plugin({ id: pid('setup'), name: 'setup', marketplace: 'nusashell-recommended', title: 'Setup Plugin', config: [{ key: 'url', title: 'URL', type: 'string', required: true, missing: true }] }),
      plugin({ id: pid('off'), name: 'off', marketplace: 'nusashell-recommended', title: 'Off Plugin' }),
      plugin({ id: pid('ha'), name: 'ha', marketplace: 'nusashell-recommended', title: 'HA Plugin', enabled: true }),
      plugin({ id: pid('upd'), name: 'upd', marketplace: 'nusashell-recommended', title: 'Update Plugin', enabled: true }),
    ],
    markets: [recommended([
      entry({ name: 'fresh', title: 'Fresh Plugin', needs }),
      entry({ name: 'needs-git', title: 'Needs Git', missing: [{ name: 'git', hint: 'Install Git from git-scm.com, then restart NusaShell.' }] }),
      entry({ name: 'windows-only', title: 'Windows Only', installable: false, reason: 'Not available on Windows.' }),
      entry({ name: 'setup', title: 'Setup Plugin', installed: true, enabled: false }),
      entry({ name: 'off', title: 'Off Plugin', installed: true, enabled: false }),
      entry({ name: 'ha', title: 'HA Plugin', installed: true, enabled: true }),
      entry({ name: 'upd', title: 'Update Plugin', installed: true, enabled: true, updateAvailable: true, version: '1.1.0' }),
    ])],
  });

  // Only the three not-installed entries stay in Recommended — nothing twice.
  const recTitle = [...doc.querySelectorAll('h2')].find((h) => h.textContent === 'Recommended');
  const recSection = recTitle.closest('section');
  for (const gone of ['Setup Plugin', 'Off Plugin', 'HA Plugin', 'Update Plugin']) {
    assert.ok(!recSection.textContent.includes(gone), `${gone} still listed under Recommended`);
  }

  const fresh = cardWith('Fresh Plugin');
  assert.ok(buttonByText('Install', fresh), 'installable entry has no Install');
  assert.equal(buttonByText('Install', fresh).getAttribute('disabled'), null, 'installable entry Install is disabled');
  // Needs join with " · ", the card shows no version, and an entry that
  // needs nothing shows no needs line at all.
  assert.ok(fresh.textContent.includes('Needs: Home Assistant 2026.8 or later · a long-lived access token'), `needs line wrong: ${fresh.textContent}`);
  assert.ok(!fresh.textContent.includes('1.0.0'), 'recommended card shows a version');
  const bare = cardWith('Needs Git');
  assert.ok(!bare.textContent.includes('Needs:'), 'a needs-less card still shows a needs line');

  const needsGit = cardWith('Needs Git');
  const gitInstall = buttonByText('Install', needsGit);
  assert.notEqual(gitInstall?.getAttribute('disabled'), null, 'missing program did not disable Install');
  assert.ok(needsGit.textContent.includes('Install Git from git-scm.com'), 'missing program hint not shown');

  const win = cardWith('Windows Only');
  assert.ok(!buttonByText('Install', win), 'unavailable entry still shows Install');
  assert.ok(win.textContent.includes('Not available on Windows.'), 'unavailable reason not shown');
});

test('an installed recommended plugin lives only in Installed, carrying title, tag, and update', async () => {
  const pid = (name) => name + '@nusashell-recommended';
  await mount({
    plugins: [
      plugin({ id: pid('setup'), name: 'setup', marketplace: 'nusashell-recommended', title: 'Setup Plugin', enabled: false, config: [{ key: 'url', title: 'URL', type: 'string', required: true, missing: true }] }),
      plugin({ id: pid('upd'), name: 'upd', marketplace: 'nusashell-recommended', title: 'Update Plugin', enabled: true }),
    ],
    markets: [recommended([
      entry({ name: 'setup', title: 'Setup Plugin', installed: true, enabled: false }),
      entry({ name: 'upd', title: 'Update Plugin', installed: true, enabled: true, updateAvailable: true, version: '1.1.0' }),
    ])],
    pluginDetails: {
      [pid('setup')]: plugin({ id: pid('setup'), name: 'setup', marketplace: 'nusashell-recommended', title: 'Setup Plugin', enabled: false, config: [{ key: 'url', title: 'URL', type: 'string', required: true, missing: true }] }),
    },
  });

  const setupRow = rowWith('Setup Plugin');
  assert.ok(setupRow, 'installed row does not show the title');
  assert.ok(setupRow.textContent.includes('Recommended'), 'recommended tag missing');
  assert.ok(!setupRow.textContent.includes('@nusashell-recommended'), 'marketplace handle still shown');
  assert.ok(!setupRow.textContent.includes('Claude Code'), 'format chip on a recommended row');
  assert.ok(!toggleFor('Setup Plugin'), 'an unfinished plugin shows a switch that cannot turn it on');

  // Finish setup reopens the dialog at the step that is still open.
  buttonByText('Finish setup', setupRow).click();
  await until(() => doc.body.textContent.includes('Settings for Setup Plugin'), 'Finish setup did not open the settings step');
  doc.querySelector('button[aria-label="Close"]').click();
  await until(() => !dialogOpen(), 'the dialog did not close');

  const updRow = rowWith('Update Plugin');
  assert.ok(buttonByText('Update to 1.1.0', updRow), 'installed row lacks Update to x');
  assert.equal(toggleFor('Update Plugin')?.getAttribute('aria-checked'), 'true', 'enabled plugin toggle is off');
});

test('the built-in marketplace never lists under More plugins', async () => {
  await mount({
    markets: [
      recommended([entry({ name: 'ha', title: 'Home Assistant' })]),
      addedMarket({ entries: [entry({ name: 'cli-one', title: 'CLI One' })] }),
    ],
  });
  await until(() => doc.body.textContent.includes('cli-anything'), 'added marketplace never rendered');
  assert.ok(!doc.body.textContent.includes('nusashell-recommended'), 'builtin marketplace listed as added');
  assert.equal([...doc.querySelectorAll('button')].filter((b) => b.textContent.trim() === 'Refresh').length, 1, 'builtin marketplace got a Refresh');
  assert.equal([...doc.querySelectorAll('button')].filter((b) => b.textContent.trim() === 'Remove').length, 1, 'builtin marketplace got a Remove');
});

test('a suggested marketplace is not fetched before Browse is clicked', async () => {
  let added = false;
  const cli = addedMarket({ name: 'claude-plugins-official', title: "Anthropic's official marketplace" });
  await mount({
    suggested: [SUGGESTED],
    extra: {
      'POST /api/plugin-marketplaces': () => { added = true; return cli; },
    },
  });
  await until(() => doc.body.textContent.includes("Anthropic's official marketplace"), 'suggested row never rendered');
  assert.ok(!anyCall('POST', '/api/plugin-marketplaces'), 'a marketplace was added before Browse');
  assert.ok(doc.body.textContent.includes('316 plugins · about 10 MB download'), 'suggested facts missing');

  const row = cardWith("Anthropic's official marketplace");
  buttonByText('Browse', row).click();
  await until(() => added, 'Browse never added the marketplace');
  await sleep(30);
  const post = calls.find((c) => c.method === 'POST' && c.url === '/api/plugin-marketplaces');
  assert.deepEqual(post.body, { source: { kind: 'git', url: SUGGESTED.url } });
});

test('full happy path: install → settings → review → enable → connected', async () => {
  const mcpServer = (extra = {}) => ({ name: 'ha', runtimeName: 'plugin:ha', type: 'http', ...extra });
  const view = (over = {}) => plugin({
    id: 'ha@nusashell-recommended', name: 'ha', marketplace: 'nusashell-recommended',
    description: 'Controls Home Assistant devices.', version: '1.0.0', enabled: false,
    config: [
      { key: 'url', title: 'Home Assistant URL', type: 'string', required: true, missing: true },
      { key: 'token', title: 'Long-lived token', type: 'string', sensitive: true, required: true, missing: true },
    ],
    components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [mcpServer({ url: 'http://127.0.0.1:28700/api/mcp/assist' })] },
    ...over,
  });
  const configured = () => view({
    config: [
      { key: 'url', title: 'Home Assistant URL', type: 'string', required: true, set: true, value: 'http://127.0.0.1:28700' },
      { key: 'token', title: 'Long-lived token', type: 'string', sensitive: true, required: true, set: true },
    ],
    components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [mcpServer({ address: 'http://127.0.0.1:28700/api/mcp/assist' })] },
  });
  let runtime = {};
  await mount({
    markets: [recommended([entry({
      name: 'ha', title: 'Home Assistant',
      needs: [{ kind: 'service', name: 'Home Assistant 2026.8 or later', hint: 'Update Home Assistant.' }],
    })])],
    extra: {
      // Specific prefixes first: '/api/plugins/' catches :id routes, the bare
      // '/api/plugins' below only the install POST.
      'PATCH /api/plugins/': () => configured(),
      'POST /api/plugins/': (call) => call.url.endsWith('/enable')
        ? { view: { ...configured(), enabled: true }, mcpCommands: [], mcpAddresses: [{ name: 'ha', address: 'http://127.0.0.1:28700/api/mcp/assist' }] }
        : [404, { code: 'not_found', detail: 'no such route' }],
      'POST /api/plugins': () => view(),
      'GET /api/mcp-runtime': () => ({ data: runtime }),
    },
  });

  buttonByText('Install', cardWith('Home Assistant')).click();
  await until(() => doc.body.textContent.includes('Settings for Home Assistant'), 'settings step never appeared');
  const installPost = postsTo('/api/plugins')[0];
  assert.ok(installPost, 'install was never POSTed');
  assert.deepEqual(installPost.body, { marketplace: 'nusashell-recommended', name: 'ha' });

  setInput(fieldInput('Home Assistant URL'), 'http://127.0.0.1:28700');
  setInput(fieldInput('Long-lived token'), 'tok-123');
  await sleep(30); // let preact commit the drafts before Continue reads them
  buttonByText('Continue').click();
  await until(() => doc.body.textContent.includes('What Home Assistant will do'), 'review step never appeared');
  const patch = calls.find((c) => c.method === 'PATCH' && c.url.startsWith('/api/plugins/'));
  assert.deepEqual(patch?.body, { set: { url: 'http://127.0.0.1:28700', token: 'tok-123' }, unset: [] });
  assert.ok(doc.body.textContent.includes('NusaShell will connect to these addresses and send them what a thread asks for:'), 'address disclosure missing');
  assert.ok(doc.body.textContent.includes('http://127.0.0.1:28700/api/mcp/assist'), 'review does not show the address');

  runtime = { 'plugin:ha': { connected: true, tools: 28 } };
  buttonByText('Turn on').click();
  await until(() => doc.body.textContent.includes('28 tools are ready in every thread.'), 'connected state never rendered');
  const enable = calls.find((c) => c.method === 'POST' && c.url === '/api/plugins/ha%40nusashell-recommended/enable');
  assert.ok(enable, 'enable was never POSTed');
  assert.ok(buttonByText('Done'), 'no Done button on success');
  assert.ok(buttonByText('Start a thread'), 'no Start a thread button on success');
});

test('closing at settings and reopening resumes at the settings step', async () => {
  const p = plugin({
    id: 'ha@nusashell-recommended', name: 'ha', marketplace: 'nusashell-recommended', title: 'Home Assistant',
    config: [{ key: 'url', title: 'Home Assistant URL', type: 'string', required: true, missing: true }],
  });
  await mount({
    plugins: [p],
    markets: [recommended([entry({ name: 'ha', title: 'Home Assistant', installed: true, enabled: false })])],
    pluginDetails: { 'ha@nusashell-recommended': p },
  });
  buttonByText('Finish setup').click();
  await until(() => doc.body.textContent.includes('Settings for Home Assistant'), 'settings step never appeared');
  assert.ok(fieldInput('Home Assistant URL'), 'settings field missing');
  assert.equal(postsTo('/api/plugins').length, 0, 'reopening re-ran the install');
});

test('a connection error offers Retry, which enables again and can still connect', async () => {
  const p = plugin({
    id: 'srv@cli-anything', name: 'srv', marketplace: 'cli-anything', enabled: false,
    components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [{ name: 'srv', runtimeName: 'srv-x', command: 'run-srv', args: [] }], userConfig: [], unsupported: [], missing: [] },
  });
  const enabled = { ...p, enabled: true };
  let fail = true;
  await mount({
    plugins: [p],
    markets: [addedMarket({ entries: [entry({ name: 'srv', title: 'Srv Plugin', installed: true, enabled: false })] })],
    pluginDetails: { 'srv@cli-anything': enabled },
    extra: {
      'POST /api/plugins/': (call) => call.url.endsWith('/enable') ? { view: enabled, mcpCommands: [], mcpAddresses: [] } : [404, {}],
      'GET /api/mcp-runtime': () => ({ data: fail ? { 'srv-x': { error: 'connection refused' } } : { 'srv-x': { connected: true, tools: 3 } } }),
    },
  });

  // The toggle opens the dialog at review — a stdio program is always shown.
  toggleFor('srv').click();
  await until(() => doc.body.textContent.includes('What srv will do'), 'review step never appeared');
  assert.ok(!anyCall('POST', '/api/plugins/srv%40cli-anything/enable'), 'enable fired before Turn on');
  assert.ok(doc.body.textContent.includes('run-srv'), 'program not listed in review');

  buttonByText('Turn on').click();
  // The runtime reloads before enable answers, so the first reads already
  // carry this attempt's verdict — an error fails the step at once.
  await until(() => doc.body.textContent.includes('Could not connect'), 'failure state never rendered', 12000);
  assert.ok(doc.body.textContent.includes('srv could not start.'), 'kind-worded failure line missing');
  assert.ok(doc.body.textContent.includes('connection refused'), 'raw reason missing behind Details');
  assert.ok(!buttonByText('Leave it on'), 'Leave it on is gone — the X does that');
  fail = false;
  const retries = () => calls.filter((c) => c.method === 'POST' && c.url === '/api/plugins/srv%40cli-anything/enable').length;
  assert.equal(retries(), 1);
  buttonByText('Retry').click();
  await until(() => doc.body.textContent.includes('3 tools are ready in every thread.'), 'retry never connected');
  assert.equal(retries(), 2, 'Retry did not enable again');
});

test('the review step is not skipped for a builtin plugin', async () => {
  // Covered inside the happy path; this pins the review copy for an http
  // address on a recommended (builtin) entry.
  const p = plugin({
    id: 'ha@nusashell-recommended', name: 'ha', marketplace: 'nusashell-recommended', title: 'Home Assistant', enabled: false,
    components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [{ name: 'ha', runtimeName: 'plugin:ha', type: 'http', address: 'http://ha.local/api/mcp/assist' }], userConfig: [], unsupported: [], missing: [] },
  });
  await mount({
    plugins: [p],
    markets: [recommended([entry({ name: 'ha', title: 'Home Assistant', installed: true, enabled: false })])],
    pluginDetails: { 'ha@nusashell-recommended': p },
  });
  toggleFor('Home Assistant').click();
  await until(() => doc.body.textContent.includes('What Home Assistant will do'), 'review step never appeared');
  assert.ok(doc.body.textContent.includes('http://ha.local/api/mcp/assist'), 'address missing from review');
});

test('search covers installed, recommended, and added marketplaces; a miss offers the suggested search', async () => {
  await mount({
    plugins: [plugin({ id: 'demo-alpha@direct', name: 'demo-alpha', description: 'alpha demo' })],
    markets: [
      recommended([entry({ name: 'demo-beta', title: 'Demo Beta', description: 'beta demo' })]),
      addedMarket({ entries: [entry({ name: 'demo-gamma', title: 'Demo Gamma', description: 'gamma demo' })] }),
    ],
    suggested: [SUGGESTED],
  });
  setInput(searchInput(), 'demo');
  await until(() => cardWith('Demo Gamma'), 'search results never rendered');
  assert.ok(rowWith('demo-alpha').textContent.includes('Installed'), 'installed row lost its label');
  assert.ok(cardWith('Demo Beta').textContent.includes('Recommended'), 'recommended row lost its label');
  assert.ok(cardWith('Demo Gamma').textContent.includes('cli-anything'), 'marketplace row lost its label');

  setInput(searchInput(), 'zzz');
  await until(() => doc.body.textContent.includes('Nothing matches “zzz”.'), 'no-match state never rendered');
  const suggest = buttonByText("Search Anthropic's official marketplace");
  assert.ok(suggest, 'suggested-marketplace search button missing');
  assert.ok(doc.body.textContent.includes('316 plugins, about 10 MB to download.'), 'suggested download line missing');
});

test('a config 400 keeps the typed input', async () => {
  const p = plugin({
    id: 'ha@nusashell-recommended', name: 'ha', marketplace: 'nusashell-recommended', title: 'Home Assistant',
    config: [{ key: 'url', title: 'Home Assistant URL', type: 'string', required: true, missing: true }],
  });
  await mount({
    plugins: [p],
    markets: [recommended([entry({ name: 'ha', title: 'Home Assistant', installed: true, enabled: false })])],
    pluginDetails: { 'ha@nusashell-recommended': p },
    extra: { 'PATCH /api/plugins/': [400, { code: 'plugin_config_invalid', detail: 'url must be an http address' }] },
  });
  buttonByText('Finish setup').click();
  await until(() => doc.body.textContent.includes('Settings for Home Assistant'), 'settings step never appeared');
  setInput(fieldInput('Home Assistant URL'), 'http://127.0.0.1:28700');
  await sleep(30);
  buttonByText('Continue').click();
  await until(() => doc.body.textContent.includes('url must be an http address'), 'the 400 message never rendered');
  assert.equal(fieldInput('Home Assistant URL').value, 'http://127.0.0.1:28700', 'the typed value was lost');
});

test('one origin failing to load leaves the other usable', async () => {
  await mount({ pluginsError: true, markets: [recommended([entry({ name: 'ha', title: 'Home Assistant' })])] });
  assert.ok(doc.body.textContent.includes('Could not load plugins'), 'plugins error missing');
  assert.ok(buttonByText('Install', cardWith('Home Assistant')), 'recommended hidden by plugins failure');
  assert.ok(buttonByText('Retry'), 'plugins error has no Retry');

  await mount({ marketsError: true, plugins: [plugin({ enabled: true })] });
  assert.ok(doc.body.textContent.includes('Could not load marketplaces'), 'marketplaces error missing');
  assert.ok(doc.body.textContent.includes('demo'), 'installed list hidden by marketplaces failure');
  assert.ok(buttonByText('Retry'), 'marketplaces error has no Retry');
});

test('a saved secret is never rendered back', async () => {
  const p = plugin({
    enabled: true,
    config: [{ key: 'token', title: 'Token', type: 'string', sensitive: true, set: true, value: 's3cr3t-token' }],
  });
  await mount({ plugins: [p], pluginDetails: { 'demo@direct': p } });
  doc.querySelector('button.text-left').click();
  await until(() => doc.body.textContent.includes('Token'), 'config field never rendered');
  const input = fieldInput('Token');
  assert.equal(input?.getAttribute('type'), 'password', 'secret field is not a password input');
  assert.equal(input?.getAttribute('value'), '', 'secret value rendered into the input');
  assert.ok(!doc.body.textContent.includes('s3cr3t-token'), 'secret leaked into the page');
});

test('the toggle opens the dialog when there is something to show, and enables directly otherwise', async () => {
  const withServer = plugin({
    id: 'srv@direct', name: 'srv', marketplace: 'direct', enabled: false,
    components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [{ name: 'srv', runtimeName: 'srv-x', type: 'stdio', command: 'run-srv', args: [] }], userConfig: [], unsupported: [], missing: [] },
  });
  const plain = plugin({ id: 'plain@direct', name: 'plain', marketplace: 'direct', enabled: false });
  const plainOn = { ...plain, enabled: true };
  await mount({
    plugins: [withServer, plain],
    pluginDetails: { 'plain@direct': plainOn, 'srv@direct': { ...withServer, enabled: true } },
    extra: {
      'POST /api/plugins/': (call) => call.url.endsWith('/enable')
        ? { view: call.url.includes('plain') ? plainOn : { ...withServer, enabled: true }, mcpCommands: [], mcpAddresses: [] }
        : [404, {}],
    },
  });
  toggleFor('srv').click();
  await until(() => dialogOpen() && doc.body.textContent.includes('What srv will do'), 'toggle did not open the dialog');
  assert.ok(!anyCall('POST', '/api/plugins/srv%40direct/enable'), 'toggle enabled before review');

  doc.querySelector('button[aria-label="Close"]').click();
  await until(() => !dialogOpen(), 'the dialog did not close');
  toggleFor('plain').click();
  await until(() => anyCall('POST', '/api/plugins/plain%40direct/enable'), 'plain toggle never enabled directly');
  assert.ok(!dialogOpen(), 'plain toggle opened the dialog anyway');
});

test('an installed row shows the kind-worded failure with its raw reason and Retry', async () => {
  const p = plugin({
    enabled: true,
    components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [{ name: 'srv', runtimeName: 'srv-x', type: 'stdio', command: 'run-srv', args: [] }], userConfig: [], unsupported: [], missing: [] },
  });
  await mount({
    plugins: [p],
    pluginDetails: { 'demo@direct': { ...p } },
    extra: {
      'GET /api/mcp-runtime': () => ({ data: { 'srv-x': { error: 'boom goes the server', errorKind: 'unreachable' } } }),
      'POST /api/plugins/': (call) => call.url.endsWith('/enable') ? { view: p, mcpCommands: [], mcpAddresses: [] } : [404, {}],
    },
  });
  doc.querySelector('button.text-left').click();
  await until(() => doc.body.textContent.includes('Did not answer'), 'kind-worded failure never rendered');
  assert.ok(doc.body.textContent.includes('boom goes the server'), 'raw reason missing behind Details');
  assert.ok(!doc.body.textContent.includes('Could not connect:'), 'old raw-reason line still rendered');
  buttonByText('Retry').click();
  await until(() => anyCall('POST', '/api/plugins/demo%40direct/enable'), 'Retry never enabled');
});

test('a marketplace refusal in the dialog offers Add marketplace', async () => {
  const market = addedMarket({ name: 'cli-anything' });
  let added = false;
  await mount({
    extra: {
      'POST /api/plugins': [409, { code: 'plugin_source_is_marketplace', detail: 'https://github.com/example/cli-anything is a marketplace (cli-anything) with 2 plugin(s), not a plugin package — add it under More plugins instead' }],
      'POST /api/plugin-marketplaces': () => { added = true; return market; },
    },
  });
  buttonByText('Paste a Git URL or folder path').click();
  await until(() => inputByPlaceholder('Git URL or folder path'), 'the install form never opened');
  setInput(inputByPlaceholder('Git URL or folder path'), 'https://github.com/example/cli-anything');
  await sleep(30);
  buttonByText('Install').click();
  await until(() => doc.body.textContent.includes('not a plugin package'), 'the refusal never rendered');
  buttonByText('Add marketplace').click();
  await until(() => added, 'Add marketplace never fired');
  const post = calls.find((c) => c.method === 'POST' && c.url === '/api/plugin-marketplaces');
  assert.deepEqual(post.body, { source: { kind: 'git', url: 'https://github.com/example/cli-anything' } });
});

test('missing components warn on the row, with the marketplace hint only for direct sources', async () => {
  const missing = { skills: [], commands: [], agents: [], hooks: [], mcpServers: [], userConfig: [], unsupported: [], missing: ['skills: ./skills'] };
  await mount({
    plugins: [
      plugin({ id: 'rea@direct', name: 'rea', marketplace: 'direct', components: missing }),
      plugin({ id: 'cli@cli-anything', name: 'cli', marketplace: 'cli-anything', components: missing }),
      plugin({ id: 'clean@direct', name: 'clean', marketplace: 'direct' }),
    ],
  });
  const directRow = rowWith('rea');
  assert.ok(directRow.textContent.includes('Missing from this package: skills: ./skills.'), 'direct row misses the warning');
  assert.ok(directRow.textContent.includes('install it from its marketplace'), 'direct row misses the hint');
  const marketRow = rowWith('cli');
  assert.ok(marketRow.textContent.includes('Missing from this package: skills: ./skills.'), 'marketplace row misses the warning');
  assert.ok(!marketRow.textContent.includes('install it from its marketplace'), 'marketplace row shows the direct-only hint');
  assert.ok(!rowWith('clean').textContent.includes('Missing from this package'), 'a clean row shows the warning');
});

test('the bare format badge reads Plain and a direct Git row shows its origin', async () => {
  await mount({
    plugins: [
      plugin({
        id: 'bag@direct', name: 'bag', marketplace: 'direct', format: 'bare',
        source: { kind: 'git', url: 'https://github.com/morluto/rea.git', ref: '0123456789abcdef0123', sha: 'fedcba9876543210fedc' },
      }),
      plugin({ id: 'pkg@direct', name: 'pkg', marketplace: 'direct', format: 'bare', source: { kind: 'npm', package: 'demo-npm', version: '1.0.0' } }),
      plugin({ id: 'via@cli-anything', name: 'via', marketplace: 'cli-anything', format: 'claude', source: { kind: 'git', url: 'https://github.com/x/hidden.git' } }),
    ],
  });
  const bag = rowWith('bag');
  assert.ok(bag.textContent.includes('Plain'), 'bare format did not read Plain');
  assert.ok(!bag.textContent.includes('Folder'), 'bare format still reads Folder');
  const origin = 'https://github.com/morluto/rea.git · ref 0123456789ab · sha fedcba987654';
  assert.ok(bag.textContent.includes(origin), `origin line missing: ${bag.textContent}`);
  assert.ok(rowWith('pkg').textContent.includes('npm demo-npm@1.0.0'), 'npm origin missing');
  assert.ok(!rowWith('via').textContent.includes('hidden.git'), 'a marketplace row shows its source origin');
});

test('the dialog words a connect failure by errorKind; Details keeps the raw reason', async () => {
  const mk = (withConfig) => plugin({
    id: 'svc@direct', name: 'svc', marketplace: 'direct', enabled: false,
    config: withConfig ? [{ key: 'url', title: 'URL', type: 'string', required: true, set: true, value: 'http://x' }] : [],
    components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [{ name: 'svc', runtimeName: 'svc-x', type: 'http', address: 'http://x/mcp' }], userConfig: [], unsupported: [], missing: [] },
  });
  const mountFail = async (p, runtimeEntry) => {
    const on = { ...p, enabled: true };
    await mount({
      plugins: [p],
      pluginDetails: { 'svc@direct': on },
      extra: {
        'POST /api/plugins/': (call) => call.url.endsWith('/enable') ? { view: on, mcpCommands: [], mcpAddresses: [] } : [404, {}],
        'GET /api/mcp-runtime': () => ({ data: { 'svc-x': runtimeEntry } }),
      },
    });
    toggleFor('svc').click();
    await until(() => doc.body.textContent.includes('What svc will do'), 'review step never appeared');
    buttonByText('Turn on').click();
    await until(() => doc.body.textContent.includes('Could not connect'), 'failure state never rendered', 12000);
  };

  // unreachable with settings: the plain sentence plus the check hint.
  await mountFail(mk(true), { error: 'dial tcp 10.0.0.1:8123: i/o timeout', errorKind: 'unreachable' });
  assert.ok(doc.body.textContent.includes('svc did not answer. Check the address, and that it is running.'), 'unreachable line wrong');
  assert.ok(doc.body.textContent.includes('dial tcp 10.0.0.1:8123: i/o timeout'), 'raw reason missing behind Details');
  assert.ok(buttonByText('Change settings'), 'settings plugin lacks Change settings');
  assert.ok(buttonByText('Turn off'), 'fail footer lacks Turn off');
  assert.ok(!buttonByText('Leave it on'), 'Leave it on is gone — the X does that');

  // unauthorized without settings: the sign-in words, no check hint.
  await mountFail(mk(false), { error: 'MCP server answered 401 Unauthorized', errorKind: 'unauthorized' });
  assert.ok(doc.body.textContent.includes('svc refused the sign-in.'), 'unauthorized line wrong');
  assert.ok(!doc.body.textContent.includes('Check the key or token'), 'a settings-less plugin still shows the check hint');
  assert.ok(!buttonByText('Change settings'), 'settings-less plugin shows Change settings');
});

test('the settings step focuses the first empty required input', async () => {
  const p = plugin({
    id: 'ha@nusashell-recommended', name: 'ha', marketplace: 'nusashell-recommended', title: 'Home Assistant',
    // Manifest order: the token field is declared before the address.
    config: [
      { key: 'token', title: 'Token', type: 'string', sensitive: true, required: true, missing: true },
      { key: 'address', title: 'Address', type: 'string', required: true, missing: true },
    ],
  });
  await mount({
    plugins: [p],
    markets: [recommended([entry({ name: 'ha', title: 'Home Assistant', installed: true, enabled: false })])],
    pluginDetails: { 'ha@nusashell-recommended': p },
  });
  buttonByText('Finish setup').click();
  await until(() => doc.body.textContent.includes('Settings for Home Assistant'), 'settings step never appeared');
  await until(() => doc.activeElement?.getAttribute?.('data-config-key') === 'token', 'the first empty required input never took focus', 3000);
});

test('an enabled plugin whose server dropped says it reconnects on next use', async () => {
  const p = plugin({
    id: 'svc@direct', name: 'svc', marketplace: 'direct', enabled: true,
    components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [{ name: 'svc', runtimeName: 'svc-x', type: 'http', address: 'http://x/mcp' }], userConfig: [], unsupported: [], missing: [] },
  });
  await mount({
    plugins: [p],
    pluginDetails: { 'svc@direct': p },
    extra: { 'GET /api/mcp-runtime': () => ({ data: { 'svc-x': { connected: false, tools: 0 } } }) },
  });
  const row = rowWith('svc');
  assert.ok(row, 'installed row missing');
  row.querySelector('button').click();
  await until(() => row.textContent.includes('MCP servers'), 'details never expanded', 3000);
  assert.ok(row.textContent.includes('Not connected. It reconnects the next time a thread uses it.'), `wrong dropped-state text: ${row.textContent}`);
});
