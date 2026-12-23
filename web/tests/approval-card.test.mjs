// The approval card renders a permission question from the contract: what
// kind of thing is asked, the command or target, and the offered answers.
// The guard has no card of its own — its verdict is binary and answered in
// the runtime, so no request carries guard data.
import { installDOM, doc } from './dom.mjs';
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

installDOM();
// The clamped block follows its box through a ResizeObserver.
globalThis.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
globalThis.window ??= { addEventListener() {}, removeEventListener() {} };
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

const card = (seg) => mount({ id: 't1:apr:' + seg.request.id, kind: 'approval', optionId: '', status: 'pending', ...seg });
const subject = (host) => host.querySelector('[data-approval-subject] pre');

test('a pending approval names the kind of ask, shows its target, and both answers', () => {
  const host = card({ request: { id: 'apr_1', title: 'Read workspace files', action: 'read', input: '{"path":"."}', options: OPTIONS } });
  try {
    const text = host.textContent;
    assert.ok(text.includes('The agent wants to read something'), `headline missing: ${text}`);
    assert.equal(subject(host).textContent, 'Read workspace files');
    assert.ok(text.includes('show input'), 'input toggle missing');
    assert.ok(text.includes('Allow') && text.includes('Deny'), `answers missing: ${text}`);
    assert.ok(!text.includes('Guard'), `unexpected guard badge: ${text}`);
  } finally { render(null, host); }
});

test('a long shell command keeps its lines, stays out of the headline, and folds', () => {
  const command = Array.from({ length: 140 }, (_, i) => `echo line-${i}`).join('\n');
  const host = card({ request: { id: 'apr_3', title: command, action: 'execute', input: JSON.stringify({ command, description: 'Write the copy' }), options: OPTIONS } });
  try {
    const shown = subject(host).textContent;
    assert.ok(shown.startsWith('echo line-0\necho line-1\n'), `newlines lost: ${shown.slice(0, 60)}`);
    assert.ok(!shown.includes('line-139'), 'the whole command is mounted while folded');
    const labels = host.querySelectorAll('button').map((b) => b.getAttribute('aria-label'));
    assert.ok(labels.includes('Show all 140 lines'), 'no way to read the rest');
    assert.ok(host.textContent.includes('The agent wants to run a command'));
    assert.ok(host.textContent.includes('Write the copy'), 'the command description is missing');
    assert.ok(!host.textContent.includes('show input'), 'the input would only repeat the command');
  } finally { render(null, host); }
});

test('an input cut short in storage falls back to the title', () => {
  const host = card({ request: { id: 'apr_4', title: 'ls -la', action: 'execute', input: '{"command":"ls -', options: OPTIONS } });
  try {
    assert.equal(subject(host).textContent, 'ls -la');
    assert.ok(host.textContent.includes('show input'));
  } finally { render(null, host); }
});

test('an answered approval folds to the decision and one line of what was asked', () => {
  const host = card({ status: 'answered', optionId: 'deny', request: { id: 'apr_2', title: 'make test\nmake lint', action: 'execute', input: '{}', options: OPTIONS } });
  try {
    const text = host.textContent;
    assert.ok(text.includes('Deny') && text.includes('make test'), `decision or subject missing: ${text}`);
    assert.ok(!text.includes('make lint'), 'the folded line shows more than the first line');
    assert.ok(!text.includes('Allow'), 'a settled card still offers answers');
    assert.equal(subject(host), null);
  } finally { render(null, host); }
});
