// ElicitationCard: a request for input mid-turn — a form described by a
// JSON schema, a URL to visit, or a structured question with offered
// answers. One shell frames every mode: requester, message, deadline
// while pending, then the answer area or the recorded outcome.
import { html, useState } from '/vendor/preact/htm-preact.mjs';
import { answerElicitation } from '../lib/chat.js';
import { dismissAsk, openAsks } from '../lib/turn.js';
import { emit } from '../lib/store.js';
import { Icon } from './icons.js';
import { cx, Button, Select, Toggle } from './ui.js';
import { NumberField } from './fields.js';

const inputCls = 'h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full';

// choices lists a field's allowed values with their labels.
function choices(spec) {
  if (Array.isArray(spec.enum)) return spec.enum.map((v, i) => ({ value: v, label: spec.enumNames?.[i] || v }));
  if (Array.isArray(spec.oneOf)) return spec.oneOf.map((o) => ({ value: o.const, label: o.title || o.const }));
  return null;
}

function itemChoices(spec) {
  const items = spec.items || {};
  if (Array.isArray(items.enum)) return items.enum.map((v) => ({ value: v, label: v }));
  if (Array.isArray(items.anyOf)) return items.anyOf.map((o) => ({ value: o.const, label: o.title || o.const }));
  return [];
}

// drawnFields answers the schema's fields when the panel can draw every one of
// them, or null when it cannot. A field of a type the panel does not know is never
// drawn as a guess (a text box the schema never asked for): the question is then
// only its message, and decline is the answer.
const DRAWN = new Set(['string', 'number', 'integer', 'boolean', 'array']);
export function drawnFields(schema) {
  if (!schema || schema.type !== 'object') return null;
  const entries = Object.entries(schema.properties || {});
  const known = (s) => !!s && (DRAWN.has(s.type) || Array.isArray(s.enum) || Array.isArray(s.oneOf));
  return entries.every(([, s]) => known(s)) ? entries : null;
}

function Field({ rid, name, spec, required, value, onChange }) {
  const label = spec.title || name;
  const opts = choices(spec);
  const id = `eli-${rid}-${name}`;
  let control;
  if (spec.type === 'boolean') {
    return html`<label class="flex items-center justify-between gap-3 py-1">
      <span>${label}${spec.description && html`<span class="block text-xs text-faint">${spec.description}</span>`}</span>
      <${Toggle} checked=${!!value} onChange=${onChange} label=${label} />
    </label>`;
  }
  if (spec.type === 'array') {
    const list = Array.isArray(value) ? value : [];
    control = html`<div class="flex flex-wrap gap-1.5">
      ${itemChoices(spec).map((c) => {
        const on = list.includes(c.value);
        return html`<button type="button" key=${c.value} aria-pressed=${on}
          onClick=${() => onChange(on ? list.filter((x) => x !== c.value) : [...list, c.value])}
          class=${cx('h-7 px-2.5 rounded-full border text-xs', on ? 'border-accent bg-accent/15 text-fg' : 'border-line text-muted hover:bg-hover')}>${c.label}</button>`;
      })}
    </div>`;
  } else if (opts) {
    control = html`<${Select} label=${label} value=${value ?? ''} onChange=${(v) => onChange(v || undefined)}
      options=${[{ value: '', text: 'Choose…' }, ...opts.map((c) => ({ value: c.value, text: c.label }))]} />`;
  } else if (spec.type === 'number' || spec.type === 'integer') {
    control = html`<${NumberField} label=${label} width="w-24" optional integer=${spec.type === 'integer'} value=${value}
      min=${spec.minimum ?? -Infinity} max=${spec.maximum ?? Infinity} onChange=${(v) => onChange(v)} />`;
  } else {
    const secret = /password|secret|token/i.test(spec.format || name);
    control = html`<input id=${id} type=${secret ? 'password' : spec.format === 'email' ? 'email' : spec.format === 'uri' ? 'url' : 'text'}
      class=${inputCls} value=${value ?? ''} maxlength=${spec.maxLength} autocomplete="off"
      onInput=${(e) => onChange(e.target.value === '' ? undefined : e.target.value)} />`;
  }
  return html`<div class="flex flex-col gap-1">
    <label for=${id} class="text-xs text-muted">${label}${required && html`<span class="text-warn"> *</span>`}</label>
    ${control}
    ${spec.description && html`<span class="text-xs text-faint">${spec.description}</span>`}
  </div>`;
}

