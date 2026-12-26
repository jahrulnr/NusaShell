// The options a media role's model runs with, edited where the role is
// picked (Settings → Models): an image or video model's generation
// options, and a speech or speech-to-text model's defaults. They are saved
// on the model in its provider, one model at a time.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { useFreshness } from '../lib/freshness.js';
import { Icon } from './icons.js';
import { Button, Select, Spinner, TextInput } from './ui.js';


// optionCount is how many values a model's saved options hold, across the
// top level and every upstream's provider options.
export const optionCount = (mo) => !mo ? 0 : Object.keys(mo.options || {}).length
  + Object.values(mo.providerOptions || {}).reduce((n, set) => n + Object.keys(set).length, 0);

// optionAccepts mirrors the server's descriptor check, so the editor flags
// what a request would refuse before anything is sent.
function optionAccepts(d, v) {
  switch (d.type) {
    case 'enum': return typeof v === 'string' && (d.values || []).includes(v);
    case 'boolean': return typeof v === 'boolean';
    case 'string': return typeof v === 'string' && new TextEncoder().encode(v).length <= (d.maxLength || 512);
    case 'integer': case 'number':
      return typeof v === 'number' && Number.isFinite(v) && (d.type !== 'integer' || Number.isInteger(v))
        && (d.min == null || v >= d.min) && (d.max == null || v <= d.max);
  }
  return false;
}

const showValue = (v) => (typeof v === 'string' ? `“${v}”` : String(v));

// What each medium's options are, in the owner's words: generation options
// ride every request; an audio default fills only what the call left empty.
const COPY = {
  image: { title: 'Image options', lead: 'Sent with every image this model makes.', group: 'Image settings' },
  video: { title: 'Video options', lead: 'Sent with every video this model makes.', group: 'Video settings' },
  speech: { title: 'Speech defaults', lead: 'Used when a thread does not choose its own.', group: 'Speech settings' },
  transcription: { title: 'Speech-to-text defaults', lead: 'Used when a thread does not choose its own.', group: 'Transcription settings' },
  music: { title: 'Music defaults', lead: 'Used when a thread does not choose its own.', group: 'Music settings' },
};

