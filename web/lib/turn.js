// Turn projection: websocket frames → ordered segments, and persisted
// history → the same segment shapes, so the transcript renders live and
// stored turns through one path.
//
// Segment kinds: text | reasoning | tool | steer | user | approval | plan | elicitation | resync.

// STEER_INPUT is the DTO field a user message carries when a client request
// submitted it: the inputId of the turn.steer command that wrote it, or the
// durable acceptance id an ordinary send carries. It is the request/acceptance
// id — NOT a join key. The transcript joins a folded steer by the stored
// message's own id: a steer part's steerInput names it, and a live steer
// frame's recordId carries it. STEER is the server's own word on whether the
// line arrived as mid-turn steering.
export const STEER_INPUT = 'inputId';
export const STEER = 'steer';

// turnSeconds is how long a live turn has run on the server's clock: null until the
// server has said when it started (turn.opened), because a tab never invents a start.
export const turnSeconds = (t, now = Date.now()) => (t?.startedAt ? Math.floor((now - t.startedAt) / 1000) : null);

export function newTurn({ turnId, requestId, conversationId, kind, startedAt, steerable }) {
  const turn = {
    turnId, requestId, conversationId, kind,
    lastSeq: -1,
    segments: [],
    phase: null,          // { phase, retryAfterMs, at }
    usage: null,
    startedAt: startedAt || null,
    terminal: null,       // the terminal frame once it arrives
    n: 0,
  };
  // Only the wire's boolean. Absent stays absent: the client queues rather
  // than treating a missing field as permission to steer.
  if (steerable === true || steerable === false) turn.steerable = steerable;
  return turn;
}

const last = (t) => t.segments[t.segments.length - 1];

// toolParent is the run a subagent member belongs to. The only wire field is
// keys['acp.subagent.parent'] on the opening turn.tool_call, the same name the
// record uses. An empty value is absence. A frame field named parent is not a link.
function toolParent(p) {
  const linked = p?.keys?.['acp.subagent.parent'];
  return typeof linked === 'string' && linked !== '' ? linked : '';
}

function toolKeys(p) {
  return p?.keys && typeof p.keys === 'object' ? p.keys : null;
}

function settleTools(t, why, definitive = false) {
  for (const s of t.segments) {
    // A member is skipped for every settle, definitive or not: its run outlives
    // the step and the turn, and a missing result is not a failure. The skip
    // is the stored key from the opening frame, not a guess about the call.
    if (s.kind !== 'tool' || s.parent || s.status === 'success' || s.status === 'failed') continue;
    // A call that produced no result before the turn ended did not
    // succeed; an empty successful call gets an explicit tool_result and
    // never reaches this fallback. Model activity can resume while an
    // agent tool is still running, so only a step/turn end may fail it.
    if (!s.output && (s.status === 'requested' || s.status === 'streaming')) {
      if (!definitive) continue;
      s.status = 'failed';
    } else {
      s.status = toolFailed(s.output) ? 'failed' : 'success';
    }
    s.settled = why;
    // The clock stops with the row: a call the turn closed without a result
    // still ran for a while, and that is what its label says from now on.
    if (s.at && !s.took) s.took = Date.now() - s.at;
  }
}

// unpersisted is a segment the store does not hold yet: streamed text or
// reasoning, and a tool row still waiting for its result. One predicate, so
// the tail a retry may discard is one rule rather than a list of exceptions.
const unpersisted = (s) =>
  s.kind === 'text' || s.kind === 'reasoning' || (s.kind === 'tool' && s.status !== 'success' && s.status !== 'failed');

// dropUnpersisted trims the tail a failed attempt left behind, up to the
// first segment the store already has. Everything before it is history the
// retry continues from, not output it rewrites.
function dropUnpersisted(t) {
  let end = t.segments.length;
  while (end > 0 && unpersisted(t.segments[end - 1])) end--;
  if (end < t.segments.length) t.segments.length = end;
}

// applyFrame mutates `t`; replayed or doubled seq numbers are dropped.
export function applyFrame(t, f) {
  if (typeof f.seq === 'number') {
    if (f.seq <= t.lastSeq) return false;
    t.lastSeq = f.seq;
  }
  const p = f.payload || {};
  if (f.type !== 'turn.phase' && f.type !== 'turn.steer_ack' && f.type !== 'turn.steer_recalled') {
    if (t.phase && t.phase.phase !== 'reasoning') t.phase = null;
  }
  switch (f.type) {
    case 'turn.opened':
      // The server's admission clock — a watcher replays this frame and
      // adopts it, so the working timer survives the reattach. steerable is
      // the same declaration: true or false is written, and a missing field
      // is left missing.
      if (p.startedAt) t.startedAt = p.startedAt;
      if (p.steerable === true || p.steerable === false) t.steerable = p.steerable;
      break;
    case 'turn.delta': {
      const s = last(t);
      if (s?.kind === 'text') s.text += p.text || '';
      else { settleTools(t, 'Model activity resumed'); t.segments.push({ id: `${t.turnId}:${++t.n}`, kind: 'text', text: p.text || '' }); }
      if (t.phase?.phase === 'reasoning') t.phase = null;
      break;
    }
    case 'turn.reasoning': {
      const s = last(t);
      if (s?.kind === 'reasoning') s.text += p.text || '';
      else t.segments.push({ id: `${t.turnId}:${++t.n}`, kind: 'reasoning', text: p.text || '' });
      break;
    }
    case 'turn.phase': {
      t.phase = { phase: p.phase, retryAfterMs: p.retryAfterMs, at: Date.now() };
      // A retry re-runs a call that persisted nothing: everything the failed
      // attempt streamed is about to be streamed again by the next one. Drop
      // that tail now, or the two attempts splice into one answer.
      if (p.phase === 'retry_wait') dropUnpersisted(t);
      break;
    }
    case 'turn.tool_call': {
      // A later frame for the same call replaces its keys and does not add a
      // row. at stays the moment this tab first saw the call.
      const existing = t.segments.findLast((x) => x.kind === 'tool' && x.callId === p.callId);
      const keys = toolKeys(p);
      if (existing) {
        if (keys) {
          existing.keys = keys;
          existing.parent = toolParent({ keys });
        }
        if (typeof p.title === 'string' && p.title) existing.title = p.title;
        if (typeof p.kind === 'string' && p.kind) existing.toolKind = p.kind;
        if (typeof p.name === 'string' && p.name) existing.name = p.name;
        // A later frame carries what the call reads as now: an agent update can
        // replace the title and input the server derived it from.
        if (typeof p.description === 'string' && p.description) existing.description = p.description;
      } else {
        t.segments.push({
          id: `${t.turnId}:${++t.n}`, kind: 'tool', callId: p.callId, name: p.name, input: '', output: '',
          status: 'requested', parent: toolParent(p), keys, title: typeof p.title === 'string' ? p.title : '',
          toolKind: typeof p.kind === 'string' ? p.kind : '',
          description: typeof p.description === 'string' ? p.description : '', at: Date.now(),
        });
      }
      if (t.phase?.phase === 'reasoning') t.phase = null;
      break;
    }
    case 'turn.tool_input': {
      const s = t.segments.findLast((x) => x.kind === 'tool' && x.callId === p.callId);
      if (s) s.input += p.text || '';
      break;
    }
    case 'turn.tool_output': {
      const s = t.segments.findLast((x) => x.kind === 'tool' && x.callId === p.callId);
      if (s) {
        s.output += p.text || '';
        // A late chunk after a terminal result is still data, but it must
        // not put a finished row back into the running state. A member has
        // no verdict: a later chunk is the run continuing, even if a sweep
        // had marked the row.
        if (s.parent) {
          if (s.status !== 'success') s.status = 'streaming';
        } else if (s.status !== 'success' && s.status !== 'failed') s.status = 'streaming';
      }
      break;
    }
    case 'turn.tool_result': {
      const s = t.segments.findLast((x) => x.kind === 'tool' && x.callId === p.callId);
      if (s) {
        s.status = p.failed ? 'failed' : 'success';
        s.settled = 'Tool finished';
        if (s.at && !s.took) s.took = Date.now() - s.at;
        // The media the call showed the model, listed as history lists it.
        if (p.attachments?.length) s.attachments = p.attachments;
      }
      break;
    }
    case 'turn.steer': {
      const s = last(t);
      if (s?.kind === 'steer' && !s.final && s.inputId === p.inputId) {
        s.text += p.text || '';
        // Provenance rides the first chunk; a later chunk carries none and
        // never replaces what the first one said.
      } else {
        settleTools(t, 'Model activity resumed');
        // The same provenance records the history row carries — never read
        // out of the text: a frame without them draws a bubble with no head.
        t.segments.push({ id: `${t.turnId}:${++t.n}`, kind: 'steer', inputId: p.inputId, recordId: p.recordId || '', text: p.text || '', attachments: p.attachments || [], ...provenance(p) });
      }
      if (p.final) last(t).final = true;
      break;
    }
    case 'turn.steer_recalled': {
      // The owner withdrew this input: its live bubble goes. A row the store
      // already holds stays — the recall only unsends what was not used.
      if (p.inputId) t.segments = t.segments.filter((s) => !(s.kind === 'steer' && s.inputId === p.inputId));
      break;
    }
    case 'turn.plan': {
      // Each plan update is the whole plan: it replaces the last one.
      const s = t.segments.find((x) => x.kind === 'plan');
      if (s) s.entries = p.entries || [];
      else t.segments.push({ id: `${t.turnId}:plan`, kind: 'plan', entries: p.entries || [] });
      break;
    }
    case 'turn.media':
      // A picture, sound, or file the agent put in its reply, where it came.
      t.segments.push({ id: `${t.turnId}:${++t.n}`, kind: 'media', attachments: [p] });
      break;
    case 'turn.approval':
      // A permission question from the running agent. It stays in the
      // transcript after it is answered, as a record of the decision.
      t.segments.push({ id: `${t.turnId}:apr:${p.id}`, kind: 'approval', request: p, status: 'pending', optionId: '' });
      break;
    case 'turn.approval_resolved': {
      const s = t.segments.findLast((x) => x.kind === 'approval' && x.request.id === p.id);
      if (s) { s.status = p.optionId ? 'answered' : 'withdrawn'; s.optionId = p.optionId || ''; s.answering = false; }
      break;
    }
    case 'turn.elicitation':
      // The agent asks for input: a form or a URL to visit. Only the
      // outcome stays — what the owner typed is never kept in history.
      t.segments.push({ id: `${t.turnId}:eli:${p.id}`, kind: 'elicitation', request: p, status: 'pending', action: '' });
      break;
    case 'turn.elicitation_resolved': {
      const s = t.segments.findLast((x) => x.kind === 'elicitation' && x.request.id === p.id);
      // The resolved frame names the action and who produced it; the
      // outcome words come from both, never from "any action means
      // answered" — an expired or withdrawn question is not an answer.
      // content is the accepted answer's JSON, kept for the closed card.
      if (s) {
        s.status = elicitationOutcome(p.action, p.by);
        s.action = p.action || '';
        s.by = p.by || '';
        s.content = p.content;
        s.answering = false;
      }
      break;
    }
    case 'turn.step_finished':
      t.usage = p.usage || t.usage;
      if (p.finishReason !== 'tool_calls') settleTools(t, 'Step ended', true);
      break;
    case 'turn.completed':
    case 'turn.failed':
      if (f.type === 'turn.failed') {
        // A failed/cancelled turn leaves any call without a terminal
        // result unsettled; no output wording can make it a success.
        for (const s of t.segments) {
          if (s.kind === 'tool' && !s.parent && s.status !== 'success' && s.status !== 'failed') {
            s.status = 'failed';
            s.settled = 'Turn failed';
            // Its clock stops here too: the row keeps the time it ran.
            if (s.at && !s.took) s.took = Date.now() - s.at;
          }
        }
      } else {
        settleTools(t, 'Turn completed', true);
      }
      for (const s of t.segments) if ((s.kind === 'approval' || s.kind === 'elicitation') && s.status === 'pending') s.status = 'withdrawn';
      t.terminal = f;
      t.phase = null;
      break;
  }
  return true;
}

