// Chat controller: owns the socket, the per-room state, and every command.
// Components read `state` and call these functions; nothing else talks to
// the socket.
import { state, emit, toast, dismissToast, askConfirm, setPref, same } from './store.js';
import { api, errorText, ApiError, placeFileURL, uploadPreviewURL } from './api.js';
import { TurnSocket, newRequestId } from './socket.js';
import { newTurn, applyFrame, snapshotSegments, isPrompt, STEER_INPUT, COMPACTING, provenance, userLayout } from './turn.js';
import { roomSubjects, shortHandle } from './tool-view/room.js';
import { createRecovery, liveMark, needsLiveConfirmation, recordTurn, sameMark } from './recovery.js';
import { mergeHead } from './paged.js';
import { forgetQueued, resetQueued, setQueued, queuedFor, queuedNote } from './queued.js';
import { referencesForSend, referencesToDraft, liveReferences } from './references.js';
import { parseCommand, isNativeCommand, catalogRow, loadCommands } from './commands.js';
import { loadView, startViews } from './views.js';
import { onResourceChange, resourceChanged, revalidateResources } from './freshness.js';
import { onWindowWake } from './desktopshell.js';
import { needsSetup } from './setup.js';
import { TAB_IDS } from './telemetry.js';
import { TAB_IDS as LB_TAB_IDS, DEFAULT_TAB as LB_DEFAULT_TAB } from './leaderboard.js';
import { classifyStudioReferences, intakeFor, mediaKindOf, studioKind, studioMediumRefusal, studioReferenceNoticeLines } from './studio-intake.js';
import { classifyStudioParams, clearStudioCaps, peekStudioCaps, studioModelServes, studioParamNoticeText } from './studio-capabilities.js';
import { placeParams } from './place.js';
import { recordRecentBinding } from './model-prefs.js';
import { offlineInstallFrame } from './offline.js';
import { computerInstallFrame } from './computer.js';
import { llamaFrame } from './llama.js';
import { dockerFrame, loadDockerContainers, loadDockerHosts, loadDockerTemplates, offComputer } from './docker.js';
import { rememberOptionCatalog, fusionHasAgent, SIDES, sideRole, parentField, parentOf, sidePicked } from './fusions.js';
import { boundTo, comboGone, comboName, comboOf, COMBO_PROVIDER } from './combos.js';
import { modelRowId } from './models.js';
import { createPagedCollection } from './paged.js';

// studioKind lives in studio-intake.js with the intake rules that read it;
// it is re-exported here because the room's studio medium is a chat
// concern well beyond intake.
export { studioKind };

const HISTORY_PAGE = 60;
const FRESH = 'new';
// ROOM_TTL is how long a successful room read counts as fresh — inside
// the window repeat triggers share or skip instead of firing another
// request. Broadcast staleness (an update the room did not watch) always
// beats the TTL.
const ROOM_TTL = 5_000;

// requestId -> { key, kind, text, messageId? } for commands awaiting a reply.
const requests = new Map();

// queuedRooms holds the rooms whose queue a frame said was not empty and whose
// drain has not been handled yet. A drain is what says the job that waited has
// finished, so the room is read once then — and read once again when an
// activity frame or a reconnect is the only news that comes, because a job can
// die with its worker and a server can stop before sending `waiting: 0`.
const queuedRooms = new Set();

// queuedInputs holds the durable input ids this tab queued and has not yet
// seen finish — client-minted for a POST /inputs, server-returned for a
// turn.queued acceptance. The drained turn's terminal activity names the
// same id with the dispatched binding, which is how a send queued here
// records its recent after the owner left the room. In memory only: a
// reload starts empty, and an untracked input — another tab's, a channel's,
// an agent's — never matches.
const QUEUED_INPUTS_CAP = 256;
const queuedInputs = new Set();

const trackQueuedInput = (inputId) => {
  if (!inputId) return;
  queuedInputs.delete(inputId);
  queuedInputs.add(inputId);
  if (queuedInputs.size > QUEUED_INPUTS_CAP) queuedInputs.delete(queuedInputs.values().next().value);
};
const untrackQueuedInput = (inputId) => { queuedInputs.delete(inputId); };

// recentTurns bounds the turns that already paid their recent: the
// terminal frame and the room-activity mirror can both carry the
// dispatched binding, and only the first observation records it — a
// replayed or reordered pair must not move an older completed turn ahead
// of a newer one.
const RECENT_TURNS_CAP = 128;
const recentTurns = new Set();

// claimRecentTurn answers whether this turn's recent is still unclaimed
// and takes the claim when it is. An empty turn id always claims — the
// record path predates ids and a missing one must not lose the recent.
const claimRecentTurn = (turnId) => {
  if (recentTurns.has(turnId)) return false;
  if (turnId) {
    recentTurns.add(turnId);
    if (recentTurns.size > RECENT_TURNS_CAP) recentTurns.delete(recentTurns.values().next().value);
  }
  return true;
};

// readQueuedRoom reads the room's history because its queue moved. It reads
// only a room this tab holds and only the room on screen: another room loads
// when it is opened, and this is a read, never a poll.
function readQueuedRoom(id, { force = false } = {}) {
  const r = state.rooms[id];
  if (!r || r.live || state.route.view !== 'chat' || state.route.id !== r.id) return;
  // force is for the drain itself: the read an activity frame just made can
  // predate the message that ended the job, so the TTL must not answer for it.
  loadHistory(r, { force }).catch(() => { /* the next read shows it */ });
}
let socket;

// ---------- rooms ----------

function blankRoom(key, id) {
  return {
    key, id,
    info: null, infoStatus: id ? 'loading' : 'ready', infoError: null,
    // infoPending marks a first-send admission whose room record has not
    // landed yet: a 404 on its info read means "not persisted", not
    // "missing". It clears when the record arrives or the turn ends.
    infoPending: false,
    sidekick: null, critic: null, lead: null,
    messages: [], hist: { status: id ? 'loading' : 'ready', error: null, start: 0, total: 0, more: false },
    // scrollAnchor is where the reader left the transcript — { bottom:
    // true } or { key, offset } naming the topmost visible history row —
    // so a room re-entry restores the position instead of jumping to the
    // end. The transcript writes it on scroll; the loaders clear it when
    // the pages it points into are dropped.
    scrollAnchor: null,
    // The activity rows' drawn names, by the item each was named after (group()).
    workHeads: new Map(),
    live: null, pendingOpen: null, settling: false,
    // settleLive is the terminal turn onTerminal is landing: the history
    // publish that carries it retires the live copy in the same update, so
    // the turn never paints in both places. A failed read keeps it for the
    // next successful refresh.
    settleLive: null,
    // reconcileLive is the liveMark (recovery.js) of a turn an authoritative
    // idle record says is over while its terminal never arrived. The next
    // successful history publish retires it only while the mark still holds.
    reconcileLive: null,
    failed: null, steers: [],
    // The durable input queue (ADR-0006) is the server's, not the tab's:
    // queueState mirrors the room record's inputs projection — the waiting
    // count and held head — and inputItems is the detailed list GET
    // /inputs answers for the tray. queuePosting counts this tab's
    // in-flight queue POSTs so a second send queues behind the first
    // instead of racing it onto turn.send.
    queueState: null, inputItems: null, inputFlight: null, inputAgain: false, queuePosting: 0,
    // execSessions is the room's live agent background work — the roster
    // GET /exec-sessions answers for the tray. status walks idle → ready/
    // error; items stay through a quiet re-read, stopping marks a session
    // whose stop is in flight, and stopErrors keeps a refused stop's
    // message on its row until the roster or a retry moves it. execShown
    // is how many roster rows the tray has mounted — Show more grows it
    // by the same step, never the whole list at once.
    execSessions: { status: 'idle', items: [], error: '', stopping: {}, stopErrors: {} },
    execFlight: null, execAgain: false, execShown: 10,
    // sideStopping marks the owner stop of this lead's side turn — keyed
    // by role — while its POST is in flight: the row shows Stopping…, never
    // an optimistic "stopped".
    sideStopping: {},
    // command is the native command running on this room right now (its name),
    // and catalog what the server says this room offers: the native commands
    // and its agent's own, with availability. Both follow the room, not a tab.
    // null: no command running; a receipt object while one is (see runCommand).
    command: null, catalog: { status: 'idle', items: [], error: null }, catalogAt: 0,
    draft: '', refs: [], files: [], sel: {}, ctx: null,
    // lostRefs are the draft's selections a keystroke broke, kept in this
    // page only (never in the kept view) so a retyped label links back.
    lostRefs: [],
    // quotes are passages picked from a transcript to answer, each with
    // the owner's reply to it, riding above the draft until it is sent.
    quotes: [],
    // caret asks the composer to focus with the caret at that draft offset
    // after the draft changed from outside it, and dictate to start voice
    // input there; sideOf is the thread a side chat on the fresh room was
    // started from.
    caret: null, dictate: false, sideOf: null,
    // studio is the fresh room's direct-generation mode: '' is an agent
    // room, image/video/speech/music a studio room. Existing rooms read theirs
    // from info.runtime/info.studio instead.
    studio: '',
    // pane is the side pane tab left open (undefined until the owner or
    // the kept view decides; paneKept is a kept one a narrow screen did
    // not open), browserUrl the last page its browser showed, and view the
    // bookkeeping that keeps them, and the draft, on the server (views.js).
    // dismissedAsks the ids of closed questions the owner dismissed from
    // the dock, kept on the server with the rest of the view.
    pane: undefined, paneKept: '', browserUrl: '', view: null, dismissedAsks: [],
    // pendingBrowserURLs is the queue of addresses external links asked
    // this room's browser pane to open, in click order; useBrowser drains
    // it one tab open at a time. browserLinks is the room-scoped record of
    // the opens in flight — a remount or the draft's mint still sees it,
    // so the same address is never queued twice while its open runs.
    pendingBrowserURLs: [], browserLinks: [], browserLinkError: null,
    // agentOptions is the agent session options of this room: the one list the
    // composer's chip and the picker's Session Mode both read (see
    // loadAgentOptions). A room without an id keeps the agent's own probe here
    // and stages the pick on `sel`.
    agentOptions: { status: 'idle', list: [], error: null, at: 0, key: '', failures: 0, toastId: null },
    // Load bookkeeping: *At stamps a successful read, *Stale marks what
    // a broadcast said changed while the room was out of view, *Flight
    // holds the running fetch so concurrent triggers share it.
    infoAt: 0, histAt: 0, ctxAt: 0,
    infoStale: true, histStale: true, ctxStale: true,
    // activityVersion counts the room's activity notices; a detail read
    // captures it so a notice landing mid-read voids the idle answer.
    activityVersion: 0,
  };
}

// seenRooms is every room id this tab has met this session. It only grows: a
// room deleted later keeps its id, so a handle changes only when a new id collides
// with it. It is filled from the lists, the rooms opened, and the tool calls of
// the history and the live turn as they arrive. Nothing is fetched for it, and
// nothing is kept past the session.
const seenRooms = new Set();
const noteRooms = (ids) => { for (const id of ids) if (id) seenRooms.add(id); };
const noteCall = (c) => { if (c) noteRooms(roomSubjects(c.name, c.input, c.output).filter((s) => s.whole).map((s) => s.id)); };
const noteMessages = (messages) => { for (const m of messages || []) for (const c of m.toolCalls || []) noteCall(c); };
// noteFrame registers a tool's rooms as its frames land, so a live turn names its
// rooms before any history read does.
const noteFrame = (r, f) => { if (f.type?.startsWith('turn.tool_')) noteCall(r.live.segments.findLast((x) => x.kind === 'tool' && x.callId === f.payload?.callId)); };

// PEER_SLOTS are the fusion peer records a room already loaded for its
// tray: a lead's sidekick and critic, a side room's lead. A side room is
// reached through its lead and never joins the lists above, but the peer
// record carries the same label and title — a tool row naming the room
// reads it here while the call still runs.
const PEER_SLOTS = ['sidekick', 'critic', 'lead'];

// knownRoom is what this tab knows of one room id: its label and title from a
// loaded room (the open room, the recent list, a project's list, a fusion
// peer's record), read in place, and its handle among every id it has met
// (tool-view/room.js shortHandle).
export function knownRoom(id) {
  const loaded = [state.rooms[id]?.info, state.convs.items.find((c) => c.id === id)];
  for (const list of Object.values(state.projectThreads)) loaded.push(list.find((c) => c.id === id));
  for (const r of Object.values(state.rooms)) {
    for (const slot of PEER_SLOTS) {
      const peer = r[slot];
      if (peer && peer.id === id) loaded.push(peer);
    }
  }
  const t = loaded.find((x) => x && (x.label || x.title)) || {};
  return { label: t.label || '', title: t.title || '', handle: shortHandle(id, seenRooms) };
}

// releaseSteers drops the tray entries whose steer has landed: a final steer frame,
// or a history row carrying its inputId. Released when the turn folded it; the
// history row takes it from there. The two releases are not duplicates: the frame
// says the steer is no longer waiting, the row says it has a permanent place.
const releaseSteers = (r, ids) => { const landed = new Set(ids.filter(Boolean)); if (landed.size) r.steers = r.steers.filter((x) => !landed.has(x.inputId)); };
const releaseSteersInHistory = (r) => releaseSteers(r, (r.messages || []).map((m) => m[STEER_INPUT]));

// orphanSteers marks the tray entries of a turn that is over: no frame of it
// is coming any more, so an entry nothing released stops claiming it waits.
const orphanSteers = (r, turnId) => { for (const s of r.steers) if (s.turnId === turnId && !s.recalling) s.state = 'unknown'; };

export function room(key) {
  if (!state.rooms[key]) { state.rooms[key] = blankRoom(key, key === FRESH ? null : key); if (key !== FRESH) noteRooms([key]); }
  return state.rooms[key];
}
export const freshRoom = () => room(FRESH);
export const isBusy = (r) => !!(r.live || r.pendingOpen || r.settling);

// roomBusy is what a composer answers to: the room is working, or a native
// command it started is still running. A command is not a turn — it has no
// live turn to hold — so Ctrl/⌘+Enter during one queues instead of sending into a
// refusal. isBusy stays the narrower question (a turn is running), which edit,
// retry, and the header's Compact button ask.
export const roomBusy = (r) => isBusy(r) || !!r.command;

// canSteer is the server's declaration on this live turn. Kind says what the
// turn is doing; it does not say the server will accept turn.steer. Only a
// boolean true steers. False, empty, and a missing field all queue — a missing
// field is a server that predates the declaration, and the lossless default
// is to queue.
export const canSteer = (live) => !!(live && !live.terminal && live.steerable === true);

// inactiveLifecycle is the record's word for a room with no turn running:
// idle, or ended in a way that wrote no live continuation. Anything else
// — active, approval, unknown — is not proof the watched turn is over.
const inactiveLifecycle = (word) => word === 'idle' || word === 'failed' || word === 'interrupted';

// inputState is the room's durable-queue projection as this tab last heard
// it — the room record's inputs leaf or a conversation.queued frame's. The
// browser keeps no queue of its own: this summary and the fetched list are
// the whole of it.
const inputState = (r) => r.queueState || { waiting: 0, held: null };

// hasOpenInputs reports whether the room's durable queue holds anything —
// a waiting record, a held one, or this tab's own queue POST still in
// flight. It routes an ordinary send to POST /inputs instead of turn.send,
// and it is what the composer's send control reads for its label.
export const hasOpenInputs = (r) => {
  const q = inputState(r);
  return q.waiting > 0 || !!q.held || (r.queuePosting || 0) > 0;
};

// noteQueueState records the projection a room read or frame carried. It
// answers whether render-relevant state moved — the open/closed shape or
// the held head — so callers emit on that and not on every count tick.
function noteQueueState(r, inputs) {
  if (!inputs || typeof inputs !== 'object') return false;
  const waiting = Math.max(0, Math.trunc(Number(inputs.waiting) || 0));
  const held = inputs.held && typeof inputs.held === 'object' ? inputs.held : null;
  const prev = r.queueState || { waiting: 0, held: null };
  const wasOpen = prev.waiting > 0 || !!prev.held;
  const open = waiting > 0 || !!held;
  const heldId = held?.inputId || '';
  const wasHeldId = prev.held?.inputId || '';
  r.queueState = { waiting, held };
  return open !== wasOpen || heldId !== wasHeldId;
}

// watching answers whether a room has a turn this tab can watch right now —
// the fact every surface must read from the same source: the record's
// activeTurnId, or the live stream on the room object (which a list record
// structurally cannot see, so it is looked up by id). It accepts either a
// room (live + info) or a bare list record ({id, activeTurnId}).
export const watching = (x) => {
  const r = state.rooms[x?.id];
  const live = r?.live || x?.live;
  const turnId = x?.activeTurnId ?? x?.info?.activeTurnId ?? r?.info?.activeTurnId;
  return !!(turnId || live);
};

// workingBlind answers whether the room is working without a live view: its
// record says a turn is active but names none to watch (activeTurnId always
// wins — when it is there, the turn is live and this is not blind; and a room
// this tab is streaming is never blind — the transcript already claims the
// turn). The words for that state come from runtime, not from this flag.
export const workingBlind = (r) => !!r?.info?.turnActive && !r.info?.activeTurnId && !r.live;

// blindWords is the work clause for a blind room. agent and harness are the
// only runtimes that name it (D-17). Anything else, including empty, names
// nothing. The key is runtime, never agentId.
export function blindWords(runtime) {
  if (runtime === 'agent') return 'Running — no live view';
  if (runtime === 'harness') return 'Working — no live view';
  return '';
}

// rowWorkTitle is the list-row orb title: the same words as the work clause,
// with no trailing "yet" (D-19). A watched row is not blind, so it has none.
export function rowWorkTitle(x) {
  if (!x) return '';
  if (x.compacting) return COMPACTING;
  if (x.activeTurnId || !x.turnActive) return '';
  return blindWords(x.runtime);
}

// roomLine composes the one status line above the composer: at most two
// clauses joined by " · " — a blind-work clause (only what the transcript
// cannot show) and the worker's queue depth in queuedNote's words — or null
// when neither is true. Data, not markup, so every state is testable without
// a DOM: the work clause picks the orb-idle icon and the why tooltip, the
// queue-only line takes the queue icon, and truncation eats the queue tail
// first because the work clause leads.
export function roomLine(r, waiting) {
  const compacting = !!r?.info?.compacting;
  const words = compacting ? COMPACTING : workingBlind(r) ? blindWords(r?.info?.runtime) : '';
  const parts = [];
  if (words) parts.push(words);
  if (waiting === null || waiting > 0) parts.push(queuedNote(waiting));
  if (!parts.length) return null;
  return {
    blind: !!words && !compacting,
    text: parts.join(' · '),
    tip: compacting ? 'The room is folding its history; queued messages run after it.'
      : words ? 'This turn is running without a live view; its output appears when it finishes.' : null,
  };
}

// secsUntil is how many whole seconds remain until a server stamp. Null when
// the stamp was not sent. Never a client-invented delay.
function secsUntil(ms, now) {
  if (typeof ms !== 'number') return null;
  return Math.max(0, Math.ceil((ms - now) / 1000));
}

function elapsedSecs(from, now) {
  if (typeof from !== 'number') return null;
  return Math.max(0, Math.floor((now - from) / 1000));
}

// agentTimeSeconds is lastUpdateAt minus promptedAt, only when both exist.
export function agentTimeSeconds(promptedAt, lastUpdateAt) {
  if (typeof promptedAt !== 'number' || typeof lastUpdateAt !== 'number') return null;
  if (lastUpdateAt < promptedAt) return null;
  return Math.floor((lastUpdateAt - promptedAt) / 1000);
}

// shortClass is the list-row phrase for a hold. The words are the design's.
export function shortClass(row, now = Date.now()) {
  const kind = row?.agentClass;
  if (kind === 'rate_limited') {
    const n = secsUntil(row.retryAt, now);
    return n > 0 ? `rate limited, retry in ${n}s` : 'rate limited';
  }
  if (kind === 'quota_exhausted') return 'quota used up';
  if (kind === 'credential') return 'sign-in refused';
  if (kind === 'process') return 'agent stopped';
  if (kind === 'unknown') return String(row.agentMessage || '').split('\n')[0].trim();
  return '';
}

// rowStatus is the visible list-row line. A blind room uses the work clause.
// A hold uses the lifecycle word and the short class. A failed room says
// failed — with the short class when the agent named one — whether or not
// it carries an agentClass, so a harness room reads the same. Unknown with
// messages reads "Status unknown". Unknown with none is blank. interrupted
// stays interrupted.
export function rowStatus(x, now = Date.now()) {
  if (!x) return '';
  if (x.compacting) return COMPACTING;
  const blind = x.turnActive && !x.activeTurnId ? blindWords(x.runtime) : '';
  if (blind && !watching(x)) return blind;
  const life = x.lifecycle || '';
  const count = x.messageCount || 0;
  if (life === 'interrupted') {
    const short = shortClass(x, now);
    return short ? `interrupted · ${short}` : 'interrupted';
  }
  if (life === 'failed') {
    const short = shortClass(x, now);
    return short ? `failed · ${short}` : 'failed';
  }
  if ((life === 'unknown' || !life) && !count && !x.agentClass) return '';
  if ((life === 'unknown' || !life) && count && !x.agentClass) return 'Status unknown';
  if (!x.agentClass) return '';
  const short = shortClass(x, now);
  const word = life || 'unknown';
  return short ? `${word} · ${short}` : word;
}

function pendingAsk(live) {
  return !!live?.segments?.some((s) => (s.kind === 'approval' || s.kind === 'elicitation') && s.status === 'pending');
}

function autoWaitText(row, now) {
  const n = secsUntil(row?.retryAt, now);
  return n > 0 ? `Rate limited by the agent: retrying in ${n}s` : 'Rate limited by the agent: retrying';
}

// liveStatus is the transcript status line. The clock word comes from the
// server. A client tick only formats a counter from a stamp the server sent.
// Provider rooms keep the sentences they already use (provider: true).
export function liveStatus(room, now = Date.now()) {
  const live = room?.live;
  const agent = room?.info?.runtime === 'agent';
  if (room?.pendingOpen) return agent ? { text: 'Sending' } : { provider: true };
  if (room?.settling) return agent ? { text: 'Finishing' } : { provider: true };
  if (live?.canceling) return agent ? { text: 'Stopping' } : { provider: true };
  if (pendingAsk(live)) return null;
  if (!agent) return { provider: true };
  if (live?.phase?.phase === 'retry_wait' || live?.retry === 'auto' || (!live && room.info?.retry === 'auto')) {
    return { text: autoWaitText(live?.retryAt != null ? live : room.info, now) };
  }
  if (!live) return null;
  const clock = live.clock;
  if (clock === 'working' && typeof live.promptedAt !== 'number') return { text: 'In progress' };
  if (clock === 'preparing') {
    const counter = elapsedSecs(live.startedAt, now);
    return { text: 'Preparing the agent', counter, slow: counter != null && counter >= 60 };
  }
  if (clock === 'waiting') {
    const from = typeof live.lastUpdateAt === 'number' ? live.lastUpdateAt : live.promptedAt;
    const counter = elapsedSecs(from, now);
    return {
      text: 'Waiting for the agent',
      note: counter != null ? `no update for ${counter}s` : '',
      slow: counter != null && counter >= 60,
    };
  }
  if (clock === 'working') {
    return {
      text: live.phase?.phase === 'reasoning' ? 'Thinking' : 'Working',
      counter: elapsedSecs(live.promptedAt, now),
    };
  }
  return { text: 'In progress' };
}

// A dismissal marks one failure occurrence, for both failure cards. A stored
// outcome is marked by the server's stamp. A live terminal frame has none, and
// the stored outcome that follows is the same failure, so dismissing the frame
// hides failures until the next turn.
const UNSTAMPED = 'live';
const failureDismissed = (room, f) =>
  room.failureDismissed === UNSTAMPED || (!!f?.at && room.failureDismissed === f.at);

// failureFor is the cards' source of truth: the live terminal frame while this
// tab has it, otherwise the outcome the room projection persisted.
export function failureFor(room) {
  const f = room.failed ?? (room.info?.lifecycle === 'failed' ? room.info.failure : null);
  return f && !failureDismissed(room, f) ? f : null;
}

export function dismissFailure(room) {
  const f = room.failed ?? room.info?.failure;
  room.failureDismissed = f?.at || UNSTAMPED;
  room.failed = null;
  emit();
}

// honestyCard is the failure card. Null while a turn runs, when this room has no failed turn of
// its own, when the newest prompt has an answer and the failure left no
// partial text, when the line was not saved, or when the server is still
// retrying (that is a countdown, not a card).
// A named wait is a future retryAt. It is a sentence on the card. It does not
// hide Retry, and it does not make the room busy.
// Interrupted holds (lifecycle interrupted, or a 408 terminal that kept the
// agentClass quartet) still show the card when the assistant left partial
// text — waitingPrompt is then null, but the hold's words belong in the room.
// A turn that failed after it started answering (afterText — the live frame's
// flag, or the stored outcome on a reloaded room) shows the card even with
// the prompt answered: the answer above is real but incomplete. It offers no
// Retry — rerunning an agent turn can repeat its side effects — and the card
// marks itself incomplete.
export function honestyCard(room, now = Date.now()) {
  if (!room || isBusy(room) || failureDismissed(room, room.failed ?? room.info?.failure)) return null;
  const frame = room.failed?.agentClass ? room.failed : null;
  const life = room.info?.lifecycle;
  const info = room.info?.agentClass && (life === 'failed' || life === 'interrupted') ? room.info : null;
  const src = frame || info;
  if (!src || src.retry === 'auto') return null;
  if (src.userMessagePersisted === false) return null;
  const interruptedHold = life === 'interrupted' || Number(frame?.status) === 408;
  const afterText = (frame ? frame.afterText : room.info?.failure?.afterText) === true;
  if (!waitingPrompt(room) && !interruptedHold && !afterText) return null;
  const kind = src.agentClass;
  const message = typeof src.agentMessage === 'string' ? src.agentMessage : '';
  const seen = typeof src.lastUpdateAt === 'number';
  let title = '';
  let body = '';
  if (kind === 'rate_limited') {
    title = 'Rate limited by the agent';
    const n = secsUntil(src.retryAt, now);
    body = n > 0 ? `The agent asked to wait ${n}s.` : message;
  } else if (kind === 'quota_exhausted') {
    title = 'Agent quota used up';
    body = 'Send again after the quota resets.';
  } else if (kind === 'credential') {
    title = 'Agent sign-in refused';
    body = "This is the agent's sign-in, not your NusaShell login.";
  } else if (kind === 'process') {
    title = afterText ? 'The agent stopped before it finished.'
      : typeof src.promptedAt === 'number' ? 'The agent never answered.' : 'The agent did not start. Nothing was sent to it.';
  } else if (kind === 'unknown') {
    title = 'The agent reported an error';
    body = message.trim() ? '' : 'The agent gave no words.';
  } else return null;
  const retry = !afterText && src.retry === 'none' && (kind === 'rate_limited' || ((kind === 'process' || kind === 'unknown') && !seen));
  let retryOff = '';
  if (!afterText) {
    if (seen && kind === 'rate_limited') retryOff = 'Automatic retry is off. Retry still sends.';
    else if (seen && (kind === 'process' || kind === 'unknown')) retryOff = 'Retry is off, so nothing runs twice.';
  }
  const waiting = queuedFor(room.id) || (typeof room.info?.waiting === 'number' ? room.info.waiting : 0);
  const shown = message.trim();
  return {
    title,
    body,
    message: shown && body !== message ? message : '',
    retryOff,
    retry,
    incomplete: afterText,
    queue: waiting > 0 ? waiting : 0,
  };
}

