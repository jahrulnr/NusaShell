// The model picker's flat list: sections, collapsed groups, provider chips,
// the windowed mount, the memo seam, keyboard picks, and pins — all over the
// growth fixtures, with the DOM shim's zero layout (the window mounts its
// overscan plus one row).
import { calls, mockApi, sleep, sockets } from './env.mjs';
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

// The scope chips are the rounded-full aria-pressed buttons — pin buttons
// carry aria-pressed too, but not the chip shape. Fusion rows carry
// data-fusion-row (model rows keep data-model-row for rows()).
const chips = (dialog) => [...dialog.querySelectorAll('button[aria-pressed].rounded-full')].map((b) => b.textContent.trim());
const chip = (dialog, name) => [...dialog.querySelectorAll('button[aria-pressed].rounded-full')].find((b) => b.textContent.trim() === name);
const fusionRows = (dialog) => [...dialog.querySelectorAll('[data-fusion-row]')];
const fusion = (id, name, lead, sidekick) => ({ id, name, lead, sidekick });
// Section and group heads in document order: the shim's comma selector
// groups arms rather than interleaving them, so the walk collects both
// attributes itself. Values are the data-picker-section / data-picker-kind
// payloads — 'cur'/'recent'/'pinned' and 'provider'/'agent'/'fusion'.
const pickerHeads = (root) => {
  const out = [];
  const walk = (n) => {
    for (const c of n.childNodes || []) {
      if (c.nodeType !== 1) continue;
      const sec = c.getAttribute('data-picker-section');
      const kind = c.getAttribute('data-picker-kind');
      if (sec) out.push(sec); else if (kind) out.push(kind);
      walk(c);
    }
  };
  walk(root);
  return out;
};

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
    // The chips carry a "Recent" label of their own now, so the order is
    // read off the section elements, not the dialog's text.
    const secs = [...dialog.querySelectorAll('[data-picker-section]')].map((el) => el.getAttribute('data-picker-section'));
    assert.deepEqual(secs, ['cur', 'recent', 'pinned'], 'the section heads are out of order');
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
  // #193/#258: the Opus variants are one picker row; choosing "low" in the
  // Reasoning effort select must store the member id for (low, no fast,
  // cu) — the id the turn already sends — not a group or effort suffix.
  state.providers = providers(provider('omni', 'OmniRoute', [
    model('cu/claude-opus-5-5-high', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high' } }),
    model('cu/claude-opus-5-5-low', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'low' } }),
    model('cu/claude-opus-5-5-high-fast', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high', fast: true } }),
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
    assert.equal(chat.selection(r).modelId, 'cu/claude-opus-5-5-low', 'the effort pick did not store the low member id');
    assert.equal(chat.selection(r).effort, 'default', 'the effort pick left a non-default effort stored');
  } finally {
    closePicker({ host });
  }
});

test('W7 route and fast picks on a variant group store member ids; a moved key is named', async () => {
  // #258 fixture — the server list for one canonical group. Under the
  // re-pick rule every control offers all the group's values, and a pick
  // that is no exact member lands on the nearest one carrying the chosen
  // value, naming the keys that moved.
  state.providers = providers(provider('omni', 'OmniRoute', [
    model('cu/claude-opus-5-5-high', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high' } }),
    model('cu/claude-opus-5-5-high-fast', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high', fast: true } }),
    model('cursor/claude-opus-5-5-high-fast', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cursor', effort: 'high', fast: true } }),
    model('cursor/claude-opus-5-5-low', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cursor', effort: 'low' } }),
  ]));
  const { host, dialog, r } = await mountPicker(room({ providerId: 'omni', modelId: '' }, { providerId: 'omni', modelId: '' }));
  try {
    const opusRows = rows(dialog).filter((el) => el.textContent.includes('Opus'));
    assert.equal(opusRows.length, 1, `the four variants rendered ${opusRows.length} rows`);
    opusRows[0].click();
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'cu/claude-opus-5-5-high', 'the row pick did not store the default member id');

    const live = () => doc.querySelector('[role="dialog"]');
    const byLabel = (root, label) => [...root.querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === label);
    const fastToggle = (root) => [...root.querySelectorAll('button')]
      .find((el) => el.getAttribute('role') === 'switch' && el.getAttribute('aria-label') === 'Fast');
    const route = () => byLabel(live(), 'Route');
    const fast = () => fastToggle(live());
    const notice = () => live().textContent.includes('Pilihan lain ikut berubah');

    // Every key offers all its values now — Route lists cu and cursor
    // even though (high, fast-off, cursor) is no member, and Fast keeps
    // both states.
    assert.ok(route() && route()._slim, 'the Route select did not mount');
    assert.deepEqual(route()._slim.data.map((o) => o.text), ['cu', 'cursor'],
      'route options are not the group\'s own values');
    assert.ok(fast(), 'the Fast toggle did not mount');
    assert.equal(fast().getAttribute('aria-checked'), 'false');

    // Route cursor at (high, false, cu) is no member: the repick lands on
    // the nearest member carrying cursor — cursor/high-fast, tied on
    // effort and ahead of cursor/low in advertised order — and names the
    // fast value that moved.
    route()._slim.events.afterChange([{ value: 'route:cursor' }]);
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'cursor/claude-opus-5-5-high-fast',
      'the route repick did not store the nearest cursor member');
    assert.equal(chat.selection(r).effort, 'default');
    assert.ok(live().textContent.includes('Pilihan lain ikut berubah: Fast true'),
      'the changed-keys notice did not name fast');

    // Route cu at (high, true, cursor) is the exact cu/high-fast member —
    // nothing else moves and the notice clears.
    byLabel(live(), 'Route')._slim.events.afterChange([{ value: 'route:cu' }]);
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'cu/claude-opus-5-5-high-fast', 'the route pick did not store the cu fast member');
    assert.equal(notice(), false, 'an exact repick left the notice up');

    // Fast off at (high, true, cu) is the exact cu/high member.
    fast().click();
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'cu/claude-opus-5-5-high', 'the fast pick did not store the cu member');
    assert.equal(chat.selection(r).effort, 'default', 'the fast pick left a non-default effort stored');
    assert.equal(notice(), false);
  } finally {
    closePicker({ host });
  }
});

