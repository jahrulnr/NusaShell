// The question dock holds every ask the owner has not answered above the
// composer: a pending one answers there, a closed one waits to be dismissed.
// Answered and declined asks stay in the transcript only.
import { installDOM, doc } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { QuestionDock } from '../components/elicitation.js';
import { askInline, dismissAsk, openAsks, DISMISSED_MAX } from '../lib/turn.js';

const ask = (id, status, extra = {}) => ({
  kind: 'elicitation', status, action: '', by: '',
  request: {
    id, mode: 'question', message: `Question ${id}`, answerType: 'single_select', blocking: false,
    options: [{ id: 'a', label: 'Alpha' }, { id: 'b', label: 'Beta' }],
  },
  ...extra,
});

test('openAsks keeps pending and unanswered closed asks, drops answered ones', () => {
  const room = {
    live: { segments: [ask('live-pending', 'pending'), ask('live-answered', 'answered')] },
    messages: [],
  };
  assert.deepEqual(openAsks(room).map((s) => s.request.id), ['live-pending']);
});

test('a closed ask leaves the dock only once dismissed, then draws inline', () => {
  const expired = ask('expired-1', 'expired');
  const room = { live: { segments: [expired] }, messages: [] };
  assert.equal(askInline(room, expired), false);
  assert.deepEqual(openAsks(room).map((s) => s.request.id), ['expired-1']);
  dismissAsk(room, 'expired-1');
  assert.equal(askInline(room, expired), true);
  assert.deepEqual(openAsks(room), []);
});

test('a dismissal is the room\'s own: the same id stays open in another room', () => {
  const seg = ask('shared-1', 'expired');
  const x = { live: { segments: [seg] }, messages: [] };
  const y = { live: { segments: [ask('shared-1', 'expired')] }, messages: [] };
  dismissAsk(x, 'shared-1');
  assert.equal(askInline(x, seg), true);
  assert.deepEqual(openAsks(x), []);
  assert.equal(askInline(y, y.live.segments[0]), false);
  assert.deepEqual(openAsks(y).map((s) => s.request.id), ['shared-1'], 'room Y never heard the dismissal');
});

test('a pending ask never draws inline, and an answered one always does', () => {
  const room = {};
  assert.equal(askInline(room, ask('p', 'pending')), false);
  assert.equal(askInline(room, ask('d', 'declined')), true);
  assert.equal(askInline(room, ask('a', 'answered')), true);
});

test('a closed ask waits for the kept view; a pending one never does', () => {
  const room = {
    live: { segments: [ask('closed-1', 'withdrawn'), ask('pending-1', 'pending')] },
    messages: [],
    view: { ready: false },
  };
  assert.deepEqual(openAsks(room).map((s) => s.request.id), ['pending-1'], 'the closed ask holds until the view lands');
  room.view.ready = true;
  assert.deepEqual(openAsks(room).map((s) => s.request.id), ['closed-1', 'pending-1'], 'ready reveals the undismissed closed ask');
});

test('dismissals keep the newest DISMISSED_MAX ids', () => {
  const room = {};
  for (let i = 0; i < DISMISSED_MAX + 1; i++) dismissAsk(room, 'q' + i);
  assert.equal(room.dismissedAsks.length, DISMISSED_MAX);
  assert.equal(room.dismissedAsks[0], 'q1', 'the oldest id fell off');
  assert.equal(room.dismissedAsks.at(-1), 'q' + DISMISSED_MAX);
  assert.ok(!room.dismissedAsks.includes('q0'));
});

test('the dock pages n of N across open asks and names the closed ones', () => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const room = {
    id: 'c_dock',
    live: { segments: [ask('dock-1', 'pending'), ask('dock-2', 'withdrawn')] },
    messages: [],
  };
  render(html`<${QuestionDock} room=${room} />`, host);
  assert.match(host.textContent, /1 of 2/);
  assert.match(host.textContent, /Question dock-1/);
  assert.doesNotMatch(host.textContent, /Decline/, 'skip lives in the dock header, not the card');
  assert.ok([...host.querySelectorAll('button')].some((b) => b.getAttribute('aria-label') === 'Skip question'), 'skip is a dock button');
});
