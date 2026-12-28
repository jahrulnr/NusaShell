// Icons: every name the app writes must resolve, dot glyphs must be solid
// circles, strokes never go below one screen pixel, and no stroke path may
// collapse to zero-length segments.
import './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { Icon, iconSVG, hasIcon } from '../components/icons.js';

const web = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const FILES = [
  path.join(web, 'app.js'),
  ...readdirSync(path.join(web, 'components')).filter((f) => f.endsWith('.js')).map((f) => path.join(web, 'components', f)),
  ...readdirSync(path.join(web, 'lib')).filter((f) => f.endsWith('.js')).map((f) => path.join(web, 'lib', f)),
];

const lineOf = (src, idx) => src.slice(0, idx).split('\n').length;

// stripComparisons removes 'x' === y and y === 'x' forms so a string that is
// only compared is not collected as a name.
const stripComparisons = (expr) => expr
  .replace(/(!==|===|==|!=)\s*('(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*")/g, '$1 ')
  .replace(/('(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*")\s*(!==|===|==|!=)/g, '$1 ');

const stringsIn = (expr) => {
  const out = [];
  const re = /'((?:[^'\\]|\\.)*)'|"((?:[^"\\]|\\.)*)"/g;
  let m;
  while ((m = re.exec(stripComparisons(expr)))) out.push(m[1] ?? m[2]);
  return out;
};

// exprEnd finds the closing brace of a ${...} expression, counting nesting.
const exprEnd = (src, open) => {
  let depth = 0;
  for (let i = open; i < src.length; i++) {
    const c = src[i];
    if (c === '{') depth++;
    else if (c === '}') { depth--; if (depth === 0) return i; }
    else if (c === "'" || c === '"' || c === '`') {
      const q = c; i++;
      while (i < src.length && src[i] !== q) { if (src[i] === '\\') i++; i++; }
    }
  }
  return -1;
};

// collectConst pulls the icon names out of one named const's object or
// array literal: object values (first element when the value is an array,
// e.g. RECEIPT's ['check', 'Delivered', …]) or array items.
function collectConst(src, name) {
  const start = src.search(new RegExp(`\\b(?:const|let|var)\\s+${name}\\s*=`));
  if (start < 0) return [];
  const eq = src.indexOf('=', start);
  const open = src.slice(eq).search(/[{[]/);
  if (open < 0) return [];
  const bodyStart = eq + open;
  const openCh = src[bodyStart];
  const closeCh = openCh === '{' ? '}' : ']';
  let depth = 0, end = -1;
  for (let i = bodyStart; i < src.length; i++) {
    const c = src[i];
    if (c === "'" || c === '"' || c === '`') {
      const q = c; i++;
      while (i < src.length && src[i] !== q) { if (src[i] === '\\') i++; i++; }
      continue;
    }
    if (c === openCh) depth++;
    else if (c === closeCh) { depth--; if (depth === 0) { end = i; break; } }
  }
  if (end < 0) return [];
  const body = src.slice(bodyStart, end + 1);
  const base = lineOf(src, bodyStart);
  const out = [];
  if (openCh === '[') {
    const re = /'((?:[^'\\]|\\.)*)'|"((?:[^"\\]|\\.)*)"/g;
    let m;
    while ((m = re.exec(body))) out.push({ name: m[1] ?? m[2], line: base + body.slice(0, m.index).split('\n').length - 1 });
    return out;
  }
  // object: values after ':' — a [ ... ] value contributes its first string
  const re = /:\s*(\[[^\]]*\]|'(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*")/g;
  let m;
  while ((m = re.exec(body))) {
    const v = m[1];
    const inner = v.startsWith('[') ? /'(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*"/.exec(v) : null;
    const lit = inner ? inner[0].slice(1, -1) : v.slice(1, -1);
    out.push({ name: lit, line: base + body.slice(0, m.index).split('\n').length - 1 });
  }
  return out;
}

