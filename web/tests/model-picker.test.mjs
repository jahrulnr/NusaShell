// The model picker's flat list: sections, collapsed groups, provider chips,
// the windowed mount, the memo seam, keyboard picks, and pins — all over the
// growth fixtures, with the DOM shim's zero layout (the window mounts its
// overscan plus one row).
import { mockApi, sleep, sockets } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { emit, state } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { ModelPicker, pickerRankStats } from '../components/pickers.js';
import { fixtureRows, mountedRowCount } from './growth.mjs';

let ws;

before(() => {
  mockApi({
    'GET /api/providers': { data: [] },
    'GET /api/agents': { data: [] },
    'GET /api/context': { estimate: 0, total: 0 },
    'GET /api/approval-rules': { data: [] },
    'PATCH /api/conversations/c_mp': (call) => ({ id: 'c_mp', title: 'Room', workspace: '', ...call.body }),
    'GET /api/conversations/c_mp': { id: 'c_mp', title: 'Room', workspace: '', runtime: 'harness', providerId: 'or', modelId: '' },
    'GET /api/conversations/c_mp/messages': { messages: [], effectiveStart: 0, total: 0 },
    'GET /api/conversations/c_mp/agent-options': { data: [], status: 'empty' },
  });
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.agentModels = {};
  state.agents = { items: [], status: 'ready', error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.fusions = { items: [], status: 'ready', error: null };
  state.prefs = {};
  state.route = { view: 'home', id: '' };
  ws.sent.length = 0;
  chat.navigate('#/');
});

const provider = (id, name, models) => ({ id, name, models });
const model = (id, name, extra = {}) => ({ id, name, ...extra });
const providers = (...items) => ({ items, status: 'ready', error: null });

const room = (sel = {}, info = {}) => ({
  id: 'c_mp',
  sel: { runtime: 'harness', providerId: 'or', modelId: '', effort: 'default', upstream: '', workspace: '', ...sel },
  info: { runtime: 'harness', providerId: 'or', modelId: '', ...info },
  catalog: { status: 'idle', items: [], error: null }, catalogAt: 0,
  agentOptions: { status: 'idle', list: [], error: null, at: 0, key: '', failures: 0, toastId: null },
});

const mountPicker = async (r = room()) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ModelPicker} room=${r} />`, host);
  host.querySelector('button[aria-haspopup="dialog"]').click();
  await sleep(40);
  const dialog = doc.querySelector('[role="dialog"]');
  assert.ok(dialog, 'the picker panel opened');
  return { host, dialog, r };
};

const closePicker = ({ host }) => {
  render(null, host);
  host.remove();
};

const rows = (dialog) => [...dialog.querySelectorAll('[data-model-row]')];
const section = (dialog, sec) => dialog.querySelector(`[data-picker-section="${sec}"]`);
const buttonByText = (root, text) => [...root.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
// The shim's selector split is whitespace-naive, so quoted attr values with
// spaces never match; find aria-labelled buttons by attribute instead.
const byAria = (root, label) => [...root.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === label);
const typeQuery = async (dialog, value) => {
  const input = dialog.querySelector('input');
  input.value = value;
  input.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(30);
};
const key = async (el, k) => {
  el.dispatchEvent(Object.assign(new Ev('keydown', { bubbles: true }), { key: k }));
  await sleep(20);
};
const scrollListToEnd = async (dialog) => {
  const list = dialog.querySelector('.windowed-list');
  list.scrollTop = 1e7;
  list.dispatchEvent(new Ev('scroll'));
  await sleep(40);
};

// setPrefState writes prefs the way setPref does, minus the localStorage.
const setPrefState = (prefs) => { state.prefs = { ...state.prefs, ...prefs }; emit(); };

test('M1 empty search: Current, Recent, Pinned heads in order, only when non-empty; unknown ids do not render', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [model('alpha', 'Alpha'), model('beta', 'Beta'), model('gamma', 'Gamma')]));
  state.prefs = { 'models.recent': ['ghost-id', 'beta'], 'models.pinned': ['gamma'] };
  emit();
  const { host, dialog } = await mountPicker(room({ providerId: 'or', modelId: 'alpha' }, { providerId: 'or', modelId: 'alpha' }));
  try {
    const text = dialog.textContent;
    const cur = section(dialog, 'cur');
    const rec = section(dialog, 'recent');
    const pin = section(dialog, 'pinned');
    assert.ok(cur && rec && pin, 'all three section heads rendered');
    assert.ok(text.indexOf('Current') < text.indexOf('Recent') && text.indexOf('Recent') < text.indexOf('Pinned'),
      'the section heads are out of order');
    assert.equal(text.includes('ghost-id'), false, 'a recent id outside the catalog rendered');
    assert.ok(rows(dialog).some((r) => r.textContent.includes('Beta')), 'the catalog recent rendered');

    setPrefState({ 'models.pinned': ['ghost-pin'] });
    await sleep(30);
    const live = doc.querySelector('[role="dialog"]');
    assert.equal(section(live, 'pinned'), null, 'an all-unknown Pinned section still rendered');
    assert.equal(live.textContent.includes('ghost-pin'), false);
  } finally {
    closePicker({ host });
  }
});

test('M2 a 2,407-model group shows 5 rows and Show all 2407; expanding shows the rest in place', async () => {
  state.providers = providers(provider('big', 'BigProvider', fixtureRows(2407, (i) => model('m' + i, 'Model ' + i))));
  const { host, dialog } = await mountPicker(room({ providerId: 'big', modelId: '' }, { providerId: 'big', modelId: '' }));
  try {
    assert.equal(rows(dialog).length, 5, `collapsed group mounted ${rows(dialog).length} rows, not 5`);
    const more = buttonByText(dialog, 'Show all 2407');
    assert.ok(more, 'the Show all button is missing');
    more.click();
    await sleep(30);
    await scrollListToEnd(dialog);
    const live = doc.querySelector('[role="dialog"]');
    assert.ok(buttonByText(live, 'Show fewer'), 'the expanded group did not offer Show fewer');
    assert.ok(rows(live).length <= 12, `expanded window mounted ${rows(live).length} rows`);
    assert.ok(mountedRowCount(live) <= 40, `mounted ${mountedRowCount(live)} windowed rows`);
    assert.ok(rows(live).some((r) => r.textContent.includes('Model 2406')), 'the last model never mounted at the end');
  } finally {
    closePicker({ host });
  }
});

test('M3 query "opus 5.5": the rank-0 row claude-opus-5-5 is first, provider named on the row', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [
    model('claude-opus-5-5', 'Opus 5.5'),
    model('claude-opus-5-5-turbo', 'Claude Opus 5.5 Turbo'),
    model('claude-sonnet-5-5', 'Claude Sonnet 5.5'),
  ]));
  const { host, dialog } = await mountPicker();
  try {
    await typeQuery(dialog, 'opus 5.5');
    const live = doc.querySelector('[role="dialog"]');
    const mounted = rows(live);
    assert.ok(mounted.length >= 2, `expected the two opus rows, got ${mounted.length}`);
    assert.ok(mounted[0].textContent.includes('Opus 5.5'), `first row is ${mounted[0].textContent}`);
    assert.equal(mounted[0].textContent.includes('Sonnet'), false);
    assert.ok(mounted[0].textContent.includes('OpenRouter'), 'the provider name is not on the row');
    assert.ok(mounted[1].textContent.includes('Turbo'), 'the contains-tier row did not follow');
    assert.equal(live.textContent.includes('Sonnet'), false, 'a non-matching row rendered');
  } finally {
    closePicker({ host });
  }
});

test('M4 a 3,418-model catalog mounts a bounded window at the top and at the end', async () => {
  state.providers = providers(provider('big', 'BigProvider', fixtureRows(3418, (i) => model('m' + i, 'Model ' + i))));
  const { host, dialog } = await mountPicker(room({ providerId: 'big', modelId: '' }, { providerId: 'big', modelId: '' }));
  try {
    assert.ok(mountedRowCount(dialog) <= 40, `mounted ${mountedRowCount(dialog)} rows at the top`);
    const more = buttonByText(dialog, 'Show all 3418');
    assert.ok(more, 'the Show all button is missing');
    more.click();
    await sleep(30);
    await scrollListToEnd(doc.querySelector('[role="dialog"]'));
    const live = doc.querySelector('[role="dialog"]');
    assert.ok(mountedRowCount(live) <= 40, `mounted ${mountedRowCount(live)} rows at the end`);
    assert.ok(rows(live).some((r) => r.textContent.includes('Model 3417')), 'the last model never mounted at the end');
  } finally {
    closePicker({ host });
  }
});

test('M5 an unrelated store tick leaves pickerRankStats.calls alone; a query adds exactly one', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [model('alpha', 'Alpha'), model('beta', 'Beta')]));
  const { host, dialog } = await mountPicker();
  try {
    const before = pickerRankStats.calls;
    state.conn = 'open';
    emit();
    await sleep(40);
    assert.equal(pickerRankStats.calls, before, 'a store tick rebuilt the flat list');
    await typeQuery(dialog, 'alp');
    assert.equal(pickerRankStats.calls, before + 1, 'one query change did not build exactly one list');
  } finally {
    closePicker({ host });
  }
});

test('M6 ArrowDown highlights and Enter picks the row, emitting the same id; the input keeps focus', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [model('alpha', 'Alpha'), model('beta-9', 'Beta')]));
  const { host, dialog, r } = await mountPicker();
  try {
    const input = dialog.querySelector('input');
    input.focus();
    await key(input, 'ArrowDown');
    await key(input, 'Enter');
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'alpha', 'Enter did not pick the highlighted row');
    assert.equal(doc.activeElement, input, 'the search input lost focus');
    await key(input, 'ArrowDown');
    await key(input, 'Enter');
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'beta-9', 'the second highlight did not pick Beta');
    assert.equal(doc.activeElement, input);
  } finally {
    closePicker({ host });
  }
});

test('M7 empty search: ArrowRight moves the scope chip; with text it does not', async () => {
  state.providers = providers(
    provider('or', 'OpenRouter', [model('alpha', 'Alpha')]),
    provider('gw', 'Gateway', [model('gamma', 'Gamma')]),
  );
  const { host, dialog } = await mountPicker();
  try {
    const input = dialog.querySelector('input');
    const chip = (name) => [...dialog.querySelectorAll('button')].find((b) => b.textContent.trim() === name);
    assert.ok(chip('All') && chip('OpenRouter') && chip('Gateway'), 'the chip row is missing a chip');
    input.focus();
    await key(input, 'ArrowRight');
    await sleep(20);
    assert.equal(chip('OpenRouter').getAttribute('aria-pressed'), 'true', 'ArrowRight did not scope to the first provider');
    assert.equal(dialog.textContent.includes('Gamma'), false, 'the scoped-out provider still rendered');
    await typeQuery(dialog, 'a');
    await key(input, 'ArrowRight');
    await sleep(20);
    const live = doc.querySelector('[role="dialog"]');
    const liveChip = (name) => [...live.querySelectorAll('button')].find((b) => b.textContent.trim() === name);
    assert.equal(liveChip('OpenRouter').getAttribute('aria-pressed'), 'true', 'ArrowRight with text moved the scope');
    assert.equal(liveChip('Gateway').getAttribute('aria-pressed'), 'false');
  } finally {
    closePicker({ host });
  }
});

test('M8 the pin button toggles the pin, adds the model to Pinned, and never picks the row', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [model('alpha', 'Alpha'), model('beta', 'Beta')]));
  const { host, dialog, r } = await mountPicker();
  try {
    const pin = byAria(dialog, 'Pin Alpha');
    assert.ok(pin, 'the pin button is missing');
    pin.click();
    await sleep(30);
    assert.deepEqual(state.prefs['models.pinned'], ['alpha'], 'one pin click did not pin once');
    const live = doc.querySelector('[role="dialog"]');
    assert.ok(section(live, 'pinned'), 'the Pinned section did not appear');
    assert.ok(byAria(live, 'Unpin Alpha'), 'the pin did not flip to Unpin');
    assert.equal(chat.selection(r).modelId, '', 'the pin click picked the row');
    byAria(live, 'Unpin Alpha').click();
    await sleep(30);
    assert.deepEqual(state.prefs['models.pinned'], [], 'the second click did not unpin');
    assert.equal(doc.querySelector('[role="dialog"]').textContent.includes('Pinned'), false, 'Pinned stayed after unpinning');
  } finally {
    closePicker({ host });
  }
});

test('M9 the no-providers state keeps its copy and shows no list', async () => {
  const { host, dialog } = await mountPicker();
  try {
    assert.ok(dialog.textContent.includes('Nothing to chat with yet.'), 'the empty state copy changed');
    assert.ok(dialog.textContent.includes('Set one up'), 'the setup link is missing');
    assert.equal(rows(dialog).length, 0, 'model rows rendered with no providers');
  } finally {
    closePicker({ host });
  }
});

test('M10 a query with no matches shows the no-results line with the query echoed', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [model('alpha', 'Alpha')]));
  const { host, dialog } = await mountPicker();
  try {
    await typeQuery(dialog, 'opus zzz');
    const live = doc.querySelector('[role="dialog"]');
    assert.ok(live.textContent.includes('No models match “opus zzz”.'), `the no-results line is wrong: ${live.textContent.slice(0, 200)}`);
    assert.equal(rows(live).length, 0, 'rows rendered for a query nothing matches');
  } finally {
    closePicker({ host });
  }
});

test('M11 a pick emits the catalog row id, the same id the picker sent before the rewrite', async () => {
  // The pre-rewrite row emitted m.id — the grouped short id — through the
  // same choose() patch; automation.test.mjs and binding.test.mjs still
  // assert that emission end to end ('swe-2-high', 'm-new'). This case pins
  // the id-vs-name distinction the rewrite must not blur.
  state.providers = providers(provider('or', 'OpenRouter', [model('beta-9', 'Beta')]));
  const { host, dialog, r } = await mountPicker();
  try {
    const row = rows(dialog).find((el) => el.textContent.includes('Beta'));
    assert.ok(row, 'the Beta row did not render');
    row.click();
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'beta-9', 'the pick emitted the name or a composite, not the row id');
  } finally {
    closePicker({ host });
  }
});

test('M12 the list root keeps its bounded height through the grid wrapper and clips its rows', async () => {
  // 192d: height="100%" only bounds the box when the parent offers a
  // definite area. The body wrapper is a grid with one minmax(0,1fr) row
  // inside the flex-1 min-h-0 band, so the percentage resolves and the
  // root's overflow-y-auto clips rows to it. The shim has no layout
  // engine — getBoundingClientRect is all zeros — so the rect check that
  // no mounted row paints outside the box is browser-verified; here the
  // test pins the mechanism itself.
  state.providers = providers(provider('big', 'BigProvider', fixtureRows(500, (i) => model('m' + i, 'Model ' + i))));
  const { host, dialog } = await mountPicker(room({ providerId: 'big', modelId: '' }, { providerId: 'big', modelId: '' }));
  try {
    const list = dialog.querySelector('.windowed-list');
    assert.ok(list, 'the windowed list did not render');
    assert.equal(list.getAttribute('data-scroll'), 'list');
    assert.equal(list.style.height, '100%', 'the list root lost its bounded height style');
    assert.ok(list.classList.contains('overflow-y-auto'), 'the list root lost its clipping');
    const wrap = list.parentElement;
    for (const c of ['flex-1', 'min-h-0', 'grid', 'grid-rows-1']) {
      assert.ok(wrap && wrap.classList.contains(c), `the body wrapper lost ${c}`);
    }
    const mounted = [...list.querySelectorAll('[data-windowed-row]')];
    assert.ok(mounted.length > 0, 'no rows mounted');
    for (const row of mounted) {
      assert.ok(list.contains(row), 'a mounted row escaped the scroll root');
    }
  } finally {
    closePicker({ host });
  }
});

test('W6 an effort pick on a variant group stores the concrete member id and effort default', async () => {
  // #193: the Opus variants are one picker row; choosing "low" in the
  // Reasoning effort select must store the cursor member's concrete id —
  // the id the turn already sends — not a group or effort suffix.
  state.providers = providers(provider('omni', 'OmniRoute', [
    model('cu/claude-opus-5-5-high', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high' } }),
    model('cu/claude-opus-5-5-high-fast', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high', fast: true } }),
    model('cursor/claude-opus-5-5-low', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cursor', effort: 'low' } }),
  ]));
  const { host, dialog, r } = await mountPicker(room({ providerId: 'omni', modelId: '' }, { providerId: 'omni', modelId: '' }));
  try {
    const opusRows = rows(dialog).filter((el) => el.textContent.includes('Opus'));
    assert.equal(opusRows.length, 1, `the three variants rendered ${opusRows.length} rows`);
    opusRows[0].click();
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'cu/claude-opus-5-5-high', 'the row pick did not store the default member id');

    const live = doc.querySelector('[role="dialog"]');
    // The shim's attribute selectors split on whitespace, so an
    // aria-label value with a space never matches — find it by hand.
    const effort = [...live.querySelectorAll('select')]
      .find((el) => el.getAttribute('aria-label') === 'Reasoning effort');
    assert.ok(effort && effort._slim, 'the Reasoning effort select did not mount');
    effort._slim.events.afterChange([{ value: 'low' }]);
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'cursor/claude-opus-5-5-low', 'the effort pick did not store the low member id');
    assert.equal(chat.selection(r).effort, 'default', 'the effort pick left a non-default effort stored');
  } finally {
    closePicker({ host });
  }
});
