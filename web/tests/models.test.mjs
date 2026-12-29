// B-133: composite catalog ids collapse to one short-id row; effort splits out.
import { calls, mockApi, sleep } from './env.mjs';
import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { parseCompositeModelId, shortModelName, groupCatalogModels, modelRowId, variantModelId, variantOptions, variantRepick } from '../lib/models.js';
import { installDOM, doc, Ev } from './dom.mjs';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { Models } from '../components/models.js';
import { resetModelPresets } from '../lib/modelpresets.js';
import { offlineSnapshot, resetOffline } from '../lib/offline.js';
import { openSetting } from '../lib/settings-target.js';
import { ACP_CONTACT_DETAIL, ACP_CONTACT_RISK, ROLE_OFF } from '../lib/disclosures.js';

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

test('the utility role offers an agent with its model pick, and no effort or fusion', async () => {
  const { ROLES, rolePicker } = await import('../components/models.js');
  const { rolePatch, roleLeaves } = await import('../lib/settings.js');
  const utility = ROLES.find((r) => r.id === 'utility');
  assert.ok(utility, 'utility role missing');
  assert.ok(utility.agents, 'utility role must take an agent');
  assert.ok(!utility.effort, 'utility role must not take an effort');
  assert.ok(!utility.fusions, 'utility role must not take a fusion');
  const providers = [{ id: 'or', name: 'OpenRouter', models: [
    { id: 'fast', name: 'Fast', modelType: 'text' }] }];
  const agents = [{ id: 'claude', name: 'Claude' }];
  const flat = rolePicker(utility, providers, agents, null).flatMap((o) => o.options || [o]);
  assert.ok(flat.some((o) => o.value === 'a:claude'), 'an agent was not offered to the utility role');
  assert.ok(flat.some((o) => o.value === 'p:or\nfast'), 'a provider model was not offered to the utility role');
  assert.deepEqual(roleLeaves(utility), ['models.utility.provider', 'models.utility.model', 'models.utility.agent']);
  assert.deepEqual(rolePatch(utility, { agent: 'claude', provider: '', model: 'sonnet' }),
    { 'models.utility.provider': '', 'models.utility.model': 'sonnet', 'models.utility.agent': 'claude' });
});

