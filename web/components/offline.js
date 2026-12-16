// Settings → Models → Audio: the offline speech tiles. The speech-to-text
// card holds the install state (Not installed / Installing… / Installed /
// Ready / Install failed / Not available), the progress line its
// offline.install frames feed, and the two fields under it — which
// catalog model read_media's offline rung uses, and its language hint.
// The text-to-speech card beside it holds the piper voice install with
// its licence consent step. Every string is the ticket's; the client
// renders what GET /api/media/offline and the socket say, never a guessed
// state.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { toast, askConfirm } from '../lib/store.js';
import {
  offlineSnapshot, subscribeOffline, loadOffline, installSTT, cancelSTT, removeSTT,
  installTTS, cancelTTS, removeTTS,
  installProgressText, formatBytes,
} from '../lib/offline.js';
import { Icon } from './icons.js';
import { Button, Dialog, ErrorBlock, Select, Spinner, cx } from './ui.js';

// LANGUAGE_OPTIONS are the whisper language hints the field offers; "auto"
// is the config default and detects per clip.
const LANGUAGE_OPTIONS = [
  { value: 'auto', text: 'Auto' },
  { value: 'id', text: 'Indonesian' },
  { value: 'en', text: 'English' },
];

// sttState is the tile's one word for where the install stands. Order
// matters: an unsupported platform outranks everything, a running install
// outranks the last failure, and a reported failure outranks the disk
// state until the next attempt.
function sttState(stt, installError) {
  if (!stt.supported) return 'unavailable';
  if (stt.installing) return 'installing';
  if (installError) return 'failed';
  if (stt.ready) return 'ready';
  if (stt.engineInstalled || stt.models.some((m) => m.installed)) return 'installed';
  return 'missing';
}

const DETAIL = {
  missing: 'Not installed',
  installing: 'Installing…',
  installed: 'Installed',
  ready: 'Ready',
  unavailable: 'Not available on this system.',
};