// takeHonesty copies the stamps and the class a frame carried. Absent fields
// stay absent. A zero or a null is not a stamp.
function takeHonesty(target, p) {
  if (!target || !p) return;
  if (typeof p.clock === 'string' && p.clock) target.clock = p.clock;
  for (const k of ['startedAt', 'promptedAt', 'lastUpdateAt', 'retryAt']) {
    if (typeof p[k] === 'number' && p[k] > 0) target[k] = p[k];
  }
  if (typeof p.agentClass === 'string' && p.agentClass) target.agentClass = p.agentClass;
  if (typeof p.retry === 'string' && p.retry) target.retry = p.retry;
  if (typeof p.agentMessage === 'string') target.agentMessage = p.agentMessage;
}

// The queue poll closes the one gap the wire leaves: a room's waiting count
// moves by event (`conversation.queued`) and by read, but a queued job's
// *start* emits nothing — the turn it became is simply there on the next
// read. So while the open room has anything waiting, its record is re-read
// on a slow clock until the queue is empty. It answers to the open room
// alone (other rooms' drains arrive as events), it stops the moment the
// count is gone, the route moved on, the room is deleted, or the tab is
// hidden — and a tab that becomes visible again is owed one read at once,
// not after three seconds of staleness.
const BLIND_POLL_MS = 3000;
let blindPoll = null; // { id, timer }

// syncBlindPoll arms or disarms the queue poll for whatever the route now
// opens. Cheap to call on every queue change, room read, and navigation.
function syncBlindPoll() {
  const id = state.route.view === 'chat' ? state.route.id : null;
  const waiting = id ? queuedFor(id) : 0;
  if (!id || !waiting || document.hidden) {
    if (blindPoll) { clearInterval(blindPoll.timer); blindPoll = null; }
    return;
  }
  if (blindPoll?.id === id) return;
  if (blindPoll) clearInterval(blindPoll.timer);
  const timer = setInterval(() => {
    // Every tick re-asks whether the room this poll serves is still the one
    // on screen, still waiting, and still there — the poll retires itself
    // rather than ever firing for a room that moved on.
    const r = state.rooms[id];
    if (state.route.id !== id || !queuedFor(id) || document.hidden || !r || r.infoStatus === 'notfound') {
      syncBlindPoll();
      return;
    }
    loadInfo(r, { force: true });
  }, BLIND_POLL_MS);
  blindPoll = { id, timer };
}

// ---------- routing ----------

export function navigate(hash) {
  if (location.hash !== hash) location.hash = hash;
  else applyRoute();
}

// requestBrowserURL sends an external link to the thread's browser pane.
// The room on screen keeps it — the chat view's own room, the home
// draft's — and anywhere else it lands on the last thread visited, or
// the home draft when there is none: a link never mints a conversation
// just to host it. The room's useBrowser drains the queue one tab open
// at a time; every different link opens, in click order.
export function requestBrowserURL(url) {
  const view = state.route?.view;
  let r;
  if (view === 'chat') r = room(state.route.id);
  else if (view === 'home') r = freshRoom();
  else {
    r = state.lastRoomId ? room(state.lastRoomId) : freshRoom();
    navigate(state.lastRoomId ? '#/c/' + encodeURIComponent(state.lastRoomId) : '#/');
  }
  // The same address already queued or in flight is not added again —
  // its tab is on its way, and the pane still shows the pending chip.
  const queue = r.pendingBrowserURLs ||= [];
  const flying = r.browserLinks ||= [];
  if (!queue.includes(url) && !flying.includes(url)) queue.push(url);
  emit();
}

function applyRoute() {
  // A URL the app did not mint: a path-style thread link (/c/<id>) — what
  // an address copied without its hash looks like — folds into the route
  // the app owns, and any other path is the app's not-found view rather
  // than the home screen under an address that cannot be routed. Either
  // way the address bar is rewritten, so a reload or a copy stays routable.
  const path = location.pathname || '/';
  if (path !== '' && path !== '/') {
    const link = /^\/c\/([^/]+)\/?$/.exec(path);
    if (!link) {
      history.replaceState(null, '', '/');
      state.route = { view: 'missing', path };
      state.sidebarOpen = false;
      emit();
      return;
    }
    history.replaceState(null, '', '/#/c/' + link[1]);
  }
  const h = location.hash.replace(/^#\/?/, '');
  // The route the address names is applied now, so nothing the previous view
  // held for the frame in between is drawn again (see state.mintingRoom).
  state.mintingRoom = null;
  const [a, b] = h.split('/');
  if (a === 'c' && b) {
    try { state.route = { view: 'chat', id: decodeURIComponent(b) }; }
    catch (err) {
      if (!(err instanceof URIError)) throw err;
      state.route = { view: 'home' };
    }
  } else if (a === 'settings') state.route = { view: 'settings', section: b || 'providers', arg: h.split('/')[2] };
  else if (a === 'telemetry') state.route = { view: 'telemetry', tab: TAB_IDS.includes(b) ? b : 'overview' };
  else if (a === 'leaderboard') state.route = { view: 'leaderboard', tab: LB_TAB_IDS.includes(b) ? b : LB_DEFAULT_TAB };
  else if (a === 'boss') {
    // The tray's shortcut is a redirect, never a view: it becomes the
    // boss room when NusaBoss is on, its Settings card when it is not.
    void resolveBossHash();
    return;
  }
  else state.route = { view: 'home' };
  // Settings' back link returns to the thread (or home) it was opened from.
  if (state.route.view !== 'settings') state.returnTo = location.hash || '#/';
  state.sidebarOpen = false;
  if (state.route.view === 'chat') { state.lastRoomId = state.route.id; openRoom(state.route.id); }
  if (state.route.view === 'home') fetchContext(freshRoom());
  syncBlindPoll();
  recovery.sync();
  emit();
}

// resolveBossHash answers the #/boss address once NusaBoss's status is
// known: the room's own route when the resident assistant is on, the
// Settings section when it is off or unreadable. The hash is rewritten
// in place — no hashchange — and applyRoute runs again on the address
// the app actually owns.
async function resolveBossHash() {
  if (!state.boss) await loadBoss();
  const boss = state.boss;
  const target = boss && boss.enabled !== false && boss.conversationId
    ? '#/c/' + encodeURIComponent(boss.conversationId)
    : '#/settings/boss';
  // A navigation that landed while the status read ran wins over this.
  if (location.hash.replace(/^#\/?/, '').split('/')[0] !== 'boss') return;
  history.replaceState(null, '', target);
  applyRoute();
}

// openFirst picks the screen when NusaShell opens with no address of its own:
// NusaBoss. A new install keeps the New thread screen, where the setup wizard
// is, and so does one whose NusaBoss is off or does not answer. '#/' is an
// address: the New thread button, the tray, and a reload there all name it.
const FIRST_WAIT_MS = 5000;
async function openFirst(reads) {
  state.route = { view: 'opening' };
  emit();
  let timer;
  await Promise.race([Promise.all(reads), new Promise((done) => { timer = setTimeout(done, FIRST_WAIT_MS); })]);
  clearTimeout(timer);
  // Somebody opened something while the reads ran: that wins.
  if (location.hash) return;
  const boss = state.boss;
  if (boss && boss.enabled !== false && boss.conversationId && !needsSetup(state)) {
    history.replaceState(null, '', '#/c/' + encodeURIComponent(boss.conversationId));
  }
  applyRoute();
}

// ---------- boot ----------

// recovery decides what a room needs to catch up with the server; the ports
// are the reads and commands it may ask for.
const recovery = createRecovery({
  rooms: () => Object.values(state.rooms),
  onScreen: () => (state.route.view === 'chat' && state.rooms[state.route.id]) || null,
  open: (r) => openRoom(r.id),
  readRecord: (r) => loadInfo(r, { force: true }),
  follow: (r, afterSeq) => command(r, 'watch', { type: 'turn.watch', conversationId: r.id, turnId: r.live.turnId, afterSeq }),
  // A live turn turns every native command off for the room.
  turnStarted: (r) => loadCommands(r, { force: true }),
  refresh: (r) => { loadInfo(r); loadHistory(r); fetchContext(r); },
  readQueue: (r) => { if (queuedFor(r.id) && !r.infoFlight) loadInfo(r, { force: true }); },
  awake: () => { socket?.checkSilence(); revalidateResources(); },
  pollQueue: syncBlindPoll,
});

export function start() {
  window.addEventListener('hashchange', applyRoute);
  // A hidden tab must not poll — the read would run unseen for as long as a
  // queue lasts. Coming back is owed one read now, not after the interval.
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) { syncBlindPoll(); recovery.sync(); return; }
    recovery.wake();
  });
  window.addEventListener('focus', recovery.wake);
  window.addEventListener('online', recovery.wake);
  onWindowWake(() => recovery.wake(true));
  socket = new TurnSocket({
    onFrame,
    onState: (s, info) => { state.conn = s; if (s === 'closed') closeCode = info?.code; emit(); },
    onOpen: reattach,
  });
  loadConversations();
  const bossRead = loadBoss();
  // NusaBoss's heartbeat and incidents change on the server's clock, not on a
  // frame; a slow read keeps the sidebar and its room strip honest.
  setInterval(() => { if (!document.hidden) loadBoss(); }, 60_000);
  const providersRead = loadProviders();
  loadThreadDefault();
  const agentsRead = loadAgents();
  loadPersonas();
  loadFusions();
  loadCombos();
  loadSSHTargets();
  void loadDockerTemplates({ quiet: true });
  void loadDockerHosts({ quiet: true });
  void loadDockerContainers({ quiet: true });
  loadProjects();
  loadChannelRooms();
  loadAutomationRooms();
  loadUsage();
  loadUsageCounts();
  setInterval(() => { if (!document.hidden) loadUsageCounts(); }, 30 * 60_000);
  checkUpdate();
  setInterval(checkUpdate, 60 * 60_000);
  startViews();
  loadView(freshRoom());
  if (!location.hash && (location.pathname || '/') === '/') void openFirst([bossRead, providersRead, agentsRead]);
  else applyRoute();
}

// loadBoss reads NusaBoss's status. A failed read keeps the last good one
// when we already have it (sidebar and strip stay useful); a first failure
// is an honest error so Settings / the strip can offer Retry instead of a
// permanent skeleton.
export async function loadBoss() {
  if (!state.boss && !same(state.bossLoad, { status: 'loading', error: null })) {
    state.bossLoad = { status: 'loading', error: null };
    emit();
  }
  try {
    const boss = await api.boss();
    if (same(state.boss, boss) && same(state.bossLoad, { status: 'ready', error: null })) return;
    state.boss = boss;
    state.bossLoad = { status: 'ready', error: null };
    emit();
  } catch (err) {
    // A failure with a good answer in hand writes nothing (keep-last-good);
    // only the first, answerless failure is a visible error state.
    if (state.boss) return;
    const failed = { status: 'error', error: errorText(err) };
    if (same(state.bossLoad, failed)) return;
    state.bossLoad = failed;
    emit();
  }
}

// bossHeartbeat runs one heartbeat now and answers how it went: "turn" when
// NusaBoss started checking, "dropped" when it was already working.
export async function bossHeartbeat() {
  const out = await api.bossHeartbeat();
  state.boss = out.status;
  emit();
  return out.delivery;
}

// isBossRoom says whether a thread is NusaBoss's room — the server's mark on
// the row, or the id its status names.
export function isBossRoom(x) {
  return !!x && (x.resident === true || (!!state.boss?.conversationId && x.id === state.boss.conversationId));
}

// showsHeartbeat says whether a pick in this room can change what NusaBoss's
// heartbeat runs on: its own room, or NusaBoss's while the heartbeat has none.
const showsHeartbeat = (r) => isBossRoom({ id: r.id, ...(r.info || {}) }) || !!r.info?.watchOf;

export async function loadConversations(more = false) {
  const c = state.convs;
  // Concurrent non-paging triggers share one fetch — an activity burst
  // or a reconnect must not fire the same list request twice. Every
  // accepted call really refreshes: callers are already debounced.
  if (!more && c.flight) return c.flight;
  let leadChange = false;
  if (more) {
    if (!c.more) leadChange = true;
    c.more = true;
  } else if (!c.items.length) {
    if (c.status !== 'loading') leadChange = true;
    c.status = 'loading';
  }
  if (leadChange) emit();
  const before = { status: c.status, total: c.total, hasMore: c.hasMore, items: c.items, error: c.error };
  const flight = (async () => {
  try {
    // Every row of every page read carries the room's queue depth and its
    // room-index entry: seeding from the rows is what brings a lost count
    // back without waiting for the next drain frame. read keeps the newest
    // copy of each row for the active-room block below.
    const read = new Map();
    const note = (rows) => {
      for (const it of rows) {
        setQueued(it.id, it.waiting ?? 0);
        read.set(it.id, it);
      }
      noteRooms(rows.map((x) => x.id));
    };
    // A change applied here while a page was in flight is newer than the
    // page: read again for one that carries it (twice at most).
    const readPage = async (offset, limit) => {
      for (let attempt = 0; ; attempt++) {
        const seen = writes;
        const page = await api.conversations(offset, limit);
        note(page.data);
        if (writes === seen || attempt === 1) return page;
      }
    };
    let items = null;
    let total = 0;
    if (more) {
      const page = await readPage(c.items.length, 30);
      const held = new Set(c.items.map((x) => x.id));
      // A Load more is the tail the held rows leave off at — while the count
      // still stands and nothing it returns is held already. A page that
      // repeats a held row is a range that moved under them.
      if (page.page.total === c.total && !page.data.some((x) => held.has(x.id))) {
        items = [...c.items, ...page.data];
        total = page.page.total;
      }
    } else {
      // A refresh asks for as much as the reader has paged in (the server
      // caps a page at 100), so it can see which of those threads still exist.
      const limit = Math.min(100, Math.max(30, c.items.length));
      const page = await readPage(0, limit);
      total = page.page.total;
      if (page.data.length === total) {
        // The page is the whole list: a thread it does not name is gone.
        items = page.data;
      } else {
        // The page joins the held rows only where it proves the join, and
        // only while the count adds up to what was held plus what the page
        // brought that was not held yet. A page that covers everything held
        // answers for all of it. Anything else reads the held range again.
        const added = page.data.filter((x) => !c.items.some((y) => y.id === x.id)).length;
        const merged = mergeHead(c.items, page.data, (x) => x.id);
        if (merged && total === c.total + added) items = merged;
        else if (page.data.length >= c.items.length) items = page.data;
      }
    }
    if (items === null) {
      // The held range again: pages of 100 from the head until at least the
      // held count (and one more page for a Load more) is covered, or the
      // list ends — deduped by id, the server's own order. It counts only
      // while every page names one total and nothing was written here during
      // the read; three tries, else the last good rows stay and the next
      // refresh reads again.
      const want = c.items.length + (more ? 30 : 0);
      for (let attempt = 0; attempt < 3 && items === null; attempt++) {
        const start = writes;
        const out = [];
        const seen = new Set();
        let pageTotal = null;
        let stable = true;
        for (let offset = 0; ;) {
          const page = await api.conversations(offset, 100);
          note(page.data);
          if (writes !== start || (pageTotal !== null && page.page.total !== pageTotal)) {
            stable = false;
            break;
          }
          pageTotal = page.page.total;
          for (const row of page.data) {
            if (seen.has(row.id)) continue;
            seen.add(row.id);
            out.push(row);
          }
          offset += page.data.length;
          if (!page.data.length || out.length >= want || offset >= pageTotal) break;
        }
        if (stable) {
          items = out;
          total = pageTotal ?? c.total;
        }
      }
      if (items === null) {
        refreshConversationsSoon();
        return;
      }
    }
    const same = !more && items.length === c.items.length && items.every((x, i) => sameRecords(x, c.items[i]));
    const next = { total, hasMore: items.length < total, status: 'ready', error: null };
    Object.assign(c, same ? next : { ...next, items });
    if (!more) {
      c.at = Date.now();
      // The list rows carry each room's live turn: a tab that missed the
      // activity notice still finds the running turn here, and an idle room
      // left stale gets its one refresh here, not on every trigger.
      recovery.listed(read);
    }
  } catch (err) {
    if (more) toast(errorText(err), 'error');
    else if (!c.items.length) Object.assign(c, { status: 'error', error: errorText(err) });
    else toast('Could not refresh threads: ' + errorText(err), 'error');
  } finally {
    c.more = false;
    // The answer that changes nothing costs no render: a refresh caused by
    // background activity fires often, and each needless emit re-renders
    // every subscriber in the app.
    if (leadChange || c.status !== before.status || c.total !== before.total
      || c.hasMore !== before.hasMore || c.items !== before.items || c.error !== before.error) emit();
  }
  })();
  if (!more) c.flight = flight;
  try { await flight; } finally { if (c.flight === flight) c.flight = null; }
}

// AUTOMATION_PAGE is the sidebar automation group's server page size and
// the largest window it mounts at once.
export const AUTOMATION_PAGE = 30;
let automationRoomsCtl = null;
let automationRoomsLoaded = false;
let automationRoomsGeneration = 0;
let automationTotal = 0;
let automationLastMore = false;

function automationRoomsController() {
  if (automationRoomsCtl) return automationRoomsCtl;
  automationRoomsCtl = createPagedCollection({
    key: `sidebar:automationRooms:${automationRoomsGeneration}`,
    paging: 'offset',
    pageSize: AUTOMATION_PAGE,
    keyOf: (x) => x.id,
    fetchPage: async ({ offset = 0, limit, signal }) => {
      const page = await api.conversations(offset, limit, { automationRooms: true, signal });
      if (!signal.aborted) {
        automationTotal = page.page.total;
        noteRooms(page.data.map((x) => x.id));
      }
      const loadedPages = Math.ceil((automationRoomsCtl?.getState().rows.length || 0) / AUTOMATION_PAGE);
      return {
        items: page.data,
        hasMore: page.page.hasMore,
        // A replacement head is safe only while nothing past it is held;
        // with lower pages mounted state must merge rather than drop them.
        ...(offset === 0 && loadedPages <= 1 ? { replace: true } : {}),
      };
    },
  });
  automationRoomsLoaded = automationRoomsCtl.getState().rows.length > 0;
  automationRoomsCtl.subscribe(mirrorAutomationRooms);
  mirrorAutomationRooms();
  return automationRoomsCtl;
}

function mirrorAutomationRooms() {
  const ctl = automationRoomsCtl;
  if (!ctl) return;
  const snap = ctl.getState();
  const status = snap.status === 'loading' ? 'loading'
    : snap.status === 'error' ? 'error'
    : automationRoomsLoaded || snap.rows.length ? 'ready' : 'idle';
  const cur = state.automationRooms;
  const next = {
    ...cur,
    items: snap.rows,
    status,
    error: snap.error,
    total: automationTotal,
    hasMore: snap.hasMore,
    more: snap.status === 'more',
  };
  if (cur.items !== next.items || cur.status !== next.status || cur.error !== next.error || cur.total !== next.total || cur.hasMore !== next.hasMore || cur.more !== next.more) {
    state.automationRooms = next;
    emit();
  }
}

function refreshAutomationRooms(deep = false) {
  automationLastMore = false;
  const ctl = automationRoomsController();
  if (deep || ctl.getState().rows.length > AUTOMATION_PAGE) return ctl.reload();
  return ctl.refreshHead(false);
}

// loadAutomationRooms reads the sidebar automation group's first or next
// page. Without pages it starts the collection; with pages it is the quiet
// freshness read, never a reset that blanks the rows the owner is reading.
export async function loadAutomationRooms(more = false) {
  automationLastMore = more === true;
  const ctl = automationRoomsController();
  if (more) return ctl.loadNext();
  if (!ctl.getState().rows.length && ctl.getState().status !== 'error') {
    const out = await ctl.loadFirst();
    automationRoomsLoaded = true;
    mirrorAutomationRooms();
    return out;
  }
  return refreshAutomationRooms();
}

export function automationRoomsLastOperationMore() {
  return automationLastMore;
}

export function setAutomationRoomsWindowStart(windowStart) {
  if (state.automationRooms.windowStart === windowStart) return;
  state.automationRooms = { ...state.automationRooms, windowStart };
  emit();
}

// resetAutomationRoomsForTest drops the module collection and its cache key;
// the app itself keeps one collection for the session.
export function resetAutomationRoomsForTest() {
  automationRoomsCtl?.dispose();
  automationRoomsCtl = null;
  automationRoomsLoaded = false;
  automationRoomsGeneration++;
  automationTotal = 0;
  automationLastMore = false;
  state.automationRooms = { status: 'idle', items: [], error: null, total: 0, hasMore: false, more: false, windowStart: 0 };
}

let convTimer;
// refreshConversationsSoon batches bursts of list-affecting notices into
// one refresh after `ms` — activity storms (and reconnects) collapse to
// a single load instead of one request per frame.
function refreshConversationsSoon(ms = 250) {
  clearTimeout(convTimer);
  convTimer = setTimeout(() => {
    loadConversations();
    loadBoss();
    // Thread counts, the project lists, the chats that answer a room, and
    // the automation group change with the threads.
    loadProjects();
    loadChannelRooms();
    refreshAutomationRooms();
    for (const pid of Object.keys(state.projectThreads)) loadProjectThreads(pid);
  }, ms);
}

// PROJECT_THREADS caps one project's list; the sidebar says when more exist.
export const PROJECT_THREADS = 100;

// loadProjectThreads fetches one project's threads, whatever the main
// list has paged in.
export async function loadProjectThreads(pid) {
  let changed = false;
  if (!state.projectThreads[pid]) {
    state.projectThreads = { ...state.projectThreads, [pid]: [] };
    changed = true;
  }
  try {
    let page;
    for (let attempt = 0; ; attempt++) {
      const seen = writes;
      page = await api.conversations(0, PROJECT_THREADS, { projectId: pid });
      if (writes === seen || attempt === 1) break;
    }
    noteRooms(page.data.map((x) => x.id));
    const cur = state.projectThreads[pid] || [];
    const unchanged = page.data.length === cur.length && page.data.every((x, i) => sameRecords(x, cur[i]));
    if (!unchanged) {
      state.projectThreads = { ...state.projectThreads, [pid]: page.data };
      changed = true;
    }
  } catch { /* the main list still shows what it has */ }
  if (changed) emit();
}

// loadChannelRooms reads the rooms a chat answers. The server answers that set
// whole — not a page — so the sidebar's Channels section never depends on what
// the main list has paged in. A failed refresh keeps the rows the tab holds; a
// failed first read is an honest error the section offers Retry for.
export async function loadChannelRooms() {
  const c = state.channelRooms;
  const before = { status: c.status, total: c.total, items: c.items, error: c.error };
  if (!c.items.length && c.status !== 'loading') {
    c.status = 'loading';
  }
  try {
    // A change applied here while the read was in flight is newer than it:
    // read again for an answer that carries it (twice at most).
    let page;
    for (let attempt = 0; ; attempt++) {
      const seen = writes;
      page = await api.conversations(undefined, undefined, { channelLinked: true });
      if (writes === seen || attempt === 1) break;
    }
    noteRooms(page.data.map((x) => x.id));
    const same = page.data.length === c.items.length && page.data.every((x, i) => sameRecords(x, c.items[i]));
    Object.assign(c, same
      ? { status: 'ready', total: page.page.total, error: null }
      : { items: page.data, status: 'ready', total: page.page.total, error: null });
  } catch (err) {
    const msg = errorText(err);
    if (!c.items.length) Object.assign(c, { status: 'error', error: msg });
    else toast('Could not refresh channels: ' + msg, 'error');
  }
  if (c.status !== before.status || c.total !== before.total || c.items !== before.items || c.error !== before.error) emit();
}

// applyModelSettings writes the models section of a settings document into
// the store — the new-thread default and every role assignment (image,
// video, speech, …) — so a save in Settings → Models reaches studio seeding
// in the same session, not only on the next load.
export function applyModelSettings(d) {
  const next = d?.models?.threads || null;
  const roles = d?.models || null;
  if (same(state.threadDefault, next) && same(state.modelRoles, roles)) return;
  state.threadDefault = next;
  state.modelRoles = roles;
  emit();
}

// loadThreadDefault reads what a new thread starts on (Settings → Models →
// New threads); unset leaves the last model picked in this browser.
async function loadThreadDefault() {
  try {
    applyModelSettings(await api.settings());
  } catch { /* the last pick in this browser still applies */ }
}

// listSeq keeps one generation per list slice: an answer older than the
// newest issued read is dropped, success and failure alike.
const listSeq = new WeakMap();

// loadList is the one flow behind every shared list loader. Non-quiet is
// the visible read: it shows loading on an empty list, lands status and
// error text, keeps the rows and emits nothing when the answer is the one
// already shown, and runs `applied` only when new items were stored.
// Quiet is the notice-driven re-read: it never touches loading, a failed
// read keeps items and status exactly as they are, and `applied` still
// runs when new items land.
async function loadList(slot, read, { quiet = false, applied } = {}) {
  const mine = (listSeq.get(slot) || 0) + 1;
  listSeq.set(slot, mine);
  if (!quiet) {
    const before = slot.status;
    slot.status = slot.items.length ? 'ready' : 'loading';
    if (slot.status !== before) emit();
  }
  try {
    const items = await read();
    if (listSeq.get(slot) !== mine) return;
    if (slot.status === 'ready' && slot.error === null && same(slot.items, items)) return;
    Object.assign(slot, { items, status: 'ready', error: null });
    applied?.();
  } catch (err) {
    if (listSeq.get(slot) !== mine || quiet) return;
    const msg = errorText(err);
    if (slot.status === 'error' && slot.error === msg) return;
    Object.assign(slot, { status: 'error', error: msg });
  }
  emit();
}

// quietArg keeps an event handler passed where an options object is
// expected (onRetry=${loadFusions}) from reading as a quiet request.
const quietArg = (opts) => opts?.quiet === true;

export function loadProviders(opts) {
  return loadList(state.providers, async () => (await api.providers()).data, {
    quiet: quietArg(opts),
    // A replaced catalog can change what a model serves: kept capability
    // answers belong to the old one and are dropped with it.
    applied: clearStudioCaps,
  });
}

// setProviderModelOptions applies a model's saved mediaOptions to the
// store's copy, so the role cards and the Providers page read the same
// answer without a second list read.
export function setProviderModelOptions(providerId, modelId, mediaOptions) {
  state.providers.items = state.providers.items.map((p) => (p.id !== providerId ? p : {
    ...p, models: p.models.map((m) => (m.id !== modelId ? m : { ...m, mediaOptions: mediaOptions || undefined })),
  }));
  emit();
}

export function loadProjects(opts) {
  return loadList(state.projects, async () => (await api.projects()).data, {
    quiet: quietArg(opts),
    applied: () => {
      if (state.newProjectId && !state.projects.items.some((x) => x.id === state.newProjectId)) state.newProjectId = '';
    },
  });
}

// newThreadIn opens the home composer aimed at a project ('' = none).
export function newThreadIn(projectId) {
  state.newProjectId = projectId || '';
  navigate('#/');
}

export function loadPersonas(opts) {
  return loadList(state.personas, async () => (await api.personas()).items || [], { quiet: quietArg(opts) });
}

