// Transcript: persisted history and the live turn rendered through one
// item model (lib/turn.js). Prose renders as Markdown; reasoning and tool
// calls fold into collapsible "work" groups between prose.
import { html, useEffect, useLayoutEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { renderInto, renderUserInto, disposeTree, handleCopyClick } from '../lib/markdown.js';
import { historyItems, liveHistory, liveSegments, joinText, group, joinLiveWork, thoughtRuns, foldGhosts, placeSubagents, applyLiveEnd, toolEnding, chatOrigin, provenance, senderHead, turnEndDetails, turnSeconds, isQuietReply, foldHeartbeats, ownerResolution, reminderBody, reminderBodies, hookReminder, COMPACTING, askInline, replyPace } from '../lib/turn.js';
import { queuedFor, watchQueued } from '../lib/queued.js';
import { ToolRow } from './toolcard.js';
import { SubagentCard, DelegatedRow } from './toolcard/subagent.js';
import { Clip } from './toolcard/clip.js';
import { Attachments, ToolMedia } from './media.js';
import { ElicitationCard } from './elicitation.js';
import { referencesFromStored, editReferences, insertReference } from '../lib/references.js';
import { intakeFileBatch, mediaKindOf, studioMediumRefusal, studioReferenceAvailable } from '../lib/studio-intake.js';
import { readDrag, dragKind, DRAG_KINDS, DRAG_MAX, DRAG_MAX_TEXT } from '../lib/dnd.js';
import { collectDropped, DROPPED_FOLDER_TEXT } from '../lib/files.js';
import { newRequestId } from '../lib/socket.js';
import { createLru } from '../lib/lru.js';
import { StudioReferences } from './studio-references.js';
import { mentionIndex } from '../lib/mentions.js';
import { ticketIndex } from '../lib/tickets.js';
import { paneProjectId } from '../lib/place.js';
import { catchUp, editMessage, isBusy, retry, selection, loadEarlier, loadHistory, answerApproval, annotationLabel, navigate, waitingPrompt, roomLine, liveStatus, honestyCard, failureFor, dismissFailure, workingBlind, isBossRoom, applyRoomInfo, storedEditBody, fileAttachments, keptFileChip, buildEditBody, uploadInto, studioKind, referenceAction, useAsReference, studioEvidence, studioIntakeState } from '../lib/chat.js';
import { BossIntro } from './boss.js';
import { emit, state, toast, useStore } from '../lib/store.js';
import { openPreview, openFileLink, openDiagramLink, openDiagramKey } from './preview.js';
import { api, errorText } from '../lib/api.js';
import { Icon } from './icons.js';
import { cx, Button, Checkbox, ErrorBlock, Marker, ShowMoreBar, Spinner } from './ui.js';
import { FeedbackButtons } from './feedback.js';
import { fallbackNoticeText, replyName } from '../lib/binding.js';
import { switchText } from '../lib/combos.js';
import { AUTO_CONTINUE_LIMIT } from '../lib/disclosures.js';

// Expansion state survives re-renders and remounts, keyed by item id.
const opened = new Map();
function useOpen(id, initial = false) {
  const [open, set] = useState(opened.has(id) ? opened.get(id) : initial);
  return [open, (v) => { opened.set(id, v); set(v); }];
}

// STEP_PAGE is how many steps an open work row draws at once; earlier ones wait
// behind "Show earlier steps", so a run of hundreds of tool calls stays bounded.
// stepPages keeps each row's drawn count per item id, so a reader who paged back
// through a run keeps that view across remounts.
const STEP_PAGE = 40;
const stepPages = new Map();

// FILL_PAGES is how many earlier pages may load in a row before the reader
// moves up again. A page of tool calls folds into one row and adds almost no
// height, so without a limit a long run would pull in its whole history.
const FILL_PAGES = 5;

// Rows outside the transcript's reading margin are held as measured
// placeholders instead of keeping their Markdown, media, and tool DOM alive.
const ROW_MARGIN = 1200;
const START_ROWS = 8;
const rowObservers = new WeakMap();

function sharedRowObserver(root) {
  let rec = rowObservers.get(root);
  if (!rec) {
    rec = { calls: new Map(), io: null };
    rec.io = new IntersectionObserver((entries) => {
      for (const entry of entries) rec.calls.get(entry.target)?.(entry);
    }, { root, rootMargin: ROW_MARGIN + 'px 0px' });
    rowObservers.set(root, rec);
  }
  return rec;
}

function observeRow(root, el, call) {
  const rec = sharedRowObserver(root);
  rec.calls.set(el, call);
  rec.io.observe(el);
  return () => { rec.calls.delete(el); rec.io.unobserve(el); };
}

const clamp = (n, min, max) => Math.max(min, Math.min(max, Math.ceil(n)));

// PROMPT_CAP is how tall a prompt renders before it folds behind its Show
// more bar: the ticket comment's clamp (11rem), in CSS pixels.
const PROMPT_CAP = 176;

// anchorAt picks the row a restored transcript opens on: the first whose
// bottom edge still hangs below the viewport's top edge, or the last row
// when every row sits above it. rowAt(i) answers { key, top, bottom } for
// row i in document order, in one coordinate space with viewTop; it is
// called O(log count) times. The answer is { key, offset } — the row's top
// minus viewTop — or null when count is 0.
export function anchorAt(count, rowAt, viewTop) {
  let lo = 0;
  let hi = count - 1;
  let found = -1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (rowAt(mid).bottom > viewTop) { found = mid; hi = mid - 1; } else { lo = mid + 1; }
  }
  const i = found >= 0 ? found : count - 1;
  if (i < 0) return null;
  const row = rowAt(i);
  return { key: row.key, offset: row.top - viewTop };
}

// topRow is the drawn row at the scroller's top edge, as anchorAt answers it,
// with the row element for its key.
function topRow(el, selector) {
  const rows = el.querySelectorAll(selector);
  return anchorAt(rows.length, (i) => {
    const b = rows[i].getBoundingClientRect();
    return { key: rows[i], top: b.top, bottom: b.bottom };
  }, el.getBoundingClientRect().top);
}

// readingLine names what the reader is looking at: the row at the top edge and,
// when that row starts above it, the block inside it that does not. A box that
// scrolls on its own moves its content by itself, so the search stops there.
function readingLine(el) {
  const row = topRow(el, '[data-row-key]')?.key;
  if (!row) return null;
  const viewTop = el.getBoundingClientRect().top;
  let line = row;
  while (line.getBoundingClientRect().top < viewTop && line.scrollHeight <= line.clientHeight + 1) {
    const next = [...line.children].find((c) => c.getBoundingClientRect().bottom > viewTop);
    if (!next) break;
    line = next;
  }
  return [line, row].map((node) => ({ node, at: placeIn(el, node) }));
}

// placeIn is where a node starts in the scrolled content, whatever the scroll.
const placeIn = (el, node) => node.getBoundingClientRect().top - el.getBoundingClientRect().top + el.scrollTop;

function estimateRowHeight(it) {
  const text = it.text || it.msg?.content || '';
  const media = (it.attachments || it.files || []).length;
  switch (it.kind) {
    case 'text': return clamp(56 + text.length / 2, 48, 6000);
    // A prompt's text folds at PROMPT_CAP behind its bar, so a long one never
    // estimates taller than the clamp, the bar, and the bubble's chrome.
    case 'user': case 'steer': return clamp(Math.min(40 + text.length / 5, PROMPT_CAP + 80) + media * 112, 40, 1800);
    case 'event': case 'note': case 'guard': return clamp(64 + text.length / 4, 56, 2400);
    case 'activity': return 48;
    case 'heartbeats': case 'routineHeartbeats': return 40;
    case 'heartbeatCut': return 96;
    case 'subagent': return 132;
    case 'approval': case 'elicitation': return 148;
    case 'plan': return 96;
    case 'media': case 'delivery': return clamp(64 + media * 128, 64, 900);
    default: return 48;
  }
}

function rowProtected(el) {
  if (el.contains(document.activeElement)) return true;
  if (el.querySelector('textarea,[contenteditable=true]')) return true;
  const sel = window.getSelection?.();
  if (!sel || sel.isCollapsed) return false;
  try {
    for (let i = 0; i < sel.rangeCount; i++) if (sel.getRangeAt(i).intersectsNode(el)) return true;
  } catch {
    return true;
  }
  return false;
}

// rowHeights keeps each row's last measured height across remounts, so a
// room re-entry lays its held rows out at the heights they had instead of
// the estimates — without it every return shifts the restored anchor by
// the estimate error of the rows above it.
const rowHeights = createLru(20000);

function RecycledRow({ scroller, estimate, initiallyMounted, rowKey, children }) {
  const ref = useRef();
  const size = useRef(null);
  if (!size.current) {
    const known = rowKey ? rowHeights.get(rowKey) : undefined;
    size.current = known ? { px: known, measured: true } : { px: estimate, measured: false };
  }
  const [mounted, setMounted] = useState(initiallyMounted);
  useEffect(() => { if (!size.current.measured) size.current.px = estimate; }, [estimate]);
  useEffect(() => {
    const el = ref.current;
    const root = scroller.current;
    if (!el || !root) return;
    if (typeof IntersectionObserver === 'undefined') { setMounted(true); return; }
    const measure = () => {
      // A held row's height is its placeholder: only a real measurement
      // is worth keeping.
      if (el.hasAttribute('data-held') && !size.current.measured) return;
      const height = el.getBoundingClientRect().height;
      if (height > 0) {
        size.current = { px: Math.ceil(height), measured: true };
        if (rowKey) rowHeights.set(rowKey, size.current.px);
      }
    };
    const stop = observeRow(root, el, (entry) => {
      if (entry.isIntersecting) { setMounted(true); return; }
      measure();
      if (!rowProtected(el)) setMounted(false);
    });
    // A row leaving with the room (a switch, not a scroll) is measured on
    // the way out, so the rows that were on screen come back at their size.
    return () => { measure(); stop(); };
  }, [scroller]);
  const held = !mounted;
  // `group` scopes the user message footer's hover-reveal — the reply
  // footer's Copy, rating thumbs, and reply meta are always visible.
  return html`<div ref=${ref} class="group flex flex-col" data-recycled-row data-row-key=${rowKey} data-held=${held ? '' : undefined} style=${held ? `height:${size.current.px}px` : ''}>${mounted ? children : null}</div>`;
}

// HarnessResolution is the transcript's row for the one harness line the
// server injects when a non-blocking owner question resolves — a compact
// record, never an owner bubble and never raw JSON. Collapsed it names the
// outcome; open it lists the question id, the action, who resolved it, and
// the answer in readable terms. It only renders what ownerResolution
// parsed, so a harness line that is not this record keeps the generic
// context-note treatment.
function HarnessResolution({ res }) {
  const outcome = typeof res.outcome === 'string' && res.outcome ? res.outcome : (res.action || 'resolved');
  const fields = [
    ['question', res.questionId],
    ['action', res.action],
    ['resolved by', res.resolvedBy],
  ].filter(([, v]) => typeof v === 'string' && v);
  const answer = res.answer && typeof res.answer === 'object' && !Array.isArray(res.answer) ? res.answer : null;
  if (answer) {
    const sel = Array.isArray(answer.selected) ? answer.selected.filter((x) => typeof x === 'string' && x) : [];
    if (sel.length) fields.push(['selected', sel.join(', ')]);
    if (typeof answer.custom === 'string' && answer.custom.trim()) fields.push(['custom', answer.custom.trim()]);
  }
  return html`<details class="text-sm text-muted">
    <summary class="cursor-pointer py-1">Question resolution — ${outcome}</summary>
    <dl class="mt-1 flex flex-col gap-0.5 text-xs">
      ${fields.map(([k, v]) => html`<div key=${k} class="flex gap-1.5 min-w-0">
        <dt class="text-faint shrink-0">${k}:</dt>
        <dd class="break-words min-w-0">${v}</dd>
      </div>`)}
    </dl>
  </details>`;
}

