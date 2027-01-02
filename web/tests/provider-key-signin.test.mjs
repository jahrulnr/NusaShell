// Key sign-in (PKCE) for providers the server marks keySignInSupported:
// the consent button in the provider dialog, the callback page's code
// exchange at boot, and the exact owner-facing notices. The helpers are
// pure; finishKeySignIn gets its api/replaceState/toast injected so a
// test drives the whole callback without a page load.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { api, ApiError, setCsrf } from '../lib/api.js';
import {
  keySignInLabel, keySignInCallbackPath, keySignInNoticeFor,
  finishKeySignIn, KEY_SIGN_IN_HINT, KEY_SIGN_IN_NOTICE, SETUP_RESULT_KEY,
  markSetupSignIn, setupSignInPending, takeSetupSignInResult, storeSetupSignInResult,
} from '../lib/keysignin.js';

installDOM();

const { SettingsView } = await import('../components/settings.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

// ---------- helpers ----------

// K1 — the label gates on keySignInSupported alone.
test('K1 keySignInLabel renders only for a supported provider', () => {
  assert.equal(keySignInLabel({ keySignInSupported: true }), 'Sign in with OpenRouter');
  assert.equal(keySignInLabel({ keySignInSupported: false }), null);
  assert.equal(keySignInLabel({ endpoint: 'https://openrouter.ai/api/v1' }), null, 'endpoint never decides');
  assert.equal(keySignInLabel({}), null);
  assert.equal(keySignInLabel(null), null);
});

// K2 — the callback path is exactly /key-sign-in/<a>/<b>, segments decoded.
test('K2 keySignInCallbackPath parses only the two-segment callback', () => {
  assert.deepEqual(keySignInCallbackPath('/key-sign-in/p1/abc'), { providerId: 'p1', signInId: 'abc' });
  assert.deepEqual(keySignInCallbackPath('/key-sign-in/a%20b/c%2Fd'), { providerId: 'a b', signInId: 'c/d' });
  assert.equal(keySignInCallbackPath('/key-sign-in/p1'), null);
  assert.equal(keySignInCallbackPath('/key-sign-in/p1/abc/x'), null);
  assert.equal(keySignInCallbackPath('/'), null);
  assert.equal(keySignInCallbackPath('/key-sign-in//abc'), null);
  assert.equal(keySignInCallbackPath('/key-sign-in/p1/'), null);
  assert.equal(keySignInCallbackPath(''), null);
  assert.equal(keySignInCallbackPath(null), null);
});

// K3 — the notice texts are the contract's exact strings.
test('K3 KEY_SIGN_IN_NOTICE carries the exact texts', () => {
  assert.equal(KEY_SIGN_IN_NOTICE.signed_in, 'Signed in with OpenRouter. The key is saved.');
  assert.equal(KEY_SIGN_IN_NOTICE.cancelled, 'Sign-in with OpenRouter was cancelled. Paste a key to connect instead.');
  assert.equal(KEY_SIGN_IN_NOTICE.expired, 'This sign-in expired or was already used. Start it again.');
  assert.equal(KEY_SIGN_IN_NOTICE.failed, 'OpenRouter did not return a key. Start it again or paste a key.');
});

// K4 — an unknown result reads as the vendor's failure.
test('K4 keySignInNoticeFor maps unknown results to failed', () => {
  assert.equal(keySignInNoticeFor('nonsense'), KEY_SIGN_IN_NOTICE.failed);
  assert.equal(keySignInNoticeFor(undefined), KEY_SIGN_IN_NOTICE.failed);
  assert.equal(keySignInNoticeFor('signed_in'), KEY_SIGN_IN_NOTICE.signed_in);
});

// drive runs finishKeySignIn with recording replaceState/toast and a
// scripted completeKeySignIn.
const drive = async ({ pathname = '/key-sign-in/p1/sid', search = '?code=abc', complete } = {}) => {
  const done = [];
  const replaced = [];
  const toasts = [];
  const ok = await finishKeySignIn({
    pathname, search,
    api: { completeKeySignIn: async (p, s, c) => { done.push([p, s, c]); return complete(); } },
    replaceState: (h) => replaced.push(h),
    toast: (m) => toasts.push(m),
  });
  return { ok, done, replaced, toasts };
};

// K5 — a callback with a code exchanges it, lands on the provider, toasts.
test('K5 finishKeySignIn exchanges the code and lands on providers', async () => {
  const r = await drive({ complete: () => ({ result: 'signed_in' }) });
  assert.equal(r.ok, true);
  assert.deepEqual(r.done, [['p1', 'sid', 'abc']]);
  assert.deepEqual(r.replaced, ['/#/settings/providers/p1']);
  assert.deepEqual(r.toasts, [KEY_SIGN_IN_NOTICE.signed_in]);
});

// K6 — a 401 reads as expired; the address is still rewritten.
test('K6 a 401 from complete reads as expired and still rewrites', async () => {
  const r = await drive({ complete: () => { throw new ApiError(401, 'unauthenticated', 'sign in'); } });
  assert.equal(r.ok, true);
  assert.deepEqual(r.replaced, ['/#/settings/providers/p1']);
  assert.deepEqual(r.toasts, [KEY_SIGN_IN_NOTICE.expired]);
});

// K7 — no code in the query completes with "" and toasts cancelled.
test('K7 a missing code completes empty and toasts cancelled', async () => {
  const r = await drive({ search: '', complete: () => ({ result: 'cancelled' }) });
  assert.equal(r.ok, true);
  assert.deepEqual(r.done, [['p1', 'sid', '']]);
  assert.deepEqual(r.toasts, [KEY_SIGN_IN_NOTICE.cancelled]);
});

// K8 — any other failure reads as failed.
test('K8 a non-401 error toasts failed', async () => {
  const r = await drive({ complete: () => { throw new Error('boom'); } });
  assert.equal(r.ok, true);
  assert.deepEqual(r.replaced, ['/#/settings/providers/p1']);
  assert.deepEqual(r.toasts, [KEY_SIGN_IN_NOTICE.failed]);
});

// K9 — a non-callback path does nothing at all.
test('K9 finishKeySignIn ignores a non-callback path', async () => {
  const r = await drive({ pathname: '/settings/providers', complete: () => ({ result: 'signed_in' }) });
  assert.equal(r.ok, false);
  assert.deepEqual(r.done, []);
  assert.deepEqual(r.replaced, []);
  assert.deepEqual(r.toasts, []);
});

// K10 — exactly one complete call per finishKeySignIn.
test('K10 finishKeySignIn completes exactly once', async () => {
  const r = await drive({ complete: () => ({ result: 'failed' }) });
  assert.equal(r.done.length, 1);
});

// ---------- api ----------

// K11 — startKeySignIn POSTs the encoded provider id with the CSRF header.
test('K11 api.startKeySignIn posts to the encoded provider path', async () => {
  setCsrf('tok');
  try {
    mockApi({ 'POST /api/providers/p%2F1/key-sign-in': { authorizeUrl: 'https://openrouter.ai/auth?x=1', expiresAt: '2026-01-01T00:00:00Z' } });
    const res = await api.startKeySignIn('p/1');
    assert.equal(res.authorizeUrl, 'https://openrouter.ai/auth?x=1');
    assert.equal(calls.length, 1);
    assert.equal(calls[0].method, 'POST');
    assert.equal(calls[0].url, '/api/providers/p%2F1/key-sign-in');
    assert.equal(calls[0].headers['X-CSRF-Token'], 'tok');
  } finally {
    setCsrf('');
  }
});

// K12 — completeKeySignIn POSTs {code} to the encoded session path.
test('K12 api.completeKeySignIn posts the code to the complete path', async () => {
  setCsrf('tok');
  try {
    mockApi({ 'POST /api/providers/p1/key-sign-in/s%2F1/complete': { result: 'signed_in' } });
    const res = await api.completeKeySignIn('p1', 's/1', 'abc');
    assert.equal(res.result, 'signed_in');
    assert.equal(calls.length, 1);
    assert.equal(calls[0].method, 'POST');
    assert.equal(calls[0].url, '/api/providers/p1/key-sign-in/s%2F1/complete');
    assert.deepEqual(calls[0].body, { code: 'abc' });
    assert.equal(calls[0].headers['X-CSRF-Token'], 'tok');
  } finally {
    setCsrf('');
  }
});

// ---------- the provider dialog ----------

const prov = (extra = {}) => ({
  id: 'or', name: 'OpenRouter', style: 'completion', endpoint: 'https://openrouter.ai/api/v1',
  stream: true, broken: false, aggregator: '', models: [],
  credential: { kind: 'api_key', state: 'api_key_set' },
  signInSupported: false, ...extra,
});

const buttons = (text) => [...doc.querySelectorAll('button')].filter((el) => el.textContent.trim() === text);
const hasButton = (text) => buttons(text).length > 0;
const providerSection = () => doc.querySelector('[data-section="provider"]');

// openProvider mounts the settings page on the provider's dialog and
// switches to its Provider section — where the credential block lives.
const openProvider = async (provider, routes = {}) => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.projects = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section: 'providers', arg: provider.id };
  state.providers = { items: [provider], status: 'ready', error: null };
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/providers': { data: [provider] },
    ...routes,
  });
  calls.length = 0;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => hasButton('Provider'), 'the provider dialog did not open');
  buttons('Provider')[0].click();
  await until(() => {
    const el = doc.querySelector('[data-section="provider"]');
    return el && !el.className.includes('hidden');
  }, 'the Provider section did not open');
  return host;
};

