// frontmatter.js — the YAML header a Markdown document may open with.
//
// A SKILL.md, or any note written the same way, opens with a "---" fence closed
// by "---" (or "...") holding a YAML mapping. splitFrontmatter cuts that header
// off the body and answers its rows, so the renderer can draw the header as a
// table and the body as the Markdown it renders everywhere else.
//
// A Markdown document may also open with a thematic break — the same "---" —
// around prose. So the fence alone proves nothing: the header is read as YAML
// first and splitFrontmatter answers null unless every line in it is a valid
// YAML mapping entry it can show. A header that is prose, a list, a table, a
// broken scalar, an unclosed fence, or anything else the reader cannot vouch
// for leaves the whole document one Markdown source, rendered as before.
//
// It is a display reader, not a YAML implementation: it reads the shapes a
// header is written in — scalars, quoted strings, block scalars (| and >),
// lists, flow collections, nested mappings, comments — and refuses the shapes
// YAML itself refuses.

const FENCE = '---';

// A mapping entry: a plain or quoted key, a colon, and the rest of the line.
const KEY = /^(?:"([^"]*)"|'([^']*)'|([^\s:#][^:]*?))[ \t]*:(?:[ \t]+(.*))?$/;
const BLOCK_SCALAR = /^[|>][+-]?\d*$/;
// What a plain scalar may not begin with in YAML: an indicator, or a
// "-"/"?"/":" that stands alone.
const PLAIN_BAD_START = /^(?:[-?:](?:[ \t]|$)|[[\]{}#&*!|>'"%@`])/;
// A plain scalar may not carry ": " (or end on ":") — YAML reads that as a
// nested mapping and errors on it inline.
const PLAIN_BAD_COLON = /:(?:[ \t]|$)/;

const UNESCAPE = { n: '\n', t: '\t', r: '\r', '"': '"', '\\': '\\', '/': '/' };

const isBlank = (line) => line.trim() === '';
const isComment = (line) => /^[ \t]*#/.test(line);
const isItem = (line) => /^-(?:[ \t]|$)/.test(line);
// The line's indentation, or -1 when it uses a tab — YAML forbids tabs there.
function indentOf(line) {
  const ws = /^[ \t]*/.exec(line)[0];
  return ws.includes('\t') ? -1 : ws.length;
}

// splitFrontmatter answers { raw, rows, body } for a document that opens with
// a YAML mapping, and null for every other document. raw is the header with
// its fences (the renderer reconciles on it), body the Markdown after it.
export function splitFrontmatter(source) {
  const lines = String(source ?? '').replace(/^\uFEFF/, '').split('\n');
  if (lines.length < 3) return null;
  if (lines[0].replace(/[ \t\r]+$/, '') !== FENCE) return null;
  let end = -1;
  for (let i = 1; i < lines.length; i++) {
    const fence = lines[i].replace(/[ \t\r]+$/, '');
    if (fence === FENCE || fence === '...') { end = i; break; }
  }
  if (end < 0) return null;
  const rows = parseMapping(lines.slice(1, end).map((l) => l.replace(/\r$/, '')));
  if (!rows || rows.length === 0) return null;
  return {
    raw: lines.slice(0, end + 1).join('\n'),
    rows,
    body: lines.slice(end + 1).join('\n'),
  };
}

// parseMapping reads one indentation level of the header: the level's own
// indent is already removed, so an indented line belongs to the entry above
// it. It answers the rows, or null when a line is not a YAML mapping entry —
// which is what keeps a thematic break around prose out of the renderer's
// hands.
function parseMapping(lines) {
  const rows = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (isBlank(line) || isComment(line)) { i++; continue; }
    if (indentOf(line) !== 0 || isItem(line)) return null;
    const m = KEY.exec(line);
    if (!m) return null;
    const key = (m[3] ?? m[2] ?? m[1] ?? '').trim();
    if (key === '') return null;
    const rest = (m[4] ?? '').trim();
    i++;
    // The entry's block is every deeper line that follows, blank lines in
    // between included; trailing blanks belong to nobody.
    const start = i;
    let end = i;
    while (i < lines.length && (isBlank(lines[i]) || indentOf(lines[i]) > 0)) {
      if (!isBlank(lines[i])) end = i + 1;
      i++;
    }
    const rows_ = entryRows(key, rest, dedent(lines.slice(start, end)));
    if (!rows_) return null;
    rows.push(...rows_);
  }
  return rows;
}

// entryRows answers the rows one `key: ...` entry stands for: a nested
// mapping flattens into dotted rows, a list becomes one comma-joined value.
// null means the entry is not YAML the reader can vouch for.
function entryRows(key, rest, block) {
  if (BLOCK_SCALAR.test(rest)) return [{ key, value: blockScalar(rest[0], block) }];
  if (rest !== '') {
    const value = inlineScalar(rest, block);
    return value === null ? null : [{ key, value }];
  }
  if (block.length === 0) return [{ key, value: '' }];
  if (isItem(block[0])) return [{ key, value: listValue(block) }];
  const nested = parseMapping(block);
  if (nested === null) return null;
  if (nested.length) return nested.map((r) => ({ key: key + '.' + r.key, value: r.value }));
  return [{ key, value: '' }];
}

// inlineScalar reads a value written on the key's own line: a quoted string,
// a flow collection ([a, b], {a: 1}), or a plain scalar that may continue on
// the indented lines below it. Anything else answers null.
function inlineScalar(rest, block) {
  const quoted = unquote(rest);
  if (quoted !== null) return quoted;
  if (rest[0] === '"' || rest[0] === "'") return null; // opened, never closed
  if (rest[0] === '[' || rest[0] === '{') return flowScalar(rest, block);
  const text = fold([rest, ...block], true);
  if (text === null || PLAIN_BAD_START.test(text) || PLAIN_BAD_COLON.test(text)) return null;
  return text;
}

// flowScalar reads a collection written inline, as written: only its balance
// is checked, so `[a, b` — which YAML refuses — refuses the header.
function flowScalar(rest, block) {
  const joined = [rest, ...block].map(stripComment).filter((l) => l.trim() !== '').join(' ').trim();
  return balanced(joined) ? joined : null;
}

// stripComment cuts a line at its " # ..." comment, which is one to YAML only
// outside quotes and after a space.
function stripComment(s) {
  let quote = '';
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (quote) {
      if (quote === '"' && c === '\\') { i++; continue; }
      if (c === quote) quote = '';
      continue;
    }
    if (c === '"' || c === "'") { quote = c; continue; }
    if (c === '#' && (i === 0 || /[ \t]/.test(s[i - 1]))) return s.slice(0, i);
  }
  return s;
}

