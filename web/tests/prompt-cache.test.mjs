// The two prompt-cache controls: a model declaration on the provider, and
// the conversation setting that turns it on. The model admits "" / 5m / 30m /
// 1h / 12h / 24h; the conversation setting keeps "" / 5m / 1h.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { PROMPT_CACHE_TTLS, promptCacheTtlValue } from '../lib/providers.js';

installDOM();

const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};
const { SettingsView } = await import('../components/settings.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const button = (text) => [...doc.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const modelButton = () => [...doc.querySelectorAll('button')].find((el) => el.textContent.includes('M1'));
const cacheSelect = () => [...doc.querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === 'Prompt cache');
const lifetimeSelect = () => [...doc.querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === 'Cache lifetime');

const provider = (ttl) => ({
  id: 'or', name: 'OpenRouter', style: 'completion', endpoint: 'https://openrouter.ai/api/v1', stream: true,
  credential: { kind: 'none', state: 'unset' }, signInSupported: false,
  models: [{ id: 'm1', name: 'M1', promptCacheTtl: ttl }],
});

let host;
beforeEach(() => {
  // A provider editor test navigates when its dialog closes. Replace the
  // address without a hashchange so that navigation cannot leak into the
  // General test after beforeEach has selected its own route.
  history.replaceState(null, '', '/');
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.projects = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section: 'general' };
});
afterEach(() => {
  if (host) render(null, host);
  host = null;
});

function mount() {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
}

test('a prompt-cache declaration is automatic unless it is a vocabulary token', () => {
  assert.deepEqual(PROMPT_CACHE_TTLS.map((o) => o.text), ['Automatic', '5 minutes', '30 minutes', '1 hour', '12 hours', '24 hours']);
  assert.deepEqual(PROMPT_CACHE_TTLS.map((o) => o.value), ['', '5m', '30m', '1h', '12h', '24h']);
  assert.equal(promptCacheTtlValue(undefined), '');
  assert.equal(promptCacheTtlValue(''), '');
  assert.equal(promptCacheTtlValue('2h'), '');
  assert.equal(promptCacheTtlValue('30m'), '30m');
  assert.equal(promptCacheTtlValue('12h'), '12h');
  assert.equal(promptCacheTtlValue('24h'), '24h');
  assert.equal(promptCacheTtlValue('5m'), '5m');
  assert.equal(promptCacheTtlValue('1h'), '1h');
});

test('the model editor shows an unknown token as automatic and saves 30m on the provider', async () => {
  state.route = { view: 'settings', section: 'providers', arg: 'or' };
  state.providers = { status: 'ready', items: [provider('2h')], error: null };
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/providers': { data: [provider('1h')] },
    'PUT /api/providers/': (call) => [200, { id: 'or', name: 'OpenRouter', added: [], ...call.body }],
  });
  mount();
  await until(() => modelButton(), 'the model row did not open');
  modelButton().click();
  await until(() => lifetimeSelect(), 'the cache-lifetime select was not there');
  await until(() => lifetimeSelect()._value === '', 'an unknown token was not shown as automatic');
  assert.deepEqual(lifetimeSelect()._slim.data.map((o) => o.text), ['Automatic', '5 minutes', '30 minutes', '1 hour', '12 hours', '24 hours']);
  lifetimeSelect()._slim.events.afterChange([{ value: '30m' }]);
  await sleep(20);
  button('Save').click();
  await until(() => calls.some((call) => call.method === 'PUT'), 'the provider was not saved');
  const body = calls.find((call) => call.method === 'PUT').body;
  assert.equal(body.models[0].promptCacheTtl, '30m');
  assert.equal(body.models[0].id, 'm1');
});

test('choosing not declared omits the token from the provider document', async () => {
  state.route = { view: 'settings', section: 'providers', arg: 'or' };
  state.providers = { status: 'ready', items: [provider('1h')], error: null };
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/providers': { data: [provider('')] },
    'PUT /api/providers/': (call) => [200, { id: 'or', name: 'OpenRouter', added: [], ...call.body }],
  });
  mount();
  await until(() => modelButton(), 'the model row did not open');
  modelButton().click();
  await until(() => lifetimeSelect()?._value === '1h', 'the stored 1h was not shown');
  lifetimeSelect()._slim.events.afterChange([{ value: '' }]);
  await sleep(20);
  button('Save').click();
  await until(() => calls.some((call) => call.method === 'PUT'), 'the provider was not saved');
  const model = calls.find((call) => call.method === 'PUT').body.models[0];
  assert.equal(Object.hasOwn(model, 'promptCacheTtl'), false);
});

const REFUSED = 'the settings file is read-only';

test('the conversation field offers only the stored tokens, saves 1h, and shows a refusal', async () => {
  state.route = { view: 'settings', section: 'conversation' };
  let stored = '';
  let refuse = false;
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/settings': () => ({ conversation: { prompt_cache_ttl: stored } }),
    'PATCH /api/settings': (call) => {
      if (refuse) return [500, { code: 'internal', detail: REFUSED }];
      stored = call.body.values['conversation.prompt_cache_ttl'];
      return [200, { conversation: { prompt_cache_ttl: stored } }];
    },
  });
  mount();
  await until(() => cacheSelect(), 'the prompt-cache field was not on Conversation');
  assert.deepEqual(cacheSelect()._slim.data.map((o) => [o.value, o.text]), [['', 'Off'], ['5m', '5 minutes'], ['1h', '1 hour']]);
  cacheSelect()._slim.events.afterChange([{ value: '1h' }]);
  await until(() => calls.some((call) => call.method === 'PATCH'), '1h was not saved');
  assert.deepEqual(calls.find((call) => call.method === 'PATCH').body, { values: { 'conversation.prompt_cache_ttl': '1h' } });
  await until(() => doc.body.textContent.includes('Saved'), 'the save was not confirmed');

  cacheSelect()._slim.events.afterChange([{ value: '' }]);
  await until(() => stored === '', 'Off was not saved');
  assert.deepEqual(calls.filter((call) => call.method === 'PATCH').at(-1).body, { values: { 'conversation.prompt_cache_ttl': '' } });
  await sleep(20);

  refuse = true;
  cacheSelect()._slim.events.afterChange([{ value: '5m' }]);
  await until(() => doc.body.textContent.includes(REFUSED), 'the server sentence was not shown');
  assert.equal(stored, '', 'the refused choice was stored');
});
