// The project editor carries the owner's instructions for every thread in the
// project (#58). What the owner sees: a multiline field with the standing
// explanations, a byte counter that appears only as the cap comes into view and
// blocks an over-cap save, a full edit that always sends the text — leaving it
// out would clear it, and an undo that brings the instructions back — plus a
// conflict that keeps the draft while the editor re-reads the stored project.
// The memory switches default on, write both scopes independently, and undo
// brings back the values the deleted project had.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { ProjectDialog, ProjectEditor } from '../components/projects.js';
import { Toasts } from '../components/ui.js';

const fire = (el, type, props = {}) => {
  const e = new Ev(type, { bubbles: true });
  Object.assign(e, props);
  el.dispatchEvent(e);
  return e;
};
const byText = (root, tag, text) => [...root.querySelectorAll(tag)].find((el) => el.textContent.trim() === text);
const field = (root) => root.querySelector('textarea');
const fieldValue = (el) => el?.value ?? el?.getAttribute?.('value');
const type = (el, text) => { el.value = text; fire(el, 'input'); };
const counter = (root) => [...root.querySelectorAll('span')].find((el) => el.textContent.includes('/ 16 KB'));
const saveButton = (root) => byText(root, 'button', 'Save');
const switchFor = (root, label) => [...root.querySelectorAll('button')]
  .find((el) => el.getAttribute('role') === 'switch' && el.getAttribute('aria-label') === label);

const project = (over = {}) => ({
  id: 'p_1', name: 'Site', folders: ['/work/site'], pinned: false, instructions: '',
  memoryGlobalEnabled: true, memoryProjectEnabled: true,
  threads: 2, createdAt: '2026-11-01T09:00:00Z', updatedAt: '2026-12-01T09:00:00Z', ...over,
});

// serve is the server's side: project reads, the folder browser the new-project
// dialog opens on, and both writes answering the document they were sent.
function serve(over = {}) {
  mockApi({
    'GET /api/projects': { data: [project()] },
    'GET /api/conversations': { data: [] },
    'GET /api/fs/browse': { path: '/work', parent: '/', roots: [], truncated: false, entries: [] },
    'POST /api/projects': (call) => ({ ...project({ id: 'p_new' }), ...call.body }),
    'PUT /api/projects/p_1': (call) => ({ ...project(), ...call.body }),
    'DELETE /api/projects/p_1': { released: ['c_1'] },
    'POST /api/projects/p_1/restore': (call) => ({ project: { ...project(), ...call.body }, rejoined: ['c_1'] }),
    ...over,
  });
}

