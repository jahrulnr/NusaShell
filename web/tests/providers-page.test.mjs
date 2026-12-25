// Providers page (#425): the owner's providers come first as rows, the
// presets follow under "Suggested" as compact cards with real Connect
// buttons, one "Add provider" at a time, search past eight rows, and
// fifty-row pages. The page reads state.providers and the preset list;
// tests set both directly and stub the reads the actions make.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { resetModelPresets } from '../lib/modelpresets.js';

installDOM();

const { SettingsView } = await import('../components/settings.js');

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

let host = null;
afterEach(() => {
  if (host) { render(null, host); host.remove(); host = null; }
});

const prov = (id, extra = {}) => ({
  id, name: id, style: 'completion', endpoint: 'https://x.example.com/v1',
  stream: true, broken: false, aggregator: '', models: [],
  credential: { kind: 'none', state: 'unset' },
  connection: 'api_key', signInSupported: false, keySignInSupported: false, ...extra,
});

const PRESET = (id, title, connection = 'api_key') => ({
  id, title, why: id + '-why', endpoint: 'https://preset-' + id + '.example.com/v1',
  style: 'responses', needsKey: true, local: false, custom: false, connection,
});
const API_PRESETS = [PRESET('openai', 'OpenAI'), PRESET('groq', 'Groq')];
const OAUTH_PRESETS = [PRESET('chatgpt', 'ChatGPT plan', 'oauth'), PRESET('openrouter', 'OpenRouter', 'oauth')];

const mount = async ({
  section = 'providers', arg = '', providers = [], presets = API_PRESETS,
  providerStatus = 'ready', providerError = null, routes = {},
} = {}) => {
  resetModelPresets();
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.projects = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section, arg };
  state.providers = { items: providers, status: providerStatus, error: providerError };
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/providers': { data: providers },
    'GET /api/model-presets': { data: presets },
    ...routes,
  });
  calls.length = 0;
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => doc.querySelector('[role="tablist"]'), 'the provider tabs did not render');
  return host;
};

const buttons = (text) => [...doc.querySelectorAll('button')].filter((el) => el.textContent.includes(text));
const addButtons = () => buttons('Add provider');
const buttonByLabel = (label) => [...doc.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === label);
const searchInput = () => [...doc.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === 'Search providers');
const type = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };
const providerRows = () => [...doc.querySelectorAll('div')]
  .filter((el) => el.classList.contains('hover:bg-hover') && el.classList.contains('px-4') && el.classList.contains('py-3'));
const rowWith = (name) => providerRows().find((el) => el.textContent.includes(name));
// The dashed box an EmptyState draws; an action inside it is the box's own.
const insideEmptyBox = (el, title) => {
  let n = el;
  while (n) {
    if (n.classList?.contains('border-dashed')) return n.textContent.includes(title);
    n = n.parentNode;
  }
  return false;
};

// 1 — providers first, Suggested after, Connect is a button.
test('provider rows come before Suggested; preset Connect is a button', async () => {
  await mount({ providers: [prov('provA', { name: 'ProvAlpha' }), prov('provB', { name: 'ProvBeta' })] });
  await until(() => buttonByLabel('Connect OpenAI'), 'the preset Connect did not render');
  const text = doc.body.textContent;
  assert.ok(text.indexOf('ProvAlpha') > -1 && text.indexOf('ProvBeta') > -1, 'the provider rows did not render');
  assert.ok(text.indexOf('ProvAlpha') < text.indexOf('Suggested'), 'a provider row came after Suggested');
  assert.ok(text.indexOf('ProvBeta') < text.indexOf('Suggested'), 'a provider row came after Suggested');
  for (const label of ['Connect OpenAI', 'Connect Groq']) {
    const btn = buttonByLabel(label);
    assert.ok(btn, `no ${label} button`);
    assert.equal(btn.tagName, 'BUTTON', `${label} is a ${btn.tagName}, not a button`);
  }
});

// 2 — one Add provider, in the empty box when there are none.
test('exactly one Add provider, inside the empty box when empty', async () => {
  await mount({ providers: [prov('provA')] });
  await until(() => addButtons().length === 1, 'the filled page did not offer one Add provider');

  doc.body.textContent = '';
  state.providers = { items: [], status: 'ready', error: null };
  await mount({ providers: [] });
  await until(() => doc.body.textContent.includes('No providers yet'), 'the empty state did not render');
  assert.equal(addButtons().length, 1, 'the empty page did not offer exactly one Add provider');
  assert.equal(insideEmptyBox(addButtons()[0], 'No providers yet'), true, 'Add provider is not inside the empty box');
});

// 3 — the OAuth tab's empty box gets the same single action.
test('the OAuth tab offers one Add provider inside its empty box', async () => {
  await mount({ section: 'oauth', providers: [], presets: OAUTH_PRESETS });
  await until(() => doc.body.textContent.includes('No account providers yet'), 'the OAuth empty state did not render');
  assert.equal(addButtons().length, 1, 'the OAuth empty page did not offer exactly one Add provider');
  assert.equal(insideEmptyBox(addButtons()[0], 'No account providers yet'), true, 'Add provider is not inside the OAuth empty box');
});

// 4 — an API preset's Connect is a route change, not a write.
test('a preset Connect navigates to the preset form and writes nothing', async () => {
  await mount({ providers: [], presets: API_PRESETS });
  await until(() => buttonByLabel('Connect OpenAI'), 'the preset Connect did not render');
  buttonByLabel('Connect OpenAI').click();
  await until(() => location.hash === '#/settings/providers/new?preset=openai', `the preset route did not open (hash: ${location.hash})`);
  const writes = calls.filter((c) => ['PUT', 'POST', 'PATCH', 'DELETE'].includes(c.method));
  assert.deepEqual(writes.map((c) => c.method + ' ' + c.url), [], 'the preset Connect sent a write');
});

