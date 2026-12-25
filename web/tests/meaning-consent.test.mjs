// The Workspace section's "Search files by meaning" box: it renders the
// consent endpoint's stored value for the room's working directory, a
// flip writes PUT /api/fs/meaning-consent, a failed write reverts, and
// the studio output directory never shows it.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { WorkspaceBody } from '../components/pickers.js';

const room = (workspace = '/ws') => ({
  id: 'c_mc',
  sel: { runtime: 'harness', providerId: 'or', modelId: '', effort: 'default', upstream: '', workspace },
  info: { runtime: 'harness', providerId: 'or', modelId: '', workspace },
  agentOptions: { status: 'idle', list: [], report: 'ready', error: null, at: 0, key: '', failures: 0, toastId: null },
  catalog: { status: 'idle', items: [], error: null }, catalogAt: 0,
  ctx: {},
});

const mount = async (r, props = {}) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${WorkspaceBody} room=${r} onDone=${() => {}} ...${props} />`, host);
  await sleep(40);
  return host;
};

// The shim's selector splitter is whitespace-naive, so a quoted aria-label
// with spaces never matches; find the switch by role and read its label.
const consentBox = (host) => [...host.querySelectorAll('[role="switch"]')].find((el) => el.getAttribute('aria-label') === 'Search files by meaning') ?? null;
const boxOn = (box) => box.getAttribute('aria-checked') === 'true';
const consentCalls = (method) => calls.filter((c) => c.method === method && c.url.startsWith('/api/fs/meaning-consent'));

beforeEach(() => {
  doc.body.textContent = '';
  state.toasts = [];
  mockApi({
    'GET /api/fs/browse': { path: '/ws', parent: '/', roots: [], truncated: false, entries: [] },
    'GET /api/fs/meaning-consent': { path: '/ws', enabled: false },
    'PUT /api/fs/meaning-consent': (call) => ({ path: call.body.path, enabled: call.body.enabled }),
  });
});

test('the box renders the server value, off by default, for the working directory', async () => {
  const host = await mount(room('/ws'));
  try {
    const box = consentBox(host);
    assert.ok(box, 'the consent checkbox is missing');
    assert.equal(boxOn(box), false, 'a missing consent row must read off');
    assert.ok(host.textContent.includes('Search files by meaning'), 'the label is missing');
    assert.ok(host.textContent.includes("Sends the text of this folder's files to the embedding model. Off by default."), 'the help text is missing');
    const get = consentCalls('GET');
    assert.equal(get.length, 1, 'the consent read never ran');
    assert.ok(get[0].url.includes('path=%2Fws') || get[0].url.includes('path=/ws'), `GET path = ${get[0].url}`);
  } finally { render(null, host); host.remove(); }
});

test('a flip sends PUT with the path and enabled, then shows the answer', async () => {
  mockApi({
    'GET /api/fs/browse': { path: '/ws', parent: '/', roots: [], truncated: false, entries: [] },
    'GET /api/fs/meaning-consent': { path: '/ws', enabled: false },
    'PUT /api/fs/meaning-consent': (call) => ({ path: call.body.path, enabled: call.body.enabled }),
  });
  const host = await mount(room('/ws'));
  try {
    const box = consentBox(host);
    box.click();
    await sleep(80);
    const put = consentCalls('PUT');
    assert.equal(put.length, 1, 'the consent write never ran');
    assert.deepEqual(put[0].body, { path: '/ws', enabled: true });
    assert.equal(boxOn(consentBox(host)), true, 'the box did not take the server answer');
    // Flipping back off writes the same shape with enabled false.
    consentBox(host).click();
    await sleep(80);
    const puts = consentCalls('PUT');
    assert.equal(puts.length, 2, 'the off write never ran');
    assert.deepEqual(puts[1].body, { path: '/ws', enabled: false });
    assert.equal(boxOn(consentBox(host)), false, 'the box did not take the off answer');
  } finally { render(null, host); host.remove(); }
});

test('a failed PUT reverts the box and raises the error toast', async () => {
  mockApi({
    'GET /api/fs/browse': { path: '/ws', parent: '/', roots: [], truncated: false, entries: [] },
    'GET /api/fs/meaning-consent': { path: '/ws', enabled: false },
    'PUT /api/fs/meaning-consent': [500, { code: 'internal', detail: 'store is closed' }],
  });
  const host = await mount(room('/ws'));
  try {
    const box = consentBox(host);
    box.click();
    await sleep(60);
    assert.equal(consentCalls('PUT').length, 1, 'the consent write never ran');
    assert.equal(boxOn(consentBox(host)), false, 'a failed write left the box on');
    assert.ok(state.toasts.some((t) => t.kind === 'error'), 'no error toast was raised');
  } finally { render(null, host); host.remove(); }
});

test('the studio output directory never shows the box and never reads consent', async () => {
  const host = await mount(room('/ws'), { studio: 'speech' });
  try {
    assert.equal(consentBox(host), null, 'the consent checkbox leaked into the output directory picker');
    assert.equal(consentCalls('GET').length + consentCalls('PUT').length, 0, 'consent was read for a studio room');
    assert.ok(host.textContent.includes('Output directory') || host.textContent.includes('/ws'), 'the picker itself is missing');
  } finally { render(null, host); host.remove(); }
});

test('a working-directory change reloads consent for the new path', async () => {
  mockApi({
    'GET /api/fs/browse': { path: '/other', parent: '/', roots: [], truncated: false, entries: [] },
    'GET /api/fs/meaning-consent': (call) => {
      const p = new URL(call.url, 'http://localhost').searchParams.get('path');
      return { path: p, enabled: p === '/other' };
    },
    'PUT /api/fs/meaning-consent': (call) => ({ path: call.body.path, enabled: call.body.enabled }),
  });
  const r = room('/ws');
  const host = await mount(r);
  try {
    assert.equal(boxOn(consentBox(host)), false);
    // Re-render the same room object with a moved workspace.
    r.sel.workspace = '/other';
    r.info.workspace = '/other';
    render(html`<${WorkspaceBody} room=${r} onDone=${() => {}} />`, host);
    await sleep(60);
    const gets = consentCalls('GET');
    assert.ok(gets.some((c) => c.url.includes('path=%2Fother') || c.url.includes('path=/other')), 'consent was not re-read for the new directory');
    assert.equal(boxOn(consentBox(host)), true, 'the new directory\'s stored on was not shown');
  } finally { render(null, host); host.remove(); }
});
