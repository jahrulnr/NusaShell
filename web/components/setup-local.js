// The setup wizard's third way in: models that run on this computer. The
// owner sees what this computer is, ticks what to install, and presses one
// button; llama.cpp comes along by itself. The downloads belong to the
// server, so leaving this step loses nothing (lib/llama.js).
import { html, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { toast } from '../lib/store.js';
import { formatBytes } from '../lib/offline.js';
import { jobEnded, kindOf, loadLlama, machineText, modelJob, noteJob, runtimeJob, suggestions, versionName, activeVersion } from '../lib/llama.js';
import {
  LOCAL_CHAT_LABEL, LOCAL_CHAT_NONE, LOCAL_CHAT_NONE_NOTE, LOCAL_CONTINUE, LOCAL_HELPERS_LABEL, LOCAL_HELPERS_SUB,
  LOCAL_LABEL, LOCAL_NAME, LOCAL_NOTE, LOCAL_START, SAY_HELLO,
} from '../lib/setup.js';
import { Icon } from './icons.js';
import { Button, cx, Disclosure, ErrorBlock } from './ui.js';
import { boxCls, FitTag, installModel, JobProgress, ModelPage, stopJob, Tag } from './llama-parts.js';
import { useLlama } from './llama.js';

const Label = ({ children }) => html`<h2 class="text-xs font-medium text-muted px-1">${children}</h2>`;

// The helpers ticked from the start: small, and useful from the first thread.
const TICKED = ['embedding', 'rerank'];
const HELPERS = ['embedding', 'rerank', 'stt', 'tts', 'decision'];

// LocalSection is the offer on the first screen. A setup that was left
// halfway says so and goes on from there.
export function LocalSection({ onStart }) {
  const snap = useLlama();
  const d = snap.data;
  const begun = d && (d.models.length > 0 || d.jobs.some((j) => !jobEnded(j)));
  return html`<section class="flex flex-col gap-2">
    <${Label}>${LOCAL_LABEL}</${Label}>
    <div class=${boxCls}>
      <div class="flex items-center gap-3 px-3.5 py-3">
        <span class="size-9 shrink-0 rounded-lg bg-raised border border-line grid place-items-center text-muted"><${Icon} name="chip" size=${18} /></span>
        <span class="flex-1 min-w-0"><span class="block text-sm font-medium">${LOCAL_NAME}</span><span class="block text-xs text-muted">${LOCAL_NOTE}</span></span>
        <${Button} class="max-sm:h-10" onClick=${onStart}>${begun ? LOCAL_CONTINUE : LOCAL_START}</${Button}>
      </div>
    </div>
  </section>`;
}

const pickKey = (p) => p.repo + ' ' + p.quant;

// LocalStep chooses and then installs. onHello takes the chat model that is
// ready; onHelpers goes on without one.
export function LocalStep({ onHello, onHelpers, back, head }) {
  const snap = useLlama();
  const d = snap.data;
  const [chosen, setChosen] = useState(null); // the picks sent off, or null while choosing
  const begun = d && (d.models.length > 0 || d.jobs.some((j) => !jobEnded(j)));
  // Coming back to a setup already under way shows it, not the choices.
  const resumed = useRef(null);
  if (resumed.current === null && d) resumed.current = !!begun;
  if (snap.status === 'error') return html`<div class="flex flex-col gap-6">${head('choose')}${back()}<${ErrorBlock} title="Could not read this computer" message=${snap.error} onRetry=${loadLlama} /></div>`;
  if (!d) return html`<div class="flex flex-col gap-6" aria-busy="true">${head('choose')}${back()}<div class="skeleton h-40 rounded-xl"></div><div class="skeleton h-56 rounded-xl"></div></div>`;
  if (chosen || resumed.current) return html`<${Installing} snap=${snap} head=${head} back=${back} onHello=${onHello} onHelpers=${onHelpers}
    onMore=${() => { resumed.current = false; setChosen(null); }} />`;
  return html`<${Choose} d=${d} head=${head} back=${back} onInstall=${setChosen} />`;
}

function Choose({ d, head, back, onInstall }) {
  const chats = suggestions(d, 'llm');
  const best = chats.find((p) => p.recommended);
  const helpers = HELPERS.map((k) => suggestions(d, k).find((p) => p.recommended)).filter(Boolean);
  // Without a graphics card the first answer takes minutes, so a chat model
  // is there to choose and not chosen beforehand.
  const [chat, setChat] = useState(best && d.machine.graphics ? pickKey(best) : '');
  const [ticked, setTicked] = useState(() => new Set(helpers.filter((p) => TICKED.includes(p.kind)).map(pickKey)));
  const [busy, setBusy] = useState(false);
  const toggle = (p) => setTicked((x) => { const n = new Set(x); const k = pickKey(p); if (!n.delete(k)) n.add(k); return n; });
  const list = [...helpers.filter((p) => ticked.has(pickKey(p))), ...chats.filter((p) => pickKey(p) === chat)];
  const total = list.reduce((n, p) => n + p.sizeBytes, 0);
  const noRoom = d.machine.diskFreeBytes > 0 && total + 2 ** 30 > d.machine.diskFreeBytes;
  const install = async () => {
    setBusy(true);
    let sent = 0;
    // Small ones first: they are of use while the large one downloads.
    for (const p of list) if (await installModel({ repo: p.repo, quant: p.quant, kind: p.kind, use: true }, p.label)) sent++;
    setBusy(false);
    await loadLlama();
    if (sent) onInstall(list.map(pickKey));
  };
  const chatRow = (p) => html`<${Choice} key=${pickKey(p)} role="radio" checked=${chat === pickKey(p)} onPick=${() => setChat(pickKey(p))} p=${p} />`;
  const few = chats.slice(0, 2);
  return html`<div class="flex flex-col gap-6">
    ${head('choose')}
    ${back()}
    <p class="-mt-3 text-center text-sm text-muted"><span class="text-fg">This computer:</span> ${machineText(d.machine)}</p>
    <section class="flex flex-col gap-2">
      <${Label}>${LOCAL_CHAT_LABEL}</${Label}>
      <div class=${cx(boxCls, 'divide-y divide-line')} role="radiogroup" aria-label=${LOCAL_CHAT_LABEL}>
        ${few.map(chatRow)}
        <${Choice} role="radio" checked=${chat === ''} onPick=${() => setChat('')} title=${LOCAL_CHAT_NONE} note=${LOCAL_CHAT_NONE_NOTE} />
      </div>
      ${chats.length > few.length && html`<${Disclosure} label="Other chat models"><div class=${cx(boxCls, 'divide-y divide-line mt-2')} role="radiogroup" aria-label="Other chat models">${chats.slice(few.length).map(chatRow)}</div></${Disclosure}>`}
    </section>
    ${helpers.length > 0 && html`<section class="flex flex-col gap-2">
      <${Label}>${LOCAL_HELPERS_LABEL}</${Label}>
      <p class="px-1 -mt-1 text-xs text-muted">${LOCAL_HELPERS_SUB}</p>
      <div class=${cx(boxCls, 'divide-y divide-line')}>${helpers.map((p) => html`<${Choice} key=${pickKey(p)} role="checkbox" checked=${ticked.has(pickKey(p))} onPick=${() => toggle(p)} p=${p} helper />`)}</div>
    </section>`}
    <div class="flex flex-col items-center gap-2">
      <${Button} kind="primary" class="h-11 px-6 max-sm:h-12 max-sm:w-full" disabled=${!list.length || noRoom} busy=${busy} onClick=${install}>${list.length ? `Install · ${formatBytes(total)}` : 'Install'}</${Button}>
      <p class=${cx('text-xs text-center', noRoom ? 'text-bad' : 'text-faint')}>${noRoom
        ? `Not enough disk space: ${formatBytes(d.machine.diskFreeBytes)} is free.`
        : 'Downloads from Hugging Face and GitHub. Change any of it later in Settings → llama.cpp.'}</p>
    </div>
  </div>`;
}

// Choice is one row to pick. The row is the control; the link to the model's
// page sits beside it, since a link cannot be inside a button.
function Choice({ role, checked, onPick, p, title, note, helper }) {
  const kind = p && kindOf(p.kind);
  const facts = p && [p.languages, p.licence].filter(Boolean).join(' · ');
  return html`<div class="flex items-start hover:bg-hover">
    <button type="button" role=${role} aria-checked=${checked} onClick=${onPick} class="flex-1 min-w-0 flex items-start gap-3 pl-3.5 pr-2 py-3 text-left">
      <span class=${cx('mt-0.5 size-4 shrink-0 border flex items-center justify-center', role === 'radio' ? 'rounded-full' : 'rounded', checked ? 'bg-accent border-accent text-accent-fg' : 'bg-raised border-line')}>
        ${checked && (role === 'radio' ? html`<span class="size-1.5 rounded-full bg-current"></span>` : html`<${Icon} name="check" size=${12} />`)}</span>
      <span class="flex-1 min-w-0">
        <span class="flex flex-wrap items-center gap-x-2 gap-y-1"><span class="text-sm font-medium">${title || (helper ? kind.label : p.label)}</span>
          ${p && !helper && p.recommended && html`<${Tag} tone="ok">Recommended</${Tag}>`}${p && html`<${FitTag} fit=${p.fit} />`}
          ${p && html`<span class="text-xs text-faint">${formatBytes(p.sizeBytes)}</span>`}</span>
        ${(note || helper) && html`<span class="block text-xs text-muted mt-0.5">${note || kind.desc}</span>`}
        ${p && html`<span class="block text-xs text-faint mt-0.5">${helper ? `${p.label} · ${p.why || facts}` : facts}</span>`}
        ${p?.limit && html`<span class="block text-xs text-faint mt-0.5">${p.limit}</span>`}
        ${p && !helper && html`<span class="block text-xs text-faint mt-0.5">${p.fit.reason}</span>`}
      </span>
    </button>
    ${p && html`<span class="shrink-0 pr-3.5 py-3 text-xs"><${ModelPage} repo=${p.page} /></span>`}
  </div>`;
}

// Installing follows every model until it is ready or has failed.
function Installing({ snap, head, back, onHello, onHelpers, onMore }) {
  const d = snap.data;
  const engine = runtimeJob(d);
  const chat = d.models.filter((m) => m.kind === 'llm');
  const readyChat = chat.find((m) => m.state === 'ready' && !modelJob(d, m.id));
  const working = d.jobs.some((j) => !jobEnded(j));
  const chatComing = chat.some((m) => m.state !== 'ready' || modelJob(d, m.id));
  const again = async (m) => { try { noteJob(await api.llamaResumeModel(m.id, true)); } catch (e) { toast(errorText(e), 'error'); } };
  const row = (key, title, sub, job, state, problem, retry) => {
    const running = job && !jobEnded(job);
    const failed = job?.phase === 'failed' ? job.error : problem;
    return html`<div key=${key} class="px-3.5 py-3 flex flex-col gap-2">
      <div class="flex items-center gap-3">
        <span class=${cx('size-5 shrink-0 grid place-items-center', failed && !running ? 'text-bad' : state === 'ready' ? 'text-ok' : 'text-faint')}><${Icon} name=${failed && !running ? 'alert' : state === 'ready' && !running ? 'check' : 'download'} size=${16} /></span>
        <span class="flex-1 min-w-0"><span class="block text-sm font-medium truncate">${title}</span>${sub && html`<span class="block text-xs text-muted">${sub}</span>`}</span>
        ${!running && state !== 'ready' && retry && html`<${Button} onClick=${retry}>${failed ? 'Try again' : 'Continue'}</${Button}>`}
      </div>
      ${running && html`<${JobProgress} job=${job} speed=${snap.speed[job.id]} onStop=${() => stopJob(job)} />`}
      ${failed && !running && html`<p role="alert" class="text-xs text-bad break-words">${failed}</p>`}
    </div>`;
  };
  return html`<div class="flex flex-col gap-6">
    ${head(working ? 'installing' : 'ready')}
    ${back()}
    <div class=${cx(boxCls, 'divide-y divide-line')}>
      ${row('engine', 'llama.cpp', d.runtime.installed ? versionName(activeVersion(d)) : 'Runs the models', engine, d.runtime.installed ? 'ready' : '', '',
        async () => { try { noteJob(await api.llamaInstallRuntime({ build: '' })); } catch (e) { toast(errorText(e), 'error'); } })}
      ${d.models.map((m) => row(m.id, m.label, kindOf(m.kind)?.label, modelJob(d, m.id), m.state, m.problem, () => again(m)))}
    </div>
    <div class="flex flex-col items-center gap-3">
      ${(readyChat || chatComing) && html`<${Button} kind="primary" class="h-11 px-6 max-sm:h-12 max-sm:w-full" disabled=${!readyChat} onClick=${() => onHello(readyChat)}>${SAY_HELLO}</${Button}>`}
      ${!readyChat && html`<${Button} kind=${chatComing ? 'ghost' : 'primary'} class=${chatComing ? '' : 'h-11 px-6 max-sm:h-12 max-sm:w-full'} onClick=${onHelpers}>${chatComing ? 'Chat with something else meanwhile' : 'Choose who to chat with'}</${Button}>`}
      <${Button} kind="ghost" onClick=${onMore}>Install more</${Button}>
    </div>
  </div>`;
}