// personaOf answers the persona a room runs. One the loaded list does not
// hold was deleted, and the server runs the room on Default, so Default
// answers. Without a loaded list nothing can say which persona the room runs,
// so a room naming another one gets a stand-in marked unknown, never Default.
export function personaOf(r) {
  const id = selection(r).personaId || 'default';
  const items = state.personas.items;
  const fallback = { id: 'default', name: 'Default', icon: 'spark', description: '', builtin: true };
  const hit = items.find((p) => p.id === id);
  if (hit) return hit;
  if (state.personas.status === 'ready' || id === 'default') return items.find((p) => p.id === 'default') || fallback;
  return { id, name: 'Persona', icon: 'spark', description: '', unknown: true };
}

// personaBinding is the model patch a persona suggests, in the picker's own
// shape, or null when it suggests none.
export function personaBinding(p) {
  if (p?.agentId) {
    return { runtime: 'agent', agentId: p.agentId, providerId: '', modelId: p.modelId || '', ...(p.agentOptions?.length ? { agentOptions: p.agentOptions } : {}) };
  }
  if (p?.providerId && p?.modelId) {
    return { runtime: 'harness', agentId: '', providerId: p.providerId, modelId: p.modelId, ...(p.effort ? { effort: p.effort } : {}), ...(p.upstream ? { upstream: p.upstream } : {}) };
  }
  return null;
}

// setPersona switches the room's persona. A room that exists stores it at
// once — a running turn keeps the one it started with, and the switch waits
// for the next turn — and the server brings the model the persona suggests.
// A thread not started yet stages both, and they ride its first send.
export async function setPersona(r, id) {
  const p = state.personas.items.find((x) => x.id === id);
  if (!p) return;
  setPref('lastPersona', id);
  const bind = personaBinding(p);
  // A persona that suggests an agent cannot move the thread onto a machine:
  // on ssh the persona applies alone and the model stays. A room asks the
  // server, which keeps the model the same way; a draft never stages the
  // bind, so its staged machine pick is untouched.
  const agentOnSSH = bind?.runtime === 'agent'
    && offComputer(r.id ? r.info?.environment : selection(r).environment);
  const stays = `${p.name} suggests an agent, which runs on this computer only. The model stays.`;
  if (!r.id) {
    r.sel = { ...r.sel, personaId: id };
    if (agentOnSSH) {
      toast(stays);
      emit();
      return;
    }
    if (bind) {
      // The first binding persona parks the resolved selection so a later
      // persona without one can hand it back; a second keeps the original,
      // so Default always returns to what the owner had picked.
      if (!r.personaDraft) {
        const s = selection(r);
        r.personaDraft = {
          runtime: s.runtime, agentId: s.agentId, providerId: s.providerId, modelId: s.modelId,
          effort: s.effort, upstream: s.upstream, fusionId: s.fusionId, agentOptions: r.sel.agentOptions,
        };
      }
      setSelection(r, bind, { persona: true });
    } else if (r.personaDraft) {
      const back = r.personaDraft;
      delete r.personaDraft;
      setSelection(r, back, { persona: true });
    } else emit();
    return;
  }
  if (agentOnSSH) {
    r.sel = { ...r.sel, personaId: id };
    emit();
    try {
      applyRoomInfo(await api.annotate(r.id, { personaId: id }));
      r.sel = { ...r.sel, personaId: undefined };
      toast(stays);
      if (!isBusy(r)) fetchContext(r, { force: true });
    } catch (err) {
      r.sel = { ...r.sel, personaId: undefined };
      toast('Could not switch the persona: ' + errorText(err), 'error');
    }
    emit();
    return;
  }
  const before = selection(r);
  r.sel = { ...r.sel, personaId: id, ...(bind || {}) };
  emit();
  try {
    applyRoomInfo(await api.annotate(r.id, { personaId: id }));
    r.sel = { ...r.sel, personaId: undefined, runtime: undefined, agentId: undefined, providerId: undefined, modelId: undefined, effort: undefined, upstream: undefined, agentOptions: undefined };
    const now = selection(r);
    const moved = bind && (now.modelId !== before.modelId || now.agentId !== before.agentId || now.providerId !== before.providerId);
    const next = isBusy(r) ? ' from the next turn' : '';
    const model = comboOf(now) ? comboName(state, comboOf(now)) : now.runtime === 'agent'
      ? state.agents.items.find((x) => x.id === now.agentId)?.name || now.agentId
      : state.providers.items.find((x) => x.id === now.providerId)?.models.find((m) => m.id === now.modelId)?.name || now.modelId;
    // The pickers show the pick; only its delay needs saying.
    if (next) toast(moved ? `${p.name}${next}, on ${model}.` : `${p.name}${next}.`);
    if (!isBusy(r)) fetchContext(r, { force: true });
    if (moved) loadCommands(r, { force: true });
  } catch (err) {
    r.sel = { ...r.sel, personaId: undefined, runtime: undefined, agentId: undefined, providerId: undefined, modelId: undefined, effort: undefined, upstream: undefined, agentOptions: undefined };
    toast('Could not switch the persona: ' + errorText(err), 'error');
  }
  emit();
}

export function loadFusions(opts) {
  return loadList(state.fusions, async () => (await api.fusions()).items || [], { quiet: quietArg(opts) });
}

// loadCombos reads the model combos the pickers and their settings page share.
export function loadCombos(opts) {
  return loadList(state.combos, async () => (await api.combos()).items || [], { quiet: quietArg(opts) });
}

// loadSSHTargets reads the machine list the settings page and the
// composer's Runs-on picker share; a quiet re-read keeps both honest.
export function loadSSHTargets(opts) {
  return loadList(state.sshTargets, async () => (await api.sshTargets()).items || [], { quiet: quietArg(opts) });
}

// fusionLead is the picker patch that binds a room to a fusion's lead: the
// runtime the owner talks to in a fusion thread.
export function fusionLead(f) {
  return f.lead.agentId
    ? { runtime: 'agent', agentId: f.lead.agentId, providerId: '', modelId: f.lead.modelId || '', effort: 'default', upstream: '' }
    : { runtime: 'harness', agentId: '', providerId: f.lead.providerId, modelId: f.lead.modelId, effort: 'default', upstream: '' };
}

// setFusion makes the room the lead of a fusion. A room that exists stores
// it at once — the server binds it to the fusion's lead, and a running turn
// keeps what it started with; a thread not started yet stages it, and it
// rides its first send. Leaving a fusion is picking any plain model.
export async function setFusion(r, id) {
  const f = state.fusions.items.find((x) => x.id === id);
  if (!f) return;
  const bind = fusionLead(f);
  if (!r.id) {
    setSelection(r, { ...bind, fusionId: id });
    return;
  }
  r.sel = { ...r.sel, ...bind, fusionId: id };
  emit();
  const clear = () => { r.sel = { ...r.sel, fusionId: undefined, runtime: undefined, agentId: undefined, providerId: undefined, modelId: undefined, effort: undefined, upstream: undefined }; };
  try {
    applyRoomInfo(await api.annotate(r.id, { fusionId: id }));
    clear();
    if (showsHeartbeat(r)) loadBoss();
    if (isBusy(r)) toast(`${f.name} from the next turn.`);
    if (!isBusy(r)) fetchContext(r, { force: true });
    loadCommands(r, { force: true });
  } catch (err) {
    clear();
    toast('Could not switch to the fusion: ' + errorText(err), 'error');
  }
  emit();
}

export function loadAgents(opts) {
  return loadList(state.agents, async () => (await api.agents()).data, { quiet: quietArg(opts) });
}

// agentCatalog reads a ModelCatalog. status comes first: known is the
// list, and an empty list means the agent stated it offers nothing.
// unknown omits data and carries the default and the reason — an empty
// array on that body is not the catalog. A body with no status is the
// same non-answer, except a list that is already present, which is the
// shape this picker showed before status was written.
export function agentCatalog(r) {
  const body = r && typeof r === 'object' ? r : {};
  const d = body.default && typeof body.default === 'object' ? body.default : {};
  const unknown = {
    status: 'ready',
    report: 'unknown',
    list: [],
    error: null,
    reason: typeof body.reason === 'string' ? body.reason : '',
    default: {
      id: typeof d.id === 'string' ? d.id : '',
      by: typeof d.by === 'string' ? d.by : '',
      name: typeof d.name === 'string' ? d.name : '',
    },
  };
  if (body.status === 'unknown') return unknown;
  if (body.status === 'known') {
    return { status: 'ready', report: 'known', list: Array.isArray(body.data) ? body.data : [], error: null };
  }
  if (Array.isArray(body.data) && body.data.length > 0) {
    return { status: 'ready', report: 'known', list: body.data, error: null };
  }
  return unknown;
}

// agentModels loads an agent's model catalog once; the first call may start
// the agent process. force re-asks after an agent changed or failed.
export async function loadAgentModels(agentId, force = false) {
  const cur = state.agentModels[agentId];
  if (cur && !force && cur.status !== 'error') return;
  state.agentModels[agentId] = { status: 'loading', list: cur?.list || [], error: null };
  emit();
  try {
    const r = await api.agentModels(agentId);
    const next = agentCatalog(r);
    // An unchanged catalog keeps its object: a fresh one for the same rows
    // re-renders every picker reading it.
    state.agentModels[agentId] = cur && same(cur, next) ? cur : next;
  } catch (err) {
    const failed = { status: 'error', list: [], error: errorText(err) };
    state.agentModels[agentId] = cur && same(cur, failed) ? cur : failed;
  }
  emit();
}

// upsertUsage keeps the server's reading order: a frame for a known subject
// replaces in place, a new subject appends. The socket frame and a manual
// refresh can carry the same reading; applying it twice is harmless.
export function upsertUsage(reading) {
  if (!reading?.kind || !reading?.id) return;
  const key = `${reading.kind}:${reading.id}`;
  const items = [...(state.usage || [])];
  const at = items.findIndex((x) => `${x.kind}:${x.id}` === key);
  if (at >= 0) items[at] = reading;
  else items.push(reading);
  state.usage = items;
  emit();
}

export async function loadUsage() {
  try {
    const res = await api.usage();
    const readings = res.readings || [];
    if (same(state.usage, readings)) return;
    state.usage = readings;
    emit();
  } catch {
    // Usage rings are advisory. Keep the last good readings and stay quiet.
  }
}

// loadUsageCounts reads how many requests each subject had in the last 7 days,
// which orders the Usage rings. Telemetry calls an API provider's runtime
// "harness"; a reading calls it "provider". A failed read keeps the last counts.
export async function loadUsageCounts() {
  try {
    const res = await api.telemetryUsage({ range: '7d' });
    const counts = {};
    for (const m of res.models || []) {
      const key = `${m.runtime === 'agent' ? 'agent' : 'provider'}:${m.runtimeId}`;
      counts[key] = (counts[key] || 0) + (m.requests || 0);
    }
    if (same(state.usageCounts, counts)) return;
    state.usageCounts = counts;
    emit();
  } catch {
    // The order is advisory: without counts the readings keep their own order.
  }
}

export const usageRefreshing = new Set();

export async function refreshUsage(kind, subjectId) {
  const key = `${kind}:${subjectId}`;
  if (!kind || !subjectId || usageRefreshing.has(key)) return;
  usageRefreshing.add(key);
  emit();
  try {
    upsertUsage(await api.refreshUsage(kind, subjectId));
  } catch (err) {
    if (err?.status === 404) {
      state.usage = (state.usage || []).filter((x) => `${x.kind}:${x.id}` !== key);
    }
    // A failed refresh otherwise keeps the old reading; the server reading
    // carries the error when one was cached, and the next successful frame
    // replaces it.
  } finally {
    usageRefreshing.delete(key);
    emit();
  }
}

async function checkUpdate() {
  // Core and Desktop are separate reads: one failing must not hide the other.
  try {
    const u = await api.update();
    if (!same(state.update, u)) {
      state.update = u;
      emit();
    }
  } catch { /* the About page surfaces errors */ }
  try {
    const d = await api.desktopUpdate();
    if (same(state.desktopUpdate, d)) return;
    state.desktopUpdate = d;
    emit();
  } catch { /* the About page surfaces errors */ }
}

// ---------- room loading ----------

// openRoom makes the room's reads current: the loaders themselves decide
// whether a fetch is owed (fresh, un-staled data skips it), so opening a
// room that is already loaded costs no request at all.
export async function openRoom(id) {
  const r = room(id);
  loadView(r);
  // The command catalog is the room's: another room has another set.
  loadCommands(r);
  // A live turn's record may be behind its stream: the forced read is
  // the confirmation a lost terminal cannot fake.
  if (r.live && !r.live.terminal) { recovery.confirm(r); loadInputs(r); return; }
  await Promise.all([loadInfo(r), loadHistory(r)]);
  if (r.info?.activeTurnId && !r.live) recovery.attach(r, recordTurn(r.info));
  fetchContext(r);
  loadAgentOptions(r);
  // The durable queue needs no local resume: the drain is the server's.
  // This read covers a room whose info was still fresh — the list may be
  // older than the frames that moved the queue while the room was away.
  loadInputs(r);
}

// fresh reports whether a load timestamp is still inside the TTL.
const fresh = (at) => at && Date.now() - at < ROOM_TTL;

// loadInfo reads the room record — deduped (concurrent triggers share
// one fetch) and TTL-gated: a fresh, un-staled read skips the request
// entirely. force and a marked stale both defeat the TTL.
export async function loadInfo(r, { force = false, created = false } = {}) {
  // A read started for a locally admitted first send marks the room's
  // info pending before it flies, so a 404 that lands while the worker
  // is still persisting the record reads as pending, not missing.
  if (created) r.infoPending = true;
  if (r.infoFlight) {
    // A need that lands mid-flight must not be answered by the older
    // data it returns — queue one follow-up behind the running fetch.
    if (force || r.infoStale) r.infoAgain = true;
    return r.infoFlight;
  }
  if (!force && !r.infoStale && fresh(r.infoAt)) return;
  const flight = (async () => {
    let raced = 0;
    do {
      r.infoAgain = false;
      const shown = [r.info, r.infoStatus, r.infoError, r.queueState];
      for (;;) {
        const seen = writes;
        // The pending mark belongs to the request: a read started while the
        // first send's admission was open classifies its 404 as pending even
        // when the answer lands after the terminal already cleared the flag.
        const pending = r.infoPending;
        // The live this read may have to confirm, taken before the request
        // so the answer is judged against the turn it saw.
        const mark = liveMark(r);
        try {
          const info = await api.conversation(r.id);
          // A change applied here while this read was in flight outranks the
          // record it answered with: read again (twice at most, so a stream
          // of changes cannot pin the header).
          if (writes !== seen && raced++ < 2) {
            r.infoAgain = true;
            break;
          }
          if (!sameRecords(info, r.info)) r.info = info;
          r.openingProjectId = undefined;
          // The room's queue depth rides its own record. A read is newer than
          // any frame that arrived before it, so it seeds the line — and a leaf
          // the record omits means the queue is empty, not unknown.
          setQueued(r.id, info.waiting ?? 0);
          // The durable queue's own projection rides the same record; the
          // tray's detailed list is read only for the room on screen.
          noteQueueState(r, info.inputs);
          if (state.route.view === 'chat' && state.route.id === r.id) loadInputs(r);
          syncBlindPoll();
          recovery.sync();
          r.infoStatus = 'ready';
          r.infoError = null;
          r.infoAt = Date.now();
          r.infoStale = false;
          r.infoPending = false;
          // An exact idle answer for a room this tab still streams is a
          // lost terminal: the live copy retires through the history
          // publish — the same seam a settled turn uses — never a
          // synthetic one. A newer answer that is not idle, or a live,
          // seq, or activity version that moved, spends any marker an
          // earlier read left so its history cannot clear what moved.
          const confirmedIdle = info?.id === r.id && !info.activeTurnId && !info.turnActive && inactiveLifecycle(info.lifecycle);
          if (!confirmedIdle || !sameMark(mark, r)) r.reconcileLive = null;
          if (mark.live && sameMark(mark, r) && needsLiveConfirmation(r) && state.rooms[r.id] === r
              && confirmedIdle && writes === seen && !r.infoAgain
              && !(r.reconcileLive && r.histFlight)) {
            r.reconcileLive = mark;
            r.histStale = true;
            void loadHistory(r);
          }
        } catch (err) {
          // turn.opened mints the room before the worker persists it, so
          // reads of a brand-new room can race ahead of that write and
          // answer 404. A read started during the first send's admission
          // treats that 404 as pending, not missing — even when it lands
          // after the terminal cleared the flag — because the record may
          // still be landing; the refresh the terminal queued reads again
          // and is the authoritative one. A read started after the clear,
          // and a room the route opened directly, was already persisted,
          // so its 404 still means gone.
          if (err.status === 404 && !r.info && pending) {
            r.infoStatus = 'loading';
            r.infoError = null;
          } else {
            r.infoStatus = err.status === 404 ? 'notfound' : 'error';
            r.infoError = errorText(err);
          }
        }
        break;
      }
      // A render shows the record, its status, and its error, and nothing else
      // here, so a read that leaves those as they were asks for no render. The
      // queue poll re-reads the open room every few seconds; each emit re-renders
      // the composer and any popover open on it.
      if (r.info !== shown[0] || r.infoStatus !== shown[1] || r.infoError !== shown[2] || r.queueState !== shown[3]) emit();
    } while (r.infoAgain);
  })();
  r.infoFlight = flight;
  try { await flight; } finally { if (r.infoFlight === flight) r.infoFlight = null; }
}

// loadInputs reads the room's open acceptances — the detailed list the
// tray renders behind the queue projection. Only the room on screen pays
// for it, and only while the projection says something waits; an empty
// queue clears the rows without a request. Concurrent triggers share one
// flight, and a trigger that lands mid-flight queues one follow-up — the
// same dedupe the room reads use, because every trigger here wants the
// post-transition list, never the one already in the air.
async function loadInputs(r) {
  const q = inputState(r);
  if (!(q.waiting > 0 || q.held)) {
    if (r.inputItems?.length) { r.inputItems = []; emit(); }
    return;
  }
  if (r.inputFlight) { r.inputAgain = true; return r.inputFlight; }
  const flight = (async () => {
    do {
      r.inputAgain = false;
      try {
        const res = await api.conversationInputs(r.id);
        if (state.rooms[r.id] !== r) return;
        // The queue may have drained while the read was in the air: its rows
        // are retired by then, so the answer is dropped instead of bringing
        // them back. A follow-up trigger queued meanwhile still wins.
        const now = inputState(r);
        if (!(now.waiting > 0 || now.held)) {
          if (r.inputItems?.length) { r.inputItems = []; emit(); }
          continue;
        }
        r.inputItems = Array.isArray(res?.data) ? res.data : [];
        emit();
      } catch { /* the next frame or open reads it again */ }
    } while (r.inputAgain);
  })();
  r.inputFlight = flight;
  try { await flight; } finally { if (r.inputFlight === flight) r.inputFlight = null; }
}

// loadExecSessions reads the room's live agent background sessions — the
// roster the tray renders. Concurrent triggers share one flight and a
// trigger mid-flight queues one follow-up, the same dedupe the room reads
// use; a stale answer for a room no longer open is dropped. A failed read
// keeps the last good list — only a first-read failure leaves status
// 'error' for the tray's retry row.
export async function loadExecSessions(r) {
  if (!r.id) return; // the fresh room has no roster to read
  if (r.execFlight) { r.execAgain = true; return r.execFlight; }
  const flight = (async () => {
    do {
      r.execAgain = false;
      try {
        const res = await api.execSessions(r.id);
        if (state.rooms[r.id] !== r) return;
        const items = Array.isArray(res?.items) ? res.items : [];
        r.execSessions.items = items;
        r.execSessions.status = 'ready';
        r.execSessions.error = '';
        // A session the roster no longer lists takes its pending marks
        // with it — a stop in flight on a gone row has nothing to mark.
        const live = new Set(items.map((x) => String(x.id)));
        for (const k of Object.keys(r.execSessions.stopping)) if (!live.has(k)) delete r.execSessions.stopping[k];
        for (const k of Object.keys(r.execSessions.stopErrors)) if (!live.has(k)) delete r.execSessions.stopErrors[k];
      } catch (err) {
        if (state.rooms[r.id] !== r) return;
        if (!r.execSessions.items.length && r.execSessions.status !== 'ready') {
          r.execSessions.status = 'error';
          r.execSessions.error = errorText(err);
        }
      }
      emit();
    } while (r.execAgain);
  })();
  r.execFlight = flight;
  try { await flight; } finally { if (r.execFlight === flight) r.execFlight = null; }
}

// stopExecSession ends one live session's process tree for the room's
// owner. On success the roster re-reads at once — the row leaves only on
// the server's own answer, never on the click. A refusal keeps the row
// and names the reason beside it; the quiet re-read still retires a
// session that actually ended.
export async function stopExecSession(r, item) {
  const sess = r.execSessions;
  const sid = item?.id;
  if (sid == null || sess.stopping[sid]) return;
  sess.stopping[sid] = true;
  delete sess.stopErrors[sid];
  emit();
  try {
    await api.stopExecSession(r.id, sid);
  } catch (err) {
    delete sess.stopping[sid];
    sess.stopErrors[sid] = errorText(err);
    emit();
    loadExecSessions(r);
    return;
  }
  await loadExecSessions(r);
  delete sess.stopping[sid];
  emit();
}

// stopCommand ends the running command a live tool row shows; the turn goes on
// with what it had printed. The row settles on the server's own result frame,
// never on the click. A command that ended meanwhile is no failure to report.
export async function stopCommand(r, item) {
  if (!r?.id || !item?.callId || item.stopping) return;
  item.stopping = true;
  emit();
  try {
    await api.stopCommand(r.id, item.callId);
  } catch (err) {
    item.stopping = false;
    if (err.status !== 404) toast('Could not stop the command: ' + errorText(err), 'error');
    emit();
  }
}

// DEEP_ROOMS is how many rooms keep more than their newest page; the
// least recently read beyond it is trimmed back to the newest page.
const DEEP_ROOMS = 5;
const deepRooms = []; // room ids, least recent first

// touchDeep keeps the deep-history set bounded: a room read past its
// newest page joins (or moves to the end of) deepRooms, a room back at one
// page leaves, and every room past DEEP_ROOMS sheds its older pages so a
// long session cannot hold every thread's whole history in memory.
function touchDeep(r) {
  const at = deepRooms.indexOf(r.id);
  if (r.messages.length > HISTORY_PAGE) {
    if (at >= 0) deepRooms.splice(at, 1);
    deepRooms.push(r.id);
  } else if (at >= 0) {
    deepRooms.splice(at, 1);
  }
  while (deepRooms.length > DEEP_ROOMS) {
    const id = deepRooms.shift();
    const room = state.rooms[id];
    if (!room) continue;
    const drop = room.messages.length - HISTORY_PAGE;
    if (drop <= 0) continue;
    room.messages = room.messages.slice(drop);
    room.hist.start += drop;
    room.hist.more = room.hist.start > 0;
    room.scrollAnchor = null;
  }
}

export function resetDeepRoomsForTest() { deepRooms.length = 0; }

// overlapMoved reports whether the held range and a fresh page disagree at
// every shared position — the signature of a room emptied and rewritten
// elsewhere (a /clear in another tab, a fusion critic room emptied before
// its next review), where seq positions alone cannot tell old messages
// from new ones: the counters restart, so a rewritten room's page can sit
// inside the held range while naming different messages. A partial
// mismatch is not a rewrite — one stale or phantom held message is the
// splice's job, not a reason to drop the earlier pages.
function overlapMoved(r, page) {
  const first = Math.max(r.hist.start, page.effectiveStart);
  const last = Math.min(r.hist.start + r.messages.length, page.effectiveStart + page.messages.length);
  let shared = 0;
  let moved = true;
  for (let seq = first; seq < last; seq++) {
    shared++;
    if (r.messages[seq - r.hist.start]?.id === page.messages[seq - page.effectiveStart]?.id) moved = false;
  }
  return shared > 0 && moved;
}

// anchorMoved covers the rewrite overlapMoved cannot see: a room cleared
// and regrown so the fresh page starts past the last held position and no
// position is shared. One probe at the last held index decides — a
// different id there means the held range names messages the room no
// longer has. The probe only runs when nothing else already verified that
// position, which takes a page of new messages landing between reads.
async function anchorMoved(r, page) {
  if (!r.messages.length) return false;
  const anchor = r.hist.start + r.messages.length - 1;
  if (anchor >= page.effectiveStart) return false;
  try {
    const probe = await api.messages(r.id, anchor, 1);
    if (state.rooms[r.id] !== r) return true;
    return probe?.messages?.[0]?.id !== r.messages[r.messages.length - 1]?.id;
  } catch { return false; }
}

// loadHistory refreshes the newest page. A room holding only that page is
// replaced outright; a room that already paged deeper keeps its earlier
// pages and merges the tail into them — appending across a small gap, or
// falling back to the replace when the pages cannot be reconciled.
export async function loadHistory(r, { force = false } = {}) {
  if (r.histFlight) {
    // A need that lands mid-flight must not be answered by the older
    // data it returns — queue one follow-up behind the running fetch.
    if (force || r.histStale) r.histAgain = true;
    return r.histFlight;
  }
  if (!force && !r.histStale && fresh(r.histAt)) return;
  const flight = (async () => {
    do {
      r.histAgain = false;
      r.hist.status = r.messages.length ? 'refreshing' : 'loading';
      emit();
      // A settle registered after this fetch started does not apply to it:
      // the page it returns may predate the turn, so only a fetch begun
      // afterwards may retire the live copy.
      const settle = r.settleLive;
      const reconcile = r.reconcileLive;
      try {
        const page = await api.messages(r.id, -HISTORY_PAGE, HISTORY_PAGE);
        if (state.rooms[r.id] !== r) return;
        if (!Array.isArray(page?.messages)) throw new ApiError(0, 'bad_response', 'The server sent a malformed messages page.');
        noteMessages(page.messages);
        if (!r.messages.length) {
          r.messages = page.messages;
          r.hist.start = page.effectiveStart;
        } else {
          // The held pages run hist.start..hist.start+messages.length-1;
          // the fresh page covers effectiveStart..total-1. Overlap splices
          // the page over the held tail, a small gap is filled by one read,
          // and anything else — shrink, overlap before the held range, a
          // room rewritten under the held range, or a gap too wide to
          // bridge — replaces what the room holds.
          const held = r.hist.start + r.messages.length;
          const gap = page.effectiveStart - held;
          let moved = page.total < held || page.effectiveStart < r.hist.start || overlapMoved(r, page);
          let gapPage = null;
          if (!moved && gap > 0 && gap <= 100) {
            try {
              // The read starts one position early, at the held tail's last
              // index: the same answer bridges the gap and verifies the
              // held range was not rewritten under it — a different id
              // there means the splice would keep ghosts.
              gapPage = await api.messages(r.id, held - 1, gap + 1);
            } catch { /* an unreadable gap falls back to the replace below */ }
            if (state.rooms[r.id] !== r) return;
            if (gapPage) {
              noteMessages(gapPage.messages);
              if (gapPage.messages[0]?.id !== r.messages[r.messages.length - 1]?.id) moved = true;
            }
          }
          if (!moved && !gapPage && gap <= 0) moved = await anchorMoved(r, page);
          if (moved || (gap > 0 && !gapPage)) {
            r.messages = page.messages;
            r.hist.start = page.effectiveStart;
            r.scrollAnchor = null;
          } else if (gapPage) {
            r.messages = [...r.messages, ...gapPage.messages.slice(1), ...page.messages];
          } else {
            r.messages = [...r.messages.slice(0, page.effectiveStart - r.hist.start), ...page.messages];
          }
        }
        releaseSteersInHistory(r);
        Object.assign(r.hist, { status: 'ready', error: null, total: page.total, more: r.hist.start > 0 });
        r.histAt = Date.now();
        r.histStale = false;
        touchDeep(r);
        // The page that just landed holds the settled turn, so its live
        // copy retires in this same update — the exact turn only, never a
        // newer one, and never on a read that failed.
        if (settle) {
          if (r.settleLive === settle) r.settleLive = null;
          if (r.live === settle) r.live = null;
        }
        // The same publication retires a live the record called over, only
        // while the mark that read left still holds. A failed read never
        // reaches this, so a lost live is never cleared on a page that did
        // not land.
        if (reconcile && r.reconcileLive === reconcile) {
          r.reconcileLive = null;
          const live = reconcile.live;
          if (sameMark(reconcile, r) && needsLiveConfirmation(r)) {
            r.live = null;
            // The terminal that would have settled its steers was lost too;
            // the page released the ones the turn folded.
            orphanSteers(r, live.turnId);
            loadCommands(r, { force: true });
            // The list row's activeTurnId clears only on a conversations
            // refresh — the same one a received terminal asks for.
            refreshConversationsSoon();
          }
        }
        recovery.sync();
      } catch (err) {
        if (err.status === 404) { r.infoStatus = 'notfound'; r.hist.status = 'ready'; }
        else Object.assign(r.hist, { status: r.messages.length ? 'ready' : 'error', error: errorText(err) });
        if (r.messages.length) toast('Could not refresh history: ' + errorText(err), 'error');
      }
      emit();
    } while (r.histAgain);
    // Cleared here, inside the flight, the moment the loop decides it is
    // done: a need that lands before the caller's finally runs must start
    // a new fetch, not join one that will never iterate again.
    if (r.histFlight === flight) r.histFlight = null;
  })();
  r.histFlight = flight;
  try { await flight; } finally { if (r.histFlight === flight) r.histFlight = null; }
}

