// Settings → Hooks (ADR-0023): the hooks.json text model — grouping, form
// edits that keep everything else in the file, and the last-run line — the
// hook reminder read out of a transcript line, and the page's own states.
import { calls, mockApi, sleep } from './env.mjs';
import { doc, installDOM, Ev } from './dom.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { html, render } from '/vendor/preact/htm-preact.mjs';

installDOM();

const hooks = await import('../lib/hooks.js');
const { hookReminder } = await import('../lib/turn.js');
const { Hooks } = await import('../components/hooks.js');

const until = async (ok, message, ms = 2000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) assert.fail(message);
    await sleep(10);
  }
};
const text = () => doc.body.textContent;
const button = (label, root = doc) => [...root.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === label || el.textContent.trim() === label);

const FILE = `{
  "notes": "kept",
  "hooks": {
    "Stop": [{"hooks": [{"type": "command", "command": "keep-going.sh", "timeout": 30, "async": true}]}],
    "PreToolUse": [{"matcher": "exec", "hooks": [{"type": "command", "command": "guard.sh"}]}]
  },
  "SessionStart": [{"unknown": true}]
}`;

const status = (patch = {}) => ({
  path: '/tmp/hooks.json',
  exists: true,
  text: FILE,
  revision: 'r1',
  disabled: false,
  hooks: [
    { event: 'PreToolUse', matcher: 'exec', command: 'guard.sh', timeout: 60, last: { at: new Date(Date.now() - 120000).toISOString(), durationMs: 120, outcome: 'blocked', detail: 'rm -rf is not allowed' } },
    { event: 'Stop', matcher: '', command: 'keep-going.sh', timeout: 30, last: { at: new Date(Date.now() - 5000).toISOString(), durationMs: 12, outcome: 'failed', detail: 'exit 1: boom' } },
  ],
  ignored: [{ where: 'hooks.SessionStart', why: 'event "SessionStart" is not used' }],
  ...patch,
});

// ---------- the text model ----------

test('hookEntries lists the hooks in turn order with their matcher group', () => {
  const { doc: parsed } = hooks.parseHooksDoc(FILE);
  const entries = hooks.hookEntries(parsed);
  assert.equal(entries.length, 2);
  assert.equal(entries[0].event, 'PreToolUse');
  assert.equal(entries[0].matcher, 'exec');
  assert.equal(entries[0].command, 'guard.sh');
  assert.equal(entries[1].event, 'Stop');
  assert.equal(entries[1].timeout, 30);
  assert.deepEqual(entries[1].ref, { event: 'Stop', gi: 0, hi: 0 });
});

test('hookEntries skips a command handler that declares args or if, as the server does', () => {
  const text = JSON.stringify({
    hooks: {
      PreToolUse: [{
        matcher: 'exec',
        hooks: [
          { type: 'command', command: 'with-args.sh', args: ['--ro'] },
          { type: 'command', command: 'with-if.sh', if: 'Write|Edit' },
          { type: 'command', command: 'empty-args.sh', args: [] },
          { type: 'command', command: 'empty-if.sh', if: '' },
          { type: 'command', command: 'kept.sh' },
        ],
      }],
      Stop: [{ hooks: [{ type: 'command', command: 'stop.sh', if: 'plan' }] }],
    },
  });
  const { doc: parsed } = hooks.parseHooksDoc(text);
  const entries = hooks.hookEntries(parsed);
  assert.deepEqual(entries.map((e) => e.command), ['empty-args.sh', 'empty-if.sh', 'kept.sh']);
  // The kept handlers carry the ref of the handler the server parsed, so an
  // edit lands on that handler and not on its neighbour.
  assert.deepEqual(entries[2].ref, { event: 'PreToolUse', gi: 0, hi: 4 });
  const edited = hooks.updateHook(text, entries[2].ref, { matcher: 'exec', command: 'kept-2.sh', timeout: 60 });
  assert.equal(edited.error, '');
  const after = hooks.hookEntries(JSON.parse(edited.text) && hooks.parseHooksDoc(edited.text).doc);
  assert.deepEqual(after.map((e) => e.command), ['empty-args.sh', 'empty-if.sh', 'kept-2.sh']);
});

