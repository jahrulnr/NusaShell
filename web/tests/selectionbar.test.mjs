// The selection reply bar's placement. The helper's viewport arithmetic is
// pure, so the pathological cases — above all the pre-layout width that used
// to invert the horizontal clamp into a large negative `left` — are tested
// without a DOM. The mounted component proves a bad measurement stays hidden
// until a good one lands.
import { fireEvent, sleep } from './env.mjs';
import { Ev, Element, doc, installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import {
  SELECTION_EDGE, selectionPlacement, passageIn, findPassage,
} from '../lib/selectionbar.js';
import { SelectionBar } from '../components/selectionbar.js';

installDOM();

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  for (;;) {
    const v = ok();
    if (v) return v;
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

// Globals the component reads that the shim does not provide: Node's
// ELEMENT_NODE for the selection's endpoints, the viewport sizes, the
// visualViewport/ResizeObserver pair the re-measure listens on, CSS.highlights
// for the quote mark, a coarse-pointer answer of "no" (desktop), and the
// page selection the tests script.
class ShimNode {}
ShimNode.ELEMENT_NODE = 1;
ShimNode.TEXT_NODE = 3;
globalThis.Node = ShimNode;
globalThis.innerWidth = 1280;
globalThis.innerHeight = 800;
globalThis.visualViewport = { height: 800, addEventListener() {}, removeEventListener() {} };
globalThis.ResizeObserver = class { observe() {} disconnect() {} };
globalThis.CSS = { highlights: null };
globalThis.matchMedia = (q) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {} });

// The card's measured box, set per test: offsetWidth/offsetHeight answer it
// only for the role="dialog" bar, everything else reads 0.
const card = { w: 0, h: 0 };
Object.defineProperty(Element.prototype, 'offsetWidth', { configurable: true, get() { return this.getAttribute('role') === 'dialog' ? card.w : 0; } });
Object.defineProperty(Element.prototype, 'offsetHeight', { configurable: true, get() { return this.getAttribute('role') === 'dialog' ? card.h : 0; } });

const scrollListeners = [];
const scrollRoot = doc.createElement('div');
doc.body.appendChild(scrollRoot);
scrollRoot.getBoundingClientRect = () => ({ top: 52, left: 0, right: 1280, bottom: 800, width: 1280, height: 748 });
scrollRoot.contains = () => true;
scrollRoot.addEventListener = (type, fn) => { if (type === 'scroll') scrollListeners.push(fn); };
scrollRoot.removeEventListener = (_type, fn) => {
  const i = scrollListeners.indexOf(fn);
  if (i >= 0) scrollListeners.splice(i, 1);
};
const scroller = { current: scrollRoot };
const fireScrollerScroll = () => scrollListeners.forEach((fn) => fn());
const bumpTranscript = () => { scrollRoot.appendChild(doc.createElement('i')); };

// One selection shaped like the bug report's: three client rects well above
// the fold, the box spanning x 554–1116.
const selHost = doc.createElement('div');
selHost.setAttribute('data-quote', '');
selHost.textContent = 'the selected passage';
scrollRoot.appendChild(selHost);
const selNode = {
  nodeType: 1,
  parentElement: selHost,
  closest: (sel) => (sel === '[data-quote]' ? selHost : null),
};
const selRects = [
  { top: -1790, bottom: -1780, left: 554, right: 1116, width: 562, height: 10 },
  { top: -1770, bottom: -1760, left: 560, right: 1110, width: 550, height: 10 },
  { top: -1750, bottom: -1740, left: 554, right: 1116, width: 562, height: 10 },
];
const selBox = { top: -1790, bottom: -1740, left: 554, right: 1116, width: 562, height: 50 };
let rangeText = 'the selected passage';
const selRange = {
  startContainer: selNode,
  endContainer: selNode,
  cloneRange() {
    const outer = selRange;
    return {
      startContainer: selNode,
      endContainer: selNode,
      getClientRects: () => outer.getClientRects(),
      getBoundingClientRect: () => selBox,
      toString: () => rangeText,
      selectNodeContents() {},
      setEnd() {},
    };
  },
  getClientRects: () => selRects,
  getBoundingClientRect: () => selBox,
  toString: () => rangeText,
  selectNodeContents() {},
  setEnd() {},
};
const liveSel = {
  isCollapsed: false,
  rangeCount: 1,
  getRangeAt: () => selRange,
  toString: () => 'the selected passage',
  removeAllRanges() {},
  addRange() {},
};
let pageSel = liveSel;
globalThis.getSelection = () => pageSel;

