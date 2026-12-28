import assert from 'node:assert/strict';
import { randomBytes } from 'node:crypto';
import { request } from 'node:http';
import test from 'node:test';
import { BrowserToolError, startBrowserMCP, validateArguments } from '../src/browser-mcp.cjs';

const token = randomBytes(32).toString('hex');
const rpc = (method, params, id = 1) => ({ jsonrpc: '2.0', id, method, params });

function post(url, message, headers = {}, method = 'POST') {
  return new Promise((resolve, reject) => {
    const body = typeof message === 'string' ? message : JSON.stringify(message);
    const req = request(url, { method, headers: {
      Authorization: `Bearer ${token}`,
      'Content-Type': 'application/json',
      Accept: 'application/json, text/event-stream',
      ...headers,
    } }, async (res) => {
      try {
        const chunks = [];
        for await (const chunk of res) chunks.push(chunk);
        const text = Buffer.concat(chunks).toString();
        resolve({ status: res.statusCode, reply: text ? JSON.parse(text) : null });
      } catch (error) {
        reject(error);
      }
    });
    req.on('error', reject);
    // Use a separate write to exercise chunked body limits as well.
    if (body) req.write(body);
    req.end();
  });
}

test('validateArguments accepts valid input and rejects every schema violation', () => {
  const properties = {
    roomId: { type: 'string', minLength: 1, maxLength: 128, pattern: '^[A-Za-z0-9_-]+$' },
    count: { type: 'integer', minimum: 0, maximum: 10 },
    ratio: { type: 'number', minimum: 0, maximum: 1 },
    flag: { type: 'boolean' },
    kind: { type: 'string', enum: ['a', 'b'] },
  };
  const valid = { roomId: 'r1', count: 5, ratio: 0.5, flag: true, kind: 'a' };
  assert.equal(validateArguments(valid, properties), null);
  assert.match(validateArguments(null, properties), /must be an object/);
  assert.match(validateArguments([valid], properties), /must be an object/);
  assert.match(validateArguments({ ...valid, extra: 1 }, properties), /unknown argument "extra"/);
  assert.match(validateArguments({ roomId: 'r1' }, properties), /missing argument "count"/);
  assert.match(validateArguments({ ...valid, roomId: 'bad room' }, properties), /"roomId" has an invalid format/);
  assert.match(validateArguments({ ...valid, count: '5' }, properties), /"count" must be an integer/);
  assert.match(validateArguments({ ...valid, count: 5.5 }, properties), /"count" must be an integer/);
  assert.match(validateArguments({ ...valid, ratio: 'x' }, properties), /"ratio" must be a number/);
  assert.match(validateArguments({ ...valid, flag: 'yes' }, properties), /"flag" must be a boolean/);
  assert.match(validateArguments({ ...valid, count: 11 }, properties), /"count" must be at most 10/);
  assert.match(validateArguments({ ...valid, count: -1 }, properties), /"count" must be at least 0/);
  assert.match(validateArguments({ ...valid, ratio: 1.5 }, properties), /"ratio" must be at most 1/);
  assert.match(validateArguments({ ...valid, kind: 'c' }, properties), /"kind" must be one of a, b/);
});

