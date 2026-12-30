import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test, { mock } from 'node:test';
import { NativeBrowser, ProfileSessions, iconListener, navListeners } from '../src/native-browser.cjs';

// The D cases drive the owner's behavior through the bridge's own
// methods with fake webContents and fake app events — no Electron, no
// GUI, no page server. fakeContents is a minimal WebContents: an event
// emitter, the debugger stub open() attaches, and a loadURL the test
// controls. viewFactory/profile seams on NativeBrowser keep the whole
// thing inside plain node.

const ROOM = 'room-1';
const PROFILE = 'work';
const GOOD = 'https://good.test/';
const CERT_URL = 'https://bad-cert.test/';
const CERT_ERROR = 'net::ERR_CERT_AUTHORITY_INVALID';
const FP_A = 'AA:BB:CC:DD';
const FP_B = '11:22:33:44';
const FP_C = 'CD:EF:01:23';

const evt = () => ({ prevented: false, preventDefault() { this.prevented = true; } });

const fakeSession = () => ({
  setPermissionCheckHandler() {},
  setPermissionRequestHandler() {},
  setDisplayMediaRequestHandler() {},
  on() {},
  extensions: { loadExtension: () => Promise.resolve({}) },
});

const fakeContents = (id, loadImpl) => {
  const listeners = new Map();
  const contents = {
    id,
    url: 'about:blank',
    title: '',
    destroyed: false,
    loading: false,
    reloadCalls: [],
    on(event, fn) {
      const list = listeners.get(event) ?? [];
      list.push(fn);
      listeners.set(event, list);
      return contents;
    },
    once(event, fn) {
      const wrapped = (...args) => {
        contents.removeListener(event, wrapped);
        fn(...args);
      };
      return contents.on(event, wrapped);
    },
    removeListener(event, fn) {
      const list = listeners.get(event);
      if (!list) return contents;
      const index = list.indexOf(fn);
      if (index !== -1) list.splice(index, 1);
      return contents;
    },
    emit(event, ...args) {
      for (const fn of [...(listeners.get(event) ?? [])]) fn(...args);
    },
    setWindowOpenHandler() {},
    setBackgroundThrottling() {},
    getUserAgent: () => 'FakeBrowser/1.0',
    getURL: () => contents.url,
    getTitle: () => contents.title,
    isLoadingMainFrame: () => contents.loading,
    isDestroyed: () => contents.destroyed,
    loadURL: (href) => loadImpl(href),
    navigationHistory: {
      canGoBack: () => false, canGoForward: () => false, goBack() {}, goForward() {}, clear() {},
    },
    debugger: {
      attached: false,
      isAttached() { return this.attached; },
      attach() { this.attached = true; },
      detach() { this.attached = false; },
      on() {},
      sendCommand: () => Promise.resolve({}),
    },
    close() { contents.destroyed = true; contents.emit('destroyed'); },
    focus() {}, stop() {},
    reload() { contents.reloadCalls.push('reload'); },
    reloadIgnoringCache() { contents.reloadCalls.push('reloadIgnoringCache'); },
    capturePage: () => Promise.resolve({ isEmpty: () => true }),
  };
  return contents;
};

// defaultLoad commits the navigation like a successful page load.
const defaultLoad = (_nb, contents, href) => {
  contents.url = href;
  contents.title = 'Loaded';
  contents.emit('did-start-navigation', {}, href, false, true);
  contents.emit('did-navigate', {}, href);
  return Promise.resolve();
};

// fireCertError runs the app-level certificate-error listener body the
// way Chromium would for one challenge and reports what it did.
const fireCertError = (nb, contents, url, fingerprint, code = CERT_ERROR) => {
  const event = evt();
  const results = [];
  nb.certificateError(event, contents, url, code, { fingerprint }, (ok) => results.push(ok));
  return { prevented: event.prevented, results };
};

// certFailingLoad rejects certUrl the way Chromium does: the
// certificate-error event fires first, its callback decides, then
// loadURL rejects. Every other URL commits normally.
const certFailingLoad = (certUrl, fingerprint, code = CERT_ERROR) => (nb, contents, href) => {
  if (href !== certUrl) return defaultLoad(nb, contents, href);
  contents.emit('did-start-navigation', {}, href, false, true);
  const fp = typeof fingerprint === 'function' ? fingerprint() : fingerprint;
  const fired = fireCertError(nb, contents, href, fp, code);
  assert.deepEqual(fired.results, [false], 'the first certificate-error must be refused');
  return Promise.reject(new Error(code));
};

