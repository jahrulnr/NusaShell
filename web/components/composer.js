// Composer: per-room draft — Enter stays the textarea's own newline;
// Ctrl/⌘+Enter delivers. While the live turn declares steerable, it steers
// that exact turn; the menu's Add to queue is the only explicit queue. Both
// carry the same draft — text, selections, and attachments.
// A turn that does not declare it, and anything else that keeps the room
// busy, queues — except an agent Yield path, whose words wait for tools
// then the next prompt, not the ordinary queue. Stop is always its own control.
import { html, useEffect, useLayoutEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, emit, toast, askConfirm } from '../lib/store.js';
import { submit, cancel, roomBusy, canSteer, hasOpenInputs, selection, retryCommand, dismissCommand, recallSteer, recallQueuedInput, editQueuedInput, queuedEditable, resumeHeldInputs, cancelHeldInputs, attachFiles, attachWorkspaceFile, removeFile, navigate, quotedDraft, removeQuote, loadSidekick, loadLead, loadExecSessions, stopExecSession, stopSidekick, fusionPeerState, fusionPeerElapsed, studioKind, studioSeedNotice, studioSeedMissing, studioEvidence, studioIntakeState } from '../lib/chat.js';
import { openPreview } from './preview.js';
import { QuestionDock } from './elicitation.js';
import { api, errorText } from '../lib/api.js';
import { useFreshness } from '../lib/freshness.js';
import { Icon } from './icons.js';
import { cx, Dialog, Popover, Kbd, Spinner, Marker, usePopoverOpen } from './ui.js';
import { chatOrigin, latestReview, provenance, senderHead } from '../lib/turn.js';
import { roomFusion, sidePicked } from '../lib/fusions.js';
import { sideLabel } from './pickers.js';
import { CriticCard } from './toolcard.js';
import { ThreadSettingsChip, ContextBar } from './threadsettings.js';
import { useReferenceChoices, ReferenceMenu, stepSlashTab } from './references.js';
import { StudioReferences } from './studio-references.js';
import { placeParams } from '../lib/place.js';
import { referenceTrigger, reconcileReferences, editReferences, withoutReference, liveReferences, referenceLabel, referenceURL, insertReference } from '../lib/references.js';
import { keepView } from '../lib/views.js';
import { intakeFileBatch, intakeFor, referenceEvidence, studioReferenceAvailable } from '../lib/studio-intake.js';
import { readDrag, dragKind, DRAG_KINDS, DRAG_MAX, DRAG_MAX_TEXT } from '../lib/dnd.js';
import { collectDropped, DROPPED_FOLDER_TEXT } from '../lib/files.js';
import { useCommands, parseCommand, isNativeCommand, commandBusyLabel, firstEnabled, stepRow } from '../lib/commands.js';
import { bindingSentence, catalogChecked, isAgentGone, isBindingBroken } from '../lib/binding.js';
import { localModelsRefusedText } from '../lib/disclosures.js';
import { hasLocalTextModel } from '../lib/models.js';
import { useAutoGrow } from '../lib/autogrow.js';
import { draftBlocks, draftEdit } from '../lib/draftblocks.js';
import { applyEdit } from './mdeditor.js';

const isMac = /Mac|iPhone|iPad/.test(navigator.platform);

// What the overlay says a drop does. A drag's data is unreadable until the drop,
// so the line names the kind of selection, not the thread or file it carries.
const DROP_LINE = { files: 'Drop files to attach', conversation: 'Drop to mention', project: 'Drop to mention', file: 'Drop to reference', folder: 'Drop to reference', ticket: 'Drop to reference', browser_tab: 'Drop to reference', skill: 'Drop to reference', mcp: 'Drop to reference', memory: 'Drop to reference', automation: 'Drop to reference' };

// dropLine is what the overlay says a drop does. A named selection's drop
// is a reference or a mention — the studio intake's verdict says which,
// and a refusal names its reason. A file's medium is unreadable until the
// drop, so the file kinds keep the studio's own promise.
const dropLine = (room, kind) => {
  if (kind !== 'file' && kind !== 'files') {
    const verdict = intakeFor(room, { kind }, {});
    if (verdict.action === 'refuse') return verdict.message;
    return DROP_LINE[kind] || '';
  }
  const studio = studioKind(room);
  if (studio === 'speech') return 'Speech takes text only';
  if (studio) {
    const evidence = studioEvidence(room) || {};
    if (!studioReferenceAvailable(studio, evidence)) return 'This model takes no reference files';
    // Unknown references may attach, but the overlay does not claim the
    // provider will take them; only positive evidence earns the specific hint.
    return 'Drop files to attach';
  }
  return DROP_LINE[kind] || '';
};

// draftLayer is the drawn side of the composer draft: the same text the
// textarea holds, with fenced blocks boxed and quotes barred. Every text
// div ends in a zero-width space so an empty last line keeps its height.
// Nothing here may move a glyph — the layer borrows the field's box and
// typography through the shared .composer-input class.
const ZWSP = '\u200b';
const draftLayer = (segs) => segs.map((s, i) => {
  if (s.kind === 'plain') return html`<div key=${i}>${s.text}${ZWSP}</div>`;
  if (s.kind === 'code') return html`<div key=${i} class="draft-code">
    <div class="draft-open"><span class="draft-codeicon"><${Icon} name="code" size=${12} /></span><span class="draft-mark">${s.open.mark}</span><span class="draft-info">${s.open.info}</span>${!s.open.info && html`<span class="draft-hint">language</span>`}${ZWSP}</div>
    ${s.body !== null && html`<div>${s.body}${ZWSP}</div>`}
    ${s.close !== null && html`<div class="draft-mark">${s.close}${ZWSP}</div>`}
  </div>`;
  return html`<div key=${i} class="draft-quote">${s.lines.map((l, j) => html`<div key=${j}><span class="draft-mark">${l.mark}</span>${l.text}${ZWSP}</div>`)}</div>`;
});

// studioHint is the composer's affirmative reference hint. It appears only
// for positive supported evidence: image and music have one reference kind,
// while video's broad hint is true only when both frame roles and audio are
// supported. Unknown state stays silent rather than implying acceptance.
function studioHint(room, kind) {
  const evidence = studioEvidence(room) || {};
  if ((kind === 'image' || kind === 'music') && referenceEvidence('image', evidence).status === 'supported') {
    return kind === 'image' ? 'Drop images here to use them as references.' : 'Drop an image here to use it as a reference.';
  }
  if (kind === 'video' && ['firstFrame', 'lastFrame', 'audio'].every((key) => referenceEvidence(key, evidence).status === 'supported')) {
    return 'Drop a first frame, a last frame, or audio for the soundtrack.';
  }
  return '';
}

// CommandReceipt is the command as it runs: what it is doing, and — after two
// seconds — how long it has been doing it. The raw line is not echoed: the
// busy label already names the action, and for any other command the fallback
// "Running /name" carries the name itself. The clock is decoration for a
// reader: aria-hidden, so a screen reader hears the state once instead of a
// number every second.
export function CommandReceipt({ command }) {
  const [, tick] = useState(0);
  useEffect(() => {
    const t = setInterval(() => tick((n) => n + 1), 1000);
    return () => clearInterval(t);
  }, [command.startedAt]);
  const secs = Math.floor((Date.now() - command.startedAt) / 1000);
  return html`<div class="flex items-center gap-1.5 px-3 pt-2 min-w-0 text-xs text-muted" role="status">
    <${Spinner} size=${12} />
    <span class="truncate">${commandBusyLabel(command.name)}…</span>
    ${secs >= 2 && html`<span class="ml-auto shrink-0 tabular-nums text-xs text-muted" aria-hidden="true">${secs}s</span>`}
  </div>`;
}

// CommandFailure is a command the server refused while the owner was already
// writing the next message: the receipt stays, with the reason, and the text
// stays where it is. Retry only when resending cannot run the action twice.
export function CommandFailure({ room, field }) {
  const c = room.command;
  return html`<div class="flex flex-wrap items-center gap-x-2 gap-y-1.5 px-3 pt-2 text-xs" role="alert">
    <${Icon} name="alert" size=${13} class="text-bad shrink-0" />
    <span class="font-mono shrink-0 text-muted">${c.text}</span>
    <span class="min-w-0 break-words text-muted">${c.error || 'The command failed.'}</span>
    <span class="ml-auto flex items-center gap-1.5 shrink-0">
      ${c.retry && html`<button type="button" onClick=${() => retryCommand(room)}
        class="h-6 px-2 rounded-md border border-line text-xs text-fg hover:bg-hover">Retry</button>`}
      <button type="button" onClick=${() => { dismissCommand(room); field?.current?.focus(); }}
        class="h-6 px-2 rounded-md text-xs text-muted hover:text-fg hover:bg-hover">Dismiss</button>
    </span>
  </div>`;
}


const MOD = isMac ? '⌘' : 'Ctrl';

const fmtSize = (n) => (n >= 1 << 20 ? (n / (1 << 20)).toFixed(1) + ' MB' : n >= 1024 ? Math.round(n / 1024) + ' KB' : n + ' B');

