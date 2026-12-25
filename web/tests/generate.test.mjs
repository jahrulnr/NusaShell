// One-shot model requests as a controller: they survive the component
// unmounting, dedupe per key, hand a settled job to the next mount once,
// and bound what they keep — plus the Git pane's side of that contract:
// Writing… while pending, the answer in the box on return, the failure
// note shown once.
import { calls, mockApi, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { generateKey, startGenerate, pendingGenerate, takeSettled, subscribeGenerate } = await import('../lib/generate.js');
const { GitPane } = await import('../components/git.js');

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
});

// until waits, bounded, for the rendered state a check reads.
async function until(check, message = '') {
  for (let t = 0; t < 2000; t += 10) {
    const found = check();
    if (found) return found;
    await sleep(10);
  }
  const found = check();
  if (!found && message) assert.fail(message);
  return found;
}

const deferred = () => {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
};

const settle = () => sleep(0);

// ---------- the controller ----------

test('G1 a resolved generate applies its text once and leaves nothing to take', async () => {
  const applied = [];
  const job = startGenerate('k1', () => Promise.resolve('feat: x'), { apply: (text) => applied.push(text), source: 'draft' });
  assert.equal(await job.promise, 'feat: x');
  assert.equal(job.text, 'feat: x');
  assert.equal(job.source, 'draft');
  assert.deepEqual(applied, ['feat: x']);
  assert.equal(pendingGenerate('k1'), false);
  assert.equal(takeSettled('k1'), null);
});

test('G2 a second startGenerate on a pending key returns the same job and never calls again', async () => {
  const gate = deferred();
  let calls = 0;
  const call = () => { calls++; return gate.promise; };
  const first = startGenerate('k2', call, {});
  const second = startGenerate('k2', call, {});
  assert.equal(second, first, 'the pending job is handed back, not restarted');
  assert.equal(calls, 1);
  gate.resolve('late');
  await first.promise;
  assert.equal(pendingGenerate('k2'), false);
});

test('G3 a rejected generate is stored as a failure that takeSettled hands over once', async () => {
  const job = startGenerate('k3', () => Promise.reject(new Error('the model refused')), {});
  assert.equal(await job.promise, null);
  const failed = takeSettled('k3');
  assert.equal(failed.status, 'failed');
  assert.equal(typeof failed.error, 'string');
  assert.ok(failed.error.includes('the model refused'));
  assert.equal(failed.code, '');
  assert.equal(takeSettled('k3'), null, 'the failure is shown once');
});

test('G4 a settle with no subscriber still calls apply — the room-switch case', async () => {
  const applied = [];
  startGenerate('k4', () => Promise.resolve('written elsewhere'), { apply: (text) => applied.push(text) });
  await settle();
  assert.deepEqual(applied, ['written elsewhere']);
  assert.equal(pendingGenerate('k4'), false);
});

test('G5 subscribeGenerate hears every settle until it unsubscribes', async () => {
  let heard = 0;
  const off = subscribeGenerate(() => { heard++; });
  await startGenerate('k5a', () => Promise.resolve('a'), {}).promise;
  assert.equal(heard, 1);
  off();
  await startGenerate('k5b', () => Promise.reject(new Error('b')), {}).promise;
  assert.equal(heard, 1, 'no settle is heard after unsubscribe');
});

test('G6 the settled map is bounded: the oldest failure is evicted, the newest kept', async () => {
  const jobs = [];
  for (let i = 0; i < 51; i++) {
    jobs.push(startGenerate('bound-' + i, () => Promise.reject(new Error('no ' + i)), {}));
  }
  await Promise.all(jobs.map((j) => j.promise));
  assert.equal(takeSettled('bound-0'), null, 'the first failure was evicted');
  const last = takeSettled('bound-50');
  assert.equal(last.status, 'failed');
  assert.ok(last.error.includes('no 50'));
});

test('G6b a done job without apply waits in settled for takeSettled, once', async () => {
  const err = new Error('busy');
  err.code = 'conflict';
  const job = startGenerate('k6', () => Promise.reject(err), { source: 's' });
  await job.promise;
  const settledJob = takeSettled('k6');
  assert.equal(settledJob.status, 'failed');
  assert.equal(settledJob.code, 'conflict');
  assert.equal(settledJob.source, 's');
  assert.equal(takeSettled('k6'), null);
  const done = startGenerate('k6d', () => Promise.resolve('rewritten'), { source: 'old' });
  await done.promise;
  const taken = takeSettled('k6d');
  assert.equal(taken.status, 'done');
  assert.equal(taken.text, 'rewritten');
  assert.equal(taken.source, 'old');
});