const room = { key: 'selbar-test' };

const holds = [];
beforeEach(() => {
  while (scrollRoot.childNodes.length > 1) scrollRoot.removeChild(scrollRoot.lastChild);
  if (!scrollRoot.contains(selHost)) scrollRoot.appendChild(selHost);
  selHost.textContent = 'the selected passage';
  rangeText = 'the selected passage';
  selRange.getClientRects = () => selRects;
  selBox.top = -1790;
  selBox.bottom = -1740;
  pageSel = liveSel;
  globalThis.getSelection = () => pageSel;
  room.key = 'selbar-test';
  scrollListeners.length = 0;
});

const mount = (onHold = (v) => holds.push(v)) => {
  holds.length = 0;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SelectionBar} room=${room} scroller=${scroller} onHold=${onHold} />`, host);
  return host;
};

test('passageIn finds the same place, a move, the nearest duplicate, or -1', () => {
  const raw = 'fox';
  const text = 'the quick fox jumps';
  assert.equal(passageIn(text, 10, raw), 10);
  assert.equal(passageIn('prefix fox suffix', 20, raw), 7);
  assert.equal(passageIn('fox one fox two', 0, raw), 0);
  assert.equal(passageIn('fox one fox two', 8, raw), 8);
  assert.equal(passageIn('none', 0, raw), -1);
});

test('findPassage reconnects on a live host or picks the newest replacement', () => {
  const raw = 'hello';
  const host = doc.createElement('div');
  host.textContent = 'say hello there';
  scrollRoot.appendChild(host);
  assert.deepEqual(findPassage(scrollRoot, { host, start: 4, raw }), { host, start: 4 });
  host.textContent = 'say hi there';
  assert.equal(findPassage(scrollRoot, { host, start: 4, raw }), null);
  const older = doc.createElement('div');
  older.setAttribute('data-quote', '');
  older.textContent = 'xx hello';
  const newer = doc.createElement('div');
  newer.setAttribute('data-quote', '');
  newer.textContent = 'xx hello';
  scrollRoot.appendChild(older);
  scrollRoot.appendChild(newer);
  const detached = doc.createElement('div');
  assert.deepEqual(findPassage(scrollRoot, { host: detached, start: 3, raw }), { host: newer, start: 3 });
  newer.textContent = 'elsewhere hello';
  older.textContent = 'elsewhere hello';
  assert.equal(findPassage(scrollRoot, { host: detached, start: 3, raw }), null);
});

test('a typed reply survives ten parent re-renders that each pass a new onHold function', async () => {
  card.w = 416;
  card.h = 88;
  pageSel = liveSel;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${SelectionBar} room=${room} scroller=${scroller} onHold=${() => {}} />`, host);
    await until(() => {
      doc.dispatchEvent(new Ev('selectionchange'));
      return doc.querySelector('[role="dialog"]');
    }, 'the bar did not mount');
    const area = doc.querySelector('textarea');
    area.focus();
    area.value = 'my reply';
    area.dispatchEvent(new Ev('input', { bubbles: true }));
    for (let i = 0; i < 10; i++) {
      render(html`<${SelectionBar} room=${room} scroller=${scroller} onHold=${() => {}} />`, host);
      await sleep(5);
    }
    assert.equal(doc.querySelector('textarea').value, 'my reply', 'the typed reply was lost across parent re-renders');
  } finally {
    render(null, host);
    host.remove();
    pageSel = liveSel;
  }
});

