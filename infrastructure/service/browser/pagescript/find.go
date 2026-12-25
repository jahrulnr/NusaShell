package pagescript

import (
	"encoding/json"
	"fmt"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// findJS searches the text a reader sees and marks every match with the CSS
// highlight API, which draws over the page without changing its document. It
// keeps nothing but the range of the current match, on a property the page
// does not list. Each call reads the page again, so a match the page added or
// removed counts from the next step on.
//
// step 1 and -1 move from the current match, wrapping around; 0 stays on it,
// or starts at the first match from the top of the viewport. An empty query
// clears the marks.
const findJS = `((query, step, cap) => {
  const KEY = Symbol.for('nusa.find'), ALL = 'nusa-find', ACTIVE = 'nusa-find-active';
  if (!window.Highlight || !CSS.highlights) return { matches: 0, active: 0 };
  CSS.highlights.delete(ALL); CSS.highlights.delete(ACTIVE);
  const words = query.trim().split(/\s+/).filter(Boolean);
  if (!words.length || !document.body) { delete document[KEY]; return { matches: 0, active: 0 }; }

  // One string of the page's text; BREAK keeps a match inside its block.
  const BREAK = '\u0000', parts = [], nodes = [], starts = [];
  let length = 0;
  const add = (s, node) => { if (node) { nodes.push(node); starts.push(length); } parts.push(s); length += s.length; };
  const read = (node) => {
    if (node.nodeType === 3) { if (node.data) add(node.data, node); return; }
    if (node.nodeType !== 1) return;
    if (/^(script|style|noscript|template|textarea|select|iframe|object|svg)$/i.test(node.localName)) return;
    if (node.localName === 'br') { add('\n'); return; }
    const display = getComputedStyle(node).display;
    if (display === 'none') return;
    const block = !/^(inline|contents|ruby)/.test(display);
    if (block) add(BREAK);
    const slotted = node.localName === 'slot' ? node.assignedNodes() : [];
    for (const child of slotted.length ? slotted : (node.shadowRoot || node).childNodes) read(child);
    if (block) add(BREAK);
  };
  read(document.body);
  const text = parts.join('');
  const pattern = new RegExp(words.map((w) => w.replace(/[\\^$.*+?()[\]{}|\/]/g, '\\$&')).join('\\s+'), 'giu');
  const nodeAt = (i) => {
    let lo = 0, hi = starts.length - 1;
    while (lo < hi) { const mid = (lo + hi + 1) >> 1; if (starts[mid] <= i) lo = mid; else hi = mid - 1; }
    return lo;
  };
  const found = [], places = [];
  for (let m; found.length < cap && (m = pattern.exec(text));) {
    const a = nodeAt(m.index), b = nodeAt(m.index + m[0].length - 1);
    if (!nodes[a].parentElement?.checkVisibility({ visibilityProperty: true, opacityProperty: true })) continue;
    const range = document.createRange();
    try {
      range.setStart(nodes[a], m.index - starts[a]);
      range.setEnd(nodes[b], m.index + m[0].length - starts[b]);
    } catch { continue; }
    if (range.getClientRects().length) { found.push(range); places.push(m.index); }
  }
  if (!found.length) { delete document[KEY]; return { matches: 0, active: 0 }; }

  // The current match is where its text node stands in the page now, which
  // holds across shadow roots, where ranges do not compare.
  const kept = document[KEY], node = kept ? nodes.indexOf(kept.startContainer) : -1;
  const at = node < 0 ? -1 : starts[node] + kept.startOffset;
  let active;
  if (at < 0) active = Math.max(0, found.findIndex((r) => r.getBoundingClientRect().bottom >= 0));
  else if (step < 0) { active = places.findLastIndex((p) => p < at); if (active < 0) active = found.length - 1; }
  else active = Math.max(0, places.findIndex((p) => (step > 0 ? p > at : p >= at)));
  const current = found[active];
  Object.defineProperty(document, KEY, { value: current, configurable: true, enumerable: false });

  const sheet = new CSSStyleSheet();
  sheet.replaceSync('::highlight(nusa-find){background-color:#ffe066;color:#000}::highlight(nusa-find-active){background-color:#ff8c1a;color:#000}');
  for (const root of new Set(found.map((r) => r.startContainer.getRootNode()))) {
    root.adoptedStyleSheets = [...root.adoptedStyleSheets.filter((s) => !s[KEY]), sheet];
  }
  sheet[KEY] = true;
  CSS.highlights.set(ALL, new Highlight(...found));
  const mark = new Highlight(current);
  mark.priority = 1;
  CSS.highlights.set(ACTIVE, mark);

  // Bring the match into view in every box that scrolls, inner one first.
  const root = document.scrollingElement;
  for (let el = current.startContainer.parentElement; el; el = el.assignedSlot || el.parentElement || el.getRootNode().host) {
    const page = el === root || !(el.parentElement || el.getRootNode().host);
    const box = page ? { top: 0, left: 0, bottom: innerHeight, right: innerWidth } : el.getBoundingClientRect();
    const style = getComputedStyle(el), r = current.getBoundingClientRect(), to = page ? root : el;
    if (page || /auto|scroll|hidden/.test(style.overflowY)) {
      if (r.top < box.top || r.bottom > box.bottom) to.scrollBy({ top: (r.top + r.bottom - box.top - box.bottom) / 2, behavior: 'instant' });
    }
    if (page || /auto|scroll|hidden/.test(style.overflowX)) {
      if (r.left < box.left || r.right > box.right) to.scrollBy({ left: (r.left + r.right - box.left - box.right) / 2, behavior: 'instant' });
    }
    if (page) break;
  }
  return { matches: found.length, active: active + 1 };
})`

// Find builds the expression that finds query in the page and moves step
// matches from the current one; an empty query clears the marks.
func Find(query string, step int) string {
	q, _ := json.Marshal(query)
	return fmt.Sprintf("%s(%s, %d, %d)", findJS, q, step, dservice.MaxBrowserFindMatches)
}
