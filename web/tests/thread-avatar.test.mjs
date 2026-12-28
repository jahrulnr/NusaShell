// roomAvatar is presentation only: the allocator's animal names its room,
// numbered or not, and any other label falls back to a letter of the title.
// The answer is structured — an icon name for the renderer, or a letter —
// and never an emoji.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { GROUPS, roomAvatar } from '../lib/thread-avatar.js';
import { AVATAR_ICON_NAMES } from '../components/avatar-icons.js';

test('the label picks the icon, numbered or not; a label it does not name shows its title letter', () => {
  assert.deepEqual(roomAvatar({ label: 'tiger', title: 'Parser fix' }), { kind: 'icon', name: 'cat' });
  assert.deepEqual(roomAvatar({ label: 'cat-12', title: 'Parser fix' }), { kind: 'icon', name: 'cat' });
  assert.deepEqual(roomAvatar({ label: 'owl', title: 'Parser fix' }), { kind: 'icon', name: 'owl' });
  assert.deepEqual(roomAvatar({ label: 'galaxy', title: '  delta notes ' }), { kind: 'letter', text: 'D' });
});

test('without a title the label answers, and with neither it is a question mark', () => {
  assert.deepEqual(roomAvatar({ label: 'galaxy' }), { kind: 'letter', text: 'G' });
  assert.deepEqual(roomAvatar({}), { kind: 'letter', text: '?' });
});

test('every group renders an icon the icon data holds, and no animal name sits in two groups', () => {
  assert.ok(GROUPS.length > 40, 'groups parsed');
  const seen = new Set();
  for (const [icon, names] of GROUPS) {
    assert.ok(AVATAR_ICON_NAMES.has(icon), `group icon "${icon}" is missing from avatar-icons.js`);
    for (const name of names.split(' ')) {
      assert.ok(!seen.has(name), `animal "${name}" sits in two groups`);
      seen.add(name);
    }
  }
});

// The drift guard between the allocator's families and the avatar's groups:
// the Go source is read as text, its families extracted, and every family
// must map to exactly one icon. JS may know animal names the allocator does
// not emit yet — the guard only owes every Go name an icon.
test('the Go animal families each map to one icon, and every Go name is in GROUPS', () => {
  const src = readFileSync(new URL('../../infrastructure/domain/valueobject/roomlabel.go', import.meta.url), 'utf8');
  const region = src.split('var animalFamilies')[1].split('var labelNumberSuffix')[0];
  const families = [...region.matchAll(/\{([^}]+)\}/g)].map((m) =>
    [...m[1].matchAll(/"([a-z]+)"/g)].map((n) => n[1]));
  assert.ok(families.length > 50, 'families extracted');
  const goNames = [];
  for (const fam of families) {
    const icons = new Set(fam.map((name) => {
      const avatar = roomAvatar({ label: name });
      assert.equal(avatar.kind, 'icon', `family name ${name} fell back to a letter`);
      return avatar.name;
    }));
    assert.equal(icons.size, 1, `family ${fam.join('/')} maps to one icon, got ${[...icons].join(',')}`);
    goNames.push(...fam);
  }
  const jsNames = GROUPS.flatMap(([, names]) => names.split(' '));
  for (const name of goNames) {
    assert.ok(jsNames.includes(name), `Go animal "${name}" is missing from GROUPS`);
  }
});

test('thread-avatar.js carries no emoji', () => {
  const src = readFileSync(new URL('../lib/thread-avatar.js', import.meta.url), 'utf8');
  assert.equal(/[\u{1F000}-\u{1FAFF}\u{2600}-\u{27BF}\u{FE0F}]/u.test(src), false, 'emoji found in thread-avatar.js');
});

// A role label names what NusaShell opened the room for; its letter is the
// title's own part after the role prefix, so a column of automation runs and
// channel chats reads as their names rather than as a column of "A"s.
test('a role label takes its letter from the title part after the role prefix', () => {
  assert.deepEqual(roomAvatar({ label: 'automation-daily', title: 'Automation · Daily report' }), { kind: 'letter', text: 'D' });
  assert.deepEqual(roomAvatar({ label: 'automation', title: 'Automation · Standup' }), { kind: 'letter', text: 'S' });
  assert.deepEqual(roomAvatar({ label: 'whatsapp-budi', title: 'WhatsApp · Budi' }), { kind: 'letter', text: 'B' });
  assert.deepEqual(roomAvatar({ label: 'telegram-ana', title: 'Telegram · Ana' }), { kind: 'letter', text: 'A' });
  assert.deepEqual(roomAvatar({ label: 'skill-builder-release', title: 'Skill build · Convert tables' }), { kind: 'letter', text: 'C' });
  assert.deepEqual(roomAvatar({ label: 'skill-review-alpha', title: 'Skill review — Alpha · 2 Jan 15:04' }), { kind: 'letter', text: 'A' });
  assert.deepEqual(roomAvatar({ label: 'skill-triage', title: 'Skill triage · 2 Jan 15:04' }), { kind: 'letter', text: '2' });
});

// A role label with no title part to read falls back the way any other label
// does, and a label that only looks like a role is untouched.
test('a role label without a title part falls back to the title, and other labels ignore the rule', () => {
  assert.deepEqual(roomAvatar({ label: 'automation-daily', title: 'Daily' }), { kind: 'letter', text: 'D' });
  assert.deepEqual(roomAvatar({ label: 'automation-daily' }), { kind: 'letter', text: 'A' });
  assert.deepEqual(roomAvatar({ label: 'galaxy', title: 'Notes · 2026' }), { kind: 'letter', text: 'N' });
  assert.deepEqual(roomAvatar({ label: 'skillful', title: 'Skillful · Notes' }), { kind: 'letter', text: 'S' });
});