// QuoteChip is one passage the draft answers: the quote in a line, whether
// a reply rides with it, and — opened — the whole quote and its reply to
// edit before sending.
function QuoteChip({ room, q }) {
  const [open, setOpen] = useState(false);
  const [, bump] = useState(0);
  return html`<div class=${cx('rounded-lg border border-line bg-panel text-sm min-w-0', open && 'pb-2')}>
    <div class="flex items-center gap-2 h-8 pl-2 pr-1 min-w-0">
      <button type="button" onClick=${() => setOpen(!open)} aria-expanded=${open} title=${open ? 'Fold the quote' : 'Show the quote and its reply'}
        class="flex-1 min-w-0 flex items-center gap-2 h-full text-left outline-none focus-visible:underline">
        <${Icon} name="reply" size=${14} class="text-faint shrink-0" />
        <span class="truncate text-muted">“${q.text.replace(/\s+/g, ' ')}”</span>
      </button>
      ${q.from && q.from.id !== room.sideOf?.id && html`<span class="shrink-0 text-2xs text-faint truncate max-w-32" title=${'From ' + q.from.title}>from ${q.from.title}</span>`}
      ${q.reply && html`<span class="shrink-0 h-5 px-1.5 inline-flex items-center rounded-md bg-hover text-2xs text-muted">With reply</span>`}
      <button type="button" aria-label="Remove this quote" title="Remove this quote" onClick=${() => removeQuote(room, q.key)}
        class="size-6 shrink-0 inline-flex items-center justify-center rounded text-faint hover:text-fg hover:bg-hover"><${Icon} name="x" size=${12} /></button>
    </div>
    ${open && html`<div class="px-2.5 flex flex-col gap-2">
      <blockquote class="quote-chip-text border-l-2 border-line pl-2.5 text-muted whitespace-pre-wrap max-h-40 overflow-y-auto">${q.text}</blockquote>
      <textarea rows=${1} value=${q.reply} placeholder="Reply to this passage…" aria-label="Reply to the quote"
        onInput=${(e) => { q.reply = e.target.value; e.target.style.height = 'auto'; e.target.style.height = e.target.scrollHeight + 'px'; bump((n) => n + 1); }}
        onBlur=${() => { q.reply = q.reply.trim(); emit(); }}
        class="w-full resize-none rounded-md border border-line bg-raised px-2 py-1.5 text-sm outline-none focus:border-accent/60 max-h-32"></textarea>
    </div>`}
  </div>`;
}

// EXEC_TRAY_WINDOW is how many roster rows the expanded tray mounts at
// once; Show more grows it by the same step. The roster itself is the
// server's whole list — the window only bounds the DOM.
const EXEC_TRAY_WINDOW = 10;

const TONE = { accent: 'text-accent', muted: 'text-muted', warn: 'text-warn', faint: 'text-faint', bad: 'text-bad' };

// fmtElapsed is the tray's running clock: m:ss under an hour — the same
// shape fmtClock gives the dictation timer — and h:mm:ss once the work
// outlives one.
const fmtElapsed = (ms) => {
  const s = Math.max(0, Math.floor(ms / 1000));
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), sec = s % 60;
  const mm = String(m).padStart(2, '0'), ss = String(sec).padStart(2, '0');
  return h ? `${h}:${mm}:${ss}` : `${m}:${ss}`;
};

const trayLinkClass = 'text-xs text-muted hover:text-fg px-1.5 h-6 inline-flex items-center rounded hover:bg-hover shrink-0';

// FusionPeerRow is one fusion peer in the tray — a lead's sidekick or a
// sidekick's lead: what the peer is doing now, read from its own room, and
// the way into that room. A fusion peer stays out of the thread list, so
// this row is where the owner finds their way between the two. The clock
// rides the states that mean the peer's turn is live — Working, or parked
// on the owner's answer — and Stop is the owner's cancel of a sidekick's
// live turn; the lead row has no such route.
function FusionPeerRow({ room: r, kind }) {
  const lead = kind === 'lead';
  const id = lead ? r.info.sidekickOf : r.info.sidekickId;
  const peer = lead ? r.lead : r.sidekick;
  const state = fusionPeerState(peer);
  const label = peer?.label ? '@' + peer.label : '';
  // The lead's row names its thread when it has no label; the sidekick row
  // keeps the label alone, as it always has.
  const name = label || (lead ? peer?.title || '' : '');
  const noun = lead ? 'Lead' : 'Sidekick';
  const hint = lead
    ? "Back to the lead's thread"
    : "Open the sidekick's thread";
  const timed = fusionPeerElapsed(peer);
  const stoppable = !lead && !!peer?.activeTurnId;
  const stopping = !!r.sidekickStopping;
  const stop = async () => {
    const yes = await askConfirm({ title: 'Stop the sidekick?', body: 'Its current work ends here. What it has read and done stays for the next handoff.', confirm: 'Stop', danger: true });
    if (yes && r.info?.sidekickId === id) stopSidekick(r);
  };
  return html`<div data-tray-row=${kind} class="flex items-center gap-2 min-w-0">
    ${state.busy ? html`<${Spinner} size=${14} />` : html`<${Icon} name="link" size=${14} class="text-accent shrink-0" />`}
    <span class="shrink-0">${noun}</span>
    ${name && html`<span class="min-w-0 truncate font-mono text-xs text-muted">${name}</span>`}
    ${stoppable && html`<button type="button" disabled=${stopping} aria-label="Stop sidekick" onClick=${stop}
      class="text-xs text-muted hover:text-fg px-1.5 h-6 rounded hover:bg-hover disabled:opacity-50 shrink-0">${stopping ? 'Stopping…' : 'Stop'}</button>`}
    <span class="flex-1"></span>
    ${state.word && html`<span class=${cx('text-xs shrink-0', TONE[state.tone])}>${state.word}</span>`}
    ${timed > 0 && html`<span class="text-xs shrink-0 tabular-nums text-faint" aria-hidden="true">${fmtElapsed(Date.now() - timed)}</span>`}
    <a href=${'#/c/' + encodeURIComponent(id)} title=${hint}
      class=${trayLinkClass}>Open</a>
  </div>`;
}

// criticRowState names the Critic row's word and tone for one review: the
// review's state and, when the call named one, its checkpoint.
function criticRowState(review) {
  const what = { plan: 'the plan', result: 'the result' }[review.view.checkpoint] || '';
  if (review.state === 'running') return { word: what ? `Reviewing ${what}` : 'Reviewing', tone: 'accent' };
  if (review.state === 'completed') return { word: what ? `Reviewed ${what}` : 'Reviewed', tone: 'faint' };
  if (review.state === 'stopped') return { word: 'Stopped', tone: 'warn' };
  return { word: 'No review', tone: 'warn' };
}

// CriticRow is the fusion lead's read-only reviewer in the tray: the newest
// review the room holds — running, done, failed, or stopped — its critic, a
// live clock while it runs, a summary on the status, and an Open link just
// like the Sidekick row. The Tray owns the summary across folds.
function CriticRow({ review, label, roomId, onSummary }) {
  const { state, startedAt } = review;
  const running = state === 'running';
  const { word, tone } = criticRowState(review);
  return html`<div data-tray-row="critic" class="flex items-center gap-2 min-w-0">
    ${running ? html`<${Spinner} size=${14} />` : html`<${Icon} name="link" size=${14} class="text-accent shrink-0" />`}
    <span class="shrink-0">Critic</span>
    ${label && html`<span class="min-w-0 truncate font-mono text-xs text-muted">${label}</span>`}
    <span class="flex-1"></span>
    <button type="button" title="Review summary" aria-haspopup="dialog" onClick=${onSummary}
      class=${cx('text-xs shrink-0 whitespace-nowrap h-6 underline decoration-dotted underline-offset-2 hover:text-fg', TONE[tone])}>${word}</button>
    ${running && startedAt > 0 && html`<span class="text-xs shrink-0 tabular-nums text-faint" aria-hidden="true">${fmtElapsed(Date.now() - startedAt)}</span>`}
    <a href=${'#/c/' + encodeURIComponent(roomId) + '/critic'} title="Open the critic conversation" class=${trayLinkClass}>Open</a>
  </div>`;
}

// ExecRow is one live agent background session in the tray — the label
// the session carries, how long it has run, and the owner's Stop. The
// label truncates with its full text on title; the clock and the action
// never give way, and a refused stop's reason wraps under the row.
function ExecRow({ room: r, item }) {
  const sess = r.execSessions;
  const stopping = !!sess.stopping[item.id];
  const err = sess.stopErrors[item.id] || '';
  const started = item.startedAt ? Date.parse(item.startedAt) : 0;
  const label = item.label || 'Background session';
  return html`<div data-tray-row="exec" class="flex flex-col min-w-0">
    <div class="flex items-center gap-2 min-w-0">
      <${Icon} name="terminal" size=${14} class="text-accent shrink-0" />
      <span class="flex-1 min-w-0 truncate" title=${label}>${label}</span>
      ${started > 0 && html`<span class="text-xs shrink-0 tabular-nums text-faint" aria-hidden="true">${fmtElapsed(Date.now() - started)}</span>`}
      <button type="button" disabled=${stopping} aria-label=${'Stop ' + label} onClick=${() => stopExecSession(r, item)}
        class="text-xs text-muted hover:text-fg px-1.5 h-6 rounded hover:bg-hover disabled:opacity-50 shrink-0">${stopping ? 'Stopping…' : 'Stop'}</button>
    </div>
    ${err && html`<div class="text-xs text-bad break-words" role="alert">Could not stop: ${err}</div>`}
  </div>`;
}

