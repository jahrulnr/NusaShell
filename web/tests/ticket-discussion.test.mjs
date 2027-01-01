// The discussion region: comments and history as separate server-paged
// lists off the ticket-detail controller — the toolbar's ‹ Earlier, the
// Comments | History switch, the bounded reply window with "Show earlier",
// the history visible-row guard, and the one-scroll post layout.
import { Element, installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { calls, mockApi, sleep } from './env.mjs';
import { resourceChanged, revalidateResources } from '../lib/freshness.js';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { state } = await import('../lib/store.js');
const { BoardPane } = await import('../components/board.js');

const t0 = Date.now();
const iso = (s) => new Date(t0 + s * 1000).toISOString();

const ticket = (over = {}) => ({
  id: 'tk_1', number: 1, ref: '#1', title: 'Fix the login redirect', kind: 'bug', status: 'in_progress',
  priority: 'high', labels: [], blocked: false, blockedManual: false, blockedReason: '',
  blockedBy: [], blocks: [], archived: false, ownerUnread: false,
  assignee: null, reporter: { kind: 'owner', name: 'owner' }, files: [],
  createdAt: iso(0), updatedAt: iso(1),
  ...over,
});

const cmt = (seq) => ({ id: 'c' + seq, seq, author: { kind: 'owner' }, body: 'comment-' + seq, files: [], createdAt: iso(seq) });
const act = (seq, kind = 'status', to = 'done') => ({
  seq, actor: { kind: 'owner' }, kind, field: kind === 'status' ? 'status' : 'title',
  from: kind === 'status' ? 'todo' : '', to: kind === 'status' ? to : 'x', at: iso(seq),
});
const pg = (total, hasMore, nextCursor) => ({ total, returned: 0, remaining: total, hasMore, nextCursor });

// A detail response: comments arrive oldest-first within the page (the
// server's order), activity newest-first.
const detailDoc = ({ ticket: t = ticket(), comments = [], commentsPage, cpage, activity = [], activityPage, apage, watchers = [] }) => ({
  ticket: t,
  comments,
  commentsPage: commentsPage || cpage || pg(0, false),
  activity,
  activityPage: activityPage || apage || pg(0, false),
  watchers,
});

const LIST_EMPTY = { tickets: [], total: 0, counts: { live: 0, archived: 0, unread: 0, byStatus: {} } };

// seqs lo..hi ascending — one server page of comments.
const commentPage = (lo, hi, total, hasMore, nextCursor) => ({
  comments: Array.from({ length: hi - lo + 1 }, (_, i) => cmt(lo + i)),
  commentsPage: pg(total, hasMore, nextCursor),
});

function mountTicket(threads = []) {
  state.projectThreads = { p1: threads };
  state.actorStatus = {};
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId="p1" open=${{ ref: 1, at: 1 }} />`, host);
  return host;
}

async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}

const unmount = (host) => { render(null, host); host.remove(); };
// detailCalls counts ticket-detail reads only — the commentChange fetch
// hits .../comments/:id, a path the detail prefix would otherwise swallow.
const detailCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/projects/p1/tickets/1') && !c.url.includes('/comments/'));
const commentCalls = () => calls.filter((c) => c.method === 'GET' && c.url.includes('/comments/'));
const rows = (host) => [...host.querySelectorAll('[data-reply-row]')];
const tab = (host, label) => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === label);
const earlierBtn = (host) => [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Earlier') || b.textContent === 'Loading…');
const showEarlierBtn = (host) => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Show earlier');

// The replies section root: the Comments|History switch button sits in the
// header, which is the section's first child — three hops up from it.
const discussionRoot = (host) => tab(host, 'Comments')?.parentElement?.parentElement?.parentElement || null;

test('D1 the toolbar counts the loaded page and every loaded reply renders', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({ ...commentPage(113, 132, 132, true, 113), activity: [act(200, 'created')], apage: pg(1, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the toolbar count', () => host.textContent.includes('Showing 20 of 132'));
  assert.ok(earlierBtn(host), '‹ Earlier is offered while comments have more');
  const rs = rows(host);
  assert.equal(rs.length, 20, 'the whole first page is in the DOM — no windowing yet');
  assert.ok(rs[0].textContent.includes('comment-113'), 'oldest loaded reply first');
  assert.ok(rs.at(-1).textContent.includes('comment-132'), 'newest reply last');
  assert.equal(detailCalls().length, 1, 'open is one read');
  unmount(host);
});

test('D2 ‹ Earlier fetches one older page above the held rows', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': (call) => {
      const q = new URL(call.url, 'http://x').searchParams;
      if (q.has('commentsBefore')) {
        assert.equal(q.get('commentsBefore'), '113', 'the cursor is the first page\'s smallest seq');
        assert.equal(q.get('limit'), '20');
        return detailDoc({ ...commentPage(93, 112, 132, true, 93), activity: [], apage: pg(0, false) });
      }
      return detailDoc({ ...commentPage(113, 132, 132, true, 113), activity: [], apage: pg(0, false) });
    },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the toolbar count', () => host.textContent.includes('Showing 20 of 132'));
  earlierBtn(host).click();
  await until('the older page count', () => host.textContent.includes('Showing 40 of 132'));
  const rs = rows(host);
  assert.equal(rs.length, 40, 'both pages render — 40 is under the window');
  assert.ok(rs[0].textContent.includes('comment-93'), 'the older page sits at the top');
  assert.ok(rs.at(-1).textContent.includes('comment-132'), 'the newest stays last');
  assert.equal(detailCalls().length, 2, 'one read per page');
  unmount(host);
});

test('D3 a failed Earlier keeps the rows and Retry issues one more call', async () => {
  let fail = true;
  mockApi({
    'GET /api/projects/p1/tickets/1': (call) => {
      const q = new URL(call.url, 'http://x').searchParams;
      if (q.has('commentsBefore')) {
        if (fail) return [500, { code: 'boom', detail: 'read failed' }];
        return detailDoc({ ...commentPage(93, 112, 132, false), activity: [], apage: pg(0, false) });
      }
      return detailDoc({ ...commentPage(113, 132, 132, true, 113), activity: [], apage: pg(0, false) });
    },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the toolbar count', () => host.textContent.includes('Showing 20 of 132'));
  earlierBtn(host).click();
  await until('the error text', () => host.textContent.includes('Could not load earlier comments'));
  // The held rows stay: the whole first page still renders.
  let rs = rows(host);
  assert.equal(rs.length, 20, 'a failed page keeps the held rows');
  assert.ok(rs[0].textContent.includes('comment-113'));
  assert.ok(rs.at(-1).textContent.includes('comment-132'));
  const retry = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Retry');
  assert.ok(retry, 'Retry is offered');
  fail = false;
  retry.click();
  await until('the retried page count', () => host.textContent.includes('Showing 40 of 132'));
  rs = rows(host);
  assert.equal(rs.length, 40);
  assert.ok(rs[0].textContent.includes('comment-93'));
  assert.equal(detailCalls().length, 3, 'open + failed page + retry');
  unmount(host);
});

test('D4 History shows updates newest-first; Comments returns', async () => {
  const aNewest = act(30, 'status', 'done');
  const aMid = act(20, 'status', 'in_progress');
  const aOld = act(10, 'status', 'todo');
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({
      ...commentPage(113, 132, 132, false),
      activity: [aNewest, aMid, aOld], apage: pg(3, false),
    }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the comments toolbar', () => host.textContent.includes('Showing 20 of 132'));
  tab(host, 'History').click();
  await until('the history rows', () => host.textContent.includes('changed status'));
  const rs = rows(host);
  assert.equal(rs.length, 3, 'three activity rows, no comment rows');
  assert.ok(rs[0].textContent.includes('Done'), 'newest update first');
  assert.ok(rs[2].textContent.includes('To do'), 'oldest update last');
  assert.equal(host.textContent.includes('comment-132'), false, 'comments are not in the history view');
  tab(host, 'Comments').click();
  await until('the comments back', () => host.textContent.includes('Showing 20 of 132'));
  unmount(host);
});

test('D5 a quiet reload refreshes once and merges the new head', async () => {
  let refreshed = false;
  mockApi({
    'GET /api/projects/p1/tickets/1': (call) => {
      const q = new URL(call.url, 'http://x').searchParams;
      if (q.has('commentsBefore')) return detailDoc({ ...commentPage(93, 112, 133, true, 93), activity: [], apage: pg(0, false) });
      if (refreshed) {
        // The quiet read: the newest twenty of 133 — seq 114..133.
        return detailDoc({ ...commentPage(114, 133, 133, true, 114), activity: [], apage: pg(0, false) });
      }
      return detailDoc({ ...commentPage(113, 132, 132, true, 113), activity: [], apage: pg(0, false) });
    },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the first page count', () => host.textContent.includes('Showing 20 of 132'));
  refreshed = true;
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1' });
  await until('the refreshed count', () => host.textContent.includes('Showing 21 of 133'));
  // The merged list renders whole — 21 is under the window: the oldest
  // held row at the top, the new comment last at the bottom.
  const rs = rows(host);
  assert.equal(rs.length, 21, 'every merged row renders');
  assert.ok(rs[0].textContent.includes('comment-113'), 'the oldest held row is first');
  assert.ok(rs.at(-1).textContent.includes('comment-133'), 'the new comment is last');
  const refresh = detailCalls().at(-1);
  assert.ok(refresh.url.includes('limit=20'), 'the refresh reads one page');
  assert.equal(refresh.url.includes('seen='), false, 'a quiet reload does not re-mark seen');
  assert.equal(refresh.url.includes('commentsBefore') || refresh.url.includes('activityBefore'), false, 'the refresh carries no cursor');
  unmount(host);
});

test('D6 the history guard loads until ten visible rows or the end', async () => {
  const commented = Array.from({ length: 10 }, (_, i) => act(100 + i, 'commented'));
  const updates = Array.from({ length: 10 }, (_, i) => act(50 + i, 'status', i % 2 ? 'done' : 'in_progress'));
  mockApi({
    'GET /api/projects/p1/tickets/1': (call) => {
      const q = new URL(call.url, 'http://x').searchParams;
      if (q.has('activityBefore')) {
        return detailDoc({ comments: [], commentsPage: pg(0, false), activity: [...updates].reverse(), activityPage: pg(20, false) });
      }
      return detailDoc({ comments: [], commentsPage: pg(0, false), activity: commented, activityPage: pg(20, true, 100) });
    },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the empty comments', () => host.textContent.includes('No comments yet.'));
  tab(host, 'History').click();
  await until('a visible update', () => host.textContent.includes('changed status'));
  // Ten comment-kind rows filtered to nothing cost exactly one guard page;
  // the ten visible updates then stop it — no third read.
  assert.equal(detailCalls().length, 2, 'open plus one guard page');
  assert.ok(detailCalls()[1].url.includes('activityBefore=100'), 'the guard resumes at the page cursor');
  await sleep(30);
  assert.equal(detailCalls().length, 2, 'the guard stops at ten visible rows');
  unmount(host);
});

test('D7 an empty ticket offers both empty states', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({}),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the empty comments', () => host.textContent.includes('No comments yet.'));
  tab(host, 'History').click();
  await until('the empty history', () => host.textContent.includes('No updates yet.'));
  assert.equal(detailCalls().length, 1, 'an empty history asks for nothing more');
  unmount(host);
});

test('D8 opening a ticket is exactly one detail read', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({ ...commentPage(1, 3, 3, false), activity: [], apage: pg(0, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the ticket', () => host.textContent.includes('comment-3'));
  await sleep(30);
  assert.equal(detailCalls().length, 1, 'open, prime, and both first pages cost one request');
  const url = detailCalls()[0].url;
  assert.ok(url.includes('seen=1'), 'the open marks the ticket seen');
  assert.ok(url.includes('limit=20'), 'the open asks for one page');
  unmount(host);
});

test('D9 the merged timeline and its pref are gone from web/', () => {
  const root = fileURLToPath(new URL('..', import.meta.url));
  const files = [];
  const walk = (dir) => {
    for (const name of readdirSync(dir)) {
      if (name === 'node_modules') continue;
      const p = join(dir, name);
      if (statSync(p).isDirectory()) walk(p);
      else if (/\.(js|mjs)$/.test(name)) files.push(p);
    }
  };
  walk(root);
  const self = fileURLToPath(import.meta.url);
  for (const f of files) {
    if (f === self) continue; // this file names the removed strings to assert them
    const text = readFileSync(f, 'utf8');
    assert.equal(text.includes('boardHideActivity'), false, f + ' still references boardHideActivity');
    assert.equal(text.includes('Hide activity'), false, f + ' still has the Hide activity control');
  }
});

test('D10 the pane body is one scroll with no nested caps or floors', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({ ...commentPage(1, 3, 3, false), activity: [], apage: pg(0, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the ticket', () => host.textContent.includes('comment-3'));
  const divs = [...host.querySelectorAll('div')];
  const scrollers = divs.filter((d) => (d.className || '').includes('overflow-y-auto'));
  assert.equal(scrollers.length, 1, 'the ticket view has exactly one scroll container');
  assert.ok((scrollers[0].className || '').includes('flex-1'), 'the scroll container fills the pane body');
  assert.equal(divs.some((d) => (d.className || '').includes('max-h-[45%]')), false, 'the 45% cap is gone');
  assert.equal(divs.some((d) => (d.className || '').includes('min-h-[40vh]')), false, 'the 40vh floor is gone');
  unmount(host);
});

test('D11 no stray brace renders after a comment or activity row', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({
      ...commentPage(1, 2, 2, false),
      activity: [act(20, 'status', 'done'), act(10, 'status', 'todo')],
      apage: pg(2, false),
    }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the comments', () => host.textContent.includes('comment-2'));
  let region = discussionRoot(host);
  assert.ok(region, 'the replies section exists');
  assert.equal(region.textContent.includes('}'), false, 'comments view has no stray brace');
  for (const r of rows(host)) assert.equal(r.textContent.includes('}'), false, 'a comment row carries no stray brace');
  tab(host, 'History').click();
  await until('the history rows', () => host.textContent.includes('changed status'));
  region = discussionRoot(host);
  assert.ok(region, 'the history replies section exists');
  assert.equal(region.textContent.includes('}'), false, 'history view has no stray brace');
  for (const r of rows(host)) assert.equal(r.textContent.includes('}'), false, 'an activity row carries no stray brace');
  unmount(host);
});

test('D12 the replies list is inset and each row wrapper carries its spacing', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({
      ...commentPage(1, 3, 3, false),
      activity: [act(30, 'status', 'done'), act(20, 'status', 'in_progress'), act(10, 'status', 'todo')],
      apage: pg(3, false),
    }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the comments', () => host.textContent.includes('comment-3'));
  const list = rows(host)[0]?.parentElement;
  assert.ok(list && (list.className || '').includes('px-3'), 'the replies list container is inset');
  const mounted = rows(host);
  assert.equal(mounted.length, 3, 'three comment rows mounted');
  for (const r of mounted) assert.equal(r.className, 'pb-2', 'a comment reply wrapper spaces 8px below');
  tab(host, 'History').click();
  await until('the history rows', () => host.textContent.includes('changed status'));
  const hlist = rows(host)[0]?.parentElement;
  assert.ok(hlist && (hlist.className || '').includes('px-3'), 'the history list container keeps the inset');
  for (const r of rows(host)) assert.equal(r.className, 'pb-1', 'an activity reply wrapper spaces 4px below');
  unmount(host);
});

test('D13 the reply window renders 60 and Show earlier widens it by 20', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({ ...commentPage(1, 100, 100, false), activity: [], apage: pg(0, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the bounded replies', () => rows(host).length === 60);
  assert.ok(host.textContent.includes('Showing 60 of 100'), 'the toolbar counts rendered rows, not loaded');
  assert.ok(rows(host)[0].textContent.includes('comment-41'), 'the window keeps the newest 60');
  assert.ok(rows(host).at(-1).textContent.includes('comment-100'));
  const more = showEarlierBtn(host);
  assert.ok(more, 'Show earlier renders while loaded rows exceed the window');
  more.click();
  await until('eighty rows', () => rows(host).length === 80);
  assert.ok(host.textContent.includes('Showing 80 of 100'));
  assert.ok(rows(host)[0].textContent.includes('comment-21'), 'the widened window reveals older replies');
  assert.ok(rows(host).at(-1).textContent.includes('comment-100'));
  unmount(host);
});

test('D14 a long description renders in full — no clamp and no Show more', async () => {
  const body = 'x'.repeat(3000);
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({ ticket: ticket({ body }), comments: [], commentsPage: pg(0, false), activity: [], activityPage: pg(0, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the description', () => host.textContent.includes('Description'));
  assert.ok(host.textContent.includes(body.slice(1000, 1100)), 'the middle of the body renders');
  const descLabel = [...host.querySelectorAll('span')].find((s) => s.textContent === 'Description');
  const descRoot = descLabel?.parentElement?.parentElement;
  assert.ok(descRoot, 'the description block exists');
  assert.equal([...descRoot.querySelectorAll('div')].some((d) => (d.className || '').includes('max-h')), false, 'no height clamp class');
  assert.equal([...descRoot.querySelectorAll('button')].some((b) => b.textContent.includes('Show more')), false, 'no Show more toggle');
  unmount(host);
});

test('D15 the empty ticket shows one-line empty states with no min-height block', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({}),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the empty comments', () => host.textContent.includes('No comments yet.'));
  let region = discussionRoot(host);
  assert.ok(region, 'the replies section exists');
  assert.equal([...region.querySelectorAll('div')].some((d) => (d.className || '').includes('min-h')), false, 'no min-height block in the replies section');
  tab(host, 'History').click();
  await until('the empty history', () => host.textContent.includes('No updates yet.'));
  region = discussionRoot(host);
  assert.ok(region, 'the history replies section exists');
  assert.equal([...region.querySelectorAll('div')].some((d) => (d.className || '').includes('min-h')), false, 'no min-height block in the history section');
  unmount(host);
});

test('D16 a long comment clamps behind a fade with a full-width Show more bar', async () => {
  const body = 'y'.repeat(1500);
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({ comments: [{ ...cmt(1), body }], commentsPage: pg(1, false), activity: [], activityPage: pg(0, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the reply row', () => rows(host).length === 1);
  const row = rows(host)[0];
  const wrap = [...row.querySelectorAll('div')].find((d) => (d.className || '').includes('max-h-[11rem]'));
  assert.ok(wrap, 'the clamped text wrapper exists');
  assert.ok([...row.querySelectorAll('div')].some((d) => (d.className || '').includes('from-raised')), 'the fade overlay exists');
  const findBar = (label) => [...row.querySelectorAll('button')].find((b) => b.textContent.includes(label));
  const bar = findBar('Show more');
  assert.ok(bar, 'the Show more bar exists');
  assert.ok((bar.className || '').includes('w-full'), 'the bar is full width');
  assert.equal(bar.getAttribute('aria-expanded'), 'false');
  bar.click();
  await until('the expanded bar', () => findBar('Show less'));
  const open = findBar('Show less');
  assert.equal(open.getAttribute('aria-expanded'), 'true');
  assert.equal((wrap.className || '').includes('max-h-[11rem]'), false, 'the clamp is removed');
  unmount(host);
});

// A resource.changed commentChange patches the loaded row before the quiet
// refresh — the only way an edit on an older loaded page is not stale,
// since refreshHead refetches the newest page alone.

const pagedDetail = () => ({
  first: detailDoc({ ...commentPage(113, 132, 132, true, 113), activity: [], apage: pg(0, false) }),
  older: detailDoc({ ...commentPage(93, 112, 132, true, 93), activity: [], apage: pg(0, false) }),
});

test('D17 a commentChange edit fetches the loaded comment once and patches the older page', async () => {
  const docs = pagedDetail();
  mockApi({
    // The comment read must precede the detail route — its path is a
    // prefix of the comment URL.
    'GET /api/projects/p1/tickets/1/comments/': { ...cmt(100), body: 'edited on page two' },
    'GET /api/projects/p1/tickets/1': (call) => {
      const q = new URL(call.url, 'http://x').searchParams;
      if (q.has('commentsBefore')) return docs.older;
      return docs.first;
    },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the toolbar count', () => host.textContent.includes('Showing 20 of 132'));
  earlierBtn(host).click();
  await until('the older page count', () => host.textContent.includes('Showing 40 of 132'));
  const settled = detailCalls().length;
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1', commentChange: { id: 'c100', deleted: false } });
  await until('the patched body', () => host.textContent.includes('edited on page two'));
  assert.equal(rows(host).length, 40, 'the patch dropped or duplicated a row');
  assert.equal(host.textContent.includes('comment-100'), false, 'the old body still renders');
  assert.equal(commentCalls().length, 1, 'the loaded row fetched its comment once');
  assert.ok(commentCalls()[0].url.endsWith('/comments/c100'), 'the fetch named the changed comment');
  // open + older page + the one quiet refresh — the patch read no page.
  assert.equal(detailCalls().length, settled + 1, 'the change triggered page reads');
  const refresh = detailCalls().at(-1);
  assert.equal(refresh.url.includes('commentsBefore') || refresh.url.includes('activityBefore'), false, 'the refresh stayed on the head page');
  unmount(host);
});

test('D18 a commentChange delete drops the loaded row and keeps the count honest', async () => {
  const docs = pagedDetail();
  mockApi({
    'GET /api/projects/p1/tickets/1': (call) => {
      const q = new URL(call.url, 'http://x').searchParams;
      if (q.has('commentsBefore')) return docs.older;
      return docs.first;
    },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the toolbar count', () => host.textContent.includes('Showing 20 of 132'));
  earlierBtn(host).click();
  await until('the older page count', () => host.textContent.includes('Showing 40 of 132'));
  const settled = detailCalls().length;
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1', commentChange: { id: 'c100', deleted: true } });
  await until('the row count', () => host.textContent.includes('Showing 39 of 132'));
  assert.equal(host.textContent.includes('comment-100'), false, 'the deleted comment still renders');
  assert.equal(rows(host).length, 39);
  assert.equal(detailCalls().length, settled + 1, 'the delete triggered page reads');
  unmount(host);
});

test('D19 a change on a 5000-comment ticket fetches one comment and mounts a bounded window', async () => {
  const seqs = Array.from({ length: 5000 }, (_, i) => cmt(i + 1));
  let comments = seqs;
  mockApi({
    'GET /api/projects/p1/tickets/1/comments/': { ...cmt(5000), body: 'patched at scale' },
    'GET /api/projects/p1/tickets/1': () => detailDoc({ comments, commentsPage: pg(5000, false), activity: [], apage: pg(0, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the bounded window', () => rows(host).length === 60);
  assert.ok(host.textContent.includes('Showing 60 of 5000'), 'the toolbar counts the loaded window');
  const settled = detailCalls().length;
  // The frame means the server already committed: the confirming reads
  // answer the edited body, exactly as they do in production — the head
  // refresh then agrees with the patch instead of reverting it.
  comments = seqs.map((c) => (c.id === 'c5000' ? { ...c, body: 'patched at scale' } : c));
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1', commentChange: { id: 'c5000', deleted: false } });
  await until('the patched row', () => host.textContent.includes('patched at scale'));
  assert.equal(rows(host).length, 60, 'the window stayed bounded after the patch');
  assert.equal(commentCalls().length, 1, 'the loaded row fetched its comment once');
  assert.equal(detailCalls().length, settled + 1, 'the patch read pages it did not need');
  assert.equal(detailCalls().some((c) => c.url.includes('commentsBefore')), false, 'no older page was fetched');
  unmount(host);
});

// ---------- owner comment edit / delete ----------

const editBtn = (row) => [...row.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Edit comment') || null;
const delBtn = (row) => [...row.querySelectorAll('button')].find((b) => b.getAttribute('aria-label') === 'Delete comment') || null;
const editArea = (row) => [...row.querySelectorAll('textarea')].find((a) => a.getAttribute('aria-label') === 'Edit comment') || null;
const btnText = (root, label) => [...root.querySelectorAll('button')].find((b) => b.textContent.trim() === label);
// Typing is a state update: the rerender that binds the new draft into the
// Save/Cancel closures lands on a microtask, so callers await a tick before
// clicking — the same gap a real keystroke-to-click always has.
const type = async (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); await sleep(10); };

// A comment list the detail GET reads and the PATCH/DELETE routes mutate —
// the mock commits like the server, so the quiet refresh agrees with the
// local patch instead of serving the pre-mutation body.
const liveComments = (initial, overrides = {}) => {
  const box = { list: initial };
  return {
    box,
    table: {
      'GET /api/projects/p1/tickets/1': () => detailDoc({ comments: box.list, commentsPage: pg(box.list.length, false), activity: [], apage: pg(0, false) }),
      'PATCH /api/projects/p1/tickets/1/comments/': (call) => {
        const id = call.url.split('/').pop();
        box.list = box.list.map((x) => (x.id === id ? { ...x, body: call.body.body } : x));
        return { id, body: call.body.body };
      },
      'DELETE /api/projects/p1/tickets/1/comments/': (call) => {
        const id = call.url.split('/').pop();
        box.list = box.list.filter((x) => x.id !== id);
        return [204, null];
      },
      'GET /api/projects/p1/tickets': LIST_EMPTY,
      'GET /api/projects/p1/conversations': [],
      ...overrides,
    },
  };
};

test('D20 an owner comment offers Edit and Delete; a thread comment offers neither', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({
      comments: [cmt(1), { ...cmt(2), author: { kind: 'thread', id: 'r1', name: 'Bot' } }],
      commentsPage: pg(2, false), activity: [], apage: pg(0, false),
    }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the replies', () => rows(host).length === 2);
  const [own, thread] = rows(host);
  assert.ok(editBtn(own), 'the owner comment offers Edit');
  assert.ok(delBtn(own), 'the owner comment offers Delete');
  assert.equal(editBtn(thread), null, 'a thread comment hides Edit');
  assert.equal(delBtn(thread), null, 'a thread comment hides Delete');
  unmount(host);
});

test('D21 an archived ticket hides the comment controls', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({
      ticket: ticket({ archived: true }),
      comments: [cmt(1)], commentsPage: pg(1, false), activity: [], apage: pg(0, false),
    }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the reply', () => rows(host).length === 1);
  const row = rows(host)[0];
  assert.ok(row.textContent.includes('comment-1'), 'the comment still renders');
  assert.equal(editBtn(row), null, 'an archived ticket hides Edit');
  assert.equal(delBtn(row), null, 'an archived ticket hides Delete');
  unmount(host);
});

test('D22 Edit opens a prefilled editor with Save and Cancel', async () => {
  const live = liveComments([cmt(1)]);
  mockApi(live.table);
  const host = mountTicket();
  await until('the reply', () => rows(host).length === 1);
  const row = rows(host)[0];
  editBtn(row).click();
  await until('the editor', () => editArea(row));
  const area = editArea(row);
  assert.equal(area.getAttribute('value'), 'comment-1', 'the editor opens on the current body');
  assert.equal(area.getAttribute('aria-label'), 'Edit comment');
  assert.ok(btnText(row, 'Save'), 'Save is offered');
  assert.ok(btnText(row, 'Cancel'), 'Cancel is offered');
  assert.equal(editBtn(row), null, 'the row controls step aside while editing');
  assert.equal(delBtn(row), null);
  unmount(host);
});

test('D23 Save sends the draft, patches the row, and refreshes quietly', async () => {
  const live = liveComments([cmt(1), cmt(2)]);
  const patches = [];
  const orig = live.table['PATCH /api/projects/p1/tickets/1/comments/'];
  live.table['PATCH /api/projects/p1/tickets/1/comments/'] = (call) => { patches.push(call); return orig(call); };
  mockApi(live.table);
  const host = mountTicket();
  await until('the replies', () => rows(host).length === 2);
  const row = rows(host)[0];
  editBtn(row).click();
  await until('the editor', () => editArea(row));
  await type(editArea(row), 'edited body');
  btnText(row, 'Save').click();
  await until('the saved body', () => row.textContent.includes('edited body'));
  assert.equal(patches.length, 1, 'one PATCH');
  assert.equal(patches[0].method, 'PATCH');
  assert.ok(patches[0].url.endsWith('/tickets/1/comments/c1'), 'the comment id is in the path');
  assert.deepEqual(patches[0].body, { body: 'edited body' }, 'the PATCH envelope');
  await until('the quiet refresh', () => detailCalls().length >= 2);
  assert.equal(editArea(row), null, 'the editor closed');
  assert.equal(row.textContent.includes('comment-1'), false, 'the old body is gone');
  unmount(host);
});

test('D24 Cancel closes the editor and sends nothing', async () => {
  const live = liveComments([cmt(1)]);
  const patches = [];
  const orig = live.table['PATCH /api/projects/p1/tickets/1/comments/'];
  live.table['PATCH /api/projects/p1/tickets/1/comments/'] = (call) => { patches.push(call); return orig(call); };
  mockApi(live.table);
  const host = mountTicket();
  await until('the reply', () => rows(host).length === 1);
  const row = rows(host)[0];
  editBtn(row).click();
  await until('the editor', () => editArea(row));
  await type(editArea(row), 'discarded draft');
  btnText(row, 'Cancel').click();
  await until('the editor closed', () => editArea(row) === null);
  assert.equal(row.textContent.includes('comment-1'), true, 'the stored body still renders');
  assert.equal(row.textContent.includes('discarded draft'), false, 'the draft is gone');
  assert.equal(patches.length, 0, 'Cancel sent a PATCH');
  const settled = detailCalls().length;
  await sleep(30);
  assert.equal(detailCalls().length, settled, 'Cancel refreshed anyway');
  unmount(host);
});

test('D25 a refused save keeps the draft and shows the error in the card', async () => {
  const live = liveComments([cmt(1)], {
    'PATCH /api/projects/p1/tickets/1/comments/': [400, { code: 'invalid_argument', detail: 'body is required' }],
  });
  mockApi(live.table);
  const host = mountTicket();
  await until('the reply', () => rows(host).length === 1);
  const row = rows(host)[0];
  editBtn(row).click();
  await until('the editor', () => editArea(row));
  await type(editArea(row), 'still my draft');
  btnText(row, 'Save').click();
  await until('the error', () => row.textContent.includes('body is required'));
  assert.ok(editArea(row), 'the editor stayed open');
  assert.equal(editArea(row).value, 'still my draft', 'the draft survived the failure');
  assert.equal(live.box.list[0].body, 'comment-1', 'the stored body is unchanged');
  unmount(host);
});

test('D26 a second Save while pending sends nothing more', async () => {
  let release;
  const gate = new Promise((r) => { release = r; });
  const patches = [];
  const live = liveComments([cmt(1)], {
    'PATCH /api/projects/p1/tickets/1/comments/': async (call) => {
      patches.push(call);
      await gate;
      const id = call.url.split('/').pop();
      live.box.list = live.box.list.map((x) => (x.id === id ? { ...x, body: call.body.body } : x));
      return { id, body: call.body.body };
    },
  });
  mockApi(live.table);
  const host = mountTicket();
  await until('the reply', () => rows(host).length === 1);
  const row = rows(host)[0];
  editBtn(row).click();
  await until('the editor', () => editArea(row));
  await type(editArea(row), 'once only');
  btnText(row, 'Save').click();
  await until('the pending save', () => patches.length === 1);
  await sleep(10); // let the pending state render before the second click
  const again = btnText(row, 'Save');
  assert.equal(again.getAttribute('disabled') !== null || again.disabled === true, true, 'Save is disabled while pending');
  again.click();
  await sleep(10);
  assert.equal(patches.length, 1, 'the second click sent another PATCH');
  release();
  await until('the saved body', () => row.textContent.includes('once only'));
  unmount(host);
});

test('D27 an emptied body still saves when the comment carries files', async () => {
  const file = { id: 'f1', name: 'evidence.txt', mediaType: 'text/plain', size: 12 };
  const live = liveComments([{ ...cmt(1), body: 'see attached', files: [file] }]);
  const patches = [];
  const orig = live.table['PATCH /api/projects/p1/tickets/1/comments/'];
  live.table['PATCH /api/projects/p1/tickets/1/comments/'] = (call) => { patches.push(call); return orig(call); };
  mockApi(live.table);
  const host = mountTicket();
  await until('the reply', () => rows(host).length === 1);
  const row = rows(host)[0];
  editBtn(row).click();
  await until('the editor', () => editArea(row));
  await type(editArea(row), '');
  btnText(row, 'Save').click();
  await until('the emptied body', () => live.box.list[0].body === '');
  assert.deepEqual(patches[0].body, { body: '' }, 'the empty body went out');
  await until('the file chip', () => row.textContent.includes('evidence.txt'));
  assert.equal(row.textContent.includes('see attached'), false, 'the old body is gone');
  unmount(host);
});

test('D28 Delete asks the exact question, then removes the row and refreshes', async () => {
  const live = liveComments([cmt(1), cmt(2)]);
  const deletes = [];
  const orig = live.table['DELETE /api/projects/p1/tickets/1/comments/'];
  live.table['DELETE /api/projects/p1/tickets/1/comments/'] = (call) => { deletes.push(call); return orig(call); };
  mockApi(live.table);
  const host = mountTicket();
  await until('the replies', () => rows(host).length === 2);
  const row = rows(host)[0];
  delBtn(row).click();
  await until('the confirm', () => state.confirm);
  assert.equal(state.confirm.title, 'Delete comment?');
  assert.equal(state.confirm.body, 'This comment and its attachments will be permanently deleted.');
  assert.equal(state.confirm.confirm, 'Delete');
  assert.equal(state.confirm.danger, true);
  state.confirm.resolve(true);
  await until('one row', () => rows(host).length === 1);
  assert.equal(deletes.length, 1, 'one DELETE');
  assert.equal(deletes[0].method, 'DELETE');
  assert.ok(deletes[0].url.endsWith('/tickets/1/comments/c1'), 'the comment id is in the path');
  assert.ok(rows(host)[0].textContent.includes('comment-2'), 'the other comment stays');
  await until('the quiet refresh', () => detailCalls().length >= 2);
  unmount(host);
});

test('D29 a cancelled delete sends nothing and keeps the row', async () => {
  const live = liveComments([cmt(1)]);
  const deletes = [];
  const orig = live.table['DELETE /api/projects/p1/tickets/1/comments/'];
  live.table['DELETE /api/projects/p1/tickets/1/comments/'] = (call) => { deletes.push(call); return orig(call); };
  mockApi(live.table);
  const host = mountTicket();
  await until('the reply', () => rows(host).length === 1);
  delBtn(rows(host)[0]).click();
  await until('the confirm', () => state.confirm);
  state.confirm.resolve(false);
  await sleep(30);
  assert.equal(deletes.length, 0, 'the cancel still sent a DELETE');
  assert.equal(rows(host).length, 1, 'the row is still there');
  assert.equal(rows(host)[0].textContent.includes('comment-1'), true);
  unmount(host);
});

test('D30 a refused delete keeps the row and shows the error', async () => {
  const live = liveComments([cmt(1)], {
    'DELETE /api/projects/p1/tickets/1/comments/': [500, { code: 'boom', detail: 'delete failed' }],
  });
  mockApi(live.table);
  const host = mountTicket();
  await until('the reply', () => rows(host).length === 1);
  const row = rows(host)[0];
  delBtn(row).click();
  await until('the confirm', () => state.confirm);
  state.confirm.resolve(true);
  await until('the error', () => row.textContent.includes('delete failed'));
  assert.equal(rows(host).length, 1, 'the row stayed');
  assert.ok(row.textContent.includes('comment-1'), 'the comment still renders');
  assert.equal(live.box.list.length, 1, 'the store kept it too');
  unmount(host);
});

test('D31 an in-progress draft survives a resource.changed refresh', async () => {
  let stored = [cmt(1), cmt(2)];
  mockApi({
    'GET /api/projects/p1/tickets/1': () => detailDoc({ comments: stored, commentsPage: pg(stored.length, false), activity: [], apage: pg(0, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the replies', () => rows(host).length === 2);
  const row = rows(host)[0];
  editBtn(row).click();
  await until('the editor', () => editArea(row));
  await type(editArea(row), 'half-typed draft');
  // A remote change refreshes the head page while the editor is open —
  // the row object is replaced but the draft is component state.
  stored = [cmt(1), { ...cmt(2), body: 'remote edit' }];
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1' });
  await until('the remote body', () => host.textContent.includes('remote edit'));
  assert.ok(editArea(row), 'the editor survived the refresh');
  assert.equal(editArea(row).value, 'half-typed draft', 'the draft survived the refresh');
  unmount(host);
});

test('D32 a change for an unloaded comment drops the in-flight older page and fetches nothing', async () => {
  let releaseOlder;
  const gate = new Promise((r) => { releaseOlder = r; });
  let olderCalls = 0;
  const docs = pagedDetail();
  // The page fetched before the change still carries the old body; the
  // refetch after it carries the committed one, like the server would.
  const olderPage = commentPage(93, 112, 132, true, 93);
  const freshOlder = {
    comments: olderPage.comments.map((c) => (c.id === 'c100' ? { ...c, body: 'edited unseen' } : c)),
    commentsPage: olderPage.commentsPage,
  };
  mockApi({
    'GET /api/projects/p1/tickets/1/comments/': { ...cmt(100), body: 'should never be fetched' },
    'GET /api/projects/p1/tickets/1': async (call) => {
      const q = new URL(call.url, 'http://x').searchParams;
      if (q.has('commentsBefore')) {
        olderCalls++;
        if (olderCalls === 1) {
          await gate;
          return docs.older;
        }
        return detailDoc({ ...freshOlder, activity: [], apage: pg(0, false) });
      }
      return docs.first;
    },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the toolbar count', () => host.textContent.includes('Showing 20 of 132'));
  earlierBtn(host).click();
  await until('the older read started', () => olderCalls === 1);
  // The change names a comment only the in-flight page can carry — it is
  // not loaded, so the frame invalidates the page read and fetches nothing.
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1', commentChange: { id: 'c100', deleted: false } });
  // The notice batches for 250 ms before the pane applies it; the quiet
  // refresh is the third detail read (open, the gated older page, then it).
  await until('the quiet refresh', () => detailCalls().length >= 3);
  releaseOlder();
  await sleep(30);
  assert.equal(commentCalls().length, 0, 'an unloaded id fetched its comment');
  assert.equal(rows(host).length, 20, 'the stale page appended anyway');
  assert.equal(host.textContent.includes('comment-100'), false, 'the stale row rendered');
  assert.ok(earlierBtn(host), 'Earlier is still offered');
  earlierBtn(host).click();
  await until('the fresh older page', () => host.textContent.includes('Showing 40 of 132'));
  assert.ok(rows(host).some((r) => r.textContent.includes('edited unseen')), 'the fresh page carried the change');
  unmount(host);
});

test('D33 a failed comment fetch keeps the row and announces the refresh error', async () => {
  state.toasts = [];
  mockApi({
    'GET /api/projects/p1/tickets/1/comments/': [500, { code: 'boom', detail: 'comment read failed' }],
    'GET /api/projects/p1/tickets/1': detailDoc({ comments: [cmt(1), cmt(2)], commentsPage: pg(2, false), activity: [], apage: pg(0, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the replies', () => rows(host).length === 2);
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1', commentChange: { id: 'c1', deleted: false } });
  await until('the error toast', () => state.toasts.some((t) => t.kind === 'error' && /Could not refresh the ticket/.test(t.message || '')));
  assert.ok(rows(host).some((r) => r.textContent.includes('comment-1')), 'the row kept its body');
  assert.equal(rows(host).length, 2, 'no row was dropped');
  unmount(host);
});

test('D34 a delete during a pending comment fetch keeps the row gone', async () => {
  let releaseComment;
  const gate = new Promise((r) => { releaseComment = r; });
  let stored = [cmt(1)];
  mockApi({
    'GET /api/projects/p1/tickets/1/comments/': () => gate,
    'GET /api/projects/p1/tickets/1': () => detailDoc({ comments: stored, commentsPage: pg(stored.length, false), activity: [], apage: pg(0, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the reply', () => rows(host).length === 1);
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1', commentChange: { id: 'c1', deleted: false } });
  await until('the comment read', () => commentCalls().length === 1);
  // The delete commits while the edit's fetch is still in flight.
  stored = [];
  resourceChanged({ kind: 'ticket', projectId: 'p1', id: 'tk_1', commentChange: { id: 'c1', deleted: true } });
  await until('the row gone', () => rows(host).length === 0);
  releaseComment({ ...cmt(1), body: 'too late' });
  await sleep(30);
  assert.equal(rows(host).length, 0, 'the late fetch resurrected the row');
  assert.equal(host.textContent.includes('too late'), false, 'the stale body rendered');
  unmount(host);
});

test('D35 a ticket opens at its top, and only the owner\'s own reply moves to the end', async () => {
  const real = Object.getOwnPropertyDescriptor(Element.prototype, 'scrollHeight');
  Object.defineProperty(Element.prototype, 'scrollHeight', { configurable: true, get() { return 1000; } });
  let last = 3;
  mockApi({
    'POST /api/projects/p1/tickets/1/comments': () => { last += 1; return {}; },
    'GET /api/projects/p1/tickets/1': () => detailDoc({ ...commentPage(1, last, last, false), activity: [], apage: pg(0, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  try {
    await until('the ticket', () => host.textContent.includes('comment-3'));
    const scroller = [...host.querySelectorAll('div')].find((d) => (d.className || '').includes('overflow-y-auto'));
    assert.equal(scroller.scrollTop || 0, 0, 'the post is what the owner sees first');

    await type(host.querySelector('textarea[aria-label="Comment"]'), 'mine');
    tab(host, 'Send').click();
    await until('the new reply', () => host.textContent.includes('comment-4'));
    await until('the view at the new reply', () => scroller.scrollTop === 1000);
  } finally {
    unmount(host);
    Object.defineProperty(Element.prototype, 'scrollHeight', real);
  }
});

// ---------- removed-room actors (#542) ----------

// threadActor builds the wire's actor view; `removed` is the server's
// tri-state — true/false are definitive answers, null omits the field
// (a lookup the server could not decide).
const threadActor = (id, name, removed = false) => {
  const a = { kind: 'thread', id, name };
  if (removed !== null) a.removed = removed === true;
  return a;
};
const threadComment = (seq, id, name, removed, body) => ({ ...cmt(seq), body: body || cmt(seq).body, author: threadActor(id, name, removed) });
const threadActivity = (seq, id, name, removed) => ({ ...act(seq, 'status', 'done'), actor: threadActor(id, name, removed) });

test('D36 a removed room\'s author reads "sample - room removed" with no link and no @@', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({
      comments: [threadComment(1, 'c_gone', '@sample', true)],
      cpage: pg(1, false),
      activity: [], apage: pg(0, false),
    }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the removed author', () => host.textContent.includes('sample - room removed'));
  const rs = rows(host);
  assert.equal(rs.length, 1);
  assert.equal(rs[0].textContent.includes('@@'), false, 'no doubled @');
  assert.equal(rs[0].textContent.includes('@sample'), false, 'the stored @name is not shown raw');
  assert.equal(rs[0].querySelector('a[href^="#/c/"]'), null, 'a removed room carries no link');
  unmount(host);
});

test('D37 a live room missing from the loaded thread page keeps its stored @name and link', async () => {
  // threads is empty — the room exists but sits past the first page; the
  // wire sent no removed flag, so nothing may call it removed.
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({
      comments: [threadComment(1, 'c_live', '@sample')],
      cpage: pg(1, false),
      activity: [], apage: pg(0, false),
    }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the stored author name', () => rows(host).length === 1 && rows(host)[0].textContent.includes('@sample'));
  const rs = rows(host);
  assert.equal(rs[0].textContent.includes('room removed'), false, 'an unlisted live room is not removed');
  const link = rs[0].querySelector('a[href="#/c/c_live"]');
  assert.ok(link, 'the live room keeps its link');
  assert.equal(link.textContent, '@sample');
  unmount(host);
});

test('D38 a live listed room shows its current label; a removed namesake stays marked', async () => {
  // c_old stored "@sample" and is gone; c_new took the same label, and
  // c_third was renamed since its comment — its row must follow the live
  // label, not the stored snapshot.
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({
      comments: [
        threadComment(1, 'c_old', '@sample', true),
        threadComment(2, 'c_new', '@sample'),
        threadComment(3, 'c_third', '@oldtag'),
      ],
      cpage: pg(3, false),
      activity: [], apage: pg(0, false),
    }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket([
    { id: 'c_new', label: 'sample', title: 'Sample room' },
    { id: 'c_third', label: 'newtag', title: 'Third room' },
  ]);
  await until('the removed author', () => host.textContent.includes('sample - room removed') && rows(host).length === 3);
  const rs = rows(host);
  assert.ok(rs[0].textContent.includes('sample - room removed'), 'the removed room, oldest comment first');
  assert.equal(rs[0].querySelector('a[href^="#/c/"]'), null, 'no link for the removed room');
  assert.ok(rs[1].textContent.includes('@sample'), 'the live room shows its @label');
  assert.equal(rs[1].textContent.includes('room removed'), false);
  assert.ok(rs[1].querySelector('a[href="#/c/c_new"]'), 'the live room links by its own id');
  assert.ok(rs[2].textContent.includes('@newtag'), 'a renamed room shows its current label, not the stored one');
  assert.equal(rs[2].textContent.includes('@oldtag'), false);
  unmount(host);
});

test('D39 activity actors follow the same removed and stored-name rules', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({
      comments: [],
      cpage: pg(0, false),
      activity: [
        threadActivity(3, 'c_gone', '@sample', true),
        threadActivity(2, 'c_live', '@sample'),
        act(1, 'created'),
      ],
      apage: pg(3, false),
    }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the empty comments', () => host.textContent.includes('No comments yet.'));
  tab(host, 'History').click();
  await until('the activity rows', () => rows(host).length === 3);
  const rs = rows(host);
  assert.ok(rs[0].textContent.includes('sample - room removed'), 'removed actor marked, newest first');
  assert.equal(rs[0].textContent.includes('@@'), false);
  assert.ok(rs[1].textContent.includes('@sample'), 'unlisted live actor keeps stored name');
  assert.equal(rs[1].textContent.includes('room removed'), false);
  assert.ok(rs[2].textContent.includes('You'), 'the owner still reads You');
  unmount(host);
});

// Two loaded comment pages — head seqs 20..39, older seqs 1..19 — so a
// test can prove a fix reaches rows a head-only refetch never touches.
const olderPage = (make) => detailDoc({
  comments: Array.from({ length: 19 }, (_, i) => make(i + 1)),
  cpage: pg(39, false),
  activity: [], apage: pg(0, false),
});
const headPage = () => detailDoc({ ...commentPage(20, 39, 39, true, 20), activity: [], apage: pg(0, false) });

test('D40 a conversation deleted notice revalidates the loaded older author through actor-status', async () => {
  const deadAuthor = threadActor('c_x', '@sample');
  mockApi({
    'GET /api/projects/p1/tickets/1': (call) => {
      const q = new URL(call.url, 'http://x').searchParams;
      if (q.has('commentsBefore')) {
        return olderPage((seq) => (seq === 5 ? { ...cmt(5), body: 'dead-note', author: deadAuthor } : cmt(seq)));
      }
      return headPage();
    },
    'POST /api/projects/p1/tickets/actor-status': { removed: { c_x: true } },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the first page', () => host.textContent.includes('Showing 20 of 39'));
  earlierBtn(host).click();
  await until('both pages', () => rows(host).length === 39);
  const deadRow = () => rows(host).find((r) => r.textContent.includes('dead-note'));
  assert.ok(deadRow()?.textContent.includes('@sample'), 'the stored name before the notice');
  assert.ok(deadRow().querySelector('a[href="#/c/c_x"]'), 'the link before the notice');
  await type(host.querySelector('textarea[aria-label="Comment"]'), 'unsent draft');
  const reads = detailCalls().length;
  resourceChanged({ kind: 'conversation', id: 'c_x', deleted: true });
  await until('the removed author', () => deadRow()?.textContent.includes('sample - room removed'));
  // The notice re-asked only the actor id it names — one batched call.
  const probes = calls.filter((c) => c.method === 'POST' && c.url.includes('/tickets/actor-status'));
  assert.equal(probes.length, 1, 'one actor-status call for the notice');
  assert.deepEqual(probes[0].body, { ids: ['c_x'] }, 'only the affected loaded actor id');
  assert.equal(detailCalls().length, reads, 'the notice refetches no ticket page');
  assert.equal(rows(host).length, 39, 'loaded pages stay');
  assert.equal(deadRow().querySelector('a[href^="#/c/"]'), null, 'the dead link is gone');
  assert.equal(host.querySelector('textarea[aria-label="Comment"]').value, 'unsent draft', 'the draft stays');
  // A change naming a room no loaded row authors asks nothing.
  resourceChanged({ kind: 'conversation', id: 'c_unrelated' });
  await sleep(400);
  assert.equal(calls.filter((c) => c.method === 'POST' && c.url.includes('/tickets/actor-status')).length, 1, 'an unrelated room probes nothing');
  unmount(host);
});

test('D41 a reconnect revalidates every loaded actor through actor-status', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': (call) => {
      const q = new URL(call.url, 'http://x').searchParams;
      if (q.has('commentsBefore')) {
        return olderPage((seq) => {
          if (seq === 3) return { ...cmt(3), body: 'dead-note', author: threadActor('c_dead', '@sample') };
          if (seq === 2) return { ...cmt(2), body: 'err-note', author: threadActor('c_err', '@flaky') };
          if (seq === 1) return { ...cmt(1), body: 'live-note', author: threadActor('c_live', '@steady') };
          return cmt(seq);
        });
      }
      return headPage();
    },
    // c_dead is gone, c_live is stored, c_err's lookup failed — the
    // contract leaves failed ids absent, so its row keeps the old answer.
    'POST /api/projects/p1/tickets/actor-status': { removed: { c_dead: true, c_live: false } },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the first page', () => host.textContent.includes('Showing 20 of 39'));
  earlierBtn(host).click();
  await until('both pages', () => rows(host).length === 39);
  const rowFor = (text) => rows(host).find((r) => r.textContent.includes(text));
  assert.ok(rowFor('dead-note').textContent.includes('@sample'), 'stored name before reconcile');
  await type(host.querySelector('textarea[aria-label="Comment"]'), 'keep me');
  const reads = detailCalls().length;
  const olderReads = calls.filter((c) => c.method === 'GET' && c.url.includes('commentsBefore=')).length;
  revalidateResources();
  await until('the dead author marked', () => rowFor('dead-note')?.textContent.includes('sample - room removed'));
  const probes = calls.filter((c) => c.method === 'POST' && c.url.includes('/tickets/actor-status'));
  assert.equal(probes.length, 1, 'one batched call covers every loaded actor');
  assert.deepEqual(new Set(probes[0].body.ids), new Set(['c_dead', 'c_err', 'c_live']), 'every loaded thread actor id, deduplicated');
  assert.ok(rowFor('err-note').textContent.includes('@flaky'), 'a failed lookup keeps the stored name');
  assert.equal(rowFor('err-note').textContent.includes('room removed'), false, 'unknown is not removed');
  assert.ok(rowFor('live-note').textContent.includes('@steady'), 'a confirmed-live room keeps its stored @name');
  // The reconnect's own freshness re-reads the head page once; no loaded
  // older page is fetched again — the actor-status answer patched the row.
  assert.equal(detailCalls().length, reads + 1, 'only the head page re-reads');
  assert.equal(calls.filter((c) => c.method === 'GET' && c.url.includes('commentsBefore=')).length, olderReads, 'no older page is refetched');
  assert.equal(rows(host).length, 39, 'loaded pages stay');
  assert.equal(host.querySelector('textarea[aria-label="Comment"]').value, 'keep me', 'the draft stays');
  unmount(host);
});

test('D42 a re-created room\'s actor-status false clears the wire\'s removed flag', async () => {
  // The wire said removed at read time; a later conversation change (the
  // room was deleted and re-created under the same id) revalidates and the
  // authoritative false wins — the row is live again, link included.
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({
      comments: [threadComment(1, 'c_x', '@sample', true)],
      cpage: pg(1, false),
      activity: [], apage: pg(0, false),
    }),
    'POST /api/projects/p1/tickets/actor-status': { removed: { c_x: false } },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the removed author', () => rows(host)[0]?.textContent.includes('sample - room removed'));
  assert.equal(rows(host)[0].querySelector('a[href^="#/c/"]'), null, 'no link while removed');
  resourceChanged({ kind: 'conversation', id: 'c_x' });
  await until('the live author again', () => {
    const r = rows(host)[0];
    return r?.textContent.includes('@sample') && !!r.querySelector('a[href="#/c/c_x"]');
  });
  assert.equal(rows(host)[0].textContent.includes('room removed'), false);
  unmount(host);
});

test('D43 a failed actor-status read keeps the previous answer', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({
      comments: [threadComment(1, 'c_x', '@sample', true)],
      cpage: pg(1, false),
      activity: [], apage: pg(0, false),
    }),
    'POST /api/projects/p1/tickets/actor-status': [500, { code: 'boom', detail: 'store down' }],
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the removed author', () => rows(host)[0]?.textContent.includes('sample - room removed'));
  resourceChanged({ kind: 'conversation', id: 'c_x', deleted: true });
  await until('the probe answered', () => calls.some((c) => c.method === 'POST' && c.url.includes('/tickets/actor-status')));
  await sleep(50);
  assert.ok(rows(host)[0].textContent.includes('sample - room removed'), 'a failed read decides nothing — the wire flag stands');
  assert.equal(rows(host)[0].querySelector('a[href^="#/c/"]'), null);
  unmount(host);
});

// mountOpenTicket renders the pane with the ticket already open and does
// not touch state.actorStatus — the reopen tests need the map to survive
// the close, exactly as it does in the app.
function mountOpenTicket(at = 1, props = {}) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId="p1" open=${{ ref: 1, at }} ${props} />`, host);
  return host;
}

