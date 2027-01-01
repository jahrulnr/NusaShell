// The OAuth tab's one-click connect: ConnectAction on a provider row starts
// the device or key flow by the provider's flags, and a preset's Connect
// writes the provider then starts that same flow — no form, no second
// click. The helpers stay pure: the server's connection and credential
// fields decide everything.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { connectLabel, presetProviderDocument, presetsWithoutProviders, providerDisplay } from '../lib/providers.js';
import { resetModelPresets } from '../lib/modelpresets.js';

installDOM();

const { SettingsView } = await import('../components/settings.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const prov = (id, extra = {}) => ({
  id, name: id, style: 'responses', endpoint: 'https://chatgpt.com/backend-api/codex',
  stream: true, broken: false, aggregator: '', models: [],
  credential: { kind: 'none', state: 'unset' },
  connection: 'oauth', signInSupported: true, keySignInSupported: false, ...extra,
});

const PRESETS = [
  { id: 'chatgpt', title: 'ChatGPT plan', why: 'chatgpt-why', endpoint: 'https://chatgpt.com/backend-api/codex', style: 'responses', needsKey: false, local: false, custom: false, connection: 'oauth' },
  { id: 'openrouter', title: 'OpenRouter', why: 'openrouter-why', endpoint: 'https://openrouter.ai/api/v1', style: 'completion', needsKey: true, local: false, custom: false, connection: 'oauth' },
  { id: 'openai', title: 'OpenAI', why: 'openai-why', endpoint: 'https://api.openai.com/v1', style: 'responses', needsKey: true, local: false, custom: false, connection: 'api_key' },
];

const startBody = () => ({
  signInId: 'sess-1', userCode: 'ABCD-1234', verificationUrl: 'https://vendor.example/device',
  intervalSeconds: 3600, expiresAt: new Date(Date.now() + 900_000).toISOString(),
});

const buttons = (text) => [...doc.querySelectorAll('button')].filter((el) => el.textContent.trim() === text);
const hasButton = (text) => buttons(text).length > 0;
const postCalls = (suffix) => calls.filter((c) => c.method === 'POST' && c.url.endsWith(suffix));
const putCalls = () => calls.filter((c) => c.method === 'PUT' && c.url.startsWith('/api/providers/'));

const mount = async ({ arg = '', providers = [], routes = {}, presetData = PRESETS } = {}) => {
  resetModelPresets();
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.projects = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section: 'oauth', arg };
  state.providers = { items: providers, status: 'ready', error: null };
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/model-presets': { data: presetData },
    'GET /api/providers': { data: providers },
    ...routes,
  });
  calls.length = 0;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => doc.querySelector('[role="tablist"]'), 'the provider tabs did not render');
  return host;
};

// C1 — connectLabel reads only connection and credential.state.
test('C1 connectLabel follows the server fields', () => {
  assert.equal(connectLabel(prov('a', { credential: { kind: 'oauth', state: 'needs_sign_in' } })), 'Sign in again');
  assert.equal(connectLabel(prov('b')), 'Connect');
  assert.equal(connectLabel(prov('c', { credential: { kind: 'oauth', state: 'signed_in' } })), null);
  assert.equal(connectLabel(prov('d', { connection: 'api_key' })), null);
});

// providerDisplay composes name + serviceLabel only when the label adds
// something: distinct labels join with " · ", a name already equal to its
// label or a missing label shows the name once, and a missing name falls
// back to the id before the label.
test('providerDisplay joins the service label only when it adds information', () => {
  assert.equal(providerDisplay({ id: 'oai', name: 'OpenAI', serviceLabel: 'OpenAI API' }), 'OpenAI · OpenAI API');
  assert.equal(providerDisplay({ id: 'cg', name: 'OpenAI', serviceLabel: 'ChatGPT plan' }), 'OpenAI · ChatGPT plan');
  assert.equal(providerDisplay({ id: 'x', name: 'ChatGPT plan', serviceLabel: 'ChatGPT plan' }), 'ChatGPT plan');
  assert.equal(providerDisplay({ id: 'or', name: 'OpenRouter', serviceLabel: '' }), 'OpenRouter');
  assert.equal(providerDisplay({ id: 'or', name: 'OpenRouter' }), 'OpenRouter');
  assert.equal(providerDisplay({ id: 'oai', serviceLabel: 'OpenAI API' }), 'oai · OpenAI API');
  assert.equal(providerDisplay(undefined), '');
});

