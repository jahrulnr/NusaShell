// The owner sees the same color emoji on every OS because 'Bundled Noto
// Color Emoji' sits second in every font stack — after the interface family
// but before any system font that could supply a monochrome glyph — and
// fonts.css declares one @font-face per vendored subset, so a page downloads
// only the slices whose unicode-range holds a character it shows.
// A face claims only code points the font draws as emoji by default (Unicode
// Emoji_Presentation) plus the invisible sequence builders (ZWJ, VS16, keycap,
// skin tones, tags, regional indicators); digits, #, *, ©, ®, ™ and arrows are
// text-presentation and must stay in the interface font, so a page never forces
// emoji presentation either.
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

// EMOJI_FACE_CODEPOINTS is what a bundled face may claim: every Unicode 16
// Emoji_Presentation code point, plus the non-ASCII Emoji_Component
// characters that build sequences (ZWJ, keycap, VS16, regional indicators,
// skin tones, hair components, tags). Compressed into inclusive [lo, hi] ranges.
const EMOJI_FACE_CODEPOINTS = [
  [0x200d, 0x200d], [0x20e3, 0x20e3], [0x231a, 0x231b], [0x23e9, 0x23ec], [0x23f0, 0x23f0], [0x23f3, 0x23f3],
  [0x25fd, 0x25fe], [0x2614, 0x2615], [0x2648, 0x2653], [0x267f, 0x267f], [0x2693, 0x2693], [0x26a1, 0x26a1],
  [0x26aa, 0x26ab], [0x26bd, 0x26be], [0x26c4, 0x26c5], [0x26ce, 0x26ce], [0x26d4, 0x26d4], [0x26ea, 0x26ea],
  [0x26f2, 0x26f3], [0x26f5, 0x26f5], [0x26fa, 0x26fa], [0x26fd, 0x26fd], [0x2705, 0x2705], [0x270a, 0x270b],
  [0x2728, 0x2728], [0x274c, 0x274c], [0x274e, 0x274e], [0x2753, 0x2755], [0x2757, 0x2757], [0x2795, 0x2797],
  [0x27b0, 0x27b0], [0x27bf, 0x27bf], [0x2b1b, 0x2b1c], [0x2b50, 0x2b50], [0x2b55, 0x2b55], [0xfe0f, 0xfe0f],
  [0x1f004, 0x1f004], [0x1f0cf, 0x1f0cf], [0x1f18e, 0x1f18e], [0x1f191, 0x1f19a], [0x1f1e6, 0x1f1ff], [0x1f201, 0x1f201],
  [0x1f21a, 0x1f21a], [0x1f22f, 0x1f22f], [0x1f232, 0x1f236], [0x1f238, 0x1f23a], [0x1f250, 0x1f251], [0x1f300, 0x1f320],
  [0x1f32d, 0x1f335], [0x1f337, 0x1f37c], [0x1f37e, 0x1f393],
  [0x1f3a0, 0x1f3ca], [0x1f3cf, 0x1f3d3], [0x1f3e0, 0x1f3f0], [0x1f3f4, 0x1f3f4], [0x1f3f8, 0x1f43e], [0x1f440, 0x1f440],
  [0x1f442, 0x1f4fc], [0x1f4ff, 0x1f53d], [0x1f54b, 0x1f54e], [0x1f550, 0x1f567], [0x1f57a, 0x1f57a], [0x1f595, 0x1f596],
  [0x1f5a4, 0x1f5a4], [0x1f5fb, 0x1f64f], [0x1f680, 0x1f6c5], [0x1f6cc, 0x1f6cc], [0x1f6d0, 0x1f6d2], [0x1f6d5, 0x1f6d7],
  [0x1f6dc, 0x1f6df], [0x1f6eb, 0x1f6ec], [0x1f6f4, 0x1f6fc], [0x1f7e0, 0x1f7eb], [0x1f7f0, 0x1f7f0], [0x1f90c, 0x1f93a],
  [0x1f93c, 0x1f945], [0x1f947, 0x1f9ff], [0x1fa70, 0x1fa7c], [0x1fa80, 0x1fa89], [0x1fa8f, 0x1fac6], [0x1face, 0x1fadc],
  [0x1fadf, 0x1fae9], [0x1faf0, 0x1faf8], [0xe0020, 0xe007f],
];

// inRanges reports whether cp falls in one of the inclusive [lo, hi] ranges.
function inRanges(ranges, cp) {
  return ranges.some(([lo, hi]) => cp >= lo && cp <= hi);
}

