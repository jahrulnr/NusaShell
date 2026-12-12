// B-133: composite catalog ids collapse to one short-id row; effort splits out.
import { calls, mockApi, sleep } from './env.mjs';
import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { parseCompositeModelId, shortModelName, groupCatalogModels, modelRowId } from '../lib/models.js';
import { installDOM, doc } from './dom.mjs';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { Models } from '../components/models.js';
import { resetModelPresets } from '../lib/modelpresets.js';

installDOM();

test('composite ids split into a short base and bracket params', () => {
  assert.deepEqual(parseCompositeModelId('gpt-6-luna[max]'), {
    base: 'gpt-6-luna', params: { reasoning_effort: 'max' }, composite: true,
  });
  assert.deepEqual(parseCompositeModelId('gpt-6-luna[context=256k,reasoning_effort=high,fast=true]'), {
    base: 'gpt-6-luna',
    params: { context: '256k', reasoning_effort: 'high', fast: 'true' },
    composite: true,
  });
  assert.deepEqual(parseCompositeModelId('gpt-6-luna'), {
    base: 'gpt-6-luna', params: {}, composite: false,
  });
});

test('groupCatalogModels keeps one Luna row and lists split efforts', () => {
  const rows = groupCatalogModels([
    { id: 'gpt-6-luna[low]', name: '6 Luna (low)' },
    { id: 'gpt-6-luna[medium]', name: '6 Luna (medium)', current: true },
    { id: 'gpt-6-luna[high]', name: '6 Luna (high)' },
    { id: 'gpt-6-luna[xhigh]', name: '6 Luna (xhigh)' },
    { id: 'gpt-6-luna[max]', name: '6 Luna (max)' },
    { id: 'gpt-5.6-luna[high]', name: '5.6 Luna (high)' },
  ], { source: 'agent' });
  assert.equal(rows.length, 2);
  const luna6 = rows.find((r) => r.id === 'gpt-6-luna');
  assert.ok(luna6);
  assert.equal(luna6.name, '6 Luna');
  assert.equal(luna6.current, true);
  assert.equal(luna6.source, 'agent');
  assert.deepEqual(luna6.efforts, ['low', 'medium', 'high', 'xhigh', 'max']);
  assert.equal(luna6.fromComposite, true);
  assert.equal(modelRowId('gpt-6-luna[max]'), 'gpt-6-luna');
  assert.equal(shortModelName('6 Luna (max)', 'gpt-6-luna'), '6 Luna');
});

test('a short id already in the catalog wins the name and stays one row', () => {
  const rows = groupCatalogModels([
    { id: 'gpt-6-luna', name: '6 Luna' },
    { id: 'gpt-6-luna[max]', name: '6 Luna (max)' },
  ], { source: 'agent' });
  assert.equal(rows.length, 1);
  assert.equal(rows[0].id, 'gpt-6-luna');
  assert.equal(rows[0].name, '6 Luna');
  assert.equal(rows[0].hasShort, true);
  assert.deepEqual(rows[0].efforts, ['max']);
});

test('the guard role offers provider models only, with no agent and no effort', async () => {
  const { ROLES, rolePicker } = await import('../components/models.js');
  const { rolePatch, roleLeaves } = await import('../lib/settings.js');
  const guard = ROLES.find((r) => r.id === 'guard');
  assert.ok(guard, 'guard role missing');
  assert.equal(guard.title, 'Guard');
  assert.ok(!guard.agents, 'guard role must not take an agent');
  assert.ok(!guard.effort, 'guard role must not take an effort');
  const providers = [{ id: 'or', name: 'OpenRouter', models: [
    { id: 'fast', name: 'Fast', modelType: 'decision' }, { id: 'chat', name: 'Chat', modelType: 'text' }] }];
  const agents = [{ id: 'claude', name: 'Claude' }];
  const options = rolePicker(guard, providers, agents, null);
  const flat = options.flatMap((o) => o.options || [o]);
  assert.ok(flat.some((o) => o.value === 'p:or\nfast'), `provider model not offered: ${JSON.stringify(flat)}`);
  assert.ok(!flat.some((o) => o.value === 'p:or\nchat'), 'a text model was offered to the guard role');
  assert.ok(!flat.some((o) => String(o.value).startsWith('a:')), 'an agent was offered to the guard role');
  assert.deepEqual(roleLeaves(guard), ['models.guard.provider', 'models.guard.model']);
  assert.deepEqual(rolePatch(guard, { provider: 'or', model: 'fast' }), { 'models.guard.provider': 'or', 'models.guard.model': 'fast' });
});