// C2 — presetProviderDocument carries exactly the settled keys, no apiKey.
test('C2 presetProviderDocument builds the preset PUT document', () => {
  const doc = presetProviderDocument(PRESETS[0]);
  assert.deepEqual(Object.keys(doc).sort(), ['aggregator', 'endpoint', 'id', 'models', 'name', 'style']);
  assert.equal(doc.id, 'chatgpt');
  assert.equal(doc.name, 'ChatGPT plan');
  assert.equal(doc.endpoint, 'https://chatgpt.com/backend-api/codex');
  assert.equal(doc.style, 'responses');
  assert.deepEqual(doc.models, []);
  assert.equal('apiKey' in doc, false);
});

// C3 — a device provider's Connect starts one sign-in and shows the code.
test('C3 ConnectAction starts the device flow on the row', async () => {
  const host = await mount({
    providers: [prov('chatgpt')],
    presetData: [],
    routes: {
      'POST /api/providers/chatgpt/sign-in': [202, startBody()],
      'GET /api/providers/chatgpt/sign-in/': { status: 'pending' },
    },
  });
  try {
    await until(() => hasButton('Connect'), 'the Connect button did not render');
    buttons('Connect')[0].click();
    await until(() => postCalls('/sign-in').length === 1, 'the sign-in start was not sent once');
    assert.equal(postCalls('/sign-in')[0].url, '/api/providers/chatgpt/sign-in');
    await until(() => doc.body.textContent.includes('ABCD-1234'), 'the device code did not render');
    assert.ok(doc.body.textContent.includes('https://vendor.example/device'), 'the verification link did not render');
  } finally {
    render(null, host);
    host.remove();
  }
});

// C4 — a key provider's Connect starts the consent and leaves for the vendor.
test('C4 ConnectAction starts the key flow and navigates', async () => {
  const navigated = [];
  location.assign = (u) => navigated.push(u);
  const host = await mount({
    providers: [prov('openrouter', {
      endpoint: 'https://openrouter.ai/api/v1', style: 'completion',
      signInSupported: false, keySignInSupported: true,
    })],
    presetData: [],
    routes: {
      'POST /api/providers/openrouter/key-sign-in': {
        authorizeUrl: 'https://openrouter.ai/auth?callback_url=x',
        expiresAt: '2026-01-01T00:10:00Z',
      },
    },
  });
  try {
    await until(() => hasButton('Connect'), 'the Connect button did not render');
    buttons('Connect')[0].click();
    await until(() => navigated.length === 1, 'the browser was not sent to the vendor');
    assert.equal(postCalls('/key-sign-in').length, 1, 'the key sign-in start was not sent once');
    assert.equal(navigated[0], 'https://openrouter.ai/auth?callback_url=x');
    assert.equal(doc.body.textContent.includes('enter the code'), false, 'a device block rendered for a key provider');
  } finally {
    delete location.assign;
    render(null, host);
    host.remove();
  }
});

// C5 — a preset Connect with no provider writes it, reloads, and starts the
// new provider's device flow; the form route is never opened.
test('C5 preset Connect creates the provider and starts sign-in', async () => {
  let created = false;
  const cg = prov('chatgpt');
  const host = await mount({
    providers: [],
    routes: {
      'PUT /api/providers/chatgpt': () => {
        created = true;
        return [200, { id: 'chatgpt', name: 'ChatGPT plan' }];
      },
      'GET /api/providers': () => ({ data: created ? [cg] : [] }),
      'POST /api/providers/chatgpt/sign-in': [202, startBody()],
      'GET /api/providers/chatgpt/sign-in/': { status: 'pending' },
    },
  });
  try {
    await until(() => hasButton('Connect'), 'the preset Connect did not render');
    buttons('Connect')[0].click();
    await until(() => putCalls().length === 1, 'the provider was not written once');
    assert.equal(putCalls()[0].url, '/api/providers/chatgpt');
    assert.deepEqual(putCalls()[0].body, {
      name: 'ChatGPT plan', style: 'responses',
      endpoint: 'https://chatgpt.com/backend-api/codex', aggregator: '', models: [],
    });
    await until(() => postCalls('/sign-in').length === 1, 'the sign-in was not started on the new provider');
    assert.equal(postCalls('/sign-in')[0].url, '/api/providers/chatgpt/sign-in');
    await until(() => doc.body.textContent.includes('ABCD-1234'), 'the device code did not render on the row');
    assert.equal(location.hash.includes('/new'), false, 'the new-provider form route opened');
  } finally {
    render(null, host);
    host.remove();
  }
});

