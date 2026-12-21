// The desktop window bar: it renders nothing without the shell's preload
// bridge, and with it draws the drag strip and three buttons that each
// send their action through window.nusashellDesktop.windowControl.
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { doc, installDOM, Ev } from './dom.mjs';

installDOM();

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { WindowBar } = await import('../components/window-controls.js');
const { hasWindowControls } = await import('../lib/desktopshell.js');

const winDesc = Object.getOwnPropertyDescriptor(globalThis, 'window');

afterEach(() => {
  if (winDesc) Object.defineProperty(globalThis, 'window', winDesc);
  else delete globalThis.window;
});

function mount() {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${WindowBar} />`, host);
  return { host, done: () => { render(null, host); host.remove(); } };
}

test('without the preload bridge the bar renders nothing', () => {
  delete globalThis.window;
  assert.equal(hasWindowControls(), false);
  const { host, done } = mount();
  try {
    assert.equal(host.children.length, 0, 'the bar rendered an element');
    assert.equal(host.querySelector('button'), null);
  } finally { done(); }

  globalThis.window = {};
  assert.equal(hasWindowControls(), false, 'an unrelated window object is not the bridge');
  const plain = mount();
  try { assert.equal(plain.host.children.length, 0); } finally { plain.done(); }
});

test('with the bridge the bar draws the drag strip and three action buttons', () => {
  const sent = [];
  globalThis.window = {
    nusashellDesktop: { windowControl: (action) => { sent.push(action); return Promise.resolve(); } },
  };
  assert.equal(hasWindowControls(), true);
  const { host, done } = mount();
  try {
    const bar = host.firstElementChild;
    assert.ok(bar, 'no bar rendered');
    assert.ok(bar.className.split(/\s+/).includes('h-9'), 'the strip is not 36px');
    assert.equal(bar.style['-webkit-app-region'], 'drag', 'the strip is not a drag region');
    const group = bar.querySelector('div');
    assert.equal(group.style['-webkit-app-region'], 'no-drag', 'the button card still drags');
    const buttons = [...host.querySelectorAll('button')];
    assert.deepEqual(buttons.map((b) => b.getAttribute('aria-label')), ['Minimize', 'Maximize', 'Close']);
    for (const b of buttons) assert.equal(b.getAttribute('type'), 'button');

    buttons[0].dispatchEvent(new Ev('click'));
    buttons[1].dispatchEvent(new Ev('click'));
    buttons[2].dispatchEvent(new Ev('click'));
    assert.deepEqual(sent, ['minimize', 'maximize', 'close']);
  } finally { done(); }
});