test('a typed reply survives a redraw of the message', async () => {
  card.w = 416;
  card.h = 88;
  globalThis.Highlight = class { constructor() {} };
  globalThis.CSS = { highlights: { set() {}, delete() {} } };
  pageSel = liveSel;
  const host = mount();
  try {
    await until(() => {
      doc.dispatchEvent(new Ev('selectionchange'));
      return doc.querySelector('[role="dialog"]');
    }, 'the bar did not mount');
    const area = doc.querySelector('textarea');
    area.focus();
    area.value = 'kept reply';
    area.dispatchEvent(new Ev('input', { bubbles: true }));
    rangeText = '';
    bumpTranscript();
    await sleep(40);
    const bar = doc.querySelector('[role="dialog"]');
    assert.ok(bar, 'the bar vanished after the redraw');
    assert.equal(doc.querySelector('textarea').value, 'kept reply', 'the typed reply was lost');
    rangeText = 'the selected passage';
  } finally {
    render(null, host);
    pageSel = liveSel;
    rangeText = 'the selected passage';
    selRange.getClientRects = () => selRects;
  }
});

test('an untouched card survives a redraw and the page selection is set on the new range', async () => {
  card.w = 416;
  card.h = 88;
  const added = [];
  pageSel = { ...liveSel, addRange: (r) => added.push(r), removeAllRanges() {} };
  const host = mount();
  try {
    await until(() => {
      doc.dispatchEvent(new Ev('selectionchange'));
      return doc.querySelector('[role="dialog"]');
    }, 'the bar did not mount');
    rangeText = '';
    bumpTranscript();
    await sleep(40);
    assert.ok(doc.querySelector('[role="dialog"]'), 'the untouched card closed on redraw');
    assert.ok(added.length > 0, 'the page selection was not restored');
  } finally {
    render(null, host);
    pageSel = liveSel;
    rangeText = 'the selected passage';
  }
});

test('scrolling closes an untouched card when its passage is out of view but keeps a typed one', async () => {
  card.w = 416;
  card.h = 88;
  pageSel = liveSel;
  const host = mount();
  try {
    await until(() => {
      doc.dispatchEvent(new Ev('selectionchange'));
      return doc.querySelector('[role="dialog"]');
    }, 'the bar did not mount');
    const inViewRects = [{ top: 100, bottom: 120, left: 554, right: 1116, width: 562, height: 20 }];
    selRange.getClientRects = () => inViewRects;
    selBox.top = 100;
    selBox.bottom = 120;
    fireScrollerScroll();
    assert.ok(doc.querySelector('[role="dialog"]'), 'the untouched card closed while still in view');
    selBox.top = 10;
    selBox.bottom = 20;
    selRange.getClientRects = () => [{ top: 10, bottom: 20, left: 554, right: 1116, width: 562, height: 10 }];
    fireScrollerScroll();
    await sleep(30);
    assert.equal(doc.querySelector('[role="dialog"]'), null, 'the untouched card stayed when scrolled out');

    pageSel = liveSel;
    const host2 = mount();
    await until(() => {
      doc.dispatchEvent(new Ev('selectionchange'));
      return doc.querySelector('[role="dialog"]');
    }, 'the bar did not mount');
    const area = doc.querySelector('textarea');
    area.focus();
    area.value = 'typing';
    area.dispatchEvent(new Ev('input', { bubbles: true }));
    selBox.top = 10;
    selBox.bottom = 20;
    fireScrollerScroll();
    assert.ok(doc.querySelector('[role="dialog"]'), 'the typed card closed when scrolled out');
    render(null, host2);
  } finally {
    render(null, host);
    pageSel = liveSel;
    selBox.top = -1790;
    selBox.bottom = -1740;
    selRange.getClientRects = () => selRects;
  }
});

// ---------- the helper ----------

