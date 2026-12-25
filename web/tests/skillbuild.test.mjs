// The Skill builder section on the Skills page's review tab: the owner
// starts one build — a topic, an optional brief, an optional reference
// project — through POST /api/skill-builds, sees the started room's link,
// and keeps an unsent draft across a revisit. Stubbed fetch; nothing here
// is a live server. The project picker's 5,000-row bound is the shared
// OptionSearch's own contract — tests/option-search.test.mjs O1 pins it.
import { calls, mockApi, sleep } from './env.mjs';
import { Ev, doc, installDOM } from './dom.mjs';
import { flushPagedCache } from './growth.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { ConfirmHost } from '../components/ui.js';
import { Skills } from '../components/skills.js';
import {
  BUILD_BRIEF_LABEL, BUILD_HEADING, BUILD_OPEN_THREAD, BUILD_PROJECT_LABEL, BUILD_PROJECT_NONE,
  BUILD_START, BUILD_STARTED, BUILD_SUB, BUILD_TOPIC_LABEL,
  resetSkillBuildDraft, resetSkillsRoute,
} from '../lib/skills.js';

installDOM();

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

const buildOf = () => [...doc.querySelectorAll('section')].find((el) => el.getAttribute('aria-label') === BUILD_HEADING);
// The topic box is the section's only input while the project picker is
// closed; its search field mounts inside the popover only when open.
const topicInput = () => buildOf().querySelector('input');
const briefArea = () => buildOf().querySelector('textarea');
const startButton = () => [...buildOf().querySelectorAll('button')].find((el) => el.textContent.includes(BUILD_START));
// The shim does not run a submit button's implicit form submission; the
// owner's click lands as the form's submit event.
const submitBuild = () => buildOf().querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
// Preact writes value as an attribute on mount and as a property on
// update; the shim keeps them apart, so read whichever carries it.
const fieldValue = (el) => el.value ?? el.getAttribute('value') ?? '';
const type = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };

// page is the paged contract's answer; the review tab reads it for the
// Skill review section above the builder.
const page = (items, extra = {}) => ({
  data: items,
  total: items.length,
  catalog: items.length,
  counts: {},
  offset: 0,
  limit: 100,
  diagnostics: [],
  review: [],
  ...extra,
});

const skillsApi = (table = {}) => mockApi({
  'GET /api/settings': {},
  'GET /api/skill-changes': { data: [] },
  'GET /api/skills': page([]),
  ...table,
});

let host;

beforeEach(async () => {
  await flushPagedCache();
  resetSkillBuildDraft();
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
  resetSkillBuildDraft();
  state.sidebarOpen = false;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
  if (state.confirm) { state.confirm.resolve(false); state.confirm = null; }
  resetSkillsRoute();
  state.route = { view: 'home' };
});