function mount(p) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ProjectDialog} project=${p} onClose=${() => {}} />`, host);
  return host;
}

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  state.projects = { status: 'ready', error: null, items: [project()] };
  state.projectEdit = null;
  serve();
});

test('a new project carries the instructions field and sends the text exactly as typed', async () => {
  const host = mount({ isNew: true, name: '', folders: ['/work/site'], pinned: false, instructions: '' });
  await sleep(30);
  const area = field(host);
  assert.ok(area, 'the editor has a multiline instructions field');
  assert.equal(area.getAttribute('rows'), '6');
  assert.equal(area.getAttribute('placeholder'),
    'Optional — e.g. "Answer in Indonesian. Run make check before saying a change is done."');
  assert.ok(host.textContent.includes('Every thread in this project follows these from its next turn.'),
    'the field says what the instructions reach');
  assert.ok(host.textContent.includes("Your message in a thread and NusaShell's access rules still come first."),
    'and what outranks them');

  type(area, '  Answer in Indonesian.\n');
  await sleep(10);
  assert.equal(counter(host), undefined, 'a short instruction shows no budget');
  fire(byText(host, 'button', 'Create project'), 'click', { detail: 0 });
  await sleep(30);
  const write = calls.find((c) => c.method === 'POST' && c.url === '/api/projects');
  assert.ok(write, 'the dialog created the project');
  assert.equal(write.body.instructions, '  Answer in Indonesian.\n', 'the text is sent as written, whitespace included');
  render(null, host);
  host.remove();
});

test('the memory switches default on for a new project and write each scope independently', async () => {
  const host = mount({ isNew: true, name: '', folders: ['/work/site'] });
  await sleep(30);
  const globalSwitch = switchFor(host, 'Enable global memory');
  const projectSwitch = switchFor(host, 'Enable project memory');
  assert.ok(globalSwitch && projectSwitch, 'both memory switches render');
  assert.equal(globalSwitch.getAttribute('aria-checked'), 'true', 'global memory starts on');
  assert.equal(projectSwitch.getAttribute('aria-checked'), 'true', 'project memory starts on');
  assert.ok(host.textContent.includes('Turning a scope off does not delete its saved memories'),
    'the switches say saved memories are kept');

  fire(projectSwitch, 'click', { detail: 0 });
  await sleep(10);
  assert.equal(switchFor(host, 'Enable project memory').getAttribute('aria-checked'), 'false', 'the project scope toggles alone');
  fire(byText(host, 'button', 'Create project'), 'click', { detail: 0 });
  await sleep(30);
  const write = calls.find((c) => c.method === 'POST' && c.url === '/api/projects');
  assert.equal(write.body.memoryGlobalEnabled, true, 'the global scope stayed on');
  assert.equal(write.body.memoryProjectEnabled, false, 'the project scope wrote off');
  render(null, host);
  host.remove();
});

test('an edit reads the stored memory switches, marks a toggle unsaved, and writes both booleans', async () => {
  const stored = project({ memoryGlobalEnabled: false, memoryProjectEnabled: true });
  const host = mount(stored);
  await sleep(30);
  assert.equal(switchFor(host, 'Enable global memory').getAttribute('aria-checked'), 'false');
  assert.equal(switchFor(host, 'Enable project memory').getAttribute('aria-checked'), 'true');
  assert.equal(host.textContent.includes('Unsaved changes'), false, 'stored memory switches are not dirty');

  fire(switchFor(host, 'Enable global memory'), 'click', { detail: 0 });
  await sleep(10);
  assert.equal(host.textContent.includes('Unsaved changes'), true, 'a memory toggle marks the draft');
  fire(saveButton(host), 'click', { detail: 0 });
  await sleep(30);
  const write = calls.find((c) => c.method === 'PUT' && c.url === '/api/projects/p_1');
  assert.equal(write.body.memoryGlobalEnabled, true, 'the toggled global scope wrote on');
  assert.equal(write.body.memoryProjectEnabled, true, 'the untouched project scope stayed explicit');
  render(null, host);
  host.remove();
});

test('an edit starts from the stored instructions, marks the draft unsaved, and always sends them', async () => {
  const stored = project({ instructions: 'Run make check before saying a change is done.' });
  state.projects = { status: 'ready', error: null, items: [stored] };
  const host = mount(stored);
  await sleep(30);
  const area = field(host);
  assert.equal(fieldValue(area), 'Run make check before saying a change is done.');
  assert.equal(host.textContent.includes('Unsaved changes'), false, 'an untouched editor is not dirty');

  type(area, 'Answer in Indonesian.');
  await sleep(10);
  assert.equal(host.textContent.includes('Unsaved changes'), true, 'a changed instruction marks the draft');

  fire(saveButton(host), 'click', { detail: 0 });
  await sleep(30);
  const write = calls.find((c) => c.method === 'PUT' && c.url === '/api/projects/p_1');
  assert.ok(write, 'the dialog saved the edit');
  assert.equal(write.body.instructions, 'Answer in Indonesian.', 'a full edit always carries the instructions');
  assert.equal(write.body.updatedAt, stored.updatedAt, 'against the project the editor read');
  render(null, host);
  host.remove();
});

test('the byte counter appears near the cap and an over-cap draft cannot be saved', async () => {
  const host = mount(project());
  await sleep(30);
  const area = field(host);

  type(area, 'x'.repeat(13107)); // 79.99% of 16384: still out of view
  await sleep(10);
  assert.equal(counter(host), undefined, 'the counter stays out of view below four fifths');

  type(area, 'x'.repeat(13108));
  await sleep(10);
  const near = counter(host);
  assert.ok(near, 'the counter appears at four fifths of the cap');
  assert.equal(near.textContent.trim(), '13 / 16 KB');
  assert.equal(near.classList.contains('text-bad'), false, 'a draft under the cap is not an error');
  assert.equal(saveButton(host).hasAttribute('disabled'), false);

  type(area, 'x'.repeat(16385));
  await sleep(10);
  const over = counter(host);
  assert.equal(over.textContent.includes('17 / 16 KB'), true, 'the counter reads past the cap');
  assert.equal(over.textContent.includes('Too long — trim to 16 KB to save.'), true);
  assert.equal(over.classList.contains('text-bad'), true, 'an over-cap draft is called out');
  assert.equal(saveButton(host).hasAttribute('disabled'), true, 'an over-cap draft is not saveable');

  type(area, 'x'.repeat(16384));
  await sleep(10);
  assert.equal(counter(host).textContent.includes('Too long'), false, 'exactly the cap is allowed');
  assert.equal(saveButton(host).hasAttribute('disabled'), false);
  render(null, host);
  host.remove();
});

test('a 409 keeps the draft, says the project changed elsewhere, and the next save uses the re-read project', async () => {
  const stored = project({ instructions: 'A' });
  const theirs = project({ updatedAt: '2026-12-02T10:00:00Z', instructions: 'B' });
  let writes = 0;
  state.projects = { status: 'ready', error: null, items: [stored] };
  state.projectEdit = stored;
  serve({
    // The project as someone else left it: the editor's re-read after the
    // conflict sees this one.
    'GET /api/projects': { data: [theirs] },
    'PUT /api/projects/p_1': (call) => {
      writes++;
      return writes === 1
        ? [409, { code: 'conflict', detail: 'the project was changed elsewhere — reload it and try again' }]
        : { ...theirs, ...call.body };
    },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ProjectEditor} />`, host);
  await sleep(30);
  const area = field(host);
  type(area, 'my draft');
  await sleep(10);

  fire(saveButton(host), 'click', { detail: 0 });
  await sleep(50);
  assert.ok(host.textContent.includes('Changed elsewhere'), 'the conflict is named');
  assert.ok(host.textContent.includes('Your draft is still here'), 'and says the draft survived');
  assert.equal(host.textContent.includes('Could not save'), false, 'a conflict is not a generic failure');
  assert.equal(fieldValue(field(host)), 'my draft', 'the draft is never reset on failure');
  assert.ok(calls.some((c) => c.method === 'GET' && c.url === '/api/projects'), 'the editor re-read the projects after the conflict');
  assert.equal(state.projects.items[0].updatedAt, theirs.updatedAt, 'the stored project the editor now follows is theirs');

  fire(saveButton(host), 'click', { detail: 0 });
  await sleep(50);
  assert.equal(writes, 2, 'Save again wrote the project');
  const second = calls.filter((c) => c.method === 'PUT' && c.url === '/api/projects/p_1')[1];
  assert.equal(second.body.updatedAt, theirs.updatedAt, 'the retry carries the conflict token it re-read');
  assert.equal(second.body.instructions, 'my draft', 'and the draft it kept');
  render(null, host);
  host.remove();
});

