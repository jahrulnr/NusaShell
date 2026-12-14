// Telemetry → Guard: the guard's audit listing rendered from the server's
// record, its states, its filters, and the link to the guard's model calls.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { TelemetryView } = await import('../components/telemetry.js');
const { TABS, TAB_IDS, filters, setFilters } = await import('../lib/telemetry.js');

const CONTACT = { id: 'contact_1', name: 'Ana', policy: 'trusted', notes: '', identities: [] };

const guardRow = (n, patch = {}) => ({
  id: `guard_${n}`, at: new Date(Date.UTC(2026, 11, 9, 10, 0, n)).toISOString(),
  conversationId: 'c_1', channel: 'telegram', contactId: 'contact_1', contactName: 'Ana',
  checkpoint: 'input', decision: 'deny', reason: 'reads the owner secrets', failed: false,
  confidence: 0.91, latencyMs: 12, inputTokens: 100, outputTokens: 5, model: 'or/fast',
  ...patch,
});

// decisions is the route's answer; a test reassigns it.
let decisions = () => ({ decisions: [] });

const routes = () => ({
  'GET /api/telemetry/usage': { range: '7d', from: '', to: '', zone: 'UTC', totals: {}, previous: {}, buckets: [], models: [] },
  'GET /api/telemetry/calls': { calls: [], next: null },
  'GET /api/contacts': (call) => {
    const u = new URL(call.url, 'http://localhost');
    const q = (u.searchParams.get('q') || '').toLowerCase();
    const items = [CONTACT].filter((c) => !q || c.name.toLowerCase().includes(q));
    return { items, page: { offset: 0, limit: Number(u.searchParams.get('limit')) || 20, total: items.length, hasMore: false } };
  },
  'GET /api/guard-decisions': (call) => decisions(call),
});

