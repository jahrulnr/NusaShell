// useFreshness is the component-side half of the resource.changed fan-out:
// kinds flushed together arrive as one call, the latest render's fn runs,
// an unmounted component hears nothing, and a throwing fn harms no one.
// Below it, the shared list loaders: a stale answer never lands, a quiet
// failure keeps rows and status, a list nobody loaded earns no fetch, an
// Event handed where options go is not a quiet request, and a setting
// notice refreshes the new-thread default.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { useFreshness, useLiveRead, resourceChanged } from '../lib/freshness.js';
import { state } from '../lib/store.js';
import { loadProviders, loadPersonas, loadFusions, loadAgents } from '../lib/chat.js';

const until = async (ok, message, ms = 2500) => {
  const end = Date.now() + ms;
  for (;;) {
    const v = ok();
    if (v) return v;
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

// The five shared slices start unloaded; the module subscriptions only
// re-read a slot a screen already asked for, so tests reset them here.
const resetLists = () => {
  for (const key of ['providers', 'projects', 'personas', 'fusions', 'agents']) {
    state[key] = { items: [], status: 'loading', error: null };
  }
  state.threadDefault = null;
  state.modelRoles = null;
};

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  resetLists();
  doc.hidden = false;
});

// ---- useFreshness ----

const Probe = ({ kinds, fn }) => { useFreshness(kinds, fn); return null; };
const mountProbe = (kinds, fn) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Probe} kinds=${kinds} fn=${fn} />`, host);
  return host;
};

test('kinds flushed together arrive as one call carrying both changes', async () => {
  const seen = [];
  const host = mountProbe(['persona', 'fusion'], (b) => seen.push(b));
  try {
    resourceChanged({ kind: 'persona', id: 'p1' });
    resourceChanged({ kind: 'fusion', id: 'f1' });
    await until(() => seen.length === 1, 'the two kinds did not merge into one call', 3000);
    assert.equal(seen[0].all, false);
    assert.deepEqual(seen[0].changes.map((c) => c.kind).sort(), ['fusion', 'persona']);
    assert.deepEqual(seen[0].changes.map((c) => c.id).sort(), ['f1', 'p1']);
  } finally {
    render(null, host);
    host.remove();
  }
});

test('an unmounted component hears nothing', async () => {
  const seen = [];
  const host = mountProbe(['persona'], (b) => seen.push(b));
  await sleep(30); // let the mount effect subscribe before proving it leaves
  resourceChanged({ kind: 'persona', id: 'p0' });
  await until(() => seen.length === 1, 'the mounted probe never heard', 3000);
  render(null, host);
  host.remove();
  await sleep(30); // let the unmount cleanup run before the next notice
  resourceChanged({ kind: 'persona', id: 'p1' });
  await sleep(400);
  assert.equal(seen.length, 1, 'the unmounted probe heard a second notice');
});

test('the latest render’s fn runs, not the first', async () => {
  const first = [];
  const second = [];
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Probe} kinds=${['persona']} fn=${() => first.push(1)} />`, host);
    render(html`<${Probe} kinds=${['persona']} fn=${() => second.push(1)} />`, host);
    resourceChanged({ kind: 'persona', id: 'p1' });
    await until(() => second.length === 1, 'the newest fn never ran', 3000);
    assert.equal(first.length, 0, 'the stale fn ran');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('a throwing fn and a rejecting fn harm no other subscriber', async () => {
  const heard = [];
  const bad = mountProbe(['persona'], () => { throw new Error('boom'); });
  const worse = mountProbe(['persona'], () => Promise.reject(new Error('async boom')));
  const good = mountProbe(['persona'], (b) => heard.push(b));
  try {
    resourceChanged({ kind: 'persona', id: 'p1' });
    await until(() => heard.length === 1, 'the healthy subscriber never ran', 3000);
  } finally {
    for (const h of [bad, worse, good]) { render(null, h); h.remove(); }
  }
});

// ---- the shared list loaders ----

const AGENT = { id: 'devin', name: 'Devin' };
const PROVIDER = { id: 'or', name: 'OpenRouter', models: [] };

test('a stale list answer is dropped, success and failure alike', async () => {
  const OLD = [{ id: 'old', name: 'Old' }];
  const NEW = [{ id: 'new', name: 'New' }];
  const gates = [];
  let n = 0;
  mockApi({
    'GET /api/providers': () => {
      n += 1;
      return n === 1 ? new Promise((resolve) => gates.push(() => resolve({ data: OLD }))) : { data: NEW };
    },
  });
  const first = loadProviders();
  await loadProviders(); // the newer read lands first
  assert.deepEqual(state.providers.items, NEW);
  gates[0]();
  await first;
  await sleep(20);
  assert.deepEqual(state.providers.items, NEW, 'the older answer overwrote the newer one');
  assert.equal(state.providers.status, 'ready');
});

