// Settings → Docker machines: the Docker on this computer and what is
// missing for it to work, the templates containers are made from, the
// containers, and the registries images come from. Lists stay current by
// the server's notices; Docker itself starts and stops outside NusaShell,
// so its card is read again every few seconds while it is on screen.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { askConfirm, emit, state, toast, useStore } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { containerState, CONTAINER_NOTE, jobRunning, loadDocker, loadDockerContainers, loadDockerHosts, loadDockerTemplates, putContainer, templateState } from '../lib/docker.js';
import { useFreshness } from '../lib/freshness.js';
import { searchMatches } from '../lib/search.js';
import { formatBytes } from '../lib/offline.js';
import { DockerHosts } from './dockerhosts.js';
import { Icon } from './icons.js';
import { cx, Button, Card, Checkbox, CommandsBlock, Dialog, Disclosure, EmptyState, ErrorBlock, ExternalLink, Field, PageHeader, relTime, Row, Section, Select, Spinner, TextArea, TextInput, Toggle } from './ui.js';
import { WindowedList } from './windowed-list.js';

const rowButton = 'h-7 px-2 rounded-md text-xs text-muted hover:bg-hover hover:text-fg disabled:opacity-50';
const attempt = async (fn) => { try { return await fn(); } catch (e) { toast(errorText(e), 'error'); return null; } };

// Badge is the one word a row carries beside its name.
const Badge = ({ text, tone, title }) => html`<span title=${title}
  class=${cx('shrink-0 rounded px-1.5 border border-line text-2xs leading-4', tone)}>${text}</span>`;

// ---------------- a job ----------------

// JobLog is what a build or an installation prints, kept at its end while
// the owner has not scrolled up.
function JobLog({ text }) {
  const box = useRef();
  const held = useRef(false);
  useEffect(() => { const el = box.current; if (el && !held.current) el.scrollTop = el.scrollHeight; }, [text]);
  return html`<pre ref=${box} tabindex="0" aria-label="What it printed"
    onScroll=${(e) => { const el = e.currentTarget; held.current = el.scrollHeight - el.scrollTop - el.clientHeight > 24; }}
    class="mt-2 max-h-56 overflow-auto rounded-md bg-raised p-2 text-xs font-mono whitespace-pre-wrap [overflow-wrap:anywhere]">${text}</pre>`;
}

export function JobView({ job, onStop, doing = 'Working' }) {
  if (!job || job.phase === 'done' || job.phase === 'stopped') return null;
  if (jobRunning(job)) {
    return html`<div class="flex flex-col gap-1">
      <div class="flex items-center gap-3">
        <span role="status" class="flex-1 min-w-0 inline-flex items-center gap-2 text-xs text-muted"><${Spinner} size=${12} /><span class="truncate">${job.step || doing}…</span></span>
        ${onStop && html`<button type="button" class=${rowButton} onClick=${onStop}>Stop</button>`}
      </div>
      ${job.log && html`<${Disclosure} label="Details"><${JobLog} text=${job.log} /></${Disclosure}>`}
    </div>`;
  }
  return html`<div class="flex flex-col gap-1">
    <p role="alert" class="text-xs text-bad break-words">${job.error || 'It did not work.'}</p>
    ${job.log && html`<${Disclosure} label="Details"><${JobLog} text=${job.log} /></${Disclosure}>`}
  </div>`;
}

const stopJob = (id) => attempt(() => api.stopDockerJob(id));

// ---------------- Docker itself ----------------

// Guide is the written way to install Docker on this computer.
function Guide({ guide, onClose }) {
  return html`<${Dialog} open title=${`Install Docker on ${guide.system}`} onClose=${onClose}>
    <div class="flex flex-col gap-5 text-sm">
      ${guide.sections.map((s) => html`<div key=${s.title} class="flex flex-col gap-2">
        <h3 class="font-medium">${s.title}</h3>
        ${s.text && html`<p class="text-muted">${s.text}</p>`}
        <${CommandsBlock} commands=${s.commands} />
        ${s.linkUrl && html`<div><${ExternalLink} href=${s.linkUrl} class="text-accent hover:underline">${s.linkText}</${ExternalLink}></div>`}
      </div>`)}
    </div>
  </${Dialog}>`;
}

const SETUP_VERB = { install: 'Install Docker', start: 'Start Docker', join: 'Give access', linux: 'Switch to Linux containers' };
const SETUP_DOING = { install: 'Installing Docker', start: 'Starting Docker', join: 'Giving access', linux: 'Switching' };

// SetupDialog says what one click will do, before it does it. Terms are
// the owner's to accept, so their box starts empty.
function SetupDialog({ offer, onClose, onStart }) {
  const [accepted, setAccepted] = useState(false);
  const [busy, setBusy] = useState(false);
  const start = async () => {
    setBusy(true);
    await onStart(accepted);
    setBusy(false);
  };
  return html`<${Dialog} open title=${SETUP_VERB[offer.action]} onClose=${onClose} footer=${html`
    <${Button} onClick=${onClose}>Cancel</${Button}>
    <${Button} kind="primary" busy=${busy} disabled=${!!offer.terms && !accepted} onClick=${start}>${SETUP_VERB[offer.action]}</${Button}>`}>
    <div class="flex flex-col gap-4 text-sm">
      ${offer.steps?.length > 0 && html`<ol class="list-decimal ps-5 flex flex-col gap-1">${offer.steps.map((x) => html`<li key=${x}>${x}</li>`)}</ol>`}
      ${offer.notes?.length > 0 && html`<ul class="flex flex-col gap-2 text-muted">${offer.notes.map((x) => html`<li key=${x} class="flex gap-2"><${Icon} name="info" size=${14} class="mt-0.5 shrink-0 text-faint" /><span>${x}</span></li>`)}</ul>`}
      ${offer.terms && html`<div class="rounded-lg border border-line px-3 py-2.5 flex flex-col gap-2">
        <p class="text-muted">${offer.terms.text} <${ExternalLink} href=${offer.terms.url} class="text-accent hover:underline">Read the terms</${ExternalLink}></p>
        <${Checkbox} checked=${accepted} onChange=${setAccepted}>I accept Docker Desktop’s terms</${Checkbox}>
      </div>`}
      <${Disclosure} label="The same by hand"><div class="pt-2"><${CommandsBlock} commands=${offer.commands} /></div></${Disclosure}>
    </div>
  </${Dialog}>`;
}

