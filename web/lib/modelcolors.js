// A model's chart colour comes from its name: the letters become a number, and
// the number picks a place on a palette of 108 colours. Names land close
// together by chance, so a model whose place is too near a colour in use takes
// the one farthest from all of them instead. What it got is remembered in this browser, so it
// stays when filters, ranges, and new models change what is on screen.
//
// The palette is built in OKLCH, where equal steps look equally far apart: 36
// hues in three lightnesses. Each theme has its own lightnesses, so a colour
// keeps its hue in both and stands out from either background.

const HUES = 36;
// Lightness per step, [light theme, dark theme]. The ends keep a contrast of
// at least 3:1 with the cards the charts sit on.
const TONES = [[0.44, 0.62], [0.53, 0.72], [0.62, 0.82]];
const MAX_CHROMA = 0.19;
const clamp = (v) => Math.min(1, Math.max(0, v));

function linearRGB(l, c, hue) {
  const a = c * Math.cos(hue * Math.PI / 180);
  const b = c * Math.sin(hue * Math.PI / 180);
  const x = (l + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const y = (l - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const z = (l - 0.0894841775 * a - 1.291485548 * b) ** 3;
  return [
    4.0767416621 * x - 3.3077115913 * y + 0.2309699292 * z,
    -1.2684380046 * x + 2.6097574011 * y - 0.3413193965 * z,
    -0.0041960863 * x - 0.7034186147 * y + 1.707614701 * z,
  ];
}

function oklab([r, g, b]) {
  const x = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
  const y = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
  const z = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
  return [
    0.2104542553 * x + 0.793617785 * y - 0.0040720468 * z,
    1.9779984951 * x - 2.428592205 * y + 0.4505937099 * z,
    0.0259040371 * x + 0.7827717662 * y - 0.808675766 * z,
  ];
}

// The strongest version of a hue that a screen can show at this lightness.
function vivid(l, hue) {
  for (let c = MAX_CHROMA; ; c -= 0.004) {
    const rgb = linearRGB(l, c, hue);
    if (c <= 0 || rgb.every((v) => v > -0.0005 && v < 1.0005)) return rgb.map(clamp);
  }
}

const hex = (rgb) => '#' + rgb.map((v) => {
  const s = v <= 0.0031308 ? 12.92 * v : 1.055 * v ** (1 / 2.4) - 0.055;
  return Math.round(s * 255).toString(16).padStart(2, '0');
}).join('');

// What red-green colour blindness makes of a colour (Machado, Oliveira and
// Fernandes, 2009): without green cones, and without red ones.
const BLIND = [
  [[0.367322, 0.860646, -0.227968], [0.280085, 0.672501, 0.047413], [-0.01182, 0.04294, 0.968881]],
  [[0.152286, 1.052583, -0.204868], [0.114503, 0.786281, 0.099216], [-0.003882, -0.048116, 1.051998]],
];
const seenBlind = (m, [r, g, b]) => m.map((row) => clamp(row[0] * r + row[1] * g + row[2] * b));

export const PALETTE = TONES.flatMap((tone, t) => Array.from({ length: HUES }, (_, h) => {
  const hue = (h + t / TONES.length) * (360 / HUES);
  const [light, dark] = tone.map((l) => vivid(l, hue));
  return {
    light: hex(light),
    dark: hex(dark),
    css: `light-dark(${hex(light)}, ${hex(dark)})`,
    plain: [light, dark].map(oklab),
    blind: [light, dark].flatMap((rgb) => BLIND.map((m) => oklab(seenBlind(m, rgb)))),
  };
}));

const gap = (a, b, light) => Math.hypot(light * (a[0] - b[0]), a[1] - b[1], a[2] - b[2]);

// apart is how far two colours are from each other in the theme where they are
// closest. Lightness counts half: a light and a dark blue are easily taken for
// one model. Under colour blindness, where hues fall together, it counts in
// full, and the whole counts a third: no palette can keep twenty colours far
// apart for it, and every chart also has its labels and its table.
export const apart = (a, b) => Math.min(
  ...a.plain.map((v, i) => gap(v, b.plain[i], 0.5)),
  ...a.blind.map((v, i) => 3 * gap(v, b.blind[i], 1)),
);

// nameNumber turns a name into a number (FNV-1a, then mixed once more so that
// names which differ only in their last digit do not end up as neighbours).
export function nameNumber(name) {
  let n = 0x811c9dc5;
  for (let i = 0; i < name.length; i++) n = Math.imul(n ^ name.charCodeAt(i), 0x01000193);
  n = Math.imul(n ^ (n >>> 16), 0x85ebca6b);
  n = Math.imul(n ^ (n >>> 13), 0xc2b2ae35);
  return (n ^ (n >>> 16)) >>> 0;
}

const STORE = 'nusashell.modelColors.v1';
const REMEMBER = 400;
// How far from the others a colour has to be to keep the place its name gives.
const NEAR = 0.08;

let places; // key → index in PALETTE
function known() {
  if (places) return places;
  places = new Map();
  try {
    for (const [key, at] of JSON.parse(localStorage.getItem(STORE) || '[]')) if (PALETTE[at]) places.set(String(key), at);
  } catch { /* a store that cannot be read costs only the moved colours */ }
  return places;
}

// placeModels gives every key a colour and keeps it. nameOf answers the name
// its colour comes from; earlier keys choose first. A colour held by a model
// that is not in this list counts only half as near.
export function placeModels(keys, nameOf) {
  const all = known();
  const fresh = keys.filter((key) => !all.has(key));
  if (!fresh.length) return;
  const here = new Set(keys);
  for (const key of fresh) {
    if (all.has(key)) continue;
    const used = [...all].map(([k, at]) => [PALETTE[at], here.has(k) ? 1 : 2]);
    const free = PALETTE.map((c) => used.reduce((least, [other, far]) => Math.min(least, far * apart(c, other)), Infinity));
    const own = nameNumber(nameOf(key)) % PALETTE.length;
    const most = Math.max(...free);
    // With more models than colours, some share: then by name again.
    all.set(key, free[own] >= NEAR || !most ? own : free.indexOf(most));
  }
  try { localStorage.setItem(STORE, JSON.stringify([...all].slice(-REMEMBER))); } catch { /* as above */ }
}

export const placedColor = (key) => PALETTE[known().get(key)].css;

// forgetColors is for tests: all of it, or only what this page holds in memory.
export function forgetColors(stored = true) {
  places = undefined;
  if (stored) try { localStorage.removeItem(STORE); } catch { /* nothing to forget */ }
}
