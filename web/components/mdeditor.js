// MdEditor is the markdown editor for long-form board text: a toolbar over a
// textarea, a Write/Preview switch, and file intake (button, paste, drop).
// The stored text is plain markdown; every toolbar edit is a transform from
// lib/mdedit.js applied to the selection, so the owner never types the
// symbols by hand but can still read and edit the source.
import { html, useEffect, useLayoutEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { ACTIONS, continueList } from '../lib/mdedit.js';
import { renderInto, disposeTree, handleCopyClick } from '../lib/markdown.js';
import { currentRoomId } from '../lib/store.js';
import { readDrag, dragKind, DRAG_KINDS } from '../lib/dnd.js';
import { referenceText } from '../lib/references.js';
import { openFileLink, openDiagramLink, openDiagramKey } from './preview.js';
import { Icon } from './icons.js';
import { cx } from './ui.js';

const MOD = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || '') ? '⌘' : 'Ctrl+';

// dropReferenceText writes a dropped selection into long-form text at the
// caret — a ticket's description or comment carries no selections, so each
// item is spelled out by referenceText and a thread reading it cold still
// knows what it names. Every entry of `also` follows with one space between,
// and a space joins the text to a neighbouring character that is not
// whitespace. One undo step through execCommand where the browser has it,
// like the toolbar; nothing to write leaves the field alone.
export function dropReferenceText(el, candidate, onInput) {
  if (!el) return;
  const labels = [candidate, ...(candidate?.also || [])].map(referenceText).filter(Boolean);
  if (!labels.length) return;
  const before = el.value ?? '';
  const start = el.selectionStart ?? before.length;
  const end = el.selectionEnd ?? start;
  const lead = start > 0 && !/\s/.test(before[start - 1]) ? ' ' : '';
  const tail = end < before.length && !/^\s/.test(before.slice(end)) ? ' ' : '';
  const text = lead + labels.join(' ') + tail;
  el.focus();
  let done = false;
  if (typeof document !== 'undefined' && document.execCommand) {
    el.setSelectionRange(start, end);
    try { done = document.execCommand('insertText', false, text); } catch { done = false; }
    done = done && el.value !== before;
  }
  if (!done) {
    el.value = before.slice(0, start) + text + before.slice(end);
    el.setSelectionRange(start + text.length, start + text.length);
  }
  onInput(el.value);
}

// caretLineBox measures the caret's visual line through a mirror div with
// the textarea's box and typography: the line's top and height in
// scroll-content coordinates (content y=0 is the top of the padding box).
function caretLineBox(el, caret) {
  if (typeof document === 'undefined' || typeof getComputedStyle !== 'function' || !el.clientHeight) return null;
  const cs = getComputedStyle(el);
  const mirror = document.createElement('div');
  const s = mirror.style;
  s.position = 'absolute';
  s.top = '0';
  s.left = '0';
  s.visibility = 'hidden';
  s.pointerEvents = 'none';
  s.overflow = 'hidden';
  s.whiteSpace = 'pre-wrap';
  s.fontFamily = cs.fontFamily;
  s.fontSize = cs.fontSize;
  s.fontWeight = cs.fontWeight;
  s.fontStyle = cs.fontStyle;
  s.lineHeight = cs.lineHeight;
  s.letterSpacing = cs.letterSpacing;
  s.tabSize = cs.tabSize;
  s.overflowWrap = cs.overflowWrap;
  s.wordBreak = cs.wordBreak;
  const padX = (parseFloat(cs.paddingLeft) || 0) + (parseFloat(cs.paddingRight) || 0);
  s.width = Math.max(0, el.clientWidth - padX) + 'px';
  mirror.textContent = el.value.slice(0, caret);
  const mark = document.createElement('span');
  mark.textContent = '\u200b';
  mirror.appendChild(mark);
  document.body.appendChild(mirror);
  const top = mark.offsetTop;
  const height = mark.offsetHeight || parseFloat(cs.lineHeight) || parseFloat(cs.fontSize) * 1.2 || 20;
  mirror.remove();
  const padTop = parseFloat(cs.paddingTop) || 0;
  const padBottom = parseFloat(cs.paddingBottom) || 0;
  return { top: padTop + top, bottom: padTop + top + height, padTop, padBottom };
}