// SetupCard stands where Docker's card is until it works: what is missing,
// and the one button that fixes it.
function SetupCard({ data, onGuide }) {
  const [asking, setAsking] = useState(false);
  const { setup: offer, job } = data;
  const running = jobRunning(job);
  const waiting = job?.code === 'docker_restart_computer' || job?.code === 'docker_restart_session';
  const start = async (acceptTerms) => {
    const started = await attempt(() => api.setupDocker(offer.action, acceptTerms));
    if (started && state.docker.data) { state.docker.data = { ...state.docker.data, job: started }; emit(); }
    if (started) setAsking(false);
  };
  return html`<div class="rounded-xl border border-line bg-panel px-4 py-4 flex flex-col gap-3">
    <div class="flex items-start gap-3">
      <span class="shrink-0 size-9 inline-flex items-center justify-center rounded-lg bg-warn/10 text-warn"><${Icon} name="box" size=${18} /></span>
      <div class="flex-1 min-w-0">
        <div class="font-medium">${running ? SETUP_DOING[offer?.action] || 'Setting up Docker' : waiting ? 'Almost there' : offer?.title}</div>
        ${!running && !waiting && html`<div class="text-sm text-muted mt-0.5 break-words">${offer?.text}</div>`}
        ${waiting && html`<div role="status" class="text-sm text-muted mt-0.5">${job.error}</div>`}
      </div>
    </div>
    ${!waiting && html`<${JobView} job=${job} doing="Working" onStop=${() => stopJob('setup')} />`}
    ${!running && !waiting && html`<div class="flex flex-wrap items-center gap-2">
      ${offer?.canRun && html`<${Button} kind="primary" onClick=${() => setAsking(true)}>${job?.phase === 'failed' ? 'Try again' : SETUP_VERB[offer.action]}</${Button}>`}
      <${Button} kind=${offer?.canRun ? 'ghost' : 'primary'} onClick=${onGuide}>Installation guide</${Button}>
    </div>`}
    ${!running && !waiting && !offer?.canRun && offer?.commands?.length > 0 && html`<${CommandsBlock} commands=${offer.commands} />`}
    ${asking && html`<${SetupDialog} offer=${offer} onClose=${() => setAsking(false)} onStart=${start} />`}
  </div>`;
}

// limitsText names what this Docker does not hold containers to.
function limitsText(limits) {
  const off = [!limits.memory && 'memory', !limits.cpu && 'processor'].filter(Boolean);
  return off.length ? `This Docker does not enforce ${off.join(' and ')} limits, so a container can use all there is.` : '';
}

// EndpointPicker chooses which of this computer's Dockers new containers go
// to.
function EndpointPicker({ data, onData }) {
  const known = [...data.choices];
  if (data.chosen && !known.some((c) => c.id === data.chosen)) known.push({ id: data.chosen, name: data.chosen, host: data.chosen });
  const [busy, setBusy] = useState(false);
  const choose = async (id) => {
    setBusy(true);
    const next = await attempt(() => api.chooseDocker(id));
    setBusy(false);
    if (next) onData(next);
  };
  const auto = data.chosen ? 'Same as the docker command' : `Same as the docker command (${data.endpoint.name || data.endpoint.host})`;
  return html`<div class="flex flex-col gap-2 w-full sm:w-72">
    <${Select} label="Which Docker" value=${data.chosen} disabled=${busy} onChange=${choose}
      options=${[{ value: '', text: auto }, ...known.map((c) => ({ value: c.id, text: c.name === c.host ? c.host : `${c.name} (${c.host})` }))]} />
  </div>`;
}

const GROUP_NOTE = 'You use this Docker through the docker group, which is as good as root on this computer: any program you run, a thread outside a container included, can become root through it. Rootless Docker does not have this risk.';

function DockerCard({ data, onData, onGuide }) {
  const where = data.remote ? 'On another computer: containers run there' : data.rootless ? 'Rootless: it runs as you' : 'On this computer';
  const limits = limitsText(data.limits);
  const notes = [
    data.needsLogin && { key: 'login', tone: 'text-warn', text: html`Containers with internet cannot start yet: programs in them could use NusaShell itself on this computer. <a class="text-accent hover:underline" href="#/settings/server">Ask for a login always</a>, or turn off internet in the template.` },
    data.group && { key: 'group', tone: 'text-warn', text: html`${GROUP_NOTE} <button type="button" class="text-accent hover:underline" onClick=${onGuide}>How to set it up</button>` },
    limits && { key: 'limits', tone: 'text-muted', text: limits },
  ].filter(Boolean);
  return html`<${Card}>
    <div class="flex items-center gap-3 px-4 py-3.5">
      <span class="shrink-0 size-9 inline-flex items-center justify-center rounded-lg bg-[color-mix(in_srgb,var(--accent)_14%,transparent)] text-accent"><${Icon} name="box" size=${18} /></span>
      <div class="flex-1 min-w-0">
        <div class="flex items-center gap-2"><span class="font-medium truncate">${[data.product || 'Docker', data.version].filter(Boolean).join(' ')}</span><${Badge} text="Ready" tone="text-ok" /></div>
        <div class="text-xs text-muted mt-0.5">${where}</div>
      </div>
      <${Button} kind="ghost" onClick=${onGuide}>Installation guide</${Button}>
    </div>
    <${Row} title="Which Docker" desc="Where new containers are made. Those that exist stay where they are."><${EndpointPicker} data=${data} onData=${onData} /></${Row}>
    ${notes.length > 0 && html`<div class="px-4 py-3 flex flex-col gap-2">${notes.map((n) => html`<p key=${n.key} class=${cx('text-xs flex gap-2', n.tone)}>
      <${Icon} name=${n.tone === 'text-warn' ? 'alert' : 'info'} size=${14} class="mt-px shrink-0" /><span class="text-muted">${n.text}</span></p>`)}</div>`}
  </${Card}>`;
}

