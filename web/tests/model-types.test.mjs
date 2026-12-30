// BL-7: the catalog types no role consumes yet are annotated in the
// Providers type select instead of silently dead-ending the model. The note
// is honest annotation, not a gate — the value still saves verbatim — and
// the chat/role pickers keep filtering on modelType exactly as before.
import './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { MODEL_TYPES, UNUSED_MODEL_TYPES } from '../lib/providers.js';
import { ROLES, rolePicker } from '../components/models.js';

const NOTE = 'not used by a role yet';
const UNUSED = ['audio', 'realtime'];

test('the role-less types carry the note', () => {
  for (const v of UNUSED) {
    const o = MODEL_TYPES.find((x) => x.value === v);
    assert.ok(o, `${v} is still offered`);
    assert.match(o.text, new RegExp(NOTE), `${v} explains itself`);
    assert.ok(UNUSED_MODEL_TYPES.has(v), `${v} is in the unused set`);
  }
});

test('the role-consumed types carry no note', () => {
  const kept = MODEL_TYPES.filter((o) => !UNUSED_MODEL_TYPES.has(o.value));
  assert.equal(kept.length, MODEL_TYPES.length - UNUSED.length);
  for (const o of kept) assert.doesNotMatch(o.text, new RegExp(NOTE), `${o.value || 'undeclared'} stays plain`);
});

test('every offered value is the verbatim type id — no gate on save', () => {
  for (const v of [...UNUSED, 'rerank', 'text', 'text-speech', 'image', 'embedding', 'speech', 'transcription', 'video', ''])
    assert.ok(MODEL_TYPES.some((o) => o.value === v), `${v || 'undeclared'} selects the raw value`);
});

test('the unused set is exactly the types no role lists as a kind', () => {
  const consumed = new Set(ROLES.flatMap((r) => r.kinds));
  for (const o of MODEL_TYPES) {
    if (o.value === '') continue;
    assert.equal(UNUSED_MODEL_TYPES.has(o.value), !consumed.has(o.value), `${o.value}: note matches "no role uses it"`);
  }
});

test('the rerank role consumes rerank, and its picker offers typed rerank models only', () => {
  const role = ROLES.find((r) => r.id === 'rerank');
  assert.deepEqual(role.kinds, ['rerank']);
  assert.doesNotMatch(MODEL_TYPES.find((o) => o.value === 'rerank').text, new RegExp(NOTE));
  const providers = [{ id: 'p1', name: 'P1', models: [
    { id: 'rr', modelType: 'rerank' }, { id: 't', modelType: 'text' }, { id: 'u' }, { id: 'e', modelType: 'embedding' },
  ] }];
  const values = rolePicker(role, providers).flatMap((o) => o.options ?? [o]).map((o) => o.value);
  assert.deepEqual(values, ['', 'p:p1\nrr'], 'beside Off, only the typed rerank model is offered');
});

test('role pickers still filter by modelType as before', () => {
  const role = ROLES.find((r) => r.id === 'chat');
  const providers = [{ id: 'p1', name: 'P1', models: [
    { id: 'a', modelType: 'audio' }, { id: 't', modelType: 'text' }, { id: 'u' },
  ] }];
  const opts = rolePicker(role, providers).flatMap((o) => o.options ?? [o]).map((o) => o.value);
  assert.ok(!opts.includes('p:p1\na'), 'an audio model is still out of the chat picker');
  assert.ok(opts.includes('p:p1\nt') && opts.includes('p:p1\nu'), 'text and undeclared still appear');
});

// text-speech is the one declared type two surfaces consume: the chat
// roles take it like text, the speech role takes it like speech — the
// client half of the server's ServesChat/ServesType split.
const DUAL = { id: 'dual', name: 'Dual', modelType: 'text-speech', inputModalities: ['text', 'image'], outputModalities: ['text', 'audio'] };
const TYPE_MODELS = [
  DUAL,
  { id: 'txt', name: 'Text', modelType: 'text', inputModalities: ['text', 'image'] },
  { id: 'sp', name: 'Speech', modelType: 'speech' },
];
const offeredValues = (roleId, models = TYPE_MODELS) => {
  const role = ROLES.find((r) => r.id === roleId);
  return rolePicker(role, [{ id: 'p1', name: 'P1', models }], [], null)
    .flatMap((o) => o.options ?? [o]).map((o) => o.value);
};

test('text-speech is offered by every text role and by the speech role', () => {
  for (const id of ['threads', 'chat', 'utility', 'vision']) {
    const vals = offeredValues(id);
    assert.ok(vals.includes('p:p1\ndual'), `${id} does not offer text-speech`);
    assert.ok(vals.includes('p:p1\ntxt'), `${id} lost the plain text model`);
    assert.ok(!vals.includes('p:p1\nsp'), `${id} offered a speech-only model`);
  }
  const speech = offeredValues('speech');
  assert.ok(speech.includes('p:p1\ndual'), 'the speech role does not offer text-speech');
  assert.ok(speech.includes('p:p1\nsp'), 'the speech role lost the plain speech model');
  assert.ok(!speech.includes('p:p1\ntxt'), 'a text model leaked into the speech picker');
});

test('text-speech stays out of the roles no text or speech model serves', () => {
  for (const id of ['guard', 'embedding', 'rerank', 'image', 'video', 'transcription', 'music']) {
    assert.ok(!offeredValues(id).includes('p:p1\ndual'), `${id} offered text-speech`);
  }
});

test('text-speech without text input serves nothing; undeclared inputs fail open', () => {
  const models = [
    { id: 'deaf', modelType: 'text-speech', inputModalities: ['audio'] },
    { id: 'open', modelType: 'text-speech' },
  ];
  for (const id of ['threads', 'chat', 'utility', 'vision', 'speech']) {
    const vals = offeredValues(id, models);
    assert.ok(!vals.includes('p:p1\ndeaf'), `${id} offered a text-speech model that takes no text`);
  }
  assert.ok(offeredValues('speech', models).includes('p:p1\nopen'), 'undeclared inputs fail open for speech');
  assert.ok(offeredValues('threads', models).includes('p:p1\nopen'), 'undeclared inputs fail open for chat');
});

test('text-speech without text output serves speech only, not the text roles', () => {
  // ServesChat's output leg: audio-only output is a speech model, not a
  // chat model — even with text and image input declared.
  const models = [
    { id: 'aonly', modelType: 'text-speech', inputModalities: ['text', 'image'], outputModalities: ['audio'] },
  ];
  for (const id of ['threads', 'chat', 'utility', 'vision']) {
    assert.ok(!offeredValues(id, models).includes('p:p1\naonly'), `${id} offered a text-speech model that never answers text`);
  }
  assert.ok(offeredValues('speech', models).includes('p:p1\naonly'), 'the speech role lost a text-input audio-output model');
});
