// Settings → Providers: the credential object the server sends is the only
// state the page renders — kind, state, source, and the oauth account — and
// an oauth provider offers Sign out, which clears it server-side. The page
// never derives a state from the key field, a reason, or timing.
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

// openProvider mounts the settings page on the provider's dialog and
// switches to its Provider section — where the credential block lives.
// Extra routes merge over the defaults; `getProviders` may be a function
// so a test can answer differently after a write.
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

const providerSection = () => doc.querySelector('[data-section="provider"]');
const passwordInputs = () => [...providerSection().querySelectorAll('input[type="password"]')];

// W1 — kind none → "No credential", and no Sign out button.
test('W1 none credential shows "No credential" and no Sign out', async () => {
  const host = await openProvider(prov({ kind: 'none', state: 'unset' }));
  try {
    await until(() => doc.body.textContent.includes('No credential'), 'the credential state did not render');
    assert.equal(hasButton('Sign out'), false, 'Sign out must not render without an oauth credential');
    assert.equal(passwordInputs().length, 1, 'the api-key field stays for a provider with no credential');
  } finally {
    render(null, host);
    host.remove();
  }
});

// W2 — api_key vaulted → "API key saved".
test('W2 vaulted api key shows "API key saved"', async () => {
  const host = await openProvider(prov({ kind: 'api_key', state: 'api_key_set', source: 'vaulted' }));
  try {
    await until(() => doc.body.textContent.includes('API key saved'), 'the vaulted state did not render');
    assert.equal(hasButton('Sign out'), false);
    assert.equal(passwordInputs().length, 1);
  } finally {
    render(null, host);
    host.remove();
  }
});

// W3 — api_key env → "API key from environment".
test('W3 env api key shows "API key from environment"', async () => {
  const host = await openProvider(prov({ kind: 'api_key', state: 'api_key_set', source: 'env' }));
  try {
    await until(() => doc.body.textContent.includes('API key from environment'), 'the env state did not render');
    assert.equal(hasButton('Sign out'), false);
  } finally {
    render(null, host);
    host.remove();
  }
});

// W4 — broken → "The stored key can't be read".
test('W4 broken credential shows "The stored key can\'t be read"', async () => {
  const host = await openProvider(prov({ kind: 'api_key', state: 'broken', source: 'vaulted' }));
  try {
    await until(() => doc.body.textContent.includes("The stored key can't be read"), 'the broken state did not render');
    assert.equal(hasButton('Sign out'), false, 'a broken api key is cleared through the form, not Sign out');
    assert.equal(passwordInputs().length, 1);
  } finally {
    render(null, host);
    host.remove();
  }
});

// W5 — oauth signed_in with an email → "Signed in as {email}" and Sign out.
test('W5 signed-in oauth shows the account email and Sign out', async () => {
  const host = await openProvider(prov({
    kind: 'oauth', state: 'signed_in',
    account: { email: 'owner@example.com', name: 'Owner' },
  }));
  try {
    await until(() => doc.body.textContent.includes('Signed in as owner@example.com'), 'the signed-in state did not render');
    assert.equal(hasButton('Sign out'), true, 'an oauth provider offers Sign out');
  } finally {
    render(null, host);
    host.remove();
  }
});

// W6 — signed_in, email empty, name set → "Signed in as {name}".
test('W6 signed-in oauth without email shows the account name', async () => {
  const host = await openProvider(prov({
    kind: 'oauth', state: 'signed_in',
    account: { email: '', name: 'Owner Name' },
  }));
  try {
    await until(() => doc.body.textContent.includes('Signed in as Owner Name'), 'the name fallback did not render');
    assert.equal(hasButton('Sign out'), true);
  } finally {
    render(null, host);
    host.remove();
  }
});

// W7 — needs_sign_in → "Sign in again to use this provider" and Sign out.
test('W7 needs-sign-in oauth shows the sign-in prompt and Sign out', async () => {
  const host = await openProvider(prov({
    kind: 'oauth', state: 'needs_sign_in',
    account: { email: 'owner@example.com', name: '' },
  }));
  try {
    await until(() => doc.body.textContent.includes('Sign in again to use this provider'), 'the needs-sign-in state did not render');
    assert.equal(hasButton('Sign out'), true);
  } finally {
    render(null, host);
    host.remove();
  }
});

// W8 — a server email that contains markup renders as text, never as an
// element.
test('W8 account email with markup renders as text', async () => {
  const host = await openProvider(prov({
    kind: 'oauth', state: 'signed_in',
    account: { email: '<b>x</b>@example.com', name: '' },
  }));
  try {
    await until(() => doc.body.textContent.includes('Signed in as <b>x</b>@example.com'), 'the email did not render as text');
    assert.equal(providerSection().querySelector('b'), null, 'the email must not create an element');
  } finally {
    render(null, host);
    host.remove();
  }
});