// ---------------- templates ----------------

const envText = (env) => Object.entries(env || {}).map(([k, v]) => `${k}=${v}`).join('\n');
// parseEnv answers the variables, or the first line that is none.
export function parseEnv(text) {
  const env = {};
  for (const line of text.split('\n')) {
    if (!line.trim()) continue;
    const at = line.indexOf('=');
    if (at < 1) return { error: `“${line.trim()}” is not NAME=value.` };
    env[line.slice(0, at).trim()] = line.slice(at + 1);
  }
  return { env };
}

// idleChoices are how long an unused container runs on; an imported
// template's own number joins them.
const IDLE = [{ value: '0', text: 'After 30 minutes' }, { value: '120', text: 'After 2 hours' }, { value: '480', text: 'After 8 hours' }, { value: '-1', text: 'Never' }];
const idleChoices = (now) => (IDLE.some((x) => x.value === String(now)) ? IDLE : [{ value: String(now), text: `After ${now} minutes` }, ...IDLE]);

// TemplateDialog creates or edits a template. start is the form's first
// content: an existing template, a starter, or an imported file.
function TemplateDialog({ base, start, onClose, onSaved }) {
  const hosts = state.dockerHosts.items;
  const s = start.settings;
  const [f, setF] = useState(() => ({
    name: start.name, from: start.image ? 'image' : 'dockerfile', dockerfile: start.dockerfile || '', image: start.image || '',
    folder: s.folder, memory: String((s.memoryMb || 0) / 1024), cpus: String(s.cpus || 0), internet: s.internet, setup: s.setup || '',
    env: envText(s.env), idle: s.idleMinutes || 0, hostId: start.hostId || '',
    secrets: (s.secrets || []).map((name) => ({ name, value: '', kept: !!base })),
  }));
  const [version, setVersion] = useState(base?.updatedAt);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const set = (patch) => setF((x) => ({ ...x, ...patch }));
  const setSecret = (i, patch) => set({ secrets: f.secrets.map((x, at) => (at === i ? { ...x, ...patch } : x)) });
  const ready = f.name.trim() && (f.from === 'image' ? f.image.trim() : f.dockerfile.trim());

  const save = async (e) => {
    e.preventDefault();
    if (busy || !ready) return;
    const { env, error: bad } = parseEnv(f.env);
    const number = (v) => Number(String(v).replace(',', '.').trim() || 0);
    if (bad) { setError(bad); return; }
    if ([f.memory, f.cpus].some((v) => !(number(v) >= 0))) { setError('Memory and processors are numbers.'); return; }
    const secrets = f.secrets.filter((x) => x.name.trim());
    const body = {
      name: f.name.trim(), hostId: f.hostId, dockerfile: f.from === 'dockerfile' ? f.dockerfile : '', image: f.from === 'image' ? f.image.trim() : '',
      settings: { folder: f.folder.trim(), memoryMb: Math.round(number(f.memory) * 1024), cpus: number(f.cpus), internet: f.internet, setup: f.setup.trim(),
        env, secrets: secrets.map((x) => x.name.trim()), idleMinutes: f.idle },
      secretValues: Object.fromEntries(secrets.filter((x) => x.value).map((x) => [x.name.trim(), x.value])),
      ...(base ? { updatedAt: version } : {}),
    };
    setBusy(true);
    setError('');
    try {
      const saved = base ? await api.updateDockerTemplate(base.id, body) : await api.createDockerTemplate(body);
      onSaved(saved);
    } catch (err) {
      if (err.status === 409 && base) {
        await loadDockerTemplates({ quiet: true });
        setVersion(state.dockerTemplates.items.find((t) => t.id === base.id)?.updatedAt);
        setError('This template changed elsewhere. Your edits are kept. Save again to overwrite it.');
      } else setError(errorText(err));
      setBusy(false);
    }
  };

  return html`<${Dialog} open size="wide" title=${base ? `Edit ${base.name}` : 'New template'} onClose=${() => !busy && onClose()} footer=${html`
      <${Button} onClick=${onClose} disabled=${busy}>Cancel</${Button}>
      <${Button} kind="primary" type="submit" form="docker-template-form" busy=${busy} disabled=${!ready}>${base ? 'Save and build' : 'Create and build'}</${Button}>`}>
    <form id="docker-template-form" noValidate onSubmit=${save} class="flex flex-col gap-4">
      <div class="grid sm:grid-cols-2 gap-4">
        <${Field} label="Name" id="dt-name"><${TextInput} id="dt-name" value=${f.name} maxLength=${60} placeholder="e.g. Web shop" onInput=${(e) => set({ name: e.target.value })} /></${Field}>
        <${Field} label="Made from"><${Select} label="Made from" value=${f.from} onChange=${(from) => set({ from })}
          options=${[{ value: 'dockerfile', text: 'A Dockerfile' }, { value: 'image', text: 'A ready image' }]} /></${Field}>
      </div>
      ${f.from === 'dockerfile'
        ? html`<${Field} label="Dockerfile" id="dt-file" hint="COPY and ADD find no files here: a container gets nothing from this computer. Fetch with RUN instead.">
            <${TextArea} id="dt-file" rows=${14} class="font-mono !text-xs" value=${f.dockerfile} spellcheck="false" autocapitalize="off" autocomplete="off" wrap="off"
              placeholder=${'FROM ubuntu:26.04\nRUN apt-get update && apt-get install -y git'} onInput=${(e) => set({ dockerfile: e.target.value })} /></${Field}>`
        : html`<${Field} label="Image" id="dt-image" hint="From Docker Hub, or from a registry of your own. A private one wants a sign-in under Registries.">
            <${TextInput} id="dt-image" value=${f.image} placeholder="registry.example.com/team/app:1.2" spellcheck="false" autocapitalize="off" onInput=${(e) => set({ image: e.target.value })} /></${Field}>`}
      ${hosts.length > 0 && html`<${Field} label="Runs on" hint="Where it is built, and where its containers run."><${Select} label="Runs on" value=${f.hostId} onChange=${(hostId) => set({ hostId })}
        options=${[{ value: '', text: 'This computer' }, ...hosts.map((h) => ({ value: h.id, text: h.name }))]} /></${Field}>`}
      <label class="flex items-center gap-4 cursor-pointer">
        <span class="flex-1 min-w-0"><span class="block text-sm font-medium">Internet</span>
          <span class="block text-xs text-muted mt-0.5">Needed to install programs and clone projects. Off, nothing in the container can be sent out.</span></span>
        <${Toggle} label="Internet" checked=${f.internet} onChange=${(internet) => set({ internet })} />
      </label>
      <${Disclosure} label="More settings">
        <div class="pt-3 flex flex-col gap-4">
          <div class="grid sm:grid-cols-3 gap-4">
            <${Field} label="Memory, GB" id="dt-memory" hint="0 is no limit."><${TextInput} id="dt-memory" inputmode="decimal" value=${f.memory} onInput=${(e) => set({ memory: e.target.value })} /></${Field}>
            <${Field} label="Processors" id="dt-cpus" hint="0 is no limit."><${TextInput} id="dt-cpus" inputmode="decimal" value=${f.cpus} onInput=${(e) => set({ cpus: e.target.value })} /></${Field}>
            <${Field} label="Stop when unused"><${Select} label="Stop when unused" value=${String(f.idle)} onChange=${(idle) => set({ idle: Number(idle) })} options=${idleChoices(f.idle)} /></${Field}>
          </div>
          <${Field} label="Folder" id="dt-folder" hint="Where threads work. Its files are kept when the container is made again."><${TextInput} id="dt-folder" value=${f.folder} placeholder="/workspace" onInput=${(e) => set({ folder: e.target.value })} /></${Field}>
          <${Field} label="Setup command" id="dt-setup" hint="Runs once in each new container, before a thread works in it."><${TextArea} id="dt-setup" rows=${2} class="font-mono !text-xs" spellcheck="false" value=${f.setup} placeholder="git clone https://github.com/you/project ." onInput=${(e) => set({ setup: e.target.value })} /></${Field}>
          <${Field} label="Variables" id="dt-env" hint="NAME=value, one on each line."><${TextArea} id="dt-env" rows=${3} class="font-mono !text-xs" spellcheck="false" value=${f.env} placeholder="APP_ENV=test" onInput=${(e) => set({ env: e.target.value })} /></${Field}>
          <div class="flex flex-col gap-2 text-sm">
            <span class="text-muted">Secrets</span>
            <span class="text-xs text-faint -mt-1">Stored encrypted and given to commands as variables. Programs in the container can read them, so give only what this work needs.</span>
            ${f.secrets.map((x, i) => html`<div key=${i} class="flex flex-wrap sm:flex-nowrap gap-2">
              <${TextInput} aria-label="Secret’s name" class="font-mono" value=${x.name} disabled=${x.kept} placeholder="NPM_TOKEN" onInput=${(e) => setSecret(i, { name: e.target.value })} />
              <${TextInput} aria-label="Secret’s value" type="password" autocomplete="new-password" value=${x.value} placeholder=${x.kept ? 'Saved. Type to replace it.' : 'Value'} onInput=${(e) => setSecret(i, { value: e.target.value })} />
              <button type="button" class=${rowButton} onClick=${() => set({ secrets: f.secrets.filter((_, at) => at !== i) })}>Remove</button>
            </div>`)}
            <div><${Button} onClick=${() => set({ secrets: [...f.secrets, { name: '', value: '', kept: false }] })}><${Icon} name="plus" size=${13} /> Add secret</${Button}></div>
          </div>
        </div>
      </${Disclosure}>
      ${base && html`<p class="text-xs text-faint">Containers that exist keep what they were made with.</p>`}
      ${error && html`<p role="alert" class="text-sm text-bad">${error}</p>`}
    </form>
  </${Dialog}>`;
}

