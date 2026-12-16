// Offline speech install state: the GET /api/media/offline snapshot, the
// in-flight install's progress (offline.install socket frames), and the
// last failure — kept per kind (stt, tts) so one tile's install never
// paints the other's. The settings cards subscribe; chat.js feeds frames
// in, so the tiles move whether or not the page is open.
import { api, errorText } from './api.js';

// PHASE_LABEL is the progress line's phase name; an unnamed phase falls
// back to the wire's own message.
const PHASE_LABEL = { engine: 'Downloading engine', model: 'Downloading model', verify: 'Verifying' };

const now = () => (typeof performance !== 'undefined' ? performance.now() : Date.now());

// formatBytes renders a byte count the way the progress line reads it:
// whole numbers from 10 up, one decimal below.
export function formatBytes(n) {
  if (!Number.isFinite(n) || n <= 0) return '';
  const units = ['B', 'KB', 'MB', 'GB'];
  let value = n;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) { value /= 1024; unit += 1; }
  const shown = value >= 10 || unit === 0 ? Math.round(value) : value.toFixed(1);
  return `${shown} ${units[unit]}`;
}

// observeInstallSpeed is an EMA of the download rate across progress
// frames, reset whenever the phase changes. probe is the caller's
// { phase, fetched, at, speedEma }.
export function observeInstallSpeed(probe, phase, fetched, nowMs) {
  if (phase !== probe.phase) {
    probe.phase = phase;
    probe.fetched = fetched;
    probe.at = nowMs;
    probe.speedEma = 0;
    return 0;
  }
  const dt = (nowMs - probe.at) / 1000;
  if (dt < 0.25) return probe.speedEma;
  const instant = Math.max(0, fetched - probe.fetched) / dt;
  probe.speedEma = probe.speedEma > 0 ? probe.speedEma * 0.6 + instant * 0.4 : instant;
  probe.fetched = fetched;
  probe.at = nowMs;
  return Math.round(probe.speedEma);
}

// installProgressText is the progress line under the tile:
// "Downloading engine · 45 MB of 120 MB · 3.2 MB/s". Parts the frame does
// not carry are simply absent.
export function installProgressText(p) {
  if (!p) return '';
  const parts = [PHASE_LABEL[p.phase] || p.message || p.phase || 'Working…'];
  if (p.total > 0) parts.push(`${formatBytes(p.fetched)} of ${formatBytes(p.total)}`);
  else if (p.fetched > 0) parts.push(formatBytes(p.fetched));
  if (p.speed > 0) parts.push(`${formatBytes(p.speed)}/s`);
  return parts.join(' · ');
}

// One install's client-side state: the live progress line, the last
// failure the frames reported, and whether the coming failure is the
// owner's own cancel.
const freshKind = () => ({ progress: null, installError: '', cancelled: false });
const freshSnapshot = () => ({ status: 'idle', data: null, error: '', kinds: { stt: freshKind(), tts: freshKind() } });
const freshProbe = () => ({ phase: '', fetched: 0, at: 0, speedEma: 0 });

let snap = freshSnapshot();
const listeners = new Set();
const probes = { stt: freshProbe(), tts: freshProbe() };
const set = (patch) => { snap = { ...snap, ...patch }; for (const fn of listeners) fn(snap); };
// patchKind writes one kind's install state without touching the other.
const patchKind = (kind, patch) => set({ kinds: { ...snap.kinds, [kind]: { ...snap.kinds[kind], ...patch } } });

export const offlineSnapshot = () => snap;
// resetOffline returns the module to its first-load state; tests call it
// between cases because the snapshot outlives a single render.
export function resetOffline() {
  snap = freshSnapshot();
  probes.stt = freshProbe();
  probes.tts = freshProbe();
  for (const fn of listeners) fn(snap);
}
export function subscribeOffline(fn) {
  listeners.add(fn);
  fn(snap);
  return () => listeners.delete(fn);
}

// loadOffline refreshes the status document. A failure keeps the last good
// snapshot; only a first load with nothing shows the error.
export async function loadOffline() {
  try {
    const data = await api.offlineStatus();
    set({ status: 'ready', data, error: '' });
  } catch (e) {
    set(snap.data ? {} : { status: 'error', error: errorText(e) });
  }
}

// installSTT starts the engine+model install for one catalog id; progress
// arrives as offline.install frames. A refusal (400 unknown model, 409
// already running) throws for the caller to show.
export async function installSTT(model) {
  patchKind('stt', { installError: '', cancelled: false, progress: { phase: 'engine', fetched: 0, total: 0, message: '', speed: 0 } });
  await api.offlineSTTInstall(model);
  await loadOffline();
}

// installTTS starts the piper engine and voice install; consent is the
// licence acceptance the server demands for a licensed voice. Progress
// arrives as offline.install frames of kind "tts".
export async function installTTS(voice, consent) {
  patchKind('tts', { installError: '', cancelled: false, progress: { phase: 'engine', fetched: 0, total: 0, message: '', speed: 0 } });
  await api.offlineTTSInstall(voice, consent);
  await loadOffline();
}

// cancelSTT flags the coming failed frame as owner-cancelled so the tile
// does not report it as an install failure.
export async function cancelSTT() {
  patchKind('stt', { cancelled: true });
  try { await api.offlineSTTCancel(); } finally { await loadOffline(); }
}

// cancelTTS is cancelSTT for the voice install.
export async function cancelTTS() {
  patchKind('tts', { cancelled: true });
  try { await api.offlineTTSCancel(); } finally { await loadOffline(); }
}

// removeSTT deletes the engine and every STT model, then re-reads status.
export async function removeSTT() {
  await api.offlineSTTRemove();
  patchKind('stt', { progress: null, installError: '' });
  await loadOffline();
}

// removeTTS deletes the piper engine and every voice, then re-reads status.
export async function removeTTS() {
  await api.offlineTTSRemove();
  patchKind('tts', { progress: null, installError: '' });
  await loadOffline();
}

// offlineInstallFrame consumes one offline.install payload. chat.js calls
// it for every socket frame of that type; the kind picks which tile's
// install state moves — a frame without a kind is the original stt one.
export function offlineInstallFrame(payload = {}) {
  if (payload.kind && payload.kind !== 'stt' && payload.kind !== 'tts') return;
  const kind = payload.kind === 'tts' ? 'tts' : 'stt';
  const phase = payload.phase || '';
  if (phase === 'done') {
    patchKind(kind, { progress: null, installError: '', cancelled: false });
    void loadOffline();
    return;
  }
  if (phase === 'failed') {
    const cancelled = snap.kinds[kind].cancelled;
    patchKind(kind, {
      progress: null,
      cancelled: false,
      installError: cancelled ? '' : (payload.error || payload.message || 'Install failed'),
    });
    void loadOffline();
    return;
  }
  const fetched = Number(payload.bytesFetched) || 0;
  const speed = observeInstallSpeed(probes[kind], phase, fetched, now());
  patchKind(kind, {
    progress: {
      phase,
      fetched,
      total: Number(payload.bytesTotal) || 0,
      message: payload.message || '',
      speed,
    },
  });
}
