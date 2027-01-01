// Telemetry → Usage: the capped Top models card with its Other row, and
// the "Filter models" box that pages /api/telemetry/usage/models through
// lib/telemetry.js — debounce, stale drop, Load more, restore on clear.
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { calls, mockApi, sleep } from './env.mjs';
import * as chat from '../lib/chat.js';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { TelemetryView } = await import('../components/telemetry.js');
const { setFilters, setModelsQuery } = await import('../lib/telemetry.js');

const T = (patch = {}) => ({
  requests: 0, failed: 0, input: 0, cacheRead: 0, cacheWrite: 0, output: 0,
  costUsd: null, pricedRequests: 0, avgDurationMs: 0, avgTtftMs: 0, ...patch,
});
const modelRow = (i, patch = {}) => ({
  runtime: 'harness', runtimeId: 'prov-x', model: `model-${String(i).padStart(3, '0')}`,
  ...T({ requests: 1, input: 10 + i, output: 5 }), ...patch,
});
const OTHER = { count: 10, ...T({ requests: 10, input: 500, output: 50 }) };

const usageBody = (models, modelsOther) => ({
  range: '7d', from: '', to: '', zone: 'UTC', bucket: 'day', buckets: [],
  totals: T({ requests: 60 }), previous: T(),
  series: [], purposes: [], threads: [],
  models, ...(modelsOther ? { modelsOther } : {}),
});

// The models route must precede the usage route: mockApi matches by
// prefix, and '/api/telemetry/usage' would swallow '/usage/models'.
const baseRoutes = (modelsBody) => ({
  'GET /api/telemetry/usage/models': modelsBody ?? { data: [], total: 0, offset: 0, limit: 50 },
  'GET /api/telemetry/usage': usageBody(
    Array.from({ length: 50 }, (_, i) => modelRow(i + 1)),
    OTHER,
  ),
});

const settle = async (ready, what) => {
  for (let i = 0; i < 150 && !ready(); i++) await sleep(10);
  assert.ok(ready(), what);
};