export async function loadEarlier(r) {
  if (r.hist.loadingEarlier || r.hist.start <= 0) return;
  r.hist.loadingEarlier = true;
  r.hist.earlierError = null;
  emit();
  try {
    const start = Math.max(0, r.hist.start - HISTORY_PAGE);
    const page = await api.messages(r.id, start, r.hist.start - start);
    const known = new Set(r.messages.map((m) => m.id));
    r.messages = [...page.messages.filter((m) => !known.has(m.id)), ...r.messages];
    noteMessages(page.messages);
    releaseSteersInHistory(r);
    r.hist.start = page.effectiveStart;
    r.hist.more = page.effectiveStart > 0;
    touchDeep(r);
  } catch (err) {
    r.hist.earlierError = errorText(err);
  } finally {
    r.hist.loadingEarlier = false;
    emit();
  }
}

// fetchContext reads the picked model's window and the room's size from the
// server. The size a provider reported for its last request ("live") is the
// truer figure and the stream keeps it current, so a refresh at the end of a
// turn keeps it; only a change to the history itself (a fold) or to the
// model drops it, leaving the server's estimate until the next request. An
// agent keeps its own context and reports it: a room already bound to the
// picked agent asks for that report, and a pick the room has not run yet has
// none to show.
export async function fetchContext(r, { keepLive = false, force = false } = {}) {
  const sel = selection(r);
  const agentRoom = sel.runtime === 'agent' && !!r.id && sel.agentId === r.info?.agentId;
  if ((sel.runtime === 'agent' && !agentRoom) || (!r.id && sel.runtime !== 'agent' && !(sel.providerId && sel.modelId))) { r.ctx = null; emit(); return; }
  if (r.ctxFlight) {
    if (force || r.ctxStale) r.ctxAgain = true;
    return r.ctxFlight;
  }
  if (!force && !r.ctxStale && fresh(r.ctxAt)) return;
  const flight = (async () => {
    do {
      r.ctxAgain = false;
      let changed = false;
      try {
        const next = await api.context(agentRoom ? { conversationId: r.id }
          : { conversationId: r.id, providerId: sel.providerId, modelId: sel.modelId });
        next.live = next.live ?? (keepLive ? r.ctx?.live ?? null : null);
        // The answer that matches what is shown keeps its object: replacing
        // it would re-render every reader for nothing.
        if (!same(r.ctx, next)) { r.ctx = next; changed = true; }
        r.ctxAt = Date.now();
        r.ctxStale = false;
      } catch {
        if (r.ctx !== null) { r.ctx = null; changed = true; }
      }
      if (changed) emit();
    } while (r.ctxAgain);
  })();
  r.ctxFlight = flight;
  try { await flight; } finally { if (r.ctxFlight === flight) r.ctxFlight = null; }
}

// ---------- selection ----------

// selection resolves what the next command runs with: explicit composer
// choice, else the room's binding, else — for a thread not started — the
// owner's default for new threads, else the last model the user picked.
// A studio room does not inherit those agent/harness defaults: its seed or
// binding is the only legitimate source, so an empty seed stays empty and
// the send refuses rather than borrowing a chat model a generation call
// cannot run.
// A choice is either an API provider or an agent; both carry a
// modelId. upstream pins the backend behind an aggregator provider.
const knownKind = (x) => (x?.runtime === 'agent' || x?.runtime === 'harness' || x?.runtime === 'studio' ? x.runtime : '');

// resolveSelection is selection() plus what a first send needs to know: when
// the stale-pick correction replaced the draft's choice, the binding it
// replaced (from) and the binding the turn actually opens with (to). sendNow
// carries the pair on the request so turn.opened can point the minted room's
// inherited sel at the effective binding instead of the dead one.
function resolveSelection(r) {
  // Every live room carries sel; a bare fixture or a half-built record may
  // not, and an absent one reads as no staged pick.
  if (!r.sel) r.sel = {};
  const studio = studioKind(r);
  const p = studio ? {} : state.prefs.lastModel || {};
  // A room carries its own model, effort, and upstream pin: they are stored
  // with it, so they are what the picker shows after a reload or a restart.
  // A pick parked on the record (pending) applies to the next turn — it is
  // stored, so it is the selection the picker shows, ahead of the binding
  // the running turn still uses. The kind is the server's runtime field.
  const pend = r.info?.pending;
  const info = r.info;
  // A room on a combo runs on the combo; the model it names beside it is the
  // member that served last, and effort belongs to each member. Once the
  // combo is deleted, that member is what the room runs on.
  const bound = info?.comboId && !(comboGone(state, info.comboId) && (info.modelId || info.agentId))
    ? { runtime: 'harness', ...boundTo(info), effort: '', upstream: '' }
    : knownKind(info) === 'agent'
    ? { runtime: 'agent', agentId: info.agentId, modelId: info.modelId }
    : knownKind(info) === 'studio'
      ? { runtime: 'studio', providerId: info.providerId, modelId: info.modelId }
      : knownKind(info) === 'harness'
        ? { runtime: 'harness', providerId: info.providerId, modelId: info.modelId, effort: info.effort, upstream: info.upstream }
        : null;
  const parked = knownKind(pend) === 'agent'
    ? { runtime: 'agent', agentId: pend.agentId, modelId: pend.modelId }
    : knownKind(pend) === 'studio'
      ? { runtime: 'studio', providerId: pend.providerId, modelId: pend.modelId }
      : knownKind(pend) === 'harness'
        ? { runtime: 'harness', providerId: pend.providerId, modelId: pend.modelId }
        : null;
  const stored = (parked || bound) && {
    ...(parked || bound),
    effort: pend?.effort ?? (parked || bound).effort,
    upstream: pend?.upstream ?? (parked || bound).upstream,
  };
  const t = !r.id && !studio && state.threadDefault;
  // A threads default naming a fusion binds the fresh room to the fusion's
  // lead when this client knows it. One it cannot see — the catalog still
  // loading, a failed read, or a fusion deleted since — invents no runtime:
  // the direct settings and the browser's last pick stay the fallback, and
  // the room still carries the id so the server decides what it becomes on
  // the first send.
  const tf = t?.fusion ? state.fusions.items.find((x) => x.id === t.fusion) : null;
  // The threads default is a settings binding, constructed from the settings
  // fields. A room's kind is never read off an identifier.
  const fallback = tf ? fusionLead(tf)
    : t?.agent ? { runtime: 'agent', agentId: t.agent, modelId: t.model }
    : t?.provider && t?.model ? { runtime: 'harness', providerId: t.provider, modelId: t.model, effort: t.effort || 'default' } : null;
  const picked = knownKind(r.sel) ? r.sel : null;
  // The heartbeat's room takes its model from NusaBoss, never from what this
  // browser picked last: showing that would name a model no check runs on.
  let base = picked || stored || fallback || (knownKind(p) && !info?.watchOf ? p : {});
  // A fresh draft's pick — its own sel or the browser's last model — can
  // name a provider or model the catalog no longer holds, and it outranks
  // the configured New threads default. Once the catalog has answered, a
  // stale harness choice is ignored: an explicit provider+model default
  // takes over while its own pair is live, else the draft shows no model
  // and the send refuses rather than carrying dead ids. A fusion on the
  // draft or in the default keeps its own resolution, and a started
  // thread keeps its binding — the server owns its fallback.
  const catalogLive = (providerId, modelId) => {
    if (providerId === COMBO_PROVIDER) return !comboGone(state, modelId);
    const prov = (state.providers.items || []).find((x) => x.id === providerId);
    return !!prov && (prov.models || []).some((m) => m.id === modelId);
  };
  const providerDefault = t?.provider && t?.model
    ? { runtime: 'harness', providerId: t.provider, modelId: t.model, effort: t.effort || 'default' } : null;
  const stalePick = !r.id && !studio && state.providers.status === 'ready'
    && !r.sel.fusionId && !t?.fusion
    && base.runtime === 'harness' && !catalogLive(base.providerId, base.modelId);
  const staleFrom = stalePick ? {
    runtime: base.runtime,
    agentId: base.agentId,
    providerId: base.providerId,
    modelId: base.modelId,
    effort: base.effort,
    upstream: base.upstream,
  } : null;
  if (stalePick) {
    base = providerDefault && catalogLive(providerDefault.providerId, providerDefault.modelId) ? providerDefault : {};
  }
  const agent = base.runtime === 'agent';
  // The fusion the room leads, resolved the same way the sel below reads
  // it — a pick in flight, a parked one, the room's own, the threads
  // default's — so the here-only rule sees the same fusion the picker does.
  const fusionId = r.sel.fusionId ?? pend?.fusionId ?? info?.fusionId ?? (!r.id && t?.fusion ? t.fusion : '');
  const selFusion = fusionId ? state.fusions.items.find((x) => x.id === fusionId) : null;
  // hereOnly marks the threads that can only ever run on this computer: a
  // studio, an agent — picked directly or carried by the fusion — a
  // sandboxed room, and NusaBoss's; a project thread runs here or in a
  // container, never on an SSH machine. A staged machine pick on one
  // resolves to the room's own place instead, staying staged for the pick
  // that can use it again; a staged "This computer" and a staged workspace
  // without a staged ssh are honoured as ever.
  const hereOnly = studio || agent || fusionHasAgent(selFusion)
    || !!info?.sandboxed
    || isBossRoom({ id: r.id, ...(info || {}) });
  const inProject = r.id ? !!info?.projectId : !!state.newProjectId;
  const stagedAway = (hereOnly && offComputer(r.sel.environment)) || (inProject && r.sel.environment === 'ssh');
  const sel = {
    runtime: agent ? 'agent' : base.runtime === 'harness' ? 'harness' : base.runtime === 'studio' ? 'studio' : '',
    agentId: agent ? (base.agentId || '') : '',
    providerId: agent ? '' : (base.providerId || ''),
    modelId: base.modelId || '',
    effort: stalePick ? (base.effort || 'default') : r.sel.effort ?? (stored ? stored.effort || 'default' : fallback ? (fallback.effort || 'default') : p.effort) ?? 'default',
    upstream: stalePick ? '' : r.sel.upstream ?? (stored ? stored.upstream || '' : fallback ? '' : p.upstream) ?? '',
    workspace: stagedAway ? (r.info?.workspace ?? '') : (r.sel.workspace ?? r.info?.workspace ?? ''),
    // Where the next turn runs: a staged pick, else the room's binding.
    // 'local' when nothing named an environment — the server's default.
    environment: stagedAway ? (r.info?.environment ?? 'local') : (r.sel.environment ?? r.info?.environment ?? 'local'),
    environmentTargetId: stagedAway ? (r.info?.environmentTargetId ?? '') : (r.sel.environmentTargetId ?? r.info?.environmentTargetId ?? ''),
    // The persona: a switch in flight, else one parked for the next turn,
    // else the room's own; a thread not started yet takes the last one the
    // owner picked.
    personaId: r.sel.personaId ?? pend?.personaId ?? info?.personaId ?? (r.id ? 'default' : state.prefs.lastPersona || 'default'),
    // The fusion the room leads: a pick in flight, else one parked for the
    // next turn ("" there means leaving it), else the room's own — and for a
    // thread not started yet, the threads default's fusion, which the
    // server resolves authoritatively on the first send.
    fusionId,
    hereOnly,
  };
  return {
    sel,
    reconcile: staleFrom ? {
      from: staleFrom,
      to: {
        runtime: sel.runtime,
        agentId: sel.agentId,
        providerId: sel.providerId,
        modelId: sel.modelId,
        effort: sel.effort,
        upstream: sel.upstream,
      },
    } : null,
  };
}

export function selection(r) {
  return resolveSelection(r).sel;
}

// studioModel resolves the provider catalog entry the studio selection names.
export function studioModel(r) {
  const sel = selection(r);
  return state.providers.items.find((p) => p.id === sel.providerId)?.models.find((m) => m.id === sel.modelId) || null;
}

const cloneMediaOptions = (mo) => JSON.parse(JSON.stringify({
  endpoint: mo?.endpoint || '',
  options: mo?.options || {},
  providerOptions: mo?.providerOptions || {},
}));

// studioOptions is the room's current capability-checked options. A model
// change starts from that model's saved options; only while the selected
// model is still the room's own do the room options win.
export function studioOptions(r) {
  if (r.sel.studioOptions !== undefined) return cloneMediaOptions(r.sel.studioOptions);
  const sel = selection(r);
  const info = r.info;
  if (info?.runtime === 'studio' && info.providerId === sel.providerId && info.modelId === sel.modelId) return cloneMediaOptions(info.studioOptions);
  return cloneMediaOptions(studioModel(r)?.mediaOptions);
}

// studioEvidence is the selected model/endpoint's Studio report plus the
// catalog input modality list. The read keeps the entry's last good answer
// through a revalidation or a failed refresh — evidence the owner saw does
// not flash unknown mid-session — while a selection the cache has never
// answered leaves the report fields absent: unknown evidence, never a
// positive claim. An endpoint change keys a different read and cannot
// inherit stale evidence.
export function studioEvidence(r) {
  const kind = studioKind(r);
  if (!kind) return null;
  const sel = selection(r);
  const entry = peekStudioCaps(sel.providerId, sel.modelId, studioOptions(r).endpoint || '');
  const report = entry?.caps?.studio || null;
  return {
    kind,
    inputs: studioModel(r)?.inputModalities || [],
    parameters: report?.parameters,
    references: report?.references,
  };
}

// studioIntakeState is the state object every reference drop/pick/upload
// passes to intakeFor: the ordered files already in the draft plus the same
// evidence send gating later reads.
export function studioIntakeState(r, files = r.files || []) {
  const evidence = studioEvidence(r) || {};
  return { files, inputs: evidence.inputs || [], references: evidence.references };
}

// studioSendBlock is the local positive-evidence refusal for a studio send
// or regeneration: blocked parameters first, then blocked references in the
// exact order the wire would carry them. Unknown state never appears here;
// it warns beside the staged value but remains sendable, with the server as
// final validator.
export function studioSendBlock(r, files = []) {
  const evidence = studioEvidence(r);
  if (!evidence) return '';
  const lines = [];
  const params = classifyStudioParams(studioParams(r), evidence.parameters, evidence.kind).blocked;
  const paramText = studioParamNoticeText('blocked', params);
  if (paramText) lines.push(paramText);
  const references = classifyStudioReferences(evidence.kind, files, evidence);
  for (const line of studioReferenceNoticeLines(references)) if (line.type === 'blocked') lines.push(line.text);
  return lines.join(' ');
}

// studioParams is the room's current call-owned request fields. They are not
// reseeded by a model change; zero/absent values mean the model's defaults.
export function studioParams(r) {
  const p = r.sel.studioParams !== undefined ? r.sel.studioParams : r.info?.studioParams || {};
  return {
    aspectRatio: p.aspectRatio || '', size: p.size || '', resolution: p.resolution || '',
    count: Number.isInteger(p.count) ? p.count : 0,
    duration: Number.isInteger(p.duration) ? p.duration : 0,
    generateAudio: typeof p.generateAudio === 'boolean' ? p.generateAudio : null,
  };
}

// studioByName orders catalog entries for studio surfaces — the seed's
// fallback and the generation panel's model list — by display name, then
// id, so neither ever depends on the order the catalog happened to send.
export const studioByName = (a, b) => {
  const an = String(a?.name || a?.id || '').toLowerCase();
  const bn = String(b?.name || b?.id || '').toLowerCase();
  return an.localeCompare(bn) || String(a?.id || '').localeCompare(String(b?.id || ''));
};

// studioSeed resolves the model a studio room of `kind` runs. The role
// assigned in Settings → Models is always resolved first — matched by
// exact provider and model id, and only when the catalog entry positively
// serves the kind (studioModelServes: a declared modelType decides, an
// undeclared one needs declared output modalities) — so role reports its
// own outcome even when it does not win the seed. An existing studio room
// of that kind then keeps the model it is bound to; anything else — a
// fresh room's mode pill above all — takes the role's pick. A role that
// is unset, broken, or no longer resolves falls back to the first catalog
// model that serves the kind in studioByName order, skipping broken
// providers — never an untyped model guessed to be a media one.
export function studioSeed(r, kind) {
  const providers = state.providers.items || [];
  const role = state.modelRoles?.[kind] || null;
  const seed = {
    providerId: '', modelId: '', model: null,
    role: {
      assigned: !!(role && (role.provider || role.model)),
      providerId: role?.provider || '', modelId: role?.model || '',
      provider: null, model: null, problem: '', resolved: false,
    },
  };
  if (seed.role.assigned) {
    const provider = providers.find((p) => p.id === role.provider) || null;
    seed.role.provider = provider;
    const model = provider ? (provider.models || []).find((m) => m.id === role.model) || null : null;
    seed.role.model = model;
    if (!provider) seed.role.problem = 'missing_provider';
    else if (!model) seed.role.problem = 'missing_model';
    else if (provider.broken) seed.role.problem = 'broken_provider';
    else if (!studioModelServes(model, kind)) seed.role.problem = 'wrong_type';
    else seed.role.resolved = true;
  }
  const info = r?.info;
  if (r?.id && info?.runtime === 'studio' && info.studio === kind && info.providerId && info.modelId) {
    const p = providers.find((x) => x.id === info.providerId);
    const m = p && (p.models || []).find((x) => x.id === info.modelId);
    if (p && m) { seed.providerId = p.id; seed.modelId = m.id; seed.model = m; return seed; }
  }
  if (seed.role.resolved) {
    seed.providerId = seed.role.provider.id;
    seed.modelId = seed.role.model.id;
    seed.model = seed.role.model;
    return seed;
  }
  for (const p of [...providers].sort(studioByName)) {
    if (p.broken) continue;
    const m = (p.models || []).filter((x) => studioModelServes(x, kind)).sort(studioByName)[0];
    if (m) { seed.providerId = p.id; seed.modelId = m.id; seed.model = m; break; }
  }
  return seed;
}

// AGENT_DRAFT_KEYS are the selection fields an agent draft owns. Entering
// Studio on a fresh room snapshots them so leaving Studio restores the
// pick the owner had staged — the studio seed must not eat it.
// workspace, studioOptions, studioParams, draft text, quotes, references,
// and files are not part of the snapshot.
const AGENT_DRAFT_KEYS = ['runtime', 'agentId', 'providerId', 'modelId', 'effort', 'upstream', 'fusionId', 'personaId', 'agentOptions'];

// setStudioMode switches the fresh room's medium and seeds its model from
// studioSeed: the Settings role first, a deterministic catalog fallback
// when the role is unset or no longer resolves. Params survive a mode
// switch; options follow the chosen model. On a fresh room the agent
// pick staged before Studio is kept and restored on the way back.
export function setStudioMode(r, kind) {
  kind = ['image', 'video', 'speech', 'music'].includes(kind) ? kind : '';
  const fresh = !r.id;
  const prevKind = studioKind(r);
  r.studio = kind;
  // The Studio entry reopens on the task the room last ran: leaving Studio
  // for the Agent path is not a reason to forget which task the owner was
  // composing.
  if (kind) r.studioLastKind = kind;
  if (!kind) {
    if (fresh && prevKind && r.agentDraftSel) {
      // Leaving Studio restores the agent pick it replaced: every draft
      // key clears through one patch, then the snapshot's own values go
      // back through the ordinary selection path.
      const draft = r.agentDraftSel;
      delete r.agentDraftSel;
      const clear = { studioOptions: undefined };
      for (const k of AGENT_DRAFT_KEYS) clear[k] = undefined;
      setSelection(r, clear);
      setSelection(r, draft);
    } else {
      r.sel = { ...r.sel, runtime: undefined, agentId: undefined, providerId: undefined, modelId: undefined, studioOptions: undefined };
      emit();
    }
    return;
  }
  if (fresh && !prevKind) {
    const draft = {};
    for (const k of AGENT_DRAFT_KEYS) if (r.sel[k] !== undefined) draft[k] = r.sel[k];
    r.agentDraftSel = draft;
  }
  const seed = studioSeed(r, kind);
  setSelection(r, {
    runtime: seed.providerId && seed.modelId ? 'studio' : '', agentId: '', providerId: seed.providerId, modelId: seed.modelId,
    effort: 'default', upstream: '', fusionId: '', personaId: 'default',
    studioOptions: cloneMediaOptions(seed.model?.mediaOptions),
  });
}

// setStudioKindDraft decides what a fresh room's draft keeps when its
// medium changes: a file gathered under one medium's rules is not a
// reference of another — a PDF attached in the agent draft is not an
// image studio's reference, and a video's first frame is not an image
// studio's Reference 1 — so every non-pick file leaves on any kind
// change, to or from a studio, and the caller says so. Marks stay: they
// annotate the page, not the medium. A room that has already been sent
// keeps its draft. prevKind and nextKind are the kind before and after
// the change ('image' | 'video' | 'speech' | 'music' | '', empty for Agent); the
// toast names where the files came from. Returns the toast text, or null
// when nothing was cleared.
const STUDIO_KIND_NAMES = { image: 'Image', video: 'Video', speech: 'Speech', music: 'Music' };
export function setStudioKindDraft(r, prevKind, nextKind) {
  if (!r || r.id) return null;
  const prev = STUDIO_KIND_NAMES[prevKind] ? prevKind : '';
  const next = STUDIO_KIND_NAMES[nextKind] ? nextKind : '';
  if (prev === next) return null;
  const drop = (r.files || []).filter((f) => !f.pickId);
  if (!drop.length) return null;
  for (const f of drop) { f.abort?.(); if (f.preview) URL.revokeObjectURL(f.preview); }
  r.files = r.files.filter((f) => f.pickId);
  emit();
  return prev
    ? `References from the ${STUDIO_KIND_NAMES[prev]} studio were cleared.`
    : 'Files from the Agent draft were cleared.';
}

// STUDIO_TASKS is the fixed creation-task order inside Studio — the order
// the task choices render and the order the Studio entry walks for its
// first available task.
export const STUDIO_TASKS = ['image', 'video', 'speech', 'music'];

// studioEntryKind names the task the Studio entry opens on: the one this
// room last ran, else the first whose seed resolves a usable model, else
// the first task — an empty catalog still lands inside Studio, where the
// task's unavailable state explains itself, rather than refusing the entry.
export function studioEntryKind(r) {
  if (STUDIO_TASKS.includes(r.studioLastKind)) return r.studioLastKind;
  for (const kind of STUDIO_TASKS) if (studioSeed(r, kind).model) return kind;
  return 'image';
}

// studioTaskState is the Studio entry's read of one creation task: which
// model serves it and whether generation can start, derived from declared
// capability data alone — the role/catalog seed resolution, never a name.
// The active task reads the room's effective selection, because a manual
// pick is what a send would carry; every other task previews the seed it
// would switch to. checking holds while the first catalog read is in
// flight so tasks never flash unavailable before evidence exists.
export function studioTaskState(r, kind) {
  const items = state.providers.items || [];
  const checking = state.providers.status === 'loading' && !items.length;
  if (studioKind(r) === kind) {
    const sel = selection(r);
    const provider = items.find((p) => p.id === sel.providerId) || null;
    const model = provider ? (provider.models || []).find((m) => m.id === sel.modelId) || null : null;
    return {
      kind, active: true, checking,
      available: !!(sel.providerId && sel.modelId),
      provider, model, providerId: sel.providerId, modelId: sel.modelId,
      roleProblem: '',
    };
  }
  const seed = studioSeed(r, kind);
  return {
    kind, active: false, checking,
    available: !!seed.model,
    provider: seed.model ? items.find((p) => p.id === seed.providerId) || null : null,
    model: seed.model, providerId: seed.providerId, modelId: seed.modelId,
    roleProblem: seed.role.assigned && !seed.role.resolved ? seed.role.problem : '',
  };
}

// studioSeedMissing reports the one seed state the Studio entry's own
// linked notice explains — a fresh studio room still on its seed, with no
// model the seed or a manual pick could name — so the composer does not
// repeat the same sentence without the link. Every other seed notice
// (a broken role with a working fallback) stays the composer's line.
export function studioSeedMissing(room) {
  const kind = studioKind(room);
  if (!kind || room.id) return false;
  const seed = studioSeed(room, kind);
  if (seed.model) return false;
  const sel = room.sel || {};
  if ((sel.providerId || '') !== seed.providerId || (sel.modelId || '') !== seed.modelId) return false;
  const cur = selection(room);
  return !(cur.providerId && cur.modelId);
}

// setStudioModel is the one writer for an explicit studio model pick: the
// binding and, when the pick actually moves onto that binding, the new
// model's own media options ride one patch, so a stale endpoint or option
// set can never leak onto a model it was not saved for — while re-picking
// the model already selected keeps the options the owner edited.
export function setStudioModel(r, providerId, modelId) {
  const p = (state.providers.items || []).find((x) => x.id === providerId);
  const model = p && (p.models || []).find((m) => m.id === modelId);
  if (!p || !model) return false;
  const cur = selection(r);
  const moving = cur.runtime !== 'studio' || cur.providerId !== providerId || cur.modelId !== modelId;
  setSelection(r, {
    runtime: 'studio', agentId: '', providerId, modelId,
    effort: 'default', upstream: '', fusionId: '',
    ...(moving ? { studioOptions: cloneMediaOptions(model.mediaOptions) } : {}),
  });
  return true;
}

