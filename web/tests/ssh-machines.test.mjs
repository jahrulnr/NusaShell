// #441 chapter F: SSH machines. The settings page's add → check →
// unknown host → trust → ready flow and its freshness/409 rules; the
// composer's "Runs on" pick and the environment fields turn.send carries;
// the removed-machine block; the remote pane tabs; and placeParams.
import { calls, mockApi, sleep, sockets } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state, emit } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { resourceChanged } from '../lib/freshness.js';
import { SSHMachines } from '../components/sshmachines.js';
import { RunsOnField, MachineFolderField, ModelPicker, WorkspaceBody } from '../components/pickers.js';
import { Composer } from '../components/composer.js';
import { paneTabs } from '../components/sidepane.js';
import { placeParams, remotePlace } from '../lib/place.js';

let ws;

const T1 = { id: 't1', name: 'Build box', host: '192.168.1.20', port: 22, username: 'deploy',
  identityFile: '', knownHostsFile: '', workspace: '/srv/app',
  createdAt: '2025-01-01T00:00:00Z', updatedAt: 'v1' };
const T2 = { id: 't2', name: 'Alpine', host: '192.168.1.21', port: 2222, username: 'deploy',
  identityFile: '', knownHostsFile: '', workspace: '',
  createdAt: '2025-01-01T00:00:00Z', updatedAt: 'v1' };

const UNKNOWN = { state: 'unknown_host', hostKey: { type: 'ssh-ed25519', fingerprint: 'SHA256:abc123' } };
const READY = { state: 'ready', system: 'Linux x86_64', home: '/home/deploy' };

// Routes every test shares. Tests that need a different answer call
// mockApi again with their own keys first — routes match by path prefix
// in key order, so the specific check/trust paths precede the bare
// collection path.
const BASE = {
  'GET /api/providers': { data: [] },
  'GET /api/agents': { data: [] },
  'GET /api/commands': { data: [] },
  'GET /api/references': { items: [], truncated: false },
  'GET /api/context': { estimate: 0, total: 0 },
  'GET /api/approval-rules': { data: [] },
  'GET /api/fs/browse': { path: '/', parent: '', roots: [], truncated: false, entries: [] },
};

