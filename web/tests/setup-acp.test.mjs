// The install-an-agent step's catalog cards: Install posts once and the
// card follows the server's install standing, an install this list started
// connects by itself once it answers a command, the shared probe → save →
// sign-in flow gates every save, the catalog poll runs only while an
// install is in flight and the page is visible, and the manual form keeps
// its probe-before-save contract. Settings → ACP agents reuses the same
// cards through AgentInstallList.
import { mockApi, sleep, calls } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
// settings/agents pulls the markdown sanitizer through chat.js; patch
// before the component modules load.
const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { AcpStep, SetupWizard } = await import('../components/setup.js');
const { needsSetup } = await import('../lib/setup.js');
const { Agents } = await import('../components/agents.js');
const { AgentInstallList, useAgentConnect } = await import('../components/agentinstall.js');
const { state } = await import('../lib/store.js');

const until = async (ok, message, ms = 2000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const text = (root) => root.textContent;
const buttons = (root, label) => [...root.querySelectorAll('button')].filter((b) => b.textContent.trim() === label);
// A catalog card is the rounded panel holding the entry's label.
const cardOf = (root, label) => [...root.querySelectorAll('div.rounded-xl')].find((d) => text(d).includes(label)) || null;

const inst = (over = {}) => ({ state: 'idle', progress: null, elapsedSeconds: 0, message: '', output: '', ...over });
const OC_CMD = 'curl -fsSL https://opencode.ai/install | bash';
const PS_CMD = "irm 'https://cli.kiro.dev/install.ps1' | iex";
const entry = (over = {}) => ({
  id: 'opencode', label: 'OpenCode', installCommand: OC_CMD, command: '',
  install: inst(), login: 'opencode auth login', acpArgs: ['acp'],
  freeLabel: 'Open source', quotaNote: 'Free models included.', termsNote: 'MIT license.',
  docsUrl: 'https://opencode.ai/docs', verifiedAt: '2026-12-29', ...over,
});
// agy publishes no installCommand in this fixture: its card is the
// docs-link shape every catalog may produce.
const AGY = entry({ id: 'agy', label: 'Antigravity CLI', installCommand: '', command: '', login: 'agy acp --login', docsUrl: 'https://antigravity.google/docs' });
const OC = entry();
const KIRO = entry({ id: 'kiro', label: 'Kiro CLI', installCommand: PS_CMD, login: 'kiro-cli', acpArgs: ['acp', '--agent-engine=v3'], docsUrl: 'https://kiro.dev/docs' });
const cat = (data, hostPlatform = 'linux') => ({ hostPlatform, data });
const CATALOG = cat([AGY, OC, KIRO]);

const PROBE_OK = { ok: true, authNeeded: false, authMethods: [], models: ['m'], error: '' };

const baseRoutes = (catalog, extra = {}) => ({
  'GET /api/agents/catalog': catalog,
  'GET /api/agents': { data: [] },
  'GET /api/usage': { readings: [] },
  'PUT /api/agents/': (call) => ({ id: decodeURIComponent(call.url.split('/').pop()), name: 'Agent' }),
  ...extra,
});

const mount = () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const saved = [];
  render(html`<${AcpStep} onBack=${() => {}} onSaved=${(a) => saved.push(a)} />`, host);
  return { host, saved };
};
const mountAgents = () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Agents} arg=${''} />`, host);
  return host;
};

const installs = () => calls.filter((c) => c.method === 'POST' && c.url.includes('/install'));
const cancels = () => calls.filter((c) => c.method === 'DELETE' && c.url.includes('/install'));
const puts = () => calls.filter((c) => c.method === 'PUT' && c.url.startsWith('/api/agents/'));
const probes = () => calls.filter((c) => c.method === 'POST' && c.url === '/api/agents/probe');
const catalogGets = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/agents/catalog');
const detects = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/agents/detect');

beforeEach(() => {
  doc.body.innerHTML = '';
  doc.hidden = false;
  state.agents = { items: [], status: 'ready', error: null };
  state.providers = { items: [], status: 'ready', error: null };
});

test('Install posts once and the card shows the server\'s percent and time', async () => {
  let started = false;
  mockApi(baseRoutes(() => cat([AGY,
    started ? entry({ install: inst({ state: 'installing', progress: 42, elapsedSeconds: 65 }) }) : OC,
    KIRO]), {
    'POST /api/agents/catalog/opencode/install': () => {
      started = true;
      return inst({ state: 'installing', progress: 42, elapsedSeconds: 65 });
    },
  }));
  const { host } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  assert.equal(detects().length, 0, 'the install step still calls detect');
  buttons(cardOf(host, 'OpenCode'), 'Install')[0].click();
  await until(() => installs().length === 1, 'the install POST never fired');
  await until(() => text(cardOf(host, 'OpenCode')).includes('Installing'), 'the installing state never showed');
  const card = cardOf(host, 'OpenCode');
  assert.ok(text(card).includes('Installing… 42%'), `percent missing: ${text(card)}`);
  assert.ok(text(card).includes('1:05'), `elapsed missing: ${text(card)}`);
  assert.ok(text(card).includes('You can leave this page. It keeps going.'));
  assert.equal(buttons(card, 'Cancel').length, 1, 'Cancel missing while installing');
  await sleep(60);
  assert.equal(installs().length, 1, 'the install posted twice');
  render(null, host);
});

test('an install this list started connects by itself once the catalog answers a command', async () => {
  let done = false;
  mockApi(baseRoutes(() => cat([AGY,
    done ? entry({ command: '/usr/local/bin/opencode' }) : OC,
    KIRO]), {
    'POST /api/agents/catalog/opencode/install': () => {
      done = true;
      return inst({ state: 'installing', progress: 100, elapsedSeconds: 3 });
    },
    'POST /api/agents/probe': PROBE_OK,
  }));
  const { host, saved } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Install')[0].click();
  await until(() => installs().length === 1, 'the install POST never fired');
  // The next catalog read — here a visibility re-read, in life the 2 s
  // poll — finds the command and the idle install, and the card connects
  // without a second click.
  doc.dispatchEvent(new Ev('visibilitychange'));
  await until(() => saved.length === 1, 'the auto-connect never finished', 4000);
  assert.equal(probes().length, 1, `probes = ${JSON.stringify(probes().map((c) => c.body))}`);
  assert.deepEqual(probes()[0].body, { command: '/usr/local/bin/opencode', args: ['acp'] });
  assert.equal(puts().length, 1, `saves = ${puts().length}`);
  await sleep(60);
  assert.equal(saved.length, 1, 'onSaved fired twice');
  assert.equal(probes().length, 1, 'the auto-connect probed twice');
  render(null, host);
});

test('an entry that already had a command on the first read is not auto-connected', async () => {
  mockApi(baseRoutes(cat([AGY, entry({ command: '/usr/local/bin/opencode' }), KIRO]), {
    'POST /api/agents/probe': PROBE_OK,
  }));
  const { host, saved } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  const card = cardOf(host, 'OpenCode');
  assert.equal(buttons(card, 'Use').length, 1, 'Use missing on an installed entry');
  await sleep(80);
  assert.equal(probes().length, 0, 'a pre-existing command auto-connected');
  assert.equal(puts().length, 0);
  assert.equal(saved.length, 0);
  render(null, host);
});

test('a failed install shows its message and output, and Try again posts again', async () => {
  const failed = entry({
    install: inst({ state: 'failed', message: 'The installer failed.', output: 'boom line 1\nboom line 2' }),
  });
  mockApi(baseRoutes(cat([AGY, failed, KIRO]), {
    'POST /api/agents/catalog/opencode/install': inst({ state: 'installing', progress: null, elapsedSeconds: 0 }),
  }));
  const { host } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  const card = cardOf(host, 'OpenCode');
  assert.ok(text(card).includes('Could not install OpenCode.'));
  assert.ok(text(card).includes('The installer failed.'));
  const said = buttons(card, 'What the installer said');
  assert.equal(said.length, 1, 'the output disclosure is missing');
  said[0].click();
  await until(() => text(cardOf(host, 'OpenCode')).includes('boom line 1'), 'the installer output never opened');
  assert.equal(installs().length, 0, 'rendering a failure posted an install');
  buttons(cardOf(host, 'OpenCode'), 'Try again')[0].click();
  await until(() => installs().length === 1, 'Try again never posted');
  render(null, host);
});

test('Cancel sends DELETE and the card returns to Install without an error', async () => {
  const running = entry({ install: inst({ state: 'installing', progress: 10, elapsedSeconds: 5 }) });
  mockApi(baseRoutes(cat([AGY, running, KIRO]), {
    'DELETE /api/agents/catalog/opencode/install': inst(),
  }));
  const { host } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Cancel')[0].click();
  await until(() => cancels().length === 1, 'the cancel DELETE never fired');
  await until(() => buttons(cardOf(host, 'OpenCode'), 'Install').length === 1, 'Install never came back');
  assert.equal(buttons(cardOf(host, 'OpenCode'), 'Cancel').length, 0);
  assert.ok(!text(host).includes('Could not install'), 'cancel surfaced an error');
  render(null, host);
});

test('the catalog poll runs only while an install is in flight and the page is visible', async () => {
  mockApi(baseRoutes(cat([AGY, entry({ install: inst({ state: 'installing', progress: 10, elapsedSeconds: 5 }) }), KIRO])));
  const { host } = mount();
  await until(() => catalogGets().length === 1, 'the first catalog read never happened');
  await until(() => catalogGets().length >= 3, 'the install poll never ticked', 8000);
  doc.hidden = true;
  doc.dispatchEvent(new Ev('visibilitychange'));
  await sleep(30);
  const frozen = catalogGets().length;
  await sleep(2500);
  assert.equal(catalogGets().length, frozen, 'the poll kept running while the page was hidden');
  render(null, host);
  await sleep(2500);
  assert.equal(catalogGets().length, frozen, 'a poll timer outlived the unmounted list');
});

test('authNeeded with a terminal method saves once, offers Sign in, and finishes on a clean re-probe', async () => {
  const method = { id: 'login', name: 'Terminal login', type: 'terminal', command: ['opencode', 'auth', 'login'], env: {} };
  let n = 0;
  mockApi(baseRoutes(cat([AGY, entry({ command: '/usr/local/bin/opencode' }), KIRO]), {
    'POST /api/agents/probe': () => (++n === 1
      ? { ok: false, authNeeded: true, authMethods: [method], models: [], error: '' }
      : PROBE_OK),
  }));
  const { host, saved } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Use')[0].click();
  // The terminal sign-in needs a stored agent, so the save lands before
  // the offer — but onSaved waits for the clean answer after sign-in.
  await until(() => puts().length === 1, 'the pre-sign-in save never happened');
  assert.equal(saved.length, 0, 'onSaved fired before sign-in');
  await until(() => text(host).includes('OpenCode is installed. Sign in to use it.'), 'the sign-in offer never showed');
  assert.equal(text(host).includes('Program'), false, 'the sign-in panel opened by itself');
  buttons(cardOf(host, 'OpenCode'), 'Sign in')[0].click();
  await until(() => text(host).includes('Program'), 'the sign-in panel never opened');
  buttons(doc, 'Open terminal')[0].click();
  await until(() => doc.body.textContent.includes('Running:'), 'the sign-in terminal never showed');
  buttons(doc, 'Close')[0].click();
  await until(() => saved.length === 1, 'the post-sign-in probe never finished', 4000);
  assert.equal(puts().length, 1, 'the agent was saved twice');
  assert.deepEqual(probes().map((c) => c.body), [
    { command: '/usr/local/bin/opencode', args: ['acp'] },
    { id: 'opencode' },
  ]);
  render(null, host);
});

test('authNeeded with no usable method never saves and shows the login command', async () => {
  mockApi(baseRoutes(cat([AGY, entry({ command: '/usr/local/bin/opencode' }), KIRO]), {
    // A terminal method without a command cannot run, so nothing is
    // offered — the card falls back to the login command.
    'POST /api/agents/probe': { ok: false, authNeeded: true, authMethods: [{ id: 't', name: 'Terminal', type: 'terminal' }], models: [], error: '' },
  }));
  const { host } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Use')[0].click();
  await until(() => text(host).includes('opencode auth login'), 'the login command never showed');
  assert.equal(puts().length, 0, 'an auth-needed probe without a usable method saved anyway');
  const card = cardOf(host, 'OpenCode');
  assert.equal(buttons(card, 'Sign in').length, 0, 'Sign in offered with no usable method');
  assert.equal(buttons(card, 'Check again').length, 1, 'Check again missing');
  render(null, host);
});

// A non-terminal method signs in through authenticate: the flow saves
// first, offers every method the server listed in its own order, polls
// status for the parked URL prompt, and finishes on the clean re-probe.
test('authNeeded with non-terminal methods offers each, runs the device sign-in, and finishes', async () => {
  const DEVICE = { id: 'chat-gpt-device-code', name: 'Device code', type: 'oauth' };
  const BROWSER = { id: 'chat-gpt', name: 'ChatGPT', type: 'oauth', localBrowser: true };
  let finishAuth;
  mockApi({
    'GET /api/agents/catalog': cat([AGY, entry({ command: '/usr/local/bin/opencode' }), KIRO]),
    'GET /api/agents/opencode/status': { signInPrompt: { url: 'https://example.test/device', message: 'Enter code FAKE-1234' } },
    'GET /api/agents': { data: [] },
    'GET /api/usage': { readings: [] },
    'POST /api/agents/probe': (call) => (call.body?.id
      ? PROBE_OK
      : { ok: false, authNeeded: true, authMethods: [DEVICE, BROWSER], models: [], error: '' }),
    'PUT /api/agents/opencode': { id: 'opencode', name: 'OpenCode' },
    'POST /api/agents/opencode/authenticate': () => new Promise((res) => { finishAuth = res; }),
  });
  const { host, saved } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Use')[0].click();
  await until(() => text(host).includes('OpenCode is installed. Sign in to use it.'), 'the sign-in offer never showed');
  assert.equal(puts().length, 1, 'the pre-sign-in save never happened');
  const card = cardOf(host, 'OpenCode');
  // Server order kept: device code first and primary, ChatGPT second.
  const device = buttons(card, 'Device code')[0];
  const browser = buttons(card, 'ChatGPT')[0];
  assert.ok(device && browser, `method buttons missing: ${text(card)}`);
  assert.ok(device.className.includes('bg-primary'), 'the first method is not primary');
  assert.ok(!browser.className.includes('bg-primary'), 'a later method took primary');
  assert.ok(text(card).includes('Opens a browser on the computer that runs NusaShell.'), 'the localBrowser hint is missing');
  assert.ok(text(card).includes('Or sign in from a terminal:'), 'the terminal alternative is missing');
  assert.ok(text(card).includes('opencode auth login'), 'the login command is missing');
  device.click();
  await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/agents/opencode/authenticate'), 'authenticate never fired', 4000);
  const auth = calls.find((c) => c.url === '/api/agents/opencode/authenticate');
  assert.deepEqual(auth.body, { methodId: 'chat-gpt-device-code' });
  await until(() => text(cardOf(host, 'OpenCode')).includes('Enter code FAKE-1234'), 'the sign-in prompt never showed', 6000);
  assert.ok(text(cardOf(host, 'OpenCode')).includes('Waiting for you to finish signing in'), 'the waiting line is missing');
  const link = [...cardOf(host, 'OpenCode').querySelectorAll('a')].find((a) => text(a).includes('Open the sign-in page'));
  assert.ok(link, 'the sign-in page link is missing');
  assert.equal(link.getAttribute('href'), 'https://example.test/device');
  finishAuth();
  await until(() => saved.length === 1, 'the post-sign-in probe never finished', 4000);
  assert.deepEqual(probes().map((c) => c.body), [
    { command: '/usr/local/bin/opencode', args: ['acp'] },
    { id: 'opencode' },
  ]);
  render(null, host);
});

// onSaved can unmount the surface in the same commit the flow finishes —
// the unmount sweep must not read the just-finished flow as abandoned and
// delete the agent it created and signed in.
test('a finished sign-in is not deleted when the surface unmounts', async () => {
  const METHOD = { id: 'chat-gpt-device-code', name: 'Device code', type: 'oauth' };
  let finishAuth;
  mockApi({
    'GET /api/agents/catalog': cat([AGY, entry({ command: '/usr/local/bin/opencode' }), KIRO]),
    'GET /api/agents': { data: [] },
    'GET /api/usage': { readings: [] },
    'POST /api/agents/probe': (call) => (call.body?.id ? PROBE_OK
      : { ok: false, authNeeded: true, authMethods: [METHOD], models: [], error: '' }),
    'PUT /api/agents/opencode': { id: 'opencode', name: 'OpenCode' },
    'POST /api/agents/opencode/authenticate': () => new Promise((res) => { finishAuth = res; }),
    'DELETE /api/agents/opencode': {},
  });
  // onSaved unmounts the surface in the same commit the flow finishes —
  // the wizard's goHelloAgent does exactly this.
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${AcpStep} onBack=${() => {}} onSaved=${() => render(null, host)} />`, host);
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Use')[0].click();
  await until(() => buttons(cardOf(host, 'OpenCode'), 'Sign in').length === 1, 'the sign-in offer never showed');
  buttons(cardOf(host, 'OpenCode'), 'Sign in')[0].click();
  await until(() => text(host).includes('Waiting for you to finish signing in'), 'the waiting block never showed', 4000);
  finishAuth();
  await sleep(200);
  host.remove();
  await sleep(120);
  assert.equal(calls.some((c) => c.method === 'DELETE' && c.url === '/api/agents/opencode'), false,
    'the finished agent was deleted on unmount');
});

