// A thread's browser, live: the agent or model drives it through the
// browser tools; the owner watches here and can take over the input, or
// opens a page of their own before any agent has. The header always has
// the button, and the panel opens by itself when a running turn starts a
// session.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { toast, emit, askConfirm, same, state } from '../lib/store.js';
import { api, errorText, fileURL } from '../lib/api.js';
import { isBusy, annotate, nextMarker, annotationLabel } from '../lib/chat.js';
import { wasStable } from '../lib/socket.js';
import { tabLabel, browserTabCandidate, isLocalPath } from '../lib/browsertabs.js';
import { baseName } from '../lib/mdlinks.js';
import { loadErrorText } from '../lib/browsererror.js';
import { zoomStep } from '../lib/browserzoom.js';
import { inDesktopShell } from '../lib/desktopshell.js';
import { Icon } from './icons.js';
import { cx, Button, Checkbox, ErrorBlock, Field, IconButton, Popover, Spinner, TextInput, Marker, usePopoverOpen, TextArea } from './ui.js';
import { ReferenceSource, ReferenceMenuItem } from './reference-source.js';
import { FindBar } from './browser-find.js';

// useBrowser follows the thread's browser session: often while a turn
// runs or its tab shows, rarely otherwise. pane/setPane is the thread's
// side pane; a session a running turn opens brings its tab up once. A draft
// has no thread yet, so its browser is named by draftBrowserId, the
// conversation id its first send carries.
export function useBrowser(r, pane, setPane) {
  const id = r.id || r.draftBrowserId || '';
  const [st, setSt] = useState({ open: false, page: null, native: false, profile: null, tabs: null, device: null, annotation: null, loginOffer: null, certificate: null, authPrompt: null });
  // browserSeen — "this session was already seen open" — lives on the room,
  // not a ref: the draft's minted room is a spread of it, so the flag survives
  // the first send's remount and the owner's own draft browser is not mistaken
  // for one the turn just opened.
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
  // statusBody is the status answer's state: the stateData routes wrap
  // BrowserState in {data}, and a state answer exists only while the
  // session does, so the wrapper implies open.
  const statusBody = (res) => (res?.data && res.open === undefined ? { ...res.data, open: true } : res);
  // showOpenedPage is how a page NusaShell opened for the agent reaches
  // the owner: the pane itself on a wide screen, and under lg — where the
  // pane covers the chat — a notice whose Open action is the owner's own
  // forward. The agentOpened mark and the turn's session-open rule share it.
  const showOpenedPage = () => {
    if (typeof matchMedia === 'function' && matchMedia('(min-width: 1024px)').matches) setPane('browser');
    else toast('NusaShell opened a page in the Browser tab.', 'info', 8000, { label: 'Open', run: () => setPane('browser') });
  };
  const apply = (res) => {
    const body = statusBody(res);
    const next = { open: !!body.open, page: body.page || null, native: !!body.native, profile: body.profile || null, tabs: body.tabs || null, device: body.device || null, annotation: body.annotation || null, loginOffer: body.loginOffer || null, certificate: body.certificate || null, authPrompt: body.authPrompt || null };
    setSt((x) => (x.open === next.open && same(x.page, next.page) && x.native === next.native && same(x.profile, next.profile) && same(x.tabs, next.tabs) && same(x.device, next.device) && same(x.annotation, next.annotation) && same(x.loginOffer, next.loginOffer) && same(x.certificate, next.certificate) && same(x.authPrompt, next.authPrompt) ? x : next));
    r.browserSeen = !!body.open;
    // A page NusaShell opened for the agent brings the pane forward once
    // per page — the session-open rule's once-only latch, keyed on the
    // active tab so a second opened page earns it again while the owner
    // stepping away and back does not. Under lg the pane covers the chat,
    // so a narrow screen gets a notice whose Open action is the owner's
    // own forward instead. The mark clears server-side on navigation or
    // a tab switch; a closed session re-arms the latch.
    if (body.agentOpened) {
      const tab = body.tabs?.find((t) => t.active) || body.tabs?.[0];
      const key = `${id}\n${tab?.id || ''}\n${tab?.url || body.page?.url || ''}`;
      if (key !== r.browserAgentShown) {
        r.browserAgentShown = key;
        showOpenedPage();
      }
    } else if (!body.open) {
      r.browserAgentShown = '';
    }
    // A session that exists again leaves no link failure to show.
    if (body.open && r.browserLinkError) { r.browserLinkError = null; emit(); }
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
      const body = statusBody(res);
      // A page the agent's turn opened decides its own forward in
      // apply — the pane on a wide screen, the notice on a narrow one —
      // so the generic session-open rule leaves it alone.
      if (body.open && !r.browserSeen && fromTurn && !body.agentOpened) showOpenedPage();
      // A session that ended leaves the panel on its start form.
      apply(res);
      return true;
    } catch (err) {
      onError?.(err);
      return false;
    }
  };
  // request is the frame every browser open shares: the draft names its
  // browser id once — the id its first send carries — the epoch drops an
  // answer a newer request superseded, and the answered state applies at
  // once. call builds the request for that id: the address bar's
  // POST /browser, or a link's POST /browser/tabs. It resolves to the id
  // the request ran on, or false when a busy draft held it back.
  const request = async (call) => {
    if (!r.id && isBusy(r)) return false;
    let target = r.id || r.draftBrowserId;
    if (!target) {
      target = 'c_' + Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');
      r.draftBrowserId = target;
      latest.current = target;
      emit();
    }
    const at = ++epoch.current;
    starting.current++;
    let res;
    try {
      res = await call(target);
    } finally {
      starting.current--;
    }
    // A start that a newer one superseded drops its answer entirely:
    // applying it would put the older navigation back over the newer.
    if (latest.current === target && epoch.current === at) {
      claimed.current = true;
      apply(res);
    }
    return target;
  };
  // start opens the browser on to — the address bar and the start form.
  // An absolute local path is a file, not an address: it opens through
  // the tabs route's path form, which also starts a gone browser.
  const start = (to) => isLocalPath(to)
    ? request((target) => api.newBrowserTab(target, null, true, to))
    : request((target) => api.startBrowser(target, to));
  // openLink lands an external link as its own tab — or on the tab
  // already holding its address. The route does not wait on the load,
  // so its answer — the thread's state with the tab active — arrives
  // while the page is still loading.
  const openLink = (url) => request((target) => api.newBrowserTab(target, url, true));
  // pendingLinks is every link open still owed — the room's queue plus
  // the opens in flight — which the pending chips and the loading bar
  // draw. linkError is the last open's failure, kept on the room so the
  // start form's ErrorBlock survives a remount.
  const pendingLinks = [...(r.browserLinks || []), ...(r.pendingBrowserURLs || [])];
  // The drain effect keys on the queue's head and on whether an open is
  // in flight, not on the count: a flight ending in the same flush a
  // link is added leaves the count unchanged, and a count-keyed effect
  // would never run for the link that just arrived.
  const queueHead = r.pendingBrowserURLs?.[0] || null;
  const linkFlying = !!r.browserLinks?.length;
  // clearFlight drops a url from whichever room record still holds it:
  // the flight may have ridden the draft's mint onto another room object.
  const clearFlight = (url) => {
    for (const held of Object.values(state.rooms)) {
      const links = held.browserLinks;
      const at = links ? links.indexOf(url) : -1;
      if (at >= 0) links.splice(at, 1);
    }
  };
  const stRef = useRef(st);
  stRef.current = st;
  useEffect(() => {
    const queue = r.pendingBrowserURLs;
    if (!queue?.length) return;
    if (r.view && !r.view.ready) return;
    if (startBlocked) return;
    // One open at a time: the route answers as soon as the load starts,
    // and serializing keeps every answered state newer than the last.
    if (r.browserLinks?.length) return;
    // The request is spent only now — after the kept view hydrated, so
    // the pane selection made here is the last word and no restore
    // overwrites it; once a busy draft's first send settles; and never
    // over an open still outstanding.
    const url = queue.shift();
    const flying = r.browserLinks ||= [];
    flying.push(url);
    r.browserLinkError = null;
    emit();
    setPane('browser');
    const owner = () => {
      for (const held of Object.values(state.rooms)) {
        const links = held.browserLinks;
        if (links?.includes(url)) return held;
      }
      return r;
    };
    openLink(url).then((target) => {
      if (target === false) {
        // A busy draft held the open back after all: the address goes
        // back on the queue and waits for the next pass.
        clearFlight(url);
        queue.unshift(url);
        emit();
        return;
      }
      // The tab is real in the answered state; the flight record clears
      // in the same flush, so chip and tab never show together.
      clearFlight(url);
      emit();
    }, (err) => {
      // Find the room still holding the flight before clearing it —
      // after a draft's mint that is the moved room, not this closure's.
      const held = owner();
      clearFlight(url);
      const detail = errorText(err);
      // A live browser is already up: the owner sees the panel, so the
      // failure is a toast. With none, the start form's ErrorBlock and
      // the filled address carry it instead.
      if (stRef.current.open) toast('Could not open the link: ' + detail, 'error');
      else held.browserLinkError = { url, error: detail };
      emit();
    });
  }, [queueHead, linkFlying, r.pendingBrowserURLs?.length, r.view?.ready, startBlocked, r]);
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
    if (prevId.current && prevId.current !== id) { r.browserSeen = false; setSt({ open: false, page: null, native: false, profile: null, tabs: null, device: null, annotation: null, loginOffer: null, certificate: null, authPrompt: null }); }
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
  return { ...st, id, panel, claimed, liveConnected, start, startBlocked, pendingLinks, linkError: r.browserLinkError || null, setPanel: (v) => setPane(v ? 'browser' : null), reload: () => load(false), applyStatus: apply };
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
          <span class="block truncate text-xs">${v.title || v.url.replace(/^https?:\/\/(www\.)?/, '')}</span>
          <span class="block truncate text-2xs font-mono text-muted">${v.url}</span>
        </span>
      </button>`)}
    </div>`}
  </div>`;
}

// linkHost names an address the way the pending chip and the opening
// state do: its host, or the address itself when it does not parse.
const linkHost = (url) => { try { return new URL(url).host; } catch { return url; } };

// BrowserStart is the panel before any session: the owner opens a page
// here, and an agent's browser tools open the same browser.
function BrowserStart({ room: r, browser: b }) {
  const [url, setUrl] = useState(r.browserUrl || '');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  // A link's open runs through the same request path: while one is
  // queued or in flight the form gives way to the opening state, and
  // its failure lands in the same error block a typed address's would,
  // with the link's address filled in.
  const pending = b.pendingLinks || [];
  const linkErr = b.linkError || null;
  const shownError = error || linkErr?.error || '';
  useEffect(() => { if (linkErr) setUrl(linkErr.url); }, [linkErr]);
  const [offer, setOffer] = useState(null);
  const checkOffer = () => api.browserInstallOffer().then(setOffer, () => { /* the start call says what is wrong */ });
  useEffect(() => { checkOffer(); }, []);
  const missing = !!offer?.missing;
  const unusable = (offer?.unusable || []).length > 0;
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
  if (pending.length) {
    const head = pending[0];
    return html`<div class="flex-1 min-h-0 overflow-y-auto grid place-items-center p-6">
      <div class="w-full max-w-sm text-center" role="status">
        <${Spinner} size=${22} class="mx-auto text-muted" />
        <h3 class="mt-3 font-medium">Opening ${linkHost(head)}…</h3>
        <p class="mt-1 text-xs font-mono text-muted truncate">${head}</p>
      </div>
    </div>`;
  }
  return html`<div class="flex-1 min-h-0 overflow-y-auto grid place-items-center p-6">
    <div class="w-full max-w-sm text-center">
      <span class="mx-auto size-10 rounded-xl bg-raised flex items-center justify-center text-muted"><${Icon} name="globe" size=${18} /></span>
      <h3 class="mt-3 font-medium">This thread's browser</h3>
      <p class="text-muted text-sm mt-1">Nothing is open yet. Open a page to watch it and take over the keyboard and mouse. The agent drives the same browser with its browser tools.</p>
      ${missing && html`<p class="mt-3 text-sm text-warn" role="status">${unusable ? 'The browser on this machine cannot start.' : 'No Chrome or Chromium was found on this machine.'}
        <a href="#/settings/browser" class="underline">Install one in Settings → Tools → Browser</a>.</p>`}
      <form noValidate onSubmit=${(e) => { e.preventDefault(); open(url); }} class="mt-4 flex gap-2">
        <${AddressInput} value=${url} onInput=${setUrl} onGo=${(u) => { setUrl(u); open(u); }} aria-label="Address" placeholder="example.com" autofocus
          class="w-full h-8 rounded-lg bg-raised border border-line px-2.5 text-sm outline-none focus:border-accent" />
        <${Button} kind="primary" type="submit" busy=${busy} disabled=${missing || b.startBlocked}>${url.trim() ? 'Open' : 'Open blank'}</${Button}>
      </form>
      ${b.startBlocked && html`<p class="mt-3 text-sm text-muted">The browser opens once this message has started.</p>`}
      ${shownError && html`<${ErrorBlock} class="mt-4 text-left" title="Could not open the browser" message=${shownError} />`}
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
        else if (m.type === 'state') setV((x) => ({ ...x, state: { page: m.page, device: m.device, lease: m.lease, profile: m.profile, tabs: m.tabs, loginOffer: m.loginOffer, agentPointer: m.agentPointer, authPrompt: m.authPrompt } }));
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
  const addressStart = useRef(false);
  const startedAddress = useRef(null);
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
  // chromedp, the status route's under a desktop lease.
  const currentProfile = native ? b.profile : st?.profile;
  const desktopShell = inDesktopShell();
  const page = st?.page || b.page || {};
  // A failed load leaves page.url on the browser's error page; the
  // address that failed is the error's. A blank page still on its way to
  // pendingUrl shows that address — the page's own url stays about:blank
  // until a commit, and nothing security-related reads it.
  const address = page.error?.url || page.pendingUrl || page.url || '';
  // The certificate banner is desktop-native only; the sign-in dialog
  // shows in both modes. The status carries them for the current tab
  // and the panel renders exactly what it carries — nothing is
  // inferred from the URL, a 401 page, or an error string.
  const cert = native ? b.certificate || null : null;
  const prompt = native ? b.authPrompt || null : st?.authPrompt || null;
  useEffect(() => {
    if (startedAddress.current) {
      if (address === startedAddress.current.target || address !== startedAddress.current.previous) startedAddress.current = null;
      else if (!editingUrl) { setUrl(startedAddress.current.target); return; }
    }
    if (!editingUrl) setUrl(address);
  }, [address, editingUrl]);
  // The last real page is kept with the thread's view, so the start form
  // offers it again once this session has closed — a document tab's file
  // path counts, and reopening it goes through the path form.
  useEffect(() => {
    if (address && (/^https?:/i.test(address) || isLocalPath(address)) && r.browserUrl !== address) { r.browserUrl = address; emit(); }
  }, [address]);
  // Saved logins for the page the tab is on, to fill on the owner's pick.
  const [logins, setLogins] = useState([]);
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
  const mark = useAnnotate(r, b.id, live.conn === 'open' && !!b.open && !!b.panel, ann);
  const lease = st?.lease || {};
  const driving = !!live.viewer && lease.controller === live.viewer && !lease.agentLock;
  const canAddress = native || driving || (!lease.agentLock && !lease.controller && !b.startBlocked);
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
  const pickKey = annotationPickKey(annPick);
  // triedPick is the pane's dedup: the (id, epoch, seq) of the last pick
  // it posted (or refused — a refusal toasts and is not consumed, so the
  // same pick is never re-posted; only a new seq inside the same epoch,
  // or a fresh epoch whose seq restarted, can post again). A null pick
  // never resets it.
  const triedPick = useRef(null);
  useEffect(() => {
    if (!annArmed || !pickKey || mark.picking || mark.pending) return;
    const tried = triedPick.current;
    if (tried?.id === b.id && tried.epoch === annPick.epoch && annPick.seq <= tried.seq) return;
    const { kind, x, y, width, height, epoch, seq } = annPick;
    // A region pick posts the same body the chromedp drag posts; one
    // missing its size is malformed and is ignored.
    if (kind === 'region' && (!width || !height)) return;
    triedPick.current = { id: b.id, epoch, seq };
    mark.pickNative(kind === 'region' ? { kind, x, y, width, height } : { kind: 'element', x, y }, pickKey);
  }, [annArmed, pickKey, annPick?.kind, annPick?.x, annPick?.y, annPick?.width, annPick?.height, mark.picking, mark.pending, b.id]);
  // Disarming mirrors the chromedp toggle-off: the mode PUT answers the
  // status, which the panel renders directly, and the badge clear rides
  // along best-effort like mark.set(false) does.
  const setAnnotateMode = (armed) => run('annotateMode', () =>
    api.setBrowserAnnotateMode(b.id, armed,
      armed ? (document.documentElement.dataset.theme === 'light' ? 'light' : 'dark') : undefined).then((res) => {
      if (b.applyStatus) b.applyStatus(res); else b.reload();
      if (!armed) api.clearAnnotate(b.id).catch(() => {});
    }));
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
  // authIdRef is the id of the prompt the open dialog answers.
  const authIdRef = useRef(null);
  // A dismissal holds only while the status keeps that same certificate:
  // a different one — or none — lets the banner show again.
  useEffect(() => {
    if (!cert) setCertDismissed(null);
  }, [cert?.host, cert?.code]);
  // The dialog opens for the prompt id the status carries and closes
  // when the id drops; a new id starts a fresh form. Fields reset only
  // on a new prompt, never on a poll of the same one.
  useEffect(() => {
    if (!prompt) { authIdRef.current = null; setAuth(null); return; }
    if (authIdRef.current === prompt.id) return;
    authIdRef.current = prompt.id;
    setAuth({ id: prompt.id, origin: prompt.origin || '', realm: prompt.realm || '', user: '', pass: '', save: false, err: '', showPass: false });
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
      if (b.applyStatus) b.applyStatus(res); else b.reload();
    }).catch((e) => {
      if (e.status === 409) { setAuth(null); return; }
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
  // finding is 0 while the find row is closed; asking for it again changes
  // the number, which focuses its field.
  const [finding, setFinding] = useState(0);
  const openFind = () => setFinding((n) => n + 1);
  // NusaShell Desktop reports Ctrl/Cmd+F pressed inside its own tab.
  useEffect(() => {
    if (!native) return undefined;
    window.addEventListener('nusashell:browser-find', openFind);
    return () => window.removeEventListener('nusashell:browser-find', openFind);
  }, [native]);
  // Its right-click menu opens a link in a new tab through the panel too.
  useEffect(() => {
    if (!native) return undefined;
    const open = (e) => {
      const url = e.detail?.url;
      if (typeof url !== 'string' || !url) return;
      api.newBrowserTab(b.id, url).then(
        (res) => { if (res?.data && b.applyStatus) b.applyStatus(res); else b.reload(); },
        (err) => toast(errorText(err), 'error'));
    };
    window.addEventListener('nusashell:browser-open', open);
    return () => window.removeEventListener('nusashell:browser-open', open);
  }, [native, b.id]);
  const reloadCurrent = useRef(b.reload);
  reloadCurrent.current = b.reload;
  // A page in the shell opened a tab: read the list now, not at the next poll.
  useEffect(() => {
    if (!native) return undefined;
    const refreshTabs = () => { reloadCurrent.current(); };
    window.addEventListener('nusashell:browser-tabs', refreshTabs);
    return () => window.removeEventListener('nusashell:browser-tabs', refreshTabs);
  }, [native]);
  useEffect(() => { setFinding(0); }, [b.id, b.open]);
  if (!b.panel) return null;
  if (!b.open) return html`<${BrowserStart} room=${r} browser=${b} />`;

  // The page's own viewport: a zoomed one is not the device's size.
  const device = page.width && page.height ? page : st?.device || page;
  const zoom = (st?.device || b.device)?.zoom || 100;
  const setZoom = (percent) => run('zoom', () => api.setBrowserZoom(b.id, percent).then(() => b.reload()));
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
  const navigate = async (to) => {
    if (!canAddress || addressStart.current) return;
    // A local path is never a URL: the document tab's own path reloads,
    // any other absolute path opens through the tabs route's path form.
    if (isLocalPath(to)) {
      if (page.file && to === address) { reloadFile(); return; }
      setEditingUrl(false);
      api.newBrowserTab(b.id, null, true, to).then((res) => {
        if (native && res?.data && b.applyStatus) b.applyStatus(res); else b.reload();
      }, (e) => toast(errorText(e), 'error'));
      return;
    }
    // Native navigation keeps its REST path; the route answers as soon
    // as the load starts, so the bar holds the typed address until the
    // page reports it — the same guard the socket path uses.
    if (native) {
      setEditingUrl(false); typing.current?.focus({ preventScroll: true });
      const previous = address;
      startedAddress.current = { target: to, previous };
      setUrl(to);
      api.startBrowser(b.id, to).then(() => b.reload(), (e) => { startedAddress.current = null; toast(errorText(e), 'error'); });
      return;
    }
    if (driving && live.conn === 'open') {
      setEditingUrl(false); typing.current?.focus({ preventScroll: true });
      live.send({ type: 'navigate', url: to });
      return;
    }
    // A viewer without the input lease cannot send a navigate frame. Start
    // the page over REST instead; keep the field in edit mode until it answers.
    addressStart.current = true;
    setEditingUrl(true);
    try {
      const previous = address;
      const started = await b.start(to);
      if (!started) return;
      startedAddress.current = { target: to, previous };
      setUrl(to);
      setEditingUrl(false);
      // start() marks the new session claimed. If the socket was already
      // open with no controller, its claim effect's dependencies need not
      // change, so take over explicitly exactly once here.
      if (live.conn === 'open' && live.viewer && !lease.controller && !lease.agentLock) {
        b.claimed.current = false;
        live.send({ type: 'takeover' });
      }
    } catch (e) {
      toast(errorText(e), 'error');
    } finally {
      addressStart.current = false;
    }
  };
  const canReload = native ? !pending[page.loading ? 'stop' : 'reload'] : driving && live.conn === 'open';
  const reload = () => {
    if (!native) { live.send({ type: page.loading ? 'stop' : 'reload' }); return; }
    run(page.loading ? 'stop' : 'reload', () => (page.loading ? api.browserStop(b.id) : api.browserReload(b.id)).then(() => b.reload()));
  };
  // reloadFile re-reads a document tab over REST: the socket's reload
  // frame needs the input lease a file page never takes, so Enter on the
  // unchanged path and the load error's retry use this on both engines.
  const reloadFile = () => run('reload', () => api.browserReload(b.id).then((res) => {
    if (res?.data && b.applyStatus) b.applyStatus(res); else b.reload();
  }));
  const end = async () => {
    try { await api.closeBrowser(b.id); b.reload(); } catch (e) { toast(errorText(e), 'error'); }
  };
  // Tabs: the strip lists the server's tabs — the live state's, and the
  // status route's under a desktop lease or until the first state arrives.
  const tabs = (native ? b.tabs : st?.tabs || b.tabs) || [];
  // linkQueue is every link open still owed — queued or in flight —
  // drawn as chips at the end of the strip until the answered state
  // lands its real tab.
  const linkQueue = b.pendingLinks || [];
  const linked = native || live.conn === 'open';
  // The login chip's saved-logins popover names the page's host.
  const pageHost = (() => { try { return new URL(page.url || '').host; } catch { return ''; } })();
  // The shell composites the tab the status marks active; with none, or
  // outside the desktop app, the panel body gets no slot at all.
  const activeTab = tabs.find((t) => t.active) || null;
  const nativeSlot = native && desktopShell && !page.stopped ? activeTab : null;
  // The tab strip shows no scrollbar: the wheel scrolls it, and the active
  // tab comes into view when it changes, gets a new title, or loses room.
  const strip = useRef(null);
  // A pending chip is the newest tab on its way: like the active tab it
  // scrolls into view when it lands past the strip's edge.
  const pendingCount = linkQueue.length;
  useEffect(() => {
    const el = strip.current;
    const show = () => el?.querySelector('[aria-selected="true"]')?.parentElement.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
    show();
    if (!el || typeof ResizeObserver === 'undefined') return undefined;
    const ro = new ResizeObserver(show);
    ro.observe(el);
    return () => ro.disconnect();
    // pendingCount is a dep so a chip leaving without an active-tab
    // change — a link that reused a tab — scrolls back to the active tab.
  }, [activeTab?.id, activeTab?.title, pendingCount]);
  useEffect(() => {
    strip.current?.querySelector('[data-pending-tab]')?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
  }, [pendingCount]);
  const newTab = async () => {
    try {
      const res = await api.newBrowserTab(b.id);
      // The answered state already holds the new tab; under a desktop
      // lease it is the only feed, so it applies at once. Chromedp's
      // socket is the source there — the answer can be older than a
      // state frame already applied, so it is not applied.
      if (native) { if (res?.data && b.applyStatus) b.applyStatus(res); else b.reload(); }
      // The bar starts empty, as in Chrome. It counts as edited at once, so
      // the previous tab's address cannot come back into it.
      if (canAddress) { setEditingUrl(true); setUrl(''); }
      setTimeout(() => document.getElementById('browser-address')?.focus(), 0);
    } catch (e) { toast(errorText(e), 'error'); }
  };
  const selectTab = async (t) => {
    if (t.active) return;
    try {
      const res = await api.selectBrowserTab(b.id, t.id);
      // The route answers the thread's state; under a desktop lease it
      // applies at once instead of waiting for the next status poll.
      // Chromedp's socket already pushed the newer state.
      if (native && res?.data && b.applyStatus) b.applyStatus(res);
    } catch (e) { toast(errorText(e), 'error'); }
  };
  const closeTab = async (t) => {
    if (!native && tabs.length === 1) return end();
    try {
      await api.closeBrowserTab(b.id, t.id);
      // No state comes back with the delete; under a desktop lease the
      // status read happens now, not at the next poll.
      if (native) b.reload();
    } catch (e) { toast(errorText(e), 'error'); }
  };
  // Arrow keys move between tabs, as they do in a tab list.
  const tabKeys = (e) => {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
    const i = tabs.findIndex((t) => t.active);
    const next = tabs[(i + (e.key === 'ArrowRight' ? 1 : tabs.length - 1)) % tabs.length];
    if (next) { e.preventDefault(); selectTab(next); document.getElementById('browser-tab-' + next.id)?.focus(); }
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
        if (b.applyStatus) b.applyStatus(res); else b.reload();
      }));
      return;
    }
    try { await api.switchBrowserProfile(b.id, name); } catch (e) { toast(errorText(e), 'error'); }
  };
  const profileOptions = [...new Set([...(profiles || []).map((p) => p.name), currentProfile].filter(Boolean))].map((n) => ({ value: n, text: n }));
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

  return html`<div class="browser-split-view relative flex-1 min-h-0 flex flex-col"
    onKeyDownCapture=${(e) => {
      if (e.key.toLowerCase() !== 'f' || !(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey || page.error) return;
      e.preventDefault(); e.stopPropagation(); openFind();
    }}>
    <div ref=${strip} role="tablist" aria-label="Browser tabs" onKeyDown=${tabKeys}
      onWheel=${(e) => { e.currentTarget.scrollLeft += e.deltaY; }}
      class="browser-tabs scroll-pr-9 flex items-end gap-1 px-2 pt-1.5 border-b border-line shrink-0 overflow-x-auto overflow-y-hidden min-w-0">
      ${tabs.map((t) => {
        const label = tabLabel(t);
        const body = html`
          ${t.loading
            ? html`<span class="mr-1.5 size-3.5 shrink-0 inline-flex items-center justify-center text-muted" aria-hidden="true"><${Spinner} size=${12} /></span>`
            : html`<${TabIcon} key=${t.icon} src=${t.icon && api.browserTabIconURL(b.id, t.id, t.icon)} />`}
          <button type="button" id=${'browser-tab-' + t.id} role="tab" aria-selected=${!!t.active} tabIndex=${t.active ? 0 : -1}
            title=${label} disabled=${!linked} onClick=${() => selectTab(t)} class="min-w-0 truncate text-left disabled:opacity-60">${label}</button>
          <${TabMenu} candidate=${browserTabCandidate(t)} active=${!!t.active} />
          <button type="button" aria-label=${'Close ' + label} title="Close this tab" disabled=${!linked} onClick=${() => closeTab(t)}
            class=${cx('ml-1 size-5 rounded hover:bg-hover inline-flex items-center justify-center disabled:opacity-50', !t.active && 'opacity-0 group-hover:opacity-100 focus-visible:opacity-100')}><${Icon} name="x" size=${11} /></button>`;
        const cls = cx('group flex items-center shrink-0 max-w-[180px] h-7 rounded-t-md border border-b-0 pl-2.5 pr-1 text-xs',
          t.active ? 'bg-panel border-line text-fg' : 'border-transparent text-muted hover:bg-hover');
        return html`<${ReferenceSource} key=${t.id} candidate=${browserTabCandidate(t)} class=${cls}>${body}</${ReferenceSource}>`;
      })}
      ${linkQueue.map((url) => html`<span key=${'pending-' + url} data-pending-tab aria-busy="true" title=${url}
        class="flex items-center shrink-0 max-w-[180px] h-7 rounded-t-md border border-b-0 pl-2.5 pr-1 text-xs bg-panel border-line text-fg">
        <span class="mr-1.5 size-3.5 shrink-0 inline-flex items-center justify-center text-muted" aria-hidden="true"><${Spinner} size=${12} /></span>
        <span class="min-w-0 truncate">${linkHost(url)}</span>
      </span>`)}
      <button type="button" aria-label="New tab" title="New tab" disabled=${!linked} onClick=${newTab}
        class="sticky right-0 h-7 px-2 mb-0.5 rounded-md text-sm text-muted bg-bg hover:text-fg hover:bg-hover shrink-0 disabled:opacity-50">+</button>
    </div>
    <div class="browser-toolbar relative flex items-center gap-1 px-2 h-10 border-b border-line shrink-0">
      <${IconButton} icon="arrowLeft" size=${15} label="Back"
        disabled=${!page.canGoBack || (native ? !!pending.back : (!driving || live.conn !== 'open'))}
        onClick=${() => native ? run('back', () => api.browserHistoryStep(b.id, -1).then(() => b.reload())) : live.send({ type: 'back' })} />
      <${IconButton} icon="arrowLeft" size=${15} label="Forward" class="rotate-180"
        disabled=${!page.canGoForward || (native ? !!pending.forward : (!driving || live.conn !== 'open'))}
        onClick=${() => native ? run('forward', () => api.browserHistoryStep(b.id, 1).then(() => b.reload())) : live.send({ type: 'forward' })} />
      <${IconButton} icon=${page.loading ? 'x' : 'refresh'} size=${15} label=${page.loading ? 'Stop loading' : 'Reload'}
        disabled=${!canReload} onClick=${reload} />
      ${(page.loading || linkQueue.length > 0) && html`<span class="browser-loading" aria-hidden="true"></span>`}
      <form noValidate class="flex-1 min-w-0 flex items-center gap-1 h-7 rounded-md bg-raised border border-line px-1" onSubmit=${(e) => { e.preventDefault(); navigate(url); }}>
        <${SiteChip} url=${page.url} cert=${cert} certCode=${certCode} certError=${certError} certBusy=${!!pending.certificate} onTrust=${trustCert} />
        <${AddressInput} id="browser-address" value=${url} readOnly=${!canAddress} aria-label="Address" profile=${currentProfile}
          onFocus=${() => canAddress && setEditingUrl(true)} onBlur=${() => setEditingUrl(false)} onInput=${(value) => { startedAddress.current = null; setUrl(value); }}
          onGo=${(u) => { setUrl(u); navigate(u); }}
          class=${cx('w-full h-6 px-1.5 text-xs font-mono outline-none bg-transparent border-0', !canAddress && 'text-faint')} />
        <${LoginChip} offer=${offer} logins=${logins} host=${pageHost} profile=${currentProfile} canType=${native || driving}
          offerBusy=${!!pending.loginOffer} autofillBusy=${!!pending.autofill} onDecide=${decideOffer} onAutofill=${fillLogin} />
      </form>
      ${page.file && html`<a href=${fileURL(b.id, page.file, true)} download=${baseName(page.file)}
        aria-label="Download file" title="Download file"
        class="h-6 px-2 rounded-md border border-line hover:bg-hover inline-flex items-center gap-1 text-xs shrink-0">
        <${Icon} name="download" size=${12} /><span class="browser-tool-label">Download file</span></a>`}
      ${(!native || ann) && html`<button type="button" aria-label="Annotate" aria-pressed=${native ? annArmed : mark.on}
        disabled=${native ? !!pending.annotateMode : live.conn !== 'open'}
        title=${native ? (annArmed ? 'Click an element in the page to annotate it' : 'Annotate marks the page for your next message')
          : 'Mark elements, regions or the page for your next message'}
        onClick=${() => native ? setAnnotateMode(!annArmed) : mark.set(!mark.on)}
        class=${cx('h-6 px-2 rounded-md border inline-flex items-center gap-1 disabled:opacity-50 shrink-0', (native ? annArmed : mark.on) ? 'border-accent bg-accent/15 text-accent' : 'border-line hover:bg-hover')}>
        <${Icon} name="pin" size=${12} /><span class="browser-tool-label">Annotate</span></button>`}
      ${native && ann && annArmed && !mark.picking && html`<button type="button" class="h-6 px-2 rounded-md border border-line hover:bg-hover disabled:opacity-50 shrink-0" disabled=${mark.picking || !!mark.pending}
        onClick=${() => mark.pickNative({ kind: 'page' })} title="Annotate the whole page">Whole page</button>`}
      ${native && ann && mark.picking && html`<span class="text-muted text-xs shrink-0">Marking…</span>`}
      <${BrowserOptionsMenu} mode=${mode}
        profileDisabled=${!linked || !!pending.profile} deviceDisabled=${native ? (!mode || !!pending.device) : (!driving || live.conn !== 'open' || !mode)}
        currentProfile=${currentProfile} profileOptions=${profileOptions}
        consoleOpen=${consoleOpen} onConsole=${() => setConsoleOpen(!consoleOpen)}
        onProfile=${switchProfile} onDevice=${chooseDevice} onEnd=${end}
        zoom=${zoom} zoomBusy=${!!pending.zoom} onZoom=${setZoom} onFind=${page.error ? null : openFind} />
    </div>
    ${finding > 0 && !page.error && html`<${FindBar} id=${b.id} page=${page} focus=${finding} onClose=${() => { setFinding(0); typing.current?.focus({ preventScroll: true }); }} />`}
    ${!native && html`<div class="flex items-center gap-2 px-3 py-1.5 border-b border-line text-xs shrink-0">
      <span class=${cx('size-1.5 rounded-full', live.conn === 'open' ? 'bg-ok' : 'bg-warn')}></span>
      <span class="flex-1 min-w-0 truncate text-muted">
        ${live.conn !== 'open' ? 'Connecting…' : mark.on ? (mark.picking ? 'Marking…' : 'Click an element or drag a region to annotate it. Esc to stop.') : lease.agentLock ? 'The agent locked input while it works.' : driving ? 'You are driving. Keys and clicks go to the page.' : lease.controller ? 'Someone else took over.' : 'Watching. Take over to click and type.'}
      </span>
      ${mark.on && html`<button type="button" class="h-6 px-2 rounded-md border border-line hover:bg-hover disabled:opacity-50 shrink-0" disabled=${mark.picking || !!mark.pending}
        onClick=${mark.page} title="Annotate the whole page">Whole page</button>`}
      ${mark.on ? null : driving
        ? html`<button type="button" class="h-6 px-2 rounded-md border border-line hover:bg-hover disabled:opacity-50 shrink-0" disabled=${live.conn !== 'open'} onClick=${() => live.send({ type: 'release' })}>Release</button>`
        : html`<button type="button" class="h-6 px-2 rounded-md bg-primary text-primary-fg hover:opacity-90 disabled:opacity-50 shrink-0" disabled=${live.conn !== 'open'} onClick=${() => live.send({ type: 'takeover' })}>Take over</button>`}
    </div>`}
    <div class="relative flex-1 min-h-0 min-w-0 flex flex-col">
      ${nativeSlot && !page.error && !page.stopped && html`<div data-native-browser-slot data-conversation-id=${b.id} data-tab-id=${nativeSlot.id} class="flex-1 min-h-0 min-w-0 ml-2"></div>`}
      ${native && !nativeSlot && !page.stopped && html`<div class="flex-1 min-h-0 grid place-items-center w-full">${!desktopShell && html`<span class="text-muted text-sm">This browser runs in NusaShell Desktop.</span>`}</div>`}
      ${!native && html`<div ref=${view} class=${cx('flex-1 min-h-0 flex items-center justify-center bg-raised/40 relative overflow-hidden', fitting ? 'p-0' : 'p-3')}>
        ${live.frame
          ? html`<img ref=${img} src=${live.frame} alt=${'Live view of ' + (page.title || page.url || 'the browser')} draggable="false" ...${pointer}
              style=${st?.device?.width ? { maxWidth: `min(100%, ${st.device.width}px)` } : undefined}
              class=${cx('max-w-full max-h-full border bg-white select-none touch-none', !fitting && 'rounded-lg', mark.on ? 'border-accent cursor-crosshair' : driving ? 'border-accent cursor-default' : 'border-line')} />`
          : html`<span class="text-muted text-sm">Waiting for the first frame…</span>`}
        ${mark.on && html`<${MarkOverlay} mark=${mark} onView=${onView} room=${r} />`}
        ${live.frame && st?.agentPointer && html`<${AgentPointer} pointer=${st.agentPointer} onView=${onView} />`}
        <textarea ref=${typing} aria-label="Type into the page" autocomplete="off" autocapitalize="off" spellcheck="false"
          onKeyDown=${onKeyDown} onInput=${onInput} onPaste=${onPaste}
          class="absolute left-0 bottom-0 w-px h-px opacity-0 pointer-events-none"></textarea>
      </div>`}
      ${page.stopped && html`<${StoppedPage} onReload=${reloadFile} />`}
      ${page.error && !page.stopped && (!native || desktopShell) && html`<${LoadError} error=${page.error}
        disabled=${page.loading || (page.file ? false : !(canReload || canAddress))}
        onReload=${() => (page.file ? reloadFile() : (canReload ? reload() : navigate(page.error.url)))} />`}
      ${cert && !certHidden && html`<${CertificateCard} cert=${cert} code=${certCode} error=${certError} busy=${!!pending.certificate}
        onTrust=${trustCert} onDismiss=${() => setCertDismissed({ host: cert.host, code: cert.code })} />`}
      ${auth && html`<${SignInCard} auth=${auth} busy=${!!pending.auth} host=${authHost} login=${authLogin}
        onAnswer=${answerAuth} onPatch=${(patch) => setAuth((a) => (a ? { ...a, ...patch } : a))} />`}
    </div>
    ${consoleOpen && html`<${ConsolePanel} id=${b.id} page=${page} onClose=${() => setConsoleOpen(false)} />`}
  </div>`;
}

