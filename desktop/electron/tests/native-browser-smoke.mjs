// Run under a desktop display (or xvfb-run on Linux). No live Core needed.
import assert from 'node:assert/strict';
import { spawn, execFileSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { once } from 'node:events';
import { mkdtemp, rm } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';

const [electron, ...flags] = process.argv.slice(2);
assert.ok(electron, 'Usage: node tests/native-browser-smoke.mjs /path/to/electron [flags]');
const electronRoot = resolve(import.meta.dirname, '..');
const tmp = await mkdtemp(join(tmpdir(), 'nusashell-native-smoke-'));
const evidence = process.env.NUSASHELL_NATIVE_SMOKE_CAPTURE_DIR;
const token = randomBytes(32).toString('hex');
const fixture = createServer((req, res) => {
  res.setHeader('Content-Type', 'text/html; charset=utf-8');
  if (req.url === '/redirect') {
    res.writeHead(302, { Location: '/room-state' }).end();
    return;
  }
  if (req.url === '/redirect-file') {
    res.writeHead(302, { Location: 'file:///native-browser-smoke.txt' }).end();
    return;
  }
  const page = (title, text) => `<!doctype html><html lang="en"><meta charset="utf-8"><title>${title}</title><main><h1>${title}</h1><p>${text}</p><a href="/room-state">Room state</a></main></html>`;
  if (req.url === '/seed') {
    res.setHeader('Set-Cookie', 'native-preview=room-a; Path=/; HttpOnly; SameSite=Strict');
    res.end(page('Native Browser Fixture', 'Rendered in a sandboxed Electron WebContentsView.'));
  } else if (req.url === '/room-state') {
    res.end(page('Room State', req.headers.cookie?.includes('native-preview=room-a') ? 'Room cookie present' : 'No room cookie'));
  } else {
    res.end(page('Desktop Shell Fixture', 'This is the separate Core UI window.'));
  }
});
fixture.listen(0, '127.0.0.1');
await once(fixture, 'listening');
const origin = `http://127.0.0.1:${fixture.address().port}`;
const child = spawn(electron, [...flags, electronRoot], {
  env: {
    ...process.env,
    NUSASHELL_ELECTRON_URL: process.env.NUSASHELL_NATIVE_SMOKE_CORE_URL ?? origin,
    NUSASHELL_ELECTRON_USER_DATA: tmp,
    NUSASHELL_ELECTRON_BROWSER_MCP_TOKEN: token,
  },
  stdio: ['ignore', 'pipe', 'pipe'],
});
let stdout = '';
let stderr = '';
child.stdout.setEncoding('utf8').on('data', (chunk) => { stdout += chunk; });
child.stderr.setEncoding('utf8').on('data', (chunk) => { stderr += chunk; });
const exited = once(child, 'exit');
exited.catch(() => {});
let endpoint;
try {
  for (let i = 0; i < 120 && !endpoint; i++) {
    if (child.exitCode !== null || child.signalCode !== null) break;
    endpoint = stdout.match(/native browser bridge: (http:\/\/127\.0\.0\.1:\d+\/mcp)/)?.[1];
    if (!endpoint) await Promise.race([delay(100), exited]);
  }
  assert.ok(endpoint, 'Electron did not advertise the private browser bridge');
  assert.ok(!stdout.includes(token) && !stderr.includes(token), 'Bridge credential must not reach logs');
  let id = 0;
  let version;
  const request = (message, headers = {}) => fetch(endpoint, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${token}`, 'Content-Type': 'application/json', Accept: 'application/json, text/event-stream',
      ...(version ? { 'MCP-Protocol-Version': version } : {}), ...headers,
    },
    body: JSON.stringify({ jsonrpc: '2.0', ...message }), signal: AbortSignal.timeout(25000),
  });
  async function rpc(method, params) {
    const response = await request({ id: ++id, method, params });
    assert.equal(response.status, 200);
    const reply = await response.json();
    assert.deepEqual(reply.error, undefined);
    assert.equal(reply.id, id);
    return reply.result;
  }
  async function call(operation, args, expectedError) {
    const result = await rpc('tools/call', { name: `native_browser_${operation}`, arguments: args });
    if (expectedError) {
      assert.equal(result.isError, true);
      assert.match(result.content[0].text, expectedError);
      return;
    }
    assert.notEqual(result.isError, true, JSON.stringify(result));
    return result.structuredContent ?? result.content;
  }
  assert.equal((await request({ method: 'ping' }, { Authorization: '' })).status, 401);
  assert.equal((await request({ method: 'ping' }, { Origin: origin })).status, 403);
  const initialized = await rpc('initialize', {
    protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 'electron-smoke', version: '1' },
  });
  version = initialized.protocolVersion;
  assert.equal(version, '2025-06-18');
  assert.equal((await request({ method: 'notifications/initialized' })).status, 202);
  assert.equal((await rpc('tools/list')).tools.length, 7);
  console.log(`MCP ${version}: initialize, initialized, list (7 tools); auth and Origin checks passed`);

  const roomId = 'room-a';
  await call('open', { roomId, url: 'file:///native-browser-smoke.txt' }, /^unsupported_url:/);
  const opened = await call('open', { roomId, url: `${origin}/seed` });
  const target = { roomId, tabId: opened.tabId };
  assert.equal(opened.title, 'Native Browser Fixture');
  assert.deepEqual((await call('list', { roomId })).tabs, [opened]);
  assert.match((await call('snapshot', target)).text, /heading "Native Browser Fixture"/);
  const [image] = await call('screenshot', target);
  const png = Buffer.from(image.data, 'base64');
  assert.equal(image.mimeType, 'image/png');
  assert.equal(png.subarray(0, 8).toString('hex'), '89504e470d0a1a0a');
  console.log(`Opened ${opened.title}; AX heading found; screenshot is ${png.readUInt32BE(16)}×${png.readUInt32BE(20)} PNG`);
  if (evidence) {
    // X11 capture of the actual native window, not a second Chromium renderer.
    const [window] = execFileSync('xdotool', ['search', '--onlyvisible', '--name', '^NusaShell Browser'], { encoding: 'utf8' }).trim().split('\n');
    execFileSync('magick', ['import', '-window', window, join(evidence, 'native-wide.png')]);
    execFileSync('xdotool', ['windowsize', '--sync', window, '480', '360']);
    await delay(350);
    execFileSync('magick', ['import', '-window', window, join(evidence, 'native-narrow.png')]);
    const [resized] = await call('screenshot', target);
    const resizedPng = Buffer.from(resized.data, 'base64');
    assert.equal(resizedPng.readUInt32BE(16), 480);
    assert.equal(resizedPng.readUInt32BE(20), 360);
    console.log('Native window and screenshot resized to 480×360');
  }
  assert.deepEqual((await call('list', { roomId: 'room-b' })).tabs, []);
  await call('show', { ...target, roomId: 'room-b' }, /^tab_not_found:/);
  const other = await call('open', { roomId: 'room-b', url: `${origin}/room-state` });
  assert.match((await call('snapshot', { roomId: 'room-b', tabId: other.tabId })).text, /No room cookie/);
  assert.equal((await call('navigate', { ...target, url: `${origin}/redirect` })).url, `${origin}/room-state`);
  assert.match((await call('snapshot', target)).text, /Room cookie present/);
  await call('navigate', { ...target, url: `${origin}/redirect-file` }, /^navigation_failed:/);
  await call('show', target);
  assert.deepEqual(await call('close', target), { closed: true });
  assert.deepEqual((await call('list', { roomId })).tabs, []);
  await call('snapshot', target, /^tab_not_found:/);
  console.log('Room cookies and tab lookup isolated; HTTP redirects work; file URLs rejected; closed tab released');

  // Leave room B's window open: quitting the shell must still stop the bridge.
  child.kill('SIGTERM');
  await exited;
  await assert.rejects(fetch(endpoint, { signal: AbortSignal.timeout(2000) }), (error) => error.cause?.code === 'ECONNREFUSED');
  console.log('Desktop shutdown with an open native tab closed the MCP listener');
} catch (error) {
  console.error(stdout.replaceAll(token, '[redacted]'), stderr.replaceAll(token, '[redacted]'));
  throw error;
} finally {
  if (child.exitCode === null && child.signalCode === null && child.pid !== undefined) {
    child.kill('SIGKILL');
    await exited.catch(() => {});
  }
  fixture.closeAllConnections();
  await new Promise((done) => fixture.close(done));
  await rm(tmp, { recursive: true, force: true });
}
