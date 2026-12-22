// A thread's browser, live: the agent or model drives it through the
// browser tools; the owner watches here and can take over the input, or
// opens a page of their own before any agent has. The header always has
// the button, and the panel opens by itself when a running turn starts a
// session.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { toast, emit, askConfirm, same } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { isBusy, annotate, nextMarker, annotationLabel } from '../lib/chat.js';
import { wasStable } from '../lib/socket.js';
import { tabLabel, tabsForStrip, browserTabCandidate } from '../lib/browsertabs.js';
import { inDesktopShell } from '../lib/desktopshell.js';
import { Icon } from './icons.js';
import { cx, Button, Checkbox, ErrorBlock, IconButton, Marker, Popover, usePopoverOpen } from './ui.js';
import { ReferenceSource, ReferenceMenuItem } from './reference-source.js';
import { openPreview } from './preview.js';
import { BROWSER_IDENTITY } from '../lib/disclosures.js';

// The profile identity notice dismisses for the rest of the browser session
// only — sessionStorage, never the server or localStorage (#140).
const BROWSER_IDENTITY_SEEN = 'nusashell.browserIdentitySeen';

// useBrowser follows the thread's browser session: often while a turn
// runs or its tab shows, rarely otherwise. pane/setPane is the thread's
// side pane; a session a running turn opens brings its tab up once. A draft
// has no thread yet, so its browser is named by draftBrowserId, the
// conversation id its first send carries.
export function useBrowser(r, pane, setPane) {
  const id = r.id || r.draftBrowserId || '';
  const [st, setSt] = useState({ open: false, page: null, native: false, profile: null, tabs: null, device: null, annotation: null, recording: null, loginOffer: null, certificate: null, authPrompt: null });
  const seen = useRef(false);
  // claimed: the owner just started this session from the panel, so they
  // take the input over as soon as the live view connects.
  const claimed = useRef(false);
  // latest is the browser this view shows now; an answer for another is dropped.
  const latest = useRef(id);
  latest.current = id;
  // epoch moves on every start, so a status read issued before one cannot
  // answer after it; reads wait while a start is in flight.
  const epoch = useRef(0);
  const starting = useRef(0);
  const busy = isBusy(r);
  // A draft's browser must be the id its first send carries: one opened while
  // that send is in flight would name a different thread.
  const startBlocked = !r.id && busy;
  const panel = pane === 'browser';
  const apply = (res) => {
    const next = { open: !!res.open, page: res.page || null, native: !!res.native, profile: res.profile || null, tabs: res.tabs || null, device: res.device || null, annotation: res.annotation || null, recording: res.recording || null, loginOffer: res.loginOffer || null, certificate: res.certificate || null, authPrompt: res.authPrompt || null };
    setSt((x) => (x.open === next.open && same(x.page, next.page) && x.native === next.native && same(x.profile, next.profile) && same(x.tabs, next.tabs) && same(x.device, next.device) && same(x.annotation, next.annotation) && same(x.recording, next.recording) && same(x.loginOffer, next.loginOffer) && same(x.certificate, next.certificate) && same(x.authPrompt, next.authPrompt) ? x : next));
    seen.current = !!res.open;
  };
  // fromTurn: a turn is running or just ended, so a session that appeared
  // now is the turn's doing and worth showing once. onError hears a failed
  // read; the answer is true unless the request itself failed.
  const load = async (fromTurn, onError) => {
    if (!id || starting.current) return true;
    const at = epoch.current;
    try {
      const res = await api.browser(id);
      if (latest.current !== id || at !== epoch.current || starting.current) return true;
      if (res.open && !seen.current && fromTurn) setPane('browser');
      // A session that ended leaves the panel on its start form.
      apply(res);
      return true;
    } catch (err) {
      onError?.(err);
      return false;
    }
  };
  // start opens the browser on to. A draft names its browser before the
  // request, so the request and the thread's first send carry one id.
  const start = async (to) => {
    if (!r.id && isBusy(r)) return false;
    let target = r.id || r.draftBrowserId;
    if (!target) {
      target = 'c_' + Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');
      r.draftBrowserId = target;
      latest.current = target;
      emit();
    }
    epoch.current++;
    starting.current++;
    let res;
    try {
      res = await api.startBrowser(target, to);
    } finally {
      starting.current--;
    }
    if (latest.current === target) {
      claimed.current = true;
      apply(res);
    }
    return true;
  };
  // liveConnected is set by the panel while its live-view socket is open:
  // that socket already pushes a `state` frame on every change (page,
  // device, lease, profile), so polling the status route on top of it is
  // asking the same question twice.
  const liveConnected = useRef(false);
  // nativeNow mirrors st.native for the interval below, whose deps cannot
  // see state: under a desktop lease the dedicated poll owns freshness.
  const nativeNow = useRef(false);
  nativeNow.current = !!st.native;
  const prevId = useRef(id);
  useEffect(() => {
    if (prevId.current && prevId.current !== id) { seen.current = false; setSt({ open: false, page: null, native: false, profile: null, tabs: null, device: null, annotation: null, recording: null, loginOffer: null, certificate: null, authPrompt: null }); }
    prevId.current = id;
    load(busy);
  }, [id]);
  const ran = useRef(false);
  useEffect(() => {
    if (busy) ran.current = true;
    else if (ran.current) { ran.current = false; load(true); }
    if (!id) return undefined;
    const t = setInterval(() => {
      if (panel && (liveConnected.current || nativeNow.current)) return;
      load(busy);
    }, busy || panel ? 2500 : 15000);
    return () => clearInterval(t);
  }, [id, busy, panel]);
  // A desktop lease has no socket pushing state — links the owner clicks
  // inside Desktop reach the pane only through status — so the open panel
  // polls it once a second, one request in flight, a failure streak
  // toasting once. It stops with the pane or the room.
  useEffect(() => {
    if (!id || !panel || !st.native || !st.open) return undefined;
    let stopped = false, inflight = false, failed = false;
    const tick = () => {
      if (inflight || stopped) return;
      inflight = true;
      load(false, (err) => { if (!failed) toast(errorText(err), 'error'); failed = true; })
        .then((ok) => { if (ok) failed = false; })
        .finally(() => { inflight = false; });
    };
    tick();
    const t = setInterval(tick, 1000);
    return () => { stopped = true; clearInterval(t); };
  }, [id, panel, st.native, st.open]);
  return { ...st, id, panel, claimed, liveConnected, start, startBlocked, setPanel: (v) => setPane(v ? 'browser' : null), reload: () => load(false), applyStatus: apply };
}

