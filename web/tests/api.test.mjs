import { calls, mockApi } from './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { api, ApiError, errorText, onUnauthenticated, rejoin, request, setCsrf } from '../lib/api.js';

test('a failed call becomes an ApiError with the server\'s code and detail', async () => {
  mockApi({ 'GET /api/providers': [409, { code: 'conflict', detail: 'name taken', title: 'Conflict' }] });
  await assert.rejects(api.providers(), (err) => {
    assert.ok(err instanceof ApiError);
    assert.deepEqual([err.status, err.code, err.message], [409, 'conflict', 'name taken']);
    return true;
  });
});

test('a response body that stalls is aborted and rejects with timeout', async () => {
  const fetch = globalThis.fetch;
  try {
    globalThis.fetch = async (_path, { signal }) => ({
      status: 200,
      text: () => new Promise((_resolve, reject) => {
        signal.addEventListener('abort', () => reject(signal.reason), { once: true });
      }),
    });
    await assert.rejects(request('GET', '/api/stalled', { timeout: 20 }), (err) => {
      assert.ok(err instanceof ApiError);
      assert.equal(err.code, 'timeout');
      assert.equal(err.message, 'The server took too long to answer.');
      return true;
    });
  } finally {
    globalThis.fetch = fetch;
  }
});

test('a non-JSON failure still says something usable', async () => {
  mockApi({ 'GET /api/providers': () => [502, null] });
  await assert.rejects(api.providers(), (err) => err.code === 'http_502' && /HTTP 502/.test(err.message));
});

test('a network failure names the server, not the browser\'s error', async () => {
  mockApi({ 'GET /api/providers': () => { throw new TypeError('Failed to fetch'); } });
  await assert.rejects(api.providers(), (err) => err.status === 0 && err.code === 'network' && /nusashell serve/.test(err.message));
});

test('a 204 answers null', async () => {
  mockApi({ 'DELETE /api/agents/a': [204, null] });
  assert.equal(await api.deleteAgent('a'), null);
});

test('state-changing calls carry the CSRF token; reads do not', async () => {
  setCsrf('tok');
  mockApi({ 'GET /api/settings': {}, 'PATCH /api/settings': {} });
  await api.settings();
  await api.setSettings({ 'models.utility.model': 'm' });
  assert.equal(calls[0].headers['X-CSRF-Token'], undefined);
  assert.equal(calls[1].headers['X-CSRF-Token'], 'tok');
  setCsrf('');
});

test('settings are written as one {values} document', async () => {
  mockApi({ 'PATCH /api/settings': {} });
  await api.setSettings({ 'models.utility.provider': 'p', 'models.utility.model': 'm' });
  await api.setSetting('server.port', 1234);
  assert.deepEqual(calls[0].body, { values: { 'models.utility.provider': 'p', 'models.utility.model': 'm' } });
  assert.deepEqual(calls[1].body, { values: { 'server.port': 1234 } });
});

test('a 401 unauthenticated ends the session, except from the auth calls themselves', async () => {
  let ended = 0;
  onUnauthenticated(() => { ended++; });
  mockApi({
    'GET /api/providers': [401, { code: 'unauthenticated', detail: 'sign in' }],
    'GET /api/auth/': [401, { code: 'unauthenticated', detail: 'sign in' }],
  });
  await assert.rejects(api.providers());
  assert.equal(ended, 1);
  await assert.rejects(api.authStatus());
  assert.equal(ended, 1);
});

test('starting a thread\'s browser posts the address to that thread', async () => {
  mockApi({ 'POST /api/conversations/c_1/browser': { open: true, page: { url: 'https://example.com/' } } });
  const res = await api.startBrowser('c_1', 'example.com');
  assert.equal(calls[0].url, '/api/conversations/c_1/browser');
  assert.deepEqual(calls[0].body, { url: 'example.com' });
  assert.equal(res.open, true);
});

test('the skills page reads one workspace root; none asks for the owner\'s roots only', async () => {
  mockApi({ 'GET /api/skills': { data: [], diagnostics: [] } });
  await api.skills({ workspace: '/w/a' });
  await api.skills();
  assert.equal(calls[0].url, '/api/skills?workspace=%2Fw%2Fa');
  assert.equal(calls[1].url, '/api/skills');
});

