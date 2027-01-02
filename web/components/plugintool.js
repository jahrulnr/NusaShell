// The offer to install a program a plugin's server starts with. It always says
// what the install changes first, and nothing runs before the owner's click.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { Icon } from './icons.js';
import { Button, ExternalLink, Spinner } from './ui.js';

// missingPrograms are the distinct programs the plugin's servers lack here:
// one row per runtime, so a plugin with two npx servers asks once.
export const missingPrograms = (p) => {
  const seen = new Map();
  for (const s of p?.components?.mcpServers || []) {
    if (s.needs) seen.set(s.needs.tool || s.needs.command, s.needs);
  }
  return [...seen.values()];
};

// ToolPrompt asks about one runtime. onReady runs when it is there.
export function ToolPrompt({ need, onReady }) {
  const [offer, setOffer] = useState(null);
  const [busy, setBusy] = useState('');
  const [failure, setFailure] = useState('');
  const read = async () => {
    setBusy('check');
    setFailure('');
    try {
      const o = await api.pluginTool(need.tool);
      setOffer(o);
      if (o.installed) onReady();
    } catch (e) { setFailure(errorText(e)); } finally { setBusy(''); }
  };
  useEffect(() => { if (need.tool) void read(); }, [need.tool]);
  const install = async () => {
    setBusy('install');
    setFailure('');
    try {
      setOffer(await api.installPluginTool(need.tool));
      onReady();
    } catch (e) { setFailure(errorText(e)); } finally { setBusy(''); }
  };
  const title = offer?.title || need.command;
  return html`<div class="mt-4 rounded-lg border border-line p-3 text-sm">
    <p class="flex gap-2"><${Icon} name="alert" size=${16} class="mt-0.5 shrink-0 text-warn" /><span>This plugin needs ${title}, and it is not on this computer.</span></p>
    ${!need.tool ? html`<p class="mt-2 text-xs text-muted">Install <code>${need.command}</code> on the computer that runs NusaShell. The plugin's page says how.</p>`
      : !offer ? (failure ? html`<div class="mt-2"><p class="text-xs text-bad" role="alert">${failure}</p><div class="mt-2"><${Button} onClick=${read}>Try again</${Button}></div></div>`
        : html`<p class="mt-2 flex items-center gap-2 text-xs text-muted"><${Spinner} size=${13} /> Checking…</p>`)
      : html`
        ${offer.canInstall ? html`<ul class="mt-2 flex flex-col gap-1 pl-4 list-disc text-xs text-muted">${offer.steps.map((s) => html`<li key=${s}>${s}</li>`)}</ul>`
          : html`<p class="mt-2 text-xs text-muted">${offer.guide}</p>`}
        ${failure && html`<p class="mt-2 text-xs text-bad whitespace-pre-wrap break-words" role="alert">${failure}</p>`}
        <div class="mt-3 flex flex-wrap items-center gap-3">
          ${offer.canInstall && html`<${Button} kind="primary" busy=${busy === 'install'} disabled=${!!busy} onClick=${install}>${busy === 'install' ? `Installing ${title}…` : `Install ${title}`}</${Button}>`}
          ${(!offer.canInstall || failure) && html`<${Button} busy=${busy === 'check'} disabled=${!!busy} onClick=${read}>Check again</${Button}>`}
          ${offer.guideUrl && html`<${ExternalLink} href=${offer.guideUrl} class="text-xs text-accent hover:underline">Install it yourself</${ExternalLink}>`}
        </div>`}
  </div>`;
}