const makeBrowser = ({ load, log, blankSettleMs } = {}) => {
  const warnings = [];
  const userDataDir = mkdtempSync(join(tmpdir(), 'nb-security-'));
  const contents = [];
  let seq = 0;
  const nb = new NativeBrowser({
    userDataDir,
    log: log ?? ((message) => warnings.push(message)),
    blankSettleMs,
    profiles: new ProfileSessions(() => fakeSession()),
    viewFactory: () => {
      seq += 1;
      const wc = fakeContents(`wc-${seq}`, (href) => (load ?? defaultLoad)(nb, wc, href));
      const view = {
        webContents: wc,
        bounds: { x: 0, y: 0, width: 800, height: 600 },
        setVisible() {},
        setBounds(bounds) { view.bounds = bounds; },
        getBounds() { return view.bounds; },
      };
      contents.push(wc);
      return view;
    },
    spacerFactory: () => ({}),
    stashFactory: () => ({
      contentView: { addChildView() {}, removeChildView() {} },
      isDestroyed: () => false,
      destroy() {},
    }),
  });
  nb.attach({
    isDestroyed: () => false,
    isVisible: () => true,
    isMinimized: () => false,
    once: () => {},
    contentView: { addChildView() {}, removeChildView() {} },
  });
  return { nb, contents, userDataDir, warnings };
};

const setup = (t, options = {}) => {
  const made = makeBrowser(options);
  t.after(() => {
    made.nb.shutdown();
    rmSync(made.userDataDir, { recursive: true, force: true });
  });
  return made;
};

const navArgs = (tabId, url) => ({ roomId: ROOM, tabId, url, wait: true });
// openAt is the two-step open the bridge now exposes: open commits
// about:blank, navigate loads the first real page.
const openAt = async (nb, url, profile = PROFILE) => {
  const opened = await nb.open({ roomId: ROOM, profile });
  const nav = await nb.navigate(navArgs(opened.tabId, url));
  return { tabId: opened.tabId, ...nav };
};
const openGood = (nb) => openAt(nb, GOOD);

// D1: an untrusted certificate fails the load with certificate_untrusted
// carrying host and code, and the surviving tab's state shows it.
test('an untrusted certificate fails the load with certificate_untrusted and state carries certificate', async (t) => {
  const { nb } = setup(t, { load: certFailingLoad(CERT_URL, FP_A) });
  const opened = await openGood(nb);
  assert.equal(opened.page.url, GOOD);
  await assert.rejects(
    nb.navigate(navArgs(opened.tabId, CERT_URL)),
    (error) => error.message ===
      `certificate_untrusted: bad-cert.test presented a certificate that is not trusted (${CERT_ERROR})`,
  );
  const state = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.deepEqual(state.certificate, { host: 'bad-cert.test', code: CERT_ERROR });
  assert.deepEqual(Object.keys(state.certificate).sort(), ['code', 'host'], 'the fingerprint never reaches the wire');
  assert.equal(state.page.url, GOOD, 'the failed navigation kept the previous page');
});

// The settled rule: a certificate problem never drops a tab — the
// navigate that meets it fails with certificate_untrusted and the tab
// stays, so the Core can trust it and retry.
test('a certificate on the first navigate fails it and the tab stays trustable', async (t) => {
  const { nb, userDataDir } = setup(t, { load: certFailingLoad(CERT_URL, FP_A) });
  const opened = await nb.open({ roomId: ROOM, profile: PROFILE });
  assert.ok(opened.tabId);
  await assert.rejects(
    nb.navigate(navArgs(opened.tabId, CERT_URL)),
    (error) => error.message ===
      `certificate_untrusted: bad-cert.test presented a certificate that is not trusted (${CERT_ERROR})`,
  );
  const listed = await nb.list({ roomId: ROOM });
  assert.equal(listed.tabs.length, 1);
  assert.equal(listed.tabs[0].tabId, opened.tabId);
  assert.deepEqual(listed.tabs[0].certificate, { host: 'bad-cert.test', code: CERT_ERROR });
  const trusted = await nb.trustCertificate({ roomId: ROOM, tabId: opened.tabId, host: 'bad-cert.test' });
  assert.deepEqual(trusted, { trusted: true });
  const file = join(userDataDir, 'browser-trust', `${PROFILE}.json`);
  assert.deepEqual(JSON.parse(readFileSync(file, 'utf8')), [{ host: 'bad-cert.test', fingerprint: FP_A }]);
});

// #366: open waits for the about:blank commit's loading flag to settle;
// a commit that never does drops the tab with page_timeout instead of
// answering tab_busy to every later call.
test('open drops the tab with page_timeout when the blank commit never settles', async (t) => {
  const { nb } = setup(t, {
    blankSettleMs: 60,
    load: (_nb, contents, href) => {
      contents.loading = true;
      contents.url = href;
      return Promise.resolve();
    },
  });
  await assert.rejects(
    nb.open({ roomId: ROOM, profile: PROFILE }),
    /page_timeout: Native browser operation timed out/,
  );
  assert.deepEqual((await nb.list({ roomId: ROOM })).tabs, [], 'the unsettled tab was kept');
});

