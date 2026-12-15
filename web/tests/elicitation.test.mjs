// The elicitation panel draws only what its request declares. A schema it
// cannot draw is only its message and a decline: no input is invented for a
// field the schema never asked for, and no Submit answers a form the panel
// cannot show. A mode "question" request draws its real controls instead —
// option rows, a custom answer where allowed, or free text — and posts the
// canonical {selected, custom} the domain validates.
import { mockApi, calls, sleep } from './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { ElicitationCard, drawnFields } from '../components/elicitation.js';
import { applyFrame, historyItems, newTurn, ownerResolution } from '../lib/turn.js';

const { default: DOMPurify } = await import('/vendor/dompurify/purify.es.mjs');
if (!DOMPurify.addHook) DOMPurify.addHook = () => {};
const { Transcript } = await import('../components/transcript.js');

const FANCY = { type: 'object', properties: { pick: { type: 'fancypicker', title: 'Pick a colour' } }, required: ['pick'] };
const KNOWN = {
  type: 'object',
  properties: { name: { type: 'string', title: 'Name' }, agree: { type: 'boolean', title: 'Agree' } },
  required: ['name'],
};

const QUESTION = {
  id: 'q1', mode: 'question', message: 'Pick a colour',
  answerType: 'single_select', allowCustom: true, blocking: true,
  options: [
    { id: 'red', label: 'Red', description: 'warm' },
    { id: 'blue', label: 'Blue' },
  ],
};
const MULTI = {
  id: 'q2', mode: 'question', message: 'Pick toppings',
  answerType: 'multi_select', allowCustom: true, blocking: false,
  options: [
    { id: 'a', label: 'Alpha' },
    { id: 'b', label: 'Beta' },
    { id: 'c', label: 'Gamma' },
  ],
};
const FREE = { id: 'q3', mode: 'question', message: 'Anything else?', answerType: 'free_text', blocking: true };