// MediaOptions edits one model's saved options and writes each change at
// once. Which options exist comes from the provider; a saved value the
// current selection does not take is shown for removal, because a request
// with it set stops instead of sending something unchecked. value is the
// model's mediaOptions as last saved; onSaved hears the stored result.
export function MediaOptions({ media, providerId, modelId, value, onSaved }) {
  const mo = value || {};
  const endpoint = mo.endpoint || '';
  const values = mo.options || {};
  const po = mo.providerOptions || {};
  const copy = COPY[media] || COPY.image;
  const [caps, setCaps] = useState(null);
  const [phase, setPhase] = useState('loading'); // loading | ready | error
  const [err, setErr] = useState('');
  const [slow, setSlow] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveErr, setSaveErr] = useState('');
  const flight = useRef(0);

  const load = async (refresh, quiet) => {
    const n = ++flight.current;
    if (!quiet) { setPhase('loading'); setErr(''); setSlow(false); }
    const timer = setTimeout(() => { if (n === flight.current) setSlow(true); }, 2500);
    try {
      const res = await api.mediaCapabilities(providerId, modelId, endpoint, refresh);
      if (n === flight.current) { setCaps(res); setPhase('ready'); }
    } catch (e) {
      // A quiet failure keeps the capabilities on screen; the saved values
      // and the owner's picks are untouched either way.
      if (n === flight.current && !quiet) { setErr(errorText(e)); setPhase('error'); }
    }
    clearTimeout(timer);
  };
  // A late answer for an earlier model or endpoint is dropped by the flight
  // counter; a new model starts from its own capabilities.
  useEffect(() => { setCaps(null); setSaveErr(''); }, [providerId, modelId]);
  useEffect(() => { load(false); }, [providerId, modelId, endpoint]);
  // Provider and setting changes elsewhere can change what this model
  // takes: re-read quietly (the provider record is always fresh; only the
  // live probe stays cached). No loading flash, no lost picks.
  useFreshness(['provider', 'setting'], () => { if (providerId && modelId) void load(false, true); });

  const write = async (next) => {
    const clean = { endpoint: next.endpoint || '', options: next.options || {}, providerOptions: {} };
    for (const [slug, s] of Object.entries(next.providerOptions || {})) if (Object.keys(s).length) clean.providerOptions[slug] = s;
    setSaving(true); setSaveErr('');
    try {
      const res = await api.saveMediaOptions(providerId, modelId, clean);
      onSaved(res.mediaOptions || null);
    } catch (e) { setSaveErr(errorText(e)); }
    setSaving(false);
  };
  const setValue = (layer, key, v) => {
    const next = { endpoint, options: { ...values }, providerOptions: { ...po } };
    const target = layer === 'options' ? next.options : (next.providerOptions[endpoint] = { ...(po[endpoint] || {}) });
    if (v === undefined) delete target[key]; else target[key] = v;
    write(next);
  };

  const head = html`<div class="flex items-start justify-between gap-2">
    <div class="min-w-0">
      <div class="text-sm font-medium flex items-center gap-2">${copy.title}
        ${saving && html`<span class="inline-flex items-center gap-1 text-xs text-faint font-normal" role="status"><${Spinner} size=${11} /> Saving…</span>`}</div>
      <div class="text-xs text-faint">${copy.lead} Empty leaves it to the provider.</div>
    </div>
    <${Button} kind="ghost" busy=${phase === 'loading' && !!caps} disabled=${phase === 'loading'} onClick=${() => load(true)}
      title="Read the options this model takes again"><${Icon} name="refresh" size=${14} /> <span class="hidden sm:inline">Refresh</span></${Button}>
  </div>`;
  const wrap = (body, busy) => html`<section class="flex flex-col gap-3 border-t border-line pt-3 sm:ml-11" aria-busy=${busy}>
    ${head}
    ${saveErr && html`<p class="text-xs text-bad" role="alert">Not saved: ${saveErr}</p>`}
    ${body}
  </section>`;

  if (!caps) {
    return wrap(html`
      ${phase === 'loading' && html`<p class="text-xs text-muted flex items-center gap-2" role="status"><${Spinner} size=${12} />
        ${slow ? 'Still checking which options this model takes.' : 'Checking which options this model takes…'}</p>`}
      ${phase === 'error' && html`<div class="flex items-center gap-2 text-xs text-bad" role="alert"><span class="flex-1">Could not check the options: ${err}</span>
        <${Button} kind="ghost" onClick=${() => load(false)}>Retry</${Button}></div>`}`, phase === 'loading');
  }

  const pinnable = caps.endpoints.filter((e) => e.pinnable);
  const unpinnable = caps.endpoints.length - pinnable.length;
  const endpointOptions = [{ value: '', text: 'Automatic — provider chooses' },
    ...pinnable.map((e) => ({ value: e.slug, text: e.name && e.name !== e.slug ? `${e.name} · ${e.slug}` : e.slug }))];
  if (endpoint && !pinnable.some((e) => e.slug === endpoint)) endpointOptions.push({ value: endpoint, text: `${endpoint} — unavailable` });

  // Saved values the current selection does not take — an unknown key or a
  // value its descriptor refuses; a request stops on them.
  const refused = (ds, set, layer) => Object.entries(set).filter(([k, v]) => {
    const d = ds.find((x) => x.key === k);
    return !d || !optionAccepts(d, v);
  }).map(([k, v]) => ({ layer, key: k, v }));
  const stale = [
    ...refused(caps.options, values, 'options'),
    ...(endpoint ? refused(caps.providerOptions, po[endpoint] || {}, 'providerOptions') : []),
  ];
  const usable = (ds, set) => Object.fromEntries(Object.entries(set).filter(([k, v]) => {
    const d = ds.find((x) => x.key === k);
    return d && optionAccepts(d, v);
  }));
  const shownValues = usable(caps.options, values);
  const shownPO = usable(caps.providerOptions, po[endpoint] || {});
  const dormant = Object.entries(po).filter(([slug]) => slug !== endpoint);
  const locked = phase === 'loading' || saving;

  return wrap(html`
    ${phase === 'error' && html`<div class="flex items-center gap-2 text-xs text-bad" role="alert"><span class="flex-1">Could not check the options: ${err}. Your values are kept.</span>
      <${Button} kind="ghost" onClick=${() => load(false)}>Retry</${Button}></div>`}
    ${caps.status === 'unsupported' && html`<p class="text-xs text-muted" role="status">${caps.reason || 'This model reports no options, so the provider defaults apply.'}</p>`}
    ${caps.status === 'endpoint_unavailable' && caps.aggregated && html`<p class="text-xs text-bad" role="alert">The upstream ${endpoint} no longer serves this model. Choose another, or Automatic.</p>`}
    ${caps.status === 'endpoint_unavailable' && !caps.aggregated && html`<div class="flex items-center gap-2 text-xs" role="alert">
      <span class="flex-1 text-bad [overflow-wrap:anywhere]">This model is pinned to upstream ${endpoint}, but this provider does not route between upstreams. Requests on this model stop until the pin is removed.</span>
      <${Button} kind="ghost" disabled=${saving} onClick=${() => write({ endpoint: '', options: values, providerOptions: po })}>Remove pin</${Button}>
    </div>`}

    ${caps.aggregated && (caps.endpoints.length > 0 || endpoint) && html`<label class="flex flex-col gap-1">
      <span class="text-xs text-muted">Generation endpoint</span>
      <${Select} label="Generation endpoint" value=${endpoint} options=${endpointOptions} disabled=${locked}
        onChange=${(v) => write({ endpoint: v, options: values, providerOptions: po })} />
      <span class="text-xs text-faint">Provider-specific options need a fixed upstream; Automatic lets the provider route and sends only options every upstream takes.${unpinnable ? ` ${unpinnable} upstream${unpinnable === 1 ? '' : 's'} cannot be pinned.` : ''}</span>
    </label>`}

    ${caps.options.length > 0 && html`<fieldset class="flex flex-col gap-2" disabled=${locked}>
      <legend class="sr-only">${copy.group}</legend>
      <div class="grid sm:grid-cols-2 gap-3">
        ${caps.options.map((d) => html`<${OptionControl} key=${'o:' + endpoint + ':' + d.key} d=${d} value=${shownValues[d.key]} onSet=${(v) => setValue('options', d.key, v)} />`)}
      </div>
    </fieldset>`}

    ${caps.aggregated && html`<fieldset class="flex flex-col gap-2" disabled=${locked}>
      <legend class="text-xs text-muted mb-1">Provider-specific options</legend>
      ${!endpoint && html`<p class="text-xs text-faint">Choose a generation endpoint to set options only that upstream takes.</p>`}
      ${endpoint && caps.providerOptions.length === 0 && caps.status === 'ready' && html`<p class="text-xs text-faint">${endpoint} takes no provider-specific option NusaShell can send.</p>`}
      ${endpoint && caps.providerOptions.length > 0 && html`<div class="grid sm:grid-cols-2 gap-3">
        ${caps.providerOptions.map((d) => html`<${OptionControl} key=${'p:' + endpoint + ':' + d.key} d=${d} value=${shownPO[d.key]} onSet=${(v) => setValue('providerOptions', d.key, v)} />`)}
      </div>`}
      ${caps.unavailable.length > 0 && html`<details class="text-xs text-faint">
        <summary class="cursor-pointer">Not offered (${caps.unavailable.length})</summary>
        <ul class="mt-1 flex flex-col gap-0.5">${caps.unavailable.map((u) => html`<li class="[overflow-wrap:anywhere]"><span class="font-mono">${u.key}</span> — ${u.reason}</li>`)}</ul>
      </details>`}
    </fieldset>`}

    ${stale.length > 0 && phase !== 'loading' && html`<div class="flex flex-col gap-1.5 rounded-lg border border-bad/40 p-2" role="alert">
      <div class="text-xs text-bad">Needs attention — ${endpoint ? `upstream ${endpoint}` : caps.aggregated ? 'Automatic' : 'this model'} does not take these saved options. Requests on this model stop until they are removed.</div>
      ${stale.map((x) => html`<div class="flex items-center gap-2 text-xs">
        <span class="flex-1 font-mono [overflow-wrap:anywhere]">${x.key} = ${showValue(x.v)}</span>
        <${Button} kind="ghost" disabled=${saving} onClick=${() => setValue(x.layer, x.key, undefined)}>Remove</${Button}>
      </div>`)}
    </div>`}
    ${dormant.length > 0 && html`<p class="text-xs text-faint">Saved for ${dormant.map(([slug, s]) => `${slug} (${Object.keys(s).length})`).join(', ')} — ${caps.aggregated ? `not sent while ${endpoint || 'Automatic'} is selected` : 'not sent, because this provider does not route between upstreams'}.</p>`}`, phase === 'loading');
}

