// The popover's placement and cap, and the open flag an anchor owns. The
// placement reads the window through the viewport helper, so it runs in the
// layout a desktop shows. The geometry is a stub: this checks the logic of the
// measure, not a layout the browser drew.
import { sleep } from './env.mjs';
import { installDOM, doc, Element } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import * as ui from '../components/ui.js';
import { inLayout } from './viewport.mjs';

const Host = ({ open, layer = 'flow' }) => html`<div><${ui.Popover} open=${open} layer=${layer} placement="top-end" label="Probe"><p>content</p></${ui.Popover}></div>`;

// dialogSize gives every dialog panel the same box and content: no frame, and
// a natural height of height.px.
const dialogSize = (height) => {
  const realH = Object.getOwnPropertyDescriptor(Element.prototype, 'offsetHeight');
  const realW = Object.getOwnPropertyDescriptor(Element.prototype, 'offsetWidth');
  const realC = Object.getOwnPropertyDescriptor(Element.prototype, 'clientHeight');
  const realS = Object.getOwnPropertyDescriptor(Element.prototype, 'scrollHeight');
  Object.defineProperty(Element.prototype, 'offsetHeight', { configurable: true, get() { return this.getAttribute('role') === 'dialog' ? height.px : 0; } });
  Object.defineProperty(Element.prototype, 'clientHeight', { configurable: true, get() { return this.getAttribute('role') === 'dialog' ? height.px : 0; } });
  Object.defineProperty(Element.prototype, 'scrollHeight', { configurable: true, get() { return this.getAttribute('role') === 'dialog' ? height.px : 0; } });
  Object.defineProperty(Element.prototype, 'offsetWidth', { configurable: true, get() { return this.getAttribute('role') === 'dialog' ? 200 : 0; } });
  return () => {
    Object.defineProperty(Element.prototype, 'offsetHeight', realH);
    Object.defineProperty(Element.prototype, 'offsetWidth', realW);
    Object.defineProperty(Element.prototype, 'clientHeight', realC);
    Object.defineProperty(Element.prototype, 'scrollHeight', realS);
  };
};

test('a top-layer panel pins its edge to the anchor and flips when the content outgrows the side', () => inLayout('desktop', async () => {
  const height = { px: 100 };
  const restore = dialogSize(height);
  const prevHtml = globalThis.HTMLElement;
  const prevWidth = globalThis.innerWidth;
  const prevMatch = globalThis.matchMedia;
  globalThis.HTMLElement = Element;
  globalThis.innerWidth = 1280;
  // The desktop helper answers the sheet query only. This case is the wide window.
  globalThis.matchMedia = (query) => ({
    matches: query.includes('min-width'),
    addEventListener() {},
    removeEventListener() {},
  });
  Object.defineProperty(Element.prototype, 'popover', {
    configurable: true,
    get() { return this.getAttribute('popover'); },
    set(v) { if (v == null || v === false) this.removeAttribute('popover'); else this.setAttribute('popover', v === true ? 'auto' : String(v)); },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Host} open=${false} layer="top" />`, host);
    // The anchor spans 200–230px of an 800px window: 184px room above, 554px below.
    host.firstChild.getBoundingClientRect = () => ({ top: 200, bottom: 230, left: 0, right: 100, width: 100, height: 30 });
    render(html`<${Host} open=${true} layer="top" />`, host);
    await sleep(5);
    const panel = doc.querySelector('[role="dialog"]');
    assert.equal(panel.getAttribute('popover'), 'auto');
    assert.equal(panel.className.includes('sm:bottom-full'), false);
    assert.equal(panel.className.includes('max-h-[75dvh]'), false);
    // bottom: innerHeight - anchor.top + 8, so the panel's bottom edge is 8px above the anchor.
    const edge = innerHeight - parseFloat(panel.style.bottom);
    assert.ok(edge <= 200, 'the panel bottom sits at or above the anchor top');
    assert.equal(panel.style.maxHeight, '184px');
    assert.equal(panel.style.left, '8px', 'a panel wider than the anchor stays inside the window');
    height.px = 300;
    render(html`<${Host} open=${true} layer="top" />`, host);
    await sleep(5);
    assert.equal(panel.className.includes('sm:top-full'), false);
    assert.ok(parseFloat(panel.style.top) >= 230, 'flipped panel starts at or below the anchor bottom');
    assert.equal(panel.style.maxHeight, '554px');
  } finally {
    restore();
    delete Element.prototype.popover;
    delete Element.prototype.showPopover;
    globalThis.HTMLElement = prevHtml;
    globalThis.innerWidth = prevWidth;
    globalThis.matchMedia = prevMatch;
    render(null, host);
  }
}));

test('without the Popover API a top layer request stays in the flow', () => inLayout('desktop', async () => {
  const height = { px: 100 };
  const restore = dialogSize(height);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Host} open=${false} layer="top" />`, host);
    host.firstChild.getBoundingClientRect = () => ({ top: 200, bottom: 230, left: 0, right: 100, width: 100, height: 30 });
    render(html`<${Host} open=${true} layer="top" />`, host);
    await sleep(5);
    const panel = doc.querySelector('[role="dialog"]');
    assert.equal(panel.getAttribute('popover'), null);
    assert.ok(panel.className.includes('sm:absolute'), 'the flow panel is positioned by the wrapper');
    assert.ok(panel.className.includes('sm:bottom-full'), 'short content opens above, where it fits');
    assert.equal(panel.style.maxHeight, '184px');
    height.px = 300;
    render(html`<${Host} open=${true} layer="top" />`, host);
    await sleep(5);
    assert.ok(panel.className.includes('sm:top-full'), 'grown content flips below, where there is room');
    assert.equal(panel.style.maxHeight, '554px');
  } finally {
    restore();
    render(null, host);
  }
}));

