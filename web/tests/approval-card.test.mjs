// The approval card renders a permission question from the contract: the
// title, the action, the input behind its toggle, and the offered answers.
// The guard has no card of its own — its verdict is binary and answered in
// the runtime, so no request carries guard data.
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

test('a pending approval shows its title, action, and both answers', () => {
  const host = mount({
    id: 't1:apr:1', kind: 'approval', status: 'pending', optionId: '',
    request: { id: 'apr_1', title: 'Read workspace files', action: 'read', input: '{"path":"."}', options: OPTIONS },
  });
  try {
    const text = host.textContent;
    assert.ok(text.includes('The agent asks to run: Read workspace files'), `title missing: ${text}`);
    assert.ok(text.includes('read'));
    assert.ok(text.includes('show input'), 'input toggle missing');
    assert.ok(text.includes('Allow') && text.includes('Deny'), `answers missing: ${text}`);
    assert.ok(!text.includes('Guard'), `unexpected guard badge: ${text}`);
  } finally { render(null, host); }
});

test('an answered approval keeps its decision instead of the buttons', () => {
  const host = mount({
    id: 't1:apr:2', kind: 'approval', status: 'answered', optionId: 'deny',
    request: { id: 'apr_2', title: 'Run command', action: 'exec', input: '{}', options: OPTIONS },
  });
  try {
    const text = host.textContent;
    assert.ok(text.includes('Permission: Run command'), `answered title missing: ${text}`);
    assert.ok(text.includes('Answered: Deny'), `decision missing: ${text}`);
  } finally { render(null, host); }
});
