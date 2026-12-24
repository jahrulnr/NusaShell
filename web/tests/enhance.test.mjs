// The Enhance button under an instruction field: it sends the draft and
// the record's name to /api/enhance for its kind, puts the rewrite in the
// field when nothing moved meanwhile, parks it behind "Use it" when the
// owner edited, restores the exact earlier text on Undo, shows the server's
// failure under the field with Try again — or the Models link when no
// utility model is assigned — and never raises a toast. The request itself
// outlives the form through lib/generate.js.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';

installDOM();
// The persona editor sizes its instructions box against the window; the
// DOM shim has no layout globals, so give it a viewport like the other
// component tests do.
globalThis.innerHeight = 800;
globalThis.innerWidth = 1280;
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { state } from '../lib/store.js';
import { Personas } from '../components/personas.js';
import { ProjectDialog } from '../components/projects.js';
import { Automations } from '../components/automations.js';
import { Contacts, resetDrafts, resetContactsSnapshot } from '../components/contacts.js';

const fire = (el, type, props = {}) => { const e = new Ev(type, { bubbles: true }); Object.assign(e, props); el.dispatchEvent(e); return e; };
const byText = (root, tag, text) => [...root.querySelectorAll(tag)].find((el) => el.textContent.trim() === text);
// byLabel finds a field by its aria-label; the DOM shim's attribute
// selector cannot take a quoted value with a space, so match by hand.
const byLabel = (root, tag, label) => [...root.querySelectorAll(tag)].find((el) => el.getAttribute('aria-label') === label);
const contains = (root, text) => root.textContent.includes(text);
const fieldValue = (el) => el?.value ?? el?.getAttribute?.('value');
const type = (el, text) => { el.value = text; fire(el, 'input'); };
const unmount = (host) => { render(null, host); host.remove(); };

// until waits, bounded, for the rendered state a check reads.
async function until(check, message = '') {
  for (let t = 0; t < 2000; t += 10) {
    const found = check();
    if (found) return found;
    await sleep(10);
  }
  const found = check();
  if (!found && message) assert.fail(message);
  return found;
}
const deferred = () => {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
};
const settle = () => sleep(0);

const enhanceCalls = () => calls.filter((c) => c.method === 'POST' && c.url === '/api/enhance');
const enhanceButton = (root) => byText(root, 'button', 'Enhance');
// pendingButton is the same control while its request runs — the label
// reads "Enhancing…" then, so the plain finder no longer matches it.
const pendingButton = (root) => [...root.querySelectorAll('button')].find((b) => b.textContent.includes('Enhancing'));

// ---------- fixtures ----------

