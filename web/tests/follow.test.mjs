// The follow decision on its own: which gestures and positions keep the
// transcript pinned to its bottom, and which must never take the position
// away from the reader.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { installDOM, doc } from './dom.mjs';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { sleep } from './env.mjs';
import {
  BACK, newFollow, followAway, followToward, followScrolled,
  followWrote, followResized, followHeld, followJump, followEnter, useFollow,
} from '../lib/follow.js';

function FollowHarness({ startAway = false }) {
  const scroller = useRef();
  const [innerH, setInnerH] = useState(100);
  const follow = useFollow(scroller, { key: 't1', startAway });
  return html`<div>
    <button type="button" data-grow onClick=${() => setInnerH((h) => h + 80)}>grow</button>
    <button type="button" data-hold-on onClick=${() => follow.hold(true)}>hold</button>
    <button type="button" data-hold-off onClick=${() => follow.hold(false)}>release</button>
    <div ref=${scroller} data-scroller style=${{ height: '200px', overflow: 'auto' }}>
      <div style=${{ height: innerH + 'px' }}></div>
    </div>
  </div>`;
}

test('a slow scroll up is not undone by the scroll event that follows it', () => {
  const f = newFollow();
  // A wheel step up releases at once …
  assert.equal(followAway(f), true);
  assert.equal(f.stick, false);
  // … and the small step it lands on — still within reach of the bottom — is
  // not the reader coming back. This is the tick that used to re-arm the pin.
  assert.equal(followScrolled(f, 3), false);
  assert.equal(followScrolled(f, BACK - 1), false);
  assert.equal(f.stick, false);
  // More slow steps stay away.
  for (const dist of [9, 20, 40, 60]) assert.equal(followScrolled(f, dist), false);
  assert.equal(f.stick, false);
});

test('scrolling back down to the bottom follows again', () => {
  const f = newFollow();
  followAway(f);
  followScrolled(f, 200);
  assert.equal(f.stick, false);
  // Downward intent, then the step that lands near the bottom.
  followToward(f);
  assert.equal(followScrolled(f, 40), false, 'not yet');
  followToward(f);
  assert.equal(followScrolled(f, BACK), true);
  assert.equal(f.stick, true);
});

test('a wheel tick down at the very bottom follows again', () => {
  const f = newFollow();
  followAway(f);
  assert.equal(f.stick, false);
  followToward(f);
  assert.equal(followScrolled(f, 0), true, 'the reader asked for the bottom');
});

test('a position this page wrote never re-arms the pin', () => {
  const f = newFollow();
  followAway(f);
  // a prepend restored, or a pin written for another reason
  followWrote(f);
  assert.equal(followScrolled(f, 0), false);
  assert.equal(f.stick, false);
  // the same press the page itself made cannot stand in for the reader either
  followHeld(f, true);
  followWrote(f);
  assert.equal(followScrolled(f, 0), false);
});

test('a contact area that changed under the reader does not re-arm it', () => {
  const f = newFollow();
  followToward(f);
  followAway(f);
  // a keyboard closing makes the page taller: the reader is suddenly closer
  // to the bottom without having moved
  followResized(f);
  assert.equal(followScrolled(f, 0), false);
  assert.equal(f.stick, false);
  // their next gesture is heard again
  followToward(f);
  assert.equal(followScrolled(f, 0), true);
});

test('a position clearly away from the bottom releases, however it got there', () => {
  const f = newFollow();
  assert.equal(followScrolled(f, 400), true);
  assert.equal(f.stick, false);
  // already away: nothing to report
  assert.equal(followScrolled(f, 500), false);
});

test('a finger or button held on the transcript blocks the pin', () => {
  const f = newFollow();
  followHeld(f, true);
  assert.equal(f.held, true);
  followHeld(f, false);
  assert.equal(f.held, false);
});

test('the chip follows the reader back, and a new thread starts at its bottom', () => {
  const f = newFollow();
  followAway(f);
  assert.equal(followJump(f), true);
  assert.equal(f.stick, true);
  followAway(f);
  assert.equal(followJump(f), true);
});

test('text growing below a held position does not count as the reader leaving', () => {
  const f = newFollow();
  f.paused = true;
  assert.equal(followScrolled(f, 500), false);
  assert.equal(f.stick, true, 'the reader still follows once the hold ends');
  followAway(f);
  assert.equal(f.stick, false, 'a gesture up still leaves');
  f.paused = false;
  followJump(f);
  assert.equal(followScrolled(f, 500), true);
  assert.equal(f.stick, false);
});

test('useFollow returns the same hold on every render', async () => {
  installDOM();
  globalThis.ResizeObserver = class { observe() {} disconnect() {} };
  const seen = [];
  function Harness() {
    const scroller = useRef();
    const [, bump] = useState(0);
    const follow = useFollow(scroller, { key: 'hold-id' });
    seen.push(follow.hold);
    return html`<div>
      <button type="button" data-bump onClick=${() => bump((n) => n + 1)}>bump</button>
      <div ref=${scroller} data-scroller style=${{ height: '100px', overflow: 'auto' }}><div style=${{ height: '200px' }}></div></div>
    </div>`;
  }
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Harness} />`, host);
    await sleep(20);
    const btn = host.querySelector('[data-bump]');
    btn.click();
    await sleep(20);
    btn.click();
    await sleep(20);
    assert.ok(seen.length >= 2, 'the harness did not re-render');
    assert.ok(seen.every((h) => h === seen[0]), 'hold changed identity across a re-render');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('hold pauses follow until release without moving a reader who scrolled away', async () => {
  installDOM();
  globalThis.ResizeObserver = class { observe() {} disconnect() {} };
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${FollowHarness} />`, host);
  await sleep(20);
  const scroller = host.querySelector('[data-scroller]');
  scroller.scrollTop = 0;
  host.querySelector('[data-hold-on]').click();
  host.querySelector('[data-grow]').click();
  await sleep(20);
  assert.equal(scroller.scrollTop, 0, 'follow moved the scroller while held');
  scroller.scrollTop = 40;
  host.querySelector('[data-hold-off]').click();
  assert.equal(scroller.scrollTop, 40, 'release pulled a reader who had scrolled away');
  host.querySelector('[data-grow]').click();
  await sleep(20);
  assert.ok(scroller.scrollTop > 0, 'release did not pin to the bottom after growth');
  render(null, host);
  host.remove();
});

test('startAway enters a room away from the bottom; without it the entry jumps', () => {
  const f = newFollow();
  assert.equal(followEnter(f, true), true, 'stick released for the restore');
  assert.equal(f.stick, false);
  const g = newFollow();
  followEnter(g, false);
  assert.equal(g.stick, true, 'the usual jump to the bottom');
});
