import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { resourceChanged } from '../lib/freshness.js';
import { useGitInstallOffer } from '../lib/git.js';
import { Button, Dialog, EmptyState, ErrorBlock, ExternalLink, Spinner } from './ui.js';

export function GitInstallScreen({ onInstalled }) {
  const live = useGitInstallOffer();
  const installed = live.data?.installed;
  useEffect(() => { if (installed) onInstalled(); }, [installed]);
  return html`<div class="h-full min-h-0 overflow-y-auto grid place-items-center p-4">
    <div class="w-full max-w-sm"><${GitInstallPrompt} live=${live} /></div>
  </div>`;
}

export function GitInstallPrompt({ live }) {
  const { data: offer, status, reload } = live;
  const [guide, setGuide] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState('');

  const install = async () => {
    setBusy(true);
    setFailure('');
    try {
      await api.gitInstall();
      resourceChanged({ kind: 'git-install' });
    } catch (e) {
      setFailure(errorText(e));
    } finally {
      await reload();
      setBusy(false);
    }
  };

  if (status === 'error') return html`<${ErrorBlock} title="Could not check Git" message=${live.error} onRetry=${reload} />`;
  if (!offer || offer.installed) return html`<div role="status" class="flex items-center justify-center gap-2 text-sm text-muted"><${Spinner} size=${14} /> Checking Git…</div>`;
  const guideButton = html`<${Button} kind=${offer.canInstall ? 'ghost' : 'primary'} onClick=${() => setGuide(true)}>Installation guide</${Button}>`;
  return html`<${EmptyState} icon="branch" title="Git not installed" desc="Please install Git to use this feature." action=${html`
    ${offer.canInstall && html`<${Button} kind="primary" busy=${busy} onClick=${install}>${busy ? 'Installing Git…' : 'Install Git'}</${Button}>`}
    ${(!offer.canInstall || failure) && guideButton}
    ${failure && html`<p class="w-full text-sm text-bad" role="alert">${failure}</p>`}
  `} />
  <${Dialog} open=${guide} title="Install Git" onClose=${() => setGuide(false)} footer=${html`
    <${Button} kind="primary" busy=${busy} onClick=${async () => { setBusy(true); await reload(); setBusy(false); }}>Check again</${Button}>
  `}>
    <div class="flex flex-col gap-3 text-sm">
      <p>${offer.guide}</p>
      ${offer.commands?.length > 0 && html`<pre class="whitespace-pre-wrap break-words rounded-md bg-raised p-3 text-xs"><code>${offer.commands.join('\n')}</code></pre>`}
      ${offer.guideUrl && html`<${ExternalLink} href=${offer.guideUrl} class="text-accent hover:underline">Official installation instructions</${ExternalLink}>`}
    </div>
  </${Dialog}>`;
}
