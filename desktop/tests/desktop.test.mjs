import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import test from 'node:test';

const electronRoot = resolve(import.meta.dirname, '..');
const repoRoot = resolve(electronRoot, '..');

const electronTargets = [
  'deps',
  'test',
  'build-backend',
  'dev',
  'package',
  'dist',
];

test('Electron make targets live in desktop, not the Go core Makefile', async () => {
  const electronMake = await readFile(join(electronRoot, 'Makefile'), 'utf8');
  const rootMake = await readFile(join(repoRoot, 'Makefile'), 'utf8');
  for (const target of electronTargets) {
    assert.match(electronMake, new RegExp(`^${target}:`, 'm'), `desktop/Makefile missing ${target}`);
  }
  assert.doesNotMatch(rootMake, /^electron-[a-z0-9-]+:/m, 'root Makefile declares electron-* recipes');
});

test('the shell ships no artifact inside the checkout tree', async () => {
  const packageJSON = JSON.parse(await readFile(join(electronRoot, 'package.json'), 'utf8'));

  assert.ok(packageJSON.build.directories.output.startsWith('../bin/'), 'build output must land in bin/');
  assert.deepEqual(packageJSON.build.files, ['src/**/*', 'package.json']);
});

test('the deb declares the system packages NusaShell needs on top of electron-builder defaults', async () => {
  const packageJSON = JSON.parse(await readFile(join(electronRoot, 'package.json'), 'utf8'));
  const deb = packageJSON.build.deb;
  for (const dep of ['libgtk-3-0', 'libnotify4', 'libnss3', 'libxss1', 'libxtst6',
    'xdg-utils', 'libatspi2.0-0', 'libuuid1', 'libsecret-1-0']) {
    assert.ok(deb.depends.includes(dep), `deb depends lost the electron-builder default ${dep}`);
  }
  for (const dep of ['ca-certificates', 'curl', 'git', 'jq', 'unzip']) {
    assert.ok(deb.depends.includes(dep), `deb depends missing ${dep}`);
  }
  assert.ok(deb.recommends.includes('libappindicator3-1'), 'deb recommends lost the electron-builder default');
  assert.ok(deb.recommends.includes('ffmpeg'), 'deb recommends missing ffmpeg');
});
