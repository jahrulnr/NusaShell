// Computer use install state: the GET /api/computer snapshot, the
// in-flight install's progress (computer.install socket frames), and the
// last failure. The settings page subscribes; chat.js feeds frames in,
// so the page moves whether or not it is open.
import { api, errorText } from './api.js';
import { formatBytes } from './offline.js';

const freshSnapshot = () => ({ status: 'idle', data: null, error: '', install: null, installError: '', checking: false });

let snap = freshSnapshot();
const listeners = new Set();
const set = (patch) => { snap = { ...snap, ...patch }; for (const fn of listeners) fn(snap); };

export const computerSnapshot = () => snap;
// resetComputer returns the module to its first-load state; tests call it
// between cases because the snapshot outlives a single render.
export function resetComputer() {
  snap = freshSnapshot();
  for (const fn of listeners) fn(snap);
}
export function subscribeComputer(fn) {
  listeners.add(fn);
  fn(snap);
  return () => listeners.delete(fn);
}

// loadComputer refreshes the status document. A failure keeps the last
// good snapshot; only a first load with nothing shows the error.
export async function loadComputer() {
  try {
    const data = await api.computerStatus();
    set({ status: 'ready', data, error: '' });
  } catch (e) {
    set(snap.data ? {} : { status: 'error', error: errorText(e) });
  }
}

// installPercent is the install tile's bar fill: real download progress
// when the total is known, 100 through verify and extract, and an
// honest 5% floor before the first frame or when no total arrives.
export function installPercent(install) {
  if (!install) return 5;
  if (install.phase === 'verify' || install.phase === 'extract') return 100;
  if (install.phase === 'download' && install.total > 0) {
    return Math.min(100, Math.round((install.fetched / install.total) * 100));
  }
  return 5;
}

// installStatusText is the install tile's status line for the live
// progress the computer.install frames last reported. Bytes the frame
// does not carry are simply absent.
export function installStatusText(install) {
  if (!install) return '';
  if (install.phase === 'verify') return 'Checking the download…';
  if (install.phase === 'extract') return 'Unpacking…';
  if (install.phase !== 'download') return install.message || 'Installing…';
  const fetched = formatBytes(install.fetched) || '0 B';
  const total = formatBytes(install.total);
  if (!total && install.fetched <= 0) return 'Downloading…';
  const line = total ? `Downloading… ${fetched} of ${total}` : `Downloading… ${fetched}`;
  return total ? `${line} · ${installPercent(install)}%` : line;
}

// installRequirement reads the 412 the install route answers when the
// host lacks a prerequisite Optimus needs: the problem's requirement is
// the blocker the requirements dialog shows. A 412 without a usable
// requirement is not that contract and stays an ordinary failure.
function installRequirement(e) {
  const req = e?.data?.requirement;
  if (e?.status !== 412 || e?.code !== 'computer_install_requirements') return null;
  if (!req || typeof req.name !== 'string' || typeof req.guidance !== 'string') return null;
  return { name: req.name, guidance: req.guidance, url: typeof req.url === 'string' ? req.url : '' };
}

// installComputer posts the install and resolves to the requirement the
// server refused on — a 412 computer_install_requirements — or null once
// the 202 is in and the status re-read. Any other failure lands as the
// tile's failure and rethrows for the caller's toast. While the POST is
// in flight `checking` paints "Checking requirements…" on the tile;
// progress itself only ever comes from the computer.install frames —
// the client never invents download numbers.
export async function installComputer() {
  set({ checking: true, installError: '' });
  let requirement = null;
  try {
    await api.computerInstall();
  } catch (e) {
    requirement = installRequirement(e);
    if (!requirement) {
      set({ checking: false, installError: errorText(e) });
      throw e;
    }
  }
  if (requirement) {
    set({ checking: false });
    return requirement;
  }
  await loadComputer();
  set({ checking: false });
  return null;
}

// removeComputer deletes the install and turns computer.enabled off,
// then re-reads the status. A running install is the server's 409.
export async function removeComputer() {
  await api.computerRemove();
  set({ install: null, installError: '' });
  await loadComputer();
}

// requestPermissions asks Optimus to request the OS permissions the
// desktop needs; the readiness answer replaces the status line's text.
export async function requestPermissions() {
  const readiness = await api.computerPermissions();
  if (snap.data) set({ data: { ...snap.data, readiness } });
  return readiness;
}

// computerInstallFrame consumes one computer.install payload. chat.js
// calls it for every socket frame of that type; done and failed re-read
// the status — the installed version is never computed here.
export function computerInstallFrame(payload = {}) {
  const phase = payload.phase || '';
  if (phase === 'done') {
    set({ install: null, installError: '' });
    void loadComputer();
    return;
  }
  if (phase === 'failed') {
    set({ install: null, installError: payload.error || payload.message || 'Install failed' });
    void loadComputer();
    return;
  }
  set({
    install: {
      phase,
      fetched: Number(payload.bytesFetched) || 0,
      total: Number(payload.bytesTotal) || 0,
      message: payload.message || '',
    },
  });
}