test('G7 generateKey is stable per place and root and differs across roots', () => {
  const place = { workspace: '/w' };
  assert.equal(generateKey(place, '/w/repo'), generateKey({ workspace: '/w' }, '/w/repo'));
  assert.notEqual(generateKey(place, '/w/repo'), generateKey(place, '/w/other'));
});

// ---------- the pane's side ----------

const gitRoom = (panes) => ({
  id: 'c_g', sel: { runtime: 'harness' }, info: {}, files: [], panes, view: null,
});
const served = { roots: [{ path: '/w/repo', available: true, repoRoot: '/w/repo' }] };
const gitReading = (changes) => ({
  root: '/w/repo', repoRoot: '/w/repo', branch: 'main', upstream: '', ahead: 0, behind: 0, changes,
});
const mountGit = (r) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${GitPane} place=${{ workspace: '/w' }} room=${r} />`, host);
  return host;
};
const labelled = (root, label) => [...root.querySelectorAll('[aria-label]')].find((el) => el.getAttribute('aria-label') === label);
const boxValue = (root) => {
  const box = root.querySelector('textarea');
  return box?.value ?? box?.getAttribute('value') ?? '';
};
const stagedReading = () => gitReading([{ path: 'a.txt', index: 'M' }]);

test('GP1 a generate resolved while away lands its text on the room and the remounted box', async () => {
  const gate = deferred();
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': stagedReading(),
    'POST /api/git/message?workspace=%2Fw': () => gate.promise,
  });
  const r = gitRoom({ git: { root: '', message: '' } });
  const host = mountGit(r);
  await until(() => labelled(host, 'Generate message'));
  labelled(host, 'Generate message').click();
  await until(() => labelled(host, 'Writing…'), 'Generate never started writing');
  render(null, host);
  gate.resolve({ message: 'feat: landed while away' });
  await until(() => r.panes?.git?.message === 'feat: landed while away', 'the answer never reached the room');
  const again = mountGit(r);
  await until(() => boxValue(again) === 'feat: landed while away', 'the remounted box lost the answer');
  assert.ok(labelled(again, 'Generate message'), 'the button is writable again');
  assert.equal(labelled(again, 'Writing…'), undefined);
  render(null, again);
});

test('GP2 a remount while the generate is pending shows Writing… and lands the text on settle', async () => {
  const gate = deferred();
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': stagedReading(),
    'POST /api/git/message?workspace=%2Fw': () => gate.promise,
  });
  const r = gitRoom({ git: { root: '', message: '' } });
  const host = mountGit(r);
  await until(() => labelled(host, 'Generate message'));
  labelled(host, 'Generate message').click();
  await until(() => labelled(host, 'Writing…'));
  render(null, host);
  const again = mountGit(r);
  await until(() => labelled(again, 'Writing…'), 'the remounted pane does not know it is writing');
  assert.notEqual(again.querySelector('textarea').getAttribute('disabled'), null, 'the box stays locked while writing');
  gate.resolve({ message: 'written on return' });
  await until(() => boxValue(again) === 'written on return', 'the settle did not reach the remounted box');
  assert.equal(labelled(again, 'Writing…'), undefined, 'Writing… outlived the settle');
  assert.equal(again.querySelector('textarea').getAttribute('disabled'), null, 'the box is open again');
  render(null, again);
});

test('GP3 a failure while away shows its note on return, once', async () => {
  mockApi({
    'GET /api/git?workspace=%2Fw': served,
    'GET /api/git/status?workspace=%2Fw&root=%2Fw%2Frepo': stagedReading(),
    'POST /api/git/message?workspace=%2Fw': [409, { code: 'conflict', detail: 'no utility model is assigned — Settings → Models' }],
  });
  const key = generateKey({ workspace: '/w' }, '/w/repo');
  const r = gitRoom({ git: { root: '', message: '' } });
  const host = mountGit(r);
  await until(() => labelled(host, 'Generate message'));
  labelled(host, 'Generate message').click();
  render(null, host);
  await until(() => calls.some((c) => c.method === 'POST' && c.url.startsWith('/api/git/message')), 'the request never posted');
  await until(() => !pendingGenerate(key), 'the failure never settled');
  const again = mountGit(r);
  await until(() => again.querySelector('[role="alert"]'), 'the remounted pane never showed the failure');
  assert.ok(again.textContent.includes('Settings → Models'), 'the server sentence is the note');
  assert.equal(boxValue(again), '', 'a failure leaves the message alone');
  render(null, again);
  const third = mountGit(r);
  await until(() => third.querySelector('textarea'), 'the third mount never rendered');
  await sleep(30);
  assert.equal(third.querySelector('[role="alert"]'), null, 'the failure note is shown once');
  render(null, third);
});
