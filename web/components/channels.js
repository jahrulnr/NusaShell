// Settings → Channels: WhatsApp and Telegram. Each card shows the live
// status, connects or pairs, and sets how the channel answers. Who may
// write in is Settings → Contacts.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { askConfirm, toast, same } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { Icon } from './icons.js';
import { cx, Button, Card, ErrorBlock, Field, PageHeader, Section, Select, Spinner, TextInput, Toggle } from './ui.js';
import { NumberField } from './fields.js';
import { useSettingsDoc, getPath } from '../lib/settings.js';
import { SettingField } from './settings.js';

const POLICIES = [
  { value: 'mention', text: 'Only when mentioned or replied to' },
  { value: 'all', text: 'Every message' },
  { value: 'disabled', text: 'Never in groups' },
];

// Chat intake (ADR-0015 §7): what a channel does with a message that
// arrives while its room's turn runs. The setting is the only intake rule.
const INTAKE_LABEL = 'When a message arrives mid-turn';
const INTAKE_OPTIONS = [
  { value: 'queue', text: 'Queue — each message waits its turn (default)' },
  { value: 'steer', text: 'Steer — join the running turn' },
];
const INTAKE_WARNING = 'Steer trades isolation for speed: a message can join a turn someone else started, and one reply may answer several people at once. It never gives anyone more access — a message whose sender has less access than the running turn, has a daily quota, or that the guard denies waits in the queue instead.';

// What a chat gets back from a turn (ADR-0015 §9): the final reply only,
// or the progress updates too.
const REPLIES_LABEL = 'What goes back to the chat';
const REPLIES_OPTIONS = [
  { value: 'final', text: 'Final reply only (default)' },
  { value: 'progress', text: 'Progress and the final reply' },
];
const REPLIES_WARNING = 'Progress is sent only when reply checks are off. If a contact or group has reply checks on, the chat receives only the checked final reply. Change reply checks in Settings → Contacts.';

export function Channels() {
  const [list, setList] = useState({ status: 'loading', items: [], error: '' });
  // The one leaf of this page that lives in the settings document: where each
  // chat's own folder sits. Its own read, so a channel status that fails to
  // load never hides the field.
  const [doc, docActions] = useSettingsDoc();
  const load = async () => {
    try { const r = await api.channels(); setList((l) => (l.status === 'ready' && l.error === '' && same(l.items, r.data) ? l : { status: 'ready', items: r.data, error: '' })); }
    catch (e) { setList((l) => { const error = errorText(e); const status = l.items.length ? 'ready' : 'error'; return l.status === status && l.error === error ? l : { ...l, status, error }; }); }
  };
  // Pairing and connecting change state on their own; poll while open —
  // and only while the page is visible, with one read the moment it is.
  useEffect(() => {
    load();
    const t = setInterval(() => { if (!document.hidden) load(); }, 2500);
    const onVis = () => { if (!document.hidden) load(); };
    document.addEventListener('visibilitychange', onVis);
    return () => { clearInterval(t); document.removeEventListener('visibilitychange', onVis); };
  }, []);
  const status = (name) => list.items.find((x) => x.name === name);
  return html`<div>
    <${PageHeader} title="Channels" desc=${html`Talk to your threads from WhatsApp and Telegram. Each chat gets its own thread; replies go back — thoughts and tool output stay here. Who may write in — you included — is set in <a class="text-accent hover:underline" href="#/settings/contacts">Contacts</a>.`} />
    <div class="flex flex-col gap-6">
    ${list.status === 'loading' && html`<div class="flex flex-col gap-3">${[1, 2].map((i) => html`<div key=${i} class="skeleton h-40 rounded-xl"></div>`)}</div>`}
    ${list.status === 'error' && html`<${ErrorBlock} title="Could not load channels" message=${list.error} onRetry=${load} />`}
    ${list.status === 'ready' && html`
      <${WhatsAppCard} status=${status('whatsapp')} refresh=${load} />
      <${TelegramCard} status=${status('telegram')} refresh=${load} />`}
    <${Section} title="Workspace" desc="Each chat's room keeps its files in its own folder, so two chats never read or write each other's files.">
      ${doc.status === 'error' && html`<div><${ErrorBlock} title="Could not load settings" message=${doc.error} onRetry=${docActions.reload} /></div>`}
      ${doc.status === 'loading' && html`<div class="rounded-xl border border-line bg-panel px-4 py-3.5"><div class="skeleton h-4 w-1/3"></div></div>`}
      ${doc.status === 'ready' && html`<${Card}>
        <${SettingField} field=${{ key: 'chats.workspace', label: 'Chat folders', type: 'text',
          desc: 'Each WhatsApp or Telegram chat’s room works in its own folder under this one. ~ is your home folder; folders are created when a chat’s room opens. Changing it does not move existing rooms.' }}
          value=${getPath(doc.d, 'chats.workspace')} onSaved=${docActions.saved} />
      </${Card}>`}
    </${Section}>
    </div>
  </div>`;
}

