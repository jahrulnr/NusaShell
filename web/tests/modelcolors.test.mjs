// A model's chart colour: computed from its name, readable on both themes,
// never the same as another's on screen, and kept.
import './env.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { PALETTE, apart, placeModels, placedColor, nameNumber, forgetColors } from '../lib/modelcolors.js';

const MODELS = [
  'deepseek-v4.1-flash', 'claude-opus-5-6', 'gpt-6-luna', 'claude', 'opus', 'gpt-6.1-terra', 'swe-2-flash-medium', 'gpt-6.2-sol',
  'beam-contributor', 'swe-2', 'deepseek', 'claude-sonnet-5-6', 'claude-haiku-5-5', 'gemini-3-pro', 'gemini-3-flash', 'grok-5',
  'qwen3.5-coder', 'glm-5', 'kimi-k3', 'minimax-m3', 'mistral-large-3', 'llama-4-maverick', 'OpenFrogNano-4B', 'Sharp-Spark-X2.6-4B',
  'text-embedding-3-small', 'whisper-large-v3',
];
const same = (key) => key;
const placeOf = (key) => PALETTE.find((c) => c.css === placedColor(key));
const closest = (keys) => Math.min(...keys.flatMap((a, i) => keys.slice(i + 1).map((b) => apart(placeOf(a), placeOf(b)))));

const luminance = (hex) => {
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255).map((v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
const contrast = (a, b) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
};

beforeEach(() => forgetColors());

test('every colour stands out from the cards in both themes', () => {
  for (const c of PALETTE) {
    for (const surface of ['#fbfaf8', '#f3f2ef', '#ffffff']) assert.ok(contrast(c.light, surface) >= 3, `${c.light} on ${surface}`);
    for (const surface of ['#161616', '#1c1c1c', '#242424']) assert.ok(contrast(c.dark, surface) >= 3, `${c.dark} on ${surface}`);
  }
});

test('the first model gets the colour its name computes, on any computer', () => {
  for (const name of MODELS) {
    forgetColors();
    placeModels([name], same);
    assert.equal(placedColor(name), PALETTE[nameNumber(name) % PALETTE.length].css);
  }
});

test('26 models get 26 colours, and the biggest eight are far apart', () => {
  placeModels(MODELS, same);
  assert.equal(new Set(MODELS.map(placedColor)).size, MODELS.length);
  assert.ok(closest(MODELS.slice(0, 8)) >= 0.06, `the biggest eight are ${closest(MODELS.slice(0, 8))} apart`);
  assert.ok(closest(MODELS) >= 0.025, `all are ${closest(MODELS)} apart`);
});

test('one model through two providers starts from one name and ends on two colours', () => {
  placeModels(['a/opus', 'b/opus'], () => 'opus');
  assert.equal(placedColor('a/opus'), PALETTE[nameNumber('opus') % PALETTE.length].css);
  assert.ok(closest(['a/opus', 'b/opus']) >= 0.1);
});

test('a colour outlives a reload, a filter, and new models', () => {
  placeModels(MODELS.slice(0, 12), same);
  const before = MODELS.slice(0, 12).map(placedColor);
  forgetColors(false);
  placeModels([MODELS[5]], same);
  placeModels(MODELS.slice().reverse(), same);
  assert.deepEqual(MODELS.slice(0, 12).map(placedColor), before);
});

test('more models than colours still all get one, and a broken store is ignored', () => {
  localStorage.setItem('nusashell.modelColors.v1', '{not json');
  forgetColors(false);
  const many = Array.from({ length: 450 }, (_, i) => `model-${i}`);
  placeModels(many, same);
  assert.ok(new Set(many.map(placedColor)).size > PALETTE.length * 0.9, 'the models past the last colour pile up on a few');
  assert.equal(JSON.parse(localStorage.getItem('nusashell.modelColors.v1')).length, 400);
});
