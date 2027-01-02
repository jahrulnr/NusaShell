// A thread's kept view: what is restored into a room, what is saved, and
// that a draft typed before the view arrived is never overwritten.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, Ev, installDOM } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { emit, state } from '../lib/store.js';
import { room } from '../lib/chat.js';
import { applyView, loadView, startViews, viewOf } from '../lib/views.js';
import { askInline, dismissAsk, openAsks } from '../lib/turn.js';

installDOM();
startViews();

test('a view keeps only what another page could send', () => {
  const r = room('c_keep');
  r.draft = 'see @a.go please';
  r.refs = [{ start: 4, end: 9, label: '@a.go', kind: 'file', value: 'a.go' }, { start: 0, end: 3, label: 'xyz' }];
  r.quotes = [{ key: 'q1', text: 'a line', reply: 'why?', from: null }];
  r.files = [
    { key: 'f1', status: 'ready', id: 'up_1', name: 'a.png', size: 3, mediaType: 'image/png', preview: 'blob:x' },
    { key: 'f2', status: 'uploading', name: 'b.png' },
    { key: 'f3', status: 'ready', pickId: 'pk_1', marker: 1, comment: 'this', screenshot: true, kind: 'element', label: '<a>', name: '[1] <a>' },
  ];
  r.pane = 'files';
  r.paneLast = 'terminal';
  r.browserUrl = 'https://example.com/';
  assert.deepEqual(viewOf(r), {
    draft: 'see @a.go please',
    refs: [{ start: 4, end: 9, label: '@a.go', kind: 'file', value: 'a.go' }],
    quotes: [{ key: 'q1', text: 'a line', reply: 'why?', from: null }],
    files: [
      { key: 'f1', id: 'up_1', name: 'a.png', size: 3, mediaType: 'image/png' },
      { key: 'f3', pickId: 'pk_1', marker: 1, comment: 'this', screenshot: true, kind: 'element', label: '<a>', name: '[1] <a>' },
    ],
    pane: 'files',
    lastPane: 'terminal',
    browserUrl: 'https://example.com/',
  });
});

test('a kept view fills an untouched room, and what the owner did here wins', () => {
  const doc = { draft: 'half a thought', quotes: [{ key: 'q', text: 'x', reply: '' }], files: [
    { key: 'f', id: 'up_2', name: 'n' },
    { key: 'p', pickId: 'pk_1', marker: 1, comment: '', screenshot: { id: 'up_9', name: 'shot.png' }, kind: 'element', label: '<a>', name: '[1] <a>' },
  ], pane: 'terminal', lastPane: 'files' };
  const empty = room('c_fill');
  applyView(empty, doc);
  assert.equal(empty.draft, 'half a thought');
  assert.equal(empty.caret, 'half a thought'.length);
  assert.equal(empty.files[0].status, 'ready');
  assert.equal(empty.files[0].preview, '/api/uploads/up_2', 'a restored upload previews through its endpoint');
  assert.equal(empty.files[1].preview, undefined, 'a pick entry is not given a file preview');
  assert.equal(empty.pane, 'terminal');
  assert.equal(empty.paneLast, 'files');

  const typed = room('c_typed');
  typed.draft = 'mine';
  typed.pane = null; // closed on purpose
  applyView(typed, doc);
  assert.equal(typed.draft, 'mine');
  assert.deepEqual(typed.quotes, []);
  assert.equal(typed.pane, null);

  const phone = room('c_phone');
  applyView(phone, doc, false);
  assert.equal(phone.pane, undefined, 'a narrow screen does not reopen the pane over the transcript');
  assert.equal(viewOf(phone).pane, 'terminal', 'but keeps it for the wide screen that left it open');
  phone.pane = null;
  assert.equal(viewOf(phone).pane, undefined, 'closing it on purpose forgets it');
});

// The view document never stores a preview url — a blob would not survive
// a reload anyway — so applyView rebuilds it from the upload id. That is
// what makes Edit → save view → reload hand the chips their thumbnails
// back.
test('a saved view round-trips upload previews without persisting urls', () => {
  const r = room('c_rt');
  r.draft = 'x';
  r.files = [{ key: 'f1', status: 'ready', id: 'up_1', name: 'a.png', size: 3, mediaType: 'image/png', preview: '/api/uploads/up_1' }];
  const doc = viewOf(r);
  assert.equal(doc.files[0].preview, undefined, 'the kept document carries no preview url');
  const back = room('c_rt2');
  applyView(back, doc);
  assert.equal(back.files[0].preview, '/api/uploads/up_1', 'the restored chip previews by upload id again');
});

test('changes are saved after a pause, and only once the kept view was read', async () => {
  let release;
  mockApi({
    'GET /api/conversations/c_save/view': () => new Promise((ok) => { release = () => ok({ view: { document: { draft: 'kept' }, updatedAt: 1 } }); }),
    'PUT /api/conversations/c_save/view': (req) => ({ view: { document: req.body.document, updatedAt: 2 } }),
  });
  const r = room('c_save');
  const loading = loadView(r);
  emit();
  await sleep(800);
  assert.equal(calls.filter((c) => c.method === 'PUT').length, 0, 'nothing is saved before the kept view arrives');
  release();
  await loading;
  assert.equal(r.draft, 'kept');
  emit();
  await sleep(800);
  assert.equal(calls.filter((c) => c.method === 'PUT').length, 0, 'an unchanged view is not written back');

  r.draft = 'kept, and more';
  emit();
  await sleep(100);
  r.draft = 'kept, and more words';
  emit();
  await sleep(900);
  const puts = calls.filter((c) => c.method === 'PUT');
  assert.equal(puts.length, 1, 'a burst of typing is one save');
  assert.deepEqual(puts[0].body, { document: { draft: 'kept, and more words' } });

  r.draft = '';
  emit();
  await sleep(900);
  assert.deepEqual(calls.filter((c) => c.method === 'PUT').at(-1).body, { document: {} }, 'a sent draft clears the kept one');
  assert.ok(state.rooms.c_save.view.ready);
});

