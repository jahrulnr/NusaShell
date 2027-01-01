// The visible half of a fusion side report: what the side room called,
// plain and in order, above the raw output it sits inside.
import { html } from '/vendor/preact/htm-preact.mjs';

// SIDE_TOOLS are the fusion handoff calls whose stored report carries the
// side room's tool trail — recentToolCalls while the side works, toolCalls
// once it failed or stopped. Only these get the Activity list; the server
// bounds the collection, so every supplied call renders.
const SIDE_TOOLS = new Set([
  'sidekick', 'sidekick_wait',
  'critic', 'critic_wait',
  'mcp__fusion__sidekick', 'mcp__fusion__sidekick_wait',
  'mcp__fusion__critic', 'mcp__fusion__critic_wait',
]);

// sideActivity reads the tool trail out of the same report JSON the Output
// section clips. It invents nothing: a call shows only the fields the server
// sent, in the order it sent them.
export function sideActivity(item, body) {
  if (!SIDE_TOOLS.has(item?.name)) return null;
  let out = null;
  try { out = JSON.parse(body || ''); } catch { return null; }
  const calls = [out?.recentToolCalls, out?.toolCalls].find((c) => Array.isArray(c) && c.length > 0);
  return calls || null;
}

export function ToolActivity({ calls }) {
  return html`<section class="px-3 pt-2 pb-3 border-t border-line">
    <div class="text-xs text-faint mb-1.5">Activity</div>
    <ul class="m-0 p-0 list-none flex flex-col gap-1">
      ${calls.map((c, i) => {
        const name = typeof c?.name === 'string' ? c.name : '';
        const description = typeof c?.description === 'string' ? c.description : '';
        const status = typeof c?.status === 'string' ? c.status : '';
        if (!name && !description && !status) return null;
        return html`<li key=${i} class="flex items-baseline gap-2 min-w-0 text-xs">
          ${name && html`<span class="shrink-0 font-medium text-fg">${name}</span>`}
          ${description && html`<span class="min-w-0 flex-1 text-muted break-words">${description}</span>`}
          ${status && html`<span class="ml-auto shrink-0 text-faint">${status}</span>`}
        </li>`;
      })}
    </ul>
  </section>`;
}
