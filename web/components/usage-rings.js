// UsageRings: one provider icon per agent or API-provider reading, ringed
// by its primary and secondary quota windows. The rings are a glanceable state, not a precise
// meter; the multi-line label carries the exact text.
import { html, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore } from '../lib/store.js';
import { usageRefreshing, refreshUsage } from '../lib/chat.js';
import { Icon, hasLogo } from './icons.js';
import { cx } from './ui.js';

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

function lastReadText(iso) {
  if (!iso) return 'never';
  const seconds = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (seconds < 60) return 'just now';
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min ago`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} h ago`;
  return `${Math.floor(seconds / 86400)} d ago`;
}

function windowLine(window) {
  if (!window) return '';
  const pct = Math.round((window.usedPercent || 0) * 10) / 10;
  const reset = resetText(window.resetsAt);
  return `${usageWindowName(window)}: ${pct}% used${reset ? ' · resets ' + reset : ''}`;
}

export function usageDescription(reading) {
  const kind = reading.kind === 'agent' ? 'ACP' : 'API';
  const lines = [`${reading.name || reading.id} · ${kind}${reading.plan ? ' · ' + reading.plan : ''}`];
  const money = moneyLine(reading);
  if (money) lines.push(money);
  for (const window of [reading.primary, reading.secondary, ...(reading.others || [])]) {
    const line = windowLine(window);
    if (line) lines.push(line);
  }
  if (reading.error) lines.push(`Last read ${lastReadText(reading.readAt)} — ${reading.error}`);
  return lines.join('\n');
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

function UsageRing({ reading }) {
  const key = `${reading.kind}:${reading.id}`;
  const refreshing = usageRefreshing.has(key);
  const noData = !reading.readAt;
  const description = usageDescription(reading);
  const aria = description.replace(/\n/g, ' · ');
  const [iconFailed, setIconFailed] = useState(false);
  const logo = hasLogo(reading.provider) ? reading.provider : '';
  const remoteIcon = !logo && reading.kind === 'provider' && !iconFailed;
  const hasWindows = !!(reading.primary || reading.secondary);
  const hasBalance = !!reading.balance;
  // The unreadable state: nothing readable ever came back — no windows, no
  // balance, no successful read — so the ring is a dashed placeholder, not
  // an empty meter that would read as "0% used".
  const unreadable = !hasWindows && !hasBalance && noData && !!reading.error;
  // A billing reading with no window has no ring at all, and spend alone
  // shows only in the tooltip; every other windowless reading keeps the
  // empty tracks it always had.
  const showRing = hasWindows || unreadable || (!hasBalance && !reading.spend);
  const chipTone = hasBalance && chipToneColor[reading.balance.tone] ? reading.balance.tone : 'neutral';
  return html`<button type="button" disabled=${refreshing} aria-label=${aria} data-tip=${description}
    onClick=${() => refreshUsage(reading.kind, reading.id)}
    class=${cx('relative size-9 rounded-full text-muted hover:text-fg hover:bg-hover disabled:cursor-wait', refreshing && 'animate-pulse')}
    data-usage-subject=${key}>
    ${showRing && html`<svg viewBox="0 0 36 36" class=${cx('absolute inset-0 size-9', reading.stale && 'opacity-45')} aria-hidden="true">
      ${unreadable
        ? html`<circle cx="18" cy="18" r="16" fill="none" stroke="var(--faint)" stroke-width="2.5" stroke-dasharray="3 3" />`
        : html`<${Ring} radius=${16} window=${reading.primary} noData=${noData} />
          <${Ring} radius=${12.5} window=${reading.secondary} noData=${noData} />`}
    </svg>`}
    <span class=${cx('absolute inset-0 flex items-center justify-center', noData && reading.error ? 'text-faint' : 'text-muted')}>
      ${logo && html`<${Icon} name=${logo} size=${14} />`}
      ${remoteIcon && html`<img src=${`/api/usage/provider/${encodeURIComponent(reading.id)}/icon`} alt="" class="size-3.5 rounded-sm grayscale" onError=${() => setIconFailed(true)} />`}
      ${!logo && !remoteIcon && html`<${Icon} name="bot" size=${14} />`}
    </span>
    ${noData && reading.error && html`<span class="absolute right-0 top-0 size-1.5 rounded-full bg-bad" data-error-dot="true" />`}
    <span class="absolute -bottom-0.5 -right-0.5 rounded-sm border border-line bg-raised px-[3px] py-px text-[7px] font-semibold leading-none text-muted" data-usage-kind="true">${reading.kind === 'agent' ? 'ACP' : 'API'}</span>
    ${hasBalance && html`<span data-balance-chip="true" data-balance-tone=${chipTone}
      class="absolute -bottom-1 left-1/2 -translate-x-1/2 whitespace-nowrap rounded-sm border border-line bg-raised px-1 py-px font-mono text-[8px] leading-none"
      style=${{ color: chipToneColor[chipTone] }}>${balanceChipText(reading.balance)}</span>`}
  </button>`;
}

export function UsageRings({ compact = false }) {
  const s = useStore();
  const readings = s.usage || [];
  if (!readings.length) return null;
  return html`<div class=${compact ? 'flex flex-col items-center gap-1.5 px-1 pb-2 mb-1.5 border-b border-line' : 'grid grid-cols-4 justify-items-center gap-1 px-1 pb-2 mb-1.5 border-b border-line'} data-usage-rings="true">
    ${readings.map((reading) => html`<${UsageRing} key=${`${reading.kind}:${reading.id}`} reading=${reading} />`)}
  </div>`;
}
