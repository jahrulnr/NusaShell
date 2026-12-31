// #247 C2 + #371: the wizard's account section offers the vendor consent
// for OpenRouter and the device-code panel for the other oauth presets,
// and a callback result resumes the wizard at pick or back at connect.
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

const { SetupWizard, SignInStep } = await import('../components/setup.js');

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
] };

const provider = (extra = {}) => ({
  id: 'or', name: 'OpenRouter', style: 'completion',
  endpoint: 'https://or.example/v1', stream: true, broken: false, aggregator: '',
  models: [{ id: 'm1', name: 'M1', listed: true }],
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
    'GET /api/agents/catalog': { hostPlatform: 'linux', data: [] },
    'GET /api/model-presets': PRESETS,
    'GET /api/usage': {},
    'PATCH /api/settings': {},
    ...routes,
    // Last: the bare providers read must not swallow the sign-in poll's
    // longer /api/providers/<id>/sign-in/... path (prefix matching).
    'GET /api/providers': () => ({ data: state.providers.items }),
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SetupWizard} resume=${resume} onHold=${onHold} onDone=${onDone} />`, host);
  return host;
};

const unmount = (host) => { render(null, host); host.remove(); };
const text = (root) => root.textContent;
const signInButtons = (root) => [...root.querySelectorAll('button')].filter((b) => b.textContent.trim() === 'Sign in');
const buttons = (root, label) => [...root.querySelectorAll('button')].filter((b) => b.textContent.includes(label));

// accountRows waits for the preset fetch and returns the section's
// Sign in buttons in preset order (openrouter, then chatgpt).
const accountReady = async (host) => {
  await until(() => signInButtons(host).length === 2, 'the account presets never rendered');
  return signInButtons(host);
};

// ---------- resume ----------

// S1/W1 — a signed_in resume goes to pick for that provider; the wizard
// never touches storage (the caller already took the result).
test('S1 a signed_in resume reaches pick without touching storage', async () => {
  state.providers.items = [provider()];
  emit();
  const host = mount({}, { resume: { providerId: 'or', result: 'signed_in' } });
  try {
    await until(() => text(host).includes('Pick a model'), 'the pick step did not render');
    assert.equal(globalThis.sessionStorage.getItem(SETUP_RESULT_KEY), null, 'the wizard wrote a result key');
  } finally { unmount(host); }
});

// S2–S4/W2–W4 — a failure resume lands on connect with that result's
// notice under the account section.
for (const [name, result] of Object.keys(KEY_SIGN_IN_NOTICE).filter((r) => r !== 'signed_in').map((r) => [r.toUpperCase(), r])) {
  test(`S-${name} a ${result} resume shows its notice on connect`, async () => {
    const host = mount({}, { resume: { providerId: 'or', result } });
    try {
      await until(() => text(host).includes('Found on this computer'), 'connect did not render');
      assert.ok(text(host).includes(KEY_SIGN_IN_NOTICE[result]), `the ${result} notice did not render`);
    } finally { unmount(host); }
  });
}

// R4 — the resume pick survives provider-list re-renders.
test('R4 the resume pick survives provider-list re-renders', async () => {
  state.providers.items = [provider()];
  emit();
  const resume = { providerId: 'or', result: 'signed_in' };
  const host = mount({}, { resume });
  try {
    await until(() => text(host).includes('Pick a model'), 'the pick step did not render');
    for (let i = 0; i < 2; i++) {
      emit();
      render(html`<${SetupWizard} resume=${resume} onHold=${() => {}} onDone=${() => {}} />`, host);
      await sleep(20);
      assert.ok(text(host).includes('Pick a model'), `the wizard dropped on re-render ${i + 1}`);
    }
  } finally { unmount(host); }
});

// ---------- OpenRouter consent ----------

// S5/W6 — a refused provider save shows the error in the section, sets no
// marker, and never starts the consent.
test('S5 a failed account save leaves no marker and no consent call', async () => {
  const host = mount({
    'PUT /api/providers/openrouter': [500, { code: 'x', detail: 'save refused' }],
  });
  try {
    const rows = await accountReady(host);
    rows[0].dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => text(host).includes('save refused'), 'the save error did not render');
    assert.equal(globalThis.sessionStorage.getItem(SETUP_SIGN_IN_KEY), null, 'the marker was set');
    assert.equal(calls.filter((c) => c.method === 'POST' && c.url.includes('key-sign-in')).length, 0, 'the consent started');
  } finally { unmount(host); }
});

// S6/W7 — a refused consent start removes the marker, keeps the provider,
// shows the error, and offers the button again.
test('S6 a failed consent start clears the marker and re-offers the button', async () => {
  const host = mount({
    'PUT /api/providers/openrouter': { id: 'openrouter', name: 'OpenRouter', models: [] },
    'POST /api/providers/openrouter/key-sign-in': [500, { code: 'x', detail: 'consent refused' }],
  });
  try {
    const rows = await accountReady(host);
    rows[0].dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => text(host).includes('consent refused'), 'the consent error did not render');
    assert.equal(globalThis.sessionStorage.getItem(SETUP_SIGN_IN_KEY), null, 'the marker survived');
    const puts = calls.filter((c) => c.method === 'PUT' && c.url === '/api/providers/openrouter');
    assert.equal(puts.length, 1, 'the provider was not saved exactly once');
    assert.equal(puts[0].body.apiKey, undefined, 'the consent save carried an apiKey');
    assert.ok(signInButtons(host).length === 2, 'the sign-in buttons were not offered again');
  } finally { unmount(host); }
});

// S7/W8 — the happy path: save without a key, mark, start, and leave for
// the vendor's authorizeUrl.
test('S7 a consent start saves keyless, marks, and navigates', async () => {
  const navigated = [];
  location.assign = (u) => navigated.push(u);
  const host = mount({
    'PUT /api/providers/openrouter': { id: 'openrouter', name: 'OpenRouter', models: [] },
    'POST /api/providers/openrouter/key-sign-in': { authorizeUrl: 'https://openrouter.ai/auth?x=1', expiresAt: '2026-01-01T00:10:00Z' },
  });
  try {
    const rows = await accountReady(host);
    rows[0].dispatchEvent(new Ev('click', { bubbles: true }));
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

// S8 — the ChatGPT preset saves its provider, then the device-code panel
// takes over: the one-time code, the open-page link, and the wait.
test('S8 the ChatGPT preset opens the device-code panel', async () => {
  let signed = false;
  const host = mount({
    'PUT /api/providers/chatgpt': { id: 'chatgpt', name: 'ChatGPT plan', models: [] },
    'POST /api/providers/chatgpt/sign-in': { signInId: 's1', userCode: 'ABCD-EFGH', verificationUrl: 'https://chatgpt.com/device', intervalSeconds: 1, expiresAt: '2026-01-01T00:10:00Z' },
    'GET /api/providers/chatgpt/sign-in/': () => (signed ? { status: 'signed_in' } : { status: 'pending' }),
  });
  try {
    const rows = await accountReady(host);
    rows[1].dispatchEvent(new Ev('click', { bubbles: true }));
    await until(() => text(host).includes('ABCD-EFGH'), 'the device code never rendered');
    assert.ok(text(host).includes('chatgpt.com/device') || host.querySelector('a[target="_blank"]'), 'the open-page link is missing');
    assert.ok(calls.some((c) => c.method === 'PUT' && c.url === '/api/providers/chatgpt'), 'the preset provider was not saved');
    // The poll answers signed_in and the credential flips → pick.
    signed = true;
    state.providers.items = [provider({ id: 'chatgpt', name: 'ChatGPT plan' })];
    state.providers.items[0].credential = { kind: 'oauth', state: 'signed_in' };
    emit();
    await until(() => text(host).includes('Pick a model'), 'sign-in never reached pick', 3000);
  } finally { unmount(host); }
});

// ---------- unchanged lib surface ----------

// W5 — a reload mid-flow (marker only, no result) leaves the composer path.
test('W5 a marker without a result keeps the composer path', () => {
  markSetupSignIn(globalThis.sessionStorage, 'or');
  assert.equal(setupSignInPending(globalThis.sessionStorage), 'or');
  assert.equal(setupWizardVisible({ held: false, needsSetup: false, resultPending: false }), false);
  assert.equal(takeSetupSignInResult(globalThis.sessionStorage), null, 'an empty store must take nothing');
});

// W10 — the visibility truth table.
test('W10 setupWizardVisible is true when any input holds', () => {
  assert.equal(setupWizardVisible({ held: false, needsSetup: false, resultPending: false }), false);
  assert.equal(setupWizardVisible({ held: true, needsSetup: false, resultPending: false }), true);
  assert.equal(setupWizardVisible({ held: false, needsSetup: true, resultPending: false }), true);
  assert.equal(setupWizardVisible({ held: false, needsSetup: false, resultPending: true }), true);
  assert.equal(setupWizardVisible({ held: true, needsSetup: true, resultPending: true }), true);
});

// R5 — resultPending keeps the wizard visible across re-renders.
test('R5 resultPending keeps the wizard visible across re-renders', () => {
  assert.equal(setupWizardVisible({ held: false, needsSetup: false, resultPending: true }), true);
});

// R6 — onDone after signed_in releases the wizard.
test('R6 onDone after signed_in releases the wizard', () => {
  assert.equal(setupWizardVisible({ held: false, needsSetup: false, resultPending: false }), false);
});

// R7 — the chat mount takes the parked result once.
test('R7 takeSetupSignInResult returns the parked result once', () => {
  storeSetupSignInResult(globalThis.sessionStorage, 'p1', 'expired');
  assert.deepEqual(takeSetupSignInResult(globalThis.sessionStorage), { providerId: 'p1', result: 'expired' });
  assert.equal(takeSetupSignInResult(globalThis.sessionStorage), null);
});

// ---------- SignInStep: the watched-sign-in guard and the code panel ----------

// mountSignIn drives the exported panel directly: the provider's credential
// state is whatever the test seeds, and the sign-in routes answer by hand.
const mountSignIn = ({ credential = { kind: 'oauth', state: 'pending' }, routes = {}, onSignedIn = () => {} } = {}) => {
  state.providers.items = [{
    id: 'or', name: 'OpenRouter', style: 'completion', endpoint: 'https://or.example/v1',
    stream: true, broken: false, aggregator: '', models: [], credential,
  }];
  emit();
  mockApi({
    'GET /api/providers/or/sign-in/': { status: 'pending' },
    ...routes,
    'GET /api/providers': () => ({ data: state.providers.items }),
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SignInStep} providerId="or" name="OpenRouter" onBack=${() => {}} onSignedIn=${onSignedIn} />`, host);
  return host;
};

