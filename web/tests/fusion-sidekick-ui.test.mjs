// Chapter 2 of #453/#454: a fusion-owned room's chip, Model tab, and
// freshness after a fusion edit.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { rememberOptionCatalog, roomFusion, sideEffort } from '../lib/fusions.js';
import { threadSettingsLabel, ThreadSettingsChip } from '../components/threadsettings.js';
import { ModelBody } from '../components/pickers.js';

let ws;

const EFFORT = (current) => ({
  id: 'reasoning_effort', name: 'Reasoning effort', category: 'thought_level', type: 'select', current,
  choices: [
    { value: 'medium', name: 'Medium' },
    { value: 'high', name: 'High' },
    { value: 'xhigh', name: 'Extra High' },
  ],
});

const FUSION = (sidekickEffort) => ({
  id: 'fus_opus', name: 'OpusGrok',
  lead: { agentId: 'claude', modelId: 'opus', options: [{ id: 'reasoning_effort', value: 'high' }] },
  sidekick: {
    agentId: 'cursor', modelId: 'grok-4.7',
    options: sidekickEffort ? [{ id: 'reasoning_effort', value: sidekickEffort }] : [],
  },
});

const PROVIDER_FUSION = {
  id: 'fus_api', name: 'ApiPair',
  lead: { providerId: 'or', modelId: 'lead-m', effort: 'low' },
  sidekick: { providerId: 'or', modelId: 'side-m', effort: 'high' },
};

before(() => {
  mockApi({
    'GET /api/fusions': { items: [] },
    'GET /api/providers': { data: [] },
    'GET /api/agents': { data: [] },
    'GET /api/context': { estimate: 0, total: 0 },
    'GET /api/approval-rules': { data: [] },
    'GET /api/commands': { data: [] },
  });
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.agentModels = {
    cursor: { status: 'ready', report: 'ready', list: [{ id: 'grok-4.7', name: 'Grok 4.7', current: true }] },
    claude: { status: 'ready', report: 'ready', list: [{ id: 'opus', name: 'opus', current: true }] },
  };
  state.agents = { items: [{ id: 'cursor', name: 'Cursor' }, { id: 'claude', name: 'Claude Agent' }], status: 'ready', error: null };
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [
      { id: 'lead-m', name: 'Lead Model', listed: true, supportedEfforts: ['low', 'high'] },
      { id: 'side-m', name: 'Side Model', listed: true, supportedEfforts: ['low', 'high'] },
    ] }],
    status: 'ready', error: null,
  };
  state.fusions = { items: [FUSION('xhigh'), PROVIDER_FUSION], status: 'ready', error: null };
  state.route = { view: 'home', id: '' };
  ws.sent.length = 0;
  chat.navigate('#/');
});

const agentRoom = (info = {}, extra = {}) => ({
  id: 'c_side',
  sel: { runtime: 'agent', agentId: 'cursor', providerId: '', modelId: 'grok-4.7', effort: 'default', upstream: '' },
  info: { runtime: 'agent', agentId: 'cursor', modelId: 'grok-4.7', sidekickOf: 'c_lead', sideFusionId: 'fus_opus', ...info },
  agentOptions: { status: 'ready', list: [EFFORT('medium')], report: 'ready', error: null, at: 0, key: '', failures: 0, toastId: null },
  ctx: {},
  ...extra,
});

test('roomFusion owns a sidekick by sideFusionId and a lead by sel.fusionId', () => {
  const fusions = state.fusions;
  assert.equal(roomFusion({ sidekickOf: 'c_lead' }, {}, fusions), null);
  const side = roomFusion({ sidekickOf: 'c_lead', sideFusionId: 'fus_opus' }, {}, fusions);
  assert.equal(side.role, 'sidekick');
  assert.equal(side.side.options[0].value, 'xhigh');
  const unread = roomFusion({ fusionId: 'fus_opus' }, { fusionId: 'fus_opus' }, { items: [], status: 'loading' });
  assert.equal(unread.role, 'lead');
  assert.equal(unread.fusion, null);
  assert.equal(roomFusion({}, { fusionId: 'gone' }, { items: [], status: 'ready' }), null);
});

