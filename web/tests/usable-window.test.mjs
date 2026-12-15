// Settings → Providers → a model's usable window: the editor writes the
// integer only when the owner typed one. An empty field is unset — the
// field is absent from the PUT document (which clears it under full
// replace), never `0`. The maximum stays its own field and its own display.
import { calls, mockApi, sleep } from './env.mjs';
import { Ev, doc, installDOM } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';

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
const labeledInput = (label) => [...doc.querySelectorAll('input')]
  .find((el) => el.parentNode?.textContent.includes(label));
const contextInput = () => labeledInput('Context window (tokens)');
const usableInput = () => labeledInput('Usable window (tokens)');
// The model fields commit on the input's change event (blur/Enter), like
// every other number field in the editor.
const edit = (el, value) => {
  el.value = value;
  el.dispatchEvent(new Ev('change', { bubbles: true }));
};

const provider = (usable) => ({
  id: 'or', name: 'OpenRouter', style: 'completion', endpoint: 'https://openrouter.ai/api/v1', stream: true,
  credential: { kind: 'none', state: 'unset' }, signInSupported: false,
  models: [{ id: 'm1', name: 'M1', contextWindow: 1_000_000, ...(usable === undefined ? {} : { usableContextWindow: usable }) }],
});

const mockProvider = (stored) => mockApi({
  'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
  'GET /api/providers': { data: [stored] },
  'PUT /api/providers/': (call) => [200, { id: 'or', name: 'OpenRouter', added: [], removed: [], ...call.body }],
});

let host;
beforeEach(() => {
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

async function openEditor(stored) {
  state.route = { view: 'settings', section: 'providers', arg: 'or' };
  state.providers = { status: 'ready', items: [stored], error: null };
  mockProvider(stored);
  mount();
  await until(() => modelButton(), 'the model row was not there');
  modelButton().click();
  await until(() => usableInput(), 'the usable-window input was not there');
}

const savedModel = () => calls.find((call) => call.method === 'PUT')?.body.models[0];

const shown = (el) => el.getAttribute('value') ?? '';

test('the usable window is its own field beside the maximum', async () => {
  await openEditor(provider(250_000));
  assert.equal(shown(contextInput()), '1000000', 'the maximum still shows its own value');
  assert.equal(shown(usableInput()), '250000', 'the stored usable window is shown');
  assert.match(usableInput().parentNode.textContent, /Leave empty to use the maximum/,
    'the field says what empty means');
});

test('a typed usable window is saved as an integer', async () => {
  await openEditor(provider(undefined));
  edit(usableInput(), '250000');
  await sleep(20);
  button('Save').click();
  await until(() => savedModel(), 'the provider was not saved');
  const model = savedModel();
  assert.equal(model.usableContextWindow, 250_000);
  assert.equal(Number.isInteger(model.usableContextWindow), true, 'a window is an integer, not a string');
  assert.equal(model.contextWindow, 1_000_000, 'the maximum is untouched');
});

test('clearing the field omits it from the provider document', async () => {
  await openEditor(provider(250_000));
  edit(usableInput(), '');
  await sleep(20);
  button('Save').click();
  await until(() => savedModel(), 'the provider was not saved');
  assert.equal(Object.hasOwn(savedModel(), 'usableContextWindow'), false, 'empty is unset, never 0');
});