// C6 — a preset whose id is already a provider is not listed: the row's
// ConnectAction is the one Connect, and it starts the sign-in — no PUT.
test('C6 an existing provider hides its preset and keeps one Connect', async () => {
  const host = await mount({
    providers: [prov('chatgpt')],
    routes: {
      'POST /api/providers/chatgpt/sign-in': [202, startBody()],
      'GET /api/providers/chatgpt/sign-in/': { status: 'pending' },
    },
  });
  try {
    await until(() => hasButton('Connect'), 'the row Connect did not render');
    assert.equal(buttons('Connect').length, 1, 'the preset offered a second Connect');
    assert.equal(doc.body.textContent.includes('chatgpt-why'), false, 'a preset row still rendered');
    buttons('Connect')[0].click();
    await until(() => postCalls('/sign-in').length === 1, 'the sign-in was not started');
    assert.equal(putCalls().length, 0, 'a second provider was written');
    assert.equal(postCalls('/sign-in')[0].url, '/api/providers/chatgpt/sign-in');
  } finally {
    render(null, host);
    host.remove();
  }
});

// C7 — a refused PUT shows the server's message and starts nothing.
test('C7 a failed preset connect shows the error', async () => {
  const host = await mount({
    providers: [],
    routes: {
      'PUT /api/providers/chatgpt': [409, { code: 'conflict', detail: 'the provider record cannot be written' }],
    },
  });
  try {
    await until(() => hasButton('Connect'), 'the preset Connect did not render');
    buttons('Connect')[0].click();
    await until(() => doc.body.textContent.includes('Could not create the provider'), 'the error block did not render');
    assert.ok(doc.body.textContent.includes('the provider record cannot be written'), 'the server message did not render');
    assert.equal(postCalls('/sign-in').length, 0, 'a sign-in started after a failed write');
  } finally {
    render(null, host);
    host.remove();
  }
});

// R1 — presetsWithoutProviders drops only the presets a provider already
// covers, keeping the rest in order.
test('R1 presetsWithoutProviders removes covered presets', () => {
  const presets = [PRESETS[0], PRESETS[1], PRESETS[2]];
  const providers = [prov('chatgpt'), prov('openai', { connection: 'api_key' })];
  assert.deepEqual(presetsWithoutProviders(presets, providers).map((p) => p.id), ['openrouter']);
  assert.deepEqual(presetsWithoutProviders(presets, []).map((p) => p.id), ['chatgpt', 'openrouter', 'openai']);
});

// R2 — with chatgpt already a provider, its preset is not listed; the
// provider row's ConnectAction is the only Connect for it.
test('R2 an existing provider leaves no preset Connect', async () => {
  const host = await mount({
    providers: [prov('chatgpt')],
    presetData: [PRESETS[0]],
    routes: {
      'POST /api/providers/chatgpt/sign-in': [202, startBody()],
      'GET /api/providers/chatgpt/sign-in/': { status: 'pending' },
    },
  });
  try {
    await until(() => hasButton('Connect'), 'the row Connect did not render');
    assert.equal(buttons('Connect').length, 1, 'a preset Connect rendered beside the provider');
    assert.equal(doc.body.textContent.includes('chatgpt-why'), false, 'the covered preset still rendered');
  } finally {
    render(null, host);
    host.remove();
  }
});

// R3 — the sign-in block spans the row below the text: it is a sibling of
// the row's inner button, never a child of the badge column.
test('R3 the sign-in block renders full width under the row text', async () => {
  const host = await mount({
    providers: [prov('chatgpt')],
    presetData: [],
    routes: {
      'POST /api/providers/chatgpt/sign-in': [202, startBody()],
      'GET /api/providers/chatgpt/sign-in/': { status: 'pending' },
    },
  });
  try {
    await until(() => hasButton('Connect'), 'the Connect button did not render');
    buttons('Connect')[0].click();
    await until(() => doc.body.textContent.includes('enter the code'), 'the device block did not render');
    const codeP = [...doc.querySelectorAll('p')].find((p) => p.textContent.includes('enter the code'));
    let block = codeP;
    while (block && !block.classList?.contains('w-full')) block = block.parentNode;
    assert.ok(block, 'the full-width sign-in block was not found');
    const row = block.parentNode?.parentNode;
    assert.ok(row?.classList?.contains('flex-wrap'), 'the block is not a direct child line of the provider row');
    const badgeCol = [...row.querySelectorAll('div')].find((el) => el.classList.contains('sm:items-end'));
    assert.ok(badgeCol, 'the badge column was not found');
    assert.equal(badgeCol.contains(block), false, 'the sign-in block rendered inside the badge column');
  } finally {
    render(null, host);
    host.remove();
  }
});