// Cancelling a signing flow aborts authenticate and lands back on the
// method offer with no note and no error.
test('cancelling a sign-in returns to the method offer without a note', async () => {
  const METHOD = { id: 'chat-gpt-device-code', name: 'Device code', type: 'oauth' };
  let rejectAuth;
  mockApi({
    'GET /api/agents/catalog': cat([AGY, entry({ command: '/usr/local/bin/opencode' }), KIRO]),
    'GET /api/agents': { data: [] },
    'GET /api/usage': { readings: [] },
    'POST /api/agents/probe': { ok: false, authNeeded: true, authMethods: [METHOD], models: [], error: '' },
    'PUT /api/agents/opencode': { id: 'opencode', name: 'OpenCode' },
    'POST /api/agents/opencode/authenticate': () => new Promise((_res, rej) => { rejectAuth = rej; }),
  });
  const { host } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Use')[0].click();
  await until(() => buttons(cardOf(host, 'OpenCode'), 'Sign in').length === 1, 'the sign-in offer never showed');
  buttons(cardOf(host, 'OpenCode'), 'Sign in')[0].click();
  await until(() => text(host).includes('Waiting for you to finish signing in'), 'the waiting block never showed', 4000);
  buttons(cardOf(host, 'OpenCode'), 'Cancel')[0].click();
  // The request's abort surfaces as an AbortError; the flow reads it as
  // a cancel, not a failure.
  rejectAuth(Object.assign(new Error('aborted'), { name: 'AbortError' }));
  await until(() => buttons(cardOf(host, 'OpenCode'), 'Sign in').length === 1, 'the method offer never came back', 4000);
  const card = cardOf(host, 'OpenCode');
  assert.ok(!text(card).includes('Sign-in did not finish'), 'a cancelled sign-in showed the failure note');
  assert.ok(!text(card).includes('Waiting for you'), 'the waiting block stayed after cancel');
  render(null, host);
});

