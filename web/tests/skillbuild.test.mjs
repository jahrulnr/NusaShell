// The Skill builder section on the Skills page's review tab: the owner
// starts one build — a topic, an optional brief, an optional reference
// project — through POST /api/skill-builds, sees the started room's link,
// and keeps an unsent draft across a revisit. Stubbed fetch; nothing here
// is a live server. The project picker's 5,000-row bound is the shared
// OptionSearch's own contract — tests/option-search.test.mjs O1 pins it.
import { calls, mockApi, sleep } from './env.mjs';
import { Ev, doc, installDOM } from './dom.mjs';
import { flushPagedCache } from './growth.mjs';
import { resourceChanged } from '../lib/freshness.js';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { dismissToast, state } from '../lib/store.js';
import { ConfirmHost } from '../components/ui.js';
import { Skills } from '../components/skills.js';
import {
  BUILD_BRIEF_LABEL, BUILD_HEADING, BUILD_LIST, BUILD_LIST_FAILED, BUILD_NO_SKILL, BUILD_OPEN_THREAD, BUILD_PROJECT_LABEL,
  BUILD_PROJECT_NONE, BUILD_START, BUILD_STARTED, BUILD_STILL_REFUSED, BUILD_SUB, BUILD_TOPIC_LABEL,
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
  'GET /api/conversations': { data: [], page: { offset: 0, limit: 10, total: 0, hasMore: false } },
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

// ---------- the builds list (#476) ----------

// buildListOf is the Builds block inside the builder section — absent
// entirely when the answered list is empty.
const buildListOf = () => [...buildOf().querySelectorAll('h4')].find((el) => el.textContent === BUILD_LIST)?.parentElement;
// The sidebar's own list reads share the route, so only skillBuilds counts.
const buildCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/conversations?') && c.url.includes('skillBuilds=true'));
const buildRow = (id, title, extra = {}) => ({
  id, title, updatedAt: '2025-06-01T10:00:00Z', lifecycle: 'idle', ...extra,
});
const convPage = (items, { offset = 0, limit = 10, total } = {}) => ({
  data: items,
  page: { offset, limit, total: total ?? items.length, hasMore: offset + items.length < (total ?? items.length) },
});

test('the builds list asks for skillBuilds and renders rows with stripped titles, states, and links', async () => {
  skillsApi({
    'GET /api/conversations': convPage([
      buildRow('c_fail', 'Skill build · tidy exports', { lifecycle: 'failed' }),
      buildRow('c_work', 'Skill build · name charts', { activeTurnId: 't1' }),
      buildRow('c_idle', 'Skill build · quiet study'),
      buildRow('c_plain', 'A room without the prefix'),
    ]),
  });
  mount();
  await until(() => buildListOf(), 'the builds list did not render');
  const req = buildCalls()[0];
  assert.ok(req.url.includes('skillBuilds=true'), `the list request lacked skillBuilds: ${req.url}`);
  assert.ok(req.url.includes('offset=0') && req.url.includes('limit=10'), `the list request lacked paging: ${req.url}`);
  const rows = [...buildListOf().querySelectorAll('li')];
  assert.equal(rows.length, 4);
  assert.equal(rows[0].querySelector('.font-medium').textContent, 'tidy exports', 'the prefix was not stripped');
  assert.equal(rows[3].querySelector('.font-medium').textContent, 'A room without the prefix', 'an unprefixed title changed');
  const failWord = [...rows[0].querySelectorAll('span')].find((el) => el.textContent === 'Failed');
  assert.ok(failWord?.className.includes('text-bad'), 'the failed word lost its bad tone');
  assert.ok([...rows[1].querySelectorAll('span')].some((el) => el.textContent === 'Working'), 'the working word is missing');
  assert.equal([...rows[2].querySelectorAll('span')].some((el) => el.textContent === 'Idle'), false, 'an idle row showed a state word');
  const link = rows[0].querySelector('a');
  assert.equal(link?.getAttribute('href'), '#/c/' + encodeURIComponent('c_fail'));
  assert.equal(link?.textContent, BUILD_OPEN_THREAD);
});

test('an answered empty builds list renders nothing at all', async () => {
  skillsApi();
  mount();
  await until(() => buildCalls().length > 0, 'the builds list was never read');
  await sleep(30);
  assert.equal(buildOf().querySelector('h4'), null, 'the Builds heading rendered for an empty list');
  assert.equal(buildOf().textContent.includes(BUILD_LIST_FAILED), false);
});

test('a failed first load shows the error block and Retry recovers', async () => {
  let reads = 0;
  skillsApi({
    'GET /api/conversations': () => (++reads === 1
      ? [500, { code: 'internal', detail: 'boom' }]
      : convPage([buildRow('c_b1', 'Skill build · retry me')])),
  });
  mount();
  await until(() => buildOf().textContent.includes(BUILD_LIST_FAILED), 'the failure did not render');
  const retry = [...buildOf().querySelectorAll('button')].find((el) => el.textContent === 'Retry');
  assert.ok(retry, 'no Retry button');
  retry.dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => buildOf().textContent.includes('retry me'), 'the retry did not load the rows');
});