before(() => {
  mockApi(BASE);
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.agentModels = {};
  state.agents = { items: [], status: 'ready', error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.fusions = { items: [], status: 'ready', error: null };
  state.personas = { items: [], status: 'ready', error: null };
  state.projects = { items: [] };
  state.sshTargets = { items: [], status: 'ready', error: null };
  state.prefs = {};
  state.threadDefault = null;
  state.newProjectId = '';
  state.route = { view: 'home', id: '' };
  calls.length = 0;
  ws.sent.length = 0;
  chat.navigate('#/');
});

const until = async (ok, message, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const type = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };
const buttonByText = (root, text) => [...root.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const getCount = (method, path) => calls.filter((c) => c.method === method && c.url.startsWith(path)).length;

let host = null;
const mount = (node) => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};
const unmount = () => { if (host) { render(null, host); host.remove(); host = null; } };

// ---------- settings page ----------

test('add → check → unknown host → trust → ready', async () => {
  const items = [];
  let checkAnswer = UNKNOWN;
  const trusted = [];
  mockApi({
    ...BASE,
    'GET /api/ssh-targets': () => ({ items }),
    'POST /api/ssh-targets/t1/check': () => checkAnswer,
    'POST /api/ssh-targets/t1/trust': (call) => {
      trusted.push(call.body.fingerprint);
      checkAnswer = READY;
      return checkAnswer;
    },
    'POST /api/ssh-targets': (call) => {
      const t = { ...T1, ...call.body, id: 't1', createdAt: 'x', updatedAt: 'v1' };
      items.push(t);
      return [201, t];
    },
  });
  mount(html`<${SSHMachines} />`);
  await until(() => host.textContent.includes('No machines yet'), 'the empty state never showed');

  buttonByText(host, 'Add machine').click();
  await until(() => host.querySelector('input[id="ssh-name"]'), 'the add dialog never opened');
  type(host.querySelector('input[id="ssh-name"]'), 'Build box');
  type(host.querySelector('input[id="ssh-host"]'), '192.168.1.20');
  type(host.querySelector('input[id="ssh-user"]'), 'deploy');
  await sleep(20);
  host.querySelector('form[id="ssh-machine-form"]').dispatchEvent(new Ev('submit', { bubbles: true }));

  // The form closes onto the new row, and its first check runs at once.
  await until(() => host.textContent.includes('Build box'), 'the new row never appeared');
  await until(() => host.textContent.includes('First connection'), 'the unknown-host block never showed');
  assert.ok(host.textContent.includes('SHA256:abc123'), 'the fingerprint never showed');
  assert.equal(getCount('POST', '/api/ssh-targets/t1/check'), 1, 'the first check never ran');

  buttonByText(host, 'Trust this key').click();
  await until(() => host.textContent.includes('Linux x86_64'), 'the ready answer never showed');
  assert.deepEqual(trusted, ['SHA256:abc123'], 'trust did not post the shown fingerprint');
  assert.equal(getCount('POST', '/api/ssh-targets/t1/trust'), 1);
  unmount();
});

const signInWith = (value) => host.querySelector('select[aria-label="Sign in with"]')._slim.events.afterChange([{ value }]);
const submit = () => host.querySelector('form[id="ssh-machine-form"]').dispatchEvent(new Ev('submit', { bubbles: true }));

test('a new machine sends only the fields of the way it signs in', async () => {
  const posts = [];
  mockApi({
    ...BASE,
    'GET /api/ssh-targets': { items: [] },
    'POST /api/ssh-targets': (call) => { posts.push(call.body); return [400, { code: 'invalid', detail: 'unusable key' }]; },
  });
  mount(html`<${SSHMachines} />`);
  await until(() => host.textContent.includes('No machines yet'), 'the empty state never showed');
  buttonByText(host, 'Add machine').click();
  await until(() => host.querySelector('input[id="ssh-name"]'), 'the add dialog never opened');
  for (const [id, value] of [['ssh-name', 'Box'], ['ssh-host', 'h'], ['ssh-user', 'u']]) type(host.querySelector(`[id="${id}"]`), value);
  type(host.querySelector('[id="ssh-key"]'), '~/.ssh/id_ed25519');

  signInWith('password');
  await until(() => host.querySelector('[id="ssh-password"]'), 'the password field never showed');
  assert.equal(host.querySelector('[id="ssh-key"]'), null, 'the key file stayed with a password');
  assert.equal(host.querySelector('[id="ssh-password"]').getAttribute('type'), 'password');
  submit();
  await sleep(30);
  assert.equal(posts.length, 0, 'saved without a password');
  type(host.querySelector('[id="ssh-password"]'), 'p1');
  await sleep(20);
  submit();
  await until(() => posts.length === 1, 'the password machine never posted');
  assert.equal(posts[0].auth, 'password');
  assert.equal(posts[0].password, 'p1');
  assert.equal(posts[0].identityFile, '');
  assert.equal('privateKey' in posts[0], false);

  await until(() => host.textContent.includes('unusable key'), 'the refusal never showed');
  signInWith('private_key');
  await until(() => host.querySelector('[id="ssh-private-key"]'), 'the key field never showed');
  type(host.querySelector('[id="ssh-private-key"]'), 'KEY');
  type(host.querySelector('[id="ssh-passphrase"]'), 'open');
  await sleep(20);
  submit();
  await until(() => posts.length === 2, 'the key machine never posted');
  assert.deepEqual([posts[1].auth, posts[1].privateKey, posts[1].passphrase], ['private_key', 'KEY', 'open']);
  assert.equal('password' in posts[1], false, 'the typed password went with a key');
  unmount();
});

test('editing a machine with a stored password saves without typing it again', async () => {
  const puts = [];
  const items = [{ ...T1, auth: 'password' }];
  mockApi({
    ...BASE,
    'GET /api/ssh-targets': () => ({ items }),
    'PUT /api/ssh-targets/t1': (call) => { puts.push(call.body); return items[0]; },
  });
  mount(html`<${SSHMachines} />`);
  await until(() => host.textContent.includes('Build box'), 'the row never loaded');
  buttonByText(host, 'Edit').click();
  await until(() => host.querySelector('[id="ssh-password"]'), 'the edit dialog never showed the password field');
  assert.equal(host.querySelector('[id="ssh-password"]').value || '', '');
  assert.ok(host.querySelector('[id="ssh-password"]').getAttribute('placeholder').startsWith('Saved'));
  submit();
  await until(() => puts.length === 1, 'the edit never saved');
  assert.deepEqual([puts[0].auth, puts[0].password], ['password', '']);
  unmount();
});

test('a changed host shows the bad state and never a Trust button', async () => {
  mockApi({
    ...BASE,
    'GET /api/ssh-targets': { items: [T1] },
    'POST /api/ssh-targets/t1/check': { state: 'changed_host', message: 'The machine answers with another key than the known one.' },
  });
  mount(html`<${SSHMachines} />`);
  await until(() => host.textContent.includes('Build box'), 'the row never loaded');
  buttonByText(host, 'Check').click();
  await until(() => host.textContent.includes('another key'), 'the changed-host message never showed');
  assert.ok(host.textContent.includes('Changed host'), 'the changed-host badge never showed');
  assert.equal(buttonByText(host, 'Trust this key'), undefined, 'a changed host offered Trust');
  unmount();
});

test('a notice adds a row while the add form stays open with its typed text', async () => {
  const items = [];
  mockApi({ ...BASE, 'GET /api/ssh-targets': () => ({ items }) });
  mount(html`<${SSHMachines} />`);
  await until(() => host.textContent.includes('No machines yet'), 'the empty state never showed');
  buttonByText(host, 'Add machine').click();
  await until(() => host.querySelector('input[id="ssh-name"]'), 'the add dialog never opened');
  type(host.querySelector('input[id="ssh-name"]'), 'Typed name');
  await sleep(20);

  items.push({ ...T2, id: 't9', name: 'Elsewhere' });
  resourceChanged({ kind: 'ssh-target' });
  await until(() => host.textContent.includes('Elsewhere'), 'the notice never added the row');
  assert.ok(host.querySelector('input[id="ssh-name"]'), 'the open form was reset by the notice');
  assert.equal(host.querySelector('input[id="ssh-name"]').value, 'Typed name', 'the typed name was lost');
  unmount();
});

test('a 409 on edit keeps the typed text and the next save lands on the fresh version', async () => {
  const items = [{ ...T1 }];
  const puts = [];
  mockApi({
    ...BASE,
    'GET /api/ssh-targets': () => ({ items }),
    'PUT /api/ssh-targets/t1': (call) => {
      puts.push(call.body.updatedAt);
      if (puts.length === 1) {
        // The other window's write is what the 409 reports: the list the
        // dialog re-reads now carries it.
        items[0] = { ...items[0], name: 'Elsewhere', updatedAt: 'v2' };
        return [409, { code: 'conflict', detail: 'changed elsewhere' }];
      }
      items[0] = { ...items[0], name: call.body.name, updatedAt: 'v3' };
      return items[0];
    },
  });
  mount(html`<${SSHMachines} />`);
  await until(() => host.textContent.includes('Build box'), 'the row never loaded');
  buttonByText(host, 'Edit').click();
  await until(() => host.querySelector('input[id="ssh-name"]'), 'the edit dialog never opened');
  type(host.querySelector('input[id="ssh-name"]'), 'Renamed box');
  await sleep(20);
  host.querySelector('form[id="ssh-machine-form"]').dispatchEvent(new Ev('submit', { bubbles: true }));

  await until(() => puts.length === 1 && host.querySelector('input[id="ssh-name"]')?.value === 'Renamed box',
    'the 409 never kept the typed text');
  await sleep(50);
  host.querySelector('form[id="ssh-machine-form"]').dispatchEvent(new Ev('submit', { bubbles: true }));
  await sleep(20);
  await until(() => puts.length === 2, 'the second save never fired');
  assert.equal(puts[1], 'v2', 'the retry did not carry the fresh version');
  unmount();
});

// ---------- "Runs on" pick ----------

const room = () => chat.room('c_env');

const pickRunsOn = async (r, value) => {
  const h = mount(html`<${RunsOnField} room=${r} />`);
  await until(() => h.querySelector('select')?._slim, 'the Runs on select never mounted');
  h.querySelector('select')._slim.events.afterChange([{ value }]);
  unmount();
};

test('picking a machine sets environment + target and clears the workspace', async () => {
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  const r = room();
  r.info = { runtime: 'harness', providerId: 'p', modelId: 'm', workspace: '/srv/local', environment: 'local' };
  r.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'default', upstream: '', workspace: '/srv/local' };
  await pickRunsOn(r, 't1');
  assert.equal(r.sel.environment, 'ssh');
  assert.equal(r.sel.environmentTargetId, 't1');
  assert.equal(r.sel.workspace, '', 'the old workspace was not cleared');
});