const project = (over = {}) => ({
  id: 'p_1', name: 'Site', folders: ['/work/site'], pinned: false, instructions: 'draft instructions',
  memoryGlobalEnabled: true, memoryProjectEnabled: true,
  threads: 2, createdAt: '2026-11-01T09:00:00Z', updatedAt: '2026-12-01T09:00:00Z', ...over,
});
const auto = (over = {}) => ({
  id: 'au_1', name: 'Standup', prompt: 'sum up standup', agentId: 'devin', modelId: 'm1',
  schedule: 'cron', cron: '0 9 * * *', timezone: 'UTC', thread: 'new', enabled: true,
  updatedAt: '2026-11-29T00:00:00Z', ...over,
});
const person = (over = {}) => ({
  key: 'contact:c_ana', kind: 'person', channels: ['telegram'], name: 'Ana', nameSource: 'contact',
  sources: ['record'], status: 'trusted', statusReason: 'contact', recorded: true, configured: true, enabled: true,
  contactId: 'c_ana', policy: 'trusted', health: [], identities: [{ channel: 'telegram', externalId: '42' }],
  updatedAt: '2026-12-01T09:00:00Z', ...over,
});
const group = (over = {}) => ({
  key: 'group:whatsapp:120363@g.us', kind: 'group', channels: ['whatsapp'], name: 'Kopi Pagi', nameSource: 'joined',
  sources: ['record'], status: 'contacts_only', statusReason: 'contact', recorded: true, configured: true, enabled: true,
  chatId: '120363@g.us', ceiling: 'trusted', memberDefault: 'refuse', health: [], participants: 9,
  updatedAt: '2026-12-01T09:00:00Z', ...over,
});
const record = (over = {}) => ({
  id: 'c_ana', name: 'Ana', notes: 'manager', brief: 'Be formal and brief.', model: {}, policy: 'trusted', enabled: true,
  accessOverride: {}, identities: [{ channel: 'telegram', externalId: '42' }],
  createdAt: '2026-11-01T09:00:00Z', updatedAt: '2026-12-01T09:00:00Z', ...over,
});
const groupRecord = (over = {}) => ({
  channel: 'whatsapp', chatId: '120363@g.us', name: 'Kopi Pagi', brief: 'Team standup notes.', model: {}, guard: { input: true, tool: true, reply: true },
  ceiling: 'trusted', enabled: true, memberDefault: 'refuse', createdAt: '2026-11-01T09:00:00Z', updatedAt: '2026-12-01T09:00:00Z', ...over,
});
const coverage = () => [
  { channel: 'telegram', connected: false, people: 'seen_only', groups: 'seen_only', strangerRule: 'refuse' },
  { channel: 'whatsapp', connected: true, people: 'address_book', groups: 'joined', strangerRule: 'refuse' },
];
const policies = () => ({ items: [
  { id: 'owner', builtIn: true, rules: { folders: ['*'], runtimes: ['harness', 'agent', 'studio'] } },
  { id: 'trusted', builtIn: true, rules: { runtimes: ['harness', 'agent'], guard: { input: false, tool: false, reply: false } } },
  { id: 'guest', builtIn: true, rules: { runtimes: ['harness'] } },
  { id: 'blocked', builtIn: true, rules: {} },
  { id: 'family', builtIn: false, rules: { runtimes: ['harness'], folders: ['@room'] } },
] });

// directoryMock/pageRoutes mirror the contacts page's API, the same shape
// contacts.test.mjs drives: one page per kind, the entry page by key, and
// each record on its own GET.
const directoryMock = (dir) => {
  const all = () => [...(dir.people || []), ...(dir.groups || [])];
  const needles = (q) => {
    const n = (q || '').trim().toLowerCase();
    if (!n) return [];
    return n.startsWith('+') ? [n, n.slice(1)] : [n];
  };
  const hit = (e, ns) => ns.length === 0 || [e.name, ...(e.channels || []), ...(e.identities || []).map((i) => i.externalId), e.externalId, e.chatId]
    .filter(Boolean).some((v) => ns.some((n) => String(v).toLowerCase().includes(n)));
  const filterOk = (e, kind, filter) => {
    if (!filter || filter === 'all') return true;
    const st = e.status;
    if (kind === 'group') {
      if (filter === 'answering') return st === 'contacts_only' || st === 'guests_allowed';
      if (filter === 'off') return st === 'off';
      if (filter === 'attention') return (e.health || []).length > 0;
      return true;
    }
    if (filter === 'allowed') return ['owner', 'trusted', 'guest', 'custom'].includes(st);
    if (filter === 'off') return st === 'off';
    if (filter === 'blocked') return st === 'blocked';
    if (filter === 'attention') return (e.health || []).length > 0;
    return true;
  };
  const counts = () => ({ people: (dir.people || []).length, groups: (dir.groups || []).length });
  return {
    'GET /api/contacts/directory/entry': (call) => {
      const key = new URL(call.url, 'http://localhost').searchParams.get('key');
      const entry = all().find((e) => e.key === key);
      if (!entry) return [404, { code: 'not_found', detail: 'no such entry' }];
      const duplicates = (entry.duplicates || []).map((k) => all().find((e) => e.key === k)).filter(Boolean);
      return { entry, duplicates, coverage: dir.coverage || [] };
    },
    'GET /api/contacts/directory': (call) => {
      const url = new URL(call.url, 'http://localhost');
      const kind = url.searchParams.get('kind') || 'person';
      const src = (kind === 'group' ? dir.groups : dir.people) || [];
      const items = src.filter((e) => hit(e, needles(url.searchParams.get('q'))) && filterOk(e, kind, url.searchParams.get('filter')));
      return { items, next: '', matched: items.length, counts: counts(), coverage: dir.coverage || [] };
    },
  };
};