test('a stale failure is dropped too — the newer answer keeps rows and status', async () => {
  const NEW = [{ id: 'new', name: 'New' }];
  const NEWER = [{ id: 'newer', name: 'Newer' }];
  const gates = [];
  let n = 0;
  mockApi({
    'GET /api/providers': () => {
      n += 1;
      return n === 1
        ? new Promise((resolve) => gates.push(() => resolve([500, { code: 'x', detail: 'late failure' }])))
        : { data: NEWER };
    },
  });
  state.providers = { items: [NEW], status: 'ready', error: null };
  const first = loadProviders();
  await loadProviders(); // the newer read lands first
  assert.deepEqual(state.providers.items, NEWER);
  gates[0]();
  await first;
  await sleep(20);
  assert.equal(state.providers.status, 'ready', 'the stale failure marked the list broken');
  assert.equal(state.providers.error, null);
  assert.deepEqual(state.providers.items, NEWER);
});

test('a quiet failure keeps the rows and the status; a loud one does not', async () => {
  state.agents = { items: [AGENT], status: 'ready', error: null };
  mockApi({ 'GET /api/agents': [500, { code: 'internal', detail: 'agents broke' }] });
  await loadAgents({ quiet: true });
  assert.deepEqual(state.agents.items, [AGENT], 'the quiet failure dropped the rows');
  assert.equal(state.agents.status, 'ready');
  assert.equal(state.agents.error, null);
  await loadAgents();
  assert.equal(state.agents.status, 'error');
  assert.equal(state.agents.items.length, 1, 'the loud failure also keeps the rows it had');
});

test('a quiet success still lands new rows and heals an error status', async () => {
  state.personas = { items: [], status: 'error', error: 'down' };
  mockApi({ 'GET /api/personas': { items: [{ id: 'per_1', name: 'Helper' }] } });
  await loadPersonas({ quiet: true });
  assert.equal(state.personas.status, 'ready');
  assert.equal(state.personas.items[0].name, 'Helper');
});

test('a notice re-reads only the lists a screen already loaded', async () => {
  mockApi({
    'GET /api/personas': { items: [{ id: 'per_1', name: 'Helper' }] },
    'GET /api/fusions': { items: [] },
    'GET /api/agents': { data: [AGENT] },
    'GET /api/providers': { data: [PROVIDER] },
    'GET /api/projects': { data: [] },
    'GET /api/settings': {},
  });
  // Every slot still 'loading': no fetch may leave for any of them.
  resourceChanged({ kind: 'persona', id: 'per_1' });
  resourceChanged({ kind: 'fusion', id: 'f1' });
  resourceChanged({ kind: 'agent', id: 'devin' });
  resourceChanged({ kind: 'project', id: 'p1' });
  resourceChanged({ kind: 'provider', id: 'or' });
  await sleep(300);
  for (const url of ['/api/personas', '/api/fusions', '/api/agents', '/api/providers', '/api/projects']) {
    assert.equal(calls.filter((c) => c.url.startsWith(url)).length, 0, `${url} was fetched for an unloaded list`);
  }
  // 'ready' and 'error' both count as loaded; 'loading' does not.
  state.personas = { items: [], status: 'ready', error: null };
  state.fusions = { items: [], status: 'error', error: 'down' };
  state.agents = { items: [AGENT], status: 'ready', error: null };
  resourceChanged({ kind: 'persona', id: 'per_1' });
  resourceChanged({ kind: 'fusion', id: 'f1' });
  resourceChanged({ kind: 'agent', id: 'devin' });
  await until(() => calls.filter((c) => c.url.startsWith('/api/personas')).length === 1
    && calls.filter((c) => c.url.startsWith('/api/fusions')).length === 1
    && calls.filter((c) => c.url.startsWith('/api/agents')).length === 1,
    'the loaded lists did not re-read', 3000);
});

test('an Event passed where options go is not a quiet request', async () => {
  state.fusions = { items: [{ id: 'f1', name: 'Pair' }], status: 'ready', error: null };
  mockApi({ 'GET /api/fusions': [500, { code: 'internal', detail: 'fusions broke' }] });
  await loadFusions(new Ev('click', { bubbles: true }));
  assert.equal(state.fusions.status, 'error', 'the event read as quiet and kept the error hidden');
});

test('a setting notice refreshes the new-thread default', async () => {
  mockApi({ 'GET /api/settings': { models: { threads: { providerId: 'p', modelId: 'm' } } } });
  resourceChanged({ kind: 'setting' });
  await until(() => state.threadDefault?.modelId === 'm', 'the thread default never refreshed', 3000);
  assert.ok(calls.some((c) => c.url === '/api/settings'), 'the settings document was not re-read');
});

// ---- useLiveRead ----