test('private browser MCP negotiates the stateless JSON transport and advertises the 31 contract tools', async (t) => {
  const bridge = await startBrowserMCP({}, token);
  t.after(() => bridge.close());
  const initialized = await post(bridge.url, rpc('initialize', {
    protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 'test', version: '1' },
  }));
  assert.equal(initialized.status, 200);
  assert.equal(initialized.reply.result.protocolVersion, '2025-06-18');
  assert.deepEqual(initialized.reply.result.capabilities, { tools: {} });
  assert.deepEqual(await post(bridge.url, { jsonrpc: '2.0', method: 'notifications/initialized' }), { status: 202, reply: null });
  assert.deepEqual((await post(bridge.url, rpc('ping'))).reply.result, {});
  const list = await post(bridge.url, rpc('tools/list'), { 'MCP-Protocol-Version': '2025-06-18' });
  const names = list.reply.result.tools.map(({ name }) => name).sort();
  assert.deepEqual(names, [
    'native_browser_add_init_script', 'native_browser_auth_answer', 'native_browser_close',
    'native_browser_device', 'native_browser_evaluate', 'native_browser_fetch_answer',
    'native_browser_fetch_disable', 'native_browser_fetch_enable', 'native_browser_fetch_wait',
    'native_browser_history', 'native_browser_icon', 'native_browser_identity', 'native_browser_insert_text',
    'native_browser_key_event', 'native_browser_list', 'native_browser_mouse', 'native_browser_nav_drain',
    'native_browser_navigate', 'native_browser_net_drain', 'native_browser_open',
    'native_browser_profile_apply', 'native_browser_profile_clear', 'native_browser_reload',
    'native_browser_remove_init_script', 'native_browser_screenshot', 'native_browser_show',
    'native_browser_state', 'native_browser_stop', 'native_browser_trust_certificate',
    'native_browser_wheel', 'native_desktop_notify',
  ]);
  const open = list.reply.result.tools.find(({ name }) => name === 'native_browser_open');
  assert.deepEqual(open.inputSchema.required, ['roomId', 'profile']);
  assert.equal(open.inputSchema.properties.profile.pattern, '^[A-Za-z0-9_-]+$');
  assert.equal(open.inputSchema.properties.profile.maxLength, 64);
  const apply = list.reply.result.tools.find(({ name }) => name === 'native_browser_profile_apply');
  assert.deepEqual(apply.inputSchema.required, ['roomId', 'tabId', 'proxy', 'extensions']);
  assert.equal(apply.inputSchema.properties.proxy.maxLength, 512);
  assert.equal(apply.inputSchema.properties.extensions.type, 'array');
  assert.equal(apply.inputSchema.properties.extensions.maxItems, 16);
  const identity = list.reply.result.tools.find(({ name }) => name === 'native_browser_identity');
  assert.deepEqual(identity.inputSchema.required, ['roomId', 'tabId', 'userAgent', 'locale', 'timezone']);
  assert.equal(identity.inputSchema.properties.userAgent.maxLength, 512);
  assert.equal(identity.inputSchema.properties.locale.maxLength, 64);
  assert.equal(identity.inputSchema.properties.timezone.maxLength, 64);
  const clear = list.reply.result.tools.find(({ name }) => name === 'native_browser_profile_clear');
  assert.deepEqual(clear.inputSchema.required, ['profile']);
  assert.equal(clear.inputSchema.properties.profile.pattern, '^[A-Za-z0-9_-]+$');
  const notify = list.reply.result.tools.find(({ name }) => name === 'native_desktop_notify');
  assert.deepEqual(notify.inputSchema.required, ['title', 'body']);
  assert.equal(notify.inputSchema.properties.title.minLength, 1);
  assert.equal(notify.inputSchema.properties.title.maxLength, 256);
  assert.equal(notify.inputSchema.properties.body.maxLength, 4096);
  assert.equal(open.inputSchema.additionalProperties, false);
  const mouse = list.reply.result.tools.find(({ name }) => name === 'native_browser_mouse');
  assert.deepEqual(mouse.inputSchema.properties.type.enum, ['move', 'press', 'release']);
  assert.equal(mouse.inputSchema.properties.clickCount.maximum, 3);
  const device = list.reply.result.tools.find(({ name }) => name === 'native_browser_device');
  assert.equal(device.inputSchema.properties.dpr.type, 'number');
  assert.equal(device.inputSchema.properties.userAgent.maxLength, 512);
  assert.equal(device.inputSchema.properties.responsive.type, 'boolean');
  assert.deepEqual(device.inputSchema.required,
    ['roomId', 'tabId', 'width', 'height', 'dpr', 'mobile', 'touch', 'userAgent', 'responsive', 'zoom']);
  const shot = list.reply.result.tools.find(({ name }) => name === 'native_browser_screenshot');
  assert.deepEqual(shot.inputSchema.properties.format.enum, ['png', 'jpeg']);
  const addInit = list.reply.result.tools.find(({ name }) => name === 'native_browser_add_init_script');
  assert.equal(addInit.inputSchema.properties.source.maxLength, 131072);
  assert.equal(addInit.inputSchema.properties.runImmediately.type, 'boolean');
  assert.deepEqual(addInit.inputSchema.required, ['roomId', 'tabId', 'source', 'runImmediately']);
  const removeInit = list.reply.result.tools.find(({ name }) => name === 'native_browser_remove_init_script');
  assert.equal(removeInit.inputSchema.properties.identifier.maxLength, 128);
  assert.deepEqual(removeInit.inputSchema.required, ['roomId', 'tabId', 'identifier']);
  const drain = list.reply.result.tools.find(({ name }) => name === 'native_browser_net_drain');
  assert.equal(drain.inputSchema.properties.after.maximum, 9007199254740991);
  assert.equal(drain.inputSchema.properties.limit.maximum, 500);
  assert.deepEqual(drain.inputSchema.required, ['roomId', 'tabId', 'after', 'limit']);
  const navDrain = list.reply.result.tools.find(({ name }) => name === 'native_browser_nav_drain');
  assert.equal(navDrain.inputSchema.properties.after.maximum, 9007199254740991);
  assert.equal(navDrain.inputSchema.properties.limit.maximum, 500);
  assert.deepEqual(navDrain.inputSchema.required, ['roomId', 'tabId', 'after', 'limit']);
  const evaluateTool = list.reply.result.tools.find(({ name }) => name === 'native_browser_evaluate');
  assert.deepEqual(evaluateTool.inputSchema.required, ['roomId', 'tabId', 'expression', 'awaitPromise', 'live']);
  assert.equal(evaluateTool.inputSchema.properties.live.type, 'boolean');
  const fetchEnable = list.reply.result.tools.find(({ name }) => name === 'native_browser_fetch_enable');
  assert.deepEqual(fetchEnable.inputSchema.required, ['roomId', 'tabId', 'responseStage']);
  assert.equal(fetchEnable.inputSchema.properties.responseStage.type, 'boolean');
  const fetchWait = list.reply.result.tools.find(({ name }) => name === 'native_browser_fetch_wait');
  assert.deepEqual(fetchWait.inputSchema.required, ['roomId', 'tabId', 'timeoutMs']);
  assert.equal(fetchWait.inputSchema.properties.timeoutMs.minimum, 0);
  assert.equal(fetchWait.inputSchema.properties.timeoutMs.maximum, 1000);
  const fetchAnswer = list.reply.result.tools.find(({ name }) => name === 'native_browser_fetch_answer');
  assert.deepEqual(fetchAnswer.inputSchema.required, ['roomId', 'tabId', 'requestId', 'action']);
  const reload = list.reply.result.tools.find(({ name }) => name === 'native_browser_reload');
  assert.deepEqual(reload.inputSchema.required, ['roomId', 'tabId', 'hard', 'wait']);
  const navigateTool = list.reply.result.tools.find(({ name }) => name === 'native_browser_navigate');
  assert.deepEqual(navigateTool.inputSchema.required, ['roomId', 'tabId', 'url', 'wait']);
  assert.equal(fetchAnswer.inputSchema.properties.requestId.maxLength, 128);
  assert.equal(fetchAnswer.inputSchema.properties.requestId.pattern, undefined);
  assert.deepEqual(fetchAnswer.inputSchema.properties.action.enum, ['fulfill', 'fail', 'continue', 'continueResponse']);
  assert.equal(fetchAnswer.inputSchema.properties.status.minimum, 100);
  assert.equal(fetchAnswer.inputSchema.properties.status.maximum, 599);
  assert.equal(fetchAnswer.inputSchema.properties.bodyBase64.maxLength, 5592408);
  assert.equal(fetchAnswer.inputSchema.properties.headers.type, 'object');
  assert.equal(fetchAnswer.inputSchema.properties.responseHeaders.type, 'array');
  assert.equal(fetchAnswer.inputSchema.properties.responseHeaders.items.type, 'object');
  assert.ok(fetchAnswer.inputSchema.properties.errorReason.enum.includes('BlockedByClient'));
  assert.equal(fetchAnswer.inputSchema.properties.errorReason.enum.length, 14);
});

