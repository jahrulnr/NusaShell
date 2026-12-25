// Ticket #390: the edit dialog's Updates section reads the server's update
// state for one agent, polls while the server is still working, and offers
// Update only when the server says a newer version exists. Every route
// here is a stub.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { afterEach, beforeEach, mock, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
// agents.js pulls the Markdown renderer through chat.js; patch before load.
const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { dismissToast, state } = await import('../lib/store.js');
const { Agents } = await import('../components/agents.js');

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const section = () => doc.querySelector('[data-agent-update]');
const button = (root, text) => [...(root || doc).querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const updateCalls = (method, id = 'claude') => calls.filter((c) => c.url === `/api/agents/${id}/update` && c.method === method);

const AGENT = { id: 'claude', name: 'Claude', command: 'claude-agent', args: [], policy: 'ask' };
const OTHER = { id: 'other', name: 'Other', command: 'other-acp', args: [], policy: 'ask' };
const STATUS = { state: 'stopped', logs: [], authMethods: [], authNeeded: false, canLogout: false };
const updateDoc = (state, over = {}) => ({ state, installedVersion: '', latestVersion: '', message: '', progress: null, elapsedSeconds: 0, ...over });

let host;
const mount = (arg = 'claude') => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Agents} arg=${arg} />`, host);
  return host;
};
const unmount = () => {
  if (host) { render(null, host); host.remove(); host = null; }
  doc.body.textContent = '';
};

// Update routes must precede 'GET /api/agents' — mockApi matches by prefix.
const stub = (update, extra = {}, id = 'claude') => mockApi({
  [`GET /api/agents/${id}/update`]: update,
  [`GET /api/agents/${id}/status`]: STATUS,
  'GET /api/agents/detect': [],
  'GET /api/agents': [AGENT, OTHER],
  ...extra,
});

beforeEach(() => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  state.agents = { items: [AGENT, OTHER], status: 'ready', error: null };
  state.route = { view: 'settings', section: 'agents', arg: 'claude' };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

afterEach(() => {
  unmount();
  mock.timers.reset();
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

test('the new-agent dialog never asks for update status', async () => {
  stub(updateDoc('current'));
  mount('new');
  await sleep(30);
  assert.equal(section(), null, 'the Updates section showed on the new-agent dialog');
  assert.equal(updateCalls('GET').length + updateCalls('POST').length, 0, 'the new-agent dialog called the update API');
});

test('the edit dialog reads update status on open, once', async () => {
  stub(updateDoc('current', { installedVersion: '1.0.0', latestVersion: '1.0.0' }));
  mount();
  await until(() => section()?.textContent.includes('Up to date'), 'the status text never showed');
  assert.equal(updateCalls('GET').length, 1, 'the open read fired more than once');
  assert.equal(updateCalls('POST').length, 0);
});

test('available shows both versions, the server message, and Update', async () => {
  stub(updateDoc('available', { installedVersion: '1.2.3', latestVersion: '4.5.6', message: 'A newer release is ready.' }));
  mount();
  await until(() => section()?.textContent.includes('Update available'), 'the available text never showed');
  const sec = section();
  assert.ok(sec.textContent.includes('Installed: 1.2.3'), 'the installed version is missing');
  assert.ok(sec.textContent.includes('Latest: 4.5.6'), 'the latest version is missing');
  assert.ok(sec.textContent.includes('A newer release is ready.'), 'the server message is missing');
  assert.ok(button(sec, 'Update'), 'the Update button is missing');
});

// Fake timers must be on before mount — Preact flushes effects through a
// setTimeout fallback — then one tick lets the mount effects run.
const flushMount = async () => { await sleep(30); mock.timers.tick(1); };

test('Update posts once, waiting is not success, and polling reaches updated', async () => {
  mock.timers.enable({ apis: ['setTimeout'] });
  try {
    const gets = [
      updateDoc('available', { installedVersion: '1.0.0', latestVersion: '2.0.0' }),
      updateDoc('updating', { installedVersion: '1.0.0', latestVersion: '2.0.0' }),
      updateDoc('updated', { installedVersion: '2.0.0', latestVersion: '2.0.0' }),
    ];
    stub(() => gets.length ? gets.shift() : updateDoc('updated', { installedVersion: '2.0.0', latestVersion: '2.0.0' }), {
      'POST /api/agents/claude/update': [202, updateDoc('waiting', { installedVersion: '1.0.0', latestVersion: '2.0.0' })],
    });
    mount();
    await flushMount();
    await until(() => button(section(), 'Update'), 'Update never showed');
    const update = button(section(), 'Update');
    update.click();
    update.click(); // a second click before the first answer must not post again
    await until(() => section().textContent.includes('Waiting for the agent to finish…'), 'the accepted state never showed');
    assert.equal(updateCalls('POST').length, 1, 'one gesture produced more than one POST');
    assert.equal(section().textContent.includes('Updated'), false, 'waiting was presented as done');
    mock.timers.tick(2000);
    await until(() => section().textContent.includes('Updating…'), 'the updating poll never landed');
    mock.timers.tick(2000);
    await until(() => section().textContent.includes('Updated'), 'the final state never showed');
    mock.timers.tick(10000);
    await sleep(10);
    assert.equal(updateCalls('GET').length, 3, 'a terminal state kept polling');
    assert.equal(updateCalls('POST').length, 1);
  } finally { mock.timers.reset(); }
});

test('unknown offers no Update', async () => {
  stub(updateDoc('unknown'));
  mount();
  await until(() => section()?.textContent.includes('Update status unavailable.'), 'the unknown text never showed');
  assert.equal(button(section(), 'Update'), undefined, 'Update was offered for an unknown state');
  assert.ok(button(section(), 'Check status'), 'an unknown state offered no way to read again');
});

test('a failed first read says so and Check status only reads', async () => {
  let gets = 0;
  stub(() => { gets += 1; return gets === 1 ? [500, { code: 'internal', detail: 'down' }] : updateDoc('current', { installedVersion: '1.0.0', latestVersion: '1.0.0' }); });
  mount();
  await until(() => section()?.textContent.includes('Could not load update status.'), 'the read failure never showed');
  button(section(), 'Check status').click();
  await until(() => section().textContent.includes('Up to date'), 'the re-read never landed');
  assert.equal(updateCalls('GET').length, 2, 'Check status did not issue exactly one more read');
  assert.equal(updateCalls('POST').length, 0, 'Check status posted');
});

test('a 404 on the first read shows the load error', async () => {
  stub([404, { code: 'not_found', detail: 'no such agent' }]);
  mount();
  await until(() => section()?.textContent.includes('Could not load update status.'), 'the read failure never showed');
  const sec = section();
  assert.ok(sec, 'the Updates section hid on a 404');
  assert.equal(button(sec, 'Update'), undefined, 'Update was offered after a failed read');
  await sleep(50);
  assert.equal(updateCalls('GET').length, 1, 'the section kept reading after the 404');
  assert.equal(updateCalls('POST').length, 0, 'a POST was attempted');
});

test('a failed read mid-update keeps the known versions and keeps polling', async () => {
  mock.timers.enable({ apis: ['setTimeout'] });
  try {
    const gets = [
      updateDoc('updating', { installedVersion: '1.0.0', latestVersion: '2.0.0' }),
      [500, { code: 'internal', detail: 'boom' }],
      updateDoc('updated', { installedVersion: '2.0.0', latestVersion: '2.0.0' }),
    ];
    stub(() => gets.length ? gets.shift() : updateDoc('updated', { installedVersion: '2.0.0', latestVersion: '2.0.0' }));
    mount();
    await flushMount();
    await until(() => section()?.textContent.includes('Updating…'), 'the first read never showed');
    mock.timers.tick(2000);
    await until(() => section()?.textContent.includes('Could not load update status.'), 'the read failure never showed');
    const sec = section();
    assert.ok(sec.textContent.includes('Updating…'), 'the last known state was replaced by the failure');
    assert.ok(sec.textContent.includes('Installed: 1.0.0'), 'the known installed version was lost');
    assert.ok(sec.textContent.includes('Latest: 2.0.0'), 'the known latest version was lost');
    assert.ok(button(sec, 'Check status'), 'a failed read offered no way to read again');
    mock.timers.tick(2000);
    await until(() => section().textContent.includes('Updated'), 'the recovered read never landed');
    assert.equal(updateCalls('GET').length, 3);
  } finally { mock.timers.reset(); }
});

test('a failed update request reports an unknown outcome and never resubmits', async () => {
  stub(updateDoc('available', { installedVersion: '1.0.0', latestVersion: '2.0.0' }), {
    'POST /api/agents/claude/update': [500, { code: 'internal', detail: 'lost' }],
  });
  mount();
  await until(() => button(section(), 'Update'), 'Update never showed');
  button(section(), 'Update').click();
  await until(() => section()?.textContent.includes('Update status is unknown. Check again before retrying.'), 'the unknown-outcome text never showed');
  assert.equal(updateCalls('POST').length, 1);
  assert.ok(section().textContent.includes('Update available'), 'the last known state was replaced by the failure');
  assert.ok(button(section(), 'Check status'), 'the failure offered no way to read again');
  await sleep(50); // a resubmit or a self-started poll would have shown by now
  assert.equal(updateCalls('POST').length, 1, 'the request resubmitted by itself');
  assert.equal(updateCalls('GET').length, 1, 'the failure started polling by itself');
  // Check status is a plain read: it clears the warning and posts nothing.
  button(section(), 'Check status').click();
  await until(() => !section().textContent.includes('Update status is unknown'), 'the re-read never cleared the warning');
  assert.equal(updateCalls('POST').length, 1);
  assert.equal(updateCalls('GET').length, 2);
});

test('a failed update keeps Update disabled until a read resolves it', async () => {
  stub(() => updateDoc('available', { installedVersion: '1.0.0', latestVersion: '2.0.0' }), {
    'POST /api/agents/claude/update': [500, { code: 'internal', detail: 'lost' }],
  });
  mount();
  await until(() => button(section(), 'Update'), 'Update never showed');
  button(section(), 'Update').click();
  await until(() => section()?.textContent.includes('Update status is unknown.'), 'the failure never showed');
  const again = button(section(), 'Update');
  assert.ok(again, 'Update vanished instead of staying put');
  assert.notEqual(again.getAttribute('disabled'), null, 'Update stayed enabled after a failed request');
  again.click();
  await sleep(20);
  assert.equal(updateCalls('POST').length, 1, 'a second POST left before the status was re-read');
  // A successful read of the same state permits an explicit retry.
  button(section(), 'Check status').click();
  await until(() => {
    const b = button(section(), 'Update');
    return b && b.getAttribute('disabled') === null;
  }, 'the re-read never re-enabled Update');
  button(section(), 'Update').click();
  await until(() => updateCalls('POST').length === 2, 'the explicit retry never posted');
});

test('a late answer after close changes nothing', async () => {
  let resolveGet;
  const pending = new Promise((r) => { resolveGet = r; });
  stub(() => pending);
  mount();
  await until(() => updateCalls('GET').length === 1, 'the read never fired');
  unmount();
  resolveGet(updateDoc('available', { installedVersion: '9.9.9', latestVersion: '9.9.9' }));
  await sleep(20);
  assert.equal(section(), null);
  assert.equal(updateCalls('GET').length, 1, 'the closed section kept reading');
});

test("a response for the previous agent never lands on the next", async () => {
  const pending = {};
  mockApi({
    'GET /api/agents/claude/update': (call) => new Promise((r) => { pending[call.url] = r; }),
    'GET /api/agents/other/update': (call) => new Promise((r) => { pending[call.url] = r; }),
    'GET /api/agents/claude/status': STATUS,
    'GET /api/agents/other/status': STATUS,
    'GET /api/agents/detect': [],
    'GET /api/agents': [AGENT, OTHER],
  });
  mount('claude');
  await until(() => pending['/api/agents/claude/update'], 'the first read never fired');
  render(html`<${Agents} arg="other" />`, host);
  await until(() => pending['/api/agents/other/update'], 'the second read never fired');
  // Claude's answer arrives late; it must not touch the other agent's section.
  pending['/api/agents/claude/update'](updateDoc('available', { installedVersion: '1.0.0', latestVersion: '2.0.0' }));
  pending['/api/agents/other/update'](updateDoc('current', { installedVersion: '3.0.0', latestVersion: '3.0.0' }));
  await until(() => section()?.textContent.includes('Up to date'), 'the second status never showed');
  assert.equal(section().textContent.includes('Update available'), false, "the previous agent's answer leaked");
  assert.equal(section().textContent.includes('Installed: 1.0.0'), false, "the previous agent's versions leaked");
  assert.ok(section().textContent.includes('Installed: 3.0.0'), 'the open agent’s own versions are missing');
});

test('unchecked shows its status, message, and Update — never Up to date, no polling', async () => {
  mock.timers.enable({ apis: ['setTimeout'] });
  try {
    stub(updateDoc('unchecked', {
      installedVersion: '1.0.0',
      message: "Update runs the agent's own updater, which installs a newer version if there is one.",
    }));
    mount();
    await flushMount();
    await until(() => section()?.textContent.includes('Newer version not checked'), 'the unchecked text never showed');
    const sec = section();
    assert.ok(sec.textContent.includes('Installed: 1.0.0'), 'the installed version is missing');
    assert.ok(sec.textContent.includes("Update runs the agent's own updater"), 'the server message is missing');
    assert.ok(button(sec, 'Update'), 'the Update button is missing');
    assert.equal(sec.textContent.includes('Up to date'), false, 'unchecked was presented as up to date');
    assert.equal(button(sec, 'Check status'), undefined, 'unchecked offered Check status');
    mock.timers.tick(10000);
    await sleep(10);
    assert.equal(updateCalls('GET').length, 1, 'unchecked kept polling');
    assert.equal(updateCalls('POST').length, 0);
  } finally { mock.timers.reset(); }
});

test('Update from unchecked posts once, and current after the run shows Up to date', async () => {
  mock.timers.enable({ apis: ['setTimeout'] });
  try {
    const gets = [
      updateDoc('unchecked', { installedVersion: '1.0.0' }),
      updateDoc('current', { installedVersion: '1.0.0' }),
    ];
    stub(() => gets.length ? gets.shift() : updateDoc('current', { installedVersion: '1.0.0' }), {
      'POST /api/agents/claude/update': [202, updateDoc('waiting', { installedVersion: '1.0.0' })],
    });
    mount();
    await flushMount();
    await until(() => button(section(), 'Update'), 'Update never showed');
    const update = button(section(), 'Update');
    update.click();
    update.click(); // a second click before the first answer must not post again
    await until(() => section().textContent.includes('Waiting for the agent to finish…'), 'the accepted state never showed');
    assert.equal(updateCalls('POST').length, 1, 'one gesture produced more than one POST');
    mock.timers.tick(2000);
    await until(() => section().textContent.includes('Up to date'), 'the current state never showed');
    assert.equal(updateCalls('POST').length, 1);
  } finally { mock.timers.reset(); }
});

test('updating shows the reported progress and elapsed minutes, and keeps polling', async () => {
  mock.timers.enable({ apis: ['setTimeout'] });
  try {
    const docs = [
      updateDoc('updating', { message: 'The download can take several minutes. You can close this window.' }),
      updateDoc('updating', { progress: 34, elapsedSeconds: 30 }),
      updateDoc('updating', { progress: 34, elapsedSeconds: 125 }),
      updateDoc('updating', { elapsedSeconds: 125 }),
    ];
    stub(() => docs.length ? docs.shift() : updateDoc('updating', { elapsedSeconds: 200 }));
    mount();
    await flushMount();
    const statusEl = () => {
      const sec = section();
      return sec ? [...sec.querySelectorAll('span')].find((s) => s.textContent.startsWith('Updating')) : undefined;
    };
    await until(() => statusEl()?.textContent === 'Updating…', 'the plain updating text never showed');
    mock.timers.tick(2000);
    await until(() => statusEl()?.textContent === 'Updating… 34%', 'the progress never showed');
    mock.timers.tick(2000);
    await until(() => statusEl()?.textContent === 'Updating… 34% · 2 min', 'progress with minutes never showed');
    mock.timers.tick(2000);
    await until(() => statusEl()?.textContent === 'Updating… · 2 min', 'minutes without progress never showed');
    // The state is still updating, so the section keeps reading.
    mock.timers.tick(2000);
    await until(() => updateCalls('GET').length === 5, 'polling stopped while updating');
    assert.equal(updateCalls('POST').length, 0);
  } finally { mock.timers.reset(); }
});

test('polling never has two reads outstanding, and a terminal state stops it', async () => {
  mock.timers.enable({ apis: ['setTimeout'] });
  try {
    const gate = [];
    stub(() => new Promise((r) => gate.push(r)));
    mount();
    await flushMount();
    await until(() => updateCalls('GET').length === 1, 'the first read never fired');
    mock.timers.tick(6000);
    await sleep(10);
    assert.equal(updateCalls('GET').length, 1, 'a poll fired while a read was still out');
    gate.shift()(updateDoc('checking'));
    await sleep(10);
    mock.timers.tick(2000);
    await until(() => gate.length === 1, 'the next poll never fired');
    assert.equal(updateCalls('GET').length, 2);
    mock.timers.tick(6000);
    await sleep(10);
    assert.equal(updateCalls('GET').length, 2, 'a second read overlapped the first');
    gate.shift()(updateDoc('current', { installedVersion: '1.0.0', latestVersion: '1.0.0' }));
    await sleep(10);
    mock.timers.tick(10000);
    await sleep(10);
    assert.equal(updateCalls('GET').length, 2, 'a terminal state kept polling');
  } finally { mock.timers.reset(); }
});
