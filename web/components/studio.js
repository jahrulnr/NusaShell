// Studio generation controls: the call-owned request fields (params) and
// the model's capability-checked media options. They stage on the room's
// selection and ride the next send/edit; unlike Settings → Models, nothing
// here writes the provider catalog.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { useStore } from '../lib/store.js';
import { selection, setSelection, setStudioModel, studioByName, studioKind, studioModel, studioOptions, studioParams, studioSeed } from '../lib/chat.js';
import { Icon } from './icons.js';
import { cx, Button, Select, Spinner, Popover, usePopoverOpen, usePopoverTrigger } from './ui.js';
import { OptionControl } from './media-options.js';

const inputCls = 'h-8 min-w-0 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full';
const titleCls = 'text-[11px] uppercase tracking-wide text-faint';

function setParams(room, patch) {
  setSelection(room, { studioParams: { ...studioParams(room), ...patch } });
}

function ParamSelect({ room, field, label, values }) {
  const cur = studioParams(room)[field];
  return html`<label class="flex min-w-0 flex-col gap-1">
    <span class="text-xs text-muted">${label}</span>
    <${Select} label=${label} class="min-w-0!" value=${String(cur ?? '')} options=${[{ value: '', text: 'Default' }, ...values.map((v) => ({ value: String(v), text: String(v) }))]}
      onChange=${(v) => setParams(room, { [field]: field === 'count' ? Number(v || 0) : v })} />
  </label>`;
}

// ParamText commits on blur/enter like the option controls, so a half-typed
// value does not become part of a send by accident.
function ParamText({ room, field, label, placeholder = '', numeric = false, max = 0 }) {
  const cur = studioParams(room)[field];
  const shown = numeric ? (cur ? String(cur) : '') : cur || '';
  const [text, setText] = useState(shown);
  const [bad, setBad] = useState('');
  useEffect(() => { setText(shown); setBad(''); }, [shown]);
  const commit = () => {
    const t = numeric ? text.trim() : text.trim();
    if (t === shown) { setBad(''); return; }
    if (!t) {
      setBad('');
      setParams(room, { [field]: numeric ? 0 : '' });
      return;
    }
    if (!numeric) {
      if (t.length > 32) { setBad('At most 32 characters.'); return; }
      setBad(''); setParams(room, { [field]: t }); return;
    }
    const n = Number(t);
    if (!Number.isInteger(n) || n < 0 || (max && n > max)) { setBad(max ? `Enter a whole number up to ${max}.` : 'Enter a whole number.'); return; }
    setBad(''); setParams(room, { [field]: n });
  };
  return html`<label class="flex min-w-0 flex-col gap-1">
    <span class="text-xs text-muted">${label}</span>
    <input class=${cx(inputCls, bad && 'border-bad')} value=${text} placeholder=${placeholder || 'Default'} inputmode=${numeric ? 'numeric' : 'text'}
      aria-invalid=${!!bad} onInput=${(e) => setText(e.target.value)} onChange=${commit} />
    ${bad && html`<span class="text-xs text-bad">${bad}</span>`}
  </label>`;
}

function StudioParams({ room, kind }) {
  if (kind === 'speech' || kind === 'music') return null;
  const audio = studioParams(room).generateAudio;
  return html`<div class="flex flex-col gap-2">
    <div class=${titleCls}>Parameters</div>
    <div class=${cx('grid grid-cols-2 gap-2.5', kind === 'image' && 'sm:grid-cols-3')}>
      ${kind === 'image' && html`
        <${ParamSelect} room=${room} field="aspectRatio" label="Aspect ratio" values=${['1:1', '16:9', '9:16', '4:3', '3:4']} />
        <${ParamText} room=${room} field="size" label="Size" placeholder="e.g. 1024x1024 or 2K" />
        <${ParamSelect} room=${room} field="count" label="Count" values=${[1, 2, 3, 4]} />`}
      ${kind === 'video' && html`
        <${ParamSelect} room=${room} field="aspectRatio" label="Aspect ratio" values=${['16:9', '9:16', '1:1']} />
        <${ParamSelect} room=${room} field="resolution" label="Resolution" values=${['720p', '1080p']} />
        <${ParamText} room=${room} field="duration" label="Duration (seconds)" numeric max=${600} />
        <label class="flex min-w-0 flex-col gap-1">
          <span class="text-xs text-muted">Audio</span>
          <${Select} label="Audio" class="min-w-0!" value=${audio === null ? '' : String(audio)} options=${[
            { value: '', text: 'Default' }, { value: 'true', text: 'On' }, { value: 'false', text: 'Off' }]}
            onChange=${(v) => setParams(room, { generateAudio: v === '' ? null : v === 'true' })} />
        </label>`}
    </div>
  </div>`;
}

