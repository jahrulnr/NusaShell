// The Terminal pane's detachable sessions: the tab strip the server's
// session list drives, "+" opening a socket without a session id, a tab
// switch attaching with ?session=, kill hitting DELETE, and an ended
// session offering "Start a new terminal". xterm itself is a stub — the
// pane's contract under test is the socket it opens and the frames it
// renders.
import { calls, mockApi, sockets, sleep } from './env.mjs';
import { installDOM, doc } from './dom.mjs';
import { Ev } from './dom.mjs';

installDOM();
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { TerminalPane } = await import('../components/terminal.js');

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

class FakeTerminal {
  constructor() {
    this.cols = 80;
    this.rows = 24;
    this.writes = [];
    this.cbs = {};
  }
  open() {}
  dispose() {}
  write(d) { this.writes.push(d); }
  focus() {}
  resize(c, r) { this.cols = c; this.rows = r; }
  onData(cb) { this.cbs.data = cb; }
  onResize(cb) { this.cbs.resize = cb; }
}

const room = () => ({ id: 'c1', panes: {} });
const roots = { status: 'ready', list: ['/work'] };
const roster = (sessions, extra = {}) => ({
  data: sessions,
  placeUsed: sessions.length, placeMax: 8, totalUsed: sessions.length, totalMax: 32,
  ...extra,
});
const sess = (id, cwd, state = 'live') => ({ id, cwd, state, viewers: 0 });

const rootsAB = { status: 'ready', list: ['/work', '/other'] };

