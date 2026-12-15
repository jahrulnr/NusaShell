// Settings → Providers: a provider the server marks signInSupported offers
// "Sign in" (or "Sign in again" for a needs_sign_in credential). The click
// starts a device-code session, the pending block shows the owner-facing
// code and verification URL, and the client polls the server no faster
// than intervalSeconds until a terminal status — then the list reloads
// through loadProviders like sign-out does. Server strings render as text.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';

installDOM();

const { SettingsView } = await import('../components/settings.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const prov = (credential, extra = {}) => ({
  id: 'or', name: 'OpenRouter', style: 'completion', endpoint: 'https://openrouter.ai/api/v1',
  stream: true, broken: false, aggregator: '', models: [],
  credential, signInSupported: false, ...extra,
});

const buttons = (text) => [...doc.querySelectorAll('button')].filter((el) => el.textContent.trim() === text);
const hasButton = (text) => buttons(text).length > 0;
const providerSection = () => doc.querySelector('[data-section="provider"]');
const isDisabled = (b) => b.getAttribute('disabled') != null;

const startCalls = () => calls.filter((c) => c.method === 'POST' && c.url.endsWith('/sign-in'));
const pollCalls = () => calls.filter((c) => c.method === 'GET' && c.url.includes('/sign-in/'));

// startBody is the 202 answer; intervalSeconds stays large unless a test
// exercises the poll cadence, so the first poll never fires mid-assertion.
const startBody = (extra = {}) => ({
  signInId: 'sess-1', userCode: 'ABCD-1234', verificationUrl: 'https://vendor.example/device',
  intervalSeconds: 30, expiresAt: new Date(Date.now() + 900_000).toISOString(), ...extra,
});

// signInRoutes builds the two mocked routes for one provider. They must be
// inserted BEFORE 'GET /api/providers' — mockApi matches by prefix in
// insertion order and the list route would otherwise swallow the poll URL.
const signInRoutes = (pid, { start, poll } = {}) => ({
  [`POST /api/providers/${pid}/sign-in`]: start === undefined ? [202, startBody()] : start,
  [`GET /api/providers/${pid}/sign-in/`]: poll || { status: 'pending' },
});