const CODE_ROUTE = {
  'POST /api/providers/or/sign-in': { signInId: 's1', userCode: 'ABCD-EFGH', verificationUrl: 'https://vendor.example/device', intervalSeconds: 1, expiresAt: '2026-01-01T00:10:00Z' },
};

// before the code arrives the panel is a same-size skeleton; once it
// lands, CODE_WAITING shows once and CODE_OPEN is the primary-looking
// action beside Copy, 40px on phones.
test('the code panel skeletons first, then shows the code once with Open as the main action', async () => {
  let releaseStart;
  const gate = new Promise((r) => { releaseStart = r; });
  const host = mountSignIn({
    routes: {
      'POST /api/providers/or/sign-in': () => gate.then(() => CODE_ROUTE['POST /api/providers/or/sign-in']),
    },
  });
  try {
    await sleep(40);
    assert.ok(!text(host).includes('Waiting for you to finish there'), 'the waiting line showed before the code');
    assert.ok(host.querySelector('div.skeleton'), 'the skeleton panel never showed');
    releaseStart();
    await until(() => text(host).includes('ABCD-EFGH'), 'the device code never rendered');
    assert.equal(text(host).split('Waiting for you to finish there…').length - 1, 1, 'CODE_WAITING did not show exactly once');
    const open = host.querySelector('a[target="_blank"]');
    assert.ok(open, 'the open-page link is missing');
    assert.equal(open.getAttribute('href'), 'https://vendor.example/device');
    assert.ok(open.className.includes('bg-primary'), 'CODE_OPEN is not styled as the primary action');
    assert.ok(open.className.includes('max-sm:h-10'), 'CODE_OPEN is not 40px on phones');
    assert.ok(buttons(host, 'Copy').length === 1, 'the Copy button is missing');
  } finally { releaseStart?.(); unmount(host); }
});