// K13 — a supported provider shows the consent button and its hint; an
// unsupported one shows neither.
test('K13 the consent button and hint render only when supported', async () => {
  const supported = await openProvider(prov({ keySignInSupported: true }));
  try {
    await until(() => hasButton('Sign in with OpenRouter'), 'the consent button did not render');
    assert.ok(providerSection().textContent.includes(KEY_SIGN_IN_HINT), 'the hint did not render');
  } finally {
    render(null, supported);
    supported.remove();
  }
  const plain = await openProvider(prov());
  try {
    await until(() => providerSection().textContent.includes('API key'), 'the key field did not render');
    assert.equal(hasButton('Sign in with OpenRouter'), false, 'no consent button without support');
    assert.equal(providerSection().textContent.includes(KEY_SIGN_IN_HINT), false, 'no hint without support');
  } finally {
    render(null, plain);
    plain.remove();
  }
});

// K14 — a click POSTs the start route once and leaves for authorizeUrl.
test('K14 clicking the button starts the consent and navigates', async () => {
  const navigated = [];
  location.assign = (u) => navigated.push(u);
  const host = await openProvider(prov({ keySignInSupported: true }), {
    'POST /api/providers/or/key-sign-in': {
      authorizeUrl: 'https://openrouter.ai/auth?callback_url=x&code_challenge=y',
      expiresAt: '2026-01-01T00:10:00Z',
    },
  });
  try {
    await until(() => hasButton('Sign in with OpenRouter'), 'the consent button did not render');
    buttons('Sign in with OpenRouter')[0].click();
    await until(() => navigated.length === 1, 'the browser was not sent to the vendor');
    assert.equal(calls.filter((c) => c.method === 'POST' && c.url === '/api/providers/or/key-sign-in').length, 1, 'the start POST was not sent once');
    assert.equal(navigated[0], 'https://openrouter.ai/auth?callback_url=x&code_challenge=y');
  } finally {
    delete location.assign;
    render(null, host);
    host.remove();
  }
});

