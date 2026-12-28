// Settings → Models: what a new thread starts on, and which model does each
// job the app runs on its own — answering chat channels, small utility
// tasks, embeddings, media. One tab per medium: text, image, video, audio.
import { html, useEffect, useMemo, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, toast } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { priceLabel } from '../lib/setup.js';
import { searchMatches } from '../lib/search.js';
import { readingConsent, rolePatch, offlineRolePatch, setReadingConsent, setRoleEffort, useSettingsDoc, fallbackHint, getPath, roleValue } from '../lib/settings.js';
import { offlineSnapshot, subscribeOffline, loadOffline } from '../lib/offline.js';
import { applyModelSettings, loadAgentModels, loadFusions, setProviderModelOptions, navigate } from '../lib/chat.js';
import { modelPresets, presetHref } from '../lib/modelpresets.js';
import { ACP_CONTACT_NOTICE, ROLE_NEEDS_PROVIDER, ROLE_OFF, STUDIO_NEEDS_PROVIDER } from '../lib/disclosures.js';
import { SettingField } from './settings.js';
import { Icon } from './icons.js';
import { Button, Checkbox, cx, ErrorBlock, PageHeader, Popover, Select, Spinner, TabIntro, Tabs, Toggle, usePopoverTrigger } from './ui.js';
import { MediaOptions } from './media-options.js';
import { OfflineSpeech, OfflineVoice } from './offline.js';

// tab is the Models tab a role sits on; options marks a media role whose
// model's saved options are edited on its card. kinds lists the model types
// a role can use. A text role also takes a model
// whose type is not declared, since an untyped model is a chat model until
// someone says otherwise; every other role takes only the models typed for
// it, so an embedding picker never offers a chat model.
export const ROLES = [
  { id: 'threads', tab: 'text', icon: 'plus', title: 'New threads', agents: true, effort: true, kinds: ['text'], fusions: true,
    desc: 'What a new thread starts on, on every device. Picking another in the composer changes only that thread.',
    none: 'The last one picked in this browser' },
  { id: 'chat', tab: 'text', icon: 'message', title: 'Chat channels', agents: true, effort: true, kinds: ['text'],
    desc: 'Answers the threads WhatsApp and Telegram start. An agent or a model, so replies come from the one you chose.',
    none: 'Automatic · first agent, then first provider' },
  { id: 'worker', tab: 'text', icon: 'bot', title: 'Workers', effort: true, kinds: ['text'],
    desc: 'Runs the read-only workers a thread spawns to research in parallel. A model only, not an agent. A cheap model or a low effort keeps the fan-out affordable.',
    none: 'Off · threads cannot spawn workers' },
  { id: 'utility', tab: 'text', icon: 'spark', title: 'Utility', agents: true, kinds: ['text'],
    desc: 'Small jobs for the app: names a thread after its first reply. An agent or a fast, cheap model is enough.',
    none: 'Off' },
  // The skill pass and the skill builder room keep their model picks under
  // skills.* — not models.* — so path names the section and clearsAgent
  // keeps the agent leaf writable for clearing a CLI-set agent. Neither
  // takes an agent, an effort, or a fusion; each falls back to a models
  // role while its own pick is empty.
  { id: 'skill-review', tab: 'text', path: 'skills.review.model', clearsAgent: true, icon: 'refresh', title: 'Skill review', kinds: ['text'],
    fallback: { role: 'utility', title: 'Utility', stops: 'skill review does not run' },
    desc: 'Reviews finished work and writes or updates learned skills. Passes run often and can use many tokens. A model only, not an agent.',
    none: 'Same as Utility' },
  { id: 'skill-builder', tab: 'text', path: 'skills.builder.model', clearsAgent: true, icon: 'file', title: 'Skill builder', kinds: ['text'],
    fallback: { role: 'chat', title: 'Chat channels', stops: 'skill builds do not start' },
    desc: 'Builds a new skill when you or a review pass asks for one: it researches, writes, and checks it. A model only, not an agent.',
    none: 'Same as Chat channels' },
  { id: 'guard', tab: 'text', icon: 'shield', title: 'Guard', kinds: ['decision'],
    desc: 'A decision model judges what a contact’s turn may do — their message, sensitive tool calls, and the reply — before it happens. It only picks allow or deny; an unsure allow is a deny. OpenRouter serves them, and so does any host that speaks System One (TypeSafe, Liquid, Ollama).',
    none: 'Off · every guarded checkpoint denies' },
  { id: 'embedding', tab: 'text', icon: 'layers', title: 'Embedding', kinds: ['embedding'],
    desc: 'Turns text into vectors so threads can recall what was said before.',
    none: 'Off' },
  { id: 'rerank', tab: 'text', icon: 'layers', title: 'Rerank', kinds: ['rerank'],
    desc: 'Select a model to rank results by relevance.',
    none: 'Off' },
  // Vision reads an image for a thread whose own model cannot see it. Assigning
  // it sends nothing: media.reading_consent is the switch that decides whether
  // a file may leave the app at all.
  { id: 'vision', tab: 'text', icon: 'eye', title: 'Vision', kinds: ['text'], needs: 'image',
    desc: 'Describes an image or a video for a model that cannot see one. Picking it sends nothing on its own; the switch below decides whether a file may be sent.',
    none: 'Off' },
  { id: 'image', options: true, tab: 'image', icon: 'image', title: 'Image', kinds: ['image'],
    desc: 'Makes images from text, or from text and images.', none: 'Off' },
  { id: 'video', options: true, tab: 'video', icon: 'video', title: 'Video', kinds: ['video'],
    desc: 'Makes video from text, images, or sound.', none: 'Off' },
  { id: 'speech', options: true, tab: 'audio', icon: 'volume', title: 'Speech', kinds: ['speech'],
    offline: { kind: 'tts', select: 'media.tts_offline_voice' },
    desc: 'Reads text aloud: text to speech.', none: 'Off' },
  { id: 'transcription', options: true, tab: 'audio', icon: 'mic', title: 'Speech to text', kinds: ['transcription'],
    offline: { kind: 'stt', select: 'media.stt_offline_model' },
    desc: 'Turns speech into text: voice input in the composer, and when a thread transcribes an audio or video file.',
    none: 'Off' },
  { id: 'music', options: true, tab: 'audio', icon: 'music', title: 'Music', kinds: ['music'],
    desc: 'Makes music from a prompt, with optional lyrics, a length, and a reference image.', none: 'Off' },
];