// questionSpec reads a mode "question" request into the controls it can
// draw, or null when the contract is not one the panel knows — an unknown
// answer type, a select without its options, options where none belong.
// The domain already refused those; this is the same fail-closed read.
const ANSWER_TYPES = new Set(['single_select', 'multi_select', 'free_text']);
function questionSpec(r) {
  const type = r.answerType;
  if (!ANSWER_TYPES.has(type)) return null;
  const options = (Array.isArray(r.options) ? r.options : []).filter((o) => o && typeof o.id === 'string' && typeof o.label === 'string');
  if (type === 'free_text') return options.length ? null : { type, options, allowCustom: false };
  return options.length >= 2 ? { type, options, allowCustom: !!r.allowCustom } : null;
}

// OptionRow is one offered answer: a full-width row with a drawn
// indicator — a circle for single_select, a square for multi_select —
// never a native input. The whole row is the button, so the label and
// its description are the hit target.
function OptionRow({ option, kind, on, onPick }) {
  const round = kind === 'radio';
  return html`<button type="button" role=${kind} aria-checked=${on} onClick=${onPick}
    class=${cx('flex items-start gap-2.5 w-full rounded-lg border px-3 py-2 text-left transition-colors',
      on ? 'border-accent bg-accent/10' : 'border-line hover:bg-hover')}>
    <span class=${cx('mt-0.5 size-4 shrink-0 border flex items-center justify-center',
      round ? 'rounded-full' : 'rounded-[5px]', on ? 'border-accent' : 'border-line')}>
      ${on && html`<span class=${cx('bg-accent', round ? 'size-1.5 rounded-full' : 'size-2.5 rounded-[2px]')}></span>`}
    </span>
    <span class="min-w-0">
      <span class="block text-[13px] font-medium break-words">${option.label}</span>
      ${option.description && html`<span class="block text-xs text-faint break-words mt-0.5">${option.description}</span>`}
    </span>
  </button>`;
}

// deadlineText says when a pending request dies, in the owner's words —
// relative while it is near, absolute once it is not. Rendered once; the
// card does not tick.
function deadlineText(expiresAt) {
  const t = Date.parse(expiresAt);
  if (Number.isNaN(t)) return '';
  const ms = t - Date.now();
  if (ms <= 0) return 'Expired';
  const mins = Math.round(ms / 60000);
  if (mins < 1) return 'Expires in under a minute';
  if (mins < 60) return `Expires in ${mins} min`;
  const hrs = Math.floor(mins / 60);
  const rest = mins % 60;
  if (hrs < 24) return `Expires in ${hrs} h${rest ? ` ${rest} min` : ''}`;
  return `Expires ${new Date(t).toLocaleString()}`;
}

// The closed card's one-line outcome. by === 'lead' is the only
// attribution the contract expects on screen — a fusion lead answering
// for its sidekick is never shown as the owner's own answer.
const CLOSED = {
  answered: 'Answered',
  declined: 'Declined',
  expired: 'Expired',
  withdrawn: 'Withdrawn — the turn ended before an answer.',
  unattended: 'Unanswered — there was no one to ask.',
  cancelled: 'Cancelled',
};

// SECRET_KEY keeps password-looking form fields out of the closed card:
// the field's name stays, its value never renders.
const SECRET_KEY = /password|secret|token|credential|apikey|api_key/i;

function scalarText(v) {
  if (v == null) return String(v);
  if (typeof v === 'object') {
    try { return JSON.stringify(v); } catch { return ''; }
  }
  return String(v);
}

// answerLines reads an accepted answer into readable rows. A question's
// canonical {selected, custom} resolves ids back to the option labels the
// owner saw; a form's arbitrary object lists its fields with secrets
// hidden. Raw JSON is never the primary rendering.
function answerLines(r, content) {
  if (!content || typeof content !== 'object' || Array.isArray(content)) return null;
  const out = [];
  if (r.mode === 'question') {
    const selected = Array.isArray(content.selected) ? content.selected : [];
    if (selected.length) {
      const labels = selected.map((id) => (r.options || []).find((o) => o.id === id)?.label || id);
      out.push({ label: 'Selected', value: labels.join(', ') });
    }
    const custom = typeof content.custom === 'string' ? content.custom.trim() : '';
    if (custom) out.push({ label: 'Custom answer', value: custom });
    return out.length ? out : null;
  }
  for (const [k, v] of Object.entries(content)) {
    out.push({ label: k, value: SECRET_KEY.test(k) ? '(hidden)' : scalarText(v) });
  }
  return out.length ? out : null;
}

