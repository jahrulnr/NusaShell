// ReferenceSource wraps a surface's row or card so it drags into the
// composer as a reference and answers the R key with the same "Reference
// in message" path — one candidate, one behavior, wherever it is shown.
// With drag=false the row offers only the action (global pages use that).
// ReferenceMenuItem is the matching row a menu offers for the same action.
import { html } from '/vendor/preact/htm-preact.mjs';
import { setDrag } from '../lib/dnd.js';
import { referenceInMessage } from '../lib/reference-target.js';
import { Icon } from './icons.js';
import { cx } from './ui.js';

export function ReferenceSource({ candidate, drag = true, class: cls = '', children, onDragStart, ...rest }) {
  const dragProps = drag
    ? {
      draggable: 'true', 'data-tip': 'Drag into the message, or press R',
      onDragStart: (e) => { onDragStart?.(e); setDrag(e, candidate); },
    }
    : { 'data-tip': 'Press R to reference in message' };
  return html`<div ...${rest} ...${dragProps} data-reference-kind=${candidate.kind}
    onKeyDown=${(e) => {
      if (e.key !== 'r' && e.key !== 'R') return;
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      const t = e.target;
      if (t?.closest?.('input') || t?.closest?.('textarea') || t?.closest?.('select') || t?.closest?.('[contenteditable]')) return;
      e.preventDefault();
      referenceInMessage(candidate);
    }}
    class=${cx('group/ref relative', drag && 'cursor-grab', cls)}>
    ${drag && html`<span class="absolute start-1 top-1/2 -translate-y-1/2 text-faint opacity-0 transition-opacity pointer-events-none group-hover/ref:opacity-70 group-focus-within/ref:opacity-70">
      <${Icon} name="grip" size=${13} /></span>`}
    ${children}
  </div>`;
}

// ReferenceMenuItem is the menu row for the same action. ui.js has no
// menu-row component, so this is the row markup the sidebar's row menu uses.
export function ReferenceMenuItem({ candidate, onDone }) {
  return html`<button type="button"
    onClick=${() => { referenceInMessage(candidate); onDone?.(); }}
    class="w-full flex items-center gap-2.5 px-3 h-9 text-left hover:bg-hover">
    <${Icon} name="message" size=${15} /><span class="truncate">Reference in message</span>
  </button>`;
}