test('private browser MCP rejects unauthorized origins, hosts, and unsupported request shapes', async (t) => {
  await assert.rejects(startBrowserMCP({}, 'short'), /64-character/);
  const bridge = await startBrowserMCP({}, token);
  t.after(() => bridge.close());
  const ping = rpc('ping');
  assert.equal(new URL(bridge.url).hostname, '127.0.0.1');
  assert.equal((await post(bridge.url, ping, { Authorization: '' })).status, 401);
  assert.equal((await post(bridge.url, ping, { Authorization: `Bearer ${'x'.repeat(64)}` })).status, 401);
  assert.equal((await post(bridge.url, ping, { Origin: 'null' })).status, 403);
  assert.equal((await post(bridge.url, ping, { Host: 'localhost' })).status, 403);
  assert.equal((await post(bridge.url, ping, { 'MCP-Protocol-Version': '2024-11-05' })).status, 400);
  assert.equal((await post(bridge.url, ping, { 'Content-Type': 'text/plain' })).status, 415);
  assert.equal((await post(bridge.url, undefined, {}, 'GET')).status, 405);
  assert.equal((await post(`${bridge.url}/not-mcp`, ping)).status, 404);
  assert.equal((await post(bridge.url, 'x'.repeat(7 * 1024 * 1024))).status, 413);
  // The bound rose to 6 MiB for fulfill bodies: a 5 MiB body reaches
  // dispatch, not 413, and an oversize declared length fails up front.
  assert.equal((await post(bridge.url, `{"pad":"${'x'.repeat(5 * 1024 * 1024)}"}`)).reply.error.code, -32600);
  assert.equal((await post(bridge.url, '{}', { 'Content-Length': String(7 * 1024 * 1024) })).status, 413);
  assert.equal((await post(bridge.url, '{')).reply.error.code, -32700);
  assert.equal((await post(bridge.url, [ping])).reply.error.code, -32600);
  assert.equal((await post(bridge.url, rpc('unknown'))).reply.error.code, -32601);
});