const pageRoutes = (dir, records = [], groups = [], over = {}) => {
  const routes = {
    ...directoryMock(dir),
    'GET /api/contact-groups': { items: groups },
    'GET /api/access-policies': policies(),
    'GET /api/settings': { models: { guard: { provider: 'or', model: 'guard' } } },
    'GET /api/contact-rules/whatsapp': { channel: 'whatsapp', unknownSender: 'refuse', intake: 'queue' },
    'GET /api/contact-rules/telegram': { channel: 'telegram', unknownSender: 'refuse', intake: 'queue' },
    'GET /api/agents': { data: [] },
    'GET /api/providers': { data: [] },
    ...over,
  };
  for (const r of records) routes[`GET /api/contacts/${r.id}`] = r;
  routes['GET /api/contacts'] = { items: records, page: { offset: 0, limit: 50, total: records.length, hasMore: false } };
  return routes;
};

// ---------- mounts ----------

const mountProject = async (p, enhance) => {
  mockApi({
    'GET /api/fs/browse': { path: '/work', parent: '/', roots: [], truncated: false, entries: [] },
    'POST /api/enhance': enhance ?? { text: 'enhanced project text' },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ProjectDialog} project=${p} onClose=${() => {}} />`, host);
  await until(() => host.querySelector('textarea'), 'the project dialog never opened');
  return host;
};

const mountPersonaNew = async (enhance) => {
  mockApi({
    'GET /api/personas': { items: [] },
    'POST /api/enhance': enhance ?? { text: 'enhanced persona text' },
  });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Personas} arg="new" />`, host);
  await until(() => host.querySelector('textarea'), 'the persona editor never opened');
  return host;
};

const mountAutomation = async (a, enhance) => {
  mockApi({
    'GET /api/automations': { data: a ? [a] : [], timezone: 'UTC' },
    'GET /api/chats': { data: [] },
    'GET /api/agents/devin/models': { status: 'known', data: [] },
    'POST /api/enhance': enhance ?? { text: 'enhanced prompt' },
  });
  state.agents = { status: 'ready', error: null, items: [{ id: 'devin', name: 'Devin' }] };
  state.providers = { status: 'ready', error: null, items: [] };
  state.projects = { status: 'ready', error: null, items: [] };
  state.agentModels = { devin: { status: 'ready', report: 'known', list: [], error: null } };
  state.fusions = { status: 'ready', error: null, items: [] };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Automations} arg=${a ? a.id : 'new'} />`, host);
  await until(() => host.querySelector('textarea'), 'the automation dialog never opened');
  return host;
};

const mountContacts = async (routes) => {
  mockApi(routes);
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Contacts} />`, host);
  await sleep(40);
  return host;
};
const openEntry = async (host, name) => {
  const row = [...host.querySelectorAll('button')].find((b) => b.getAttribute('class')?.includes('w-full text-left') && b.textContent.includes(name));
  assert.ok(row, `the ${name} row exists`);
  fire(row, 'click');
  // Only a detail form carries a textarea; the list's search box is an
  // input, so this waits for the real form, not the page shell.
  await until(() => host.querySelector('textarea'), `the ${name} form never opened`);
};
// guardWrap is the div that pairs the guard instructions label with its
// Enhance row — the place a read-only block must not grow a button.
const guardWrap = (host) => {
  const label = [...host.querySelectorAll('label')].find((el) => el.textContent.includes('Instructions to the guard'));
  assert.ok(label, 'the guard instructions label renders');
  return label.parentElement;
};
const openGuardOverride = async (host) => {
  const toggle = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Guard checks for this person'));
  assert.ok(toggle, 'the guard section toggle is offered');
  fire(toggle, 'click');
  await sleep(10);
  const box = [...host.querySelectorAll('button')].find((b) => b.getAttribute('role') === 'checkbox' && b.textContent.includes('Override the policy'));
  assert.ok(box, 'the guard override checkbox renders');
  fire(box, 'click');
  await sleep(10);
};

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  state.toasts = [];
  resetDrafts();
  resetContactsSnapshot();
});

// ---------- 1. each kind sends its own kind, draft, and name ----------

