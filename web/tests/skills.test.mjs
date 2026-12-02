// The Skills page against the documented contract: stubbed fetch, the four
// labels, a level move, and the two failures. Nothing here is a live server.
import { calls, mockApi, sleep } from './env.mjs';
import { Ev, doc, installDOM } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { ApiError } from '../lib/api.js';
import { dismissToast, emit, state } from '../lib/store.js';
import { ConfirmHost } from '../components/ui.js';
import { Skills } from '../components/skills.js';
import {
  ACCEPT_BODY, ACCEPT_BUDGET, ACCEPT_UNRECORDED, ACCEPT_WHO, ACCEPT_WRITES, ALREADY_DECIDED,
  DECIDED_EMPTY, DECIDED_FAILED, DECIDED_HEADING, DELETE_GONE, DELETE_UNKNOWN, DISMISS_CONFIRM_UNKNOWN,
  DISMISS_GONE, DISMISS_NOT_RECORDED, DISMISS_NOT_YET, DISMISS_READS, DISMISS_SUPERSEDED,
  EDIT_DISCARD, EDIT_INVALID_TAIL, EDIT_KEEP, EDIT_NOT_PENDING, EDIT_SAVED, EDIT_STALE, EDIT_UNSAVED,
  LEFTOVER_ROW, MODE_NO_MODEL, MODE_READ_FAILED, MODE_SAVED, MODE_SENTENCE, MOVE_UNKNOWN,
  QUEUE_EMPTY, QUEUE_LOAD_FAILED, QUEUE_PAUSED, QUEUE_STILL_READING,
  READ_FAILED, READ_GONE, READ_UNREADABLE, SKILL_GONE, UNTRACKED_REASON,
  acceptWaitNote, acceptedNotice, decisionTitle, deleteConfirmBody, deleteConfirmTitle, deleteFailure, deletedNotice,
  dismissClosedHelper, dismissDraft, dismissFailure, dismissSheetCopy, dismissedNotice, modeSentence, proposalCount,
  proposalNoLongerApplies, proposalReadLine, queueReadPhase, resetDismissDrafts, resetSkillsRoute, savedImprovement,
  skillDeletable, skillFileByteLabel, skillLabel, skillMovable, skillMoveFailure, skillsRouteState, utilityAssigned, workspaceChoices,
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
  pending: 0,
  pendingStale: 0,
  ...over,
});

const page = (items, extra = {}) => ({
  data: items,
  diagnostics: extra.diagnostics ?? [],
  pending: extra.pending ?? 0,
  pendingStale: extra.pendingStale ?? 0,
});

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const button = (root, text) => [...root.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
// rowControl is a collapsed proposal row's one control: the row button whose
// accessible name is "Review <name>". A row never nests another control.
const rowControl = (name) => {
  const row = rowOf(name);
  return row ? [...row.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === `Review ${name}`) : undefined;
};
const dialogButton = (text) => [...doc.querySelectorAll('dialog')].filter((d) => d.open)
  .flatMap((d) => [...d.querySelectorAll('button')]).find((el) => el.textContent.trim() === text);
const submitMove = () => doc.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
const rowOf = (name) => [...doc.querySelectorAll('li')].find((el) => el.textContent.includes(name));

// Absent mode leaf and an unmounted decisions route keep existing catalog
// tests free of the strip and the Decided section.
const skillsApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  'GET /api/skill-decisions': [404, { code: 'route_not_mounted', detail: 'no such route' }],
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
  resetDismissDrafts();
  state.route = { view: 'home' };
});

afterEach(() => {
  if (host) render(null, host);
  host = null;
  state.sidebarOpen = false;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  if (state.confirm) { state.confirm.resolve(false); state.confirm = null; }
  resetSkillsRoute();
  resetDismissDrafts();
  state.route = { view: 'home' };
});

