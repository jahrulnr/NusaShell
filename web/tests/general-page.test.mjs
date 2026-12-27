// Settings → General (#421): four tabs on one settings document, values with
// their unit, and number fields whose every step reaches the server once.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, Ev, installDOM } from './dom.mjs';
import { afterEach, beforeEach, mock, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render, useState } = await import('/vendor/preact/htm-preact.mjs');
const { emit, state } = await import('../lib/store.js');
const { durationIn, durationText, parseDuration } = await import('../lib/settings.js');
const { SettingsView, SettingField } = await import('../components/settings.js');
const { NumberField } = await import('../components/fields.js');
const { Channels } = await import('../components/channels.js');

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
let host;
const mount = (node) => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
};
const labelled = (tag, label) => [...doc.querySelectorAll(tag)].find((el) => el.getAttribute('aria-label') === label);
const button = (text) => [...doc.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const headings = () => [...doc.querySelectorAll('h2')].map((el) => el.textContent.trim());
const patches = () => calls.filter((c) => c.method === 'PATCH').map((c) => c.body.values);
const press = (el, key) => { const e = new Ev('keydown', { bubbles: true }); e.key = key; el.dispatchEvent(e); };
// The shim keeps an untouched value in the attribute, as markup does.
const valueOf = (label) => { const el = labelled('input', label); return el.value ?? el.getAttribute('value'); };
const type = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };

const DOC = {
  notifications: { desktop: 'on', sidekick: 'off' },
  conversation: {
    max_turn_steps: 512, slow_down: '0s', compact_budget_pct: 80, compact_keep_tail: 4, mailbox_cap: 128,
    prompt_cache_ttl: '', idle_compact: 'on', idle_compact_lead: '1m0s', idle_compact_min_tokens: 32000, cache_keep_alive: 'on', auto_continue: false,
  },
  agents: { idle_timeout: '5m0s' },
  service: { header_timeout: '2m0s', idle_timeout: '1m30s' },
  server: { port: 10994, bind: '127.0.0.1', hosts: ['127.0.0.1'], public_url: '' },
  log: { max_lines: 2000, max_files: 9 },
};
const NOTIFY = { enabled: true, available: true, backend: 'gdbus', sidekick: false, categories: [{ id: 'approval', on: true }] };
const api = (over = {}) => mockApi({
  'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
  'GET /api/settings': DOC,
  'GET /api/notifications': NOTIFY,
  ...over,
});
const openTab = (section) => { state.route = { view: 'settings', section }; emit(); };

beforeEach(() => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  // Without the IDL attribute Preact files the handler under 'Blur'.
  proto.onblur = null;
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.toasts = [];
  calls.length = 0;
});
afterEach(() => {
  if (host) render(null, host);
  host = null;
});

test('a server duration reads in the unit it is whole in, and goes back in it', () => {
  assert.deepEqual(durationIn('5m0s', 'm'), { n: 5, unit: 'm' });
  assert.deepEqual(durationIn('90s', 'm'), { n: 90, unit: 's' });
  assert.deepEqual(durationIn('1m30s', 's'), { n: 90, unit: 's' });
  assert.deepEqual(durationIn('1h0m0s', 'm'), { n: 60, unit: 'm' });
  assert.deepEqual(durationIn('0s', 'm'), { n: 0, unit: 'm' });
  assert.deepEqual(durationIn('1.5s', 's'), { n: 1500, unit: 'ms' });
  assert.equal(durationText(5, 'm'), '5m');
  assert.equal(parseDuration('500ms'), 500);
  for (const bad of ['', 'soon', '5', '5 minutes', '-5m', '5mx', undefined, null, 5]) {
    assert.equal(parseDuration(bad), null, `${bad} was read as a duration`);
  }
});