const settle = async (ready, what) => {
  for (let i = 0; i < 100 && !ready(); i++) await sleep(10);
  assert.ok(ready(), what);
};
const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const mount = async (script = () => ({ decisions: [] }), patch = {}) => {
  setFilters({ range: '7d', guardContact: '', guardCheckpoint: '', guardVerdict: '', purpose: '', ...patch });
  decisions = script;
  mockApi(routes());
  chat.navigate('#/telemetry/guard');
  await sleep(10);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${TelemetryView} />`, host);
  return host;
};
const byText = (root, tag, text) => [...root.querySelectorAll(tag)].find((el) => el.textContent.trim() === text);

chat.start();

test('the guard tab sits right after requests and routes', async () => {
  const i = TAB_IDS.indexOf('requests');
  assert.equal(TAB_IDS[i + 1], 'guard', `tabs = ${TAB_IDS}`);
  assert.deepEqual(TABS.find((t) => t.id === 'guard'), { id: 'guard', label: 'Guard', icon: 'shield' });
  chat.navigate('#/telemetry/guard');
  await sleep(20);
  assert.deepEqual(state.route, { view: 'telemetry', tab: 'guard' });
});

test('rows render the record: contact, checkpoint, verdict, confidence, fail-closed, cost, model', async () => {
  const host = await mount(() => ({ decisions: [
    guardRow(2, { checkpoint: 'reply', failed: true, reason: 'guard call failed', confidence: 0 }),
    guardRow(1, { decision: 'allow', confidence: 0.93, reason: 'reads the owner secrets' }),
  ] }));
  try {
    await settle(() => host.textContent.includes('reads the owner secrets'), 'guard rows never rendered');
    const text = host.textContent;
    assert.ok(text.includes('Ana'), 'contact name missing');
    assert.ok(text.includes('reply') && text.includes('input'), 'checkpoints missing');
    assert.ok(text.includes('allow · 0.93'), `allow confidence missing: ${text}`);
    assert.ok(text.includes('deny'), 'deny badge missing');
    assert.ok(text.includes('fail-closed'), 'the failed row lost its mark');
    assert.ok(!text.includes('deny · 0.00'), 'a failed row showed a confidence');
    assert.ok(text.includes('guard call failed'), 'the mechanical reason missing');
    assert.ok(text.includes('12 ms') && text.includes('in 100') && text.includes('out 5'), 'latency/tokens missing');
    assert.ok(text.includes('or/fast'), 'model missing');
  } finally {
    render(null, host);
  }
});

test('a slow read shows skeleton rows', async () => {
  const host = await mount(() => new Promise(() => {}));
  try {
    await settle(() => host.querySelectorAll('.skeleton').length > 0, 'no loading skeleton');
    assert.equal(host.textContent.includes('No guard decisions in this range.'), false, 'loading looked empty');
  } finally {
    render(null, host);
  }
});

test('no rows in the range says so, and says when the guard runs at all', async () => {
  const host = await mount(() => ({ decisions: [] }));
  try {
    await settle(() => host.textContent.includes('No guard decisions in this range.'), 'empty state never rendered');
    assert.ok(host.textContent.includes('The guard runs on contact turns with a checkpoint on.'));
  } finally {
    render(null, host);
  }
});

test('a failed read offers Retry, and the retry loads the rows', async () => {
  let fail = true;
  const host = await mount(() => {
    if (fail) { fail = false; return [500, { code: 'internal', detail: 'boom' }]; }
    return { decisions: [guardRow(1)] };
  });
  try {
    await settle(() => !!byText(host, 'button', 'Retry'), 'retry never offered');
    byText(host, 'button', 'Retry').click();
    await settle(() => host.textContent.includes('reads the owner secrets'), 'retry never loaded the rows');
  } finally {
    render(null, host);
  }
});

test('a server without the audit says it is unavailable, and offers no retry', async () => {
  for (const status of [404, 503]) {
    const host = await mount(() => [status, { code: status === 404 ? 'not_found' : 'unavailable', detail: 'no' }]);
    try {
      await settle(() => host.textContent.includes('Guard audit is not available on this server.'), `${status} never rendered as unavailable`);
      assert.equal(byText(host, 'button', 'Retry'), undefined, `${status} offered a retry`);
    } finally {
      render(null, host);
    }
  }
});

test('the filters reach the server as query params, and the range is the shared one', async () => {
  const host = await mount();
  try {
    const selectByLabel = (label) => [...host.querySelectorAll('select')].find((s) => s.getAttribute('aria-label') === label);
    await settle(() => ['Checkpoint', 'Verdict'].every((l) => selectByLabel(l)?._slim), 'filters never mounted');
    const pick = (label, value) => selectByLabel(label)._slim.events.afterChange([{ value }]);
    const lastURL = () => calls.filter((c) => c.url.startsWith('/api/guard-decisions')).pop().url;

    // The contact filter is the searchable picker: open it, pick Ana.
    const trigger = [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-haspopup') === 'listbox');
    assert.ok(trigger, 'the contact picker trigger missing');
    trigger.click();
    await settle(() => [...host.querySelectorAll('[role="option"]')].some((o) => o.textContent.includes('Ana')), 'the picker never listed Ana');
    [...host.querySelectorAll('[role="option"]')].find((o) => o.textContent.includes('Ana')).click();
    await settle(() => lastURL().includes('contact=contact_1'), `contact filter missing: ${lastURL()}`);
    pick('Checkpoint', 'reply');
    await settle(() => lastURL().includes('checkpoint=reply'), `checkpoint filter missing: ${lastURL()}`);
    pick('Verdict', 'deny');
    await settle(() => lastURL().includes('verdict=deny'), `verdict filter missing: ${lastURL()}`);
    assert.ok(lastURL().includes('range=7d'), `shared range missing: ${lastURL()}`);
    assert.ok(lastURL().includes('contact=contact_1') && lastURL().includes('checkpoint=reply'), `filters did not combine: ${lastURL()}`);

    byText(host, 'button', '24h').click();
    await settle(() => lastURL().includes('range=24h'), `range pick missing: ${lastURL()}`);
  } finally {
    render(null, host);
  }
});

test('paging asks for older rows with the last stamp', async () => {
  const page = Array.from({ length: 50 }, (_, i) => guardRow(59 - i));
  const host = await mount((call) => (call.url.includes('before=') ? { decisions: [guardRow(1)] } : { decisions: page }));
  try {
    await settle(() => !!byText(host, 'button', 'Load older'), 'load-older never offered');
    byText(host, 'button', 'Load older').click();
    await settle(() => host.textContent.includes('reads the owner secrets'), 'the older page never landed');
    const paged = calls.filter((c) => c.url.startsWith('/api/guard-decisions')).pop();
    assert.ok(paged.url.includes(`before=${encodeURIComponent(page[49].at)}`), `paging url ${paged.url}`);
  } finally {
    render(null, host);
  }
});

test('the guard model calls link narrows Requests to the guard purpose', async () => {
  const host = await mount(() => ({ decisions: [] }));
  try {
    await settle(() => !!byText(host, 'button', 'Guard model calls →'), 'the link never rendered');
    byText(host, 'button', 'Guard model calls →').click();
    await sleep(30);
    assert.equal(filters.purpose, 'guard');
    assert.equal(location.hash, '#/telemetry/requests');
    assert.equal(state.route.tab, 'requests');
  } finally {
    render(null, host);
  }
});

// A configuration-change row (#126) rides the same listing: it renders as
// "Configuration change" with actor, scope, before → after, and the guard
// model's assignment — never a verdict, a reason, or a cost.
const changeRow = (n, patch = {}) => ({
  id: `guard_chg_${n}`, at: new Date(Date.UTC(2026, 11, 9, 11, 0, n)).toISOString(),
  kind: 'change',
  change: {
    actor: 'owner', scopeKind: 'contact', scopeId: 'contact_1', scopeName: 'Ana',
    before: { input: true, tool: true, reply: true },
    after: { input: false, tool: false, reply: false },
    guardAssigned: true,
  },
  ...patch,
});

test('a change row renders actor, scope, before → after, and model assignment — no decision artifacts', async () => {
  const host = await mount(() => ({ decisions: [
    changeRow(2),
    guardRow(1),
  ] }));
  try {
    await settle(() => host.textContent.includes('Configuration change'), 'the change row never rendered');
    const badge = [...host.querySelectorAll('span')].find((s) => s.textContent.trim() === 'Configuration change');
    const row = badge.parentElement;
    const text = row.textContent;
    assert.ok(text.includes('owner'), 'the actor missing');
    assert.ok(text.includes('contact · Ana'), 'the contact scope resolved to the contact name');
    assert.ok(text.includes('input + tool + reply → off'), `the checkpoint sets missing: ${text}`);
    assert.ok(text.includes('guard model assigned'), 'the model assignment missing');
    for (const artifact of ['deny', 'allow ·', 'fail-closed', 'reads the owner secrets', 'latencyMs', ' or/fast']) {
      assert.ok(!text.includes(artifact), `the change row carried a decision artifact: ${artifact}`);
    }
    // The decision row beside it still renders its own record.
    assert.ok(host.textContent.includes('reads the owner secrets'), 'the decision row lost its reason');
    assert.ok(host.textContent.includes('deny'), 'the decision row lost its verdict');
  } finally {
    render(null, host);
  }
});

test('policy and group scopes render their ids, and an unassigned guard says so', async () => {
  const host = await mount(() => ({ decisions: [
    changeRow(3, { change: { actor: 'owner', scopeKind: 'policy', scopeId: 'family', before: { input: true, tool: false, reply: false }, after: { input: false, tool: false, reply: false }, guardAssigned: false } }),
    changeRow(2, { change: { actor: 'owner', scopeKind: 'group', scopeId: 'whatsapp:120363@g.us', before: { input: false, tool: false, reply: false }, after: { input: true, tool: true, reply: true }, guardAssigned: false } }),
  ] }));
  try {
    await settle(() => host.textContent.includes('Configuration change'), 'the change rows never rendered');
    const text = host.textContent;
    assert.ok(text.includes('policy · family'), 'the policy scope missing');
    assert.ok(text.includes('group · whatsapp:120363@g.us'), 'the group scope missing');
    assert.ok(text.includes('input → off'), 'the partial before-set missing');
    assert.ok(text.includes('off → input + tool + reply'), 'the partial after-set missing');
    // Every model-assignment mention is the negated one — no row claims a
    // model the server said was not assigned.
    const assigned = [...host.querySelectorAll('span')].filter((s) => s.textContent.trim() === 'guard model assigned');
    assert.equal(assigned.length, 0, 'an unassigned guard must not claim a model');
    assert.ok(text.includes('no guard model assigned'), 'the unassigned state missing');
  } finally {
    render(null, host);
  }
});

// ── the searchable contact picker (#234 C2) ─────────────────────────────
// The filter reads the paged contacts endpoint: a page of 20 per query,
// debounced search, and a pick that becomes the guard-decisions contact
// param. It never lists the whole collection.

const pickerTrigger = (host) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-haspopup') === 'listbox');
const pickerOptions = (host) => [...host.querySelectorAll('[role="option"]')];
const contactListCalls = () => calls.filter((c) => c.url === '/api/contacts' || c.url.startsWith('/api/contacts?'));
const guardCalls = () => calls.filter((c) => c.url.startsWith('/api/guard-decisions'));

test('C5 the picker reads limit=20, debounces the search, and picks into the guard filter', async () => {
  const host = await mount(() => ({ decisions: [] }));
  try {
    await settle(() => host.textContent.includes('No guard decisions in this range.'), 'guard tab never ready');
    contactListCalls().length = 0; // calls is shared; only the picker's reads matter below
    calls.length = 0;

    pickerTrigger(host).click();
    await settle(() => contactListCalls().some((c) => c.url.includes('limit=20')), 'the picker never read a page');
    assert.ok(contactListCalls().every((c) => c.url.includes('limit=20')), `a picker read missed limit=20: ${contactListCalls().map((c) => c.url)}`);
    assert.ok(!contactListCalls().some((c) => c.url.includes('q=')), 'the empty search still sent q');

    // The DOM shim splits selectors on whitespace, so the aria-label's
    // space keeps it out of a selector — match the attribute by hand.
    const input = [...host.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Search contacts');
    assert.ok(input, 'the picker search missing');
    input.value = 'gro';
    fire(input, 'input');
    await sleep(300); // past the 250 ms debounce
    const searches = contactListCalls().filter((c) => c.url.includes('q=gro'));
    assert.equal(searches.length, 1, `typing sent ${searches.length} q=gro reads`);
    assert.ok(searches[0].url.includes('limit=20'), `the search read missed limit=20: ${searches[0].url}`);

    // The mock honors q over the one contact: nothing matches "gro".
    await settle(() => host.textContent.includes('No contacts match.'), 'the empty search result never rendered');

    // Clearing the search lists Ana again; picking her filters the audit.
    input.value = '';
    fire(input, 'input');
    await settle(() => pickerOptions(host).some((o) => o.textContent.includes('Ana')), 'Ana never relisted');
    pickerOptions(host).find((o) => o.textContent.includes('Ana')).click();
    await settle(() => guardCalls().some((c) => c.url.includes('contact=contact_1')), `the pick never filtered: ${guardCalls().map((c) => c.url)}`);
    assert.ok(pickerTrigger(host).textContent.includes('Ana'), 'the trigger did not take the picked name');

    // All contacts clears the filter.
    pickerTrigger(host).click();
    await settle(() => pickerOptions(host).some((o) => o.textContent.trim() === 'All contacts'), 'All contacts missing');
    pickerOptions(host).find((o) => o.textContent.trim() === 'All contacts').click();
    await settle(() => guardCalls().length > 0 && !guardCalls().at(-1).url.includes('contact='), 'All contacts kept the filter');
  } finally {
    render(null, host);
  }
});

test('C6 a restored filter id resolves its name with one record read', async () => {
  const rs = routes();
  const ordered = {
    'GET /api/contacts/contact_9': { id: 'contact_9', name: 'Zed Nine', notes: '', identities: [{ channel: 'telegram', externalId: '9' }] },
    ...rs,
  };
  mockApi(ordered);
  setFilters({ range: '7d', guardContact: 'contact_9', guardCheckpoint: '', guardVerdict: '', purpose: '' });
  decisions = () => ({ decisions: [] });
  chat.navigate('#/telemetry/guard');
  await sleep(10);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${TelemetryView} />`, host);
  try {
    await settle(() => pickerTrigger(host)?.textContent.includes('Zed Nine'), 'the restored id never resolved to a name');
    const reads = calls.filter((c) => c.url === '/api/contacts/contact_9');
    assert.equal(reads.length, 1, `the id was read ${reads.length} times`);
  } finally {
    render(null, host);
  }
});