// The server's free verdict is the only thing the picker calls free:
// a declared card shows its rate, an undeclared price reads "No price
// listed", the free filter offers free models only, and a current
// binding stays selectable.
test('rolePicker marks free models and filters to them', async () => {
  const { ROLES, rolePicker } = await import('../components/models.js');
  const utility = ROLES.find((r) => r.id === 'utility');
  const threads = ROLES.find((r) => r.id === 'threads');
  const providers = [{ id: 'or', name: 'OpenRouter', models: [
    { id: 'free-one', name: 'Free One', modelType: 'text', free: true },
    { id: 'paid-one', name: 'Paid One', modelType: 'text', free: false, pricing: { inputPerMillionUsd: 1, outputPerMillionUsd: 2 } },
    { id: 'unknown-one', name: 'Unknown One', modelType: 'text' },
  ] }];
  const flat = (options) => options.flatMap((o) => o.options || [o]);

  const all = flat(rolePicker(utility, providers, [], null));
  const text = Object.fromEntries(all.filter((o) => String(o.value).startsWith('p:')).map((o) => [o.value, o.text]));
  assert.equal(text['p:or\nfree-one'], 'Free One · Free');
  assert.equal(text['p:or\npaid-one'], 'Paid One · $1 in · $2 out', 'a declared card shows its rate');
  assert.equal(text['p:or\nunknown-one'], 'Unknown One · No price listed', 'an undeclared price is unknown, not free');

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
  assert.equal(keptEntry.text, 'OpenRouter · Paid One · $1 in · $2 out');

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

test('rolePicker labels each model with its three-state price', async () => {
  const { ROLES, rolePicker } = await import('../components/models.js');
  const utility = ROLES.find((r) => r.id === 'utility');
  const providers = [{ id: 'or', name: 'OpenRouter', models: [
    { id: 'free-zero', name: 'Zero Card', modelType: 'text', free: true, pricing: { inputPerMillionUsd: 0, outputPerMillionUsd: 0, otherCharges: false }, away: 'cloud_provider' },
    { id: 'free-name', name: 'Name Free', modelType: 'text', free: true, away: 'cloud_provider' },
    { id: 'paid', name: 'Paid Model', modelType: 'text', free: false, pricing: { inputPerMillionUsd: 1, outputPerMillionUsd: 2 }, away: 'cloud_provider' },
    { id: 'other-charge', name: 'Other Charge', modelType: 'text', free: false, pricing: { otherCharges: true }, away: 'cloud_provider' },
    { id: 'unknown', name: 'Unknown', modelType: 'text', away: 'cloud_provider' },
    { id: 'local', name: 'Local', modelType: 'text', free: true, away: '' },
  ] }];
  const flat = rolePicker(utility, providers, [], null).flatMap((o) => o.options || [o]);
  const text = Object.fromEntries(flat.filter((o) => String(o.value).startsWith('p:')).map((o) => [o.value, o.text]));
  assert.equal(text['p:or\nfree-zero'], 'Zero Card · Free');
  assert.equal(text['p:or\nfree-name'], 'Name Free · Free');
  assert.equal(text['p:or\npaid'], 'Paid Model · $1 in · $2 out');
  assert.equal(text['p:or\nother-charge'], 'Other Charge · Paid');
  assert.equal(text['p:or\nunknown'], 'Unknown · No price listed');
  assert.equal(text['p:or\nlocal'], 'Local · Free', 'a model on this machine is free by the server verdict');
});

test('rolePicker carries each provider model id as the option search text', async () => {
  const { ROLES, rolePicker } = await import('../components/models.js');
  const threads = ROLES.find((r) => r.id === 'threads');
  const providers = [{ id: 'ts', name: 'TypeSafe', models: [
    { id: 'typesafe/jev-1.13', name: 'TypeSafe: Jev 1.13', modelType: 'text' }] }];
  const options = rolePicker(threads, providers,
    [{ id: 'ag', name: 'Agent' }], null,
    { status: 'ready', items: [{ id: 'fu', name: 'Fusion' }] });
  const flat = options.flatMap((o) => o.options || [o]);
  const model = flat.find((o) => o.value === 'p:ts\ntypesafe/jev-1.13');
  assert.equal(model.search, 'typesafe/jev-1.13');
  for (const v of ['a:ag', 'f:fu', '']) {
    const o = flat.find((x) => x.value === v);
    assert.ok(o && !('search' in o), `${v || 'the none option'} must not carry a search field`);
  }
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
  state.fusions = { items: [], status: 'ready', error: null };
  resetModelPresets();
  doc.body.textContent = '';
});

afterEach(() => {
  if (host) render(null, host);
  host = null;
});

function mountModels(arg) {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Models} arg=${arg} />`, host);
  return host;
}

const modelsApi = (presets) => mockApi({
  'GET /api/settings': {},
  'GET /api/model-presets': presets,
});

test('a fresh install offers free or local connections on every role nothing can serve', async () => {
  modelsApi({ data: PRESETS });
  mountModels();
  await until(() => doc.body.textContent.includes('Free or local provider connections'), 'the preset offer never rendered');

  // Every unassigned role on the text tab can be served by nothing: agents,
  // chat, utility, guard, embedding, rerank, and vision all show the offer.
  for (const title of ['New threads', 'Chat channels', 'Utility', 'Guard', 'Embedding', 'Rerank', 'Vision']) {
    assert.ok(roleCard(title)?.textContent.includes('Free or local provider connections'), `${title} does not offer the presets`);
  }
  // One memoized fetch serves every card on the page.
  await until(() => calls.some((c) => c.url === '/api/model-presets'), 'the preset fetch never happened');
  await sleep(20); // let every card's effect ask for the same memoized promise
  assert.equal(calls.filter((c) => c.url === '/api/model-presets').length, 1, 'the presets are fetched once for all cards');
  // The offer no longer explains kinds; the popover carries the one
  // remaining line about picking the model afterwards.
  const utility = roleCard('Utility');
  const offerBtn = [...utility.querySelectorAll('button')].find((b) => b.textContent.includes('Free or local provider connections'));
  assert.ok(offerBtn, 'the utility offer button is missing');
  assert.equal(offerBtn.getAttribute('aria-haspopup'), 'dialog', 'the offer announces a dialog');
  assert.equal(offerBtn.getAttribute('aria-expanded'), 'false', 'the offer starts closed');
  assert.equal([...utility.querySelectorAll('a')].filter((a) => a.textContent.trim() === 'Connect').length, 0,
    'preset links stay out of the layout until the offer opens');
  offerBtn.click();
  await until(() => [...utility.querySelectorAll('a')].filter((a) => a.textContent.trim() === 'Connect').length === 4,
    'the preset links never opened');
  assert.equal(offerBtn.getAttribute('aria-expanded'), 'true');
  assert.ok(utility.querySelector('[role="dialog"]')?.textContent.includes('You still pick the model here afterwards.'),
    'the popover lost its pick-the-model line');
  assert.ok(!utility.textContent.includes('Connecting one adds a provider'), 'the old explainer paragraph survived');
  const links = [...utility.querySelectorAll('a')].filter((a) => a.textContent.trim() === 'Connect');
  assert.deepEqual(links.map((a) => a.getAttribute('href')).sort(), [
    '#/settings/providers/new',
    '#/settings/providers/new?preset=openrouter',
    '#/settings/providers/new?preset=gemini-studio',
    '#/settings/providers/new?preset=ollama',
  ].sort());
});

test('a provider that fits a role hides its offer; roles it cannot fill keep it', async () => {
  modelsApi({ data: PRESETS });
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'chat', name: 'Chat', modelType: 'text' }] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => roleCard('Embedding')?.textContent.includes('Free or local provider connections'), 'the offer never rendered on an unfilled role');

  for (const title of ['New threads', 'Chat channels', 'Utility']) {
    assert.ok(!roleCard(title)?.textContent.includes('Free or local provider connections'), `${title} is served by the provider and must not offer`);
  }
  for (const title of ['Guard', 'Embedding', 'Rerank', 'Vision']) {
    assert.ok(roleCard(title)?.textContent.includes('Free or local provider connections'), `${title} has no fitting model and should offer`);
  }
  await until(() => calls.some((c) => c.url === '/api/model-presets'), 'the preset fetch never happened');
  await sleep(20);
  assert.equal(calls.filter((c) => c.url === '/api/model-presets').length, 1, 'the presets are fetched once for all cards');
});

test('an agent-only install locks the provider-only roles, so no card offers presets', async () => {
  modelsApi({ data: PRESETS });
  state.agents = { items: [{ id: 'claude', name: 'Claude' }], status: 'ready', error: null };
  mountModels();
  await until(() => providerBlock(), 'the provider block never rendered');
  await sleep(50); // let the preset fetch settle before asserting absence

  // Guard, Embedding, Rerank, and Vision are chips in the block now — no
  // card exists to carry the offer, and the agent-served cards never had one.
  assert.ok(!doc.body.textContent.includes('Free or local provider connections'),
    'a locked or agent-served role still offers presets');
  for (const title of ['Guard', 'Embedding', 'Rerank', 'Vision']) {
    assert.equal(roleCard(title), undefined, `${title} kept a card on an agent-only install`);
  }
});

test('a saved assignment suppresses the offer even when nothing fits the role', async () => {
  mockApi({
    'GET /api/settings': { models: { embedding: { provider: 'or', model: 'm1' } } },
    'GET /api/model-presets': { data: PRESETS },
  });
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'm1', name: 'Model One', modelType: 'text' }] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => roleCard('Embedding'), 'the embedding card never rendered');
  await sleep(30); // let the preset fetch settle before asserting absence

  assert.ok(!roleCard('Embedding').textContent.includes('Free or local provider connections'), 'an assigned role was offered presets');
  assert.ok(roleCard('Guard').textContent.includes('Free or local provider connections'), 'an unassigned unfilled role lost its offer');
});

test('the free-models filter does not move the preset offer', async () => {
  modelsApi({ data: PRESETS });
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'm1', name: 'Model One', modelType: 'text' }] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => roleCard('Embedding')?.textContent.includes('Free or local provider connections'), 'the offer never rendered');

  const freeBox = [...roleCard('Embedding').querySelectorAll('button')].find((b) => b.textContent.includes('Free models only'));
  assert.ok(freeBox, 'the embedding card has no free-models checkbox');
  freeBox.click();
  await sleep(30);
  assert.ok(roleCard('Embedding').textContent.includes('Free or local provider connections'), 'the offer vanished with the free filter');
});

test('the free filter reports the models it hid for having no price', async () => {
  modelsApi({ data: [] });
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [
      { id: 'free-one', name: 'Free One', modelType: 'text', free: true, away: 'cloud_provider' },
      { id: 'unknown-a', name: 'Unknown A', modelType: 'text', away: 'cloud_provider' },
      { id: 'unknown-b', name: 'Unknown B', modelType: 'text', away: 'cloud_provider' },
      { id: 'paid-one', name: 'Paid One', modelType: 'text', free: false, pricing: { inputPerMillionUsd: 1, outputPerMillionUsd: 2 }, away: 'cloud_provider' },
      { id: 'local-one', name: 'Local One', modelType: 'text', free: true, away: '' },
    ] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => roleCard('Utility'), 'the utility card never rendered');
  const card = roleCard('Utility');
  const freeBox = [...card.querySelectorAll('button')].find((b) => b.textContent.includes('Free models only'));
  assert.ok(freeBox, 'the utility card has no free-models checkbox');
  freeBox.click();
  await sleep(30);
  // unknown-a/b are hidden for having no price; paid-one declares a card
  // and local-one is free on this machine — the server's verdict — so it
  // is listed, not counted.
  assert.ok(card.textContent.includes('2 models without a price are hidden.'), 'the hidden count is missing or wrong');
});

test('the free filter says a role has no free model and what it hid', async () => {
  modelsApi({ data: [] });
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [
      { id: 'unknown-a', name: 'Unknown A', modelType: 'text', away: 'cloud_provider' },
      { id: 'local-paid', name: 'Local Paid', modelType: 'text', free: false, pricing: { inputPerMillionUsd: 1, outputPerMillionUsd: 2 }, away: '' },
    ] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => roleCard('Utility'), 'the utility card never rendered');
  const card = roleCard('Utility');
  const freeBox = [...card.querySelectorAll('button')].find((b) => b.textContent.includes('Free models only'));
  assert.ok(freeBox, 'the utility card has no free-models checkbox');
  freeBox.click();
  await sleep(30);
  // unknown-a is the only model with no price; local-paid declares a card,
  // so a priced model on this machine is not free and not counted.
  assert.ok(card.textContent.includes('No free model for this role.'), 'the empty state is missing');
  assert.ok(card.textContent.includes('1 model without a price is hidden.'), 'the hidden count is missing or wrong');
});

test('a provider list that failed to read does not offer free models', async () => {
  modelsApi({ data: PRESETS });
  // Unknown is not empty: a failed read must not be read as "nothing connected".
  state.providers = { items: [], status: 'error', error: 'providers down' };
  mountModels();
  await until(() => doc.body.textContent.includes('Names threads, drafts commit messages'), 'the utility card never rendered');
  await sleep(50);

  assert.ok(!doc.body.textContent.includes('Free or local provider connections'), 'a failed provider read hides every offer');
});

test('a failed preset read shows one line and leaves the picker alone', async () => {
  let presetCalls = 0;
  mockApi({
    'GET /api/settings': {},
    'GET /api/model-presets': () => (++presetCalls === 1
      ? [500, { code: 'internal', detail: 'preset store down' }]
      : { data: PRESETS }),
  });
  mountModels();
  await until(() => roleCard('Utility'), 'the models page never rendered');
  await until(() => roleCard('Utility')?.textContent.includes('preset store down'), 'the preset error never rendered');

  const utility = roleCard('Utility');
  assert.equal((utility.textContent.match(/Retry/g) || []).length, 1, 'one retry, on the preset line');
  assert.ok(doc.querySelector('select[aria-label="Utility"]'), 'the utility picker must survive a preset failure');
  assert.ok(!utility.textContent.includes('Google AI Studio'), 'no presets after a failed read');

  // The open offer carries the same failure and its retry refetches.
  const offerBtn = [...utility.querySelectorAll('button')].find((b) => b.textContent.includes('Free or local provider connections'));
  offerBtn.click();
  await until(() => utility.querySelector('[role="dialog"]')?.textContent.includes('preset store down'), 'the popover never showed the preset error');
  const popRetry = [...utility.querySelectorAll('[role="dialog"] button')].find((b) => b.textContent.trim() === 'Retry');
  assert.ok(popRetry, 'the popover has no retry');
  popRetry.click();
  await until(() => [...utility.querySelectorAll('a')].filter((a) => a.textContent.trim() === 'Connect').length === 4,
    'the retried presets never rendered');
  assert.equal(calls.filter((c) => c.url === '/api/model-presets').length, 2, 'retry refetched the presets once');
  assert.ok(doc.querySelector('select[aria-label="Utility"]'), 'the utility picker survives the retry');
});

test('an empty preset list renders no block at all', async () => {
  modelsApi({ data: [] });
  mountModels();
  await until(() => doc.body.textContent.includes('Utility'), 'the models page never rendered');
  await sleep(50); // let the preset fetch settle before asserting absence

  assert.ok(!doc.body.textContent.includes('Free or local provider connections'), 'no offer heading without presets');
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
  await until(() => doc.body.textContent.includes('Names threads, drafts commit messages'), 'the utility card never rendered');

  const utilityNow = () => [...doc.querySelectorAll('section')].find((s) => s.textContent.includes('Names threads, drafts commit messages'));
  const freeBoxNow = () => [...utilityNow().querySelectorAll('button')].find((b) => b.textContent.includes('Free models only'));
  const utility = utilityNow();
  const freeBox = freeBoxNow();
  assert.ok(freeBox, 'the utility card has no free-models checkbox');
  assert.ok(!utility.textContent.includes('No free model for this role'), 'no empty note before filtering');

  freeBox.click();
  await until(() => utilityNow().textContent.includes('No free model for this role.'),
    'the free-empty note never rendered');
  assert.equal(calls.filter((c) => c.method === 'PATCH' && c.url === '/api/settings').length, 0,
    'the filter is a view state — it must not write settings');
  freeBoxNow().click();
  await until(() => !utilityNow().textContent.includes('No free model for this role'),
    'the empty note survived toggling the filter off');
});

// ---------- the per-role off consequence (#138) ----------

// A role card is identified by its title span, not by any text a description
// might share; the tab intro is the TabIntro paragraph under the tabs.
const roleCard = (title) => [...doc.querySelectorAll('section')].find((s) =>
  [...s.querySelectorAll('span.font-medium')].some((sp) => sp.textContent.trim() === title));
const tabIntro = () => [...doc.querySelectorAll('p')]
  .find((p) => p.className.includes('min-w-0') && p.className.includes('text-muted'));
const roleOffLine = (title) => [...(roleCard(title)?.querySelectorAll('p') || [])]
  .find((p) => Object.values(ROLE_OFF).includes(p.textContent.trim()));

test('every off-capable role has a consequence sentence; threads and chat stay automatic', () => {
  assert.deepEqual(Object.keys(ROLE_OFF).sort(),
    ['embedding', 'guard', 'image', 'music', 'rerank', 'speech', 'transcription', 'utility', 'video', 'vision']);
  for (const [id, text] of Object.entries(ROLE_OFF)) assert.ok(text.trim(), `${id} has no off sentence`);
});

test('unassigned text-tab cards state what stops, guard in warn and the rest faint; an assigned role drops only its own line', async () => {
  mockApi({ 'GET /api/settings': { models: {} }, 'GET /api/model-presets': { data: [] } });
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'm1', name: 'Model One', modelType: 'text' }] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => doc.body.textContent.includes('Names threads, drafts commit messages'), 'the models page never rendered');

  for (const [title, id] of [['Utility', 'utility'], ['Guard', 'guard'], ['Embedding', 'embedding'], ['Rerank', 'rerank'], ['Vision', 'vision']]) {
    const line = roleOffLine(title);
    assert.ok(line, `${title} does not state what stops when off`);
    assert.equal(line.textContent.trim(), ROLE_OFF[id]);
    assert.ok(line.className.includes(id === 'guard' ? 'text-warn' : 'text-faint'), `${title}'s off line carries the wrong tone`);
  }
  // threads and chat have no "off": their empty value is an automatic pick.
  assert.ok(!roleOffLine('New threads') && !roleOffLine('Chat channels'), 'automatic roles must not claim an off state');

  // Assign utility and guard: only their lines leave; embedding still warns.
  mockApi({ 'GET /api/settings': { models: { utility: { provider: 'or', model: 'm1' }, guard: { provider: 'or', model: 'm1' } } }, 'GET /api/model-presets': { data: [] } });
  render(null, host);
  mountModels();
  await until(() => roleCard('Utility'), 'the remounted models page never rendered');
  assert.ok(!roleOffLine('Utility'), 'the assigned utility card kept its off line');
  assert.ok(!roleOffLine('Guard'), 'the assigned guard card kept its off line');
  assert.ok(roleOffLine('Embedding'), 'an unassigned role lost its off line');
});