test('E1 every field kind posts its own kind, the draft, and the record name', async () => {
  // persona (new record: the typed name is the context)
  let host = await mountPersonaNew({ text: 'persona rewrite' });
  type(host.querySelector('input[id="persona-name"]'), 'Reviewer');
  type(host.querySelector('textarea'), 'persona draft');
  await sleep(10);
  enhanceButton(host).click();
  await until(() => enhanceCalls().length === 1, 'the persona enhance never posted');
  assert.deepEqual(enhanceCalls()[0].body, { kind: 'persona', text: 'persona draft', name: 'Reviewer' });
  unmount(host);

  // project (existing record: its stored name and instructions)
  host = await mountProject(project(), { text: 'project rewrite' });
  enhanceButton(host).click();
  await until(() => enhanceCalls().length === 1, 'the project enhance never posted');
  assert.deepEqual(enhanceCalls()[0].body, { kind: 'project', text: 'draft instructions', name: 'Site', projectId: 'p_1' });
  unmount(host);

  // contact person: contact persona and the guard override
  const routes = pageRoutes({ people: [person()], groups: [], coverage: coverage() }, [record()], [], { 'POST /api/enhance': { text: 'contact rewrite' } });
  host = await mountContacts(routes);
  await openEntry(host, 'Ana');
  await until(() => {
    const el = byLabel(host, 'textarea', 'Contact persona');
    return el && fieldValue(el) === 'Be formal and brief.';
  }, 'the contact brief never loaded');
  enhanceButton(host).click();
  await until(() => enhanceCalls().length === 1, 'the contact-brief enhance never posted');
  assert.deepEqual(enhanceCalls()[0].body, { kind: 'contact-brief', text: 'Be formal and brief.', name: 'Ana' });
  await openGuardOverride(host);
  const wrap = guardWrap(host);
  type(wrap.querySelector('textarea'), 'guard draft');
  await sleep(10);
  enhanceButton(wrap).click();
  await until(() => enhanceCalls().length === 2, 'the guard enhance never posted');
  assert.deepEqual(enhanceCalls()[1].body, { kind: 'guard', text: 'guard draft', name: 'Ana' });
  unmount(host);

  // group persona (the Groups tab lists it)
  const groupRoutes = pageRoutes({ people: [], groups: [group()], coverage: coverage() }, [], [groupRecord()], { 'POST /api/enhance': { text: 'group rewrite' } });
  host = await mountContacts(groupRoutes);
  fire(byText(host, 'button', 'Groups (1)'), 'click');
  await sleep(20);
  await openEntry(host, 'Kopi Pagi');
  enhanceButton(host).click();
  await until(() => enhanceCalls().length === 1, 'the group enhance never posted');
  assert.deepEqual(enhanceCalls()[0].body, { kind: 'contact-brief', text: 'Team standup notes.', name: 'Kopi Pagi' });
  unmount(host);

  // automation prompt
  host = await mountAutomation(auto(), { text: 'automation rewrite' });
  enhanceButton(host).click();
  await until(() => enhanceCalls().length === 1, 'the automation enhance never posted');
  assert.deepEqual(enhanceCalls()[0].body, { kind: 'automation', text: 'sum up standup', name: 'Standup' });
  unmount(host);
});

// ---------- 2. success applies; Undo restores the exact text; nothing saves ----------

test('E2 the rewrite lands in the field and Undo restores it exactly, without a save', async () => {
  const host = await mountProject(project({ instructions: '  keep me  \n\nsecond line  ' }), { text: 'REWRITTEN' });
  const areaEl = host.querySelector('textarea');
  enhanceButton(host).click();
  await until(() => fieldValue(areaEl) === 'REWRITTEN', 'the rewrite never reached the field');
  const undo = byText(host, 'button', 'Undo');
  assert.ok(undo, 'Undo is offered after an apply');
  undo.click();
  await until(() => fieldValue(areaEl) === '  keep me  \n\nsecond line  ', 'Undo did not restore the exact draft');
  assert.equal(byText(host, 'button', 'Undo'), undefined, 'Undo disappears once used');
  assert.equal(calls.filter((c) => c.method !== 'GET').length, 1, 'only the enhance request left the page');
  unmount(host);
});

