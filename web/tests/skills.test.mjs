// The Skills page against the documented contract: stubbed fetch, the
// browse catalog, the learned-skill delete, and the Settings tab's learned
// card with its reset. Nothing here is a live server.
import { calls, mockApi, sleep } from './env.mjs';
import { Ev, doc, installDOM } from './dom.mjs';
import { flushPagedCache } from './growth.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { ApiError } from '../lib/api.js';
import { dismissToast, state } from '../lib/store.js';
import { ConfirmHost } from '../components/ui.js';
import { Skills } from '../components/skills.js';
import {
  DELETE_GONE, DELETE_UNKNOWN, RESET_ACTION, RESET_RELOAD, RESET_TITLE, RESET_UNKNOWN,
  SKILL_GROUPS, SKILL_GROUPS_LABEL, SKILL_TREE_TRUNCATED,
  buildSkillTree, defaultSkillFile, deleteConfirmBody, deleteConfirmTitle, deleteFailure,
  findSkillNode, frontmatterRows, learnedCountLine, previewKind, resetConfirmBody,
  resetFailure, resetNotice, resetSkillsRoute, resetUnknown, skillBodyText, skillDeletable,
  skillGroupLabel, skillsRouteState, workspaceChoices,
} from '../lib/skills.js';

installDOM();

// The wire row: source is the root, group is the display group the server
// derives from it, path is the skill's folder file, and digest is the
// delete's witness — the detail read carries its own.
const SKILL_GROUP = { nusashell: 'learned', global: 'owner', workspace: 'owner', builtin: 'builtin', plugin: 'plugin' };
const skill = (over = {}) => {
  const source = over.source ?? 'nusashell';
  return {
    name: 'release-notes',
    description: 'Use when writing release notes',
    source,
    group: SKILL_GROUP[source] || source,
    path: '/data/skills/release-notes/SKILL.md',
    digest: 'row-digest',
    ...over,
  };
};

// page is the paged contract's answer: one window of rows plus the totals,
// the per-group counts, the diagnostics, and the learned root's report.
const page = (items, extra = {}) => {
  const counts = {};
  for (const row of items) {
    const g = row.group || 'learned';
    counts[g] = (counts[g] || 0) + 1;
  }
  return {
    data: items,
    total: extra.total ?? items.length,
    catalog: extra.catalog ?? items.length,
    counts: extra.counts ?? counts,
    offset: extra.offset ?? 0,
    limit: extra.limit ?? 100,
    diagnostics: extra.diagnostics ?? [],
    learned: extra.learned ?? { dir: '/data/skills', count: 0 },
  };
};

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const button = (root, text) => [...root.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const dialogButton = (text) => [...doc.querySelectorAll('dialog')].filter((d) => d.open)
  .flatMap((d) => [...d.querySelectorAll('button')]).find((el) => el.textContent.trim() === text);
// The windowed list mounts rows as divs keyed by the row's name; headers
// key on their group and never match a skill name.
const rowOf = (name) => [...doc.querySelectorAll('[data-windowed-row]')].find((el) => el.dataset.key === name);

// pickSkill clicks a catalog row; the detail header then carries the row's
// Delete action once the detail read answers.
const pickSkill = async (name) => {
  await until(() => rowOf(name), `${name} did not render`);
  rowOf(name).querySelector('button').click();
};

// dirBtn finds a disclosure folder in the file tree; it starts collapsed.
const dirBtn = (name) => [...doc.querySelectorAll('button')]
  .find((el) => el.hasAttribute('aria-expanded') && el.textContent.includes(name));

const skillsApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  ...table,
});

let host;

beforeEach(async () => {
  // The paged controller's module-level LRU survives mounts inside this
  // file's process; flush it so no test inherits another's catalog.
  await flushPagedCache();
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  proto.onsubmit = null;
  doc.body.textContent = '';
  state.sidebarOpen = false;
  state.projects = {
    items: [
      { id: 'p1', name: 'NusaShell', folders: ['/w/proj'] },
      { id: 'p2', name: 'Mirror', folders: ['/w/proj'] },
    ],
    status: 'ready',
    error: null,
  };
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  resetSkillsRoute();
  history.replaceState(null, '', '/');
  state.route = { view: 'home' };
});

afterEach(() => {
  if (host) render(null, host);
  host = null;
  state.sidebarOpen = false;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  if (state.confirm) { state.confirm.resolve(false); state.confirm = null; }
  resetSkillsRoute();
  state.route = { view: 'home' };
});

