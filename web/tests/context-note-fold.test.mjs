// Context notes are data the model read between messages: consecutive notes,
// tool calls, and thoughts fold into one work row, and each note opens inside
// the Thoughts disclosure beside the reasoning around it, labelled Context.
// A resolution line is the owner's answer and keeps its own row.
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
// A stored assistant line carries its reasoning and tool calls as parts; the
// transcript reads the stored field, never the message text.
const assistant = (id, parts, toolCalls = [], content = '') => ({
  id, role: 'assistant', content, parts, toolCalls,
});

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
const thoughtsButtons = (host) => buttons(host).filter((b) => b.textContent.trim() === 'Thoughts');
const activityButton = (host, text) => buttons(host).find((b) => b.textContent.includes(text));
const openWorkRow = async (button) => {
  button.click();
  await sleep(0);
  // The open rows live in the bordered column inside the work row's root.
  const column = button.parentElement.querySelector('.border-l');
  assert.ok(column, 'the work row opened its column');
  return column;
};

test('R1 a reminder-only note opens through one Thoughts disclosure', async () => {
  const host = mountTranscript(roomForTranscript([
    { id: 'u1', role: 'user', userType: 'origin', content: 'Do the thing' },
    {
      id: 'n1', role: 'user', userType: 'harness',
      content: '<system-reminder>\nContext record "origin":\n\nturn origin: web\n</system-reminder>\n\n'
        + '<system-reminder>\nContext record "worker":\n\nthis room is a <b>bold</b> worker.\n</system-reminder>',
    },
    { id: 'a1', role: 'assistant', content: 'All done.' },
  ]));

  const thoughts = thoughtsButtons(host);
  assert.equal(thoughts.length, 1, 'exactly one Thoughts button');
  assert.equal(thoughts[0].getAttribute('aria-expanded'), 'false', 'closed until clicked');
  assert.equal(host.querySelectorAll('details').length, 0, 'no details disclosure anywhere');
  assert.equal(host.textContent.includes('Context note'), false, 'no Context note text anywhere');

  thoughts[0].click();
  await sleep(0);
  assert.equal(thoughts[0].getAttribute('aria-expanded'), 'true');

  const contexts = host.querySelectorAll('[data-context]');
  assert.equal(contexts.length, 1, 'one labelled context block');
  assert.equal(contexts[0].firstElementChild.textContent, 'Context', 'the Context label');
  const pres = contexts[0].querySelectorAll('pre');
  assert.equal(pres.length, 2, 'both stacked reminder bodies render');
  assert.ok(pres[0].textContent.includes('turn origin: web'), 'first block in order');
  assert.ok(pres[1].textContent.includes('this room is a <b>bold</b> worker.'), 'second block keeps the literal markup as text');
  assert.equal(pres[1].querySelector('b'), null, 'the markup is text, never an element');
  assert.equal(host.textContent.includes('system-reminder'), false, 'the envelope never shows');
  render(null, host);
});

test('R2 a reasoning-only assistant message opens through Thoughts', async () => {
  const host = mountTranscript(roomForTranscript([
    { id: 'u1', role: 'user', userType: 'origin', content: 'Do the thing' },
    assistant('a1', [
      { kind: 'reasoning', text: 'weighing the options' },
      { kind: 'text', text: 'the answer' },
    ], [], 'the answer'),
  ]));

  const thoughts = thoughtsButtons(host);
  assert.equal(thoughts.length, 1, 'one Thoughts button');
  thoughts[0].click();
  await sleep(0);
  assert.equal(host.querySelectorAll('[data-context]').length, 0, 'no context block for pure reasoning');
  assert.ok(host.textContent.includes('weighing the options'), 'the reasoning text shows');
  render(null, host);
});

