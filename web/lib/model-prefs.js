// Model picker recents and pins are client prefs: recents are the routes
// the server's terminal frames confirmed actually dispatched — recorded
// from the frame's validated binding, never from the request the client
// sent — and pins are the owner's own list of catalog rows, shown first.
// Both are arrays of binding keys under one prefs key each; a key is the
// JSON quadruple [runtime, runtimeId, modelRowId, service] — 'harness' or
// 'agent', the providerId or agentId, the picker's short model id, and
// the billing service the route's endpoint belonged to at dispatch — so
// the same model id on two providers, an agent, or the other OpenAI
// service stays independent entries, and a provider edited from ChatGPT
// plan to OpenAI API cannot inherit a stored Plan route. The 3-element
// keys an unreleased slice wrote are not a released format: they parse
// as absent and are never reinterpreted.
//
// The bare-id lists a released version stored — models.recent and
// models.pinned, one flat array of model ids naming no route — are
// carried into binding keys once, by migrateLegacyPrefs, when a complete
// catalog can say which route a bare id meant; an id that names none or
// several routes is dropped rather than guessed, and both legacy keys
// leave storage on that pass.

import { catalogRowBinding, modelRowId, parseBindingKey } from './models.js';
import { clearPref, setPref, state } from './store.js';

export const RECENT_LIMIT = 8;
export const PREF_RECENT_BINDINGS = 'models.recent.bindings';
export const PREF_PINNED_BINDINGS = 'models.pinned.bindings';
// PREF_RECENT_LEGACY and PREF_PINNED_LEGACY are the released bare-id lists
// the migration reads once. Nothing else reads them.
export const PREF_RECENT_LEGACY = 'models.recent';
export const PREF_PINNED_LEGACY = 'models.pinned';

const stringIds = (value) =>
  (Array.isArray(value) && value.every((x) => typeof x === 'string') ? value : []);

const dedupe = (list) => [...new Set(list)];

// bindingKeys reads a stored key array: strings only, each a parseable
// binding quadruple, duplicates dropped. Absent or malformed storage
// reads [].
const bindingKeys = (value, limit = Infinity) =>
  dedupe(stringIds(value).filter((k) => parseBindingKey(k))).slice(0, limit);

// bindingKey is the stored preference identity of one binding: runtime
// 'harness' or 'agent', runtimeId the providerId or agentId, the model's
// picker row id, and the billing service the terminal frame reported —
// the domain's own word, never a client-side classification. Anything
// else — a runtime outside the pair, a missing id, a service outside the
// closed set — is not a key and answers ''.
export function bindingKey(runtime, runtimeId, modelId, service) {
  if (runtime !== 'harness' && runtime !== 'agent') return '';
  if (typeof runtimeId !== 'string' || !runtimeId) return '';
  const model = modelRowId(modelId);
  if (!model) return '';
  const key = JSON.stringify([runtime, runtimeId, model, service]);
  return parseBindingKey(key) ? key : '';
}

// recentBindingKeys answers the stored recents newest-first, capped at
// RECENT_LIMIT, duplicates dropped.
export function recentBindingKeys(prefs) {
  return bindingKeys(prefs?.[PREF_RECENT_BINDINGS], RECENT_LIMIT);
}

// pinnedBindingKeys answers the stored pins in pin order, duplicates
// dropped.
export function pinnedBindingKeys(prefs) {
  return bindingKeys(prefs?.[PREF_PINNED_BINDINGS]);
}

// recordRecentBinding moves the dispatched binding's key to the front of
// the recents, drops any later duplicate, trims to RECENT_LIMIT, and
// persists. The binding is the terminal frame's validated route —
// {runtime, providerId?|agentId?, modelId, service} — so a replayed
// terminal rewrites the same key and a pre-dispatch or unbound terminal
// records nothing. The service is the frame's dispatch-time capture: a
// provider edited to the other OpenAI service before the terminal lands
// still records under the service that actually answered.
export function recordRecentBinding(binding) {
  const b = binding || {};
  const key = bindingKey(b.runtime, b.providerId || b.agentId || '', b.modelId, b.service);
  if (!key) return;
  const next = [key, ...recentBindingKeys(state.prefs).filter((k) => k !== key)]
    .slice(0, RECENT_LIMIT);
  setPref(PREF_RECENT_BINDINGS, next);
}

// togglePinnedBinding appends key when absent and removes it when
// present, preserving the order of the other pins. A key that is not a
// binding quadruple is a no-op — nothing is written.
export function togglePinnedBinding(key) {
  if (!parseBindingKey(key)) return;
  const cur = pinnedBindingKeys(state.prefs);
  const next = cur.includes(key) ? cur.filter((k) => k !== key) : [...cur, key];
  setPref(PREF_PINNED_BINDINGS, next);
}

// legacyBindingKey answers the one stored key a bare model id names in
// the catalog: every row answering to it — its own id or a variant
// member's — offers its route. Exactly one route answers → that key;
// none, or two that disagree → '', because a bare id two providers (or
// both OpenAI services) answer names no single route, and picking one is
// the confusion the binding keys exist to end.
export function legacyBindingKey(rows, bareId) {
  const model = modelRowId(bareId);
  if (!model) return '';
  let found = '';
  for (const row of rows || []) {
    const b = catalogRowBinding(row);
    if (!b || !b.models.has(model)) continue;
    const key = bindingKey(b.runtime, b.runtimeId, row.id, b.service);
    if (!key) continue;
    if (found && found !== key) return '';
    found = key;
  }
  return found;
}

// migrateLegacyPrefs carries the released bare-id lists into binding keys
// once the catalog is complete enough to say what each id named. Mapped
// routes join after the keys recorded since the update — the newer ones
// first, the legacy order kept — and an id no row answers, or two routes
// do, is dropped rather than guessed. Both legacy keys leave storage
// whether or not anything mapped: their shape is spent. A caller with no
// legacy key stored writes nothing, so it may run on every catalog change.
export function migrateLegacyPrefs(rows) {
  const prefs = state.prefs || {};
  const recent = PREF_RECENT_LEGACY in prefs ? stringIds(prefs[PREF_RECENT_LEGACY]) : null;
  const pinned = PREF_PINNED_LEGACY in prefs ? stringIds(prefs[PREF_PINNED_LEGACY]) : null;
  if (recent === null && pinned === null) return;
  const carry = (legacy, existing, limit) => dedupe([
    ...existing,
    ...legacy.map((id) => legacyBindingKey(rows, id)).filter(Boolean),
  ]).slice(0, limit);
  const put = (key, legacy, next) => {
    if (next.length || key in prefs) setPref(key, next);
    clearPref(legacy);
  };
  if (recent !== null) {
    put(PREF_RECENT_BINDINGS, PREF_RECENT_LEGACY, carry(recent, recentBindingKeys(prefs), RECENT_LIMIT));
  }
  if (pinned !== null) {
    put(PREF_PINNED_BINDINGS, PREF_PINNED_LEGACY, carry(pinned, pinnedBindingKeys(prefs), Infinity));
  }
}
