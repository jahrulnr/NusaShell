// NusaShell WebUI entry: theme, layout shell, and boot.
import { html, render, useEffect, useRef } from '/vendor/preact/htm-preact.mjs';
import { useStore, state, emit, setPref, toast } from './lib/store.js';
import { start } from './lib/chat.js';
import { api, setCsrf, onUnauthenticated, errorText } from './lib/api.js';
import { keySignInCallbackPath, finishKeySignIn } from './lib/keysignin.js';
import { LoginView } from './components/login.js';
import { Spinner, ErrorBlock, PageBoundary } from './components/ui.js';
import { Sidebar } from './components/sidebar.js';
import { ChatView, HomeView, MissingView, OpeningView } from './components/chat.js';
import { SettingsView, SettingsNav } from './components/settings.js';
import { TelemetryView } from './components/telemetry.js';
import { LeaderboardView } from './components/leaderboard.js';
import { ConfirmHost, NameConflictHost, Toasts } from './components/ui.js';
import { installTooltips } from './lib/tooltip.js';
import { installExternalLinkRouting } from './lib/extlinks.js';
import { FilePreview } from './components/preview.js';
import { ProjectEditor } from './components/projects.js';
import { PaneSplitter } from './components/splitter.js';

const dark = window.matchMedia('(prefers-color-scheme: dark)');
function applyAppearance() {
  const root = document.documentElement;
  const { theme, font } = state.prefs;
  root.dataset.theme = theme === 'system' ? (dark.matches ? 'dark' : 'light') : theme;
  if (font) root.dataset.font = font; else delete root.dataset.font;
}
dark.addEventListener('change', applyAppearance);

// The drawer is shown only below the md breakpoint. Widening the window while it is
// open would leave it "open" with nothing showing it, and its held toasts with it.
const desktop = window.matchMedia('(min-width: 768px)');
desktop.addEventListener('change', (e) => { if (e.matches) state.sidebarOpen = false; });
// A tablet keeps its own sidebar width: one dragged on a wide screen would
// take half of a tablet's. The width is re-read when the window crosses it.
const tablet = window.matchMedia('(min-width: 768px) and (max-width: 1023.98px)');
tablet.addEventListener('change', () => emit());

function App() {
  const s = useStore();
  const sidebar = useRef();
  useEffect(applyAppearance, [s.prefs.theme, s.prefs.font]);
  if (s.auth.phase === 'checking') {
    return html`<div class="h-full flex items-center justify-center text-muted gap-2"><${Spinner} /> Connecting…</div>`;
  }
  if (s.auth.phase === 'error') {
    return html`<div class="h-full flex items-center justify-center px-4"><${ErrorBlock} class="max-w-md w-full" title="Cannot reach the server" message=${s.auth.error} onRetry=${boot} /></div>`;
  }
  if (s.auth.phase === 'login') return html`<${LoginView} onLoggedIn=${loggedIn} />`;
  const view = s.route.view === 'chat'
    ? html`<${ChatView} key=${s.route.id} id=${s.route.id} />`
    : s.route.view === 'telemetry' ? html`<${TelemetryView} />`
    : s.route.view === 'leaderboard' ? html`<${LeaderboardView} />`
    : s.route.view === 'settings' ? html`<${SettingsView} />`
      : s.route.view === 'missing' ? html`<${MissingView} path=${s.route.path} />`
      : s.route.view === 'opening' ? html`<${OpeningView} />`
        : html`<${HomeView} />`;
  const close = () => { state.sidebarOpen = false; emit(); };
  // Settings takes over the sidebar: its pages instead of the threads. The rail is a
  // desktop mode of the threads only; the drawer always shows the full list.
  const settings = s.route.view === 'settings';
  const compact = !settings && s.prefs.threadSidebarCollapsed === true;
  const desktopNav = settings ? html`<${SettingsNav} />`
    : html`<${Sidebar} compact=${compact} onToggleCompact=${() => setPref('threadSidebarCollapsed', !compact)} />`;
  const drawerNav = settings ? html`<${SettingsNav} />` : html`<${Sidebar} />`;
  const widthPref = tablet.matches ? 'threadSidebarWidthTablet' : 'threadSidebarWidth';
  return html`<div class="flex flex-col h-full">
    <div class="flex flex-1 min-h-0">
      <aside ref=${sidebar} id="thread-sidebar"
        style=${{ '--pane-width': s.prefs[widthPref] ? `${s.prefs[widthPref]}px` : '' }}
        data-collapsed=${compact ? '' : undefined}
        class="thread-sidebar relative hidden md:flex shrink-0 border-r border-line">
        ${desktopNav}
        ${!compact && html`<${PaneSplitter} key=${widthPref} edge="left" label="Resize threads sidebar" panelRef=${sidebar} pref=${widthPref} />`}
      </aside>
      ${s.sidebarOpen && html`<div class="md:hidden fixed inset-0 z-40 flex" data-overlay=${''} onKeyDown=${(e) => e.key === 'Escape' && close()}>
        <div class="w-[min(300px,86vw)] h-full border-r border-line shadow-pop">${drawerNav}</div>
        <button class="flex-1 bg-black/50" aria-label="Close sidebar" onClick=${close}></button>
      </div>`}
      <main class="flex-1 min-w-0 h-full"><${PageBoundary} route=${s.route}>${view}</${PageBoundary}></main>
      <${FilePreview} />
      <${ProjectEditor} />
      <${Toasts} />
      <${ConfirmHost} />
      <${NameConflictHost} />
    </div>
  </div>`;
}

// boot asks whether a login is needed before anything else talks to the
// server; the socket and data loads start only with a usable session.
let started = false;
// A key sign-in callback is a fresh page load on /key-sign-in/…: the
// vendor's code is exchanged once, before the router reads the hash that
// finishKeySignIn rewrites. The flag keeps a retried boot from completing
// a second time — the session is single-use server-side.
let keySignInDone = false;
async function boot() {
  state.auth = { ...state.auth, phase: 'checking', error: null };
  emit();
  try {
    const st = await api.authStatus();
    state.auth.required = st.required;
    state.auth.hasPassword = !!st.hasPassword;
    if (st.required && !st.authenticated) { state.auth.phase = 'login'; emit(); return; }
    setCsrf(st.csrfToken);
    state.auth.phase = 'ready';
    if (!keySignInDone) {
      keySignInDone = true;
      if (keySignInCallbackPath(location.pathname)) {
        await finishKeySignIn({
          pathname: location.pathname,
          search: location.search,
          api,
          replaceState: (h) => history.replaceState(null, '', h),
          toast,
        });
      }
    }
    if (!started) { started = true; start(); }
  } catch (err) {
    state.auth.phase = 'error';
    state.auth.error = errorText(err);
  }
  emit();
}

function loggedIn() {
  // A session that lapsed mid-use reloads into a clean state; a fresh one
  // boots, which also reads the product mode.
  if (started) { location.reload(); return; }
  boot();
}

onUnauthenticated(() => { if (state.auth.phase !== 'login') { state.auth.phase = 'login'; emit(); } });

applyAppearance();
installTooltips();
installExternalLinkRouting();
boot();
const root = document.getElementById('app');
root.textContent = '';
render(html`<${App} />`, root);
sessionStorage.removeItem('bootTries'); // index.html counts the loads that failed
