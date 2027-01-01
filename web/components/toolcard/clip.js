// Clip shows long text with a fade toward the hidden part; a chevron expands
// it. Tail mode follows appended text while the reader stays at the bottom.
// markdown renders via lib/markdown.js; prose is non-mono (member lines).
import { html, useEffect, useLayoutEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import hljs from '/vendor/highlight/highlight.min.mjs';
import { useFollow } from '../../lib/follow.js';
import { renderInto, disposeTree, handleCopyClick } from '../../lib/markdown.js';
import { currentRoomId } from '../../lib/store.js';
import { openFileLink, openDiagramLink, openDiagramKey } from '../preview.js';
import { Icon } from '../icons.js';
import { cx } from '../ui.js';

export const CLIP_LINES = 12;
// ~12×80 columns: one wrapped MCP/JSON block without newlines still clips.
export const CLIP_CHARS = 960;
// Collapsed height matches ~CLIP_LINES of 12.5px / 1.6 leading.
const CLIP_COLLAPSED = 'max-h-[15rem] overflow-hidden';
const CLIP_EXPANDED = 'max-h-[60vh] overflow-y-auto';

// Every card surface shares the one expand-state map, so a clip keeps its
// state wherever it is rendered.
const opened = new Map();
export function useOpen(id) {
  const [open, set] = useState(opened.get(id) ?? false);
  return [open, (v) => { opened.set(id, v); set(v); }];
}

// clipLong is the one rule every surface uses: newlines or characters.
export function clipLong(text) {
  const s = String(text ?? '');
  return s.split('\n').length > CLIP_LINES || s.length > CLIP_CHARS;
}

function clipLabel(text, full) {
  if (full) return 'Collapse';
  const s = String(text ?? '');
  const lines = s.split('\n').length;
  if (lines > CLIP_LINES) return `Show all ${lines} lines`;
  return `Show all ${s.length} characters`;
}

// When many lines are long, keep the old head/tail slice so a huge dump
// does not put every line in the DOM while folded. A few long lines (the
// MCP/JSON case) keep their full source — CSS max-height does the fold.
function clipShown(text, mode, full, long) {
  if (!long || full) return text;
  const lines = text.split('\n');
  if (lines.length > CLIP_LINES) {
    return mode === 'head' ? lines.slice(0, CLIP_LINES).join('\n') : lines.slice(-CLIP_LINES).join('\n');
  }
  return text;
}

function CopyIcon({ text }) {
  const [done, setDone] = useState(false);
  return html`<button type="button" title="Copy" aria-label="Copy"
    onClick=${(e) => { e.stopPropagation(); navigator.clipboard?.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1200); }); }}
    class="absolute top-1.5 right-1.5 z-10 size-7 inline-flex items-center justify-center rounded-md border border-line bg-raised text-faint hover:text-fg opacity-0 group-hover/clip:opacity-100 focus:opacity-100 transition-opacity">
    <${Icon} name=${done ? 'check' : 'copy'} size=${13} />
  </button>`;
}

// Same sanitized Markdown path the chat uses (lib/markdown.js) — no second parser.
function MdBody({ text }) {
  const ref = useRef();
  const conversationId = currentRoomId();
  useLayoutEffect(() => { renderInto(ref.current, text, { conversationId }); }, [text, conversationId]);
  useEffect(() => () => { if (ref.current) disposeTree(ref.current); }, []);
  return html`<div ref=${ref} class="md text-sm" onClick=${(e) => { if (!openFileLink(e) && !openDiagramLink(e)) handleCopyClick(e); }} onKeyDown=${openDiagramKey}></div>`;
}

export function Clip({ id, text, mode, lang, live, markdown, prose, copyText }) {
  const [full, setFull] = useOpen(id + ':full');
  const box = useRef();
  const long = clipLong(text);
  // Markdown keeps the full source (tables/fences must not be sliced mid-block).
  const shown = markdown ? text : clipShown(text, mode, full, long);
  const label = clipLabel(text, full);

  let content = shown;
  if (!markdown && !prose && lang && hljs.getLanguage(lang)) {
    try { content = html`<code dangerouslySetInnerHTML=${{ __html: hljs.highlight(shown, { language: lang, ignoreIllegals: true }).value }}></code>`; } catch { /* plain */ }
  }
  useFollow(box, { threshold: 24, enabled: mode === 'tail' });

  const boxClass = cx(
    markdown || prose
      ? 'm-0 text-sm leading-[1.6] break-words'
      : 'm-0 font-mono text-xs leading-[1.6] whitespace-pre-wrap break-words',
    prose && 'text-muted whitespace-pre-wrap',
    long && !full && CLIP_COLLAPSED,
    long && full && CLIP_EXPANDED,
  );

  return html`<div class="group/clip relative">
    <${CopyIcon} text=${copyText ?? text} />
    ${markdown
      ? html`<div ref=${box} class=${boxClass}><${MdBody} text=${shown} /></div>`
      : html`<pre ref=${box} class=${boxClass}>${content}</pre>`}
    ${long && !full && html`<div aria-hidden="true" class=${cx('pointer-events-none absolute inset-x-0 h-20 from-raised to-transparent',
      mode === 'head' ? 'bottom-0 bg-linear-to-t' : 'top-0 bg-linear-to-b')}></div>`}
    ${long && html`<div class=${cx('flex justify-center', full ? 'pt-2' : mode === 'head' ? 'absolute inset-x-0 -bottom-1' : 'absolute inset-x-0 -top-1')}>
      <button type="button" onClick=${() => setFull(!full)} aria-expanded=${full}
        title=${label} aria-label=${label}
        class="size-7 inline-flex items-center justify-center rounded-full border border-line bg-hover text-fg hover:brightness-125 shadow-pop">
        <${Icon} name=${(mode === 'head') !== full ? 'chevronDown' : 'chevronUp'} size=${14} />
      </button>
    </div>`}
    ${live && !full && mode === 'tail' && long && html`<span class="sr-only">Showing the latest output</span>`}
  </div>`;
}
