// Telemetry → Guard: the guard's audit listing rendered from the server's
// record, its states, its filters, and the link to the guard's model calls.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';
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
  'GET /api/contacts': { items: [CONTACT] },
  'GET /api/guard-decisions': (call) => decisions(call),
});

const settle = async (ready, what) => {
  for (let i = 0; i < 100 && !ready(); i++) await sleep(10);
  assert.ok(ready(), what);
};
const mount = async (script = () => ({ decisions: [] })) => {
  setFilters({ range: '7d', guardContact: '', guardCheckpoint: '', guardVerdict: '', purpose: '' });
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
    await settle(() => ['Contact', 'Checkpoint', 'Verdict'].every((l) => selectByLabel(l)?._slim), 'filters never mounted');
    const pick = (label, value) => selectByLabel(label)._slim.events.afterChange([{ value }]);
    const lastURL = () => calls.filter((c) => c.url.startsWith('/api/guard-decisions')).pop().url;

    pick('Contact', 'contact_1');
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
