// Context notes are data the model read between messages: consecutive notes,
// tool calls, and thoughts fold into one work row, with each note's body one
// click away. A resolution line is the owner's answer and keeps its own row.
import { installDOM, doc } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { sleep } from './env.mjs';
import { html, render } from '/vendor/preact/htm-preact.mjs';

const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};
const { Transcript } = await import('../components/transcript.js');

const note = (id, text) => ({
  id, role: 'user', userType: 'harness',
  content: `<system-reminder>Context record '${id}': ${text}</system-reminder>`,
});
const tool = (id) => ({ id, name: 'ls', input: '{"path":"."}', output: 'ok', status: 'settled' });

// The mount pattern from web/tests/elicitation.test.mjs: one room over its
// stored messages, rendered through the real Transcript.
function roomForTranscript(messages, live = null) {
  return {
    id: 'c_1', key: 'c_1', messages, live, pendingOpen: null, settling: false, failed: null,
    hist: { status: 'ready', more: false, earlierError: null, loadingEarlier: false },
    sel: { workspace: '' }, info: { workspace: '' },
  };
}
function mountTranscript(room) {
  const host = doc.createElement('div');
  const scroller = { current: doc.createElement('div') };
  doc.body.appendChild(host);
  render(html`<${Transcript} room=${room} scroller=${scroller} />`, host);
  return host;
}
const buttons = (host) => [...host.querySelectorAll('button')];
const activityButton = (host, text) => buttons(host).find((b) => b.textContent.includes(text));
const noteSummary = (host) => [...host.querySelectorAll('summary')].filter((s) => s.textContent.trim() === 'Context note');

test('consecutive notes and tools between two messages fold into one work row', async () => {
  const host = mountTranscript(roomForTranscript([
    { id: 'u1', role: 'user', userType: 'origin', content: 'Do the thing' },
    note('n1', 'first'),
    note('n2', 'second'),
    { id: 'a1', role: 'assistant', toolCalls: [tool('c1'), tool('c2'), tool('c3')] },
    note('n3', 'third'),
    { id: 'a2', role: 'assistant', content: 'All done.' },
  ]));

  const button = activityButton(host, 'Used 3 tools · 3 context notes');
  assert.ok(button, 'one work row names both counts');
  assert.equal(buttons(host).filter((b) => b.textContent.includes('Used ')).length, 1, 'exactly one work row');
  assert.equal(noteSummary(host).length, 0, 'no Context note row while the work is folded');
  assert.equal(host.querySelectorAll('.tool-row').length, 0, 'no tool row while the work is folded');

  button.click();
  await sleep(0);
  assert.equal(noteSummary(host).length, 3, 'each folded note is one row once open');
  assert.equal(host.querySelectorAll('.tool-row').length, 3, 'each folded tool is one row once open');
  render(null, host);
});

test('a lone note between a prompt and a reply is one disclosure', async () => {
  const host = mountTranscript(roomForTranscript([
    { id: 'u2', role: 'user', userType: 'origin', content: 'Do the thing' },
    {
      id: 'b1', role: 'user', userType: 'harness',
      content: '<system-reminder>\nContext record "origin":\n\nturn origin: web\n</system-reminder>\n\n'
        + '<system-reminder>\nContext record "worker":\n\nthis room is a read-only worker of thread c_parent.\n</system-reminder>',
    },
    { id: 'a2', role: 'assistant', content: 'All done.' },
  ]));
  const disclosures = host.querySelectorAll('details');
  assert.equal(disclosures.length, 1, 'the lone note is one disclosure, not a row around another');
  const summaries = noteSummary(host);
  assert.equal(summaries.length, 1, 'one Context note summary');
  assert.equal(summaries[0].textContent.trim(), 'Context note');
  assert.equal(buttons(host).filter((b) => b.textContent.includes('Context note')).length, 0, 'no work row wraps the note');
  assert.equal(disclosures[0].hasAttribute('open'), false, 'closed: the body stays hidden');
  // The browser toggles details.open on the summary click; the shim sets it.
  disclosures[0].setAttribute('open', '');
  disclosures[0].open = true;
  assert.equal(noteSummary(host).length, 1, 'no nested Context note inside the same disclosure');
  const bodies = disclosures[0].querySelectorAll('pre');
  assert.equal(bodies.length, 2, 'every bundled block renders inside the same disclosure');
  assert.ok(disclosures[0].textContent.includes('turn origin: web'));
  assert.ok(disclosures[0].textContent.includes('read-only worker of thread c_parent'));
  render(null, host);
});
