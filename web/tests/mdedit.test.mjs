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
const { state } = await import('../lib/store.js');
const { BoardPane } = await import('../components/board.js');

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
  render(html`<${BoardPane} projectId=${'p1'} open=${open} room=${{ id: 'c1', info: { projectId: 'p1' } }} />`, host);
  return host;
}
const unmount = (host) => { render(null, host); host.remove(); };
const button = (host, label) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === label || b.textContent.trim() === label);

test('a ticket shows its description attachments under the text', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detail([
      { id: 'u_img', name: 'shot.png', mediaType: 'image/png', size: 10 },
      { id: 'u_log', name: 'trace.txt', mediaType: 'text/plain', size: 2048 },
    ]),
    'GET /api/projects/p1/tickets': { tickets: [], total: 0, counts: null },
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  const host = mount({ ref: '1', at: 1 });
  try {
    await sleep(40);
    const img = host.querySelector('img[alt="shot.png"]');
    assert.ok(img, 'the image attachment renders as a thumbnail');
    assert.equal(img.getAttribute('src'), '/api/projects/p1/tickets/1/files/u_img');
    const chip = [...host.querySelectorAll('a')].find((a) => a.textContent.includes('trace.txt'));
    assert.ok(chip && chip.getAttribute('href') === '/api/projects/p1/tickets/1/files/u_log', 'a non-image is a download chip');
    assert.ok(button(host, 'Remove trace.txt'), 'a live ticket offers to remove an attachment');
    assert.ok(button(host, 'Attach'), 'the description offers to attach more');
  } finally { unmount(host); }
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
