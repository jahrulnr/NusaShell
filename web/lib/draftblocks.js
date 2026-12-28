// draftBlocks answers what the composer draws behind the draft, in source
// order, or null when the draft holds no fenced block and no quote.
//   { kind: 'plain', text }
//   { kind: 'code', open: { mark, info }, body: string | null, close: string | null }
//   { kind: 'quote', lines: [{ mark, text }] }
//
// draftEdit answers the edit one keystroke makes at a block's edge, or null
// for the browser's own edit. inputType and data are the beforeinput event's.
// Both work on whole lines classified by lexUser — the same lexer the sent
// message renders with — so the drawn box always agrees with the bubble.
import { lexUser } from './usermark.js';
import hljs from '/vendor/highlight/highlight.min.mjs';

const MAYBE_BLOCK = /^ {0,3}(`{3}|~{3}|>)/m;
const FENCE_CHARS = /^(`+|~+)$/;
const LANG_NAME = /^[\w+#.-]+$/;
const BACKWARD_DELETE = /^delete(Content|Word|SoftLine|HardLine)Backward$/;
const QUOTE_MARK = /^ {0,3}> ?/;
// DRAFT_BLOCK_LIMIT caps the draft a block analysis will lex: lexing the
// whole draft on every keystroke would make typing lag.
export const DRAFT_BLOCK_LIMIT = 50000;

// analysisFor keeps the last analyze() result in one slot keyed by the
// text: the layer and the next keystroke read the same draft, so the
// second lex is free. The slot holds the quick-reject variant — null for
// a draft with no fence or quote marker — which both exports read the
// same way. Readers must not change what it returns.
let lastText = null;
let lastAnalysis = null;
const analysisFor = (text) => {
  if (text === lastText) return lastAnalysis;
  lastText = text;
  lastAnalysis = analyze(text);
  return lastAnalysis;
};

// analyze splits the draft into lines and classifies each by the top-level
// lexer token holding its first character. It returns null when the lexer
// fell back or its tokens do not reproduce the text exactly — the same
// refusal draftBlocks reports. Lines carry their block so draftEdit can
// answer the edge cases without re-lexing.
function analyze(text, quickReject = true) {
  if (typeof text !== 'string' || text.length > DRAFT_BLOCK_LIMIT) return null;
  if (quickReject && !MAYBE_BLOCK.test(text)) return null;
  const { tokens, fallback } = lexUser(text);
  if (fallback || tokens.map((t) => t.raw).join('') !== text) return null;

  const parts = text.split('\n');
  const lines = [];
  let off = 0;
  for (let i = 0; i < parts.length; i++) {
    lines.push({ i, start: off, end: off + parts[i].length, text: parts[i], kind: 'plain', role: null, block: null, mark: '' });
    off += parts[i].length + 1;
  }

  const blocks = [];

  // Walk tokens and lines together: a line belongs to the token holding the
  // character at its start. The phantom empty line a trailing newline leaves
  // has no character, so it belongs to no token — except after an unclosed
  // fence, where it is the body's last line (handled after the walk).
  let li = 0, tStart = 0;
  for (const tok of tokens) {
    const tEnd = tStart + tok.raw.length;
    while (li < lines.length && lines[li].start < tStart) li++;
    const mine = [];
    let j = li;
    while (j < lines.length && lines[j].start < tEnd) { mine.push(lines[j]); j++; }
    if (!mine.length) { tStart = tEnd; continue; }

    if (tok.type === 'code' && tok.codeBlockStyle !== 'indented') {
      const open = mine[0];
      const om = open.text.match(/^( {0,3})(`+|~+)(.*)$/);
      if (!om) { tStart = tEnd; li = j; continue; }
      const mark = om[1] + om[2];
      const info = om[3];
      const fenceChar = om[2][0], fenceLen = om[2].length;
      let close = null;
      const last = mine[mine.length - 1];
      const cm = last.text.match(/^ {0,3}(`+|~+)[ \t]*$/);
      if (cm && cm[1][0] === fenceChar && cm[1].length >= fenceLen && mine.length > 1) close = last;
      const body = mine.slice(1, close ? mine.length - 1 : mine.length);
      const block = { type: 'code', open, body, close, mark, info, fenceChar, fenceLen };
      open.kind = 'code'; open.role = 'open'; open.block = block;
      for (const l of body) { l.kind = 'code'; l.role = 'body'; l.block = block; }
      if (close) { close.kind = 'code'; close.role = 'close'; close.block = block; }
      blocks.push(block);
    } else if (tok.type === 'blockquote') {
      const block = { type: 'quote', lines: mine };
      for (const l of mine) {
        l.kind = 'quote'; l.role = 'quote'; l.block = block;
        l.mark = l.text.match(QUOTE_MARK)?.[0] ?? '';
      }
      blocks.push(block);
    }
    tStart = tEnd;
    li = j;
  }

  // The empty last line of a draft ending in a newline belongs to no token;
  // after an unclosed fence it is the body's last line instead.
  const last = lines[lines.length - 1];
  if (last && last.start === text.length && last.text === '' && lines.length > 1) {
    const prev = lines[lines.length - 2];
    if (prev && prev.kind === 'code' && prev.role !== 'close' && prev.block && !prev.block.close) {
      last.kind = 'code'; last.role = 'body'; last.block = prev.block;
      prev.block.body.push(last);
    }
  }

  return { text, lines, blocks };
}

const lineAt = (a, pos) => {
  let lo = 0, hi = a.lines.length - 1, ans = 0;
  while (lo <= hi) {
    const m = (lo + hi) >> 1;
    if (a.lines[m].start <= pos) { ans = m; lo = m + 1; } else hi = m - 1;
  }
  return a.lines[ans];
};

// The body's end is where a caret leaving the box lands: the last body
// line's end, or the opening line's when the box has no body.
const bodyEnd = (b) => (b.body.length ? b.body[b.body.length - 1].end : b.open.end);

// Unwrap takes a fenced block's opening and closing lines away and leaves
// the body as plain text, the caret at the body's start. When the body is
// empty and only the phantom last line follows the close, that line goes
// too, so "```\n\n```\n" unwraps to nothing at all.
function unwrapCode(a, text, b) {
  const openStart = b.open.start;
  if (!b.close) {
    const keep = a.lines.filter((l) => l !== b.open);
    return { text: keep.map((l) => l.text).join('\n'), start: openStart, end: openStart };
  }
  const bodyEmpty = b.body.every((l) => l.text === '');
  const tail = b.close.i + 1;
  const onlyPhantom = tail === a.lines.length - 1 && a.lines[tail].start === text.length && a.lines[tail].text === '';
  if (bodyEmpty && onlyPhantom) return { text: text.slice(0, openStart), start: openStart, end: openStart };
  // Lines, not bytes: the newline that ended the body's last line belonged
  // to the closing line's separation, so it goes with the close.
  const drop = new Set([b.open, b.close]);
  const nt = a.lines.filter((l) => !drop.has(l)).map((l) => l.text).join('\n');
  return { text: nt, start: openStart, end: openStart };
}

export function draftBlocks(text) {
  if (typeof text !== 'string' || text.length > DRAFT_BLOCK_LIMIT) return null;
  const a = analysisFor(text);
  if (!a) return null;
  const segs = [];
  const allLines = [];
  let hasBlock = false;
  let i = 0;
  const plainRun = [];
  const flushPlain = () => {
    if (!plainRun.length) return;
    const text = plainRun.map((l) => l.text).join('\n');
    segs.push({ kind: 'plain', text });
    for (const l of plainRun) allLines.push(l.text);
    plainRun.length = 0;
  };
  while (i < a.lines.length) {
    const l = a.lines[i];
    if (l.kind === 'plain') { plainRun.push(l); i++; continue; }
    flushPlain();
    hasBlock = true;
    const b = l.block;
    if (b.type === 'code') {
      segs.push({
        kind: 'code',
        open: { mark: b.mark, info: b.info },
        body: b.body.length ? b.body.map((x) => x.text).join('\n') : null,
        close: b.close ? b.close.text : null,
      });
      for (const x of [b.open, ...b.body, ...(b.close ? [b.close] : [])]) allLines.push(x.text);
      i = (b.close ?? b.body[b.body.length - 1] ?? b.open).i + 1;
    } else {
      segs.push({ kind: 'quote', lines: b.lines.map((x) => ({ mark: x.mark, text: x.text.slice(x.mark.length) })) });
      for (const x of b.lines) allLines.push(x.text);
      i = b.lines[b.lines.length - 1].i + 1;
    }
  }
  flushPlain();
  if (!hasBlock) return null;
  // The segments must rebuild the draft line for line; a mismatch means the
  // classification drifted from the source and nothing is drawn.
  if (allLines.join('\n') !== text) return null;
  return segs;
}

const stay = (text, pos) => ({ text, start: pos, end: pos });

// backwardRules answers delete*Backward at a block's edge. Anything it does
// not name is the browser's own edit (null).
function backwardRules(a, pos) {
  const text = a.text;
  const l = lineAt(a, pos);
  const col0 = pos === l.start;

  if (l.role === 'close') {
    // Anywhere in a closing fence line the caret drops to the body's end.
    return stay(text, bodyEnd(l.block));
  }
  if (l.role === 'open') {
    const b = l.block;
    if (col0) {
      // Column 0 of an opening fence: a non-empty line above lends its end.
      const prev = l.i > 0 ? a.lines[l.i - 1] : null;
      return prev && prev.text !== '' ? stay(text, prev.end) : null;
    }
    const markEnd = l.start + b.mark.length;
    if (pos > l.start && pos <= markEnd) return unwrapCode(a, text, b);
    return null;
  }
  if (l.role === 'body') {
    const b = l.block;
    if (col0 && l === b.body[0]) {
      // The body's start unwraps an unlabelled fence; a labelled one just
      // moves the caret back onto the opening line.
      if (b.info.trim() === '') return unwrapCode(a, text, b);
      return stay(text, b.open.end);
    }
    return null;
  }
  if (l.kind === 'quote' && l.mark && pos === l.start + l.mark.length) {
    // Right after a quote mark, Backspace takes the mark off the line.
    return { text: text.slice(0, l.start) + text.slice(l.start + l.mark.length), start: l.start, end: l.start };
  }
  // The start of the line after a closing fence is the last edge: a
  // non-empty line lends the body's end, an empty one is the browser's.
  const prev = l.i > 0 ? a.lines[l.i - 1] : null;
  if (col0 && prev && prev.role === 'close') {
    return l.text !== '' ? stay(text, bodyEnd(prev.block)) : null;
  }
  return null;
}

// forwardRules answers deleteContentForward at a block's edge: the zones it
// names do nothing at all (the edit is consumed, the text and caret stay).
function forwardRules(a, pos) {
  const text = a.text;
  const l = lineAt(a, pos);
  const next = l.i + 1 < a.lines.length ? a.lines[l.i + 1] : null;
  const nothing = stay(text, pos);

  // The end of a non-empty line right above an opening fence is a wall; an
  // empty one lets the browser join the lines.
  if (next && next.role === 'open' && pos === l.end) return l.text !== '' ? nothing : null;
  if (l.role === 'open') {
    const b = l.block;
    if (pos === l.end) return nothing;
    if (pos < l.start + b.mark.length) return nothing;
    return null;
  }
  if (l.role === 'body') {
    const b = l.block;
    if (l === b.body[b.body.length - 1] && pos === l.end) return nothing;
    return null;
  }
  if (l.role === 'close') {
    if (pos < l.end) return nothing;
    return null;
  }
  return null;
}

// breakRules answers Enter (insertLineBreak, or insertText/insertParagraph
// carrying a newline) at a block's edge.
function breakRules(a, pos) {
  const text = a.text;
  const l = lineAt(a, pos);

  if (l.role === 'close') {
    // The break goes below the box: onto the empty line already there when
    // one follows, else onto a fresh one.
    const hasNL = l.end < text.length;
    const nextStart = l.end + 1;
    const nextLine = hasNL && nextStart <= text.length ? lineAt(a, nextStart) : null;
    if (nextLine && nextLine.text === '') return stay(text, nextStart);
    return { text: text.slice(0, l.end) + '\n' + text.slice(l.end), start: l.end + 1, end: l.end + 1 };
  }
  if (l.role === 'open' && pos === l.end) {
    const b = l.block;
    // An empty single-line body takes the caret instead of a new line.
    if (b.body.length === 1 && b.body[0].text === '') return stay(text, b.body[0].start);
    return null;
  }
  if (l.role === 'body') {
    const b = l.block;
    // A lone language name on the body line moves up to label the box.
    if (b.close && b.info.trim() === '' && b.body.length === 1 && l === b.body[0]
      && pos === l.end && LANG_NAME.test(l.text) && hljs.getLanguage(l.text)) {
      const openText = b.mark + l.text;
      return {
        text: text.slice(0, b.open.start) + openText + text.slice(b.open.end, l.start) + text.slice(l.end),
        start: b.open.start + openText.length + 1, end: b.open.start + openText.length + 1,
      };
    }
    return null;
  }
  if (l.kind === 'quote' && l.mark && pos >= l.start + l.mark.length) {
    const rest = l.text.slice(l.mark.length);
    if (rest === '' && pos === l.end) {
      // Enter on an empty quote line ends the quote: the mark goes, and a
      // quote line above keeps one blank line between.
      const prev = l.i > 0 ? a.lines[l.i - 1] : null;
      const delStart = l.start, delEnd = l.start + l.mark.length;
      if (prev && prev.block === l.block) {
        return { text: text.slice(0, delStart) + '\n' + text.slice(delEnd), start: delStart + 1, end: delStart + 1 };
      }
      return { text: text.slice(0, delStart) + text.slice(delEnd), start: delStart, end: delStart };
    }
    // Enter on a quote line continues it with the same indent and "> ".
    const indent = l.text.match(/^ */)[0];
    const cont = indent + '> ';
    return { text: text.slice(0, pos) + '\n' + cont + text.slice(pos), start: pos + 1 + cont.length, end: pos + 1 + cont.length };
  }
  return null;
}

// textRules answers insertText of ordinary data: a closing fence typed on a
// body line whose tail is blank is dropped (the caret leaves the box), text
// inside a closing fence line lands below the box, and text before the end
// of an opening fence's ticks lands right after them.
function textRules(a, pos, data) {
  const text = a.text;
  const l = lineAt(a, pos);

  if (l.kind === 'plain' && pos === l.end && typeof data === 'string' && FENCE_CHARS.test(data)) {
    const m = l.text.match(/^ {0,3}(`{1,2}|~{1,2})$/);
    if (m && m[1][0] === data[0] && m[1].length + data.length >= 3) {
      const indent = l.text.slice(0, l.text.length - m[1].length);
      const fence = indent + m[1] + data;
      const rest = text.slice(l.end + (text[l.end] === '\n' ? 1 : 0));
      const caret = l.start + fence.length + 1;
      const out = { text: text.slice(0, l.start) + fence + '\n\n' + fence + '\n' + rest, start: caret, end: caret };
      // The auto-close only stands when it really makes a top-level code
      // box: the same keystroke inside a list stays the browser's edit.
      const na = analysisFor(out.text);
      if (!na) return null;
      const cl = lineAt(na, caret);
      const above = cl.i > 0 ? na.lines[cl.i - 1] : null;
      if (cl.role !== 'body' || !above || above.role !== 'open' || above.block !== cl.block || !above.block.close) return null;
      return out;
    }
    return null;
  }

  if (l.role === 'body') {
    const b = l.block;
    // A closing fence typed on a body line over only blank lines is dropped:
    // the caret leaves the box. A lone body line empties instead of going,
    // so the box keeps its shape.
    if (pos === l.end && b.close && typeof data === 'string' && FENCE_CHARS.test(data)) {
      const prospective = l.text + data;
      const pm = prospective.match(/^ {0,3}(`+|~+)\s*$/);
      const tailBlank = b.body.slice(b.body.indexOf(l) + 1).every((x) => x.text.trim() === '');
      if (pm && pm[1][0] === b.fenceChar && pm[1].length >= b.fenceLen && tailBlank) {
        // The caret leaves the box onto the line after the close; when the
        // close is the last line, that line is created.
        const shift = b.body.length === 1 ? l.end - l.start : l.end + (text[l.end] === '\n' ? 1 : 0) - l.start;
        const next = b.body.length === 1 ? text.slice(l.end) : text.slice(l.end + (text[l.end] === '\n' ? 1 : 0));
        let nt = text.slice(0, l.start) + next;
        const caret = b.close.end + 1 - shift;
        if (text[b.close.end] !== '\n') { nt += '\n'; }
        return { text: nt, start: caret, end: caret };
      }
    }
    return null;
  }

  if (l.role === 'close') {
    // Text typed on a closing fence line goes below the box: into the empty
    // line already there when one follows, else onto a fresh one.
    const hasNL = l.end < text.length;
    const nextStart = l.end + 1;
    const nextLine = hasNL && nextStart <= text.length ? lineAt(a, nextStart) : null;
    if (nextLine && nextLine.text === '') {
      return { text: text.slice(0, nextStart) + data + text.slice(nextStart), start: nextStart + data.length, end: nextStart + data.length };
    }
    return { text: text.slice(0, l.end) + '\n' + data + text.slice(l.end), start: l.end + 1 + data.length, end: l.end + 1 + data.length };
  }

  if (l.role === 'open' && pos < l.start + l.block.mark.length) {
    // Before the end of the opening ticks the text lands right after them.
    const at = l.start + l.block.mark.length;
    return { text: text.slice(0, at) + data + text.slice(at), start: at + data.length, end: at + data.length };
  }
  return null;
}