// useStudioCaps is the capability read behind the generation chip: the same
// read Settings → Models makes, owned here rather than inside the popover so
// the chip itself can decide whether a speech model has anything to offer —
// and so closing the panel does not throw the answer away.
export function useStudioCaps(providerId, modelId, endpoint) {
  const [caps, setCaps] = useState(null);
  const [phase, setPhase] = useState('loading'); // loading | ready | error
  const [err, setErr] = useState('');
  const [slow, setSlow] = useState(false);
  const flight = useRef(0);

  const load = async (refresh) => {
    if (!providerId || !modelId) return;
    const n = ++flight.current;
    setPhase('loading'); setErr(''); setSlow(false);
    const timer = setTimeout(() => { if (n === flight.current) setSlow(true); }, 2500);
    try {
      const res = await api.mediaCapabilities(providerId, modelId, endpoint, refresh);
      if (n === flight.current) { setCaps(res); setPhase('ready'); }
    } catch (e) {
      if (n === flight.current) { setErr(errorText(e)); setPhase('error'); }
    }
    clearTimeout(timer);
  };
  useEffect(() => { setCaps(null); }, [providerId, modelId]);
  useEffect(() => { load(false); }, [providerId, modelId, endpoint]);
  return { caps, phase, err, slow, load };
}