// TABS are the Models page's tabs, one per medium. #/settings/models opens
// Text; the others sit at #/settings/models/<id>. A media role is called by
// a thread's model through its media tools, and one left off turns its tool
// away with a note to set it here — each media tab says so in its intro.
const TABS = [
  { id: 'text', label: 'Text', icon: 'message', href: '#/settings/models',
    desc: 'What new threads start on, and what runs the jobs the app does on its own.' },
  { id: 'image', label: 'Image', icon: 'image', href: '#/settings/models/image',
    desc: 'Makes images when a thread asks for one. A thread’s model calls it through its media tools. ' + ROLE_OFF.image },
  { id: 'video', label: 'Video', icon: 'video', href: '#/settings/models/video',
    desc: 'Makes video when a thread asks for one. A thread’s model calls it through its media tools. ' + ROLE_OFF.video },
  { id: 'audio', label: 'Audio', icon: 'volume', href: '#/settings/models/audio',
    desc: 'Speaks text aloud when a thread asks, turns speech into text for voice input and audio files, and makes music when a thread asks for a track. ' + ROLE_OFF.speech + ' ' + ROLE_OFF.transcription + ' ' + ROLE_OFF.music },
];

// EFFORTS lists every level the harness can send. A model that declares its
// own list narrows this; one that declares nothing keeps the full set, the
// same fallback the composer uses.
const EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];

// A role's value in a picker: '' (unassigned), 'a:<agent>',
// 'p:<provider>\n<model>' — a model id may hold any character but a
// newline — or 'f:<fusion>'.
const encode = (r) => (r?.agent ? 'a:' + r.agent
  : r?.fusion ? 'f:' + r.fusion
  : r?.provider && r?.model ? `p:${r.provider}\n${r.model}` : '');
function decode(v) {
  if (v.startsWith('a:')) return { agent: v.slice(2), provider: '', model: '', fusion: '' };
  if (v.startsWith('f:')) return { agent: '', provider: '', model: '', fusion: v.slice(2) };
  if (v.startsWith('p:')) { const [provider, model] = v.slice(2).split('\n'); return { agent: '', provider, model, fusion: '' }; }
  // 'o:' is an installed offline engine — the pick writes the offline
  // selection leaf and clears the cloud role in one settings write.
  if (v.startsWith('o:')) return { agent: '', provider: '', model: '', fusion: '', offline: v.slice(2) };
  return { agent: '', provider: '', model: '', fusion: '' };
}

