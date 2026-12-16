// MdEditor is the markdown editor for long-form board text: a toolbar over a
// textarea, a Write/Preview switch, and file intake (button, paste, drop).
// The stored text is plain markdown; every toolbar edit is a transform from
// lib/mdedit.js applied to the selection, so the owner never types the
// symbols by hand but can still read and edit the source.
import { html, useEffect, useLayoutEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { ACTIONS, continueList } from '../lib/mdedit.js';
import { renderInto, disposeTree, handleCopyClick } from '../lib/markdown.js';
import { currentRoomId } from '../lib/store.js';
import { readDrag, dragKind } from '../lib/dnd.js';
import { referenceLabel } from '../lib/references.js';
import { openFileLink, openDiagramLink, openDiagramKey } from './preview.js';
import { Icon } from './icons.js';
import { cx } from './ui.js';

const MOD = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || '') ? '⌘' : 'Ctrl+';

// A dragged skill, MCP server, memory, or automation lands as its plain
// "kind:name"/"/name" label at the caret — long-form text has no chip to
// carry a selection, and the other kinds keep their drop behaviour.
const DROP_KINDS = ['skill', 'mcp', 'memory', 'automation'];

// The textarea's own undo stack does not see a value set from script, so the
// edit goes through execCommand where the browser has it — one undo step
// per toolbar action — and falls back to setting the value.
function applyEdit(el, next, onInput) {
  el.focus();
  let done = false;
  if (typeof document !== 'undefined' && document.execCommand) {
    el.setSelectionRange(0, el.value.length);
    try { done = document.execCommand('insertText', false, next.text); } catch { done = false; }
  }
  if (!done || el.value !== next.text) el.value = next.text;
  el.setSelectionRange(next.start, next.end);
  onInput(next.text);
}

function Preview({ text }) {
  const ref = useRef();
  const conversationId = currentRoomId();
  useLayoutEffect(() => { if (ref.current) renderInto(ref.current, text || '', { conversationId }); }, [text, conversationId]);
  useEffect(() => () => ref.current && disposeTree(ref.current), []);
  return html`<div ref=${ref} class="md text-[13px]" onClick=${(e) => { if (!openFileLink(e) && !openDiagramLink(e)) handleCopyClick(e); }} onKeyDown=${openDiagramKey}></div>`;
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

  // A reference drop writes its label as plain text at the caret — one undo
  // step through execCommand where the browser has it, like the toolbar.
  const dropReferenceText = (c) => {
    const el = area.current;
    if (!el || disabled) return;
    const label = referenceLabel(c, '/');
    const before = el.value;
    const start = el.selectionStart ?? el.value.length;
    const end = el.selectionEnd ?? start;
    el.focus();
    let done = false;
    if (typeof document !== 'undefined' && document.execCommand) {
      el.setSelectionRange(start, end);
      try { done = document.execCommand('insertText', false, label); } catch { done = false; }
      done = done && el.value !== before;
    }
    if (!done) {
      el.value = el.value.slice(0, start) + label + el.value.slice(end);
      el.setSelectionRange(start + label.length, start + label.length);
    }
    onInput(el.value);
  };

  const tab = (id, text) => html`<button type="button" role="tab" aria-selected=${mode === id}
    class=${cx('h-6 px-2 rounded-md text-[12px]', mode === id ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')}
    onClick=${() => setMode(id)}>${text}</button>`;

  return html`<div class=${cx('rounded-lg border border-line bg-raised focus-within:border-accent flex flex-col', disabled && 'opacity-70')}
    onDragOver=${(e) => { if (onFiles || DROP_KINDS.includes(dragKind(e.dataTransfer))) e.preventDefault(); }}
    onDrop=${(e) => {
      if (onFiles && e.dataTransfer?.files?.length) { e.preventDefault(); onFiles(e.dataTransfer.files); return; }
      const c = readDrag(e.dataTransfer);
      if (c && DROP_KINDS.includes(c.kind)) { e.preventDefault(); dropReferenceText(c); }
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
          class="w-full min-h-28 bg-transparent px-2.5 py-2 text-[13px] leading-5 outline-none resize-y font-[inherit]"
          onInput=${(e) => onInput(e.target.value)} onKeyDown=${onKeyDown}
          onPaste=${(e) => { if (onFiles && e.clipboardData?.files?.length) { e.preventDefault(); onFiles(e.clipboardData.files); } }} />`
      : html`<div class="min-h-28 px-2.5 py-2">
          ${(value || '').trim() ? html`<${Preview} text=${value} />` : html`<p class="text-[13px] text-faint">Nothing to preview.</p>`}
        </div>`}
    ${footer && html`<div class="border-t border-line/70 px-2 py-1.5">${footer}</div>`}
  </div>`;
}
