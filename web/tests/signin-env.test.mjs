// Sign-in panel: env shown before the socket, sensitive keys approved by
// name, masked values stay masked. Stubbed against the contract projection.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();

// settings/agents pulls markdown sanitizer through chat.js; patch before load.
const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { dismissToast, state } = await import('../lib/store.js');
const { Agents, STATUS_FAILED, STATUS_READING } = await import('../components/agents.js');
const {
  ENV_EMPTY, ENV_MASKED_NOTE, METHOD_GONE, REFUSED, SENSITIVE_ASK, SENSITIVE_ENV_KEYS,
  SENSITIVE_EXACT, SENSITIVE_HEADING, TERMINAL_FAILED,
  formatEnvLine, isMaskedEnvValue, runningLine, sensitiveEnvKeys, sensitiveLine,
} = await import('../components/agentsignin.js');

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const button = (root, text) => [...(root || doc).querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const textHas = (s) => doc.body.textContent.includes(s);

const method = (over = {}) => ({
  id: 'login',
  name: 'Terminal login',
  description: 'Signs in through a terminal',
  type: 'terminal',
  command: ['claude-agent', 'auth', 'login'],
  env: {},
  ...over,
});

const status = (over = {}) => ({
  state: 'stopped',
  logs: [],
  authMethods: [method()],
  authNeeded: true,
  canLogout: false,
  ...over,
});

let host;

beforeEach(() => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  state.agents = { items: [{ id: 'claude', name: 'Claude', command: 'claude-agent', args: [], policy: 'ask' }], status: 'ready', error: null };
  state.route = { view: 'settings', section: 'agents', arg: 'claude' };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

afterEach(() => {
  if (host) render(null, host);
  host = null;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

function mount() {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Agents} arg="claude" />`, host);
  return host;
}

// Status paths must be registered before GET /api/agents — mockApi matches
// by prefix, and /api/agents would otherwise swallow /status.
const stub = (authMethods, extra = {}) => mockApi({
  'GET /api/agents/claude/status': status({ authMethods, ...extra.status }),
  'GET /api/agents/claude/authenticate': [204, null],
  'POST /api/agents/claude/authenticate': [204, null],
  'GET /api/agents/detect': [],
  'GET /api/agents': [{ id: 'claude', name: 'Claude', command: 'claude-agent', args: [], policy: 'ask' }],
  ...extra.routes,
});


test('saving an agent reloads the full usage list after the mutation', async () => {
  stub([], {
    routes: {
      'PUT /api/agents/claude': (call) => [200, { id: 'claude', ...call.body }],
      'GET /api/agents/claude/models': { status: 'known', data: [] },
      'GET /api/usage': { readings: [] },
    },
  });
  mount();
  await until(() => button(doc, 'Save'), 'Save missing');
  calls.length = 0;
  button(doc, 'Save').click();
  await until(() => calls.some((c) => c.method === 'GET' && c.url === '/api/usage'), 'usage reload missing');
  const write = calls.findIndex((c) => c.method === 'PUT' && c.url === '/api/agents/claude');
  const list = calls.findIndex((c) => c.method === 'GET' && c.url === '/api/agents');
  const usage = calls.findIndex((c) => c.method === 'GET' && c.url === '/api/usage');
  assert.ok(write >= 0 && list > write && usage > list, `unexpected call order: ${calls.map((c) => `${c.method} ${c.url}`).join(', ')}`);
});

test('sensitive helpers match the closed set and keep masks masked', () => {
  assert.deepEqual([...SENSITIVE_ENV_KEYS], [
    'PATH', 'LD_PRELOAD', 'LD_LIBRARY_PATH', 'NODE_OPTIONS',
    'HTTP_PROXY', 'HTTPS_PROXY', 'SSL_CERT_FILE', 'SSL_CERT_DIR',
  ]);
  assert.equal(isMaskedEnvValue('***'), true);
  assert.equal(isMaskedEnvValue('secret'), false);
  assert.deepEqual(sensitiveEnvKeys({ PATH: '/bin', TOKEN: 'x', NODE_OPTIONS: '--x' }), ['PATH', 'NODE_OPTIONS']);
  assert.deepEqual(sensitiveEnvKeys({ '***': 'x' }), ['***']);
  assert.equal(formatEnvLine('PATH', '***'), `PATH=*** ${ENV_MASKED_NOTE}`);
  assert.equal(formatEnvLine('FOO', 'bar'), 'FOO=bar');
  assert.equal(sensitiveLine('PATH'), 'PATH — which program is found');
  assert.equal(runningLine(['claude-agent', 'auth']), 'Running: claude-agent auth');
  assert.equal(ENV_EMPTY.includes('No extra environment'), true);
  assert.equal(REFUSED, 'No terminal was opened.');
  assert.equal(METHOD_GONE.includes('no longer offers'), true);
  assert.equal(STATUS_READING.includes('sign-in methods'), true);
  assert.equal(STATUS_FAILED.includes('sign-in methods'), true);
  assert.equal(TERMINAL_FAILED, 'The terminal did not start.');
  assert.equal(SENSITIVE_HEADING.includes('changes how the agent runs'), true);
  assert.equal(SENSITIVE_ASK.includes('Allow these keys'), true);
  assert.equal(SENSITIVE_EXACT.includes('exactly as stored'), true);
});

test('Sign in opens a panel with program, args, and empty-env sentence — not a socket', async () => {
  stub([method({ env: {} })]);
  mount();
  await until(() => button(doc, 'Sign in'), 'Sign in missing');
  button(doc, 'Sign in').click();
  await until(() => textHas('Program') && textHas('claude-agent'), 'program missing');
  assert.equal(textHas('auth'), true);
  assert.equal(textHas('login'), true);
  assert.equal(textHas(ENV_EMPTY), true);
  assert.ok(button(doc, 'Open terminal'), 'Open terminal should be offered when no sensitive keys');
  assert.equal(button(doc, 'Allow and open'), undefined);
  assert.equal(calls.some((c) => String(c.url).includes('/sign-in')), false);
});

test('masked env stays masked with no reveal control', async () => {
  stub([method({ env: { API_TOKEN: '***', VISIBLE: 'ok' } })]);
  mount();
  await until(() => button(doc, 'Sign in'), 'Sign in missing');
  button(doc, 'Sign in').click();
  await until(() => textHas('API_TOKEN=***'), 'masked line missing');
  assert.equal(textHas(ENV_MASKED_NOTE), true);
  assert.equal(textHas('VISIBLE=ok'), true);
  assert.equal(textHas('reveal'), false);
  assert.equal(textHas('Show value'), false);
  assert.ok(button(doc, 'Open terminal'));
});

test('sensitive keys block Open terminal until Allow and open; Cancel refuses', async () => {
  stub([method({
    env: { PATH: '/custom/bin', NODE_OPTIONS: '--require=x', SAFE: '1' },
  })]);
  mount();
  await until(() => button(doc, 'Sign in'), 'Sign in missing');
  button(doc, 'Sign in').click();
  await until(() => textHas(SENSITIVE_HEADING), 'sensitive block missing');
  assert.equal(textHas('PATH — which program is found'), true);
  assert.equal(textHas('NODE_OPTIONS — how Node starts'), true);
  assert.equal(textHas(SENSITIVE_ASK), true);
  assert.equal(textHas('PATH, NODE_OPTIONS'), true);
  assert.equal(button(doc, 'Open terminal'), undefined, 'Open terminal was reachable before approval');
  assert.ok(button(doc, 'Allow and open'));
  assert.ok(button(doc, 'Cancel'));
  button(doc, 'Cancel').click();
  await until(() => textHas(REFUSED), 'refusal missing');
  assert.equal(calls.some((c) => String(c.url).includes('/sign-in')), false);
  assert.equal(state.toasts.some((t) => /signed in|success/i.test(t.message || '')), false);
});

test('long env names its size', async () => {
  const env = {};
  for (let i = 0; i < 12; i++) env[`KEY_${i}`] = `v${i}`;
  stub([method({ env })]);
  mount();
  await until(() => button(doc, 'Sign in'), 'Sign in missing');
  button(doc, 'Sign in').click();
  await until(() => textHas('12 keys'), 'key count missing');
});

test('a failed status read uses the sign-in-methods sentence and Retry', async () => {
  mockApi({
    'GET /api/agents/claude/status': [500, { code: 'internal', detail: 'agent down' }],
    'GET /api/agents/detect': [],
    'GET /api/agents': [{ id: 'claude', name: 'Claude', command: 'claude-agent', args: [], policy: 'ask' }],
  });
  mount();
  await until(() => textHas(STATUS_FAILED), 'status failure copy missing');
  assert.equal(textHas('agent down'), true);
  assert.ok(button(doc, 'Retry'));
});

test('non-terminal methods never open the env panel', async () => {
  stub([{ id: 'browser', name: 'Browser', type: 'browser', description: 'Opens a browser' }]);
  mount();
  await until(() => button(doc, 'Sign in'), 'Sign in missing');
  button(doc, 'Sign in').click();
  await until(() => calls.some((c) => c.method === 'POST' && String(c.url).includes('/authenticate')), 'authenticate not sent');
  assert.equal(button(doc, 'Open terminal'), undefined);
  assert.equal(button(doc, 'Allow and open'), undefined);
  assert.equal(textHas(ENV_EMPTY), false);
  assert.equal(textHas(SENSITIVE_HEADING), false);
});

// A non-terminal sign-in that may open a browser says so, and while the
// authenticate call runs the wait block shows the parked URL prompt; its
// Cancel aborts the request without an error toast.
test('a localBrowser method shows the hint and the wait block; Cancel aborts quietly', async () => {
  const device = { id: 'chat-gpt-device-code', name: 'Device code', type: 'oauth' };
  const browser = { id: 'chat-gpt', name: 'ChatGPT', type: 'oauth', localBrowser: true };
  let rejectAuth;
  mockApi({
    'GET /api/agents/claude/status': status({
      authMethods: [device, browser],
      signInPrompt: { url: 'https://example.test/device', message: 'Enter code FAKE-1234' },
    }),
    'GET /api/agents/claude/authenticate': [204, null],
    'POST /api/agents/claude/authenticate': () => new Promise((_res, rej) => { rejectAuth = rej; }),
    'GET /api/agents/detect': [],
    'GET /api/agents': [{ id: 'claude', name: 'Claude', command: 'claude-agent', args: [], policy: 'ask' }],
  });
  mount();
  await until(() => [...doc.querySelectorAll('button')].filter((b) => b.textContent.trim() === 'Sign in').length === 2, 'the method rows never showed');
  assert.equal(textHas('Opens a browser on the computer that runs NusaShell.'), true, 'the localBrowser hint is missing');
  // The second Sign in belongs to the ChatGPT row.
  const signIns = [...doc.querySelectorAll('button')].filter((b) => b.textContent.trim() === 'Sign in');
  signIns[1].click();
  await until(() => calls.some((c) => c.method === 'POST' && String(c.url).includes('/authenticate')), 'authenticate not sent');
  await until(() => textHas('Enter code FAKE-1234'), 'the sign-in prompt never showed', 4000);
  assert.equal(textHas('Waiting for you to finish signing in'), true, 'the waiting line is missing');
  const link = [...doc.querySelectorAll('a')].find((a) => a.textContent.includes('Open the sign-in page'));
  assert.ok(link, 'the sign-in page link is missing');
  assert.equal(link.getAttribute('href'), 'https://example.test/device');
  button(doc, 'Cancel').click();
  rejectAuth(Object.assign(new Error('aborted'), { name: 'AbortError' }));
  await until(() => textHas('Waiting for you to finish signing in') === false, 'the wait block stayed after cancel', 4000);
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false, 'a cancelled sign-in toasted an error');
});