// D2: trust_certificate writes the profile trust file, and a second
// certificate-error with the same host and fingerprint is accepted.
test('trust_certificate writes the trust file and a matching certificate-error is accepted', async (t) => {
  const { nb, contents, userDataDir } = setup(t, { load: certFailingLoad(CERT_URL, FP_A) });
  const opened = await openGood(nb);
  await assert.rejects(nb.navigate(navArgs(opened.tabId, CERT_URL)), /certificate_untrusted/);
  const trusted = await nb.trustCertificate({ roomId: ROOM, tabId: opened.tabId, host: 'bad-cert.test' });
  assert.deepEqual(trusted, { trusted: true });
  const file = join(userDataDir, 'browser-trust', `${PROFILE}.json`);
  assert.deepEqual(JSON.parse(readFileSync(file, 'utf8')), [{ host: 'bad-cert.test', fingerprint: FP_A }]);
  // A committed navigation clears the pending certificate first.
  await nb.navigate(navArgs(opened.tabId, 'https://good.test/again'));
  const fired = fireCertError(nb, contents[0], CERT_URL, FP_A);
  assert.deepEqual(fired.results, [true]);
  assert.equal(fired.prevented, true);
  const state = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.equal('certificate' in state, false, 'an accepted certificate leaves no pending state');
});

// D3: a changed fingerprint on the trusted host prompts again — the
// second navigate to the same host presents a different certificate.
test('a changed fingerprint on a trusted host prompts again', async (t) => {
  let fingerprint = FP_A;
  const { nb } = setup(t, { load: certFailingLoad(CERT_URL, () => fingerprint) });
  const opened = await openGood(nb);
  await assert.rejects(nb.navigate(navArgs(opened.tabId, CERT_URL)), /certificate_untrusted/);
  await nb.trustCertificate({ roomId: ROOM, tabId: opened.tabId, host: 'bad-cert.test' });
  fingerprint = FP_B;
  await assert.rejects(nb.navigate(navArgs(opened.tabId, CERT_URL)), /certificate_untrusted/);
  const state = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.deepEqual(state.certificate, { host: 'bad-cert.test', code: CERT_ERROR });
});

// D4: trust_certificate needs a pending certificate for the same host.
test('trust_certificate refuses with no pending certificate or a different host', async (t) => {
  const { nb } = setup(t, { load: certFailingLoad(CERT_URL, FP_A) });
  const opened = await openGood(nb);
  await assert.rejects(
    nb.trustCertificate({ roomId: ROOM, tabId: opened.tabId, host: 'bad-cert.test' }),
    /invalid_arguments: no untrusted certificate for that host is pending on this tab/,
  );
  await assert.rejects(nb.navigate(navArgs(opened.tabId, CERT_URL)), /certificate_untrusted/);
  await assert.rejects(
    nb.trustCertificate({ roomId: ROOM, tabId: opened.tabId, host: 'other.test' }),
    /invalid_arguments: no untrusted certificate for that host is pending on this tab/,
  );
  const trusted = await nb.trustCertificate({ roomId: ROOM, tabId: opened.tabId, host: 'BAD-CERT.TEST' });
  assert.deepEqual(trusted, { trusted: true }, 'host matching is case-insensitive');
});

// A certificate-error on a subresource — a host other than the page's
// main frame — is refused without pending state; the trust check still
// applies to it, and only the main frame's failure sets certificate.
test('a subresource certificate-error does not set certificate; the main frame does', async (t) => {
  const { nb, contents, userDataDir } = setup(t);
  const opened = await openGood(nb);
  const dir = join(userDataDir, 'browser-trust');
  mkdirSync(dir, { recursive: true });
  writeFileSync(join(dir, `${PROFILE}.json`), JSON.stringify([{ host: 'cdn.other.test', fingerprint: FP_C }]));
  const trustedSub = fireCertError(nb, contents[0], 'https://cdn.other.test/lib.js', FP_C);
  assert.deepEqual(trustedSub.results, [true], 'a trusted subresource certificate is still accepted');
  assert.equal(trustedSub.prevented, true);
  const untrustedSub = fireCertError(nb, contents[0], 'https://cdn.other.test/evil.png', FP_B);
  assert.deepEqual(untrustedSub.results, [false]);
  assert.equal(untrustedSub.prevented, false);
  let state = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.equal('certificate' in state, false, 'a subresource failure must not pend certificate');
  const main = fireCertError(nb, contents[0], 'https://good.test/deep', FP_A);
  assert.deepEqual(main.results, [false]);
  state = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.deepEqual(state.certificate, { host: 'good.test', code: CERT_ERROR });
});

// D5: a corrupt trust file reads as empty and warns to the app log.
test('a corrupt trust file reads as empty and warns', async (t) => {
  const { nb, userDataDir, warnings } = setup(t, { load: certFailingLoad(CERT_URL, FP_A) });
  const dir = join(userDataDir, 'browser-trust');
  mkdirSync(dir, { recursive: true });
  writeFileSync(join(dir, `${PROFILE}.json`), '{ this is not json');
  const opened = await openGood(nb);
  await assert.rejects(nb.navigate(navArgs(opened.tabId, CERT_URL)), /certificate_untrusted/);
  assert.ok(
    warnings.some((message) => message.includes('browser-trust')),
    `expected a trust-file warning, got ${JSON.stringify(warnings)}`,
  );
});

