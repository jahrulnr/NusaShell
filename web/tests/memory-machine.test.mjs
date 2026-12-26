// #434 chapter G: memories know their machine. The row and suggestion
// labels, the Machine filter's request/key/clear rules, the new-memory
// "Holds on" default and POST body, and the absent-label cases — all
// against the documented contract with stubbed fetch.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { Memory } from '../components/memory.js';
import { memoryKey, memoryView } from '../lib/memory.js';

installDOM();

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  for (;;) {
    const v = ok();
    if (v) return v;
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const T1 = { id: 't1', name: 'Build box', host: '192.168.1.20', port: 22, username: 'deploy',
  identityFile: '', knownHostsFile: '', workspace: '/srv/app', createdAt: 'x', updatedAt: 'v1' };

const mem = (i, over = {}) => ({
  id: `m-${i}`,
  scope: 'global',
  machine: 'shared',
  type: 'user',
  name: `mem-${i}`,
  description: `memory ${i} description`,
  body: `memory ${i} body`,
  source: 'agent',
  status: 'active',
  freshness: 'fresh',
  recalls: 0,
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
  verifiedAt: '2026-01-01T00:00:00Z',
  ...over,
});

const sug = (i, over = {}) => ({
  id: `s-${i}`,
  op: 'add',
  name: `suggestion-${i}`,
  type: 'user',
  description: `suggestion ${i} description`,
  body: `suggestion ${i} body`,
  reason: '',
  scope: 'global',
  machine: 'shared',
  status: 'pending',
  evidence: `evidence ${i}`,
  conversationId: 'c1',
  changed: false,
  createdAt: '2026-01-01T00:00:00Z',
  decidedAt: null,
  ...over,
});

// serveMemories answers the way the contract does: machine narrows the
// page like the other filters, and page.total counts every match.
const serveMemories = (rows) => (call) => {
  const url = new URL(call.url, 'http://local');
  const offset = +(url.searchParams.get('offset') || 0);
  const limit = +(url.searchParams.get('limit') || 50);
  const status = url.searchParams.get('status') || '';
  const machine = url.searchParams.get('machine') || '';
  const id = url.searchParams.get('id') || '';
  let matched = rows.filter((r) => (status === 'archived' ? r.status === 'archived' : status === 'stale' ? r.status === 'stale' : status === 'active' ? r.status === 'active' : r.status !== 'archived'));
  if (machine) matched = matched.filter((r) => (r.machine || 'shared') === machine);
  if (id) matched = matched.filter((r) => r.id === id);
  const items = matched.slice(offset, offset + limit);
  return { data: items, page: { offset, limit, total: matched.length, hasMore: offset + items.length < matched.length } };
};

const serveSuggestions = (rows) => (call) => {
  const url = new URL(call.url, 'http://local');
  if (!url.searchParams.has('offset')) return { data: [], page: { offset: 0, limit: 1, total: rows.length, hasMore: false }, pending: rows.length };
  const offset = +(url.searchParams.get('offset') || 0);
  const limit = +(url.searchParams.get('limit') || 50);
  const items = rows.slice(offset, offset + limit);
  return { data: items, page: { offset, limit, total: rows.length, hasMore: offset + items.length < rows.length }, pending: rows.length };
};

const memoryApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  'GET /api/ssh-targets': { items: [] },
  'GET /api/memories/reset-summary': { memories: 0, suggestions: 0, projects: [] },
  'GET /api/memories': serveMemories([]),
  'GET /api/memory-suggestions': serveSuggestions([]),
  ...table,
});

const listCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/memories?'));
const param = (url, name) => new URL(url, 'http://x').searchParams.get(name);
const select = (label) => doc.querySelector(`select[aria-label="${label}"]`);
const openDialog = () => [...doc.querySelectorAll('dialog')].find((d) => d.open) || null;
// The page's Type filter and the dialog's Type select share an aria-label;
// dialog picks must be scoped to the open dialog.
const dselect = (label) => openDialog()?.querySelector(`select[aria-label="${label}"]`) || null;
const pickOn = (el, value) => {
  assert.ok(el?._slim, 'select mounted');
  el._slim.events.afterChange([{ value }]);
};
const pick = (label, value) => pickOn(select(label), value);
const clickButton = (root, text) => {
  const el = [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === text);
  assert.ok(el, `button ${text} missing`);
  el.click();
};