function StatePill({ status }) {
  const tone = status?.connected ? 'text-ok' : status?.state === 'error' ? 'text-bad' : 'text-muted';
  return html`<span class=${cx('inline-flex items-center gap-1.5 text-xs', tone)}>
    <span class=${cx('size-1.5 rounded-full', status?.connected ? 'bg-ok' : status?.state === 'error' ? 'bg-bad' : 'bg-faint')}></span>
    ${status?.state || 'unknown'}${status?.account ? ` · ${status.account}` : ''}
  </span>`;
}

function ChannelCard({ title, icon, status, children, actions }) {
  return html`<section class="rounded-xl border border-line bg-panel">
    <header class="flex items-center gap-3 px-4 py-3 border-b border-line">
      <${Icon} name=${icon} class="text-muted" />
      <div class="flex-1 min-w-0">
        <div class="flex items-center gap-2">
          <span class="font-medium">${title}</span>
          ${status?.ingestOnly && html`<span class="text-2xs px-1.5 py-0.5 rounded border border-line text-muted">read-only</span>`}
        </div>
        <${StatePill} status=${status} />
      </div>
      <div class="flex items-center gap-2">${actions}</div>
    </header>
    ${status?.detail && html`<p class="px-4 pt-3 text-sm text-muted">${status.detail}</p>`}
    <div class="px-4 py-3 flex flex-col gap-4">${children}</div>
  </section>`;
}

// useChannelRule loads one channel's contact rule once — both selects on
// the card share it, so a card makes one GET — and saves a patch holding
// only the field a pick changed. The values shown are the server's: a pick
// takes effect only after the PUT answers.
function useChannelRule(channel) {
  const [doc, setDoc] = useState({ status: 'loading', intake: 'queue', replies: 'final', error: '' });
  const load = async () => {
    setDoc((d) => ({ ...d, status: 'loading' }));
    try {
      const r = await api.contactRule(channel);
      setDoc({ status: 'ready', intake: r.intake || 'queue', replies: r.replies || 'final', error: '' });
    } catch (e) {
      setDoc((d) => ({ ...d, status: 'error', error: errorText(e) }));
    }
  };
  useEffect(() => { load(); }, [channel]);
  const save = async (patch) => {
    try {
      const r = await api.saveContactRule(channel, patch);
      setDoc((d) => ({ ...d, status: 'ready', intake: r.intake || d.intake, replies: r.replies || d.replies, error: '' }));
      return true;
    } catch (e) {
      toast(errorText(e), 'error');
      return false;
    }
  };
  return { ...doc, load, save };
}

// ChannelRules is one channel card's mid-turn and replies controls and,
// when steer or progress is chosen, the trade-off stated in full.
function ChannelRules({ channel }) {
  const rule = useChannelRule(channel);
  const [busy, setBusy] = useState(false);
  const pick = async (field, v) => {
    setBusy(true);
    await rule.save({ [field]: v });
    setBusy(false);
  };
  return html`<div class="flex flex-col gap-2 text-sm">
    ${rule.status === 'error'
      ? html`<div class="flex items-center gap-2 text-xs text-bad">${rule.error}<${Button} kind="ghost" onClick=${rule.load}>Retry</${Button}></div>`
      : html`
        <div class="flex items-center justify-between gap-4">
          <span>${INTAKE_LABEL}</span>
          <${Select} label=${INTAKE_LABEL} class="w-64" value=${rule.intake} options=${INTAKE_OPTIONS} disabled=${rule.status === 'loading' || busy} onChange=${(v) => pick('intake', v)} />
        </div>
        ${rule.status === 'ready' && rule.intake === 'steer' && html`<p data-intake-warning role="note"
          class="rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-xs text-muted">${INTAKE_WARNING}</p>`}
        <div class="flex items-center justify-between gap-4">
          <span>${REPLIES_LABEL}</span>
          <${Select} label=${REPLIES_LABEL} class="w-64" value=${rule.replies} options=${REPLIES_OPTIONS} disabled=${rule.status === 'loading' || busy} onChange=${(v) => pick('replies', v)} />
        </div>
        ${rule.status === 'ready' && rule.replies === 'progress' && html`<p data-replies-warning role="note"
          class="rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-xs text-muted">${REPLIES_WARNING}</p>`}`}
  </div>`;
}