// openThreadLink follows a link to another thread (/#/c/…, as a side
// chat's draft writes it) inside the app instead of a new tab.
function openThreadLink(ev) {
  const a = ev.target.closest?.('a[href^="/#/c/"]');
  if (!a || ev.button !== 0 || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey) return false;
  ev.preventDefault();
  navigate(a.getAttribute('href').slice(1));
  return true;
}
// openEmbed opens a picture, video, or sound a message shows inline in
// the preview overlay, where video and audio play.
function openEmbed(ev) {
  const b = ev.target.closest?.('[data-media-url]');
  if (!b) return false;
  openPreview(b.dataset.mediaUrl, b.dataset.mediaName, 0, b);
  return true;
}
// openTicketLink follows a "#N" ticket link to the room's board pane: the
// pane opens on that ticket. The link's own href is "#" — the click is the
// whole navigation.
function openTicketLink(ev, room) {
  const a = ev.target.closest?.('a[data-ticket]');
  if (!a || ev.button !== 0 || ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.altKey) return false;
  ev.preventDefault();
  room.pane = 'board';
  room.paneLast = 'board';
  room.boardOpen = { ref: a.dataset.ticket, at: Date.now() };
  emit();
  return true;
}
const onMarkdownClick = (e, room) => { if (!openEmbed(e) && !openDiagramLink(e) && !openThreadLink(e) && !openTicketLink(e, room) && !openFileLink(e)) handleCopyClick(e); };

// quote marks a reply's prose as text the selection bar may quote. room
// is the thread whose workspace the message's local paths resolve in.
export function Markdown({ text, room, class: cls = '', quote = false }) {
  const ref = useRef();
  const conversationId = room?.id || '';
  // A mention links a thread the list names. The index is cached per list, and
  // its key moves when a label does, which re-renders the blocks that link it.
  const mention = mentionIndex(useStore().convs.items, room);
  // "#N" links only exist for a room whose project the board knows — a
  // projectless room's ticket index is the empty one and links nothing, and
  // so does prose shown outside any room, such as release notes.
  const ticket = ticketIndex(room ? paneProjectId(room) : '');
  useLayoutEffect(() => { renderInto(ref.current, text, { conversationId, mention, ticket }); }, [text, conversationId, mention.key, ticket.key]);
  useEffect(() => () => ref.current && disposeTree(ref.current), []);
  return html`<div ref=${ref} class=${cx('md', cls)} data-quote=${quote ? '' : undefined} onClick=${(e) => onMarkdownClick(e, room)} onKeyDown=${openDiagramKey}></div>`;
}

// UserMarkdown renders owner-typed text: the usermark profile keeps
// single newlines and typed footnote/mermaid syntax literal while the
// reference selections highlight through the parse. Raw text stays the
// source of truth — copy, edit, and send never read this DOM.
function UserMarkdown({ text, refs, room }) {
  const ref = useRef();
  const conversationId = room?.id || '';
  const key = (refs || []).map((r) => r.start + ',' + r.end + ',' + r.kind + ',' + r.id).join(';');
  const mention = mentionIndex(useStore().convs.items, room);
  const ticket = ticketIndex(paneProjectId(room));
  useLayoutEffect(() => { renderUserInto(ref.current, text, refs, { conversationId, mention, ticket }); }, [text, key, conversationId, mention.key, ticket.key]);
  useEffect(() => () => ref.current && disposeTree(ref.current), []);
  return html`<div ref=${ref} class="md" data-quote="" onClick=${(e) => onMarkdownClick(e, room)} onKeyDown=${openDiagramKey}></div>`;
}

// PromptText draws a prompt's Markdown behind PROMPT_CAP. Whether it folds is
// measured on the rendered text — scrollHeight is the content's own height
// whether or not the box is clamped — so the bar follows the wrap at any
// width instead of a guess from the character count. The open state is kept
// per item, like every other expansion here. bleed is the negative margin that
// runs the bar to the bubble's edges and down over the padding below the text.
function PromptText({ id, text, refs, room, bleed }) {
  const [open, setOpen] = useOpen('prompt:' + id);
  const [overflows, setOverflows] = useState(false);
  const box = useRef();
  useLayoutEffect(() => {
    const el = box.current;
    const measure = () => setOverflows(el.scrollHeight > PROMPT_CAP);
    measure();
    if (typeof ResizeObserver === 'undefined') return undefined;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    ro.observe(el.firstElementChild);
    return () => ro.disconnect();
  }, [text]);
  const clamped = overflows && !open;
  return html`<div>
    <div ref=${box} class=${clamped ? 'relative overflow-hidden' : ''} style=${clamped ? { maxHeight: PROMPT_CAP + 'px' } : null}>
      <${UserMarkdown} text=${text} refs=${refs} room=${room} />
      ${clamped && html`<div aria-hidden="true" class="pointer-events-none absolute inset-x-0 bottom-0 h-10 bg-linear-to-t from-raised to-transparent"></div>`}
    </div>
    ${overflows && html`<div class=${bleed}><${ShowMoreBar} expanded=${open} onToggle=${() => setOpen(!open)} /></div>`}
  </div>`;
}

// SenderHead draws the object senderHead returns: who sent a line that is
// not the owner's, from the records alone. data-sender-head marks the block's
// head. Names wrap; the icon stays at the top when they do.
function SenderHead({ head, room }) {
  const label = [head.eyebrow, head.name, head.detail, head.by, head.hrefTitle].filter(Boolean).join('. ');
  const inner = html`
    <span class="flex items-center justify-center size-8 shrink-0 rounded-xl bg-accent/15 text-accent"><${Icon} name=${head.icon} size=${16} /></span>
    <span class="min-w-0 flex-1 self-center leading-tight">
      ${head.eyebrow && html`<span class="block text-2xs font-semibold uppercase tracking-[0.08em] text-accent">${head.eyebrow}</span>`}
      <span class="flex flex-wrap items-baseline gap-1.5 min-w-0 text-sm mt-0.5">
        <span class="font-medium text-fg break-words min-w-0">${head.name}</span>
        ${head.detail && html`<span class="text-muted break-words min-w-0">${head.detail}</span>`}
      </span>
      ${head.by && html`<span class="block text-2xs text-faint break-words">${head.by}</span>`}
    </span>
    ${(head.href || head.ticket) && html`<${Icon} name="link" size=${14} class="shrink-0 text-faint" />`}`;
  const cls = 'group/sender flex items-start gap-2.5 px-3 py-2 min-h-11 bg-accent/[0.06] border-b border-accent/20 focus-visible:outline focus-visible:outline-2 focus-visible:outline-accent';
  if (head.href) {
    return html`<a data-sender-head href=${head.href} title=${head.hrefTitle} aria-label=${label} class=${cx(cls, 'hover:bg-accent/10 transition-colors')}>${inner}</a>`;
  }
  if (head.ticket) {
    const open = () => {
      room.pane = 'board';
      room.paneLast = 'board';
      room.boardOpen = { ref: head.ticket, at: Date.now() };
      emit();
    };
    return html`<button type="button" data-sender-head title=${head.hrefTitle} aria-label=${label} onClick=${open}
      class=${cx(cls, 'w-full text-left hover:bg-accent/10 transition-colors')}>${inner}</button>`;
  }
  return html`<div data-sender-head class=${cls}>${inner}</div>`;
}

// clockTime is a message's wall-clock time, "" when it has none (a live
// segment carries no timestamp until history holds its row).
function clockTime(iso) {
  if (!iso) return '';
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? '' : d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}

// EventCard draws a system event the harness delivered to NusaBoss, from the
// record the server stored (source, severity, incident, title) — never from
// the body text. It is not the owner speaking, so it sits on the left as an
// operational card, not a right-hand bubble.
//
// A heartbeat is routine and frequent: one quiet rule, its snapshot a click
// away — inside a heartbeat fold (compact) just its label, no rule. Any other
// event is a card; an urgent one is marked in the alert colour and opens its
// detail, because it is the reason the turn was steered.
export function EventCard({ room, event, text, at, steer, compact }) {
  const time = clockTime(at);
  if (event.source === 'heartbeat' && compact) {
    return html`<details data-event-card="heartbeat" class="text-xs text-faint">
      <summary class="list-none cursor-pointer py-0.5 inline-flex items-center gap-1.5 hover:text-muted" title="Scheduled heartbeat — read what the harness sent">
        <${Icon} name="pulse" size=${12} /> Heartbeat${time && html` · ${time}`}
      </summary>
      <pre class="rawtext mt-1">${text}</pre>
    </details>`;
  }
  if (event.source === 'heartbeat') {
    return html`<details data-event-card="heartbeat" class="text-xs text-faint">
      <summary class="list-none cursor-pointer py-1" title="Scheduled heartbeat — read what the harness sent">
        <span role="separator" aria-label="Heartbeat" class="flex items-center gap-3">
          <span class="flex-1 border-t border-dashed border-line"></span>
          <span class="shrink-0 inline-flex items-center gap-1.5"><${Icon} name="pulse" size=${12} /> Heartbeat${time && html` · ${time}`}</span>
          <span class="flex-1 border-t border-dashed border-line"></span>
        </span>
      </summary>
      <pre class="rawtext mt-1">${text}</pre>
    </details>`;
  }
  const urgent = event.severity === 'urgent';
  // The sources with a name of their own; any other shows as it is.
  const [named, icon] = { board: ['Board', 'board'], import: ['Import', 'download'], 'catch-up': ['Caught up', 'clock'] }[event.source] || [];
  return html`<div data-event-card=${urgent ? 'urgent' : 'routine'} role="note" aria-label=${(urgent ? 'Urgent system event: ' : 'System event: ') + (event.title || event.source)}
    class=${cx('w-full sm:max-w-[85%] self-start rounded-2xl border bg-raised overflow-hidden', urgent ? 'border-bad/40' : 'border-line')}>
    <div class=${cx('flex items-start gap-2.5 px-3 py-2', text && 'border-b', urgent ? 'bg-bad/[0.07] border-bad/25' : 'bg-hover/50 border-line')}>
      <span class=${cx('mt-0.5 flex items-center justify-center size-8 shrink-0 rounded-xl', urgent ? 'bg-bad/15 text-bad' : 'bg-hover text-muted')}>
        <${Icon} name=${urgent ? 'alert' : icon || 'bell'} size=${16} />
      </span>
      <span class="min-w-0 flex-1 leading-tight">
        <span class="flex flex-wrap items-center gap-x-1.5 text-2xs font-semibold uppercase tracking-[0.08em]">
          <span class=${urgent ? 'text-bad' : 'text-muted'}>${urgent ? 'Urgent event' : named || 'System event'}</span>
          <span class="text-faint font-medium normal-case tracking-normal">${named ? '' : `· ${event.source}`}${time && ` · ${time}`}</span>
          ${steer && html`<span class="text-faint font-medium normal-case tracking-normal" title="Delivered into the turn that was already running">· arrived mid-turn</span>`}
        </span>
        <span class="block text-sm font-medium text-fg mt-0.5 break-words">${event.title || event.source}</span>
        ${event.key && event.key !== event.source && html`<span class="block text-2xs text-faint mt-0.5 font-mono truncate" title="Incident key">${event.key}</span>`}
      </span>
    </div>
    ${text && html`<details open=${urgent} class="group/ev">
      <summary class="list-none cursor-pointer px-3.5 py-1.5 text-xs text-muted hover:text-fg flex items-center gap-1">
        <${Icon} name="info" size=${12} /> <span class="group-open/ev:hidden">Show details</span><span class="hidden group-open/ev:inline">Details</span>
      </summary>
      <div class="px-3.5 pb-2.5"><${Markdown} text=${text} room=${room} /></div>
    </details>`}
  </div>`;
}

// QuietLine is NusaBoss's "nothing needs you" — the quiet acknowledgement a
// heartbeat or event ends with — drawn as one muted line, never a message.
function QuietLine() {
  return html`<div data-quiet-reply class="flex items-center gap-1.5 text-xs text-faint">
    <${Icon} name="check" size=${12} class="text-ok" /> All clear — nothing needs you
  </div>`;
}

