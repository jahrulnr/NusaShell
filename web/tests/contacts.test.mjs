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

// guardDecisionsReply answers GET /api/guard-decisions; tests reassign
// it to script rows, failures, and paging.
let guardDecisionsReply = () => ({ decisions: [] });
let contactGroupsFixture = [];

beforeEach(() => {
  doc.body.innerHTML = '';
  guardDecisionsReply = () => ({ decisions: [] });
  contactGroupsFixture = [];
  mockApi({
    'POST /api/contacts': (call) => [201, { id: 'contact_new', notes: '', ...call.body }],
    'PATCH /api/contacts/': (call) => [200, call.body],
    'GET /api/contacts': { items: [OWNER] },
    'GET /api/contact-groups': () => ({ items: contactGroupsFixture }),
    'GET /api/contact-requests': { items: [REQUEST] },
    'DELETE /api/contact-requests': [204, null],
    'GET /api/contact-suggestions': { items: [] },
    'GET /api/contact-rules/': (call) => ({ channel: call.url.split('/').pop(), unknownSender: 'refuse' }),
    'GET /api/agents': { data: [{ id: 'claude', name: 'Claude' }] },
    'GET /api/providers': { data: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'auto', name: 'Auto' }] }] },
    'GET /api/settings': { models: { guard: { provider: '', model: '' } } },
    'GET /api/guard-decisions': (call) => guardDecisionsReply(call),
    'PUT /api/access-policies/': (call) => [200, call.body],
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
    assert.deepEqual(post.body, { name: 'Budi', policy: 'trusted', notes: '', brief: '', model: {}, identities: [{ channel: 'whatsapp', externalId: '123456789012345@lid' }] });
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

test('the contact form carries a persona brief and a model pick into the save', async () => {
  const host = mount();
  try {
    await settle(() => byText(host, 'span', 'Owner'), 'the owner never rendered');
    byText(host, 'span', 'Owner').closest('button').click();
    const personaField = () => [...host.querySelectorAll('textarea')].find((el) => (el.getAttribute('placeholder') || '').includes('formal Indonesian'));
    await settle(personaField, 'the persona field never rendered');
    assert.ok(byText(host, 'span', 'Model'), 'the model picker never rendered');
    const brief = personaField();
    brief.value = 'my manager; formal Indonesian';
    fire(brief, 'input');
    await sleep(0);
    byText(host, 'button', 'Save').click();
    await settle(() => calls.some((c) => c.method === 'PATCH'), 'Save did not patch the contact');
    const patch = calls.find((c) => c.method === 'PATCH');
    assert.equal(patch.body.brief, 'my manager; formal Indonesian');
    assert.deepEqual(patch.body.model, {});
  } finally {
    render(null, host);
  }
});

const switchEl = (root, label) => [...root.querySelectorAll('button')].find((el) => el.getAttribute('role') === 'switch' && (el.getAttribute('aria-label') || '') === label);

test('a new custom policy defaults every guard checkpoint on', async () => {
  const host = mount();
  try {
    await settle(() => byText(host, 'button', 'New policy'), 'the policies section never rendered');
    byText(host, 'button', 'New policy').click();
    const idField = () => [...host.querySelectorAll('input')].find((el) => (el.getAttribute('placeholder') || '').includes('family'));
    await settle(idField, 'the policy form never opened');
    for (const label of ['Check messages', 'Check sensitive tool calls', 'Check replies']) {
      const sw = switchEl(host, label);
      assert.ok(sw, `toggle ${label} missing`);
      assert.equal(sw.getAttribute('aria-checked'), 'true', `${label} default`);
    }
    const pid = idField();
    pid.value = 'family';
    fire(pid, 'input');
    await sleep(0);
    byText(host, 'button', 'Save').click();
    await settle(() => calls.some((c) => c.method === 'PUT' && c.url.startsWith('/api/access-policies/')), 'policy save never PUT');
    const put = calls.find((c) => c.method === 'PUT');
    assert.equal(put.url, '/api/access-policies/family');
    assert.deepEqual(put.body.guard, { input: true, tool: true, reply: true, prompt: '', sensitiveMcp: [] });
  } finally {
    render(null, host);
  }
});