test('addHook keeps the rest of the file, in order, and never duplicates', () => {
  const first = hooks.addHook(FILE, { event: 'PostToolUse', matcher: 'mcp__github__.*', command: 'log.sh', timeout: 5 });
  assert.equal(first.error, '');
  const parsed = JSON.parse(first.text);
  assert.equal(parsed.notes, 'kept');
  assert.deepEqual(parsed.SessionStart, [{ unknown: true }]);
  assert.deepEqual(Object.keys(parsed), ['notes', 'hooks', 'SessionStart']);
  assert.deepEqual(Object.keys(parsed.hooks), ['Stop', 'PreToolUse', 'PostToolUse']);
  assert.deepEqual(parsed.hooks.PostToolUse, [{ matcher: 'mcp__github__.*', hooks: [{ type: 'command', command: 'log.sh', timeout: 5 }] }]);
  // The existing handler's unknown field stays as the owner wrote it.
  assert.equal(parsed.hooks.Stop[0].hooks[0].async, true);
  const again = hooks.addHook(first.text, { event: 'PostToolUse', matcher: 'mcp__github__.*', command: 'log.sh', timeout: 5 });
  assert.equal(again.error, 'That hook is already in the file.');
  assert.equal(again.text, first.text);
});

test('addHook writes no matcher on an event that ignores it and refuses an empty command', () => {
  const added = hooks.addHook('{"hooks":{}}', { event: 'Stop', matcher: 'exec', command: 'x.sh', timeout: 9999 });
  const parsed = JSON.parse(added.text);
  assert.deepEqual(parsed.hooks.Stop, [{ hooks: [{ type: 'command', command: 'x.sh', timeout: 600 }] }]);
  const empty = hooks.addHook('{"hooks":{}}', { event: 'Stop', command: '   ' });
  assert.equal(empty.error, 'A hook needs a command.');
});

test('updateHook moves a handler to a new matcher group', () => {
  const { doc: parsed } = hooks.parseHooksDoc(FILE);
  const entry = hooks.hookEntries(parsed)[0];
  const out = hooks.updateHook(FILE, entry.ref, { event: 'PreToolUse', matcher: 'read_file', command: 'guard2.sh', timeout: 10 });
  const next = JSON.parse(out.text);
  assert.deepEqual(next.hooks.PreToolUse, [{ matcher: 'read_file', hooks: [{ type: 'command', command: 'guard2.sh', timeout: 10 }] }]);
  assert.equal(next.notes, 'kept');
});

test('deleteHook removes the handler and an emptied matcher group', () => {
  const { doc: parsed } = hooks.parseHooksDoc(FILE);
  const entry = hooks.hookEntries(parsed)[0];
  const out = hooks.deleteHook(FILE, entry.ref);
  const next = JSON.parse(out.text);
  assert.deepEqual(next.hooks.PreToolUse, []);
  assert.equal(hooks.hookEntries(next).length, 1);
});

test('setHooksDisabled writes and clears disableAllHooks', () => {
  const off = JSON.parse(hooks.setHooksDisabled(FILE, true).text);
  assert.equal(off.disableAllHooks, true);
  const on = JSON.parse(hooks.setHooksDisabled(JSON.stringify(off), false).text);
  assert.equal('disableAllHooks' in on, false);
});

test('lastRunText reads the outcome, the duration, and how long ago', () => {
  const now = Date.parse('2026-12-29T10:00:00Z');
  assert.equal(hooks.lastRunText(null), 'Not run since NusaShell started');
  assert.equal(hooks.lastRunText({ at: '2026-12-29T09:58:00Z', durationMs: 120, outcome: 'ok' }, now), 'OK · 120 ms · 2m ago');
  assert.equal(hooks.lastRunText({ at: '2026-12-29T09:59:50Z', durationMs: 40, outcome: 'blocked', detail: 'nope' }, now), 'Blocked · 40 ms · just now');
  assert.equal(hooks.lastRunText({ at: '2026-12-29T09:59:50Z', durationMs: 40, outcome: 'failed', detail: 'exit 2: bad' }, now), 'Failed: exit 2: bad · 40 ms · just now');
});