// 5 — a preset whose id is a provider is not suggested; none left, no heading.
test('a covered preset leaves Suggested; an empty suggestion set drops the heading', async () => {
  await mount({ providers: [prov('openai', { name: 'My OpenAI' })] });
  await until(() => buttonByLabel('Connect Groq'), 'the remaining preset did not render');
  assert.equal(buttonByLabel('Connect OpenAI'), undefined, 'the covered preset still offered Connect');
  assert.ok(doc.body.textContent.includes('Suggested'), 'Suggested vanished while presets remained');

  doc.body.textContent = '';
  state.providers = { items: [prov('openai'), prov('groq')], status: 'ready', error: null };
  await mount({ providers: [prov('openai'), prov('groq')] });
  await until(() => doc.querySelector('[role="tablist"]'), 'the second mount did not render');
  await sleep(30); // let the preset read settle
  assert.equal(doc.body.textContent.includes('Suggested'), false, 'Suggested stayed with nothing left to suggest');
});

// 6 — search appears at eight providers and filters by endpoint.
test('seven providers have no search; eight do, and it filters', async () => {
  const seven = Array.from({ length: 7 }, (_, i) => prov('p' + i, { endpoint: 'https://api' + i + '.example.com/v1' }));
  await mount({ providers: seven, presets: [] });
  assert.equal(searchInput(), undefined, 'a search box showed for seven providers');

  doc.body.textContent = '';
  const eight = Array.from({ length: 8 }, (_, i) => prov('p' + i, { endpoint: 'https://api' + i + '.example.com/v1' }));
  await mount({ providers: eight, presets: [] });
  await until(() => searchInput(), 'the search box never showed for eight providers');
  assert.equal(searchInput().getAttribute('aria-label'), 'Search providers');

  type(searchInput(), 'api3');
  await until(() => doc.body.textContent.includes('p3'), 'the endpoint match never showed');
  for (const name of ['p0', 'p1', 'p2', 'p4', 'p5', 'p6', 'p7']) {
    assert.equal(doc.body.textContent.includes(name), false, `${name} stayed under the filter`);
  }

  type(searchInput(), 'zzz');
  await until(() => doc.body.textContent.includes('No providers match'), 'the empty answer never showed');
  assert.ok(doc.body.textContent.includes('No providers match “zzz”'), `unexpected text: ${doc.body.textContent.slice(0, 200)}`);
});

// 7 — five thousand providers page fifty rows at a time.
test('5000 providers mount fifty rows and Show more mounts the next page', async () => {
  const bulk = Array.from({ length: 5000 }, (_, i) => prov('bulk' + i, { endpoint: 'https://b' + i + '.example.com/v1' }));
  await mount({ providers: bulk, presets: [] });
  await until(() => providerRows().length === 50, `expected fifty rows, saw ${providerRows().length}`);
  const more = () => [...doc.querySelectorAll('button')].find((b) => b.textContent === 'Show 50 more');
  assert.ok(more(), 'no Show more button under the first page');
  more().click();
  await until(() => providerRows().length === 100, `the second page did not mount (saw ${providerRows().length})`);
});

// 8 — style names, model counts, and the broken/credential badges.
test('rows name the style, count listed models, and badge broken providers', async () => {
  await mount({
    providers: [
      prov('chatprov', { name: 'ChatProv', style: 'completion', endpoint: 'https://api.example.com/v1', models: [{ id: 'm1' }] }),
      prov('respprov', { name: 'RespProv', style: 'responses', endpoint: 'https://rs.example.com/v1', models: [{ id: 'a' }, { id: 'b' }, { id: 'c', listed: false }] }),
      prov('badprov', { name: 'BadProv', broken: true, credential: { kind: 'api_key', state: 'broken' } }),
    ],
    presets: [],
  });
  await until(() => providerRows().length === 3, 'the provider rows did not render');

  const chat = rowWith('ChatProv');
  assert.ok(chat.textContent.includes('Chat Completions'), 'the completion style kept its internal value');
  assert.equal(chat.textContent.includes('completion'), false, 'the bare style value leaked into the row');
  assert.ok(chat.textContent.includes('1 model'), 'one listed model did not read "1 model"');

  const resp = rowWith('RespProv');
  assert.ok(resp.textContent.includes('2 models'), 'two listed models did not read "2 models"');

  const bad = rowWith('BadProv');
  assert.ok(bad.textContent.includes('broken'), 'the broken badge did not render');
  assert.ok(bad.textContent.includes("The stored key can't be read"), 'the credential text did not render');
});

// 9 — a failed load is an error with Retry, never the empty state.
test('a failed load shows Could not load providers with Retry, not the empty box', async () => {
  await mount({
    providers: [], providerStatus: 'error', providerError: 'the catalog read failed', presets: [],
    routes: { 'GET /api/providers': { data: [prov('retryprov', { name: 'RetryProv' })] } },
  });
  await until(() => doc.body.textContent.includes('Could not load providers'), 'the error block did not render');
  assert.ok(doc.body.textContent.includes('the catalog read failed'), 'the server message did not render');
  assert.equal(doc.body.textContent.includes('No providers yet'), false, 'the empty state rendered over an error');
  const retry = [...doc.querySelectorAll('button')].find((b) => b.textContent === 'Retry');
  assert.ok(retry, 'no Retry button on the failed load');
  retry.click();
  await until(() => doc.body.textContent.includes('RetryProv'), 'the retry did not load the providers');
});
