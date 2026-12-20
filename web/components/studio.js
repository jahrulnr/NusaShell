// Studio generation controls: the call-owned request fields (params) and
// the model's capability-checked media options. They stage on the room's
// selection and ride the next send/edit; unlike Settings → Models, nothing
// here writes the provider catalog.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore } from '../lib/store.js';
import { selection, setSelection, setStudioModel, studioByName, studioKind, studioModel, studioOptions, studioParams, studioSeed } from '../lib/chat.js';
import { classifyStudioParams, descriptorUsable, ensureStudioCaps, peekStudioCaps, studioModelServes, studioParamNoticeText } from '../lib/studio-capabilities.js';
import { Icon } from './icons.js';
import { cx, Button, Select, Spinner, Popover, usePopoverOpen, usePopoverTrigger } from './ui.js';
import { OptionControl } from './media-options.js';

const inputCls = 'h-8 min-w-0 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full';
const titleCls = 'text-[11px] uppercase tracking-wide text-faint';

function setParams(room, patch) {
  setSelection(room, { studioParams: { ...studioParams(room), ...patch } });
}

function ParamSelect({ room, field, label, values, numeric = false }) {
  const cur = studioParams(room)[field];
  return html`<label class="flex min-w-0 flex-col gap-1">
    <span class="text-xs text-muted">${label}</span>
    <${Select} label=${label} class="min-w-0!" value=${String(cur ?? '')} options=${[{ value: '', text: 'Default' }, ...values.map((v) => ({ value: String(v), text: String(v) }))]}
      onChange=${(v) => setParams(room, { [field]: numeric ? Number(v || 0) : v })} />
  </label>`;
}

// ParamText commits on blur/enter like the option controls, so a half-typed
// value does not become part of a send by accident. min/max bound numeric
// kinds; string kinds take maxLength as the descriptor's UTF-8 byte limit
// (0 = the shared 512-byte ceiling) beside StudioParams' own 32-code-point cap.
const utf8 = new TextEncoder();
const codePoints = (s) => [...s].length;
const utf8Bytes = (s) => utf8.encode(s).length;
const PARAM_STRING_POINTS = 32;
const PARAM_STRING_BYTES = 512;
function ParamText({ room, field, label, placeholder = '', numeric = false, min = 0, max = 0, maxLength = 0 }) {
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
      if (codePoints(t) > PARAM_STRING_POINTS) { setBad(`At most ${PARAM_STRING_POINTS} characters.`); return; }
      const limit = maxLength > 0 ? maxLength : PARAM_STRING_BYTES;
      if (utf8Bytes(t) > limit) { setBad(`At most ${limit} bytes.`); return; }
      setBad(''); setParams(room, { [field]: t }); return;
    }
    const n = Number(t);
    const range = max && min ? ` from ${min} to ${max}` : max ? ` up to ${max}` : min ? ` from ${min}` : '';
    if (!Number.isInteger(n) || n < min || (max && n > max)) { setBad(`Enter a whole number${range}.`); return; }
    setBad(''); setParams(room, { [field]: n });
  };
  return html`<label class="flex min-w-0 flex-col gap-1">
    <span class="text-xs text-muted">${label}</span>
    <input class=${cx(inputCls, bad && 'border-bad')} value=${text} placeholder=${placeholder || 'Default'} inputmode=${numeric ? 'numeric' : 'text'}
      aria-invalid=${!!bad} onInput=${(e) => setText(e.target.value)} onChange=${commit} />
    ${bad && html`<span class="text-xs text-bad">${bad}</span>`}
  </label>`;
}

// The call-owned fields each studio kind can set, in display order. Which
// of them render is the server report's call: a field appears only while a
// ready capabilities answer marks it supported, drawn with the reported
// descriptor's own label, choices, and bounds — never a hard-coded list.
const PARAM_FIELDS = { image: ['aspectRatio', 'size', 'count'], video: ['aspectRatio', 'resolution', 'duration', 'generateAudio'] };

// paramControl draws one supported field from its descriptor.
function paramControl(room, field, d) {
  const label = d?.label || field;
  switch (d?.type) {
    case 'enum':
      return html`<${ParamSelect} room=${room} field=${field} label=${label} values=${d.values || []} />`;
    case 'integer':
    case 'number':
      if (Array.isArray(d.values) && d.values.length) return html`<${ParamSelect} room=${room} field=${field} label=${label} values=${d.values} numeric />`;
      return html`<${ParamText} room=${room} field=${field} label=${label} numeric min=${d.min ?? 0} max=${d.max ?? 0} />`;
    case 'boolean': {
      const cur = studioParams(room)[field];
      return html`<label class="flex min-w-0 flex-col gap-1">
        <span class="text-xs text-muted">${label}</span>
        <${Select} label=${label} class="min-w-0!" value=${cur === null || cur === undefined ? '' : String(cur)} options=${[
          { value: '', text: 'Default' }, { value: 'true', text: 'On' }, { value: 'false', text: 'Off' }]}
          onChange=${(v) => setParams(room, { [field]: v === '' ? null : v === 'true' })} />
      </label>`;
    }
    case 'string':
      return html`<${ParamText} room=${room} field=${field} label=${label} maxLength=${d.maxLength || 0} />`;
    default:
      return null;
  }
}

