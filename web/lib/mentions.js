// Mentions: an "@label" in a message names a thread. mentionIndex resolves a
// label to the thread it names; mentionThread links every label the index knows
// inside rendered prose. Labels are the server's (valueobject.RoomLabel): a–z,
// 0–9, inner hyphens, 24 characters at most.

// A thread's hash route: the app's own router opens it on a plain link click.
const THREAD = '#/c/';

// A mention is "@" and a label run. The character before the "@" must be the
// start of the text, a space, or an opening or punctuation mark: a letter or
// digit there makes the run part of an address or a path (name@host, ./a@b),
// which never links.
const RUN = /@[a-z0-9][a-z0-9-]*/g;
export const BEFORE = /[\s([{"'*,;:!?]/;

// Text under these is never linked: code is literal, a link is a link already,
// a button is a control, and a thread's own mark or a reference chip is a
// finished link or selection.
const SKIP = new Set(['A', 'CODE', 'PRE', 'BUTTON']);
const MARKED = (el) => SKIP.has(el.tagName) || el.hasAttribute('data-thread') || el.classList.contains('useref');

// FNV-1a over the index entries: a short, stable key a rendered block can compare.
export const fnv = (s) => {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 0x01000193);
  return (h >>> 0).toString(36);
};

// The last index built. It is keyed on the list it came from (its reference and
// length) and on the room's own label and id, so a changed list rebuilds it.
let cache = null;

// mentionIndex resolves an "@label" a message writes to the thread it names.
// The loaded thread list is the source; the room's own record resolves too, so a
// deep-linked thread still names its neighbours. The key is what a rendered
// block compares to decide whether to render again.
export function mentionIndex(list, room) {
  const id = room?.id || '';
  const label = room?.label || '';
  const count = list?.length ?? 0;
  if (cache && cache.list === list && cache.count === count && cache.id === id && cache.label === label) return cache.index;
  const byLabel = new Map();
  for (const x of list || []) if (x?.label && x.id) byLabel.set(x.label, x.id);
  if (label && id) byLabel.set(label, id);
  const entries = [...byLabel].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
  const index = {
    key: fnv(entries.map(([l, i]) => l + '=' + i).join(',')),
    href: (name) => (byLabel.has(name) ? THREAD + encodeURIComponent(byLabel.get(name)) : ''),
  };
  cache = { list, count, id, label, index };
  return index;
}

// mentionThread links every "@label" the index knows inside rendered prose. It
// never touches code, an existing link, a reference chip, or a label it cannot
// resolve, and the visible text stays as written.
export function mentionThread(root, href) {
  if (!root || !href || shielded(root)) return;
  for (const node of proseText(root, [])) linkText(node, href);
}

// shielded is true when the element is, or sits inside, text a mention never links.
export function shielded(el) {
  for (let n = el; n && n.nodeType === 1; n = n.parentNode) if (MARKED(n)) return true;
  return false;
}

// proseText lists the text nodes below el that are prose. The walk does not go
// into anything MARKED names, so text under it is never a candidate.
export function proseText(el, out) {
  for (const child of [...el.childNodes]) {
    if (child.nodeType === 3) out.push(child);
    else if (child.nodeType === 1 && !MARKED(child)) proseText(child, out);
  }
  return out;
}

// precedingText is the last character before a text node: a mention's "@" may
// open the node, and what came before decides whether it is a mention.
export const precedingText = (node) => (node.previousSibling?.textContent || '').slice(-1);

// linkText replaces one text node with the same text, its mentions wrapped in
// links. The nodes are built and placed, not split, so the text is copied exactly.
function linkText(node, href) {
  const text = node.data;
  const hits = [];
  for (const m of text.matchAll(RUN)) {
    const run = m[0].replace(/-+$/, '');
    const before = m.index > 0 ? text[m.index - 1] : precedingText(node);
    if (before && !BEFORE.test(before)) continue;
    const url = href(run.slice(1));
    if (url) hits.push({ at: m.index, run, url });
  }
  if (!hits.length) return;
  const doc = node.ownerDocument;
  const parts = [];
  let last = 0;
  for (const h of hits) {
    if (h.at > last) parts.push(doc.createTextNode(text.slice(last, h.at)));
    const a = doc.createElement('a');
    a.className = 'mention';
    a.setAttribute('data-thread', decodeURIComponent(h.url.slice(THREAD.length)));
    a.setAttribute('href', h.url);
    a.setAttribute('title', 'Open the thread ' + h.run);
    a.appendChild(doc.createTextNode(h.run));
    parts.push(a);
    last = h.at + h.run.length;
  }
  if (last < text.length) parts.push(doc.createTextNode(text.slice(last)));
  const parent = node.parentNode;
  for (const p of parts) parent.insertBefore(p, node);
  parent.removeChild(node);
}
