// #228 chapter 1: the provider dialog's model list is windowed, its filter
// and derived lists are memoized, and the filter text plus scroll survive
// a same-session reopen of the same provider's dialog. The DOM shim has
// no layout: WindowedList mounts its overscan plus the px-height window
// estimate, and scroll restore is asserted through the kept state —
// ProviderDialog writes the saved scrollTop onto the list root on mount.
import { mockApi, sleep, sockets } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { SettingsView } from '../components/settings.js';
import { providerDialogKept, keepProviderDialog } from '../lib/provider-dialog-state.js';
import { mountedRowCount } from './growth.mjs';

let ws;

before(() => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  // The page refetches the list on mount; answer with whatever the test
  // staged so a reopen still finds its provider.
  mockApi({ 'GET /api/providers': () => ({ data: state.providers.items }) });
  chat.start();
  ws = sockets[0];
  ws?.open();
});

const prov = (id, models, extra = {}) => ({
  id, name: 'Prov ' + id, style: 'completion', endpoint: 'https://x.example/v1',
  stream: true, keyState: 'unset', models, ...extra,
});
const model = (id, name, extra = {}) => ({ id, name, ...extra });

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

const mountDialog = async (provider, routeId = provider.id) => {
  state.providers = { items: [provider], status: 'ready', error: null };
  chat.navigate('#/settings/providers/' + routeId);
  await until(() => state.route?.view === 'settings' && state.route?.arg === routeId, 'the route did not apply');
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => filterInput(), 'the provider dialog did not open');
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