test('picking This computer on a local room reverts the pick and keeps the folder', async () => {
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  const r = room();
  r.info = { runtime: 'harness', providerId: 'p', modelId: 'm', workspace: '/srv/local', environment: 'local' };
  r.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'default', upstream: '', workspace: '/srv/local' };
  await pickRunsOn(r, 't1');
  await pickRunsOn(r, '');
  assert.equal(r.sel.environment, 'local');
  assert.equal(r.sel.environmentTargetId, '');
  assert.equal(r.sel.workspace, undefined, 'the local folder should fall back to the room');
  assert.equal(chat.selection(r).workspace, '/srv/local');
});

test('picking This computer on an ssh room clears to the local default', async () => {
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  const r = room();
  r.info = { runtime: 'harness', providerId: 'p', modelId: 'm', workspace: '/srv/app', environment: 'ssh', environmentTargetId: 't1' };
  r.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'default', upstream: '', environment: 'ssh', environmentTargetId: 't1' };
  await pickRunsOn(r, '');
  assert.equal(r.sel.environment, 'local');
  assert.equal(r.sel.workspace, '');
});

const wbRoom = (sel = {}, info = {}) => ({
  id: 'c_wb',
  sel: { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'default', upstream: '', workspace: '/ws', ...sel },
  info: { runtime: 'harness', providerId: 'p', modelId: 'm', workspace: '/ws', ...info },
  agentOptions: { status: 'idle', list: [], report: 'ready', error: null, at: 0, key: '', failures: 0, toastId: null },
  catalog: { status: 'idle', items: [], error: null }, catalogAt: 0,
  ctx: {},
});

