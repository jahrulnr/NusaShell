// The Skills page against the documented contract: stubbed fetch, the four
// labels, a level move, and the two failures. Nothing here is a live server.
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
  CHANGES_EMPTY, CHANGES_HEADING, CHANGE_AFTER, CHANGE_BEFORE, CHANGE_REVERTED,
  DELETE_GONE, DELETE_UNKNOWN, MODE_NO_MODEL, MODE_READ_FAILED, MODE_SENTENCE, MOVE_UNKNOWN,
  RESET_ACTION, RESET_EMPTY, RESET_TITLE, RESET_UNKNOWN,
  REVERT_UNKNOWN, REVIEW_HEADING, REVIEW_NEVER, REVIEW_OPEN_THREAD, REVIEW_RUNNING, REVIEW_SINCE,
  REVIEW_VIEW_CHANGE, SKILL_DETAIL_GONE, SKILL_GONE, SKILL_GROUPS, SKILL_GROUPS_LABEL, SKILL_TREE_TRUNCATED, UNTRACKED_REASON,
  buildSkillTree, changeTitle, defaultSkillFile, deleteConfirmBody, deleteConfirmTitle, deleteFailure,
  findSkillNode, frontmatterRows, modeSentence, previewKind, resetConfirmBody, resetFailure, resetNotice,
  resetSkillsRoute, resetStripNote, resetSummaryReady, resetUnknown, reviewLine, reviewResultText,
  revertBody, revertFailure, revertTitle, revertedNotice, savedImprovement, skillBodyText, skillGroupLabel,
  skillDeletable, skillLabel, skillMovable, skillMoveFailure, skillsRouteState, utilityAssigned, workspaceChoices,
} from '../lib/skills.js';

installDOM();

// The wire row: source is the root, group is the display group the server
// derives from it, and the digest is not on the row — the detail read
// carries it.
const SKILL_GROUP = { nusashell: 'learned', global: 'owner', workspace: 'owner', builtin: 'builtin', plugin: 'plugin' };
const skill = (over = {}) => {
  const source = over.source ?? 'nusashell';
  return {
    name: 'release-notes',
    description: 'Use when writing release notes',
    source,
    group: SKILL_GROUP[source] || source,
    path: '/data/skills/release-notes/SKILL.md',
    level: 'agent',
    tracked: true,
    changed: false,
    changedCause: '',
    ...over,
  };
};

// page is the paged contract's answer: one window of rows plus the totals
// and the per-group counts every page carries.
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
    ...(extra.budget !== undefined ? { budget: extra.budget } : {}),
    ...(extra.userSkills !== undefined ? { userSkills: extra.userSkills } : {}),
    ...(extra.review !== undefined ? { review: extra.review } : {}),
    ...(extra.reset !== undefined ? { reset: extra.reset } : {}),
  };
};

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
// The windowed list mounts rows as divs keyed by the row's name; headers
// key on their group and never match a skill name.
const rowOf = (name) => [...doc.querySelectorAll('[data-windowed-row]')].find((el) => el.dataset.key === name);

// pickSkill clicks a catalog row; the detail header then carries the row's
// old Change and Delete actions once the detail read answers.
const pickSkill = async (name) => {
  await until(() => rowOf(name), `${name} did not render`);
  rowOf(name).querySelector('button').click();
};

// dirBtn finds a disclosure folder in the file tree; it starts collapsed.
const dirBtn = (name) => [...doc.querySelectorAll('button')]
  .find((el) => el.hasAttribute('aria-expanded') && el.textContent.includes(name));

