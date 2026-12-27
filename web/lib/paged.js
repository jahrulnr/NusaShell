// Paged collection controller: one API for offset- and cursor-paged
// lists. loadFirst starts a new generation — it resets the rows and
// aborts every in-flight request — and loadNext fetches one more page on
// the `place` side: 'append' adds it at the end (newest-first lists),
// 'prepend' at the front (oldest-first timelines). refreshHead quietly
// refetches only the first page and merges it by keyOf: held rows inside
// the head range that the page no longer carries are dropped, held rows
// the page carries are replaced in place, and page rows not held are
// inserted on the head side. A page carrying replace:true, or sharing no
// key with the held rows, is treated as a new first page on either read.
// reload quietly re-reads every page the held rows cover and swaps them in
// at once, for a change that can move rows anywhere in the loaded range.
// updateItem applies a local mutation to one loaded row — update(row)
// answers the replacement, or null to drop the row — advancing the
// generation and aborting pending page requests so a stale answer cannot
// resurrect the pre-mutation row; an absent key still drops pending
// fetches, since an in-flight page can carry the changed row.
// invalidatePending drops those in-flight answers without touching rows,
// for a remote change whose target is not loaded. Successful
// states are cached per key in a
// bounded LRU, so a controller created later restores rows, params, and
// paging position without fetching; the caller then calls refreshHead()
// to catch up. Responses from an older generation are dropped silently.
import { createLru } from './lru.js';

const cache = createLru(50);

