// OptionSearch is the shared searchable picker for collections that can
// grow without bound (web/AGENTS.md → Data growth): a trigger button opens
// a Popover holding a search input and a WindowedList, so only the rows on
// screen are mounted. The caller owns the query text, the filtering, and
// the paging — the picker renders the rows it is given and reports opens,
// picks, retries, and end-of-list reaches. `none` is the pinned first row
// (value ''), always shown and never filtered; the rows are
// [{ value, text }] and the list root carries role listbox.
// The panel uses the top layer so a picker inside a dialog or another
// scrolling ancestor does not widen that ancestor's horizontal scroll.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { Icon } from './icons.js';
import { cx, Popover, usePopoverTrigger, TextInput } from './ui.js';
import { WindowedList } from './windowed-list.js';

const EMPTY = [];

export function OptionSearch({
  label, value, text, none, items = EMPTY, query, onQuery,
  status = 'idle', hasMore = false, onMore, onRetry, onOpen, onPick, onClose,
  placeholder, emptyText, errorText = 'Could not load.', disabled,
}) {
  const [open, setOpen] = useState(false);
  const press = usePopoverTrigger(open, setOpen);
  const [active, setActive] = useState(0);
  const inputRef = useRef(null);
  const triggerRef = useRef(null);
  const wasOpen = useRef(false);
  const list = items || EMPTY;
  const off = none ? 1 : 0;
  const rowCount = off + list.length;
  const rowAt = (i) => (none && i === 0 ? none : list[i - off]);

  const pick = (v) => {
    onPick?.(v);
    setOpen(false);
    triggerRef.current?.focus?.();
  };

  // Each open resets the active row to the pinned none row, focuses the
  // search input, and tells the caller once — the caller decides whether
  // a first page is needed. The closing edge reports once per open→closed
  // transition, never on the initial closed mount.
  useEffect(() => {
    if (open) {
      wasOpen.current = true;
      setActive(0);
      inputRef.current?.focus?.();
      onOpen?.();
    } else if (wasOpen.current) {
      wasOpen.current = false;
      onClose?.();
    }
  }, [open]);

  // A shrunk result set can leave the active index past the end; Enter
  // then finds no row, so clamp it back inside.
  useEffect(() => {
    setActive((i) => Math.min(i, Math.max(0, rowCount - 1)));
  }, [rowCount]);

  // Flow-mode Popover closes on Escape at the document but does not return
  // focus; this listener runs beside it (same node, same phase — its
  // stopPropagation does not reach us) and does both. preventDefault also
  // keeps a modal <dialog> ancestor from treating the same Escape as its
  // own cancel.
  useEffect(() => {
    if (!open) return;
    const onKey = (e) => {
      if (e.key !== 'Escape') return;
      e.preventDefault();
      setOpen(false);
      triggerRef.current?.focus?.();
    };
    document.addEventListener('keydown', onKey, true);
    return () => document.removeEventListener('keydown', onKey, true);
  }, [open]);

  // Arrows walk the pinned none row plus the items. WindowedList handles
  // the same keys itself when its scroller has focus and marks them
  // defaultPrevented, so this handler only serves the search input and
  // anything else in the panel.
  const onKey = (e) => {
    if (e.defaultPrevented) return;
    if (e.key === 'ArrowDown') { e.preventDefault(); setActive((i) => Math.min(i + 1, rowCount - 1)); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); setActive((i) => Math.max(i - 1, 0)); }
    else if (e.key === 'Enter') { e.preventDefault(); const r = rowAt(active); if (r) pick(r.value); }
  };

  return html`<div class="relative">
    <button ref=${triggerRef} type="button" disabled=${disabled}
      onPointerDownCapture=${press.onPointerDownCapture} onClick=${press.onClick}
      aria-haspopup="listbox" aria-expanded=${open} aria-label=${label}
      class="flex w-full items-center justify-between gap-2 h-8 rounded-lg border border-line bg-raised px-2.5 text-sm text-fg outline-none hover:border-accent focus:border-accent disabled:opacity-50">
      <span class="truncate">${text}</span>
      <${Icon} name="chevronDown" size=${12} class="opacity-60 shrink-0" />
    </button>
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="bottom-start" label=${label} scroll="list" class="w-72">
      ${open && html`<div class="flex flex-col" onKeyDown=${onKey}>
        <div class="p-2 border-b border-line">
          <${TextInput} inputRef=${inputRef} value=${query} onInput=${(e) => onQuery?.(e.target.value)}
            placeholder=${placeholder} aria-label=${label} />
        </div>
        ${status === 'loading' && html`<p class="px-2.5 py-1.5 text-sm text-faint">Searching…</p>`}
        ${status === 'error' && html`<div class="px-2.5 py-1.5 flex items-center gap-2">
          <span class="text-sm text-muted">${errorText}</span>
          <button type="button" class="text-sm text-accent hover:underline" onClick=${() => onRetry?.()}>Retry</button>
        </div>`}
        ${none && html`<div role="option" aria-selected=${value === none.value} data-active=${active === 0 ? 'true' : undefined}
          onClick=${() => pick(none.value)}
          class=${cx('mx-1 px-2.5 py-1.5 rounded-lg text-sm cursor-pointer', value === none.value ? 'text-fg' : 'text-muted', active === 0 && 'bg-hover')}>${none.text}</div>`}
        ${status === 'ready' && !list.length
          ? html`<p class="px-2.5 py-3 text-sm text-faint">${emptyText}</p>`
          : html`<${WindowedList} items=${list} keyOf=${(row) => row.value} height="320px" estimateRowHeight=${36}
            ariaLabel=${label} role="listbox"
            onEndReached=${() => { if (hasMore) onMore?.(); }}
            onActivate=${(row) => pick(row.value)}
            renderRow=${(row, i) => html`<div role="option" aria-selected=${row.value === value} data-active=${active === i + off ? 'true' : undefined}
              class=${cx('px-2.5 py-1.5 rounded-lg text-sm', active === i + off && 'bg-hover')}>${row.text}</div>`} />`}
      </div>`}
    </${Popover}>
  </div>`;
}
