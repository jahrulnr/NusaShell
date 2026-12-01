// The fusion side rules: what a side saves, what it keeps on a runtime change,
// and how its settings read in words.
import './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { rememberOptionCatalog, sideEffort, sideBody, sideFromPick } from '../lib/fusions.js';

test('a provider side says its effort; a side with none uses the default effort', () => {
  assert.equal(sideEffort({ providerId: 'p', modelId: 'm', effort: 'high' }), 'High');
  assert.equal(sideEffort({ providerId: 'p', modelId: 'm', effort: '' }), 'Default effort');
  assert.equal(sideEffort({ agentId: 'claude', modelId: 'opus' }), 'Default effort');
  assert.equal(sideEffort(undefined), 'Default effort');
});

test('an agent side names its thought-level pick from the catalog, then falls back by id and raw value', () => {
  rememberOptionCatalog('claude', [
    { id: 'mode', name: 'Mode', type: 'select', choices: [{ value: 'bypassPermissions', name: 'Bypass permissions' }] },
    { id: 'thinking', name: 'Thinking', category: 'thought_level', type: 'select', choices: [{ value: 'deep', name: 'Deep thought' }] },
  ]);
  assert.equal(sideEffort({ agentId: 'claude', options: [{ id: 'mode', value: 'bypassPermissions' }, { id: 'thinking', value: 'deep' }] }), 'Deep thought');
  assert.equal(sideEffort({ agentId: 'claude', options: [{ id: 'reasoning_effort', value: 'high' }] }), 'high', 'no catalog entry: the raw value');
  assert.equal(sideEffort({ agentId: 'codex', options: [{ id: 'thought_level', value: 'max' }] }), 'max');
  assert.equal(sideEffort({ agentId: 'claude', options: [{ id: 'mode', value: 'bypassPermissions' }] }), 'Default effort');
});

test('a side saves only its own settings: effort for a model, options for an agent', () => {
  assert.deepEqual(sideBody({ providerId: 'p', modelId: 'm', effort: 'low', options: [{ id: 'x', value: 'y' }] }),
    { providerId: 'p', modelId: 'm', effort: 'low' });
  assert.deepEqual(sideBody({ agentId: 'claude', modelId: '', effort: 'low', options: [{ id: 'mode', value: 'plan' }] }),
    { agentId: 'claude', modelId: '', options: [{ id: 'mode', value: 'plan' }] });
  assert.deepEqual(sideBody({ agentId: 'claude', modelId: '' }), { agentId: 'claude', modelId: '', options: [] });
});

test('a runtime change clears the side settings; a model change on the same runtime keeps them', () => {
  const prev = { providerId: 'p', modelId: 'm1', effort: 'high' };
  assert.deepEqual(sideFromPick(prev, { providerId: 'p', modelId: 'm2' }), { providerId: 'p', modelId: 'm2', effort: 'high' });
  assert.deepEqual(sideFromPick(prev, { agentId: 'claude', modelId: '' }), { agentId: 'claude', modelId: '' });
  const agent = { agentId: 'claude', modelId: 'opus', options: [{ id: 'mode', value: 'plan' }] };
  assert.deepEqual(sideFromPick(agent, { agentId: 'claude', modelId: 'sonnet' }), { agentId: 'claude', modelId: 'sonnet', options: [{ id: 'mode', value: 'plan' }] });
  assert.deepEqual(sideFromPick(agent, { providerId: 'p', modelId: 'm' }), { providerId: 'p', modelId: 'm' });
});
