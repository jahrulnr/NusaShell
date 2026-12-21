// The desktop window controls live in the web header's right edge: every
// page header renders the slot — empty in a browser — and the shell's
// preload bridge fills it with the three buttons that send their action
// through window.nusashellDesktop.windowControl. The header row itself is
// the window drag region (styles/app.css .window-drag), with interactive
// descendants opted out so they still click.
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { mockApi } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';

installDOM();

// chat.js pulls in the app graph; give it the same shims the view tests use.
const sessionStore = new Map();
globalThis.sessionStorage = {
  getItem: (k) => (sessionStore.has(k) ? sessionStore.get(k) : null),
  setItem: (k, v) => { sessionStore.set(k, String(v)); },
  removeItem: (k) => { sessionStore.delete(k); },
  clear: () => sessionStore.clear(),
};
class FakeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver = FakeObserver;
globalThis.IntersectionObserver = FakeObserver;
globalThis.CSS ??= {};

const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
if (typeof purify.sanitize !== 'function') purify.sanitize = (h) => String(h);

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { Header } = await import('../components/chat.js');
const { WindowControls } = await import('../components/window-controls.js');

mockApi({});

const room = { id: 'c1', key: 'c1', info: { title: 'Test thread' }, catalog: { items: [] }, sel: {} };
const browser = { open: false, panel: false, setPanel() {} };

function mountHeader() {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Header} room=${room} browser=${browser} pane=${null} setPane=${() => {}} />`, host);
  return { host, done: () => { render(null, host); host.remove(); } };
}

function mountControls() {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${WindowControls} />`, host);
  return { host, done: () => { render(null, host); host.remove(); } };
}

afterEach(() => { delete globalThis.nusashellDesktop; });

test('in a browser the header slot is present and empty, with no controls', () => {
  delete globalThis.nusashellDesktop;
  const { host, done } = mountHeader();
  try {
    const header = host.querySelector('header');
    assert.ok(header, 'the header row did not render');
    const slot = header.querySelector('[data-window-controls]');
    assert.ok(slot, 'the header has no window-controls slot');
    assert.equal(slot.querySelector('button'), null, 'the slot holds a control in a browser');
    assert.equal(slot.textContent.trim(), '', 'the slot is not empty');
  } finally { done(); }
});

test('with the bridge the header slot holds the three window buttons', () => {
  const sent = [];
  globalThis.nusashellDesktop = {
    windowControl: (action) => { sent.push(action); return Promise.resolve(); },
  };
  const { host, done } = mountHeader();
  try {
    const header = host.querySelector('header');
    assert.ok(header.className.split(/\s+/).includes('window-drag'), 'the header row is not the drag region');
    const slot = header.querySelector('[data-window-controls]');
    assert.ok(slot, 'the header has no window-controls slot');
    const card = slot.querySelector('div');
    assert.equal(card.style['-webkit-app-region'], 'no-drag', 'the button card still drags');
    const buttons = [...slot.querySelectorAll('button')];
    assert.deepEqual(buttons.map((b) => b.getAttribute('aria-label')), ['Minimize', 'Maximize', 'Close']);
    for (const b of buttons) assert.equal(b.getAttribute('type'), 'button');

    buttons[0].dispatchEvent(new Ev('click'));
    buttons[1].dispatchEvent(new Ev('click'));
    buttons[2].dispatchEvent(new Ev('click'));
    assert.deepEqual(sent, ['minimize', 'maximize', 'close']);
  } finally { done(); }
});

test('the stylesheet makes header rows drag regions and interactive descendants no-drag', () => {
  const css = fs.readFileSync(new URL('../styles/app.css', import.meta.url), 'utf8');
  assert.match(css, /\.window-drag\s*\{[^}]*-webkit-app-region:\s*drag/, 'no drag rule for .window-drag');
  assert.match(css, /\.window-drag\s+:is\([^)]*\)\s*\{[^}]*-webkit-app-region:\s*no-drag/, 'no no-drag opt-out for header controls');
});

test('the slot alone renders empty without the bridge and the card with it', () => {
  delete globalThis.nusashellDesktop;
  const plain = mountControls();
  try {
    const slot = plain.host.querySelector('[data-window-controls]');
    assert.ok(slot, 'the slot element is missing');
    assert.equal(slot.querySelector('button'), null);
  } finally { plain.done(); }

  globalThis.nusashellDesktop = { windowControl: () => Promise.resolve() };
  const bridged = mountControls();
  try {
    assert.equal(bridged.host.querySelectorAll('button').length, 3);
  } finally { bridged.done(); }
});