test('tools/call validates every tool\'s arguments before dispatch', async (t) => {
  const seen = [];
  const record = (name, value) => (args) => { seen.push(name); return value; };
  const browser = {
    list: record('list', { tabs: [] }),
    state: record('state', { page: {} }),
    evaluate: record('evaluate', { value: 1 }),
    addInitScript: record('addInitScript', { identifier: 'init-1' }),
    removeInitScript: record('removeInitScript', { removed: true }),
    netDrain: record('netDrain', { events: [], last: 0, dropped: 0 }),
    navDrain: record('navDrain', { events: [], last: 0, dropped: 0 }),
    mouse: record('mouse', { page: {} }),
    history: record('history', { page: {} }),
    device: record('device', { page: {} }),
    screenshot: record('screenshot', { data: Buffer.from('jpeg'), mimeType: 'image/jpeg' }),
    fetchEnable: record('fetchEnable', { enabled: true }),
    fetchDisable: record('fetchDisable', { enabled: false }),
    fetchWait: record('fetchWait', { request: null }),
    fetchAnswer: record('fetchAnswer', { answered: true }),
    profileApply: record('profileApply', { applied: ['proxy'], notApplied: [] }),
    identity: record('identity', { page: {} }),
    profileClear: record('profileClear', { cleared: true }),
    notify: record('notify', { shown: true }),
  };
  const bridge = await startBrowserMCP(browser, token);
  t.after(() => bridge.close());
  const call = async (name, args) => (await post(bridge.url, rpc('tools/call', { name, arguments: args }))).reply;
  const invalid = async (name, args, pattern) => {
    const reply = await call(name, args);
    assert.equal(reply.result.isError, true, `${name} should fail`);
    assert.match(reply.result.content[0].text, pattern);
  };
  const tab = { roomId: 'r1', tabId: 't1' };
  await invalid('native_browser_list', { roomId: 'r1', extra: 1 }, /invalid_arguments: unknown argument "extra"/);
  await invalid('native_browser_list', {}, /invalid_arguments: missing argument "roomId"/);
  await invalid('native_browser_list', { roomId: 'bad room' }, /invalid_arguments: "roomId" has an invalid format/);
  await invalid('native_browser_open', { roomId: 'r1' }, /invalid_arguments: missing argument "profile"/);
  await invalid('native_browser_open', { roomId: 'r1', url: 'https://x.test', profile: 'work' }, /invalid_arguments: unknown argument "url"/);
  await invalid('native_browser_open', { roomId: 'r1', profile: '' }, /invalid_arguments: "profile" must be at least 1/);
  await invalid('native_browser_open', { roomId: 'r1', profile: 'a/b' }, /invalid_arguments: "profile" has an invalid format/);
  await invalid('native_browser_open', { roomId: 'r1', profile: '../x' }, /invalid_arguments: "profile" has an invalid format/);
  await invalid('native_browser_open', { roomId: 'r1', profile: 'x'.repeat(65) }, /invalid_arguments: "profile" must be at most 64/);
  await invalid('native_browser_identity', { ...tab, userAgent: '', locale: '' }, /invalid_arguments: missing argument "timezone"/);
  await invalid('native_browser_identity', { ...tab, userAgent: 'x'.repeat(513), locale: '', timezone: '' }, /invalid_arguments: "userAgent" must be at most 512/);
  await invalid('native_browser_identity', { ...tab, userAgent: '', locale: 'x'.repeat(65), timezone: '' }, /invalid_arguments: "locale" must be at most 64/);
  await invalid('native_browser_identity', { ...tab, userAgent: '', locale: '', timezone: 'x'.repeat(65) }, /invalid_arguments: "timezone" must be at most 64/);
  await invalid('native_browser_profile_apply', { ...tab, proxy: 'x'.repeat(513), extensions: [] }, /invalid_arguments: "proxy" must be at most 512/);
  await invalid('native_browser_profile_apply', { ...tab, proxy: '', extensions: 'x' }, /invalid_arguments: "extensions" must be an array/);
  await invalid('native_browser_profile_apply', { ...tab, proxy: '', extensions: Array.from({ length: 17 }, () => '/x') }, /invalid_arguments: "extensions" must have at most 16 items/);
  await invalid('native_browser_profile_apply', { ...tab, proxy: '', extensions: [''] }, /invalid_arguments: "extensions" items must be at least 1/);
  await invalid('native_browser_profile_apply', { ...tab, proxy: '', extensions: ['x'.repeat(4097)] }, /invalid_arguments: "extensions" items must be at most 4096/);
  await invalid('native_browser_profile_apply', { ...tab, proxy: '', extensions: [7] }, /invalid_arguments: "extensions" items must be strings/);
  await invalid('native_browser_profile_clear', tab, /invalid_arguments: unknown argument "roomId"/);
  await invalid('native_browser_profile_clear', { profile: '' }, /invalid_arguments: "profile" must be at least 1/);
  await invalid('native_browser_profile_clear', { profile: 'a/b' }, /invalid_arguments: "profile" has an invalid format/);
  await invalid('native_browser_profile_clear', { profile: 'x'.repeat(65) }, /invalid_arguments: "profile" must be at most 64/);
  await invalid('native_browser_evaluate', { ...tab, expression: '', awaitPromise: true, live: false }, /"expression" must be at least 1/);
  await invalid('native_browser_evaluate', { ...tab, expression: 'x'.repeat(65537), awaitPromise: true, live: false }, /"expression" must be at most 65536/);
  await invalid('native_browser_evaluate', { ...tab, expression: '1', awaitPromise: 'yes', live: false }, /"awaitPromise" must be a boolean/);
  await invalid('native_browser_evaluate', { ...tab, expression: '1', awaitPromise: false }, /missing argument "live"/);
  await invalid('native_browser_evaluate', { ...tab, expression: '1', awaitPromise: false, live: 'yes' }, /"live" must be a boolean/);
  await invalid('native_browser_mouse', { ...tab, type: 'click', x: 1, y: 1, button: 'left', clickCount: 1 }, /"type" must be one of move, press, release/);
  await invalid('native_browser_mouse', { ...tab, type: 'press', x: -1, y: 1, button: 'left', clickCount: 1 }, /"x" must be at least 0/);
  await invalid('native_browser_mouse', { ...tab, type: 'press', x: 1, y: 1, button: 'left', clickCount: 4 }, /"clickCount" must be at most 3/);
  await invalid('native_browser_wheel', { ...tab, x: 1, y: 1, deltaX: 0, deltaY: 10001 }, /"deltaY" must be at most 10000/);
  await invalid('native_browser_history', { ...tab, delta: 0 }, /"delta" must be one of -1, 1/);
  await invalid('native_browser_history', { ...tab, delta: -2 }, /"delta" must be one of -1, 1/);
  await invalid('native_browser_navigate', { ...tab, url: 'https://x.test/' }, /invalid_arguments: missing argument "wait"/);
  await invalid('native_browser_device', { ...tab, width: 0, height: 480, dpr: 1, mobile: false, touch: false, userAgent: '' }, /"width" must be at least 1/);
  await invalid('native_browser_device', { ...tab, width: 320, height: 480, dpr: 8.1, mobile: true, touch: true, userAgent: '' }, /"dpr" must be at most 8/);
  await invalid('native_browser_device', { ...tab, width: 320, height: 480, dpr: 1, mobile: false, touch: false, userAgent: 'x'.repeat(513) }, /"userAgent" must be at most 512/);
  await invalid('native_browser_key_event', { ...tab, type: 'down', key: 'a', code: 'KeyA', text: '', windowsVirtualKeyCode: 65, modifiers: 0 }, /"type" must be one of keyDown, keyUp, char/);
  await invalid('native_browser_key_event', { ...tab, type: 'keyDown', key: 'a', code: 'KeyA', text: '', windowsVirtualKeyCode: 256, modifiers: 0 }, /"windowsVirtualKeyCode" must be at most 255/);
  await invalid('native_browser_insert_text', { ...tab, text: '' }, /"text" must be at least 1/);
  await invalid('native_browser_add_init_script', { ...tab, source: '', runImmediately: true }, /"source" must be at least 1/);
  await invalid('native_browser_add_init_script', { ...tab, source: 'x'.repeat(131073), runImmediately: true }, /"source" must be at most 131072/);
  await invalid('native_browser_add_init_script', { ...tab, source: '1', runImmediately: 'yes' }, /"runImmediately" must be a boolean/);
  await invalid('native_browser_remove_init_script', { ...tab, identifier: '' }, /"identifier" must be at least 1/);
  await invalid('native_browser_remove_init_script', { ...tab, identifier: 'x'.repeat(129) }, /"identifier" must be at most 128/);
  await invalid('native_browser_net_drain', { ...tab, after: -1, limit: 10 }, /"after" must be at least 0/);
  await invalid('native_browser_net_drain', { ...tab, after: 9007199254740992, limit: 10 }, /"after" must be at most 9007199254740991/);
  await invalid('native_browser_net_drain', { ...tab, after: 0, limit: 0 }, /"limit" must be at least 1/);
  await invalid('native_browser_net_drain', { ...tab, after: 0, limit: 501 }, /"limit" must be at most 500/);
  await invalid('native_browser_nav_drain', { ...tab, after: -1, limit: 10 }, /"after" must be at least 0/);
  await invalid('native_browser_nav_drain', { ...tab, after: 9007199254740992, limit: 10 }, /"after" must be at most 9007199254740991/);
  await invalid('native_browser_nav_drain', { ...tab, after: 0, limit: 0 }, /"limit" must be at least 1/);
  await invalid('native_browser_nav_drain', { ...tab, after: 0, limit: 501 }, /"limit" must be at most 500/);
  await invalid('native_browser_screenshot', { ...tab, format: 'gif' }, /"format" must be one of png, jpeg/);
  await invalid('native_browser_fetch_enable', { ...tab, responseStage: 'yes' }, /"responseStage" must be a boolean/);
  await invalid('native_browser_fetch_wait', { ...tab, timeoutMs: -1 }, /"timeoutMs" must be at least 0/);
  await invalid('native_browser_fetch_wait', { ...tab, timeoutMs: 1001 }, /"timeoutMs" must be at most 1000/);
  await invalid('native_browser_fetch_wait', { ...tab, timeoutMs: 1.5 }, /"timeoutMs" must be an integer/);
  await invalid('native_browser_fetch_answer', { ...tab, requestId: '', action: 'continue' }, /"requestId" must be at least 1/);
  await invalid('native_browser_fetch_answer', { ...tab, requestId: 'r', action: 'block' }, /"action" must be one of fulfill, fail, continue, continueResponse/);
  await invalid('native_browser_fetch_answer', { ...tab, requestId: 'r', action: 'fail', errorReason: 'Bogus' }, /"errorReason" must be one of/);
  await invalid('native_browser_fetch_answer', { ...tab, requestId: 'r', action: 'fulfill', status: 99 }, /"status" must be at least 100/);
  await invalid('native_browser_fetch_answer', { ...tab, requestId: 'r', action: 'fulfill', status: 600 }, /"status" must be at most 599/);
  await invalid('native_browser_fetch_answer', { ...tab, requestId: 'r', action: 'fulfill', bodyBase64: 'x'.repeat(5592409) }, /"bodyBase64" must be at most 5592408/);
  await invalid('native_browser_fetch_answer', { ...tab, requestId: 'r', action: 'continue', headers: 'nope' }, /"headers" must be an object/);
  await invalid('native_browser_fetch_answer', { ...tab, requestId: 'r', action: 'continue', headers: { a: 1 } }, /"headers" values must be strings/);
  await invalid('native_browser_fetch_answer', { ...tab, requestId: 'r', action: 'continueResponse', responseHeaders: { a: 'b' } }, /"responseHeaders" must be an array/);
  await invalid('native_browser_fetch_answer', { ...tab, requestId: 'r', action: 'continueResponse', responseHeaders: [{ name: 'a' }] }, /"responseHeaders" items must be \{ name, value \} strings/);
  await invalid('native_browser_fetch_answer', { ...tab, requestId: 'r', action: 'continueResponse', responseHeaders: [{ name: 'a', value: 1 }] }, /"responseHeaders" items must be \{ name, value \} strings/);
  await invalid('native_browser_fetch_answer', { ...tab, requestId: 'r', action: 'continue', extra: 1 }, /unknown argument "extra"/);
  await invalid('native_browser_reload', tab, /invalid_arguments: missing argument "hard"/);
  await invalid('native_browser_reload', { ...tab, hard: false }, /invalid_arguments: missing argument "wait"/);
  await invalid('native_browser_reload', { ...tab, wait: false }, /invalid_arguments: missing argument "hard"/);
  await invalid('native_browser_reload', { ...tab, hard: 'yes', wait: false }, /invalid_arguments: "hard" must be a boolean/);
  await invalid('native_browser_reload', { ...tab, hard: false, wait: 'yes' }, /invalid_arguments: "wait" must be a boolean/);
  assert.deepEqual(seen, []);

  assert.deepEqual((await call('native_browser_list', { roomId: 'r1' })).result.structuredContent, { tabs: [] });
  assert.deepEqual((await call('native_browser_evaluate', { ...tab, expression: '1+1', awaitPromise: false, live: false })).result.structuredContent, { value: 1 });
  assert.deepEqual((await call('native_browser_nav_drain', { ...tab, after: 0, limit: 10 })).result.structuredContent, { events: [], last: 0, dropped: 0 });
  const shot = await call('native_browser_screenshot', { ...tab, format: 'jpeg' });
  assert.equal(shot.result.content[0].mimeType, 'image/jpeg');
  assert.equal(shot.result.content[0].data, Buffer.from('jpeg').toString('base64'));
  assert.deepEqual((await call('native_browser_fetch_enable', { ...tab, responseStage: false })).result.structuredContent, { enabled: true });
  assert.deepEqual((await call('native_browser_fetch_disable', tab)).result.structuredContent, { enabled: false });
  assert.deepEqual((await call('native_browser_fetch_wait', { ...tab, timeoutMs: 0 })).result.structuredContent, { request: null });
  // A requestId is opaque bridge text — dots and dashes are legal.
  assert.deepEqual((await call('native_browser_fetch_answer', { ...tab, requestId: 'f1-abc.def', action: 'continue' })).result.structuredContent, { answered: true });
  // Headers are never cut or counted: a 5000-char value and 80 entries
  // pass, and a response header list of {name, value} pairs passes too.
  const wideHeaders = Object.fromEntries(Array.from({ length: 80 }, (_, i) => [`h${i}`, i === 0 ? 'x'.repeat(5000) : 'v']));
  assert.deepEqual((await call('native_browser_fetch_answer', {
    ...tab, requestId: 'r', action: 'continue', headers: wideHeaders,
  })).result.structuredContent, { answered: true });
  assert.deepEqual((await call('native_browser_fetch_answer', {
    ...tab, requestId: 'r', action: 'continueResponse',
    responseHeaders: [{ name: 'Set-Cookie', value: 'a=1' }, { name: 'Set-Cookie', value: 'b=2' }],
  })).result.structuredContent, { answered: true });
  assert.deepEqual((await call('native_browser_profile_apply', { ...tab, proxy: '', extensions: [] })).result.structuredContent, { applied: ['proxy'], notApplied: [] });
  assert.deepEqual((await call('native_browser_identity', { ...tab, userAgent: '', locale: '', timezone: '' })).result.structuredContent, { page: {} });
  assert.deepEqual((await call('native_browser_profile_clear', { profile: 'work' })).result.structuredContent, { cleared: true });
  assert.deepEqual((await call('native_desktop_notify', { title: 'T', body: 'B' })).result.structuredContent, { shown: true });
  assert.deepEqual(seen, ['list', 'evaluate', 'navDrain', 'screenshot', 'fetchEnable', 'fetchDisable', 'fetchWait', 'fetchAnswer',
    'fetchAnswer', 'fetchAnswer', 'profileApply', 'identity', 'profileClear', 'notify']);
  await invalid('native_desktop_notify', { title: '', body: 'B' }, /"title" must be at least 1/);
  await invalid('native_desktop_notify', { title: 'x'.repeat(257), body: 'B' }, /"title" must be at most 256/);
  await invalid('native_desktop_notify', { title: 'T', body: 'x'.repeat(4097) }, /"body" must be at most 4096/);
});

