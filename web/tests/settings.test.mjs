// Settings → Models: the one consent switch behind read_media, and the body a
// model picker writes for its role. Both are promises the server enforces —
// the leaf is a JSON boolean, and a role without an effort has no such leaf —
// so the tests hold the page to the wire, not to its own copy of the rules.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { errorText } from '../lib/api.js';
import { readingConsent, roleLeaves, rolePatch, setReadingConsent, setRoleEffort } from '../lib/settings.js';
import { ROLES, rolePicker } from '../components/models.js';

installDOM();

const { SettingsView } = await import('../components/settings.js');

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
  assert.deepEqual(options.flatMap((o) => o.options || [o]).map((o) => o.text), ['Off', 'Seer', 'Plain'],
    'a text model that can see, declared or untyped; never an embedding');
});

test('an assigned vision model the filter leaves out still reads as itself', () => {
  const providers = [{ id: 'openrouter', name: 'OpenRouter', models: [
    { id: 'blind', name: 'Blind', modelType: 'text', inputModalities: ['text'] },
    { id: 'seer', name: 'Seer', modelType: 'text', inputModalities: ['image'] },
  ] }];
  const assigned = rolePicker(role('vision'), providers, [], { provider: 'openrouter', model: 'blind' });
  const shown = assigned.at(-1);
  assert.equal(shown.text, 'OpenRouter · Blind', 'its own name, no invented (not found)');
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
  state.route = { view: 'settings', section: 'general' };
  mockApi({
    'GET /api/skills': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/settings': { notifications: { desktop: 'on', sidekick: 'off' } },
    'GET /api/notifications': {
      enabled: true, available: true, backend: 'notify-send', sidekick: false,
      categories: [
        { id: 'reply_ready', on: true },
        { id: 'approval', on: true },
        { id: 'turn_failed', on: false },
      ],
    },
    'PATCH /api/settings': (call) => [200, { notifications: call.body.values }],
  });
  calls.length = 0;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${SettingsView} />`, host);
    await until(() => switchButton('Approval'), 'the category rows did not render');
    // One row per server entry, labelled by the spelled-out id — and the
    // turn_failed row the server marked off reads off.
    for (const label of ['Reply ready', 'Approval', 'Turn failed']) {
      assert.ok(switchButton(label), `missing row for ${label}`);
    }
    assert.equal(switchButton('Turn failed').getAttribute('aria-checked'), 'false');
    assert.equal(switchButton('Approval').getAttribute('aria-checked'), 'true');
    assert.ok(switchButton('Sidekick and worker turns'), 'the sidekick row is missing');
    assert.equal(switchButton('Sidekick and worker turns').getAttribute('aria-checked'), 'false');

    switchButton('Approval').click();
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
    stream: true, keyState: 'unset',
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
          stream: true, keySet: false, keyState: 'unset', broken: false, aggregator: '',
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
