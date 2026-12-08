// The elicitation panel draws only the fields its schema declares. A schema it
// cannot draw is only its message and a decline: no input is invented for a field
// the schema never asked for, and no Submit answers a form the panel cannot show.
import './env.mjs';
import { installDOM, doc } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { ElicitationCard, drawnFields } from '../components/elicitation.js';
import { applyFrame, historyItems, newTurn } from '../lib/turn.js';

const FANCY = { type: 'object', properties: { pick: { type: 'fancypicker', title: 'Pick a colour' } }, required: ['pick'] };
const KNOWN = {
  type: 'object',
  properties: { name: { type: 'string', title: 'Name' }, agree: { type: 'boolean', title: 'Agree' } },
  required: ['name'],
};

// mount renders the card for one pending request and returns its host.
const mount = (schema) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const seg = { status: 'pending', answering: '', request: { id: 'r1', message: 'Which one?', schema } };
  render(html`<${ElicitationCard} room=${{ id: 'c_eli' }} seg=${seg} />`, host);
  return host;
};
const inputs = (host) => host.querySelectorAll('input');
const buttons = (host) => host.querySelectorAll('button').map((b) => b.textContent.trim()).filter(Boolean);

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