// studioSeedNotice is the composer line for a fresh studio room whose
// Settings role cannot be resolved: the seed fell back to another model (or
// found none), and the owner learns it before generating, not after. It
// belongs to the seed alone — the moment the staged pick moves off it, a
// manual model choice included, the line is gone.
export function studioSeedNotice(room) {
  const kind = studioKind(room);
  if (!room || room.id || !kind) return '';
  const seed = studioSeed(room, kind);
  const role = seed.role;
  const sel = room.sel || {};
  if ((sel.providerId || '') !== seed.providerId || (sel.modelId || '') !== seed.modelId) return '';
  const title = kind === 'image' ? 'Image' : kind === 'video' ? 'Video' : kind === 'music' ? 'Music' : 'Speech';
  if (!role.assigned) {
    return seed.model ? '' : `No ${kind} model is available. Configure one in Settings → Models.`;
  }
  if (role.resolved) return '';
  const providerName = role.provider ? role.provider.name || role.provider.id : role.providerId;
  const modelName = role.model ? role.model.name || role.model.id : role.modelId;
  const pointed = modelName ? `${providerName} / ${modelName}` : providerName;
  const problem = role.problem === 'wrong_type'
    ? `is not ${kind === 'image' ? 'an image' : `a ${kind}`} model`
    : role.problem === 'broken_provider'
      ? 'is unavailable because the provider is broken'
      : 'is no longer in the catalog';
  const tail = seed.model
    ? ` This thread will use ${seed.model.name || seed.modelId} unless you choose another model.`
    : ` No fallback ${kind} model is available. Configure one in Settings → Models.`;
  return `Settings → Models → ${title} points at ${pointed}, which ${problem}.${tail}`;
}

export function setSelection(r, patch, opts) {
  // A pick that touches the binding supersedes a missing-agent card: the
  // owner has just chosen the agent the room will run (B-144). Any other
  // failure card stays until its own Retry or Dismiss.
  if (patch.runtime !== undefined || patch.agentId !== undefined || patch.providerId !== undefined || patch.modelId !== undefined) {
    if (r.failed?.code === 'agent_unavailable') r.failed = null;
  }
  // The owner's own pick is the later word over a persona's parked
  // selection: touching the binding spends it. A persona's own bind and
  // restore pass opts.persona and keep it; effort alone never spends it.
  if (!r.id && !opts?.persona && r.personaDraft
    && (patch.runtime !== undefined || patch.agentId !== undefined || patch.providerId !== undefined || patch.modelId !== undefined || patch.fusionId !== undefined)) {
    delete r.personaDraft;
  }
  // The agent the room runs with now, through the whole fallback chain —
  // not r.sel.agentId: persistSelection clears r.sel once the server echoes
  // the pick back, so reading it here would reset the options on every
  // pick, even inside the agent the room is already bound to.
  const before = selection(r);
  const prevAgent = before.agentId;
  const prevModelBase = modelRowId(before.modelId);
  r.sel = { ...r.sel, ...patch };
  // A plain model pick leaves the fusion; the server drops it with the same
  // write, so the staged value only keeps the picker honest meanwhile.
  if (patch.fusionId === undefined && (patch.runtime !== undefined || patch.agentId !== undefined || patch.providerId !== undefined || patch.modelId !== undefined)) {
    r.sel = { ...r.sel, fusionId: '' };
  }
  // A studio model owns another endpoint and another set of capability
  // options: a model change reseeds them unless this same pick carried an
  // explicit replacement. Params deliberately survive.
  if (studioKind(r) && patch.studioOptions === undefined
    && (patch.providerId !== undefined || patch.modelId !== undefined)
    && (before.providerId !== selection(r).providerId || before.modelId !== selection(r).modelId)) {
    r.sel = { ...r.sel, studioOptions: cloneMediaOptions(studioModel(r)?.mediaOptions) };
  }
  // A different agent has different options; a choice staged for the last
  // one must not follow it.
  if (patch.agentId !== undefined && patch.agentId !== prevAgent && !patch.agentOptions) {
    r.sel = { ...r.sel, agentOptions: undefined };
    // Another agent offers another list: the room's copy is read again, and
    // until it is, nothing of the last agent's is shown.
    r.agentOptions = { status: 'idle', list: [], error: null, at: 0, key: '', failures: 0, toastId: null };
    loadAgentOptions(r, { force: true });
  }
  // A different model base offers a different option list. Drop the last
  // model's staged picks unless this same patch carried replacements, and
  // clear the previous rows at once so they cannot be read as this model's.
  let reloadModelOptions = false;
  if (patch.modelId !== undefined && modelRowId(selection(r).modelId) !== prevModelBase) {
    const now = selection(r);
    if (now.runtime === 'agent' && now.agentId) {
      if (!patch.agentOptions) r.sel = { ...r.sel, agentOptions: undefined };
      r.agentOptions = { status: 'idle', list: [], error: null, at: 0, key: '', failures: 0, toastId: null };
      reloadModelOptions = true;
    }
  }
  if (patch.runtime !== undefined || patch.providerId !== undefined || patch.agentId !== undefined || patch.modelId !== undefined || patch.effort !== undefined || patch.upstream !== undefined) {
    const s = selection(r);
    // A persona's bind and restore are suggestions, not the owner's pick —
    // neither becomes the model a new thread starts on.
    if (!studioKind(r) && !opts?.persona) {
      state.prefs = { ...state.prefs, lastModel: { runtime: s.runtime, agentId: s.agentId, providerId: s.providerId, modelId: s.modelId, effort: s.effort, upstream: s.upstream } };
      try { localStorage.setItem('nusashell.prefs', JSON.stringify(state.prefs)); } catch { /* ignore */ }
    }
    // A turn that is running is not changed by this, and the meter still
    // describes the model that is actually running — it refreshes when the
    // turn settles. The bind itself is sent now: the room stores the pick
    // and applies it to the next turn, so a pick left in this tab's memory
    // cannot die with the tab.
    if (!isBusy(r)) fetchContext(r, { force: true });
    // The room keeps what the picker shows (its model, effort, and
    // upstream pin), so a turn started anywhere runs it and a reload shows
    // it. A change to the effort alone leaves the model binding alone.
    const saved = persistSelection(r, s, patch.providerId !== undefined || patch.agentId !== undefined || patch.modelId !== undefined);
    // The slash catalog is the room's binding. Read it after that bind
    // lands, so the menu is the list the server answers for the new
    // runtime and not the one from before the switch. Effort and the
    // upstream pin do not change which commands the room offers.
    if (r.id && (patch.runtime !== undefined || patch.agentId !== undefined || patch.providerId !== undefined || patch.modelId !== undefined)) {
      void saved.then(() => loadCommands(r, { force: true }));
    }
    // The room's option list is read for the model the server stores. Wait
    // until that bind lands; a thread with no id has nothing to persist.
    if (reloadModelOptions) {
      if (r.id) void saved.then(() => loadAgentOptions(r, { force: true }));
      else loadAgentOptions(r, { force: true });
    }
  } else if (reloadModelOptions) {
    loadAgentOptions(r, { force: true });
  }
  emit();
}

// ---------- agent session options ----------
//
// One list per room, one loader, one writer. The composer's chip and the
// picker's Session Mode read this and nothing else: a second copy is what made
// the two disagree — each kept the answer it happened to have.

// agentOptionsKey names what a room's list is read from: the room when it
// exists, else the agent standing in for a thread that does not exist yet.
// The model base is part of the key because each model offers its own list.
const agentOptionsKey = (r) => {
  const s = selection(r);
  const modelBase = modelRowId(s.modelId);
  return r.id ? `c:${r.id}:${modelBase}` : s.runtime === 'agent' && s.agentId ? `a:${s.agentId}:${modelBase}` : '';
};

// agentOptionMap reads a pick list in either wire form — the ordered
// [{id, value}] array the server writes now, or the {id: value} object older
// records and this tab's own staging carry — into the map the controls index
// by option id.
export function agentOptionMap(v) {
  const out = {};
  if (Array.isArray(v)) {
    for (const p of v) if (p && p.id != null) out[p.id] = p.value;
  } else if (v && typeof v === 'object') Object.assign(out, v);
  return out;
}

// agentOptionList writes a pick map in the wire's ordered form: the picks the
// offered list names come in that list's order — the order the picker draws —
// then any the list did not name, in the map's own order.
export function agentOptionList(picks, order = []) {
  const m = agentOptionMap(picks);
  const seen = new Set();
  const out = [];
  for (const id of order) if (id in m && !seen.has(id)) { seen.add(id); out.push({ id, value: m[id] }); }
  for (const id of Object.keys(m)) if (!seen.has(id)) out.push({ id, value: m[id] });
  return out;
}

// inlineOptions counts, per room, the panels now showing that room's options
// inline. The notice mounts only while its panel is open, and says so here.
const inlineOptions = new Map();

// showOptionsInline records that a panel showing the room's options opened
// (true) or closed (false). An outage toast still up comes down when one opens:
// the panel says the same, where the owner is looking.
export function showOptionsInline(r, shown) {
  const n = (inlineOptions.get(r.id) || 0) + (shown ? 1 : -1);
  if (n > 0) inlineOptions.set(r.id, n); else inlineOptions.delete(r.id);
  const o = r.agentOptions;
  if (shown && o.toastId != null) { dismissToast(o.toastId); o.toastId = null; }
}

// optionsShownInline is the one answer to whether the owner already sees this
// room's options outage inline. Every decision to toast about it asks here.
export const optionsShownInline = (r) => inlineOptions.has(r.id);

// loadAgentOptions reads the list the room shows. Deduped (one fetch in
// flight, a need that lands mid-flight queues one follow-up) and TTL-gated, so
// a frame, a component mounting, and a turn ending collapse into one read.
// One outage is one notice: the first failed read toasts, and reads that fail
// again while it stands add none, because the panel says so inline until a read
// succeeds. A caller that announces its own failure passes silent.
export async function loadAgentOptions(r, { force = false, silent = false } = {}) {
  const o = r.agentOptions;
  const key = agentOptionsKey(r);
  if (!key) { o.status = 'idle'; o.list = []; return; }
  if (o.flight) {
    if (force) o.again = true;
    if (silent) o.silent = true;
    return o.flight;
  }
  // A list read for another agent says nothing about this one.
  if (o.key && o.key !== key) Object.assign(o, { status: 'idle', list: [], error: null, at: 0, failures: 0, key });
  if (!force && o.key === key && fresh(o.at)) return;
  o.silent = silent;
  const flight = (async () => {
    do {
      o.again = false;
      if (o.status !== 'ready') { o.status = 'loading'; emit(); }
      try {
        const agentId = selection(r).agentId;
        const res = r.id ? await api.agentOptions(r.id) : await api.agentOptionsFor(agentId, selection(r).modelId);
        // report carries the wire status: 'ready' is the agent's definitive
        // answer (an empty list then means it truly offers no options), while
        // 'empty' is transient — the agent has nothing right now and a later
        // read may fill the list without anything changing.
        Object.assign(o, { status: 'ready', list: res.data || [], report: res.status === 'empty' ? 'empty' : 'ready', error: null, at: Date.now(), key, failures: 0 });
        rememberOptionCatalog(agentId, o.list);
      } catch (e) {
        // An error already standing means the outage was announced; this read
        // only repeats it, and the count in the notice grows. The attempt counts
        // for the TTL too, so the next control to mount does not ask the agent
        // again straight away.
        const starts = !o.error;
        Object.assign(o, { status: o.list.length ? 'ready' : 'error', error: errorText(e), at: Date.now(), key, failures: o.failures + 1 });
        // The outage is announced once, where the owner looks: a toast only when
        // no panel already shows it inline.
        // A missing stored agent is the agent-gone card's to say: a second
        // generic toast beside it would announce the same loss in other words.
        const agentGone = r.failed?.code === 'agent_unavailable' || r.info?.bindingStatus === 'missing_agent';
        if (starts && o.list.length && !o.silent && !optionsShownInline(r) && !agentGone) o.toastId = toast('Could not refresh agent options: ' + errorText(e), 'error');
      }
      emit();
    } while (o.again);
  })();
  o.flight = flight;
  try { await flight; } finally { if (o.flight === flight) o.flight = null; }
}

// agentChipVisible answers whether the composer's options chip shows: it
// hides only when the agent's definitive answer is an empty list — nothing a
// click could change. A transient empty (report 'empty') stays visible,
// because there is something to act on: the refresh.
export const agentChipVisible = (o) => !(o?.status === 'ready' && !o?.list?.length && o?.report !== 'empty');

// sessionOptionValue is what both controls read: the room's stored pick, or —
// for a thread that does not exist yet — the one staged for it. A pick parked
// on the record (pending.options) applies to the next turn — it is stored, so
// it is the value the controls show, ahead of the session's running one.
export function sessionOptionValue(r, o) {
  const staged = agentOptionMap(r.sel.agentOptions);
  const pend = agentOptionMap(r.info?.pending?.options);
  return staged[o.id] ?? pend[o.id] ?? o.current ?? '';
}

// sessionModeName is the word the composer chip shows: the name of the value
// the room stored, read from the same list the picker draws, so the two cannot
// name different modes.
export function sessionModeName(r) {
  const mode = r.agentOptions.list.find((o) => o.category === 'mode');
  if (!mode) return '';
  return (mode.choices || []).find((c) => c.value === sessionOptionValue(r, mode))?.name || '';
}

// setSessionOption is the only writer. A pick for a room is stored on the
// server, and the answer (the whole list) becomes what both controls show; a
// pick for a thread that does not exist yet is staged on its selection and
// rides the first turn. Nothing is ever shown as chosen before the server says
// it is.
export async function setSessionOption(r, optionId, value) {
  const o = r.agentOptions;
  const option = o.list.find((x) => x.id === optionId);
  if (!option) return 'missing';
  if (!r.id) {
    setSelection(r, { agentOptions: { ...agentOptionMap(r.sel.agentOptions), [optionId]: value } });
    return 'staged';
  }
  try {
    const res = await api.setAgentOption(r.id, optionId, value);
    Object.assign(o, { status: 'ready', list: res.data || [], report: res.status === 'empty' ? 'empty' : 'ready', error: null, at: Date.now(), key: agentOptionsKey(r), failures: 0 });
    // A pick taken while the room was busy waits in the record's pending:
    // pull it so the controls name the stored value, not the running one.
    loadInfo(r, { force: true }).catch(() => { /* the next read shows it */ });
    emit();
    return 'saved';
  } catch (e) {
    // The stored value is the only one the controls may show: read it again
    // and keep that. A refusal says why once; a write whose fate is unknown
    // says it could not be confirmed and is not retried. The read is silent:
    // this pick's notice is the one the owner gets.
    const refused = typeof e?.status === 'number' && e.status >= 400 && e.status < 500;
    toast(refused
      ? `Could not set ${option.name}: ${errorText(e)}`
      : `Could not confirm ${option.name} — the room's options were read again.`, 'error');
    await loadAgentOptions(r, { force: true, silent: true }).catch(() => { /* the next read shows it */ });
    return refused ? 'refused' : 'unknown';
  }
}

// writes counts the record changes this tab applied. The list and the room
// record are read by pulls (activity storms, reconnects, a paging reader), and
// a pull that started before a change answers with the state before it: the
// count lets the reader tell that answer apart and read again instead of
// putting the old title, pin, or project back over what the owner just did.
let writes = 0;

// recordKey is what a pulled record says about a room, as one comparable
// string: the fields a row and a header show. A pull that answers with the
// same key changed nothing, so nothing is written — replacing the row object
// would re-render the list (and the header) for the same values, which is
// what a stream of refreshes does all day. A different key is a change, and
// the record is applied.
const RECORD_FIELDS = ['title', 'projectId', 'pinned', 'resident', 'memoryOff', 'sandboxed', 'label', 'runtime', 'providerId', 'modelId',
  'agentId', 'studio', 'studioOptions', 'studioParams', 'effort', 'upstream', 'personaId', 'fusionId', 'comboId', 'sidekickId', 'sidekickOf', 'criticId', 'criticOf', 'watchOf', 'sideFusionId', 'workspace', 'environment', 'environmentTargetId', 'messageCount', 'activeTurnId', 'activeTurnKind', 'pending', 'turnActive', 'compacting',
  'lifecycle', 'agentClass', 'retry', 'retryAt', 'agentMessage',
  // Binding health is a fact about the room a pull can change (a provider or
  // agent deleted elsewhere): without these two, sameRecords() would call the
  // answer unchanged and the page would keep claiming binding=ok until a
  // full reload (B-143).
  'bindingStatus', 'bindingFallback', 'automationRoom',
  // The chats that answer the room (#50) change without touching anything
  // else a row shows: an unlinked chat must not leave the sidebar's Channels
  // section claiming the room until a reload.
  'links'];
const recordKey = (x) => (x ? RECORD_FIELDS.map((k) => (typeof x[k] === 'object' && x[k] !== null ? JSON.stringify(x[k]) : x[k]) ?? '').join('\u0000') : '');
const sameRecords = (a, b) => !!a && !!b && recordKey(a) === recordKey(b);

// catchUp asks the server to look into the agent's own history of a thread
// whose turn was cut, and shows what that added. The look is kept on the room
// under the cut it belongs to, so one card asks once.
export async function catchUp(r, again = false) {
  const at = r.info?.interruption?.at;
  if (!at || r.catchUp?.busy) return;
  const mine = { at, busy: true };
  r.catchUp = mine;
  emit();
  try {
    const found = await api.catchUp(r.id, again);
    if (r.catchUp !== mine) return;
    r.catchUp = { at, ...found };
    if (found.messages || found.results) loadHistory(r, { force: true });
  } catch (e) {
    if (r.catchUp !== mine) return;
    r.catchUp = { at, error: errorText(e) };
  }
  emit();
}

// applyRoomInfo stores a room's fresh record — the open room's info and every
// list row that shows it. A row keeps the live-turn fields, which the record
// projection does not carry, and replaces the rest rather than merging, so a
// cleared project or pin disappears.
export function applyRoomInfo(info) {
  writes++;
  if (state.rooms[info.id]) state.rooms[info.id].info = info;
  const row = (prev) => ({ ...info, activeTurnId: prev.activeTurnId, activeTurnKind: prev.activeTurnKind });
  const i = state.convs.items.findIndex((c) => c.id === info.id);
  // A new array, so the mention index (lib/mentions.js), keyed on the list, sees the row change.
  if (i >= 0) state.convs.items = state.convs.items.map((c, k) => (k === i ? row(c) : c));
  let lists = null;
  for (const [pid, list] of Object.entries(state.projectThreads)) {
    const j = list.findIndex((x) => x.id === info.id);
    if (j < 0) continue;
    lists = lists || { ...state.projectThreads };
    lists[pid] = list.map((x, k) => (k === j ? row(x) : x));
  }
  if (lists) state.projectThreads = lists;
  // The Channels row is the same projection: a pin, a rename, or a project move
  // shows there at once, without waiting for the next refresh.
  const channels = state.channelRooms.items;
  const j = channels.findIndex((c) => c.id === info.id);
  if (j >= 0) state.channelRooms = { ...state.channelRooms, items: channels.map((c, k) => (k === j ? row(c) : c)) };
  // The automation group is a server-filtered projection of the same record:
  // a move into or out of a project changes membership here, not only the row.
  const ctl = automationRoomsController();
  const rows = ctl.getState().rows;
  const held = rows.some((x) => x.id === info.id);
  if (held) {
    const deep = rows.length > AUTOMATION_PAGE;
    ctl.updateItem(info.id, (prev) => (info.automationRoom ? row(prev) : null));
    if (!info.automationRoom) void refreshAutomationRooms(deep);
  } else if (info.automationRoom) void refreshAutomationRooms();
}

// persistSelection binds the room to what the picker shows, so a turn that
// starts anywhere — a WhatsApp or Telegram message, an automation, another
// browser — runs the model the owner picked. Without it the choice lived
// only in this browser: the picker read the new model off local state while
// the room kept answering on the one it was bound to last.
async function persistSelection(r, s, bindModel = true) {
  // A room that does not exist yet takes the choice when its first turn
  // runs; there is nothing to bind.
  if (!r.id) return;
  const agent = s.runtime === 'agent';
  const studio = s.runtime === 'studio';
  if (s.runtime === 'agent' ? !bindModel || !s.agentId : !s.providerId || !s.modelId) return;
  // The effort and the upstream pin are the room's too, and go with the
  // model; an agent takes only its model, and a studio takes its kind.
  const body = agent
    ? { agentId: s.agentId, ...(s.modelId ? { modelId: s.modelId } : {}) }
    : studio
      ? { ...(bindModel ? { providerId: s.providerId, modelId: s.modelId } : {}), studio: studioKind(r) }
      : { ...(bindModel ? { providerId: s.providerId, modelId: s.modelId } : {}), ...(comboOf(s) ? {} : { effort: s.effort, upstream: s.upstream }) };
  try {
    applyRoomInfo(await api.annotate(r.id, body));
    if (showsHeartbeat(r)) loadBoss();
    // The room carries the choice now, so the local override is spent:
    // dropping it lets the picker render the room's real binding, and a
    // change made from a chat shows up here instead of being masked.
    // "Carries" is the record naming the pick now, or its pending naming it
    // for the next turn — either way the DTO shows it, so the override goes.
    // Neither naming it means the pick was stored somewhere the record does
    // not say: keep showing it rather than snap back to the old binding.
    const names = (x) => comboOf(s) || x?.comboId
      ? comboOf(s) !== '' && comboOf(boundTo(x)) === comboOf(s)
      : agent
      ? x?.runtime === 'agent' && x?.agentId === s.agentId && (s.modelId ? x?.modelId === s.modelId : true)
      : studio
        ? x?.runtime === 'studio' && x?.providerId === s.providerId && x?.modelId === s.modelId
        : x?.runtime === 'harness' && x?.providerId === s.providerId && x?.modelId === s.modelId;
    if (names(r.info) || names(r.info?.pending)) r.sel = { ...r.sel, runtime: undefined, agentId: undefined, providerId: undefined, modelId: undefined, effort: undefined, upstream: undefined, fusionId: undefined };
  } catch (err) {
    // The picker had already shown the choice; put it back to the room's
    // binding rather than leave a selection the server never took. Studio
    // params/options are not part of that bind and stay staged.
    r.sel = { ...r.sel, runtime: undefined, agentId: undefined, providerId: undefined, modelId: undefined, effort: undefined, upstream: undefined, fusionId: undefined };
    toast('Could not save this thread\'s model: ' + errorText(err), 'error');
  }
  emit();
}

// turnPayload is what a turn command carries of the picker. A send names the
// agent or the provider and model; a resend (an edit or a retry) runs on the
// thread's own runtime, which the picker has already bound, and its payload
// takes no agent at all — the server refuses fields it does not know.
function turnPayload(r, extra, resend = false) {
  const s = selection(r);
  const p = { ...extra };
  const studio = studioKind(r);
  if (studio) {
    if (s.providerId && s.modelId) { p.providerId = s.providerId; p.modelId = s.modelId; }
    if (!r.id && !resend) p.studio = studio;
    const params = studioParams(r);
    p.studioParams = {
      aspectRatio: params.aspectRatio, size: params.size, resolution: params.resolution,
      count: params.count, duration: params.duration, generateAudio: params.generateAudio,
    };
    const options = studioOptions(r);
    p.studioOptions = { endpoint: options.endpoint || '', options: options.options || {}, providerOptions: options.providerOptions || {} };
  } else if (s.runtime === 'agent') {
    if (!resend) {
      // Reasoning effort and upstream pins are provider settings; an agent
      // takes only its model.
      p.agentId = s.agentId;
      if (s.modelId) p.modelId = s.modelId;
      // Options staged before the thread existed ride the turn that opens
      // it. An existing thread keeps its own, written as they change. The
      // wire's ordered form carries them — picks in the order the picker
      // draws — so a dependent option applies after the pick it depends on.
      if (!r.id) {
        const staged = agentOptionList(r.sel.agentOptions, r.agentOptions.list.map((o) => o.id));
        if (staged.length) p.agentOptions = staged;
      }
    }
  } else {
    if (s.providerId && s.modelId) { p.providerId = s.providerId; p.modelId = s.modelId; }
    // Always named, "default" included: absent means "the room's own", and
    // the picker saying default must not be read as that. A combo's members
    // carry their own.
    if (!comboOf(s)) {
      p.effort = s.effort;
      if (s.upstream) p.upstream = s.upstream;
    }
  }
  if (s.workspace !== (r.info?.workspace || '')) p.workspace = s.workspace;
  // The environment pick rides the turn only when it differs from the
  // room's binding — absent keeps it, like workspace. A target pairs with
  // ssh and docker: sending one for this computer is a 400, so "This
  // computer" never carries the id the room stored for its old machine.
  // An edit (resend) never re-homes the room — the contract refuses both
  // fields there, so they stay off its payload entirely. A here-only room
  // resolves a staged machine pick to this computer, so it can never leak
  // — but a staged move BACK to this computer is a real pick and rides.
  if (!resend) {
    const env = s.environment;
    const tgt = s.environmentTargetId;
    if (env !== (r.info?.environment || 'local')) p.environment = env;
    if (offComputer(env) && tgt !== '' && tgt !== (r.info?.environmentTargetId || '')) {
      p.environment = env;
      p.environmentTargetId = tgt;
    }
  }
  // A thread not started yet opens on the persona the composer shows; an
  // existing one already stored its own.
  if (!r.id && !resend && s.personaId && s.personaId !== 'default') p.personaId = s.personaId;
  if (!r.id && !resend && s.fusionId) p.fusionId = s.fusionId;
  return p;
}

// ---------- commands ----------

function command(r, kind, cmd, text, meta) {
  const requestId = newRequestId();
  if (!socket.send({ ...cmd, requestId })) {
    toast(text ? 'Not connected — your message was kept. Try again when the connection is back.'
      : 'Not connected — try again when the connection is back.', 'error');
    return null;
  }
  requests.set(requestId, { key: r.key, kind, text, turnId: cmd.turnId, ...(meta || {}) });
  return requestId;
}

const MAX_FILES = 10;
const MAX_UPLOAD = 25 * 1024 * 1024;

// restoreDraft puts text the server did not take back at the head of the
// draft, with its selections (byte offsets into text) and files.
function restoreDraft(r, text, references, files) {
  prependDraft(r, text, referencesToDraft(text || '', references), files);
}

// prependDraft restores an input given in editor units — refs already
// point into text, so a draft or a cross-room move can pass them through.
function prependDraft(r, text, refs, files) {
  if (files?.length) r.files = [...files, ...r.files];
  if (!text) return;
  const shift = r.draft ? text.length + 1 : 0;
  const kept = liveReferences(r.draft, r.refs).map((x) => ({ ...x, start: x.start + shift, end: x.end + shift }));
  r.draft = r.draft ? text + '\n' + r.draft : text;
  r.refs = [...liveReferences(text, refs), ...kept];
}

// CATALOG_HOLD_MS is how long Ctrl/⌘+Enter waits when the first line is a name this
// room has not classified yet. Past that, the text stays and the owner is told.
const CATALOG_HOLD_MS = 1000;

// commandDecided is true once this room can say what the name is: a catalog
// row, a reserved thread command, or a catalog that has already answered and
// left the name out. An unread catalog is not a guess.
function commandDecided(r, name) {
  if (isNativeCommand(r, name)) return true;
  if ((r.catalog?.items || []).some((c) => c.name === name)) return true;
  if (r.catalog?.status === 'ready') return true;
  // A refresh that fails keeps the last list. A name that list does not
  // contain is ordinary text. An error with no list is not a decision.
  return r.catalog?.status === 'error' && (r.catalog.items || []).length > 0;
}