// Tray stacks what rides beside the composer: the fusion peers and critic,
// inputs steered into the running turn, the room's durable queue, and its
// background work — as many rows as the room holds. One row shows as it is;
// two or more collapse into one line naming what the room has, which the
// owner opens and closes with one click, so the tray never pushes the
// transcript away unasked.
export function Tray({ room }) {
  const r = room;
  const s = useStore();
  // openRoom and criticDialog are the ids of the room whose tray is expanded
  // and whose review dialog is open: both live here, keyed by room, so the
  // composer switching rooms never carries one room's open state into the
  // next — and folding the tray does not close the dialog. Mounting in a room
  // opens nothing; leaving it closes both.
  const [openRoom, setOpenRoom] = useState('');
  const [criticDialog, setCriticDialog] = useState('');
  const [, setClockTick] = useState(0);
  const trayRoom = useRef(r.id);
  useEffect(() => {
    if (trayRoom.current === r.id) return;
    trayRoom.current = r.id;
    setOpenRoom('');
    setCriticDialog('');
  }, [r.id]);
  const studio = !!studioKind(r);
  // Only a fusion lead room reads the review: the composer renders on every
  // key press, and no other room has a Critic row to draw.
  const owned = studio ? null : roomFusion(r.info, selection(r), s.fusions);
  const review = owned?.role === 'lead' ? latestReview(r) : null;
  const sideId = r.info?.sidekickId || '';
  const leadId = r.info?.sidekickOf || '';
  useEffect(() => { if (sideId) loadSidekick(r); }, [r.id, sideId]);
  useEffect(() => { if (leadId) loadLead(r); }, [r.id, leadId]);
  // The background roster is the room's own read: it loads with the tray,
  // follows exec-sessions notices for this room only, and revalidates
  // fully on reconnect and focus like every freshness subscriber.
  useEffect(() => { if (r.id) loadExecSessions(r); }, [r.id]);
  useFreshness(['exec-sessions'], ({ all, changes }) => {
    if (all || changes.some((c) => !c.id || c.id === r.id)) loadExecSessions(r);
  });
  // A file-only input still reads as something: the names it carried.
  const inputLabel = (input) => input.text || (input.files || []).map((f) => f.name).join(', ');
  // Status names the path — steered / queued / held — and never claims
  // "sent" before the turn folds or yields the input.
  const agentRoom = selection(r).runtime === 'agent';
  const stateLabel = {
    sending: 'Steering…',
    // Agent Yield path: not folded mid-turn — waits for tools, then the
    // next prompt. Harness fold: already steered into the turn.
    pending: agentRoom ? 'Waits for tools — then the next turn' : 'Steered',
    unknown: 'Delivery unknown — check the thread',
  };
  // The critic's label is left out once the fusion has no critic: the row still
  // shows the review the room holds.
  const criticLabel = review && sidePicked(owned?.fusion?.critic) ? sideLabel(s, owned.fusion.critic) : '';
  const sideRows = !studio
    ? [sideId && html`<${FusionPeerRow} key="sidekick" room=${r} kind="sidekick" />`,
       review && html`<${CriticRow} key="critic" review=${review} label=${criticLabel} roomId=${r.id} onSummary=${() => setCriticDialog(r.id)} />`,
       leadId && html`<${FusionPeerRow} key="lead" room=${r} kind="lead" />`].filter(Boolean)
    : [];
  const steerRows = r.steers.map((s) => html`<div key=${'s:' + s.inputId} data-tray-row="steer" class="flex items-center gap-2 min-w-0">
      <${Icon} name="steer" size=${14} class="text-accent shrink-0" />
      <span class="flex-1 truncate">${inputLabel(s)}</span>
      <span class=${cx('text-xs shrink-0', s.state === 'unknown' ? 'text-warn' : 'text-faint')}>${stateLabel[s.state] || s.state}</span>
      ${s.state === 'pending' && html`<button type="button" onClick=${() => recallSteer(r, s.inputId)} class="text-xs text-muted hover:text-fg px-1.5 h-6 rounded hover:bg-hover">Recall</button>`}
      ${s.state === 'unknown' && html`<button type="button" onClick=${() => { r.steers = r.steers.filter((x) => x !== s); emit(); }} class="text-xs text-muted hover:text-fg px-1.5 h-6 rounded hover:bg-hover">Dismiss</button>`}
    </div>`);
  const inputItems = r.inputItems || [];
  const heldItems = inputItems.filter((x) => x.status === 'held');
  const queueRows = inputItems.map((item) => {
    const held = item.status === 'held';
    const names = (item.input?.attachments || []).map((a) => a.name).filter(Boolean);
    const preview = item.text || names.join(', ');
    const origin = provenance(item);
    const head = senderHead(origin, r);
    const contact = item.chat?.channel && !item.chat.owner ? chatOrigin(item.chat) : null;
    const sender = head ? [head.eyebrow, head.name].filter(Boolean).join(' · ') : (contact?.label || '');
    return html`<div key=${'i:' + item.inputId} data-tray-row="queued" class="flex items-center gap-2 min-w-0">
      <${Icon} name="queue" size=${14} class=${cx('shrink-0', held ? 'text-warn' : 'text-faint')} />
      <span class="flex-1 min-w-0">
        ${sender && html`<span class="block text-2xs text-faint break-words">${sender}</span>`}
        <span class=${cx('block truncate', held ? '' : 'text-muted')}>${preview || 'Message'}</span>
      </span>
      <span class=${cx('text-xs shrink-0', held ? 'text-warn' : 'text-faint')}>${held ? 'Held' : 'Queued'}</span>
      ${queuedEditable(item) && html`<button type="button" title="Move back to the draft" onClick=${() => editQueuedInput(r, item)} class="text-xs text-muted hover:text-fg px-1.5 h-6 rounded hover:bg-hover">Edit</button>`}
      <button type="button" aria-label="Remove from queue" onClick=${() => recallQueuedInput(r, item)} class="text-faint hover:text-fg size-6 inline-flex items-center justify-center rounded hover:bg-hover"><${Icon} name="x" size=${13} /></button>
    </div>`;
  });
  // The roster is the server's whole list; only the first window mounts,
  // and Show more grows the window. The tray's row count also counts the
  // roster rows the window has not reached.
  const execAll = r.execSessions?.items || [];
  const execShown = r.execShown || EXEC_TRAY_WINDOW;
  const execVisible = execAll.slice(0, execShown);
  const execRows = execVisible.map((item) => html`<${ExecRow} key=${'x:' + item.id} room=${r} item=${item} />`);
  const unmountedExec = execAll.length - execVisible.length;
  // A first-read failure is its own row with Retry; it is one of the tray's
  // rows, not a special case outside the fold.
  const execFailed = r.execSessions?.status === 'error' && !execAll.length;
  const errRow = execFailed && html`<div key="err:" data-tray-row="exec-error" class="flex items-center gap-2 text-xs text-muted min-w-0">
      <span class="flex-1 min-w-0 truncate">Could not load background work</span>
      <button type="button" onClick=${() => loadExecSessions(r)} class="shrink-0 text-accent hover:underline">Retry</button>
    </div>`;
  const rows = [errRow, ...sideRows, ...steerRows, ...queueRows, ...execRows].filter(Boolean);
  // total counts every row the tray has: the mounted rows and the roster
  // rows the window has not reached yet.
  const total = rows.length + unmountedExec;
  // A tray that drops to one row folds again, so a later second row starts
  // folded too.
  useEffect(() => { if (total < 2) setOpenRoom(''); }, [total]);
  const folds = total > 1;
  const expanded = folds && openRoom === r.id;
  const folded = folds && !expanded;
  // The folded line names what the room has: attention first — what waits on
  // the owner, in the warn tone (bad for a failed peer) — then what is
  // working, muted. Each word reads the same state its row draws.
  const peerWord = (noun, peer) => {
    const st = fusionPeerState(peer);
    return {
      text: st.word ? `${noun} ${st.word[0].toLowerCase()}${st.word.slice(1)}` : noun,
      tone: st.tone === 'bad' ? 'text-bad' : st.tone === 'warn' ? 'text-warn' : 'text-muted',
      busy: !!st.busy,
    };
  };
  const peerWords = studio ? []
    : [...(sideId ? [peerWord('Sidekick', r.sidekick)] : []), ...(leadId ? [peerWord('Lead', r.lead)] : [])];
  const unknownSteers = r.steers.filter((x) => x.state === 'unknown').length;
  const steered = r.steers.length - unknownSteers;
  const queued = inputItems.length - heldItems.length;
  const criticWord = review
    ? { running: 'Critic reviewing', completed: 'Critic reviewed', failed: 'Critic no review', stopped: 'Critic stopped' }[review.state] || ''
    : '';
  const foldWords = folds ? [
    ...peerWords.filter((w) => w.tone !== 'text-muted'),
    heldItems.length > 0 && { text: `${heldItems.length} held`, tone: 'text-warn' },
    unknownSteers > 0 && { text: `${unknownSteers} undelivered`, tone: 'text-warn' },
    execFailed && { text: 'Background work not loaded', tone: 'text-warn' },
    ...peerWords.filter((w) => w.tone === 'text-muted'),
    criticWord && { text: criticWord, tone: 'text-muted' },
    execAll.length > 0 && { text: `${execAll.length} running`, tone: 'text-muted' },
    steered > 0 && { text: `${steered} steered`, tone: 'text-muted' },
    queued > 0 && { text: `${queued} queued`, tone: 'text-muted' },
  ].filter(Boolean) : [];
  // While folded the line spins for whatever is busy — a peer turn, a critic
  // review, a background session — and rests on the queue mark otherwise.
  const foldBusy = peerWords.some((w) => w.busy) || review?.state === 'running' || execAll.length > 0;
  // Timed rows are the exec sessions with a start and the fusion peers
  // whose live turn has one — only the rows actually rendered count, so a
  // studio room's unloaded peer records never tick a clock nobody sees.
  // The tray runs one clock, and only while a timed row is on screen: the
  // folded line carries no clock.
  const timedKeys = new Set();
  if (sideRows.length) {
    if (sideId && fusionPeerElapsed(r.sidekick) > 0) timedKeys.add('sidekick');
    if (leadId && fusionPeerElapsed(r.lead) > 0) timedKeys.add('lead');
    if (review && review.state === 'running' && review.startedAt > 0) timedKeys.add('critic');
  }
  for (const item of execVisible) if (item.startedAt) timedKeys.add('x:' + item.id);
  const visibleTimed = !folded && timedKeys.size > 0;
  useEffect(() => {
    if (!visibleTimed) return;
    const t = setInterval(() => setClockTick((n) => n + 1), 1000);
    return () => clearInterval(t);
  }, [visibleTimed]);
  if (!total) return null;
  // The held banner heads the tray whenever the server list holds records
  // the owner must decide on — Resume returns them to waiting in order,
  // Cancel recalls each. The reason line names the rule that held them.
  const heldReason = { failed: 'Held because the last turn failed, was stopped, or could not start.', aged: 'Held because it waited more than 12 hours.' }[heldItems[0]?.holdReason] || '';
  const heldBanner = heldItems.length > 0 && html`<div data-tray-row="held" class="flex flex-col gap-1.5 rounded-lg border border-warn/40 bg-warn/5 px-2.5 py-2">
    <div class="text-sm">${heldItems.length === 1 ? '1 message is waiting for your decision' : `${heldItems.length} messages are waiting for your decision`}</div>
    ${heldReason && html`<div class="text-xs text-muted">${heldReason}</div>`}
    <div class="flex items-center gap-2">
      <button type="button" onClick=${() => resumeHeldInputs(r)} class="text-xs text-accent hover:underline">Resume</button>
      <button type="button" onClick=${() => cancelHeldInputs(r)} class="text-xs text-muted hover:text-fg">Cancel</button>
    </div>
  </div>`;
  // The fold control is the whole tray while folded and sits at the bottom
  // while expanded — the same place, so the second click lands where the
  // first one did. It stays outside the rows' scroll box: a long list never
  // scrolls it away.
  const foldLine = (isOpen) => html`<button type="button" data-tray-fold aria-expanded=${isOpen ? 'true' : 'false'}
    onClick=${() => setOpenRoom(isOpen ? '' : r.id)}
    class="flex h-6 w-full min-w-0 shrink-0 items-center gap-2 text-left text-xs text-muted">
    ${foldBusy ? html`<${Spinner} size=${14} />` : html`<${Icon} name="queue" size=${14} class="text-faint shrink-0" />`}
    <span class="flex-1 min-w-0 truncate text-left">
      ${isOpen ? 'Show less' : foldWords.map((w, i) => html`${i > 0 ? ' · ' : ''}<span key=${i} class=${w.tone}>${w.text}</span>`)}
    </span>
    <${Icon} name=${isOpen ? 'chevronDown' : 'chevronUp'} size=${14} class="shrink-0 text-faint" />
  </button>`;
  // Keep the dialog before the changing rows. Moving an open native dialog
  // loses its top-layer position, and removing it on Close drops focus.
  return html`<div data-tray class="mx-3 mb-0 rounded-t-xl border border-b-0 border-line bg-panel/80 px-3 py-2 flex flex-col gap-1.5 text-sm max-h-[20vh] sm:max-h-[30vh]">
    <${Dialog} key="critic-summary" open=${criticDialog === r.id && !!review} onClose=${() => setCriticDialog('')}
      title=${review?.view.verb || 'Critic summary'} class="overscroll-contain" bodyClass="overscroll-contain">
      ${review && (review.state === 'stopped' && !review.view.critique
        ? html`<p class="text-sm text-muted">The review stopped when the turn ended.</p>`
        : html`<${CriticCard} item=${{ ...review.item, id: review.id + ':tray' }} view=${review.view} running=${review.state === 'running'} />`)}
    </${Dialog}>
    ${folded ? foldLine(false) : html`<div class="flex flex-col gap-1.5 min-h-0 overflow-y-auto">
        ${heldBanner}
        ${rows}
        ${unmountedExec > 0 && html`<button type="button" onClick=${() => { r.execShown = execShown + EXEC_TRAY_WINDOW; emit(); }}
          class="self-start text-xs text-accent hover:underline px-1 h-6">Show more</button>`}
      </div>
      ${folds ? foldLine(true) : ''}`}
  </div>`;
}