// snapshotSegments replaces a live turn's segments with the bounded
// snapshot a gapped turn.watch got inside resync_required: the server's
// own shadow of what streamed, already folded to segment shapes. Live
// frames keep appending after it — the tail parts merge the same way
// streamed chunks do. A resync marker prepended by the caller states
// honestly when the bound trimmed earlier output.
export function snapshotSegments(t, parts) {
  t.segments = [];
  for (const p of parts || []) {
    const id = `${t.turnId}:snap:${++t.n}`;
    switch (p.kind) {
      case 'text':
        t.segments.push({ id, kind: 'text', text: p.text || '' });
        break;
      case 'reasoning':
        t.segments.push({ id, kind: 'reasoning', text: p.text || '' });
        break;
      case 'tool':
        t.segments.push({
          id, kind: 'tool', callId: p.callId, name: p.name, input: p.input || '', output: p.output || '',
          status: p.status || 'requested', parent: toolParent(p), keys: toolKeys(p),
          title: typeof p.title === 'string' ? p.title : '', toolKind: typeof p.kind === 'string' ? p.kind : '',
          description: typeof p.description === 'string' ? p.description : '',
          attachments: p.attachments || [],
        });
        break;
      case 'steer':
        t.segments.push({ id, kind: 'steer', inputId: p.inputId, recordId: p.recordId || '', text: p.text || '', final: !!p.final, attachments: p.attachments || [], ...provenance(p) });
        break;
      case 'plan':
        t.segments.push({ id: `${t.turnId}:plan`, kind: 'plan', entries: p.entries || [] });
        break;
      case 'media':
        t.segments.push({ id, kind: 'media', attachments: p.attachments || [] });
        break;
      case 'approval':
        t.segments.push({ id: `${t.turnId}:apr:${p.request?.id ?? t.n}`, kind: 'approval', request: p.request || {}, status: p.status || 'pending', optionId: p.optionId || '' });
        break;
      case 'elicitation':
        t.segments.push({
          id: `${t.turnId}:eli:${p.request?.id ?? t.n}`, kind: 'elicitation', request: p.request || {},
          // The snapshot's own status is coarse (answered vs withdrawn);
          // the action and resolver it carries still name the real outcome.
          // A part too old to carry either keeps the status it was given.
          status: p.status === 'pending' ? 'pending'
            : (p.action || p.by) ? elicitationOutcome(p.action, p.by)
            : p.status === 'answered' ? 'answered' : 'withdrawn',
          action: p.action || '', by: p.by || '', content: p.content,
        });
        break;
    }
  }
}

// provenance reads the records a user line carries — from a stored message,
// a turn.steer frame, or a snapshot part, which all use the same fields — and
// is the one place the client takes them. Each is the server's word: who
// relayed it (relay), the system event (event), the fusion lead's brief
// (handoff), the automation or board prompt (dispatch), the linked chat that
// delivered it (chat). Nothing is read out of the text, which is always the
// sender's words alone. A record is kept only when it names something, so a
// consumer tests the key, never a shape.
export function provenance(src) {
  const out = {};
  if (src?.userType) out.userType = src.userType;
  if (src?.userType === 'relay' && src.relay?.id) out.relay = src.relay;
  if (src?.userType === 'event' && src.event?.source) out.event = src.event;
  if (src?.userType === 'dispatch' && src.dispatch?.source) out.dispatch = src.dispatch;
  if (src?.handoff?.kind) out.handoff = src.handoff;
  if (src?.chat?.channel) out.chat = src.chat;
  return out;
}

// CHANNEL_NAME is how the app names a linked chat's channel; CHANNEL_BADGE is
// the two-letter mark the links popover and the sidebar's Channels header use.
const CHANNEL_NAME = { whatsapp: 'WhatsApp', telegram: 'Telegram' };
const CHANNEL_BADGE = { whatsapp: 'WA', telegram: 'TG' };

// channelName names a channel the way the owner reads it, falling back to the
// server's own word for a channel this build does not know.
export function channelName(channel) { return CHANNEL_NAME[channel] || channel || ''; }

// channelBadge is the short mark for a channel: WA, TG, or the first two
// letters of a channel this build does not know.
export function channelBadge(channel) { return CHANNEL_BADGE[channel] || (channel || '').slice(0, 2).toUpperCase(); }

// chatOrigin answers the line a chat message's bubble is headed by: who wrote
// it (the owner, a group member by name, or just "via" the channel) and the
// channel it came through — from the chat record alone.
export function chatOrigin(chat) {
  if (!chat?.channel) return null;
  const channel = channelName(chat.channel);
  const who = chat.owner ? 'You' : (chat.sender || '');
  return { who, channel, label: who ? `${who} · ${channel}` : `via ${channel}` };
}

// HANDOFF_TITLE is what a sidekick's line from its lead is, by kind.
const HANDOFF_TITLE = { first: 'Handoff from the lead', next: 'Next handoff from the lead', update: 'Update from the lead' };

// handoffTitle names a lead's brief on the sidekick's side.
export function handoffTitle(handoff) {
  return HANDOFF_TITLE[handoff?.kind] || 'From the lead';
}

// relayName names the sender a relayed prompt's header shows, from the
// provenance the server stored — never from the message text. The label it
// was given (shown as "@label"), then its title, then a short form of the
// thread id when that is all the room has.
export function relayName(relay) {
  if (!relay) return '';
  if (relay.label) return '@' + relay.label;
  if (relay.title) return relay.title;
  const id = relay.id || '';
  return id.length > 12 ? id.slice(0, 12) + '…' : id;
}

// toolEnding answers how a tool call ended — one value read by the row, its
// card footer, and the group's count, so those three cannot disagree. Pure:
// it reads the item and nothing else.
//
// { kind, mark, word, tone } plus the detail a footer needs: code for an exit,
// signal for a kill, cap for a timeout, by for who stopped it. `mark` names the
// dot (or ring) the row draws; `word` is the status as the row says it, empty
// when there is nothing to add; `tone` is its colour family.
export function toolEnding(item) {
  if (!item) return { kind: 'ok', mark: 'ok', word: '', tone: '' };
  if (item.status === 'requested' || item.status === 'streaming') return { kind: 'running', mark: 'live', word: '', tone: '' };
  // A review that failed answers normally so the lead goes on; the row still says
  // that the owner got no review.
  if (criticView(item)?.status === 'failed') return { kind: 'unreviewed', mark: 'warn', word: 'no review', tone: 'warn' };
  const close = closeStatus(item.output)?.close;
  if (close) {
    switch (close.kind) {
      case 'exit':
        if (close.code === 0) {
          // A clean exit the backend still calls failed: the backend is
          // authoritative about its own call.
          return item.status === 'failed'
            ? { kind: 'failed', mark: 'bad', word: 'failed', tone: 'bad' }
            : { kind: 'ok', mark: 'ok', word: '', tone: '' };
        }
        return { kind: 'exit', mark: 'bad', word: `exit ${close.code}`, tone: 'bad', code: close.code };
      case 'signal':
        return { kind: 'signal', mark: 'bad', word: close.signal, tone: 'bad', signal: close.signal };
      case 'timeout':
        return { kind: 'timeout', mark: 'warn', word: 'timed out', tone: 'warn', cap: close.after };
      case 'interrupted': {
        const word = close.by === 'agent' ? 'stopped by agent' : close.by === 'server' ? 'restarted' : 'stopped';
        return { kind: 'stopped', mark: 'ring', word, tone: 'muted', by: close.by };
      }
      case 'canceled':
        return { kind: 'canceled', mark: 'ring', word: 'canceled', tone: 'muted' };
    }
  }
  // No status line: the backend's flag, or the wording of a stored result.
  if (item.status === 'failed' || (item.status === 'settled' && toolFailed(item.output))) {
    return { kind: 'failed', mark: 'bad', word: 'failed', tone: 'bad' };
  }
  if (item.status === 'pending') return { kind: 'pending', mark: 'none', word: 'no result', tone: 'muted' };
  return { kind: 'ok', mark: 'ok', word: '', tone: '' };
}

// userLayout answers how a user message is laid out, from its provenance
// (provenance above). Whether it came from another sender is the server's word
// — userType 'relay' or 'dispatch' on the stored line or the steer frame — not
// something read back out of the text: a prompt the owner happens to start
// with a head's wording is still theirs. A foreign prompt carries what it
// brought inside its own block.
export function userLayout(origin) {
  const foreign = origin?.userType === 'relay' || origin?.userType === 'dispatch';
  return { foreign, extras: foreign ? 'foreign' : 'own' };
}