// AddressInput is an address bar that suggests pages the profile visited:
// recent ones on focus, matching ones while typing. Arrows move through
// them, Enter goes to the one picked (or to what was typed), Esc closes.
function AddressInput({ value, onInput, onGo, profile, readOnly, class: klass, ...rest }) {
  const [items, setItems] = useState([]);
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(-1);
  const asked = useRef(0);
  const timer = useRef(0);
  const list = useRef();
  const suggest = (q) => {
    clearTimeout(timer.current);
    const n = ++asked.current;
    timer.current = setTimeout(() => {
      api.browserHistory(profile, q.trim()).then((res) => {
        if (n !== asked.current) return;
        // The page already in the bar is not a suggestion.
        setItems((res.data || []).filter((v) => v.url !== q.trim()));
        setActive(-1);
      }, () => { if (n === asked.current) setItems([]); });
    }, 120);
  };
  useEffect(() => () => clearTimeout(timer.current), []);
  useEffect(() => { list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' }); }, [active]);
  const close = () => { clearTimeout(timer.current); asked.current++; setOpen(false); setActive(-1); };
  const go = (url) => { close(); onGo(url); };
  const shown = open && !readOnly && items.length > 0;
  const onKeyDown = (e) => {
    if (e.key === 'Escape' && shown) { e.preventDefault(); close(); return; }
    if (!shown || (e.key !== 'ArrowDown' && e.key !== 'ArrowUp' && e.key !== 'Enter')) return;
    if (e.key === 'Enter') {
      if (active < 0) { close(); return; } // the form submits what was typed
      e.preventDefault();
      go(items[active].url);
      return;
    }
    e.preventDefault();
    const step = e.key === 'ArrowDown' ? 1 : -1;
    // -1 is the typed address; the steps wrap through it.
    setActive((i) => { const n = items.length + 1; return ((i + 1 + step + n) % n) - 1; });
  };
  return html`<div class="relative flex-1 min-w-0">
    <input ...${rest} value=${value} readOnly=${readOnly} spellcheck="false" autocomplete="off" role="combobox"
      aria-expanded=${shown} aria-controls="address-suggestions" aria-autocomplete="list"
      aria-activedescendant=${shown && active >= 0 ? 'address-opt-' + active : undefined}
      onFocus=${(e) => { rest.onFocus?.(e); if (!readOnly) { setOpen(true); suggest(''); } }}
      onBlur=${(e) => { rest.onBlur?.(e); close(); }}
      onInput=${(e) => { onInput(e.target.value); setOpen(true); suggest(e.target.value); }}
      onKeyDown=${onKeyDown}
      class=${klass} />
    ${shown && html`<div ref=${list} id="address-suggestions" role="listbox" aria-label="Pages you visited"
      class="absolute z-30 left-0 right-0 top-full mt-1 rounded-lg border border-line bg-panel shadow-pop py-1 max-h-72 overflow-y-auto text-left">
      ${items.map((v, i) => html`<button key=${v.url} id=${'address-opt-' + i} type="button" role="option" aria-selected=${i === active} tabIndex="-1"
        onMouseDown=${(e) => { e.preventDefault(); go(v.url); }} onMouseEnter=${() => setActive(i)}
        class=${cx('w-full flex items-center gap-2 px-2.5 py-1.5 text-left min-w-0', i === active && 'bg-hover')}>
        <${Icon} name="globe" size=${13} class="shrink-0 text-faint" />
        <span class="min-w-0 flex-1">
          <span class="block truncate text-[12px]">${v.title || v.url.replace(/^https?:\/\/(www\.)?/, '')}</span>
          <span class="block truncate text-[11px] font-mono text-muted">${v.url}</span>
        </span>
      </button>`)}
    </div>`}
  </div>`;
}

// BrowserStart is the panel before any session: the owner opens a page
// here, and an agent's browser tools open the same browser.
function BrowserStart({ room: r, browser: b }) {
  const [url, setUrl] = useState(r.browserUrl || '');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [offer, setOffer] = useState(null);
  const checkOffer = () => api.browserInstallOffer().then(setOffer, () => { /* the start call says what is wrong */ });
  useEffect(() => { checkOffer(); }, []);
  const missing = !!offer?.missing;
  const open = async (to) => {
    if (b.startBlocked) return;
    setBusy(true);
    setError('');
    try {
      await b.start(to.trim());
    } catch (err) {
      setError(errorText(err));
      checkOffer();
    }
    setBusy(false);
  };
  return html`<div class="flex-1 min-h-0 overflow-y-auto grid place-items-center p-6">
    <div class="w-full max-w-sm text-center">
      <span class="mx-auto size-10 rounded-xl bg-raised flex items-center justify-center text-muted"><${Icon} name="globe" size=${18} /></span>
      <h3 class="mt-3 font-medium">This thread's browser</h3>
      <p class="text-muted text-[13px] mt-1">Nothing is open yet. Open a page to watch it and take over the keyboard and mouse. The agent drives the same browser with its browser tools.</p>
      ${missing && html`<p class="mt-3 text-[13px] text-warn" role="status">No Chrome or Chromium was found on this machine.
        <a href="#/settings/tools" class="underline">Install one in Settings → Tools</a>.</p>`}
      <form noValidate onSubmit=${(e) => { e.preventDefault(); open(url); }} class="mt-4 flex gap-2">
        <${AddressInput} value=${url} onInput=${setUrl} onGo=${(u) => { setUrl(u); open(u); }} aria-label="Address" placeholder="example.com" autofocus
          class="w-full h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent" />
        <${Button} kind="primary" type="submit" busy=${busy} disabled=${missing || b.startBlocked}>${url.trim() ? 'Open' : 'Open blank'}</${Button}>
      </form>
      ${b.startBlocked && html`<p class="mt-3 text-[13px] text-muted">The browser opens once this message has started.</p>`}
      ${error && html`<${ErrorBlock} class="mt-4 text-left" title="Could not open the browser" message=${error} />`}
    </div>
  </div>`;
}

// useLiveView connects to the live view socket: frames become an object
// URL, state messages the page, device, lease, and profile.
function useLiveView(convID, on, onClosed) {
  const [v, setV] = useState({ frame: '', state: null, viewer: '', conn: 'connecting' });
  const ws = useRef(null);
  const keyboard = useRef(() => {});
  useEffect(() => {
    if (!on) return;
    setV({ frame: '', state: null, viewer: '', conn: 'connecting' });
    let closed = false, retry = 0, openedAt = 0, url = '';
    const disconnect = () => {
      if (url) URL.revokeObjectURL(url);
      url = '';
      setV({ frame: '', state: null, viewer: '', conn: 'connecting' });
    };
    const open = () => {
      const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
      const sock = new WebSocket(`${proto}//${location.host}/api/conversations/${encodeURIComponent(convID)}/browser/ws`);
      sock.binaryType = 'blob';
      ws.current = sock;
      sock.onopen = () => { if (closed) return; openedAt = Date.now(); setV((x) => ({ ...x, conn: 'open' })); };
      sock.onmessage = (e) => {
        if (closed) return;
        if (typeof e.data !== 'string') {
          const next = URL.createObjectURL(e.data);
          setV((x) => ({ ...x, frame: next }));
          if (url) URL.revokeObjectURL(url);
          url = next;
          return;
        }
        const m = JSON.parse(e.data);
        if (m.type === 'hello') setV((x) => ({ ...x, viewer: m.viewer }));
        else if (m.type === 'state') setV((x) => ({ ...x, state: { page: m.page, device: m.device, lease: m.lease, profile: m.profile, tabs: m.tabs, loginOffer: m.loginOffer, recording: m.recording, agentPointer: m.agentPointer, authPrompt: m.authPrompt } }));
        else if (m.type === 'refused') toast(m.message, 'error');
        else if (m.type === 'keyboard') keyboard.current(m.editable);
        else if (m.type === 'closed') { onClosed(); sock.close(); }
      };
      sock.onclose = () => {
        if (closed) return;
        disconnect();
        // A profile switch ends the old session: reconnect to the new
        // one. The streak resets only after a link proved stable — and
        // a socket that never opened proves nothing — so a socket the
        // server keeps dropping paces itself instead of hammering every
        // half second.
        if (wasStable(openedAt, 5000)) retry = 0;
        const delay = Math.min(500 * 2 ** retry++, 5000) * (0.75 + Math.random() * 0.5);
        setTimeout(() => { if (!closed) open(); }, delay);
      };
    };
    open();
    return () => { closed = true; ws.current?.close(); if (url) URL.revokeObjectURL(url); };
  }, [convID, on]);
  const send = (m) => { if (ws.current?.readyState === 1) ws.current.send(JSON.stringify(m)); };
  return { ...v, send, keyboard };
}

const MOD = (e) => (e.altKey ? 1 : 0) | (e.ctrlKey ? 2 : 0) | (e.metaKey ? 4 : 0) | (e.shiftKey ? 8 : 0);
const BUTTON = ['left', 'middle', 'right'];
const PASTE_MAX_FILES = 4;
const PASTE_MAX_BYTES = 20 * 1024 * 1024;

// pastePlan chooses the clipboard payload: files win over text, bounded so
// one paste cannot turn the live-view socket into an unbounded file pipe.
function pastePlan(data) {
  const files = Array.from(data?.files || []);
  if (!files.length) {
    const text = data?.getData('text/plain') || '';
    return text ? { text } : {};
  }
  const total = files.reduce((n, f) => n + (f.size || 0), 0);
  if (files.length > PASTE_MAX_FILES || total > PASTE_MAX_BYTES) return { tooLarge: true };
  return { files };
}

const base64 = async (file) => {
  const bytes = new Uint8Array(await file.arrayBuffer());
  let binary = '';
  for (let i = 0; i < bytes.length; i += 0x8000) binary += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(binary);
};

// The viewport choices. Responsive makes the tab as large as this panel and
// follows it, so the page fills the panel; the presets pin one device. The
// state event names the active one; Custom appears only while it is.
const DEVICES = [
  { value: 'responsive', text: 'Responsive' },
  { value: 'desktop', text: 'Desktop' },
  { value: 'mobile', text: 'Phone' },
  { value: 'tablet', text: 'Tablet' },
];
const FIT_INTERVAL_MS = 80;
const MIN_SIDE = 200;
const MAX_SIDE = 4096;
const inputCls = 'h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full';

export function BrowserPanel({ room: r, browser: b }) {
  // `native` means a desktop bridge lease answers: the shell draws the tabs,
  // the live-view socket is refused, and the status route is the only feed.
  const live = useLiveView(b.id, b.open && b.panel && !b.native, () => b.reload());
  // Tell the status poll it can stand down: while this socket is open it
  // is the source of truth for the page, device, lease, and profile.
  useEffect(() => {
    if (b.liveConnected) b.liveConnected.current = live.conn === 'open';
  }, [live.conn]);
  useEffect(() => () => { if (b.liveConnected) b.liveConnected.current = false; }, []);
  const [url, setUrl] = useState('');
  const [editingUrl, setEditingUrl] = useState(false);
  const [consoleOpen, setConsoleOpen] = useState(false);
  // The profiles the picker offers, fetched once the panel shows a session.
  const [profiles, setProfiles] = useState(null);
  const img = useRef();
  const typing = useRef();
  const lastMove = useRef(0);
  const st = live.state;
  // A desktop bridge lease answers the status with `native`: the shell
  // draws the tabs over the panel's slot, so there is no live socket and
  // none of the socket-driven state or controls below.
  const native = !!b.native;
  // The profile the session runs in: the socket's state frame under
  // chromedp, the status route's under a desktop lease — the picker and
  // the identity notice read this one value either way.
  const currentProfile = native ? b.profile : st?.profile;
  const desktopShell = inDesktopShell();
  const page = st?.page || b.page || {};
  // The certificate banner is desktop-native only; the sign-in dialog
  // shows in both modes. The status carries them for the current tab
  // and the panel renders exactly what it carries — nothing is
  // inferred from the URL, a 401 page, or an error string.
  const cert = native ? b.certificate || null : null;
  const prompt = native ? b.authPrompt || null : st?.authPrompt || null;
  useEffect(() => { if (!editingUrl) setUrl(page.url || ''); }, [page.url, editingUrl]);
  // The last real page is kept with the thread's view, so the start form
  // offers it again once this session has closed.
  useEffect(() => {
    if (page.url && /^https?:/i.test(page.url) && r.browserUrl !== page.url) { r.browserUrl = page.url; emit(); }
  }, [page.url]);
  // Saved logins for the page the tab is on, to fill on the owner's pick.
  const [logins, setLogins] = useState([]);
  // The identity notice is dismissed per browser session; a storage that is
  // missing or throws leaves it visible and the dismissal still applies.
  const [identitySeen, setIdentitySeen] = useState(() => {
    try { return sessionStorage.getItem(BROWSER_IDENTITY_SEEN) === '1'; } catch { return false; }
  });
  const dismissIdentity = () => {
    setIdentitySeen(true);
    try { sessionStorage.setItem(BROWSER_IDENTITY_SEEN, '1'); } catch { /* session-only dismissal still holds */ }
  };
  useEffect(() => {
    if (!b.open || !b.panel || !page.url) return;
    api.pageLogins(b.id).then((res) => setLogins(res.data || []), () => setLogins([]));
  }, [page.url, currentProfile, st?.loginOffer?.id, b.loginOffer?.id, prompt?.id, cert?.host, b.open, b.panel]);
  useEffect(() => {
    if (!b.open || !b.panel || profiles) return;
    api.browserProfiles().then((res) => setProfiles(res.data || []), () => setProfiles([]));
  }, [b.open, b.panel]);
  live.keyboard.current = (editable) => { if (editable) typing.current?.focus(); };
  const view = useRef();
  // The status's annotation field is the native annotate mode's truth:
  // armed mirrors the in-page listener, pick the last point or region
  // it recorded, result the page card's answer — all read inside
  // useAnnotate and the pick effect below.
  const ann = native ? b.annotation || null : null;
  const mark = useAnnotate(r, live.conn === 'open' && !!b.open && !!b.panel, ann?.result || null);
  const lease = st?.lease || {};
  const driving = !!live.viewer && lease.controller === live.viewer && !lease.agentLock;
  // A session the owner started from the panel is theirs to drive.
  useEffect(() => {
    if (!b.claimed.current || live.conn !== 'open' || !live.viewer || lease.controller || lease.agentLock) return;
    b.claimed.current = false;
    live.send({ type: 'takeover' });
  }, [live.conn, live.viewer, lease.controller, lease.agentLock]);
  // Responsive: the tab is as large as the live view pane and follows it as
  // it resizes. Fitting is the server's device, not the lease — a passive
  // viewer reports its pane only while no other viewer drives.
  // The socket's device wins; the status's is the native pane's only
  // source — chromedp keeps its old "no socket, no device" reading.
  const mode = st?.device?.preset || (native ? b.device?.preset : '') || '';
  // pending names the native REST action in flight; each control disables
  // only its own button, and a refusal toasts the server's problem text.
  const [pending, setPending] = useState({});
  const run = async (key, fn) => {
    setPending((p) => ({ ...p, [key]: true }));
    try { await fn(); } catch (e) { toast(errorText(e), 'error'); }
    finally { setPending((p) => { const n = { ...p }; delete n[key]; return n; }); }
  };
  // Native annotate: armed mirrors the in-page listener, pick the last
  // point or region it recorded — the page draws the hover, the pending
  // outline, and the comment card itself; ann.result is the card's
  // answer, consumed inside useAnnotate.
  const annArmed = !!ann?.armed;
  const annPick = ann?.pick || null;
  // triedPick is the pane's dedup: the seq of the last pick it posted (or
  // refused — a refusal toasts and is not consumed, so the same pick is
  // never re-posted; only a new seq, or a re-armed picker whose seq
  // restarted, can post again). A null pick while armed means the picker
  // epoch restarted (re-arm, navigation), so tried seqs are forgotten.
  const triedPick = useRef({ armed: false, seq: 0 });
  useEffect(() => {
    if (!annArmed) { triedPick.current = { armed: false, seq: 0 }; return; }
    if (!triedPick.current.armed) triedPick.current = { armed: true, seq: 0 };
    if (!annPick) { triedPick.current.seq = 0; return; }
    if (!r.id || annPick.seq <= triedPick.current.seq) return;
    if (mark.picking || mark.pending) return; // drains when the mark settles
    // A region pick posts the same body the chromedp drag posts; one
    // missing its size is malformed and is ignored.
    if (annPick.kind === 'region') {
      if (!annPick.width || !annPick.height) return;
      triedPick.current.seq = annPick.seq;
      mark.pickNative({ kind: 'region', x: annPick.x, y: annPick.y, width: annPick.width, height: annPick.height }, annPick.seq);
      return;
    }
    triedPick.current.seq = annPick.seq;
    mark.pickNative({ kind: 'element', x: annPick.x, y: annPick.y }, annPick.seq);
  }, [annArmed, annPick?.seq, annPick?.kind, annPick?.x, annPick?.y, annPick?.width, annPick?.height, mark.picking, mark.pending, r.id]);
  // Disarming mirrors the chromedp toggle-off: the mode PUT answers the
  // status, which the panel renders directly, and the badge clear rides
  // along best-effort like mark.set(false) does.
  const setAnnotateMode = (armed) => run('annotateMode', () =>
    api.setBrowserAnnotateMode(b.id, armed).then((res) => {
      if (b.applyStatus) b.applyStatus(res); else b.reload();
      if (!armed && r.id) api.clearAnnotate(b.id).catch(() => {});
    }));
  // Native recording: the status's recording field is the bar's truth —
  // there is no socket state frame under a lease. The chromedp bar keeps
  // its frames; the socket's state stays its source.
  const rec = native ? b.recording || null : st?.recording || null;
  // Each control answers the status read; run() toasts a refusal and
  // leaves the state alone. recBusy is the synchronous guard — a second
  // click can land before the disabled render, and pending alone is a
  // render-time value.
  const recBusy = useRef(false);
  const recordAct = (verb) => {
    if (recBusy.current) return;
    recBusy.current = true;
    run('recording', () =>
      api.recordingControl(b.id, verb).then((res) => {
        if (b.applyStatus) b.applyStatus(res); else b.reload();
      })).finally(() => { recBusy.current = false; });
  };
  // The login offer: chromedp reads it off the socket's state frame,
  // native off the status poll — same object either way. The REST
  // decision mirrors the live view's login frame; the route answers the
  // status, which applyStatus renders (the banner clears on save or
  // dismiss). The banner names the profile the tab runs in.
  const offer = native ? b.loginOffer || null : st?.loginOffer || null;
  const decideLogin = (save) => run('loginOffer', () =>
    api.browserLoginOffer(b.id, { id: offer.id, save }).then((res) => {
      if (b.applyStatus) b.applyStatus(res); else b.reload();
    }));
  // The login chip's save and fill are the banner's and select's old
  // calls: native answers REST, chromedp sends the socket frame.
  const decideOffer = (save) => {
    if (native) { decideLogin(save); return; }
    if (offer) live.send({ type: 'login', id: offer.id, save });
  };
  const fillLogin = (id) => {
    if (native) {
      run('autofill', () => api.browserAutofill(b.id, id).then((res) => {
        if (b.applyStatus) b.applyStatus(res); else b.reload();
      }));
      return;
    }
    live.send({ type: 'autofill', id });
  };
  const [certDismissed, setCertDismissed] = useState(null);
  const [certError, setCertError] = useState('');
  const [auth, setAuth] = useState(null);
  const [authTimeout, setAuthTimeout] = useState(false);
  // authIdRef is the id the open dialog answers; authWasOpen/authAnswered
  // tell a status drop the owner never answered — the prompt's timeout.
  const authIdRef = useRef(null);
  const authWasOpen = useRef(false);
  const authAnswered = useRef(false);
  // A dismissal holds only while the status keeps that same certificate:
  // a different one — or none — lets the banner show again.
  useEffect(() => {
    if (!cert) setCertDismissed(null);
  }, [cert?.host, cert?.code]);
  // The dialog opens for the prompt id the status carries and closes
  // when the id drops; a new id starts a fresh form. Fields reset only
  // on a new prompt, never on a poll of the same one.
  useEffect(() => {
    if (prompt) {
      if (authIdRef.current !== prompt.id) {
        authIdRef.current = prompt.id;
        authWasOpen.current = true;
        authAnswered.current = false;
        setAuthTimeout(false);
        setAuth({ id: prompt.id, origin: prompt.origin || '', realm: prompt.realm || '', user: '', pass: '', save: false, err: '', showPass: false });
      }
    } else {
      if (authWasOpen.current && !authAnswered.current) setAuthTimeout(true);
      authWasOpen.current = false;
      authAnswered.current = false;
      authIdRef.current = null;
      setAuth(null);
    }
  }, [prompt?.id, prompt?.origin, prompt?.realm]);
  const certCode = cert ? String(cert.code || '').replace(/^net::/, '') : '';
  const certHidden = !!(cert && certDismissed && certDismissed.host === cert.host && certDismissed.code === cert.code);
  const trustCert = () => {
    if (!cert || pending.certificate) return;
    setCertError('');
    setPending((p) => ({ ...p, certificate: true }));
    api.browserCertificate(b.id, cert.host)
      .then(() => api.browserReload(b.id))
      .then((res) => { if (b.applyStatus) b.applyStatus(res); else b.reload(); })
      .catch((e) => setCertError(errorText(e)))
      .finally(() => setPending((p) => { const n = { ...p }; delete n.certificate; return n; }));
  };
  // Every answer clears the password; a 500 keeps the dialog and the
  // username with the server's message inline, a 409 means the prompt
  // is already gone and closes silently.
  const answerAuth = (body) => {
    if (!auth || pending.auth) return;
    setPending((p) => ({ ...p, auth: true }));
    setAuth((a) => (a ? { ...a, pass: '', err: '' } : a));
    api.browserAuth(b.id, { id: auth.id, ...body }).then((res) => {
      authAnswered.current = true;
      if (b.applyStatus) b.applyStatus(res); else b.reload();
    }).catch((e) => {
      if (e.status === 409) { authAnswered.current = true; setAuth(null); return; }
      setAuth((a) => (a ? { ...a, err: errorText(e) } : a));
    }).finally(() => setPending((p) => { const n = { ...p }; delete n.auth; return n; }));
  };
  const authHost = auth ? (() => { try { return new URL(auth.origin).hostname; } catch { return auth.origin; } })() : '';
  const authLogin = auth ? logins.find((l) => l.origin === auth.origin) || null : null;
  const fitting = mode === 'responsive';
  const followsPane = fitting && !!live.viewer && (!lease.controller || driving) && live.conn === 'open';
  useEffect(() => {
    const el = view.current;
    if (!followsPane || !el) return;
    let timer = 0, last = 0, sent = '';
    const ro = new ResizeObserver(([entry]) => {
      const width = Math.max(MIN_SIDE, Math.min(MAX_SIDE, Math.floor(entry.contentRect.width) - 2));
      const height = Math.max(MIN_SIDE, Math.min(MAX_SIDE, Math.floor(entry.contentRect.height) - 2));
      const key = `${width}x${height}`;
      clearTimeout(timer);
      if (key === sent || !entry.contentRect.width || !entry.contentRect.height) return;
      timer = setTimeout(() => {
        last = Date.now();
        sent = key;
        live.send({ type: 'fit', width, height });
      }, Math.max(0, FIT_INTERVAL_MS - (Date.now() - last)));
    });
    ro.observe(el);
    return () => { clearTimeout(timer); ro.disconnect(); };
  }, [followsPane, lease.controller, b.open, b.panel]);
  if (!b.panel) return null;
  if (!b.open) return html`<${BrowserStart} room=${r} browser=${b} />`;

  const device = st?.device || { width: page.width, height: page.height };
  const point = (e) => {
    const rect = img.current.getBoundingClientRect();
    return { x: ((e.clientX - rect.left) / rect.width) * device.width, y: ((e.clientY - rect.top) / rect.height) * device.height };
  };
  // onView places a rect in page CSS px over the live view.
  const onView = (box) => {
    if (!img.current || !view.current || !box) return null;
    const ir = img.current.getBoundingClientRect();
    const vr = view.current.getBoundingClientRect();
    const k = ir.width / (device.width || ir.width);
    return { left: ir.left - vr.left + box.x * k, top: ir.top - vr.top + box.y * k, width: box.width * k, height: box.height * k };
  };
  const chooseDevice = (v) => {
    if (native) { run('device', () => api.setBrowserDevice(b.id, v).then(() => b.reload())); return; }
    live.send({ type: 'emulate', preset: v });
  };
  const navigate = (to) => {
    setEditingUrl(false); typing.current?.focus({ preventScroll: true });
    // With no live socket the address bar navigates through the same POST
    // the start form uses; the native path answers it on the status route.
    if (native) { api.startBrowser(b.id, to).then(() => b.reload(), (e) => toast(errorText(e), 'error')); return; }
    live.send({ type: 'navigate', url: to });
  };
  const end = async () => {
    try { await api.closeBrowser(b.id); b.reload(); } catch (e) { toast(errorText(e), 'error'); }
  };
  // Tabs: the strip lists the server's tabs — the status route's under a
  // desktop lease, the live state's otherwise — or the one page when there
  // is a single session. Closing the only tab ends the session.
  const serverTabs = native ? b.tabs : st?.tabs;
  const tabs = tabsForStrip(serverTabs, page);
  const single = !serverTabs?.length;
  const linked = native || live.conn === 'open';
  // The login chip's saved-logins popover names the page's host.
  const pageHost = (() => { try { return new URL(page.url || '').host; } catch { return ''; } })();
  // The shell composites the tab the status marks active; with none, or
  // outside the desktop app, the panel body gets no slot at all.
  const activeTab = native ? (serverTabs || []).find((t) => t.active) || null : null;
  const nativeSlot = native && desktopShell ? activeTab : null;
  const newTab = async () => {
    try {
      await api.newBrowserTab(b.id);
      setTimeout(() => document.getElementById('browser-address')?.focus(), 0);
    } catch (e) { toast(errorText(e), 'error'); }
  };
  const selectTab = async (t) => {
    if (t.active || !t.id) return;
    try { await api.selectBrowserTab(b.id, t.id); } catch (e) { toast(errorText(e), 'error'); }
  };
  const closeTab = async (t) => {
    if (single) return end();
    try { await api.closeBrowserTab(b.id, t.id); } catch (e) { toast(errorText(e), 'error'); }
  };
  // Arrow keys move between tabs, as they do in a tab list.
  const tabKeys = (e) => {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
    const i = tabs.findIndex((t) => t.active);
    const next = tabs[(i + (e.key === 'ArrowRight' ? 1 : tabs.length - 1)) % tabs.length];
    if (next?.id) { e.preventDefault(); selectTab(next); document.getElementById('browser-tab-' + next.id)?.focus(); }
  };
  // Switching profile ends every tab in this one, so more than one asks first.
  const switchProfile = async (name) => {
    if (name === currentProfile) return;
    if (tabs.length > 1) {
      const others = tabs.length - 1;
      const yes = await askConfirm({ title: `Switch to ${name}?`, body: `Switching to ${name} closes the other ${others} tab${others === 1 ? '' : 's'}.`, confirm: 'Switch profile', danger: true });
      if (!yes) return;
    }
    // Under a lease the route answers the status; the pane applies it
    // like the other native REST actions. Chromedp keeps the socket's
    // state frame as its source.
    if (native) {
      run('profile', () => api.switchBrowserProfile(b.id, name).then((res) => {
        // The route answers {data: BrowserState} — the same state the
        // status read reports, wrapped like the other stateData routes.
        if (b.applyStatus) b.applyStatus(res.data); else b.reload();
      }));
      return;
    }
    try { await api.switchBrowserProfile(b.id, name); } catch (e) { toast(errorText(e), 'error'); }
  };
  const profileOptions = [...new Set([...(profiles || []).map((p) => p.name), currentProfile].filter(Boolean))].map((n) => ({ value: n, text: n }));
  // The identity notice is the chromedp pane's: under a lease it shows
  // when the profile carries identity settings or settings the runtime
  // cannot apply — the same copy either way. While the profile list is
  // still loading the notice waits rather than flash and retract.
  const profileEntry = native ? (profiles || []).find((p) => p.name === currentProfile) : null;
  const hasIdentity = !!(profileEntry?.settings?.userAgent || profileEntry?.settings?.locale || profileEntry?.settings?.timezone);
  const showIdentity = !native || (profiles !== null && (!profileEntry || hasIdentity || (profileEntry.notApplied || []).length > 0));
  const pointer = mark.on ? mark.pointer(point) : {
    onPointerDown: (e) => { if (!driving) return; e.preventDefault(); img.current.setPointerCapture(e.pointerId); typing.current?.focus({ preventScroll: true }); live.send({ type: 'down', ...point(e), button: BUTTON[e.button] || 'left', clickCount: e.detail || 1 }); },
    onPointerUp: (e) => { if (!driving) return; live.send({ type: 'up', ...point(e), button: BUTTON[e.button] || 'left', clickCount: e.detail || 1 }); },
    onPointerMove: (e) => {
      if (!driving || Date.now() - lastMove.current < 40) return;
      lastMove.current = Date.now();
      live.send({ type: 'move', ...point(e), buttons: e.buttons });
    },
    onWheel: (e) => { if (!driving) return; e.preventDefault(); live.send({ type: 'wheel', ...point(e), deltaX: e.deltaX, deltaY: e.deltaY }); },
    onContextMenu: (e) => { if (driving) e.preventDefault(); },
  };
  // Keys go to the page while driving: printable characters as text,
  // the rest (Enter, arrows, shortcuts) as key presses.
  const onKeyDown = (e) => {
    if (!driving || e.isComposing) return;
    // Ctrl/Cmd+V must reach the paste event; preventing default here would
    // make the remote page paste this WebView's empty clipboard instead.
    if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === 'v') return;
    if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) return; // arrives as input
    e.preventDefault();
    live.send({ type: 'key', key: e.key, modifiers: MOD(e) });
  };
  const onInput = (e) => { if (driving && e.target.value) live.send({ type: 'text', text: e.target.value }); e.target.value = ''; };
  const onPaste = async (e) => {
    if (!driving) return;
    e.preventDefault();
    const plan = pastePlan(e.clipboardData);
    if (plan.tooLarge) { toast('That paste is too large: at most 4 files and 20 MB total.', 'error'); return; }
    if (plan.text) { live.send({ type: 'text', text: plan.text }); return; }
    if (!plan.files) return;
    try {
      const files = await Promise.all(plan.files.map(async (f) => ({ name: f.name || 'paste', mime: f.type || 'application/octet-stream', data: await base64(f) })));
      live.send({ type: 'paste_files', files });
      toast(`Pasted ${files.length} file${files.length === 1 ? '' : 's'}`);
    } catch {
      toast('The pasted files could not be read.', 'error');
    }
  };

  return html`<div class="browser-split-view relative flex-1 min-h-0 flex flex-col">
    ${currentProfile && !identitySeen && showIdentity && html`<div class="flex items-center gap-2 px-3 py-1.5 border-b border-line bg-raised/40 text-[12px] shrink-0">
      <span class="flex-1 min-w-0 text-muted">${BROWSER_IDENTITY}</span>
      <button type="button" class="h-6 px-2 rounded-md text-muted hover:bg-hover shrink-0" onClick=${dismissIdentity}>Dismiss</button>
    </div>`}
    <div role="tablist" aria-label="Browser tabs" onKeyDown=${tabKeys}
      class="browser-tabs flex items-end gap-1 px-2 pt-1.5 border-b border-line shrink-0 overflow-x-auto min-w-0">
      ${tabs.map((t) => {
        const label = tabLabel(t);
        // A tab with no server id — the synthesized single-tab row — is
        // never draggable and offers no reference action: the send could
        // not resolve it.
        const body = html`
          <button type="button" id=${t.id ? 'browser-tab-' + t.id : undefined} role="tab" aria-selected=${!!t.active} tabIndex=${t.active ? 0 : -1}
            title=${label} disabled=${!linked} onClick=${() => selectTab(t)} class="min-w-0 truncate text-left disabled:opacity-60">${label}</button>
          ${t.id && html`<${TabMenu} candidate=${browserTabCandidate(t)} active=${!!t.active} />`}
          ${t.active && html`<button type="button" aria-label=${'Close ' + label} title="Close this tab" disabled=${!linked} onClick=${() => closeTab(t)}
            class="ml-1 size-5 rounded hover:bg-hover inline-flex items-center justify-center disabled:opacity-50"><${Icon} name="x" size=${11} /></button>`}
          ${!t.active && t.id && html`<button type="button" aria-label=${'Close ' + label} title="Close this tab" disabled=${!linked} onClick=${() => closeTab(t)}
            class="ml-1 size-5 rounded hover:bg-hover inline-flex items-center justify-center opacity-0 group-hover:opacity-100 focus-visible:opacity-100 disabled:opacity-50"><${Icon} name="x" size=${11} /></button>`}`;
        const cls = cx('group flex items-center shrink-0 max-w-[180px] h-7 rounded-t-md border border-b-0 pl-2.5 pr-1 text-[12px]',
          t.active ? 'bg-panel border-line text-fg' : 'border-transparent text-muted hover:bg-hover');
        return t.id
          ? html`<${ReferenceSource} key=${t.id} candidate=${browserTabCandidate(t)} class=${cls}>${body}</${ReferenceSource}>`
          : html`<div key="page" class=${cls}>${body}</div>`;
      })}
      <button type="button" aria-label="New tab" title="New tab" disabled=${!linked} onClick=${newTab}
        class="h-7 px-2 mb-0.5 rounded-md text-[13px] text-muted hover:text-fg hover:bg-hover shrink-0 disabled:opacity-50">+</button>
    </div>
    <div class="browser-toolbar relative flex items-center gap-1 px-2 h-10 border-b border-line shrink-0">
      <${IconButton} icon="arrowLeft" size=${15} label="Back"
        disabled=${native ? !!pending.back : !driving}
        onClick=${() => native ? run('back', () => api.browserHistoryStep(b.id, -1).then(() => b.reload())) : live.send({ type: 'back' })} />
      <${IconButton} icon="arrowLeft" size=${15} label="Forward" class="rotate-180"
        disabled=${native ? !!pending.forward : !driving}
        onClick=${() => native ? run('forward', () => api.browserHistoryStep(b.id, 1).then(() => b.reload())) : live.send({ type: 'forward' })} />
      <${IconButton} icon=${page.loading ? 'x' : 'refresh'} size=${15} label=${page.loading ? 'Stop loading' : 'Reload'}
        disabled=${native ? !!pending[page.loading ? 'stop' : 'reload'] : !driving}
        onClick=${() => {
          if (!native) { live.send({ type: page.loading ? 'stop' : 'reload' }); return; }
          run(page.loading ? 'stop' : 'reload', () => (page.loading ? api.browserStop(b.id) : api.browserReload(b.id)).then(() => b.reload()));
        }} />
      ${page.loading && html`<span class="browser-loading" aria-hidden="true"></span>`}
      <form noValidate class="flex-1 min-w-0 flex items-center gap-1 h-7 rounded-md bg-raised border border-line px-1" onSubmit=${(e) => { e.preventDefault(); navigate(url); }}>
        <${SiteChip} url=${page.url} cert=${cert} certCode=${certCode} certError=${certError} certBusy=${!!pending.certificate} onTrust=${trustCert} />
        <${AddressInput} id="browser-address" value=${url} readOnly=${!native && !driving} aria-label="Address" profile=${currentProfile}
          onFocus=${() => (driving || native) && setEditingUrl(true)} onBlur=${() => setEditingUrl(false)} onInput=${setUrl}
          onGo=${(u) => { setUrl(u); navigate(u); }}
          class=${cx('w-full h-6 px-1.5 text-[12px] font-mono outline-none bg-transparent border-0', !(driving || native) && 'text-faint')} />
        <${LoginChip} offer=${offer} logins=${logins} host=${pageHost} profile=${currentProfile} canType=${native || driving}
          offerBusy=${!!pending.loginOffer} autofillBusy=${!!pending.autofill} onDecide=${decideOffer} onAutofill=${fillLogin} />
      </form>
      ${!!r.id && (!native || ann) && html`<button type="button" aria-label="Annotate" aria-pressed=${native ? annArmed : mark.on}
        disabled=${native ? !!pending.annotateMode : (live.conn !== 'open' || !!st?.recording)}
        title=${native ? (annArmed ? 'Click an element in the page to annotate it' : 'Annotate marks the page for your next message')
          : (st?.recording ? 'Stop recording to annotate' : 'Mark elements, regions or the page for your next message')}
        onClick=${() => native ? setAnnotateMode(!annArmed) : mark.set(!mark.on)}
        class=${cx('h-6 px-2 rounded-md border inline-flex items-center gap-1 disabled:opacity-50 shrink-0', (native ? annArmed : mark.on) ? 'border-accent bg-accent/15 text-accent' : 'border-line hover:bg-hover')}>
        <${Icon} name="pin" size=${12} /><span class="browser-tool-label">Annotate</span></button>`}
      ${native && ann && !!r.id && annArmed && !mark.picking && html`<button type="button" class="h-6 px-2 rounded-md border border-line hover:bg-hover disabled:opacity-50 shrink-0" disabled=${mark.picking || !!mark.pending}
        onClick=${() => mark.pickNative({ kind: 'page' })} title="Annotate the whole page">Whole page</button>`}
      ${native && ann && !!r.id && mark.picking && html`<span class="text-muted text-[12px] shrink-0">Marking…</span>`}
      ${!rec && !!r.id && html`<button type="button" aria-label="Record" disabled=${mark.on || (native && !!pending.recording)} title=${mark.on ? 'Stop annotating to record' : ''}
        onClick=${() => native ? recordAct('start') : live.send({ type: 'record' })}
        class="h-6 px-2 rounded-md border border-line hover:bg-hover inline-flex items-center gap-1.5 disabled:opacity-50 shrink-0">
        <span class="size-2 rounded-full bg-bad"></span><span class="browser-tool-label">Record</span></button>`}
      <${BrowserOptionsMenu} room=${r} rec=${rec} mode=${mode}
        profileDisabled=${!linked || !!pending.profile} deviceDisabled=${native ? (!mode || !!pending.device) : (!driving || live.conn !== 'open' || !mode)}
        currentProfile=${currentProfile} profileOptions=${profileOptions}
        consoleOpen=${consoleOpen} onConsole=${() => setConsoleOpen(!consoleOpen)}
        onProfile=${switchProfile} onDevice=${chooseDevice} onEnd=${end} />
    </div>
    ${!native && html`<div class="flex items-center gap-2 px-3 py-1.5 border-b border-line text-[12px] shrink-0">
      <span class=${cx('size-1.5 rounded-full', live.conn === 'open' ? 'bg-ok' : 'bg-warn')}></span>
      <span class="flex-1 min-w-0 truncate text-muted">
        ${live.conn !== 'open' ? 'Connecting…' : mark.on ? (mark.picking ? 'Marking…' : 'Click an element or drag a region to annotate it. Esc to stop.') : lease.agentLock ? 'The agent locked input while it works.' : driving ? 'You are driving. Keys and clicks go to the page.' : lease.controller ? 'Someone else took over.' : 'Watching. Take over to click and type.'}
      </span>
      ${mark.on && html`<button type="button" class="h-6 px-2 rounded-md border border-line hover:bg-hover disabled:opacity-50 shrink-0" disabled=${mark.picking || !!mark.pending}
        onClick=${mark.page} title="Annotate the whole page">Whole page</button>`}
      ${mark.on ? null : driving
        ? html`<button type="button" class="h-6 px-2 rounded-md border border-line hover:bg-hover shrink-0" onClick=${() => live.send({ type: 'release' })}>Release</button>`
        : html`<button type="button" class="h-6 px-2 rounded-md bg-accent text-accent-fg hover:opacity-90 shrink-0" onClick=${() => live.send({ type: 'takeover' })}>Take over</button>`}
    </div>`}
    ${rec && html`<${RecordingBar} rec=${rec} send=${live.send} act=${native ? recordAct : null} busy=${!!pending.recording} />`}
    ${authTimeout && html`<div class="flex items-center px-3 py-1.5 border-b border-line text-[12px] shrink-0" role="status">
      <span class="flex-1 min-w-0 text-muted">The sign-in prompt timed out. Reload the page to try again.</span>
    </div>`}
    <div class="relative flex-1 min-h-0 min-w-0 flex flex-col">
      ${nativeSlot && html`<div data-native-browser-slot data-conversation-id=${b.id} data-tab-id=${nativeSlot.id} class="flex-1 min-h-0 min-w-0 ml-2"></div>`}
      ${native && !nativeSlot && html`<div class="flex-1 min-h-0 grid place-items-center w-full">${!desktopShell && html`<span class="text-muted text-[13px]">This browser runs in NusaShell Desktop.</span>`}</div>`}
      ${!native && html`<div ref=${view} class=${cx('flex-1 min-h-0 flex items-center justify-center bg-raised/40 relative overflow-hidden', fitting ? 'p-0' : 'p-3')}>
        ${live.frame
          ? html`<img ref=${img} src=${live.frame} alt=${'Live view of ' + (page.title || page.url || 'the browser')} draggable="false" ...${pointer}
              class=${cx('max-w-full max-h-full border bg-white select-none touch-none', !fitting && 'rounded-lg', mark.on ? 'border-accent cursor-crosshair' : driving ? 'border-accent cursor-default' : 'border-line')} />`
          : html`<span class="text-muted text-[13px]">Waiting for the first frame…</span>`}
        ${mark.on && html`<${MarkOverlay} mark=${mark} onView=${onView} room=${r} />`}
        ${live.frame && st?.agentPointer && html`<${AgentPointer} pointer=${st.agentPointer} onView=${onView} />`}
        <textarea ref=${typing} aria-label="Type into the page" autocomplete="off" autocapitalize="off" spellcheck="false"
          onKeyDown=${onKeyDown} onInput=${onInput} onPaste=${onPaste}
          class="absolute left-0 bottom-0 w-px h-px opacity-0 pointer-events-none"></textarea>
      </div>`}
      ${cert && !certHidden && html`<${CertificateCard} cert=${cert} code=${certCode} error=${certError} busy=${!!pending.certificate}
        onTrust=${trustCert} onDismiss=${() => setCertDismissed({ host: cert.host, code: cert.code })} />`}
      ${auth && html`<${SignInCard} auth=${auth} busy=${!!pending.auth} host=${authHost} login=${authLogin}
        onAnswer=${answerAuth} onPatch=${(patch) => setAuth((a) => (a ? { ...a, ...patch } : a))} />`}
    </div>
    ${consoleOpen && html`<${ConsolePanel} id=${b.id} page=${page} onClose=${() => setConsoleOpen(false)} />`}
  </div>`;
}

