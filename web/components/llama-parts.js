// What the llama.cpp page and the setup step both draw: how a model fits this
// computer, a job's progress, and the install that asks before it takes on a
// model this computer is too small for.
import { html } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { askConfirm, toast } from '../lib/store.js';
import { jobText, loadLlama, noteJob, percent } from '../lib/llama.js';
import { Button, cx, ExternalLink } from './ui.js';

export const boxCls = 'rounded-xl border border-line bg-panel';

const TONES = {
  plain: 'bg-raised text-muted', accent: 'bg-accent/15 text-accent', ok: 'bg-ok/10 text-ok',
  warn: 'bg-warn/15 text-warn', bad: 'bg-bad/10 text-bad',
};
export const Tag = ({ tone = 'plain', children }) =>
  html`<span class=${cx('inline-flex items-center gap-1 text-2xs px-1.5 py-0.5 rounded whitespace-nowrap', TONES[tone])}>${children}</span>`;

const FIT = {
  slow: { tone: 'warn', text: 'Slow here' },
  tight: { tone: 'warn', text: 'Tight on memory' },
  too_big: { tone: 'bad', text: 'Too large for this computer' },
};
// FitTag marks only what does not simply fit; a model that does needs no mark.
export const FitTag = ({ fit }) => (FIT[fit?.level] ? html`<${Tag} tone=${FIT[fit.level].tone}>${FIT[fit.level].text}</${Tag}>` : null);

// ModelPage leads to what the maker says about a model, in their own words.
export const ModelPage = ({ repo }) => html`<${ExternalLink} href=${'https://huggingface.co/' + repo} class="text-accent hover:underline">Model page</${ExternalLink}>`;

// JobProgress is a running job: its line, its bar, and the way to stop it.
// A step that cannot be measured moves without a length.
export function JobProgress({ job, speed = 0, onStop, stopLabel = 'Stop' }) {
  const pct = percent(job);
  return html`<div class="flex items-center gap-3">
    <div class="flex-1 min-w-0">
      <p role="status" class="text-xs text-muted break-words">${jobText(job, speed)}</p>
      ${job.phase !== 'queued' && html`<div class="mt-1.5 h-1.5 rounded-full bg-line overflow-hidden" role="progressbar"
        aria-label=${job.label} aria-valuemin="0" aria-valuemax="100" aria-valuenow=${pct ?? undefined}>
        <div class=${cx('h-full bg-accent', pct === null ? 'w-1/3 animate-pulse' : 'transition-all')} style=${pct === null ? undefined : { width: pct + '%' }}></div>
      </div>`}
    </div>
    ${onStop && html`<${Button} kind="ghost" aria-label=${`${stopLabel} ${job.label}`} onClick=${onStop}>${stopLabel}</${Button}>`}
  </div>`;
}

export const stopJob = async (job) => {
  try { await api.llamaStopJob(job.id); } catch (e) { toast(errorText(e), 'error'); }
  await loadLlama();
};

// installModel starts one download. A model the server calls too large is
// offered again with its reason; the owner decides.
export async function installModel(body, label) {
  try {
    noteJob(await api.llamaInstallModel(body));
    return true;
  } catch (e) {
    if (e?.code === 'model_too_big' && !body.force) {
      const yes = await askConfirm({
        title: `${label} is too large for this computer`,
        body: `${errorText(e)} It may not start, or it may slow everything else down.`,
        confirm: 'Install anyway',
      });
      return yes ? installModel({ ...body, force: true }, label) : false;
    }
    toast(errorText(e), 'error');
    return false;
  }
}
