// The owner sees the same color emoji on every OS because 'Bundled Noto
// Color Emoji' sits second in every font stack — after the interface family
// but before any system font that could supply a monochrome glyph — and
// fonts.css declares one @font-face per vendored subset, so a page downloads
// only the slices whose unicode-range holds a character it shows.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const webRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const fontsDir = path.join(webRoot, 'vendor', 'fonts');
const emojiDir = path.join(fontsDir, 'noto-color-emoji');
const fontsCss = fs.readFileSync(path.join(fontsDir, 'fonts.css'), 'utf8');
const indexHtml = fs.readFileSync(path.join(webRoot, 'index.html'), 'utf8');
const appCss = fs.readFileSync(path.join(webRoot, 'styles', 'app.css'), 'utf8');

const EMOJI_FAMILY = 'Bundled Noto Color Emoji';

// emojiFontFaces returns the src of every @font-face that declares the
// bundled emoji family, in fonts.css order.
function emojiFontFaces() {
  const srcs = [];
  for (const m of fontsCss.matchAll(/@font-face\s*{([^}]*)}/g)) {
    const body = m[1];
    if (!body.includes(`font-family: '${EMOJI_FAMILY}'`)) continue;
    const src = body.match(/src:\s*url\('([^']+)'\)/)?.[1];
    assert.ok(src, `a ${EMOJI_FAMILY} @font-face has no woff2 src`);
    srcs.push(src);
  }
  return srcs;
}

// secondFamily returns the second family name of a comma-separated
// font-family list, quotes stripped.
function secondFamily(stack) {
  const families = stack.split(',').map((f) => f.trim().replace(/^['"]|['"]$/g, ''));
  return families[1];
}

// fontStacks returns every --font-* declaration value found inside the given
// css text (the @theme block of index.html, or a data-font rule body).
function fontStacks(css) {
  return [...css.matchAll(/--font-(?:sans|mono):\s*([^;]+);/g)].map((m) => m[1]);
}

test('emoji fall back to the bundled color font before system fonts', () => {
  const stacks = fontStacks(indexHtml);
  assert.ok(stacks.length >= 2, 'index.html @theme declares --font-sans and --font-mono');
  for (const stack of stacks) {
    assert.equal(secondFamily(stack), EMOJI_FAMILY, `stack "${stack.trim()}" does not list ${EMOJI_FAMILY} second`);
  }
  const dataFontRules = [...fontsCss.matchAll(/\[data-font="[^"]+"\]\s*{([^}]*)}/g)];
  assert.ok(dataFontRules.length > 0, 'fonts.css declares data-font stacks');
  for (const rule of dataFontRules) {
    for (const stack of fontStacks(rule[1])) {
      assert.equal(secondFamily(stack), EMOJI_FAMILY, `data-font stack "${stack.trim()}" does not list ${EMOJI_FAMILY} second`);
    }
  }
});

test('each emoji subset downloads only when a page shows its characters', () => {
  const woff2 = fs.readdirSync(emojiDir).filter((f) => f.endsWith('.woff2')).sort();
  const srcs = emojiFontFaces();
  assert.equal(srcs.length, woff2.length, 'one @font-face per vendored woff2 subset');
  const onDisk = new Set(woff2);
  for (const src of srcs) {
    const file = path.basename(src);
    assert.ok(onDisk.has(file), `${src} is not a vendored subset`);
    assert.ok(onDisk.delete(file), `${src} is referenced twice`);
    assert.ok(fs.existsSync(path.join(fontsDir, src)), `${src} does not exist under vendor/fonts/`);
  }
  assert.equal(onDisk.size, 0, `vendored but unreferenced: ${[...onDisk].join(', ')}`);
});

test('emoji draw in color presentation even without U+FE0F', () => {
  assert.match(appCss, /body\s*{[^}]*font-variant-emoji:\s*emoji/, 'app.css sets font-variant-emoji: emoji on body');
});

test('the bundled emoji font ships its license', () => {
  assert.ok(fs.existsSync(path.join(emojiDir, 'LICENSE-noto-color-emoji')), 'LICENSE-noto-color-emoji is missing');
});
