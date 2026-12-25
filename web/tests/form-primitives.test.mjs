// Every text box, form field and empty state in the web client comes from
// the shared primitives in components/ui.js — no page keeps a private copy
// of the box classes or the label/hint scaffolding.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { readdirSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();

const { TextInput, Field, EmptyState } = await import('../components/ui.js');

const COMPONENTS = join(dirname(fileURLToPath(import.meta.url)), '..', 'components');
const mount = (vnode) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(vnode, host);
  return host;
};

test('no component file keeps a private inputCls or areaCls', () => {
  for (const name of readdirSync(COMPONENTS).filter((n) => n.endsWith('.js'))) {
    const src = readFileSync(join(COMPONENTS, name), 'utf8');
    assert.ok(!/\binputCls\b/.test(src), `${name} still names inputCls`);
    assert.ok(!/\bareaCls\b/.test(src), `${name} still names areaCls`);
  }
});

test('TextInput marks an invalid field with aria-invalid and border-bad, never border-line', () => {
  const bad = mount(html`<${TextInput} invalid value="x" />`).querySelector('input');
  assert.equal(bad.getAttribute('aria-invalid'), 'true');
  assert.ok(bad.classList.contains('border-bad'));
  assert.ok(!bad.classList.contains('border-line'));

  const good = mount(html`<${TextInput} value="x" />`).querySelector('input');
  assert.equal(good.getAttribute('aria-invalid'), null);
  assert.ok(good.classList.contains('border-line'));
  assert.ok(!good.classList.contains('border-bad'));
});

test('TextInput is full-width h-8 by default, dense is h-7, full=false drops w-full', () => {
  const dft = mount(html`<${TextInput} />`).querySelector('input');
  assert.ok(dft.classList.contains('w-full'));
  assert.ok(dft.classList.contains('h-8'));

  const narrow = mount(html`<${TextInput} full=${false} class="w-40" />`).querySelector('input');
  assert.ok(!narrow.classList.contains('w-full'));
  assert.ok(narrow.classList.contains('w-40'));

  const dense = mount(html`<${TextInput} dense />`).querySelector('input');
  assert.ok(dense.classList.contains('h-7'));
  assert.ok(!dense.classList.contains('h-8'));
});

test('TextInput passes value, placeholder, aria-label and onInput through, and inputRef gets the element', () => {
  let seen = null;
  let got = null;
  const host = mount(html`<${TextInput} value="kept" placeholder="Type here" aria-label="The label"
    inputRef=${(el) => { got = el; }} onInput=${(e) => { seen = e.target.value; }} />`);
  const input = host.querySelector('input');
  assert.equal(input.getAttribute('value'), 'kept');
  assert.equal(input.getAttribute('placeholder'), 'Type here');
  assert.equal(input.getAttribute('aria-label'), 'The label');
  assert.equal(got, input);
  input.value = 'typed';
  input.dispatchEvent(new Ev('input', { bubbles: true }));
  assert.equal(seen, 'typed');
});

test('Field without id wraps its control in the label; with id the label points at it from outside', () => {
  const wrapped = mount(html`<${Field} label="Name"><${TextInput} /></${Field}>`);
  const wrapLabel = wrapped.querySelector('label');
  assert.ok(wrapLabel);
  assert.ok(wrapLabel.contains(wrapLabel.querySelector('input')));

  const apart = mount(html`<${Field} label="Name" id="the-name"><${TextInput} id="the-name" /></${Field}>`);
  const label = apart.querySelector('label');
  assert.equal(label.getAttribute('for'), 'the-name');
  assert.ok(!label.contains(label.querySelector('input')));
});

test('Field shows its hint and its error, the error announced as an alert', () => {
  const host = mount(html`<${Field} label="Name" hint="Lowercase only" error="Taken"><${TextInput} /></${Field}>`);
  assert.ok(host.textContent.includes('Lowercase only'));
  const alert = host.querySelector('[role="alert"]');
  assert.ok(alert);
  assert.equal(alert.textContent, 'Taken');
});

test('EmptyState renders title, desc and action, and no icon box without an icon', () => {
  const host = mount(html`<${EmptyState} icon="search" title="Nothing here" desc="Try other words."
    action=${html`<button type="button">Clear</button>`} />`);
  assert.ok(host.textContent.includes('Nothing here'));
  assert.ok(host.textContent.includes('Try other words.'));
  assert.ok(host.querySelector('button'));

  const bare = mount(html`<${EmptyState} desc="All quiet." />`);
  assert.ok(bare.textContent.includes('All quiet.'));
  // no icon name means no accent tile: the only child is the desc block
  assert.equal(bare.querySelectorAll('div').length, 2); // root + desc
});
