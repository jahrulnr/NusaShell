// Skills: the catalog, and who may change each skill. A level move records
// the owner's decision against the digest the page showed; it does not
// rewrite the file. The queue above the list opens one proposal into a
// panel under its row. Accept is there only once the whole file is on screen.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, toast } from '../lib/store.js';
import { ApiError, api, errorText } from '../lib/api.js';
import { Icon } from './icons.js';
import { Button, Dialog, ErrorBlock, Spinner, cx, relTime } from './ui.js';
import {
  ACCEPT_BODY, ACCEPT_BUDGET, ACCEPT_UNRECORDED, ACCEPT_WHO, ACCEPT_WRITES,
  DECIDED_EMPTY, DECIDED_FAILED, DECIDED_HEADING, DECIDED_READING, DECIDED_SUB,
  DELETE_ACTION, DELETE_BUSY, DELETE_KEEP,
  DISMISS_CONFIRM_UNKNOWN, DISMISS_NOT_YET, LEFTOVER_ROW, MODE_LABEL, MODE_NO_MODEL, MODE_READ_FAILED, MODE_SAVED, MODE_VALUES,
  QUEUE_EMPTY, QUEUE_LOAD_FAILED, QUEUE_PAUSED, QUEUE_STILL_READING,
  READ_AGAIN, READ_FAILED, READ_GONE, READ_UNREADABLE, SKILL_GONE, UNTRACKED_REASON,
  acceptWaitNote, acceptedNotice, decisionTitle, deleteConfirmBody, deleteConfirmTitle, deleteFailure, deleteWaitNote, deletedNotice,
  dismissDraft, dismissFailure, dismissReopenId, dismissSheetCopy, dismissedNotice, dismissWait, modeSaveNote, modeSentence, noteSkillsRoute,
  proposalCount, proposalFileOnDisk, proposalNoLongerApplies, proposalReadLine, queuePaused, queueReadPhase, savedImprovement, setDismissDraft,
  skillDeletable, skillLabel, skillMovable, skillMoveFailure, skillMoveUnknown, skillRouteMissing, sourceLabel, utilityAssigned, workspaceChoices,
} from '../lib/skills.js';

const inputCls = 'h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full';