test('any other failure keeps the draft and keeps saying Could not save', async () => {
  serve({ 'PUT /api/projects/p_1': [500, { code: 'internal', detail: 'the disk is full' }] });
  const host = mount(project({ instructions: 'A' }));
  await sleep(30);
  type(field(host), 'a draft worth keeping');
  await sleep(10);
  fire(saveButton(host), 'click', { detail: 0 });
  await sleep(50);
  assert.ok(host.textContent.includes('Could not save'), 'the generic failure block is shown');
  assert.equal(host.textContent.includes('Changed elsewhere'), false, 'a 500 is not a conflict');
  assert.equal(fieldValue(field(host)), 'a draft worth keeping', 'the draft survives the failure');
  render(null, host);
  host.remove();
});

test('while the save runs the field, memory/pin switches, and Cancel are disabled', async () => {
  let release;
  serve({
    'PUT /api/projects/p_1': () => new Promise((resolve) => {
      release = () => resolve({ ...project(), instructions: 'slow' });
    }),
  });
  const host = mount(project());
  await sleep(30);
  type(field(host), 'slow');
  await sleep(10);
  fire(saveButton(host), 'click', { detail: 0 });
  await sleep(20);
  assert.equal(field(host).hasAttribute('disabled'), true, 'the field cannot be edited mid-save');
  assert.equal(switchFor(host, 'Enable global memory').hasAttribute('disabled'), true, 'the global memory switch cannot change mid-save');
  assert.equal(switchFor(host, 'Enable project memory').hasAttribute('disabled'), true, 'the project memory switch cannot change mid-save');
  assert.equal(switchFor(host, 'Pin project').hasAttribute('disabled'), true, 'the pin switch cannot change mid-save');
  assert.equal(byText(host, 'button', 'Cancel').hasAttribute('disabled'), true, 'and the dialog cannot be closed under it');
  release();
  await sleep(40);
  render(null, host);
  host.remove();
});

