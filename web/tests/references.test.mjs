import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  referenceTrigger, reconcileReferences, liveReferences, referencesForSend,
  referencesFromStored, referencesToDraft, referenceLabel, slug, insertReference,
  fileCandidate, relinkReferences, editReferences, withoutReference, referenceText,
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
  // An edit with no range at all is found the same way: the whole draft is
  // not what changed, so a prefix typed in front keeps the selection.
  assert.deepEqual(reconcileReferences(before, 'ok see ./a.go now', [ref]), [{ ...ref, start: 7, end: 13 }]);
});

test('a missing range keeps a selection after the edit', () => {
  const ref = { kind: 'conversation', id: 'c_1', label: 'X', start: 3, end: 4 };
  assert.deepEqual(reconcileReferences('ke X', 'ke X!', [ref], undefined, undefined), [ref]);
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

// A reference a keystroke broke is not gone: the draft still names it, and
// the next whole reading of its label gives the selection back.
const TAB = { kind: 'browser_tab', id: 't1', label: 'Claude Duet - Claude', url: 'https://a.test/' };
const tabDrop = () => insertReference('ke ', 3, TAB);
const dropped = tabDrop().refs[0];

test('a broken label comes back when its last letter is typed again', () => {
  const text = 'ke Claude Duet - Claude';
  // deleteContentBackward at the end: the label no longer reads whole.
  const cut = editReferences(text, 'ke Claude Duet - Claud', [dropped], [], 23, 23, 'deleteContentBackward');
  assert.deepEqual(cut.refs, [], 'a broken label kept a selection');
  assert.deepEqual(cut.lost, [dropped], 'the broken selection was forgotten');
  // The letter typed back names the tab whole: the selection returns with it.
  const back = editReferences('ke Claude Duet - Claud', text, cut.refs, cut.lost, 22, 22, 'insertText');
  assert.deepEqual(back.refs, [dropped]);
  assert.deepEqual(back.lost, []);
  assert.equal(back.refs[0].start, 3);
  assert.equal(back.refs[0].end, 23);
});

test('a label deleted in one edit comes back with the text an undo restores', () => {
  const text = 'ke Claude Duet - Claude';
  const cut = editReferences(text, 'ke ', [dropped], [], 3, 23, 'deleteContentBackward');
  assert.deepEqual(cut.refs, []);
  assert.deepEqual(cut.lost, [dropped]);
  // One edit puts the exact text back, the way the browser's undo does.
  const back = editReferences('ke ', text, cut.refs, cut.lost, 3, 3, 'insertText');
  assert.deepEqual(back.refs, [dropped]);
  assert.deepEqual(back.lost, []);
});

test('a label glued into a longer word does not link back', () => {
  const cut = editReferences('ke Claude Duet - Claude', 'ke ', [dropped], [], 3, 23, 'deleteContentBackward');
  // Typed as one run — a paste, a completion — the letters after the label
  // make it a different word.
  const typed = editReferences('ke ', 'ke Claude Duet - Claudette', cut.refs, cut.lost, 3, 3, 'insertText');
  assert.deepEqual(typed.refs, [], 'a glued label was linked as a selection');
  assert.deepEqual(typed.lost, [dropped]);
  assert.deepEqual(relinkReferences('ke Claude Duet - Claudette', [], [dropped]), { refs: [], lost: [dropped] });
  // Letters in front glue it too.
  assert.deepEqual(relinkReferences('xClaude Duet - Claude', [], [dropped]).refs, []);
});

test('a lost folder inside a longer path does not link back', () => {
  const folder = { kind: 'folder', id: '/w/src', label: './src', start: 3, end: 8 };
  assert.deepEqual(relinkReferences('./src/app.js', [], [folder]).refs, [], 'a path prefix was linked as a folder');
  const both = './src/app.js and ./src';
  const at = both.indexOf('./src', 1);
  assert.deepEqual(relinkReferences(both, [], [folder]).refs, [{ ...folder, start: at, end: at + 5 }]);
});

test('two selections with the same label each take one free occurrence', () => {
  const text = 'see ./a.go and ./a.go';
  const refs = [
    { kind: 'file', id: '/w/a.go', label: './a.go', start: 4, end: 10 },
    { kind: 'file', id: '/w/a.go', label: './a.go', start: 15, end: 21 },
  ];
  // One letter of the first breaks it: the second only moves past the edit.
  const cut = editReferences(text, 'see ./a.g and ./a.go', refs, [], 9, 10, 'deleteContentBackward');
  assert.deepEqual(cut.refs, [{ ...refs[1], start: 14, end: 20 }], 'the untouched selection moved wrong');
  assert.deepEqual(cut.lost, [refs[0]], 'the broken selection is not lost — the other one still holds its place');
  // Retyping the letter gives the lost one its own occurrence, never the
  // one the other selection holds.
  const back = editReferences('see ./a.g and ./a.go', text, cut.refs, cut.lost, 9, 9, 'insertText');
  assert.deepEqual(back.refs, refs);
  assert.deepEqual(back.lost, []);
  const spans = back.refs.map((r) => [r.start, r.end]);
  assert.ok(spans.every(([s], i) => i === 0 || spans[i - 1][1] <= s), `selections overlap: ${JSON.stringify(spans)}`);
});

test('withoutReference takes the label and the one space that set it apart', () => {
  const ref = { label: 'LABEL', start: 3, end: 8 };
  assert.deepEqual(withoutReference('ke LABEL . kita', ref), { text: 'ke . kita', from: 3, to: 9 });
  assert.deepEqual(withoutReference('LABEL ya', { label: 'LABEL', start: 0, end: 5 }), { text: 'ya', from: 0, to: 6 });
  assert.deepEqual(withoutReference('ke LABEL', ref), { text: 'ke', from: 2, to: 8 });
});

test('a selection written into plain text names the thing by itself', () => {
  // A page keeps both its title and its address: the reader is a thread that
  // will not have the tab strip in front of it.
  assert.equal(referenceText({ kind: 'browser_tab', label: 'a [b] c', url: 'https://x.test/p(1)' }), '[a \\[b\\] c](https://x.test/p%281%29)');
  assert.equal(referenceText({ kind: 'browser_tab', label: 'Alpha' }), 'Alpha', 'a tab with no address is its title');
  assert.equal(referenceText({ kind: 'file', id: '/w/a b.md', name: 'a b.md', detail: 'a b.md' }), '`/w/a b.md`');
  assert.equal(referenceText({ kind: 'folder', id: '/w/sub', name: 'sub', detail: 'sub' }), '`/w/sub`');
  assert.equal(referenceText({ kind: 'ticket', id: 'tk_1', name: '#12', detail: 'Fix it' }), '#12');
  assert.equal(referenceText({ kind: 'conversation', id: 'c_1', name: 'otter', detail: '' }), '@otter');
  assert.equal(referenceText({ kind: 'conversation', id: 'c_1', name: '', detail: '' }), '', 'a thread with no name names nothing');
  assert.equal(referenceText({ kind: 'project', id: 'p_1', name: '', detail: '' }), '');
  // Every other kind keeps the "/" label the menu writes.
  assert.equal(referenceText({ kind: 'skill', id: '/s/review', name: 'review', detail: 'Reviews code' }), '/review');
  assert.equal(referenceText({ kind: 'memory', id: 'm_1', name: 'deploy-notes' }), 'memory:deploy-notes');
});
