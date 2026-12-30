// The fusion side rules: what a side saves, what it keeps on a runtime change,
// how its settings read in words — and the editor's sidekick wait section:
// drafts, validation, and the payload a save sends.
import { calls, mockApi, sleep } from './env.mjs';
import { Ev, doc, installDOM } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { Fusions } from '../components/fusions.js';
import { rememberOptionCatalog, sideEffort, sideBody, sideFromPick, parseWaitTarget, waitEffectiveSeconds } from '../lib/fusions.js';

installDOM();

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

// ---- the editor's sidekick wait section ----

const provider = (id, name, models) => ({ id, name, models });
const model = (id, name) => ({ id, name });

// The stored fusion the editor loads: a non-default wait (30 minutes, no
// unlimited) so a save that dropped the fields cannot pass for a carry.
const WAIT_FUSION = {
  id: 'fus_wait', name: 'Wait pair', description: '',
  lead: { providerId: 'prov', modelId: 'lead-m', effort: 'high' },
  sidekick: { providerId: 'prov', modelId: 'side-m' },
  waitTargetMinutes: 30, waitUnlimitedWithProgress: false,
  updatedAt: '2026-11-29T00:00:00Z',
};

beforeEach(() => {
  // The shim's Element lacks the onsubmit IDL attribute a browser form has;
  // without it Preact keys onSubmit 'Submit' and a dispatched submit finds
  // nothing (same patch settings/skills tests carry).
  Object.getPrototypeOf(doc.createElement('div')).onsubmit = null;
  doc.body.innerHTML = '';
  calls.length = 0;
  state.fusions = { items: [], status: 'ready', error: null };
  state.providers = { items: [provider('prov', 'Prov', [model('lead-m', 'Lead Model'), model('side-m', 'Side Model')])], status: 'ready', error: null };
  state.agents = { items: [], status: 'ready', error: null };
  state.agentModels = {};
  state.prefs = {};
  state.toasts = [];
  mockApi({
    'GET /api/fusions': { items: [] },
    'POST /api/fusions': (call) => ({ id: 'fus_new', ...call.body, updatedAt: '2026-11-30T00:00:00Z' }),
    'PUT /api/fusions/fus_wait': (call) => ({ ...WAIT_FUSION, ...call.body, updatedAt: '2026-11-30T00:00:00Z' }),
  });
});

