// Markdown editing as pure text transforms. Each takes the source and the
// selection ([start, end) offsets into it) and answers the new source and the
// selection to restore, so the toolbar, its shortcuts, and the tests share one
// rule and the stored text stays plain markdown.

// wrap surrounds the selection with a marker pair — **bold**, _italic_,
// `code`. Wrapping a selection that already carries the pair unwraps it, so
// the same button toggles. An empty selection inserts the pair around a
// placeholder and selects the placeholder.
export function wrap(text, start, end, before, after = before, placeholder = 'text') {
  const sel = text.slice(start, end);
  if (sel.startsWith(before) && sel.endsWith(after) && sel.length >= before.length + after.length) {
    const inner = sel.slice(before.length, sel.length - after.length);
    return { text: text.slice(0, start) + inner + text.slice(end), start, end: start + inner.length };
  }
  if (text.slice(start - before.length, start) === before && text.slice(end, end + after.length) === after) {
    return { text: text.slice(0, start - before.length) + sel + text.slice(end + after.length), start: start - before.length, end: end - before.length };
  }
  const inner = sel || placeholder;
  return {
    text: text.slice(0, start) + before + inner + after + text.slice(end),
    start: start + before.length,
    end: start + before.length + inner.length,
  };
}

// lineRange widens a selection to the whole lines it touches.
function lineRange(text, start, end) {
  const from = text.lastIndexOf('\n', start - 1) + 1;
  let to = text.indexOf('\n', end > start && text[end - 1] === '\n' ? end - 1 : end);
  if (to < 0) to = text.length;
  return [from, to];
}

const PREFIX = {
  heading: () => '## ',
  bullet: () => '- ',
  number: (i) => `${i + 1}. `,
  check: () => '- [ ] ',
  quote: () => '> ',
};
const PREFIX_RE = {
  heading: /^#{1,6} /,
  bullet: /^[-*+] (?!\[[ xX]\] )/,
  number: /^\d+[.)] /,
  check: /^[-*+] \[[ xX]\] /,
  quote: /^> ?/,
};

// prefix toggles a line marker (heading, bullet, numbered, checklist, quote)
// on every line the selection touches. When every non-blank line already
// carries it, it comes off; otherwise each line takes it — replacing another
// list marker rather than stacking one on top.
export function prefix(text, start, end, kind) {
  const [from, to] = lineRange(text, start, end);
  const lines = text.slice(from, to).split('\n');
  const re = PREFIX_RE[kind];
  const filled = lines.filter((l) => l.trim());
  const off = filled.length > 0 && filled.every((l) => re.test(l));
  let n = 0;
  const out = lines.map((l) => {
    if (off) return l.replace(re, '');
    if (!l.trim() && lines.length > 1) return l;
    const bare = l.replace(PREFIX_RE.check, '').replace(PREFIX_RE.bullet, '').replace(PREFIX_RE.number, '').replace(kind === 'heading' ? PREFIX_RE.heading : /^$/, '');
    return PREFIX[kind](n++) + bare;
  }).join('\n');
  const next = text.slice(0, from) + out + text.slice(to);
  return { text: next, start: from, end: from + out.length };
}

// fence puts the selection in a fenced code block on lines of its own; an
// empty selection opens an empty block with the caret inside.
export function fence(text, start, end) {
  const sel = text.slice(start, end);
  const lead = start > 0 && text[start - 1] !== '\n' ? '\n' : '';
  const trail = end < text.length && text[end] !== '\n' ? '\n' : '';
  const body = sel.replace(/\n$/, '');
  const block = lead + '```\n' + body + '\n```' + trail;
  const caret = start + lead.length + 4;
  return { text: text.slice(0, start) + block + text.slice(end), start: caret, end: caret + body.length };
}

// link turns the selection into [selection](url) and selects the url
// placeholder; a selection that already looks like a URL becomes the target
// with a text placeholder selected instead.
export function link(text, start, end) {
  const sel = text.slice(start, end);
  if (/^https?:\/\/\S+$/.test(sel)) {
    const out = `[link](${sel})`;
    return { text: text.slice(0, start) + out + text.slice(end), start: start + 1, end: start + 5 };
  }
  const label = sel || 'link';
  const out = `[${label}](url)`;
  const urlAt = start + label.length + 3;
  return { text: text.slice(0, start) + out + text.slice(end), start: urlAt, end: urlAt + 3 };
}

// ACTIONS names each toolbar action once: its icon, label, shortcut, and the
// transform it runs. The editor renders the bar from this list.
export const ACTIONS = [
  { id: 'bold', icon: 'bold', label: 'Bold', key: 'b', run: (t, s, e) => wrap(t, s, e, '**', '**', 'bold') },
  { id: 'italic', icon: 'italic', label: 'Italic', key: 'i', run: (t, s, e) => wrap(t, s, e, '_', '_', 'italic') },
  { id: 'heading', icon: 'heading', label: 'Heading', run: (t, s, e) => prefix(t, s, e, 'heading') },
  { id: 'bullet', icon: 'listBullet', label: 'Bulleted list', run: (t, s, e) => prefix(t, s, e, 'bullet') },
  { id: 'number', icon: 'listNumber', label: 'Numbered list', run: (t, s, e) => prefix(t, s, e, 'number') },
  { id: 'check', icon: 'listCheck', label: 'Checklist', run: (t, s, e) => prefix(t, s, e, 'check') },
  { id: 'quote', icon: 'quote', label: 'Quote', run: (t, s, e) => prefix(t, s, e, 'quote') },
  { id: 'code', icon: 'code', label: 'Inline code', key: 'e', run: (t, s, e) => wrap(t, s, e, '`', '`', 'code') },
  { id: 'fence', icon: 'codeBlock', label: 'Code block', run: (t, s, e) => fence(t, s, e) },
  { id: 'link', icon: 'link', label: 'Link', key: 'k', run: (t, s, e) => link(t, s, e) },
];

// continueList answers the edit Enter makes inside a list: the next line
// takes the same marker (numbers count up, checkboxes come back unchecked),
// and Enter on an empty item ends the list instead. null means a plain
// newline.
export function continueList(text, start, end) {
  if (start !== end) return null;
  const from = text.lastIndexOf('\n', start - 1) + 1;
  const line = text.slice(from, start);
  const m = /^(\s*)([-*+] \[[ xX]\] |[-*+] |(\d+)([.)]) |> )/.exec(line);
  if (!m) return null;
  if (line.trim() === m[2].trim()) {
    return { text: text.slice(0, from) + text.slice(start), start: from, end: from };
  }
  let marker = m[2];
  if (m[3]) marker = `${Number(m[3]) + 1}${m[4]} `;
  else if (/\[[ xX]\]/.test(marker)) marker = marker.replace(/\[[ xX]\]/, '[ ]');
  const ins = '\n' + m[1] + marker;
  return { text: text.slice(0, start) + ins + text.slice(end), start: start + ins.length, end: start + ins.length };
}
