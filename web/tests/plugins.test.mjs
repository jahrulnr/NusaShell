// #323: the Plugins page renders the new server answers — a direct
// install refused as a marketplace offers "Add marketplace" with the
// typed source, a card's components.missing shows the warning (the
// marketplace hint only for direct sources), the bare format reads
// "Plain", and a direct card's origin shows under its badges.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { Plugins } from '../components/plugins.js';

installDOM();

const until = async (ok, message, ms = 1000) => {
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
  id: 'rea@direct', name: 'rea', marketplace: 'direct', version: '7.1.0', format: 'claude',
  description: '', problem: '', enabled: false,
  source: { kind: 'git', url: 'https://github.com/morluto/rea.git' },
  components: { skills: [], commands: [], agents: [], hooks: [], mcpServers: [], userConfig: [], unsupported: [], missing: [] },
  config: [], installedAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z',
  ...over,
});

const mount = async (plugins, extra = {}) => {
  mockApi({
    'GET /api/plugins': { data: plugins },
    'GET /api/plugin-marketplaces': { data: [] },
    'GET /api/skills': { data: [] },
    'GET /api/mcp-runtime': { data: {} },
    ...extra,
  });
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Plugins} />`, host);
  await until(() => doc.body.textContent.includes('Install from a link or folder'), 'the plugins page never loaded');
};

const buttonByText = (text) => [...doc.querySelectorAll('button')].find((b) => b.textContent.trim() === text);
const sourceInput = () => [...doc.querySelectorAll('input')].find((i) => i.getAttribute('placeholder') === 'Git URL or folder path');
const row = (name) => [...doc.querySelectorAll('div.px-4')].find((el) => el.textContent.includes(name));

test('a marketplace refusal shows the message and Add marketplace sends the typed source', async () => {
  const market = { name: 'cli-anything', source: { kind: 'git', url: 'https://github.com/HKUDS/CLI-Anything' }, entries: [], addedAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z' };
  let added = false;
  await mount([], {
    'GET /api/plugin-marketplaces': () => ({ data: added ? [market] : [] }),
    'POST /api/plugins': [409, { code: 'plugin_source_is_marketplace', detail: 'https://github.com/HKUDS/CLI-Anything is a marketplace (cli-anything) with 1 plugin(s), not a plugin package — add it under Marketplaces instead' }],
    'POST /api/plugin-marketplaces': (_call) => { added = true; return market; },
  });
  const input = sourceInput();
  input.value = 'https://github.com/HKUDS/CLI-Anything';
  input.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(30); // let preact flush the controlled value before Install reads it
  buttonByText('Install').click();
  await until(() => doc.body.textContent.includes('not a plugin package'), 'the refusal never rendered');
  const add = buttonByText('Add marketplace');
  assert.ok(add, 'no Add marketplace button in the error area');
  add.click();
  await until(() => calls.filter((c) => c.method === 'GET' && c.url === '/api/plugin-marketplaces').length >= 2, 'marketplaces never reloaded');
  await sleep(20);
  const posts = calls.filter((c) => c.method === 'POST' && c.url === '/api/plugin-marketplaces');
  assert.equal(posts.length, 1, 'addMarketplace called more than once');
  assert.deepEqual(posts[0].body, { source: { kind: 'git', url: 'https://github.com/HKUDS/CLI-Anything' } });
  assert.ok(doc.body.textContent.includes('cli-anything'), 'the marketplace is not listed');
  assert.ok(!doc.body.textContent.includes('not a plugin package'), 'the refusal error was not cleared');
});

test('another install error keeps the toast and shows no Add marketplace button', async () => {
  await mount([], { 'POST /api/plugins': [500, { code: 'install_failed', detail: 'boom goes the install' }] });
  const input = sourceInput();
  input.value = 'https://github.com/example/plain-plugin';
  input.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(30);
  buttonByText('Install').click();
  await until(() => state.toasts.some((t) => t.kind === 'error' && /boom goes/.test(t.message)), 'the error toast never landed');
  assert.equal(buttonByText('Add marketplace'), undefined, 'Add marketplace shown for a non-marketplace refusal');
});

test('missing components warn on the card, with the marketplace hint only for direct sources', async () => {
  const missing = { skills: [], commands: [], agents: [], hooks: [], mcpServers: [], userConfig: [], unsupported: [], missing: ['skills: ./skills'] };
  await mount([
    plugin({ id: 'rea@direct', name: 'rea', marketplace: 'direct', components: missing }),
    plugin({ id: 'cli@cli-anything', name: 'cli', marketplace: 'cli-anything', components: missing }),
    plugin({ id: 'clean@direct', name: 'clean', marketplace: 'direct' }),
  ]);
  const directRow = row('rea');
  assert.ok(directRow.textContent.includes('Missing from this package: skills: ./skills.'), 'direct card misses the warning');
  assert.ok(directRow.textContent.includes('The published package may include them — install it from its marketplace if one exists.'), 'direct card misses the marketplace hint');
  const marketRow = row('cli');
  assert.ok(marketRow.textContent.includes('Missing from this package: skills: ./skills.'), 'marketplace card misses the warning');
  assert.ok(!marketRow.textContent.includes('install it from its marketplace'), 'marketplace card shows the direct-only hint');
  assert.ok(!row('clean').textContent.includes('Missing from this package'), 'a card without missing shows the warning');
});

test('the bare format badge reads Plain and a direct Git card shows its origin', async () => {
  await mount([
    plugin({
      id: 'bag@direct', name: 'bag', marketplace: 'direct', format: 'bare',
      source: { kind: 'git', url: 'https://github.com/morluto/rea.git', ref: '0123456789abcdef0123', sha: 'fedcba9876543210fedc' },
    }),
    plugin({ id: 'pkg@direct', name: 'pkg', marketplace: 'direct', format: 'bare', source: { kind: 'npm', package: 'demo-npm', version: '1.0.0' } }),
    plugin({ id: 'via@cli-anything', name: 'via', marketplace: 'cli-anything', format: 'claude', source: { kind: 'git', url: 'https://github.com/x/hidden.git' } }),
  ]);
  const bag = row('bag');
  assert.ok(bag.textContent.includes('Plain'), 'bare format did not read Plain');
  assert.ok(!bag.textContent.includes('Folder'), 'bare format still reads Folder');
  const origin = 'https://github.com/morluto/rea.git · ref 0123456789ab · sha fedcba987654';
  assert.ok(bag.textContent.includes(origin), `origin line missing: ${bag.textContent}`);
  const titled = [...bag.querySelectorAll('div')].find((d) => d.getAttribute('title') === origin);
  assert.ok(titled, 'origin has no title tooltip');
  assert.ok(row('pkg').textContent.includes('npm demo-npm@1.0.0'), 'npm origin missing');
  assert.ok(!row('via').textContent.includes('hidden.git'), 'a marketplace card shows its source origin');
});
