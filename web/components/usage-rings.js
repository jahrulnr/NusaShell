// The sidebar's Usage entry: a panel with every agent's and API provider's
// limits and balance. Above it, the subjects used most in the last 7 days show
// as rings — an icon inside its primary and secondary windows — four in the wide
// sidebar and three in the compact one. A subject close to its limit always
// gets one of those places.
import { html, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore } from '../lib/store.js';
import { usageRefreshing, refreshUsage } from '../lib/chat.js';
import { Icon, hasLogo } from './icons.js';
import { cx, IconButton, Popover } from './ui.js';

const TAU = Math.PI * 2;
const toneColor = { accent: 'var(--accent)', warn: 'var(--warn)', bad: 'var(--bad)' };
// The balance chip's text colour is the server's tone verdict, rendered
// verbatim — the client never compares amounts against thresholds.
const chipToneColor = { neutral: 'var(--muted)', warn: 'var(--warn)', bad: 'var(--bad)' };
const MONEY_SYMBOLS = { USD: '$', CNY: '¥' };

const moneyPrefix = (currency) => MONEY_SYMBOLS[currency] || (currency ? `${currency} ` : '');

// balanceChipText is display-only: |n| >= 1000 collapses to one decimal
// plus "k", otherwise one decimal with a trailing ".0" dropped; a negative
// sign precedes the currency symbol. The amount is never parsed back.
function balanceChipText(balance) {
  const n = Number(balance.amount);
  if (!Number.isFinite(n)) return String(balance.amount ?? '');
  const abs = Math.abs(n);
  let body;
  if (abs >= 1000) body = `${(abs / 1000).toFixed(1)}k`;
  else {
    const one = abs.toFixed(1);
    body = one.endsWith('.0') ? one.slice(0, -2) : one;
  }
  return (n < 0 ? '-' : '') + moneyPrefix(balance.currency) + body;
}

// moneyValue is the tooltip's two-decimal form, sign before the symbol.
function moneyValue(currency, raw) {
  const n = Number(raw);
  const prefix = moneyPrefix(currency);
  if (!Number.isFinite(n)) return prefix + String(raw ?? '');
  return (n < 0 ? '-' : '') + prefix + Math.abs(n).toFixed(2);
}

// moneyLine is the one tooltip line after the name: the balance part when
// a balance exists, then the spend part when spend does — each only from
// the fields the reading carries.
function moneyLine(reading) {
  const parts = [];
  if (reading.balance) parts.push(`Balance ${moneyValue(reading.balance.currency, reading.balance.amount)}`);
  if (reading.spend) parts.push(`today ${moneyValue(reading.spend.currency, reading.spend.today)} · this month ${moneyValue(reading.spend.currency, reading.spend.month)}`);
  return parts.join(' · ');
}

export function usageRingTone(percent) {
  if (percent >= 90) return 'bad';
  if (percent >= 70) return 'warn';
  return 'accent';
}

export function usageWindowName(window) {
  if (!window) return 'Usage';
  if (window.label) return window.label;
  const minutes = window.windowMinutes;
  if (minutes == null) return 'Usage';
  if (minutes === 300) return '5-hour';
  if (minutes === 1440) return 'Daily';
  if (minutes === 10080) return 'Weekly';
  if (minutes >= 40320 && minutes <= 44640) return 'Monthly';
  return `${Math.max(1, Math.round(minutes / 60))}h`;
}