function mount() {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Skills} /><${ConfirmHost} />`, host);
  return host;
}

test('the four labels, and a locked source stays locked', () => {
  assert.equal(skillLabel(skill()), 'Loop may propose');
  assert.equal(skillLabel(skill({ level: 'user' })), 'Only you');
  assert.equal(skillLabel(skill({ changed: true, level: 'user', changedCause: "the skill's file changed since its row was written" })), "the skill's file changed since its row was written");
  assert.equal(skillLabel(skill({ changed: true, level: 'user', changedCause: '' })), 'Only you');
  assert.equal(skillLabel(skill({ changed: false, level: 'user', changedCause: '' })), 'Only you');
  assert.equal(skillLabel(skill({ source: 'builtin', level: 'agent', tracked: true })), 'Locked');
  assert.equal(skillLabel(skill({ source: 'global', changed: true })), 'Locked');
  assert.equal(skillLabel(skill({ source: 'global', changed: true, changedCause: "the skill's file changed since its row was written" })), "the skill's file changed since its row was written");
  assert.equal(skillLabel(skill({ source: 'workspace', level: 'agent' })), 'Locked');
  assert.equal(skillLabel(skill({ source: 'other', level: 'agent' })), 'Loop may propose');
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
  assert.equal(decisionTitle({ decision: 'accepted', name: 'a' }), 'Accepted a');
  assert.equal(decisionTitle({ decision: 'accepted', name: 'a', edited: true }), 'Accepted a · edited');
  assert.equal(decisionTitle({ decision: 'accepted', name: 'a', edited: false }), 'Accepted a');
  assert.equal(decisionTitle({ decision: 'dismissed', name: 'b' }), 'Dismissed b');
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
  assert.equal(proposalCount(0, 0), '');
  assert.equal(proposalCount(1, 0), '1 proposal waiting');
  assert.equal(proposalCount(2, 1), '2 proposals waiting. 1 can no longer be accepted.');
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

test('the list shows each state, the path, the counts, and no proposal action', async () => {
  skillsApi({
    'GET /api/skills': page([
      skill({ pending: 2, pendingStale: 1 }),
      skill({ name: 'hand-edit', description: 'Edited locally', path: '/data/skills/hand-edit/SKILL.md', level: 'user', changed: true, changedCause: "the loop wrote this skill's file, but the decision was not recorded" }),
      skill({ name: 'coding-workflow', description: 'Shipped with the app', source: 'builtin', path: '/data/builtin-skills/coding-workflow/SKILL.md', level: 'user', tracked: false }),
      skill({ name: 'shared', description: 'In the home library', source: 'global', path: '/home/.agents/skills/shared/SKILL.md', level: 'user', tracked: false }),
      skill({ name: 'ws-skill', description: 'For this project', source: 'workspace', path: '/w/proj/.agents/skills/ws-skill/SKILL.md', level: 'agent', tracked: true }),
      skill({ name: 'loose-note', description: 'Written by hand', source: 'nusashell', path: '/data/skills/loose-note/SKILL.md', level: 'user', tracked: false }),
    ], {
      diagnostics: ['the name "gone" is still owned by the loop, but its file is gone'],
      pending: 3,
      pendingStale: 1,
    }),
  });
  mount();
  await until(() => doc.body.textContent.includes('hand-edit'), 'the list did not render');

  const body = doc.body.textContent;
  assert.match(body, /Loop may propose/);
  assert.match(body, /the loop wrote this skill's file, but the decision was not recorded/);
  assert.equal(body.includes('Edited by hand'), false);
  assert.equal(body.includes('edited outside the loop'), false);
  assert.match(body, /Only you/);
  assert.match(body, /Locked/);
  assert.match(body, /\/data\/skills\/hand-edit\/SKILL\.md/);
  const loose = rowOf('loose-note');
  assert.equal(loose.textContent.includes(UNTRACKED_REASON), true);
  assert.equal(button(loose, 'Change'), undefined);
  assert.ok(button(loose, 'Delete'), 'a learned row offers Delete');
  assert.ok(button(rowOf('hand-edit'), 'Delete'));
  assert.equal(button(rowOf('coding-workflow'), 'Delete'), undefined);
  assert.equal(button(rowOf('shared'), 'Delete'), undefined);
  assert.equal(button(rowOf('ws-skill'), 'Delete'), undefined);
  assert.match(body, /3 proposals waiting\. 1 can no longer be accepted\./);
  assert.match(body, /2 proposals waiting\. 1 can no longer be accepted\./);
  assert.match(body, /the name "gone" is still owned by the loop/);
  assert.equal(rowOf('coding-workflow').textContent.includes('Change'), false);
  assert.equal(rowOf('ws-skill').textContent.includes('Loop may propose'), false);
  assert.equal(rowOf('ws-skill').textContent.includes('Locked'), true);
  assert.ok(button(rowOf('hand-edit'), 'Change'));
  const controls = [...doc.querySelectorAll('button, a')].map((el) => (el.textContent || '') + (el.getAttribute('href') || ''));
  assert.equal(controls.some((text) => /accept|dismiss|reject|proposal/i.test(text)), false);
  assert.equal(body.includes(DECIDED_HEADING), false, 'an unmounted decisions route still showed Decided');
});

test('a changed row shows changedCause, and an empty cause adds no label', async () => {
  const wrote = "the loop wrote this skill's file, but the decision was not recorded";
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
  assert.deepEqual(badges('blank'), ['Loop may propose']);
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
  assert.equal(rowOf('release-notes').textContent.includes('Loop may propose'), false);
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

const proposal = (over = {}) => ({
  id: 'sprop_open',
  op: 'create',
  kind: 'method',
  name: 'fresh-idea',
  description: 'Use when starting a fresh idea',
  target: '',
  tool: '',
  reason: 'the owner asked twice',
  evidence: { kind: 'repeat', quote: 'do it the same way', date: null },
  createdAt: '2026-11-26T12:00:00Z',
  open: true,
  staleCause: '',
  ...over,
});

const queueOf = () => doc.querySelector('[aria-label="Proposals"]');
const typeReason = (text) => {
  const field = doc.querySelector('textarea[id="dismiss-reason"]') || doc.querySelector('textarea');
  field.value = text;
  field.dispatchEvent(new Ev('input', { bubbles: true }));
};
const typeFile = (text) => {
  const field = fileField();
  field.value = text;
  field.dispatchEvent(new Ev('input', { bubbles: true }));
};
const saveButton = () => button(panel(), 'Save');
const submitDismiss = () => doc.querySelector('[id="skill-dismiss"]').dispatchEvent(new Ev('submit', { bubbles: true }));

test('a queue read is quiet, then a skeleton, then a note, then Retry, then it gives up', () => {
  assert.equal(queueReadPhase(0), 'quiet');
  assert.equal(queueReadPhase(199), 'quiet');
  assert.equal(queueReadPhase(200), 'skeleton');
  assert.equal(queueReadPhase(3999), 'skeleton');
  assert.equal(queueReadPhase(4000), 'noted');
  assert.equal(queueReadPhase(9999), 'noted');
  assert.equal(queueReadPhase(10000), 'retry');
  assert.equal(queueReadPhase(29999), 'retry');
  assert.equal(queueReadPhase(30000), 'gave-up');
});

test('a dismiss answer is the matrix sentence, and a dropped connection is not a failure', () => {
  assert.deepEqual(dismissFailure(new ApiError(0, 'network', 'Cannot reach the NusaShell server.')), { kind: 'unknown' });
  assert.deepEqual(dismissFailure(new ApiError(0, 'timeout', 'The server took too long to answer.')), { kind: 'unknown' });
  assert.deepEqual(dismissFailure(new ApiError(409, 'conflict', ALREADY_DECIDED)), { kind: 'decided' });
  assert.deepEqual(dismissFailure(new ApiError(404, 'not_found', 'no such skill proposal')), { kind: 'gone', message: DISMISS_GONE });
  assert.equal(dismissFailure(new ApiError(400, 'bad_request', 'a dismissal may not open with "superseded:", the reason the pass writes')).message, DISMISS_SUPERSEDED);
  assert.equal(dismissFailure(new ApiError(500, 'internal', 'the skill file was archived because it was still exactly as the loop wrote it, but the decision was not recorded')).message, DISMISS_NOT_RECORDED);
  assert.equal(dismissFailure(new ApiError(400, 'bad_request', 'a dismissal says why')).message, 'a dismissal says why');
  assert.equal(DISMISS_CONFIRM_UNKNOWN.includes('failed'), false);
  assert.equal(dismissedNotice('fresh-idea', true), 'Dismissed fresh-idea. The loop will not propose fresh-idea the same way again for 30 days.');
  assert.equal(dismissedNotice('fresh-idea', false), 'Dismissed fresh-idea.');
  const closed = proposal({ open: false, staleCause: 'the name is already a skill' });
  assert.equal(proposalNoLongerApplies(closed), 'No longer applies: the name is already a skill');
  assert.equal(dismissSheetCopy(proposal(), []).help, DISMISS_READS);
  assert.equal(dismissSheetCopy(closed, []).help, dismissClosedHelper('fresh-idea'));
  assert.equal(dismissSheetCopy(closed, []).help.includes(DISMISS_READS), false);
});

test('an empty queue says nothing is waiting, and it has no dismiss and no accept', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': { data: [] },
  });
  mount();
  await until(() => queueOf()?.textContent.includes(QUEUE_EMPTY), 'the empty queue did not say so');
  assert.equal(queueOf().textContent.includes(DISMISS_READS), false, 'the open helper showed before a sheet, on an empty queue');
  assert.equal(button(doc.body, 'Review'), undefined);
  assert.equal(button(doc.body, 'Dismiss'), undefined);
  assert.equal(button(doc.body, 'Accept'), undefined);
});

test('a slow queue shows its skeleton while the skills list is already on the page', async () => {
  skillsApi({
    'GET /api/skills': page([skill()]),
    'GET /api/skill-proposals': () => new Promise(() => {}),
  });
  mount();
  await until(() => doc.body.textContent.includes('release-notes'), 'the catalog waited for the queue');
  assert.equal(queueOf().querySelector('.skeleton'), null, 'the queue drew a skeleton before its 200ms');
  assert.equal(queueOf().textContent.includes(DISMISS_READS), false);
  // The threshold is the pure phase function's, asserted above; this test owns
  // the wiring. Waited for rather than slept past: a busy runner can fire the
  // 200ms tick after a fixed 260ms sleep has already elapsed.
  await until(() => queueOf().querySelector('.skeleton'), 'the skeleton did not appear once the wait was perceptible', 2000);
  assert.equal(queueOf().textContent.includes(QUEUE_STILL_READING), false, 'the four-second note showed with the skeleton');
  assert.equal(doc.body.textContent.includes('release-notes'), true);
});

test('a queue that fails to load says so, and Retry reads it again', async () => {
  let reads = 0;
  skillsApi({
    'GET /api/skills': page([skill()]),
    'GET /api/skill-proposals': () => {
      reads += 1;
      return [500, { code: 'internal', detail: 'the queue could not be read' }];
    },
  });
  mount();
  await until(() => queueOf()?.textContent.includes(QUEUE_LOAD_FAILED), 'the failed queue was not shown');
  assert.equal(queueOf().textContent.includes('the queue could not be read'), false, 'the queue showed the server detail instead of its sentence');
  assert.equal(doc.body.textContent.includes('release-notes'), true, 'the catalog was dropped because the queue failed');
  assert.equal(button(doc.body, 'Accept'), undefined);
  button(queueOf(), 'Retry').click();
  await until(() => reads >= 2, 'Retry did not read the queue again');
});

test('a proposal that is not open shows its cause and can only be dismissed', async () => {
  skillsApi({
    'GET /api/skills': page([skill({ name: 'fresh-idea', pending: 1 })], { pending: 2, pendingStale: 1 }),
    'GET /api/skill-proposals': {
      data: [
        proposal(),
        proposal({ id: 'sprop_taken', op: 'patch', name: 'release-notes', open: false, staleCause: 'the owner moved it to Only you since it was proposed.' }),
      ],
    },
  });
  mount();
  await until(() => queueOf()?.textContent.includes('No longer applies: the owner moved it to Only you since it was proposed.'), 'the closed proposal did not give its cause');
  assert.equal(button(doc.body, 'Accept'), undefined, 'accept was offered');
  assert.ok(rowControl('release-notes'));
  assert.equal(button(rowOf('release-notes'), 'Dismiss'), undefined, 'Dismiss was on the row instead of inside the panel');
  assert.equal(rowOf('fresh-idea').textContent.includes(DISMISS_READS), false, 'the open helper was on the row');
  rowControl('release-notes').click();
  await until(() => doc.querySelector('textarea'), 'the dismiss sheet did not open');
  assert.ok(button(panel() || doc.body, 'Dismiss'), 'Dismiss was missing inside the panel');
  const help = doc.querySelector('[id="dismiss-help"]').textContent;
  assert.equal(help, dismissClosedHelper('release-notes'));
  assert.equal(help.includes(DISMISS_READS), false);
  assert.match(doc.body.textContent, /Dismissing leaves the file as it is/);
  assert.equal(doc.querySelector('button[type="submit"]').hasAttribute('disabled'), true, 'Dismiss was active with no reason');
});

test('an open proposal needs a reason, and a reason the loop reserves is reworded', async () => {
  skillsApi({
    'GET /api/skills': page([skill({ name: 'fresh-idea' })], { pending: 3, pendingStale: 0 }),
    'GET /api/skill-proposals': { data: [proposal()] },
    'POST /api/skill-proposals/': [400, { code: 'bad_request', detail: 'a dismissal may not open with "superseded:", the reason the pass writes for the proposals it retires' }],
  });
  mount();
  await until(() => doc.body.textContent.includes(QUEUE_PAUSED), 'three open proposals did not pause the queue');
  await until(() => rowOf('fresh-idea')?.textContent.includes(LEFTOVER_ROW), 'a create whose file is already on disk did not say so');
  rowControl('fresh-idea').click();
  await until(() => doc.querySelector('[id="dismiss-help"]')?.textContent === DISMISS_READS, 'the open sheet did not say the loop reads the reason');
  assert.match(doc.body.textContent, /Dismissing moves fresh-idea's file to the archive only if it is still exactly what the loop wrote/);
  const submit = doc.querySelector('button[type="submit"]');
  assert.equal(submit.hasAttribute('disabled'), true);
  typeReason('   ');
  await sleep(20);
  assert.equal(doc.querySelector('button[type="submit"]').hasAttribute('disabled'), true, 'a blank reason was accepted');
  typeReason('superseded: the owner says so');
  await until(() => !doc.querySelector('button[type="submit"]').hasAttribute('disabled'), 'a written reason left Dismiss disabled');
  submitDismiss();
  await until(() => doc.body.textContent.includes(DISMISS_SUPERSEDED), 'the reserved prefix was not sent back to be reworded');
  assert.equal(doc.querySelector('textarea').value, 'superseded: the owner says so', 'the reason was dropped');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false);
});

test('a dismiss the server already recorded is finished, without an error', async () => {
  let rows = [proposal()];
  skillsApi({
    'GET /api/skills': page([skill({ name: 'fresh-idea' })]),
    'GET /api/skill-proposals': () => ({ data: rows }),
    'POST /api/skill-proposals/': () => {
      rows = [];
      return [409, { code: 'conflict', detail: ALREADY_DECIDED }];
    },
  });
  mount();
  await until(() => rowOf('fresh-idea') && rowControl('fresh-idea'), 'the proposal was not listed');
  rowControl('fresh-idea').click();
  await until(() => doc.querySelector('textarea'), 'the sheet did not open');
  typeReason('already handled');
  await until(() => !doc.querySelector('button[type="submit"]').hasAttribute('disabled'), 'Dismiss stayed disabled');
  submitDismiss();
  const confirmed = 'Dismissed fresh-idea. The loop will not propose fresh-idea the same way again for 30 days.';
  await until(() => state.toasts[0]?.message === confirmed, 'a proposal already decided was not confirmed');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false, 'an already-decided proposal was reported as an error');
  assert.equal(doc.body.textContent.includes(ALREADY_DECIDED), false, 'the 409 sentence was shown as an error');
  await until(() => !queueOf().textContent.includes('Use when starting a fresh idea'), 'the decided proposal stayed in the queue');
});

test('a dismiss that gets no answer reloads, and a row that remains was not dismissed yet', async () => {
  let reads = 0;
  let release;
  skillsApi({
    'GET /api/skills': page([skill({ name: 'fresh-idea' })]),
    'GET /api/skill-proposals': (call) => {
      if (String(call.url).includes('/skill-proposals/')) return { id: 'sprop_open' };
      reads += 1;
      if (reads > 1) return new Promise((resolve) => { release = () => resolve({ data: [proposal()] }); });
      return { data: [proposal()] };
    },
    'POST /api/skill-proposals/': () => { throw new TypeError('Failed to fetch'); },
  });
  mount();
  await until(() => rowOf('fresh-idea') && rowControl('fresh-idea'), 'the proposal was not listed');
  rowControl('fresh-idea').click();
  await until(() => doc.querySelector('textarea'), 'the sheet did not open');
  typeReason('try this');
  await until(() => !doc.querySelector('button[type="submit"]').hasAttribute('disabled'), 'Dismiss stayed disabled');
  submitDismiss();
  await until(() => [...doc.querySelectorAll('p')].some((p) => p.textContent === DISMISS_CONFIRM_UNKNOWN), 'the unknown outcome was not stated');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false, 'a dropped connection was shown as an error');
  assert.equal(doc.body.textContent.includes(MOVE_UNKNOWN), false, 'the level-move sentence was used for a dismiss');
  release();
  await until(() => [...doc.querySelectorAll('p')].some((p) => p.textContent === DISMISS_NOT_YET), 'a row that survived the reload was treated as dismissed');
  assert.equal(doc.querySelector('textarea').value, 'try this', 'the reason was cleared');
  assert.equal(state.toasts.some((t) => t.message?.startsWith('Dismissed')), false, 'a dismiss that did not land was confirmed');
});
test('a dismiss that gets no answer, and whose row is gone, was recorded', async () => {
  let reads = 0;
  let release;
  skillsApi({
    'GET /api/skills': page([skill()]),
    'GET /api/skill-proposals': (call) => {
      if (String(call.url).includes('/skill-proposals/')) return { id: 'sprop_open' };
      reads += 1;
      if (reads > 1) return new Promise((resolve) => { release = () => resolve({ data: [] }); });
      return { data: [proposal()] };
    },
    'POST /api/skill-proposals/': () => { throw new TypeError('Failed to fetch'); },
  });
  mount();
  await until(() => rowOf('fresh-idea') && rowControl('fresh-idea'), 'the proposal was not listed');
  rowControl('fresh-idea').click();
  await until(() => doc.querySelector('textarea'), 'the sheet did not open');
  typeReason('try this');
  await until(() => !doc.querySelector('button[type="submit"]').hasAttribute('disabled'), 'Dismiss stayed disabled');
  submitDismiss();
  await until(() => release, 'the reload did not start');
  release();
  const confirmed = 'Dismissed fresh-idea. The loop will not propose fresh-idea the same way again for 30 days.';
  await until(() => state.toasts[0]?.message === confirmed, 'a row that left after the drop was not confirmed');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false);
});

test('a lapsed session keeps the dismiss reason and opens the sheet again, without sending it', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': { data: [proposal()] },
    'POST /api/skill-proposals/': [401, { code: 'unauthenticated', detail: 'sign in' }],
  });
  mount();
  await until(() => rowOf('fresh-idea') && rowControl('fresh-idea'), 'the proposal was not listed');
  rowControl('fresh-idea').click();
  await until(() => doc.querySelector('textarea'), 'the sheet did not open');
  typeReason('keep this');
  await until(() => !doc.querySelector('button[type="submit"]').hasAttribute('disabled'), 'Dismiss stayed disabled');
  submitDismiss();
  await until(() => dismissDraft('sprop_open') === 'keep this', 'the reason was not kept');
  assert.equal(state.toasts.some((t) => t.kind === 'error'), false, 'a lapsed session was shown as a failed dismiss');
  assert.equal(calls.filter((call) => call.method === 'POST').length, 1);
  render(null, host);
  mount();
  // The stub textarea keeps the controlled value on the attribute. A browser
  // keeps it on the property. Either one is the reason the owner typed.
  await until(() => {
    const field = doc.querySelector('textarea');
    return field && (field.value === 'keep this' || field.getAttribute('value') === 'keep this');
  }, 'the sheet did not open again with the reason');
  assert.equal(calls.filter((call) => call.method === 'POST').length, 1, 'the page sent the dismissal on its own');
});

const FILE = '---\nname: fresh-idea\n---\nDo the thing.\n';
const readDoc = (over = {}) => ({
  id: 'sprop_open', op: 'create', kind: 'method', name: 'fresh-idea', target: '',
  root: 'nusashell', level: 'agent', description: 'Use when starting a fresh idea',
  file: FILE, digest: 'dig-1', evidence: { kind: 'repeat', quote: 'seen in the read' },
  reason: 'the owner asked twice', open: true, staleCause: '', unreadable: false,
  ...over,
});
const routeProposals = (list, read) => (call) => (
  String(call.url).includes('/skill-proposals/') ? (typeof read === 'function' ? read(call) : read) : (typeof list === 'function' ? list(call) : list)
);
const panel = () => doc.querySelector('[id="proposal-panel"]');
const acceptButton = () => button(doc.body, 'Accept') || button(doc.body, 'Accepting…');
const fileField = () => panel()?.querySelector('textarea[id="proposal-file"]');
const fileHolds = (text) => {
  const field = fileField();
  if (!field) return false;
  // Stub DOM: Preact keeps the controlled value on the attribute; a browser
  // keeps it on the property. Either one is the bytes on screen.
  return field.value === text || field.getAttribute('value') === text;
};
const openRow = async (name = 'fresh-idea') => {
  await until(() => rowOf(name) && rowControl(name), 'the proposal was not listed');
  rowControl(name).click();
};

test('the proposal read uses the queue clock and names the accept outcome', () => {
  assert.equal(proposalReadLine('quiet'), '');
  assert.equal(proposalReadLine('skeleton'), '');
  assert.equal(proposalReadLine('noted'), 'Reading the proposal.');
  assert.equal(proposalReadLine('retry'), 'Still reading the proposal.');
  assert.equal(proposalReadLine('gave-up'), READ_FAILED);
  assert.equal(acceptWaitNote(9999), '');
  assert.equal(acceptWaitNote(10000), 'Still writing. The file may already be on disk.');
  assert.equal(acceptedNotice('fresh-idea', 'agent'), 'Accepted fresh-idea. The loop may change it from now on.');
  assert.equal(acceptedNotice('fresh-idea', 'user'), 'Accepted fresh-idea. It stays yours; the loop may not change it.');
});

test('Accept is absent until the whole file is on screen, then a create can choose who changes it', async () => {
  let release;
  let rows = [proposal()];
  let decided = false;
  skillsApi({
    'GET /api/skills': () => page(decided ? [skill({ name: 'written-skill', level: 'user' })] : []),
    'GET /api/skill-proposals': routeProposals(
      () => ({ data: rows }),
      () => new Promise((resolve) => { release = () => resolve(readDoc()); }),
    ),
    'POST /api/skill-proposals/': () => { rows = []; decided = true; return [204, null]; },
  });
  mount();
  await until(() => rowOf('fresh-idea') && rowControl('fresh-idea'), 'the proposal was not listed');
  assert.equal(acceptButton(), undefined, 'Accept was on the row');
  assert.equal(button(rowOf('fresh-idea'), 'Dismiss'), undefined, 'Dismiss opened the panel from the row');
  rowControl('fresh-idea').click();
  await until(() => doc.querySelector('textarea'), 'the panel did not open');
  assert.equal(acceptButton(), undefined, 'Accept was offered before the file');
  assert.equal(doc.body.textContent.includes(FILE), false);
  release();
  await until(() => acceptButton() && fileHolds(FILE), 'Accept did not appear with the file');
  assert.equal(doc.body.textContent.includes(ACCEPT_BODY), true);
  assert.equal(doc.body.textContent.includes(ACCEPT_WRITES), true);
  assert.equal(doc.body.textContent.includes('New skill'), true);
  // Header level is fixed from the proposal; the accept radio chooses who
  // may change it afterwards and does not rewrite the header.
  assert.equal(doc.body.textContent.includes('root nusashell · level agent · method'), true);
  assert.equal(doc.body.textContent.includes(ACCEPT_WHO), true);
  assert.equal(doc.body.textContent.includes('The loop (agent)'), true);
  assert.equal(doc.querySelector('input[value="agent"]').hasAttribute('checked'), true, 'the loop was not the preselected choice');
  assert.ok(fileField(), 'the editable file was missing');
  doc.querySelector('input[value="user"]').dispatchEvent(new Ev('change', { bubbles: true }));
  await until(() => doc.querySelector('input[value="user"]').hasAttribute('checked'), 'the level choice did not stick');
  assert.equal(doc.body.textContent.includes('root nusashell · level agent · method'), true, 'the header must stay the proposal level');
  acceptButton().click();
  await until(() => calls.some((call) => call.method === 'POST'), 'accept was not sent');
  assert.deepEqual(calls.find((call) => call.method === 'POST').body, { action: 'accept', digest: 'dig-1', level: 'user' });
  await until(() => state.toasts[0]?.message === acceptedNotice('fresh-idea', 'user'), 'the toast did not name the skill and who may change it');
  await until(() => !queueOf().textContent.includes('fresh-idea'), 'the accepted proposal stayed in the queue');
  await until(() => doc.body.textContent.includes('written-skill'), 'the catalog was not reloaded');
});

test('a patch accept sends the digest and no level choice', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals(
      { data: [proposal({ op: 'patch', target: 'release-notes' })] },
      readDoc({ op: 'patch', target: 'release-notes', digest: 'dig-patch' }),
    ),
    'POST /api/skill-proposals/': [204, null],
  });
  mount();
  await openRow();
  await until(() => acceptButton(), 'Accept did not appear');
  assert.equal(doc.body.textContent.includes('Change to release-notes'), true);
  assert.equal(doc.body.textContent.includes(ACCEPT_WHO), false, 'a patch offered the level choice');
  acceptButton().click();
  await until(() => calls.some((call) => call.method === 'POST'), 'accept was not sent');
  assert.deepEqual(calls.find((call) => call.method === 'POST').body, { action: 'accept', digest: 'dig-patch' });
  await until(() => state.toasts[0]?.message === acceptedNotice('fresh-idea', 'agent'), 'the toast did not keep the loop as the one who may change it');
});

test('a rejected accept keeps the text, blocks Accept, and Read it again restores a fresh digest', async () => {
  let reads = 0;
  let posts = 0;
  const rows = [proposal()];
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals(
      () => ({ data: rows }),
      () => {
        reads += 1;
        if (reads === 1) return readDoc({ file: 'ONE\n', digest: 'dig-1' });
        return readDoc({ file: 'TWO\n', digest: 'dig-2' });
      },
    ),
    'POST /api/skill-proposals/': (call) => {
      posts += 1;
      if (posts === 1) return [409, { code: 'conflict', detail: 'the digest no longer matches' }];
      rows.length = 0;
      assert.equal(call.body.digest, 'dig-2');
      return [204, null];
    },
  });
  mount();
  await openRow();
  await until(() => fileHolds('ONE\n') && acceptButton(), 'the first file was not shown');
  acceptButton().click();
  await until(() => doc.body.textContent.includes(EDIT_STALE), 'the stale sentence was missing');
  assert.equal(acceptButton(), undefined, 'Accept stayed up on a digest the owner has not seen');
  assert.equal(fileHolds('ONE\n'), true, 'the file the owner already read was taken away');
  assert.ok(button(panel(), 'Read it again'), 'Read it again was missing');
  assert.ok(rowOf('fresh-idea'), 'the row left on a 409');
  button(panel(), 'Read it again').click();
  await until(() => fileHolds('TWO\n') && acceptButton(), 'Accept did not return with the new file');
  acceptButton().click();
  await until(() => state.toasts[0]?.message === acceptedNotice('fresh-idea', 'agent'), 'the second accept was not recorded');
});

test('a budget conflict shows the overage number and leaves the proposal', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals({ data: [proposal()] }, readDoc()),
    'POST /api/skill-proposals/': [409, { code: 'conflict', detail: 'over by 1,234 bytes', overage: 1234 }],
  });
  mount();
  await openRow();
  await until(() => acceptButton(), 'Accept did not appear');
  acceptButton().click();
  await until(() => doc.body.textContent.includes('1234'), 'the overage number was not shown');
  assert.equal(doc.body.textContent.includes(ACCEPT_BUDGET), true);
  assert.equal(fileHolds(FILE), true, 'the file left the screen');
  assert.ok(acceptButton(), 'Accept was removed after nothing was written');
  assert.ok(rowOf('fresh-idea'), 'the row left');
});

test('a written file whose decision was not recorded stays open so Accept can finish it', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals({ data: [proposal()] }, readDoc()),
    'POST /api/skill-proposals/': [500, { code: 'internal', detail: 'the decision row failed' }],
  });
  mount();
  await openRow();
  await until(() => acceptButton(), 'Accept did not appear');
  acceptButton().click();
  await until(() => doc.body.textContent.includes(ACCEPT_UNRECORDED), 'the panel did not say the file was written');
  assert.equal(fileHolds(FILE), true, 'the body the owner read was taken away');
  assert.ok(acceptButton(), 'Accept was gone, so the decision cannot be finished');
  assert.ok(rowOf('fresh-idea'));
  assert.equal(state.toasts.some((t) => t.message?.startsWith('Accepted')), false);
});

test('an unreadable proposal shows the cause, no file, and Dismiss only', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals(
      { data: [proposal()] },
      readDoc({ unreadable: true, unreadableCause: 'the renderer stopped', file: undefined, digest: undefined }),
    ),
  });
  mount();
  await openRow();
  await until(() => doc.body.textContent.includes(READ_UNREADABLE), 'the unreadable state was not shown');
  assert.equal(doc.body.textContent.includes('the renderer stopped'), true);
  assert.equal(doc.body.textContent.includes(FILE), false, 'an unreadable proposal showed a file');
  assert.equal(acceptButton(), undefined, 'Accept was offered for a file that was not rendered');
  assert.ok(doc.querySelector('textarea'), 'Dismiss was removed');
});

test('a missing proposal closes the panel and leaves the queue', async () => {
  let missing = false;
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals(
      () => ({ data: missing ? [] : [proposal()] }),
      () => { missing = true; return [404, { code: 'not_found', detail: 'no such route' }]; },
    ),
  });
  mount();
  await openRow();
  await until(() => doc.body.textContent.includes(READ_GONE), 'the missing proposal was not said');
  await until(() => !panel(), 'the panel stayed open');
  await until(() => !rowOf('fresh-idea'), 'the row stayed in the queue');
  assert.equal(doc.body.textContent.includes('Who may change each skill'), true, 'a missing proposal hid the Skills page');
  assert.equal(skillsRouteState(), 'offered');
});

test('a read the server has not mounted is the same absent Skills page, not a missing proposal', async () => {
  skillsApi({
    'GET /api/skills': page([skill()]),
    'GET /api/skill-proposals': routeProposals(
      { data: [proposal()] },
      [404, { code: 'route_not_mounted', detail: 'no such route' }],
    ),
  });
  mountSettings();
  await until(() => doc.body.textContent.includes('Who may change each skill'), 'the page did not open');
  await openRow();
  await until(() => skillsRouteState() === 'missing', 'the unmounted read did not take the skills route down');
  await until(() => state.route.section === 'providers', 'the page stayed on Skills');
  assert.equal(skillsNavLink(), false);
  assert.equal(doc.body.textContent.includes('Who may change each skill'), false);
  assert.equal(doc.body.textContent.includes(READ_GONE), false, 'an unmounted route was told as a missing proposal');
  assert.equal(doc.body.textContent.includes('Could not load skills'), false);
});

test('Escape closes the panel and returns focus to the row', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals({ data: [proposal()] }, readDoc()),
  });
  mount();
  await until(() => rowOf('fresh-idea') && rowControl('fresh-idea'), 'the proposal was not listed');
  rowControl('fresh-idea').click();
  await until(() => panel() && doc.activeElement === panel(), 'focus did not move into the panel');
  const ev = new Ev('keydown');
  ev.key = 'Escape';
  doc.dispatchEvent(ev);
  await until(() => !panel(), 'Escape left the panel open');
  await until(() => doc.activeElement === rowControl('fresh-idea'), 'focus did not return to the row');
});

test('a failed read says why and Retry reads it again', async () => {
  let reads = 0;
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals(
      { data: [proposal()] },
      () => {
        reads += 1;
        if (reads === 1) return [500, { code: 'internal', detail: 'the renderer did not answer' }];
        return readDoc();
      },
    ),
  });
  mount();
  await openRow();
  await until(() => doc.body.textContent.includes(READ_FAILED), 'the failed read was not shown');
  assert.equal(doc.body.textContent.includes('the renderer did not answer'), true);
  assert.equal(acceptButton(), undefined);
  button(panel(), 'Retry').click();
  await until(() => acceptButton() && fileHolds(FILE), 'Retry did not show the file');
});

test('a slow read shows the skeleton and no Accept', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals({ data: [proposal()] }, () => new Promise(() => {})),
  });
  mount();
  await openRow();
  await until(() => panel()?.querySelector('.skeleton'), 'the slow read did not show a skeleton', 2000);
  assert.equal(acceptButton(), undefined, 'Accept was offered while the file was still being read');
  assert.equal(doc.body.textContent.includes(FILE), false);
});

test('a proposal that is no longer open closes the editor and names that it is not waiting', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals(
      { data: [proposal()] },
      [409, { code: 'conflict', detail: 'the target moved' }],
    ),
    'GET /api/skill-decisions': { data: [] },
  });
  mount();
  await openRow();
  await until(() => !panel(), 'the editor stayed open for a proposal that is no longer waiting');
  await until(() => state.toasts.some((t) => t.message === EDIT_NOT_PENDING), 'the not-pending sentence was missing');
  assert.equal(acceptButton(), undefined, 'Accept was offered for a proposal that is no longer open');
});

test('the mode strip shows the saved value, its sentence, and the restart line', async () => {
  skillsApi({
    'GET /api/settings': { skills: { improvement: 'suggest' }, models: { utility: { model: 'm' } } },
    'GET /api/skills': page([skill()]),
  });
  mount();
  await until(() => doc.body.textContent.includes(MODE_SENTENCE.suggest), 'the mode sentence was missing');
  assert.match(doc.body.textContent, new RegExp(MODE_SAVED.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
  assert.equal(doc.body.textContent.includes(MODE_NO_MODEL), false);
  const selected = [...doc.querySelectorAll('[role="radio"]')].find((el) => el.getAttribute('aria-checked') === 'true');
  assert.equal(selected?.textContent, 'Suggest');
});

test('suggest without a utility model says no proposal can be generated', async () => {
  skillsApi({
    'GET /api/settings': { skills: { improvement: 'suggest' }, models: { utility: { model: '' } } },
    'GET /api/skills': page([]),
  });
  mount();
  await until(() => doc.body.textContent.includes(MODE_NO_MODEL), 'the missing-model line was absent');
  assert.equal(doc.body.textContent.includes(MODE_SENTENCE.off), false);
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
  assert.equal(doc.body.textContent.includes(MODE_SAVED), false);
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

test('choosing a mode writes skills.improvement and keeps the restart sentence', async () => {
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
  await until(() => button(doc.body, 'Suggest'), 'mode control missing');
  button(doc.body, 'Suggest').click();
  await until(() => calls.some((c) => c.method === 'PATCH'), 'no settings write');
  const patch = calls.find((c) => c.method === 'PATCH');
  assert.deepEqual(patch.body, { values: { 'skills.improvement': 'suggest' } });
  await until(() => state.toasts[0]?.message === MODE_SAVED, 'restart toast missing');
  assert.equal(doc.querySelector('[role="radiogroup"] [aria-checked="true"]')?.textContent, 'Suggest');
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
  assert.match(doc.body.textContent, /Other skills and the proposals queue are untouched/);
  assert.ok(dialogButton('Keep'));
  dialogButton('Delete').click();
  await until(() => calls.some((c) => c.method === 'DELETE'), 'delete not sent');
  const del = calls.find((c) => c.method === 'DELETE');
  assert.equal(del.url, '/api/skills/release-notes');
  assert.deepEqual(del.body, { digest: 'd1' });
  await until(() => state.toasts.some((t) => t.message === 'Deleted release-notes.') && rowOf('other') && !rowOf('release-notes'), 'row did not leave without reload');
});

test('a 404 delete treats the skill as already gone', async () => {
  skillsApi({
    'GET /api/skills': page([skill()]),
    'DELETE /api/skills/': [404, { code: 'not_found', detail: 'unknown' }],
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

test('Decided shows newest-first rows, empty, and never the empty sentence on error', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-decisions': {
      data: [
        { id: '1', decision: 'accepted', op: 'create', name: 'new-one', target: '', level: 'agent', reason: '', edited: false, decidedAt: '2026-11-28T12:00:00Z', createdAt: '2026-11-28T11:00:00Z' },
        { id: '2', decision: 'dismissed', op: 'patch', name: 'old-one', target: 'old-one', level: '', reason: 'not useful', edited: false, decidedAt: '2026-11-27T12:00:00Z', createdAt: '2026-11-27T11:00:00Z' },
        { id: '3', decision: 'accepted', op: 'create', name: 'tweaked', target: '', level: 'user', reason: '', edited: true, decidedAt: '2026-11-26T12:00:00Z', createdAt: '2026-11-26T11:00:00Z' },
      ],
    },
  });
  mount();
  await until(() => doc.body.textContent.includes('Accepted new-one'), 'decided rows missing');
  assert.match(doc.body.textContent, /Dismissed old-one/);
  assert.match(doc.body.textContent, /not useful/);
  assert.match(doc.body.textContent, /Accepted tweaked · edited/);
  assert.match(doc.body.textContent, /The most recent decisions/);
  const titles = [...doc.querySelectorAll('section[aria-label="Decided"] li .font-medium')].map((el) => el.textContent);
  assert.deepEqual(titles, ['Accepted new-one', 'Dismissed old-one', 'Accepted tweaked · edited']);

  render(null, host);
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-decisions': { data: [] },
  });
  mount();
  await until(() => doc.body.textContent.includes(DECIDED_EMPTY), 'empty sentence missing');

  render(null, host);
  skillsApi({
    'GET /api/skills': page([skill()]),
    'GET /api/skill-decisions': [500, { code: 'internal', detail: 'store down' }],
  });
  mount();
  await until(() => doc.body.textContent.includes(DECIDED_FAILED), 'error missing');
  assert.equal(doc.body.textContent.includes(DECIDED_EMPTY), false, 'empty sentence appeared on a failed read');
  assert.match(doc.body.textContent, /store down/);
});

test('editing a proposal saves the exact bytes and Accept sends the new digest', async () => {
  const edited = '---\nname: fresh-idea\ndescription: tweaked\n---\nbody\n';
  let current = readDoc();
  const rows = [proposal()];
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals(
      () => ({ data: rows }),
      () => current,
    ),
    'PATCH /api/skill-proposals/': (call) => {
      assert.deepEqual(call.body, { digest: 'dig-1', file: edited });
      current = readDoc({ file: edited, digest: 'dig-edit' });
      return current;
    },
    'POST /api/skill-proposals/': (call) => {
      assert.deepEqual(call.body, { action: 'accept', digest: 'dig-edit', level: 'agent' });
      rows.length = 0;
      return [204, null];
    },
  });
  mount();
  await openRow();
  await until(() => fileHolds(FILE) && acceptButton(), 'the file was not shown');
  assert.equal(doc.body.textContent.includes(skillFileByteLabel(FILE)), true, 'the byte count was missing');
  assert.ok(saveButton()?.hasAttribute('disabled'), 'Save was offered for unchanged bytes');
  typeFile(edited);
  await until(() => doc.body.textContent.includes(EDIT_UNSAVED), 'the unsaved sentence was missing');
  assert.equal(acceptButton(), undefined, 'Accept stayed up with unsaved changes');
  assert.equal(saveButton()?.hasAttribute('disabled'), false, 'Save stayed disabled while dirty');
  saveButton().click();
  await until(() => doc.body.textContent.includes(EDIT_SAVED), 'the saved sentence was missing');
  await until(() => acceptButton(), 'Accept did not return after save');
  assert.equal(fileHolds(edited), true);
  acceptButton().click();
  await until(() => state.toasts[0]?.message === acceptedNotice('fresh-idea', 'agent'), 'accept did not use the edited digest');
});

test('an invalid save keeps the edited text and leaves the proposal unchanged', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals({ data: [proposal()] }, readDoc()),
    'PATCH /api/skill-proposals/': [400, { code: 'invalid_argument', detail: 'frontmatter name must match the skill' }],
  });
  mount();
  await openRow();
  await until(() => fileHolds(FILE), 'the file was not shown');
  const broken = '---\nname: other\n---\n';
  typeFile(broken);
  await until(() => doc.body.textContent.includes(EDIT_UNSAVED) && !saveButton()?.hasAttribute('disabled'), 'Save stayed disabled');
  saveButton().click();
  await until(() => doc.body.textContent.includes('frontmatter name must match the skill'), 'the server sentence was missing');
  assert.equal(doc.body.textContent.includes(EDIT_INVALID_TAIL), true);
  assert.equal(fileHolds(broken), true, 'the edited text was cleared');
  assert.equal(doc.body.textContent.includes(EDIT_SAVED), false);
  assert.equal(acceptButton(), undefined, 'Accept was offered after a failed save');
});

test('a stale save offers Read it again and Keep my text without overwriting the draft', async () => {
  let reads = 0;
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals(
      { data: [proposal()] },
      () => {
        reads += 1;
        if (reads === 1) return readDoc({ file: 'ONE\n', digest: 'dig-1' });
        return readDoc({ file: 'SERVER\n', digest: 'dig-2' });
      },
    ),
    'PATCH /api/skill-proposals/': [409, { code: 'conflict', detail: 'the digest no longer matches' }],
  });
  mount();
  await openRow();
  await until(() => fileHolds('ONE\n'), 'the file was not shown');
  typeFile('MINE\n');
  await until(() => doc.body.textContent.includes(EDIT_UNSAVED) && !saveButton()?.hasAttribute('disabled'), 'Save stayed disabled');
  saveButton().click();
  await until(() => doc.body.textContent.includes(EDIT_STALE), 'the stale sentence was missing');
  assert.equal(fileHolds('MINE\n'), true, 'a stale save overwrote the owner text');
  assert.ok(button(panel(), 'Read it again'));
  assert.ok(button(panel(), 'Keep my text'));
  assert.equal(acceptButton(), undefined);
  button(panel(), 'Keep my text').click();
  assert.equal(fileHolds('MINE\n'), true);
  assert.equal(acceptButton(), undefined, 'Keep my text unblocked Accept');
  button(panel(), 'Read it again').click();
  // Dirty Read it again asks once before replacing.
  await until(() => state.confirm?.confirm === 'Read it again' || dialogButton('Read it again'), 'the reread confirm did not open');
  if (state.confirm) { state.confirm.resolve(true); state.confirm = null; emit(); }
  else dialogButton('Read it again').click();
  await until(() => fileHolds('SERVER\n') && acceptButton(), 'Read it again did not restore the server bytes');
});

test('closing with unsaved changes asks once, and Discard restores the last saved bytes', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals({ data: [proposal()] }, readDoc()),
  });
  mount();
  await openRow();
  await until(() => fileHolds(FILE), 'the file was not shown');
  typeFile('draft-only\n');
  await until(() => doc.body.textContent.includes(EDIT_UNSAVED), 'dirty state missing');
  button(panel(), 'Close').click();
  await until(() => dialogButton(EDIT_KEEP), 'the discard dialog did not open');
  dialogButton(EDIT_KEEP).click();
  await until(() => !dialogButton(EDIT_KEEP) && panel() && fileHolds('draft-only\n'), 'Keep editing closed the panel');
  button(panel(), 'Close').click();
  await until(() => dialogButton(EDIT_DISCARD), 'Discard was missing');
  dialogButton(EDIT_DISCARD).click();
  await until(() => fileHolds(FILE) && !doc.body.textContent.includes(EDIT_UNSAVED), 'Discard did not restore the baseline');
  assert.ok(panel(), 'Discard closed the panel');
});

test('a proposal decided elsewhere names the outcome when history has it', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals(
      { data: [proposal()] },
      [409, { code: 'conflict', detail: 'already decided' }],
    ),
    'GET /api/skill-decisions': {
      data: [{ id: 'sprop_open', decision: 'accepted', op: 'create', name: 'fresh-idea', target: '', level: 'agent', reason: '', edited: false, decidedAt: '2026-11-28T12:00:00Z', createdAt: '2026-11-28T11:00:00Z' }],
    },
  });
  mount();
  await openRow();
  await until(() => !panel(), 'the editor stayed open');
  await until(() => state.toasts.some((t) => t.message === 'It was accepted'), 'the accepted outcome was not named');
});

test('Dismiss refreshes the Decided list without a remount', async () => {
  let rows = [proposal()];
  let decisions = [];
  let decisionReads = 0;
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals(() => ({ data: rows }), readDoc()),
    'GET /api/skill-decisions': () => {
      decisionReads += 1;
      return { data: decisions };
    },
    'POST /api/skill-proposals/': () => {
      rows = [];
      decisions = [{
        id: 'sprop_open', decision: 'dismissed', op: 'create', name: 'fresh-idea',
        target: '', level: 'agent', reason: 'not useful', edited: false,
        decidedAt: '2026-11-29T12:00:00Z', createdAt: '2026-11-28T11:00:00Z',
      }];
      return [204, null];
    },
  });
  mount();
  await until(() => decisionReads >= 1 && doc.body.textContent.includes(DECIDED_EMPTY), 'Decided did not start empty');
  const readsBefore = decisionReads;
  await openRow();
  await until(() => doc.querySelector('textarea[id="dismiss-reason"]'), 'the dismiss field did not appear');
  typeReason('not useful');
  await until(() => !doc.querySelector('button[type="submit"]').hasAttribute('disabled'), 'Dismiss stayed disabled');
  submitDismiss();
  await until(() => doc.body.textContent.includes('Dismissed fresh-idea'), 'Decided did not show the dismissal without a reload');
  assert.ok(decisionReads > readsBefore, 'skillDecisions was not read again after Dismiss');
});

test('a proposal row is one control, named for the action it performs', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals(
      { data: [proposal(), proposal({ id: 'sprop_two', name: 'second-idea', description: 'Use when starting a second idea' })] },
      readDoc(),
    ),
  });
  mount();
  await until(() => rowControl('fresh-idea') && rowControl('second-idea'), 'the proposals were not listed');

  // One tab stop per row: a single button, with no control inside it, and no
  // stray role=button surface standing beside it.
  const controlsIn = (root) => ['button', '[tabindex="0"]', 'a', 'input', 'textarea', 'select']
    .flatMap((sel) => [...root.querySelectorAll(sel)])
    .filter((el, i, all) => all.indexOf(el) === i);
  for (const name of ['fresh-idea', 'second-idea']) {
    const row = rowOf(name);
    assert.equal(row.querySelectorAll('[role="button"]').length, 0, `${name} kept a second button role`);
    const controls = controlsIn(row);
    assert.equal(controls.length, 1, `${name} spent ${controls.length} tab stops`);
    assert.equal(controls[0], rowControl(name), `${name}'s control is not the row`);
    assert.equal(controls[0].querySelectorAll('button').length + controls[0].querySelectorAll('input').length + controls[0].querySelectorAll('textarea').length + controls[0].querySelectorAll('select').length + controls[0].querySelectorAll('[tabindex="0"]').length, 0, `${name} nests a control inside its control`);
    assert.equal(controls[0].getAttribute('aria-label'), `Review ${name}`, `${name} does not name the action`);
  }
  assert.equal(button(rowOf('fresh-idea'), 'Dismiss'), undefined, 'Dismiss was the opener again');

  rowControl('fresh-idea').click();
  await until(() => panel(), 'the row control did not open the panel');
  assert.ok(button(panel(), 'Dismiss'), 'Dismiss was missing inside the panel');
  assert.equal(rowControl('fresh-idea'), undefined, 'the row stayed a control while its panel was open');
});