test('the audio tab intro is one short line; the cards carry the off consequences', async () => {
  mockApi({ 'GET /api/settings': { models: {} }, 'GET /api/model-presets': { data: [] } });
  mountModels('audio');
  await until(() => roleCard('Speech to text'), 'the audio tab never rendered');

  const intro = tabIntro();
  assert.ok(intro, 'the audio tab has no intro paragraph');
  assert.ok(intro.textContent.includes('Used for voice input, reading aloud, and music.'), 'the audio intro kept its old copy');
  for (const id of ['speech', 'transcription', 'music']) {
    assert.ok(!intro.textContent.includes(ROLE_OFF[id]), `the audio intro repeats the ${id} off line`);
  }
  assert.equal(roleOffLine('Speech')?.textContent.trim(), ROLE_OFF.speech);
  assert.equal(roleOffLine('Speech to text')?.textContent.trim(), ROLE_OFF.transcription);
});

test('the image and video tab intros are one short line each', async () => {
  mockApi({ 'GET /api/settings': { models: {} }, 'GET /api/model-presets': { data: [] } });
  mountModels('image');
  await until(() => roleCard('Image'), 'the image tab never rendered');
  let intro = tabIntro();
  assert.ok(intro?.textContent.includes('Used when a thread asks for an image.'), 'the image intro kept its old copy');
  assert.ok(!intro.textContent.includes(ROLE_OFF.image), 'the image intro repeats the off line');
  assert.equal(roleOffLine('Image')?.textContent.trim(), ROLE_OFF.image);

  render(null, host);
  mountModels('video');
  await until(() => roleCard('Video'), 'the video tab never rendered');
  intro = tabIntro();
  assert.ok(intro?.textContent.includes('Used when a thread asks for a video.'), 'the video intro kept its old copy');
  assert.ok(!intro.textContent.includes(ROLE_OFF.video), 'the video intro repeats the off line');
  assert.equal(roleOffLine('Video')?.textContent.trim(), ROLE_OFF.video);
});