// D6: login surfaces authPrompt in state; the right id answers with the
// credentials, a stale id is no_auth_prompt and never re-calls back.
test('login surfaces authPrompt in state and auth_answer resolves it once', async (t) => {
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  const calls = [];
  const cb = (...args) => calls.push(args);
  const event = evt();
  nb.login(event, contents[0], { url: 'https://app.test/private' }, { isProxy: false, realm: 'Staff Only' }, cb);
  assert.equal(event.prevented, true);
  const state = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.deepEqual(Object.keys(state.authPrompt).sort(), ['id', 'origin', 'realm'], 'the callback never reaches the wire');
  assert.match(state.authPrompt.id, /^[0-9a-f]{16}$/);
  assert.equal(state.authPrompt.origin, 'https://app.test');
  assert.equal(state.authPrompt.realm, 'Staff Only');
  const listed = await nb.list({ roomId: ROOM });
  assert.equal(listed.tabs[0].authPrompt.id, state.authPrompt.id, 'list carries the same prompt');
  const answered = await nb.authAnswer({
    roomId: ROOM, tabId: opened.tabId, id: state.authPrompt.id,
    cancel: false, username: 'alice', password: 's3cret',
  });
  assert.deepEqual(answered, { answered: true });
  assert.deepEqual(calls, [['alice', 's3cret']]);
  await assert.rejects(
    nb.authAnswer({ roomId: ROOM, tabId: opened.tabId, id: state.authPrompt.id, cancel: false, username: 'x', password: 'y' }),
    /no_auth_prompt: The sign-in prompt is no longer open/,
  );
  assert.equal(calls.length, 1, 'the login callback was invoked twice');
  const after = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.equal('authPrompt' in after, false);
});

// D7: cancel answers the callback with no arguments — Chromium shows
// the server's own 401 page.
test('auth_answer cancel declines the prompt without credentials', async (t) => {
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  const calls = [];
  nb.login(evt(), contents[0], { url: 'https://app.test/' }, { isProxy: false }, (...args) => calls.push(args));
  const { authPrompt } = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  const answered = await nb.authAnswer({
    roomId: ROOM, tabId: opened.tabId, id: authPrompt.id,
    cancel: true, username: '', password: '',
  });
  assert.deepEqual(answered, { answered: true });
  assert.deepEqual(calls, [[]], 'cancel must invoke the callback with no arguments');
});

// D8: the 240000 ms safety timer fires the callback once and the prompt
// leaves the state surface.
test('the sign-in prompt times out after 240000 ms', async (t) => {
  mock.timers.enable({ apis: ['setTimeout'] });
  t.after(() => mock.timers.reset());
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  const calls = [];
  nb.login(evt(), contents[0], { url: 'https://app.test/' }, { isProxy: false, realm: 'R' }, (...args) => calls.push(args));
  const state = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.ok(state.authPrompt, 'the prompt never reached the state surface');
  mock.timers.tick(240000);
  mock.timers.reset();
  assert.deepEqual(calls, [[]], 'the timeout must cancel the challenge once');
  const after = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.equal('authPrompt' in after, false);
});

// D9: a second login challenge while a prompt is open is declined at
// once; the first prompt stays answerable.
test('a second login challenge while a prompt is open is declined at once', async (t) => {
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  const first = [];
  const second = [];
  nb.login(evt(), contents[0], { url: 'https://a.test/' }, { isProxy: false, realm: 'R1' }, (...args) => first.push(args));
  nb.login(evt(), contents[0], { url: 'https://b.test/' }, { isProxy: false, realm: 'R2' }, (...args) => second.push(args));
  assert.deepEqual(second, [[]], 'the second challenge was not declined at once');
  assert.deepEqual(first, [], 'the open prompt was disturbed');
  const state = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.equal(state.authPrompt.origin, 'https://a.test');
  assert.equal(state.authPrompt.realm, 'R1');
});

// The app-level listeners pass proxy challenges and webContents that
// are no native tab straight through, exactly like Chromium's defaults.
test('app-level events pass proxy challenges and non-tab webContents through', async (t) => {
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  const calls = [];
  const cb = (...args) => calls.push(args);
  const proxyEvent = evt();
  nb.login(proxyEvent, contents[0], { url: 'https://a.test/' }, { isProxy: true, realm: 'R' }, cb);
  const foreignEvent = evt();
  nb.login(foreignEvent, { id: 'wc-foreign' }, { url: 'https://a.test/' }, { isProxy: false, realm: 'R' }, cb);
  assert.equal(proxyEvent.prevented, false);
  assert.equal(foreignEvent.prevented, false);
  const foreignCert = evt();
  const certResults = [];
  nb.certificateError(foreignCert, { id: 'wc-foreign' }, CERT_URL, CERT_ERROR, { fingerprint: FP_A }, (ok) => certResults.push(ok));
  assert.equal(foreignCert.prevented, false);
  assert.deepEqual(certResults, [false]);
  assert.deepEqual(calls, [[], []]);
  const state = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.equal('authPrompt' in state, false);
  assert.equal('certificate' in state, false);
});

