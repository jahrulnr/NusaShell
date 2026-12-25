// BL-35: binding health on the chip, the composer's sentence, the picker's
// one-click fallback, and the per-turn notice. Every sentence asserted here is
// the one in design/model-fallback/ACCEPTANCE.txt.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');
const { room, selection, loadInfo } = chat;
const { ModelPicker } = await import('../components/pickers.js');
const { Composer } = await import('../components/composer.js');
const { historyItems } = await import('../lib/turn.js');
const {
  COULD_NOT_CHECK, bindingFact, bindingSentence, chipName, fallbackNoticeText, fallbackOffer,
  isBindingBroken, missingRowTitle, previewName, replyName,
} = await import('../lib/binding.js');

const providers = (...rows) => ({ items: rows, status: 'ready', error: null });
const agents = (...rows) => ({ items: rows, status: 'ready', error: null });

const catalogs = () => ({
  providers: providers(
    { id: 'gw', name: 'Gateway', models: [{ id: 'm-old', name: 'Old Model' }, { id: 'm-new', name: 'New Model' }] },
  ),
  agents: agents({ id: 'devin', name: 'Devin' }),
});

const missing = (over = {}) => ({
  runtime: 'harness', providerId: 'gone', modelId: 'm-old', bindingStatus: 'missing_provider', ...over,
});

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};

const chip = (host) => host.querySelector('button[data-binding]');

test('the chip marks a broken binding only after the catalog answers (S2/S3)', () => {
  const info = missing();
  assert.equal(chipName('Old Model', info, false), 'Old Model', 'a pending catalog flashed a marker');
  assert.equal(chipName('Old Model', info, true), 'Old Model · unavailable');
  assert.equal(chipName('Old Model', { bindingStatus: 'ok' }, true), 'Old Model');
  assert.equal(isBindingBroken(info), true);
  assert.equal(isBindingBroken({ bindingStatus: 'ok' }), false);
});

test('the composer sentence names the fallback, or says there is none (S4/S5)', () => {
  const c = catalogs();
  const withPreview = missing({ bindingFallback: { role: 'threads', providerId: 'gw', modelId: 'm-new' } });
  assert.equal(
    bindingSentence({ info: withPreview, catalogs: c, checked: true }),
    "This room's model is no longer in the catalog. Your next message will use New Model from your threads setting; this room keeps its own binding.",
  );
  // S2/S3: nothing claimed before the catalog answers, or after it failed.
  assert.equal(bindingSentence({ info: withPreview, catalogs: c, checked: false }), '');
  // S5 with no fallback, and only once the room is known to have no chat link.
  const none = missing();
  assert.equal(bindingSentence({ info: none, catalogs: c, checked: true, links: 'unknown' }), '');
  assert.equal(
    bindingSentence({ info: none, catalogs: c, checked: true, links: 'none' }),
    "This room's model is no longer in the catalog, and nothing is set to fall back to. Pick a model to send again.",
  );
  // The cross-kind sentence, agent rooms only.
  assert.equal(
    bindingSentence({ info: missing({ runtime: 'agent', agentId: 'gone', bindingStatus: 'missing_agent' }), catalogs: c, checked: true }),
    "This room's agent is gone. A provider model cannot stand in for an agent, and nothing will run until you choose one.",
  );
});

test('the picker names the missing choice, offers the fallback in one click, and keeps the list (S6)', () => {
  const c = catalogs();
  const info = missing({ bindingFallback: { role: 'threads', providerId: 'gw', modelId: 'm-new' } });
  assert.equal(missingRowTitle('m-old'), 'm-old — no longer available');
  assert.equal(previewName(info.bindingFallback, c), 'New Model');
  assert.equal(fallbackOffer(info, c), 'Use New Model');
  assert.equal(fallbackOffer(missing(), c), '', 'an offer was invented without a preview');
});

test('the turn notice is read from the record and always names both models (S7/S8)', () => {
  const c = catalogs();
  const record = {
    reason: 'missing_provider', role: 'threads',
    from: { providerId: 'gone', modelId: 'm-old' },
    to: { providerId: 'gw', modelId: 'm-new' },
  };
  assert.equal(
    fallbackNoticeText(record, c),
    // The missing model is gone from the catalog, so the record's stored id is
  // the only name left — the sentence never invents one.
  'This turn ran on New Model from your threads setting. m-old is no longer available; this room still points at it.',
  );
  // Every fallback turn carries its own row — two turns, two items.
  const messages = [
    { id: 'm1', role: 'user', userType: 'system', content: 'ran on a fallback', bindingFallback: record },
    { id: 'm2', role: 'assistant', content: 'answer one' },
    { id: 'm3', role: 'user', userType: 'system', content: 'ran on a fallback', bindingFallback: record },
  ];
  const items = historyItems(messages);
  assert.deepEqual(items.map((i) => i.kind), ['fallback', 'text', 'fallback']);
  assert.equal(fallbackNoticeText(items[2].fallback, c), fallbackNoticeText(items[0].fallback, c));
});

