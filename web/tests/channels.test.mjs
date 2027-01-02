// Settings → Channels, WhatsApp: the read-only archive switch shows the stored
// document and writes only its own key, and the card header states the state
// the device reports. The header reads the polled status, never the settings
// draft, so the second test puts the draft and the status on opposite sides.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { state } from '../lib/store.js';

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
const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const button = (root, text) => [...root.querySelectorAll('button')].find((b) => b.textContent.includes(text));
// The DOM shim's selector parser splits on whitespace, so the QR image is
// found by its alt text, not an attribute selector.
const qrImg = (root) => [...root.querySelectorAll('img')].find((i) => i.getAttribute('alt') === 'WhatsApp pairing QR code');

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
    // Both selects share the one rule read, so the card offers one Retry.
    const waCard = [...host.querySelectorAll('section')].find((s) => s.querySelector('header')?.textContent.includes('WhatsApp'));
    const retries = [...waCard.querySelectorAll('button')].filter((b) => b.textContent.trim() === 'Retry');
    assert.equal(retries.length, 1, 'the card offered more than one retry');
    retries[0].click();
    await settle(() => host.textContent.includes('Steer trades isolation for speed'), 'the retry never loaded steer');
  } finally { render(null, host); }
});

// What goes back to the chat (ADR-0015 §9): final is the default and shows
// no warning; progress carries the reply-guard override note, and a pick
// writes only its own field.
// Both selects share one rule read, so each card asks once.
const repliesSelect = (root, channel) => [...root.querySelectorAll('select')]
  .find((el) => el.getAttribute('aria-label') === 'What goes back to the chat' && el.closest('section')?.textContent.includes(channel));

const ruleRoutes = (ruleFor = () => ({ intake: 'queue', replies: 'final' }), put = (call) => [200, { channel: call.url.split('/').pop(), unknownSender: 'refuse', ...call.body }]) => ({
  'PUT /api/contact-rules/': put,
  'GET /api/contact-rules/whatsapp': () => ({ channel: 'whatsapp', unknownSender: 'refuse', ...ruleFor('whatsapp') }),
  'GET /api/contact-rules/telegram': () => ({ channel: 'telegram', unknownSender: 'refuse', ...ruleFor('telegram') }),
  'PUT /api/channels/whatsapp/settings': (call) => [200, waSettings(call.body)],
  'GET /api/channels/whatsapp/settings': [200, waSettings()],
  'GET /api/channels/telegram/settings': [200, tgSettings],
  'GET /api/channels': { data: [waStatus(), tgStatus] },
});

test('the replies control defaults to final with no hint, one rule GET per card', async () => {
  mockApi(ruleRoutes());
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => repliesSelect(host, 'WhatsApp')?._slim?.data?.length > 0, 'the replies picker never loaded');
    assert.equal(host.textContent.includes('Progress is sent only when reply checks are off'), false, 'the hint showed for final');
    const labels = repliesSelect(host, 'WhatsApp')._slim.data.map((o) => o.text);
    assert.deepEqual(labels, ['Final reply only (default)', 'Progress and the final reply']);
    const gets = calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/contact-rules/'));
    assert.equal(gets.filter((c) => c.url === '/api/contact-rules/whatsapp').length, 1, 'the WhatsApp card fetched its rule more than once');
    assert.equal(gets.filter((c) => c.url === '/api/contact-rules/telegram').length, 1, 'the Telegram card fetched its rule more than once');
  } finally { render(null, host); }
});

test('progress shows the warning, and picking final writes only the replies field', async () => {
  mockApi(ruleRoutes((channel) => ({ intake: 'queue', replies: channel === 'whatsapp' ? 'progress' : 'final' })));
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => host.textContent.includes('Progress is sent only when reply checks are off'), 'the progress hint never rendered');
    await settle(() => repliesSelect(host, 'WhatsApp')._value === 'progress', 'the picker never took the stored value');
    repliesSelect(host, 'WhatsApp')._slim.events.afterChange([{ value: 'final' }]);
    await settle(() => calls.some((c) => c.method === 'PUT' && c.url === '/api/contact-rules/whatsapp'), 'the pick wrote nothing');
    const put = calls.find((c) => c.method === 'PUT' && c.url === '/api/contact-rules/whatsapp');
    assert.deepEqual(put.body, { replies: 'final' }, `the write carries more than replies: ${JSON.stringify(put.body)}`);
    await settle(() => !host.textContent.includes('Progress is sent only when reply checks are off'), 'the hint outlived the answered value');
  } finally { render(null, host); }
});

