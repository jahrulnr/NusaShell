// Text-file editing helpers: putting a textarea's \n-only text back
// into a file that may mix line endings, and the indent a file uses.
// A textarea cannot tell \r\n from \n — the browser normalizes both to
// \n — so the original's endings are merged back on save: lines that did
// not change keep their own ending, changed and new lines take the
// file's most common one.

// splitLines keeps each line's terminator: 'a\r\nb\nc' is three lines —
// 'a' ended \r\n, 'b' ended \n, 'c' has none.
const splitLines = (text) => {
  const out = [];
  let start = 0;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (ch === '\n') {
      const crlf = text[i - 1] === '\r';
      out.push({ text: text.slice(start, crlf ? i - 1 : i), eol: crlf ? '\r\n' : '\n' });
      start = i + 1;
    } else if (ch === '\r' && text[i + 1] !== '\n') {
      out.push({ text: text.slice(start, i), eol: '\r' });
      start = i + 1;
    }
  }
  if (start < text.length) out.push({ text: text.slice(start), eol: '' });
  return out;
};

// mergeLineEndings writes edited (a textarea value: \n endings only,
// maybe a trailing \n) over original. Which lines did not change is
// answered by the common prefix and suffix of the two line lists — the
// middle is the changed region. Unchanged lines keep their original
// ending; changed and new lines take the file's most common ending.
// A BOM rides inside the first line's text and round-trips untouched.
export function mergeLineEndings(original, edited) {
  const orig = splitLines(String(original ?? ''));
  const parts = String(edited ?? '').split('\n');
  let trailing = false;
  if (parts.length && parts[parts.length - 1] === '') { parts.pop(); trailing = true; }
  const edit = parts;

  let p = 0;
  const maxP = Math.min(orig.length, edit.length);
  while (p < maxP && orig[p].text === edit[p]) p++;
  let s = 0;
  const maxS = Math.min(orig.length - p, edit.length - p);
  while (s < maxS && orig[orig.length - 1 - s].text === edit[edit.length - 1 - s]) s++;

  const counts = new Map();
  for (const l of orig) if (l.eol) counts.set(l.eol, (counts.get(l.eol) || 0) + 1);
  let common = '\n';
  let best = 0;
  for (const [eol, n] of counts) if (n > best) { best = n; common = eol; }

  let out = '';
  for (let i = 0; i < edit.length; i++) {
    const last = i === edit.length - 1;
    const unchanged = i < p || i >= edit.length - s;
    const oi = i < p ? i : orig.length - (edit.length - i);
    const keep = unchanged ? orig[oi]?.eol || '' : '';
    const eol = last ? (trailing ? keep || common : '') : keep || common;
    out += edit[i] + eol;
  }
  return out;
}

const gcd = (a, b) => (b ? gcd(b, a % b) : a);

// fileIndent is the indent Tab inserts: a tab when the file's indented
// lines use tabs or nothing says otherwise, else as many spaces as they
// use — the greatest common width of their leading runs.
export function fileIndent(text) {
  const widths = [];
  let tabs = 0;
  for (const line of String(text || '').split('\n')) {
    const m = /^([ \t]+)/.exec(line);
    if (!m) continue;
    if (m[1].includes('\t')) tabs++;
    else widths.push(m[1].length);
  }
  if (tabs || !widths.length) return '\t';
  const g = widths.reduce(gcd);
  return g > 0 ? ' '.repeat(g) : '\t';
}
