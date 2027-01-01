// Local models: the GET /api/llama snapshot, moved along by llama.update
// socket frames. A frame with a job carries that job's progress; one without
// says something else changed, and the snapshot is read again. chat.js feeds
// the frames in, so a download keeps its place whether or not a page shows
// it. The Settings page and the setup step subscribe.
import { api, errorText } from './api.js';
import { toast } from './store.js';
import { formatBytes, observeInstallSpeed } from './offline.js';

// KINDS are the kinds of model llama.cpp runs here, in the page's order.
// role is the job in Settings → Models a kind does; job names it in a
// sentence after "as".
export const KINDS = [
  { id: 'embedding', label: 'Embedding', role: 'embedding',
    desc: 'Finds past threads, files, and memories by meaning, not only by words.' },
  { id: 'rerank', label: 'Rerank', role: 'rerank',
    desc: 'Puts search results in order, best match first.' },
  { id: 'decision', label: 'Decision', role: 'guard',
    desc: 'Chooses between given answers. The guard uses it to judge what a contact may do on WhatsApp and Telegram.' },
  { id: 'tts', label: 'Text to speech', role: 'speech',
    desc: 'Reads text aloud.' },
  { id: 'stt', label: 'Speech to text', role: 'transcription',
    desc: 'Turns voice input and audio files into text.' },
  { id: 'llm', label: 'Chat', role: '',
    desc: 'Answers in threads, like a model from a provider.' },
];
export const kindOf = (id) => KINDS.find((k) => k.id === id) || null;

// ROLE_NAMES are the jobs as Settings → Models titles them.
export const ROLE_NAMES = {
  threads: 'New threads', chat: 'Chat channels', utility: 'Utility', guard: 'Guard', embedding: 'Embedding',
  rerank: 'Rerank', vision: 'Vision', speech: 'Speech', transcription: 'Speech to text',
};

const PHASES = {
  queued: 'Waiting', prepare: 'Preparing', download: 'Downloading', verify: 'Checking the download',
  extract: 'Unpacking', check: 'Trying it out', fetch: 'Fetching the source', build: 'Building',
};

// ---------------- state ----------------

const fresh = () => ({ status: 'idle', data: null, error: '', speed: {} });
let snap = fresh();
const listeners = new Set();
let probes = new Map();
const set = (patch) => { snap = { ...snap, ...patch }; for (const fn of listeners) fn(snap); };

export const llamaSnapshot = () => snap;
export function subscribeLlama(fn) {
  listeners.add(fn);
  fn(snap);
  return () => listeners.delete(fn);
}
// resetLlama is the first-load state again, for tests.
export function resetLlama() {
  snap = fresh();
  probes = new Map();
  for (const fn of listeners) fn(snap);
}

// loadLlama reads the snapshot. A failure keeps the last good one; only a
// first load with nothing to show becomes an error. Of two reads that
// overlap the later one wins.
let seq = 0;
export async function loadLlama() {
  const mine = ++seq;
  if (!snap.data) set({ status: 'loading', error: '' });
  try {
    const data = await api.llama();
    if (mine === seq) set({ status: 'ready', data, error: '' });
  } catch (e) {
    if (mine === seq && !snap.data) set({ status: 'error', error: errorText(e) });
  }
}

// Several changes close together are one read.
let timer = null;
function loadSoon() {
  if (!listeners.size || timer) return;
  timer = setTimeout(() => { timer = null; void loadLlama(); }, 150);
}

const ENDED = ['done', 'failed', 'stopped'];
export const jobEnded = (j) => ENDED.includes(j?.phase);

// llamaFrame takes one llama.update payload.
export function llamaFrame(payload = {}) {
  const job = payload.job;
  if (!job) { loadSoon(); return; }
  if (job.phase === 'done' && job.message) toast(job.message, 'success');
  if (ENDED.includes(job.phase)) probes.delete(job.id);
  let speed = 0;
  if (job.phase === 'download') {
    const probe = probes.get(job.id) || { phase: '', fetched: 0, at: 0, speedEma: 0 };
    probes.set(job.id, probe);
    speed = observeInstallSpeed(probe, job.phase, job.done || 0, performance.now());
  }
  if (snap.data) {
    const jobs = (snap.data.jobs || []).filter((j) => j.id !== job.id);
    // A failed job stays listed until it is retried or dismissed.
    if (job.phase !== 'done' && job.phase !== 'stopped') jobs.push(job);
    jobs.sort((a, b) => Number(a.id.slice(1)) - Number(b.id.slice(1)));
    set({ data: { ...snap.data, jobs }, speed: { ...snap.speed, [job.id]: speed } });
  }
  if (ENDED.includes(job.phase)) loadSoon();
}

// noteJob shows a job the moment its request was accepted, before the first
// frame arrives.
export function noteJob(job) {
  if (job?.id && snap.data && !(snap.data.jobs || []).some((j) => j.id === job.id)) {
    set({ data: { ...snap.data, jobs: [...(snap.data.jobs || []), job] } });
  }
  loadSoon();
}

// ---------------- reading the snapshot ----------------

export const modelJob = (data, id) => (data?.jobs || []).find((j) => j.kind === 'model' && j.target === id) || null;
export const runtimeJob = (data) => (data?.jobs || []).find((j) => j.kind !== 'model') || null;
export const activeVersion = (data) => (data?.runtime?.versions || []).find((v) => v.active) || null;