test('1 chip: sidekick xhigh wins over session medium, Extra High once the catalog is known', () => {
  const r = agentRoom();
  const before = threadSettingsLabel(r, {});
  assert.equal(before.model, 'Grok 4.7');
  assert.equal(before.detail, 'xhigh');
  assert.equal(before.text, 'Grok 4.7 · xhigh');
  assert.notEqual(before.detail, 'medium');
  rememberOptionCatalog('cursor', [EFFORT('medium')]);
  const after = threadSettingsLabel(r, {});
  assert.equal(after.text, 'Grok 4.7 · Extra High');
});

test('2 chip: sidekick medium shows the medium label', () => {
  state.fusions.items = [FUSION('medium')];
  rememberOptionCatalog('cursor', [EFFORT('medium')]);
  const l = threadSettingsLabel(agentRoom(), {});
  assert.equal(l.detail, 'Medium');
});

test('3 chip: a side with no effort pick shows no detail even if the session says medium', () => {
  state.fusions.items = [FUSION('')];
  const l = threadSettingsLabel(agentRoom(), {});
  assert.equal(l.detail, '');
  assert.equal(l.text, 'Grok 4.7');
});

test('4 chip and Model tab: unread fusion list shows no detail, Effort, or options', async () => {
  state.fusions = { items: [], status: 'loading', error: null };
  const r = agentRoom();
  const l = threadSettingsLabel(r, {});
  assert.equal(l.detail, '');
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ThreadSettingsChip} room=${r} />`, host);
  await sleep(40);
  host.querySelector('button[aria-haspopup="dialog"]').click();
  await sleep(40);
  const dlg = doc.querySelector('[role="dialog"]');
  assert.ok(dlg);
  assert.doesNotMatch(dlg.textContent, /Effort/);
  assert.equal(dlg.querySelector('select, [role="combobox"]'), null);
  render(null, host);
  host.remove();
});

test('5 chip: a lead shows the fusion name and the lead side effort', () => {
  rememberOptionCatalog('claude', [EFFORT('medium')]);
  const agentLead = {
    id: 'c_lead',
    sel: { runtime: 'agent', agentId: 'claude', modelId: 'opus', effort: 'low', fusionId: 'fus_opus' },
    info: { runtime: 'agent', agentId: 'claude', modelId: 'opus', fusionId: 'fus_opus', effort: 'low' },
    agentOptions: { status: 'ready', list: [EFFORT('medium')], report: 'ready' },
    ctx: {},
  };
  const a = threadSettingsLabel(agentLead, {});
  assert.equal(a.model, 'OpusGrok');
  assert.equal(a.detail, 'High');

  const providerLead = {
    id: 'c_plead',
    sel: { runtime: 'harness', providerId: 'or', modelId: 'lead-m', effort: 'high', fusionId: 'fus_api' },
    info: { runtime: 'harness', providerId: 'or', modelId: 'lead-m', fusionId: 'fus_api', effort: 'high' },
    agentOptions: { status: 'idle', list: [] },
    ctx: {},
  };
  const p = threadSettingsLabel(providerLead, {});
  assert.equal(p.model, 'ApiPair');
  assert.equal(p.detail, 'Low');
});

test('6 chip: provider sidekick effort high reads High', () => {
  const r = {
    id: 'c_pside',
    sel: { runtime: 'harness', providerId: 'or', modelId: 'side-m', effort: 'low' },
    info: { runtime: 'harness', providerId: 'or', modelId: 'side-m', sidekickOf: 'c_lead', sideFusionId: 'fus_api', effort: 'low' },
    agentOptions: { status: 'idle', list: [] },
    ctx: {},
  };
  const l = threadSettingsLabel(r, {});
  assert.equal(l.model, 'Side Model');
  assert.equal(l.detail, 'High');
});

test('7 gone fusion: sidekick shows its own value and the normal model list', async () => {
  const r = agentRoom({ sideFusionId: '' });
  r.info.effort = '';
  const l = threadSettingsLabel(r, {});
  assert.equal(l.detail, 'medium');
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ModelBody} room=${r} onClose=${() => {}} />`, host);
  await sleep(40);
  assert.ok(host.querySelector('input[placeholder="Search models"]'), 'gone fusion kept the model list');
  render(null, host);
  host.remove();
});

