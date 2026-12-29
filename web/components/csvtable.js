// CsvTable is the document page's table viewer: the first row is the
// sticky header, a click cycles a column ascending → descending → off,
// numbers sort numerically, the find box matches every word of the
// query, and only the rows around the viewport mount — spacer rows keep
// the scroll extent honest for files up to 32 MB. Cells never wrap, so
// the table scrolls horizontally inside its own box.
import { html, useEffect, useLayoutEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { parseDelimited, delimiterFor, columnIsNumeric, compareCells } from '../lib/csv.js';
import { TextInput, cx } from './ui.js';

const OVERSCAN = 12;
const ROW_HINT = 34; // measured on the first mounted row; this is the fallback

export function CsvTable({ text, name }) {
  const rows = useMemo(() => parseDelimited(text, delimiterFor(name)), [text, name]);
  const header = rows[0] || [];
  const body = rows.length > 1 ? rows.slice(1) : [];
  const colCount = useMemo(() => {
    let n = header.length;
    for (const r of rows) if (r.length > n) n = r.length;
    return Math.max(n, 1);
  }, [rows, header.length]);

  const [sort, setSort] = useState(null); // { col, dir: 1 | -1 }
  const [find, setFind] = useState('');
  const [range, setRange] = useState({ start: 0, end: 80 });
  const [rowH, setRowH] = useState(0);
  const scrollRef = useRef(null);
  const firstCellRef = useRef(null);
  // Lowercased row text for the find box, built once per file on first
  // use — a 32 MB sheet pays it once, not per keystroke.
  const hayRef = useRef(null);

  const findWords = useMemo(() => find.trim().toLowerCase().split(/\s+/).filter(Boolean), [find]);

  // seq is the visible order: file order filtered by the find words,
  // then stably sorted on the chosen column. Indices, so ties keep
  // file order and memory stays at one small array per row.
  const seq = useMemo(() => {
    const n = body.length;
    let idx = null;
    if (findWords.length) {
      if (!hayRef.current || hayRef.current.src !== body) {
        hayRef.current = { src: body, lines: body.map((r) => r.join(' ').toLowerCase()) };
      }
      const lines = hayRef.current.lines;
      idx = [];
      for (let i = 0; i < n; i++) {
        const line = lines[i];
        let hit = true;
        for (const w of findWords) {
          if (!line.includes(w)) { hit = false; break; }
        }
        if (hit) idx.push(i);
      }
    } else {
      idx = new Array(n);
      for (let i = 0; i < n; i++) idx[i] = i;
    }
    if (sort) {
      const col = sort.col;
      const numeric = columnIsNumeric(body, col);
      const dir = sort.dir;
      idx.sort((a, b) => {
        const va = body[a][col] ?? '';
        const vb = body[b][col] ?? '';
        const c = numeric
          ? (Number(va) || 0) - (Number(vb) || 0) || compareCells(va, vb)
          : compareCells(va, vb);
        return c * dir;
      });
    }
    return idx;
  }, [body, findWords, sort]);

  const rh = rowH > 0 ? rowH : ROW_HINT;

  const place = () => {
    const el = scrollRef.current;
    if (!el || seq.length === 0) return;
    const top = el.scrollTop;
    const h = el.clientHeight || 480;
    const first = Math.max(0, Math.floor(top / rh) - OVERSCAN);
    const last = Math.min(seq.length - 1, Math.ceil((top + h) / rh) + OVERSCAN);
    setRange((r) => (r.start === first && r.end === last ? r : { start: first, end: last }));
  };
  const placeRef = useRef(place);
  placeRef.current = place;

  // The window follows the scroller; a new file, sort, or find re-places
  // from the top once the rows change size.
  useEffect(() => {
    const el = scrollRef.current;
    if (!el) return undefined;
    el.addEventListener('scroll', placeRef.current, { passive: true });
    const ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(placeRef.current);
    ro?.observe(el);
    return () => { el.removeEventListener('scroll', placeRef.current); ro?.disconnect(); };
  }, []);

  useLayoutEffect(() => { placeRef.current(); }, [seq, rh]);

  // The first mounted row measures the real row height once; the table
  // is uniform-height by construction (cells never wrap).
  useLayoutEffect(() => {
    const el = firstCellRef.current;
    if (el && el.offsetHeight > 0 && rowH === 0) setRowH(el.offsetHeight);
  });

  const cycle = (col) => () => {
    setSort((s) => (s?.col === col ? (s.dir === 1 ? { col, dir: -1 } : null) : { col, dir: 1 }));
    const el = scrollRef.current;
    if (el) el.scrollTop = 0;
  };

  const countText = findWords.length ? `${seq.length} of ${body.length} rows` : `${body.length} rows`;
  const padTop = range.start * rh;
  const padBottom = Math.max(0, (seq.length - 1 - range.end) * rh);

  return html`<div class="flex flex-col min-h-0 flex-1">
    <div class="flex items-center gap-2 px-3 py-2 border-b border-line shrink-0">
      <${TextInput} value=${find} placeholder="Find in table" aria-label="Find in table"
        class="w-52" onInput=${(e) => setFind(e.target.value)} />
      <span class="text-xs text-muted ml-auto tabular-nums">${countText}</span>
    </div>
    <div ref=${scrollRef} class="flex-1 overflow-auto" data-scroll>
      <table class="csv-table w-max border-collapse text-sm">
        <thead>
          <tr>
            ${header.map((c, i) => html`<th key=${i} onClick=${cycle(i)}
              class=${cx('sticky top-0 z-10 bg-panel border-b border-line px-3 py-1.5 text-left font-medium whitespace-nowrap cursor-pointer select-none hover:bg-hover',
                sort?.col === i && 'text-accent')}
              aria-sort=${sort?.col === i ? (sort.dir === 1 ? 'ascending' : 'descending') : undefined}>
              <span class="inline-flex items-center gap-1">${c}${sort?.col === i ? (sort.dir === 1 ? ' ↑' : ' ↓') : ''}</span>
            </th>`)}
          </tr>
        </thead>
        <tbody>
          ${padTop > 0 && html`<tr aria-hidden="true"><td colspan=${colCount} style=${{ height: padTop + 'px', padding: 0, border: 0 }}></td></tr>`}
          ${seq.slice(range.start, range.end + 1).map((bi, k) => {
            const i = range.start + k;
            const row = body[bi];
            return html`<tr key=${i} class="hover:bg-hover">
              ${Array.from({ length: colCount }, (_, c) => html`<td key=${c}
                ref=${i === range.start && c === 0 ? firstCellRef : undefined}
                class="border-b border-line/50 px-3 py-1.5 whitespace-nowrap align-top">${row[c] ?? ''}</td>`)}
            </tr>`;
          })}
          ${padBottom > 0 && html`<tr aria-hidden="true"><td colspan=${colCount} style=${{ height: padBottom + 'px', padding: 0, border: 0 }}></td></tr>`}
        </tbody>
      </table>
    </div>
  </div>`;
}