// suggestions are the picks worth putting before the owner for one kind: not
// installed yet and not too large. Among those that simply fit, one made for
// the language the browser is set to goes first and takes the mark.
export function suggestions(data, kind, language = globalThis.navigator?.language || '') {
  const list = (data?.picks || []).filter((p) => p.kind === kind && !p.installedId && p.fit.level !== 'too_big');
  const code = language.toLowerCase().split('-')[0];
  const own = code && list.find((p) => p.speaks === code && p.fit.level === 'good');
  if (!own) return list;
  return [{ ...own, recommended: true, why: `Made for ${languageName(code)}, the language of your browser.` },
    ...list.filter((p) => p !== own).map((p) => ({ ...p, recommended: false }))];
}
const languageName = (code) => { try { return new Intl.DisplayNames(['en'], { type: 'language' }).of(code); } catch { return code; } };

// versionName is how a llama.cpp is called: its version when it has one,
// else the build or commit it came from.
export function versionName(v) {
  if (!v) return '';
  if (v.version) return 'v' + v.version.replace(/^v/, '');
  return [v.tag, v.commit].filter(Boolean).join(' · ') || v.id;
}

// serverState is the one word the page shows for llama.cpp.
export function serverState(data) {
  const r = data?.runtime;
  if (!r) return { tone: 'idle', text: '' };
  const job = runtimeJob(data);
  if (job && !jobEnded(job)) return { tone: 'busy', text: `${r.installed ? 'Updating' : 'Installing'}${percentText(job)}` };
  if (!r.installed) return { tone: 'idle', text: 'Not installed' };
  const v = versionName(activeVersion(data));
  if (!r.enabled) return { tone: 'idle', text: `Off · ${v}` };
  if (r.server.state === 'running') return { tone: 'ok', text: `Running · ${v}` };
  if (r.server.state === 'starting') return { tone: 'busy', text: 'Starting' };
  if (r.server.state === 'failed') return { tone: 'bad', text: 'Not running' };
  return { tone: 'idle', text: `Ready · ${v}` };
}

// percent is how far a job is, or null when it cannot be measured.
export function percent(job) {
  if (!job || !(job.total > 0) || !['download', 'build', 'verify', 'extract'].includes(job.phase)) return null;
  return Math.min(100, Math.floor((job.done / job.total) * 100));
}
const percentText = (job) => { const p = percent(job); return p === null ? '' : ` · ${p}%`; };

// jobText is a job's progress line: "Downloading · 45 MB of 120 MB · 3.2 MB/s".
export function jobText(job, speed = 0) {
  if (!job) return '';
  const parts = [job.message && job.phase !== 'download' ? job.message : PHASES[job.phase] || 'Working'];
  if (job.phase === 'download' && job.total > 0) parts.push(`${formatBytes(job.done) || '0 MB'} of ${formatBytes(job.total)}`);
  else if (job.phase === 'build' && job.total > 0) parts.push(`${percent(job)}%`);
  if (job.phase === 'download' && speed > 0) parts.push(`${formatBytes(speed)}/s`);
  return parts.join(' · ');
}

// loadText says where an installed model stands in memory.
export const LOAD_TEXT = { loaded: 'In memory', loading: 'Loading', sleeping: 'Asleep' };

// machineText is this computer in one line.
export function machineText(m) {
  if (!m) return '';
  const gpus = (m.gpus || []).map((g) => g.name + (g.memoryBytes > 0 ? ` (${gigabytes(g.memoryBytes)})` : ''));
  return [
    m.memoryBytes > 0 && `${gigabytes(m.memoryBytes)} memory`,
    m.cores > 0 && `${m.cores} ${m.cores === 1 ? 'core' : 'cores'}`,
    m.graphics ? gpus.join(', ') || 'Apple graphics' : 'no separate graphics card',
  ].filter(Boolean).join(' · ');
}
// gigabytes rounds to what is printed on the box: 15.7 GB reads "16 GB".
export const gigabytes = (n) => `${Math.max(1, Math.round(n / 2 ** 30))} GB`;

// tokensText is a context size as model makers write it: 32768 is "32K".
export const tokensText = (n) => (n >= 1024 ? `${Math.round(n / 1024)}K` : String(n || 0));

// roleHolder names what does a kind's job now, in the words of the page that
// assigns it. providers is the store's list and offline the speech status.
export function roleHolder(kind, doc, providers = [], offline = null) {
  const k = kindOf(kind);
  const r = k?.role ? doc?.models?.[k.role] : null;
  if (!k?.role) return null;
  if (r?.agent) return { text: r.agent, local: false };
  if (r?.provider && r?.model) {
    const p = providers.find((x) => x.id === r.provider);
    const m = p?.models?.find((x) => x.id === r.model);
    return { text: m?.name || r.model, via: p?.name || r.provider, provider: r.provider, model: r.model, local: p?.managed === true };
  }
  const off = kind === 'tts' ? offline?.tts : kind === 'stt' ? offline?.stt : null;
  if (off?.ready) {
    const list = (kind === 'tts' ? off.voices : off.models) || [];
    const id = kind === 'tts' ? off.selectedVoice : off.selectedModel;
    return { text: list.find((x) => x.id === id)?.label || id, via: kind === 'tts' ? 'Piper, offline' : 'Whisper, offline', local: false };
  }
  return null;
}
