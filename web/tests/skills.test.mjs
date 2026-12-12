// The Skills page against the documented contract: stubbed fetch, the four
// labels, a level move, and the two failures. Nothing here is a live server.
import { calls, mockApi, sleep } from './env.mjs';
import { Ev, doc, installDOM } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { ApiError } from '../lib/api.js';
import { dismissToast, state } from '../lib/store.js';
import { ConfirmHost } from '../components/ui.js';
import { Skills } from '../components/skills.js';
import {
  CATALOG_FULL, CATALOG_NO_BUDGET, CHANGES_EMPTY, CHANGES_HEADING, CHANGE_AFTER, CHANGE_BEFORE, CHANGE_REVERTED,
  DELETE_GONE, DELETE_UNKNOWN, MODE_NO_MODEL, MODE_READ_FAILED, MODE_UPDATED, MODE_SENTENCE, MOVE_UNKNOWN,
  RESET_ACTION, RESET_EMPTY, RESET_TITLE, RESET_UNKNOWN,
  REVERT_UNKNOWN, REVIEW_HEADING, REVIEW_NEVER, REVIEW_OPEN_THREAD, REVIEW_RUNNING, REVIEW_SINCE,
  REVIEW_VIEW_CHANGE, SKILL_GONE, UNTRACKED_REASON,
  buildSkillTree, catalogBudgetLine, changeTitle, defaultSkillFile, deleteConfirmBody, deleteConfirmTitle, deleteFailure, deletedNotice,
  filterSkills, findSkillNode, frontmatterRows, modeSentence, previewKind, resetConfirmBody, resetFailure, resetNotice,
  resetSkillsRoute, resetStripNote, resetSummaryReady, resetUnknown, reviewLine, reviewResultText,
  revertBody, revertFailure, revertTitle, revertedNotice, savedImprovement, skillBodyText, skillGroups, skillMatches,
  skillDeletable, skillLabel, skillMovable, skillMoveFailure, skillsRouteState, utilityAssigned, workspaceChoices,
} from '../lib/skills.js';

installDOM();

const skill = (over = {}) => ({
  name: 'release-notes',
  description: 'Use when writing release notes',
  source: 'nusashell',
  path: '/data/skills/release-notes/SKILL.md',
  digest: 'd1',
  level: 'agent',
  tracked: true,
  changed: false,
  changedCause: '',
  ...over,
});

const page = (items, extra = {}) => ({
  data: items,
  diagnostics: extra.diagnostics ?? [],
  ...(extra.budget !== undefined ? { budget: extra.budget } : {}),
  ...(extra.review !== undefined ? { review: extra.review } : {}),
  ...(extra.reset !== undefined ? { reset: extra.reset } : {}),
});

const resetSummary = (over = {}) => ({ learnedSkills: 2, proposals: 3, available: true, ...over });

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
const submitMove = () => doc.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
const rowOf = (name) => [...doc.querySelectorAll('li')].find((el) => el.textContent.includes(name));

// An absent mode leaf and no applied change keep catalog tests free of the
// strip and of change rows.
const skillsApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  'GET /api/skill-changes': { data: [] },
  ...table,
});

let host;