export function Skills() {
  const s = useStore();
  const [workspace, setWorkspace] = useState('');
  const [list, setList] = useState({ status: 'loading', items: [], diagnostics: [], pending: 0, pendingStale: 0, error: '' });
  const [session, setSession] = useState(null);
  const [fault, setFault] = useState('');
  // The move's outcome is unknown (no answer): the fault says so, and the
  // owner's way to see the server's state is a reload of the list.
  const [unknown, setUnknown] = useState(false);
  const [busy, setBusy] = useState(false);
  const seq = useRef(0);
  const had = useRef(false);

  // load resolves true only when a read answered with the list.
  const load = async (quiet) => {
    const mine = ++seq.current;
    const ws = workspace;
    if (!quiet) setList((l) => ({ ...l, status: l.status === 'ready' || l.status === 'refreshing' ? 'refreshing' : 'loading' }));
    try {
      const r = await api.skills(ws);
      if (mine !== seq.current) return false;
      noteSkillsRoute();
      if (!Array.isArray(r?.data)) {
        setList((l) => ({ ...l, status: 'error', error: 'The skills list did not come back as a list.' }));
        return false;
      }
      had.current = r.data.length > 0;
      setList({
        status: 'ready',
        items: r.data,
        diagnostics: Array.isArray(r.diagnostics) ? r.diagnostics : [],
        pending: typeof r.pending === 'number' ? r.pending : 0,
        pendingStale: typeof r.pendingStale === 'number' ? r.pendingStale : 0,
        error: '',
      });
      return true;
    } catch (e) {
      if (mine !== seq.current) return false;
      if (skillRouteMissing(e)) {
        noteSkillsRoute(e);
        setList((l) => ({ ...l, status: 'absent', error: '' }));
        return false;
      }
      noteSkillsRoute(e);
      const message = errorText(e);
      if (quiet && had.current) {
        setList((l) => ({ ...l, status: 'ready' }));
        toast(message, 'error');
        return false;
      }
      setList((l) => ({ ...l, status: 'error', error: message }));
      return false;
    }
  };
  useEffect(() => { load(); }, [workspace]);

  const pickWorkspace = (value) => {
    setSession(null);
    setFault('');
    setUnknown(false);
    setWorkspace(value);
  };
  const open = (row) => {
    setFault('');
    setUnknown(false);
    setSession({ name: row.name, digest: row.digest, workspace });
  };
  const save = async (level) => {
    if (!session || busy) return;
    const live = list.items.find((row) => row.name === session.name);
    if (!live || live.digest !== session.digest || level === live.level) return;
    setBusy(true);
    setFault('');
    setUnknown(false);
    try {
      await api.moveSkillLevel(session.name, { workspace: session.workspace, level, digest: session.digest });
      const name = session.name;
      setSession(null);
      toast(level === 'agent' ? `The loop may propose changes to ${name}.` : `Only you can change ${name}.`);
      await load(true);
    } catch (err) {
      const message = skillMoveFailure(err);
      setFault(message);
      if (skillMoveUnknown(err)) {
        // No answer: no error toast, and no automatic reload that would
        // look like a verdict. The owner reloads to see what was saved.
        setUnknown(true);
        return;
      }
      toast(message, 'error');
      await load(true);
    } finally {
      setBusy(false);
    }
  };
  // After an unknown outcome the fault stays until a read answers: a
  // failed reload must not look like the move was settled.
  const reloadAfterUnknown = async () => {
    if (await load()) {
      setFault('');
      setUnknown(false);
    }
  };

  const choices = workspaceChoices(s.projects.items);
  if (workspace && !choices.some((opt) => opt.value === workspace)) choices.push({ value: workspace, text: workspace });
  const live = session ? list.items.find((row) => row.name === session.name) : null;
  const shown = list.status === 'ready' || list.status === 'refreshing';
  if (list.status === 'absent') return null;

  const hidePage = (err) => {
    noteSkillsRoute(err);
    setList((l) => ({ ...l, status: 'absent', error: '' }));
  };

  return html`<div>
    <div class="mb-4">
      <h2 class="text-[17px] font-semibold">Skills</h2>
      <p class="text-muted text-[13px] mt-0.5">Who may change each skill. Handing a skill to the loop, or taking it back, records your decision and leaves the file as it is.</p>
    </div>

    <${ModeStrip} />

    <search class="mb-4 max-w-sm">
      <label for="skills-workspace" class="block text-xs text-muted mb-1">Workspace</label>
      <select id="skills-workspace" class=${inputCls} value=${workspace} onChange=${(e) => pickWorkspace(e.target.value)}>
        ${choices.map((opt) => html`<option key=${opt.value} value=${opt.value}>${opt.text}</option>`)}
      </select>
      <p class="text-xs text-faint mt-1">A project adds the skills in its folder. The other roots stay in the list.</p>
    </search>

    ${list.diagnostics.length > 0 && html`<div role="status" class="mb-4 rounded-xl border border-line bg-panel px-4 py-3 text-[13px]">
      <p class="font-medium">Some skills could not be read</p>
      <ul class="mt-1 text-muted list-disc ps-4">${list.diagnostics.map((line, i) => html`<li key=${i} class="break-words">${line}</li>`)}</ul>
    </div>`}

    <${ProposalQueue} workspace=${workspace} skills=${shown ? list.items : []} pending=${list.pending} pendingStale=${list.pendingStale} onDecided=${() => load(true)}
      onRouteMissing=${hidePage} />

    ${list.status === 'loading' && html`<div aria-busy="true" class="flex flex-col gap-2">${[0, 1, 2].map((i) => html`<div key=${i} class="skeleton h-[68px] rounded-xl"></div>`)}</div>`}
    ${list.status === 'error' && html`<${ErrorBlock} title="Could not load skills" message=${list.error} onRetry=${() => load()} />`}

    ${shown && html`<div>
      <p class="text-xs text-faint flex items-center gap-1.5 mb-3">
        ${list.status === 'refreshing' && html`<${Spinner} size=${11} />`}
        ${list.items.length} ${list.items.length === 1 ? 'skill' : 'skills'}
      </p>
      ${list.items.length === 0
        ? html`<div class="rounded-xl border border-dashed border-line p-8 text-center">
            <${Icon} name="file" size=${22} class="text-faint mx-auto" />
            <p class="font-medium mt-2">No skills in this list</p>
            <p class="text-muted text-[13px] mt-1">Nothing is installed in the roots this list reads.</p>
          </div>`
        : html`<ul class="rounded-xl border border-line bg-panel divide-y divide-line">
            ${list.items.map((row) => {
              const waiting = proposalCount(row.pending, row.pendingStale);
              const canMove = skillMovable(row);
              const canDelete = skillDeletable(row);
              return html`<li key=${row.name} class="flex flex-col gap-3 sm:flex-row sm:items-start px-4 py-3.5">
                <div class="min-w-0 flex-1 flex flex-col gap-1">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="text-[13px] font-medium break-words">${row.name}</span>
                    <span class="inline-flex items-center gap-1 text-xs rounded-md border border-line px-1.5 py-0.5">${skillLabel(row)}</span>
                    <span class="text-xs text-faint">${sourceLabel(row.source)}</span>
                  </div>
                  ${row.description && html`<p class="text-[13px] text-muted break-words">${row.description}</p>`}
                  ${row.path && html`<p class="text-xs text-faint break-all">${row.path}</p>`}
                  ${row.tracked === false && html`<p class="text-xs text-muted">${UNTRACKED_REASON}</p>`}
                  ${waiting && html`<p class="text-xs text-muted">${waiting}</p>`}
                </div>
                ${(canMove || canDelete) && html`<div class="flex w-full sm:w-auto flex-col sm:flex-row gap-2 shrink-0">
                  ${canMove && html`<${Button} class="w-full sm:w-auto" onClick=${() => open(row)}>Change</${Button}>`}
                  ${canDelete && html`<${DeleteSkill} row=${row} workspace=${workspace} onGone=${(name) => {
                    setList((l) => ({ ...l, items: l.items.filter((r) => r.name !== name) }));
                  }} onReload=${() => load(true)} />`}
                </div>`}
              </li>`;
            })}
          </ul>`}
    </div>`}

    <${DecidedSection} />

    ${session && html`<${MoveDialog} key=${session.name} session=${session} live=${live} fault=${fault} unknown=${unknown} busy=${busy}
      onClose=${() => !busy && setSession(null)} onSave=${save} onReload=${reloadAfterUnknown} />`}
  </div>`;
}

