// Model picker recents and pins are client prefs (ticket #192, decision
// b): recents are the last models actually sent with — recorded by the
// send path on acceptance, never on a click — and pins are the owner's
// own list, shown first. Both are plain string-id arrays under one prefs
// key each; a stored value that is not an array of strings reads as empty.

import { setPref, state } from './store.js';

export const RECENT_LIMIT = 8;
export const PREF_RECENT = 'models.recent';
export const PREF_PINNED = 'models.pinned';

const stringIds = (value) =>
  (Array.isArray(value) && value.every((x) => typeof x === 'string') ? value : []);

const dedupe = (list) => [...new Set(list)];

// recentModelIds answers the stored recents newest-first, capped at
// RECENT_LIMIT, duplicates dropped. Absent or malformed storage reads [].
export function recentModelIds(prefs) {
  return dedupe(stringIds(prefs?.[PREF_RECENT])).slice(0, RECENT_LIMIT);
}

// pinnedModelIds answers the stored pins in pin order, duplicates dropped.
export function pinnedModelIds(prefs) {
  return dedupe(stringIds(prefs?.[PREF_PINNED]));
}

// recordRecentModel moves modelId to the front of the recents, drops any
// later duplicate, trims to RECENT_LIMIT, and persists. Empty or
// non-string ids are a no-op — nothing is written.
export function recordRecentModel(modelId) {
  if (typeof modelId !== 'string' || !modelId) return;
  const next = [modelId, ...recentModelIds(state.prefs).filter((id) => id !== modelId)]
    .slice(0, RECENT_LIMIT);
  setPref(PREF_RECENT, next);
}

// togglePinnedModel appends modelId when absent and removes it when
// present, preserving the order of the other pins. Empty or non-string
// ids are a no-op — nothing is written.
export function togglePinnedModel(modelId) {
  if (typeof modelId !== 'string' || !modelId) return;
  const cur = pinnedModelIds(state.prefs);
  const next = cur.includes(modelId) ? cur.filter((id) => id !== modelId) : [...cur, modelId];
  setPref(PREF_PINNED, next);
}
