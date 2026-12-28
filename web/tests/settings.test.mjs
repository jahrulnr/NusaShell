// Settings → Models: the one consent switch behind read_media, and the body a
// model picker writes for its role. Both are promises the server enforces —
// the leaf is a JSON boolean, and a role without an effort has no such leaf —
// so the tests hold the page to the wire, not to its own copy of the rules.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { errorText } from '../lib/api.js';
import { fallbackHint, readingConsent, roleLeaves, rolePatch, setReadingConsent, setRoleEffort } from '../lib/settings.js';
import { Models, ROLES, rolePicker } from '../components/models.js';

installDOM();

const { SettingsView, SettingField } = await import('../components/settings.js');
const { FIELDS } = await import('../lib/settings-fields.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const switchButton = (label) => [...doc.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === label);

const role = (id) => ROLES.find((r) => r.id === id);

test('an unset consent is off, and only a JSON true turns it on', () => {
  assert.equal(readingConsent(undefined), false, 'the page before the document arrives');
  assert.equal(readingConsent({}), false);
  assert.equal(readingConsent({ media: {} }), false);
  assert.equal(readingConsent({ media: { reading_consent: false } }), false);
  assert.equal(readingConsent({ media: { reading_consent: 'true' } }), false, 'a string is not consent');
  assert.equal(readingConsent({ media: { reading_consent: true } }), true);
});

test('the switch writes a JSON boolean, never the word', async () => {
  mockApi({ 'PATCH /api/settings': (call) => [200, { media: { reading_consent: call.body.values['media.reading_consent'] } }] });

  const on = await setReadingConsent(true);
  const wrote = calls.find((c) => c.method === 'PATCH');
  assert.deepEqual(wrote.body, { values: { 'media.reading_consent': true } });
  assert.equal(typeof wrote.body.values['media.reading_consent'], 'boolean', 'the string "true" is refused with a 400');
  assert.equal(readingConsent(on), true, 'the page follows the document the write answered with');

  await setReadingConsent(false);
  assert.deepEqual(calls.at(-1).body, { values: { 'media.reading_consent': false } });
});

// The switch shows the document the server holds, so a refused write must not
// move it: the error says why, and the value under the switch stays the old
// one — the page never claims a consent the server did not store.
test('a refused write answers the server’s reason and leaves the switch as it was', async () => {
  mockApi({
    'PATCH /api/settings': [400, { code: 'invalid_argument', detail: 'media.reading_consent: value must be a non-null JSON literal' }],
  });
  const doc = { media: { reading_consent: false }, models: { vision: { provider: '', model: '' } } };
  const shown = JSON.stringify(doc);

  let shownError = null;
  try {
    const answered = await setReadingConsent(true);
    doc.media = answered.media;
  } catch (e) { shownError = errorText(e); }

  assert.match(shownError ?? '', /non-null JSON literal/);
  assert.equal(readingConsent(doc), false, 'the switch still reads the value the server kept');
  assert.equal(JSON.stringify(doc), shown, 'nothing was written locally either');
});

// A picker writes one atomic change, so every key in it must be a leaf the
// server knows. Vision holds a provider and a model and nothing else: an agent
// or an effort would be refused, and the model would be lost with it.
test('the vision picker writes a provider and a model, and nothing its role cannot hold', () => {
  const vision = role('vision');
  assert.deepEqual(vision.kinds, ['text'], 'a vision model is a text model that can look, not a kind of its own');
  assert.equal(vision.needs, 'image', 'and the image input is the capability it needs');
  assert.equal(vision.agents, undefined, 'only a thread can run on an agent');
  assert.equal(vision.effort, undefined, 'an effort is for the thread-opening roles');

  assert.deepEqual(rolePatch(vision, { agent: '', provider: 'openrouter', model: 'google/gemini-2.0-flash-001' }), {
    'models.vision.provider': 'openrouter',
    'models.vision.model': 'google/gemini-2.0-flash-001',
  });
  // clearing a role sends no effort leaf either — the other non-effort roles
  // would otherwise lose their own write to a 400
  assert.deepEqual(rolePatch(vision, { agent: '', provider: '', model: '' }), {
    'models.vision.provider': '',
    'models.vision.model': '',
  });
  assert.deepEqual(rolePatch(role('transcription'), { agent: '', provider: '', model: '' }), {
    'models.transcription.provider': '',
    'models.transcription.model': '',
  });
});

test('the roles that do take an effort still write one, and clear it when it cannot apply', () => {
  const threads = role('threads');
  assert.equal(threads.agents, true);
  assert.equal(threads.effort, true);
  // an agent carries its own effort, so the role's leaf is cleared with it
  assert.deepEqual(rolePatch(threads, { agent: 'claude', provider: '', model: '' }), {
    'models.threads.provider': '',
    'models.threads.model': '',
    'models.threads.agent': 'claude',
    'models.threads.effort': '',
    'models.threads.fusion': '',
  });
  // a model keeps whatever effort is stored; the effort select writes its own
  assert.deepEqual(rolePatch(threads, { agent: '', provider: 'p', model: 'm' }), {
    'models.threads.provider': 'p',
    'models.threads.model': 'm',
    'models.threads.agent': '',
    'models.threads.fusion': '',
  });
});

// A fusion is the threads role's third binding: picking one writes its leaf
// and blanks every runtime leaf in the same atomic patch, and picking any
// runtime — or Off — clears the fusion leaf the same way.
test('the threads picker writes a fusion atomically, and any runtime pick clears it', () => {
  const threads = role('threads');
  assert.deepEqual(rolePatch(threads, { fusion: 'pair', agent: '', provider: '', model: '' }), {
    'models.threads.provider': '',
    'models.threads.model': '',
    'models.threads.agent': '',
    'models.threads.effort': '',
    'models.threads.fusion': 'pair',
  });
  for (const next of [
    { agent: 'claude', provider: '', model: '', fusion: '' },
    { agent: '', provider: 'p', model: 'm', fusion: '' },
    { agent: '', provider: '', model: '', fusion: '' },
  ]) {
    assert.equal(rolePatch(threads, next)['models.threads.fusion'], '', `a runtime pick clears the fusion: ${JSON.stringify(next)}`);
  }
  // a role that takes no fusion writes no such leaf, whatever it is handed
  assert.equal(rolePatch(role('chat'), { agent: '', provider: 'p', model: 'm', fusion: 'pair' })['models.chat.fusion'], undefined);
});

// One place decides which leaves a role may write, and both writers read it:
// the model picker and the effort select. An effort select offered for a role
// the server does not know would fail its own write, after the model change.
test('a role without an effort leaf writes none, from either select', async () => {
  mockApi({ 'PATCH /api/settings': () => [200, { models: { threads: {} } }] });
  calls.length = 0;

  const vision = role('vision');
  assert.deepEqual(roleLeaves(vision), ['models.vision.provider', 'models.vision.model']);
  assert.equal(setRoleEffort(vision, 'high'), null, 'no leaf, no request');
  assert.equal(calls.filter((c) => c.method === 'PATCH').length, 0);

  const threads = role('threads');
  assert.deepEqual(roleLeaves(threads), ['models.threads.provider', 'models.threads.model', 'models.threads.agent', 'models.threads.effort', 'models.threads.fusion']);
  await setRoleEffort(threads, 'high');
  assert.deepEqual(calls.at(-1).body, { values: { 'models.threads.effort': 'high' } });
  await setRoleEffort(threads, '');
  assert.deepEqual(calls.at(-1).body, { values: { 'models.threads.effort': '' } }, 'provider default clears it');
});

// A vision model is a text model that accepts an image, so the picker asks the
// catalog for that capability instead of a model type the server does not have.
// A model that exists but does not fit stays visible when it is the assigned
// one: "(not found)" would say the catalog lost a model it still holds.
test('the vision picker offers text models that take an image, and nothing else', () => {
  const providers = [{ id: 'openrouter', name: 'OpenRouter', models: [
    { id: 'seer', name: 'Seer', modelType: 'text', inputModalities: ['text', 'image'] },
    { id: 'blind', name: 'Blind', modelType: 'text', inputModalities: ['text'] },
    { id: 'embed', name: 'Embed', modelType: 'embedding', inputModalities: ['text', 'image'] },
    { id: 'plain', name: 'Plain', inputModalities: ['text', 'image'] },
    { id: 'nothing', name: 'Nothing', inputModalities: [] },
  ] }];
  const options = rolePicker(role('vision'), providers, [], null);
  assert.deepEqual(options.flatMap((o) => o.options || [o]).map((o) => o.text), ['Off', 'Seer · No price listed', 'Plain · No price listed'],
    'a text model that can see, declared or untyped; never an embedding');
});

test('an assigned vision model the filter leaves out still reads as itself', () => {
  const providers = [{ id: 'openrouter', name: 'OpenRouter', models: [
    { id: 'blind', name: 'Blind', modelType: 'text', inputModalities: ['text'] },
    { id: 'seer', name: 'Seer', modelType: 'text', inputModalities: ['image'] },
  ] }];
  const assigned = rolePicker(role('vision'), providers, [], { provider: 'openrouter', model: 'blind' });
  const shown = assigned.at(-1);
  assert.equal(shown.text, 'OpenRouter · Blind · No price listed', 'its own name, no invented (not found)');
  assert.ok(!assigned.slice(0, -1).some((o) => o.options?.some((x) => x.text === 'Blind')), 'and the filter still leaves it out of the list');

  // the model this role names but the catalog no longer has says so
  const gone = rolePicker(role('vision'), providers, [], { provider: 'openrouter', model: 'retired' }).at(-1);
  assert.equal(gone.text, 'openrouter · retired (not found)');
});

// The threads role takes a fusion as a third binding: the picker offers the
// catalog's own fusions under their own group, and no other role ever does.
// An assigned fusion the offered list lost stays selectable — "(no longer
// offered)" only once a ready catalog proves it gone, never while the list
// is still loading or after a failed read.
test('the threads picker offers fusions, and only the threads role', () => {
  const catalog = { status: 'ready', items: [{ id: 'fusion_pair', name: 'Pair' }] };
  const threads = rolePicker(role('threads'), [], [], null, catalog);
  const group = threads.find((o) => o.label === 'Fusions');
  assert.deepEqual(group?.options, [{ value: 'f:fusion_pair', text: 'Pair' }]);
  assert.ok(!rolePicker(role('chat'), [], [{ id: 'a1', name: 'A1' }], null, catalog)
    .some((o) => o.label === 'Fusions' || o.options?.some((x) => String(x.value).startsWith('f:'))),
    'the chat role never shows a fusion choice');

  // assigned but absent from a ready catalog: proven gone
  const gone = rolePicker(role('threads'), [], [], { fusion: 'fusion_gone', agent: '', provider: '', model: '' }, catalog).at(-1);
  assert.deepEqual(gone, { value: 'f:fusion_gone', text: 'fusion_gone (no longer offered)' });
  // the same assignment while the catalog is unproven reads as itself —
  // loading has read nothing yet, and a failed reload keeps the last-known
  // items on offer without proving the assigned one gone
  const pending = rolePicker(role('threads'), [], [], { fusion: 'fusion_gone', agent: '', provider: '', model: '' },
    { status: 'loading', items: [], error: null }).at(-1);
  assert.deepEqual(pending, { value: 'f:fusion_gone', text: 'fusion_gone' }, 'loading does not prove absence');
  const stale = rolePicker(role('threads'), [], [], { fusion: 'fusion_gone', agent: '', provider: '', model: '' },
    { status: 'error', items: catalog.items, error: 'boom' });
  assert.deepEqual(stale.at(-1), { value: 'f:fusion_gone', text: 'fusion_gone' }, 'error does not prove absence');
  assert.ok(stale.some((o) => o.options?.some((x) => x.value === 'f:fusion_pair')), 'the last-known items stay offered');
  // and a catalog that never read offers nothing at all
  assert.ok(!rolePicker(role('threads'), [], [], null, { status: 'error', items: [], error: 'boom' })
    .some((o) => o.label === 'Fusions'), 'a failed first read invents no fusion options');
});

// ---------- the skill roles (#368) ----------

// The skill review pass and the skill builder room keep their model picks
// under skills.*, not models.* — rolePath is what lets one picker write both
// shapes. clearsAgent keeps the agent leaf in every pick so a CLI-set agent
// is cleared by the next choice, the empty "Same as …" one included.
test('the skill roles write their skills.* leaves and clear the agent on every pick', () => {
  const review = role('skill-review');
  const builder = role('skill-builder');
  assert.equal(review.path, 'skills.review.model');
  assert.equal(builder.path, 'skills.builder.model');
  assert.equal(review.clearsAgent, true);
  assert.equal(builder.clearsAgent, true);
  assert.deepEqual(roleLeaves(review),
    ['skills.review.model.provider', 'skills.review.model.model', 'skills.review.model.agent']);
  assert.deepEqual(roleLeaves(builder),
    ['skills.builder.model.provider', 'skills.builder.model.model', 'skills.builder.model.agent']);
  assert.deepEqual(rolePatch(review, { agent: '', provider: 'or', model: 'm1', fusion: '' }), {
    'skills.review.model.provider': 'or',
    'skills.review.model.model': 'm1',
    'skills.review.model.agent': '',
  });
  assert.deepEqual(rolePatch(builder, { agent: '', provider: '', model: '', fusion: '' }), {
    'skills.builder.model.provider': '',
    'skills.builder.model.model': '',
    'skills.builder.model.agent': '',
  });
  // No effort or fusion leaf exists for them, so neither select writes one.
  assert.equal(setRoleEffort(review, 'high'), null, 'the skill roles take no effort');
  assert.equal(rolePatch(review, { agent: '', provider: 'or', model: 'm1' })['skills.review.model.effort'], undefined);
});

// fallbackHint answers what a fallback role really runs on. warn marks the
// states that cannot run; the "now using" answer stays faint. Order matters:
// the role's own agent beats its own model, and the fallback's agent beats
// its model.
test('fallbackHint names the model a fallback role runs on, or why none can', () => {
  const review = role('skill-review');
  const builder = role('skill-builder');

  // a role with no fallback never hints
  assert.equal(fallbackHint(role('utility'), {}), null);

  // (a) the role's own agent is stored but cannot serve it
  assert.deepEqual(fallbackHint(review, { skills: { review: { model: { agent: 'claude' } } } }),
    { warn: true, text: 'An agent cannot run this. Pick a model, or choose “Same as Utility” to clear it.' });
  assert.deepEqual(fallbackHint(builder, { skills: { builder: { model: { agent: 'claude' } } } }),
    { warn: true, text: 'An agent cannot run this. Pick a model, or choose “Same as Chat channels” to clear it.' });

  // (b) the role's own provider+model answers for itself — nothing to say
  assert.equal(fallbackHint(review, { skills: { review: { model: { provider: 'or', model: 'm1' } } } }), null);

  // (c) the fallback is an agent — it cannot serve the skills jobs either
  assert.deepEqual(fallbackHint(review, { models: { utility: { agent: 'claude' } } }),
    { warn: true, text: 'Utility is an agent, which cannot run this. Pick a model here.' });

  // (d) the fallback's provider model is what runs — the quiet answer
  assert.deepEqual(fallbackHint(review, { models: { utility: { provider: 'or', model: 'm1' } } }),
    { warn: false, text: 'Now using or / m1, from Utility.' });
  assert.deepEqual(fallbackHint(builder, { models: { chat: { provider: 'or', model: 'm2' } } }),
    { warn: false, text: 'Now using or / m2, from Chat channels.' });

  // (e) the fallback has no model either — name what stops
  assert.deepEqual(fallbackHint(review, {}),
    { warn: true, text: 'Utility has no model, so skill review does not run. Pick a model here or for Utility.' });
  assert.deepEqual(fallbackHint(builder, { models: { chat: {} } }),
    { warn: true, text: 'Chat channels has no model, so skill builds do not start. Pick a model here or for Chat channels.' });
});

// Settings → Notifications: the category rows come from the server's
// status list — the page holds no copy of the set — and each toggle writes
// its own notifications.events.<id> leaf. The sidekick row is the ordinary
// settings leaf, bound like notifications.desktop.
test('the Notifications card renders server categories and writes their leaves', async () => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.projects = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section: 'notifications' };
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/settings': { notifications: { desktop: 'on', sidekick: 'off' } },
    'GET /api/notifications': {
      enabled: true, available: true, backend: 'notify-send', sidekick: false,
      categories: [
        { id: 'reply_ready', on: true },
        { id: 'approval', on: true },
        { id: 'turn_failed', on: false },
        { id: 'moon_landing', on: true },
        { id: 'test', on: true },
      ],
    },
    'PATCH /api/settings': (call) => [200, { notifications: call.body.values }],
  });
  calls.length = 0;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${SettingsView} />`, host);
    await until(() => switchButton('Approval needed'), 'the category rows did not render');
    // One row per server entry under its own name; an event this page does not
    // know yet is named by its id, and the test event is the Test button's.
    for (const label of ['Reply ready', 'Approval needed', 'Turn failed', 'Moon landing']) {
      assert.ok(switchButton(label), `missing row for ${label}`);
    }
    assert.equal(switchButton('Test'), undefined, 'the test event has a switch');
    assert.ok(doc.body.textContent.includes('An agent asks for permission to go on.'), 'the event is not explained');
    assert.equal(switchButton('Turn failed').getAttribute('aria-checked'), 'false');
    assert.equal(switchButton('Approval needed').getAttribute('aria-checked'), 'true');
    assert.ok(switchButton('Sidekick and worker turns'), 'the sidekick row is missing');
    assert.equal(switchButton('Sidekick and worker turns').getAttribute('aria-checked'), 'false');

    switchButton('Approval needed').click();
    await until(() => calls.some((c) => c.method === 'PATCH'), 'the toggle wrote nothing');
    assert.deepEqual(calls.find((c) => c.method === 'PATCH').body,
      { values: { 'notifications.events.approval': 'off' } });

    switchButton('Sidekick and worker turns').click();
    await until(() => calls.filter((c) => c.method === 'PATCH').length === 2, 'the sidekick toggle wrote nothing');
    assert.deepEqual(calls.at(-1).body, { values: { 'notifications.sidekick': 'on' } });
  } finally {
    render(null, host);
    host.remove();
  }
});

// Settings → Providers: the dialog shows each model's provenance exactly as
// the server sent it — owner for a hand-entered id, catalog for an import,
// nothing for a row that never carried the flag — and a refresh or save names
// only the counts it imported and pruned, never the ids.
test('the provider dialog badges provenance and reports prune counts, not ids', async () => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.projects = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section: 'providers', arg: 'or' };
  const prov = {
    id: 'or', name: 'OpenRouter', style: 'completion', endpoint: 'https://openrouter.ai/api/v1',
    stream: true, credential: { kind: 'none', state: 'unset' }, signInSupported: false,
    models: [
      { id: 'mine', name: 'Mine', addedBy: 'owner' },
      { id: 'cat', name: 'Cat', addedBy: 'api' },
      { id: 'fresh', name: 'Fresh' },
    ],
  };
  state.providers = { items: [prov], status: 'ready', error: null };
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/providers': { data: [prov] },
    'POST /api/providers/or/import-models': (() => {
      let n = 0;
      return () => {
        n += 1;
        const removed = n === 1 ? ['old-m', 'older-m'] : ['old-m'];
        return {
          id: 'or', name: 'OpenRouter', style: 'completion', endpoint: 'https://openrouter.ai/api/v1',
          stream: true, credential: { kind: 'none', state: 'unset' }, signInSupported: false, broken: false, aggregator: '',
          models: [
            { id: 'cat', name: 'Cat', addedBy: 'api' },
            { id: 'new-m', name: 'New', addedBy: 'api' },
          ],
          added: n === 1 ? ['new-m'] : [], removed,
        };
      };
    })(),
    'PUT /api/providers/or': (call) => [200, {
      id: 'or', name: 'OpenRouter', ...call.body,
      added: Array.from({ length: 369 }, (_, i) => `imp-${i}`),
      removed: Array.from({ length: 740 }, (_, i) => `rm-${i}`),
    }],
  });
  calls.length = 0;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${SettingsView} />`, host);
    await until(() => [...doc.querySelectorAll('span')].some((el) => el.textContent === 'owner'), 'the provenance badges did not render');
    const badges = [...doc.querySelectorAll('span')].map((el) => el.textContent).filter((t) => t === 'owner' || t === 'catalog');
    assert.deepEqual(badges.sort(), ['catalog', 'owner'], 'owner and api rows badge; a row without the flag does not');

    const refreshBtn = [...doc.querySelectorAll('button')].find((el) => el.textContent.includes('Refresh from provider'));
    assert.ok(refreshBtn, 'the refresh button is missing');
    refreshBtn.click();
    await until(() => doc.body.textContent.includes('Removed 2 stale models.'), 'the refresh note did not report the prune count');
    assert.ok(doc.body.textContent.includes('Imported 1 new model.'), 'the refresh note lost the added count');
    assert.ok(!doc.body.textContent.includes('old-m,'), 'the refresh note still lists pruned ids');

    // A second refresh with a single pruned model uses the singular.
    refreshBtn.click();
    await until(() => doc.body.textContent.includes('Removed 1 stale model.') && !doc.body.textContent.includes('Removed 2 stale models.'),
      'the singular refresh note never rendered');

    const saveBtn = [...doc.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Save');
    assert.ok(saveBtn, 'the save button is missing');
    saveBtn.click();
    await until(() => calls.some((c) => c.method === 'PUT'), 'the provider was not saved');
    await until(() => state.toasts.some((t) => t.message.includes('removed 740 stale models')), 'the save toast did not report the prune count');
    const saved = state.toasts.find((t) => t.message.includes('removed 740 stale models'));
    assert.equal(saved.message, 'Saved OpenRouter · imported 369 models · removed 740 stale models.');
    assert.equal(saved.ms, 3500, 'with no id list to read the toast keeps the default duration');
    assert.equal(saved.wide, true, 'the count toast asks for the wide desktop cap');
    assert.ok(!saved.message.includes('rm-'), 'the save toast still lists pruned ids');
  } finally {
    render(null, host);
    host.remove();
  }
});

