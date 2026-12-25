// ConfirmHost with no body text must not leave an empty band between the
// title and the buttons — the body section renders only when there is
// one, and every other Dialog keeps its body.
import { installDOM, doc } from './dom.mjs';
import { sleep } from './sleep.mjs';
installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { ConfirmHost, Dialog, NameConflictHost } = await import('../components/ui.js');

beforeEach(() => {
  doc.body.innerHTML = '';
  state.confirm = null;
  state.nameConflict = null;
});

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};

test('a question with no body shows no empty body band', async () => {
  state.confirm = { title: 'Delete it?', body: '', confirm: 'Delete', danger: true, resolve: () => {} };
  const host = mount(html`<${ConfirmHost} />`);
  await sleep(10);
  assert.ok(host.textContent.includes('Delete it?'), 'the question never rendered');
  // The scrollable body section is the only .overflow-y-auto in the dialog.
  assert.equal(host.querySelector('.overflow-y-auto'), null, 'an empty body band rendered');
  assert.ok(host.textContent.includes('Delete'), 'the confirm button is missing');
});

test('a question with a body still shows it', async () => {
  state.confirm = { title: 'Delete it?', body: 'Everything inside goes with it.', confirm: 'Delete', danger: true, resolve: () => {} };
  const host = mount(html`<${ConfirmHost} />`);
  await sleep(10);
  assert.ok(host.textContent.includes('Everything inside goes with it.'), 'the body never rendered');
  assert.ok(host.querySelector('.overflow-y-auto'), 'the body section is missing');
});

test('a Dialog with children keeps its body section', async () => {
  const host = mount(html`<${Dialog} open=${true} onClose=${() => {}} title="T"><p>body text</p></${Dialog}>`);
  await sleep(10);
  assert.ok(host.textContent.includes('body text'));
  assert.ok(host.querySelector('.overflow-y-auto'), 'a normal Dialog lost its body section');
});

// #406: box-content keeps the 1px borders out of max-height so the panel
// inside cannot overflow the dialog by 2px; relative keeps sr-only text in
// the content area from stretching the dialog itself.
test('an open Dialog is box-content and its content area is positioned', async () => {
  const host = mount(html`<${Dialog} open=${true} onClose=${() => {}} title="T"><p>body text</p></${Dialog}>`);
  await sleep(10);
  const d = host.querySelector('dialog');
  assert.ok(d, 'the dialog element never rendered');
  assert.ok(d.className.includes('box-content'), 'the dialog lost box-content');
  const content = host.querySelector('.overflow-y-auto');
  assert.ok(content, 'the content area never rendered');
  assert.ok(content.className.includes('relative'), 'the content area lost relative');
});

// #428: Checkbox hands onChange a boolean, and NameConflictHost's handler
// takes it as one — reading e.target.checked off a boolean threw on every
// tick. Ticking "Do the same for the rest" sets the flag and the box shows it.
test('ticking "Do the same for the rest" sets the flag without throwing', async () => {
  state.nameConflict = { title: 'Name taken', body: 'A file already has that name.', canReplace: true, more: true, all: false, resolve: () => {} };
  const host = mount(html`<${NameConflictHost} />`);
  await sleep(10);
  const box = host.querySelector('[role="checkbox"]');
  assert.ok(box, 'the checkbox is missing');
  box.click();
  assert.equal(state.nameConflict.all, true, 'the flag was not set');
  await sleep(10);
  assert.equal(box.getAttribute('aria-checked'), 'true', 'the checkbox did not take the flag');
});
