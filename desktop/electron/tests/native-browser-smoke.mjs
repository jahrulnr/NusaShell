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
const child = spawn(electron, [...flags, '--remote-debugging-port=0', electronRoot], {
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

// DevTools gives the harness the same Runtime.evaluate the shell's own
// probe runs, plus Input.dispatchMouseEvent for hit-testing the placed
// view — the test owns no preload, so CDP is the only page-side channel.
function cdpCall(wsURL, method, params = {}, timeoutMs = 10000) {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(wsURL);
    const id = 1;
    const timer = setTimeout(() => {
      ws.close();
      reject(new Error(`cdp ${method} timeout`));
    }, timeoutMs);
    ws.onopen = () => ws.send(JSON.stringify({ id, method, params }));
    ws.onmessage = (event) => {
      let msg;
      try { msg = JSON.parse(event.data); } catch { return; }
      if (msg.id !== id) return;
      clearTimeout(timer);
      ws.close();
      if (msg.error) reject(new Error(`cdp ${method}: ${msg.error.message}`));
      else resolve(msg.result);
    };
    ws.onerror = () => {
      clearTimeout(timer);
      reject(new Error(`cdp ${method} transport error`));
    };
  });
}

const cdpEvaluate = (wsURL, expression) => cdpCall(wsURL, 'Runtime.evaluate', { expression, returnByValue: true })
  .then((result) => {
    if (result?.exceptionDetails) throw new Error(`evaluate failed: ${result.exceptionDetails.text}`);
    return result?.result?.value;
  });

const cdpTargets = async (browserWS) => {
  const url = new URL(browserWS);
  url.protocol = 'http:';
  url.pathname = '/json/list';
  url.search = '';
  url.hash = '';
  const res = await fetch(url);
  assert.equal(res.status, 200, `DevTools target list -> HTTP ${res.status}`);
  return res.json();
};

async function until(fn, timeoutMs = 10000) {
  const deadline = Date.now() + timeoutMs;
  let last;
  while (Date.now() < deadline) {
    try {
      const value = await fn();
      if (value) return value;
    } catch (error) {
      last = error;
    }
    await delay(100);
  }
  throw new Error(`timed out${last ? ` (${last.message || last})` : ''}`);
}

