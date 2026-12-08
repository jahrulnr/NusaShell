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
    const left = a.map((text, i) => ({ text, kind: 'same', line: i + 1 }));
    const right = b.map((text, i) => ({ text, kind: 'same', line: i + 1 }));
    while (left.length < right.length) left.push({ text: '', kind: 'pad', line: null });
    while (right.length < left.length) right.push({ text: '', kind: 'pad', line: null });
    return { left, right, compared: false };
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
  const removed = [];
  const added = [];
  const pad = () => ({ text: '', kind: 'pad', line: null });
  const flushChanges = () => {
    for (let k = 0, n = Math.max(removed.length, added.length); k < n; k++) {
      left.push(removed[k] || pad());
      right.push(added[k] || pad());
    }
    removed.length = 0;
    added.length = 0;
  };
  let i = 0;
  let j = 0;
  while (i < a.length && j < b.length) {
    if (a[i] === b[j]) {
      flushChanges();
      left.push({ text: a[i], kind: 'same', line: i + 1 });
      right.push({ text: b[j], kind: 'same', line: j + 1 });
      i++;
      j++;
    } else if (table[(i + 1) * width + j] >= table[i * width + j + 1]) {
      removed.push({ text: a[i], kind: 'del', line: i + 1 });
      i++;
    } else {
      added.push({ text: b[j], kind: 'add', line: j + 1 });
      j++;
    }
  }
  while (i < a.length) removed.push({ text: a[i], kind: 'del', line: ++i });
  while (j < b.length) added.push({ text: b[j], kind: 'add', line: ++j });
  flushChanges();
  return { left, right, compared: true };
}
