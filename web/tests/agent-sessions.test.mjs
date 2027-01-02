// The import of an agent's own sessions: what the list offers, what a run
// sends, and what the owner sees of each session after it.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { AgentSessionsSection } = await import('../components/agentsessions.js');

const until = async (ok, message, ms = 1500) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const AGENTS = [{ id: 'codex', name: 'Codex' }, { id: 'devin', name: 'Devin' }];
const session = (over) => ({ id: 's1', title: 'Fix the build', folder: '/work/app', updatedAt: '2026-11-03T09:30:00Z', ...over });
const view = (sessions, over) => ({ supported: true, more: false, own: 0, sessions, ...over });
const button = (text) => [...doc.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const row = (id) => doc.querySelector(`[data-agent-session="${id}"]`);
const box = (id) => row(id).querySelector('[role="checkbox"]');
const imports = () => calls.filter((c) => c.method === 'POST' && c.url === '/api/agents/codex/sessions/import').map((c) => c.body.sessionId);

let host;
const show = async (routes) => {
  mockApi(routes);
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${AgentSessionsSection} agents=${AGENTS} />`, host);
  assert.equal(calls.filter((c) => c.url.includes('/sessions')).length, 0, 'the page started an agent before the owner asked');
  button('Import sessions').click();
};

beforeEach(() => {
  const proto = Object.getPrototypeOf(doc.createElement('div'));
  proto.showModal = function showModal() { this.open = true; };
  proto.close = function close() { this.open = false; };
  doc.body.textContent = '';
  location.hash = '#/settings/agents';
});
afterEach(() => { render(null, host); host.remove(); });

test('one session becomes a thread and opens', async () => {
  await show({
    'POST /api/agents/codex/sessions/import': { id: 'c_new', title: 'Fix the build', messageCount: 2 },
    'GET /api/agents/codex/sessions': view([session()]),
  });
  await until(() => row('s1'), 'the session is not listed');
  assert.match(row('s1').textContent, /Fix the build.*\/work\/app/);
  box('s1').click();
  await sleep(10);
  button('Import').click();
  await until(() => location.hash === '#/c/c_new', 'the thread did not open');
  assert.deepEqual(imports(), ['s1']);
});

test('several run one after another, and a failed one says why and can be tried again', async () => {
  let fail = true;
  await show({
    'POST /api/agents/codex/sessions/import': ({ body: { sessionId: id } }) => {
      if (id === 's2' && fail) return [422, { code: 'agent_session_empty', detail: 'this session has no messages to import' }];
      return { id: 'c_' + id, title: 'x', messageCount: 1 };
    },
    'GET /api/agents/codex/sessions': view([session(), session({ id: 's2', title: 'Empty' }), session({ id: 's3', title: 'Here', conversationId: 'c_old' })]),
  });
  await until(() => row('s3'), 'the sessions are not listed');
  assert.equal(box('s3'), null, 'a session that is a thread already can be picked again');
  box('s1').click();
  await sleep(10);
  box('s2').click();
  await sleep(10);
  button('Import 2 sessions').click();
  await until(() => /Not imported/.test(row('s2').textContent), 'the failure is not shown');
  assert.deepEqual(imports(), ['s1', 's2']);
  assert.equal(box('s1'), null, 'the imported session still offers itself');
  assert.equal(location.hash, '#/settings/agents', 'a run of several left the page');
  fail = false;
  button('Import').click();
  await until(() => location.hash === '#/c/c_s2', 'the second try did not go through');
});

test('an agent that cannot hand sessions over is told apart from one that has none', async () => {
  await show({ 'GET /api/agents/codex/sessions': view([], { supported: false }) });
  await until(() => /can't hand over its sessions/.test(doc.body.textContent), 'the unsupported agent is not named');
  render(null, host);
  doc.body.textContent = '';
  await show({ 'GET /api/agents/codex/sessions': view([], { own: 4 }) });
  await until(() => /All of Codex's sessions are threads here already/.test(doc.body.textContent), 'an empty list reads the same');
});

test('5,000 sessions mount a bounded number of rows, and the search finds one', async () => {
  const many = Array.from({ length: 5000 }, (_, i) => session({ id: 'm' + i, title: 'Session ' + i, folder: '/work/' + (i % 50) }));
  await show({ 'GET /api/agents/codex/sessions': view(many) });
  await until(() => row('m0'), 'the list is empty');
  assert.ok(doc.querySelectorAll('[data-agent-session]').length < 60, 'every row is mounted');
  const input = doc.querySelector('input[type="search"]');
  input.value = '4321 work';
  input.dispatchEvent({ type: 'input', bubbles: true });
  await until(() => row('m4321'), 'the search did not find the session');
  assert.equal(doc.querySelectorAll('[data-agent-session]').length, 1);
  assert.equal(calls.filter((c) => c.url === '/api/agents/codex/sessions').length, 1, 'searching asked the agent again');
});