test('W8 a variant group whose members all use one route shows no Route select', async () => {
  // #258 g: routes.length === 1 hides the Route select; the Fast toggle
  // still offers the group's two fast values.
  state.providers = providers(provider('omni', 'OmniRoute', [
    model('cu/claude-opus-5-5-high', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high' } }),
    model('cu/claude-opus-5-5-low', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'low' } }),
    model('cu/claude-opus-5-5-high-fast', 'Opus 5.5', { canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high', fast: true } }),
  ]));
  const { host, dialog } = await mountPicker(room({ providerId: 'omni', modelId: '' }, { providerId: 'omni', modelId: '' }));
  try {
    const opusRows = rows(dialog).filter((el) => el.textContent.includes('Opus'));
    assert.equal(opusRows.length, 1);
    opusRows[0].click();
    await sleep(30);
    const live = doc.querySelector('[role="dialog"]');
    const labels = [...live.querySelectorAll('select')].map((el) => el.getAttribute('aria-label'));
    assert.ok(labels.includes('Reasoning effort'), 'the Reasoning effort select did not mount');
    assert.ok(!labels.includes('Route'), 'a single-route group still showed the Route select');
    assert.ok([...live.querySelectorAll('button')].some((el) => el.getAttribute('role') === 'switch' && el.getAttribute('aria-label') === 'Fast'),
      'the Fast toggle did not mount for a group with both fast values');
  } finally {
    closePicker({ host });
  }
});

test('W9 a concrete, non-variant model shows no Route select and no Fast toggle', async () => {
  // #258 h: a plain catalog row keeps the controls it had — Reasoning
  // effort only, no aggregator knobs.
  state.providers = providers(provider('or', 'OpenRouter', [model('plain-1', 'Plain One')]));
  const { host, dialog } = await mountPicker(room({ providerId: 'or', modelId: '' }, { providerId: 'or', modelId: '' }));
  try {
    const plainRows = rows(dialog).filter((el) => el.textContent.includes('Plain One'));
    assert.equal(plainRows.length, 1);
    plainRows[0].click();
    await sleep(30);
    const live = doc.querySelector('[role="dialog"]');
    const labels = [...live.querySelectorAll('select')].map((el) => el.getAttribute('aria-label'));
    assert.ok(labels.includes('Reasoning effort'), 'the Reasoning effort select did not mount');
    assert.ok(!labels.includes('Route'), 'a concrete model showed the Route select');
    assert.ok(![...live.querySelectorAll('button')].some((el) => el.getAttribute('role') === 'switch' && el.getAttribute('aria-label') === 'Fast'),
      'a concrete model showed the Fast toggle');
  } finally {
    closePicker({ host });
  }
});

test('T3 an agent catalog group shows one control per key and stores the member id', async () => {
  // #285 design B: the agent's catalog sends a group row whose members
  // carry the advertised composite ids and their undeclared option
  // picks. The picker draws one control per key — labelled per the
  // shared map — offering every value the group carries, and a pick
  // re-picks the member and stores its advertised id, never a built
  // string; a value no member carries is not offered.
  state.agents = { items: [{ id: 'cursor', name: 'Cursor' }], status: 'ready', error: null };
  const member = (context, effort, fast) => ({
    id: `claude-opus-5-5[context=${context},effort=${effort},fast=${fast}]`,
    options: [
      { id: 'context', value: context },
      { id: 'effort', value: effort },
      { id: 'fast', value: fast },
    ],
  });
  state.agentModels = { cursor: { status: 'ready', report: 'known', error: null, list: [
    { id: 'claude-opus-5-5', name: 'Claude Opus 5.5', members: [
      member('300k', 'medium', 'false'),
      member('300k', 'medium', 'true'),
      member('300k', 'max', 'true'),
      member('600k', 'max', 'true'),
    ] },
    { id: 'gpt-6.2-sol', name: 'GPT 6.2 Sol' },
  ] } };
  const r = room(
    { runtime: 'agent', agentId: 'cursor', providerId: '', modelId: '' },
    { runtime: 'agent', agentId: 'cursor', providerId: '', modelId: '' });
  const { host, dialog } = await mountPicker(r);
  try {
    const opusRows = rows(dialog).filter((el) => el.textContent.includes('Opus'));
    assert.equal(opusRows.length, 1, `the member group rendered ${opusRows.length} rows`);
    opusRows[0].click();
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'claude-opus-5-5', 'the row pick did not store the group key');

    const live = () => doc.querySelector('[role="dialog"]');
    const byLabel = (root, label) => [...root.querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === label);
    const fastToggle = (root) => [...root.querySelectorAll('button')]
      .find((el) => el.getAttribute('role') === 'switch' && el.getAttribute('aria-label') === 'Fast');

    // The first member is the default: (300k, medium, false). Under the
    // re-pick rule every key offers all its values, so all three controls
    // mount — context 300k/600k, effort medium/max, the Fast toggle.
    let root = live();
    assert.ok(fastToggle(root), 'the Fast toggle did not mount');
    assert.equal(fastToggle(root).getAttribute('aria-checked'), 'false');
    const effort0 = byLabel(root, 'Reasoning effort');
    assert.ok(effort0 && effort0._slim, 'the Reasoning effort select did not mount');
    assert.deepEqual(effort0._slim.data.map((o) => o.text), ['medium', 'max']);
    const context0 = byLabel(root, 'Context window');
    assert.ok(context0 && context0._slim, 'the Context window select did not mount');
    assert.deepEqual(context0._slim.data.map((o) => o.text), ['300k', '600k']);

    // Fast on is an exact member — (300k, medium, true) — so nothing else
    // moves and no notice shows; effort now offers medium and max.
    fastToggle(live()).click();
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'claude-opus-5-5[context=300k,effort=medium,fast=true]');
    assert.equal(chat.selection(r).effort, 'default');
    assert.equal(live().textContent.includes('Pilihan lain ikut berubah'), false, 'an exact repick showed the notice');

    root = live();
    const effort = byLabel(root, 'Reasoning effort');
    assert.ok(effort && effort._slim, 'the Reasoning effort select did not mount once max became reachable');
    assert.deepEqual(effort._slim.data.map((o) => o.text), ['medium', 'max']);
    effort._slim.events.afterChange([{ value: 'effort:max' }]);
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'claude-opus-5-5[context=300k,effort=max,fast=true]',
      'the effort pick did not store the max member id');
    assert.equal(chat.selection(r).effort, 'default');

    // At (300k, max, true) context offers 300k and 600k — labelled
    // Context window.
    root = live();
    const context = byLabel(root, 'Context window');
    assert.ok(context && context._slim, 'the Context window select did not mount');
    assert.deepEqual(context._slim.data.map((o) => o.text), ['300k', '600k']);
    context._slim.events.afterChange([{ value: 'context:600k' }]);
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'claude-opus-5-5[context=600k,effort=max,fast=true]');
    assert.equal(chat.selection(r).effort, 'default');
  } finally {
    closePicker({ host });
  }
});

