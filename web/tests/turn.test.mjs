import { test } from 'node:test';
import assert from 'node:assert/strict';
import { newTurn, applyFrame, snapshotSegments, historyItems, liveHistory, liveSegments, joinText, group, thoughtRuns, foldGhosts, isGhostTool, toolFailed, closeStatus, toolEnding, userLayout, formatDuration, toolClock, provenance, chatOrigin, handoffTitle, relayName, senderHead, isPrompt, turnEnds, turnEndDetails, replyPace, reminderBody, reminderBodies } from '../lib/turn.js';
import { toolSummary } from '../lib/tool-view/summary.js';
import { toolRoom, shortHandle } from '../lib/tool-view/room.js';
import { criticView } from '../lib/tool-view/fusion.js';

const turn = () => newTurn({ turnId: 't1', requestId: 'r1', conversationId: 'c1', kind: 'send' });
const frame = (type, payload, seq) => ({ type, payload, seq });

test('deltas extend one text segment; a tool call starts a new one after it', () => {
  const t = turn();
  applyFrame(t, frame('turn.delta', { text: 'Hel' }, 0));
  applyFrame(t, frame('turn.delta', { text: 'lo' }, 1));
  applyFrame(t, frame('turn.tool_call', { callId: 'a', name: 'exec' }, 2));
  applyFrame(t, frame('turn.delta', { text: 'done' }, 3));
  assert.deepEqual(t.segments.map((s) => [s.kind, s.text ?? s.name]), [['text', 'Hello'], ['tool', 'exec'], ['text', 'done']]);
});

test('a retry drops the tail the failed attempt streamed', () => {
  const t = turn();
  applyFrame(t, frame('turn.reasoning', { text: 'memikirkan' }, 0));
  applyFrame(t, frame('turn.delta', { text: 'setengah jawaban' }, 1));
  applyFrame(t, frame('turn.tool_call', { callId: 'a', name: 'exec' }, 2));
  applyFrame(t, frame('turn.tool_input', { callId: 'a', text: '{"command":"ls"}' }, 3));
  applyFrame(t, frame('turn.phase', { phase: 'retry_wait', retryAfterMs: 2000 }, 4));
  assert.deepEqual(t.segments, [], 'nothing the failed attempt streamed survives');
  assert.equal(t.phase.phase, 'retry_wait', 'the pause is what the status line reads');
  // the next attempt fills the transcript from empty, so the two never splice
  applyFrame(t, frame('turn.delta', { text: 'jawaban yang utuh' }, 5));
  assert.deepEqual(t.segments.map((s) => [s.kind, s.text]), [['text', 'jawaban yang utuh']]);
});

test('a retry keeps what the store already holds', () => {
  const t = turn();
  // an answer the previous step committed, with its tool row settled
  applyFrame(t, frame('turn.delta', { text: 'langkah pertama' }, 0));
  applyFrame(t, frame('turn.tool_call', { callId: 'a', name: 'exec' }, 1));
  applyFrame(t, frame('turn.tool_result', { callId: 'a', output: 'ok' }, 2));
  applyFrame(t, frame('turn.delta', { text: 'jawaban yang gagal' }, 3));
  applyFrame(t, frame('turn.tool_call', { callId: 'b', name: 'read_file' }, 4));
  applyFrame(t, frame('turn.phase', { phase: 'retry_wait', retryAfterMs: 500 }, 5));
  // the tail goes; the settled row and the text before it stay …
  assert.deepEqual(t.segments.map((s) => [s.kind, s.text ?? s.name]), [['text', 'langkah pertama'], ['tool', 'exec']]);
  assert.equal(t.segments[1].status, 'success', 'a result that landed is persistence, not attempt output');
  // … and a second wait has nothing left to drop
  applyFrame(t, frame('turn.phase', { phase: 'retry_wait', retryAfterMs: 500 }, 6));
  assert.deepEqual(t.segments.map((s) => s.kind), ['text', 'tool']);
});

test('a retry leaves a settled tool at the end alone', () => {
  const t = turn();
  applyFrame(t, frame('turn.tool_call', { callId: 'a', name: 'exec' }, 0));
  applyFrame(t, frame('turn.tool_result', { callId: 'a', output: 'ok' }, 1));
  applyFrame(t, frame('turn.phase', { phase: 'retry_wait', retryAfterMs: 100 }, 2));
  assert.deepEqual(t.segments.map((s) => [s.kind, s.status]), [['tool', 'success']]);
});

test('a replayed or doubled seq is dropped', () => {
  const t = turn();
  assert.equal(applyFrame(t, frame('turn.delta', { text: 'a' }, 0)), true);
  assert.equal(applyFrame(t, frame('turn.delta', { text: 'a' }, 0)), false);
  assert.equal(applyFrame(t, frame('turn.delta', { text: 'b' }, 0)), false);
  assert.equal(t.segments[0].text, 'a');
});

test('a tool streams output, then settles with its result', () => {
  const t = turn();
  applyFrame(t, frame('turn.tool_call', { callId: 'a', name: 'exec' }, 0));
  applyFrame(t, frame('turn.tool_input', { callId: 'a', text: '{"command":' }, 1));
  applyFrame(t, frame('turn.tool_input', { callId: 'a', text: '"ls"}' }, 2));
  applyFrame(t, frame('turn.tool_output', { callId: 'a', text: 'x' }, 3));
  assert.equal(t.segments[0].status, 'streaming');
  applyFrame(t, frame('turn.tool_result', { callId: 'a', failed: false }, 4));
  assert.equal(t.segments[0].status, 'success');
  assert.equal(t.segments[0].input, '{"command":"ls"}');
  // A late chunk after the result is data, not a return to running.
  applyFrame(t, frame('turn.tool_output', { callId: 'a', text: 'y' }, 5));
  assert.equal(t.segments[0].status, 'success');
  assert.equal(t.segments[0].output, 'xy');
});

test('a member is only the opening frame key, and it survives step end and turn end', () => {
  const t = turn();
  const memberKey = { 'acp.subagent.parent': 'run-1' };
  applyFrame(t, frame('turn.tool_call', { callId: 'm', name: 'read_file', keys: memberKey }, 0));
  applyFrame(t, frame('turn.tool_call', { callId: 'p', name: 'exec' }, 1));
  // A frame field named parent is not the marker. Neither is an empty key.
  applyFrame(t, frame('turn.tool_call', { callId: 'g', name: 'read_file', parent: 'run-1' }, 2));
  applyFrame(t, frame('turn.tool_call', { callId: 'e', name: 'read_file', keys: { 'acp.subagent.parent': '' } }, 3));
  applyFrame(t, frame('turn.tool_output', { callId: 'm', text: 'still going' }, 4));
  // A settle that is not a step end does not verdict the member either.
  applyFrame(t, frame('turn.steer', { inputId: 'i', text: 'go', final: true }, 5));
  const member = t.segments.find((s) => s.callId === 'm');
  assert.equal(member.parent, 'run-1');
  assert.equal(member.status, 'streaming');
  applyFrame(t, frame('turn.step_finished', { finishReason: 'stop' }, 6));
  assert.equal(member.status, 'streaming', 'a member still running is not a failed call');
  assert.equal(t.segments.find((s) => s.callId === 'p').status, 'failed', 'an ordinary call with no result still fails');
  assert.equal(t.segments.find((s) => s.callId === 'g').status, 'failed', 'a parent field is not a member marker');
  assert.equal(t.segments.find((s) => s.callId === 'g').parent, '');
  assert.equal(t.segments.find((s) => s.callId === 'e').status, 'failed', 'an empty key is absence');
  applyFrame(t, frame('turn.tool_output', { callId: 'p', text: 'late' }, 7));
  assert.equal(t.segments.find((s) => s.callId === 'p').status, 'failed', 'a finished ordinary row does not return to streaming');
  applyFrame(t, frame('turn.completed', {}, 8));
  assert.equal(member.status, 'streaming');
  assert.notEqual(member.status, 'failed');
});

test('a member survives a failed turn, and a key that arrives later is not a marker', () => {
  const t = turn();
  applyFrame(t, frame('turn.tool_call', { callId: 'm', name: 'read_file', keys: { 'acp.subagent.parent': 'run-1' } }, 0));
  applyFrame(t, frame('turn.tool_call', { callId: 'late', name: 'exec' }, 1));
  applyFrame(t, frame('turn.tool_output', { callId: 'late', text: '', keys: { 'acp.subagent.parent': 'run-1' } }, 2));
  applyFrame(t, frame('turn.failed', { status: 500 }, 3));
  const member = t.segments.find((s) => s.callId === 'm');
  assert.equal(member.parent, 'run-1');
  assert.equal(member.status, 'requested');
  assert.equal(t.segments.find((s) => s.callId === 'late').status, 'failed');
  member.status = 'failed';
  applyFrame(t, frame('turn.tool_output', { callId: 'm', text: 'x' }, 4));
  assert.equal(member.status, 'streaming');
});

test('a tool with no result fails when the turn ends, and pending questions are withdrawn', () => {
  const t = turn();
  applyFrame(t, frame('turn.tool_call', { callId: 'a', name: 'exec' }, 0));
  applyFrame(t, frame('turn.approval', { id: 'q1' }, 1));
  applyFrame(t, frame('turn.elicitation', { id: 'e1' }, 2));
  applyFrame(t, frame('turn.failed', { status: 500 }, 3));
  assert.equal(t.segments[0].status, 'failed');
  assert.equal(t.segments[1].status, 'withdrawn');
  assert.equal(t.segments[2].status, 'withdrawn');
  assert.equal(t.terminal.type, 'turn.failed');
});

test('an answered approval keeps the decision', () => {
  const t = turn();
  applyFrame(t, frame('turn.approval', { id: 'q1' }, 0));
  applyFrame(t, frame('turn.approval_resolved', { id: 'q1', optionId: 'allow' }, 1));
  assert.deepEqual([t.segments[0].status, t.segments[0].optionId], ['answered', 'allow']);
});

test('a plan update replaces the previous plan', () => {
  const t = turn();
  applyFrame(t, frame('turn.plan', { entries: [{ content: 'a' }] }, 0));
  applyFrame(t, frame('turn.plan', { entries: [{ content: 'b' }, { content: 'c' }] }, 1));
  assert.equal(t.segments.filter((s) => s.kind === 'plan').length, 1);
  assert.equal(t.segments[0].entries.length, 2);
});

test('steering folds into one segment until its final chunk', () => {
  const t = turn();
  applyFrame(t, frame('turn.steer', { inputId: 'i1', text: 'use ', attachments: [{ uri: 'file:///a.png', mediaType: 'image/png', modality: 'image', name: 'a.png' }] }, 0));
  applyFrame(t, frame('turn.steer', { inputId: 'i1', text: 'go', final: true }, 1));
  applyFrame(t, frame('turn.steer', { inputId: 'i2', text: 'next', final: true }, 2));
  assert.deepEqual(t.segments.map((s) => s.text), ['use go', 'next']);
  // Uploads ride the first chunk only and survive the text concatenation.
  assert.deepEqual(t.segments[0].attachments.map((a) => a.name), ['a.png']);
  assert.deepEqual(t.segments[1].attachments, []);
});

