// roomAvatar is presentation only: the allocator's animal names its room, numbered
// or not, and any other label falls back to a letter of the title.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { roomAvatar } from '../lib/thread-avatar.js';

test('the label picks the animal, numbered or not; a label it does not name shows its title letter', () => {
  assert.equal(roomAvatar({ label: 'tiger', title: 'Parser fix' }), '🐯');
  assert.equal(roomAvatar({ label: 'cat-12', title: 'Parser fix' }), '🐱');
  assert.equal(roomAvatar({ label: 'galaxy', title: '  delta notes ' }), 'D');
});

test('without a title the label answers, and with neither it is a question mark', () => {
  assert.equal(roomAvatar({ label: 'galaxy' }), 'G');
  assert.equal(roomAvatar({}), '?');
});