test('R5 a repick that moves another key stores the member id and names what changed', async () => {
  // #285 re-pick: the Cursor-shaped diagonal — fast=true exists only with
  // effort=max, so flipping Fast re-picks the nearest member and the
  // notice says Reasoning effort moved to max.
  state.agents = { items: [{ id: 'cursor', name: 'Cursor' }], status: 'ready', error: null };
  const member = (context, effort, fast) => ({
    id: `claude-opus-5-5[context=${context},effort=${effort},fast=${fast}]`,
    options: [
      { id: 'context', value: context },
      { id: 'effort', value: effort },
      { id: 'fast', value: fast },
    ],
  });
  state.agentModels = { cursor: { status: 'ready', report: 'known', error: null, list: [
    { id: 'claude-opus-5-5', name: 'Claude Opus 5.5', members: [
      member('300k', 'medium', 'false'),
      member('300k', 'max', 'true'),
    ] },
  ] } };
  const r = room(
    { runtime: 'agent', agentId: 'cursor', providerId: '', modelId: '' },
    { runtime: 'agent', agentId: 'cursor', providerId: '', modelId: '' });
  const { host, dialog } = await mountPicker(r);
  try {
    const opusRows = rows(dialog).filter((el) => el.textContent.includes('Opus'));
    assert.equal(opusRows.length, 1, `the member group rendered ${opusRows.length} rows`);
    opusRows[0].click();
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'claude-opus-5-5', 'the row pick did not store the group key');

    const live = () => doc.querySelector('[role="dialog"]');
    const fastToggle = (root) => [...root.querySelectorAll('button')]
      .find((el) => el.getAttribute('role') === 'switch' && el.getAttribute('aria-label') === 'Fast');
    // Context is single-valued across the group — no control for it.
    assert.equal([...live().querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === 'Context window'), undefined,
      'a single-value key showed a control');

    fastToggle(live()).click();
    await sleep(30);
    assert.equal(chat.selection(r).modelId, 'claude-opus-5-5[context=300k,effort=max,fast=true]',
      'the repick did not store the nearest member id');
    assert.equal(chat.selection(r).effort, 'default');
    const text = live().textContent;
    assert.ok(text.includes('Pilihan lain ikut berubah: Reasoning effort max'),
      `the changed-keys notice missing; dialog has: ${text.slice(-400)}`);
  } finally {
    closePicker({ host });
  }
});

