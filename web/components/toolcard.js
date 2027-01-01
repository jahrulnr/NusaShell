// Tool call row + terminal-style card. The row is a one-line summary
// ("Ran <command>"); expanding it shows the input (head first) and the
// output (tail first), each clipped with a fade and expandable in place.
// Long means many lines or many characters — a single 20 KB JSON line from
// an MCP tool still gets a height cap and the same expand control.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { closeStatus, toolEnding, formatDuration, toolClock } from '../lib/turn.js';
import { toolSummary } from '../lib/tool-view/summary.js';
import { toolRoom } from '../lib/tool-view/room.js';
import { criticView } from '../lib/tool-view/fusion.js';
import { knownRoom, stopCommand } from '../lib/chat.js';
import { Icon } from './icons.js';
import { cx, Spinner } from './ui.js';
import { ToolMedia } from './media.js';
import { useOpen } from './toolcard/clip.js';
import { ToolOutput } from './toolcard/output.js';
import { ToolInput } from './toolcard/input.js';
import { isShellTool } from './toolcard/shell.js';
import { RoomNames, RoomLinks } from './toolcard/room.js';
import { CriticCard } from './toolcard/fusion.js';

// Elapsed is the only thing on a tool row that ticks. It owns the one-second
// interval and its own state, so the clock re-renders this label alone — not
// the row's card, not the transcript — and it is unmounted (and its interval
// cleared) the moment the call stops running or the row goes away.
function Elapsed({ since }) {
  const [, tick] = useState(0);
  useEffect(() => {
    const t = setInterval(() => tick((n) => n + 1), 1000);
    return () => clearInterval(t);
  }, [since]);
  return html`${formatDuration(Date.now() - since)}`;
}

function parseArgs(input) {
  try { return JSON.parse(input || '{}'); } catch { return null; }
}

