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
  enabled: true, ingestOnly: false, allowedNumbers: [], allowedGroups: [], ownerNumber: '', groupPolicy: 'mention',
  readReceipts: true, sendTyping: true, retentionDays: 0, sendPacing: 5, queueCap: 20, ...over,
});
const tgSettings = {
  enabled: false, tokenSet: false, botUsername: '', allowedUserIds: [], allowedGroupIds: [], ownerUserId: '', groupPolicy: 'mention',
};
const waStatus = (over = {}) => ({ name: 'whatsapp', label: 'WhatsApp', enabled: true, connected: false, state: 'offline', blocked: [], ...over });
const tgStatus = { name: 'telegram', label: 'Telegram', enabled: false, connected: false, state: 'unpaired', blocked: [] };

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