// NoReplyLine is a turn that answered a chat with nothing on purpose — drawn
// from the message's noReply field as one muted line, never the word it said.
function NoReplyLine() {
  return html`<div data-no-reply class="flex items-center gap-1.5 text-xs text-faint">
    <${Icon} name="reply" size=${12} /> No reply sent
  </div>`;
}

// HeartbeatFold is a stretch of all-clear heartbeats drawn as one row, the
// way a tool group is: how many, that nothing needs the owner, and the span
// of time they cover. Opened, each heartbeat keeps its snapshot, its tools
// and its all-clear, drawn by the transcript's own renderer.
function HeartbeatFold({ room, item, renderItem }) {
  const [open, setOpen] = useOpen(item.id);
  const n = item.runs.length;
  const first = clockTime(item.runs[0].at);
  const last = clockTime(item.runs[n - 1].at);
  const span = n > 1 && first && last && first !== last ? `${first} – ${last}` : last;
  return html`<div data-heartbeat-fold>
    <button type="button" onClick=${() => setOpen(!open)} aria-expanded=${open}
      title=${open ? 'Hide these heartbeats' : 'Show each heartbeat'}
      class="flex w-full items-center gap-1.5 py-1 text-sm text-muted hover:text-fg">
      <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${14} />
      <${Icon} name="pulse" size=${13} class="text-faint" />
      <span>${n === 1 ? 'Heartbeat' : `${n} heartbeats`}</span>
      <span class="inline-flex items-center gap-1 text-xs text-faint">· <${Icon} name="check" size=${12} class="text-ok" /> all clear</span>
      ${span && html`<span class="ml-auto shrink-0 text-xs text-faint tabular-nums">${span}</span>`}
    </button>
    ${open && html`<div class="ml-[7px] pl-4 border-l border-line flex flex-col gap-3 py-1">
      ${item.runs.map((run) => html`<div key=${run.id} class="flex flex-col gap-0.5">
        <${EventCard} room=${room} event=${run.event.event} text=${run.event.msg.content} at=${run.at} compact />
        ${run.items.map((x) => renderItem(x, false))}
        <${QuietLine} />
      </div>`)}
    </div>`}
  </div>`;
}

// HeartbeatCut is one heartbeat that never replied: the server restarted
// underneath it or the turn simply ended. Drawn like a fold of one — pulse,
// what happened, the time — opening to the snapshot and the work it managed.
function HeartbeatCut({ room, item, renderItem }) {
  const [open, setOpen] = useOpen(item.id);
  const run = item.run;
  const label = item.reason === 'restart' ? 'cut off by a NusaShell restart'
    : item.reason === 'died' ? 'cut off — the server died'
    : 'ended without a reply';
  const title = item.reason === 'restart'
    ? 'NusaShell restarted during this heartbeat, so it never replied — its checks are inside'
    : item.reason === 'died'
    ? 'The server died during this heartbeat, so it never replied — its checks are inside'
    : 'This heartbeat ended without a reply';
  return html`<div data-heartbeat-cut=${item.reason}>
    <button type="button" onClick=${() => setOpen(!open)} aria-expanded=${open}
      title=${title}
      class="flex w-full items-center gap-1.5 py-1 text-sm text-muted hover:text-fg">
      <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${14} />
      <${Icon} name="pulse" size=${13} class="text-faint" />
      <span>Heartbeat</span>
      <span class="inline-flex items-center gap-1 text-xs text-warn">· <${Icon} name="alert" size=${12} class="text-warn" /> ${label}</span>
      ${run.at && html`<span class="ml-auto shrink-0 text-xs text-faint tabular-nums">${clockTime(run.at)}</span>`}
    </button>
    ${open && html`<div class="ml-[7px] pl-4 border-l border-line flex flex-col gap-3 py-1">
      <${EventCard} room=${room} event=${run.event.event} text=${run.event.msg.content} at=${run.at} compact />
      ${run.items.map((x) => renderItem(x, false))}
    </div>`}
  </div>`;
}

function CopyButton({ text, label = 'Copy' }) {
  const [done, setDone] = useState(false);
  return html`<button type="button" title=${label} aria-label=${label}
    onClick=${() => navigator.clipboard?.writeText(text).then(() => { setDone(true); setTimeout(() => setDone(false), 1200); })}
    class="inline-flex items-center justify-center size-7 shrink-0 rounded-md text-faint hover:text-fg hover:bg-hover">
    <${Icon} name=${done ? 'check' : 'copy'} size=${14} />
  </button>`;
}

// ReplyMeta says who answered and how fast. On a narrow row the name is cut
// first; the time and speed stay whole.
function ReplyMeta({ author, stats }) {
  const name = replyName(author, state);
  const pace = replyPace(stats);
  if (!name && !pace) return null;
  return html`<span data-reply-meta class="flex min-w-0 items-center gap-1 ml-2 text-xs text-faint tabular-nums">
    ${name && html`<span class="truncate" title=${name}>${name}</span>`}
    ${pace && html`<span class="shrink-0 whitespace-nowrap" title="Average over the whole turn, tools included. Token count is estimated.">${name ? '· ' : ''}${pace}</span>`}
  </span>`;
}

// Delivery is what a reply took to a chat: the files sent with it, the
// chats that refused it, and the chat's receipt — one tick delivered, two
// ticks read.
const RECEIPT = { delivered: ['check', 'Delivered', 'text-faint'], read: ['checks', 'Read', 'text-accent'] };
const CHANNEL_NAME = { whatsapp: 'WhatsApp', telegram: 'Telegram' };
function Delivery({ room, item }) {
  const mark = RECEIPT[item.receipt];
  return html`<div class="flex flex-col items-start gap-1 -mt-2">
    ${item.files.length > 0 && html`<span class="text-2xs text-faint">Sent to the chat</span>`}
    <${Attachments} room=${room} list=${item.files} start />
    ${item.failures?.length > 0 && html`<div data-delivery-failed class="flex flex-col items-start gap-0.5">
      ${item.failures.map((f, i) => html`<span key=${i} class="inline-flex items-start gap-1 text-2xs text-warn max-w-full">
        <${Icon} name="alert" size=${14} class="mt-px shrink-0" />
        <span class="min-w-0 break-words">Not delivered${f.channel ? ` to ${CHANNEL_NAME[f.channel] || f.channel}` : ''} — ${f.reason}</span>
      </span>`)}
    </div>`}
    ${mark && html`<span class="inline-flex items-center gap-1 text-2xs text-faint" title=${mark[1] + ' in the chat'}>
      <${Icon} name=${mark[0]} size=${14} class=${mark[2]} />${mark[1]}
    </span>`}
  </div>`;
}

// Annotations lists the live-page marks a message carried: the badge
// number on the screenshot, what was marked, and the owner's comment.
function Annotations({ list }) {
  if (!list?.length) return null;
  return html`<div class="flex flex-col items-end gap-1 max-w-[85%]">
    ${list.map((a, i) => html`<div key=${i} class="inline-flex items-start gap-2 max-w-full px-2.5 py-1.5 rounded-lg border border-line bg-panel text-sm">
      <${Marker} n=${a.marker} class="mt-px" />
      <span class="min-w-0 flex flex-col leading-snug">
        <span class="truncate font-mono text-xs text-muted" title=${a.descriptor?.selector || a.descriptor?.pageUrl || ''}>${a.descriptor ? annotationLabel(a.descriptor) : a.label}</span>
        ${a.comment && html`<span class="break-words">${a.comment}</span>`}
      </span>
    </div>`)}
  </div>`;
}

// EditSheet is the rewrite card a user message opens into: the text, the
// references riding in it, and the files it carries — the stored ones
// kept by index, new ones uploaded into the draft's own added list.
// Nothing touches the room's files; Save sends buildEditBody's
// replacement and Cancel drops the draft.
function EditSheet({ room, msg, text, onClose }) {
  // Capability evidence can land after the sheet opens; the add affordance
  // and the strip's notice must follow that answer even when no file is
  // staged yet (and StudioReferences itself is therefore not mounted).
  useStore();
  const [draft, setDraft] = useState(() => ({
    text,
    refs: referencesFromStored(msg.content, msg.references),
    // lost holds the selections an edit broke: the text may name them again.
    lost: [],
    kept: fileAttachments(msg).map((_, i) => i),
    added: [],
  }));
  // added is a mutable list — uploads settle into it in place, the way
  // r.files does — so its array identity must survive every setDraft.
  const draftRef = useRef(draft);
  draftRef.current = draft;
  const area = useRef();
  const editRef = useRef();
  const fileInput = useRef();
  const bump = () => setDraft((d) => ({ ...d }));
  const stored = fileAttachments(msg);
  const studio = studioKind(room);
  const agentRoom = selection(room).runtime === 'agent';
  // The room takes new files the way the composer does: a speech studio
  // none, an image or music studio only when its model reads images, a
  // video studio frames and audio, any other room everything.
  const evidence = studio ? studioEvidence(room) : null;
  const canAdd = !studio || studioReferenceAvailable(studio, evidence || {});
  // draftFiles is the edited message's reference list in wire order — kept
  // stored files by their original indexes, then additions — so intake and
  // the save gate count exactly what regeneration would carry.
  const draftFiles = (exclude) => {
    const kept = new Set(draftRef.current.kept);
    const keptFiles = [...kept].sort((a, b) => a - b).map((i) => keptFileChip(stored[i], i)).filter(Boolean);
    return [...keptFiles, ...draftRef.current.added.filter((f) => f !== exclude)];
  };
  const intakeNow = (exclude) => studioIntakeState(room, draftFiles(exclude));
  const dropFile = (f) => {
    if (f.kept !== undefined) {
      setDraft((d) => ({ ...d, kept: d.kept.filter((i) => i !== f.kept) }));
      return;
    }
    f.abort?.();
    if (f.preview) URL.revokeObjectURL(f.preview);
    const i = draftRef.current.added.indexOf(f);
    if (i >= 0) draftRef.current.added.splice(i, 1);
    bump();
  };
  const addFiles = (list) => intakeFileBatch(room, list, () => intakeNow(), (file) => {
    const f = { key: newRequestId(), name: file.name || 'file', size: file.size, mediaType: file.type, preview: URL.createObjectURL(file), status: 'uploading' };
    draftRef.current.added.push(f);
    bump();
    uploadInto(draftRef.current.added, f, (signal) => api.upload(file, signal), () => ({}), (done) => {
      if (!studio) return;
      // Same correction as the composer draft: the sniffed type may
      // remove a structurally impossible file, but evidence that changed
      // after staging stays the owner-visible strip/send-gate state.
      const message = studioMediumRefusal(studio, mediaKindOf(done.mediaType || done.name));
      if (message) { dropFile(done); toast(message, 'info'); }
    });
  });
  // A dragged selection lands where the caret is, the way a picked one does:
  // the text and its references change together. A thread with no label has
  // no name to mention, so it writes nothing.
  const dropReference = (c) => {
    const d = draftRef.current;
    const el = area.current;
    let text = d.text, refs = d.refs;
    let at = Math.min(el ? el.selectionStart : text.length, text.length);
    for (const item of [c, ...(c.also || [])]) {
      if (item.kind === 'conversation' && !item.name) continue;
      const next = insertReference(text, at, item, refs);
      at += next.text.length - text.length;
      text = next.text;
      refs = next.refs;
    }
    setDraft((cur) => ({ ...cur, text, refs }));
    requestAnimationFrame(() => { const a = area.current; if (a) { a.focus(); a.setSelectionRange(at, at); } });
  };
  // The files row is the kept stored files in their kept order, then the
  // added ones — the same order the edit sends them in.
  const sheetFiles = [
    ...[...draft.kept].sort((a, b) => a - b).map((i) => keptFileChip(stored[i], i)).filter(Boolean),
    ...draft.added,
  ];
  const annList = msg.annotations;
  const pending = draft.added.some((f) => f.status === 'uploading' || f.status === 'error');
  const body = pending ? null : buildEditBody(msg, draft);
  const save = () => { if (body && editMessage(room, msg, body, sheetFiles)) onClose(); };
  return html`<div class="w-full max-w-[85%] rounded-2xl border border-line bg-raised p-2"
    onDragOver=${(e) => {
      if ([...(e.dataTransfer?.types || [])].includes('Files')) { e.preventDefault(); return; }
      // A studio room's sheet takes files only, the way its composer does.
      if (!studio && DRAG_KINDS.includes(dragKind(e.dataTransfer))) e.preventDefault();
    }}
    onDrop=${(e) => {
      if (!studio) {
        const c = readDrag(e.dataTransfer);
        if (c && DRAG_KINDS.includes(c.kind)) {
          e.preventDefault();
          if ([c, ...(c.also || [])].length > DRAG_MAX) { toast(DRAG_MAX_TEXT, 'info'); return; }
          dropReference(c);
          return;
        }
      }
      const { files, skippedDir } = collectDropped(e.dataTransfer);
      if (!files.length && !skippedDir) return;
      e.preventDefault();
      if (skippedDir) toast(DROPPED_FOLDER_TEXT, 'info');
      if (files.length) addFiles(files.map((x) => x.file));
    }}>
    ${(sheetFiles.length > 0 || canAdd) && html`<div>
      ${sheetFiles.length > 0 && html`<${StudioReferences} room=${room} files=${sheetFiles} kind=${studio} onRemove=${dropFile} />`}
      ${canAdd && html`<div class=${cx('flex items-center gap-2 px-3 pb-1', !sheetFiles.length && 'pt-1')}>
        <input ref=${fileInput} type="file" multiple class="hidden"
          accept=${studio === 'image' || studio === 'music' ? 'image/*' : studio === 'video' ? 'image/*,audio/*' : undefined}
          onChange=${(e) => { addFiles([...e.target.files]); e.target.value = ''; }} />
        <button type="button" onClick=${() => fileInput.current?.click()}
          aria-label="Add files to this message" title="Add files to this message"
          class="inline-flex items-center gap-1 h-7 px-2 rounded-md text-xs text-muted hover:text-fg hover:bg-hover">
          <${Icon} name="paperclip" size=${12} />Add
        </button>
      </div>`}
    </div>`}
    ${annList?.length > 0 && html`<div class="flex flex-col items-start gap-1 px-3 pb-1">
      <${Annotations} list=${annList} />
      <span class="text-xs text-faint">Marks stay with this message.</span>
    </div>`}
    ${studio && canAdd && html`<p class="px-3 pb-1 text-xs text-faint">Drop files here to add them.</p>`}
    <textarea ref=${area} class="w-full min-h-20 resize-y bg-transparent outline-none px-2 py-1.5 text-base" value=${draft.text} autofocus
      onBeforeInput=${(e) => { editRef.current = { start: e.target.selectionStart, end: e.target.selectionEnd, type: e.inputType || '' }; }}
      onInput=${(e) => {
        const before = editRef.current || {};
        editRef.current = null;
        setDraft((d) => {
          const moved = editReferences(d.text, e.target.value, d.refs, d.lost, before.start, before.end, before.type);
          return { ...d, refs: moved.refs, lost: moved.lost, text: e.target.value };
        });
      }}
      onKeyDown=${(e) => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) save(); if (e.key === 'Escape') onClose(); }}></textarea>
    <div class="flex items-center justify-between gap-2 px-1">
      <span class="text-xs text-faint">${studio
        ? 'Regenerates with these references and settings. Later messages are replaced.'
        : agentRoom
          ? 'Later messages are replaced and the agent starts a new session with a recap. File changes it made after this message stay.'
          : 'Regenerates from here — later messages are replaced.'}</span>
      <div class="flex gap-2">
        <${Button} kind="ghost" onClick=${onClose}>Cancel</${Button}>
        <${Button} kind="primary" onClick=${save} disabled=${!body}>Send</${Button}>
      </div>
    </div>
  </div>`;
}

