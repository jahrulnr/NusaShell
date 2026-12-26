// #439 chapter E: the last mount-only screens follow their notices in
// place. One test per distinct rule: a conversation notice re-reads only
// the room it names (links), a catalog notice re-reads tools while the
// typed query stays (toolcatalog), and a provider notice re-reads media
// capabilities while the pinned endpoint stays picked (media-options).
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';

installDOM();
mockApi({});

const { LinksMenu } = await import('../components/links.js');
const { ToolCatalog } = await import('../components/toolcatalog.js');
const { MediaOptions } = await import('../components/media-options.js');
const { resourceChanged } = await import('../lib/freshness.js');

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const type = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };
const getCount = (method, path) => calls.filter((c) => c.method === method && c.url.startsWith(path)).length;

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

test('a conversation notice re-reads room links only for its own room', async () => {
  let links = [{ key: 'wa:+1', channel: 'whatsapp', display: '+1 555' }];
  let fail = false;
  mockApi({
    'GET /api/conversations/r1/links': () => (fail ? [500, { code: 'internal', detail: 'boom' }] : { data: links }),
  });
  const room = { id: 'r1', info: {} };
  mount(html`<${LinksMenu} room=${room} />`);
  await until(() => host.textContent.includes('+1 555'), 'the links never loaded');
  assert.equal(getCount('GET', '/api/conversations/r1/links'), 1);

  // Another room's notice is ignored; this room's — and one naming no
  // room — re-read quietly.
  resourceChanged({ kind: 'conversation', id: 'r2' });
  await sleep(400);
  assert.equal(getCount('GET', '/api/conversations/r1/links'), 1, "another room's notice re-read the links");

  links = [{ key: 'wa:+2', channel: 'whatsapp', display: '+2 666' }];
  resourceChanged({ kind: 'conversation', id: 'r1' });
  await until(() => host.textContent.includes('+2 666'), 'the own-room notice never re-read');
  links = [{ key: 'tg:@a', channel: 'telegram', display: '@alice' }];
  resourceChanged({ kind: 'conversation' });
  await until(() => host.textContent.includes('@alice'), 'the id-less notice never re-read');

  // A quiet failure keeps the list on screen.
  fail = true;
  resourceChanged({ kind: 'conversation', id: 'r1' });
  await until(() => getCount('GET', '/api/conversations/r1/links') === 4, 'the quiet read never ran', 4000);
  await sleep(100);
  assert.ok(host.textContent.includes('@alice'), 'a failed quiet read dropped the links');
});

test('a tools notice re-reads the catalog and keeps the typed query', async () => {
  const tool = (name) => ({ name, description: `Does ${name}.`, permission: 'agent', enabled: true, server: 'srv', external: false });
  let tools = [tool('alpha-read'), tool('beta-write')];
  mockApi({ 'GET /api/tools': () => ({ data: tools }) });
  mount(html`<${ToolCatalog} />`);
  await until(() => host.textContent.includes('Srv'), 'the catalog never loaded');

  const input = host.querySelector('input[type="search"]');
  type(input, 'does');
  await until(() => host.textContent.includes('alpha-read'), 'the search never opened the rows');

  tools = [tool('alpha-read'), tool('beta-write'), tool('gamma-run')];
  resourceChanged({ kind: 'agent' });
  await until(() => getCount('GET', '/api/tools') === 2, 'the notice never re-read the catalog', 4000);
  await until(() => host.textContent.includes('gamma-run'), 'the fresh tool never showed');
  assert.equal(input.value, 'does', 'the re-read rewrote the typed query');
  assert.ok(host.textContent.includes('alpha-read') && host.textContent.includes('beta-write'), 'the query stopped filtering');
});

test('a provider notice re-reads media capabilities and keeps the pinned endpoint', async () => {
  const SIZE = { key: 'size', type: 'enum', label: 'Size', values: ['1k', '2k'] };
  const QUALITY = { key: 'quality', type: 'enum', label: 'Quality', values: ['low', 'high'] };
  const caps = (options) => ({
    status: 'ready', aggregated: true, reason: '',
    endpoints: [{ slug: 'up1', name: 'Up One', pinnable: true }, { slug: 'up2', name: 'Up Two', pinnable: true }],
    options, providerOptions: [], unavailable: [],
  });
  let version = 0;
  mockApi({ 'GET /api/providers/p1/media-capabilities': () => caps(version ? [SIZE, QUALITY] : [SIZE]) });
  const picked = () => host.querySelector('select')?._value;
  mount(html`<${MediaOptions} media="image" providerId="p1" modelId="m1"
    value=${{ endpoint: 'up1', options: {}, providerOptions: {} }} onSaved=${() => {}} />`);
  await until(() => picked() === 'up1', 'the endpoint pick never showed', 4000);
  assert.ok(!host.textContent.includes('Quality'), 'the new option showed before any notice');

  version = 1;
  resourceChanged({ kind: 'provider' });
  await until(() => host.textContent.includes('Quality'), 'the notice never re-read the capabilities', 4000);
  assert.equal(picked(), 'up1', 'the pinned endpoint was lost on the re-read');
});
