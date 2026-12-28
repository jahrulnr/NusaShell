// #228 chapter 1: the provider dialog's model list is windowed, its filter
// and derived lists are memoized, and the filter text plus scroll survive
// a same-session reopen of the same provider's dialog. #241 splits the
// dialog into Provider and Models sections: the list fills the dialog's
// remaining height as the only scroll owner, both sections stay mounted,
// and an existing provider opens on Models while a new one opens on
// Provider. The DOM shim has
// no layout: WindowedList mounts its overscan plus the px-height window
// estimate, and scroll restore is asserted through the kept state —
// ProviderDialog writes the saved scrollTop onto the list root on mount.
import { mockApi, sleep, sockets, calls } from './env.mjs';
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
  stream: true, credential: { kind: 'none', state: 'unset' }, signInSupported: false, models, ...extra,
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

const mountDialog = async (provider, routeId = provider.id, waitFor = filterInput) => {
  state.providers = { items: [provider], status: 'ready', error: null };
  chat.navigate('#/settings/providers/' + routeId);
  await until(() => state.route?.view === 'settings' && state.route?.arg === routeId, 'the route did not apply');
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => waitFor(), 'the provider dialog did not open');
  return host;
};
// A provider with no models renders no filter box, so callers that need
// one pass their own wait — the section buttons mark the open dialog.
const mountNewDialog = async () => {
  state.providers = { items: [], status: 'ready', error: null };
  chat.navigate('#/settings/providers/new');
  await until(() => state.route?.view === 'settings' && state.route?.arg === 'new', 'the route did not apply');
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => sectionButton('Provider'), 'the provider dialog did not open');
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
const sectionButton = (name) => dialog() && [...dialog().querySelectorAll('button')].find((b) => b.textContent.trim() === name);
const sectionEl = (name) => dialog()?.querySelector(`[data-section="${name}"]`);
const displayNameInput = () => [...dialog().querySelectorAll('label')].find((l) => l.textContent.includes('Display name'))?.querySelector('input');

test('M1 a provider with 5,000 models mounts a bounded window of rows', async () => {
  const big = prov('big', Array.from({ length: 5000 }, (_, i) => model('big-model-' + String(i).padStart(5, '0'), 'Model ' + i)));
  const host = await mountDialog(big);
  try {
    await until(() => windowedRows().length > 0, 'no windowed rows mounted');
    const n = mountedRowCount(dialog());
    // The shim has no layout: the window is the overscan around the
    // scroll position — never the catalog.
    assert.ok(n <= 40, `mounted ${n} windowed rows for 5,000 models`);
    assert.ok(n > 0);
    // #241: the list fills the dialog's remaining height — 100% inside a
    // definite-height grid row — instead of a fixed 416px box sitting in
    // the dialog's own scroll.
    const list = dialog().querySelector('.windowed-list');
    assert.equal(list.style.height, '100%', 'the list lost its bounded height');
    const wrap = list.parentElement;
    for (const c of ['flex-1', 'min-h-[108px]', 'grid', 'grid-rows-1']) {
      assert.ok(wrap.classList.contains(c), `the list wrapper lost ${c}`);
    }
    const panel = dialog().firstElementChild;
    assert.ok(panel.classList.contains('h-[min(85dvh,900px)]'), 'the dialog does not take the available viewport height');
    assert.ok(panel.classList.contains('max-h-[min(85dvh,900px)]'), 'the dialog lost its maximum');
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
    await until(() => dialog().textContent.includes('No free model from this provider.'), 'the no-free-models copy did not render');
  } finally { unmount(host); }
});

test('M8b rows show the three-state price; the badge title says which free', async () => {
  const host = await mountDialog(prov('m8b', [
    model('free-zero', 'Free Zero', { free: true, pricing: { inputPerMillionUsd: 0, outputPerMillionUsd: 0 }, away: 'cloud_provider' }),
    model('free-name', 'Free Name', { free: true, away: 'cloud_provider' }),
    model('paid-one', 'Paid One', { free: false, pricing: { inputPerMillionUsd: 1, outputPerMillionUsd: 2 }, away: 'cloud_provider' }),
    model('other-one', 'Other One', { free: false, pricing: { otherCharges: true }, away: 'cloud_provider' }),
    model('unknown-a', 'Unknown A', { away: 'cloud_provider' }),
    model('local-one', 'Local One', { free: true, away: '' }),
  ]));
  try {
    const rowOf = (name) => [...dialog().querySelectorAll('[data-windowed-row]')]
      .find((r) => r.textContent.includes(name));
    // The Free badge carries the reason; a free row shows no second label.
    const zeroBadge = [...rowOf('Free Zero').querySelectorAll('span')].find((s) => s.textContent === 'Free');
    assert.equal(zeroBadge?.getAttribute('title'), 'The provider lists a price of $0');
    const nameBadge = [...rowOf('Free Name').querySelectorAll('span')].find((s) => s.textContent === 'Free');
    assert.equal(nameBadge?.getAttribute('title'), 'Free by its name; the provider lists no price');
    const localBadge = [...rowOf('Local One').querySelectorAll('span')].find((s) => s.textContent === 'Free');
    assert.equal(localBadge?.getAttribute('title'), 'Runs on this machine');
    assert.ok(!rowOf('Free Zero').textContent.includes('$0 in'), 'a free row doubled its price label');
    // Every other row shows its verdict at the right; the local model is
    // free by the server's verdict, so it carries the badge, not a label.
    assert.ok(rowOf('Paid One').textContent.includes('$1 in · $2 out'), 'the priced row lost its label');
    assert.ok(rowOf('Other One').textContent.includes('Paid'), 'the other-charges row is not Paid');
    assert.ok(rowOf('Unknown A').textContent.includes('No price listed'), 'the unknown row did not say so');
    assert.ok(!rowOf('Local One').textContent.includes('No price listed'), 'a local model was labelled');

    // The free filter keeps the three free rows — including the local one —
    // and reports what it hid: unknown-a only; paid and other-charges
    // declare a card.
    const freeToggle = [...dialog().querySelectorAll('button')].find((b) => b.textContent.includes('Free models only'));
    freeToggle.click();
    await sleep(30);
    assert.ok(dialog().textContent.includes('1 model without a price is hidden.'), 'the hidden count is missing or wrong');
    assert.ok(!dialog().textContent.includes('2 models without a price'), 'priced models were counted');
  } finally { unmount(host); }
});