test('each tab shows its own settings, and switching reads the settings once', async () => {
  api();
  state.route = { view: 'settings', section: 'general' };
  mount(html`<${SettingsView} />`);
  await until(() => headings().includes('Appearance'), 'the first tab did not render');
  assert.deepEqual(headings(), ['Account', 'Appearance', 'Data'], 'the destructive section is not last, or a setting leaked in');

  // The header breadcrumb and the nav stay on General for every tab: the
  // page owns all four routes, so the document is read once and the name
  // never changes under the owner.
  const crumbStaysGeneral = () => {
    assert.deepEqual([...doc.querySelectorAll('h1')].map((el) => el.textContent), ['General']);
    const sel = [...doc.querySelectorAll('[role="tab"]')].find((el) => el.getAttribute('aria-selected') === 'true');
    assert.ok(sel, 'no tab is selected');
  };

  openTab('notifications');
  await until(() => labelled('button', 'Approval needed'), 'the events did not render');
  assert.deepEqual(headings(), ['Notify me about']);
  crumbStaysGeneral();

  openTab('conversation');
  await until(() => labelled('input', 'Max steps per turn'), 'the conversation settings did not render');
  assert.deepEqual(headings(), ['Turns', 'Context', 'Agents']);
  crumbStaysGeneral();

  openTab('server');
  await until(() => labelled('input', 'Port'), 'the server settings did not render');
  assert.deepEqual(headings(), ['Server']);
  crumbStaysGeneral();
  assert.equal([...doc.querySelectorAll('[role="tab"]')].find((el) => el.getAttribute('aria-selected') === 'true').textContent.trim(), 'Server');

  assert.equal(calls.filter((c) => c.method === 'GET' && c.url === '/api/settings').length, 1, 'a tab switch read the settings again');
});

test('Advanced starts closed, and opening it on one tab leaves the other closed', async () => {
  api();
  state.route = { view: 'settings', section: 'conversation' };
  mount(html`<${SettingsView} />`);
  await until(() => button('Advanced'), 'no Advanced on Conversation');
  assert.equal(labelled('input', 'Room queue size'), undefined, 'an advanced setting shows at once');
  button('Advanced').click();
  await until(() => labelled('input', 'Room queue size'), 'Advanced did not open');

  openTab('server');
  await until(() => labelled('input', 'Port'), 'the server settings did not render');
  assert.equal(button('Advanced').getAttribute('aria-expanded'), 'false', 'Advanced came over open from the other tab');
  assert.equal(labelled('input', 'First-byte timeout'), undefined);
});

test('events are switched off with the main switch, and a failed read offers one retry', async () => {
  api({ 'GET /api/settings': { ...DOC, notifications: { desktop: 'off', sidekick: 'off' } } });
  state.route = { view: 'settings', section: 'notifications' };
  mount(html`<${SettingsView} />`);
  await until(() => labelled('button', 'Approval needed'), 'the events did not render');
  assert.ok(labelled('button', 'Approval needed').hasAttribute('disabled'), 'an event can be switched while nothing notifies');
  assert.ok(!labelled('button', 'Desktop notifications').hasAttribute('disabled'));
  render(null, host);

  doc.body.textContent = '';
  api({ 'GET /api/notifications': [500, { code: 'internal', detail: 'the bus is gone' }] });
  mount(html`<${SettingsView} />`);
  await until(() => doc.querySelectorAll('[role="alert"]').length === 1, 'the failure was not shown once');
  assert.equal(doc.body.textContent.split('the bus is gone').length, 2, 'the reason is not shown exactly once');
  assert.ok(![...doc.querySelectorAll('section')].some((el) => (el.className || '').includes('opacity-50')), 'the retry is dimmed');
});

const idleField = { key: 'agents.idle_timeout', label: 'Stop idle agents after', type: 'duration', unit: 'm', min: 1 };
// A page keeps the document a write answers with, as General does.
function IdleAgents({ start }) {
  const [value, setValue] = useState(start);
  return html`<${SettingField} field=${idleField} value=${value} onSaved=${(d) => setValue(d.agents.idle_timeout)} />`;
}

