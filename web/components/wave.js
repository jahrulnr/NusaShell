// The logo's wave: three lines of water whose height is a state (chosen,
// asking, answered, failed; styles in app.css). The first-run wizard runs it
// between NusaShell and what it connects to; LogoWave has the logo in it.
import { html } from '/vendor/preact/htm-preact.mjs';
import { Logo } from './icons.js';

const wave = (h) => `M-240 44 q60 -${h} 120 0 ${'t120 0 '.repeat(16)}`;

export const Water = () => html`<svg class="water" viewBox="0 0 600 88" preserveAspectRatio="none"><g class="swell">
  <path class="w2" d=${wave(56)} /><path class="w3" d=${wave(38)} /><path class="w1" d=${wave(56)} />
</g></svg>`;

export function LogoWave({ state }) {
  return html`<div class="setup-wave alone" data-state=${state} aria-hidden="true"><${Water} /><span class="setup-end"><${Logo} size=${48} /></span></div>`;
}
