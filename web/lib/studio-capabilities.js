// Studio capability reads: which catalog models may serve a studio kind,
// the bounded shared cache behind the generation surfaces' media
// capabilities read, and the descriptor checks that decide whether a
// staged value could be sent. Rendering and send gating share these
// answers — the server stays the final validator.
import { createLru } from './lru.js';
import { api, errorText } from './api.js';
import { emit } from './store.js';

// acceptsInput is the client half of entity.Model.AcceptsInput: a model
// whose catalog declared no input modalities fails open — the provider
// stays the final validator.
export const acceptsInput = (model, modality) => {
  const inputs = model?.inputModalities || [];
  return !inputs.length || inputs.includes(modality);
};

// acceptsOutput is the client half of entity.Model.AcceptsOutput, with
// the same fail-open rule as acceptsInput.
export const acceptsOutput = (model, modality) => {
  const outputs = model?.outputModalities || [];
  return !outputs.length || outputs.includes(modality);
};

// studioModelServes is the strict positive-evidence read of whether a
// catalog model may serve a studio kind — the client half of the server's
// ServesType: a declared modelType decides outright (a wrong one vetoes
// even promising modalities), except that text-speech also serves speech
// while it takes text input, and an undeclared one serves image or video
// only through declared output modalities. Nothing is inferred from names,
// and audio output never implies speech or music.
export function studioModelServes(model, kind) {
  if (!model || !['image', 'video', 'speech', 'music'].includes(kind)) return false;
  if (model.modelType) {
    if (model.modelType === 'text-speech') return kind === 'speech' && acceptsInput(model, 'text');
    return model.modelType === kind;
  }
  const outputs = model.outputModalities || [];
  return (kind === 'image' || kind === 'video') && outputs.includes(kind);
}

// ---------- shared capability read cache ----------
//
// One bounded LRU of media-capabilities answers keyed by
// provider/model/endpoint, so the generation chip, the thread-settings
// panel, and a revisit to the same selection share one read instead of
// each fetching its own. An entry keeps its last good answer through a
// refresh or an error; a different key can only ever see its own answer.

const CAPS_LRU = 100;
const ERROR_RETRY_MS = 5000;
// READY_TTL_MS matches the server-side media-capabilities cache lifetime:
// past it a ready entry is stale evidence. Send gating is a stronger
// consumer than the options display ever was — a long-lived tab must not
// refuse or admit a paid call on week-old capability answers — so an
// expired entry revalidates while its last answer stays visible.
const READY_TTL_MS = 15 * 60 * 1000;
const SLOW_MS = 2500;
const PARAM_KIND_KEYS = {
  image: ['aspectRatio', 'size', 'count'],
  video: ['aspectRatio', 'resolution', 'duration', 'generateAudio'],
  speech: [],
  music: [],
};
const PARAM_LABELS = {
  aspectRatio: 'Aspect ratio', size: 'Size', resolution: 'Resolution',
  count: 'Count', duration: 'Duration', generateAudio: 'Generate audio',
};

let cache = createLru(CAPS_LRU);

export function studioCapsKey(providerId, modelId, endpoint = '') {
  return JSON.stringify([providerId || '', modelId || '', endpoint || '']);
}

export function peekStudioCaps(providerId, modelId, endpoint = '') {
  const entry = cache.get(studioCapsKey(providerId, modelId, endpoint));
  // A stale ready entry keeps answering — flipping render and gate to
  // unknown mid-session would be worse — but quietly revalidates through
  // the same dedupe path every other caller takes, so the next read is fresh.
  if (entry && providerId && modelId && entry.phase === 'ready' && !entry.flight
    && Date.now() - entry.at > READY_TTL_MS) {
    ensureStudioCaps(providerId, modelId, endpoint);
  }
  return entry;
}

export function clearStudioCaps() {
  cache = createLru(CAPS_LRU);
}

function settle(entry, phase, { caps, err } = {}) {
  clearTimeout(entry.slowTimer);
  entry.slowTimer = null;
  entry.phase = phase;
  if (caps !== undefined) entry.caps = caps;
  entry.err = err || '';
  entry.slow = false;
  entry.at = Date.now();
  entry.flight = null;
  // A settle can land after the entry was evicted mid-flight; put it back
  // so the answer is not lost with the eviction.
  cache.set(entry.key, entry);
  emit();
}

function fetchCaps(entry, providerId, modelId, endpoint, refresh) {
  entry.phase = 'loading';
  entry.err = '';
  entry.slow = false;
  clearTimeout(entry.slowTimer);
  entry.slowTimer = setTimeout(() => { entry.slow = true; emit(); }, SLOW_MS);
  emit();
  entry.flight = api.mediaCapabilities(providerId, modelId, endpoint, refresh).then(
    (caps) => settle(entry, 'ready', { caps }),
    (e) => settle(entry, 'error', { err: errorText(e) }),
  );
}

