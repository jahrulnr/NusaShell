// DOMPurify needs a real DOM. The double keeps the registration surface and
// runs attribute hooks over the shim's parsed tree; it is not a sanitizer.
import { parseFragment } from './dom.mjs';

const hooks = new Map();
const VOID = new Set(['area', 'base', 'br', 'col', 'embed', 'hr', 'img', 'input', 'link', 'meta', 'source', 'track', 'wbr']);
const escapeText = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
const escapeAttr = (s) => escapeText(s).replace(/"/g, '&quot;');

function serialize(node) {
  if (node.nodeType === 3) return escapeText(node.data);
  if (node.nodeType !== 1) return node.childNodes.map((n) => serialize(n)).join('');
  const attrs = Object.entries(node.attributes).map(([name, value]) => ` ${name}="${escapeAttr(value)}"`).join('');
  if (VOID.has(node.localName)) return `<${node.localName}${attrs}>`;
  return `<${node.localName}${attrs}>${node.childNodes.map((n) => serialize(n)).join('')}</${node.localName}>`;
}

const hookList = (name) => hooks.get(name) || [];
const purify = function purify(dirty) {
  const src = String(dirty ?? '');
  if (!hooks.size) return src;
  const frag = parseFragment(src);
  const walk = (node) => {
    if (node.nodeType === 1) {
      for (const fn of hookList('beforeSanitizeAttributes')) fn(node, null, null);
      for (const fn of hookList('afterSanitizeAttributes')) fn(node, null, null);
    }
    for (const child of [...node.childNodes]) walk(child);
  };
  walk(frag);
  return frag.childNodes.map((n) => serialize(n)).join('');
};
purify.sanitize = purify;
purify.addHook = (name, fn) => {
  if (typeof fn !== 'function') return;
  if (!hooks.has(name)) hooks.set(name, []);
  hooks.get(name).push(fn);
};
purify.removeHook = (name, fn) => {
  const list = hooks.get(name);
  if (!list) return undefined;
  if (fn === undefined) return list.pop();
  const i = list.lastIndexOf(fn);
  return i < 0 ? undefined : list.splice(i, 1)[0];
};
purify.removeHooks = (name) => { if (hooks.has(name)) hooks.set(name, []); };
purify.removeAllHooks = () => hooks.clear();
purify.isSupported = false;
export default purify;