// E1 (#356): a navigation whose load meets a sign-in challenge returns
// with the prompt instead of waiting out the load — the load keeps
// running underneath and contents.stop is never called.
test('navigate returns when the sign-in prompt opens while the load runs', async (t) => {
  const AUTH_URL = 'https://auth.test/private';
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  const { nb, contents } = setup(t, {
    load: (browser, wc, href) => {
      if (href !== AUTH_URL) return defaultLoad(browser, wc, href);
      browser.login(evt(), wc, { url: href }, { isProxy: false, realm: 'Staff Only' }, () => {});
      return gate;
    },
  });
  const opened = await openGood(nb);
  let stopped = false;
  contents[0].stop = () => { stopped = true; };
  const result = await nb.navigate(navArgs(opened.tabId, AUTH_URL));
  assert.equal(result.authPrompt.origin, 'https://auth.test');
  assert.equal(result.authPrompt.realm, 'Staff Only');
  assert.match(result.authPrompt.id, /^[0-9a-f]{16}$/);
  assert.equal(stopped, false, 'the parked load must not be stopped');
  release();
});

// E2 (#356): the load a sign-in prompt set free can still fail later —
// its rejection is handled, never an unhandledRejection.
test('the load left running by a sign-in prompt rejects without an unhandled rejection', async (t) => {
  const AUTH_URL = 'https://auth.test/private';
  let fail;
  const gate = new Promise((_, reject) => { fail = reject; });
  const { nb } = setup(t, {
    load: (browser, wc, href) => {
      if (href !== AUTH_URL) return defaultLoad(browser, wc, href);
      browser.login(evt(), wc, { url: href }, { isProxy: false }, () => {});
      return gate;
    },
  });
  const opened = await openGood(nb);
  const result = await nb.navigate(navArgs(opened.tabId, AUTH_URL));
  assert.ok(result.authPrompt, 'the prompt did not reach the navigate result');
  let unhandled = null;
  const onUnhandled = (reason) => { unhandled = reason; };
  process.on('unhandledRejection', onUnhandled);
  t.after(() => process.removeListener('unhandledRejection', onUnhandled));
  fail(new Error('net::ERR_ABORTED'));
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.equal(unhandled, null, 'the parked load raised an unhandled rejection');
});

// E3 (#356): a navigation with no sign-in challenge answers exactly as
// before — the page result, no authPrompt key.
test('navigate without a sign-in challenge is unchanged', async (t) => {
  const { nb } = setup(t);
  const opened = await openGood(nb);
  const result = await nb.navigate(navArgs(opened.tabId, 'https://plain.test/'));
  assert.equal(result.page.url, 'https://plain.test/');
  assert.equal('authPrompt' in result, false);
});

// F1 (#359): hard picks reloadIgnoringCache, plain picks reload — the
// two variants never mix.
test('reload hard bypasses the cache and a plain reload does not', async (t) => {
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  await nb.reload({ roomId: ROOM, tabId: opened.tabId, hard: true, wait: false });
  await nb.reload({ roomId: ROOM, tabId: opened.tabId, hard: false, wait: false });
  assert.deepEqual(contents[0].reloadCalls, ['reloadIgnoringCache', 'reload']);
});

// F2 (#359): wait:false is a live op — it answers while the main frame
// is still loading; wait:true on the same tab is refused tab_busy.
test('reload without wait answers while the tab is loading', async (t) => {
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  contents[0].loading = true;
  const result = await nb.reload({ roomId: ROOM, tabId: opened.tabId, hard: false, wait: false });
  assert.equal(result.page.url, GOOD);
  await assert.rejects(
    nb.reload({ roomId: ROOM, tabId: opened.tabId, hard: false, wait: true }),
    /tab_busy/,
  );
});

// F3 (#359): wait:true holds the call until the main frame's
// did-stop-loading — a did-fail-load with a real error code settles it
// first, with the failure on the page; an aborted one (-3) is the reload
// replacing the old load.
test('reload with wait answers on did-stop-loading and on did-fail-load', async (t) => {
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  const target = { roomId: ROOM, tabId: opened.tabId, hard: false, wait: true };

  let settled = false;
  const pending = nb.reload(target).then((result) => { settled = true; return result; });
  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.equal(settled, false, 'a waiting reload answered before the load settled');
  assert.deepEqual(contents[0].reloadCalls, ['reload'], 'the listeners arm before the reload call');
  contents[0].emit('did-stop-loading');
  const result = await pending;
  assert.equal(result.page.url, GOOD);

  const failing = nb.reload(target);
  await new Promise((resolve) => setTimeout(resolve, 20));
  contents[0].emit('did-fail-load', {}, -105, 'ERR_NAME_NOT_RESOLVED', GOOD, true);
  assert.deepEqual((await failing).page.error, { url: GOOD, code: 'ERR_NAME_NOT_RESOLVED' });
  contents[0].emit('did-navigate', {}, GOOD);

  const aborted = nb.reload(target);
  await new Promise((resolve) => setTimeout(resolve, 20));
  contents[0].emit('did-fail-load', {}, -3, 'ERR_ABORTED', GOOD, true);
  contents[0].emit('did-stop-loading');
  assert.equal('error' in (await aborted).page, false, 'an aborted load became a page error');
});