test('M8c the free filter empty state is followed by the hidden count', async () => {
  const host = await mountDialog(prov('m8c', [
    model('unknown-a', 'Unknown A', { away: 'cloud_provider' }),
    model('unknown-b', 'Unknown B', { away: 'cloud_provider' }),
    model('local-paid', 'Local Paid', { free: false, pricing: { inputPerMillionUsd: 1, outputPerMillionUsd: 2 }, away: '' }),
  ]));
  try {
    const freeToggle = [...dialog().querySelectorAll('button')].find((b) => b.textContent.includes('Free models only'));
    freeToggle.click();
    await sleep(30);
    await until(() => dialog().textContent.includes('No free model from this provider.'), 'the empty state did not render');
    assert.ok(dialog().textContent.includes('2 models without a price are hidden.'), 'the hidden count is missing or wrong');
  } finally { unmount(host); }
});

// #241: the dialog splits into Provider and Models sections. Both stay
// mounted so switching keeps drafts, the filter, and the list scroll.

test('M10 the sections toggle; an existing provider opens on Models', async () => {
  const host = await mountDialog(prov('sec1', [model('a-model', 'A')]));
  try {
    assert.ok(sectionEl('provider') && sectionEl('models'), 'the two sections did not render');
    assert.ok(!sectionEl('models').classList.contains('hidden'), 'Models should be the open section for an existing provider');
    assert.ok(sectionEl('provider').classList.contains('hidden'), 'Provider should start hidden');
    const modelsBtn = sectionButton('Models');
    const providerBtn = sectionButton('Provider');
    assert.equal(modelsBtn.getAttribute('aria-pressed'), 'true');
    assert.equal(providerBtn.getAttribute('aria-pressed'), 'false');
    assert.equal(providerBtn.getAttribute('type'), 'button');
    assert.equal(modelsBtn.getAttribute('type'), 'button');
    providerBtn.click();
    await sleep(30);
    assert.ok(!sectionEl('provider').classList.contains('hidden'), 'Provider did not activate');
    assert.ok(sectionEl('models').classList.contains('hidden'), 'Models did not hide');
    assert.equal(providerBtn.getAttribute('aria-pressed'), 'true');
    assert.equal(modelsBtn.getAttribute('aria-pressed'), 'false');
    // The hidden section keeps its fields mounted — the filter box is
    // still in the DOM while Models is display:none.
    assert.ok(filterInput(), 'the hidden Models section unmounted');
    modelsBtn.click();
    await sleep(30);
    assert.ok(!sectionEl('models').classList.contains('hidden'), 'Models did not come back');
  } finally { unmount(host); }
});

test('M11 a new provider opens on the Provider section', async () => {
  const host = await mountNewDialog();
  try {
    assert.ok(!sectionEl('provider').classList.contains('hidden'), 'Provider should open for a new provider');
    assert.ok(sectionEl('models').classList.contains('hidden'), 'Models should start hidden');
    assert.equal(sectionButton('Provider').getAttribute('aria-pressed'), 'true');
    assert.equal(sectionButton('Models').getAttribute('aria-pressed'), 'false');
    const idInput = [...sectionEl('provider').querySelectorAll('input')]
      .find((i) => i.getAttribute('placeholder') === 'openrouter');
    assert.ok(idInput, 'the ID field is missing');
  } finally { unmount(host); }
});

