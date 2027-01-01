// NusaBoss surfaces inside its room: the status strip under the header
// (heartbeat, open incidents, report deliveries that need attention) and the
// room's first-visit introduction. The sidebar entry lives in sidebar.js.
import { html, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, toast } from '../lib/store.js';
import { bossHeartbeat, isBusy, loadBoss } from '../lib/chat.js';
import { api, errorText } from '../lib/api.js';
import { Icon } from './icons.js';
import { cx, Spinner, ErrorBlock, relTime } from './ui.js';
import { sideLabel } from './pickers.js';

const clock = (iso) => (iso ? new Date(iso).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : '');

// interval turns Go's duration text ("30m0s", "1h0m0s") into a short label.
export function intervalLabel(d) {
  if (!d) return '';
  const h = /(\d+)h/.exec(d)?.[1];
  const m = /(\d+)m/.exec(d)?.[1];
  const parts = [];
  if (h && h !== '0') parts.push(h + 'h');
  if (m && m !== '0') parts.push(m + 'm');
  return parts.join(' ') || d;
}

// heartbeatModel names what the next heartbeat runs on, in the server's answer:
// '' while the status does not say.
export function heartbeatModel(s) {
  const b = s.boss?.heartbeat?.binding;
  if (!b) return '';
  return (b.fusionId && s.fusions.items.find((f) => f.id === b.fusionId)?.name) || sideLabel(s, b);
}

const OUTCOME = {
  ran: 'checked',
  skipped_busy: 'skipped — was busy',
  skipped_quiet: 'quiet hours',
  failed: 'failed',
};

const DELIVERY = {
  pending: { tone: 'muted', text: 'retrying' },
  sending: { tone: 'muted', text: 'sending' },
  failed: { tone: 'bad', text: 'not delivered' },
  unknown: { tone: 'warn', text: 'delivery unconfirmed' },
};

// BossStrip is the one line of operational state above NusaBoss's transcript.
// It answers "is it watching, when does it look next, what is open" without
// opening Settings, and offers a check on demand.
export function BossStrip({ room: r }) {
  const s = useStore();
  const [checking, setChecking] = useState(false);
  const b = s.boss;
  if (!b && s.bossLoad?.status === 'error') {
    return html`<div class="border-b border-line px-4 py-2">
      <${ErrorBlock} title="Could not load NusaBoss" message=${s.bossLoad.error} onRetry=${loadBoss} />
    </div>`;
  }
  if (!b) {
    return html`<div class="border-b border-line px-4 py-2"><div class="skeleton h-4 w-2/5" data-boss-loading></div></div>`;
  }
  if (b.enabled === false) {
    return html`<div data-boss-strip class="border-b border-line px-4 py-2 text-xs text-muted">
      NusaBoss is off · <a class="text-accent hover:underline" href="#/settings/boss">Turn on in Settings</a>
    </div>`;
  }
  const hb = b.heartbeat || {};
  const model = heartbeatModel(s);
  const urgent = (b.incidents || []).filter((i) => i.severity === 'urgent');
  const routine = (b.incidents || []).filter((i) => i.severity !== 'urgent');
  // Only a report that did not arrive needs the owner; sent ones are noise.
  const troubled = (b.deliveries || []).filter((d) => d.state !== 'sent').slice(0, 2);
  const dismissIncident = async (key) => {
    try { await api.bossEvent({ key, resolved: true }); await loadBoss(); }
    catch (err) { toast(errorText(err), 'error'); }
  };
  const dismissDelivery = async (delivery) => {
    try { await api.dismissBossDelivery(delivery); await loadBoss(); }
    catch (err) { toast(errorText(err), 'error'); }
  };
  const check = async () => {
    setChecking(true);
    try {
      const how = await bossHeartbeat();
      toast(how === 'dropped' ? 'A check is still running — this one was skipped.' : 'NusaBoss is checking now.', 'info');
    } catch (err) {
      toast('Could not start a check: ' + errorText(err), 'error');
    } finally {
      setChecking(false);
    }
  };
  return html`<div data-boss-strip class="border-b border-line bg-panel/60">
    <div class="mx-auto w-full max-w-3xl px-4 sm:px-6 py-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
      <span class="inline-flex items-center gap-1.5">
        <${Icon} name="pulse" size=${13} class=${hb.on ? 'text-accent' : 'text-faint'} />
        ${hb.on
          ? html`<span>Heartbeat every ${intervalLabel(hb.interval)}</span>`
          : html`<span class="text-faint">Heartbeat off</span>`}
      </span>
      ${hb.on && hb.needsModel && html`<span data-heartbeat-needs-model class="inline-flex items-center gap-1.5 text-warn">
        <${Icon} name="alert" size=${12} /> Waiting for a model: pick one for NusaBoss below</span>`}
      ${hb.on && model && html`<span data-heartbeat-model class="min-w-0 max-w-36 truncate text-faint" title=${`${model} · ${hb.binding.default ? 'your default for new threads' : 'runs the heartbeat'}`}>${model}</span>`}
      ${hb.lastAt && html`<span class="text-faint" title=${hb.lastError || new Date(hb.lastAt).toLocaleString()}>
        Last ${relTime(hb.lastAt)} ago · ${OUTCOME[hb.lastOutcome] || hb.lastOutcome}</span>`}
      ${hb.on && hb.nextAt && !hb.needsModel && html`<span class="text-faint">Next ${clock(hb.nextAt)}</span>`}
      <span class="ml-auto flex items-center gap-1">
        <button type="button" onClick=${check} disabled=${checking || isBusy(r)}
          title=${isBusy(r) ? 'NusaBoss is working — a check now would be skipped' : 'Run one heartbeat check now'}
          class="inline-flex items-center gap-1.5 h-7 px-2.5 rounded-md border border-line bg-raised text-fg hover:bg-hover disabled:opacity-50 disabled:hover:bg-raised">
          ${checking ? html`<${Spinner} size=${12} />` : html`<${Icon} name="refresh" size=${12} />`} Check now
        </button>
        ${b.watchRoomId && html`<a href=${'#/c/' + encodeURIComponent(b.watchRoomId)} data-watch-room-link
          title="Heartbeat runs — every check NusaBoss ran, in its own room" aria-label="Heartbeat runs"
          class="inline-flex items-center gap-1 h-7 px-2 rounded-md text-faint hover:text-fg hover:bg-hover">
          <${Icon} name="pulse" size=${13} /> <span class="hidden sm:inline">Runs</span>
        </a>`}
        <a href="#/settings/boss" title="NusaBoss settings" aria-label="NusaBoss settings"
          class="inline-flex items-center justify-center size-7 rounded-md text-faint hover:text-fg hover:bg-hover">
          <${Icon} name="settings" size=${14} />
        </a>
      </span>
    </div>
    ${(urgent.length > 0 || routine.length > 0 || troubled.length > 0 || b.workspaceError) && html`<div
      class="mx-auto w-full max-w-3xl px-4 sm:px-6 pb-2 flex flex-wrap gap-1.5">
      ${b.workspaceError && html`<span class="inline-flex items-center gap-1.5 h-6 px-2 rounded-md bg-warn/10 text-warn text-xs" title=${b.workspaceError}>
        <${Icon} name="folder" size=${12} /> Workspace unavailable</span>`}
      ${[...urgent, ...routine].map((i) => html`<span key=${i.key} title=${`${i.title}\nIncident ${i.key} · since ${new Date(i.since).toLocaleString()}`}
        class=${cx('inline-flex items-center gap-1.5 h-6 max-w-full px-2 rounded-md text-xs', i.severity === 'urgent' ? 'bg-bad/10 text-bad' : 'bg-hover text-muted')}>
        <${Icon} name=${i.severity === 'urgent' ? 'alert' : 'bell'} size=${12} />
        <span class="truncate">${i.title}</span>
        <span class="opacity-70 shrink-0">· ${i.count > 1 ? `${i.count}× · ` : ''}${relTime(i.since)}</span>
        <button type="button" aria-label="Dismiss" title="Dismiss" onClick=${() => dismissIncident(i.key)}
          class="inline-flex items-center justify-center size-4 rounded hover:bg-black/10"><${Icon} name="x" size=${11} /></button>
      </span>`)}
      ${troubled.map((d) => {
        const how = DELIVERY[d.state] || DELIVERY.unknown;
        return html`<span key=${d.messageId + d.chat} title=${d.reason || ''}
          class=${cx('inline-flex items-center gap-1.5 h-6 px-2 rounded-md text-xs', how.tone === 'bad' ? 'bg-bad/10 text-bad' : how.tone === 'warn' ? 'bg-warn/10 text-warn' : 'bg-hover text-muted')}>
          <${Icon} name="message" size=${12} /> Report to ${d.chat || d.channel}: ${how.text}${d.state === 'pending' && d.attempts ? ` (${d.attempts})` : ''}
          <button type="button" aria-label="Dismiss" title="Dismiss" onClick=${() => dismissDelivery(d.id)}
            class="inline-flex items-center justify-center size-4 rounded hover:bg-black/10"><${Icon} name="x" size=${11} /></button>
        </span>`;
      })}
    </div>`}
  </div>`;
}

