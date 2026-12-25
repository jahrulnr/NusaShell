// Settings → Computer use: the Optimus install tile and the installed
// controls. The tests hold the page to the wire — the status document's
// own fields decide the state, computer.install frames drive the install
// line, and the settings leaves are the writes.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';

installDOM();

const { Computer } = await import('../components/computer.js');
const { ConfirmHost } = await import('../components/ui.js');
const computer = await import('../lib/computer.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

// status is the GET /api/computer document, field for field as the Go
// Status type spells it.
const status = (patch = {}) => ({
  platform: 'linux/amd64',
  supported: true,
  pinnedVersion: '0.5.2',
  installedVersion: '',
  updateAvailable: false,
  installing: false,
  enabled: false,
  pace: 'natural',
  overlay: true,
  licence: { name: 'MIT', url: 'https://example.com/mit' },
  runtime: { connected: false, tools: 0 },
  readiness: { checked: false, ready: false, text: '' },
  ...patch,
});

const mount = async (table) => {
  computer.resetComputer();
  mockApi(table);
  calls.length = 0;
  doc.body.textContent = '';
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Computer} /><${ConfirmHost} />`, host);
  await until(() => computer.computerSnapshot().status === 'ready', 'the computer status never loaded');
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };
const button = (label) => [...doc.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === label
  || el.textContent.trim() === label);
const text = () => doc.body.textContent;
const tile = () => [...doc.querySelectorAll('section')].find((el) => el.textContent.includes('Optimus'));

test('installStatusText reads the frame phases into the ticket’s lines', () => {
  assert.equal(computer.installStatusText(null), '');
  assert.equal(computer.installStatusText({ phase: 'verify', fetched: 0, total: 0, message: '' }), 'Checking the download…');
  assert.equal(computer.installStatusText({ phase: 'extract', fetched: 0, total: 0, message: '' }), 'Unpacking…');
  assert.equal(computer.installStatusText({ phase: 'download', fetched: 1024 * 1024, total: 3 * 1024 * 1024, message: '' }),
    'Downloading… 1.0 MB of 3.0 MB · 33%');
  assert.equal(computer.installStatusText({ phase: 'download', fetched: 0, total: 0, message: '' }), 'Downloading…');
});

test('installPercent floors at 5, follows the download, and fills on verify and extract', () => {
  assert.equal(computer.installPercent(null), 5);
  assert.equal(computer.installPercent({ phase: 'download', fetched: 0, total: 0, message: '' }), 5);
  assert.equal(computer.installPercent({ phase: 'download', fetched: 1200000, total: 3300000, message: '' }), 36);
  assert.equal(computer.installPercent({ phase: 'verify', fetched: 0, total: 0, message: '' }), 100);
  assert.equal(computer.installPercent({ phase: 'extract', fetched: 0, total: 0, message: '' }), 100);
});

test('an unsupported platform says so and offers no buttons', async () => {
  const host = await mount({ 'GET /api/computer': status({ platform: 'linux/riscv64', supported: false }) });
  await until(() => text().includes('Not available on linux/riscv64.'), 'the unavailable detail never rendered');
  assert.equal(button('Install'), undefined);
  assert.equal(button('Remove Optimus'), undefined);
  unmount(host);
});

test('not installed offers Install; a download frame paints the progress line', async () => {
  const host = await mount({
    'GET /api/computer': status(),
    'POST /api/computer/install': [202, {}],
  });
  await until(() => text().includes('Not installed'), 'the Not installed detail never rendered');
  const install = button('Install Optimus');
  assert.ok(install, 'the Install button is missing');
  install.click();
  await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/computer/install'), 'the install POST never fired');
  assert.equal(calls.filter((c) => c.url === '/api/computer/install').length, 1, 'Install posted more than once');
  computer.computerInstallFrame({ phase: 'download', bytesFetched: 1024 * 1024, bytesTotal: 3 * 1024 * 1024, message: '' });
  await until(() => text().includes('Downloading… 1.0 MB of 3.0 MB'), 'the download line never rendered');
  unmount(host);
});

test('a download frame fills the bar and appends the percent', async () => {
  const host = await mount({
    'GET /api/computer': status(),
    'POST /api/computer/install': [202, {}],
  });
  await until(() => text().includes('Not installed'), 'the Not installed detail never rendered');
  button('Install Optimus').click();
  await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/computer/install'), 'the install POST never fired');
  computer.computerInstallFrame({ phase: 'download', bytesFetched: 1200000, bytesTotal: 3300000, message: '' });
  await until(() => text().includes('· 36%'), 'the percent never rendered');
  const bar = doc.querySelector('[role="progressbar"]');
  assert.ok(bar, 'the progress bar is missing');
  assert.equal(bar.getAttribute('aria-valuemin'), '0');
  assert.equal(bar.getAttribute('aria-valuemax'), '100');
  assert.equal(bar.getAttribute('aria-valuenow'), '36');
  assert.equal(bar.firstElementChild.style.width, '36%');
  computer.computerInstallFrame({ phase: 'verify', bytesFetched: 0, bytesTotal: 0, message: '' });
  await until(() => doc.querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow') === '100',
    'the bar never filled for verify');
  unmount(host);
});

test('an install already running when the page opens shows the bar at 5 and Installing…', async () => {
  const host = await mount({ 'GET /api/computer': status({ installing: true }) });
  await until(() => text().includes('Installing…'), 'the Installing line never rendered');
  const bar = doc.querySelector('[role="progressbar"]');
  assert.ok(bar, 'the progress bar is missing');
  assert.equal(bar.getAttribute('aria-valuenow'), '5');
  assert.equal(button('Control this computer'), undefined, 'a fresh install must not show the controls');
  unmount(host);
});

test('an update install keeps the installed controls', async () => {
  const host = await mount({ 'GET /api/computer': status({ installing: true, installedVersion: '0.4.9' }) });
  await until(() => text().includes('Installing…'), 'the Installing line never rendered');
  assert.ok(button('Control this computer'), 'the master switch is missing during an update');
  assert.ok(doc.querySelector('select[aria-label="Pace"]'), 'the Pace select is missing during an update');
  unmount(host);
});

test('a done frame re-reads the status into the installed controls', async () => {
  let current = status();
  const host = await mount({
    'GET /api/computer': () => current,
    'POST /api/computer/install': [202, {}],
  });
  await until(() => text().includes('Not installed'), 'the tile never rendered');
  button('Install Optimus').click();
  await until(() => calls.some((c) => c.url === '/api/computer/install'), 'the install POST never fired');
  current = status({ installedVersion: '0.5.2' });
  computer.computerInstallFrame({ phase: 'done', message: 'Optimus 0.5.2 installed' });
  await until(() => text().includes('Installed — version 0.5.2'), 'the installed detail never rendered');
  assert.ok(button('Control this computer'), 'the master switch is missing');
  assert.ok(button('Pointer ring'), 'the pointer ring switch is missing');
  assert.ok(doc.querySelector('select[aria-label="Pace"]'), 'the Pace select is missing');
  const link = tile()?.querySelector('a');
  assert.equal(link?.textContent.trim(), 'MIT licence', 'the licence link lost its name');
  assert.equal(link?.getAttribute('href'), 'https://example.com/mit');
  assert.equal(link?.getAttribute('target'), '_blank');
  unmount(host);
});

test('an available update offers Update and Remove', async () => {
  const host = await mount({ 'GET /api/computer': status({ installedVersion: '0.4.9', updateAvailable: true }) });
  await until(() => text().includes('Version 0.4.9 installed — 0.5.2 available'), 'the update detail never rendered');
  assert.ok(button('Update Optimus'), 'the Update button is missing');
  assert.ok(button('Remove Optimus'), 'the Remove button is missing');
  unmount(host);
});

test('enabled with a runtime error says Could not start', async () => {
  const host = await mount({ 'GET /api/computer': status({
    installedVersion: '0.5.2', enabled: true,
    runtime: { connected: false, tools: 0, error: 'no display found' },
  }) });
  await until(() => text().includes('Could not start: no display found'), 'the start error never rendered');
  unmount(host);
});

test('enabled while the runtime has not connected yet shows Starting…', async () => {
  const host = await mount({ 'GET /api/computer': status({
    installedVersion: '0.5.2', enabled: true,
    runtime: { connected: false, tools: 0 },
  }) });
  await until(() => text().includes('Starting…'), 'the Starting line never rendered');
  unmount(host);
});

test('connected on linux shows the readiness text and no permissions button', async () => {
  const host = await mount({ 'GET /api/computer': status({
    installedVersion: '0.5.2', enabled: true,
    runtime: { connected: true, tools: 7 },
    readiness: { checked: true, ready: true, text: 'Screen capture: granted' },
  }) });
  await until(() => text().includes('Screen capture: granted'), 'the readiness text never rendered');
  assert.equal(button('Request permissions'), undefined);
  unmount(host);
});

test('a reachable screen shows the readiness text', async () => {
  const host = await mount({ 'GET /api/computer': status({
    installedVersion: '0.5.2', enabled: true,
    runtime: { connected: true, tools: 6 },
    readiness: { checked: true, ready: true, text: 'Linux (X11): Optimus can see the screen and use the mouse and keyboard.' },
  }) });
  await until(() => text().includes('Linux (X11): Optimus can see the screen'), 'the readiness text never rendered');
  assert.equal(text().includes('not reachable'), false, 'a ready server must not show the unavailable line');
  unmount(host);
});

test('an unreachable screen shows the exact unavailable line and Check again re-reads', async () => {
  const host = await mount({ 'GET /api/computer': status({
    installedVersion: '0.5.2', enabled: true,
    runtime: { connected: true, tools: 6 },
    readiness: { checked: true, ready: false, text: "FAILED: can't take a screenshot: Connection closed, error during parsing display string" },
  }) });
  await until(() => text().includes("This computer's screen is not reachable: FAILED: can't take a screenshot"),
    'the unavailable line never rendered');
  const check = button('Check again');
  assert.ok(check, 'the Check again button is missing');
  const reads = calls.filter((c) => c.url === '/api/computer').length;
  check.click();
  await until(() => calls.filter((c) => c.url === '/api/computer').length > reads, 'Check again never re-read the status');
  unmount(host);
});

test('darwin still offers Request permissions when the screen is unreachable', async () => {
  const host = await mount({ 'GET /api/computer': status({
    platform: 'darwin/arm64', installedVersion: '0.5.2', enabled: true,
    runtime: { connected: true, tools: 6 },
    readiness: { checked: true, ready: false, text: 'screen unreachable' },
  }) });
  await until(() => text().includes("This computer's screen is not reachable: screen unreachable"),
    'the unavailable line never rendered');
  assert.ok(button('Request permissions'), 'the Request permissions button is missing');
  unmount(host);
});

test('darwin offers Request permissions, which posts and shows the answer', async () => {
  const host = await mount({
    'GET /api/computer': status({
      platform: 'darwin/arm64', installedVersion: '0.5.2', enabled: true,
      runtime: { connected: true, tools: 7 },
      readiness: { checked: true, ready: true, text: 'Accessibility: not granted' },
    }),
    'POST /api/computer/permissions': { checked: true, ready: true, text: 'Accessibility: granted' },
  });
  await until(() => text().includes('Accessibility: not granted'), 'the readiness text never rendered');
  const req = button('Request permissions');
  assert.ok(req, 'the Request permissions button is missing');
  req.click();
  await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/computer/permissions'), 'the permissions POST never fired');
  await until(() => text().includes('Accessibility: granted'), 'the answer never replaced the readiness text');
  unmount(host);
});

test('the master switch and pace write their settings leaves', async () => {
  const host = await mount({
    'GET /api/computer': status({ installedVersion: '0.5.2', enabled: false, pace: 'natural' }),
    'PATCH /api/settings': {},
  });
  await until(() => button('Control this computer'), 'the master switch never rendered');
  button('Control this computer').click();
  await until(() => calls.some((c) => c.method === 'PATCH' && c.url === '/api/settings'), 'the enabled PATCH never fired');
  assert.deepEqual(calls.find((c) => c.url === '/api/settings').body, { values: { 'computer.enabled': true } },
    'the switch did not write computer.enabled');
  // A slim-select pick reports through the same afterChange the real one fires.
  const select = doc.querySelector('select[aria-label="Pace"]');
  assert.ok(select?._slim, 'the Pace select never mounted its picker');
  select._slim.events.afterChange([{ value: 'fast' }]);
  await until(() => calls.filter((c) => c.url === '/api/settings').length === 2, 'the pace PATCH never fired');
  assert.deepEqual(calls.filter((c) => c.url === '/api/settings')[1].body, { values: { 'computer.pace': 'fast' } },
    'the pace pick did not write computer.pace');
  unmount(host);
});

test('a load error shows the error and Retry re-requests', async () => {
  // A read the previous test left in flight lands on the old snapshot;
  // let it finish first or its data would suppress this first-load error.
  await sleep(50);
  computer.resetComputer();
  mockApi({ 'GET /api/computer': [500, { code: 'http_500', detail: 'disk on fire' }] });
  calls.length = 0;
  doc.body.textContent = '';
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Computer} /><${ConfirmHost} />`, host);
  await until(() => text().includes('Could not load computer use'), 'the load error never rendered');
  assert.ok(text().includes('disk on fire'), 'the error detail never rendered');
  mockApi({ 'GET /api/computer': status() });
  const retry = button('Retry');
  assert.ok(retry, 'the Retry button is missing');
  retry.click();
  await until(() => computer.computerSnapshot().status === 'ready', 'Retry never reloaded the status');
  await until(() => text().includes('Not installed'), 'the tile never rendered after retry');
  unmount(host);
});