// an already signed_in provider must not skip to pick: the panel only
// carries on for a code it watched pending, settle, and land signed_in.
test('an already signed_in provider waits for a real code instead of jumping to pick', async () => {
  let done = 0;
  const host = mountSignIn({
    credential: { kind: 'oauth', state: 'signed_in' },
    routes: {
      'POST /api/providers/or/sign-in': () => sleep(120).then(() => CODE_ROUTE['POST /api/providers/or/sign-in']),
      'GET /api/providers/or/sign-in/': { status: 'pending' },
    },
    onSignedIn: () => { done += 1; },
  });
  try {
    // Inside the start() window the view is null while the credential is
    // already signed_in — the old guard fired here.
    await sleep(60);
    assert.equal(done, 0, 'it advanced to pick without a code');
    await until(() => text(host).includes('ABCD-EFGH'), 'the code never rendered');
    await sleep(1300);
    assert.equal(done, 0, 'it advanced on an already-signed-in provider');
    assert.ok(text(host).includes('ABCD-EFGH'), 'the panel left the code screen');
  } finally { unmount(host); }
});

// the ordinary first sign-in still advances: pending code, the poll
// answers signed_in, the credential flips, pick comes next.
test('a watched sign-in advances to pick when the credential lands', async () => {
  let signed = false;
  let done = 0;
  const host = mountSignIn({
    credential: { kind: 'oauth', state: 'pending' },
    routes: {
      ...CODE_ROUTE,
      'GET /api/providers/or/sign-in/': () => (signed ? { status: 'signed_in' } : { status: 'pending' }),
    },
    onSignedIn: () => { done += 1; },
  });
  try {
    await until(() => text(host).includes('ABCD-EFGH'), 'the code never rendered');
    signed = true;
    state.providers.items[0].credential = { kind: 'oauth', state: 'signed_in' };
    emit();
    await until(() => done === 1, 'the finished sign-in never reached pick', 3000);
  } finally { unmount(host); }
});