// LiveProbe renders the hook's status the way a page's skeleton gate
// reads it: 'loading' is the skeleton, 'error' the error block, 'ready'
// the data. onState captures each render's live object for assertions.
const LiveProbe = ({ kinds, read, onState }) => {
  const live = useLiveRead(kinds, read);
  onState?.(live);
  return html`<div data-status=${live.status}>${live.status === 'loading' ? 'skeleton' : live.status === 'error' ? 'error:' + live.error : 'ready:' + String(live.data)}</div>`;
};
const mountLive = (kinds, read, onState) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${LiveProbe} kinds=${kinds} read=${read} onState=${onState} />`, host);
  return host;
};
// The shim keeps data-* as plain attributes, so the probe's status reads
// back through its text: 'skeleton', 'error:…', or 'ready:…'.
const liveStatus = (h) => (h.textContent === 'skeleton' ? 'loading'
  : h.textContent.startsWith('error:') ? 'error' : 'ready');

test('useLiveRead loads on mount, re-reads quietly on a notice, and keeps data through a quiet failure', async () => {
  let n = 0;
  let fail = false;
  const seen = [];
  const read = () => {
    n += 1;
    if (fail) return Promise.reject(new Error('quiet broke'));
    return Promise.resolve('data-' + n);
  };
  const host = mountLive(['thing'], read, (l) => seen.push(l));
  try {
    await until(() => host.textContent === 'ready:data-1', 'the first load never settled', 3000);
    resourceChanged({ kind: 'thing' });
    await until(() => host.textContent === 'ready:data-2', 'the notice never re-read', 3000);
    // A quiet failure over held data changes nothing on screen.
    fail = true;
    resourceChanged({ kind: 'thing' });
    await sleep(350);
    assert.equal(host.textContent, 'ready:data-2', 'the quiet failure replaced held data');
    assert.equal(liveStatus(host), 'ready');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('a notice during a pending first load, then a failed quiet read, shows the error — not a skeleton', async () => {
  const gates = [];
  let quietFails = false;
  let n = 0;
  const read = () => {
    n += 1;
    if (n === 1) return new Promise((resolve) => gates.push(() => resolve('first')));
    return quietFails ? Promise.reject(new Error('quiet broke')) : Promise.resolve('second');
  };
  const host = mountLive(['thing'], read);
  try {
    assert.equal(liveStatus(host), 'loading', 'the first load never skeletoned');
    await sleep(30); // let the mount effects subscribe before the notice
    // The notice's quiet read supersedes the pending first load and fails:
    // nobody ever saw an answer, so the failure must show.
    quietFails = true;
    resourceChanged({ kind: 'thing' });
    await until(() => liveStatus(host) === 'error', 'the failed quiet read left a skeleton', 3000);
    // The stale first answer lands late and must stay dropped.
    gates[0]();
    await sleep(30);
    assert.equal(liveStatus(host), 'error', 'the stale first answer overwrote the error');
    assert.ok(host.textContent.includes('quiet broke'), 'the error text never showed');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('reload is the visible re-read: it keeps data, shows the error, and settles a promise', async () => {
  let fail = false;
  let n = 0;
  let latest = null;
  const read = () => {
    n += 1;
    if (fail) return Promise.reject(new Error('reload broke'));
    return Promise.resolve('data-' + n);
  };
  const host = mountLive(['thing'], read, (l) => { latest = l; });
  try {
    await until(() => host.textContent === 'ready:data-1', 'the first load never settled', 3000);
    fail = true;
    const p = latest.reload(new Ev('click')); // a bare event handler passes an Event
    assert.ok(p && typeof p.then === 'function', 'reload did not return a promise');
    await p;
    await until(() => liveStatus(host) === 'error', 'the visible failure never showed', 3000);
    assert.equal(liveStatus(host), 'error');
    // The held data survives a visible failure, as each page does today.
    assert.equal(latest.data, 'data-1', 'the visible failure dropped the held data');
    fail = false;
    await latest.reload();
    await until(() => host.textContent === 'ready:data-3', 'the retry never landed', 3000);
  } finally {
    render(null, host);
    host.remove();
  }
});

test('an older read answer never lands over a newer one', async () => {
  const gates = [];
  let n = 0;
  const read = () => {
    n += 1;
    return n === 1 ? Promise.resolve('first') : new Promise((resolve) => gates.push(() => resolve('read-' + n)));
  };
  const host = mountLive(['thing'], read);
  try {
    await until(() => host.textContent === 'ready:first', 'the first load never settled', 3000);
    resourceChanged({ kind: 'thing' }); // read 2, gated
    await until(() => n === 2, 'the notice never started a read', 3000);
    resourceChanged({ kind: 'thing' }); // read 3 supersedes read 2
    await until(() => n === 3, 'the second notice never started a read', 3000);
    gates[0](); // read 2's answer lands late — dropped by the sequence guard
    await sleep(30);
    assert.equal(host.textContent, 'ready:first', 'the superseded read landed');
    gates[1](); // read 3 lands
    await until(() => host.textContent === 'ready:read-3', 'the newest read never landed', 3000);
  } finally {
    render(null, host);
    host.remove();
  }
});