// ---------- the transcript note ----------

test('hookReminder reads a hook context record into a label and the added text', () => {
  const stop = '<system-reminder>\nContext record "hook:Stop":\n\nThe owner\'s Stop hook asks you to keep going before you finish:\n\ntests still fail\n</system-reminder>';
  assert.deepEqual(hookReminder(stop), { event: 'Stop', label: 'Hook asked the model to keep going', text: 'tests still fail' });
  const post = '<system-reminder>\nContext record "hook:PostToolUse":\n\nThe owner\'s hook added this about the tool results above:\n\nexec: tests fail\n</system-reminder>';
  assert.deepEqual(hookReminder(post), { event: 'PostToolUse', label: 'Hook added context', text: 'exec: tests fail' });
  const other = '<system-reminder>\nContext record "origin":\n\nturn origin: web\n</system-reminder>';
  assert.equal(hookReminder(other), null);
  assert.equal(hookReminder('plain words'), null);
});

// ---------- the page ----------

const mount = async (table) => {
  mockApi(table);
  doc.body.textContent = '';
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${Hooks} />`, host);
  await until(() => !text().includes('') || button('Add hook'), 'the hooks page never loaded');
  await sleep(20);
  return host;
};
const unmount = (host) => { render(null, host); host.remove(); };

test('the page lists hooks by event with the last run of each', async () => {
  const host = await mount({ 'GET /api/lifecycle-hooks': status() });
  await until(() => text().includes('guard.sh'), 'the guard hook never rendered');
  assert.ok(text().includes('Before a tool runs'));
  assert.ok(text().includes('When the model is about to finish'));
  assert.ok(text().includes('Blocked · 120 ms · 2m ago'));
  assert.ok(text().includes('Failed: exit 1: boom · 12 ms · just now'));
  assert.ok(text().includes('event "SessionStart" is not used'));
  assert.ok(text().includes('Run hooks'));
  unmount(host);
});

test('an empty file says what a hook can do and offers Add hook', async () => {
  const host = await mount({ 'GET /api/lifecycle-hooks': status({ exists: false, text: '', revision: '', hooks: [], ignored: [] }) });
  await until(() => text().includes('No hooks yet.'), 'the empty state never rendered');
  assert.ok(text().includes('A hook can block a tool call, add context, or keep a turn going.'));
  assert.ok(button('Add hook'));
  unmount(host);
});

test('a file that cannot run says so and runs nothing', async () => {
  const host = await mount({ 'GET /api/lifecycle-hooks': status({ hooks: [], ignored: [], problem: { message: 'the file is not valid JSON: invalid character \'}\' looking for beginning of value', line: 3, column: 16 } }) });
  await until(() => text().includes('No hooks run until this is fixed.'), 'the problem state never rendered');
  assert.ok(text().includes('line 3, column 16'));
  assert.ok(button('Edit file'));
  unmount(host);
});

test('saving the file sends the text and the revision it was read at', async () => {
  const host = await mount({ 'GET /api/lifecycle-hooks': status({ hooks: [], ignored: [] }) });
  await until(() => button('Edit file'), 'the header never rendered');
  button('Edit file').dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => doc.querySelector('dialog'), 'the file dialog never opened');
  const save = button('Save', doc.querySelector('dialog'));
  assert.ok(save, 'no Save button');
  unmount(host);
});

test('a stale revision answers with the conflict line and a Reload', async () => {
  const conflict = () => [409, { code: 'hooks_changed', detail: 'The file changed since you opened it.' }];
  let puts = 0;
  const host = await mount({
    'GET /api/lifecycle-hooks': () => status(),
    'PUT /api/lifecycle-hooks': () => { puts += 1; return conflict(); },
  });
  await until(() => text().includes('guard.sh'), 'the hooks never rendered');
  button('Edit file').dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => doc.querySelector('dialog'), 'the file dialog never opened');
  const dialog = doc.querySelector('dialog');
  const area = dialog.querySelector('textarea');
  area.value = '{"hooks":{}}';
  area.dispatchEvent(new Ev('input', { bubbles: true }));
  await sleep(10);
  button('Save', dialog).dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => text().includes('The file changed since you opened it.'), 'the conflict line never rendered');
  assert.equal(puts, 1);
  const put = calls.find((c) => c.method === 'PUT');
  assert.equal(put.body.revision, 'r1');
  assert.equal(put.body.text, '{"hooks":{}}');
  assert.ok(button('Reload'));
  // The dialog keeps what the owner typed, so nothing is lost to the reload.
  assert.equal(doc.querySelector('dialog textarea').value, '{"hooks":{}}');
  assert.ok(text().includes('Copy what you need, close this, and select Reload.'));
  unmount(host);
});

// ---------- #510: the plugins whose hooks run now ----------

test('a plugin whose hooks run lists under From plugins with its event and no Edit or Delete', async () => {
  const at = new Date(Date.now() - 120000).toISOString();
  const plugins = [{
    id: 'hooky@direct', name: 'hooky',
    hooks: [
      { event: 'PreToolUse', matcher: 'exec', command: 'check.sh', timeout: 60, last: { at, durationMs: 40, outcome: 'ok' } },
      { event: 'Stop', matcher: '', command: 'stop.sh', timeout: 30 },
    ],
  }];
  const host = await mount({ 'GET /api/lifecycle-hooks': status({ plugins }) });
  await until(() => text().includes('From plugins'), 'the From plugins section never rendered');
  const section = [...doc.querySelectorAll('section')].find((s) => s.getAttribute('aria-label') === 'From plugins');
  assert.ok(section, 'no From plugins section');
  const body = section.textContent;
  assert.ok(body.includes('You allowed these in'), 'the location line is missing');
  assert.ok(body.includes('Settings → Plugins'), 'the link text is missing');
  assert.equal(section.querySelector('a')?.getAttribute('href'), '#/settings/plugins', 'the link does not open the plugins page');
  assert.ok(body.includes('hooky'), 'the plugin name is missing');
  assert.ok(body.includes('check.sh') && body.includes('stop.sh'), 'the plugin commands are missing');
  assert.ok(body.includes('PreToolUse') && body.includes('Stop'), 'the events are not shown');
  assert.ok(body.indexOf('PreToolUse') < body.indexOf('matcher exec'), 'the event is not in front of the matcher');
  assert.ok(body.includes('timeout 60s') && body.includes('timeout 30s'), 'the timeouts are missing');
  assert.ok(body.includes('OK · 40 ms · 2m ago'), 'the last run is missing');
  assert.ok(body.includes('Not run since NusaShell started'), 'a never-run plugin hook lost its last-run line');
  // A plugin's rows are read-only here: the answer lives in Settings → Plugins.
  assert.equal(section.querySelectorAll('button').length, 0, 'plugin hook rows carry buttons');
  // The owner's own rows keep their actions.
  assert.ok([...doc.querySelectorAll('button')].some((b) => b.textContent.trim() === 'Edit'), 'the owner rows lost Edit');
  assert.ok([...doc.querySelectorAll('button')].some((b) => b.textContent.trim() === 'Delete'), 'the owner rows lost Delete');
  unmount(host);
});

test('the From plugins section is absent when no plugin hooks run, and the owner empty state stays', async () => {
  let host = await mount({ 'GET /api/lifecycle-hooks': status({ plugins: [] }) });
  await until(() => text().includes('guard.sh'), 'the owner hooks never rendered');
  assert.ok(!text().includes('From plugins'), 'From plugins shows with no plugin hooks');
  unmount(host);

  const plugins = [{ id: 'hooky@direct', name: 'hooky', hooks: [{ event: 'Stop', matcher: '', command: 'stop.sh', timeout: 30 }] }];
  host = await mount({ 'GET /api/lifecycle-hooks': status({ exists: false, text: '', revision: '', hooks: [], ignored: [], plugins }) });
  await until(() => text().includes('From plugins'), 'the From plugins section never rendered');
  assert.ok(text().includes('No hooks yet.'), 'the owner empty state vanished when only a plugin has hooks');
  unmount(host);
});
