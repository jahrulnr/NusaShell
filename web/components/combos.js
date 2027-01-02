// Settings → Combos: models that stand in for each other. A turn starts at
// the model the mode picks and goes on to the next one when it cannot
// answer. A combo is picked wherever a model is: a thread, a fusion's side,
// a Settings role, an automation, a persona.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, askConfirm } from '../lib/store.js';
import { errorText, api } from '../lib/api.js';
import { loadCombos, navigate } from '../lib/chat.js';
import { Icon } from './icons.js';
import { cx, Button, ErrorBlock, EmptyState, Field, IconButton, PageHeader, Spinner, TextInput } from './ui.js';
import { ModelPicker, sideLabel } from './pickers.js';
import { effortsOf, fromPicker, kindOf, SideRuns } from './fusions.js';
import { NO_SIDE, sideBody, sideEffort } from '../lib/fusions.js';
import { MODES, MODE_CACHE_NOTE, dropIndex, memberBadges, memberKey, modeOf, moveMember } from '../lib/combos.js';

export function Combos({ arg }) {
  const s = useStore();
  const cs = s.combos;
  useEffect(() => { loadCombos(); }, []);
  // The editor keeps the first projection it was given: a remote save or
  // delete must not remount the form and lose a draft. The row it sends on
  // save is the frozen one, so a remote write still answers 409.
  const editRef = useRef({ id: null, row: null });
  if (editRef.current.id !== arg) editRef.current = { id: arg, row: null };
  if (arg && arg !== 'new') {
    const found = cs.items.find((c) => c.id === arg);
    if (found && !editRef.current.row) editRef.current.row = found;
  }
  if (arg) {
    const editing = arg === 'new' ? null : editRef.current.row;
    if (arg !== 'new' && !editing) {
      if (cs.status === 'loading') return html`<div class="flex items-center gap-2 text-muted"><${Spinner} /> Loading…</div>`;
      return html`<div>
        <${BackLink} />
        ${cs.status === 'error' ? html`<${ErrorBlock} title="Could not load combos" message=${cs.error} onRetry=${loadCombos} />`
          : html`<${ErrorBlock} title="Combo not found" message="It may have been deleted." />`}
      </div>`;
    }
    return html`<${ComboEditor} key=${arg} combo=${editing} />`;
  }
  return html`<div>
    <${PageHeader} title="Combos" desc="Models that stand in for each other. When one is out of quota, failing, or gone, the next one answers. Pick a combo anywhere you pick a model."
      action=${html`<${Button} kind="primary" class="shrink-0" onClick=${() => navigate('#/settings/combos/new')}><${Icon} name="plus" size=${14} /> New</${Button}>`} />
    ${cs.status === 'loading' && !cs.items.length && html`<div class="flex flex-col gap-2">${[1, 2].map((i) => html`<div key=${i} class="skeleton h-[88px] rounded-xl"></div>`)}</div>`}
    ${cs.status === 'error' && html`<${ErrorBlock} title="Could not load combos" message=${cs.error} onRetry=${loadCombos} />`}
    ${cs.status === 'ready' && !cs.items.length && html`<${EmptyState} icon="shuffle" title="No combos yet"
      desc="List the model you want first, then the ones that may take over. You can still reach NusaBoss and your chats when a model is limited or gone."
      action=${html`<${Button} kind="primary" onClick=${() => navigate('#/settings/combos/new')}>Create a combo</${Button}>`} />`}
    <div class="flex flex-col gap-2">
      ${cs.items.map((c) => html`<a key=${c.id} href=${'#/settings/combos/' + encodeURIComponent(c.id)}
        class="rounded-xl border border-line bg-panel hover:bg-hover px-3.5 py-3 flex items-start gap-3 min-w-0">
        <span class="shrink-0 size-9 inline-flex items-center justify-center rounded-lg bg-[color-mix(in_srgb,var(--accent)_14%,transparent)] text-accent">
          <${Icon} name="shuffle" size=${18} />
        </span>
        <span class="flex-1 min-w-0 flex flex-col gap-1">
          <span class="flex items-center gap-2 min-w-0">
            <span class="font-medium truncate">${c.name}</span>
            <span class="shrink-0 rounded px-1 border border-line text-2xs leading-4 text-faint">${modeOf(c.mode).label}</span>
          </span>
          ${c.description && html`<span class="text-xs text-muted line-clamp-2">${c.description}</span>`}
          <span class="text-xs text-muted line-clamp-2">${c.members.map((m, i) => html`<span key=${memberKey(m)} class=${cx(m.skips.here && 'text-warn')}>${i > 0 ? ', ' : ''}${sideLabel(s, m)}${m.skips.here ? ' (not found)' : ''}</span>`)}</span>
          ${c.refused.here && html`<span class="text-xs text-warn">${c.refused.here}</span>`}
        </span>
        <${Icon} name="chevronRight" size=${15} class="text-faint mt-1 shrink-0" />
      </a>`)}
    </div>
  </div>`;
}