test('T1 a server-bound room keeps the member pick: the staged binding carries runtime, agent, provider', async () => {
  // #285: a room whose binding came from the server (or prefs) has no
  // runtime staged in r.sel — selection() resolves it from info. A
  // variant pick that sends only { modelId, effort } is invisible to
  // knownKind, so the old model is re-sent and the pick is dropped. The
  // pick must carry the whole binding selection(room) resolves.
  state.agents = { items: [{ id: 'cursor', name: 'Cursor' }], status: 'ready', error: null };
  const member = (context, effort, fast) => ({
    id: `claude-opus-5-5[context=${context},effort=${effort},fast=${fast}]`,
    options: [
      { id: 'context', value: context },
      { id: 'effort', value: effort },
      { id: 'fast', value: fast },
    ],
  });
  state.agentModels = { cursor: { status: 'ready', report: 'known', error: null, list: [
    { id: 'claude-opus-5-5', name: 'Claude Opus 5.5', members: [
      member('300k', 'medium', 'false'),
      member('300k', 'medium', 'true'),
      member('300k', 'max', 'true'),
      member('600k', 'max', 'true'),
    ] },
  ] } };
  // The server bound the room: info names the agent and the group key,
  // and nothing is staged in the room's own selection.
  const r = room({}, { runtime: 'agent', agentId: 'cursor', providerId: '', modelId: 'claude-opus-5-5' });
  r.sel = {};
  const { host, dialog } = await mountPicker(r);
  try {
    const fastToggle = (root) => [...root.querySelectorAll('button')]
      .find((el) => el.getAttribute('role') === 'switch' && el.getAttribute('aria-label') === 'Fast');
    assert.ok(fastToggle(dialog), 'the Fast toggle did not mount for the server-bound room');
    calls.length = 0;
    fastToggle(doc.querySelector('[role="dialog"]')).click();
    await sleep(60);

    const memberId = 'claude-opus-5-5[context=300k,effort=medium,fast=true]';
    assert.equal(chat.selection(r).modelId, memberId, 'the member pick did not become the selection');
    assert.equal(chat.selection(r).effort, 'default');
    // The staged patch is the full binding, not a bare modelId.
    assert.equal(r.sel.runtime, 'agent', 'the pick did not stage the runtime');
    assert.equal(r.sel.agentId, 'cursor', 'the pick did not stage the agentId');
    assert.equal(r.sel.providerId, '', 'the pick did not stage the providerId');
    // And the bind the room persisted names the member, not the group key.
    const patch = calls.filter((c) => c.method === 'PATCH').at(-1);
    assert.ok(patch, 'the pick never reached the annotate call');
    assert.equal(patch.body.agentId, 'cursor');
    assert.equal(patch.body.modelId, memberId, 'the persisted bind still names the old model');
  } finally {
    closePicker({ host });
  }
});

test('T2 a server-bound room on the diagonal fixture repicks to the member the rule selects', async () => {
  // The evidence fixture: two members that differ on effort and fast
  // together. Fast on from the medium member repicks to the max member —
  // on a room the server bound, where the old partial pick was dropped.
  state.agents = { items: [{ id: 'cursor', name: 'Cursor' }], status: 'ready', error: null };
  const member = (context, effort, fast) => ({
    id: `claude-opus-5-5[context=${context},effort=${effort},fast=${fast}]`,
    options: [
      { id: 'context', value: context },
      { id: 'effort', value: effort },
      { id: 'fast', value: fast },
    ],
  });
  state.agentModels = { cursor: { status: 'ready', report: 'known', error: null, list: [
    { id: 'claude-opus-5-5', name: 'Claude Opus 5.5', members: [
      member('300k', 'medium', 'false'),
      member('300k', 'max', 'true'),
    ] },
  ] } };
  const r = room({}, { runtime: 'agent', agentId: 'cursor', providerId: '', modelId: 'claude-opus-5-5' });
  r.sel = {};
  const { host, dialog } = await mountPicker(r);
  try {
    const live = () => doc.querySelector('[role="dialog"]');
    const fastToggle = (root) => [...root.querySelectorAll('button')]
      .find((el) => el.getAttribute('role') === 'switch' && el.getAttribute('aria-label') === 'Fast');
    assert.ok(fastToggle(dialog), 'the Fast toggle did not mount for the server-bound room');
    fastToggle(live()).click();
    await sleep(60);
    assert.equal(chat.selection(r).modelId, 'claude-opus-5-5[context=300k,effort=max,fast=true]',
      'the repick did not store the nearest member id');
    assert.equal(chat.selection(r).effort, 'default');
    assert.ok(live().textContent.includes('Pilihan lain ikut berubah: Reasoning effort max'),
      'the changed-keys notice missing on the server-bound room');
  } finally {
    closePicker({ host });
  }
});

test('local models only: away rows stay listed, disabled, with their reason; admissible rows pick', async () => {
  state.providers = providers(
    provider('or', 'OpenRouter', [model('near', 'Near', { away: 'cloud_provider' }), model('far', 'Far', { away: 'cloud_model' })]),
    provider('lm', 'Local', [model('nearby', 'Nearby')]),
  );
  emit();
  const { host, dialog } = await mountPicker(room({}, { localModels: { only: true, refused: '' } }));
  try {
    const near = rows(dialog).find((el) => el.textContent.includes('Near'));
    const far = rows(dialog).find((el) => el.textContent.includes('Far'));
    const ok = rows(dialog).find((el) => el.textContent.includes('Nearby'));
    assert.ok(near && far && ok, 'every row still lists');
    assert.equal(near.hasAttribute('disabled'), true, 'the cloud provider row is disabled');
    assert.equal(near.textContent.includes('Runs in the cloud'), true, 'it names why');
    assert.equal(far.hasAttribute('disabled'), true, 'the cloud model row is disabled');
    assert.equal(far.textContent.includes('Cloud model'), true);
    assert.equal(ok.hasAttribute('disabled'), false, 'the admissible row stays pickable');
  } finally {
    closePicker({ host });
  }
});