// arg is the route's tab; an unknown one opens Text rather than an empty page.
export function Models({ arg }) {
  const s = useStore();
  const [doc, { reload, saved }] = useSettingsDoc(['setting', 'provider']);
  const tab = TABS.find((t) => t.id === arg) || TABS[0];
  const roles = ROLES.filter((r) => r.tab === tab.id);
  const wantsFusions = roles.some((r) => r.fusions);
  const lists = s.providers.status === 'loading' || s.agents.status === 'loading'
    || (wantsFusions && s.fusions.status === 'loading');
  // The agent-only summary is install-wide, so it sits above the tab intro
  // on every tab. A loading or failed read of either catalog is unknown,
  // not empty — it renders nothing.
  const noProvider = s.providers.status === 'ready' && s.providers.items.length === 0
    && s.agents.status === 'ready' && s.agents.items.length > 0;
  // The fusion catalog is the boot read's; a page opened while it is still
  // unanswered asks for it rather than holding the skeleton on a read that
  // may never have started.
  useEffect(() => {
    if (wantsFusions && s.fusions.status === 'loading' && !s.fusions.items.length) loadFusions();
  }, [wantsFusions, s.fusions.status, s.fusions.items.length]);
  return html`<div>
    <${PageHeader} title="Models" desc="Which model does each job, by what it works with." />
    <${Tabs} label="Model roles" tabs=${TABS} current=${tab.id} class="mb-5" />
    ${noProvider && html`<${NoProviderSummary} utilityAgent=${doc.status === 'ready' && !!doc.d?.models?.utility?.agent} />`}
    <${TabIntro} desc=${tab.desc} />
    ${(doc.status === 'loading' || lists) && html`<div class="flex flex-col gap-2">${roles.map((r) => html`<div key=${r.id} class="skeleton h-[92px] rounded-xl"></div>`)}</div>`}
    ${doc.status === 'error' && html`<${ErrorBlock} title="Could not load settings" message=${doc.error} onRetry=${reload} />`}
    ${doc.status === 'ready' && !lists && html`<div class="flex flex-col gap-3">
      ${roles.map((role) => html`<${RoleCard} key=${role.id} role=${role} value=${roleValue(role, doc.d)}
        d=${doc.d} onSaved=${saved} />`)}
      ${tab.id === 'text' && html`<${ReadingConsent} d=${doc.d} onSaved=${saved} />`}
      ${tab.id === 'audio' && html`<${OfflineSpeech} onSaved=${saved} /><${OfflineVoice} />`}
    </div>`}
  </div>`;
}

// NoProviderSummary is the one install-wide answer an agent-only install
// gets on Models: every role a provider alone can serve, plus studio rooms,
// which cannot open without one. Each row pairs a
// short label — the only link, named for the role — with the consequence
// sentence beside it, so the list scans by name instead of reading eleven
// accent sentences. The rows derive from ROLES and the consequence maps so
// the list cannot drift from the cards below; utility is the exception — it
// takes an agent since #132, so its row shows only while models.utility is
// not agent-bound. threads and chat never appear: both run on agents.
function NoProviderSummary({ utilityAgent }) {
  const rows = ROLES.filter((r) => !r.agents || r.id === 'utility')
    .filter((r) => r.id !== 'utility' || !utilityAgent);
  const tabHref = (role) => TABS.find((t) => t.id === role.tab).href;
  // The link's hash route re-renders the target tab before the card exists,
  // so the focus waits two frames rather than racing the render.
  const jump = (role) => () => {
    requestAnimationFrame(() => requestAnimationFrame(() => {
      const el = document.querySelector('[id="role-' + role.id + '"]');
      if (!el) return;
      if (typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'start' });
      el.focus({ preventScroll: true });
    }));
  };
  const items = [
    ...rows.map((role) => ({ key: role.id, label: role.title, text: ROLE_OFF[role.id] || ROLE_NEEDS_PROVIDER[role.id], href: tabHref(role), onClick: jump(role) })),
    { key: 'studio', label: 'Studio rooms', text: STUDIO_NEEDS_PROVIDER, href: '#/settings/providers' },
  ];
  return html`<section aria-label="No API provider connected" class="rounded-xl border border-line bg-panel px-4 py-3.5 mb-5">
    <p class="text-sm font-medium">No API provider is connected</p>
    <p class="text-muted text-sm mt-0.5">Threads and chat still run on agents, but these need a provider:</p>
    <ul class="mt-2.5 flex flex-col gap-2">
      ${items.map((item) => html`<li key=${item.key} class="grid gap-x-3 gap-y-0.5 sm:grid-cols-[8rem_minmax(0,1fr)] sm:items-baseline">
        <a href=${item.href} onClick=${item.onClick} class="text-sm font-medium text-accent hover:underline">${item.label}</a>
        <span class="text-muted text-sm">${item.text}</span>
      </li>`)}
    </ul>
    <p class="text-xs text-muted mt-2.5">Connect one under <a href="#/settings/providers" class="text-accent hover:underline">Settings → Providers</a> — every role card that nothing can serve offers free or local connections.</p>
  </section>`;
}

// rolePicker answers the choices a role's select offers, with the role's
// current value kept selectable so the page never shows a blank it would save
// on the next render.
//
// A role's kinds are model types it can run on; needs names one input
// modality on top of them — a vision model is not a kind of its own, it is a
// text model that can look at an image. A model that exists but does not fit
// keeps its own name here: "(not found)" is for a model the catalog no longer
// lists, not for one this select filters out.
const KIND = (m) => m.modelType || '';
// A model's price rides its name in the picker: Free, a rate, "Paid", or
// "No price listed" — the server's free verdict already counts a model on
// this machine as free, so those read "Free" like any other.
const roleModelLabel = (m) => {
  const label = priceLabel(m);
  return (m.name || m.id) + (label === '' ? '' : ' · ' + label);
};
function roleFits(role, m) {
  // An agent-bound role never offers a model the server marked unlisted.
  if (role.agents && m.listed === false) return false;
  const text = role.kinds.includes('text');
  const kind = role.kinds.includes(KIND(m)) || (text && !KIND(m));
  if (!kind) return false;
  return !role.needs || (m.inputModalities || []).includes(role.needs);
}