// canDictate: the browser can record the microphone for voice input.
export const canDictate = () => !!(navigator.mediaDevices?.getUserMedia && window.MediaRecorder);

const MAX_DICTATION = 5 * 60_000;
const fmtClock = (ms) => { const s = Math.floor(ms / 1000); return Math.floor(s / 60) + ':' + String(s % 60).padStart(2, '0'); };

// useDictation records the microphone and turns the recording into text on
// the speech-to-text model Settings → Models assigns. phase is idle,
// starting, recording, or transcribing; onText takes the words heard.
export function useDictation(onText, key, scope = {}) {
  const [phase, setPhase] = useState('idle');
  const [since, setSince] = useState(0);
  const [, tick] = useState(0);
  const rec = useRef(null);
  const abort = useRef(null);
  const cb = useRef(onText);
  cb.current = onText;
  useEffect(() => {
    if (phase !== 'recording') return;
    const t = setInterval(() => tick((n) => n + 1), 500);
    return () => clearInterval(t);
  }, [phase]);
  // Leaving the room drops a recording in progress, and its transcript.
  useEffect(() => () => { rec.current?.discard(); abort.current?.abort(); }, [key]);

  const start = async () => {
    if (phase !== 'idle') return;
    setPhase('starting');
    try {
      const doc = await api.settings();
      const role = doc.models?.transcription;
      // The server resolves cloud first, then the installed offline
      // Whisper model; the preflight asks in the same order, so a ready
      // offline install is not refused for lacking a cloud assignment.
      if (!role?.provider || !role?.model) {
        const offline = await api.offlineStatus();
        if (offline?.stt?.ready !== true) {
          toast('Voice input needs a speech-to-text model.', 'info', 8000, { label: 'Choose one', run: () => navigate('#/settings/models/audio') });
          setPhase('idle');
          return;
        }
      }
    } catch (err) {
      toast('Could not check voice input: ' + errorText(err), 'error');
      setPhase('idle');
      return;
    }
    let stream;
    try { stream = await navigator.mediaDevices.getUserMedia({ audio: true }); }
    catch (err) {
      toast(err?.name === 'NotAllowedError' ? 'Microphone access was refused. Allow it in the browser to dictate.' : 'Could not open the microphone: ' + (err?.message || err), 'error');
      setPhase('idle');
      return;
    }
    const chunks = [];
    const mr = new MediaRecorder(stream);
    let keep = true;
    const limit = setTimeout(() => mr.state === 'recording' && mr.stop(), MAX_DICTATION);
    mr.ondataavailable = (e) => { if (e.data.size) chunks.push(e.data); };
    mr.onstop = async () => {
      clearTimeout(limit);
      stream.getTracks().forEach((t) => t.stop());
      rec.current = null;
      const audio = new Blob(chunks, { type: mr.mimeType || chunks[0]?.type || 'audio/webm' });
      if (!keep || !audio.size) { setPhase('idle'); return; }
      setPhase('transcribing');
      const ctl = new AbortController();
      abort.current = ctl;
      try {
        const { text } = await api.transcribe(audio, ctl.signal, scope);
        if (text?.trim()) cb.current(text.trim());
        else toast('No speech was heard.', 'info');
      } catch (err) {
        if (!ctl.signal.aborted) toast('Could not transcribe: ' + errorText(err), 'error');
      }
      abort.current = null;
      setPhase('idle');
    };
    rec.current = { stop: () => mr.state === 'recording' && mr.stop(), discard: () => { keep = false; if (mr.state === 'recording') mr.stop(); } };
    mr.start();
    setSince(Date.now());
    setPhase('recording');
  };
  return { phase, elapsed: phase === 'recording' ? Date.now() - since : 0, start, stop: () => rec.current?.stop(), discard: () => rec.current?.discard() };
}