test('the chat role card warns with the risk line and keeps the detail in a disclosure', async () => {
  mockApi({
    'GET /api/settings': { models: { chat: { agent: 'claude' } } },
    'GET /api/model-presets': { data: [] },
    'GET /api/agents/claude/models': { status: 'known', data: [] },
  });
  state.agents = { items: [{ id: 'claude', name: 'Claude' }], status: 'ready', error: null };
  state.agentModels = {};
  mountModels();
  await until(() => doc.body.textContent.includes('ACP permissions:'), 'the chat card never warned');

  const warn = [...doc.querySelectorAll('p')].find((p) => p.textContent.includes('ACP permissions:'));
  assert.ok(warn.textContent.includes(ACP_CONTACT_RISK), 'the warn line does not carry the risk sentence');
  assert.ok(!warn.textContent.includes(ACP_CONTACT_DETAIL.slice(0, 30)), 'the detail leaked out of its disclosure');
  const toggle = [...roleCard('Chat channels').querySelectorAll('button')]
    .find((b) => b.textContent.includes('How NusaShell handles contacts'));
  assert.ok(toggle, 'the detail disclosure is missing');
  assert.equal(toggle.getAttribute('aria-expanded'), 'false', 'the detail disclosure starts closed');
  toggle.click();
  await until(() => roleCard('Chat channels').textContent.includes(ACP_CONTACT_DETAIL),
    'the disclosure never revealed the detail');
});

// A saved binding whose model the catalog no longer lists is not "off": the
// picker keeps it visible as (not found) and the card claims no consequence.
test('a saved model missing from the catalog stays selectable as (not found) and shows no off line', async () => {
  mockApi({
    'GET /api/settings': { models: { utility: { provider: 'or', model: 'gone' } } },
    'GET /api/model-presets': { data: PRESETS },
  });
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'm1', name: 'Model One', modelType: 'text' }] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => roleCard('Utility'), 'the utility card never rendered');

  const picker = doc.querySelector('select[aria-label="Utility"]');
  assert.ok(picker?._slim, 'the utility picker mounted');
  const missing = picker._slim.data.find((o) => o.text?.includes('(not found)'));
  assert.ok(missing, 'the vanished binding is not kept as a (not found) option');
  assert.equal(missing.value, 'p:or\ngone');
  assert.ok(!roleOffLine('Utility'), 'a bound-but-missing role is not off');
  assert.ok(!roleCard('Utility').textContent.includes('Free or local provider connections'), 'a saved binding was offered presets');
});

// ---------- the agent-only layout (#134) ----------

// The dom shim's selector parser splits on whitespace, so an aria-label
// value with spaces cannot be selected — match the attribute in JS instead.
const providerBlock = () => [...doc.querySelectorAll('section')]
  .find((s) => s.getAttribute('aria-label') === 'Needs an API provider') || null;
const oneAgent = () => { state.agents = { items: [{ id: 'claude', name: 'Claude' }], status: 'ready', error: null }; };
const OFFLINE_STATUS = (stt = {}, tts = {}) => ({
  platform: 'linux/amd64',
  stt: { supported: true, engineInstalled: false, models: [], selectedModel: '', language: 'auto', ready: false, installing: false, ...stt },
  tts: { supported: true, engineInstalled: false, pythonFound: true, pythonVersion: '3.12.8', voices: [], selectedVoice: '', ready: false, installing: false, ...tts },
});

test('agent-only Text shows the three agent cards and one block naming the rest', async () => {
  modelsApi({ data: [] });
  oneAgent();
  mountModels();
  await until(() => providerBlock(), 'the provider block never rendered');

  for (const title of ['New threads', 'Chat channels', 'Utility']) {
    assert.ok(roleCard(title), `${title} lost its card on an agent-only install`);
  }
  for (const title of ['Skill review', 'Skill builder', 'Guard', 'Embedding', 'Rerank', 'Vision']) {
    assert.equal(roleCard(title), undefined, `${title} kept a card it cannot use`);
  }
  const block = providerBlock();
  assert.ok(block.textContent.includes('Agents cannot do these jobs.'), 'the block lost its consequence line');
  assert.ok([...block.querySelectorAll('button')].some((b) => b.textContent.trim() === 'Connect a provider'),
    'the block lost its Connect a provider button');
  const chips = [...block.querySelectorAll('li[data-setting-row]')].map((li) => li.textContent.trim());
  assert.deepEqual(chips.sort(), ['Embedding', 'Guard', 'Rerank', 'Skill builder', 'Skill review', 'Vision'].sort(),
    'the block chips drifted from the locked text roles');
});

test('agent-only Image and Video tabs show only the block', async () => {
  modelsApi({ data: [] });
  oneAgent();
  for (const tab of ['image', 'video']) {
    if (host) render(null, host);
    mountModels(tab);
    await until(() => providerBlock(), `the ${tab} tab never rendered its block`);
    assert.equal(tabIntro(), undefined, `the ${tab} tab kept an intro above the block`);
    assert.equal(roleCard(tab === 'image' ? 'Image' : 'Video'), undefined, `the ${tab} card rendered without a provider`);
    const chips = [...providerBlock().querySelectorAll('li[data-setting-row]')].map((li) => li.textContent.trim());
    assert.deepEqual(chips, [tab === 'image' ? 'Image' : 'Video'], `the ${tab} block names the wrong roles`);
    assert.ok(providerBlock().textContent.includes('Agents cannot do this job.'),
      `the ${tab} block kept the plural copy for a single locked role`);
  }
});

test('agent-only Audio: an installed offline model lifts Speech to text out of the block', async () => {
  resetOffline();
  mockApi({
    'GET /api/settings': {},
    'GET /api/model-presets': { data: [] },
    'GET /api/media/offline': OFFLINE_STATUS({
      engineInstalled: true, ready: true, selectedModel: 'ggml-tiny',
      models: [{ id: 'ggml-tiny', label: 'Whisper tiny', sizeBytes: 1, installed: true }],
    }),
  });
  oneAgent();
  mountModels('audio');
  await until(() => providerBlock(), 'the audio provider block never rendered');
  await until(() => offlineSnapshot().status === 'ready', 'the offline snapshot never loaded');
  await until(() => roleCard('Speech to text'), 'the installed offline model never lifted the card');

  assert.ok(doc.body.textContent.includes('Offline speech-to-text'), 'the offline tile is missing');
  const chips = [...providerBlock().querySelectorAll('li[data-setting-row]')].map((li) => li.textContent.trim());
  assert.deepEqual(chips.sort(), ['Music', 'Speech'].sort(), 'Speech to text stayed in the block');
});

test('a connected provider hides the block and shows every card', async () => {
  modelsApi({ data: [] });
  oneAgent();
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'm1', name: 'Model One', modelType: 'text' }] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => roleCard('Guard'), 'the models page never rendered');
  await sleep(30);
  assert.equal(providerBlock(), null, 'the block survived a connected provider');
  for (const title of ['Skill review', 'Skill builder', 'Guard', 'Embedding', 'Rerank', 'Vision']) {
    assert.ok(roleCard(title), `${title} lost its card with a provider connected`);
  }
});

