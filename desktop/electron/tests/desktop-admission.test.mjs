import assert from 'node:assert/strict';
import test from 'node:test';

import {
  DESKTOP_TOKEN_HEADER,
  desktopRequestHeaders,
  desktopTokenForRequest,
} from '../src/desktop-admission.cjs';

const TOKEN = 'a'.repeat(64);
const STATE = { token: TOKEN, coreOrigin: 'http://127.0.0.1:10994' };

const wsUpgrade = (overrides = {}) => ({
  url: 'ws://127.0.0.1:10994/api/ws',
  resourceType: 'webSocket',
  ...overrides,
});

test('the spawned Core /api/ws WebSocket upgrade carries the desktop token', () => {
  assert.equal(desktopTokenForRequest(wsUpgrade(), STATE), TOKEN);
  const headers = desktopRequestHeaders({ 'x-other': '1' }, wsUpgrade(), STATE);
  assert.equal(headers[DESKTOP_TOKEN_HEADER], TOKEN);
  assert.equal(headers['x-other'], '1');
});

test('the predicate rejects every non-qualifying request', () => {
  const cases = {
    'other resource type': wsUpgrade({ resourceType: 'xhr' }),
    'other path': wsUpgrade({ url: 'ws://127.0.0.1:10994/api/conversations' }),
    'other port': wsUpgrade({ url: 'ws://127.0.0.1:10995/api/ws' }),
    'other host': wsUpgrade({ url: 'ws://localhost:10994/api/ws' }),
    'https page, not a socket': wsUpgrade({ url: 'https://127.0.0.1:10994/api/ws', resourceType: 'document' }),
    'non-loopable scheme': wsUpgrade({ url: 'ftp://127.0.0.1:10994/api/ws' }),
    'malformed url': wsUpgrade({ url: 'not a url' }),
    'missing details': null,
  };
  for (const [name, details] of Object.entries(cases)) {
    assert.equal(desktopTokenForRequest(details, STATE), null, name);
  }
});

test('no state means no injection — attach and configured-URL modes stay clean', () => {
  assert.equal(desktopTokenForRequest(wsUpgrade(), null), null);
  assert.equal(desktopTokenForRequest(wsUpgrade(), {}), null);
  assert.equal(desktopTokenForRequest(wsUpgrade(), { coreOrigin: 'http://127.0.0.1:10994' }), null);
  const headers = desktopRequestHeaders({}, wsUpgrade(), null);
  assert.equal(headers[DESKTOP_TOKEN_HEADER], undefined);
});

test('the port override moves the admitted origin with it', () => {
  const moved = { token: TOKEN, coreOrigin: 'http://127.0.0.1:23194' };
  assert.equal(desktopTokenForRequest(wsUpgrade({ url: 'ws://127.0.0.1:23194/api/ws' }), moved), TOKEN);
  assert.equal(desktopTokenForRequest(wsUpgrade(), moved), null);
});

test('existing header variants are stripped so a page cannot smuggle a second value', () => {
  const details = wsUpgrade();
  const headers = desktopRequestHeaders(
    { 'X-Nusashell-Desktop-Token': 'forged', 'x-NUSASHELL-DESKTOP-TOKEN': 'forged2', 'keep': 'me' },
    details,
    STATE,
  );
  const injected = Object.keys(headers).filter((name) => name.toLowerCase() === DESKTOP_TOKEN_HEADER.toLowerCase());
  assert.deepEqual(injected, [DESKTOP_TOKEN_HEADER]);
  assert.equal(headers[DESKTOP_TOKEN_HEADER], TOKEN);
  assert.equal(headers.keep, 'me');
  // The input object is never mutated.
});

test('non-qualifying requests keep their headers untouched', () => {
  const input = { 'x-custom': 'v' };
  const headers = desktopRequestHeaders(input, wsUpgrade({ resourceType: 'image' }), STATE);
  assert.deepEqual(headers, { 'x-custom': 'v' });
  assert.notEqual(headers, input);
});