test('M12 switching sections preserves the typed field, the filter text, and the list scroll', async () => {
  const many = prov('keep3', Array.from({ length: 200 }, (_, i) => model('m' + i, 'Model ' + i)));
  const host = await mountDialog(many);
  try {
    await typeInto(filterInput(), 'model');
    const list = dialog().querySelector('.windowed-list');
    list.scrollTop = 321;
    list.dispatchEvent(new Ev('scroll'));
    await sleep(30);
    sectionButton('Provider').click();
    await sleep(30);
    const nameInput = displayNameInput();
    assert.ok(nameInput, 'the Display name input is missing');
    await typeInto(nameInput, 'Kept name');
    // The shim has no layout, so hiding the section cannot drop the
    // offset the way a browser does; zero it by hand to stand in for
    // that, then the switch back must restore the kept value. Field text
    // is read off .value: once typeInto assigns it, the shim element
    // takes Preact's property path and the attribute goes stale.
    dialog().querySelector('.windowed-list').scrollTop = 0;
    sectionButton('Models').click();
    await sleep(30);
    assert.equal(providerDialogKept('keep3').query, 'model', 'the filter text did not survive the switch');
    assert.equal(filterInput()?.value, 'model', 'the filter field did not keep its text');
    assert.equal(dialog().querySelector('.windowed-list')?.scrollTop, 321, 'the list scroll did not survive the switch');
    sectionButton('Provider').click();
    await sleep(30);
    assert.equal(displayNameInput()?.value, 'Kept name', 'the typed field did not survive the switch');
  } finally { unmount(host); }
});

test('M13 the filtered-empty copy, the save error, and a successful save stay reachable', async () => {
  mockApi({
    'GET /api/providers': () => ({ data: state.providers.items }),
    'PUT /api/providers/act1': [500, { code: 'boom', detail: 'the save exploded' }],
  });
  const host = await mountDialog(prov('act1', [model('a-model', 'A'), model('b-model', 'B')]));
  try {
    // The filtered-empty copy lives inside the Models section.
    await typeInto(filterInput(), 'zzz-nothing');
    await until(() => sectionEl('models')?.textContent.includes('No model matches.'), 'the no-match copy did not render in the Models section');
    // A refused save reports above the sections, on either one.
    sectionButton('Provider').click();
    await sleep(30);
    const saveBtn = () => [...dialog().querySelectorAll('button')].find((b) => b.textContent.trim() === 'Save');
    assert.ok(saveBtn(), 'the save button is missing');
    saveBtn().click();
    await until(() => dialog().textContent.includes('the save exploded'), 'the error did not render');
    assert.ok(!sectionEl('provider').classList.contains('hidden'));
    sectionButton('Models').click();
    await sleep(30);
    assert.ok(dialog().textContent.includes('the save exploded'), 'the error hid with the Provider section');
    // The same form still saves once the route answers.
    mockApi({
      'GET /api/providers': () => ({ data: state.providers.items }),
      'PUT /api/providers/act1': { id: 'act1', name: 'Prov act1' },
    });
    saveBtn().click();
    await until(() => !dialog(), 'the dialog did not close after a successful save', 4000);
    const put = calls.find((c) => c.method === 'PUT' && c.url.includes('/api/providers/act1'));
    assert.ok(put, 'the provider was not saved');
    assert.equal(put.body.models.length, 2, 'the save dropped the model list');
    assert.equal(put.body.endpoint, 'https://x.example/v1');
  } finally { unmount(host); }
});

test('M14 a provider with no models still reaches its sections, and delete is unchanged', async () => {
  mockApi({
    'GET /api/providers': () => ({ data: state.providers.items }),
    'DELETE /api/providers/empty1': { id: 'empty1' },
  });
  const host = await mountDialog(prov('empty1', []), 'empty1', () => sectionButton('Models'));
  try {
    const modelsSec = sectionEl('models');
    assert.ok(!modelsSec.classList.contains('hidden'), 'Models should open for an existing provider');
    assert.ok(modelsSec.textContent.includes('(0)'), 'the model count did not render');
    assert.ok(!dialog().querySelector('.windowed-list'), 'an empty catalog mounted a list');
    assert.ok([...modelsSec.querySelectorAll('button')].some((b) => b.textContent.includes('Add model')), 'the Add model control is missing');
    // The provider fields are one switch away and back.
    sectionButton('Provider').click();
    await sleep(30);
    assert.ok(displayNameInput(), 'the provider fields did not come back');
    sectionButton('Models').click();
    await sleep(30);
    // Delete still asks, then deletes.
    const delBtn = () => [...dialog().querySelectorAll('button')].find((b) => b.textContent.trim() === 'Delete');
    assert.ok(delBtn(), 'the delete button is missing');
    delBtn().click();
    await until(() => [...doc.querySelectorAll('dialog')].filter((d) => d.open).length === 2, 'the confirm dialog did not open');
    const confirm = [...doc.querySelectorAll('dialog')].find((d) => d.open && d.textContent.includes('Delete provider?'));
    const yes = [...confirm.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Delete');
    yes.click();
    await until(() => calls.some((c) => c.method === 'DELETE' && c.url.includes('/api/providers/empty1')), 'the provider was not deleted');
    await until(() => !dialog(), 'the dialog did not close after delete', 4000);
  } finally { unmount(host); }
});