// The bug report's numbers: a 3642px-wide measurement on a 1280px viewport.
const VIEW = {
  sel: { top: -1800, bottom: -1780, left: 554, right: 1116 },
  area: { top: 52, left: 0, right: 1280 },
  vw: 1280,
  vh: 800,
};

test('a pre-layout width is refused instead of placed off screen', () => {
  assert.equal(selectionPlacement({ ...VIEW, w: 3642, h: 88 }), null);
});

test('a sane width lands inside the viewport and over the selection', () => {
  const p = selectionPlacement({ ...VIEW, w: 416, h: 88 });
  assert.ok(p.left >= SELECTION_EDGE && p.left <= 1280 - 416 - SELECTION_EDGE, `left ${p.left}`);
  assert.ok(p.left <= 1116 && p.left + 416 >= 554, `left ${p.left} does not overlap the selection`);
  assert.ok(p.top >= 52 + 4 && p.top <= 800 - 88 - SELECTION_EDGE, `top ${p.top}`);
});

test('a measurement that cannot be the card is refused', () => {
  for (const [w, h] of [[0, 88], [416, 0], [1280 - 16 + 1, 88], [416, 800 - 16 + 1]]) {
    assert.equal(selectionPlacement({ ...VIEW, w, h }), null, `w ${w} h ${h}`);
  }
});

test('a column narrower than the card falls back to the viewport', () => {
  const p = selectionPlacement({ ...VIEW, area: { top: 52, left: 0, right: 300 }, w: 416, h: 88 });
  assert.ok(p.left >= SELECTION_EDGE && p.left + 416 <= 1280, `left ${p.left}`);
});

test('a selection above the fold lands on the ceiling, not off screen', () => {
  const p = selectionPlacement({
    sel: { top: -5000, bottom: -4980, left: 554, right: 1116 },
    area: VIEW.area, w: 416, h: 88, vw: 1280, vh: 800,
  });
  assert.equal(p.top, VIEW.area.top + 4);
  assert.ok(p.left >= SELECTION_EDGE && p.left + 416 <= 1280, `left ${p.left}`);
});

test('a coarse pointer prefers below, a fine one above', () => {
  const sel = { top: 200, bottom: 240, left: 500, right: 700 };
  const base = { sel, area: null, w: 416, h: 88, vw: 1280, vh: 800 };
  assert.equal(selectionPlacement({ ...base, coarse: false }).top, 104);
  assert.equal(selectionPlacement({ ...base, coarse: true }).top, 248);
});

test('a bar as wide as a phone screen still places at the edge', () => {
  const p = selectionPlacement({
    sel: { top: 100, bottom: 140, left: 10, right: 380 },
    area: null, w: 390 - 16, h: 88, vw: 390, vh: 800,
  });
  assert.ok(p);
  assert.equal(p.left, SELECTION_EDGE);
});

// ---------- the mounted bar ----------

test('a pre-layout width keeps the bar hidden instead of off screen', async () => {
  card.w = 3642;
  card.h = 88;
  pageSel = liveSel;
  const host = mount();
  try {
    // The mount effect attaches the selection listener a few macrotasks after
    // render, and a selectionchange fired before that is lost for good — so
    // the poll re-fires it until the bar answers instead of sleeping a guess.
    const bar = await until(() => {
      doc.dispatchEvent(new Ev('selectionchange'));
      return doc.querySelector('[role="dialog"]');
    }, 'the bar did not mount');
    assert.equal(bar.style.visibility, 'hidden', `visibility ${bar.style.visibility}`);
    assert.ok(parseFloat(bar.style.left) >= 0, `left ${bar.style.left} went off screen`);
  } finally {
    render(null, host);
    pageSel = null;
  }
});