test('D44 a reopen shows the wire\'s fresh removed flag over a cached "live" answer', async () => {
  // First open: the room is stored, so the read caches "not removed".
  // The pane closes, the room is deleted unseen, and the reopen's read —
  // not a probe — must show "room removed" at once.
  let reads = 0;
  mockApi({
    'GET /api/projects/p1/tickets/1': () => {
      reads++;
      return detailDoc({
        comments: [threadComment(1, 'c_x', '@sample', reads > 1)],
        cpage: pg(1, false),
        activity: [], apage: pg(0, false),
      });
    },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  state.actorStatus = {};
  const host1 = mountOpenTicket(1);
  await until('the live author', () => rows(host1)[0]?.textContent.includes('@sample'));
  assert.equal(state.actorStatus.c_x, false, 'the first read cached "not removed"');
  unmount(host1); // the pane closes — the cached answer survives
  const host2 = mountOpenTicket(2);
  await until('the removed author on reopen', () => rows(host2)[0]?.textContent.includes('sample - room removed'));
  const r = rows(host2)[0];
  assert.equal(r.textContent.includes('@@'), false);
  assert.equal(r.querySelector('a[href^="#/c/"]'), null, 'no link for the removed room');
  assert.equal(calls.filter((c) => c.method === 'POST' && c.url.includes('actor-status')).length, 0, 'the wire told the truth — no probe ran');
  unmount(host2);
});

test('D45 a reopen clears a cached "removed" when the fresh wire says the room lives', async () => {
  // Mirror of D44: the room was gone at first read, re-created while the
  // pane was closed, and the reopen's wire answers removed:false — the
  // row is live again immediately, link included.
  let reads = 0;
  mockApi({
    'GET /api/projects/p1/tickets/1': () => {
      reads++;
      return detailDoc({
        comments: [threadComment(1, 'c_x', '@sample', reads === 1)],
        cpage: pg(1, false),
        activity: [], apage: pg(0, false),
      });
    },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  state.actorStatus = {};
  const host1 = mountOpenTicket(1);
  await until('the removed author', () => rows(host1)[0]?.textContent.includes('sample - room removed'));
  assert.equal(state.actorStatus.c_x, true, 'the first read cached "removed"');
  unmount(host1);
  const host2 = mountOpenTicket(2);
  await until('the live author on reopen', () => {
    const r = rows(host2)[0];
    return r?.textContent.includes('@sample') && !!r.querySelector('a[href="#/c/c_x"]');
  });
  assert.equal(rows(host2)[0].textContent.includes('room removed'), false);
  assert.equal(calls.filter((c) => c.method === 'POST' && c.url.includes('actor-status')).length, 0, 'no probe ran');
  unmount(host2);
});

test('D46 a hidden board pane probes nothing and reconciles the moment it shows', async () => {
  let gone = false;
  mockApi({
    'GET /api/projects/p1/tickets/1': () => detailDoc({
      comments: [threadComment(1, 'c_x', '@sample', gone)],
      cpage: pg(1, false),
      activity: [], apage: pg(0, false),
    }),
    'POST /api/projects/p1/tickets/actor-status': { removed: { c_x: true } },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  state.actorStatus = {};
  const probes = () => calls.filter((c) => c.method === 'POST' && c.url.includes('actor-status'));
  // active=false is the board tab covered by another side-pane tab: the
  // controller stays alive but nothing may probe.
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${BoardPane} projectId="p1" open=${{ ref: 1, at: 1 }} active=${false} />`, host);
  await until('the ticket loaded while hidden', () => rows(host).length === 1);
  gone = true; // the room is deleted while the pane is covered
  resourceChanged({ kind: 'conversation', id: 'c_x', deleted: true });
  revalidateResources();
  await sleep(400);
  assert.equal(probes().length, 0, 'a hidden pane fires no probes');
  // The board tab shows: the pane reconciles every loaded actor at once.
  render(html`<${BoardPane} projectId="p1" open=${{ ref: 1, at: 1 }} active=${true} />`, host);
  await until('the reconcile probe', () => probes().length === 1);
  assert.deepEqual(probes()[0].body, { ids: ['c_x'] }, 'the reconcile asks the loaded actor');
  await until('the removed author', () => rows(host)[0]?.textContent.includes('sample - room removed'));
  unmount(host);
});

test('D47 a hidden window probes nothing; the wake pass reconciles on return', async () => {
  // gone flips when the room is deleted during the hidden stretch — every
  // read after it carries the wire's removed flag, as the server would.
  let gone = false;
  mockApi({
    'GET /api/projects/p1/tickets/1': () => detailDoc({
      comments: [threadComment(1, 'c_x', '@sample', gone)],
      cpage: pg(1, false),
      activity: [], apage: pg(0, false),
    }),
    'POST /api/projects/p1/tickets/actor-status': { removed: { c_x: true } },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  state.actorStatus = {};
  const probes = () => calls.filter((c) => c.method === 'POST' && c.url.includes('actor-status'));
  const host = mountOpenTicket(1);
  await until('the ticket loaded', () => rows(host).length === 1);
  document.hidden = true;
  try {
    gone = true; // the room is deleted while the window is hidden
    resourceChanged({ kind: 'conversation', id: 'c_x', deleted: true });
    revalidateResources();
    await sleep(400);
    assert.equal(probes().length, 0, 'a hidden window fires no probes');
    document.hidden = false;
    revalidateResources(); // the wake pass the app fires on becoming visible
    await until('the wake reconcile', () => probes().length === 1);
    await until('the removed author', () => rows(host)[0]?.textContent.includes('sample - room removed'));
  } finally {
    document.hidden = false;
    unmount(host);
  }
});

test('D48 a reopen whose wire omits removed keeps the cached "removed" — an undecided lookup says nothing', async () => {
  // First read: the room is gone, removed:true caches. The pane closes;
  // on reopen the server's probe fails, so the wire carries no flag at
  // all — neither true nor false. The known removal must stand: absent
  // is not "live".
  let reads = 0;
  mockApi({
    'GET /api/projects/p1/tickets/1': () => {
      reads++;
      return detailDoc({
        comments: [threadComment(1, 'c_x', '@sample', reads === 1 ? true : null)],
        cpage: pg(1, false),
        activity: [], apage: pg(0, false),
      });
    },
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  state.projectThreads = { p1: [] };
  state.actorStatus = {};
  const host1 = mountOpenTicket(1);
  await until('the removed author', () => rows(host1)[0]?.textContent.includes('sample - room removed'));
  assert.equal(state.actorStatus.c_x, true, 'the first read cached "removed"');
  unmount(host1);
  const host2 = mountOpenTicket(2);
  await until('the row renders', () => rows(host2).length === 1);
  await sleep(50);
  const r = rows(host2)[0];
  assert.ok(r.textContent.includes('sample - room removed'), 'the undecided wire did not clear the known removal');
  assert.equal(r.querySelector('a[href^="#/c/"]'), null, 'still no link while removed stands');
  assert.equal(state.actorStatus.c_x, true, 'the absent flag wrote nothing');
  unmount(host2);
});