let endpoint;
try {
  for (let i = 0; i < 120 && !endpoint; i++) {
    if (child.exitCode !== null || child.signalCode !== null) break;
    endpoint = stdout.match(/native browser bridge: (http:\/\/127\.0\.0\.1:\d+\/mcp)/)?.[1];
    if (!endpoint) await Promise.race([delay(100), exited]);
  }
  assert.ok(endpoint, 'Electron did not advertise the private browser bridge');
  const cdpWS = (stdout + stderr).match(/DevTools listening on (ws:\/\/\S+)/)?.[1];
  assert.ok(cdpWS, 'Electron did not expose a DevTools endpoint');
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

  // The slot contract: the shell probes the main window for
  // [data-native-browser-slot] every 100 ms and places the matching
  // tab's view over it. The test owns no preload, so it injects the
  // slot over CDP — the same Runtime.evaluate the probe itself runs.
  const rect = { x: 100, y: 80, width: 640, height: 480 };
  const cdpPage = async (pathname) => {
    const page = (await cdpTargets(cdpWS)).find((t) => t.type === 'page' && (() => {
      try { return new URL(t.url).pathname === pathname; } catch { return false; }
    })());
    assert.ok(page, `no DevTools page target at ${pathname}`);
    return page;
  };
  const mainPage = await cdpPage('/');
  const tabPage = await cdpPage('/seed');
  const viewState = (wsURL) => cdpEvaluate(wsURL,
    '({ state: document.visibilityState, w: innerWidth, h: innerHeight })');
  const injectSlot = (conversationId, tabId) => cdpEvaluate(mainPage.webSocketDebuggerUrl, `(() => {
    document.querySelectorAll('[data-native-browser-slot]').forEach((el) => el.remove());
    const slot = document.createElement('div');
    slot.setAttribute('data-native-browser-slot', '');
    slot.setAttribute('data-conversation-id', ${JSON.stringify(conversationId)});
    slot.setAttribute('data-tab-id', ${JSON.stringify(tabId)});
    slot.style.cssText = 'position:fixed;left:${rect.x}px;top:${rect.y}px;width:${rect.width}px;height:${rect.height}px;z-index:2147483647;';
    document.body.appendChild(slot);
    return true;
  })()`);
  await injectSlot(roomId, opened.tabId);
  const placed = await until(async () => {
    const state = await viewState(tabPage.webSocketDebuggerUrl);
    return state.state === 'visible' && state.w === rect.width && state.h === rect.height ? state : null;
  });
  assert.deepEqual(placed, { state: 'visible', w: rect.width, h: rect.height });
  // The view's x/y offset inside the window is not observable from page
  // JS (screenX reports the top-level window for every view, and CDP
  // input bypasses native view hit-testing); the bounds math is unit
  // tested in native-browser.test.mjs and setBounds applies it verbatim.

  // A covering element over the slot hides the view; removing it shows
  // the view again on the next probe tick.
  await cdpEvaluate(mainPage.webSocketDebuggerUrl, `(() => {
    const cover = document.createElement('div');
    cover.setAttribute('data-smoke-cover', '');
    cover.style.cssText = 'position:fixed;left:${rect.x}px;top:${rect.y}px;width:${rect.width}px;height:${rect.height}px;z-index:2147483647;';
    document.body.appendChild(cover);
    return true;
  })()`);
  await until(async () => (await viewState(tabPage.webSocketDebuggerUrl)).state === 'hidden' ? true : null);
  await cdpEvaluate(mainPage.webSocketDebuggerUrl,
    'document.querySelectorAll("[data-smoke-cover]").forEach((el) => el.remove()); true');
  await until(async () => (await viewState(tabPage.webSocketDebuggerUrl)).state === 'visible' ? true : null);
  console.log(`Slot placement verified: ${rect.width}×${rect.height} view shown, covered slot hides it`);

  const [image] = await call('screenshot', target);
  const png = Buffer.from(image.data, 'base64');
  assert.equal(image.mimeType, 'image/png');
  assert.equal(png.subarray(0, 8).toString('hex'), '89504e470d0a1a0a');
  console.log(`Opened ${opened.title}; AX heading found; screenshot is ${png.readUInt32BE(16)}×${png.readUInt32BE(20)} PNG`);
  if (evidence) {
    // X11 capture of the desktop main window — the tab view is composited
    // inside it, above the shell page.
    const [window] = execFileSync('xdotool', ['search', '--onlyvisible', '--pid', String(child.pid)], { encoding: 'utf8' }).trim().split('\n');
    execFileSync('magick', ['import', '-window', window, join(evidence, 'native-wide.png')]);
    execFileSync('xdotool', ['windowsize', '--sync', window, '480', '360']);
    const viewport = await cdpEvaluate(mainPage.webSocketDebuggerUrl, '({ w: innerWidth, h: innerHeight })');
    const expW = Math.min(viewport.w, rect.x + rect.width) - rect.x;
    const expH = Math.min(viewport.h, rect.y + rect.height) - rect.y;
    await until(async () => {
      const state = await viewState(tabPage.webSocketDebuggerUrl);
      return state.state === 'visible' && state.w === expW && state.h === expH ? state : null;
    });
    execFileSync('magick', ['import', '-window', window, join(evidence, 'native-narrow.png')]);
    const [resized] = await call('screenshot', target);
    const resizedPng = Buffer.from(resized.data, 'base64');
    assert.equal(resizedPng.readUInt32BE(16), expW);
    assert.equal(resizedPng.readUInt32BE(20), expH);
    console.log(`Desktop window resized; slot-clipped view and screenshot are ${expW}×${expH}`);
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

  // Leave room B's tab open: quitting the shell must still stop the bridge.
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