// Each note sits under the select it explains: the steer warning between
// the intake and replies selects, the replies warning after the replies one.
test('each rule note renders under its own select', async () => {
  mockApi(ruleRoutes(() => ({ intake: 'steer', replies: 'progress' })));
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => repliesSelect(host, 'WhatsApp')?._slim?.data?.length > 0, 'the replies picker never loaded');
    const waCard = [...host.querySelectorAll('section')].find((s) => s.querySelector('header')?.textContent.includes('WhatsApp'));
    const paras = [...waCard.querySelectorAll('p')];
    const warning = paras.find((p) => p.textContent.includes('Steer trades isolation for speed'));
    const hint = paras.find((p) => p.textContent.includes('Progress is sent only when reply checks are off'));
    assert.equal(hint?.hasAttribute('data-replies-warning'), true, 'the replies note lost its marker');
    assert.equal(hint?.getAttribute('role'), 'note');
    assert.ok(warning && hint, 'the notes never rendered');
    const pos = (el) => {
      let i = 0, found = -1;
      const walk = (n) => { for (const c of n.children || []) { i++; if (c === el) found = i; walk(c); } };
      walk(host);
      return found;
    };
    const intake = pos(intakeSelect(host, 'WhatsApp'));
    const warn = pos(warning);
    const replies = pos(repliesSelect(host, 'WhatsApp'));
    const note = pos(hint);
    assert.ok(intake > 0 && intake < warn && warn < replies && replies < note,
      `document order wrong: intake=${intake} warning=${warn} replies=${replies} hint=${note}`);
  } finally { render(null, host); }
});

// Phone-number pairing (#62): the card offers a method choice beside the
// QR, the number form keeps its draft on a refusal, and the issued code is
// rendered from the polled status — server-owned, so a reload resyncs.
const waIdle = (over = {}) => waStatus({ pairPhone: true, ...over });
const waPhonePairing = (code, over = {}) => waStatus({ pairPhone: true, state: 'pairing', hasQr: true, pairing: { method: 'phone', ...(code ? { code } : {}) }, ...over });
const pairSettings = {
  'PUT /api/channels/whatsapp/settings': (call) => [200, waSettings(call.body)],
  'GET /api/channels/whatsapp/settings': [200, waSettings()],
  'GET /api/channels/telegram/settings': [200, tgSettings],
};

test('phone pairing: method choice, number form, and the server-issued code', async () => {
  let phase = 'idle';
  let posted = null;
  mockApi({
    ...pairSettings,
    'POST /api/channels/whatsapp/pair-phone': (call) => {
      posted = call.body;
      phase = 'phone';
      return [200, waPhonePairing('ABCD-EFGH')];
    },
    'GET /api/channels': () => ({ data: [phase === 'phone' ? waPhonePairing('ABCD-EFGH') : waIdle(), tgStatus] }),
  });
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => button(host, 'Pair with phone number'), 'the method choice never rendered');
    assert.ok(button(host, 'Pair with QR code'), 'the QR option disappeared');
    button(host, 'Pair with phone number').click();
    await settle(() => host.querySelector('input[type="tel"]'), 'the phone form never opened');
    const input = host.querySelector('input[type="tel"]');
    input.value = '+62 812-3456-7890';
    fire(input, 'input');
    await sleep(10);
    button(host, 'Get code').click();
    await settle(() => posted !== null, 'the pair-phone call never fired');
    assert.deepEqual(posted, { phone: '+62 812-3456-7890' });
    await settle(() => host.textContent.includes('ABCD-EFGH'), 'the issued code never rendered');
    assert.equal(qrImg(host), undefined, 'the QR must yield to the code');
    assert.equal(host.querySelector('input[type="tel"]'), null, 'the form must yield to the code');
  } finally { render(null, host); }
});

test('a reload resyncs to the live phone-pairing code from status alone', async () => {
  mockApi({
    ...pairSettings,
    'GET /api/channels': { data: [waPhonePairing('WXYZ-9876'), tgStatus] },
  });
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => host.textContent.includes('WXYZ-9876'), 'the code never rendered from status');
    assert.ok(host.textContent.includes('Link with phone number'), 'the entry instructions are missing');
    assert.equal(host.querySelector('input[type="tel"]'), null, 'no form while a code is live');
  } finally { render(null, host); }
});