// ensureCaretVisible scrolls the textarea only as far as the caret's line
// needs — never the jump to the top a whole-text replacement causes.
function ensureCaretVisible(el, caret) {
  const box = caretLineBox(el, caret);
  if (!box || !el.clientHeight) return;
  const max = Math.max(0, el.scrollHeight - el.clientHeight);
  let top = el.scrollTop;
  if (box.top < top) top = Math.max(0, box.top - box.padTop);
  else if (box.bottom > top + el.clientHeight) top = Math.min(max, box.bottom + box.padBottom - el.clientHeight);
  if (top !== el.scrollTop) el.scrollTop = top;
}

// The textarea's own undo stack does not see a value set from script, so the
// edit goes through execCommand where the browser has it — one undo step
// per toolbar action — and falls back to setting the value. Only the span
// that differs is replaced: selecting the whole text makes the browser
// scroll a long document to its top.
export function applyEdit(el, next, onInput) {
  el.focus();
  const cur = el.value;
  let pre = 0;
  const preMax = Math.min(cur.length, next.text.length);
  while (pre < preMax && cur[pre] === next.text[pre]) pre++;
  let suf = 0;
  const sufMax = Math.min(cur.length - pre, next.text.length - pre);
  while (suf < sufMax && cur[cur.length - 1 - suf] === next.text[next.text.length - 1 - suf]) suf++;
  const from = pre;
  const to = cur.length - suf;
  const mid = next.text.slice(pre, next.text.length - suf);
  let done = false;
  if (typeof document !== 'undefined' && document.execCommand) {
    el.setSelectionRange(from, to);
    try {
      if (mid) done = document.execCommand('insertText', false, mid);
      else if (from !== to) done = document.execCommand('delete');
      else done = true;
    } catch { done = false; }
  }
  if (!done || el.value !== next.text) {
    const scroll = el.scrollTop;
    el.value = next.text;
    el.scrollTop = scroll;
  }
  el.setSelectionRange(next.start, next.end);
  ensureCaretVisible(el, next.end);
  onInput(next.text);
}

function Preview({ text }) {
  const ref = useRef();
  const conversationId = currentRoomId();
  useLayoutEffect(() => { if (ref.current) renderInto(ref.current, text || '', { conversationId }); }, [text, conversationId]);
  useEffect(() => () => ref.current && disposeTree(ref.current), []);
  return html`<div ref=${ref} class="md text-sm" onClick=${(e) => { if (!openFileLink(e) && !openDiagramLink(e)) handleCopyClick(e); }} onKeyDown=${openDiagramKey}></div>`;
}