// StudioOptions edits the request-scoped media options. It uses the same
// capability read as Settings → Models and the same typed control, but the
// values are staged for this room instead of saved onto the catalog model.
function StudioOptions({ room, kind, capsState }) {
  const sel = selection(room);
  const providerId = sel.providerId, modelId = sel.modelId;
  const mo = studioOptions(room);
  const endpoint = mo.endpoint || '';
  const values = mo.options || {};
  const po = mo.providerOptions || {};
  const { caps, phase, err, slow, load } = capsState;

  if (!providerId || !modelId) return null;
  const write = (next) => setSelection(room, { studioOptions: {
    endpoint: next.endpoint || '', options: next.options || {}, providerOptions: next.providerOptions || {},
  } });
  const setValue = (layer, key, v) => {
    const next = { endpoint, options: { ...values }, providerOptions: { ...po } };
    const target = layer === 'options' ? next.options : (next.providerOptions[endpoint] = { ...(po[endpoint] || {}) });
    if (v === undefined) delete target[key]; else target[key] = v;
    if (layer === 'providerOptions' && !Object.keys(next.providerOptions[endpoint] || {}).length) delete next.providerOptions[endpoint];
    write(next);
  };

  const head = html`<div class="flex items-start justify-between gap-2">
    <div class="min-w-0">
      <div class=${titleCls}>Model options</div>
    </div>
    <${Button} kind="ghost" busy=${phase === 'loading' && !!caps} disabled=${phase === 'loading'} onClick=${() => load(true)}
      title="Read the options this model takes again"><${Icon} name="refresh" size=${14} /> <span class="hidden sm:inline">Refresh</span></${Button}>
  </div>`;

  if (!caps) {
    return html`<div class="flex flex-col gap-2" aria-busy=${phase === 'loading'}>${head}
      ${phase === 'loading' && html`<p class="text-xs text-muted flex items-center gap-2" role="status"><${Spinner} size=${12} />
        ${slow ? 'Still checking which options this model takes.' : 'Checking which options this model takes…'}</p>`}
      ${phase === 'error' && html`<div class="flex items-center gap-2 text-xs text-bad" role="alert"><span class="flex-1">Could not check the options: ${err}</span>
        <${Button} kind="ghost" onClick=${() => load(false)}>Retry</${Button}></div>`}
    </div>`;
  }

  const pinnable = caps.endpoints.filter((e) => e.pinnable);
  const endpointOptions = [{ value: '', text: 'Automatic — provider chooses' },
    ...pinnable.map((e) => ({ value: e.slug, text: e.name && e.name !== e.slug ? `${e.name} · ${e.slug}` : e.slug }))];
  if (endpoint && !pinnable.some((e) => e.slug === endpoint)) endpointOptions.push({ value: endpoint, text: `${endpoint} — unavailable` });

  return html`<div class="flex flex-col gap-3" aria-busy=${phase === 'loading'}>
    ${head}
    ${phase === 'error' && html`<div class="flex items-center gap-2 text-xs text-bad" role="alert"><span class="flex-1">Could not check the options: ${err}. Your values are kept.</span>
      <${Button} kind="ghost" onClick=${() => load(false)}>Retry</${Button}></div>`}
    ${caps.status === 'unsupported' && html`<p class="text-xs text-muted" role="status">${caps.reason || 'This model reports no options, so the provider defaults apply.'}</p>`}
    ${caps.status === 'endpoint_unavailable' && html`<p class="text-xs text-bad" role="alert">${caps.aggregated
      ? `The upstream ${endpoint} no longer serves this model. Choose another, or Automatic.`
      : `This provider does not route between upstreams; remove the pin before sending.`}</p>`}

    ${caps.aggregated && (caps.endpoints.length > 0 || endpoint) && html`<label class="flex flex-col gap-1">
      <span class="text-xs text-muted">Generation endpoint</span>
      <${Select} label="Generation endpoint" value=${endpoint} options=${endpointOptions} disabled=${phase === 'loading'}
        onChange=${(v) => write({ endpoint: v, options: values, providerOptions: po })} />
    </label>`}

    ${caps.options.length > 0 && html`<div class="grid grid-cols-2 gap-2.5">
      ${caps.options.map((d) => html`<${OptionControl} key=${'o:' + endpoint + ':' + d.key} d=${d} value=${values[d.key]} onSet=${(v) => setValue('options', d.key, v)} />`)}
    </div>`}

    ${caps.aggregated && html`<div class="flex flex-col gap-2">
      <div class="text-xs text-muted">Provider-specific options</div>
      ${!endpoint && html`<p class="text-xs text-faint">Choose a generation endpoint to set options only that upstream takes.</p>`}
      ${endpoint && caps.providerOptions.length > 0 && html`<div class="grid grid-cols-2 gap-2.5">
        ${caps.providerOptions.map((d) => html`<${OptionControl} key=${'p:' + endpoint + ':' + d.key} d=${d} value=${(po[endpoint] || {})[d.key]} onSet=${(v) => setValue('providerOptions', d.key, v)} />`)}
      </div>`}
      ${endpoint && caps.providerOptions.length === 0 && caps.status === 'ready' && html`<p class="text-xs text-faint">${endpoint} takes no provider-specific option NusaShell can send.</p>`}
      ${caps.unavailable.length > 0 && html`<details class="text-xs text-faint">
        <summary class="cursor-pointer">Not offered (${caps.unavailable.length})</summary>
        <ul class="mt-1 flex flex-col gap-0.5">${caps.unavailable.map((u) => html`<li class="[overflow-wrap:anywhere]"><span class="font-mono">${u.key}</span> — ${u.reason}</li>`)}</ul>
      </details>`}
    </div>`}
    ${kind === 'speech' && caps.options.length === 0 && caps.status === 'ready' && html`<p class="text-xs text-faint">This speech model takes no editable voice, speed, or instruction options.</p>`}
  </div>`;
}

// generationSummary is the chip's one-line answer to "what is set": the
// call-owned params first, then up to two of the capability option values.
// Empty pieces drop out; nothing set reads "Default".
export function generationSummary(kind, params, options) {
  const p = params || {};
  const opts = (options && options.options) || {};
  const parts = [];
  if (kind === 'image') {
    if (p.aspectRatio) parts.push(p.aspectRatio);
    if (p.count > 1) parts.push('×' + p.count);
    if (p.size) parts.push(p.size);
  } else if (kind === 'video') {
    if (p.aspectRatio) parts.push(p.aspectRatio);
    if (p.resolution) parts.push(p.resolution);
    if (p.duration) parts.push(p.duration + 's');
    if (typeof p.generateAudio === 'boolean') parts.push(p.generateAudio ? 'audio on' : 'audio off');
  }
  const values = Object.values(opts).slice(0, 2).map((v) => String(v));
  parts.push(...values);
  return parts.length ? parts.join(' · ') : 'Default';
}

