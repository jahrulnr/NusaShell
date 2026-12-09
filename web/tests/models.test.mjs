// B-133: composite catalog ids collapse to one short-id row; effort splits out.
import './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseCompositeModelId, shortModelName, groupCatalogModels, modelRowId } from '../lib/models.js';

test('composite ids split into a short base and bracket params', () => {
  assert.deepEqual(parseCompositeModelId('gpt-6-luna[max]'), {
    base: 'gpt-6-luna', params: { reasoning_effort: 'max' }, composite: true,
  });
  assert.deepEqual(parseCompositeModelId('gpt-6-luna[context=256k,reasoning_effort=high,fast=true]'), {
    base: 'gpt-6-luna',
    params: { context: '256k', reasoning_effort: 'high', fast: 'true' },
    composite: true,
  });
  assert.deepEqual(parseCompositeModelId('gpt-6-luna'), {
    base: 'gpt-6-luna', params: {}, composite: false,
  });
});

test('groupCatalogModels keeps one Luna row and lists split efforts', () => {
  const rows = groupCatalogModels([
    { id: 'gpt-6-luna[low]', name: '6 Luna (low)' },
    { id: 'gpt-6-luna[medium]', name: '6 Luna (medium)', current: true },
    { id: 'gpt-6-luna[high]', name: '6 Luna (high)' },
    { id: 'gpt-6-luna[xhigh]', name: '6 Luna (xhigh)' },
    { id: 'gpt-6-luna[max]', name: '6 Luna (max)' },
    { id: 'gpt-5.6-luna[high]', name: '5.6 Luna (high)' },
  ], { source: 'agent' });
  assert.equal(rows.length, 2);
  const luna6 = rows.find((r) => r.id === 'gpt-6-luna');
  assert.ok(luna6);
  assert.equal(luna6.name, '6 Luna');
  assert.equal(luna6.current, true);
  assert.equal(luna6.source, 'agent');
  assert.deepEqual(luna6.efforts, ['low', 'medium', 'high', 'xhigh', 'max']);
  assert.equal(luna6.fromComposite, true);
  assert.equal(modelRowId('gpt-6-luna[max]'), 'gpt-6-luna');
  assert.equal(shortModelName('6 Luna (max)', 'gpt-6-luna'), '6 Luna');
});

test('a short id already in the catalog wins the name and stays one row', () => {
  const rows = groupCatalogModels([
    { id: 'gpt-6-luna', name: '6 Luna' },
    { id: 'gpt-6-luna[max]', name: '6 Luna (max)' },
  ], { source: 'agent' });
  assert.equal(rows.length, 1);
  assert.equal(rows[0].id, 'gpt-6-luna');
  assert.equal(rows[0].name, '6 Luna');
  assert.equal(rows[0].hasShort, true);
  assert.deepEqual(rows[0].efforts, ['max']);
});

test('the guard role offers provider models only, with no agent and no effort', async () => {
  const { ROLES, rolePicker } = await import('../components/models.js');
  const { rolePatch, roleLeaves } = await import('../lib/settings.js');
  const guard = ROLES.find((r) => r.id === 'guard');
  assert.ok(guard, 'guard role missing');
  assert.equal(guard.title, 'Guard');
  assert.ok(!guard.agents, 'guard role must not take an agent');
  assert.ok(!guard.effort, 'guard role must not take an effort');
  const providers = [{ id: 'or', name: 'OpenRouter', models: [
    { id: 'fast', name: 'Fast', modelType: 'decision' }, { id: 'chat', name: 'Chat', modelType: 'text' }] }];
  const agents = [{ id: 'claude', name: 'Claude' }];
  const options = rolePicker(guard, providers, agents, null);
  const flat = options.flatMap((o) => o.options || [o]);
  assert.ok(flat.some((o) => o.value === 'p:or\nfast'), `provider model not offered: ${JSON.stringify(flat)}`);
  assert.ok(!flat.some((o) => o.value === 'p:or\nchat'), 'a text model was offered to the guard role');
  assert.ok(!flat.some((o) => String(o.value).startsWith('a:')), 'an agent was offered to the guard role');
  assert.deepEqual(roleLeaves(guard), ['models.guard.provider', 'models.guard.model']);
  assert.deepEqual(rolePatch(guard, { provider: 'or', model: 'fast' }), { 'models.guard.provider': 'or', 'models.guard.model': 'fast' });
});
