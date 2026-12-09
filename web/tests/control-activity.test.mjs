// Cross-thread activity links only targets that are threads. A project id
// created through create_project is evidence of the mutation, not a room route.
import { mockApi, sleep } from './env.mjs';
import { doc, installDOM } from './dom.mjs';
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';

installDOM();

const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};
const { ControlActivity } = await import('../components/telemetry.js');

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};

let host;
afterEach(() => {
  if (host) render(null, host);
  host = null;
  doc.body.textContent = '';
});

test('a created project target is named as a project and is not a thread link', async () => {
  mockApi({
    'GET /api/conversation-control/activity': {
      entries: [
        { at: '2026-02-20T12:00:00Z', caller: 'c_self', tool: 'create_project', target: 'p_new', outcome: 'ok', durationMs: 3 },
        { at: '2026-02-20T12:01:00Z', caller: 'c_self', tool: 'read', target: 'c_other', outcome: 'ok', durationMs: 2 },
      ],
    },
  });
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ControlActivity} />`, host);
  await until(() => doc.body.textContent.includes('project p_new'), 'the activity rows did not render');

  const projectRow = [...doc.querySelectorAll('div')].find((el) => el.textContent.includes('project p_new'));
  assert.ok(projectRow, 'no project row');
  assert.equal([...projectRow.querySelectorAll('a')].some((a) => a.getAttribute('href') === '#/c/p_new'), false);

  const threadLink = [...doc.querySelectorAll('a')].find((a) => a.textContent === 'c_other');
  assert.equal(threadLink?.getAttribute('href'), '#/c/c_other');
});