// holdForCatalog keeps the draft and dispatches once the catalog answers,
// with the same rules as a catalog that was already here. A second Ctrl/⌘+Enter
// while this wait is open does nothing. A catalog that fails, or that is
// still out when the bound ends, is said; the text is not sent and not cleared.
function holdForCatalog(r, text, refs, files, steerTurnId, queue) {
  if (r.commandHold) return;
  const draft = r.draft;
  r.commandHold = true;
  const flight = r.catalogFlight || loadCommands(r);
  const bound = new Promise((resolve) => setTimeout(resolve, CATALOG_HOLD_MS));
  Promise.race([
    Promise.resolve(flight).then(() => 'answered', () => 'answered'),
    bound.then(() => 'bound'),
  ]).then((which) => {
    r.commandHold = false;
    if (r.draft !== draft) return;
    const name = parseCommand(text)?.name;
    if (which === 'answered' && commandDecided(r, name)) {
      const sent = submit(r, text, refs, files, steerTurnId, queue);
      // submit leaves a turn's draft for the composer to clear. The composer
      // already returned, so the hold clears it — and only if it is still the
      // line that was held.
      if (sent && r.draft === draft) {
        r.draft = '';
        r.refs = [];
        r.lostRefs = [];
        r.files = [];
        r.quotes = [];
        r.caret = 0;
        emit();
      }
      return;
    }
    toast('Commands are unavailable: ' + (r.catalog?.error || 'the server did not answer'), 'info');
  });
}

// submit is the composer's Ctrl/⌘+Enter: steer a turn the server declared
// steerable, queue behind a busy room, or send now. refs are the draft's
// selections (editor offsets); files are the uploads attached to the draft.
// All three modes carry the same message — they differ only in timing.
export function submit(r, text, refs = [], files = [], steerTurnId = '', queue = false) {
  // A native command is an action, not a turn: recognized on the draft's first
  // line, it never becomes a message to the model or the agent — not even when
  // the room refuses it. The caller keeps the draft; only the server's 200
  // spends it.
  const cmd = parseCommand(text);
  // A name the catalog has not classified yet is not a message and not a
  // command. Wait for the answer. Do not keep a list of names here.
  if (cmd && !commandDecided(r, cmd.name)) {
    if (r.catalog?.status === 'error' && !r.catalogFlight) {
      toast('Commands are unavailable: ' + (r.catalog.error || 'the server did not answer'), 'info');
      return false;
    }
    holdForCatalog(r, text, refs, files, steerTurnId, queue);
    return false;
  }
  if (cmd && isNativeCommand(r, cmd.name)) {
    // The command is spent from the draft here, once: submit is the only
    // place that knows the text it sent. What it carried — attachments
    // and quotes — belongs to the next message, not to the command.
    const sent = String(text || '').trim();
    r.draft = '';
    r.refs = [];
    r.lostRefs = [];
    r.caret = 0;
    runCommand(r, cmd.name, cmd.args, sent);
    return false;
  }
  if (files.some((f) => f.status === 'uploading')) {
    toast('Wait for the files to finish uploading.', 'info');
    return false;
  }
  if (files.some((f) => f.status === 'error')) {
    toast('Remove failed attachments before sending.', 'error');
    return false;
  }
  files = files.filter((f) => f.status === 'ready');
  const references = referencesForSend(text, refs);
  text = text.trim();
  if (!text && !files.length) return false;
  // Capability evidence gates only positive refusals. A missing, loading,
  // failed, or unknown report stays unverified and may send; the server
  // remains the final validator, and a stale answer whose refresh failed is
  // no evidence at all.
  const studioBlock = studioSendBlock(r, files);
  if (studioBlock) {
    toast(studioBlock, 'error');
    return false;
  }
  const message = { text, references, files };
  const target = steerTurnId && r.live?.turnId === steerTurnId && !r.live.terminal ? r.live : null;
  // Only the declaration sends turn.steer. A live turn whose flag is false
  // or absent, and a turn that has already ended, fall through and become
  // one ordinary send. Nothing was accepted, so there is no toast.
  if (target && canSteer(target)) {
    const inputId = command(r, 'steer', { type: 'turn.steer', conversationId: r.id, turnId: steerTurnId, payload: messagePayload(message) }, text);
    if (!inputId) return false;
    r.steers.push({ ...message, inputId, turnId: steerTurnId, state: 'sending' });
    emit();
    return true;
  }
  return placeOrdinary(r, message, { queue });
}

// placeOrdinary is one ordinary send: onto the room's durable queue when
// the owner asked for it (Ctrl/⌘+Enter, the menu's Add to queue), when the
// room is busy, or when its queue already holds inputs — and out as a
// turn.send only for an idle room with an empty queue. It answers whether
// the input was taken. A path that cannot take it leaves the input where
// the caller can still restore it.
function placeOrdinary(r, message, { queue = false } = {}) {
  if (!r.id) return sendNow(r, message);
  if (queue || roomBusy(r) || hasOpenInputs(r)) return queueAccepted(r, message);
  return sendNow(r, message);
}

// queueAccepted posts the draft to the room's durable queue — POST
// /inputs with the same payload turn.send would carry plus the
// client-minted inputId that makes a retry idempotent. The 2xx spends the
// draft; any refusal hands the whole message back to it. The tray's server
// list is the record from here — the browser keeps no copy.
function queueAccepted(r, message) {
  const inputId = newRequestId();
  const payload = turnPayload(r, messagePayload(message));
  payload.inputId = inputId;
  // Tracked before the POST leaves: a fast drain can answer the terminal
  // activity before this request's response lands.
  trackQueuedInput(inputId);
  r.queuePosting = (r.queuePosting || 0) + 1;
  api.queueInput(r.id, payload).then(() => {
    loadInputs(r);
  }, (err) => {
    // A refused post accepted nothing — the id is dead, not queued.
    untrackQueuedInput(inputId);
    restoreDraft(r, message.text, message.references, message.files);
    if (err instanceof ApiError && err.status === 429 && err.code === 'queue_full') toast("This room's queue is full.", 'error');
    else toast(errorText(err), 'error');
    emit();
  }).finally(() => {
    r.queuePosting = Math.max(0, (r.queuePosting || 0) - 1);
    emit();
  });
  return true;
}

// steerUnaccepted is a turn.steer the server stored nothing for. Those three
// answers become one ordinary send. Any other rejection stays an error.
const STEER_REFUSAL = 'that turn does not take steering';
function steerUnaccepted(f) {
  if (f.code === 'not_found' || f.code === 'queue_full') return true;
  return f.code === 'invalid_argument' && f.message === STEER_REFUSAL;
}

// messagePayload is the wire body every mode shares: text, selections
// (byte offsets), uploads, and live-page annotations (the items with a
// pickId). Annotation screenshots ride after the files, in order.
function messagePayload({ text, references = [], files = [] }) {
  const extra = { content: text };
  if (references.length) extra.references = references;
  const uploads = files.filter((f) => !f.pickId).map((f) => f.id);
  const notes = files.filter((f) => f.pickId).map((f) => ({ pickId: f.pickId, comment: f.comment || undefined, screenshot: !!f.screenshot }));
  if (uploads.length) extra.uploads = uploads;
  if (notes.length) extra.annotations = notes;
  return extra;
}

// sendNow sends the draft as a new turn — the only mode that carries the
// picker's provider/model/workspace selections.
function sendNow(r, message) {
  const { text } = message;
  const resolved = resolveSelection(r);
  const s = resolved.sel;
  // A fresh room needs no complete runtime when it carries a fusion: the
  // server resolves the fusion's lead itself, and whatever runtime the
  // client could name rides along as the fallback.
  if (!r.id && !s.fusionId && !(s.runtime === 'agent' ? s.agentId : s.providerId && s.modelId)) {
    toast('Choose a model before sending.', 'error');
    return false;
  }
  const extra = messagePayload(message);
  if (!r.id && state.newProjectId) extra.projectId = state.newProjectId;
  const requestId = command(r, 'send', {
    type: 'turn.send',
    conversationId: r.id || r.draftBrowserId || null,
    payload: turnPayload(r, extra),
  }, text, { reconcile: resolved.reconcile, projectId: extra.projectId });
  if (!requestId) return false;
  r.pendingOpen = { requestId, text, references: message.references || [], files: message.files || [], kind: 'send' };
  r.failed = null;
  emit();
  return true;
}

// fileRoomFull reports whether the draft already holds a message's worth of
// files, and says so.
function fileRoomFull(r) {
  if (r.files.filter((x) => !x.pickId).length < MAX_FILES) return false;
  toast(`A message carries at most ${MAX_FILES} files.`, 'error');
  return true;
}

// uploadInto sends one draft file's bytes and settles it in place: ready
// with the stored id and the server's sniffed mediaType, or error; f.abort
// cancels the send. list is the draft the chip rides in — the file joins
// it first when the caller has not already. onReady runs after a good
// answer: a studio room uses it to drop a file whose sniffed type the
// room cannot take.
export function uploadInto(list, f, send, receipt = () => ({}), onReady) {
  if (!list.includes(f)) list.push(f);
  const ctl = new AbortController();
  f.abort = () => ctl.abort();
  send(ctl.signal).then((res) => {
    Object.assign(f, { status: 'ready', id: res.upload.id, mediaType: res.upload.mediaType, ...receipt(res.upload) });
    onReady?.(f);
  }, (e) => {
    if (ctl.signal.aborted) return;
    Object.assign(f, { status: 'error', error: errorText(e) });
  }).finally(() => { f.abort = null; emit(); });
}

// queueUpload sends one draft file whose chip is already in the draft: it
// settles to ready with the stored id, or to an error, and f.abort cancels it.
function queueUpload(r, f, send, receipt = () => ({})) {
  uploadInto(r.files, f, send, receipt, (file) => {
    // A studio room corrects only the structural fact the server sniffed:
    // a file that cannot occupy any reference role in this medium leaves.
    // Capability evidence current at settle time must not delete a file the
    // owner already staged; the strip and send gate explain that state.
    const medium = studioKind(r);
    if (!medium) return;
    const message = studioMediumRefusal(medium, mediaKindOf(file.mediaType || file.name));
    if (message) { removeFile(r, file.key); toast(message, 'info'); }
  });
}

// attachFiles uploads files picked, dropped or pasted into the composer.
export function attachFiles(r, list) {
  for (const file of list) {
    if (fileRoomFull(r)) break;
    const f = { key: newRequestId(), name: file.name || 'pasted file', size: file.size, mediaType: file.type, status: 'uploading' };
    f.preview = URL.createObjectURL(file);
    r.files.push(f);
    if (file.size > MAX_UPLOAD) { f.status = 'error'; f.error = 'Larger than 25 MB'; continue; }
    if (!file.size) { f.status = 'error'; f.error = 'The file is empty'; continue; }
    queueUpload(r, f, (signal) => api.upload(file, signal));
  }
  emit();
}

// attachWorkspaceFile adds a file the place's folders hold to the draft. The
// server reads it, so its bytes never pass through the browser. Its preview
// is the URL the Files pane would open for the same path, set now because
// the upload answer carries no way back to it.
export function attachWorkspaceFile(r, file, place) {
  if (fileRoomFull(r)) return false;
  const f = { key: newRequestId(), name: file.name, size: file.size, mediaType: '', status: 'uploading', preview: placeFileURL(r, file.path, place) };
  r.files.push(f);
  queueUpload(r, f, (signal) => api.uploadFromFile(file.path, place, signal), (u) => ({ name: u.name, size: u.size }));
  emit();
  return true;
}

// referenceAction is the offer a studio reply's media makes when its
// stored file can feed the room's draft: { label, path } for the local
// file behind a file:// URI, or null. The shared intake rule decides —
// image references for image/music, positional frames or audio for video —
// so positive refusal evidence hides the action while unknown stays usable.
export function referenceAction(room, a) {
  const kind = studioKind(room);
  if (kind !== 'image' && kind !== 'video' && kind !== 'music') return null;
  const uri = a?.uri || '';
  if (!uri.startsWith('file://')) return null;
  const path = uri.slice('file://'.length);
  const name = path.split('/').pop() || a.name || 'file';
  const medium = mediaKindOf(a.mediaType || a.name || uri);
  if (studioMediumRefusal(kind, medium)) return null;
  const verdict = intakeFor(room, { kind: 'file', mediaType: a.mediaType, name, path }, studioIntakeState(room));
  if (verdict.action !== 'attach') return null;
  let label = 'Use as reference';
  if (kind === 'video') {
    const frames = (room.files || []).filter((f) => !f.pickId && mediaKindOf(f.mediaType || f.name) === 'image').length;
    label = medium === 'audio' ? 'Use as audio reference' : frames === 0 ? 'Use as first frame' : 'Use as last frame';
  }
  return { label, path };
}

// useAsReference adds a studio result's stored file to the room's draft
// as a reference — through the same intake and workspace-upload path a
// Files-pane attach takes, so the server's answer still decides what the
// file is.
export function useAsReference(r, a) {
  const uri = a?.uri || '';
  if (!uri.startsWith('file://')) { toast('This result has no local file to reuse.', 'error'); return; }
  const path = uri.slice('file://'.length);
  const name = path.split('/').pop() || a.name || 'file';
  const verdict = intakeFor(r, { kind: 'files', mediaType: a.mediaType, name }, studioIntakeState(r));
  if (verdict.action === 'refuse') { toast(verdict.message, 'info'); return; }
  if (verdict.action !== 'attach') return;
  if (attachWorkspaceFile(r, { name, path, size: 0 }, placeParams(r))) {
    const kind = studioKind(r);
    const medium = mediaKindOf(a.mediaType || name);
    const frames = (r.files || []).filter((f) => !f.pickId && mediaKindOf(f.mediaType || f.name) === 'image').length;
    toast(kind === 'video'
      ? medium === 'audio' ? 'Added as audio reference.' : frames <= 1 ? 'Added as first frame.' : 'Added as last frame.'
      : 'Added as reference.', 'info');
  }
}

// annotate adds a mark made on the live page to the draft. It rides the
// files list so queueing and restoring carry it like a file.
export function annotate(r, pick, comment, screenshot) {
  const d = pick.descriptor || {};
  r.files.push({
    key: newRequestId(), status: 'ready', pickId: pick.pickId, marker: pick.marker, comment, screenshot,
    kind: d.kind, label: annotationLabel(d), name: `[${pick.marker}] ${annotationLabel(d)}`,
  });
  emit();
}

// nextMarker is the badge number the next mark in the draft gets.
export function nextMarker(r) {
  return Math.max(0, ...r.files.filter((f) => f.pickId).map((f) => f.marker || 0)) + 1;
}

// annotationLabel is how a mark reads in one line.
export function annotationLabel(d) {
  if (d.kind === 'region') return `region ${Math.round(d.rect?.width || 0)}×${Math.round(d.rect?.height || 0)}`;
  if (d.kind === 'page') return 'page' + (d.title ? ` "${d.title}"` : '');
  const name = d.name || d.immediateText || '';
  return `<${d.tagName || 'element'}>` + (name ? ` "${name.length > 40 ? name.slice(0, 40) + '…' : name}"` : '');
}

export function removeFile(r, key) {
  const f = r.files.find((x) => x.key === key);
  if (!f) return;
  f.abort?.();
  if (f.preview) URL.revokeObjectURL(f.preview);
  r.files = r.files.filter((x) => x !== f);
  emit();
}

export function recallSteer(r, inputId) {
  if (!r.live) return;
  const requestId = command(r, 'recall', { type: 'turn.steer_recall', conversationId: r.id, turnId: r.live.turnId, payload: { inputId } }, null, { inputId });
  if (!requestId) return;
  // The recall can outlive the turn: until its answer lands the row keeps
  // its text, references, and files — a terminal snapshot that still says
  // pending must not hand it off or drop it, because the withdrawal may
  // commit after the journal sealed and only the direct reply restores.
  const s = r.steers.find((x) => x.inputId === inputId);
  if (s) { s.recalling = true; emit(); }
}

export function cancel(r) {
  if (!r.live || r.live.terminal || r.live.canceling) return;
  if (!command(r, 'cancel', { type: 'turn.cancel', conversationId: r.id, turnId: r.live.turnId })) return;
  r.live.canceling = true;
  emit();
}

// waitingPrompt answers the owner prompt the room has not answered: the
// newest prompt with no assistant text after it. A room whose last word is an
// answer has nothing left to retry, and a synthetic row — a note or a
// compaction checkpoint — is not a prompt (isPrompt is the same rule the
// transcript classifies rows by, and a failed fold must not leave a divider
// offering Retry). Null when there is no prompt at all.
export function waitingPrompt(room) {
  const msgs = (room.messages || []).filter((m) => m.role === 'user' || m.role === 'assistant');
  const at = msgs.findLastIndex(isPrompt);
  if (at < 0) return null;
  const answered = msgs.slice(at + 1).some((m) => m.role === 'assistant'
    && ((m.content || '').trim() !== '' || (m.parts || []).some((p) => p.kind === 'text' && (p.text || '').trim() !== '')));
  return answered ? null : msgs[at];
}

// fileAttachments are a stored message's selectable files: every
// attachment except the annotation screenshots input resolution appends
// last — the count of screenshot marks is the tail length, the same rule
// the server's edit applies.
export function fileAttachments(msg) {
  const atts = msg.attachments || [];
  const shots = (msg.annotations || []).filter((a) => a.screenshot).length;
  return atts.slice(0, Math.max(0, atts.length - shots));
}

// keptFileChip is the reference tile the edit sheet draws for one stored
// attachment it keeps: the attachment's own facts plus the kept index the
// draft and the remove handler read. uri lets the tile resolve the stored
// file through the files API — the upload answer never carried one.
export function keptFileChip(a, i) {
  return a ? { key: 'keep:' + i, kept: i, name: a.name || 'file', mediaType: a.mediaType || '', size: a.size, status: 'ready', uri: a.uri } : null;
}

// storedEditBody is the body a message keeps when it is rewritten
// unchanged: its text and references exactly as stored — reference
// offsets are bytes into content — and every file attachment kept by
// index, the screenshot tail excluded.
export function storedEditBody(msg) {
  const body = { text: msg.content, keep: fileAttachments(msg).map((_, i) => i) };
  if (msg.references?.length) body.references = msg.references;
  return body;
}

// buildEditBody is the replacement body an edit sheet's draft sends, or
// null when it would carry nothing: the trimmed text, the kept file
// indexes — sorted, unique, and inside the message's file attachments —
// the added files' upload ids in the order they were added, and the
// references still live in the text as byte offsets.
export function buildEditBody(msg, draft) {
  const text = (draft.text || '').trim();
  const files = fileAttachments(msg).length;
  const keep = [...new Set((draft.kept || []).filter((i) => Number.isInteger(i) && i >= 0 && i < files))].sort((a, b) => a - b);
  const uploads = (draft.added || []).filter((f) => f.status === 'ready' && f.id).map((f) => f.id);
  const references = referencesForSend(draft.text || '', draft.refs || []);
  if (!text && !keep.length && !uploads.length) return null;
  const body = { text, keep };
  if (uploads.length) body.uploads = uploads;
  if (references.length) body.references = references;
  return body;
}

// resumeBody is the turn.resume payload — the picker's per-turn selection
// only. A resume rewrites nothing, so it never carries a message body,
// and a studio room never reaches it (retry regenerates through edit
// instead): the studio fields turnPayload would add are exactly what the
// server refuses on resume.
function resumeBody(r) {
  const s = selection(r);
  const p = {};
  if (s.runtime !== 'agent' && !studioKind(r)) {
    if (s.providerId && s.modelId) { p.providerId = s.providerId; p.modelId = s.modelId; }
    // Always named, "default" included — the same rule turnPayload keeps.
    p.effort = s.effort;
    if (s.upstream) p.upstream = s.upstream;
  }
  if (r.sel.workspace !== undefined && r.sel.workspace !== (r.info?.workspace || '')) p.workspace = r.sel.workspace;
  return p;
}

export function retry(r) {
  if (isBusy(r)) return;
  // A studio room has no resume — the server refuses turn.resume there.
  // Its retry is a regenerate: the waiting prompt goes back through the
  // edit path carrying the body it was sent with.
  if (studioKind(r)) {
    const prompt = waitingPrompt(r);
    if (!prompt) return;
    editMessage(r, prompt, storedEditBody(prompt), fileAttachments(prompt));
    return;
  }
  const requestId = command(r, 'resume', { type: 'turn.resume', conversationId: r.id, payload: resumeBody(r) });
  if (!requestId) return;
  r.pendingOpen = { requestId, kind: 'resume' };
  emit();
}

// editMessage rewrites msg's body and regenerates the turn from it.
// edit carries the whole replacement: text (trimmed; empty only when kept
// files or uploads give the message a body), references by byte offset,
// the file indexes keepAttachments keeps — always sent, [] drops them
// all — and new upload ids. files is those references in wire order (kept
// stored files then additions), so a studio regeneration faces the same
// positive-evidence gate as a new send. Annotations stay with the message; the payload never names them.
export function editMessage(r, msg, edit, files = []) {
  if (!msg?.editable) return false;
  const text = (edit.text || '').trim();
  const keep = edit.keep || [];
  const uploads = edit.uploads || [];
  if (!text && !keep.length && !uploads.length) return false;
  const studioBlock = studioSendBlock(r, files);
  if (studioBlock) {
    toast(studioBlock, 'error');
    return false;
  }
  const extra = { messageId: msg.id, content: text, keepAttachments: keep };
  if (edit.references?.length) extra.references = edit.references;
  if (uploads.length) extra.uploads = uploads;
  const requestId = command(r, 'edit', { type: 'turn.edit', conversationId: r.id, payload: turnPayload(r, extra, true) }, text);
  if (!requestId) return false;
  r.pendingOpen = {
    requestId, text, kind: 'edit', messageId: msg.id,
    attachments: fileAttachments(msg), annotations: msg.annotations || [],
  };
  r.failed = null;
  emit();
  return true;
}

// ---------- durable input queue ----------

// heldInputs are the room's held acceptances in the order the server list
// gives — the banner's rows and the Resume/Cancel targets.
const heldInputs = (r) => (r.inputItems || []).filter((x) => x.status === 'held');

// recallOne posts the recall and says what the answer meant. True when the
// record was withdrawn; a 409 means it was already claimed — the message
// started, so the toast says that and the list refetches.
async function recallOne(r, inputId) {
  try {
    await api.recallInput(r.id, inputId);
    return true;
  } catch (err) {
    if (err instanceof ApiError && err.status === 409) toast('That message already started.', 'info');
    else toast(errorText(err), 'error');
    return false;
  }
}

// recallQueuedInput is the tray row's ✕: discard the acceptance, no
// confirm — the same discard the local queue's remove was.
export async function recallQueuedInput(r, item) {
  const ok = await recallOne(r, item.inputId);
  loadInputs(r);
  return ok;
}

// queuedEditable answers whether a queued line may return to the draft: only
// the owner's own words may — never another thread's, an automation's, the
// board's, or a contact's.
export function queuedEditable(item) {
  return !userLayout(provenance(item)).foreign && !(item.chat?.channel && !item.chat.owner);
}

// editQueuedInput is the tray row's ↩: the row is re-read first — what the
// list showed may be stale — then recalled, and the fresh row's stored
// input goes back into the draft: text, references, attachments and
// annotation screenshots as file chips, annotation marks as note lines.
// The server resolved what still exists; what it could not restore is
// named in input.missing and said, not dropped. A read that fails, a row
// already gone, a payload that is not an input, or a row this owner may
// not edit all leave the draft exactly as it is.
export async function editQueuedInput(r, item) {
  let fresh;
  try {
    const res = await api.conversationInputs(r.id);
    fresh = (Array.isArray(res?.data) ? res.data : []).find((x) => x?.inputId === item.inputId);
  } catch (err) {
    toast(errorText(err), 'error');
    return false;
  }
  if (!fresh) {
    toast('That message already started.', 'info');
    return false;
  }
  const input = fresh.input;
  if (!input || typeof input !== 'object' || Array.isArray(input)) {
    toast('That message cannot be restored.', 'error');
    return false;
  }
  if (!queuedEditable(fresh)) return false;
  if (!await recallQueuedInput(r, item)) return false;
  const notes = (Array.isArray(input.notes) ? input.notes : []).map((n) => n?.text).filter(Boolean);
  const text = [fresh.text, ...notes].filter(Boolean).join('\n');
  restoreDraft(r, text, input.references, queuedFileChips(item.inputId, input));
  const missing = (Array.isArray(input.missing) ? input.missing : []).filter(Boolean);
  if (missing.length) toast(`Some parts couldn't be restored: ${missing.join(', ')}`, 'info');
  emit();
  return true;
}

// queuedFileChips rebuilds draft file chips from a stored input's
// resolved fields: attachments and each note's screenshot are already
// live upload refs — the server dropped what no longer exists into
// input.missing, so every ref here can be sent again as uploads. The
// chip's preview is the upload's own endpoint, so a same-name pair keeps
// two distinct thumbnails and nothing blob-shaped has to persist.
function queuedFileChips(inputId, input) {
  const files = [];
  const push = (prefix, ref, i) => {
    if (!ref?.id) return;
    files.push({ key: prefix + inputId + i, id: ref.id, name: ref.name || 'attachment', mediaType: ref.mediaType || '', size: ref.size || 0, status: 'ready', preview: uploadPreviewURL(ref.id) });
  };
  (Array.isArray(input.attachments) ? input.attachments : []).forEach((a, i) => push('q', a, i));
  (Array.isArray(input.notes) ? input.notes : []).forEach((n, i) => { if (n?.screenshot) push('qs', n.screenshot, i); });
  return files;
}

// resumeHeldInputs is the banner's Resume: each held record returns to
// waiting in the order the list gives, and the server's drain offers the
// head once the last one lands.
export async function resumeHeldInputs(r) {
  for (const item of heldInputs(r)) {
    try {
      await api.resumeInput(r.id, item.inputId);
    } catch (err) {
      toast(errorText(err), 'error');
    }
  }
  loadInputs(r);
}

// cancelHeldInputs is the banner's Cancel: confirm, then recall each held
// record — a recall is the cancel of a held input (ADR-0006 §5).
export async function cancelHeldInputs(r) {
  const held = heldInputs(r);
  if (!held.length) return;
  const n = held.length;
  const ok = await askConfirm({
    title: `Cancel ${n} held message${n === 1 ? '' : 's'}?`,
    body: 'They will not be sent.',
    confirm: 'Cancel',
    danger: true,
  });
  if (!ok) return;
  for (const item of held) await recallOne(r, item.inputId);
  loadInputs(r);
}

// readNewestPage merges the room's newest page into what the transcript
// holds without dropping the earlier pages the reader loaded — for a change
// that landed under the room rather than through a turn this tab ran. It
// answers the page it read; a failed read changes nothing and the next load
// shows what it missed.
//
// Positions, not ids, decide what a shrink means: the held range ends at
// hist.start + messages.length, and a room cleared elsewhere — a /clear in
// another tab, a critic room emptied before its next review — answers a
// total below it, or a page that now reaches behind the held start. The
// held messages then name seqs the server no longer has, so the fresh page
// replaces them wholesale instead of merging by id and keeping ghosts.
// overlapMoved and anchorMoved cover the regrowth cases positions miss:
// a rewritten room whose page still overlaps the held range, and one that
// regrew past it before this read.
async function readNewestPage(r) {
  const page = await api.messages(r.id, -HISTORY_PAGE, HISTORY_PAGE);
  if (state.rooms[r.id] !== r) return null;
  const held = r.hist.start + r.messages.length;
  const moved = page.total < held || page.effectiveStart < r.hist.start
    || overlapMoved(r, page) || await anchorMoved(r, page);
  if (moved) {
    r.messages = page.messages;
    r.hist.start = page.effectiveStart;
    r.hist.more = page.effectiveStart > 0;
    r.scrollAnchor = null;
  } else {
    const fresh = new Map(page.messages.map((m) => [m.id, m]));
    const known = new Set(r.messages.map((m) => m.id));
    r.messages = [...r.messages.map((m) => fresh.get(m.id) || m), ...page.messages.filter((m) => !known.has(m.id))];
  }
  noteMessages(page.messages);
  releaseSteersInHistory(r);
  r.hist.total = page.total;
  r.histAt = Date.now();
  r.histStale = false;
  emit();
  return page;
}