const mount = async (routes) => {
  setFilters({
    range: '7d', runtime: '', runtimeId: '', model: '', service: '', purpose: '', status: '',
    conversation: '', conversationTitle: '', guardContact: '', guardCheckpoint: '', guardVerdict: '',
    modelQuery: '',
  });
  setModelsQuery(''); // clears a pending debounce and any held page
  mockApi(routes);
  chat.navigate('#/telemetry/overview');
  await sleep(10);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${TelemetryView} />`, host);
  return host;
};

// The Top models card: the span titled "Top models" sits two levels
// under the card root (.bg-panel).
const modelsCard = (host) => {
  const title = [...host.querySelectorAll('span')].find((s) => s.textContent === 'Top models');
  return title ? title.closest('.bg-panel') : null;
};
const cardRows = (card) => [...card.querySelectorAll('button')].filter((b) => !b.textContent.includes('Load more'));
const filterInput = (host) => [...host.querySelectorAll('input')].find((i) => i.getAttribute('aria-label') === 'Filter models');
const type = (input, text) => { input.value = text; input.dispatchEvent(new Ev('input', { bubbles: true })); };
const modelCalls = () => calls.filter((c) => c.url.startsWith('/api/telemetry/usage/models'));

chat.start();

test('U1/U2: capped models render with one Other row; no modelsOther means none', async () => {
  const host = await mount(baseRoutes());
  try {
    await settle(() => host.textContent.includes('Other · 10 models'), 'Other row never rendered');
    const card = modelsCard(host);
    assert.equal(cardRows(card).length, 50, 'capped table row count');
    assert.ok(cardRows(card).every((b) => b.textContent.includes('prov-x')), 'rows are model groups');
    // The Other row is a div, not a button: same columns, not clickable.
    const other = [...card.querySelectorAll('div')].find((d) => d.textContent.includes('Other · 10 models'));
    assert.ok(other, 'Other row missing');
    assert.equal(other.tagName, 'DIV');
    assert.ok(other.textContent.includes('550'), 'Other row carries the summed tokens');
  } finally {
    render(null, host);
  }

  const host2 = await mount({
    'GET /api/telemetry/usage/models': { data: [], total: 0, offset: 0, limit: 50 },
    'GET /api/telemetry/usage': usageBody([modelRow(1)], null),
  });
  try {
    await settle(() => host2.textContent.includes('model-001'), 'model row never rendered');
    assert.ok(!host2.textContent.includes('Other ·'), 'no Other row without modelsOther');
  } finally {
    render(null, host2);
  }
});

test('U3: one debounced request carries range, q, offset 0, limit 50', async () => {
  const host = await mount(baseRoutes({ data: [modelRow(42, { runtimeId: 'prov-y', model: 'growth-model-00042' })], total: 1, offset: 0, limit: 50 }));
  try {
    await settle(() => filterInput(host), 'filter input never rendered');
    const before = modelCalls().length;
    type(filterInput(host), 'growth 00042');
    await sleep(100); // inside the 250 ms debounce: nothing yet
    assert.equal(modelCalls().length, before, 'request fired before the debounce');
    await settle(() => modelCalls().length === before + 1, 'debounced request never fired');
    const url = new URL(modelCalls().at(-1).url, 'http://t');
    assert.equal(url.pathname, '/api/telemetry/usage/models');
    assert.equal(url.searchParams.get('range'), '7d');
    assert.equal(url.searchParams.get('q'), 'growth 00042');
    assert.equal(url.searchParams.get('offset'), '0');
    assert.equal(url.searchParams.get('limit'), '50');
    await settle(() => host.textContent.includes('growth-model-00042'), 'filtered row never rendered');
  } finally {
    render(null, host);
  }
});

test('U4/U7: filter rows replace the table and hide Other; clearing restores it', async () => {
  const host = await mount(baseRoutes({
    data: [modelRow(42, { runtimeId: 'prov-y', model: 'growth-model-00042' })],
    total: 1, offset: 0, limit: 50,
  }));
  try {
    await settle(() => host.textContent.includes('Other · 10 models'), 'capped table never rendered');
    type(filterInput(host), 'growth');
    await settle(() => host.textContent.includes('growth-model-00042'), 'filtered row never rendered');
    const card = modelsCard(host);
    assert.equal(cardRows(card).length, 1, 'filter replaces the rows');
    assert.ok(!card.textContent.includes('Other ·'), 'Other row hidden while filtering');
    assert.ok(!card.textContent.includes('model-001'), 'report rows gone while filtering');

    type(filterInput(host), '');
    await settle(() => host.textContent.includes('Other · 10 models'), 'capped table never restored');
    assert.equal(cardRows(modelsCard(host)).length, 50, 'capped rows restored');
  } finally {
    render(null, host);
  }
});

test('U5: Load more asks offset=rows held with the same q and range, then appends', async () => {
  const all = Array.from({ length: 5 }, (_, i) => modelRow(i + 1, { model: `hit-${i + 1}` }));
  // The route pages by the offset it is asked for.
  const host = await mount({
    'GET /api/telemetry/usage/models': (call) => {
      const off = Number(new URL(call.url, 'http://t').searchParams.get('offset') || 0);
      return { data: all.slice(off, off + 2), total: 5, offset: off, limit: 50 };
    },
    'GET /api/telemetry/usage': usageBody([modelRow(1)], OTHER),
  });
  try {
    await settle(() => host.textContent.includes('Other · 10 models'), 'capped table never rendered');
    type(filterInput(host), 'hit');
    await settle(() => cardRows(modelsCard(host)).length === 2, 'first page never rendered');
    const more = [...modelsCard(host).querySelectorAll('button')].find((b) => b.textContent === 'Load more');
    assert.ok(more, 'Load more missing while rows < total');
    more.click();
    await settle(() => cardRows(modelsCard(host)).length === 4, 'second page never appended');
    const pageCalls = modelCalls();
    assert.equal(pageCalls.length, 2);
    const u0 = new URL(pageCalls[0].url, 'http://t').searchParams;
    const u1 = new URL(pageCalls[1].url, 'http://t').searchParams;
    assert.equal(u0.get('offset'), '0');
    assert.equal(u1.get('offset'), '2');
    assert.equal(u1.get('q'), 'hit');
    assert.equal(u1.get('range'), '7d');
    assert.equal(u1.get('limit'), '50');
  } finally {
    render(null, host);
  }
});

test('U6: an older query answering after a newer one does not replace the rows', async () => {
  const pending = [];
  const host = await mount({
    'GET /api/telemetry/usage/models': (call) => new Promise((res) => pending.push({ call, res })),
    'GET /api/telemetry/usage': usageBody([modelRow(1)], OTHER),
  });
  try {
    await settle(() => filterInput(host), 'filter input never rendered');
    type(filterInput(host), 'aaa');
    await settle(() => pending.length === 1, 'first query never sent');
    type(filterInput(host), 'bbb');
    await settle(() => pending.length === 2, 'second query never sent');
    // Newest answers first, then the stale one.
    pending[1].res({ data: [modelRow(7, { model: 'newest-hit' })], total: 1, offset: 0, limit: 50 });
    await settle(() => host.textContent.includes('newest-hit'), 'newer rows never rendered');
    pending[0].res({ data: [modelRow(8, { model: 'stale-hit' })], total: 1, offset: 0, limit: 50 });
    await sleep(30);
    assert.ok(host.textContent.includes('newest-hit'), 'stale response replaced the rows');
    assert.ok(!host.textContent.includes('stale-hit'), 'stale rows rendered');
  } finally {
    render(null, host);
  }
});

test('U8: the thread filter a Requests → link sets narrows Requests only, never Overview', async () => {
  const usage = usageBody([], null);
  usage.threads = [{ conversationId: 'c_1', title: '', deleted: true, ...T({ requests: 3, input: 30, output: 15 }) }];
  const host = await mount({
    'GET /api/telemetry/usage': usage,
    'GET /api/telemetry/calls': { calls: [], next: null },
  });
  const threadChip = () => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Clear thread filter') || null;
  const param = (url, name) => new URL(url, 'http://t').searchParams.get(name);
  try {
    await settle(() => [...host.querySelectorAll('a')].some((a) => a.textContent === 'Requests →'), 'Requests link never rendered');
    [...host.querySelectorAll('a')].find((a) => a.textContent === 'Requests →').click();
    // The test DOM does not follow the href; the router does.
    chat.navigate('#/telemetry/requests');
    await settle(() => calls.some((c) => c.url.startsWith('/api/telemetry/calls')), 'calls never requested');
    const callReq = calls.find((c) => c.url.startsWith('/api/telemetry/calls'));
    assert.equal(param(callReq.url, 'conversation'), 'c_1');
    await settle(() => threadChip(), 'thread chip never rendered');

    calls.length = 0;
    chat.navigate('#/telemetry/overview');
    await settle(() => calls.some((c) => c.url.startsWith('/api/telemetry/usage')), 'overview usage never requested');
    await sleep(30); // let every pending usage read land
    const usageCalls = calls.filter((c) => c.url.startsWith('/api/telemetry/usage'));
    assert.ok(usageCalls.length > 0, 'no usage request after returning to Overview');
    assert.ok(
      usageCalls.every((c) => !new URL(c.url, 'http://t').searchParams.has('conversation')),
      'an Overview usage request carried the thread filter',
    );

    chat.navigate('#/telemetry/requests');
    await settle(() => threadChip(), 'thread chip lost on return to Requests');
  } finally {
    setFilters({ conversation: '', conversationTitle: '' });
    render(null, host);
  }
});

// One provider id + model captured under two billing services is two
// usage groups on the wire: the breakdown rows name their service, the
// model select's options do too, and picking one filters by the whole
// (runtime, runtimeId, model, service) identity — never the bare model.
test('U9: same model under two services labels rows and options; the pick sends service', async () => {
  const host = await mount({
    'GET /api/telemetry/usage/models': { data: [], total: 0, offset: 0, limit: 50 },
    'GET /api/telemetry/usage': usageBody([
      modelRow(1, { runtimeId: 'prov-x', model: 'shared-model', service: 'openai_api', requests: 3, input: 30, output: 12 }),
      modelRow(2, { runtimeId: 'prov-x', model: 'shared-model', service: 'chatgpt_plan', requests: 2, input: 20, output: 8 }),
      modelRow(9, { runtimeId: 'prov-y', model: 'lone-model', service: 'other' }),
    ], null),
  });
  const usageCalls = () => calls.filter((c) => {
    const u = new URL(c.url, 'http://t');
    return u.pathname === '/api/telemetry/usage';
  });
  try {
    await settle(() => host.textContent.includes('shared-model'), 'model rows never rendered');
    // The ambiguous pair's subtexts carry the service label; the lone
    // row's stays the bare runtime id.
    const subtexts = [...host.querySelectorAll('span')].map((s) => s.textContent);
    assert.ok(subtexts.includes('prov-x · OpenAI API'), 'OpenAI API subtext missing');
    assert.ok(subtexts.includes('prov-x · ChatGPT plan'), 'ChatGPT plan subtext missing');
    assert.ok(subtexts.includes('prov-y'), 'lone row subtext changed');
    assert.ok(!subtexts.includes('prov-y · Other'), 'lone row gained a service suffix');

    // The model select disambiguates the same way; its options arrive on
    // the second, service-cleared usage read.
    const modelSelect = [...host.querySelectorAll('select')].find((s) => s.getAttribute('aria-label') === 'Model');
    assert.ok(modelSelect?._slim, 'model select never mounted');
    await settle(() => (modelSelect._slim.data || []).some((o) => o.text === 'shared-model · prov-x · ChatGPT plan'),
      'model options never listed the service labels');
    const optTexts = (modelSelect._slim.data || []).map((o) => o.text);
    assert.ok(optTexts.includes('shared-model · prov-x · OpenAI API'), `options: ${optTexts.join(' | ')}`);
    assert.ok(optTexts.includes('shared-model · prov-x · ChatGPT plan'), `options: ${optTexts.join(' | ')}`);
    assert.ok(optTexts.includes('lone-model · prov-y'), `options: ${optTexts.join(' | ')}`);
    assert.ok(!optTexts.some((t) => t.startsWith('lone-model · prov-y ·')), 'lone option gained a service suffix');

    // Picking the ChatGPT-plan option filters by the whole identity.
    const target = modelSelect._slim.data.find((o) => o.text === 'shared-model · prov-x · ChatGPT plan');
    assert.ok(target, 'ChatGPT-plan option missing');
    modelSelect._slim.events.afterChange([{ value: target.value }]);
    await settle(() => usageCalls().some((c) => new URL(c.url, 'http://t').searchParams.get('service') === 'chatgpt_plan'),
      'service filter never sent');
    const p = new URL(usageCalls().filter((c) => new URL(c.url, 'http://t').searchParams.get('service') === 'chatgpt_plan').pop().url, 'http://t').searchParams;
    assert.equal(p.get('runtime'), 'harness');
    assert.equal(p.get('runtimeId'), 'prov-x');
    assert.equal(p.get('model'), 'shared-model');
    assert.equal(p.get('service'), 'chatgpt_plan');
  } finally {
    render(null, host);
  }
});

// The plan/API billing choice stays visible even with no competing row:
// a lone openai_api or chatgpt_plan group still names its service on the
// breakdown row and the model select's options; other and unknown stay
// quiet until a same-triple peer makes the service the tell.
test('U10 lone named-service rows label their billing service; other stays quiet', async () => {
  const host = await mount({
    'GET /api/telemetry/usage/models': { data: [], total: 0, offset: 0, limit: 50 },
    'GET /api/telemetry/usage': usageBody([
      modelRow(1, { runtimeId: 'prov-x', model: 'api-model', service: 'openai_api' }),
      modelRow(2, { runtimeId: 'prov-y', model: 'plan-model', service: 'chatgpt_plan' }),
      modelRow(3, { runtimeId: 'prov-z', model: 'misc-model', service: 'other' }),
    ], null),
  });
  try {
    await settle(() => host.textContent.includes('api-model'), 'model rows never rendered');
    const subtexts = [...host.querySelectorAll('span')].map((s) => s.textContent);
    assert.ok(subtexts.includes('prov-x · OpenAI API'), 'lone API row lost its service label');
    assert.ok(subtexts.includes('prov-y · ChatGPT plan'), 'lone plan row lost its service label');
    assert.ok(subtexts.includes('prov-z'), 'other-service row subtext changed');
    assert.ok(!subtexts.includes('prov-z · Other'), 'other-service row gained a service suffix');

    const modelSelect = [...host.querySelectorAll('select')].find((s) => s.getAttribute('aria-label') === 'Model');
    assert.ok(modelSelect?._slim, 'model select never mounted');
    await settle(() => (modelSelect._slim.data || []).some((o) => o.text === 'api-model · prov-x · OpenAI API'),
      'model options never listed the service labels');
    const optTexts = (modelSelect._slim.data || []).map((o) => o.text);
    assert.ok(optTexts.includes('api-model · prov-x · OpenAI API'), `options: ${optTexts.join(' | ')}`);
    assert.ok(optTexts.includes('plan-model · prov-y · ChatGPT plan'), `options: ${optTexts.join(' | ')}`);
    assert.ok(optTexts.includes('misc-model · prov-z'), `options: ${optTexts.join(' | ')}`);
    assert.ok(!optTexts.some((t) => t.startsWith('misc-model · prov-z ·')), 'other option gained a service suffix');
  } finally {
    render(null, host);
  }
});
