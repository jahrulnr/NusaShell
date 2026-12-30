// Settings → Computer use: the Optimus install tile — not installed /
// installing with the computer.install progress / installed / update /
// failed — and, once installed, the controls a thread's computer use
// obeys: the master switch, the runtime's start state, pace, and the
// pointer ring. Every string is the ticket's; the client renders what
// GET /api/computer, the computer.install frames, and the settings
// leaves say, never a guessed state.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { toast, askConfirm } from '../lib/store.js';
import {
  computerSnapshot, subscribeComputer, loadComputer, installComputer,
  removeComputer, requestPermissions, installStatusText, installPercent,
} from '../lib/computer.js';
import { Icon } from './icons.js';
import { Button, Dialog, ErrorBlock, ExternalLink, PageHeader, Select, Spinner, Toggle } from './ui.js';

// PACE_OPTIONS are the two speeds Optimus understands; the server
// normalizes anything else back to natural.
const PACE_OPTIONS = [
  { value: 'natural', text: 'Natural' },
  { value: 'fast', text: 'Fast' },
];

// START_POLL_MS × START_POLLS is the two minutes the Starting… state
// waits for the runtime to connect before it offers Check again.
const START_POLL_MS = 5000;
const START_POLLS = 24;

function Header() {
  return html`<${PageHeader} title="Computer use" desc="Lets a thread see this computer's screen and use the mouse and keyboard through Optimus. Moving your mouse stops it." />`;
}

