'use strict';

// The pet library: which pets exist, which can be imported from ChatGPT
// desktop, and what each sprite sheet's rows mean. A pet is a folder with
// a pet.json and one WebP sheet, the format ChatGPT desktop reads.

const fs = require('node:fs');
const path = require('node:path');

const BUILTIN_KEY = 'nusashell';
const BUILTIN_DIR = path.join(__dirname, 'robot');
const CELL = Object.freeze({ width: 192, height: 208 });
const COLUMNS = 8;
const MAX_SHEET_BYTES = 32 * 1024 * 1024;
const MAX_MANIFEST_BYTES = 64 * 1024;

// A sheet's animations: row, then per-frame milliseconds. The sheets are
// authored at twice the speed the desktop plays them, so a pose stays
// readable. A one-shot holds its last frame.
const PLAYBACK = 2;
const animation = (row, delays, loop = true) => Object.freeze({
  row, loop, delays: Object.freeze(delays.map((ms) => ms * PLAYBACK)),
});
const ANIMATIONS = Object.freeze({
  2: Object.freeze({
    idle: animation(0, [280, 110, 110, 140, 140, 320]),
    'run-right': animation(1, [100, 100, 100, 100, 100, 100, 100, 160]),
    'run-left': animation(2, [100, 100, 100, 100, 100, 100, 100, 160]),
    done: animation(3, [140, 140, 140, 280], false),
    error: animation(5, [140, 140, 140, 140, 140, 140, 140, 240], false),
    thinking: animation(7, [120, 120, 120, 120, 120, 220]),
  }),
  // Version 3 draws every animated row with four frames.
  3: Object.freeze({
    idle: animation(0, [280, 140, 140, 320]),
    'run-right': animation(1, [120, 120, 120, 160]),
    'run-left': animation(2, [120, 120, 120, 160]),
    done: animation(3, [140, 140, 140, 280], false),
    error: animation(5, [140, 140, 140, 240], false),
    thinking: animation(7, [150, 150, 150, 220]),
  }),
});
const SHEET_ROWS = Object.freeze({ 2: 11, 3: 17 });
// The sixteen gaze poses fill these two rows, clockwise from straight up.
const GAZE_ROW = 9;

// webpSize reads a WebP's canvas size from its header. nativeImage cannot
// decode the lossless sheets, and the size is all a check needs.
function webpSize(head) {
  if (head.length < 30 || head.toString('latin1', 0, 4) !== 'RIFF' || head.toString('latin1', 8, 12) !== 'WEBP') return null;
  const chunk = head.toString('latin1', 12, 16);
  if (chunk === 'VP8X') return { width: head.readUIntLE(24, 3) + 1, height: head.readUIntLE(27, 3) + 1 };
  if (chunk === 'VP8L' && head[20] === 0x2f) {
    const bits = head.readUInt32LE(21);
    return { width: (bits & 0x3fff) + 1, height: ((bits >>> 14) & 0x3fff) + 1 };
  }
  if (chunk === 'VP8 ') return { width: head.readUInt16LE(26) & 0x3fff, height: head.readUInt16LE(28) & 0x3fff };
  return null;
}

// readPet reads one pet folder. A folder without the manifest is no pet
// (null); a pet NusaShell cannot draw comes back with the reason.
function readPet(dir, manifestName = 'pet.json') {
  let manifest;
  const folder = path.basename(dir);
  try {
    const file = path.join(dir, manifestName);
    const stat = fs.statSync(file);
    if (!stat.isFile()) return null;
    if (stat.size > MAX_MANIFEST_BYTES) return { folder, name: folder, description: '', error: `${manifestName} is too large` };
    manifest = JSON.parse(fs.readFileSync(file, 'utf8'));
  } catch (error) {
    if (error.code === 'ENOENT' || error.code === 'ENOTDIR') return null;
    return { folder, name: folder, description: '', error: `${manifestName} cannot be read` };
  }
  if (!manifest || typeof manifest !== 'object') return { folder, name: folder, description: '', error: `${manifestName} cannot be read` };
  const text = (value) => (typeof value === 'string' ? value.trim() : '');
  const pet = {
    folder,
    name: text(manifest.displayName) || text(manifest.id) || folder,
    description: text(manifest.description),
    version: manifest.spriteVersionNumber ?? 1,
  };
  const rows = SHEET_ROWS[pet.version];
  if (!rows) return { ...pet, error: `Sprite version ${pet.version} is not supported` };
  try {
    // The sheet must live inside its own folder, links included: an
    // imported manifest never names another file on this computer.
    const root = fs.realpathSync(dir);
    const sheet = fs.realpathSync(path.resolve(dir, text(manifest.spritesheetPath) || 'spritesheet.webp'));
    if (!sheet.startsWith(root + path.sep)) return { ...pet, error: 'The sprite sheet is outside the pet folder' };
    const stat = fs.statSync(sheet);
    if (!stat.isFile() || stat.size > MAX_SHEET_BYTES) return { ...pet, error: 'The sprite sheet is too large' };
    const head = Buffer.alloc(30);
    const fd = fs.openSync(sheet, 'r');
    try { fs.readSync(fd, head, 0, head.length, 0); } finally { fs.closeSync(fd); }
    const size = webpSize(head);
    if (size?.width !== CELL.width * COLUMNS || size.height !== CELL.height * rows) {
      return { ...pet, error: `The sprite sheet is not ${CELL.width * COLUMNS}×${CELL.height * rows} WebP` };
    }
    return { ...pet, sheet };
  } catch {
    return { ...pet, error: 'The sprite sheet is missing' };
  }
}

