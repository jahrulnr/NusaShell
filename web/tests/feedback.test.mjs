// The reply-rating rules and the buttons that carry them: what a thumb
// press does to the stored verdict, what a chip adds to the draft, when
// the counter wakes — and the popup's send, skip, and failure paths
// against the documented feedback routes.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { afterEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { FeedbackButtons } from '../components/feedback.js';
import {
  FEEDBACK_CHIPS, FEEDBACK_COUNT_FROM, FEEDBACK_LABELS, FEEDBACK_REASON_MAX, FEEDBACK_TITLES,
  chipAppend, feedbackClick, feedbackCount,
} from '../lib/feedback.js';
import { dismissToast, state } from '../lib/store.js';

const until = async (ok, message, ms = 1000) => {
  const end = Date.now() + ms;
  for (;;) {
    const v = ok();
    if (v) return v;
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const settle = () => sleep(0);
const fire = (el, type) => { el.dispatchEvent(new Ev(type, { bubbles: true })); };

const dialog = () => doc.querySelector('[role="dialog"]');
const thumb = (host, label) => [...host.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === label);
const chip = (label) => [...(dialog()?.querySelectorAll('button') || [])].find((b) => b.textContent.trim() === label);
// The shim has no value property on a textarea — Preact writes the
// attribute, and a test types by setting the property then firing input.
const draft = () => area()?.getAttribute('value') ?? '';
const type = (el, text) => { el.value = text; fire(el, 'input'); };
const area = () => dialog()?.querySelector('textarea');
const popupButton = (text) => [...(dialog()?.querySelectorAll('button') || [])].find((b) => b.textContent.trim() === text);
const isDisabled = (b) => b == null || b.getAttribute('disabled') != null;
const puts = () => calls.filter((c) => c.method === 'PUT');

let host;
const room = { id: 'c1', messages: [] };
const msg = { id: 'm1', role: 'assistant', content: 'the answer', feedback: null };
// The PUT answers the rating as stored — echoing the request keeps the
// mock honest across verdict switches.
const ratingEcho = (call) => ({ verdict: call.body.verdict, reason: call.body.reason || '', updatedAt: 7 });
const ratingApi = (extra = {}) => mockApi({
  'PUT /api/conversations/c1/messages/m1/feedback': ratingEcho,
  'DELETE /api/conversations/c1/messages/m1/feedback': [204, null],
  ...extra,
});

function mount() {
  room.messages = [msg];
  host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${FeedbackButtons} room=${room} messageId=${msg.id} feedback=${msg.feedback} />`, host);
  return host;
}
// The transcript re-renders on every store tick with the message's fresh
// feedback — the test does the same after each stored rating.
function rerender() {
  render(html`<${FeedbackButtons} room=${room} messageId=${msg.id} feedback=${msg.feedback} />`, host);
}

afterEach(() => {
  if (host) render(null, host);
  host = null;
  msg.feedback = null;
  while (state.toasts[0]) dismissToast(state.toasts[0].id);
});

test('a thumb press clears, sets, or switches the stored verdict', () => {
  assert.equal(feedbackClick(null, 'like'), 'set');
  assert.equal(feedbackClick(null, 'dislike'), 'set');
  assert.equal(feedbackClick({ verdict: 'dislike' }, 'like'), 'switch');
  assert.equal(feedbackClick({ verdict: 'like' }, 'dislike'), 'switch');
  assert.equal(feedbackClick({ verdict: 'like' }, 'like'), 'clear');
  assert.equal(feedbackClick({ verdict: 'dislike' }, 'dislike'), 'clear');
});

test('a chip appends to the draft with one space and never replaces it', () => {
  assert.equal(chipAppend('', 'Wrong'), 'Wrong');
  assert.equal(chipAppend('   ', 'Wrong'), 'Wrong');
  assert.equal(chipAppend('too vague', 'Wrong'), 'too vague Wrong');
  assert.equal(chipAppend('typed  ', 'Wrong'), 'typed Wrong');
});

test('the counter wakes past 400 and the copy is the settled one', () => {
  assert.equal(FEEDBACK_COUNT_FROM, 400);
  assert.equal(FEEDBACK_REASON_MAX, 500);
  assert.equal(feedbackCount(FEEDBACK_COUNT_FROM), false);
  assert.equal(feedbackCount(FEEDBACK_COUNT_FROM + 1), true);
  assert.equal(FEEDBACK_TITLES.like, 'What made this answer good?');
  assert.equal(FEEDBACK_TITLES.dislike, 'What was wrong with this answer?');
  assert.deepEqual(FEEDBACK_CHIPS.like, ['Accurate', 'Clear', 'Right tone']);
  assert.deepEqual(FEEDBACK_CHIPS.dislike, ['Wrong', 'Off-topic', 'Too long', 'Incomplete']);
  assert.equal(FEEDBACK_LABELS.like, 'Good answer');
  assert.equal(FEEDBACK_LABELS.dislike, 'Bad answer');
});

test('the thumbs carry the settled names, and only the active one is pressed', () => {
  msg.feedback = { verdict: 'dislike', reason: '', updatedAt: 1 };
  mount();
  const up = thumb(host, 'Good answer');
  const down = thumb(host, 'Bad answer');
  assert.equal(up.getAttribute('title'), 'Good answer');
  assert.equal(down.getAttribute('title'), 'Bad answer');
  assert.equal(up.getAttribute('aria-pressed'), 'false');
  assert.equal(down.getAttribute('aria-pressed'), 'true');
  assert.equal(down.className.includes('text-accent'), true, 'the active thumb wears the accent');
  render(null, host);
});

test('an unrated thumb saves the verdict, then the popup asks why', async () => {
  ratingApi();
  mount();
  thumb(host, 'Bad answer').click();
  await until(() => msg.feedback?.verdict === 'dislike', 'the verdict was not stored');
  const put = puts()[0];
  assert.equal(put.url, '/api/conversations/c1/messages/m1/feedback');
  assert.deepEqual(put.body, { verdict: 'dislike' }, 'the first save carries no reason');
  await until(() => dialog()?.textContent.includes('What was wrong with this answer?'), 'the popup did not open');
  for (const label of ['Wrong', 'Off-topic', 'Too long', 'Incomplete']) assert.ok(chip(label), `chip ${label} missing`);
  render(null, host);
});

test('a chip appends, Send trims the reason into the PUT, and the popup closes', async () => {
  ratingApi();
  mount();
  thumb(host, 'Bad answer').click();
  await until(() => dialog(), 'the popup did not open');
  chip('Wrong').click();
  await settle();
  assert.equal(draft(), 'Wrong');
  type(area(), '  Wrong and far too vague  ');
  await settle();
  popupButton('Send').click();
  await until(() => puts().length === 2, 'Send did not PUT');
  assert.deepEqual(puts()[1].body, { verdict: 'dislike', reason: 'Wrong and far too vague' });
  await until(() => !dialog(), 'the popup stayed open after Send');
  render(null, host);
});

test('Ctrl+Enter sends and Skip saves the verdict alone', async () => {
  ratingApi();
  mount();
  thumb(host, 'Good answer').click();
  await until(() => dialog()?.textContent.includes('What made this answer good?'), 'the like popup did not open');
  type(area(), 'clear and correct');
  await settle();
  const enter = new Ev('keydown', { bubbles: true });
  enter.key = 'Enter';
  enter.ctrlKey = true;
  area().dispatchEvent(enter);
  await until(() => puts().length === 2, 'Ctrl+Enter did not send');
  assert.deepEqual(puts()[1].body, { verdict: 'like', reason: 'clear and correct' });
  await until(() => !dialog(), 'the popup stayed open');
  // Reopen through the other thumb's switch, then Skip.
  rerender();
  thumb(host, 'Bad answer').click();
  await until(() => puts().length === 3 && dialog()?.textContent.includes('What was wrong'), 'the switch popup did not open');
  assert.deepEqual(puts()[2].body, { verdict: 'dislike' }, 'the switch saves the new verdict alone');
  popupButton('Skip').click();
  await until(() => puts().length === 4, 'Skip did not PUT');
  assert.deepEqual(puts()[3].body, { verdict: 'dislike' }, 'Skip sends the verdict with no reason');
  render(null, host);
});

test('the active thumb clears the rating with DELETE', async () => {
  msg.feedback = { verdict: 'like', reason: '', updatedAt: 3 };
  ratingApi();
  mount();
  thumb(host, 'Good answer').click();
  await until(() => msg.feedback === null, 'the rating was not cleared');
  const del = calls.find((c) => c.method === 'DELETE');
  assert.equal(del.url, '/api/conversations/c1/messages/m1/feedback');
  assert.equal(dialog(), null, 'clearing never opens the popup');
  render(null, host);
});

test('the other thumb switches the verdict and reopens the popup empty', async () => {
  msg.feedback = { verdict: 'like', reason: 'was good', updatedAt: 3 };
  ratingApi();
  mount();
  thumb(host, 'Bad answer').click();
  await until(() => msg.feedback?.verdict === 'dislike', 'the switch was not stored');
  await until(() => dialog()?.textContent.includes('What was wrong with this answer?'), 'the popup did not reopen');
  assert.equal(draft(), '', 'the reason field starts empty on a switch');
  assert.deepEqual(puts()[0].body, { verdict: 'dislike' });
  render(null, host);
});

test('a failed save keeps the popup open with the error line and the saved rating', async () => {
  ratingApi();
  mount();
  thumb(host, 'Bad answer').click();
  await until(() => dialog(), 'the popup did not open');
  // The popup's own save now fails; the press-saved rating must not move.
  ratingApi({ 'PUT /api/conversations/c1/messages/m1/feedback': [500, { code: 'internal', detail: 'db gone' }] });
  type(area(), 'a reason');
  await settle();
  popupButton('Send').click();
  await until(() => dialog()?.textContent.includes('Feedback was not saved. Try again.'), 'the error line did not show');
  assert.equal(msg.feedback?.verdict, 'dislike', 'the press-saved rating is untouched');
  assert.equal(isDisabled(popupButton('Send')), false, 'Send is usable again after the failure');
  render(null, host);
});

// The reply footer reveals nothing on hover: both thumbs stay visible,
// rated or not — no opacity-0 anywhere in the pair.
test('the rating thumbs carry no hover-hidden opacity class', () => {
  ratingApi();
  mount();
  const assertVisible = () => {
    for (const el of [host.querySelector('div'), thumb(host, 'Good answer'), thumb(host, 'Bad answer')]) {
      assert.ok(el, 'thumb pair rendered');
      assert.equal(el.getAttribute('class').includes('opacity-0'), false, el.getAttribute('class'));
    }
  };
  assertVisible();
  msg.feedback = { verdict: 'like', reason: '', updatedAt: 1 };
  rerender();
  assertVisible();
});