test('toolFailed reads the failure conventions of stored output', () => {
  assert.equal(toolFailed('Error: nope'), true);
  assert.equal(toolFailed('failed'), true);
  assert.equal(toolFailed('ran\n(exit 2)'), true);
  assert.equal(toolFailed('ran\n(signal: killed)'), true);
  // an interrupted run is our own doing, not the command's failure
  assert.equal(toolFailed('partial\n(interrupted by user after 12.3s — partial output above)'), false);
  assert.equal(toolFailed('ok (exit 0)'), false);
  assert.equal(toolFailed(''), false);
});

test('toolSummary names the action and its subject', () => {
  assert.deepEqual(toolSummary('exec', '{"command":"ls -la\\nmore"}'), { verb: 'Ran', detail: 'ls -la' });
  assert.deepEqual(toolSummary('read_file', '{"path":"a.go"}'), { verb: 'Read', detail: 'a.go' });
  assert.deepEqual(toolSummary('web_search', '{"query":"x"}'), { verb: 'Searched web', detail: 'x' });
  assert.deepEqual(toolSummary('web_search_media', '{"query":"cats"}'), { verb: 'Searched media', detail: 'cats' });
  assert.deepEqual(toolSummary('web_search_products', '{"query":"kbd"}'), { verb: 'Searched products', detail: 'kbd' });
  assert.deepEqual(toolSummary('web_search_places', '{"query":"coffee bandung"}'), { verb: 'Searched places', detail: 'coffee bandung' });
  // Input still streaming is not JSON yet.
  assert.deepEqual(toolSummary('exec', '{"comm'), { verb: 'Ran', detail: '' });
  assert.deepEqual(toolSummary('custom_tool', '{"thing":"v"}'), { verb: 'custom_tool', detail: 'v' });
});

test('history flattens messages into the same segment shapes', () => {
  const items = historyItems([
    { id: 'm1', role: 'user', content: 'hi' },
    { id: 'm2', role: 'user', userType: 'system', content: 'note' },
    {
      id: 'm3', role: 'assistant', finishReason: 'interrupted',
      parts: [
        { kind: 'reasoning', text: 'think' },
        { kind: 'tool_call', toolCallId: 'c1' },
        { kind: 'text', text: 'answer' },
      ],
      toolCalls: [{ id: 'c1', name: 'exec', input: '{}', output: 'ok', status: 'done' }],
      sentFiles: [{ name: 'a.png' }],
      receipt: 'read',
    },
  ]);
  assert.deepEqual(items.map((i) => i.kind), ['user', 'note', 'reasoning', 'tool', 'text', 'interrupted', 'delivery']);
  assert.equal(items.find((i) => i.kind === 'tool').status, 'settled');
  assert.equal(items.find((i) => i.kind === 'delivery').receipt, 'read');
});

test('history emits a delivery item for a reply whose chats refused it', () => {
  const items = historyItems([
    { id: 'm1', role: 'user', content: 'hi' },
    {
      id: 'm2', role: 'assistant', content: 'the reply',
      deliveryFailures: [{ channel: 'telegram', chat: '42', reason: 'rate limited' }],
    },
  ]);
  assert.deepEqual(items.map((i) => i.kind), ['user', 'text', 'delivery']);
  const delivery = items.find((i) => i.kind === 'delivery');
  assert.deepEqual(delivery.failures, [{ channel: 'telegram', chat: '42', reason: 'rate limited' }]);
  assert.deepEqual(delivery.files, []);
  assert.equal(delivery.receipt, '');
});

test('history skips a legacy context record without reading a cwd from it', () => {
  const items = historyItems([{
    id: 'm1', role: 'assistant',
    parts: [{ kind: 'tool_call', toolCallId: 'w' }, { kind: 'tool_call', toolCallId: 'c' }],
    toolCalls: [
      { id: 'w', type: 'injection', name: 'workspace', input: '{"path":"/proj"}' },
      { id: 'c', name: 'exec', input: '{}', output: '', status: 'pending' },
    ],
  }]);
  assert.equal(items.length, 1);
  assert.equal(items[0].cwd, undefined);
  assert.equal(items[0].status, 'pending');
});

test('reminderBody shows a context reminder without its envelope', () => {
  assert.equal(
    reminderBody('<system-reminder>\nContext record "origin":\n\nturn origin: the project board\n</system-reminder>'),
    'Context record "origin":\n\nturn origin: the project board',
  );
  assert.equal(reminderBody('Head section "skills" changed:\n\n- deploy'), 'Head section "skills" changed:\n\n- deploy');
  // Not a reminder: owner and harness text pass through untouched.
  assert.equal(reminderBody('[Continued by NusaShell after a restart]'), '[Continued by NusaShell after a restart]');
  assert.equal(reminderBody('<system-reminder>\nunterminated'), '<system-reminder>\nunterminated');
  assert.equal(reminderBody(''), '');
});

test('reminderBodies unwraps every block of a bundled note in order', () => {
  const three = '<system-reminder>\nContext record "skills":\n\nAdded:\n- beta\n</system-reminder>\n\n'
    + '<system-reminder>\nContext record "memory":\n\nmem-2\n</system-reminder>\n\n'
    + '<system-reminder>\nContext record "origin":\n\nturn origin: web\n</system-reminder>';
  assert.deepEqual(reminderBodies(three), [
    'Context record "skills":\n\nAdded:\n- beta',
    'Context record "memory":\n\nmem-2',
    'Context record "origin":\n\nturn origin: web',
  ]);
  assert.deepEqual(
    reminderBodies('<system-reminder>\nonly one\n</system-reminder>'),
    ['only one'],
  );
  assert.deepEqual(reminderBodies('owner text, no envelope'), []);
  assert.deepEqual(reminderBodies(''), []);
});

test('an assistant message with only content and tool calls still reads in order', () => {
  const items = historyItems([{ id: 'm', role: 'assistant', content: 'text', toolCalls: [{ id: 'c', name: 'ls', input: '{}', output: '' }] }]);
  assert.deepEqual(items.map((i) => i.kind), ['text', 'tool']);
});

test('group folds consecutive work into one activity item', () => {
  const out = group([
    { id: 'a', kind: 'text', text: 'Checking.' }, { id: 'b', kind: 'reasoning' }, { id: 'c', kind: 'tool' },
    { id: 'd', kind: 'text', text: 'Done.' }, { id: 'e', kind: 'tool' },
  ]);
  assert.deepEqual(out.map((i) => i.kind), ['text', 'activity', 'text', 'activity']);
  assert.equal(out[1].items.length, 2);
});

// The resolution record web/tests/elicitation.test.mjs exercises: a harness
// line that answers an owner question, which keeps its own row.
const RESOLUTION_LINE = JSON.stringify({
  type: 'owner_question_resolution', questionId: 'q1', outcome: 'answered',
  action: 'accept', resolvedBy: 'owner', answer: { selected: ['red'], custom: 'green-ish' },
});
const harnessNote = (id, content) => ({ id, kind: 'note', msg: { userType: 'harness', content } });

test('an activity keeps its id when an earlier page puts older work in front of it', () => {
  const tool = (id) => ({ id, kind: 'tool' });
  const heads = new Map();
  const [drawn] = group([tool('t3'), tool('t4')], heads);
  const [grown] = group([tool('t1'), tool('t2'), tool('t3'), tool('t4'), tool('t5')], heads);
  assert.equal(grown.id, drawn.id);
  assert.deepEqual(grown.items.map((i) => i.id), ['t1', 't2', 't3', 't4', 't5']);
  // A trimmed history draws the row from a later step; paging back keeps that name.
  const [trimmed] = group([tool('t4'), tool('t5')], new Map(heads).set('t4', 'g:t4'));
  assert.equal(trimmed.id, 'g:t4');
  // Separate runs never share a name.
  const split = group([tool('t0'), { id: 'x', kind: 'text', text: 'between' }, tool('t1'), tool('t3')], heads);
  assert.deepEqual(split.filter((i) => i.kind === 'activity').map((i) => i.id), ['g:t0', drawn.id]);
});

test('group folds consecutive context notes in with tools', () => {
  const n1 = harnessNote('n1', 'first note');
  const n2 = harnessNote('n2', 'second note');
  const t1 = { id: 't1', kind: 'tool' };
  const n3 = harnessNote('n3', 'third note');
  const x = { id: 'x', kind: 'text', text: 'done' };
  const out = group([n1, n2, t1, n3, x]);
  assert.deepEqual(out.map((i) => i.kind), ['activity', 'text']);
  assert.deepEqual(out[0].items.map((i) => i.id), ['n1', 'n2', 't1', 'n3']);
  assert.equal(out[1], x);
});

test('group keeps an owner-question resolution line out of the work row', () => {
  const r = harnessNote('r', RESOLUTION_LINE);
  const t1 = { id: 't1', kind: 'tool' };
  const out = group([r, t1]);
  assert.deepEqual(out.map((i) => i.kind), ['note', 'activity']);
  assert.equal(out[0], r, 'the resolution keeps its own row');
  assert.deepEqual(out[1].items.map((i) => i.id), ['t1']);
});

test('group closes a work run around a message and opens a new one after it', () => {
  const n1 = harnessNote('n1', 'before');
  const x = { id: 'x', kind: 'text', text: 'between' };
  const n2 = harnessNote('n2', 'after');
  const out = group([n1, x, n2]);
  assert.deepEqual(out.map((i) => i.kind), ['activity', 'text', 'activity']);
  assert.deepEqual(out[0].items.map((i) => i.id), ['n1']);
  assert.equal(out[1], x);
  assert.deepEqual(out[2].items.map((i) => i.id), ['n2']);
});

test('thoughtRuns merges a note and reasoning into one thoughts run', () => {
  const n1 = harnessNote('n1', 'note');
  const r1 = { id: 'r1', kind: 'reasoning', text: 'think' };
  const out = thoughtRuns([n1, r1]);
  assert.equal(out.length, 1);
  assert.equal(out[0].kind, 'thoughts');
  assert.equal(out[0].id, 'th:n1', 'the run id is th: plus the first item id');
  assert.deepEqual(out[0].items.map((i) => i.id), ['n1', 'r1'], 'items keep transcript order');
});

test('thoughtRuns splits runs at tool boundaries', () => {
  const n1 = harnessNote('n1', 'before');
  const t1 = { id: 't1', kind: 'tool' };
  const r1 = { id: 'r1', kind: 'reasoning', text: 'after' };
  const out = thoughtRuns([n1, t1, r1]);
  assert.deepEqual(out.map((x) => x.kind), ['thoughts', 'tool', 'thoughts']);
  assert.equal(out[0].id, 'th:n1');
  assert.equal(out[1].item, t1);
  assert.equal(out[2].id, 'th:r1');
  assert.deepEqual(out[2].items.map((i) => i.id), ['r1']);
});

test('thoughtRuns passes a lone tool through and empties on nothing', () => {
  const t1 = { id: 't1', kind: 'tool' };
  const out = thoughtRuns([t1]);
  assert.equal(out.length, 1);
  assert.equal(out[0].kind, 'tool');
  assert.equal(out[0].item, t1);
  assert.deepEqual(thoughtRuns([]), []);
});