export function Composer({ room }) {
  const s = useStore();
  const r = room;
  // A fresh room has no thread yet: the home screen already offers the mode,
  // the persona and the heading, so this composer asks the one question and
  // carries the one-line field a sent thread's composer has — the same height
  // before and after the route change.
  const fresh = !r.id;
  const studio = studioKind(r);
  const evidence = studio ? studioEvidence(r) : null;
  // A studio room's files are references, not chips: they render in the
  // StudioReferences strip, and the chip row keeps only marks. Unknown
  // evidence keeps the generic attachment path available;
  // only positive refusal of every possible reference kind hides it.
  const studioFiles = studio ? r.files.filter((f) => !f.pickId) : [];
  const chipFiles = studio ? r.files.filter((f) => f.pickId) : r.files;
  const canAttach = !studio || studioReferenceAvailable(studio, evidence || {});
  const intakeState = () => studioIntakeState(r);
  const positiveHint = studio ? studioHint(r, studio) : '';
  const hint = studio && canAttach && !studioFiles.length ? positiveHint : '';
  const ta = useRef();
  const measure = useRef();
  const marks = useRef();
  const [, bump] = useState(0);
  const live = r.live && !r.live.terminal;
  const steering = canSteer(r.live);
  const steerTurnId = steering ? r.live.turnId : '';
  const [menu, setMenu] = usePopoverOpen(steering);
  const [attachMenu, setAttachMenu] = usePopoverOpen(steering);
  // Binding health (BL-35): the chip carries the marker, and this line says
  // what the next message will do. Nothing is claimed before the catalog
  // answers; a failed read is silence, not "the model is gone".
  const info = r.info || {};
  const bindingBroken = isBindingBroken(info);
  const bindingChecked = catalogChecked(s, info.runtime || selection(r).runtime);
  const needsLinks = bindingBroken && bindingChecked && !info.bindingFallback && !isAgentGone(info) && !!r.id;
  useEffect(() => {
    if (!needsLinks || r.links) return;
    const mine = { status: 'loading' };
    r.links = mine;
    api.links(r.id).then((d) => {
      const rows = Array.isArray(d?.data) ? d.data : [];
      mine.status = rows.length ? 'some' : 'none';
      bump((n) => n + 1);
    }).catch(() => {
      // An unanswered link read is not "no link": the sentence stays unsaid.
      mine.status = 'unknown';
      bump((n) => n + 1);
    });
  }, [needsLinks, r.id]);
  // The agent-gone card (B-144) already says the room's agent is gone, in the
  // same words this line opens with; while it stands, the line would repeat it
  // over the field. Dismissing the card brings the line back — the room still
  // cannot send until an agent is chosen.
  const bindingLine = r.failed?.code === 'agent_unavailable' ? '' : bindingSentence({
    info, catalogs: s, checked: bindingChecked,
    links: r.links?.status === 'some' ? 'some' : r.links?.status === 'none' ? 'none' : 'unknown',
  });
  // A fresh studio room seeded off an unresolvable Settings → Models role
  // says so in the same slot, before generate — never for a real room's
  // broken binding, which bindingLine already covers.
  // The no-model seed state is the home Studio entry's own linked notice;
  // the composer does not repeat that one sentence without the link.
  const seedLine = studioSeedMissing(r) ? '' : studioSeedNotice(r);
  // What the composer answers to: a turn, or a command it started.
  const busy = roomBusy(r);
  const hasText = !!r.draft.trim();
  const fileInput = useRef();
  // What a drag over the box would do: '' for none, 'files', or the kind it carries.
  const [drop, setDrop] = useState('');
  const uploading = r.files.some((f) => f.status === 'uploading');
  const readyFiles = r.files.filter((f) => f.status === 'ready');
  // A native command runs on the server, but the box stays usable: a message
  // typed now waits in the queue (lib/chat.js roomBusy), so the send control
  // follows the text, not the command.
  const typed = parseCommand(r.draft);
  // A quote rides above the draft, so a draft carrying one is a message, not
  // a command line; only the draft's own first line can be a command.
  const native = !r.quotes.length && typed && isNativeCommand(r, typed.name) ? typed.name : '';
  // A fresh studio room with no model behind it cannot start generation at
  // all: the send control stays off rather than promising a paid call that
  // must fail — the entry's linked notice is the way out. Native commands
  // answer to their own path, not the model's.
  const selNow = selection(r);
  const studioMissing = fresh && studio && !(selNow.providerId && selNow.modelId);
  // Local models only (ADR-0021): an existing room reads the server's
  // refused text off its info; a fresh thread has no room to ask, so the
  // same static verdict — the picker's `away` on the chosen runtime —
  // composes it. Either way the refusal disables Send and offers the way
  // out: the model picker, or Providers when no local model exists.
  const localRefused = (() => {
    const refused = r.info?.localModels?.refused;
    if (refused) return refused;
    if (r.id) return '';
    const pid = s.newProjectId || '';
    const project = pid && (s.projects?.items || []).find((p) => p.id === pid);
    if (!project?.localModelsOnly) return '';
    if (selNow.runtime === 'agent') return localModelsRefusedText('agent', '', '');
    if (selNow.fusionId) {
      const f = (s.fusions.items || []).find((x) => x.id === selNow.fusionId);
      if (f?.away) return 'This project uses local models only, and this fusion is not available in it. Pick a local model, or turn the switch off in the project settings.';
    }
    if (selNow.providerId && selNow.modelId) {
      const m = (s.providers.items.find((g) => g.id === selNow.providerId)?.models || []).find((x) => x.id === selNow.modelId);
      if (m?.away) return localModelsRefusedText(m.away, selNow.providerId, selNow.modelId);
    }
    return '';
  })();
  // A room (or draft) whose SSH machine was deleted keeps its binding but
  // cannot run: sending would fail ssh_target_missing and the refused turn
  // would sit in the durable queue replaying the dead binding — so the
  // line blocks Send the way localRefused does, once the list has answered
  // and the target is really gone.
  const machineRemoved = selNow.environment === 'ssh' && !!selNow.environmentTargetId
    && s.sshTargets?.status === 'ready'
    && !(s.sshTargets.items || []).some((t) => t.id === selNow.environmentTargetId);
  const canSend = (hasText || readyFiles.length > 0 || r.quotes.length > 0) && !uploading && !(studioMissing && !native) && !localRefused && !machineRemoved;
  // "@" and "/" open the reference picker at the caret; Tab picks, Escape
  // closes it until the caret leaves that word.
  const cmds = useCommands(r);
  const [caret, setCaret] = useState(null);
  const [dismissed, setDismissed] = useState('');
  const edit = useRef(null);
  const editLocked = useRef(false);
  const trigger = caret == null ? null : referenceTrigger(r.draft, caret);
  const triggerKey = trigger ? trigger.start + ':' + trigger.prefix : '';
  const open = trigger && dismissed !== triggerKey ? trigger : null;
  const choices = useReferenceChoices(r, open, cmds);
  const matches = choices.items;
  const [active, setActive] = useState(0);
  useEffect(() => setActive(firstEnabled(matches)), [matches.length, triggerKey, choices.tab]);
  useEffect(() => { if (dismissed && dismissed !== triggerKey) setDismissed(''); }, [triggerKey]);
  const refs = liveReferences(r.draft, r.refs);
  // A "Reference in message" action or the wrapper's R key queued candidates
  // for this room before its composer was on screen; each lands where a drop
  // would put it — once — and the queue entry is spent.
  const pending = s.pendingReferences?.[r.key];
  useEffect(() => {
    if (!pending?.length) return;
    delete s.pendingReferences[r.key];
    let text = r.draft, acc = liveReferences(text, r.refs);
    const sel = document.activeElement === ta.current ? ta.current.selectionStart : null;
    let at = Number.isFinite(sel) ? Math.min(sel, text.length) : text.length;
    for (const c of pending) {
      if (c.kind === 'conversation' && !c.name) continue;
      const next = insertReference(text, at, c, acc);
      at = next.text.length;
      text = next.text;
      acc = next.refs;
    }
    r.draft = text;
    r.refs = acc;
    r.caret = text.length;
    const trig = referenceTrigger(text, text.length);
    setDismissed(trig ? trig.start + ':' + trig.prefix : '');
    bump((n) => n + 1);
    emit();
  }, [pending, r.key]);
  const trackCaret = (e) => setCaret(e.target.selectionStart === e.target.selectionEnd ? e.target.selectionStart : null);
  // The drawn layer behind the draft: null for an ordinary draft, so the
  // field looks exactly as it does without blocks. Memoized on the draft —
  // draftBlocks re-lexes, and the lex is the same one the sent message uses.
  const blocks = useMemo(() => draftBlocks(r.draft), [r.draft]);
  // One path for every way the draft changes under the field: the input
  // event, and applyEdit's own report after a block-edge edit. Repeating it
  // is safe — an unchanged draft leaves the references alone.
  const noteInput = (value) => {
    const before = edit.current || {};
    edit.current = null;
    // applyEdit's execCommand fires a nested input event and then reports
    // the same text itself: the second report finds the draft already at
    // value, and reconciling again would write the render's stale refs
    // over the ones the first report just moved.
    if (value !== r.draft) {
      const moved = editReferences(r.draft, value, refs, r.lostRefs, before.start, before.end, before.type);
      r.refs = moved.refs;
      r.lostRefs = moved.lost;
      r.draft = value;
      keepView(r);
    }
    const el = ta.current;
    if (el) setCaret(el.selectionStart === el.selectionEnd ? el.selectionStart : null);
    bump((n) => n + 1);
  };
  // The layer wraps exactly like the field, so its scroll and width track
  // the textarea's: same scrollTop, same clientWidth (a scrollbar in the
  // field must not move where lines wrap).
  const syncMarks = () => {
    const m = marks.current, el = ta.current;
    if (!m || !el) return;
    m.scrollTop = el.scrollTop;
    const w = (el.clientWidth || 0) + 'px';
    if (m.style.width !== w) m.style.width = w;
  };
  useEffect(() => {
    const el = ta.current;
    if (!el || typeof ResizeObserver === 'undefined') return undefined;
    const ro = new ResizeObserver(syncMarks);
    ro.observe(el);
    return () => ro.disconnect();
  }, [r.key]);
  const pick = (c) => {
    const t = open;
    if (!t) return;
    // A row the server switched off says why and stays a row: it is never
    // picked, and never falls back to ordinary text.
    if (c.enabled === false) { toast(c.reason || `/${c.name} is not available in this thread.`, 'info'); return; }
    const label = referenceLabel(c, t.prefix);
    const old = r.draft;
    const space = old.slice(t.end).startsWith(' ') ? '' : ' ';
    const next = old.slice(0, t.start) + label + space + old.slice(t.end);
    const kept = reconcileReferences(old, next, refs, t.start, t.end);
    // A native command is plain text, not a selection: the server decides at
    // submit time from the draft's first line, so it carries no reference.
    // An agent command is a reference the turn sends, as before.
    const ref = { kind: c.kind, id: c.id, label, start: t.start, end: t.start + label.length, ...referenceURL(c) };
    r.refs = c.kind === 'command' && c.native
      ? kept
      : [...kept, ref].sort((a, b) => a.start - b.start);
    r.draft = next;
    keepView(r);
    const at = t.start + label.length + space.length;
    setDismissed(t.start + ':' + t.prefix);
    bump((n) => n + 1);
    requestAnimationFrame(() => { ta.current?.focus(); ta.current?.setSelectionRange(at, at); setCaret(at); });
  };
  // The chip's close button takes its label out of the text with it, through
  // applyEdit so it is one undo step: Ctrl+Z brings back the text and the chip.
  const unselect = (ref) => {
    const cut = withoutReference(r.draft, ref);
    edit.current = { start: cut.from, end: cut.to, type: 'deleteContentBackward' };
    editLocked.current = true;
    try { applyEdit(ta.current, { text: cut.text, start: cut.from, end: cut.from }, noteInput); } finally { editLocked.current = false; }
  };

  // Grow with the draft up to a cap; the textarea scrolls past it (lib/autogrow.js).
  useAutoGrow(ta, measure, r.draft, r.key);
  // After the grow: the layer's scroll and width track the field's new box.
  useLayoutEffect(syncMarks, [r.draft, r.key, blocks]);
  useEffect(() => { if (window.matchMedia('(pointer:fine)').matches) ta.current?.focus(); }, [r.key]);
  // A draft changed from outside — a quote from the transcript — asks for
  // the caret at r.caret; r.dictate asks for voice input after it.
  useLayoutEffect(() => {
    if (r.caret == null) return;
    const at = Math.min(r.caret, r.draft.length);
    r.caret = null;
    const el = ta.current;
    if (!el) return;
    el.focus();
    el.setSelectionRange(at, at);
    el.scrollTop = el.scrollHeight;
  }, [r.caret, r.key]);
  const voice = useDictation((text) => {
    const d = r.draft;
    r.draft = !d || /\s$/.test(d) ? d + text : d + ' ' + text;
    r.caret = r.draft.length;
    bump((n) => n + 1);
    emit();
  }, r.key, { conversationId: r.id || '', projectId: !r.id ? (s.newProjectId || '') : '' });
  // The dictation takeover: while the microphone is open or the transcript
  // is on its way, the row keeps only the pill, Stop and Send — the settings
  // chip, the meter and attach step aside until it lands.
  const dictating = voice.phase === 'recording' || voice.phase === 'transcribing';
  useEffect(() => {
    if (!r.dictate) return;
    r.dictate = false;
    if (canDictate()) voice.start();
  }, [r.dictate, r.key]);

  // The draft delivers as steer (into the running turn), queue, or send —
  // one payload, its quotes written ahead of its text; the caller picks
  // the timing. Only a successful submit clears it.
  const deliver = (turnId = '', queue = false) => {
    const out = quotedDraft(r.quotes, r.draft, refs);
    if (submit(r, out.text, out.refs, r.files, turnId, queue)) {
      r.draft = '';
      r.refs = [];
      r.lostRefs = [];
      r.files = [];
      r.quotes = [];
      bump((n) => n + 1);
      emit();
    }
  };
  // A selection dragged from the sidebar or the Files pane lands where a pick
  // would: at the caret, with the label the "@" or "/" menu writes. at is
  // where a run of drops starts — each later one lands after the one before,
  // and the caret answered is the place the next one asks for.
  const dropReference = (c, at) => {
    // A thread with no label has no name to mention, so the drop writes nothing.
    if (c.kind === 'conversation' && !c.name) return at;
    const old = r.draft;
    const from = at ?? Math.min(document.activeElement === ta.current ? ta.current.selectionStart : old.length, old.length);
    const next = insertReference(old, from, c, liveReferences(old, r.refs));
    const caret = from + next.text.length - old.length;
    r.draft = next.text;
    r.refs = next.refs;
    keepView(r);
    // The new label is not a word being typed, so the reference menu stays shut.
    const trig = referenceTrigger(next.text, caret);
    setDismissed(trig ? trig.start + ':' + trig.prefix : '');
    bump((n) => n + 1);
    requestAnimationFrame(() => { ta.current?.focus(); ta.current?.setSelectionRange(caret, caret); setCaret(caret); });
    return caret;
  };
  const onDragOver = (e) => {
    const kind = dragKind(e.dataTransfer);
    const files = [...(e.dataTransfer?.types || [])].includes('Files');
    if (!DRAG_KINDS.includes(kind) && !files) return;
    e.preventDefault();
    const next = DRAG_KINDS.includes(kind) ? kind : 'files';
    if (next !== drop) setDrop(next);
  };
  const onDrop = (e) => {
    setDrop('');
    const c = readDrag(e.dataTransfer);
    if (c) {
      e.preventDefault();
      // A multi-row drag is the dragged row plus the rest of its selection;
      // past the cap the drop names the folder instead.
      const items = [c, ...(c.also || [])];
      if (items.length > DRAG_MAX) { toast(DRAG_MAX_TEXT, 'info'); return; }
      // intakeFor routes each item: a studio room attaches the file kinds its
      // medium takes, refuses the rest, and still takes mentions. A refusal
      // is said once per distinct message.
      const refused = new Set();
      let at;
      for (const item of items) {
        const verdict = intakeFor(r, { kind: item.kind, name: item.name, path: item.id }, intakeState());
        if (verdict.action === 'attach') attachWorkspaceFile(r, { name: item.name, path: item.id, size: 0 }, placeParams(r));
        else if (verdict.action === 'reference') at = dropReference(item, at);
        else refused.add(verdict.message);
      }
      for (const message of refused) toast(message, 'info');
      return;
    }
    const { files, skippedDir } = collectDropped(e.dataTransfer);
    if (!files.length && !skippedDir) return;
    e.preventDefault();
    if (skippedDir) toast(DROPPED_FOLDER_TEXT, 'info');
    if (!files.length) return;
    // One intake verdict per file, recomputed as chips land: a video
    // studio's two-image cap counts the files this same drop attached.
    intakeFileBatch(r, files.map((x) => x.file), intakeState, (file) => attachFiles(r, [file]));
  };
  const onPaste = (e) => {
    const files = [...(e.clipboardData?.files || [])];
    if (!files.length) return;
    e.preventDefault();
    // Paste answers to the same intake as a drop before bytes upload; the
    // upload's sniffed type still gets the final client-side check.
    intakeFileBatch(r, files, intakeState, (file) => attachFiles(r, [file]));
  };
  // The primary action — Ctrl/⌘+Enter or the button — steers when this turn
  // declared it, attachments included, and takes the room's own routing
  // otherwise.
  const primary = () => deliver(steerTurnId);

  const onKey = (e) => {
    // An IME's own keys — composition Enter included, and Safari's 229
    // fallback — are never the composer's shortcuts.
    if (e.isComposing || e.keyCode === 229) return;
    if (open && e.key === 'Escape') {
      e.preventDefault();
      setDismissed(triggerKey);
      return;
    }
    const option = open && matches.length ? matches[Math.min(active, matches.length - 1)] : null;
    // On the "/" tabs Left and Right move between tabs — including onto an
    // empty one, whose body says there is nothing — while Up and Down walk
    // the active tab's rows.
    if (open && choices.tabs && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) {
      e.preventDefault();
      choices.setTab(stepSlashTab(choices.tabs, choices.tab, e.key === 'ArrowRight' ? 1 : -1));
      return;
    }
    // With the menu open, the arrows walk the rows (skipping the ones that
    // cannot run) and Tab takes the selected one. Enter is never a pick —
    // it stays the textarea's newline.
    if (matches.length) {
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault();
        setActive((a) => stepRow(matches, a, e.key === 'ArrowDown' ? 1 : -1));
        return;
      }
      if (e.key === 'Tab' && !e.shiftKey) {
        e.preventDefault();
        pick(option);
        return;
      }
    }
    if (e.key === 'Escape' && voice.phase === 'recording') {
      e.preventDefault();
      voice.discard();
      return;
    }
    if (e.key !== 'Enter') return;
    // Only a lone chord is a shortcut: bare Enter and Shift+Enter stay the
    // textarea's newline, and a mixed chord — Alt+Ctrl, Alt+Shift, … — is
    // not one either.
    const mod = (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey;
    if (!mod) return;
    e.preventDefault();
    // Ctrl/⌘+Enter is the primary path — steer a declared turn, run a native
    // command, or send — and it retires an open picker without picking from
    // it. Queueing is the Web UI's menu action only.
    if (open) setDismissed(triggerKey);
    primary();
  };

  // Words follow the path the chord takes: steer when declared, ordinary
  // queue when the turn is busy and not steerable. Queue copy never covers a
  // steerable turn; the menu's Add to queue is the only explicit queue.
  const studioPlaceholder = studio === 'image' ? 'Describe the image…' : studio === 'video' ? 'Describe the video…' : studio === 'speech' ? 'Text to read aloud…' : studio === 'music' ? 'Describe the music…' : '';
  // The send control names where Ctrl/⌘+Enter puts the draft: steer into a
  // turn that declared it, queue behind a busy room or one already holding
  // inputs, send only into an idle room with an empty queue.
  const queues = busy || hasOpenInputs(r);
  const placeholder = steering ? 'Steer this turn…' : queues ? 'Queue a follow-up…' : studioPlaceholder || (fresh ? 'What should we work on?' : 'Reply…');
  const primaryLabel = native ? `Run /${native}` : steering ? 'Steer' : queues ? 'Add to queue' : 'Send';
  const primaryTitle = primaryLabel + ` (${MOD}+Enter)`;
  // The stack above the textarea scrolls inside its own cap, so a room with
  // many quotes, files, refs or tray notes cannot push the field off screen.
  // It wraps only what it holds — no empty scroll box — and never the
  // textarea or its measure mirror, which must stay in the measured flow.
  const stack = r.quotes.length > 0 || studioFiles.length > 0 || chipFiles.length > 0
    || refs.length > 0 || !!r.command || !!hint;
  // placeLine names where the first send lands, read from the same fields
  // submit uses: the project the home composer was opened for — its name
  // once the catalog knows it, the id until then — else the draft's
  // workspace. Only a thread not started yet shows it. A project thread
  // only ever runs on this computer, so it names the project alone — the
  // machine branch below never applies to it.
  const projectId = s.newProjectId || '';
  const projectName = projectId && ((s.projects?.items || []).find((p) => p.id === projectId)?.name || projectId);
  const workspace = selNow.workspace || '';
  // A draft on a machine names the machine before the folder — "Build box
  // · /srv/app" — the same order the room header's chip uses. Local drafts
  // keep the project-or-folder line.
  const machine = selNow.environment === 'ssh'
    ? (s.sshTargets?.items || []).find((t) => t.id === selNow.environmentTargetId) : null;
  const placeText = projectId
    ? 'Project: ' + projectName
    : selNow.environment === 'ssh'
      ? (machine?.name || 'SSH machine') + ' · ' + (workspace || machine?.workspace || '~')
      : 'No project' + (workspace ? ' · ' + workspace : '');
  const attachLabel = !studio ? 'Attach files'
    : positiveHint && studio === 'image' ? 'Add reference images'
      : positiveHint && studio === 'video' ? 'Add a first frame, a last frame, or audio'
        : positiveHint && studio === 'music' ? 'Add a reference image'
          : 'Attach files';

  // The box, the field, and the actions row are keyed: the drop overlay, the
  // chips, and the lines above come and go beside them, and an unkeyed
  // sibling can take over their nodes — a rebuilt textarea loses its caret,
  // its undo history, and its height.
  return html`<div class="w-full pb-[max(12px,env(safe-area-inset-bottom))]">
    ${localRefused && html`<div class="mb-1.5 px-1 flex items-start gap-2 text-sm text-muted">
      <span class="flex-1 min-w-0 break-words">${localRefused}</span>
      <button type="button" class="shrink-0 text-accent hover:underline"
        onClick=${() => hasLocalTextModel(s)
          ? (r.pickAgents = true, emit())
          : navigate('#/settings/providers')}>
        ${hasLocalTextModel(s) ? 'Choose a model' : 'Add a provider'}</button>
    </div>`}
    ${machineRemoved && html`<div class="mb-1.5 px-1 flex items-start gap-2 text-sm text-muted">
      <span class="flex-1 min-w-0 break-words">The machine this thread works on was removed.</span>
      <button type="button" class="shrink-0 text-accent hover:underline"
        onClick=${() => { r.pickWorkspace = true; emit(); }}>Pick another</button>
    </div>`}
    ${(bindingLine || seedLine) && html`<p data-binding-line class="mb-1.5 px-1 text-sm text-muted break-words">${bindingLine || seedLine}</p>`}
    <${QuestionDock} room=${r} />
    <${Tray} room=${r} />
    ${open && html`<${ReferenceMenu} prefix=${open.prefix} items=${matches} message=${choices.message} loading=${choices.loading} active=${active} onPick=${pick}
      tabs=${choices.tabs} tab=${choices.tab} onTab=${choices.setTab} />`}
    ${fresh && html`<p data-place-line class="mb-1.5 px-1 flex items-start gap-1.5 text-xs text-muted min-w-0">
      <${Icon} name="folder" size=${13} class="shrink-0 mt-0.5" />
      <span class="min-w-0 break-words">${placeText}</span>
    </p>`}
    <div key="box" onDragOver=${onDragOver}
      onDragLeave=${(e) => { if (!e.currentTarget.contains(e.relatedTarget)) setDrop(''); }}
      onDrop=${onDrop}
      class=${cx('relative rounded-2xl border border-line bg-raised shadow-sm focus-within:border-[color-mix(in_srgb,var(--accent)_45%,var(--line))] transition-colors', (r.steers.length || (r.inputItems?.length || 0)) && 'rounded-t-xl', drop && 'border-accent')}>
      ${drop && html`<div class="absolute inset-0 z-10 rounded-[inherit] bg-[color-mix(in_srgb,var(--accent)_10%,transparent)] border-2 border-dashed border-accent flex items-center justify-center text-base text-accent pointer-events-none">${dropLine(r, drop)}</div>`}
      ${stack && html`<div class="max-h-[20vh] overflow-y-auto sm:max-h-[30vh]">
      ${r.quotes.length > 0 && html`<div class="flex flex-col gap-1.5 px-3 pt-2.5">
        ${r.quotes.map((q) => html`<${QuoteChip} key=${q.key} room=${r} q=${q} />`)}
      </div>`}
      ${studio && studioFiles.length > 0 && html`<${StudioReferences} room=${r} files=${studioFiles} kind=${studio} />`}
      ${chipFiles.length > 0 && html`<div class="flex flex-wrap gap-1.5 px-3 pt-2.5">
        ${chipFiles.map((f) => {
          const thumb = f.pickId
            ? html`<span class="size-7 inline-flex items-center justify-center"><${Marker} n=${f.marker} /></span>`
            : f.mediaType?.startsWith('image/') && f.preview
              ? html`<img src=${f.preview} alt="" class="size-7 rounded object-cover" />`
              : html`<span class="size-7 inline-flex items-center justify-center text-muted"><${Icon} name="file" size=${14} /></span>`;
          const label = html`<span class="min-w-0 flex flex-col leading-tight">
            <span class="truncate">${f.pickId ? f.label : f.name}</span>
            <span class=${cx('truncate', f.status === 'error' ? 'text-bad' : 'text-faint')}>${f.pickId ? (f.comment || (f.screenshot ? 'With screenshot' : 'No screenshot')) : f.status === 'uploading' ? 'Uploading…' : f.status === 'error' ? f.error : fmtSize(f.size)}</span>
          </span>`;
          return html`<span key=${f.key} title=${f.error || (f.pickId ? [f.label, f.comment].filter(Boolean).join(' — ') : f.name)}
            class=${cx('inline-flex items-center gap-1.5 h-9 max-w-60 pl-1 pr-1 rounded-lg border bg-panel text-xs', f.status === 'error' ? 'border-bad/60' : 'border-line')}>
            ${f.pickId || !f.preview
              ? html`<span class="flex min-w-0 items-center gap-1.5">${thumb}${label}</span>`
              : html`<button type="button" title=${'Preview ' + f.name} onClick=${() => openPreview(f.preview, f.name)}
                  class="flex min-w-0 items-center gap-1.5 rounded text-left hover:text-fg">${thumb}${label}</button>`}
            ${f.status === 'uploading' && html`<${Spinner} size=${11} />`}
            <button type="button" aria-label=${'Remove ' + f.name} onClick=${() => removeFile(r, f.key)}
              class="size-6 shrink-0 inline-flex items-center justify-center rounded text-faint hover:text-fg hover:bg-hover"><${Icon} name="x" size=${12} /></button>
          </span>`;
        })}
      </div>`}
      ${refs.length > 0 && html`<div class="flex flex-wrap gap-1 px-3 pt-2">
        ${refs.map((x) => html`<span key=${x.start + x.label} title=${x.kind === 'browser_tab' ? x.url || undefined : x.id} class="inline-flex items-center gap-1 h-6 max-w-full pl-2 pr-1 rounded-md border border-line bg-panel text-xs">
          <span class="font-mono truncate">${x.label}</span>
          <button type="button" aria-label=${'Remove ' + x.label} title="Remove from the message" onClick=${() => unselect(x)}
            class="size-4 inline-flex items-center justify-center rounded text-faint hover:text-fg"><${Icon} name="x" size=${11} /></button>
        </span>`)}
      </div>`}
      ${r.command && (r.command.phase === 'failed'
        ? html`<${CommandFailure} room=${r} field=${ta} />`
        : html`<${CommandReceipt} command=${r.command} />`)}
      ${hint && html`<p class="px-3 pt-2.5 pb-1 text-xs text-faint pointer-coarse:hidden">${hint}</p>`}
      </div>`}
      <div key="field" class="relative">
        ${blocks && html`<div ref=${marks} class="composer-input composer-marks" aria-hidden="true">${draftLayer(blocks)}</div>`}
        <textarea ref=${ta} rows=${1} value=${r.draft} placeholder=${placeholder} aria-label="Message" enterkeyhint="enter"
        role="combobox" aria-autocomplete="list" aria-expanded=${!!(open && (matches.length || choices.message))}
        aria-controls="reference-menu" aria-activedescendant=${open && matches.length ? 'ref-opt-' + Math.min(active, matches.length - 1) : undefined}
        onBeforeInput=${(e) => {
          // applyEdit's own nested input must not overwrite the selection
          // the owner's keystroke recorded — reconcileReferences maps the
          // edit through it.
          if (editLocked.current) return;
          const start = e.target.selectionStart, end = e.target.selectionEnd;
          edit.current = { start, end, type: e.inputType || '' };
          if (e.isComposing || !e.cancelable) return;
          const next = draftEdit(r.draft, start, end, e.inputType || '', e.data ?? null);
          if (!next) return;
          e.preventDefault();
          editLocked.current = true;
          try { applyEdit(ta.current, next, noteInput); } finally { editLocked.current = false; }
        }}
        onInput=${(e) => noteInput(e.target.value)}
        onScroll=${syncMarks}
        onKeyDown=${onKey} onPaste=${onPaste}
        onKeyUp=${trackCaret} onClick=${trackCaret} onFocus=${trackCaret} onBlur=${() => setCaret(null)}
        class=${cx('composer-input', blocks && 'composer-marked')}></textarea>
        <textarea ref=${measure} rows=${1} aria-hidden="true" tabIndex=${-1} readOnly
          class="composer-input composer-measure"></textarea>
      </div>
      <div key="actions" class="flex items-center gap-1 px-2 pb-2 pt-1">
        <input ref=${fileInput} type="file" multiple class="hidden" accept=${studio === 'image' || studio === 'music' ? 'image/*' : studio === 'video' ? 'image/*,audio/*' : undefined}
          onChange=${(e) => {
            // accept= is only a picker hint; the same intake a drop answers
            // decides before any bytes upload.
            intakeFileBatch(r, [...e.target.files], intakeState, (file) => attachFiles(r, [file]));
            e.target.value = '';
          }} />
        ${canAttach && !dictating && html`
        <div class="relative">
          <button type="button" onClick=${steering ? () => setAttachMenu(!attachMenu) : () => fileInput.current?.click()}
            title=${attachLabel}
            aria-label=${attachLabel}
            aria-expanded=${steering ? attachMenu : undefined}
            class="size-10 sm:size-8 shrink-0 inline-flex items-center justify-center rounded-lg text-muted hover:text-fg hover:bg-hover"><${Icon} name="paperclip" size=${16} /></button>
          ${steering && html`<${Popover} open=${attachMenu} onClose=${() => setAttachMenu(false)} placement="top-start" label="Attach menu" class="py-1">
            <button type="button" onClick=${() => { setAttachMenu(false); fileInput.current?.click(); }}
              class="w-full h-10 px-3 text-left hover:bg-hover">Attach files</button>
            ${canDictate() && html`<button type="button" onClick=${() => { setAttachMenu(false); voice.start(); }} disabled=${voice.phase !== 'idle'}
              class="w-full h-10 px-3 text-left hover:bg-hover disabled:opacity-50">Dictate</button>`}
          </${Popover}>`}
        </div>`}
        ${!dictating && html`<${ThreadSettingsChip} room=${r} fresh=${fresh} studio=${studio} onClosed=${() => ta.current?.focus()} />`}
        <div class="flex-1"></div>
        ${!dictating && html`<${ContextBar} room=${r} />`}
        ${dictating
          ? voice.phase === 'recording'
            ? html`<span class="flex items-center gap-1 h-8 pl-2 pr-0.5 rounded-full bg-bad/12 text-bad">
                <span class="size-2 rounded-full bg-bad animate-pulse" aria-hidden="true"></span>
                <span class="text-xs tabular-nums w-8" aria-live="off">${fmtClock(voice.elapsed)}</span>
                <button type="button" onClick=${voice.discard} title="Discard the recording (Esc)" aria-label="Discard the recording"
                  class="size-7 inline-flex items-center justify-center rounded-full hover:bg-bad/15"><${Icon} name="x" size=${13} /></button>
                <button type="button" onClick=${voice.stop} title="Stop and transcribe" aria-label="Stop and transcribe"
                  class="size-7 inline-flex items-center justify-center rounded-full bg-bad text-white hover:brightness-110"><${Icon} name="check" size=${14} stroke=${2.5} /></button>
              </span>`
            : html`<span role="status" aria-label="Transcribing" class="flex items-center gap-1.5 h-8 px-3 rounded-full bg-hover text-muted">
                <${Spinner} size=${13} /><span class="text-xs">Transcribing</span>
              </span>`
          // Five targets at most below sm: while the turn can be steered the
          // row already carries attach, the chip, Stop, Send and the steer
          // chevron, so dictate steps aside — it returns when not steering.
          : canDictate() && html`<button type="button" onClick=${voice.start} disabled=${voice.phase !== 'idle'}
              title=${voice.phase === 'transcribing' ? 'Transcribing…' : 'Dictate'} aria-label=${voice.phase === 'transcribing' ? 'Transcribing' : 'Dictate'}
              class=${cx('size-10 sm:size-8 shrink-0 items-center justify-center rounded-lg text-muted hover:text-fg hover:bg-hover disabled:hover:bg-transparent',
                steering ? 'hidden sm:inline-flex' : 'inline-flex')}>
              ${voice.phase === 'idle' ? html`<${Icon} name="mic" size=${16} />` : html`<${Spinner} size=${14} />`}
            </button>`}
        ${live && html`<button type="button" onClick=${() => cancel(r)} disabled=${r.live.canceling} title="Stop this turn" aria-label="Stop this turn"
          class="size-10 sm:size-8 shrink-0 inline-flex items-center justify-center rounded-full border border-line text-fg hover:bg-hover disabled:opacity-50">
          ${r.live.canceling ? html`<${Spinner} size=${13} />` : html`<${Icon} name="stop" size=${12} stroke=${3} />`}
        </button>`}
        <div class="relative flex items-center">
          <button type="button" onClick=${primary} disabled=${!canSend} title=${primaryTitle} aria-label=${primaryLabel} aria-keyshortcuts="Control+Enter Meta+Enter"
            class=${cx('h-10 w-10 sm:h-8 sm:w-8 shrink-0 inline-flex items-center justify-center transition',
              steering ? 'rounded-l-full pl-1' : 'rounded-full',
              canSend ? 'bg-fg text-bg hover:opacity-90' : 'bg-panel text-faint border border-line')}>
            ${r.command ? html`<${Spinner} size=${14} />` : html`<${Icon} name=${queues && !steering ? 'queue' : 'arrowUp'} size=${16} stroke=${2.25} />`}
          </button>
          ${steering && html`<button type="button" onClick=${() => setMenu(!menu)} aria-label="More send options" aria-expanded=${menu}
            class=${cx('h-10 w-7 sm:h-8 sm:w-6 shrink-0 inline-flex items-center justify-center rounded-r-full -ml-px',
              canSend ? 'bg-fg text-bg border-l border-bg/20 hover:opacity-90' : 'bg-panel text-faint border border-line')}>
            <${Icon} name="chevronDown" size=${13} stroke=${2.25} />
          </button>`}
          <${Popover} open=${menu} onClose=${() => setMenu(false)} placement="top-end" label="Send options" class="sm:w-60 py-1">
            <button type="button" onClick=${() => { setMenu(false); deliver(steerTurnId); }} disabled=${!canSend}
              class="w-full flex items-center justify-between gap-3 px-3 h-9 hover:bg-hover disabled:opacity-50">
              <span>Steer this turn</span><span class="flex gap-1"><${Kbd}>${MOD}</${Kbd}><${Kbd}>↵</${Kbd}></span>
            </button>
            <button type="button" onClick=${() => { setMenu(false); deliver('', true); }} disabled=${!canSend}
              class="w-full flex items-center justify-between gap-3 px-3 h-9 hover:bg-hover disabled:opacity-50">
              <span>Add to queue</span>
            </button>
          </${Popover}>
        </div>
      </div>
    </div>
  </div>`;
}