// StarterDialog offers something to begin from.
function StarterDialog({ starters, onPick, onClose }) {
  const blank = { name: '', dockerfile: '', image: '', settings: starters[0]?.template.settings };
  return html`<${Dialog} open title="New template" onClose=${onClose}>
    <div class="flex flex-col gap-2">
      <p class="text-sm text-muted">Start from one of these. You can change everything in the next step.</p>
      ${[...starters, { id: 'blank', name: 'Empty', description: 'Your own Dockerfile, or an image from a registry', template: blank }].map((x) => html`<button key=${x.id} type="button" onClick=${() => onPick(x.template)}
        class="text-left rounded-lg border border-line px-3 py-2.5 hover:bg-hover">
        <span class="block text-sm font-medium">${x.name}</span><span class="block text-xs text-muted mt-0.5">${x.description}</span></button>`)}
    </div>
  </${Dialog}>`;
}

const fromText = (t) => (t.image ? t.image : (/^\s*FROM\s+(?:--\S+\s+)*(\S+)/im.exec(t.dockerfile)?.[1] || 'Dockerfile'));

function TemplateRow({ t, size, dockerReady, onEdit }) {
  const st = templateState(t);
  const host = t.hostId ? state.dockerHosts.items.find((h) => h.id === t.hostId)?.name || 'another host' : '';
  const running = jobRunning(t.job);
  const remove = async () => {
    if (!await askConfirm({ title: `Delete ${t.name}?`, body: 'Its Dockerfile, settings, and secrets are deleted. Containers made from it stay.', confirm: 'Delete', danger: true })) return;
    if (await attempt(async () => { await api.deleteDockerTemplate(t.id); return true; })) {
      state.dockerTemplates.items = state.dockerTemplates.items.filter((x) => x.id !== t.id);
      emit();
    }
  };
  const build = async () => {
    const job = await attempt(() => api.buildDockerTemplate(t.id));
    if (job) { state.dockerTemplates.items = state.dockerTemplates.items.map((x) => (x.id === t.id ? { ...x, job } : x)); emit(); }
  };
  const failed = t.job?.phase === 'failed' ? t.job : t.error ? { phase: 'failed', error: t.error } : null;
  return html`<div class="rounded-xl border border-line bg-panel px-3.5 py-3 flex flex-col gap-2">
    <div class="flex flex-wrap items-start gap-x-3 gap-y-2 min-w-0">
      <span class="shrink-0 size-9 inline-flex items-center justify-center rounded-lg bg-raised text-muted"><${Icon} name="layers" size=${18} /></span>
      <span class="flex-1 min-w-0 basis-40">
        <span class="flex items-center gap-2 min-w-0"><span class="font-medium truncate">${t.name}</span><${Badge} ...${st} /></span>
        <span class="block text-xs text-muted truncate mt-0.5"><span class="font-mono">${fromText(t)}</span>${size ? ` · ${formatBytes(size)}` : ''}${host ? ` · on ${host}` : ''}${t.settings.internet ? '' : ' · no internet'}${t.state !== 'not_built' && !t.git ? ' · without Git' : ''}</span>
      </span>
      <span class="flex items-center gap-0.5 shrink-0 max-sm:order-3 max-sm:basis-full max-sm:ps-12" data-act>
        <button type="button" class=${rowButton} disabled=${running || !(dockerReady || t.hostId)} onClick=${build}>${t.state === 'not_built' || failed ? 'Build' : 'Rebuild'}</button>
        <button type="button" class=${rowButton} onClick=${onEdit}>Edit</button>
        <a class=${cx(rowButton, 'inline-flex items-center')} href=${api.dockerTemplateFile(t.id)} download>Export</a>
        <button type="button" class=${cx(rowButton, 'hover:text-bad')} onClick=${remove}>Delete</button>
      </span>
    </div>
    <${JobView} job=${running ? t.job : failed} doing="Building" onStop=${() => stopJob(t.id)} />
    ${failed?.code === 'docker_sign_in' || (failed && t.code === 'docker_sign_in') ? html`<p class="text-xs text-muted">A private image wants a sign-in under Registries below.</p>` : null}
  </div>`;
}