test('outside the rule the same rows stay enabled', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [model('near', 'Near', { away: 'cloud_provider' })]));
  emit();
  const { host, dialog } = await mountPicker(room({}, { localModels: { only: false, refused: '' } }));
  try {
    const near = rows(dialog).find((el) => el.textContent.includes('Near'));
    assert.equal(near.hasAttribute('disabled'), false, 'away is ignored outside the rule');
    assert.equal(near.textContent.includes('Runs in the cloud'), false, 'no reason shows');
  } finally {
    closePicker({ host });
  }
});

// --- Scope chips: Recent and Fusions are first-class scopes (#480 ch.3) ---

const FUSIONS = [
  fusion('fus_1', 'Pair', { providerId: 'or', modelId: 'alpha' }, { providerId: 'gw', modelId: 'gamma' }),
  fusion('fus_2', 'Duo', { providerId: 'gw', modelId: 'gamma' }, { providerId: 'or', modelId: 'beta' }),
];

test('S1 chips order All, Recent, Fusions, then providers; visibility follows the unfiltered lists, not the query', async () => {
  state.providers = providers(
    provider('or', 'OpenRouter', [model('alpha', 'Alpha'), model('beta', 'Beta')]),
    provider('gw', 'Gateway', [model('gamma', 'Gamma')]),
  );
  state.fusions = { items: FUSIONS, status: 'ready', error: null };
  state.prefs = { 'models.recent': ['beta'] };
  emit();
  const { host, dialog } = await mountPicker();
  try {
    assert.deepEqual(chips(dialog), ['All', 'Recent', 'Fusions', 'OpenRouter', 'Gateway'], 'the chip order is wrong');
    await typeQuery(dialog, 'zzz');
    const live = doc.querySelector('[role="dialog"]');
    assert.deepEqual(chips(live), ['All', 'Recent', 'Fusions', 'OpenRouter', 'Gateway'], 'typing changed the chips');
    await typeQuery(live, '');

    setPrefState({ 'models.recent': [] });
    await sleep(30);
    let d = doc.querySelector('[role="dialog"]');
    assert.deepEqual(chips(d), ['All', 'Fusions', 'OpenRouter', 'Gateway'], 'an empty recents list kept the Recent chip');

    state.fusions = { items: [], status: 'ready', error: null };
    emit();
    await sleep(30);
    d = doc.querySelector('[role="dialog"]');
    assert.deepEqual(chips(d), ['All', 'OpenRouter', 'Gateway'], 'an empty fusion list kept the Fusions chip');
  } finally {
    closePicker({ host });
  }
});

test('S2 a provider scope lists only its group — no Current, Recent, Pinned, or fusion rows', async () => {
  state.providers = providers(
    provider('or', 'OpenRouter', [model('alpha', 'Alpha'), model('beta', 'Beta')]),
    provider('gw', 'Gateway', [model('gamma', 'Gamma')]),
  );
  state.fusions = { items: FUSIONS, status: 'ready', error: null };
  state.prefs = { 'models.recent': ['beta'], 'models.pinned': ['alpha'] };
  emit();
  const { host, dialog } = await mountPicker(room({ providerId: 'or', modelId: 'alpha' }, { providerId: 'or', modelId: 'alpha' }));
  try {
    chip(dialog, 'OpenRouter').click();
    await sleep(30);
    const live = doc.querySelector('[role="dialog"]');
    assert.equal(chip(live, 'OpenRouter').getAttribute('aria-pressed'), 'true');
    assert.deepEqual(pickerHeads(live), ['provider'], 'the provider scope kept section or fusion heads');
    assert.equal(fusionRows(live).length, 0, 'a fusion row rendered under the provider scope');
    const texts = rows(live).map((r) => r.textContent);
    assert.ok(texts.some((t) => t.includes('Alpha')) && texts.some((t) => t.includes('Beta')), 'the provider rows are missing');
    assert.equal(live.textContent.includes('Gamma'), false, 'the other provider still rendered');
    assert.equal(live.textContent.includes('Pair'), false, 'a fusion still rendered');
  } finally {
    closePicker({ host });
  }
});