// ticketRef shows a board ref with exactly one leading #.
function ticketRef(ref) {
  const raw = String(ref || '').trim().replace(/^#+/, '');
  return raw ? '#' + raw : '';
}

// atHandle shows a handle with exactly one leading @.
function atHandle(name) {
  const raw = String(name || '').trim().replace(/^@+/, '');
  return raw ? '@' + raw : '';
}

// senderHead names who sent a line that is not the owner's own. Null means
// the owner wrote it. The transcript block and the queue tray both read this,
// so they cannot disagree. Names come only from the records.
export function senderHead(origin, room) {
  if (!origin) return null;
  if (origin.userType === 'dispatch') return dispatchHead(origin.dispatch, room);
  if (origin.userType !== 'relay') return null;
  if (origin.handoff) return handoffHead(origin.handoff, room);
  if (origin.relay) {
    const relay = origin.relay;
    return {
      kind: 'relay', icon: 'bot', eyebrow: 'Relayed', name: relayName(relay),
      detail: relay.label && relay.title ? relay.title : '', by: '',
      href: relay.id ? '#/c/' + encodeURIComponent(relay.id) : '', ticket: '',
      hrefTitle: 'Open the thread that sent this',
    };
  }
  return { kind: 'relay', icon: 'bot', eyebrow: 'Relayed', name: 'Another thread', detail: '', by: '', href: '', ticket: '', hrefTitle: '' };
}

function handoffHead(handoff, room) {
  const lead = handoff.id || room?.info?.sidekickOf || '';
  const detail = handoff.label ? atHandle(handoff.label) : (handoff.title || '');
  return {
    kind: 'handoff', icon: 'link', eyebrow: 'Fusion lead', name: handoffTitle(handoff),
    detail, by: '', href: lead ? '#/c/' + encodeURIComponent(lead) : '', ticket: '',
    hrefTitle: 'Open the lead',
  };
}

function dispatchHead(dispatch, room) {
  if (dispatch?.source === 'board') {
    const ref = ticketRef(dispatch.ref);
    const known = !!(ref || dispatch.name);
    const project = room?.info?.projectId || '';
    const ticket = ref && project && dispatch.projectId === project ? ref.replace(/^#/, '') : '';
    return {
      kind: 'board', icon: 'board', eyebrow: known ? 'Board' : '', name: ref || 'Board',
      detail: dispatch.name || '', by: assignedBy(dispatch.by),
      href: '', ticket, hrefTitle: 'Open this ticket',
    };
  }
  const name = dispatch?.name || '';
  return {
    kind: 'automation', icon: 'clock', eyebrow: name ? 'Automation' : '', name: name || 'Automation',
    detail: '', by: '',
    href: dispatch?.id ? '#/settings/automations/' + encodeURIComponent(dispatch.id) : '', ticket: '',
    hrefTitle: 'Open this automation',
  };
}

// assignedBy is the quiet line under a board head. Unknown says nothing.
function assignedBy(by) {
  if (!by?.kind) return '';
  if (by.kind === 'owner') return 'Assigned by you';
  if (by.kind !== 'thread') return '';
  const who = by.name ? atHandle(by.name) : relayName({ id: by.id || '' });
  return who ? 'Assigned by ' + who : '';
}

// isPrompt answers whether a stored line is a prompt the room owes an answer
// to. Synthetic rows are never prompts: a note (system) is a report, a
// compaction checkpoint is a boundary — the domain's SystemPayload(). A
// harness line is the runtime's own word — a nudge or a resume prompt —
// never the owner's prompt. A relayed prompt and a dispatch stay prompts:
// the room still owes an answer. A system event is the harness's report to the
// resident assistant, not the owner's prompt — it is drawn as its own card.
export function isPrompt(m) {
  return m.role === 'user' && m.userType !== 'system' && m.userType !== 'compaction' && m.userType !== 'event' && m.userType !== 'harness';
}

// QUIET_REPLY is the resident assistant's whole answer when a heartbeat or
// event leaves nothing for the owner; the transcript draws it as a quiet
// all-clear line, never as a message.
export const QUIET_REPLY = 'HEARTBEAT_OK';

export function isQuietReply(text) {
  return typeof text === 'string' && text.trim() === QUIET_REPLY;
}

// elicitationOutcome reads a request's closing frame or record — action
// plus who resolved it — into the one word the closed card states. The
// machine resolutions never read as the owner's answer: an expired
// deadline, a question the turn withdrew, and one nobody could answer
// are three different endings, and a plain cancel is its own.
export function elicitationOutcome(action, by) {
  if (action === 'accept') return 'answered';
  if (action === 'decline') return 'declined';
  if (action === 'expired' || by === 'expired') return 'expired';
  if (action === 'unanswered' || by === 'unanswered' || !action) return 'withdrawn';
  if (action === 'cancel' && by === 'unattended') return 'unattended';
  return 'cancelled';
}

const ANSWERED = new Set(['answered', 'declined']);

// DISMISSED_MAX bounds the dismissed ids a room keeps, newest last.
export const DISMISSED_MAX = 200;

export function dismissAsk(room, id) {
  if (!id) return;
  room.dismissedAsks = [...(room.dismissedAsks || []).filter((x) => x !== id), id].slice(-DISMISSED_MAX);
}

// askInline says whether a question draws in the transcript: answered or
// declined ones are a record there; a closed question nobody answered draws
// there only once the owner dismissed it from the dock.
export function askInline(room, seg) {
  return ANSWERED.has(seg.status) || (seg.status !== 'pending' && !!room.dismissedAsks?.includes(seg.request?.id));
}

// openAsks lists the room's questions the owner has not answered, live
// turn first, then the loaded history, one per request id. A pending
// question waits, and always shows, whatever the view state; a closed one
// stays until dismissed. While the room's kept view is still loading
// (`room.view` set, `ready` not yet) a closed one waits too, so a question
// the server already recorded as dismissed never flashes back into the
// dock before the kept ids land.
export function openAsks(room) {
  const seen = new Set();
  const out = [];
  const history = historyItems(room.messages || []).flatMap((m) => m.segments || [m]);
  const loading = !!(room.view && !room.view.ready);
  for (const s of [...(room.live?.segments || []), ...history]) {
    const id = s.request?.id;
    if (s.kind !== 'elicitation' || seen.has(id)) continue;
    seen.add(id);
    if (askInline(room, s)) continue;
    if (loading && s.status !== 'pending') continue;
    out.push(s);
  }
  return out;
}

// ownerResolution reads the one harness line the server injects when a
// non-blocking owner question resolves: a compact JSON object tagged
// type "owner_question_resolution". Anything else — owner text that
// happens to look similar, another harness payload — is not one, so the
// transcript keeps its ordinary rendering for it.
export function ownerResolution(text) {
  if (typeof text !== 'string' || !text.startsWith('{')) return null;
  let v;
  try { v = JSON.parse(text); } catch { return null; }
  if (!v || typeof v !== 'object' || v.type !== 'owner_question_resolution') return null;
  if (typeof v.questionId !== 'string' || !v.questionId) return null;
  return v;
}

// reminderBody unwraps a harness context reminder for display: the
// <system-reminder> envelope is the wire's marker — the model's signal
// that standing context changed — not something the owner needs to read.
// The stored text keeps the envelope; only the rendered body drops it.
// Anything not wrapped passes through unchanged.
export function reminderBody(text) {
  const t = String(text ?? '');
  if (!t.startsWith('<system-reminder>')) return t;
  const end = t.lastIndexOf('</system-reminder>');
  if (end < 0) return t;
  return t.slice('<system-reminder>'.length, end).trim();
}

// HOOK_REMINDER_LEADS are the fixed lead sentences a lifecycle hook's
// context record opens with (ADR-0023 §7); the note shows only what the hook
// added after them.
const HOOK_REMINDER_LEADS = [
  "The owner's hook added this for the message above:\n\n",
  "The owner's hook added this about the tool results above:\n\n",
  "The owner's Stop hook asks you to keep going before you finish:\n\n",
];

// hookReminder reads one harness context record a lifecycle hook wrote:
// { event, label, text } — or null for every other line. The record name is
// `hook:<Event>` and the label is what the owner reads on the note.
export function hookReminder(content) {
  const body = reminderBody(content);
  const m = /^Context record "hook:([A-Za-z]+)":\s*\n\s*\n([\s\S]+)$/.exec(body);
  if (!m) return null;
  const event = m[1];
  let text = m[2].trim();
  for (const lead of HOOK_REMINDER_LEADS) {
    if (text.startsWith(lead)) { text = text.slice(lead.length).trim(); break; }
  }
  return { event, label: event === 'Stop' ? 'Hook asked the model to keep going' : 'Hook added context', text };
}

// reminderBodies unwraps every <system-reminder> block one harness
// message carries, in order: a step boundary can bundle several changed
// records into a single note. [] when the text does not open with the
// tag; a block that never closes ends the list rather than leaking its
// envelope into a body.
export function reminderBodies(text) {
  const t = String(text ?? '');
  const open = '<system-reminder>';
  const close = '</system-reminder>';
  if (!t.startsWith(open)) return [];
  const bodies = [];
  let rest = t;
  while (rest.startsWith(open)) {
    const end = rest.indexOf(close);
    if (end < 0) break;
    bodies.push(rest.slice(open.length, end).trim());
    rest = rest.slice(end + close.length).replace(/^\s+/, '');
  }
  return bodies;
}

// A tool's stored output signals failure by convention.
// closeStatus reads the status line exec closes its output with: how the
// process ended, and — for an exit — how long it ran. The line is data the
// model needs, so it stays in the stored output; the row reads it to say what
// happened, and the transcript shows the output without it.
//
// The vocabulary is the runner's (infrastructure/service/tool/terminal):
//   (exit 0, 4.4s)  (exit 1, 43.2s)  (no output, exit 0, 0.3s)
//   (signal: killed, 3.2s)
//   (timed out after 120s — partial output above; …)
//   (interrupted by user after 12.3s — partial output above)
//   (interrupted by agent after 4.1s — …)  (nusashell restarted after 8.0s — …)
//   (canceled after 12.3s — …)
// The duration is optional and never decides anything: it says how long, not
// what happened.
export function closeStatus(output) {
  const text = String(output || '').trimEnd();
  const cut = text.lastIndexOf('\n');
  const last = (cut >= 0 ? text.slice(cut + 1) : text).trim();
  const m = /^\((.*)\)$/.exec(last);
  if (!m) return null;
  const close = classifyClose(m[1].trim());
  if (!close) return null;
  return { body: cut >= 0 ? text.slice(0, cut) : '', close };
}

function classifyClose(inner) {
  let m;
  // How long the run took is the runner's own number, on the same line: it is
  // the only duration a replayed or resynced row can still know, since the tab
  // never saw the call start.
  if ((m = /^(?:no output, )?exit (\d+)(?:, ([\d.]+)s)?$/.exec(inner))) {
    return { kind: 'exit', code: Number(m[1]), ms: m[2] != null ? Math.round(Number(m[2]) * 1000) : undefined };
  }
  // A runner that could not start the process reports the wait error itself.
  if ((m = /^exit status (\d+)(?:, ([\d.]+)s)?$/.exec(inner))) {
    return { kind: 'exit', code: Number(m[1]), ms: m[2] != null ? Math.round(Number(m[2]) * 1000) : undefined };
  }
  if ((m = /^signal: ([^,]+?)(?:, ([\d.]+)s)?$/.exec(inner))) {
    return { kind: 'signal', signal: m[1].trim(), ms: m[2] != null ? Math.round(Number(m[2]) * 1000) : undefined };
  }
  // The cap that fired is how long the run lasted, to within the poll.
  if ((m = /^timed out after (\S+)/.exec(inner))) return { kind: 'timeout', after: m[1], ms: parseWait(m[1]) };
  if ((m = /^interrupted by (user|agent) after ([\d.]+)s/.exec(inner))) return { kind: 'interrupted', by: m[1], ms: Math.round(Number(m[2]) * 1000) };
  if ((m = /^nusashell restarted after ([\d.]+)s/.exec(inner))) return { kind: 'interrupted', by: 'server', ms: Math.round(Number(m[1]) * 1000) };
  if ((m = /^canceled after ([\d.]+)s/.exec(inner))) return { kind: 'canceled', ms: Math.round(Number(m[1]) * 1000) };
  return null;
}

// parseWait reads the duration the runner writes for a timeout — "120s", or a
// Go duration like "2m0s" when the wait is not whole seconds.
function parseWait(text) {
  let ms = 0;
  const re = /([\d.]+)(ms|h|m|s)/g;
  let m;
  while ((m = re.exec(String(text || '')))) {
    const n = Number(m[1]);
    if (!Number.isFinite(n)) continue;
    ms += m[2] === 'ms' ? n : m[2] === 's' ? n * 1000 : m[2] === 'm' ? n * 60_000 : n * 3_600_000;
  }
  return ms || undefined;
}

// toolFailed answers whether a tool call failed, not whether it stopped: a
// nonzero exit and a signal that killed it are failures, while a timeout, an
// interruption, and a cancel are this side ending the run on purpose.
export function toolFailed(output) {
  const o = String(output || '');
  const close = closeStatus(o)?.close;
  if (close) {
    if (close.kind === 'exit') return close.code !== 0;
    return close.kind === 'signal';
  }
  return /^error:/i.test(o) || /^failed$/i.test(o.trim());
}

// liveHistory trims a transcript list to what the live turn still leaves to
// history. A resumed turn re-answers the newest prompt and its live tail
// replaces the stored answers after it, so history stops at that prompt — but
// only for a retry this tab started, which read that prompt from the room
// before the turn: an adopted one cannot tell the turn's prompt from an older
// message a stale page still ends on. An edit replaces the message it names,
// so history stops ahead of it. A send trims nothing: its prompt is the newest
// message itself, and history before the turn is content no stream reproduces
// — trimming at "the last prompt in history" cut away the answer in front of a
// turn whose own prompt had not been read yet.
export function liveHistory(items, live) {
  if (!live) return items;
  if (live.editOf) {
    const at = items.findIndex((x) => x.id === live.editOf);
    return at < 0 ? items : items.slice(0, at);
  }
  if (live.kind === 'resume' && !live.adopted) {
    const at = items.findLastIndex((x) => x.kind === 'user');
    return at < 0 ? items : items.slice(0, at + 1);
  }
  return items;
}

// liveSegments answers the live turn's segments as the transcript should draw
// them, given what history already holds.
//
// Two things the record has are replayed to a tab that did not watch the turn
// from its first frame (a reload, another tab, a resync). A steer is written to
// history as a user line, and the fold names it twice over: recordId is that
// line's message id — the transcript's join key — while inputId is the
// submission (the turn.steer requestId, or the durable acceptance id a relayed
// input was recorded under) that acks, recalls, and the receipt snapshot
// correlate by. So the line is in history AND its bubble comes back from the
// journal. The record wins — it is the full copy, with the annotations and
// uploads the frame never carried — but it is drawn where the live segment
// sits, not where history parked it: text that streamed before the steer must
// stay above it. The caller hides the row in its history place instead. A fold
// with no recordId has no line to join — the live bubble is the only copy.
//
// And a turn that has already finished a step has that step's text and tool
// calls in history, while the journal replays them from the beginning: drawn
// twice, the same work appears as two separate "Used N tools" runs, split by
// the duplicated prose, and only merges once the turn ends and the live copy
// is dropped. So the live tail starts after the last tool call the record
// holds — the leading run of replayed segments is the persisted prefix, and
// only it goes. Segments after it are output the record does not have, and a
// resync marker inside the dropped range is kept: it says what is missing
// rather than duplicating it.
export function liveSegments(live, items) {
  const segments = live?.segments || [];
  if (!segments.length) return segments;
  const calls = new Set();
  const rows = new Map();
  const byCall = new Map();
  for (const x of items || []) {
    if (x.kind === 'tool' && x.callId) { calls.add(x.callId); byCall.set(x.callId, x); }
    // The frame's recordId names the folded record's message id — never the
    // message's own inputId field, which is the request/acceptance id.
    if ((x.kind === 'user' || x.kind === 'event') && x.msg?.id) rows.set(x.msg.id, x);
  }
  // The history row is the one on screen once this prefix is dropped, so a
  // later key frame has to land on it or the card would keep the old keys.
  for (const s of segments) {
    const h = s.kind === 'tool' && s.callId ? byCall.get(s.callId) : null;
    if (!h || !s.keys) continue;
    h.keys = s.keys;
    h.parent = s.parent || '';
    if (s.title) h.title = s.title;
    if (s.toolKind) h.toolKind = s.toolKind;
  }
  if (!calls.size && !rows.size) return segments;
  let cut = -1;
  for (let i = 0; i < segments.length; i++) {
    const s = segments[i];
    if (s.kind !== 'tool') continue;
    // A tool call the record does not hold ends the persisted prefix: what
    // follows is this tab's own tail, and what came before it cannot be
    // assumed to be stored.
    if (!s.callId || !calls.has(s.callId)) break;
    cut = i;
  }
  const dropped = cut >= 0 ? segments.slice(0, cut + 1) : [];
  const rest = cut >= 0 ? segments.slice(cut + 1) : segments;
  const kept = [];
  for (const s of rest) {
    if (s.kind !== 'steer') { kept.push(s); continue; }
    // The stored line the fold named, when history holds it: the record wins —
    // it is the full copy, with the annotations and uploads the frame never
    // carried — and it is drawn here, at the fold position. The submission id
    // (inputId) is the request that submitted the input and names no message;
    // a fold with no recordId has no line to join and keeps its own bubble.
    kept.push((s.recordId && rows.get(s.recordId)) || s);
  }
  return [...dropped.filter((s) => s.kind === 'resync'), ...kept];
}

// joinText folds neighbouring text items into one block. A part is a
// persistence boundary — the server seals the text of a finished step so the
// next step cannot attach to it — not a presentation one: drawn as separate
// Markdown blocks, one sentence split at a step boundary becomes two
// paragraphs, and a fenced block split there is parsed twice and comes out
// broken. Joining keeps the first item's id, so the DOM key stays stable
// while the text grows, and it runs before group(), so "Copy response" copies
// the text as it was written. A tool, steer, plan, media, approval, or
// elicitation between two texts is a real boundary and keeps them apart —
// and so is a different stored message: historyItems marks each text item
// with the message it came from (source), because two adjacent assistant
// messages are two replies, not one (a heartbeat report copied into the
// thread must never glue onto the reply before it). Live segments carry no
// source, so they keep joining each other as they always have.
export function joinText(items) {
  const out = [];
  for (const it of items || []) {
    const prev = out[out.length - 1];
    if (it.kind === 'text' && prev?.kind === 'text' && prev.source === it.source) {
      out[out.length - 1] = { ...prev, text: prev.text + it.text };
      continue;
    }
    out.push(it);
  }
  return out;
}

// withheldReplies names the assistant messages the guard withheld: each
// reply-checkpoint record points at the line that never reached the
// contact. The transcript marks that bubble from this set — the server's
// record, never a guess from prose or message order.
export function withheldReplies(messages) {
  const ids = new Set();
  for (const m of messages || []) {
    const g = m?.guard;
    if (g && g.checkpoint === 'reply' && g.messageId) ids.add(g.messageId);
  }
  return ids;
}

// userRow is the one shape a stored user line takes as a transcript item —
// at its own history place, or lifted to the position of the steer part that
// folded it (same content, the part's item id keeps the DOM key stable).
const userRow = (m, id) => ({
  id,
  // A compaction checkpoint is a boundary in the history, not the
  // owner's word — its own row, so it never renders as a message.
  // A fallback notice and a guard denial are typed records, not
  // notes: each gets its own calm row and is never read from the
  // message text.
  kind: m.guard ? 'guard' : m.bindingFallback ? 'fallback' : isPrompt(m) ? 'user' : m.userType === 'compaction' ? 'compaction' : m.userType === 'event' && m.event ? 'event' : m.userType === 'harness' && hookReminder(m.content) ? 'hooknote' : 'note',
  msg: m,
  fallback: m.bindingFallback,
  guard: m.guard,
  // The server's own word on whether this line arrived as mid-turn
  // steering — the flag decides the steered rendering, never an id.
  steer: m[STEER] === true,
  // Who the line came from is the server's to say — another thread, a
  // system event, the lead's brief, an automation or board prompt, a linked
  // chat — never something the transcript guesses from the text: the header
  // reads these records,
  // the body stays the sender's words.
  ...provenance(m),
});

// historyItems flattens persisted messages into transcript items:
// { kind: 'user', msg } | { kind: 'note', msg } | { kind: 'guard', guard }
// | segment-like items. A guarded line and a withheld reply are drawn from
// the server's records, never inferred from prose or position.
//
// A steer part joins to the user record it folded by that record's message
// id — the part's steerInput — never by request ids or position. The joined
// record renders once, at the part's position, with its whole provenance;
// its own history row is suppressed. A keyed part whose record is not in the
// loaded pages keeps a fallback bubble of the part's own text and uploads —
// content is never silently dropped, and an earlier page that brings the
// record upgrades the fallback into the joined row under the same item id.
// A keyless part — written before the key existed, or folded with no stored
// line — is the fold's only copy of those words, so it draws its own steering
// bubble; it stays hidden only when a steered line of identical text is
// already on screen, so the same words are never drawn twice.
export function historyItems(messages) {
  const out = [];
  const withheld = withheldReplies(messages);
  const records = new Map();
  for (const m of messages) {
    if (m.role === 'user' && m.id) records.set(m.id, m);
  }
  const joined = new Set();
  for (const m of messages) {
    if (m.role !== 'assistant') continue;
    for (const part of m.parts || []) {
      if (part?.kind === 'steer' && part.steerInput && records.has(part.steerInput)) {
        joined.add(part.steerInput);
      }
    }
  }
  const claimed = new Set();
  // A keyless steer part — written before the key existed, or folded with no
  // stored line — is the fold's only copy of those words, so it draws its own
  // steering bubble. It stays hidden only when the history already draws a
  // steered line of the identical text: the same words twice is the defect
  // this ticket is about. Textless parts (uploads only) always draw.
  const steeredTexts = new Set();
  for (const m of messages) {
    if (m.role === 'user' && m[STEER] === true && (m.content || '').trim()) steeredTexts.add(m.content.trim());
  }
  for (const m of messages) {
    if (m.role === 'user') {
      if (joined.has(m.id)) continue;
      out.push(userRow(m, m.id));
      continue;
    }
    if (m.role !== 'assistant') continue;
    const calls = new Map((m.toolCalls || []).map((c) => [c.id, c]));
    const parts = m.parts?.length ? m.parts : [
      ...(m.content ? [{ kind: 'text', text: m.content }] : []),
      ...(m.toolCalls || []).map((c) => ({ kind: 'tool_call', toolCallId: c.id })),
    ];
    // The client draws from noReply only — never from the reserved word in
    // the text. The last non-blank text part is that word: a marker when
    // nothing else left the room, or nothing when a media part did go out.
    const silent = m.noReply === true;
    const hasMedia = silent && parts.some((p) => p.kind === 'media');
    let reservedAt = -1;
    if (silent) {
      for (let k = parts.length - 1; k >= 0; k--) {
        if (parts[k].kind === 'text' && parts[k].text?.trim()) { reservedAt = k; break; }
      }
    }
    let i = 0;
    for (const part of parts) {
      const id = `${m.id}:${i++}`;
      if (silent && i - 1 === reservedAt) {
        if (!hasMedia) out.push({ id, kind: 'noReply', source: m.id });
        continue;
      }
      if (part.kind === 'text' && part.text) {
        // A heartbeat report copied into the resident thread carries its
        // run — the transcript marks it and links back to the watch room.
        // source names the stored message so joinText never merges this
        // reply into a neighbouring one (user items keep their record on
        // msg instead).
        out.push(m.heartbeat
          ? { id, kind: 'text', text: part.text, heartbeat: m.heartbeat, source: m.id, feedback: m.feedback ?? null, author: m.author ?? null, stats: m.turnStats ?? null, ...(silent ? { noReply: true } : {}) }
          : { id, kind: 'text', text: part.text, source: m.id, feedback: m.feedback ?? null, author: m.author ?? null, stats: m.turnStats ?? null, ...(withheld.has(m.id) ? { withheld: true } : {}), ...(silent ? { noReply: true } : {}) });
      }
      else if (part.kind === 'reasoning' && part.text) out.push({ id, kind: 'reasoning', text: part.text, done: true });
      else if (part.kind === 'plan') {
        try { out.push({ id, kind: 'plan', entries: JSON.parse(part.text) || [] }); } catch { /* unreadable plan */ }
      } else if (part.kind === 'approval') {
        try {
          const a = JSON.parse(part.text);
          out.push({ id, kind: 'approval', request: a, status: a.optionId ? 'answered' : 'withdrawn', optionId: a.optionId || '' });
        } catch { /* unreadable record */ }
      } else if (part.kind === 'media') {
        try { out.push({ id, kind: 'media', attachments: [JSON.parse(part.text)] }); } catch { /* unreadable record */ }
      } else if (part.kind === 'steer') {
        const rec = part.steerInput ? records.get(part.steerInput) : null;
        if (rec && !claimed.has(rec.id)) {
          // The folded record renders here, whole — its provenance,
          // annotations, and uploads — under the part's own item id. Its
          // history-position row was suppressed above; a second part naming
          // the same record claims nothing twice.
          claimed.add(rec.id);
          out.push(userRow(rec, id));
        } else if (part.steerInput && !claimed.has(part.steerInput)) {
          // Keyed but the record is not in the loaded pages: the part's own
          // text and uploads still draw, as the steer bubble they are. An
          // earlier page that brings the record joins it under this same id.
          claimed.add(part.steerInput);
          out.push({ id, kind: 'steer', text: part.text || '', attachments: part.attachments || [] });
        } else if (!part.steerInput && !steeredTexts.has((part.text || '').trim())) {
          out.push({ id, kind: 'steer', text: part.text || '', attachments: part.attachments || [] });
        }
      } else if (part.kind === 'elicitation') {
        try {
          const e = JSON.parse(part.text);
          out.push({
            id, kind: 'elicitation', request: e,
            status: elicitationOutcome(e.action, e.resolvedBy),
            action: e.action || '', by: e.resolvedBy || '', content: e.content,
          });
        } catch { /* unreadable record */ }
      }
      else if (part.kind === 'tool_call') {
        const c = calls.get(part.toolCallId);
        if (!c) continue;
        // Legacy context records are data the model read, never a card —
        // and never a cwd source: the room's directory is the server's
        // `cwd` field on the room projection.
        if (c.type === 'injection') continue;
        out.push({
          id: `${m.id}:${c.id}`, kind: 'tool', callId: c.id, name: c.name, input: c.input || '', output: c.output || '',
          status: c.status === 'pending' ? 'pending' : c.status === 'failed' ? 'failed' : 'settled',
          calledAt: c.calledAt, stored: true, attachments: c.attachments || [],
          parent: toolParent(c), keys: toolKeys(c),
          title: typeof c.title === 'string' ? c.title : '',
          toolKind: typeof c.kind === 'string' ? c.kind : '',
          description: typeof c.description === 'string' ? c.description : '',
          turnEnd: m.finishReason === 'interrupted' ? 'stopped' : m.finishReason ? 'finished' : '',
        });
      }
    }
    if (m.finishReason === 'interrupted') out.push({ id: `${m.id}:int`, kind: 'interrupted' });
    // A reply that went out to a chat carries what was sent with it, how
    // far the chat confirmed it, and the chats that refused it.
    if (m.sentFiles?.length || m.receipt || m.deliveryFailures?.length) out.push({ id: `${m.id}:sent`, kind: 'delivery', files: m.sentFiles || [], receipt: m.receipt || '', failures: m.deliveryFailures || [] });
  }
  return out;
}

// A stored ghost is a failed tool row whose every content field is blank or
// a sentinel: name blank or "tool", input blank, null, or "{}", output blank
// or the word "failed", and no kind. The DTO type is not read — every call
// is marked delegated. A real title, a real input, a real output, or a row
// that has not failed stays a card.
const blank = (v) => !String(v ?? '').trim();
function ghostOutput(v) {
  const s = String(v ?? '').trim();
  return s === '' || s === 'failed';
}
function sentinelName(v) {
  const s = String(v ?? '').trim();
  return s === '' || s === 'tool';
}
function sentinelInput(v) {
  if (v == null) return true;
  const s = String(v).trim();
  return s === '' || s === '{}';
}
export function isGhostTool(it) {
  return !!it && it.kind === 'tool' && it.status === 'failed'
    && ghostOutput(it.output) && sentinelName(it.name) && sentinelInput(it.input) && blank(it.toolKind);
}

// ghostCountText is the one quiet line a turn uses for its ghosts. The
// singular is its own sentence; the count is the fact the line keeps.
export function ghostCountText(n) {
  return n === 1
    ? '1 agent event with no recorded detail'
    : `${n} agent events with no recorded detail`;
}

const TURN_EDGE = new Set(['user', 'note', 'compaction', 'event', 'guard']);

// COMPACTING is the one word for a room folding its history: the transcript
// status, the list row, the room line, and the composer's /compact label all
// say it, from the server's `compacting` field or a live compacting phase.
export const COMPACTING = 'Compacting';

// foldGhosts replaces the empty failed tool rows of one turn with a single
// quiet line, placed after the last tool row that remains. A turn with none
// is returned as it was. Runs before group(), so the line is not a card.
export function foldGhosts(items) {
  if (!items?.some(isGhostTool)) return items || [];
  const out = [];
  let turn = [];
  const flush = () => {
    if (!turn.length) return;
    const ghosts = turn.filter(isGhostTool);
    if (!ghosts.length) { out.push(...turn); turn = []; return; }
    const kept = [];
    let afterTool = -1;
    for (const it of turn) {
      if (isGhostTool(it)) continue;
      if (it.kind === 'tool') afterTool = kept.length;
      kept.push(it);
    }
    const line = { id: 'ghosts:' + ghosts[0].id, kind: 'ghosts', n: ghosts.length, text: ghostCountText(ghosts.length) };
    if (afterTool < 0) kept.push(line);
    else kept.splice(afterTool + 1, 0, line);
    out.push(...kept);
    turn = [];
  };
  for (const it of items) {
    if (TURN_EDGE.has(it.kind)) { flush(); out.push(it); continue; }
    turn.push(it);
  }
  flush();
  return out;
}

// A context note is data the model read between messages, so it folds into
// the work group and opens through Thoughts. A harness line that is an owner
// question resolution stays its own row — the owner must see it.
const foldsAsWork = (it) => it.kind === 'reasoning' || it.kind === 'tool'
  || (it.kind === 'note' && !(it.msg?.userType === 'harness' && ownerResolution(it.msg.content)));

// group folds consecutive reasoning, tool, and context-note items into one
// activity item so the transcript reads as prose with collapsible "work"
// between. An activity is named after its first item, and an earlier page can
// put older work in front of it: heads (item id → activity id, kept by the
// room) lets it keep the name it was drawn under, so the row stays the same
// row — open, scrolled, and mounted — while it grows at either end.
export function group(items, heads = new Map()) {
  const out = [];
  let cur = null;
  for (const it of items) {
    // A text with nothing to say is the model's silent step between two tool
    // calls: it draws no row, so it must not end the work it belongs to.
    if (it.kind === 'text' && !it.text?.trim() && !it.heartbeat && !it.withheld) continue;
    if (foldsAsWork(it)) {
      if (!cur) { cur = { id: 'g:' + it.id, kind: 'activity', items: [] }; out.push(cur); }
      cur.items.push(it);
    } else {
      cur = null;
      out.push(it);
    }
  }
  for (const it of out) {
    if (it.kind !== 'activity') continue;
    const head = it.items.findLast((x) => heads.has(x.id));
    if (head) it.id = heads.get(head.id);
    else heads.set(it.items[0].id, it.id);
  }
  return out;
}

// A running turn can have a persisted work prefix in history and its remaining
// steps in the live journal. They are adjacent parts of one activity, not a
// transcript boundary; retain the history id so the existing row stays stable.
// Between two steps the journal holds nothing yet: the work is still running,
// so it stays the live row instead of settling and reviving at every step.
// A call stored there without a result is the one the turn is waiting on: a page
// opened mid-turn shows it running, not as a call that never answered.
export function joinLiveWork(items, liveGroups) {
  const last = items.at(-1);
  const liveFirst = liveGroups[0];
  if (last?.kind !== 'activity') return { items, liveGroups };
  const historyGroup = last.items.some((x) => x.kind === 'tool' && x.status === 'pending')
    ? { ...last, items: last.items.map((x) => (x.kind === 'tool' && x.status === 'pending' ? { ...x, status: 'requested' } : x)) }
    : last;
  if (!liveFirst) return { items: items.slice(0, -1), liveGroups: [historyGroup] };
  if (liveFirst.kind !== 'activity') return { items, liveGroups };
  return {
    items: items.slice(0, -1),
    liveGroups: [{ ...historyGroup, items: [...historyGroup.items, ...liveFirst.items] }, ...liveGroups.slice(1)],
  };
}

// thoughtRuns splits one activity group's items at its tool boundaries: each
// tool stays its own entry, and each uninterrupted stretch of reasoning and
// context notes between them becomes one thoughts entry, its items in
// transcript order. Nothing moves across a tool — the activity group itself
// already stops at messages and every other transcript edge.
export function thoughtRuns(items) {
  const out = [];
  let run = null;
  for (const it of items || []) {
    if (it.kind === 'reasoning' || it.kind === 'note') {
      if (!run) { run = { kind: 'thoughts', id: 'th:' + it.id, items: [] }; out.push(run); }
      run.items.push(it);
    } else {
      run = null;
      out.push({ kind: it.kind === 'tool' ? 'tool' : 'other', item: it });
    }
  }
  return out;
}

// foldHeartbeats folds NusaBoss's all-clear heartbeats into one item. A quiet
// heartbeat is the heartbeat event, the work it did (activity, ghost counts),
// and the quiet reply, nothing else; consecutive ones become a single
// heartbeats row. A heartbeat that never got to reply is a different story —
// the server restarted mid-run or the turn ended without a word — and it is
// drawn once as a heartbeatCut row holding the work it did, never folded into
// an all-clear run. running says a turn is still live, so a heartbeat at the
// very end is only cut once the run is over. A routine heartbeat copy the
// resident thread carries is already classified by the server: consecutive
// ones become one routineHeartbeats row that counts them and keeps no
// payload — the flag decides, so an unmarked copy is never guessed quiet.
export function foldHeartbeats(items, { running = false } = {}) {
  // The kinds that open the next exchange after a heartbeat: another system
  // event, or the owner's own prompt. (historyItems emits 'event' for event
  // lines and 'user' for prompts.)
  const NEXT_EXCHANGE = ['event', 'user'];
  // cutInRun names the server cut a run carries, if any: the restart close
  // line the runner itself writes, or the died stamp the boot settle leaves
  // on a call the dead process never settled — the stamp is the call's whole
  // output, written in exactly these words (application/conversation/
  // deathsettle.go), so equality is the honest read.
  const DIED_TOOL_MARK = 'interrupted — nusashell died before this tool finished';
  const cutInRun = (runItems) => {
    const scan = (list) => {
      for (const x of list) {
        if (typeof x.output === 'string') {
          if (x.output.trim() === DIED_TOOL_MARK) return 'died';
          const close = closeStatus(x.output)?.close;
          if (close?.kind === 'interrupted' && close?.by === 'server') return 'restart';
        }
        if (Array.isArray(x.items)) {
          const nested = scan(x.items);
          if (nested) return nested;
        }
      }
      return null;
    };
    return scan(runItems);
  };
  const out = [];
  let fold = null;
  // routine is the open run of routine heartbeat copies in the resident
  // thread — the server's own quiet classification, never read from text.
  let routine = null;
  for (let i = 0; i < items.length; i++) {
    const it = items[i];
    if (it.kind === 'text' && it.heartbeat?.routine === true) {
      if (!routine) {
        routine = { id: 'routine-heartbeats:' + it.id, kind: 'routineHeartbeats', count: 0 };
        out.push(routine);
      }
      routine.count += 1;
      fold = null;
      continue;
    }
    routine = null;
    if (it.kind === 'event' && it.event?.source === 'heartbeat') {
      let j = i + 1;
      while (j < items.length && (items[j].kind === 'activity' || items[j].kind === 'ghosts')) j++;
      if (j < items.length && ((items[j].kind === 'text' && isQuietReply(items[j].text)) || items[j].kind === 'noReply')) {
        const run = { id: it.id, at: it.msg?.createdAt || '', event: it, items: items.slice(i + 1, j) };
        if (!fold) { fold = { id: 'hb:' + it.id, kind: 'heartbeats', runs: [] }; out.push(fold); }
        fold.runs.push(run);
        i = j;
        continue;
      }
      const runItems = items.slice(i + 1, j);
      const nextOpens = j < items.length && NEXT_EXCHANGE.includes(items[j].kind);
      const endSilent = j === items.length && !running;
      if (nextOpens || endSilent) {
        const reason = cutInRun(runItems) || 'noreply';
        out.push({ id: 'hbcut:' + it.id, kind: 'heartbeatCut', reason, run: { id: it.id, at: it.msg?.createdAt || '', event: it, items: runItems } });
        fold = null;
        i = j - 1;
        continue;
      }
    }
    fold = null;
    out.push(it);
  }
  return out;
}

const SUB_ID = 'acp.subagent.id';
const SUB_PROFILE = 'acp.subagent.profile';
const SUB_MODEL = 'acp.subagent.model';
const SUB_BACKGROUND = 'acp.subagent.background';
const SUB_SUCCESS = 'acp.subagent.success';
const SUB_SUMMARY = 'acp.subagent.summary';

export function subagentId(it) {
  const id = it?.keys?.[SUB_ID];
  return typeof id === 'string' && id !== '' ? id : '';
}

function inputObject(raw) {
  if (typeof raw !== 'string' || !raw.trim()) return null;
  try {
    const v = JSON.parse(raw);
    return v && typeof v === 'object' && !Array.isArray(v) ? v : null;
  } catch { return null; }
}

function shownText(v) {
  return typeof v === 'string' && v.trim() ? v : '';
}

// shortSummary is the one-line Done caption. A multi-line blob (Devin often
// parks the whole report in acp.subagent.summary) is not a caption — the
// report belongs in the output Clip, not as raw markdown in the header.
function shortSummary(v) {
  const s = shownText(v);
  if (!s || s.includes('\n')) return '';
  return s;
}

// agentSubagentShape is a run_subagent-style call that never got acp.subagent.*
// keys (adapter correlation missed). Title + task plus a profile or model is
// the shape Devin stores; "Checked on subagent" with only agent_id is not.
export function agentSubagentShape(it) {
  if (!it || it.kind !== 'tool') return false;
  const input = inputObject(it.input);
  if (!input) return false;
  if (!shownText(input.title) || !shownText(input.task)) return false;
  const profile = shownText(input.profile) || shownText(it.keys?.[SUB_PROFILE]);
  const model = shownText(input.model) || shownText(it.keys?.[SUB_MODEL]);
  return !!(profile || model);
}

// subagentCardId groups a card: ACP keys win; otherwise the tool callId.
export function subagentCardId(it) {
  const keyed = subagentId(it);
  if (keyed) return keyed;
  if (agentSubagentShape(it) && it.callId) return 'agent:' + it.callId;
  return '';
}

function flagTrue(v) {
  return v === true || v === 'true';
}

function flagFalse(v) {
  return v === false || v === 'false';
}

// subagentStatus is the card word. It reads the success key and how the turn
// ended. hasOutput is only whether the parent call stored report text — used
// so "No report was recorded" is never said when output is present.
export function subagentStatus(keys, end = {}, { hasOutput = false } = {}) {
  const success = keys?.[SUB_SUCCESS];
  if (flagTrue(success)) return { status: 'Done', note: '' };
  if (flagFalse(success)) {
    return { status: 'Incomplete', note: hasOutput ? '' : 'No report was recorded for this subagent.' };
  }
  if (end.ended === 'finished') {
    if (hasOutput) return { status: 'Done', note: '' };
    return { status: 'Incomplete', note: 'No report was recorded for this subagent.' };
  }
  if (end.ended === 'stopped') {
    return {
      status: 'Incomplete',
      note: end.ownerStop
        ? 'You stopped the turn before this subagent reported.'
        : 'The turn ended before this subagent reported.',
    };
  }
  if (end.blind) return { status: 'Running — no live view', note: '' };
  return { status: 'Running', note: '' };
}

// memberLine is one activity line: kind, title, and the first line of input.
// A missing part is left out. Nothing is invented after it.
export function memberLine(it) {
  const raw = typeof it?.input === 'string' ? it.input : '';
  const line = raw.split('\n')[0].trim();
  const kind = typeof it?.toolKind === 'string' ? it.toolKind.trim() : '';
  const title = typeof it?.title === 'string' ? it.title.trim() : '';
  return [kind, title, line].filter(Boolean);
}

// subagentView is the card the screen draws. The parent output stays the
// output. The summary is a short line only after Done, and it is not the output.
export function subagentView(item) {
  const keys = item?.keys || {};
  const input = inputObject(item?.input);
  const profile = shownText(input?.profile) || shownText(keys[SUB_PROFILE]);
  const model = shownText(input?.model) || shownText(keys[SUB_MODEL]);
  const badges = [];
  if (profile) badges.push(profile);
  if (model) badges.push(model);
  if (flagTrue(keys[SUB_BACKGROUND]) || flagTrue(input?.is_background)) badges.push('Background');
  const output = typeof item?.output === 'string' ? item.output : '';
  const hasOutput = !!output.trim();
  const state = subagentStatus(keys, item?.subagentEnd || {}, { hasOutput });
  const members = (item?.members || []).map(memberLine);
  let note = state.note;
  // Running with nothing inside: say so once — do not invent a report body.
  if (!note && !hasOutput && !members.length
    && (state.status === 'Running' || state.status === 'Running — no live view')) {
    note = 'The subagent has not reported yet.';
  }
  return {
    title: shownText(input?.title),
    task: shownText(input?.task),
    badges,
    status: state.status,
    note,
    summary: state.status === 'Done' ? shortSummary(keys[SUB_SUMMARY]) : '',
    members,
    output,
  };
}

// applyLiveEnd stamps history rows of a turn this tab just saw end, so a
// card drawn from the stored row does not stay Running after the terminal.
export function applyLiveEnd(items, live) {
  const term = live?.terminal;
  if (!term || !items?.length) return items;
  const ids = new Set();
  for (const s of live.segments || []) if (s.kind === 'tool' && s.callId) ids.add(s.callId);
  if (!ids.size) return items;
  const ended = term.type === 'turn.completed' ? 'finished' : 'stopped';
  const ownerStop = ended === 'stopped' && !!live.canceling;
  for (const it of items) {
    if (it.kind === 'tool' && ids.has(it.callId)) {
      it.turnEnd = ended;
      it.ownerStop = ownerStop;
    }
  }
  return items;
}

// placeSubagents lifts each subagent run into its own card, inline where that
// call sits. ACP keys or the agent input shape (title+task+profile/model) both
// qualify. Members join by parent id. A member whose card is absent stays an
// ordinary row until the turn ends, and then a flat delegated row.
export function placeSubagents(items, end = {}) {
  if (!items?.some((it) => it.kind === 'tool' && (subagentCardId(it) || it.parent))) return items || [];
  const out = [];
  let turn = [];
  const flush = () => {
    if (!turn.length) return;
    out.push(...placeTurn(turn, endOfTurn(turn, end)));
    turn = [];
  };
  for (const it of items) {
    if (TURN_EDGE.has(it.kind)) { flush(); out.push(it); continue; }
    turn.push(it);
  }
  flush();
  return out;
}

function endOfTurn(turn, fallback) {
  const marked = turn.find((it) => it.kind === 'tool' && it.turnEnd);
  if (!marked) return fallback || {};
  return { ended: marked.turnEnd, ownerStop: !!marked.ownerStop, blind: false };
}

function placeTurn(turn, end) {
  const cards = new Map();
  for (const it of turn) {
    const id = it.kind === 'tool' ? subagentCardId(it) : '';
    if (id && !cards.has(id)) cards.set(id, { ...it, kind: 'subagent', members: [], subagentEnd: end });
  }
  const out = [];
  const seen = new Set();
  for (const it of turn) {
    const id = it.kind === 'tool' ? subagentCardId(it) : '';
    if (id) {
      if (seen.has(id)) continue;
      seen.add(id);
      out.push(cards.get(id));
      continue;
    }
    if (it.kind === 'tool' && it.parent) {
      const card = cards.get(it.parent);
      if (card) { card.members.push(it); continue; }
      if (end.ended) {
        out.push({ id: 'delegated:' + it.id, kind: 'delegated', name: it.name || '', title: it.title || '' });
        continue;
      }
    }
    out.push(it);
  }
  return out;
}

// turnEndDetails is turnEnds' walk with the reply's identity kept: each
// turn-end index maps to the Markdown the turn said, the stored message
// the last contributing text came from (source — '' on live segments,
// which carry none), that message's rating as the items carry it
// (feedback — null until the server says otherwise), and the same
// message's author and turn stats. A rating control binds to source; a
// live turn has none, so it shows none until history lands the stored
// messages.
export function turnEndDetails(items) {
  const ends = new Map();
  let texts = [];
  let last = -1;
  let source = '';
  let feedback = null;
  let author = null;
  let stats = null;
  const close = () => {
    if (texts.length) ends.set(last, { md: texts.join('\n\n'), source, feedback, author, stats });
    texts = [];
    last = -1;
    source = '';
    feedback = null;
    author = null;
    stats = null;
  };
  items.forEach((it, i) => {
    if (it.kind === 'user' || it.kind === 'event' || it.kind === 'heartbeats' || it.kind === 'routineHeartbeats') { close(); return; }
    if (it.kind === 'noReply') {
      texts = [];
      source = '';
      feedback = null;
      author = null;
      stats = null;
      last = i;
      return;
    }
    if (it.kind === 'text' && it.heartbeat) {
      close();
      // A heartbeat copy is its own response by ref: a routine one says
      // nothing worth copying, a finding keeps its text whatever it reads.
      if (it.text?.trim() && it.heartbeat.routine !== true) {
        texts.push(it.text.trim());
        last = i;
        source = it.source || '';
        feedback = it.feedback ?? null;
        author = it.author ?? null;
        stats = it.stats ?? null;
        close();
      }
      return;
    }
    // The quiet all-clear is not an answer to copy.
    if (it.kind === 'text' && it.text?.trim() && !isQuietReply(it.text)) {
      texts.push(it.text.trim());
      if (it.source && !it.noReply) {
        source = it.source;
        feedback = it.feedback ?? null;
        author = it.author ?? null;
        stats = it.stats ?? null;
      }
    }
    last = i;
  });
  close();
  return ends;
}

// turnEnds finds where each assistant turn ends in a transcript list (as
// group returns it) and what the turn said: a Map from the index of its
// last item to its text items' Markdown, joined by a blank line. A turn
// runs from one user message to the next; one that said nothing is left out.
// A heartbeat report is its own response: it closes the turn before it and
// opens nothing after, so "Copy response" never mixes the report with the
// reply it sits beside.
export function turnEnds(items) {
  const out = new Map();
  for (const [i, e] of turnEndDetails(items)) out.set(i, e.md);
  return out;
}



// formatDuration is the coarse, stable label a tool row shows: whole seconds
// while it runs, so the text changes once a second and never jitters.
export function formatDuration(ms) {
  const s = Math.max(0, Math.round((ms || 0) / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${String(s % 60).padStart(2, '0')}s`;
  return `${Math.floor(m / 60)}h ${String(m % 60).padStart(2, '0')}m`;
}

// replyPace is a finished turn's duration and average model speed: the tokens
// the model generated over the time it had the work, which leaves out the
// tool runs and waits the duration still counts. The "~" marks an average
// that may rest on an estimated count.
export function replyPace(stats) {
  if (!stats || !stats.durationMs) return '';
  const took = formatDuration(Math.max(1000, stats.durationMs));
  if (!(stats.modelMs > 0)) return took;
  const rate = Math.round((stats.outputTokens || 0) / (stats.modelMs / 1000));
  return rate > 0 ? `${took} · ~${rate} tok/s` : took;
}

// toolClock answers what a tool row says about time, or '' when it knows
// nothing: a call this tab saw start counts up from `at` while it runs (the
// row's own ticker re-reads this every second), and a call that has a stored
// duration shows it once, fixed. A row from history has neither.
export function toolClock(item, now = Date.now()) {
  if (!item) return '';
  const running = item.status === 'requested' || item.status === 'streaming';
  // While it runs the tab's own clock from the call's start is all there is.
  if (running) return item.at ? formatDuration(now - item.at) : '';
  // Finished: the runner's duration on the status line wins. It is the same
  // number whether this tab watched the call or replayed it, which the tab's
  // clock is not — a replayed 40-second call starts when the replay arrives.
  const took = closeStatus(item.output)?.close?.ms;
  if (took != null) return formatDuration(took);
  return item.took ? formatDuration(item.took) : '';
}

// toolSummary renders a one-line label for a tool call from its arguments.
// It is only the fallback for a segment without a server description (an old
// record or an incomplete frame); the server's `description` is the contract.
export function toolSummary(name, input) {
  let args = null;
  try { args = JSON.parse(input || '{}'); } catch { /* partial while streaming */ }
  const pick = (...keys) => { for (const k of keys) if (args && typeof args[k] === 'string' && args[k]) return args[k]; return ''; };
  const first = (s) => String(s).split('\n')[0];
  switch (name) {
    case 'exec': case 'exec_session': case 'shell': case 'bash': return { verb: 'Ran', detail: first(pick('command', 'cmd')) };
    case 'write_stdin': return { verb: 'Sent input', detail: first(pick('chars')) };
    case 'read_skill': return { verb: 'Read skill', detail: pick('name') };
    case 'read_file': case 'read_media': case 'read': return { verb: 'Read', detail: pick('path', 'file') };
    case 'write_file': case 'write': return { verb: 'Wrote', detail: pick('path', 'file') };
    case 'apply_patch': case 'edit_file': return { verb: 'Edited', detail: pick('path', 'file') };
    case 'list_dir': case 'ls': case 'glob': return { verb: 'Listed', detail: pick('path', 'pattern') };
    case 'grep': case 'search': return { verb: 'Searched', detail: pick('pattern', 'glob', 'query') };
    case 'web_search': return { verb: 'Searched web', detail: pick('query') };
    case 'web_search_media': return { verb: 'Searched media', detail: pick('query') };
    case 'web_search_products': return { verb: 'Searched products', detail: pick('query') };
    case 'web_search_places': return { verb: 'Searched places', detail: pick('query') };
    case 'web_fetch': case 'fetch': return { verb: 'Fetched', detail: pick('url') };
    default: {
      const detail = args ? pick(...Object.keys(args)) : '';
      return { verb: name, detail: first(detail) };
    }
  }
}

// CRITIC_TOOLS are the names a fusion lead's review call goes by: the tool's own
// on a provider model, and the MCP name an agent gives it.
const CRITIC_TOOLS = new Set(['critic', 'mcp__fusion__critic']);

// criticView reads a review call for its row and card, or null for any other
// tool: what the row says, the message the critic got, and the review itself.
// A call that failed or was released before the review ended says so — its own
// result is a success, because the lead goes on without the review.
export function criticView(item) {
  if (!CRITIC_TOOLS.has(item?.name)) return null;
  let args = null;
  try { args = JSON.parse(item.input || '{}'); } catch { /* partial while streaming */ }
  let out = null;
  try { out = JSON.parse(item.output || ''); } catch { /* no result yet, or an error text */ }
  const running = item.status === 'requested' || item.status === 'streaming';
  const asked = args?.checkpoint || /"checkpoint"\s*:\s*"(plan|result)"/.exec(item.input || '')?.[1] || '';
  const checkpoint = String(out?.checkpoint || asked || '');
  const what = { plan: 'the plan', result: 'the result' }[checkpoint] || '';
  const status = running ? 'running' : out?.status || (item.status === 'failed' ? 'refused' : '');
  let verb = what ? `Critic: ${what}` : 'Critic';
  if (running) verb = what ? `Critic is reviewing ${what}` : 'Waiting for the critic';
  else if (status === 'completed') verb = `Critic reviewed ${what || 'the work'}`;
  else if (status === 'running') verb = `Critic is still reviewing ${what || 'the work'}`;
  else if (status === 'failed') verb = `Critic could not review ${what || 'the work'}`;
  return {
    verb, status, checkpoint,
    message: typeof args?.message === 'string' ? args.message : '',
    runtime: String(out?.runtime || ''),
    critique: String(out?.critique || ''),
    cut: !!out?.critiqueCut,
    // An answer the row cannot read, such as a refusal, is shown as it came.
    note: status === 'completed' || running ? '' : String(out?.error || (out ? '' : item.output) || ''),
  };
}

// reviewScan counts latestReview passes (calls) and the rows each one looked
// at (steps), so a test can prove a room that cannot show the Critic row never
// scans: the composer renders on every key press (web/AGENTS.md → Data growth).
export const reviewScan = { calls: 0, steps: 0 };

// latestReview is the newest critic call the room holds, for the Critic row above
// the composer, or null when there is none. state is 'running', 'completed',
// 'failed' (no review came back), or 'stopped' (the turn ended under it). view is
// criticView of that call; a call that only kept waiting takes its message and its
// start from the call that began the review.
//
// The data is the review calls the room already has: the live turn's segments
// first, then the stored messages — newest first, stopping at the first review
// it needs, never flattening the room's history into transcript items.
export function latestReview(room) {
  reviewScan.calls++;
  if (!room) return null;
  const live = room.live || null;
  const liveSegs = live?.segments || [];
  const messages = room.messages || [];
  const lastAssistant = messages.findLastIndex((m) => m?.role === 'assistant');
  const turnRunning = !!(live && !live.terminal);

  // reviewCalls walks the room's tool calls backwards: the live turn's
  // segments, then each stored message's calls, the newest call of a message
  // first.
  function* reviewCalls() {
    for (let i = liveSegs.length - 1; i >= 0; i--) {
      const seg = liveSegs[i];
      if (seg?.kind !== 'tool') continue;
      reviewScan.steps++;
      yield {
        live: true, msgIndex: -1, message: null,
        startedAt: typeof seg.at === 'number' && seg.at > 0 ? seg.at : 0,
        item: {
          id: seg.id, kind: 'tool', callId: seg.callId, name: seg.name, input: seg.input || '', output: seg.output || '',
          status: seg.status || 'requested', at: typeof seg.at === 'number' ? seg.at : 0,
        },
      };
    }
    for (let i = messages.length - 1; i >= 0; i--) {
      const m = messages[i];
      const calls = m?.toolCalls;
      if (!calls?.length) continue;
      for (let k = calls.length - 1; k >= 0; k--) {
        const c = calls[k];
        reviewScan.steps++;
        const at = typeof c.calledAt === 'number' ? c.calledAt : Date.parse(c.calledAt || '');
        yield {
          live: false, msgIndex: i, message: m,
          startedAt: Number.isFinite(at) && at > 0 ? at : 0,
          item: {
            id: `${m.id}:${c.id}`, kind: 'tool', callId: c.id, name: c.name,
            input: typeof c.input === 'string' ? c.input : c.input ? JSON.stringify(c.input) : '',
            output: c.output || '',
            status: c.status === 'pending' ? 'pending' : c.status === 'failed' ? 'failed' : 'settled',
            calledAt: c.calledAt || '',
            turnEnd: m.finishReason === 'interrupted' ? 'stopped' : m.finishReason ? 'finished' : '',
          },
        };
      }
    }
  }

  const iter = reviewCalls();
  let newest = null;
  for (let n = iter.next(); !n.done; n = iter.next()) {
    if (criticView(n.value.item)) { newest = n.value; break; }
  }
  if (!newest) return null;

  // A call that only kept waiting takes its message, its checkpoint, and its
  // start from the call that began the review.
  let start = newest;
  if (!criticView(newest.item).message) {
    for (let n = iter.next(); !n.done; n = iter.next()) {
      if (criticView(n.value.item)?.message) { start = n.value; break; }
    }
  }
  const item = start === newest ? newest.item : { ...newest.item, input: start.item.input };
  const view = criticView(item);

  // The call belongs to the room's running turn when it is a live segment, or
  // a call of the last stored assistant message while that turn runs.
  const inTurn = turnRunning && (newest.live || newest.msgIndex === lastAssistant);
  const waiting = item.status === 'requested' || item.status === 'streaming' || item.status === 'pending';
  // The owner's stop: the live turn ended 408, or the stored message it left
  // was sealed interrupted with the stop's own marker on the call.
  const stoppedByOwner = newest.live
    ? live?.terminal?.type === 'turn.failed' && live?.terminal?.payload?.status === 408
    : newest.message?.finishReason === 'interrupted' && String(item.output || '').trim() === 'interrupted by user';
  let state;
  if (waiting) state = inTurn ? 'running' : 'stopped';
  else if (view.status === 'running') state = inTurn ? 'running' : 'stopped';
  else if (stoppedByOwner) state = 'stopped';
  else if (view.status === 'completed') state = 'completed';
  else state = 'failed';
  return { id: item.id, item, view, state, startedAt: start.startedAt };
}

// ROOM_VERBS names the tools whose subject is another room, and the verb the
// row reads. A room tool names the room itself, so the generic summary (which
// would print the raw id from the arguments) does not apply to it.
const ROOM_VERBS = {
  conversation_send: 'Sent',
  conversation_stop: 'Stopped',
  conversation_read: 'Read',
  conversation_wait: 'Waited for',
  conversation_search: 'Searched',
  conversation_spawn: 'Spawned',
  conversation_export: 'Exported',
  sidekick: 'Handed to',
  sidekick_wait: 'Waited for',
  sidekick_stop: 'Stopped',
  sidekick_answer: 'Answered',
};

// shortHandle is a room id said short: its last six characters, marked as a
// handle, which is all a row can honestly show before the result names it. Where
// another id the client has met ends alike, it is the shortest suffix none of
// them shares, so a handle grows only when a new id collides with it. `among`
// holds those ids; the id itself is never among its rivals.
export function shortHandle(id, among = new Set()) {
  const s = String(id || '').trim();
  if (!s) return '';
  const taken = (n) => { const tail = s.slice(-n); for (const x of among) if (x !== s && x.endsWith(tail)) return true; return false; };
  let n = Math.min(6, s.length);
  while (n < s.length && taken(n)) n++;
  return '@' + s.slice(-n);
}

// roomName is how one room reads: its label, its title, or the short handle of
// its id when it has neither. A label is already a handle, so it takes no
// quotes; a title is not one, so it is quoted and never given an at-sign — an
// at-sign on a title would invent a handle nobody has.
//
// It reads both shapes a tool answers with: a target that carries the thread
// object (send, stop, read, wait, export, and spawn once it has one), and a
// flat search hit (threadId, label, title). One reader for one shape on screen.
// roomName reads one room's name. A room the client has loaded reads from its own
// record first, so a row names it the same way while its call runs and after the
// answer lands; the answer's thread is the fallback for a room the client has not
// loaded, and the handle the last one. A room the client has not loaded reads as
// its handle until its answer names it. If such rows ever come to more than one
// in ten of a transcript's room rows, read the room from the server, cached,
// rather than widen this fallback (BL-10).
function roomName(s, knownRoom) {
  const k = knownRoom(s.id);
  const from = k.label || k.title ? k : s;
  const label = String(from.label || '').trim();
  const title = String(from.title || '').trim();
  return { id: s.whole ? s.id : '', label, title, short: label || title ? '' : k.handle };
}

// partialId reads the id out of arguments that are still arriving: a tool's
// input streams as text, so its first frames are not JSON yet and the row
// would have nothing to show for them.
function partialId(input) {
  const m = /"conversationId"\s*:\s*"([^"\\]*)/.exec(String(input || ''));
  return m ? m[1].trim() : '';
}

// toolRoom answers the room (or rooms) a tool row names, or null for a tool
// that names none. The result is the source: a thread object the server read
// when the call was made — an id in the transcript is not a name, and a cache
// here would go stale the first time a label changed.
//
// While the call still runs there is no result yet, so the row falls back to
// what the input named (a short handle, or the label the caller already used),
// because an empty summary would read as a tool that was never called.
export function toolRoom(name, input, output, knownRoom = noRooms, implicitId = '') {
  const verb = ROOM_VERBS[name];
  if (!verb) return null;
  let args = null;
  try { args = JSON.parse(input || '{}'); } catch { /* partial while streaming */ }
  let out = null;
  try { out = JSON.parse(output || ''); } catch { /* no result yet */ }
  // A search names the query it ran. An export answers a file and a count rather
  // than a room, so the row shows what it wrote.
  const detail = name === 'conversation_search' ? (typeof args?.query === 'string' ? args.query : '')
    : name === 'conversation_export' ? String(out?.path || '') : '';
  return { verb, detail, names: roomSubjects(name, input, output, implicitId).map((s) => roomName(s, knownRoom)).filter(named) };
}

// noRooms is the room book of a caller that knows no rooms: no names, and a
// handle over the id alone.
const noRooms = (id) => ({ label: '', title: '', handle: shortHandle(id) });

// subject reads one room from an answer's shape: a thread object, or a flat search
// hit. whole says the id comes from something complete, an answer or an input that
// parsed. A call still streaming its input names nothing the client may register.
const subject = (src, whole) => {
  const t = src?.thread || src?.sidekick || src || {};
  return { id: String(t.id || t.threadId || '').trim(), label: String(t.label || '').trim(), title: String(t.title || '').trim(), whole };
};

// roomSubjects reads the rooms a room tool call names: every hit of a search, else
// the thread its answer carries, else the id it was called with. The row reads
// these, and so does the client's registry of the ids it has met, so both read a
// call the same way.
//
// The input is read as an opaque handle, never as a name. A model can write a
// label where an id belongs, and a call that fails never gets a result to
// correct it — so the transcript must not repeat the model's word as if the
// room were really called that. The handle is the last six characters of what
// it wrote, until the result says what the room is.
export function roomSubjects(name, input, output, implicitId = '') {
  if (!ROOM_VERBS[name]) return [];
  let args = null;
  try { args = JSON.parse(input || '{}'); } catch { /* partial while streaming */ }
  let out = null;
  try { out = JSON.parse(output || ''); } catch { /* no result yet */ }
  // One hit per room, each already flat, so a list of rooms reads as a list of names.
  if (name === 'conversation_search') return (Array.isArray(out?.hits) ? out.hits : []).map((h) => subject(h, true));
  // A spawn answers an id until its thread object lands.
  if (out) return [subject(out, true)];
  const asked = typeof args?.conversationId === 'string' ? args.conversationId.trim() : partialId(input);
  const implicit = name.startsWith('sidekick') ? String(implicitId || '').trim() : '';
  const id = asked.replace(/^@/, '') || implicit;
  return [{ id, label: '', title: '', whole: !!args || (!asked && !!implicit) }];
}

// named drops a room the answer said nothing about, so an empty handle never
// renders as a blank gap.
const named = (n) => !!(n.label || n.title || n.short);
