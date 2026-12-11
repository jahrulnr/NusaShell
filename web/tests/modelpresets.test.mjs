// The Utility presets' pure rules: what the provider dialog is seeded with,
// where Connect lands, and the one-fetch memo the card and the dialog share.
import { calls, mockApi } from './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { modelPresets, presetHref, presetProvider, resetModelPresets } from '../lib/modelpresets.js';

const gemini = {
  id: 'gemini-studio', title: 'Google AI Studio', why: 'A free API key.',
  endpoint: 'https://generativelanguage.googleapis.com/v1beta',
  style: 'generatecontent', needsKey: true, local: false, custom: false,
};
const ollama = {
  id: 'ollama', title: 'Ollama (this machine)', why: 'Runs on this computer.',
  endpoint: 'http://localhost:11434/v1', style: 'completion',
  needsKey: false, local: true, custom: false,
};
const custom = {
  id: 'openai-compatible', title: 'Any OpenAI-compatible host', why: 'Any host.',
  endpoint: '', style: 'completion', needsKey: false, local: false, custom: true,
};

test('presetProvider seeds the new-provider form from a preset', () => {
  assert.deepEqual(presetProvider(gemini), {
    isNew: true, id: 'gemini-studio', name: 'Google AI Studio',
    style: 'generatecontent', endpoint: 'https://generativelanguage.googleapis.com/v1beta',
  });
  // The title falls back to the id, the style to completion, the endpoint to ''.
  assert.deepEqual(presetProvider({ id: 'x' }), {
    isNew: true, id: 'x', name: 'x', style: 'completion', endpoint: '',
  });
});

test('presetProvider refuses nothing it cannot name, and custom keeps an empty endpoint', () => {
  assert.equal(presetProvider(null), null);
  assert.equal(presetProvider({}), null);
  assert.equal(presetProvider({ title: 'no id' }), null);
  const p = presetProvider(custom);
  assert.equal(p.endpoint, '', 'a custom preset opens the empty form — the owner types the URL');
  assert.equal(p.style, 'completion', 'the dialog still needs a default style');
});

test('presetHref sends custom to the plain form and named presets with ?preset=', () => {
  assert.equal(presetHref(custom), '#/settings/providers/new');
  assert.equal(presetHref(gemini), '#/settings/providers/new?preset=gemini-studio');
  assert.equal(presetHref(ollama), '#/settings/providers/new?preset=ollama');
  assert.equal(presetHref({ id: 'a b&c' }), '#/settings/providers/new?preset=a%20b%26c');
  // A preset without the custom flag is a named preset.
  assert.equal(presetHref({ id: 'x', custom: false }), '#/settings/providers/new?preset=x');
});

test('modelPresets memoizes one fetch for every caller', async () => {
  resetModelPresets();
  mockApi({ 'GET /api/model-presets': { data: [gemini, ollama, custom] } });
  const [a, b] = await Promise.all([modelPresets(), modelPresets()]);
  assert.equal(a, b, 'both callers share the one answer');
  assert.equal(calls.filter((c) => c.url === '/api/model-presets').length, 1, 'one fetch, not two');
  assert.equal(a.length, 3);
  // A settled answer stays memoized.
  await modelPresets();
  assert.equal(calls.filter((c) => c.url === '/api/model-presets').length, 1);
});

test('a failed preset read is not kept — the next caller retries', async () => {
  resetModelPresets();
  let fail = true;
  mockApi({
    'GET /api/model-presets': () => (fail ? [500, { code: 'internal', detail: 'down' }] : { data: [gemini] }),
  });
  await assert.rejects(modelPresets());
  fail = false;
  const list = await modelPresets();
  assert.equal(list.length, 1);
  assert.equal(calls.filter((c) => c.url === '/api/model-presets').length, 2, 'the retry fetched again');
});