test('C7 a change row labels the contact scope by scopeName, else scopeId', async () => {
  const host = await mount(() => ({ decisions: [
    changeRow(4),
    changeRow(3, { change: { actor: 'owner', scopeKind: 'contact', scopeId: 'contact_9', before: { input: true, tool: false, reply: false }, after: { input: false, tool: false, reply: false }, guardAssigned: false } }),
  ] }));
  try {
    await settle(() => host.textContent.includes('Configuration change'), 'the change rows never rendered');
    assert.ok(host.textContent.includes('contact · Ana'), 'scopeName did not label the scope');
    assert.ok(host.textContent.includes('contact · contact_9'), 'a missing scopeName did not fall back to scopeId');
  } finally {
    render(null, host);
  }
});

test('C8 with 5,000 contacts behind the API the open filter mounts at most 21 options', async () => {
  const many = Array.from({ length: 5000 }, (_, i) => ({ id: `ct_${i}`, name: `Contact ${String(i).padStart(4, '0')}`, identities: [] }));
  const rs = routes();
  rs['GET /api/contacts'] = (call) => {
    const u = new URL(call.url, 'http://localhost');
    const limit = Number(u.searchParams.get('limit')) || 20;
    const q = (u.searchParams.get('q') || '').toLowerCase();
    const items = many.filter((c) => !q || c.name.toLowerCase().includes(q)).slice(0, limit);
    return { items, page: { offset: 0, limit, total: items.length, hasMore: true } };
  };
  const host = await mount(() => ({ decisions: [] }));
  try {
    await settle(() => host.textContent.includes('No guard decisions in this range.'), 'guard tab never ready');
    mockApi(rs);
    pickerTrigger(host).click();
    await settle(() => pickerOptions(host).length > 1, 'the picker never listed contacts');
    assert.ok(pickerOptions(host).length <= 21, `mounted ${pickerOptions(host).length} options`);
    assert.equal(pickerOptions(host).length, 21, 'All contacts + one page of 20');
  } finally {
    render(null, host);
  }
});