// K15 — a refused start shows the server's message under "Sign-in failed".
test('K15 a failed start shows the server message', async () => {
  const host = await openProvider(prov({ keySignInSupported: true }), {
    'POST /api/providers/or/key-sign-in': [409, { code: 'conflict', detail: 'this provider does not support key sign-in' }],
  });
  try {
    buttons('Sign in with OpenRouter')[0].click();
    await until(() => providerSection().textContent.includes('Sign-in failed'), 'the error block did not render');
    assert.ok(providerSection().textContent.includes('this provider does not support key sign-in'), 'the server detail is missing');
  } finally {
    render(null, host);
    host.remove();
  }
});

// ---------- wizard sign-in routing (#247 C1) ----------

// memStorage is the smallest Web Storage double the helpers need.
const memStorage = () => {
  const m = new Map();
  return {
    getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => { m.set(k, String(v)); },
    removeItem: (k) => { m.delete(k); },
  };
};

// driveSt is drive() plus the storage the callback consults.
const driveSt = async ({ storage, pathname = '/key-sign-in/p1/sid', search = '?code=abc', complete } = {}) => {
  const done = [];
  const replaced = [];
  const toasts = [];
  const ok = await finishKeySignIn({
    pathname, search, storage,
    api: { completeKeySignIn: async (p, s, c) => { done.push([p, s, c]); return complete(); } },
    replaceState: (h) => replaced.push(h),
    toast: (m) => toasts.push(m),
  });
  return { ok, done, replaced, toasts };
};

// KA — the marker round-trips; nothing marked reads as ''.
test('KA markSetupSignIn/setupSignInPending round-trips the provider id', () => {
  const st = memStorage();
  assert.equal(setupSignInPending(st), '');
  markSetupSignIn(st, 'p1');
  assert.equal(setupSignInPending(st), 'p1');
});

// KB — the parked result is taken exactly once.
test('KB takeSetupSignInResult returns the stored result once', () => {
  const st = memStorage();
  assert.equal(takeSetupSignInResult(st), null);
  storeSetupSignInResult(st, 'p1', 'signed_in');
  assert.deepEqual(takeSetupSignInResult(st), { providerId: 'p1', result: 'signed_in' });
  assert.equal(takeSetupSignInResult(st), null);
});