// A chat line's sender, quote, and missing files are its record, never a head
// in the text: the body is what the sender typed.
test('a chat line carries its sender and quote as a record', () => {
  const item = historyItems([{
    id: 'm1', role: 'user', userType: 'origin', content: 'yes',
    chat: { channel: 'whatsapp', sender: 'Ana', owner: false, quote: 'shall we?', lost: 1 },
  }])[0];
  assert.equal(item.kind, 'user');
  assert.equal(item.msg.content, 'yes', 'the body is only what the sender typed');
  assert.deepEqual(item.chat, { channel: 'whatsapp', sender: 'Ana', owner: false, quote: 'shall we?', lost: 1 });
  assert.deepEqual(chatOrigin(item.chat), { who: 'Ana', channel: 'WhatsApp', label: 'Ana · WhatsApp' });
  // the owner writing from a chat is "You", and a private chat from someone
  // else names only the channel
  assert.equal(chatOrigin({ channel: 'telegram', sender: '', owner: true }).label, 'You · Telegram');
  assert.equal(chatOrigin({ channel: 'telegram', sender: '', owner: false }).label, 'via Telegram');
  assert.equal(chatOrigin(undefined), null);
  // a reply-looking text without the record is just text
  assert.equal(historyItems([{ id: 'm2', role: 'user', content: 'Ana: [In reply to: x]\nyes' }])[0].chat, undefined);
});

// A fusion lead's brief is another thread's words with its own record: never
// the owner's to edit, and named by its kind — not by the frame a model reads.
test('a lead handoff is read from its record', () => {
  const item = historyItems([{ id: 'm1', role: 'user', userType: 'relay', content: 'add the endpoint', handoff: { kind: 'next' } }])[0];
  assert.deepEqual(item.handoff, { kind: 'next' });
  assert.equal(item.relay, undefined);
  assert.equal(userLayout(item).foreign, true);
  assert.equal(handoffTitle(item.handoff), 'Next handoff from the lead');
  assert.equal(handoffTitle({ kind: 'update' }), 'Update from the lead');
  // a record without a name is no record
  assert.deepEqual(provenance({ userType: 'origin', chat: {}, handoff: {} }), { userType: 'origin' });
});

// A handoff that carries a checkpoint is the lead's review request — the
// critic room reads it by what it reviews, not by the handoff's kind.
test('a checkpointed handoff titles the review request', () => {
  assert.equal(handoffTitle({ kind: 'first', checkpoint: 'plan' }), 'Review request: the plan');
  assert.equal(handoffTitle({ kind: 'next', checkpoint: 'result' }), 'Review request: the result');
  assert.equal(handoffTitle({ kind: 'next' }), 'Next handoff from the lead', 'no checkpoint keeps the brief title');
});

test('a tool result lists the media the call showed the model', () => {
  const t = turn();
  const shot = { mediaType: 'image/png', modality: 'image', uri: 'file:///tmp/shot.png', name: 'shot.png' };
  applyFrame(t, frame('turn.tool_call', { callId: 'a', name: 'read_media' }, 0));
  applyFrame(t, frame('turn.tool_result', { callId: 'a', failed: false, attachments: [shot] }, 1));
  assert.deepEqual(t.segments[0].attachments, [shot]);

  // A call with none leaves the segment without any.
  applyFrame(t, frame('turn.tool_call', { callId: 'b', name: 'exec' }, 2));
  applyFrame(t, frame('turn.tool_result', { callId: 'b', failed: false }, 3));
  assert.equal(t.segments[1].attachments, undefined);
});

test('history gives each tool row the media its call produced', () => {
  const att = { mediaType: 'video/mp4', modality: 'video', uri: 'file:///tmp/clip.mp4', name: 'clip.mp4' };
  const items = historyItems([{
    id: 'm', role: 'assistant',
    parts: [{ kind: 'tool_call', toolCallId: 'c1' }, { kind: 'tool_call', toolCallId: 'c2' }],
    toolCalls: [
      { id: 'c1', name: 'read_media', input: '{}', output: 'loaded', status: 'done', attachments: [att] },
      { id: 'c2', name: 'exec', input: '{}', output: 'ok', status: 'done' },
    ],
  }]);
  assert.deepEqual(items[0].attachments, [att]);
  assert.deepEqual(items[1].attachments, []);
});

test('a file the agent puts in its reply shows where it came, live and from history', () => {
  const chart = { mediaType: 'image/png', modality: 'image', uri: 'file:///data/uploads/u_1/chart.png', name: 'chart.png' };
  const t = turn();
  applyFrame(t, frame('turn.delta', { text: 'Here:' }, 0));
  applyFrame(t, frame('turn.media', chart, 1));
  applyFrame(t, frame('turn.delta', { text: 'Done.' }, 2));
  assert.deepEqual(t.segments.map((s) => s.kind), ['text', 'media', 'text']);
  assert.deepEqual(t.segments[1].attachments, [chart]);

  const items = historyItems([{
    id: 'm1', role: 'assistant', content: 'Here:Done.',
    parts: [{ kind: 'text', text: 'Here:' }, { kind: 'media', text: JSON.stringify(chart) }, { kind: 'media', text: 'not json' }, { kind: 'text', text: 'Done.' }],
  }]);
  assert.deepEqual(items.map((i) => i.kind), ['text', 'media', 'text']);
  assert.deepEqual(items[1].attachments, [chart]);
});

test('a keyed steer part with no loaded record still projects its uploads, even without text', () => {
  const items = historyItems([{
    id: 'm1', role: 'assistant', content: 'done',
    parts: [
      { kind: 'steer', text: '', steerInput: 'm_gone', attachments: [{ uri: 'file:///a.png', mediaType: 'image/png', modality: 'image', name: 'a.png' }] },
      { kind: 'steer', text: 'go left', steerInput: 'm_gone2', attachments: [] },
      // A part written before the join key existed draws its own bubble —
      // no steered line of the same text is on screen to suppress it.
      { kind: 'steer', text: 'keyless', attachments: [] },
    ],
  }]);
  const steers = items.filter((i) => i.kind === 'steer');
  assert.equal(steers.length, 3, 'keyless part produced a row');
  assert.equal(steers[0].text, '');
  assert.deepEqual(steers[0].attachments.map((a) => a.name), ['a.png']);
  assert.equal(steers[1].text, 'go left');
  assert.equal(steers[2].text, 'keyless');
});

test('turn.opened adopts the server clock; a turn without one has no start, and none is invented', () => {
  const t = turn();
  applyFrame(t, frame('turn.opened', { startedAt: 1700000000000 }, 0));
  assert.equal(t.startedAt, 1700000000000);
  const bare = turn();
  assert.equal(bare.startedAt, null);
});

test('snapshotSegments rebuilds live content; live frames merge after it', () => {
  const t = turn();
  snapshotSegments(t, [
    { kind: 'text', text: 'partial ' },
    { kind: 'reasoning', text: 'hmm' },
    { kind: 'tool', callId: 'a', name: 'exec', input: '{"command":"ls"}', output: 'half', status: 'streaming' },
    { kind: 'steer', inputId: 'i1', text: 'go', final: true },
    { kind: 'plan', entries: [{ step: 'one' }] },
    { kind: 'approval', request: { id: 'q1', title: 'Run?' }, status: 'pending' },
    { kind: 'elicitation', request: { id: 'e1', message: 'name?' }, status: 'answered', action: 'accept' },
    { kind: 'media', attachments: [{ uri: 'file:///x.png' }] },
  ]);
  assert.deepEqual(t.segments.map((s) => s.kind), ['text', 'reasoning', 'tool', 'steer', 'plan', 'approval', 'elicitation', 'media']);
  // A text tail keeps merging — a frame continuing the same prose lands
  // inside the snapshot's last text segment, not beside it.
  t.segments.push({ id: 't1:snap:9', kind: 'text', text: 'still ' });
  applyFrame(t, frame('turn.delta', { text: 'writing' }, 40));
  assert.equal(t.segments[8].text, 'still writing');
  assert.equal(t.segments.length, 9);
  // Late resolutions land on the snapshot's cards, not a duplicate.
  applyFrame(t, frame('turn.approval_resolved', { id: 'q1', optionId: 'yes' }, 41));
  assert.equal(t.segments[5].status, 'answered');
  assert.equal(t.segments[5].optionId, 'yes');
  applyFrame(t, frame('turn.tool_output', { callId: 'a', text: 'way' }, 42));
  assert.equal(t.segments[2].output, 'halfway');
});

// A relayed prompt's header is drawn from the provenance the server stored
// beside it — { id, label, title } — never from the message text. The body
// is only what the sender wrote, so nothing is cut or parsed.
test('a relay header is named by its provenance, not its text', () => {
  const item = historyItems([{
    id: 'm1', role: 'user', userType: 'relay', content: 'ship it',
    relay: { id: 'c_self', label: 'otter', title: 'Planner' },
  }])[0];
  assert.equal(userLayout(item).foreign, true);
  assert.deepEqual(item.relay, { id: 'c_self', label: 'otter', title: 'Planner' });
  assert.equal(item.msg.content, 'ship it', 'the body is only what the sender wrote');
  assert.equal(relayName(item.relay), '@otter');
  // label empty → title names the sender
  assert.equal(relayName({ id: 'c_A1', label: '', title: 'Untitled thing' }), 'Untitled thing');
  // both empty → a short form of the thread id
  assert.equal(relayName({ id: 'c_A1', label: '', title: '' }), 'c_A1');
  const long = relayName({ id: 'c_4TCLFPOTI7LSWB4FYSYZWY4V5N', label: '', title: '' });
  assert.equal(long, 'c_4TCLFPOTI7…', 'a long id still shortens');
  // a relay the server marks but whose record predates it still names
  // the sender as Another thread, never as the owner
  const bare = historyItems([{ id: 'm2', role: 'user', userType: 'relay', content: 'older head-in-text' }])[0];
  assert.equal(bare.relay, undefined, 'no record to draw from');
  assert.equal(senderHead(bare).name, 'Another thread');
});

test('turnEnds marks each turn\'s last item with the Markdown the turn said', () => {
  const items = [
    { kind: 'user' },
    { kind: 'text', text: 'Looking.' },
    { kind: 'activity' },
    { kind: 'text', text: '## Done\n\n- **one**\n' },
    { kind: 'delivery' },
    { kind: 'user' },
    { kind: 'activity' },
    { kind: 'user' },
    { kind: 'text', text: 'ok' },
  ];
  assert.deepEqual([...turnEnds(items)], [[4, 'Looking.\n\n## Done\n\n- **one**'], [8, 'ok']]);
  assert.equal(turnEnds([]).size, 0);
});

