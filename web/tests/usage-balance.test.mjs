// Balance readings: the money chip's display text and tone colour on the
// rings that need attention, the panel row's balance/spend line, the meter
// rules for billing readings (no meter without windows), and the provider
// dialog's Balance alerts row — load, save body, and the server's 400.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, dismissToast } = await import('../lib/store.js');
const { UsageRings, usageDescription } = await import('../components/usage-rings.js');
const { SettingsView } = await import('../components/settings.js');
const { resetModelPresets } = await import('../lib/modelpresets.js');

beforeEach(() => {
  state.usage = [];
});

const reading = (over = {}) => ({
  kind: 'provider', id: 'or', name: 'OpenRouter', provider: 'openrouter', plan: '',
  primary: null, secondary: null, others: [],
  readAt: new Date().toISOString(), error: '', stale: false,
  ...over,
});
const balance = (over = {}) => ({ amount: '4.21', currency: 'USD', asOf: new Date().toISOString(), tone: 'neutral', ...over });
const spend = (over = {}) => ({ today: '0.30', month: '12.00', currency: 'USD', ...over });

async function draw(readings) {
  state.usage = readings;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${UsageRings} />`, host);
  await sleep(20);
  return host;
}

const usageButton = (host) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-haspopup') === 'dialog');
const openPanel = async (host) => { usageButton(host).click(); await sleep(20); };
const subject = (host, key) => host.querySelector(`[data-usage-subject="${key}"]`);

// ---------- chip text ----------

test('chip text follows the display money rules', async () => {
  const cases = [
    ['4.21', 'USD', '$4.2'],
    ['12.00', 'CNY', '¥12'],
    ['1234.5', 'USD', '$1.2k'],
    ['-0.50', 'USD', '-$0.5'],
    ['5', 'EUR', 'EUR 5'],
  ];
  // Chips live on the attention rings, which cap at four — draw in two
  // batches so every case gets its chip.
  const chipTexts = async (list) => {
    const host = await draw(list.map(([amount, currency], i) => reading({
      id: 'p' + i, balance: balance({ amount, currency, tone: 'warn' }),
    })));
    try { return [...host.querySelectorAll('[data-balance-chip]')].map((el) => el.textContent); }
    finally { render(null, host); host.remove(); }
  };
  assert.deepEqual(await chipTexts(cases.slice(0, 4)), cases.slice(0, 4).map((c) => c[2]));
  assert.deepEqual(await chipTexts(cases.slice(4)), [cases[4][2]]);
});

// ---------- tooltip ----------

test('tooltip carries the balance line, then spend, after the name line', () => {
  const both = usageDescription(reading({ balance: balance(), spend: spend() }));
  assert.equal(both.split('\n')[1], 'Balance $4.21 · today $0.30 · this month $12.00');
  const only = usageDescription(reading({ balance: balance() }));
  assert.equal(only.split('\n')[1], 'Balance $4.21');
  const spendOnly = usageDescription(reading({ spend: spend() }));
  assert.equal(spendOnly.split('\n')[1], 'today $0.30 · this month $12.00');
  assert.ok(!spendOnly.includes('Balance'), 'a spend-only reading has no balance line');
  const neither = usageDescription(reading());
  assert.ok(!neither.includes('Balance') && !neither.includes('today'), 'no money line without balance or spend');
});

// ---------- chip colour ----------

test('chip colour is the server tone verbatim; a neutral balance chip matches the panel', async () => {
  const host = await draw([
    reading({ id: 'w', balance: balance({ tone: 'warn' }) }),
    reading({ id: 'b', balance: balance({ tone: 'bad' }) }),
    reading({ id: 'n', balance: balance({ amount: '0', tone: 'neutral' }) }),
  ]);
  try {
    const chipOf = (key) => [...host.querySelectorAll('[data-balance-chip]')]
      .find((el) => el.closest('button')?.getAttribute('data-usage-ring') === key);
    const warn = chipOf('provider:w');
    const bad = chipOf('provider:b');
    const neutral = chipOf('provider:n');
    assert.ok(warn, 'the warn balance earned no ring and chip');
    assert.ok(bad, 'the bad balance earned no ring and chip');
    assert.equal(warn.style.color, 'var(--warn)');
    assert.equal(warn.dataset.balanceTone, 'warn');
    assert.equal(bad.style.color, 'var(--bad)');
    assert.equal(bad.dataset.balanceTone, 'bad');
    assert.ok(neutral, 'a neutral balance drew no chip on its ring');
    assert.equal(neutral.style.color, 'var(--muted)');
    assert.equal(neutral.dataset.balanceTone, 'neutral');
    assert.ok(host.querySelector('button[data-usage-ring="provider:n"]'), 'a neutral balance drew no ring');

    await openPanel(host);
    const row = subject(host, 'provider:n');
    const money = [...row.querySelectorAll('div')].find((el) => el.getAttribute('data-balance-tone') === 'neutral');
    assert.ok(money, 'the neutral balance lost its panel money line');
    assert.equal(money.style.color, 'var(--muted)');
    assert.equal(money.textContent, 'Balance $0.00');
  } finally { render(null, host); host.remove(); }
});

// ---------- ring and panel rules ----------

test('a billing-only reading earns a ring and the chip, with no meter', async () => {
  const host = await draw([reading({ balance: balance({ tone: 'warn' }) })]);
  try {
    const ring = host.querySelector('button[data-usage-ring="provider:or"]');
    assert.ok(ring, 'the balance reading earned no ring');
    assert.equal(ring.querySelectorAll('circle').length, 0, 'a billing reading drew meter circles');
    assert.ok(ring.querySelector('[data-balance-chip]'), 'the chip is missing');
    assert.ok(ring.dataset.tip.includes('Balance $4.21'), 'the ring tip lost the balance line');
    assert.equal(ring.dataset.tip.split('\n')[0], 'OpenRouter · API provider');
  } finally { render(null, host); host.remove(); }
});

test('a key-limit reading keeps its ring and gains the chip', async () => {
  const host = await draw([reading({
    balance: balance({ tone: 'bad' }),
    primary: { label: '', usedPercent: 42, windowMinutes: 300, resetsAt: null },
  })]);
  try {
    const ring = host.querySelector('button[data-usage-ring="provider:or"]');
    assert.ok(ring, 'the key-limit reading earned no ring');
    assert.equal(ring.querySelector('[data-ring-tone]')?.getAttribute('data-ring-tone'), 'accent', 'the window ring lost its arc');
    const chip = ring.querySelector('[data-balance-chip]');
    assert.ok(chip, 'the chip is missing on a key-limit reading');
    assert.equal(chip.dataset.balanceTone, 'bad');
  } finally { render(null, host); host.remove(); }
});

test('an unreadable panel row draws one dashed circle; quiet and window rows follow', async () => {
  const host = await draw([
    reading({ id: 'dead', readAt: null, error: 'sign-in expired or refused' }),
    reading({ id: 'quiet', readAt: null, error: '' }),
    reading({ id: 'win', primary: { label: '', usedPercent: 10, windowMinutes: 300, resetsAt: null } }),
  ]);
  try {
    await openPanel(host);
    const dead = subject(host, 'provider:dead');
    const deadCircles = [...dead.querySelectorAll('circle')];
    assert.equal(deadCircles.length, 1, 'the unreadable reading is not a single circle');
    assert.equal(deadCircles[0].getAttribute('stroke-dasharray'), '3 3', 'the dashed ring is missing');
    assert.equal(deadCircles[0].getAttribute('stroke'), 'var(--faint)');
    const quiet = subject(host, 'provider:quiet');
    assert.equal(quiet.querySelectorAll('circle').length, 0, 'a no-error reading drew a circle');
    const quietMeter = [...quiet.querySelectorAll('svg')].find((el) => el.getAttribute('viewBox') === '0 0 36 36');
    assert.ok(quietMeter === undefined, 'a quiet reading drew a meter');
    const win = subject(host, 'provider:win');
    assert.ok(win.querySelector('[data-ring-tone]'), 'a window reading lost its arc');
    assert.ok(![...win.querySelectorAll('circle')].some((c) => c.getAttribute('stroke-dasharray') === '3 3'), 'a window reading drew a dashed ring');
  } finally { render(null, host); host.remove(); }
});

test('a spend-only reading has no ring and no chip; the panel row carries the spend', async () => {
  const host = await draw([reading({ spend: spend() })]);
  try {
    assert.ok(host.querySelector('button[data-usage-ring]') === null, 'a spend-only reading drew a ring');
    assert.ok(host.querySelector('[data-balance-chip]') === null, 'a spend-only reading drew a chip');
    await openPanel(host);
    const row = subject(host, 'provider:or');
    assert.ok(row.textContent.includes('today $0.30 · this month $12.00'), 'the panel row lost the spend line');
    assert.ok(!row.textContent.includes('Balance'), 'a spend-only reading gained a balance line');
    assert.equal(row.querySelectorAll('circle').length, 0, 'a spend-only reading drew a meter');
  } finally { render(null, host); host.remove(); }
});

// ---------- settings dialog ----------

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const prov = (extra = {}) => ({
  id: 'or', name: 'OpenRouter', style: 'completion', endpoint: 'https://openrouter.ai/api/v1',
  stream: true, broken: false, aggregator: '', models: [],
  credential: { kind: 'api_key', state: 'set' }, connection: 'api_key', signInSupported: false, ...extra,
});

const setInput = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };

// openProvider mounts the settings page on the provider's dialog and
// switches to the Provider section, where the Balance alerts row lives.
const openProvider = async (provider, routes = {}, usage = []) => {
  resetModelPresets();
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.projects = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section: 'providers', arg: provider.id };
  state.providers = { items: [provider], status: 'ready', error: null };
  state.usage = usage;
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/providers': { data: [provider] },
    'GET /api/usage': { readings: usage },
    ...routes,
  });
  calls.length = 0;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => [...doc.querySelectorAll('button')].some((el) => el.textContent.trim() === 'Provider'), 'the provider dialog did not open');
  [...doc.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Provider').click();
  await until(() => {
    const el = doc.querySelector('[data-section="provider"]');
    return el && !el.className.includes('hidden');
  }, 'the Provider section did not open');
  return host;
};

const alertInputs = () => [...doc.querySelectorAll('[data-section="provider"] input[inputmode="decimal"]')];

test('the Balance alerts row loads the stored pair and sends it back', async () => {
  const provider = prov({ balanceThresholds: { warn: '5', bad: '1' } });
  const usage = [reading({ balance: balance() })];
  const host = await openProvider(provider, {}, usage);
  try {
    await until(() => doc.body.textContent.includes('Balance alerts'), 'the Balance alerts row did not render');
    const inputs = alertInputs();
    assert.equal(inputs.length, 2, 'expected the warn and bad inputs');
    // The DOM shim has no input.value property — Preact writes the value
    // attribute, which is what a test reads back.
    assert.equal(inputs[0].getAttribute('value'), '5');
    assert.equal(inputs[1].getAttribute('value'), '1');
    assert.equal(inputs[0].getAttribute('placeholder'), 'none');
    assert.equal(inputs[1].getAttribute('placeholder'), 'none');

    const put = [];
    mockApi({
      'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
      'GET /api/providers': { data: [provider] },
      'GET /api/usage': { readings: usage },
      'PUT /api/providers/or': (call) => { put.push(call.body); return [200, { ...provider, ...call.body, added: [], removed: [] }]; },
    });
    [...doc.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Save').click();
    await until(() => put.length === 1, 'the provider was not saved');
    assert.deepEqual(put[0].balanceThresholds, { warn: '5', bad: '1' });
    // Let the save tail finish — loadProviders and the close's
    // navigate/applyRoute — before the next test mounts, or its route
    // rewrite lands mid-mount and strips the dialog's arg.
    await sleep(100);
  } finally { render(null, host); host.remove(); }
});

test('saving with both fields empty sends the clear pair', async () => {
  const provider = prov();
  const usage = [reading({ balance: balance() })];
  const host = await openProvider(provider, {}, usage);
  try {
    await until(() => doc.body.textContent.includes('Balance alerts'), 'the Balance alerts row did not render');
    const put = [];
    mockApi({
      'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
      'GET /api/providers': { data: [provider] },
      'GET /api/usage': { readings: usage },
      'PUT /api/providers/or': (call) => { put.push(call.body); return [200, { ...provider, ...call.body, added: [], removed: [] }]; },
    });
    [...doc.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Save').click();
    await until(() => put.length === 1, 'the provider was not saved');
    assert.deepEqual(put[0].balanceThresholds, { warn: '', bad: '' });
    await sleep(100);
  } finally { render(null, host); host.remove(); }
});

test('a server 400 shows its detail text verbatim', async () => {
  const provider = prov();
  const usage = [reading({ balance: balance() })];
  const host = await openProvider(provider, {}, usage);
  try {
    await until(() => doc.body.textContent.includes('Balance alerts'), 'the Balance alerts row did not render');
    const inputs = alertInputs();
    setInput(inputs[0], '5');
    await sleep(20);
    mockApi({
      'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
      'GET /api/providers': { data: [provider] },
      'GET /api/usage': { readings: usage },
      'PUT /api/providers/or': [400, { code: 'invalid_provider', detail: 'invalid provider: set both warn and bad, or neither' }],
    });
    [...doc.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Save').click();
    await until(() => doc.body.textContent.includes('set both warn and bad, or neither'), 'the server detail did not render');
    assert.ok(doc.body.textContent.includes('invalid provider: set both warn and bad, or neither'), 'the detail text was not verbatim');
  } finally { render(null, host); host.remove(); }
});