const runsOnSelect = (h) => [...h.querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === 'Runs on') || null;

test('WorkspaceBody offers Runs on only when a machine exists or the room is bound', async () => {
  state.sshTargets = { items: [], status: 'ready', error: null };
  let h = mount(html`<${WorkspaceBody} room=${wbRoom()} onDone=${() => {}} />`);
  await sleep(40);
  assert.equal(runsOnSelect(h), null, 'Runs on showed with no machines');
  unmount();

  state.sshTargets = { items: [T1], status: 'ready', error: null };
  h = mount(html`<${WorkspaceBody} room=${wbRoom()} onDone=${() => {}} />`);
  await until(() => runsOnSelect(h), 'Runs on never showed with a machine');
  unmount();

  // Studio and resident rooms run on this computer only — no select.
  for (const [props, info] of [[{ studio: 'image' }, {}], [{}, { resident: true }]]) {
    h = mount(html`<${WorkspaceBody} room=${wbRoom({}, info)} onDone=${() => {}} ...${props} />`);
    await sleep(40);
    assert.equal(runsOnSelect(h), null, `Runs on showed for ${JSON.stringify(props)}${JSON.stringify(info)}`);
    unmount();
  }
});

test('an agent-bound room disables the machines with the reason', async () => {
  state.sshTargets = { items: [T1, T2], status: 'ready', error: null };
  const r = wbRoom({ runtime: 'agent', agentId: 'devin', providerId: '', modelId: '' },
    { runtime: 'agent', agentId: 'devin' });
  const h = mount(html`<${RunsOnField} room=${r} />`);
  await until(() => h.querySelector('select')?._slim, 'the select never mounted');
  const data = h.querySelector('select')._slim.data;
  const machineRows = data.filter((o) => o.value === 't1' || o.value === 't2');
  assert.equal(machineRows.length, 2);
  assert.ok(machineRows.every((o) => o.disabled === true), 'machine rows stayed enabled for an agent');
  assert.ok(h.textContent.includes('Agents run on this computer only'), 'the reason never showed');
  unmount();
});

// ---------- turn.send fields ----------

const sendRoom = (selExtra = {}, infoExtra = {}) => {
  const r = chat.room('c_send');
  r.info = { id: 'c_send', title: 'T', runtime: 'harness', providerId: 'p', modelId: 'm',
    workspace: '/srv/local', environment: 'local', ...infoExtra };
  r.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'default', upstream: '',
    workspace: '/srv/local', ...selExtra };
  return r;
};
const lastTurn = () => ws.sent.filter((c) => c.type === 'turn.send').at(-1);

test('a machine pick sends environment + target and never the old workspace', async () => {
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  const r = sendRoom();
  await pickRunsOn(r, 't1');
  assert.equal(chat.submit(r, 'hello'), true);
  const p = lastTurn().payload;
  assert.equal(p.environment, 'ssh');
  assert.equal(p.environmentTargetId, 't1');
  assert.notEqual(p.workspace, '/srv/local', 'the old workspace rode the send');
});

test('back to This computer on an ssh room sends environment: local and no target', async () => {
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  const r = sendRoom(
    { environment: 'ssh', environmentTargetId: 't1', workspace: '' },
    { environment: 'ssh', environmentTargetId: 't1', workspace: '/srv/app' });
  await pickRunsOn(r, '');
  assert.equal(chat.submit(r, 'hello'), true);
  const p = lastTurn().payload;
  assert.equal(p.environment, 'local');
  assert.equal('environmentTargetId' in p, false, 'a target rode a non-ssh send');
});

test('an unchanged binding sends neither environment field', async () => {
  const r = sendRoom(
    { environment: 'ssh', environmentTargetId: 't1' },
    { environment: 'ssh', environmentTargetId: 't1', workspace: '/srv/app' });
  r.sel.workspace = '/srv/app';
  assert.equal(chat.submit(r, 'hello'), true);
  const p = lastTurn().payload;
  assert.equal('environment' in p, false);
  assert.equal('environmentTargetId' in p, false);
});

test('a draft on a machine sends the pair and placeParams names the target', async () => {
  state.providers = { items: [{ id: 'p', name: 'P', broken: false,
    models: [{ id: 'm', name: 'm', listed: true }] }], status: 'ready', error: null };
  const home = chat.freshRoom();
  home.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'default', upstream: '',
    environment: 'ssh', environmentTargetId: 't1', workspace: '/srv/app' };
  assert.deepEqual(placeParams(home), { workspace: '/srv/app', environmentTargetId: 't1' });
  assert.equal(chat.submit(home, 'hello'), true);
  const p = lastTurn().payload;
  assert.equal(p.environment, 'ssh');
  assert.equal(p.environmentTargetId, 't1');
});

