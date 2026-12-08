// diffSides lines two texts up so a two-panel diff can mark what changed,
// with no diff library: the longest common subsequence of lines, one guard
// for text too large to compare, and plain rows when it gives up.
//
// left rows are { text, kind: 'same'|'del' }; right rows are
// { text, kind: 'same'|'add' }. compared is false when the pair was too big
// to line up, and then every row is 'same' — the panes still show the text,
// just without highlights.

// diffMaxLines and diffMaxPairs bound the comparison: a file past either is
// shown as text, never compared line by line in the browser.
export const diffMaxLines = 2000;
const diffMaxPairs = 4_000_000;

// lines splits text into lines, ignoring one trailing newline.
export function lines(text) {
  if (!text) return [];
  const body = text.endsWith('\n') ? text.slice(0, -1) : text;
  return body.split('\n');
}

export function diffSides(before, after, max = diffMaxLines) {
  const a = lines(before);
  const b = lines(after);
  if (a.length > max || b.length > max || a.length * b.length > diffMaxPairs) {
    return { left: a.map((text) => ({ text, kind: 'same' })), right: b.map((text) => ({ text, kind: 'same' })), compared: false };
  }
  // table[i][j] is the LCS length of a[i:] against b[j:].
  const width = b.length + 1;
  const table = new Uint32Array((a.length + 1) * width);
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) {
      table[i * width + j] = a[i] === b[j]
        ? table[(i + 1) * width + j + 1] + 1
        : Math.max(table[(i + 1) * width + j], table[i * width + j + 1]);
    }
  }
  const left = [];
  const right = [];
  let i = 0;
  let j = 0;
  while (i < a.length && j < b.length) {
    if (a[i] === b[j]) {
      left.push({ text: a[i], kind: 'same' });
      right.push({ text: b[j], kind: 'same' });
      i++;
      j++;
    } else if (table[(i + 1) * width + j] >= table[i * width + j + 1]) {
      left.push({ text: a[i], kind: 'del' });
      i++;
    } else {
      right.push({ text: b[j], kind: 'add' });
      j++;
    }
  }
  while (i < a.length) left.push({ text: a[i++], kind: 'del' });
  while (j < b.length) right.push({ text: b[j++], kind: 'add' });
  return { left, right, compared: true };
}