// Probe is an anchor that owns a popover's flag: the button opens it, the
// row reports the flag the hook hands back.
function Probe({ show }) {
  const [open, setOpen] = ui.usePopoverOpen(show);
  return html`<button onClick=${() => setOpen(true)}>open</button><i data-open=${String(open)}></i>`;
}

test('an open flag belongs to its anchor: hidden, it reads closed at once; shown again, it stays closed', async () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const flag = () => host.querySelector('i').getAttribute('data-open');
  render(html`<${Probe} show=${true} />`, host);
  host.querySelector('button').click();
  await sleep(5);
  assert.equal(flag(), 'true');
  render(html`<${Probe} show=${false} />`, host);
  assert.equal(flag(), 'false', 'hidden, it reads closed in the same render, before any effect runs');
  await sleep(5);
  render(html`<${Probe} show=${true} />`, host);
  assert.equal(flag(), 'false', 'shown again, it does not reopen by itself');
  render(null, host);
});

// dialogLayout gives the dialog panels one geometry: a panel is drawn at its cap
// (or at its content, uncapped), and its content is content.px tall.
const dialogLayout = (content) => {
  const box = (el) => parseFloat(el.style.maxHeight) || content.px;
  const stubs = {
    offsetHeight: (el) => box(el),
    clientHeight: (el) => box(el),
    scrollHeight: () => content.px,
    offsetWidth: () => 200,
  };
  const real = {};
  for (const [key, read] of Object.entries(stubs)) {
    real[key] = Object.getOwnPropertyDescriptor(Element.prototype, key);
    Object.defineProperty(Element.prototype, key, { configurable: true, get() { return this.getAttribute('role') === 'dialog' ? read(this) : 0; } });
  }
  return () => {
    for (const [key, desc] of Object.entries(real)) Object.defineProperty(Element.prototype, key, desc);
  };
};

// heldScroll gives one panel the browser's scroll rule: its offset is held inside
// the box the panel has, and laying the panel out clamps the offset to that box.
// A measure that lifts the cap lays the panel out, so it moves the owner's scroll.
const heldScroll = (panel, content) => {
  let held = 0;
  const box = () => parseFloat(panel.style.maxHeight) || content.px;
  const layout = () => { held = Math.max(0, Math.min(held, content.px - box())); };
  for (const key of ['offsetHeight', 'clientHeight', 'scrollHeight']) {
    Object.defineProperty(panel, key, { configurable: true, get() { layout(); return key === 'scrollHeight' ? content.px : box(); } });
  }
  Object.defineProperty(panel, 'scrollTop', {
    configurable: true,
    get() { layout(); return held; },
    set(v) { held = v; layout(); },
  });
};

test('a re-render leaves a scrolled panel where the owner scrolled it', () => inLayout('desktop', async () => {
  const content = { px: 800 };
  const restore = dialogLayout(content);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Host} open=${false} />`, host);
    host.firstChild.getBoundingClientRect = () => ({ top: 200, bottom: 230, left: 0, right: 100, width: 100, height: 30 });
    render(html`<${Host} open=${true} />`, host);
    await sleep(5);
    const panel = doc.querySelector('[role="dialog"]');
    assert.equal(panel.style.maxHeight, '554px', 'the panel is capped at the room on the side it took');
    heldScroll(panel, content);
    panel.scrollTop = 200;
    for (let i = 1; i <= 3; i++) {
      render(html`<${Host} open=${true} />`, host);
      await sleep(5);
      assert.equal(panel.scrollTop, 200, `render ${i} moved the owner's scroll`);
    }
  } finally {
    restore();
    render(null, host);
  }
}));

const EndHost = ({ open }) => html`<div><${ui.Popover} open=${open} layer="top" placement="bottom-end" label="Probe"><p>content</p></${ui.Popover}></div>`;