test('agent, studio, and resident rooms never send environment fields', async () => {
  const agent = sendRoom({ runtime: 'agent', agentId: 'devin', providerId: '', modelId: '',
    environment: 'ssh', environmentTargetId: 't1' }, { runtime: 'agent', agentId: 'devin' });
  assert.equal(chat.submit(agent, 'hello'), true);
  let p = lastTurn().payload;
  assert.equal('environment' in p, false, 'an agent room sent environment');
  assert.equal('environmentTargetId' in p, false);

  const boss = sendRoom({ environment: 'ssh', environmentTargetId: 't1' }, { resident: true });
  boss.id = 'boss';
  assert.equal(chat.submit(boss, 'hello'), true);
  p = lastTurn().payload;
  assert.equal('environment' in p, false, 'the resident room sent environment');
});

test('a staged move back to this computer rides the send under an agent pick', async () => {
  // #480 fix: an ssh-bound room whose owner staged "This computer" plus an
  // agent (or agent fusion) before the next send — the move back is a real
  // pick and must reach the wire, or the server keeps ssh and refuses.
  state.agents = { items: [{ id: 'devin', name: 'Devin' }], status: 'ready', error: null };
  state.fusions = { items: [{ id: 'fus_a', name: 'A',
    lead: { agentId: 'devin', modelId: 'dm' }, sidekick: { providerId: 'or', modelId: 'm2' } }], status: 'ready', error: null };
  const agent = sendRoom(
    { runtime: 'agent', agentId: 'devin', providerId: '', modelId: '', environment: 'local', environmentTargetId: '' },
    { environment: 'ssh', environmentTargetId: 't1', workspace: '/srv/app' });
  assert.equal(chat.submit(agent, 'hello'), true);
  let p = lastTurn().payload;
  assert.equal(p.environment, 'local', 'the move back to this computer stayed off the wire');
  assert.equal('environmentTargetId' in p, false, 'a target rode a local send');
  assert.equal(p.agentId, 'devin');

  const fus = chat.room('c_send_fus');
  fus.info = { id: 'c_send_fus', title: 'T', runtime: 'harness', providerId: 'p', modelId: 'm',
    workspace: '/srv/app', environment: 'ssh', environmentTargetId: 't1' };
  fus.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'default', upstream: '',
    environment: 'local', environmentTargetId: '', workspace: '', fusionId: 'fus_a' };
  assert.equal(chat.submit(fus, 'hello'), true);
  p = lastTurn().payload;
  assert.equal(p.environment, 'local', 'the fusion room kept its machine');
  assert.equal('environmentTargetId' in p, false, 'a target rode a local send');
});

// ---------- machine folder field ----------

test('the machine folder field refuses a relative path and applies a full one', async () => {
  const r = room();
  r.info = { runtime: 'harness', providerId: 'p', modelId: 'm', environment: 'ssh', environmentTargetId: 't1', workspace: '' };
  r.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', environment: 'ssh', environmentTargetId: 't1', workspace: '' };
  const h = mount(html`<${MachineFolderField} room=${r} machine=${T1} onDone=${() => {}} />`);
  await until(() => h.querySelector('input'), 'the folder field never mounted');
  const input = h.querySelector('input');
  type(input, 'srv/app');
  await sleep(20);
  buttonByText(h, 'Use this folder').click();
  await until(() => h.textContent.includes('Type a full path'), 'the refusal never showed');
  assert.equal(r.sel.workspace, '', 'a refused path was applied');

  type(input, '/data/work');
  await sleep(20);
  buttonByText(h, 'Use this folder').click();
  await until(() => r.sel.workspace === '/data/work', 'the full path never applied');
  unmount();
});

test('an empty machine folder applies the machine\'s own folder', async () => {
  const r = room();
  r.info = { runtime: 'harness', providerId: 'p', modelId: 'm', environment: 'ssh', environmentTargetId: 't1', workspace: '' };
  r.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', environment: 'ssh', environmentTargetId: 't1', workspace: '' };
  const h = mount(html`<${MachineFolderField} room=${r} machine=${T1} onDone=${() => {}} />`);
  await until(() => h.querySelector('input'), 'the folder field never mounted');
  buttonByText(h, 'Use this folder').click();
  await until(() => r.sel.workspace === '/srv/app', 'the machine folder never applied');
  unmount();
});

// ---------- removed machine ----------

test('a removed machine shows the inline line and blocks Send', async () => {
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  const r = chat.room('c_gone');
  r.info = { id: 'c_gone', title: 'T', runtime: 'harness', providerId: 'p', modelId: 'm',
    workspace: '/srv/app', environment: 'ssh', environmentTargetId: 'gone' };
  r.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'default', upstream: '',
    environment: 'ssh', environmentTargetId: 'gone' };
  r.draft = 'hello';
  const h = mount(html`<${Composer} room=${r} />`);
  await until(() => h.textContent.includes('The machine this thread works on was removed.'),
    'the removed-machine line never showed');
  const send = h.querySelector('button[aria-label="Send"]');
  assert.ok(send, 'the Send button never mounted');
  assert.ok(send.disabled === true || send.hasAttribute('disabled'), 'Send stayed enabled on a removed machine');
  unmount();
});

