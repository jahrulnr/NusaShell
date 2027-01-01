// The Runtime tab of Settings → Runtimes → llama.cpp: which llama.cpp runs
// here — install, update, go back, or build one from git — and how its
// server behaves.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { askConfirm, toast, useStore } from '../lib/store.js';
import { loadProviders, navigate } from '../lib/chat.js';
import { activeVersion, jobEnded, loadLlama, machineText, noteJob, runtimeJob, versionName } from '../lib/llama.js';
import { Icon } from './icons.js';
import {
  Button, Card, CopyButton, cx, Dialog, Disclosure, ErrorBlock, IconButton, relTime, Row, Section, Select, Spinner, TextInput, Toggle,
} from './ui.js';
import { boxCls, JobProgress, stopJob, Tag } from './llama-parts.js';

export function LlamaRuntime({ snap }) {
  const data = snap.data;
  const job = runtimeJob(data);
  const running = job && !jobEnded(job);
  return html`<div class="flex flex-col gap-7">
    <${Version} data=${data} job=${job} speed=${job ? snap.speed[job.id] : 0} />
    <${Server} data=${data} />
    <${GitBuild} data=${data} running=${running} />
    <${Neighbours} />
  </div>`;
}

const buildOptions = (r) => [
  { value: '', text: `Automatic · ${r.builds.find((b) => b.recommended)?.label || 'none for this computer'}` },
  ...r.builds.map((b) => ({ value: b.id, text: b.label })),
];