// An absent mode leaf and no applied change keep catalog tests free of the
// strip and of change rows.
const skillsApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  'GET /api/skill-changes': { data: [] },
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
    'GET /api/skills/noted': { data: detail({ name: 'noted' }) },
    'GET /api/skills': page([
      skill({ name: 'quiet', level: 'user', changed: false, changedCause: '' }),
      skill({ name: 'blank', level: 'agent', changed: true, changedCause: '' }),
      skill({ name: 'noted', level: 'user', changed: true, changedCause: wrote }),
      skill({ name: 'drifted', level: 'agent', changed: true, changedCause: drifted }),
    ]),
  });
  mount();
  await until(() => doc.body.textContent.includes('drifted'), 'the list did not render');

  // The row is two lines: the name with its state word, then the
  // description. A changedCause row says "File changed"; the sentence
  // itself stays in the detail and the move dialog.
  const stateWord = (name) => [...rowOf(name).querySelectorAll('span')]
    .map((el) => el.textContent).find((t) => t === 'File changed' || t === 'Only you' || t === 'Loop may change' || t === 'Locked');
  assert.equal(stateWord('quiet'), 'Only you');
  assert.equal(stateWord('blank'), 'Loop may change');
  assert.equal(stateWord('noted'), 'File changed');
  assert.equal(stateWord('drifted'), 'File changed');
  const warn = [...rowOf('noted').querySelectorAll('span')].find((el) => el.textContent === 'File changed');
  assert.ok(warn.classList.contains('text-warn'), 'the changed word lost its warn colour');
  const notedRow = rowOf('noted').textContent;
  assert.equal(notedRow.includes(wrote), false, 'the row grew the cause sentence');
  assert.equal(notedRow.includes('/data/skills'), false, 'the row grew the path');
  assert.equal(rowOf('drifted').textContent.includes(drifted), false, 'the row grew the cause sentence');
  const body = doc.body.textContent;
  assert.equal(body.includes('Edited by hand'), false);
  assert.equal(body.includes('edited outside the loop'), false);

  await pickSkill('noted');
  await until(() => doc.body.textContent.includes('/data/skills/release-notes/SKILL.md'), 'the detail lost the path');
  assert.equal(doc.body.textContent.includes(wrote), true, 'the detail chip lost the cause sentence');
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => doc.querySelector('[id="skill-hand-back"]'), 'the cause did not open with the dialog');
  assert.equal(doc.querySelector('[id="skill-hand-back"]').textContent, wrote);
  assert.equal(doc.body.textContent.includes('Edited by hand'), false);
});

test('a level move sends the digest the page showed', async () => {
  let level = 'agent';
  skillsApi({
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': () => page([skill({ level })]),
    'POST /api/skills/': (call) => { level = call.body.level; return [204, null]; },
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => button(doc.body, 'Save changes'), 'the dialog did not open');
  doc.querySelector('[data-level="user"]').click();
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  assert.equal(button(doc.body, 'Save changes').getAttribute('type'), 'submit');
  assert.equal(button(doc.body, 'Save changes').getAttribute('form'), 'skill-move');
  submitMove();
  await until(() => calls.some((call) => call.method === 'POST'), 'no move was sent');

  const post = calls.find((call) => call.method === 'POST');
  assert.equal(post.url, '/api/skills/release-notes/level');
  assert.deepEqual(post.body, { level: 'user', digest: 'd1' });
  await until(() => !button(doc.body, 'Save changes') && rowOf('release-notes').textContent.includes('Only you'), 'the list did not show the new level');
  assert.equal(rowOf('release-notes').textContent.includes('Loop may change'), false);
});

test('a move uses the workspace the list was read with', async () => {
  skillsApi({
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': page([skill()]),
    'POST /api/skills/': [204, null],
  });
  mount();
  await until(() => doc.querySelector('select[aria-label="Workspace"]')?._slim, 'no workspace choice');
  await until(() => doc.querySelector('select[aria-label="Workspace"]')?._slim, 'no workspace choice');
  const select = doc.querySelector('select[aria-label="Workspace"]');
  select._slim.events.afterChange([{ value: '/w/proj' }]);
  await until(() => calls.some((call) => call.url.includes('workspace=%2Fw%2Fproj')), 'the list was not read for the project');
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Change'), 'the project list did not render');
  button(doc.body, 'Change').click();
  await until(() => doc.querySelector('[data-level="user"]'), 'the dialog did not open');
  doc.querySelector('[data-level="user"]').click();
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
    // The detail read carries the digest now; it answers the file's new
    // bytes after the refused move, which is what makes the radios stale.
    'GET /api/skills/release-notes': () => ({ data: detail({ digest }) }),
    'GET /api/skills': () => page([skill()]),
    'POST /api/skills/': () => {
      digest = 'd2';
      return [409, { code: 'conflict', detail: 'the skill\'s file changed since this page was opened — reload the page and try again' }];
    },
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => doc.querySelector('[data-level="user"]'), 'the dialog did not open');
  doc.querySelector('[data-level="user"]').click();
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  submitMove();
  const refusal = 'the skill\'s file changed since this page was opened — reload the page and try again';
  await until(() => doc.body.textContent.includes(refusal), 'the 409 was not shown');
  await until(() => doc.querySelector('[data-level="user"]').hasAttribute('disabled'), 'the radios stayed usable on the old digest');
  assert.equal(state.toasts[0]?.message, refusal);
  assert.equal(calls.filter((call) => call.method === 'GET').length >= 2, true);
  assert.equal(doc.body.textContent.includes(SKILL_GONE), false);
});

