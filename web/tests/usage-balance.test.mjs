// Balance readings: the money chip's display text and tone colour, the
// tooltip's balance/spend line, the ring rules for billing readings (no
// ring without windows, dashed ring when unreadable), and the provider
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

// ---------- chip text ----------

test('chip text follows the display money rules', async () => {
  const cases = [
    ['4.21', 'USD', '$4.2'],
    ['12.00', 'CNY', '¥12'],
    ['1234.5', 'USD', '$1.2k'],
    ['-0.50', 'USD', '-$0.5'],
    ['5', 'EUR', 'EUR 5'],
  ];
  const host = await draw(cases.map(([amount, currency], i) => reading({
    id: 'p' + i, balance: balance({ amount, currency }),
  })));
  try {
    const chips = [...host.querySelectorAll('[data-balance-chip]')];
    assert.equal(chips.length, cases.length);
    cases.forEach(([, , want], i) => assert.equal(chips[i].textContent, want));
  } finally { render(null, host); host.remove(); }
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

test('chip colour is the server tone verbatim, neutral included', async () => {
  const host = await draw([
    reading({ id: 'w', balance: balance({ tone: 'warn' }) }),
    reading({ id: 'b', balance: balance({ tone: 'bad' }) }),
    reading({ id: 'n', balance: balance({ amount: '0', tone: 'neutral' }) }),
  ]);
  try {
    const byId = Object.fromEntries([...host.querySelectorAll('[data-balance-chip]')].map((el) => [el.closest('button').dataset.usageSubject, el]));
    assert.equal(byId['provider:w'].style.color, 'var(--warn)');
    assert.equal(byId['provider:w'].dataset.balanceTone, 'warn');
    assert.equal(byId['provider:b'].style.color, 'var(--bad)');
    assert.equal(byId['provider:n'].style.color, 'var(--muted)');
    assert.equal(byId['provider:n'].dataset.balanceTone, 'neutral');
    assert.equal(byId['provider:n'].textContent, '$0');
  } finally { render(null, host); host.remove(); }
});

// ---------- ring rules ----------

test('a balance reading with no windows renders no ring and the chip', async () => {
  const host = await draw([reading({ balance: balance({ tone: 'warn' }) })]);
  try {
    const button = host.querySelector('button');
    assert.equal(host.querySelectorAll('circle').length, 0, 'no ring circles for a balance reading');
    assert.equal(host.querySelector('[data-ring-tone]'), null);
    assert.ok(host.querySelector('[data-balance-chip]'), 'the chip is missing');
    assert.equal(button.dataset.tip.split('\n')[1], 'Balance $4.21');
  } finally { render(null, host); host.remove(); }
});

test('a key-limit reading keeps its ring and gains the chip', async () => {
  const host = await draw([reading({
    balance: balance({ tone: 'bad' }),
    primary: { label: '', usedPercent: 42, windowMinutes: 300, resetsAt: null },
  })]);
  try {
    assert.ok(host.querySelector('[data-ring-tone]'), 'the window ring is missing');
    const chip = host.querySelector('[data-balance-chip]');
    assert.ok(chip, 'the chip is missing on a key-limit reading');
    assert.equal(chip.dataset.balanceTone, 'bad');
  } finally { render(null, host); host.remove(); }
});

test('an unreadable reading draws the dashed ring and the error dot', async () => {
  const host = await draw([
    reading({ id: 'dead', readAt: null, error: 'sign-in expired or refused' }),
    reading({ id: 'quiet', readAt: null, error: '' }),
    reading({ id: 'win', primary: { label: '', usedPercent: 10, windowMinutes: 300, resetsAt: null } }),
  ]);
  try {
    const dead = host.querySelector('[data-usage-subject="provider:dead"]');
    const deadCircles = [...dead.querySelectorAll('circle')];
    assert.equal(deadCircles.length, 1, 'the unreadable ring is not a single circle');
    assert.equal(deadCircles[0].getAttribute('stroke-dasharray'), '3 3', 'the dashed ring is missing');
    assert.equal(deadCircles[0].getAttribute('stroke'), 'var(--faint)');
    assert.ok(dead.querySelector('[data-error-dot]'), 'the error dot is missing');
    const quiet = host.querySelector('[data-usage-subject="provider:quiet"]');
    assert.ok(![...quiet.querySelectorAll('circle')].some((c) => c.getAttribute('stroke-dasharray') === '3 3'), 'no-error reading drew a dashed ring');
    assert.equal(quiet.querySelector('[data-error-dot]'), null, 'no-error reading drew a dot');
    const win = host.querySelector('[data-usage-subject="provider:win"]');
    assert.ok(![...win.querySelectorAll('circle')].some((c) => c.getAttribute('stroke-dasharray') === '3 3'), 'a window reading drew a dashed ring');
  } finally { render(null, host); host.remove(); }
});

test('a spend-only reading renders no ring and no chip, spend in the tooltip', async () => {
  const host = await draw([reading({ spend: spend() })]);
  try {
    const button = host.querySelector('button');
    assert.equal(host.querySelectorAll('circle').length, 0, 'a spend-only reading drew a ring');
    assert.equal(host.querySelector('[data-balance-chip]'), null, 'a spend-only reading drew a chip');
    assert.ok(button.dataset.tip.includes('today $0.30 · this month $12.00'), 'the tooltip lost the spend line');
    assert.ok(!button.dataset.tip.includes('Balance'), 'the tooltip gained a balance line');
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
    // Let the save tail finish — loadProviders, the toast, and the close's
    // navigate/applyRoute — before the next test mounts, or its route
    // rewrite lands mid-mount and strips the dialog's arg.
    await until(() => state.toasts.some((t) => t.message.startsWith('Saved')), 'the save toast never showed');
    await sleep(30);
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
    await until(() => state.toasts.some((t) => t.message.startsWith('Saved')), 'the save toast never showed');
    await sleep(30);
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
