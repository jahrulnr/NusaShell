// Settings → Models → Audio: the offline speech tiles. The speech-to-text
// card holds the install state (Not installed / Installing… / Installed /
// Install failed / Not available), the progress line its offline.install
// frames feed, the catalog rows with their per-model Install, and the
// language hint under it. The text-to-speech card beside it holds the
// piper voice installs with their per-voice Install and the licence
// consent step. An engine the server found but could not start reads as
// that, with the server's reason, and offers Reinstall. Which installed model or voice the offline source runs
// is picked in the role selects above, never here. Every string is the
// ticket's; the client renders what GET /api/media/offline and the
// socket say, never a guessed state.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { toast, askConfirm } from '../lib/store.js';
import {
  offlineSnapshot, subscribeOffline, loadOffline, installSTT, cancelSTT, removeSTT,
  installTTS, cancelTTS, removeTTS,
  installProgressText, formatBytes,
} from '../lib/offline.js';
import { useFreshness } from '../lib/freshness.js';
import { Icon } from './icons.js';
import { Button, Dialog, ErrorBlock, ExternalLink, Select, Spinner } from './ui.js';

// LANGUAGE_OPTIONS are the whisper language hints the field offers; "auto"
// is the config default and detects per clip.
const LANGUAGE_OPTIONS = [
  { value: 'auto', text: 'Auto' },
  { value: 'id', text: 'Indonesian' },
  { value: 'en', text: 'English' },
];

// reasonClause is the server's reason without its own trailing full stop, so
// the sentence around it adds exactly one.
const reasonClause = (reason) => String(reason || '').replace(/\.+$/, '');

// sttState is the tile's one word for where the install stands. Order
// matters: a running install outranks the last failure, a reported failure
// outranks the disk state until the next attempt, and an engine that cannot
// start outranks the files beside it. Without a one-click engine for this
// platform the tile is unavailable unless the owner's own engine works; then
// only models are left to install.
function sttState(stt, installError) {
  if (stt.installing) return 'installing';
  if (installError) return 'failed';
  if (stt.ready) return 'ready';
  if (stt.engineReason) return 'broken';
  if (!stt.supported) return stt.engineUsable ? 'model' : 'unavailable';
  if (stt.engineInstalled || stt.models.some((m) => m.installed)) return 'installed';
  return 'missing';
}

const DETAIL = {
  missing: 'Not installed',
  installing: 'Installing…',
  installed: 'Installed',
  ready: 'Installed',
  unavailable: 'Not available on this system.',
};

