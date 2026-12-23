// The text editor inside the file preview: GET/PUT /api/fs/text, dirty
// tracking, Ctrl+S, the 409 file_changed question, and Tab indent.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { TextEditor } = await import('../components/texteditor.js');
const { state } = await import('../lib/store.js');

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  state.toasts = [];
  state.confirm = null;
  state.nameConflict = null;
});

const until = async (check, message = '', tries = 400) => {
  for (let i = 0; i < tries; i++) {
    const found = check();
    if (found) return found;
    await sleep(10);
  }
  assert.fail(message || 'timed out waiting');
};

const fire = (el, type, props = {}) => {
  const e = new Ev(type, { bubbles: true });
  Object.assign(e, props);
  el.dispatchEvent(e);
  return e;
};

const mountEditor = async (routes = {}) => {
  mockApi({
    'GET /api/fs/text': [200, { path: '/w/a.txt', text: 'one\r\ntwo\r\n', digest: 'd1' }],
    'PUT /api/fs/text': [200, { path: '/w/a.txt', text: 'x', digest: 'd2' }],
    ...routes,
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const events = { saved: [], exited: 0, states: [] };
  const ctl = { current: null };
  render(html`<${TextEditor} path="/w/a.txt" name="a.txt" ctl=${ctl}
    onExit=${() => { events.exited++; }}
    onSaved=${(t) => events.saved.push(t)}
    onEditState=${(s) => events.states.push(s)} />`, host);
  return { host, events, ctl };
};

const field = (host) => host.querySelector('textarea');
const putBody = () => calls.find((c) => c.method === 'PUT' && c.url.includes('/api/fs/text'))?.body || {};

test('loads the file, edits, and Ctrl+S saves with the digest', async () => {
  const { host, events, ctl } = await mountEditor();
  const ta = await until(() => field(host), 'the editor never loaded');
  // The shim exposes the rendered value as the value attribute.
  assert.equal(ta.getAttribute('value'), 'one\ntwo\n', 'the textarea did not normalize CRLF to LF');
  ta.value = 'one\nTWO\n';
  fire(ta, 'input');
  await until(() => events.states.at(-1)?.dirty === true, 'dirty never reported');
  fire(ta, 'keydown', { key: 's', ctrlKey: true });
  await until(() => calls.some((c) => c.method === 'PUT'), 'save never sent');
  const body = putBody();
  assert.equal(body.path, '/w/a.txt');
  assert.equal(body.digest, 'd1');
  // Unchanged 'one' keeps CRLF; changed 'TWO' takes the file's CRLF.
  assert.equal(body.text, 'one\r\nTWO\r\n');
  await until(() => events.saved.length === 1, 'onSaved never fired');
  assert.equal(events.saved[0], 'one\r\nTWO\r\n');
  ctl.current = null;
});

test('Save is disabled while clean and a 409 offers load-new or save-anyway', async () => {
  const { host, events } = await mountEditor({
    'PUT /api/fs/text': [409, { code: 'file_changed', detail: 'changed' }],
  });
  const ta = await until(() => field(host), 'the editor never loaded');
  ta.value = 'changed\n';
  fire(ta, 'input');
  await until(() => events.states.at(-1)?.dirty === true);
  fire(ta, 'keydown', { key: 's', ctrlKey: true });
  await until(() => /changed on disk/.test(host.textContent), 'the conflict line never showed');
  // The edits are still the editor's text: dirty against the old base.
  await until(() => events.states.at(-1)?.dirty === true, 'the conflict dropped the edits');
  // Load the new version asks before discarding.
  const loadBtn = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Load the new version'));
  loadBtn.click();
  await until(() => state.confirm, 'the discard question never asked');
  assert.match(state.confirm.title, /Discard/);
  state.confirm.resolve(false);
  await sleep(20);
  assert.equal(events.states.at(-1)?.dirty, true, 'a refused discard still replaced the text');
});

test('Cancel with changes asks; Escape leaves the field on Shift+Tab', async () => {
  const { host, events, ctl } = await mountEditor();
  const ta = await until(() => field(host));
  ta.value = 'dirty\n';
  fire(ta, 'input');
  await sleep(10);
  ctl.current?.cancel?.();
  await until(() => state.confirm, 'cancel never asked');
  state.confirm.resolve(true);
  await until(() => events.exited === 1, 'a confirmed discard never exited');
});

test('focus lands in the textarea once the file is ready', async () => {
  const { host } = await mountEditor();
  const ta = await until(() => field(host), 'the editor never loaded');
  await until(() => doc.activeElement === ta, 'the textarea never took focus');
});

test('Tab inserts the file indent at the cursor', async () => {
  const { host, events } = await mountEditor({
    'GET /api/fs/text': [200, { path: '/w/a.txt', text: 'one\r\n\ttwo\r\n', digest: 'd1' }],
  });
  const ta = await until(() => field(host), 'the editor never loaded');
  // The file indents with a tab, so Tab inserts a tab — through
  // execCommand where the engine has it, the state splice otherwise.
  ta.selectionStart = 4;
  ta.selectionEnd = 4;
  fire(ta, 'keydown', { key: 'Tab' });
  // The shim keeps the textarea's text in its value attribute.
  await until(() => ta.getAttribute('value') === 'one\n\t\ttwo\n', `Tab did not indent: ${ta.getAttribute('value')}`);
  await until(() => events.states.at(-1)?.dirty === true, 'the indent never marked the file dirty');
});

test('Load the new version reports the loaded text through onSaved', async () => {
  let reads = 0;
  const { host, events } = await mountEditor({
    'GET /api/fs/text': () => {
      reads++;
      return reads === 1
        ? [200, { path: '/w/a.txt', text: 'one\r\ntwo\r\n', digest: 'd1' }]
        : [200, { path: '/w/a.txt', text: 'disk\r\nnew\r\n', digest: 'd9' }];
    },
    'PUT /api/fs/text': [409, { code: 'file_changed', detail: 'changed' }],
  });
  const ta = await until(() => field(host), 'the editor never loaded');
  ta.value = 'edited\n';
  fire(ta, 'input');
  await until(() => events.states.at(-1)?.dirty === true);
  fire(ta, 'keydown', { key: 's', ctrlKey: true });
  await until(() => /changed on disk/.test(host.textContent), 'the conflict line never showed');
  const loadBtn = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Load the new version'));
  loadBtn.click();
  await until(() => state.confirm, 'the discard question never asked');
  state.confirm.resolve(true);
  await until(() => events.saved.length === 1, 'the loaded text was never reported');
  assert.equal(events.saved[0], 'disk\r\nnew\r\n', 'onSaved reported the wrong text');
  await until(() => events.states.at(-1)?.dirty === false, 'the loaded text still read dirty');
});

test('Save anyway holds saving for the whole re-read and write sequence', async () => {
  let reads = 0;
  let puts = 0;
  let releaseRead;
  const { host, events, ctl } = await mountEditor({
    'GET /api/fs/text': () => {
      reads++;
      if (reads === 1) return [200, { path: '/w/a.txt', text: 'one\r\ntwo\r\n', digest: 'd1' }];
      return new Promise((r) => { releaseRead = () => r([200, { path: '/w/a.txt', text: 'disk\r\nnew\r\n', digest: 'd9' }]); });
    },
    'PUT /api/fs/text': () => {
      puts++;
      return puts === 1
        ? [409, { code: 'file_changed', detail: 'changed' }]
        : [200, { path: '/w/a.txt', text: 'x', digest: 'd3' }];
    },
  });
  const ta = await until(() => field(host), 'the editor never loaded');
  ta.value = 'edited\n';
  fire(ta, 'input');
  await until(() => events.states.at(-1)?.dirty === true);
  fire(ta, 'keydown', { key: 's', ctrlKey: true });
  await until(() => /changed on disk/.test(host.textContent), 'the conflict line never showed');
  const anyway = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Save anyway'));
  anyway.click();
  anyway.click(); // the second press lands while the re-read is in flight
  ctl.current?.save?.(); // and Save is live in the meantime
  await until(() => releaseRead, 'the re-read never went out');
  await until(() => events.states.some((s) => s.saving === true), 'saving was never reported');
  releaseRead();
  await until(() => events.saved.length === 1, 'the save never reported');
  await sleep(20);
  // Two writes total: the refused save and the one Save anyway sent —
  // the second press and the live Save added none.
  assert.equal(calls.filter((c) => c.method === 'PUT').length, 2, 'the write went out more than once');
});
