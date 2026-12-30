// Settings → Fusions: a lead and a sidekick paired in one thread. The lead
// is the runtime the owner talks to; it plans, reviews, and hands the
// hands-on work to one persistent sidekick through NusaShell's fusion tools.
// Each side is an agent (ACP) or a provider model (API), so any of the four
// pairings works. A thread picks a fusion in the composer's model picker.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, askConfirm } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { loadFusions, navigate } from '../lib/chat.js';
import { Icon } from './icons.js';
import { cx, Button, Checkbox, ErrorBlock, EmptyState, Field, PageHeader, Select, Spinner, TextInput } from './ui.js';
import { ModelPicker, sideLabel } from './pickers.js';
import { DefaultOptions } from './agent-options.js';
import { NO_SIDE, sideBody, sideFromPick, sidePicked, fusionSides, parseWaitTarget, waitEffectiveSeconds, WAIT_TARGET_DEFAULT_MINUTES, WAIT_UNLIMITED_DEFAULT } from '../lib/fusions.js';

const EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];
const cap = (s) => s[0].toUpperCase() + s.slice(1);
const kindOf = (side) => (side?.agentId ? 'ACP' : side?.providerId ? 'API' : '');
// CRITIC_ROOM_HINTS is the Room field's line for each choice, keyed by the
// value the select sends.
const CRITIC_ROOM_HINTS = {
  new: "Each review starts from nothing: the critic's room is emptied first, so an earlier review never influences the next one.",
  reuse: 'The critic keeps its earlier reviews, so it can check whether a finding was handled. Its context grows with every review.',
};
// The efforts a provider model side offers: the model's own set, else the scale.
const effortsOf = (s, side) => {
  const m = side?.providerId && s.providers.items.find((p) => p.id === side.providerId)?.models.find((x) => x.id === side.modelId);
  return m?.supportedEfforts?.length ? m.supportedEfforts : EFFORTS;
};

// sideMissing says when a side names an agent or a model the lists no longer
// hold — only once the lists have answered, never while they load.
function sideMissing(s, side) {
  if (side?.agentId) return s.agents.status === 'ready' && !s.agents.items.some((a) => a.id === side.agentId);
  if (side?.providerId) {
    return s.providers.status === 'ready' && !s.providers.items.find((p) => p.id === side.providerId)?.models.some((m) => m.id === side.modelId);
  }
  return false;
}

function SideChip({ role, side }) {
  const s = useStore();
  const missing = sideMissing(s, side);
  return html`<span class="flex items-center gap-1.5 min-w-0 text-xs">
    <span class="shrink-0 text-faint w-14">${role}</span>
    <span class="shrink-0 rounded px-1 border border-line text-2xs leading-4 text-faint">${kindOf(side)}</span>
    <span class=${cx('truncate', missing ? 'text-warn' : 'text-fg')}>${sideLabel(s, side)}${missing ? ' (not found)' : ''}</span>
  </span>`;
}

