// A work row that runs hundreds of tool calls draws its newest steps in a
// bounded column and pages the earlier ones in, so opening it never grows the
// transcript by every step. Layout is not drawn here: the column's bound, the
// rows it mounts, and the count it names are the contract under test.
import { Element, installDOM, doc } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { sleep } from './env.mjs';
import { html, render } from '/vendor/preact/htm-preact.mjs';

const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};
const { Transcript } = await import('../components/transcript.js');
// The shim draws no layout: every box is 1,000px of content, which is all the
// follow pin reads when it decides where the box should sit.
Object.defineProperty(Element.prototype, 'scrollHeight', { configurable: true, get() { return 1000; } });
// Opening a tool row mounts its output box, and that box follows its tail.
globalThis.ResizeObserver = class {
  observe() {}
  unobserve() {}
  disconnect() {}
};

// Each step reads its own path, so a row's text names the step it shows.
const calls = (prefix, n) => Array.from({ length: n }, (_, i) => {
  const id = `${prefix}-c${i}`;
  return { id, name: 'read_file', input: JSON.stringify({ path: `${id}.go` }), output: 'ok', status: 'settled' };
});
const roomForTranscript = (messages) => ({
  id: 'c_steps', key: 'c_steps', messages, live: null, pendingOpen: null, settling: false, failed: null,
  hist: { status: 'ready', more: false, earlierError: null, loadingEarlier: false },
  sel: { workspace: '' }, info: { workspace: '' },
});
const mountTranscript = (room) => {
  const host = doc.createElement('div');
  const scroller = { current: doc.createElement('div') };
  doc.body.appendChild(host);
  render(html`<${Transcript} room=${room} scroller=${scroller} />`, host);
  return host;
};
const buttons = (root) => [...root.querySelectorAll('button')];
const workRow = (host, text) => buttons(host).find((b) => b.textContent.includes(text));
const columnOf = (work) => work.parentElement.querySelector('.border-l');
const earlierOf = (column) => buttons(column).find((b) => b.textContent.includes('Show earlier steps'));

test('a 341-step run draws its newest 40 steps in a bounded column', async () => {
  const host = mountTranscript(roomForTranscript([
    { id: 'u1', role: 'user', userType: 'origin', content: 'Read the file many times' },
    { id: 'a-341', role: 'assistant', toolCalls: calls('r341', 341) },
  ]));
  try {
    const work = workRow(host, 'Used 341 tools');
    assert.ok(work, 'the work row counts all 341 steps');
    assert.equal(host.querySelectorAll('.tool-row').length, 0, 'folded: no step row is drawn');
    work.click();
    await sleep(0);
    const column = columnOf(work);
    assert.ok(column, 'the open work row has its column');
    assert.match(column.className, /max-h-\[min\(26rem,55vh\)\]/, 'the column is bounded');
    assert.match(column.className, /overflow-y-auto/, 'and scrolls itself');
    const rows = [...column.querySelectorAll('.tool-row')];
    assert.equal(rows.length, 40, 'only the newest page of steps is mounted');
    assert.ok(rows[0].textContent.includes('r341-c301.go'), 'the page starts at step 301');
    assert.ok(rows.at(-1).textContent.includes('r341-c340.go'), 'and ends at the newest step');
    assert.ok(earlierOf(column)?.textContent.includes('Show earlier steps (301)'), 'the 301 earlier steps are named');
  } finally { render(null, host); host.remove(); }
});

test('Show earlier steps draws one more page and keeps the count honest', async () => {
  const host = mountTranscript(roomForTranscript([
    { id: 'u1', role: 'user', userType: 'origin', content: 'Read the file many times' },
    { id: 'a-page', role: 'assistant', toolCalls: calls('rp', 120) },
  ]));
  try {
    const work = workRow(host, 'Used 120 tools');
    work.click();
    await sleep(0);
    const column = columnOf(work);
    assert.equal(column.querySelectorAll('.tool-row').length, 40);
    earlierOf(column).click();
    await sleep(0);
    assert.equal(column.querySelectorAll('.tool-row').length, 80, 'one more page is mounted');
    assert.ok(earlierOf(column)?.textContent.includes('Show earlier steps (40)'), 'forty steps are still waiting');
    earlierOf(column).click();
    await sleep(0);
    assert.equal(column.querySelectorAll('.tool-row').length, 120, 'the last page mounts every step');
    assert.equal(earlierOf(column), undefined, 'and no earlier button is left');
  } finally { render(null, host); host.remove(); }
});

test('a 5,000-step run mounts one page of steps and counts the rest', async () => {
  const host = mountTranscript(roomForTranscript([
    { id: 'u1', role: 'user', userType: 'origin', content: 'Read the file many times' },
    { id: 'a-5000', role: 'assistant', toolCalls: calls('r5k', 5000) },
  ]));
  try {
    const work = workRow(host, 'Used 5000 tools');
    assert.ok(work, 'the work row counts all 5,000 steps');
    work.click();
    await sleep(0);
    const column = columnOf(work);
    assert.equal(column.querySelectorAll('.tool-row').length, 40, 'the mounted rows stay at one page');
    assert.ok(earlierOf(column)?.textContent.includes('Show earlier steps (4960)'), 'the rest is counted, not mounted');
  } finally { render(null, host); host.remove(); }
});

test('a reader who paged back keeps that page across a remount', async () => {
  const room = roomForTranscript([
    { id: 'u1', role: 'user', userType: 'origin', content: 'Read the file many times' },
    { id: 'a-keep', role: 'assistant', toolCalls: calls('rk', 200) },
  ]);
  let host = mountTranscript(room);
  try {
    const work = workRow(host, 'Used 200 tools');
    work.click();
    await sleep(0);
    earlierOf(columnOf(work)).click();
    await sleep(0);
  } finally { render(null, host); host.remove(); }
  host = mountTranscript(room);
  try {
    await sleep(0);
    const column = columnOf(workRow(host, 'Used 200 tools'));
    assert.ok(column, 'the open row comes back open');
    assert.equal(column.querySelectorAll('.tool-row').length, 80, 'with its two pages');
  } finally { render(null, host); host.remove(); }
});

test('a row opened inside the box stops the box following its newest step', async () => {
  const scroller = { current: doc.createElement('div') };
  const view = (count) => html`<${Transcript} room=${roomForTranscript([
    { id: 'u1', role: 'user', userType: 'origin', content: 'Read the file many times' },
    { id: 'a-open', role: 'assistant', toolCalls: calls('ro', count) },
  ])} scroller=${scroller} />`;
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(view(60), host);
  try {
    const work = workRow(host, 'Used 60 tools');
    work.click();
    await sleep(0);
    const column = columnOf(work);
    assert.equal(column.scrollTop, column.scrollHeight, 'a fresh box opens at its newest step');
    // The reader opens a step, then moves the box to the top to read it.
    buttons(column).find((b) => b.getAttribute('aria-expanded') === 'false').click();
    await sleep(0);
    column.scrollTop = 0;
    // A new step arrives and the work row draws again.
    render(view(61), host);
    await sleep(0);
    assert.equal(column.scrollTop, 0, 'the box keeps the place the reader chose');
  } finally { render(null, host); host.remove(); }
});