test('an in-flight phone request shows progress, not a form or a code', async () => {
  mockApi({
    ...pairSettings,
    'GET /api/channels': { data: [waPhonePairing(null), tgStatus] },
  });
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => host.textContent.includes('Contacting WhatsApp'), 'the in-flight state never rendered');
    assert.equal(host.querySelector('input[type="tel"]'), null);
  } finally { render(null, host); }
});

test('cancel abandons the phone attempt and the QR view returns', async () => {
  let phase = 'phone';
  let deleted = false;
  mockApi({
    ...pairSettings,
    'DELETE /api/channels/whatsapp/pair-phone': () => {
      deleted = true;
      phase = 'qr';
      return [200, waStatus({ pairPhone: true, state: 'pairing', hasQr: true, pairing: { method: 'qr' } })];
    },
    'GET /api/channels': () => ({ data: [phase === 'phone' ? waPhonePairing('ABCD-EFGH') : waStatus({ pairPhone: true, state: 'pairing', hasQr: true, pairing: { method: 'qr' } }), tgStatus] }),
  });
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => host.textContent.includes('ABCD-EFGH'), 'the code never rendered');
    button(host, 'Cancel').click();
    await settle(() => deleted, 'the cancel call never fired');
    await settle(() => qrImg(host) !== undefined, 'the QR never came back');
    assert.equal(host.textContent.includes('ABCD-EFGH'), false, 'the cancelled code must be gone');
  } finally { render(null, host); }
});

test('a refused number keeps the draft', async () => {
  mockApi({
    ...pairSettings,
    'POST /api/channels/whatsapp/pair-phone': [400, { code: 'invalid_argument', detail: 'phone must be international digits' }],
    'GET /api/channels': { data: [waIdle(), tgStatus] },
  });
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => button(host, 'Pair with phone number'), 'the method choice never rendered');
    button(host, 'Pair with phone number').click();
    await settle(() => host.querySelector('input[type="tel"]'), 'the phone form never opened');
    const input = host.querySelector('input[type="tel"]');
    input.value = '081234567890';
    fire(input, 'input');
    await sleep(10);
    button(host, 'Get code').click();
    await settle(() => calls.some((c) => c.method === 'POST' && c.url.endsWith('/pair-phone')), 'the pair-phone call never fired');
    await settle(() => host.querySelector('input[type="tel"]')?.value === '081234567890', 'the draft was not kept');
  } finally { render(null, host); }
});

test('the phone option appears only when the status offers it, and the QR stays', async () => {
  mockApi({
    ...pairSettings,
    'GET /api/channels': { data: [waStatus({ state: 'pairing', hasQr: true, pairing: { method: 'qr' } }), tgStatus] },
  });
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => qrImg(host) !== undefined, 'the QR never rendered');
    assert.equal(button(host, 'Pair with phone number'), undefined, 'a channel without the capability must not offer it');
    assert.equal(button(host, 'Link with phone number instead'), undefined);
  } finally { render(null, host); }
});

// Unlinking states what is forgotten with it: each confirm names the
// unconfigured records and archived chats that go, and the configured ones
// that stay.
test('the unlink and token-removal confirms state what is forgotten', async () => {
  mockApi({
    'GET /api/channels/whatsapp/settings': [200, waSettings()],
    'GET /api/channels/telegram/settings': [200, { ...tgSettings, tokenSet: true, enabled: true }],
    'GET /api/channels': { data: [waStatus({ account: '62812@s.whatsapp.net' }), tgStatus] },
  });
  const host = mount(html`<${Channels} />`);
  try {
    await settle(() => button(host, 'Unlink'), 'the Unlink button never rendered');
    button(host, 'Unlink').click();
    await settle(() => state.confirm, 'the unlink confirm never opened');
    assert.match(state.confirm.body, /Contacts and groups you never configured on WhatsApp are forgotten, with their archived chats; the ones you configured stay\./);
    state.confirm.resolve(false);

    await settle(() => button(host, 'Remove'), 'the Remove button never rendered');
    button(host, 'Remove').click();
    await settle(() => state.confirm?.title === 'Remove the bot token?', 'the token confirm never opened');
    assert.match(state.confirm.body, /People and groups you never configured on Telegram are forgotten, with their archived chats; the ones you configured stay\./);
    state.confirm.resolve(false);
  } finally { render(null, host); state.confirm?.resolve(false); }
});
