// The desktop shell's own title bar: the window runs with no native frame,
// so this strip is the drag region and carries the three window actions in
// a card at its right edge. It renders only where the shell's preload
// exposed window.nusashellDesktop — never in a browser.
import { html } from '/vendor/preact/htm-preact.mjs';
import { hasWindowControls, windowControl } from '../lib/desktopshell.js';
import { Icon } from './icons.js';

const ACTIONS = [
  { action: 'minimize', icon: 'minus', label: 'Minimize', cls: 'hover:bg-hover hover:text-fg' },
  { action: 'maximize', icon: 'expand', label: 'Maximize', cls: 'hover:bg-hover hover:text-fg' },
  { action: 'close', icon: 'x', label: 'Close', cls: 'hover:bg-bad/15 hover:text-bad' },
];

export function WindowBar() {
  if (!hasWindowControls()) return null;
  return html`<div class="h-9 shrink-0 flex items-center justify-end bg-panel border-b border-line"
    style=${{ '-webkit-app-region': 'drag' }}>
    <div class="flex items-center gap-0.5 mr-2 rounded-md border border-line" style=${{ '-webkit-app-region': 'no-drag' }}>
      ${ACTIONS.map(({ action, icon, label, cls }) => html`<button key=${action} type="button"
        aria-label=${label} data-tip=${label}
        onClick=${() => windowControl(action)}
        class=${`h-7 w-9 inline-flex items-center justify-center rounded text-muted transition-colors ${cls}`}>
        <${Icon} name=${icon} size=${14} />
      </button>`)}
    </div>
  </div>`;
}
