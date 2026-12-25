// A provider dialog can sit open while a room runs: each store tick from the
// running room re-renders it, and Preact writes a controlled input's value
// back on every render. A model field therefore keeps its draft in its own
// state while the owner types; the parsed value reaches the model when the
// field is left. The DOM shim has no .value property until a test assigns
// one — assigning it here is what a browser input carries, so Preact's
// re-render writes the property (not just the attribute), as in the app.
import { mockApi, sleep, sockets } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state, emit } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { SettingsView } from '../components/settings.js';

before(() => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  mockApi({ 'GET /api/providers': () => ({ data: state.providers.items }) });
  chat.start();
  sockets[0]?.open();
});

const until = async (ok, message, ms = 4000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const prov = (models) => ({
  id: 'or', name: 'OpenRouter', style: 'completion', endpoint: 'https://openrouter.ai/api/v1',
  stream: true, credential: { kind: 'api_key', state: 'set' }, signInSupported: false, models,
});
const model = (id, name, extra = {}) => ({ id, name, ...extra });

beforeEach(() => {
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.projects = { items: [], status: 'ready', error: null };
  state.toasts = [];
  state.providers = { items: [], status: 'ready', error: null };
  state.usage = [];
  state.prefs = {};
  chat.navigate('#/settings/providers');
});

const dialog = () => [...doc.querySelectorAll('dialog')].find((d) => d.open);
// The Provider section also has a Display name field, so model fields are
// looked up inside the Models section.
const fieldInput = (name) => [...(dialog()?.querySelector('[data-section="models"]')?.querySelectorAll('label') || [])]
  .find((l) => l.textContent.trim().startsWith(name))?.querySelector('input');
const type = async (el, value) => {
  el.value = value;
  el.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(10);
};
// Leaving the field is the native change event in Preact (a blur).
const leave = async (el) => {
  el.dispatchEvent(new Ev('change', { bubbles: true }));
  await sleep(20);
};

const mountOpenRow = async (provider) => {
  state.providers = { items: [provider], status: 'ready', error: null };
  chat.navigate('#/settings/providers/' + provider.id);
  await until(() => state.route?.view === 'settings' && state.route?.arg === provider.id, 'the route did not apply');
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => dialog()?.querySelector('[data-model-toggle]'), 'the provider dialog did not open');
  dialog().querySelector('[data-model-toggle]').click();
  await until(() => fieldInput('Temperature'), 'the model row did not expand');
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

test('typing Temperature survives store ticks and saves the parsed decimal', async () => {
  const provider = prov([model('gpt-x', 'GPT X', { temperature: 0.3 })]);
  const host = await mountOpenRow(provider);
  try {
    const temp = fieldInput('Temperature');
    assert.equal(temp.getAttribute('value'), '0.3');
    // An in-progress "0." is valid text to keep on screen; the parsed number
    // is only committed when the field is left.
    await type(temp, '0.');
    emit(); // a store tick from a running room
    await sleep(20);
    assert.equal(temp.value, '0.', 'the store tick wiped the temperature draft');
    await type(temp, '0.45');
    emit();
    await sleep(20);
    assert.equal(temp.value, '0.45', 'the store tick reset temperature to the saved value');
    await leave(temp);

    const put = [];
    mockApi({
      'GET /api/providers': () => ({ data: state.providers.items }),
      'GET /api/usage': { readings: [] },
      'PUT /api/providers/or': (call) => {
        put.push(call.body);
        return [200, { ...provider, ...call.body, added: [], removed: [] }];
      },
    });
    [...dialog().querySelectorAll('button')].find((b) => b.textContent.trim() === 'Save').click();
    await until(() => put.length === 1, 'the provider was not saved');
    assert.equal(put[0].models[0].temperature, 0.45);
    await sleep(30);
  } finally { unmount(host); }
});

test('Display name and integer fields keep their draft across ticks and commit on leave', async () => {
  const provider = prov([model('gpt-x', 'GPT X', { contextWindow: 128000 })]);
  const host = await mountOpenRow(provider);
  try {
    const name = fieldInput('Display name');
    const ctx = fieldInput('Context window');
    await type(name, 'Renamed ');
    await type(ctx, '200000');
    emit();
    await sleep(20);
    assert.equal(name.value, 'Renamed ', 'the store tick wiped the Display name draft');
    assert.equal(ctx.value, '200000', 'the store tick wiped the Context window draft');
    await leave(name);
    await leave(ctx);
    assert.equal(name.value, 'Renamed', 'Display name did not trim on leave');
    assert.ok(dialog().textContent.includes('Renamed'), 'the row title did not take the new name');

    const put = [];
    mockApi({
      'GET /api/providers': () => ({ data: state.providers.items }),
      'GET /api/usage': { readings: [] },
      'PUT /api/providers/or': (call) => {
        put.push(call.body);
        return [200, { ...provider, ...call.body, added: [], removed: [] }];
      },
    });
    [...dialog().querySelectorAll('button')].find((b) => b.textContent.trim() === 'Save').click();
    await until(() => put.length === 1, 'the provider was not saved');
    assert.equal(put[0].models[0].name, 'Renamed');
    assert.equal(put[0].models[0].contextWindow, 200000);
    await sleep(30);
  } finally { unmount(host); }
});