// ensureStudioCaps answers the entry for one provider/model/endpoint,
// fetching only when there is nothing fresher to show: an in-flight or
// ready entry dedupes, an error entry retries after a short backoff (or
// immediately on refresh), and a refresh keeps the previous answer
// visible while the new one loads. An empty pick stays idle and never
// fetches.
export function ensureStudioCaps(providerId, modelId, endpoint = '', refresh = false) {
  const key = studioCapsKey(providerId, modelId, endpoint);
  let entry = cache.get(key);
  if (!entry) {
    entry = { key, flight: null, phase: 'idle', caps: null, err: '', slow: false, at: 0, slowTimer: null };
    cache.set(key, entry);
  }
  if (!providerId || !modelId) return entry;
  if (entry.phase === 'loading') return entry;
  if (entry.phase === 'ready' && !refresh && Date.now() - entry.at < READY_TTL_MS) return entry;
  if (entry.phase === 'error' && !refresh && Date.now() - entry.at < ERROR_RETRY_MS) return entry;
  fetchCaps(entry, providerId, modelId, endpoint, refresh === true);
  return entry;
}

// ---------- staged-value checks ----------

const utf8 = new TextEncoder();
const codePoints = (s) => [...s].length;
const utf8Bytes = (s) => utf8.encode(s).length;
const PARAM_STRING_POINTS = 32;
const PARAM_STRING_BYTES = 512;

// descriptorAccepts is the client half of the server's descriptor check:
// the same type, members, and bounds decide whether a staged value could
// be sent. A numeric values list is a closed discrete allowlist; min/max
// read as a continuous range only when that list is empty. The server
// revalidates on send — this decides what the notice and send gate say.
export function descriptorAccepts(d, value) {
  switch (d?.type) {
    case 'enum': return typeof value === 'string' && (d.values || []).includes(value);
    case 'boolean': return typeof value === 'boolean';
    case 'string': {
      if (typeof value !== 'string') return false;
      if (codePoints(value) > PARAM_STRING_POINTS) return false;
      const limit = d.maxLength > 0 ? d.maxLength : PARAM_STRING_BYTES;
      return utf8Bytes(value) <= limit;
    }
    // count and duration are whole numbers by the domain; a 'number'
    // descriptor that would admit fractions does not widen them here.
    case 'integer':
    case 'number': {
      if (typeof value !== 'number' || !Number.isFinite(value) || !Number.isInteger(value)) return false;
      const values = Array.isArray(d.values) ? d.values : [];
      if (values.length) return values.some((v) => Number(v) === value);
      if (d.min != null && value < d.min) return false;
      if (d.max != null && value > d.max) return false;
      return true;
    }
  }
  return false;
}

// descriptorUsable is the positive-evidence shape both rendering and
// classification can act on; a malformed descriptor is unknown evidence,
// never a control and never a refusal.
export function descriptorUsable(d) {
  switch (d?.type) {
    case 'enum': return Array.isArray(d.values) && d.values.length > 0;
    case 'boolean':
    case 'string': return true;
    case 'integer':
    case 'number': {
      if (d.values != null && !Array.isArray(d.values)) return false;
      return (d.values || []).every((v) => Number.isFinite(Number(v)) && (d.type !== 'integer' || Number.isInteger(Number(v))));
    }
  }
  return false;
}

// classifyStudioParams is the shared two-class read of staged call-owned
// parameters for one studio kind. Missing evidence, unknown, or unusable
// evidence is unverified — a warning, never a send refusal; an explicit
// unsupported answer or a value outside positive evidence is blocked.
// Values belonging to another kind are dormant and never classified.
export function classifyStudioParams(params, report, kind) {
  const p = params || {};
  const rep = report || {};
  const classes = { unverified: [], blocked: [] };
  for (const key of PARAM_KIND_KEYS[kind] || []) {
    const v = p[key];
    if (v === '' || v === 0 || v === null || v === undefined) continue;
    const entry = rep[key];
    if (entry?.status === 'unsupported') {
      classes.blocked.push(key);
    } else if (entry?.status !== 'supported' || !descriptorUsable(entry.descriptor)) {
      classes.unverified.push(key);
    } else if (!descriptorAccepts(entry.descriptor, v)) {
      classes.blocked.push(key);
    }
  }
  return classes;
}

// studioParamNoticeText keeps the two-class copy byte-identical wherever
// it appears — the generation panel's notice and the composer's send
// refusal read as one contract, not two near-matches.
export function studioParamNoticeText(type, keys) {
  const names = (keys || []).map((key) => PARAM_LABELS[key] || key).join(', ');
  if (!names) return '';
  if (type === 'blocked') return `Not supported by this model: ${names}. Reset them before sending.`;
  return `Unverified for this model: ${names}. The provider decides whether to accept them.`;
}
