// The document page reads the listener's /_ns API and refreshes in place
// on the change stream: a rewrite swaps the text without remounting, a
// live change never replaces unsaved edits (the banner offers Reload or
// Save a copy instead), a 409 save raises the same banner, a save followed
// by a foreign change raises the saved-then-changed banner, and a gone
// file gets its own state.
import './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test, beforeEach } from 'node:test';
import assert from 'node:assert/strict';
import { mockApi, calls, sleep } from './env.mjs';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { DocPage } = await import('../components/docpage.js');

// EventSource is not in the shim; the stub records each stream so a test
// can deliver change and gone the way the listener does.
const streams = [];
globalThis.EventSource = class {
  constructor(url) {
    this.url = url;
    this.map = {};
    streams.push(this);
  }
  addEventListener(type, fn) { (this.map[type] ||= []).push(fn); }
  close() {}
  fire(type, data = {}) { for (const fn of this.map[type] || []) fn({ data: JSON.stringify(data) }); }
};

const META = { name: 'notes.md', path: '/tmp/notes.md', kind: 'markdown', size: 20, version: '20-1', editable: true };

// The listener always answers JSON routes with an application/json body;
// the fetch double only forwards a Response untouched, so the test's own
// answers carry the header the client reads.
const jsonRes = (body, status = 200) => new Response(
  body === null ? null : JSON.stringify(body),
  { status, headers: { 'content-type': 'application/json' } },
);

let textBody;
let putReply;
beforeEach(() => {
  streams.length = 0;
  calls.length = 0;
  doc.documentElement.removeAttribute('data-ready');
  textBody = { text: '# Hello', revision: 'r1' };
  putReply = () => [200, { revision: 'r2' }];
  mockApi({
    'GET /_ns/meta': () => jsonRes(META),
    'GET /_ns/text': () => jsonRes(textBody),
    'PUT /_ns/text': (call) => {
      if (call.body?.copy) return jsonRes({ path: '/tmp/notes copy.md', revision: 'rc' });
      const [status, body] = putReply();
      return jsonRes(body, status);
    },
    'POST /_ns/dirty': () => jsonRes(null, 204),
  });
});

function mount(vnode) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(vnode, host);
  return host;
}
function unmount(host) { render(null, host); host.remove(); }
function click(el) {
  const e = new Ev('click', { bubbles: true });
  e.button = 0;
  el.dispatchEvent(e);
  return e;
}
async function until(check, ms = 3000) {
  for (let t = 0; t < ms; t += 20) {
    const found = check();
    if (found) return found;
    await sleep(20);
  }
  return check();
}
const button = (host, label) => [...host.querySelectorAll('button')]
  .find((b) => b.textContent.includes(label));

async function openEditor(host) {
  await until(() => doc.documentElement.dataset.ready === '1');
  click(button(host, 'Edit'));
  await until(() => host.querySelector('textarea'));
  return host.querySelector('textarea');
}
async function type(ta, value) {
  ta.value = value;
  ta.dispatchEvent(new Ev('input', { bubbles: true }));
  await until(() => calls.some((c) => c.method === 'POST' && c.url.startsWith('/_ns/dirty') && c.body?.dirty === true));
}

test('loads meta and text, marks ready, and titles the file', async () => {
  const host = mount(html`<${DocPage} />`);
  await until(() => doc.documentElement.dataset.ready === '1');
  assert.equal(doc.title, 'notes.md');
  assert.ok(host.textContent.includes('Hello'));
  unmount(host);
});

test('a change event rereads the file without remounting the view', async () => {
  const host = mount(html`<${DocPage} />`);
  await until(() => doc.documentElement.dataset.ready === '1');
  const md = host.querySelector('.md');
  assert.ok(md?.textContent.includes('Hello'));
  textBody = { text: '# Bye', revision: 'r2' };
  streams[0].fire('change', { version: '20-2' });
  await until(() => host.querySelector('.md')?.textContent.includes('Bye'));
  assert.equal(host.querySelector('.md'), md, 'the markdown view remounted');
  unmount(host);
});

test('dirty edits are reported and a live change raises the banner without replacing them', async () => {
  const host = mount(html`<${DocPage} />`);
  const ta = await openEditor(host);
  await type(ta, '# Edited');
  textBody = { text: '# Disk version', revision: 'r9' };
  streams[0].fire('change', { version: '20-3' });
  await until(() => host.textContent.includes('This file changed on disk. Your edits are not saved.'));
  assert.equal(host.querySelector('textarea')?.value, '# Edited', 'the live change replaced unsaved edits');
  assert.ok(button(host, 'Reload'), 'the banner lost its Reload button');
  assert.ok(button(host, 'Save a copy'), 'the banner lost its Save a copy button');
  unmount(host);
});

test('a 409 save raises the same changed-on-disk banner', async () => {
  const host = mount(html`<${DocPage} />`);
  const ta = await openEditor(host);
  await type(ta, '# Edited');
  putReply = () => [409, { code: 'file_changed', detail: 'the file changed' }];
  const save = await until(() => {
    const b = button(host, 'Save');
    return b && !b.disabled ? b : null;
  });
  click(save);
  await until(() => host.textContent.includes('This file changed on disk. Your edits are not saved.'));
  unmount(host);
});

test('a save then a foreign change raises the saved-then-changed banner', async () => {
  const host = mount(html`<${DocPage} />`);
  const ta = await openEditor(host);
  await type(ta, '# Saved edits');
  const save = await until(() => {
    const b = button(host, 'Save');
    return b && !b.disabled ? b : null;
  });
  click(save);
  await until(() => calls.some((c) => c.method === 'PUT' && c.url.startsWith('/_ns/text')));
  // The owner's own save is not a foreign change: the revision probe
  // keeps the banner down for it.
  textBody = { text: '# Saved edits', revision: 'r2' };
  streams[0].fire('change', { version: '20-4' });
  await sleep(150);
  assert.ok(!host.textContent.includes('This file changed after you saved it.'));
  // A later foreign write is.
  textBody = { text: '# Someone else', revision: 'r3' };
  streams[0].fire('change', { version: '20-5' });
  await until(() => host.textContent.includes('This file changed after you saved it.'));
  assert.ok(button(host, 'Save my version as a copy'));
  assert.ok(button(host, 'Dismiss'));
  unmount(host);
});

test('a gone file gets the moved-or-deleted state', async () => {
  const host = mount(html`<${DocPage} />`);
  await until(() => doc.documentElement.dataset.ready === '1');
  streams[0].fire('gone');
  await until(() => host.textContent.includes('This file was moved or deleted.'));
  assert.equal(doc.documentElement.dataset.ready, 'error');
  unmount(host);
});
