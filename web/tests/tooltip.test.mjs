// Tooltip placement never lets a bubble reach under the native browser
// tab: the window minus the side [data-native-browser-slot] sits on is
// the bubble's box, for the element-anchored show() and for tipAt()'s
// point anchor alike. The shim DOM has no layout, so rects are stubbed:
// the bubble reports the 280x40 the cases assume, the slot and anchors
// their own _rect, everything else a zero rect.
import { installDOM, doc, Element, Ev } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
globalThis.window = globalThis;
globalThis.addEventListener = () => {};
globalThis.removeEventListener = () => {};
globalThis.innerWidth = 1000;
globalThis.innerHeight = 600;

const { installTooltips, tipAt, hideTip } = await import('../lib/tooltip.js');
installTooltips();

const BUBBLE = { left: 0, top: 0, right: 280, bottom: 40, width: 280, height: 40 };
const ZERO = { left: 0, top: 0, right: 0, bottom: 0, width: 0, height: 0 };
Element.prototype.getBoundingClientRect = function () {
  if (this.getAttribute('role') === 'tooltip') return BUBBLE;
  return this._rect || ZERO;
};

const rect = (left, right, top, bottom) => ({ left, right, top, bottom, width: right - left, height: bottom - top });
// The slot of the shared cases: the right part of a 1000x600 window.
const SLOT = rect(600, 1000, 100, 600);
const ANCHOR = rect(550, 590, 500, 524);

const bubble = () => doc.body.querySelector('[role="tooltip"]');

function setSlot(r) {
  doc.body.querySelector('[data-native-browser-slot]')?.remove();
  if (!r) return;
  const el = doc.createElement('div');
  el.setAttribute('data-native-browser-slot', '');
  el._rect = r;
  doc.body.appendChild(el);
}

// Keyboard focus shows the bubble at once; the pointer path waits 450ms.
function showAt(r) {
  const el = doc.createElement('button');
  el.dataset.tip = 'a label';
  el._rect = r;
  doc.body.appendChild(el);
  el.dispatchEvent(new Ev('focusin'));
  return bubble();
}

beforeEach(() => { hideTip(); setSlot(null); doc.body.textContent = ''; });
afterEach(() => hideTip());

test('an anchor left of the slot clamps the bubble inside the free side', () => {
  setSlot(SLOT);
  const b = showAt(ANCHOR);
  assert.equal(b.style.maxWidth, 'min(18rem, 592px)');
  assert.equal(b.style.left, '316px');
  assert.equal(b.style.top, '530px');
});

test('the same anchor with no slot centers in the whole window', () => {
  const b = showAt(ANCHOR);
  assert.equal(b.style.left, '430px');
  assert.equal(b.style.top, '530px');
});

test('an anchor above the slot flips the bubble over it', () => {
  setSlot(SLOT);
  const b = showAt(rect(700, 724, 70, 94));
  assert.equal(b.style.left, '572px');
  assert.equal(b.style.top, '24px');
});

test('a slot with no size leaves the whole window', () => {
  setSlot(rect(600, 600, 100, 100));
  const b = showAt(ANCHOR);
  assert.equal(b.style.left, '430px');
  assert.equal(b.style.top, '530px');
});

test('tipAt clamps its point offset into the same box', () => {
  setSlot(SLOT);
  tipAt(560, 500, 'x');
  const b = bubble();
  assert.equal(b.style.maxWidth, 'min(18rem, 592px)');
  assert.equal(b.style.left, '316px');
  assert.equal(b.style.top, '516px');
});