let host;
beforeEach(() => {
  doc.body.textContent = '';
  state.projects = { items: [{ id: 'p1', name: 'Alpha', folders: ['/w/a'] }], status: 'ready', error: null };
  state.convs = { items: [], status: 'ready', error: null };
  state.sshTargets = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  memoryView.filters = null;
  memoryView.openKey = null;
  memoryView.openId = null;
  memoryView.suggestStatus = null;
});
afterEach(() => {
  if (host) render(null, host);
  host = null;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

function mount(arg) {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Memory} arg=${arg} />`, host);
  return host;
}
const rowOf = (id) => [...doc.querySelectorAll('[data-windowed-row]')].find((el) => el.dataset.key === id);

// ---------- memoryKey ----------

test('memoryKey differs per machine, is order-stable, and drops empty values', () => {
  const base = { scope: 'global', type: '', status: 'active', q: '' };
  assert.notEqual(memoryKey({ ...base, machine: 'shared' }), memoryKey({ ...base, machine: 'local' }));
  assert.notEqual(memoryKey({ ...base, machine: 'local' }), memoryKey({ ...base, machine: 'ssh:t1' }));
  assert.equal(memoryKey({ ...base, machine: 'ssh:t1' }), memoryKey({ machine: 'ssh:t1', scope: 'global', status: 'active' }), 'the same filters must share one key');
  assert.equal(memoryKey(base), memoryKey({ ...base, machine: '' }), 'an empty machine is no filter');
  assert.equal(memoryKey({ ...base, machine: 'shared' }), memoryKey({ ...base, machine: 'shared', q: '' }), 'empty values stay out of the key');
});

// ---------- labels ----------

test('a shared memory shows no machine label', async () => {
  memoryApi({ 'GET /api/memories': serveMemories([mem(0, { machine: 'shared' })]), 'GET /api/ssh-targets': { items: [T1] } });
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  mount();
  await until(() => rowOf('m-0'), 'the row never rendered');
  assert.equal(rowOf('m-0').textContent.includes('Build box'), false);
  assert.equal(rowOf('m-0').textContent.includes('This computer'), false);
  assert.equal(rowOf('m-0').textContent.includes('Removed machine'), false);
});

test('local shows This computer only when a machine exists to tell it apart', async () => {
  // No SSH machines at all: nothing to distinguish, no label.
  memoryApi({ 'GET /api/memories': serveMemories([mem(0, { machine: 'local' })]) });
  mount();
  await until(() => rowOf('m-0'), 'the row never rendered');
  assert.equal(rowOf('m-0').textContent.includes('This computer'), false, 'local showed a label with no machines');
  render(null, host); host = null;

  // One machine saved: the same row names this computer.
  memoryApi({ 'GET /api/memories': serveMemories([mem(0, { machine: 'local' })]), 'GET /api/ssh-targets': { items: [T1] } });
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  mount();
  await until(() => rowOf('m-0'), 'the row never re-rendered');
  assert.ok(rowOf('m-0').textContent.includes('This computer'), 'local lost its label once a machine existed');
});

test('an ssh memory names its machine, and a gone one says Removed machine once the list is ready', async () => {
  memoryApi({
    'GET /api/memories': serveMemories([mem(0, { machine: 'ssh:t1' }), mem(1, { machine: 'ssh:gone' })]),
    'GET /api/ssh-targets': { items: [T1] },
  });
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  mount();
  await until(() => rowOf('m-0') && rowOf('m-1'), 'the rows never rendered');
  assert.ok(rowOf('m-0').textContent.includes('Build box'), 'the machine name never showed');
  assert.ok(rowOf('m-1').textContent.includes('Removed machine'), 'the gone machine never said Removed machine');
});

test('a global memory on one machine never claims Everywhere; a project one keeps its project', async () => {
  memoryApi({
    'GET /api/memories': serveMemories([mem(0, { machine: 'ssh:t1' }), mem(1, { machine: 'shared' }), mem(2, { machine: 'ssh:t1', scope: 'project:p1' })]),
    'GET /api/ssh-targets': { items: [T1] },
  });
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  const before = state.projects;
  state.projects = { ...before, items: [{ id: 'p1', name: 'Kasir' }] };
  mount();
  await until(() => rowOf('m-0') && rowOf('m-1') && rowOf('m-2'), 'the rows never rendered');
  assert.equal(rowOf('m-0').textContent.includes('Everywhere'), false, 'a memory held on one machine said Everywhere');
  assert.ok(rowOf('m-1').textContent.includes('Everywhere'), 'a shared memory lost Everywhere');
  const project = rowOf('m-2').textContent;
  state.projects = before;
  assert.ok(project.includes('Kasir') && project.includes('Build box'), `a project memory lost its project or its machine: ${project}`);
});

test('a gone machine never flashes Removed machine while the target list loads', async () => {
  memoryApi({
    'GET /api/memories': serveMemories([mem(0, { machine: 'ssh:t1' })]),
    'GET /api/ssh-targets': () => new Promise(() => {}),
  });
  state.sshTargets = { items: [], status: 'loading', error: null };
  mount();
  await until(() => rowOf('m-0'), 'the row never rendered');
  assert.equal(rowOf('m-0').textContent.includes('Removed machine'), false, 'Removed machine flashed during load');
  assert.equal(rowOf('m-0').textContent.includes('Build box'), false, 'a name appeared before the list arrived');
});

test('a suggestion row carries its machine label', async () => {
  memoryApi({
    'GET /api/memory-suggestions': serveSuggestions([sug(0, { machine: 'ssh:t1' }), sug(1, { machine: 'shared' })]),
    'GET /api/ssh-targets': { items: [T1] },
  });
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  mount('suggested');
  await until(() => doc.body.textContent.includes('suggestion-0'), 'the suggestion never rendered');
  const cards = [...doc.querySelectorAll('.rounded-xl.border')];
  const withMachine = cards.find((c) => c.textContent.includes('suggestion-0'));
  const shared = cards.find((c) => c.textContent.includes('suggestion-1'));
  assert.ok(withMachine?.textContent.includes('Build box'), 'the suggestion lost its machine name');
  assert.equal(shared?.textContent.includes('Build box'), false, 'a shared suggestion named a machine');
});

// ---------- the Machine filter ----------

test('the Machine filter is hidden with no machines and shown when a filter is already set', async () => {
  memoryApi({ 'GET /api/memories': serveMemories([mem(0)]) });
  mount();
  await until(() => rowOf('m-0'), 'the list never rendered');
  assert.equal(select('Machine'), null, 'the filter showed with no machines');
  render(null, host); host = null;

  // A persisted machine filter survives the machine list being empty —
  // the select stays, offering the gone machine as Removed machine.
  memoryView.filters = { machine: 'ssh:gone' };
  memoryApi({ 'GET /api/memories': serveMemories([]), 'GET /api/ssh-targets': { items: [] } });
  state.sshTargets = { items: [], status: 'ready', error: null };
  mount();
  await until(() => listCalls().some((c) => param(c.url, 'machine') === 'ssh:gone'), 'the stored filter never reached the request');
  const el = select('Machine');
  assert.ok(el?._slim, 'the filter hid while its value was set');
  const texts = el._slim.data.map((o) => o.text);
  assert.ok(texts.includes('Removed machine'), 'the gone machine lost its option text');
});

test('picking a machine sends machine= on the paged request and Clear filters drops it', async () => {
  const rows = [mem(0, { machine: 'ssh:t1' }), mem(1, { machine: 'shared' })];
  memoryApi({ 'GET /api/memories': serveMemories(rows), 'GET /api/ssh-targets': { items: [T1] } });
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  mount();
  await until(() => rowOf('m-0'), 'the first page never rendered');

  const el = select('Machine');
  assert.ok(el?._slim, 'the Machine filter never mounted');
  const texts = el._slim.data.map((o) => o.text);
  assert.deepEqual(texts.slice(0, 3), ['Any machine', 'Every machine', 'This computer']);
  assert.ok(texts.includes('Build box'), 'the machine never joined the options');

  pick('Machine', 'ssh:t1');
  await until(() => listCalls().some((c) => param(c.url, 'machine') === 'ssh:t1' && param(c.url, 'offset') === '0'), 'the machine filter never reached the request');
  await until(() => rowOf('m-0') && !rowOf('m-1'), 'the filtered page did not narrow');

  // Nothing matches a bogus machine: the empty state offers Clear filters.
  pick('Machine', 'ssh:gone');
  await until(() => doc.body.textContent.includes('Nothing matches'), 'the empty state never showed');
  clickButton(host, 'Clear filters');
  await until(() => listCalls().some((c) => !param(c.url, 'machine')), 'Clear filters left the machine param on the request');
  await until(() => rowOf('m-0') && rowOf('m-1'), 'the cleared list did not come back');
});

// ---------- the new-memory dialog ----------

test('Holds on follows the type until the owner picks, then the pick is sent', async () => {
  const posts = [];
  memoryApi({
    'POST /api/memories': (call) => { posts.push(call.body); return { ...mem(9), ...call.body, id: 'm-new' }; },
    'GET /api/ssh-targets': { items: [T1] },
  });
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  mount();
  await until(() => rowOf('m-0') || doc.body.textContent.includes('Nothing remembered yet'), 'the page never settled');

  clickButton(host, 'New memory');
  await until(() => dselect('Holds on'), 'the Holds on select never showed');
  // Default type is feedback → every machine.
  assert.equal(dselect('Holds on')._value, 'shared', 'the default did not follow the type');
  pickOn(dselect('Type'), 'project');
  await until(() => dselect('Holds on')._value === 'local', 'the default did not follow the type change');
  // An explicit pick stays whatever the type becomes.
  pickOn(dselect('Holds on'), 'ssh:t1');
  pickOn(dselect('Type'), 'user');
  await sleep(30);
  assert.equal(dselect('Holds on')._value, 'ssh:t1', 'a type change moved a picked machine');

  const name = openDialog()?.querySelector('input');
  name.value = 'picked-machine';
  name.dispatchEvent(new Ev('input', { bubbles: true }));
  const desc = [...(openDialog()?.querySelectorAll('input') || [])].find((i) => i !== name);
  desc.value = 'a fact';
  desc.dispatchEvent(new Ev('input', { bubbles: true }));
  const body = openDialog()?.querySelector('textarea');
  body.value = 'the fact body';
  body.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(30);
  clickButton(doc, 'Save');
  await until(() => posts.length === 1, 'the create never posted');
  assert.equal(posts[0].machine, 'ssh:t1', 'the POST did not carry the picked machine');
});

test('with no SSH machines the dialog has no Holds on and the POST omits machine', async () => {
  const posts = [];
  memoryApi({ 'POST /api/memories': (call) => { posts.push(call.body); return { ...mem(9), ...call.body, id: 'm-new' }; } });
  mount();
  await until(() => doc.body.textContent.includes('Nothing remembered yet') || doc.querySelector('.windowed-list'), 'the page never settled');

  clickButton(host, 'New memory');
  await until(() => dselect('Type'), 'the dialog never opened');
  assert.equal(dselect('Holds on'), null, 'Holds on showed with no machines');
  const name = openDialog()?.querySelector('input');
  name.value = 'plain-memory';
  name.dispatchEvent(new Ev('input', { bubbles: true }));
  const desc = [...(openDialog()?.querySelectorAll('input') || [])].find((i) => i !== name);
  desc.value = 'a fact';
  desc.dispatchEvent(new Ev('input', { bubbles: true }));
  const body = openDialog()?.querySelector('textarea');
  body.value = 'the fact body';
  body.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(30);
  clickButton(doc, 'Save');
  await until(() => posts.length === 1, 'the create never posted');
  assert.equal('machine' in posts[0], false, 'the POST carried a machine with no machines saved');
});

test('the edit dialog names the machine beside Applies and extends the hint only then', async () => {
  memoryApi({
    'GET /api/memories': serveMemories([mem(0, { machine: 'ssh:t1' }), mem(1, { machine: 'shared' })]),
    'GET /api/ssh-targets': { items: [T1] },
  });
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  mount();
  await until(() => rowOf('m-0') && rowOf('m-1'), 'the rows never rendered');

  // Open the ssh memory's row, then its Edit.
  rowOf('m-0').querySelector('button').click();
  await until(() => doc.body.textContent.includes('memory 0 body'), 'the row never opened');
  clickButton(host, 'Edit');
  await until(() => openDialog(), 'the edit dialog never opened');
  const dlg = openDialog();
  assert.ok(dlg.textContent.includes('Build box'), 'the edit dialog never named the machine');
  assert.ok(dlg.textContent.includes('Name, scope, and machine stay'), 'the hint did not mention the machine');
  render(null, host); host = null;

  // A shared memory's edit keeps today's hint and names no machine.
  mount();
  await until(() => rowOf('m-1'), 'the shared row never re-rendered');
  rowOf('m-1').querySelector('button').click();
  await until(() => doc.body.textContent.includes('memory 1 body'), 'the shared row never opened');
  clickButton(host, 'Edit');
  await until(() => openDialog(), 'the second edit dialog never opened');
  const dlg2 = openDialog();
  assert.equal(dlg2.textContent.includes('Name, scope, and machine stay'), false, 'the shared edit claimed a machine stays');
  assert.ok(dlg2.textContent.includes('Name and scope stay'), 'the shared edit lost its hint');
});