test('the chip renders its marker, and a failed catalog says it could not check', () => {
  state.providers = providers(
    { id: 'gw', name: 'Gateway', models: [{ id: 'm-new', name: 'New Model' }] },
  );
  state.agents = agents();
  const r = room('c_chip');
  r.info = missing();
  const host = mount(html`<${ModelPicker} room=${r} />`);
  try {
    assert.match(chip(host).textContent, /Old Model|m-old/);
    assert.match(chip(host).textContent, /· unavailable/);
  } finally { render(null, host); host.remove(); }

  state.providers = { items: [], status: 'error', error: 'nope' };
  const host2 = mount(html`<${ModelPicker} room=${r} />`);
  try {
    assert.equal(chip(host2).textContent.includes('unavailable'), false, 'a failed read claimed the model was gone');
    assert.equal(chip(host2).getAttribute('title'), COULD_NOT_CHECK);
    assert.ok([...host2.querySelectorAll('button')].some((b) => b.getAttribute('aria-label') === 'Retry checking this model'));
  } finally { render(null, host2); host2.remove(); }
});

test('the picker lists the missing row and one click rebinds to the fallback (S6)', async () => {
  state.providers = providers(
    { id: 'gw', name: 'Gateway', models: [{ id: 'm-new', name: 'New Model' }] },
  );
  state.agents = agents();
  const r = room('c_pick');
  r.id = 'c_pick';
  r.info = missing({ bindingFallback: { role: 'threads', providerId: 'gw', modelId: 'm-new' } });
  mockApi({ 'PATCH /api/conversations/c_pick': { id: 'c_pick', runtime: 'harness', providerId: 'gw', modelId: 'm-new', bindingStatus: 'ok' } });
  const host = mount(html`<${ModelPicker} room=${r} />`);
  try {
    chip(host).click();
    await sleep(30);
    const block = doc.querySelector('[data-binding-missing]');
    assert.ok(block, 'the missing row did not render');
    assert.match(block.textContent, /m-old — no longer available/);
    assert.match(block.textContent, /gone/, 'the stored provider id did not stand in for the deleted provider');
    const use = [...block.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Use New Model');
    assert.ok(use, 'the one-click fallback was missing');
    use.click();
    await sleep(30);
    const picked = selection(r);
    assert.deepEqual([picked.runtime, picked.providerId, picked.modelId], ['harness', 'gw', 'm-new'], 'the one click did not rebind the room');
  } finally { render(null, host); host.remove(); }
});

test('a channel-linked room gets no fallback sentence, because the wire withheld the preview', async () => {
  state.providers = providers({ id: 'gw', name: 'Gateway', models: [{ id: 'm-new', name: 'New Model' }] });
  state.agents = agents();
  const linked = room('c_linked');
  linked.id = 'c_linked';
  linked.info = missing(); // no bindingFallback: the room has a chat linked
  mockApi({ 'GET /api/conversations/c_linked/links': { data: [{ key: 'wa:1' }] } });
  const host = mount(html`<${Composer} room=${linked} />`);
  try {
    await sleep(40);
    assert.equal(doc.body.textContent.includes('nothing is set to fall back to'), false, 'a linked room was told nothing is set');
    assert.equal(doc.body.textContent.includes('Your next message will use'), false);
    assert.equal(host.querySelector('[data-binding-line]'), null);
    assert.ok(calls.some((c) => String(c.url).includes('/links')), 'the links read never ran');
  } finally { render(null, host); host.remove(); }

  // The same room with no link is where the sentence belongs.
  const loose = room('c_loose');
  loose.id = 'c_loose';
  loose.info = missing();
  mockApi({ 'GET /api/conversations/c_loose/links': { data: [] } });
  const host2 = mount(html`<${Composer} room=${loose} />`);
  try {
    await sleep(40);
    assert.match(doc.body.textContent, /nothing is set to fall back to/);
  } finally { render(null, host2); host2.remove(); }
});


test('a refetch applies a changed binding without a reload (B-143)', async () => {
  // The bug: sameRecords() compared a record without bindingStatus /
  // bindingFallback, so a provider deleted while the tab was open left the
  // page claiming binding=ok until a full reload. Each step below changes one
  // of those fields alone, so dropping either from RECORD_FIELDS fails here.
  const r = room('c_rebind');
  r.id = 'c_rebind';
  r.info = { id: 'c_rebind', runtime: 'harness', providerId: 'gw', modelId: 'm-old', bindingStatus: 'ok' };

  // Only the status moves: the deleted-provider case with no fallback role.
  mockApi({
    'GET /api/conversations/c_rebind': {
      id: 'c_rebind', runtime: 'harness', providerId: 'gw', modelId: 'm-old',
      bindingStatus: 'missing_provider',
    },
  });
  await loadInfo(r, { force: true });
  assert.equal(r.info.bindingStatus, 'missing_provider', 'a refetched bindingStatus was discarded as unchanged');

  // Only the preview moves.
  mockApi({
    'GET /api/conversations/c_rebind': {
      id: 'c_rebind', runtime: 'harness', providerId: 'gw', modelId: 'm-old',
      bindingStatus: 'missing_provider',
      bindingFallback: { role: 'threads', providerId: 'gw2', modelId: 'm-new' },
    },
  });
  await loadInfo(r, { force: true });
  assert.deepEqual(r.info.bindingFallback, { role: 'threads', providerId: 'gw2', modelId: 'm-new' }, 'a refetched bindingFallback was discarded as unchanged');

  // And a refetch that changes neither still leaves the same object in place.
  const before = r.info;
  await loadInfo(r, { force: true });
  assert.equal(r.info, before, 'an unchanged record was replaced');
});

test('the sidebar badge names the binding fact, and only for a broken one (B-143)', async () => {
  assert.equal(bindingFact({ bindingStatus: 'ok' }), '');
  assert.equal(bindingFact({ bindingStatus: 'missing_provider' }), "This room's model is no longer in the catalog.");
  assert.equal(bindingFact({ bindingStatus: 'missing_model' }), "This room's model is no longer in the catalog.");
  assert.equal(bindingFact({ bindingStatus: 'missing_agent' }), "This room's agent is gone.");

  const { Sidebar } = await import('../components/sidebar.js');
  const at = new Date().toISOString();
  state.projects = { items: [], status: 'ready', error: null };
  state.deleting = [];
  state.route = { view: 'home' };
  state.convs = {
    status: 'ready', error: null, total: 3, hasMore: false, more: false,
    items: [
      { id: 'c_ok', title: 'Healthy room', updatedAt: at, lifecycle: 'idle', runtime: 'harness', bindingStatus: 'ok', messageCount: 2 },
      { id: 'c_bad', title: 'Broken provider', updatedAt: at, lifecycle: 'idle', runtime: 'harness', bindingStatus: 'missing_provider', messageCount: 2 },
      { id: 'c_agent', title: 'Agent gone', updatedAt: at, lifecycle: 'idle', runtime: 'agent', agentId: 'gone', bindingStatus: 'missing_agent', messageCount: 2 },
    ],
  };
  const host = mount(html`<${Sidebar} />`);
  try {
    await sleep(30);
    const badges = [...doc.querySelectorAll('[data-binding-badge]')];
    assert.equal(badges.length, 2, 'the badge count does not match the broken rows');
    assert.deepEqual(badges.map((b) => b.getAttribute('aria-label')).sort(), [
      "This room's agent is gone.",
      "This room's model is no longer in the catalog.",
    ]);
    const okRow = [...doc.querySelectorAll('a[href="#/c/c_ok"]')][0];
    assert.equal(okRow?.querySelector('[data-binding-badge]'), null, 'a healthy room carried a badge');
  } finally { render(null, host); host.remove(); }
});

// The reply footer names who answered as "provider/model" — catalog names
// where they resolve, raw ids where they do not, and an agent's own model
// id verbatim.
test('replyName reads the catalogs for the reply footer', () => {
  const cat = {
    providers: providers(
      { id: 'openrouter', name: 'OpenRouter', models: [{ id: 'claude-sonnet-4.6', name: 'Claude Sonnet 4.6' }] },
    ),
    agents: agents({ id: 'devin', name: 'Devin' }),
  };
  assert.equal(replyName({ providerId: 'openrouter', modelId: 'claude-sonnet-4.6' }, cat), 'OpenRouter/Claude Sonnet 4.6');
  assert.equal(replyName({ providerId: 'gone', modelId: 'm1' }, cat), 'gone/m1');
  assert.equal(replyName({ agentId: 'devin', modelId: 'swe-2' }, cat), 'Devin/swe-2');
  assert.equal(replyName({ agentId: 'devin' }, cat), 'Devin');
  assert.equal(replyName(null, cat), '');
});
