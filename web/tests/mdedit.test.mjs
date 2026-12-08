// The board editor's toolbar is text transforms on the selection: what the
// owner gets is the markdown each button writes, and the selection it leaves
// for the next keystroke.
import './register.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mockApi, calls, sleep } from './env.mjs';
import { wrap, prefix, fence, link, continueList } from '../lib/mdedit.js';

test('bold wraps the selection and the same button unwraps it', () => {
  const on = wrap('make this loud', 5, 9, '**');
  assert.equal(on.text, 'make **this** loud');
  assert.equal(on.text.slice(on.start, on.end), 'this', 'the word stays selected');
  const off = wrap(on.text, on.start, on.end, '**');
  assert.equal(off.text, 'make this loud', 'selected inside the markers, it toggles off');
});

test('an empty selection inserts a selected placeholder', () => {
  const r = wrap('a  b', 2, 2, '_', '_', 'italic');
  assert.equal(r.text, 'a _italic_ b');
  assert.equal(r.text.slice(r.start, r.end), 'italic');
});

test('list markers apply to every touched line and toggle off together', () => {
  const src = 'one\ntwo\nthree';
  const on = prefix(src, 0, src.length, 'bullet');
  assert.equal(on.text, '- one\n- two\n- three');
  assert.equal(prefix(on.text, 0, on.text.length, 'bullet').text, src);
  assert.equal(prefix(src, 0, src.length, 'number').text, '1. one\n2. two\n3. three');
  assert.equal(prefix(on.text, 0, on.text.length, 'check').text, '- [ ] one\n- [ ] two\n- [ ] three', 'a bullet becomes a checklist, not "- - [ ]"');
  assert.equal(prefix('title', 2, 2, 'heading').text, '## title', 'the caret alone picks its line');
});

test('a code block fences the selection on lines of its own', () => {
  const r = fence('run go test now', 4, 11);
  assert.equal(r.text, 'run \n```\ngo test\n```\n now');
  assert.equal(r.text.slice(r.start, r.end), 'go test');
});

test('a link selects the url placeholder, or takes a selected url as the target', () => {
  const r = link('see docs', 4, 8);
  assert.equal(r.text, 'see [docs](url)');
  assert.equal(r.text.slice(r.start, r.end), 'url');
  const u = link('https://x.dev', 0, 13);
  assert.equal(u.text, '[link](https://x.dev)');
  assert.equal(u.text.slice(u.start, u.end), 'link');
});

test('Enter continues a list and ends it on an empty item', () => {
  const n = continueList('1. first', 8, 8);
  assert.equal(n.text, '1. first\n2. ');
  const c = continueList('- [x] done', 10, 10);
  assert.equal(c.text, '- [x] done\n- [ ] ', 'the next checkbox starts unchecked');
  const end = continueList('- a\n- ', 6, 6);
  assert.equal(end.text, '- a\n', 'an empty item ends the list');
  assert.equal(continueList('plain', 5, 5), null, 'outside a list Enter is a newline');
});

// ---------- in the board ----------

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state, emit } = await import('../lib/store.js');
const { BoardPane } = await import('../components/board.js');
const { FilePreview } = await import('../components/preview.js');

const detail = (files) => ({
  ticket: {
    id: 'tk_1', number: 1, ref: '#1', title: 'Crash on save', body: 'see the trace', kind: 'bug', status: 'todo', priority: 'high',
    labels: [], files, blocked: false, archived: false, ownerUnread: false, assignee: null, reporter: { kind: 'owner', name: 'owner' },
    createdAt: new Date().toISOString(), updatedAt: new Date().toISOString(),
  },
  comments: [], activity: [], watchers: [],
});