// SiteChip is the address bar's left chip: the page's security state read
// only from page.url's scheme and host and the certificate the status
// carries — nothing else is inferred. Its site-information popover never
// opens on its own.
function SiteChip({ url, cert, certCode, certError, certBusy, onTrust }) {
  let proto = '', host = '';
  try { const u = new URL(url || ''); proto = u.protocol; host = u.host; } catch { /* no chip */ }
  const kind = cert ? 'cert' : proto === 'http:' ? 'http' : proto === 'https:' ? 'https' : null;
  const [open, setOpen] = usePopoverOpen(!!kind);
  if (!kind) return null;
  const title = host || (kind === 'cert' ? cert.host : '');
  return html`<span class="relative shrink-0">
    <button type="button" onClick=${() => setOpen(!open)}
      aria-label=${kind === 'https' ? 'View site information' : 'Not secure, view site information'}
      class=${cx('h-5 px-1.5 rounded-md inline-flex items-center justify-center gap-1 text-[11px] font-medium hover:bg-hover', kind === 'cert' ? 'text-bad' : 'text-muted')}>
      ${kind === 'https' ? html`<${Icon} name="lock" size=${11} />` : 'Not secure'}
    </button>
    <${Popover} open=${open} onClose=${() => setOpen(false)} label="Site information" placement="bottom-start" layer="top" class="w-64 p-0">
      <div class="px-3 py-2.5 flex flex-col gap-1">
        <div class="text-[13px] font-medium truncate">${title}</div>
        ${kind === 'https' && html`<div class="text-[12px] text-muted">Connection is secure</div>`}
        ${kind === 'http' && html`<div class="text-[12px] text-muted">Connection is not secure</div>
          <div class="text-[12px] text-muted">Don't enter passwords or other sensitive information on this site.</div>`}
        ${kind === 'cert' && html`<div class="text-[12px] font-medium text-bad">Certificate not trusted</div>
          <div class="text-[12px] text-muted">${cert.host} uses a certificate this browser does not trust (${certCode}). Trust it only if you know this server.</div>
          ${certError && html`<${ErrorBlock} class="mt-1" title="The certificate was not trusted" message=${certError} />`}
          <div class="mt-1.5"><button type="button" disabled=${certBusy}
            onClick=${onTrust}
            class="h-7 px-2.5 rounded-md bg-accent text-accent-fg text-[12px] font-medium disabled:opacity-50">Trust and reload</button></div>`}
      </div>
    </${Popover}>
  </span>`;
}

// LoginChip is the address bar's right chip: the save-login offer as an
// accent pill, or the key that opens the page's saved logins. It shows
// only while the thread can type into the page, and its popovers never
// open on their own.
function LoginChip({ offer, logins, host, profile, canType, offerBusy, autofillBusy, onDecide, onAutofill }) {
  const show = canType && (!!offer || logins.length > 0);
  const [open, setOpen] = usePopoverOpen(show);
  if (!show) return null;
  let offerHost = '';
  try { offerHost = new URL(offer?.origin || '').host || offer?.origin || ''; } catch { offerHost = offer?.origin || ''; }
  return html`<span class="relative shrink-0">
    ${offer
      ? html`<button type="button" onClick=${() => setOpen(!open)} aria-label="Save login?"
        class="h-5 px-1.5 rounded-md inline-flex items-center gap-1 text-[11px] font-medium bg-accent/15 text-accent hover:bg-accent/25">
        <${Icon} name="key" size=${11} /> Save login?</button>`
      : html`<button type="button" onClick=${() => setOpen(!open)} aria-label="Saved logins"
        class="h-5 px-1 rounded-md inline-flex items-center justify-center text-muted hover:bg-hover hover:text-fg">
        <${Icon} name="key" size=${12} /></button>`}
    <${Popover} open=${open} onClose=${() => setOpen(false)}
      label=${offer ? 'Save this login?' : `Saved logins for ${host}`} placement="bottom-end" layer="top" class="w-64 py-1">
      ${offer
        ? html`<div class="px-3 pt-2.5 pb-1 flex flex-col gap-0.5">
            <div class="text-[13px] font-medium">Save this login?</div>
            <div class="text-[12px] truncate">${offer.username ? `${offer.username} · ${offerHost}` : offerHost}</div>
            <div class="text-[12px] text-muted">Saved in the ${profile} profile.</div>
          </div>
          <div class="flex justify-end gap-2 px-3 pb-2.5 pt-1.5">
            <button type="button" disabled=${offerBusy} onClick=${() => { setOpen(false); onDecide(false); }}
              class="h-7 px-2.5 rounded-md text-[12px] text-muted hover:bg-hover disabled:opacity-50">Not now</button>
            <button type="button" disabled=${offerBusy} onClick=${() => { setOpen(false); onDecide(true); }}
              class="h-7 px-2.5 rounded-md bg-accent text-accent-fg text-[12px] font-medium disabled:opacity-50">Save login</button>
          </div>`
        : html`<div class="px-3 pt-2 pb-1 text-[13px] font-medium">Saved logins for ${host}</div>
          <div class="flex flex-col">
            ${logins.map((l) => html`<div key=${l.id} class="flex items-center gap-2 px-3 py-1.5">
              <span class="flex-1 min-w-0 truncate text-[12px]">${l.username || '(no username)'}</span>
              <button type="button" disabled=${autofillBusy} onClick=${() => { setOpen(false); onAutofill(l.id); }}
                class="h-6 px-2 rounded-md text-[12px] text-muted hover:bg-hover disabled:opacity-50 shrink-0">Fill</button>
            </div>`)}
          </div>`}
    </${Popover}>
  </span>`;
}

// BrowserOptionsMenu is the toolbar's ⋯ menu: the session's profile and
// device as radio groups, the console toggle, the recordings popover,
// and End session. Profile and device picks keep the selects' old
// disabled rules; Custom stays listed only while it is the mode, and is
// never selectable.
function BrowserOptionsMenu({ room: r, rec, mode, profileDisabled, deviceDisabled, currentProfile, profileOptions, consoleOpen, onConsole, onProfile, onDevice, onEnd }) {
  const [menuOpen, setMenuOpen] = useState(false);
  const [recOpen, setRecOpen] = useState(false);
  const item = 'w-full flex items-center gap-2 px-3 h-9 text-left text-[13px] hover:bg-hover disabled:opacity-50 disabled:hover:bg-transparent';
  const pick = (close, fn) => () => { close(); fn(); };
  const radio = (o, fn) => html`<button type="button" role="menuitemradio" aria-checked=${o.checked} disabled=${o.disabled}
    onClick=${pick(() => setMenuOpen(false), () => fn(o.value))} class=${item}>
    <span class="w-4 shrink-0 flex justify-center">${o.checked && html`<${Icon} name="check" size=${13} />`}</span>
    <span class="truncate">${o.text}</span></button>`;
  const deviceItems = [
    ...(mode === 'custom' ? [{ value: 'custom', text: 'Custom', checked: true, disabled: true }] : []),
    ...(mode === '' ? [{ value: '', text: 'Loading device…', checked: false, disabled: true }] : []),
    ...DEVICES.map((d) => ({ value: d.value, text: d.text, checked: mode === d.value, disabled: deviceDisabled })),
  ];
  return html`<span class="relative shrink-0">
    <${IconButton} icon="more" size=${15} label="Browser options" onClick=${() => { setRecOpen(false); setMenuOpen(!menuOpen); }} />
    <${Popover} open=${menuOpen} onClose=${() => setMenuOpen(false)} label="Browser options" placement="bottom-end" layer="top" class="w-60 py-1">
      <div role="menu">
        ${profileOptions.length > 0 && html`<div role="group" aria-label="Profile">
          <div class="px-3 pt-2 pb-1 text-[11px] font-medium uppercase tracking-wide text-faint">Profile</div>
          ${profileOptions.map((o) => radio({ value: o.value, text: o.text, checked: o.value === currentProfile, disabled: profileDisabled }, onProfile))}
        </div>`}
        <div role="group" aria-label="Device">
          <div class="px-3 pt-2 pb-1 text-[11px] font-medium uppercase tracking-wide text-faint">Device</div>
          ${deviceItems.map((o) => radio(o, onDevice))}
        </div>
        <button type="button" role="menuitem" onClick=${pick(() => setMenuOpen(false), onConsole)} class=${item}>
          <span class="w-4 shrink-0"></span><span>${consoleOpen ? 'Hide console' : 'Show console'}</span></button>
        ${r.id && html`<button type="button" role="menuitem" onClick=${() => { setMenuOpen(false); setRecOpen(true); }} class=${item}>
          <span class="w-4 shrink-0"></span><span>Recordings…</span></button>`}
        <div role="separator" class="my-1 border-t border-line"></div>
        <button type="button" role="menuitem" onClick=${pick(() => setMenuOpen(false), onEnd)} class=${cx(item, 'text-bad')}>
          <span class="w-4 shrink-0"></span><span>End session</span></button>
      </div>
    </${Popover}>
    ${r.id && html`<${Popover} open=${recOpen} onClose=${() => setRecOpen(false)} label="Recordings" placement="bottom-end" layer="top" class="w-72 py-1">
      <div class="px-3 pt-2 pb-1 text-[13px] font-medium">Recordings</div>
      <${RecordingList} room=${r} rec=${rec} onDone=${() => setRecOpen(false)} />
    </${Popover}>`}
  </span>`;
}

// RecordingList is the ⋯ menu's recordings popover body: the thread's
// finished recordings, each opening its summary or attaching to the next
// message. It loads when the popover mounts and refreshes while a
// recording's status moves.
function RecordingList({ room: r, rec, onDone }) {
  const [list, setList] = useState(null);
  useEffect(() => {
    let live = true;
    api.recordings(r.id).then((res) => { if (live) setList(res.data || []); }, () => { if (live) setList([]); });
    return () => { live = false; };
  }, [r.id, rec?.status]);
  const done = (list || []).filter((x) => x.status === 'completed' || x.status === 'interrupted');
  if (list === null) return html`<div class="px-3 py-2 text-[12px] text-muted">Loading…</div>`;
  if (!done.length) return html`<div class="px-3 py-2 text-[12px] text-faint">No recordings yet</div>`;
  return html`<div class="flex flex-col pb-1">${done.map((x) => html`<div key=${x.id} class="flex items-center gap-2 px-3 py-1.5">
    <span class="flex-1 min-w-0 truncate text-[12px] text-muted">${new Date(x.createdAt).toLocaleString()} · ${x.counts?.events || 0} events${x.status === 'interrupted' ? ' · cut off' : ''}</span>
    <button type="button" class="h-6 px-2 rounded-md text-[12px] text-muted hover:bg-hover shrink-0"
      onClick=${() => openPreview(api.recordingSummaryURL(r.id, x.id), 'Recording summary.txt')}>Open summary</button>
    <button type="button" class="h-6 px-2 rounded-md text-[12px] text-muted hover:bg-hover shrink-0"
      onClick=${() => {
        r.recording = { id: x.id, status: x.status || '', label: 'Recording ' + new Date(x.createdAt || 0).toLocaleString() };
        toast('Recording attached to your next message.', 'info');
        emit();
        onDone?.();
      }}>Attach</button>
  </div>`)}</div>`;
}

// SignInCard is the HTTP sign-in prompt as a card over the page area —
// panel-scoped, not the app-wide dialog. Esc cancels like Cancel, Enter
// in the form submits, and every answer clears the password.
function SignInCard({ auth, busy, host, login, onAnswer, onPatch }) {
  const userRef = useRef();
  // A new prompt id earns one focus on the username field — polls of the
  // same prompt never pull focus back, and Esc reaches the card's own
  // keydown from there.
  useEffect(() => { userRef.current?.focus({ preventScroll: true }); }, [auth.id]);
  const submit = (e) => {
    e.preventDefault();
    if (busy || !auth.user || !auth.pass) return;
    onAnswer({ username: auth.user, password: auth.pass, save: auth.save });
  };
  return html`<div class="absolute inset-0 z-20 flex items-center justify-center bg-black/40 p-4"
    onKeyDown=${(e) => { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); onAnswer({ cancel: true }); } }}>
    <div role="dialog" aria-modal="true" aria-label=${'Sign in to ' + host}
      class="w-full max-w-sm rounded-2xl border border-line bg-panel shadow-pop p-5 flex flex-col gap-3">
      <h2 class="text-[15px] font-semibold">Sign in to ${host}</h2>
      <p class="text-[13px] text-muted">${auth.realm ? auth.realm + ' asks for a username and password.' : 'This site asks for a username and password.'}</p>
      ${auth.origin.startsWith('http:') && html`<p class="text-[12px] text-muted">Your connection to this site is not private.</p>`}
      ${auth.err && html`<p class="text-[12px] text-bad" role="alert">${auth.err}</p>`}
      ${login && html`<${Button} kind="primary" class="self-start" disabled=${busy} onClick=${() => onAnswer({ loginId: login.id })}>Use saved login · ${login.username || '(no username)'}</${Button}>`}
      <form noValidate onSubmit=${submit} class="flex flex-col gap-3">
        <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">Username</span>
          <input ref=${userRef} class=${inputCls} type="text" autocomplete="username" value=${auth.user} disabled=${busy}
            onInput=${(e) => onPatch({ user: e.target.value })} /></label>
        <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">Password</span>
          <span class="relative block">
            <input class=${cx(inputCls, 'pr-8')} type=${auth.showPass ? 'text' : 'password'} autocomplete="off" value=${auth.pass} disabled=${busy}
              onInput=${(e) => onPatch({ pass: e.target.value })} />
            <button type="button" aria-label=${auth.showPass ? 'Hide password' : 'Show password'} disabled=${busy}
              onClick=${() => onPatch({ showPass: !auth.showPass })}
              class="absolute right-1.5 top-1/2 -translate-y-1/2 size-6 rounded inline-flex items-center justify-center text-muted hover:text-fg hover:bg-hover">
              <${Icon} name=${auth.showPass ? 'eyeOff' : 'eye'} size=${14} /></button>
          </span></label>
        <${Checkbox} checked=${auth.save} onChange=${(v) => onPatch({ save: v })}>Save this login</${Checkbox}>
        <div class="flex justify-end gap-2">
          <${Button} kind="ghost" disabled=${busy} onClick=${() => onAnswer({ cancel: true })}>Cancel</${Button}>
          <${Button} kind="primary" type="submit" disabled=${busy || !auth.user || !auth.pass}>Sign in</${Button}>
        </div>
      </form>
    </div>
  </div>`;
}

// CertificateCard is the untrusted-certificate prompt as a card over the
// page area, native lease only — the status's certificate field is its
// only input. Dismiss hides it for the same host and code; the site chip
// still offers Trust and reload.
function CertificateCard({ cert, code, error, busy, onTrust, onDismiss }) {
  return html`<div class="absolute inset-0 z-20 flex items-center justify-center bg-black/40 p-4">
    <div role="dialog" aria-modal="true" aria-label="Your connection is not private"
      class="w-full max-w-sm rounded-2xl border border-line bg-panel shadow-pop p-5 flex flex-col gap-3">
      <h2 class="text-[15px] font-semibold">Your connection is not private</h2>
      <p class="text-[13px] text-muted">${cert.host} uses a certificate this browser does not trust (${code}). Trust it only if you know this server.</p>
      ${error && html`<${ErrorBlock} title="The certificate was not trusted" message=${error} />`}
      <div class="flex justify-end gap-2">
        <${Button} kind="ghost" onClick=${onDismiss}>Dismiss</${Button}>
        <${Button} kind="primary" disabled=${busy} onClick=${onTrust}>Trust and reload</${Button}>
      </div>
    </div>
  </div>`;
}

// AgentPointer shows where the agent acts in the live view, as a cursor
// labeled "Agent". It appears with each action and fades when the agent
// has been still for a few seconds.
const POINTER_SHOWN_MS = 3500;
const ACTION_LABEL = { click: 'Agent clicks', hover: 'Agent points', scroll: 'Agent scrolls' };
// TabMenu is the tab's "more": the shared ReferenceMenuItem for the page the
// strip shows. The reveal rides the button's own opacity — the popover is its
// sibling, so an open menu never fades with the tab's hover.
function TabMenu({ candidate, active }) {
  const [open, setOpen] = useState(false);
  return html`<span class="relative ml-1 shrink-0">
    <${IconButton} icon="more" size=${11} label="Tab actions"
      class=${cx('size-5', !active && 'opacity-0 group-hover:opacity-100 focus-visible:opacity-100 [@media(pointer:coarse)]:opacity-100')}
      onClick=${(e) => { e.stopPropagation(); setOpen(!open); }} />
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="bottom-end" label="Tab actions" class="sm:w-52 py-1">
      <${ReferenceMenuItem} candidate=${candidate} onDone=${() => setOpen(false)} />
    </${Popover}>
  </span>`;
}

function AgentPointer({ pointer: p, onView }) {
  const [shown, setShown] = useState(0);
  useEffect(() => {
    if (!p) return;
    setShown(p.seq);
    const t = setTimeout(() => setShown(0), POINTER_SHOWN_MS);
    return () => clearTimeout(t);
  }, [p?.seq]);
  const at = p && onView({ x: p.x, y: p.y, width: 0, height: 0 });
  if (!at) return null;
  return html`<div class="agent-pointer" style=${{ left: at.left + 'px', top: at.top + 'px', opacity: shown === p.seq ? 1 : 0 }} aria-hidden="true">
    ${p.action === 'click' && shown === p.seq && html`<span key=${p.seq} class="ring"></span>`}
    <svg width="20" height="22" viewBox="0 0 20 22" class="block drop-shadow" style="margin:-2px 0 0 -2px">
      <path d="M2 2 L2 18 L6.5 13.8 L9.6 20.5 L12.6 19.2 L9.6 12.6 L16 12.6 Z" fill="var(--accent)" stroke="white" stroke-width="1.6" stroke-linejoin="round" />
    </svg>
    <span class="absolute left-4 top-5 whitespace-nowrap rounded-md bg-accent text-accent-fg text-[11px] font-medium px-1.5 py-0.5 shadow-pop">${ACTION_LABEL[p.action] || 'Agent'}</span>
  </div>`;
}

// ConsolePanel is the page's console: what it logged and threw since it
// loaded, and a prompt that runs JavaScript in it. A new page starts a new
// log; what the owner ran stays until they clear it.
const LEVEL_CLASS = { error: 'text-bad bg-bad/5', warn: 'text-warn bg-warn/5', result: 'text-fg', input: 'text-muted' };
function ConsolePanel({ id, page, onClose }) {
  const [logged, setLogged] = useState([]);
  const [ran, setRan] = useState([]);
  const [since, setSince] = useState(0);
  const [error, setError] = useState('');
  const [script, setScript] = useState('');
  const [running, setRunning] = useState(false);
  const typed = useRef({ list: [], at: -1 });
  const list = useRef();
  const stick = useRef(true);
  useEffect(() => {
    let live = true;
    const read = () => api.browserConsole(id).then(
      (res) => { if (live) { setLogged((x) => (same(x, res.data || []) ? x : res.data || [])); setError(''); } },
      (e) => { if (live) setError(errorText(e)); });
    read();
    const t = setInterval(read, 2000);
    return () => { live = false; clearInterval(t); };
  }, [id, page.url]);
  const lines = [...logged.filter((l) => l.ts > since), ...ran].sort((a, b) => a.ts - b.ts);
  useEffect(() => { if (stick.current && list.current) list.current.scrollTop = list.current.scrollHeight; }, [lines.length]);
  const run = async () => {
    const expr = script.trim();
    if (!expr || running) return;
    const h = typed.current;
    if (h.list.at(-1) !== expr) h.list.push(expr);
    h.at = -1;
    setScript('');
    setRunning(true);
    const at = Date.now();
    let line;
    try {
      const res = await api.browserEval(id, expr);
      line = { level: 'result', text: JSON.stringify(res.value, null, 2) ?? 'undefined' };
    } catch (e) {
      line = { level: 'error', text: errorText(e) };
    }
    // The answer comes after what the script logged while it ran.
    line.ts = Math.max(Date.now(), at + 1);
    stick.current = true;
    setRan((x) => [...x, { level: 'input', text: expr, ts: at }, line]);
    setRunning(false);
  };
  const onKeyDown = (e) => {
    if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); run(); return; }
    const h = typed.current;
    // Up and Down walk what was run before, from a one-line prompt.
    if ((e.key === 'ArrowUp' || e.key === 'ArrowDown') && !script.includes('\n') && h.list.length) {
      e.preventDefault();
      h.at = e.key === 'ArrowUp' ? (h.at < 0 ? h.list.length - 1 : Math.max(0, h.at - 1)) : (h.at < 0 ? -1 : h.at + 1);
      if (h.at >= h.list.length) h.at = -1;
      setScript(h.at < 0 ? '' : h.list[h.at]);
    }
  };
  return html`<section aria-label="Console" class="browser-console shrink-0 h-[40%] min-h-36 max-h-80 flex flex-col border-t border-line bg-panel">
    <div class="flex items-center gap-2 h-8 px-3 border-b border-line shrink-0 text-[12px]">
      <${Icon} name="terminal" size=${13} class="text-muted" />
      <span class="font-medium">Console</span>
      <span class="text-faint truncate min-w-0 flex-1">${error || (lines.length ? '' : 'Nothing logged on this page yet')}</span>
      <button type="button" class="h-6 px-2 rounded-md text-muted hover:text-fg hover:bg-hover" title="Clear what is shown"
        onClick=${() => { setSince(Date.now()); setRan([]); }}>Clear</button>
      <${IconButton} icon="x" size=${14} label="Close the console" onClick=${onClose} />
    </div>
    <div ref=${list} role="log" aria-live="polite" class="flex-1 min-h-0 overflow-y-auto font-mono text-[12px] leading-[1.45]"
      onScroll=${(e) => { const el = e.currentTarget; stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 8; }}>
      ${lines.map((l, i) => html`<div key=${i} class=${cx('flex gap-2 px-3 py-0.5 border-b border-line/50', LEVEL_CLASS[l.level] || 'text-fg')}>
        <span class="w-3 shrink-0 text-faint select-none">${l.level === 'input' ? '›' : l.level === 'result' ? '‹' : ''}</span>
        <pre class="flex-1 min-w-0 whitespace-pre-wrap break-words m-0 font-[inherit]">${l.text}</pre>
      </div>`)}
    </div>
    <div class="flex items-start gap-2 px-3 py-1.5 border-t border-line shrink-0">
      <span class="text-accent font-mono text-[12px] leading-6 select-none">›</span>
      <textarea value=${script} rows=${Math.min(6, script.split('\n').length)} aria-label="Run JavaScript in the page" placeholder="Run JavaScript in the page — Enter runs, Shift+Enter adds a line"
        spellcheck="false" autocomplete="off" autocapitalize="off" onInput=${(e) => setScript(e.target.value)} onKeyDown=${onKeyDown}
        class="flex-1 min-w-0 resize-none bg-transparent outline-none font-mono text-[12px] leading-6 placeholder:text-faint"></textarea>
      ${running && html`<span class="text-[11px] text-muted leading-6">Running…</span>`}
    </div>
  </section>`;
}

// RecordingBar is the row a live recording earns: its status, pause or
// resume, and stop. It renders only while `rec` is set — the idle Record
// button lives in the toolbar and the finished recordings in the ⋯
// menu's Recordings popover. `send` carries the live socket's frames
// (chromedp); `act` is the native lease's REST verb — the route answers
// the status read, and `busy` disables the controls while one call is in
// flight.
function RecordingBar({ rec, send, act, busy }) {
  const off = !!act && !!busy;
  const press = (verb, frame) => (act ? act(verb) : send(frame));
  return html`<div class="flex items-center gap-2 px-3 py-1.5 border-b border-line text-[12px] shrink-0">
    <span class=${cx('size-2 rounded-full', rec.status === 'recording' ? 'bg-bad animate-pulse' : 'bg-warn')}></span>
    <span class="flex-1 min-w-0 truncate">${rec.status === 'recording' ? 'Recording this tab' : 'Recording paused'}</span>
    ${rec.status === 'recording'
      ? html`<button type="button" class="h-6 px-2 rounded-md border border-line hover:bg-hover disabled:opacity-50 shrink-0" disabled=${off} onClick=${() => press('pause', { type: 'pause_recording' })}>Pause</button>`
      : html`<button type="button" class="h-6 px-2 rounded-md border border-line hover:bg-hover disabled:opacity-50 shrink-0" disabled=${off} onClick=${() => press('resume', { type: 'resume_recording' })}>Resume</button>`}
    <button type="button" class="h-6 px-2 rounded-md border border-line hover:bg-hover disabled:opacity-50 shrink-0" disabled=${off} onClick=${() => press('stop', { type: 'stop_recording' })}>Stop</button>
  </div>`;
}

// useAnnotate is the live view's annotate mode: a hover outline of the
// element under the pointer, a click to mark it, a drag to mark a region,
// or the whole page; each mark then takes a comment before it joins the
// draft. Marks run one at a time; a hover never waits for one.
function useAnnotate(r, ready, annResult) {
  const [on, setOn] = useState(false);
  const [hover, setHover] = useState(null);
  const [drag, setDrag] = useState(null);
  const [pending, setPending] = useState(null);
  const [picking, setPicking] = useState(false);
  const seq = useRef(0);
  const lastProbe = useRef(0);
  // nativePickSeq is the page picker's seq of the last native describe
  // this pane posted; handledResult the result seq already consumed.
  // The page's seq climbs within one picker install and restarts at 1
  // on the next, so a seq that did not grow marks a new epoch and
  // forgets handled results.
  const nativePickSeq = useRef(0);
  const handledResult = useRef(0);
  const set = (v) => {
    setOn(v); setHover(null); setDrag(null); setPending(null);
    if (!v && r.id) api.clearAnnotate(r.id).catch(() => {});
  };
  useEffect(() => { if (!ready && on) set(false); }, [ready]);
  useEffect(() => {
    if (!on) return;
    const onKey = (e) => {
      if (e.key !== 'Escape' || e.defaultPrevented) return;
      if (pending) return; // the comment box handles its own Escape
      e.preventDefault(); set(false);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [on, pending]);
  const post = async (body, refuse, nativePick) => {
    if (picking || pending) return false;
    setPicking(true); setHover(null);
    try {
      const res = await api.annotatePage(r.id, { ...body, marker: nextMarker(r) });
      // A native page mark has no card to answer — the page picker only
      // records element and region picks — so it commits at once with
      // no comment and the default screenshot.
      if (nativePick && body.kind === 'page') {
        annotate(r, res, '', true);
        if (r.id) api.clearAnnotate(r.id).catch(() => {});
        return true;
      }
      setPending({ pick: res, native: !!nativePick });
      return true;
    } catch (e) {
      refuse(e);
      return false;
    } finally { setPicking(false); }
  };
  const pick = (body) => post(body, (e) => {
    if (e.status === 422) toast('No element there. Click directly on a page element.', 'info');
    else if (e.status === 409) toast(e.message || 'The browser is busy. Try again.', 'info');
    else toast(errorText(e), 'error');
  });
  // pickNative is the desktop-lease pick: the in-page listener already
  // recorded the point, so a refusal is the server's problem text — the
  // chromedp path's friendlier 422/409 mapping does not apply.
  const pickNative = (body, seq) => {
    if (seq) {
      if (seq <= nativePickSeq.current) handledResult.current = 0;
      nativePickSeq.current = seq;
    }
    return post(body, (e) => toast(errorText(e), 'error'), true);
  };
  const pointer = (point) => ({
    onPointerDown: (e) => {
      if (e.button !== 0 || picking || pending) return;
      e.preventDefault(); e.currentTarget.setPointerCapture(e.pointerId);
      const p = point(e);
      setDrag({ x0: p.x, y0: p.y, x1: p.x, y1: p.y, cx: e.clientX, cy: e.clientY, active: false });
    },
    onPointerMove: (e) => {
      if (drag) {
        const p = point(e);
        setDrag({ ...drag, x1: p.x, y1: p.y, active: drag.active || Math.hypot(e.clientX - drag.cx, e.clientY - drag.cy) > 5 });
        return;
      }
      if (picking || pending || Date.now() - lastProbe.current < 100) return;
      lastProbe.current = Date.now();
      const p = point(e);
      const n = ++seq.current;
      api.previewAnnotate(r.id, p.x, p.y).then((res) => {
        if (n !== seq.current || res.skipped) return;
        setHover(res.missed ? null : res);
      }, () => {});
    },
    onPointerUp: (e) => {
      if (!drag) return;
      const d = drag;
      setDrag(null);
      if (d.active) {
        const box = { x: Math.min(d.x0, d.x1), y: Math.min(d.y0, d.y1), width: Math.abs(d.x1 - d.x0), height: Math.abs(d.y1 - d.y0) };
        if (box.width >= 2 && box.height >= 2) pick({ kind: 'region', ...box });
        return;
      }
      const p = point(e);
      pick({ kind: 'element', x: p.x, y: p.y });
    },
    onPointerLeave: () => { if (!drag) { seq.current++; setHover(null); } },
    onContextMenu: (e) => e.preventDefault(),
  });
  const page = () => pick({ kind: 'page' });
  // consumePick clears the page-side record of a native pick once its
  // comment settles — the same clear disarm sends — so the picker's
  // suppressed hover draws again on the next pointer move.
  const consumePick = () => {
    if (pending?.native && r.id) api.clearAnnotate(r.id).catch(() => {});
  };
  const commit = (comment, screenshot) => {
    if (!pending) return;
    annotate(r, pending.pick, comment.trim(), screenshot);
    consumePick();
    setPending(null);
  };
  const discard = () => { consumePick(); setPending(null); };
  // The page's annotate card answers on the status read: result {seq,
  // action, comment, screenshot} belongs to the pick whose seq it
  // carries. Add commits the described pick with the card's comment;
  // cancel drops it; either way the page record clears. A result that
  // lands before the describe does waits for pending to fill.
  useEffect(() => {
    const res = annResult;
    if (!res || res.seq !== nativePickSeq.current || handledResult.current === res.seq) return;
    if (pending?.native && pending.pick) {
      handledResult.current = res.seq;
      if (res.action === 'add') commit(String(res.comment || ''), !!res.screenshot);
      else discard();
      return;
    }
    if (pending || picking) return; // the describe is still in flight
    // The describe refused while the owner answered the card: the
    // comment is lost, the page record still clears — once, no retry.
    handledResult.current = res.seq;
    if (r.id) api.clearAnnotate(r.id).catch(() => {});
  }, [annResult, pending, picking, r.id]);
  return { on, set, hover, drag, pending, picking, pointer, page, commit, discard, pickNative };
}

// MarkOverlay draws annotate mode over the live view: the hover outline,
// the region being dragged, and the mark awaiting its comment.
function MarkOverlay({ mark, onView }) {
  const d = mark.pending?.pick?.descriptor;
  const box = mark.pending ? (d?.kind === 'page' ? null : d?.rect)
    : mark.drag?.active ? { x: Math.min(mark.drag.x0, mark.drag.x1), y: Math.min(mark.drag.y0, mark.drag.y1), width: Math.abs(mark.drag.x1 - mark.drag.x0), height: Math.abs(mark.drag.y1 - mark.drag.y0) }
    : mark.hover?.rect;
  const at = onView(box);
  const dashed = mark.drag?.active || d?.kind === 'region';
  return html`
    ${at && html`<div class=${cx('absolute pointer-events-none rounded-[3px] border-2 border-accent bg-accent/10', dashed && 'border-dashed')}
      style=${{ left: at.left + 'px', top: at.top + 'px', width: Math.max(2, at.width) + 'px', height: Math.max(2, at.height) + 'px' }}>
      ${!mark.pending && !mark.drag && mark.hover && html`<span class="absolute left-0 -top-5 max-w-64 truncate px-1.5 h-4.5 leading-[18px] rounded bg-accent text-accent-fg text-[11px] font-mono whitespace-nowrap">
        ${'<' + (mark.hover.tagName || '') + '>'}${mark.hover.name ? ' ' + mark.hover.name : ''}</span>`}
    </div>`}
    ${mark.picking && html`<div class="absolute inset-0 flex items-center justify-center pointer-events-none"><span class="px-2.5 py-1 rounded-md bg-panel border border-line text-[12px] shadow">Marking…</span></div>`}
    ${mark.pending && html`<${MarkComment} mark=${mark} anchor=${at} />`}`;
}

// MarkComment takes the owner's comment on a fresh mark. It sits below
// the marked box, above it when there is no room, and at the top of the
// view for a page mark.
function MarkComment({ mark, anchor }) {
  const [comment, setComment] = useState('');
  const [shot, setShot] = useState(true);
  const box = useRef();
  const p = mark.pending.pick;
  const d = p.descriptor || {};
  const [pos, setPos] = useState(null);
  useEffect(() => {
    const el = box.current;
    const host = el?.parentElement;
    if (!el || !host) return;
    const w = el.offsetWidth, h = el.offsetHeight, hw = host.clientWidth, hh = host.clientHeight;
    let left = anchor ? anchor.left + anchor.width / 2 - w / 2 : (hw - w) / 2;
    let top = anchor ? anchor.top + anchor.height + 10 : 16;
    if (anchor && top + h > hh - 8) top = anchor.top - h - 10;
    top = Math.min(Math.max(8, top), hh - h - 8);
    left = Math.min(Math.max(8, left), hw - w - 8);
    setPos({ left, top });
    el.querySelector('textarea')?.focus();
  }, []);
  const submit = () => mark.commit(comment, shot);
  return html`<div ref=${box} role="dialog" aria-label="Annotation comment"
    class="absolute z-10 w-66 rounded-xl border border-line bg-panel shadow-lg p-2.5 flex flex-col gap-2"
    style=${pos ? { left: pos.left + 'px', top: pos.top + 'px' } : { opacity: 0, left: 0, top: 0 }}>
    <div class="flex items-start gap-2 min-w-0">
      <${Marker} n=${p.marker} />
      <span class="min-w-0 flex flex-col leading-tight">
        <b class="text-[12px] truncate">${annotationLabel(d)}</b>
        <small class="text-[11px] text-faint truncate font-mono">${d.kind === 'element' ? d.selector : d.pageUrl}</small>
      </span>
    </div>
    <textarea rows="2" placeholder="Comment for the agent…" aria-label="Comment" value=${comment}
      onInput=${(e) => setComment(e.target.value)}
      onKeyDown=${(e) => {
        if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); submit(); }
        else if (e.key === 'Escape') { e.preventDefault(); mark.discard(); }
      }}
      class="w-full resize-none rounded-md bg-raised border border-line px-2 py-1.5 text-[13px] outline-none focus:border-accent"></textarea>
    <${Checkbox} checked=${shot} onChange=${setShot} class="text-[12px] text-muted">
      Include screenshot <span class="text-faint">(badge ${p.marker})</span>
    </${Checkbox}>
    <div class="flex justify-end gap-1.5">
      <button type="button" class="h-7 px-2.5 rounded-md text-[12px] text-muted hover:bg-hover" onClick=${mark.discard}>Cancel</button>
      <button type="button" class="h-7 px-2.5 rounded-md text-[12px] bg-accent text-accent-fg hover:opacity-90" onClick=${submit}>Add to message</button>
    </div>
  </div>`;
}