test('S3 the Recent scope lists recents newest-first, current included, provider named; search stays inside it', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [
    model('alpha', 'Alpha'), model('beta', 'Beta'), model('gamma', 'Gamma'),
  ]));
  state.fusions = { items: FUSIONS, status: 'ready', error: null };
  state.prefs = { 'models.recent': ['gamma', 'beta', 'alpha'], 'models.pinned': ['beta'] };
  emit();
  const { host, dialog } = await mountPicker(room({ providerId: 'or', modelId: 'alpha' }, { providerId: 'or', modelId: 'alpha' }));
  try {
    chip(dialog, 'Recent').click();
    await sleep(30);
    const live = doc.querySelector('[role="dialog"]');
    assert.equal(chip(live, 'Recent').getAttribute('aria-pressed'), 'true');
    assert.deepEqual(pickerHeads(live), [], 'the Recent scope grew a head');
    const mounted = rows(live);
    assert.equal(mounted.length, 3, `the Recent scope mounted ${mounted.length} rows`);
    assert.ok(mounted[0].textContent.includes('Gamma') && mounted[1].textContent.includes('Beta') && mounted[2].textContent.includes('Alpha'),
      'the recents are not newest-first');
    assert.ok(mounted.every((r) => r.textContent.includes('OpenRouter')), 'a recent row lost its provider name');
    assert.equal(fusionRows(live).length, 0, 'a fusion rendered under Recent');

    await typeQuery(live, 'alp');
    const searched = doc.querySelector('[role="dialog"]');
    const hits = rows(searched);
    assert.equal(hits.length, 1, `the Recent search mounted ${hits.length} rows`);
    assert.ok(hits[0].textContent.includes('Alpha'), 'the Recent search answered outside the recents');

    await typeQuery(searched, 'zzz');
    const none = doc.querySelector('[role="dialog"]');
    assert.ok(none.textContent.includes('No models match “zzz”.'), 'the Recent scope lost its no-results line');
  } finally {
    closePicker({ host });
  }
});

test('S4 the Fusions scope lists only fusions; its empty line names fusions, not models', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [model('alpha', 'Alpha')]));
  state.fusions = { items: FUSIONS, status: 'ready', error: null };
  emit();
  const { host, dialog } = await mountPicker();
  try {
    chip(dialog, 'Fusions').click();
    await sleep(30);
    const live = doc.querySelector('[role="dialog"]');
    assert.equal(chip(live, 'Fusions').getAttribute('aria-pressed'), 'true');
    assert.deepEqual(pickerHeads(live), [], 'the Fusions scope grew a head');
    assert.equal(rows(live).length, 0, 'a model row rendered under Fusions');
    assert.equal(fusionRows(live).length, 2, `the Fusions scope mounted ${fusionRows(live).length} rows`);
    assert.ok(live.textContent.includes('Pair') && live.textContent.includes('Duo'), 'a fusion is missing');
    assert.equal(live.textContent.includes('Show all'), false, 'the Fusions scope grew a Show all toggle');

    await typeQuery(live, 'pair');
    const one = doc.querySelector('[role="dialog"]');
    assert.equal(fusionRows(one).length, 1, 'the fusion search kept a non-match');
    assert.ok(fusionRows(one)[0].textContent.includes('Pair'));

    await typeQuery(one, 'zzz');
    const none = doc.querySelector('[role="dialog"]');
    assert.ok(none.textContent.includes('No fusions match “zzz”.'), `the fusion no-results line is wrong: ${none.textContent.slice(0, 200)}`);
    assert.equal(none.textContent.includes('No models match'), false, 'the model no-results line showed under Fusions');
  } finally {
    closePicker({ host });
  }
});

test('S5 All keeps its order — Current, Recent, Pinned, the Fusions group, then providers — and a picked fusion is the Current row', async () => {
  state.providers = providers(
    provider('or', 'OpenRouter', [model('alpha', 'Alpha'), model('beta', 'Beta'), model('gamma', 'Gamma')]),
    provider('gw', 'Gateway', [model('delta', 'Delta')]),
  );
  state.fusions = {
    items: [1, 2, 3, 4, 5, 6, 7].map((i) => fusion('fus_' + i, 'Fusion ' + i,
      { providerId: 'or', modelId: 'alpha' }, { providerId: 'gw', modelId: 'delta' })),
    status: 'ready', error: null,
  };
  state.prefs = { 'models.recent': ['beta'], 'models.pinned': ['gamma'] };
  emit();
  const { host, dialog } = await mountPicker(room({ fusionId: 'fus_3' }, { fusionId: 'fus_3' }));
  try {
    // The window mounts only its slice, so the order is read in positions:
    // the top carries the sections and the Fusions group head, a mid scroll
    // carries the group's rows and toggle, the end the provider groups.
    assert.deepEqual(pickerHeads(dialog), ['cur', 'recent', 'pinned', 'fusion'],
      'the All heads are out of order at the top');
    const groupHead = [...dialog.querySelectorAll('div')].find((el) => el.getAttribute('data-picker-kind') === 'fusion');
    assert.ok(groupHead && groupHead.textContent.includes('Fusions'), 'the Fusions group head is missing');
    assert.ok(groupHead.textContent.includes('Lead + sidekick'), 'the Fusions head lost its hint badge');
    const list = dialog.querySelector('.windowed-list');
    list.scrollTop = 200;
    list.dispatchEvent(new Ev('scroll'));
    await sleep(40);
    const live = doc.querySelector('[role="dialog"]');
    // Five rows then Show all 7 — the selected fusion is both the Current
    // row and still inside its group, the way a current model stays put.
    assert.equal(fusionRows(live).length, 6, `expected 5 group rows + the Current row, got ${fusionRows(live).length}`);
    const named = fusionRows(live).filter((r) => r.textContent.includes('Fusion 3'));
    assert.equal(named.length, 2, 'the selected fusion did not stay in its group as well as Current');
    const more = buttonByText(live, 'Show all 7');
    assert.ok(more, 'the Fusions group lost its Show all toggle');
    more.click();
    await sleep(30);
    // Expansion pushes the toggle and the provider groups down; the end
    // of the list mounts both.
    await scrollListToEnd(doc.querySelector('[role="dialog"]'));
    const tail = doc.querySelector('[role="dialog"]');
    assert.ok(buttonByText(tail, 'Show fewer'), 'the expanded Fusions group did not offer Show fewer');
    assert.deepEqual(pickerHeads(tail), ['provider', 'provider'], 'the provider groups did not tail the All list');
  } finally {
    closePicker({ host });
  }
});