export function Fusions({ arg }) {
  const s = useStore();
  const fs = s.fusions;
  useEffect(() => { loadFusions(); }, []);
  // The editor keeps the first projection it was given: a remote save or
  // delete must not remount the form and lose a draft. The row it sends on
  // save is the frozen one, so a remote write still answers 409.
  const editRef = useRef({ id: null, row: null });
  if (editRef.current.id !== arg) editRef.current = { id: arg, row: null };
  if (arg && arg !== 'new') {
    const found = fs.items.find((f) => f.id === arg);
    if (found && !editRef.current.row) editRef.current.row = found;
  }
  const editing = arg === 'new' ? null : editRef.current.row || null;
  if (arg) {
    if (arg !== 'new' && !editing) {
      if (fs.status === 'loading') return html`<div class="flex items-center gap-2 text-muted"><${Spinner} /> Loading…</div>`;
      return html`<div>
        <${BackLink} />
        <${ErrorBlock} title="Fusion not found" message=${`No fusion named “${arg}”. It may have been deleted.`} />
      </div>`;
    }
    return html`<${FusionEditor} key=${arg} fusion=${editing} />`;
  }
  return html`<div>
    <${PageHeader} title="Fusions" desc="Two runtimes in one thread. The lead talks to you, plans, and reviews; one persistent sidekick does the hands-on work it hands off. A critic can check the plan and the result. Pick a fusion in a thread's model picker."
      action=${html`<${Button} kind="primary" class="shrink-0" onClick=${() => navigate('#/settings/fusions/new')}><${Icon} name="plus" size=${14} /> New</${Button}>`} />
    ${fs.status === 'loading' && !fs.items.length && html`<div class="flex flex-col gap-2">${[1, 2].map((i) => html`<div key=${i} class="skeleton h-[88px] rounded-xl"></div>`)}</div>`}
    ${fs.status === 'error' && html`<${ErrorBlock} title="Could not load fusions" message=${fs.error} onRetry=${loadFusions} />`}
    ${fs.status === 'ready' && !fs.items.length && html`<${EmptyState} icon="link" title="No fusions yet"
      desc="Pair a strong model as the lead with a cheaper one as the sidekick. The lead keeps the plan and the review; the sidekick implements, builds, and tests. Agents and API models mix freely."
      action=${html`<${Button} kind="primary" onClick=${() => navigate('#/settings/fusions/new')}>Create a fusion</${Button}>`} />`}
    <div class="flex flex-col gap-2">
      ${fs.items.map((f) => html`<a key=${f.id} href=${'#/settings/fusions/' + encodeURIComponent(f.id)}
        class="rounded-xl border border-line bg-panel hover:bg-hover px-3.5 py-3 flex items-start gap-3 min-w-0">
        <span class="shrink-0 size-9 inline-flex items-center justify-center rounded-lg bg-[color-mix(in_srgb,var(--accent)_14%,transparent)] text-accent">
          <${Icon} name="link" size=${18} />
        </span>
        <span class="flex-1 min-w-0 flex flex-col gap-1">
          <span class="font-medium truncate">${f.name}</span>
          ${f.description && html`<span class="text-xs text-muted line-clamp-2">${f.description}</span>`}
          ${fusionSides(f).map(([role, side]) => html`<${SideChip} key=${role} role=${role} side=${side} />`)}
        </span>
        <${Icon} name="chevronRight" size=${15} class="text-faint mt-1 shrink-0" />
      </a>`)}
    </div>
  </div>`;
}

function BackLink() {
  return html`<a href="#/settings/fusions" class="inline-flex items-center gap-1 mb-4 text-sm text-muted hover:text-fg">
    <${Icon} name="chevronLeft" size=${14} /> Fusions
  </a>`;
}


// pickerValue is a side in the model picker's own shape.
const pickerValue = (side) => (side.agentId ? { runtime: 'agent', agentId: side.agentId, modelId: side.modelId }
  : side.providerId ? { runtime: 'harness', providerId: side.providerId, modelId: side.modelId } : { runtime: '' });
// fromPicker is the picker's answer as a side.
const fromPicker = (v) => (v.runtime === 'agent' ? { agentId: v.agentId, providerId: '', modelId: v.modelId || '' }
  : { agentId: '', providerId: v.providerId, modelId: v.modelId });

// SideRuns is how a side runs, applied to every turn of the side: the reasoning
// effort of a provider model, the session options of an agent.
function SideRuns({ side, efforts, onChange }) {
  if (side.agentId) {
    return html`<div class="flex flex-col gap-2 min-w-0">
      <${DefaultOptions} id=${side.agentId} value=${side.options || []} model=${false} modelId=${side.modelId} action="Choose options"
        onChange=${(v) => onChange({ options: v })} />
      <p class="text-xs text-faint">Applied on this side's next turn. Mode, effort, and the rest the agent offers.</p>
    </div>`;
  }
  return html`<label class="flex flex-col gap-1 min-w-0 sm:w-56">
    <span class="text-xs text-muted">Reasoning effort</span>
    <${Select} dense label="Reasoning effort" class="w-full" value=${side.effort || ''}
      options=${[{ value: '', text: 'Model default' }, ...efforts.map((e) => ({ value: e, text: cap(e) }))]}
      onChange=${(v) => onChange({ effort: v })} />
  </label>`;
}

