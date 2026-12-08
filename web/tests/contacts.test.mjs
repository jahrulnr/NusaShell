// Settings → Contacts: a sender turned away becomes a contact from its
// request with the address the server recorded; a WhatsApp phone number the
// owner types is sent as its JID; the owner's contact offers no Delete; and
// Dismiss forgets the request by channel and id.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { Contacts } = await import('../components/contacts.js');

const OWNER = { id: 'contact_owner', name: 'Owner', policy: 'owner', notes: '', identities: [{ channel: 'telegram', externalId: '520213916' }] };
const REQUEST = { channel: 'whatsapp', externalId: '123456789012345@lid', chatId: '', name: 'Budi', group: false, count: 2, lastAt: '2026-12-08T10:00:00Z' };

const fire = (el, type, props = {}) => {
  const e = new Ev(type, { bubbles: true });
  Object.assign(e, props);
  el.dispatchEvent(e);
  return e;
};
const byText = (root, tag, text) => [...root.querySelectorAll(tag)].find((el) => el.textContent.trim() === text);
const settle = async (ready, what) => {
  for (let i = 0; i < 100 && !ready(); i++) await sleep(10);
  assert.ok(ready(), what);
};
const mount = () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Contacts} />`, host);
  return host;
};

beforeEach(() => {
  doc.body.innerHTML = '';
  mockApi({
    'POST /api/contacts': (call) => [201, { id: 'contact_new', notes: '', ...call.body }],
    'GET /api/contacts': { items: [OWNER] },
    'GET /api/contact-groups': { items: [] },
    'GET /api/contact-requests': { items: [REQUEST] },
    'DELETE /api/contact-requests': [204, null],
    'GET /api/contact-suggestions': { items: [] },
    'GET /api/contact-rules/': (call) => ({ channel: call.url.split('/').pop(), unknownSender: 'refuse' }),
    'GET /api/access-policies': { items: [
      { id: 'owner', builtIn: true, rules: {} },
      { id: 'trusted', builtIn: true, rules: {} },
      { id: 'guest', builtIn: true, rules: {} },
      { id: 'blocked', builtIn: true, rules: {} },
      { id: 'docs-only', builtIn: false, rules: {} },
    ] },
  });
});

test('a turned-away sender becomes a contact with the address the server recorded', async () => {
  const host = mount();
  try {
    await settle(() => byText(host, 'button', 'Add contact'), 'the request never rendered');
    byText(host, 'button', 'Add contact').click();
    await settle(() => byText(host, 'button', 'Save'), 'the form never opened');
    byText(host, 'button', 'Save').click();
    await settle(() => calls.some((c) => c.method === 'POST'), 'Save did not create the contact');
    const post = calls.find((c) => c.method === 'POST');
    assert.equal(post.url, '/api/contacts');
    assert.deepEqual(post.body, { name: 'Budi', policy: 'trusted', notes: '', identities: [{ channel: 'whatsapp', externalId: '123456789012345@lid' }] });
  } finally {
    render(null, host);
  }
});

test('a WhatsApp number typed with punctuation is sent as its JID', async () => {
  const host = mount();
  try {
    await settle(() => byText(host, 'button', 'New contact'), 'the page never loaded');
    byText(host, 'button', 'New contact').click();
    await settle(() => host.querySelector('input[placeholder="Ana"]'), 'the form never opened');
    const name = host.querySelector('input[placeholder="Ana"]');
    name.value = 'Bos';
    fire(name, 'input');
    const address = [...host.querySelectorAll('input')].find((el) => (el.getAttribute('placeholder') || '').startsWith('+62'));
    address.value = '+62 812-3456-7890';
    fire(address, 'input');
    await sleep(0);
    byText(host, 'button', 'Add').click();
    await sleep(0);
    byText(host, 'button', 'Save').click();
    await settle(() => calls.some((c) => c.method === 'POST'), 'Save did not create the contact');
    assert.deepEqual(calls.find((c) => c.method === 'POST').body.identities, [{ channel: 'whatsapp', externalId: '6281234567890@s.whatsapp.net' }]);
  } finally {
    render(null, host);
  }
});

test('the owner contact opens without Delete', async () => {
  const host = mount();
  try {
    await settle(() => byText(host, 'span', 'Owner'), 'the owner never rendered');
    byText(host, 'span', 'Owner').closest('button').click();
    await settle(() => byText(host, 'button', 'Save'), 'the owner did not open');
    assert.equal(byText(host, 'button', 'Delete'), undefined, 'the owner can be deleted');
  } finally {
    render(null, host);
  }
});

test('Dismiss forgets the request by channel and id', async () => {
  const host = mount();
  try {
    await settle(() => byText(host, 'button', 'Dismiss'), 'the request never rendered');
    byText(host, 'button', 'Dismiss').click();
    await settle(() => calls.some((c) => c.method === 'DELETE'), 'Dismiss sent nothing');
    const del = calls.find((c) => c.method === 'DELETE');
    assert.equal(del.url, '/api/contact-requests?channel=whatsapp&externalId=123456789012345%40lid');
  } finally {
    render(null, host);
  }
});

test('a custom access policy is offered and posted', async () => {
  const host = mount();
  try {
    await settle(() => byText(host, 'button', 'New contact'), 'the page never loaded');
    byText(host, 'button', 'New contact').click();
    await settle(() => host.querySelector('select[aria-label="Policy"]')?._slim, 'the form never opened');
    const select = host.querySelector('select[aria-label="Policy"]');
    await settle(() => select._slim.data.some((o) => o.text === 'docs-only'), 'the custom policy never loaded');
    select._slim.events.afterChange([{ value: 'docs-only' }]);
    const name = host.querySelector('input[placeholder="Ana"]');
    name.value = 'Sari';
    fire(name, 'input');
    await sleep(0);
    byText(host, 'button', 'Save').click();
    await settle(() => calls.some((c) => c.method === 'POST'), 'Save did not create the contact');
    assert.equal(calls.find((c) => c.method === 'POST').body.policy, 'docs-only');
  } finally {
    render(null, host);
  }
});