test('a failed quiet reload keeps the rows', async () => {
  skillsApi({
    'GET /api/conversations': () => (buildCalls().length <= 1
      ? convPage([buildRow('c_keep', 'Skill build · keep me')])
      : [500, { code: 'internal', detail: 'boom' }]),
  });
  mount();
  await until(() => buildOf().textContent.includes('keep me'), 'the rows did not render');
  resourceChanged({ kind: 'conversation', id: 'c_elsewhere' });
  await until(() => buildCalls().length > 1, 'the notice did not re-read');
  await sleep(30);
  assert.ok(buildOf().textContent.includes('keep me'), 'the failed quiet reload dropped the rows');
  assert.equal(buildOf().textContent.includes(BUILD_LIST_FAILED), false, 'a quiet failure raised the error block');
});

for (const kind of ['conversation', 'activity']) {
  test(`a ${kind} notice replaces a stale status word`, async () => {
    let done = false;
    skillsApi({
      'GET /api/conversations': () => convPage([buildRow('c_run', 'Skill build · running', done ? { lifecycle: 'failed' } : { activeTurnId: 't1' })]),
    });
    mount();
    await until(() => buildOf().textContent.includes('Working'), 'the running build did not render');
    done = true;
    resourceChanged({ kind, id: 'c_run' });
    await until(() => buildOf().textContent.includes('Failed'), 'the notice did not re-read the row');
    assert.equal(buildOf().textContent.includes('Working'), false);
  });
}

test('Load more pages the builds list', async () => {
  const first = Array.from({ length: 10 }, (_, i) => buildRow(`c_b${i}`, `Skill build · build ${i}`));
  const second = [buildRow('c_b10', 'Skill build · build 10')];
  skillsApi({
    'GET /api/conversations': (call) => {
      const offset = Number(new URL(call.url, 'http://x').searchParams.get('offset')) || 0;
      return convPage(offset === 0 ? first : second, { offset, total: 11 });
    },
  });
  mount();
  await until(() => buildOf().textContent.includes('build 0'), 'the first page did not render');
  assert.equal(buildOf().textContent.includes('build 10'), false);
  const more = [...buildListOf().querySelectorAll('button')].find((el) => el.textContent === 'Load more');
  assert.ok(more, 'no Load more button');
  more.dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => buildOf().textContent.includes('build 10'), 'the second page did not append');
  const offsets = buildCalls().map((c) => new URL(c.url, 'http://x').searchParams.get('offset'));
  assert.deepEqual(offsets, ['0', '10'], `paged reads were ${buildCalls().map((c) => c.url).join(' | ')}`);
});

