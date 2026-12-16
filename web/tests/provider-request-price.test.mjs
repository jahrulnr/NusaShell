// #287: the provider dialog's model row shows the per-request price only
// when the server sends pricing.requestUsd, formatted like the other USD
// figures ($0.05, $0.10 — trailing zeros trimmed to two decimals).
import { mockApi, sleep, sockets } from './env.mjs';
import { installDOM, doc } from './dom.mjs';

installDOM();
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { SettingsView } from '../components/settings.js';

let ws;

before(() => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  mockApi({ 'GET /api/providers': () => ({ data: state.providers.items }) });
  chat.start();
  ws = sockets[0];
  ws?.open();
});

const prov = (id, models) => ({
  id, name: 'Prov ' + id, style: 'completion', endpoint: 'https://x.example/v1',
  stream: true, credential: { kind: 'none', state: 'unset' }, signInSupported: false, models,
});
const model = (id, extra = {}) => ({ id, ...extra });

beforeEach(() => {
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.projects = { items: [], status: 'ready', error: null };
  state.toasts = [];
  state.providers = { items: [], status: 'ready', error: null };
  state.prefs = {};
  chat.navigate('#/settings/providers');
});

const until = async (ok, message, ms = 4000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const dialog = () => [...doc.querySelectorAll('dialog')].find((d) => d.open);
const rowText = (id) => {
  const row = [...dialog().querySelectorAll('[data-windowed-row]')]
    .find((r) => r.textContent.includes(id));
  return row ? row.textContent : '';
};

const mountDialog = async (provider) => {
  state.providers = { items: [provider], status: 'ready', error: null };
  chat.navigate('#/settings/providers/' + provider.id);
  await until(() => state.route?.view === 'settings' && state.route?.arg === provider.id, 'the route did not apply');
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => dialog() && dialog().querySelector('[data-windowed-row]'), 'the provider dialog did not open');
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

test('a model with pricing.requestUsd shows "$X per request" on its row', async () => {
  const p = prov('priced', [
    model('fake-music', { modelType: 'music', pricing: { inputPerMillionUsd: 0, outputPerMillionUsd: 0, cacheReadPerMillionUsd: 0, cacheWritePerMillionUsd: 0, otherCharges: true, requestUsd: 0.05 } }),
    model('cheap-music', { modelType: 'music', pricing: { inputPerMillionUsd: 0, outputPerMillionUsd: 0, cacheReadPerMillionUsd: 0, cacheWritePerMillionUsd: 0, otherCharges: true, requestUsd: 0.1 } }),
    model('plain-chat', { pricing: { inputPerMillionUsd: 1, outputPerMillionUsd: 2, cacheReadPerMillionUsd: 0, cacheWritePerMillionUsd: 0 } }),
    model('no-price'),
  ]);
  const host = await mountDialog(p);
  try {
    assert.ok(rowText('fake-music').includes('$0.05 per request'), 'the 0.05 price line is missing');
    assert.ok(rowText('cheap-music').includes('$0.10 per request'), 'the 0.1 price line lost a decimal');
    assert.ok(!rowText('plain-chat').includes('per request'), 'a token-priced model shows a per-request line');
    assert.ok(!rowText('no-price').includes('per request'), 'an unpriced model shows a per-request line');
  } finally { unmount(host); }
});
