// Settings → Tools → Browser and the browser pane's start screen: the
// offer's states — a browser that cannot start, a method NusaShell cannot
// run (its commands shown instead), host advice, a failed install with the
// log and a retry, and Check again.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';

installDOM();

const { BrowserSetup } = await import('../components/mcp.js');
const { useBrowser, BrowserPanel } = await import('../components/browser.js');
const { room, emit, useStore } = await import('../lib/chat.js').then(async (chat) => ({ ...chat, emit: (await import('../lib/store.js')).emit, useStore: (await import('../lib/store.js')).useStore }));

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message || 'timed out waiting');
    await sleep(10);
  }
};
const norm = (s) => s.replace(/\s+/g, ' ').trim();
const buttons = (host) => [...host.querySelectorAll('button')];
const buttonByText = (host, text) => buttons(host).find((b) => norm(b.textContent) === text || norm(b.textContent).includes(text));

let host = null;
const mount = (node) => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
afterEach(() => {
  if (host) { render(null, host); host.remove(); host = null; }
  state.toasts = [];
  dismissToast();
});

test('an unusable browser is explained before the methods, and a method NusaShell cannot run shows its commands', async () => {
  mockApi({
    'GET /api/browser/install': {
      missing: true,
      searched: 'PATH (chromium), /home/x/.local/share/nusashell/chrome',
      platform: 'linux/amd64',
      unusable: [{ path: '/home/x/.local/share/nusashell/chrome/chrome-headless-shell-linux64/chrome-headless-shell', reason: 'missing system libraries: libnss3.so, libnspr4.so' }],
      guide: 'Run this as an administrator on the machine running NusaShell, then check again.',
      methods: [
        { id: 'pkg:dnf', label: 'Install chromium with dnf', detail: 'dnf install chromium (Fedora / RHEL)', needsRoot: true, canRun: false, commands: ['sudo dnf install -y chromium'] },
        { id: 'download', label: 'Download Chrome for Testing (headless shell)', detail: 'chrome-headless-shell linux64 into /home/x/chrome', canRun: true },
      ],
    },
  });
  mount(html`<${BrowserSetup} />`);
  await until(() => host.textContent.includes('cannot start'), 'the offer never rendered');
  const text = norm(host.textContent);
  assert.ok(text.includes('Found /home/x/.local/share/nusashell/chrome/chrome-headless-shell-linux64/chrome-headless-shell, but it cannot start: missing system libraries: libnss3.so, libnspr4.so.'), text);
  assert.ok(!text.includes('No Chrome or Chromium found'), 'the nothing-found sentence is replaced by the unusable one');
  assert.ok(text.includes('Run this as an administrator on the machine running NusaShell, then check again.'), 'the manual guide text');
  // The method NusaShell cannot run has no Install button; its commands sit in a pre with a copy button.
  const pres = [...host.querySelectorAll('pre')].map((p) => norm(p.textContent));
  assert.ok(pres.includes('sudo dnf install -y chromium'), 'the manual commands: ' + JSON.stringify(pres));
  assert.equal(buttons(host).filter((b) => norm(b.textContent) === 'Install').length, 1, 'only the runnable method carries Install');
  assert.ok(buttonByText(host, 'Copy commands'), 'the commands have a copy button');
  assert.ok(buttonByText(host, 'Check again'), 'Check again is offered');
  // The shared CommandsBlock: the pre gets the full width (the button is on
  // its own row under it, not beside it), and text wraps at spaces first
  // (overflow-wrap: anywhere, never break-all).
  const pre = [...host.querySelectorAll('pre')].find((p) => p.textContent.includes('sudo dnf install -y chromium'));
  assert.ok(pre, 'the manual commands in a pre');
  assert.ok(pre.className.includes('[overflow-wrap:anywhere]') && !pre.className.includes('break-all'), 'wrap rule: ' + pre.className);
  const wrap = pre.parentNode;
  assert.equal(wrap.children[0], pre, 'the pre is the block\'s first row');
  assert.ok(wrap.children[1].textContent.includes('Copy commands'), 'the copy button sits on its own row under the pre');
});

test('nothing found keeps the current sentence, and the EPEL advice carries its commands', async () => {
  mockApi({
    'GET /api/browser/install': {
      missing: true,
      searched: 'PATH (google-chrome, chromium), /data/chrome',
      platform: 'linux/amd64',
      guide: 'Chromium for this system comes from the EPEL repository, which is not enabled here. Adding a repository is your choice.',
      commands: ['sudo dnf install -y epel-release', 'sudo dnf install -y chromium'],
      methods: [{ id: 'download', label: 'Download Chrome for Testing (headless shell)', detail: 'chrome-headless-shell linux64 into /data/chrome', canRun: true }],
    },
  });
  mount(html`<${BrowserSetup} />`);
  await until(() => host.textContent.includes('No Chrome or Chromium found'), 'the nothing-found sentence');
  const text = norm(host.textContent);
  assert.ok(text.includes('No Chrome or Chromium found, so threads cannot use a browser. Searched PATH (google-chrome, chromium), /data/chrome.'), text);
  assert.ok(text.includes('Chromium for this system comes from the EPEL repository, which is not enabled here. Adding a repository is your choice.'), text);
  assert.ok([...host.querySelectorAll('pre')].some((p) => norm(p.textContent) === 'sudo dnf install -y epel-release sudo dnf install -y chromium'), 'the EPEL commands in a pre');
});

