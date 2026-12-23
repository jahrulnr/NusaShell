// One-shot model requests that outlive their component: a commit message
// or an enhanced instruction keeps running while the owner works
// elsewhere, and the surface that asked finds the outcome here — pending
// through pendingGenerate, a settled job once through takeSettled. With
// apply the answer is already delivered; without it the job waits to be
// taken.
import { createLru } from './lru.js';
import { errorText } from './api.js';

// generateKey names one request; callers prefix their own namespace
// ('git' place+root, 'enhance' kind+record) so keys never collide.
export const generateKey = (...parts) => JSON.stringify(parts);

// pending holds the in-flight jobs — unbounded, one per key at most.
// settled keeps the finished ones for a surface to collect, bounded.
const pending = new Map();
const settled = createLru(50);
const listeners = new Set();

// startGenerate runs call() once per key: a second ask while the first is
// in flight gets the same job back and call() is not invoked again.
// call() resolves to the text itself (a string). With apply the text is
// delivered through apply(text) and a done job leaves nothing to take;
// without it a done job waits in settled for takeSettled. source is what
// the text was made from, kept on the job as given. A rejection is stored
// as the job's failure, never thrown; subscribers hear every settle, done
// or failed, and only then.
export function startGenerate(key, call, { apply, source } = {}) {
  const live = pending.get(key);
  if (live) return live;
  const job = { key, status: 'pending', source, text: null, error: null, code: '', promise: null };
  pending.set(key, job);
  job.promise = (async () => {
    let text = null;
    try {
      text = await call();
      job.text = text;
      job.status = 'done';
      if (apply) apply(text);
    } catch (e) {
      job.status = 'failed';
      job.error = errorText(e);
      job.code = e?.code || '';
    }
    pending.delete(key);
    // A done job with apply already reached its target — nothing waits to
    // be taken. Everything else settles for takeSettled.
    if (!(apply && job.status === 'done')) settled.set(key, job);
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

// takeSettled hands a mounted surface the job a generate left behind —
// once: the entry is removed whether it was taken or not.
export function takeSettled(key) {
  const job = settled.get(key);
  if (!job) return null;
  settled.delete(key);
  return job;
}

// subscribeGenerate hears every settle; it returns the unsubscribe.
export function subscribeGenerate(fn) {
  listeners.add(fn);
  return () => listeners.delete(fn);
}
