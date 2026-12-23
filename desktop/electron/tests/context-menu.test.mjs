import assert from 'node:assert/strict';
import test from 'node:test';

import { buildContextMenuTemplate, buildPageMenuTemplate } from '../src/context-menu.cjs';

function roles(template) {
  return template.filter((item) => item.role).map((item) => item.role);
}

test('Electron context menu exposes browser edit actions for selected text', () => {
  const template = buildContextMenuTemplate({ isEditable: true, selectionText: 'hello' });

  assert.deepEqual(roles(template), ['undo', 'redo', 'cut', 'copy', 'paste', 'selectAll']);
  assert.equal(template.find((item) => item.role === 'cut').enabled, true);
  assert.equal(template.find((item) => item.role === 'copy').enabled, true);
  assert.equal(template.find((item) => item.role === 'paste').enabled, true);
});

test('Electron context menu keeps copy available for read-only agent messages', () => {
  const template = buildContextMenuTemplate({ isEditable: false, selectionText: 'agent output' });

  assert.equal(template.find((item) => item.role === 'cut').enabled, false);
  assert.equal(template.find((item) => item.role === 'copy').enabled, true);
  assert.equal(template.find((item) => item.role === 'paste').enabled, false);
  assert.equal(template.find((item) => item.role === 'selectAll').enabled, undefined);
});

test('Electron context menu disables selection actions when nothing is selected', () => {
  const template = buildContextMenuTemplate({ isEditable: true, selectionText: '' });

  assert.equal(template.find((item) => item.role === 'cut').enabled, false);
  assert.equal(template.find((item) => item.role === 'copy').enabled, false);
  assert.equal(template.find((item) => item.role === 'paste').enabled, true);
});

test('Electron context menu copies a loaded image and offers nothing for a broken one', () => {
  let copied = 0;
  const template = buildContextMenuTemplate({ hasImageContents: true, copyImage: () => { copied++; } });

  assert.equal(template[0].label, 'Copy Image');
  assert.notEqual(template[0].enabled, false);
  template[0].click();
  assert.equal(copied, 1);
  assert.deepEqual(roles(template), ['undo', 'redo', 'cut', 'copy', 'paste', 'selectAll']);
  assert.equal(buildContextMenuTemplate({ hasImageContents: false }).some((item) => item.label), false);
});

// ---------- buildPageMenuTemplate: a browser tab's right-click menu ----------

const pageRun = () => {
  const calls = [];
  const run = new Proxy({}, { get: (_target, key) => (...args) => calls.push([key, ...args]) });
  return { run, calls };
};
const canOpenHTTP = (url) => {
  try {
    const u = new URL(url);
    return (u.protocol === 'http:' || u.protocol === 'https:') && !u.username && !u.password;
  } catch {
    return false;
  }
};
const EDIT_FLAGS = { canUndo: false, canRedo: false, canCut: false, canCopy: true, canPaste: true, canSelectAll: true };
const MEDIA_FLAGS = { inError: false, canSave: true };
const menu = (params, over = {}) => buildPageMenuTemplate(
  { editFlags: EDIT_FLAGS, mediaFlags: MEDIA_FLAGS, ...params },
  { canGoBack: false, canGoForward: false, canOpen: canOpenHTTP, run: pageRun().run, ...over },
);
const shape = (template) => template.map((item) => (item.type === 'separator' ? '|' : item.label));
const item = (template, label) => template.find((entry) => entry.label === label);

test('page menu on a plain page offers history, save, print, inspect', () => {
  const template = menu({});
  assert.deepEqual(shape(template), [
    'Back', 'Forward', 'Reload', '|', 'Save Page As…', 'Print…', '|', 'Inspect',
  ]);
  assert.equal(item(template, 'Back').enabled, false);
  assert.equal(item(template, 'Forward').enabled, false);
  assert.equal(item(template, 'Reload').enabled, undefined);
});

test('page menu on a link offers open, save, and copy address', () => {
  assert.deepEqual(shape(menu({ linkURL: 'https://example.com/x' })), [
    'Open Link in New Tab', '|', 'Save Link As…', 'Copy Link Address', '|', 'Inspect',
  ]);
});