test('picking another machine clears the removed block', async () => {
  state.sshTargets = { items: [T1, T2], status: 'ready', error: null };
  const r = chat.room('c_gone2');
  r.info = { id: 'c_gone2', title: 'T', runtime: 'harness', providerId: 'p', modelId: 'm',
    workspace: '/srv/app', environment: 'ssh', environmentTargetId: 'gone' };
  r.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'default', upstream: '',
    environment: 'ssh', environmentTargetId: 'gone' };
  r.draft = 'hello';
  const h = mount(html`<${Composer} room=${r} />`);
  await until(() => h.textContent.includes('was removed'), 'the line never showed');
  await pickRunsOn(r, 't1');
  emit();
  await sleep(50);
  assert.equal(h.textContent.includes('was removed'), false, 'the line stayed after a new pick');
  unmount();
});

// ---------- agent rows on a machine ----------

test('agent rows in the model picker are disabled with the ssh reason', async () => {
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  state.agents = { items: [{ id: 'devin', name: 'Devin' }], status: 'ready', error: null };
  state.agentModels = { devin: { status: 'ready', list: [] } };
  state.providers = { items: [{ id: 'or', name: 'OpenRouter', broken: false,
    models: [{ id: 'demo-model', name: 'demo-model', listed: true }] }], status: 'ready', error: null };
  const r = chat.room('c_mp');
  r.info = { id: 'c_mp', runtime: 'harness', providerId: 'or', modelId: 'demo-model' };
  r.sel = { runtime: 'harness', providerId: 'or', modelId: 'demo-model', effort: 'default', upstream: '',
    environment: 'ssh', environmentTargetId: 't1' };
  r.catalog = { status: 'idle', items: [], error: null };
  r.agentOptions = { status: 'idle', list: [], error: null, at: 0, key: '', failures: 0, toastId: null };
  const h = mount(html`<${ModelPicker} room=${r} />`);
  h.querySelector('button[aria-haspopup="dialog"]').click();
  await until(() => doc.querySelector('[role="dialog"]'), 'the picker never opened');
  const dialog = doc.querySelector('[role="dialog"]');
  await until(() => dialog.textContent.includes('Runs on this computer only'),
    'the ssh away reason never showed');
  const devin = [...dialog.querySelectorAll('button')].find((b) => b.textContent.includes('lists no models'));
  assert.ok(devin, 'the agent row never rendered');
  assert.equal(devin.disabled === true || devin.hasAttribute('disabled'), true, 'the agent row stayed enabled on a machine');
  unmount();
});

// ---------- pane tabs + place helpers ----------

test('a remote place offers no Files, Git, or Terminal tabs', () => {
  const repos = { roots: [{ path: '/srv/app', available: true }] };
  const local = paneTabs('p1', repos, 2, false).map((t) => t.id);
  for (const id of ['files', 'git', 'terminal', 'workers', 'board', 'browser']) {
    assert.ok(local.includes(id), `local place lost tab ${id}`);
  }
  const remote = paneTabs('p1', repos, 2, true).map((t) => t.id);
  for (const id of ['files', 'git', 'terminal']) {
    assert.equal(remote.includes(id), false, `remote place kept tab ${id}`);
  }
  assert.ok(remote.includes('browser') && remote.includes('board') && remote.includes('workers'),
    'remote place lost an offered tab');
});

test('remotePlace reads the stored binding for rooms and the pick for drafts', () => {
  const bound = { id: 'c1', info: { environment: 'ssh', environmentTargetId: 't1' }, sel: {} };
  assert.equal(remotePlace(bound), true);
  // A staged local pick has not reached the server: the stored ssh
  // binding still decides what the tabs may read.
  const staged = { id: 'c1', info: { environment: 'ssh' }, sel: { environment: 'local' } };
  assert.equal(remotePlace(staged), true);
  const draft = { sel: { environment: 'ssh', environmentTargetId: 't1' } };
  assert.equal(remotePlace(draft), true);
  const local = { id: 'c2', info: { environment: 'local' }, sel: {} };
  assert.equal(remotePlace(local), false);
});

// ---------- chapter G part 1 polish ----------

