// The fusion side rules: what a side saves, what it keeps on a runtime change,
// and how its settings read in words.
import './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { rememberOptionCatalog, sideSummary, sideBody, sideFromPick } from '../lib/fusions.js';

test('a provider side says its effort; a side with none says Defaults', () => {
  assert.equal(sideSummary({ providerId: 'p', modelId: 'm', effort: 'high' }), 'High');
  assert.equal(sideSummary({ providerId: 'p', modelId: 'm', effort: '' }), 'Defaults');
  assert.equal(sideSummary({ agentId: 'claude', modelId: 'opus' }), 'Defaults');
  assert.equal(sideSummary(undefined), 'Defaults');
});

test('an agent side reads its picks with the catalog names, and the raw value when none is known', () => {
  rememberOptionCatalog('claude', [
    { id: 'mode', name: 'Mode', type: 'select', choices: [{ value: 'bypassPermissions', name: 'Bypass permissions' }] },
    { id: 'fast', name: 'Fast mode', type: 'boolean' },
  ]);
  assert.equal(sideSummary({ agentId: 'claude', options: [{ id: 'mode', value: 'bypassPermissions' }, { id: 'fast', value: 'true' }] }), 'Bypass permissions · On');
  assert.equal(sideSummary({ agentId: 'codex', options: [{ id: 'mode', value: 'plan' }] }), 'plan', 'no catalog cached: the raw value');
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
