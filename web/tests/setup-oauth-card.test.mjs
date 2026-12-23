// The setup wizard's account section lists the oauth presets — ChatGPT
// plan and OpenRouter — with their notes, leaves api_key presets to the
// key section, and keeps a preset-load failure inside its own section.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { test, beforeEach } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { resetModelPresets } from '../lib/modelpresets.js';

installDOM();

const { SetupWizard } = await import('../components/setup.js');

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const memStorage = () => {
  const m = new Map();
  return {
    getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => { m.set(k, String(v)); },
    removeItem: (k) => { m.delete(k); },
  };
};

const PRESETS = { data: [
  { id: 'openrouter', title: 'OpenRouter', why: 'One API key reaches many models.', endpoint: 'https://openrouter.ai/api/v1', style: 'completion', needsKey: true, local: false, custom: false, connection: 'oauth' },
  { id: 'chatgpt', title: 'ChatGPT plan', why: 'Your ChatGPT subscription.', endpoint: 'https://chatgpt.com/backend-api/codex', style: 'responses', needsKey: false, local: false, custom: false, connection: 'oauth' },
  { id: 'ollama', title: 'Ollama (this machine)', why: 'Runs on this computer.', endpoint: 'http://localhost:11434/v1', style: 'completion', needsKey: false, local: true, custom: false, connection: 'api_key' },
] };

beforeEach(() => {
  resetModelPresets();
  globalThis.sessionStorage = memStorage();
  state.providers = { items: [], status: 'ready', error: null };
  state.agents = { items: [], status: 'ready', error: null };
  state.toasts = [];
  calls.length = 0;
});

const mount = (routes = {}) => {
  mockApi({
    'GET /api/agents/detect': { data: [] },
    'GET /api/agents/catalog': { hostPlatform: 'linux', data: [] },
    'GET /api/providers': { data: [] },
    'GET /api/model-presets': PRESETS,
    'GET /api/usage': {},
    ...routes,
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SetupWizard} onHold=${() => {}} onDone=${() => {}} />`, host);
  return host;
};

const unmount = (host) => { render(null, host); host.remove(); };
const text = (root) => root.textContent;
const signInButtons = (root) => [...root.querySelectorAll('button')].filter((b) => b.textContent.trim() === 'Sign in');
const buttonRetry = (root) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Retry');

// O1 — the account section offers the two oauth presets with their notes;
// the api_key preset stays in the key section.
test('O1 the account section lists the oauth presets with their notes', async () => {
  const host = mount();
  try {
    await until(() => signInButtons(host).length === 2, 'the account presets never rendered');
    assert.ok(text(host).includes('ChatGPT plan'));
    assert.ok(text(host).includes('OpenRouter'));
    assert.ok(text(host).includes('Use the subscription you already pay for'));
    assert.ok(text(host).includes('Hundreds of models, some of them free'));
    // The api_key preset is not an account row.
    assert.ok(!text(host).includes('Ollama (this machine)'), 'an api_key preset leaked into the account section');
  } finally { unmount(host); }
});

// O2 — a preset-load failure shows its error with retry inside the
// account section only; the key section keeps working.
test('O2 a preset failure stays inside the account section', async () => {
  let fail = true;
  const host = mount({
    'GET /api/model-presets': () => (fail ? [500, { code: 'x', detail: 'presets refused' }] : PRESETS),
  });
  try {
    await until(() => text(host).includes('presets refused'), 'the preset error never rendered');
    assert.ok(buttonRetry(host), 'the section lost its retry');
    // The key section is untouched: its field and hint still render.
    assert.ok([...host.querySelectorAll('input')].some((el) => el.getAttribute?.('type') === 'password'), 'the key field vanished');
    assert.ok(text(host).includes('Paste an API key'), 'the key section vanished');
    fail = false;
    buttonRetry(host).dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => signInButtons(host).length === 2, 'the retry never recovered the presets');
  } finally { unmount(host); }
});