// List shows rows plainly while they are few, windowed with a search when
// they are not.
function List({ items, label, render, height, match }) {
  const [query, setQuery] = useState('');
  const shown = query.trim() ? items.filter((x) => searchMatches(match(x), query)) : items;
  return html`<div>
    ${items.length > 8 && html`<div class="mb-3"><${TextInput} value=${query} placeholder=${`Search ${label}`} aria-label=${`Search ${label}`} onInput=${(e) => setQuery(e.target.value)} /></div>`}
    ${!shown.length && html`<div class="px-3 py-6 text-sm text-faint text-center">Nothing matches “${query.trim()}”.</div>`}
    ${shown.length > 0 && (items.length > 8
      ? html`<div class="h-[min(62dvh,540px)] min-h-48"><${WindowedList} items=${shown} keyOf=${(x) => x.id} renderRow=${render} height="100%" estimateRowHeight=${height} isSelectable=${() => false} ariaLabel=${label} /></div>`
      : html`<div class="flex flex-col gap-2">${shown.map(render)}</div>`)}
  </div>`;
}

const Waiting = ({ rows = 2 }) => html`<div class="flex flex-col gap-2">${Array.from({ length: rows }, (_, i) => html`<div key=${i} class="skeleton h-[72px] rounded-xl"></div>`)}</div>`;