// failingLoad ends deadUrl the way Electron does: did-fail-load on the
// error page's commit, did-finish-load after it, and a rejected loadURL.
const DEAD = 'https://dead.test/x';
const failingLoad = (nb, contents, href) => {
  if (href !== DEAD) return defaultLoad(nb, contents, href);
  contents.emit('did-start-navigation', {}, href, false, true);
  contents.url = href;
  contents.title = 'dead.test/x';
  contents.emit('did-fail-load', {}, -102, 'ERR_CONNECTION_REFUSED', href, true);
  contents.emit('did-finish-load');
  return Promise.reject(new Error('ERR_CONNECTION_REFUSED'));
};

// #360: a page that failed to load is the page's state. The tab stays, its
// url is the error page's, the visit is not recorded, and another commit
// clears it.
test('a failed first page keeps its tab and carries the error until another page commits', async (t) => {
  const { nb } = setup(t, { load: failingLoad });
  const opened = await openAt(nb, DEAD, 'default');
  assert.deepEqual(opened.page.error, { url: DEAD, code: 'ERR_CONNECTION_REFUSED' });
  assert.equal(opened.page.url, 'chrome-error://chromewebdata/');
  assert.equal(opened.page.title, '');
  assert.equal(nb.tabCount, 1, 'the failed tab was dropped');
  const drained = await nb.navDrain({ roomId: ROOM, tabId: opened.tabId, after: 0, limit: 10 });
  assert.deepEqual(drained.events, [], 'a failed page was recorded as a visit');
  const next = await nb.navigate(navArgs(opened.tabId, GOOD));
  assert.equal(next.page.url, GOOD);
  assert.equal('error' in next.page, false);
});

test('a subframe failure and a canceled load are not page errors', async (t) => {
  const canceled = (nb, contents, href) => (href === DEAD
    ? Promise.reject(new Error('ERR_ABORTED')) : defaultLoad(nb, contents, href));
  const { nb, contents } = setup(t, { load: canceled });
  const opened = await openGood(nb);
  contents[0].emit('did-fail-load', {}, -102, 'ERR_CONNECTION_REFUSED', DEAD, false);
  contents[0].emit('did-fail-load', {}, -3, 'ERR_ABORTED', DEAD, true);
  await assert.rejects(nb.navigate(navArgs(opened.tabId, DEAD)), /navigation_failed/);
  const { page } = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.equal('error' in page, false);
  assert.equal(page.url, GOOD);
});

// A canceled load over an error page must not answer with the old error.
test('a canceled load over an error page is still a canceled load', async (t) => {
  let abort = false;
  const { nb } = setup(t, { load: (b, contents, href) => (abort ? Promise.reject(new Error('ERR_ABORTED')) : failingLoad(b, contents, href)) });
  const opened = await openAt(nb, DEAD, 'default');
  abort = true;
  await assert.rejects(nb.navigate(navArgs(opened.tabId, GOOD)), /navigation_failed/);
});

test('history reports both directions and answers an in-page or failed step', async (t) => {
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  const target = { roomId: ROOM, tabId: opened.tabId };
  assert.deepEqual([opened.page.canGoBack, opened.page.canGoForward], [false, false]);
  contents[0].navigationHistory = {
    canGoBack: () => true, canGoForward: () => true,
    goBack: () => setImmediate(() => contents[0].emit('did-navigate-in-page', {}, GOOD, true)),
    goForward: () => setImmediate(() => contents[0].emit('did-fail-load', {}, -105, 'ERR_NAME_NOT_RESOLVED', DEAD, true)),
  };
  const back = await nb.history({ ...target, delta: -1 });
  assert.deepEqual([back.page.canGoBack, back.page.canGoForward], [true, true]);
  const forward = await nb.history({ ...target, delta: 1 });
  assert.deepEqual(forward.page.error, { url: DEAD, code: 'ERR_NAME_NOT_RESOLVED' });
});

// F4 (#359): a waiting reload resolves the moment the sign-in prompt
// opens — the parked load keeps running underneath, like navigate.
test('reload with wait resolves when the sign-in prompt opens', async (t) => {
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  const pending = nb.reload({ roomId: ROOM, tabId: opened.tabId, hard: false, wait: true });
  nb.login(evt(), contents[0], { url: GOOD }, { isProxy: false, realm: 'Staff' }, () => {});
  const result = await pending;
  assert.equal(result.authPrompt.origin, 'https://good.test');
  assert.equal(result.authPrompt.realm, 'Staff');
});