test('starting a build re-reads the list once', async () => {
  skillsApi({ 'POST /api/skill-builds': { conversationId: 'c_start1' } });
  mount();
  await until(() => buildCalls().length > 0, 'the builds list was never read');
  const before = buildCalls().length;
  type(topicInput(), 'post start read');
  await sleep(20);
  submitBuild();
  await until(() => buildOf().textContent.includes(BUILD_STARTED), 'the build did not start');
  await until(() => buildCalls().length > before, 'the start did not re-read the builds list');
});

// ---------- build outcomes (#484) ----------

const buildOutcome = (result, extra = {}) => ({ result, skill: 'demo-skill', at: '2025-06-02T10:00:00Z', ...extra });
const refusedBuild = (id, title, reason = 'no room', extra = {}) => buildRow(id, title, {
  build: { source: 'owner', outcome: buildOutcome('refused', { reason, ...extra }) },
});
const rowWith = (title) => [...buildListOf().querySelectorAll('li')].find((el) => el.textContent.includes(title));
const submitButton = (row) => [...(row?.querySelectorAll('button') || [])]
  .find((el) => /Submit again|Submitting/.test(el.textContent));
const press = (el) => el.dispatchEvent(new Ev('click', { bubbles: true }));

test('a rest build row says what it came to; a working or waiting row shows neither outcome nor button', async () => {
  skillsApi({
    'GET /api/conversations': convPage([
      buildRow('c_inst', 'Skill build · installed one', { build: { source: 'owner', outcome: buildOutcome('installed', { skill: 'csv-tables' }) } }),
      refusedBuild('c_ref', 'Skill build · refused one', 'the learned skills would hold 33059 bytes; the budget is 32768'),
      buildRow('c_none', 'Skill build · empty one', { build: { source: 'owner' } }),
      buildRow('c_fail', 'Skill build · died one', { lifecycle: 'failed', build: { source: 'owner' } }),
      buildRow('c_work', 'Skill build · working one', { activeTurnId: 't1', build: { source: 'owner', outcome: buildOutcome('refused', { reason: 'hidden while working' }) } }),
      buildRow('c_wait', 'Skill build · waiting one', { lifecycle: 'approval', build: { source: 'owner', outcome: buildOutcome('refused', { reason: 'hidden while waiting' }) } }),
    ]),
  });
  mount();
  await until(() => buildListOf(), 'the builds list did not render');
  const inst = rowWith('installed one');
  assert.ok(inst.textContent.includes('Installed as csv-tables'));
  assert.equal(inst.querySelector('.font-mono')?.textContent, 'csv-tables', 'the skill name lost its monospace');
  const ref = rowWith('refused one');
  assert.ok(ref.textContent.includes('Not installed: the learned skills would hold 33059 bytes; the budget is 32768'), 'the whole reason did not render');
  assert.ok(submitButton(ref), 'the refused row has no Submit again');
  assert.ok(rowWith('empty one').textContent.includes(BUILD_NO_SKILL), 'the no-outcome idle row lacks its line');
  const fail = rowWith('died one');
  assert.ok(fail.textContent.includes('Failed'), 'the failed word is missing');
  assert.equal(fail.textContent.includes(BUILD_NO_SKILL), false, 'a failed row without outcome says No skill submitted');
  const work = rowWith('working one');
  assert.ok(work.textContent.includes('Working'), 'the working word is missing');
  assert.equal(work.textContent.includes('Not installed'), false, 'a working row showed its outcome');
  assert.equal(submitButton(work), undefined, 'a working row offered Submit again');
  const wait = rowWith('waiting one');
  assert.ok(wait.textContent.includes('Waiting on you'), 'the waiting word is missing');
  assert.equal(wait.textContent.includes('Not installed'), false, 'a waiting row showed its outcome');
  assert.equal(submitButton(wait), undefined, 'a waiting row offered Submit again');
});