test('no provider and no agent shows no block — the first-run path is untouched', async () => {
  modelsApi({ data: [] });
  mountModels();
  await until(() => roleCard('Guard'), 'the models page never rendered');
  await sleep(30);
  assert.equal(providerBlock(), null, 'the block rendered on a both-empty install');
});

test('a loading or failed read of either catalog renders no block', async () => {
  modelsApi({ data: [] });
  const cases = [
    ['providers loading', { items: [], status: 'loading', error: null }, null],
    ['providers error', { items: [], status: 'error', error: 'down' }, null],
    ['agents loading', { items: [], status: 'ready', error: null }, { items: [], status: 'loading', error: null }],
    ['agents error', { items: [], status: 'ready', error: null }, { items: [], status: 'error', error: 'down' }],
  ];
  for (const [label, providers, agents] of cases) {
    state.providers = providers;
    state.agents = agents || { items: [{ id: 'claude', name: 'Claude' }], status: 'ready', error: null };
    if (host) render(null, host);
    mountModels();
    await sleep(50); // effects settle; a skeleton or an error block is fine — the block is not
    assert.equal(providerBlock(), null, `${label}: the block rendered on an unknown catalog`);
  }
});

test('a stored value keeps its card out of the block', async () => {
  mockApi({
    'GET /api/settings': { skills: { review: { model: { agent: 'claude', provider: '', model: '' } } } },
    'GET /api/model-presets': { data: [] },
    'GET /api/agents/claude/models': { status: 'known', data: [] },
  });
  oneAgent();
  state.agentModels = {};
  mountModels();
  await until(() => providerBlock(), 'the provider block never rendered');
  await until(() => roleCard('Skill review'), 'the stored skill review pick lost its card');
  const chips = [...providerBlock().querySelectorAll('li[data-setting-row]')].map((li) => li.textContent.trim());
  assert.ok(!chips.includes('Skill review'), 'a stored pick stayed in the block');
  assert.ok(chips.includes('Skill builder'), 'an unrelated locked role left the block');
});

test('locked roles carry role-<id> rows that settings search can land on', async () => {
  modelsApi({ data: [] });
  oneAgent();
  mountModels();
  await until(() => providerBlock(), 'the provider block never rendered');
  host.setAttribute('data-settings-page', 'models');

  for (const id of ['guard', 'embedding', 'vision', 'skill-review']) {
    const li = doc.querySelector(`[id="role-${id}"]`);
    assert.ok(li, `no role-${id} row for the locked role`);
    assert.ok(li.hasAttribute('data-setting-row'), `role-${id} is not a settings row`);
    assert.equal(li.getAttribute('tabindex'), '-1');
    // The title is the own text of exactly one element — the li itself —
    // which is what openSetting's rowOf matches.
    const own = [...li.querySelectorAll('*')].filter((el) =>
      [...el.childNodes].some((n) => n.nodeType === 3 && n.data.trim()));
    assert.equal(own.length, 0, `role-${id} wraps its title in another element`);
  }

  openSetting('#/settings/models', { text: 'Guard', advanced: false });
  const guard = doc.querySelector('[id="role-guard"]');
  await until(() => guard.hasAttribute('data-found'), 'settings search never landed on the Guard chip');
});

test('the reading consent hides agent-only unless its switch is on', async () => {
  modelsApi({ data: [] });
  oneAgent();
  mountModels();
  await until(() => providerBlock(), 'the provider block never rendered');
  await sleep(30);
  assert.ok(!doc.body.textContent.includes('Send files to a model that can read them'),
    'the consent card rendered on an agent-only install');

  mockApi({ 'GET /api/settings': { media: { reading_consent: true } }, 'GET /api/model-presets': { data: [] } });
  if (host) render(null, host);
  mountModels();
  await until(() => doc.body.textContent.includes('Send files to a model that can read them'),
    'the consent card stayed hidden with its switch on');
});

test('agent-only hides the empty effort pick; a stored effort or a provider restores it', async () => {
  modelsApi({ data: [] });
  oneAgent();
  mountModels();
  await until(() => roleCard('Chat channels'), 'the chat card never rendered');
  await until(() => doc.querySelector('select[aria-label="Chat channels"]')?._slim?.data?.length, 'the chat picker never mounted');
  assert.equal(doc.querySelector('select[aria-label="New threads effort"]'), null,
    'the threads effort pick rendered with no provider to spend it on');
  assert.equal(doc.querySelector('select[aria-label="Chat channels effort"]'), null,
    'the chat effort pick rendered with no provider to spend it on');
  const chatOptions = () => doc.querySelector('select[aria-label="Chat channels"]')._slim.data
    .flatMap((o) => o.options || [o]);
  assert.ok(chatOptions().some((o) => o.value === '' && o.text === 'Automatic · first agent'),
    'the chat empty option still names a provider fallback');
  assert.ok(!chatOptions().some((o) => o.text?.includes('first provider')),
    'the chat empty option kept the provider fallback');

  // A stored effort keeps its pick even without a provider.
  render(null, host);
  mockApi({
    'GET /api/settings': { models: { threads: { effort: 'high' } } },
    'GET /api/model-presets': { data: [] },
  });
  mountModels();
  await until(() => doc.querySelector('select[aria-label="New threads effort"]'), 'a stored effort lost its pick');
  assert.equal(doc.querySelector('select[aria-label="Chat channels effort"]'), null,
    'an empty chat effort pick rendered without a provider');

  // With a provider the picks and the full empty option return.
  render(null, host);
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'm1', name: 'Model One', modelType: 'text' }] }],
    status: 'ready', error: null,
  };
  mockApi({ 'GET /api/settings': {}, 'GET /api/model-presets': { data: [] } });
  mountModels();
  await until(() => doc.querySelector('select[aria-label="New threads effort"]'), 'the provider never restored the effort pick');
  assert.ok(doc.querySelector('select[aria-label="Chat channels effort"]'), 'the chat effort pick stayed hidden with a provider');
  await until(() => doc.querySelector('select[aria-label="Chat channels"]')?._slim?.data?.length, 'the chat picker never remounted');
  assert.ok(chatOptions().some((o) => o.value === '' && o.text === 'Automatic · first agent, then first provider'),
    'the chat empty option lost the provider fallback');
});

test('the provider block carries titles only — no ROLE_OFF sentence inside', async () => {
  modelsApi({ data: [] });
  oneAgent();
  mountModels();
  await until(() => providerBlock(), 'the provider block never rendered');
  const text = providerBlock().textContent;
  for (const sentence of Object.values(ROLE_OFF)) {
    assert.ok(!text.includes(sentence), 'the block leaked a ROLE_OFF sentence');
  }
  assert.ok(!text.includes('Off:'), 'the block leaked an off marker');
});