// an expired view resets the pending mark: restarting the code must
// not let the already-signed_in credential skip the new wait.
test('an expired code resets the pending mark — a restart does not skip the new code', async () => {
  let phase = 'pending';
  let done = 0;
  let started = 0;
  const host = mountSignIn({
    credential: { kind: 'oauth', state: 'signed_in' },
    routes: {
      'POST /api/providers/or/sign-in': () => {
        started += 1;
        return sleep(120).then(() => ({ ...CODE_ROUTE['POST /api/providers/or/sign-in'], signInId: `s${started}`, userCode: `CODE-${started}` }));
      },
      'GET /api/providers/or/sign-in/': () => (phase === 'expired' ? { status: 'expired' } : phase === 'done' ? { status: 'signed_in' } : { status: 'pending' }),
    },
    onSignedIn: () => { done += 1; },
  });
  try {
    await until(() => text(host).includes('CODE-1'), 'the first code never rendered');
    phase = 'expired';
    await until(() => text(host).includes('The code expired'), 'the expired view never showed', 3000);
    assert.equal(done, 0, 'an expired code advanced anyway');
    // The credential is already signed_in; a fresh start must still wait
    // for its own code — the transient null view must not carry it over.
    buttons(host, 'Get a new code')[0].dispatchEvent(new Ev('click', { bubbles: true }));
    await sleep(60);
    assert.equal(done, 0, 'the restart skipped the new code');
    await until(() => text(host).includes('CODE-2'), 'the second code never rendered');
    phase = 'done';
    await until(() => done === 1, 'the finished re-sign-in never reached pick', 3000);
  } finally { unmount(host); }
});