test('liveHistory trims history only where the live turn replaces it', () => {
  // A relayed prompt (another thread, a chat, another browser) lands in
  // history after the turn opens. Until the room has read it, the newest
  // prompt in history belongs to the previous turn — and the answer after
  // it is content the live stream never reproduces, so a send keeps it.
  const pending = [
    { id: 'm1', kind: 'user', msg: { content: 'kalo di windows harusnya X:/ ga sih?' } },
    { id: 'm2', kind: 'text', text: 'Betul — C:\\ cuma contoh.' },
  ];
  assert.deepEqual(liveHistory(pending, { kind: 'send', adopted: true }), pending);
  const answered = [...pending, { id: 'm3', kind: 'user', msg: { content: 'and Z:?' } }, { id: 'm4', kind: 'text', text: 'also a drive' }];
  // A send never trims: its prompt is the newest message, so anything
  // history already holds is older than the live turn.
  assert.deepEqual(liveHistory(answered, { kind: 'send' }), answered);
  // A retry this tab started re-answers the newest prompt: the stored
  // answer after it is what the live tail replaces, so history stops there.
  assert.deepEqual(liveHistory(answered, { kind: 'resume' }).map((x) => x.id), ['m1', 'm2', 'm3']);
  // A retry adopted from elsewhere cannot tell its prompt from an older one
  // a stale page ends on, so it trims nothing.
  assert.deepEqual(liveHistory(answered, { kind: 'resume', adopted: true }), answered);
  // An edit replaces the message it names; history stops ahead of it.
  assert.deepEqual(liveHistory(answered, { kind: 'edit', editOf: 'm3' }).map((x) => x.id), ['m1', 'm2']);
  assert.deepEqual(liveHistory(answered, { kind: 'edit', editOf: 'gone' }), answered);
  // No live turn leaves history alone.
  assert.deepEqual(liveHistory(answered, null), answered);
});

test('a steer already in history is not painted twice', () => {
  // A recorded steer is written to history as a user message, and the fold
  // names it by recordId — the message's own id — while inputId stays the
  // request/acceptance id. A tab that reloads mid-turn holds both the row
  // and the journaled bubble. The join is the recordId, never the request id.
  const messages = [
    { id: 'm1', role: 'user', content: 'start' },
    { id: 'm2', role: 'user', content: 'tambahan', inputId: 'req-1', steer: true, annotations: [{ marker: 1, comment: 'catatan' }] },
  ];
  const items = historyItems(messages);
  assert.deepEqual(items.map((x) => x.kind), ['user', 'user']);
  // The id is a join key, not a claim: only the server's flag says steered.
  assert.equal(items[1].steer, true);
  assert.equal(items[0].steer, false);
  // An ordinary send carries a durable acceptance id too — and is no steer.
  const queued = historyItems([{ id: 'm3', role: 'user', content: 'kirim', inputId: 'in_abc' }]);
  assert.equal(queued[0].steer, false, 'an inputId alone must never render as steered');
  const live = {
    segments: [
      { id: 't:1', kind: 'text', text: 'jalan' },
      // The frame's recordId names the folded record's message id — m2,
      // not its request id req-1, which travels as inputId.
      { id: 't:2', kind: 'steer', inputId: 'req-1', recordId: 'm2', text: 'tambahan' },
      { id: 't:3', kind: 'steer', inputId: 'req-2', text: 'belum ditulis' },
      { id: 't:4', kind: 'steer', text: 'dari CLI, tanpa inputId' },
      { id: 't:5', kind: 'tool', name: 'exec' },
    ],
  };
  // the row for m2 is in history, so its live bubble is replaced by the
  // record row in the live segment's place; the others stay
  assert.deepEqual(liveSegments(live, items).map((s) => s.id), ['t:1', 'm2', 't:3', 't:4', 't:5']);
  assert.equal(liveSegments(live, items)[1].msg.annotations.length, 1, 'drawn from the record, annotations and all');
  // a page that has not been written yet leaves the live bubble in place
  assert.deepEqual(liveSegments(live, historyItems([messages[0]])).map((s) => s.id), ['t:1', 't:2', 't:3', 't:4', 't:5']);
  // nothing live, nothing to filter
  assert.deepEqual(liveSegments(null, items), []);
});

// The record row of a steer belongs where the steer landed, not where history
// parked it: the text that streamed before it must stay above it.
test('a steer the record holds is drawn where its live segment sits', () => {
  const messages = [
    { id: 'm1', role: 'user', content: 'mulai' },
    // inputId is the request/acceptance id — deliberately different from
    // the message id the replayed frame's recordId names.
    { id: 'm2', role: 'user', content: 'tambahan', inputId: 'req-x', steer: true, annotations: [{ marker: 1, comment: 'catatan' }] },
  ];
  const items = historyItems(messages);
  const live = {
    segments: [
      { id: 't:1', kind: 'text', text: 'sebelum' },
      { id: 't:2', kind: 'steer', inputId: 'req-x', recordId: 'm2', text: 'tambahan', final: true },
      { id: 't:3', kind: 'text', text: 'sesudah' },
    ],
  };
  const tail = liveSegments(live, items);
  assert.deepEqual(tail.map((x) => x.kind), ['text', 'user', 'text'], 'the record sits between the texts');
  assert.deepEqual(tail.map((x) => x.id), ['t:1', 'm2', 't:3']);
  assert.equal(tail[1].msg.annotations.length, 1, 'drawn from the record, annotations intact');
  // no live turn: there is no tail at all, so the row is drawn from history
  assert.deepEqual(liveSegments(null, items), []);
  assert.deepEqual(items.map((x) => x.id), ['m1', 'm2'], 'history keeps the row at its own place');
  // a steer the record does not hold keeps its live bubble
  const open = { segments: [{ id: 't:9', kind: 'steer', inputId: 'req-unknown', text: 'baru', final: true }] };
  assert.deepEqual(liveSegments(open, items).map((x) => x.id), ['t:9']);
});

// A part boundary is where the store seals a step, not where the answer
// breaks: two parts split mid-sentence or mid-fence must draw as one block.
test('neighbouring text parts are one block, and a fenced block stays whole', () => {
  const t = turn();
  snapshotSegments(t, [
    { kind: 'text', text: 'lihat ini:\n\n```js\nconst a = 1;\n' },
    { kind: 'text', text: 'const b = 2;\n```\n\nselesai' },
    { kind: 'reasoning', text: 'mempertimbangkan' },
    { kind: 'text', text: 'penutup' },
  ]);
  const joined = joinText(t.segments);
  assert.deepEqual(joined.map((x) => x.kind), ['text', 'reasoning', 'text']);
  assert.equal(joined[0].text, 'lihat ini:\n\n```js\nconst a = 1;\nconst b = 2;\n```\n\nselesai');
  assert.equal(joined[0].id, t.segments[0].id, 'the first id keeps the DOM key while the text grows');
  // copied text is what was written: no separator inserted at the part boundary
  const copied = [...turnEnds(group(joined)).values()][0];
  assert.ok(copied.startsWith('lihat ini:\n\n```js\nconst a = 1;\nconst b = 2;\n```'), copied);
  // a tool between two texts is a real boundary and keeps them apart
  const split = joinText([
    { id: 'a', kind: 'text', text: 'satu' },
    { id: 'b', kind: 'tool', callId: 'c1', name: 'exec', status: 'success' },
    { id: 'c', kind: 'text', text: 'dua' },
  ]);
  assert.deepEqual(split.map((x) => x.id), ['a', 'b', 'c']);
});

// Two stored assistant messages are two replies, not one block: the source
// mark keeps a heartbeat report copied into the thread from gluing onto the
// answer before it — the marker (and its link) survives the join.
test('adjacent stored replies stay apart, and a heartbeat copy keeps its mark', () => {
  const hb = { room: 'c_watch', run: 'm_run1' };
  const items = joinText(historyItems([
    { id: 'u1', role: 'user', content: 'go' },
    { id: 'm1', role: 'assistant', content: 'the reply' },
    { id: 'm2', role: 'assistant', content: 'report from the watch room', heartbeat: hb },
  ]));
  const texts = items.filter((x) => x.kind === 'text');
  assert.equal(texts.length, 2, 'the heartbeat copy merged into the reply');
  assert.equal(texts[0].text, 'the reply');
  assert.equal(texts[0].heartbeat, undefined);
  assert.equal(texts[0].source, 'm1');
  assert.equal(texts[1].text, 'report from the watch room');
  assert.deepEqual(texts[1].heartbeat, hb);
  assert.equal(texts[1].source, 'm2');

  // two heartbeat copies side by side are still two items
  const pair = joinText(historyItems([
    { id: 'h1', role: 'assistant', content: 'first report', heartbeat: { room: 'w', run: 'r1' } },
    { id: 'h2', role: 'assistant', content: 'second report', heartbeat: { room: 'w', run: 'r2' } },
  ]));
  assert.deepEqual(pair.map((x) => x.text), ['first report', 'second report']);
  assert.deepEqual(pair.map((x) => x.heartbeat.run), ['r1', 'r2']);

  // parts of ONE stored message still join — the boundary is the message,
  // not the part
  const multi = joinText(historyItems([{
    id: 'm10', role: 'assistant',
    parts: [{ kind: 'text', text: 'one ' }, { kind: 'text', text: 'two' }],
  }]));
  assert.equal(multi.length, 1);
  assert.equal(multi[0].text, 'one two');
  assert.equal(multi[0].source, 'm10');
});

// A heartbeat report is its own response for "Copy response": the reply
// before it and the words after it each copy alone — never a splice of all
// three.
test('turnEnds copies a heartbeat report apart from the replies beside it', () => {
  const items = group(joinText(historyItems([
    { id: 'u1', role: 'user', content: 'go' },
    { id: 'm1', role: 'assistant', content: 'the reply' },
    { id: 'm2', role: 'assistant', content: 'watch room report', heartbeat: { room: 'w', run: 'r1' } },
    { id: 'm3', role: 'assistant', content: 'later words' },
  ])));
  const ends = [...turnEnds(items)];
  assert.deepEqual(ends.map(([, text]) => text), ['the reply', 'watch room report', 'later words']);
  // each copy button lands on its own item's index
  assert.deepEqual(ends.map(([i]) => items[i].kind), ['text', 'text', 'text']);
  assert.equal(items[ends[1][0]].heartbeat.run, 'r1');
});

// A tab that reloads mid-turn replays the journal from its first frame while
// history already holds the steps that finished before the reload. Drawn
// together, one turn reads as two: the same prose twice, between two separate
// "Used N tools" runs that never merge.
test('a replayed step the record already holds is not drawn twice', () => {
  const messages = [
    { id: 'm1', role: 'user', content: 'go' },
    {
      id: 'm2', role: 'assistant', content: '', parts: [
        { kind: 'text', text: 'Now the tests:' },
        { kind: 'tool_call', toolCallId: 'c1' },
      ], toolCalls: [{ id: 'c1', name: 'exec', input: '{}', output: 'ok' }],
    },
  ];
  const items = historyItems(messages);
  assert.ok(items.some((x) => x.callId === 'c1'), 'the record holds the call');
  const replayed = {
    segments: [
      { id: 't:1', kind: 'text', text: 'Now the tests:' },
      { id: 't:2', kind: 'tool', callId: 'c1', name: 'exec', status: 'success' },
    ],
  };
  assert.deepEqual(liveSegments(replayed, items), [], 'the record already draws that step');

  // the replay continues past the record: only the part it does not hold stays
  const running = {
    segments: [
      { id: 't:1', kind: 'text', text: 'Now the tests:' },
      { id: 't:2', kind: 'tool', callId: 'c1', name: 'exec', status: 'success' },
      { id: 't:3', kind: 'text', text: 'hasilnya begini' },
      { id: 't:4', kind: 'tool', callId: 'c2', name: 'exec', status: 'requested' },
    ],
  };
  assert.deepEqual(liveSegments(running, items).map((s) => s.id), ['t:3', 't:4']);

  // nothing of this turn in the record — the tab's own tail is untouched
  const own = historyItems([{ id: 'm1', role: 'user', content: 'go' }]);
  assert.deepEqual(liveSegments(running, own).map((s) => s.id), ['t:1', 't:2', 't:3', 't:4']);

  // a marker saying output is missing survives: it reports the gap, it is not a copy
  const marked = {
    segments: [
      { id: 't:0', kind: 'resync', text: 'Some earlier live output is unavailable' },
      { id: 't:1', kind: 'text', text: 'Now the tests:' },
      { id: 't:2', kind: 'tool', callId: 'c1', name: 'exec', status: 'success' },
    ],
  };
  assert.deepEqual(liveSegments(marked, items).map((s) => s.kind), ['resync']);
});