// StoppedPage stands in for a page whose local server stopped listening.
// It covers the view only — the tab strip and address bar stay — and its
// Reload re-reads the page over REST, which needs no input lease.
function StoppedPage({ onReload }) {
  return html`<div role="alert" class="absolute inset-0 overflow-y-auto bg-panel flex flex-col items-center justify-center gap-1.5 p-6 text-center">
    <span class="text-faint mb-1"><${Icon} name="globe" size=${28} /></span>
    <div class="text-base font-medium">The server for this page has stopped.</div>
    <${Button} class="mt-2" onClick=${onReload}>Reload</${Button}>
  </div>`;
}

// LoadError stands in for a page that failed to load. It covers the
// browser's own error page, which in NusaShell Desktop also gives up its
// slot, so the shell hides that tab.
function LoadError({ error, disabled, onReload }) {
  return html`<div role="alert" class="absolute inset-0 overflow-y-auto bg-panel flex flex-col items-center justify-center gap-1.5 p-6 text-center">
    <span class="text-faint mb-1"><${Icon} name="globe" size=${28} /></span>
    <div class="text-base font-medium">This site can't be reached</div>
    <div class="max-w-80 text-sm text-muted break-words [overflow-wrap:anywhere]">${loadErrorText(error)}</div>
    <div class="text-2xs font-mono text-faint break-all">${error.code}</div>
    <${Button} class="mt-2" disabled=${disabled} onClick=${onReload}>Reload</${Button}>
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
      class=${cx('h-5 px-1.5 rounded-md inline-flex items-center justify-center gap-1 text-2xs font-medium hover:bg-hover', kind === 'cert' ? 'text-bad' : 'text-muted')}>
      ${kind === 'https' ? html`<${Icon} name="lock" size=${11} />` : 'Not secure'}
    </button>
    <${Popover} open=${open} onClose=${() => setOpen(false)} label="Site information" placement="bottom-start" layer="top" class="w-64 p-0">
      <div class="px-3 py-2.5 flex flex-col gap-1">
        <div class="text-sm font-medium truncate">${title}</div>
        ${kind === 'https' && html`<div class="text-xs text-muted">Connection is secure</div>`}
        ${kind === 'http' && html`<div class="text-xs text-muted">Connection is not secure</div>
          <div class="text-xs text-muted">Don't enter passwords or other sensitive information on this site.</div>`}
        ${kind === 'cert' && html`<div class="text-xs font-medium text-bad">Certificate not trusted</div>
          <div class="text-xs text-muted">${cert.host} uses a certificate this browser does not trust (${certCode}). Trust it only if you know this server.</div>
          ${certError && html`<${ErrorBlock} class="mt-1" title="The certificate was not trusted" message=${certError} />`}
          <div class="mt-1.5"><button type="button" disabled=${certBusy}
            onClick=${onTrust}
            class="h-7 px-2.5 rounded-md bg-primary text-primary-fg text-xs font-medium disabled:opacity-50">Trust and reload</button></div>`}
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
        class="h-5 px-1.5 rounded-md inline-flex items-center gap-1 text-2xs font-medium bg-accent/15 text-accent hover:bg-accent/25">
        <${Icon} name="key" size=${11} /> Save login?</button>`
      : html`<button type="button" onClick=${() => setOpen(!open)} aria-label="Saved logins"
        class="h-5 px-1 rounded-md inline-flex items-center justify-center text-muted hover:bg-hover hover:text-fg">
        <${Icon} name="key" size=${12} /></button>`}
    <${Popover} open=${open} onClose=${() => setOpen(false)}
      label=${offer ? 'Save this login?' : `Saved logins for ${host}`} placement="bottom-end" layer="top" class="w-64 py-1">
      ${offer
        ? html`<div class="px-3 pt-2.5 pb-1 flex flex-col gap-0.5">
            <div class="text-sm font-medium">Save this login?</div>
            <div class="text-xs truncate">${offer.username ? `${offer.username} · ${offerHost}` : offerHost}</div>
            <div class="text-xs text-muted">Saved in the ${profile} profile.</div>
          </div>
          <div class="flex justify-end gap-2 px-3 pb-2.5 pt-1.5">
            <button type="button" disabled=${offerBusy} onClick=${() => { setOpen(false); onDecide(false); }}
              class="h-7 px-2.5 rounded-md text-xs text-muted hover:bg-hover disabled:opacity-50">Not now</button>
            <button type="button" disabled=${offerBusy} onClick=${() => { setOpen(false); onDecide(true); }}
              class="h-7 px-2.5 rounded-md bg-primary text-primary-fg text-xs font-medium disabled:opacity-50">Save login</button>
          </div>`
        : html`<div class="px-3 pt-2 pb-1 text-sm font-medium">Saved logins for ${host}</div>
          <div class="flex flex-col">
            ${logins.map((l) => html`<div key=${l.id} class="flex items-center gap-2 px-3 py-1.5">
              <span class="flex-1 min-w-0 truncate text-xs">${l.username || '(no username)'}</span>
              <button type="button" disabled=${autofillBusy} onClick=${() => { setOpen(false); onAutofill(l.id); }}
                class="h-6 px-2 rounded-md text-xs text-muted hover:bg-hover disabled:opacity-50 shrink-0">Fill</button>
            </div>`)}
          </div>`}
    </${Popover}>
  </span>`;
}