// The first-run surfaces delete an agent they created when the owner
// leaves before the flow finished; an agent that already existed stays.
test('leaving mid-sign-in deletes a created agent but keeps a pre-existing one', async () => {
  const method = { id: 'login', name: 'Terminal login', type: 'terminal', command: ['opencode', 'auth'], env: {} };
  const routes = () => ({
    'GET /api/agents/catalog': cat([AGY, entry({ command: '/usr/local/bin/opencode' }), KIRO]),
    'GET /api/agents': { data: state.agents.items },
    'GET /api/usage': { readings: [] },
    'POST /api/agents/probe': { ok: false, authNeeded: true, authMethods: [method], models: [], error: '' },
    'PUT /api/agents/opencode': { id: 'opencode', name: 'OpenCode' },
    'DELETE /api/agents/opencode': {},
  });
  // Created by this flow: the unmount sweep deletes it.
  mockApi(routes());
  let { host } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Use')[0].click();
  await until(() => text(host).includes('OpenCode is installed. Sign in to use it.'), 'the sign-in offer never showed');
  render(null, host);
  host.remove();
  await until(() => calls.some((c) => c.method === 'DELETE' && c.url === '/api/agents/opencode'), 'the created agent was not deleted', 4000);

  // Already stored before the flow: nothing deletes it.
  state.agents = { items: [{ id: 'opencode', name: 'OpenCode', command: '/usr/local/bin/opencode', args: ['acp'], policy: 'ask' }], status: 'ready', error: null };
  calls.length = 0;
  mockApi(routes());
  ({ host } = mount());
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Use')[0].click();
  await until(() => text(host).includes('OpenCode is installed. Sign in to use it.'), 'the sign-in offer never showed');
  render(null, host);
  host.remove();
  await sleep(80);
  assert.equal(calls.some((c) => c.method === 'DELETE'), false, 'a pre-existing agent was deleted');
});