export function ElicitationCard({ room, seg, more = false, showDecline = true }) {
  const r = seg.request || {};
  const pending = seg.status === 'pending';
  const isQuestion = r.mode === 'question';
  const isURL = r.mode === 'url';
  const q = isQuestion ? questionSpec(r) : null;
  const drawn = isQuestion || isURL ? null : drawnFields(r.schema);
  const props = Object.fromEntries(drawn || []);
  const required = r.schema?.required || [];
  const [values, setValues] = useState(() => {
    const v = {};
    for (const [k, s] of Object.entries(props)) if (s.default !== undefined) v[k] = s.default;
    return v;
  });
  // Question state: sel holds option ids (one for single_select, many
  // for multi_select); custom is the free-text or allowCustom answer.
  const [sel, setSel] = useState(() => []);
  const [custom, setCustom] = useState('');
  const missing = required.some((k) => values[k] === undefined || values[k] === '');
  let host = '';
  try { host = isURL ? new URL(r.url).host : ''; } catch {}

  // The content an accept would post, or null while the answer is not
  // yet valid — the domain's rules mirrored: single_select is one option
  // XOR one custom, multi_select needs at least one option with custom
  // only alongside, free_text is the trimmed custom alone. Option order
  // in `selected` follows the offered order, the order the domain keeps.
  const buildContent = () => {
    if (!q) return null;
    const trimmed = custom.trim();
    if (q.type === 'free_text') return trimmed ? { custom: trimmed } : null;
    const selected = q.options.filter((o) => sel.includes(o.id)).map((o) => o.id);
    if (q.type === 'single_select') {
      if (selected.length === 1 && !trimmed) return { selected };
      if (!selected.length && trimmed && q.allowCustom) return { custom: trimmed };
      return null;
    }
    if (!selected.length) return null;
    const out = { selected };
    if (q.allowCustom && trimmed) out.custom = trimmed;
    return out;
  };
  const content = buildContent();

  const pick = (id) => {
    if (q.type === 'single_select') {
      // The domain is XOR: choosing the option drops the custom text,
      // and typing custom drops the option — one answer channel at a time.
      setSel(sel.includes(id) ? [] : [id]);
      setCustom('');
    } else {
      setSel(sel.includes(id) ? sel.filter((x) => x !== id) : [...sel, id]);
    }
  };
  const typeCustom = (v) => {
    setCustom(v);
    if (q?.type === 'single_select' && v) setSel([]);
  };

  const submit = (e) => {
    e?.preventDefault();
    if (isURL) { answerElicitation(room, seg, 'accept'); return; }
    if (q) {
      const c = buildContent();
      if (c) answerElicitation(room, seg, 'accept', c);
      return;
    }
    const form = {};
    for (const [k, v] of Object.entries(values)) if (v !== undefined && k in props) form[k] = v;
    answerElicitation(room, seg, 'accept', form);
  };

  const closed = !pending;
  const stateLabel = CLOSED[seg.status] || '';
  const lead = seg.by === 'lead' ? ' by the lead' : '';
  const lines = closed && seg.status === 'answered' ? answerLines(r, seg.content) : null;
  const canAnswer = isURL || !!q || !!drawn;
  const deadline = pending && r.expiresAt ? deadlineText(r.expiresAt) : '';

  return html`<form noValidate onSubmit=${submit} role=${pending ? 'alert' : null}
    class=${cx('rounded-xl border px-4 py-3 text-[13px]', pending ? 'border-accent/40 bg-accent/5' : 'border-line bg-panel')}>
    <div class="flex items-start gap-2.5">
      <${Icon} name=${isURL ? 'link' : 'message'} class=${pending ? 'text-accent mt-0.5' : 'text-faint mt-0.5'} />
      <div class="flex-1 min-w-0">
        <div class="font-medium break-words">${r.message || (isURL ? 'The agent asks you to open a page' : q ? 'The agent asks a question' : drawn ? 'The agent needs some input' : 'The agent asked for input this panel cannot draw')}</div>
        ${deadline && html`<div class="text-xs text-faint mt-0.5">${deadline}</div>`}
        ${closed && html`<div class="text-muted mt-1">
          ${stateLabel}${(seg.status === 'answered' || seg.status === 'declined' || seg.status === 'cancelled') ? lead : ''}
        </div>`}
        ${lines?.map((l) => html`<div key=${l.label} class="text-xs mt-1">
          <span class="text-faint">${l.label}:</span> <span class="text-fg break-words">${l.value}</span>
        </div>`)}
      </div>
    </div>
    ${pending && isURL && html`<div class="mt-2.5 flex flex-col gap-1.5">
      <a href=${r.url} target="_blank" rel="noopener noreferrer"
        class="self-start inline-flex items-center gap-1.5 h-8 px-3 rounded-lg border border-line hover:bg-hover">
        <${Icon} name="globe" size=${14} /> Open ${host}
      </a>
      <span class="text-xs text-faint break-all">${r.url}</span>
    </div>`}
    ${pending && q && html`<div class="mt-3 flex flex-col gap-2">
      ${q.type === 'free_text'
        ? html`<textarea aria-label=${r.message || 'Your answer'}
            class="w-full min-h-20 resize-y rounded-lg bg-raised border border-line px-2.5 py-2 text-[13px] outline-none focus:border-accent"
            placeholder="Type your answer" value=${custom} onInput=${(e) => setCustom(e.target.value)}></textarea>`
        : html`${q.options.map((o) => html`<${OptionRow} key=${o.id} option=${o}
            kind=${q.type === 'single_select' ? 'radio' : 'checkbox'} on=${sel.includes(o.id)} onPick=${() => pick(o.id)} />`)}
          ${q.allowCustom && html`<div class="flex flex-col gap-1">
            <label for=${`eli-${r.id}-custom`} class="text-xs text-muted">${q.type === 'single_select' ? 'Or write your own answer' : 'Add a custom answer'}</label>
            <input id=${`eli-${r.id}-custom`} class=${inputCls} value=${custom} placeholder="Type an answer"
              onInput=${(e) => typeCustom(e.target.value)} />
          </div>`}`}
    </div>`}
    ${pending && !isURL && !isQuestion && drawn && html`<div class="mt-3 flex flex-col gap-2.5">
      ${Object.entries(props).map(([k, s]) => html`<${Field} key=${k} rid=${r.id} name=${k} spec=${s} required=${required.includes(k)}
        value=${values[k]} onChange=${(v) => setValues({ ...values, [k]: v })} />`)}
    </div>`}
    ${pending && seg.error && html`<div class="mt-2 text-xs text-bad">${seg.error}</div>`}
    ${pending && html`<div class="flex flex-wrap justify-end gap-2 mt-3">
      ${showDecline && html`<${Button} kind="ghost" disabled=${!!seg.answering} busy=${seg.answering === 'decline'} onClick=${() => answerElicitation(room, seg, 'decline')}>Decline</${Button}>`}
      ${canAnswer && html`<${Button} type="submit" kind="primary"
        onClick=${(e) => { e.preventDefault(); submit(); }}
        disabled=${!!seg.answering || (isURL ? false : q ? !content : missing)} busy=${seg.answering === 'accept'}>${isURL ? 'I’m done' : more ? 'Next' : 'Submit'}</${Button}>`}
    </div>`}
  </form>`;
}