test('a duration shows its unit, saves in the server’s form, and says so', async () => {
  mockApi({ 'PATCH /api/settings': [200, { agents: { idle_timeout: '6m0s' } }] });
  mount(html`<${IdleAgents} start="5m0s" />`);
  const input = labelled('input', idleField.label);
  assert.equal(input.getAttribute('value'), '5');
  assert.ok(doc.body.textContent.includes('minutes'));
  labelled('button', 'Increase ' + idleField.label).click();
  await until(() => patches().length === 1, 'the step was not saved');
  assert.deepEqual(patches()[0], { 'agents.idle_timeout': '6m' });
  await until(() => doc.body.textContent.includes('Saved'), 'the save was not confirmed');
  await sleep(700);
  assert.equal(patches().length, 1, 'the server’s own spelling was written back');
  assert.equal(valueOf(idleField.label), '6');
});

test('a value the unit cannot hold whole shows in the smaller one, with its bounds', async () => {
  mockApi({ 'PATCH /api/settings': [200, { agents: { idle_timeout: '1m0s' } }] });
  mount(html`<${IdleAgents} start="1m30s" />`);
  assert.equal(labelled('input', idleField.label).getAttribute('value'), '90');
  assert.ok(doc.body.textContent.includes('seconds'));
  // One step is still a minute, and a minute is still the least.
  labelled('button', 'Decrease ' + idleField.label).click();
  await until(() => patches().length === 1, 'the step was not saved');
  assert.deepEqual(patches()[0], { 'agents.idle_timeout': '60s' });
});

test('a step made while the last one is being saved is saved after it', async () => {
  const release = [];
  mockApi({
    'PATCH /api/settings': async (call) => {
      await new Promise((resolve) => { release.push(resolve); });
      return [200, { agents: { idle_timeout: call.body.values['agents.idle_timeout'] + '0s' } }];
    },
  });
  mount(html`<${IdleAgents} start="5m0s" />`);
  const up = () => labelled('button', 'Increase ' + idleField.label).click();
  const shown = () => valueOf(idleField.label);
  up();
  await until(() => release.length === 1, 'the first step was not sent');
  up();
  await sleep(700);
  assert.equal(patches().length, 1, 'two writes ran at once');
  release[0]();
  await until(() => release.length === 2, 'the second step was lost');
  assert.equal(shown(), '7', 'the earlier answer took the second step back');
  release[1]();
  await until(() => doc.body.textContent.includes('Saved'), 'the second save never settled');
  assert.deepEqual(patches(), [{ 'agents.idle_timeout': '6m' }, { 'agents.idle_timeout': '7m' }]);
  assert.equal(shown(), '7');
});

test('a refused number says why and keeps what was typed', async () => {
  mockApi({ 'PATCH /api/settings': [400, { code: 'invalid_argument', detail: 'at least 1m0s, got 0s' }] });
  mount(html`<${IdleAgents} start="5m0s" />`);
  await sleep(10);
  const input = labelled('input', idleField.label);
  type(input, '3');
  press(input, 'Enter');
  await until(() => doc.body.textContent.includes('at least 1m0s, got 0s'), 'the refusal was not shown');
  assert.deepEqual(patches(), [{ 'agents.idle_timeout': '3m' }], 'Enter saved the number shown before it');
  assert.equal(valueOf(idleField.label), '3');
});

test('the − and + of a Channels number save the setting', async () => {
  const wa = { enabled: true, ingestOnly: false, groupPolicy: 'mention', readReceipts: true, sendTyping: true, retentionDays: 0, sendPacing: 5, queueCap: 20 };
  mockApi({
    'PUT /api/channels/whatsapp/settings': (call) => [200, { ...wa, ...call.body }],
    'GET /api/channels/whatsapp/settings': [200, wa],
    'GET /api/channels/telegram/settings': [200, { enabled: false, tokenSet: false, groupPolicy: 'mention' }],
    'GET /api/channels': { data: [{ name: 'whatsapp', label: 'WhatsApp', enabled: true, state: 'offline' }] },
    'GET /api/settings': { chats: { workspace: '' } },
  });
  mount(html`<${Channels} />`);
  const gap = 'Gap between two messages to one chat';
  await until(() => labelled('input', gap), 'the number did not render');
  labelled('button', 'Increase ' + gap).click();
  await until(() => calls.some((c) => c.method === 'PUT'), 'the step was not saved');
  assert.deepEqual(calls.find((c) => c.method === 'PUT').body, { sendPacing: 6 });
});