function mount(open) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<div><${BoardPane} projectId=${'p1'} open=${open} room=${{ id: 'c1', info: { projectId: 'p1' } }} /><${FilePreview} /></div>`, host);
  return host;
}
const unmount = (host) => { render(null, host); host.remove(); };
const button = (host, label) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === label || b.textContent.trim() === label);

test('a ticket shows its description attachments under the text', async () => {
  mockApi({
    // The mock matches routes by prefix, so the file URL must come before
    // the ticket detail it sits under.
    'GET /api/projects/p1/tickets/1/files/u_log': 'first line\nsecond line',
    'GET /api/projects/p1/tickets/1': detail([
      { id: 'u_img', name: 'shot.png', mediaType: 'image/png', size: 10 },
      { id: 'u_log', name: 'trace.txt', mediaType: 'text/plain', size: 2048 },
    ]),
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: null },
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  state.preview = null;
  const host = mount({ ref: '1', at: 1 });
  try {
    await sleep(40);
    const img = host.querySelector('img[alt="shot.png"]');
    assert.ok(img, 'the image attachment renders as a thumbnail');
    assert.equal(img.getAttribute('src'), '/api/projects/p1/tickets/1/files/u_img');
    const chip = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('trace.txt'));
    assert.ok(chip, 'a non-image attachment renders as a chip');
    chip.click();
    await sleep(40);
    assert.equal(state.preview?.url, '/api/projects/p1/tickets/1/files/u_log', 'the chip opens the preview for the file');
    assert.equal(state.preview?.name, 'trace.txt');
    const dlg = host.querySelector('dialog');
    assert.ok(dlg?.hasAttribute('open'), 'the preview dialog opens');
    assert.equal(dlg.querySelector('h2')?.textContent, 'trace.txt', 'the dialog is titled with the file name');
    assert.ok(dlg.textContent.includes('first line'), 'the dialog shows the file content');
    const dl = dlg.querySelector('a[download]');
    assert.ok(dl && dl.getAttribute('href').includes('download=1'), 'the dialog keeps its Download action');
    assert.ok(button(host, 'Remove trace.txt'), 'a live ticket offers to remove an attachment');
    assert.ok(button(host, 'Attach'), 'the description offers to attach more');
  } finally {
    state.preview = null;
    emit();
    unmount(host);
  }
});

test('editing the description gets the toolbar, and Bold writes the markers', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detail([]),
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: null },
    'GET /api/projects/p1/conversations': [],
    'PATCH /api/projects/p1/tickets/1': detail([]).ticket,
  });
  const host = mount({ ref: '1', at: 2 });
  try {
    await sleep(40);
    button(host, 'Edit').click();
    await sleep(10);
    const area = host.querySelector('textarea[aria-label="Description"]');
    assert.ok(area, 'the editor opens');
    // The shim keeps a rendered value as an attribute; the browser's control
    // holds it as its value.
    area.value = area.getAttribute('value') ?? area.value;
    assert.equal(area.value, 'see the trace', 'the editor opens on the current body');
    for (const label of ['Bold', 'Italic', 'Heading', 'Bulleted list', 'Numbered list', 'Checklist', 'Code block', 'Link', 'Attach files']) {
      assert.ok(button(host, label), `the toolbar has ${label}`);
    }
    area.setSelectionRange(8, 13);
    button(host, 'Bold').click();
    await sleep(10);
    assert.equal(area.value, 'see the **trace**');
    button(host, 'Save').click();
    await sleep(20);
    const patch = calls.find((c) => c.method === 'PATCH');
    assert.deepEqual(patch?.body, { body: 'see the **trace**' }, 'Save sends the markdown the toolbar wrote');
  } finally { unmount(host); }
});

test('Preview renders the markdown the owner wrote', async () => {
  mockApi({
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: { live: 0, archived: 0, unread: 0, byStatus: {} } },
    'GET /api/projects/p1/conversations': [],
  });
  const host = mount(null);
  try {
    await sleep(30);
    button(host, 'New ticket').click();
    await sleep(10);
    const area = host.querySelector('textarea[aria-label="Description"]');
    area.value = '## Steps';
    area.dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(10);
    [...host.querySelectorAll('[role="tab"]')].find((b) => b.textContent === 'Preview').click();
    await sleep(20);
    assert.ok(host.querySelector('h2'), 'the heading renders in Preview');
    assert.equal(host.querySelector('textarea[aria-label="Description"]'), null, 'Preview replaces the textarea');
  } finally { unmount(host); }
});

test('a new ticket with pasted files goes up as one multipart create', async () => {
  mockApi({
    // The pane opens the new ticket; the more specific route comes first
    // because the mock matches by prefix.
    'GET /api/projects/p1/tickets/2': { ...detail([]), ticket: { ...detail([]).ticket, number: 2, ref: '#2' } },
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: { live: 0, archived: 0, unread: 0, byStatus: {} } },
    'GET /api/projects/p1/conversations': [],
    'POST /api/projects/p1/tickets': [201, { ...detail([]).ticket, number: 2, ref: '#2' }],
  });
  const host = mount(null);
  try {
    await sleep(30);
    button(host, 'New ticket').click();
    await sleep(10);
    const title = host.querySelector('input[aria-label="Title"]');
    title.value = 'Crash on save';
    title.dispatchEvent(new Ev('input', { bubbles: true }));
    const paste = new Ev('paste', { bubbles: true });
    paste.clipboardData = { files: [new File(['stack'], 'trace.txt', { type: 'text/plain' })] };
    host.querySelector('textarea[aria-label="Description"]').dispatchEvent(paste);
    await sleep(10);
    assert.ok(host.textContent.includes('trace.txt'), 'the pasted file waits as a chip');
    button(host, 'Create ticket').click();
    await sleep(30);
    const create = calls.find((c) => c.method === 'POST' && c.url === '/api/projects/p1/tickets');
    assert.ok(create?.body instanceof FormData, 'the create is multipart');
    assert.equal(JSON.parse(create.body.get('ticket')).title, 'Crash on save');
    assert.equal(create.body.getAll('files').length, 1);
    assert.equal(create.body.get('files').name, 'trace.txt');
  } finally { unmount(host); }
});

test('a new ticket can start on a new agent, and a failed spawn still opens it with a warning', async () => {
  const spawned = { ...detail([]).ticket, number: 2, ref: '#2', title: 'Spawn the fix' };
  let answerCreate;
  mockApi({
    // The more specific route comes first because the mock matches by prefix.
    'GET /api/projects/p1/tickets/2': { ...detail([]), ticket: spawned },
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: { live: 0, archived: 0, unread: 0, byStatus: {} } },
    'GET /api/conversations': { data: [] },
    'POST /api/projects/p1/tickets': () => new Promise((resolve) => {
      answerCreate = () => resolve([201, { ...spawned, newAgentError: 'the ticket changed, but the new agent could not be assigned: the runtime refused' }]);
    }),
  });
  state.projectThreads = { p1: [] };
  state.toasts = [];
  const host = mount(null);
  try {
    await sleep(30);
    button(host, 'New ticket').click();
    await sleep(10);
    const picker = host.querySelector('select[aria-label="Assignee"]');
    assert.ok(picker?._slim.data.some((o) => o.value === 'new' && o.text === 'New agent'), 'the assignee picker offers New agent');
    picker._slim.events.afterChange([{ value: 'new' }]);
    await sleep(10);
    const title = host.querySelector('input[aria-label="Title"]');
    title.value = 'Spawn the fix';
    title.dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(10);
    button(host, 'Create ticket').click();
    await sleep(10);
    assert.equal(button(host, 'Create ticket').hasAttribute('disabled'), true, 'Create stays disabled while the spawn runs');
    answerCreate();
    await sleep(40);
    const create = calls.find((c) => c.method === 'POST' && c.url === '/api/projects/p1/tickets');
    assert.equal(create?.body.assignee, 'new', 'the create carries the new-agent sentinel');
    const warn = state.toasts.find((t) => t.kind === 'warning');
    assert.ok(warn?.message.includes('#2 created'), 'the partial success warns with the ref');
    assert.ok(warn.message.includes('could not be assigned'), 'the warning carries the spawn failure');
    assert.ok(host.textContent.includes('Spawn the fix'), 'the created ticket still opens');
  } finally { unmount(host); }
});

test('picking New agent on a ticket waits for the spawn, then warns when it fails', async () => {
  let answer;
  mockApi({
    'GET /api/projects/p1/tickets/1': detail([]),
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: null },
    'GET /api/conversations': { data: [] },
    'PATCH /api/projects/p1/tickets/1': () => new Promise((resolve) => {
      answer = () => resolve([200, { ...detail([]).ticket, newAgentError: 'the ticket changed, but the new agent could not be assigned: spawn refused' }]);
    }),
  });
  state.projectThreads = { p1: [] };
  state.toasts = [];
  const host = mount({ ref: '1', at: 4 });
  try {
    await sleep(40);
    const picker = host.querySelector('select[aria-label="Assignee"]');
    assert.ok(picker?._slim.data.some((o) => o.value === 'new' && o.text === 'New agent'), 'the assignee picker offers New agent');
    picker._slim.events.afterChange([{ value: 'new' }]);
    await sleep(20);
    assert.deepEqual(calls.find((c) => c.method === 'PATCH')?.body, { assignee: 'new' }, 'the pick sends only the assignee sentinel');
    assert.ok(host.textContent.includes('Starting a new agent'), 'the pending line shows while the room spawns');
    assert.equal(host.querySelector('select[aria-label="Assignee"]')._slim.disabled, true, 'the assignee select is disabled while the spawn runs');
    answer();
    await sleep(60);
    const warn = state.toasts.find((t) => t.kind === 'warning');
    assert.ok(warn?.message.includes('could not be assigned'), 'the failed spawn warns');
    assert.ok(!host.textContent.includes('Starting a new agent'), 'the pending line clears');
    assert.equal(host.querySelector('select[aria-label="Assignee"]')._slim.disabled, false, 'the select re-enables');
    assert.ok(calls.filter((c) => c.method === 'GET' && c.url.split('?')[0] === '/api/projects/p1/tickets/1').length >= 2, 'the ticket reloads after the write');
    assert.equal(host.querySelector('select[aria-label="Assignee"]')._slim.data.find((o) => o.selected)?.value, 'none', 'the assignee stays unassigned — nothing was invented');
  } finally { unmount(host); }
});

test('a successful new-agent assignment lands on the ticket without a warning', async () => {
  let assigned = false;
  let answer;
  // The actor name differs from the room's label so the picker's selected
  // text shows which source answered: '@spawned' is the refreshed thread
  // list, '@spawned-agent' would be the ticket's own fallback option.
  const spawned = { kind: 'thread', id: 'c_new', name: 'spawned-agent' };
  mockApi({
    'GET /api/projects/p1/tickets/1': () => assigned
      ? { ...detail([]), ticket: { ...detail([]).ticket, assignee: spawned } }
      : detail([]),
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: null },
    'GET /api/conversations': () => ({ data: assigned ? [{ id: 'c_new', label: 'spawned', title: 'Spawned room' }] : [] }),
    'PATCH /api/projects/p1/tickets/1': () => new Promise((resolve) => {
      answer = () => resolve([200, { ...detail([]).ticket, assignee: spawned }]);
    }),
  });
  state.projectThreads = { p1: [] };
  state.toasts = [];
  const host = mount({ ref: '1', at: 5 });
  try {
    await sleep(40);
    const picker = host.querySelector('select[aria-label="Assignee"]');
    picker._slim.events.afterChange([{ value: 'new' }]);
    await sleep(20);
    assert.ok(host.textContent.includes('Starting a new agent'), 'the pending line shows while the room spawns');
    assigned = true;
    answer();
    await sleep(80);
    assert.ok(!state.toasts.some((t) => t.kind === 'warning'), 'a successful spawn does not warn');
    assert.ok(state.projectThreads.p1?.some((x) => x.id === 'c_new'), 'the project thread list refreshed with the spawned room');
    const picked = host.querySelector('select[aria-label="Assignee"]')._slim.data.find((o) => o.selected);
    assert.equal(picked?.value, 'c_new', 'the assignee select shows the spawned thread');
    assert.equal(picked?.text, '@spawned', 'the option came from the refreshed thread list, not the fallback');
    assert.ok(!host.textContent.includes('Starting a new agent'), 'the pending line clears');
  } finally { unmount(host); }
});

test('a thread list that still lacks the spawned room falls back to the ticket assignee', async () => {
  let assigned = false;
  let answer;
  const spawned = { kind: 'thread', id: 'c_new', name: 'spawned-agent' };
  mockApi({
    'GET /api/projects/p1/tickets/1': () => assigned
      ? { ...detail([]), ticket: { ...detail([]).ticket, assignee: spawned } }
      : detail([]),
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: null },
    'GET /api/conversations': { data: [] },
    'PATCH /api/projects/p1/tickets/1': () => new Promise((resolve) => {
      answer = () => resolve([200, { ...detail([]).ticket, assignee: spawned }]);
    }),
  });
  state.projectThreads = { p1: [] };
  state.toasts = [];
  const host = mount({ ref: '1', at: 6 });
  try {
    await sleep(40);
    host.querySelector('select[aria-label="Assignee"]')._slim.events.afterChange([{ value: 'new' }]);
    await sleep(20);
    assigned = true;
    answer();
    await sleep(80);
    assert.ok(!state.projectThreads.p1?.some((x) => x.id === 'c_new'), 'the refresh found no spawned room');
    const picked = host.querySelector('select[aria-label="Assignee"]')._slim.data.find((o) => o.selected);
    assert.equal(picked?.value, 'c_new', 'the select still lands on the spawned thread');
    assert.equal(picked?.text, '@spawned-agent', 'the fallback option names the assignee from the ticket, not blank');
  } finally { unmount(host); }
});
