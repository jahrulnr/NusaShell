// The owner's terminals, shown with xterm.js: a thread's login shell in one
// of its folders, and an agent's interactive sign-in. xterm loads the first
// time a terminal opens.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { emit } from '../lib/store.js';
import { externalMark, externalURL } from '../lib/mdlinks.js';
import { routeExternalClick } from '../lib/extlinks.js';
import { tipAt, hideTip } from '../lib/tooltip.js';
import { Icon } from './icons.js';
import { cx, Button, CommandsBlock, IconButton, Spinner } from './ui.js';
import { RootPicker } from './pickers.js';

let xterm = null;
function loadXterm() {
  if (xterm) return xterm;
  xterm = new Promise((resolve, reject) => {
    if (window.Terminal) { resolve(window.Terminal); return; }
    const css = document.createElement('link');
    css.rel = 'stylesheet';
    css.href = '/vendor/xterm/xterm.css';
    document.head.appendChild(css);
    const load = (src) => new Promise((ok, fail) => {
      const s = document.createElement('script');
      s.src = src;
      s.onload = ok;
      s.onerror = () => fail(new Error('Could not load the terminal.'));
      document.head.appendChild(s);
    });
    load('/vendor/xterm/xterm.js').then(() => load('/vendor/xterm/addon-web-links.js')).then(() => resolve(window.Terminal), (e) => { xterm = null; reject(e); });
  });
  return xterm;
}

const cssVar = (name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim();
const theme = () => ({ background: cssVar('--bg'), foreground: cssVar('--fg'), cursor: cssVar('--accent'), selectionBackground: cssVar('--accent') + '55' });

// termTip shows the app's own tooltip for a hovered terminal link that
// really leaves the app: the glyph grid cannot carry an element, so the
// bubble anchors to the pointer and carries the same external mark and
// canonical destination an anchor would. Anything internal stays silent.
const termTip = (event, uri, show) => {
  if (!show) { hideTip(); return; }
  const url = externalURL(uri);
  if (!url) { hideTip(); return; }
  const tip = document.createElement('span');
  tip.className = 'inline-flex items-center gap-1.5';
  tip.innerHTML = externalMark();
  const label = document.createElement('span');
  label.textContent = url;
  tip.append(label);
  tipAt(event.clientX, event.clientY, tip);
};

// osc8Fallback is the activation the bundled xterm gives an OSC 8 link
// when no linkHandler claims it — its confirm, then a blank window with
// the opener cleared before the address lands. linkHandler.activate
// replaces that default wholesale, so a link the router declines gets it
// back here unchanged.
const osc8Fallback = (uri) => {
  if (!confirm(`Do you want to navigate to ${uri}?\n\nWARNING: This link could potentially be dangerous`)) return;
  const w = window.open();
  if (w) {
    try { w.opener = null; } catch { /* the host refused the clear */ }
    w.location.href = uri;
  } else console.warn('Opening link blocked as opener could not be cleared');
};

// osc8Link activates an OSC 8 hyperlink: the desktop shell routes an
// external one into the thread's browser pane; everything else keeps the
// bundled confirmation and opener behavior it always had.
const osc8Link = (event, uri) => {
  if (!routeExternalClick(event, uri)) osc8Fallback(uri);
};

// termLink activates a plain web-links addon URL: the same router first,
// then the window.open the addon links always had — never over a click
// something already prevented.
const termLink = (event, uri) => {
  if (routeExternalClick(event, uri) || event?.defaultPrevented) return;
  window.open(uri, '_blank', 'noopener');
};

// fit sizes the terminal to its box in whole cells.
function fit(term, box) {
  const cell = term._core?._renderService?.dimensions?.css?.cell;
  const w = cell?.width || 7.8, h = cell?.height || 17;
  const cols = Math.max(20, Math.floor((box.clientWidth - 12) / w));
  const rows = Math.max(5, Math.floor((box.clientHeight - 8) / h));
  if (cols !== term.cols || rows !== term.rows) term.resize(cols, rows);
}

// useXterm runs xterm.js in box, joined to the terminal socket at path
// (query params added, the size last); a change of path, params, gen or
// enabled starts it again — enabled false holds the socket back until the
// caller knows which session to attach. It answers where the socket
// stands and the terminal.
export function useXterm(box, path, params, gen, failed, enabled = true) {
  const term = useRef(null);
  const [st, setSt] = useState({ status: 'connecting' });
  const key = path + '?' + new URLSearchParams(params) + (enabled ? '' : '&held');
  useEffect(() => {
    let closed = false;
    let observer;
    let ws;
    setSt({ status: 'connecting' });
    if (!enabled) return;
    loadXterm().then((Terminal) => {
      if (closed) return;
      const t = new Terminal({
        cursorBlink: true, fontSize: 13, fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace', theme: theme(), allowProposedApi: false,
        // OSC 8 hyperlinks activate through the core's linkHandler —
        // without it xterm falls back to a native confirm() dialog, and
        // the protocol filter stays at its http(s) default.
        linkHandler: {
          activate: osc8Link,
          hover: (event, uri) => termTip(event, uri, true),
          leave: (event, uri) => termTip(event, uri, false),
        },
      });
      if (window.WebLinksAddon) t.loadAddon(new window.WebLinksAddon.WebLinksAddon(termLink, {
        hover: (event, text) => termTip(event, text, true),
        leave: (event, text) => termTip(event, text, false),
      }));
      t.open(box.current);
      term.current = t;
      fit(t, box.current);
      const q = new URLSearchParams(params);
      q.set('cols', t.cols);
      q.set('rows', t.rows);
      const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
      ws = new WebSocket(`${proto}//${location.host}${path}?${q}`);
      ws.binaryType = 'arraybuffer';
      const send = (m) => { if (ws.readyState === 1) ws.send(JSON.stringify(m)); };
      ws.onmessage = (e) => {
        if (closed) return;
        if (typeof e.data !== 'string') { t.write(new Uint8Array(e.data)); return; }
        const m = JSON.parse(e.data);
        if (m.type === 'ready') { setSt({ status: 'open', cwd: m.cwd, session: m.session, state: m.state }); t.focus(); }
        else if (m.type === 'exit') setSt({ status: 'exited', message: m.message, ok: m.ok });
      };
      ws.onclose = () => {
        if (closed) return;
        setSt((s) => (s.status === 'exited' ? s : { status: 'error', message: s.status === 'connecting' ? failed : 'The connection to the terminal dropped.' }));
      };
      t.onData((data) => send({ type: 'input', data }));
      t.onResize(({ cols, rows }) => send({ type: 'resize', cols, rows }));
      observer = new ResizeObserver(() => { if (box.current?.clientWidth) fit(t, box.current); });
      observer.observe(box.current);
    }, (e) => { if (!closed) setSt({ status: 'error', message: e.message }); });
    return () => {
      closed = true;
      observer?.disconnect();
      ws?.close();
      term.current?.dispose();
      term.current = null;
    };
  }, [key, gen, enabled]);
  return { st, term };
}

// termName labels a session tab: the folder its shell works in.
const termName = (s) => {
  const parts = (s.cwd || '').split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] || s.cwd || 'terminal';
};

