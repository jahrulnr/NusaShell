// The Models role cards' connection presets become a provider the owner
// still connects: the dialog opens filled with the endpoint and style, and
// the key is the owner's to type.
import { api } from './api.js';

let cache = null; // the in-flight or settled fetch — one read per page load

// modelPresets answers the server's preset list, memoized so the Models
// card and the provider dialog share the one fetch. A failure is not kept:
// the next caller retries.
export function modelPresets() {
  cache ??= api.modelPresets()
    .then((r) => r?.data || [])
    .catch((e) => { cache = null; throw e; });
  return cache;
}

// resetModelPresets drops the memo — tests re-arm the fetch.
export function resetModelPresets() { cache = null; }

export function presetProvider(preset) {
  if (!preset || !preset.id) return null;
  return { isNew: true, id: preset.id, name: preset.title || preset.id, style: preset.style || 'completion', endpoint: preset.endpoint || '' };
}

export function presetHref(preset) {
  return preset?.custom ? '#/settings/providers/new' : '#/settings/providers/new?preset=' + encodeURIComponent(preset.id);
}