test('the skills list sends the search, group, and window the page asked for', async () => {
  mockApi({ 'GET /api/skills': { data: [], diagnostics: [] } });
  await api.skills({ q: 'deploy', group: 'learned,owner', offset: 100, limit: 50 });
  assert.equal(calls[0].url, '/api/skills?q=deploy&group=learned%2Cowner&offset=100&limit=50');
});

test('a level move names the skill, the level, the digest the page read, and the workspace', async () => {
  mockApi({ 'POST /api/skills/': [204, null] });
  assert.equal(await api.moveSkillLevel('deploy check', { workspace: '/w/a', level: 'agent', digest: 'sha256:abc' }), null);
  assert.equal(calls[0].method, 'POST');
  assert.equal(calls[0].url, '/api/skills/deploy%20check/level?workspace=%2Fw%2Fa');
  assert.deepEqual(calls[0].body, { level: 'agent', digest: 'sha256:abc' });
});

test('a learned-skill delete sends the digest and workspace', async () => {
  mockApi({ 'DELETE /api/skills/': [204, null] });
  assert.equal(await api.deleteSkill('deploy check', { workspace: '/w/a', digest: 'sha256:abc' }), null);
  assert.equal(calls[0].method, 'DELETE');
  assert.equal(calls[0].url, '/api/skills/deploy%20check?workspace=%2Fw%2Fa');
  assert.deepEqual(calls[0].body, { digest: 'sha256:abc' });
});

test('skill changes are read with an optional limit and workspace', async () => {
  mockApi({ 'GET /api/skill-changes': { data: [] } });
  await api.skillChanges({ limit: 20, workspace: '/w/a' });
  await api.skillChanges();
  assert.equal(calls[0].url, '/api/skill-changes?workspace=%2Fw%2Fa&limit=20');
  assert.equal(calls[1].url, '/api/skill-changes');
});

test('a move on a file that changed since the page loaded rejects with its 409, not a silent success', async () => {
  // The caller branches on the status to read the digest again; swallowing
  // the error here would leave the row holding the old digest.
  mockApi({ 'POST /api/skills/': [409, { code: 'conflict', detail: 'the skill changed since this page loaded' }] });
  await assert.rejects(api.moveSkillLevel('deploy', { level: 'agent', digest: 'old' }), (err) =>
    err instanceof ApiError && err.status === 409 && /changed since/.test(err.message));
});

test('a change is read by id, and a revert sends the owner\'s reason', async () => {
  mockApi({
    'GET /api/skill-changes/': { id: 'sprop_1', file: 'body', previousFile: 'old', unreadable: false },
    'POST /api/skill-changes/': [204, null],
  });
  const doc = await api.skillChange('sprop 1', '/w/a');
  assert.equal(calls[0].url, '/api/skill-changes/sprop%201?workspace=%2Fw%2Fa');
  assert.equal(doc.previousFile, 'old');
  assert.equal(await api.revertSkillChange('sprop 1', { workspace: '/w/a', reason: 'wrong steps' }), null);
  assert.equal(calls[1].url, '/api/skill-changes/sprop%201/revert?workspace=%2Fw%2Fa');
  assert.deepEqual(calls[1].body, { reason: 'wrong steps' });
  await api.revertSkillChange('sprop_2');
  assert.deepEqual(calls[2].body, { reason: '' });
});