test('undoing a delete restores the project with its instructions and memory switches', async () => {
  const stored = project({ instructions: 'Answer in Indonesian.', memoryGlobalEnabled: false, memoryProjectEnabled: true });
  state.projects = { status: 'ready', error: null, items: [stored] };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<div><${ProjectDialog} project=${stored} onClose=${() => {}} /><${Toasts} /></div>`, host);
  await sleep(30);
  fire(byText(host, 'button', 'Delete'), 'click', { detail: 0 });
  await sleep(10);
  fire(byText(host, 'button', 'Delete'), 'click', { detail: 0 });
  await sleep(50);
  const undo = [...doc.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Undo');
  assert.ok(undo, 'the delete offered an undo');
  fire(undo, 'click', { detail: 0 });
  await sleep(50);
  const restore = calls.find((c) => c.method === 'POST' && c.url === '/api/projects/p_1/restore');
  assert.ok(restore, 'the undo restored the project');
  assert.equal(restore.body.instructions, 'Answer in Indonesian.', 'the undo brings the instructions back');
  assert.equal(restore.body.memoryGlobalEnabled, false, 'and the stored global-memory switch');
  assert.equal(restore.body.memoryProjectEnabled, true, 'and the stored project-memory switch');
  assert.deepEqual(restore.body.released, ['c_1']);
  render(null, host);
  host.remove();
});

test('the local-models switch defaults off, shows its hint only while on, and writes the flag', async () => {
  const host = mount({ isNew: true, name: '', folders: ['/work/site'] });
  await sleep(30);
  const sw = switchFor(host, 'Local models only');
  assert.ok(sw, 'the local models switch renders');
  assert.equal(sw.getAttribute('aria-checked'), 'false', 'local models only starts off');
  assert.ok(host.textContent.includes('stay on this computer'), 'the hint renders under the toggle');
  assert.equal(host.textContent.includes('can still send data out'), false, 'the sides line waits for the switch');

  fire(sw, 'click', { detail: 0 });
  await sleep(10);
  assert.equal(switchFor(host, 'Local models only').getAttribute('aria-checked'), 'true');
  assert.ok(host.textContent.includes('can still send data out'), 'the sides line shows while on');
  fire(byText(host, 'button', 'Create project'), 'click', { detail: 0 });
  await sleep(30);
  const write = calls.find((c) => c.method === 'POST' && c.url === '/api/projects');
  assert.equal(write.body.localModelsOnly, true, 'the switch wrote on');
  render(null, host);
  host.remove();
});

test('an edit reads the stored local-models flag and the undo restore carries it', async () => {
  const stored = project({ localModelsOnly: true });
  state.projects = { status: 'ready', error: null, items: [stored] };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<div><${ProjectDialog} project=${stored} onClose=${() => {}} /><${Toasts} /></div>`, host);
  await sleep(30);
  assert.equal(switchFor(host, 'Local models only').getAttribute('aria-checked'), 'true', 'the stored flag reads on');
  fire(byText(host, 'button', 'Delete'), 'click', { detail: 0 });
  await sleep(10);
  fire(byText(host, 'button', 'Delete'), 'click', { detail: 0 });
  await sleep(50);
  const undo = [...doc.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Undo');
  fire(undo, 'click', { detail: 0 });
  await sleep(50);
  const restore = calls.find((c) => c.method === 'POST' && c.url === '/api/projects/p_1/restore');
  assert.equal(restore.body.localModelsOnly, true, 'the undo restores the flag');
  render(null, host);
  host.remove();
});