export function Computer() {
  const [snap, setSnap] = useState(computerSnapshot());
  const [busy, setBusy] = useState(''); // 'install' | 'remove' | 'permissions' | 'enabled' | 'pace' | 'overlay'
  // reqDialog is the requirements dialog a 412 install refusal opens:
  // the server's requirement, the still-missing note a repeat refusal
  // adds, the last recheck's error, and the control to focus back to.
  const [reqDialog, setReqDialog] = useState(null);
  useEffect(() => subscribeComputer(setSnap), []);
  useEffect(() => { void loadComputer(); }, []);

  const data = snap.data;
  if (snap.status === 'error' && !data) {
    return html`<div><${Header} /><${ErrorBlock} title="Could not load computer use" message=${snap.error} onRetry=${loadComputer} /></div>`;
  }
  if (!data) {
    return html`<div><${Header} />
      <section class="rounded-xl border border-line bg-panel px-4 py-3.5" aria-busy="true">
        <div class="skeleton h-5 w-44 rounded"></div>
        <div class="skeleton h-3.5 w-64 rounded mt-2"></div>
      </section></div>`;
  }

  const installedVersion = data.installedVersion || '';
  const installing = !!data.installing || !!snap.install;
  // The controls belong to a version already on disk: a fresh install
  // has none until the rename lands, while an update keeps the old one
  // for the whole download — only a version different from the pinned
  // one counts as "earlier".
  const controlsVisible = !!installedVersion && (!installing || installedVersion !== data.pinnedVersion);
  const installPct = installPercent(snap.install);
  const installError = snap.installError;
  // A POST /install still in flight reads as a check, never as download
  // progress: real frames win the moment one arrives.
  const checking = !!snap.checking && !installing;
  // Order matters, as in the offline tiles: an unsupported platform
  // outranks everything, a running install outranks the last failure,
  // and a reported failure outranks the disk state until the next try.
  const state = !data.supported ? 'unsupported'
    : installing ? 'installing'
    : installError ? 'failed'
    : !installedVersion ? 'missing'
    : data.updateAvailable ? 'update' : 'installed';

  const detail = state === 'unsupported' ? `Not available on ${data.platform}.`
    : state === 'installing' ? installStatusText(snap.install) || 'Installing…'
    : checking ? 'Checking requirements…'
    : state === 'failed' ? `Install failed: ${installError}`
    : state === 'update' ? `Version ${installedVersion} installed — ${data.pinnedVersion} available`
    : state === 'installed' ? `Installed — version ${installedVersion}`
    : 'Not installed';

  const act = async (key, fn) => {
    setBusy(key);
    try { return await fn(); }
    catch (e) { toast(errorText(e), 'error'); await loadComputer(); }
    finally { setBusy(''); }
  };
  // install keeps the clicked control as the dialog's focus return: the
  // check runs while that control is disabled, so the dialog's own
  // restore has nowhere to land and closeRequirements hands it back.
  const install = async (e) => {
    const invoker = e?.currentTarget;
    const req = await act('install', installComputer);
    if (req) setReqDialog({ ...req, stillMissing: false, error: '', checking: false, invoker });
  };
  const closeRequirements = () => {
    const invoker = reqDialog?.invoker;
    setReqDialog(null);
    if (invoker?.isConnected) setTimeout(() => invoker.focus(), 0);
  };
  // recheck is the dialog's Check again: a repeat 412 keeps the same
  // dialog and announces the requirement is still missing; a 202 closes
  // it and the real frames/status take over; any other failure stays in
  // the dialog beside the guide it belongs to.
  const recheck = async () => {
    setReqDialog((d) => (d ? { ...d, checking: true, error: '' } : d));
    try {
      const again = await installComputer();
      // A dismissal while the check was in flight wins: the refusal
      // updates the dialog only while it is still open.
      if (again) setReqDialog((d) => (d ? { ...again, stillMissing: true, error: '', checking: false, invoker: d.invoker } : d));
      else closeRequirements();
    } catch (e) {
      setReqDialog((d) => (d ? { ...d, checking: false, error: errorText(e) } : d));
    }
  };
  const remove = () => act('remove', async () => {
    const yes = await askConfirm({
      title: 'Remove Optimus?',
      body: 'Threads lose computer use until you install it again.',
      confirm: 'Remove',
      danger: true,
    });
    if (yes) await removeComputer();
  });
  const permissions = () => act('permissions', requestPermissions);
  // save writes one settings leaf, then re-reads the status so the
  // controls show what the server now holds — never a guessed value.
  const save = (key, value) => act(key.split('.').pop(), async () => {
    await api.setSetting(key, value);
    await loadComputer();
  });

  return html`<div>
    <${Header} />
    <div class="flex flex-col gap-3">
      <section class="rounded-xl border border-line bg-panel px-4 py-3.5 flex flex-col gap-3">
        <div class="flex items-start gap-3">
          <span class="mt-0.5 size-8 shrink-0 rounded-lg bg-raised flex items-center justify-center text-muted"><${Icon} name="fit" size=${16} /></span>
          <div class="flex-1 min-w-0">
            <div class="flex items-center gap-2 flex-wrap">
              <span class="font-medium">Optimus</span>
              ${state === 'installing' && html`<${Spinner} size=${12} />`}
            </div>
            <p class="text-muted text-sm mt-0.5" role=${state === 'installing' || checking ? 'status' : undefined}>${detail}</p>
            ${state === 'installing' && html`
              <div class="mt-2 h-1.5 rounded-full bg-line overflow-hidden" role="progressbar" aria-valuemin="0" aria-valuemax="100" aria-valuenow=${installPct}>
                <div class="h-full bg-accent transition-all" style=${{ width: installPct + '%' }}></div>
              </div>`}
          </div>
          <div class="flex items-center gap-2 shrink-0">
            ${state === 'missing' && html`<${Button} kind="primary" busy=${busy === 'install'} disabled=${!!busy || checking} aria-label="Install Optimus" onClick=${install}>Install</${Button}>`}
            ${state === 'failed' && html`<${Button} kind="primary" busy=${busy === 'install'} disabled=${!!busy || checking} aria-label="Retry Optimus install" onClick=${install}>Retry</${Button}>`}
            ${state === 'installed' && html`<${Button} busy=${busy === 'remove'} disabled=${!!busy || checking} aria-label="Remove Optimus" onClick=${remove}>Remove</${Button}>`}
            ${state === 'update' && html`
              <${Button} kind="primary" busy=${busy === 'install'} disabled=${!!busy || checking} aria-label="Update Optimus" onClick=${install}>Update</${Button}>
              <${Button} busy=${busy === 'remove'} disabled=${!!busy || checking} aria-label="Remove Optimus" onClick=${remove}>Remove</${Button}>`}
          </div>
        </div>
        <p class="text-xs text-faint sm:pl-11">Optimus by Cosmic Stack · <${ExternalLink} href=${data.licence?.url} class="text-accent hover:underline">${data.licence?.name} licence</${ExternalLink}></p>
      </section>
      ${controlsVisible ? html`<section class="rounded-xl border border-line bg-panel px-4 py-3.5 flex flex-col gap-3">
        <div class="flex items-center gap-3">
          <div class="flex-1 min-w-0">
            <div class="text-sm font-medium">Control this computer</div>
            <div class="text-xs text-muted mt-0.5">Threads can see the screen and use the mouse and keyboard.</div>
          </div>
          ${busy === 'enabled' ? html`<${Spinner} size=${14} />`
            : html`<${Toggle} label="Control this computer" checked=${!!data.enabled} disabled=${!!busy}
              onChange=${(on) => save('computer.enabled', on)} />`}
        </div>
        ${data.enabled && html`<${RuntimeStatus} data=${data} busy=${busy} onPermissions=${permissions} />`}
        <label class="flex flex-col gap-1">
          <span class="text-xs text-muted">Pace</span>
          <${Select} label="Pace" dense value=${data.pace === 'fast' ? 'fast' : 'natural'} disabled=${!!busy}
            options=${PACE_OPTIONS} onChange=${(v) => save('computer.pace', v)} />
        </label>
        <div class="flex items-center gap-3">
          <div class="flex-1 min-w-0">
            <div class="text-sm font-medium">Pointer ring</div>
            <div class="text-xs text-muted mt-0.5">Shows a ring around the pointer while a thread drives it.</div>
          </div>
          ${busy === 'overlay' ? html`<${Spinner} size=${14} />`
            : html`<${Toggle} label="Pointer ring" checked=${!!data.overlay} disabled=${!!busy}
              onChange=${(on) => save('computer.overlay', on)} />`}
        </div>
      </section>` : null}
    </div>
    ${reqDialog && html`<${Dialog} open=${true} onClose=${closeRequirements} title="Optimus installation requirements"
      footer=${html`<${Button} kind="ghost" onClick=${closeRequirements}>Cancel</${Button}>
        <${Button} kind="primary" busy=${reqDialog.checking} onClick=${recheck}>${reqDialog.checking ? 'Checking…' : 'Check again'}</${Button}>`}>
      <div class="flex flex-col gap-3">
        <div>
          <div class="font-medium">${reqDialog.name}</div>
          <p class="text-sm text-muted mt-1">${reqDialog.guidance}</p>
        </div>
        ${reqDialog.stillMissing && html`<p class="text-sm text-muted" role="status">Requirement still missing.</p>`}
        ${reqDialog.error && html`<p class="text-sm text-bad" role="alert">${reqDialog.error}</p>`}
        ${reqDialog.url && html`<div><${ExternalLink} href=${reqDialog.url} class="text-accent hover:underline">Open official installer or guide</${ExternalLink}></div>`}
      </div>
    </${Dialog}>`}
  </div>`;
}