// claimedRanges parses a face body's unicode-range into inclusive [lo, hi].
function claimedRanges(body) {
  const value = body.match(/unicode-range:\s*([^;]+);/)?.[1];
  assert.ok(value, 'a bundled emoji @font-face has no unicode-range');
  return value.split(',').map((token) => {
    const hex = token.trim().replace(/^U\+/i, '');
    const [lo, hi = lo] = hex.split('-').map((n) => parseInt(n, 16));
    assert.ok(Number.isInteger(lo) && Number.isInteger(hi) && lo <= hi, `bad unicode-range token "${token}"`);
    return [lo, hi];
  });
}

// emojiFontBodies returns the src and body of every @font-face that declares
// the bundled emoji family, in fonts.css order.
function emojiFontBodies() {
  const faces = [];
  for (const m of fontsCss.matchAll(/@font-face\s*{([^}]*)}/g)) {
    const body = m[1];
    if (!body.includes(`font-family: '${EMOJI_FAMILY}'`)) continue;
    const src = body.match(/src:\s*url\('([^']+)'\)/)?.[1];
    assert.ok(src, `a ${EMOJI_FAMILY} @font-face has no woff2 src`);
    faces.push({ src, body });
  }
  return faces;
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
  const srcs = emojiFontBodies().map((face) => face.src);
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

// The WOFF2 table directory (WOFF2 §4.1) uses a six-bit table index in the
// low flags bits; COLR and CPAL are indices 34 and 35.
test('each bundled emoji subset contains a COLR color table and its palette', () => {
  for (const { src } of emojiFontBodies()) {
    const data = fs.readFileSync(path.join(fontsDir, src));
    assert.equal(data.toString('ascii', 0, 4), 'wOF2', src);
    const tables = new Set();
    let offset = 48;
    const skipBase128 = () => {
      while (data.readUInt8(offset++) & 0x80) {}
    };
    for (let i = 0; i < data.readUInt16BE(12); i++) {
      const flags = data.readUInt8(offset++);
      const tag = flags & 0x3f;
      const version = flags >> 6;
      if (tag === 63) {
        tables.add(data.toString('ascii', offset, offset + 4));
        offset += 4;
      } else if (tag === 34) {
        tables.add('COLR');
      } else if (tag === 35) {
        tables.add('CPAL');
      }
      skipBase128();
      if (tag === 10 || tag === 11 ? version !== 3 : version !== 0) skipBase128();
    }
    assert.ok(tables.has('COLR') && tables.has('CPAL'), `${src} lacks COLR or CPAL`);
  }
});

test('emoji faces claim only emoji-presentation code points and sequence builders', () => {
  const faces = emojiFontBodies();
  assert.ok(faces.length > 0, 'fonts.css declares no bundled emoji face');
  for (const { src, body } of faces) {
    for (const [lo, hi] of claimedRanges(body)) {
      for (let cp = lo; cp <= hi; cp++) {
        assert.ok(
          inRanges(EMOJI_FACE_CODEPOINTS, cp),
          `${src} claims U+${cp.toString(16).toUpperCase()}, which is not an emoji-presentation code point or a sequence builder`,
        );
      }
    }
  }
});

test('digits, #, *, and text symbols stay in the interface font', () => {
  const claimed = emojiFontBodies().flatMap(({ body }) => claimedRanges(body));
  const textCodePoints = [
    [0x23, '#'], [0x2a, '*'], [0x30, '0'], [0x39, '9'],
    [0xa9, '©'], [0xae, '®'], [0x2122, '™'], [0x2190, '←'], [0x2192, '→'], [0x21aa, '↪'],
    [0x260e, '☎'], [0x263a, '☺'], [0x2640, '♀'], [0x2642, '♂'], [0x2665, '♥'], [0x26a0, '⚠'], [0x2702, '✂'],
  ];
  for (const [cp, ch] of textCodePoints) {
    assert.ok(!inRanges(claimed, cp), `a bundled emoji face claims ${ch} (U+${cp.toString(16).toUpperCase()})`);
  }
});

test('the page does not force emoji presentation on text', () => {
  assert.doesNotMatch(appCss, /font-variant-emoji\s*:\s*emoji/, 'app.css sets font-variant-emoji: emoji');
});

test('the bundled emoji font ships its license', () => {
  assert.ok(fs.existsSync(path.join(emojiDir, 'LICENSE-noto-color-emoji')), 'LICENSE-noto-color-emoji is missing');
});
