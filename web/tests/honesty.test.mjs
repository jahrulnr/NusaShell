// ACP honesty cards and the blind-room words, against the design's sentences.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { agentTimeSeconds, honestyCard, liveStatus, roomBusy, rowStatus, shortClass } from '../lib/chat.js';

const prompt = { id: 'm1', role: 'user', content: 'hello' };
const answer = { id: 'm2', role: 'assistant', content: 'done' };

test('the clock word is the server clock, and a missing stamp is not a counter', () => {
  const preparing = liveStatus({
    info: { runtime: 'agent' },
    live: { clock: 'preparing', startedAt: 1000 },
  }, 4000);
  assert.equal(preparing.text, 'Preparing the agent');
  assert.equal(preparing.counter, 3);

  const waiting = liveStatus({
    info: { runtime: 'agent' },
    live: { clock: 'waiting', promptedAt: 1000 },
  }, 6000);
  assert.equal(waiting.text, 'Waiting for the agent');
  assert.equal(waiting.note, 'no update for 5s');

  const wrong = liveStatus({
    info: { runtime: 'agent' },
    live: { clock: 'working' },
  }, 9000);
  assert.equal(wrong.text, 'In progress');
  assert.equal(wrong.counter, undefined);

  const gap = liveStatus({ info: { runtime: 'agent' }, live: {} }, 9000);
  assert.equal(gap.text, 'In progress');

  const provider = liveStatus({ info: { runtime: 'harness' }, live: { phase: { phase: 'reasoning' } } });
  assert.equal(provider.provider, true);

  assert.equal(agentTimeSeconds(1000, 4000), 3);
  assert.equal(agentTimeSeconds(1000, undefined), null);
  assert.equal(agentTimeSeconds(undefined, 4000), null);
});

test('auto retry is a countdown and never a Retry button', () => {
  const view = liveStatus({
    info: { runtime: 'agent' },
    live: { phase: { phase: 'retry_wait' }, retryAt: 12_000 },
  }, 9_500);
  assert.equal(view.text, 'Rate limited by the agent: retrying in 3s');
  const quiet = liveStatus({
    info: { runtime: 'agent', retry: 'auto' },
    live: { phase: { phase: 'retry_wait' } },
  }, 9_500);
  assert.equal(quiet.text, 'Rate limited by the agent: retrying');
});

test('cards use the class sentences, and quota and credential have no Retry', () => {
  const room = (over) => ({
    id: 'c1',
    messages: [prompt],
    info: { runtime: 'agent', lifecycle: 'failed', waiting: 2, ...over },
    failed: { agentClass: over.agentClass, retry: 'none', agentMessage: over.agentMessage, retryAt: over.retryAt, promptedAt: over.promptedAt, lastUpdateAt: over.lastUpdateAt, userMessagePersisted: over.userMessagePersisted !== false },
  });
  const now = 10_000;
  const quota = honestyCard(room({ agentClass: 'quota_exhausted', agentMessage: 'out' }), now);
  assert.equal(quota.title, 'Agent quota used up');
  assert.equal(quota.retry, false);
  assert.equal(quota.queue, 2);

  const signin = honestyCard(room({ agentClass: 'credential' }), now);
  assert.equal(signin.title, 'Agent sign-in refused');
  assert.equal(signin.body, "This is the agent's sign-in, not your NusaShell login.");
  assert.equal(signin.retry, false);

  const limited = honestyCard(room({ agentClass: 'rate_limited', retryAt: 15_000, agentMessage: 'slow down' }), now);
  assert.equal(limited.title, 'Rate limited by the agent');
  assert.equal(limited.body, 'The agent asked to wait 5s.');
  assert.equal(limited.message, 'slow down');
  assert.equal(limited.retry, true);
  assert.equal(roomBusy(room({ agentClass: 'rate_limited', retryAt: 15_000 })), false);

  const unnamed = honestyCard(room({ agentClass: 'rate_limited', agentMessage: '429 too many' }), now);
  assert.equal(unnamed.body, '429 too many');
  assert.equal(unnamed.message, '');
  assert.equal(unnamed.retry, true);
  assert.equal(JSON.stringify(unnamed).includes('did not say'), false);

  const blank = honestyCard(room({ agentClass: 'rate_limited' }), now);
  assert.equal(blank.body, '');
  assert.equal(blank.retry, true);
  assert.equal(JSON.stringify(blank).includes('did not say'), false);

  const elapsed = honestyCard(room({ agentClass: 'rate_limited', retryAt: 9_000, agentMessage: '429 too many' }), now);
  assert.equal(elapsed.body, '429 too many');
  assert.equal(elapsed.retry, true);

  const after = honestyCard(room({ agentClass: 'rate_limited', lastUpdateAt: 2, retryAt: 15_000, agentMessage: 'slow down' }), now);
  assert.equal(after.body, 'The agent asked to wait 5s.');
  assert.equal(after.retryOff, 'Automatic retry is off. Retry still sends.');
  assert.equal(after.retry, true);

  const started = honestyCard(room({ agentClass: 'process', promptedAt: 1 }), now);
  assert.equal(started.title, 'The agent never answered.');
  assert.equal(honestyCard(room({ agentClass: 'process' }), now).title, 'The agent did not start. Nothing was sent to it.');

  const seen = honestyCard(room({ agentClass: 'unknown', lastUpdateAt: 2, agentMessage: 'boom' }), now);
  assert.equal(seen.title, 'The agent reported an error');
  assert.equal(seen.message, 'boom');
  assert.equal(seen.retry, false);
  assert.equal(seen.retryOff, 'Retry is off, so nothing runs twice.');
  const startedSeen = honestyCard(room({ agentClass: 'process', lastUpdateAt: 2, promptedAt: 1 }), now);
  assert.equal(startedSeen.retry, false);
  assert.equal(startedSeen.retryOff, 'Retry is off, so nothing runs twice.');

  const silent = honestyCard(room({ agentClass: 'unknown', agentMessage: '  ' }), now);
  assert.equal(silent.body, 'The agent gave no words.');
  assert.equal(silent.retry, true);

  assert.equal(honestyCard({ ...room({ agentClass: 'quota_exhausted' }), messages: [prompt, answer] }), null);
  assert.equal(honestyCard({ id: 'c1', messages: [prompt], info: { lifecycle: 'idle', agentClass: 'rate_limited', retry: 'none' }, failed: null }), null);
  assert.equal(honestyCard(room({ agentClass: 'quota_exhausted', userMessagePersisted: false })), null);
});