function Templates({ dockerReady, sizes }) {
  const list = state.dockerTemplates;
  const [dialog, setDialog] = useState(null); // { pick } or { base, start }
  const file = useRef();
  const saved = (t) => {
    setDialog(null);
    list.items = list.items.some((x) => x.id === t.id) ? list.items.map((x) => (x.id === t.id ? t : x)) : [...list.items, t];
    emit();
  };
  const read = async (e) => {
    const picked = e.target.files?.[0];
    e.target.value = '';
    if (!picked) return;
    if (picked.size > 1 << 20) { toast('A Dockerfile is a small text file. This one is over 1 MB.', 'error'); return; }
    const start = await attempt(async () => api.importDockerTemplate(picked.name, await picked.text()));
    if (start) setDialog({ start });
  };
  const add = html`<${Button} onClick=${() => file.current.click()}>Import</${Button}>
    <${Button} kind="primary" disabled=${list.status !== 'ready'} onClick=${() => setDialog({ pick: true })}><${Icon} name="plus" size=${14} /> New template</${Button}>`;
  return html`<${Section} title="Templates" desc="What a container is made of. NusaShell keeps the Dockerfile; you can edit, export, and import it." action=${list.items.length ? add : null}>
    <input ref=${file} type="file" class="hidden" aria-label="Import a template" onChange=${read} />
    ${list.status === 'loading' && !list.items.length && html`<${Waiting} />`}
    ${list.status === 'error' && html`<${ErrorBlock} title="Could not load templates" message=${list.error} onRetry=${loadDockerTemplates} />`}
    ${list.status === 'ready' && !list.items.length && html`<${EmptyState} icon="layers" title="No templates yet" desc="Start from a ready one such as Node.js or Python, or bring your own Dockerfile." action=${add} />`}
    ${list.items.length > 0 && html`<${List} items=${list.items} label="templates" height=${72} match=${(t) => `${t.name} ${fromText(t)}`}
      render=${(t) => html`<${TemplateRow} key=${t.id} t=${t} size=${sizes?.[t.id]} dockerReady=${dockerReady} onEdit=${() => setDialog({ base: t, start: t })} />`} />`}
    ${dialog?.pick && html`<${StarterDialog} starters=${list.starters} onClose=${() => setDialog(null)} onPick=${(start) => setDialog({ start })} />`}
    ${dialog?.start && html`<${TemplateDialog} base=${dialog.base} start=${dialog.start} onClose=${() => setDialog(null)} onSaved=${saved} />`}
  </${Section}>`;
}

// ---------------- containers ----------------