// Settings → General → Server: a write whose candidate would require a
// login with no owner password is refused 409 owner_password_required;
// the page answers with the password dialog, and a successful set sends
// the exact refused leaf again.
const mountGeneral = async () => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  // The shim's Element lacks the onsubmit IDL attribute a browser form
  // has; without it Preact keys the handler 'Submit' and a dispatched
  // submit finds nothing.
  proto.onsubmit = null;
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.projects = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section: 'server' };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => [...doc.querySelectorAll('input')].some((el) => el.getAttribute('aria-label') === 'Listen address'), 'the Server fields did not render');
  return { input: [...doc.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === 'Listen address'), host };
};
const typeAndCommit = (input, value) => {
  input.value = value;
  input.dispatchEvent(new Ev('input', { bubbles: true }));
  const enter = new Ev('keydown', { bubbles: true });
  enter.key = 'Enter';
  input.dispatchEvent(enter);
};

test('a refused server write asks for the owner password, then retries the leaf', async () => {
  let patchCount = 0;
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/settings': { server: { port: 10994, bind: '127.0.0.1', hosts: ['127.0.0.1', 'localhost'], public_url: '' } },
    'GET /api/notifications': { enabled: true, available: true, backend: 'x', sidekick: false, categories: [] },
    'PATCH /api/settings': () => patchCount++ === 0
      ? [409, { code: 'owner_password_required', detail: 'this change makes the server require a login but no owner password is set — set one first' }]
      : [200, { server: { bind: '0.0.0.0' } }],
    'POST /api/owner/password': [200, { required: false, authenticated: true, hasPassword: true }],
  });
  calls.length = 0;
  const { input, host } = await mountGeneral();
  try {
    typeAndCommit(input, '0.0.0.0');
    await until(() => patchCount === 1, 'the refused write never reached the server');

    // The dialog opens with the server's reason, and asks for the new
    // password twice — no current one, none is set.
    await until(() => doc.body.textContent.includes('Repeat the new password'), 'the password dialog did not open');
    assert.ok(doc.body.textContent.includes('owner password'), 'the dialog lost the refusal reason');
    const pwInputs = [...doc.querySelectorAll('input[autocomplete="new-password"]')];
    assert.equal(pwInputs.length, 2, 'the dialog asks for the new password twice');
    // The fields are controlled and each input handler closes over the
    // last render's state: let Preact flush between the two fields or
    // the second write would drop the first.
    pwInputs[0].value = 'owner-pw-1';
    pwInputs[0].dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(20);
    pwInputs[1].value = 'owner-pw-1';
    pwInputs[1].dispatchEvent(new Ev('input', { bubbles: true }));
    await sleep(20);
    const dlgForm = [...doc.querySelectorAll('form')].find((f) => f.textContent.includes('New password'));
    dlgForm.dispatchEvent(new Ev('submit', { bubbles: true }));

    await until(() => patchCount === 2, 'the refused leaf was not retried');
    const posts = calls.filter((c) => c.method === 'POST' && c.url === '/api/owner/password');
    assert.equal(posts.length, 1, 'the password was not set once');
    assert.equal(posts[0].body.new, 'owner-pw-1');
    const patches = calls.filter((c) => c.method === 'PATCH');
    assert.equal(patches.length, 2);
    assert.deepEqual(patches[1].body, { values: { 'server.bind': '0.0.0.0' } }, 'the retry sends the exact refused leaf');
    await until(() => !doc.body.textContent.includes('Repeat the new password'), 'the dialog stayed open');
  } finally {
    render(null, host);
    host.remove();
  }
});