function mount(arg) {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Skills} arg=${arg} /><${ConfirmHost} />`, host);
  return host;
}

// showTab swaps the mounted page's tab the way the route arg does — the
// same component with a new prop, so the state a tab switch must keep stays.
const showTab = (arg) => render(html`<${Skills} arg=${arg} /><${ConfirmHost} />`, host);

test('the page words and the delete rules', () => {
  assert.deepEqual(SKILL_GROUPS.map(([key, label]) => [key, label]), [
    ['learned', 'Learned'],
    ['owner', 'Owner'],
    ['builtin', 'Built in'],
    ['plugin', 'Plugin'],
  ]);
  assert.equal(skillGroupLabel('learned'), 'Learned');
  assert.equal(skillGroupLabel('plugin'), 'Plugin');
  assert.equal(skillGroupLabel('odd-key'), 'odd-key');

  // Delete is a learned-root action only: builtin, plugin, and the owner's
  // own folders render no delete at all.
  assert.equal(skillDeletable(skill()), true);
  assert.equal(skillDeletable(skill({ source: 'builtin' })), false);
  assert.equal(skillDeletable(skill({ source: 'plugin' })), false);
  assert.equal(skillDeletable(skill({ source: 'global' })), false);
  assert.equal(skillDeletable(skill({ source: 'workspace' })), false);

  assert.equal(deleteConfirmTitle('x'), 'Delete x?');
  assert.match(deleteConfirmBody('x'), /deletes x's folder with everything in it/);
  assert.match(deleteConfirmBody('x'), /Other skills are untouched/);
  assert.match(deleteConfirmBody('x'), /cannot be undone/);
  const gone = deleteFailure(new ApiError(404, 'not_found', 'gone'));
  assert.equal(gone.kind, 'gone');
  assert.equal(gone.message, DELETE_GONE);
  const unknown = deleteFailure(new ApiError(0, 'network', 'down'));
  assert.equal(unknown.kind, 'unknown');
  assert.equal(unknown.message, DELETE_UNKNOWN);
  const refused = deleteFailure(new ApiError(400, 'invalid_argument', 'a builtin skill cannot be deleted'));
  assert.equal(refused.kind, 'refused');
  assert.equal(refused.message, 'a builtin skill cannot be deleted');

  // The learned card's sentences: the count, the confirm body, the toast,
  // and the unknown-outcome rule.
  assert.equal(learnedCountLine(null), 'Nothing learned yet.');
  assert.equal(learnedCountLine({ count: 0 }), 'Nothing learned yet.');
  assert.equal(learnedCountLine({ count: 1 }), '1 learned skill');
  assert.equal(learnedCountLine({ count: 3 }), '3 learned skills');
  assert.match(resetConfirmBody({ count: 1, dir: '/data/skills' }), /1 learned skill/);
  assert.match(resetConfirmBody({ count: 2, dir: '/data/skills' }), /2 learned skills/);
  assert.match(resetConfirmBody({ count: 2, dir: '/data/skills' }), /\/data\/skills/);
  assert.match(resetConfirmBody({ count: 2, dir: '/data/skills' }), /cannot be undone/);
  assert.equal(resetNotice({ removedSkills: 1 }), 'Removed 1 learned skill.');
  assert.equal(resetNotice({ removedSkills: 2 }), 'Removed 2 learned skills.');
  assert.equal(resetFailure(new ApiError(0, 'network', 'down')).kind, 'unknown');
  assert.equal(resetFailure(new ApiError(400, 'invalid_argument', 'no', true)).kind, 'refused');
  assert.equal(resetFailure(new ApiError(400, 'invalid_argument', 'no', true)).message, 'no');
  // Any 5xx is unknown — the wipe may have run — and the server's own
  // sentence rides along.
  assert.equal(resetUnknown(new ApiError(500, 'internal', 'x', true)), true);
  assert.equal(resetUnknown(new ApiError(502, 'bad_gateway', 'gw', true)), true);
  assert.equal(resetUnknown(new ApiError(409, 'conflict', 'settling', true)), false);
  const five = resetFailure(new ApiError(500, 'internal', 'the reset was recorded, but cleanup is pending', true));
  assert.equal(five.kind, 'unknown');
  assert.ok(five.message.includes('the reset was recorded, but cleanup is pending'), 'the server detail was dropped');
  assert.equal(resetFailure(new ApiError(409, 'conflict', 'settling', true)).kind, 'refused');
});

test('two projects on one folder are one workspace choice', () => {
  const opts = workspaceChoices(state.projects.items);
  assert.deepEqual(opts, [
    { value: '', text: 'Built-in, learned, and global' },
    { value: '/w/proj', text: 'NusaShell, Mirror' },
  ]);
});

// settings.js pulls in the markdown sanitizer, whose vendor bundle degrades
// in this shim document. The nav list never renders markdown, so a no-op
// hook is enough to load it.
const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};
const { SECTION_GROUPS, SettingsNav, SettingsView } = await import('../components/settings.js');

test('Skills sits under Memory in the settings nav', () => {
  const caps = SECTION_GROUPS.find((group) => group.label === 'Capabilities').items.map((item) => item.id);
  assert.deepEqual(caps.slice(caps.indexOf('memory'), caps.indexOf('memory') + 2), ['memory', 'skills']);
});

test('a slow list must not replace the workspace the owner picked', async () => {
  let release;
  skillsApi({
    'GET /api/skills': (call) => {
      if (call.url.includes('workspace=')) return page([skill({ name: 'ws-skill', source: 'workspace', path: '/w/proj/.agents/skills/ws-skill/SKILL.md' })]);
      return new Promise((resolve) => { release = () => resolve(page([skill({ name: 'late-skill' })])); });
    },
  });
  mount();
  await until(() => calls.some((call) => call.method === 'GET' && !call.url.includes('workspace=')), 'the first read did not start');
  const select = doc.querySelector('select[aria-label="Workspace"]');
  select._slim.events.afterChange([{ value: '/w/proj' }]);
  await until(() => doc.body.textContent.includes('ws-skill'), 'the project list did not win');
  release();
  await sleep(30);
  assert.equal(doc.body.textContent.includes('late-skill'), false);
  assert.match(doc.body.textContent, /ws-skill/);
});

test('the browse tab renders no count or budget summary lines', async () => {
  const rows = Array.from({ length: 165 }, (_, i) => skill({ name: `bulk-skill-${String(i).padStart(3, '0')}` }));
  skillsApi({ 'GET /api/skills': page(rows, { learned: { dir: '/data/skills', count: 165 } }) });
  mount();
  await until(() => doc.querySelector('.windowed-list'), 'the list did not render');
  const scroller = doc.querySelector('.windowed-list');
  scroller.scrollTop = 0;
  scroller.dispatchEvent(new Ev('scroll'));
  await until(() => rowOf('bulk-skill-000'), 'the first skill row did not mount');

  const body = doc.body.textContent;
  assert.equal(body.includes('165 skills'), false, 'the skill count rendered');
  assert.ok(searchBox(), 'the search box did not render');
  assert.ok(rowOf('bulk-skill-000'), 'the first skill row did not render');
});

const searchBox = () => [...doc.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === 'Search skills');

test('an empty catalog and a failed read stay different', async () => {
  skillsApi({ 'GET /api/skills': page([]) });
  mount();
  await until(() => doc.body.textContent.includes('No skills in this list'), 'the empty list did not say so');
  render(null, host);
  skillsApi({ 'GET /api/skills': [500, { code: 'internal', detail: 'the catalog could not be read' }] });
  mount();
  await until(() => doc.body.textContent.includes('the catalog could not be read'), 'the failure was not shown');
  assert.equal(doc.body.textContent.includes('No skills in this list'), false);
});

const skillsNavLink = () => [...doc.querySelectorAll('a')].some((a) => a.getAttribute('href') === '#/settings/skills');

function mountSettings() {
  state.route = { view: 'settings', section: 'skills' };
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<div><${SettingsNav} /><${SettingsView} /></div>`, host);
}

test('a server without the skills route shows neither the section nor its nav entry', async () => {
  skillsApi({ 'GET /api/skills': [404, { code: 'route_not_mounted', detail: 'no such route' }] });
  mountSettings();
  await until(() => skillsRouteState() === 'missing', 'the probe did not settle on missing');
  await until(() => state.route.section === 'providers', 'the dead link did not move to the first section');
  assert.equal(skillsNavLink(), false);
  assert.equal(doc.body.textContent.includes('Agents save the procedures'), false);
  assert.equal(doc.body.textContent.includes('Could not load skills'), false);
});

