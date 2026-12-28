// Run under a desktop display (or xvfb-run on Linux). No live Core needed.
import assert from 'node:assert/strict';
import { spawn, execFileSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { once } from 'node:events';
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';

// mirrors Presets["mobile"].UserAgent in application/browser/browser.go
const PHONE_USER_AGENT = 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1';
const [electron, ...flags] = process.argv.slice(2);
assert.ok(electron, 'Usage: node tests/native-browser-smoke.mjs /path/to/electron [flags]');
const electronRoot = resolve(import.meta.dirname, '..');
const fixtureDir = join(import.meta.dirname, 'fixtures', 'native-browser');
const tmp = await mkdtemp(join(tmpdir(), 'nusashell-native-smoke-'));
const evidence = process.env.NUSASHELL_NATIVE_SMOKE_CAPTURE_DIR;
const token = randomBytes(32).toString('hex');
const bridgeKey = randomBytes(32).toString('hex');
const xdgDataHome = join(tmp, 'xdg-data');
const bridgeKeyDir = join(xdgDataHome, 'nusashell');
await mkdir(bridgeKeyDir, { recursive: true });
await writeFile(join(bridgeKeyDir, 'desktop-bridge.key'), bridgeKey, { mode: 0o600 });

const shellPage = `<!doctype html><html lang="en"><meta charset="utf-8"><title>Desktop Shell Fixture</title><main><h1>Desktop Shell Fixture</h1><p>This is the separate Core UI window.</p></main></html>`;
const fixtureFiles = {
  '/seed': { file: 'seed.html', cookie: 'native-preview=room-a; Path=/; HttpOnly; SameSite=Strict' },
  '/page2': { file: 'page2.html' },
  '/room-state': { file: 'room-state.html' },
};
const fixture = createServer(async (req, res) => {
  const path = req.url?.split('?')[0];
  if (path === '/api/desktop/browser-bridge' && req.method === 'PUT') {
    req.resume();
    res.writeHead(req.headers.authorization === `Bearer ${bridgeKey}` ? 204 : 401).end();
    return;
  }
  res.setHeader('Content-Type', 'text/html; charset=utf-8');
  if (path === '/redirect') {
    res.writeHead(302, { Location: '/room-state' }).end();
    return;
  }
  if (path === '/redirect-file') {
    res.writeHead(302, { Location: 'file:///native-browser-smoke.txt' }).end();
    return;
  }
  if (path === '/slow') {
    await delay(3000);
    res.end(await readFile(join(fixtureDir, 'slow.html'), 'utf8'));
    return;
  }
  if (path === '/slow-body') {
    // Commit the document, then stall the body: the navigation is
    // observably in flight while the renderer already has a page —
    // the case the live reads and load controls must serve.
    res.writeHead(200);
    res.write(`<!doctype html><html><head><meta charset="utf-8"><title>Slow Body</title></head><body><h1>Slow Body</h1><p>body pending</p>`);
    setTimeout(() => { try { if (!res.destroyed) res.end('</body></html>'); } catch { /* client stopped */ } }, 3000);
    return;
  }
  const entry = fixtureFiles[path];
  if (entry) {
    if (entry.cookie) res.setHeader('Set-Cookie', entry.cookie);
    let html = await readFile(join(fixtureDir, entry.file), 'utf8');
    // The room cookie is HttpOnly, so the page cannot see it — the server
    // reports what the Cookie header carried, like the old fixture did.
    if (path === '/room-state') {
      html = html.replace('__STATE__', req.headers.cookie?.includes('native-preview=room-a') ? 'Room cookie present' : 'No room cookie');
    }
    res.end(html);
    return;
  }
  if (path === '/fetch-json') {
    res.setHeader('Content-Type', 'application/json');
    res.end('{"ok":true}');
    return;
  }
  if (path === '/probe-echo') {
    // Reports exactly what the request carried, so the test can prove a
    // continued request went out with whole headers — a cut Cookie or a
    // dropped 3000-char header fails here.
    res.setHeader('Content-Type', 'application/json');
    res.end(JSON.stringify({
      cookie: req.headers.cookie ?? '',
      big: req.headers['x-big']?.length ?? 0,
      probe: req.headers['x-probe'] ?? '',
    }));
    return;
  }
  if (path === '/two-cookies') {
    res.setHeader('Set-Cookie', [
      'resp-a=1; Path=/',
      `resp-b=${'d'.repeat(1500)}; Path=/`,
    ]);
    res.setHeader('Content-Type', 'application/json');
    res.end('{"ok":true}');
    return;
  }
  if (path === '/') {
    res.end(shellPage);
    return;
  }
  res.writeHead(404).end('not found');
});
fixture.listen(0, '127.0.0.1');
await once(fixture, 'listening');
const origin = `http://127.0.0.1:${fixture.address().port}`;
const child = spawn(electron, [...flags, '--remote-debugging-port=0', electronRoot], {
  env: {
    ...process.env,
    NUSASHELL_ELECTRON_URL: process.env.NUSASHELL_NATIVE_SMOKE_CORE_URL ?? origin,
    NUSASHELL_ELECTRON_USER_DATA: tmp,
    XDG_DATA_HOME: xdgDataHome,
    NUSASHELL_ELECTRON_BROWSER_MCP_TOKEN: token,
    // The smoke's fetch scenarios need the unanswered-pause timer to
    // fire in well under a second; production keeps the 10 s default.
    NUSASHELL_ELECTRON_FETCH_PAUSE_TIMEOUT_MS: '700',
  },
  stdio: ['ignore', 'pipe', 'pipe'],
});
let stdout = '';
let stderr = '';
child.stdout.setEncoding('utf8').on('data', (chunk) => { stdout += chunk; });
child.stderr.setEncoding('utf8').on('data', (chunk) => { stderr += chunk; });
const exited = once(child, 'exit');
exited.catch(() => {});
const authServers = [];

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
let testFailure;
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
    const rid = ++id;
    const response = await request({ id: rid, method, params });
    assert.equal(response.status, 200);
    const reply = await response.json();
    assert.deepEqual(reply.error, undefined);
    assert.equal(reply.id, rid);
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
  const evaluate = (target, expression, awaitPromise = false, live = false) =>
    call('evaluate', { ...target, expression, awaitPromise, live });
  assert.equal((await request({ method: 'ping' }, { Authorization: '' })).status, 401);
  assert.equal((await request({ method: 'ping' }, { Origin: origin })).status, 403);
  const initialized = await rpc('initialize', {
    protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 'electron-smoke', version: '1' },
  });
  version = initialized.protocolVersion;
  assert.equal(version, '2025-06-18');
  assert.equal((await request({ method: 'notifications/initialized' })).status, 202);
  const toolNames = (await rpc('tools/list')).tools.map(({ name }) => name).sort();
  assert.equal(toolNames.length, 31);
  assert.ok(!toolNames.includes('native_browser_snapshot'), 'snapshot must be removed');
  console.log(`MCP ${version}: initialize, initialized, list (31 tools); auth and Origin checks passed`);

  const roomId = 'room-a';
  const opened = await call('open', { roomId, profile: 'work' });
  const target = { roomId, tabId: opened.tabId };
  await call('navigate', { ...target, url: 'file:///native-browser-smoke.txt', wait: true }, /^unsupported_url:/);
  const landed = await call('navigate', { ...target, url: `${origin}/seed`, wait: true });
  assert.equal(landed.page.title, 'Native Browser Fixture');
  assert.ok(landed.page.url.endsWith('/seed'), landed.page.url);
  assert.ok(Number.isInteger(landed.page.width) && Number.isInteger(landed.page.height));
  assert.equal(landed.page.loading, false);
  console.log(`open+navigate -> tabId ${opened.tabId.slice(0, 8)}…, page ${landed.page.width}×${landed.page.height}`);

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

  // state is the live read: the placed 640×480 viewport shows up in page.
  const state = await call('state', target);
  assert.equal(state.page.title, 'Native Browser Fixture');
  assert.equal(state.page.width, rect.width);
  assert.equal(state.page.height, rect.height);
  assert.equal(state.page.loading, false);
  assert.deepEqual((await call('list', { roomId })).tabs.map(({ tabId }) => tabId), [opened.tabId]);
  assert.deepEqual((await call('list', { roomId: 'room-b' })).tabs, []);
  console.log(`state -> ${state.page.width}×${state.page.height} ${state.page.url}`);

  // evaluate: a plain value, a thrown exception, and an awaited promise.
  assert.equal((await evaluate(target, '21 * 2')).value, 42);
  await call('evaluate', { ...target, expression: '(() => { throw new Error("smoke boom"); })()', awaitPromise: false, live: false },
    /^js_exception:.*smoke boom/);
  assert.equal((await evaluate(target, 'Promise.resolve(6 * 7)', true)).value, 42);
  await call('evaluate', { ...target, expression: 'x'.repeat(65537), awaitPromise: false, live: false }, /^invalid_arguments:/);
  console.log('evaluate -> value, js_exception, awaited promise all verified');

  // init scripts: runImmediately evaluates the source now; a document-
  // start script survives navigation; remove answers removed, and a
  // second remove of the same identifier answers false.
  const added = await call('add_init_script', { ...target, source: 'window.__initRan = 1', runImmediately: true });
  assert.equal(typeof added.identifier, 'string');
  assert.ok(added.identifier.length > 0 && added.identifier.length <= 128);
  assert.equal((await evaluate(target, 'window.__initRan')).value, 1);
  assert.deepEqual(await call('remove_init_script', { ...target, identifier: added.identifier }), { removed: true });
  assert.deepEqual(await call('remove_init_script', { ...target, identifier: added.identifier }), { removed: false });
  const persisted = await call('add_init_script', { ...target, source: 'window.__init3 = 3', runImmediately: false });
  await call('navigate', { ...target, url: `${origin}/page2`, wait: true });
  assert.equal((await evaluate(target, 'window.__init3')).value, 3);
  await call('remove_init_script', { ...target, identifier: persisted.identifier });
  await call('navigate', { ...target, url: `${origin}/seed`, wait: true });
  console.log('init scripts -> runImmediately eval, per-tab remove, document-start persistence across navigation');

  // net_drain: a page fetch lands as request + response events; the
  // cursor drain returns only newer events.
  assert.equal((await evaluate(target, `fetch('/seed').then((r) => r.status)`, true)).value, 200);
  const drained = await call('net_drain', { ...target, after: 0, limit: 500 });
  const kinds = drained.events.map((e) => `${e.kind}:${e.url || ''}:${e.status ?? ''}`);
  const req = drained.events.find((e) => e.kind === 'request' && String(e.url).endsWith('/seed'));
  const res = drained.events.find((e) => e.kind === 'response' && e.status === 200 && String(e.url).endsWith('/seed'));
  assert.ok(req && res, `net drain missing request/response: ${kinds.join(' | ')}`);
  assert.ok(res.headers && typeof res.headers === 'object', 'response event carries headers');
  assert.ok(drained.last >= res.seq, 'drain last covers the response seq');
  const again = await call('net_drain', { ...target, after: drained.last, limit: 500 });
  assert.deepEqual(again.events, [], 'cursor drain returns no replayed events');
  await call('net_drain', { ...target, after: 0, limit: 0 }, /^invalid_arguments:/);
  await call('net_drain', { ...target, after: 0, limit: 501 }, /^invalid_arguments:/);
  console.log(`net_drain -> ${drained.events.length} events, request+response /seed 200, cursor drain empty`);

  // Hidden tab: with the slot gone the view is hidden — the input ops
  // refuse tab_hidden instead of hanging on mouseMoved/mouseWheel or
  // silently dropping press/key/text; evaluate still answers.
  await cdpEvaluate(mainPage.webSocketDebuggerUrl,
    'document.querySelectorAll("[data-native-browser-slot]").forEach((el) => el.remove()); true');
  await until(async () => (await viewState(tabPage.webSocketDebuggerUrl)).state === 'hidden' ? true : null);
  await call('mouse', { ...target, type: 'press', x: 10, y: 10, button: 'left', clickCount: 1 }, /^tab_hidden:/);
  await call('wheel', { ...target, x: 10, y: 10, deltaX: 0, deltaY: 100 }, /^tab_hidden:/);
  await call('key_event', { ...target, type: 'keyDown', key: 'a', code: 'KeyA', text: 'a', windowsVirtualKeyCode: 65, modifiers: 0 }, /^tab_hidden:/);
  await call('insert_text', { ...target, text: 'x' }, /^tab_hidden:/);
  assert.equal((await evaluate(target, '6 * 7')).value, 42, 'evaluate must still work on a hidden tab');
  await injectSlot(roomId, opened.tabId);
  await until(async () => (await viewState(tabPage.webSocketDebuggerUrl)).state === 'visible' ? true : null);
  console.log('hidden tab -> mouse/wheel/key_event/insert_text tab_hidden; evaluate still works');

  // mouse: click the fixture button through move + press + release and
  // read the result back through evaluate.
  const box = JSON.parse((await evaluate(target, `JSON.stringify(document.getElementById('btn').getBoundingClientRect())`)).value);
  const cx = Math.round(box.x + box.width / 2);
  const cy = Math.round(box.y + box.height / 2);
  for (const type of ['move', 'press', 'release']) {
    await call('mouse', { ...target, type, x: cx, y: cy, button: 'left', clickCount: 1 });
  }
  await until(async () => (await evaluate(target, 'window.__clicks')).value === 1 ? true : null);
  console.log(`mouse -> click at ${cx},${cy} registered (window.__clicks = 1)`);

  await call('wheel', { ...target, x: cx, y: cy, deltaX: 0, deltaY: 120 });
  // Input.dispatchMouseEvent resolves when the event is dispatched, not
  // when the renderer has run the DOM handler — poll for the result.
  await until(async () => (await evaluate(target, 'window.__wheel')).value === 120 ? true : null);
  console.log('wheel -> deltaY 120 registered (window.__wheel = 120)');

  // key_event: type "a" through keyDown/char/keyUp into the focused input.
  await evaluate(target, `document.getElementById('field').focus()`);
  await call('key_event', { ...target, type: 'keyDown', key: 'a', code: 'KeyA', text: '', windowsVirtualKeyCode: 65, modifiers: 0 });
  await call('key_event', { ...target, type: 'char', key: '', code: '', text: 'a', windowsVirtualKeyCode: 0, modifiers: 0 });
  await call('key_event', { ...target, type: 'keyUp', key: 'a', code: 'KeyA', text: '', windowsVirtualKeyCode: 65, modifiers: 0 });
  await until(async () => (await evaluate(target, `document.getElementById('field').value`)).value === 'a' ? true : null);
  await call('insert_text', { ...target, text: 'bc' });
  await until(async () => (await evaluate(target, `document.getElementById('field').value`)).value === 'abc' ? true : null);
  console.log('key_event + insert_text -> input value "abc"');

  // device: shrink to 320×480 with touch and a custom UA, then restore.
  let responsiveBefore = true;
  const before = await call('state', target);
  const emulated = await call('device', {
    ...target, width: 320, height: 480, dpr: 2, mobile: true, touch: true, userAgent: 'SmokeBot/1.0', responsive: false, zoom: 100,
  });
  assert.equal(emulated.page.width, 320);
  assert.equal(emulated.page.height, 480);
  await until(async () => (await evaluate(target, 'innerWidth')).value === 320 ? true : null);
  await until(async () => /SmokeBot\/1\.0/.test((await evaluate(target, 'navigator.userAgent')).value) ? true : null);
  await call('device', {
    ...target, width: before.page.width, height: before.page.height, dpr: 1, mobile: false, touch: false, userAgent: '',
    responsive: responsiveBefore, zoom: 100,
  });
  await until(async () => (await evaluate(target, 'innerWidth')).value === before.page.width ? true : null);
  const restoredState = await call('state', target);
  assert.equal(restoredState.page.width, before.page.width);
  assert.equal(restoredState.page.height, before.page.height);
  await until(async () => {
    const ua = (await evaluate(target, 'navigator.userAgent')).value;
    return typeof ua === 'string' && !ua.includes('SmokeBot') ? true : null;
  });
  console.log(`device -> 320×480 emulated and restored to ${before.page.width}×${before.page.height}, real UA back`);

  // history: two navigations, then back and forward.
  const second = await call('navigate', { ...target, url: `${origin}/page2`, wait: true });
  assert.equal(second.page.title, 'Second Page');
  assert.ok(second.page.url.endsWith('/page2'));
  const back = await call('history', { ...target, delta: -1 });
  assert.ok(back.page.url.endsWith('/seed'), back.page.url);
  const forward = await call('history', { ...target, delta: 1 });
  assert.ok(forward.page.url.endsWith('/page2'), forward.page.url);
  await call('history', { ...target, delta: 1 }, /^no_history_entry:/);
  await call('history', { ...target, delta: 0 }, /^invalid_arguments:/);
  console.log('history -> back to /seed, forward to /page2, no_history_entry at the edge');

  // reload returns page state; stop cancels an in-flight load.
  const reloaded = await call('reload', { ...target, hard: false, wait: false });
  assert.ok(reloaded.page.url.endsWith('/page2'));
  await until(async () => {
    const s = await call('state', target);
    return s.page.loading === false ? true : null;
  });
  await evaluate(target, `location.href = '/slow'`);
  await until(async () => {
    const s = await call('state', target);
    return s.page.loading === true ? true : null;
  });
  const stopped = await call('stop', target);
  assert.equal(typeof stopped.page.url, 'string');
  await until(async () => {
    const s = await call('state', target);
    return s.page.loading === false ? true : null;
  });
  console.log('reload + stop -> reload settled, in-flight /slow load cancelled');

  // P1a-R: a pending navigate no longer gates the live reads — state
  // answers inside its 2 s bound with loading:true while the load is
  // in flight, stop settles it, and the pending navigate rejects with
  // navigation_failed. reload during a pending navigate settles it the
  // same way.
  // request(), not rpc(): the navigate resolves only after the stop,
  // long after later calls moved the shared id counter past its own.
  const pendingNav = request({ id: ++id, method: 'tools/call', params: {
    name: 'native_browser_navigate',
    arguments: { ...target, url: `${origin}/slow-body`, wait: true },
  } }).then(async (response) => {
    assert.equal(response.status, 200);
    const reply = await response.json();
    assert.deepEqual(reply.error, undefined);
    return reply.result;
  });
  const duringNav = await until(async () => {
    const s = await call('state', target);
    return s.page.loading === true ? s.page : null;
  }, 6000);
  assert.equal(duringNav.loading, true);
  // P1c3-B2: list is a live read too — the pending navigate's busy flag
  // must not blind the room's tab list.
  const duringList = await call('list', { roomId });
  assert.deepEqual(duringList.tabs.map(({ tabId }) => tabId), [opened.tabId]);
  await call('stop', target);
  const navReply = await pendingNav;
  assert.equal(navReply.isError, true, 'pending navigate did not reject');
  assert.match(navReply.content[0].text, /^navigation_failed:/);
  await until(async () => {
    const s = await call('state', target);
    return s.page.loading === false ? true : null;
  });
  console.log(`pending navigate -> state loading:true in bound, stop ok, navigate rejected: ${navReply.content[0].text.split('\n')[0]}`);

  const pendingNav2 = request({ id: ++id, method: 'tools/call', params: {
    name: 'native_browser_navigate',
    arguments: { ...target, url: `${origin}/slow-body`, wait: true },
  } }).then(async (response) => {
    assert.equal(response.status, 200);
    const reply = await response.json();
    assert.deepEqual(reply.error, undefined);
    return reply.result;
  });
  await until(async () => {
    const s = await call('state', target);
    return s.page.loading === true ? true : null;
  }, 6000);
  await call('reload', { ...target, hard: false, wait: false });
  const navReply2 = await pendingNav2;
  assert.equal(navReply2.isError, true, 'reload did not settle the pending navigate');
  assert.match(navReply2.content[0].text, /^navigation_failed:/);
  await until(async () => {
    const s = await call('state', target);
    return s.page.loading === false ? true : null;
  });
  console.log(`reload during pending navigate -> navigate rejected: ${navReply2.content[0].text.split('\n')[0]}`);

  const [png] = await call('screenshot', { ...target, format: 'png' });
  const pngBytes = Buffer.from(png.data, 'base64');
  assert.equal(png.mimeType, 'image/png');
  assert.equal(pngBytes.subarray(0, 8).toString('hex'), '89504e470d0a1a0a');
  const [jpeg] = await call('screenshot', { ...target, format: 'jpeg' });
  const jpegBytes = Buffer.from(jpeg.data, 'base64');
  assert.equal(jpeg.mimeType, 'image/jpeg');
  assert.equal(jpegBytes.subarray(0, 2).toString('hex'), 'ffd8');
  console.log(`screenshot -> PNG ${pngBytes.readUInt32BE(16)}×${pngBytes.readUInt32BE(20)}, JPEG ${jpegBytes.length} bytes`);

  if (evidence) {
    // X11 capture of the desktop main window — the tab view is composited
    // inside it, above the shell page.
    const [window] = execFileSync('xdotool', ['search', '--onlyvisible', '--pid', String(child.pid)], { encoding: 'utf8' }).trim().split('\n');

    // Device presets: each case applies its metrics override, waits for
    // the layout viewport to reach the requested size, records the
    // measured values, and captures the window. result.txt is written
    // before the assertions — and again on a wait timeout — so a failure
    // still leaves the measured values behind.
    const presetLines = [];
    const presetMetrics = () => evaluate(target, '({ innerWidth, innerHeight, devicePixelRatio })').then((r) => r.value);
    const presetLine = (name, requested, m) =>
      `${name} requested=${requested} innerWidth=${m.innerWidth} innerHeight=${m.innerHeight} devicePixelRatio=${m.devicePixelRatio}`;
    const writePresetResults = () => writeFile(join(evidence, 'result.txt'), presetLines.join('\n') + '\n');
    const presetCase = async (name, args, shot) => {
      await call('device', { ...target, ...args });
      const requested = `${args.width}x${args.height}`;
      try {
        await until(async () => {
          const size = await presetMetrics();
          return size.innerWidth === args.width && size.innerHeight === args.height ? true : null;
        });
      } catch (error) {
        presetLines.push(presetLine(name, requested, await presetMetrics()));
        await writePresetResults();
        throw error;
      }
      const metrics = await presetMetrics();
      presetLines.push(presetLine(name, requested, metrics));
      // Bounds and the scale override land a frame or more after the
      // layout viewport reports the new size; let the window repaint.
      if (shot) { await delay(500); execFileSync('magick', ['import', '-window', window, join(evidence, shot)]); }
      return metrics;
    };

    // The pending-navigate steps leave the tab on the inline Slow Body
    // page, which has no viewport meta; mobile emulation would lay it out
    // at Chromium's 980 px fallback. Measure presets on the seed page.
    await call('navigate', { ...target, url: `${origin}/seed`, wait: true });
    const phone = await presetCase('PHONE', {
      width: 390, height: 844, dpr: 3, mobile: true, touch: true, userAgent: PHONE_USER_AGENT, responsive: false, zoom: 100,
    }, 'phone.png');
    const desktop = await presetCase('DESKTOP', {
      width: 1280, height: 800, dpr: 1, mobile: false, touch: false, userAgent: '', responsive: false, zoom: 100,
    }, 'desktop.png');
    await presetCase('RESTORE', {
      width: 640, height: 480, dpr: 1, mobile: false, touch: false, userAgent: '', responsive: true, zoom: 100,
    });
    await writePresetResults();
    assert.equal(phone.devicePixelRatio, 3);
    assert.equal(desktop.devicePixelRatio, 1);
    console.log(`device presets -> PHONE ${phone.innerWidth}×${phone.innerHeight}@${phone.devicePixelRatio}x, DESKTOP ${desktop.innerWidth}×${desktop.innerHeight}@${desktop.devicePixelRatio}x, responsive restore 640×480`);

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
    const [resized] = await call('screenshot', { ...target, format: 'png' });
    const resizedPng = Buffer.from(resized.data, 'base64');
    assert.equal(resizedPng.readUInt32BE(16), expW);
    assert.equal(resizedPng.readUInt32BE(20), expH);
    console.log(`Desktop window resized; slot-clipped view and screenshot are ${expW}×${expH}`);
  }

  // P2b2-E: the Fetch pause-and-answer loop. fetch_enable arms request-
  // stage pauses; fetch_wait long-polls the oldest queued one;
  // fetch_answer dispatches fulfill/fail/continue. waitPause delivers
  // pauses until one matches, continuing the rest unchanged — favicon
  // and other background requests pause too.
  const waitPause = (match) => until(async () => {
    const w = await call('fetch_wait', { ...target, timeoutMs: 1000 });
    if (!w.request) return null;
    if (match(w.request)) return w.request;
    await call('fetch_answer', {
      ...target, requestId: w.request.requestId,
      action: w.request.stage === 'response' ? 'continueResponse' : 'continue',
    });
    return null;
  }, 8000);
  const navigateAsync = (url) => request({ id: ++id, method: 'tools/call', params: {
    name: 'native_browser_navigate',
    arguments: { ...target, url, wait: true },
  } }).then(async (response) => {
    assert.equal(response.status, 200);
    const reply = await response.json();
    assert.deepEqual(reply.error, undefined);
    return reply.result;
  });

  await call('fetch_enable', { ...target, responseStage: false });
  // (ii) a wait with an empty queue and no timeout answers null at once.
  assert.deepEqual(await call('fetch_wait', { ...target, timeoutMs: 0 }), { request: null });

  // (i) fulfill the /seed document itself: the navigation's request
  // pauses, the fulfill replaces the response, and the page reads the
  // synthetic body.
  const fulfillNav = navigateAsync(`${origin}/seed`);
  const docPause = await waitPause((p) => p.url.endsWith('/seed'));
  assert.equal(docPause.stage, 'request');
  const fulfilled = await call('fetch_answer', {
    ...target, requestId: docPause.requestId, action: 'fulfill', status: 200,
    headers: { 'Content-Type': 'text/plain' },
    bodyBase64: Buffer.from('hello-from-core').toString('base64'),
  });
  assert.deepEqual(fulfilled, { answered: true });
  const fulfillNavRes = await fulfillNav;
  assert.notEqual(fulfillNavRes.isError, true, JSON.stringify(fulfillNavRes));
  await until(async () => {
    const text = await evaluate(target, 'document.body ? document.body.innerText : document.documentElement.textContent');
    return /hello-from-core/.test(String(text.value)) ? true : null;
  });
  // A stale requestId answers false, not an error.
  assert.deepEqual(await call('fetch_answer', { ...target, requestId: docPause.requestId, action: 'continue' }),
    { answered: false });
  console.log('fetch fulfill -> /seed answered with text/plain "hello-from-core"; stale id answered:false');

  // A fulfill body at the schema's ceiling goes through the real
  // debugger: a strict 4 MiB is 4194304 bytes, 5592408 base64 chars —
  // exactly the bound.
  const bigBody = 'A'.repeat(4194304);
  const bigB64 = Buffer.from(bigBody).toString('base64');
  assert.ok(bigB64.length <= 5592408, `base64 length ${bigB64.length}`);
  const bigEval = call('evaluate', {
    ...target,
    expression: `fetch('/big').then((r) => r.text()).then((t) => t.length).catch((e) => 'rejected:' + e.name)`,
    awaitPromise: true, live: false,
  });
  const bigPause = await waitPause((p) => p.url.endsWith('/big'));
  assert.ok(bigPause, 'no pause for /big');
  await call('fetch_answer', {
    ...target, requestId: bigPause.requestId, action: 'fulfill', status: 200,
    headers: { 'Content-Type': 'text/plain' }, bodyBase64: bigB64,
  });
  const bigRes = await bigEval;
  assert.equal(bigRes.value, 4194304, `big fulfill mismatch: ${JSON.stringify(bigRes)}`);
  console.log('fetch fulfill -> 4194304-byte body (5592408-char base64, strict 4 MiB) through the bridge');

  // (iii) fail with BlockedByClient makes the page's fetch reject. Back
  // on a scripted page first: the document pause is continued unchanged.
  const backNav = navigateAsync(`${origin}/seed`);
  const docPause2 = await waitPause((p) => p.url.endsWith('/seed'));
  await call('fetch_answer', { ...target, requestId: docPause2.requestId, action: 'continue' });
  await backNav;
  await until(async () => (await evaluate(target, '!!document.getElementById("btn")')).value ? true : null);
  const fetchEval = call('evaluate', {
    ...target,
    expression: `fetch('/fetch-json').then((r) => 'ok:' + r.status).catch((e) => 'rejected:' + e.name)`,
    awaitPromise: true, live: false,
  });
  const jsonPause = await waitPause((p) => p.url.endsWith('/fetch-json'));
  assert.equal(jsonPause.stage, 'request');
  await call('fetch_answer', { ...target, requestId: jsonPause.requestId, action: 'fail', errorReason: 'BlockedByClient' });
  const fetchRes = await fetchEval;
  assert.match(String(fetchRes.value), /^rejected:/, `fetch did not reject: ${JSON.stringify(fetchRes)}`);
  console.log(`fetch fail -> /fetch-json rejected (${fetchRes.value})`);

  // (iv) a pause delivered but never answered continues on the bridge's
  // own timer — the env shortened it to 700 ms for this run.
  const timerEval = call('evaluate', {
    ...target,
    expression: `fetch('/fetch-json').then((r) => 'ok:' + r.status).catch((e) => 'rejected:' + e.name)`,
    awaitPromise: true, live: false,
  });
  const heldPause = await waitPause((p) => p.url.endsWith('/fetch-json'));
  assert.ok(heldPause, 'no pause for /fetch-json');
  const timerRes = await timerEval;
  assert.equal(timerRes.value, 'ok:200', `unanswered pause did not continue: ${JSON.stringify(timerRes)}`);
  console.log('fetch timer -> unanswered pause continued unchanged, fetch resolved ok:200');

  // (iv-b) headers pass whole: cookies totalling over 1600 characters
  // plus a 3000-char request header. The pause reports them uncut; the
  // continue sends the reported headers plus X-Probe, and the fixture
  // sees the full Cookie, the full X-Big, and the probe.
  await evaluate(target, `document.cookie = 'ck1=' + 'a'.repeat(900) + ';path=/'; document.cookie = 'ck2=' + 'b'.repeat(800) + ';path=/'; 'ok'`);
  const probeEval = call('evaluate', {
    ...target,
    expression: `fetch('/probe-echo', { headers: { 'X-Big': 'c'.repeat(3000) } }).then((r) => r.json()).then((j) => JSON.stringify(j)).catch((e) => 'rejected:' + e.name)`,
    awaitPromise: true, live: false,
  });
  const probePause = await waitPause((p) => p.url.endsWith('/probe-echo'));
  assert.equal(probePause.stage, 'request');
  const reportedCookie = Object.entries(probePause.headers)
    .find(([name]) => name.toLowerCase() === 'cookie')?.[1] ?? '';
  assert.ok(reportedCookie.length > 1600, `reported Cookie was ${reportedCookie.length} chars`);
  await call('fetch_answer', {
    ...target, requestId: probePause.requestId, action: 'continue',
    headers: { ...probePause.headers, 'X-Probe': '1' },
  });
  const probeRes = await probeEval;
  const seen = JSON.parse(String(probeRes.value));
  assert.equal(seen.big, 3000, `X-Big arrived as ${seen.big} chars`);
  assert.equal(seen.probe, '1');
  assert.equal(seen.cookie, reportedCookie, 'the server saw a different Cookie than the pause reported');
  console.log(`fetch continue -> ${seen.cookie.length}-char Cookie and 3000-char X-Big arrived whole`);

  // (v) disable continues every queued pause, and a later navigation is
  // not paused at all.
  const disEval = call('evaluate', {
    ...target,
    expression: `fetch('/fetch-json').then((r) => 'ok:' + r.status).catch((e) => 'rejected:' + e.name)`,
    awaitPromise: true, live: false,
  });
  const held2 = await waitPause((p) => p.url.endsWith('/fetch-json'));
  assert.ok(held2, 'no pause for /fetch-json before disable');
  assert.deepEqual(await call('fetch_disable', target), { enabled: false });
  const disRes = await disEval;
  assert.equal(disRes.value, 'ok:200', `disable did not continue the queued pause: ${JSON.stringify(disRes)}`);
  await call('navigate', { ...target, url: `${origin}/page2`, wait: true });
  assert.deepEqual(await call('fetch_wait', { ...target, timeoutMs: 0 }), { request: null },
    'a pause arrived after fetch_disable');
  console.log('fetch disable -> queued pause continued, later navigation unpaused');

  // #403: the Fetch domain arms once at both stages and stays armed, so
  // fetch_enable/fetch_disable only choose which pauses reach the queue.
  // Switching routes while a request is in flight must never fail it.
  const fetchJsonEval = () => call('evaluate', {
    ...target,
    expression: `fetch('/fetch-json').then((r) => 'ok:' + r.status).catch((e) => 'rejected:' + e.name)`,
    awaitPromise: true, live: false,
  });
  const fetchJsonPause = (stage) => waitPause((p) => p.url.endsWith('/fetch-json') && p.stage === stage);

  // (e) disable while a request-stage pause is held: the queued pause is
  // continued unchanged and the fetch resolves.
  for (let i = 0; i < 12; i++) {
    await call('fetch_enable', { ...target, responseStage: false });
    const heldEval = fetchJsonEval();
    const held = await fetchJsonPause('request');
    assert.ok(held, `disable iteration ${i}: no request pause`);
    await call('fetch_disable', target);
    const res = await heldEval;
    assert.equal(res.value, 'ok:200', `disable iteration ${i}: ${JSON.stringify(res)}`);
  }
  console.log('fetch route off -> 12/12 held request pauses survived fetch_disable, fetch resolved ok:200');

  // (f) disable while a response-stage pause is held.
  for (let i = 0; i < 12; i++) {
    await call('fetch_enable', { ...target, responseStage: true });
    const heldEval = fetchJsonEval();
    const reqPause = await fetchJsonPause('request');
    assert.ok(reqPause, `response-disable iteration ${i}: no request pause`);
    await call('fetch_answer', { ...target, requestId: reqPause.requestId, action: 'continue' });
    const respPause = await fetchJsonPause('response');
    assert.ok(respPause, `response-disable iteration ${i}: no response pause`);
    await call('fetch_disable', target);
    const res = await heldEval;
    assert.equal(res.value, 'ok:200', `response-disable iteration ${i}: ${JSON.stringify(res)}`);
  }
  console.log('fetch route off -> 12/12 held response pauses survived fetch_disable, fetch resolved ok:200');

  // (g) widen request-only to both stages while a request is held: the
  // held pause is answered, its response pause is queued and answered.
  for (let i = 0; i < 12; i++) {
    await call('fetch_enable', { ...target, responseStage: false });
    const heldEval = fetchJsonEval();
    const held = await fetchJsonPause('request');
    assert.ok(held, `widen iteration ${i}: no request pause`);
    await call('fetch_enable', { ...target, responseStage: true });
    await call('fetch_answer', { ...target, requestId: held.requestId, action: 'continue' });
    const respPause = await fetchJsonPause('response');
    assert.ok(respPause, `widen iteration ${i}: no response pause after the stage switch`);
    await call('fetch_answer', { ...target, requestId: respPause.requestId, action: 'continueResponse' });
    const res = await heldEval;
    assert.equal(res.value, 'ok:200', `widen iteration ${i}: ${JSON.stringify(res)}`);
  }
  console.log('fetch stage widen -> 12/12 held requests survived enable(request)->enable(both), fetch resolved ok:200');

  // (h) narrow both stages to request-only while a request is held: the
  // response pause is continued at the source and never queued.
  for (let i = 0; i < 12; i++) {
    await call('fetch_enable', { ...target, responseStage: true });
    const heldEval = fetchJsonEval();
    const held = await fetchJsonPause('request');
    assert.ok(held, `narrow iteration ${i}: no request pause`);
    await call('fetch_enable', { ...target, responseStage: false });
    await call('fetch_answer', { ...target, requestId: held.requestId, action: 'continue' });
    const res = await heldEval;
    assert.equal(res.value, 'ok:200', `narrow iteration ${i}: ${JSON.stringify(res)}`);
    for (let drained = 0; drained < 8; drained++) {
      const w = await call('fetch_wait', { ...target, timeoutMs: 0 });
      if (!w.request) break;
      assert.equal(w.request.stage, 'request',
        `narrow iteration ${i}: a response pause was queued after the stage switch`);
      await call('fetch_answer', { ...target, requestId: w.request.requestId, action: 'continue' });
    }
  }
  console.log('fetch stage narrow -> 12/12 held requests survived enable(both)->enable(request), no response pause queued');
  await call('fetch_disable', target);

  // (iv-c) response stage: the browser stores the cookies itself and
  // leaves Set-Cookie out of the pause, but responseHeaders is still a
  // list and a header the answer adds reaches the page. The answer
  // sends the reported list plus X-Resp; the page reads it back and
  // both cookies land in the jar.
  await call('fetch_enable', { ...target, responseStage: true });
  // The fetch promise lives on window so no bridge request stays open
  // across the pause-and-answer round trip; until() polls it.
  await evaluate(target, `window.__tc = fetch('/two-cookies').then((r) => { const x = r.headers.get('x-resp'); return new Promise((res) => setTimeout(() => res({ x, cookie: document.cookie }), 100)); }).catch((e) => 'rejected:' + e.name); 'armed'`);
  const respPause = await waitPause((p) => p.stage === 'response' && p.url.endsWith('/two-cookies'));
  assert.ok(Array.isArray(respPause.responseHeaders), 'responseHeaders is not a list');
  await call('fetch_answer', {
    ...target, requestId: respPause.requestId, action: 'continueResponse',
    responseHeaders: [...respPause.responseHeaders, { name: 'X-Resp', value: 'yes' }],
  });
  const tcRes = await until(async () => {
    const v = await evaluate(target, 'window.__tc', true).then((r) => r.value).catch(() => null);
    return typeof v === 'string' || (v && typeof v === 'object') ? v : null;
  });
  assert.ok(tcRes && typeof tcRes === 'object', `two-cookies fetch did not resolve: ${JSON.stringify(tcRes)}`);
  assert.equal(tcRes.x, 'yes', `page saw X-Resp ${JSON.stringify(tcRes.x)}`);
  assert.ok(tcRes.cookie.includes('resp-a=1'), `resp-a missing from ${tcRes.cookie}`);
  assert.ok(tcRes.cookie.includes('resp-b='), `resp-b missing from ${tcRes.cookie}`);
  console.log('fetch continueResponse -> page saw X-Resp: yes, both cookies landed in document.cookie');
  assert.deepEqual(await call('fetch_wait', { ...target, timeoutMs: 0 }), { request: null },
    'a pause arrived after the continueResponse answer');
  await call('fetch_disable', target);

  // P3b1 nav_drain: the ring records main-frame commits and in-page
  // moves. Cursor first so the assertions see only this run's events.
  const navCursor = (await call('nav_drain', { ...target, after: 0, limit: 500 })).last;
  await call('navigate', { ...target, url: `${origin}/seed`, wait: true });
  await call('navigate', { ...target, url: `${origin}/page2`, wait: true });
  const navPair = await call('nav_drain', { ...target, after: navCursor, limit: 500 });
  const navEvents = navPair.events.filter((e) => e.kind === 'navigate');
  assert.equal(navEvents.length, 2, `expected exactly two navigate events: ${JSON.stringify(navPair.events)}`);
  assert.ok(navEvents[0].url.endsWith('/seed'), navEvents[0].url);
  assert.ok(navEvents[1].url.endsWith('/page2'), navEvents[1].url);
  console.log(`nav_drain -> commits ${navEvents[0].url} (title ${JSON.stringify(navEvents[0].title)}) then ${navEvents[1].url} (title ${JSON.stringify(navEvents[1].title)})`);

  // An in-page move lands as a navigate event too: pushState changes the
  // URL without a commit.
  await evaluate(target, `history.pushState({}, '', '/pushed')`);
  const pushed = await until(async () => {
    const d = await call('nav_drain', { ...target, after: navPair.last, limit: 500 });
    return d.events.find((e) => e.url.endsWith('/pushed')) ? d : null;
  });
  assert.equal(pushed.events.at(-1).url.endsWith('/pushed'), true);
  console.log(`nav_drain -> in-page pushState recorded ${pushed.events.at(-1).url}`);

  // evaluate live:true is the live gate class — it answers while a
  // navigation is in flight; live:false keeps the loader gate and gets
  // tab_busy during the same load.
  const slowNav = navigateAsync(`${origin}/slow-body`);
  await until(async () => {
    const s = await call('state', target);
    return s.page.loading === true ? true : null;
  }, 6000);
  const liveEval = await evaluate(target, 'document.readyState', false, true);
  assert.equal(typeof liveEval.value, 'string');
  assert.ok(liveEval.value.length > 0, `live evaluate returned ${JSON.stringify(liveEval)}`);
  await call('evaluate', { ...target, expression: '1', awaitPromise: false, live: false }, /^tab_busy:/);
  await call('stop', target);
  const slowNavRes = await slowNav;
  assert.equal(slowNavRes.isError, true, 'pending navigate did not reject');
  assert.match(slowNavRes.content[0].text, /^navigation_failed:/);
  await until(async () => {
    const s = await call('state', target);
    return s.page.loading === false ? true : null;
  });
  console.log(`evaluate live -> readyState "${liveEval.value}" during pending nav; live:false -> tab_busy`);

  // Cursor drain past the last seq returns nothing.
  const allNav = await call('nav_drain', { ...target, after: 0, limit: 500 });
  const navTail = await call('nav_drain', { ...target, after: allNav.last, limit: 500 });
  assert.deepEqual(navTail.events, [], 'cursor drain returned replayed nav events');
  console.log(`nav_drain -> cursor after last (${allNav.last}) returns no events`);

  // Room isolation and the remaining lifecycle tools.
  await call('show', { ...target, roomId: 'room-b' }, /^tab_not_found:/);
  await call('navigate', { roomId: 'room-b', tabId: opened.tabId, url: `${origin}/seed`, wait: true }, /^tab_not_found:/);
  await call('navigate', { ...target, url: `${origin}/redirect`, wait: true });
  await until(async () => (await evaluate(target, `document.getElementById('state')?.textContent`)).value === 'Room cookie present' ? true : null);
  // The rejected file:// redirect leaves Chromium's error page: the answer
  // and every later page shape name the address that failed and its code.
  const refused = await call('navigate', { ...target, url: `${origin}/redirect-file`, wait: true });
  assert.equal(refused.page.error?.url, `${origin}/redirect-file`, JSON.stringify(refused.page));
  assert.match(refused.page.error.code, /^ERR_/);
  const shown = await call('show', target);
  assert.deepEqual(shown.page.error, refused.page.error);
  assert.deepEqual(await call('close', target), { closed: true });
  assert.deepEqual((await call('list', { roomId })).tabs, []);
  await call('state', target, /^tab_not_found:/);
  console.log('HTTP redirects work; file URLs rejected; closed tab released');

  // P4c1 profiles: one persistent partition per profile name, shared by
  // every room that opens with it. Room A's tab ran profile 'work', so
  // its /seed cookie lives in persist:nusashell-profile-work.
  // (i) room B's 'work' tab sees the cookie; a 'other'-profile tab does
  // not. This replaces the retired per-room cookie-isolation check.
  const sharedTab = await call('open', { roomId: 'room-b', profile: 'work' });
  await call('navigate', { roomId: 'room-b', tabId: sharedTab.tabId, url: `${origin}/room-state`, wait: true });
  const sharedTarget = { roomId: 'room-b', tabId: sharedTab.tabId };
  assert.equal((await evaluate(sharedTarget, `document.getElementById('state').textContent`)).value, 'Room cookie present',
    'a same-profile tab in another room must see the partition cookie');
  const otherTab = await call('open', { roomId: 'room-b', profile: 'other' });
  await call('navigate', { roomId: 'room-b', tabId: otherTab.tabId, url: `${origin}/room-state`, wait: true });
  const otherTarget = { roomId: 'room-b', tabId: otherTab.tabId };
  assert.equal((await evaluate(otherTarget, `document.getElementById('state').textContent`)).value, 'No room cookie',
    'a different-profile tab must not see the partition cookie');
  await evaluate(sharedTarget, `document.cookie = 'p4c1=shared;path=/'`);
  await until(async () => String((await evaluate(sharedTarget, 'document.cookie')).value).includes('p4c1=shared') ? true : null);
  assert.ok(String((await evaluate(otherTarget, 'document.cookie')).value).includes('p4c1=shared') === false,
    'the JS cookie leaked across profiles');
  console.log('profile partitions -> same-profile rooms share cookies, other profiles isolated');

  // (ii) identity sets per-tab UA/locale/timezone overrides; "" restores.
  // Room A's tab is closed above, so run identity on the shared tab.
  const realUA = (await evaluate(sharedTarget, 'navigator.userAgent')).value;
  await call('identity', { ...sharedTarget, userAgent: 'P4C1Bot/1.0', locale: 'id-ID', timezone: '' });
  await until(async () => /P4C1Bot\/1\.0/.test(String((await evaluate(sharedTarget, 'navigator.userAgent')).value)) ? true : null);
  const hostTZ = (await evaluate(sharedTarget, `Intl.DateTimeFormat().resolvedOptions().timeZone`)).value;
  await call('identity', { ...sharedTarget, userAgent: '', locale: '', timezone: 'America/New_York' });
  await until(async () => (await evaluate(sharedTarget, `Intl.DateTimeFormat().resolvedOptions().timeZone`)).value === 'America/New_York' ? true : null);
  await call('identity', { ...sharedTarget, userAgent: '', locale: '', timezone: '' });
  await until(async () => {
    const ua = String((await evaluate(sharedTarget, 'navigator.userAgent')).value);
    const tz = (await evaluate(sharedTarget, `Intl.DateTimeFormat().resolvedOptions().timeZone`)).value;
    return !ua.includes('P4C1Bot') && tz === hostTZ ? true : null;
  });
  // "" cleared the override, so the browser's client hints are back —
  // a real-UA substitute would leave brands empty. 127.0.0.1 is a secure
  // context, so userAgentData exists.
  const brands = (await evaluate(sharedTarget, 'navigator.userAgentData ? navigator.userAgentData.brands.length : -1')).value;
  assert.ok(brands > 0, `userAgentData.brands empty after userAgent "" restore (${brands})`);
  console.log(`identity -> custom UA and timezone applied, "" restored real UA, host timezone, and client hints`);

  // (iii) profile_apply configures the tab's partition session: "" proxy
  // means direct; only unpacked extension directories load.
  const extDir = join(tmp, 'p4c1-ext');
  await mkdir(extDir, { recursive: true });
  await writeFile(join(extDir, 'manifest.json'), JSON.stringify({ manifest_version: 3, name: 'p4c1-smoke', version: '0.0.1' }));
  const plainFile = join(tmp, 'p4c1-plain.txt');
  await writeFile(plainFile, 'not an extension');
  const noManifest = join(tmp, 'p4c1-nomanifest');
  await mkdir(noManifest, { recursive: true });
  const applied = await call('profile_apply', { ...sharedTarget, proxy: '', extensions: [extDir, plainFile, noManifest] });
  assert.ok(applied.applied.includes('proxy'), `proxy missing from applied: ${JSON.stringify(applied)}`);
  assert.ok(applied.applied.includes(extDir), `extension dir missing from applied: ${JSON.stringify(applied)}`);
  assert.ok(applied.notApplied.includes(plainFile), `plain file not reported: ${JSON.stringify(applied)}`);
  assert.ok(applied.notApplied.includes(noManifest), `manifest-less dir not reported: ${JSON.stringify(applied)}`);
  console.log(`profile_apply -> proxy direct + extension applied; file and manifest-less dir reported notApplied`);

  // (iv) profile_clear is profile-scoped: it wipes the partition's
  // storage with no live tab — close the shared tab, clear 'work',
  // reopen, and the cookies are gone.
  await call('close', sharedTarget);
  await call('profile_clear', { profile: 'work' });
  const workTab = await call('open', { roomId: 'room-b', profile: 'work' });
  await call('navigate', { roomId: 'room-b', tabId: workTab.tabId, url: `${origin}/room-state`, wait: true });
  const workTarget = { roomId: 'room-b', tabId: workTab.tabId };
  assert.equal((await evaluate(workTarget, `document.getElementById('state').textContent`)).value, 'No room cookie',
    'profile_clear did not remove the partition cookie');
  assert.ok(!String((await evaluate(workTarget, 'document.cookie')).value).includes('p4c1'),
    'profile_clear did not remove the JS cookie');
  console.log('profile_clear -> partition cookies and storage wiped with no live tab');

  // (v) nav_drain records a loaded event when the main frame finishes.
  const navCursor2 = (await call('nav_drain', { ...workTarget, after: 0, limit: 500 })).last;
  await call('navigate', { ...workTarget, url: `${origin}/seed`, wait: true });
  const loadedEv = await until(async () => {
    const d = await call('nav_drain', { ...workTarget, after: navCursor2, limit: 500 });
    return d.events.find((e) => e.kind === 'loaded' && String(e.url).endsWith('/seed')) ?? null;
  });
  assert.equal(loadedEv.title, 'Native Browser Fixture');
  console.log(`nav_drain -> loaded event ${loadedEv.url} title ${JSON.stringify(loadedEv.title)}`);

  // A tab parked on an HTTP sign-in prompt still captures: the agent's
  // navigate screenshots the stashed tab, and the draw wait must not
  // stall on a page that runs no script. Each case gets its own 401
  // origin — answered credentials are reused per origin.
  const authServer = async () => {
    const srv = createServer((req, res) => {
      const want = 'Basic ' + Buffer.from('e2e:e2e-pass').toString('base64');
      if (req.headers.authorization === want) {
        res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' })
          .end('<!doctype html><title>Smoke Auth OK</title><h1>Smoke Auth OK</h1>');
      } else {
        res.writeHead(401, { 'WWW-Authenticate': 'Basic realm="smoke"', 'Content-Type': 'text/html; charset=utf-8' }).end('auth required');
      }
    });
    srv.listen(0, '127.0.0.1');
    await once(srv, 'listening');
    authServers.push(srv);
    return `http://127.0.0.1:${srv.address().port}`;
  };
  const authShot = async (room, prep, url, label) => {
    const tab = await call('open', { roomId: room, profile: 'work' });
    const t = { roomId: room, tabId: tab.tabId };
    if (prep) await call('navigate', { ...t, url: prep, wait: true });
    const navT = Date.now();
    const nav = await call('navigate', { ...t, url });
    const navMs = Date.now() - navT;
    assert.ok(nav.authPrompt?.id, `${label}: navigate carried no authPrompt: ${JSON.stringify(nav).slice(0, 200)}`);
    const shotT = Date.now();
    const [shot] = await call('screenshot', { ...t, format: 'png' });
    const shotMs = Date.now() - shotT;
    assert.ok(shotMs < 5000, `${label}: screenshot took ${shotMs}ms`);
    const png = Buffer.from(shot.data, 'base64');
    assert.equal(shot.mimeType, 'image/png');
    assert.equal(png.subarray(0, 8).toString('hex'), '89504e470d0a1a0a');
    console.log(`auth prompt screenshot -> ${label}: nav ${navMs}ms, screenshot ${shotMs}ms, PNG ${png.readUInt32BE(16)}×${png.readUInt32BE(20)}`);
  };
  await authShot('room-c', null, `${await authServer()}/auth`, 'new tab on a 401');
  await authShot('room-d', `${origin}/seed`, `${await authServer()}/auth`, 'shown-page tab on a 401');

  // Leave room B's tabs open: quitting the shell must still stop the bridge.
  child.kill('SIGTERM');
  await exited;
  await assert.rejects(fetch(endpoint, { signal: AbortSignal.timeout(2000) }), (error) => error.cause?.code === 'ECONNREFUSED');
  console.log('Desktop shutdown with an open native tab closed the MCP listener');
} catch (error) {
  testFailure = error;
  console.error(stdout.replaceAll(token, '[redacted]'), stderr.replaceAll(token, '[redacted]'));
  throw error;
} finally {
  if (child.exitCode === null && child.signalCode === null && child.pid !== undefined) {
    child.kill('SIGKILL');
    await exited.catch(() => {});
  }
  fixture.closeAllConnections();
  await new Promise((done) => fixture.close(done));
  for (const srv of authServers) {
    srv.closeAllConnections();
    await new Promise((done) => srv.close(done));
  }
  try {
    await rm(tmp, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 });
  } catch (cleanupError) {
    console.error('native browser smoke temp-dir cleanup failed:', cleanupError);
    if (!testFailure) throw cleanupError;
  }
}