// Ports lists what programs in a container listen on. An open one is
// reached at this computer's own address, by nobody else.
function Ports({ c }) {
  const [st, setSt] = useState({ status: 'loading', items: [] });
  const [typed, setTyped] = useState('');
  const [busy, setBusy] = useState(0);
  const read = () => api.dockerPorts(c.id).then((r) => setSt({ status: 'ready', items: r.items || [] }), (e) => setSt((x) => (x.status === 'ready' ? x : { status: 'error', items: [], error: errorText(e) })));
  // A program starts listening without a word to NusaShell.
  useEffect(() => { void read(); const t = setInterval(() => { if (!document.hidden) void read(); }, 5000); return () => clearInterval(t); }, [c.id]);
  useFreshness(['docker-container'], read);
  const act = async (port, fn) => { setBusy(port); await attempt(fn); setBusy(0); await read(); };
  return html`<div class="pt-2 flex flex-col gap-2 text-xs">
    ${st.status === 'loading' && html`<div class="skeleton h-7 rounded-md"></div>`}
    ${st.status === 'error' && html`<p role="alert" class="text-bad">${st.error}</p>`}
    ${st.status === 'ready' && !st.items.length && html`<p class="text-muted">Nothing listens in this container now.</p>`}
    ${st.items.map((p) => html`<div key=${p.port} class="flex items-center gap-3 rounded-md bg-raised px-2.5 py-1.5">
      <span class="font-mono">${p.port}</span>
      <span class="flex-1 min-w-0 truncate">${p.local ? html`<a class="text-accent hover:underline" href=${`http://127.0.0.1:${p.local}`} target="_blank" rel="noopener noreferrer">127.0.0.1:${p.local}</a>` : html`<span class="text-faint">Not reachable from here</span>`}</span>
      <${Button} kind="ghost" class="!h-7 !px-2 !text-xs" busy=${busy === p.port} onClick=${() => act(p.port, () => (p.local ? api.closeDockerPort(c.id, p.port) : api.openDockerPort(c.id, p.port)))}>${p.local ? 'Close' : 'Open'}</${Button}>
    </div>`)}
    <form class="flex gap-2 max-w-56" onSubmit=${(e) => { e.preventDefault(); const n = Number(typed); if (n > 0 && n < 65536) { setTyped(''); void act(n, () => api.openDockerPort(c.id, n)); } }}>
      <${TextInput} dense aria-label="Port to open" inputmode="numeric" placeholder="Another port" value=${typed} onInput=${(e) => setTyped(e.target.value.replace(/\D/g, ''))} />
      <${Button} type="submit" class="!h-7 !text-xs" disabled=${!typed}>Open</${Button}>
    </form>
  </div>`;
}

function ContainerRow({ c, size }) {
  const st = containerState(c);
  const [renaming, setRenaming] = useState(null);
  const [busy, setBusy] = useState('');
  const run = async (what, fn) => { setBusy(what); const out = await attempt(fn); setBusy(''); return out; };
  const stop = async () => { const next = await run('stop', () => api.stopDockerContainer(c.id)); if (next) putContainer(next); };
  const rename = async (e) => {
    e.preventDefault();
    const name = renaming.trim();
    if (!name || name === c.name) { setRenaming(null); return; }
    const next = await run('rename', () => api.renameDockerContainer(c.id, name));
    if (next) { putContainer(next); setRenaming(null); }
  };
  const remove = async (forget = false) => {
    const threads = c.threads.length;
    const where = forget
      ? { title: `Take ${c.name} off the list?`, body: 'Its Docker does not answer, so the container and its files stay there and NusaShell forgets them.', confirm: 'Forget it' }
      : { title: `Delete ${c.name}?`, body: `The container and every file in it are deleted for good.${threads ? ` ${threads === 1 ? 'The thread' : `The ${threads} threads`} in it stay, and need another place to work.` : ''}`, confirm: 'Delete' };
    if (!await askConfirm({ ...where, danger: true })) return;
    setBusy('delete');
    try {
      await api.deleteDockerContainer(c.id, forget);
      state.dockerContainers.items = state.dockerContainers.items.filter((x) => x.id !== c.id);
      emit();
    } catch (e) {
      if (e?.code === 'docker_unavailable' && !forget) { setBusy(''); void remove(true); return; }
      toast(errorText(e), 'error');
    }
    setBusy('');
  };
  const made = c.state !== 'new' && c.state !== 'missing';
  return html`<div class="rounded-xl border border-line bg-panel px-3.5 py-3 flex flex-col gap-2">
    <div class="flex flex-wrap items-start gap-x-3 gap-y-2 min-w-0">
      <span class="shrink-0 size-9 inline-flex items-center justify-center rounded-lg bg-[color-mix(in_srgb,var(--accent)_14%,transparent)] text-accent"><${Icon} name="box" size=${18} /></span>
      <span class="flex-1 min-w-0 basis-40">
        ${renaming === null
          ? html`<span class="flex items-center gap-2 min-w-0"><span class="font-medium truncate">${c.name}</span><${Badge} ...${st} /></span>`
          : html`<form class="flex gap-2" onSubmit=${rename}><${TextInput} dense autofocus aria-label="Container’s name" maxLength=${80} value=${renaming} onInput=${(e) => setRenaming(e.target.value)} onKeyDown=${(e) => { if (e.key === 'Escape') setRenaming(null); }} /><${Button} type="submit" class="!h-7 !text-xs" busy=${busy === 'rename'}>Save</${Button}></form>`}
        <span class="block text-xs text-muted truncate mt-0.5">${c.templateName || 'Its template was deleted'}${size ? ` · ${formatBytes(size)}` : ''} · used ${relTime(c.usedAt)}${c.host ? ` · on ${c.host}` : ''}</span>
      </span>
      <span class="flex items-center gap-0.5 shrink-0 max-sm:order-3 max-sm:basis-full max-sm:ps-12" data-act>
        ${c.state === 'running' && html`<button type="button" class=${rowButton} disabled=${!!busy} onClick=${stop}>${busy === 'stop' ? 'Stopping…' : 'Stop'}</button>`}
        <button type="button" class=${rowButton} onClick=${() => setRenaming(renaming === null ? c.name : null)}>Rename</button>
        ${made && html`<a class=${cx(rowButton, 'inline-flex items-center')} href=${api.dockerContainerFiles(c.id)} download>Download files</a>`}
        <button type="button" class=${cx(rowButton, 'hover:text-bad')} disabled=${!!busy} onClick=${() => remove()}>${busy === 'delete' ? 'Deleting…' : 'Delete'}</button>
      </span>
    </div>
    ${c.setup === 'running' && html`<div role="status" class="text-xs text-muted inline-flex items-center gap-2"><${Spinner} size=${12} /> Its setup command is running…</div>`}
    ${c.setup === 'failed' && html`<div class="text-xs flex flex-col gap-1"><div class="flex items-center gap-3"><span role="alert" class="flex-1 text-bad">Its setup command failed.</span>
      <button type="button" class=${rowButton} onClick=${async () => { const next = await run('setup', () => api.setupDockerContainer(c.id)); if (next) putContainer(next); }}>Run it again</button></div>
      ${c.setupLog && html`<${Disclosure} label="Details"><${JobLog} text=${c.setupLog} /></${Disclosure}>`}</div>`}
    ${c.threads.length > 0 && html`<div class="text-xs text-muted flex flex-wrap gap-x-3 gap-y-1"><span class="text-faint">Threads</span>
      ${c.threads.slice(0, 6).map((t) => html`<a key=${t.id} href=${`#/c/${t.id}`} class="text-accent hover:underline truncate max-w-56">${t.title || 'New thread'}</a>`)}
      ${c.threads.length > 6 && html`<span>and ${c.threads.length - 6} more</span>`}</div>`}
    ${c.state === 'running' && html`<${Disclosure} label=${c.ports.length ? `Ports (${c.ports.length} open)` : 'Ports'}><${Ports} c=${c} /></${Disclosure}>`}
  </div>`;
}

function Containers({ sizes }) {
  const list = state.dockerContainers;
  return html`<${Section} title="Containers" desc=${`One for each place threads work in. Pick a template under “Runs on” in a thread to make one. ${CONTAINER_NOTE}`}>
    ${list.status === 'loading' && !list.items.length && html`<${Waiting} />`}
    ${list.status === 'error' && html`<${ErrorBlock} title="Could not load containers" message=${list.error} onRetry=${loadDockerContainers} />`}
    ${list.status === 'ready' && !list.items.length && html`<${EmptyState} icon="box" title="No containers yet" desc="They stop by themselves when nobody uses them. Only you delete one." />`}
    ${list.items.length > 0 && html`<${List} items=${list.items} label="containers" height=${88} match=${(c) => `${c.name} ${c.templateName || ''} ${c.threads.map((t) => t.title).join(' ')}`}
      render=${(c) => html`<${ContainerRow} key=${c.id} c=${c} size=${sizes?.[c.id]} />`} />`}
  </${Section}>`;
}

// ---------------- registries ----------------

function RegistryDialog({ onClose, onSaved }) {
  const [f, setF] = useState({ host: '', username: '', password: '' });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const save = async (e) => {
    e.preventDefault();
    setBusy(true);
    setError('');
    try { onSaved((await api.signInDockerRegistry({ ...f, host: f.host.trim() || 'docker.io', username: f.username.trim() })).items || []); } catch (err) { setError(errorText(err)); setBusy(false); }
  };
  return html`<${Dialog} open title="Sign in to a registry" onClose=${() => !busy && onClose()} footer=${html`
    <${Button} onClick=${onClose} disabled=${busy}>Cancel</${Button}>
    <${Button} kind="primary" type="submit" form="docker-registry-form" busy=${busy} disabled=${!f.username.trim() || !f.password}>Sign in</${Button}>`}>
    <form id="docker-registry-form" noValidate onSubmit=${save} class="flex flex-col gap-4">
      <${Field} label="Registry" id="dr-host" hint="Empty is Docker Hub."><${TextInput} id="dr-host" value=${f.host} placeholder="registry.example.com" spellcheck="false" autocapitalize="off" onInput=${(e) => setF({ ...f, host: e.target.value })} /></${Field}>
      <${Field} label="User" id="dr-user"><${TextInput} id="dr-user" value=${f.username} autocomplete="off" autocapitalize="off" onInput=${(e) => setF({ ...f, username: e.target.value })} /></${Field}>
      <${Field} label="Password or access token" id="dr-password" hint="Docker keeps it where it keeps its own sign-ins. NusaShell keeps no copy, and containers never get it."><${TextInput} id="dr-password" type="password" autocomplete="new-password" value=${f.password} onInput=${(e) => setF({ ...f, password: e.target.value })} /></${Field}>
      ${error && html`<p role="alert" class="text-sm text-bad break-words">${error}</p>`}
    </form>
  </${Dialog}>`;
}

function Registries({ dockerReady }) {
  const [st, setSt] = useState({ status: 'loading', items: [] });
  const [adding, setAdding] = useState(false);
  const read = () => api.dockerRegistries().then((r) => setSt({ status: 'ready', items: r.items || [] }), (e) => setSt({ status: 'error', items: [], error: errorText(e) }));
  useEffect(() => { if (dockerReady) void read(); }, [dockerReady]);
  const out = async (host) => {
    if (!await askConfirm({ title: `Sign out of ${host}?`, body: 'The docker command on this computer is signed out too. Images that are here already keep working.', confirm: 'Sign out' })) return;
    if (await attempt(async () => { await api.signOutDockerRegistry(host); return true; })) await read();
  };
  return html`<${Section} title="Registries" desc="Where images come from. Public ones need no sign-in. A sign-in here serves every host." action=${html`<${Button} disabled=${!dockerReady} onClick=${() => setAdding(true)}>Sign in</${Button}>`}>
    ${!dockerReady ? html`<p class="text-sm text-faint">Docker has to work first.</p>`
      : st.status === 'loading' ? html`<${Waiting} rows=${1} />`
        : st.status === 'error' ? html`<${ErrorBlock} title="Could not read the sign-ins" message=${st.error} onRetry=${read} />`
          : !st.items.length ? html`<p class="text-sm text-faint">Not signed in anywhere.</p>`
            : html`<${Card}>${st.items.map((r) => html`<${Row} key=${r.host} inline title=${r.host} desc=${r.username ? `Signed in as ${r.username}` : 'Signed in'}><${Button} kind="ghost" onClick=${() => out(r.host)}>Sign out</${Button}></${Row}>`)}</${Card}>`}
    ${adding && html`<${RegistryDialog} onClose=${() => setAdding(false)} onSaved=${(items) => { setAdding(false); setSt({ status: 'ready', items }); }} />`}
  </${Section}>`;
}

// ---------------- the page ----------------

export function DockerMachines() {
  useStore();
  const docker = state.docker;
  const [guide, setGuide] = useState(false);
  const [usage, setUsage] = useState(null);
  // working: some Docker may hold containers, this computer's or another.
  const ready = docker.data?.state === 'ready';
  const working = ready || state.dockerHosts.items.length > 0;
  useEffect(() => { void loadDocker({ quiet: true }); void loadDockerHosts({ quiet: true }); void loadDockerTemplates({ quiet: true }); void loadDockerContainers({ quiet: true }); }, []);
  // Docker starts and stops, and containers with it, outside NusaShell.
  useEffect(() => {
    const t = setInterval(() => {
      if (document.hidden) return;
      void loadDocker({ quiet: true });
      if (working) void loadDockerContainers({ quiet: true });
    }, ready ? 10_000 : 4000);
    return () => clearInterval(t);
  }, [ready, working]);
  useEffect(() => {
    if (!working) return undefined;
    let live = true;
    api.dockerUsage().then((u) => { if (live) setUsage(u); }, () => {}); // sizes are an extra; rows do without
    return () => { live = false; };
  }, [working]);
  const setData = (data) => { docker.data = data; emit(); void loadDockerTemplates({ quiet: true }); void loadDockerContainers({ quiet: true }); };
  return html`<div>
    <${PageHeader} title="Docker machines" desc="Separate Linux computers inside this one, or on a server of yours. A thread in a container works on its own files and cannot touch yours." />
    <div class="flex flex-col gap-8">
      ${docker.status === 'loading' && !docker.data && html`<${Waiting} rows=${1} />`}
      ${docker.status === 'error' && !docker.data && html`<${ErrorBlock} title="Could not look at Docker" message=${docker.error} onRetry=${loadDocker} />`}
      ${docker.data && (ready
        ? html`<${DockerCard} data=${docker.data} onData=${setData} onGuide=${() => setGuide(true)} />`
        : html`<div class="flex flex-col gap-3"><${SetupCard} data=${docker.data} onGuide=${() => setGuide(true)} />
            ${(docker.data.chosen || docker.data.choices.length > 1) && html`<${Card}><${Row} title="Which Docker" desc="Another one on this computer may work already."><${EndpointPicker} data=${docker.data} onData=${setData} /></${Row}></${Card}>`}</div>`)}
      <${DockerHosts} />
      <${Templates} dockerReady=${ready} sizes=${usage?.templates} />
      <${Containers} sizes=${usage?.containers} />
      <${Registries} dockerReady=${working && docker.data?.state !== 'missing'} />
    </div>
    ${guide && docker.data && html`<${Guide} guide=${docker.data.guide} onClose=${() => setGuide(false)} />`}
  </div>`;
}