test('Submit again installed: the row takes the outcome, toasts, and the catalog re-reads', async () => {
  let skillsReads = 0;
  skillsApi({
    'GET /api/conversations': convPage([refusedBuild('c_ref', 'Skill build · refused build', 'no room')]),
    'GET /api/skills': () => { skillsReads++; return page([]); },
    'POST /api/skill-builds/c_ref/submit': { outcome: buildOutcome('installed', { skill: 'csv-tables', changeId: 'sprop_9' }) },
  });
  mount();
  await until(() => buildListOf(), 'the builds list did not render');
  await until(() => skillsReads > 0, 'the catalog never read');
  const before = skillsReads;
  press(submitButton(rowWith('refused build')));
  await until(() => rowWith('refused build')?.textContent.includes('Installed as csv-tables'), 'the row did not take the installed outcome');
  assert.ok(calls.some((c) => c.method === 'POST' && c.url === '/api/skill-builds/c_ref/submit'), 'the submit did not post to the room');
  assert.equal(state.toasts[0]?.message, 'Skill installed: csv-tables');
  assert.equal(submitButton(rowWith('refused build')), undefined, 'an installed row still offered Submit again');
  await until(() => skillsReads > before, 'the catalog did not re-read');
});

test('Submit again refused again shows the new reason, toasts, and re-enables the button', async () => {
  skillsApi({
    'GET /api/conversations': convPage([refusedBuild('c_ref', 'Skill build · refused build', 'first reason')]),
    'POST /api/skill-builds/c_ref/submit': { outcome: buildOutcome('refused', { reason: 'second reason' }) },
  });
  mount();
  await until(() => buildListOf(), 'the builds list did not render');
  press(submitButton(rowWith('refused build')));
  await until(() => rowWith('refused build')?.textContent.includes('second reason'), 'the new reason did not render');
  assert.equal(rowWith('refused build').textContent.includes('first reason'), false, 'the old reason stayed');
  assert.equal(state.toasts[0]?.message, BUILD_STILL_REFUSED);
  const btn = submitButton(rowWith('refused build'));
  assert.ok(btn, 'the refused-again row lost its button');
  assert.equal(btn.hasAttribute('disabled'), false, 'the button stayed disabled');
});

test('a busy refusal shows the server message in the row and the next press clears it', async () => {
  let posts = 0;
  skillsApi({
    'GET /api/conversations': convPage([refusedBuild('c_ref', 'Skill build · refused build', 'old reason')]),
    'POST /api/skill-builds/c_ref/submit': () => (++posts === 1
      ? [409, { code: 'busy', detail: 'this build is still working; wait until it finishes' }]
      : { outcome: buildOutcome('refused', { reason: 'still no room' }) }),
  });
  mount();
  await until(() => buildListOf(), 'the builds list did not render');
  press(submitButton(rowWith('refused build')));
  await until(() => rowWith('refused build')?.textContent.includes('this build is still working'), 'the busy message did not render');
  assert.ok(rowWith('refused build').querySelector('.text-bad'), 'the refusal line lost its bad tone');
  assert.equal(submitButton(rowWith('refused build'))?.hasAttribute('disabled'), false, 'the button stayed disabled after the refusal');
  press(submitButton(rowWith('refused build')));
  await until(() => rowWith('refused build')?.textContent.includes('still no room'), 'the second submit did not land');
  assert.equal(rowWith('refused build').querySelector('.text-bad'), null, 'the error line did not clear on the next press');
});

test('a double press sends one request', async () => {
  skillsApi({
    'GET /api/conversations': convPage([refusedBuild('c_ref', 'Skill build · refused build', 'no room')]),
    'POST /api/skill-builds/c_ref/submit': async () => {
      await sleep(30);
      return { outcome: buildOutcome('installed', { skill: 'csv-tables' }) };
    },
  });
  mount();
  await until(() => buildListOf(), 'the builds list did not render');
  const btn = submitButton(rowWith('refused build'));
  press(btn);
  press(btn);
  await sleep(60);
  const posts = calls.filter((c) => c.method === 'POST' && c.url === '/api/skill-builds/c_ref/submit');
  assert.equal(posts.length, 1, `a double press sent ${posts.length} requests`);
});