test('tool errors keep their code, the removed snapshot is unknown, and unexpected failures are browser_failed', async (t) => {
  const browser = {};
  const bridge = await startBrowserMCP(browser, token);
  t.after(() => bridge.close());
  const call = async (name, args = { roomId: 'r1', tabId: 't1' }) =>
    (await post(bridge.url, rpc('tools/call', { name, arguments: args }))).reply;
  const fail = async (error) => {
    browser.state = () => { throw error; };
    const reply = await call('native_browser_state');
    assert.equal(reply.result.isError, true);
    return reply.result.content[0].text;
  };
  assert.match(await fail(new BrowserToolError('tab_busy: Wait for the native tab to finish')), /^tab_busy:/);
  assert.match(await fail(new BrowserToolError('tab_not_found: No native browser tab with that ID in this room')), /^tab_not_found:/);
  assert.match(await fail(new BrowserToolError('no_history_entry: The native tab has no history entry in that direction')), /^no_history_entry:/);
  assert.match(await fail(new BrowserToolError('js_exception: Error: boom')), /^js_exception:/);
  assert.match(await fail(new Error('kaput')), /^browser_failed:/);
  const removed = await call('native_browser_snapshot');
  assert.equal(removed.error.code, -32602);
  assert.equal(removed.error.message, 'Unknown tool');
});