function collectFileIcon(src) {
  const fn = src.search(/\bfunction\s+fileIcon\s*\(/);
  if (fn < 0) return [];
  const body = src.slice(fn, src.indexOf('\n}', fn) + 2);
  const base = lineOf(src, fn);
  const out = [];
  const re = /return\s+'((?:[^'\\]|\\.)*)'|return\s+"((?:[^"\\]|\\.)*)"/g;
  let m;
  while ((m = re.exec(body))) {
    out.push({ name: m[1] ?? m[2], line: base + body.slice(0, m.index).split('\n').length - 1 });
  }
  return out;
}

function collectIcons() {
  const found = [];
  const push = (name, file, idx) => {
    if (name) found.push({ name, file, line: lineOf(readFileSync(file, 'utf8'), idx) });
  };
  for (const file of FILES) {
    const src = readFileSync(file, 'utf8');
    const patterns = [
      /<\$\{Icon\}\s+name="([^"]+)"/g,
      /<\$\{Icon\}\s+name='([^']+)'/g,
      /\bicon="([a-zA-Z]+)"/g,
      /\bicon='([a-zA-Z]+)'/g,
      /\bicon:\s*'([a-zA-Z]+)'/g,
      /\bicon:\s*"([a-zA-Z]+)"/g,
      /\biconSVG\(\s*'([a-zA-Z]+)'/g,
      /\biconSVG\(\s*"([a-zA-Z]+)"/g,
    ];
    for (const re of patterns) {
      let m;
      while ((m = re.exec(src))) push(m[1], file, m.index);
    }
    // name=${...} / icon=${...}: the string literals inside the expression
    const dyn = /\b(?:name|icon)=\$\{/g;
    let m;
    while ((m = dyn.exec(src))) {
      const end = exprEnd(src, m.index + m[0].length - 1);
      if (end < 0) continue;
      const expr = src.slice(m.index + m[0].length, end);
      for (const s of stringsIn(expr)) push(s, file, m.index);
    }
    for (const c of collectFileIcon(src)) found.push({ name: c.name, file, line: c.line });
    for (const cname of ['KIND_ICON', 'CHIP_ICON', 'ICON_BY_ID', 'RECEIPT', 'PLAN_MARK', 'SOURCE_ICON', 'PERSONA_ICONS']) {
      for (const c of collectConst(src, cname)) found.push({ name: c.name, file, line: c.line });
    }
  }
  return found;
}

test('every icon name the app writes resolves through hasIcon', () => {
  const missing = [];
  const seen = new Set();
  for (const { name, file, line } of collectIcons()) {
    const key = `${name}@${file}:${line}`;
    if (seen.has(key)) continue;
    seen.add(key);
    if (!hasIcon(name)) missing.push(`${name} — ${path.relative(web, file)}:${line}`);
  }
  assert.deepEqual(missing, [], `unknown icon names:\n${missing.join('\n')}`);
});

test('more renders as filled circles in Icon and iconSVG', () => {
  const vnode = Icon({ name: 'more', size: 12 });
  const circles = [];
  let svgFill = null;
  const walk = (v) => {
    if (!v || typeof v !== 'object') return;
    if (v.type === 'svg') svgFill = v.props.fill;
    if (v.type === 'circle') circles.push(v.props);
    for (const c of [].concat(v.children || v.props?.children || [])) walk(c);
  };
  walk(vnode);
  assert.equal(circles.length, 3, `more Icon circles`);
  assert.equal(svgFill, 'currentColor', `more Icon svg fill`);
  const svg = iconSVG('more', 12);
  assert.equal((svg.match(/<circle/g) || []).length, 3, `more iconSVG circles`);
  assert.ok(svg.includes('fill="currentColor"'), `more iconSVG fill`);
  assert.ok(!svg.includes('<path'), `more iconSVG has no stroke path`);
});