export function OfflineSpeech({ onSaved }) {
  const [snap, setSnap] = useState(offlineSnapshot());
  const [busy, setBusy] = useState(''); // 'install' | 'cancel' | 'remove' | a model id
  useEffect(() => subscribeOffline(setSnap), []);
  useEffect(() => { void loadOffline(); }, []);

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
  const detail = state === 'failed' ? `Install failed: ${snap.kinds.stt.installError}.` : DETAIL[state];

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
    try {
      onSaved(await api.setSetting(key, value));
      await loadOffline();
    } catch (e) { toast(errorText(e), 'error'); }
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
        <p class="text-muted text-[13px] mt-0.5">${detail}</p>
      </div>
      <div class="flex items-center gap-2 shrink-0">
        ${state === 'missing' && html`<${Button} kind="primary" disabled=${!!busy} aria-label="Install offline speech-to-text" onClick=${install}>Install</${Button}>`}
        ${state === 'installing' && html`
          <${Button} disabled aria-label="Install offline speech-to-text">Install</${Button}>
          <${Button} kind="ghost" disabled=${busy === 'cancel'} aria-label="Cancel offline speech-to-text install" onClick=${cancel}>Cancel</${Button}>`}
        ${state === 'failed' && html`<${Button} kind="primary" disabled=${!!busy} aria-label="Retry offline speech-to-text install" onClick=${install}>Retry</${Button}>`}
        ${(state === 'installed' || state === 'ready') && html`
          <${Button} disabled=${!!busy} aria-label="Remove offline speech-to-text" onClick=${remove}>Remove</${Button}>`}
      </div>
    </div>
    ${state === 'installing' && progressText && html`<p role="status" title=${progressText}
      class="text-xs text-muted truncate sm:pl-11">${progressText}</p>`}
    <div class="flex flex-col gap-3 sm:pl-11">
      <div class="flex flex-col gap-1.5">
        <span class="text-xs text-muted">Offline STT model</span>
        <p class="text-xs text-faint -mt-1">Local Whisper model used for offline transcription.</p>
        <div role="radiogroup" aria-label="Offline STT model" class="flex flex-col gap-1">
          ${stt.models.map((m) => {
            const selected = m.id === stt.selectedModel;
            return html`<div key=${m.id} class="flex items-center gap-2 rounded-lg px-2 py-1.5 ${selected ? 'bg-raised' : ''}">
              <button type="button" role="radio" aria-checked=${selected}
                disabled=${!!busy || !m.installed}
                class=${cx('flex-1 min-w-0 text-left flex items-baseline gap-2 rounded-md px-1.5 py-1',
                  m.installed ? 'hover:bg-hover' : 'opacity-60')}
                onClick=${() => save('media.stt_offline_model', m.id)}>
                <span class="text-[13px] ${selected ? 'font-medium' : ''}">${m.label}</span>
                <span class="text-xs text-faint shrink-0">${formatBytes(m.sizeBytes)}</span>
              </button>
              ${!m.installed && html`<${Button} kind="ghost" disabled=${!!busy}
                aria-label=${`Install ${m.label}`}
                onClick=${() => installModel(m.id)}>Install</${Button}>`}
            </div>`;
          })}
        </div>
      </div>
      <label class="flex flex-col gap-1">
        <span class="text-xs text-muted">Offline STT language</span>
        <span class="text-xs text-faint -mt-1">Language hint for offline transcription.</span>
        <${Select} label="Offline STT language" dense value=${stt.language || 'auto'} options=${LANGUAGE_OPTIONS}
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
// last failure, the host's Python, then ready.
function ttsState(tts, installError) {
  if (!tts.supported) return 'unavailable';
  if (tts.installing) return 'installing';
  if (installError) return 'failed';
  if (!tts.pythonFound) return 'python';
  if (tts.ready) return 'ready';
  return 'missing';
}

// OfflineVoice is the text-to-speech tile: the piper engine and voice
// install, the voice picker the install applies to, and the licence
// consent step a licensed voice asks for before anything is sent.
export function OfflineVoice() {
  const [snap, setSnap] = useState(offlineSnapshot());
  const [busy, setBusy] = useState('');         // 'install' | 'cancel' | 'remove'
  const [chosen, setChosen] = useState('');     // voice id picked for install
  const [consent, setConsent] = useState(null); // the licensed voice awaiting acceptance
  const [actionError, setActionError] = useState('');
  useEffect(() => subscribeOffline(setSnap), []);
  useEffect(() => { void loadOffline(); }, []);

  const tts = snap.data?.tts;
  if (!tts) return null; // the speech-to-text tile owns the load error

  const state = ttsState(tts, snap.kinds.tts.installError);
  const progressText = installProgressText(snap.kinds.tts.progress);
  const voices = tts.voices || [];
  // The picked voice defaults to the server's selection, then the first
  // catalog entry; a pick the catalog no longer holds falls back the same.
  const voiceId = (chosen && voices.some((v) => v.id === chosen)) ? chosen
    : voices.some((v) => v.id === tts.selectedVoice) ? tts.selectedVoice
    : voices[0]?.id;
  const voice = voices.find((v) => v.id === voiceId);
  const selected = voices.find((v) => v.id === tts.selectedVoice);

  const detail = state === 'failed' ? `Install failed: ${snap.kinds.tts.installError}.`
    : state === 'python' ? PYTHON_MISSING
    : state === 'ready' && selected ? `${DETAIL.ready} — ${selected.label}`
    : DETAIL[state];

  const act = async (key, fn) => {
    setBusy(key);
    setActionError('');
    try { await fn(); } catch (e) { setActionError(errorText(e)); await loadOffline(); }
    setBusy('');
  };
  // install opens the consent step for a licensed voice and sends nothing;
  // an unlicensed one posts straight away with consent false.
  const install = () => {
    if (voice?.licence) { setConsent(voice); return; }
    void act('install', () => installTTS(voiceId, false));
  };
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
        <p class="text-muted text-[13px] mt-0.5">${detail}</p>
      </div>
      <div class="flex items-center gap-2 shrink-0">
        ${state === 'missing' && html`<${Button} kind="primary" disabled=${!!busy || !voiceId} aria-label="Install offline text-to-speech" onClick=${install}>Install</${Button}>`}
        ${state === 'python' && html`<${Button} disabled aria-label="Install offline text-to-speech">Install</${Button}>`}
        ${state === 'installing' && html`
          <${Button} disabled aria-label="Install offline text-to-speech">Install</${Button}>
          <${Button} kind="ghost" disabled=${busy === 'cancel'} aria-label="Cancel offline text-to-speech install" onClick=${cancel}>Cancel</${Button}>`}
        ${state === 'failed' && html`<${Button} kind="primary" disabled=${!!busy || !voiceId} aria-label="Retry offline text-to-speech install" onClick=${install}>Retry</${Button}>`}
        ${state === 'ready' && html`<${Button} disabled=${!!busy} aria-label="Remove offline text-to-speech" onClick=${remove}>Remove</${Button}>`}
      </div>
    </div>
    ${state === 'installing' && progressText && html`<p role="status" title=${progressText}
      class="text-xs text-muted truncate sm:pl-11">${progressText}</p>`}
    ${actionError && html`<p role="alert" class="text-xs text-bad sm:pl-11">${actionError}</p>`}
    <div class="flex flex-col gap-3 sm:pl-11">
      <div class="flex flex-col gap-1.5">
        <span class="text-xs text-muted">Offline voice</span>
        <div role="radiogroup" aria-label="Offline voice" class="flex flex-col gap-1">
          ${voices.map((v) => {
            const picked = v.id === voiceId;
            return html`<div key=${v.id} class="flex items-center gap-2 rounded-lg px-2 py-1.5 ${picked ? 'bg-raised' : ''}">
              <button type="button" role="radio" aria-checked=${picked}
                class=${cx('flex-1 min-w-0 text-left flex items-baseline gap-2 rounded-md px-1.5 py-1',
                  'hover:bg-hover')}
                onClick=${() => setChosen(v.id)}>
                <span class="text-[13px] ${picked ? 'font-medium' : ''}">${v.label}</span>
                <span class="text-xs text-faint shrink-0">${formatBytes(v.sizeBytes)}</span>
                ${v.installed && html`<span class="text-xs text-faint shrink-0">Installed</span>`}
              </button>
            </div>`;
          })}
        </div>
      </div>
    </div>
    ${consent && html`<${Dialog} open=${true} backdrop=${true} onClose=${() => setConsent(null)}
      title="Install a voice with a non-commercial licence?"
      footer=${html`<${Button} kind="ghost" onClick=${() => setConsent(null)}>Cancel</${Button}>
        <${Button} kind="primary" onClick=${acceptConsent}>Accept and install</${Button}>`}>
      <div class="flex flex-col gap-3">
        <p class="text-muted text-[13px]">This voice's training data is licensed ${consent.licence.name}. You may use it for personal, non-commercial use only. Read the full licence before you install.</p>
        <p><a href=${consent.licence.url} target="_blank" rel="noopener noreferrer" class="text-accent hover:underline">Read the licence</a></p>
      </div>
    <//>`}
  </section>`;
}
