// Find in page: a row under the browser's toolbar. The server searches the
// page and marks the matches in it, so the live view and NusaShell Desktop's
// own tab show the same marks.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { toast } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { IconButton } from './ui.js';

const TYPING_MS = 150;
// The server stops counting here.
const MAX_MATCHES = 1000;

// FindBar searches as the owner types; Enter and Shift+Enter step through the
// matches. focus is a number that changes each time the owner asks for the
// field again.
export function FindBar({ id, page, focus, onClose }) {
  const [query, setQuery] = useState('');
  const [found, setFound] = useState(null);
  const input = useRef(null);
  const seq = useRef(0);
  const text = useRef('');
  const find = async (step) => {
    const mine = ++seq.current;
    const q = text.current;
    try {
      const res = await api.browserFind(id, q, step);
      if (mine === seq.current) setFound(q.trim() ? res : null);
    } catch (e) {
      if (mine !== seq.current) return;
      setFound(null);
      toast(errorText(e), 'error');
    }
  };
  useEffect(() => { input.current?.focus({ preventScroll: true }); input.current?.select?.(); }, [focus]);
  useEffect(() => {
    if (text.current === query) return undefined;
    text.current = query;
    const t = setTimeout(() => find(0), TYPING_MS);
    return () => clearTimeout(t);
  }, [query]);
  // A new page has no marks yet.
  const shown = useRef(page.url);
  useEffect(() => {
    if (page.loading || shown.current === page.url) return;
    shown.current = page.url;
    if (text.current.trim()) find(0);
  }, [page.url, page.loading]);
  // Closing takes the marks off the page.
  useEffect(() => () => {
    seq.current++;
    if (text.current.trim()) api.browserFind(id, '', 0).catch(() => {});
  }, [id]);
  const none = !found?.matches;
  return html`<form noValidate role="search" aria-label="Find in page"
    onSubmit=${(e) => { e.preventDefault(); if (query.trim()) find(1); }}
    onKeyDown=${(e) => {
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); onClose(); }
      else if (e.key === 'Enter' && e.shiftKey) { e.preventDefault(); if (query.trim()) find(-1); }
    }}
    class="flex items-center gap-1 pl-3 pr-2 h-10 border-b border-line text-[12px] shrink-0">
    <input ref=${input} type="text" value=${query} maxLength=${200} aria-label="Find in page" placeholder="Find in page"
      autocomplete="off" autocapitalize="off" spellcheck="false" onInput=${(e) => setQuery(e.target.value)}
      class="flex-1 min-w-0 h-7 rounded-md bg-raised border border-line px-2 outline-none focus:border-accent" />
    <span role="status" class="px-1 shrink-0 text-muted tabular-nums">
      ${found && (none ? 'No matches' : `${found.active} of ${found.matches >= MAX_MATCHES ? MAX_MATCHES + '+' : found.matches}`)}</span>
    <${IconButton} icon="chevronUp" size=${15} label="Previous match" disabled=${none} onClick=${() => find(-1)} />
    <${IconButton} icon="chevronDown" size=${15} label="Next match" disabled=${none} onClick=${() => find(1)} />
    <${IconButton} icon="x" size=${15} label="Close find" onClick=${onClose} />
  </form>`;
}