test('a real width places the bar inside the viewport', async () => {
  card.w = 3642;
  card.h = 88;
  pageSel = liveSel;
  const host = mount();
  try {
    await until(() => {
      doc.dispatchEvent(new Ev('selectionchange'));
      return doc.querySelector('[role="dialog"]');
    }, 'the bar did not mount');
    assert.equal(doc.querySelector('[role="dialog"]').style.visibility, 'hidden');
    card.w = 416;
    fireEvent('resize');
    const bar = await until(() => {
      const el = doc.querySelector('[role="dialog"]');
      return el && el.style.visibility !== 'hidden' ? el : null;
    }, 'the bar never became visible');
    const left = parseFloat(bar.style.left);
    assert.ok(left >= SELECTION_EDGE && left <= 1280 - 416 - SELECTION_EDGE, `left ${bar.style.left}`);
    assert.ok(left <= 1116 && left + 416 >= 554, `left ${bar.style.left} does not overlap the selection`);
    assert.ok(parseFloat(bar.style.top) >= 0, `top ${bar.style.top}`);
    assert.notEqual(bar.style.visibility, 'hidden');
  } finally {
    render(null, host);
    pageSel = null;
  }
});

test('a collapsed selection unmounts the bar', async () => {
  card.w = 416;
  card.h = 88;
  pageSel = liveSel;
  const host = mount();
  try {
    await until(() => {
      doc.dispatchEvent(new Ev('selectionchange'));
      return doc.querySelector('[role="dialog"]');
    }, 'the bar did not mount');
    pageSel = { isCollapsed: true, rangeCount: 0, getRangeAt: () => { throw new Error('no range'); }, toString: () => '', removeAllRanges() {} };
    await until(() => {
      doc.dispatchEvent(new Ev('selectionchange'));
      return !doc.querySelector('[role="dialog"]');
    }, 'the bar did not unmount');
  } finally {
    render(null, host);
    pageSel = null;
  }
});

// The bar is an overlay too: while it shows, header drag regions stand down
// so a press beside it reaches the page and clears the selection.
test('a typed reply survives when the passage cannot be found', async () => {
  card.w = 416;
  card.h = 88;
  globalThis.Highlight = class { constructor() {} };
  globalThis.CSS = { highlights: { set() {}, delete() {} } };
  pageSel = liveSel;
  const host = mount();
  await until(() => {
    doc.dispatchEvent(new Ev('selectionchange'));
    return doc.querySelector('[role="dialog"]');
  }, 'the bar did not mount');
  const area = doc.querySelector('textarea');
  area.focus();
  selHost.textContent = 'gone';
  bumpTranscript();
  await sleep(40);
  try {
    assert.ok(doc.querySelector('[role="dialog"]'), 'the typed card closed when the passage was lost');
    selHost.textContent = 'the selected passage';
  } finally {
    render(null, host);
    pageSel = liveSel;
    selHost.textContent = 'the selected passage';
  }
});

test('an untouched card whose passage is gone closes after the retries', async () => {
  card.w = 416;
  card.h = 88;
  pageSel = liveSel;
  const host = mount();
  await until(() => {
    doc.dispatchEvent(new Ev('selectionchange'));
    return doc.querySelector('[role="dialog"]');
  }, 'the bar did not mount');
  selRange.getClientRects = () => [];
  rangeText = '';
  selHost.textContent = 'gone';
  bumpTranscript();
  await sleep(120);
  try {
    assert.equal(doc.querySelector('[role="dialog"]'), null, 'the card never closed');
    selHost.textContent = 'the selected passage';
    selRange.getClientRects = () => selRects;
    rangeText = 'the selected passage';
  } finally {
    render(null, host);
    pageSel = liveSel;
  }
});