function BackLink() {
  return html`<a href="#/settings/combos" class="inline-flex items-center gap-1 mb-4 text-sm text-muted hover:text-fg">
    <${Icon} name="chevronLeft" size=${14} /> Combos
  </a>`;
}

// ModeField picks how a turn chooses the model it starts at.
function ModeField({ value, onChange }) {
  const keys = (e) => {
    const step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
    if (!step) return;
    e.preventDefault();
    const i = (MODES.findIndex((m) => m.id === value) + step + MODES.length) % MODES.length;
    onChange(MODES[i].id);
    e.currentTarget.querySelectorAll('[role=radio]')[i]?.focus();
  };
  return html`<div class="flex flex-col gap-1.5 text-sm">
    <span id="combo-mode" class="text-muted">Which model a turn starts at</span>
    <div role="radiogroup" aria-labelledby="combo-mode" onKeyDown=${keys} class="grid sm:grid-cols-3 gap-2">
      ${MODES.map((m) => html`<button key=${m.id} type="button" role="radio" aria-checked=${m.id === value} tabindex=${m.id === value ? 0 : -1}
        onClick=${() => onChange(m.id)}
        class=${cx('rounded-xl border px-3.5 py-3 text-left flex flex-col gap-1 min-w-0', m.id === value ? 'border-accent bg-hover' : 'border-line bg-panel hover:bg-hover')}>
        <span class="flex items-center gap-2 font-medium"><${Icon} name=${m.icon} size=${15} class=${m.id === value ? 'text-accent' : 'text-faint'} /> ${m.label}</span>
        <span class="text-xs text-muted">${m.desc}</span>
      </button>`)}
    </div>
    ${value !== 'ordered' && html`<p role="note" class="text-xs text-warn">${MODE_CACHE_NOTE}</p>`}
  </div>`;
}

// useReorder moves rows by their handle: a pointer drag on mouse and touch,
// and the arrow keys while the handle has focus. The list changes once, when
// the drag ends; until then the rows only shift on screen.
function useReorder(count, onMove) {
  const box = useRef();
  const held = useRef(null);
  const [drag, setDrag] = useState(null);
  const rows = () => [...(box.current?.children || [])];
  const move = (e) => {
    const h = held.current;
    if (!h) return;
    h.y = e.clientY;
    const dy = h.y - h.startY + (h.scroller.scrollTop - h.startScroll);
    setDrag({ from: h.from, dy, to: dropIndex(h.rects, h.from, dy), size: h.rects[h.from].height + h.gap });
  };
  const scrollerOf = (el) => {
    let p = el.parentElement;
    while (p && !(p.scrollHeight > p.clientHeight && /auto|scroll/.test(getComputedStyle(p).overflowY))) p = p.parentElement;
    return p || document.scrollingElement;
  };
  const end = (drop) => {
    const h = held.current;
    if (!h) return;
    clearInterval(h.timer);
    held.current = null;
    const to = drag?.to;
    setDrag(null);
    if (drop && to !== undefined && to !== h.from) onMove(h.from, to);
  };
  useEffect(() => () => clearInterval(held.current?.timer), []);
  const handle = (i) => ({
    onPointerDown: (e) => {
      if (e.button || count < 2) return;
      e.currentTarget.setPointerCapture(e.pointerId);
      const rects = rows().map((r) => { const b = r.getBoundingClientRect(); return { top: b.top, height: b.height }; });
      const scroller = scrollerOf(box.current);
      const h = { from: i, startY: e.clientY, y: e.clientY, rects, scroller, startScroll: scroller.scrollTop,
        gap: rects.length > 1 ? rects[1].top - rects[0].top - rects[0].height : 0 };
      // A long list scrolls while the pointer rests near an edge.
      h.timer = setInterval(() => {
        const b = scroller === document.scrollingElement ? { top: 0, bottom: innerHeight } : scroller.getBoundingClientRect();
        const by = h.y < b.top + 48 ? -8 : h.y > b.bottom - 48 ? 8 : 0;
        if (!by) return;
        scroller.scrollTop += by;
        move({ clientY: h.y });
      }, 16);
      held.current = h;
      setDrag({ from: i, dy: 0, to: i, size: rects[i].height + h.gap });
    },
    onPointerMove: move,
    onPointerUp: () => end(true),
    onPointerCancel: () => end(false),
    onKeyDown: (e) => {
      if (e.key === 'Escape' && held.current) { e.preventDefault(); end(false); return; }
      const to = { ArrowUp: i - 1, ArrowDown: i + 1, Home: 0, End: count - 1 }[e.key];
      if (to === undefined) return;
      e.preventDefault();
      if (to < 0 || to >= count || to === i) return;
      onMove(i, to);
      // The handle moves with its row, so focus stays on it.
      requestAnimationFrame(() => rows()[to]?.querySelector('[data-grip]')?.focus());
    },
  });
  const shift = (i) => {
    if (!drag) return 0;
    if (i === drag.from) return drag.dy;
    if (i > drag.from && i <= drag.to) return -drag.size;
    if (i < drag.from && i >= drag.to) return drag.size;
    return 0;
  };
  return { box, handle, shift, dragging: drag ? drag.from : -1 };
}