// A 409 that means something else is not the password dialog's business:
// it stays the field's own error and nothing is retried.
test('an unrelated 409 stays the field error and opens no dialog', async () => {
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/settings': { server: { port: 10994, bind: '127.0.0.1', hosts: ['127.0.0.1'], public_url: '' } },
    'GET /api/notifications': { enabled: true, available: true, backend: 'x', sidekick: false, categories: [] },
    'PATCH /api/settings': [409, { code: 'conflict', detail: 'the project was changed since you opened it' }],
  });
  calls.length = 0;
  const { input, host } = await mountGeneral();
  try {
    typeAndCommit(input, '0.0.0.0');
    await until(() => calls.some((c) => c.method === 'PATCH'), 'the write never reached the server');
    await until(() => doc.body.textContent.includes('the project was changed'), 'the refusal was not shown');
    assert.ok(!doc.body.textContent.includes('Repeat the new password'), 'an unrelated 409 opened the password dialog');
    assert.equal(calls.filter((c) => c.method === 'PATCH').length, 1, 'nothing was retried');
  } finally {
    render(null, host);
    host.remove();
  }
});

// Cancelling the password dialog keeps the typed draft and sends
// nothing: the refused leaf is never written, and the field still shows
// what the owner typed beside the refusal.
test('cancelling the password dialog keeps the draft and sends nothing', async () => {
  let patchCount = 0;
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/settings': { server: { port: 10994, bind: '127.0.0.1', hosts: ['127.0.0.1'], public_url: '' } },
    'GET /api/notifications': { enabled: true, available: true, backend: 'x', sidekick: false, categories: [] },
    'PATCH /api/settings': () => (++patchCount, [409, { code: 'owner_password_required', detail: 'this change makes the server require a login but no owner password is set — set one first' }]),
    'POST /api/owner/password': [200, { required: false, authenticated: true, hasPassword: true }],
  });
  calls.length = 0;
  const { input, host } = await mountGeneral();
  try {
    typeAndCommit(input, '0.0.0.0');
    await until(() => doc.body.textContent.includes('Repeat the new password'), 'the password dialog did not open');
    const cancel = [...doc.querySelectorAll('button')].find((el) => el.textContent.trim() === 'Cancel');
    assert.ok(cancel, 'the dialog has no cancel');
    cancel.click();
    await until(() => !doc.body.textContent.includes('Repeat the new password'), 'the dialog stayed open');
    assert.equal(patchCount, 1, 'the refused leaf was retried without a password');
    assert.equal(calls.filter((c) => c.method === 'POST').length, 0, 'a password was set anyway');
    assert.equal(input.value, '0.0.0.0', 'the draft was lost');
    assert.ok(doc.body.textContent.includes('owner password'), 'the refusal reason disappeared with the dialog');
  } finally {
    render(null, host);
    host.remove();
  }
});

