// CSS custom-property checker: a use of var(--x) or the Tailwind v4 shorthand
// utility-(--x) in own code must resolve to a definition somewhere — in the
// app's own CSS/style blocks/JS style objects, or in the vendored libraries
// (tailwind's theme, slim-select, xterm). An undefined variable means an agent
// hallucinated a token, and the failure names every file:line.
//
// The collector is a local function because both tests use it — the real scan
// and the fixture scan. That is its reuse reason.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');

// collectCssVars takes { path, text, vendor } entries and returns uses
// (name → [{ path, line }]) and defs (name set). Vendor entries contribute
// definitions only. Paths in the use records are whatever the caller passed —
// the scan passes web-relative paths so failures read components/x.js:123.
function collectCssVars(entries) {
  const uses = new Map();
  const defs = new Set();
  const lineOf = (text, idx) => {
    let line = 1;
    for (let i = 0; i < idx; i++) if (text.charCodeAt(i) === 10) line++;
    return line;
  };
  const usePatterns = [
    /\bvar\(\s*(--[\w-]+)/g,                    // var(--x) in CSS, styles, template strings
    /[\w]-\((--[\w-]+)\)/g,                     // tailwind v4 shorthand: bg-(--x), max-h-(--x)
  ];
  const defPatterns = [
    /(--[\w-]+)\s*:/g,                          // --x: in css/style blocks, '--x': js keys, [--x:v]
    /\bsetProperty\(\s*['"](--[\w-]+)['"]/g,    // el.style.setProperty('--x', v)
  ];
  for (const entry of entries) {
    for (const re of defPatterns) {
      for (const m of entry.text.matchAll(re)) defs.add(m[1]);
    }
    if (entry.vendor) continue;
    for (const re of usePatterns) {
      for (const m of entry.text.matchAll(re)) {
        const list = uses.get(m[1]) || [];
        list.push({ path: entry.path, line: lineOf(entry.text, m.index) });
        uses.set(m[1], list);
      }
    }
  }
  return { uses, defs };
}

function scanFiles() {
  const entries = [];
  const add = (abs, vendor) => {
    entries.push({
      path: path.relative(webRoot, abs),
      text: fs.readFileSync(abs, 'utf8'),
      vendor,
    });
  };
  for (const rel of ['app.js', 'index.html']) add(path.join(webRoot, rel), false);
  for (const pattern of ['lib/**/*.js', 'components/**/*.js', 'styles/**/*.css']) {
    for (const abs of fs.globSync(path.join(webRoot, pattern))) add(abs, false);
  }
  for (const abs of fs.globSync(path.join(webRoot, 'vendor/**/*.{css,js}'))) add(abs, true);
  return entries;
}

test('every CSS variable used in the web UI is defined', () => {
  const { uses, defs } = collectCssVars(scanFiles());
  const offenders = [];
  for (const [name, sites] of uses) {
    if (defs.has(name)) continue;
    for (const site of sites) offenders.push(`${site.path}:${site.line} ${name}`);
  }
  offenders.sort();
  assert.ok(offenders.length === 0, [
    'CSS variable used but never defined — define it or use an existing token',
    ...offenders,
  ].join('\n'));
});

test('the checker reports undefined variables in a fixture', () => {
  const fixture = [
    {
      path: 'components/fake.js',
      vendor: false,
      text: [
        `const a = html\`<div class="bg-(--nope) text-fg">\`;`,
        `const b = html\`<p style="color: var(--also-nope)">\`;`,
        `const c = html\`<span style="color: var(--ok)">\`;`,
        `const d = '--ok:';`,
      ].join('\n'),
    },
  ];
  const { uses, defs } = collectCssVars(fixture);
  assert.ok(defs.has('--ok'), 'fixture defined --ok');
  const reported = [...uses.keys()].filter((name) => !defs.has(name)).sort();
  assert.deepEqual(reported, ['--also-nope', '--nope']);
});