test('Remove asks the confirmation, then DELETEs and re-reads the status', async () => {
  let current = status({ installedVersion: '0.5.2' });
  const host = await mount({
    'GET /api/computer': () => current,
    'DELETE /api/computer': () => { current = status(); return [204, null]; },
  });
  await until(() => text().includes('Installed — version 0.5.2'), 'the installed detail never rendered');
  button('Remove Optimus').click();
  await until(() => text().includes('Threads lose computer use until you install it again.'), 'the confirmation never opened');
  assert.equal(calls.some((c) => c.method === 'DELETE'), false, 'nothing is deleted before the owner confirms');
  const dialog = doc.querySelector('dialog');
  assert.ok(dialog, 'the confirmation is not a dialog');
  assert.ok(dialog.textContent.includes('Remove Optimus?'), 'the confirmation lost its title');
  assert.ok([...dialog.querySelectorAll('button')].some((el) => el.textContent.trim() === 'Cancel'), 'the confirmation lost its Cancel button');
  const removeBtn = [...dialog.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Remove');
  assert.ok(removeBtn, 'the confirmation lost its Remove button');
  removeBtn.click();
  await until(() => calls.some((c) => c.method === 'DELETE' && c.url === '/api/computer'), 'the DELETE never fired');
  await until(() => text().includes('Not installed'), 'the status never re-read after remove');
  unmount(host);
});