export function rolePicker(role, providers = [], agentList = [], value = null, fusionCatalog = { status: 'ready', items: [] }, freeOnly = false) {
  const cur = encode(value);
  const shown = (m) => !freeOnly || m.free === true;
  const groups = providers.filter((p) => !p.broken).map((p) => ({
    label: `${p.name || p.id} · API`,
    options: p.models.filter((m) => shown(m) && roleFits(role, m)).map((m) => ({ value: `p:${p.id}\n${m.id}`, text: roleModelLabel(m), search: m.id })),
  })).filter((g) => g.options.length);
  // Agents and fusions have no declared free API rate card, so the free
  // filter offers models only — a current binding still stays selectable.
  const agents = !freeOnly && role.agents && agentList.length
    ? [{ label: 'Agents · ACP', options: agentList.map((a) => ({ value: 'a:' + a.id, text: a.name || a.id })) }] : [];
  // A fusion binds a new thread to the fusion's lead. Only the threads role
  // takes one, and only the catalog's own items — a list that has not read
  // or failed offers nothing to invent.
  const fusions = !freeOnly && role.fusions && fusionCatalog.items?.length
    ? [{ label: 'Fusions', options: fusionCatalog.items.map((f) => ({ value: 'f:' + f.id, text: f.name || f.id })) }] : [];
  const options = [{ value: '', text: role.none }, ...agents, ...fusions, ...groups];
  const known = options.some((o) => o.value === cur || o.options?.some((x) => x.value === cur));
  if (!cur || known) return options;

  // An assigned fusion the offered list does not hold keeps its own entry:
  // a ready catalog proves it is gone, a loading or failed one does not.
  if (value.fusion) {
    const fusion = fusionCatalog.items?.find((f) => f.id === value.fusion);
    const gone = fusionCatalog.status === 'ready' && !fusion;
    return [...options, { value: cur, text: `${fusion?.name || value.fusion}${gone ? ' (no longer offered)' : ''}` }];
  }

  // The free filter, and a role that takes no agent, hide the agent list, but
  // an assigned agent keeps its own entry and name.
  if (value.agent && (freeOnly || !role.agents)) {
    const agent = agentList.find((a) => a.id === value.agent);
    if (agent) return [...options, { value: cur, text: agent.name || agent.id }];
  }

  // What the role names, in the catalog's own words when the model is there:
  // a model assigned through the API still reads as itself, even when this
  // select is not the place to pick it.
  const provider = providers.find((p) => p.id === value.provider);
  const found = provider?.models.find((m) => m.id === value.model);
  const text = value.agent || `${found ? (provider?.name || value.provider) : value.provider} · ${found ? roleModelLabel(found) : value.model}`;
  return [...options, { value: cur, text: found ? text : `${text} (not found)` }];
}

// offlineGroup is what an offline-capable role's picker adds on top of the
// cloud groups: one "This computer (offline)" group listing the catalog
// entries the offline status marks installed, and the value the picker
// shows while the cloud role is empty — the selected entry when the status
// says the offline source is ready, else nothing, so the picker's own
// none state stands. The group is absent while nothing is installed, and
// the client computes nothing beyond what the status reports.
function offlineGroup(role, snap) {
  const st = role.offline ? snap.data?.[role.offline.kind] : null;
  if (!st) return { options: [], current: '' };
  const entries = (role.offline.kind === 'stt' ? st.models : st.voices) || [];
  const installed = entries.filter((e) => e.installed);
  const options = installed.length
    ? [{ label: 'This computer (offline)', options: installed.map((e) => ({ value: 'o:' + e.id, text: e.label })) }]
    : [];
  const selected = st.ready ? (role.offline.kind === 'stt' ? st.selectedModel : st.selectedVoice) : '';
  return { options, current: selected ? 'o:' + selected : '' };
}

