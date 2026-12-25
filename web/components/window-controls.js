// The desktop shell's window controls sit in the web header's right edge:
// every page header renders this slot, and only the shell's preload fills
// it — window.nusashellDesktop.windowControl(action) is the bridge, so a
// browser keeps an empty, zero-width slot and never sees the buttons.
import { html } from '/vendor/preact/htm-preact.mjs';
import { hasWindowControls, windowControl } from '../lib/desktopshell.js';
import { Icon } from './icons.js';

const ACTIONS = [
  { action: 'minimize', icon: 'minus', label: 'Minimize', cls: 'hover:bg-hover hover:text-fg' },
  { action: 'maximize', icon: 'expand', label: 'Maximize', cls: 'hover:bg-hover hover:text-fg' },
  { action: 'close', icon: 'x', label: 'Close', cls: 'hover:bg-bad/15 hover:text-bad' },
];

export function WindowControls() {
  return html`<span class="contents" data-window-controls>${hasWindowControls() && html`
    <span aria-hidden="true" class="mx-2 h-5 w-px shrink-0 bg-line"></span>
    <div class="flex items-center gap-0.5" style=${{ '-webkit-app-region': 'no-drag' }}>
      ${ACTIONS.map(({ action, icon, label, cls }) => html`<button key=${action} type="button"
        aria-label=${label} data-tip=${label}
        onClick=${() => windowControl(action)}
        class=${`h-7 w-9 inline-flex items-center justify-center rounded text-muted transition-colors ${cls}`}>
        <${Icon} name=${icon} size=${14} />
      </button>`)}
    </div>`}</span>`;
}