// ---------- 3. an edit during the request wins; Use it / Dismiss ----------

test('E3 an edit made while the request runs keeps the field; Use it applies, Dismiss leaves it', async () => {
  const gate = deferred();
  const host = await mountProject(project({ instructions: 'draft' }), () => gate.promise.then(() => ({ text: 'MODEL TEXT' })));
  const areaEl = host.querySelector('textarea');
  enhanceButton(host).click();
  await until(() => contains(host, 'Enhancing'), 'the pending state never showed');
  type(areaEl, 'owner edit');
  await sleep(10);
  gate.resolve();
  await until(() => contains(host, 'The enhanced text is ready, but this field changed in the meantime.'), 'the changed-meanwhile notice never showed');
  assert.equal(fieldValue(areaEl), 'owner edit', 'the owner edit stayed in the field');
  byText(host, 'button', 'Use it').click();
  await until(() => fieldValue(areaEl) === 'MODEL TEXT', 'Use it never applied the rewrite');
  byText(host, 'button', 'Undo').click();
  await until(() => fieldValue(areaEl) === 'owner edit', 'Undo did not restore the edit');

  // Second round: Dismiss leaves the field and the parked text.
  const gate2 = deferred();
  mockApi({
    'GET /api/fs/browse': { path: '/work', parent: '/', roots: [], truncated: false, entries: [] },
    'POST /api/enhance': () => gate2.promise.then(() => ({ text: 'MODEL TWO' })),
  });
  enhanceButton(host).click();
  await until(() => contains(host, 'Enhancing'), 'the second request never started');
  type(areaEl, 'edit two');
  await sleep(10);
  gate2.resolve();
  await until(() => contains(host, 'The enhanced text is ready'), 'the second notice never showed');
  byText(host, 'button', 'Dismiss').click();
  await sleep(10);
  assert.equal(fieldValue(areaEl), 'edit two', 'Dismiss left the field alone');
  assert.equal(contains(host, 'The enhanced text is ready'), false, 'the notice closed');
  assert.equal(byText(host, 'button', 'Undo'), undefined, 'a dismissed rewrite offers no Undo');
  unmount(host);
});

// ---------- 4. disabled states ----------

test('E4 an empty draft disables the button; pending disables it while the textarea stays editable', async () => {
  const host = await mountProject(project({ instructions: '' }), { text: 'x' });
  const areaEl = host.querySelector('textarea');
  const btn = enhanceButton(host);
  assert.equal(btn.getAttribute('disabled') !== null, true, 'an empty draft disables Enhance');
  type(areaEl, '   ');
  await sleep(10);
  assert.equal(enhanceButton(host).getAttribute('disabled') !== null, true, 'a whitespace draft still disables Enhance');
  type(areaEl, 'real draft');
  await sleep(10);
  assert.equal(enhanceButton(host).getAttribute('disabled'), null, 'a real draft enables Enhance');

  const gate = deferred();
  mockApi({
    'GET /api/fs/browse': { path: '/work', parent: '/', roots: [], truncated: false, entries: [] },
    'POST /api/enhance': () => gate.promise.then(() => ({ text: 'done' })),
  });
  enhanceButton(host).click();
  await until(() => contains(host, 'Enhancing…'), 'the pending label never showed');
  const pendingBtn = pendingButton(host);
  assert.ok(pendingBtn, 'the pending button renders');
  assert.equal(pendingBtn.getAttribute('disabled') !== null, true, 'pending disables Enhance');
  assert.equal(areaEl.getAttribute('disabled'), null, 'the textarea stays editable during the request');
  pendingBtn.click();
  pendingBtn.click();
  await sleep(10);
  assert.equal(enhanceCalls().length, 1, 'a second click sent no second request');
  gate.resolve();
  await until(() => fieldValue(areaEl) === 'done', 'the answer never landed');
  unmount(host);
});

// ---------- 5. failures under the field ----------