function mount(arg = 'review') {
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Skills} arg=${arg} /><${ConfirmHost} />`, host);
  return host;
}

test('the section renders its words and Start stays disabled on an empty topic', async () => {
  skillsApi();
  mount();
  await until(() => buildOf(), 'the builder section did not render');
  const section = buildOf();
  assert.equal(section.querySelector('h3').textContent, BUILD_HEADING);
  assert.ok(section.textContent.includes(BUILD_SUB));
  assert.ok(section.textContent.includes(BUILD_TOPIC_LABEL));
  assert.ok(section.textContent.includes(BUILD_BRIEF_LABEL));
  assert.ok(section.textContent.includes(BUILD_PROJECT_LABEL));
  assert.ok(section.textContent.includes(BUILD_PROJECT_NONE), 'the picker offers the no-project row');
  assert.equal(startButton().hasAttribute('disabled'), true, 'Start is enabled on an empty topic');
  assert.equal(topicInput().getAttribute('maxlength'), '200');
  assert.equal(briefArea().getAttribute('maxlength'), '8000');
});

test('a topic enables Start; the POST carries only what is set', async () => {
  skillsApi({ 'POST /api/skill-builds': { conversationId: 'c_build1' } });
  mount();
  await until(() => buildOf(), 'the builder section did not render');
  type(topicInput(), '  Convert Markdown tables to CSV  ');
  await sleep(20);
  assert.equal(startButton().hasAttribute('disabled'), false, 'Start stayed disabled with a topic');
  submitBuild();
  await until(() => calls.some((c) => c.method === 'POST' && c.url === '/api/skill-builds'), 'the build did not post');
  const post = calls.find((c) => c.method === 'POST' && c.url === '/api/skill-builds');
  assert.deepEqual(post.body, { topic: 'Convert Markdown tables to CSV' }, 'the trimmed topic alone was sent');
});

test('brief and project ride the body only when set', async () => {
  skillsApi({ 'POST /api/skill-builds': { conversationId: 'c_build2' } });
  mount();
  await until(() => buildOf(), 'the builder section did not render');
  type(topicInput(), 'tidy exports');
  type(briefArea(), 'csv and json out');
  // Pick a project through the shared picker: trigger, then the row.
  const trigger = [...buildOf().querySelectorAll('button[aria-haspopup="listbox"]')][0];
  trigger.dispatchEvent(new Ev('click', { bubbles: true, detail: 0 }));
  await until(() => [...doc.querySelectorAll('[role="option"]')].some((o) => o.textContent.includes('NusaShell')), 'the project rows did not open');
  [...doc.querySelectorAll('[role="option"]')].find((o) => o.textContent.includes('NusaShell')).dispatchEvent(new Ev('click', { bubbles: true }));
  await sleep(20);
  submitBuild();
  await until(() => calls.some((c) => c.method === 'POST'), 'the build did not post');
  const post = calls.find((c) => c.method === 'POST' && c.url === '/api/skill-builds');
  assert.deepEqual(post.body, { topic: 'tidy exports', brief: 'csv and json out', project: 'p1' });
});

test('a 202 shows the started link and clears the form', async () => {
  skillsApi({ 'POST /api/skill-builds': { conversationId: 'c_build3' } });
  mount();
  await until(() => buildOf(), 'the builder section did not render');
  type(topicInput(), 'name charts');
  type(briefArea(), 'bar and line');
  await sleep(20);
  submitBuild();
  await until(() => buildOf().textContent.includes(BUILD_STARTED), 'the started line did not render');
  const link = [...buildOf().querySelectorAll('a')].find((a) => a.textContent === BUILD_OPEN_THREAD);
  assert.equal(link?.getAttribute('href'), '#/c/' + encodeURIComponent('c_build3'));
  assert.equal(fieldValue(topicInput()), '', 'the topic was not cleared');
  assert.equal(fieldValue(briefArea()), '', 'the brief was not cleared');
});

test('a 409 busy shows the server detail, hides the started link, and keeps the draft', async () => {
  // First start answers 202, the retry while it runs answers the busy 409.
  let posts = 0;
  skillsApi({
    'POST /api/skill-builds': () => (++posts === 1
      ? { conversationId: 'c_build_ok' }
      : [409, { code: 'busy', detail: 'a skill build is already running in room c_busy' }]),
  });
  mount();
  await until(() => buildOf(), 'the builder section did not render');
  type(topicInput(), 'first build');
  await sleep(20);
  submitBuild();
  await until(() => buildOf().textContent.includes(BUILD_STARTED), 'the first build did not start');
  // The form cleared on the 202; the retry types a fresh draft.
  type(topicInput(), 'keep me');
  type(briefArea(), 'and the brief');
  await sleep(20);
  submitBuild();
  await until(() => buildOf().textContent.includes('a skill build is already running'), 'the refusal did not render');
  assert.equal(buildOf().textContent.includes(BUILD_STARTED), false, 'the started line still showed beside the error');
  assert.equal(fieldValue(topicInput()), 'keep me', 'the topic was lost');
  assert.equal(fieldValue(briefArea()), 'and the brief', 'the brief was lost');
  // An edit clears the refusal; the kept started link may show again.
  type(topicInput(), 'keep me edited');
  await until(() => !buildOf().querySelector('[role="alert"]'), 'the refusal did not clear on edit');
  assert.ok(buildOf().querySelector('a')?.textContent === BUILD_OPEN_THREAD, 'the started link did not return');
});

test('leaving and returning keeps an unsent draft', async () => {
  skillsApi();
  mount();
  await until(() => buildOf(), 'the builder section did not render');
  type(topicInput(), 'draft topic');
  type(briefArea(), 'draft brief');
  await sleep(20);
  render(null, host);
  mount();
  await until(() => buildOf(), 'the builder section did not render again');
  assert.equal(fieldValue(topicInput()), 'draft topic');
  assert.equal(fieldValue(briefArea()), 'draft brief');
});

test('leaving and returning keeps the last started-build link', async () => {
  skillsApi({ 'POST /api/skill-builds': { conversationId: 'c_build9' } });
  mount();
  await until(() => buildOf(), 'the builder section did not render');
  type(topicInput(), 'once');
  await sleep(20);
  submitBuild();
  await until(() => buildOf().textContent.includes(BUILD_STARTED), 'the build did not start');
  render(null, host);
  mount();
  await until(() => buildOf(), 'the builder section did not render again');
  const link = [...buildOf().querySelectorAll('a')].find((a) => a.textContent === BUILD_OPEN_THREAD);
  assert.equal(link?.getAttribute('href'), '#/c/' + encodeURIComponent('c_build9'), 'the started link did not survive');
});