test('the nav has no Skills row until the route has answered', async () => {
  let answer;
  skillsApi({ 'GET /api/skills': () => new Promise((resolve) => { answer = () => resolve(page([skill()])); }) });
  state.route = { view: 'settings', section: 'providers' };
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${SettingsNav} />`, host);
  await until(() => answer, 'the probe did not start');
  await sleep(30);
  assert.equal(skillsRouteState(), 'unknown');
  assert.equal(skillsNavLink(), false, 'a row showed before the route was known');
  answer();
  await until(() => skillsNavLink(), 'the row did not appear once the route answered');
});

test('a direct link to skills on a server without it lands on the first settings section', async () => {
  skillsApi({ 'GET /api/skills': [404, { code: 'route_not_mounted', detail: 'no such route' }] });
  mountSettings();
  await until(() => state.route.section === 'providers', 'the dead link stayed on skills');
  assert.equal(location.hash, '#/settings/providers');
  assert.equal(doc.body.textContent.includes('Could not load skills'), false);
  assert.equal(doc.body.textContent.includes('Agents save the procedures'), false);
});

test('a skills read that fails for another reason stays an error with Retry', async () => {
  skillsApi({ 'GET /api/skills': [500, { code: 'internal', detail: 'the catalog could not be read' }] });
  mountSettings();
  await until(() => doc.body.textContent.includes('Could not load skills') && button(doc.body, 'Retry'), 'the failed read did not stay on the page');
  await until(() => skillsNavLink(), 'the nav did not offer Skills for a route that answered');
  assert.equal(doc.body.textContent.includes('the catalog could not be read'), true);
  assert.equal(doc.body.textContent.includes('The skills every thread can use'), true);
});

// ---- the learned card on the Settings tab ----

const learnedCard = () => [...doc.querySelectorAll('section')].find((el) => el.getAttribute('aria-label') === 'Learned skills');

test('the learned card counts what the server says and gates reset at zero', async () => {
  // count 0: the empty sentence, the path, and a disabled reset.
  skillsApi({ 'GET /api/skills': page([skill({ source: 'builtin', path: '/b/x/SKILL.md' })], { learned: { dir: '/data/skills', count: 0 } }) });
  mount('settings');
  await until(() => learnedCard(), 'the learned card did not render');
  assert.ok(doc.body.textContent.includes('Agents save the procedures they work out here'), 'the card lost its explanation');
  assert.ok(doc.body.textContent.includes('/data/skills'), 'the card lost the learned path');
  assert.ok(doc.body.textContent.includes('Nothing learned yet.'), 'the empty count did not render');
  const emptyReset = button(learnedCard(), RESET_ACTION);
  assert.ok(emptyReset, 'the reset action did not render');
  assert.equal(emptyReset.hasAttribute('disabled'), true, 'an empty library still offered the reset');

  // count 1 and count many: the sentence follows the server's count and
  // the reset arms.
  for (const [count, line] of [[1, '1 learned skill'], [3, '3 learned skills']]) {
    render(null, host);
    skillsApi({ 'GET /api/skills': page([skill()], { learned: { dir: '/data/skills', count } }) });
    mount('settings');
    await until(() => doc.body.textContent.includes(line), `the ${count} count did not render`);
    const reset = button(learnedCard(), RESET_ACTION);
    assert.equal(reset.hasAttribute('disabled'), false, `count ${count} kept the reset disabled`);
  }
});

test('the learned card skeletons until the first page answer, never "Nothing learned yet." early', async () => {
  let answer;
  skillsApi({ 'GET /api/skills': () => new Promise((resolve) => { answer = () => resolve(page([skill()], { learned: { dir: '/data/skills', count: 2 } })); }) });
  mount('settings');
  await until(() => doc.querySelector('[aria-busy="true"]'), 'the first-load skeleton did not render');
  assert.equal(doc.body.textContent.includes('Nothing learned yet.'), false, 'the empty note showed before the server answered');
  assert.equal(learnedCard(), undefined, 'the card rendered before its data');
  await until(() => answer, 'the catalog read did not start');
  answer();
  await until(() => learnedCard() && doc.body.textContent.includes('2 learned skills'), 'the card did not follow the answer');
});

test('a failed first read shows the error with Retry, not the empty note', async () => {
  let fail = true;
  const serve = () => page([skill()], { learned: { dir: '/data/skills', count: 2 } });
  skillsApi({ 'GET /api/skills': () => (fail ? [500, { code: 'internal', detail: 'the catalog could not be read' }] : serve()) });
  mount('settings');
  await until(() => doc.body.textContent.includes('Could not load skills') && button(doc.body, 'Retry'), 'the failed read did not render its error');
  assert.equal(doc.body.textContent.includes('Nothing learned yet.'), false, 'the empty note showed over a failed read');
  assert.equal(learnedCard(), undefined, 'the card rendered over a failed read');

  fail = false;
  button(doc.body, 'Retry').click();
  await until(() => learnedCard() && doc.body.textContent.includes('2 learned skills'), 'the retried read did not render the card');
});

test('a confirmed reset sends the collection delete, toasts the count, and re-reads', async () => {
  let wiped = false;
  skillsApi({
    'GET /api/skills': () => page(wiped ? [] : [skill(), skill({ name: 'second', path: '/data/skills/second/SKILL.md' })],
      { learned: { dir: '/data/skills', count: wiped ? 0 : 2 } }),
    'DELETE /api/skills': () => { wiped = true; return { removedSkills: 2 }; },
  });
  mount('settings');
  await until(() => button(doc.body, RESET_ACTION) && !button(doc.body, RESET_ACTION).hasAttribute('disabled'), 'the reset action stayed disabled');
  assert.ok(doc.body.textContent.includes('2 learned skills'), 'the card count did not render');
  button(doc.body, RESET_ACTION).click();
  await until(() => doc.body.textContent.includes(RESET_TITLE), 'the confirm dialog did not open');
  assert.match(doc.body.textContent, /permanently deletes 2 learned skills in \/data\/skills/);
  assert.match(doc.body.textContent, /cannot be undone/);
  const getsBefore = calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/skills')).length;
  dialogButton(RESET_ACTION).click();
  await until(() => calls.some((c) => c.method === 'DELETE' && c.url === '/api/skills'), 'the reset was not sent');
  const del = calls.find((c) => c.method === 'DELETE' && c.url === '/api/skills');
  assert.equal(del.body, undefined, 'the collection reset sent a body');
  await until(() => state.toasts.some((t) => t.message === 'Removed 2 learned skills.'), 'the counts toast is missing');
  await until(() => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/skills')).length > getsBefore, 'the list was not re-read');
  await until(() => doc.body.textContent.includes('Nothing learned yet.'), 'the empty note did not follow the reset');
  await until(() => button(learnedCard(), RESET_ACTION)?.hasAttribute('disabled'), 'the reset stayed offered on an empty library');
});

test('a reset with no answer keeps the dialog open and offers the reload, never a replay', async () => {
  let deletes = 0;
  skillsApi({
    'GET /api/skills': page([skill()], { learned: { dir: '/data/skills', count: 1 } }),
    'DELETE /api/skills': () => { deletes += 1; throw new TypeError('Failed to fetch'); },
  });
  mount('settings');
  await until(() => button(doc.body, RESET_ACTION) && !button(doc.body, RESET_ACTION).hasAttribute('disabled'), 'the reset action stayed disabled');
  button(doc.body, RESET_ACTION).click();
  await until(() => dialogButton(RESET_ACTION), 'the confirm dialog did not open');
  dialogButton(RESET_ACTION).click();
  await until(() => doc.body.textContent.includes(RESET_UNKNOWN), 'the unknown outcome was not stated');
  assert.equal(deletes, 1, 'the reset was replayed');
  const confirmBtn = dialogButton(RESET_ACTION);
  assert.equal(confirmBtn.hasAttribute('disabled'), true, 'confirm stayed armed after an unknown outcome');
  confirmBtn.click();
  await sleep(20);
  assert.equal(deletes, 1, 'confirm replayed the reset after an unknown outcome');
  assert.ok(button(doc.body, RESET_RELOAD), 'the reload was not offered');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false, 'an unknown outcome was toasted as an error');
  // The reload offer re-reads the catalog — the count rides the same page
  // answer — then closes the dialog.
  button(doc.body, RESET_RELOAD).click();
  await until(() => !doc.body.textContent.includes(RESET_TITLE), 'the dialog stayed open after the reload offer');
  assert.equal(deletes, 1, 'the reload offer sent another reset');
});

test('a refused reset keeps the dialog with the server sentence', async () => {
  skillsApi({
    'GET /api/skills': page([skill()], { learned: { dir: '/data/skills', count: 1 } }),
    'DELETE /api/skills': [409, { code: 'conflict', detail: 'a learned-skill reset is being settled; the library is unavailable until it finishes or the server restarts' }],
  });
  mount('settings');
  await until(() => button(doc.body, RESET_ACTION) && !button(doc.body, RESET_ACTION).hasAttribute('disabled'), 'the reset action stayed disabled');
  button(doc.body, RESET_ACTION).click();
  await until(() => dialogButton(RESET_ACTION), 'the confirm dialog did not open');
  dialogButton(RESET_ACTION).click();
  await until(() => doc.body.textContent.includes('a learned-skill reset is being settled'), 'the refusal was not shown');
  assert.ok(doc.body.textContent.includes(RESET_TITLE), 'the dialog closed on a refusal');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false, 'a refused reset was toasted');
});

test('a per-row delete re-reads the list so the learned count stays true', async () => {
  let deleted = false;
  skillsApi({
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': () => page(deleted ? [] : [skill()], { learned: { dir: '/data/skills', count: deleted ? 0 : 1 } }),
    'DELETE /api/skills/': () => { deleted = true; return [204, null]; },
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Delete'), 'Delete missing');
  // The learned count the settings card gates on is live before the delete.
  showTab('settings');
  await until(() => button(doc.body, RESET_ACTION) && !button(doc.body, RESET_ACTION).hasAttribute('disabled'), 'the reset stayed disabled with a live library');
  showTab('browse');
  await until(() => button(doc.body, 'Delete'), 'Delete left with the tab');
  button(doc.body, 'Delete').click();
  await until(() => dialogButton('Delete'), 'the delete confirm did not open');
  dialogButton('Delete').click();
  await until(() => deleted && !rowOf('release-notes'), 'the row did not leave');
  // The catalog re-read refreshes the count: back on settings the reset
  // is offered no more.
  showTab('settings');
  await until(() => doc.body.textContent.includes('Nothing learned yet.'), 'the empty note did not follow the delete');
  await until(() => button(learnedCard(), RESET_ACTION)?.hasAttribute('disabled'), 'the learned count did not refresh after the delete');
});

// ---- the tabs: the route arg picks Browse or Settings ----

const tabsOf = () => [...doc.querySelectorAll('[role="tablist"] a[role="tab"]')];
const tabLabels = () => tabsOf().map((a) => a.textContent.trim());
const selectedTab = () => tabsOf().find((a) => a.getAttribute('aria-selected') === 'true')?.textContent.trim();

test('browse is the default tab, bare or named, with the learned card off the page', async () => {
  skillsApi({ 'GET /api/skills': page([skill()], { learned: { dir: '/data/skills', count: 2 } }) });
  mount();
  await until(() => rowOf('release-notes'), 'the catalog did not render');
  assert.deepEqual(tabLabels(), ['Browse', 'Settings']);
  assert.equal(selectedTab(), 'Browse');
  assert.ok(searchBox(), 'the catalog search box is missing');
  assert.equal(learnedCard(), undefined, 'the learned card rendered on browse');
  assert.equal(button(doc.body, RESET_ACTION), undefined, 'the reset action rendered on browse');

  showTab('browse');
  await sleep(20);
  assert.equal(selectedTab(), 'Browse');
  assert.ok(rowOf('release-notes'), 'the browse arg dropped the catalog');
});

test('the settings tab holds the learned card and none of the catalog chrome', async () => {
  skillsApi({ 'GET /api/skills': page([skill()], { learned: { dir: '/data/skills', count: 1 } }) });
  mount('settings');
  await until(() => learnedCard(), 'the learned card did not render');
  assert.equal(selectedTab(), 'Settings');
  assert.equal(searchBox(), undefined, 'the catalog search rendered on settings');
  assert.equal(rowOf('release-notes'), undefined, 'a catalog row rendered on settings');
});

test('an unknown tab arg renders browse and leaves the address alone', async () => {
  history.replaceState(null, '', '/#/settings/skills/nope');
  skillsApi({ 'GET /api/skills': page([skill()]) });
  mount('nope');
  await until(() => rowOf('release-notes'), 'the browse fallback did not render');
  assert.equal(location.hash, '#/settings/skills/nope', 'the page rewrote the address');
  assert.equal(selectedTab(), 'Browse');
});

test('the diagnostics box belongs to the browse tab alone', async () => {
  skillsApi({ 'GET /api/skills': page([skill()], { diagnostics: ['the name "gone" is still owned by the loop'] }) });
  mount();
  const diag = () => doc.body.textContent.includes('Some skills could not be read');
  await until(diag, 'the diagnostics did not render on browse');
  showTab('settings');
  await until(() => learnedCard(), 'the learned card did not render');
  assert.equal(diag(), false, 'the diagnostics rendered on settings');
  showTab('browse');
  await until(diag, 'the diagnostics did not come back on browse');
});

test('the list shows group labels, descriptions, and diagnostics on demand', async () => {
  skillsApi({
    'GET /api/skills/loose-note': { data: detail({ name: 'loose-note' }) },
    'GET /api/skills/coding-workflow': { data: detail({ name: 'coding-workflow', source: 'builtin', description: 'Shipped with the app' }) },
    'GET /api/skills': page([
      skill({ name: 'release-notes' }),
      skill({ name: 'loose-note', path: '/data/skills/loose-note/SKILL.md' }),
      skill({ name: 'own-note', description: 'Mine', source: 'global', path: '/g/own-note/SKILL.md' }),
      skill({ name: 'coding-workflow', description: 'Shipped with the app', source: 'builtin', path: '/data/builtin-skills/coding-workflow/SKILL.md' }),
    ], { diagnostics: ['the name "gone" is still owned by the loop, but its file is gone'] }),
  });
  mount();
  await until(() => doc.body.textContent.includes('loose-note'), 'the list did not render');
  const body = doc.body.textContent;
  // Group headers label whose skill each row is; rows carry the name and
  // the description only — no path, no state words.
  for (const label of ['Learned', 'Owner', 'Built in']) {
    assert.ok(body.includes(label), `the ${label} group header did not render`);
  }
  assert.equal(rowOf('release-notes').textContent.includes('/data/skills'), false, 'the row grew the path');
  assert.equal(rowOf('coding-workflow').textContent.includes('/data/builtin-skills'), false, 'the row grew the path');
  // Diagnostics sit in a closed Disclosure until opened.
  assert.equal(body.includes('the name "gone" is still owned by the loop'), false);
  const diagToggle = [...doc.querySelectorAll('button')].find((el) => el.textContent.includes('Some skills could not be read'));
  assert.ok(diagToggle, 'the diagnostics disclosure is missing');
  diagToggle.click();
  await until(() => doc.body.textContent.includes('the name "gone" is still owned by the loop'), 'the diagnostics did not open');
  // A learned detail carries its path and Delete; a builtin one carries
  // neither a delete nor any loop vocabulary.
  await pickSkill('loose-note');
  await until(() => doc.body.textContent.includes('/data/skills/loose-note/SKILL.md'), 'the detail lost the path');
  await until(() => button(doc.body, 'Delete'), 'the learned detail lost its delete');
  await pickSkill('coding-workflow');
  await until(() => doc.body.textContent.includes('Shipped with the app'), 'the builtin detail did not render');
  assert.equal(button(doc.querySelector('.skills-detail'), 'Delete'), undefined, 'a builtin skill offered Delete');
  assert.equal(doc.body.textContent.includes('Loop may change'), false);
  const controls = [...doc.querySelectorAll('button, a')].map((el) => (el.textContent || '') + (el.getAttribute('href') || ''));
  assert.equal(controls.some((text) => /accept|dismiss|proposal|review|improve/i.test(text)), false);
});

test('the catalog row is condensed, and the pane tracks the narrow view', async () => {
  skillsApi({
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': page([skill()]),
  });
  mount();
  await until(() => rowOf('release-notes'), 'the list did not render');

  const row = rowOf('release-notes');
  const pick = row.querySelector('button');
  assert.equal(pick.getAttribute('data-catalog-row'), 'release-notes');
  // Two lines: the name, then one truncated description. No path.
  assert.equal(row.textContent.includes('Use when writing release notes'), true, 'the description line is missing');
  assert.equal(row.textContent.includes('/data/skills'), false, 'the row grew the path');
  assert.ok(row.querySelector('.truncate'), 'the description lost its ellipsis');
  assert.equal(row.querySelectorAll('button').length, 2, 'the row grew an action beyond pick and reference');

  const pane = () => doc.querySelector('.skills-pane');
  assert.ok(pane(), 'the work area lost its container class');
  assert.equal(pane().getAttribute('data-view'), 'list');
  assert.ok(doc.querySelector('.skills-back'), 'the Back control is missing');

  await pickSkill('release-notes');
  await until(() => pane()?.getAttribute('data-view') === 'detail', 'the pick did not open the detail view');
  assert.equal(rowOf('release-notes').querySelector('button').getAttribute('aria-current'), 'true');

  doc.querySelector('.skills-back').click();
  await until(() => pane()?.getAttribute('data-view') === 'list', 'Back did not return to the list view');
  assert.equal(rowOf('release-notes').querySelector('button').getAttribute('aria-current'), 'true', 'the selection did not survive Back');
});

test('Delete asks once, names the folder, and removes the row on 204', async () => {
  let items = [
    skill(),
    skill({ name: 'other', path: '/data/skills/other/SKILL.md', description: 'Another learned skill' }),
  ];
  skillsApi({
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': () => page(items, { learned: { dir: '/data/skills', count: items.length } }),
    'DELETE /api/skills/': () => { items = items.filter((r) => r.name !== 'release-notes'); return [204, null]; },
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Delete'), 'Delete missing');
  button(doc.body, 'Delete').click();
  await until(() => doc.body.textContent.includes(deleteConfirmTitle('release-notes')), 'confirm missing');
  assert.match(doc.body.textContent, /deletes release-notes's folder with everything in it/);
  assert.match(doc.body.textContent, /Other skills are untouched/);
  assert.ok(dialogButton('Keep'));
  dialogButton('Delete').click();
  await until(() => calls.some((c) => c.method === 'DELETE'), 'delete not sent');
  const del = calls.find((c) => c.method === 'DELETE');
  assert.equal(del.url, '/api/skills/release-notes');
  assert.deepEqual(del.body, { digest: 'd1' });
  await until(() => rowOf('other') && !rowOf('release-notes'), 'row did not leave without reload');
});

test('a 404 delete treats the skill as already gone', async () => {
  let gone = false;
  skillsApi({
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': () => page(gone ? [] : [skill()], { learned: { dir: '/data/skills', count: gone ? 0 : 1 } }),
    'DELETE /api/skills/': () => { gone = true; return [404, { code: 'not_found', detail: 'unknown' }]; },
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Delete'), 'Delete missing');
  button(doc.body, 'Delete').click();
  await until(() => dialogButton('Keep'), 'confirm missing');
  dialogButton('Delete').click();
  await until(() => !rowOf('release-notes'), '404 did not remove the row');
  assert.equal(state.toasts[0]?.message, DELETE_GONE);
});

test('a refused delete keeps the row and the server sentence', async () => {
  skillsApi({
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': page([skill()]),
    'DELETE /api/skills/': [400, { code: 'invalid_argument', detail: 'a builtin skill cannot be deleted' }],
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Delete'), 'Delete missing');
  button(doc.body, 'Delete').click();
  await until(() => dialogButton('Keep'), 'confirm missing');
  dialogButton('Delete').click();
  await until(() => doc.body.textContent.includes('a builtin skill cannot be deleted'), 'refusal missing');
  assert.ok(rowOf('release-notes'), 'row left after a refusal');
});

test('a delete with no answer keeps the row and says the result is unknown', async () => {
  skillsApi({
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': page([skill()]),
    'DELETE /api/skills/': () => { throw new TypeError('Failed to fetch'); },
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Delete'), 'Delete missing');
  button(doc.body, 'Delete').click();
  await until(() => dialogButton('Keep'), 'confirm missing');
  dialogButton('Delete').click();
  await until(() => doc.body.textContent.includes(DELETE_UNKNOWN), 'unknown outcome missing');
  assert.ok(rowOf('release-notes'));
  assert.ok(button(doc.body, 'Reload list'));
});

test('Keep closes the confirm without sending a delete', async () => {
  skillsApi({
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': page([skill()]),
    'DELETE /api/skills/': [204, null],
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Delete'), 'Delete missing');
  button(doc.body, 'Delete').click();
  await until(() => dialogButton('Keep'), 'confirm missing');
  dialogButton('Keep').click();
  await until(() => !doc.body.textContent.includes(deleteConfirmTitle('release-notes')), 'confirm stayed');
  assert.equal(calls.some((c) => c.method === 'DELETE'), false);
  assert.ok(rowOf('release-notes'));
});

// ---- the browse surface: search, groups, the file tree, and the preview ----

const detail = (over = {}) => ({
  name: 'release-notes',
  description: 'Use when writing release notes',
  source: 'nusashell',
  digest: 'd1',
  command: false,
  body: '---\nname: release-notes\ndescription: Use when writing release notes\nlicense: MIT\n---\n\n# Steps\n\nDo the thing.\n',
  frontmatter: [{ key: 'license', value: 'MIT' }],
  tree: [
    { path: 'SKILL.md', kind: 'file', size: 140, preview: 'markdown' },
    { path: 'references', kind: 'dir', size: 0, preview: '' },
    { path: 'references/guide.md', kind: 'file', size: 80, preview: 'markdown' },
    { path: 'scripts', kind: 'dir', size: 0, preview: '' },
    { path: 'scripts/blob.bin', kind: 'file', size: 999, preview: 'binary' },
  ],
  truncated: false,
  ...over,
});

// The detail and file routes must precede the bare list prefix — mockApi
// matches by prefix in order.
const skillsBrowseApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  ...table,
  'GET /api/skills': page(table.__items || [skill()]),
});

test('the group table and the tree are pure functions of the rows', () => {
  const tree = buildSkillTree(detail().tree);
  assert.equal(tree.length, 3);
  const refs = tree.find((n) => n.path === 'references');
  assert.equal(refs.kind, 'dir');
  assert.deepEqual(refs.children.map((c) => c.path), ['references/guide.md']);
  const scripts = tree.find((n) => n.path === 'scripts');
  assert.equal(scripts.children[0].preview, 'binary');
  assert.equal(findSkillNode(tree, 'scripts/blob.bin').size, 999);
  assert.equal(findSkillNode(tree, 'missing'), null);

  // An orphan under a cut parent lands under its nearest listed ancestor.
  const orphan = buildSkillTree([
    { path: 'a', kind: 'dir', size: 0, preview: '' },
    { path: 'a/b/c.txt', kind: 'file', size: 1, preview: 'text' },
  ]);
  assert.equal(orphan[0].children[0].path, 'a/b/c.txt');

  assert.deepEqual(frontmatterRows(detail()), [{ key: 'license', value: 'MIT' }]);
  assert.deepEqual(frontmatterRows({ frontmatter: 'nope' }), []);
  assert.deepEqual(frontmatterRows({ frontmatter: [{ key: '' }, { key: 'k' }] }), [{ key: 'k' }]);

  assert.equal(previewKind({ kind: 'dir' }), 'none');
  assert.equal(previewKind({ kind: 'file', preview: 'binary' }), 'binary');
  assert.equal(previewKind({ kind: 'file', preview: 'oversize' }), 'oversize');
  assert.equal(previewKind({ kind: 'file', preview: 'markdown' }), 'markdown');
  assert.equal(previewKind({ kind: 'file', preview: 'text' }), 'text');

  assert.equal(defaultSkillFile(detail()), 'SKILL.md');
  assert.equal(defaultSkillFile(detail({ tree: [{ path: 'x.txt', kind: 'file', size: 1, preview: 'text' }] })), 'x.txt');
  assert.equal(defaultSkillFile({ tree: [] }), '');

  assert.equal(skillBodyText(detail().body), '# Steps\n\nDo the thing.\n');
  assert.equal(skillBodyText('no fence\nhere'), 'no fence\nhere');
  assert.equal(skillBodyText('---\nunterminated'), '---\nunterminated');
});

// serveCatalog answers GET /api/skills the way the server does: q is a
// case-insensitive substring over name, description, and path; group is a
// comma-separated display-group filter; the page is group-rank then name
// order; total counts the q+group matches, catalog the unfiltered rows,
// and counts the per-group breakdown over the q matches ignoring group.
const GROUP_RANK = { learned: 0, owner: 1, builtin: 2, plugin: 3 };
const serveCatalog = (rows) => (call) => {
  const url = new URL(call.url, 'http://local');
  const q = (url.searchParams.get('q') || '').trim().toLowerCase();
  const groups = (url.searchParams.get('group') || '').split(',').map((g) => g.trim()).filter(Boolean);
  const offset = +(url.searchParams.get('offset') || 0);
  const limit = +(url.searchParams.get('limit') || 100);
  const matched = rows.filter((r) => !q || [r.name, r.description, r.path].some((v) => String(v ?? '').toLowerCase().includes(q)));
  const counts = {};
  for (const r of matched) counts[r.group] = (counts[r.group] || 0) + 1;
  const sorted = [...matched].sort((a, b) => (GROUP_RANK[a.group] ?? 9) - (GROUP_RANK[b.group] ?? 9) || String(a.name).localeCompare(String(b.name)));
  const filtered = groups.length ? sorted.filter((r) => groups.includes(r.group)) : sorted;
  return page(filtered.slice(offset, offset + limit), { total: filtered.length, catalog: rows.length, counts, offset, limit });
};

test('the search field asks the server and Clear filters restores it', async () => {
  skillsApi({
    'GET /api/skills': serveCatalog([
      skill(),
      skill({ name: 'deploy-day', description: 'Ship the thing', source: 'builtin', path: '/data/builtin/deploy-day/SKILL.md' }),
    ]),
  });
  mount();
  await until(() => rowOf('release-notes') && rowOf('deploy-day'), 'the list did not render');

  const search = searchBox();
  search.value = 'deploy';
  search.dispatchEvent(new Ev('input', { bubbles: true }));
  await until(() => calls.some((c) => c.method === 'GET' && c.url.includes('q=deploy')), 'the search did not reach the server');
  await until(() => !rowOf('release-notes') && rowOf('deploy-day'), 'the search did not narrow');

  search.value = 'zzz-nothing';
  search.dispatchEvent(new Ev('input', { bubbles: true }));
  await until(() => doc.body.textContent.includes('No skills match'), 'the zero-results state did not render');
  button(doc.body, 'Clear filters').click();
  await until(() => rowOf('release-notes') && rowOf('deploy-day'), 'Clear filters did not restore the list');
});

test('the group select asks the server once per pick and All groups clears it', async () => {
  skillsApi({
    'GET /api/skills': serveCatalog([
      skill(),
      skill({ name: 'built-in-one', description: 'Shipped', source: 'builtin', path: '/b/built-in-one/SKILL.md' }),
      skill({ name: 'own-note', description: 'Mine', source: 'global', path: '/g/own-note/SKILL.md' }),
    ]),
  });
  mount();
  await until(() => rowOf('release-notes') && rowOf('built-in-one') && rowOf('own-note'), 'the list did not render');

  // One select names every populated group with its server count; the
  // empty plugin group has no option.
  const groupSelect = () => [...doc.querySelectorAll('select')].find((el) => el.getAttribute('aria-label') === SKILL_GROUPS_LABEL);
  assert.ok(groupSelect(), 'the group select is missing');
  await until(() => (groupSelect()._slim?.data?.length ?? 0) >= 4, 'the group options did not load');
  assert.deepEqual(groupSelect()._slim.data.map((o) => o.text), ['All groups', 'Learned (1)', 'Owner (1)', 'Built in (1)']);

  const groupCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/skills?') && c.url.includes('group='));
  groupSelect()._slim.events.afterChange([{ value: 'builtin' }]);
  await until(() => groupCalls().length === 1, 'the select did not ask the server');
  assert.ok(groupCalls()[0].url.includes('group=builtin'), 'the select sent the wrong group');
  await until(() => !rowOf('release-notes') && !rowOf('own-note') && rowOf('built-in-one'), 'the select did not filter');
  groupSelect()._slim.events.afterChange([{ value: '' }]);
  await until(() => rowOf('release-notes') && rowOf('own-note'), 'All groups did not clear');
  assert.equal(groupCalls().length, 1, 'clearing the group sent another group read');
});

test('a row click reads the detail once and renders the tree, info block, and formatted body', async () => {
  skillsBrowseApi({
    __items: [skill()],
    'GET /api/skills/release-notes/files/references/guide.md': { data: { path: 'references/guide.md', content: '# Guide\n\nFollow it.\n', truncated: false } },
    'GET /api/skills/release-notes': { data: detail() },
  });
  mount();
  await until(() => rowOf('release-notes'), 'the list did not render');
  const reads = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/skills/release-notes').length;
  assert.equal(reads(), 0, 'the detail was read before a selection');

  rowOf('release-notes').querySelector('button').click();
  await until(() => doc.body.textContent.includes('Do the thing.'), 'the formatted body did not render');
  assert.equal(reads(), 1, 'the detail was read more than once');
  assert.equal(doc.body.textContent.includes('license'), true, 'the frontmatter key did not render');
  assert.equal(doc.body.textContent.includes('MIT'), true);
  assert.equal(doc.body.textContent.includes('name: release-notes'), false, 'the fence stayed in the formatted view');
  assert.ok(doc.body.textContent.includes('references'), 'the folder did not render');
  // Folders start collapsed: the file inside is not mounted until opened.
  assert.equal(doc.body.textContent.includes('guide.md'), false, 'a collapsed folder leaked its file');
  dirBtn('references').click();
  await until(() => doc.body.textContent.includes('guide.md'), 'the folder did not open');

  // Raw source shows the untouched body, fence and all.
  button(doc.body, 'Raw source').click();
  await until(() => doc.body.textContent.includes('name: release-notes'), 'the raw source did not render');
  button(doc.body, 'Formatted').click();
  await until(() => doc.body.textContent.includes('Do the thing.') && !doc.body.textContent.includes('name: release-notes'), 'the formatted view did not come back');

  // The supporting markdown file reads on click, through the sub-read route.
  const fileBtn = [...doc.querySelectorAll('button')].find((el) => el.textContent.includes('guide.md'));
  fileBtn.click();
  await until(() => doc.body.textContent.includes('Follow it.'), 'the supporting file did not render');
  assert.ok(calls.some((c) => c.url === '/api/skills/release-notes/files/references/guide.md'), 'the file sub-read was not sent');
});

test('relative links inside a skill document resolve from the document folder', async () => {
  skillsBrowseApi({
    __items: [skill()],
    'GET /api/skills/release-notes/files/references/guide.md': {
      data: { path: 'references/guide.md', content: '# Guide\n\n[sib](sibling.md)\n', truncated: false },
    },
    'GET /api/skills/release-notes': { data: detail({
      body: '---\nname: release-notes\ndescription: Use when writing release notes\n---\n\n# Steps\n\nDo the thing. See [the guide](references/guide.md).\n',
    }) },
  });
  mount();
  await until(() => rowOf('release-notes'), 'the list did not render');
  rowOf('release-notes').querySelector('button').click();
  await until(() => doc.body.textContent.includes('Do the thing.'), 'the detail did not render');

  // SKILL.md's own links carry from = its absolute path.
  await until(() => [...doc.querySelectorAll('a[data-file]')]
    .some((a) => a.dataset.file === 'references/guide.md'), 'the served document link never rendered');
  const served = [...doc.querySelectorAll('a[data-file]')]
    .find((a) => a.dataset.file === 'references/guide.md');
  const servedHref = new URL(served.getAttribute('href'), 'http://x');
  assert.equal(servedHref.pathname, '/api/files');
  assert.equal(servedHref.searchParams.get('path'), 'references/guide.md');
  assert.equal(servedHref.searchParams.get('from'), '/data/skills/release-notes/SKILL.md');

  // A supporting file's links resolve from that file's own folder.
  dirBtn('references').click();
  await until(() => doc.body.textContent.includes('guide.md'), 'the folder did not open');
  [...doc.querySelectorAll('button')].find((el) => el.textContent.includes('guide.md')).click();
  await until(() => doc.body.textContent.includes('sib'), 'the supporting file did not render');
  await until(() => [...doc.querySelectorAll('a[data-file]')]
    .some((a) => a.dataset.file === 'sibling.md'), 'the supporting file link never rendered');
  const inner = [...doc.querySelectorAll('a[data-file]')]
    .find((a) => a.dataset.file === 'sibling.md');
  const innerHref = new URL(inner.getAttribute('href'), 'http://x');
  assert.equal(innerHref.searchParams.get('path'), 'sibling.md');
  assert.equal(innerHref.searchParams.get('from'), '/data/skills/release-notes/references/guide.md');
});

test('a binary file shows its metadata and is never fetched', async () => {
  skillsBrowseApi({
    __items: [skill()],
    'GET /api/skills/release-notes': { data: detail() },
  });
  mount();
  await until(() => rowOf('release-notes'), 'the list did not render');
  rowOf('release-notes').querySelector('button').click();
  await until(() => doc.body.textContent.includes('Do the thing.'), 'the detail did not render');

  dirBtn('scripts').click();
  await until(() => doc.body.textContent.includes('blob.bin'), 'the folder did not open');
  const binBtn = [...doc.querySelectorAll('button')].find((el) => el.textContent.includes('blob.bin'));
  binBtn.click();
  await until(() => doc.body.textContent.includes('Binary file — not previewable'), 'the binary note did not render');
  await sleep(30);
  assert.equal(calls.some((c) => c.url.includes('/files/scripts/blob.bin')), false, 'a binary file was fetched');
});

test('a plugin command row previews its one file from the body, with no sub-read', async () => {
  skillsBrowseApi({
    __items: [skill({ name: 'cmd-row', command: true, source: 'plugin', path: '/plugins/x/commands/review.md' })],
    'GET /api/skills/cmd-row': { data: detail({
      name: 'cmd-row', command: true, source: 'plugin',
      body: '# Review\n\nCheck the diff.\n',
      tree: [{ path: 'review.md', kind: 'file', size: 30, preview: 'markdown' }],
      frontmatter: [],
    }) },
  });
  mount();
  await until(() => rowOf('cmd-row'), 'the list did not render');
  rowOf('cmd-row').querySelector('button').click();
  await until(() => doc.body.textContent.includes('Check the diff.'), 'the command body did not render');
  assert.equal(doc.body.textContent.includes('Command'), true, 'the command chip did not render');
  await sleep(30);
  assert.equal(calls.some((c) => c.url.includes('/files/')), false, 'a command file was sub-read');
});

test('a detail 404 says the skill is gone and falls back to the next row', async () => {
  skillsBrowseApi({
    __items: [skill({ name: 'gone-skill' }), skill({ name: 'stays-here' })],
    'GET /api/skills/gone-skill': [404, { code: 'not_found', detail: 'no such skill' }],
    'GET /api/skills/stays-here': { data: detail({ name: 'stays-here' }) },
  });
  mount();
  await until(() => rowOf('gone-skill') && rowOf('stays-here'), 'the list did not render');
  rowOf('gone-skill').querySelector('button').click();
  await until(() => doc.body.textContent.includes('This skill is no longer in the list.'), 'the gone notice did not render');
  await until(() => doc.body.textContent.includes('Do the thing.'), 'the fallback detail did not render');
});

test('a detail read that fails for another reason offers Retry in the pane', async () => {
  skillsBrowseApi({
    __items: [skill()],
    'GET /api/skills/release-notes': [500, { code: 'internal', detail: 'the catalog could not be read' }],
  });
  mount();
  await until(() => rowOf('release-notes'), 'the list did not render');
  rowOf('release-notes').querySelector('button').click();
  await until(() => doc.body.textContent.includes('Could not read this skill.') && doc.body.textContent.includes('the catalog could not be read'), 'the detail error did not render');
  assert.ok(button(doc.body, 'Retry'), 'the detail error offered no retry');
});

test('the detail header carries the skill once, with its path and source', async () => {
  skillsBrowseApi({
    __items: [skill()],
    'GET /api/skills/release-notes': { data: detail() },
  });
  mount();
  await pickSkill('release-notes');
  const pane = () => doc.querySelector('.skills-detail');
  await until(() => pane()?.textContent.includes('Do the thing.'), 'the detail did not render');

  const text = pane().textContent;
  assert.equal((text.match(/Use when writing release notes/g) || []).length, 1, 'the description rendered twice');
  assert.ok(text.includes('/data/skills/release-notes/SKILL.md'), 'the path is missing from the header');
  assert.ok(text.includes('Learned'), 'the source label is missing');
  assert.ok(button(pane(), 'Delete'), 'Delete is not in the header');
  assert.equal(button(pane(), 'Change'), undefined, 'a move control survived');
});

test('the header action slot lives in the wrapping title row', async () => {
  skillsBrowseApi({
    __items: [skill()],
    'GET /api/skills/release-notes': { data: detail() },
  });
  mount();
  await pickSkill('release-notes');
  const pane = () => doc.querySelector('.skills-detail');
  await until(() => pane()?.textContent.includes('Do the thing.'), 'the detail did not render');

  const slot = button(pane(), 'Delete').closest('.ms-auto');
  assert.ok(slot, 'the action slot is missing');
  const row = slot.parentElement;
  assert.ok(row.classList.contains('flex'), 'the title row is not a flex container');
  assert.ok(row.classList.contains('flex-wrap'), 'the title row does not wrap, so narrow panes clip the actions');
});

test('the file tree starts collapsed and opens one folder at a time', async () => {
  skillsBrowseApi({
    __items: [skill()],
    'GET /api/skills/release-notes': { data: detail() },
  });
  mount();
  await pickSkill('release-notes');
  await until(() => doc.body.textContent.includes('Do the thing.'), 'the detail did not render');

  assert.ok(doc.body.textContent.includes('SKILL.md'), 'the root file is not listed');
  assert.equal(doc.body.textContent.includes('guide.md'), false);
  assert.equal(dirBtn('references').getAttribute('aria-expanded'), 'false');
  dirBtn('references').click();
  await until(() => doc.body.textContent.includes('guide.md'), 'the folder did not open');
  assert.equal(dirBtn('references').getAttribute('aria-expanded'), 'true');
  dirBtn('references').click();
  await until(() => !doc.body.textContent.includes('guide.md'), 'the folder did not close');
});

test('the preview has one raw toggle, stacked metadata, and no definition list', async () => {
  skillsBrowseApi({
    __items: [skill()],
    'GET /api/skills/release-notes': { data: detail() },
  });
  mount();
  await pickSkill('release-notes');
  const pane = () => doc.querySelector('.skills-detail');
  await until(() => pane()?.textContent.includes('Do the thing.'), 'the detail did not render');

  const toggles = [...pane().querySelectorAll('button')].filter((el) => el.textContent.trim() === 'Raw source' || el.textContent.trim() === 'Formatted');
  assert.equal(toggles.length, 1, 'the raw toggle is not single');
  assert.equal(pane().querySelector('dl'), null, 'a definition list survived');
  assert.equal(pane().querySelector('dt'), null);
  assert.ok(pane().textContent.includes('license:'), 'the frontmatter key lost its stacked line');
  assert.ok(pane().textContent.includes('MIT'), 'the frontmatter value did not render');
});

test('a truncated tree keeps its note above the preview', async () => {
  skillsBrowseApi({
    __items: [skill()],
    'GET /api/skills/release-notes': { data: detail({ truncated: true }) },
  });
  mount();
  await pickSkill('release-notes');
  await until(() => doc.body.textContent.includes(SKILL_TREE_TRUNCATED), 'the truncation note did not render');
});

test('data-fill marks the wide browse tab only, and the catalog list fills its pane', async () => {
  skillsApi({ 'GET /api/skills': page([skill()]) });
  mount();
  await until(() => rowOf('release-notes'), 'the list did not render');
  const root = () => host.firstElementChild;
  assert.ok(root().hasAttribute('data-fill'), 'wide browse lost data-fill');
  const list = doc.querySelector('.windowed-list');
  assert.ok(list, 'the wide catalog lost its windowed list');
  assert.equal(list.style.height, '100%', 'the catalog list lost its fill height');

  showTab('settings');
  await sleep(20);
  assert.equal(root().hasAttribute('data-fill'), false, 'the settings tab grew data-fill');
  showTab('browse');
  await sleep(20);
  assert.ok(root().hasAttribute('data-fill'), 'browse lost data-fill on the way back');
});

test('a narrow screen gets the paged list and no data-fill', async () => {
  const prev = globalThis.matchMedia;
  globalThis.matchMedia = () => ({ matches: false });
  try {
    skillsApi({ 'GET /api/skills': page([skill()]) });
    mount();
    await until(() => doc.body.textContent.includes('release-notes'), 'the list did not render');
    assert.equal(host.firstElementChild.hasAttribute('data-fill'), false, 'narrow browse grew data-fill');
    assert.ok(doc.querySelector('.skills-narrow-list'), 'the narrow pager is missing');
    assert.ok(doc.querySelector('.windowed-list') === null, 'the narrow layout mounted the windowed list');
    assert.ok(button(doc.body, 'Next'), 'the narrow pager lost its Next');
  } finally {
    globalThis.matchMedia = prev;
  }
});

test('a delete on a second-page row re-reads every held page, with no skeleton', async () => {
  const rows = Array.from({ length: 250 }, (_, i) => {
    const name = `s${String(i).padStart(3, '0')}`;
    return skill({
      name,
      description: `Skill number ${i}`,
      path: `/data/skills/${name}/SKILL.md`,
    });
  });
  skillsApi({
    'GET /api/skills/s150': { data: detail({ name: 's150' }) },
    'GET /api/skills': serveCatalog(rows),
    'DELETE /api/skills/': [204, null],
  });
  mount();
  await until(() => rowOf('s000'), 'the first page did not render');

  // Scroll the windowed list to its end: onEndReached loads page two.
  const scroller = doc.querySelector('.windowed-list');
  const pageCalls = (offset) => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/skills?') && c.url.includes(`offset=${offset}`));
  scroller.scrollTop = 1e9;
  scroller.dispatchEvent(new Ev('scroll'));
  await until(() => pageCalls(100).length === 1, 'the second page was not read');

  // Find the page-two row inside the window and open it: sweep the
  // scroll offset down until the row mounts.
  scroller.scrollTop = 0;
  scroller.dispatchEvent(new Ev('scroll'));
  for (let i = 0; i < 45 && !rowOf('s150'); i++) {
    scroller.scrollTop = (scroller.scrollTop || 0) + 400;
    scroller.dispatchEvent(new Ev('scroll'));
    await sleep(15);
  }
  await pickSkill('s150');
  await until(() => button(doc.body, 'Delete'), 'Delete missing');
  button(doc.body, 'Delete').click();
  await until(() => dialogButton('Delete'), 'the delete confirm did not open');
  dialogButton('Delete').click();
  await until(() => calls.some((c) => c.method === 'DELETE' && c.url === '/api/skills/s150'), 'the delete was not sent');

  // The reload re-read offsets 0 and 100 once each — both held pages —
  // swapped quietly: no skeleton came back over the held rows.
  await until(() => pageCalls(0).length === 2, 'the reload did not re-read the first page exactly once');
  await until(() => pageCalls(100).length === 2, 'the reload did not re-read the second page exactly once');
  assert.equal(pageCalls(200).length, 0, 'the reload fetched past the held pages');
  assert.equal(doc.querySelectorAll('.skeleton').length, 0, 'a skeleton came back over held rows');
});