test('interrupted lifecycle with agentClass shows the honesty card (B-140)', () => {
  const msg = 'Internal error: You\'ve hit your 5-hour limit · resets 6:10am (Asia/Jakarta)';
  // Partial assistant text makes waitingPrompt null — the hold still belongs in the room.
  const interrupted = {
    id: 'c_fox',
    messages: [prompt, { id: 'm2', role: 'assistant', content: 'partial', finishReason: 'interrupted' }],
    info: {
      runtime: 'agent',
      lifecycle: 'interrupted',
      agentClass: 'unknown',
      retry: 'none',
      agentMessage: msg,
    },
    failed: null,
  };
  const card = honestyCard(interrupted);
  assert.equal(card.title, 'The agent reported an error');
  assert.equal(card.message, msg);
  assert.equal(card.retry, true);

  // A 408 terminal that kept the quartet also feeds the card when history already answered.
  const from408 = {
    id: 'c_fox',
    messages: [prompt, { id: 'm2', role: 'assistant', content: 'partial', finishReason: 'interrupted' }],
    info: { runtime: 'agent', lifecycle: 'interrupted' },
    failed: {
      status: 408,
      agentClass: 'unknown',
      retry: 'none',
      agentMessage: msg,
    },
  };
  assert.equal(honestyCard(from408).message, msg);

  // Bare interrupted without a class stays card-less (divider only).
  assert.equal(honestyCard({
    id: 'c1',
    messages: [prompt],
    info: { runtime: 'agent', lifecycle: 'interrupted' },
    failed: null,
  }), null);

  // Failed lifecycle still needs waitingPrompt — answered rooms stay quiet.
  assert.equal(honestyCard({
    id: 'c1',
    messages: [prompt, answer],
    info: { runtime: 'agent', lifecycle: 'failed', agentClass: 'unknown', retry: 'none', agentMessage: 'x' },
    failed: null,
  }), null);
});

test('honesty card clears when the agent hold is gone (B-140)', () => {
  const msg = 'Internal error: You\'ve hit your 5-hour limit · resets 6:10am (Asia/Jakarta)';
  const held = {
    id: 'c_fox',
    messages: [prompt, { id: 'm2', role: 'assistant', content: 'partial', finishReason: 'interrupted' }],
    info: {
      runtime: 'agent',
      lifecycle: 'interrupted',
      agentClass: 'unknown',
      retry: 'none',
      agentMessage: msg,
    },
    failed: null,
  };
  assert.ok(honestyCard(held));
  // ClearAgentHold: next successful turn drops the class from room.info.
  held.info = { runtime: 'agent', lifecycle: 'idle' };
  assert.equal(honestyCard(held), null);
});