test('a 404 from either cause is the one sentence, not the server\'s two', async () => {
  const details = [
    'the skill release-notes is no longer live — reload the page',
    'the skill release-notes has no ownership row — it is already the owner\'s',
  ];
  const detailDoc = detail();
  for (const detail of details) {
    if (host) render(null, host);
    skillsApi({
      'GET /api/skills/release-notes': { data: detailDoc },
      'GET /api/skills': page([skill()]),
      'POST /api/skills/': [404, { code: 'not_found', detail }],
    });
    mount();
    await pickSkill('release-notes');
    await until(() => button(doc.body, 'Change'), 'no change control');
    button(doc.body, 'Change').click();
    await until(() => doc.querySelector('[data-level="user"]'), 'the dialog did not open');
    doc.querySelector('[data-level="user"]').click();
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

test('the browse tab renders no count or budget summary lines', async () => {
  const rows = Array.from({ length: 165 }, (_, i) => skill({ name: `bulk-skill-${String(i).padStart(3, '0')}` }));
  skillsApi({
    'GET /api/skills': page(rows, { budget: { limit: 32768, used: 12160, remaining: 20608 }, userSkills: 121 }),
  });
  mount();
  await until(() => doc.querySelector('.windowed-list'), 'the list did not render');
  // The 165 learned rows are ordinary items — nothing folds — so the
  // head of the window mounts the first skill directly.
  const scroller = doc.querySelector('.windowed-list');
  scroller.scrollTop = 0;
  scroller.dispatchEvent(new Ev('scroll'));
  await until(() => rowOf('bulk-skill-000'), 'the first skill row did not mount');

  const body = doc.body.textContent;
  assert.equal(body.includes('165 skills'), false, 'the skill count rendered');
  assert.equal(body.includes('Learned skills:'), false, 'the budget line rendered');
  assert.equal(body.includes('not counted against the budget'), false, 'the not-counted line rendered');
  assert.ok(searchBox(), 'the search box did not render');
  assert.ok(rowOf('bulk-skill-000'), 'the first skill row did not render');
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
  assert.equal(doc.body.textContent.includes('The skills every thread can use'), true);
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
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': () => page([skill({ level })]),
    'POST /api/skills/': () => { throw new TypeError('Failed to fetch'); },
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => button(doc.body, 'Save changes'), 'the dialog did not open');
  doc.querySelector('[data-level="user"]').click();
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
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': () => { if (reading) throw new TypeError('Failed to fetch'); return page([skill()]); },
    'POST /api/skills/': () => { throw new TypeError('Failed to fetch'); },
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => button(doc.body, 'Save changes'), 'the dialog did not open');
  doc.querySelector('[data-level="user"]').click();
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  submitMove();
  const unknown = () => [...doc.querySelectorAll('p')].some((p) => p.textContent === MOVE_UNKNOWN);
  await until(unknown, 'the unknown outcome was not stated');

  reading = true;
  button(doc.body, 'Reload list').click();
  // A reload re-reads the held pages quietly: a failed one keeps the rows
  // and reports the error as a toast, never the empty-list ErrorBlock.
  await until(() => state.toasts.some((t) => t.kind === 'error'), 'the failed reload was not reported');
  assert.equal(doc.body.textContent.includes('Could not load skills'), false, 'the held rows were dropped for an error block');
  assert.ok(rowOf('release-notes'), 'the held row did not survive the failed reload');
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
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': () => page([skill()]),
    'POST /api/skills/': [504, null],
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => button(doc.body, 'Save changes'), 'the dialog did not open');
  doc.querySelector('[data-level="user"]').click();
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  submitMove();
  const unknown = () => [...doc.querySelectorAll('p')].some((p) => p.textContent === MOVE_UNKNOWN);
  await until(unknown, 'the unknown outcome was not stated for a 504');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false, 'an unknown outcome was shown as an error toast');
  assert.ok(button(doc.body, 'Reload list'), 'the reload is not offered beside the unknown outcome');
});