// UserMessage draws one prompt: the owner's own words as a right-hand bubble,
// or a line that is not the owner's — a relay, the fusion lead's brief, an
// automation or a board ticket — as a block headed by who sent it. origin is
// the provenance the line carries (lib/turn.js provenance): the head, the
// chat line, and the quote are drawn from it, and the text is always the
// sender's words alone, rendered literally.
function UserMessage({ id, room, msg, text, refs, files, annotations, pending, steer, enter = false, origin = {} }) {
  const [editing, setEditing] = useState(false);
  // Layout says who the line is from — another thread, an automation, the
  // board, a linked chat, the owner. Whether it may be rewritten is the
  // server's answer on the line itself: editable is true only where
  // turn.edit accepts this message as its target.
  // A steered input is not a prompt the owner can rewrite either: it was
  // folded into the turn that already consumed it, and the bubble drawn from
  // the journal never offers an edit.
  const canEdit = !!msg?.editable && !steer && !isBusy(room);
  const attList = files ? files.filter((f) => !f.pickId) : msg?.attachments;
  const annList = annotations || (files ? files.filter((f) => f.pickId) : msg?.annotations);
  const hasExtras = !!(attList?.length || annList?.length);
  if (editing) {
    return html`<div class="flex justify-end"><${EditSheet} room=${room} msg=${msg} text=${text} onClose=${() => setEditing(false)} /></div>`;
  }
  // A foreign prompt is a block headed by its sender. A chat message is
  // the owner's bubble with a line naming who wrote it and where, and the
  // message it answers quoted inside — all from the chat record.
  const head = senderHead(origin, room);
  const chat = chatOrigin(origin.chat);
  const quote = origin.chat?.quote || '';
  const lost = origin.chat?.lost || 0;
  const shownRefs = referencesFromStored(text, refs || msg?.references);
  // What the message carried: a bubble shows its extras above it; a block
  // from another thread shows them inside, under its head, where they read as its own.
  const block = head != null;
  const extras = html`<${Attachments} room=${room} list=${attList} start=${!!block} />
    <${Annotations} list=${annList} />`;
  return html`<div class=${cx('msg-with-actions relative flex flex-col items-end gap-1', enter && 'msg-enter')}>
    ${(chat || steer) && html`<div data-user-meta class="flex items-center gap-1.5 text-2xs text-faint">
      ${chat && html`<span class="inline-flex items-center gap-1" title=${chat.who ? `Sent by ${chat.who === 'You' ? 'you' : chat.who} through ${chat.channel}` : `Arrived through ${chat.channel}`}>
        <${Icon} name="message" size=${12} />${chat.label}
      </span>`}
      ${chat && steer && html`<span aria-hidden="true">·</span>`}
      ${steer && html`<span title="Sent while the turn was running; it joined that turn">steered</span>`}
    </div>`}
    ${!block && extras}
    ${(text || hasExtras) && block && html`<div class=${cx('max-w-[85%] min-w-0 sm:min-w-72 rounded-2xl bg-raised border border-accent/25 overflow-hidden break-words', steer && 'border-dashed', pending && 'opacity-70')}>
      <${SenderHead} head=${head} room=${room} />
      ${hasExtras && html`<div class="px-3.5 pt-2 pb-1 flex flex-col items-start gap-1">${extras}</div>`}
      ${text && html`<div class="px-3.5 py-2.5"><${PromptText} id=${id} text=${text} refs=${shownRefs} room=${room} bleed="-mx-3.5 -mb-2.5" /></div>`}
    </div>`}
    ${(text || quote) && !block && html`<div class=${cx('max-w-[85%] min-w-0 rounded-2xl bg-raised border border-line px-3.5 py-2 break-words', steer && 'border-dashed', pending && 'opacity-70')}>
      ${quote && html`<div data-reply-quote class=${cx('border-l-2 border-accent/60 pl-2.5 text-sm leading-snug', text && 'mb-2')}>
        <div class="text-2xs text-faint">In reply to</div>
        <div class="text-muted line-clamp-3 whitespace-pre-wrap" title=${quote}>${quote}</div>
      </div>`}
      ${text && html`<${PromptText} id=${id} text=${text} refs=${shownRefs} room=${room} bleed="-mx-3.5 -mb-2" />`}
    </div>`}
    ${lost > 0 && html`<span class="inline-flex items-center gap-1 text-2xs text-faint">
      <${Icon} name="paperclip" size=${12} />${lost === 1 ? '1 more file' : `${lost} more files`} could not be passed on
    </span>`}
    <div class="msg-actions flex gap-0.5">
      <${CopyButton} text=${text} label="Copy message" />
      ${canEdit && html`<button type="button" title="Edit and regenerate" aria-label="Edit and regenerate" onClick=${() => setEditing(true)}
        class="inline-flex items-center justify-center size-7 rounded-md text-faint hover:text-fg hover:bg-hover"><${Icon} name="pencil" size=${14} /></button>`}
    </div>
  </div>`;
}

// mediaAction is the slot a reply's media gets under it: a studio room's
// generated file offers "Use as reference" / "Use as first frame" when
// referenceAction says its stored file can feed the draft. Everywhere
// else the slot is empty and the media renders as it always has.
const mediaAction = (r) => (a) => {
  const act = referenceAction(r, a);
  return act ? html`<button type="button" title=${act.label} aria-label=${act.label}
    onClick=${() => useAsReference(r, a)}
    class="text-xs text-muted hover:text-fg">${act.label}</button>` : null;
};

// HookNote is one lifecycle hook's reminder (ADR-0023 §7): a compact line
// that opens to what the hook added. It is never drawn as a message or as
// the raw <system-reminder> record the model reads.
function HookNote({ msg }) {
  const rem = hookReminder(msg.content);
  if (!rem) return null;
  return html`<details data-hook-note=${rem.event} class="text-sm text-muted py-1">
    <summary class="list-none cursor-pointer inline-flex items-center gap-1.5 hover:text-fg">
      <${Icon} name="terminal" size=${13} /> ${rem.label}
    </summary>
    <pre class="rawtext mt-1">${rem.text}</pre>
  </details>`;
}

// ThoughtNote is one context note inside a Thoughts run: labelled Context,
// its <system-reminder> blocks unwrapped to escaped text — stacked blocks
// read in order, split by a rule.
function ThoughtNote({ item }) {
  const bodies = reminderBodies(item.msg.content);
  const list = bodies.length ? bodies : [reminderBody(item.msg.content)];
  const rule = html`<hr class="border-0 border-t border-line my-2" />`;
  return html`<div data-context>
    <div class="text-2xs uppercase tracking-wide text-faint">Context</div>
    ${list.map((body, i) => html`<div key=${i}>${i > 0 && rule}<pre class="rawtext mt-1">${body}</pre></div>`)}
  </div>`;
}

function Thoughts({ room, run, live }) {
  const [open, setOpen] = useOpen(run.id);
  return html`<div>
    <button type="button" onClick=${() => setOpen(!open)} aria-expanded=${open}
      class="flex items-center gap-1.5 py-1 text-sm text-muted hover:text-fg">
      <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${14} />
      <span class=${live ? 'shimmer' : ''}>${live ? 'Thinking' : 'Thoughts'}</span>
    </button>
    ${open && html`<div class="ml-[7px] pl-4 border-l border-line text-muted text-sm max-h-96 overflow-y-auto">
      <div class="flex flex-col gap-2">
        ${run.items.map((x) => x.kind === 'note'
          ? html`<${ThoughtNote} key=${x.id} item=${x} />`
          : html`<${Markdown} key=${x.id} text=${x.text} room=${room} />`)}
      </div>
    </div>`}
  </div>`;
}