// StudioModelSelect is the generation panel's first section: every catalog
// model of the room's medium, grouped by provider — plus the Settings
// role's own pick, marked, even when the catalog never typed it (id-exact
// resolution accepts an untyped model, so the list must too). A pick goes
// through setStudioModel, which rebinds model and options in one patch.
function StudioModelSelect({ room, kind }) {
  const s = useStore();
  const sel = selection(room);
  const role = studioSeed(room, kind).role;
  const rolePick = role.assigned && role.resolved ? { providerId: role.providerId, modelId: role.modelId } : null;
  const groups = [];
  let flat = 0;
  for (const p of [...(s.providers.items || [])].sort(studioByName)) {
    if (p.broken) continue;
    const models = (p.models || []).filter((m) => m.modelType === kind);
    if (rolePick && p.id === rolePick.providerId) {
      const rm = (p.models || []).find((m) => m.id === rolePick.modelId);
      if (rm && (!rm.modelType || rm.modelType === kind) && !models.some((m) => m.id === rm.id)) models.push(rm);
    }
    if (!models.length) continue;
    models.sort(studioByName);
    flat += models.length;
    groups.push({
      label: p.name || p.id,
      options: models.map((m) => ({
        value: p.id + '\n' + m.id,
        text: (m.name || m.id) + (rolePick && p.id === rolePick.providerId && m.id === rolePick.modelId ? ' · from Settings' : ''),
      })),
    });
  }
  const value = sel.providerId && sel.modelId ? sel.providerId + '\n' + sel.modelId : '';
  // A pick the list does not offer — the thread default leaking onto an
  // unseeded room — still reads as itself rather than as the first row.
  if (value && !groups.some((g) => g.options.some((o) => o.value === value))) {
    const m = studioModel(room);
    const pname = (s.providers.items || []).find((p) => p.id === sel.providerId);
    groups.push({ label: 'Current', options: [{ value, text: `${pname?.name || sel.providerId} / ${m?.name || sel.modelId} · current` }] });
  }
  return html`<div class="flex flex-col gap-2">
    <div class=${titleCls}>Model</div>
    <${Select} dense search=${flat > 8} label="Model" class="min-w-0!" value=${value} options=${groups}
      onChange=${(v) => { const [providerId, modelId] = v.split('\n'); setStudioModel(room, providerId, modelId); }} />
  </div>`;
}

// GenerationPicker is the studio room's generation chip: a compact summary in
// the composer row, opening the model pick, the params, and the
// capability-checked options in one panel. Everything the request carries
// beyond the model lives here. The chip stands for any studio room with a
// model — speech included, whose panel may hold only the model pick.
export function GenerationPicker({ room }) {
  const kind = studioKind(room);
  const model = studioModel(room);
  const sel = selection(room);
  const mo = studioOptions(room);
  // Only a studio room reads its model's media capabilities. Every composer
  // mounts this chip, and a chat room's text model has none to read.
  const capsState = useStudioCaps(kind ? sel.providerId : '', kind ? sel.modelId : '', mo.endpoint || '');
  const [open, setOpen] = usePopoverOpen(!!model);
  const press = usePopoverTrigger(open, setOpen);
  if (!kind || !model) return null;
  const summary = generationSummary(kind, studioParams(room), mo);
  return html`<div class="relative min-w-0">
    <button type="button" onPointerDownCapture=${press.onPointerDownCapture} onClick=${press.onClick} aria-haspopup="dialog" aria-expanded=${open}
      title=${summary} aria-label=${'Generation: ' + summary}
      class="flex min-w-0 items-center gap-1.5 h-8 px-2.5 rounded-lg text-[13px] text-muted hover:text-fg hover:bg-hover max-w-[40vw] sm:max-w-56">
      <${Icon} name="sliders" size=${15} class="shrink-0" />
      <span class="truncate">${summary}</span>
    </button>
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="top-start" label="Generation" class="sm:w-[420px]">
      <${GenerationBody} room=${room} kind=${kind} capsState=${capsState} />
    </${Popover}>
  </div>`;
}

// GenerationBody is everything the generation picker's popover shows: the
// model select, the parameter grid, and the capability-checked options in
// the same wrapper. The picker keeps the trigger, the summary, and the
// caps read; its result arrives as capsState.
export function GenerationBody({ room, kind, capsState }) {
  return html`<div class="flex flex-col gap-4 px-3 py-3">
    <${StudioModelSelect} room=${room} kind=${kind} />
    <${StudioParams} room=${room} kind=${kind} />
    <${StudioOptions} room=${room} kind=${kind} capsState=${capsState} />
  </div>`;
}
