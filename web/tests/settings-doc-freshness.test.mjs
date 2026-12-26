// #439 chapter D: the shared settings document. This file imports only
// lib/settings.js — never components/settings.js, whose chat.js import
// registers its own 'setting' notice read (loadThreadDefault) and would
// make every notice cost a second GET that is not the document's.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { beforeEach, afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';

installDOM();

const { useSettingsDoc } = await import('../lib/settings.js');
const { resourceChanged } = await import('../lib/freshness.js');

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const getSettings = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/settings');

// Probe is the smallest useSettingsDoc consumer: it renders the status and
// one leaf so a test reads exactly what the shared document holds.
function Probe({ leaf }) {
  const [d] = useSettingsDoc();
  const v = leaf ? (d.d?.[leaf[0]]?.[leaf[1]] ?? '') : '';
  return html`<div data-probe>${d.status}:${v}</div>`;
}

let host = null;
const mount = (node) => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = () => { if (host) { render(null, host); host.remove(); host = null; } };

beforeEach(() => {
  unmount();
  doc.body.textContent = '';
  calls.length = 0;
});
afterEach(unmount);

test('a setting notice re-reads the document in place — no skeleton, new value', async () => {
  let doc = { server: { port: 10994 } };
  mockApi({ 'GET /api/settings': () => doc });
  mount(html`<${Probe} leaf=${['server', 'port']} />`);
  await until(() => host.textContent.includes('ready:10994'), 'the first read never landed');

  doc = { server: { port: 9999 } };
  resourceChanged({ kind: 'setting' });
  await until(() => host.textContent.includes('ready:9999'), 'the notice never re-read the document', 4000);
  assert.ok(!host.textContent.includes('loading'), 'a skeleton came back over held data');
});

test('one notice costs one GET however many consumers watch', async () => {
  let n = 0;
  mockApi({ 'GET /api/settings': () => { n += 1; return { server: { port: 10994 + n } }; } });
  mount(html`<div><${Probe} leaf=${['server', 'port']} /><${Probe} leaf=${['server', 'port']} /><${Probe} leaf=${['server', 'port']} /></div>`);
  await until(() => host.textContent.includes('ready:'), 'the first read never landed', 4000);
  assert.equal(getSettings().length, 1, 'three consumers issued more than one GET on mount');

  resourceChanged({ kind: 'setting' });
  await until(() => getSettings().length === 2, 'the notice never re-read', 4000);
  await sleep(400); // past the flush window: a second read would have landed by now
  assert.equal(getSettings().length, 2, `one notice issued ${getSettings().length - 1} GETs for three consumers`);
});

test('an older GET never lands after a save’s own answer', async () => {
  let release;
  const gate = new Promise((r) => { release = r; });
  let reads = 0;
  mockApi({
    'GET /api/settings': async () => {
      reads += 1;
      if (reads === 1) { await gate; return { server: { port: 10994 } }; }
      return { server: { port: 10994 } };
    },
  });
  function Saver() {
    const [d, { saved }] = useSettingsDoc();
    return html`<div data-probe>${d.status}:${d.d?.server?.port ?? ''}<button onClick=${() => saved({ server: { port: 7777 } })}>save</button></div>`;
  }
  mount(html`<${Saver} />`);
  await sleep(20); // the first GET is parked on the gate

  // The write's answer is the newest truth; the parked GET predates it.
  [...host.querySelectorAll('button')].find((b) => b.textContent === 'save').click();
  await until(() => host.textContent.includes('ready:7777'), 'the save answer never showed');
  release();
  await sleep(50);
  assert.ok(host.textContent.includes('ready:7777'), `the older GET overwrote the save: ${host.textContent}`);
  assert.ok(!host.textContent.includes('10994'), 'the stale document came back');
});

test('a notice during a read in flight queues exactly one follow-up', async () => {
  let release;
  const gate = new Promise((r) => { release = r; });
  let reads = 0;
  mockApi({
    'GET /api/settings': async () => {
      reads += 1;
      if (reads === 1) { await gate; return { server: { port: 1111 } }; }
      return { server: { port: 2222 } };
    },
  });
  mount(html`<div><${Probe} leaf=${['server', 'port']} /><${Probe} leaf=${['server', 'port']} /><${Probe} leaf=${['server', 'port']} /></div>`);
  await until(() => getSettings().length === 1, 'the mount read never went out', 4000);

  // The held GET was answered before the writes these notices announce, so
  // neither may join it: the first queues the follow-up, the second shares it.
  resourceChanged({ kind: 'setting' });
  await sleep(300); // past the flush window, read still parked on the gate
  resourceChanged({ kind: 'setting' });
  await sleep(400); // its flush lands while the gate still holds
  release();
  await until(() => host.textContent.includes('ready:2222'), 'the follow-up read never landed', 4000);
  await sleep(100);
  assert.equal(getSettings().length, 2, `two notices for three consumers issued ${getSettings().length} GETs`);
  assert.ok(host.textContent.includes('ready:2222'), `the screen did not end on the new document: ${host.textContent}`);

  // A later notice is a fresh burst: its read was issued during this flush,
  // so all three consumers share the one GET it costs.
  resourceChanged({ kind: 'setting' });
  await until(() => getSettings().length === 3, 'the next notice never re-read', 4000);
  await sleep(200);
  assert.equal(getSettings().length, 3, `a fresh notice burst issued ${getSettings().length - 2} GETs`);
});

test('a failed quiet read keeps the document on screen', async () => {
  let fail = false;
  mockApi({ 'GET /api/settings': () => (fail ? [500, { code: 'internal', detail: 'boom' }] : { server: { port: 10994 } }) });
  mount(html`<${Probe} leaf=${['server', 'port']} />`);
  await until(() => host.textContent.includes('ready:10994'), 'the first read never landed');

  fail = true;
  resourceChanged({ kind: 'setting' });
  await until(() => getSettings().length === 2, 'the quiet read never ran', 4000);
  await sleep(100);
  assert.ok(host.textContent.includes('ready:10994'), `the page lost its document: ${host.textContent}`);
  assert.ok(!host.textContent.includes('error'), 'a quiet failure showed an error over held data');
});