function Activity({ room, item, live, cwd }) {
  const [open, setOpen] = useOpen(item.id);
  const [drawSteps, setDrawSteps] = useState(stepPages.get(item.id) ?? STEP_PAGE);
  const column = useRef();
  const following = useRef(true);
  const drawn = useRef(drawSteps);
  const height = useRef(0);
  const runs = thoughtRuns(item.items);
  const tools = runs.filter((x) => x.kind === 'tool').map((x) => x.item);
  // An open column is a scroll box, so the transcript grows by its height, not
  // by every step. It opens at its newest step and stays there while the reader
  // is at its bottom; earlier steps paged in above keep the rows being read.
  useLayoutEffect(() => {
    const el = column.current;
    if (!el) return;
    if (drawn.current !== drawSteps) el.scrollTop += el.scrollHeight - height.current;
    else if (following.current) el.scrollTop = el.scrollHeight;
    drawn.current = drawSteps;
    height.current = el.scrollHeight;
  });
  const onScroll = (e) => {
    const el = e.currentTarget;
    following.current = el.scrollHeight - el.scrollTop - el.clientHeight < 16;
  };
  // A row the reader opens inside the box is their gesture away from its newest step.
  const onOpenRow = (e) => { if (e.target.closest?.('[aria-expanded]')) following.current = false; };
  const showEarlier = () => {
    const next = drawSteps + STEP_PAGE;
    stepPages.set(item.id, next);
    setDrawSteps(next);
  };
  // group() admits only reasoning, tool, and note items, so a thoughts run
  // is the only other entry thoughtRuns can produce here.
  const renderRun = (run, isLast) => {
    if (run.kind === 'thoughts') {
      const tail = run.items[run.items.length - 1];
      return html`<${Thoughts} key=${run.id} room=${room} run=${run} live=${live && isLast && tail.kind === 'reasoning'} />`;
    }
    if (run.kind === 'tool') {
      return html`<${ToolRow} key=${run.item.id} room=${room} item=${run.item} cwd=${cwd} />`;
    }
    return null;
  };
  if (!tools.length) return runs.map((run, i) => renderRun(run, i === runs.length - 1));
  // The same value the rows read decides the count: a failure is an exit, a
  // signal, or a failed call; a timeout is its own number. A stop and a cancel
  // are deliberate and are not counted against the group.
  const endings = tools.map(toolEnding);
  const failed = endings.filter((e) => e.kind === 'exit' || e.kind === 'signal' || e.kind === 'failed').length;
  const timedOut = endings.filter((e) => e.kind === 'timeout').length;
  const toolText = live ? `Working · ${tools.length} ${tools.length === 1 ? 'step' : 'steps'}` : `Used ${tools.length} ${tools.length === 1 ? 'tool' : 'tools'}`;
  // Folded, the group shows the newest step — or the command that runs now: a
  // step that asked for several calls waits on it, and its Stop belongs in view.
  const running = runs.findLast((run) => run.kind === 'tool' && run.item.stoppable && toolEnding(run.item).kind === 'running');
  const tail = !open && live ? (running ? [running] : runs.slice(-1)) : [];
  // The newest drawSteps steps, with the thoughts among them; older ones wait
  // behind "Show earlier steps".
  let first = runs.length;
  for (let seen = 0; first > 0 && seen < drawSteps;) {
    first--;
    if (runs[first].kind === 'tool') seen++;
  }
  const hiddenSteps = Math.max(0, tools.length - drawSteps);
  // What the tools showed the model stays in view while the run is folded.
  const media = open ? [] : tools.flatMap((t) => t.attachments || []);
  return html`<div>
    <button type="button" onClick=${() => setOpen(!open)} aria-expanded=${open}
      class="flex items-center gap-1.5 py-1 text-sm text-muted hover:text-fg">
      <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${14} />
      <span class=${live ? 'shimmer' : ''}>${toolText}</span>
      ${failed > 0
        ? html`<span class="text-bad text-xs"> · ${failed} failed</span>`
        : timedOut > 0 && html`<span class="text-warn text-xs"> · ${timedOut} timed out</span>`}
    </button>
    ${media.length > 0 && html`<div class="ml-[21px] my-1"><${ToolMedia} room=${room} list=${media} size="strip" /></div>`}
    ${open && html`<div ref=${column} onScroll=${onScroll} onClick=${onOpenRow} class="ml-[7px] pl-4 border-l border-line flex flex-col max-h-[min(26rem,55vh)] overflow-y-auto">
      ${hiddenSteps > 0 && html`<button type="button" onClick=${showEarlier} class="h-8 shrink-0 text-left text-xs text-muted hover:text-fg">Show earlier steps (${hiddenSteps})</button>`}
      ${runs.slice(first).map((run, i, list) => renderRun(run, i === list.length - 1))}
    </div>`}
    ${tail.length > 0 && html`<div class="ml-[7px] pl-4 border-l border-line flex flex-col">
      ${tail.map((run, i, list) => renderRun(run, i === list.length - 1))}
    </div>`}
  </div>`;
}

// GuardLine is one guard denial from the server's record (ADR-0015 §4):
// the checkpoint says what was stopped and the record's mechanical reason
// says why. The line's stored body is the feedback a model reads — a
// control-plane record, never the owner's words — so it is not rendered.
// Each checkpoint's denial has a "could not check" variant for a
// checkFailed record; the flag is the server's, never read off the reason.
const GUARD_DENIAL_COPY = {
  reply: ['Guard withheld a reply — the contact never received it.', 'Guard could not check a reply — the contact never received it.'],
  input: ['Guard declined this message — the assistant was told to refuse it.', 'Guard could not check this message — the assistant was told to refuse it.'],
  tool: ['Guard declined a tool call — it never ran.', 'Guard could not check a tool call — it never ran.'],
};
export function GuardLine({ item }) {
  const g = item?.guard || {};
  const what = (GUARD_DENIAL_COPY[g.checkpoint] || GUARD_DENIAL_COPY.tool)[g.checkFailed ? 1 : 0];
  // The mechanical reason already ends with the pick's confidence
  // ("deny at 0.90 confidence"), so the record's `confidence` is not
  // repeated here.
  const why = g.reason || '';
  return html`<div data-guard-line=${g.checkpoint || ''} class="flex items-start gap-2 py-1 px-1 text-sm text-muted">
    <${Icon} name="shield" size=${14} class="mt-0.5 shrink-0 text-warn" />
    <div class="min-w-0">
      ${g.misconfigured
        // A configuration gap, not a judgment: the reason would only
        // repeat this sentence, so the remedy line replaces it.
        ? html`<p class="text-warn">The guard denied this because no guard model is assigned — every guarded checkpoint denies. <a href="#/settings/models" class="underline">Assign one in Settings → Models</a></p>`
        : html`<p>${what}</p>
          ${why && html`<p class="text-xs text-faint">${why}</p>`}`}
    </div>
  </div>`;
}

// ApprovalCard is a permission question from the running agent. A pending
// card says what kind of thing is asked, shows the command or target in the
// tool card's clamped block so the answers stay in reach, and offers the
// answers. A settled card folds to one line that opens again.
const APPROVAL_ASK = {
  execute: 'The agent wants to run a command',
  edit: 'The agent wants to edit a file',
  delete: 'The agent wants to delete something',
  move: 'The agent wants to move something',
  read: 'The agent wants to read something',
  search: 'The agent wants to search',
  fetch: 'The agent wants to fetch from the web',
  switch_mode: 'The agent wants to change its mode',
};

// approvalSubject reads what the request is about. A shell request's command
// is in its input; a stored input can be cut short and no longer parse, so the
// title, which carries the command too, is the fallback.
function approvalSubject(r) {
  let args = null;
  try { args = JSON.parse(r.input || ''); } catch { /* cut or not JSON */ }
  const command = r.action === 'execute' && typeof args?.command === 'string' ? args.command : '';
  return {
    text: command || r.title || r.action,
    note: command && typeof args.description === 'string' ? args.description : '',
    // The raw input is worth a toggle only when it says more than the block.
    more: !!r.input && !(command && Object.keys(args).every((k) => k === 'command' || k === 'description')),
  };
}

export function ApprovalCard({ room, seg }) {
  const r = seg.request;
  const [showInput, setShowInput] = useOpen(seg.id + ':input');
  const [showAsked, setShowAsked] = useOpen(seg.id + ':asked');
  const chosen = (r.options || []).find((o) => o.id === seg.optionId);
  const allows = (r.options || []).filter((o) => o.choice.startsWith('allow'));
  const rejects = (r.options || []).filter((o) => !o.choice.startsWith('allow'));
  const pending = seg.status === 'pending';
  const { text, note, more } = approvalSubject(r);
  const shell = r.action === 'execute';
  const detail = html`<div class="mt-2 flex flex-col gap-2">
    ${note && html`<p class="text-muted break-words">${note}</p>`}
    <div data-approval-subject class="rounded-lg border border-line bg-raised px-3 py-2">
      <${Clip} id=${seg.id + ':subject'} text=${text} mode="head" lang=${shell ? 'bash' : ''} />
    </div>
    ${more && html`<div>
      <button type="button" class="text-xs text-faint underline" aria-expanded=${showInput} onClick=${() => setShowInput(!showInput)}>${showInput ? 'hide' : 'show'} input</button>
      ${showInput && html`<pre class="rawtext mt-1.5 max-h-48 overflow-auto">${r.input}</pre>`}
    </div>`}
  </div>`;

  if (!pending) {
    const outcome = seg.status === 'answered' ? chosen?.name || seg.optionId : 'Withdrawn';
    return html`<div class="rounded-xl border border-line bg-panel px-3 py-2 text-sm">
      <button type="button" aria-expanded=${showAsked} onClick=${() => setShowAsked(!showAsked)} class="w-full flex items-center gap-2 text-left text-muted hover:text-fg">
        <${Icon} name="shield" size=${14} class="shrink-0 text-faint" />
        <span class="shrink-0 font-medium text-fg">${outcome}</span>
        <span class="min-w-0 flex-1 truncate font-mono text-xs">${text.split('\n')[0]}</span>
        <${Icon} name=${showAsked ? 'chevronUp' : 'chevronDown'} size=${14} class="shrink-0" />
      </button>
      ${showAsked && html`${seg.status !== 'answered' && html`<p class="text-muted mt-2">The turn ended before an answer.</p>`}${detail}`}
    </div>`;
  }

  return html`<div role="alert" class="rounded-xl border border-warn/40 bg-warn/10 px-4 py-3 text-sm">
    <div class="flex items-center gap-2.5">
      <${Icon} name="shield" class="shrink-0 text-warn" />
      <div class="min-w-0 font-medium">${APPROVAL_ASK[r.action] || 'The agent asks for permission'}</div>
    </div>
    ${detail}
    <div class="flex flex-wrap justify-end gap-2 mt-2.5">
      ${rejects.map((o) => html`<${Button} key=${o.id} kind="ghost" disabled=${!!seg.answering} busy=${seg.answering === o.id}
        onClick=${() => answerApproval(room, seg, o.id)}>${o.name}</${Button}>`)}
      ${allows.map((o) => html`<${Button} key=${o.id} kind=${o.choice === 'allow_once' ? 'primary' : 'default'} disabled=${!!seg.answering} busy=${seg.answering === o.id}
        onClick=${() => answerApproval(room, seg, o.id)}>${o.name}</${Button}>`)}
    </div>
  </div>`;
}

// PlanCard shows an agent's plan: each entry with its status.
const PLAN_MARK = { completed: ['check', 'text-ok'], in_progress: ['play', 'text-accent'], pending: ['clock', 'text-faint'] };
function PlanCard({ entries }) {
  const list = Array.isArray(entries) ? entries : [];
  if (!list.length) return null;
  const done = list.filter((e) => e.status === 'completed').length;
  return html`<div class="rounded-xl border border-line bg-panel px-4 py-3 text-sm">
    <div class="flex items-center gap-2 text-xs text-muted mb-2"><span class="font-medium text-fg">Plan</span><span>${done} of ${list.length} done</span></div>
    <ol class="flex flex-col gap-1.5">
      ${list.map((e, i) => {
        const [icon, tone] = PLAN_MARK[e.status] || PLAN_MARK.pending;
        return html`<li key=${i} class="flex items-start gap-2">
          <${Icon} name=${icon} size=${14} class=${cx('mt-0.5 shrink-0', tone)} />
          <span class=${cx('min-w-0 break-words', e.status === 'completed' && 'text-muted line-through')}>${e.content || e.title}</span>
          ${e.priority === 'high' && html`<span class="ml-auto shrink-0 text-2xs text-warn">high</span>`}
        </li>`;
      })}
    </ol>
  </div>`;
}