// Enter and blur are both commit triggers, and either can land while a
// write is still in flight. The field guards the pending window: a
// second commit sends nothing, and the draft the owner typed stays.
test('a second commit while a write is pending sends nothing', async () => {
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/settings': { server: { port: 10994, bind: '127.0.0.1', hosts: ['127.0.0.1'], public_url: '' } },
    'GET /api/notifications': { enabled: true, available: true, backend: 'x', sidekick: false, categories: [] },
    'PATCH /api/settings': async () => { await gate; return [200, { server: { bind: '0.0.0.0' } }]; },
  });
  calls.length = 0;
  const { input, host } = await mountGeneral();
  try {
    typeAndCommit(input, '0.0.0.0');
    await until(() => calls.some((c) => c.method === 'PATCH'), 'the first write never reached the server');

    // While that PATCH is still pending, commit again two ways — a
    // fresh Enter and a blur — each carrying a different value.
    input.value = '192.168.1.1';
    input.dispatchEvent(new Ev('input', { bubbles: true }));
    const enter = new Ev('keydown', { bubbles: true });
    enter.key = 'Enter';
    input.dispatchEvent(enter);
    input.dispatchEvent(new Ev('focusout', { bubbles: true }));
    await sleep(30);
    assert.equal(calls.filter((c) => c.method === 'PATCH').length, 1, 'a pending write let a second PATCH through');
    assert.equal(input.value, '192.168.1.1', 'the draft was lost while pending');

    release();
    await until(() => calls.filter((c) => c.method === 'PATCH').length === 1 && !doc.body.textContent.includes('Saving'), 'the pending write never settled');
  } finally {
    release?.();
    render(null, host);
    host.remove();
  }
});