// RuntimeStatus is the enabled state's one line: the runtime's start
// error, the readiness text once connected (with the macOS permissions
// request beside it), or Starting… while the first connect is still in
// flight — the status is polled every 5 s and given up on after two
// minutes, when Check again restarts the wait.
function RuntimeStatus({ data, busy, onPermissions }) {
  const [polls, setPolls] = useState(0);
  const rt = data.runtime || {};
  const connected = !!rt.connected;
  const starting = !connected && !rt.error;
  const timedOut = starting && polls >= START_POLLS;

  useEffect(() => { if (!starting) setPolls(0); }, [starting]);
  useEffect(() => {
    if (!starting || timedOut) return undefined;
    const t = setInterval(() => { setPolls((n) => n + 1); void loadComputer(); }, START_POLL_MS);
    return () => clearInterval(t);
  }, [starting, timedOut]);

  if (rt.error) return html`<p class="text-xs text-bad">Could not start: ${rt.error}</p>`;
  if (connected) {
    // ready:false is the screen probe's verdict — the server is up but
    // has no desktop session, so the owner gets the reason and a way to
    // re-ask rather than the usual muted readiness line.
    const unreachable = data.readiness?.ready === false;
    return html`<div class="flex items-center gap-2 flex-wrap">
      ${unreachable
        ? html`<p class="text-xs text-bad min-w-0 flex-1">This computer's screen is not reachable: ${data.readiness?.text || ''}</p>
          <${Button} kind="ghost" onClick=${() => void loadComputer()}>Check again</${Button}>`
        : html`<p class="text-xs text-muted min-w-0 flex-1">${data.readiness?.text || ''}</p>`}
      ${String(data.platform || '').startsWith('darwin') && html`
        <${Button} kind="ghost" busy=${busy === 'permissions'} disabled=${!!busy} onClick=${onPermissions}>Request permissions</${Button}>`}
    </div>`;
  }
  if (timedOut) {
    return html`<div class="flex items-center gap-2 flex-wrap">
      <p class="text-xs text-bad">Optimus did not start within 2 minutes.</p>
      <${Button} kind="ghost" onClick=${() => { setPolls(0); void loadComputer(); }}>Check again</${Button}>
    </div>`;
  }
  return html`<p class="text-xs text-muted flex items-center gap-1.5"><${Spinner} size=${12} /> Starting…</p>`;
}