test('a recalled steer leaves the live transcript, and its history row stays', () => {
  const t = newTurn({ turnId: 't1', requestId: 'r1', conversationId: 'c1', kind: 'send' });
  applyFrame(t, frame('turn.steer', { inputId: 'req-1', text: 'tambahan', final: true }, 1));
  applyFrame(t, frame('turn.steer', { inputId: 'req-2', text: 'lain', final: true }, 2));
  assert.deepEqual(t.segments.map((s) => s.inputId || s.kind), ['req-1', 'req-2']);
  applyFrame(t, frame('turn.steer_recalled', { inputId: 'req-1' }, 3));
  assert.deepEqual(t.segments.map((s) => s.inputId || s.kind), ['req-2']);
});

// A row the tab replayed or resynced never saw the call start: its own clock
// would say "0s" for a 40-second call. The runner's status line carries the
// duration it measured, so a finished row reads that instead.
test('a finished row takes its duration from the runner, not from the tab clock', () => {
  const now = Date.now();
  const replayed = {
    kind: 'tool', status: 'success',
    at: now,                                  // the frame arrived just now …
    took: 0,                                  // … so the tab's own measure is nothing
    output: 'make: *** [test] Error 1\n(exit 1, 43.2s)',
  };
  assert.equal(toolClock(replayed, now), '43s', 'the runner measured it, the tab did not');
  assert.equal(toolClock({ ...replayed, output: 'done\n(exit 0, 4.4s)' }, now), '4s');
  assert.equal(toolClock({ ...replayed, output: '(no output, exit 0, 0.3s)' }, now), '0s');
  assert.equal(toolClock({ ...replayed, output: 'x\n(signal: killed, 3.2s)' }, now), '3s');
  assert.equal(toolClock({ ...replayed, output: 'x\n(interrupted by user after 12.3s — partial output above)' }, now), '12s');

  // a running row has no status line yet: the ticker from its start is all there is
  const running = { kind: 'tool', status: 'requested', at: now - 33_000, output: '' };
  assert.equal(toolClock(running, now), '33s');
  assert.equal(toolClock(running, now + 2000), '35s');
  // a call the tab watched end, with no status line of its own, keeps its measure
  assert.equal(toolClock({ kind: 'tool', status: 'success', at: now - 9000, took: 9000, output: 'ok' }, now), '9s');
});

// A running tool row shows how long it has been running, and a finished one
// shows what it took: the difference is whether the label still moves.
test('a running tool row counts up, and stops when the call does', () => {
  const t = turn();
  applyFrame(t, frame('turn.tool_call', { callId: 'a', name: 'exec' }, 0));
  const row = t.segments[0];
  assert.ok(row.at > 0, 'the call remembers when this tab saw it start');

  // the row's label grows with the clock while it runs
  assert.equal(toolClock(row, row.at + 33_000), '33s');
  assert.equal(toolClock(row, row.at + 34_000), '34s');
  assert.equal(toolClock(row, row.at + 61_000), '1m 01s');

  // the result stores one duration; from then on the label is that, whatever
  // the clock says — nothing left to tick
  applyFrame(t, frame('turn.tool_result', { callId: 'a', output: 'ok' }, 1));
  assert.equal(row.status, 'success');
  assert.ok(row.took >= 0);
  const fixed = toolClock(row, row.at + 5_000);
  assert.equal(toolClock(row, row.at + 9_000), fixed, 'a finished row does not move');
  assert.equal(toolClock({ ...row, at: 0, took: 43_000 }, 1_000_000), '43s');

  // nothing to say about a row whose start was never seen (history)
  assert.equal(toolClock({ kind: 'tool', status: 'success' }), '');
  assert.equal(toolClock(null), '');
});

test('a call the turn closes without a result still gets a final duration', () => {
  const t = turn();
  applyFrame(t, frame('turn.tool_call', { callId: 'a', name: 'exec' }, 0));
  applyFrame(t, frame('turn.tool_output', { callId: 'a', text: 'partial' }, 1));
  applyFrame(t, frame('turn.failed', { status: 502, message: 'upstream' }, 2));
  const row = t.segments[0];
  assert.equal(row.status, 'failed');
  assert.ok(row.took >= 0, 'the clock closed with the turn');
  assert.equal(toolClock({ ...row, took: 12_400 }, 0), '12s', 'and it stays put afterwards');
});

test('durations read as a person would say them', () => {
  assert.deepEqual(
    [0, 999, 1000, 33_000, 59_900, 60_000, 61_000, 3_661_000].map(formatDuration),
    ['0s', '1s', '1s', '33s', '1m 00s', '1m 00s', '1m 01s', '1h 01m'],
  );
});

// exec closes its output with a status line that names how the process ended;
// the row reads that line and shows the output without it.
test('every status line exec writes is read, and none of it leaks into the output', () => {
  const cases = [
    ['(exit 0, 4.4s)', { kind: 'exit', code: 0, ms: 4400 }],
    ['(exit 1, 43.2s)', { kind: 'exit', code: 1, ms: 43200 }],
    ['(no output, exit 0, 0.3s)', { kind: 'exit', code: 0, ms: 300 }],
    ['(signal: killed, 3.2s)', { kind: 'signal', signal: 'killed', ms: 3200 }],
    ['(timed out after 120s — partial output above; rerun with exec_session for a long run, or raise timeout_ms)', { kind: 'timeout', after: '120s', ms: 120000 }],
    ['(interrupted by user after 12.3s — partial output above)', { kind: 'interrupted', by: 'user', ms: 12300 }],
    ['(interrupted by agent after 4.1s — partial output above)', { kind: 'interrupted', by: 'agent', ms: 4100 }],
    ['(nusashell restarted after 8.0s — partial output above)', { kind: 'interrupted', by: 'server', ms: 8000 }],
    ['(canceled after 12.3s — partial output above)', { kind: 'canceled', ms: 12300 }],
  ];
  for (const [line, close] of cases) {
    const out = closeStatus('done\n' + line);
    assert.deepEqual(out.close, close, line);
    assert.equal(out.body, 'done', line);
  }
  // a status-only result has no body at all
  assert.deepEqual(closeStatus('(no output, exit 0, 0.3s)'), { body: '', close: { kind: 'exit', code: 0, ms: 300 } });
  // the duration is optional: it says how long, never what happened
  assert.deepEqual(closeStatus('x\n(exit 2)').close, { kind: 'exit', code: 2, ms: undefined });
  assert.deepEqual(closeStatus('done\n(exit 0)').close, { kind: 'exit', code: 0, ms: undefined });
  // a stored output may end with the newline that followed the status line
  assert.deepEqual(closeStatus('done\n(exit 1, 8.4s)\n').close, { kind: 'exit', code: 1, ms: 8400 });
  // text that merely ends in parentheses is not a status line
  assert.equal(closeStatus('done\n(see the log)'), null);
  assert.equal(closeStatus('done'), null);
  assert.equal(closeStatus(''), null);
});

// A slow run's hint sits ABOVE the status line, so the last line is still the
// status the client reads. The reversed order — status, then hint — made a
// failed 25-second command render as a success (B-019); both shapes are pinned
// here.
test('a long-run hint above the status line keeps the exit code readable', () => {
  const failed = 'boom\nran 25s; use exec_session and poll for runs like this\n(exit 3, 25.0s)';
  assert.deepEqual(closeStatus(failed).close, { kind: 'exit', code: 3, ms: 25000 });
  assert.equal(toolFailed(failed), true);
  const ending = toolEnding({ status: 'settled', output: failed });
  assert.deepEqual([ending.kind, ending.code, ending.word], ['exit', 3, 'exit 3']);

  const clean = 'done\nran 21s; use exec_session and poll for runs like this\n(exit 0, 21.0s)';
  assert.equal(toolEnding({ status: 'settled', output: clean }).kind, 'ok');
  assert.equal(toolFailed(clean), false);

  // The shape the fix removed: a status line buried above a trailing hint is
  // not a status the client can read, and the call would read as a success.
  assert.equal(closeStatus('done\n(exit 3, 25.0s)\nran 25s; use exec_session and poll for runs like this'), null);
});

test('a command that exited nonzero counts as failed; one we stopped does not', () => {
  assert.equal(toolFailed('done\n(exit 0, 4.4s)'), false);
  assert.equal(toolFailed('done\n(exit 1, 43.2s)'), true);
  assert.equal(toolFailed('done\n(exit 127, 0.1s)'), true);
  assert.equal(toolFailed('(no output, exit 0, 0.3s)'), false);
  assert.equal(toolFailed('done\n(signal: killed, 3.2s)'), true, 'a signal that killed it is a failure');
  // our own hand: a cap, a Stop, a restart is not the command failing
  assert.equal(toolFailed('partial\n(timed out after 120s — partial output above; rerun with exec_session for a long run, or raise timeout_ms)'), false);
  assert.equal(toolFailed('partial\n(interrupted by user after 12.3s — partial output above)'), false);
  assert.equal(toolFailed('partial\n(interrupted by agent after 4.1s — partial output above)'), false);
  assert.equal(toolFailed('partial\n(nusashell restarted after 8.0s — partial output above)'), false);
  assert.equal(toolFailed('partial\n(canceled after 12.3s — partial output above)'), false);
  // other tools keep their own wording
  assert.equal(toolFailed('error: no such file'), true);
  assert.equal(toolFailed('all good'), false);
});