// The idle-compaction switch sits right after the prompt cache it works with;
// the keep-alive switch follows it, and the two tuning values are among the
// Advanced ones of the same tab.
test('idle compaction follows the prompt cache, keep-alive follows it, tuning sits under Advanced', () => {
  const group = (name) => FIELDS.find((g) => g.tab === 'conversation' && g.group === name);
  const context = group('Context').items.map((f) => f.key);
  assert.equal(context[context.indexOf('conversation.prompt_cache_ttl') + 1], 'conversation.idle_compact');
  assert.equal(context[context.indexOf('conversation.idle_compact') + 1], 'conversation.cache_keep_alive');
  assert.equal(group('Advanced').advanced, true);
  const advanced = group('Advanced').items.map((f) => f.key);
  assert.ok(advanced.includes('conversation.idle_compact_lead'));
  assert.ok(advanced.includes('conversation.idle_compact_min_tokens'));
});

// The onoff leaf is the same checkbox row a bool gets, but the wire value is
// the token pair the server stores — "on"/"off", never a boolean. The box
// reads "on" as checked and writes the token back on a flip.
const onoffField = { key: 'conversation.idle_compact', label: 'Compact idle threads before the cache expires', desc: '', type: 'onoff' };
const onoffSwitch = (host) => host.querySelector('[role="switch"]');
const mountOnOff = async (value) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingField} field=${onoffField} value=${value} onSaved=${() => {}} />`, host);
  await until(() => onoffSwitch(host) !== null, 'the onoff switch did not render');
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

test('an onoff leaf reads "on" as checked and "off" as unchecked', async () => {
  let host = await mountOnOff('on');
  try {
    assert.equal(onoffSwitch(host).getAttribute('aria-checked'), 'true', '"on" did not render checked');
  } finally { unmount(host); }
  host = await mountOnOff('off');
  try {
    assert.equal(onoffSwitch(host).getAttribute('aria-checked'), 'false', '"off" did not render unchecked');
  } finally { unmount(host); }
});

test('flipping an onoff leaf writes the on/off token, not a boolean', async () => {
  mockApi({ 'PATCH /api/settings': [200, { conversation: { idle_compact: 'off' } }] });
  const host = await mountOnOff('on');
  try {
    onoffSwitch(host).click();
    await until(() => calls.some((c) => c.method === 'PATCH'), 'the untick never reached the server');
    assert.deepEqual(calls.find((c) => c.method === 'PATCH').body, { values: { 'conversation.idle_compact': 'off' } }, 'unticking did not write "off"');
  } finally { unmount(host); }

  const host2 = await mountOnOff('off');
  try {
    onoffSwitch(host2).click();
    await until(() => calls.filter((c) => c.method === 'PATCH').length === 2, 'the tick never reached the server');
    assert.deepEqual(calls.at(-1).body, { values: { 'conversation.idle_compact': 'on' } }, 'ticking did not write "on"');
  } finally { unmount(host2); }
});

// The keep-alive leaf is the same onoff row under its own key: switching it
// off writes {"conversation.cache_keep_alive":"off"}.
test('switching cache keep-alive off writes its own off token', async () => {
  const keepAliveField = { key: 'conversation.cache_keep_alive', label: 'Keep the cache warm during background work', desc: '', type: 'onoff' };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  mockApi({ 'PATCH /api/settings': [200, { conversation: { cache_keep_alive: 'off' } }] });
  try {
    render(html`<${SettingField} field=${keepAliveField} value="on" onSaved=${() => {}} />`, host);
    await until(() => onoffSwitch(host) !== null, 'the keep-alive switch did not render');
    onoffSwitch(host).click();
    await until(() => calls.some((c) => c.method === 'PATCH'), 'the switch-off never reached the server');
    assert.deepEqual(calls.find((c) => c.method === 'PATCH').body, { values: { 'conversation.cache_keep_alive': 'off' } });
  } finally { unmount(host); }
});

// Settings → Models → Embedding: the card's backfill box is the
// search.backfill leaf — it shows the value the settings document carries,
// writes the same single-key PATCH the Memory page's rerank switch uses,
// and appears on no other role card. The Embedding off line also names
// thread search now that meaning hits ride the same role.
test('the Embedding card shows search.backfill and writes it on a flip', async () => {
  doc.body.textContent = '';
  state.providers = { items: [], status: 'ready', error: null };
  state.agents = { items: [], status: 'ready', error: null };
  state.fusions = { items: [], status: 'ready', error: null };
  state.agentModels = {};
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  mockApi({
    'GET /api/settings': { search: { backfill: true }, models: {} },
    'GET /api/model-presets': { data: [] },
    'PATCH /api/settings': (call) => [200, { search: { backfill: call.body.values['search.backfill'] }, models: {} }],
  });
  calls.length = 0;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  // The shim has no getElementById: a role card is the section whose title
  // span reads its name, the same way models.test.mjs finds one.
  const roleCard = (title) => [...doc.querySelectorAll('section')].find((sec) =>
    [...sec.querySelectorAll('span.font-medium')].some((sp) => sp.textContent.trim() === title));
  // The shim's selector splitter is whitespace-naive: a quoted aria-label
  // with spaces never matches, so the switch is found by role + label read.
  const backfillSwitch = (title) => [...(roleCard(title)?.querySelectorAll('[role="switch"]') || [])]
    .find((el) => el.getAttribute('aria-label') === 'Search older threads by meaning') ?? null;
  try {
    render(html`<${Models} arg="text" />`, host);
    await until(() => backfillSwitch('Embedding'), 'the backfill switch did not render on the Embedding card');
    const box = backfillSwitch('Embedding');
    assert.equal(box.getAttribute('aria-checked'), 'true', 'the switch did not show the server value');
    assert.ok(roleCard('Embedding').textContent.includes('Search older threads by meaning'), 'the switch lost its label');
    assert.ok(roleCard('Embedding').textContent.includes('memory recall and thread search match words only'),
      'the Embedding off line does not name thread search');
    for (const title of ['New threads', 'Chat channels', 'Utility', 'Guard', 'Rerank', 'Vision']) {
      assert.equal(backfillSwitch(title), null, `${title} gained a backfill switch`);
    }

    box.click();
    await until(() => calls.some((c) => c.method === 'PATCH'), 'the untick never reached the server');
    assert.deepEqual(calls.find((c) => c.method === 'PATCH').body, { values: { 'search.backfill': false } });
    await sleep(30);
    // Let the save tail finish, then flip it back on: the on write is the
    // same single-key PATCH with the boolean the leaf stores.
    await until(() => !backfillSwitch('Embedding').hasAttribute('disabled'), 'the switch stayed busy after the save');
    backfillSwitch('Embedding').click();
    await until(() => calls.filter((c) => c.method === 'PATCH').length === 2, 'the retick never reached the server');
    assert.deepEqual(calls.at(-1).body, { values: { 'search.backfill': true } });
    await sleep(30);
    assert.equal(state.toasts.length, 0, 'the switch says it; no toast on top');
  } finally {
    render(null, host);
    host.remove();
  }
});

// The same box with the leaf absent reads off — the checkbox shows the
// value the server sends and nothing else, so an unset search.backfill is
// an unchecked box, never an assumed on.
test('the Embedding backfill box is off when the server sends no leaf', async () => {
  doc.body.textContent = '';
  state.providers = { items: [], status: 'ready', error: null };
  state.agents = { items: [], status: 'ready', error: null };
  state.fusions = { items: [], status: 'ready', error: null };
  state.agentModels = {};
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  mockApi({
    'GET /api/settings': { models: {} },
    'GET /api/model-presets': { data: [] },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const roleCard = (title) => [...doc.querySelectorAll('section')].find((sec) =>
    [...sec.querySelectorAll('span.font-medium')].some((sp) => sp.textContent.trim() === title));
  try {
    render(html`<${Models} arg="text" />`, host);
    await until(() => [...(roleCard('Embedding')?.querySelectorAll('[role="switch"]') || [])]
      .some((el) => el.getAttribute('aria-label') === 'Search older threads by meaning'),
      'the backfill switch did not render on the Embedding card');
    const offSwitch = [...roleCard('Embedding').querySelectorAll('[role="switch"]')]
      .find((el) => el.getAttribute('aria-label') === 'Search older threads by meaning');
    assert.equal(offSwitch.getAttribute('aria-checked'), 'false',
      'an absent search.backfill rendered checked');
  } finally {
    render(null, host);
    host.remove();
  }
});

// Settings → About: the Desktop section is the server's word. It renders
// only while the Desktop picture says enabled, and its install button only
// when the server says this platform can install.
async function renderAbout(desktopUpdate, coreUpdate = {}) {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.auth = { phase: 'ready', required: false, hasPassword: false, error: null };
  state.providers = { items: [], status: 'ready', error: null };
  state.projects = { items: [], status: 'ready', error: null };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  state.route = { view: 'settings', section: 'about' };
  state.update = { enabled: true, current: '0.2.0', installable: true, ...coreUpdate };
  state.desktopUpdate = desktopUpdate;
  mockApi({ 'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }] });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsView} />`, host);
  await until(() => doc.body.textContent.includes('Version'), 'the About page did not render');
  return host;
}