// A declared zero rate card is the only thing the picker calls free:
// paid and undeclared models carry no suffix, the free filter offers
// declared-free models only, and a current binding stays selectable.
test('rolePicker marks declared-free models and filters to them', async () => {
  const { ROLES, rolePicker } = await import('../components/models.js');
  const utility = ROLES.find((r) => r.id === 'utility');
  const threads = ROLES.find((r) => r.id === 'threads');
  const providers = [{ id: 'or', name: 'OpenRouter', models: [
    { id: 'free-one', name: 'Free One', modelType: 'text', free: true },
    { id: 'paid-one', name: 'Paid One', modelType: 'text', free: false },
    { id: 'unknown-one', name: 'Unknown One', modelType: 'text' },
  ] }];
  const flat = (options) => options.flatMap((o) => o.options || [o]);

  const all = flat(rolePicker(utility, providers, [], null));
  const text = Object.fromEntries(all.filter((o) => String(o.value).startsWith('p:')).map((o) => [o.value, o.text]));
  assert.equal(text['p:or\nfree-one'], 'Free One · Free');
  assert.equal(text['p:or\npaid-one'], 'Paid One', 'a declared non-free card carries no suffix');
  assert.equal(text['p:or\nunknown-one'], 'Unknown One', 'an undeclared price is not free');

  const free = flat(rolePicker(utility, providers, [], null, { status: 'ready', items: [] }, true));
  const freeValues = free.map((o) => o.value);
  assert.ok(freeValues.includes('p:or\nfree-one'), 'the declared-free model stays offered');
  assert.ok(!freeValues.includes('p:or\npaid-one'), 'paid models leave the free filter');
  assert.ok(!freeValues.includes('p:or\nunknown-one'), 'undeclared models leave the free filter');

  // A current paid binding is not dropped by the filter and is not
  // relabeled free.
  const kept = flat(rolePicker(utility, providers, [], { provider: 'or', model: 'paid-one' }, { status: 'ready', items: [] }, true));
  const keptEntry = kept.find((o) => o.value === 'p:or\npaid-one');
  assert.ok(keptEntry, 'the current paid model must stay selectable');
  assert.equal(keptEntry.text, 'OpenRouter · Paid One');

  // Agents and fusions have no free API rate card: the filter offers
  // models only, while an assigned agent keeps its own entry.
  const agentProviders = [{ id: 'or', name: 'OpenRouter', models: [
    { id: 'free-one', name: 'Free One', modelType: 'text', free: true }] }];
  const filtered = flat(rolePicker(threads, agentProviders,
    [{ id: 'ag', name: 'Agent' }], null, { status: 'ready', items: [{ id: 'fu', name: 'Fusion' }] }, true));
  assert.ok(!filtered.some((o) => String(o.value).startsWith('a:') || String(o.value).startsWith('f:')),
    'agents and fusions are not free-filtered in');
  const agentKept = flat(rolePicker(threads, agentProviders,
    [{ id: 'ag', name: 'Agent' }], { agent: 'ag', provider: '', model: '', fusion: '' },
    { status: 'ready', items: [] }, true));
  assert.ok(agentKept.some((o) => o.value === 'a:ag' && o.text === 'Agent'), 'an assigned agent stays selectable');

  // A current fusion binding survives the free filter under its catalog
  // name, not its raw id.
  const fusionKept = flat(rolePicker(threads, agentProviders, [],
    { agent: '', provider: '', model: '', fusion: 'fu' },
    { status: 'ready', items: [{ id: 'fu', name: 'Fusion' }] }, true));
  const fusionEntry = fusionKept.find((o) => o.value === 'f:fu');
  assert.ok(fusionEntry, 'the current fusion stays selectable under the free filter');
  assert.equal(fusionEntry.text, 'Fusion');
});