// #381: Core's cancel omits username and password entirely — the schema
// marks them optional so the call reaches authAnswer instead of failing
// validation, and the answer comes back { answered: true }.
test('auth_answer cancel reaches the bridge with exactly Core\'s keys', async (t) => {
  const seen = [];
  const browser = {
    authAnswer: (args) => { seen.push(args); return { answered: true }; },
  };
  const bridge = await startBrowserMCP(browser, token);
  t.after(() => bridge.close());
  const list = await post(bridge.url, rpc('tools/list'), { 'MCP-Protocol-Version': '2025-06-18' });
  const auth = list.reply.result.tools.find(({ name }) => name === 'native_browser_auth_answer');
  assert.deepEqual(auth.inputSchema.required, ['roomId', 'tabId', 'id', 'cancel']);
  const reply = await post(bridge.url, rpc('tools/call', {
    name: 'native_browser_auth_answer',
    arguments: { roomId: 'r1', tabId: 't1', id: '0123456789abcdef', cancel: true },
  }));
  assert.equal(reply.reply.result.isError, undefined);
  assert.deepEqual(reply.reply.result.structuredContent, { answered: true });
  assert.deepEqual(seen, [{ roomId: 'r1', tabId: 't1', id: '0123456789abcdef', cancel: true }]);
});