export function OfflineSpeech({ onSaved }) {
  const [snap, setSnap] = useState(offlineSnapshot());
  const [busy, setBusy] = useState(''); // 'install' | 'cancel' | 'remove' | 'save' | a model id
  // hold keeps the language select's own in-flight value on screen so a
  // notice re-read of the pre-write status cannot flip it back.
  const [hold, setHold] = useState(undefined);
  useEffect(() => subscribeOffline(setSnap), []);
  useEffect(() => { void loadOffline(); }, []);
  // The status derives from the media.* settings leaves; a change made
  // elsewhere re-reads it — loadOffline already keeps the last good
  // snapshot on a failure.
  useFreshness(['setting'], () => { void loadOffline(); });

  const stt = snap.data?.stt;
  if (snap.status === 'error' && !stt) {
    return html`<${ErrorBlock} title="Offline speech" message=${snap.error} onRetry=${loadOffline} />`;
  }
  if (!stt) {
    return html`<section class="rounded-xl border border-line bg-panel px-4 py-3.5" aria-busy="true">
      <div class="skeleton h-5 w-44 rounded"></div>
      <div class="skeleton h-3.5 w-64 rounded mt-2"></div>
    </section>`;
  }

  const state = sttState(stt, snap.kinds.stt.installError);
  const progressText = installProgressText(snap.kinds.stt.progress);
  const canInstall = stt.supported || stt.engineUsable;
  const detail = state === 'failed' ? `Install failed: ${reasonClause(snap.kinds.stt.installError)}.`
    : state === 'broken' ? `The speech engine at ${stt.enginePath} cannot run: ${reasonClause(stt.engineReason)}.`
    : state === 'model' ? `Using the speech engine at ${stt.enginePath}. Install a model to finish.`
    : DETAIL[state];

  const act = async (key, fn) => {
    setBusy(key);
    try { await fn(); } catch (e) { toast(errorText(e), 'error'); await loadOffline(); }
    setBusy('');
  };
  const install = () => act('install', () => installSTT(stt.selectedModel));
  const installModel = (id) => act(id, () => installSTT(id));
  const cancel = () => act('cancel', cancelSTT);
  const remove = () => act('remove', async () => {
    const yes = await askConfirm({
      title: 'Remove offline speech-to-text?',
      body: 'Downloaded models will be deleted.',
      confirm: 'Remove',
      danger: true,
    });
    if (yes) await removeSTT();
  });

  // save writes one settings leaf and hands the answered document to the
  // page, the same path the role pickers take.
  const save = async (key, value) => {
    setBusy('save');
    setHold(value);
    try {
      onSaved(await api.setSetting(key, value));
      await loadOffline();
    } catch (e) { toast(errorText(e), 'error'); }
    setHold(undefined);
    setBusy('');
  };

  return html`<section class="rounded-xl border border-line bg-panel px-4 py-3.5 flex flex-col gap-3">
    <div class="flex items-start gap-3">
      <span class="mt-0.5 size-8 shrink-0 rounded-lg bg-raised flex items-center justify-center text-muted"><${Icon} name="mic" size=${16} /></span>
      <div class="flex-1 min-w-0">
        <div class="flex items-center gap-2 flex-wrap">
          <span class="font-medium">Offline speech-to-text</span>
          ${busy === 'install' && html`<${Spinner} size=${12} />`}
        </div>
        <p class="text-muted text-sm mt-0.5">${detail}</p>
      </div>
      <div class="flex items-center gap-2 shrink-0">
        ${(state === 'missing' || state === 'model') && html`<${Button} kind="primary" disabled=${!!busy} aria-label="Install offline speech-to-text" onClick=${install}>Install</${Button}>`}
        ${state === 'broken' && stt.supported && html`<${Button} kind="primary" disabled=${!!busy} aria-label="Reinstall offline speech-to-text" onClick=${install}>Reinstall</${Button}>`}
        ${state === 'installing' && html`
          <${Button} disabled aria-label="Install offline speech-to-text">Install</${Button}>
          <${Button} kind="ghost" disabled=${busy === 'cancel'} aria-label="Cancel offline speech-to-text install" onClick=${cancel}>Cancel</${Button}>`}
        ${state === 'failed' && html`<${Button} kind="primary" disabled=${!!busy} aria-label="Retry offline speech-to-text install" onClick=${install}>Retry</${Button}>`}
        ${(state === 'installed' || state === 'ready' || (state === 'broken' && stt.engineInstalled)) && html`
          <${Button} disabled=${!!busy} aria-label="Remove offline speech-to-text" onClick=${remove}>Remove</${Button}>`}
      </div>
    </div>
    ${state === 'installing' && progressText && html`<p role="status" title=${progressText}
      class="text-xs text-muted truncate sm:pl-11">${progressText}</p>`}
    <div class="flex flex-col gap-3 sm:pl-11">
      <div class="flex flex-col gap-1.5">
        <span class="text-xs text-muted">Offline STT model</span>
        ${stt.models.some((m) => m.installed) && html`<p class="text-xs text-faint -mt-1">Choose an installed model in Speech to text above.</p>`}
        <div class="flex flex-col gap-1">
          ${stt.models.map((m) => html`<div key=${m.id} class="flex items-center gap-2 rounded-lg px-2 py-1.5">
            <span class="flex-1 min-w-0 flex items-baseline gap-2">
              <span class="text-sm">${m.label}</span>
              <span class="text-xs text-faint shrink-0">${formatBytes(m.sizeBytes)}</span>
            </span>
            ${m.installed
              ? html`<span class="text-xs text-faint shrink-0">Installed</span>`
              : canInstall && html`<${Button} kind="ghost" disabled=${!!busy}
                aria-label=${`Install ${m.label}`}
                onClick=${() => installModel(m.id)}>Install</${Button}>`}
          </div>`)}
        </div>
      </div>
      <label class="flex flex-col gap-1">
        <span class="text-xs text-muted">Offline STT language</span>
        <span class="text-xs text-faint -mt-1">Language hint for offline transcription.</span>
        <${Select} label="Offline STT language" dense value=${hold ?? (stt.language || 'auto')} options=${LANGUAGE_OPTIONS}
          onChange=${(v) => save('media.stt_offline_language', v)} />
      </label>
    </div>
  </section>`;
}

