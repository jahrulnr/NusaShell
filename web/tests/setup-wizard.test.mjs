// The rebuilt first-run wizard: connect (found agents, account presets,
// pasted key), pick (windowed, searched, free-filtered), hello (the
// /api/hello proof), and the shared finish save. Asserts what the owner
// sees — sections, rows, hints, buttons — not helper internals.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { test, beforeEach, mock } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { emit, state } from '../lib/store.js';
import { providerForKey, priceText, priceLabel } from '../lib/setup.js';
import { SETUP_SIGN_IN_KEY } from '../lib/keysignin.js';

installDOM();

const { SetupWizard } = await import('../components/setup.js');
const { selection, freshRoom } = await import('../lib/chat.js');

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const memStorage = () => {
  const m = new Map();
  return {
    getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => { m.set(k, String(v)); },
    removeItem: (k) => { m.delete(k); },
  };
};

const PRESETS = { data: [
  { id: 'openrouter', title: 'OpenRouter', why: 'One API key reaches many models.', endpoint: 'https://openrouter.ai/api/v1', style: 'completion', needsKey: true, local: false, custom: false, connection: 'oauth' },
  { id: 'chatgpt', title: 'ChatGPT plan', why: 'Your ChatGPT subscription.', endpoint: 'https://chatgpt.com/backend-api/codex', style: 'responses', needsKey: false, local: false, custom: false, connection: 'oauth' },
  { id: 'ollama', title: 'Ollama (this machine)', why: 'Runs on this computer.', endpoint: 'http://localhost:11434/v1', style: 'completion', needsKey: false, local: true, custom: false, connection: 'api_key' },
] };

const provider = (extra = {}) => ({
  id: 'openrouter', name: 'OpenRouter', style: 'completion',
  endpoint: 'https://openrouter.ai/api/v1', stream: true, broken: false, aggregator: '',
  models: [
    { id: 'm1', name: 'Model One', listed: true, free: false, pricing: { inputPerMillionUsd: 1, outputPerMillionUsd: 2 } },
    { id: 'm2', name: 'Model Two', listed: true, free: true },
  ],
  credential: { kind: 'api_key', state: 'api_key_set' },
  ...extra,
});