test('page menu on a mailto link drops open and save', () => {
  assert.deepEqual(shape(menu({ linkURL: 'mailto:a@b.test' })), [
    'Copy Link Address', '|', 'Inspect',
  ]);
});

test('page menu on an image inside a link stacks link then image items', () => {
  assert.deepEqual(shape(menu({
    linkURL: 'https://x.test/', srcURL: 'https://x.test/i.png', mediaType: 'image', hasImageContents: true,
  })), [
    'Open Link in New Tab', '|', 'Save Link As…', 'Copy Link Address', '|',
    'Open Image in New Tab', 'Save Image As…', 'Copy Image', 'Copy Image Address', '|', 'Inspect',
  ]);
});

test('page menu disables save and copy on a broken image', () => {
  const template = menu({ srcURL: 'https://x.test/broken.png', mediaType: 'image', hasImageContents: false });
  assert.equal(item(template, 'Save Image As…').enabled, false);
  assert.equal(item(template, 'Copy Image').enabled, false);
  assert.equal(item(template, 'Copy Image Address').enabled, undefined);
});

test('page menu on a data: image keeps save and copy but not open', () => {
  assert.deepEqual(shape(menu({
    srcURL: 'data:image/png;base64,AAAA', mediaType: 'image', hasImageContents: true,
  })), [
    'Save Image As…', 'Copy Image', 'Copy Image Address', '|', 'Inspect',
  ]);
});

test('page menu on a canvas offers only Copy Image', () => {
  assert.deepEqual(shape(menu({ mediaType: 'canvas' })), ['Copy Image', '|', 'Inspect']);
});

test('page menu on a video adds the frame items', () => {
  assert.deepEqual(shape(menu({ srcURL: 'https://x.test/v.mp4', mediaType: 'video' })), [
    'Open Video in New Tab', 'Save Video As…', 'Copy Video Address', '|',
    'Copy Video Frame', 'Save Video Frame As…', '|', 'Inspect',
  ]);
});

test('page menu on a misspelled editable puts suggestions and dictionary first', () => {
  const template = menu({
    isEditable: true, selectionText: '', misspelledWord: 'recieve',
    dictionarySuggestions: ['receive', 'recipe'],
  });
  assert.deepEqual(shape(template), [
    'receive', 'recipe', 'Add to Dictionary', '|',
    'Undo', 'Redo', '|',
    'Cut', 'Copy', 'Paste', 'Paste as Plain Text', 'Select All', '|', 'Inspect',
  ]);
});

test('page menu on a password field never offers a search', () => {
  const template = menu({ isEditable: true, selectionText: 'hunter2', formControlType: 'input-password' });
  assert.equal(template.some((entry) => entry.label?.startsWith('Search Google')), false);
});

test('page menu on selected text offers copy, escaped search, print', () => {
  const { run, calls } = pageRun();
  const template = buildPageMenuTemplate(
    { selectionText: 'a & b', isEditable: false, editFlags: EDIT_FLAGS, mediaFlags: MEDIA_FLAGS },
    { canGoBack: false, canGoForward: false, canOpen: canOpenHTTP, run },
  );
  assert.deepEqual(shape(template), [
    'Copy', '|', 'Search Google for “a && b”', '|', 'Print…', '|', 'Inspect',
  ]);
  item(template, 'Search Google for “a && b”').click();
  assert.deepEqual(calls, [['openTab', 'https://www.google.com/search?q=a%20%26%20b']]);
});

test('page menu cuts a long selection in the label but searches the full text', () => {
  const { run, calls } = pageRun();
  const selection = 'x'.repeat(35);
  const template = buildPageMenuTemplate(
    { selectionText: selection, isEditable: false, editFlags: EDIT_FLAGS, mediaFlags: MEDIA_FLAGS },
    { canGoBack: false, canGoForward: false, canOpen: canOpenHTTP, run },
  );
  const search = template.find((entry) => entry.label?.startsWith('Search Google'));
  assert.equal(search.label, `Search Google for “${'x'.repeat(30)}…”`);
  search.click();
  assert.deepEqual(calls, [['openTab', `https://www.google.com/search?q=${'x'.repeat(35)}`]]);
});