test('E5 a 502 shows the message and Try again resends; unassigned shows the Models link; conflict retries', async () => {
  let answers = 0;
  const host = await mountProject(project(), () => (++answers === 1 ? [502, { detail: 'the model gave no answer' }] : { text: 'recovered' }));
  const areaEl = host.querySelector('textarea');
  enhanceButton(host).click();
  await until(() => contains(host, 'the model gave no answer'), 'the 502 message never showed');
  assert.ok(host.querySelector('[role="alert"]'), 'the error is an alert');
  byText(host, 'button', 'Try again').click();
  await until(() => fieldValue(areaEl) === 'recovered', 'Try again never resent');
  assert.equal(enhanceCalls().length, 2, 'Try again sent a second request');
  unmount(host);

  const host2 = await mountProject(project(), [409, { code: 'utility_unassigned', detail: 'no utility model is assigned — Settings → Models' }]);
  enhanceButton(host2).click();
  await until(() => contains(host2, 'Enhance needs a utility model'), 'the unassigned line never showed');
  const link = [...host2.querySelectorAll('a')].find((a) => a.textContent.includes('assign one in Models'));
  assert.ok(link, 'the Models link renders');
  assert.equal(link.getAttribute('href'), '#/settings/models');
  assert.equal(link.getAttribute('target'), '_blank');
  assert.equal(link.getAttribute('rel'), 'noopener');
  assert.equal(byText(host2, 'button', 'Try again'), undefined, 'an unassigned utility offers no Try again');
  unmount(host2);

  const host3 = await mountProject(project(), [409, { code: 'conflict', detail: 'the utility agent is busy — retry' }]);
  enhanceButton(host3).click();
  await until(() => contains(host3, 'the utility agent is busy — retry'), 'the conflict message never showed');
  assert.ok(byText(host3, 'button', 'Try again'), 'a conflict offers Try again');
  unmount(host3);
});

// ---------- 6. the request outlives the form ----------

test('E6 a result settled while the form was closed lands on the remount; a different draft gets the notice; new forms never share', async () => {
  // Same id, same draft: the rewrite applies on mount.
  const gate = deferred();
  let host = await mountProject(project({ instructions: 'same draft' }), () => gate.promise.then(() => ({ text: 'LATE TEXT' })));
  enhanceButton(host).click();
  await until(() => contains(host, 'Enhancing'), 'the request never started');
  unmount(host);
  gate.resolve();
  await settle();

  host = await mountProject(project({ instructions: 'same draft' }), { text: 'unused' });
  await until(() => fieldValue(host.querySelector('textarea')) === 'LATE TEXT', 'the settled rewrite never reached the remount');
  unmount(host);

  // Same id, another draft: the notice, not the field.
  const gate2 = deferred();
  host = await mountProject(project({ instructions: 'cycle draft' }), () => gate2.promise.then(() => ({ text: 'LATE TWO' })));
  enhanceButton(host).click();
  await until(() => contains(host, 'Enhancing'), 'the second request never started');
  unmount(host);
  gate2.resolve();
  await settle();

  host = await mountProject(project({ instructions: 'a different draft' }), { text: 'unused' });
  await until(() => contains(host, 'The enhanced text is ready'), 'the changed-meanwhile notice never showed on remount');
  assert.equal(fieldValue(host.querySelector('textarea')), 'a different draft', 'the other draft stayed');
  unmount(host);

  // Two "new" forms: each mount mints its own key, so the first form's
  // late answer can never land on the second.
  const gate3 = deferred();
  host = await mountPersonaNew(() => gate3.promise.then(() => ({ text: 'FIRST FORM TEXT' })));
  type(host.querySelector('input[id="persona-name"]'), 'One');
  type(host.querySelector('textarea'), 'first draft');
  await sleep(10);
  enhanceButton(host).click();
  await until(() => contains(host, 'Enhancing'), 'the new-form request never started');
  unmount(host);
  gate3.resolve();
  await settle();

  const host2 = await mountPersonaNew({ text: 'SECOND FORM TEXT' });
  type(host2.querySelector('input[id="persona-name"]'), 'Two');
  type(host2.querySelector('textarea'), 'second draft');
  await sleep(30);
  assert.equal(fieldValue(host2.querySelector('textarea')), 'second draft', 'the second new form never saw the first result');
  assert.equal(contains(host2, 'The enhanced text is ready'), false, 'no notice leaks across new forms');
  unmount(host2);
});

// ---------- 7. a read-only guard block has no button ----------