function StudioParams({ room, kind, capsState }) {
  if (kind === 'speech' || kind === 'music') return null;
  const { caps, phase } = capsState || {};
  // No ready report, no controls — and no claim that staged values are
  // invalid either; only a ready answer can say that.
  if (phase !== 'ready' || !caps) return null;
  const report = caps.studio?.parameters || {};
  const params = studioParams(room);
  const controls = (PARAM_FIELDS[kind] || [])
    .filter((f) => report[f]?.status === 'supported' && descriptorUsable(report[f].descriptor))
    .map((f) => paramControl(room, f, report[f].descriptor))
    .filter(Boolean);
  // Unknown or missing evidence warns but may send; explicit unsupported
  // evidence or a value outside it blocks until reset. Reset clears only
  // the blocked keys — unverified values stay exactly as the owner staged
  // them, including across a model or endpoint change.
  const classes = classifyStudioParams(params, report, kind);
  const unverifiedText = studioParamNoticeText('unverified', classes.unverified);
  const blockedText = studioParamNoticeText('blocked', classes.blocked);
  if (!controls.length && !unverifiedText && !blockedText) return null;
  const resetBlocked = () => {
    const next = { ...params };
    for (const key of classes.blocked) next[key] = key === 'generateAudio' ? null : key === 'count' || key === 'duration' ? 0 : '';
    setSelection(room, { studioParams: next });
  };
  return html`<div class="flex flex-col gap-2">
    <div class=${titleCls}>Parameters</div>
    ${blockedText && html`<div class="flex items-center gap-2 text-xs text-bad" role="alert">
      <span class="flex-1">${blockedText}</span>
      <${Button} kind="ghost" onClick=${resetBlocked}>Reset</${Button}>
    </div>`}
    ${unverifiedText && html`<div class="flex items-center gap-2 text-xs text-warn" role="status">
      <span class="flex-1">${unverifiedText}</span>
    </div>`}
    ${controls.length > 0 && html`<div class=${cx('grid grid-cols-2 gap-2.5', kind === 'image' && 'sm:grid-cols-3')}>
      ${controls}
    </div>`}
  </div>`;
}

// useStudioCaps is the capability read behind the generation chip: the
// shared cache in lib/studio-capabilities.js, so the chip and the
// thread-settings panel ask once for the same provider/model/endpoint —
// and a revisit shows the kept answer at once. The hook subscribes the
// store so a cache emission re-renders its consumers; a selection the
// cache has never seen reads as loading until its own answer lands, and a
// late answer can only ever land on its own key.
export function useStudioCaps(providerId, modelId, endpoint) {
  useStore();
  const ep = endpoint || '';
  const entry = peekStudioCaps(providerId, modelId, ep);
  // entry is a dependency so a cache wipe — a replaced provider catalog —
  // re-reads: its identity is the only signal the wipe leaves behind, and
  // ensure's own dedupe keeps the refire from reading twice.
  useEffect(() => {
    if (!entry || entry.phase !== 'loading') ensureStudioCaps(providerId, modelId, ep);
  }, [providerId, modelId, ep, entry]);
  const load = (refresh) => ensureStudioCaps(providerId, modelId, ep, refresh === true);
  if (!providerId || !modelId) return { caps: null, phase: 'idle', err: '', slow: false, load };
  if (!entry) return { caps: null, phase: 'loading', err: '', slow: false, load };
  return { caps: entry.caps, phase: entry.phase, err: entry.err, slow: entry.slow, load };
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
// model that positively serves the room's medium, grouped by provider —
// broken providers stay out, and the Settings role's own pick is marked
// when it is the resolved one. A pick goes through setStudioModel, which
// rebinds model and options in one patch.
function StudioModelSelect({ room, kind }) {
  const s = useStore();
  const sel = selection(room);
  const role = studioSeed(room, kind).role;
  const rolePick = role.assigned && role.resolved ? { providerId: role.providerId, modelId: role.modelId } : null;
  const groups = [];
  let flat = 0;
  for (const p of [...(s.providers.items || [])].sort(studioByName)) {
    if (p.broken) continue;
    const models = (p.models || []).filter((m) => studioModelServes(m, kind));
    if (!models.length) continue;
    models.sort(studioByName);
    flat += models.length;
    groups.push({
      label: p.name || p.id,
      options: models.map((m) => ({
        value: p.id + '\n' + m.id,
        text: (m.name || m.id) + (rolePick && p.id === rolePick.providerId && m.id === rolePick.modelId ? ' · from Settings' : ''),
        search: m.id,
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
    <${StudioParams} room=${room} kind=${kind} capsState=${capsState} />
    <${StudioOptions} room=${room} kind=${kind} capsState=${capsState} />
  </div>`;
}