// F5 (#359): a waiting reload whose load fails under a pending
// certificate answers certificate_untrusted — the plain load error
// lets #load map it like a failed loadURL, not a bare navigation_failed.
test('a waiting reload that fails under a pending certificate answers certificate_untrusted', async (t) => {
  const { nb, contents } = setup(t, { load: certFailingLoad(CERT_URL, FP_A) });
  const opened = await openGood(nb);
  await assert.rejects(nb.navigate(navArgs(opened.tabId, CERT_URL)), /certificate_untrusted/);
  const reloading = nb.reload({ roomId: ROOM, tabId: opened.tabId, hard: false, wait: true });
  await new Promise((resolve) => setTimeout(resolve, 20));
  // Chromium raises the certificate challenge, then the load fails.
  fireCertError(nb, contents[0], CERT_URL, FP_A);
  contents[0].emit('did-fail-load', {}, -202, CERT_ERROR, CERT_URL, true);
  await assert.rejects(reloading, /certificate_untrusted/);
});

test('the tab icon is loaded through its profile session, bounded, and dropped with the site', async () => {
  const contents = new EventEmitter();
  let url = 'https://a.test/x';
  contents.getURL = () => url;
  contents.getTitle = () => '';
  contents.isDestroyed = () => false;
  const asked = [];
  const answers = {
    'https://a.test/huge.png': () => new Response(Buffer.alloc(256 * 1024 + 1)),
    'https://a.test/gone.png': () => new Response('', { status: 404 }),
    'https://a.test/icon.png': () => new Response('icon'),
    'https://a.test/slow.png': () => new Promise((resolve) => { answers.release = () => resolve(new Response('slow')); }),
  };
  const tab = {
    nav: { seq: 0, events: [] }, contents, icon: null, iconOrigin: null, iconSeq: 0,
    session: { fetch: async (link, options) => { asked.push([link, options.credentials]); return answers[link](); } },
  };
  navListeners(contents, tab);
  iconListener(contents, tab);
  const settled = () => new Promise((resolve) => setTimeout(resolve, 20));
  contents.emit('page-favicon-updated', {}, ['https://a.test/huge.png', 'https://a.test/gone.png', 'file:///etc/passwd', 'https://a.test/icon.png']);
  await settled();
  assert.deepEqual(asked, ['huge', 'gone', 'icon'].map((n) => [`https://a.test/${n}.png`, 'include']));
  assert.equal(tab.icon.data.toString(), 'icon');
  assert.match(tab.icon.id, /^[0-9a-f]{16}$/);

  contents.emit('did-navigate', {}, 'https://a.test/y');
  assert.ok(tab.icon, 'a page of the same site dropped the icon');
  contents.emit('page-favicon-updated', {}, ['https://a.test/slow.png']);
  url = 'https://b.test/';
  contents.emit('did-navigate', {}, url);
  assert.equal(tab.icon, null, 'another site kept the icon');
  answers.release();
  await settled();
  assert.equal(tab.icon, null, 'a late icon landed on another site');
  contents.emit('page-favicon-updated', {}, ['data:image/svg+xml,%3Csvg/%3E']);
  await settled();
  assert.equal(tab.icon.data.toString(), '<svg/>');
  contents.emit('did-fail-load', {}, -105, 'ERR_NAME_NOT_RESOLVED', url, true);
  assert.equal(tab.icon, null, 'an error page kept the icon');
});

// #381 G1: Core's cancel carries no credential keys at all — the schema
// marks them optional and authAnswer still declines the challenge bare.
test('auth_answer cancel without credential keys declines the prompt', async (t) => {
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  const calls = [];
  nb.login(evt(), contents[0], { url: 'https://app.test/' }, { isProxy: false }, (...args) => calls.push(args));
  const { authPrompt } = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  const answered = await nb.authAnswer({ roomId: ROOM, tabId: opened.tabId, id: authPrompt.id, cancel: true });
  assert.deepEqual(answered, { answered: true });
  assert.deepEqual(calls, [[]], 'cancel must invoke the callback with no arguments');
});

// #381 G2: a credential answer missing either half is refused and the
// prompt stays open, its callback never invoked; empty strings are a
// real answer, not a missing one.
test('auth_answer without both credentials is refused and the prompt stays', async (t) => {
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  const calls = [];
  nb.login(evt(), contents[0], { url: 'https://app.test/' }, { isProxy: false }, (...args) => calls.push(args));
  const { authPrompt } = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  const base = { roomId: ROOM, tabId: opened.tabId, id: authPrompt.id, cancel: false };
  for (const extra of [{}, { username: 'alice' }, { password: 's3cret' }]) {
    await assert.rejects(
      nb.authAnswer({ ...base, ...extra }),
      /invalid_arguments: username and password are required unless cancel is true/,
    );
    const still = await nb.state({ roomId: ROOM, tabId: opened.tabId });
    assert.equal(still.authPrompt.id, authPrompt.id, 'a refused answer closed the prompt');
  }
  assert.deepEqual(calls, [], 'a refused answer reached the login callback');
  const answered = await nb.authAnswer({ ...base, username: '', password: '' });
  assert.deepEqual(answered, { answered: true });
  assert.deepEqual(calls, [['', '']], 'empty strings are a credential answer');
});