function Status({ room }) {
  const [, tick] = useState(0);
  useEffect(() => { const t = setInterval(() => tick((n) => n + 1), 1000); return () => clearInterval(t); }, []);
  const view = liveStatus(room);
  if (!view) return null;
  if (!view.provider) {
    return html`<div class="flex items-center gap-2 text-sm text-muted py-1" role="status">
      <span class="orb live"></span>
      <span class="shimmer">${view.text}</span>
      ${view.note && html`<span class="text-faint text-xs">${view.note}</span>`}
      ${view.counter > 0 && html`<span class="text-faint text-xs">${view.counter}s</span>`}
      ${view.slow && html`<span class="text-faint text-xs">Stop ends this turn.</span>`}
    </div>`;
  }
  const live = room.live;
  // Seconds left of a pause the server announced with its length.
  const left = Math.max(0, Math.ceil((((live?.phase?.at || 0) + (live?.phase?.retryAfterMs || 0)) - Date.now()) / 1000));
  let text = 'Working';
  if (room.pendingOpen) text = 'Sending';
  else if (room.settling) text = 'Finishing';
  else if (live?.canceling) text = 'Stopping';
  else if (live?.phase?.phase === 'retry_wait') text = `Provider busy — retrying in ${left}s`;
  // Once the pause is over the call is out: back to Working until it answers.
  else if (live?.phase?.phase === 'slow_down' && left > 0) text = `Slowing down — next call in ${left}s`;
  else if (live?.phase?.phase === 'offline') text = 'Waiting for internet connection';
  else if (live?.phase?.phase === 'hooks') text = 'Running hooks';
  else if (room.info?.compacting || live?.phase?.phase === 'compacting') text = COMPACTING;
  else if (live?.phase?.phase === 'reasoning') text = 'Thinking';
  const secs = live ? turnSeconds(live) : 0;
  return html`<div class="flex items-center gap-2 text-sm text-muted py-1" role="status">
    <span class="orb live" style=${live?.phase?.phase === 'retry_wait' ? 'background:var(--bad)' : live?.phase?.phase === 'offline' ? 'background:var(--warn)' : ''}></span>
    <span class="shimmer">${text}…</span>
    ${secs === null ? html`<span class="text-faint text-xs">—</span>` : secs > 2 && html`<span class="text-faint text-xs">${secs >= 60 ? Math.floor(secs / 60) + 'm ' : ''}${secs % 60}s</span>`}
  </div>`;
}

function HonestyCard({ room }) {
  const [, tick] = useState(0);
  useEffect(() => { const t = setInterval(() => tick((n) => n + 1), 1000); return () => clearInterval(t); }, []);
  const card = honestyCard(room);
  if (!card) return null;
  // One click closes the failure: neither the stored-failure card nor the
  // interrupted card takes this one's place.
  const dismiss = () => { dismissInterruption(room); dismissFailure(room); };
  return html`<div role="alert" class="rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-sm">
    <div class="flex items-start gap-2.5">
      <${Icon} name="alert" class="text-bad mt-0.5" />
      <div class="flex-1 min-w-0">
        <div class="font-medium break-words">${card.title}</div>
        ${card.body && html`<p class="text-muted mt-1 break-words">${card.body}</p>`}
        ${card.message && html`<p class="mt-1 break-words">${card.message}</p>`}
        ${card.retryOff && html`<p class="text-muted mt-1">${card.retryOff}</p>`}
        ${card.incomplete && html`<p class="text-muted mt-1">The turn failed after it started answering — the answer above is incomplete.</p>`}
        ${card.queue > 0 && html`<p class="text-faint mt-1">${card.queue} queued messages stay queued. None is reported sent.</p>`}
      </div>
    </div>
    <div class="flex justify-end gap-2 mt-2">
      <${Button} kind="ghost" onClick=${dismiss}>Dismiss</${Button}>
      ${card.retry && html`<${Button} onClick=${() => retry(room)}><${Icon} name="refresh" size=${14} /> Retry</${Button}>`}
    </div>
  </div>`;
}

export function FailedCard({ room }) {
  const f = failureFor(room);
  if (!f) return null;
  // The missing stored agent (B-144) is its own card, triggered by the code
  // alone: the sentence is the design's, there is no Retry on the dead
  // binding, and nothing falls back to a provider. "Choose an agent" opens the
  // picker the composer already has.
  if (f.code === 'agent_unavailable') {
    return html`<div role="alert" data-agent-gone class="rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-sm">
      <div class="flex items-start gap-2.5">
        <${Icon} name="alert" class="text-bad mt-0.5" />
        <div class="flex-1 min-w-0">
          <div class="font-medium break-words">This room's agent is gone. Your message did not reach an agent, and no model stands in for it.</div>
        </div>
      </div>
      <div class="flex justify-end gap-2 mt-2">
        <${Button} kind="ghost" onClick=${() => dismissFailure(room)}>Dismiss</${Button}>
        <${Button} onClick=${() => { room.pickAgents = true; emit(); }}>Choose an agent</${Button}>
      </div>
    </div>`;
  }
  // What a retry would send again: the prompt still waiting for an answer.
  const prompt = waitingPrompt(room);
  // A turn that failed after it started answering has no prompt to retry —
  // the answer above is real but incomplete, and Continue resumes the turn
  // instead. An agent room gets no Continue: rerunning an agent turn can
  // repeat its side effects.
  const afterText = f.afterText === true && !prompt;
  // What the provider said is the explanation; the status and machine code
  // are the facts underneath it, never a substitute for it. Held queue
  // entries are the server's — the tray's banner decides them.
  const heldCount = (room.inputItems || []).filter((x) => x.status === 'held').length || (room.queueState?.held ? 1 : 0);
  return html`<div role="alert" class="rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-sm">
    <div class="flex items-start gap-2.5">
      <${Icon} name="alert" class="text-bad mt-0.5" />
      <div class="flex-1 min-w-0">
        <div class="font-medium">${afterText ? 'Turn failed after it started answering' : f.code === 'offline' ? 'No internet connection' : 'Turn failed'}</div>
        <div class="text-muted mt-0.5 break-words">${f.message || 'The frame carried no message — only the status below.'}</div>
        ${afterText && html`<div class="text-muted mt-1">The answer above is incomplete.</div>`}
        ${(f.status || f.code) && html`<div class="text-faint text-2xs mt-1 font-mono">${[f.status, f.code].filter(Boolean).join(' · ')}</div>`}
        ${heldCount > 0 && html`<div class="text-faint mt-1">${heldCount} queued ${heldCount === 1 ? 'message is' : 'messages are'} on hold.</div>`}
      </div>
    </div>
    <div class="flex justify-end gap-2 mt-2">
      <${Button} kind="ghost" onClick=${() => dismissFailure(room)}>Dismiss</${Button}>
      ${prompt && html`<${Button} onClick=${() => retry(room)}><${Icon} name="refresh" size=${14} /> Retry</${Button}>`}
      ${afterText && room.info?.runtime !== 'agent' && html`<${Button} onClick=${() => retry(room)}><${Icon} name="refresh" size=${14} /> Continue</${Button}>`}
    </div>
  </div>`;
}

// interruptionFor is the card's source of truth: the interruption the room
// projection recorded, while its lifecycle still reads interrupted. The
// dismissal key is the interruption's own stamp — a later cut is a new
// occurrence and shows again.
function interruptionFor(room) {
  const i = room.info?.lifecycle === 'interrupted' ? room.info.interruption : null;
  if (!i) return null;
  return room.interruptionDismissed === i.at ? null : i;
}

function dismissInterruption(room) {
  const i = interruptionFor(room);
  if (i) room.interruptionDismissed = i.at;
  emit();
}

const INTERRUPTION_TITLES = {
  restart: 'Interrupted by a restart',
  died: 'Interrupted — the server died',
  transient: 'Interrupted by a network drop',
  'no-answer': 'Interrupted — the model gave no answer',
  user: 'You stopped this turn',
  'caller-gone': 'The turn was cut off',
};

// An agent may have gone on after the server died or lost it, and keeps its own
// history of that. The card has the server look once when it shows. It answers
// null for a cut with nothing to look for.
function useCatchUp(room, i) {
  const due = room.info?.runtime === 'agent' && (i.cause === 'died' || i.cause === 'transient');
  const c = room.catchUp?.at === i.at ? room.catchUp : null;
  useEffect(() => { if (due && !c && !i.caughtUp) catchUp(room); }, [room.id, i.at, due]);
  if (!due) return null;
  const who = state.agents.items.find((a) => a.id === room.info.agentId)?.name || 'The agent';
  const again = { label: 'Check again', act: () => catchUp(room, true) };
  if (c ? c.busy : !i.caughtUp) return { busy: true, note: `Checking what ${who} did after that…` };
  if (c?.error) return { label: 'Try again', act: again.act, note: `${who}'s own history could not be read, so work it did after that may be missing here. ${c.error}` };
  switch (c ? c.state : i.caughtUp) {
    case 'added': return { ...again, note: `${who} went on after that. What it did is in the thread now.` };
    case 'current': return { ...again, note: `${who} has nothing more in its own history. Everything it did is here.` };
    case 'unsupported': return { note: `${who} cannot show its own history, so work it did after that may be missing here.` };
    case 'unmatched': return {
      label: 'Open it as a thread',
      act: async () => {
        try {
          const found = c?.sessionId ? c : await api.catchUp(room.id);
          const copy = await api.importAgentSession(found.agentId, found.sessionId);
          navigate('#/c/' + encodeURIComponent(copy.id));
        } catch (e) {
          toast(errorText(e));
        }
      },
      note: `${who}'s own history does not line up with this thread, so nothing was added. You can open it as a thread of its own.`,
    };
  }
  return null;
}

// InterruptedCard is the honest outcome of a cut turn: what happened, and
// for a provider room the permission that lets the harness finish it. The
// Auto-continue checkbox is the room's pick — on, off, or inherit the
// server default — and PATCHes autoContinue like every other annotation.
// Agent and studio rooms get no such controls: the harness cannot continue
// their turns. An agent's card says instead what the agent did after the cut
// (useCatchUp). The line under the title says why a
// resume will or will not run on its own — the shared AUTO_CONTINUE_LIMIT
// sentence for a provider room whose one try is still unspent.
export function InterruptedCard({ room }) {
  const i = interruptionFor(room);
  if (!i) return null;
  const provider = room.info?.runtime === 'harness';
  const [globalOn, setGlobalOn] = useState(null);
  const pick = room.info?.autoContinue || 'inherit';
  const checked = pick === 'on' || (pick === 'inherit' && globalOn === true);
  useEffect(() => {
    if (!provider || pick !== 'inherit' || globalOn !== null) return;
    api.settings().then((d) => setGlobalOn(d?.conversation?.auto_continue === true), () => {});
  }, [provider, pick]);
  const setPick = async (on) => {
    try {
      applyRoomInfo(await api.annotate(room.id, { autoContinue: on ? 'on' : 'off' }));
    } catch (e) {
      toast(errorText(e));
    }
  };
  const cut = i.cause === 'restart' || i.cause === 'died' || i.cause === 'transient' || i.cause === 'no-answer';
  const caught = useCatchUp(room, i);
  let note = '';
  if (caught) note = caught.note;
  else if (room.info?.continuing) note = 'Continuing automatically…';
  else if (provider && cut && !i.attempted) note = `${AUTO_CONTINUE_LIMIT} Sending a message or Continue now cancels a pending attempt.`;
  else if (provider && cut) note = 'The automatic try was already used. Continue now resumes it.';
  else if (provider) note = 'Auto continue does not apply to this kind of stop. Continue now resumes it.';
  else note = "The harness cannot resume this runtime's turn; a rerun could repeat its side effects.";
  return html`<div class="rounded-xl border border-warn/30 bg-warn/10 px-4 py-3 text-sm">
    <div class="flex items-start gap-2.5">
      <${Icon} name="alert" class="text-warn mt-0.5" />
      <div class="flex-1 min-w-0">
        <div class="font-medium">${INTERRUPTION_TITLES[i.cause] || 'Turn interrupted'}</div>
        ${note && html`<div class="text-muted mt-0.5 break-words" role=${caught ? 'status' : undefined}>${note}</div>`}
      </div>
      ${caught?.busy && html`<${Spinner} />`}
    </div>
    <div class="flex items-center justify-end gap-3 mt-2">
      ${caught?.act && html`<${Button} kind="ghost" onClick=${caught.act}>${caught.label}</${Button}>`}
      ${provider && html`<${Checkbox} checked=${checked} onChange=${setPick} class="text-muted">Auto continue</${Checkbox}>`}
      <${Button} kind="ghost" onClick=${() => dismissInterruption(room)}>Dismiss</${Button}>
      ${provider && html`<${Button} onClick=${() => retry(room)}><${Icon} name="refresh" size=${14} /> Continue now</${Button}>`}
    </div>
  </div>`;
}

