// Lossless JSON display helpers for the tool cards. prettyJSON re-indents
// a complete document without touching a token; inputMembers reads an
// object's top-level shape off the same token stream. Both refuse what they
// cannot prove — the caller then shows the stored text exactly.

// jsonTokens splits JSON text into structural tokens and verbatim atoms.
// Strings are sliced raw — escapes, duplicate keys, and number spellings
// survive a re-indent untouched.
function jsonTokens(s) {
  const tokens = [];
  let i = 0;
  const n = s.length;
  while (i < n) {
    const ch = s[i];
    if (/\s/.test(ch)) { i++; continue; }
    if (ch === '"') {
      let j = i + 1;
      while (j < n) {
        if (s[j] === '\\') { j += 2; continue; }
        if (s[j] === '"') { j++; break; }
        j++;
      }
      tokens.push({ t: 'atom', v: s.slice(i, j) });
      i = j;
      continue;
    }
    if (ch === '{' || ch === '}' || ch === '[' || ch === ']' || ch === ',' || ch === ':') {
      tokens.push({ t: ch, v: ch });
      i++;
      continue;
    }
    let j = i;
    while (j < n && !/[\s,{}\[\]:]/.test(s[j])) j++;
    tokens.push({ t: 'atom', v: s.slice(i, j) });
    i = j;
  }
  return tokens;
}

// PRETTY_CAP bounds the re-indented form in UTF-16 code units: past it the
// raw text is smaller and just as readable, so the caller keeps it. Every
// append checks its cost first — the indent is measured, never built for a
// depth that cannot fit, so deep documents return null instead of growing
// a quadratic string or overflowing the stack.
const PRETTY_CAP = 262144;

// prettyJSON re-indents a complete JSON object or array with two spaces,
// changing only the whitespace outside strings — every token stays exactly
// as stored. Anything else (primitives, partial streams, non-JSON, or a
// document whose indent would exceed the cap) returns null and the caller
// keeps the original text.
export function prettyJSON(text) {
  const s = String(text ?? '');
  const t = s.trim();
  if (t[0] !== '{' && t[0] !== '[') return null;
  try { JSON.parse(s); } catch { return null; }
  const tokens = jsonTokens(s);
  let out = '';
  let depth = 0;
  const indent = (d) => 1 + d * 2; // newline plus two spaces per level
  for (let k = 0; k < tokens.length; k++) {
    const tk = tokens[k];
    if (tk.t === '{' || tk.t === '[') {
      const nxt = tokens[k + 1];
      if (nxt && ((tk.t === '{' && nxt.t === '}') || (tk.t === '[' && nxt.t === ']'))) {
        if (out.length + 2 > PRETTY_CAP) return null;
        out += tk.v + nxt.v;
        k++;
        continue;
      }
      if (out.length + 1 > PRETTY_CAP) return null;
      out += tk.v;
      depth++;
      if (out.length + indent(depth) > PRETTY_CAP) return null;
      out += '\n' + '  '.repeat(depth);
    } else if (tk.t === '}' || tk.t === ']') {
      depth--;
      if (out.length + indent(depth) + 1 > PRETTY_CAP) return null;
      out += '\n' + '  '.repeat(depth) + tk.v;
    } else if (tk.t === ',') {
      if (out.length + indent(depth) + 1 > PRETTY_CAP) return null;
      out += ',\n' + '  '.repeat(depth);
    } else if (tk.t === ':') {
      if (out.length + 2 > PRETTY_CAP) return null;
      out += ': ';
    } else {
      if (out.length + tk.v.length > PRETTY_CAP) return null;
      out += tk.v;
    }
  }
  return out;
}

// inputMembers counts an object's top-level members and how many are named
// "message", read off the token stream so escaped keys unescape through
// JSON.parse and nested values never count. null when the shape cannot be
// read safely — the caller then shows the input whole rather than guess.
export function inputMembers(s) {
  let out = null;
  try { out = JSON.parse(s); } catch { return null; }
  if (!out || typeof out !== 'object' || Array.isArray(out)) return null;
  const tokens = jsonTokens(s);
  if (!tokens.length || tokens[0].t !== '{') return null;
  let members = 0;
  let messageKeys = 0;
  let depth = 0;
  for (let k = 0; k < tokens.length; k++) {
    const tk = tokens[k];
    if (tk.t === '{' || tk.t === '[') { depth++; continue; }
    if (tk.t === '}' || tk.t === ']') { depth--; continue; }
    if (depth !== 1 || tk.t !== 'atom' || tk.v[0] !== '"' || tokens[k + 1]?.t !== ':') continue;
    members++;
    try { if (JSON.parse(tk.v) === 'message') messageKeys++; } catch { return null; }
  }
  return { members, messageKeys };
}