// BossIntro is what an empty NusaBoss room shows: who it is and how it works,
// so a first visit is not a blank page.
export function BossIntro() {
  const s = useStore();
  const hb = s.boss?.heartbeat;
  const row = (icon, title, text) => html`<li class="flex gap-3">
    <span class="mt-0.5 flex items-center justify-center size-7 shrink-0 rounded-lg bg-hover text-muted"><${Icon} name=${icon} size=${14} /></span>
    <span class="min-w-0"><span class="block text-sm text-fg font-medium">${title}</span>
      <span class="block text-sm text-muted">${text}</span></span>
  </li>`;
  return html`<div data-boss-intro class="py-10 flex flex-col items-center text-center">
    <span class="flex items-center justify-center size-12 rounded-2xl bg-accent/15 text-accent"><${Icon} name="shield" size=${24} /></span>
    <h2 class="mt-3 text-lg font-semibold tracking-tight">NusaBoss</h2>
    <p class="mt-1 max-w-md text-sm text-muted">Your resident assistant. It watches over this NusaShell, works in its own folder, and reports only what needs you.</p>
    <ul class="mt-6 max-w-md w-full flex flex-col gap-4 text-left">
      ${row('message', 'Ask it anything', 'Talk to it like any thread. It can do the work itself or hand it to another thread and follow it.')}
      ${row('pulse', 'It checks in on its own', hb?.on
        ? `Every ${intervalLabel(hb.interval)} it looks for stuck threads, failing automations and tight resources. A quiet check shows as one line.`
        : 'The heartbeat is off. Turn it on in Settings to have it check in on its own.')}
      ${row('alert', 'Urgent events reach it at once', 'A condition that cannot wait — the data disk filling up, a process killed for memory, NusaShell itself crashing — interrupts its current step instead of waiting for the next check.')}
      ${row('link', 'Reports can follow you', 'Send /room @nusaboss from a linked WhatsApp or Telegram chat, and its reports are sent there too.')}
    </ul>
  </div>`;
}