// MemberRow is one model of the list: its place, what it is, where it is
// passed over, and, opened, how it runs.
function MemberRow({ member, index, count, first, badges, grip, shift, dragging, open, onOpen, onRuns, onPick, onRemove }) {
  const s = useStore();
  const name = sideLabel(s, member);
  const runs = member.agentId ? (member.options || []).map((o) => o.value).join(' · ') : member.effort ? sideEffort(member) + ' effort' : '';
  return html`<li data-combo-member class=${cx('rounded-xl border bg-panel min-w-0', dragging ? 'relative z-10 border-accent shadow-lg' : 'border-line', shift && !dragging && 'transition-transform motion-reduce:transition-none')}
    style=${shift ? { transform: `translateY(${shift}px)` } : undefined}>
    <div class="flex items-center gap-1 pl-1 pr-1.5 py-1.5 min-w-0">
      <button type="button" data-grip ...${grip} disabled=${count < 2} aria-label=${`Move ${name}, ${index + 1} of ${count}`} aria-describedby="combo-move-hint"
        class=${cx('shrink-0 inline-flex items-center justify-center rounded-md w-8 h-10 touch-none text-faint hover:text-fg hover:bg-hover disabled:opacity-40', dragging ? 'cursor-grabbing' : 'cursor-grab')}>
        <${Icon} name="grip" size=${16} />
      </button>
      <span class="shrink-0 w-5 text-center text-xs text-faint tabular-nums">${index + 1}</span>
      <span class="flex-1 min-w-0 flex flex-col gap-0.5 px-1">
        <span class="flex items-center gap-2 min-w-0">
          <span class=${cx('truncate text-sm', badges.some((b) => b.tone === 'warn') && 'text-warn')} title=${name}>${name}</span>
          <span class="shrink-0 rounded px-1 border border-line text-2xs leading-4 text-faint">${kindOf(member)}</span>
          ${first && html`<span class="shrink-0 rounded px-1 text-2xs leading-4 bg-[color-mix(in_srgb,var(--accent)_14%,transparent)] text-accent">First</span>`}
        </span>
        ${(runs || badges.length > 0) && html`<span class="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-2xs text-faint">
          ${runs && html`<span>${runs}</span>`}
          ${badges.map((b) => html`<span key=${b.text} title=${b.title} class=${b.tone === 'warn' ? 'text-warn' : ''}>${b.text}</span>`)}
        </span>`}
      </span>
      <${IconButton} icon="sliders" label=${`How ${name} runs`} aria-expanded=${open} active=${open} onClick=${onOpen} />
      <${IconButton} icon="x" label=${`Remove ${name}`} onClick=${onRemove} />
    </div>
    ${open && html`<div class="border-t border-line px-3.5 py-3 flex flex-col gap-3">
      <div class="flex flex-wrap items-center gap-2 text-xs text-muted">Model
        <div class="rounded-lg border border-line bg-raised min-w-0 max-w-full"><${ModelPicker} simple placement="bottom-start" value=${pickerValue(member)} onPick=${onPick} /></div>
      </div>
      <${SideRuns} side=${member} efforts=${effortsOf(s, member)} onChange=${onRuns} />
    </div>`}
  </li>`;
}