test('About hides the Desktop section when the server reports it disabled', async () => {
  const host = await renderAbout({ enabled: false, current: '' });
  try {
    assert.ok(!doc.body.textContent.includes('Desktop app'), 'a disabled Desktop still rendered its section');
  } finally {
    render(null, host);
    host.remove();
    state.update = null;
    state.desktopUpdate = null;
  }
});

test('About offers the Desktop install when the server says it can run', async () => {
  const host = await renderAbout({
    enabled: true, available: true, installable: true,
    current: '0.2.0', latest: '0.2.1',
    releaseUrl: 'https://github.test/r/desktop-v0.2.1',
    checkedAt: '2026-10-28T01:00:00Z', installCommand: '', error: '',
  });
  try {
    assert.ok(doc.body.textContent.includes('Desktop app'), 'the Desktop section is missing');
    assert.ok(doc.body.textContent.includes('Update to 0.2.1'), 'the Desktop update title is missing');
    const install = [...doc.querySelectorAll('button')].find((el) => el.textContent.includes('Install & reopen'));
    assert.ok(install, 'the Install & reopen button is missing');
    assert.ok(!doc.body.textContent.includes('sudo apt'), 'an installable Desktop showed the fallback command');
  } finally {
    render(null, host);
    host.remove();
    state.update = null;
    state.desktopUpdate = null;
  }
});