// SideCard picks one side of the fusion, and how that side runs. A side with
// onClear is optional: it can stay empty, and a picked one can be removed.
// children render inside "How it runs", under the side's own controls.
function SideCard({ title, desc, side, efforts, onPick, onRuns, onClear, children }) {
  const s = useStore();
  const pick = useRef();
  // Removing the side removes the button that was pressed, so focus goes back
  // to the picker beside it.
  const clear = () => { onClear(); pick.current?.querySelector('button')?.focus(); };
  const set = sidePicked(side);
  const missing = set && sideMissing(s, side);
  return html`<div class="rounded-xl border border-line bg-panel px-4 py-3.5 flex flex-col gap-3">
    <div>
      <div class="flex items-center gap-2">
        <span class="text-sm font-medium">${title}</span>
        ${set && html`<span class="rounded px-1 border border-line text-2xs leading-4 text-faint">${kindOf(side)}</span>`}
        ${onClear && html`<span class="text-xs text-faint">Optional</span>`}
      </div>
      <p class="text-xs text-muted mt-0.5">${desc}</p>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <div ref=${pick} class="rounded-lg border border-line bg-raised min-w-0 max-w-full">
        <${ModelPicker} simple optional=${!!onClear} placement="bottom-start" value=${pickerValue(side)} onPick=${(v) => onPick(sideFromPick(side, fromPicker(v)))} />
      </div>
      ${!set && !onClear && html`<span class="text-xs text-warn">Required</span>`}
      ${set && onClear && html`<${Button} aria-label=${`Remove the ${title.toLowerCase()}`} onClick=${clear}>Remove</${Button}>`}
      ${missing && html`<span class="text-xs text-warn">Not found any more — pick another.</span>`}
    </div>
    ${set && html`<div class="flex flex-col gap-2 border-t border-line pt-3">
      <span class="text-xs font-medium">How it runs</span>
      <${SideRuns} side=${side} efforts=${efforts} onChange=${onRuns} />
      ${children}
    </div>`}
  </div>`;
}