// ---------- the Utility card's connection presets ----------

const PRESETS = [
  { id: 'openrouter', title: 'OpenRouter', why: 'One API key reaches many models. OpenRouter offers a free tier with rate limits.',
    endpoint: 'https://openrouter.ai/api/v1', style: 'completion',
    needsKey: true, local: false, custom: false },
  { id: 'gemini-studio', title: 'Google AI Studio', why: 'A free API key from Google AI Studio.',
    endpoint: 'https://generativelanguage.googleapis.com/v1beta', style: 'generatecontent',
    needsKey: true, local: false, custom: false },
  { id: 'ollama', title: 'Ollama (this machine)', why: 'Runs on this computer, so nothing leaves it.',
    endpoint: 'http://localhost:11434/v1', style: 'completion',
    needsKey: false, local: true, custom: false },
  { id: 'openai-compatible', title: 'Any OpenAI-compatible host', why: 'Any host that speaks /chat/completions.',
    endpoint: '', style: 'completion', needsKey: false, local: false, custom: true },
];

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

let host;

beforeEach(() => {
  // A fresh install: nothing connected, the only state the Utility card
  // offers the free or local presets in.
  state.providers = { items: [], status: 'ready', error: null };
  state.agents = { items: [], status: 'ready', error: null };
  state.agentModels = {};
  resetModelPresets();
  doc.body.textContent = '';
});

afterEach(() => {
  if (host) render(null, host);
  host = null;
});