test('a ready row keeps the Ready badge and shows only the system text', async () => {
  const T3 = { ...T2, id: 't3', name: 'Bare', host: '192.168.1.22' };
  mockApi({
    ...BASE,
    'GET /api/ssh-targets': { items: [T1, T3] },
    'POST /api/ssh-targets/t1/check': READY,
    'POST /api/ssh-targets/t3/check': { state: 'ready', system: '', home: '/root' },
  });
  mount(html`<${SSHMachines} />`);
  await until(() => host.textContent.includes('Build box'), 'the rows never loaded');

  // The badge says Ready once; the line under it is the system string
  // alone — never "Ready · Linux x86_64". The line is a div; the badge a
  // span, so div.text-ok isolates it.
  const rowOf = (name) => [...host.querySelectorAll('div.rounded-xl')].find((d) => d.textContent.includes(name));
  const checkButtons = [...host.querySelectorAll('button')].filter((b) => b.textContent.trim() === 'Check');
  assert.equal(checkButtons.length, 2, 'the rows never offered Check');
  checkButtons.forEach((b) => b.click());
  await until(() => host.textContent.includes('Linux x86_64'), 'the ready system never showed');
  assert.equal(host.textContent.includes('Ready ·'), false, 'the row repeated Ready in its line');
  assert.equal(rowOf('Build box').querySelector('div.text-ok')?.textContent, 'Linux x86_64',
    'the ready line did not show the system string alone');

  // A ready check with no system string leaves no line at all.
  const bareRow = rowOf('Bare');
  assert.ok(bareRow.textContent.includes('Ready'), 'the Bare badge never showed');
  assert.equal(bareRow.querySelector('div.text-ok'), null, 'an empty system still drew a line');
  unmount();
});

test('a removed machine pick shows only the select and its line — no folder field', async () => {
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  const r = wbRoom({ environment: 'ssh', environmentTargetId: 'gone', workspace: '' },
    { environment: 'ssh', environmentTargetId: 'gone', workspace: '/srv/app' });
  const h = mount(html`<${WorkspaceBody} room=${r} onDone=${() => {}} />`);
  await until(() => runsOnSelect(h)?._slim, 'Runs on never showed');
  await until(() => h.textContent.includes('The machine this thread works on was removed.'),
    'the removed line never showed');
  const sel = runsOnSelect(h);
  const gone = sel._slim.data.find((o) => o.value === 'gone');
  assert.equal(gone?.text, 'Removed machine', 'the select did not name the removed machine');
  assert.equal(gone?.disabled, true, 'the removed machine stayed pickable');
  assert.equal(h.textContent.includes('Folder on'), false, 'the folder field showed for a removed machine');
  assert.equal(buttonByText(h, 'Use this folder'), undefined, 'Use this folder showed for a removed machine');
  unmount();
});

// ---------- #480: fusions, personas, and machines ----------

// A fusion carries an agent when EITHER side does — the server refuses the
// whole fusion on a machine (fusion_local_only), so the picker marks both
// directions away and Runs on disables its machines. ApiAcp leads with a
// provider and sides an agent; AcpApi the reverse; ApiApi is all providers.
const FUS = {
  apiAcp: { id: 'fus_apiacp', name: 'ApiAcp',
    lead: { providerId: 'or', modelId: 'm1' }, sidekick: { agentId: 'devin', modelId: 'dm' } },
  acpApi: { id: 'fus_acpapi', name: 'AcpApi',
    lead: { agentId: 'devin', modelId: 'dm' }, sidekick: { providerId: 'or', modelId: 'm2' } },
  apiApi: { id: 'fus_apiapi', name: 'ApiApi',
    lead: { providerId: 'or', modelId: 'm1' }, sidekick: { providerId: 'or', modelId: 'm2' } },
};
const fusionCatalog = () => {
  state.agents = { items: [{ id: 'devin', name: 'Devin' }], status: 'ready', error: null };
  state.providers = { items: [{ id: 'or', name: 'OpenRouter', broken: false,
    models: [{ id: 'm1', name: 'M1', listed: true }, { id: 'm2', name: 'M2', listed: true }] }], status: 'ready', error: null };
  state.fusions = { items: [FUS.apiAcp, FUS.acpApi, FUS.apiApi], status: 'ready', error: null };
};

test('a fusion with an agent on either side is away on a machine; a provider pair is not', async () => {
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  fusionCatalog();
  const r = chat.room('c_fus');
  r.info = { id: 'c_fus', runtime: 'harness', providerId: 'or', modelId: 'm1',
    environment: 'ssh', environmentTargetId: 't1' };
  r.sel = { runtime: 'harness', providerId: 'or', modelId: 'm1', effort: 'default', upstream: '',
    environment: 'ssh', environmentTargetId: 't1' };
  r.catalog = { status: 'idle', items: [], error: null };
  r.agentOptions = { status: 'idle', list: [], error: null, at: 0, key: '', failures: 0, toastId: null };
  const h = mount(html`<${ModelPicker} room=${r} />`);
  h.querySelector('button[aria-haspopup="dialog"]').click();
  await until(() => doc.querySelector('[role="dialog"]'), 'the picker never opened');
  const dialog = doc.querySelector('[role="dialog"]');
  await until(() => dialog.textContent.includes('ApiAcp'), 'the fusion rows never showed');
  const row = (name) => [...dialog.querySelectorAll('button')].find((b) => b.textContent.includes(name));
  for (const name of ['ApiAcp', 'AcpApi']) {
    const b = row(name);
    assert.ok(b, `${name} never rendered`);
    assert.equal(b.disabled === true || b.hasAttribute('disabled'), true, `${name} stayed enabled on a machine`);
    assert.ok((b.getAttribute('title') || '').includes('Runs on this computer only'), `${name} lost its away reason`);
  }
  const api = row('ApiApi');
  assert.ok(api, 'ApiApi never rendered');
  assert.equal(api.disabled === true || api.hasAttribute('disabled'), false, 'the provider fusion was disabled on a machine');
  unmount();
});