// FusionEditor edits one fusion on its own page. Nothing is stored until
// Save; an edit reaches every thread on the fusion from its next turn.
function FusionEditor({ fusion }) {
  const s = useStore();
  const isNew = !fusion;
  const [f, setF] = useState(() => ({
    name: fusion?.name || '',
    description: fusion?.description || '',
    lead: { ...NO_SIDE, ...(fusion?.lead || {}) },
    sidekick: { ...NO_SIDE, ...(fusion?.sidekick || {}) },
    critic: { ...NO_SIDE, ...(fusion?.critic || {}) },
    criticRoom: fusion?.criticRoom || 'new',
    waitTarget: String(fusion?.waitTargetMinutes ?? WAIT_TARGET_DEFAULT_MINUTES),
    waitUnlimited: fusion?.waitUnlimitedWithProgress ?? WAIT_UNLIMITED_DEFAULT,
  }));
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [waitError, setWaitError] = useState(false);
  const set = (patch) => setF((x) => ({ ...x, ...patch }));
  const waitMinutes = parseWaitTarget(f.waitTarget);
  const waitOk = waitMinutes !== null;
  const effectiveWait = waitOk ? waitEffectiveSeconds(waitMinutes) : null;
  const body = { name: f.name, description: f.description, lead: sideBody(f.lead), sidekick: sideBody(f.sidekick),
    critic: sidePicked(f.critic) ? sideBody(f.critic) : null,
    criticRoom: f.criticRoom,
    waitTargetMinutes: waitMinutes, waitUnlimitedWithProgress: f.waitUnlimited };
  const saved = fusion && { name: fusion.name, description: fusion.description, lead: sideBody({ ...NO_SIDE, ...fusion.lead }), sidekick: sideBody({ ...NO_SIDE, ...fusion.sidekick }),
    critic: sidePicked(fusion.critic) ? sideBody({ ...NO_SIDE, ...fusion.critic }) : null,
    criticRoom: fusion.criticRoom || 'new',
    waitTargetMinutes: fusion.waitTargetMinutes ?? WAIT_TARGET_DEFAULT_MINUTES,
    waitUnlimitedWithProgress: fusion.waitUnlimitedWithProgress ?? WAIT_UNLIMITED_DEFAULT };
  const dirty = isNew || JSON.stringify(saved) !== JSON.stringify(body);
  const pairing = sidePicked(f.lead) && sidePicked(f.sidekick)
    ? `${kindOf(f.lead)} lead · ${kindOf(f.sidekick)} sidekick${sidePicked(f.critic) ? ` · ${kindOf(f.critic)} critic` : ''}` : '';

  const save = async (e) => {
    e?.preventDefault();
    if (busy) return;
    if (!f.name.trim()) { setError('Give the fusion a name.'); return; }
    if (!sidePicked(f.lead) || !sidePicked(f.sidekick)) { setError('Pick both a lead and a sidekick.'); return; }
    if (!waitOk) { setWaitError(true); return; }
    setBusy('save');
    setError('');
    setWaitError(false);
    try {
      const payload = { ...body, ...(fusion ? { updatedAt: fusion.updatedAt } : {}) };
      await (isNew ? api.createFusion(payload) : api.saveFusion(fusion.id, payload));
      await loadFusions();
      navigate('#/settings/fusions');
    } catch (err) { setError(errorText(err)); }
    setBusy('');
  };
  const remove = async () => {
    if (!await askConfirm({ title: `Delete ${fusion.name}?`, body: 'Threads on this fusion run on their lead alone from their next turn. Their sidekick and critic threads leave the thread list then and stay available for the lead to read or export for 24 hours before cleanup.', confirm: 'Delete', danger: true })) return;
    setBusy('delete');
    try {
      await api.deleteFusion(fusion.id);
      await loadFusions();
      navigate('#/settings/fusions');
    } catch (err) { setError(errorText(err)); setBusy(''); }
  };
  // resetWait restores only the two wait drafts to the defaults — it is a
  // draft change like any other, never a save.
  const resetWait = () => {
    set({ waitTarget: String(WAIT_TARGET_DEFAULT_MINUTES), waitUnlimited: WAIT_UNLIMITED_DEFAULT });
    setWaitError(false);
  };

  return html`<form noValidate onSubmit=${save} class="pb-24 sm:pb-0">
    <${BackLink} />
    <${PageHeader} title=${f.name.trim() || (isNew ? 'New fusion' : fusion.name)} desc=${pairing || 'Lead and sidekick'}
      lead=${html`<span class="size-9 inline-flex items-center justify-center rounded-lg bg-[color-mix(in_srgb,var(--accent)_14%,transparent)] text-accent">
        <${Icon} name="link" size=${18} />
      </span>`} />

    <div class="flex flex-col gap-5">
      <div class="grid sm:grid-cols-[1fr_1.4fr] gap-5">
        <${Field} label="Name">
          <${TextInput} value=${f.name} maxLength=${40} placeholder="e.g. Opus + Luna" onInput=${(e) => set({ name: e.target.value })} />
        </${Field}>
        <${Field} label="Description" hint="One line the model picker shows.">
          <${TextInput} value=${f.description} maxLength=${160} placeholder="What the pair is for" onInput=${(e) => set({ description: e.target.value })} />
        </${Field}>
      </div>

      <${SideCard} title="Lead" side=${f.lead} efforts=${effortsOf(s, f.lead)} onPick=${(v) => set({ lead: v })} onRuns=${(p) => set({ lead: { ...f.lead, ...p } })}
        desc="Talks to you. Owns the plan, the decisions, the review, and anything that needs your authority — commits, pushes, secrets. Use a strong model: it judges, decides, and reviews, so its mistakes cost the most." />

      <div class="flex items-center gap-2 -my-2 px-4 text-xs text-faint">
        <${Icon} name="arrowUp" size=${12} class="rotate-180" /> briefs go down, reports come back up
      </div>

      <${SideCard} title="Sidekick" side=${f.sidekick} efforts=${effortsOf(s, f.sidekick)} onPick=${(v) => set({ sidekick: v })} onRuns=${(p) => set({ sidekick: { ...f.sidekick, ...p } })}
        desc="Does the hands-on work the lead hands it: implementation, builds, tests, verification. It keeps its context across handoffs, works in the same folders, and never talks to you. A medium-to-low model that can code fits: it does the most work, so a cheaper model saves the most here." />

      <${SideCard} title="Critic" side=${f.critic} efforts=${effortsOf(s, f.critic)} onPick=${(v) => set({ critic: v })} onRuns=${(p) => set({ critic: { ...f.critic, ...p } })}
        onClear=${() => set({ critic: { ...NO_SIDE } })}
        desc="Reviews the plan and the finished change, and only reports: it is told not to change the project. Use a strong model from a different family than the sidekick: a weak or same-family critic misses the same things, and a wrong critique costs a second round of work.">
        <div class="flex flex-col gap-1 min-w-0">
          <label class="flex flex-col gap-1 min-w-0 sm:w-56">
            <span class="text-xs text-muted">Room</span>
            <${Select} dense label="Room" class="w-full" value=${f.criticRoom} describedBy="fusion-critic-room-hint"
              options=${[{ value: 'new', text: 'New room' }, { value: 'reuse', text: 'Reuse room' }]}
              onChange=${(v) => set({ criticRoom: v })} />
          </label>
          <p id="fusion-critic-room-hint" class="text-xs text-faint">${CRITIC_ROOM_HINTS[f.criticRoom] || CRITIC_ROOM_HINTS.new}</p>
        </div>
      </${SideCard}>

      <details class="rounded-xl bg-raised px-4 py-3 text-xs text-muted">
        <summary class="cursor-pointer select-none text-xs font-medium text-fg">How a fusion works</summary>
        <div class="flex flex-col gap-1 mt-2">
          <span>The lead gets the <code class="font-mono">sidekick</code>, <code class="font-mono">sidekick_wait</code>, <code class="font-mono">sidekick_answer</code>, and <code class="font-mono">sidekick_stop</code> tools — an agent lead through NusaShell's <code class="font-mono">fusion</code> MCP server, attached only while the thread runs this fusion.</span>
          <span>The first handoff opens the sidekick thread; later ones continue it. It stays out of the thread list — open it from the Sidekick row above the lead's composer, which also says whether it is working.</span>
          <span>A permission the sidekick asks for waits in the sidekick thread — the lead tells you when one does. A question the sidekick asks goes to the lead: it answers what is within its brief and brings you what needs your decision. You can also answer in the sidekick thread.</span>
          <span>With a critic, the lead also gets the <code class="font-mono">critic</code>, <code class="font-mono">critic_wait</code>, and <code class="font-mono">critic_answer</code> tools. It asks for a review before the work starts and before it tells you the work is done; small changes skip both. The critic works in a thread of its own: open it from the Critic row above the lead's composer. If a review fails, the lead goes on and tells you.</span>
          <span>The critic is told to review only and to remove any test file it wrote. NusaShell does not enforce it: an agent's own Mode option can.</span>
          <span>Each side runs with the options set here; the thread's model picker shows them but does not change them.</span>
        </div>
      </details>

      <div class="rounded-xl border border-line bg-panel px-4 py-3.5 flex flex-col gap-3">
        <div class="flex items-center justify-between gap-2">
          <span class="text-sm font-medium">Sidekick wait</span>
          <${Button} onClick=${resetWait}>Reset wait settings</${Button}>
        </div>
        <div class="flex w-full flex-col gap-1">
          <label for="fusion-wait-target" class="text-sm font-medium">Target duration (minutes)</label>
          <${TextInput} id="fusion-wait-target" full=${false} class="w-28" inputmode="numeric" value=${f.waitTarget}
            aria-invalid=${waitError ? 'true' : undefined} aria-describedby="fusion-wait-hint${waitError ? ' fusion-wait-error' : ''}"
            onInput=${(e) => { const v = e.target.value; set({ waitTarget: v }); if (parseWaitTarget(v) !== null) setWaitError(false); }} />
          <span id="fusion-wait-hint" class="text-xs text-faint">1–1440 minutes. Under 5 minutes the wait uses the full target; from 5 minutes it ends 30 seconds early.</span>
          ${effectiveWait !== null && html`<span class="text-xs text-muted">Effective wait: ${effectiveWait} seconds</span>`}
          ${waitError && html`<span id="fusion-wait-error" role="alert" class="text-xs text-bad">Enter a whole number between 1 and 1440 minutes.</span>`}
        </div>
        <div class="flex flex-col gap-1">
          <${Checkbox} checked=${f.waitUnlimited} onChange=${(v) => set({ waitUnlimited: v })}>Wait without a window when progress is supported</${Checkbox}>
          <p class="text-xs text-faint">Clients may time out sooner; cache hits aren't guaranteed.</p>
        </div>
        <details class="text-xs text-muted">
          <summary class="cursor-pointer select-none text-muted">About this setting</summary>
          <div class="flex flex-col gap-1 mt-1.5">
            <p>Applies to every thread using this fusion, starting with its next wait. It does not limit sidekick or critic work.</p>
            <p>With progress and the checkbox enabled, NusaShell does not release the wait periodically. Otherwise, it uses the effective wait. Inference time and provider behavior affect caching; shorter waits can cause more full-context reads.</p>
            <p>For example, Claude API's default cache lifetime is 5 minutes; OpenAI's GPT-5.6 and later API models use 30 minutes by default. GLM's cache lifetime is not specified in its documentation. Harness settings and actual cache behavior may differ.</p>
          </div>
        </details>
      </div>

      ${error && html`<p role="alert" class="text-sm text-bad">${error}</p>`}
    </div>

    <div class="fixed sm:static inset-x-0 bottom-0 z-10 mt-6 flex items-center gap-2 px-4 sm:px-0 py-3 sm:py-0 border-t sm:border-0 border-line bg-bg sm:bg-transparent pb-[max(12px,env(safe-area-inset-bottom))] sm:pb-0">
      ${!isNew && html`<${Button} kind="danger" busy=${busy === 'delete'} disabled=${!!busy} onClick=${remove}>Delete</${Button}>`}
      <span class="flex-1"></span>
      <${Button} onClick=${() => navigate('#/settings/fusions')} disabled=${!!busy}>Cancel</${Button}>
      <${Button} kind="primary" type="submit" busy=${busy === 'save'} disabled=${!!busy || !dirty}>${isNew ? 'Create' : 'Save'}</${Button}>
    </div>
  </form>`;
}
