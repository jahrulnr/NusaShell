import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  referenceTrigger, reconcileReferences, liveReferences, referencesForSend,
  referencesFromStored, referencesToDraft, referenceLabel, slug, insertReference,
  fileCandidate,
} from '../lib/references.js';

test('the trigger is the @ or / word the caret sits in', () => {
  assert.deepEqual(referenceTrigger('see @pro', 8), { start: 4, end: 8, prefix: '@', query: 'pro' });
  assert.deepEqual(referenceTrigger('run /he', 7), { start: 4, end: 7, prefix: '/', query: 'he' });
  // The rest of the word after the caret is part of the replaced span.
  assert.equal(referenceTrigger('see @project', 7).end, 12);
  assert.equal(referenceTrigger('mail a@b', 8), null);
  assert.equal(referenceTrigger('plain', 5), null);
});

test('a selection moves with text typed before it and goes when it is touched', () => {
  const ref = { kind: 'file', label: './a.go', start: 4, end: 10 };
  const before = 'see ./a.go now';
  assert.deepEqual(reconcileReferences(before, 'so see ./a.go now', [ref], 0, 0), [{ ...ref, start: 7, end: 13 }]);
  assert.deepEqual(reconcileReferences(before, 'see ./b.go now', [ref], 6, 7), []);
  // An edit that does not match the reported range is found by diffing.
  assert.deepEqual(reconcileReferences(before, 'ok see ./a.go now', [ref], 10, 10), [{ ...ref, start: 7, end: 13 }]);
  // With no range at all the whole text counts as replaced.
  assert.deepEqual(reconcileReferences(before, 'ok see ./a.go now', [ref]), []);
});

test('selections that no longer match the draft are dropped', () => {
  const refs = [{ label: '@x', start: 0, end: 2 }, { label: '@y', start: 3, end: 5 }];
  assert.deepEqual(liveReferences('@x @z', refs).map((r) => r.label), ['@x']);
  assert.deepEqual(liveReferences('', undefined), []);
});

test('sending converts to byte offsets of the trimmed text', () => {
  const text = '  héllo @p';
  const refs = [{ kind: 'project', id: 'p1', label: '@p', start: 8, end: 10 }];
  const sent = referencesForSend(text, refs);
  // "héllo " is 7 bytes: é takes two.
  assert.deepEqual(sent, [{ kind: 'project', id: 'p1', label: '@p', start: 7, end: 9 }]);
});

test('stored byte offsets come back to editor offsets, and bad ones are dropped', () => {
  const text = 'héllo @p';
  assert.deepEqual(referencesFromStored(text, [{ label: '@p', start: 7, end: 9 }]), [{ label: '@p', start: 6, end: 8 }]);
  // An offset inside a multi-byte character, or one that points at other text.
  assert.deepEqual(referencesFromStored(text, [{ label: '@p', start: 2, end: 4 }]), []);
  assert.deepEqual(referencesFromStored(text, [{ label: '@q', start: 7, end: 9 }]), []);
  assert.deepEqual(referencesFromStored(text, null), []);
  assert.deepEqual(referencesToDraft(text, [{ label: '@p', start: 7, end: 9 }], 10), [{ label: '@p', start: 16, end: 18 }]);
});

test('file and folder labels spell their workspace path', () => {
  assert.equal(referenceLabel({ kind: 'file', detail: 'src/a.go' }, '@'), './src/a.go');
  assert.equal(referenceLabel({ kind: 'folder', detail: '/abs/dir' }, '@'), '/abs/dir');
  assert.equal(referenceLabel({ kind: 'project', name: 'web' }, '@'), '@web');
  assert.equal(slug('  My Project  '), 'my-project');
});

test('a memory or automation is labelled kind:name, with no sigil', () => {
  assert.equal(referenceLabel({ kind: 'memory', name: 'deploy-notes' }, '/'), 'memory:deploy-notes');
  assert.equal(referenceLabel({ kind: 'automation', name: 'nightly-deploy' }, '/'), 'automation:nightly-deploy');
  // The "/" prefix a skill or MCP row keeps does not leak into the new kinds.
  assert.equal(referenceLabel({ kind: 'skill', name: 'review' }, '/'), '/review');
  assert.equal(referenceLabel({ kind: 'mcp', name: 'github' }, '/'), '/github');
});

