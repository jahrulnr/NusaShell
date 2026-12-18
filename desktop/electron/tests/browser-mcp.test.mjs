import assert from 'node:assert/strict';
import { randomBytes } from 'node:crypto';
import { request } from 'node:http';
import test from 'node:test';
import { BrowserToolError, startBrowserMCP } from '../src/browser-mcp.cjs';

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

test('private browser MCP negotiates the stateless JSON transport and advertises typed tools', async (t) => {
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
  assert.equal(list.reply.result.tools.length, 7);
  const open = list.reply.result.tools.find(({ name }) => name === 'native_browser_open');
  assert.deepEqual(open.inputSchema.required, ['roomId', 'url']);
  assert.equal(open.inputSchema.additionalProperties, false);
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
  assert.equal((await post(bridge.url, 'x'.repeat(16385))).status, 413);
  assert.equal((await post(bridge.url, '{')).reply.error.code, -32700);
  assert.equal((await post(bridge.url, [ping])).reply.error.code, -32600);
  assert.equal((await post(bridge.url, rpc('unknown'))).reply.error.code, -32601);
});

test('private browser MCP validates arguments before dispatch and preserves tool error and image types', async (t) => {
  const seen = [];
  const bridge = await startBrowserMCP({
    list(args) { seen.push(args); return { tabs: [] }; },
    show() { throw new BrowserToolError('tab_not_found: No native browser tab'); },
    screenshot() { return Buffer.from('png sample'); },
  }, token);
  t.after(() => bridge.close());
  const call = async (name, args) => (await post(bridge.url, rpc('tools/call', { name, arguments: args }))).reply;
  assert.equal((await call('native_browser_list', { roomId: 'bad room' })).result.isError, true);
  assert.equal((await call('native_browser_list', { roomId: 'r1', extra: 'value' })).result.isError, true);
  assert.equal((await call('native_browser_execute', {})).error.code, -32602);
  assert.deepEqual(seen, []);
  assert.deepEqual((await call('native_browser_list', { roomId: 'r1' })).result.structuredContent, { tabs: [] });
  assert.deepEqual(seen, [{ roomId: 'r1' }]);
  const target = { roomId: 'r1', tabId: 't1' };
  assert.match((await call('native_browser_show', target)).result.content[0].text, /^tab_not_found:/);
  assert.deepEqual((await call('native_browser_screenshot', target)).result.content, [
    { type: 'image', mimeType: 'image/png', data: Buffer.from('png sample').toString('base64') },
  ]);
  bridge.close();
  await assert.rejects(post(bridge.url, rpc('ping')), { code: 'ECONNREFUSED' });
});