test('a failed install shows its error and log, and Install runs again', async () => {
  let posts = 0;
  mockApi({
    'GET /api/browser/install': {
      missing: true, searched: 'PATH (chromium)', platform: 'linux/amd64',
      methods: [{ id: 'pkg:apt', label: 'Install chromium with apt-get', detail: 'apt-get install chromium (Debian / Ubuntu / proot-distro)', needsRoot: true, canRun: true, commands: ['apt-get update', 'apt-get install -y chromium'] }],
    },
    'POST /api/browser/install': () => {
      posts++;
      return { log: 'E: Unable to locate package chromium\n', error: posts === 1 ? 'apt-get install -y chromium: exit status 100' : '' , execPath: posts === 1 ? undefined : '/usr/bin/chromium' };
    },
  });
  mount(html`<${BrowserSetup} />`);
  await until(() => buttonByText(host, 'Install'), 'the Install button');
  buttonByText(host, 'Install').click();
  await until(() => host.textContent.includes('exit status 100'), 'the failure error');
  assert.ok(host.textContent.includes('Unable to locate package chromium'), 'the log tail');
  assert.deepEqual(calls.filter((c) => c.method === 'POST')[0].body, { method: 'pkg:apt' });
  // Retry works: the second Install posts again and the offer reloads.
  buttonByText(host, 'Install').click();
  await until(() => calls.filter((c) => c.method === 'POST').length === 2, 'the second install attempt');
  await until(() => !host.textContent.includes('exit status 100'), 'the failure clears on retry');
});

test('Check again re-reads the offer', async () => {
  let loads = 0;
  mockApi({
    'GET /api/browser/install': () => {
      loads++;
      return loads === 1
        ? { missing: true, searched: 'PATH (chromium)', platform: 'linux/amd64', methods: [{ id: 'pkg:apt', label: 'Install chromium with apt-get', detail: 'apt-get install chromium', needsRoot: true, canRun: false, commands: ['sudo apt-get install -y chromium'] }], guide: 'Run this as an administrator on the machine running NusaShell, then check again.' }
        : { missing: false, execPath: '/usr/bin/chromium', verified: true, platform: 'linux/amd64', methods: [] };
    },
  });
  mount(html`<${BrowserSetup} />`);
  await until(() => buttonByText(host, 'Check again'), 'Check again');
  buttonByText(host, 'Check again').click();
  await until(() => host.textContent.includes('/usr/bin/chromium'), 'the usable state after the recheck');
  assert.equal(loads, 2);
  assert.ok(!host.textContent.includes('not started yet'), 'a browser that started carries no doubt');
});

test('a browser that was only found does not read as working', async () => {
  const path = 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
  mockApi({ 'GET /api/browser/install': { missing: false, execPath: path, verified: false, platform: 'windows/amd64', methods: [] } });
  mount(html`<${BrowserSetup} />`);
  await until(() => host.textContent.includes(path), 'the found browser');
  assert.ok(norm(host.textContent).includes('Found, but not started yet.'), 'the page does not say that it is unproven');
  assert.equal(host.querySelector('.bg-ok'), null, 'an unproven browser shows the working mark');
});

// The browser pane's start screen names the unusable browser instead of the
// nothing-found sentence, with the same Settings link.
let browserState;
function Probe({ room: r }) {
  useStore();
  const pane = r.pane || null;
  const setPane = (p) => { if (p) r.paneLast = p; r.pane = p || null; emit(); };
  browserState = useBrowser(r, pane, setPane);
  return pane === 'browser' ? html`<${BrowserPanel} room=${r} browser=${browserState} />` : html`<div data-pane=${pane || 'none'}></div>`;
}

test('the browser pane says the browser cannot start, with the Settings link', async () => {
  state.rooms = {};
  state.route = { view: 'chat', id: 'c1' };
  state.sidebarOpen = false;
  mockApi({
    'GET /api/conversations/c1/browser': { open: false },
    'GET /api/browser/install': { missing: true, unusable: [{ path: '/x/chrome', reason: 'needs glibc, which this system does not have' }], methods: [] },
    'GET /api/browser/profiles': { data: [] },
  });
  const r = room('c1');
  r.pane = 'browser';
  mount(html`<${Probe} room=${r} />`);
  await until(() => host.textContent.includes('cannot start'), 'the start screen sentence');
  const text = norm(host.textContent);
  assert.ok(text.includes('The browser on this machine cannot start.'), text);
  const link = host.querySelector('a[href="#/settings/browser"]');
  assert.ok(link, 'the Settings link stays');
  assert.ok(!text.includes('No Chrome or Chromium was found on this machine.'), 'the nothing-found sentence gives way');
});