// W9 — Sign out sends DELETE to the credential route and the provider is
// replaced by what the server reports afterwards — never patched by hand.
test('W9 Sign out deletes the credential and replaces the provider', async () => {
  const oauth = prov({
    kind: 'oauth', state: 'signed_in',
    account: { email: 'owner@example.com', name: '' },
  });
  const cleared = prov({ kind: 'none', state: 'unset' });
  let signedOut = false;
  const host = await openProvider(oauth, {
    'DELETE /api/providers/or/credential': () => {
      signedOut = true;
      return cleared;
    },
    'GET /api/providers': () => ({ data: [signedOut ? cleared : oauth] }),
  });
  try {
    await until(() => hasButton('Sign out'), 'Sign out did not render');
    buttons('Sign out')[0].click();
    await until(() => calls.some((c) => c.method === 'DELETE'), 'no DELETE was sent');
    const del = calls.find((c) => c.method === 'DELETE');
    assert.equal(del.url, '/api/providers/or/credential', `wrong sign-out url: ${del.url}`);
    await until(() => state.providers.items[0]?.credential?.kind === 'none', 'the provider was not replaced by the server state');
    await until(() => doc.body.textContent.includes('No credential'), 'the cleared state did not render');
    assert.equal(hasButton('Sign out'), false, 'Sign out must leave once the credential is none');
  } finally {
    render(null, host);
    host.remove();
  }
});

// W10 — the api-key input is absent for kind oauth.
test('W10 the key input is hidden for an oauth provider', async () => {
  const host = await openProvider(prov({
    kind: 'oauth', state: 'signed_in',
    account: { email: 'owner@example.com', name: '' },
  }));
  try {
    await until(() => providerSection().textContent.includes('Credential'), 'the credential block did not render');
    assert.equal(passwordInputs().length, 0, 'an oauth provider must not show the api-key field');
    assert.equal(providerSection().textContent.includes('Remove the stored key'), false, 'the clear-key checkbox must not render for oauth');
  } finally {
    render(null, host);
    host.remove();
  }
});

// W11 — cloud_identity adc → the exact ADC label, Sign out, no key field,
// no sign-in button.
test('W11 cloud identity adc shows the ADC label and Sign out', async () => {
  const host = await openProvider(prov({
    kind: 'cloud_identity', state: 'signed_in', source: 'adc',
  }));
  try {
    await until(() => doc.body.textContent.includes('Cloud identity: Google Application Default Credentials'), 'the adc label did not render');
    assert.equal(hasButton('Sign out'), true, 'a cloud provider offers Sign out');
    assert.equal(passwordInputs().length, 0, 'a cloud provider must not show the api-key field');
    assert.equal(hasButton('Sign in'), false, 'a cloud provider offers no sign-in button');
    assert.equal(hasButton('Sign in again'), false);
  } finally {
    render(null, host);
    host.remove();
  }
});

// W12 — cloud_identity service_account → the vault label.
test('W12 cloud identity service account shows the vault label', async () => {
  const host = await openProvider(prov({
    kind: 'cloud_identity', state: 'signed_in', source: 'service_account',
  }));
  try {
    await until(() => doc.body.textContent.includes('Cloud identity: service account from vault'), 'the service-account label did not render');
    assert.equal(hasButton('Sign out'), true);
    assert.equal(passwordInputs().length, 0);
  } finally {
    render(null, host);
    host.remove();
  }
});

// W13 — Sign out clears a cloud identity through the same credential
// route, and the provider is replaced by the server's answer.
test('W13 Sign out clears a cloud identity', async () => {
  const cloud = prov({ kind: 'cloud_identity', state: 'signed_in', source: 'adc' });
  const cleared = prov({ kind: 'none', state: 'unset' });
  let signedOut = false;
  const host = await openProvider(cloud, {
    'DELETE /api/providers/or/credential': () => {
      signedOut = true;
      return cleared;
    },
    'GET /api/providers': () => ({ data: [signedOut ? cleared : cloud] }),
  });
  try {
    await until(() => hasButton('Sign out'), 'Sign out did not render');
    buttons('Sign out')[0].click();
    await until(() => calls.some((c) => c.method === 'DELETE'), 'no DELETE was sent');
    assert.equal(calls.find((c) => c.method === 'DELETE').url, '/api/providers/or/credential');
    await until(() => doc.body.textContent.includes('No credential'), 'the cleared state did not render');
  } finally {
    render(null, host);
    host.remove();
  }
});