function readPets(root, manifestName) {
  let entries;
  try {
    entries = fs.readdirSync(root, { withFileTypes: true });
  } catch {
    return [];
  }
  return entries
    .filter((entry) => !entry.name.startsWith('.') && (entry.isDirectory() || entry.isSymbolicLink()))
    .map((entry) => readPet(path.join(root, entry.name), manifestName))
    .filter(Boolean);
}

const byName = (a, b) => a.name.localeCompare(b.name) || a.folder.localeCompare(b.folder);

class PetLibrary {
  constructor({ dir, codexHome }) {
    this.dir = dir;
    this.codexHome = codexHome;
  }

  // list is every pet the companion can wear: the built-in robot first,
  // then the imported ones by name.
  list() {
    const imported = readPets(this.dir).filter((pet) => !pet.error).sort(byName)
      .map((pet) => ({ ...pet, key: `custom:${pet.folder}`, builtin: false }));
    return [{ ...readPet(BUILTIN_DIR), key: BUILTIN_KEY, builtin: true }, ...imported];
  }

  // find falls back to the robot, so a pet whose folder is gone never
  // leaves the companion without a body.
  find(key) {
    const pets = this.list();
    return pets.find((pet) => pet.key === key) ?? pets[0];
  }

  // importable lists ChatGPT desktop's custom pets. Its older avatars/
  // folder loses to pets/ on the same folder name, as it does there. A pet
  // that cannot be drawn stays listed with the reason.
  importable() {
    const found = new Map();
    for (const [folder, manifest] of [['pets', 'pet.json'], ['avatars', 'avatar.json']]) {
      for (const pet of readPets(path.join(this.codexHome, folder), manifest)) {
        if (!found.has(pet.folder)) found.set(pet.folder, pet);
      }
    }
    return [...found.values()].sort(byName)
      .map((pet) => ({ ...pet, installed: fs.existsSync(path.join(this.dir, pet.folder)) }));
  }

  // import copies one ChatGPT pet in, so it outlives ChatGPT itself. The
  // copy is complete before it takes the pet's name; a pet already here is
  // only overwritten when the caller says so.
  import(folder, { replace = false } = {}) {
    const pet = this.importable().find((item) => item.folder === folder);
    if (!pet) throw new Error('That pet is no longer in ChatGPT desktop');
    if (pet.error) throw new Error(pet.error);
    if (pet.installed && !replace) throw new Error('That pet is already imported');
    fs.mkdirSync(this.dir, { recursive: true });
    const staged = fs.mkdtempSync(path.join(this.dir, '.import-'));
    try {
      fs.copyFileSync(pet.sheet, path.join(staged, 'spritesheet.webp'));
      fs.writeFileSync(path.join(staged, 'pet.json'), `${JSON.stringify({
        id: pet.folder,
        displayName: pet.name,
        description: pet.description,
        spriteVersionNumber: pet.version,
        spritesheetPath: 'spritesheet.webp',
      }, null, 2)}\n`);
      const target = path.join(this.dir, pet.folder);
      fs.rmSync(target, { recursive: true, force: true });
      fs.renameSync(staged, target);
    } catch (error) {
      fs.rmSync(staged, { recursive: true, force: true });
      throw error;
    }
    return `custom:${pet.folder}`;
  }

  remove(key) {
    const pet = this.list().find((item) => item.key === key);
    if (!pet || pet.builtin) throw new Error('That pet cannot be removed');
    fs.rmSync(path.join(this.dir, pet.folder), { recursive: true, force: true });
  }
}

module.exports = { ANIMATIONS, BUILTIN_KEY, CELL, COLUMNS, GAZE_ROW, PetLibrary, readPet, webpSize };