test('8 sidekick Model tab is the fusion summary only', async () => {
  const r = agentRoom();
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ModelBody} room=${r} onClose=${() => {}} />`, host);
  await sleep(40);
  assert.equal(host.querySelector('input[placeholder="Search models"]'), null);
  assert.equal(host.querySelector('[data-model-row]'), null);
  assert.match(host.textContent, /Lead/);
  assert.match(host.textContent, /Sidekick/);
  const edit = [...host.querySelectorAll('a')].find((a) => a.textContent.trim() === 'Edit fusion');
  assert.equal(edit?.getAttribute('href'), '#/settings/fusions/fus_opus');
  render(null, host);
  host.remove();
});

test('9 failed fusion list shows Retry that reads again', async () => {
  state.fusions = { items: [], status: 'error', error: 'offline' };
  let reads = 0;
  mockApi({
    'GET /api/fusions': () => { reads++; return { items: [FUSION('xhigh')] }; },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ModelBody} room=${agentRoom()} onClose=${() => {}} />`, host);
  await sleep(40);
  assert.match(host.textContent, /Could not read the fusion/);
  const retry = [...host.querySelectorAll('button')].find((b) => /Retry/.test(b.textContent));
  assert.ok(retry, 'Retry is missing');
  retry.click();
  await sleep(40);
  assert.ok(reads >= 1, 'Retry did not read the fusion list');
  render(null, host);
  host.remove();
});

test('10 a fusion notice re-reads the open sidekick and leaves other rooms alone', async () => {
  let infoReads = 0;
  let optionReads = 0;
  let model = 'grok-4.7';
  let sideEffort = 'xhigh';
  mockApi({
    'GET /api/fusions': () => ({ items: [FUSION(sideEffort)] }),
    'GET /api/conversations/c_side/messages': { messages: [{ id: 'm1', role: 'user', content: 'kept history' }], effectiveStart: 0, total: 1 },
    'GET /api/conversations/c_side/agent-options': () => { optionReads++; return { data: [EFFORT('medium')], status: 'ready' }; },
    'GET /api/conversations/c_side': () => {
      infoReads++;
      return { id: 'c_side', title: 'Side', runtime: 'agent', agentId: 'cursor', modelId: model, sidekickOf: 'c_lead', sideFusionId: 'fus_opus' };
    },
    'GET /api/conversations/c_plain/messages': { messages: [], effectiveStart: 0, total: 0 },
    'GET /api/conversations/c_plain': { id: 'c_plain', title: 'Plain', runtime: 'harness', providerId: 'or', modelId: 'lead-m' },
    'GET /api/conversations/c_lead': { id: 'c_lead', title: 'Lead', fusionId: 'fus_opus' },
  });
  chat.navigate('#/c/c_side');
  await sleep(80);
  const r = state.rooms.c_side;
  r.draft = 'keep this draft';
  const chipHost = doc.createElement('div');
  doc.body.appendChild(chipHost);
  render(html`<${ThreadSettingsChip} room=${r} />`, chipHost);
  await sleep(40);
  rememberOptionCatalog('cursor', [EFFORT('medium')]);

  infoReads = 0;
  optionReads = 0;
  model = 'grok-4.7';
  sideEffort = 'medium';
  ws.serve({ type: 'resource.changed', payload: { kind: 'fusion', id: 'fus_opus' } });
  await sleep(400);
  assert.equal(infoReads, 1, 'the open sidekick info was not read once');
  assert.equal(optionReads, 1, 'the open sidekick options were not read once');
  assert.equal(r.draft, 'keep this draft');
  assert.equal(threadSettingsLabel(r, {}).detail, 'Medium');
  render(html`<${ThreadSettingsChip} room=${r} />`, chipHost);
  await sleep(20);
  assert.match(chipHost.textContent, /Medium/);

  chat.navigate('#/c/c_plain');
  await sleep(80);
  const plainReads = calls.filter((c) => c.url === '/api/conversations/c_plain').length;
  ws.serve({ type: 'resource.changed', payload: { kind: 'fusion', id: 'fus_opus' } });
  await sleep(400);
  assert.equal(calls.filter((c) => c.url === '/api/conversations/c_plain').length, plainReads,
    'a fusion notice read a room that is not a sidekick');
  render(null, chipHost);
  chipHost.remove();
});