export function MdEditor({ value, onInput, onSubmit, onCancel, onFiles, placeholder = 'Markdown works.', label = 'Description', rows = 8, autofocus = false, disabled = false, footer }) {
  const [mode, setMode] = useState('write');
  const area = useRef();
  const picker = useRef();

  useEffect(() => { if (autofocus && mode === 'write') area.current?.focus(); }, [autofocus, mode]);

  const run = (action) => {
    const el = area.current;
    if (!el || disabled) return;
    applyEdit(el, action.run(el.value, el.selectionStart, el.selectionEnd), onInput);
  };

  const onKeyDown = (e) => {
    e.stopPropagation();
    const mod = e.ctrlKey || e.metaKey;
    if (mod && e.key === 'Enter') { e.preventDefault(); onSubmit?.(); return; }
    if (e.key === 'Escape' && onCancel) { e.preventDefault(); onCancel(); return; }
    if (mod && !e.shiftKey && !e.altKey) {
      const action = ACTIONS.find((a) => a.key === e.key.toLowerCase());
      if (action) { e.preventDefault(); run(action); return; }
    }
    if (e.key === 'Enter' && !mod && !e.shiftKey && !e.isComposing) {
      const el = e.currentTarget;
      const next = continueList(el.value, el.selectionStart, el.selectionEnd);
      if (next) { e.preventDefault(); applyEdit(el, next, onInput); }
    }
  };

  const tab = (id, text) => html`<button type="button" role="tab" aria-selected=${mode === id}
    class=${cx('h-6 px-2 rounded-md text-xs', mode === id ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')}
    onClick=${() => setMode(id)}>${text}</button>`;

  return html`<div class=${cx('rounded-lg border border-line bg-raised focus-within:border-accent flex flex-col', disabled && 'opacity-70')}
    onDragOver=${(e) => { if (onFiles || DRAG_KINDS.includes(dragKind(e.dataTransfer))) e.preventDefault(); }}
    onDrop=${(e) => {
      if (onFiles && e.dataTransfer?.files?.length) { e.preventDefault(); onFiles(e.dataTransfer.files); return; }
      const c = readDrag(e.dataTransfer);
      if (c && DRAG_KINDS.includes(c.kind)) {
        e.preventDefault();
        if (!disabled) dropReferenceText(area.current, c, onInput);
      }
    }}>
    <div class="flex items-center gap-0.5 px-1 py-1 border-b border-line/70 flex-wrap" role="toolbar" aria-label=${label + ' formatting'}>
      <div class="flex gap-0.5 p-0.5 rounded-md bg-hover/60 mr-1" role="tablist" aria-label="Editor mode">
        ${tab('write', 'Write')}${tab('preview', 'Preview')}
      </div>
      ${ACTIONS.map((a) => html`<button key=${a.id} type="button" aria-label=${a.label} title=${a.key ? `${a.label} (${MOD}${a.key.toUpperCase()})` : a.label}
        class="size-7 grid place-items-center rounded-md text-muted hover:text-fg hover:bg-hover disabled:opacity-40"
        disabled=${disabled || mode !== 'write'} onMouseDown=${(e) => e.preventDefault()} onClick=${() => run(a)}>
        <${Icon} name=${a.icon} size=${14} /></button>`)}
      ${onFiles && html`<span class="w-px h-4 bg-line mx-0.5"></span>
        <button type="button" aria-label="Attach files" title="Attach files"
          class="size-7 grid place-items-center rounded-md text-muted hover:text-fg hover:bg-hover disabled:opacity-40"
          disabled=${disabled} onClick=${() => picker.current?.click()}><${Icon} name="paperclip" size=${14} /></button>
        <input ref=${picker} type="file" multiple class="hidden" aria-hidden="true" tabindex="-1"
          onChange=${(e) => { if (e.target.files?.length) onFiles(e.target.files); e.target.value = ''; }} />`}
    </div>
    ${mode === 'write'
      ? html`<textarea ref=${area} rows=${rows} value=${value} disabled=${disabled} aria-label=${label} placeholder=${placeholder}
          class="w-full min-h-28 bg-transparent px-2.5 py-2 text-sm leading-5 outline-none resize-y font-[inherit]"
          onInput=${(e) => onInput(e.target.value)} onKeyDown=${onKeyDown}
          onPaste=${(e) => { if (onFiles && e.clipboardData?.files?.length) { e.preventDefault(); onFiles(e.clipboardData.files); } }} />`
      : html`<div class="min-h-28 px-2.5 py-2">
          ${(value || '').trim() ? html`<${Preview} text=${value} />` : html`<p class="text-sm text-faint">Nothing to preview.</p>`}
        </div>`}
    ${footer && html`<div class="border-t border-line/70 px-2 py-1.5">${footer}</div>`}
  </div>`;
}