// #193: aggregator variant entries group by the server-sent canonical id;
// variants lists each member's (effort, fast, route) choice, and routes
// and fasts are the distinct values the group offers.
const opusVariants = () => [
  { id: 'cu/claude-opus-5-5-high', name: 'Opus 5.5', canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high' } },
  { id: 'cu/claude-opus-5-5-high-fast', name: 'Opus 5.5', canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high', fast: true } },
  { id: 'cursor/claude-opus-5-5-low', name: 'Opus 5.5', canonical: 'claude-opus-5-5', variant: { route: 'cursor', effort: 'low' } },
];

// #258: the route/fast fixture — the server list for one canonical group.
const opusRouteVariants = () => [
  { id: 'cu/claude-opus-5-5-high', name: 'Opus 5.5', canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high' } },
  { id: 'cu/claude-opus-5-5-high-fast', name: 'Opus 5.5', canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high', fast: true } },
  { id: 'cursor/claude-opus-5-5-high-fast', name: 'Opus 5.5', canonical: 'claude-opus-5-5', variant: { route: 'cursor', effort: 'high', fast: true } },
  { id: 'cursor/claude-opus-5-5-low', name: 'Opus 5.5', canonical: 'claude-opus-5-5', variant: { route: 'cursor', effort: 'low' } },
];

test('W1 variant entries collapse to one group: default member id, sorted efforts, variants, routes, fasts', () => {
  const rows = groupCatalogModels(opusVariants(), { source: 'provider' });
  assert.equal(rows.length, 1);
  const g = rows[0];
  assert.equal(g.variantGroup, true);
  assert.equal(g.id, 'cu/claude-opus-5-5-high', 'no no-effort member, so the first non-fast member is the default');
  assert.equal(g.name, 'Opus 5.5');
  assert.deepEqual(g.efforts, ['low', 'high']);
  assert.deepEqual(g.variants, [
    { id: 'cu/claude-opus-5-5-high', effort: 'high', fast: false, route: 'cu' },
    { id: 'cu/claude-opus-5-5-high-fast', effort: 'high', fast: true, route: 'cu' },
    { id: 'cursor/claude-opus-5-5-low', effort: 'low', fast: false, route: 'cursor' },
  ]);
  assert.deepEqual(g.routes, ['cu', 'cursor']);
  assert.deepEqual(g.fasts, [false, true]);
});

test('W2 variantModelId resolves only the (effort, fast, route) members the server listed', () => {
  const [g] = groupCatalogModels(opusRouteVariants(), { source: 'provider' });
  const pick = (effort, fast, route) => ({ effort, fast, route });
  // a–e: the exact member each listed combination resolves to, and null
  // for the combinations the list does not carry — no group-default
  // fallback.
  assert.equal(variantModelId(g, pick('high', true, 'cursor')), 'cursor/claude-opus-5-5-high-fast');
  assert.equal(variantModelId(g, pick('high', false, 'cu')), 'cu/claude-opus-5-5-high');
  assert.equal(variantModelId(g, pick('low', true, 'cu')), null);
  assert.equal(variantModelId(g, pick('low', false, 'cursor')), 'cursor/claude-opus-5-5-low');
  assert.equal(variantModelId(g, pick('high', false, 'cursor')), null);
  // f: the route and fast values the selectors offer are exactly the
  // group's own.
  assert.deepEqual(g.routes, ['cu', 'cursor']);
  assert.deepEqual(g.fasts, [false, true]);
  // No group and no matching member both answer null — the picker never
  // sends one.
  assert.equal(variantModelId(null, pick('high', false, 'cu')), null);
  const [plain] = groupCatalogModels([{ id: 'plain-1', name: 'Plain' }], { source: 'provider' });
  assert.equal(variantModelId(plain, pick('high', false, 'cu')), null);
});

test('W3 an entry with canonical but no variant keeps its own row', () => {
  const rows = groupCatalogModels([
    { id: 'cu/claude-opus-5-5-high', name: 'Opus 5.5', canonical: 'claude-opus-5-5' },
    opusVariants()[2],
  ], { source: 'provider' });
  assert.equal(rows.length, 2);
  const plain = rows.find((r) => r.id === 'cu/claude-opus-5-5-high');
  assert.ok(plain);
  assert.equal(plain.variantGroup, undefined);
  assert.equal(rows.filter((r) => r.variantGroup).length, 1);
});

test('W4 a variant entry without canonical is not grouped by canonical', () => {
  const rows = groupCatalogModels([
    { id: 'cu/claude-opus-5-5-high', name: 'Opus 5.5', variant: { route: 'cu', effort: 'high' } },
  ], { source: 'provider' });
  assert.equal(rows.length, 1);
  assert.equal(rows[0].id, 'cu/claude-opus-5-5-high');
  assert.equal(rows[0].variantGroup, undefined);
  assert.deepEqual(rows[0].efforts, []);
});

test('W5 agent-style composite rows group exactly as before', () => {
  const rows = groupCatalogModels([
    { id: 'gpt-6-luna[low]', name: '6 Luna (low)' },
    { id: 'gpt-6-luna[high]', name: '6 Luna (high)' },
  ], { source: 'agent' });
  assert.equal(rows.length, 1);
  assert.equal(rows[0].id, 'gpt-6-luna');
  assert.equal(rows[0].name, '6 Luna');
  assert.deepEqual(rows[0].efforts, ['low', 'high']);
  assert.equal(rows[0].variantGroup, undefined);
  assert.equal(rows[0].variants, undefined);
});

// #285 re-pick: each control offers every value the group carries for its
// key — variantOptions is selection-independent, and variantRepick moves
// the other keys to the nearest member when no exact member exists.
test('W10 variantOptions offers every value the group carries for each key', () => {
  const [g] = groupCatalogModels(opusRouteVariants(), { source: 'provider' });
  const o = variantOptions(g);
  const vals = (key) => (o.keys.find((k) => k.key === key) || { values: [] }).values;
  // efforts keep the canonical order ('' sorts last); routes and fasts
  // follow member order.
  assert.deepEqual(vals('effort'), ['low', 'high']);
  assert.deepEqual(vals('route'), ['cu', 'cursor']);
  assert.deepEqual(vals('fast'), [false, true]);
  // variantOptions still lists a single-value key — the picker's one-value
  // rule hides its control, the catalog function reports the group's truth.
  const [one] = groupCatalogModels([
    { id: 'cu/m-a', name: 'A', canonical: 'm', variant: { route: 'cu', effort: 'high' } },
    { id: 'cu/m-b', name: 'B', canonical: 'm', variant: { route: 'cu', effort: 'high', fast: true } },
  ], { source: 'provider' });
  const o2 = variantOptions(one);
  assert.deepEqual(o2.keys.map((k) => k.key), ['effort', 'route', 'fast']);
  assert.deepEqual(o2.keys.find((k) => k.key === 'route').values, ['cu']);
  assert.deepEqual(o2.keys.find((k) => k.key === 'fast').values, [false, true]);
});

test('W11 every value variantOptions offers repicks to a member', () => {
  const [g] = groupCatalogModels(opusRouteVariants(), { source: 'provider' });
  const sel = (effort, fast, route) => ({ effort, fast, route });
  for (const m of g.variants) {
    const base = sel(m.effort, m.fast, m.route);
    const o = variantOptions(g);
    for (const k of o.keys) {
      for (const v of k.values) {
        // P3: a value the group offers always finds a member — the repick
        // never returns null for an offered value.
        const r = variantRepick(g, base, k.key, v);
        assert.ok(r, `${m.id}: ${k.key}=${v} repicked to nothing`);
        assert.ok(g.variantMembers.some((mm) => mm.id === r.id), `${m.id}: ${k.key}=${v} named a non-member`);
      }
    }
  }
});

test('W12 the absent effort value is offered only when a member lacks effort', () => {
  // Two members, efforts "" and "high", both fast-off at route cu: the
  // empty effort is a value the group carries, so it is offered.
  const [g] = groupCatalogModels([
    { id: 'cu/claude-opus-5-5', name: 'Opus 5.5', canonical: 'claude-opus-5-5', variant: { route: 'cu' } },
    { id: 'cu/claude-opus-5-5-high', name: 'Opus 5.5', canonical: 'claude-opus-5-5', variant: { route: 'cu', effort: 'high' } },
  ], { source: 'provider' });
  const effortVals = (gg) => variantOptions(gg).keys.find((k) => k.key === 'effort').values;
  assert.deepEqual(effortVals(g), ['high', '']);
  // The #258 fixture has no no-effort member, so '' is never offered.
  const [g2] = groupCatalogModels(opusRouteVariants(), { source: 'provider' });
  assert.deepEqual(effortVals(g2), ['low', 'high']);
});

// #285 design B: a catalog row may carry server-sent members — the row id
// is the group key and each member's options are its undeclared bracket
// keys. The group resolves to the same internal shape the OmniRoute
// variant markers produce, so variantModelId/variantOptions read one
// key→value selection for both inputs.
const opusMemberGroup = () => [{
  id: 'claude-opus-5-5', name: 'Claude Opus 5.5', current: true,
  members: [
    { id: 'claude-opus-5-5[context=300k,effort=medium,fast=false]', options: [
      { id: 'context', value: '300k' }, { id: 'effort', value: 'medium' }, { id: 'fast', value: 'false' }] },
    { id: 'claude-opus-5-5[context=300k,effort=max,fast=true]', options: [
      { id: 'context', value: '300k' }, { id: 'effort', value: 'max' }, { id: 'fast', value: 'true' }] },
  ],
}];

test('T1 an ACP member group resolves selections to the advertised member ids', () => {
  const [g] = groupCatalogModels(opusMemberGroup(), { source: 'agent' });
  assert.equal(g.id, 'claude-opus-5-5');
  assert.equal(g.variantGroup, true);
  assert.equal(g.memberGroup, true);
  // Keys are the option ids in order of first appearance; values are each
  // member's options verbatim — the client never parses the member id.
  assert.deepEqual(g.variantKeys, [{ key: 'context' }, { key: 'effort' }, { key: 'fast' }]);
  assert.deepEqual(g.variantMembers, [
    { id: 'claude-opus-5-5[context=300k,effort=medium,fast=false]', values: { context: '300k', effort: 'medium', fast: 'false' } },
    { id: 'claude-opus-5-5[context=300k,effort=max,fast=true]', values: { context: '300k', effort: 'max', fast: 'true' } },
  ]);
  // Each member's own selection resolves to its advertised id.
  assert.equal(variantModelId(g, { context: '300k', effort: 'medium', fast: 'false' }),
    'claude-opus-5-5[context=300k,effort=medium,fast=false]');
  assert.equal(variantModelId(g, { context: '300k', effort: 'max', fast: 'true' }),
    'claude-opus-5-5[context=300k,effort=max,fast=true]');
  // (max, false) is not a member — no fallback to another member.
  assert.equal(variantModelId(g, { context: '300k', effort: 'max', fast: 'false' }), null);
  // variantOptions is selection-independent under the re-pick rule: each
  // key offers every value the group carries — context's single value,
  // effort medium and max, fast false and true.
  const o = variantOptions(g);
  assert.deepEqual(o.keys, [
    { key: 'context', values: ['300k'] },
    { key: 'effort', values: ['medium', 'max'] },
    { key: 'fast', values: ['false', 'true'] },
  ]);
});

test('T2 a member group whose only member has no options resolves with an empty selection', () => {
  const [g] = groupCatalogModels([{
    id: 'solo', name: 'Solo', current: true,
    members: [{ id: 'solo[fast=true]', options: [] }],
  }], { source: 'agent' });
  assert.equal(g.id, 'solo');
  assert.equal(g.variantGroup, true);
  assert.deepEqual(g.variantKeys, []);
  assert.deepEqual(g.variantMembers, [{ id: 'solo[fast=true]', values: {} }]);
  // An empty selection resolves to the only member; a selection naming
  // keys the group does not have is ignored — only group keys compare.
  assert.equal(variantModelId(g, {}), 'solo[fast=true]');
  assert.equal(variantModelId(g, { fast: 'true' }), 'solo[fast=true]');
  // No keys means no controls are offered.
  assert.deepEqual(variantOptions(g).keys, []);
});

// #285 re-pick: a control change keeps the other values when the result is
// a member; otherwise it moves to the nearest member carrying the chosen
// value and reports which other keys moved.
test('R1 repick fast=true from the first member lands on member 2 and reports effort', () => {
  const [g] = groupCatalogModels(opusMemberGroup(), { source: 'agent' });
  const sel = { context: '300k', effort: 'medium', fast: 'false' };
  const r = variantRepick(g, sel, 'fast', 'true');
  // (300k, medium, true) is no member — the nearest member carrying
  // fast=true is member 2, whose effort moved medium → max.
  assert.equal(r.id, 'claude-opus-5-5[context=300k,effort=max,fast=true]');
  assert.deepEqual(r.changed, ['effort']);
});

test('R2 repick effort=medium from the second member lands on member 1 and reports fast', () => {
  const [g] = groupCatalogModels(opusMemberGroup(), { source: 'agent' });
  const sel = { context: '300k', effort: 'max', fast: 'true' };
  const r = variantRepick(g, sel, 'effort', 'medium');
  assert.equal(r.id, 'claude-opus-5-5[context=300k,effort=medium,fast=false]');
  assert.deepEqual(r.changed, ['fast']);
});

test('R3 a change that keeps the other keys resolves exactly with no changed keys', () => {
  const [g] = groupCatalogModels([{
    id: 'm', name: 'M',
    members: [
      { id: 'm[a=1,b=x,c=on]', options: [{ id: 'a', value: '1' }, { id: 'b', value: 'x' }, { id: 'c', value: 'on' }] },
      { id: 'm[a=1,b=y,c=on]', options: [{ id: 'a', value: '1' }, { id: 'b', value: 'y' }, { id: 'c', value: 'on' }] },
      { id: 'm[a=1,b=x,c=off]', options: [{ id: 'a', value: '1' }, { id: 'b', value: 'x' }, { id: 'c', value: 'off' }] },
    ],
  }], { source: 'agent' });
  const sel = { a: '1', b: 'x', c: 'on' };
  const r = variantRepick(g, sel, 'b', 'y');
  assert.equal(r.id, 'm[a=1,b=y,c=on]');
  assert.deepEqual(r.changed, []);
});

test('R4 a value no member carries repicks to null and nothing is sent', () => {
  const [g] = groupCatalogModels(opusMemberGroup(), { source: 'agent' });
  const sel = { context: '300k', effort: 'medium', fast: 'false' };
  // 'ultra' is carried by no member — unreachable through the controls,
  // and the function refuses rather than building an id (P3).
  assert.equal(variantRepick(g, sel, 'effort', 'ultra'), null);
  assert.equal(variantRepick(g, sel, 'context', '600k'), null);
});

// ---------- the skill roles (#368) ----------

const skillSettings = (over = {}) => ({
  models: over.models || {},
  skills: {
    review: { cadence: 15, model: over.reviewModel || {} },
    builder: { model: over.builderModel || {} },
  },
});
const setDocPath = (o, k, v) => {
  const seg = k.split('.');
  let n = o;
  for (const s of seg.slice(0, -1)) n = n[s] ??= {};
  n[seg[seg.length - 1]] = v;
};
// A settings mock whose PATCH lands its leaves in the document it answers,
// so a save re-renders the page against what the server now holds.
const liveSettings = (doc) => mockApi({
  'GET /api/settings': () => doc,
  'PATCH /api/settings': (call) => {
    for (const [k, v] of Object.entries(call.body.values)) setDocPath(doc, k, v);
    return [200, doc];
  },
  'GET /api/model-presets': { data: [] },
});
const cardSelect = (title, label) => [...(roleCard(title)?.querySelectorAll('select') || [])]
  .find((el) => el.getAttribute('aria-label') === label);

test('the Skill review and Skill builder cards sit after Utility on the text tab', async () => {
  const { ROLES } = await import('../components/models.js');
  const i = ROLES.findIndex((r) => r.id === 'skill-review');
  assert.ok(i > 0, 'skill-review role missing');
  assert.equal(ROLES[i - 1].id, 'utility', 'skill review must follow utility');
  assert.equal(ROLES[i + 1].id, 'skill-builder');
  assert.equal(ROLES[i + 2].id, 'guard');
  for (const r of [ROLES[i], ROLES[i + 1]]) {
    assert.equal(r.tab, 'text');
    assert.deepEqual(r.kinds, ['text']);
    assert.ok(!r.agents, `${r.id} must not take an agent`);
    assert.ok(!r.effort, `${r.id} must not take an effort`);
    assert.ok(!r.fusions, `${r.id} must not take a fusion`);
    assert.equal(r.clearsAgent, true);
  }
  assert.equal(ROLES[i].fallback.role, 'utility');
  assert.equal(ROLES[i + 1].fallback.role, 'chat');
});

test('an empty Skill review card warns that Utility has no model, and a Utility pick updates it live', async () => {
  const settings = skillSettings();
  liveSettings(settings);
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'm1', name: 'Model One', modelType: 'text' }] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => roleCard('Skill review'), 'the skill review card never rendered');

  const review = roleCard('Skill review');
  await until(() => review.textContent.includes('Utility has no model, so skill review does not run'),
    'the empty-fallback hint never rendered');
  const warn = [...review.querySelectorAll('p')].find((p) => p.textContent.includes('skill review does not run'));
  assert.ok(warn.className.includes('text-warn'), 'the cannot-run hint is not warn');

  // Pick a model on the Utility card: the review card's hint follows the
  // answered document — no reload.
  const picker = cardSelect('Utility', 'Utility');
  await until(() => picker?._slim, 'the utility picker mounted');
  picker._slim.events.afterChange([{ value: 'p:or\nm1' }]);
  await until(() => calls.some((c) => c.method === 'PATCH' && c.url === '/api/settings'),
    'the utility pick never saved');
  await until(() => roleCard('Skill review').textContent.includes('Now using or / m1, from Utility.'),
    'the review hint did not follow the utility pick');
  const now = [...roleCard('Skill review').querySelectorAll('p')].find((p) => p.textContent.includes('Now using'));
  assert.ok(now.className.includes('text-faint') && !now.className.includes('text-warn'),
    'the now-using hint is not the quiet tone');
});

test('picking a model on the Skill review card writes its skills.* leaves and clears the agent', async () => {
  const settings = skillSettings({ models: { utility: { provider: 'or', model: 'm1' } } });
  liveSettings(settings);
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'm1', name: 'Model One', modelType: 'text' }] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => roleCard('Skill review'), 'the skill review card never rendered');
  await until(() => roleCard('Skill review').textContent.includes('Now using or / m1, from Utility.'),
    'the fallback hint never rendered');

  const picker = cardSelect('Skill review', 'Skill review');
  await until(() => picker?._slim, 'the skill review picker mounted');
  picker._slim.events.afterChange([{ value: 'p:or\nm1' }]);
  await until(() => calls.some((c) => c.method === 'PATCH' && c.url === '/api/settings'),
    'the skill review pick never saved');

  const patch = calls.find((c) => c.method === 'PATCH' && c.url === '/api/settings');
  assert.deepEqual(patch.body.values, {
    'skills.review.model.provider': 'or',
    'skills.review.model.model': 'm1',
    'skills.review.model.agent': '',
  });
  // Its own model now answers: the fallback hint is gone.
  await until(() => !roleCard('Skill review').textContent.includes('Now using'),
    'the fallback hint survived an own-model pick');
});