test('stroke width never goes below one screen pixel', () => {
  const want = { 11: 24 / 11, 12: 2, 14: 1.75, 24: 1.75 };
  for (const [size, w] of Object.entries(want)) {
    const vnode = Icon({ name: 'check', size: Number(size) });
    assert.equal(vnode.props['stroke-width'], w, `Icon check @${size}`);
    assert.ok(iconSVG('check', Number(size)).includes(`stroke-width="${w}"`), `iconSVG check @${size}`);
  }
  // a caller's wider stroke still wins over the floor
  assert.equal(Icon({ name: 'check', size: 24, stroke: 3 }).props['stroke-width'], 3);
});

// zeroLength reports whether a path's drawing segments all collapse: every
// L/H/V/C/S/Q/T/A endpoint lands on its start, or the path draws nothing.
function pathIsDegenerate(d) {
  const tokens = d.match(/[MLHVCSQTAZmlhvcsqtaz]|-?\d*\.?\d+(?:e-?\d+)?/gi) || [];
  let i = 0, cx = 0, cy = 0, sx = 0, sy = 0, drew = false, degenerate = true;
  const num = () => parseFloat(tokens[i++]);
  while (i < tokens.length) {
    const cmd = tokens[i++];
    if (!/[a-zA-Z]/.test(cmd)) { i--; break; }
    const rel = cmd === cmd.toLowerCase();
    const C = cmd.toUpperCase();
    const pt = (x, y) => rel ? [cx + x, cy + y] : [x, y];
    if (C === 'M') {
      const [nx, ny] = pt(num(), num()); cx = sx = nx; cy = sy = ny;
      // implicit linetos after the first pair
      while (i < tokens.length && /[+\-\d.]/.test(tokens[i])) {
        const [lx, ly] = pt(num(), num());
        if (Math.hypot(lx - cx, ly - cy) > 0) { drew = true; degenerate = false; }
        cx = lx; cy = ly;
      }
    } else if (C === 'Z') {
      if (Math.hypot(cx - sx, cy - sy) > 0) { drew = true; degenerate = false; }
      cx = sx; cy = sy;
    } else if (C === 'H') {
      const nx = rel ? cx + num() : num();
      if (Math.abs(nx - cx) > 0) { drew = true; degenerate = false; }
      cx = nx;
    } else if (C === 'V') {
      const ny = rel ? cy + num() : num();
      if (Math.abs(ny - cy) > 0) { drew = true; degenerate = false; }
      cy = ny;
    } else if (C === 'L' || C === 'T') {
      const [nx, ny] = pt(num(), num());
      if (Math.hypot(nx - cx, ny - cy) > 0) { drew = true; degenerate = false; }
      cx = nx; cy = ny;
    } else if (C === 'C') {
      pt(num(), num()); pt(num(), num());
      const [nx, ny] = pt(num(), num());
      if (Math.hypot(nx - cx, ny - cy) > 0) { drew = true; degenerate = false; }
      cx = nx; cy = ny;
    } else if (C === 'S' || C === 'Q') {
      pt(num(), num());
      const [nx, ny] = pt(num(), num());
      if (Math.hypot(nx - cx, ny - cy) > 0) { drew = true; degenerate = false; }
      cx = nx; cy = ny;
    } else if (C === 'A') {
      num(); num(); num(); num(); num();
      const [nx, ny] = pt(num(), num());
      if (Math.hypot(nx - cx, ny - cy) > 0) { drew = true; degenerate = false; }
      cx = nx; cy = ny;
    }
  }
  return !drew || degenerate;
}

test('no stroke path in P consists only of zero-length segments', async () => {
  const src = readFileSync(path.join(web, 'components', 'icons.js'), 'utf8');
  const pStart = src.indexOf('const P = {');
  const pEnd = src.indexOf('};', pStart);
  const body = src.slice(pStart, pEnd);
  const bad = [];
  const re = /(\w+):\s*'([^']+)'/g;
  let m;
  while ((m = re.exec(body))) {
    if (pathIsDegenerate(m[2])) bad.push(`${m[1]}: ${m[2]}`);
  }
  assert.deepEqual(bad, [], `degenerate paths:\n${bad.join('\n')}`);
});
