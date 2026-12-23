'use strict';

// buildContextMenuTemplate keeps the Electron context menu aligned with the
// browser's edit actions while the web shell continues to own application UI.
// Electron fills in the platform-native labels and accelerators for these roles;
// it has no role for copying an image, so the caller passes copyImage.
// hasImageContents is false for an image that failed to load.
function buildContextMenuTemplate({ isEditable = false, selectionText = '', hasImageContents = false, copyImage } = {}) {
  const hasSelection = typeof selectionText === 'string' && selectionText.length > 0;

  return [
    ...(hasImageContents ? [{ label: 'Copy Image', click: copyImage }, { type: 'separator' }] : []),
    { role: 'undo', enabled: isEditable },
    { role: 'redo', enabled: isEditable },
    { role: 'cut', enabled: isEditable && hasSelection },
    { role: 'copy', enabled: hasSelection },
    { role: 'paste', enabled: isEditable },
    { type: 'separator' },
    { role: 'selectAll' },
  ];
}

const SAVEABLE = /^(https?|data|blob):/i;

// menuText keeps page text literal in a label, where & marks a mnemonic.
function menuText(value) {
  const text = value.replace(/\s+/g, ' ').trim();
  const chars = [...text];
  return (chars.length > 30 ? `${chars.slice(0, 30).join('')}…` : text).replaceAll('&', '&&');
}

// buildPageMenuTemplate is a browser tab's right-click menu. Electron ships
// Chromium without Chrome's own menus, so this follows Chrome's items and
// order. canOpen says whether an address may open as a tab; run holds one
// callback per action.
function buildPageMenuTemplate(params, { canGoBack, canGoForward, canOpen, run }) {
  const { linkURL, srcURL, mediaType, isEditable, editFlags, mediaFlags } = params;
  const selection = (params.selectionText ?? '').trim();
  const groups = [];
  const media = { image: 'Image', video: 'Video', audio: 'Audio' }[mediaType];

  if (linkURL) {
    groups.push([
      canOpen(linkURL) && { label: 'Open Link in New Tab', click: () => run.openTab(linkURL) },
    ], [
      SAVEABLE.test(linkURL) && { label: 'Save Link As…', click: () => run.save(linkURL) },
      { label: 'Copy Link Address', click: () => run.copyText(linkURL) },
    ]);
  }
  if (mediaType === 'canvas') {
    groups.push([{ label: 'Copy Image', click: run.copyImage }]);
  } else if (media && srcURL) {
    const loaded = mediaType === 'image' ? params.hasImageContents : !mediaFlags.inError;
    const canSave = loaded && (mediaType === 'image' || mediaFlags.canSave);
    groups.push([
      canOpen(srcURL) && { label: `Open ${media} in New Tab`, click: () => run.openTab(srcURL) },
      SAVEABLE.test(srcURL) && { label: `Save ${media} As…`, enabled: canSave, click: () => run.save(srcURL) },
      mediaType === 'image' && { label: 'Copy Image', enabled: loaded, click: run.copyImage },
      { label: `Copy ${media} Address`, click: () => run.copyText(srcURL) },
    ]);
    if (mediaType === 'video') {
      groups.push([
        { label: 'Copy Video Frame', enabled: loaded, click: run.copyVideoFrame },
        { label: 'Save Video Frame As…', enabled: loaded, click: run.saveVideoFrame },
      ]);
    }
  }
  if (isEditable) {
    if (params.misspelledWord) {
      groups.push([
        ...params.dictionarySuggestions.map((word) => ({ label: menuText(word), click: () => run.replaceMisspelling(word) })),
        { label: 'Add to Dictionary', click: () => run.learnWord(params.misspelledWord) },
      ]);
    }
    groups.push([
      { label: 'Undo', enabled: editFlags.canUndo, click: run.undo },
      { label: 'Redo', enabled: editFlags.canRedo, click: run.redo },
    ], [
      { label: 'Cut', enabled: editFlags.canCut, click: run.cut },
      { label: 'Copy', enabled: editFlags.canCopy, click: run.copy },
      { label: 'Paste', enabled: editFlags.canPaste, click: run.paste },
      { label: 'Paste as Plain Text', enabled: editFlags.canPaste, click: run.pastePlain },
      { label: 'Select All', enabled: editFlags.canSelectAll, click: run.selectAll },
    ]);
  } else if (selection) {
    groups.push([{ label: 'Copy', enabled: editFlags.canCopy, click: run.copy }]);
  }
  if (selection && params.formControlType !== 'input-password') {
    groups.push([{
      label: `Search Google for “${menuText(selection)}”`,
      click: () => run.openTab(`https://www.google.com/search?q=${encodeURIComponent(selection)}`),
    }]);
  }
  if (selection && !isEditable) groups.push([{ label: 'Print…', click: run.print }]);
  if (groups.length === 0) {
    groups.push([
      { label: 'Back', enabled: canGoBack, click: run.back },
      { label: 'Forward', enabled: canGoForward, click: run.forward },
      { label: 'Reload', click: run.reload },
    ], [
      { label: 'Save Page As…', click: run.savePage },
      { label: 'Print…', click: run.print },
    ]);
  }
  groups.push([{ label: 'Inspect', click: run.inspect }]);
  return groups
    .map((items) => items.filter(Boolean))
    .filter((items) => items.length > 0)
    .flatMap((items, i) => (i ? [{ type: 'separator' }, ...items] : items));
}

module.exports = { buildContextMenuTemplate, buildPageMenuTemplate };