// One value says how a call ended, and the row, its footer, and the group's
// count all read it. These are the ten shapes the runner can leave behind.
test('toolEnding names every ending once', () => {
  const cases = [
    [{ status: 'streaming', at: 0 }, 'running', 'live', '', ''],
    [{ status: 'settled', output: 'done\n(exit 0, 2.1s)' }, 'ok', 'ok', '', ''],
    [{ status: 'settled', output: 'FAIL\n(exit 1, 8.4s)' }, 'exit', 'bad', 'exit 1', 'bad'],
    [{ status: 'settled', output: 'x\n(signal: killed, 3.2s)' }, 'signal', 'bad', 'killed', 'bad'],
    [{ status: 'settled', output: 'x\n(timed out after 120s — partial output above)' }, 'timeout', 'warn', 'timed out', 'warn'],
    [{ status: 'settled', output: 'x\n(interrupted by user after 12.3s — partial)' }, 'stopped', 'ring', 'stopped', 'muted'],
    [{ status: 'settled', output: 'x\n(interrupted by agent after 4.1s — partial)' }, 'stopped', 'ring', 'stopped by agent', 'muted'],
    [{ status: 'settled', output: 'x\n(nusashell restarted after 8.0s — partial)' }, 'stopped', 'ring', 'restarted', 'muted'],
    [{ status: 'settled', output: 'x\n(canceled after 12.3s — partial)' }, 'canceled', 'ring', 'canceled', 'muted'],
    [{ status: 'pending' }, 'pending', 'none', 'no result', 'muted'],
  ];
  for (const [item, kind, mark, word, tone] of cases) {
    const got = toolEnding(item);
    assert.deepEqual([got.kind, got.mark, got.word, got.tone], [kind, mark, word, tone], JSON.stringify(item));
  }
  // the backend can call a clean exit a failure — it is authoritative
  assert.equal(toolEnding({ status: 'failed', output: 'done\n(exit 0, 1.0s)' }).kind, 'failed');
  // no status line: the wording of a stored result decides
  assert.equal(toolEnding({ status: 'settled', output: 'error: no such file' }).kind, 'failed');
  assert.equal(toolEnding({ status: 'success', output: 'ok' }).kind, 'ok');
  // the footer detail each ending carries
  assert.equal(toolEnding({ status: 'settled', output: '(exit 1, 1s)' }).code, 1);
  assert.equal(toolEnding({ status: 'settled', output: '(timed out after 120s — x)' }).cap, '120s');
  assert.equal(toolEnding({ status: 'settled', output: '(interrupted by agent after 1s — x)' }).by, 'agent');
});

// #529: the review call's row and card read one view — the tool names a
// fusion lead's critic calls go by, the status the server answered, and
// the critic room the answer names for its thread link.
const CRITIC_IN = JSON.stringify({ checkpoint: 'plan', message: 'Goal: greet. Plan: add greeting.py.' });
const CRITIC_OUT = (o) => JSON.stringify({ checkpoint: 'plan', runtime: 'model fake/demo-critic · effort high', ...o });
const criticCall = (over = {}) => ({
  id: 'c1', name: 'critic', type: 'origin', input: CRITIC_IN, output: '', status: 'pending',
  calledAt: '2026-12-28T10:00:00Z', ...over,
});

test('criticView reads only the review tools, under every name they go by', () => {
  assert.equal(criticView({ name: 'exec', input: '{}', output: '' }), null, 'an ordinary tool is no review');
  assert.equal(criticView({ name: 'sidekick', input: '{}', output: '' }), null, 'a sidekick call is no review');
  for (const name of ['critic', 'critic_wait', 'mcp__fusion__critic', 'mcp__fusion__critic_wait']) {
    const v = criticView(criticCall({ name, status: 'requested' }));
    assert.ok(v, `${name} was not read as a review`);
  }
});

test('criticView says what the review is doing, by status', () => {
  const running = criticView(criticCall({ status: 'requested' }));
  assert.equal(running.status, 'running');
  assert.equal(running.verb, 'Critic is reviewing the plan');
  assert.equal(running.checkpoint, 'plan');
  assert.equal(running.message, 'Goal: greet. Plan: add greeting.py.');

  const waiting = criticView(criticCall({ name: 'critic_wait', status: 'requested' }));
  assert.equal(waiting.verb, 'Waiting for the critic');

  const done = criticView(criticCall({ status: 'completed', output: CRITIC_OUT({ status: 'completed', critique: 'No findings.', critic: { id: 'c_crit' } }) }));
  assert.equal(done.status, 'completed');
  assert.equal(done.verb, 'Critic reviewed the plan');
  assert.equal(done.critique, 'No findings.');
  assert.equal(done.room, 'c_crit', 'the answer names the critic room for the thread link');

  const still = criticView(criticCall({ status: 'completed', output: CRITIC_OUT({ status: 'running' }) }));
  assert.equal(still.verb, 'Critic is still reviewing the plan');

  const failed = criticView(criticCall({ status: 'completed', output: CRITIC_OUT({ status: 'failed', error: 'the provider is down' }) }));
  assert.equal(failed.status, 'failed');
  assert.equal(failed.verb, 'Critic could not review the plan');
  assert.equal(failed.error, 'the provider is down');

  const stopped = criticView(criticCall({ status: 'completed', output: CRITIC_OUT({ status: 'stopped' }) }));
  assert.equal(stopped.status, 'stopped');
  assert.equal(stopped.verb, 'The review of the plan was stopped');
});

test('criticView keeps a refused call readable and an old stored call linkless', () => {
  const refused = criticView(criticCall({ status: 'failed', output: 'error: tool not permitted' }));
  assert.equal(refused.status, 'refused');
  assert.equal(refused.verb, 'Critic: the plan', 'a refused call keeps its plain label');
  assert.equal(refused.note, 'error: tool not permitted', 'the refusal shows as it came');

  // A call stored before the critic became a room carries no `critic` row:
  // the view still reads, and the card has no thread to link.
  const old = criticView(criticCall({ status: 'completed', output: CRITIC_OUT({ status: 'completed', critique: 'Looks good.' }) }));
  assert.equal(old.status, 'completed');
  assert.equal(old.room, '', 'an old call names no room');
});

test('toolEnding marks a review that failed or was stopped as no review', () => {
  const failed = criticCall({ status: 'completed', output: CRITIC_OUT({ status: 'failed', error: 'down' }) });
  const stopped = criticCall({ status: 'completed', output: CRITIC_OUT({ status: 'stopped' }) });
  const done = criticCall({ status: 'completed', output: CRITIC_OUT({ status: 'completed', critique: 'ok' }) });
  const refused = criticCall({ status: 'failed', output: 'error: tool not permitted' });
  for (const [item, word] of [[failed, 'no review'], [stopped, 'no review'], [done, ''], [refused, 'failed']]) {
    const got = toolEnding(item);
    assert.equal(got.word, word, `${item.output}: ${got.word}`);
  }
  assert.equal(toolEnding(failed).kind, 'unreviewed');
  assert.equal(toolEnding(failed).tone, 'warn');
});

test('a group counts failures and timeouts, never stops', () => {
  const kinds = (items) => items.map((i) => toolEnding(i).kind);
  const one = { status: 'settled', output: 'x\n(exit 1, 1s)' };
  const timeout = { status: 'settled', output: 'x\n(timed out after 120s — y)' };
  const stop = { status: 'settled', output: 'x\n(interrupted by user after 1s — y)' };
  const cancel = { status: 'settled', output: 'x\n(canceled after 1s — y)' };
  const clean = { status: 'settled', output: 'x\n(exit 0, 1s)' };
  assert.deepEqual(kinds([clean, clean, clean, clean]), ['ok', 'ok', 'ok', 'ok']);
  assert.deepEqual(kinds([clean, one, clean, clean]), ['ok', 'exit', 'ok', 'ok']);
  assert.deepEqual(kinds([clean, timeout, clean, clean]), ['ok', 'timeout', 'ok', 'ok']);
  assert.deepEqual(kinds([clean, stop, cancel, clean]), ['ok', 'stopped', 'canceled', 'ok']);
});

// Whether a prompt came from another thread is the server's word (userType
// 'relay'), not something read back out of the text: a prompt the owner starts
// with "[From thread …]" is still theirs to edit.
test('a relayed prompt is told by its field, not by its text', () => {
  const head = '[From thread @raven Audit (c_4TCLFPOTI7LSWB4FYSYZWY4V5N)]\n[Your answer here does not reach that thread. Use the send tool.]\n\nhere is the file';

  // the server says relay: its artefacts stay inside the block
  const relayed = userLayout({ userType: 'relay' });
  assert.deepEqual(relayed, { foreign: true, extras: 'foreign' });

  // an owner message that merely starts like a relay is the owner's own
  const own = userLayout({});
  assert.deepEqual(own, { foreign: false, extras: 'own' });
  const ownItem = historyItems([{ id: 'm1', role: 'user', content: head }])[0];
  assert.equal(userLayout(ownItem).foreign, false, 'the text does not decide it');

  // a relay the server marks but whose provenance is missing (a record that
  // predates the field) still reads foreign, and still names Another thread
  const bare = historyItems([{ id: 'm2', role: 'user', content: 'no head here', userType: 'relay' }])[0];
  assert.equal(userLayout(bare).foreign, true);
  assert.equal(bare.relay, undefined);
  assert.equal(senderHead(bare).name, 'Another thread');

  // a note is not a prompt
  assert.equal(historyItems([{ id: 'm3', role: 'user', userType: 'system', content: 'note' }])[0].kind, 'note');
});

// A compaction checkpoint is a boundary, not a message: its own kind once,
// between what came before it and what followed — never a note, never a
// prompt, and the transcript pipeline leaves it in place.
test('a compaction checkpoint becomes one divider between the messages it seals', () => {
  const messages = [
    { id: 'm1', role: 'user', content: 'earlier ask' },
    { id: 'm2', role: 'assistant', content: 'earlier answer' },
    { id: 'm3', role: 'user', userType: 'compaction', content: '[COMPACTION CHECKPOINT]\n\n…summary…' },
    { id: 'm4', role: 'assistant', content: 'after the seal' },
    { id: 'm5', role: 'user', content: 'next ask' },
  ];
  // the raw flattening: one item, in place
  const kinds = historyItems(messages).map((i) => i.kind);
  assert.deepEqual(kinds, ['user', 'text', 'compaction', 'text', 'user']);
  assert.equal(kinds.indexOf('compaction'), 2, 'between the sealed turn and what followed');
  // and it survives the transcript's own pipeline untouched, once
  const piped = group(joinText(historyItems(messages))).map((i) => i.kind);
  assert.deepEqual(piped, ['user', 'text', 'compaction', 'text', 'user']);
  assert.equal(piped.filter((k) => k === 'compaction').length, 1, 'one divider per checkpoint');

  // a plain system note stays a note
  assert.equal(historyItems([{ id: 'm6', role: 'user', userType: 'system', content: 'note' }])[0].kind, 'note');
  // the owner's own and a relayed prompt are still prompts
  const relay = historyItems([{ id: 'm7', role: 'user', userType: 'relay', content: 'x' }])[0];
  assert.equal(relay.kind, 'user');
  assert.equal(userLayout(relay).foreign, true);
  const dispatched = historyItems([{ id: 'm8', role: 'user', userType: 'dispatch', content: 'run', dispatch: { source: 'automation', id: 'au_1', name: 'Watch' } }])[0];
  assert.equal(dispatched.kind, 'user');
  assert.equal(isPrompt(dispatched.msg), true, 'a dispatch is still a prompt the room owes an answer');
});

// A tool row that points at another room shows a name, never a raw id: the
// label, else the title, else the last six characters of the id as a handle.
// The name is read from the tool's own result — the thread object the server
// answered with — and while the call still runs, from what the input named.
const thread = { id: 'c_LOAFF7RSKLSUR25VRMTZQIJEYI', label: 'dog', title: 'FE work' };

