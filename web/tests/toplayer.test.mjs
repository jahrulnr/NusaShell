// A floating surface must live in the top-layer context of the control it
// belongs to: a tooltip on a row inside a settings [popover] or a modal
// dialog is appended inside that popover or dialog — appended to the body
// it would paint under them and never show. Select's list follows the same
// rule through topLayerHost.
import { sleep } from './env.mjs';
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { installDOM, doc, Ev } from './dom.mjs';
import { html, render } from '/vendor/preact/htm-preact.mjs';

installDOM();
globalThis.window = globalThis;
globalThis.addEventListener = () => {};
globalThis.removeEventListener = () => {};
globalThis.innerWidth = 1000;
globalThis.innerHeight = 600;
globalThis.getComputedStyle = () => ({ overflowY: 'visible' });

const { topLayerHost } = await import('../lib/toplayer.js');
const { installTooltips, hideTip } = await import('../lib/tooltip.js');
const { Select } = await import('../components/ui.js');
installTooltips();

const OPTS = [{ value: 'a', text: 'One' }, { value: 'b', text: 'Two' }];

function popover() {
  const el = doc.createElement('div');
  el.setAttribute('popover', '');
  doc.body.appendChild(el);
  return el;
}

function dialog() {
  const el = doc.createElement('dialog');
  doc.body.appendChild(el);
  return el;
}

const bubble = () => doc.body.querySelector('[role="tooltip"]');

// Keyboard focus shows the bubble at once; the pointer path waits 450ms.
function tipIn(parent) {
  const el = doc.createElement('button');
  el.dataset.tip = 'a label';
  el.getBoundingClientRect = () => ({ left: 10, right: 30, top: 10, bottom: 30, width: 20, height: 20 });
  parent.appendChild(el);
  el.dispatchEvent(new Ev('focusin'));
  return el;
}

afterEach(() => { hideTip(); doc.body.textContent = ''; });

test('topLayerHost picks the dialog, then the popover, then the body', () => {
  const plain = doc.createElement('button');
  doc.body.appendChild(plain);
  assert.equal(topLayerHost(plain), doc.body);

  const pop = popover();
  const inner = doc.createElement('span');
  pop.appendChild(inner);
  assert.equal(topLayerHost(inner), pop);

  const dlg = dialog();
  const inDialog = doc.createElement('i');
  dlg.appendChild(inDialog);
  assert.equal(topLayerHost(inDialog), dlg);

  // A dialog inside a popover still wins: it is the higher top layer.
  pop.appendChild(dlg);
  assert.equal(topLayerHost(inDialog), dlg);
});

test('a tooltip inside a popover is appended inside it', () => {
  const pop = popover();
  tipIn(pop);
  const b = bubble();
  assert.ok(b, 'no tooltip rendered');
  assert.equal(b.parentNode, pop);
});

test('a tooltip inside a dialog is appended inside it', () => {
  const dlg = dialog();
  tipIn(dlg);
  const b = bubble();
  assert.ok(b, 'no tooltip rendered');
  assert.equal(b.parentNode, dlg);
});

test('a tooltip elsewhere lands on the body', () => {
  const el = doc.createElement('button');
  doc.body.appendChild(el);
  tipIn(el);
  const b = bubble();
  assert.ok(b, 'no tooltip rendered');
  assert.equal(b.parentNode, doc.body);
});

test('a Select inside a popover mounts its list inside the popover', async () => {
  const pop = popover();
  try {
    render(html`<${Select} label="Status" value="a" onChange=${() => {}} options=${OPTS} />`, pop);
    await sleep(20);
    const slim = pop.querySelector('select')?._slim;
    assert.ok(slim, 'slim-select did not mount');
    assert.equal(slim.settings.contentLocation, pop, 'the list would mount outside the popover');
  } finally {
    render(null, pop);
    pop.remove();
  }
});