// completesFence reports whether this input is a backtick or tilde run
// that would close a fence opener at the caret's line end — the one
// edit a block-less draft can turn into a box, and the only reason
// draftEdit lexes a draft MAYBE_BLOCK rejects.
const completesFence = (text, pos, inputType, data) => {
  if (inputType !== 'insertText' && inputType !== 'insertParagraph') return false;
  if (typeof data !== 'string' || !/^(`+|~+)$/.test(data)) return false;
  const ls = text.lastIndexOf('\n', pos - 1) + 1;
  const nl = text.indexOf('\n', pos);
  const le = nl === -1 ? text.length : nl;
  if (pos !== le) return false;
  const m = text.slice(ls, le).match(/^ {0,3}(`{1,2}|~{1,2})$/);
  return !!m && m[1][0] === data[0] && m[1].length + data.length >= 3;
};

export function draftEdit(text, start, end, inputType, data) {
  if (start !== end || typeof text !== 'string' || text.length > DRAFT_BLOCK_LIMIT) return null;
  let a = analysisFor(text);
  if (!a) {
    // The quick reject already kept the lex off ordinary drafts; the one
    // exception is the keystroke that opens the first box.
    if (!completesFence(text, start, inputType, data)) return null;
    a = analyze(text, false);
    if (!a) return null;
  }
  if (BACKWARD_DELETE.test(inputType)) return backwardRules(a, start);
  if (inputType === 'deleteContentForward') return forwardRules(a, start);
  const isBreak = inputType === 'insertLineBreak' || inputType === 'insertParagraph'
    || (inputType === 'insertText' && data === '\n');
  if (isBreak) return breakRules(a, start);
  const isText = (inputType === 'insertText' || inputType === 'insertParagraph') && typeof data === 'string' && data !== '' && data !== '\n';
  if (isText) return textRules(a, start, data);
  return null;
}