// mount wires the routes every wizard screen reads. `saved` is the
// provider the key path PUTs; GET /api/providers answers with whatever
// the PUT handler last stored, so loadProviders sees the save land.
const mount = ({ routes = {}, resume = null, onDone = () => {}, onHold = () => {} } = {}) => {
  const box = { saved: null };
  mockApi({
    'GET /api/agents/detect': { data: [] },
    'GET /api/agents/catalog': { hostPlatform: 'linux', data: [] },
    'GET /api/agents': { data: [] },
    'GET /api/providers': () => ({ data: state.providers.items }),
    'GET /api/model-presets': PRESETS,
    'GET /api/usage': {},
    'PATCH /api/settings': {},
    'PUT /api/providers/openrouter': () => {
      box.saved = provider();
      state.providers.items = [box.saved];
      emit();
      return box.saved;
    },
    ...routes,
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SetupWizard} resume=${resume} onHold=${onHold} onDone=${onDone} />`, host);
  return { host, box };
};

const unmount = (host) => { render(null, host); host.remove(); };
const text = (root) => root.textContent;
const buttons = (root, label) => [...root.querySelectorAll('button')].filter((b) => b.textContent.includes(label));
const button = (root, label) => buttons(root, label)[0];
const inputs = (root) => [...root.querySelectorAll('input')];
const fire = (el, type) => el.dispatchEvent(new Ev(type, { bubbles: true }));
const type = async (el, value) => { el.value = value; fire(el, 'input'); await sleep(15); };
const keyInput = (root) => inputs(root).find((el) => el.getAttribute?.('type') === 'password');
const providerSelect = (root) => root.querySelector('select');
const pickProvider = async (root, value) => {
  await until(() => providerSelect(root)?._slim, 'the provider picker never mounted');
  providerSelect(root)._slim.events.afterChange([{ value }]);
  await sleep(20);
};

beforeEach(() => {
  globalThis.sessionStorage = memStorage();
  state.providers = { items: [], status: 'ready', error: null };
  state.agents = { items: [], status: 'ready', error: null };
  state.toasts = [];
  calls.length = 0;
});

// connectViaKey drives the real path a first owner takes: paste a
// recognized key, submit, land on pick.
const connectViaKey = async (host, key = 'sk-or-v1-abc') => {
  await until(() => keyInput(host), 'the key field never rendered');
  await type(keyInput(host), key);
  host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
  await until(() => text(host).includes('Pick a model'), 'connect never reached pick');
};

const toHello = async (routes = {}, opts = {}) => {
  const { host } = mount({ routes, ...opts });
  await connectViaKey(host);
  const row = [...host.querySelectorAll('[role="listitem"]')][0];
  row.dispatchEvent(new Ev('click', { bubbles: true }));
  await sleep(20);
  button(host, 'Say hello').dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/hello'), 'the hello call never fired');
  return host;
};

// ---------- helpers ----------

test('providerForKey names the vendor a key belongs to', () => {
  assert.equal(providerForKey('sk-or-v1-abc'), 'openrouter');
  assert.equal(providerForKey('sk-ant-api03-x'), 'anthropic');
  assert.equal(providerForKey('sk-proj-abc'), 'openai');
  assert.equal(providerForKey('AIzaSyD-abc'), 'gemini');
  assert.equal(providerForKey('env:OPENROUTER_KEY'), 'openrouter');
  assert.equal(providerForKey('sk-plain'), '');
  assert.equal(providerForKey(''), '');
});

test('priceText reads the server fields — free, priced, or nothing', () => {
  assert.equal(priceText({ free: true }), 'Free');
  assert.equal(priceText({ pricing: { inputPerMillionUsd: 1, outputPerMillionUsd: 2 } }), '$1 in · $2 out');
  assert.equal(priceText({ pricing: { requestUsd: 0.5 } }), '$0.50 per request');
  assert.equal(priceText({}), '');
  assert.equal(priceText({ pricing: {} }), '');
});

test('priceLabel is the three-state verdict: rate, Paid, or No price listed', () => {
  assert.equal(priceLabel({ free: true, away: 'cloud_provider' }), 'Free');
  assert.equal(priceLabel({ pricing: { inputPerMillionUsd: 1, outputPerMillionUsd: 2 }, away: 'cloud_provider' }), '$1 in · $2 out');
  assert.equal(priceLabel({ pricing: { requestUsd: 0.5 }, away: 'cloud_provider' }), '$0.50 per request');
  // A declared card with charges outside the readable rates is Paid, not
  // free and not unknown.
  assert.equal(priceLabel({ pricing: { otherCharges: true }, away: 'cloud_provider' }), 'Paid');
  assert.equal(priceLabel({ pricing: { inputPerMillionUsd: 0, outputPerMillionUsd: 0, otherCharges: true }, away: 'cloud_provider' }), 'Paid');
  assert.equal(priceLabel({ away: 'cloud_provider' }), 'No price listed');
  // A model on this machine is free by the server's verdict, so the label
  // never special-cases away: undeclared reads "No price listed" anywhere.
  assert.equal(priceLabel({ away: '' }), 'No price listed');
  assert.equal(priceLabel({}), 'No price listed');
});

// ---------- connect ----------

test('connect shows the three sections', async () => {
  const { host } = mount();
  await until(() => text(host).includes('No agent found here.'), 'found section never settled');
  assert.ok(text(host).includes('Found on this computer'));
  assert.ok(text(host).includes('Sign in with an account'));
  assert.ok(text(host).includes('Paste an API key'));
  assert.ok(button(host, 'Install a free agent'), 'install-first missing');
  unmount(host);
});

test('a recognized key selects its provider and Connect saves it', async () => {
  const { host } = mount();
  await connectViaKey(host);
  const put = calls.find((c) => c.method === 'PUT' && c.url === '/api/providers/openrouter');
  assert.ok(put, 'openrouter was never saved');
  assert.equal(put.body.apiKey, 'sk-or-v1-abc');
  unmount(host);
});

test('a hand-picked provider wins over key recognition', async () => {
  const { host } = mount();
  await until(() => keyInput(host), 'the key field never rendered');
  await type(keyInput(host), 'sk-or-v1-abc');
  await until(() => text(host).includes('This looks like an OpenRouter key'), 'recognition hint missing');
  await pickProvider(host, 'anthropic');
  // More typing must not pull the pick back to OpenRouter.
  await type(keyInput(host), 'sk-or-v1-abc-def');
  host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
  await until(() => calls.some((c) => c.method === 'PUT'), 'nothing was saved');
  assert.ok(calls.some((c) => c.method === 'PUT' && c.url === '/api/providers/anthropic'), 'anthropic was not saved');
  assert.equal(calls.filter((c) => c.url.includes('/api/providers/openrouter')).length, 0, 'openrouter was saved instead');
  unmount(host);
});

test('an unknown key blocks Connect until a provider is picked', async () => {
  const { host } = mount();
  await until(() => keyInput(host), 'the key field never rendered');
  await type(keyInput(host), 'sk-mystery-123');
  await until(() => text(host).includes('does not recognize this key'), 'unknown hint missing');
  assert.ok(button(host, 'Connect').hasAttribute('disabled'), 'Connect should be disabled for an unknown key');
  // Picking a provider by hand unblocks it.
  await pickProvider(host, 'openai');
  assert.ok(!button(host, 'Connect').hasAttribute('disabled'), 'Connect stayed disabled after a manual pick');
  unmount(host);
});

test('Ollama hides the key field and shows its hint', async () => {
  const { host } = mount();
  await until(() => keyInput(host), 'the key field never rendered');
  await pickProvider(host, 'ollama');
  await until(() => !keyInput(host), 'the key field stayed for Ollama');
  assert.ok(text(host).includes('No key needed. Start Ollama on this computer first.'));
  unmount(host);
});

test('Other reveals name, style, and endpoint — all needed', async () => {
  const { host } = mount();
  await until(() => keyInput(host), 'the key field never rendered');
  await pickProvider(host, 'custom');
  await until(() => inputs(host).some((el) => el.getAttribute?.('placeholder') === 'Name'), 'the Other fields never rendered');
  assert.ok(inputs(host).some((el) => String(el.getAttribute?.('placeholder') || '').includes('api.example.com')), 'endpoint field missing');
  assert.ok(button(host, 'Connect').hasAttribute('disabled'), 'Connect enabled with empty Other fields');
  unmount(host);
});

// ---------- pick ----------

test('pick lists models, nothing preselected, Say hello gated', async () => {
  const { host } = mount();
  await connectViaKey(host);
  await until(() => host.querySelector('[role="listitem"]'), 'the model list never rendered');
  assert.ok(text(host).includes('Model One'));
  assert.ok(text(host).includes('Model Two'));
  assert.ok(text(host).includes('$1 in · $2 out'));
  assert.ok(text(host).includes('Free'));
  assert.ok(button(host, 'Say hello').hasAttribute('disabled'), 'Say hello should need a selection');
  const row = [...host.querySelectorAll('[role="listitem"]')].find((el) => text(el).includes('Model One'));
  row.dispatchEvent(new Ev('click', { bubbles: true }));
  await sleep(20);
  assert.ok(!button(host, 'Say hello').hasAttribute('disabled'), 'Say hello stayed disabled after a pick');
  unmount(host);
});

test('pick with exactly one model preselects it', async () => {
  const { host } = mount({ routes: {
    'PUT /api/providers/openrouter': () => {
      const p = provider({ models: [{ id: 'only', name: 'Only Model', listed: true }] });
      state.providers.items = [p];
      emit();
      return p;
    },
  } });
  await connectViaKey(host);
  await until(() => text(host).includes('Only Model'), 'the single model never rendered');
  assert.ok(!button(host, 'Say hello').hasAttribute('disabled'), 'a single model should preselect');
  unmount(host);
});

test('the pick list keeps the DOM bounded at 5,000 models', async () => {
  const many = Array.from({ length: 5000 }, (_, i) => ({ id: `m${i}`, name: `Model ${i}`, listed: true }));
  const { host } = mount({
    'PUT /api/providers/openrouter': () => {
      const p = provider({ models: many });
      state.providers.items = [p];
      emit();
      return p;
    },
  });
  await connectViaKey(host);
  await until(() => host.querySelector('[role="listitem"]'), 'the model list never rendered');
  const mounted = host.querySelectorAll('[role="listitem"]').length;
  assert.ok(mounted > 0 && mounted < 100, `expected a bounded window, got ${mounted} rows`);
  unmount(host);
});

test('importModels runs only when the provider lists nothing', async () => {
  // Provider saves with no listed models → import runs, then pick shows
  // what the import brought back.
  const { host } = mount({ routes: {
    'POST /api/providers/openrouter/import-models': () => {
      const p = provider();
      state.providers.items = [p];
      emit();
      return { added: 2, removed: 0 };
    },
    'PUT /api/providers/openrouter': () => {
      const p = provider({ models: [] });
      state.providers.items = [p];
      emit();
      return p;
    },
  } });
  await connectViaKey(host);
  await until(() => calls.some((c) => c.method === 'POST' && c.url.includes('import-models')), 'import never ran for an empty catalog');
  await until(() => text(host).includes('Model One'), 'imported models never showed');
  unmount(host);

  // With listed models already present, no import call.
  calls.length = 0;
  const second = mount();
  await connectViaKey(second.host);
  await until(() => second.host.querySelector('[role="listitem"]'), 'the model list never rendered');
  assert.equal(calls.filter((c) => c.url.includes('import-models')).length, 0, 'import ran despite listed models');
  unmount(second.host);
});

test('pick search and the Free toggle filter the list', async () => {
  const many = Array.from({ length: 30 }, (_, i) => ({ id: `m${i}`, name: `Model-${String(i).padStart(2, '0')}`, listed: true, free: i % 2 === 0 }));
  const { host } = mount({ routes: {
    'PUT /api/providers/openrouter': () => {
      const p = provider({ models: many });
      state.providers.items = [p];
      emit();
      return p;
    },
  } });
  await connectViaKey(host);
  await until(() => inputs(host).some((el) => el.getAttribute?.('placeholder') === 'Search models'), 'the search box never rendered');
  const search = inputs(host).find((el) => el.getAttribute?.('placeholder') === 'Search models');
  await type(search, 'Model-07');
  await sleep(30);
  assert.ok(text(host).includes('Model-07'));
  assert.ok(!text(host).includes('Model-08'), 'search did not filter');
  // Clear the search, then the Free toggle alone filters.
  await type(search, '');
  await sleep(30);
  const freeBtn = button(host, 'Free');
  assert.ok(freeBtn, 'the Free toggle is missing');
  freeBtn.dispatchEvent(new Ev('click', { bubbles: true }));
  await sleep(30);
  assert.ok(text(host).includes('Model-00'), 'a free model vanished under the Free filter');
  assert.ok(!text(host).includes('Model-01'), 'a paid model showed under the Free filter');
  unmount(host);
});

test('pick shows price labels only when the catalog knows a price', async () => {
  // An all-unknown provider lists clean names — a wall of "No price
  // listed" says nothing the owner can act on.
  const { host } = mount({ routes: {
    'PUT /api/providers/openrouter': () => {
      const p = provider({ models: [
        { id: 'u1', name: 'Unknown One', listed: true, away: 'cloud_provider' },
        { id: 'u2', name: 'Unknown Two', listed: true, away: 'cloud_provider' },
      ] });
      state.providers.items = [p];
      emit();
      return p;
    },
  } });
  await connectViaKey(host);
  await until(() => host.querySelector('[role="listitem"]'), 'the model list never rendered');
  assert.ok(!text(host).includes('No price listed'), 'an all-unknown catalog showed price labels');
  unmount(host);

  // Once one entry is priced or free, every row carries its verdict —
  // including "No price listed" on the unknown ones.
  const second = mount({ routes: {
    'PUT /api/providers/openrouter': () => {
      const p = provider({ models: [
        { id: 'u1', name: 'Unknown One', listed: true, away: 'cloud_provider' },
        { id: 'f1', name: 'Free One', listed: true, free: true, away: 'cloud_provider' },
      ] });
      state.providers.items = [p];
      emit();
      return p;
    },
  } });
  await connectViaKey(second.host);
  await until(() => second.host.querySelector('[role="listitem"]'), 'the model list never rendered');
  assert.ok(text(second.host).includes('No price listed'), 'the unknown row did not say so');
  const freeRow = [...second.host.querySelectorAll('[role="listitem"]')].find((el) => text(el).includes('Free One'));
  assert.ok(text(freeRow).includes('Free'), 'the free row lost its label');
  unmount(second.host);
});

// ---------- hello ----------

test('hello success shows the reply as heading and the answered line', async () => {
  const host = await toHello({ 'POST /api/hello': { reply: 'Halo!', latencyMs: 1200 } });
  await until(() => text(host).includes('Halo!'), 'the reply never showed');
  assert.ok(text(host).includes('answered in 1.2 s'));
  assert.ok(button(host, 'Start chatting'), 'Start is missing');
  assert.ok(text(host).includes('Or set up something first'));
  unmount(host);
});

test('hello sends providerId, modelId, and language', async () => {
  const host = await toHello({ 'POST /api/hello': { reply: 'Halo!', latencyMs: 900 } });
  await until(() => text(host).includes('Halo!'), 'the reply never showed');
  const hello = calls.find((c) => c.method === 'POST' && c.url === '/api/hello');
  assert.ok(hello, 'sayHello was never called');
  assert.equal(hello.body.providerId, 'openrouter');
  assert.equal(hello.body.modelId, 'm1');
  assert.ok(hello.body.language, 'language missing from the hello body');
  unmount(host);
});

test('hello failure shows the server message and the key-path buttons', async () => {
  const host = await toHello({ 'POST /api/hello': [502, { code: 'upstream_error', detail: 'the model answered with nothing' }] });
  await until(() => text(host).includes('did not answer'), 'the failure heading never showed');
  assert.ok(text(host).includes('the model answered with nothing'), 'the server message is missing');
  assert.ok(button(host, 'Change the key'), 'CHANGE_KEY is missing');
  assert.ok(button(host, 'Pick another model'), 'PICK_OTHER is missing');
  assert.ok(button(host, 'Try again'), 'TRY_AGAIN is missing');
  unmount(host);
});

test('the slow line appears while the answer is still out', async () => {
  const { host } = mount({ routes: { 'POST /api/hello': () => new Promise(() => {}) } });
  await connectViaKey(host);
  await until(() => host.querySelector('[role="listitem"]'), 'the model list never rendered');
  host.querySelector('[role="listitem"]').dispatchEvent(new Ev('click', { bubbles: true }));
  await sleep(20);
  // Fake timers from here so the ask's HELLO_SLOW_MS timer is tickable;
  // the pending hello keeps the asking phase on screen.
  mock.timers.enable({ apis: ['setTimeout'] });
  try {
    button(host, 'Say hello').dispatchEvent(new Ev('click', { bubbles: true }));
    for (let i = 0; i < 30 && !text(host).includes('Still waiting'); i++) {
      mock.timers.tick(1000);
      await new Promise((r) => setImmediate(r));
    }
    assert.ok(text(host).includes('A cold start can take a minute'), 'the slow line never showed');
    unmount(host);
  } finally { mock.timers.reset(); }
});

test('leaving hello aborts the ask and a late answer changes nothing', async () => {
  let resolveHello;
  const pending = new Promise((r) => { resolveHello = r; });
  const host = await toHello({ 'POST /api/hello': () => pending });
  // Back during asking returns to pick.
  button(host, 'Back').dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => text(host).includes('Pick a model'), 'Back did not return to pick');
  // The abandoned request answers late — the pick must not move.
  resolveHello({ reply: 'Late answer', latencyMs: 5 });
  await sleep(30);
  assert.ok(text(host).includes('Pick a model'), 'the late answer moved the wizard');
  assert.ok(!text(host).includes('Late answer'), 'the late reply leaked onto the screen');
  unmount(host);
});

test('Change the key reconnects the same provider id, never a duplicate', async () => {
  const host = await toHello({ 'POST /api/hello': [502, { code: 'upstream_error', detail: 'no answer' }] });
  await until(() => text(host).includes('did not answer'), 'the failure heading never showed');
  button(host, 'Change the key').dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => keyInput(host), 'the key field never rendered');
  await sleep(20);
  assert.equal(doc.activeElement, keyInput(host), 'the key field is not focused');
  // The provider select is already on OpenRouter and the key is empty.
  await type(keyInput(host), 'sk-or-v1-newkey');
  host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
  await until(() => calls.filter((c) => c.method === 'PUT' && c.url.includes('/api/providers/')).length === 2, 'the second save never landed');
  const puts = calls.filter((c) => c.method === 'PUT' && c.url.includes('/api/providers/'));
  assert.equal(puts[1].url, '/api/providers/openrouter', `the retry wrote ${puts[1].url} instead of the same id`);
  assert.equal(puts[1].body.apiKey, 'sk-or-v1-newkey');
  unmount(host);
});

// ---------- finish ----------

test('finish saves lastModel and the utility role, then exits', async () => {
  let done = 0;
  const host = await toHello({ 'POST /api/hello': { reply: 'Halo!', latencyMs: 800 } }, { onDone: () => { done += 1; } });
  await until(() => text(host).includes('Halo!'), 'the reply never showed');
  calls.length = 0;
  button(host, 'Start chatting').dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => done === 1, 'onDone never fired');
  const patch = calls.find((c) => c.method === 'PATCH' && c.url === '/api/settings');
  assert.ok(patch, 'setSettings was never called');
  assert.equal(patch.body.values['models.utility.provider'], 'openrouter');
  assert.equal(patch.body.values['models.utility.model'], 'm1');
  // The composer a finished wizard lands on must hold the pick: a pick
  // it cannot read leaves "Choose model" and refuses the first send.
  const sel = selection(freshRoom());
  assert.equal(sel.runtime, 'harness');
  assert.equal(sel.providerId, 'openrouter');
  assert.equal(sel.modelId, 'm1');
  unmount(host);
});

test('unticking utility skips the settings write', async () => {
  let done = 0;
  const host = await toHello({ 'POST /api/hello': { reply: 'Halo!', latencyMs: 800 } }, { onDone: () => { done += 1; } });
  await until(() => text(host).includes('Halo!'), 'the reply never showed');
  const cb = [...host.querySelectorAll('[role="checkbox"]')][0];
  cb.dispatchEvent(new Ev('click', { bubbles: true }));
  await sleep(20);
  calls.length = 0;
  button(host, 'Start chatting').dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => done === 1, 'onDone never fired');
  assert.equal(calls.filter((c) => c.url === '/api/settings').length, 0, 'setSettings ran with utility unticked');
  unmount(host);
});

test('a failed finish save shows the error and stays', async () => {
  const host = await toHello({
    'POST /api/hello': { reply: 'Halo!', latencyMs: 800 },
    'PATCH /api/settings': [500, { code: 'internal', detail: 'the settings store is locked' }],
  });
  await until(() => text(host).includes('Halo!'), 'the reply never showed');
  button(host, 'Start chatting').dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => text(host).includes('settings store is locked'), 'the save error never showed');
  assert.ok(button(host, 'Start chatting'), 'the wizard left despite the failed save');
  unmount(host);
});

// ---------- agent hello sign-in ----------

// A stored agent whose hello is refused for credentials offers Sign in:
// the shared flow probes the stored agent (never re-saving it), runs the
// non-terminal authenticate with its URL prompt, and a clean probe
// retries the hello by itself.
test('a refused agent hello offers Sign in and recovers through the stored sign-in flow', async () => {
  const METHOD = { id: 'chat-gpt-device-code', name: 'Device code', type: 'oauth' };
  let idProbes = 0;
  let hellos = 0;
  let finishAuth;
  const { host } = mount({ routes: {
    'GET /api/agents/detect': { data: [{ id: 'fakeagent', name: 'Fake Agent', command: '/bin/fakeagent', args: ['acp'] }] },
    // /api/agents is a prefix of the status path, so one route dispatches.
    'GET /api/agents': (call) => (call.url.endsWith('/status')
      ? { signInPrompt: { url: 'https://example.test/device', message: 'Enter code FAKE-1234' } }
      : { data: [] }),
    'POST /api/agents/probe': (call) => {
      if (call.body?.id === 'fakeagent') {
        return (++idProbes === 1
          ? { ok: false, authNeeded: true, authMethods: [METHOD], models: [], error: '' }
          : { ok: true, authNeeded: false, authMethods: [], models: ['m'], error: '' });
      }
      return { ok: true, authNeeded: false, authMethods: [], models: ['m'], error: '' };
    },
    'PUT /api/agents/fakeagent': { id: 'fakeagent', name: 'Fake Agent' },
    'POST /api/agents/fakeagent/authenticate': () => new Promise((res) => { finishAuth = res; }),
    'POST /api/hello': () => (++hellos === 1
      ? [401, { code: 'agent_credential', detail: 'Authentication required' }]
      : { reply: 'Hi there', latencyMs: 42 }),
  } });
  try {
    await until(() => text(host).includes('Fake Agent'), 'the detected agent never showed');
    const rowBtn = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Connect' && text(b.closest('div')).includes('Fake Agent'));
    assert.ok(rowBtn, 'the found row Connect button is missing');
    rowBtn.dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/hello'), 'the hello call never fired', 6000);
    await until(() => text(host).includes('did not answer'), 'the credential failure never showed', 6000);
    // The agent target with agent_credential gets Sign in as the primary.
    const signInButtons = buttons(host, 'Sign in');
    assert.ok(signInButtons.length >= 1, 'Sign in is missing on a credential refusal');
    assert.ok(signInButtons.at(-1).className.includes('bg-primary'), 'Sign in is not the primary action');
    signInButtons.at(-1).dispatchEvent(new Ev('click', { bubbles: true }));
    // signInStored probes the stored agent by id — no second save.
    await until(() => idProbes === 1, 'the stored-agent probe never ran', 6000);
    await until(() => text(host).includes('Fake Agent is installed. Sign in to use it.'), 'the sign-in offer never showed', 6000);
    assert.equal(calls.filter((c) => c.method === 'PUT' && c.url.includes('/api/agents/')).length, 1, 'signInStored saved the agent again');
    // The single method offers one Sign in; it runs authenticate.
    const offer = [...host.querySelectorAll('div[role="status"]')].find((d) => text(d).includes('Sign in to use it'));
    assert.ok(offer, 'the auth offer is missing');
    button(offer, 'Sign in').dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/agents/fakeagent/authenticate'), 'authenticate never fired', 6000);
    await until(() => text(host).includes('Enter code FAKE-1234'), 'the sign-in prompt never showed', 8000);
    finishAuth();
    // The clean re-probe finishes the flow and retries the hello itself.
    await until(() => hellos === 2, 'the hello never retried', 8000);
    await until(() => text(host).includes('Hi there'), 'the retried hello never answered', 8000);
    assert.equal(idProbes, 2, `stored-agent probes = ${idProbes}`);
  } finally { unmount(host); }
});

// ---------- resume ----------

test('a signed_in resume goes to pick for that provider', async () => {
  state.providers.items = [provider({ id: 'or', name: 'OpenRouter' })];
  emit();
  const { host } = mount({ resume: { providerId: 'or', result: 'signed_in' } });
  await until(() => text(host).includes('Pick a model'), 'the resume never reached pick');
  unmount(host);
});

test('a failed resume lands on connect', async () => {
  const { host } = mount({ resume: { providerId: 'openrouter', result: 'expired' } });
  await until(() => text(host).includes('Found on this computer'), 'connect never rendered');
  unmount(host);
});

// ---------- chapter-2 rework findings ----------

// the saved body carries the preset's own style and endpoint for all
// six key providers; only a custom provider takes the typed ones.
test('each key provider saves its preset style and endpoint', async () => {
  const cases = [
    ['openrouter', 'completion', 'https://openrouter.ai/api/v1'],
    ['openai', 'responses', 'https://api.openai.com/v1'],
    ['anthropic', 'messages', 'https://api.anthropic.com/v1'],
    ['gemini', 'generatecontent', 'https://generativelanguage.googleapis.com/v1beta'],
    ['ollama', 'completion', 'http://127.0.0.1:11434/v1'],
  ];
  const keys = { openrouter: 'sk-or-v1-abc', openai: 'sk-proj-abc', anthropic: 'sk-ant-api03-x', gemini: 'AIzaSyD-abc' };
  for (const [pid, style, endpoint] of cases) {
    const puts = [];
    const { host } = mount({ routes: {
      [`PUT /api/providers/${pid}`]: (call) => {
        puts.push(call);
        const p = provider({ id: pid, name: pid, style, endpoint, models: [] });
        state.providers.items = [p];
        emit();
        return p;
      },
    } });
    try {
      if (pid === 'ollama') {
        await until(() => providerSelect(host)?._slim, 'the provider picker never mounted for ollama');
        await pickProvider(host, 'ollama');
      } else {
        await until(() => keyInput(host), `the key field never rendered for ${pid}`);
        await type(keyInput(host), keys[pid]);
      }
      host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
      await until(() => puts.length === 1, `PUT never fired for ${pid}`);
      assert.equal(puts[0].body.style, style, `${pid} saved style ${puts[0].body.style}`);
      assert.equal(puts[0].body.endpoint, endpoint, `${pid} saved endpoint ${puts[0].body.endpoint}`);
    } finally { unmount(host); }
  }
});

test('a custom provider saves the typed style and endpoint', async () => {
  const puts = [];
  const { host } = mount({ routes: {
    'PUT /api/providers/mine': (call) => {
      puts.push(call);
      const p = provider({ id: 'mine', name: 'Mine', models: [] });
      state.providers.items = [p];
      emit();
      return p;
    },
  } });
  try {
    await until(() => providerSelect(host)?._slim, 'the provider picker never mounted');
    await pickProvider(host, 'custom');
    await until(() => inputs(host).some((el) => el.getAttribute?.('placeholder') === 'Name'), 'the Other fields never rendered');
    const nameInput = inputs(host).find((el) => el.getAttribute?.('placeholder') === 'Name');
    const endpointInput = inputs(host).find((el) => String(el.getAttribute?.('placeholder') || '').includes('api.example.com'));
    await type(nameInput, 'Mine');
    await type(endpointInput, 'https://api.example.com/v1');
    host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
    await until(() => puts.length === 1, 'the custom provider was never saved');
    assert.equal(puts[0].url, '/api/providers/mine');
    assert.equal(puts[0].body.style, 'completion', 'the typed default style was not saved');
    assert.equal(puts[0].body.endpoint, 'https://api.example.com/v1');
    assert.equal(puts[0].body.name, 'Mine');
  } finally { unmount(host); }
});

// after a save-time catalogError, Retry must reach importModels; the
// stored error is only the first answer, not a loop.
test('pick retry after a save-time catalogError imports the models', async () => {
  const { host } = mount({ routes: {
    'PUT /api/providers/openrouter': () => {
      const p = provider({ models: [] });
      state.providers.items = [p];
      emit();
      return { ...p, catalogError: 'the catalog refused' };
    },
    'POST /api/providers/openrouter/import-models': () => {
      const p = provider();
      state.providers.items = [p];
      emit();
      return { added: 2, removed: 0 };
    },
  } });
  try {
    await connectViaKey(host);
    await until(() => text(host).includes('the catalog refused'), 'the catalog error never showed');
    assert.equal(calls.filter((c) => c.url.includes('import-models')).length, 0, 'import ran before Retry');
    button(host, 'Retry').dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => calls.some((c) => c.method === 'POST' && c.url.includes('import-models')), 'Retry never imported');
    await until(() => text(host).includes('Model One'), 'the imported models never showed');
  } finally { unmount(host); }
});

// the OpenRouter redirect reloads the page; the resumed run must reuse
// the provider id it already wrote, not mint openrouter-2 after a cancel.
test('a cancelled OpenRouter consent reuses the provider id on the next Sign in', async () => {
  state.providers.items = [provider({ credential: { kind: 'oauth', state: 'pending' } })];
  emit();
  const puts = [];
  const nav = [];
  globalThis.location.assign = (url) => { nav.push(url); };
  const { host } = mount({
    resume: { providerId: 'openrouter', result: 'cancelled' },
    routes: {
      'PUT /api/providers/openrouter': (call) => {
        puts.push(call);
        const p = provider({ credential: { kind: 'oauth', state: 'pending' } });
        state.providers.items = [p];
        emit();
        return p;
      },
      'PUT /api/providers/openrouter-2': (call) => { puts.push(call); return provider({ id: 'openrouter-2' }); },
      'POST /api/providers/openrouter/key-sign-in': { authorizeUrl: 'https://openrouter.ai/auth?x=1' },
      'POST /api/providers/openrouter-2/key-sign-in': { authorizeUrl: 'https://openrouter.ai/auth?x=2' },
    },
  });
  try {
    await until(() => buttons(host, 'Sign in').length === 2, 'the account presets never rendered');
    buttons(host, 'Sign in')[0].dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => puts.length === 1, 'the consent save never landed');
    assert.equal(puts[0].url, '/api/providers/openrouter', `the retry wrote ${puts[0].url}`);
    await until(() => nav.length === 1, 'the consent never redirected');
    assert.deepEqual(nav, ['https://openrouter.ai/auth?x=1'], 'the consent started for the wrong provider');
  } finally {
    delete globalThis.location.assign;
    unmount(host);
  }
});

// a custom name with no Latin letters or digits slugs to nothing; the
// base id 'custom' takes over and claimProviderId dedupes it.
test('a custom name with no Latin letters still saves under the custom base id', async () => {
  const puts = [];
  const { host } = mount({ routes: {
    'PUT /api/providers/custom': (call) => {
      puts.push(call);
      const p = provider({ id: 'custom', name: '日本', models: [] });
      state.providers.items = [p];
      emit();
      return p;
    },
  } });
  try {
    await until(() => providerSelect(host)?._slim, 'the provider picker never mounted');
    await pickProvider(host, 'custom');
    await until(() => inputs(host).some((el) => el.getAttribute?.('placeholder') === 'Name'), 'the Other fields never rendered');
    const nameInput = inputs(host).find((el) => el.getAttribute?.('placeholder') === 'Name');
    const endpointInput = inputs(host).find((el) => String(el.getAttribute?.('placeholder') || '').includes('api.example.com'));
    await type(nameInput, '日本');
    await type(endpointInput, 'https://api.example.com/v1');
    host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
    await until(() => puts.length === 1, 'the custom provider was never saved');
    assert.equal(puts[0].url, '/api/providers/custom', `saved to ${puts[0].url}`);
    assert.equal(puts[0].body.name, '日本');
  } finally { unmount(host); }
});

// a failed Sign in again resets like connectAccount: the marker goes
// and the owner reads an error toast, not a quiet notice.
test('a failed Sign in again clears the marker and toasts an error', async () => {
  state.providers.items = [provider({ keySignInSupported: true, credential: { kind: 'oauth', state: 'signed_in' } })];
  emit();
  const { host } = mount({
    resume: { providerId: 'openrouter', result: 'signed_in' },
    routes: {
      'POST /api/hello': [502, { code: 'upstream_error', detail: 'no answer' }],
      'POST /api/providers/openrouter/key-sign-in': [500, { code: 'internal', detail: 'consent refused' }],
    },
  });
  try {
    await until(() => text(host).includes('Pick a model'), 'the resume never reached pick');
    const row = [...host.querySelectorAll('[role="listitem"]')][0];
    row.dispatchEvent(new Ev('click', { bubbles: true }));
    await sleep(20);
    button(host, 'Say hello').dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => text(host).includes('did not answer'), 'hello never failed');
    button(host, 'Sign in again').dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => state.toasts.some((t) => t.kind === 'error'), 'the failure never toasted as an error');
    assert.equal(globalThis.sessionStorage.getItem(SETUP_SIGN_IN_KEY), null, 'the sign-in marker survived the failure');
  } finally { unmount(host); }
});

// the list box is the smaller of the viewport cap and the rows' own
// height: a short catalog and a narrowed search both shrink it.
test('the pick list box shrinks to the rows, including under search', async () => {
  const models = Array.from({ length: 4 }, (_, i) => ({ id: `m${i}`, name: `Model ${i}`, listed: true }));
  const { host } = mount({ routes: {
    'PUT /api/providers/openrouter': () => {
      const p = provider({ models });
      state.providers.items = [p];
      emit();
      return p;
    },
  } });
  try {
    await connectViaKey(host);
    await until(() => host.querySelector('div.windowed-list'), 'the model list never rendered');
    const height = () => String(host.querySelector('div.windowed-list').style.height);
    assert.ok(height().includes('min(50vh, 28rem'), `the viewport cap is missing: ${height()}`);
    assert.ok(height().includes('224px'), `4 rows should give 224px, got ${height()}`);
    const search = inputs(host).find((el) => el.getAttribute?.('placeholder') === 'Search models');
    await type(search, 'Model 0');
    await until(() => height().includes('56px'), `one row should give 56px, got ${height()}`);
  } finally { unmount(host); }
});

// the toggle, the search field, and the key inputs share one height:
// h-8, and h-10 below the sm breakpoint.
test('the pick controls and key inputs share the h-8/h-10 heights', async () => {
  const { host } = mount();
  try {
    await until(() => keyInput(host), 'the key field never rendered');
    assert.ok(keyInput(host).className.includes('h-8') && keyInput(host).className.includes('max-sm:h-10'), 'the key input heights are wrong');
    await connectViaKey(host);
    const search = inputs(host).find((el) => el.getAttribute?.('placeholder') === 'Search models');
    assert.ok(search.className.includes('h-8') && search.className.includes('max-sm:h-10'), 'the search field heights are wrong');
    const radios = [...host.querySelectorAll('[role="radio"]')];
    assert.equal(radios.length, 2, 'the All/Free toggle is missing');
    const group = radios[0].closest('[role="radiogroup"]') || host.querySelector('[role="radiogroup"]');
    assert.ok(group.className.includes('h-8') && group.className.includes('max-sm:h-10'), `toggle heights are wrong: ${group.className}`);
  } finally { unmount(host); }
});

// a detected or catalog agent id with a FILLED glyph shows it; one
// without falls back to the generic bot instead of an empty slot.
test('detected agents get their filled glyph where one exists', async () => {
  const { host } = mount({ routes: {
    'GET /api/agents/detect': { data: [
      { id: 'devin', name: 'Devin', command: '/usr/bin/devin', args: ['acp'] },
      { id: 'auggie', name: 'Auggie', command: '/usr/bin/auggie', args: ['--acp'] },
    ] },
  } });
  try {
    await until(() => text(host).includes('Devin'), 'the found rows never showed');
    const iconFor = (name) => {
      const nameEl = [...host.querySelectorAll('span')].find((el) => el.textContent === name);
      return nameEl?.closest('div')?.querySelector('svg') || null;
    };
    assert.equal(iconFor('Devin')?.getAttribute('fill'), 'currentColor', 'devin lost its filled glyph');
    assert.equal(iconFor('Auggie')?.getAttribute('fill'), 'none', 'auggie should fall back to the stroked bot');
  } finally { unmount(host); }
});

// the failed step names what went wrong and its buttons keep the
// 40px phone height.
test('the failed step shows FAIL_DETAIL and 40px phone buttons', async () => {
  const host = await toHello({ 'POST /api/hello': [502, { code: 'upstream_error', detail: 'boom' }] });
  try {
    await until(() => text(host).includes('did not answer'), 'the failure heading never showed');
    assert.ok(text(host).includes('What went wrong'), 'FAIL_DETAIL is missing');
    for (const label of ['Change the key', 'Pick another model', 'Try again']) {
      const b = button(host, label);
      assert.ok(b, `${label} is missing`);
      assert.ok(b.className.includes('max-sm:h-10'), `${label} is not 40px on phones`);
    }
  } finally { unmount(host); }
});

// below sm the wizard container uses pt-4; from sm up the clamp stays.
test('the wizard container pads pt-4 below sm and clamps from sm up', async () => {
  const { host } = mount();
  try {
    await until(() => text(host).includes('Found on this computer'), 'connect never rendered');
    const root = host.querySelector('div.max-w-xl');
    assert.ok(root, 'the wizard container is missing');
    assert.ok(root.className.includes('pt-4'), 'pt-4 is missing below sm');
    assert.ok(root.className.includes('sm:pt-[clamp'), 'the sm clamp is missing');
  } finally { unmount(host); }
});

// The found-agents rows moved to connect when AcpStep became install-only;
// the probe-before-save contract the old step tests covered lives here now.
test('a found agent row probes, saves, and goes to hello', async () => {
  const { host } = mount({ routes: {
    'GET /api/agents/detect': { data: [{ id: 'claude', name: 'Claude Agent', command: '/usr/bin/claude-agent-acp', args: ['--acp'] }] },
    'POST /api/agents/probe': { ok: true, authNeeded: false, authMethods: [], models: ['m'], error: '' },
    'PUT /api/agents/claude': { id: 'claude', name: 'Claude Agent' },
    'POST /api/hello': { reply: 'Hi there', latencyMs: 40 },
  } });
  try {
    await until(() => text(host).includes('Claude Agent'), 'the found row never showed');
    const rowBtn = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Connect' && text(b.closest('div')).includes('Claude Agent'));
    assert.ok(rowBtn, 'the found row Connect button is missing');
    rowBtn.dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => calls.some((c) => c.method === 'PUT' && c.url === '/api/agents/claude'), 'the agent was never saved');
    const pi = calls.findIndex((c) => c.method === 'POST' && c.url === '/api/agents/probe');
    const si = calls.findIndex((c) => c.method === 'PUT' && c.url === '/api/agents/claude');
    assert.ok(pi !== -1 && si !== -1 && pi < si, 'the save ran before the probe');
    assert.deepEqual(calls[pi].body, { command: '/usr/bin/claude-agent-acp', args: ['--acp'] });
    await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/hello'), 'hello never fired for the agent');
    assert.equal(calls.find((c) => c.url === '/api/hello').body.agentId, 'claude');
  } finally { unmount(host); }
});

// A terminal sign-in method saves the agent before the offer — the
// sign-in terminal needs a stored agent — then Sign in opens the panel,
// and the post-sign-in re-probe is what reaches hello.
test('a found agent that needs sign-in saves first, offers Sign in, and hello waits for the clean re-probe', async () => {
  const method = { id: 'login', name: 'Terminal login', type: 'terminal', command: ['/usr/bin/other', '--login'], env: {} };
  let n = 0;
  const { host } = mount({ routes: {
    'GET /api/agents/detect': { data: [{ id: 'other', name: 'Other Agent', command: '/usr/bin/other', args: ['--acp'] }] },
    'POST /api/agents/probe': () => (++n === 1
      ? { ok: false, authNeeded: true, authMethods: [method], models: [], error: '' }
      : { ok: true, authNeeded: false, authMethods: [], models: ['m'], error: '' }),
    'PUT /api/agents/other': { id: 'other', name: 'Other Agent' },
    'POST /api/hello': { reply: 'Hi', latencyMs: 30 },
  } });
  try {
    await until(() => text(host).includes('Other Agent'), 'the found row never showed');
    assert.ok(text(host).includes('Uses the login it already has'), 'the found-row note is missing before any flow');
    const rowBtn = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Connect' && text(b.closest('div')).includes('Other Agent'));
    assert.ok(rowBtn, 'the found row Connect button is missing');
    rowBtn.dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => calls.some((c) => c.method === 'PUT' && c.url === '/api/agents/other'), 'the pre-sign-in save never happened');
    await until(() => text(host).includes('Other Agent is installed. Sign in to use it.'), 'the sign-in offer never showed');
    assert.equal(text(host).includes('Uses the login it already has'), false, 'the found-row note contradicted the sign-in offer');
    assert.equal(calls.some((c) => c.url === '/api/hello'), false, 'hello fired before sign-in');
    const signIn = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Sign in');
    assert.ok(signIn, 'the Sign in button is missing');
    assert.equal(text(host).includes('Program'), false, 'the panel opened by itself');
    signIn.dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => text(host).includes('Program'), 'the sign-in panel never opened');
    const open = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Open terminal');
    assert.ok(open, 'Open terminal is missing');
    open.dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => doc.body.textContent.includes('Running:'), 'the sign-in terminal never showed');
    const close = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Close');
    assert.ok(close, 'the terminal Close button is missing');
    close.dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/hello'), 'hello never fired after sign-in', 4000);
    assert.equal(calls.filter((c) => c.method === 'PUT' && c.url.startsWith('/api/agents/')).length, 1, 'the agent was saved twice');
    const probes = calls.filter((c) => c.url === '/api/agents/probe').map((c) => c.body);
    assert.deepEqual(probes[0], { command: '/usr/bin/other', args: ['--acp'] });
    assert.deepEqual(probes[1], { id: 'other' });
    assert.equal(calls.find((c) => c.url === '/api/hello').body.agentId, 'other');
  } finally { unmount(host); }
});

// A failed post-sign-in re-probe leaves the row's ProbeResult as the only
// retry: the header Connect is gone for auth/login/failed, so the row can
// never offer two Check again buttons or a second save.
test('a found agent whose post-sign-in probe fails keeps one Check again and no Connect', async () => {
  const method = { id: 'login', name: 'Terminal login', type: 'terminal', command: ['/usr/bin/other', '--login'], env: {} };
  let n = 0;
  const { host } = mount({ routes: {
    'GET /api/agents/detect': { data: [{ id: 'other', name: 'Other Agent', command: '/usr/bin/other', args: ['--acp'] }] },
    'POST /api/agents/probe': () => (++n === 1
      ? { ok: false, authNeeded: true, authMethods: [method], models: [], error: '' }
      : { ok: false, authNeeded: false, authMethods: [], models: [], error: 'still broken' }),
    'PUT /api/agents/other': { id: 'other', name: 'Other Agent' },
  } });
  try {
    await until(() => text(host).includes('Other Agent'), 'the found row never showed');
    const rowBtn = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Connect' && text(b.closest('div')).includes('Other Agent'));
    assert.ok(rowBtn, 'the found row Connect button is missing');
    rowBtn.dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => text(host).includes('Other Agent is installed. Sign in to use it.'), 'the sign-in offer never showed');
    const signIn = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Sign in');
    assert.ok(signIn, 'the Sign in button is missing');
    signIn.dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => text(host).includes('Program'), 'the sign-in panel never opened');
    [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Open terminal').dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => doc.body.textContent.includes('Running:'), 'the sign-in terminal never showed');
    [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Close').dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => text(host).includes('The agent did not start.'), 'the failure never showed', 4000);
    // The row is the smallest div holding both the name and the result.
    const row = [...host.querySelectorAll('div')]
      .filter((d) => text(d).includes('Other Agent') && text(d).includes('Check again'))
      .sort((a, b) => text(a).length - text(b).length)[0];
    assert.ok(row, 'the found row never resolved');
    assert.equal(buttons(row, 'Check again').length, 1, 'Check again missing or doubled');
    assert.equal(buttons(row, 'Connect').length, 0, 'the header Connect stayed after the failure');
    assert.equal((text(row).match(/The agent did not start\./g) || []).length, 1, 'the failure text doubled');
  } finally { unmount(host); }
});
