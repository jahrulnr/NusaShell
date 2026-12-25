// The settings document as a page edits it: one read when the page opens, a
// retry, and the document a write answers with, so the fields keep showing
// what the server holds instead of a stale copy.
import { useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from './api.js';

// useSettingsDoc answers [doc, { reload, saved }]. doc is
// { status: 'loading' } | { status: 'error', error } | { status: 'ready', d }.
export function useSettingsDoc() {
  const [doc, setDoc] = useState({ status: 'loading' });
  const reload = () => {
    setDoc({ status: 'loading' });
    api.settings().then((d) => setDoc({ status: 'ready', d }), (e) => setDoc({ status: 'error', error: errorText(e) }));
  };
  useEffect(reload, []);
  return [doc, { reload, saved: (d) => setDoc({ status: 'ready', d }) }];
}

// getPath reads a dotted key of the settings document ('notifications.desktop').
export const getPath = (o, k) => k.split('.').reduce((a, p) => a?.[p], o);

// readingConsent answers the one switch behind read_media: whether a file a
// model asks for may be sent out of the app. An absent leaf is off, and only a
// JSON true turns it on — a string is not consent.
export const readingConsent = (d) => d?.media?.reading_consent === true;

// setReadingConsent writes that switch. The leaf is a boolean, and the server
// refuses the string "true" without changing anything, so the literal goes out
// as a boolean and never as a sentence.
export const setReadingConsent = (on) => api.setSettings({ 'media.reading_consent': on === true });

// rolePath is the settings section a role lives under — models.<id> for the
// model roles, role.path for the skills roles that keep their picks beside
// the rest of the skills configuration.
export const rolePath = (role) => role.path || `models.${role.id}`;

// roleValue is the role's own section of a settings document.
export const roleValue = (role, d) => getPath(d, rolePath(role));

// roleLeaves answers the settings leaves a role may write — the one place the
// page decides that, for both the model picker and the effort select. A role
// without an effort has no such leaf, and writing one anyway would fail the
// whole atomic write: the server refuses a leaf it does not know, and the model
// picked in the same change would be lost with it. A clearsAgent role takes an
// agent leaf too — not to pick one (no agent can serve it) but so every pick,
// the empty one included, clears an agent the CLI may have set.
export function roleLeaves(role) {
  const base = rolePath(role);
  const leaves = [`${base}.provider`, `${base}.model`];
  if (role.agents || role.clearsAgent) leaves.push(`${base}.agent`);
  if (role.effort) leaves.push(`${base}.effort`);
  if (role.fusions) leaves.push(`${base}.fusion`);
  return leaves;
}

// rolePatch is what a model picker writes for its role: a provider and a
// model, an agent for the roles that take one, a fusion for the role that
// takes one, and an effort only for the roles that have one — an agent or a
// fusion carries its own, and a role with no model cannot keep one.
export function rolePatch(role, next) {
  const base = rolePath(role);
  const leaves = roleLeaves(role);
  const vals = {};
  if (leaves.includes(`${base}.provider`)) vals[`${base}.provider`] = next.provider || '';
  if (leaves.includes(`${base}.model`)) vals[`${base}.model`] = next.model || '';
  if (leaves.includes(`${base}.agent`)) vals[`${base}.agent`] = next.agent || '';
  if (leaves.includes(`${base}.effort`) && (next.agent || next.fusion || !next.provider || !next.model)) {
    vals[`${base}.effort`] = '';
  }
  if (leaves.includes(`${base}.fusion`)) vals[`${base}.fusion`] = next.fusion || '';
  return vals;
}

// fallbackHint is what a role with a fallback says about the model it
// actually runs on, or null when there is nothing to say: the role's own
// provider+model pair answers for itself, and a role with no fallback never
// calls this. warn picks the tone — a state that cannot run is warn, the
// "now using" answer is faint.
export function fallbackHint(role, d) {
  const fb = role?.fallback;
  if (!fb) return null;
  const own = roleValue(role, d);
  if (own?.agent) {
    return { warn: true, text: `An agent cannot run this. Pick a model, or choose “Same as ${fb.title}” to clear it.` };
  }
  if (own?.provider && own?.model) return null;
  const via = getPath(d, `models.${fb.role}`);
  if (via?.agent) {
    return { warn: true, text: `${fb.title} is an agent, which cannot run this. Pick a model here.` };
  }
  if (via?.provider && via?.model) {
    return { warn: false, text: `Now using ${via.provider} / ${via.model}, from ${fb.title}.` };
  }
  return { warn: true, text: `${fb.title} has no model, so ${fb.stops}. Pick a model here or for ${fb.title}.` };
}

// offlineRolePatch is what picking an installed offline engine writes:
// the cloud role cleared and the offline selection set in the same
// atomic write, so the one speech-source rule runs the offline engine.
// The role's offline.select leaf names which media.* key takes the id.
export function offlineRolePatch(role, id) {
  const sel = role?.offline?.select;
  if (!sel) return null;
  const base = rolePath(role);
  return { [`${base}.provider`]: '', [`${base}.model`]: '', [sel]: id };
}

// setRoleEffort writes the effort a thread of that role starts on. A role with
// no effort leaf answers null and writes nothing, so the select that offers it
// and the write it makes read the same rule.
export function setRoleEffort(role, effort) {
  const leaf = `${rolePath(role)}.effort`;
  if (!roleLeaves(role).includes(leaf)) return null;
  return api.setSettings({ [leaf]: effort || '' });
}

// ---------------- durations ----------------

// The server spells a duration in Go's form ("0s", "90s", "5m0s", "1h0m0s",
// "500ms"): a sequence of decimal amounts each with its unit. These three
// helpers are the only place the page reads or writes that form.

export const DUR_UNIT_MS = { ns: 1e-6, us: 1e-3, 'µs': 1e-3, ms: 1, s: 1000, m: 60000, h: 3600000 };
const DUR_ORDER = ['ms', 's', 'm', 'h'];

// parseDuration answers the milliseconds a Go duration means, or null when
// the text is not that form.
export function parseDuration(text) {
  if (typeof text !== 'string') return null;
  let t = text.trim();
  if (!t) return null;
  if (t === '0') return 0;
  let ms = 0;
  const re = /^(\d+(?:\.\d+)?|\.\d+)(ns|us|µs|ms|s|m|h)/;
  while (t) {
    const m = re.exec(t);
    if (!m) return null;
    ms += parseFloat(m[1]) * DUR_UNIT_MS[m[2]];
    t = t.slice(m[0].length);
  }
  return ms;
}

// durationIn answers { n, unit } for a Go duration in the requested unit
// ('s', 'm', or 'h'), or in the next smaller unit the value is whole in:
// "90s" is not whole minutes, so it reads as 90 seconds. Zero is whole in
// every unit, so it always takes the requested one. A sub-millisecond
// value answers null — no settings leaf takes one.
export function durationIn(text, unit) {
  const ms = parseDuration(text);
  if (ms === null) return null;
  for (let i = DUR_ORDER.indexOf(unit); i >= 0; i -= 1) {
    const u = DUR_ORDER[i];
    const n = ms / DUR_UNIT_MS[u];
    if (Number.isInteger(n)) return { n, unit: u };
  }
  return null;
}

// durationText spells a count of one unit back in the server's form.
export const durationText = (n, unit) => `${n}${unit}`;