// RoomLine is the one status line above the composer: what the transcript
// cannot show, said once — blind work (a turn is active but names none to
// watch, and this tab is not streaming it) and the worker's queue depth as a
// second clause of the same sentence, never a second row. The work clause
// leads, so at narrow widths truncation eats the queue tail and the icon and
// the work clause survive; the icon follows the leading clause (orb idle,
// the same token the sidebar and home rows use, else the queue icon). It is
// not a live region: a count that moves while the owner reads must not
// interrupt a screen reader — and the why lives in the title, not the text.
// It subscribes to the count itself (lib/queued.js) so a new number re-renders
// this line and nothing else.
export function RoomLine({ room }) {
  const [waiting, setWaiting] = useState(() => queuedFor(room?.id));
  useEffect(() => {
    setWaiting(queuedFor(room?.id));
    return watchQueued((id, count) => { if (id === room?.id) setWaiting(count); });
  }, [room?.id]);
  const line = roomLine(room, waiting);
  if (!line) return null;
  return html`<div class="flex items-center gap-1.5 px-1 py-1 text-xs text-muted whitespace-nowrap" title=${line.tip || undefined}>
    ${line.blind
      ? html`<span class="orb idle"></span>`
      : html`<${Icon} name="queue" size=${13} class="text-muted shrink-0" />`}
    <span class="truncate">${line.text}</span>
  </div>`;
}