// ReadingConsent is the one switch behind read_media. Both readings sit under
// it — an image description and an audio transcript are the same act, sending
// a file out of the app — so asking twice would only teach the owner to click
// through. It is off unless the server says true, and a refused write leaves
// the switch showing the value the server still holds, with the reason under
// it.
function ReadingConsent({ d, onSaved }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(null);
  // hold keeps the toggle's own in-flight answer on screen so a notice
  // re-read of the pre-write document cannot flip it back.
  const [hold, setHold] = useState(undefined);
  const on = readingConsent(d);
  const vision = d?.models?.vision;
  const stt = d?.models?.transcription;
  const name = (r) => (r?.provider && r?.model ? `${r.provider} / ${r.model}` : '');
  const visionName = name(vision);
  const sttName = name(stt);
  const save = async (next) => {
    setBusy(true);
    setError(null);
    setHold(next);
    try {
      onSaved(await setReadingConsent(next));
    } catch (e) { setError(errorText(e)); }
    setHold(undefined);
    setBusy(false);
  };
  // What is still missing before the switch can keep its promise. One consent
  // covers both readings, so each role it depends on is named on its own.
  const needs = [!visionName && 'vision', !sttName && 'transcription'].filter(Boolean);
  const audioTab = html`<a href="#/settings/models/audio" class="underline">Audio</a>`;
  const note = needs.length === 2
    ? html`Needs a vision model above (and a speech-to-text model on the ${audioTab} tab for audio) — without one, <code class="font-mono text-2xs">read_media</code> refuses instead of sending.`
    : needs[0] === 'vision'
      ? html`Needs a vision model above — without one, <code class="font-mono text-2xs">read_media</code> refuses instead of sending.`
      : html`Needs a speech-to-text model on the ${audioTab} tab — without one, <code class="font-mono text-2xs">read_media</code> refuses audio instead of sending.`;
  return html`<section class="rounded-xl border border-line bg-panel px-4 py-3.5 flex flex-col gap-2.5">
    <div class="flex items-start gap-3">
      <span class="mt-0.5 size-8 shrink-0 rounded-lg bg-raised flex items-center justify-center text-muted"><${Icon} name="file" size=${16} /></span>
      <div class="flex-1 min-w-0">
        <span class="font-medium">Send files to a model that can read them</span>
        <p class="text-muted text-sm mt-0.5">When a thread’s model cannot see an image or video, or hear audio, ${' '}
          <code class="font-mono text-xs">read_media</code> sends the file to ${' '}
          ${visionName ? html`<span class="font-mono text-xs">${visionName}</span>` : 'the vision model above'} for a description, or to the ${' '}
          speech-to-text model ${sttName ? html`(<span class="font-mono text-xs">${sttName}</span>)` : html`(none is set; choose one on the <a href="#/settings/models/audio" class="underline">Audio</a> tab)`} for a transcript.
          Off by default. Only a file the model explicitly asks for is sent; each thread caches its answers for itself and never shares them with another thread.</p>
      </div>
      <${Toggle} checked=${hold ?? on} disabled=${busy} onChange=${save} label="Send files to a model that can read them" />
    </div>
    ${on && needs.length > 0 && html`<p class="text-xs text-warn sm:pl-11">${note}</p>`}
    ${error && html`<p role="alert" class="text-xs text-bad sm:pl-11">${error}</p>`}
  </section>`;
}

// RolePresets is a role card's offer of free or local connections, shown only
// while nothing configured can serve that role (see RoleCard). A preset is a
// connection, not a model: connecting one adds its provider, and whether that
// provider's catalog offers a model the role can use is the catalog's answer —
// the owner still picks the model in the select above. The list lives in a
// popover so five eligible cards do not stack four rows each and shift the
// page while the one memoized fetch is in flight.
function RolePresets({ role }) {
  const [st, setSt] = useState({ status: 'loading', presets: [], error: null });
  const [open, setOpen] = useState(false);
  const press = usePopoverTrigger(open, setOpen);
  const load = () => {
    setSt((s) => ({ ...s, status: 'loading', error: null }));
    modelPresets().then(
      (presets) => setSt({ status: 'ready', presets, error: null }),
      (e) => setSt({ status: 'error', presets: [], error: errorText(e) }),
    );
  };
  useEffect(() => { load(); }, []);
  if (st.status === 'ready' && !st.presets.length) return null;
  // What connecting one might offer this role — vision needs the image
  // modality on top of a text model, every other role names its first kind.
  const kind = role.needs === 'image'
    ? 'a model that can read images'
    : `${'aeiou'.includes(role.kinds[0][0]) ? 'an' : 'a'} ${role.kinds[0]} model`;
  const loading = st.status === 'loading';
  return html`<div class="sm:pl-11 flex flex-col gap-2">
    <span class="relative self-start inline-flex">
      <${Button} aria-haspopup="dialog" aria-expanded=${open}
        onPointerDownCapture=${press.onPointerDownCapture} onClick=${press.onClick}>
        Free or local provider connections
        <span class="inline-flex w-3 justify-center">${loading && html`<${Spinner} size=${12} />`}</span>
      <//>
      <${Popover} open=${open} onClose=${() => setOpen(false)} placement="bottom-start" layer="top" label="Free or local provider connections" class="sm:w-96">
        ${loading && html`<div class="p-3"><div class="skeleton h-9 rounded-lg"></div></div>`}
        ${st.status === 'error' && html`<div class="px-3 py-3 text-xs text-bad flex items-center gap-2">${st.error}
          <button type="button" class="underline" onClick=${load}>Retry</button></div>`}
        ${st.status === 'ready' && st.presets.map((p) => html`<div key=${p.id} class="flex items-start gap-3 px-3 py-2.5">
          <div class="flex-1 min-w-0">
            <div class="text-sm font-medium">${p.title}</div>
            <p class="text-xs text-muted mt-0.5">${p.why}</p>
          </div>
          <a href=${presetHref(p)} class="shrink-0 text-xs text-accent underline pt-0.5"
            onClick=${(e) => { e.preventDefault(); navigate(presetHref(p)); }}>Connect</a>
        </div>`)}
      </${Popover}>
    </span>
    <p class="text-xs text-muted">Connecting one adds a provider. Its catalog determines whether it offers ${kind}, and you still pick the model here.</p>
    ${st.status === 'error' && html`<p class="text-xs text-bad flex items-center gap-2">${st.error}
      <button type="button" class="underline" onClick=${load}>Retry</button></p>`}
  </div>`;
}

