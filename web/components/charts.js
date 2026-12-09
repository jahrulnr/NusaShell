// Hand-rolled SVG charts for the Telemetry page: stacked columns with
// a hover/keyboard tooltip and an accessible table view, plus a tiny
// sparkline. No chart library — the page's theme tokens carry the
// colours (series colours come from lib/telemetry.js).
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { Icon } from './icons.js';
import { niceAxis } from '../lib/telemetry.js';

const PAD_L = 46;
const PAD_R = 6;
const PAD_T = 8;
const PAD_B = 22;
const SEG_GAP = 2;

// roundedTopPath is a rect whose top corners are rounded (the topmost
// segment of a stack), bottom corners square where it meets the next.
function roundedTopPath(x, y, w, h, r) {
  const rr = Math.min(r, w / 2, h);
  return `M ${x} ${y + h} L ${x} ${y + rr} Q ${x} ${y} ${x + rr} ${y} L ${x + w - rr} ${y} Q ${x + w} ${y} ${x + w} ${y + rr} L ${x + w} ${y + h} Z`;
}

// StackedBars draws one stacked column per bucket. series is
// [{ key, label, color, values[] }] aligned to buckets; labels[i] is
// bucket i's axis label; format renders a value for axis/tooltip.
export function StackedBars({ buckets, labels, series, format = (v) => String(v), height = 180, emptyText = 'No data in this range.', table, onTableChange }) {
  const wrapRef = useRef(null);
  const [width, setWidth] = useState(640);
  const [hover, setHover] = useState(null);
  const [tableOwn, setTableOwn] = useState(false);
  const showTable = table !== undefined ? table : tableOwn;
  const setShowTable = onTableChange || setTableOwn;

  useEffect(() => {
    const el = wrapRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return undefined;
    const ro = new ResizeObserver(() => setWidth(Math.max(280, el.clientWidth)));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const totals = buckets.map((_, i) => series.reduce((acc, s) => acc + (s.values[i] || 0), 0));
  const axis = niceAxis(Math.max(0, ...totals));
  const max = axis.max;

  if (!buckets.length || totals.every((t) => t === 0)) {
    return html`<div class="flex items-center justify-center text-muted text-[13px] py-10 text-center px-4">${emptyText}</div>`;
  }

  const plotW = width - PAD_L - PAD_R;
  const plotH = height - PAD_T - PAD_B;
  const colW = plotW / buckets.length;
  const barW = Math.max(2, Math.min(colW - 2, colW * 0.72));
  const yFor = (v) => PAD_T + plotH - (v / max) * plotH;
  const labelStep = Math.max(1, Math.ceil(buckets.length / Math.max(2, Math.floor(plotW / 58))));

  const onKey = (e) => {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight' && e.key !== 'Home' && e.key !== 'End') return;
    e.preventDefault();
    setHover((h) => {
      const cur = h == null ? (e.key === 'ArrowLeft' ? buckets.length - 1 : 0) : h;
      if (e.key === 'Home') return 0;
      if (e.key === 'End') return buckets.length - 1;
      return Math.min(buckets.length - 1, Math.max(0, cur + (e.key === 'ArrowRight' ? 1 : -1)));
    });
  };

  const tooltip = hover != null && (
    (() => {
      const rows = series
        .map((s) => ({ label: s.label, color: s.color, value: s.values[hover] || 0 }))
        .filter((r) => r.value !== 0)
        .sort((a, b) => b.value - a.value);
      const left = PAD_L + colW * hover + colW / 2;
      const clamped = Math.min(Math.max(left, 92), Math.max(92, width - 92));
      return html`<div class="absolute top-1 z-10 pointer-events-none w-44 -translate-x-1/2 rounded-xl border border-line bg-raised shadow-pop px-3 py-2 text-fg"
        style=${{ left: `${clamped}px` }}>
        <div class="text-xs font-medium mb-1">${labels[hover]}</div>
        ${rows.map((r) => html`<div key=${r.label} class="flex items-center gap-1.5 text-xs text-muted py-0.5">
          <span class="size-2 rounded-sm shrink-0" style=${{ background: r.color }}></span>
          <span class="flex-1 truncate">${r.label}</span><span class="tabular-nums text-fg">${format(r.value)}</span>
        </div>`)}
        <div class="flex items-center gap-1.5 text-xs border-t border-line mt-1 pt-1">
          <span class="flex-1">Total</span><span class="tabular-nums font-medium">${format(totals[hover])}</span>
        </div>
      </div>`;
    })()
  );

  return html`<div>
    ${table === undefined && html`<div class="flex justify-end mb-1">
      <button type="button" onClick=${() => setShowTable(!showTable)} aria-pressed=${showTable} title=${showTable ? 'Chart' : 'Table'}
        class="inline-flex items-center gap-1 text-xs text-muted hover:text-fg rounded-md px-1.5 py-1 hover:bg-hover">
        <${Icon} name="layers" size=${13} />${showTable ? 'Chart' : 'Table'}
      </button>
    </div>`}
    ${showTable ? html`<div class="overflow-x-auto">
      <table class="w-full text-xs tabular-nums">
        <thead><tr><th class="text-left font-medium text-faint py-1 pr-2">Series</th>
          ${buckets.map((_, i) => html`<th key=${i} class="text-right font-medium text-faint py-1 px-1">${labels[i]}</th>`)}
        </tr></thead>
        <tbody>
          ${series.map((s) => html`<tr key=${s.key} class="border-t border-line">
            <td class="py-1 pr-2"><span class="inline-flex items-center gap-1.5"><span class="size-2 rounded-sm shrink-0" style=${{ background: s.color }}></span>${s.label}</span></td>
            ${s.values.map((v, i) => html`<td key=${i} class="text-right py-1 px-1">${v ? format(v) : '—'}</td>`)}
          </tr>`)}
          <tr class="border-t border-line font-medium">
            <td class="py-1 pr-2">Total</td>
            ${totals.map((v, i) => html`<td key=${i} class="text-right py-1 px-1">${v ? format(v) : '—'}</td>`)}
          </tr>
        </tbody>
      </table>
    </div>` : html`<div ref=${wrapRef} class="relative outline-none focus-visible:ring-1 focus-visible:ring-accent rounded"
      tabIndex=${0} role="img" aria-label=${`Stacked chart, ${buckets.length} buckets. Arrow keys move between buckets.`}
      onKeyDown=${onKey} onMouseLeave=${() => setHover(null)}>
      <svg viewBox=${`0 0 ${width} ${height}`} width=${width} height=${height} class="block max-w-full">
        ${axis.ticks.map((v) => {
          const y = yFor(v);
          return html`<g key=${v}>
            <line x1=${PAD_L} x2=${width - PAD_R} y1=${y} y2=${y} stroke="var(--line)" stroke-width="1" />
            <text x=${PAD_L - 6} y=${y + 4} text-anchor="end" font-size="11" fill="var(--faint)">${format(v)}</text>
          </g>`;
        })}
        ${buckets.map((_, i) => {
          const x = PAD_L + i * colW + (colW - barW) / 2;
          let yCursor = PAD_T + plotH;
          const segs = [];
          const active = series.map((s) => s.values[i] || 0);
          const topIdx = active.reduce((last, v, si) => (v > 0 ? si : last), -1);
          series.forEach((s, si) => {
            const v = active[si];
            if (!(v > 0)) return;
            const h = Math.max(1, (v / max) * plotH);
            const y = Math.max(PAD_T, yCursor - h);
            const drawH = yCursor - y;
            segs.push(si === topIdx
              ? html`<path key=${s.key} d=${roundedTopPath(x, y, barW, drawH, 3)} fill=${s.color} />`
              : html`<rect key=${s.key} x=${x} y=${y} width=${barW} height=${drawH} fill=${s.color} />`);
            yCursor = y - SEG_GAP;
          });
          return html`<g key=${i}>
            ${hover === i && html`<rect x=${PAD_L + i * colW} y=${PAD_T} width=${colW} height=${plotH} style=${{ fill: 'var(--hover)' }} />`}
            ${segs}
            ${i % labelStep === 0 && html`<text x=${PAD_L + i * colW + colW / 2} y=${height - 6} text-anchor="middle" font-size="11" fill="var(--faint)">${labels[i]}</text>`}
            <rect x=${PAD_L + i * colW} y=${PAD_T} width=${colW} height=${plotH} fill="transparent"
              onMouseEnter=${() => setHover(i)} onFocus=${() => setHover(i)} />
          </g>`;
        })}
      </svg>
      ${tooltip}
    </div>`}
    ${series.length >= 2 && html`<div class="flex flex-wrap gap-x-4 gap-y-1 mt-2">
      ${series.map((s) => html`<span key=${s.key} class="inline-flex items-center gap-1.5 text-xs text-muted">
        <span class="size-2 rounded-sm shrink-0" style=${{ background: s.color }}></span>${s.label}
      </span>`)}
    </div>`}
  </div>`;
}

// Sparkline is the stat-card trend line: a 2px stroke over a faint
// area fill, no axes. Flat or empty input draws a midline.
export function Sparkline({ values, color = 'var(--accent)' }) {
  const vals = (values || []).filter((v) => Number.isFinite(v));
  const W = 100;
  const H = 28;
  const mid = H / 2;
  if (vals.length < 2) {
    return html`<svg viewBox=${`0 0 ${W} ${H}`} preserveAspectRatio="none" class="w-full h-7 block" aria-hidden="true">
      <line x1="0" x2=${W} y1=${mid} y2=${mid} style=${`stroke: ${color}`} stroke-width="2" vector-effect="non-scaling-stroke" />
    </svg>`;
  }
  const min = Math.min(...vals);
  const max = Math.max(...vals);
  const span = max - min;
  const pts = vals.map((v, i) => {
    const x = (i / (vals.length - 1)) * W;
    const y = span === 0 ? mid : H - 2 - ((v - min) / span) * (H - 4);
    return [x, y];
  });
  const line = pts.map(([x, y]) => `${x.toFixed(1)},${y.toFixed(1)}`).join(' ');
  const area = `0,${H} ${line} ${W},${H}`;
  return html`<svg viewBox=${`0 0 ${W} ${H}`} preserveAspectRatio="none" class="w-full h-7 block" aria-hidden="true">
    <polygon points=${area} style=${`fill: color-mix(in srgb, ${color} 15%, transparent)`} />
    <polyline points=${line} fill="none" style=${`stroke: ${color}`} stroke-width="2" stroke-linejoin="round" stroke-linecap="round" vector-effect="non-scaling-stroke" />
  </svg>`;
}