// BrowserOptionsMenu is the toolbar's ⋯ menu: profile and device radio
// groups, page zoom, Find in page, the console toggle, and End session.
// Zoom keeps the menu open, so several steps take one visit. Profile and device picks
// keep the selects' old disabled rules; Custom stays listed only while it
// is the mode, and is never selectable.
function BrowserOptionsMenu({ mode, profileDisabled, deviceDisabled, currentProfile, profileOptions, consoleOpen, onConsole, onProfile, onDevice, onEnd, zoom, zoomBusy, onZoom, onFind }) {
  const [menuOpen, setMenuOpen] = useState(false);
  const item = 'w-full flex items-center gap-2 px-3 h-9 text-left text-sm hover:bg-hover disabled:opacity-50 disabled:hover:bg-transparent';
  const pick = (close, fn) => () => { close(); fn(); };
  const radio = (o, fn) => html`<button type="button" role="menuitemradio" aria-checked=${o.checked} disabled=${o.disabled}
    onClick=${pick(() => setMenuOpen(false), () => fn(o.value))} class=${item}>
    <span class="w-4 shrink-0 flex justify-center">${o.checked && html`<${Icon} name="check" size=${13} />`}</span>
    <span class="truncate">${o.text}</span></button>`;
  const zoomOff = deviceDisabled || zoomBusy;
  const deviceItems = [
    ...(mode === 'custom' ? [{ value: 'custom', text: 'Custom', checked: true, disabled: true }] : []),
    ...(mode === '' ? [{ value: '', text: 'Loading device…', checked: false, disabled: true }] : []),
    ...DEVICES.map((d) => ({ value: d.value, text: d.text, checked: mode === d.value, disabled: deviceDisabled })),
  ];
  return html`<span class="relative shrink-0">
    <${IconButton} icon="more" size=${15} label="Browser options" onClick=${() => setMenuOpen(!menuOpen)} />
    <${Popover} open=${menuOpen} onClose=${() => setMenuOpen(false)} label="Browser options" placement="bottom-end" layer="top" class="w-60 py-1">
      <div role="menu">
        ${profileOptions.length > 0 && html`<div role="group" aria-label="Profile">
          <div class="px-3 pt-2 pb-1 text-2xs font-medium uppercase tracking-wide text-faint">Profile</div>
          ${profileOptions.map((o) => radio({ value: o.value, text: o.text, checked: o.value === currentProfile, disabled: profileDisabled }, onProfile))}
        </div>`}
        <div role="group" aria-label="Device">
          <div class="px-3 pt-2 pb-1 text-2xs font-medium uppercase tracking-wide text-faint">Device</div>
          ${deviceItems.map((o) => radio(o, onDevice))}
        </div>
        <div role="separator" class="my-1 border-t border-line"></div>
        <div role="group" aria-label="Zoom" class="flex items-center gap-1 pl-3 pr-2 h-9 text-sm">
          <span class="w-4 shrink-0"></span><span class="flex-1 pl-1">Zoom</span>
          <${IconButton} icon="minus" size=${14} label="Zoom out" disabled=${zoomOff || zoomStep(zoom, -1) === null} onClick=${() => onZoom(zoomStep(zoom, -1))} />
          <button type="button" aria-label=${`Zoom ${zoom}%, reset`} title="Reset zoom" disabled=${zoomOff || zoom === 100} onClick=${() => onZoom(100)}
            class="w-12 h-7 rounded-md text-center tabular-nums hover:bg-hover disabled:hover:bg-transparent">${zoom}%</button>
          <${IconButton} icon="plus" size=${14} label="Zoom in" disabled=${zoomOff || zoomStep(zoom, 1) === null} onClick=${() => onZoom(zoomStep(zoom, 1))} />
        </div>
        <button type="button" role="menuitem" disabled=${!onFind} onClick=${pick(() => setMenuOpen(false), onFind)} class=${item}>
          <span class="w-4 shrink-0"></span><span>Find in page</span></button>
        <button type="button" role="menuitem" onClick=${pick(() => setMenuOpen(false), onConsole)} class=${item}>
          <span class="w-4 shrink-0"></span><span>${consoleOpen ? 'Hide console' : 'Show console'}</span></button>
        <div role="separator" class="my-1 border-t border-line"></div>
        <button type="button" role="menuitem" onClick=${pick(() => setMenuOpen(false), onEnd)} class=${cx(item, 'text-bad')}>
          <span class="w-4 shrink-0"></span><span>End session</span></button>
      </div>
    </${Popover}>
  </span>`;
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
      <h2 class="text-lg font-semibold">Sign in to ${host}</h2>
      <p class="text-sm text-muted">${auth.realm ? auth.realm + ' asks for a username and password.' : 'This site asks for a username and password.'}</p>
      ${auth.origin.startsWith('http:') && html`<p class="text-xs text-muted">Your connection to this site is not private.</p>`}
      ${auth.err && html`<p class="text-xs text-bad" role="alert">${auth.err}</p>`}
      ${login && html`<${Button} kind="primary" class="self-start" disabled=${busy} onClick=${() => onAnswer({ loginId: login.id })}>Use saved login · ${login.username || '(no username)'}</${Button}>`}
      <form noValidate onSubmit=${submit} class="flex flex-col gap-3">
        <${Field} label="Username">
          <${TextInput} inputRef=${userRef} type="text" autocomplete="username" value=${auth.user} disabled=${busy}
            onInput=${(e) => onPatch({ user: e.target.value })} />
        </${Field}>
        <${Field} label="Password" id="browser-auth-pass">
          <span class="relative block">
            <${TextInput} id="browser-auth-pass" class="pr-8" type=${auth.showPass ? 'text' : 'password'} autocomplete="off" value=${auth.pass} disabled=${busy}
              onInput=${(e) => onPatch({ pass: e.target.value })} />
            <button type="button" aria-label=${auth.showPass ? 'Hide password' : 'Show password'} disabled=${busy}
              onClick=${() => onPatch({ showPass: !auth.showPass })}
              class="absolute right-1.5 top-1/2 -translate-y-1/2 size-6 rounded inline-flex items-center justify-center text-muted hover:text-fg hover:bg-hover">
              <${Icon} name=${auth.showPass ? 'eyeOff' : 'eye'} size=${14} /></button>
          </span></${Field}>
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
      <h2 class="text-lg font-semibold">Your connection is not private</h2>
      <p class="text-sm text-muted">${cert.host} uses a certificate this browser does not trust (${code}). Trust it only if you know this server.</p>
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
// TabIcon is the site's own icon, or a globe when it has none or its image
// does not draw.
function TabIcon({ src }) {
  const [broken, setBroken] = useState(false);
  return html`<span class="mr-1.5 size-3.5 shrink-0 inline-flex items-center justify-center" aria-hidden="true">
    ${src && !broken
      ? html`<img src=${src} alt="" draggable="false" class="size-3.5 object-contain" onError=${() => setBroken(true)} />`
      : html`<${Icon} name="globe" size=${13} />`}
  </span>`;
}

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
    <span class="absolute left-4 top-5 whitespace-nowrap rounded-md bg-accent text-accent-fg text-2xs font-medium px-1.5 py-0.5 shadow-pop">${ACTION_LABEL[p.action] || 'Agent'}</span>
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
    <div class="flex items-center gap-2 h-8 px-3 border-b border-line shrink-0 text-xs">
      <${Icon} name="terminal" size=${13} class="text-muted" />
      <span class="font-medium">Console</span>
      <span class="text-faint truncate min-w-0 flex-1">${error || (lines.length ? '' : 'Nothing logged on this page yet')}</span>
      <button type="button" class="h-6 px-2 rounded-md text-muted hover:text-fg hover:bg-hover" title="Clear what is shown"
        onClick=${() => { setSince(Date.now()); setRan([]); }}>Clear</button>
      <${IconButton} icon="x" size=${14} label="Close the console" onClick=${onClose} />
    </div>
    <div ref=${list} role="log" aria-live="polite" class="flex-1 min-h-0 overflow-y-auto font-mono text-xs leading-[1.45]"
      onScroll=${(e) => { const el = e.currentTarget; stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 8; }}>
      ${lines.map((l, i) => html`<div key=${i} class=${cx('flex gap-2 px-3 py-0.5 border-b border-line/50', LEVEL_CLASS[l.level] || 'text-fg')}>
        <span class="w-3 shrink-0 text-faint select-none">${l.level === 'input' ? '›' : l.level === 'result' ? '‹' : ''}</span>
        <pre class="flex-1 min-w-0 whitespace-pre-wrap break-words m-0 font-[inherit]">${l.text}</pre>
      </div>`)}
    </div>
    <div class="flex items-start gap-2 px-3 py-1.5 border-t border-line shrink-0">
      <span class="text-accent font-mono text-xs leading-6 select-none">›</span>
      <textarea value=${script} rows=${Math.min(6, script.split('\n').length)} aria-label="Run JavaScript in the page" placeholder="Run JavaScript in the page — Enter runs, Shift+Enter adds a line"
        spellcheck="false" autocomplete="off" autocapitalize="off" onInput=${(e) => setScript(e.target.value)} onKeyDown=${onKeyDown}
        class="flex-1 min-w-0 resize-none bg-transparent outline-none font-mono text-xs leading-6 placeholder:text-faint"></textarea>
      ${running && html`<span class="text-2xs text-muted leading-6">Running…</span>`}
    </div>
  </section>`;
}

// annotationPickKey is the (epoch, seq) identity a native pick and its
// card result share: the page picker's seq climbs only inside one
// install's epoch, so the pair — never seq alone — names the pick across
// a re-arm or navigation. Empty while no epoched pick stands.
const annotationPickKey = (pick) => pick?.epoch && pick.seq > 0 ? `${pick.epoch}:${pick.seq}` : '';

// useAnnotate is the live view's annotate mode: a hover outline of the
// element under the pointer, a click to mark it, a drag to mark a region,
// or the whole page; each mark then takes a comment before it joins the
// draft. Marks run one at a time; a hover never waits for one.
function useAnnotate(r, id, ready, ann) {
  const [on, setOn] = useState(false);
  const [hover, setHover] = useState(null);
  const [drag, setDrag] = useState(null);
  const [pending, setPending] = useState(null);
  const [picking, setPicking] = useState(false);
  const seq = useRef(0);
  const lastProbe = useRef(0);
  // startedPick is the (epoch, seq) key of the page pick this pane last
  // described natively; handledResult the key of the card answer already
  // consumed. Both survive a re-armed picker whose seq restarts at 1 —
  // only the epoch tells the installs apart.
  const startedPick = useRef(null);
  const handledResult = useRef(null);
  const currentPickKey = annotationPickKey(ann?.pick);
  const set = (v) => {
    setOn(v); setHover(null); setDrag(null); setPending(null);
    if (!v) api.clearAnnotate(id).catch(() => {});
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
  const post = async (body, refuse, nativePick, nativeKey = '') => {
    if (picking || pending) return false;
    setPicking(true); setHover(null);
    try {
      const res = await api.annotatePage(id, { ...body, marker: nextMarker(r) });
      // A native page mark has no card to answer — the page picker only
      // records element and region picks — so it commits at once with
      // no comment and the default screenshot.
      if (nativePick && body.kind === 'page') {
        annotate(r, res, '', true);
        api.clearAnnotate(id).catch(() => {});
        return true;
      }
      setPending({ pick: res, native: !!nativePick, nativeKey });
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
  // chromedp path's friendlier 422/409 mapping does not apply. nativeKey
  // is the pick's (epoch, seq): the page card's answer must name it.
  const pickNative = (body, nativeKey = '') => {
    if (nativeKey) startedPick.current = { id, key: nativeKey };
    return post(body, (e) => toast(errorText(e), 'error'), true, nativeKey);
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
      api.previewAnnotate(id, p.x, p.y).then((res) => {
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
    if (pending?.native) api.clearAnnotate(id).catch(() => {});
  };
  const commit = (comment, screenshot) => {
    if (!pending) return;
    annotate(r, pending.pick, comment.trim(), screenshot);
    consumePick();
    setPending(null);
  };
  const discard = () => { consumePick(); setPending(null); };
  // The page's annotate card answers on the status read: result
  // {epoch, seq, action, comment, screenshot} belongs to the pick whose
  // (epoch, seq) it carries. Add commits the described pick with the
  // card's comment; cancel drops it; either way the page record clears.
  // A result that lands before the describe does waits for pending to
  // fill, and a result for a pick the status has already moved past —
  // a re-arm's fresh pick — is ignored.
  useEffect(() => {
    // A pending native pick the status moved past — disarmed, another
    // pane's pick, or a fresh epoch's pick — drops without the page
    // clear: discard() would consume the NEW pick's records.
    if (pending?.nativeKey && (!ann?.armed || startedPick.current?.id !== id || (currentPickKey && pending.nativeKey !== currentPickKey))) {
      setPending(null);
      return;
    }
    const res = ann?.result;
    const resultKey = annotationPickKey(res);
    const started = startedPick.current;
    const handled = handledResult.current;
    if (!ann?.armed || !resultKey || resultKey !== currentPickKey || started?.id !== id || started.key !== resultKey || (handled?.id === id && handled.key === resultKey)) return;
    if (pending?.nativeKey === resultKey) {
      handledResult.current = started;
      if (res.action === 'add') commit(String(res.comment || ''), !!res.screenshot);
      else discard();
      return;
    }
    if (pending || picking) return; // the describe is still in flight
    // The describe refused while the owner answered the card: the
    // comment is lost, the page record still clears — once, no retry.
    handledResult.current = started;
    api.clearAnnotate(id).catch(() => {});
  }, [ann, currentPickKey, pending, picking, id]);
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
      ${!mark.pending && !mark.drag && mark.hover && html`<span class="absolute left-0 -top-5 max-w-64 truncate px-1.5 h-4.5 leading-[18px] rounded bg-accent text-accent-fg text-2xs font-mono whitespace-nowrap">
        ${'<' + (mark.hover.tagName || '') + '>'}${mark.hover.name ? ' ' + mark.hover.name : ''}</span>`}
    </div>`}
    ${mark.picking && html`<div class="absolute inset-0 flex items-center justify-center pointer-events-none"><span class="px-2.5 py-1 rounded-md bg-panel border border-line text-xs shadow">Marking…</span></div>`}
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
        <b class="text-xs truncate">${annotationLabel(d)}</b>
        <small class="text-2xs text-faint truncate font-mono">${d.kind === 'element' ? d.selector : d.pageUrl}</small>
      </span>
    </div>
    <${TextArea} rows="2" resize=${false} placeholder="Comment for the agent…" aria-label="Comment" value=${comment}
      onInput=${(e) => setComment(e.target.value)}
      onKeyDown=${(e) => {
        if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); submit(); }
        else if (e.key === 'Escape') { e.preventDefault(); mark.discard(); }
      }}></${TextArea}>
    <${Checkbox} checked=${shot} onChange=${setShot} class="text-xs text-muted">
      Include screenshot <span class="text-faint">(badge ${p.marker})</span>
    </${Checkbox}>
    <div class="flex justify-end gap-1.5">
      <button type="button" class="h-7 px-2.5 rounded-md text-xs text-muted hover:bg-hover" onClick=${mark.discard}>Cancel</button>
      <button type="button" class="h-7 px-2.5 rounded-md text-xs bg-primary text-primary-fg hover:opacity-90" onClick=${submit}>Add to message</button>
    </div>
  </div>`;
}