function RoleCard({ role, value, d, onSaved }) {
  const s = useStore();
  const [busy, setBusy] = useState(false);
  // holds keeps the value each control's own in-flight write carries, so a
  // notice re-read of the pre-write document cannot flip a picker, effort,
  // or toggle back; the answered document releases it.
  const [holds, setHolds] = useState({});
  const hold = async (key, v, write) => {
    setHolds((h) => ({ ...h, [key]: v }));
    try { await write(); } finally { setHolds((h) => { const n = { ...h }; delete n[key]; return n; }); }
  };
  const [freeOnly, setFreeOnly] = useState(false);
  // The role picker's live search text, reported by Select's onSearch, so
  // the hidden-no-price count answers the same list the filter narrows.
  const [pickQuery, setPickQuery] = useState('');
  // The two speech roles read the same offline snapshot the Audio tiles
  // keep; every other card ignores it. An install or remove re-reads the
  // status, and the subscribed card's offline group follows.
  const [offSnap, setOffSnap] = useState(offlineSnapshot());
  useEffect(() => (role.offline ? subscribeOffline(setOffSnap) : () => {}), [role.offline]);
  const off = offlineGroup(role, offSnap);
  const cloudSet = !!(value?.provider && value?.model);
  const cur = role.offline && !cloudSet ? off.current : encode(value);
  const agentId = value?.agent || '';
  const fusionId = value?.fusion || '';
  // A model declares the efforts it accepts; a model with no list keeps the
  // full set. The role's own choice is the thread's starting effort.
  const picked = value?.provider && value?.model
    ? s.providers.items.find((p) => p.id === value.provider)?.models.find((m) => m.id === value.model) : null;
  const efforts = picked?.supportedEfforts?.length ? picked.supportedEfforts : EFFORTS;
  const effort = value?.effort || '';
  const effortUnsupported = !!effort && !efforts.includes(effort);
  // Keep an effort the model no longer declares selectable, marked as such:
  // dropping it from the list would make the select fall back to the first
  // option and silently save that empty choice on render.
  const effortOptions = [
    { value: '', text: 'Provider default' },
    ...efforts.map((e) => ({ value: e, text: e[0].toUpperCase() + e.slice(1) })),
    ...(effortUnsupported ? [{ value: effort, text: effort[0].toUpperCase() + effort.slice(1) + ' (not declared)' }] : []),
  ];

  // Only the thread-opening roles take an effort: an agent carries its own
  // among its session options, and the app's own jobs keep the model default.
  const takesEffort = !!role.effort;
  const options = [...rolePicker(role, s.providers.items, s.agents.items, value, s.fusions, freeOnly), ...off.options];
  // What the picker actually offers, so the hint below can say which of the
  // two reasons it is: nothing to pick from, or nothing that fits this role.
  const hasProviders = s.providers.items.some((p) => !p.broken);
  const offeredModel = options.some((o) => o.options?.length);
  const offeredAgent = options.some((o) => typeof o.value === 'string' && o.value.startsWith('a:'));

  // Models the free filter hides for having no price at all: they would be
  // listed for this role and search, are not free, and declare no card. A
  // model on this machine is free by the server's verdict, so it never
  // lands in this count.
  const hiddenNoPrice = useMemo(() => {
    if (!freeOnly) return 0;
    let n = 0;
    for (const p of s.providers.items) {
      if (p.broken) continue;
      for (const m of p.models) {
        if (m.free === true || m.pricing) continue;
        if (!roleFits(role, m)) continue;
        if (pickQuery !== '' && !searchMatches(`${roleModelLabel(m)} ${m.id}`, pickQuery)) continue;
        n++;
      }
    }
    return n;
  }, [s.providers.items, role, freeOnly, pickQuery]);
  const hiddenText = hiddenNoPrice > 0
    ? `${hiddenNoPrice} ${hiddenNoPrice === 1 ? 'model' : 'models'} without a price ${hiddenNoPrice === 1 ? 'is' : 'are'} hidden.`
    : '';

  const save = async (next) => {
    setBusy(true);
    const vals = next.offline ? offlineRolePatch(role, next.offline) : rolePatch(role, next);
    try {
      const d = await api.setSettings(vals);
      applyModelSettings(d);
      onSaved(d);
      // An offline pick moves the offline status's own selection and
      // readiness, so the snapshot re-reads rather than guessing.
      if (next.offline) void loadOffline();
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy(false);
  };

  // saveEffort writes the effort a thread of this role starts on; "" leaves
  // it to the model's own default, then the provider's.
  const saveEffort = async (v) => {
    const write = setRoleEffort(role, v);
    if (!write) return; // this role has no effort leaf, so the select is not offered
    setBusy(true);
    try {
      const d = await write;
      applyModelSettings(d);
      onSaved(d);
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy(false);
  };

  // The Embedding card's one setting leaf: whether meaning search may also
  // embed messages older than the role's first run. It writes through the
  // same single-key settings path the Memory page's rerank switch uses, and
  // the answered document is what the box keeps showing.
  const backfill = role.id === 'embedding' && d?.search?.backfill === true;
  const saveBackfill = async (on) => {
    setBusy(true);
    try {
      const next = await api.setSetting('search.backfill', on);
      applyModelSettings(next);
      onSaved(next);
    } catch (err) { toast(errorText(err), 'error'); }
    setBusy(false);
  };

  // A media model's options are saved on the model in its provider; the
  // store's copy follows the stored answer, so every card and the
  // Providers page read the same values.
  const optionsSaved = (mo) => setProviderModelOptions(value.provider, value.model, mo);

  // The free-or-local offer belongs to a role nothing configured can serve:
  // unassigned, both catalogs read, no non-broken provider holds a model the
  // role fits, and no agent (or fusion, for the threads role) can take it.
  // Any saved binding — even one whose model vanished — keeps its own card.
  // A pending or failed read is not an empty one, and a fusion list that
  // failed leaves the threads role's answer unknown.
  const offerPresets = !cur
    && s.providers.status === 'ready' && s.agents.status === 'ready'
    && !s.providers.items.some((p) => !p.broken && p.models.some((m) => roleFits(role, m)))
    && !(role.agents && s.agents.items.length)
    && !(role.fusions && (s.fusions.status !== 'ready' || s.fusions.items.length));

  // An agent offers its models only once it runs; ask when one is picked —
  // and only for a role that takes one: a clearsAgent role can still hold a
  // CLI-set agent, which its hint names rather than its picker serves.
  useEffect(() => { if (role.agents && agentId) loadAgentModels(agentId); }, [role.agents, agentId]);
  const am = role.agents && agentId ? s.agentModels[agentId] : null;
  // A fallback role says which model it really runs on — its own pick, the
  // fallback's provider model, or why nothing can serve it — so an empty
  // pick never reads as off.
  const hint = fallbackHint(role, d);

  return html`<section id=${'role-' + role.id} data-setting-row tabindex="-1" class="rounded-xl border border-line bg-panel px-4 py-3.5 flex flex-col gap-3">
    <div class="flex items-start gap-3">
      <span class="mt-0.5 size-8 shrink-0 rounded-lg bg-raised flex items-center justify-center text-muted"><${Icon} name=${role.icon} size=${16} /></span>
      <div class="flex-1 min-w-0">
        <div class="flex items-center gap-2 flex-wrap">
          <span class="font-medium">${role.title}</span>
          ${role.later && html`<span class="rounded px-1 border border-line text-2xs leading-4 text-faint">Later</span>`}
          ${busy && html`<${Spinner} size=${12} />`}
        </div>
        <p class="text-muted text-sm mt-0.5">${role.desc}</p>
        ${role.later && html`<p class="text-faint text-xs mt-1">${role.later}</p>`}
      </div>
    </div>
    <div class="flex flex-col sm:flex-row gap-2 sm:pl-11">
      <${Select} label=${role.title} search class="flex-1 min-w-0" value=${holds.pick ?? cur} options=${options}
        onChange=${(v) => hold('pick', v, () => save(decode(v)))} onSearch=${setPickQuery} />
      ${!agentId && !fusionId && takesEffort && html`<${Select} label=${role.title + ' effort'} class="sm:w-44" value=${holds.effort ?? effort}
        options=${effortOptions}
        onChange=${(v) => hold('effort', v, () => saveEffort(v))} />`}
      ${role.agents && agentId && html`<${Select} label=${role.title + ' agent model'} class=${cx('sm:w-56', am?.status === 'loading' && 'opacity-60')}
        value=${holds.agent ?? (value.model || '')}
        options=${[{ value: '', text: am?.status === 'loading' ? 'Loading models…' : 'Agent’s default model' },
          ...(am?.list || []).map((m) => ({ value: m.id, text: m.name || m.id }))]}
        onChange=${(m) => hold('agent', m, () => save({ agent: agentId, provider: '', model: m }))} />`}
    </div>
    ${hint && html`<p class="text-xs ${hint.warn ? 'text-warn' : 'text-faint'} sm:pl-11">${hint.text}</p>`}
    ${role.id === 'skill-review' && html`<div class="-mx-4 sm:pl-11">
      <${SettingField} field=${{ key: 'skills.review.cadence', label: 'Review every', type: 'int', unit: 'tool calls', min: 0, step: 5,
        desc: 'Tool calls a thread makes before its next review. A higher number means fewer reviews and fewer tokens. 0 turns review off.' }}
        value=${getPath(d, 'skills.review.cadence')}
        onSaved=${(next) => { applyModelSettings(next); onSaved(next); }} />
    </div>`}
    ${role.id === 'embedding' && html`<label class="sm:pl-11 flex items-center gap-4 min-h-11 cursor-pointer">
      <span class="flex-1 min-w-0">
        <span id="role-embedding-backfill" class="block text-sm font-medium">Search older threads by meaning</span>
        <span class="block text-xs text-muted mt-0.5">Also embeds messages written before the Embedding model was set. Each message costs one embedding call. Off: only newer messages are searchable by meaning.</span>
      </span>
      <${Toggle} label="Search older threads by meaning" checked=${holds.backfill ?? backfill} disabled=${busy}
        onChange=${(on) => hold('backfill', on, () => saveBackfill(on))} />
    </label>`}
    ${hasProviders && html`<div class="sm:pl-11"><${Checkbox} checked=${freeOnly} onChange=${setFreeOnly} class="text-xs text-muted">Free models only</${Checkbox}></div>`}
    ${offeredModel && hiddenText !== '' && html`<p class="text-xs text-faint sm:pl-11">${hiddenText}</p>`}
    ${offerPresets && html`<${RolePresets} role=${role} />`}
    ${!cur && ROLE_OFF[role.id] && html`<p class="text-xs ${role.id === 'guard' ? 'text-warn' : 'text-faint'} sm:pl-11">${ROLE_OFF[role.id]}</p>`}
    ${role.id === 'chat' && agentId && html`<p class="text-xs text-warn sm:pl-11">
      <strong>ACP permissions:</strong> ${ACP_CONTACT_NOTICE}
    </p>`}
    ${!agentId && !fusionId && takesEffort && effortUnsupported && html`<p class="text-xs text-warn sm:pl-11">
      ${value.model} does not declare “${effort}”, so the provider may ignore it.
      <button type="button" class="underline" onClick=${() => saveEffort('')}>Use the provider default</button>.
    </p>`}
    ${!agentId && !fusionId && takesEffort && html`<p class="text-xs text-faint sm:pl-11">The effort list follows what the selected model declares. Reasoning models often do better at medium or higher.</p>`}
    ${fusionId && html`<p class="text-xs text-faint sm:pl-11">New threads start as this fusion’s lead. Its sidekick opens only when the lead first hands work off.</p>`}
    ${am?.status === 'error' && html`<p class="text-xs text-bad sm:pl-11">The agent did not list its models: ${am.error}</p>`}
    ${role.fusions && s.fusions.status === 'error' && html`<p class="text-xs text-bad sm:pl-11">Fusions could not be loaded: ${s.fusions.error}
      <button type="button" class="text-faint hover:text-fg" aria-label="Retry loading fusions" onClick=${() => loadFusions()}><${Icon} name="refresh" size=${12} /></button></p>`}
    ${role.options && picked && html`<${MediaOptions} media=${role.id} providerId=${value.provider} modelId=${value.model}
      value=${picked.mediaOptions} onSaved=${optionsSaved} />`}
    ${!offeredModel && (freeOnly || !offeredAgent) && (freeOnly && hasProviders
      ? html`<p role="status" class="text-xs text-faint sm:pl-11">No free model for this role.</p>`
      : hasProviders
        ? role.needs
          ? html`<p class="text-xs text-faint sm:pl-11">No model in this catalog takes an ${role.needs}. A provider’s catalog says what each model can read; the ones that can will appear here.</p>`
          : html`<p class="text-xs text-faint sm:pl-11">No model is marked as ${role.kinds[0]}. A provider’s catalog marks them when it can; otherwise set a model’s type under <a href="#/settings/providers" class="underline">Providers</a>.</p>`
        : html`<p class="text-xs text-faint sm:pl-11">Add a provider${role.agents ? ' or an agent' : ''} to choose one.</p>`)}
    ${!offeredModel && hiddenText !== '' && html`<p class="text-xs text-faint sm:pl-11">${hiddenText}</p>`}
  </section>`;
}
