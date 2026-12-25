// The provider dialog's save must not echo read-only model fields back:
// modelDTO projects listed/free/variant/away and pricing.requestUsd, but
// the strict write schema refuses them, so a provider holding such a
// model failed every save with "body must be a single JSON document
// matching the schema". stripModel drops them; this pins the write body
// and the thinking-summary hint's style gate.
import { mockApi, sleep, sockets, calls } from './env.mjs';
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

const prov = (id, models, extra = {}) => ({
  id, name: 'Prov ' + id, style: 'completion', endpoint: 'https://x.example/v1',
  stream: true, credential: { kind: 'none', state: 'unset' }, signInSupported: false, models, ...extra,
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

test('save strips every read-only model field the strict write schema refuses', async () => {
  mockApi({
    'GET /api/providers': () => ({ data: state.providers.items }),
    'PUT /api/providers/ro1': { id: 'ro1', name: 'Prov ro1', added: [], removed: [] },
  });
  const p = prov('ro1', [model('gpt-x', {
    style: 'responses',
    listed: true,
    free: false,
    variant: { route: 'cu' },
    away: 'cloud_provider',
    addedBy: 'api',
    promptCacheTtl: '5m',
    reasoningSummary: 'detailed',
    pricing: {
      inputPerMillionUsd: 1, outputPerMillionUsd: 2,
      cacheReadPerMillionUsd: 0.5, cacheWritePerMillionUsd: 0.25,
      otherCharges: true, requestUsd: 0.01,
    },
  })], { style: 'responses' });
  const host = await mountDialog(p);
  try {
    const saveBtn = () => [...dialog().querySelectorAll('button')].find((b) => b.textContent.trim() === 'Save');
    assert.ok(saveBtn(), 'the save button is missing');
    saveBtn().click();
    await until(() => !dialog(), 'the dialog did not close after a successful save', 4000);
    const put = calls.find((c) => c.method === 'PUT' && c.url.includes('/api/providers/ro1'));
    assert.ok(put, 'the provider was not saved');
    const sent = put.body.models[0];
    for (const k of ['listed', 'free', 'variant', 'away']) {
      assert.ok(!(k in sent), `read-only field ${k} echoed in the save body`);
    }
    assert.ok(sent.pricing, 'the pricing card was dropped');
    assert.ok(!('requestUsd' in sent.pricing), 'requestUsd echoed inside pricing');
    assert.equal(sent.reasoningSummary, 'detailed');
    assert.equal(sent.promptCacheTtl, '5m');
  } finally { unmount(host); }
});

test('the Thinking summary control follows the effective wire style', async () => {
  for (const [style, wantSummary, wantHint] of [
    ['completion', true, true],
    ['responses', true, false],
    ['messages', false, false],
  ]) {
    const host = await mountDialog(prov('ts-' + style, [model('m1', { name: 'M1' })], { style }));
    try {
      const toggle = dialog().querySelector('[data-model-toggle]');
      assert.ok(toggle, style + ': the model row did not render');
      toggle.click();
      await sleep(30);
      // The shim's selector parser cannot take a space inside a quoted
      // attribute value, so the labelled select is found by its aria-label.
      const summary = [...dialog().querySelectorAll('select')]
        .some((s) => s.getAttribute('aria-label') === 'Thinking summary');
      const hint = dialog().textContent.includes('Sent to OpenRouter only.');
      assert.equal(summary, wantSummary, style + ': Thinking summary control');
      assert.equal(hint, wantHint, style + ': OpenRouter hint');
    } finally { unmount(host); }
    chat.navigate('#/settings/providers');
    await sleep(30);
  }
});