const until = async (ok, message, ms = 4000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
// The confirm-delete dialog is a second <dialog>; the open one is the
// provider editor.
const dialog = () => [...doc.querySelectorAll('dialog')].find((d) => d.open);
// The shim's attribute selector misses props Preact sets directly, so the
// filter box is found by its placeholder attribute in JS.
const filterInput = () => dialog() && [...dialog().querySelectorAll('input')]
  .find((i) => i.getAttribute('placeholder') === 'Filter models');
const typeInto = async (el, value) => {
  el.value = value;
  el.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(30);
};
const windowedRows = () => [...dialog().querySelectorAll('[data-windowed-row]')];

test('M1 a provider with 5,000 models mounts a bounded window of rows', async () => {
  const big = prov('big', Array.from({ length: 5000 }, (_, i) => model('big-model-' + String(i).padStart(5, '0'), 'Model ' + i)));
  const host = await mountDialog(big);
  try {
    await until(() => windowedRows().length > 0, 'no windowed rows mounted');
    const n = mountedRowCount(dialog());
    // The shim has no layout: the window is the overscan (8) plus the rows
    // the 416px height estimate covers at 36px each — never the catalog.
    assert.ok(n <= 40, `mounted ${n} windowed rows for 5,000 models`);
    assert.ok(n > 0);
  } finally { unmount(host); }
});

test('M2 typing in Display name recomputes neither derived list', async () => {
  const models = [model('alpha-model', 'Alpha'), model('beta-model', 'Beta')];
  let filterCalls = 0;
  const counted = new Proxy(models, {
    get(t, p) {
      if (p === 'filter') return (...a) => { filterCalls++; return t.filter(...a); };
      return t[p];
    },
  });
  const host = await mountDialog(prov('memo', counted));
  try {
    await typeInto(filterInput(), 'model'); // force the shown filter to run once
    await until(() => filterCalls > 0, 'the filter never ran');
    const before = filterCalls;
    const nameInput = [...dialog().querySelectorAll('label')]
      .find((l) => l.textContent.includes('Display name'))?.querySelector('input');
    assert.ok(nameInput, 'the Display name input is missing');
    await typeInto(nameInput, 'Typed name');
    await typeInto(nameInput, 'Typed name 2');
    assert.equal(filterCalls, before, `the filter ran ${filterCalls - before} more times on a Display name change`);
  } finally { unmount(host); }
});

test('M3 the query "00042" matches only the model whose normalized text contains it', async () => {
  const p = prov('m3', [
    model('big-model-00042', 'Forty two'),
    model('big-model-00043', 'Forty three'),
    model('other', 'Other'),
  ]);
  const host = await mountDialog(p);
  try {
    await typeInto(filterInput(), '00042');
    await until(() => windowedRows().length === 1, 'the filtered list did not settle to one row');
    const text = windowedRows()[0].textContent;
    assert.ok(text.includes('big-model-00042'), 'the matching model did not render');
    assert.ok(!text.includes('00043'), 'a non-matching model rendered');
  } finally { unmount(host); }
});

test('M4 a two-word query requires every word in the normalized haystack', async () => {
  const p = prov('m4', [
    model('big-model-00042', 'Has both'),
    model('other-00042', 'No word'),
    model('model-else', 'No digits'),
  ]);
  const host = await mountDialog(p);
  try {
    await typeInto(filterInput(), 'model 00042');
    await until(() => windowedRows().length === 1, 'the two-word filter did not settle to one row');
    assert.ok(windowedRows()[0].textContent.includes('big-model-00042'));
  } finally { unmount(host); }
});

test('M5 reopening the same provider restores the filter text', async () => {
  const host = await mountDialog(prov('keep1', [model('a-model', 'A'), model('b-model', 'B')]));
  try {
    await typeInto(filterInput(), '00042');
    assert.equal(providerDialogKept('keep1').query, '00042', 'the query was not kept on change');
    chat.navigate('#/settings/providers'); // close
    await sleep(30);
    chat.navigate('#/settings/providers/keep1'); // reopen the same provider
    // The shim reflects the controlled value as an attribute, not the
    // .value property a real input would carry.
    await until(() => filterInput()?.getAttribute('value') === '00042', 'the kept query did not restore', 4000);
  } finally { unmount(host); }
});

test('M6 the scroll position is kept on close and restored on reopen', async () => {
  const many = prov('keep2', Array.from({ length: 200 }, (_, i) => model('m' + i, 'Model ' + i)));
  const host = await mountDialog(many);
  try {
    const list = dialog().querySelector('.windowed-list');
    assert.ok(list, 'the windowed list did not render');
    list.scrollTop = 321;
    list.dispatchEvent(new Ev('scroll'));
    await sleep(30);
    chat.navigate('#/settings/providers'); // close — the kept record flushes
    await sleep(30);
    assert.equal(providerDialogKept('keep2').scrollTop, 321, 'the scroll position was not kept');
    chat.navigate('#/settings/providers/keep2'); // reopen
    await until(() => dialog()?.querySelector('.windowed-list'), 'the list did not remount', 4000);
    await sleep(30);
    const restored = dialog().querySelector('.windowed-list');
    assert.equal(restored.scrollTop, 321, 'the kept scrollTop was not applied to the remounted list');
  } finally { unmount(host); }
});

test('M7 kept state defaults empty and the map is bounded at 50 providers', () => {
  assert.deepEqual(providerDialogKept('never-seen'), { query: '', scrollTop: 0 });
  for (let i = 0; i < 51; i++) keepProviderDialog('m7-p' + i, { query: 'q' + i });
  assert.deepEqual(providerDialogKept('m7-p0'), { query: '', scrollTop: 0 }, 'the oldest entry was not evicted');
  assert.equal(providerDialogKept('m7-p50').query, 'q50', 'the newest entry is missing');
});

test('M9 a kept scrollTop is applied to the list on mount', async () => {
  keepProviderDialog('m9', { scrollTop: 240 });
  const host = await mountDialog(prov('m9', Array.from({ length: 200 }, (_, i) => model('m' + i, 'Model ' + i))));
  try {
    await until(() => dialog()?.querySelector('.windowed-list'), 'the list did not render', 4000);
    await sleep(30);
    const list = dialog().querySelector('.windowed-list');
    assert.equal(list.scrollTop, 240, 'the kept scrollTop was not applied on mount');
  } finally { unmount(host); }
});

test('M8 the empty states keep their copy', async () => {
  const host = await mountDialog(prov('m8', [model('a-model', 'A'), model('b-model', 'B')]));
  try {
    await typeInto(filterInput(), 'zzz-nothing');
    await until(() => dialog().textContent.includes('No model matches.'), 'the no-match copy did not render');
    const freeToggle = [...dialog().querySelectorAll('button')].find((b) => b.textContent.includes('Free models only'));
    assert.ok(freeToggle, 'the Free models only toggle is missing');
    freeToggle.click();
    await sleep(30);
    await until(() => dialog().textContent.includes('This provider declares no free models.'), 'the no-free-models copy did not render');
  } finally { unmount(host); }
});