const OLD_EFFORT = {
  id: 'reasoning_effort', name: 'Reasoning effort', category: 'thought_level', type: 'select', current: 'medium',
  choices: [
    { value: 'medium', name: 'Medium' },
    { value: 'xhigh', name: 'Old Extra' },
  ],
};

const NEW_EFFORT = {
  id: 'reasoning_effort', name: 'Reasoning effort', category: 'thought_level', type: 'select', current: 'xhigh',
  choices: [
    { value: 'medium', name: 'Medium' },
    { value: 'xhigh', name: 'Extra High' },
  ],
};

const PAIR = (agentId, modelId) => ({
  id: 'fus_pair', name: 'Pair',
  lead: { agentId: 'agent-old', modelId: 'old-model', options: [{ id: 'reasoning_effort', value: 'medium' }] },
  sidekick: { agentId, modelId, options: [{ id: 'reasoning_effort', value: 'xhigh' }] },
});

test('11 fusion notice: chip names Extra High after the sidekick moves to agent-new', async () => {
  let agentId = 'agent-old';
  let modelId = 'old-model';
  state.agents = { items: [{ id: 'agent-old', name: 'Old' }, { id: 'agent-new', name: 'New' }], status: 'ready', error: null };
  state.agentModels = {
    'agent-old': { status: 'ready', report: 'ready', list: [{ id: 'old-model', name: 'old-model', current: true }] },
    'agent-new': { status: 'ready', report: 'ready', list: [{ id: 'new-model', name: 'new-model', current: true }] },
  };
  state.fusions = { items: [PAIR('agent-old', 'old-model')], status: 'ready', error: null };
  mockApi({
    'GET /api/fusions': () => ({ items: [PAIR(agentId, modelId)] }),
    'GET /api/conversations/c_side/messages': { messages: [{ id: 'm1', role: 'user', content: 'kept' }], effectiveStart: 0, total: 1 },
    'GET /api/conversations/c_side/agent-options': () => ({ data: [agentId === 'agent-new' ? NEW_EFFORT : OLD_EFFORT], status: 'ready' }),
    'GET /api/conversations/c_side': () => ({
      id: 'c_side', title: 'Side', runtime: 'agent', agentId, modelId,
      sidekickOf: 'c_lead', sideFusionId: 'fus_pair',
    }),
    'GET /api/conversations/c_lead': { id: 'c_lead', title: 'Lead', fusionId: 'fus_pair' },
  });
  rememberOptionCatalog('agent-old', [OLD_EFFORT]);
  chat.navigate('#/c/c_side');
  await sleep(80);
  const r = state.rooms.c_side;
  const chipHost = doc.createElement('div');
  doc.body.appendChild(chipHost);
  render(html`<${ThreadSettingsChip} room=${r} />`, chipHost);
  await sleep(40);

  agentId = 'agent-new';
  modelId = 'new-model';
  ws.serve({ type: 'resource.changed', payload: { kind: 'fusion', id: 'fus_pair' } });
  await sleep(400);
  render(html`<${ThreadSettingsChip} room=${r} />`, chipHost);
  await sleep(20);
  assert.equal(doc.querySelector('[role="dialog"]'), null, 'the Model tab was opened');
  assert.match(threadSettingsLabel(r, {}).text, /Extra High$/,
    `chip was ${threadSettingsLabel(r, {}).text}`);
  render(null, chipHost);
  chipHost.remove();
});