// readLivePrompt shows the prompt of a turn this tab adopted. The server
// writes that user message just after the turn opens — no stream frame
// carries it — so the transcript would otherwise run the live output
// straight on from the previous turn's answer and show the prompt itself
// only once the turn ends and history reloads. Callers read when the turn
// opens (the notice may beat the write) and again at the turn's first
// streamed frame, which proves the write landed.
function readLivePrompt(r) {
  if (state.route.view !== 'chat' || state.route.id !== r.id) return;
  if (!r.live?.adopted || r.live.kind !== 'send') return;
  readNewestPage(r).catch(() => { /* the turn's end reads it */ });
}

// After a (re)connect: settle the commands the dead socket left unanswered,
// then let recovery bring the rooms up to date. A send that never got its
// turn.opened has unknown delivery — the text goes back to the draft and
// the user decides after checking history.
// closeCode is the code the last lost socket closed with: 1000 and 1012 are the
// server saying it is going away (which takes every in-memory queue with it),
// anything else — 1006 above all — is a drop nobody explained.
let closeCode;
let connectedOnce = false;
function reattach() {
  if (!connectedOnce) { connectedOnce = true; return; }
  // A cancel with no ack is not replayed. Rewatch the turn and let the user retry Stop.
  for (const [requestId, req] of requests) {
    if (req.kind !== 'cancel') continue;
    requests.delete(requestId);
    const live = state.rooms[req.key]?.live;
    if (live?.turnId === req.turnId) live.canceling = false;
  }
  for (const r of Object.values(state.rooms)) {
    if (r.pendingOpen) {
      requests.delete(r.pendingOpen.requestId);
      restoreDraft(r, r.pendingOpen.text, r.pendingOpen.references, r.pendingOpen.files);
      if (r.pendingOpen.kind === 'resume') {
        r.unconfirmedRetry = { requestId: r.pendingOpen.requestId, failure: r.failed };
      }
      toast(r.pendingOpen.kind === 'resume'
        ? 'Connection dropped before the server confirmed the retry. Check the thread before retrying.'
        : 'Connection dropped before the server confirmed your message. Check the thread before resending.', 'error', 0);
      r.pendingOpen = null;
    }
    for (const s of r.steers) if (s.state === 'sending' || s.recalling) s.state = 'unknown';
  }
  recovery.reconnected();
  if (state.route.view === 'chat') {
    const r = room(state.route.id);
    // A drain notice sent while the socket was down is gone, and frames are
    // never replayed: the room it was about is read now instead. Its count went
    // with the frames, so the line stops claiming one — and when the server
    // said it was leaving, the queue it described cannot be there at all.
    if (queuedRooms.has(r.id)) {
      if (closeCode === 1000 || closeCode === 1012) forgetQueued(r.id);
      else resetQueued(r.id);
      readQueuedRoom(r.id, { force: true });
    }
  }
  revalidateResources();
  emit();
}

// ---------- resource changes ----------

// A conversation notice means the room changed outside a turn — its title
// (the thread list and its header) or a reply's delivery to a chat. Only
// the room on screen earns room reads; every other room just goes stale
// and reloads when it is actually opened. freshness.js coalesces the
// burst; the debounced list refresh always runs once per batch.
onResourceChange('conversation', ({ all, changes }) => {
  refreshConversationsSoon();
  const visible = state.route.view === 'chat' ? state.rooms[state.route.id] : null;
  let matched = false;
  for (const c of changes) {
    const r = state.rooms[c.id];
    if (!r) continue;
    r.infoStale = true;
    r.histStale = true;
    if (visible && r === visible) matched = true;
  }
  if (all && visible) {
    // A reattach already marked every cached room; the room on screen is
    // the one this pass still owes, and the list refresh just scheduled
    // re-reads its stale info and history through the idle-room path —
    // firing them here would race the watch a reconnect just sent.
    visible.infoStale = true;
    visible.histStale = true;
  }
  if (!matched || !visible) { emit(); return; }
  // A pick stored elsewhere is a room change like any other: the list that
  // shows it is stale now, so the read that follows is a real one (and one
  // per change, not one per control that shows it).
  visible.agentOptions.at = 0;
  loadAgentOptions(visible);
  // A targeted notice keeps the direct reads it always had; a full pass
  // that happens to name this room still earns the coalesced store
  // updates (the options) but leaves info and history
  // to the list refresh scheduled above.
  if (all) { emit(); return; }
  if (visible.infoStatus === 'ready') loadInfo(visible);
  if (visible.live || visible.hist.status !== 'ready') { emit(); return; }
  readNewestPage(visible).catch(() => { /* the next load shows it */ });
});

// Stored-list notices re-read the shared slice they name — quietly, and
// only once a screen has actually loaded it (or it failed): a list nobody
// opened earns no fetch. Each loader's sequence guard drops an answer a
// newer read already replaced, and a quiet failure keeps the rows.
const listLoaded = (slot) => slot.status === 'ready' || slot.status === 'error';
onResourceChange('provider', () => { if (listLoaded(state.providers)) loadProviders({ quiet: true }); });
onResourceChange('project', () => { if (listLoaded(state.projects)) loadProjects({ quiet: true }); });
onResourceChange('persona', () => { if (listLoaded(state.personas)) loadPersonas({ quiet: true }); });
onResourceChange('fusion', async ({ all }) => {
  if (listLoaded(state.fusions)) loadFusions({ quiet: true });
  // A full pass already marks rooms stale through the conversation listener.
  if (all) return;
  for (const r of Object.values(state.rooms)) {
    if (sideRole(r.info)) r.infoStale = true;
  }
  const visible = state.route.view === 'chat' ? state.rooms[state.route.id] : null;
  if (!visible || !sideRole(visible.info)) { emit(); return; }
  // The options read names the agent from the room record. After a fusion
  // edit that record is the only place the new agent appears, so it is
  // read first; otherwise the new list is remembered under the old agent.
  if (visible.infoStatus === 'ready') {
    await loadInfo(visible);
    const still = state.route.view === 'chat' ? state.rooms[state.route.id] : null;
    if (still !== visible) return;
  }
  visible.agentOptions.at = 0;
  loadAgentOptions(visible, { force: true });
});
onResourceChange('agent', () => { if (listLoaded(state.agents)) loadAgents({ quiet: true }); });
// What a combo passes over follows the providers and agents it names.
for (const kind of ['combo', 'provider', 'agent']) {
  onResourceChange(kind, () => { if (listLoaded(state.combos)) loadCombos({ quiet: true }); });
}
onResourceChange('ssh-target', () => { if (listLoaded(state.sshTargets)) loadSSHTargets({ quiet: true }); });
// The settings document carries the new-thread default; one cheap read
// keeps the composer honest after any settings write.
onResourceChange('setting', () => loadThreadDefault());

// ---------- frames ----------

function roomForFrame(f) {
  const req = f.requestId && requests.get(f.requestId);
  if (req) return room(req.key);
  if (f.conversationId && state.rooms[f.conversationId]) return state.rooms[f.conversationId];
  return null;
}

function onFrame(f) {
  switch (f.type) {
    // How many messages from other threads wait in a room. Unsequenced and
    // never replayed, so the number is the current one — last frame wins, and
    // the line that shows it renders itself (lib/queued.js), which is why this
    // frame deliberately does not emit.
    case 'conversation.queued': {
      const id = f.conversationId;
      const waiting = Math.max(0, Math.trunc(Number(f.payload?.waiting) || 0));
      // Nothing to render when the room was drained before this tab heard it:
      // only a notice that crossed a non-empty queue earns the read below.
      const drained = waiting === 0 && queuedRooms.delete(id);
      if (waiting) queuedRooms.add(id);
      setQueued(id, waiting);
      // The durable queue's projection rides the same frame; the tray's
      // list refetches for the room on screen.
      const qr = state.rooms[id];
      if (qr) {
        if (noteQueueState(qr, f.payload?.inputs)) emit();
        if (state.route.view === 'chat' && state.route.id === id) loadInputs(qr);
      }
      syncBlindPoll();
      if (drained) readQueuedRoom(id, { force: true });
      return;
    }
    case 'plan.usage': return upsertUsage(f.payload);
    case 'resource.changed': return resourceChanged(f.payload);
    // Offline speech install progress is roomless: the settings tile reads
    // it through lib/offline.js whether or not this tab has the page open.
    case 'offline.install': return offlineInstallFrame(f.payload);
    // Computer use install progress rides the same roomless broadcast.
    case 'computer.install': return computerInstallFrame(f.payload);
    // So does everything that happens to the local models.
    case 'llama.update': return llamaFrame(f.payload);
    case 'docker.update': return dockerFrame(f.payload);
    case 'turn.opened': return onOpened(f);
    case 'error': return onError(f);
    case 'conversation.activity': return onActivity(f);
    case 'turn.cancel_ack': requests.delete(f.requestId); return;
    case 'turn.resync_required': return onResync(f);
  }
  const r = roomForFrame(f);
  if (!r) return;
  const inputId = f.payload?.inputId;
  if (f.type === 'turn.steer_ack') {
    const s = r.steers.find((x) => x.inputId === inputId);
    if (f.requestId) requests.delete(f.requestId);
    if (f.payload?.disposition) {
      // The turn already ended: the input lives on as a queue entry or a
      // persisted line. The tray row goes — the queue and history refreshes
      // show where it landed — and nothing restores a draft or resends.
      if (s) r.steers = r.steers.filter((x) => x !== s);
      loadInputs(r);
      loadHistory(r);
    } else if (s) s.state = 'pending';
  } else if (f.type === 'turn.steer_recalled') {
    const s = r.steers.find((x) => x.inputId === inputId);
    if (s) {
      r.steers = r.steers.filter((x) => x !== s);
      restoreDraft(r, s.text, s.references, s.files);
    }
  }
  // An agent's own account of its context window is the footer's figure and
  // window; each report replaces the last.
  // Something the agent or the runtime wants the owner to know. Only a warning
  // or an error interrupts; an info notice is running commentary.
  if (f.type === 'turn.notice' && (f.payload.severity === 'warning' || f.payload.severity === 'error')) {
    const text = f.payload.title ? `${f.payload.title}: ${f.payload.text}` : f.payload.text;
    toast(text, f.payload.severity, 7000);
  }
  if (f.type === 'turn.context') {
    // The frame is the agent's used, size, and cost. It does not count the
    // server's estimate: a zero written in for that gap would read as a
    // measurement on a provider room. A count already on the room stays,
    // including a zero the context endpoint counted.
    const prev = r.ctx && typeof r.ctx === 'object' ? r.ctx : {};
    r.ctx = { ...prev, total: f.payload.size, live: f.payload.used, cost: f.payload.cost || null };
  }
  if (!r.live || r.live.turnId !== f.turnId) { emit(); return; }
  // A turn this tab did not open holds its prompt only in history: the
  // opening frame precedes the server's write of that user message, and
  // every frame after it proves the write landed. Read once for it.
  if (f.type !== 'turn.opened' && !r.live.promptRead) {
    r.live.promptRead = true;
    readLivePrompt(r);
    // The minted record lands around the turn's first streamed frame, so
    // a pending info read tries again through the ordinary path. The
    // terminal refresh remains the authoritative read.
    if (r.infoPending) loadInfo(r);
  }
  const compacting = r.live.phase?.phase === 'compacting';
  if (!applyFrame(r.live, f)) return;
  takeHonesty(r.live, f.payload);
  noteFrame(r, f);
  // A fold just ended: the history is smaller than any size reported before
  // it, so the meter asks the server rather than keep showing the old one.
  if (compacting && r.live?.phase?.phase !== 'compacting') fetchContext(r, { force: true });
  if (f.type === 'turn.tool_result') {
    // A thread that stopped another one is told how many messages stayed
    // queued. Same number, same place: the room's line, never a second one.
    const call = r.live?.segments.findLast((x) => x.kind === 'tool' && x.callId === f.payload?.callId);
    if (call?.name === 'conversation_stop') {
      const read = (text) => { try { return JSON.parse(text || ''); } catch { return null; } };
      const out = read(call.output);
      const asked = read(call.input) || {};
      if (typeof out?.waiting === 'number') setQueued(out.threadId || asked.thread || asked.threadId || asked.conversationId, out.waiting);
    }
  }
  if (f.type === 'turn.steer' && inputId) {
    // The frame carries the input's text and uploads, not the annotation
    // picks that went with it. The tab that submitted this steer still holds
    // them, so the bubble it draws shows the marks it made instead of only
    // the screenshot.
    const mine = r.steers.find((x) => x.inputId === inputId);
    const picks = (mine?.files || []).filter((x) => x.pickId);
    const seg = r.live.segments.find((x) => x.kind === 'steer' && x.inputId === inputId);
    if (seg && picks.length && !seg.annotations) seg.annotations = picks;
    if (f.payload?.final) releaseSteers(r, [inputId]);
  }
  // A provider call reports the size it was sent; an agent's figure comes from its own reports.
  if (f.type === 'turn.step_finished' && f.payload?.usage && r.ctx && selection(r).runtime !== 'agent') r.ctx.live = f.payload.usage.totalInputTokens;
  if (f.type === 'turn.queued') onQueuedTerminal(r, f);
  else if (f.type === 'turn.completed' || f.type === 'turn.failed') onTerminal(r, f);
  emit();
}

// onQueuedTerminal closes a send the durable queue deferred: the input was
// accepted — turn.queued's inputId names it — no turn ran, and nothing
// failed, so there is no card and the draft stays spent. A turn.opened may
// have opened a shell for it first; the shell closes the same way. The
// input runs later through the drain as its own server-initiated turn.
function onQueuedTerminal(r, f) {
  const ours = requests.delete(f.requestId);
  // A turn.queued acceptance names the durable input the drain will run.
  // Track it only when the deferred send was this tab's own command —
  // the requestId is opaque to every other tab — so its terminal
  // activity can record the recent after we leave the room.
  if (ours && f.payload?.inputId) trackQueuedInput(f.payload.inputId);
  r.pendingOpen = null;
  if (r.live && !r.live.terminal) r.live = null;
  r.settling = false;
  recovery.sync();
  loadInfo(r);
  loadInputs(r);
}

function onOpened(f) {
  const req = requests.get(f.requestId);
  if (!req) {
    // A watcher replays the opening frame of a turn another command or
    // channel started — adopt the server's clock for its timer.
    const r = state.rooms[f.conversationId];
    if (r?.live && !r.live.terminal && r.live.turnId === f.turnId) { applyFrame(r.live, f); takeHonesty(r.live, f.payload); noteFrame(r, f); emit(); }
    return;
  }
  let r = room(req.key);
  if (!r.id) {
    // A fresh view just got its server-minted id: move it under that key.
    // minted keeps what a failed first send must hand back to the home view.
    const projectId = req.projectId || '';
    const moved = { ...r, key: f.conversationId, id: f.conversationId, info: null, infoStatus: 'loading',
      openingProjectId: projectId, draftBrowserId: '', minted: { projectId, browserId: r.draftBrowserId || '' } };
    // A first send the stale-pick correction rewrote opens on the default,
    // but the spread above hands the minted room the draft's sel — the dead
    // pick — which would keep showing and sending it. While the inherited
    // pick still holds exactly the stale binding captured at send, point it
    // at the binding the turn opened with; workspace, persona, and any pick
    // the owner made since all fail or survive the field match untouched.
    const rec = req.reconcile;
    const b = moved.sel;
    if (rec && b && b.runtime === rec.from.runtime && b.agentId === rec.from.agentId
      && b.providerId === rec.from.providerId && b.modelId === rec.from.modelId
      && b.effort === rec.from.effort && b.upstream === rec.from.upstream) {
      moved.sel = { ...b, providerId: rec.to.providerId, modelId: rec.to.modelId, effort: rec.to.effort, upstream: rec.to.upstream };
    }
    state.rooms[f.conversationId] = moved;
    noteRooms([f.conversationId]);
    state.rooms[FRESH] = blankRoom(FRESH, null);
    // The address change is a task away, and the home renders again in this
    // frame — with a brand-new fresh room, which would flash its empty state
    // under the message just sent. HomeView draws this room's transcript
    // instead until applyRoute takes over.
    state.mintingRoom = moved;
    req.key = f.conversationId;
    r = moved;
    state.newProjectId = '';
    if (state.route.view === 'home') navigate('#/c/' + encodeURIComponent(f.conversationId));
    loadInfo(r, { created: true });
  }
  r.live = newTurn({
    turnId: f.turnId, requestId: f.requestId, conversationId: f.conversationId,
    kind: req.kind === 'send' ? 'send' : 'edit', startedAt: f.payload?.startedAt,
    steerable: f.payload?.steerable,
  });
  r.live.lastSeq = 0;
  r.agentTime = null;
  takeHonesty(r.live, f.payload);
  r.live.userText = req.kind === 'send' || req.kind === 'edit' ? req.text : null;
  r.live.userRefs = req.kind === 'send' ? r.pendingOpen?.references || null : null;
  r.live.userFiles = req.kind === 'send' ? r.pendingOpen?.files || null : req.kind === 'edit' ? r.pendingOpen?.attachments || null : null;
  r.live.userAnnotations = req.kind === 'edit' ? r.pendingOpen?.annotations || null : null;
  r.live.editOf = req.kind === 'edit' ? r.pendingOpen?.messageId : null;
  r.pendingOpen = null;
  r.failureDismissed = null;
  if (req.kind === 'resume') {
    r.failed = null;
  }
  // A live turn turns every native command off for the room.
  loadCommands(r, { force: true });
  refreshConversationsSoon();
  recovery.sync();
  emit();
}

function onError(f) {
  const req = f.requestId && requests.get(f.requestId);
  requests.delete(f.requestId);
  if (!req) { toast(f.message || 'The server rejected a command.', 'error'); return; }
  if (req.kind === 'cancel') {
    const live = state.rooms[req.key]?.live;
    if (live?.turnId === req.turnId) live.canceling = false;
    toast(f.message || 'The server rejected the command.', 'error');
    return;
  }
  const r = room(req.key);
  if (req.kind === 'send' || req.kind === 'edit' || req.kind === 'resume') {
    const mine = r.pendingOpen?.requestId === f.requestId ? r.pendingOpen : null;
    if (mine) r.pendingOpen = null;
    if (req.kind === 'send') restoreDraft(r, req.text, mine?.references, mine?.files);
  } else if (req.kind === 'steer') {
    const s = r.steers.find((x) => x.inputId === f.requestId);
    if (s && f.code === 'outcome_unknown') {
      // The server could not prove the acceptance either way: the words
      // stay on the tray as undelivered — never a draft, never a queue
      // post, never a resend. The refreshes let the queue and history
      // show whatever the record turned out to be.
      s.state = 'unknown';
      loadInputs(r);
      loadHistory(r);
      toast(f.message || 'The server rejected the command.', 'error');
      emit();
      return;
    }
    if (s) r.steers = r.steers.filter((x) => x !== s);
    // Never accepted: one durable queue post, and no toast. The server
    // stored nothing and does not also queue. A refusal the post cannot
    // place falls through to the error — the post restores the draft
    // itself when the room refuses it.
    if (s && steerUnaccepted(f) && queueAccepted(r, {
      text: s.text, references: s.references || [], files: s.files || [],
    })) return;
    if (s) restoreDraft(r, s.text, s.references, s.files);
  } else if (req.kind === 'recall') {
    const s = r.steers.find((x) => x.inputId === req.inputId);
    if (s) {
      s.recalling = false;
      // The recall failed, so nothing was withdrawn — the record keeps
      // its real status and delivers or not on its own. While its turn
      // still lives the row stays pending and the recall can be retried;
      // after terminal pending is a stale word, so the row leaves the
      // tray the way a handed-off steer does and the queue and history
      // show where the input landed. The failure never reads as a
      // withdrawal.
      if (!(r.live && !r.live.terminal && r.live.turnId === s.turnId)) {
        r.steers = r.steers.filter((x) => x !== s);
      }
    }
  } else if (req.kind === 'watch') {
    if (r.live && !r.live.terminal) { r.live = null; r.infoPending = false; loadHistory(r); }
  }
  toast(f.message || 'The server rejected the command.', 'error');
  emit();
}

function onResync(f) {
  const req = requests.get(f.requestId);
  requests.delete(f.requestId);
  const r = req ? room(req.key) : state.rooms[f.conversationId];
  if (!r) return;
  const p = f.payload || {};
  if (r.live?.turnId !== f.turnId || r.live.terminal) return;
  if (p.turn === 'active') {
    // The snapshot may not advance lastSeq, but it still moves the room's
    // state: an idle answer captured before it can no longer retire the
    // live copy.
    r.activityVersion = (r.activityVersion || 0) + 1;
    // A journal gap lands here: the server's own snapshot rebuilds what
    // streamed, the clock rides with it, and the live tail keeps
    // appending after it. When the bound trimmed earlier output — or no
    // snapshot came at all — say so instead of faking completeness.
    if (p.startedAt) r.live.startedAt = p.startedAt;
    takeHonesty(r.live, p);
    // The active snapshot carries the same declaration as turn.opened.
    // A snapshot that omits it does not invent one and does not clear one.
    if (p.steerable === true || p.steerable === false) r.live.steerable = p.steerable;
    if (p.phase) r.live.phase = { phase: p.phase.phase, retryAfterMs: p.phase.retryAfterMs, at: Date.now() };
    if (p.parts) {
      snapshotSegments(r.live, p.parts);
      if (p.dropped > 0) {
        r.live.segments.unshift({
          id: `${r.live.turnId}:resync`, kind: 'resync',
          text: 'Some earlier live output is unavailable — the full record appears when the turn ends.',
        });
      }
    } else if (!r.live.segments.length) {
      r.live.segments.push({
        id: `${r.live.turnId}:resync`, kind: 'resync',
        text: 'Live output so far is unavailable — it appears when the turn ends.',
      });
    }
    for (const s of r.steers.filter((x) => x.turnId === f.turnId)) {
      const receipt = p.steering?.find((x) => x.inputId === s.inputId);
      if (receipt?.state === 'pending' || receipt?.state === 'claimed') s.state = 'pending';
      else if (receipt?.state === 'recalled' || receipt?.state === 'persisted') {
        r.steers = r.steers.filter((x) => x !== s);
        if (receipt.state === 'recalled') restoreDraft(r, s.text, s.references, s.files);
      } else s.state = 'unknown';
    }
  } else if (p.terminal && (p.turn === 'completed' || p.turn === 'failed')) {
    const terminal = { type: 'turn.' + p.turn, requestId: r.live.requestId, turnId: f.turnId, payload: p.terminal };
    applyFrame(r.live, terminal);
    onTerminal(r, terminal);
  } else {
    // The journal lost this turn but the room record may only be behind:
    // dropping the live here would lose a turn that is still running, so
    // the forced detail read decides — an idle record retires the live
    // through history, an active one keeps it.
    recovery.confirm(r);
  }
  emit();
}

// leadCouldMiss says a fusion lead's record lacks a side room it could
// have: the sidekick always could have one, the critic only when the
// fusion the lead runs — as the loaded list last read it — names one.
function leadCouldMiss(r) {
  if (!r.info[SIDES.sidekick.id]) return true;
  if (r.info[SIDES.critic.id]) return false;
  const fusion = (state.fusions?.items || []).find((f) => f.id === r.info.fusionId);
  return !!(fusion && sidePicked(fusion.critic));
}

function onActivity(f) {
  const p = f.payload || {};
  // A send this tab queued can finish after the owner left its room:
  // the terminal activity names the durable input and the dispatched
  // binding, which is the recent the unwatched turn earned. Consume it
  // before the room lookup — the room may be unknown or unopened here,
  // and navigation must not matter. An input this tab never queued, a
  // queue acceptance, and an opened edge record nothing.
  if ((p.state === 'completed' || p.state === 'failed') && p.inputId && queuedInputs.has(p.inputId)) {
    untrackQueuedInput(p.inputId);
    if (p.binding && claimRecentTurn(f.turnId) && !state.rooms[f.conversationId]?.info?.comboId) recordRecentBinding(p.binding);
  }
  refreshConversationsSoon();
  // A fusion peer's turn moving changes the other room's tray row. The peer
  // is often a room this tab never opened, so each side finds it by the id
  // its own record names; a lead whose first handoff is opening a side
  // right now does not name it yet, and reads its own record again to learn
  // it — for the critic only when the fusion it leads actually has one, so
  // a lead without a critic does not re-read on every other room's activity.
  for (const room of Object.values(state.rooms)) {
    if (room.id === f.conversationId || !room.info) continue;
    if (parentOf(room.info) === f.conversationId) { loadLead(room); continue; }
    if (!room.info.fusionId) continue;
    if (room.info[SIDES.sidekick.id] === f.conversationId) loadSide(room, 'sidekick');
    else if (room.info[SIDES.critic.id] === f.conversationId) loadSide(room, 'critic');
    else if (state.route.id === room.id && leadCouldMiss(room)) loadInfo(room, { force: true });
  }
  const r = state.rooms[f.conversationId];
  if (!r) return;
  // Every activity notice moves the room's state version, including the
  // ones this tab ignores below: a detail read in flight captured the old
  // version, so its idle answer can no longer retire the live copy.
  r.activityVersion = (r.activityVersion || 0) + 1;
  if (p.state === 'opened') r.failureDismissed = null;
  // Whatever the state change, the room's stored answers may have moved
  // — a turn opening or ending writes the record and usually history.
  r.infoStale = true;
  if (p.state !== 'opened') r.histStale = true;
  // A turn starting or ending changes what the room's commands may do; the
  // next open (or the visible-room read below) asks again.
  r.catalogAt = 0;
  const ours = p.requestId && requests.has(p.requestId);
  if (ours || r.live?.turnId === f.turnId) return;
  if (p.state === 'opened' && !r.live && !r.pendingOpen && state.route.view === 'chat' && state.route.id === r.id) {
    recovery.attach(r, { id: f.turnId, kind: p.kind });
    // Show the prompt the turn answers as soon as it is readable; the
    // notice can beat the server's write, and the turn's first streamed
    // frame reads again when it does.
    readLivePrompt(r);
  }
  // Only the room on screen refetches; every other room reloads when it
  // is opened. A terminal state means the turn wrote its messages —
  // stale alone does not show them here, so the visible room reloads.
  if (p.state !== 'opened' && !r.live && state.route.view === 'chat' && state.route.id === r.id) {
    loadInfo(r);
    // A room whose queue was announced waiting lands here too, and this is the
    // read that covers it when the drain notice never comes (a job that dies
    // with its worker, a server that stops): the frame marks history stale, so
    // the read happens even when the last one was moments ago.
    loadHistory(r);
    // The room is idle again, so its commands are available again.
    loadCommands(r, { force: true });
  }
}