const mountEditor = async (arg) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Fusions} arg=${arg} />`, host);
  await sleep(40);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

const waitInput = (host) => host.querySelector('input[id="fusion-wait-target"]');
const waitError = (host) => host.querySelector('[id="fusion-wait-error"]');
const waitBox = (host) => host.querySelector('button[role="checkbox"]');
const disclosure = (host, label) => [...host.querySelectorAll('details')]
  .find((d) => d.querySelector('summary')?.textContent.trim() === label);
const button = (root, text) => [...root.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const submitForm = (host) => host.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
// The shim has no value property until a test sets one; preact then writes
// the draft to the property instead of the attribute. Read whichever holds it.
const draft = (input) => input.value ?? input.getAttribute('value');
const setDraft = async (input, value) => {
  input.value = value;
  input.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(20);
};
const puts = () => calls.filter((c) => c.method === 'PUT' && c.url === '/api/fusions/fus_wait');
const posts = () => calls.filter((c) => c.method === 'POST' && c.url === '/api/fusions');

// seedWaitFusion loads the stored fusion and routes its reads and writes.
const seedWaitFusion = (put) => {
  state.fusions = { items: [WAIT_FUSION], status: 'ready', error: null };
  mockApi({
    'GET /api/fusions': { items: [WAIT_FUSION] },
    'PUT /api/fusions/fus_wait': put || ((call) => ({ ...WAIT_FUSION, ...call.body, updatedAt: '2026-11-30T00:00:00Z' })),
  });
};

// pickSide drives one side's model picker: open it, click the catalog row.
const pickSide = async (host, index, name) => {
  const triggers = host.querySelectorAll('button[aria-haspopup="dialog"]');
  assert.ok(triggers.length >= index + 1, 'the side pickers rendered');
  triggers[index].click();
  await sleep(40);
  const dialog = doc.querySelector('[role="dialog"]');
  assert.ok(dialog, 'the picker opened');
  const row = [...dialog.querySelectorAll('[data-model-row]')].find((el) => el.textContent.includes(name));
  assert.ok(row, `no model row named ${name}`);
  row.click();
  await sleep(40);
};

test('wait drafts parse only whole minutes from 1 to 1440, and the effective wait subtracts the margin from 5 minutes up', () => {
  assert.equal(parseWaitTarget('5'), 5);
  assert.equal(parseWaitTarget('1'), 1);
  assert.equal(parseWaitTarget('1440'), 1440);
  for (const bad of ['', '0', '00', '1441', '1.5', '-3', '+4', ' 5', '5 ', '5.0', 'abc', '٥']) {
    assert.equal(parseWaitTarget(bad), null, JSON.stringify(bad));
  }
  assert.equal(parseWaitTarget(5), null, 'a number is not a string draft');
  assert.equal(parseWaitTarget(null), null);
  assert.equal(waitEffectiveSeconds(1), 60);
  assert.equal(waitEffectiveSeconds(2), 120);
  assert.equal(waitEffectiveSeconds(3), 180);
  assert.equal(waitEffectiveSeconds(4), 240);
  assert.equal(waitEffectiveSeconds(5), 270);
  assert.equal(waitEffectiveSeconds(30), 1770);
  assert.equal(waitEffectiveSeconds(1440), 86370);
});

test('a new fusion drafts the default wait: 5 minutes, unlimited on, 270 seconds', async () => {
  const host = await mountEditor('new');
  try {
    const input = waitInput(host);
    assert.equal(draft(input), '5');
    assert.equal(input.getAttribute('aria-invalid'), null);
    assert.ok(input.parentElement.className.split(/\s+/).includes('w-full'), 'wait field copy spans the card');
    assert.ok(input.className.split(/\s+/).includes('w-28'), 'the numeric input stays compact');
    assert.ok(!input.className.split(/\s+/).includes('w-full'), 'the compact input does not stretch across the card');
    assert.ok(host.textContent.includes('Effective wait: 270 seconds'));
    await setDraft(input, '1');
    await sleep(20);
    assert.ok(host.textContent.includes('Effective wait: 60 seconds'), 'a 1-minute target keeps the full minute');
    await setDraft(input, '5');
    await sleep(20);
    assert.ok(host.textContent.includes('Effective wait: 270 seconds'));
    assert.equal(waitBox(host).getAttribute('aria-checked'), 'true');
    for (const text of [
      'Sidekick wait',
      'Target duration (minutes)',
      '1–1440 minutes. Under 5 minutes the wait uses the full target; from 5 minutes it ends 30 seconds early.',
      'Wait without a window when progress is supported',
      "Clients may time out sooner; cache hits aren't guaranteed.",
      'Reset wait settings',
      'About this setting',
      'How a fusion works',
    ]) assert.ok(host.textContent.includes(text), text);
    assert.ok(!host.textContent.includes('These settings apply to every thread'), 'the long scope paragraph is gone from the open page');
    assert.equal(input.getAttribute('aria-describedby'), 'fusion-wait-hint', 'the hint is linked before any error');
    for (const [label, content] of [
      ['How a fusion works', 'hands tasks to its sidekick'],
      ['About this setting', 'Applies to every thread using this fusion, starting with its next wait. It does not limit sidekick or critic work.'],
    ]) {
      const d = disclosure(host, label);
      assert.ok(d, `${label} disclosure rendered`);
      assert.equal(d.getAttribute('open'), null, `${label} starts closed`);
      assert.ok(d.textContent.includes(content), `${label} keeps its content on demand`);
    }
    const about = disclosure(host, 'About this setting');
    assert.ok(about.textContent.includes('With progress and the checkbox enabled, NusaShell does not release the wait periodically. Otherwise, it uses the effective wait. Inference time and provider behavior affect caching; shorter waits can cause more full-context reads.'));
    assert.equal(about.getAttribute('open'), null, 'the examples stay inside the initially closed disclosure');
    assert.ok(about.textContent.includes("For example, Claude API's default cache lifetime is 5 minutes; OpenAI's GPT-5.6 and later API models use 30 minutes by default. GLM's cache lifetime is not specified in its documentation. Harness settings and actual cache behavior may differ."), 'the qualified provider examples are inside the disclosure');
  } finally { unmount(host); }
});

test('the fusion help explains the flow in product language, without tool names', async () => {
  const host = await mountEditor('new');
  try {
    const help = disclosure(host, 'How a fusion works');
    assert.ok(help, 'help disclosure rendered');
    for (const sentence of [
      'The lead coordinates the work and hands tasks to its sidekick. The sidekick keeps its context between tasks and works in the same folders.',
      "You can open the sidekick's thread from the Sidekick row above the lead's composer. The row also shows whether it is working.",
      'When the sidekick or critic needs your permission, answer in its thread. The lead answers their questions when it can and brings decisions to you when needed. You can also answer questions in their threads.',
      'If you add a critic, it reviews the plan and the finished work and reports its findings to the lead. Small changes may skip review. Open its thread from the Critic row above the composer. If a review fails, the lead continues and tells you.',
    ]) assert.ok(help.textContent.includes(sentence), sentence);
    for (const tool of ['sidekick_wait', 'sidekick_answer', 'sidekick_stop', 'critic_wait', 'critic_answer', 'MCP'])
      assert.ok(!help.textContent.includes(tool), `help must not name ${tool}`);
    assert.equal(help.querySelectorAll('code').length, 0, 'no inline code in the help');
  } finally { unmount(host); }
});

test('creating a fusion sends the wait settings with the record', async () => {
  const host = await mountEditor('new');
  try {
    const name = host.querySelector('input[maxLength="40"]');
    name.value = 'Created pair';
    name.dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(20);
    await pickSide(host, 0, 'Lead Model');
    await pickSide(host, 1, 'Side Model');
    await setDraft(waitInput(host), '30');
    submitForm(host);
    await sleep(60);
    assert.equal(posts().length, 1, 'one create request');
    const body = posts()[0].body;
    assert.equal(body.name, 'Created pair');
    assert.equal(body.waitTargetMinutes, 30);
    assert.equal(body.waitUnlimitedWithProgress, true, 'the default unlimited survives untouched');
    assert.deepEqual(body.lead, { providerId: 'prov', modelId: 'lead-m', effort: '' });
    assert.deepEqual(body.sidekick, { providerId: 'prov', modelId: 'side-m', effort: '' });
  } finally { unmount(host); }
});

test('an existing fusion loads its wait settings and an untouched form is not dirty', async () => {
  seedWaitFusion();
  const host = await mountEditor('fus_wait');
  try {
    const input = waitInput(host);
    assert.equal(draft(input), '30');
    assert.equal(waitBox(host).getAttribute('aria-checked'), 'false', 'stored false is preserved, not defaulted');
    assert.ok(host.textContent.includes('Effective wait: 1770 seconds'));
    const save = button(host, 'Save');
    assert.notEqual(save.getAttribute('disabled'), null, 'nothing changed: Save stays off');
    await setDraft(input, '45');
    await sleep(20);
    assert.equal(save.getAttribute('disabled'), null, 'a wait edit makes the form dirty');
    submitForm(host);
    await sleep(60);
    assert.equal(puts().length, 1, 'one update request');
    assert.equal(puts()[0].body.waitTargetMinutes, 45);
    assert.equal(puts()[0].body.waitUnlimitedWithProgress, false, 'explicit false is sent, not dropped');
    assert.equal(puts()[0].body.updatedAt, WAIT_FUSION.updatedAt, 'the guard token rides along');
  } finally { unmount(host); }
});

test('invalid wait drafts block the save, keep their exact text, and clear the error once corrected', async () => {
  seedWaitFusion();
  const host = await mountEditor('fus_wait');
  try {
    const input = waitInput(host);
    for (const bad of ['0', '1441', '1.5', '']) {
      await setDraft(input, bad);
      submitForm(host);
      await sleep(30);
      assert.equal(draft(input), bad, `draft ${JSON.stringify(bad)} preserved`);
      const err = waitError(host);
      assert.ok(err, `error shown for ${JSON.stringify(bad)}`);
      assert.equal(err.textContent, 'Enter a whole number between 1 and 1440 minutes.');
      assert.equal(err.getAttribute('role'), 'alert');
      assert.equal(input.getAttribute('aria-invalid'), 'true');
      assert.ok(input.getAttribute('aria-describedby').includes('fusion-wait-error'), 'the error is linked to the field');
      assert.ok(!host.textContent.includes('Effective wait:'), 'no computed value for an invalid draft');
      assert.equal(puts().length, 0, 'no request left the page');
      await setDraft(input, '20');
      await sleep(20);
      assert.equal(waitError(host), null, 'the error clears as soon as the draft is valid');
      assert.equal(input.getAttribute('aria-invalid'), null);
      assert.equal(input.getAttribute('aria-describedby'), 'fusion-wait-hint');
      assert.ok(host.textContent.includes('Effective wait: 1170 seconds'));
    }
    assert.equal(puts().length, 0);
  } finally { unmount(host); }
});

test('a failed save keeps every wait draft', async () => {
  seedWaitFusion([500, { code: 'internal', detail: 'disk full' }]);
  const host = await mountEditor('fus_wait');
  try {
    const input = waitInput(host);
    await setDraft(input, '45');
    waitBox(host).click();
    await sleep(20);
    submitForm(host);
    await sleep(60);
    assert.equal(puts().length, 1);
    assert.ok(host.querySelector('p[role="alert"]'), 'the save error is on the page');
    assert.ok(host.textContent.includes('disk full'));
    assert.equal(draft(input), '45', 'the target draft survived');
    assert.equal(waitBox(host).getAttribute('aria-checked'), 'true', 'the checkbox draft survived');
    assert.equal(button(host, 'Save').getAttribute('disabled'), null, 'the form is usable again');
  } finally { unmount(host); }
});

test('a second submit while the save is in flight sends nothing', async () => {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  seedWaitFusion(async (call) => { await gate; return { ...WAIT_FUSION, ...call.body, updatedAt: '2026-11-30T00:00:00Z' }; });
  const host = await mountEditor('fus_wait');
  try {
    await setDraft(waitInput(host), '45');
    submitForm(host);
    await sleep(40);
    assert.equal(puts().length, 1, 'the first save is in flight');
    assert.notEqual(button(host, 'Save').getAttribute('disabled'), null, 'Save is disabled while busy');
    submitForm(host);
    await sleep(30);
    assert.equal(puts().length, 1, 'the duplicate submit was suppressed');
    release();
    await sleep(60);
    assert.equal(puts().length, 1);
  } finally { unmount(host); }
});

test('reset restores 5/true without saving, and the toggle keeps the target draft', async () => {
  seedWaitFusion();
  const host = await mountEditor('fus_wait');
  try {
    const input = waitInput(host);
    assert.equal(draft(input), '30');
    assert.equal(waitBox(host).getAttribute('aria-checked'), 'false');
    button(host, 'Reset wait settings').click();
    await sleep(20);
    assert.equal(draft(input), '5', 'reset restores the target default');
    assert.equal(waitBox(host).getAttribute('aria-checked'), 'true', 'reset restores the unlimited default');
    assert.ok(host.textContent.includes('Effective wait: 270 seconds'));
    assert.equal(puts().length, 0, 'reset is a draft change, not a save');
    assert.equal(button(host, 'Save').getAttribute('disabled'), null, 'the reset made the form dirty again');
    await setDraft(input, '12');
    waitBox(host).click();
    await sleep(20);
    assert.equal(waitBox(host).getAttribute('aria-checked'), 'false');
    assert.equal(draft(input), '12', 'toggling does not erase the target');
    assert.ok(host.textContent.includes('Effective wait: 690 seconds'));
  } finally { unmount(host); }
});

test('fusion delete confirmation names the 24-hour retained handoff', async () => {
  seedWaitFusion();
  state.confirm = null;
  const host = await mountEditor('fus_wait');
  try {
    button(host, 'Delete').click();
    await sleep(20);
    assert.equal(state.confirm?.title, 'Delete Wait pair?');
    assert.match(state.confirm?.body || '', /sidekick and critic threads leave the thread list/);
    assert.match(state.confirm?.body || '', /read or export for 24 hours before cleanup/);
    state.confirm.resolve(false);
    state.confirm = null;
  } finally {
    unmount(host);
  }
});

test('both fusion forms say why the lead wants a strong model and the sidekick a cheaper one', async () => {
  const phrases = [
    'Use a strong model: it judges, decides, and reviews, so its mistakes cost the most.',
    'A medium-to-low model that can code fits',
  ];
  const fresh = await mountEditor('new');
  try {
    for (const text of phrases) assert.ok(fresh.textContent.includes(text), `new form: ${text}`);
  } finally { unmount(fresh); }
  seedWaitFusion();
  const edit = await mountEditor('fus_wait');
  try {
    for (const text of phrases) assert.ok(edit.textContent.includes(text), `edit form: ${text}`);
  } finally { unmount(edit); }
});

// ---- the optional critic ----

const cardOf = (host, title) => [...host.querySelectorAll('div')].find((d) => /rounded-xl border border-line bg-panel px-4/.test(d.className || '')
  && d.querySelector('span')?.textContent.trim() === title);

test('the critic card says what the role does and is optional', async () => {
  const host = await mountEditor('new');
  try {
    const card = cardOf(host, 'Critic');
    for (const text of ['Reviews the plan and the finished change, and only reports: it is told not to change the project.',
      'Use a strong model from a different family than the sidekick', 'Optional']) {
      assert.ok(card.textContent.includes(text), text);
    }
    assert.ok(!card.textContent.includes('Required'), 'an empty critic reads as missing');
    assert.equal(button(card, 'Remove'), undefined, 'Remove shows with nothing to remove');
    assert.ok(!card.textContent.includes('Room'), 'the Room field waits for a picked critic');
  } finally { unmount(host); }
});

// ---- the critic's room setting ----

// The critic's Room field lives under its "How it runs": New room (the
// default) empties the critic's room before each review, Reuse room keeps
// the earlier ones. The choice is a draft field like any other — it makes
// the form dirty, rides the save body, and survives the critic's removal.
const roomSelect = (host) => {
  const card = cardOf(host, 'Critic');
  return card && [...card.querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === 'Room');
};
const pickRoom = async (host, value) => {
  const sel = roomSelect(host);
  assert.ok(sel?._slim, 'the Room select did not mount');
  sel._slim.events.afterChange([{ value }]);
  await sleep(30);
};

test('the critic Room field shows only with a critic, defaults to new, and saves its choice', async () => {
  const host = await mountEditor('new');
  try {
    // No critic picked: the card has no "How it runs" and no Room field.
    assert.equal(roomSelect(host), undefined, 'Room showed before a critic was picked');
    const name = host.querySelector('input[maxLength="40"]');
    name.value = 'Room pair';
    name.dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(20);
    await pickSide(host, 0, 'Lead Model');
    await pickSide(host, 1, 'Side Model');
    assert.equal(roomSelect(host), undefined, 'Room showed with no critic picked');
    await pickSide(host, 2, 'Side Model');
    await sleep(30);
    const sel = roomSelect(host);
    assert.ok(sel, 'the Room field never rendered with a critic picked');
    assert.equal(sel._value ?? sel.getAttribute('value'), 'new', 'the room defaults to new');
    assert.equal(sel._slim.render.main.main.getAttribute('aria-describedby'), 'fusion-critic-room-hint', 'the combobox is not tied to its hint');
    const card = cardOf(host, 'Critic');
    assert.ok(card.textContent.includes("Each review starts from nothing: the critic's room is emptied first"), 'the new-room hint is missing');
    // The choice alone makes the form dirty and rides the body.
    await pickRoom(host, 'reuse');
    assert.ok(card.textContent.includes('The critic keeps its earlier reviews'), 'the reuse hint did not follow the pick');
    submitForm(host);
    await sleep(60);
    assert.equal(posts().length, 1, 'one create request');
    assert.equal(posts()[0].body.criticRoom, 'reuse');
    assert.equal(posts()[0].body.critic.providerId, 'prov', 'the critic side rode along');
  } finally { unmount(host); }
});

test('an untouched room choice is not dirty, and removing the critic keeps the draft choice', async () => {
  const criticFusion = { ...WAIT_FUSION, id: 'fus_critic', name: 'Critic pair',
    critic: { providerId: 'prov', modelId: 'side-m' }, criticRoom: 'reuse' };
  state.fusions = { items: [criticFusion], status: 'ready', error: null };
  mockApi({
    'GET /api/fusions': { items: [criticFusion] },
    'PUT /api/fusions/fus_critic': (call) => ({ ...criticFusion, ...call.body, updatedAt: '2026-11-30T00:00:00Z' }),
  });
  const host = await mountEditor('fus_critic');
  try {
    const sel = roomSelect(host);
    assert.ok(sel, 'the Room field never rendered for a stored critic');
    assert.equal(sel._value ?? sel.getAttribute('value'), 'reuse', 'the stored room did not load');
    assert.ok(cardOf(host, 'Critic').textContent.includes('The critic keeps its earlier reviews'), 'the reuse hint is missing');
    assert.notEqual(button(host, 'Save').getAttribute('disabled'), null, 'an untouched room choice is not dirty');
    // Removing the critic keeps the room choice in the draft: the body
    // still sends criticRoom even though critic is gone.
    button(cardOf(host, 'Critic'), 'Remove').click();
    await sleep(30);
    assert.equal(roomSelect(host), undefined, 'Room stayed after the critic left');
    submitForm(host);
    await sleep(60);
    const puts = calls.filter((c) => c.method === 'PUT' && c.url === '/api/fusions/fus_critic');
    assert.equal(puts.length, 1, 'one update request');
    assert.equal(puts[0].body.critic, null, 'the critic was not removed');
    assert.equal(puts[0].body.criticRoom, 'reuse', 'the room choice did not survive the critic');
  } finally { unmount(host); }
});

test('a fusion saves without a critic, with one, and with the sidekick model as its critic', async () => {
  seedWaitFusion();
  let host = await mountEditor('fus_wait');
  try {
    await setDraft(waitInput(host), '31');
    submitForm(host);
    await sleep(60);
    assert.equal(puts()[0].body.critic, null, 'no critic was picked');
  } finally { unmount(host); }
  host = await mountEditor('fus_wait');
  try {
    await pickSide(host, 2, 'Side Model');
    submitForm(host);
    await sleep(60);
    assert.deepEqual(puts()[1].body.critic, { providerId: 'prov', modelId: 'side-m', effort: '' });
    assert.deepEqual(puts()[1].body.sidekick, { providerId: 'prov', modelId: 'side-m', effort: '' });
  } finally { unmount(host); }
});

test('a stored critic loads, shows in the list, and Remove clears it', async () => {
  const stored = { ...WAIT_FUSION, critic: { providerId: 'prov', modelId: 'gone-m', effort: 'high' } };
  state.fusions = { items: [stored], status: 'ready', error: null };
  mockApi({ 'GET /api/fusions': { items: [stored] }, 'PUT /api/fusions/fus_wait': (call) => ({ ...stored, ...call.body }) });
  const list = await mountEditor('');
  try { assert.ok(/Critic.*gone-m \(not found\)/.test(list.textContent), 'the list hides the critic'); } finally { unmount(list); }
  const host = await mountEditor('fus_wait');
  try {
    assert.notEqual(button(host, 'Save').getAttribute('disabled'), null, 'an untouched critic makes the form dirty');
    const card = cardOf(host, 'Critic');
    assert.ok(card.textContent.includes('Not found any more'), 'a model that is gone is not reported');
    button(card, 'Remove').click();
    await sleep(20);
    assert.equal(button(host, 'Save').getAttribute('disabled'), null, 'removing the critic is a change');
    submitForm(host);
    await sleep(60);
    assert.equal(puts()[0].body.critic, null);
  } finally { unmount(host); }
});