test('R3 notes and reasoning fold into Thoughts runs split at the tool', async () => {
  const host = mountTranscript(roomForTranscript([
    { id: 'u1', role: 'user', userType: 'origin', content: 'Do the thing' },
    note('p-n1', 'first note'),
    assistant('p-a1', [
      { kind: 'reasoning', text: 'plan A' },
      { kind: 'tool_call', toolCallId: 'p-c1' },
    ], [{ ...tool('p-c1') }]),
    note('p-n2', 'second note'),
    assistant('p-a2', [
      { kind: 'reasoning', text: 'plan B' },
      { kind: 'text', text: 'Done.' },
    ], [], 'Done.'),
  ]));

  const work = activityButton(host, 'Used 1 tool');
  assert.ok(work, 'one work row counts the tool');
  assert.equal(/context note/i.test(work.textContent), false, 'the label never counts notes');
  assert.equal(buttons(host).filter((b) => b.textContent.includes('Used ')).length, 1, 'exactly one work row');

  const column = await openWorkRow(work);
  const rows = [...column.children];
  assert.equal(rows.length, 3, 'Thoughts, the tool row, Thoughts — in order');
  const rowThoughts = rows.map((row) => [...row.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Thoughts'));
  assert.ok(rowThoughts[0], 'first row is a Thoughts disclosure');
  assert.equal(rows[1].classList.contains('tool-row'), true, 'middle row is the tool');
  assert.ok(rowThoughts[2], 'last row is a Thoughts disclosure');
  assert.equal(column.querySelectorAll('details').length, 0, 'no details disclosure inside the group');
  assert.equal(host.textContent.includes('Context note'), false, 'no Context note text anywhere');

  // Open the first Thoughts: n1's Context sits before a1's reasoning.
  rowThoughts[0].click();
  await sleep(0);
  const first = rows[0];
  assert.ok(first.querySelector('[data-context]'), 'first run holds the note');
  assert.ok(first.textContent.indexOf("Context record 'p-n1'") < first.textContent.indexOf('plan A'), 'Context before plan A');
  assert.equal(first.textContent.includes('plan B'), false, 'the second run stays out');

  // Open the second Thoughts: n2's Context sits before a2's reasoning.
  rowThoughts[2].click();
  await sleep(0);
  const last = rows[2];
  assert.ok(last.querySelector('[data-context]'), 'second run holds the note');
  assert.ok(last.textContent.indexOf("Context record 'p-n2'") < last.textContent.indexOf('plan B'), 'Context before plan B');
  assert.equal(last.textContent.includes('plan A'), false, 'the first run stays out');
  assert.equal(column.querySelectorAll('button').filter((b) => b.textContent.trim() === 'Thoughts').length, 2, 'two Thoughts disclosures total');
  render(null, host);
});

test('R4 notes and tools between two messages split the Thoughts runs at the tools', async () => {
  const host = mountTranscript(roomForTranscript([
    { id: 'u1', role: 'user', userType: 'origin', content: 'Do the thing' },
    note('q-n1', 'first'),
    note('q-n2', 'second'),
    { id: 'q-a1', role: 'assistant', toolCalls: [tool('q-c1'), tool('q-c2'), tool('q-c3')] },
    note('q-n3', 'third'),
    { id: 'q-a2', role: 'assistant', content: 'All done.' },
  ]));

  const work = activityButton(host, 'Used 3 tools');
  assert.ok(work, 'one work row counts the three tools');
  assert.equal(/context note/i.test(work.textContent), false, 'the label never counts notes');
  assert.equal(buttons(host).filter((b) => b.textContent.includes('Used ')).length, 1, 'exactly one work row');
  assert.equal(host.querySelectorAll('.tool-row').length, 0, 'no tool row while the work is folded');
  assert.equal(host.querySelectorAll('details').length, 0, 'no details disclosure anywhere');

  const column = await openWorkRow(work);
  const rows = [...column.children];
  assert.equal(rows.length, 5, 'Thoughts, three tool rows, Thoughts');
  const rowThoughts = rows.map((row) => [...row.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Thoughts'));
  assert.ok(rowThoughts[0] && rowThoughts[4], 'the notes sit inside Thoughts runs at both ends');
  assert.equal(rows.slice(1, 4).every((row) => row.classList.contains('tool-row')), true, 'the middle rows are the tools');
  assert.equal(column.querySelectorAll('button').filter((b) => b.textContent.trim() === 'Thoughts').length, 2, 'two Thoughts disclosures');

  for (const [i, which] of [[0, 'q-n1'], [4, 'q-n3']]) {
    rowThoughts[i].click();
    await sleep(0);
    const contexts = rows[i].querySelectorAll('[data-context]');
    assert.ok(contexts.length >= 1, `run ${i} holds its note`);
    assert.ok(rows[i].textContent.includes(`Context record '${which}'`), `run ${i} names ${which}`);
  }
  assert.equal(host.textContent.includes('Context note'), false, 'no Context note text anywhere');
  render(null, host);
});

test('an open work row stays open, and stays the same row, when an earlier page joins it', async () => {
  const step = (id) => assistant(id, [{ kind: 'tool_call', toolCallId: 't-' + id }], [tool('t-' + id)]);
  const room = { ...roomForTranscript([step('a3'), step('a4')]), workHeads: new Map() };
  const host = doc.createElement('div');
  const scroller = { current: doc.createElement('div') };
  doc.body.appendChild(host);
  const draw = () => render(html`<${Transcript} room=${room} scroller=${scroller} />`, host);
  draw();
  const work = activityButton(host, 'Used 2 tools');
  await openWorkRow(work);

  room.messages = [step('a1'), step('a2'), ...room.messages];
  draw();
  await sleep(0);
  const grown = activityButton(host, 'Used 4 tools');
  assert.equal(grown, work, 'the row was not remounted');
  assert.equal(grown.getAttribute('aria-expanded'), 'true');
});