export function createPagedCollection({ key, paging, pageSize, place = 'append', keyOf, fetchPage }) {
  const mode = paging === 'cursor' ? 'cursor' : 'offset';
  const side = place === 'prepend' ? 'prepend' : 'append';
  const listeners = new Set();
  const pending = new Set();
  let disposed = false;
  let generation = 0;

  const hit = cache.get(key);
  let rows = hit ? hit.rows.slice() : [];
  let hasMore = hit ? hit.hasMore : false;
  let status = 'idle';
  let error = null;
  let params = hit ? hit.params : undefined;
  let nextCursor = hit ? hit.nextCursor : undefined;
  let offset = hit ? hit.offset : 0;

  const notify = () => {
    for (const fn of [...listeners]) fn();
  };
  const writeCache = () => {
    cache.set(key, { rows: rows.slice(), params, hasMore, nextCursor, offset });
  };
  const abortPending = () => {
    for (const ac of pending) ac.abort();
    pending.clear();
  };
  const fail = (err) => {
    status = 'error';
    error = err && err.message ? String(err.message) : String(err);
  };

  // One fetchPage round-trip. Resolves { page }, { error }, or null when
  // the answer is stale — an older generation, an aborted signal, or a
  // disposed controller — which is dropped silently. The caller checks the
  // generation again after the await so a mutation queued between resolution
  // and continuation cannot resurrect an older page.
  const run = async (offsetArg, cursorArg) => {
    const ac = new AbortController();
    const gen = generation;
    pending.add(ac);
    try {
      const page = await fetchPage({
        offset: mode === 'offset' ? offsetArg : undefined,
        cursor: mode === 'cursor' ? cursorArg : undefined,
        limit: pageSize,
        params,
        signal: ac.signal,
      });
      return disposed || gen !== generation || ac.signal.aborted ? null : { page, gen };
    } catch (err) {
      return disposed || gen !== generation || ac.signal.aborted ? null : { error: err, gen };
    } finally {
      pending.delete(ac);
    }
  };

  const applyFirst = (page) => {
    const items = page.items || [];
    rows = items.slice();
    hasMore = !!page.hasMore;
    nextCursor = page.nextCursor;
    offset = items.length;
    status = 'idle';
    error = null;
  };

  // replaceFirst restarts the collection from a page that declares
  // itself a new first page — a fresh generation so in-flight answers
  // drop, held rows gone, head state and cache rewritten.
  const replaceFirst = (page) => {
    generation += 1;
    abortPending();
    applyFirst(page);
    notify();
    writeCache();
  };

  const loadFirst = async (nextParams) => {
    if (disposed) return;
    generation += 1;
    abortPending();
    params = nextParams;
    rows = [];
    hasMore = false;
    nextCursor = undefined;
    offset = 0;
    error = null;
    status = 'loading';
    notify();
    const res = await run(0, undefined);
    if (!res || res.gen !== generation) return;
    if ('error' in res) {
      fail(res.error);
    } else {
      applyFirst(res.page);
    }
    notify();
    if (!('error' in res)) writeCache();
  };

  const loadNext = async () => {
    if (disposed || !hasMore || pending.size > 0) return;
    status = 'more';
    error = null;
    notify();
    const res = await run(offset, nextCursor);
    if (!res || res.gen !== generation) return;
    if ('error' in res) {
      fail(res.error);
      notify();
      return;
    }
    if (res.page.replace === true) {
      replaceFirst(res.page);
      return;
    }
    const items = res.page.items || [];
    rows = side === 'append' ? rows.concat(items) : items.concat(rows);
    hasMore = !!res.page.hasMore;
    nextCursor = res.page.nextCursor;
    offset += items.length;
    status = 'idle';
    error = null;
    notify();
    writeCache();
  };

  // refreshHead(quiet) re-reads only the first page and merges it by key.
  // quiet is the notice-driven read: a failed one keeps the held rows and
  // their status — unless there are none, where the error must show. The
  // generation bump makes a newer head read (or any other write) drop this
  // answer, so an older page can never land last.
  const refreshHead = async (quiet = false) => {
    if (disposed) return;
    generation += 1;
    abortPending();
    const res = await run(0, undefined);
    if (!res || res.gen !== generation) return;
    if ('error' in res) {
      if (quiet && rows.length) {
        // A 'more' left by the loadNext this read aborted must settle, or
        // the paging button spins forever; every other state stays.
        if (status === 'more') {
          status = 'idle';
          notify();
        }
      } else {
        fail(res.error);
        notify();
      }
      return;
    }
    const page = res.page;
    const items = page.items || [];
    const heldKeys = new Set(rows.map(keyOf));
    if (page.replace === true || (rows.length > 0 && !items.some((item) => heldKeys.has(keyOf(item))))) {
      // The page declares itself a replacement first page, or shares no
      // key with the held rows: the collection moved, so restart from
      // this page like loadFirst. The generation already advanced above,
      // so this applies the page directly rather than through
      // replaceFirst, which would count the read twice.
      applyFirst(page);
      notify();
      writeCache();
      return;
    }
    const pageByKey = new Map(items.map((item) => [keyOf(item), item]));
    // The head range reaches from the head side to the last held row the
    // page still carries: index 0..boundary for 'append', boundary..tail
    // for 'prepend'. Held rows inside it missing from the page are
    // dropped; rows beyond it are kept.
    let boundary = side === 'append' ? -1 : rows.length;
    for (let n = 0; n < rows.length; n++) {
      const i = side === 'append' ? rows.length - 1 - n : n;
      if (pageByKey.has(keyOf(rows[i]))) {
        boundary = i;
        break;
      }
    }
    const hadRows = rows.length > 0;
    const merged = [];
    for (let i = 0; i < rows.length; i++) {
      const inHead = side === 'append' ? i <= boundary : i >= boundary;
      if (!inHead) {
        merged.push(rows[i]);
        continue;
      }
      const fresh = pageByKey.get(keyOf(rows[i]));
      if (fresh !== undefined) merged.push(fresh);
    }
    const unseen = items.filter((item) => !heldKeys.has(keyOf(item)));
    rows = side === 'append' ? unseen.concat(merged) : merged.concat(unseen);
    if (!hadRows) {
      hasMore = !!page.hasMore;
      nextCursor = page.nextCursor;
      offset = items.length;
    }
    status = 'idle';
    error = null;
    notify();
    writeCache();
  };

  // reload re-reads the held range of an offset collection page by page.
  // Nothing on screen changes until the last page answers.
  const reload = async () => {
    if (disposed) return;
    generation += 1;
    abortPending();
    const held = Math.max(offset, 1);
    const next = [];
    let more = true;
    while (more && next.length < held) {
      const res = await run(next.length, undefined);
      if (!res || res.gen !== generation) return;
      if ('error' in res) {
        fail(res.error);
        notify();
        return;
      }
      const items = res.page.items || [];
      next.push(...items);
      more = !!res.page.hasMore && items.length > 0;
    }
    applyFirst({ items: next, hasMore: more });
    notify();
    writeCache();
  };

  // updateItem mutates one loaded row locally — a server-confirmed edit
  // or delete that must not wait for a page refetch. The key is the
  // keyOf value; absent means nothing loaded matches. A hit replaces the
  // rows array (callers memoize on its identity), keeps every other row
  // and the paging position, and drops in-flight page answers. An absent
  // key still drops pending fetches when there are any — an in-flight
  // page fetched before the mutation can carry the changed row — but
  // with nothing pending it is a no-op.
  const updateItem = (key, update) => {
    if (disposed) return;
    const i = rows.findIndex((row) => keyOf(row) === key);
    if (i === -1) {
      if (pending.size === 0) return;
      generation += 1;
      abortPending();
      status = 'idle';
      error = null;
      notify();
      return;
    }
    const replaced = update(rows[i]);
    generation += 1;
    abortPending();
    const next = rows.slice();
    if (replaced === null) next.splice(i, 1);
    else next[i] = replaced;
    rows = next;
    status = 'idle';
    error = null;
    notify();
    writeCache();
  };

  // invalidatePending drops every in-flight page answer and settles the
  // paging status without touching rows — a remote change means held pages
  // fetched before it can carry pre-change rows, so their answers must
  // not land. With nothing pending it is a no-op, like updateItem's
  // absent key.
  const invalidatePending = () => {
    if (disposed || pending.size === 0) return;
    generation += 1;
    abortPending();
    status = 'idle';
    error = null;
    notify();
  };

  const getState = () => ({ rows, hasMore, status, error, params, generation });
  const subscribe = (listener) => {
    listeners.add(listener);
    return () => listeners.delete(listener);
  };
  const dispose = () => {
    if (disposed) return;
    disposed = true;
    generation += 1;
    abortPending();
    listeners.clear();
  };

  return { getState, subscribe, loadFirst, loadNext, refreshHead, reload, updateItem, invalidatePending, dispose };
}