// openProvider mounts the settings page on the provider's dialog and
// switches to its Provider section — where the credential block lives.
const openProvider = async (provider, { pre = {}, routes = {} } = {}) => {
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
    ...pre,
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

// X1 — signInSupported false → no sign-in button, and no sign-in call.
test('X1 unsupported provider shows no sign-in button', async () => {
  const host = await openProvider(prov({ kind: 'none', state: 'unset' }));
  try {
    await until(() => providerSection().textContent.includes('No credential'), 'the credential state did not render');
    assert.equal(hasButton('Sign in'), false, 'no Sign in without signInSupported');
    assert.equal(hasButton('Sign in again'), false);
    assert.equal(startCalls().length, 0, 'no sign-in request may be made');
  } finally {
    render(null, host);
    host.remove();
  }
});

// X2 — supported, kind none → "Sign in".
test('X2 supported provider with no credential offers "Sign in"', async () => {
  const host = await openProvider(prov({ kind: 'none', state: 'unset' }, { signInSupported: true }));
  try {
    await until(() => hasButton('Sign in'), 'the Sign in button did not render');
    assert.equal(hasButton('Sign in again'), false);
  } finally {
    render(null, host);
    host.remove();
  }
});

// X3 — supported, oauth needs_sign_in → "Sign in again".
test('X3 needs-sign-in oauth offers "Sign in again"', async () => {
  const host = await openProvider(prov({
    kind: 'oauth', state: 'needs_sign_in',
    account: { email: 'owner@example.com', name: '' },
  }, { signInSupported: true }));
  try {
    await until(() => hasButton('Sign in again'), 'the Sign in again button did not render');
    assert.equal(hasButton('Sign in'), false);
  } finally {
    render(null, host);
    host.remove();
  }
});

// X4 — supported, oauth signed_in → "Sign in" (a fresh sign-in, not a
// renewal — the account is usable but the owner may start another).
test('X4 signed-in oauth offers "Sign in"', async () => {
  const host = await openProvider(prov({
    kind: 'oauth', state: 'signed_in',
    account: { email: 'owner@example.com', name: '' },
  }, { signInSupported: true }));
  try {
    await until(() => hasButton('Sign in'), 'the Sign in button did not render');
    assert.equal(hasButton('Sign in again'), false);
  } finally {
    render(null, host);
    host.remove();
  }
});

// X5 — a click POSTs the start route once and shows the pending copy: the
// verification URL as a real link, the one-time code as text.
test('X5 start shows the pending instructions with link and code', async () => {
  const host = await openProvider(
    prov({ kind: 'none', state: 'unset' }, { signInSupported: true }),
    { pre: signInRoutes('or', { start: [202, startBody()] }) },
  );
  try {
    await until(() => hasButton('Sign in'), 'Sign in did not render');
    buttons('Sign in')[0].click();
    await until(() => startCalls().length === 1, 'the start POST was not sent');
    assert.equal(startCalls()[0].url, '/api/providers/or/sign-in');
    await until(() => providerSection().textContent.includes('Keep this page open until it finishes.'), 'the pending block did not render');
    const line = [...providerSection().querySelectorAll('p')].find((p) => p.textContent.includes('enter the code'));
    assert.ok(line, 'the code line did not render');
    assert.ok(line.textContent.includes('ABCD-1234'), `the user code is missing: ${line.textContent}`);
    const a = line.querySelector('a');
    assert.ok(a, 'the verification URL did not render as a link');
    assert.equal(a.getAttribute('href'), 'https://vendor.example/device');
    assert.equal(a.getAttribute('target'), '_blank');
    assert.equal(a.getAttribute('rel'), 'noopener noreferrer');
    assert.ok(line.textContent.includes('Open https://vendor.example/device and enter the code ABCD-1234.'), `copy drifted: ${line.textContent}`);
  } finally {
    render(null, host);
    host.remove();
  }
});

// X6 — a verification URL outside http(s) renders as text, never a link.
test('X6 a non-http verification URL renders as text', async () => {
  const host = await openProvider(
    prov({ kind: 'none', state: 'unset' }, { signInSupported: true }),
    { pre: signInRoutes('or', { start: [202, startBody({ verificationUrl: 'javascript:alert(1)' })] }) },
  );
  try {
    buttons('Sign in')[0].click();
    await until(() => providerSection().textContent.includes('javascript:alert(1)'), 'the URL did not render');
    const line = [...providerSection().querySelectorAll('p')].find((p) => p.textContent.includes('enter the code'));
    assert.ok(line, 'the code line did not render');
    assert.equal(line.querySelector('a'), null, 'a non-http URL must not become a link');
    assert.ok(line.textContent.includes('javascript:alert(1)'), 'the URL text is missing');
  } finally {
    render(null, host);
    host.remove();
  }
});

// X7 — a pending poll schedules the next one intervalSeconds later; the
// poll is never made earlier.
test('X7 polls wait for intervalSeconds between calls', async () => {
  const host = await openProvider(
    prov({ kind: 'none', state: 'unset' }, { signInSupported: true }),
    { pre: signInRoutes('or', { start: [202, startBody({ intervalSeconds: 1 })], poll: { status: 'pending' } }) },
  );
  try {
    buttons('Sign in')[0].click();
    await until(() => providerSection().textContent.includes('Keep this page open'), 'sign-in did not start');
    await sleep(600);
    assert.equal(pollCalls().length, 0, 'a poll fired before intervalSeconds');
    await until(() => pollCalls().length === 1, 'the first poll did not run', 2500);
    await sleep(600);
    assert.equal(pollCalls().length, 1, 'the second poll fired before intervalSeconds');
    await until(() => pollCalls().length === 2, 'the second poll did not run', 2500);
  } finally {
    render(null, host);
    host.remove();
  }
});

// X8 — a signed_in poll reloads the provider list through loadProviders()
// and hides the pending block; the badge carries the result.
test('X8 signed_in reloads providers and hides the pending block', async () => {
  const pending = prov({ kind: 'none', state: 'unset' }, { signInSupported: true });
  const signed = prov({
    kind: 'oauth', state: 'signed_in',
    account: { email: 'owner@example.com', name: '' },
  }, { signInSupported: true });
  let done = false;
  const host = await openProvider(pending, {
    pre: signInRoutes('or', {
      start: [202, startBody({ intervalSeconds: 1 })],
      poll: () => {
        done = true;
        return { status: 'signed_in', provider: signed };
      },
    }),
    routes: { 'GET /api/providers': () => ({ data: [done ? signed : pending] }) },
  });
  try {
    buttons('Sign in')[0].click();
    await until(() => providerSection().textContent.includes('Keep this page open'), 'sign-in did not start');
    const before = calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/providers?')).length;
    await until(() => doc.body.textContent.includes('Signed in as owner@example.com'), 'the signed-in state did not render', 3000);
    const after = calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/providers?')).length;
    assert.ok(after > before, 'loadProviders did not reload the list');
    assert.equal(providerSection().textContent.includes('Keep this page open'), false, 'the pending block stayed');
    // The session settled — no further polls.
    const settled = pollCalls().length;
    await sleep(1300);
    assert.equal(pollCalls().length, settled, 'polling continued after signed_in');
  } finally {
    render(null, host);
    host.remove();
  }
});

// X9 — an expired poll shows the exact notice and stops polling.
test('X9 expired shows the expiry notice and stops', async () => {
  const host = await openProvider(
    prov({ kind: 'none', state: 'unset' }, { signInSupported: true }),
    { pre: signInRoutes('or', { start: [202, startBody({ intervalSeconds: 1 })], poll: { status: 'expired' } }) },
  );
  try {
    buttons('Sign in')[0].click();
    await until(() => providerSection().textContent.includes('The code expired. Start sign-in again.'), 'the expiry notice did not render', 3000);
    assert.equal(providerSection().textContent.includes('Keep this page open'), false, 'the pending block stayed');
    const settled = pollCalls().length;
    await sleep(1300);
    assert.equal(pollCalls().length, settled, 'polling continued after expired');
  } finally {
    render(null, host);
    host.remove();
  }
});

// X10 — a failed poll shows the server's failure string verbatim and stops.
test('X10 failed shows the server failure and stops', async () => {
  const host = await openProvider(
    prov({ kind: 'none', state: 'unset' }, { signInSupported: true }),
    { pre: signInRoutes('or', { start: [202, startBody({ intervalSeconds: 1 })], poll: { status: 'failed', failure: 'sign-in was refused' } }) },
  );
  try {
    buttons('Sign in')[0].click();
    await until(() => providerSection().textContent.includes('sign-in was refused'), 'the failure did not render', 3000);
    assert.equal(providerSection().textContent.includes('Keep this page open'), false, 'the pending block stayed');
    const alert = providerSection().querySelector('[role="alert"]');
    assert.ok(alert, 'the failure is not in the error style');
    assert.ok(alert.textContent.includes('sign-in was refused'), `failure text missing: ${alert.textContent}`);
    const settled = pollCalls().length;
    await sleep(1300);
    assert.equal(pollCalls().length, settled, 'polling continued after failed');
  } finally {
    render(null, host);
    host.remove();
  }
});

// X11 — while a sign-in is pending the button is disabled and a second
// click makes no request.
test('X11 the button is disabled while pending and cannot restart', async () => {
  const host = await openProvider(
    prov({ kind: 'none', state: 'unset' }, { signInSupported: true }),
    { pre: signInRoutes('or', { start: [202, startBody({ intervalSeconds: 30 })], poll: { status: 'pending' } }) },
  );
  try {
    const btn = buttons('Sign in')[0];
    btn.click();
    await until(() => startCalls().length === 1, 'the start POST was not sent');
    await until(() => providerSection().textContent.includes('Keep this page open'), 'the pending block did not render');
    const again = buttons('Sign in')[0];
    assert.ok(isDisabled(again), 'the Sign in button is not disabled while pending');
    again.click();
    await sleep(100);
    assert.equal(startCalls().length, 1, 'a second click started another session');
    assert.equal(pollCalls().length, 0, 'the pending session polled early');
  } finally {
    render(null, host);
    host.remove();
  }
});

// X12 — unmounting (what a dialog close does) stops the poll loop: no poll
// is made after the component is gone.
test('X12 unmount stops polling', async () => {
  const host = await openProvider(
    prov({ kind: 'none', state: 'unset' }, { signInSupported: true }),
    { pre: signInRoutes('or', { start: [202, startBody({ intervalSeconds: 1 })], poll: { status: 'pending' } }) },
  );
  try {
    buttons('Sign in')[0].click();
    await until(() => providerSection().textContent.includes('Keep this page open'), 'sign-in did not start');
    render(null, host);
    host.remove();
    await sleep(1600);
    assert.equal(pollCalls().length, 0, 'a poll fired after unmount');
  } finally {
    render(null, host);
    host.remove();
  }
});

// X13 — a server string containing markup renders as text; no element is
// created from it.
test('X13 markup in the user code renders as text', async () => {
  const evil = '<img src=x onerror=alert(1)>';
  const host = await openProvider(
    prov({ kind: 'none', state: 'unset' }, { signInSupported: true }),
    { pre: signInRoutes('or', { start: [202, startBody({ userCode: evil, intervalSeconds: 30 })] }) },
  );
  try {
    buttons('Sign in')[0].click();
    await until(() => providerSection().textContent.includes(evil), 'the code did not render as text');
    const line = [...providerSection().querySelectorAll('p')].find((p) => p.textContent.includes('enter the code'));
    assert.ok(line, 'the code line did not render');
    assert.equal(line.querySelector('img'), null, 'the user code created an element');
    assert.ok(line.textContent.includes(evil), 'the literal code text is missing');
  } finally {
    render(null, host);
    host.remove();
  }
});