// useSettings loads and saves one channel's settings document.
function useSettings(name, refresh) {
  const [doc, setDoc] = useState(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState('');
  const load = async () => {
    try { setDoc(await api.channelSettings(name)); setError(''); } catch (e) { setError(errorText(e)); }
  };
  useEffect(() => { load(); }, [name]);
  // save resolves true once stored, so a draft is kept when it was refused.
  const save = async (patch, what = 'save') => {
    setBusy(what);
    let ok = false;
    try { setDoc(await api.saveChannelSettings(name, patch)); refresh(); ok = true; }
    catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
    return ok;
  };
  const act = async (action) => {
    setBusy(action);
    try { await api.channelAction(name, action); refresh(); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  return { doc, error, busy, load, save, act };
}

function WhatsAppCard({ status, refresh }) {
  const s = useSettings('whatsapp', refresh);
  const [qrTick, setQrTick] = useState(0);
  // pairMode 'phone' opens the number form; the pairing code itself is
  // never local state — status.pairing carries it, so a reload resyncs.
  const [pairMode, setPairMode] = useState('');
  const [phone, setPhone] = useState('');
  const [pairBusy, setPairBusy] = useState(false);
  const doc = s.doc;
  const pairing = status?.pairing || null;
  const phonePairing = pairing?.method === 'phone';
  useEffect(() => { if (!status?.hasQr || phonePairing) return; const t = setInterval(() => setQrTick((n) => n + 1), 3000); return () => clearInterval(t); }, [status?.hasQr, phonePairing]);
  const paired = !!status?.account;
  const working = ['pairing', 'connecting', 'reconnecting'].includes(status?.state);
  const submitPhone = async () => {
    setPairBusy(true);
    try {
      await api.pairPhone('whatsapp', phone.trim());
      setPairMode('');
      setPhone('');
      refresh();
    } catch (e) {
      // A refused number keeps the draft, like a refused send.
      toast(errorText(e), 'error');
    }
    setPairBusy(false);
  };
  const cancelPhonePair = async () => {
    setPairBusy(true);
    try {
      await api.cancelPhonePair('whatsapp');
      setPairMode('');
      refresh();
    } catch (e) {
      toast(errorText(e), 'error');
    }
    setPairBusy(false);
  };
  const actions = html`
    ${paired && !status?.connected && !working && doc?.enabled && html`<${Button} kind="primary" busy=${s.busy === 'connect'} onClick=${() => s.act('connect')}>Connect</${Button}>`}
    ${working && html`<${Button} kind="ghost" busy=${pairBusy} onClick=${phonePairing ? cancelPhonePair : () => s.act('disconnect')}>Cancel</${Button}>`}
    ${status?.connected && html`<${Button} kind="ghost" busy=${s.busy === 'disconnect'} onClick=${() => s.act('disconnect')}>Disconnect</${Button}>`}
    ${paired && html`<${Button} kind="danger" busy=${s.busy === 'logout'} onClick=${async () => { if (await askConfirm({ title: 'Unlink WhatsApp?', body: 'This device stops answering until you pair it again with a QR code. Contacts and groups you never configured on WhatsApp are forgotten, with their archived chats; the ones you configured stay.', confirm: 'Unlink', danger: true })) s.act('logout'); }}>Unlink</${Button}>`}`;
  return html`<${ChannelCard} title="WhatsApp" icon="message" status=${status} actions=${actions}>
    ${s.error && html`<${ErrorBlock} title="Could not load WhatsApp settings" message=${s.error} onRetry=${s.load} />`}
    ${!doc && !s.error && html`<div class="flex items-center gap-2 text-muted"><${Spinner} /> Loading…</div>`}
    ${phonePairing && html`<div class="flex flex-col items-center gap-2 py-2">
      ${pairing.code
        ? html`<div class="font-mono text-xl tracking-[0.2em] rounded-lg border border-line bg-raised px-4 py-2">${pairing.code}</div>`
        : html`<div class="flex items-center gap-2 text-muted"><${Spinner} /> Contacting WhatsApp…</div>`}
      <p class="text-xs text-muted text-center">WhatsApp → Linked devices → Link with phone number, then enter this code.</p>
      <p class="text-xs text-faint text-center">The code lives only while this pairing connection does — about two and a half minutes. If it lapses, start again.</p>
    </div>`}
    ${status?.hasQr && !phonePairing && html`<div class="flex flex-col items-center gap-2 py-2">
      <img src=${api.channelQR('whatsapp') + '?t=' + qrTick} alt="WhatsApp pairing QR code" class="size-56 rounded-lg bg-white p-2" />
      <p class="text-xs text-muted text-center">WhatsApp → Settings → Linked devices → Link a device, then scan.</p>
      ${!paired && doc?.enabled && status?.pairPhone && html`<${Button} kind="ghost" onClick=${() => setPairMode('phone')}>Link with phone number instead</${Button}>`}
    </div>`}
    ${!paired && !phonePairing && doc?.enabled && status?.pairPhone && pairMode === 'phone' && html`<div class="flex flex-col gap-2 text-sm">
      <${Field} label=${html`Phone number <span class="text-faint">· the number WhatsApp is registered to, with country code</span>`}>
        <${TextInput} type="tel" inputmode="tel" autocomplete="off" placeholder="+62 812-3456-7890"
          value=${phone} onInput=${(e) => setPhone(e.target.value)} />
      </${Field}>
      <p class="text-xs text-muted">NusaShell shows an 8-character code; enter it in WhatsApp → Linked devices → Link with phone number.</p>
      <div class="flex gap-2">
        <${Button} kind="primary" busy=${pairBusy} disabled=${!phone.trim()} onClick=${submitPhone}>Get code</${Button}>
        <${Button} kind="ghost" onClick=${() => setPairMode('')}>Back</${Button}>
      </div>
    </div>`}
    ${!paired && !phonePairing && !working && doc?.enabled && pairMode === '' && html`<div class="flex items-center gap-2">
      <${Button} kind="primary" busy=${s.busy === 'connect'} onClick=${() => s.act('connect')}>Pair with QR code</${Button}>
      ${status?.pairPhone && html`<${Button} kind="ghost" onClick=${() => setPairMode('phone')}>Pair with phone number</${Button}>`}
    </div>`}
    ${doc && html`
      <div class="flex items-center justify-between text-sm">
        <div><div>Enabled</div><div class="text-xs text-muted">Turning this off disconnects the device.</div></div>
        <${Toggle} checked=${doc.enabled} label="Enable WhatsApp" onChange=${(v) => s.save({ enabled: v })} />
      </div>
      <div class="flex items-center justify-between text-sm">
        <div><div>Read-only archive <span class="text-faint">· keep messages for search, never answer</span></div><div class="text-xs text-muted">Every message is kept and none becomes a turn — no replies, no slash commands, no poll votes; no contact, group, or policy opens it.</div></div>
        <${Toggle} checked=${doc.ingestOnly} label="Read-only archive" onChange=${(v) => s.save({ ingestOnly: v })} />
      </div>
      <div class="flex items-center justify-between gap-4 text-sm">
        <span>Answer in groups</span>
        <${Select} label="Group policy" class="w-64" value=${doc.groupPolicy} options=${POLICIES} onChange=${(v) => s.save({ groupPolicy: v })} />
      </div>
      <${ChannelRules} channel="whatsapp" />
      <div class="flex items-center justify-between text-sm">
        <span>Show “typing…” while working</span>
        <${Toggle} checked=${doc.sendTyping} label="Send typing" onChange=${(v) => s.save({ sendTyping: v })} />
      </div>
      <div class="flex items-center justify-between text-sm">
        <span>Send read receipts</span>
        <${Toggle} checked=${doc.readReceipts} label="Read receipts" onChange=${(v) => s.save({ readReceipts: v })} />
      </div>
      <${Pacing} doc=${doc} save=${s.save} />`}
  </${ChannelCard}>`;
}

// Pacing is how WhatsApp sends and keeps messages: the gap between two
// sends to one chat, how many may wait, and how long kept messages stay
// searchable. Each number saves when it is left or Enter is pressed.
function Pacing({ doc, save }) {
  return html`<div class="flex flex-col gap-2 text-sm border-t border-line pt-3">
    <div class="text-muted">Sending and history</div>
    <${NumberSetting} label="Gap between two messages to one chat" hint="Looks less like a bot; 0 sends at once."
      unit="seconds" min=${0} max=${60} value=${doc.sendPacing} onSave=${(v) => save({ sendPacing: v })} />
    <${NumberSetting} label="Messages waiting per chat" hint="More are refused until the queue drains."
      unit="messages" min=${1} max=${200} value=${doc.queueCap} onSave=${(v) => save({ queueCap: v })} />
    <${NumberSetting} label="Keep messages for search" hint="What nusashell channel whatsapp search finds; 0 keeps them all."
      unit="days" min=${0} max=${3650} value=${doc.retentionDays} onSave=${(v) => save({ retentionDays: v })} />
  </div>`;
}

function NumberSetting({ label, hint, unit, min, max, value, onSave }) {
  return html`<label class="flex items-center justify-between gap-4">
    <span class="min-w-0"><span class="block">${label}</span><span class="block text-xs text-faint">${hint}</span></span>
    <span class="flex items-center gap-2 shrink-0">
      <${NumberField} label=${label} width="w-14" value=${value} min=${min} max=${max} onCommit=${onSave} />
      <span class="w-16 text-xs text-muted">${unit}</span>
    </span>
  </label>`;
}

function TelegramCard({ status, refresh }) {
  const s = useSettings('telegram', refresh);
  const [token, setToken] = useState('');
  const doc = s.doc;
  const actions = html`
    ${doc?.tokenSet && doc?.enabled && !status?.connected && html`<${Button} kind="primary" busy=${s.busy === 'connect'} onClick=${() => s.act('connect')}>Connect</${Button}>`}
    ${status?.connected && html`<${Button} kind="ghost" busy=${s.busy === 'disconnect'} onClick=${() => s.act('disconnect')}>Disconnect</${Button}>`}`;
  return html`<${ChannelCard} title="Telegram" icon="message" status=${status} actions=${actions}>
    ${s.error && html`<${ErrorBlock} title="Could not load Telegram settings" message=${s.error} onRetry=${s.load} />`}
    ${!doc && !s.error && html`<div class="flex items-center gap-2 text-muted"><${Spinner} /> Loading…</div>`}
    ${doc && html`
      <div class="flex flex-col gap-1.5 text-sm">
        <span class="text-muted">Bot token <span class="text-faint">· from @BotFather; kept in the secret store and never shown again</span></span>
        ${doc.tokenSet
          ? html`<div class="flex items-center gap-2"><span class="text-ok text-xs">Token saved${doc.botUsername ? ` · @${doc.botUsername}` : ''}</span>
              <${Button} kind="ghost" busy=${s.busy === 'token'} onClick=${async () => { if (await askConfirm({ title: 'Remove the bot token?', body: 'The Telegram bot stops answering until a token is set again. People and groups you never configured on Telegram are forgotten, with their archived chats; the ones you configured stay.', confirm: 'Remove', danger: true })) s.save({ token: '' }, 'token'); }}>Remove</${Button}></div>`
          : html`<div class="flex gap-2"><${TextInput} type="password" autocomplete="off" value=${token} onInput=${(e) => setToken(e.target.value)} placeholder="123456:ABC…" />
              <${Button} kind="primary" busy=${s.busy === 'token'} disabled=${!token.trim()} onClick=${() => s.save({ token: token.trim() }, 'token').then((ok) => ok && setToken(''))}>Save</${Button}></div>`}
      </div>
      <div class="flex items-center justify-between text-sm">
        <span>Enabled</span>
        <${Toggle} checked=${doc.enabled} label="Enable Telegram" onChange=${(v) => s.save({ enabled: v })} />
      </div>
      <div class="flex items-center justify-between gap-4 text-sm">
        <span>Answer in groups</span>
        <${Select} label="Group policy" class="w-64" value=${doc.groupPolicy} options=${POLICIES} onChange=${(v) => s.save({ groupPolicy: v })} />
      </div>
      <${ChannelRules} channel="telegram" />`}
  </${ChannelCard}>`;
}