// Stick to the bottom while the reader is there; keep the reading anchor
// when earlier messages are prepended.
export function Transcript({ room, scroller, away, onAnchorLost }) {
  const r = room;
  let hist = liveHistory(historyItems(r.messages), r.live);
  // Tool cards name the directory the room's tools run in — the server's
  // resolved cwd, with the owner's pending workspace pick ahead of it.
  const cwd = r.sel.workspace || r.info?.cwd || '';
  // A steer the live journal replayed is drawn once, from the record — and
  // where its live segment sits, so the text that streamed before it stays
  // above it. The row is then not drawn again in its history place.
  const liveItems = liveSegments(r.live, hist);
  const moved = new Set(liveItems.filter((x) => x.kind === 'user' || x.kind === 'event' || x.kind === 'fallback').map((x) => x.id));
  // Neighbouring text is one block: a part boundary is where the store seals a
  // step, not where the answer breaks. Joining before group() also keeps the
  // copy button's text identical to what was written.
  // Empty failed rows from before members were recognized become one quiet
  // count per turn. Folding before group() keeps that line out of the cards.
  const liveEnd = (() => {
    const term = r.live?.terminal;
    if (!term) return {};
    return term.type === 'turn.completed'
      ? { ended: 'finished' }
      : { ended: 'stopped', ownerStop: !!r.live.canceling };
  })();
  // A run of all-clear heartbeats in history is one row; the live turn is
  // never folded, so a heartbeat in progress is seen as it works.
  let items = foldHeartbeats(group(joinText(foldGhosts(placeSubagents(applyLiveEnd(hist, r.live), { blind: workingBlind(r) }))), r.workHeads), { running: !!(r.live && !r.live.terminal) });
  let liveGroups = group(joinText(foldGhosts(placeSubagents(liveItems, liveEnd))));
  const liveRunning = !!(r.live && !r.live.terminal);
  // The turn's own prompt, drawn from the live copy, sits between the two: work
  // in front of it belongs to the turn before.
  const livePrompt = !!(r.live?.userText || r.live?.userFiles?.length || r.live?.userAnnotations?.length);
  if (liveRunning && !livePrompt) ({ items, liveGroups } = joinLiveWork(items, liveGroups));
  // A finished turn ends with a button that copies what it said, as the
  // Markdown it was written in; a running turn gets one once it ends.
  // The same row carries the reply's rating pair — bound to the stored
  // message the last text came from, so a live turn (no stored id yet)
  // shows none until history lands it — and the reply meta: who answered
  // and how fast, read from the same stored message.
  // During a live turn, history's last user row is the boundary before the
  // current answer. Keep copy buttons for earlier turns, but don't treat text
  // from the unfinished turn as an end just because its live tail is separate.
  const runningLastUserIndex = liveRunning ? items.findLastIndex((it) => it.kind === 'user') : -1;
  const histEnds = turnEndDetails(liveRunning ? items.slice(0, runningLastUserIndex + 1) : items);
  const liveEnds = r.live?.terminal ? turnEndDetails(liveGroups) : new Map();
  const withCopy = (ends) => (it, i, live) => {
    const node = renderItem(it, live);
    const end = ends.get(i);
    // The row owns the gap above it, one margin whatever the turn ended with:
    // an item never adds its own space for it.
    return end === undefined ? node : html`${node}<div key=${it.id + ':copy'} class="flex mt-1 -ml-1.5 min-w-0 items-center gap-0.5"><${CopyButton} text=${end.md} label="Copy response" />${end.source ? html`<${FeedbackButtons} room=${r} messageId=${end.source} feedback=${end.feedback} />` : null}<${ReplyMeta} author=${end.author} stats=${end.stats} /></div>`;
  };

  // Older pages load by themselves as the reader nears the top, and until the
  // screen is covered. The line being read stays put meanwhile: what grows or
  // shrinks above it — a page, a held row drawn at its real height, a late
  // diagram — moves the scroll by the same amount. The browser's own anchoring
  // is off on this scroller (ChatView): it loses the line when held rows remount.
  const sentinel = useRef();
  // The scroll listener attaches once for the scroller's life, so the room
  // it writes the anchor into is read through a ref — a room switch must
  // not leave it pointing at the previous thread.
  const roomRef = useRef(r);
  roomRef.current = r;
  // restoredFor is the room whose anchor this entry has already applied.
  // Until it names the current room, a scroll is the content swap moving
  // the scroller, not the reader, and must not overwrite the anchor the
  // restore is about to read.
  const restoredFor = useRef(null);
  const nearTop = useRef(false);
  const pagesLeft = useRef(FILL_PAGES);
  const pull = useRef();
  // A reader at the bottom is follow's to place (lib/follow.js).
  const awayRef = useRef(away);
  awayRef.current = away;
  const keep = useRef(() => {});
  const first = r.messages[0]?.id;
  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el) return;
    let anchorQueued = false;
    const writeAnchor = () => {
      anchorQueued = false;
      const room = roomRef.current;
      if (!room || restoredFor.current !== room.id) return;
      if (el.scrollHeight - el.scrollTop - el.clientHeight <= 80) {
        room.scrollAnchor = { bottom: true };
        return;
      }
      const anchor = topRow(el, '[data-row-key^="hist:"]');
      if (anchor) room.scrollAnchor = { key: anchor.key.dataset.rowKey, offset: anchor.offset };
    };
    let top = el.scrollTop;
    let reading = null;
    keep.current = () => {
      const held = awayRef.current && reading?.find((x) => x.node.isConnected);
      const moved = held ? placeIn(el, held.node) - held.at : 0;
      if (Math.abs(moved) >= 1) {
        // Less content above can leave the scroll past the new end, and the
        // browser has then already cut it back: count from where it was.
        const cut = moved < 0 && el.scrollTop < top && el.scrollTop >= el.scrollHeight - el.clientHeight - 1;
        el.scrollTop = (cut ? top : el.scrollTop) + moved;
      }
      top = el.scrollTop;
      reading = readingLine(el);
    };
    const reach = () => { pagesLeft.current = FILL_PAGES; pull.current(); };
    const onScroll = () => {
      // keep() names its own writes, so a smaller scrollTop is the reader.
      if (el.scrollTop < top) reach();
      // A row drawn since the last frame has moved the line before its resize
      // is reported: this event comes first. Put the line back here, or the
      // new reading takes the moved place as the one to hold.
      keep.current();
      if (!anchorQueued) { anchorQueued = true; requestAnimationFrame(writeAnchor); }
    };
    // A transcript too short to scroll still gets the gesture.
    const onWheel = (e) => { if (e.deltaY < 0) reach(); };
    onScroll();
    const ro = new ResizeObserver(() => keep.current());
    if (el.firstElementChild) ro.observe(el.firstElementChild);
    el.addEventListener('scroll', onScroll, { passive: true });
    el.addEventListener('wheel', onWheel, { passive: true });
    el.addEventListener('touchmove', reach, { passive: true });
    return () => {
      ro.disconnect();
      el.removeEventListener('scroll', onScroll);
      el.removeEventListener('wheel', onWheel);
      el.removeEventListener('touchmove', reach);
    };
  }, []);
  useLayoutEffect(() => keep.current(), [first]);
  // A room re-entry opens where the reader left it: the anchor names the
  // topmost history row and its offset from the scroller's top edge. It
  // runs once per room entry — a refresh flipping hist.status must not
  // re-apply it — and a row the room no longer holds (a trimmed deep
  // history) hands the view to onAnchorLost. Held messages are drawn while
  // a re-entry refreshes them, so the restore runs on the first frame that
  // draws them, not after the refresh.
  const histReady = r.messages.length > 0 && (r.hist.status === 'ready' || r.hist.status === 'refreshing');
  useLayoutEffect(() => {
    if (restoredFor.current === r.id || !histReady) return;
    restoredFor.current = r.id;
    const anchor = r.scrollAnchor;
    const el = scroller.current;
    if (!el || !anchor || anchor.bottom || !anchor.key) return;
    const row = el.querySelector(`[data-row-key="${CSS.escape(anchor.key)}"]`);
    if (!row) {
      // The anchor pointed into pages the room no longer holds (a trimmed
      // deep history): drop it and let the caller decide where the view
      // lands instead of leaving the scroller wherever it was.
      r.scrollAnchor = null;
      onAnchorLost?.();
      return;
    }
    const box = el.getBoundingClientRect();
    el.scrollTop += row.getBoundingClientRect().top - box.top - anchor.offset;
  }, [r.id, histReady]);
  const canLoad = r.hist.more && !r.hist.earlierError && r.hist.status === 'ready';
  pull.current = () => {
    if (!nearTop.current || !canLoad || r.hist.loadingEarlier || pagesLeft.current <= 0) return;
    pagesLeft.current--;
    loadEarlier(r);
  };
  useEffect(() => { pagesLeft.current = FILL_PAGES; }, [r.id]);
  useEffect(() => {
    const el = sentinel.current;
    nearTop.current = false;
    if (!el || !canLoad) return;
    // Observing again after each page reports a sentinel that is still near,
    // so short pages keep coming until the screen is covered.
    const io = new IntersectionObserver((entries) => {
      nearTop.current = entries[entries.length - 1].isIntersecting;
      pull.current();
    }, { root: scroller.current, rootMargin: '600px 0px 0px 0px' });
    io.observe(el);
    return () => io.disconnect();
  }, [r.id, canLoad, r.hist.start]);

  if (r.hist.status === 'loading') {
    return html`<div class="flex flex-col gap-5 pt-6" aria-busy="true" aria-label="Loading messages">
      <div class="skeleton h-9 w-1/2 self-end rounded-2xl"></div>
      <div class="flex flex-col gap-2"><div class="skeleton h-4 w-4/5"></div><div class="skeleton h-4 w-3/5"></div><div class="skeleton h-4 w-2/3"></div></div>
      <div class="skeleton h-9 w-1/3 self-end rounded-2xl"></div>
      <div class="flex flex-col gap-2"><div class="skeleton h-4 w-3/4"></div><div class="skeleton h-4 w-1/2"></div></div>
    </div>`;
  }
  if (r.hist.status === 'error') {
    return html`<${ErrorBlock} class="mt-6" title="Could not load this thread" message=${r.hist.error} onRetry=${() => loadHistory(r)} />`;
  }

  const renderItem = (it, live) => {
    switch (it.kind) {
      // The record of a steer carries the server's steer flag, so the row
      // that wins over the journal replay is drawn as what it is — steered,
      // dashed, no edit — with its annotations and uploads. The flag decides
      // that, never an id: every durable acceptance carries an inputId.
      case 'user': return html`<${UserMessage} key=${it.id} id=${it.id} room=${r} msg=${it.msg} text=${it.msg.content} steer=${!!it.steer} origin=${provenance(it)} />`;
      // A steered input is a prompt sent mid-turn, so it renders as the same
      // bubble a sent message does, marked steered. Its provenance comes only
      // from the frame — the same records the history row carries — never
      // from parsing the body; without any the bubble is the owner's own.
      case 'event': return html`<${EventCard} key=${it.id} room=${r} event=${it.event} text=${it.msg.content} at=${it.msg.createdAt} steer=${!!it.steer} />`;
      case 'steer': {
        // The injected resolution line lands here live — it is harness
        // provenance, not the owner's voice, so it gets the compact
        // resolution row instead of a message bubble.
        const res = it.userType === 'harness' ? ownerResolution(it.text) : null;
        if (res) return html`<${HarnessResolution} key=${it.id} res=${res} />`;
        return it.userType === 'event' && it.event
          ? html`<${EventCard} key=${it.id} room=${r} event=${it.event} text=${it.text} steer />`
          : html`<${UserMessage} key=${it.id} id=${it.id} room=${r} text=${it.text} files=${it.attachments} annotations=${it.annotations}
          steer origin=${provenance(it)} />`;
      }
      case 'hooknote': return html`<${HookNote} key=${it.id} msg=${it.msg} />`;
      case 'note': {
        // History keeps the same harness line as a note; it renders the
        // same resolution row, while any other harness text stays a note.
        const res = it.msg.userType === 'harness' ? ownerResolution(it.msg.content) : null;
        if (res) return html`<${HarnessResolution} key=${it.id} res=${res} />`;
        return html`<${Thoughts} key=${it.id} room=${r} run=${{ id: 'th:' + it.id, kind: 'thoughts', items: [it] }} live=${false} />`;
      }
      // A compaction checkpoint marks where earlier history was sealed: a
      // thin rule naming it, not a bubble — the summary it kept stays one
      // click behind the line. The flanking rules give the label all the
      // room that is left, so at any width the word stays whole.
      case 'compaction': return html`<details key=${it.id} class="text-sm text-muted mb-4">
        <summary class="list-none cursor-pointer py-1" title="History compacted — read the summary it kept">
          <span role="separator" aria-label="History compacted" class="flex items-center gap-3">
            <span class="flex-1 border-t border-line"></span>
            <span class="shrink-0">Compacted</span>
            <span class="flex-1 border-t border-line"></span>
          </span>
        </summary>
        <pre class="rawtext mt-1">${it.msg.content}</pre>
      </details>`;
      case 'noReply': return html`<${NoReplyLine} key=${it.id} />`;
      case 'text': {
        // The quiet all-clear is a bare acknowledgement only when no
        // heartbeat ref marks the line — a copied report keeps its mark
        // and its link even when its words read like the token.
        if (isQuietReply(it.text) && !it.heartbeat) return html`<${QuietLine} key=${it.id} />`;
        const body = html`<${Markdown} key=${it.id} text=${it.text} room=${r} quote />`;
        // A reply the guard withheld keeps its record in the room: the owner
        // reads what was stopped, marked from the server's withheld set —
        // the contact never received it (ADR-0015 §4).
        if (!it.heartbeat && !it.withheld) return body;
        return html`<div key=${it.id}>
          ${it.heartbeat && html`<a href=${'#/c/' + encodeURIComponent(it.heartbeat.room)} data-heartbeat-report title="This report came from a heartbeat — open its run"
            class="inline-flex items-center gap-1 mb-1 text-xs text-warn hover:underline">
            <${Icon} name="pulse" size=${11} /> from a heartbeat
          </a>`}
          ${it.withheld && html`<div data-not-delivered class="inline-flex items-center gap-1 mb-1 text-xs text-warn">
            <${Icon} name="shield" size=${11} /> Not delivered
          </div>`}
          ${body}
        </div>`;
      }
      case 'activity': return html`<${Activity} key=${it.id} room=${r} item=${it} live=${live} cwd=${cwd} />`;
      case 'heartbeats': return html`<${HeartbeatFold} key=${it.id} room=${r} item=${it} renderItem=${renderItem} />`;
      case 'heartbeatCut': return html`<${HeartbeatCut} key=${it.id} room=${r} item=${it} renderItem=${renderItem} />`;
      // A run of routine heartbeat acknowledgements is one muted status
      // line — no fold to open, no action, nothing the owner must read.
      case 'routineHeartbeats': return html`<p key=${it.id} data-heartbeat-routine class="py-1 text-sm text-muted">${it.count === 1 ? 'Heartbeat checked, nothing needed.' : `Heartbeat checked ${it.count}×, nothing needed.`}</p>`;
      case 'subagent': return html`<${SubagentCard} key=${it.id} item=${it} />`;
      case 'delegated': return html`<${DelegatedRow} key=${it.id} item=${it} />`;
      // A turn that ran on a fallback says so once, in its own row above the
      // answer. It is a record, not a message: no avatar, no bubble, no Retry,
      // no timestamp, no danger colour.
      case 'fallback': return html`<p key=${it.id} data-fallback-line class="py-1 text-sm text-muted">${it.fallback?.combo ? switchText(it.fallback, state) : fallbackNoticeText(it.fallback, state)}</p>`;
      // A guard denial is the same kind of record — drawn from the server's
      // `guard` field, never from the line's body (that text is the feedback
      // a model reads) and never shown to a contact.
      case 'guard': return html`<${GuardLine} key=${it.id} item=${it} />`;
      case 'interrupted': return html`<div key=${it.id} class="text-xs text-faint mb-4">— interrupted</div>`;
      case 'ghosts': return html`<p key=${it.id} class="text-xs text-faint">${it.text}</p>`;
      case 'resync': return html`<div key=${it.id} class="text-xs text-faint">${it.text}</div>`;
      case 'approval': return html`<${ApprovalCard} key=${it.id} room=${r} seg=${it} />`;
      case 'elicitation': return askInline(r, it) ? html`<${ElicitationCard} key=${it.id} room=${r} seg=${it} />` : null;
      case 'plan': return html`<${PlanCard} key=${it.id} entries=${it.entries} />`;
      case 'media': return html`<${Attachments} key=${it.id} room=${r} list=${it.attachments} start actions=${mediaAction(r)} player />`;
      case 'delivery': return html`<${Delivery} key=${it.id} room=${r} item=${it} />`;
      default: return null;
    }
  };

  // waitingPrompt gates the ordinary failure card, because a Retry needs a
  // prompt the room has not answered — but a turn that failed after it
  // started answering (afterText) has something to say even with the prompt
  // answered: the partial answer is incomplete. The missing-agent card
  // (B-144) is not a retry and has nothing to resend: the send was refused
  // before a line was written, so a room with history and no waiting prompt
  // is exactly the state it must explain. agent_unavailable and afterText
  // bypass the prompt gate on their own codes/flags; every other failure
  // keeps it.
  const empty = !hist.length && !r.live && !r.pendingOpen;
  // A studio room's edit path is its regeneration: the same prompt runs the
  // generation again with the room's current params/options. The action is
  // offered only once the latest answer has settled.
  const lastUser = [...r.messages].reverse().find((m) => m.role === 'user');
  const lastAnswer = lastUser && [...r.messages].reverse().find((m) => m.role === 'assistant' && new Date(m.at || 0) >= new Date(lastUser.at || 0));
  const canRegenerate = r.info?.runtime === 'studio' && !!lastUser?.editable && !!lastAnswer && !isBusy(r) && !r.live && !r.pendingOpen;
  const regenerate = () => editMessage(r, lastUser, storedEditBody(lastUser), fileAttachments(lastUser));
  return html`<div class="flex flex-col gap-4 py-6">
    ${r.hist.more && html`<div ref=${sentinel} aria-busy=${r.hist.loadingEarlier ? 'true' : 'false'} aria-label="Earlier messages">
      ${r.hist.earlierError
        ? html`<div role="alert" class="flex items-center justify-center gap-3 py-3 text-sm text-muted">
            <span>Could not load earlier messages.</span>
            <${Button} kind="ghost" onClick=${() => loadEarlier(r)}>Retry</${Button}>
          </div>`
        : r.hist.loadingEarlier ? html`<div class="flex flex-col gap-4">
            <div class="flex flex-col gap-2"><div class="skeleton h-4 w-3/4"></div><div class="skeleton h-4 w-1/2"></div></div>
            <div class="skeleton h-9 w-2/5 self-end rounded-2xl"></div>
            <div class="flex flex-col gap-2"><div class="skeleton h-4 w-4/5"></div><div class="skeleton h-4 w-3/5"></div></div>
          </div>`
        : html`<div class="flex justify-center py-3"><${Button} kind="ghost" onClick=${() => loadEarlier(r)}>Load earlier messages</${Button}></div>`}
    </div>`}
    ${empty && r.infoStatus === 'ready' && (isBossRoom({ id: r.id, ...r.info })
      ? html`<${BossIntro} />`
      : html`<p class="text-center text-faint text-sm py-10">This thread has no messages yet.</p>`)}
    ${items.map((it, i) => {
      if (moved.has(it.id)) return null;
      return html`<${RecycledRow} key=${'hist:' + it.id} rowKey=${'hist:' + it.id} scroller=${scroller} estimate=${estimateRowHeight(it)} initiallyMounted=${i >= items.length - START_ROWS}>
        ${withCopy(histEnds)(it, i, false)}
      </${RecycledRow}>`;
    })}
    ${!!(r.pendingOpen?.text || r.pendingOpen?.files?.length) && r.pendingOpen.kind === 'send' && html`<${UserMessage} key=${'pending-prompt:' + r.pendingOpen.requestId} id=${'pending:' + r.pendingOpen.requestId} room=${r} text=${r.pendingOpen.text} refs=${r.pendingOpen.references} files=${r.pendingOpen.files} pending enter />`}
    ${livePrompt && html`<${UserMessage} key=${'live-prompt:' + r.live.turnId} id=${'live:' + r.live.turnId} room=${r} text=${r.live.userText} refs=${r.live.userRefs} files=${r.live.userFiles} annotations=${r.live.userAnnotations} pending=${!r.live.terminal} />`}
    ${liveGroups.map((it, i) => html`<${RecycledRow} key=${'live:' + it.id} rowKey=${'live:' + it.id} scroller=${scroller} estimate=${estimateRowHeight(it)} initiallyMounted=${i >= liveGroups.length - START_ROWS}>
      ${withCopy(liveEnds)(it, i, !r.live.terminal && i === liveGroups.length - 1)}
    </${RecycledRow}>`)}
    ${(r.live && !r.live.terminal) || r.pendingOpen || r.settling || r.info?.compacting ? html`<${Status} room=${r} />` : null}
    ${canRegenerate && html`<div class="flex justify-center pt-1">
      <${Button} kind="ghost" onClick=${regenerate} title="Run the last prompt again with the current generation settings">
        <${Icon} name="refresh" size=${14} /> Regenerate
      </${Button}>
    </div>`}
    ${typeof r.agentTime === 'number' && !r.live && r.info?.runtime === 'agent' && html`<p class="text-xs text-faint">Agent time ${r.agentTime}s</p>`}
    ${honestyCard(r) ? html`<${HonestyCard} room=${r} />` : failureFor(r) && !failureFor(r).agentClass && !isBusy(r) && (failureFor(r).code === 'agent_unavailable' || waitingPrompt(r) || failureFor(r).afterText || !r.messages.length) && html`<${FailedCard} room=${r} />`}
    ${!honestyCard(r) && !isBusy(r) && interruptionFor(r) && html`<${InterruptedCard} room=${r} />`}
  </div>`;
}
