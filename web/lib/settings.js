// The settings document as a page edits it: one read when the page opens, a
// retry, and the document a write answers with, so the fields keep showing
// what the server holds instead of a stale copy.
import { useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from './api.js';
import { useFreshness, freshnessMark } from './freshness.js';

// Every mounted consumer reads the same document, so the fetches share one
// sequence and one slot: docSeq orders every read and every save's answer —
// an older GET can never overwrite the document a newer save returned. A
// mount may join the read already out while it is still current, but a
// notice or a retry never joins one: the GET in flight may have been
// answered before the write its notice announces, so it queues the single
// follow-up read every waiter shares (docFollow). A burst of notices and
// mounts then costs at most two GETs. A save moves docSeq, so a read issued
// before it is never joined: the next read goes out fresh.
let docSeq = 0;
let docInflight = null;
let docFollow = null;

const issueRead = () => {
  const mine = ++docSeq;
  const promise = api.settings().then(
    (d) => ({ mine, ok: true, d }),
    (e) => ({ mine, ok: false, e }),
  );
  // stamp is the freshness mark at issue time: a notice flush newer than
  // it announces writes this GET may not carry, so its callers must queue
  // the follow-up instead of joining.
  docInflight = { promise, seq: mine, stamp: freshnessMark() };
  const settle = () => {
    if (docInflight?.promise !== promise) return;
    docInflight = null;
    if (docFollow) {
      const f = docFollow;
      docFollow = null;
      f.start();
    }
  };
  promise.then(settle, settle);
  return promise;
};

// readDoc(join) answers the promise a caller waits on. A joiner — a mount —
// may share the newest read already ordered (the queued follow-up first,
// then a still-current read in flight). Anyone else queues the one
// follow-up behind the read in flight, or reads now when none is out.
const readDoc = (join) => {
  if (docFollow) return docFollow.promise;
  if (docInflight) {
    const current = docInflight.seq === docSeq;
    // A joiner shares any still-current read; a notice or retry shares one
    // only when it was issued during this flush or a later one — an older
    // GET can carry the document from before the write announced.
    if (join ? current : current && docInflight.stamp >= freshnessMark()) return docInflight.promise;
    let start;
    const promise = new Promise((resolve) => { start = () => resolve(issueRead()); });
    docFollow = { promise, start };
    return promise;
  }
  return issueRead();
};

// useSettingsDoc answers [doc, { reload, saved }]. doc is
// { status: 'loading' } | { status: 'error', error } | { status: 'ready', d }.
// It loads on mount, re-reads quietly when one of kinds changes, and keeps
// the document on a quiet failure — one that supersedes a read nobody has
// seen the answer of is not quiet, so its failure still shows.
export function useSettingsDoc(kinds = ['setting']) {
  const [doc, setDoc] = useState({ status: 'loading' });
  const seen = useRef(false);
  const alive = useRef(true);
  // run issues one read and applies its answer unless a newer read or save
  // has moved the sequence on. A dropped answer re-reads when this consumer
  // has never seen a document, so a superseded first load cannot stick the
  // skeleton forever.
  const runRef = useRef(null);
  if (runRef.current === null) {
    runRef.current = (quiet, join) => {
      const p = readDoc(join);
      p.then((res) => {
        if (!alive.current) return;
        if (res.mine !== docSeq) {
          // A newer read or save superseded this answer. Re-run as a
          // joiner: whatever is current now was ordered after everything
          // this consumer has seen, so sharing it is the fresh read —
          // queueing behind it would only add a GET.
          if (!seen.current) runRef.current(quiet, true);
          return;
        }
        if (res.ok) {
          seen.current = true;
          setDoc({ status: 'ready', d: res.d });
        } else if (!(quiet && seen.current)) {
          setDoc({ status: 'error', error: errorText(res.e) });
        }
      });
      return p;
    };
  }
  const run = runRef.current;
  useEffect(() => {
    alive.current = true;
    void run(false, true);
    return () => { alive.current = false; };
  }, []);
  useFreshness(kinds, () => { void run(true, false); });
  // saved is the document a write answered with: it is the newest truth, so
  // it moves the shared sequence and every older GET drops.
  const saved = (d) => { docSeq += 1; seen.current = true; setDoc({ status: 'ready', d }); };
  // reload is the visible re-read — after a save or a retry press. It never
  // joins a read already out: that answer may predate what the owner asked
  // for, so it queues the same single follow-up a notice would.
  const reload = () => { setDoc({ status: 'loading' }); return run(false, false); };
  return [doc, { reload, saved }];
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