// mount renders the card for one pending schema request and returns its host.
const mount = (schema) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const seg = { status: 'pending', answering: '', request: { id: 'r1', message: 'Which one?', schema } };
  render(html`<${ElicitationCard} room=${{ id: 'c_eli' }} seg=${seg} />`, host);
  return host;
};
// mountSeg renders the card for any request/segment pair.
const mountSeg = (request, seg = {}) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ElicitationCard} room=${{ id: 'c_eli' }} seg=${{ status: 'pending', answering: '', request, ...seg }} />`, host);
  return host;
};
const inputs = (host) => host.querySelectorAll('input');
const textareas = (host) => host.querySelectorAll('textarea');
const buttons = (host) => host.querySelectorAll('button').map((b) => b.textContent.trim()).filter(Boolean);
const rows = (host, role) => host.querySelectorAll(`button[role="${role}"]`);
const row = (host, role, label) => rows(host, role).find((b) => b.textContent.includes(label));
const submit = (host) => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Submit' || b.textContent.trim() === 'I’m done');
// The shim exposes disabled as an attribute, not a property.
const isDisabled = (b) => b.getAttribute('disabled') != null;
const fire = (el, type) => { const e = new Ev(type, { bubbles: true }); el.dispatchEvent(e); };
const settle = () => sleep(0);

test('the schema decides what is drawn: a field of an unknown type is not drawn as a guess', () => {
  assert.equal(drawnFields(FANCY), null);
  assert.deepEqual(drawnFields(KNOWN).map(([k]) => k), ['name', 'agree']);
  assert.equal(drawnFields(undefined), null, 'a request without a schema draws nothing');
  assert.deepEqual(drawnFields({ type: 'object', properties: {} }), [], 'an object with no fields is drawn, with none');
});

test('an unknown schema draws no input and no Submit: the message, and decline', () => {
  const host = mount(FANCY);
  assert.equal(inputs(host).length, 0, 'no input for a field the schema never asked for');
  assert.deepEqual(buttons(host), ['Decline'], 'decline is the one answer');
  render(null, host);
});

test('a known schema draws exactly its declared fields, and Submit answers them', () => {
  const host = mount(KNOWN);
  assert.deepEqual(inputs(host).map((i) => i.getAttribute('id')), ['eli-r1-name']);
  assert.deepEqual(buttons(host), ['Decline', 'Submit']);
  render(null, host);
});

// What the owner reads on a closed card: who answered. A fusion lead answering
// its sidekick's question is never shown as the owner's own answer — live, on
// the resolved frame, and after a reload, from the recorded part.
test('a question the lead answered reads as the lead\'s, live and from history', () => {
  const t = newTurn({ turnId: 't1', conversationId: 'c_eli', kind: 'send' });
  applyFrame(t, { type: 'turn.elicitation', payload: { id: 'e1', mode: 'form', message: 'Which store?', schema: KNOWN } });
  applyFrame(t, { type: 'turn.elicitation_resolved', payload: { id: 'e1', action: 'accept', by: 'lead' } });
  const live = t.segments.find((s) => s.kind === 'elicitation');
  const card = (seg) => {
    const host = doc.createElement('div');
    doc.body.appendChild(host);
    render(html`<${ElicitationCard} room=${{ id: 'c_eli' }} seg=${seg} />`, host);
    const text = host.textContent;
    render(null, host);
    return text;
  };
  assert.match(card(live), /Answered by the lead/);
  assert.equal(inputs(doc.body).length, 0, 'a closed card draws no inputs');

  const recorded = JSON.stringify({ id: 'e1', mode: 'form', message: 'Which store?', action: 'decline', resolvedBy: 'lead' });
  const items = historyItems([{ role: 'assistant', parts: [{ kind: 'elicitation', text: recorded }] }]);
  const seg = items.flatMap((m) => m.segments || [m]).find((x) => x.kind === 'elicitation');
  assert.ok(seg, 'the recorded question is in history');
  assert.match(card(seg), /Declined by the lead/);

  applyFrame(t, { type: 'turn.elicitation', payload: { id: 'e2', mode: 'form', message: 'Owner pick?', schema: KNOWN } });
  applyFrame(t, { type: 'turn.elicitation_resolved', payload: { id: 'e2', action: 'accept', by: 'owner' } });
  const owner = card(t.segments.findLast((s) => s.kind === 'elicitation'));
  assert.match(owner, /Answered/);
  assert.doesNotMatch(owner, /by the lead/, 'the owner\'s own answer carries no attribution');
});

// ---------- mode "question" ----------

test('a single_select question draws option rows, and Submit posts the canonical selection', async () => {
  mockApi({ 'POST /api/conversations/c_eli/elicitations/q1': {} });
  const host = mountSeg(QUESTION);
  const opts = rows(host, 'radio');
  assert.equal(opts.length, 2, 'one row per offered option');
  assert.equal(opts[0].getAttribute('aria-checked'), 'false');
  assert.ok(isDisabled(submit(host)), 'nothing chosen yet — Submit waits');
  opts[0].click();
  await settle();
  assert.equal(opts[0].getAttribute('aria-checked'), 'true');
  assert.equal(opts[1].getAttribute('aria-checked'), 'false');
  assert.ok(!isDisabled(submit(host)));
  submit(host).click();
  await settle();
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].body, { action: 'accept', content: { selected: ['red'] } });
  render(null, host);
});

test('single_select is XOR with the custom answer: each clears the other', async () => {
  mockApi({ 'POST /api/conversations/c_eli/elicitations/q1': {} });
  const host = mountSeg(QUESTION);
  const opts = rows(host, 'radio');
  const custom = inputs(host)[0];
  assert.ok(custom, 'allowCustom draws the custom field');

  opts[0].click();
  await settle();
  custom.value = 'green';
  fire(custom, 'input');
  await settle();
  assert.equal(opts[0].getAttribute('aria-checked'), 'false', 'typing custom drops the option');
  submit(host).click();
  await settle();
  assert.deepEqual(calls[0].body, { action: 'accept', content: { custom: 'green' } });
  render(null, host);

  // The other direction on a fresh card: picking an option clears custom.
  calls.length = 0;
  const host2 = mountSeg(QUESTION);
  const custom2 = inputs(host2)[0];
  custom2.value = 'green';
  fire(custom2, 'input');
  await settle();
  row(host2, 'radio', 'Blue').click();
  await settle();
  assert.equal(custom2.value, '', 'picking an option clears the custom text');
  submit(host2).click();
  await settle();
  assert.deepEqual(calls[0].body, { action: 'accept', content: { selected: ['blue'] } });
  render(null, host2);
});

test('multi_select keeps option order in selected and lets custom accompany it', async () => {
  mockApi({ 'POST /api/conversations/c_eli/elicitations/q2': {} });
  const host = mountSeg(MULTI);
  const opts = rows(host, 'checkbox');
  assert.equal(opts.length, 3);
  assert.ok(isDisabled(submit(host)), 'no option yet — Submit waits even with custom allowed');

  // Pick in reverse order; the posted selection follows the offered order.
  row(host, 'checkbox', 'Gamma').click();
  await settle();
  row(host, 'checkbox', 'Alpha').click();
  await settle();
  const custom = inputs(host)[0];
  custom.value = 'extra crispy';
  fire(custom, 'input');
  await settle();
  submit(host).click();
  await settle();
  assert.deepEqual(calls[0].body, { action: 'accept', content: { selected: ['a', 'c'], custom: 'extra crispy' } });
  render(null, host);
});

test('multi_select custom alone is not an answer: Submit stays disabled', async () => {
  const host = mountSeg(MULTI);
  const custom = inputs(host)[0];
  custom.value = 'just words';
  fire(custom, 'input');
  await settle();
  assert.ok(isDisabled(submit(host)), 'custom without a selection is invalid for multi_select');
  render(null, host);
});

test('free_text trims the answer and requires it non-empty', async () => {
  mockApi({ 'POST /api/conversations/c_eli/elicitations/q3': {} });
  const host = mountSeg(FREE);
  const area = textareas(host)[0];
  assert.ok(area, 'free_text draws a text area');
  assert.ok(isDisabled(submit(host)));
  area.value = '   ';
  fire(area, 'input');
  await settle();
  assert.ok(isDisabled(submit(host)), 'whitespace alone is not an answer');
  area.value = '  a small note  ';
  fire(area, 'input');
  await settle();
  submit(host).click();
  await settle();
  assert.deepEqual(calls[0].body, { action: 'accept', content: { custom: 'a small note' } });
  render(null, host);
});

test('a pending question shows its deadline; a closed one does not', async () => {
  const expiresAt = new Date(Date.now() + 15 * 60000).toISOString();
  const live = mountSeg({ ...QUESTION, expiresAt });
  assert.match(live.textContent, /Expires in 1[0-9] min/);
  render(null, live);

  const closed = mountSeg({ ...QUESTION, expiresAt }, { status: 'answered', action: 'accept', by: 'owner', content: { selected: ['red'] } });
  assert.doesNotMatch(closed.textContent, /Expires/);
  render(null, closed);
});

// ---------- closed states ----------

test('closed question cards distinguish every outcome and draw no controls', () => {
  const cases = [
    [{ status: 'answered', action: 'accept', by: 'owner' }, /Answered/],
    [{ status: 'declined', action: 'decline', by: 'owner' }, /Declined/],
    [{ status: 'expired', action: 'expired', by: 'expired' }, /Expired/],
    [{ status: 'withdrawn', action: 'unanswered', by: 'unanswered' }, /Withdrawn/],
    [{ status: 'unattended', action: 'cancel', by: 'unattended' }, /Unanswered — there was no one to ask/],
    [{ status: 'cancelled', action: 'cancel', by: 'owner' }, /Cancelled/],
  ];
  for (const [seg, re] of cases) {
    const host = mountSeg(QUESTION, seg);
    assert.match(host.textContent, re, JSON.stringify(seg));
    assert.equal(host.querySelectorAll('button').length, 0, 'a closed card has no buttons');
    assert.equal(inputs(host).length + textareas(host).length, 0, 'a closed card has no inputs');
    render(null, host);
  }
});

// ---------- accepted answers on closed cards ----------

test('an answered question card renders the option labels and custom text, never raw JSON', () => {
  const host = mountSeg(QUESTION, {
    status: 'answered', action: 'accept', by: 'owner',
    content: { selected: ['red', 'missing-id'], custom: 'green-ish' },
  });
  const text = host.textContent;
  assert.match(text, /Red/, 'the option label the owner picked');
  assert.match(text, /missing-id/, 'an unknown id falls back to itself');
  assert.match(text, /green-ish/, 'the custom answer');
  assert.doesNotMatch(text, /"selected"|"custom"/, 'no raw JSON keys');
  render(null, host);
});

test('a form answer lists its fields and hides password-looking values', () => {
  const schema = {
    type: 'object',
    properties: {
      name: { type: 'string', title: 'Name' },
      password: { type: 'string', format: 'password', title: 'Password' },
    },
  };
  const host = mountSeg(
    { id: 'f1', mode: 'form', message: 'Credentials?', schema },
    { status: 'answered', action: 'accept', by: 'owner', content: { name: 'Ana', password: 'hunter2' } },
  );
  const text = host.textContent;
  assert.match(text, /Ana/);
  assert.match(text, /\(hidden\)/);
  assert.doesNotMatch(text, /hunter2/, 'the secret value never renders');
  render(null, host);
});

test('history carries the question fields and content into the same card', () => {
  const recorded = JSON.stringify({
    id: 'q1', mode: 'question', message: 'Pick a colour', answerType: 'single_select',
    allowCustom: true, blocking: true,
    options: QUESTION.options,
    action: 'accept', resolvedBy: 'owner', content: { selected: ['blue'], custom: 'navy' },
  });
  const items = historyItems([{ role: 'assistant', parts: [{ kind: 'elicitation', text: recorded }] }]);
  const seg = items.flatMap((m) => m.segments || [m]).find((x) => x.kind === 'elicitation');
  assert.equal(seg.status, 'answered');
  const host = mountSeg(seg.request, seg);
  const text = host.textContent;
  assert.match(text, /Blue/);
  assert.match(text, /navy/);
  assert.doesNotMatch(text, /"selected"/);
  render(null, host);
});

// ---------- reducer ----------

test('the resolved frame stores the outcome and the accepted content', () => {
  const t = newTurn({ turnId: 't1', conversationId: 'c_eli', kind: 'send' });
  applyFrame(t, { type: 'turn.elicitation', payload: QUESTION });
  applyFrame(t, { type: 'turn.elicitation_resolved', payload: { id: 'q1', action: 'accept', by: 'owner', content: { selected: ['red'] } } });
  const seg = t.segments.find((s) => s.kind === 'elicitation');
  assert.equal(seg.status, 'answered');
  assert.deepEqual(seg.content, { selected: ['red'] });

  applyFrame(t, { type: 'turn.elicitation', payload: { ...QUESTION, id: 'q4' } });
  applyFrame(t, { type: 'turn.elicitation_resolved', payload: { id: 'q4', action: 'expired', by: 'expired' } });
  assert.equal(t.segments.findLast((s) => s.kind === 'elicitation').status, 'expired', 'an expired question is not an answer');
});

test('each machine resolution maps to its own closed state', () => {
  const t = newTurn({ turnId: 't1', conversationId: 'c_eli', kind: 'send' });
  const outcomes = [
    ['accept', 'owner', 'answered'],
    ['decline', 'owner', 'declined'],
    ['expired', 'expired', 'expired'],
    ['unanswered', 'unanswered', 'withdrawn'],
    ['cancel', 'unattended', 'unattended'],
    ['cancel', 'owner', 'cancelled'],
  ];
  for (const [action, by, want] of outcomes) {
    applyFrame(t, { type: 'turn.elicitation', payload: { ...QUESTION, id: `x-${action}-${by}` } });
    applyFrame(t, { type: 'turn.elicitation_resolved', payload: { id: `x-${action}-${by}`, action, by } });
    assert.equal(t.segments.findLast((s) => s.kind === 'elicitation').status, want, `${action}/${by}`);
  }
});

// ---------- harness resolution lines ----------

const RESOLUTION_LINE = JSON.stringify({
  type: 'owner_question_resolution', questionId: 'q1', outcome: 'answered',
  action: 'accept', resolvedBy: 'owner', answer: { selected: ['red'], custom: 'green-ish' },
});

test('ownerResolution parses only the exact injected record', () => {
  assert.equal(ownerResolution(RESOLUTION_LINE).questionId, 'q1');
  assert.equal(ownerResolution('{"type":"other"}'), null);
  assert.equal(ownerResolution('{"type":"owner_question_resolution"}'), null, 'no questionId — not the record');
  assert.equal(ownerResolution('plain text'), null);
  assert.equal(ownerResolution('{bad json'), null);
  assert.equal(ownerResolution(null), null);
});

// roomForTranscript mounts the transcript over one room's messages/live.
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

test('a harness resolution line in history renders as a resolution row, not a note or bubble', () => {
  const host = mountTranscript(roomForTranscript([
    { id: 'u1', role: 'user', userType: 'harness', content: RESOLUTION_LINE },
    { id: 'u2', role: 'user', userType: 'harness', content: 'ordinary harness note' },
  ]));
  const text = host.textContent;
  assert.match(text, /Question resolution — answered/);
  assert.match(text, /Thoughts/, 'non-matching harness text opens through Thoughts');
  assert.doesNotMatch(text, /Context note/, 'the Context note control is gone');
  assert.doesNotMatch(text, /owner_question_resolution/, 'the raw JSON never shows');
  render(null, host);
});

test('a live harness steer carrying the resolution renders the same row', () => {
  const t = newTurn({ turnId: 't1', conversationId: 'c_1', kind: 'send' });
  applyFrame(t, { type: 'turn.steer', payload: { inputId: 'm1', text: RESOLUTION_LINE, userType: 'harness', final: true } });
  const host = mountTranscript(roomForTranscript([], t));
  assert.match(host.textContent, /Question resolution — answered/);
  assert.doesNotMatch(host.textContent, /owner_question_resolution/);
  render(null, host);
});