test('a top-layer panel re-places when its width settles after it opens', () => inLayout('desktop', async () => {
  const size = { w: 120, h: 100 };
  const real = {};
  for (const key of ['offsetWidth', 'offsetHeight', 'clientHeight', 'scrollHeight']) {
    real[key] = Object.getOwnPropertyDescriptor(Element.prototype, key);
    const px = key === 'offsetWidth' ? 'w' : 'h';
    Object.defineProperty(Element.prototype, key, { configurable: true, get() { return this.getAttribute('role') === 'dialog' ? size[px] : 0; } });
  }
  const prevHtml = globalThis.HTMLElement;
  const prevWidth = globalThis.innerWidth;
  const prevMatch = globalThis.matchMedia;
  const prevRO = globalThis.ResizeObserver;
  const observers = [];
  globalThis.HTMLElement = Element;
  globalThis.innerWidth = 400;
  globalThis.matchMedia = (query) => ({
    matches: query.includes('min-width'),
    addEventListener() {},
    removeEventListener() {},
  });
  globalThis.ResizeObserver = class {
    constructor(cb) { this.cb = cb; observers.push(this); }
    observe() {}
    unobserve() {}
    disconnect() { this.disconnected = true; }
  };
  Object.defineProperty(Element.prototype, 'popover', {
    configurable: true,
    get() { return this.getAttribute('popover'); },
    set(v) { if (v == null || v === false) this.removeAttribute('popover'); else this.setAttribute('popover', v === true ? 'auto' : String(v)); },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${EndHost} open=${false} />`, host);
    // The anchor's right edge sits 20px inside the 400px window.
    host.firstChild.getBoundingClientRect = () => ({ top: 200, bottom: 230, left: 340, right: 380, width: 40, height: 30 });
    render(html`<${EndHost} open=${true} />`, host);
    await sleep(5);
    const panel = doc.querySelector('[role="dialog"]');
    assert.equal(observers.length, 1, 'the open panel is observed');
    assert.equal(panel.style.left, '260px');
    // The width settles after the first placeTop (a utility class generated
    // in-page, rows that load in): without a re-place the stale left would
    // push the panel's right edge past the window.
    size.w = 240;
    observers[0].cb();
    const left = parseFloat(panel.style.left);
    assert.ok(left + 240 <= innerWidth - 8, `left ${left} + width 240 stays inside the window`);
    assert.equal(panel.style.left, '140px');
  } finally {
    for (const [key, desc] of Object.entries(real)) Object.defineProperty(Element.prototype, key, desc);
    delete Element.prototype.popover;
    delete Element.prototype.showPopover;
    globalThis.HTMLElement = prevHtml;
    globalThis.innerWidth = prevWidth;
    globalThis.matchMedia = prevMatch;
    if (prevRO === undefined) delete globalThis.ResizeObserver; else globalThis.ResizeObserver = prevRO;
    render(null, host);
  }
}));

const ListHost = ({ open }) => html`<div><${ui.Popover} open=${open} layer="flow" scroll="list" placement="top-end" label="Probe"><header>Head</header><div data-scroll="list"><p>row</p></div></${ui.Popover}></div>`;

test('a re-render writes no scroll position into a list panel', () => inLayout('desktop', async () => {
  const restore = dialogLayout({ px: 800 });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${ListHost} open=${false} />`, host);
    host.firstChild.getBoundingClientRect = () => ({ top: 200, bottom: 230, left: 0, right: 100, width: 100, height: 30 });
    render(html`<${ListHost} open=${true} />`, host);
    await sleep(5);
    const list = doc.querySelector('[data-scroll="list"]');
    list.scrollTop = 120;
    let writes = 0;
    let held = 120;
    Object.defineProperty(list, 'scrollTop', { configurable: true, get() { return held; }, set(v) { writes++; held = v; } });
    for (let i = 0; i < 3; i++) {
      render(html`<${ListHost} open=${true} />`, host);
      await sleep(5);
    }
    assert.equal(writes, 0, 'a render wrote the list scroll');
    assert.equal(list.scrollTop, 120, 'the list kept the position the owner gave it');
  } finally {
    restore();
    render(null, host);
  }
}));

// The flow panel carries data-overlay while open so the stylesheet can drop
// the header drag regions (a drag press never reaches the backdrop). A top
// layer panel needs no marker: :popover-open names it.
test('a flow panel carries data-overlay only while open', async () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Host} open=${false} />`, host);
    assert.equal(doc.querySelector('[data-overlay]'), null, 'a closed popover still marks an overlay');
    render(html`<${Host} open=${true} />`, host);
    await sleep(5);
    const panel = doc.querySelector('[role="dialog"]');
    assert.ok(panel, 'the flow panel did not render');
    assert.ok(panel.hasAttribute('data-overlay'), 'the open flow panel lacks data-overlay');
    assert.equal(doc.querySelectorAll('[data-overlay]').length, 1, 'more than the panel is marked');
    render(html`<${Host} open=${false} />`, host);
    await sleep(5);
    assert.equal(doc.querySelector('[data-overlay]'), null, 'the marker outlived the popover');
  } finally {
    render(null, host);
  }
});
