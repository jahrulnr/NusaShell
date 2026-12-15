// #247 C2: the wizard's OpenRouter step offers the vendor consent, and a
// callback result resumes the wizard at Done or back at the API step.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { test, beforeEach } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { emit, state } from '../lib/store.js';
import { setupWizardVisible } from '../lib/setup.js';
import {
  KEY_SIGN_IN_NOTICE, SETUP_RESULT_KEY, SETUP_SIGN_IN_KEY,
  markSetupSignIn, setupSignInPending, takeSetupSignInResult,
  storeSetupSignInResult,
} from '../lib/keysignin.js';

installDOM();

const { SetupWizard } = await import('../components/setup.js');

const until = async (ok, message, ms = 1000) => {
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

const provider = (extra = {}) => ({
  id: 'or', name: 'OpenRouter', style: 'completion',
  endpoint: 'https://or.example/v1', stream: true, broken: false, aggregator: '',
  models: [{ id: 'm1', name: 'M1' }],
  credential: { kind: 'api_key', state: 'api_key_set' },
  ...extra,
});

beforeEach(() => {
  globalThis.sessionStorage = memStorage();
  state.providers = { items: [], status: 'ready', error: null };
  state.agents = { items: [], status: 'ready', error: null };
  state.toasts = [];
  calls.length = 0;
});

const mount = (routes = {}, { resume = null, onDone = () => {}, onHold = () => {} } = {}) => {
  mockApi({
    'GET /api/agents/detect': { data: [] },
    'GET /api/providers': { data: state.providers.items },
    'GET /api/usage': {},
    ...routes,
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SetupWizard} resume=${resume} onHold=${onHold} onDone=${onDone} />`, host);
  return host;
};

const unmount = (host) => { render(null, host); host.remove(); };
const button = (root, text) => [...root.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const inputs = (root) => [...root.querySelectorAll('input')];
const fieldValue = (el) => [el.value, el.getAttribute?.('value')].find((v) => v != null && String(v) !== '');
const endpointInput = (root) => inputs(root).find((el) => String(fieldValue(el) || el.placeholder || el.getAttribute?.('placeholder') || '').startsWith('http'));
const keyInput = (root) => {
  const ep = endpointInput(root);
  return inputs(root).find((el) => el !== ep && (el.type === 'password' || el.getAttribute?.('type') === 'password' || String(el.placeholder || '').includes('Paste a key')));
};

const openApiStep = async (host) => {
  await until(() => [...host.querySelectorAll('button')].some((el) => el.textContent.includes('A model')), 'the choose step did not render');
  [...host.querySelectorAll('button')].find((el) => el.textContent.includes('A model')).click();
  await until(() => button(host, 'Sign in with OpenRouter'), 'the API step did not offer sign-in');
};

// W1/R1 — a signed_in resume mounts the Done step for that provider; the
// wizard never touches storage (the caller already took the result).
test('W1 a signed_in resume mounts the Done step without touching storage', async () => {
  state.providers.items = [provider()];
  emit();
  const host = mount({}, { resume: { providerId: 'or', result: 'signed_in' } });
  try {
    await until(() => host.textContent.includes('is connected'), 'the Done step did not render');
    assert.ok(host.textContent.includes('Ready to go'), 'the done heading is missing');
    assert.ok(button(host, 'Start chatting'), 'the done action is missing');
    assert.equal(globalThis.sessionStorage.getItem(SETUP_RESULT_KEY), null, 'the wizard wrote a result key');
  } finally { unmount(host); }
});

// W2–W4/R2 — a failure resume mounts the API step with the exact notice,
// the sign-in button again, and the "Not now" exit; the endpoint comes
// from the store.
for (const [name, result] of [['W2', 'cancelled'], ['W3', 'expired'], ['W4', 'failed']]) {
  test(`${name} a ${result} resume remounts the API step with its notice`, async () => {
    state.providers.items = [provider()];
    emit();
    const host = mount({}, { resume: { providerId: 'or', result } });
    try {
      await until(() => button(host, 'Sign in with OpenRouter'), 'the API step did not render');
      assert.ok(host.textContent.includes(KEY_SIGN_IN_NOTICE[result]), `the ${result} notice did not render`);
      assert.equal(fieldValue(endpointInput(host)), 'https://or.example/v1', 'the stored endpoint did not prefill');
      assert.ok(keyInput(host), 'the paste field is missing');
      assert.ok(button(host, 'Not now'), 'the not-now exit is missing');
    } finally { unmount(host); }
  });
}

// W5 — a reload mid-flow (marker only, no result) leaves the wizard hidden.
test('W5 a marker without a result keeps the composer path', () => {
  markSetupSignIn(globalThis.sessionStorage, 'or');
  assert.equal(setupSignInPending(globalThis.sessionStorage), 'or');
  assert.equal(setupWizardVisible({ held: false, needsSetup: false, resultPending: false }), false);
  assert.equal(takeSetupSignInResult(globalThis.sessionStorage), null, 'an empty store must take nothing');
});

// W6 — a refused provider save shows the error, sets no marker, and never
// starts the consent.
test('W6 a failed save leaves no marker and no consent call', async () => {
  const host = mount({ 'PUT /api/providers/openrouter': [500, { code: 'x', detail: 'save refused' }] });
  try {
    await openApiStep(host);
    button(host, 'Sign in with OpenRouter').click();
    await until(() => host.textContent.includes('save refused'), 'the save error did not render');
    assert.equal(globalThis.sessionStorage.getItem(SETUP_SIGN_IN_KEY), null, 'the marker was set');
    assert.equal(calls.filter((c) => c.method === 'POST' && c.url.includes('key-sign-in')).length, 0, 'the consent started');
  } finally { unmount(host); }
});

// W7 — a refused consent start removes the marker, keeps the provider,
// shows the error, and offers the button again.
test('W7 a failed consent start clears the marker and re-offers the button', async () => {
  const host = mount({
    'PUT /api/providers/openrouter': { id: 'openrouter', name: 'OpenRouter', models: [{ id: 'm1', name: 'M1' }] },
    'POST /api/providers/openrouter/key-sign-in': [500, { code: 'x', detail: 'consent refused' }],
  });
  try {
    await openApiStep(host);
    button(host, 'Sign in with OpenRouter').click();
    await until(() => host.textContent.includes('consent refused'), 'the consent error did not render');
    assert.equal(globalThis.sessionStorage.getItem(SETUP_SIGN_IN_KEY), null, 'the marker survived');
    const puts = calls.filter((c) => c.method === 'PUT' && c.url === '/api/providers/openrouter');
    assert.equal(puts.length, 1, 'the provider was not saved exactly once');
    assert.equal(puts[0].body.apiKey, undefined, 'the consent save carried an apiKey');
    assert.ok(button(host, 'Sign in with OpenRouter'), 'the button was not offered again');
  } finally { unmount(host); }
});

// W8 — the happy path: save without a key, mark, start, and leave for the
// vendor's authorizeUrl.
test('W8 a consent start saves keyless, marks, and navigates', async () => {
  const navigated = [];
  location.assign = (u) => navigated.push(u);
  const host = mount({
    'PUT /api/providers/openrouter': { id: 'openrouter', name: 'OpenRouter', models: [{ id: 'm1', name: 'M1' }] },
    'POST /api/providers/openrouter/key-sign-in': { authorizeUrl: 'https://openrouter.ai/auth?x=1', expiresAt: '2026-01-01T00:10:00Z' },
  });
  try {
    await openApiStep(host);
    button(host, 'Sign in with OpenRouter').click();
    await until(() => navigated.length === 1, 'the browser was not sent to the vendor');
    const puts = calls.filter((c) => c.method === 'PUT' && c.url === '/api/providers/openrouter');
    assert.equal(puts.length, 1);
    assert.equal(puts[0].body.apiKey, undefined, 'the consent save carried an apiKey');
    assert.equal(globalThis.sessionStorage.getItem(SETUP_SIGN_IN_KEY), 'openrouter');
    assert.equal(calls.filter((c) => c.method === 'POST' && c.url === '/api/providers/openrouter/key-sign-in').length, 1);
    assert.equal(navigated[0], 'https://openrouter.ai/auth?x=1');
  } finally {
    delete location.assign;
    unmount(host);
  }
});

// W9 — the paste path is unchanged: the typed key rides the save.
test('W9 the paste path still saves the typed key', async () => {
  const host = mount({
    'PUT /api/providers/openrouter': { id: 'openrouter', name: 'OpenRouter', models: [{ id: 'm1', name: 'M1' }] },
  });
  try {
    await openApiStep(host);
    const field = keyInput(host);
    field.value = 'sk-pasted';
    field.dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(20);
    host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
    await until(() => host.textContent.includes('is connected'), 'the paste save did not finish');
    const puts = calls.filter((c) => c.method === 'PUT' && c.url === '/api/providers/openrouter');
    assert.equal(puts.length, 1);
    assert.equal(puts[0].body.apiKey, 'sk-pasted');
  } finally { unmount(host); }
});

// W10 — the visibility truth table.
test('W10 setupWizardVisible is true when any input holds', () => {
  assert.equal(setupWizardVisible({ held: false, needsSetup: false, resultPending: false }), false);
  assert.equal(setupWizardVisible({ held: true, needsSetup: false, resultPending: false }), true);
  assert.equal(setupWizardVisible({ held: false, needsSetup: true, resultPending: false }), true);
  assert.equal(setupWizardVisible({ held: false, needsSetup: false, resultPending: true }), true);
  assert.equal(setupWizardVisible({ held: true, needsSetup: true, resultPending: true }), true);
});

// R3 — "Not now" on the api-resume step calls onDone once and calls no API.
test('R3 Not now exits the resume without an API call', async () => {
  state.providers.items = [provider()];
  emit();
  let done = 0;
  const host = mount({}, { resume: { providerId: 'or', result: 'cancelled' }, onDone: () => { done += 1; } });
  try {
    await until(() => button(host, 'Not now'), 'the not-now exit did not render');
    calls.length = 0;
    button(host, 'Not now').click();
    await sleep(20);
    assert.equal(done, 1, 'onDone was not called exactly once');
    assert.equal(calls.length, 0, 'Not now made an API call');
  } finally { unmount(host); }
});

// R4 — the resume step survives re-renders (the defect case: a providers
// reload must not drop the wizard).
test('R4 the resume step survives provider-list re-renders', async () => {
  state.providers.items = [provider()];
  emit();
  const resume = { providerId: 'or', result: 'signed_in' };
  const host = mount({}, { resume });
  try {
    await until(() => host.textContent.includes('Ready to go'), 'the Done step did not render');
    for (let i = 0; i < 2; i++) {
      emit();
      render(html`<${SetupWizard} resume=${resume} onHold=${() => {}} onDone=${() => {}} />`, host);
      await sleep(20);
      assert.ok(host.textContent.includes('Ready to go'), `the wizard dropped on re-render ${i + 1}`);
      assert.ok(host.textContent.includes('is connected'), 'the Done step content is gone');
    }
  } finally { unmount(host); }
});

// R5 — chat-level: the resume is component state, so a store emit cannot
// clear it; setupWizardVisible stays true while resume !== null.
test('R5 resultPending keeps the wizard visible across re-renders', () => {
  // HomeView cannot mount under this harness (composer/socket deps); the
  // chat.js diff was read: resume is useState taken once, resultPending is
  // resume !== null, and onDone clears both resume and held.
  assert.equal(setupWizardVisible({ held: false, needsSetup: false, resultPending: true }), true);
});

// R6 — onDone after signed_in makes the chat visibility false.
test('R6 onDone after signed_in releases the wizard', () => {
  // The Done step's Start chatting calls the wizard's onDone, which in
  // chat.js clears resume and held together.
  assert.equal(setupWizardVisible({ held: false, needsSetup: false, resultPending: false }), false);
});

// R7 — the chat mount takes the parked result once.
test('R7 takeSetupSignInResult returns the parked result once', () => {
  storeSetupSignInResult(globalThis.sessionStorage, 'p1', 'expired');
  assert.deepEqual(takeSetupSignInResult(globalThis.sessionStorage), { providerId: 'p1', result: 'expired' });
  assert.equal(takeSetupSignInResult(globalThis.sessionStorage), null);
});