test('the Skill review card alone carries the cadence field, and it writes its leaf', async () => {
  const settings = skillSettings();
  liveSettings(settings);
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'm1', name: 'Model One', modelType: 'text' }] }],
    status: 'ready', error: null,
  };
  mountModels();
  await until(() => roleCard('Skill review'), 'the skill review card never rendered');

  // The shim's selector parser splits on whitespace, so an aria-label with
  // spaces cannot be selected — match the attribute in JS instead.
  const input = [...roleCard('Skill review').querySelectorAll('input')]
    .find((el) => el.getAttribute('aria-label') === 'Review every');
  assert.ok(input, 'the cadence field is missing on the Skill review card');
  assert.equal(input.getAttribute('value'), '15', 'the cadence shows the stored count');
  assert.ok(roleCard('Skill review').textContent.includes('0 turns review off'), 'the cadence description is missing');
  for (const title of ['Skill builder', 'Utility', 'Guard']) {
    assert.equal([...roleCard(title).querySelectorAll('input')]
      .find((el) => el.getAttribute('aria-label') === 'Review every'), undefined,
      `${title} must not carry the cadence field`);
  }

  input.value = '30';
  input.dispatchEvent(new Ev('input', { bubbles: true }));
  const enter = new Ev('keydown', { bubbles: true });
  enter.key = 'Enter';
  input.dispatchEvent(enter);
  await until(() => calls.some((c) => c.method === 'PATCH' && c.url === '/api/settings'),
    'the cadence edit never saved');
  const patch = calls.filter((c) => c.method === 'PATCH' && c.url === '/api/settings').at(-1);
  assert.deepEqual(patch.body.values, { 'skills.review.cadence': 30 });
});

