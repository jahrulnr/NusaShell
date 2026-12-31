// Text colors stay readable: every text token reaches WCAG AA (4.5:1) on every
// surface it sits on, in both themes, and so does a status color on the tint
// of itself that chips and banners use. The values come from the stylesheet.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

const css = await readFile(new URL('../styles/app.css', import.meta.url), 'utf8');
const theme = (name) => {
  const start = css.indexOf(`[data-theme="${name}"] {`);
  const body = css.slice(start, css.indexOf('}', start));
  return Object.fromEntries([...body.matchAll(/--([\w-]+):\s*(#[0-9a-f]{6})\b/gi)].map((m) => [m[1], m[2]]));
};
const rgb = (hex) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));
const luminance = (color) => {
  const [r, g, b] = color.map((v) => v / 255).map((v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
const ratio = (a, b) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
};
const tint = (over, under, share) => over.map((v, i) => v * share + under[i] * (1 - share));

const SURFACES = ['bg', 'panel', 'raised', 'hover', 'pop', 'code-bg'];
const TEXT = ['fg', 'muted', 'faint', 'accent', 'ok', 'warn', 'bad'];

for (const name of ['dark', 'light']) {
  const t = theme(name);
  test(`${name}: every text color reaches 4.5:1 on every surface`, () => {
    for (const text of TEXT) for (const surface of SURFACES) {
      const got = ratio(rgb(t[text]), rgb(t[surface]));
      assert.ok(got >= 4.5, `--${text} on --${surface} is ${got.toFixed(2)}:1`);
    }
  });

  test(`${name}: a status color reaches 4.5:1 on its own 15% tint`, () => {
    for (const text of ['accent', 'ok', 'warn', 'bad']) for (const surface of ['bg', 'panel', 'raised']) {
      const got = ratio(rgb(t[text]), tint(rgb(t[text]), rgb(t[surface]), 0.15));
      assert.ok(got >= 4.5, `--${text} on its tint over --${surface} is ${got.toFixed(2)}:1`);
    }
  });

  test(`${name}: fg, muted, and faint stay three visible steps`, () => {
    const [fg, muted, faint] = ['fg', 'muted', 'faint'].map((c) => ratio(rgb(t[c]), rgb(t.bg)));
    assert.ok(fg / muted >= 1.25, `fg ${fg.toFixed(2)} against muted ${muted.toFixed(2)}`);
    assert.ok(muted / faint >= 1.25, `muted ${muted.toFixed(2)} against faint ${faint.toFixed(2)}`);
  });

  test(`${name}: text on an accent or primary button reaches 4.5:1`, () => {
    for (const pair of [['accent-fg', 'accent'], ['primary-fg', 'primary']]) {
      const got = ratio(rgb(t[pair[0]]), rgb(t[pair[1]]));
      assert.ok(got >= 4.5, `--${pair[0]} on --${pair[1]} is ${got.toFixed(2)}:1`);
    }
  });
}