test('S6 a query matching only fusions shows the fusion rows and no "No models match"', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [model('alpha', 'Alpha')]));
  state.fusions = { items: [fusion('fus_z', 'Zebra Pair', { providerId: 'or', modelId: 'alpha' }, { providerId: 'or', modelId: 'alpha' })], status: 'ready', error: null };
  emit();
  const { host, dialog } = await mountPicker();
  try {
    await typeQuery(dialog, 'zebra');
    const live = doc.querySelector('[role="dialog"]');
    assert.equal(fusionRows(live).length, 1, 'the fusion hit did not render first');
    assert.ok(live.textContent.includes('Zebra Pair'));
    assert.equal(live.textContent.includes('No models match'), false, '"No models match" showed under fusion hits');
  } finally {
    closePicker({ host });
  }
});

test('S7 a vanished Fusions chip falls back to All; an agent scope is not reset', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [model('alpha', 'Alpha')]));
  state.agents = { items: [{ id: 'dev', name: 'Devin' }], status: 'ready', error: null };
  state.agentModels = { dev: { status: 'ready', report: 'ready', list: [{ id: 'm1', name: 'M1', current: true }] } };
  state.fusions = { items: FUSIONS, status: 'ready', error: null };
  emit();
  const { host, dialog } = await mountPicker();
  try {
    chip(dialog, 'Fusions').click();
    await sleep(30);
    assert.equal(chip(doc.querySelector('[role="dialog"]'), 'Fusions').getAttribute('aria-pressed'), 'true');

    state.fusions = { items: [], status: 'ready', error: null };
    emit();
    await sleep(40);
    let live = doc.querySelector('[role="dialog"]');
    assert.equal(chip(live, 'Fusions'), undefined, 'the vanished Fusions chip still renders');
    assert.equal(chip(live, 'All').getAttribute('aria-pressed'), 'true', 'the picker did not fall back to All');
    assert.ok(live.textContent.includes('Alpha'), 'the All scope did not come back');

    chip(live, 'Devin').click();
    await sleep(30);
    live = doc.querySelector('[role="dialog"]');
    assert.equal(chip(live, 'Devin').getAttribute('aria-pressed'), 'true', 'the agent chip did not scope');
    state.fusions = { items: FUSIONS, status: 'ready', error: null };
    emit();
    await sleep(40);
    live = doc.querySelector('[role="dialog"]');
    assert.equal(chip(live, 'Devin').getAttribute('aria-pressed'), 'true', 'a returning Fusions chip reset the agent scope');
    assert.equal(fusionRows(live).length, 0, 'a fusion rendered under the agent scope');
    assert.ok(live.textContent.includes('M1'), 'the agent rows left the scope');
  } finally {
    closePicker({ host });
  }
});

test('S8 Left/Right reaches the new chips and Enter picks a fusion from its scope', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [model('alpha', 'Alpha')]));
  state.fusions = { items: [FUSIONS[0]], status: 'ready', error: null };
  emit();
  const draft = { ...room(), id: '', info: {} };
  const { host, dialog } = await mountPicker(draft);
  try {
    const input = dialog.querySelector('input');
    input.focus();
    await key(input, 'ArrowRight');
    await sleep(20);
    let live = doc.querySelector('[role="dialog"]');
    assert.equal(chip(live, 'Fusions').getAttribute('aria-pressed'), 'true', 'ArrowRight skipped the Fusions chip');
    await key(input, 'ArrowDown');
    await key(input, 'Enter');
    await sleep(40);
    assert.equal(chat.selection(draft).fusionId, 'fus_1', 'Enter did not pick the fusion');
    assert.equal(chat.selection(draft).runtime, 'harness', 'the fusion lead did not bind');
    assert.equal(chat.selection(draft).providerId, 'or', 'the fusion lead model did not bind');
  } finally {
    closePicker({ host });
  }
});

test('S9 5,000 fusions stay windowed under All-after-Show-all and under the Fusions scope', async () => {
  state.providers = providers(
    provider('or', 'OpenRouter', [model('alpha', 'Alpha')]),
    provider('gw', 'Gateway', [model('gamma', 'Gamma')]),
  );
  state.fusions = {
    items: fixtureRows(5000, (i) => fusion('fus_' + i, 'Fusion ' + i,
      { providerId: 'or', modelId: 'alpha' }, { providerId: 'gw', modelId: 'gamma' })),
    status: 'ready', error: null,
  };
  emit();
  const { host, dialog } = await mountPicker();
  try {
    assert.equal(fusionRows(dialog).length, 5, `the collapsed Fusions group mounted ${fusionRows(dialog).length} rows`);
    const more = buttonByText(dialog, 'Show all 5000');
    assert.ok(more, 'the Show all toggle is missing');
    more.click();
    await sleep(30);
    await scrollListToEnd(doc.querySelector('[role="dialog"]'));
    let live = doc.querySelector('[role="dialog"]');
    assert.ok(mountedRowCount(live) <= 40, `All-after-Show-all mounted ${mountedRowCount(live)} rows`);
    assert.ok(fusionRows(live).some((r) => r.textContent.includes('Fusion 4999')), 'the last fusion never mounted at the end');

    chip(live, 'Fusions').click();
    await sleep(30);
    await scrollListToEnd(doc.querySelector('[role="dialog"]'));
    live = doc.querySelector('[role="dialog"]');
    assert.ok(mountedRowCount(live) <= 40, `the Fusions scope mounted ${mountedRowCount(live)} rows`);
    assert.ok(fusionRows(live).some((r) => r.textContent.includes('Fusion 4999')), 'the Fusions scope never reached the last fusion');
  } finally {
    closePicker({ host });
  }
});