test('Escape and Close both return focus to the row that opened the panel', async () => {
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals({ data: [proposal()] }, readDoc()),
  });
  mount();
  await until(() => rowControl('fresh-idea'), 'the proposal was not listed');

  // Escape.
  rowControl('fresh-idea').click();
  await until(() => panel() && doc.activeElement === panel(), 'focus did not move into the panel');
  const esc = new Ev('keydown');
  esc.key = 'Escape';
  doc.dispatchEvent(esc);
  await until(() => !panel(), 'Escape left the panel open');
  await until(() => doc.activeElement === rowControl('fresh-idea'), 'Escape did not return focus to the row');

  // Close.
  rowControl('fresh-idea').click();
  await until(() => panel() && doc.activeElement === panel(), 'focus did not move into the panel again');
  button(panel(), 'Close').click();
  await until(() => !panel(), 'Close left the panel open');
  await until(() => doc.activeElement === rowControl('fresh-idea'), 'Close did not return focus to the row');
});

test('Accept refreshes the Decided list without a remount', async () => {
  let rows = [proposal()];
  let decisions = [];
  let decisionReads = 0;
  skillsApi({
    'GET /api/skills': page([]),
    'GET /api/skill-proposals': routeProposals(() => ({ data: rows }), readDoc()),
    'GET /api/skill-decisions': () => {
      decisionReads += 1;
      return { data: decisions };
    },
    'POST /api/skill-proposals/': () => {
      rows = [];
      decisions = [{
        id: 'sprop_open', decision: 'accepted', op: 'create', name: 'fresh-idea',
        target: '', level: 'agent', reason: '', edited: false,
        decidedAt: '2026-11-29T12:00:00Z', createdAt: '2026-11-28T11:00:00Z',
      }];
      return [204, null];
    },
  });
  mount();
  await until(() => decisionReads >= 1 && doc.body.textContent.includes(DECIDED_EMPTY), 'Decided did not start empty');
  assert.equal(doc.body.textContent.includes('Accepted fresh-idea'), false);
  const readsBefore = decisionReads;
  await openRow();
  await until(() => acceptButton(), 'Accept did not appear');
  acceptButton().click();
  await until(() => doc.body.textContent.includes('Accepted fresh-idea'), 'Decided did not show the accept without a reload');
  assert.ok(decisionReads > readsBefore, 'skillDecisions was not read again after Accept');
  assert.ok(!panel(), 'the panel stayed open after Accept');
});
