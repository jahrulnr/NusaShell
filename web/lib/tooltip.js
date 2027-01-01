// Tooltips drawn by the app. The browser's own come from an element's title
// attribute and look like the operating system's, so the first time the
// pointer rests on an element with one, its text moves to data-tip and shows
// in the app's own bubble; nothing else in the code needs to change. An icon
// with no other name keeps the text as its aria-label.
//
// A title is a label for a control, not a place to explain a feature: a long
// instruction turns into a panel over the transcript the reader was reading.
// Keep them to a few words and put explanations in the interface itself.
import { topLayerHost } from './toplayer.js';

const DELAY = 450;   // rest before a label appears
const DWELL = 6000;  // and it leaves on its own; nothing sits over content
const CHECK = 200;   // how often a shown bubble makes sure its element is still there
let bubble;
let timer;
let dwell;
let check;
let current;

function hide() {
  clearTimeout(timer);
  clearTimeout(dwell);
  clearInterval(check);
  timer = 0;
  dwell = 0;
  current = null;
  bubble?.remove();
}

// area is where a bubble may sit: the window, less the side the native
// browser tab is on. Desktop paints that tab above the page, at the slot's
// rectangle, so a bubble reaching into it would be hidden.
function area(r) {
  const box = { left: 4, top: 4, right: innerWidth - 4, bottom: innerHeight - 4 };
  const slot = document.querySelector('[data-native-browser-slot]')?.getBoundingClientRect();
  if (!slot?.width || !slot.height) return box;
  if (r.right <= slot.left) box.right = slot.left - 4;
  else if (r.left >= slot.right) box.left = slot.right + 4;
  else if (r.bottom <= slot.top) box.bottom = slot.top - 4;
  else if (r.top >= slot.bottom) box.top = slot.bottom + 4;
  return box;
}

// anchorOf is where an element is on screen, or null when it is not there any
// more. A live turn draws its rows again while the pointer rests on one, and a
// removed element answers an all-zero rectangle: the window's top left corner.
function anchorOf(el) {
  if (!el.isConnected) return null;
  const r = el.getBoundingClientRect();
  return r.width || r.height ? r : null;
}

function show(el, text) {
  hide();
  const r = anchorOf(el);
  if (!r) return;
  current = el;
  bubble = document.createElement('div');
  bubble.setAttribute('role', 'tooltip');
  bubble.className = 'fixed z-[10002] pointer-events-none rounded-lg border border-line bg-raised px-2.5 py-1.5 text-xs text-fg shadow-pop break-words';
  bubble.style.whiteSpace = 'pre-line';
  bubble.style.left = '0';
  bubble.style.top = '0';
  bubble.textContent = text;
  topLayerHost(el).appendChild(bubble);
  const box = area(r);
  bubble.style.maxWidth = `min(18rem, ${box.right - box.left}px)`;
  const b = bubble.getBoundingClientRect();
  bubble.style.left = Math.max(box.left, Math.min(r.left + r.width / 2 - b.width / 2, box.right - b.width)) + 'px';
  const below = r.bottom + 6;
  const above = r.top - 6 - b.height;
  bubble.style.top = (below + b.height <= box.bottom ? below
    : above >= box.top ? above
    : Math.max(box.top, Math.min(below, box.bottom - b.height))) + 'px';
  dwell = setTimeout(hide, DWELL);
  // No event says that the element left or moved under the bubble.
  check = setInterval(() => {
    const now = anchorOf(el);
    if (!now || Math.abs(now.left - r.left) > 2 || Math.abs(now.top - r.top) > 2) hide();
  }, CHECK);
}

// tipAt shows the same bubble anchored to a viewport point, for hover
// surfaces that have no element of their own — the terminal's link grid.
// content is a node the caller built; a string shows as text.
export function tipAt(x, y, content) {
  hide();
  bubble = document.createElement('div');
  bubble.setAttribute('role', 'tooltip');
  bubble.className = 'fixed z-[10002] pointer-events-none rounded-lg border border-line bg-raised px-2.5 py-1.5 text-xs text-fg shadow-pop break-words';
  bubble.style.whiteSpace = 'pre-line';
  bubble.style.left = '0';
  bubble.style.top = '0';
  if (typeof content === 'string') bubble.textContent = content;
  else bubble.append(content);
  document.body.appendChild(bubble);
  const box = area({ left: x, right: x, top: y, bottom: y });
  bubble.style.maxWidth = `min(18rem, ${box.right - box.left}px)`;
  const b = bubble.getBoundingClientRect();
  bubble.style.left = Math.max(box.left, Math.min(x + 12, box.right - b.width)) + 'px';
  bubble.style.top = Math.max(box.top, Math.min(y + 16, box.bottom - b.height)) + 'px';
  dwell = setTimeout(hide, DWELL);
}

export function hideTip() { hide(); }

// tipFor takes over an element's title and answers its text.
function tipFor(el) {
  const title = el.getAttribute('title');
  if (title !== null) {
    el.removeAttribute('title');
    if (title.trim()) {
      el.dataset.tip = title;
      if (!el.hasAttribute('aria-label') && !el.textContent.trim()) el.setAttribute('aria-label', title);
    } else {
      delete el.dataset.tip;
    }
  }
  return el.dataset.tip || '';
}

export function installTooltips() {
  const target = (e) => e.target.closest?.('[title], [data-tip]');
  document.addEventListener('pointerover', (e) => {
    // Touch has no hover, and a pointer that is dragging (selecting text,
    // moving a divider) is working, not asking for a label.
    if (e.pointerType === 'touch' || e.buttons) return;
    const el = target(e);
    if (!el || el === current) return;
    hide();
    const text = tipFor(el);
    if (text) timer = setTimeout(() => show(el, text), DELAY);
  }, true);
  document.addEventListener('pointerout', (e) => {
    if (current || timer) {
      const el = target(e);
      if (el && !el.contains(e.relatedTarget)) hide();
    }
  }, true);
  // Keyboard focus shows it at once; activation, Escape, or scroll hides it.
  document.addEventListener('focusin', (e) => {
    const el = target(e);
    if (!el || !el.matches(':focus-visible')) return;
    const text = tipFor(el);
    if (text) show(el, text);
  }, true);
  document.addEventListener('focusout', hide, true);
  document.addEventListener('pointerdown', hide, true);
  // A keyboard activation dispatches a click without a pointer press.
  document.addEventListener('click', (e) => { if (e.detail === 0) hide(); }, true);
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape') hide(); }, true);
  document.addEventListener('scroll', hide, true);
  // A bubble anchored to a rect that moved (a resize, another window taking
  // focus) is worse than none.
  window.addEventListener('resize', hide);
  window.addEventListener('blur', hide);
}
