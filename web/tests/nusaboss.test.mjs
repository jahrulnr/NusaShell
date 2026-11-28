// NusaBoss: system events are drawn from their typed record, the quiet
// all-clear is never a message, and the sidebar line leads with what needs
// the owner.
import './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { historyItems, isPrompt, isQuietReply, newTurn, applyFrame, turnEnds } from '../lib/turn.js';
import { bossLine } from '../components/sidebar.js';
import { intervalLabel } from '../components/boss.js';

const event = { key: 'disk.data', source: 'disk', severity: 'urgent', title: 'Disk full' };

test('an event line becomes an event item carrying its record, not a prompt', () => {
  const m = { id: 'm1', role: 'user', userType: 'event', event, content: 'detail', inputId: 'm1' };
  assert.equal(isPrompt(m), false);
  const [it] = historyItems([m]);
  assert.equal(it.kind, 'event');
  assert.deepEqual(it.event, event);
});

test('an event-typed line without its record falls back to a note', () => {
  const [it] = historyItems([{ id: 'm1', role: 'user', userType: 'event', content: 'x' }]);
  assert.equal(it.kind, 'note');
});

test('a steered event frame keeps its record on the live segment', () => {
  const t = newTurn('t1');
  applyFrame(t, { type: 'turn.steer', payload: { text: 'detail', inputId: 'm1', final: true, userType: 'event', event } });
  const seg = t.segments.at(-1);
  assert.equal(seg.userType, 'event');
  assert.deepEqual(seg.event, event);
});

test('the quiet reply is recognised and not offered for copy', () => {
  assert.equal(isQuietReply('  HEARTBEAT_OK\n'), true);
  assert.equal(isQuietReply('HEARTBEAT_OK — but disk is low'), false);
  const ends = turnEnds([{ kind: 'event' }, { kind: 'text', text: 'HEARTBEAT_OK' }]);
  assert.equal(ends.size, 0);
});

test('the sidebar line puts an urgent incident before work and schedule', () => {
  const boss = { incidents: [{ severity: 'urgent' }], heartbeat: { on: true, interval: '30m0s' } };
  assert.deepEqual(bossLine(boss, null), { tone: 'bad', text: '1 urgent incident' });
  assert.equal(bossLine({ incidents: [], heartbeat: { on: false } }, null).text, 'Heartbeat off');
  const next = new Date(Date.now() + 10 * 60_000).toISOString();
  assert.match(bossLine({ incidents: [], heartbeat: { on: true, nextAt: next } }, null).text, /^Next check /);
});

test('the interval label reads like a person wrote it', () => {
  assert.equal(intervalLabel('30m0s'), '30m');
  assert.equal(intervalLabel('1h0m0s'), '1h');
  assert.equal(intervalLabel('1h30m0s'), '1h 30m');
});
