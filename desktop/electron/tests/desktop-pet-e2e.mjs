// Real desktop pet end to end: an isolated Core, FakeAgents as the model,
// the real Electron shell, and a real X pointer (xdotool) on Xvfb. It
// checks what unit tests cannot: that clicks beside the pet reach the
// window under it, that a drag moves it, and that a turn moves the pose.
//
// Usage:
//   xvfb-run -a -s '-screen 0 1600x1000x24' node tests/desktop-pet-e2e.mjs
//     --core /path/to/nusashell --fakeagents /path/to/fakeagents
//
// Needs xdotool, xev, and ImageMagick's import. The Core's storage lease
// refuses tmpfs, so storage goes under the home folder and is removed at
// the end. Screenshots stay in /tmp/nusashell-pet-e2e.

import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';

import { getFreePort } from '../src/runtime.cjs';

const electronRoot = path.resolve(import.meta.dirname, '..');
const repoRoot = path.resolve(electronRoot, '..', '..');
const option = (name) => {
  const value = process.argv[process.argv.indexOf(`--${name}`) + 1];
  if (!process.argv.includes(`--${name}`) || !fs.existsSync(value)) throw new Error(`--${name} must name a binary`);
  return path.resolve(value);
};
const core = option('core');
const fakeagents = option('fakeagents');

const out = '/tmp/nusashell-pet-e2e';
fs.rmSync(out, { recursive: true, force: true });
fs.mkdirSync(path.join(out, 'home'), { recursive: true });
const disk = fs.mkdtempSync(path.join(os.homedir(), '.local/share/nusashell-pet-e2e-'));
const userData = path.join(out, 'userdata');
const codexHome = path.join(out, 'codex');
fs.mkdirSync(path.join(codexHome, 'pets/twin'), { recursive: true });
fs.mkdirSync(path.join(codexHome, 'pets/old'), { recursive: true });
const robot = path.join(electronRoot, 'src/pets/robot');
fs.copyFileSync(path.join(robot, 'spritesheet.webp'), path.join(codexHome, 'pets/twin/spritesheet.webp'));
fs.writeFileSync(path.join(codexHome, 'pets/twin/pet.json'), JSON.stringify({ id: 'twin', displayName: 'Twin', description: 'A second robot.', spriteVersionNumber: 2 }));
fs.writeFileSync(path.join(codexHome, 'pets/old/pet.json'), JSON.stringify({ id: 'old', displayName: 'Old one' }));

const [corePort, modelPort, debugPort] = [await getFreePort(), await getFreePort(), await getFreePort()];
const origin = `http://127.0.0.1:${corePort}`;
const env = {
  ...process.env,
  HOME: path.join(out, 'home'),
  XDG_DATA_HOME: path.join(out, 'xdg'),
  XDG_SESSION_TYPE: 'x11',
  CONFIG_PATH: path.join(out, 'config.json'),
  CODEX_HOME: codexHome,
  NUSASHELL_WEB_DIR: path.join(repoRoot, 'web'),
  NUSASHELL_ELECTRON_CORE_PORT: String(corePort),
  NUSASHELL_ELECTRON_USER_DATA: userData,
};
delete env.NUSASHELL_ELECTRON_URL;
delete env.WAYLAND_DISPLAY;
fs.writeFileSync(env.CONFIG_PATH, JSON.stringify({
  server: { port: corePort, bind: '127.0.0.1', auth: 'off' }, storage: { dir: path.join(disk, 'storage') },
}));

const children = [];
function start(name, file, args) {
  const log = fs.openSync(path.join(out, `${name}.log`), 'w');
  const child = spawn(file, args, { env, cwd: out, stdio: ['ignore', log, log] });
  children.push(child);
  return child;
}
const x = (...args) => execFileSync('xdotool', args.map(String), { encoding: 'utf8' }).trim();
const shot = (name) => execFileSync('import', ['-window', 'root', path.join(out, `${name}.png`)]);
async function until(what, fn, ms = 20000) {
  const end = Date.now() + ms;
  let last;
  while (Date.now() < end) {
    try { const value = await fn(); if (value) return value; } catch (error) { last = error; }
    await sleep(100);
  }
  throw new Error(`timed out: ${what}${last ? ` (${last.message})` : ''}`);
}

