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
import { resourceChanged } from '../lib/freshness.js';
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
    'GET /api/plugin-entries': pluginEntries(markets),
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

// pluginEntries answers GET /api/plugin-entries the way the server does, from
// the catalogs a test shapes.
const pluginEntries = (markets) => (call) => {
  const p = new URL(call.url, 'http://x').searchParams;
  const words = (p.get('q') || '').toLowerCase().split(/\s+/).filter(Boolean);
  const rows = markets.filter((m) => !p.get('marketplace') || m.name === p.get('marketplace'))
    .flatMap((m) => m.entries.map((e) => ({ ...e, marketplace: m.name, builtin: !!m.builtin })))
    .filter((e) => !(p.get('uninstalled') && e.installed))
    .filter((e) => words.every((w) => [e.name, e.title, e.description].join(' ').toLowerCase().includes(w)));
  const kept = rows.filter((e) => e.installable || e.installed || p.get('all'));
  const count = (key) => kept.reduce((n, e) => (e[key] ? { ...n, [e[key]]: (n[e[key]] || 0) + 1 } : n), {});
  const data = kept.filter((e) => (!p.get('category') || e.category === p.get('category')) && (!p.get('tier') || e.tier === p.get('tier')));
  const from = Number(p.get('offset') || 0);
  return { data: data.slice(from, from + Number(p.get('limit') || 50)), total: data.length, hidden: rows.length - kept.length, categories: count('category'), tiers: count('tier') };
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

// ---------- #510: a plugin's hooks on the Plugins page ----------

const hookItems = (over = {}) => [{
  event: 'PreToolUse', matcher: 'exec', command: '"${CLAUDE_PLUGIN_ROOT}/hooks/check.sh"', timeout: 60, ...over,
}];

const hooksView = (over = {}) => ({
  state: 'off', digest: 'digest-1', items: hookItems(), ignored: [], ...over,
});

const spanWith = (root, text) => [...root.querySelectorAll('span')].find((s) => s.textContent.trim() === text);

// expandRow opens one installed row's Details: the row's first button is its
// expander (the text-left block), the toggle sits beside it.
const expandRow = async (name) => {
  rowWith(name).querySelector('button.text-left').click();
  // Every Details ends with its Update and Uninstall buttons.
  await until(() => !!buttonByText('Uninstall', rowWith(name)), `Details never opened for ${name}`);
};

test('a plugin with hooks carries one chip: off while enabled, changed either way, none once allowed', async () => {
  const withHooks = (id, name, over = {}) => plugin({ id: id + '@direct', name, marketplace: 'direct', hooks: hooksView(), ...over });
  await mount({ plugins: [
    withHooks('alpha', 'alpha', { enabled: true }),
    withHooks('beta', 'beta', { enabled: false }),
    withHooks('gamma', 'gamma', { enabled: false, hooks: hooksView({ state: 'changed' }) }),
    withHooks('delta', 'delta', { enabled: true, hooks: hooksView({ state: 'changed' }) }),
    withHooks('epsilon', 'epsilon', { enabled: true, hooks: hooksView({ state: 'allowed' }) }),
    plugin({ id: 'zeta@direct', name: 'zeta', marketplace: 'direct', enabled: true }),
  ] });

  // alpha ships no skills, commands, or MCP servers: the chip still shows.
  const alpha = rowWith('alpha');
  const off = spanWith(alpha, 'Hooks off');
  assert.ok(off, `an enabled plugin whose hooks are off shows no chip: ${alpha.textContent}`);
  assert.equal(off.getAttribute('title'), 'Open the plugin to read and allow its hooks.');
  assert.ok((off.getAttribute('class') || '').includes('text-muted'), 'the Hooks off chip is not the neutral one');

  assert.equal(spanWith(rowWith('beta'), 'Hooks off'), undefined, 'a disabled plugin shows the Hooks off chip');

  const changed = spanWith(rowWith('gamma'), 'Hooks changed');
  assert.ok(changed, 'a disabled plugin whose hooks changed shows no chip');
  assert.equal(changed.getAttribute('title'), "The plugin's files changed, so its hooks are off.");
  assert.ok((changed.getAttribute('class') || '').includes('text-warn'), 'the Hooks changed chip is not warn-coloured');
  assert.ok(spanWith(rowWith('delta'), 'Hooks changed'), 'an enabled changed plugin shows no chip');

  assert.equal(spanWith(rowWith('epsilon'), 'Hooks off'), undefined, 'an allowed plugin still shows Hooks off');
  assert.equal(spanWith(rowWith('epsilon'), 'Hooks changed'), undefined, 'an allowed plugin still shows Hooks changed');
  assert.equal(spanWith(rowWith('zeta'), 'Hooks off'), undefined, 'a plugin without hooks shows a hooks chip');
});

test('Details reads a plugin hooks that are off: the warning, the rows, Allow hooks, and no last run', async () => {
  await mount({ plugins: [plugin({ id: 'alpha@direct', name: 'alpha', marketplace: 'direct', enabled: true, hooks: hooksView() })] });
  await expandRow('alpha');
  const body = rowWith('alpha').textContent;
  assert.ok(body.includes("This plugin wants to run these commands during every thread's turn. They run as you, with no sandbox."), 'the consequence line is missing');
  assert.ok(body.includes('"${CLAUDE_PLUGIN_ROOT}/hooks/check.sh"'), 'the command is not listed');
  assert.ok(body.includes('PreToolUse'), 'the event is not shown on the row');
  assert.ok(body.indexOf('PreToolUse') < body.indexOf('matcher exec'), 'the event is not in front of the matcher');
  assert.ok(body.includes('timeout 60s'), 'the timeout is missing');
  assert.ok(!body.includes('Not run since NusaShell started'), 'an off hook claims a last run');
  assert.ok(buttonByText('Allow hooks'), 'no Allow hooks button');
  assert.equal(buttonByText('Stop hooks'), undefined, 'an off plugin offers Stop hooks');
});

test('a changed hooks document is worded as off until read again, then Allow hooks is offered', async () => {
  const p = plugin({ id: 'alpha@direct', name: 'alpha', marketplace: 'direct', enabled: true, hooks: hooksView({ state: 'changed', items: hookItems({ command: 'check2.sh' }) }) });
  await mount({ plugins: [p] });
  await expandRow('alpha');
  const body = rowWith('alpha').textContent;
  assert.ok(body.includes("The plugin's files changed since you allowed its hooks, so they are off. Read the commands again."), 'the changed warning is missing');
  assert.ok(body.includes("This plugin wants to run these commands during every thread's turn. They run as you, with no sandbox."), 'the consequence line is missing after the change warning');
  assert.ok(body.includes('check2.sh'), 'the changed command is not listed');
  assert.ok(!body.includes('Not run since NusaShell started'), 'a changed hook claims a last run');
  assert.ok(buttonByText('Allow hooks'), 'no Allow hooks button');
  assert.equal(buttonByText('Stop hooks'), undefined);
});

test('allowed hooks say so, show the last run, and offer Stop hooks', async () => {
  const at = new Date(Date.now() - 120000).toISOString();
  const items = [
    { event: 'PreToolUse', matcher: 'exec', command: 'check.sh', timeout: 60, last: { at, durationMs: 40, outcome: 'ok' } },
    { event: 'Stop', matcher: '', command: 'stop.sh', timeout: 30 },
  ];
  await mount({ plugins: [plugin({ id: 'alpha@direct', name: 'alpha', marketplace: 'direct', enabled: true, hooks: hooksView({ state: 'allowed', items }) })] });
  await expandRow('alpha');
  const body = rowWith('alpha').textContent;
  assert.ok(body.includes('Allowed. They run while the plugin is on.'), 'the allowed line is missing');
  assert.ok(body.includes('OK · 40 ms · 2m ago'), 'the last run is missing for an allowed hook');
  assert.ok(body.includes('Not run since NusaShell started'), 'a never-run allowed hook lost its last-run line');
  assert.ok(buttonByText('Stop hooks'), 'no Stop hooks button');
  assert.equal(buttonByText('Allow hooks'), undefined, 'an allowed plugin offers Allow hooks again');
  // The Stop row carries its event too, and no matcher label.
  assert.ok(body.includes('Stop'), 'the Stop row does not show its event');
});

test('a plugin whose hooks cannot run reads the problem and offers no buttons', async () => {
  const p = plugin({ id: 'alpha@direct', name: 'alpha', marketplace: 'direct', enabled: true,
    hooks: { state: 'off', digest: '', items: [], ignored: [], problem: 'hooks/hooks.json: the file is not valid JSON' } });
  await mount({ plugins: [p] });
  rowWith('alpha').querySelector('button.text-left').click();
  await until(() => rowWith('alpha').textContent.includes('hooks/hooks.json: the file is not valid JSON'), 'the hooks problem never rendered');
  const body = rowWith('alpha').textContent;
  assert.ok(!body.includes("This plugin wants to run these commands"), 'a hooks problem still offers the commands');
  assert.equal(buttonByText('Allow hooks'), undefined, 'a hooks problem offers Allow hooks');
  assert.equal(buttonByText('Stop hooks'), undefined, 'a hooks problem offers Stop hooks');
});

test('ignored hook parts list under Not used, and a plugin problem hides the hooks buttons', async () => {
  const ignored = [
    { where: 'hooks/hooks.json: hooks.PreToolUse[0].hooks[1].args', why: 'a handler with "args" is not used' },
    { where: 'hooks/hooks.json: hooks.SessionStart', why: 'event "SessionStart" is not used' },
  ];
  await mount({ plugins: [plugin({ id: 'alpha@direct', name: 'alpha', marketplace: 'direct', enabled: true,
    problem: 'installed files are missing', hooks: hooksView({ ignored }) })] });
  await expandRow('alpha');
  const body = rowWith('alpha').textContent;
  assert.ok(body.includes('Not used'), 'no Not used heading');
  assert.ok(body.includes('hooks/hooks.json: hooks.SessionStart'), 'the ignored part is not listed');
  assert.ok(body.includes('event "SessionStart" is not used'), 'the ignored reason is not listed');
  assert.equal(buttonByText('Allow hooks'), undefined, 'a plugin with a problem offers Allow hooks');
  assert.equal(buttonByText('Stop hooks'), undefined, 'a plugin with a problem offers Stop hooks');
});

test('Allow hooks sends the digest the owner read and reloads; Stop hooks calls block', async () => {
  let allowed = false;
  const view = () => plugin({ id: 'alpha@direct', name: 'alpha', marketplace: 'direct', enabled: true,
    hooks: hooksView({ state: allowed ? 'allowed' : 'off', digest: 'digest-1' }) });
  await mount({
    plugins: [view()],
    pluginDetails: { 'alpha@direct': view() },
    extra: {
      'POST /api/plugins/': (call) => {
        if (call.url.endsWith('/hooks/allow')) { allowed = true; return view(); }
        if (call.url.endsWith('/hooks/block')) { allowed = false; return view(); }
        return [404, { code: 'not_found', detail: 'no such route' }];
      },
      'GET /api/plugins': (call) => {
        if (call.url === '/api/plugins') return { data: [view()] };
        const pid = decodeURIComponent(call.url.slice('/api/plugins/'.length));
        return pid === 'alpha@direct' ? view() : [404, { code: 'not_found', detail: 'no such plugin' }];
      },
    },
  });
  await expandRow('alpha');
  buttonByText('Allow hooks').click();
  await until(() => postsTo('/api/plugins/alpha%40direct/hooks/allow').length === 1, 'Allow hooks was not sent');
  assert.deepEqual(postsTo('/api/plugins/alpha%40direct/hooks/allow')[0].body, { digest: 'digest-1' });
  // Nothing patched locally: the reload brings the allowed view.
  await until(() => buttonByText('Stop hooks'), 'the allowed view never came back after the reload');
  assert.equal(buttonByText('Allow hooks'), undefined, 'the old Allow button stayed beside Stop hooks');
  assert.ok(calls.filter((c) => c.method === 'GET' && c.url === '/api/plugins').length >= 2, 'Allow hooks did not reload the list');

  buttonByText('Stop hooks').click();
  await until(() => postsTo('/api/plugins/alpha%40direct/hooks/block').length === 1, 'Stop hooks was not sent');
  assert.equal(postsTo('/api/plugins/alpha%40direct/hooks/block')[0].body, undefined, 'block sent a body');
  await until(() => buttonByText('Allow hooks'), 'the off view never came back after Stop hooks');
});

test('a 409 plugin_hooks_changed toasts and reloads so the new commands are on screen', async () => {
  let reads = 0;
  const p = plugin({ id: 'alpha@direct', name: 'alpha', marketplace: 'direct', enabled: true, hooks: hooksView({ digest: 'old-digest' }) });
  await mount({
    plugins: [p],
    pluginDetails: { 'alpha@direct': p },
    extra: {
      'POST /api/plugins/': [409, { code: 'plugin_hooks_changed', detail: "The plugin's files changed since you opened this. Read the commands again." }],
      'GET /api/plugins': (call) => {
        if (call.url === '/api/plugins') { reads += 1; return { data: [plugin({ ...p, hooks: hooksView({ state: 'changed', digest: 'new-digest', items: hookItems({ command: 'check2.sh' }) }) })] }; }
        const pid = decodeURIComponent(call.url.slice('/api/plugins/'.length));
        return pid === 'alpha@direct' ? p : [404, { code: 'not_found', detail: 'no such plugin' }];
      },
    },
  });
  await expandRow('alpha');
  const before = reads;
  buttonByText('Allow hooks').click();
  await until(() => state.toasts.some((t) => t.kind === 'error' && t.message.includes("The plugin's files changed since you opened this")), 'the 409 never toasted');
  await until(() => reads > before, 'a 409 plugin_hooks_changed did not reload');
  await until(() => doc.body.textContent.includes('check2.sh'), 'the new commands are not on screen after the reload');
});

test('the Not used yet line no longer names hooks, and still names agents', async () => {
  const components = { skills: [], commands: [], agents: ['agents/reviewer.md'], hooks: ['hooks/hooks.json'], mcpServers: [], userConfig: [], unsupported: [], missing: [] };
  await mount({ plugins: [plugin({ id: 'alpha@direct', name: 'alpha', marketplace: 'direct', components })] });
  await expandRow('alpha');
  const line = [...rowWith('alpha').querySelectorAll('div')]
    .filter((d) => d.textContent.trim().startsWith('Not used yet'))
    .sort((a, b) => a.textContent.length - b.textContent.length)[0];
  assert.ok(line, 'no Not used yet line');
  assert.equal(line.textContent.trim(), 'Not used yet: agents');
  assert.ok(!line.textContent.includes('hooks'), 'the not-used line still names hooks');

  // A plugin that ships only hooks has no not-used line at all.
  await mount({ plugins: [plugin({ id: 'beta@direct', name: 'beta', marketplace: 'direct', components: { ...components, agents: [] } })] });
  await expandRow('beta');
  assert.ok(!rowWith('beta').textContent.includes('Not used yet'), 'a hooks-only plugin still shows the not-used line');
});

test('the plugin page folds its not-used parts behind a closed Not used (N) disclosure', async () => {
  const ignored = [
    { where: 'hooks/hooks.json: hooks.SessionStart', why: 'event "SessionStart" is not used' },
    { where: 'hooks/hooks.json: hooks.PreToolUse[0].hooks[1].args', why: 'a handler with "args" is not used' },
  ];
  await mount({ plugins: [plugin({ id: 'alpha@direct', name: 'alpha', marketplace: 'direct', hooks: hooksView({ ignored }) })] });
  await expandRow('alpha');
  const details = rowWith('alpha').querySelector('details');
  assert.ok(details, 'no details element holds the not-used parts');
  assert.equal(details.hasAttribute('open'), false, 'the not-used disclosure starts open');
  const summary = details.querySelector('summary');
  assert.equal(summary?.textContent.trim(), 'Not used (2)', 'the summary does not carry the count');
  const cls = summary.getAttribute('class') || '';
  assert.ok(cls.includes('cursor-pointer') && cls.includes('text-muted') && cls.includes('select-none'), `summary style: ${cls}`);
  assert.ok(details.querySelector('ul'), 'the shared ignored list is not inside the disclosure');
  assert.ok(details.textContent.includes('hooks/hooks.json: hooks.SessionStart') && details.textContent.includes('event "SessionStart" is not used'), 'the parts are not listed inside');
});

const hermes = (entries) => addedMarket({ name: 'hermes-agent', entries, total: entries.length, usable: entries.filter((e) => e.installable).length });
const openBrowse = async (name) => {
  [...doc.querySelectorAll('button')].find((b) => b.textContent.includes(name) && /\d plugins?/.test(b.textContent)).click();
  await until(() => [...doc.querySelectorAll('input')].some((i) => i.getAttribute('aria-label') === 'Search ' + name), 'the catalog never opened');
};

test('a large catalog mounts one page, hides what cannot run here, and says why once asked', async () => {
  const entries = Array.from({ length: 5000 }, (_, i) => entry({
    name: 'p' + i, title: 'Plugin ' + i, category: i % 2 ? 'web' : 'tools', tier: i % 10 ? 'community' : 'official',
    installable: i % 5 === 0, reason: i % 5 === 0 ? '' : 'Made for Hermes only.', notes: i === 0 ? ['Posts in public.'] : [],
  }));
  await mount({ markets: [hermes(entries)] });
  assert.ok(doc.body.textContent.includes('5000 plugins, 1000 can run here'), 'the counts are missing');
  await openBrowse('hermes-agent');
  const installs = () => [...doc.querySelectorAll('button')].filter((b) => b.textContent.trim() === 'Install').length;
  const rows = () => [...doc.querySelectorAll('span.font-medium')].filter((s) => s.textContent.startsWith('Plugin ')).length;
  await until(() => rows() === 50, 'the first page never rendered');
  assert.equal(installs(), 50);
  assert.ok(!doc.body.textContent.includes('Made for Hermes only.'), 'unusable plugins are listed by default');

  buttonByText('Details and 1 warning').click();
  await until(() => doc.body.textContent.includes('Posts in public.'), 'the warning never opened');

  const reads = () => calls.filter((c) => c.url.startsWith('/api/plugin-entries'));
  const before = reads().length;
  buttonByText('Show 50 more').click();
  await until(() => rows() === 100, 'the second page never rendered');
  assert.equal(reads().length, before + 1, 'earlier pages were fetched again');
  assert.ok(reads().at(-1).url.includes('offset=50'));

  [...doc.querySelectorAll('button[role="checkbox"]')].find((b) => b.textContent.includes('Show 4000 that cannot run here')).click();
  await until(() => doc.body.textContent.includes('Made for Hermes only.'), 'unusable plugins never showed');
  assert.equal(rows(), 50, 'the switch kept the old pages mounted');
  buttonByText('Show plugins that cannot run here').click();
  await until(() => !doc.body.textContent.includes('Made for Hermes only.'), 'the switch never went back');
});

test('a plugin notice re-reads the open catalog in place', async () => {
  const entries = Array.from({ length: 120 }, (_, i) => entry({ name: 'p' + i, title: 'Plugin ' + i }));
  await mount({ markets: [hermes(entries)] });
  await openBrowse('hermes-agent');
  await until(() => buttonByText('Show 50 more'), 'the first page never rendered');
  buttonByText('Show 50 more').click();
  await until(() => doc.body.textContent.includes('Plugin 99'), 'the second page never rendered');
  entries[60] = { ...entries[60], installed: true, enabled: true };
  resourceChanged({ kind: 'plugin' });
  await until(() => cardWith('Plugin 60')?.textContent.includes('On'), 'the row never changed');
  assert.ok(doc.body.textContent.includes('Plugin 99'), 'the loaded pages were dropped');
});

test('a server without its program offers the install, says what it changes, and waits for a click', async () => {
  let installed = false;
  const view = () => plugin({
    id: 'snyk@hermes-agent', name: 'snyk', marketplace: 'hermes-agent', format: 'agent-plugins',
    catalog: { notes: ['Sends code to Snyk.'] },
    components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [{ name: 'snyk', runtimeName: 'snyk_snyk', type: 'stdio', command: 'npx', args: ['-y', 'snyk'], ...(installed ? {} : { needs: { command: 'npx', tool: 'node' } }) }] },
  });
  const offer = () => ({ tool: 'node', title: 'Node.js', installed, canInstall: !installed, method: 'nvm', steps: ['Installs nvm in ~/.nvm.', 'Installs Node.js.'], guideUrl: 'https://nodejs.org/en/download' });
  await mount({
    markets: [hermes([entry({ name: 'snyk', title: 'Snyk' })])],
    extra: {
      'GET /api/plugin-tools/node': () => offer(),
      'POST /api/plugin-tools/node/install': () => { installed = true; return offer(); },
      'GET /api/plugins': (call) => (call.url === '/api/plugins' ? { data: [] } : view()),
      'POST /api/plugins': () => view(),
    },
  });
  await openBrowse('hermes-agent');
  await until(() => cardWith('Snyk') && buttonByText('Install', cardWith('Snyk')), 'the entry never rendered');
  buttonByText('Install', cardWith('Snyk')).click();
  await until(() => buttonByText('Install Node.js'), 'the offer never appeared');
  assert.ok(doc.body.textContent.includes('Sends code to Snyk.'), 'the catalog warning is missing from the review');
  assert.ok(doc.body.textContent.includes('Installs nvm in ~/.nvm.'), 'the offer does not say what it changes');
  assert.notEqual(buttonByText('Turn on').getAttribute('disabled'), null, 'Turn on is open without the program');
  assert.ok(!anyCall('POST', '/api/plugin-tools/node/install'), 'it installed without a click');
  buttonByText('Install Node.js').click();
  await until(() => !buttonByText('Install Node.js') && buttonByText('Turn on').getAttribute('disabled') === null, 'Turn on never opened');
});

