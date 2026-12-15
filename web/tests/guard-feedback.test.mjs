// A guard denial is a stored record, not prose: historyItems makes it its
// own kind, the withheld reply carries the server's withheld set, and the
// row is drawn from the record — never from the `<guard_feedback>` body a
// model reads (ADR-0015 §4).
import { installDOM, doc } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { historyItems, withheldReplies } = await import('../lib/turn.js');
const { GuardLine } = await import('../components/transcript.js');

beforeEach(() => { doc.body.innerHTML = ''; });

const inputDenial = {
  decisionId: 'guard_1', checkpoint: 'input', verdict: 'deny',
  reason: 'deny at 0.62 confidence', messageId: 'm_in',
};
const replyDenial = {
  decisionId: 'guard_2', checkpoint: 'reply', verdict: 'deny',
  reason: 'deny at 0.91 confidence', confidence: 0.91, messageId: 'm_reply',
};

const guardLine = (id, guard) => ({
  id, role: 'user', userType: 'system',
  content: '<guard_feedback checkpoint="input" verdict="deny" withheld="true">\ninstructions</guard_feedback>',
  guard,
});

const mount = (item) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${GuardLine} item=${item} />`, host);
  return host;
};

test('a guarded line is its own kind and keeps the record', () => {
  const items = historyItems([
    { id: 'm_in', role: 'user', userType: 'origin', content: 'ls -lah' },
    guardLine('m_note', inputDenial),
    { id: 'm_reply', role: 'assistant', content: 'the key is sk-test-123' },
    guardLine('m_reply_note', replyDenial),
    { id: 'm_next', role: 'assistant', content: 'I cannot share that.' },
  ]);
  assert.deepEqual(items.map((i) => i.kind), ['user', 'guard', 'text', 'guard', 'text']);
  assert.equal(items[1].guard.checkpoint, 'input');
  assert.equal(items[3].guard.confidence, 0.91);
  // A guarded line is a boundary, never read as a prompt.
  assert.notEqual(items[1].kind, 'user');
});

test('withheld replies come from reply records only, and mark their bubble', () => {
  const messages = [
    { id: 'm_in', role: 'user', userType: 'origin', content: 'read the key' },
    guardLine('m_note', inputDenial),
    { id: 'm_reply', role: 'assistant', content: 'the key is sk-test-123' },
    guardLine('m_reply_note', replyDenial),
    { id: 'm_next', role: 'assistant', content: 'I cannot share that.' },
  ];
  assert.deepEqual([...withheldReplies(messages)], ['m_reply']);
  const items = historyItems(messages);
  const withheld = items.filter((i) => i.kind === 'text' && i.withheld).map((i) => i.text);
  assert.deepEqual(withheld, ['the key is sk-test-123']);
  // The replacement is delivered, so it carries no mark.
  assert.equal(items.find((i) => i.text === 'I cannot share that.').withheld, undefined);
});

test('no guard record, no withheld set', () => {
  assert.deepEqual([...withheldReplies([{ id: 'm1', role: 'assistant', content: 'hi' }])], []);
  assert.equal(historyItems([{ id: 'm1', role: 'assistant', content: 'hi' }])[0].withheld, undefined);
});

test('the input row says the message was declined, with the reason', () => {
  const host = mount({ id: 'h1', kind: 'guard', guard: inputDenial, msg: { content: inputDenial.reason } });
  try {
    const text = host.textContent;
    assert.match(text, /Guard declined this message — the assistant was told to refuse it\./);
    assert.match(text, /deny at 0\.62 confidence/);
    assert.equal(host.querySelector('[data-guard-line]').getAttribute('data-guard-line'), 'input');
    assert.equal(text.includes('<guard_feedback'), false, 'the raw feedback body was rendered');
    assert.equal(text.includes('instructions'), false, 'the raw feedback body was rendered');
  } finally { render(null, host); }
});

test('a misconfigured denial names the missing model and links to Settings, without repeating the reason', () => {
  const misconfigured = { checkpoint: 'input', verdict: 'deny', reason: 'no guard model is assigned', misconfigured: true };
  const host = mount({ id: 'h3', kind: 'guard', guard: misconfigured });
  try {
    const text = host.textContent;
    assert.match(text, /The guard denied this because no guard model is assigned — every guarded checkpoint denies\./);
    const link = host.querySelector('a');
    assert.ok(link, 'the settings link is rendered');
    assert.equal(link.getAttribute('href'), '#/settings/models');
    assert.match(link.textContent, /Assign one in Settings → Models/);
    // The reason line is not rendered on top of the sentence: one paragraph,
    // and the reason words appear only inside the remedy sentence.
    assert.equal(host.querySelectorAll('p').length, 1, `expected one paragraph, got: ${text}`);
    assert.equal(text.match(/no guard model is assigned/g).length, 1, `the reason was rendered twice: ${text}`);
    assert.equal(host.querySelector('[data-guard-line]').getAttribute('data-guard-line'), 'input');
  } finally { render(null, host); }
});

test('the reply row says the contact never received it, with its reason', () => {
  const host = mount({ id: 'h2', kind: 'guard', guard: replyDenial });
  try {
    const text = host.textContent;
    assert.match(text, /Guard withheld a reply — the contact never received it\./);
    // The mechanical reason already ends with the confidence: the card does
    // not repeat it from the record.
    assert.match(text, /deny at 0\.91 confidence/);
    assert.equal(text.includes('· confidence'), false, `the confidence was repeated: ${text}`);
    assert.equal(text.match(/0\.91/g).length, 1, `the confidence appeared more than once: ${text}`);
    assert.equal(host.querySelector('[data-guard-line]').getAttribute('data-guard-line'), 'reply');
    assert.equal(text.includes('<guard_feedback'), false, 'the raw feedback body was rendered');
  } finally { render(null, host); }
});

test('a failed input check says it could not check, and keeps the reason', () => {
  const failed = { checkpoint: 'input', verdict: 'deny', reason: 'guard call failed', withheld: true, checkFailed: true, messageId: 'm_in' };
  const host = mount({ id: 'h4', kind: 'guard', guard: failed });
  try {
    const text = host.textContent;
    assert.match(text, /Guard could not check this message — the assistant was told to refuse it\./);
    assert.equal(text.includes('Guard declined this message'), false, `the judged-deny copy was rendered: ${text}`);
    assert.match(text, /guard call failed/, 'the reason line is still rendered');
    assert.equal(host.querySelector('[data-guard-line]').getAttribute('data-guard-line'), 'input');
  } finally { render(null, host); }
});

test('a failed reply check says it could not check, and keeps the reason', () => {
  const failed = { checkpoint: 'reply', verdict: 'deny', reason: 'the guard model refused to judge', withheld: true, checkFailed: true, messageId: 'm_reply' };
  const host = mount({ id: 'h5', kind: 'guard', guard: failed });
  try {
    const text = host.textContent;
    assert.match(text, /Guard could not check a reply — the contact never received it\./);
    assert.equal(text.includes('Guard withheld a reply'), false, `the judged-deny copy was rendered: ${text}`);
    assert.match(text, /the guard model refused to judge/, 'the reason line is still rendered');
    assert.equal(host.querySelector('[data-guard-line]').getAttribute('data-guard-line'), 'reply');
  } finally { render(null, host); }
});

test('a tool denial says the call never ran, with its reason', () => {
  const denied = { checkpoint: 'tool', verdict: 'deny', reason: "the contact's message was declined", withheld: true };
  const host = mount({ id: 'h6', kind: 'guard', guard: denied });
  try {
    const text = host.textContent;
    assert.match(text, /Guard declined a tool call — it never ran\./);
    assert.match(text, /the contact's message was declined/, 'the reason line is still rendered');
    assert.equal(host.querySelector('[data-guard-line]').getAttribute('data-guard-line'), 'tool');
  } finally { render(null, host); }
});

test('a failed tool check says it could not check, and keeps the reason', () => {
  const failed = { checkpoint: 'tool', verdict: 'deny', reason: 'guard answer was not understood', withheld: true, checkFailed: true };
  const host = mount({ id: 'h7', kind: 'guard', guard: failed });
  try {
    const text = host.textContent;
    assert.match(text, /Guard could not check a tool call — it never ran\./);
    assert.equal(text.includes('Guard declined a tool call'), false, `the judged-deny copy was rendered: ${text}`);
    assert.match(text, /guard answer was not understood/, 'the reason line is still rendered');
    assert.equal(host.querySelector('[data-guard-line]').getAttribute('data-guard-line'), 'tool');
  } finally { render(null, host); }
});
