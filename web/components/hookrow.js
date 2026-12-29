// Shared hook presentation (ADR-0023): the read-only part of one hook row —
// its command and the small line under it — and the "Not used" list. Both
// Settings → Hooks (the owner's hooks and the plugins') and the plugin page
// render these, so one hook reads the same everywhere; it sits in its own
// file because plugins.js must not import the hooks page.
import { html } from '/vendor/preact/htm-preact.mjs';
import { lastRunText, lastRunTone } from '../lib/hooks.js';

// HookText is one hook's text: the command, then a small line with the
// matcher, the timeout, and the last run. event names the event in front of
// the matcher for a list that mixes events — the plugin page's and the "From
// plugins" list — while Settings → Hooks' own rows are grouped by event and
// pass none. showLast is off where the hooks do not run yet, so the line
// cannot say a hook was "not run since NusaShell started" while it is off.
export function HookText({ hook, event = '', showLast = true }) {
  return html`<div class="flex-1 min-w-0">
    <div class="font-mono text-sm break-all" title=${hook.command}>${hook.command}</div>
    <div class="text-xs text-faint mt-1 flex flex-wrap gap-x-3 gap-y-0.5">
      ${event && html`<span class="font-mono text-muted">${event}</span>`}
      ${hook.matcher && html`<span>matcher <span class="font-mono text-muted">${hook.matcher}</span></span>`}
      <span>timeout ${hook.timeout}s</span>
      ${showLast && html`<span class=${lastRunTone(hook.last)}>${lastRunText(hook.last)}</span>`}
    </div>
  </div>`;
}

// HookIgnoredList is the list of parts a hooks view keeps but does not use:
// where each sits and why it does not run. Settings → Hooks renders it for
// the owner's file and for a plugin's, and the plugin page for the plugin
// whose Details is open.
export function HookIgnoredList({ items }) {
  const list = Array.isArray(items) ? items : [];
  if (!list.length) return null;
  return html`<ul class="text-xs text-faint flex flex-col gap-1">
    ${list.map((ig, i) => html`<li key=${i}><span class="font-mono text-muted">${ig.where}</span> — ${ig.why}</li>`)}
  </ul>`;
}
