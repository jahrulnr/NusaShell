// roomAvatar is presentation only: the allocator's animal names its room, numbered
// or not, and any other label falls back to a letter of the title.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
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

// The drift guard between the allocator's families and the avatar's glyphs:
// the Go source is read as text, its families extracted, and every family
// must map to exactly one glyph while the two name sets stay equal.
test('the Go animal families match GROUPS one glyph per family, same names', () => {
  const src = readFileSync(new URL('../../infrastructure/domain/valueobject/roomlabel.go', import.meta.url), 'utf8');
  const region = src.split('var animalFamilies')[1].split('var labelNumberSuffix')[0];
  const families = [...region.matchAll(/\{([^}]+)\}/g)].map((m) =>
    [...m[1].matchAll(/"([a-z]+)"/g)].map((n) => n[1]));
  assert.ok(families.length > 50, 'families extracted');
  const goNames = [];
  for (const fam of families) {
    const glyphs = new Set(fam.map((name) => roomAvatar({ label: name })));
    assert.equal(glyphs.size, 1, `family ${fam.join('/')} maps to one glyph, got ${[...glyphs].join(',')}`);
    goNames.push(...fam);
  }
  const jsSrc = readFileSync(new URL('../lib/thread-avatar.js', import.meta.url), 'utf8');
  const jsNames = [...jsSrc.matchAll(/\['[^']+', '([^']+)'\]/g)].flatMap((m) => m[1].split(' '));
  assert.deepEqual(new Set(goNames), new Set(jsNames), 'Go and JS animal name sets differ');
});