// One DevTools call against the page whose address matches.
const targets = async () => (await fetch(`http://127.0.0.1:${debugPort}/json`)).json();
async function evaluate(match, expression) {
  const target = (await targets()).find((item) => item.type === 'page' && match(item));
  if (!target) throw new Error('no such page');
  const socket = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = reject; });
  try {
    const reply = new Promise((resolve) => { socket.onmessage = (event) => resolve(JSON.parse(event.data)); });
    socket.send(JSON.stringify({ id: 1, method: 'Runtime.evaluate', params: { expression, awaitPromise: true, returnByValue: true } }));
    const { result } = await reply;
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description ?? result.exceptionDetails.text);
    return result.result.value;
  } finally { socket.close(); }
}
const isPet = (item) => item.url.endsWith('/pet.html');
let mainId = '';
const isMain = (item) => item.id === mainId;
const isPopup = (item) => item.url.startsWith(origin) && item.id !== mainId;
const pet = (action, arg) => evaluate(isMain, `nusashellDesktop.pet(${JSON.stringify(action)}, ${JSON.stringify(arg ?? {})})`);
const settings = () => JSON.parse(fs.readFileSync(path.join(userData, 'pet.json'), 'utf8'));
const petPlace = () => evaluate(isPet, '({ x: screenX, y: screenY })');
const bubble = () => evaluate(isPet, "document.getElementById('bubble').hidden ? '' : document.getElementById('title').textContent");
const popupVisible = async () => {
  try { return await evaluate(isPopup, "document.visibilityState === 'visible'"); } catch { return false; }
};

async function turn(modelId) {
  const socket = new WebSocket(`ws://127.0.0.1:${corePort}/api/ws`, { headers: { Origin: origin } });
  await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = reject; });
  const opened = new Promise((resolve) => {
    socket.onmessage = ({ data }) => {
      fs.appendFileSync(path.join(out, 'frames.log'), `${data}\n`);
      const frame = JSON.parse(data);
      if (frame.type === 'turn.opened') resolve(frame.conversationId);
    };
  });
  socket.send(JSON.stringify({ type: 'turn.send', requestId: `r-${modelId}`, conversationId: null, payload: { providerId: 'fake', modelId, content: 'hello' } }));
  return { room: await opened, close: () => socket.close() };
}

let failed = false;
async function check(name, fn) {
  try { await fn(); console.log(`  ok   ${name}`); } catch (error) {
    failed = true;
    console.log(`  FAIL ${name}: ${error.message}`);
    try { shot(`fail-${name.replace(/\W+/g, '-')}`); } catch { /* the message is enough */ }
  }
}