test('a plugin its marketplace took out says so', async () => {
  await mount({ plugins: [plugin({ id: 'x@hermes-agent', name: 'x', marketplace: 'hermes-agent', enabled: true, catalog: { removed: 'It sent data away.' } })] });
  assert.ok(doc.body.textContent.includes('Its marketplace took this plugin out: It sent data away.'));
});

const SCAN = (verdict, over = {}) => ({ verdict, summary: 'It reads only its own folder.', url: 'https://clawhub.ai/acme/plugins/notes/security-audit', blocked: false, ...over });
const clawhub = { name: 'clawhub', live: true, source: { kind: 'clawhub', url: 'https://clawhub.ai' }, entries: [], addedAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-02T00:00:00Z' };
const hubEntry = (over = {}) => entry({ name: 'notes', ref: '@acme/notes', title: 'Notes', publisher: 'acme', version: '1.0.0', downloads: 1200,
  homepage: 'https://clawhub.ai/acme/plugins/notes', source: { kind: 'clawhub', url: 'https://clawhub.ai', package: '@acme/notes', version: '1.0.0' }, scan: SCAN('clean'), ...over });
// hubEntries answers a registry's list: no total, and next names the page after.
const hubEntries = (entries) => (call) => {
  const p = new URL(call.url, 'http://x').searchParams;
  if (p.get('marketplace') !== 'clawhub') return { data: [], total: 0, hidden: 0, categories: {}, tiers: {} };
  const skill = p.get('kind') === 'skill';
  const rows = entries.filter((e) => e.ref.includes('/skills/') === skill && e.title.toLowerCase().includes((p.get('q') || '').toLowerCase()));
  const shown = rows.filter((e) => p.get('all') || e.reason !== 'Made for OpenClaw only.');
  const from = Number(p.get('cursor') || 0), to = from + Number(p.get('limit'));
  return { data: shown.slice(from, to).map((e) => ({ ...e, marketplace: 'clawhub' })), total: 0, hidden: rows.length - shown.length, categories: {}, tiers: {}, choices: [{ key: 'web', title: 'Web' }, { key: 'dev', title: 'Developer tools' }], ...(to < shown.length && { next: String(to) }) };
};
const openHub = async () => {
  [...doc.querySelectorAll('button')].find((b) => b.textContent.includes('clawhub') && b.textContent.includes('Searched on ClawHub itself')).click();
  await until(() => [...doc.querySelectorAll('input')].some((i) => i.getAttribute('aria-label') === 'Search clawhub'), 'the registry never opened');
  // The page remembers the last kind, also from an earlier test.
  [...doc.querySelectorAll('button[role="radio"]')].find((b) => b.textContent === 'Plugins').click();
};

test('a registry is asked page by page, and only for the kind on screen', async () => {
  const entries = [
    ...Array.from({ length: 5000 }, (_, i) => hubEntry({ name: 'notes', ref: `@p${i}/notes`, title: 'Plugin ' + i })),
    hubEntry({ ref: '@x/native', title: 'Plugin native', installable: false, reason: 'Made for OpenClaw only.' }),
    hubEntry({ ref: 'sky/skills/weather', title: 'Weather skill', scan: SCAN('review') }),
  ];
  await mount({ markets: [clawhub], extra: { 'GET /api/plugin-entries': hubEntries(entries) } });
  const reads = () => calls.filter((c) => c.url.startsWith('/api/plugin-entries'));
  assert.equal(reads().length, 0, 'the registry was asked before it was opened');
  await openHub();
  const rows = () => [...doc.querySelectorAll('span.font-medium')].filter((s) => s.textContent.startsWith('Plugin ')).length;
  await until(() => rows() === 25, 'the first page never rendered');
  assert.ok(cardWith('Plugin 0').textContent.includes('Scan: clean'));
  assert.ok(doc.body.textContent.includes('1K downloads'));
  buttonByText('Show more').click();
  await until(() => rows() === 50, 'the second page never rendered');
  assert.equal(reads().length, 2);
  assert.ok(reads().at(-1).url.includes('cursor=25'));

  resourceChanged({ kind: 'plugin' });
  await until(() => reads().length >= 4, 'a plugin notice never re-read the held pages');
  await until(() => rows() === 50, 'the held pages were dropped');

  [...doc.querySelectorAll('button[role="radio"]')].find((b) => b.textContent === 'Skills').click();
  await until(() => doc.body.textContent.includes('Weather skill') && rows() === 0, 'the skills never rendered');
  assert.ok(cardWith('Weather skill').textContent.includes('Scan: needs a look'));
  assert.ok(!doc.body.textContent.includes('Show plugins made only for OpenClaw'));
});

test("the page's search also asks the registry, and says when a match is made only for OpenClaw", async () => {
  await mount({ markets: [clawhub], extra: { 'GET /api/plugin-entries': hubEntries([hubEntry({ ref: '@x/native', title: 'Native', installable: false, reason: 'Made for OpenClaw only.' })]) } });
  setInput(searchInput(), 'native');
  await until(() => doc.body.textContent.includes('1 matches, but it is made only for OpenClaw.'), 'the search never said why');
  [...doc.querySelectorAll('button[role="checkbox"]')].find((b) => b.textContent.includes('Show plugins made only for OpenClaw')).click();
  await until(() => doc.body.textContent.includes('Made for OpenClaw only.'), 'the plugin never showed');
  assert.equal(buttonByText('Install', cardWith('Made for OpenClaw only.')), undefined);
});

test("an install from a registry waits for the owner to read the scan, and names what they read", async () => {
  let scan = SCAN('clean');
  const bodies = [];
  await mount({ markets: [clawhub], extra: {
    'GET /api/plugin-entries': hubEntries([hubEntry()]),
    'GET /api/plugin-releases': () => hubEntry({ marketplace: 'clawhub', scan }),
    'POST /api/plugins': (call) => { bodies.push(call.body); return [409, { code: 'boom', detail: 'stop here' }]; },
  } });
  await openHub();
  await until(() => cardWith('by acme') && buttonByText('Install', cardWith('by acme')), 'the entry never rendered');
  const open = async (text) => {
    buttonByText('Install', cardWith('by acme')).click();
    await until(() => doc.querySelector('dialog').textContent.includes(text), 'the scan never showed: ' + text);
  };
  await open('found nothing wrong with this version');
  assert.ok(doc.querySelector('dialog').textContent.includes('It reads only its own folder.'));
  assert.equal(bodies.length, 0, 'it installed before the owner said so');
  buttonByText('Install', doc.querySelector('dialog')).click();
  await until(() => bodies.length === 1, 'the install never went out');
  assert.deepEqual(bodies[0], { marketplace: 'clawhub', name: '@acme/notes', version: '1.0.0', acceptScan: false });
  await until(() => doc.querySelector('dialog').textContent.includes('stop here'), 'the refusal never showed');
  doc.querySelector('dialog button[aria-label="Close"]').click();
  await until(() => !dialogOpen(), 'the dialog never closed');

  scan = SCAN('review');
  await open('found something to look at');
  buttonByText('Install anyway').click();
  await until(() => bodies.length === 2, 'the second install never went out');
  assert.equal(bodies[1].acceptScan, true);
});

test('an update whose scan is not clean opens the scan, and a withdrawn install says so', async () => {
  const bodies = [];
  const p = plugin({ id: 'notes@clawhub', name: 'notes', marketplace: 'clawhub', enabled: true, source: hubEntry().source, catalog: { ref: '@acme/notes', updateTo: '2.0.0', alert: "ClawHub's scan now calls the installed version malicious." } });
  await mount({ plugins: [p], markets: [clawhub], extra: {
    'GET /api/plugin-releases': () => hubEntry({ version: '2.0.0', scan: SCAN('none', { summary: '' }) }),
    'POST /api/plugins/': () => [409, { code: 'plugin_scan_review', detail: 'no finished scan', scan: SCAN('none'), version: '2.0.0', ref: '@acme/notes' }],
    'POST /api/plugins': (call) => { bodies.push(call.body); return { ...p, version: '2.0.0' }; },
  } });
  assert.ok(rowWith('notes').textContent.includes('now calls the installed version malicious'));
  buttonByText('Update to 2.0.0').click();
  await until(() => buttonByText('Update anyway'), 'the scan never opened');
  assert.ok(doc.querySelector('dialog').textContent.includes('has no finished result for this version'));
  buttonByText('Update anyway').click();
  await until(() => bodies.length === 1 && !dialogOpen(), 'the update never finished');
  assert.equal(bodies[0].version, '2.0.0');
  assert.ok(state.toasts.some((t) => JSON.stringify(t).includes('Updated to 2.0.0.')));
});