test('E7 a read-only guard block shows no Enhance button', async () => {
  const routes = pageRoutes({ people: [person()], groups: [], coverage: coverage() }, [record()], [], { 'POST /api/enhance': { text: 'x' } });
  const host = await mountContacts(routes);
  await openEntry(host, 'Ana');
  const toggle = [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Guard checks for this person'));
  fire(toggle, 'click');
  await sleep(10);
  // The override is off, so the block renders the policy's guard read-only.
  const wrap = guardWrap(host);
  assert.equal(enhanceButton(wrap), undefined, 'the read-only guard block has no Enhance button');
  assert.equal(wrap.querySelector('textarea').getAttribute('disabled') !== null, true, 'the read-only textarea is disabled');
  unmount(host);
});

// ---------- 8. an answer equal to the draft says so ----------

test('E8 an answer equal to the draft shows the no-change line and no Undo', async () => {
  const host = await mountProject(project({ instructions: 'already fine' }), { text: 'already fine' });
  const areaEl = host.querySelector('textarea');
  enhanceButton(host).click();
  await until(() => contains(host, 'No changes. The text already reads well.'), 'the no-change line never showed');
  assert.equal(fieldValue(areaEl), 'already fine', 'the field kept its text');
  const line = [...host.querySelectorAll('[role="status"]')].find((el) => el.textContent.includes('No changes.'));
  assert.ok(line, 'the no-change line is a status');
  assert.equal(byText(host, 'button', 'Undo'), undefined, 'no Undo for a no-change answer');
  unmount(host);
});

// ---------- 9. nothing raises a toast ----------

test('E9 no toast in any of these cases', async () => {
  const host = await mountProject(project({ instructions: 'draft' }), { text: 'toast check' });
  enhanceButton(host).click();
  await until(() => fieldValue(host.querySelector('textarea')) === 'toast check', 'the apply never landed');
  assert.equal(state.toasts.length, 0, 'a successful enhance raised no toast');
  unmount(host);

  const host2 = await mountProject(project({ instructions: 'draft' }), [502, { detail: 'boom' }]);
  enhanceButton(host2).click();
  await until(() => contains(host2, 'boom'), 'the error never showed');
  assert.equal(state.toasts.length, 0, 'a failed enhance raised no toast');
  unmount(host2);

  const host3 = await mountProject(project({ instructions: 'draft' }), [409, { code: 'utility_unassigned', detail: 'no utility model is assigned' }]);
  enhanceButton(host3).click();
  await until(() => contains(host3, 'Enhance needs a utility model'), 'the unassigned line never showed');
  assert.equal(state.toasts.length, 0, 'an unassigned enhance raised no toast');
  unmount(host3);
});

// ---------- 10. the grow measures the rendered rewrite ----------

test('E10 the field grows against the rendered rewrite, not the old draft', async () => {
  const host = await mountProject(project({ instructions: 'draft' }), { text: 'a rewritten instruction' });
  const areaEl = host.querySelector('textarea');
  // scrollHeight follows the rendered value, so a grow that measures
  // before the rewrite lands reads the old draft's height instead.
  Object.defineProperty(areaEl, 'scrollHeight', {
    configurable: true,
    get() { return (this.getAttribute('value') || '').length * 10; },
  });
  enhanceButton(host).click();
  await until(() => fieldValue(areaEl) === 'a rewritten instruction', 'the rewrite never landed');
  await sleep(10);
  const expected = Math.min('a rewritten instruction'.length * 10 + 2, Math.round(800 * 0.4));
  assert.equal(areaEl.style.height, expected + 'px', 'the field grew to the rendered text');
  unmount(host);
});

// ---------- 11. the no-change line clears on the next edit ----------

test('E11 the no-change line goes away when the owner edits the field', async () => {
  const host = await mountProject(project({ instructions: 'already fine' }), { text: 'already fine' });
  const areaEl = host.querySelector('textarea');
  enhanceButton(host).click();
  await until(() => contains(host, 'No changes. The text already reads well.'), 'the no-change line never showed');
  type(areaEl, 'owner tweak');
  await sleep(10);
  assert.equal(contains(host, 'No changes.'), false, 'the no-change line cleared on edit');
  unmount(host);
});