test('comment edit and delete hit the comment routes with the display ref stripped', async () => {
  mockApi({
    'PATCH /api/projects/p1/tickets/12/comments/': { id: 'cm_1', seq: 4, body: 'edited', author: { kind: 'owner' }, files: [], createdAt: 'x' },
    'DELETE /api/projects/p1/tickets/12/comments/': [204, null],
    'GET /api/projects/p1/tickets/12/comments/': { id: 'cm_7', seq: 7, body: 'fetched', author: { kind: 'owner' }, files: [], createdAt: 'y' },
  });
  const edited = await api.editTicketComment('p1', '#12', 'cm_1', 'edited');
  assert.equal(calls[0].method, 'PATCH');
  assert.equal(calls[0].url, '/api/projects/p1/tickets/12/comments/cm_1');
  assert.deepEqual(calls[0].body, { body: 'edited' });
  assert.equal(edited.body, 'edited');
  // The empty string is a legal edit body — it must reach the wire as "".
  await api.editTicketComment('p1', '12', 'cm_9', '');
  assert.equal(calls[1].url, '/api/projects/p1/tickets/12/comments/cm_9');
  assert.deepEqual(calls[1].body, { body: '' });
  assert.equal(await api.deleteTicketComment('p1', '#12', 'cm_2'), null);
  assert.equal(calls[2].method, 'DELETE');
  assert.equal(calls[2].url, '/api/projects/p1/tickets/12/comments/cm_2');
  // The commentChange read hits the same path with GET.
  const fetched = await api.getTicketComment('p1', '#12', 'cm_7');
  assert.equal(calls[3].method, 'GET');
  assert.equal(calls[3].url, '/api/projects/p1/tickets/12/comments/cm_7');
  assert.equal(fetched.body, 'fetched');
});

test('errorText reads an ApiError, any Error, or a bare value', () => {
  assert.equal(errorText(new ApiError(500, 'x', 'boom')), 'boom');
  assert.equal(errorText(new Error('plain')), 'plain');
  assert.equal(errorText('text'), 'text');
});

test('a signal already aborted rejects without calling fetch', async () => {
  const fetch = globalThis.fetch;
  let fetched = 0;
  try {
    globalThis.fetch = async () => { fetched++; return { status: 200, text: async () => '{}' }; };
    const ac = new AbortController();
    ac.abort();
    await assert.rejects(request('POST', '/api/fs/transfer', { body: {}, signal: ac.signal }),
      (err) => err?.name === 'AbortError');
    assert.equal(fetched, 0, 'fetch ran for an already-aborted signal');
    // An in-flight abort still rejects the same way.
    globalThis.fetch = async (_p, { signal }) => ({
      status: 200,
      text: () => new Promise((_res, rej) => signal.addEventListener('abort', () => rej(signal.reason), { once: true })),
    });
    const ac2 = new AbortController();
    const p = request('GET', '/api/fs/list', { signal: ac2.signal });
    await new Promise((r) => setTimeout(r, 0)); // let text() arm its abort listener
    ac2.abort();
    await assert.rejects(p, (err) => err?.name === 'AbortError');
  } finally {
    globalThis.fetch = fetch;
  }
});

test('rejoin asks again after a late network drop and returns the answer', async () => {
  let calls = 0;
  const ask = async () => {
    calls++;
    if (calls === 1) {
      await new Promise((resolve) => setTimeout(resolve, 10));
      throw new ApiError(0, 'network', 'dropped');
    }
    return 'joined';
  };
  assert.equal(await rejoin(ask, { droppedAfter: 5, pause: 1, tries: 5 }), 'joined');
  assert.equal(calls, 2);
});

test('rejoin does not retry a failure sooner than the drop window', async () => {
  let calls = 0;
  const ask = async () => {
    calls++;
    throw new ApiError(0, 'network', 'the server was not there');
  };
  await assert.rejects(rejoin(ask, { droppedAfter: 50, pause: 1, tries: 5 }),
    (err) => err.code === 'network');
  assert.equal(calls, 1);
});

test('rejoin does not retry a late timeout or a server answer', async () => {
  for (const err of [new ApiError(0, 'timeout', 'too slow'), new ApiError(504, 'http_504', 'the utility model did not answer in time')]) {
    let calls = 0;
    const ask = async () => {
      calls++;
      await new Promise((resolve) => setTimeout(resolve, 10));
      throw err;
    };
    await assert.rejects(rejoin(ask, { droppedAfter: 1, pause: 1, tries: 5 }), (e) => e === err);
    assert.equal(calls, 1);
  }
});

test('rejoin gives up after its tries', async () => {
  let calls = 0;
  const ask = async () => {
    calls++;
    await new Promise((resolve) => setTimeout(resolve, 10));
    throw new ApiError(0, 'network', 'dropped');
  };
  await assert.rejects(rejoin(ask, { droppedAfter: 1, pause: 1, tries: 3 }),
    (err) => err.code === 'network');
  assert.equal(calls, 3);
});