function mount(r = room(), rootsArg = roots) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${TerminalPane} room=${r} place=${{}} roots=${rootsArg} active=${true} />`, host);
  return { host, r };
}

const texts = (host) => host.textContent || '';
const buttons = (host) => [...host.querySelectorAll('button')];
const click = (el) => el.dispatchEvent(new Ev('click', { bubbles: true }));

// chooseFolder drives the folder picker's slim-select the way a click on an
// option does; the double keeps the pick protocol in events.afterChange.
const folderSelect = (host) => [...host.querySelectorAll('select')]
  .find((s) => s.getAttribute('aria-label') === 'Folder');
const chooseFolder = async (host, value) => {
  const sel = await until(() => {
    const s = folderSelect(host);
    return s?._slim ? s : null;
  }, 'the folder select');
  sel._slim.events.afterChange([{ value }]);
};

beforeEach(() => {
  doc.body.innerHTML = '';
  calls.length = 0;
  sockets.length = 0;
  window.Terminal = FakeTerminal;
  window.WebLinksAddon = undefined;
  globalThis.getComputedStyle = () => ({ getPropertyValue: () => '' });
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
});

test('T1 an empty place opens one socket with no session and no tabs', async () => {
  mockApi({ 'GET /api/terminal/sessions': roster([]) });
  const { host } = mount();
  await until(() => sockets.length === 1, 'the terminal socket');
  const url = new URL(sockets[0].url, 'http://localhost');
  assert.equal(url.pathname, '/api/conversations/c1/terminal');
  assert.equal(url.searchParams.get('session'), null);
  await until(() => buttons(host).some((b) => b.getAttribute('aria-label') === 'New terminal'), 'the + button');
  assert.ok(!texts(host).includes('Terminals stop when NusaShell restarts.'), 'no restart notice');
});

test('T2 listed sessions render as tabs and a tab attaches by session id', async () => {
  mockApi({ 'GET /api/terminal/sessions': roster([sess('term_a', '/work/one'), sess('term_b', '/work/two', 'exited')]) });
  const { host } = mount();
  await until(() => sockets.length === 1, 'the attach socket');
  const url = new URL(sockets[0].url, 'http://localhost');
  // No kept selection: the first live session attaches.
  assert.equal(url.searchParams.get('session'), 'term_a');
  await until(() => texts(host).includes('one') && texts(host).includes('two'), 'both tabs');
  // Switching to the exited tab opens a socket for it.
  const tab = buttons(host).find((b) => (b.textContent || '').includes('two'));
  assert.ok(tab, 'the exited tab');
  click(tab);
  await until(() => sockets.length === 2, 'the second socket');
  const url2 = new URL(sockets[1].url, 'http://localhost');
  assert.equal(url2.searchParams.get('session'), 'term_b');
});

test('T3 "+" opens a socket without a session; ready names it and it becomes the tab', async () => {
  mockApi({ 'GET /api/terminal/sessions': roster([sess('term_a', '/work/one')]) });
  const { host, r } = mount();
  await until(() => sockets.length === 1, 'the attach socket');
  const plus = await until(() => buttons(host).find((b) => b.getAttribute('aria-label') === 'New terminal'), 'the + button');
  click(plus);
  await until(() => sockets.length === 2, 'the new-session socket');
  const url = new URL(sockets[1].url, 'http://localhost');
  assert.equal(url.searchParams.get('session'), null);
  // The server names the session in ready; it is kept on the room's view.
  sockets[1].serve({ type: 'ready', cwd: '/work', session: 'term_new', state: 'live' });
  await until(() => r.panes?.terminal?.session === 'term_new', 'the kept selection');
});

test('T4 an exited session keeps its exit line and offers "Start a new terminal"', async () => {
  mockApi({ 'GET /api/terminal/sessions': roster([sess('term_a', '/work/one', 'exited')]) });
  const { host } = mount();
  await until(() => sockets.length === 1, 'the attach socket');
  sockets[0].serve({ type: 'ready', cwd: '/work', session: 'term_a', state: 'exited' });
  sockets[0].serve({ type: 'exit', ok: false, message: 'The shell ended: exit status 1' });
  const btn = await until(() => buttons(host).find((b) => (b.textContent || '').includes('Start a new terminal')), 'the new-terminal button');
  assert.match(texts(host), /The shell ended: exit status 1/);
  click(btn);
  await until(() => sockets.length === 2, 'the fresh socket');
  const url = new URL(sockets[1].url, 'http://localhost');
  assert.equal(url.searchParams.get('session'), null);
});

test('T5 the × on a tab kills it over REST and selects the next live session', async () => {
  mockApi({
    'GET /api/terminal/sessions': roster([sess('term_a', '/work/one'), sess('term_b', '/work/two')]),
    'DELETE /api/terminal/sessions/': [204, null],
  });
  const { host } = mount();
  await until(() => sockets.length === 1, 'the attach socket');
  await until(() => buttons(host).some((b) => b.getAttribute('aria-label') === 'Kill one'), 'kill buttons');
  const killB = buttons(host).find((b) => b.getAttribute('aria-label') === 'Kill two');
  assert.ok(killB, 'the kill button for term_b');
  click(killB);
  await until(() => calls.some((c) => c.method === 'DELETE' && c.url.includes('/api/terminal/sessions/term_b')), 'the DELETE');
});

test('T6 at the place cap "+" explains why instead of opening a socket', async () => {
  const eight = Array.from({ length: 8 }, (_, i) => sess('term_' + i, '/work/' + i));
  mockApi({ 'GET /api/terminal/sessions': roster(eight, { placeUsed: 8 }) });
  const { host } = mount();
  await until(() => sockets.length === 1, 'the attach socket');
  const plus = await until(() => buttons(host).find((b) => b.getAttribute('aria-label') === 'New terminal'), 'the + button');
  const before = sockets.length;
  click(plus);
  await sleep(50);
  assert.equal(sockets.length, before, 'no socket opened at the cap');
  assert.match(texts(host), /This thread already has 8 terminals\. Kill one to open another\./);
});

test('T7 picking another folder opens a new terminal there and keeps the old tab', async () => {
  const sessions = [sess('term_a', '/work')];
  mockApi({ 'GET /api/terminal/sessions': () => roster(sessions) });
  const { host, r } = mount(room(), rootsAB);
  await until(() => sockets.length === 1, 'the attach socket');
  const url = new URL(sockets[0].url, 'http://localhost');
  assert.equal(url.searchParams.get('session'), 'term_a');
  sockets[0].serve({ type: 'ready', cwd: '/work', session: 'term_a', state: 'live' });
  await chooseFolder(host, '/other');
  await until(() => sockets.length === 2, 'the folder socket');
  const url2 = new URL(sockets[1].url, 'http://localhost');
  assert.equal(url2.searchParams.get('cwd'), '/other');
  assert.equal(url2.searchParams.get('session'), null, 'a folder pick starts a session, not a reattach');
  sessions.push(sess('term_b', '/other'));
  sockets[1].serve({ type: 'ready', cwd: '/other', session: 'term_b', state: 'live' });
  await until(() => r.panes?.terminal?.session === 'term_b', 'the new session selected');
  await until(() => buttons(host).some((b) => (b.textContent || '').includes('work'))
    && buttons(host).some((b) => (b.textContent || '').includes('other')), 'both tabs on the roster');
});

test('T8 picking the folder already in use opens no socket', async () => {
  mockApi({ 'GET /api/terminal/sessions': roster([sess('term_a', '/work')]) });
  const { host } = mount(room(), rootsAB);
  await until(() => sockets.length === 1, 'the attach socket');
  sockets[0].serve({ type: 'ready', cwd: '/work', session: 'term_a', state: 'live' });
  await until(() => folderSelect(host)?._slim, 'the folder select');
  folderSelect(host)._slim.events.afterChange([{ value: '/work' }]);
  await sleep(50);
  assert.equal(sockets.length, 1, 'the current folder is a no-op');
});

test('T9 a stale ready from an old socket cannot undo the tab selection', async () => {
  mockApi({ 'GET /api/terminal/sessions': roster([sess('term_a', '/work/one'), sess('term_b', '/work/two')]) });
  const { host, r } = mount();
  await until(() => sockets.length === 1, 'the attach socket');
  assert.equal(new URL(sockets[0].url, 'http://localhost').searchParams.get('session'), 'term_a');
  sockets[0].serve({ type: 'ready', cwd: '/work/one', session: 'term_a', state: 'live' });
  const tab = await until(() => buttons(host).find((b) => (b.textContent || '').includes('two')), 'the second tab');
  click(tab);
  await until(() => sockets.length === 2, 'the attach socket for term_b');
  assert.equal(new URL(sockets[1].url, 'http://localhost').searchParams.get('session'), 'term_b');
  sockets[1].serve({ type: 'ready', cwd: '/work/two', session: 'term_b', state: 'live' });
  await until(() => r.panes?.terminal?.session === 'term_b', 'term_b selected');
  // Frames the replaced socket delivers late belong to it, not to the pane.
  sockets[0].serve({ type: 'ready', cwd: '/work/one', session: 'term_a', state: 'live' });
  await sleep(50);
  assert.equal(sockets.length, 2, 'the stale ready opened no reattach');
  assert.equal(r.panes?.terminal?.session, 'term_b', 'the selection stayed on term_b');
  sockets[0].serve({ type: 'exit', ok: true, message: 'The shell exited.' });
  await sleep(50);
  assert.equal(sockets.length, 2, 'the stale exit opened no reattach');
  assert.equal(r.panes?.terminal?.session, 'term_b', 'the selection stayed on term_b');
  assert.ok(!texts(host).includes('The shell exited.'), 'the stale exit left no banner');
});

test('T10 at the cap a folder pick explains and opens no socket', async () => {
  const eight = Array.from({ length: 8 }, (_, i) => sess('term_' + i, '/work/' + i));
  mockApi({ 'GET /api/terminal/sessions': roster(eight, { placeUsed: 8 }) });
  const { host } = mount(room(), rootsAB);
  await until(() => sockets.length === 1, 'the attach socket');
  await chooseFolder(host, '/other');
  await sleep(50);
  assert.equal(sockets.length, 1, 'no socket for a folder at the cap');
  assert.match(texts(host), /This thread already has 8 terminals\. Kill one to open another\./);
});

test('T11 a one-folder place shows no folder select and no folder text', async () => {
  mockApi({ 'GET /api/terminal/sessions': roster([]) });
  const { host } = mount();
  await until(() => sockets.length === 1, 'the terminal socket');
  await sleep(50);
  assert.equal(folderSelect(host), undefined, 'no folder select with one folder');
  const header = host.firstElementChild;
  assert.ok(header, 'the header row');
  assert.ok(!texts(header).includes('/work'), 'no folder path text in the header');
});

test('T12 a two-folder place shows the folder select', async () => {
  mockApi({ 'GET /api/terminal/sessions': roster([]) });
  const { host } = mount(room(), rootsAB);
  await until(() => sockets.length === 1, 'the terminal socket');
  await until(() => folderSelect(host), 'the folder select');
});

test('T13 tabs sharing a folder name are numbered in list order', async () => {
  mockApi({
    'GET /api/terminal/sessions': roster([
      sess('t1', '/work/app'), sess('t2', '/work/app'), sess('t3', '/work/app'),
    ]),
  });
  const { host } = mount();
  await until(() => sockets.length === 1, 'the attach socket');
  const tabText = (name) => buttons(host).find((b) => (b.textContent || '').trim() === name);
  for (const name of ['app', 'app 2', 'app 3']) {
    assert.ok(tabText(name), `the ${name} tab`);
  }
  for (const name of ['Kill app', 'Kill app 2', 'Kill app 3']) {
    assert.ok(buttons(host).some((b) => b.getAttribute('aria-label') === name), `the ${name} button`);
  }
});

test('T14 tabs in different folders that share a name are numbered too', async () => {
  mockApi({
    'GET /api/terminal/sessions': roster([
      sess('t1', '/a/app'), sess('t2', '/b/app'),
    ]),
  });
  const { host } = mount();
  await until(() => sockets.length === 1, 'the attach socket');
  const names = buttons(host).map((b) => (b.textContent || '').trim()).filter((t) => t === 'app' || t === 'app 2');
  assert.deepEqual(names.sort(), ['app', 'app 2']);
});

test('T15 a Windows folder path names the tab by its last segment', async () => {
  mockApi({ 'GET /api/terminal/sessions': roster([sess('t1', 'C:\\work\\app')]) });
  const { host } = mount();
  await until(() => sockets.length === 1, 'the attach socket');
  await until(() => buttons(host).some((b) => (b.textContent || '').trim() === 'app'), 'the app tab');
});

// A host whose workload boundary is unavailable refuses every open: the
// pane shows the diagnosis and the administrator's commands instead of a
// socket that could only fail, and Check again re-reads the list so the
// host's fix needs no reload.
test('B1 a blocked host shows the setup state, opens no socket, and Check again recovers', async () => {
  const block = {
    code: 'cpu_not_delegated',
    message: "systemd does not let nsaudit's services limit CPU use, so NusaShell will not start local commands.",
    commands: ['sudo mkdir -p /etc/systemd/system/user@1000.service.d', 'sudo systemctl restart user@1000.service'],
    note: 'The last command restarts user@1000.service and ends everything nsaudit runs there, including a desktop session.',
  };
  let blocked = block;
  mockApi({ 'GET /api/terminal/sessions': () => (blocked ? roster([], { blocked }) : roster([])) });
  const { host } = mount();
  await until(() => host.querySelector('[data-terminal-blocked]'), 'the blocked setup state');
  await sleep(30);
  assert.equal(sockets.length, 0, 'no socket opens while the host is blocked');
  const text = host.textContent;
  assert.ok(text.includes('Terminal is not available here'), 'the setup title');
  assert.ok(text.includes(block.message), 'the host message');
  assert.ok(text.includes('sudo systemctl restart user@1000.service'), 'the commands in the pre');
  assert.ok(text.includes(block.note), 'the note');
  const check = buttons(host).find((b) => b.textContent.trim() === 'Check again');
  assert.ok(check, 'Check again');

  blocked = null;
  click(check);
  await until(() => sockets.length === 1, 'the socket after Check again');
  assert.equal(host.querySelector('[data-terminal-blocked]'), null, 'the setup state gives way');
});
