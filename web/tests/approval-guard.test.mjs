// A guard escalation on the approval card: badge, contact · checkpoint,
// and the reason above the ordinary allow/deny buttons; an ordinary
// approval renders unchanged.
import { installDOM, doc } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { ApprovalCard } = await import('../components/transcript.js');

const mount = (seg) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${ApprovalCard} room=${{}} seg=${seg} />`, host);
  return host;
};

beforeEach(() => { doc.body.innerHTML = ''; });

const OPTIONS = [
  { id: 'allow', name: 'Allow', choice: 'allow_once' },
  { id: 'deny', name: 'Deny', choice: 'reject_once' },
];

test('a guard escalation shows its badge, contact, checkpoint, and reason', () => {
  const host = mount({
    id: 't1:apr:1', kind: 'approval', status: 'pending', optionId: '',
    request: {
      id: 'apr_1', title: 'Guard: Ana — reply: reads secrets', action: 'other', input: 'the reply',
      options: OPTIONS,
      guard: { checkpoint: 'reply', contact: 'Ana', reason: 'reads secrets' },
    },
  });
  try {
    const text = host.textContent;
    assert.ok(text.includes('Guard'), `badge missing: ${text}`);
    assert.ok(text.includes('Ana · reply'), `contact/checkpoint missing: ${text}`);
    assert.ok(text.includes('reads secrets'));
    assert.ok(text.includes('The agent asks to run'), 'ordinary title line replaced');
  } finally { render(null, host); }
});

test('an ordinary approval shows no guard badge', () => {
  const host = mount({
    id: 't1:apr:2', kind: 'approval', status: 'pending', optionId: '',
    request: { id: 'apr_2', title: 'Read files', action: 'read', input: '{}', options: OPTIONS },
  });
  try {
    assert.ok(!host.textContent.includes('Guard'), `unexpected badge: ${host.textContent}`);
    assert.ok(host.textContent.includes('Read files'));
  } finally { render(null, host); }
});
