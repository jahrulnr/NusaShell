// csv.js parses delimited text (CSV, TSV) per RFC 4180: records end at
// CRLF or LF (a lone CR ends one too), fields may be quoted with ", a ""
// inside quotes is a literal quote, and quoted fields may span lines.
// A quote only opens a quoted field at the field's first character —
// anywhere else it is literal text, the way spreadsheet apps read it.
// parseDelimited answers every record as an array of field strings; a
// file ending in a newline does not grow a phantom empty record, while
// a blank line inside is a record of one empty field. delimiter picks
// the separator: ',' for CSV, '\t' for TSV.

export function delimiterFor(name) {
  return /\.tsv$/i.test(name || '') ? '\t' : ',';
}

export function parseDelimited(text, delim = ',') {
  const src = String(text ?? '');
  const n = src.length;
  const rows = [];
  let row = [];
  let seg = 0;          // start of the pending unquoted slice
  let parts = null;     // quoted-field accumulator; null means a plain slice
  let mode = 0;         // 0 unquoted, 1 inside quotes, 2 after the closing quote
  let fresh = true;     // at a field's first character (a quote may open here)

  const endField = () => {
    if (parts === null) row.push(src.slice(seg, i));
    else { parts.push(src.slice(seg, i)); row.push(parts.join('')); parts = null; }
    mode = 0;
    fresh = true;
  };
  const endRow = () => { endField(); rows.push(row); row = []; };

  let i = 0;
  while (i < n) {
    const c = src.charCodeAt(i);
    if (mode === 1) {
      if (c === 34) { // "
        if (src.charCodeAt(i + 1) === 34) {
          parts.push(src.slice(seg, i), '"');
          i += 2;
          seg = i;
          continue;
        }
        parts.push(src.slice(seg, i));
        mode = 2;
        i++;
        seg = i;
        continue;
      }
      i++;
      continue;
    }
    if (src[i] === delim) {
      endField();
      i++;
      seg = i;
      continue;
    }
    if (c === 10 || c === 13) { // \n or \r — CRLF counts once
      endRow();
      i += c === 13 && src.charCodeAt(i + 1) === 10 ? 2 : 1;
      seg = i;
      continue;
    }
    if (c === 34 && mode === 0 && fresh && parts === null) {
      mode = 1;
      parts = [];
      fresh = false;
      i++;
      seg = i;
      continue;
    }
    fresh = false;
    i++;
  }
  // A file that does not end in a newline still owns its last record —
  // but only when something is actually pending.
  if (parts !== null || seg < n || row.length > 0) {
    endField();
    rows.push(row);
  }
  return rows;
}

// columnIsNumeric answers whether every non-empty cell of the column
// reads as a number, so sorting can order it numerically.
export function columnIsNumeric(rows, col) {
  let saw = false;
  for (let r = 1; r < rows.length; r++) {
    const v = rows[r][col];
    if (v == null || v.trim() === '') continue;
    saw = true;
    if (!Number.isFinite(Number(v))) return false;
  }
  return saw;
}

// compareCells orders two cells: numbers numerically when both parse,
// otherwise by code point — deterministic and locale-free.
export function compareCells(a, b) {
  const na = Number(a);
  const nb = Number(b);
  if (a !== '' && b !== '' && Number.isFinite(na) && Number.isFinite(nb)) {
    return na - nb;
  }
  return a < b ? -1 : a > b ? 1 : 0;
}