async function onTerminal(r, f) {
  requests.delete(f.requestId);
  const p = f.payload || {};
  // The terminal's binding is the server-validated route that ran — the
  // only moment a model becomes a recent. Queue accepts, turn.opened,
  // and terminals without a binding (refused or pre-dispatch) record
  // nothing; a replayed terminal or its activity mirror rewrites the
  // same turn's claim, never a second record. A combo picked the model its
  // turn ran on, not the owner.
  if (p.binding && claimRecentTurn(f.turnId) && !r.info?.comboId) recordRecentBinding(p.binding);
  // A live session's options differ from the agent's probe, so the list the
  // controls show is read again once the turn that used it ends.
  loadAgentOptions(r, { force: true });
  const live = r.live;
  // This outcome is a new occurrence, whatever was dismissed before it.
  r.failureDismissed = null;
  // A replayed terminal can confirm a retry whose opening reply was lost.
  const unconfirmed = r.unconfirmedRetry;
  if (unconfirmed && unconfirmed.requestId === f.requestId) {
    if (r.failed === unconfirmed.failure) r.failed = null;
    r.unconfirmedRetry = null;
  }
  // A pending or claimed steer is the server's next turn. This tab does not
  // put that text or its files back in the draft, does not toast, and does
  // not send it. An explicit recall still returns that one input. A steer
  // this snapshot does not name stays on the tray until its answer.
  const handedOff = [];
  for (const s of [...(p.steering || [])].reverse()) {
    const mine = r.steers.find((x) => x.inputId === s.inputId);
    // A recall still in flight owns its row until the answer lands: the
    // snapshot's pending word predates the withdrawal, and handing the
    // row off — or dropping it — would lose text a committed recall is
    // about to restore.
    if (!mine || mine.recalling) continue;
    // An unproven acceptance keeps its tray row — the journal's word for
    // it is unknown too, and neither a draft nor a resend may stand in
    // for what the record might still deliver.
    if (s.state === 'unknown' || mine.state === 'unknown') {
      mine.state = 'unknown';
      continue;
    }
    if (s.state === 'recalled') restoreDraft(r, mine.text, mine.references, mine.files);
    else if (s.state === 'pending' || s.state === 'claimed') handedOff.push(mine);
    r.steers = r.steers.filter((x) => x !== mine);
  }
  // A command can still be in flight after this snapshot. Keep the tray row
  // until that answer arrives: an unaccepted steer is queued from the error,
  // and any other rejection still restores the draft.
  orphanSteers(r, live?.turnId);

  if (f.type === 'turn.failed' && r.minted && live?.kind === 'send' && p.userMessagePersisted === false) {
    // The server drops a thread whose first message it never saved, so
    // there is nothing to open: the message and the choices go back to the
    // home composer, where the send began.
    const home = freshRoom();
    home.sel = { ...r.sel, ...home.sel };
    prependDraft(home, r.draft, r.refs, r.files);
    home.quotes = [...r.quotes, ...home.quotes];
    restoreDraft(home, live.userText, live.userRefs, live.userFiles);
    home.steers = [...r.steers, ...home.steers];
    // The room is gone, so the server has no next turn to run. The inputs it
    // would have taken come home with the draft.
    for (const s of handedOff) restoreDraft(home, s.text, s.references, s.files);
    for (const s of r.steers) {
      const req = requests.get(s.inputId);
      if (req) req.key = home.key;
    }
    state.newProjectId = r.minted.projectId;
    if (!home.draftBrowserId && r.minted.browserId) home.draftBrowserId = r.minted.browserId;
    if (home.pane === undefined) home.pane = r.pane;
    home.browserSeen = r.browserSeen;
    home.browserAgentShown = r.browserAgentShown;
    delete state.rooms[r.id];
    // The address, not the route: the route follows the address one task
    // later, and a failure can land in between.
    if (location.hash === '#/c/' + encodeURIComponent(r.id)) navigate('#/');
    if (p.status !== 408) toast(p.message || 'The turn failed.', 'error');
    refreshConversationsSoon();
    emit();
    return;
  }
  r.minted = null;
  // The admission is over: the refresh below reads authoritatively, so a
  // 404 now means the record is really gone rather than still landing.
  r.infoPending = false;
  if (f.type === 'turn.failed') {
    // Never started: the server took no user line for this turn.
    const unstarted = p.userMessagePersisted === false;
    // Leaving: the server is going away, so it cannot say the prompt failed —
    // whatever ran is in history, and a card here would offer work already done.
    const leaving = p.status === 503 && p.code === 'unavailable';
    if (live?.kind === 'send' && (live.userText || live.userFiles?.length) && unstarted) {
      restoreDraft(r, live.userText, live.userRefs, live.userFiles);
    }
    if (p.status === 408) {
      // A bare user stop is not a failure. An agent hold on the same
      // terminal keeps the class quartet so honestyCard can name the cause
      // beside the transcript's "— interrupted" divider.
      if (p.agentClass) {
        r.failed = { status: p.status, code: p.code, message: p.message || '' };
        takeHonesty(r.failed, p);
        if (p.userMessagePersisted === true) r.failed.userMessagePersisted = true;
      } else {
        r.failed = null;
      }
      if (!live?.canceling) toast((p.agentClass && p.agentMessage) || 'Turn was interrupted.', 'info');
    } else if (p.code === 'agent_unavailable') {
      // The room's stored agent is gone. The code is the whole rule: the card
      // names it, nothing is retried on the same binding, and nothing falls
      // back to a provider. The draft comes back because the server took no
      // line for this turn (restoreDraft above), and no toast repeats a
      // sentence the card already shows.
      r.failed = { status: p.status, code: p.code, message: p.message || '' };
      if (p.afterText === true) r.failed.afterText = true;
    } else if (unstarted || leaving) {
      // Say it once, keep the draft, and leave no failure card (and no Retry)
      // for a turn the server never ran to completion.
      toast((p.agentClass && p.agentMessage) || p.message || (leaving ? 'The server restarted before the turn finished.' : 'The turn never started.'), leaving ? 'warning' : 'error');
      r.failed = null;
    } else {
      r.failed = { status: p.status, code: p.code, message: p.message || '' };
      if (p.afterText === true) r.failed.afterText = true;
      if (p.agentClass) {
        takeHonesty(r.failed, p);
        if (p.userMessagePersisted === true) r.failed.userMessagePersisted = true;
      }
    }
  }
  if (f.type === 'turn.completed' && r.info?.runtime === 'agent') r.agentTime = agentTimeSeconds(p.promptedAt, p.lastUpdateAt);
  else if (f.type === 'turn.failed') r.agentTime = null;
  r.settling = true;
  // The turn wrote history — or, on a failed send that never persisted,
  // wrote nothing. The loaders dedupe and TTL-gate, so the activity
  // notice that follows folds into this same refresh instead of firing
  // again.
  r.infoStale = true;
  r.histStale = true;
  r.ctxStale = true;
  const wroteNothing = f.type === 'turn.failed' && p.userMessagePersisted === false;
  emit();
  // The history refresh owns retiring the live turn: its publish drops the
  // live copy in the same update that lands the persisted one, so the turn
  // never paints twice. A read that fails keeps the live transcript so the
  // watched output is not lost; a send that wrote nothing has no history
  // to wait for and still clears here — the exact turn only, so a newer
  // live turn that opened during the refresh is never touched.
  if (!wroteNothing) r.settleLive = live && live.turnId === f.turnId ? live : null;
  await (wroteNothing ? loadInfo(r) : Promise.all([loadInfo(r), loadHistory(r)]));
  if (wroteNothing && r.live === live) r.live = null;
  r.settling = false;
  recovery.sync();
  if (!wroteNothing) fetchContext(r, { keepLive: true, force: true });
  // The room is idle again: its native commands come back on.
  loadCommands(r, { force: true });
  refreshConversationsSoon();
  emit();
}

// ---------- fusion sides ----------

// fusionPeerState is what a fusion row says about its peer — a lead's
// side or a side's lead — read from the peer room's own record:
// working while a turn runs there, how many handoffs wait behind it, stopped
// when its last turn was interrupted, failed when its last turn failed,
// idle otherwise. An unread record says nothing yet.
export function fusionPeerState(info) {
  if (!info) return { word: '', tone: 'faint' };
  if (info.lifecycle === 'approval') return { word: 'Waiting on you', tone: 'warn' };
  if (info.turnActive || info.activeTurnId) return { word: 'Working', tone: 'accent', busy: true };
  if (info.waiting > 0) return { word: `${info.waiting} waiting`, tone: 'muted' };
  if (info.lifecycle === 'interrupted') return { word: 'Stopped', tone: 'warn' };
  if (info.lifecycle === 'failed') return { word: 'Failed', tone: 'bad' };
  return { word: 'Idle', tone: 'faint' };
}

// fusionPeerElapsed is the peer turn's start when its row carries a clock
// — Working or Waiting on you with the record's activeTurnStartedAt — and
// 0 otherwise. The row renders it and the tray's one timer reads the same
// answer for every peer, so the two never disagree about a timed row.
export function fusionPeerElapsed(info) {
  if (!info) return 0;
  const live = info.turnActive || info.activeTurnId || info.lifecycle === 'approval';
  if (!live) return 0;
  const t = Date.parse(info.activeTurnStartedAt || '');
  return Number.isFinite(t) ? t : 0;
}

// loadPeer reads one fusion peer's room record for a tray row: field names
// the peer's id on this room's info (a side's id on a lead, its `of` mark
// on a side room) and slot is where the answer lands. A need that lands
// mid-read is answered by one more read, never by the older answer; a
// failed read keeps the last known state.
async function loadPeer(r, field, slot) {
  const flight = slot + 'Flight';
  const again = slot + 'Again';
  if (r[flight]) { r[again] = true; return; }
  r[flight] = true;
  try {
    do {
      r[again] = false;
      const id = r.info?.[field];
      if (!id) break;
      try {
        const info = await api.conversation(id);
        if (r.info?.[field] === id) r[slot] = info;
      } catch { /* the row keeps what it last knew */ }
      emit();
    } while (r[again]);
  } finally {
    r[flight] = false;
  }
}

// loadSide reads the lead's record for one of its side rooms — the
// sidekick's or the critic's — for that role's tray row.
export function loadSide(r, role) {
  const side = SIDES[role];
  return side ? loadPeer(r, side.id, role) : Promise.resolve();
}

// loadLead reads the record of the room r belongs to — a side room's lead,
// or NusaBoss for its watch room — for its tray.
export function loadLead(r) {
  const field = parentField(r.info);
  return field ? loadPeer(r, field, 'lead') : Promise.resolve();
}

// stopSide is the owner's cancel of this lead's attached side of role —
// the exact room id the row named, so a stale row cannot stop a
// replacement. On success the peer re-reads; the turn's own durable
// notifications carry the terminal outcome, never an optimistic "stopped"
// here. A refusal toasts the server's reason.
export async function stopSide(r, role) {
  const side = SIDES[role];
  if (!side) return;
  const id = r.info?.[side.id];
  if (!id || r.sideStopping?.[role]) return;
  r.sideStopping = { ...(r.sideStopping || {}), [role]: true };
  emit();
  try {
    await api.stopSide(r.id, id);
    await loadSide(r, role);
  } catch (err) {
    toast(`Could not stop the ${side.noun.toLowerCase()}: ` + errorText(err), 'error');
  } finally {
    r.sideStopping = { ...(r.sideStopping || {}), [role]: false };
    emit();
  }
}

// ---------- approvals ----------

// answerApproval sends the owner's decision on a permission request. The
// card settles when the turn reports the request resolved.
export async function answerApproval(r, seg, optionId) {
  if (seg.status !== 'pending' || seg.answering) return;
  seg.answering = optionId;
  emit();
  try {
    await api.answerApproval(r.id, seg.request.id, optionId);
  } catch (err) {
    seg.answering = false;
    if (err.status === 404) seg.status = 'withdrawn';
    toast('Could not send your answer: ' + errorText(err), 'error');
  }
  emit();
}

// answerElicitation sends the owner's reply to an agent's request for
// input: accept (with the form's content), decline, or cancel. A 400 is a
// field the form got wrong; the card stays open to fix it.
export async function answerElicitation(r, seg, action, content) {
  if (seg.status !== 'pending' || seg.answering) return false;
  seg.answering = action;
  seg.error = '';
  emit();
  try {
    await api.answerElicitation(r.id, seg.request.id, action === 'accept' && content ? { action, content } : { action });
    return true;
  } catch (err) {
    seg.answering = false;
    if (err.status === 404) seg.status = 'withdrawn';
    else if (err.status === 400) seg.error = errorText(err);
    else toast('Could not send your answer: ' + errorText(err), 'error');
    return false;
  } finally {
    emit();
  }
}

// ---------- message feedback ----------

// rateReply stores the owner's verdict on one stored reply: the PUT's
// answer replaces the message's feedback field, so the rating the
// transcript draws is always the server's word — a refused write changes
// nothing and the error reaches the caller.
export async function rateReply(r, msgId, verdict, reason) {
  const m = (r.messages || []).find((x) => x.id === msgId);
  if (!m) throw new ApiError(0, 'missing_message', 'That reply is no longer in this thread.');
  m.feedback = await api.rateMessage(r.id, msgId, verdict, reason);
  emit();
}

// clearReplyRating removes the reply's rating the same way.
export async function clearReplyRating(r, msgId) {
  const m = (r.messages || []).find((x) => x.id === msgId);
  if (!m) return;
  await api.unrateMessage(r.id, msgId);
  m.feedback = null;
  emit();
}

// ---------- room management ----------

export async function rename(r, title) {
  try {
    applyRoomInfo(await api.annotate(r.id, { title }));
    refreshConversationsSoon();
  } catch (err) { toast('Rename failed: ' + errorText(err), 'error'); }
  emit();
}

// annotateRoom pins a thread or moves it between projects from anywhere
// (the sidebar works on threads that may not be open). It answers whether
// the change landed; a failure was already told in a toast.
export async function annotateRoom(id, patch) {
  // A room's metadata write is a job behind that room's turn, so on a busy thread
  // the answer can be minutes away. The row says Saving… meanwhile, not silence.
  state.writing[id] = (state.writing[id] || 0) + 1;
  emit();
  let ok = false;
  try {
    applyRoomInfo(await api.annotate(id, patch));
    ok = true;
  } catch (err) { toast('Could not update the thread: ' + errorText(err), 'error'); }
  finally {
    if (--state.writing[id] <= 0) delete state.writing[id];
    emit();
  }
  return ok;
}

export async function removeRoomById(id) {
  const r = room(id);
  await removeRoom(r);
}

// removeRoom deletes a thread. The server stops the room's running turn first,
// and an agent can take seconds to answer that, so the thread shows as being
// deleted at once (a second delete is not started), and a toast says so when
// it is taking a while. A thread the server no longer has is gone, which is
// what was asked for, so it is dropped like any other.
export async function removeRoom(r) {
  if (state.deleting.includes(r.id)) return;
  state.deleting = [...state.deleting, r.id];
  emit();
  let notice = null;
  const slow = setTimeout(() => { notice = toast('Deleting thread…', 'info', 0); }, 400);
  let failure = null;
  try {
    await api.remove(r.id);
  } catch (err) {
    if (!(err instanceof ApiError && err.status === 404)) failure = err;
  }
  clearTimeout(slow);
  if (notice !== null) dismissToast(notice);
  state.deleting = state.deleting.filter((id) => id !== r.id);
  if (failure) {
    toast('Delete failed: ' + errorText(failure), 'error');
    emit();
    return;
  }
  forgetThread(r.id);
  emit();
}

// deleteAllRooms purges every thread and its artifacts server-side, then
// drops everything the client held for them — open rooms, drafts, the
// list — and navigates home. The server confirmed nothing survives; the
// client must not pretend otherwise either.
export async function deleteAllRooms() {
  const res = await api.deleteAllConversations();
  state.rooms = {};
  state.convs = { items: [], total: 0, hasMore: false, status: 'loading', error: null, more: false };
  state.projectThreads = {};
  state.channelRooms = { status: 'idle', items: [], error: null, total: 0 };
  if (automationRoomsCtl) {
    automationRoomsCtl.dispose();
    automationRoomsCtl = null;
    automationRoomsLoaded = false;
    automationRoomsGeneration++;
    automationTotal = 0;
    automationLastMore = false;
    state.automationRooms = { status: 'idle', items: [], error: null, total: 0, hasMore: false, more: false, windowStart: 0 };
  }
  navigate('#/');
  loadProjects();
  loadConversations();
  loadAutomationRooms();
  emit();
  return res;
}

// forgetThread drops a deleted thread from everything that lists or holds it —
// the main list, every project's own list, the open room — and asks the server
// for the counts, which those lists do not carry.
function forgetThread(id) {
  writes++;
  delete state.rooms[id];
  if (state.convs.items.some((c) => c.id === id)) state.convs.total = Math.max(0, state.convs.total - 1);
  state.convs.items = state.convs.items.filter((c) => c.id !== id);
  state.projectThreads = Object.fromEntries(Object.entries(state.projectThreads).map(([pid, list]) => [pid, list.filter((c) => c.id !== id)]));
  state.channelRooms = { ...state.channelRooms, items: state.channelRooms.items.filter((c) => c.id !== id) };
  if (automationRoomsCtl) {
    const rows = automationRoomsCtl.getState().rows;
    if (rows.some((x) => x.id === id)) {
      const deep = rows.length > AUTOMATION_PAGE;
      automationRoomsCtl.updateItem(id, () => null);
      void refreshAutomationRooms(deep);
    }
  }
  if (state.route.id === id) navigate('#/');
  loadProjects();
  loadConversations();
  loadChannelRooms();
}

// ---------- native commands ----------

// runCommand runs one native command on the room. A command is an action, not
// a turn: no message is written and no turn frame is sent. The server owns
// every precondition; the client refuses only what the room's catalog already
// says is unavailable. A refusal — local or from the server — keeps the draft,
// and only a 200 spends it. draft is the text that was submitted, so a draft
// the owner rewrote while the command ran is left alone.
export async function runCommand(r, name, args = '', text = '') {
  const line = String(text || `/${name}${args ? ' ' + args : ''}`).trim();
  // Refused before it ever started: nothing ran, so a command that came from
  // the composer goes straight back to it — the owner never loses the text.
  // (A command run from the header carries no text of its own.)
  const refuse = (why) => {
    toast(why, 'info');
    if (text) { restoreCommandText(r, line); emit(); }
    return false;
  };
  if (!r.id) {
    const row = catalogRow(r, name);
    return refuse(row?.reason || 'Send a message first.');
  }
  if (r.command) return refuse(`/${r.command.name} is still running.`);
  const row = catalogRow(r, name);
  if (row && row.enabled === false) return refuse(row.reason || `/${name} is not available in this thread.`);
  // The receipt: what was sent, still running (or failed), and whether a retry
  // makes sense. A command is an action with no turn behind it, so this is the
  // only thing that says it is working.
  r.command = { name, text: line, args, phase: 'running', error: '', retry: true, startedAt: Date.now() };
  emit();
  let ok = false;
  try {
    let res;
    try {
      res = await api.runCommand(r.id, { name, args, confirm: false });
    } catch (err) {
      // A destructive command asks first: the dialog is the `confirm: true` the
      // server wants, and cancelling puts the word back where it came from.
      if (!(err instanceof ApiError && err.status === 409 && err.code === 'confirmation_required')) throw err;
      if (!await confirmCommand(name)) {
        r.command = null;
        restoreCommandText(r, line);
        emit();
        return false;
      }
      res = await api.runCommand(r.id, { name, args, confirm: true });
    }
    await applyCommand(r, res?.command || name, res?.conversation || null);
    ok = true;
  } catch (err) {
    // A refusal that names the room's state — busy, unavailable — also means
    // the catalog is out of date; read it again for the next attempt.
    if (err instanceof ApiError && err.status === 409) loadCommands(r, { force: true });
    settleCommandFailure(r, line, err);
  } finally {
    if (r.command?.phase !== 'failed') r.command = null;
    emit();
  }
  loadCommands(r, { force: true });
  return ok;
}

// restoreCommandText puts a command the room did not take back at the head of
// the draft, cursor at the end, where it can be sent again or edited — never
// pushed into text the owner was already writing.
function restoreCommandText(r, line) {
  if (!line) return;
  r.draft = r.draft ? line + '\n' + r.draft : line;
  r.caret = line.length;
}

// settleCommandFailure decides where a refused command's text goes. A refusal
// that names its reason (400/409 with a code) is final: if the box is free the
// text goes back to it, otherwise the receipt stays and offers Retry. Anything
// else — a dropped socket, a 5xx without a code — leaves the outcome unknown,
// so the text goes back when the box is free and the receipt says so (no
// Retry: resending an unknown action could run it twice).
function settleCommandFailure(r, line, err) {
  // The server answered and named a reason (any 4xx): the command did not run,
  // and saying so is final. Anything else — a dropped socket, a 5xx — leaves
  // the outcome unknown.
  const named = err instanceof ApiError && err.status >= 400 && err.status < 500;
  const message = err instanceof ApiError ? err.message : errorText(err);
  const boxFree = !String(r.draft || '').trim();
  if (named) {
    if (boxFree) {
      r.command = null;
      restoreCommandText(r, line);
      toast(message, 'error');
      return;
    }
    r.command = { ...r.command, phase: 'failed', error: message, retry: true };
    return;
  }
  if (boxFree) {
    r.command = null;
    restoreCommandText(r, line);
    toast(`Could not confirm ${line} — check the thread.`, 'error');
    return;
  }
  r.command = { ...r.command, phase: 'failed', error: message, retry: false };
}

// retryCommand runs a failed receipt's command again, once.
export function retryCommand(r) {
  const c = r.command;
  if (!c || c.phase !== 'failed' || !c.retry) return;
  r.command = null;
  runCommand(r, c.name, c.args, c.text);
}

// dismissCommand clears a failed receipt without resending it.
export function dismissCommand(r) {
  if (r.command?.phase !== 'failed') return;
  r.command = null;
  emit();
}

// confirmCommand asks before a destructive command runs. The answer is the
// `confirm: true` the server requires; a chat ingress sends the word itself.
function confirmCommand(name) {
  if (name === 'clear') {
    return askConfirm({
      title: 'Clear this thread?',
      body: 'Every message, fold, and tool output in this thread is removed. The thread keeps its model, workspace, project, and label; its agent session starts fresh.',
      confirm: 'Clear',
      danger: true,
    });
  }
  return askConfirm({ title: `Run /${name}?`, body: 'This cannot be undone.', confirm: 'Run', danger: true });
}

// applyCommand settles what a command did. Compaction and clearing leave the
// room in place and reload what they rewrote; a fork answers with the new room,
// which is listed and opened.
async function applyCommand(r, name, info) {
  if (name === 'fork') {
    if (!info?.id) throw new ApiError(0, 'invalid_response', 'The server did not return the forked thread.');
    // The fork's projection is already in hand, so its header paints before
    // its reads land. The lists (threads, projects) learn about it too.
    const next = room(info.id);
    next.info = info;
    next.infoStatus = 'ready';
    next.infoAt = Date.now();
    next.infoStale = false;
    refreshConversationsSoon();
    navigate('#/c/' + encodeURIComponent(info.id));
    openRoom(info.id);
    toast('Thread forked.');
    return;
  }
  if (info) {
    r.info = info;
    r.infoStale = false;
    r.infoAt = Date.now();
  }
  if (name === 'clear') {
    // The room's identity stays; its history, folds, and tool output are gone.
    r.messages = [];
    r.failed = null;
    r.histStale = true;
    r.ctxStale = true;
    await loadHistory(r);
    fetchContext(r, { force: true });
    return;
  }
  // compact: the checkpoint the room's worker wrote.
  r.histStale = true;
  await loadHistory(r);
  fetchContext(r, { force: true });
}

// ---------- quoting a selection ----------

// QUOTE_LIMIT caps how much of a selection one quote carries.
export const QUOTE_LIMIT = 4000;

// quoteBlock writes selected transcript text as a Markdown blockquote: "> "
// before each line, a bare ">" for a blank one, cut at QUOTE_LIMIT.
export function quoteBlock(text) {
  let t = String(text || '').replace(/\r\n?/g, '\n').replace(/\u00a0/g, ' ').trim();
  if (!t) return '';
  if (t.length > QUOTE_LIMIT) t = t.slice(0, QUOTE_LIMIT).trimEnd() + '…';
  return t.split('\n').map((l) => (l.trim() ? '> ' + l.trimEnd() : '>')).join('\n');
}

// addQuote puts a passage on r's draft as a quote with the owner's reply
// to it (which may be empty), and hands the composer the focus. from is
// the thread the passage came from when that is not r.
export function addQuote(r, text, reply = '', from = null) {
  if (!quoteBlock(text)) return false;
  r.quotes = [...r.quotes, { key: newRequestId(), text: text.trim(), reply: reply.trim(), from }];
  r.caret = r.draft.length;
  emit();
  return true;
}

export function removeQuote(r, key) {
  r.quotes = r.quotes.filter((q) => q.key !== key);
  emit();
}

// quotedDraft is the message a draft sends with its quotes: each quote as
// a Markdown blockquote — after a link to its thread when it came from
// another — with its reply below it, all ahead of the draft's text. The
// draft's selections move with the text they point into.
export function quotedDraft(quotes, text, refs = []) {
  const head = quotes.map((q) => [
    q.from && `From [${q.from.title.replace(/[\\[\]]/g, '\\$&')}](/#/c/${encodeURIComponent(q.from.id)}):`,
    quoteBlock(q.text),
    q.reply,
  ].filter(Boolean).join('\n\n')).join('\n\n');
  if (!head) return { text, refs };
  const lead = text.trim() ? head + '\n\n' : head;
  return { text: lead + text, refs: refs.map((x) => ({ ...x, start: x.start + lead.length, end: x.end + lead.length })) };
}

// startSideChat opens the new-thread composer for a conversation about
// text without adding to origin: the same runtime (agent, or provider,
// model, effort and upstream pin), the same project or folder, and text as
// a quote — with the owner's reply, if any — that links back to origin.
// Nothing runs until the owner sends; a draft the new-thread composer held
// is replaced, with an undo.
export function startSideChat(origin, text, reply = '') {
  if (!quoteBlock(text) || !origin.id) return false;
  const home = freshRoom();
  if (isBusy(home)) {
    toast('A new thread is still starting — try again in a moment.', 'info');
    return false;
  }
  const s = selection(origin);
  const projectId = origin.info?.projectId || '';
  const title = origin.info?.title || 'Untitled thread';
  const prior = { draft: home.draft, refs: home.refs, lostRefs: home.lostRefs, files: home.files, quotes: home.quotes, sel: home.sel, sideOf: home.sideOf, projectId: state.newProjectId };
  home.sel = s.runtime === 'agent'
    ? { runtime: 'agent', agentId: s.agentId, modelId: s.modelId || undefined }
    : { runtime: 'harness', providerId: s.providerId, modelId: s.modelId, effort: s.effort, upstream: s.upstream };
  // A project thread works in the project's folders; a plain one in its own.
  // A room on a machine or in a container keeps it — the side chat runs there too.
  if (!projectId && s.workspace) home.sel.workspace = s.workspace;
  if (offComputer(s.environment) && s.environmentTargetId) {
    home.sel.environment = s.environment;
    home.sel.environmentTargetId = s.environmentTargetId;
  }
  state.newProjectId = projectId;
  home.draft = '';
  home.refs = [];
  home.lostRefs = [];
  home.files = [];
  home.quotes = [{ key: newRequestId(), text: text.trim(), reply: reply.trim(), from: { id: origin.id, title } }];
  home.sideOf = { id: origin.id, title };
  home.caret = 0;
  navigate('#/');
  if (prior.draft.trim() || prior.files.length || prior.quotes.length) {
    toast('Replaced the unsent new-thread draft.', 'info', 8000, { label: 'Undo', run: () => {
      if (isBusy(home)) return;
      Object.assign(home, { draft: prior.draft, refs: prior.refs, lostRefs: prior.lostRefs, files: prior.files, quotes: prior.quotes, sel: prior.sel, sideOf: prior.sideOf, caret: prior.draft.length });
      state.newProjectId = prior.projectId;
      emit();
    } });
  }
  return true;
}