// ModeStrip shows the saved skills.improvement value. It never claims the
// running mode: the hook reads the leaf once at boot, so a save only stores.
function ModeStrip() {
  const [mode, setMode] = useState({ status: 'loading', value: '', utility: false, error: '', refused: '' });
  const [busy, setBusy] = useState(false);
  const [waited, setWaited] = useState(0);
  const seq = useRef(0);

  const load = async () => {
    const mine = ++seq.current;
    setMode((m) => ({ ...m, status: 'loading', error: '', refused: '' }));
    try {
      const doc = await api.settings();
      if (mine !== seq.current) return;
      const value = savedImprovement(doc);
      if (!value) {
        setMode({ status: 'absent', value: '', utility: false, error: '', refused: '' });
        return;
      }
      setMode({ status: 'ready', value, utility: utilityAssigned(doc), error: '', refused: '' });
    } catch (err) {
      if (mine !== seq.current) return;
      setMode({ status: 'error', value: '', utility: false, error: errorText(err), refused: '' });
    }
  };
  useEffect(() => { load(); }, []);
  useEffect(() => {
    if (!busy) { setWaited(0); return; }
    const start = Date.now();
    const timer = setInterval(() => setWaited(Date.now() - start), 200);
    return () => clearInterval(timer);
  }, [busy]);

  const choose = async (next) => {
    if (busy || mode.status !== 'ready' || next === mode.value) return;
    const prev = mode.value;
    setBusy(true);
    setMode((m) => ({ ...m, value: next, refused: '' }));
    try {
      const doc = await api.setSetting('skills.improvement', next);
      const value = savedImprovement(doc) || next;
      setMode({ status: 'ready', value, utility: utilityAssigned(doc), error: '', refused: '' });
      toast(MODE_SAVED);
    } catch (err) {
      setMode((m) => ({ ...m, value: prev, refused: errorText(err) }));
    } finally {
      setBusy(false);
    }
  };

  if (mode.status === 'absent') return null;
  if (mode.status === 'loading') {
    return html`<div aria-busy="true" class="mb-6 skeleton h-20 rounded-xl"></div>`;
  }
  if (mode.status === 'error') {
    return html`<div class="mb-6"><${ErrorBlock} title=${MODE_READ_FAILED} message=${mode.error} onRetry=${load} /></div>`;
  }
  const saveNote = modeSaveNote(busy ? waited : 0);
  const noModel = mode.value === 'suggest' && !mode.utility;
  return html`<section aria-label="Skill improvement mode" class="mb-6 rounded-xl border border-line bg-panel px-4 py-3.5">
    <div class="flex flex-col gap-3 lg:flex-row lg:items-start lg:gap-4">
      <div class="min-w-0 flex-1">
        <p class="text-[13px] font-medium">Skill improvement</p>
        <p class="mt-1 text-[13px] text-muted">${modeSentence(mode.value)}</p>
      </div>
      <div class="flex w-full lg:w-auto gap-1 p-0.5 rounded-lg bg-raised border border-line text-[13px]" role="radiogroup" aria-label="Skill improvement mode">
        ${MODE_VALUES.map((value) => html`<button key=${value} type="button" role="radio" aria-checked=${mode.value === value}
          disabled=${busy} class=${cx('flex-1 lg:flex-none px-3 h-8 rounded-md disabled:opacity-60', mode.value === value ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')}
          onClick=${() => choose(value)}>${MODE_LABEL[value]}</button>`)}
      </div>
    </div>
    <p class="mt-3 text-[13px] text-muted">${MODE_SAVED}</p>
    ${noModel && html`<p class="mt-2 text-[13px]">${MODE_NO_MODEL}</p>`}
    ${mode.refused && html`<p role="alert" class="mt-2 text-[13px]">${mode.refused}</p>`}
    ${saveNote && html`<p role="status" class="mt-2 text-[13px] text-muted">${saveNote}</p>`}
  </section>`;
}

// DeleteSkill is the Learned-row action. Confirmation names the file and the
// ownership record; the row leaves only after 2xx or 404.
function DeleteSkill({ row, workspace, onGone, onReload }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [waited, setWaited] = useState(0);
  const [fault, setFault] = useState('');
  const [unknown, setUnknown] = useState(false);

  useEffect(() => {
    if (!busy) { setWaited(0); return; }
    const start = Date.now();
    const timer = setInterval(() => setWaited(Date.now() - start), 200);
    return () => clearInterval(timer);
  }, [busy]);

  const confirm = async () => {
    if (busy) return;
    setBusy(true);
    setFault('');
    setUnknown(false);
    try {
      await api.deleteSkill(row.name, { workspace, digest: row.digest });
      setOpen(false);
      onGone(row.name);
      toast(deletedNotice(row.name));
    } catch (err) {
      const outcome = deleteFailure(err);
      if (outcome.kind === 'gone') {
        setOpen(false);
        onGone(row.name);
        toast(outcome.message);
        return;
      }
      setFault(outcome.message);
      if (outcome.kind === 'unknown') setUnknown(true);
    } finally {
      setBusy(false);
    }
  };

  const label = busy ? DELETE_BUSY : DELETE_ACTION;
  const still = deleteWaitNote(busy ? waited : 0);
  return html`<div class="contents">
    <${Button} kind="danger" class="w-full sm:w-auto" disabled=${busy} onClick=${() => { setFault(''); setUnknown(false); setOpen(true); }}>${DELETE_ACTION}</${Button}>
    ${open && html`<${Dialog} open=${true} onClose=${() => !busy && setOpen(false)} title=${deleteConfirmTitle(row.name)}
      footer=${html`<${Button} kind="ghost" disabled=${busy} onClick=${() => setOpen(false)}>${DELETE_KEEP}</${Button}>
        <${Button} kind="danger" busy=${busy} disabled=${busy} onClick=${confirm}>${label}</${Button}>`}>
      <p class="text-[13px] text-muted">${deleteConfirmBody(row.name)}</p>
      ${fault && html`<p role="alert" class="mt-3 text-[13px]">${fault}</p>`}
      ${still && html`<p role="status" class="mt-3 text-[13px] text-muted">${still}</p>`}
      ${unknown && html`<div class="mt-2"><${Button} kind="ghost" disabled=${busy} onClick=${async () => { setOpen(false); await onReload(); }}>Reload list</${Button}></div>`}
    </${Dialog}>`}
  </div>`;
}

// DecidedSection is read-only history under the catalog. A missing route
// removes the section entirely — never the empty sentence, and never the page.
function DecidedSection() {
  const [state, setState] = useState({ status: 'loading', items: [], error: '' });
  const [elapsed, setElapsed] = useState(0);
  const seq = useRef(0);

  const load = async () => {
    const mine = ++seq.current;
    setState({ status: 'loading', items: [], error: '' });
    setElapsed(0);
    try {
      const r = await api.skillDecisions();
      if (mine !== seq.current) return;
      if (!Array.isArray(r?.data)) {
        setState({ status: 'error', items: [], error: 'The decisions list did not come back as a list.' });
        return;
      }
      setState({ status: 'ready', items: r.data, error: '' });
    } catch (err) {
      if (mine !== seq.current) return;
      if (skillRouteMissing(err)) {
        setState({ status: 'absent', items: [], error: '' });
        return;
      }
      setState({ status: 'error', items: [], error: errorText(err) });
    }
  };
  useEffect(() => { load(); }, []);
  useEffect(() => {
    if (state.status !== 'loading') return;
    const start = Date.now();
    const timer = setInterval(() => {
      const ms = Date.now() - start;
      setElapsed(ms);
      if (ms >= 30000) {
        seq.current += 1;
        setState({ status: 'error', items: [], error: '' });
      }
    }, 200);
    return () => clearInterval(timer);
  }, [state.status]);

  if (state.status === 'absent') return null;
  const phase = state.status === 'loading' ? queueReadPhase(elapsed) : '';
  const retry = () => { seq.current += 1; load(); };
  return html`<section aria-label=${DECIDED_HEADING} class="mt-8">
    <h3 class="text-[15px] font-semibold">${DECIDED_HEADING}</h3>
    <p class="text-xs text-faint mt-0.5">${DECIDED_SUB}</p>
    ${phase === 'skeleton' && html`<div aria-busy="true" class="mt-3 flex flex-col gap-2">${[0, 1].map((i) => html`<div key=${i} class="skeleton h-[52px] rounded-xl"></div>`)}</div>`}
    ${(phase === 'noted' || phase === 'retry') && html`<div aria-busy="true" class="mt-3">
      <p class="mb-2 text-[13px] text-muted">${DECIDED_READING}</p>
      <div class="flex flex-col gap-2">${[0, 1].map((i) => html`<div key=${i} class="skeleton h-[52px] rounded-xl"></div>`)}</div>
      ${phase === 'retry' && html`<div class="mt-3"><${Button} onClick=${retry}>Retry</${Button}></div>`}
    </div>`}
    ${state.status === 'error' && html`<div class="mt-3"><${ErrorBlock} title=${DECIDED_FAILED} message=${state.error} onRetry=${retry} /></div>`}
    ${state.status === 'ready' && state.items.length === 0 && html`<p class="mt-3 text-[13px] text-muted">${DECIDED_EMPTY}</p>`}
    ${state.status === 'ready' && state.items.length > 0 && html`<ul class="mt-3 rounded-xl border border-line bg-panel divide-y divide-line">
      ${state.items.map((row) => html`<li key=${row.id} class="flex flex-col gap-1 px-4 py-3">
        <div class="flex flex-col gap-1 sm:flex-row sm:items-baseline sm:justify-between sm:gap-3">
          <span class="text-[13px] font-medium break-words">${decisionTitle(row)}</span>
          ${row.decidedAt && html`<span class="text-xs text-faint shrink-0">${relTime(row.decidedAt)}</span>`}
        </div>
        ${row.reason && html`<p class="text-[13px] text-muted break-words">${row.reason}</p>`}
      </li>`)}
    </ul>`}
  </section>`;
}

function MoveDialog({ session, live, fault, unknown, busy, onClose, onSave, onReload }) {
  const [choice, setChoice] = useState(live?.level === 'agent' ? 'agent' : 'user');
  const faultRef = useRef(null);
  const stale = !live || live.digest !== session.digest;
  const unchanged = !!live && choice === live.level;
  const cause = typeof live?.changedCause === 'string' ? live.changedCause : '';
  const causeShown = !stale && cause.trim() !== '';
  useEffect(() => { if (fault) faultRef.current?.focus(); }, [fault]);
  const submit = (e) => {
    e.preventDefault();
    if (!stale && !unchanged && !busy) onSave(choice);
  };
  return html`<${Dialog} open=${true} onClose=${onClose} title=${session.name}
    footer=${html`<${Button} kind="ghost" disabled=${busy} onClick=${onClose}>Cancel</${Button}>
      <${Button} kind="primary" type="submit" form="skill-move" busy=${busy} disabled=${stale || unchanged || busy}>Save changes</${Button}>`}>
    <form id="skill-move" method="post" noValidate onSubmit=${submit}>
      ${live?.description && html`<p class="text-[13px] text-muted break-words">${live.description}</p>`}
      ${live?.path && html`<p class="mt-1 text-xs text-faint break-all">${live.path}</p>`}
      ${causeShown && html`<p id="skill-hand-back" class="mt-3 text-[13px]">${cause}</p>`}
      ${fault && html`<p ref=${faultRef} tabIndex=${-1} role="alert" class="mt-3 text-[13px]">${fault}</p>`}
      ${fault && unknown && html`<div class="mt-2"><${Button} kind="ghost" disabled=${busy} onClick=${onReload}>Reload list</${Button}></div>`}
      ${!fault && !live && html`<p role="alert" class="mt-3 text-[13px]">${SKILL_GONE}</p>`}
      ${!fault && live && stale && html`<p role="status" class="mt-3 text-[13px]">This file changed after you opened it. Close this and open it again to decide on the current file.</p>`}
      ${live && html`<fieldset class="mt-4 border-0 p-0 m-0" disabled=${stale || busy} aria-describedby=${causeShown ? 'skill-hand-back' : undefined}>
        <legend class="text-[13px] font-medium mb-1">Who may change it</legend>
        ${[['user', 'Only you'], ['agent', 'Loop may propose']].map(([value, text]) => html`<label key=${value} class="flex items-center gap-2 min-h-12">
          <input type="radio" name="skill-level" value=${value} checked=${choice === value} disabled=${stale || busy}
            onChange=${() => setChoice(value)} />
          <span class="text-[13px]">${text}</span>
        </label>`)}
      </fieldset>`}
    </form>
  </${Dialog}>`;
}

// ProposalQueue is the waiting proposals, above the catalog. It loads on its
// own: the catalog does not wait for it, and a slow queue never blocks the list.
function ProposalQueue({ workspace, skills, pending, pendingStale, onDecided, onRouteMissing }) {
  const [queue, setQueue] = useState({ status: 'loading', items: [] });
  const [elapsed, setElapsed] = useState(0);
  const [sheetId, setSheetId] = useState(null);
  const [gone, setGone] = useState('');
  const seq = useRef(0);
  const reopened = useRef(false);
  const opener = useRef(null);
  const summary = proposalCount(pending, pendingStale);
  const paused = queuePaused(pending, pendingStale);

  // A quiet read keeps the rows on screen. The first read for a workspace
  // drops them, so a row from the previous workspace cannot be dismissed.
  const loadQueue = async (quiet) => {
    const mine = ++seq.current;
    const ws = workspace;
    if (!quiet) {
      setQueue({ status: 'loading', items: [] });
      setElapsed(0);
    }
    try {
      const r = await api.skillProposals(ws);
      if (mine !== seq.current) return null;
      if (!Array.isArray(r?.data)) {
        if (!quiet) setQueue({ status: 'error', items: [] });
        return null;
      }
      setQueue({ status: 'ready', items: r.data });
      return r.data;
    } catch (err) {
      if (mine !== seq.current) return null;
      if (skillRouteMissing(err)) {
        noteSkillsRoute(err);
        setQueue({ status: 'absent', items: [] });
        return null;
      }
      // A refresh that fails leaves the rows in place. The caller sees that
      // the read did not answer, and the sheet the owner is in stays open.
      if (quiet) return null;
      setQueue({ status: 'error', items: [] });
      return null;
    }
  };
  useEffect(() => { loadQueue(); }, [workspace]);
  useEffect(() => {
    if (queue.status !== 'loading') return;
    const start = Date.now();
    const timer = setInterval(() => {
      const ms = Date.now() - start;
      setElapsed(ms);
      if (ms >= 30000) {
        seq.current += 1;
        setQueue({ status: 'error', items: [] });
      }
    }, 200);
    return () => clearInterval(timer);
  }, [queue.status, workspace]);
  // A session that lapsed left one reason. Open that sheet once the row is
  // back; the owner presses Dismiss, the page does not.
  useEffect(() => {
    if (reopened.current || queue.status !== 'ready') return;
    const id = dismissReopenId();
    if (!id || !queue.items.some((row) => row.id === id)) return;
    reopened.current = true;
    setSheetId(id);
  }, [queue.status, queue.items]);

  if (queue.status === 'absent') return null;
  const phase = queue.status === 'loading' ? queueReadPhase(elapsed) : '';
  const sheet = sheetId ? queue.items.find((row) => row.id === sheetId) : null;
  const retry = () => { seq.current += 1; setQueue({ status: 'loading', items: [] }); setElapsed(0); loadQueue(); };
  return html`<section aria-label="Proposals" class="mb-6">
    ${paused && html`<p class="mb-3 text-[13px]">${QUEUE_PAUSED}</p>`}
    ${summary && html`<p class="mb-3 text-[13px] text-muted">${summary}</p>`}
    ${queue.status === 'error' && html`<${ErrorBlock} title=${QUEUE_LOAD_FAILED} onRetry=${retry} />`}
    ${phase === 'skeleton' && html`<div aria-busy="true" class="flex flex-col gap-2">${[0, 1].map((i) => html`<div key=${i} class="skeleton h-[68px] rounded-xl"></div>`)}</div>`}
    ${(phase === 'noted' || phase === 'retry') && html`<div aria-busy="true">
      <p class="mb-2 text-[13px] text-muted">${QUEUE_STILL_READING}</p>
      <div class="flex flex-col gap-2">${[0, 1].map((i) => html`<div key=${i} class="skeleton h-[68px] rounded-xl"></div>`)}</div>
      ${phase === 'retry' && html`<div class="mt-3"><${Button} onClick=${retry}>Retry</${Button}></div>`}
    </div>`}
    ${queue.status === 'ready' && queue.items.length === 0 && !summary && html`<p class="text-[13px] text-muted">${QUEUE_EMPTY}</p>`}
    ${gone && html`<p role="status" class="mb-3 text-[13px]">${gone}</p>`}
    ${queue.status === 'ready' && queue.items.length > 0 && html`<ul class="rounded-xl border border-line bg-panel divide-y divide-line">
      ${queue.items.map((row) => html`<li key=${row.id} class="flex flex-col gap-3 px-4 py-3.5 sm:flex-row sm:items-start">
        <div class="min-w-0 flex-1 flex flex-col gap-3 sm:flex-row sm:items-start">
          <div class="min-w-0 flex-1 flex flex-col gap-1">
            <span class="text-[13px] font-medium break-words">${row.name}</span>
            ${row.description && html`<p class="text-[13px] text-muted break-words">${row.description}</p>`}
            ${row.reason && html`<p class="text-[13px] text-muted break-words">${row.reason}</p>`}
            ${row.evidence?.quote && html`<p class="text-[13px] text-muted break-words">${row.evidence.quote}</p>`}
            ${proposalNoLongerApplies(row) && html`<p class="text-[13px] break-words">${proposalNoLongerApplies(row)}</p>`}
            ${row.open === true && proposalFileOnDisk(row, skills) && html`<p class="text-[13px] break-words">${LEFTOVER_ROW}</p>`}
          </div>
          <${Button} class="w-full sm:w-auto" onClick=${(e) => { opener.current = e.currentTarget; setGone(''); setSheetId(row.id); }}>Dismiss</${Button}>
        </div>
        ${sheet?.id === row.id && html`<${ProposalPanel} key=${row.id} proposal=${row} skills=${skills} workspace=${workspace}
          onClose=${() => { setSheetId(null); opener.current?.focus(); }}
          onMissing=${async () => { setGone(READ_GONE); setSheetId(null); opener.current?.focus(); await loadQueue(true); }}
          onRouteMissing=${onRouteMissing}
          reload=${() => loadQueue(true)} onDecided=${onDecided} />`}
      </li>`)}
    </ul>`}
  </section>`;
}

// A readable proposal is one the read rendered: a non-empty file and its digest.
// Anything else has no Accept. A disabled Accept is not a substitute.
function readableFile(doc) {
  return !!doc && doc.unreadable !== true && doc.open !== false && typeof doc.file === 'string' && doc.file !== '' && typeof doc.digest === 'string' && doc.digest !== '';
}

function ProposalPanel({ proposal, skills, workspace, onClose, onMissing, onRouteMissing, reload, onDecided }) {
  const [reason, setReason] = useState(dismissDraft(proposal.id));
  const [fault, setFault] = useState('');
  const [busy, setBusy] = useState(false);
  const [waited, setWaited] = useState(0);
  const [read, setRead] = useState({ status: 'loading', doc: null, error: '' });
  const [elapsed, setElapsed] = useState(0);
  const [level, setLevel] = useState('agent');
  const [accepting, setAccepting] = useState(false);
  const [acceptWait, setAcceptWait] = useState(0);
  const [acceptFault, setAcceptFault] = useState('');
  const [reread, setReread] = useState(false);
  const [holdAccept, setHoldAccept] = useState(false);
  const [overage, setOverage] = useState(null);
  const faultRef = useRef(null);
  const panelRef = useRef(null);
  const readSeq = useRef(0);
  const copy = dismissSheetCopy(proposal, skills);
  const wait = dismissWait(busy ? waited : 0);
  const described = [copy.help ? 'dismiss-help' : '', fault ? 'dismiss-fault' : ''].filter(Boolean).join(' ');
  const docu = read.doc;
  const fileShown = readableFile(docu) && (read.status === 'ready' || holdAccept);
  const canAccept = fileShown && read.status === 'ready' && !holdAccept;
  const phase = read.status === 'loading' ? queueReadPhase(elapsed) : '';
  const readLine = proposalReadLine(phase);
  useEffect(() => { panelRef.current?.focus(); }, []);
  useEffect(() => { if (fault) faultRef.current?.focus(); }, [fault]);
  useEffect(() => {
    const onKey = (e) => {
      if (e.key !== 'Escape' || busy || accepting) return;
      e.preventDefault();
      onClose();
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [busy, accepting]);
  useEffect(() => {
    if (!busy) { setWaited(0); return; }
    const start = Date.now();
    const timer = setInterval(() => setWaited(Date.now() - start), 200);
    return () => clearInterval(timer);
  }, [busy]);
  useEffect(() => {
    if (!accepting) { setAcceptWait(0); return; }
    const start = Date.now();
    const timer = setInterval(() => setAcceptWait(Date.now() - start), 200);
    return () => clearInterval(timer);
  }, [accepting]);
  // keep is the file already on screen. A rejected accept re-reads without
  // taking that file away, and without offering Accept until the new one lands.
  const loadRead = async (keep) => {
    const mine = ++readSeq.current;
    if (keep) setHoldAccept(true);
    else {
      setRead({ status: 'loading', doc: null, error: '' });
      setHoldAccept(false);
      setElapsed(0);
    }
    try {
      const body = await api.skillProposal(proposal.id, workspace);
      if (mine !== readSeq.current) return;
      if (body?.unreadable === true) {
        setRead({ status: 'unreadable', doc: body, error: '' });
        setReread(false);
        setAcceptFault('');
        setHoldAccept(false);
        return;
      }
      if (body && (body.open === false || readableFile(body))) {
        setRead({ status: 'ready', doc: body, error: '' });
        setReread(false);
        setAcceptFault('');
        setHoldAccept(false);
        return;
      }
      setRead({ status: 'error', doc: keep || null, error: '' });
      if (keep) setHoldAccept(true);
    } catch (err) {
      if (mine !== readSeq.current) return;
      if (skillRouteMissing(err)) {
        onRouteMissing(err);
        return;
      }
      if (err instanceof ApiError && err.status === 404) {
        onMissing();
        return;
      }
      if (err instanceof ApiError && err.status === 409) {
        setRead({ status: 'stale', doc: null, error: err.message || '' });
        setReread(false);
        setHoldAccept(false);
        return;
      }
      setRead({ status: 'error', doc: keep || null, error: errorText(err) });
      if (keep) setHoldAccept(true);
    }
  };
  useEffect(() => { loadRead(); }, [proposal.id, workspace]);
  useEffect(() => {
    if (read.status !== 'loading') return;
    const start = Date.now();
    const timer = setInterval(() => {
      const ms = Date.now() - start;
      setElapsed(ms);
      if (ms >= 30000) {
        readSeq.current += 1;
        setRead({ status: 'error', doc: null, error: '' });
      }
    }, 200);
    return () => clearInterval(timer);
  }, [read.status, proposal.id]);
  const onReason = (value) => {
    setReason(value);
    setDismissDraft(proposal.id, value);
    if (fault) setFault('');
  };
  const recorded = async (wasOpen) => {
    const items = await reload();
    await onDecided();
    setBusy(false);
    if (!Array.isArray(items)) return false;
    if (items.some((row) => row.id === proposal.id)) return false;
    toast(dismissedNotice(proposal.name, wasOpen));
    setDismissDraft(proposal.id, '');
    setFault('');
    onClose();
    return true;
  };
  const submit = async (e) => {
    e.preventDefault();
    const text = reason.trim();
    if (!text || busy || accepting) return;
    const wasOpen = proposal.open === true;
    setBusy(true);
    setFault('');
    try {
      await api.decideSkillProposal(proposal.id, { workspace, action: 'dismiss', reason: text });
      const gone = await recorded(wasOpen);
      if (!gone) setFault(DISMISS_NOT_YET);
    } catch (err) {
      const outcome = dismissFailure(err);
      if (outcome.kind === 'decided') {
        const gone = await recorded(wasOpen);
        if (!gone) onClose();
        return;
      }
      if (outcome.kind === 'unknown') {
        setFault(DISMISS_CONFIRM_UNKNOWN);
        const gone = await recorded(wasOpen);
        if (!gone) setFault(DISMISS_NOT_YET);
        return;
      }
      if (outcome.kind === 'gone') {
        toast(outcome.message);
        setDismissDraft(proposal.id, '');
        setBusy(false);
        await reload();
        await onDecided();
        onClose();
        return;
      }
      if (outcome.kind === 'login') {
        setDismissDraft(proposal.id, reason);
        setBusy(false);
        return;
      }
      setFault(outcome.message);
      setBusy(false);
      await reload();
      await onDecided();
    }
  };
  const accept = async () => {
    if (accepting || busy || !canAccept) return;
    const digest = docu.digest;
    const choice = docu.op === 'create' ? level : '';
    setAccepting(true);
    setAcceptFault('');
    setOverage(null);
    try {
      await api.decideSkillProposal(proposal.id, {
        workspace, action: 'accept', digest, level: choice || undefined,
      });
      toast(acceptedNotice(docu.name || proposal.name, choice === 'user' ? 'user' : 'agent'));
      setAccepting(false);
      await reload();
      await onDecided();
      onClose();
    } catch (err) {
      setAccepting(false);
      if (err instanceof ApiError && err.status === 409 && typeof err.overage === 'number') {
        setOverage(err.overage);
        return;
      }
      if (err instanceof ApiError && err.status === 409) {
        setAcceptFault(err.message || '');
        setReread(true);
        loadRead(docu);
        return;
      }
      if (err instanceof ApiError && err.status === 500) {
        setAcceptFault(ACCEPT_UNRECORDED);
        return;
      }
      setAcceptFault(errorText(err));
    }
  };
  const opLine = docu?.op === 'create' ? 'New skill' : docu?.op === 'patch' ? `Change to ${docu.target ?? ''}` : '';
  const levelWord = docu?.op === 'create' ? level : docu?.level;
  const meta = [docu?.root ? `root ${docu.root}` : '', levelWord ? `level ${levelWord}` : '', docu?.kind || ''].filter(Boolean).join(' · ');
  const staleLine = read.status === 'stale' ? `No longer applies: ${read.error}` : docu?.open === false ? proposalNoLongerApplies(docu) : '';
  return html`<div ref=${panelRef} id="proposal-panel" tabindex="-1" aria-labelledby="proposal-title"
    class="w-full sm:w-80 sm:shrink-0 rounded-xl border border-line bg-bg p-3 outline-none">
    <h3 id="proposal-title" class="text-[13px] font-medium break-words">${docu?.name || proposal.name}</h3>
    ${opLine && html`<p class="mt-1 text-[13px] break-words">${opLine}</p>`}
    ${meta && html`<p class="mt-1 text-xs text-faint break-words">${meta}</p>`}
    ${phase === 'skeleton' && html`<div aria-busy="true" class="skeleton mt-3 h-16 rounded-lg"></div>`}
    ${readLine && html`<p class="mt-3 text-[13px] text-muted">${readLine}</p>`}
    ${phase === 'retry' && html`<div class="mt-2"><${Button} onClick=${() => loadRead()}>Retry</${Button}></div>`}
    ${read.status === 'error' && html`<div class="mt-3">
      <p class="text-[13px]">${READ_FAILED}</p>
      ${read.error && html`<p class="mt-1 text-[13px] text-muted break-words">${read.error}</p>`}
      <div class="mt-2"><${Button} onClick=${() => loadRead(fileShown ? docu : null)}>Retry</${Button}></div>
    </div>`}
    ${read.status === 'unreadable' && html`<div class="mt-3">
      <p class="text-[13px]">${READ_UNREADABLE}</p>
      ${docu?.unreadableCause && html`<p class="mt-1 text-[13px] break-words">${docu.unreadableCause}</p>`}
    </div>`}
    ${staleLine && html`<p class="mt-3 text-[13px] break-words">${staleLine}</p>`}
    ${fileShown && html`<div class="mt-3">
      <p class="text-[13px] font-medium">${ACCEPT_BODY}</p>
      <pre tabindex="0" class="mt-1 max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-lg border border-line bg-raised p-2 font-mono text-xs">${docu.file}</pre>
      <p class="mt-2 text-[13px] text-muted">${ACCEPT_WRITES}</p>
      ${docu.op === 'create' && html`<fieldset class="mt-3 border-0 p-0 m-0">
        <legend class="text-[13px] font-medium mb-1">${ACCEPT_WHO}</legend>
        ${[['agent', 'The loop (agent)'], ['user', 'You (user)']].map(([value, text]) => html`<label key=${value} class="flex items-center gap-2 min-h-11">
          <input type="radio" name="proposal-level" value=${value} checked=${level === value} disabled=${accepting}
            onChange=${() => setLevel(value)} />
          <span class="text-[13px]">${text}</span>
        </label>`)}
      </fieldset>`}
      ${docu.evidence?.quote && html`<p class="mt-2 text-[13px] text-muted break-words">${docu.evidence.quote}</p>`}
      ${(canAccept || accepting) && html`<div class="mt-3"><${Button} kind="primary" disabled=${accepting} onClick=${accept}>${accepting ? 'Accepting…' : 'Accept'}</${Button}></div>`}
      ${acceptWaitNote(accepting ? acceptWait : 0) && html`<p role="status" class="mt-2 text-[13px] text-muted">${acceptWaitNote(accepting ? acceptWait : 0)}</p>`}
    </div>`}
    ${overage !== null && html`<div class="mt-3">
      <p class="text-[13px]">${String(overage)}</p>
      <p class="mt-1 text-[13px]">${ACCEPT_BUDGET}</p>
    </div>`}
    ${(acceptFault || reread) && html`<div class="mt-3">
      ${acceptFault && html`<p role="alert" class="text-[13px] break-words">${acceptFault}</p>`}
      ${reread && html`<p class="mt-1 text-[13px]">${READ_AGAIN}</p>`}
    </div>`}
    <form id="skill-dismiss" class="mt-4" method="post" noValidate onSubmit=${submit}>
      ${copy.file && html`<p class="text-[13px] break-words">${copy.file}</p>`}
      ${copy.patch && html`<p class="mt-3 text-[13px] break-words">${copy.patch}</p>`}
      ${copy.help && html`<p id="dismiss-help" class="text-[13px] text-muted break-words">${copy.help}</p>`}
      <div class="mt-3 flex flex-col gap-1">
        <label for="dismiss-reason" class="text-[13px] font-medium">Reason</label>
        <textarea id="dismiss-reason" name="reason" required rows="3" disabled=${busy} value=${reason}
          aria-describedby=${described || undefined} aria-invalid=${fault ? 'true' : 'false'}
          onInput=${(e) => onReason(e.target.value)}
          class="w-full rounded-lg bg-raised border border-line px-2.5 py-2 text-[13px] outline-none focus:border-accent"></textarea>
      </div>
      ${fault && html`<p ref=${faultRef} id="dismiss-fault" tabIndex=${-1} role="alert" class="mt-3 text-[13px]">${fault}</p>`}
      ${wait.note && html`<p role="status" class="mt-3 text-[13px] text-muted">${wait.note}</p>`}
      <div class="mt-3"><${Button} kind="primary" type="submit" busy=${wait.spinner} disabled=${!reason.trim() || busy || accepting}>Dismiss</${Button}></div>
    </form>
  </div>`;
}