beforeEach(() => {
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

function mount() {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Skills} /><${ConfirmHost} />`, host);
  return host;
}

test('the four labels, and a locked source stays locked', () => {
  assert.equal(skillLabel(skill()), 'Loop may change');
  assert.equal(skillLabel(skill({ level: 'user' })), 'Only you');
  assert.equal(skillLabel(skill({ changed: true, level: 'user', changedCause: "the skill's file changed since its row was written" })), "the skill's file changed since its row was written");
  assert.equal(skillLabel(skill({ changed: true, level: 'user', changedCause: '' })), 'Only you');
  assert.equal(skillLabel(skill({ changed: false, level: 'user', changedCause: '' })), 'Only you');
  assert.equal(skillLabel(skill({ source: 'builtin', level: 'agent', tracked: true })), 'Locked');
  assert.equal(skillLabel(skill({ source: 'global', changed: true })), 'Locked');
  assert.equal(skillLabel(skill({ source: 'global', changed: true, changedCause: "the skill's file changed since its row was written" })), "the skill's file changed since its row was written");
  assert.equal(skillLabel(skill({ source: 'workspace', level: 'agent' })), 'Locked');
  assert.equal(skillLabel(skill({ source: 'other', level: 'agent' })), 'Loop may change');
  assert.equal(skillMovable(skill()), true);
  assert.equal(skillMovable(skill({ changed: true, level: 'user' })), true);
  assert.equal(skillMovable(skill({ tracked: false })), false);
  assert.equal(skillMovable(skill({ source: 'workspace', level: 'agent', tracked: true })), false);
  assert.equal(skillDeletable(skill()), true);
  assert.equal(skillDeletable(skill({ tracked: false })), true);
  assert.equal(skillDeletable(skill({ source: 'builtin' })), false);
  assert.equal(skillDeletable(skill({ source: 'global' })), false);
  assert.equal(skillDeletable(skill({ source: 'workspace' })), false);
  assert.equal(modeSentence('off'), MODE_SENTENCE.off);
  assert.equal(modeSentence('observe'), MODE_SENTENCE.observe);
  assert.equal(modeSentence('suggest'), MODE_SENTENCE.suggest);
  assert.equal(savedImprovement({ skills: { improvement: 'suggest' } }), 'suggest');
  assert.equal(savedImprovement({}), '');
  assert.equal(utilityAssigned({ models: { utility: { model: 'm' } } }), true);
  assert.equal(utilityAssigned({ models: { utility: { model: '' } } }), false);
  assert.equal(changeTitle({ op: 'create', skill: 'a' }), 'Learned a');
  assert.equal(changeTitle({ op: 'patch', skill: 'b' }), 'Updated b');
  assert.equal(revertTitle({ op: 'patch', skill: 'b' }), 'Revert updated b?');
  assert.match(revertBody({ op: 'patch', skill: 'b' }), /back to the version from before this change/);
  assert.match(revertBody({ op: 'create', skill: 'a' }), /leaves the library/);
  assert.equal(revertedNotice({ op: 'patch', skill: 'b' }), 'b is back to its earlier version.');
  assert.equal(revertFailure(new ApiError(0, 'network', 'down')), REVERT_UNKNOWN);
  assert.equal(revertFailure(new ApiError(409, 'conflict', 'the skill changed since this change was applied')), 'the skill changed since this change was applied');
  assert.equal(deleteConfirmTitle('x'), 'Delete x?');
  assert.match(deleteConfirmBody('x'), /file and the record of who may change it/);
  assert.equal(deletedNotice('x'), 'Deleted x.');
  const gone = deleteFailure(new ApiError(404, 'not_found', 'gone'));
  assert.equal(gone.kind, 'gone');
  assert.equal(gone.message, DELETE_GONE);
  const unknown = deleteFailure(new ApiError(0, 'network', 'down'));
  assert.equal(unknown.kind, 'unknown');
  assert.equal(unknown.message, DELETE_UNKNOWN);
  const refused = deleteFailure(new ApiError(400, 'invalid_argument', 'a builtin skill cannot be deleted'));
  assert.equal(refused.kind, 'refused');
  assert.equal(refused.message, 'a builtin skill cannot be deleted');
});

test('both move 404s are one sentence, and a 409 keeps the server\'s words', () => {
  const gone = new ApiError(404, 'not_found', 'the skill release-notes is no longer live — reload the page');
  const untracked = new ApiError(404, 'not_found', 'the skill release-notes has no ownership row — it is already the owner\'s');
  const stale = new ApiError(409, 'conflict', 'the skill\'s file changed since this page was opened — reload the page and try again');
  assert.equal(skillMoveFailure(gone), SKILL_GONE);
  assert.equal(skillMoveFailure(untracked), SKILL_GONE);
  assert.equal(skillMoveFailure(stale), stale.message);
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

test('a changed row shows changedCause, and an empty cause adds no label', async () => {
  const wrote = "the loop wrote this skill's file, but the change was not recorded";
  const drifted = "the skill's file changed since its row was written";
  skillsApi({
    'GET /api/skills': page([
      skill({ name: 'quiet', level: 'user', changed: false, changedCause: '' }),
      skill({ name: 'blank', level: 'agent', changed: true, changedCause: '   ' }),
      skill({ name: 'noted', level: 'user', changed: true, changedCause: wrote }),
      skill({ name: 'drifted', level: 'agent', changed: true, changedCause: drifted }),
    ]),
  });
  mount();
  await until(() => doc.body.textContent.includes('drifted'), 'the list did not render');

  const badges = (name) => [...rowOf(name).querySelectorAll('span.rounded-md')].map((el) => el.textContent);
  assert.deepEqual(badges('quiet'), ['Only you']);
  assert.deepEqual(badges('blank'), ['Loop may change']);
  assert.deepEqual(badges('noted'), [wrote]);
  assert.deepEqual(badges('drifted'), [drifted]);
  const body = doc.body.textContent;
  assert.equal(body.includes('Edited by hand'), false);
  assert.equal(body.includes('edited outside the loop'), false);

  button(rowOf('noted'), 'Change').click();
  await until(() => doc.querySelector('[id="skill-hand-back"]'), 'the cause did not open with the dialog');
  assert.equal(doc.querySelector('[id="skill-hand-back"]').textContent, wrote);
  assert.equal(doc.body.textContent.includes('Edited by hand'), false);
});

test('a level move sends the digest the page showed', async () => {
  let level = 'agent';
  skillsApi({
    'GET /api/skills': () => page([skill({ level })]),
    'POST /api/skills/': (call) => { level = call.body.level; return [204, null]; },
  });
  mount();
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => button(doc.body, 'Save changes'), 'the dialog did not open');
  doc.querySelector('input[value="user"]').dispatchEvent(new Ev('change', { bubbles: true }));
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  assert.equal(button(doc.body, 'Save changes').getAttribute('type'), 'submit');
  assert.equal(button(doc.body, 'Save changes').getAttribute('form'), 'skill-move');
  submitMove();
  await until(() => calls.some((call) => call.method === 'POST'), 'no move was sent');

  const post = calls.find((call) => call.method === 'POST');
  assert.equal(post.url, '/api/skills/release-notes/level');
  assert.deepEqual(post.body, { level: 'user', digest: 'd1' });
  await until(() => state.toasts[0]?.message === 'Only you can change release-notes.', 'the move was not confirmed');
  await until(() => !button(doc.body, 'Save changes') && rowOf('release-notes').textContent.includes('Only you'), 'the list did not show the new level');
  assert.equal(rowOf('release-notes').textContent.includes('Loop may change'), false);
});

test('a move uses the workspace the list was read with', async () => {
  skillsApi({
    'GET /api/skills': page([skill()]),
    'POST /api/skills/': [204, null],
  });
  mount();
  await until(() => doc.querySelector('select[aria-label="Workspace"]')?._slim, 'no workspace choice');
  await until(() => doc.querySelector('select[aria-label="Workspace"]')?._slim, 'no workspace choice');
  const select = doc.querySelector('select[aria-label="Workspace"]');
  select._slim.events.afterChange([{ value: '/w/proj' }]);
  await until(() => calls.some((call) => call.url.includes('workspace=%2Fw%2Fproj')), 'the list was not read for the project');
  await until(() => button(doc.body, 'Change'), 'the project list did not render');
  button(doc.body, 'Change').click();
  await until(() => doc.querySelector('input[value="user"]'), 'the dialog did not open');
  doc.querySelector('input[value="user"]').dispatchEvent(new Ev('change', { bubbles: true }));
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  submitMove();
  await until(() => calls.some((call) => call.method === 'POST'), 'no move was sent');
  const post = calls.find((call) => call.method === 'POST');
  assert.equal(post.url, '/api/skills/release-notes/level?workspace=%2Fw%2Fproj');
  assert.deepEqual(post.body, { level: 'user', digest: 'd1' });
});

test('a 409 is the server\'s sentence, and the next decision sees the new digest', async () => {
  let digest = 'd1';
  skillsApi({
    'GET /api/skills': () => page([skill({ digest })]),
    'POST /api/skills/': () => {
      digest = 'd2';
      return [409, { code: 'conflict', detail: 'the skill\'s file changed since this page was opened — reload the page and try again' }];
    },
  });
  mount();
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => doc.querySelector('input[value="user"]'), 'the dialog did not open');
  doc.querySelector('input[value="user"]').dispatchEvent(new Ev('change', { bubbles: true }));
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  submitMove();
  const detail = 'the skill\'s file changed since this page was opened — reload the page and try again';
  await until(() => doc.body.textContent.includes(detail), 'the 409 was not shown');
  await until(() => doc.querySelector('input[value="user"]').hasAttribute('disabled'), 'the radios stayed usable on the old digest');
  assert.equal(state.toasts[0]?.message, detail);
  assert.equal(calls.filter((call) => call.method === 'GET').length >= 2, true);
  assert.equal(doc.body.textContent.includes(SKILL_GONE), false);
});

test('a 404 from either cause is the one sentence, not the server\'s two', async () => {
  const details = [
    'the skill release-notes is no longer live — reload the page',
    'the skill release-notes has no ownership row — it is already the owner\'s',
  ];
  for (const detail of details) {
    if (host) render(null, host);
    skillsApi({
      'GET /api/skills': page([skill()]),
      'POST /api/skills/': [404, { code: 'not_found', detail }],
    });
    mount();
    await until(() => button(doc.body, 'Change'), 'no change control');
    button(doc.body, 'Change').click();
    await until(() => doc.querySelector('input[value="user"]'), 'the dialog did not open');
    doc.querySelector('input[value="user"]').dispatchEvent(new Ev('change', { bubbles: true }));
    await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
    submitMove();
    await until(() => doc.body.textContent.includes(SKILL_GONE), `the 404 did not become the one sentence (${detail})`);
    assert.equal(doc.body.textContent.includes(detail), false, detail);
    assert.equal(state.toasts[0]?.message, SKILL_GONE);
  }
});

test('a slow list must not replace the workspace the owner picked', async () => {
  let release;
  skillsApi({
    'GET /api/skills': (call) => {
      if (call.url.includes('workspace=')) return page([skill({ name: 'ws-skill', source: 'workspace', level: 'user', tracked: false })]);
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

test('the catalog budget line is the server\'s numbers, and absent without a budget', async () => {
  assert.equal(catalogBudgetLine(null), '');
  assert.equal(catalogBudgetLine({ limit: 'x', used: 1, remaining: 1 }), '');
  assert.equal(catalogBudgetLine({ limit: 0, used: 0, remaining: 0 }), CATALOG_NO_BUDGET);
  assert.equal(catalogBudgetLine({ limit: 10, used: 10, remaining: 0 }), CATALOG_FULL);
  assert.equal(catalogBudgetLine({ limit: 10, used: 4, remaining: 6 }), 'Catalog: 4 of 10 bytes used, 6 left for the loop to learn with.');

  const show = async (extra, want) => {
    if (host) render(null, host);
    skillsApi({ 'GET /api/skills': page([skill()], extra) });
    mount();
    await until(() => doc.body.textContent.includes('release-notes'), 'the list did not render');
    if (want) {
      await until(() => [...doc.querySelectorAll('p')].some((p) => p.textContent === want), `the budget line did not render: ${want}`);
    } else {
      await sleep(30);
      assert.equal(doc.body.textContent.includes('Catalog:'), false);
      assert.equal(doc.body.textContent.includes(CATALOG_NO_BUDGET), false);
      assert.equal(doc.body.textContent.includes(CATALOG_FULL), false);
    }
  };
  await show({ budget: { limit: 4096, used: 120, remaining: 3976 } }, 'Catalog: 120 of 4096 bytes used, 3976 left for the loop to learn with.');
  await show({ budget: { limit: 4096, used: 4096, remaining: 0 } }, CATALOG_FULL);
  await show({ budget: { limit: 0, used: 0, remaining: 0 } }, CATALOG_NO_BUDGET);
  await show({}, null);
});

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
  assert.equal(doc.body.textContent.includes('Who may change each skill'), false);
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
  assert.equal(doc.body.textContent.includes('Who may change each skill'), false);
});

test('a skills read that fails for another reason stays an error with Retry', async () => {
  skillsApi({ 'GET /api/skills': [500, { code: 'internal', detail: 'the catalog could not be read' }] });
  mountSettings();
  await until(() => doc.body.textContent.includes('Could not load skills') && button(doc.body, 'Retry'), 'the failed read did not stay on the page');
  await until(() => skillsNavLink(), 'the nav did not offer Skills for a route that answered');
  assert.equal(doc.body.textContent.includes('the catalog could not be read'), true);
  assert.equal(doc.body.textContent.includes('Who may change each skill'), true);
});

test('a move with no answer is the unknown outcome, not a failure', () => {
  assert.equal(skillMoveFailure(new ApiError(0, 'network', 'Cannot reach the NusaShell server. Check the connection.')), MOVE_UNKNOWN);
  assert.equal(skillMoveFailure(new ApiError(0, 'timeout', 'The server took too long to answer.')), MOVE_UNKNOWN);
  assert.equal(skillMoveFailure(new ApiError(500, 'internal', 'the write failed')), 'the write failed');
  assert.equal(MOVE_UNKNOWN.includes('failed'), false);
  assert.equal(MOVE_UNKNOWN.includes('Cannot reach'), false);
});

test('a level move that gets no answer says the result is not known, and a reload shows the server\'s level', async () => {
  let level = 'agent';
  skillsApi({
    'GET /api/skills': () => page([skill({ level })]),
    'POST /api/skills/': () => { throw new TypeError('Failed to fetch'); },
  });
  mount();
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => button(doc.body, 'Save changes'), 'the dialog did not open');
  doc.querySelector('input[value="user"]').dispatchEvent(new Ev('change', { bubbles: true }));
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  submitMove();
  const unknown = () => [...doc.querySelectorAll('p')].some((p) => p.textContent === MOVE_UNKNOWN);
  await until(unknown, 'the unknown outcome was not stated');
  assert.equal(doc.body.textContent.includes('Cannot reach'), false, 'the network sentence stayed');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false, 'an unknown outcome was shown as an error toast');
  assert.ok(button(doc.body, 'Reload list'), 'the reload is not offered beside the unknown outcome');

  // The server did write the change before the connection dropped. The
  // reload is how the owner sees that, not a second try at the move.
  level = 'user';
  const before = calls.filter((call) => call.method === 'GET').length;
  button(doc.body, 'Reload list').click();
  await until(() => !unknown(), 'the reload did not clear the unknown outcome');
  assert.ok(calls.filter((call) => call.method === 'GET').length > before, 'the reload did not read the list');
  assert.equal(button(doc.body, 'Reload list'), undefined);
  assert.match(rowOf('release-notes').textContent, /Only you/);
  assert.equal(button(doc.body, 'Save changes').hasAttribute('disabled'), true, 'the server already holds the level the owner chose');
});

test('a reload that gets no answer keeps the unknown outcome on the page', async () => {
  let reading = false;
  skillsApi({
    'GET /api/skills': () => { if (reading) throw new TypeError('Failed to fetch'); return page([skill()]); },
    'POST /api/skills/': () => { throw new TypeError('Failed to fetch'); },
  });
  mount();
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => button(doc.body, 'Save changes'), 'the dialog did not open');
  doc.querySelector('input[value="user"]').dispatchEvent(new Ev('change', { bubbles: true }));
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  submitMove();
  const unknown = () => [...doc.querySelectorAll('p')].some((p) => p.textContent === MOVE_UNKNOWN);
  await until(unknown, 'the unknown outcome was not stated');

  reading = true;
  button(doc.body, 'Reload list').click();
  await until(() => doc.body.textContent.includes('Could not load skills'), 'the failed reload was not shown');
  assert.equal(unknown(), true, 'a reload that never answered settled the outcome');
  assert.ok(button(doc.body, 'Reload list'), 'the reload is gone after a reload that never answered');
});

test('a gateway 502 or 504 on a move is the unknown outcome too, unless our own problem document answers', () => {
  // The proxy may have passed the move on before it failed, so the server may have written.
  assert.equal(skillMoveFailure(new ApiError(502, 'http_502', 'Request failed (HTTP 502)')), MOVE_UNKNOWN);
  assert.equal(skillMoveFailure(new ApiError(504, 'http_504', 'Request failed (HTTP 504)')), MOVE_UNKNOWN);
  // A problem document carries its code: the server answered, and the move did not happen.
  assert.equal(skillMoveFailure(new ApiError(502, 'write_failed', 'the change was not saved', true)), 'the change was not saved');
  assert.equal(skillMoveFailure(new ApiError(504, 'write_timeout', 'the write did not finish', true)), 'the write did not finish');
});

test('a level move that a gateway answers with 504 says the result is not known, with the reload offered', async () => {
  skillsApi({
    'GET /api/skills': () => page([skill()]),
    'POST /api/skills/': [504, null],
  });
  mount();
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => button(doc.body, 'Save changes'), 'the dialog did not open');
  doc.querySelector('input[value="user"]').dispatchEvent(new Ev('change', { bubbles: true }));
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  submitMove();
  const unknown = () => [...doc.querySelectorAll('p')].some((p) => p.textContent === MOVE_UNKNOWN);
  await until(unknown, 'the unknown outcome was not stated for a 504');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false, 'an unknown outcome was shown as an error toast');
  assert.ok(button(doc.body, 'Reload list'), 'the reload is not offered beside the unknown outcome');
});

test('a level move that our own problem document answers with 502 is a plain failure, and the list is read again', async () => {
  skillsApi({
    'GET /api/skills': () => page([skill()]),
    'POST /api/skills/': [502, { code: 'write_failed', detail: 'the change was not saved' }],
  });
  mount();
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => button(doc.body, 'Save changes'), 'the dialog did not open');
  doc.querySelector('input[value="user"]').dispatchEvent(new Ev('change', { bubbles: true }));
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  const before = calls.filter((call) => call.method === 'GET').length;
  submitMove();
  await until(() => state.toasts.some((t) => t.kind === 'error' && t.message === 'the change was not saved'), 'the server\'s definite answer was not shown as a failure');
  await until(() => calls.filter((call) => call.method === 'GET').length > before, 'the list was not read again after a refused move');
  assert.equal([...doc.querySelectorAll('p')].some((p) => p.textContent === MOVE_UNKNOWN), false, 'a definite answer was reported as unknown');
  assert.equal(button(doc.body, 'Reload list'), undefined, 'a reload was offered for a move the server refused');
});

test('the mode strip shows the saved value and sentence without restart copy', async () => {
  skillsApi({
    'GET /api/settings': { skills: { improvement: 'suggest' }, models: { utility: { model: 'm' } } },
    'GET /api/skills': page([skill()]),
  });
  mount();

  await until(() => doc.body.textContent.includes(MODE_SENTENCE.suggest), 'the mode sentence was missing');
  assert.equal(doc.body.textContent.includes(MODE_UPDATED), false);
  assert.equal(doc.body.textContent.toLowerCase().includes('restart'), false);
  assert.equal(doc.body.textContent.includes(MODE_NO_MODEL), false);
  const selected = [...doc.querySelectorAll('[role="radio"]')].find((el) => el.getAttribute('aria-checked') === 'true');
  assert.equal(selected?.textContent, 'Learn');
});

test('off and observe do not blame a missing utility model', async () => {
  skillsApi({
    'GET /api/settings': { skills: { improvement: 'off' }, models: { utility: { model: '' } } },
    'GET /api/skills': page([]),
  });
  mount();
  await until(() => doc.body.textContent.includes(MODE_SENTENCE.off), 'off sentence missing');
  assert.equal(doc.body.textContent.includes(MODE_NO_MODEL), false);
});

test('an absent skills.improvement leaf hides the mode strip', async () => {
  skillsApi({
    'GET /api/settings': { models: { utility: { model: 'm' } } },
    'GET /api/skills': page([skill()]),
  });
  mount();
  await until(() => rowOf('release-notes'), 'list missing');
  assert.equal(doc.body.textContent.includes('Skill improvement'), false);
  assert.equal(doc.body.textContent.includes(MODE_UPDATED), false);
});

test('a failed settings read shows Retry and keeps the control away', async () => {
  skillsApi({
    'GET /api/settings': [500, { code: 'internal', detail: 'settings down' }],
    'GET /api/skills': page([]),
  });
  mount();
  await until(() => doc.body.textContent.includes(MODE_READ_FAILED), 'read failure missing');
  assert.equal(doc.querySelector('[role="radiogroup"][aria-label="Skill improvement mode"]'), null);
  assert.ok(button(doc.body, 'Retry'));
});

test('choosing a mode writes skills.improvement and reports the live update', async () => {
  let saved = 'observe';
  skillsApi({
    'GET /api/settings': () => ({ skills: { improvement: saved }, models: { utility: { model: 'm' } } }),
    'PATCH /api/settings': (call) => {
      saved = call.body.values['skills.improvement'];
      return { skills: { improvement: saved }, models: { utility: { model: 'm' } } };
    },
    'GET /api/skills': page([]),
  });
  mount();
  await until(() => button(doc.body, 'Learn'), 'mode control missing');
  button(doc.body, 'Learn').click();
  await until(() => calls.some((c) => c.method === 'PATCH'), 'no settings write');
  const patch = calls.find((c) => c.method === 'PATCH');
  assert.deepEqual(patch.body, { values: { 'skills.improvement': 'suggest' } });
  await until(() => state.toasts[0]?.message === MODE_UPDATED, 'mode update toast missing');
  assert.equal(doc.querySelector('[role="radiogroup"] [aria-checked="true"]')?.textContent, 'Learn');
});

test('a refused mode write keeps the previous value and the server sentence', async () => {
  skillsApi({
    'GET /api/settings': { skills: { improvement: 'observe' }, models: { utility: { model: 'm' } } },
    'PATCH /api/settings': [400, { code: 'invalid_argument', detail: 'skills.improvement' }],
    'GET /api/skills': page([]),
  });
  mount();
  await until(() => button(doc.body, 'Off'), 'mode control missing');
  button(doc.body, 'Off').click();
  await until(() => doc.body.textContent.includes('skills.improvement'), 'refusal sentence missing');
  assert.equal(doc.querySelector('[role="radiogroup"] [aria-checked="true"]')?.textContent, 'Observe');
});

test('Delete asks once, names both losses, and removes the row on 204', async () => {
  let items = [
    skill(),
    skill({ name: 'other', digest: 'd2', path: '/data/skills/other/SKILL.md', description: 'Another learned skill' }),
  ];
  skillsApi({
    'GET /api/skills': () => page(items),
    'DELETE /api/skills/': () => { items = items.filter((r) => r.name !== 'release-notes'); return [204, null]; },
  });
  mount();
  await until(() => rowOf('release-notes') && button(rowOf('release-notes'), 'Delete'), 'Delete missing');
  button(rowOf('release-notes'), 'Delete').click();
  await until(() => doc.body.textContent.includes(deleteConfirmTitle('release-notes')), 'confirm missing');
  assert.match(doc.body.textContent, /file and the record of who may change it/);
  assert.match(doc.body.textContent, /Other skills are untouched/);
  assert.ok(dialogButton('Keep'));
  dialogButton('Delete').click();
  await until(() => calls.some((c) => c.method === 'DELETE'), 'delete not sent');
  const del = calls.find((c) => c.method === 'DELETE');
  assert.equal(del.url, '/api/skills/release-notes');
  assert.deepEqual(del.body, { digest: 'd1' });
  await until(() => state.toasts.some((t) => t.message === 'Deleted release-notes.') && rowOf('other') && !rowOf('release-notes'), 'row did not leave without reload');
});

test('a 404 delete treats the skill as already gone', async () => {
  let gone = false;
  skillsApi({
    'GET /api/skills': () => page(gone ? [] : [skill()]),
    'DELETE /api/skills/': () => { gone = true; return [404, { code: 'not_found', detail: 'unknown' }]; },
  });
  mount();
  await until(() => rowOf('release-notes') && button(rowOf('release-notes'), 'Delete'), 'Delete missing');
  button(rowOf('release-notes'), 'Delete').click();
  await until(() => dialogButton('Keep'), 'confirm missing');
  dialogButton('Delete').click();
  await until(() => !rowOf('release-notes'), '404 did not remove the row');
  assert.equal(state.toasts[0]?.message, DELETE_GONE);
});

test('a refused delete keeps the row and the server sentence', async () => {
  skillsApi({
    'GET /api/skills': page([skill()]),
    'DELETE /api/skills/': [400, { code: 'invalid_argument', detail: 'a builtin skill cannot be deleted' }],
  });
  mount();
  await until(() => rowOf('release-notes') && button(rowOf('release-notes'), 'Delete'), 'Delete missing');
  button(rowOf('release-notes'), 'Delete').click();
  await until(() => dialogButton('Keep'), 'confirm missing');
  dialogButton('Delete').click();
  await until(() => doc.body.textContent.includes('a builtin skill cannot be deleted'), 'refusal missing');
  assert.ok(rowOf('release-notes'), 'row left after a refusal');
});

test('a delete with no answer keeps the row and says the result is unknown', async () => {
  skillsApi({
    'GET /api/skills': page([skill()]),
    'DELETE /api/skills/': () => { throw new TypeError('Failed to fetch'); },
  });
  mount();
  await until(() => rowOf('release-notes') && button(rowOf('release-notes'), 'Delete'), 'Delete missing');
  button(rowOf('release-notes'), 'Delete').click();
  await until(() => dialogButton('Keep'), 'confirm missing');
  dialogButton('Delete').click();
  await until(() => doc.body.textContent.includes(DELETE_UNKNOWN), 'unknown outcome missing');
  assert.ok(rowOf('release-notes'));
  assert.ok(button(doc.body, 'Reload list'));
});

test('Keep closes the confirm without sending a delete', async () => {
  skillsApi({
    'GET /api/skills': page([skill()]),
    'DELETE /api/skills/': [204, null],
  });
  mount();
  await until(() => rowOf('release-notes') && button(rowOf('release-notes'), 'Delete'), 'Delete missing');
  button(rowOf('release-notes'), 'Delete').click();
  await until(() => dialogButton('Keep'), 'confirm missing');
  dialogButton('Keep').click();
  await until(() => !doc.body.textContent.includes(deleteConfirmTitle('release-notes')), 'confirm stayed');
  assert.equal(calls.some((c) => c.method === 'DELETE'), false);
  assert.ok(rowOf('release-notes'));
});


test('the list shows each state, the path, and no queue action', async () => {
  skillsApi({
    'GET /api/skills': page([
      skill(),
      skill({ name: 'hand-edit', description: 'Edited locally', path: '/data/skills/hand-edit/SKILL.md', level: 'user', changed: true, changedCause: "the loop wrote this skill's file, but the change was not recorded" }),
      skill({ name: 'coding-workflow', description: 'Shipped with the app', source: 'builtin', path: '/data/builtin-skills/coding-workflow/SKILL.md', level: 'user', tracked: false }),
      skill({ name: 'ws-skill', description: 'For this project', source: 'workspace', path: '/w/proj/.agents/skills/ws-skill/SKILL.md', level: 'agent', tracked: true }),
      skill({ name: 'loose-note', description: 'Written by hand', source: 'nusashell', path: '/data/skills/loose-note/SKILL.md', level: 'user', tracked: false }),
    ], { diagnostics: ['the name "gone" is still owned by the loop, but its file is gone'] }),
  });
  mount();
  await until(() => doc.body.textContent.includes('hand-edit'), 'the list did not render');
  const body = doc.body.textContent;
  assert.match(body, /Loop may change/);
  assert.match(body, /the loop wrote this skill's file, but the change was not recorded/);
  assert.match(body, /Locked/);
  assert.equal(rowOf('loose-note').textContent.includes(UNTRACKED_REASON), true);
  assert.equal(button(rowOf('coding-workflow'), 'Delete'), undefined);
  assert.ok(button(rowOf('hand-edit'), 'Change'));
  assert.match(body, /the name "gone" is still owned by the loop/);
  assert.match(body, new RegExp(CHANGES_EMPTY.slice(0, 30)));
  const controls = [...doc.querySelectorAll('button, a')].map((el) => (el.textContent || '') + (el.getAttribute('href') || ''));
  assert.equal(controls.some((text) => /accept|dismiss|proposal/i.test(text)), false);
});

test('learning without a utility model says the loop learns nothing', async () => {
  skillsApi({
    'GET /api/settings': { skills: { improvement: 'suggest' }, models: { utility: { model: '' } } },
    'GET /api/skills': page([skill()]),
  });
  mount();
  await until(() => doc.body.textContent.includes(MODE_NO_MODEL), 'the missing model was not named');
  assert.match(doc.body.textContent, /Learn/);
});

const change = (over = {}) => ({
  id: 'sprop_patch',
  op: 'patch',
  kind: 'method',
  skill: 'release-notes',
  description: 'Use when writing release notes',
  tool: '',
  reason: 'the owner corrected the order',
  evidence: { kind: 'quote', quote: 'group them by area', date: null },
  status: 'applied',
  appliedAt: '2026-12-09T10:00:00Z',
  revertedAt: null,
  revertReason: '',
  revertable: true,
  revertBlock: '',
  ...over,
});
const changesOf = () => [...doc.querySelectorAll('section')].find((el) => el.getAttribute('aria-label') === CHANGES_HEADING);
const changeRow = (title) => [...(changesOf()?.querySelectorAll('li') || [])].find((el) => el.textContent.includes(title));

test('the changes list says what each change did, why, and whether it can be reverted', async () => {
  skillsApi({
    'GET /api/skills': page([skill()]),
    'GET /api/skill-changes': { data: [
      change(),
      change({ id: 'sprop_create', op: 'create', skill: 'deploy-day', revertable: false, revertBlock: 'the skill changed since this change was applied' }),
      change({ id: 'sprop_old', op: 'create', skill: 'old-skill', status: 'reverted', revertedAt: '2026-12-09T11:00:00Z', revertReason: 'too narrow', revertable: false, revertBlock: 'this change was already reverted' }),
    ] },
  });
  mount();
  await until(() => changeRow('Updated release-notes'), 'the applied patch did not render');
  const patch = changeRow('Updated release-notes');
  assert.match(patch.textContent, /the owner corrected the order/);
  assert.match(patch.textContent, /group them by area/);
  assert.ok(button(patch, 'Revert'), 'a revertable change offers Revert');
  const blocked = changeRow('Learned deploy-day');
  assert.equal(button(blocked, 'Revert'), undefined);
  assert.match(blocked.textContent, /the skill changed since this change was applied/);
  const old = changeRow('Learned old-skill');
  assert.match(old.textContent, new RegExp(CHANGE_REVERTED));
  assert.match(old.textContent, /too narrow/);
  assert.equal(button(old, 'Revert'), undefined);
  assert.equal(old.textContent.includes('this change was already reverted'), false, 'a reverted row repeats its block');
});

test('View shows the file a patch replaced beside the file it wrote', async () => {
  // The routes match by prefix in order, so the one change comes before the list.
  mockApi({
    'GET /api/settings': {},
    'GET /api/skills': page([skill()]),
    'GET /api/skill-changes/sprop_patch': { ...change(), file: 'the new steps', previousFile: 'the old steps', unreadable: false },
    'GET /api/skill-changes': { data: [change()] },
  });
  mount();
  await until(() => changeRow('Updated release-notes'), 'the change did not render');
  button(changeRow('Updated release-notes'), 'View').click();
  await until(() => changesOf().textContent.includes('the new steps'), 'the written file did not show');
  const text = changesOf().textContent;
  assert.match(text, new RegExp(CHANGE_BEFORE));
  assert.match(text, /the old steps/);
  assert.match(text, new RegExp(CHANGE_AFTER));
  assert.equal(calls.some((c) => c.url === '/api/skill-changes/sprop_patch'), true);
});

test('Revert sends the owner\'s reason, then reads the changes and the list again', async () => {
  let reverted = false;
  skillsApi({
    'GET /api/skills': page([skill()]),
    'POST /api/skill-changes/sprop_patch/revert': () => { reverted = true; return [204, null]; },
    'GET /api/skill-changes': () => ({ data: [reverted ? change({ status: 'reverted', revertable: false, revertedAt: '2026-12-09T12:00:00Z', revertReason: 'wrong order' }) : change()] }),
  });
  mount();
  await until(() => changeRow('Updated release-notes') && button(changeRow('Updated release-notes'), 'Revert'), 'Revert missing');
  button(changeRow('Updated release-notes'), 'Revert').click();
  await until(() => doc.body.textContent.includes(revertTitle(change())), 'the revert sheet did not open');
  assert.match(doc.body.textContent, /back to the version from before this change/);
  const field = doc.querySelector('textarea[id="revert-reason"]');
  field.value = '  wrong order  ';
  field.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(20); // the sheet re-renders with the typed reason before the owner submits
  const skillsReads = calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/skills')).length;
  doc.querySelector('[id="skill-revert"]').dispatchEvent(new Ev('submit', { bubbles: true }));
  await until(() => calls.some((c) => c.method === 'POST' && c.url.endsWith('/revert')), 'the revert was not sent');
  const post = calls.find((c) => c.method === 'POST' && c.url.endsWith('/revert'));
  assert.deepEqual(post.body, { reason: 'wrong order' });
  await until(() => state.toasts.some((t) => t.message === revertedNotice(change())), 'no notice after the revert');
  await until(() => changeRow('Updated release-notes')?.textContent.includes(CHANGE_REVERTED), 'the changes were not read again');
  await until(() => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/skills')).length > skillsReads, 'the list was not read again');
  assert.equal([...doc.querySelectorAll('dialog')].some((d) => d.open), false, 'the sheet stayed open');
});

test('a refused revert keeps the sheet with the server\'s reason', async () => {
  skillsApi({
    'GET /api/skills': page([skill()]),
    'POST /api/skill-changes/sprop_patch/revert': [409, { code: 'conflict', detail: 'the skill changed since this change was applied' }],
    'GET /api/skill-changes': { data: [change()] },
  });
  mount();
  await until(() => changeRow('Updated release-notes') && button(changeRow('Updated release-notes'), 'Revert'), 'Revert missing');
  button(changeRow('Updated release-notes'), 'Revert').click();
  await until(() => doc.querySelector('[id="skill-revert"]'), 'the sheet did not open');
  doc.querySelector('[id="skill-revert"]').dispatchEvent(new Ev('submit', { bubbles: true }));
  await until(() => [...doc.querySelectorAll('[role="alert"]')].some((el) => el.textContent === 'the skill changed since this change was applied'), 'the server reason did not show');
  assert.equal([...doc.querySelectorAll('dialog')].some((d) => d.open), true, 'a refused revert closed the sheet');
});

// The review pass's last outcome, one row per scope, straight from the
// contract's review array.
const reviewPass = (over = {}) => ({
  scope: 'conv:c_src1',
  label: 'release work',
  roomId: 'c_review1',
  lastPassAt: '2026-12-10T10:00:00Z',
  lastResult: 'none',
  lastReason: '',
  lastChangeId: '',
  progress: [],
  inFlight: false,
  ...over,
});
const reviewOf = () => [...doc.querySelectorAll('section')].find((el) => el.getAttribute('aria-label') === REVIEW_HEADING);
const reviewRowEl = (label) => [...(reviewOf()?.querySelectorAll('li') || [])].find((el) => el.textContent.includes(label));

test('the review result words render as the page\'s sentences', () => {
  assert.equal(reviewResultText('applied'), 'Applied a skill change');
  assert.equal(reviewResultText('none'), 'No change — the work did not teach a skill');
  assert.equal(reviewResultText('rejected'), 'Refused a change');
  assert.equal(reviewResultText('unavailable'), 'The pass could not run');
  // A state a newer server added renders as sent, not dropped.
  assert.equal(reviewResultText('deferred'), 'deferred');
  assert.equal(reviewResultText(''), '');
  assert.equal(reviewLine({ lastResult: '' }), REVIEW_NEVER);
  assert.equal(reviewLine({ lastResult: 'rejected', lastReason: 'evidence-cited: nothing cited' }), 'Refused a change — evidence-cited: nothing cited');
  assert.equal(reviewLine({ lastResult: 'none', inFlight: true }), 'No change — the work did not teach a skill — A review pass is running now.');
  assert.equal(reviewLine({}), REVIEW_NEVER);
});

test('the review section renders every pass state from the contract, with the budget line', async () => {
  skillsApi({
    'GET /api/skills': page([skill()], {
      budget: { limit: 0, used: 0, remaining: 0 },
      review: [
        reviewPass({
          scope: 'p1', label: 'NusaShell', lastResult: 'applied', lastChangeId: 'sprop_patch',
          // The cadence is per source room: each count names its room, and
          // a room at zero says nothing.
          progress: [
            { roomId: 'c_main', name: '@main', iterations: 3 },
            { roomId: 'c_side', name: 'side room', iterations: 5 },
            { roomId: 'c_quiet', name: '@quiet', iterations: 0 },
          ],
        }),
        reviewPass({ scope: 'conv:c_b', label: 'deploy room', lastResult: 'none' }),
        reviewPass({ scope: 'conv:c_c', label: 'docs room', lastResult: 'rejected', lastReason: 'evidence-cited: the call cites nothing the pass ran' }),
        reviewPass({ scope: 'conv:c_d', label: 'broken room', lastResult: 'unavailable', lastReason: 'no provider bound', roomId: '' }),
        reviewPass({ scope: 'conv:c_e', label: 'fresh room', lastResult: '', lastPassAt: null, roomId: '', inFlight: true }),
      ],
    }),
    'GET /api/skill-changes': { data: [change()] },
  });
  mount();
  await until(() => reviewOf(), 'the review section did not render');

  const applied = reviewRowEl('NusaShell');
  assert.match(applied.textContent, /Applied a skill change/);
  assert.match(applied.textContent, new RegExp('@main — 3\\s+' + REVIEW_SINCE.replace(' ', '\\s')));
  assert.match(applied.textContent, new RegExp('side room — 5\\s+' + REVIEW_SINCE.replace(' ', '\\s')));
  assert.doesNotMatch(applied.textContent, /@quiet/, 'a room at zero shows no count');
  assert.ok(button(applied, REVIEW_VIEW_CHANGE), 'an applied pass offers the change');
  const link = [...applied.querySelectorAll('a')].find((a) => a.textContent === REVIEW_OPEN_THREAD);
  assert.equal(link?.getAttribute('href'), '#/c/' + encodeURIComponent('c_review1'));

  assert.match(reviewRowEl('deploy room').textContent, /No change — the work did not teach a skill/);
  const rejected = reviewRowEl('docs room');
  assert.match(rejected.textContent, /Refused a change/);
  assert.match(rejected.textContent, /evidence-cited: the call cites nothing the pass ran/);
  const unavailable = reviewRowEl('broken room');
  assert.match(unavailable.textContent, /The pass could not run/);
  assert.match(unavailable.textContent, /no provider bound/);
  assert.equal([...unavailable.querySelectorAll('a')].length, 0, 'no room link without a roomId');

  const fresh = reviewRowEl('fresh room');
  assert.match(fresh.textContent, new RegExp(REVIEW_NEVER));
  assert.match(fresh.textContent, new RegExp(REVIEW_RUNNING));

  // Budget 0 rides the same contract answer — the catalog line still renders.
  await until(() => [...doc.querySelectorAll('p')].some((p) => p.textContent === CATALOG_NO_BUDGET), 'the zero budget line did not render');
});

test('an empty review list renders no section', async () => {
  skillsApi({ 'GET /api/skills': page([skill()], { review: [] }) });
  mount();
  await until(() => doc.body.textContent.includes('release-notes'), 'the list did not render');
  await sleep(30);
  assert.equal(reviewOf(), undefined);
});

test('View change on a review row opens that change in the changes list', async () => {
  mockApi({
    'GET /api/settings': {},
    'GET /api/skills': page([skill()], { review: [reviewPass({ lastResult: 'applied', lastChangeId: 'sprop_patch' })] }),
    'GET /api/skill-changes/sprop_patch': { ...change(), file: 'the reviewed steps', unreadable: false },
    'GET /api/skill-changes': { data: [change()] },
  });
  mount();
  await until(() => reviewRowEl('release work') && changeRow('Updated release-notes'), 'the page did not finish loading');
  button(reviewRowEl('release work'), REVIEW_VIEW_CHANGE).click();
  await until(() => changesOf().textContent.includes('the reviewed steps'), 'the change files did not open');
  assert.equal(calls.some((c) => c.url === '/api/skill-changes/sprop_patch'), true);
});

// ---- the browse surface: search, groups, the file tree, and the preview ----

const detail = (over = {}) => ({
  name: 'release-notes',
  description: 'Use when writing release notes',
  source: 'nusashell',
  level: 'agent',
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
  'GET /api/skill-changes': { data: [] },
  ...table,
  'GET /api/skills': page(table.__items || [skill()]),
});

test('groups, search, and the tree are pure functions of the rows', () => {
  const rows = [
    skill({ name: 'learned-a', source: 'nusashell' }),
    skill({ name: 'learned-b', source: 'nusashell' }),
    skill({ name: 'own-a', source: 'global' }),
    skill({ name: 'own-b', source: 'workspace' }),
    skill({ name: 'built', source: 'builtin' }),
    skill({ name: 'plug', source: 'plugin' }),
    skill({ name: 'odd', source: 'future-root' }),
  ];
  const groups = skillGroups(rows);
  assert.deepEqual(groups.map((g) => g.key), ['learned', 'owner', 'builtin', 'plugin', 'future-root']);
  assert.deepEqual(groups.map((g) => g.rows.length), [2, 2, 1, 1, 1]);
  assert.equal(groups[1].label, 'Owner');

  assert.equal(skillMatches(rows[0], 'LEARNED'), true);
  assert.equal(skillMatches(rows[0], 'release'), true, 'the description matches');
  assert.equal(skillMatches(rows[0], '/data/skills'), true, 'the path matches');
  assert.equal(skillMatches(rows[0], 'nothing'), false);
  assert.equal(filterSkills(rows, { query: 'learned' }).length, 2);
  assert.equal(filterSkills(rows, { group: 'owner' }).length, 2);
  assert.equal(filterSkills(rows, { query: 'a', group: 'learned' }).length, 2);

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

test('the search field narrows the list and Clear filters restores it', async () => {
  skillsApi({
    'GET /api/skills': page([
      skill(),
      skill({ name: 'deploy-day', description: 'Ship the thing', source: 'builtin', path: '/data/builtin/deploy-day/SKILL.md', level: 'user', tracked: false }),
    ]),
  });
  mount();
  await until(() => rowOf('release-notes') && rowOf('deploy-day'), 'the list did not render');

  const search = [...doc.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === 'Search skills');
  search.value = 'deploy';
  search.dispatchEvent(new Ev('input', { bubbles: true }));
  await until(() => !rowOf('release-notes') && rowOf('deploy-day'), 'the search did not narrow');

  search.value = 'zzz-nothing';
  search.dispatchEvent(new Ev('input', { bubbles: true }));
  await until(() => doc.body.textContent.includes('No skills match'), 'the zero-results state did not render');
  button(doc.body, 'Clear filters').click();
  await until(() => rowOf('release-notes') && rowOf('deploy-day'), 'Clear filters did not restore the list');
});

test('source chips filter the groups and counts show on the headers', async () => {
  skillsApi({
    'GET /api/skills': page([
      skill(),
      skill({ name: 'built-in-one', description: 'Shipped', source: 'builtin', path: '/b/built-in-one/SKILL.md', level: 'user', tracked: false }),
      skill({ name: 'own-note', description: 'Mine', source: 'global', path: '/g/own-note/SKILL.md', level: 'user', tracked: false }),
    ]),
  });
  mount();
  await until(() => rowOf('release-notes') && rowOf('built-in-one') && rowOf('own-note'), 'the list did not render');

  const chip = (label) => [...doc.querySelectorAll('button')].find((el) => el.textContent.trim().startsWith(label));
  assert.ok(chip('Learned · 1'), 'the Learned chip did not carry its count');
  assert.ok(chip('Owner · 1'), 'the Owner chip did not carry its count');
  assert.ok(chip('Built in · 1'), 'the Built in chip did not carry its count');

  chip('Built in · 1').click();
  await until(() => !rowOf('release-notes') && !rowOf('own-note') && rowOf('built-in-one'), 'the chip did not filter');
  chip('Built in · 1').click();
  await until(() => rowOf('release-notes') && rowOf('own-note'), 'the chip did not clear');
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
  assert.ok(doc.body.textContent.includes('guide.md'), 'the file did not render');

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

test('a binary file shows its metadata and is never fetched', async () => {
  skillsBrowseApi({
    __items: [skill()],
    'GET /api/skills/release-notes': { data: detail() },
  });
  mount();
  await until(() => rowOf('release-notes'), 'the list did not render');
  rowOf('release-notes').querySelector('button').click();
  await until(() => doc.body.textContent.includes('Do the thing.'), 'the detail did not render');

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

// ---- the learned-library reset ----

test('the reset summary gate: ready and available only', () => {
  assert.equal(resetSummaryReady(null), false);
  assert.equal(resetSummaryReady({}), false);
  assert.equal(resetSummaryReady({ learnedSkills: 1, proposals: 0 }), false);
  assert.equal(resetSummaryReady(resetSummary()), true);
  assert.equal(resetStripNote(null), '');
  assert.equal(resetStripNote(resetSummary({ available: false, learnedSkills: 0, proposals: 0 })), RESET_EMPTY);
  assert.equal(resetStripNote(resetSummary()), '2 learned skills and 3 stored proposals would be removed.');
  assert.equal(resetStripNote(resetSummary({ learnedSkills: 1, proposals: 1 })), '1 learned skill and 1 stored proposal would be removed.');
  assert.match(resetConfirmBody(resetSummary()), /2 learned skills/);
  assert.match(resetConfirmBody(resetSummary()), /3 stored proposals/);
  assert.match(resetConfirmBody(resetSummary()), /cannot be undone/);
  assert.equal(resetNotice({ removedSkills: 2, removedProposals: 3 }), 'Reset the learned library: 2 skills and 3 proposals removed.');
  assert.equal(resetNotice({ removedSkills: 1, removedProposals: 0 }), 'Reset the learned library: 1 skill and 0 proposals removed.');
  assert.equal(resetFailure(new ApiError(0, 'network', 'down')).kind, 'unknown');
  assert.equal(resetFailure(new ApiError(400, 'invalid_argument', 'no', true)).kind, 'refused');
  assert.equal(resetFailure(new ApiError(400, 'invalid_argument', 'no', true)).message, 'no');
  // Any 5xx is unknown — a repo 500 can report a committed wipe whose file
  // cleanup is still pending — and the server's own sentence rides along.
  assert.equal(resetUnknown(new ApiError(500, 'internal', 'x', true)), true);
  assert.equal(resetUnknown(new ApiError(502, 'bad_gateway', 'gw', true)), true);
  assert.equal(resetUnknown(new ApiError(409, 'conflict', 'settling', true)), false);
  const five = resetFailure(new ApiError(500, 'internal', 'the reset was recorded, but cleanup is pending', true));
  assert.equal(five.kind, 'unknown');
  assert.ok(five.message.includes('the reset was recorded, but cleanup is pending'), 'the server detail was dropped');
  assert.equal(resetFailure(new ApiError(502, 'bad_gateway', 'gw', true)).kind, 'unknown');
  assert.equal(resetFailure(new ApiError(503, 'unavailable', 'later', false)).kind, 'unknown');
  assert.equal(resetFailure(new ApiError(409, 'conflict', 'settling', true)).kind, 'refused');
});

test('the reset action stays disabled until the summary offers it', async () => {
  skillsApi({ 'GET /api/skills': page([skill()], { reset: resetSummary({ available: false, learnedSkills: 0, proposals: 0 }) }) });
  mount();
  await until(() => doc.body.textContent.includes('release-notes'), 'the list did not render');
  const action = button(doc.body, RESET_ACTION);
  assert.ok(action, 'the reset action did not render');
  assert.equal(action.hasAttribute('disabled'), true, 'an empty library still offered the reset');
  assert.ok(doc.body.textContent.includes(RESET_EMPTY), 'the empty note did not render');
});

test('no reset summary at all leaves the action disabled', async () => {
  skillsApi({ 'GET /api/skills': page([skill()]) });
  mount();
  await until(() => doc.body.textContent.includes('release-notes'), 'the list did not render');
  const action = button(doc.body, RESET_ACTION);
  assert.ok(action, 'the reset action did not render');
  assert.equal(action.hasAttribute('disabled'), true, 'a missing summary offered the reset');
});

test('a confirmed reset sends the collection delete, toasts the server counts, and re-reads', async () => {
  let wiped = false;
  skillsApi({
    'GET /api/skills': () => page(wiped ? [] : [skill()], { reset: wiped ? resetSummary({ available: false, learnedSkills: 0, proposals: 0 }) : resetSummary() }),
    'GET /api/skill-changes': { data: [] },
    'DELETE /api/skills': () => { wiped = true; return [200, { removedSkills: 2, removedProposals: 3 }]; },
  });
  mount();
  await until(() => button(doc.body, RESET_ACTION) && !button(doc.body, RESET_ACTION).hasAttribute('disabled'), 'the reset action stayed disabled');
  assert.ok(doc.body.textContent.includes('2 learned skills and 3 stored proposals would be removed.'));
  button(doc.body, RESET_ACTION).click();
  await until(() => doc.body.textContent.includes(RESET_TITLE), 'the confirm dialog did not open');
  assert.match(doc.body.textContent, /permanently removes the 2 learned skills/);
  assert.match(doc.body.textContent, /3 stored proposals, pending and decided alike/);
  assert.match(doc.body.textContent, /cannot be undone/);
  const getsBefore = calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/skills')).length;
  dialogButton(RESET_ACTION).click();
  await until(() => calls.some((c) => c.method === 'DELETE' && c.url === '/api/skills'), 'the reset was not sent');
  const del = calls.find((c) => c.method === 'DELETE' && c.url === '/api/skills');
  assert.equal(del.body, undefined, 'the collection reset sent a body');
  await until(() => state.toasts.some((t) => t.message === 'Reset the learned library: 2 skills and 3 proposals removed.'), 'the counts toast is missing');
  await until(() => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/skills')).length > getsBefore, 'the list was not re-read');
  await until(() => !doc.body.textContent.includes('release-notes'), 'the wiped skill stayed listed');
  await until(() => button(doc.body, RESET_ACTION)?.hasAttribute('disabled'), 'the reset stayed offered on an empty library');
});

test('a reset with no answer keeps the dialog open and offers the reload, never a replay', async () => {
  let deletes = 0;
  skillsApi({
    'GET /api/skills': page([skill()], { reset: resetSummary() }),
    'DELETE /api/skills': () => { deletes += 1; throw new TypeError('Failed to fetch'); },
  });
  mount();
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
  assert.ok(button(doc.body, 'Reload list and changes'), 'the reload was not offered');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false, 'an unknown outcome was toasted as an error');
  // The reload offer re-reads the list and the changes, then closes.
  button(doc.body, 'Reload list and changes').click();
  await until(() => !doc.body.textContent.includes(RESET_TITLE), 'the dialog stayed open after the reload offer');
  assert.equal(deletes, 1, 'the reload offer sent another reset');
});

test('a refused reset keeps the dialog with the server sentence', async () => {
  skillsApi({
    'GET /api/skills': page([skill()], { reset: resetSummary() }),
    'DELETE /api/skills': [409, { code: 'conflict', detail: 'a learned-skill reset is being settled; the library is unavailable until it finishes or the server restarts' }],
  });
  mount();
  await until(() => button(doc.body, RESET_ACTION) && !button(doc.body, RESET_ACTION).hasAttribute('disabled'), 'the reset action stayed disabled');
  button(doc.body, RESET_ACTION).click();
  await until(() => dialogButton(RESET_ACTION), 'the confirm dialog did not open');
  dialogButton(RESET_ACTION).click();
  await until(() => doc.body.textContent.includes('a learned-skill reset is being settled'), 'the refusal was not shown');
  assert.ok(doc.body.textContent.includes(RESET_TITLE), 'the dialog closed on a refusal');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false, 'a refused reset was toasted');
});

test('a per-row delete re-reads the list so the reset summary stays true', async () => {
  let deleted = false;
  skillsApi({
    'GET /api/skills': () => page(deleted ? [] : [skill()], { reset: deleted ? resetSummary({ available: false, learnedSkills: 0, proposals: 0 }) : resetSummary({ learnedSkills: 1, proposals: 0 }) }),
    'DELETE /api/skills/': () => { deleted = true; return [204, null]; },
  });
  mount();
  await until(() => rowOf('release-notes') && button(rowOf('release-notes'), 'Delete'), 'Delete missing');
  await until(() => !button(doc.body, RESET_ACTION).hasAttribute('disabled'), 'the reset stayed disabled with a live library');
  button(rowOf('release-notes'), 'Delete').click();
  await until(() => dialogButton('Delete'), 'the delete confirm did not open');
  dialogButton('Delete').click();
  await until(() => deleted && !rowOf('release-notes'), 'the row did not leave');
  await until(() => button(doc.body, RESET_ACTION)?.hasAttribute('disabled'), 'the reset summary did not refresh after the delete');
  assert.ok(doc.body.textContent.includes(RESET_EMPTY), 'the empty note did not follow the delete');
});