// PYTHON_MISSING is the voice tile's one fixed sentence for a host with
// no supported interpreter; the server alone decides what counts.
const PYTHON_MISSING = 'Offline voice needs Python 3.11 to 3.13, which was not found. Install one and try again.';

// ttsState is the voice tile's one word for where the install stands —
// the same precedence idea as sttState: platform, a running install, the
// last failure, ready, an engine that cannot start, the host's Python, then
// what is on disk. A working voice needs no Python on the host's PATH to
// stay ready, and one that is installed but not picked is still installed.
function ttsState(tts, installError) {
  if (!tts.supported) return 'unavailable';
  if (tts.installing) return 'installing';
  if (installError) return 'failed';
  if (tts.ready) return 'ready';
  if (tts.engineReason) return 'broken';
  if (!tts.pythonFound) return 'python';
  if (tts.engineUsable && (tts.voices || []).some((v) => v.installed)) return 'installed';
  return 'missing';
}

// OfflineVoice is the text-to-speech tile: the piper engine and voice
// installs — the header button takes the configured voice, each catalog
// row its own — the licence consent step a licensed voice asks for
// before anything is sent.
export function OfflineVoice() {
  const [snap, setSnap] = useState(offlineSnapshot());
  const [busy, setBusy] = useState('');         // 'install' | 'cancel' | 'remove'
  const [consent, setConsent] = useState(null); // the licensed voice awaiting acceptance
  const [actionError, setActionError] = useState('');
  useEffect(() => subscribeOffline(setSnap), []);
  useEffect(() => { void loadOffline(); }, []);

  const tts = snap.data?.tts;
  if (!tts) return null; // the speech-to-text tile owns the load error

  const state = ttsState(tts, snap.kinds.tts.installError);
  const progressText = installProgressText(snap.kinds.tts.progress);
  const voices = tts.voices || [];
  // The header install takes the configured voice, then the first
  // catalog entry; a selection the catalog no longer holds falls back
  // the same.
  const voiceId = voices.some((v) => v.id === tts.selectedVoice) ? tts.selectedVoice
    : voices[0]?.id;
  const voice = voices.find((v) => v.id === voiceId);

  const detail = state === 'failed' ? `Install failed: ${reasonClause(snap.kinds.tts.installError)}.`
    : state === 'broken' ? `The installed voice engine cannot run: ${reasonClause(tts.engineReason)}.`
    : state === 'python' ? PYTHON_MISSING
    : DETAIL[state];

  const act = async (key, fn) => {
    setBusy(key);
    setActionError('');
    try { await fn(); } catch (e) { setActionError(errorText(e)); await loadOffline(); }
    setBusy('');
  };
  // installVoice opens the consent step for a licensed voice and sends
  // nothing; an unlicensed one posts straight away with consent false.
  const installVoice = (v) => {
    if (v?.licence) { setConsent(v); return; }
    void act('install', () => installTTS(v.id, false));
  };
  const install = () => installVoice(voice);
  const acceptConsent = () => {
    const v = consent;
    setConsent(null);
    if (v) void act('install', () => installTTS(v.id, true));
  };
  const cancel = () => act('cancel', cancelTTS);
  const remove = () => act('remove', async () => {
    const yes = await askConfirm({
      title: 'Remove offline text-to-speech?',
      body: 'Downloaded voices will be deleted.',
      confirm: 'Remove',
      danger: true,
    });
    if (yes) await removeTTS();
  });

  return html`<section class="rounded-xl border border-line bg-panel px-4 py-3.5 flex flex-col gap-3">
    <div class="flex items-start gap-3">
      <span class="mt-0.5 size-8 shrink-0 rounded-lg bg-raised flex items-center justify-center text-muted"><${Icon} name="volume" size=${16} /></span>
      <div class="flex-1 min-w-0">
        <div class="flex items-center gap-2 flex-wrap">
          <span class="font-medium">Offline text-to-speech</span>
          ${busy === 'install' && html`<${Spinner} size=${12} />`}
        </div>
        <p class="text-muted text-sm mt-0.5">${detail}</p>
      </div>
      <div class="flex items-center gap-2 shrink-0">
        ${state === 'missing' && html`<${Button} kind="primary" disabled=${!!busy || !voiceId} aria-label="Install offline text-to-speech" onClick=${install}>Install</${Button}>`}
        ${state === 'python' && html`<${Button} disabled aria-label="Install offline text-to-speech">Install</${Button}>`}
        ${state === 'installing' && html`
          <${Button} disabled aria-label="Install offline text-to-speech">Install</${Button}>
          <${Button} kind="ghost" disabled=${busy === 'cancel'} aria-label="Cancel offline text-to-speech install" onClick=${cancel}>Cancel</${Button}>`}
        ${state === 'failed' && html`<${Button} kind="primary" disabled=${!!busy || !voiceId} aria-label="Retry offline text-to-speech install" onClick=${install}>Retry</${Button}>`}
        ${state === 'broken' && html`<${Button} kind="primary" disabled=${!!busy || !voiceId} aria-label="Reinstall offline text-to-speech" onClick=${install}>Reinstall</${Button}>`}
        ${(state === 'ready' || state === 'installed' || state === 'broken') && html`<${Button} disabled=${!!busy} aria-label="Remove offline text-to-speech" onClick=${remove}>Remove</${Button}>`}
      </div>
    </div>
    ${state === 'installing' && progressText && html`<p role="status" title=${progressText}
      class="text-xs text-muted truncate sm:pl-11">${progressText}</p>`}
    ${actionError && html`<p role="alert" class="text-xs text-bad sm:pl-11">${actionError}</p>`}
    <div class="flex flex-col gap-3 sm:pl-11">
      <div class="flex flex-col gap-1.5">
        <span class="text-xs text-muted">Offline voice</span>
        <div class="flex flex-col gap-1">
          ${voices.map((v) => html`<div key=${v.id} class="flex items-center gap-2 rounded-lg px-2 py-1.5">
            <span class="flex-1 min-w-0 flex items-baseline gap-2">
              <span class="text-sm">${v.label}</span>
              <span class="text-xs text-faint shrink-0">${formatBytes(v.sizeBytes)}</span>
            </span>
            ${v.installed
              ? html`<span class="text-xs text-faint shrink-0">Installed</span>`
              : html`<${Button} kind="ghost" disabled=${!!busy}
                aria-label=${`Install ${v.label}`}
                onClick=${() => installVoice(v)}>Install</${Button}>`}
          </div>`)}
        </div>
      </div>
    </div>
    ${consent && html`<${Dialog} open=${true} backdrop=${true} onClose=${() => setConsent(null)}
      title="Install a voice with a non-commercial licence?"
      footer=${html`<${Button} kind="ghost" onClick=${() => setConsent(null)}>Cancel</${Button}>
        <${Button} kind="primary" onClick=${acceptConsent}>Accept and install</${Button}>`}>
      <div class="flex flex-col gap-3">
        <p class="text-muted text-sm">This voice's training data is licensed ${consent.licence.name}. You may use it for personal, non-commercial use only. Read the full licence before you install.</p>
        <p><${ExternalLink} href=${consent.licence.url} class="text-accent hover:underline">Read the licence</${ExternalLink}></p>
      </div>
    <//>`}
  </section>`;
}