test('About renders a core update and its release notes outside a room', async () => {
  const host = await renderAbout({ enabled: false, current: '' }, {
    available: true, installable: true, latest: '0.2.1',
    notes: '### Added\n\n- **Thing** (#415)',
  });
  try {
    await until(() => doc.body.textContent.includes('Thing'), 'the core release notes did not render');
    assert.ok(doc.body.textContent.includes('Update to 0.2.1'), 'the core update title is missing');
    const install = [...doc.querySelectorAll('button')].find((el) => el.textContent.includes('Install & restart'));
    assert.ok(install, 'the Install & restart button is missing');
    assert.ok(doc.body.textContent.includes('#415'), 'the ticket number in the notes is missing');
    assert.equal(doc.querySelector('a[data-ticket]'), null, 'release notes outside a room linked a ticket');
  } finally {
    render(null, host);
    host.remove();
    state.update = null;
    state.desktopUpdate = null;
  }
});

test('About renders a Desktop update and its release notes outside a room', async () => {
  const host = await renderAbout({
    enabled: true, available: true, installable: true,
    current: '0.2.0', latest: '0.2.1',
    releaseUrl: 'https://github.test/r/desktop-v0.2.1',
    checkedAt: '2026-10-28T01:00:00Z', installCommand: '', error: '',
    notes: '### Added\n\n- **Thing** (#415)',
  });
  try {
    await until(() => doc.body.textContent.includes('Thing'), 'the Desktop release notes did not render');
    assert.ok(doc.body.textContent.includes('Update to 0.2.1'), 'the Desktop update title is missing');
    const install = [...doc.querySelectorAll('button')].find((el) => el.textContent.includes('Install & reopen'));
    assert.ok(install, 'the Install & reopen button is missing');
    assert.ok(doc.body.textContent.includes('#415'), 'the ticket number in the notes is missing');
    assert.equal(doc.querySelector('a[data-ticket]'), null, 'release notes outside a room linked a ticket');
  } finally {
    render(null, host);
    host.remove();
    state.update = null;
    state.desktopUpdate = null;
  }
});
