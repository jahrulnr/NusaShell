// ConfirmHost with no body text must not leave an empty band between the
// title and the buttons — the body section renders only when there is
// one, and every other Dialog keeps its body.
import { installDOM, doc } from './dom.mjs';
installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { ConfirmHost, Dialog } = await import('../components/ui.js');

beforeEach(() => {
  doc.body.innerHTML = '';
  state.confirm = null;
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
  await new Promise((r) => setTimeout(r, 10));
  assert.ok(host.textContent.includes('Delete it?'), 'the question never rendered');
  // The scrollable body section is the only .overflow-y-auto in the dialog.
  assert.equal(host.querySelector('.overflow-y-auto'), null, 'an empty body band rendered');
  assert.ok(host.textContent.includes('Delete'), 'the confirm button is missing');
});

test('a question with a body still shows it', async () => {
  state.confirm = { title: 'Delete it?', body: 'Everything inside goes with it.', confirm: 'Delete', danger: true, resolve: () => {} };
  const host = mount(html`<${ConfirmHost} />`);
  await new Promise((r) => setTimeout(r, 10));
  assert.ok(host.textContent.includes('Everything inside goes with it.'), 'the body never rendered');
  assert.ok(host.querySelector('.overflow-y-auto'), 'the body section is missing');
});

test('a Dialog with children keeps its body section', async () => {
  const host = mount(html`<${Dialog} open=${true} onClose=${() => {}} title="T"><p>body text</p></${Dialog}>`);
  await new Promise((r) => setTimeout(r, 10));
  assert.ok(host.textContent.includes('body text'));
  assert.ok(host.querySelector('.overflow-y-auto'), 'a normal Dialog lost its body section');
});