test('a room tool reads the label and the title from its own result', () => {
  const sent = toolRoom('conversation_send', '{"conversationId":"c_LOAFF7RSKLSUR25VRMTZQIJEYI","text":"hi"}',
    JSON.stringify({ threadId: 'c_LOAFF7RSKLSUR25VRMTZQIJEYI', delivery: 'queued', position: 1, thread }));
  assert.deepEqual(sent, { verb: 'Sent', detail: '', names: [{ id: 'c_LOAFF7RSKLSUR25VRMTZQIJEYI', label: 'dog', title: 'FE work', short: '' }] });
  // one shape for every room tool, so they cannot drift apart
  for (const name of ['conversation_stop', 'conversation_read', 'conversation_wait']) {
    const out = toolRoom(name, '{"conversationId":"c_1"}', JSON.stringify({ thread }));
    assert.deepEqual(out.names, [{ id: 'c_LOAFF7RSKLSUR25VRMTZQIJEYI', label: 'dog', title: 'FE work', short: '' }], name);
  }
});

test('a thread with no label reads as its quoted title, with no at-sign to invent a handle', () => {
  const out = toolRoom('conversation_read', '{"conversationId":"c_1"}', JSON.stringify({ thread: { id: 'c_1', title: 'Read file di luar folder' } }));
  assert.deepEqual(out.names, [{ id: 'c_1', label: '', title: 'Read file di luar folder', short: '' }]);
});

test('a thread with neither label nor title reads as the last six of its id', () => {
  const out = toolRoom('conversation_read', '{"conversationId":"c_1"}', JSON.stringify({ thread: { id: 'c_LOAFF7RSKLSUR25VRMTZQIJEYI', title: '' } }));
  assert.deepEqual(out.names, [{ id: 'c_LOAFF7RSKLSUR25VRMTZQIJEYI', label: '', title: '', short: '@QIJEYI' }]);
});

test('a row still streaming shows the short id, and the result’s label replaces it', () => {
  const input = '{"conversationId":"c_LOAFF7RSKLSUR25VRMTZQIJEYI","text":"hi"}';
  // no output yet: never blank, and never a name guessed from the id
  assert.deepEqual(toolRoom('conversation_send', input, '').names, [{ id: 'c_LOAFF7RSKLSUR25VRMTZQIJEYI', label: '', title: '', short: '@QIJEYI' }]);
  // a partial input is still the id the caller asked for, said short until the rest arrives
  assert.deepEqual(toolRoom('conversation_send', '{"conversationId":"c_LOAFF', '').names, [{ id: '', label: '', title: '', short: '@_LOAFF' }]);
  // the result carries the name, so the handle goes away
  const landed = toolRoom('conversation_send', input, JSON.stringify({ thread }));
  assert.deepEqual(landed.names, [{ id: 'c_LOAFF7RSKLSUR25VRMTZQIJEYI', label: 'dog', title: 'FE work', short: '' }]);
  // A label in the input is not a name: it is read as an opaque handle, so a
  // model that writes a room's name cannot put that name in the transcript —
  // and a call that fails never gets a result to correct it.
  assert.deepEqual(toolRoom('conversation_stop', '{"conversationId":"@dog"}', '').names, [{ id: 'dog', label: '', title: '', short: '@dog' }]);
  assert.deepEqual(toolRoom('conversation_stop', '{"conversationId":"@jabberwocky"}', '').names, [{ id: 'jabberwocky', label: '', title: '', short: '@rwocky' }],
    'a longer one is visibly a handle, not the name it was written as');
  assert.equal(shortHandle('c_LOAFF7RSKLSUR25VRMTZQIJEYI'), '@QIJEYI');
  assert.equal(shortHandle(''), '');
});


test('fusion tools read their sidekick thread as the room they name', () => {
  const side = { id: 'c_SIDE123456', label: 'otter', title: 'Hands' };
  const output = JSON.stringify({ status: 'running', sidekick: side });
  const handed = toolRoom('sidekick', '{"message":"do it"}', output);
  assert.deepEqual(handed, { verb: 'Handed to', detail: '', names: [{ id: 'c_SIDE123456', label: 'otter', title: 'Hands', short: '' }] });
  for (const [name, verb] of [['sidekick_wait', 'Waited for'], ['sidekick_stop', 'Stopped']]) {
    const out = toolRoom(name, '{}', output);
    assert.equal(out.verb, verb);
    assert.deepEqual(out.names, handed.names, name);
  }
  // While the first handoff is still running there is no output yet; the
  // lead's known sidekick id still lets the row name the room.
  assert.deepEqual(toolRoom('sidekick_wait', '{}', '', undefined, 'c_SIDE123456').names,
    [{ id: 'c_SIDE123456', label: '', title: '', short: '@123456' }]);
});

test('one search result naming two rooms renders two names, in one shape', () => {
  const out = toolRoom('conversation_search', '{"query":"prepend scroll"}', JSON.stringify({
    hits: [
      { threadId: 'c_A', label: 'dog', title: 'FE work', seq: 4, snippet: '…' },
      { threadId: 'c_B', label: '', title: 'Read file di luar folder', seq: 9, snippet: '…' },
      { threadId: 'c_C', title: '', seq: 2, snippet: '…' },
    ],
  }));
  assert.equal(out.verb, 'Searched');
  assert.equal(out.detail, 'prepend scroll', 'the query still says what was searched');
  assert.deepEqual(out.names, [
    { id: 'c_A', label: 'dog', title: 'FE work', short: '' },
    { id: 'c_B', label: '', title: 'Read file di luar folder', short: '' },
    { id: 'c_C', label: '', title: '', short: '@c_C' },
  ]);
});

const ghost = (id) => ({ id, name: '', input: '', output: '', status: 'failed' });
const assistant = (id, calls, tail = []) => ({
  id, role: 'assistant', toolCalls: calls,
  parts: [...calls.map((c) => ({ kind: 'tool_call', toolCallId: c.id })), ...tail],
});

test('empty failed tool rows become one quiet count, after the tools that remain', () => {
  const messages = [
    assistant('a1', [ghost('g1'), ghost('g2'), ghost('g3'), { id: 'real', name: 'exec', input: '{"command":"ls"}', output: '', status: 'failed' }], [{ kind: 'text', text: 'done' }]),
    { id: 'u', role: 'user', content: 'next' },
    assistant('a2', [ghost('g4')]),
  ];
  const raw = historyItems(messages);
  const shown = group(joinText(foldGhosts(raw)));
  const lines = shown.filter((it) => it.kind === 'ghosts');
  assert.deepEqual(lines.map((it) => it.text), [
    '3 agent events with no recorded detail',
    '1 agent event with no recorded detail',
  ]);
  assert.equal(shown.some((it) => it.kind === 'activity' && it.items.some(isGhostTool)), false, 'a ghost is not a card');
  assert.equal(shown.filter((it) => it.kind === 'tool').length, 0);
  const activity = shown.find((it) => it.kind === 'activity');
  assert.equal(activity.items.length, 1);
  assert.equal(activity.items[0].name, 'exec');
  const lineAt = shown.findIndex((it) => it.kind === 'ghosts');
  assert.ok(lineAt > shown.findIndex((it) => it.kind === 'activity'), 'the count follows that turn\'s tool rows');
  assert.ok(lineAt < shown.findIndex((it) => it.kind === 'text'), 'and it stays with the turn, ahead of its text');
  assert.equal(shown.filter((it) => it.kind === 'user').length, 1);
});

test('a turn with no empty failed rows is left as it was', () => {
  const plain = historyItems([{ id: 'a', role: 'assistant', content: 'hello' }]);
  assert.equal(foldGhosts(plain), plain);
  const named = historyItems([assistant('a', [{ id: 'real', name: 'exec', input: '{"command":"ls"}', output: '', status: 'failed' }])]);
  assert.equal(foldGhosts(named), named);
  assert.equal(named[0].kind, 'tool');
  const pending = historyItems([assistant('a', [{ id: 'p', name: '', input: '', status: 'pending' }])]);
  assert.equal(foldGhosts(pending), pending, 'a call that has not finished is not a ghost');
  assert.equal(pending[0].status, 'pending');
  const namedWord = historyItems([assistant('a', [{ id: 'real', name: 'exec', input: '{"command":"ls"}', output: 'failed', status: 'failed' }])]);
  assert.equal(foldGhosts(namedWord), namedWord, 'a named call whose output is the word failed stays a card');
});

test('an empty failed row stored as the word failed is still one quiet line', () => {
  const shown = foldGhosts(historyItems([
    assistant('a', [ghost('g1'), { id: 'g2', name: '', input: '', output: 'failed', status: 'failed' }]),
  ]));
  assert.deepEqual(shown.map((it) => it.kind), ['ghosts']);
  assert.equal(shown[0].text, '2 agent events with no recorded detail');
});

// The capture, as stored: entity() wrote name "tool" and input "{}" because
// the row had no title, kind, or input. type "delegated" is on every call.
const captured = (id, output = '') => ({
  id, name: 'tool', type: 'delegated', status: 'failed', input: '{}', output,
});

test('two stored placeholder rows are one quiet line', () => {
  // The capture, both spellings finish() leaves in an empty output.
  const shown = group(joinText(foldGhosts(historyItems([
    assistant('a', [captured('unknown-bare-1', ''), captured('agent-9c1d', 'failed')]),
  ]))));
  assert.deepEqual(shown.map((it) => it.kind), ['ghosts']);
  assert.equal(shown[0].text, '2 agent events with no recorded detail');
  assert.equal(shown.some((it) => it.kind === 'tool' || it.kind === 'activity'), false, 'neither placeholder is a card');
  const noisy = historyItems([assistant('b', [captured('g', 'ran\n(exit 1)')])]);
  assert.equal(foldGhosts(noisy), noisy, 'a real output on the placeholder pair stays a card');
});

test('a real call that failed with no output stays a card', () => {
  const plain = { id: 'call-plain-2', name: 'Run workspace tests', type: 'delegated', status: 'failed', input: '{}', output: '' };
  const items = historyItems([assistant('a', [plain, captured('unknown-bare-1'), captured('agent-9c1d', 'failed')])]);
  const shown = foldGhosts(items);
  assert.equal(shown.filter((it) => it.kind === 'tool').length, 1);
  assert.equal(shown.find((it) => it.kind === 'tool').name, 'Run workspace tests');
  assert.equal(shown.find((it) => it.kind === 'ghosts').text, '2 agent events with no recorded detail');
  const realInput = historyItems([assistant('b', [{ id: 't', name: 'tool', type: 'delegated', status: 'failed', input: '{"path":"a.go"}', output: '' }])]);
  assert.equal(foldGhosts(realInput), realInput, 'the placeholder name with a real input is not the pair');
  const pending = historyItems([assistant('c', [{ id: 'p', name: 'tool', type: 'delegated', status: 'pending', input: '{}', output: '' }])]);
  assert.equal(foldGhosts(pending), pending, 'a call that has not failed is not a ghost');
});

test('a tool that names no room keeps the summary of its arguments', () => {
  assert.equal(toolRoom('exec', '{"command":"ls"}', 'out'), null);
  assert.equal(toolRoom('conversation_list', '{}', '{}'), null, 'a listing is not a row about one room');
  // a spawn answers the id it opened, before any name exists
  assert.deepEqual(toolRoom('conversation_spawn', '{"prompt":"go"}', '{"threadId":"c_NEW123456"}').names,
    [{ id: 'c_NEW123456', label: '', title: '', short: '@123456' }]);
  // an export answers a file, not a thread object
  assert.deepEqual(toolRoom('conversation_export', '{"conversationId":"c_1"}', '{"path":"out/a.jsonl","threads":1}'),
    { verb: 'Exported', detail: 'out/a.jsonl', names: [] });
});