const pickerValue = (m) => (m.agentId ? { runtime: 'agent', agentId: m.agentId, modelId: m.modelId } : { runtime: 'harness', providerId: m.providerId, modelId: m.modelId });

// comboBody is a draft as the API takes it.
const comboBody = (f) => ({ name: f.name, description: f.description, mode: f.mode, members: f.members.map(sideBody) });

// ComboEditor edits one combo on its own page. Nothing is stored until Save;
// an edit reaches every place on the combo from its next turn.
function ComboEditor({ combo }) {
  const s = useStore();
  const isNew = !combo;
  const [f, setF] = useState(() => ({
    name: combo?.name || '', description: combo?.description || '', mode: combo?.mode || 'ordered',
    members: (combo?.members || []).map((m) => ({ ...NO_SIDE, ...m })),
  }));
  const [open, setOpen] = useState('');
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [said, setSaid] = useState('');
  const set = (patch) => setF((x) => ({ ...x, ...patch }));
  const setMembers = (fn) => setF((x) => ({ ...x, members: fn(x.members) }));
  const body = comboBody(f);
  const dirty = isNew || JSON.stringify(comboBody({ ...combo, members: combo.members.map((m) => ({ ...NO_SIDE, ...m })) })) !== JSON.stringify(body);
  // The server judges the members it has stored; one just added shows its
  // badges after the save, except the one thing its kind already says.
  const live = (!isNew && s.combos.items.find((c) => c.id === combo.id)) || combo;
  const badgesOf = (m) => memberBadges((live?.members || []).find((x) => memberKey(x) === memberKey(m))
    || (m.agentId ? { skips: { remote: 'agent_place', localOnly: 'not_local' } } : null));
  const order = useReorder(f.members.length, (from, to) => {
    setSaid(`${sideLabel(s, f.members[from])} is now ${to + 1} of ${f.members.length}.`);
    setMembers((l) => moveMember(l, from, to));
  });
  // take puts a picked model at index i, or at the end.
  const take = (v, i = f.members.length) => {
    const m = { ...NO_SIDE, ...fromPicker(v) };
    const at = f.members.findIndex((x) => memberKey(x) === memberKey(m));
    if (at === i) return;
    if (at >= 0) { setError(`${sideLabel(s, m)} is already in this combo.`); return; }
    setError('');
    setMembers((l) => (i < l.length ? l.map((x, n) => (n === i ? m : x)) : [...l, m]));
    if (open) setOpen(i < f.members.length ? memberKey(m) : '');
  };

  const save = async (e) => {
    e?.preventDefault();
    if (busy) return;
    if (!f.name.trim()) { setError('Give the combo a name.'); return; }
    if (!f.members.length) { setError('Add at least one model.'); return; }
    setBusy('save');
    setError('');
    try {
      const payload = { ...body, ...(combo ? { updatedAt: combo.updatedAt } : {}) };
      await (isNew ? api.createCombo(payload) : api.saveCombo(combo.id, payload));
      await loadCombos();
      navigate('#/settings/combos');
    } catch (err) { setError(errorText(err)); }
    setBusy('');
  };
  const remove = async () => {
    if (!await askConfirm({ title: `Delete ${combo.name}?`, body: 'Threads on this combo stay on the model that answered last. Fusions, automations, personas, and contacts that name it need another model.', confirm: 'Delete', danger: true })) return;
    setBusy('delete');
    try {
      await api.deleteCombo(combo.id);
      await loadCombos();
      navigate('#/settings/combos');
    } catch (err) { setError(errorText(err)); setBusy(''); }
  };

  return html`<form noValidate onSubmit=${save} class="pb-24 sm:pb-0">
    <${BackLink} />
    <${PageHeader} title=${f.name.trim() || (isNew ? 'New combo' : combo.name)} desc=${f.members.length ? `${f.members.length} ${f.members.length === 1 ? 'model' : 'models'} · ${modeOf(f.mode).label}` : 'Models that stand in for each other'}
      lead=${html`<span class="size-9 inline-flex items-center justify-center rounded-lg bg-[color-mix(in_srgb,var(--accent)_14%,transparent)] text-accent">
        <${Icon} name="shuffle" size=${18} />
      </span>`} />

    <div class="flex flex-col gap-5">
      <div class="grid sm:grid-cols-[1fr_1.4fr] gap-5">
        <${Field} label="Name">
          <${TextInput} value=${f.name} maxLength=${40} placeholder="e.g. Always answers" onInput=${(e) => set({ name: e.target.value })} />
        </${Field}>
        <${Field} label="Description" hint="One line the model picker shows in search.">
          <${TextInput} value=${f.description} maxLength=${160} placeholder="What the combo is for" onInput=${(e) => set({ description: e.target.value })} />
        </${Field}>
      </div>

      <${ModeField} value=${f.mode} onChange=${(mode) => set({ mode })} />

      <div class="flex flex-col gap-2 min-w-0">
        <div class="flex items-baseline justify-between gap-3">
          <span class="text-sm text-muted">Models</span>
          <span id="combo-move-hint" class="text-2xs text-faint">${f.members.length > 1 ? 'Drag the handle to reorder, or focus it and press ↑ or ↓.' : ''}</span>
        </div>
        ${f.members.length > 0 && html`<ol ref=${order.box} class="flex flex-col gap-2 min-w-0">
          ${f.members.map((m, i) => html`<${MemberRow} key=${memberKey(m)} member=${m} index=${i} count=${f.members.length}
            first=${f.mode === 'ordered' && i === 0 && f.members.length > 1} badges=${badgesOf(m)}
            grip=${order.handle(i)} shift=${order.shift(i)} dragging=${order.dragging === i}
            open=${open === memberKey(m)} onOpen=${() => setOpen(open === memberKey(m) ? '' : memberKey(m))}
            onRuns=${(p) => setMembers((l) => l.map((x) => (memberKey(x) === memberKey(m) ? { ...x, ...p } : x)))}
            onPick=${(v) => take(v, i)}
            onRemove=${() => setMembers((l) => l.filter((x) => memberKey(x) !== memberKey(m)))} />`)}
        </ol>`}
        <div class="rounded-xl border border-dashed border-line px-2 py-1.5 flex flex-wrap items-center gap-2 text-sm text-muted">
          <${Icon} name="plus" size=${14} class="ml-1.5 text-faint shrink-0" />
          <${ModelPicker} key=${f.members.length} simple optional placement="bottom-start" value=${{ runtime: '' }} onPick=${(v) => take(v)} />
          <span class="text-xs text-faint">${f.members.length ? 'Takes over when the ones above cannot answer.' : 'The model you want most, then the ones that may take over.'}</span>
        </div>
        <p role="status" class="sr-only">${said}</p>
      </div>

      <details class="rounded-xl bg-raised px-4 py-3 text-xs text-muted">
        <summary class="cursor-pointer select-none text-xs font-medium text-fg">How a combo works</summary>
        <div class="flex flex-col gap-1 mt-2">
          <span>The next model takes over on a rate limit, used-up quota, a provider error or time-out, a refused sign-in, and a model or agent that no longer exists. Your own Stop never moves on.</span>
          <span>It goes on from the thread as it is: tools that already ran are not run again, and the thread says which model took over and why.</span>
          <span>The next turn chooses again from the start, so a thread never stays on a stand-in.</span>
          <span>Agents (ACP) run on this computer only: a thread on an SSH machine or in a container passes them over. A project that uses local models only passes over cloud models and agents.</span>
          <span>A fusion can use a combo for any of its sides. A combo cannot hold a fusion or another combo.</span>
        </div>
      </details>

      ${error && html`<p role="alert" class="text-sm text-bad">${error}</p>`}
    </div>

    <div class="fixed sm:static inset-x-0 bottom-0 z-10 mt-6 flex items-center gap-2 px-4 sm:px-0 py-3 sm:py-0 border-t sm:border-0 border-line bg-bg sm:bg-transparent pb-[max(12px,env(safe-area-inset-bottom))] sm:pb-0">
      ${!isNew && html`<${Button} kind="danger" busy=${busy === 'delete'} disabled=${!!busy} onClick=${remove}>Delete</${Button}>`}
      <span class="flex-1"></span>
      <${Button} onClick=${() => navigate('#/settings/combos')} disabled=${!!busy}>Cancel</${Button}>
      <${Button} kind="primary" type="submit" busy=${busy === 'save'} disabled=${!!busy || !dirty}>${isNew ? 'Create' : 'Save'}</${Button}>
    </div>
  </form>`;
}