// A dismissed closed question is part of the kept view: the id list is what
// another page — or another device — needs to keep it dismissed.
const closedAsk = (id) => ({
  kind: 'elicitation', status: 'expired', action: '', by: '',
  request: { id, mode: 'question', message: `Question ${id}`, answerType: 'single_select' },
});

test('a view keeps the dismissed question ids, and only when there are some', () => {
  const r = room('c_asks');
  dismissAsk(r, 'eli_1');
  dismissAsk(r, 'eli_2');
  dismissAsk(r, 'eli_1'); // dismissing twice keeps one entry, at the newest end
  assert.deepEqual(viewOf(r).dismissedAsks, ['eli_2', 'eli_1']);
  const none = room('c_noasks');
  assert.equal('dismissedAsks' in viewOf(none), false, 'a room with none has no such key');
});

test('a kept view restores the dismissal into a fresh room', () => {
  const seg = closedAsk('eli_rt');
  const old = room('c_oldasks');
  old.live = { segments: [seg] };
  dismissAsk(old, 'eli_rt');
  const doc = viewOf(old);

  const fresh = room('c_freshasks');
  fresh.live = { segments: [closedAsk('eli_rt')] };
  applyView(fresh, doc);
  assert.deepEqual(fresh.dismissedAsks, ['eli_rt']);
  assert.equal(askInline(fresh, fresh.live.segments[0]), true);
  assert.deepEqual(openAsks(fresh), [], 'the ask stays out of the dock');
});

test('applyView merges kept and own dismissed ids and ignores bad shapes', () => {
  const r = room('c_mergeasks');
  r.dismissedAsks = ['b', 'c'];
  applyView(r, { dismissedAsks: ['a', 'b', '', 7, null] });
  assert.deepEqual(r.dismissedAsks, ['a', 'b', 'c'], 'kept first, own after, deduped, non-strings dropped');

  const bad = room('c_baddoc');
  bad.dismissedAsks = ['x'];
  applyView(bad, { dismissedAsks: 'not-an-array' });
  assert.deepEqual(bad.dismissedAsks, ['x'], 'a non-array is ignored without throwing');
  applyView(bad, { dismissedAsks: [1, {}, 'y'] });
  assert.deepEqual(bad.dismissedAsks, ['y', 'x'], 'only non-empty strings are kept');
});

test('a dismissal is saved to the kept view', async () => {
  mockApi({
    'GET /api/conversations/c_asksave/view': () => ({ view: { document: {}, updatedAt: 1 } }),
    'PUT /api/conversations/c_asksave/view': (req) => ({ view: { document: req.body.document, updatedAt: 2 } }),
  });
  const r = room('c_asksave');
  await loadView(r);
  dismissAsk(r, 'eli_save_1');
  emit();
  await sleep(900);
  const puts = calls.filter((c) => c.method === 'PUT');
  assert.equal(puts.length, 1, 'one PUT carries the dismissal');
  assert.deepEqual(puts[0].body, { document: { dismissedAsks: ['eli_save_1'] } });
});

// A keystroke repaints the composer and ticks no store, so nothing would run
// sync: the composer schedules the save itself (views.keepView).
test('a composer keystroke saves the draft and its refs without a store tick', async () => {
  mockApi({
    'GET /api/commands': { data: [] },
    'GET /api/references': { items: [] },
    'PUT /api/conversations/c_keysave/view': (req) => ({ view: { document: req.body.document, updatedAt: 2 } }),
  });
  const r = room('c_keysave');
  r.id = 'c_keysave';
  r.view = { ready: true, sent: '{}', timer: 0 };
  r.draft = 'ke ./a.go';
  r.refs = [{ kind: 'file', id: '/w/a.go', label: './a.go', start: 3, end: 9 }];
  r.execSessions = { status: 'ready', items: [], error: '', stopping: {}, stopErrors: {} };
  const { html, render } = await import('/vendor/preact/htm-preact.mjs');
  const { Composer } = await import('../components/composer.js');
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Composer} room=${r} />`, host);
  try {
    await sleep(50);
    assert.equal(calls.filter((c) => c.method === 'PUT').length, 0, 'rendering the composer saved something');
    const el = host.querySelector('textarea[aria-label="Message"]');
    assert.ok(el, 'the message field did not render');
    el.value = 'ke ./a.go!';
    el.setSelectionRange(9, 9);
    el.dispatchEvent(new Ev('input', { bubbles: true }));
    // No emit() here: the composer alone put the save on the clock.
    assert.ok(r.view.timer, 'the keystroke did not schedule a save');
    assert.equal(calls.filter((c) => c.method === 'PUT').length, 0, 'the save went out before its delay');
    await sleep(900);
    const puts = calls.filter((c) => c.method === 'PUT');
    assert.equal(puts.length, 1, 'the keystroke saved nothing');
    assert.deepEqual(puts[0].body, { document: { draft: 'ke ./a.go!', refs: [r.refs[0]] } });
    assert.equal('lostRefs' in puts[0].body.document, false, 'in-page lost selections reached the view document');
  } finally {
    render(null, host);
    host.remove();
  }
});