// balanced says a flow collection closes what it opens, outside quotes, with
// nothing but space after the closer.
function balanced(s) {
  const stack = [];
  const pairs = { ']': '[', '}': '{' };
  let quote = '';
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (quote) {
      if (quote === '"' && c === '\\') { i++; continue; }
      if (c === quote) quote = '';
      continue;
    }
    if (c === '"' || c === "'") { quote = c; continue; }
    if (c === '[' || c === '{') { stack.push(c); continue; }
    if (c === ']' || c === '}') {
      if (stack.pop() !== pairs[c]) return false;
      if (!stack.length) return s.slice(i + 1).trim() === '';
    }
  }
  return false;
}

// unquote answers the text of a quoted scalar, or null when the line does not
// open and close a quote of its own.
function unquote(s) {
  const quote = s[0];
  if (quote !== '"' && quote !== "'") return null;
  const end = closingQuote(s, quote);
  if (end !== s.length - 1) return null;
  const inner = s.slice(1, end);
  if (quote === "'") return inner.replace(/''/g, "'");
  return inner.replace(/\\(.)/g, (_m, c) => UNESCAPE[c] ?? c);
}

// closingQuote answers the index of the quote that ends s, written from s[0],
// or -1 when the line leaves it open.
function closingQuote(s, quote) {
  for (let i = 1; i < s.length; i++) {
    if (quote === '"' && s[i] === '\\') { i++; continue; }
    if (s[i] !== quote) continue;
    if (quote === "'" && s[i + 1] === "'") { i++; continue; }
    return i;
  }
  return -1;
}

// blockScalar reads the two block forms: | keeps its lines, > folds them.
// Chomping indicators change trailing newlines only, and a displayed value
// carries none.
function blockScalar(kind, block) {
  const lines = block.map((l) => l.replace(/[ \t]+$/, ''));
  while (lines.length && lines[0] === '') lines.shift();
  if (kind === '|') return lines.join('\n').replace(/\n+$/, '');
  return fold(lines) ?? '';
}

// fold joins a plain or folded scalar: each run of non-blank lines is one
// paragraph, its lines separated by a space, paragraphs by a newline. A plain
// scalar drops its comments — " # ..." is one to YAML — while the text of a
// folded block scalar keeps them, because there a hash is content. A
// tab-indented line makes the scalar unreadable.
function fold(lines, comments = false) {
  const paras = [];
  let cur = [];
  for (const raw of lines) {
    if (indentOf(raw) < 0) return null;
    let line = raw.trim();
    if (comments) {
      if (line.startsWith('#')) continue;
      line = line.replace(/[ \t]#.*$/, '').trim();
    }
    if (line === '') { if (cur.length) { paras.push(cur.join(' ')); cur = []; } continue; }
    cur.push(line);
  }
  if (cur.length) paras.push(cur.join(' '));
  return paras.join('\n');
}

// listValue answers a block list as one value. A list of anything richer —
// an item that is itself a map, an item with lines under it — shows as the
// block was written.
function listValue(block) {
  const items = [];
  for (const line of block) {
    if (isBlank(line) || isComment(line)) continue;
    const m = /^-[ \t]*(.*)$/.exec(line);
    const text = m ? m[1].trim() : '';
    if (text === '') return block.join('\n');
    items.push(unquote(text) ?? text);
  }
  return items.join(', ');
}

// dedent removes the shallowest indent of a block's non-blank lines.
function dedent(lines) {
  let min = Infinity;
  for (const line of lines) if (!isBlank(line)) min = Math.min(min, indentOf(line));
  if (min === Infinity) return [];
  return lines.map((line) => (isBlank(line) ? '' : line.slice(min)));
}