// B-134: live steer provenance rides the frame — never the body text.
test('a relay steer frame carries userType and relay onto the live segment', () => {
  const t = turn();
  applyFrame(t, frame('turn.steer', {
    inputId: 'req-relay',
    text: '[From thread @hawk Lead]\nship it',
    final: true,
    userType: 'relay',
    relay: { id: 'c_SENDER', label: 'hawk', title: 'Lead' },
  }, 0));
  const s = t.segments[0];
  assert.equal(s.kind, 'steer');
  assert.equal(s.userType, 'relay');
  assert.deepEqual(s.relay, { id: 'c_SENDER', label: 'hawk', title: 'Lead' });
  assert.equal(relayName(s.relay), '@hawk');
});

test('an owner steer frame without provenance has no head fields', () => {
  const t = turn();
  applyFrame(t, frame('turn.steer', {
    inputId: 'req-own',
    text: '[From thread @fake]\nlooks like a relay but is not',
    final: true,
  }, 0));
  const s = t.segments[0];
  assert.equal(s.userType, undefined);
  assert.equal(s.relay, undefined);
});

test('snapshot steer parts keep relay provenance', () => {
  const t = turn();
  snapshotSegments(t, [{
    kind: 'steer', inputId: 'i1', text: 'hi', final: true,
    userType: 'relay', relay: { id: 'c_1', label: 'bobcat', title: 'BE' },
  }]);
  assert.equal(t.segments[0].userType, 'relay');
  assert.equal(t.segments[0].relay.label, 'bobcat');
});

// A lead's update and a chat message steered in arrive with their records on
// the frame and in the snapshot, the same ones history keeps; a later chunk
// never replaces what the first one said.
test('steer frames and snapshots keep handoff and chat provenance', () => {
  const t = turn();
  applyFrame(t, frame('turn.steer', { inputId: 'm_up', text: 'stop at ', final: false, userType: 'relay', handoff: { kind: 'update' } }, 0));
  applyFrame(t, frame('turn.steer', { inputId: 'm_up', text: 'the API', final: true }, 1));
  applyFrame(t, frame('turn.steer', { text: 'yes', final: true, chat: { channel: 'whatsapp', sender: '', owner: true, quote: 'ship?', lost: 0 } }, 2));
  const [up, chat] = t.segments;
  assert.equal(up.text, 'stop at the API');
  assert.deepEqual(up.handoff, { kind: 'update' });
  assert.equal(userLayout(up).foreign, true);
  assert.equal(chat.chat.quote, 'ship?');
  assert.equal(userLayout(chat).foreign, false);

  const s = turn();
  snapshotSegments(s, [{ kind: 'steer', inputId: 'i1', text: 'brief', final: true, userType: 'relay', handoff: { kind: 'next' } }]);
  assert.deepEqual(s.segments[0].handoff, { kind: 'next' });
});

test('steer frames and snapshots keep dispatch provenance', () => {
  const t = turn();
  applyFrame(t, frame('turn.steer', { inputId: 'm_d', text: 'run the watch', final: true, userType: 'dispatch', dispatch: { source: 'automation', id: 'au_1', name: 'WEC CVE watch' } }, 0));
  assert.equal(t.segments[0].userType, 'dispatch');
  assert.deepEqual(t.segments[0].dispatch, { source: 'automation', id: 'au_1', name: 'WEC CVE watch' });
  assert.equal(userLayout(t.segments[0]).foreign, true);

  const s = turn();
  snapshotSegments(s, [{ kind: 'steer', inputId: 'i1', text: 'assign', final: true, userType: 'dispatch', dispatch: { source: 'board', ref: '448', name: 'Title', projectId: 'p1' } }]);
  assert.equal(s.segments[0].dispatch.source, 'board');
  assert.equal(userLayout(s.segments[0]).foreign, true);
});

test('provenance keeps each of the seven kinds only from its record', () => {
  assert.deepEqual(provenance({ userType: 'origin' }), { userType: 'origin' });
  assert.deepEqual(provenance({ userType: 'relay', relay: { id: 'c_1', label: 'lion' } }).relay.id, 'c_1');
  assert.equal(provenance({ userType: 'relay', relay: {} }).relay, undefined);
  assert.deepEqual(provenance({ userType: 'event', event: { source: 'board' } }).event.source, 'board');
  assert.equal(provenance({ userType: 'event', event: {} }).event, undefined);
  assert.deepEqual(provenance({ userType: 'relay', handoff: { kind: 'next' } }).handoff.kind, 'next');
  assert.equal(provenance({ handoff: {} }).handoff, undefined);
  assert.deepEqual(provenance({ userType: 'dispatch', dispatch: { source: 'automation', name: 'Watch' } }).dispatch.source, 'automation');
  assert.equal(provenance({ userType: 'dispatch', dispatch: { name: 'Watch' } }).dispatch, undefined);
  assert.deepEqual(provenance({ chat: { channel: 'whatsapp', sender: 'Ana' } }).chat.sender, 'Ana');
  assert.equal(provenance({ chat: {} }).chat, undefined);
  assert.equal(provenance({ userType: 'harness' }).userType, 'harness');
  assert.equal(provenance({ userType: 'system' }).userType, 'system');
  assert.equal(provenance({ userType: 'compaction' }).userType, 'compaction');
});

test('senderHead names every foreign kind from its record', () => {
  const room = { info: { projectId: 'p1', sidekickOf: 'c_lead' } };
  assert.equal(senderHead({}), null);
  assert.equal(senderHead({ userType: 'origin' }), null);

  const relay = senderHead({ userType: 'relay', relay: { id: 'c_1', label: 'lion', title: 'Heartbeat' } });
  assert.equal(relay.eyebrow, 'Relayed');
  assert.equal(relay.name, '@lion');
  assert.equal(relay.detail, 'Heartbeat');
  assert.equal(relay.href, '#/c/c_1');
  assert.equal(relay.icon, 'bot');

  const bare = senderHead({ userType: 'relay' });
  assert.equal(bare.name, 'Another thread');
  assert.equal(bare.href, '');

  const handoff = senderHead({ userType: 'relay', handoff: { kind: 'update', id: 'c_lead', label: 'dragonfly', title: 'Lead' } }, room);
  assert.equal(handoff.eyebrow, 'Fusion lead');
  assert.equal(handoff.name, 'Update from the lead');
  assert.equal(handoff.detail, '@dragonfly');
  assert.equal(handoff.href, '#/c/c_lead');
  const handoffNoId = senderHead({ userType: 'relay', handoff: { kind: 'first', title: 'Lead room' } }, room);
  assert.equal(handoffNoId.detail, 'Lead room');
  assert.equal(handoffNoId.href, '#/c/c_lead');
  const handoffBare = senderHead({ userType: 'relay', handoff: { kind: 'next' } }, {});
  assert.equal(handoffBare.detail, '');
  assert.equal(handoffBare.href, '');

  const auto = senderHead({ userType: 'dispatch', dispatch: { source: 'automation', id: 'au_1', name: 'WEC CVE watch' } });
  assert.equal(auto.eyebrow, 'Automation');
  assert.equal(auto.name, 'WEC CVE watch');
  assert.equal(auto.href, '#/settings/automations/au_1');
  assert.equal(auto.icon, 'clock');
  const autoBare = senderHead({ userType: 'dispatch', dispatch: { source: 'automation' } });
  assert.equal(autoBare.name, 'Automation');
  assert.equal(autoBare.eyebrow, '');
  assert.equal(autoBare.href, '');

  const board = senderHead({ userType: 'dispatch', dispatch: { source: 'board', ref: '##448', name: 'Title', projectId: 'p1', by: { kind: 'owner' } } }, room);
  assert.equal(board.eyebrow, 'Board');
  assert.equal(board.name, '#448');
  assert.equal(board.detail, 'Title');
  assert.equal(board.by, 'Assigned by you');
  assert.equal(board.ticket, '448');
  assert.equal(board.icon, 'board');
  const thread = senderHead({ userType: 'dispatch', dispatch: { source: 'board', ref: '448', projectId: 'p1', by: { kind: 'thread', name: '@@hornet', id: 'c_h' } } }, room);
  assert.equal(thread.by, 'Assigned by @hornet');
  const unnamed = senderHead({ userType: 'dispatch', dispatch: { source: 'board', ref: '448', projectId: 'p9', by: { kind: 'thread', id: 'c_4TCLFPOTI7LSWB4FYSYZWY4V5N' } } }, room);
  assert.equal(unnamed.by, 'Assigned by c_4TCLFPOTI7…');
  assert.equal(unnamed.ticket, '', 'a board from another project does not open here');
  const unknown = senderHead({ userType: 'dispatch', dispatch: { source: 'board' } }, room);
  assert.equal(unknown.name, 'Board');
  assert.equal(unknown.eyebrow, '');
  assert.equal(unknown.by, '');
});

// The reply footer's pace line: duration always, speed only when the
// server measured the model's own time — tool runs and waits stay out of
// it. A reply without that time, or without tokens, shows the duration
// alone.
test('replyPace formats duration and estimated speed', () => {
  assert.equal(replyPace({ durationMs: 42000, outputTokens: 840, modelMs: 4000 }), '42s · ~210 tok/s');
  assert.equal(replyPace({ durationMs: 42000, outputTokens: 840 }), '42s');
  assert.equal(replyPace({ durationMs: 42000, outputTokens: 840, modelMs: 0 }), '42s');
  assert.equal(replyPace({ durationMs: 42000, outputTokens: 0, modelMs: 4000 }), '42s');
  assert.equal(replyPace(null), '');
  assert.equal(replyPace({ durationMs: 0, outputTokens: 10, modelMs: 4000 }), '');
});

// turnEndDetails hands the footer the stored reply's author and turn
// stats alongside its Markdown, source, and rating — reset between turns.
test('turnEndDetails carries author and stats of the last sourced text', () => {
  const author = { providerId: 'openrouter', modelId: 'claude-sonnet-4.6' };
  const stats = { durationMs: 42000, outputTokens: 840 };
  const items = group(joinText(historyItems([
    { id: 'u1', role: 'user', content: 'go' },
    { id: 'm1', role: 'assistant', content: 'first', author, turnStats: stats },
    { id: 'm2', role: 'assistant', content: 'the reply', author, turnStats: stats },
    { id: 'u2', role: 'user', content: 'again' },
    { id: 'm3', role: 'assistant', content: 'older', author, turnStats: stats },
  ])));
  const ends = [...turnEndDetails(items).values()];
  assert.equal(ends.length, 2);
  assert.equal(ends[0].source, 'm2');
  assert.deepEqual(ends[0].author, author);
  assert.deepEqual(ends[0].stats, stats);
  assert.equal(ends[1].source, 'm3');
  assert.deepEqual(ends[1].stats, stats);

  // A reply stored before the fields existed carries neither.
  const old = group(joinText(historyItems([
    { id: 'u1', role: 'user', content: 'go' },
    { id: 'm1', role: 'assistant', content: 'old reply' },
  ])));
  const [end] = [...turnEndDetails(old).values()];
  assert.equal(end.author, null);
  assert.equal(end.stats, null);
});