test('a failed agent turn after it wrote text shows the incomplete card', () => {
  const answered = { id: 'm2', role: 'assistant', content: 'half an answer' };
  // The stored outcome on a reloaded room: lifecycle failed, the failure
  // record says the turn had already written text.
  const stored = {
    id: 'c_agent',
    messages: [prompt, answered],
    info: {
      runtime: 'agent', lifecycle: 'failed', agentClass: 'quota_exhausted', retry: 'none',
      failure: { status: 402, code: 'quota', message: 'quota', at: '2026-12-07T02:00:00Z', afterText: true },
    },
    failed: null,
  };
  const card = honestyCard(stored);
  assert.ok(card, 'the answered prompt hid the failed-after-text card');
  assert.equal(card.title, 'Agent quota used up');
  assert.equal(card.incomplete, true);
  assert.equal(card.retry, false);
  assert.equal(card.retryOff, '');

  // The same fact arriving on the live turn.failed frame.
  const live = {
    ...stored,
    info: { runtime: 'agent', lifecycle: 'failed' },
    failed: { status: 402, agentClass: 'quota_exhausted', retry: 'none', afterText: true, message: 'quota' },
  };
  const liveCard = honestyCard(live);
  assert.ok(liveCard, 'the live frame did not carry the card');
  assert.equal(liveCard.title, 'Agent quota used up');
  assert.equal(liveCard.incomplete, true);
  assert.equal(liveCard.retry, false);

  // A process-class failure after text names the stop, not "never answered".
  const proc = honestyCard({
    id: 'c_proc',
    messages: [prompt, answered],
    info: { runtime: 'agent', lifecycle: 'failed', agentClass: 'process', retry: 'none', failure: { afterText: true } },
    failed: null,
  });
  assert.equal(proc.title, 'The agent stopped before it finished.');
  assert.equal(proc.incomplete, true);
  assert.equal(proc.retry, false);

  // Regressions: answered without afterText stays quiet; no text yet keeps
  // the retry the class rules give; retry:'auto' stays a countdown.
  assert.equal(honestyCard({
    id: 'c1',
    messages: [prompt, answer],
    info: { runtime: 'agent', lifecycle: 'failed', agentClass: 'quota_exhausted', retry: 'none' },
    failed: null,
  }), null);
  const noText = honestyCard({
    id: 'c2',
    messages: [prompt],
    info: { runtime: 'agent', lifecycle: 'failed', agentClass: 'process', retry: 'none' },
    failed: null,
  });
  assert.ok(noText);
  assert.equal(noText.retry, true);
  assert.equal(noText.incomplete, false);
  assert.equal(honestyCard({
    id: 'c3',
    messages: [prompt],
    info: { runtime: 'agent', lifecycle: 'failed', agentClass: 'process', retry: 'auto', failure: { afterText: true } },
    failed: null,
  }), null);
});

test('the list row uses the lifecycle and the short class, and a blind agent room says Running', () => {
  assert.equal(rowStatus({ turnActive: true, runtime: 'agent' }), 'Running — no live view');
  assert.equal(rowStatus({ turnActive: true, runtime: 'harness' }), 'Working — no live view');
  assert.equal(rowStatus({ turnActive: true, runtime: '' }), '');
  assert.equal(rowStatus({ lifecycle: 'unknown', messageCount: 0 }), '');
  assert.equal(rowStatus({ lifecycle: 'unknown', messageCount: 3 }), 'Status unknown');
  assert.equal(rowStatus({ lifecycle: 'interrupted' }), 'interrupted');
  assert.equal(rowStatus({ lifecycle: 'idle', agentClass: 'process' }), 'idle · agent stopped');
  assert.equal(shortClass({ agentClass: 'rate_limited', retryAt: 20_000 }, 10_000), 'rate limited, retry in 10s');
  assert.equal(shortClass({ agentClass: 'unknown', agentMessage: 'first line\nsecond' }), 'first line');
  assert.equal(rowStatus({ lifecycle: 'failed' }).includes('idle'), false);
  // A failed room says so with or without an agentClass — a harness room
  // reads the same as an agent one.
  assert.equal(rowStatus({ lifecycle: 'failed' }), 'failed');
  assert.equal(rowStatus({ lifecycle: 'failed', agentClass: 'quota_exhausted' }), 'failed · quota used up');
  assert.equal(rowStatus({ lifecycle: 'completed' }), '');
});
