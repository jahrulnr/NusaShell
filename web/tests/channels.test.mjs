// Settings → Channels, WhatsApp: the read-only archive switch shows the stored
// document and writes only its own key, and the card header states the state
// the device reports. The header reads the polled status, never the settings
// draft, so the second test puts the draft and the status on opposite sides.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { Channels } = await import('../components/channels.js');

const waSettings = (over = {}) => ({
  enabled: true, ingestOnly: false, groupPolicy: 'mention',
  readReceipts: true, sendTyping: true, retentionDays: 0, sendPacing: 5, queueCap: 20, ...over,
});
const tgSettings = {
  enabled: false, tokenSet: false, botUsername: '', groupPolicy: 'mention',
};
const waStatus = (over = {}) => ({ name: 'whatsapp', label: 'WhatsApp', enabled: true, connected: false, state: 'offline', ...over });
const tgStatus = { name: 'telegram', label: 'Telegram', enabled: false, connected: false, state: 'unpaired' };

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
// The page polls its status list, so a test waits for the screen state it
// asserts, bounded, instead of for a number of milliseconds.
const settle = async (ready, what) => {
  for (let i = 0; i < 100 && !ready(); i++) await sleep(10);
  assert.ok(ready(), what);
};
const readOnlySwitch = (root) => [...root.querySelectorAll('[role="switch"]')]
  .find((el) => el.getAttribute('aria-label') === 'Read-only archive');
const whatsappHeader = (root) => [...root.querySelectorAll('section')]
  .map((s) => s.querySelector('header'))
  .find((h) => h?.textContent.includes('WhatsApp'));

test('the read-only switch shows the stored document and writes only its own key', async () => {
  mockApi({
    // The specific routes come first: the mock matches by prefix, in order.
    'PUT /api/channels/whatsapp/settings': (call) => [200, waSettings({ ingestOnly: call.body.ingestOnly })],
    'GET /api/channels/whatsapp/settings': [200, waSettings()],
    'GET /api/channels/telegram/settings': [200, tgSettings],
    'GET /api/channels': { data: [waStatus(), tgStatus] },
  });
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => readOnlySwitch(host), 'the read-only switch never rendered');
    assert.equal(readOnlySwitch(host).getAttribute('aria-checked'), 'false', 'the switch does not show the stored document');
    readOnlySwitch(host).click();
    await settle(() => calls.some((c) => c.method === 'PUT'), 'the switch did not write');
    const put = calls.find((c) => c.method === 'PUT');
    assert.equal(put.url, '/api/channels/whatsapp/settings');
    assert.deepEqual(put.body, { ingestOnly: true }, 'the write carries more than the read-only key');
    await settle(() => readOnlySwitch(host).getAttribute('aria-checked') === 'true', 'the switch did not take the answered document');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('the card header names the read-only state the server reports, not the settings draft', async () => {
  const cases = [
    { draft: false, reported: true, want: true, why: 'the draft is off but the device is read-only' },
    { draft: true, reported: undefined, want: false, why: 'the draft is on but the device reports no read-only state' },
  ];
  for (const c of cases) {
    mockApi({
      'GET /api/channels/whatsapp/settings': [200, waSettings({ ingestOnly: c.draft })],
      'GET /api/channels/telegram/settings': [200, tgSettings],
      'GET /api/channels': { data: [waStatus({ ingestOnly: c.reported }), tgStatus] },
    });
    const host = mount(html`<${Channels} />`);
    try {
      await settle(() => whatsappHeader(host), 'the WhatsApp card never rendered');
      assert.equal(whatsappHeader(host).textContent.includes('read-only'), c.want, c.why);
    } finally {
      render(null, host);
      host.remove();
    }
  }
});

// Chat intake (ADR-0015 §7): the card shows the server's rule, warns when
// steer is chosen, and writes only the field it changed.
const intakeSelect = (root, channel) => [...root.querySelectorAll('select')]
  .find((el) => el.getAttribute('aria-label') === 'When a message arrives mid-turn' && el.closest('section')?.textContent.includes(channel));

const intakeRoutes = (intakeFor = () => 'queue', put = (call) => [200, { channel: 'whatsapp', unknownSender: 'refuse', intake: call.body.intake }]) => ({
  'PUT /api/contact-rules/': put,
  'GET /api/contact-rules/whatsapp': () => ({ channel: 'whatsapp', unknownSender: 'refuse', intake: intakeFor('whatsapp') }),
  'GET /api/contact-rules/telegram': () => ({ channel: 'telegram', unknownSender: 'refuse', intake: intakeFor('telegram') }),
  'PUT /api/channels/whatsapp/settings': (call) => [200, waSettings(call.body)],
  'GET /api/channels/whatsapp/settings': [200, waSettings()],
  'GET /api/channels/telegram/settings': [200, tgSettings],
  'GET /api/channels': { data: [waStatus(), tgStatus] },
});

test('the intake control shows queue by default and no warning', async () => {
  mockApi(intakeRoutes());
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => intakeSelect(host, 'WhatsApp'), 'the intake control never rendered');
    // The picker's options arrive with the Select's resync, one render later.
    await settle(() => intakeSelect(host, 'WhatsApp')?._slim?.data?.length > 0, 'the intake picker never loaded its options');
    assert.equal(intakeSelect(host, 'WhatsApp')._slim.data[0].value !== '', true, 'the picker has no options');
    assert.equal(host.textContent.includes('Steer trades isolation for speed'), false, 'the warning showed for queue');
    const labels = intakeSelect(host, 'WhatsApp')._slim.data.map((o) => o.text);
    assert.deepEqual(labels, ['Queue — each message waits its turn (default)', 'Steer — join the running turn']);
  } finally { render(null, host); }
});