// OptionControl renders one typed option. Empty is the provider default:
// the key is left out, which is not the same as sending a value such as
// "auto" or false. Text and numbers save when the field is left.
export function OptionControl({ d, value, onSet }) {
  const [text, setText] = useState(value === undefined ? '' : String(value));
  const [bad, setBad] = useState('');
  // adopted is the value the field last took from the document: an incoming
  // value replaces the text only while the text still equals it (or the
  // value itself), so a typed draft survives a quiet capabilities re-read.
  const adopted = useRef(value === undefined ? '' : String(value));
  useEffect(() => {
    const next = value === undefined ? '' : String(value);
    setText((t) => {
      const keep = t !== adopted.current && t !== next;
      if (!keep) adopted.current = next;
      return keep ? t : next;
    });
    setBad('');
  }, [value]);
  const help = html`${d.description && html`<span class="text-xs text-faint">${d.description}</span>`}
    ${d.warning && html`<span class="text-xs text-warn">${d.warning}</span>`}`;
  const label = d.label || d.key;
  if (d.type === 'enum' || d.type === 'boolean') {
    const opts = d.type === 'enum'
      ? [{ value: '', text: 'Provider default (omit)' }, ...d.values.map((v) => ({ value: v, text: v === 'auto' ? 'Auto (send auto)' : v }))]
      : [{ value: '', text: 'Provider default (omit)' }, { value: 'true', text: 'On (send true)' }, { value: 'false', text: 'Off (send false)' }];
    const cur = value === undefined ? '' : String(value);
    return html`<label class="flex min-w-0 flex-col gap-1">
      <span class="text-xs text-muted">${label}</span>
      <${Select} label=${label} value=${cur} options=${opts}
        onChange=${(v) => onSet(v === '' ? undefined : d.type === 'boolean' ? v === 'true' : v)} />
      ${help}
    </label>`;
  }
  const numeric = d.type === 'integer' || d.type === 'number';
  const commit = () => {
    const t = numeric ? text.trim() : text;
    const was = value === undefined ? '' : String(value);
    if (t === was) { setBad(''); return; }
    if (t === '') { setBad(''); onSet(undefined); return; }
    if (!numeric) {
      if (d.maxLength && new TextEncoder().encode(t).length > d.maxLength) { setBad(`At most ${d.maxLength} bytes.`); return; }
      setBad(''); onSet(t); return;
    }
    const n = Number(t);
    if (!Number.isFinite(n)) { setBad('Enter a number.'); return; }
    if (d.type === 'integer' && !Number.isInteger(n)) { setBad('Enter a whole number.'); return; }
    if ((d.min != null && n < d.min) || (d.max != null && n > d.max)) { setBad(`Enter a value from ${d.min ?? '−∞'} to ${d.max ?? '∞'}.`); return; }
    setBad(''); onSet(n);
  };
  const range = numeric && (d.min != null || d.max != null) ? ` (${d.min ?? '−∞'}–${d.max ?? '∞'})` : '';
  return html`<label class="flex min-w-0 flex-col gap-1">
    <span class="text-xs text-muted">${label}${range}</span>
    <${TextInput} invalid=${bad} value=${text} placeholder="Provider default" inputmode=${numeric ? (d.type === 'integer' ? 'numeric' : 'decimal') : 'text'}
      aria-invalid=${!!bad} onInput=${(e) => setText(e.target.value)} onChange=${commit} />
    ${bad && html`<span class="text-xs text-bad">${bad}</span>`}
    ${help}
  </label>`;
}