test('S10 the automation editor offers the Fusions chip; the fusion side picker does not', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [model('alpha', 'Alpha')]));
  state.fusions = { items: FUSIONS, status: 'ready', error: null };
  emit();
  const mountSimple = async (allowFusion) => {
    const h = doc.createElement('div');
    doc.body.appendChild(h);
    const picks = [];
    render(html`<${ModelPicker} simple allowFusion=${allowFusion} value=${{ runtime: 'harness', providerId: 'or', modelId: 'alpha' }} onPick=${(v) => picks.push(v)} />`, h);
    h.querySelector('button[aria-haspopup="dialog"]').click();
    await sleep(40);
    return { h, picks, dialog: doc.querySelector('[role="dialog"]') };
  };
  const editor = await mountSimple(true);
  try {
    assert.ok(chip(editor.dialog, 'Fusions'), 'the automation picker has no Fusions chip');
    chip(editor.dialog, 'Fusions').click();
    await sleep(30);
    const live = doc.querySelector('[role="dialog"]');
    assert.equal(fusionRows(live).length, 2, 'the automation Fusions scope did not list the fusions');
    fusionRows(live)[0].click();
    await sleep(30);
    assert.equal(editor.picks.at(-1)?.fusionId, 'fus_1', 'the automation fusion pick did not emit the id');
    assert.equal(editor.picks.at(-1)?.runtime, 'fusion');
  } finally {
    render(null, editor.h);
    editor.h.remove();
  }
  const side = await mountSimple(false);
  try {
    assert.equal(chip(side.dialog, 'Fusions'), undefined, 'the side picker grew a Fusions chip');
    assert.equal(fusionRows(side.dialog).length, 0, 'the side picker lists fusions');
    assert.ok(side.dialog.textContent.includes('Alpha'), 'the side picker lost its models');
  } finally {
    render(null, side.h);
    side.h.remove();
  }
});

test('S11 on an SSH thread, agent-carrying fusions stay disabled with their reason inside the Fusions scope', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [model('alpha', 'Alpha')]));
  state.agents = { items: [{ id: 'dev', name: 'Devin' }], status: 'ready', error: null };
  state.fusions = {
    items: [
      fusion('fus_a', 'Agent Pair', { agentId: 'dev', modelId: 'm1' }, { providerId: 'or', modelId: 'alpha' }),
      fusion('fus_p', 'Api Pair', { providerId: 'or', modelId: 'alpha' }, { providerId: 'or', modelId: 'alpha' }),
    ],
    status: 'ready', error: null,
  };
  emit();
  const { host, dialog } = await mountPicker(room({}, { environment: 'ssh' }));
  try {
    chip(dialog, 'Fusions').click();
    await sleep(30);
    const live = doc.querySelector('[role="dialog"]');
    const agent = fusionRows(live).find((r) => r.textContent.includes('Agent Pair'));
    const api = fusionRows(live).find((r) => r.textContent.includes('Api Pair'));
    assert.ok(agent && api, 'the Fusions scope lost a row');
    assert.equal(agent.hasAttribute('disabled'), true, 'the agent fusion stayed pickable on SSH');
    assert.equal(agent.getAttribute('title'), 'Runs on this computer only', 'the disabled fusion lost its reason');
    assert.ok(agent.textContent.includes('Runs on this computer only'), 'the reason is not on the row');
    assert.equal(api.hasAttribute('disabled'), false, 'the provider fusion was disabled on SSH');
  } finally {
    closePicker({ host });
  }
});

test('the chat picker offers a text-speech model the server marked listed', async () => {
  state.providers = providers(provider('or', 'OpenRouter', [
    model('dual', 'Dual Chat Speech', { modelType: 'text-speech', listed: true }),
    model('hid', 'Hidden Dual', { modelType: 'text-speech', listed: false }),
    model('txt', 'Plain Text', { modelType: 'text', listed: true }),
  ]));
  const { host, dialog } = await mountPicker(room({ providerId: 'or', modelId: '' }, { providerId: 'or', modelId: '' }));
  try {
    const texts = rows(dialog).map((r) => r.textContent);
    assert.ok(texts.some((t) => t.includes('Dual Chat Speech')), 'a listed text-speech model is not offered for chat');
    assert.ok(!texts.some((t) => t.includes('Hidden Dual')), 'an unlisted text-speech model rendered anyway');
    assert.ok(texts.some((t) => t.includes('Plain Text')), 'a listed text model was lost');
  } finally {
    closePicker({ host });
  }
});