test('a fusion carrying an agent disables the machines with the fusion reason', async () => {
  state.sshTargets = { items: [T1, T2], status: 'ready', error: null };
  fusionCatalog();
  const r = wbRoom({ fusionId: 'fus_apiacp' }, { fusionId: 'fus_apiacp' });
  const h = mount(html`<${RunsOnField} room=${r} />`);
  await until(() => h.querySelector('select')?._slim, 'the select never mounted');
  const data = h.querySelector('select')._slim.data;
  const machineRows = data.filter((o) => o.value === 't1' || o.value === 't2');
  assert.equal(machineRows.length, 2);
  assert.ok(machineRows.every((o) => o.disabled === true), 'machine rows stayed enabled under an agent fusion');
  assert.ok(h.textContent.includes('This fusion uses an agent, and agents run on this computer only. Pick another model to use a machine.'),
    'the fusion under-line never showed');
  assert.equal(h.textContent.includes('Not available with an agent'), false, 'the agent reason showed for a fusion');
  unmount();
});

test('a disabled machine row carries its reason in the row, titled, and the closed value stays clean', async () => {
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  // The room is bound to the machine AND the agent: the closed select shows
  // the machine's own row html, so this is also the closed-value check —
  // the reason lives in data-away (a ::after the option scope alone draws)
  // and title, never in the option's text or search string.
  const r = wbRoom(
    { runtime: 'agent', agentId: 'devin', providerId: '', modelId: '', environment: 'ssh', environmentTargetId: 't1' },
    { runtime: 'agent', agentId: 'devin', environment: 'ssh', environmentTargetId: 't1', workspace: '/srv/app' });
  const h = mount(html`<${RunsOnField} room=${r} />`);
  await until(() => h.querySelector('select')?._slim, 'the select never mounted');
  const data = h.querySelector('select')._slim.data;
  const t1 = data.find((o) => o.value === 't1');
  assert.ok(t1, 'the machine row never rendered');
  assert.equal(t1.disabled, true, 'the bound machine stayed enabled for an agent');
  assert.equal(t1.text, 'Build box', 'the row text picked up the reason');
  assert.equal((t1.data?.search || '').includes('Not available'), false, 'the search text picked up the reason');
  assert.ok(t1.html.includes('data-away="Not available with an agent"'), 'the row lost its reason mark');
  assert.ok(t1.html.includes('title="Not available with an agent"'), 'the row lost its title');
  assert.equal(/>\s*Not available/.test(t1.html), false, 'the reason leaked into the row as text');
  const local = data.find((o) => o.value === '');
  assert.notEqual(local.disabled, true, 'This computer was disabled');
  assert.ok(h.textContent.includes('Agents run on this computer only. Pick a provider model to use a machine.'),
    'the agent under-line never showed');
  unmount();
});

test('an agent persona disables the machines until Default hands the pick back', async () => {
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  state.agents = { items: [{ id: 'devin', name: 'Devin' }], status: 'ready', error: null };
  state.providers = { items: [{ id: 'p', name: 'P', broken: false,
    models: [{ id: 'm', name: 'M', listed: true }] }], status: 'ready', error: null };
  state.personas = { items: [
    { id: 'default', name: 'Default', icon: 'spark', builtin: true },
    { id: 'pa', name: 'Agent Pal', icon: 'spark', agentId: 'devin', modelId: 'dm' },
  ], status: 'ready', error: null };
  mockApi({ ...BASE, 'GET /api/agents/devin/options': { data: [], status: 'ready' } });
  const r = chat.freshRoom();
  r.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'default', upstream: '' };
  const h = mount(html`<${RunsOnField} room=${r} />`);
  const t1 = () => h.querySelector('select')?._slim?.data?.find((o) => o.value === 't1');
  await until(() => t1(), 'the machine row never rendered');
  assert.notEqual(t1().disabled, true, 'the machines started disabled');

  await chat.setPersona(r, 'pa');
  await until(() => t1()?.disabled === true, 'the agent persona did not disable the machines');
  assert.ok(h.textContent.includes('Agents run on this computer only. Pick a provider model to use a machine.'),
    'the agent under-line never showed');

  await chat.setPersona(r, 'default');
  await until(() => t1() && t1().disabled !== true, 'Default did not re-enable the machines');
  unmount();
});