// termTabNames labels the whole roster once: tabs that share a folder name
// are numbered in list order — "app", "app 2", "app 3".
const termTabNames = (sessions) => {
  const names = new Map();
  const seen = new Map();
  for (const s of sessions) {
    const base = termName(s);
    const n = (seen.get(base) || 0) + 1;
    seen.set(base, n);
    names.set(s.id, n > 1 ? `${base} ${n}` : base);
  }
  return names;
};

// TerminalPane is the place's detachable owner terminals: the server's
// session list as tabs, "+" for a new shell, × to kill one. The socket
// attaches by session id — the scrollback replays, then output streams —
// so a room switch or a reload loses nothing. The selected session is
// kept on the room's view like the Files pane's folder.
export function TerminalPane({ room: r, place, roots, active }) {
  const box = useRef();
  const [cwd, setCwd] = useState('');
  const [gen, setGen] = useState(0);
  const [list, setList] = useState({ status: 'loading', sessions: [], placeUsed: 0, placeMax: 0, totalUsed: 0, totalMax: 0, blocked: null });
  const [sel, setSel] = useState(() => r.panes?.terminal?.session || null);
  const [decided, setDecided] = useState(false);
  const [notice, setNotice] = useState('');
  const retried = useRef(false);
  const placeKey = JSON.stringify(place) + '|' + (r.id || '');
  const path = r.id ? `/api/conversations/${encodeURIComponent(r.id)}/terminal` : '/api/terminal';
  const params = { ...(r.id ? {} : place), ...(sel ? { session: sel } : {}), ...(cwd ? { cwd } : {}) };
  // A host whose workload boundary is unavailable refuses every open:
  // the pane shows why and the administrator's commands instead of a
  // socket that could only fail.
  const blocked = list.blocked || null;
  const { st, term } = useXterm(box, path, params, gen,
    sel ? 'That terminal is gone.' : 'Could not start the terminal here. The thread may work on another machine or have no folder.',
    decided && !blocked);
  useEffect(() => { if (active && term.current) { fit(term.current, box.current); term.current.focus(); } }, [active]);

  const applyRoster = (res) => setList({
    status: 'ready', sessions: res.data || [],
    placeUsed: res.placeUsed || 0, placeMax: res.placeMax || 0,
    totalUsed: res.totalUsed || 0, totalMax: res.totalMax || 0,
    blocked: res.blocked || null,
  });
  const refresh = () => api.terminals(place).then(applyRoster,
    (e) => setList((l) => ({ ...l, status: 'error', error: errorText(e) })));
  useEffect(() => {
    refresh();
    const t = setInterval(refresh, 15000);
    return () => clearInterval(t);
  }, [placeKey]);
  // A failed list still lets the socket start — it opens a new session,
  // the same fallback the pane had before sessions existed.
  useEffect(() => { if (!decided && list.status === 'error') setDecided(true); }, [decided, list.status]);

  // pick selects a session tab and keeps the choice on the room's view;
  // null means the next socket starts a new session.
  const pick = (id) => {
    setSel(id || null);
    r.panes = { ...(r.panes || {}), terminal: { session: id || '' } };
    emit();
  };

  // Once the list is in, the kept selection wins when it still exists;
  // else the newest live session, else any session, else a new one.
  useEffect(() => {
    if (decided || list.status !== 'ready') return;
    setDecided(true);
    const saved = r.panes?.terminal?.session || '';
    if (saved && list.sessions.some((s) => s.id === saved)) return;
    const next = list.sessions.find((s) => s.state === 'live') || list.sessions[0];
    pick(next ? next.id : null);
  }, [decided, list.status]);

  // A socket that started a session names it in ready: it becomes the
  // selected tab. An exit refreshes the list so the tab shows ended.
  useEffect(() => {
    if (st.session && st.session !== sel) { pick(st.session); refresh(); }
  }, [st.session]);
  useEffect(() => { if (st.status === 'exited') refresh(); }, [st.status]);

  // An attach that fails means the session is gone: refresh, move to a
  // live sibling or a fresh terminal.
  useEffect(() => {
    if (st.status !== 'error' || !sel) return;
    api.terminals(place).then((res) => {
      applyRoster(res);
      const sessions = res.data || [];
      if (!sessions.some((s) => s.id === sel)) {
        const next = sessions.find((s) => s.state === 'live') || sessions[0];
        pick(next ? next.id : null);
        setGen((n) => n + 1);
      }
    }).catch(() => {});
  }, [st.status]);

  // Coming back to a pane whose socket died retries the attach once.
  useEffect(() => { if (!active) retried.current = false; }, [active]);
  useEffect(() => {
    if (active && st.status === 'error' && !retried.current) {
      retried.current = true;
      setGen((n) => n + 1);
    }
  }, [active, st.status]);

  const capMsg = list.placeMax && list.placeUsed >= list.placeMax
    ? `This thread already has ${list.placeMax} terminals. Kill one to open another.`
    : list.totalMax && list.totalUsed >= list.totalMax
      ? `NusaShell is running ${list.totalMax} terminals. Kill one to open another.`
      : '';
  const create = () => {
    if (capMsg) { setNotice(capMsg); return; }
    setNotice('');
    pick(null);
    setGen((n) => n + 1);
  };
  const kill = async (id) => {
    try {
      await api.killTerminal(place, id);
    } catch (e) {
      setNotice(errorText(e));
      return;
    }
    try {
      const res = await api.terminals(place);
      applyRoster(res);
      if (sel === id) {
        const next = (res.data || []).find((s) => s.state === 'live') || (res.data || [])[0];
        pick(next ? next.id : null);
        setGen((n) => n + 1);
      }
    } catch { /* the interval refresh covers it */ }
  };

  // Check again asks the host whether local commands work again: the list
  // read probes it, and when the block clears the socket starts on the
  // next render.
  const [checking, setChecking] = useState(false);
  const recheck = async () => {
    setChecking(true);
    try { applyRoster(await api.terminals(place)); }
    catch (e) { setNotice(errorText(e)); }
    setChecking(false);
  };
  if (blocked) {
    return html`<div class="flex-1 min-h-0 overflow-y-auto grid place-items-center p-4" data-terminal-blocked>
      <div class="w-full max-w-sm text-center">
        <span class="mx-auto size-10 rounded-xl bg-raised flex items-center justify-center text-muted"><${Icon} name="alert" size=${18} /></span>
        <h3 class="mt-3 font-medium">Terminal is not available here</h3>
        <p class="mt-1 text-sm text-muted">${blocked.message}</p>
        ${blocked.commands?.length > 0 && html`<${CommandsBlock} commands=${blocked.commands} class="mt-3 text-left" />`}
        ${blocked.note && html`<p class="mt-2 text-left text-xs text-muted">${blocked.note}</p>`}
        <div class="mt-3"><${Button} kind="ghost" busy=${checking} disabled=${checking} onClick=${recheck}>Check again</${Button}></div>
      </div>
    </div>`;
  }

  const where = st.cwd || cwd || roots.list?.[0] || '';
  // A folder pick is a new terminal in that folder: the socket drops the
  // session id so the server starts a shell there, and the old session
  // stays on the roster. The folder already in use is a no-op.
  const pickFolder = (p) => {
    if (!p || p === where) return;
    if (capMsg) { setNotice(capMsg); return; }
    setNotice('');
    setCwd(p);
    pick(null);
    setGen((n) => n + 1);
  };
  const names = termTabNames(list.sessions);
  return html`
    <div class="flex items-center gap-1 h-9 px-2 border-b border-line shrink-0">
      <div class="flex items-center gap-0.5 flex-1 min-w-0 overflow-x-auto">
        ${list.sessions.map((s) => {
          const name = names.get(s.id) || termName(s);
          return html`<span key=${s.id} class=${cx('flex items-center shrink-0 rounded-md text-xs', sel === s.id ? 'bg-hover text-fg' : 'text-muted hover:bg-hover hover:text-fg')}>
            <button type="button" onClick=${() => pick(s.id)} title=${s.cwd} class="h-7 pl-2 pr-1 flex items-center gap-1 max-w-[9rem]">
              <span class=${cx('size-1.5 rounded-full shrink-0', s.state === 'live' ? 'bg-ok' : 'bg-faint')}></span>
              <span class="truncate">${name}</span>
            </button>
            <${IconButton} icon="x" size=${11} label=${'Kill ' + name} onClick=${() => kill(s.id)} class="size-5 mr-0.5" />
          </span>`;
        })}
        <${IconButton} icon="plus" size=${14} label="New terminal" onClick=${create} class="size-7 shrink-0" />
      </div>
      ${(roots.list || []).length > 1 && html`<div class="min-w-0 max-w-[45%]"><${RootPicker} roots=${roots} path=${where} onPick=${pickFolder} /></div>`}
    </div>
    ${notice && html`<div class="flex items-center gap-2 px-3 py-2 border-b border-line text-xs shrink-0" role="status">
      <span class="flex-1 min-w-0">${notice}</span>
      <button type="button" class="h-6 px-2 rounded-md border border-line hover:bg-hover" onClick=${() => setNotice('')}>Dismiss</button>
    </div>`}
    ${!notice && st.status !== 'open' && st.status !== 'connecting' && html`<div class="flex items-center gap-2 px-3 py-2 border-b border-line text-xs shrink-0" role="status">
      <${Icon} name=${st.status === 'exited' && st.ok ? 'info' : 'alert'} size=${14} class=${st.status === 'exited' && st.ok ? 'text-muted' : 'text-warn'} />
      <span class="flex-1 min-w-0">${st.message}</span>
      <button type="button" class="h-6 px-2 rounded-md border border-line hover:bg-hover"
        onClick=${st.status === 'exited' ? create : () => setGen((n) => n + 1)}>${st.status === 'exited' ? 'Start a new terminal' : 'Start again'}</button>
    </div>`}
    <div class="relative flex-1 min-h-0 bg-bg">
      ${st.status === 'connecting' && html`<div class="absolute inset-0 grid place-items-center text-muted text-sm pointer-events-none"><span class="flex items-center gap-2"><${Spinner} size=${12} /> Starting the terminal…</span></div>`}
      <div ref=${box} class="absolute inset-0 pl-2 pt-1"></div>
    </div>`;
}
