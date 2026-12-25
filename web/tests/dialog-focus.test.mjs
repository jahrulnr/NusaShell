// Dialog focus (#427): an open dialog puts focus where the form starts —
// the first usable field, or the dialog itself when there is none or the
// pointer is coarse. A content [autofocus] target always wins, and the
// confirm dialog's autofocus Cancel means the danger button never takes it.
// The shim's showModal does not implement the browser's autofocus, so a
// case that depends on it asserts focus stayed where it was — on the body —
// which proves our code did not move it to another element.
import { installDOM, doc } from './dom.mjs';
import { sleep } from './sleep.mjs';
installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { Button, ConfirmHost, Dialog, TextInput } = await import('../components/ui.js');

const settle = () => sleep(10);
const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};

beforeEach(() => {
  doc.body.innerHTML = '';
  doc.activeElement = doc.body;
  state.confirm = null;
});

test('a dialog with a text field focuses that field, not Close', async () => {
  const host = mount(html`<${Dialog} open=${true} onClose=${() => {}} title="Edit"
    footer=${html`<${Button} onClick=${() => {}}>Close</${Button}>`}>
    <${TextInput} aria-label="Name" />
  </${Dialog}>`);
  await settle();
  const field = host.querySelector('input');
  assert.ok(field, 'the field never rendered');
  assert.ok(doc.activeElement === field, 'focus did not land on the first field');
});

test('a disabled or readonly first field is skipped for the next usable one', async () => {
  const host = mount(html`<${Dialog} open=${true} onClose=${() => {}} title="Edit">
    <${TextInput} aria-label="Disabled" /><${TextInput} aria-label="Readonly" /><${TextInput} aria-label="Usable" />
  </${Dialog}>`);
  const fields = [...host.querySelectorAll('input')];
  // The shim keeps form state in attributes, not IDL properties; a browser
  // reflects both, so the test sets the properties firstField reads.
  fields[0].disabled = true;
  fields[1].readOnly = true;
  await settle();
  assert.ok(doc.activeElement === fields[2], 'the first usable field did not take focus');
});

test('an element with autofocus wins: the dialog does not move focus', async () => {
  const host = mount(html`<${Dialog} open=${true} onClose=${() => {}} title="Edit">
    <input autofocus aria-label="Target" /><${TextInput} aria-label="Field" />
  </${Dialog}>`);
  await settle();
  const fields = [...host.querySelectorAll('input')];
  assert.ok(doc.activeElement !== fields[1], 'the dialog moved focus to the first field');
  assert.ok(doc.activeElement === doc.body, 'the dialog claimed focus despite the autofocus target');
});

test('a dialog with only buttons focuses the dialog element', async () => {
  const host = mount(html`<${Dialog} open=${true} onClose=${() => {}} title="Confirm"
    footer=${html`<${Button} onClick=${() => {}}>Cancel</${Button}>${' '}<${Button} kind="danger" onClick=${() => {}}>Delete</${Button}>`}>
    <p>Body text</p>
  </${Dialog}>`);
  await settle();
  const d = host.querySelector('dialog');
  assert.ok(doc.activeElement === d, 'a buttons-only dialog did not focus itself');
  assert.ok(![...d.querySelectorAll('button')].includes(doc.activeElement), 'a footer button took focus');
});

test('ConfirmHost with danger never focuses the danger button', async () => {
  state.confirm = { title: 'Delete it?', body: '', confirm: 'Delete', danger: true, resolve: () => {} };
  const host = mount(html`<${ConfirmHost} />`);
  await settle();
  const danger = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Delete');
  assert.ok(danger, 'the danger button is missing');
  assert.ok(doc.activeElement !== danger, 'the danger button took focus');
  assert.ok(doc.activeElement === doc.body, 'the dialog moved focus despite the autofocus Cancel');
});

test('with matchMedia("(pointer: coarse)") matching, a dialog with a field focuses the dialog element', async () => {
  const prev = globalThis.matchMedia;
  globalThis.matchMedia = () => ({ matches: true, addEventListener() {}, removeEventListener() {} });
  try {
    const host = mount(html`<${Dialog} open=${true} onClose=${() => {}} title="Edit">
      <${TextInput} aria-label="Name" />
    </${Dialog}>`);
    await settle();
    const d = host.querySelector('dialog');
    assert.ok(doc.activeElement === d, 'a coarse-pointer dialog did not focus itself');
    assert.ok(doc.activeElement !== host.querySelector('input'), 'the field took focus on a coarse pointer');
  } finally {
    globalThis.matchMedia = prev;
  }
});
