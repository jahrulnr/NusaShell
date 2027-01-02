// Docker machines: what the settings page shows while Docker is missing and
// once it works, how a job's frames move a build, and a thread that runs in
// a container from the "Runs on" pick to its side pane.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { placeContainer, placeParams, remotePlace } from '../lib/place.js';
import { containerState, dockerFrame, loadDockerContainers, templateState } from '../lib/docker.js';
import { resourceChanged } from '../lib/freshness.js';

installDOM();
const { DockerMachines, parseEnv } = await import('../components/dockermachines.js');
const { RunsOnField, WorkspaceBody } = await import('../components/pickers.js');
const { paneTabs } = await import('../components/sidepane.js');
const { Composer } = await import('../components/composer.js');

const until = async (ok, message, ms = 2000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const SETTINGS = { folder: '/workspace', memoryMb: 4096, cpus: 2, internet: true, setup: '', env: {}, secrets: [], idleMinutes: 0 };
const template = (x) => ({ id: 'tpl_1', name: 'General', dockerfile: 'FROM ubuntu:26.04\nRUN true', image: '', settings: SETTINGS, state: 'ready', git: true, updatedAt: '2027-01-02T00:00:00Z', ...x });
const container = (x) => ({ id: 'dkr_1', name: 'General 1', templateId: 'tpl_1', templateName: 'General', state: 'stopped', settings: SETTINGS, threads: [], ports: [], setup: '', usedAt: '2027-01-02T00:00:00Z', ...x });
const guide = { system: 'Ubuntu', sections: [{ title: 'Install', text: 'Run these.', commands: ['sudo apt-get install docker-ce'], linkText: '', linkUrl: '' }] };
const docker = (x) => ({
  state: 'ready', product: 'Docker Engine', version: '29.10.2', rootless: true, remote: false, group: false, needsLogin: false,
  limits: { memory: true, cpu: true }, chosen: '', endpoint: { name: 'rootless', host: 'unix:///run/user/1000/docker.sock' }, choices: [], guide, job: null, setup: null, ...x,
});
const missing = (x) => docker({
  state: 'missing', version: '', product: '',
  setup: { action: 'install', title: 'Docker is not installed', text: 'It runs the containers.', canRun: true, steps: ['Add Docker’s repository', 'Install Docker'], notes: [], commands: ['true'], terms: null }, ...x,
});
const BASE = { 'GET /api/roots': { data: [] } };
// A route answers every path that starts with it, so the longest goes first.
const routes = (x) => mockApi(Object.fromEntries(Object.entries({
  'GET /api/docker': docker(), 'GET /api/docker/hosts': { items: [] }, 'GET /api/docker/templates': { items: [], starters: [] }, 'GET /api/docker/containers': { items: [] },
  'GET /api/docker/registries': { items: [] }, 'GET /api/docker/usage': { templates: {}, containers: {} }, 'GET /api/docker/containers/dkr_1/ports': { items: [] }, ...BASE, ...x,
}).sort((a, b) => b[0].length - a[0].length)));

let host = null;
const mount = (view) => {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(view, host);
  return host;
};
const text = () => doc.body.textContent;
const button = (name) => [...doc.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') || b.textContent).trim() === name);
const sent = (method, path) => calls.filter((c) => c.method === method && c.url === path);

beforeEach(() => {
  // The shim's Element lacks the onsubmit IDL attribute a browser form has;
  // without it Preact keys onSubmit 'Submit' and a dispatched submit finds
  // nothing (same patch the settings and fusions tests carry).
  Object.getPrototypeOf(doc.createElement('div')).onsubmit = null;
  calls.length = 0;
  state.toasts = [];
  state.newProjectId = '';
  state.docker = Object.assign(state.docker, { status: 'loading', data: null, error: null });
  Object.assign(state.dockerHosts, { status: 'loading', items: [], error: null });
  Object.assign(state.dockerTemplates, { status: 'loading', items: [], starters: [], error: null });
  Object.assign(state.dockerContainers, { status: 'loading', items: [], error: null });
  state.sshTargets = { items: [], status: 'ready', error: null };
  state.agents = { items: [], status: 'ready', error: null };
  state.fusions = { items: [], status: 'ready', error: null };
  state.providers = { items: [{ id: 'p', name: 'P', broken: false, models: [{ id: 'm', name: 'M', listed: true }] }], status: 'ready', error: null };
});
afterEach(() => { if (host) { render(null, host); host.remove(); host = null; } mockApi(); });

// ---------- other hosts ----------

const hostOf = (x) => ({ id: 'dhost_1', name: 'Server', machineId: '', address: 'tcp://10.0.0.4:2375', certs: '', open: true, updatedAt: '2027-01-02T00:00:00Z', ...x });

test('each host is looked at by itself, and one that is off holds up nothing', async () => {
  let answer;
  routes({
    'GET /api/docker/hosts': { items: [hostOf(), hostOf({ id: 'dhost_2', name: 'Attic', open: false, certs: '/certs' })] },
    'GET /api/docker/hosts/dhost_1/status': { state: 'ready', product: 'Docker', version: '29.1', arch: 'arm64', cpus: 1 },
    'GET /api/docker/hosts/dhost_2/status': () => new Promise((done) => { answer = () => done({ state: 'stopped', message: 'Docker does not answer: no route to host' }); }),
    'GET /api/docker/templates': { items: [template({ hostId: 'dhost_1' })], starters: [] },
    'GET /api/docker/containers': { items: [container({ hostId: 'dhost_1', host: 'Server' })] },
  });
  mount(html`<${DockerMachines} />`);
  await until(() => text().includes('Docker 29.1 · arm64 · 1 processor'), 'the host that answers shows what it is');
  assert.equal(text().match(/anyone who can reach this address is root/g).length, 1, 'the host without certificates is warned about');
  assert.match(text(), /ubuntu:26\.04 · on Server/);
  assert.match(text(), /used .* · on Server/);
  assert.ok(doc.querySelector('[aria-label="Connecting to Attic"]'));
  answer();
  await until(() => text().includes('no route to host'), 'why the other one cannot be used');
});

test('a host goes through a saved SSH machine, or an address that is warned about without certificates', async () => {
  const machines = [{ id: 'ssh_1', name: 'Box', username: 'me', host: '10.0.0.4' }];
  state.sshTargets.items = machines;
  routes({ 'GET /api/ssh-targets': { items: machines }, 'POST /api/docker/hosts': hostOf({ machineId: 'ssh_1', address: '', open: false }), 'GET /api/docker/hosts/dhost_1/status': { state: 'ready' } });
  mount(html`<${DockerMachines} />`);
  await until(() => text().includes('Only this computer'), 'the empty list');
  button('Add host').click();
  await sleep(20);
  const type = async (id, value) => { const el = doc.getElementById(id); el.value = value; el.dispatchEvent({ type: 'input' }); await sleep(20); };
  const choose = async (label, value) => { const el = [...doc.querySelectorAll('select')].find((x) => x.getAttribute('aria-label') === label); el._slim.events.afterChange([{ value }]); await sleep(20); };
  await type('dh-name', 'Server');
  await choose('Connect through', 'address');
  await type('dh-address', '/run/docker.sock');
  assert.ok(!doc.getElementById('dh-certs'), 'a socket has no certificates');
  await type('dh-address', 'server:2375');
  assert.match(text(), /Without certificates, anyone/);
  await type('dh-certs', '/certs');
  assert.doesNotMatch(text(), /Without certificates, anyone/);
  await choose('Connect through', 'machine');
  doc.getElementById('docker-host-form').dispatchEvent({ type: 'submit', preventDefault() {} });
  await until(() => sent('POST', '/api/docker/hosts').length, 'the host is saved');
  assert.deepEqual(sent('POST', '/api/docker/hosts')[0].body, { name: 'Server', machineId: 'ssh_1', address: '', certs: '' });
  await until(() => text().includes('SSH machine Box'), 'the row names the machine');
});

// ---------- Docker itself ----------

test('without Docker the page offers one button, says what it does first, and shows the work', async () => {
  const job = { id: 'setup', phase: 'running', step: 'Adding Docker’s repository', log: 'Get:1' };
  routes({ 'GET /api/docker': missing(), 'POST /api/docker/setup': job });
  mount(html`<${DockerMachines} />`);
  await until(() => button('Install Docker'), 'the button never showed');
  button('Install Docker').click();
  await until(() => text().includes('Add Docker’s repository'), 'the steps never showed');
  assert.equal(sent('POST', '/api/docker/setup').length, 0, 'it started before the owner agreed');
  const buttons = [...doc.querySelectorAll('dialog button')];
  buttons.filter((b) => b.textContent.trim() === 'Install Docker').at(-1).click();
  await until(() => text().includes('Adding Docker’s repository…'), 'the step never showed');
  assert.deepEqual(sent('POST', '/api/docker/setup')[0].body, { action: 'install', acceptTerms: false });
  dockerFrame({ id: 'setup', phase: 'running', step: 'Installing' });
  await until(() => text().includes('Installing…'), 'a frame did not move it');
});

test('Docker Desktop’s terms are the owner’s to accept', async () => {
  const offer = { ...missing().setup, terms: { text: 'Free for small companies.', url: 'https://www.docker.com/legal/' } };
  routes({ 'GET /api/docker': missing({ setup: offer }), 'POST /api/docker/setup': { id: 'setup', phase: 'running' } });
  mount(html`<${DockerMachines} />`);
  await until(() => button('Install Docker'), 'the button never showed');
  button('Install Docker').click();
  const confirm = () => [...doc.querySelectorAll('dialog button')].filter((b) => b.textContent.trim() === 'Install Docker').at(-1);
  await until(() => confirm(), 'the dialog never opened');
  assert.ok(confirm().disabled || confirm().hasAttribute('disabled'), 'it installs without the terms');
});

test('a failed installation says why and can be tried again', async () => {
  routes({ 'GET /api/docker': missing({ job: { id: 'setup', phase: 'failed', error: 'The password was not given.', log: '' } }) });
  mount(html`<${DockerMachines} />`);
  await until(() => text().includes('The password was not given.'), 'the error never showed');
  assert.ok(button('Try again'));
  assert.ok(button('Installation guide'), 'no way on by hand');
});

test('a server that cannot ask for a password shows the commands', async () => {
  routes({ 'GET /api/docker': missing({ setup: { ...missing().setup, canRun: false, commands: ['sudo sh install.sh'] } }) });
  mount(html`<${DockerMachines} />`);
  await until(() => text().includes('sudo sh install.sh'), 'the commands never showed');
  assert.equal(button('Install Docker'), undefined);
});

test('the docker group, limits that do not hold, and a missing login are said on the card', async () => {
  routes({ 'GET /api/docker': docker({ group: true, rootless: false, needsLogin: true, limits: { memory: true, cpu: false } }) });
  mount(html`<${DockerMachines} />`);
  await until(() => text().includes('as good as root'), 'the group’s risk is not said');
  assert.match(text(), /does not enforce processor limits/);
  assert.match(text(), /cannot start yet/);
});

// ---------- templates and containers ----------

test('a build’s frames move the template, and its end reads the list again', async () => {
  let built = false;
  routes({ 'GET /api/docker/templates': () => ({ items: [template(built ? {} : { state: 'not_built' })], starters: [] }) });
  mount(html`<${DockerMachines} />`);
  await until(() => text().includes('Not built'), 'the template never showed');
  dockerFrame({ id: 'tpl_1', phase: 'running', step: 'RUN true' });
  await until(() => text().includes('Building…') && text().includes('RUN true…'), 'the build never showed');
  built = true;
  dockerFrame({ id: 'tpl_1', phase: 'done' });
  await until(() => !text().includes('Building…') && !text().includes('Not built'), 'the built template never showed');
});

test('states read as words, and a failure wins over what was built before', () => {
  assert.equal(templateState(template({ state: 'outdated' })).text, 'Changed, not built');
  assert.equal(templateState(template({ job: { phase: 'failed' } })).text, 'Build failed');
  assert.equal(containerState(container({ state: 'missing' })).text, 'Deleted outside NusaShell');
  assert.equal(containerState(container({ state: 'paused?' })).text, 'Docker does not answer');
});

test('variables are read a line at a time, and a line that is none is named', () => {
  assert.deepEqual(parseEnv('A=1\n\nB=x=y'), { env: { A: '1', B: 'x=y' } });
  assert.match(parseEnv('A=1\noops').error, /oops/);
});

// ---------- the template dialog ----------

const STARTER = { id: 'general', name: 'General', description: 'Ubuntu with Git', template: { name: 'General', dockerfile: 'FROM ubuntu:26.04\n', image: '', settings: SETTINGS } };

// openCreateDialog opens the form on the starter; openEditDialog opens it on
// the one template the list holds.
const openCreateDialog = async () => {
  await until(() => button('New template'), 'the new-template button never showed');
  button('New template').click();
  await until(() => text().includes('Start from one of these'), 'the starter picker never opened');
  [...doc.querySelectorAll('button')].find((b) => b.textContent.trim().startsWith('General')).click();
  await until(() => doc.getElementById('docker-template-form'), 'the template form never opened');
};
const openEditDialog = async () => {
  await until(() => button('Edit'), 'the edit button never showed');
  button('Edit').click();
  await until(() => doc.getElementById('docker-template-form'), 'the template form never opened');
};
// moreSettings opens the disclosure and waits for the idle select's picker;
// slimPick is what slim-select's afterChange hands the Select wrapper — the
// picked option's value, always a string (option values are String(n)).
const moreSettings = async () => {
  button('More settings').click();
  const sel = () => doc.querySelector('select[aria-label="Stop when unused"]');
  await until(() => sel()?._slim, 'the idle select never mounted');
  return sel()._slim;
};
const slimPick = (slim, value) => slim.events.afterChange([{ value }]);
const saveTemplate = () => doc.getElementById('docker-template-form').dispatchEvent(new Ev('submit', { bubbles: true }));

test('a template saved after More settings opens untouched sends idle minutes as a number', async () => {
  routes({
    'GET /api/docker/templates': { items: [], starters: [STARTER] },
    'POST /api/docker/templates': template({ id: 'tpl_new', name: 'General' }),
  });
  mount(html`<${DockerMachines} />`);
  await openCreateDialog();
  const slim = await moreSettings();
  slimPick(slim, '0');
  await sleep(20);
  saveTemplate();
  await until(() => sent('POST', '/api/docker/templates').length === 1, 'the template was never sent');
  const body = sent('POST', '/api/docker/templates')[0].body;
  assert.equal(body.settings.idleMinutes, 0);
  assert.equal(typeof body.settings.idleMinutes, 'number');
});

test('the idle pick sends its number — 120 minutes, and -1 for never', async () => {
  routes({
    'GET /api/docker/templates': { items: [], starters: [STARTER] },
    'POST /api/docker/templates': (call) => template({ id: `tpl_${call.body.settings.idleMinutes}`, name: 'General' }),
  });
  mount(html`<${DockerMachines} />`);
  for (const [i, pick] of ['120', '-1'].entries()) {
    await openCreateDialog();
    const slim = await moreSettings();
    slimPick(slim, pick);
    await sleep(20);
    saveTemplate();
    await until(() => sent('POST', '/api/docker/templates').length === i + 1, `pick ${pick} was never sent`);
    const body = sent('POST', '/api/docker/templates').at(-1).body;
    assert.equal(body.settings.idleMinutes, Number(pick));
    assert.equal(typeof body.settings.idleMinutes, 'number');
    // The save's answer closes the dialog; reopening before it lands would
    // see the close take the new dialog down with it.
    await until(() => doc.querySelectorAll('dialog[open]').length === 0, 'the dialog never closed');
  }
});

test('an edited template saved after More settings opens untouched sends idle minutes as a number', async () => {
  routes({
    'GET /api/docker/templates': { items: [template()], starters: [] },
    'PUT /api/docker/templates/tpl_1': template({}),
  });
  mount(html`<${DockerMachines} />`);
  await openEditDialog();
  const slim = await moreSettings();
  slimPick(slim, '0');
  await sleep(20);
  saveTemplate();
  await until(() => sent('PUT', '/api/docker/templates/tpl_1').length === 1, 'the template was never sent');
  const body = sent('PUT', '/api/docker/templates/tpl_1')[0].body;
  assert.equal(body.settings.idleMinutes, 0);
  assert.equal(typeof body.settings.idleMinutes, 'number');
});

test('a container deleted elsewhere goes when the server says so', async () => {
  let items = [container()];
  routes({ 'GET /api/docker/containers': () => ({ items }) });
  await loadDockerContainers();
  items = [];
  resourceChanged({ kind: 'docker-container', id: 'dkr_1' });
  await until(() => state.dockerContainers.items.length === 0, 'the list never read again');
});

test('five thousand containers mount a window, not five thousand rows', async () => {
  routes({ 'GET /api/docker/containers': { items: Array.from({ length: 5000 }, (_, i) => container({ id: `dkr_${i}`, name: `Box ${i}` })) } });
  mount(html`<${DockerMachines} />`);
  await until(() => text().includes('Box 0'), 'no container showed');
  assert.ok(doc.querySelectorAll('input[aria-label="Search containers"]').length, 'no search');
  assert.ok([...doc.querySelectorAll('button')].filter((b) => b.textContent === 'Rename').length < 200, 'every row mounted');
});

// ---------- a thread in a container ----------

const draft = (sel = {}) => {
  const r = chat.freshRoom();
  r.sel = { runtime: 'harness', providerId: 'p', modelId: 'm', effort: 'default', upstream: '', ...sel };
  return r;
};
const inBox = { environment: 'docker', environmentTargetId: 'dkr_1' };
const options = () => host.querySelector('select')?._slim?.data || [];

test('Runs on lists the containers and a new one of each template; a pick goes with the turn', async () => {
  routes();
  Object.assign(state.dockerContainers, { status: 'ready', items: [container()] });
  Object.assign(state.dockerTemplates, { status: 'ready', items: [template()] });
  const r = draft();
  mount(html`<${RunsOnField} room=${r} />`);
  await until(() => options().length, 'the select never mounted');
  assert.deepEqual(options().map((o) => o.text), ['This computer', 'General 1', 'New container from General']);
  r.sel = { ...r.sel, ...inBox };
  const s = chat.selection(r);
  assert.equal(s.environment, 'docker');
  assert.equal(s.environmentTargetId, 'dkr_1');
});

test('a project thread may work in a container, and never on an SSH machine', async () => {
  routes();
  state.newProjectId = 'prj1';
  state.sshTargets = { items: [{ id: 't1', name: 'Build box' }], status: 'ready', error: null };
  Object.assign(state.dockerContainers, { status: 'ready', items: [container()] });
  const r = draft(inBox);
  assert.equal(chat.selection(r).environment, 'docker');
  assert.deepEqual(placeParams(r), { projectId: 'prj1', ...inBox });
  mount(html`<${RunsOnField} room=${r} inProject />`);
  await until(() => options().length, 'the select never mounted');
  assert.deepEqual(options().map((o) => o.text), ['This computer', 'General 1']);
});

test('an agent works on this computer: a staged container waits for a model', () => {
  const r = draft({ runtime: 'agent', agentId: 'devin', ...inBox });
  assert.equal(chat.selection(r).environment, 'local');
  assert.equal(placeContainer(r), '');
});

test('a new container from a template nobody built builds it first', async () => {
  let ready = false;
  routes({
    'POST /api/docker/containers': () => (ready ? container({ id: 'dkr_9', name: 'General 9' }) : [409, { code: 'docker_not_built', detail: 'Build it first.' }]),
    'POST /api/docker/templates/tpl_1/build': { id: 'tpl_1', phase: 'running', step: '' },
    'GET /api/docker/templates': () => ({ items: [template(ready ? {} : { state: 'not_built' })], starters: [] }),
  });
  Object.assign(state.dockerTemplates, { status: 'ready', items: [template({ state: 'not_built' })] });
  const r = draft();
  mount(html`<${RunsOnField} room=${r} />`);
  await until(() => options().length, 'the select never mounted');
  const slim = host.querySelector('select')._slim;
  slim.events.afterChange([slim.data.find((o) => o.value === 'new:tpl_1')]);
  await until(() => sent('POST', '/api/docker/templates/tpl_1/build').length === 1, 'it never built');
  dockerFrame({ id: 'tpl_1', phase: 'running', step: 'RUN true' });
  await until(() => text().includes('Building General first: RUN true…'), 'the build is not shown');
  ready = true;
  dockerFrame({ id: 'tpl_1', phase: 'done' });
  await until(() => chat.selection(r).environmentTargetId === 'dkr_9', 'the new container was not picked');
});

test('the folder picker shows the container’s own folder in place of this computer’s', async () => {
  routes();
  Object.assign(state.dockerContainers, { status: 'ready', items: [container()] });
  mount(html`<${WorkspaceBody} room=${draft(inBox)} />`);
  await until(() => text().includes('/workspace'), 'the folder is not shown');
  assert.equal(doc.querySelector('[role="tablist"]'), null, 'this computer’s folders are offered');
});

test('a thread in a container keeps Files, Git, and the terminal, all read in there', () => {
  const r = draft(inBox);
  assert.equal(placeContainer(r), 'dkr_1');
  assert.equal(remotePlace(r), false);
  assert.deepEqual(placeParams(r), inBox);
  // A repository is not looked for, which would start the container.
  assert.deepEqual(paneTabs('', null, false, true).map((t) => t.id), ['browser', 'files', 'git', 'terminal']);
});

test('a thread whose container was deleted cannot send, and says why', async () => {
  routes();
  Object.assign(state.dockerContainers, { status: 'ready', items: [] });
  const r = draft(inBox);
  mount(html`<${Composer} room=${r} />`);
  await until(() => text().includes('The container this thread works in was deleted.'), 'the reason is not shown');
  assert.ok(button('Pick another'));
});