// Version is the llama.cpp in use, the newer one when there is one, and the
// others kept on disk to go back to.
function Version({ data, job, speed }) {
  const r = data.runtime;
  const active = activeVersion(data);
  const [build, setBuild] = useState('');
  const [busy, setBusy] = useState('');
  const [latest, setLatest] = useState({ status: 'idle', error: '' });
  const running = job && !jobEnded(job);
  const act = async (key, fn) => {
    setBusy(key);
    try { await fn(); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
    await loadLlama();
  };
  // The newest version is asked for once per visit; the server keeps the
  // answer for some hours, and a page without internet still works.
  const check = async (refresh) => {
    setLatest({ status: 'loading', error: '' });
    try { await api.llamaLatest(refresh); setLatest({ status: 'ready', error: '' }); await loadLlama(); }
    catch (e) { setLatest({ status: 'error', error: errorText(e) }); }
  };
  useEffect(() => { void check(false); }, []);
  const install = (b) => act('install', async () => noteJob(await api.llamaInstallRuntime({ build: b })));
  const use = (v) => act(v.id, () => api.llamaUseVersion(v.id));
  const remove = (v) => act(v.id, async () => {
    const last = r.versions.length === 1;
    const yes = await askConfirm({
      title: `Remove llama.cpp ${versionName(v)}?`,
      body: last ? 'Your models stay on this computer, but nothing can run them, and their provider goes away, until you install llama.cpp again.' : v.active ? 'Another installed version takes over.' : 'You can install it again later.',
      confirm: 'Remove', danger: true,
    });
    if (yes) await api.llamaRemoveVersion(v.id);
  });
  // An update keeps the kind of build in use; a build from git has its own way.
  const updateBuild = active && r.builds.some((b) => b.id === active.build) ? active.build : '';
  const line = running ? null
    : !r.installed && !r.versions.length ? 'Not installed. It also installs by itself with your first model.'
    : active && !active.usable ? active.reason || 'This version does not start on this computer.'
    : r.updateAvailable ? `v${r.latest.version} is available.`
    : latest.status === 'error' ? `Could not check for a newer version: ${latest.error}`
    : r.latest ? 'This is the newest version.' : '';
  return html`<${Section} title="Version" desc=${machineText(data.machine)}>
    <div class=${cx(boxCls, 'divide-y divide-line')}>
      <div class="px-4 py-3.5 flex flex-col gap-3">
        <div class="flex flex-col sm:flex-row sm:items-center gap-3">
          <div class="flex-1 min-w-0">
            <div class="flex flex-wrap items-center gap-2"><span class="text-sm font-medium">llama.cpp${active ? ` ${versionName(active)}` : ''}</span>
              ${active && html`<${Tag}>${active.buildLabel}</${Tag}>`}</div>
            ${line && html`<p class=${cx('text-sm mt-0.5', active && !active.usable ? 'text-bad' : 'text-muted')}>${line}</p>`}
          </div>
          ${!running && html`<div class="flex items-center gap-2 shrink-0">
            ${r.installed && !r.updateAvailable && html`<${Button} kind="ghost" busy=${latest.status === 'loading'} onClick=${() => check(true)}>Check for updates</${Button}>`}
            ${r.updateAvailable && html`<${Button} kind="primary" busy=${busy === 'install'} disabled=${!!busy} onClick=${() => install(updateBuild)}>Update</${Button}>`}
          </div>`}
        </div>
        ${running && html`<${JobProgress} job=${job} speed=${speed} onStop=${() => stopJob(job)} />`}
        ${job?.phase === 'failed' && html`<${JobFailure} job=${job} />`}
        ${!running && r.builds.length > 0 && !r.versions.length && html`<div class="flex flex-col sm:flex-row gap-2 sm:items-center">
          <div class="sm:w-72"><${Select} label="Build" value=${build} options=${buildOptions(r)} onChange=${setBuild} /></div>
          <${Button} kind="primary" class="max-sm:h-10" busy=${busy === 'install'} onClick=${() => install(build)}>Install</${Button}>
        </div>`}
        ${!running && !r.installed && html`<p class="text-xs text-faint">${r.buildReason}</p>`}
      </div>
      ${r.versions.filter((v) => !v.active).map((v) => html`<div key=${v.id} class="px-4 py-3 flex items-center gap-3">
        <div class="flex-1 min-w-0"><div class="flex flex-wrap items-center gap-2"><span class="text-sm">${versionName(v)}</span><${Tag}>${v.buildLabel}</${Tag}></div>
          <p class="text-xs text-faint mt-0.5">${!v.usable ? v.reason || 'Does not start on this computer.' : v.build === 'system' ? 'Found on this computer' : v.installedAt ? `Installed ${relTime(v.installedAt)}` : ''}</p></div>
        ${v.usable && html`<${Button} busy=${busy === v.id} disabled=${!!busy || running} onClick=${() => use(v)}>Use this</${Button}>`}
        ${v.build !== 'system' && html`<${IconButton} icon="trash" label=${`Remove ${versionName(v)}`} disabled=${!!busy || running} onClick=${() => remove(v)} />`}
      </div>`)}
    </div>
    ${r.versions.length > 0 && html`<${Disclosure} label="Use another build" class="mt-3">
      <div class="mt-2 flex flex-col gap-2">
        <p class="text-xs text-muted">${r.buildReason}</p>
        <div class="flex flex-col sm:flex-row gap-2 sm:items-center">
          <div class="sm:w-72"><${Select} label="Build" value=${build} options=${buildOptions(r)} onChange=${setBuild} /></div>
          <${Button} class="max-sm:h-10" busy=${busy === 'install'} disabled=${!!busy || running} onClick=${() => install(build)}>Install this build</${Button}>
          ${active && active.build !== 'system' && html`<${Button} kind="ghost" class="max-sm:h-10" disabled=${!!busy || running} onClick=${() => remove(active)}>Remove ${versionName(active)}</${Button}>`}
        </div>
      </div>
    </${Disclosure}>`}
  </${Section}>`;
}

// JobFailure is a failed install with its reason and, for a build from git,
// the end of what the compiler said.
function JobFailure({ job }) {
  const [open, setOpen] = useState(false);
  return html`<div role="alert" class="rounded-lg border border-bad/30 bg-bad/10 px-3 py-2.5 text-sm flex flex-col gap-2">
    <div class="flex items-start gap-2"><${Icon} name="alert" size=${14} class="text-bad mt-0.5" /><span class="flex-1 min-w-0 break-words">${job.error}</span>
      <${IconButton} icon="x" size=${14} label="Dismiss" onClick=${() => stopJob(job)} /></div>
    ${job.log && html`<div><${Button} kind="ghost" onClick=${() => setOpen(true)}>Show the build output</${Button}></div>
      <${LogDialog} open=${open} title="Build output" text=${job.log} onClose=${() => setOpen(false)} />`}
  </div>`;
}

function LogDialog({ open, title, text, onClose, loading, error }) {
  return html`<${Dialog} open=${open} onClose=${onClose} title=${title} size="wide" backdrop=${true}
    footer=${html`<${CopyButton} text=${text || ''} /><${Button} onClick=${onClose}>Close</${Button}>`}>
    ${loading ? html`<div class="flex items-center gap-2 text-sm text-muted"><${Spinner} /> Reading the log</div>`
      : error ? html`<${ErrorBlock} title="Could not read the log" message=${error} />`
      : text ? html`<pre class="text-xs font-mono whitespace-pre-wrap break-words" style="overflow-wrap:anywhere">${text}</pre>`
      : html`<p class="text-sm text-muted">Nothing written yet.</p>`}
  </${Dialog}>`;
}

const IDLE = [[0, 'Never'], [1, '1 minute'], [5, '5 minutes'], [15, '15 minutes'], [30, '30 minutes'], [60, '1 hour']];

// Server is the one process behind every local model.
function Server({ data }) {
  const r = data.runtime;
  const [busy, setBusy] = useState('');
  const [log, setLog] = useState({ open: false, text: '', loading: false, error: '' });
  const act = async (key, fn) => {
    setBusy(key);
    try { await fn(); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
    await loadLlama();
  };
  const save = (key, value) => act(key, () => api.setSetting(key, value));
  const showLog = async () => {
    setLog({ open: true, text: '', loading: true, error: '' });
    try { setLog({ open: true, text: (await api.llamaLog()).log, loading: false, error: '' }); }
    catch (e) { setLog({ open: true, text: '', loading: false, error: errorText(e) }); }
  };
  const s = r.server;
  const loaded = data.models.filter((m) => m.load === 'loaded').length;
  const line = !r.enabled ? 'Switched off. Local models stay on the lists, and calls to them answer with an error until you switch it on.'
    : s.state === 'running' ? `Running on port ${s.port}, for this computer only. ${loaded ? `${loaded} ${loaded === 1 ? 'model' : 'models'} in memory.` : 'No model in memory.'}`
    : s.state === 'starting' ? 'Starting.'
    : s.state === 'failed' ? `Not running: ${s.reason}`
    : data.models.length ? 'Not running.' : 'Starts when you install a model.';
  const idle = IDLE.some(([n]) => n === r.idleMinutes) ? IDLE : [...IDLE, [r.idleMinutes, `${r.idleMinutes} minutes`]];
  return html`<${Section} title="Server" desc="One llama-server runs all your local models. It starts with NusaShell and stops with it.">
    <${Card}>
      <${Row} inline title="Run local models" desc=${html`<span class=${s.state === 'failed' && r.enabled ? 'text-bad' : ''}>${line}</span>`}>
        ${busy === 'llama.enabled' ? html`<${Spinner} />` : html`<${Toggle} label="Run local models" checked=${r.enabled} disabled=${!!busy} onChange=${(on) => save('llama.enabled', on)} />`}
      </${Row}>
      <${Row} title="Unload a model when unused for" desc="Frees its memory. The next call loads it again, which takes a few seconds or more.">
        <div class="w-full sm:w-44"><${Select} label="Unload a model when unused for" value=${String(r.idleMinutes)} disabled=${!!busy}
          options=${idle.map(([n, text]) => ({ value: String(n), text }))} onChange=${(v) => save('llama.idle_minutes', Number(v))} /></div>
      </${Row}>
      <${Row} title="Models in memory at once" desc="The one unused for longest makes way when another is needed.">
        <div class="w-full sm:w-44"><${Select} label="Models in memory at once" value=${String(r.maxLoaded)} disabled=${!!busy}
          options=${[{ value: '0', text: `Automatic · ${r.maxLoadedAuto}` }, ...[1, 2, 3, 4, 6, 8].map((n) => ({ value: String(n), text: String(n) }))]} onChange=${(v) => save('llama.max_loaded', Number(v))} /></div>
      </${Row}>
      <div class="px-4 py-3 flex flex-wrap gap-2">
        <${Button} busy=${busy === 'restart'} disabled=${!!busy || !r.installed || !r.enabled || !data.models.length} onClick=${() => act('restart', api.llamaRestart)}>Restart</${Button}>
        <${Button} kind="ghost" onClick=${showLog}>Show the log</${Button}>
      </div>
    </${Card}>
    <${LogDialog} open=${log.open} title="llama-server log" text=${log.text} loading=${log.loading} error=${log.error} onClose=${() => setLog({ open: false, text: '', loading: false, error: '' })} />
  </${Section}>`;
}

// GitBuild compiles llama.cpp from its repository. It says what the computer
// still lacks for that and how to get it; it never installs those itself,
// because they need an administrator.
function GitBuild({ data, running }) {
  const [open, setOpen] = useState(false);
  const [tools, setTools] = useState({ status: 'idle', d: null, error: '' });
  const [ref, setRef] = useState('');
  const [build, setBuild] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const look = async () => {
    setTools({ status: 'loading', d: null, error: '' });
    try { setTools({ status: 'ready', d: await api.llamaToolchain(), error: '' }); }
    catch (e) { setTools({ status: 'error', d: null, error: errorText(e) }); }
  };
  useEffect(() => { if (open && tools.status === 'idle') void look(); }, [open]);
  const mac = data.machine.os === 'darwin';
  const builds = mac ? [{ value: 'metal', text: 'Apple graphics (Metal)' }, { value: 'cpu', text: 'Processor (CPU)' }]
    : [{ value: 'cpu', text: 'Processor (CPU)' }, { value: 'cuda', text: 'NVIDIA card (CUDA), needs its toolkit' }, { value: 'vulkan', text: 'Graphics card (Vulkan), needs its SDK' }];
  const start = async (e) => {
    e.preventDefault();
    setBusy(true); setError('');
    try { noteJob(await api.llamaBuildRuntime({ ref: ref.trim(), build: build || builds[0].value })); toast('Building llama.cpp. This takes a while; you can leave this page.'); }
    catch (err) { setError(errorText(err)); }
    setBusy(false);
  };
  const d = tools.d;
  return html`<${Section} title="Build from git" desc="For a change that is not released yet. Builds ggml-org/llama.cpp on this computer, which takes from a few minutes to much longer on a small one."
    action=${!open && html`<${Button} onClick=${() => setOpen(true)}>Set up</${Button}>`}>
    ${open && html`<div class=${cx(boxCls, 'p-4 flex flex-col gap-4')}>
      ${tools.status === 'loading' && html`<p role="status" class="flex items-center gap-2 text-sm text-muted"><${Spinner} /> Looking for the build tools</p>`}
      ${tools.status === 'error' && html`<${ErrorBlock} title="Could not look for the build tools" message=${tools.error} onRetry=${look} />`}
      ${d && html`<div class="flex flex-col gap-2 text-sm">
        ${d.found.map((n) => html`<div key=${n} class="flex items-center gap-2"><${Icon} name="check" size=${14} class="text-ok" />${n}</div>`)}
        ${d.missing.map((m) => html`<div key=${m.name} class="flex items-start gap-2"><${Icon} name="x" size=${14} class="text-bad mt-0.5" /><div class="min-w-0"><div>${m.name}</div><div class="text-xs text-muted mt-0.5 break-words">${m.hint}</div></div></div>`)}
        ${!d.ready && html`<div><${Button} onClick=${look}>Check again</${Button}></div>`}
      </div>`}
      ${d?.ready && html`<form class="flex flex-col gap-3" onSubmit=${start} noValidate>
        <div class="grid sm:grid-cols-2 gap-3">
          <label class="flex flex-col gap-1.5 text-sm"><span class="text-muted">Tag, branch, or commit</span>
            <${TextInput} class="max-sm:h-10 font-mono" value=${ref} invalid=${!!error} onInput=${(e) => { setRef(e.target.value); setError(''); }} placeholder="Newest release" autocapitalize="off" spellcheck="false" /></label>
          <div class="flex flex-col gap-1.5 text-sm"><span class="text-muted">For</span>
            <${Select} label="Build for" value=${build || builds[0].value} options=${builds} onChange=${setBuild} /></div>
        </div>
        ${error && html`<p role="alert" class="text-xs text-bad">${error}</p>`}
        <div><${Button} type="submit" kind="primary" busy=${busy} disabled=${running}>Build and use it</${Button}></div>
        <p class="text-xs text-faint">Your models keep running on the version in use until the new one is built and starts. If it does not, nothing changes.</p>
      </form>`}
    </div>`}
  </${Section}>`;
}

// hostOf is an address without its path; localhost is 127.0.0.1.
const hostOf = (url) => { try { return new URL(url).host.replace(/^(localhost|\[::1\])/, '127.0.0.1'); } catch { return ''; } };

// Neighbours offers a llama-server the owner already runs as a provider of
// its own. NusaShell never stops or changes that one.
function Neighbours() {
  const [found, setFound] = useState([]);
  const [busy, setBusy] = useState('');
  useEffect(() => { let live = true; api.llamaNeighbours().then((r) => { if (live) setFound(r.items || []); }, () => {}); return () => { live = false; }; }, []);
  // One that is a provider already needs no offer.
  const known = useStore().providers.items.map((p) => hostOf(p.endpoint));
  const open = found.filter((n) => !known.includes(hostOf(n.endpoint)));
  if (!open.length) return null;
  const connect = async (n) => {
    setBusy(n.endpoint);
    const port = new URL(n.endpoint).port || '80';
    try {
      const res = await api.saveProvider(`llama-server-${port}`, { name: `llama-server (${port})`, style: 'completion', endpoint: n.endpoint, stream: true, models: [] });
      await loadProviders();
      navigate('#/settings/providers/' + encodeURIComponent(res?.id || `llama-server-${port}`));
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  return html`<${Section} title="Another llama-server on this computer" desc="Started by something else. NusaShell leaves it alone, and can use its models beside its own.">
    <${Card}>${open.map((n) => html`<div key=${n.endpoint} class="px-4 py-3 flex items-center gap-3">
      <div class="flex-1 min-w-0"><div class="text-sm font-mono break-all">${n.endpoint}</div>${n.models > 0 && html`<div class="text-xs text-muted mt-0.5">${n.models} ${n.models === 1 ? 'model' : 'models'}</div>`}</div>
      <${Button} busy=${busy === n.endpoint} onClick=${() => connect(n)}>Connect</${Button}>
    </div>`)}</${Card}>
  </${Section}>`;
}