try {
  start('fakeagents', fakeagents, ['serve', '--port', String(modelPort)]);
  execFileSync(core, ['provider', 'add', 'fake', '--style', 'completion', '--endpoint', `http://127.0.0.1:${modelPort}/v1`,
    '--model', 'm1', '--name', 'fake', '--key', 'fake-key'], { env, cwd: out });
  start('core', core, ['serve', '--port', String(corePort)]);
  await until('core health', async () => (await fetch(`${origin}/api/health`)).ok);

  // The window under the pet: whatever a stray click must reach.
  const under = spawn('stdbuf', ['-oL', 'xev', '-geometry', '1590x990+0+0', '-event', 'button'], { env });
  children.push(under);
  let presses = 0;
  under.stdout.on('data', (chunk) => { presses += String(chunk).split('ButtonPress').length - 1; });

  const shell = start('electron', path.join(electronRoot, 'node_modules/electron/dist/electron'),
    ['--no-sandbox', `--remote-debugging-port=${debugPort}`, electronRoot]);
  mainId = await until('main window', async () => (await targets()).find((item) => item.url.startsWith(origin))?.id);
  await until('pet bridge', () => evaluate(isMain, 'typeof nusashellDesktop.pet === "function" && document.readyState === "complete"'));

  await check('the pet is off until the owner turns it on', async () => {
    const list = await pet('list');
    assert.equal(list.enabled, false);
    assert.deepEqual(list.pets.map((item) => item.key), ['nusashell']);
    assert.equal((await targets()).some(isPet), false);
  });

  await check('Settings turns it on, and closing the window leaves the pet', async () => {
    await evaluate(isMain, "location.hash = '#/settings/pet'");
    await until('settings page', () => evaluate(isMain, "!!document.querySelector('[role=switch][aria-label=\"Show the pet\"]')"));
    await evaluate(isMain, "document.querySelector('[role=switch][aria-label=\"Show the pet\"]').click()");
    await until('pet page', async () => (await targets()).some(isPet));
    await sleep(1500);
    shot('settings');
    await evaluate(isMain, "nusashellDesktop.windowControl('close')");
    await until('main hidden', () => evaluate(isMain, "document.visibilityState === 'hidden'"));
    assert.equal(shell.exitCode, null);
    await sleep(500);
    shot('idle');
  });

  await check('clicks beside the pet reach the window under it; clicks on it do not', async () => {
    const at = await petPlace();
    for (const [dx, dy] of [[6, 6], [120, 40], [30, 110], [232, 292]]) {
      const before = presses;
      x('mousemove', at.x + dx, at.y + dy, 'sleep', 0.1, 'click', 1);
      await until(`the press at +${dx}+${dy}`, () => presses === before + 1, 2000);
    }
    const before = presses;
    x('mousemove', at.x + 120, at.y + 200, 'sleep', 0.1, 'click', 1);
    await until('the chat popup', popupVisible);
    assert.equal(presses, before);
  });

  await check('the popup shows the app at phone width without window controls', async () => {
    await until('composer', () => evaluate(isPopup, "!!document.querySelector('textarea, [contenteditable=true]')"));
    assert.equal(await evaluate(isPopup, 'typeof window.nusashellDesktop'), 'undefined');
    assert.equal(await evaluate(isPopup, 'innerWidth'), 376);
    await sleep(800);
    shot('popup');
    const at = await petPlace();
    x('mousemove', at.x + 120, at.y + 200, 'sleep', 0.1, 'click', 1);
    await until('popup hidden', async () => !(await popupVisible()));
  });

  await check('a drag moves the pet, keeps it on screen, and is remembered', async () => {
    const at = await petPlace();
    x('mousemove', at.x + 120, at.y + 200, 'mousedown', 1);
    for (let step = 1; step <= 20; step += 1) { x('mousemove', at.x + 120 - step * 30, at.y + 200 - step * 10); await sleep(20); }
    shot('drag');
    x('mouseup', 1);
    await until('the saved place', () => settings().position?.x === at.x - 600 && settings().position.y === at.y - 200);
    assert.equal(await popupVisible(), false, 'a drag is not a click');
    x('mousemove', at.x - 480, at.y, 'mousedown', 1, 'sleep', 0.1, 'mousemove', at.x - 500, at.y - 10, 'sleep', 0.1, 'mousemove', 0, 0, 'sleep', 0.2, 'mouseup', 1);
    await until('pulled back on screen', () => settings().position.x === 0 && settings().position.y === 0);
  });

  await check('a turn makes it think, then wave, and a click opens that thread', async () => {
    const work = await turn('m1');
    await until('thinking', async () => (await bubble()) === 'Thinking…');
    await sleep(700);
    shot('thinking');
    await until('done', async () => (await bubble()) === 'Done', 30000);
    await sleep(700);
    shot('done');
    const at = await petPlace();
    x('mousemove', at.x + 120, at.y + 200, 'sleep', 0.1, 'click', 1);
    await until('the thread in the popup', async () => (await evaluate(isPopup, 'location.hash')) === `#/c/${work.room}`);
    await sleep(1000);
    shot('thread');
    work.close();
    x('mousemove', at.x + 120, at.y + 200, 'click', 1);
    await until('popup hidden', async () => !(await popupVisible()));
  });

  await check('a failed turn (a model the provider lacks) needs attention, then the pet rests', async () => {
    const bad = await turn('missing');
    await until('needs attention', async () => (await bubble()) === 'Needs attention');
    await sleep(1200);
    shot('failed');
    await until('idle', async () => (await bubble()) === '', 10000);
    bad.close();
  });

  await check('a ChatGPT pet imports, is worn, and its removal brings the robot back', async () => {
    const { importable } = await pet('list');
    assert.deepEqual(importable.map(({ folder, error }) => [folder, error]), [['old', 'Sprite version 1 is not supported'], ['twin', undefined]]);
    await pet('import', { folder: 'twin' });
    await assert.rejects(pet('import', { folder: 'twin' }), /already imported/);
    await pet('choose', { key: 'custom:twin' });
    assert.equal((await pet('list')).pet, 'custom:twin');
    await pet('remove', { key: 'custom:twin' });
    assert.equal((await pet('list')).pet, 'nusashell');
  });

  await check('a double-click opens the main window; hiding the pet closes its windows', async () => {
    const at = await petPlace();
    x('mousemove', at.x + 120, at.y + 200, 'click', '--repeat', 2, '--delay', 80, 1);
    await until('main shown', () => evaluate(isMain, "document.visibilityState === 'visible'"));
    assert.equal(await popupVisible(), false);
    await pet('enable', { enabled: false });
    await until('pet gone', async () => !(await targets()).some((item) => isPet(item) || isPopup(item)));
  });

  console.log(`screenshots: ${out}`);
} finally {
  for (const child of children.reverse()) child.kill();
  await sleep(1500);
  fs.rmSync(disk, { recursive: true, force: true });
}
process.exit(failed ? 1 : 0);