test('a level move that our own problem document answers with 502 is a plain failure, and the list is read again', async () => {
  skillsApi({
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': () => page([skill()]),
    'POST /api/skills/': [502, { code: 'write_failed', detail: 'the change was not saved' }],
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => button(doc.body, 'Save changes'), 'the dialog did not open');
  doc.querySelector('[data-level="user"]').click();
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
  mount('settings');

  await until(() => doc.body.textContent.includes(MODE_SENTENCE.suggest), 'the mode sentence was missing');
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
  mount('settings');
  await until(() => doc.body.textContent.includes(MODE_SENTENCE.off), 'off sentence missing');
  assert.equal(doc.body.textContent.includes(MODE_NO_MODEL), false);
});

test('an absent skills.improvement leaf hides the mode strip', async () => {
  skillsApi({
    'GET /api/settings': { models: { utility: { model: 'm' } } },
    'GET /api/skills': page([skill()]),
  });
  mount('settings');
  await until(() => button(doc.body, RESET_ACTION), 'the settings tab did not render');
  assert.equal(doc.querySelector('[role="radiogroup"][aria-label="Skill improvement mode"]'), null);
  assert.equal(doc.body.textContent.includes('Skill improvement'), false);
});

test('a failed settings read shows Retry and keeps the control away', async () => {
  skillsApi({
    'GET /api/settings': [500, { code: 'internal', detail: 'settings down' }],
    'GET /api/skills': page([]),
  });
  mount('settings');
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
  mount('settings');
  await until(() => button(doc.body, 'Learn'), 'mode control missing');
  button(doc.body, 'Learn').click();
  await until(() => calls.some((c) => c.method === 'PATCH'), 'no settings write');
  const patch = calls.find((c) => c.method === 'PATCH');
  assert.deepEqual(patch.body, { values: { 'skills.improvement': 'suggest' } });
  await until(() => doc.querySelector('[role="radiogroup"] [aria-checked="true"]')?.textContent === 'Learn', 'the saved mode is not selected');
});

test('a refused mode write keeps the previous value and the server sentence', async () => {
  skillsApi({
    'GET /api/settings': { skills: { improvement: 'observe' }, models: { utility: { model: 'm' } } },
    'PATCH /api/settings': [400, { code: 'invalid_argument', detail: 'skills.improvement' }],
    'GET /api/skills': page([]),
  });
  mount('settings');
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
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': () => page(items),
    'DELETE /api/skills/': () => { items = items.filter((r) => r.name !== 'release-notes'); return [204, null]; },
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Delete'), 'Delete missing');
  button(doc.body, 'Delete').click();
  await until(() => doc.body.textContent.includes(deleteConfirmTitle('release-notes')), 'confirm missing');
  assert.match(doc.body.textContent, /file and the record of who may change it/);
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
    'GET /api/skills': () => page(gone ? [] : [skill()]),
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


test('the list shows each state, no path, and no queue action', async () => {
  skillsApi({
    'GET /api/skills/loose-note': { data: detail({ name: 'loose-note' }) },
    'GET /api/skills': page([
      skill({ name: 'hand-edit', description: 'Edited locally', path: '/data/skills/hand-edit/SKILL.md', level: 'user', changed: true, changedCause: "the loop wrote this skill's file, but the change was not recorded" }),
      skill({ name: 'loose-note', description: 'Written by hand', path: '/data/skills/loose-note/SKILL.md', level: 'user', tracked: false }),
      skill(),
      skill({ name: 'ws-skill', description: 'For this project', source: 'workspace', path: '/w/proj/.agents/skills/ws-skill/SKILL.md', level: 'agent', tracked: true }),
      skill({ name: 'coding-workflow', description: 'Shipped with the app', source: 'builtin', path: '/data/builtin-skills/coding-workflow/SKILL.md', level: 'user', tracked: false }),
    ], { diagnostics: ['the name "gone" is still owned by the loop, but its file is gone'] }),
  });
  mount();
  await until(() => doc.body.textContent.includes('hand-edit'), 'the list did not render');
  const body = doc.body.textContent;
  assert.match(body, /Loop may change/);
  assert.match(body, /Locked/);
  assert.match(body, /Only you/);
  // A changedCause row says "File changed"; the sentence and the path stay
  // out of the row — the detail header carries both.
  assert.equal(rowOf('hand-edit').textContent.includes('File changed'), true);
  assert.equal(rowOf('hand-edit').textContent.includes("the loop wrote this skill's file"), false);
  assert.equal(rowOf('hand-edit').textContent.includes('/data/skills'), false);
  assert.equal(rowOf('loose-note').textContent.includes(UNTRACKED_REASON), false);
  assert.equal(rowOf('loose-note').textContent.includes('/data/skills'), false);
  assert.equal(button(rowOf('coding-workflow'), 'Delete'), undefined);
  // The row is the pick plus the reference "more" — Change and Delete live
  // in the detail header.
  assert.equal(rowOf('hand-edit').querySelectorAll('button').length, 2);
  assert.equal(button(rowOf('hand-edit'), 'Change'), undefined);
  assert.equal(button(rowOf('hand-edit'), 'Delete'), undefined);
  // Diagnostics sit in a closed Disclosure until opened.
  assert.equal(body.includes('the name "gone" is still owned by the loop'), false);
  const diagToggle = [...doc.querySelectorAll('button')].find((el) => el.textContent.includes('Some skills could not be read'));
  assert.ok(diagToggle, 'the diagnostics disclosure is missing');
  diagToggle.click();
  await until(() => doc.body.textContent.includes('the name "gone" is still owned by the loop'), 'the diagnostics did not open');
  // The detail header carries the path and the untracked sentence the row dropped.
  await pickSkill('loose-note');
  await until(() => doc.body.textContent.includes('/data/skills/loose-note/SKILL.md'), 'the detail lost the path');
  assert.equal(doc.body.textContent.includes(UNTRACKED_REASON), true, 'the detail lost the untracked sentence');
  const controls = [...doc.querySelectorAll('button, a')].map((el) => (el.textContent || '') + (el.getAttribute('href') || ''));
  assert.equal(controls.some((text) => /accept|dismiss|proposal/i.test(text)), false);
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
  // Two lines: name with its state word, then one truncated description.
  // No path and no untracked sentence in the row.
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

test('Reset skills lives on the settings tab, not the catalog', async () => {
  skillsApi({ 'GET /api/skills': page([skill()], { reset: resetSummary() }) });
  mount();
  await until(() => rowOf('release-notes'), 'the catalog did not render');
  assert.equal(button(doc.body, RESET_ACTION), undefined, 'the reset action rendered on browse');
  showTab('settings');
  await until(() => button(doc.body, RESET_ACTION), 'the reset action did not render on settings');
  assert.ok(doc.body.textContent.includes('2 learned skills and 3 stored proposals would be removed.'));
});

test('learning without a utility model says the loop learns nothing', async () => {
  skillsApi({
    'GET /api/settings': { skills: { improvement: 'suggest' }, models: { utility: { model: '' } } },
    'GET /api/skills': page([skill()]),
  });
  mount('settings');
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
  mount('changes');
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
  mount('changes');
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
  mount('changes');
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
  mount('changes');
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

test('the review section renders every pass state from the contract', async () => {
  skillsApi({
    'GET /api/skills': page([skill()], {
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
  mount('review');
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
});

test('an empty review list says no pass has run yet', async () => {
  skillsApi({ 'GET /api/skills': page([skill()], { review: [] }) });
  mount('review');
  await until(() => reviewOf(), 'the review section did not render');
  assert.ok(doc.body.textContent.includes(REVIEW_NEVER), 'the never-run line did not render');
  assert.equal(reviewOf().querySelectorAll('li').length, 0, 'an empty review list drew rows');
});

test('View change on a review row routes to the changes tab and opens that change', async () => {
  mockApi({
    'GET /api/settings': {},
    'GET /api/skills': page([skill()], { review: [reviewPass({ lastResult: 'applied', lastChangeId: 'sprop_patch' })] }),
    'GET /api/skill-changes/sprop_patch': { ...change(), file: 'the reviewed steps', unreadable: false },
    'GET /api/skill-changes': { data: [change()] },
  });
  mount('review');
  await until(() => reviewRowEl('release work'), 'the review row did not render');
  button(reviewRowEl('release work'), REVIEW_VIEW_CHANGE).click();
  await until(() => location.hash === '#/settings/skills/changes', 'View change did not route to the changes tab');
  // The router hands the new arg to the same mounted page; the focus id it
  // left opens the row once the changes list answers.
  showTab('changes');
  await until(() => changesOf().textContent.includes('the reviewed steps'), 'the change files did not open');
  assert.equal(calls.some((c) => c.url === '/api/skill-changes/sprop_patch'), true);
});

// ---- the skills tabs: the route arg picks one of three sections ----

const tabsOf = () => [...doc.querySelectorAll('[role="tablist"] a[role="tab"]')];
const tabLabels = () => tabsOf().map((a) => a.textContent.trim());
const selectedTab = () => tabsOf().find((a) => a.getAttribute('aria-selected') === 'true')?.textContent.trim();
// The shim's selector engine splits on whitespace, so a quoted attribute
// value with a space never matches — find the box by its attribute instead.
const searchBox = () => [...doc.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === 'Search skills');

test('browse is the default tab, bare or named, with the other sections off the page', async () => {
  skillsApi({ 'GET /api/skills': page([skill()], { review: [reviewPass()] }) });
  mount();
  await until(() => rowOf('release-notes'), 'the catalog did not render');
  assert.deepEqual(tabLabels(), ['Browse', 'Changes the loop made', 'Skill review', 'Settings']);
  assert.equal(selectedTab(), 'Browse');
  assert.ok(searchBox(), 'the catalog search box is missing');
  assert.equal(changesOf(), undefined, 'the changes section rendered on browse');
  assert.equal(reviewOf(), undefined, 'the review section rendered on browse');
  assert.equal(doc.querySelector('[role="radiogroup"][aria-label="Skill improvement mode"]'), null, 'the mode strip rendered on browse');
  assert.equal(button(doc.body, RESET_ACTION), undefined, 'the reset action rendered on browse');

  showTab('browse');
  await sleep(20);
  assert.equal(selectedTab(), 'Browse');
  assert.ok(rowOf('release-notes'), 'the browse arg dropped the catalog');
});

test('the changes tab holds only the changes section', async () => {
  skillsApi({
    'GET /api/skills': page([skill()]),
    'GET /api/skill-changes': { data: [change()] },
  });
  mount('changes');
  await until(() => changeRow('Updated release-notes'), 'the changes section did not render');
  assert.equal(selectedTab(), 'Changes the loop made');
  assert.equal(searchBox(), undefined, 'the catalog search rendered on changes');
  assert.equal(doc.body.textContent.includes('Browse by group'), false, 'the group browse rendered on changes');
  assert.equal(reviewOf(), undefined, 'the review section rendered on changes');
});

test('the changes tab says so when the loop has changed nothing', async () => {
  skillsApi({ 'GET /api/skills': page([skill()]) });
  mount('changes');
  await until(() => changesOf()?.textContent.includes(CHANGES_EMPTY), 'the empty changes line did not render');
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
  showTab('changes');
  await until(() => changesOf(), 'the changes section did not render');
  assert.equal(diag(), false, 'the diagnostics rendered on changes');
  showTab('review');
  await until(() => reviewOf(), 'the review section did not render');
  assert.equal(diag(), false, 'the diagnostics rendered on review');
  showTab();
  await until(diag, 'the diagnostics did not come back on browse');
});

// ---- the browse surface: search, groups, the file tree, and the preview ----

const detail = (over = {}) => ({
  name: 'release-notes',
  description: 'Use when writing release notes',
  source: 'nusashell',
  group: 'learned',
  digest: 'd1',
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

test('the group table and the tree are pure functions of the rows', () => {
  // Grouping, searching, and ordering are the server's now; the page keeps
  // only the words for the four group keys.
  assert.deepEqual(SKILL_GROUPS.map(([key, label]) => [key, label]), [
    ['learned', 'Learned'],
    ['owner', 'Owner'],
    ['builtin', 'Built in'],
    ['plugin', 'Plugin'],
  ]);
  assert.equal(skillGroupLabel('learned'), 'Learned');
  assert.equal(skillGroupLabel('plugin'), 'Plugin');
  assert.equal(skillGroupLabel('odd-key'), 'odd-key');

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
      skill({ name: 'deploy-day', description: 'Ship the thing', source: 'builtin', path: '/data/builtin/deploy-day/SKILL.md', level: 'user', tracked: false }),
    ]),
  });
  mount();
  await until(() => rowOf('release-notes') && rowOf('deploy-day'), 'the list did not render');

  const search = [...doc.querySelectorAll('input')].find((el) => el.getAttribute('aria-label') === 'Search skills');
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
      skill({ name: 'built-in-one', description: 'Shipped', source: 'builtin', path: '/b/built-in-one/SKILL.md', level: 'user', tracked: false }),
      skill({ name: 'own-note', description: 'Mine', source: 'global', path: '/g/own-note/SKILL.md', level: 'user', tracked: false }),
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

test('the detail header carries the skill once, with its path and actions', async () => {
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
  assert.ok(text.includes('Loop may change'), 'the level chip is missing');
  assert.ok(button(pane(), 'Change'), 'Change is not in the header');
  assert.ok(button(pane(), 'Delete'), 'Delete is not in the header');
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
  mount('settings');
  await until(() => doc.body.textContent.includes(RESET_EMPTY), 'the empty note did not render');
  const action = button(doc.body, RESET_ACTION);
  assert.ok(action, 'the reset action did not render');
  assert.equal(action.hasAttribute('disabled'), true, 'an empty library still offered the reset');
  assert.ok(doc.body.textContent.includes(RESET_EMPTY), 'the empty note did not render');
});

test('no reset summary at all leaves the action disabled', async () => {
  skillsApi({ 'GET /api/skills': page([skill()]) });
  mount('settings');
  await until(() => calls.some((c) => c.method === 'GET' && c.url.startsWith('/api/skills?')), 'the catalog was not read');
  await sleep(30);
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
  mount('settings');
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
  await until(() => doc.body.textContent.includes(RESET_EMPTY), 'the empty note did not follow the reset');
  await until(() => button(doc.body, RESET_ACTION)?.hasAttribute('disabled'), 'the reset stayed offered on an empty library');
});

test('a reset with no answer keeps the dialog open and offers the reload, never a replay', async () => {
  let deletes = 0;
  skillsApi({
    'GET /api/skills': page([skill()], { reset: resetSummary() }),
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
  mount('settings');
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
    'GET /api/skills/release-notes': { data: detail() },
    'GET /api/skills': () => page(deleted ? [] : [skill()], { reset: deleted ? resetSummary({ available: false, learnedSkills: 0, proposals: 0 }) : resetSummary({ learnedSkills: 1, proposals: 0 }) }),
    'DELETE /api/skills/': () => { deleted = true; return [204, null]; },
  });
  mount();
  await pickSkill('release-notes');
  await until(() => button(doc.body, 'Delete'), 'Delete missing');
  // The reset summary the settings tab gates on is live before the delete.
  showTab('settings');
  await until(() => button(doc.body, RESET_ACTION) && !button(doc.body, RESET_ACTION).hasAttribute('disabled'), 'the reset stayed disabled with a live library');
  showTab('browse');
  await until(() => button(doc.body, 'Delete'), 'Delete left with the tab');
  button(doc.body, 'Delete').click();
  await until(() => dialogButton('Delete'), 'the delete confirm did not open');
  dialogButton('Delete').click();
  await until(() => deleted && !rowOf('release-notes'), 'the row did not leave');
  // The catalog re-read refreshes the summary: back on settings the reset
  // is offered no more.
  showTab('settings');
  await until(() => doc.body.textContent.includes(RESET_EMPTY), 'the empty note did not follow the delete');
  await until(() => button(doc.body, RESET_ACTION)?.hasAttribute('disabled'), 'the reset summary did not refresh after the delete');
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
  showTab('changes');
  await sleep(20);
  assert.equal(root().hasAttribute('data-fill'), false, 'the changes tab grew data-fill');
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

test('a move on a second-page row keeps every loaded page, the selection, and no skeleton', async () => {
  const rows = Array.from({ length: 250 }, (_, i) => {
    const name = `s${String(i).padStart(3, '0')}`;
    return skill({
      name,
      description: `Skill number ${i}`,
      path: `/data/skills/${name}/SKILL.md`,
      level: i === 150 ? 'agent' : 'user',
    });
  });
  const moved = rows[150];
  skillsApi({
    'GET /api/skills/s150': { data: detail({ name: 's150' }) },
    'GET /api/skills': serveCatalog(rows),
    'POST /api/skills/': () => { moved.level = 'user'; return [204, null]; },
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
  await until(() => button(doc.body, 'Change'), 'no change control');
  button(doc.body, 'Change').click();
  await until(() => button(doc.body, 'Save changes'), 'the dialog did not open');
  doc.querySelector('[data-level="user"]').click();
  await until(() => !button(doc.body, 'Save changes').hasAttribute('disabled'), 'save stayed disabled');
  submitMove();
  await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/skills/s150/level'), 'the move was not sent');

  // The reload re-read offsets 0 and 100 once each — both held pages —
  // swapped quietly: the selection, the row, and the detail stayed.
  await until(() => rowOf('s150')?.textContent.includes('Only you'), 'the moved row did not refresh');
  assert.equal(pageCalls(0).length, 2, 'the reload did not re-read the first page exactly once');
  assert.equal(pageCalls(100).length, 2, 'the reload did not re-read the second page exactly once');
  assert.equal(pageCalls(200).length, 0, 'the reload fetched past the held pages');
  assert.equal(rowOf('s150').querySelector('button').getAttribute('aria-current'), 'true', 'the selection was lost');
  assert.equal(doc.body.textContent.includes(SKILL_DETAIL_GONE), false, 'a gone note appeared');
  assert.equal(doc.querySelectorAll('.skeleton').length, 0, 'a skeleton came back over held rows');
});
