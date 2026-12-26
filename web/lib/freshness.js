// freshness.js is the resource.changed fan-out: the socket hands each
// notice here, and every surface that reads the changed resource
// subscribes by kind. Notices coalesce for one short window — a burst of
// writes collapses into a single batch per kind — and a full revalidation
// (reconnect, wake) marks every kind for one read pass. It is a registry
// plus the useFreshness and useLiveRead hooks components subscribe
// through; each subscriber keeps its own generation guards. Nothing here
// touches the socket directly.
import { useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { errorText } from './api.js';

const FLUSH_MS = 250;

// listeners maps a resource kind to the Set of revalidate callbacks.
const listeners = new Map();
// pending maps a kind to the Map of not-yet-flushed changes, keyed so the
// last notice per item wins.
let pending = new Map();
// all asks every registered kind for a full pass on the next flush.
let all = false;
let timer = null;

// onResourceChange subscribes fn to one kind's batches; it is called once
// per flush as fn({ all, changes }) and the returned function unsubscribes.
export function onResourceChange(kind, fn) {
  let set = listeners.get(kind);
  if (!set) {
    set = new Set();
    listeners.set(kind, set);
  }
  set.add(fn);
  return () => {
    set.delete(fn);
    if (!set.size) listeners.delete(kind);
  };
}

// resourceChanged records one notice. A kind nobody reads is dropped on
// the spot; a repeated notice for the same item replaces the earlier one.
export function resourceChanged(change) {
  const kind = change?.kind;
  if (!kind || !listeners.has(kind)) return;
  let batch = pending.get(kind);
  if (!batch) {
    batch = new Map();
    pending.set(kind, batch);
  }
  const key = JSON.stringify([change.projectId, change.id, change.commentChange?.id]);
  batch.set(key, change);
  schedule();
}

// revalidateResources asks every subscribed kind for a full pass — the
// reconnect and wake path, where notices may have been missed entirely.
export function revalidateResources() {
  all = true;
  schedule();
}

// useFreshness runs fn({ all, changes }) for the listed kinds while the
// component is mounted. Kinds flushed together arrive as one call, and fn
// is always the latest render's.
export function useFreshness(kinds, fn) {
  const latest = useRef(fn);
  latest.current = fn;
  useEffect(() => {
    let live = true;
    let batch = null;
    const offs = kinds.map((kind) => onResourceChange(kind, ({ all, changes }) => {
      if (batch) { batch.all ||= all; batch.changes.push(...changes); return; }
      batch = { all, changes: [...changes] };
      queueMicrotask(() => {
        const b = batch; batch = null;
        if (!live) return;
        // The call runs outside flush's guard, so a throwing or rejecting
        // fn is swallowed here — one subscriber never breaks another.
        try {
          const out = latest.current(b);
          if (out && typeof out.catch === 'function') out.catch(() => {});
        } catch { /* a subscriber's failure never silences another */ }
      });
    }));
    return () => { live = false; for (const off of offs) off(); };
  }, [kinds.join('|')]);
}

// useLiveRead is one server read a screen shows and keeps fresh: it loads
// on mount, re-reads quietly when one of kinds changes, and drops an
// answer a newer read has replaced. A quiet read keeps the last good data
// when it fails; one that replaces a read nobody has seen the answer of
// is not quiet, so a failure still shows.
export function useLiveRead(kinds, read) {
  const readRef = useRef(read);
  readRef.current = read;
  const [st, setSt] = useState({ status: 'loading', data: undefined, error: '' });
  const seq = useRef(0);
  const seen = useRef(false);
  // run touches only refs and setSt, so it is built once and stays the
  // same function for the hook's whole life.
  const runRef = useRef(null);
  if (runRef.current === null) {
    runRef.current = (quiet) => {
      const mine = ++seq.current;
      return (async () => {
        try {
          const data = await readRef.current();
          if (mine !== seq.current) return;
          seen.current = true;
          setSt({ status: 'ready', data, error: '' });
        } catch (e) {
          if (mine !== seq.current) return;
          // A quiet read that fails keeps the last good data silently —
          // but only when there is some. One that supersedes a read nobody
          // has seen the answer of is not quiet: its failure must show, or
          // the screen would wait on a skeleton forever.
          if (quiet && seen.current) return;
          setSt((s) => ({ status: 'error', data: s.data, error: errorText(e) }));
        }
      })();
    };
  }
  const run = runRef.current;
  useEffect(() => { void run(false); }, [run]);
  useFreshness(kinds, () => { void run(true); });
  // reload is the visible re-read — after a save or a retry press: it keeps
  // data on screen, does show an error, resolves when the read settles, and
  // ignores an event argument, so it is safe as a bare handler.
  return { status: st.status, data: st.data, error: st.error, reload: () => run(false) };
}

// flushSeq counts delivered batches; freshnessMark reads it so a reader can
// tell whether a request already in flight was issued after the notices it
// is answering — one issued during the same flush or a later one is fresh
// enough to join, an older one is not.
let flushSeq = 0;
export const freshnessMark = () => flushSeq;

// schedule arms one fixed flush: notices that arrive while it runs join
// the same batch, so a continuous stream cannot starve the read forever.
function schedule() {
  if (timer) return;
  timer = setTimeout(flush, FLUSH_MS);
}

function flush() {
  timer = null;
  flushSeq += 1;
  const refreshAll = all;
  all = false;
  const batches = pending;
  pending = new Map();
  for (const [kind, set] of listeners) {
    const changes = batches.get(kind);
    if (!refreshAll && !changes?.size) continue;
    const batch = { all: refreshAll, changes: changes ? [...changes.values()] : [] };
    for (const fn of [...set]) {
      try {
        const out = fn(batch);
        if (out && typeof out.catch === 'function') out.catch(() => {});
      } catch { /* one subscriber's failure never silences another */ }
    }
  }
}