test('a stored agent on a skill role warns and offers no agent-model select', async () => {
  const settings = skillSettings({ reviewModel: { agent: 'claude' } });
  liveSettings(settings);
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', models: [{ id: 'm1', name: 'Model One', modelType: 'text' }] }],
    status: 'ready', error: null,
  };
  state.agents = { items: [{ id: 'claude', name: 'Claude' }], status: 'ready', error: null };
  mountModels();
  await until(() => roleCard('Skill review'), 'the skill review card never rendered');

  const review = roleCard('Skill review');
  await until(() => review.textContent.includes('An agent cannot run this'),
    'the stored-agent hint never rendered');
  const warn = [...review.querySelectorAll('p')].find((p) => p.textContent.includes('An agent cannot run this'));
  assert.ok(warn.className.includes('text-warn'), 'the agent hint is not warn');
  // The agent model select belongs to roles that take an agent — this one does not.
  assert.equal(cardSelect('Skill review', 'Skill review agent model'), undefined,
    'a skill role must not offer the agent model select');
  assert.equal(calls.filter((c) => c.url.startsWith('/api/agents/')).length, 0,
    'a skill role must not ask an agent for its models');
});

test('agent-only, both skill roles land in the provider block as chips', async () => {
  mockApi({ 'GET /api/settings': {}, 'GET /api/model-presets': { data: [] } });
  oneAgent();
  mountModels();
  await until(() => providerBlock(), 'the provider block never rendered');

  const chips = [...providerBlock().querySelectorAll('li[data-setting-row]')].map((li) => li.textContent.trim());
  for (const title of ['Skill review', 'Skill builder']) {
    assert.ok(chips.includes(title), `no block chip labelled ${title}`);
    assert.ok(doc.querySelector(`[id="role-${title === 'Skill review' ? 'skill-review' : 'skill-builder'}"]`),
      `${title} has no role row for settings search`);
  }
  // ROLE_OFF stays silent on them — an empty pick follows the fallback.
  assert.equal(ROLE_OFF['skill-review'], undefined);
  assert.equal(ROLE_OFF['skill-builder'], undefined);
});