test('a dropped memory becomes a reference chip with no url', () => {
  const next = insertReference('', 0, { kind: 'memory', id: 'm_1', name: 'deploy-notes' });
  assert.equal(next.text, 'memory:deploy-notes');
  assert.deepEqual(next.refs, [{ kind: 'memory', id: 'm_1', label: 'memory:deploy-notes', start: 0, end: 19 }]);
});

test('a dropped selection gets the spaces its neighbours need, and no more', () => {
  const thread = { kind: 'conversation', id: 'c_1', name: 'otter' };
  // An empty draft: the label alone.
  assert.deepEqual(insertReference('', 0, thread), { text: '@otter', refs: [{ kind: 'conversation', id: 'c_1', label: '@otter', start: 0, end: 6 }] });
  // At the start, with text after: a space after only.
  assert.equal(insertReference('hello', 0, thread).text, '@otter hello');
  // Mid-word: a space on both sides.
  assert.equal(insertReference('helloworld', 5, thread).text, 'hello @otter world');
  // After a trailing space: no second space.
  assert.equal(insertReference('hello ', 6, thread).text, 'hello @otter');
  // At the end of a word: a space before only.
  assert.equal(insertReference('hello', 5, thread).text, 'hello @otter');
  // A point past the end lands at the end.
  assert.equal(insertReference('hi', 99, thread).text, 'hi @otter');
});

test('the returned selection points at its label, for a thread and for a file', () => {
  const t = insertReference('see it', 3, { kind: 'conversation', id: 'c_1', name: 'otter' });
  const [thread] = t.refs;
  assert.equal(t.text.slice(thread.start, thread.end), thread.label);
  assert.equal(thread.label, '@otter');
  const f = insertReference('see', 3, { kind: 'file', id: '/w/a/src/app.js', name: 'app.js', detail: 'src/app.js' });
  assert.equal(f.text, 'see ./src/app.js');
  const [file] = f.refs;
  assert.equal(f.text.slice(file.start, file.end), './src/app.js');
});

test('an older selection after the drop moves by what was inserted; one the drop lands in is dropped', () => {
  const older = [{ kind: 'file', id: '/w/a/notes.md', label: './notes.md', start: 5, end: 15 }];
  const text = 'read ./notes.md now';
  // Inserted before it: it moves by the whole inserted run, spaces included.
  const before = insertReference(text, 0, { kind: 'conversation', id: 'c_1', name: 'otter' }, older);
  assert.equal(before.text, '@otter read ./notes.md now');
  assert.deepEqual(before.refs.map((r) => [r.label, r.start, r.end]), [['@otter', 0, 6], ['./notes.md', 12, 22]]);
  assert.equal(before.text.slice(12, 22), './notes.md');
  // Inserted after it: it keeps its place, and the new label follows it.
  const after = insertReference(text, text.length, { kind: 'conversation', id: 'c_1', name: 'otter' }, older);
  assert.deepEqual(after.refs.map((r) => [r.label, r.start]), [['./notes.md', 5], ['@otter', 20]]);
  assert.equal(after.text.slice(20, 26), '@otter');
  // Inserted inside it: the split selection no longer names anything, so it goes.
  const inside = insertReference(text, 8, { kind: 'conversation', id: 'c_1', name: 'otter' }, older);
  assert.deepEqual(inside.refs.map((r) => r.label), ['@otter']);
});

test('fileCandidate details a path against its holding root on either separator', () => {
  assert.equal(fileCandidate({ list: ['C:\\work'] }, 'file', { name: 'a.txt', path: 'C:\\work\\src\\a.txt' }).detail, 'src\\a.txt');
  assert.equal(fileCandidate({ list: ['/'] }, 'file', { name: 'x', path: '/etc/x' }).detail, 'etc/x');
  assert.equal(fileCandidate({ list: ['/work'] }, 'file', { name: 'a', path: '/work/a' }).detail, 'a');
});
