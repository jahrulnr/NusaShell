// ToolOutput is the one output section every tool card shares: the stored
// output tail-first while the call runs, the same empty fallback otherwise.
// clipId is the Clip's own state key — a card that shows other clipped text
// (the critic's review) passes its own so the two never share expand state.
import { html } from '/vendor/preact/htm-preact.mjs';
import { closeStatus } from '../../lib/turn.js';
import { Clip } from './clip.js';
import { prettyJSON } from './format.js';
import { sideActivity, ToolActivity } from './fusion-activity.js';

export function ToolOutput({ item, running, clipId }) {
  const closed = closeStatus(item.output) || { body: item.output || '', close: null };
  const body = closed.body;
  const activity = sideActivity(item, body);
  // A complete JSON document — object or array the bounded formatter
  // accepts — reads indented and highlighted; a running call keeps the
  // stored tail but still highlights. Anything else stays plain. Copy
  // always carries the stored body, not the re-indented display text.
  const doc = body ? prettyJSON(body) : null;
  const shown = running ? body : doc || body;
  return html`${activity && html`<${ToolActivity} calls=${activity} />`}
    <section class="px-3 pt-2 pb-3 border-t border-line">
    <div class="text-xs text-faint mb-1.5">Output</div>
    ${body
      ? html`<${Clip} id=${clipId} text=${shown} mode=${doc && !running ? 'head' : 'tail'} live=${running} lang=${doc ? 'json' : null} copyText=${body} />`
      : html`<div class="text-xs text-faint">${running ? 'Waiting for output…' : item.status === 'pending' ? 'No result recorded.' : '(no output)'}</div>`}
  </section>`;
}