test('the contact guard override is added and removed through the save body', async () => {
  const host = mount();
  try {
    await settle(() => byText(host, 'span', 'Owner'), 'the owner never rendered');
    byText(host, 'span', 'Owner').closest('button').click();
    await settle(() => byText(host, 'button', 'Save'), 'the form never opened');
    const box = [...host.querySelectorAll('button')].find((el) => el.getAttribute('role') === 'checkbox');
    assert.ok(box, 'override checkbox missing');
    assert.equal(box.getAttribute('aria-checked'), 'false');
    box.click();
    await sleep(0);
    assert.ok(switchEl(host, 'Check replies'), 'guard toggles never appeared');
    byText(host, 'button', 'Save').click();
    await settle(() => calls.some((c) => c.method === 'PATCH'), 'first save never patched');
    let patch = calls.filter((c) => c.method === 'PATCH').pop();
    assert.ok(patch.body.accessOverride?.guard, `override guard missing from ${JSON.stringify(patch.body)}`);
    assert.equal(patch.body.accessOverride.guard.input, false, 'trusted inherits all-off in this fixture, seeded off');
    // Unchecking removes the key entirely.
    box.click();
    await sleep(0);
    byText(host, 'button', 'Save').click();
    await settle(() => calls.filter((c) => c.method === 'PATCH').length === 2, 'second save never patched');
    patch = calls.filter((c) => c.method === 'PATCH').pop();
    assert.ok(!('accessOverride' in patch.body) || !('guard' in (patch.body.accessOverride || {})), `guard key survived uncheck: ${JSON.stringify(patch.body)}`);
  } finally {
    render(null, host);
  }
});

const guardRow = (n, patch = {}) => ({
  id: `guard_${n}`, at: new Date(Date.UTC(2026, 11, 9, 10, 0, n)).toISOString(),
  conversationId: 'c_1', channel: 'telegram', contactId: 'contact_owner', contactName: 'Ana',
  checkpoint: 'input', decision: 'allow', reason: 'ordinary work', failed: false,
  confidence: 0.93, latencyMs: 12, inputTokens: 100, outputTokens: 5, model: 'or/fast', resolution: '', ...patch,
});

test('the guard log renders rows, the fail-closed mark, and the empty state', async () => {
  guardDecisionsReply = () => ({ decisions: [
    guardRow(2, { decision: 'escalate', checkpoint: 'reply', failed: true, reason: 'guard call failed', confidence: 0.5 }),
    guardRow(1),
  ] });
  const host = mount();
  try {
    await settle(() => host.textContent.includes('fail-closed'), 'guard rows never rendered');
    assert.ok(host.textContent.includes('ordinary work'));
    assert.ok(host.textContent.includes('· 0.93'), 'decision confidence never rendered');
    assert.ok(!host.textContent.includes('0.50'), 'a failed row showed a confidence');
    assert.ok(host.textContent.includes('or/fast'));
    assert.ok(host.textContent.includes('End of the log.'));
  } finally { render(null, host); }

  guardDecisionsReply = () => ({ decisions: [] });
  const host2 = mount();
  try {
    await settle(() => host2.textContent.includes('No guard decisions yet.'), 'empty state never rendered');
  } finally { render(null, host2); }
});

test('the guard log retries after an error and pages with before', async () => {
  let hits = 0;
  const page1 = Array.from({ length: 50 }, (_, i) => guardRow(100 - i));
  guardDecisionsReply = (call) => {
    hits++;
    if (hits === 1) return [500, { code: 'internal', detail: 'boom' }];
    if (new URL(call.url, 'http://x').searchParams.get('before')) return { decisions: [guardRow(0)] };
    return { decisions: page1 };
  };
  const host = mount();
  try {
    await settle(() => byText(host, 'button', 'Retry'), 'retry never offered');
    byText(host, 'button', 'Retry').click();
    await settle(() => byText(host, 'button', 'Load more'), 'rows after retry never rendered');
    byText(host, 'button', 'Load more').click();
    await settle(() => host.textContent.includes('End of the log.'), 'second page never landed');
    const paged = calls.filter((c) => c.url.startsWith('/api/guard-decisions')).pop();
    assert.ok(paged.url.includes(`before=${encodeURIComponent(page1[49].at)}`), `load-more url ${paged.url}`);
  } finally { render(null, host); }
});

test('a named group shows its name and not its chat id; an unnamed one says so', async () => {
  contactGroupsFixture = [
    { channel: 'whatsapp', chatId: '120363023618480959@g.us', name: 'Family', ceiling: 'trusted', memberDefault: 'refuse' },
    { channel: 'telegram', chatId: '-1001234567890', name: '', ceiling: 'trusted', memberDefault: 'guest' },
  ];
  const host = mount();
  try {
    await settle(() => host.textContent.includes('Unnamed group'), 'the unnamed group never rendered');
    assert.ok(host.textContent.includes('Family · WhatsApp'), 'named group title missing');
    assert.ok(!host.textContent.includes('120363023618480959'), 'named group still prints its chat id');
    assert.ok(host.textContent.includes('-1001234567890'), 'unnamed group chat id missing');
    assert.ok(host.textContent.includes('its name shows with the group'), 'unnamed hint missing');
  } finally { render(null, host); }
});