test('12 fusion notice leaves agent-old catalog names unchanged', async () => {
  let agentId = 'agent-old';
  let modelId = 'old-model';
  state.agents = { items: [{ id: 'agent-old', name: 'Old' }, { id: 'agent-new', name: 'New' }], status: 'ready', error: null };
  state.agentModels = {
    'agent-old': { status: 'ready', report: 'ready', list: [{ id: 'old-model', name: 'old-model', current: true }] },
    'agent-new': { status: 'ready', report: 'ready', list: [{ id: 'new-model', name: 'new-model', current: true }] },
  };
  state.fusions = { items: [PAIR('agent-old', 'old-model')], status: 'ready', error: null };
  mockApi({
    'GET /api/fusions': () => ({ items: [PAIR(agentId, modelId)] }),
    'GET /api/conversations/c_side/messages': { messages: [], effectiveStart: 0, total: 0 },
    'GET /api/conversations/c_side/agent-options': () => ({ data: [agentId === 'agent-new' ? NEW_EFFORT : OLD_EFFORT], status: 'ready' }),
    'GET /api/conversations/c_side': () => ({
      id: 'c_side', title: 'Side', runtime: 'agent', agentId, modelId,
      sidekickOf: 'c_lead', sideFusionId: 'fus_pair',
    }),
    'GET /api/conversations/c_lead': { id: 'c_lead', title: 'Lead', fusionId: 'fus_pair' },
  });
  rememberOptionCatalog('agent-old', [OLD_EFFORT]);
  chat.navigate('#/c/c_side');
  await sleep(80);

  agentId = 'agent-new';
  modelId = 'new-model';
  ws.serve({ type: 'resource.changed', payload: { kind: 'fusion', id: 'fus_pair' } });
  await sleep(400);
  assert.equal(sideEffort({ agentId: 'agent-old', options: [{ id: 'reasoning_effort', value: 'xhigh' }] }), 'Old Extra');
});

