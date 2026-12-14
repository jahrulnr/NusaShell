// The Git tab's Generate-message request, lifted out of the pane so it
// outlives the component: a generate started in one room keeps running
// while the owner works in another, its answer lands on the room it was
// asked for, and the pane that comes back finds the outcome here — pending
// through pendingGenerate, a failure once through takeSettled. Done jobs
// need no hand-off: apply already wrote the room's message draft.
import { createLru } from './lru.js';
import { errorText } from './api.js';

// generateKey names one repository's generate request; place and root are
// the same pair the pane's own status key is built from.
export const generateKey = (place, root) => JSON.stringify([place, root]);

// pending holds the in-flight jobs — unbounded, one per key at most.
// settled keeps the finished ones for a pane to collect, bounded.
const pending = new Map();
const settled = createLru(50);
const listeners = new Set();

// startGenerate runs call() once per key: a second ask while the first is
// in flight gets the same job back and call() is not invoked again. apply
// is the caller's room write — it must not depend on any mounted
// component. A rejection is stored as the job's failure, never thrown;
// subscribers hear every settle, done or failed, and only then.
export function startGenerate(key, call, apply) {
  const live = pending.get(key);
  if (live) return live;
  const job = { key, status: 'pending', error: null, promise: null };
  pending.set(key, job);
  job.promise = (async () => {
    let text = null;
    try {
      const res = await call();
      text = res?.message || '';
      apply(text);
      job.status = 'done';
    } catch (e) {
      job.status = 'failed';
      job.error = errorText(e);
    }
    pending.delete(key);
    settled.set(key, job);
    for (const fn of listeners) {
      try { fn(); } catch { /* a listener never strands the job */ }
    }
    return text;
  })();
  return job;
}

// pendingGenerate answers whether a generate for key is still in flight.
export function pendingGenerate(key) {
  return pending.has(key);
}

// takeSettled hands a mounted pane the failure a generate left behind —
// once: the entry is removed whether it was taken or not. A done job is
// never returned; its text is already the room's message draft.
export function takeSettled(key) {
  const job = settled.get(key);
  if (!job) return null;
  settled.delete(key);
  return job.status === 'failed' ? { status: 'failed', error: job.error } : null;
}

// subscribeGenerate hears every settle; it returns the unsubscribe.
export function subscribeGenerate(fn) {
  listeners.add(fn);
  return () => listeners.delete(fn);
}
