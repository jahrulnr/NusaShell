// Type-scale guard: every text size in the web client is one of the six
// steps defined in index.html's @theme (mapped to --type-* in
// styles/app.css). Arbitrary pixel/rem/em classes and Tailwind's own
// text-2xl..text-9xl are off the scale and render nothing or the wrong
// size, so this scan fails on any of them.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');

// The class-bearing sources the scale governs. index.html carries only the
// @theme tokens; tests/ and vendor/ are out of scope.
function classSources() {
  const files = [path.join(webRoot, 'app.js')];
  for (const pattern of ['components/**/*.js', 'lib/**/*.js']) {
    files.push(...fs.globSync(path.join(webRoot, pattern)));
  }
  return files.map((abs) => ({
    path: path.relative(webRoot, abs),
    text: fs.readFileSync(abs, 'utf8'),
  }));
}

const lineOf = (text, idx) => {
  let line = 1;
  for (let i = 0; i < idx; i++) if (text.charCodeAt(i) === 10) line++;
  return line;
};

test('no arbitrary pixel/rem/em text size classes', () => {
  const re = /\btext-\[\d+(?:\.\d+)?(?:px|rem|em)\]/g;
  const offenders = [];
  for (const { path: rel, text } of classSources()) {
    for (const m of text.matchAll(re)) {
      offenders.push(`${rel}:${lineOf(text, m.index)} ${m[0]}`);
    }
  }
  offenders.sort();
  assert.ok(offenders.length === 0, [
    'off-scale text size — use a scale step (text-2xs, text-xs, text-sm, text-base, text-lg, text-xl)',
    ...offenders,
  ].join('\n'));
});

test('no text-2xl or larger classes — Tailwind sizes above xl are off the scale', () => {
  const re = /\btext-[2-9]xl\b/g;
  const offenders = [];
  for (const { path: rel, text } of classSources()) {
    for (const m of text.matchAll(re)) {
      offenders.push(`${rel}:${lineOf(text, m.index)} ${m[0]}`);
    }
  }
  offenders.sort();
  assert.ok(offenders.length === 0, [
    'off-scale text size — text-2xl through text-9xl render nothing; use text-xl',
    ...offenders,
  ].join('\n'));
});

test('index.html @theme keeps the Tailwind defaults off and defines exactly the six steps', () => {
  const html = fs.readFileSync(path.join(webRoot, 'index.html'), 'utf8');
  assert.ok(html.includes('--text-*: initial'), 'index.html must reset the default text sizes');
  // --text-xs--line-height / --text-xl--line-height do not match: the step
  // name is followed by ':' immediately, and those carry '--' first.
  const steps = [...new Set([...html.matchAll(/--text-([a-z0-9]+):/g)].map((m) => m[1]))].sort();
  assert.deepEqual(steps, ['2xs', 'base', 'lg', 'sm', 'xl', 'xs']);
});

test('styles/app.css has no pixel font-size declaration', () => {
  const css = fs.readFileSync(path.join(webRoot, 'styles/app.css'), 'utf8');
  const offenders = [];
  for (const m of css.matchAll(/font-size:[^;{}]*\dpx/g)) {
    offenders.push(`line ${lineOf(css, m.index)}: ${m[0].trim()}`);
  }
  assert.ok(offenders.length === 0, [
    'pixel font-size — use a --type-* variable',
    ...offenders,
  ].join('\n'));
});