export function ToolRow({ room, item, cwd }) {
  const [open, setOpen] = useOpen(item.id);
  const running = item.status === 'requested' || item.status === 'streaming';
  // A room tool names the room from its own result; everything else is the
  // summary of its arguments (lib/turn.js). The result is read without the
  // runner's status line when the output carries one — a row's own room prop is
  // `room`, and this is what the call named.
  const answered = closeStatus(item.output);
  const subject = toolRoom(item.name, item.input, answered ? answered.body : item.output || '', knownRoom, room?.info?.sidekickId || '');
  const critic = criticView(item);
  const { verb, detail } = subject || (critic ? { verb: critic.verb, detail: '' } : toolSummary(item.name, item.input));
  const shell = isShellTool(item.name);
  const args = parseArgs(item.input);
  // The server owns the row's label: `description` is what the call does, one
  // bounded line. The local summary is only the fallback for a segment without
  // one (an old record or an incomplete frame). A room tool keeps its own
  // rendering — its subject is a thread, not a tool call — and so does a review,
  // whose words change when it ends.
  const described = !subject && !critic && typeof item.description === 'string' && item.description.trim() !== '';
  // How this call ended, in one value (lib/turn.js): the row's word and mark,
  // its footer, and the group's count all read this, so they cannot disagree.
  const ending = toolEnding(item);
  // A running call counts up (Elapsed re-reads it every second); a finished
  // one shows the duration the runner measured, once.
  const clock = toolClock(item);
  const row = useRef();
  const cardId = `${item.id}:card`;
  const tone = ending.tone === 'bad' ? 'text-bad' : ending.tone === 'warn' ? 'text-warn' : ending.tone === 'muted' ? 'text-muted' : '';

  // The footer says the same ending in a sentence; the exit code itself lives
  // on the row (decided), so it is not repeated here.
  const footer = (() => {
    switch (ending.kind) {
      case 'running':
        return html`<${Spinner} size=${12} class="text-muted" /><span class="text-muted">Running</span>`;
      case 'exit':
      case 'failed':
        return html`<${Icon} name="xCircle" size=${14} class="text-bad" /><span class="text-bad">Failed</span>`;
      case 'signal':
        return html`<${Icon} name="xCircle" size=${14} class="text-bad" /><span class="text-bad">Stopped by signal: <span class="font-mono">${ending.signal}</span></span>`;
      case 'timeout':
        return html`<${Icon} name="alert" size=${14} class="text-warn" /><span class="text-warn">Timed out at the <span class="font-mono">${ending.cap}</span> cap</span>`;
      case 'stopped':
        if (ending.by === 'agent') return html`<${Icon} name="stop" size=${13} class="text-muted" /><span class="text-muted">Stopped by the agent</span>`;
        if (ending.by === 'server') return html`<${Icon} name="refresh" size=${13} class="text-muted" /><span class="text-muted">NusaShell restarted</span>`;
        return html`<${Icon} name="stop" size=${13} class="text-muted" /><span class="text-muted">Stopped by you</span>`;
      case 'canceled':
        return html`<${Icon} name="stop" size=${13} class="text-muted" /><span class="text-muted">Canceled — the client went away</span>`;
      default:
        return null;
    }
  })();

  return html`<div class="tool-row">
    <div class="flex items-center">
    <button type="button" ref=${row} onClick=${() => setOpen(!open)} aria-expanded=${open} aria-controls=${cardId}
      class="group flex-1 flex items-center gap-2 py-1 text-left text-sm text-muted hover:text-fg min-w-0">
      ${ending.mark !== 'none' && html`<span class=${cx('orb', ending.mark)} aria-hidden="true"></span>`}
      <span class="min-w-0 flex items-baseline gap-1 overflow-hidden">
        ${described
          ? html`<span class=${cx('min-w-0 truncate', running && 'shimmer')} title=${item.description}>${item.description}</span>`
          : html`<span class=${cx('shrink-0', running && 'shimmer')}>${verb}</span>
            ${!subject && html`<span class="min-w-0 truncate text-muted">${detail}</span>`}
            ${subject?.detail && html`<span class="min-w-0 truncate text-muted">${subject.detail}</span>`}
            ${subject && html`<${RoomNames} subject=${subject} />`}`}
      </span>
      <span class="tool-tail ml-auto shrink-0 flex items-center gap-1.5">
        ${ending.word && html`<span class=${cx('text-xs font-medium', tone)}> ${ending.word}</span>`}
        ${clock && html`<span class="text-muted tabular-nums">${running && item.at
          ? html` · <${Elapsed} since=${item.at} />`
          : ` · ${clock}`}</span>`}
      </span>
      <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${14} class="shrink-0 text-faint" />
    </button>
    ${running && item.stoppable && html`<button type="button" disabled=${!!item.stopping} title="Stop this command. The turn goes on."
      aria-label=${'Stop ' + (described ? item.description : detail || 'this command')} onClick=${() => stopCommand(room, item)}
      class="ml-1 text-xs text-muted hover:text-fg px-1.5 h-6 rounded hover:bg-hover disabled:opacity-50 shrink-0">${item.stopping ? 'Stopping…' : 'Stop'}</button>`}
    ${subject && subject.names.length === 1 && subject.names[0].id && html`<a href=${'#/c/' + encodeURIComponent(subject.names[0].id)}
      title="Open this thread" aria-label="Open this thread" onClick=${(e) => e.stopPropagation()}
      class="ml-1 size-6 inline-flex items-center justify-center rounded text-faint hover:text-fg hover:bg-hover shrink-0">
      <${Icon} name="link" size=${13} />
    </a>`}
    </div>
    ${open && html`<div id=${cardId} class="mt-1 mb-2 rounded-xl border border-line bg-raised overflow-hidden"
      onKeyDown=${(e) => { if (e.key === 'Escape') { e.stopPropagation(); setOpen(false); row.current?.focus(); } }}>
      ${subject?.names?.some((n) => n.id) && html`<${RoomLinks} subject=${subject} />`}
      ${critic ? html`<${CriticCard} item=${item} view=${critic} running=${running} />` : html`<${ToolInput} item=${item} args=${args} shell=${shell} cwd=${cwd} />
      <${ToolOutput} item=${item} running=${running} clipId=${item.id + ':out'} />`}
      ${item.attachments?.length > 0 && html`<section class="px-3 pt-2 pb-3 border-t border-line">
        <div class="text-xs text-faint mb-1.5">${item.attachments.length === 1 ? 'Shown to the model' : `Shown to the model · ${item.attachments.length}`}</div>
        <${ToolMedia} room=${room} list=${item.attachments} />
      </section>`}
      ${footer && html`<footer class="card-foot flex items-center gap-2 px-3 py-2 border-t border-line text-xs">${footer}</footer>`}
    </div>`}
  </div>`;
}