// QuestionDock stacks the questions the owner has not answered above the
// composer: a pending ask answers here, a closed one waits to be dismissed.
// Pages step with n of N; the transcript keeps only the answered ones.
export function QuestionDock({ room }) {
  const asks = openAsks(room);
  const [at, setAt] = useState(0);
  if (!asks.length) return null;
  const i = Math.min(at, asks.length - 1);
  const seg = asks[i];
  const r = seg.request || {};
  const step = (d) => setAt(Math.min(asks.length - 1, Math.max(0, i + d)));
  const pending = seg.status === 'pending';
  return html`<div data-question-dock class="mx-3 mb-2 flex flex-col gap-1.5 text-[13px]">
    <div class="flex items-center justify-end gap-1 text-xs text-muted">
      ${asks.length > 1 && html`<button type="button" aria-label="Previous question" disabled=${i === 0} onClick=${() => step(-1)}
        class="size-6 inline-flex items-center justify-center rounded hover:bg-hover disabled:opacity-40"><${Icon} name="chevronUp" size=${13} /></button>
      <span data-dock-count>${i + 1} of ${asks.length}</span>
      <button type="button" aria-label="Next question" disabled=${i === asks.length - 1} onClick=${() => step(1)}
        class="size-6 inline-flex items-center justify-center rounded hover:bg-hover disabled:opacity-40"><${Icon} name="chevronDown" size=${13} /></button>`}
      ${pending && html`<button type="button" aria-label="Skip question" title="Skip — do not answer" disabled=${!!seg.answering}
        onClick=${() => answerElicitation(room, seg, 'decline')}
        class="size-6 inline-flex items-center justify-center rounded hover:bg-hover disabled:opacity-40"><${Icon} name="minus" size=${13} /></button>`}
    </div>
    ${pending
      ? html`<${ElicitationCard} key=${r.id} room=${room} seg=${seg} more=${i < asks.length - 1} showDecline=${false} />`
      : html`<div key=${r.id} data-dock-closed class="rounded-xl border border-line bg-panel px-4 py-3 flex items-start gap-2.5">
          <${Icon} name="message" class="text-faint mt-0.5" />
          <div class="flex-1 min-w-0">
            <div class="font-medium break-words">${r.message || 'The agent asked a question'}</div>
            <div class="text-muted mt-1">${CLOSED[seg.status] || ''}</div>
          </div>
          <${Button} kind="ghost" onClick=${() => { dismissAsk(room, r.id); emit(); }}>Dismiss</${Button}>
        </div>`}
  </div>`;
}