test('steer shows the trade-off, and a pick writes only the intake field', async () => {
  mockApi(intakeRoutes((channel) => (channel === 'whatsapp' ? 'steer' : 'queue')));
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => intakeSelect(host, 'WhatsApp')?._slim, 'the intake control never mounted');
    await settle(() => host.textContent.includes('Steer trades isolation for speed'), 'the warning never rendered');
    assert.equal(host.textContent.includes('one reply may answer several people at once'), true);

    // The Telegram card starts at queue: no warning of its own.
    const telegram = intakeSelect(host, 'Telegram');
    assert.ok(telegram, 'the Telegram card lost its intake control');
    // Wait for the picker to carry the server's value: its change handler
    // ignores a pick equal to what it already shows.
    await settle(() => intakeSelect(host, 'WhatsApp')._value === 'steer', 'the picker never took the stored value');
    intakeSelect(host, 'WhatsApp')._slim.events.afterChange([{ value: 'queue' }]);
    await settle(() => calls.some((c) => c.method === 'PUT' && c.url.startsWith('/api/contact-rules/')), 'the pick wrote nothing');
    const put = calls.find((c) => c.method === 'PUT' && c.url.startsWith('/api/contact-rules/'));
    assert.equal(put.url, '/api/contact-rules/whatsapp');
    assert.deepEqual(put.body, { intake: 'queue' }, `the write carries more than intake: ${JSON.stringify(put.body)}`);
    await settle(() => !host.textContent.includes('Steer trades isolation for speed'), 'the warning outlived the answered value');
  } finally { render(null, host); }
});

test('an unreadable intake rule says so inline and retries', async () => {
  let calls0 = 0;
  const routes = intakeRoutes();
  routes['GET /api/contact-rules/whatsapp'] = () => {
    calls0++;
    return calls0 === 1 ? [500, { code: 'internal', detail: 'boom' }] : { channel: 'whatsapp', unknownSender: 'refuse', intake: 'steer' };
  };
  mockApi(routes);
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => host.textContent.includes('boom'), 'the error never rendered');
    const retry = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Retry');
    assert.ok(retry, 'no retry offered');
    retry.click();
    await settle(() => host.textContent.includes('Steer trades isolation for speed'), 'the retry never loaded steer');
  } finally { render(null, host); }
});