// #381 G3: stop halts the load first and only then declines the prompt —
// the callback runs bare, the prompt leaves the state, and its timer
// cannot fire a second answer.
test('stop declines the sign-in prompt after halting the load', async (t) => {
  mock.timers.enable({ apis: ['setTimeout'] });
  t.after(() => mock.timers.reset());
  const { nb, contents } = setup(t);
  const opened = await openGood(nb);
  const order = [];
  const calls = [];
  contents[0].stop = () => order.push('stop');
  nb.login(evt(), contents[0], { url: 'https://app.test/' }, { isProxy: false }, (...args) => {
    order.push('callback');
    calls.push(args);
  });
  const { authPrompt } = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  const result = await nb.stop({ roomId: ROOM, tabId: opened.tabId });
  assert.deepEqual(order, ['stop', 'callback'], 'stop must run before the login callback');
  assert.deepEqual(calls, [[]], 'stop declines the challenge bare');
  assert.equal('authPrompt' in result, false);
  const after = await nb.state({ roomId: ROOM, tabId: opened.tabId });
  assert.equal('authPrompt' in after, false);
  mock.timers.tick(240000);
  mock.timers.reset();
  assert.equal(calls.length, 1, 'the cleared timer answered the prompt again');
});

// parkedAuth parks AUTH_URL the way a sign-in challenge does: the load
// reports the prompt and never commits, so the tab stays blank with
// navTarget on AUTH_URL. A later load of the same URL either parks again
// or, with commitOnRepeat, commits like a real page.
const parkedAuth = (AUTH_URL, loads, { commitOnRepeat = false } = {}) => (nb, contents, href) => {
  loads.push(href);
  if (href !== AUTH_URL) return defaultLoad(nb, contents, href);
  contents.emit('did-start-navigation', {}, href, false, true);
  if (loads.filter((u) => u === AUTH_URL).length > 1) {
    if (!commitOnRepeat) return new Promise(() => {});
    contents.url = href;
    contents.title = 'Loaded';
    contents.emit('did-navigate', {}, href);
    contents.emit('did-finish-load');
    return Promise.resolve();
  }
  nb.login(evt(), contents, { url: href }, { isProxy: false, realm: 'Staff Only' }, () => {});
  return new Promise(() => {});
};

// #381 G4: a tab still blank on its navTarget reloads that target — the
// pending page, not about:blank — plain and hard alike.
test('reload on a blank tab loads its navTarget instead of about:blank', async (t) => {
  const AUTH_URL = 'https://auth.test/private';
  const loads = [];
  const { nb, contents } = setup(t, { load: parkedAuth(AUTH_URL, loads) });
  // The parked challenge must be the tab's first real navigation: only
  // then does the tab stay blank with navTarget on the pending page.
  const opened = await nb.open({ roomId: ROOM, profile: PROFILE });
  const parked = await nb.navigate(navArgs(opened.tabId, AUTH_URL));
  assert.ok(parked.authPrompt, 'the challenge never opened a prompt');
  assert.equal(contents[0].reloadCalls.length, 0);

  await nb.reload({ roomId: ROOM, tabId: opened.tabId, hard: false, wait: false });
  assert.equal(loads.at(-1), AUTH_URL, 'a plain reload did not load the pending target');
  assert.deepEqual(contents[0].reloadCalls, [], 'a blank tab reloaded about:blank');

  await nb.reload({ roomId: ROOM, tabId: opened.tabId, hard: true, wait: false });
  assert.equal(loads.at(-1), AUTH_URL, 'a hard reload bypassed the pending target');
  assert.deepEqual(contents[0].reloadCalls, [], 'a hard reload reloaded about:blank');
});

// The waiting variant resolves through #load like navigate does.
test('a waiting reload on a blank tab loads its navTarget', async (t) => {
  const AUTH_URL = 'https://auth.test/private';
  const loads = [];
  const { nb } = setup(t, { load: parkedAuth(AUTH_URL, loads, { commitOnRepeat: true }) });
  const opened = await nb.open({ roomId: ROOM, profile: PROFILE });
  await nb.navigate(navArgs(opened.tabId, AUTH_URL));
  const result = await nb.reload({ roomId: ROOM, tabId: opened.tabId, hard: false, wait: true });
  assert.equal(loads.at(-1), AUTH_URL, 'the waiting reload did not load the pending target');
  assert.equal(result.page.url, AUTH_URL);
});