// The delete rule is three-part: only a first-run surface deletes, only
// for an agent its own flow created, and never for an id some flow on the
// page already finished cleanly. Each case below pins one clause.

// Settings wires the same list without discardAbandoned: a probe that
// answers clean is a ready agent, not an abandoned save — unmounting
// while the usage read is still out must not delete it.
test('a clean probe on the Settings surface never deletes the agent it saved', async () => {
  let releaseUsage;
  mockApi({
    'GET /api/agents/catalog': cat([AGY, entry({ command: '/usr/local/bin/opencode' }), KIRO]),
    'GET /api/agents': { data: state.agents.items },
    'GET /api/usage': () => new Promise((res) => { releaseUsage = () => res({ readings: [] }); }),
    'POST /api/agents/probe': PROBE_OK,
    'PUT /api/agents/opencode': { id: 'opencode', name: 'OpenCode' },
    'DELETE /api/agents/opencode': {},
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  // AgentInstallList without discardAbandoned is the Settings → ACP
  // agents wiring (InstallSection passes no flag).
  render(html`<${AgentInstallList} onSaved=${() => {}} />`, host);
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Use')[0].click();
  await until(() => puts().length === 1, 'the save never happened');
  render(null, host);
  host.remove();
  releaseUsage?.();
  await sleep(120);
  assert.equal(calls.some((c) => c.method === 'DELETE' && c.url === '/api/agents/opencode'), false,
    'the Settings surface deleted a cleanly probed agent');
});

// Check again re-probes an agent this flow already saved: the second
// auth answer must keep the created flag, so leaving still deletes the
// abandoned save — exactly once.
test('check again keeps ownership: a still-signed-out created agent deletes once on leave', async () => {
  const METHOD = { id: 'chat-gpt', name: 'ChatGPT', type: 'oauth', localBrowser: true };
  const savedAgents = [];
  mockApi({
    'GET /api/agents/catalog': cat([AGY, entry({ command: '/usr/local/bin/opencode' }), KIRO]),
    'GET /api/agents': () => ({ data: savedAgents }),
    'GET /api/usage': { readings: [] },
    'POST /api/agents/probe': { ok: false, authNeeded: true, authMethods: [METHOD], models: [], error: '' },
    'PUT /api/agents/opencode': () => {
      if (!savedAgents.some((a) => a.id === 'opencode')) savedAgents.push({ id: 'opencode', name: 'OpenCode' });
      return { id: 'opencode', name: 'OpenCode' };
    },
    'DELETE /api/agents/opencode': {},
  });
  const { host } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Use')[0].click();
  await until(() => buttons(cardOf(host, 'OpenCode'), 'Check again').length === 1, 'the auth offer never showed');
  assert.equal(savedAgents.length, 1, 'the pre-sign-in save never landed');
  buttons(cardOf(host, 'OpenCode'), 'Check again')[0].click();
  await until(() => probes().length === 2, 'check again never re-probed');
  await until(() => buttons(cardOf(host, 'OpenCode'), 'Check again').length === 1, 'the offer never came back');
  assert.equal(savedAgents.length, 1, 'the re-probe saved a second agent record');
  render(null, host);
  host.remove();
  await until(() => calls.filter((c) => c.method === 'DELETE' && c.url === '/api/agents/opencode').length === 1,
    'the abandoned agent was not deleted exactly once', 4000);
  await sleep(60);
  assert.equal(calls.filter((c) => c.method === 'DELETE' && c.url === '/api/agents/opencode').length, 1,
    'the abandoned agent was deleted more than once');
});

// One flow runs one sign-in at a time: a second signInStored during
// signing does not re-probe, and a sign-in call replaced in the same
// tick cannot reset the flow the newer call owns when it finally fails.
test('a second signInStored during signing is ignored and a replaced sign-in cannot reset the flow', async () => {
  const METHOD = { id: 'dev', name: 'Device code', type: 'oauth' };
  const auths = [];
  mockApi({
    'POST /api/agents/probe': { ok: false, authNeeded: true, authMethods: [METHOD], models: [], error: '' },
    'GET /api/agents/fakeagent/status': {},
    'POST /api/agents/fakeagent/authenticate': () => new Promise((res, rej) => auths.push({ res, rej })),
    'GET /api/usage': { readings: [] },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  let ac;
  const Harness = () => { ac = useAgentConnect({ discardAbandoned: true }); return null; };
  render(html`<${Harness} />`, host);
  try {
    ac.signInStored('k', { id: 'fakeagent', name: 'Fake Agent' });
    await until(() => ac.flows.k?.phase === 'auth', 'the stored sign-in offer never showed');
    // Two sign-ins in the same tick both pass the auth-phase guard —
    // flowsRef has not re-rendered yet — so the second replaces the
    // first's controller.
    ac.signIn('k', 'dev');
    ac.signIn('k', 'dev');
    await until(() => ac.flows.k?.phase === 'signing' && auths.length === 2, 'the signing phase never showed', 4000);
    ac.signInStored('k', { id: 'fakeagent', name: 'Fake Agent' });
    await sleep(80);
    assert.equal(probes().length, 1, 'signInStored probed while a sign-in was running');
    assert.equal(ac.flows.k?.phase, 'signing', 'the running sign-in was replaced');
    auths[0].rej(new Error('the replaced call failed'));
    await sleep(80);
    assert.equal(ac.flows.k?.phase, 'signing', 'a replaced sign-in reset the newer flow');
    assert.equal(ac.flows.k?.note || '', '', 'a replaced sign-in left a note on the flow');
  } finally {
    render(null, host);
    host.remove();
  }
});

// A signed-out flow that created the agent and a second hook that
// connected the same agent cleanly share the page: when both leave, the
// clean finish protects the id from the abandoned flow's sweep.
test('a clean connect on another hook keeps the agent a signed-out flow created', async () => {
  const METHOD = { id: 'dev', name: 'Device code', type: 'oauth' };
  const savedAgents = [];
  let n = 0;
  mockApi({
    'GET /api/agents/catalog': cat([AGY, entry({ command: '/usr/local/bin/opencode' }), KIRO]),
    'GET /api/agents': () => ({ data: savedAgents }),
    'GET /api/usage': { readings: [] },
    'POST /api/agents/probe': () => (++n === 1
      ? { ok: false, authNeeded: true, authMethods: [METHOD], models: [], error: '' }
      : PROBE_OK),
    'PUT /api/agents/opencode': () => {
      if (!savedAgents.some((a) => a.id === 'opencode')) savedAgents.push({ id: 'opencode', name: 'OpenCode' });
      return { id: 'opencode', name: 'OpenCode' };
    },
    'DELETE /api/agents/opencode': {},
  });
  const first = mount();
  const second = mount();
  try {
    await until(() => cardOf(first.host, 'OpenCode') !== null && cardOf(second.host, 'OpenCode') !== null,
      'the catalog cards never showed on both surfaces');
    buttons(cardOf(first.host, 'OpenCode'), 'Use')[0].click();
    await until(() => text(first.host).includes('OpenCode is installed. Sign in to use it.'),
      'the first sign-in offer never showed');
    assert.equal(first.saved.length, 0, 'the signed-out flow finished early');
    buttons(cardOf(second.host, 'OpenCode'), 'Use')[0].click();
    await until(() => second.saved.length === 1, 'the second connect never finished', 4000);
    render(null, first.host);
    first.host.remove();
    render(null, second.host);
    second.host.remove();
    await sleep(150);
    assert.equal(calls.some((c) => c.method === 'DELETE' && c.url === '/api/agents/opencode'), false,
      'a cleanly connected agent was deleted by the abandoned flow');
  } finally {
    render(null, first.host);
    first.host.remove();
    render(null, second.host);
    second.host.remove();
  }
});

// A localBrowser method with no login command still gives the owner the
// terminal way out: the generic sign-in line and Check again, in the same
// place the command variant uses.
test('a localBrowser method without a login command shows the generic terminal line and Check again', async () => {
  const METHOD = { id: 'chat-gpt', name: 'ChatGPT', type: 'oauth', localBrowser: true };
  mockApi(baseRoutes(cat([AGY, entry({ command: '/usr/local/bin/opencode', login: '' }), KIRO]), {
    'POST /api/agents/probe': { ok: false, authNeeded: true, authMethods: [METHOD], models: [], error: '' },
  }));
  const { host } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Use')[0].click();
  await until(() => text(host).includes('OpenCode is installed. Sign in to use it.'), 'the auth offer never showed');
  const card = cardOf(host, 'OpenCode');
  assert.ok(text(card).includes('Sign in with this agent in your terminal, then check again.'),
    'the generic terminal line is missing');
  assert.equal(buttons(card, 'Check again').length, 1, 'Check again is missing');
  assert.ok(!text(card).includes('Or sign in from a terminal:'), 'the command variant showed without a command');
  render(null, host);
});

test('the manual install line follows the server\'s hostPlatform, not the browser\'s', async () => {
  const open = async (host, label) => {
    const card = cardOf(host, label);
    buttons(card, 'Or run it yourself')[0].click();
    await until(() => text(cardOf(host, label)).includes('install'), 'the disclosure never opened');
    return cardOf(host, label);
  };
  // A Windows host gets the PowerShell line even though the browser
  // still reports a POSIX platform.
  const navDesc = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  Object.defineProperty(globalThis, 'navigator', { value: { platform: 'Linux x86_64' }, configurable: true });
  try {
    mockApi(baseRoutes(cat([entry({ installCommand: 'powershell -c install-opencode' }), KIRO], 'windows')));
    let { host } = mount();
    await until(() => cardOf(host, 'OpenCode') !== null, 'the cards never showed');
    let card = await open(host, 'OpenCode');
    assert.ok(text(card).includes('Run this in PowerShell.'), `PowerShell hint missing: ${text(card)}`);
    assert.ok(!text(card).includes('Run this in a terminal.'), 'the POSIX hint showed on a Windows host');
    render(null, host);

    // A Linux host gets the terminal line even when the browser claims
    // to be Windows.
    Object.defineProperty(globalThis, 'navigator', { value: { platform: 'Win32', userAgent: 'Mozilla/5.0 (Windows NT 10.0)' }, configurable: true });
    mockApi(baseRoutes(CATALOG));
    ({ host } = mount());
    await until(() => cardOf(host, 'OpenCode') !== null, 'the cards never showed');
    card = await open(host, 'OpenCode');
    assert.ok(text(card).includes('Run this in a terminal.'), `terminal hint missing: ${text(card)}`);
    assert.ok(!text(card).includes('Run this in PowerShell.'), 'the PowerShell hint showed on a Linux host');
    render(null, host);
  } finally {
    if (navDesc) Object.defineProperty(globalThis, 'navigator', navDesc);
  }
});

test('an entry without an installCommand offers the docs link and no Install button', async () => {
  mockApi(baseRoutes(CATALOG));
  const { host } = mount();
  await until(() => cardOf(host, 'Antigravity CLI') !== null, 'the cards never showed');
  const card = cardOf(host, 'Antigravity CLI');
  assert.equal(buttons(card, 'Install').length, 0, 'Install showed with no installCommand');
  const link = [...card.querySelectorAll('a')].find((a) => text(a).includes('See how to install it'));
  assert.ok(link, 'the install docs link is missing');
  assert.equal(link.getAttribute('href'), 'https://antigravity.google/docs');
  // The Documentation link sits inside the closed Details disclosure.
  const docLink = () => [...cardOf(host, 'Antigravity CLI').querySelectorAll('a')].find((a) => text(a).trim() === 'Documentation') || null;
  assert.equal(docLink(), null, 'Documentation showed before Details opened');
  buttons(cardOf(host, 'Antigravity CLI'), 'Details')[0].click();
  await until(() => docLink() !== null, 'the Documentation link never opened');
  assert.equal(docLink().getAttribute('href'), 'https://antigravity.google/docs');
  render(null, host);
});

test('the wizard stays on the install step after the pre-sign-in save', async () => {
  const method = { id: 'login', name: 'Terminal login', type: 'terminal', command: ['opencode', 'auth'], env: {} };
  const savedAgents = [];
  let held = 0;
  mockApi({
    'GET /api/agents/detect': { data: [] },
    'GET /api/agents/catalog': cat([AGY, entry({ command: '/usr/local/bin/opencode' }), KIRO]),
    'GET /api/agents': () => ({ data: savedAgents }),
    'GET /api/providers': () => ({ data: state.providers.items }),
    'GET /api/model-presets': { data: [] },
    'GET /api/usage': { readings: [] },
    'PATCH /api/settings': {},
    'POST /api/agents/probe': { ok: false, authNeeded: true, authMethods: [method], models: [], error: '' },
    'PUT /api/agents/opencode': (call) => {
      savedAgents.push({ id: 'opencode', ...call.body });
      return { id: 'opencode', name: 'OpenCode' };
    },
    'POST /api/hello': { reply: 'Hi', latencyMs: 30 },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SetupWizard} onHold=${() => { held += 1; }} onDone=${() => {}} />`, host);
  try {
    await until(() => buttons(host, 'Install a free agent').length === 1, 'the install entry never showed');
    buttons(host, 'Install a free agent')[0].click();
    await until(() => cardOf(host, 'OpenCode') !== null, 'the install step never showed');
    buttons(cardOf(host, 'OpenCode'), 'Use')[0].click();
    await until(() => savedAgents.length === 1, 'the pre-sign-in save never landed');
    // The save emptied the last needsSetup condition, but the step was
    // held on entry — the wizard must not vanish into the composer.
    assert.equal(needsSetup(state), false, 'the save did not flip needsSetup');
    assert.ok(held >= 1, 'the wizard was never held');
    assert.ok(text(host).includes('Install an agent'), 'the install step vanished after the save');
    await until(() => text(host).includes('OpenCode is installed. Sign in to use it.'), 'the sign-in offer never showed');
    assert.equal(calls.some((c) => c.url === '/api/hello'), false, 'hello fired before sign-in');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('Settings lists only what is missing and hides the section when nothing is', async () => {
  const ag = (id, name) => ({ id, name, command: `/usr/local/bin/${id}`, args: ['acp'], policy: 'ask' });
  state.agents = { items: [ag('opencode', 'OpenCode'), ag('configured', 'Configured CLI')], status: 'ready', error: null };
  mockApi({
    'GET /api/agents/catalog': cat([
      // A command but not configured and no flow here: not this section's.
      entry({ id: 'agy', label: 'Antigravity CLI', installCommand: '', command: '/usr/local/bin/agy' }),
      entry({ command: '/usr/local/bin/opencode' }),
      entry({ id: 'kiro', label: 'Kiro CLI', installCommand: PS_CMD, login: 'kiro-cli' }),
      // No command but already configured: the section must not list it.
      entry({ id: 'configured', label: 'Configured CLI', command: '', installCommand: '' }),
    ]),
    'GET /api/agents/detect': { data: [] },
    'GET /api/agents': { data: state.agents.items },
    'GET /api/usage': { readings: [] },
  });
  let host = mountAgents();
  await until(() => text(host).includes('Kiro CLI'), 'the missing agent is not listed');
  const section = [...host.querySelectorAll('section')].find((s) => text(s).includes('Install an agent'));
  assert.ok(section, 'the Install an agent section is missing');
  assert.ok(!text(section).includes('OpenCode'), 'an already-configured agent is listed');
  assert.ok(!text(section).includes('Antigravity CLI'), 'an agent with a command is listed');
  assert.ok(!text(section).includes('Configured CLI'), 'a configured agent without a command is listed');
  render(null, host);
  host.remove();

  // Every entry installed and configured: the section hides entirely.
  state.agents = {
    items: [ag('agy', 'Antigravity CLI'), ag('opencode', 'OpenCode'), ag('kiro', 'Kiro CLI'), ag('configured', 'Configured CLI')],
    status: 'ready', error: null,
  };
  mockApi({
    'GET /api/agents/catalog': cat([
      entry({ id: 'agy', label: 'Antigravity CLI', installCommand: '', command: '/usr/local/bin/agy' }),
      entry({ command: '/usr/local/bin/opencode' }),
      entry({ id: 'kiro', label: 'Kiro CLI', installCommand: PS_CMD, command: '/usr/local/bin/kiro-cli' }),
      entry({ id: 'configured', label: 'Configured CLI', command: '/usr/local/bin/configured' }),
    ]),
    'GET /api/agents/detect': { data: [] },
    'GET /api/agents': { data: state.agents.items },
    'GET /api/usage': { readings: [] },
  });
  host = mountAgents();
  await until(() => catalogGets().length === 1, 'the settings catalog read never happened');
  await until(() => !text(host).includes('Install an agent'), 'the empty install section stayed on screen', 4000);
  assert.ok(text(host).includes('Found on this machine'), 'the detected section vanished too');
  assert.ok(text(host).includes('No agent found yet. Install one below, or add a command by hand.'));
  render(null, host);
  host.remove();
});

test('a refused install POST shows its message on the card', async () => {
  mockApi(baseRoutes(CATALOG, {
    'POST /api/agents/catalog/opencode/install': [409, { code: 'agent_installed', detail: 'This agent is already installed.' }],
  }));
  const { host } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  buttons(cardOf(host, 'OpenCode'), 'Install')[0].click();
  await until(() => text(host).includes('This agent is already installed.'), 'the POST error never showed');
  assert.equal(buttons(cardOf(host, 'OpenCode'), 'Install').length, 1, 'Install did not come back after the refusal');
  render(null, host);
});

test('the manual form probes before it saves, and a failure keeps the values', async () => {
  const fire = (el, type) => el.dispatchEvent(new Ev(type, { bubbles: true }));
  // The shim splits selectors on whitespace, so a placeholder with a space
  // ('My agent') is unreachable — the form's three inputs are taken by order.
  // Each fill needs a tick: the inputs' onInput closes over the last render's
  // form state, so back-to-back fires would overwrite each other.
  const inputs = () => [...host.querySelectorAll('form input')];
  const fill = async (i, value) => {
    const el = inputs()[i];
    el.value = value;
    fire(el, 'input');
    await sleep(15);
  };
  // Clean probe: the save is gated behind it, in order.
  mockApi(baseRoutes(cat([]), {
    'POST /api/agents/probe': PROBE_OK,
  }));
  let { host, saved } = mount();
  await until(() => buttons(host, 'Enter a command by hand').length === 1, 'manual toggle never showed');
  buttons(host, 'Enter a command by hand')[0].click();
  await until(() => host.querySelector('form'), 'manual form never opened');
  await fill(0, 'my-agent-cli');
  await fill(1, '--acp --verbose');
  await fill(2, 'My agent');
  // Preact re-renders on a microtask — let the state land before the click,
  // or the handler's closure still holds the empty form.
  await sleep(20);
  // The shim cannot dispatch 'submit' (Preact keys onSubmit differently
  // there), so the click path — preventDefault + the same gate — is used.
  buttons(host, 'Add agent')[0].click();
  await until(() => saved.length === 1, 'manual save never completed');
  const pi = calls.findIndex((c) => c.method === 'POST' && c.url === '/api/agents/probe');
  const si = calls.findIndex((c) => c.method === 'PUT' && c.url === '/api/agents/my-agent');
  assert.ok(pi !== -1 && si !== -1 && pi < si, `request order wrong: ${JSON.stringify(calls.map((c) => c.method + ' ' + c.url))}`);
  assert.deepEqual(calls[pi].body, { command: 'my-agent-cli', args: ['--acp', '--verbose'] });
  render(null, host);

  // Failed probe: nothing saves and the form keeps what the owner typed.
  mockApi(baseRoutes(cat([]), {
    'POST /api/agents/probe': { ok: false, authNeeded: false, authMethods: [], models: [], error: 'nope' },
  }));
  ({ host } = mount());
  await until(() => buttons(host, 'Enter a command by hand').length === 1, 'manual toggle never showed');
  buttons(host, 'Enter a command by hand')[0].click();
  await until(() => host.querySelector('form'), 'manual form never opened');
  await fill(0, 'my-agent-cli');
  await fill(2, 'My agent');
  await sleep(20);
  buttons(host, 'Add agent')[0].click();
  await until(() => text(host).includes('nope'), 'probe error never showed');
  assert.equal(puts().length, 0, 'a failed probe must not save');
  assert.equal(inputs()[0].value, 'my-agent-cli', 'the command field was cleared');
  assert.equal(inputs()[2].value, 'My agent', 'the name field was cleared');
  render(null, host);
});

// A reload or a second tab can miss the POST but still see the install on
// a read: the entry counts as seen-installing either way, so the finished
// install auto-connects once.
test('an install a catalog read saw still connects once it answers a command', async () => {
  let reads = 0;
  mockApi(baseRoutes(() => (++reads === 1
    ? cat([AGY, entry({ install: inst({ state: 'installing', progress: 10, elapsedSeconds: 5 }) }), KIRO])
    : cat([AGY, entry({ command: '/usr/local/bin/opencode' }), KIRO])), {
    'POST /api/agents/probe': PROBE_OK,
  }));
  const { host, saved } = mount();
  await until(() => cardOf(host, 'OpenCode') !== null, 'the catalog cards never showed');
  await until(() => saved.length === 1, 'the seen-install never auto-connected', 8000);
  assert.equal(probes().length, 1, `probes = ${probes().length}`);
  assert.equal(puts().length, 1, `saves = ${puts().length}`);
  render(null, host);
});

// Settings' install section lists only what is missing, but a card with
// an active flow must stay — the owner has to see the post-sign-in probe
// fail, not watch the card vanish under them.
test('Settings keeps the card through sign-in when the re-probe fails', async () => {
  const method = { id: 'login', name: 'Terminal login', type: 'terminal', command: ['opencode', 'auth'], env: {} };
  const savedAgents = [];
  let reads = 0;
  let pn = 0;
  mockApi({
    'GET /api/agents/detect': { data: [] },
    'GET /api/agents/catalog': () => (++reads === 1
      ? cat([OC])
      : cat([entry({ command: '/usr/local/bin/opencode' })])),
    'GET /api/agents': () => ({ data: savedAgents }),
    'GET /api/usage': { readings: [] },
    'POST /api/agents/catalog/opencode/install': inst({ state: 'installing', progress: null, elapsedSeconds: 0 }),
    'POST /api/agents/probe': () => (++pn === 1
      ? { ok: false, authNeeded: true, authMethods: [method], models: [], error: '' }
      : { ok: false, authNeeded: false, authMethods: [], models: [], error: 'still broken' }),
    'PUT /api/agents/opencode': (call) => {
      savedAgents.push({ id: 'opencode', ...call.body });
      return { id: 'opencode' };
    },
  });
  const host = mountAgents();
  const section = () => [...host.querySelectorAll('section')].find((s) => text(s).includes('Install an agent'));
  try {
    await until(() => section() && cardOf(section(), 'OpenCode'), 'the install card never showed');
    buttons(cardOf(section(), 'OpenCode'), 'Install')[0].click();
    await until(() => probes().length === 1, 'the auto-connect probe never fired', 8000);
    await until(() => text(host).includes('OpenCode is installed. Sign in to use it.'), 'the sign-in offer never showed');
    assert.equal(savedAgents.length, 1, 'the pre-sign-in save never landed');
    buttons(section(), 'Sign in')[0].click();
    await until(() => text(host).includes('Program'), 'the sign-in panel never opened');
    buttons(doc, 'Open terminal')[0].click();
    await until(() => doc.body.textContent.includes('Running:'), 'the sign-in terminal never showed');
    buttons(doc, 'Close')[0].click();
    await until(() => section() && text(section()).includes('The agent did not start.'), 'the failure never reached the card', 4000);
    const card = cardOf(section(), 'OpenCode');
    assert.ok(card, 'the card vanished after the failed re-probe');
    assert.equal(buttons(card, 'Check again').length, 1, 'Check again missing or doubled');
    assert.equal(buttons(card, 'Connect').length, 0, 'a second save path stayed on the card');
  } finally {
    render(null, host);
    host.remove();
  }
});