function mountModels() {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Models} />`, host);
  return host;
}

const modelsApi = (presets) => mockApi({
  'GET /api/settings': {},
  'GET /api/model-presets': presets,
});

test('a fresh install sees the connection presets on the utility card, and no other role does', async () => {
  modelsApi({ data: PRESETS });
  mountModels();
  await until(() => doc.body.textContent.includes('Google AI Studio'), 'the presets never rendered');

  assert.equal((doc.body.textContent.match(/A free or local model is enough to start/g) || []).length, 1, 'the preset block renders once — inside the utility card only');

  const utility = [...doc.querySelectorAll('section')].find((s) => s.textContent.includes('Small jobs for the app'));
  assert.ok(utility, 'the utility card is missing');
  for (const title of ['OpenRouter', 'Google AI Studio', 'Ollama (this machine)', 'Any OpenAI-compatible host']) {
    assert.ok(utility.textContent.includes(title), `the preset ${title} sits inside the utility card`);
  }
  const others = [...doc.querySelectorAll('section')].filter((s) => s !== utility);
  // "OpenRouter" alone is ambiguous — the guard card's own description names
  // it — so the preset's why-line is the unique marker.
  assert.ok(!others.some((s) => s.textContent.includes('One API key reaches many models')), 'no other role card shows the presets');

  const links = [...utility.querySelectorAll('a')].filter((a) => a.textContent.trim() === 'Connect');
  assert.deepEqual(links.map((a) => a.getAttribute('href')).sort(), [
    '#/settings/providers/new',
    '#/settings/providers/new?preset=openrouter',
    '#/settings/providers/new?preset=gemini-studio',
    '#/settings/providers/new?preset=ollama',
  ].sort());
});

test('one provider hides the offer, and no preset request is made', async () => {
  modelsApi({ data: PRESETS });
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'chat', name: 'Chat', modelType: 'text' }] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => doc.body.textContent.includes('Small jobs for the app'), 'the utility card never rendered');
  await sleep(50); // let a preset read, if one happened, settle before asserting it did not

  assert.ok(!doc.body.textContent.includes('A free or local model'), 'a configured install is not offered free models');
  assert.ok(!doc.body.textContent.includes('Google AI Studio'));
  assert.equal(calls.filter((c) => c.url === '/api/model-presets').length, 0, 'the presets are not even fetched');
});

test('an agent alone hides the offer too', async () => {
  modelsApi({ data: PRESETS });
  state.agents = { items: [{ id: 'claude', name: 'Claude' }], status: 'ready', error: null };
  mountModels();
  await until(() => doc.body.textContent.includes('Small jobs for the app'), 'the utility card never rendered');
  await sleep(50);

  assert.ok(!doc.body.textContent.includes('Google AI Studio'), 'an ACP agent counts as connected');
});

test('a provider list that failed to read does not offer free models', async () => {
  modelsApi({ data: PRESETS });
  // Unknown is not empty: a failed read must not be read as "nothing connected".
  state.providers = { items: [], status: 'error', error: 'providers down' };
  mountModels();
  await until(() => doc.body.textContent.includes('Small jobs for the app'), 'the utility card never rendered');
  await sleep(50);

  assert.ok(!doc.body.textContent.includes('Google AI Studio'), 'a failed provider read hides the offer');
});

test('a failed preset read shows one line and leaves the picker alone', async () => {
  modelsApi([500, { code: 'internal', detail: 'preset store down' }]);
  mountModels();
  await until(() => doc.body.textContent.includes('Utility'), 'the models page never rendered');
  await until(() => doc.body.textContent.includes('preset store down'), 'the preset error never rendered');

  assert.equal((doc.body.textContent.match(/Retry/g) || []).length, 1, 'one retry, on the preset line');
  assert.ok(doc.querySelector('select[aria-label="Utility"]'), 'the utility picker must survive a preset failure');
  assert.ok(!doc.body.textContent.includes('Google AI Studio'), 'no presets after a failed read');
});

test('an empty preset list renders no block at all', async () => {
  modelsApi({ data: [] });
  mountModels();
  await until(() => doc.body.textContent.includes('Utility'), 'the models page never rendered');
  await sleep(50); // let the preset fetch settle before asserting absence

  assert.ok(!doc.body.textContent.includes('A free or local model'), 'no intro without presets');
  assert.ok(!doc.body.textContent.includes('Google AI Studio'));
  assert.ok(doc.querySelector('select[aria-label="Utility"]'), 'the picker is untouched');
});

// ---------- the free-models filter on a role card ----------

test('the free filter empties a role with no declared-free model, writes nothing, and toggles back', async () => {
  modelsApi({ data: [] });
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [
      { id: 'm1', name: 'Model One', modelType: 'text' }, // no free flag: undeclared
    ] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => doc.body.textContent.includes('Small jobs for the app'), 'the utility card never rendered');

  const utilityNow = () => [...doc.querySelectorAll('section')].find((s) => s.textContent.includes('Small jobs for the app'));
  const freeBoxNow = () => [...utilityNow().querySelectorAll('button')].find((b) => b.textContent.includes('Free models only'));
  const utility = utilityNow();
  const freeBox = freeBoxNow();
  assert.ok(freeBox, 'the utility card has no free-models checkbox');
  assert.ok(!utility.textContent.includes('No connected provider declares a free model'), 'no empty note before filtering');

  freeBox.click();
  await until(() => utilityNow().textContent.includes('No connected provider declares a free model for this role.'),
    'the free-empty note never rendered');
  assert.equal(calls.filter((c) => c.method === 'PATCH' && c.url === '/api/settings').length, 0,
    'the filter is a view state — it must not write settings');
  freeBoxNow().click();
  await until(() => !utilityNow().textContent.includes('No connected provider declares a free model'),
    'the empty note survived toggling the filter off');
});
