// A minimal DOM for component tests: just enough for preact to render,
// diff, and dispatch events, plus a MutationObserver and the focus/activeElement
// pair — because the popup-class invariant tests assert node identity, and
// only a real render can prove it. Not a browser: no layout, no CSS, no
// selector engine beyond the compound-and-descendant subset the tests use.
class ClassList {
  constructor(el) { this.el = el; }
  get _set() { return new Set((this.el.className || '').split(/\s+/).filter(Boolean)); }
  contains(c) { return this._set.has(c); }
  // add/remove/toggle are here because the Markdown renderer marks a message
  // that fell back to plain text with one — without them a transcript test
  // cannot render a user bubble at all, which is how the B-144 gate went
  // unexercised.
  add(...cs) { const s = this._set; for (const c of cs) s.add(c); this.el.className = [...s].join(' '); }
  remove(...cs) { const s = this._set; for (const c of cs) s.delete(c); this.el.className = [...s].join(' '); }
  toggle(c, force) {
    const want = force === undefined ? !this.contains(c) : !!force;
    if (want) this.add(c); else this.remove(c);
    return want;
  }
}
let observerQueue = [];
function flushObservers() {
  for (const o of observerQueue) {
    if (!o._records.length) continue;
    const batch = o._records; o._records = [];
    o._cb(batch);
  }
}
export class MutationObserver {
  constructor(cb) { this._cb = cb; this._records = []; }
  observe(target, opts) { this._target = target; this._opts = opts || {}; if (!observerQueue.includes(this)) observerQueue.push(this); }
  disconnect() { observerQueue = observerQueue.filter((o) => o !== this); }
}
const matchesObserved = (obs, node) => {
  let n = node;
  while (n) { if (n === obs._target) return true; n = n.parentNode; }
  return false;
};
const notifyChildren = (node, added, removed) => {
  for (const o of observerQueue) {
    if (!o._opts.childList || !matchesObserved(o, node)) continue;
    if (!o._opts.subtree && node !== o._target) continue;
    o._records.push({ type: 'childList', target: node, addedNodes: added, removedNodes: removed });
    queueMicrotask(flushObservers);
  }
};
// A failing assert prints both values with every enumerable field, to any
// depth and with custom inspect off. One element would print the whole
// document and every component in it, which ends in gigabytes. So the fields
// that lead to other nodes, or to Preact's tree (__k, l), are not enumerable.
const hide = (node, fields) => {
  for (const [key, value] of Object.entries(fields)) Object.defineProperty(node, key, { value, writable: true, configurable: true, enumerable: false });
};
class Node {
  constructor() { hide(this, { parentNode: null, childNodes: [], _evreg: {}, __k: undefined, l: undefined }); }
  get firstChild() { return this.childNodes[0] || null; }
  get lastChild() { return this.childNodes[this.childNodes.length - 1] || null; }
  get nextSibling() {
    if (!this.parentNode) return null;
    const i = this.parentNode.childNodes.indexOf(this);
    return this.parentNode.childNodes[i + 1] || null;
  }
  get previousSibling() {
    if (!this.parentNode) return null;
    const i = this.parentNode.childNodes.indexOf(this);
    return this.parentNode.childNodes[i - 1] || null;
  }
  get ownerDocument() { return doc; }
  get parentElement() { return this.parentNode?.nodeType === 1 ? this.parentNode : null; }
  get isConnected() {
    let n = this;
    while (n.parentNode) n = n.parentNode;
    return n.nodeType === 9;
  }
  appendChild(n) { return this.insertBefore(n, null); }
  insertBefore(n, ref) {
    if (n.parentNode) n.parentNode.removeChild(n);
    const i = ref == null ? -1 : this.childNodes.indexOf(ref);
    if (i < 0) this.childNodes.push(n); else this.childNodes.splice(i, 0, n);
    n.parentNode = this;
    notifyChildren(this, [n], []);
    return n;
  }
  removeChild(n) {
    const i = this.childNodes.indexOf(n);
    if (i >= 0) this.childNodes.splice(i, 1);
    n.parentNode = null;
    notifyChildren(this, [], [n]);
    return n;
  }
  replaceChild(n, old) { this.insertBefore(n, old); this.removeChild(old); return old; }
  // replaceWith and append take a node or, as a browser does, a string of text.
  replaceWith(...nodes) {
    const parent = this.parentNode;
    if (!parent) return;
    for (const n of nodes) parent.insertBefore(typeof n === 'string' ? doc.createTextNode(n) : n, this);
    parent.removeChild(this);
  }
  append(...nodes) { for (const n of nodes) this.appendChild(typeof n === 'string' ? doc.createTextNode(n) : n); }
  remove() { this.parentNode?.removeChild(this); }
  contains(n) { while (n) { if (n === this) return true; n = n.parentNode; } return false; }
  addEventListener(type, fn) { (this._evreg[type.toLowerCase()] ||= new Set()).add(fn); }
  removeEventListener(type, fn) { this._evreg[type]?.delete(fn); }
  dispatchEvent(e) {
    e.target ||= this;
    let node = this;
    while (node) {
      e.currentTarget = node;
      for (const fn of [...(node._evreg?.[e.type.toLowerCase()] || [])]) fn.call(node, e);
      if (e._stopped) break;
      node = node.parentNode || (node === doc.documentElement ? doc : null);
    }
    return !e.defaultPrevented;
  }
  get textContent() {
    if (this.nodeType === 3) return this.data;
    return this.childNodes.map((c) => c.textContent).join('');
  }
  set textContent(v) {
    if (this.nodeType === 3) { this.data = String(v); this.nodeValue = this.data; return; }
    while (this.childNodes.length) this.removeChild(this.childNodes[0]);
    if (v) this.appendChild(doc.createTextNode(String(v)));
  }
}
export class TextNode extends Node {
  constructor(data) { super(); this.nodeType = 3; this.data = data; this.nodeValue = data; this.splitText = null; }
  set data(v) { this._data = String(v); this.nodeValue = this._data; }
  get data() { return this._data; }
}
export class Element extends Node {
  constructor(tag, ns) {
    super();
    this.nodeType = 1;
    this.tagName = tag.toUpperCase();
    this.localName = tag.toLowerCase();
    this.namespaceURI = ns || 'http://www.w3.org/1999/xhtml';
    this.attributes = {};
    this.className = '';
    this.style = {
      setProperty(name, value) { this[name] = value == null ? '' : String(value); },
      removeProperty(name) { delete this[name]; },
      getPropertyValue(name) { return this[name] || ''; },
    };
    this.scrollTop = 0;
    hide(this, { classList: new ClassList(this) }); this.onclick = null; this.oninput = null; this.onchange = null; this.onkeydown = null; this.onscroll = null; this.onpaste = null; this.ondragstart = null; this.ondragend = null; this.onsubmit = null; this.oncancel = null; this.onclose = null; this.onwheel = null;
  }
  setAttribute(name, v) {
    this.attributes[name] = String(v);
    if (name === 'class') this.className = String(v);
    for (const o of observerQueue) if (o._opts.attributes && matchesObserved(o, this)) { o._records.push({ type: 'attributes', target: this, attributeName: name, addedNodes: [], removedNodes: [] }); queueMicrotask(flushObservers); }
  }
  getAttribute(name) { return name in this.attributes ? this.attributes[name] : null; }
  removeAttribute(name) { delete this.attributes[name]; if (name === 'class') this.className = ''; }
  hasAttribute(name) { return name in this.attributes; }
  focus() { doc.activeElement = this; }
  // Text controls keep a selection the way the browser does, so an editor
  // that transforms the selected text can be driven from a test.
  setSelectionRange(start, end) { this.selectionStart = start; this.selectionEnd = end; }
  select() { this.setSelectionRange(0, String(this.value ?? this.attributes.value ?? '').length); }
  blur() { if (doc.activeElement === this) doc.activeElement = doc.body; }
  click() { this.dispatchEvent(new Ev('click', { bubbles: true })); }
  // Modal dialogs are elements in the shim too: open is the only state the
  // component layer reads, and close reports itself the way the browser does.
  showModal() { this.open = true; this.setAttribute('open', ''); }
  close() {
    this.open = false;
    this.removeAttribute('open');
    this.dispatchEvent(new Ev('close'));
  }
  getBoundingClientRect() { return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 }; }
  scrollIntoView() {}
  matches(sel) { return selectorGroups(sel).some((parts) => matchChain(this, parts)); }
  closest(sel) { let n = this; while (n && n.nodeType === 1) { if (n.matches(sel)) return n; n = n.parentNode; } return null; }
  get offsetHeight() { return 0; }
  get offsetWidth() { return 0; }
  get clientHeight() { return 0; }
  get scrollHeight() { return 0; }
  // The Markdown reconciler walks element children by index; the shim has
  // childNodes but no filtered view, and without one no user bubble renders.
  get children() { return this.childNodes.filter((c) => c.nodeType === 1); }
  get firstElementChild() { return this.children[0] || null; }
  get childElementCount() { return this.children.length; }
  // dataset reads and writes the data-* attributes under camel-cased keys.
  get dataset() {
    const el = this;
    const attr = (key) => 'data-' + String(key).replace(/[A-Z]/g, (c) => '-' + c.toLowerCase());
    return new Proxy({}, {
      get: (_t, key) => el.getAttribute(attr(key)) ?? undefined,
      set: (_t, key, value) => { el.setAttribute(attr(key), value); return true; },
    });
  }
  // innerHTML takes the markup the renderer hands over (marked output and the
  // sanitizer's kept tags) and builds the tree from it, as a browser would.
  set innerHTML(html) {
    while (this.childNodes.length) this.removeChild(this.childNodes[0]);
    for (const n of [...parseFragment(String(html)).childNodes]) this.appendChild(n);
  }
  _walk(out) { out.push(this); for (const c of this.childNodes) if (c._walk) c._walk(out); return out; }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  querySelectorAll(sel) {
    const all = [];
    const seen = new Set();
    for (const parts of selectorGroups(sel)) {
      for (const el of this._walk([])) { if (el === this || seen.has(el)) continue; if (matchChain(el, parts)) { seen.add(el); all.push(el); } }
    }
    return all;
  }
}
// A selector list is comma-separated; a comma inside brackets or quotes does
// not split. Each arm is a descendant chain the element must match on its
// own — 'input, textarea' finds both, not a textarea inside an input.
function selectorGroups(sel) {
  const arms = [];
  let depth = 0, quote = null, start = 0;
  for (let i = 0; i < sel.length; i++) {
    const c = sel[i];
    if (quote) { if (c === quote) quote = null; continue; }
    if (c === '"' || c === "'") { quote = c; continue; }
    if (c === '[') depth++;
    else if (c === ']') depth--;
    else if (c === ',' && depth === 0) { arms.push(sel.slice(start, i)); start = i + 1; }
  }
  arms.push(sel.slice(start));
  return arms.map((arm) => splitDescendants(arm.trim())).filter((parts) => parts.length);
}
// Descendant combinators are whitespace, but not inside brackets or quotes:
// 'select[aria-label="Holds on"]' is one compound, not two.
function splitDescendants(arm) {
  const parts = [];
  let depth = 0, quote = null, start = 0;
  for (let i = 0; i <= arm.length; i++) {
    const c = arm[i];
    if (quote) { if (c === quote) quote = null; continue; }
    if (c === '"' || c === "'") { quote = c; continue; }
    if (c === '[') depth++;
    else if (c === ']') depth--;
    else if ((c === ' ' || c === '\t' || c === '\n' || c === '>' || i === arm.length) && depth === 0) {
      if (i > start) parts.push(arm.slice(start, i).trim());
      start = i + 1;
      if (c === '>') { while (arm[start] === ' ') start++; }
    }
  }
  return parts.filter(Boolean).map(parseSimple);
}
function parseSimple(s) {
  const m = { tag: null, classes: [], attrs: [] };
  const re = /(^[a-zA-Z][\w-]*)|(\.[\w-]+)|(\[[\w-]+(?:[*^$~]?=(?:"[^"]*"|'[^']*'|[^\]"']+))?\])/g;
  let x;
  while ((x = re.exec(s))) {
    if (x[1]) m.tag = x[1].toLowerCase();
    else if (x[2]) m.classes.push(x[2].slice(1));
    else if (x[3]) {
      const am = /^([\w-]+)(?:([*^$~])?=(?:"([^"]*)"|'([^']*)'|([^\]"']+)))?$/.exec(x[3].slice(1, -1));
      if (am) m.attrs.push([am[1], am[2] || '=', am[3] ?? am[4] ?? am[5] ?? null]);
    }
  }
  return m;
}
function matchSimple(el, m) {
  if (!el.tagName) return false;
  if (m.tag && el.localName !== m.tag) return false;
  for (const c of m.classes) if (!el.classList.contains(c)) return false;
  for (const [name, op, val] of m.attrs) {
    const v = el.getAttribute(name);
    if (val == null) { if (v == null) return false; continue; }
    if (v == null) return false;
    const s = String(v);
    const bad = op === '^' ? !s.startsWith(val) : op === '$' ? !s.endsWith(val)
      : op === '*' ? !s.includes(val) : op === '~' ? !s.split(/\s+/).includes(val) : s !== val;
    if (bad) return false;
  }
  return true;
}
function matchChain(el, parts) {
  if (!matchSimple(el, parts[parts.length - 1])) return false;
  let anc = el.parentNode;
  for (let i = parts.length - 2; i >= 0; i--) {
    while (anc && !matchSimple(anc, parts[i])) anc = anc.parentNode;
    if (!anc) return false;
    anc = anc.parentNode;
  }
  return true;
}
export class Ev {
  constructor(type, opts = {}) {
    Object.assign(this, opts);
    this.type = type;
    this._stopped = false;
    this.defaultPrevented = false;
    this.bubbles = !!opts.bubbles;
  }
  stopPropagation() { this._stopped = true; }
  preventDefault() { this.defaultPrevented = true; }
  stopImmediatePropagation() { this._stopped = true; }
}
class Doc extends Node {
  constructor() {
    super();
    this.nodeType = 9;
    hide(this, { documentElement: new Element('html'), body: new Element('body'), activeElement: null });
    this.documentElement.appendChild(this.body);
    this.documentElement.parentNode = this;
    this.activeElement = this.body;
  }
  createElement(tag) { return new Element(tag); }
  createElementNS(ns, tag) { return new Element(tag, ns); }
  createTextNode(data) { return new TextNode(data); }
  createRange() { return new ShimRange(); }
  createTreeWalker(root, mask = 0xffffffff) { return new ShimTreeWalker(root, mask); }
  querySelector(sel) { return this.documentElement.querySelector(sel); }
  querySelectorAll(sel) { return this.documentElement.querySelectorAll(sel); }
  // The '#id' selector is not part of the shim's grammar; getElementById
  // answers it the way a browser does — by the id attribute.
  getElementById(id) {
    for (const el of this.documentElement._walk([])) {
      if (el.nodeType === 1 && (el.getAttribute('id') === id || el.id === id)) return el;
    }
    return null;
  }
}
// Ranges and tree walkers: the two pieces the renderer's pass over text nodes
// uses (lib/usermark.js applyRefHighlights). Only what that pass needs: a range
// inside one text node, and a walk over text and element nodes.
const NODE_FILTER = { SHOW_ELEMENT: 1, SHOW_TEXT: 4, SHOW_ALL: 0xffffffff };
class ShimRange {
  constructor() { this.s = null; this.e = null; }
  setStart(node, offset) { this.s = [node, offset]; }
  setEnd(node, offset) { this.e = [node, offset]; }
  get collapsed() { return !this.s || !this.e || (this.s[0] === this.e[0] && this.s[1] === this.e[1]); }
  cloneRange() { const r = new ShimRange(); r.s = this.s; r.e = this.e; return r; }
  toString() {
    if (!this.s || !this.e || this.s[0] !== this.e[0] || this.s[0].nodeType !== 3) return '';
    const t = this.s[0].data;
    return t.slice(this.s[1], this.e[1]);
  }
  getClientRects() {
    return this.toString() ? [{ top: 100, bottom: 120, left: 554, right: 1116, width: 562, height: 20 }] : [];
  }
  getBoundingClientRect() {
    const r = this.getClientRects();
    return r[0] || { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 };
  }
  surroundContents(el) {
    const [node, from] = this.s;
    const [other, to] = this.e;
    if (node !== other || node.nodeType !== 3) throw new Error('shim: a range is wrapped inside one text node only');
    const parent = node.parentNode;
    const text = node.data;
    if (text.slice(0, from)) parent.insertBefore(doc.createTextNode(text.slice(0, from)), node);
    el.appendChild(doc.createTextNode(text.slice(from, to)));
    parent.insertBefore(el, node);
    if (text.slice(to)) parent.insertBefore(doc.createTextNode(text.slice(to)), node);
    parent.removeChild(node);
  }
}
class ShimTreeWalker {
  constructor(root, mask) {
    this.queue = [];
    const visit = (n) => {
      for (const c of n.childNodes) {
        if ((mask >> (c.nodeType - 1)) & 1) this.queue.push(c);
        visit(c);
      }
    };
    visit(root);
  }
  nextNode() { return this.queue.shift() ?? null; }
}

// The markup the renderer writes: tags with quoted or bare attributes, text with
// the named and numeric entities, and comments dropped. A "<" that opens no tag
// is text, as a browser reads it.
const VOID = new Set(['area', 'base', 'br', 'col', 'embed', 'hr', 'img', 'input', 'link', 'meta', 'source', 'track', 'wbr']);
const ENTITY = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ' };
const decodeEntities = (s) => s.replace(/&(#[xX][0-9a-fA-F]+|#\d+|[a-zA-Z]+);/g, (m, e) => {
  if (e[0] === '#') return String.fromCodePoint(e[1] === 'x' || e[1] === 'X' ? parseInt(e.slice(2), 16) : parseInt(e.slice(1), 10));
  return ENTITY[e] ?? m;
});
const TAG = /<(\/?)([a-zA-Z][\w-]*)((?:\s+[^\s"'<>\/=]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'=<>`]+))?)*)\s*(\/?)>/y;
const ATTR = /([^\s"'<>\/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
export function parseFragment(src) {
  const frag = new Element('div');
  const stack = [frag];
  let i = 0;
  while (i < src.length) {
    const top = stack[stack.length - 1];
    if (src[i] === '<') {
      if (src.startsWith('<!--', i)) { const end = src.indexOf('-->', i + 4); i = end < 0 ? src.length : end + 3; continue; }
      TAG.lastIndex = i;
      const m = TAG.exec(src);
      if (m) {
        i = TAG.lastIndex;
        const name = m[2].toLowerCase();
        if (m[1]) {
          for (let k = stack.length - 1; k > 0; k--) if (stack[k].localName === name) { stack.length = k; break; }
        } else {
          const el = new Element(name);
          for (const a of (m[3] || '').matchAll(ATTR)) el.setAttribute(a[1].toLowerCase(), decodeEntities(a[2] ?? a[3] ?? a[4] ?? ''));
          top.appendChild(el);
          if (!m[4] && !VOID.has(name)) stack.push(el);
        }
        continue;
      }
    }
    let j = src.indexOf('<', i + 1);
    if (j < 0) j = src.length;
    top.appendChild(doc.createTextNode(decodeEntities(src.slice(i, j))));
    i = j;
  }
  return frag;
}

export const doc = new Doc();
// installDOM puts the document on globalThis for a component test and
// returns a restore function. Import order matters: modules that read
// document at evaluation time must load after install.
export function installDOM() {
  const prev = { document: globalThis.document, MutationObserver: globalThis.MutationObserver, matchMedia: globalThis.matchMedia };
  globalThis.document = doc;
  globalThis.MutationObserver = MutationObserver;
  globalThis.matchMedia = globalThis.matchMedia || (() => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
  globalThis.requestAnimationFrame = globalThis.requestAnimationFrame || ((fn) => setTimeout(() => fn(Date.now()), 0));
  globalThis.cancelAnimationFrame = globalThis.cancelAnimationFrame || ((id) => clearTimeout(id));
  globalThis.NodeFilter = globalThis.NodeFilter || NODE_FILTER;
  globalThis.Element = Element;
  globalThis.ResizeObserver = globalThis.ResizeObserver || class { observe() {} unobserve() {} disconnect() {} };
  globalThis.innerHeight = globalThis.innerHeight || 800;
  globalThis.innerWidth = globalThis.innerWidth || 1280;
  return () => {
    if (prev.document === undefined) delete globalThis.document; else globalThis.document = prev.document;
    if (prev.MutationObserver === undefined) delete globalThis.MutationObserver; else globalThis.MutationObserver = prev.MutationObserver;
  };
}
