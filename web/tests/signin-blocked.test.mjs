// Sign-in terminal on a host whose workload boundary is unavailable: the
// socket never opens, so the dialog reads the terminal list's blocked
// diagnosis and says why — with the administrator's commands — instead of
// the generic failure.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();

const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { dismissToast, state } = await import('../lib/store.js');
const { Agents } = await import('../components/agents.js');

const until = async (ok, message, ms = 2000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const button = (root, text) => [...(root || doc).querySelectorAll('button')].find((el) => el.textContent.trim() === text);

class FakeTerminal {
  constructor() { this.cols = 80; this.rows = 24; }
  open() {}
  dispose() {}
  write() {}
  focus() {}
  resize(c, r) { this.cols = c; this.rows = r; }
  onData() {}
  onResize() {}
}

const method = () => ({
  id: 'login',
  name: 'Terminal login',
  description: 'Signs in through a terminal',
  type: 'terminal',
  command: ['claude-agent', 'auth', 'login'],
  env: {},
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
  sockets.length = 0;
  calls.length = 0;
  window.Terminal = FakeTerminal;
  window.WebLinksAddon = undefined;
  globalThis.getComputedStyle = () => ({ getPropertyValue: () => '' });
  globalThis.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
});
afterEach(() => {
  if (host) render(null, host);
  host = null;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

test('a blocked sign-in shows the host diagnosis and its commands', async () => {
  mockApi({
    'GET /api/agents/claude/status': { state: 'stopped', logs: [], authMethods: [method()], authNeeded: true, canLogout: false },
    'GET /api/terminal/sessions': {
      data: [], placeUsed: 0, placeMax: 8, totalUsed: 0, totalMax: 32,
      blocked: {
        code: 'cpu_not_delegated',
        message: "systemd does not let nsaudit's services limit CPU use, so NusaShell will not start local commands.",
        commands: ['sudo mkdir -p /etc/systemd/system/user@1000.service.d', "printf '[Service]\\nDelegate=cpu memory pids\\n' | sudo tee /etc/systemd/system/user@1000.service.d/nusashell.conf", 'sudo systemctl daemon-reload', 'sudo systemctl restart user@1000.service'],
        note: 'The last command restarts user@1000.service and ends everything nsaudit runs there, including a desktop session. Restarting the machine later works too.',
      },
    },
    'GET /api/agents/claude/authenticate': [204, null],
    'GET /api/agents/detect': [],
    'GET /api/agents': [{ id: 'claude', name: 'Claude', command: 'claude-agent', args: [], policy: 'ask' }],
  });
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Agents} arg="claude" />`, host);
  await until(() => button(doc, 'Sign in'), 'Sign in missing');
  button(doc, 'Sign in').click();
  await until(() => button(doc, 'Open terminal'), 'Open terminal missing');
  button(doc, 'Open terminal').click();
  await until(() => sockets.length === 1, 'the sign-in socket never opened');
  // The server refuses the handshake: the socket closes before ready.
  sockets[0].close();
  await until(() => doc.body.textContent.includes("systemd does not let nsaudit's services limit CPU use"), 'the host diagnosis');
  const text = doc.body.textContent;
  assert.ok(text.includes('sudo systemctl restart user@1000.service'), 'the commands are shown');
  assert.ok(text.includes('The last command restarts user@1000.service'), 'the note is shown');
  assert.ok(!text.includes('The terminal did not start.'), 'the generic failure gives way to the diagnosis');
  assert.ok(calls.some((c) => c.method === 'GET' && c.url.startsWith('/api/terminal/sessions')), 'the diagnosis came from the terminal list');
});