// NumberField alone, on a clock the test moves by hand.
const field = (props) => {
  const sent = [];
  mount(html`<${NumberField} label="N" value=${5} onCommit=${(n) => sent.push(n)} ...${props} />`);
  return { sent, input: labelled('input', 'N'), up: labelled('button', 'Increase N'), down: labelled('button', 'Decrease N') };
};

test('quick steps save once with the last value, within the bounds', (t) => {
  t.after(() => mock.timers.reset());
  const { sent, input, up } = field({ step: 10, max: 30 });
  mock.timers.enable({ apis: ['setTimeout'] });
  up.click();
  up.click();
  press(input, 'ArrowUp');
  mock.timers.tick(599);
  assert.deepEqual(sent, [], 'it saved between two clicks');
  mock.timers.tick(1);
  assert.deepEqual(sent, [30], 'the steps were not saved once, at the most');
  mock.timers.tick(5000);
  assert.deepEqual(sent, [30]);
});

test('a waiting step is saved when the page is left, and dropped by Escape', async (t) => {
  t.after(() => mock.timers.reset());
  let f = field();
  await sleep(10); // the effect that saves on leaving is in place after a render
  mock.timers.enable({ apis: ['setTimeout'] });
  f.up.click();
  render(null, host);
  assert.deepEqual(f.sent, [6], 'leaving the page lost the step');

  mock.timers.reset();
  f = field();
  mock.timers.enable({ apis: ['setTimeout'] });
  f.up.click();
  press(f.input, 'Escape');
  mock.timers.tick(1000);
  assert.deepEqual(f.sent, [], 'Escape did not take the step back');
});

test('one Enter is one save, also when leaving the box fires a blur', () => {
  const { sent, input } = field();
  input.blur = () => input.dispatchEvent(new Ev('blur'));
  type(input, '8');
  press(input, 'Enter');
  assert.deepEqual(sent, [8]);
});

test('a field that only reports changes still does, once per step', () => {
  const seen = [];
  mount(html`<${NumberField} label="N" value=${5} max=${59} onChange=${(n) => seen.push(n)} />`);
  labelled('button', 'Increase N').click();
  assert.deepEqual(seen, [6]);
});

test('the prompt cache select writes the picked option and the empty one', async () => {
  api({
    'PATCH /api/settings': (call) => [200, { ...DOC,
      conversation: { ...DOC.conversation, prompt_cache_ttl: call.body.values['conversation.prompt_cache_ttl'] } }],
  });
  state.route = { view: 'settings', section: 'conversation' };
  mount(html`<${SettingsView} />`);
  await until(() => { const s = labelled('select', 'Prompt cache'); return s && s._slim; }, 'the prompt cache select did not mount');
  const sel = labelled('select', 'Prompt cache');
  sel._slim.events.afterChange([{ value: '5m' }]);
  await until(() => patches().length === 1, 'the pick was not saved');
  assert.deepEqual(patches()[0], { 'conversation.prompt_cache_ttl': '5m' });
  await until(() => doc.body.textContent.includes('Saved'), 'the save was not confirmed');
  sel._slim.events.afterChange([{ value: '' }]);
  await until(() => patches().length === 2, 'the empty pick was not saved');
  assert.deepEqual(patches()[1], { 'conversation.prompt_cache_ttl': '' });
});

test('a step then a blur saves once, at once', async (t) => {
  t.after(() => mock.timers.reset());
  const { sent, input, up } = field();
  mock.timers.enable({ apis: ['setTimeout'] });
  up.click();
  await sleep(10); // the stepped draft has rendered into the box
  // The shim keeps value in the attribute; a browser mirrors it on the node.
  input.value = input.getAttribute('value');
  input.dispatchEvent(new Ev('blur'));
  assert.deepEqual(sent, [6], 'the blur did not save the step at once');
  mock.timers.tick(2000);
  assert.deepEqual(sent, [6], 'the cancelled wait still saved');
});