// An existing SSH room the owner moved back to "This computer" in the
// picker is still on its machine until the next message carries the move:
// agents and agent-carrying fusions stay listed, disabled, with the
// ssh_move reason. A draft has no stored machine, so local picks stay open.
test('13 ssh room moved to local: agents and agent fusions wait for the move', async () => {
  state.fusions.items = [
    { id: 'fus_acp', name: 'AcpApi', lead: { agentId: 'claude', modelId: 'opus' }, sidekick: { providerId: 'or', modelId: 'side-m' } },
    { id: 'fus_cap', name: 'ApiAcp', lead: { providerId: 'or', modelId: 'lead-m' }, sidekick: { agentId: 'cursor', modelId: 'grok-4.7' } },
    { id: 'fus_aap', name: 'ApiApi', lead: { providerId: 'or', modelId: 'lead-m' }, sidekick: { providerId: 'or', modelId: 'side-m' } },
  ];
  const room = {
    id: 'c_ssh',
    sel: { runtime: 'harness', agentId: '', providerId: 'or', modelId: 'lead-m', effort: 'default', upstream: '', environment: 'local', environmentTargetId: '' },
    info: { runtime: 'harness', providerId: 'or', modelId: 'lead-m', environment: 'ssh', environmentTargetId: 'ssh_1' },
    ctx: {},
  };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${ModelBody} room=${room} onClose=${() => {}} />`, host);
    await sleep(40);

    const chip = (name) => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === name);
    chip('Fusions').dispatchEvent(new Ev('click', { bubbles: true }));
    await sleep(40);

    const fusionRow = (name) => [...host.querySelectorAll('[data-fusion-row]')]
      .find((b) => b.textContent.includes(name));
    const reason = 'Send a message on this computer first';
    for (const name of ['AcpApi', 'ApiAcp']) {
      const row = fusionRow(name);
      assert.ok(row, name + ' row missing');
      assert.notEqual(row.getAttribute('disabled'), null, name + ' stayed enabled');
      assert.equal(row.getAttribute('title'), reason, name + ' reason');
    }
    const api = fusionRow('ApiApi');
    assert.ok(api, 'ApiApi row missing');
    assert.equal(api.getAttribute('disabled'), null, 'ApiApi was disabled');

    chip('All').dispatchEvent(new Ev('click', { bubbles: true }));
    const search = host.querySelector('input[placeholder="Search models"]');
    search.value = 'opus';
    search.dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(40);
    const modelRows = [...host.querySelectorAll('[data-model-row]')];
    assert.ok(modelRows.length > 0, 'no agent model rows for "opus"');
    for (const row of modelRows) {
      assert.notEqual(row.getAttribute('disabled'), null, 'agent row stayed enabled: ' + row.textContent);
      assert.equal(row.getAttribute('title'), reason);
    }

    search.value = 'Lead Model';
    search.dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(40);
    const lead = [...host.querySelectorAll('[data-model-row]')].find((b) => b.textContent.includes('Lead Model'));
    assert.ok(lead, 'provider model row missing');
    assert.equal(lead.getAttribute('disabled'), null, 'provider model was disabled');
  } finally {
    render(null, host);
    host.remove();
  }

  // A draft has no stored machine: the same local pick leaves agents open.
  const draft = {
    id: '',
    sel: { runtime: 'harness', agentId: '', providerId: 'or', modelId: 'lead-m', effort: 'default', upstream: '', environment: 'local', environmentTargetId: '' },
    info: {},
    ctx: {},
  };
  const host2 = doc.createElement('div');
  doc.body.appendChild(host2);
  try {
    render(html`<${ModelBody} room=${draft} onClose=${() => {}} />`, host2);
    await sleep(40);
    const search = host2.querySelector('input[placeholder="Search models"]');
    search.value = 'opus';
    search.dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(40);
    const rows = [...host2.querySelectorAll('[data-model-row]')];
    assert.ok(rows.length > 0, 'draft: no agent model rows for "opus"');
    for (const row of rows) {
      assert.equal(row.getAttribute('disabled'), null, 'draft agent row disabled: ' + row.textContent);
    }
  } finally {
    render(null, host2);
    host2.remove();
  }
});

// #529: the critic is a room like the sidekick — roomFusion reads its
// mark, the summary links its thread, and the strip says its own words.

const CRITIC_FUSION = {
  id: 'fus_crit', name: 'CriticPair',
  lead: { providerId: 'or', modelId: 'lead-m', effort: 'low' },
  sidekick: { providerId: 'or', modelId: 'side-m', effort: 'high' },
  critic: { providerId: 'or', modelId: 'critic-m', effort: 'high' },
  criticRoom: 'new',
};

test('roomFusion owns a critic room by criticOf and reads its side', () => {
  state.fusions.items = [CRITIC_FUSION];
  const room = roomFusion({ criticOf: 'c_lead', sideFusionId: 'fus_crit' }, {}, state.fusions);
  assert.equal(room.role, 'critic');
  assert.equal(room.id, 'fus_crit');
  assert.equal(room.side.modelId, 'critic-m');
  assert.equal(roomFusion({ criticOf: 'c_lead' }, {}, state.fusions), null, 'no fusion id means no owner');
  // The lead room still reads as the lead, whatever sides exist.
  const lead = roomFusion({ fusionId: 'fus_crit' }, { fusionId: 'fus_crit' }, state.fusions);
  assert.equal(lead.role, 'lead');
});

test('the fusion summary links each side thread the lead names, and a side room links its lead', async () => {
  state.fusions.items = [CRITIC_FUSION];
  const leadRoom = {
    id: 'c_lead_sum',
    sel: { runtime: 'harness', providerId: 'or', modelId: 'lead-m', effort: 'low', fusionId: 'fus_crit' },
    info: { runtime: 'harness', providerId: 'or', modelId: 'lead-m', fusionId: 'fus_crit', sidekickId: 'c_side', criticId: 'c_crit' },
    agentOptions: { status: 'idle', list: [] },
    ctx: {},
  };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${ModelBody} room=${leadRoom} onClose=${() => {}} />`, host);
    await sleep(40);
    const links = [...host.querySelectorAll('a')].map((a) => [a.textContent.trim(), a.getAttribute('href')]);
    assert.ok(links.some(([t, h]) => t === 'Sidekick thread' && h === '#/c/c_side'), `sidekick link missing: ${JSON.stringify(links)}`);
    assert.ok(links.some(([t, h]) => t === 'Critic thread' && h === '#/c/c_crit'), `critic link missing: ${JSON.stringify(links)}`);
    assert.ok(!links.some(([t]) => t === 'Lead thread'), 'the lead room grew a link to itself');

    // A critic room's summary links back to its lead through criticOf.
    const criticRoom = {
      id: 'c_crit_sum',
      sel: { runtime: 'harness', providerId: 'or', modelId: 'critic-m', effort: 'high' },
      info: { runtime: 'harness', providerId: 'or', modelId: 'critic-m', criticOf: 'c_lead_sum', sideFusionId: 'fus_crit' },
      agentOptions: { status: 'idle', list: [] },
      ctx: {},
    };
    render(html`<${ModelBody} room=${criticRoom} onClose=${() => {}} />`, host);
    await sleep(40);
    const back = [...host.querySelectorAll('a')].find((a) => a.textContent.trim() === 'Lead thread');
    assert.equal(back?.getAttribute('href'), '#/c/c_lead_sum', 'the critic room did not link its lead');
    assert.ok(![...host.querySelectorAll('a')].some((a) => /thread$/.test(a.textContent.trim()) && a.textContent.trim() !== 'Lead thread'),
      'a side room listed side links');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('the strip gives each side its own words, and a cleared critic room says it empties', async () => {
  const { SideStrip } = await import('../components/chat.js');
  state.fusions.items = [CRITIC_FUSION];
  const room = (info) => ({
    id: info.sidekickOf ? 'c_sk' : 'c_cr',
    sel: { runtime: 'harness', providerId: 'or', modelId: 'side-m', effort: 'high' },
    info,
    ctx: {},
  });
  const strip = (r) => {
    const host = doc.createElement('div');
    doc.body.appendChild(host);
    render(html`<${SideStrip} room=${r} />`, host);
    const wide = host.querySelector('span[title]')?.getAttribute('title') || '';
    const text = host.textContent;
    render(null, host);
    host.remove();
    return { wide, text };
  };

  const sidekick = strip(room({ sidekickOf: 'c_lead', sideFusionId: 'fus_crit' }));
  assert.equal(sidekick.wide, 'Fusion sidekick. Its lead hands it work here; a message you type goes to the sidekick only.');
  assert.ok(sidekick.text.includes('Sidekick thread — what you type here goes to the sidekick, not the lead.'), 'the narrow line is missing');

  const criticNew = strip(room({ criticOf: 'c_lead', sideFusionId: 'fus_crit' }));
  assert.equal(criticNew.wide, 'Fusion critic. Its lead asks for reviews here, and the room is emptied before each one. A message you type goes to the critic only.',
    'a critic room that empties before each review did not say so');
  assert.ok(criticNew.text.includes('Critic thread — what you type here goes to the critic, not the lead.'), 'the narrow line is missing');

  state.fusions.items = [{ ...CRITIC_FUSION, criticRoom: 'reuse' }];
  const criticReuse = strip(room({ criticOf: 'c_lead', sideFusionId: 'fus_crit' }));
  assert.equal(criticReuse.wide, 'Fusion critic. Its lead asks for reviews here; a message you type goes to the critic only.',
    'a reused critic room still claimed it empties');
});
