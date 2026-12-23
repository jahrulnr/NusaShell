// Why a page failed to load, in the owner's words.
import './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { loadErrorText } from '../lib/browsererror.js';

test('each load error names its host and what went wrong', () => {
  const url = 'http://app.test:8080/a?b=1';
  for (const [code, want] of [
    ['ERR_NAME_NOT_RESOLVED', 'No server was found at app.test:8080.'],
    ['ERR_NAME_RESOLUTION_FAILED', 'No server was found at app.test:8080.'],
    ['ERR_CONNECTION_REFUSED', 'app.test:8080 refused to connect.'],
    ['ERR_CONNECTION_TIMED_OUT', 'app.test:8080 took too long to respond.'],
    ['ERR_TIMED_OUT', 'app.test:8080 took too long to respond.'],
    ['ERR_INTERNET_DISCONNECTED', 'The browser has no internet connection.'],
    ['ERR_CERT_AUTHORITY_INVALID', "app.test:8080's certificate could not be verified."],
    ['ERR_HTTP_RESPONSE_CODE_FAILURE', 'app.test:8080 could not be loaded.'],
    ['ERR_FAILED', 'app.test:8080 could not be loaded.'],
  ]) assert.equal(loadErrorText({ url, code }), want, code);
  assert.equal(loadErrorText({ url: 'not a url', code: 'ERR_FAILED' }), 'not a url could not be loaded.');
});
