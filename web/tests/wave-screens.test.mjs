// Wave screens (#431): the login form's LogoWave follows its state
// (chosen while idle, asking while the password is in flight, failed after
// a refusal); the missing-page view waves with its heading and way back;
// About waves chosen, shows the version and every link, and its
// Diagnostics Copy puts the telemetry system line on the clipboard —
// reporting failure, never success, when the copy or the read fails.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, dismissToast } = await import('../lib/store.js');
const { LoginView } = await import('../components/login.js');
const { MissingView } = await import('../components/chat.js');
const { SettingsView } = await import('../components/settings.js');
const { resetModelPresets } = await import('../lib/modelpresets.js');

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

let host = null;
afterEach(() => {
  if (host) { unmount(host); host = null; }
  try { delete globalThis.navigator.clipboard; } catch { /* no clipboard to clean */ }
});

beforeEach(() => {
  doc.body.textContent = '';
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

const waveState = () => host.querySelector('.setup-wave')?.getAttribute('data-state');
const typePassword = async (value) => {
  const input = host.querySelector('input');
  input.value = value;
  input.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(20);
};
const submitLogin = () => {
  host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true, cancelable: true }));
};

// ---------- login ----------

test('the login wave is chosen while idle and failed after a refused password', async () => {
  mockApi({ 'POST /api/auth/login': [401, { code: 'bad_login', detail: 'wrong password' }] });
  host = mount(html`<${LoginView} onLoggedIn=${() => {}} />`);
  await sleep(20);
  assert.equal(waveState(), 'chosen', 'the idle login wave is not chosen');

  await typePassword('nope');
  submitLogin();
  await until(() => waveState() === 'failed', 'the wave did not turn failed');
  assert.ok(host.textContent.includes('Could not log in'), 'the refusal lost its error block');
});

test('the login wave is asking while the password is in flight, then logs in', async () => {
  let release;
  const logged = [];
  mockApi({
    'POST /api/auth/login': () => new Promise((resolve) => {
      release = () => resolve({ csrfToken: 'tok-1' });
    }),
  });
  host = mount(html`<${LoginView} onLoggedIn=${(t) => logged.push(t)} />`);
  await sleep(20);
  await typePassword('right');
  submitLogin();
  await until(() => waveState() === 'asking', 'the wave did not turn asking');
  release();
  await until(() => logged.length === 1, 'the login never completed');
  assert.equal(logged[0], 'tok-1');
});

// ---------- missing page ----------

test('the missing-page view waves, names the heading, and offers the way back', async () => {
  host = mount(html`<${MissingView} path="/nowhere" />`);
  await sleep(20);
  assert.ok(host.querySelector('.setup-wave'), 'the missing view lost its wave');
  assert.ok(host.querySelector('svg.water'), 'the wave water is missing');
  assert.equal(host.querySelector('h1')?.textContent, 'Page not found');
  assert.ok(host.textContent.includes('Nothing lives at this address.'));
  assert.ok(host.textContent.includes('/nowhere'), 'the missing path is not shown');
  const back = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Go to threads'));
  assert.ok(back, 'the way back is missing');
  back.click();
  await until(() => location.hash === '#/', 'Go to threads did not navigate home');
});

// ---------- about ----------

const mountAbout = async (routes = {}) => {
  resetModelPresets();
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.projects = { items: [], status: 'ready', error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.update = { current: '9.9.9', enabled: true };
  state.desktopUpdate = null;
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/providers': { data: [] },
    'GET /api/model-presets': { data: [] },
    'GET /api/telemetry/system': { os: 'linux', arch: 'amd64', goVersion: 'go1.24.0' },
    ...routes,
  });
  calls.length = 0;
  state.route = { view: 'settings', section: 'about', arg: '' };
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => doc.body.textContent.includes('Diagnostics'), 'the About page did not render');
  return host;
};

test('About waves chosen, shows the version, and links out with noopener', async () => {
  await mountAbout();
  assert.equal(waveState(), 'chosen', 'the About wave is not chosen');
  assert.ok(host.textContent.includes('9.9.9'), 'the version is missing');
  const links = [...host.querySelectorAll('a[target="_blank"]')];
  assert.equal(links.length, 4, 'the link row did not render four links');
  const hrefs = links.map((a) => a.getAttribute('href'));
  assert.deepEqual(hrefs, [
    'https://jahrulnr.github.io/NusaShell/',
    'https://github.com/jahrulnr/NusaShell',
    'https://github.com/jahrulnr/NusaShell/blob/master/CHANGELOG.md',
    'https://github.com/jahrulnr/NusaShell/blob/master/LICENSE',
  ]);
  for (const a of links) {
    assert.ok((a.getAttribute('rel') || '').includes('noopener'), `${a.getAttribute('href')} lost noopener`);
    assert.ok(a.textContent.trim().length > 0, 'a link has no label');
  }
});

test('Diagnostics Copy puts the telemetry line on the clipboard and says Copied', async () => {
  const writes = [];
  navigator.clipboard = { writeText: async (t) => { writes.push(t); } };
  await mountAbout();
  const copy = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Copy');
  assert.ok(copy, 'the Diagnostics Copy button is missing');
  copy.click();
  await until(() => writes.length === 1, 'the diagnostics never reached the clipboard');
  assert.equal(writes[0], 'NusaShell 9.9.9 · linux/amd64 · go1.24.0');
  await until(() => state.toasts[0]?.message === 'Copied.', 'the copy did not confirm');
  assert.equal(state.toasts[0].kind, 'info');
});

test('Diagnostics Copy reports failure when the clipboard refuses, is absent, or the read fails', async () => {
  const writes = [];
  navigator.clipboard = { writeText: async (t) => { writes.push(t); } };
  await mountAbout();
  const copy = () => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Copy');
  const clearToasts = () => { while (state.toasts[0]) dismissToast(state.toasts[0].id); };
  const lastToast = async () => {
    await until(() => state.toasts.length > 0, 'no toast after the failed copy');
    return state.toasts[0];
  };

  // The clipboard write rejects.
  navigator.clipboard = { writeText: async () => { throw new Error('denied'); } };
  copy().click();
  let toast = await lastToast();
  assert.equal(toast.kind, 'error', 'a refused clipboard write toasted success');
  assert.ok(toast.message.includes('denied'), `the refusal lost its reason: ${toast.message}`);
  clearToasts();

  // The page has no clipboard at all.
  delete navigator.clipboard;
  copy().click();
  toast = await lastToast();
  assert.equal(toast.kind, 'error', 'a missing clipboard toasted success');
  assert.ok(toast.message.includes('does not let a page'), `the missing clipboard lost its reason: ${toast.message}`);
  clearToasts();

  // The telemetry read itself fails.
  navigator.clipboard = { writeText: async (t) => { writes.push(t); } };
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/providers': { data: [] },
    'GET /api/model-presets': { data: [] },
    'GET /api/telemetry/system': [500, { code: 'telemetry_down', detail: 'telemetry is down' }],
  });
  const before = writes.length;
  copy().click();
  toast = await lastToast();
  assert.equal(toast.kind, 'error', 'a failed read toasted success');
  assert.ok(toast.message.includes('telemetry is down'), `the failed read lost its reason: ${toast.message}`);
  assert.equal(writes.length, before, 'a failed read still wrote the clipboard');
});
