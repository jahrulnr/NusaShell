// SubagentCard is the parent run_subagent call. Expand and collapse are its
// only card controls; the report body uses the same Clip rule as tool output,
// rendered through the chat Markdown sanitizer.
import { html } from '/vendor/preact/htm-preact.mjs';
import { subagentView } from '../../lib/turn.js';
import { Icon } from '../icons.js';
import { cx } from '../ui.js';
import { Clip, useOpen } from './clip.js';

export function SubagentCard({ item }) {
  const view = subagentView(item);
  const [open, setOpen] = useOpen(item.id);
  const panelId = `${item.id}:sub`;
  return html`<details class="subagent-card rounded-xl border border-line bg-raised my-1" open=${open}
    onToggle=${(e) => setOpen(e.currentTarget.open)}>
    <summary class="cursor-pointer px-3 py-2">
      <span class="flex items-start gap-2 min-w-0">
        <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${14} class="shrink-0 text-faint mt-0.5" aria-hidden="true" />
        <span class="min-w-0 flex-1">
          ${view.title && html`<span class="block font-medium text-sm break-words">${view.title}</span>`}
          ${view.task && html`<span class=${cx('block text-sm text-muted', open ? 'break-words whitespace-pre-wrap' : 'truncate')}>${view.task}</span>`}
          ${view.badges.length > 0 && html`<span class="mt-1 flex flex-wrap gap-1">
            ${view.badges.map((b) => html`<span key=${b} class="inline-flex items-center rounded-md border border-line px-1.5 text-2xs text-muted">${b}</span>`)}
          </span>`}
          <span class="mt-1 block text-sm">${view.status}</span>
          ${view.summary && html`<span class="mt-1 block text-sm text-muted break-words">${view.summary}</span>`}
          ${view.note && html`<span class="mt-1 block text-sm text-muted break-words">${view.note}</span>`}
        </span>
      </span>
    </summary>
    <div id=${panelId} class="border-t border-line px-3 py-2">
      ${view.members.length > 0 && html`<ul class="m-0 p-0 list-none flex flex-col gap-1">
        ${view.members.map((parts, i) => html`<li key=${i} class="min-w-0">
          <${Clip} id=${`${item.id}:m${i}`} text=${parts.join(' · ')} mode="head" prose />
        </li>`)}
      </ul>`}
      ${view.output
        ? html`<section class=${view.members.length ? 'mt-2 pt-2 border-t border-line' : ''}>
            <div class="text-xs text-faint mb-1.5">Output</div>
            <${Clip} id=${item.id + ':out'} text=${view.output} mode="head" markdown />
          </section>`
        : null}
    </div>
  </details>`;
}

// DelegatedRow is a member whose card never appeared. It stays one flat line.
export function DelegatedRow({ item }) {
  return html`<div class="flex items-baseline gap-2 py-1 text-sm text-muted min-w-0">
    <span class="shrink-0">Delegated</span>
    ${item.name && html`<span class="min-w-0 truncate">${item.name}</span>`}
    ${item.title && html`<span class="min-w-0 truncate">${item.title}</span>`}
  </div>`;
}
