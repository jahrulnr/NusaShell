// CriticCard is the body of a fusion lead's review call, in the order it
// happened: what the critic was sent, then the review. The transcript's
// review card renders this body; the answer's own cut line rides inside the
// critique text the server sends.
import { html } from '/vendor/preact/htm-preact.mjs';
import { cx } from '../ui.js';
import { Clip } from './clip.js';
import { ToolOutput } from './output.js';

export function CriticCard({ item, view, running }) {
  const ended = view.status === 'failed' || view.status === 'stopped';
  // view.note marks an answer the row cannot read (a refusal): the raw text
  // already sits once in Output, so a Review section that could only say
  // "No result recorded." is dropped whole rather than misleading.
  const hasReview = !!(view.critique || (ended && view.error));
  const showReview = hasReview || !view.note;
  return html`${view.message && html`<section class="px-3 pt-2 pb-3">
      <div class="text-xs text-faint mb-1.5">Sent to the critic</div>
      <${Clip} id=${item.id + ':in'} text=${view.message} mode="head" markdown />
    </section>`}
    ${showReview && html`<section class=${cx('px-3 pt-2 pb-3', view.message && 'border-t border-line')}>
      <div class="text-xs text-faint mb-1.5 flex items-center gap-2">
        <span class="min-w-0 truncate">Review${view.runtime && html` · ${view.runtime}`}</span>
        ${view.room && html`<a href=${'#/c/' + encodeURIComponent(view.room)} class="shrink-0 text-accent hover:underline">Open the critic's thread</a>`}
      </div>
      ${ended && view.error
        ? html`<${Clip} id=${item.id + ':err'} text=${view.error} mode="head" prose />
            ${view.critique && html`<div class="mt-2"><${Clip} id=${item.id + ':out'} text=${view.critique} mode="head" markdown /></div>`}`
        : view.critique
          ? html`<${Clip} id=${item.id + ':out'} text=${view.critique} mode="head" markdown />`
          : html`<div class="text-xs text-faint">${running || view.status === 'running' ? 'The critic is still working…' : 'No result recorded.'}</div>`}
    </section>`}
    <${ToolOutput} item=${item} running=${running} clipId=${item.id + ':output'} />`;
}