// KC — malformed JSON reads as null and the key is removed.
test('KC a malformed stored result reads as null and clears the key', () => {
  const st = memStorage();
  st.setItem(SETUP_RESULT_KEY, '{not json');
  assert.equal(takeSetupSignInResult(st), null);
  assert.equal(st.getItem(SETUP_RESULT_KEY), null);
});

// KD — a wizard callback for the marked provider lands on '/', parks the
// result, and clears the marker.
test('KD a wizard callback stores the result and lands on the New thread screen, where the wizard is', async () => {
  const st = memStorage();
  markSetupSignIn(st, 'p1');
  const r = await driveSt({ storage: st, complete: () => ({ result: 'signed_in' }) });
  assert.equal(r.ok, true);
  assert.deepEqual(r.replaced, ['/#/']);
  assert.deepEqual(r.toasts, [KEY_SIGN_IN_NOTICE.signed_in]);
  assert.equal(setupSignInPending(st), '');
  assert.deepEqual(takeSetupSignInResult(st), { providerId: 'p1', result: 'signed_in' });
});

// KE — every result word routes back with its own notice.
test('KE every result word routes back with its own notice', async () => {
  for (const result of ['signed_in', 'cancelled', 'expired', 'failed']) {
    const st = memStorage();
    markSetupSignIn(st, 'p1');
    const r = await driveSt({ storage: st, complete: () => ({ result }) });
    assert.equal(r.ok, true, result);
    assert.deepEqual(r.replaced, ['/#/'], result);
    assert.deepEqual(r.toasts, [KEY_SIGN_IN_NOTICE[result]], result);
    assert.deepEqual(takeSetupSignInResult(st), { providerId: 'p1', result });
  }
});

// KF — a 401 still maps to expired on the wizard path.
test('KF a 401 with a wizard marker stores expired', async () => {
  const st = memStorage();
  markSetupSignIn(st, 'p1');
  const r = await driveSt({ storage: st, complete: () => { throw new ApiError(401, 'unauthenticated', 'sign in'); } });
  assert.equal(r.ok, true);
  assert.deepEqual(r.replaced, ['/#/']);
  assert.deepEqual(r.toasts, [KEY_SIGN_IN_NOTICE.expired]);
  assert.deepEqual(takeSetupSignInResult(st), { providerId: 'p1', result: 'expired' });
});

// KG — a non-401 error still maps to failed on the wizard path.
test('KG a non-401 error with a wizard marker stores failed', async () => {
  const st = memStorage();
  markSetupSignIn(st, 'p1');
  const r = await driveSt({ storage: st, complete: () => { throw new Error('boom'); } });
  assert.equal(r.ok, true);
  assert.deepEqual(r.replaced, ['/#/']);
  assert.deepEqual(r.toasts, [KEY_SIGN_IN_NOTICE.failed]);
  assert.deepEqual(takeSetupSignInResult(st), { providerId: 'p1', result: 'failed' });
});

// KH — a marker for a different provider keeps today's settings landing
// and leaves the marker and the result store untouched.
test('KH a marker for another provider keeps the settings landing', async () => {
  const st = memStorage();
  markSetupSignIn(st, 'other');
  const r = await driveSt({ storage: st, complete: () => ({ result: 'signed_in' }) });
  assert.equal(r.ok, true);
  assert.deepEqual(r.replaced, ['/#/settings/providers/p1']);
  assert.deepEqual(r.toasts, [KEY_SIGN_IN_NOTICE.signed_in]);
  assert.equal(setupSignInPending(st), 'other');
  assert.equal(st.getItem(SETUP_RESULT_KEY), null);
});

// KI — no marker at all is today's behavior.
test('KI no marker keeps the settings landing', async () => {
  const r = await driveSt({ storage: memStorage(), complete: () => ({ result: 'signed_in' }) });
  assert.equal(r.ok, true);
  assert.deepEqual(r.replaced, ['/#/settings/providers/p1']);
  assert.deepEqual(r.toasts, [KEY_SIGN_IN_NOTICE.signed_in]);
});

// KJ — a non-callback path returns false and touches neither callback.
test('KJ a non-callback path does nothing even with a marker', async () => {
  const st = memStorage();
  markSetupSignIn(st, 'p1');
  const r = await driveSt({ storage: st, pathname: '/', complete: () => ({ result: 'signed_in' }) });
  assert.equal(r.ok, false);
  assert.deepEqual(r.replaced, []);
  assert.deepEqual(r.toasts, []);
  assert.equal(setupSignInPending(st), 'p1');
});