test('Escape and an outside press close the card; a room change closes it too', async () => {
  card.w = 416;
  card.h = 88;
  pageSel = liveSel;
  const host = mount();
  try {
  await until(() => {
    doc.dispatchEvent(new Ev('selectionchange'));
    return doc.querySelector('[role="dialog"]');
  }, 'the bar did not mount');
  const esc = new Ev('keydown', { bubbles: true });
  esc.key = 'Escape';
  document.dispatchEvent(esc);
  await sleep(40);
  assert.equal(doc.querySelector('[role="dialog"]'), null);
  pageSel = liveSel;
  render(html`<${SelectionBar} room=${room} scroller=${scroller} onHold=${() => {}} />`, host);
  await until(() => {
    doc.dispatchEvent(new Ev('selectionchange'));
    return doc.querySelector('[role="dialog"]');
  }, 'reopen failed');
  doc.body.dispatchEvent(new Ev('pointerdown', { bubbles: true }));
  document.dispatchEvent(new Ev('pointerup', { bubbles: true }));
  pageSel = { isCollapsed: true, rangeCount: 0, getRangeAt: () => { throw new Error('no range'); }, toString: () => '', removeAllRanges() {} };
  doc.dispatchEvent(new Ev('selectionchange'));
  await sleep(40);
  assert.equal(doc.querySelector('[role="dialog"]'), null);
  pageSel = liveSel;
  room.key = 'other-room';
  render(html`<${SelectionBar} room=${room} scroller=${scroller} onHold=${() => {}} />`, host);
  await until(() => {
    doc.dispatchEvent(new Ev('selectionchange'));
    return doc.querySelector('[role="dialog"]');
  }, 'room mount failed');
  room.key = 'selbar-test';
  render(html`<${SelectionBar} room=${room} scroller=${scroller} onHold=${() => {}} />`, host);
  await sleep(20);
  assert.equal(doc.querySelector('[role="dialog"]'), null, 'the room change left the card open');
  } finally {
    render(null, host);
    pageSel = liveSel;
  }
});

test('onHold stays true while the card is open and releases only after a real close', async () => {
  card.w = 416;
  card.h = 88;
  pageSel = liveSel;
  holds.length = 0;
  const track = (v) => holds.push(v);
  function Parent({ tick }) {
    void tick;
    return html`<${SelectionBar} room=${room} scroller=${scroller} onHold=${track} />`;
  }
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Parent} tick=${0} />`, host);
  await until(() => {
    doc.dispatchEvent(new Ev('selectionchange'));
    return doc.querySelector('[role="dialog"]');
  }, 'the bar did not mount');
  const firstTrue = holds.indexOf(true);
  assert.ok(firstTrue >= 0, 'onHold was never set for the open card');
  assert.equal(holds.slice(firstTrue).filter((v) => v === false).length, 0, 'onHold went false while the card was open');
  const holdsBefore = holds.length;
  for (let tick = 1; tick <= 5; tick++) {
    render(html`<${Parent} tick=${tick} />`, host);
    await sleep(5);
  }
  assert.equal(holds.length, holdsBefore, 'a parent re-render called onHold again while the card was open');
  const esc = new Ev('keydown', { bubbles: true });
  esc.key = 'Escape';
  document.dispatchEvent(esc);
  await sleep(40);
  assert.ok(holds.at(-1) === false, 'Escape did not release the hold');
  render(null, host);
  host.remove();
  pageSel = null;
});

test('the bar carries data-overlay only while a selection holds it open', async () => {
  card.w = 416;
  card.h = 88;
  pageSel = liveSel;
  const host = mount();
  try {
    assert.equal(doc.querySelector('[data-overlay]'), null, 'a closed bar still marks an overlay');
    await until(() => {
      doc.dispatchEvent(new Ev('selectionchange'));
      return doc.querySelector('.selection-bar');
    }, 'the bar did not mount');
    const bar = doc.querySelector('.selection-bar');
    assert.ok(bar.hasAttribute('data-overlay'), 'the open bar lacks data-overlay');
    pageSel = { isCollapsed: true, rangeCount: 0, getRangeAt: () => { throw new Error('no range'); }, toString: () => '', removeAllRanges() {} };
    await until(() => {
      doc.dispatchEvent(new Ev('selectionchange'));
      return !doc.querySelector('.selection-bar');
    }, 'the bar did not unmount');
    assert.equal(doc.querySelector('[data-overlay]'), null, 'the marker outlived the bar');
  } finally {
    render(null, host);
    pageSel = null;
  }
});
