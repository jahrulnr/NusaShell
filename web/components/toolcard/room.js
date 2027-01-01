// The room half of a tool row's card: the names its subject resolved to,
// inline on the row, and the thread links a finished call left, above the
// input. Both render only what toolRoom (lib/tool-view/room.js) answered.
import { html } from '/vendor/preact/htm-preact.mjs';
import { shortHandle } from '../../lib/tool-view/room.js';
import { Icon } from '../icons.js';

// A search can name many rooms; three keep the row one line at any width, and
// the rest are counted rather than cut mid-name.
const ROOM_NAMES_SHOWN = 3;

export function RoomNames({ subject }) {
  return html`${subject.names.slice(0, ROOM_NAMES_SHOWN).map((n) => html`<span class="min-w-0 flex items-baseline gap-1">
      ${n.label && html`<span class="min-w-0 truncate text-accent">@${n.label}</span>`}
      ${n.title && html`<span class="min-w-0 truncate">“${n.title}”</span>`}
      ${n.short && html`<span class="shrink-0 font-mono text-muted">${n.short}</span>`}
    </span>`)}
    ${subject.names.length > ROOM_NAMES_SHOWN && html`<span class="shrink-0 text-faint">+${subject.names.length - ROOM_NAMES_SHOWN} more</span>`}`;
}

export function RoomLinks({ subject }) {
  return html`<section class="px-3 pt-2 pb-3 border-b border-line">
    <div class="text-xs text-faint mb-1.5">${subject.names.length === 1 ? 'Thread' : 'Threads'}</div>
    <div class="flex flex-wrap gap-2">
      ${subject.names.filter((n) => n.id).map((n) => html`<a key=${n.id} href=${'#/c/' + encodeURIComponent(n.id)}
        class="inline-flex items-center gap-1.5 rounded-md border border-line px-2 py-1 text-xs text-accent hover:bg-hover max-w-full min-w-0">
        <${Icon} name="link" size=${12} />
        <span class="min-w-0 truncate">${n.label ? '@' + n.label : n.title ? `“${n.title}”` : n.short || shortHandle(n.id)}</span>
      </a>`)}
    </div>
  </section>`;
}
