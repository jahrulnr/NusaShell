// The discussion region: comments and history as separate windowed,
// server-paged lists off the ticket-detail controller — the toolbar's
// ‹ Earlier, the Comments | History switch, the history visible-row
// guard, and the removed merged timeline.
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { calls, mockApi, sleep } from './env.mjs';
import { boardChanged } from '../lib/board.js';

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

function mountTicket() {
  state.projectThreads = { p1: [] };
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
const detailCalls = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/projects/p1/tickets/1'));
const rows = (host) => [...host.querySelectorAll('[data-windowed-row]')];
const tab = (host, label) => [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === label);
const earlierBtn = (host) => [...host.querySelectorAll('button')].find((b) => b.textContent.includes('Earlier') || b.textContent === 'Loading…');

// The DOM shim has no layout: the windowed list measures a zero viewport
// and mounts only the overscan around scrollTop 0. Tests move the scroll
// position by hand — the same onScroll path a real scroll takes.
const listEl = (host) => host.querySelector('.windowed-list');
const scrollList = async (host, top) => {
  const el = listEl(host);
  el.scrollTop = top;
  el.dispatchEvent(new Ev('scroll', { bubbles: true }));
  await sleep(10);
};
const scrollEnd = (host) => scrollList(host, 1e9);
const scrollStart = (host) => scrollList(host, 0);

test('D1 the toolbar counts the loaded page and ‹ Earlier pages backward', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({ ...commentPage(113, 132, 132, true, 113), activity: [act(200, 'created')], apage: pg(1, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the toolbar count', () => host.textContent.includes('Showing 20 of 132'));
  assert.ok(earlierBtn(host), '‹ Earlier is offered while comments have more');
  // The window mounts the oldest rows first; scrolling to the end mounts
  // the newest — the last mounted row is the newest comment.
  await scrollEnd(host);
  await until('the newest row mounted', () => rows(host).at(-1)?.textContent.includes('comment-132'));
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
  // At the top the window mounts the oldest loaded rows — the older page
  // sits above the first page's rows.
  await scrollStart(host);
  await until('the oldest row', () => rows(host)[0]?.textContent.includes('comment-93'));
  await scrollEnd(host);
  await until('the newest row', () => rows(host).at(-1)?.textContent.includes('comment-132'));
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
  // The held rows stay: both ends of the first page still mount.
  await scrollStart(host);
  await until('the oldest held row', () => rows(host)[0]?.textContent.includes('comment-113'));
  await scrollEnd(host);
  await until('the newest held row', () => rows(host).at(-1)?.textContent.includes('comment-132'));
  const retry = [...host.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Retry');
  assert.ok(retry, 'Retry is offered');
  fail = false;
  retry.click();
  await until('the retried page count', () => host.textContent.includes('Showing 40 of 132'));
  await scrollStart(host);
  await until('the retried oldest row', () => rows(host)[0]?.textContent.includes('comment-93'));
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
  boardChanged({ projectId: 'p1', ticketId: 'tk_1' });
  await until('the refreshed count', () => host.textContent.includes('Showing 21 of 133'));
  // Both ends of the merged list mount at their scroll positions: the
  // oldest held row at the top, the new comment last at the bottom.
  await scrollStart(host);
  await until('the oldest held row', () => rows(host)[0]?.textContent.includes('comment-113'));
  await scrollEnd(host);
  await until('the new comment', () => rows(host).at(-1)?.textContent.includes('comment-133'));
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
  const root = new URL('..', import.meta.url).pathname;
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
  const self = new URL(import.meta.url).pathname;
  for (const f of files) {
    if (f === self) continue; // this file names the removed strings to assert them
    const text = readFileSync(f, 'utf8');
    assert.equal(text.includes('boardHideActivity'), false, f + ' still references boardHideActivity');
    assert.equal(text.includes('Hide activity'), false, f + ' still has the Hide activity control');
  }
});

test('D10 the header block caps at 45% and the discussion keeps its floor', async () => {
  mockApi({
    'GET /api/projects/p1/tickets/1': detailDoc({ ...commentPage(1, 3, 3, false), activity: [], apage: pg(0, false) }),
    'GET /api/projects/p1/tickets': LIST_EMPTY,
    'GET /api/projects/p1/conversations': [],
  });
  const host = mountTicket();
  await until('the ticket', () => host.textContent.includes('comment-3'));
  const divs = [...host.querySelectorAll('div')];
  const header = divs.find((d) => {
    const c = d.className || '';
    return c.includes('max-h-[45%]') && c.includes('overflow-y-auto') && c.includes('shrink-0');
  });
  assert.ok(header, 'the header-and-sections block caps at 45% and scrolls itself');
  const region = divs.find((d) => (d.className || '').includes('min-h-[40vh]'));
  assert.ok(region, 'the discussion region exists');
  assert.ok((region.className || '').includes('flex-1'), 'the discussion fills the remaining height');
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
  let region = [...host.querySelectorAll('div')].find((d) => (d.className || '').includes('min-h-[40vh]'));
  assert.ok(region, 'the discussion region exists');
  assert.equal(region.textContent.includes('}'), false, 'comments view has no stray brace');
  for (const r of rows(host)) assert.equal(r.textContent.includes('}'), false, 'a comment row carries no stray brace');
  tab(host, 'History').click();
  await until('the history rows', () => host.textContent.includes('changed status'));
  region = [...host.querySelectorAll('div')].find((d) => (d.className || '').includes('min-h-[40vh]'));
  assert.equal(region.textContent.includes('}'), false, 'history view has no stray brace');
  for (const r of rows(host)) assert.equal(r.textContent.includes('}'), false, 'an activity row carries no stray brace');
  unmount(host);
});
