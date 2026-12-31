// Small shared primitives: popover, dialog, select, spinner, state blocks.
import { html, useEffect, useErrorBoundary, useLayoutEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import SlimSelect from '/vendor/slim-select/slimselect.es.js';
import { state, emit, useStore, dismissToast, answerNameConflict, setNameConflictAll } from '../lib/store.js';
import { chooseSide } from '../lib/placement.js';
import { topLayerHost } from '../lib/toplayer.js';
import { searchMatches } from '../lib/search.js';
import { externalURL } from '../lib/mdlinks.js';
import { Icon } from './icons.js';

export const cx = (...a) => a.filter(Boolean).join(' ');

// ExternalLink is an anchor that leaves the app: when the href is another
// origin's http(s) address it carries the destination tooltip and the
// external mark — the same reading lib/mdlinks.js gives Markdown links —
// and stays a plain anchor for anything internal. class, children, and
// target/rel pass through unchanged.
export function ExternalLink({ href, class: cls = '', children, ...rest }) {
  const url = externalURL(href);
  return html`<a href=${href} target="_blank" rel="noopener noreferrer" data-tip=${url || undefined}
    class=${cx(cls, url && 'ext-link')} ...${rest}>
    ${children}${url ? html`<span class="ext-mark" aria-hidden="true"><${Icon} name="external" size=${12} /></span>` : null}
  </a>`;
}

export function Spinner({ size = 14, class: cls = '' }) {
  return html`<svg class=${cx('animate-spin shrink-0', cls)} width=${size} height=${size} viewBox="0 0 24 24" fill="none" aria-hidden="true">
    <circle cx="12" cy="12" r="9" stroke="currentColor" stroke-opacity=".25" stroke-width="3" />
    <path d="M21 12a9 9 0 0 0-9-9" stroke="currentColor" stroke-width="3" stroke-linecap="round" />
  </svg>`;
}

export function IconButton({ icon, label, onClick, class: cls = '', disabled, size = 16, active, ...rest }) {
  return html`<button type="button" title=${label} aria-label=${label} onClick=${onClick} disabled=${disabled}
    class=${cx('inline-flex items-center justify-center rounded-md size-8 text-muted hover:bg-hover hover:text-fg disabled:opacity-40 disabled:hover:bg-transparent transition-colors', active && 'bg-hover text-fg', cls)} ...${rest}>
    <${Icon} name=${icon} size=${size} />
  </button>`;
}

export function Button({ children, onClick, kind = 'default', class: cls = '', disabled, busy, type = 'button', ...rest }) {
  const kinds = {
    default: 'bg-raised border border-line hover:bg-hover text-fg',
    primary: 'bg-primary text-primary-fg hover:brightness-110',
    danger: 'bg-bad/15 text-bad hover:bg-bad/25 border border-bad/30',
    ghost: 'text-muted hover:text-fg hover:bg-hover',
  };
  return html`<button type=${type} onClick=${onClick} disabled=${disabled || busy}
    class=${cx('inline-flex items-center justify-center gap-1.5 whitespace-nowrap shrink-0 rounded-lg px-3 h-8 text-sm font-medium disabled:opacity-50 transition', kinds[kind], cls)} ...${rest}>
    ${busy && html`<${Spinner} size=${13} />`}${children}
  </button>`;
}

// CopyButton copies a command or block of text to the clipboard and says so
// for a moment. One button for every "run this" pre: the browser setup, the
// terminal's setup commands, an automation's hook.
export function CopyButton({ text, label = 'Copy' }) {
  const [done, setDone] = useState(false);
  return html`<${Button} kind="ghost" onClick=${() => navigator.clipboard?.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1200); })}>
    <${Icon} name=${done ? 'check' : 'copy'} size=${13} /> ${done ? 'Copied' : label}</${Button}>`;
}

// CommandsBlock is one block of commands to paste — the browser setup's
// administrator steps, a terminal's setup state, an agent sign-in refusal.
// The pre takes the full width and the Copy button sits on its own row
// under it, so the commands never wrap mid-word into a narrow column beside
// the button; text wraps at spaces first and breaks a long word only when
// it cannot fit (overflow-wrap: anywhere, never break-all).
export function CommandsBlock({ commands, label = 'Copy commands', class: cls = '' }) {
  const lines = (commands || []).map((c) => String(c ?? '')).filter((c) => c.trim() !== '');
  if (!lines.length) return null;
  const text = lines.join('\n');
  return html`<div class=${cx('flex flex-col gap-1.5 min-w-0 rounded-md bg-raised p-2', cls)}>
    <pre class="min-w-0 whitespace-pre-wrap text-xs font-mono [overflow-wrap:anywhere]">${text}</pre>
    <div class="flex justify-end"><${CopyButton} text=${text} label=${label} /></div>
  </div>`;
}

// PageHeader opens a page: its name, one line on what it holds, and its one
// primary action, which sits under the text on a phone. title is the page's
// name in the settings sidebar, or the open item's name on an item's own page.
// lead is an optional mark before the title. It owns the space below it, so a
// page puts its gap-spaced sections in a sibling, not around the header.
export function PageHeader({ title, desc, action, lead, class: cls = '' }) {
  return html`<header class=${cx('flex flex-col sm:flex-row sm:items-start justify-between gap-3 sm:gap-6 mb-6', cls)}>
    <div class="flex items-center gap-3 min-w-0">
      ${lead && html`<div class="shrink-0">${lead}</div>`}
      <div class="min-w-0">
        <h1 class="text-xl font-semibold tracking-tight break-words">${title}</h1>
        ${desc && html`<div class="text-muted text-sm mt-1 max-w-2xl">${desc}</div>`}
      </div>
    </div>
    ${action && html`<div class="shrink-0 flex flex-wrap items-center gap-2">${action}</div>`}
  </header>`;
}

// Section is one titled part of a page.
export function Section({ title, desc, action, children, class: cls = '', ...rest }) {
  return html`<section class=${cls} ...${rest}>
    <div class="flex flex-col sm:flex-row sm:items-end justify-between gap-3 sm:gap-6 mb-3">
      <div class="min-w-0">
        <h2 class="text-lg font-semibold">${title}</h2>
        ${desc && html`<div class="text-muted text-sm mt-0.5 max-w-2xl">${desc}</div>`}
      </div>
      ${action && html`<div class="shrink-0 flex flex-wrap items-center gap-2">${action}</div>`}
    </div>
    ${children}
  </section>`;
}

// Card is a bordered block whose direct children are its rows.
export function Card({ children, class: cls = '', ...rest }) {
  return html`<div class=${cx('rounded-xl border border-line bg-panel divide-y divide-line', cls)} ...${rest}>${children}</div>`;
}

// Row is one setting in a Card: what it is on the left, its control on the
// right. On a phone the control goes under the text; inline keeps a small one,
// such as a switch, beside it. data-setting-row is what the settings search
// marks when it opens the row (lib/settings-target.js).
export function Row({ title, desc, inline = false, children }) {
  return html`<div data-setting-row class=${cx('flex px-4 py-3.5', inline ? 'items-center gap-4 sm:gap-6' : 'flex-col sm:flex-row sm:items-center gap-2 sm:gap-6')}>
    <div class="flex-1 min-w-0"><div class="text-sm font-medium">${title}</div>${desc && html`<div class="text-xs text-muted mt-0.5">${desc}</div>`}</div>
    <div class=${cx('flex items-center gap-2', inline ? 'shrink-0' : 'sm:shrink-0')}>${children}</div>
  </div>`;
}

// Field is a labelled control in a form. Without id the label wraps the
// control; with id it points at the control, for a field that also holds a
// button a label must not wrap.
export function Field({ label, hint, error, id, children, class: cls = '' }) {
  const Root = id ? 'div' : 'label';
  const Name = id ? 'label' : 'span';
  return html`<${Root} class=${cx('flex flex-col gap-1.5 min-w-0 text-sm', cls)}>
    <${Name} for=${id} class="text-muted">${label}</${Name}>
    ${children}
    ${hint && html`<span class="text-xs text-faint">${hint}</span>`}
    ${error && html`<span role="alert" class="text-xs text-bad">${error}</span>`}
  </${Root}>`;
}

// TextInput and TextArea are the app's one text box. Every other prop goes to
// the element. full=false drops the full width for a caller that sets its own;
// dense is the small box for a toolbar; resize=false fixes a TextArea's size.
// inputRef is the element's ref.
const inputBox = (invalid) => cx('min-w-0 rounded-lg bg-raised border px-2.5 outline-none focus:border-accent disabled:opacity-60', invalid ? 'border-bad' : 'border-line');

export function TextInput({ inputRef, invalid = false, full = true, dense = false, class: cls = '', ...rest }) {
  return html`<input ref=${inputRef} aria-invalid=${invalid ? 'true' : undefined}
    class=${cx(inputBox(invalid), dense ? 'h-7 text-xs' : 'h-8 text-sm', full && 'w-full', cls)} ...${rest} />`;
}

export function TextArea({ inputRef, invalid = false, resize = true, class: cls = '', ...rest }) {
  return html`<textarea ref=${inputRef} aria-invalid=${invalid ? 'true' : undefined}
    class=${cx(inputBox(invalid), 'w-full py-2 text-sm leading-relaxed', resize ? 'resize-y' : 'resize-none', cls)} ...${rest}></textarea>`;
}

// EmptyState says a list holds nothing, or that a search found nothing, and
// offers the one next step.
export function EmptyState({ icon, title, desc, action, class: cls = '' }) {
  return html`<div class=${cx('rounded-xl border border-dashed border-line px-5 py-8 text-center', cls)}>
    ${icon && html`<div class="mx-auto mb-3 size-10 rounded-xl bg-raised flex items-center justify-center text-accent"><${Icon} name=${icon} size=${20} /></div>`}
    ${title && html`<div class="font-medium">${title}</div>`}
    ${desc && html`<div class=${cx('text-muted text-sm max-w-md mx-auto', title && 'mt-1')}>${desc}</div>`}
    ${action && html`<div class="mt-4 flex flex-wrap items-center justify-center gap-2">${action}</div>`}
  </div>`;
}

// ShowMoreBar is the full-width toggle under a clamped block: a top border,
// a centred label, and a chevron that flips with the state.
export function ShowMoreBar({ expanded, onToggle }) {
  return html`<button type="button" aria-expanded=${expanded ? 'true' : 'false'} onClick=${onToggle}
    class="h-8 w-full border-t border-line flex items-center justify-center gap-1.5 text-xs text-muted hover:text-fg">
    ${expanded ? 'Show less' : 'Show more'} <${Icon} name=${expanded ? 'chevronUp' : 'chevronDown'} size=${14} />
  </button>`;
}

// Popover anchored to its wrapper; a bottom sheet on narrow screens.
// layer "top" (the composer's pickers, the sidebar's row menus) uses the
// Popover API above 640px so the panel escapes a scrolling ancestor's
// overflow — the composer, or the thread list, which would clip a flow
// panel at its edge. Below 640px, or where the API is
// missing, it is the same sheet and flow panel as every other menu.
// Beside its wrapper it opens on the side `placement` asks for unless its
// content does not fit there and the other side is clearly better
// (lib/placement.js), and it is capped at the room on the side it took, so a
// tall panel never runs off the screen. The side and the cap are measured
// after every render while open, because the content and the anchor move
// without the panel's props changing.
// scroll names the scroll owner. "panel" — the default, for short menus — is
// the panel itself: everything inside scrolls as one block. "list" is for a
// panel with a fixed header or footer around a long list: the panel is a
// column that does not scroll, and the caller's list area is the one scroll
// owner (flex-1 min-h-0 overflow-y-auto), so the header and footer never
// leave the frame.
const DESKTOP_QUERY = '(min-width: 640px)';

// The Popover API is the top layer. Where it is missing there is no polyfill:
// the panel stays in the flow, which is the layout every other menu uses.
const popoverApi = () => typeof HTMLElement !== 'undefined' && 'popover' in HTMLElement.prototype;

const useTop = (layer) => layer === 'top' && popoverApi() && matchMedia(DESKTOP_QUERY).matches;

// The trigger is the button nearest ahead of the panel in its wrapper — a
// sibling button, or the one inside a sibling that wraps it (a row's hover
// slot) — never a button inside the panel. Nearest, because a row wrapper
// can hold other buttons before it (a project row's expand toggle).
function triggerOf(panel) {
  for (let child = panel.previousElementSibling; child; child = child.previousElementSibling) {
    if (child.localName === 'button') return child;
    const inner = child.querySelector?.('button');
    if (inner) return inner;
  }
  return null;
}

function reveal(panel) {
  if (panel.matches?.(':popover-open')) return;
  const source = triggerOf(panel);
  try {
    if (source) panel.showPopover({ source });
    else panel.showPopover();
  } catch (err) {
    if (err?.name === 'InvalidStateError') return;
    try { panel.showPopover(); } catch { /* already open, or the options object was refused */ }
  }
}

// contentHeight is the panel's natural height, read and never written. Lifting
// the cap to read offsetHeight was a write: the browser clamps a scrolled panel
// to the taller box, so every render, and every scroll outside, reset the
// panel's scroll to its top. A scroll="panel" panel is its own scroller, so
// scrollHeight is its content. A scroll="list" panel is a column whose list
// shrinks to the cap: the list counts at its content height, and each other
// part at its box (the controls band is capped on purpose, so it counts there).
function contentHeight(el, scroll) {
  const frame = el.offsetHeight - el.clientHeight;
  if (scroll === 'panel') return el.scrollHeight + frame;
  let need = frame;
  for (const part of el.children) {
    need += part.getAttribute('data-scroll') === 'list'
      ? part.scrollHeight + (part.offsetHeight - part.clientHeight)
      : part.offsetHeight;
  }
  return need;
}

const viewWidth = () => (typeof innerWidth === 'number' ? innerWidth : 0);

// clampLeft keeps a panel of `width` inside the viewport with an 8px margin —
// the same horizontal rule for top-layer coordinates and flow-mode offsets.
export function clampLeft(preferred, width, viewW = viewWidth()) {
  return Math.max(8, Math.min(preferred, viewW - 8 - width));
}

// flowPanelLeft is the panel's `left` relative to its absolute wrapper for
// flow mode. Without the clamp, bottom-end on a narrow sidebar row yields a
// negative offset and the menu crosses the window's left edge.
export function flowPanelLeft(anchor, width, align, viewW = viewWidth()) {
  const preferred = align === 'end' ? anchor.right - width : anchor.left;
  return clampLeft(preferred, width, viewW) - anchor.left;
}

// A top-layer panel is positioned from the anchor with fixed coordinates.
// The top side pins the bottom edge, so growing content stays against the
// anchor instead of sliding away from it. Returns 'gone' when the anchor has
// left the viewport, which closes the panel.
function placeTop(panel, placement, scroll) {
  const anchor = panel.parentElement;
  // A stub element has no isConnected; only an explicit false means it left the document.
  if (!anchor || anchor.isConnected === false) return 'gone';
  const r = anchor.getBoundingClientRect();
  if (!(r.bottom > 0 && r.right > 0 && r.top < innerHeight && r.left < innerWidth)) return 'gone';
  const [prefer, align] = placement.split('-');
  const above = r.top - 16, below = innerHeight - r.bottom - 16;
  const need = contentHeight(panel, scroll);
  const side = chooseSide(prefer, above, below, need);
  const room = Math.floor(Math.max(160, Math.min(side === 'top' ? above : below, innerHeight * 0.75)));
  const width = panel.offsetWidth;
  const left = clampLeft(align === 'end' ? r.right - width : r.left, width);
  // The UA [popover] rule sets inset, margin, padding, and canvas color.
  // The utilities name the same overrides; these assignments apply them even
  // when a utility has not been generated yet.
  panel.style.inset = 'auto';
  panel.style.margin = '0';
  panel.style.padding = '0';
  panel.style.color = 'var(--fg)';
  panel.style.left = left + 'px';
  panel.style.right = 'auto';
  panel.style.maxHeight = room + 'px';
  panel.style.setProperty('--panel-room', room + 'px');
  if (side === 'top') {
    panel.style.top = 'auto';
    panel.style.bottom = (innerHeight - r.top + 8) + 'px';
  } else {
    panel.style.bottom = 'auto';
    panel.style.top = (r.bottom + 4) + 'px';
  }
  return side;
}

export function Popover({ open, onClose, children, class: cls = '', placement = 'top-start', label, scroll = 'panel', layer = 'flow' }) {
  if (scroll !== 'panel' && scroll !== 'list') throw new Error(`scroll must be "panel" or "list", got ${JSON.stringify(scroll)}`);
  const ref = useRef();
  const [fit, setFit] = useState(null); // { side, room, left } beside the wrapper, null on a bottom sheet
  const [prefer, align] = placement.split('-');
  const measure = () => {
    const anchor = ref.current?.parentElement;
    if (!anchor || matchMedia('(max-width: 639px)').matches) { setFit(null); return; }
    const r = anchor.getBoundingClientRect();
    const above = r.top - 16, below = innerHeight - r.bottom - 16;
    const el = ref.current;
    const width = el.offsetWidth;
    const need = contentHeight(el, scroll);
    const side = chooseSide(prefer, above, below, need);
    const room = Math.floor(Math.max(160, Math.min(side === 'top' ? above : below, innerHeight * 0.75)));
    // Horizontal clamp matches placeTop: a bottom-end menu on a narrow
    // sidebar row must not cross the window's left edge (B-139).
    const left = width > 0 ? Math.round(flowPanelLeft(r, width, align)) : null;
    // The same side, room, and left hand back the previous value, so a render
    // that changes nothing does not render again.
    setFit((f) => {
      const nextLeft = left == null ? f?.left : left;
      if (f && f.side === side && f.room === room && f.left === nextLeft) return f;
      return { side, room, left: nextLeft };
    });
  };
  // Divergence, not change, asks for the measure (the rule Select and
  // selectionbar follow): it runs after every render while open, and closing
  // forgets the old side and room. Top mode writes coordinates directly.
  useLayoutEffect(() => {
    if (!open) { setFit(null); return; }
    if (useTop(layer)) {
      const el = ref.current;
      if (!el) return;
      reveal(el);
      if (placeTop(el, placement, scroll) === 'gone') onClose();
      return;
    }
    measure();
  });
  useLayoutEffect(() => {
    if (!open) return;
    const onResize = () => {
      const el = ref.current;
      if (useTop(layer)) {
        if (el && placeTop(el, placement, scroll) === 'gone') onClose();
      } else measure();
    };
    addEventListener('resize', onResize);
    return () => removeEventListener('resize', onResize);
  }, [open, placement, layer, scroll]);
  // Crossing the sheet line while a top-layer panel is open closes it. The
  // two layouts are different markup, and an open panel does not morph.
  useEffect(() => {
    if (!open || layer !== 'top') return;
    const mq = matchMedia(DESKTOP_QUERY);
    if (typeof mq.addEventListener !== 'function') return;
    const onChange = () => onClose();
    mq.addEventListener('change', onChange);
    return () => mq.removeEventListener('change', onChange);
  }, [open, layer]);
  useEffect(() => {
    if (!open || !useTop(layer)) return;
    const el = ref.current;
    let frame = 0;
    const onScroll = (e) => {
      const panel = ref.current;
      if (panel && e.target instanceof Node && panel.contains(e.target)) return;
      if (frame) return;
      frame = requestAnimationFrame(() => {
        frame = 0;
        const panelNow = ref.current;
        if (!panelNow) return;
        if (placeTop(panelNow, placement, scroll) === 'gone') onClose();
      });
    };
    const onToggle = (e) => { if (e.newState === 'closed') onClose(); };
    // Escape is the browser's. Unmounting on that close can drop the focus
    // the browser was about to return to the trigger, so put it back.
    const onKey = (e) => {
      if (e.key !== 'Escape') return;
      const trigger = el ? triggerOf(el) : null;
      queueMicrotask(() => { if (trigger && document.activeElement !== trigger) trigger.focus(); });
    };
    el?.addEventListener('toggle', onToggle);
    document.addEventListener('keydown', onKey, true);
    document.addEventListener('scroll', onScroll, true);
    return () => {
      el?.removeEventListener('toggle', onToggle);
      document.removeEventListener('keydown', onKey, true);
      document.removeEventListener('scroll', onScroll, true);
      if (frame) cancelAnimationFrame(frame);
    };
  }, [open, layer, placement, scroll]);
  // A panel whose box settles after the first placeTop — a utility class
  // generated in-page, or rows that load in — would keep its stale left and
  // overflow the window; the observer re-places it on every resize.
  useEffect(() => {
    if (!open || !useTop(layer) || typeof ResizeObserver === 'undefined') return;
    const el = ref.current;
    if (!el) return;
    const ro = new ResizeObserver(() => {
      const panel = ref.current;
      if (panel && placeTop(panel, placement, scroll) === 'gone') onClose();
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, [open, layer, placement, scroll]);
  // Flow mode still closes itself. Top mode leaves light dismiss, Escape, and
  // a second popover to the browser, so this listener must not also run.
  useEffect(() => {
    if (!open || useTop(layer)) return;
    const down = (e) => { if (e.target.closest?.('.ss-content')) return; if (ref.current && !ref.current.contains(e.target) && !ref.current.parentElement.contains(e.target)) onClose(); };
    // Escape inside a text field belongs to the field (the folder picker's
    // path input restores its text); it must not also dismiss the popover.
    const key = (e) => { if (e.key === 'Escape' && !e.target.closest?.('input, textarea, [contenteditable="true"]')) { e.stopPropagation(); onClose(); } };
    document.addEventListener('pointerdown', down, true);
    document.addEventListener('keydown', key, true);
    return () => { document.removeEventListener('pointerdown', down, true); document.removeEventListener('keydown', key, true); };
  }, [open, layer]);
  if (!open) return null;
  if (useTop(layer)) {
    return html`<div ref=${ref} popover="auto" role="dialog" aria-label=${label}
      style=${{ inset: 'auto', margin: 0, padding: 0, color: 'var(--fg)' }}
      class=${cx('fixed inset-auto m-0 p-0 text-fg z-50 bg-raised border border-line rounded-xl shadow-pop text-sm',
        scroll === 'list' ? 'flex flex-col overflow-hidden' : 'overflow-auto', cls)}>
      ${children}
    </div>`;
  }
  const pos = cx(
    (fit?.side || prefer) === 'top' ? 'sm:bottom-full sm:mb-2' : 'sm:top-full sm:mt-1',
    // Until measure lands, fall back to the align utility; afterwards `left`
    // is the clamped offset and the utility would fight it.
    fit ? null : (align === 'end' ? 'sm:right-0' : 'sm:left-0'),
  );
  // --panel-room is the cap this panel was given, so a child can take a
  // fraction of it (the model picker's control band) without reading the
  // panel's own height, which stays auto until the cap binds.
  const room = fit ? fit.room + 'px' : '75dvh';
  const flowStyle = fit
    ? { maxHeight: room, ...(fit.left != null ? { left: fit.left + 'px', right: 'auto' } : {}) }
    : {};
  return html`
    <div class="fixed inset-0 z-40 bg-black/40 sm:hidden" aria-hidden="true" onClick=${onClose}></div>
    <div ref=${ref} role="dialog" aria-label=${label} data-overlay=${''} style=${{ '--panel-room': room, ...flowStyle }}
      class=${cx('z-50 bg-raised border border-line rounded-xl shadow-pop text-sm',
        scroll === 'list' ? 'flex flex-col overflow-hidden' : 'overflow-auto',
        'fixed inset-x-2 bottom-2 max-h-[75dvh] sm:absolute sm:inset-x-auto sm:bottom-auto', pos, cls)}>
      ${children}
    </div>`;
}

// usePopoverTrigger records whether the panel was open at pointerdown, then
// the click uses that record. A light dismiss closes the panel before the
// click, and reading the flag at click time would open it again. A keyboard
// click (detail 0) never went through pointerdown, so it uses the flag now.
export function usePopoverTrigger(open, setOpen) {
  const atPointer = useRef(null);
  return {
    onPointerDownCapture: () => { atPointer.current = open; },
    onClick: (e) => {
      const recorded = atPointer.current;
      atPointer.current = null;
      // A pointer click uses the open flag from pointerdown, so a light
      // dismiss that already closed the panel is not undone by the click.
      // A keyboard click, and a click that never saw pointerdown, toggles
      // the flag as it is now.
      setOpen(e.detail !== 0 && recorded !== null ? !recorded : !open);
    },
  };
}

// usePopoverOpen is a popover's open flag, owned by the anchor that shows it: a
// flag that outlives its anchor reopens the panel the next time the anchor
// shows. Every anchor that can hide while open takes it. Adopted, not
// deduplicated: the send options already reset their flag inline, while the
// workspace picker and the linked chats had no reset and gain one here.
export function usePopoverOpen(show) {
  const [open, setOpen] = useState(false);
  useEffect(() => { if (!show) setOpen(false); }, [show]);
  return [open && !!show, setOpen];
}

// firstField is the first text field a dialog's content offers. A Select keeps
// its own search box inside the dialog; that one is not a field of the form.
const firstField = (dialog) => [...dialog.querySelectorAll('input, textarea')].find((el) =>
  !el.disabled && !el.readOnly && el.type !== 'hidden' && el.type !== 'file' && !el.closest('.ss-content'));

// A dialog is dismissed by Escape and its close button; backdrop also closes
// it on a click outside the panel, for the dialogs that only show something
// (a preview), never the ones that hold a form. size "wide" is for content
// that needs two columns (a diff's before and after).
export function Dialog({ open, onClose, title, children, footer, backdrop = false, size = 'default', class: cls = '', contentClass = '', bodyClass = '' }) {
  const ref = useRef();
  useEffect(() => {
    const d = ref.current;
    if (!d) return;
    if (open && !d.open) {
      d.showModal();
      // showModal focuses the first control, which is Close. Unless the content
      // names its own autofocus target, start on the first field; a dialog with
      // no field, and a touch screen, where a field would open the keyboard
      // over the form, start on the dialog itself.
      if (!d.querySelector('[autofocus]')) {
        const field = matchMedia('(pointer: coarse)').matches ? null : firstField(d);
        (field || d).focus();
      }
    }
    if (!open && d.open) d.close();
  }, [open]);
  // The dialog element is its own backdrop: a click whose target is the
  // element, not anything inside, landed outside the panel.
  // box-content keeps the borders out of the maximum height, which the panel
  // inside uses too; otherwise the dialog itself would scroll by 2px. The
  // content area is positioned so sr-only text in it cannot stretch the dialog.
  const outside = (e) => { if (backdrop && e.target === ref.current) onClose(); };
  const width = size === 'wide' ? 'w-[min(1100px,calc(100vw-24px))]' : 'w-[min(640px,calc(100vw-24px))]';
  return html`<dialog ref=${ref} tabindex="-1" aria-label=${typeof title === 'string' ? title : null} onClose=${(e) => { if (!e.currentTarget.open) onClose(e); }} onCancel=${(e) => { e.preventDefault(); onClose(); }} onClick=${outside}
    class=${cx('bg-panel box-content text-fg outline-none border border-line rounded-2xl shadow-pop p-0 backdrop:bg-black/50 max-h-[min(85dvh,900px)] m-auto', width, cls)}>
    ${open && html`<div class=${cx('flex flex-col max-h-[min(85dvh,900px)]', contentClass)}>
      <header class="flex items-center justify-between gap-3 px-5 py-3.5 border-b border-line">
        <h2 class="text-lg font-semibold">${title}</h2>
        <${IconButton} icon="x" label="Close" onClick=${onClose} />
      </header>
      ${children && html`<div class=${cx('flex-1 min-h-0 overflow-y-auto px-5 py-4 relative', bodyClass)}>${children}</div>`}
      ${footer && html`<footer class="flex flex-wrap items-center justify-end gap-2 px-5 py-3 border-t border-line">${footer}</footer>`}
    </div>`}
  </dialog>`;
}

// inView says whether an element still shows inside the window and inside every
// box that clips it.
function inView(el) {
  const r = el.getBoundingClientRect();
  if (!(r.bottom > 0 && r.right > 0 && r.top < innerHeight && r.left < innerWidth)) return false;
  for (let n = el.parentElement; n && n !== document.body; n = n.parentElement) {
    if (getComputedStyle(n).overflowY === 'visible') continue;
    const b = n.getBoundingClientRect();
    if (r.bottom <= b.top || r.top >= b.bottom) return false;
  }
  return true;
}

// Select wraps slim-select; options: [{ value, text }]. onSearch reports
// the list's live filter text — "" again when the list closes, since the
// search does not survive it.
export function Select({ value, options, onChange, search = false, class: cls = '', label, disabled = false, dense = false, deferSelection = false, onSearch, describedBy }) {
  const el = useRef();
  const ss = useRef();
  const cb = useRef(onChange);
  cb.current = onChange;
  const searchCb = useRef(onSearch);
  searchCb.current = onSearch;
  // place keeps an open list on its select, which a scroll or a redraw can
  // move. A select that left view takes its list with it.
  const place = () => {
    const c = ss.current;
    if (!c?.settings.isOpen) return;
    if (inView(c.render.main.main)) c.render.moveContent();
    else c.close();
  };
  useEffect(() => {
    ss.current = new SlimSelect({
      select: el.current,
      // A modal dialog or a top-layer popover sits above the document, so the
      // list must live inside it; fixed positioning keeps viewport coordinates either way.
      settings: { showSearch: search, contentLocation: topLayerHost(el.current), contentPosition: 'fixed', openPosition: 'auto', modal: 'off' },
      events: {
        // deferSelection submits the pick without letting slim-select mark
        // it: the value shows only when the server reflects it back.
        beforeChange: deferSelection ? (sel) => { const v = sel[0]?.value; if (v && v !== el.current._value) { cb.current(v); ss.current.close(); } return false; } : undefined,
        afterChange: (sel) => { const v = sel[0]?.value; if (v !== undefined && v !== el.current._value) { el.current._value = v; cb.current(v); } },
        // slim-select reads its filter from events, not settings: every
        // query word must appear in the option text plus the extra
        // `search` data a model option carries (its raw id).
        searchFilter: (opt, query) => searchMatches(`${opt.text} ${opt.data?.search ?? ''}`, query),
        afterClose: () => searchCb.current?.(''),
      },
    });
    // Slim-select copies the label to the combobox it draws, not the description.
    if (describedBy) ss.current.render.main.main.setAttribute('aria-describedby', describedBy);
    // The query lives inside slim-select's own input; a caller that needs
    // it (the free-filter's hidden count) reads it through onSearch. The
    // native clear button fires `search`, typing fires `input`.
    const searchInput = ss.current.content?.search?.input;
    const fireSearch = searchInput && searchCb.current
      ? (e) => searchCb.current?.(e.target.value) : null;
    if (fireSearch) {
      searchInput.addEventListener('input', fireSearch);
      searchInput.addEventListener('search', fireSearch);
    }
    // The list has fixed coordinates, so it follows its select. Only a box that
    // holds the select can move it: a transcript following a reply elsewhere on
    // the page is not about this list.
    const onScroll = (e) => {
      if (e.target instanceof Element && !e.target.contains(el.current)) return;
      place();
    };
    document.addEventListener('scroll', onScroll, true);
    return () => {
      document.removeEventListener('scroll', onScroll, true);
      if (fireSearch) {
        searchInput.removeEventListener('input', fireSearch);
        searchInput.removeEventListener('search', fireSearch);
      }
      ss.current?.destroy();
    };
  }, []);
  useEffect(() => {
    if (!ss.current) return;
    if (disabled) ss.current.disable(); else ss.current.enable();
  }, [disabled]);
  // Slim-select marks a user's pick at once; a change the server refused
  // changes nothing upstream, so the display can diverge from `value`
  // without `value` ever moving. The resync runs after every render —
  // divergence, not change, is what asks for it.
  useEffect(() => {
    if (ss.current && el.current) selectResync(el.current, ss.current, value, options);
    place();
  });
  // Escape in an open list closes the list alone, not the ticket or dialog
  // around it.
  const onKey = (e) => {
    if (e.key !== 'Escape' || !ss.current?.settings.isOpen) return;
    e.preventDefault();
    e.stopPropagation();
    ss.current.close();
  };
  return html`<div class=${cx('min-w-40', dense && 'ss-dense', cls)} onKeyDownCapture=${onKey}><select ref=${el} aria-label=${label}></select></div>`;
}

// selectResync pushes the props into slim-select when its display differs
// from them: on mount, on a real change, and after a refused pick left its
// selection ahead of `value`. `el._value` holds what slim-select last showed
// (set here, or by the picker's afterChange) and `el._data` what was last
// pushed; both matching means nothing moved and the call is free. Returns
// whether it pushed.
export function selectResync(el, ss, value, options) {
  const data = JSON.stringify(options);
  if (el._value === value && el._data === data) return false;
  el._data = data;
  el._value = value;
  // An entry with options is a labelled group of them. A placeholder option
  // keeps its flag so slim-select can show it as the empty choice's text.
  const opt = (o) => ({ value: o.value, text: o.text, selected: o.value === value, ...(o.placeholder ? { placeholder: true } : {}), ...(o.search ? { data: { search: o.search } } : {}), ...(o.disabled ? { disabled: true } : {}), ...(o.html ? { html: o.html } : {}) });
  ss.setData(options.map((o) => (o.options ? { label: o.label, options: o.options.map(opt) } : opt(o))));
  return true;
}

// ConfirmHost shows the question askConfirm is asking; the app renders it
// once. No answer but a button, Escape, or a click outside is possible.
export function ConfirmHost() {
  const s = useStore();
  const q = s.confirm;
  if (!q) return null;
  const answer = (yes) => { state.confirm = null; emit(); q.resolve(yes); };
  return html`<${Dialog} open=${true} onClose=${() => answer(false)} backdrop=${true} title=${q.title} class="w-[min(440px,calc(100vw-24px))]"
    footer=${html`<${Button} kind="ghost" autofocus onClick=${() => answer(false)}>Cancel</${Button}>
      <${Button} kind=${q.danger ? 'danger' : 'primary'} onClick=${() => answer(true)}>${q.confirm}</${Button}>`}>
    ${q.body && html`<p class="text-muted">${q.body}</p>`}
  </${Dialog}>`;
}

// NameConflictHost shows the file name-conflict question askNameConflict
// is asking; the app renders it once and questions queue one behind the
// other. Three answers — Cancel, Keep both, Replace — plus the upload
// queue's "do the same for the rest" when more files wait.
export function NameConflictHost() {
  const s = useStore();
  const q = s.nameConflict;
  if (!q) return null;
  const answer = (choice) => answerNameConflict(choice);
  return html`<${Dialog} open=${true} onClose=${() => answer('cancel')} backdrop=${true} title=${q.title} size="sm" class="w-[min(440px,calc(100vw-24px))]"
    footer=${html`<div class="flex justify-end gap-2">
      <${Button} kind="ghost" autofocus onClick=${() => answer('cancel')}>Cancel</${Button}>
      <${Button} onClick=${() => answer('keep_both')}>Keep both</${Button}>
      ${q.canReplace && html`<${Button} kind="danger" onClick=${() => answer('replace')}>Replace</${Button}>`}
    </div>`}>
    <p class="text-sm text-muted">${q.body}</p>
    ${q.more && html`<div class="mt-3"><${Checkbox} checked=${!!q.all} onChange=${setNameConflictAll}>Do the same for the rest</${Checkbox}></div>`}
  </${Dialog}>`;
}

// Checkbox is a labelled yes-or-no in a line of text, drawn here rather than
// by the browser.
// Tabs is a page's tab bar. Each tab is a link to its own route, so Back and
// a shared link land on the same tab; a narrow screen scrolls the bar
// sideways instead of wrapping it.
export function Tabs({ label, tabs, current, class: cls = '' }) {
  // The bar scrolls sideways on a narrow screen; the current tab must not
  // open out of sight, so it is scrolled into the strip on mount and on
  // every tab switch. scrollIntoView is missing in the test DOM — the shim
  // has no layout — and nearest in both axes keeps the rest of the page put.
  const strip = useRef(null);
  useEffect(() => {
    const el = strip.current?.querySelector('[aria-selected="true"]');
    if (el?.scrollIntoView) el.scrollIntoView({ inline: 'nearest', block: 'nearest' });
  }, [current]);
  return html`<div ref=${strip} role="tablist" aria-label=${label} class=${cx('page-tabs flex gap-1 border-b border-line overflow-x-auto', cls)}>
    ${tabs.map((t) => html`<a key=${t.id} href=${t.href} role="tab" aria-selected=${t.id === current}
      class=${cx('inline-flex items-center gap-1.5 shrink-0 h-9 px-2.5 -mb-px border-b-2 text-sm whitespace-nowrap',
        t.id === current ? 'border-accent text-fg font-medium' : 'border-transparent text-muted hover:text-fg')}>
      ${t.icon && html`<${Icon} name=${t.icon} size=${14} />`}${t.label}</a>`)}
  </div>`;
}

// TabIntro opens a tab under its page's heading: what the tab holds, and its
// one action. The tab already names it, so it carries no title of its own.
export function TabIntro({ desc, action }) {
  return html`<div class="flex flex-col sm:flex-row sm:items-start justify-between gap-3 mb-4">
    <p class="text-muted text-sm min-w-0">${desc}</p>
    ${action && html`<div class="shrink-0">${action}</div>`}
  </div>`;
}

// Disclosure hides a block behind one quiet line — a closed group the owner
// opens when they need it, like an Advanced section. The chevron rotates
// open; the label stays a plain line of text, never a heading.
export function Disclosure({ label, defaultOpen = false, class: cls = '', children }) {
  const [open, setOpen] = useState(defaultOpen);
  return html`<div class=${cls}>
    <button type="button" aria-expanded=${open} onClick=${() => setOpen(!open)}
      class="text-sm text-muted hover:text-fg inline-flex items-center gap-1">
      <${Icon} name="chevronRight" size=${13} class=${cx('transition-transform', open && 'rotate-90')} />${label}</button>
    ${open && children}
  </div>`;
}

export function Checkbox({ checked, onChange, children, class: cls = '' }) {
  return html`<button type="button" role="checkbox" aria-checked=${checked} onClick=${() => onChange(!checked)}
    class=${cx('inline-flex items-center gap-1.5 text-left', cls)}>
    <span class=${cx('size-4 shrink-0 rounded border flex items-center justify-center transition-colors', checked ? 'bg-accent border-accent text-accent-fg' : 'bg-raised border-line')}>
      ${checked && html`<${Icon} name="check" size=${12} />`}
    </span>
    <span>${children}</span>
  </button>`;
}

export function Toggle({ checked, onChange, label, disabled }) {
  return html`<button type="button" role="switch" aria-checked=${checked} aria-label=${label} disabled=${disabled}
    onClick=${() => onChange(!checked)}
    class=${cx('relative inline-flex h-5 w-9 shrink-0 rounded-full transition-colors disabled:opacity-50', checked ? 'bg-accent' : 'bg-line')}>
    <span class=${cx('absolute top-0.5 size-4 rounded-full bg-white shadow transition-transform', checked ? 'translate-x-4.5' : 'translate-x-0.5')}></span>
  </button>`;
}

export function ErrorBlock({ title = 'Something went wrong', message, onRetry, class: cls = '' }) {
  return html`<div role="alert" class=${cx('rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-sm', cls)}>
    <div class="flex items-start gap-2.5">
      <${Icon} name="alert" class="text-bad mt-0.5" />
      <div class="flex-1 min-w-0">
        <div class="font-medium">${title}</div>
        ${message && html`<div class="text-muted mt-0.5 break-words">${message}</div>`}
      </div>
      ${onRetry && html`<${Button} onClick=${onRetry}>Retry</${Button}>`}
    </div>
  </div>`;
}

// PageBoundary keeps a page that throws while rendering from taking the app
// down with it: the navigation around it stays usable, and going to another
// route renders again. route is the store's route object, new per navigation.
export function PageBoundary({ route, children }) {
  const failedAt = useRef(null);
  const [error, reset] = useErrorBoundary((e) => {
    failedAt.current = route;
    console.error(e);
  });
  if (error && failedAt.current === route) {
    return html`<div class="h-full flex items-center justify-center px-4">
      <${ErrorBlock} class="max-w-md w-full" title="This page could not be shown" message=${error.message || String(error)} onRetry=${reset} />
    </div>`;
  }
  return children;
}

export function Toasts() {
  const s = useStore();
  // Toasts hang from under the header, not over the composer: a toast there
  // covered the very control whose request had failed.
  // A transient notice must never cover a control the owner can press. No position
  // guarantees that, because the layout differs on every page; the count does.
  // So at most one toast is on screen: store.js toast replaces the one showing,
  // and a second one stacked under the first covered a button on Settings at 390px.
  // An action toast (Undo) is the one a notice never replaces: store.js holds the
  // notice until the action is used or its time runs out.
  // The nav drawer and a toast both sit at the top left, and a toast under the open
  // drawer covers its links (Settings: all of it at 390px). So while the drawer is
  // open nothing is on screen: store.js holds the toast that was shown, with the time
  // it had left, and what arrives waits for the drawer to close.
  return html`<div class="fixed z-[60] top-14 right-4 left-4 sm:left-auto flex flex-col gap-2 items-end pointer-events-none" aria-live="polite">
    ${s.toasts.map((t) => html`<div key=${t.id} role=${t.kind === 'error' ? 'alert' : 'status'}
      class=${cx('pointer-events-auto max-w-sm w-full sm:w-auto flex items-start gap-2 rounded-xl border px-3.5 py-2.5 text-sm shadow-pop bg-raised',
        t.wide && 'sm:max-w-xl',
        t.kind === 'error' ? 'border-bad/40' : t.kind === 'warning' ? 'border-warn/40' : 'border-line')}>
      ${(t.kind === 'error' || t.kind === 'warning') && html`<${Icon} name="alert" class=${cx('mt-0.5', t.kind === 'error' ? 'text-bad' : 'text-warn')} />`}
      <span class="flex-1 break-words">${t.message}</span>
      ${t.action && html`<button class="font-medium text-accent hover:underline" onClick=${() => { dismissToast(t.id); t.action.run(); }}>${t.action.label}</button>`}
      <button class="text-faint hover:text-fg" aria-label="Dismiss" onClick=${() => dismissToast(t.id)}><${Icon} name="x" size=${14} /></button>
    </div>`)}
  </div>`;
}

export function Kbd({ children }) {
  return html`<kbd class="inline-flex items-center rounded border border-line bg-panel px-1 text-2xs font-sans text-faint">${children}</kbd>`;
}

export const fmtTokens = (n) => (n >= 1e6 ? (n / 1e6).toFixed(n >= 1e7 ? 0 : 1) + 'M' : n >= 1e3 ? Math.round(n / 1e3) + 'K' : String(n ?? 0));

export function relTime(iso) {
  if (!iso) return '';
  const d = (Date.now() - new Date(iso).getTime()) / 1000;
  if (d < 60) return 'now';
  if (d < 3600) return Math.floor(d / 60) + 'm';
  if (d < 86400) return Math.floor(d / 3600) + 'h';
  if (d < 7 * 86400) return Math.floor(d / 86400) + 'd';
  return new Date(iso).toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
}

export { state };

// Marker is the numbered badge of a live-page annotation — the same number
// painted on its screenshot.
export function Marker({ n, class: cls = '' }) {
  return html`<span class=${cx('inline-flex items-center justify-center min-w-5 h-5 px-1 rounded-full bg-accent text-accent-fg text-2xs font-semibold tabular-nums shrink-0', cls)}>${n}</span>`;
}