function resetText(iso) {
  if (!iso) return '';
  const at = new Date(iso);
  const diff = at.getTime() - Date.now();
  if (diff <= 24 * 3600_000) return at.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
  if (diff <= 7 * 24 * 3600_000) return at.toLocaleString(undefined, { weekday: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
  return at.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
}

// errorLine says why the numbers are old, and how old.
const errorLine = (reading) => (reading.readAt ? `Last read ${lastReadText(reading.readAt)}` : 'Never read') + ` — ${reading.error}`;

function lastReadText(iso) {
  const seconds = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (seconds < 60) return 'just now';
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min ago`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} h ago`;
  return `${Math.floor(seconds / 86400)} d ago`;
}

function windowLine(window) {
  const pct = Math.round((window.usedPercent || 0) * 10) / 10;
  const reset = resetText(window.resetsAt);
  return `${usageWindowName(window)}: ${pct}% used${reset ? ' · resets ' + reset : ''}`;
}

const kindLine = (reading) => (reading.kind === 'agent' ? 'ACP agent' : 'API provider') + (reading.plan ? ' · ' + reading.plan : '');
const windowsOf = (reading) => [reading.primary, reading.secondary, ...(reading.others || [])].filter(Boolean);

export function usageDescription(reading) {
  const lines = [`${reading.name || reading.id} · ${kindLine(reading)}`];
  const money = moneyLine(reading);
  if (money) lines.push(money);
  for (const window of windowsOf(reading)) lines.push(windowLine(window));
  if (reading.error) lines.push(errorLine(reading));
  return lines.join('\n');
}

// needsAttention says which subjects are close to a limit: a window at the
// warning threshold, or a balance the server's tone marks.
export function needsAttention(reading) {
  return windowsOf(reading).some((w) => usageRingTone(w.usedPercent || 0) !== 'accent')
    || reading.balance?.tone === 'warn' || reading.balance?.tone === 'bad';
}

// usageByUse orders readings by how often each subject was used in the last 7
// days, most first; a tie goes by name, then by id. Without counts the
// readings keep the order the server gave.
export function usageByUse(readings, counts) {
  if (!counts || !Object.keys(counts).length) return readings;
  const keyOf = (r) => `${r.kind}:${r.id}`;
  const nameOf = (r) => String(r.name || r.id);
  return [...readings].sort((a, b) => (counts[keyOf(b)] || 0) - (counts[keyOf(a)] || 0)
    || nameOf(a).localeCompare(nameOf(b)) || keyOf(a).localeCompare(keyOf(b)));
}

// usageRingsFor picks which of the ordered readings get a ring: the first `cap`
// that have a window or a balance. One that needs attention further down takes
// the place of the least used calm one, so a plan about to run out is never
// hidden behind quieter favourites. The order stays the order given.
export function usageRingsFor(ordered, cap) {
  const metered = ordered.filter((r) => windowsOf(r).length > 0 || r.balance);
  const picked = metered.slice(0, cap);
  for (const reading of metered.slice(cap).filter(needsAttention)) {
    const calm = picked.findLastIndex((r) => !needsAttention(r));
    if (calm < 0) break;
    picked.splice(calm, 1);
    picked.push(reading);
  }
  return metered.filter((r) => picked.includes(r));
}

function Ring({ radius, window, noData }) {
  const circumference = TAU * radius;
  const pct = !noData && window ? Math.max(0, Math.min(100, window.usedPercent || 0)) : null;
  const tone = usageRingTone(pct || 0);
  return html`<g>
    <circle cx="18" cy="18" r=${radius} fill="none" stroke="var(--line)" stroke-width="2.5" />
    ${pct != null && html`<circle cx="18" cy="18" r=${radius} fill="none" stroke=${toneColor[tone]} stroke-width="2.5"
      stroke-linecap="round" stroke-dasharray=${circumference} stroke-dashoffset=${circumference * (1 - pct / 100)}
      transform="rotate(-90 18 18)" data-ring-tone=${tone} data-ring-radius=${radius} />`}
  </g>`;
}

// SubjectIcon is the brand logo, else the provider's site icon, else the
// first letter of its name.
function SubjectIcon({ reading }) {
  const [failed, setFailed] = useState(false);
  if (hasLogo(reading.provider)) return html`<${Icon} name=${reading.provider} size=${14} />`;
  if (reading.kind === 'provider' && !failed) {
    return html`<img src=${`/api/usage/provider/${encodeURIComponent(reading.id)}/icon`} alt="" class="size-3.5 rounded-sm grayscale" onError=${() => setFailed(true)} />`;
  }
  const [initial] = String(reading.name || reading.id || '?').trim();
  return html`<span class="text-xs font-semibold" data-usage-initial>${(initial || '?').toUpperCase()}</span>`;
}

// Meter is a subject's icon inside its rings. Nothing readable ever came back
// — no windows, no balance, no successful read — is a dashed circle, not an
// empty meter that would read as "0% used"; a billing reading has no meter.
function Meter({ reading }) {
  const noData = !reading.readAt;
  const hasWindows = !!(reading.primary || reading.secondary);
  const unreadable = !hasWindows && !reading.balance && noData && !!reading.error;
  return html`<span class="relative size-9 shrink-0 flex items-center justify-center text-muted">
    ${(hasWindows || unreadable) && html`<svg viewBox="0 0 36 36" class=${cx('absolute inset-0 size-9', reading.stale && 'opacity-45')} aria-hidden="true">
      ${unreadable
        ? html`<circle cx="18" cy="18" r="16" fill="none" stroke="var(--faint)" stroke-width="2.5" stroke-dasharray="3 3" />`
        : html`<${Ring} radius=${16} window=${reading.primary} noData=${noData} />
          ${reading.secondary && html`<${Ring} radius=${12.5} window=${reading.secondary} noData=${noData} />`}`}
    </svg>`}
    <${SubjectIcon} reading=${reading} />
  </span>`;
}

function UsageRing({ reading, onOpen }) {
  const description = usageDescription(reading);
  const { balance } = reading;
  return html`<button type="button" aria-label=${description.replace(/\n/g, ' · ')} data-tip=${description} onClick=${onOpen}
    class="relative rounded-full hover:bg-hover" data-usage-ring=${`${reading.kind}:${reading.id}`}>
    <${Meter} reading=${reading} />
    ${balance && html`<span data-balance-chip="true" data-balance-tone=${balance.tone}
      class="absolute -bottom-2 left-1/2 -translate-x-1/2 whitespace-nowrap rounded border border-line bg-raised px-1 font-mono text-2xs"
      style=${{ color: chipToneColor[balance.tone] || chipToneColor.neutral }}>${balanceChipText(balance)}</span>`}
  </button>`;
}

function UsageRow({ reading }) {
  const key = `${reading.kind}:${reading.id}`;
  const refreshing = usageRefreshing.has(key);
  const money = moneyLine(reading);
  const windows = windowsOf(reading);
  const name = reading.name || reading.id;
  return html`<li class="flex items-start gap-3 px-3 py-2" data-usage-subject=${key}>
    <${Meter} reading=${reading} />
    <div class="flex-1 min-w-0">
      <div class="text-sm truncate">${name}</div>
      <div class="text-2xs text-faint truncate">${kindLine(reading)}</div>
      ${money && html`<div class="mt-0.5 text-xs" data-balance-tone=${reading.balance?.tone}
        style=${{ color: chipToneColor[reading.balance?.tone] || chipToneColor.neutral }}>${money}</div>`}
      ${windows.map((w, i) => html`<div key=${i} class="mt-0.5 text-xs"
        style=${{ color: usageRingTone(w.usedPercent || 0) === 'accent' ? 'var(--muted)' : toneColor[usageRingTone(w.usedPercent || 0)] }}>${windowLine(w)}</div>`)}
      ${!windows.length && !money && !reading.error && html`<div class="mt-0.5 text-xs text-muted">No limits reported</div>`}
      ${reading.error && html`<div class="mt-0.5 text-xs text-bad break-words">${errorLine(reading)}</div>`}
    </div>
    <${IconButton} icon="refresh" size=${14} label=${'Refresh ' + name} disabled=${refreshing}
      class=${cx('size-7 shrink-0', refreshing && 'animate-spin')} onClick=${() => refreshUsage(reading.kind, reading.id)} />
  </li>`;
}

export function UsageRings({ compact = false }) {
  const s = useStore();
  const [open, setOpen] = useState(false);
  const readings = usageByUse(s.usage || [], s.usageCounts);
  if (!readings.length) return null;
  const shown = usageRingsFor(readings, compact ? 3 : 4);
  const show = () => setOpen(true);
  return html`<div class="relative" data-usage-rings="true">
    ${shown.length > 0 && html`<div class=${compact ? 'flex flex-col items-center gap-3 pt-1 pb-3' : 'grid grid-cols-4 justify-items-center gap-1 pt-1 pb-2.5'}>
      ${shown.map((reading) => html`<${UsageRing} key=${`${reading.kind}:${reading.id}`} reading=${reading} onOpen=${show} />`)}
    </div>`}
    <button type="button" aria-haspopup="dialog" aria-expanded=${open} onClick=${() => setOpen(!open)}
      aria-label=${compact ? 'Usage' : undefined} data-tip=${compact ? 'Usage' : undefined}
      class=${cx('flex items-center rounded-lg hover:bg-hover text-muted hover:text-fg', compact ? 'mx-auto size-8 justify-center' : 'w-full gap-2.5 h-8 px-2.5', open && 'bg-hover text-fg')}>
      <${Icon} name="gauge" /><span class=${compact ? 'hidden' : undefined}>Usage</span>
    </button>
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="top-start" label="Usage" class="sm:w-80 py-1">
      <h2 class="px-3 pt-1.5 pb-1 text-sm font-medium">Usage</h2>
      <ul class="divide-y divide-line">${readings.map((reading) => html`<${UsageRow} key=${`${reading.kind}:${reading.id}`} reading=${reading} />`)}</ul>
    </${Popover}>
  </div>`;
}
