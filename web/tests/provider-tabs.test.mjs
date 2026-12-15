// Providers page tabs: the server's `connection` field alone decides
// which tab a provider or preset lands on — never an endpoint or a
// hostname guess. The OAuth tab carries its own intro and empty state.
import { mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { providersForTab, presetsForTab, PROVIDERS_PAGE_INTRO, OAUTH_PROVIDERS_INTRO, OAUTH_PROVIDERS_EMPTY } from '../lib/providers.js';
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

// T1 — providersForTab compares the connection field and nothing else:
// an api_key provider on an openrouter endpoint and an oauth provider on
// an api.openai endpoint each land on the tab their field names.
test('T1 providersForTab filters by connection only', () => {
  const list = [
    { id: 'or', connection: 'api_key', endpoint: 'https://openrouter.ai/api/v1' },
    { id: 'cg', connection: 'oauth', endpoint: 'https://api.openai.com/v1' },
  ];
  assert.deepEqual(providersForTab(list, 'api_key').map((p) => p.id), ['or']);
  assert.deepEqual(providersForTab(list, 'oauth').map((p) => p.id), ['cg']);
});

// T2 — presetsForTab applies the same rule to the preset list.
test('T2 presetsForTab splits presets by connection', () => {
  const list = [
    { id: 'chatgpt', connection: 'oauth' },
    { id: 'openrouter', connection: 'oauth' },
    { id: 'openai', connection: 'api_key' },
  ];
  assert.deepEqual(presetsForTab(list, 'oauth').map((p) => p.id).sort(), ['chatgpt', 'openrouter']);
  assert.deepEqual(presetsForTab(list, 'api_key').map((p) => p.id), ['openai']);
});

const prov = (id, connection, extra = {}) => ({
  id, name: id, style: 'completion', endpoint: 'https://x', stream: true,
  broken: false, aggregator: '', models: [], credential: { kind: 'none', state: 'unset' },
  connection, signInSupported: false, ...extra,
});

const PRESETS = [
  { id: 'chatgpt', title: 'ChatGPT plan', why: 'w', endpoint: 'https://chatgpt.com/backend-api/codex', style: 'responses', needsKey: false, local: false, custom: false, connection: 'oauth' },
  { id: 'openrouter', title: 'OpenRouter', why: 'w', endpoint: 'https://openrouter.ai/api/v1', style: 'completion', needsKey: true, local: false, custom: false, connection: 'oauth' },
  { id: 'openai', title: 'OpenAI', why: 'w', endpoint: 'https://api.openai.com/v1', style: 'responses', needsKey: true, local: false, custom: false, connection: 'api_key' },
];

const mount = async ({ section = 'providers', arg = '', providers = [] } = {}) => {
  resetModelPresets();
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.projects = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section, arg };
  state.providers = { items: providers, status: 'ready', error: null };
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/providers': { data: providers },
    'GET /api/model-presets': { data: PRESETS },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => doc.querySelector('[role="tablist"]'), 'the provider tabs did not render');
  return host;
};

const tabs = () => [...doc.querySelectorAll('[role="tab"]')].map((el) => el.textContent.trim());
const unmount = (host) => { render(null, host); host.remove(); };

// T3 — #/settings/oauth and #/settings/oauth/<id> land on the OAuth tab;
// the arg is the provider id an editor opens for.
test('T3 oauth route resolves to the oauth tab with provider arg', async () => {
  const host = await mount({ section: 'oauth', arg: 'cg', providers: [prov('cg', 'oauth')] });
  try {
    const selected = doc.querySelector('[role="tab"][aria-selected="true"]');
    assert.equal(selected?.textContent.trim(), 'OAuth', 'the OAuth tab is not current');
    await until(() => doc.body.textContent.includes('Edit'), 'the provider editor did not open for the arg');
  } finally { unmount(host); }
});

// T4 — the OAuth tab renders its intro and, with no oauth providers, the
// exact empty-state copy from the contract.
test('T4 oauth tab intro and empty state', async () => {
  const host = await mount({ section: 'oauth', providers: [prov('or', 'api_key')] });
  try {
    await until(() => doc.body.textContent.includes(OAUTH_PROVIDERS_INTRO), 'the OAuth intro did not render');
    await until(() => doc.body.textContent.includes(OAUTH_PROVIDERS_EMPTY), 'the OAuth empty state did not render');
    assert.ok(doc.body.textContent.includes(PROVIDERS_PAGE_INTRO), 'the page intro did not render');
  } finally { unmount(host); }
});

// T5 — each tab renders only its own connection's rows.
test('T5 tabs render only their connection rows', async () => {
  const list = [prov('or', 'api_key', { name: 'KeyProvider' }), prov('cg', 'oauth', { name: 'OAuthProvider' })];
  const apiHost = await mount({ section: 'providers', providers: list });
  try {
    await until(() => doc.body.textContent.includes('KeyProvider'), 'the api_key row did not render');
    assert.equal(doc.body.textContent.includes('OAuthProvider'), false, 'an oauth row leaked onto the API tab');
  } finally { unmount(apiHost); }
  const oauthHost = await mount({ section: 'oauth', providers: list });
  try {
    await until(() => doc.body.textContent.includes('OAuthProvider'), 'the oauth row did not render');
    assert.equal(doc.body.textContent.includes('KeyProvider'), false, 'an api_key row leaked onto the OAuth tab');
  } finally { unmount(oauthHost); }
});

// T6 — the tab strip is API providers, OAuth, ACP agents, in that order.
test('T6 tab strip order and labels', async () => {
  const host = await mount({ providers: [] });
  try {
    assert.deepEqual(tabs(), ['API providers', 'OAuth', 'ACP agents']);
  } finally { unmount(host); }
});
