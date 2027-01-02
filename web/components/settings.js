// Settings workspace: providers, agents, application settings, tool
// catalog, and about/update. Global scope only — per-thread choices live in
// the composer.
import { html, useEffect, useLayoutEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, setPref, toast, emit, state, askConfirm } from '../lib/store.js';
import { api, errorText, setCsrf } from '../lib/api.js';
import { loadProviders, loadUsage, navigate, deleteAllRooms, loadBoss, bossHeartbeat } from '../lib/chat.js';
import { useSettingsDoc, getPath, DUR_UNIT_MS, durationIn, durationText } from '../lib/settings.js';
import { useFreshness } from '../lib/freshness.js';
import { FIELDS, NOTIFY_LABELS } from '../lib/settings-fields.js';
import { openSetting } from '../lib/settings-target.js';
import { ensureSkillsRoute, skillsRouteState, watchSkillsRoute } from '../lib/skills.js';
import { API_STYLES, AGGREGATORS, STYLE_SHORT, MODEL_TYPES, UNUSED_MODEL_TYPES, PROMPT_CACHE_TTLS, promptCacheTtlValue, REASONING_SUMMARIES, VERBOSITIES, credentialBadge, signInLabel, providersForTab, presetsForTab, presetsWithoutProviders, connectLabel, presetProviderDocument, PROVIDERS_PAGE_INTRO, OAUTH_PROVIDERS_INTRO, OAUTH_PROVIDERS_EMPTY } from '../lib/providers.js';
import { useProviderSignIn } from '../lib/signin.js';
import { keySignInLabel, KEY_SIGN_IN_HINT } from '../lib/keysignin.js';
import { Icon } from './icons.js';
import { cx, Button, Card, Checkbox, Dialog, Disclosure, ErrorBlock, EmptyState, ExternalLink, Field, PageHeader, Row, Section, Select, Spinner, Tabs, TextInput, Toggle, TabIntro, fmtTokens, TextArea } from './ui.js';
import { NumberField } from './fields.js';
import { MenuButton } from './chat.js';
import { WindowControls } from './window-controls.js';
import { priceLabel } from '../lib/setup.js';
import { Agents } from './agents.js';
import { Channels } from './channels.js';
import { Contacts } from './contacts.js';
import { Automations } from './automations.js';
import { Watchers } from './watchers.js';
import { Memory } from './memory.js';
import { Skills } from './skills.js';
import { WebSearch } from './websearch.js';
import { Plugins } from './plugins.js';
import { Hooks } from './hooks.js';
import { Computer } from './computer.js';
import { SSHMachines } from './sshmachines.js';
import { DesktopPet } from './pet.js';
import { hasDesktopPet } from '../lib/desktopshell.js';
import { McpServers, BrowserSetup, BrowserAgentPages, BrowserLogins } from './mcp.js';
import { BrowserProfiles } from './browserprofiles.js';
import { ToolCatalog } from './toolcatalog.js';
import { Models } from './models.js';
import { DockerMachines } from './dockermachines.js';
import { Llama } from './llama.js';
import { Combos } from './combos.js';
import { Fusions } from './fusions.js';
import { heartbeatModel } from './boss.js';
import { searchSettings } from './settings-index.js';
import { Personas } from './personas.js';
import { BackupPage } from './backup.js';
import { optionCount } from './media-options.js';
import { Markdown } from './transcript.js';
import { settleInstall } from '../lib/install.js';
import { modelPresets, presetProvider, presetHref } from '../lib/modelpresets.js';
import { searchItems, searchMatches } from '../lib/search.js';
import { providerDialogKept, keepProviderDialog } from '../lib/provider-dialog-state.js';
import { WindowedList } from './windowed-list.js';
import { LogoWave } from './wave.js';

// SECTIONS are the settings pages, grouped as the settings sidebar shows
// them. The sidebar replaces the thread list while Settings is open. `also`
// names the other routes a page owns as its tabs: #/settings/agents is the
// Providers page on its ACP tab, so the nav and the header name Providers.
export const SECTION_GROUPS = [
  { label: 'Runtimes', items: [
    { id: 'providers', label: 'Providers', icon: 'server', desc: 'Model APIs, account sign-ins, and ACP agents', also: ['oauth', 'agents'] },
    { id: 'models', label: 'Models', icon: 'spark', desc: 'Text, image, video, audio roles' },
    { id: 'llama', label: 'llama.cpp', icon: 'chip', desc: 'Models that run on this computer' },
    { id: 'combos', label: 'Combos', icon: 'shuffle', desc: 'Models that stand in for each other' },
    { id: 'fusions', label: 'Fusions', icon: 'link', desc: 'Lead and sidekick pairs' },
  ] },
  { label: 'Capabilities', items: [
    { id: 'tools', label: 'Tools', icon: 'tool', desc: 'Browser, MCP servers, catalog', also: ['browser', 'catalog'] },
    { id: 'web', label: 'Web search', icon: 'globe', desc: 'Sources, keys, limits' },
    { id: 'memory', label: 'Memory', icon: 'layers', desc: 'What threads remember' },
    { id: 'skills', label: 'Skills', icon: 'file', desc: 'What your agents know how to do' },
    { id: 'plugins', label: 'Plugins', icon: 'plug', desc: 'Skills, commands, and tools' },
    { id: 'hooks', label: 'Hooks', icon: 'terminal', desc: 'Commands run at fixed points of a turn' },
    { id: 'computer', label: 'Computer use', icon: 'fit', desc: 'See the screen, click, and type' },
    { id: 'ssh', label: 'SSH machines', icon: 'server', desc: 'Where threads can work over SSH' },
    { id: 'docker', label: 'Docker machines', icon: 'box', desc: 'Containers threads can work in' },
  ] },
  { label: 'Reach', items: [
    { id: 'channels', label: 'Channels', icon: 'message', desc: 'WhatsApp, Telegram' },
    { id: 'contacts', label: 'Contacts', icon: 'book', desc: 'Who may talk on WhatsApp and Telegram' },
    { id: 'automations', label: 'Automations', icon: 'clock', desc: 'Scheduled prompts' },
  ] },
  { label: 'App', items: [
    { id: 'profile', label: 'Profile', icon: 'user', desc: 'You, and the assistant you want' },
    { id: 'personas', label: 'Personas', icon: 'compass', desc: 'How threads work: agent, creator, …' },
    { id: 'boss', label: 'NusaBoss', icon: 'shield', desc: 'Resident assistant, heartbeat' },
    { id: 'pet', label: 'Desktop pet', icon: 'bot', desc: 'A companion that shows threads working' },
    { id: 'general', label: 'General', icon: 'sliders', desc: 'Appearance, limits, account', also: ['notifications', 'conversation', 'server'] },
    { id: 'backup', label: 'Backup & restore', icon: 'download', desc: 'Save this install to a file, or restore one' },
    { id: 'about', label: 'About', icon: 'info', desc: 'Version and updates' },
  ] },
];
const SECTIONS = SECTION_GROUPS.flatMap((g) => g.items);
const sectionOf = (id) => SECTIONS.find((x) => x.id === id || x.also?.includes(id)) || SECTIONS[0];

// The nav and the page share one answer: a server that has no skills route
// must not keep a row that opens an error.
function useSkillsRoute() {
  const [route, setRoute] = useState(skillsRouteState());
  useEffect(() => {
    setRoute(skillsRouteState());
    ensureSkillsRoute();
    return watchSkillsRoute(setRoute);
  }, []);
  return route;
}

// Skills has a row only once the server has answered for it. Until then the
// row is absent: a row that appears and then vanishes is worse than one that
// arrives a moment late. The desktop pet has one only inside the desktop
// shell, which is the one place it can appear.
function groupsFor(route) {
  const absent = new Set();
  if (route !== 'offered') absent.add('skills');
  if (!hasDesktopPet()) absent.add('pet');
  return SECTION_GROUPS.map((g) => ({ ...g, items: g.items.filter((item) => !absent.has(item.id)) }));
}

let navs = 0;

// SettingsNav is the sidebar while Settings is open: back to the threads, a
// search over every page and setting, then the pages by group. While the search
// holds text its results take the groups' place.
export function SettingsNav() {
  const s = useStore();
  const skillsRoute = useSkillsRoute();
  const current = sectionOf(s.route.section).id;
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const input = useRef(null);
  const list = useRef(null);
  // The hidden sidebar and the phone drawer can be mounted together.
  const [listId] = useState(() => 'settings-found-' + ++navs);
  const groups = groupsFor(skillsRoute);
  const searching = !!query.trim();
  const found = searching ? searchSettings(query, groups.flatMap((g) => g.items)) : [];
  // The row that is current must be in view: on load, after a page change, and
  // when the groups come back or grow a row. The same holds for the result the
  // arrow keys are on.
  useEffect(() => {
    list.current?.querySelector(searching ? '[aria-selected="true"]' : '[aria-current="page"]')?.scrollIntoView?.({ block: 'nearest' });
  }, [current, searching, skillsRoute, active, query]);
  useEffect(() => {
    const onKey = (e) => {
      if (e.key !== '/' || e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.target?.closest?.('input, textarea, select, [contenteditable], [role="dialog"]')) return;
      // The sidebar stays mounted but hidden on a phone, where the drawer has its own.
      if (!input.current || input.current.offsetParent === null) return;
      e.preventDefault();
      input.current.focus();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);
  const search = (text) => { setQuery(text); setActive(0); };
  const open = (hit) => { search(''); input.current?.blur(); openSetting(hit.href, hit.target); };
  const onKeyDown = (e) => {
    if (e.key === 'Escape') {
      // The first Escape only clears; it must not also close the phone drawer.
      if (query) { e.preventDefault(); e.stopPropagation(); search(''); } else input.current?.blur();
      return;
    }
    if (!found.length || e.isComposing) return;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      setActive((active + (e.key === 'ArrowDown' ? 1 : found.length - 1)) % found.length);
    } else if (e.key === 'Enter') { e.preventDefault(); open(found[active]); }
  };
  return html`<nav aria-label="Settings" class="flex flex-col h-full w-full bg-panel">
    <div class="flex items-center gap-1 px-2 h-12 shrink-0">
      <a href=${s.returnTo || '#/'} class="flex items-center gap-2 h-8 px-2 rounded-lg text-muted hover:text-fg hover:bg-hover text-sm">
        <${Icon} name="chevronLeft" /> Back to threads
      </a>
    </div>
    <div class="px-4 pb-2 text-lg font-semibold">Settings</div>
    <div class="relative px-3 pb-2 shrink-0">
      <span class="absolute left-5.5 top-2 text-faint pointer-events-none"><${Icon} name="search" size=${15} /></span>
      <${TextInput} inputRef=${input} type="search" class="pl-8" placeholder="Search settings"
        aria-label="Search settings" aria-keyshortcuts="/" autocomplete="off" spellcheck="false"
        role="combobox" aria-autocomplete="list" aria-expanded=${searching} aria-controls=${listId}
        aria-activedescendant=${found.length ? listId + '-' + active : undefined}
        value=${query} onInput=${(e) => search(e.target.value)} onKeyDown=${onKeyDown} />
    </div>
    <div ref=${list} class="flex-1 min-h-0 overflow-y-auto px-2 pb-3">
      ${searching && html`<div id=${listId} role="listbox" aria-label="Search results" class="flex flex-col gap-px">
        ${found.map((x, i) => html`<a key=${x.key} id=${listId + '-' + i} href=${x.href} role="option" tabindex="-1" aria-selected=${i === active}
          onClick=${(e) => { if (e.ctrlKey || e.metaKey || e.shiftKey) return; e.preventDefault(); open(x); }}
          class=${cx('flex items-center gap-2.5 px-2.5 py-1.5 rounded-lg', i === active ? 'bg-hover text-fg' : 'text-muted hover:text-fg hover:bg-hover')}>
          <${Icon} name=${x.icon} size=${16} class="shrink-0" />
          <span class="min-w-0"><span class="block text-sm leading-5 truncate">${x.title}</span>
            ${x.where && html`<span class="block text-2xs text-faint truncate">${x.where}</span>`}</span>
        </a>`)}
      </div>`}
      ${searching && !found.length && html`<p role="status" class="px-2.5 py-2 text-sm text-muted break-words">No settings match “${query.trim()}”.</p>`}
      ${!searching && groups.map((g) => html`<div key=${g.label} class="mt-1">
        <div class="px-2.5 pt-2 pb-1 text-xs text-faint">${g.label}</div>
        <ul class="flex flex-col gap-px">${g.items.map((x) => html`<li key=${x.id}>
          <a href=${'#/settings/' + x.id} aria-current=${x.id === current ? 'page' : undefined}
            class=${cx('flex items-center gap-2.5 px-2.5 h-8 rounded-lg text-sm', x.id === current ? 'bg-hover text-fg' : 'text-muted hover:text-fg hover:bg-hover')}>
            <${Icon} name=${x.icon} size=${16} class=${cx('shrink-0', x.id === current && 'text-accent')} />
            <span class="truncate">${x.label}</span>
          </a></li>`)}</ul>
      </div>`)}
    </div>
  </nav>`;
}

export function SettingsView() {
  const s = useStore();
  const skillsRoute = useSkillsRoute();
  const page = sectionOf(s.route.section);
  // The route itself when the page owns it as a tab, else the page's own.
  const section = page.also?.includes(s.route.section) ? s.route.section : page.id;
  const hidden = (skillsRoute === 'missing' && section === 'skills') || (section === 'pet' && !hasDesktopPet());
  // A link to a page this server or shell does not have lands on the first page,
  // not on an empty one. replaceState keeps Back from returning to the dead link.
  useEffect(() => {
    if (!hidden) return;
    const first = '#/settings/' + SECTIONS[0].id;
    history.replaceState(null, '', first);
    navigate(first);
  }, [hidden]);
  return html`<div class="flex flex-col h-full">
    <header class="flex items-center gap-1 h-12 px-2 sm:px-4 border-b border-line shrink-0 window-drag">
      <${MenuButton} />
      <span class="text-muted">Settings</span>
      ${!hidden && html`<span class="text-faint mx-1">/</span><span class="font-medium">${page.label}</span>`}
      <div class="flex-1"></div>
      <${WindowControls} />
    </header>
    <div data-settings-page=${section} class="flex-1 min-h-0 overflow-y-auto">
      <div class=${cx('mx-auto w-full px-4 sm:px-6 py-6 sm:py-8', section === 'skills' ? 'max-w-[76rem]' : 'max-w-3xl')}>
        ${(section === 'providers' || section === 'oauth' || section === 'agents') && html`<${ProvidersPage} tab=${section} arg=${s.route.arg} />`}
        ${section === 'models' && html`<${Models} arg=${s.route.arg} />`}
        ${section === 'llama' && html`<${Llama} arg=${s.route.arg} />`}
        ${section === 'combos' && html`<${Combos} arg=${s.route.arg} />`}
        ${section === 'fusions' && html`<${Fusions} arg=${s.route.arg} />`}
        ${section === 'channels' && html`<${Channels} />`}
        ${section === 'contacts' && html`<${Contacts} />`}
        ${section === 'automations' && html`<${Automations} arg=${s.route.arg} />`}
        ${section === 'memory' && html`<${Memory} arg=${s.route.arg} />`}
        ${!hidden && section === 'skills' && html`<${Skills} arg=${s.route.arg} />`}
        ${section === 'plugins' && html`<${Plugins} />`}
        ${section === 'hooks' && html`<${Hooks} />`}
        ${section === 'computer' && html`<${Computer} />`}
        ${section === 'ssh' && html`<${SSHMachines} />`}
        ${section === 'docker' && html`<${DockerMachines} />`}
        ${section === 'web' && html`<${WebSearch} />`}
        ${(section === 'general' || section === 'notifications' || section === 'conversation' || section === 'server') && html`<${General} tab=${section} />`}
        ${section === 'boss' && html`<${BossSettings} />`}
        ${section === 'profile' && html`<${Profile} />`}
        ${!hidden && section === 'pet' && html`<${DesktopPet} />`}
        ${section === 'personas' && html`<${Personas} arg=${s.route.arg} />`}
        ${(section === 'tools' || section === 'browser' || section === 'catalog') && html`<${Tools} tab=${section} />`}
        ${section === 'backup' && html`<${BackupPage} />`}
        ${section === 'about' && html`<${About} />`}
      </div>
    </div>
  </div>`;
}


// ---------------- Providers ----------------

// The Providers page holds both ways a thread reaches a model: an API
// provider, or an ACP agent CLI. Each tab keeps its own route, so an editor
// opened at #/settings/agents/<id> opens over the ACP tab.
const PROVIDER_TABS = [
  { id: 'providers', label: 'API providers', icon: 'server', href: '#/settings/providers' },
  { id: 'oauth', label: 'OAuth', icon: 'key', href: '#/settings/oauth' },
  { id: 'agents', label: 'ACP agents', icon: 'bot', href: '#/settings/agents' },
];

function ProvidersPage({ tab, arg }) {
  return html`<div>
    <${PageHeader} title="Providers" desc=${PROVIDERS_PAGE_INTRO} />
    <${Tabs} label="Provider kind" tabs=${PROVIDER_TABS} current=${tab} class="mb-5" />
    ${tab === 'agents' ? html`<${Agents} arg=${arg} />`
      : html`<${Providers} connection=${tab === 'oauth' ? 'oauth' : 'api_key'} arg=${arg} />`}
  </div>`;
}

// The list gets a search once it no longer fits on a screen, and mounts this
// many rows at a time.
const PROVIDER_SEARCH_FROM = 8;
const PROVIDER_ROWS = 50;
const providerText = (x) => [x.name, x.id, x.endpoint].filter(Boolean).join(' ');

function Providers({ arg, connection }) {
  const s = useStore();
  const g = s.providers;
  // The server's connection field is the only filter: api_key rows live on
  // the API tab, oauth rows on the OAuth tab. tabPath keeps every in-page
  // navigation on the tab that owns the row.
  const items = providersForTab(g.items, connection);
  const tabPath = connection === 'oauth' ? 'oauth' : 'providers';
  // arg may carry a query — #/settings/providers/new?preset=<id> opens the
  // new-provider form already filled from one of the Utility presets. The
  // list is fetched once per page load; an unknown id falls back to the
  // empty form, and a failed read does the same rather than block the page.
  const [head, query] = (arg || '').split('?');
  const presetID = new URLSearchParams(query || '').get('preset');
  // `for` names the preset the resolved provider belongs to: navigating
  // between two presets must not show the first one's values while the
  // second resolves — the dialog stays closed until they match.
  const [preset, setPreset] = useState({ status: presetID ? 'loading' : 'ready', provider: null, for: presetID });
  useEffect(() => {
    if (!presetID) { setPreset({ status: 'ready', provider: null, for: null }); return undefined; }
    let live = true;
    modelPresets().then((list) => {
      if (!live) return;
      const found = list.find((p) => p.id === presetID);
      setPreset({ status: 'ready', provider: found ? presetProvider(found) : { isNew: true }, for: presetID });
    }, () => { if (live) setPreset({ status: 'ready', provider: { isNew: true }, for: presetID }); });
    return () => { live = false; };
  }, [presetID]);
  const presetReady = presetID && preset.for === presetID && preset.status === 'ready' ? preset.provider : null;
  const editing = head === 'new'
    ? (presetID ? presetReady : { isNew: true })
    : g.items.find((x) => x.id === head);
  const close = () => navigate('#/settings/' + tabPath);
  // autoConnect names the provider a preset's Connect just wrote: its row's
  // ConnectAction starts the sign-in flow once, by the provider's own flags.
  const [autoConnect, setAutoConnect] = useState('');
  const [search, setSearch] = useState('');
  const [shown, setShown] = useState(PROVIDER_ROWS);
  const found = useMemo(() => (search.trim() ? searchItems(items, search, { text: providerText }) : items), [g.items, connection, search]);
  const empty = g.status === 'ready' && !items.length;
  const add = html`<${Button} kind="primary" onClick=${() => navigate('#/settings/' + tabPath + '/new')}><${Icon} name="plus" size=${14} /> Add provider</${Button}>`;
  return html`<div>
    <${TabIntro} desc=${connection === 'oauth' ? OAUTH_PROVIDERS_INTRO : "Models reached over an API, such as OpenRouter, OpenAI, or a local server. Keys are write-only — they never come back to the browser."}
      action=${!empty && add} />
    ${g.status === 'loading' && html`<div class="flex flex-col gap-2">${[1, 2].map(() => html`<div class="skeleton h-[72px] rounded-xl"></div>`)}</div>`}
    ${g.status === 'error' && html`<${ErrorBlock} title="Could not load providers" message=${g.error} onRetry=${loadProviders} />`}
    ${empty && html`<${EmptyState} icon="server" title=${connection === 'oauth' ? 'No account providers yet' : 'No providers yet'}
      desc=${connection === 'oauth' ? OAUTH_PROVIDERS_EMPTY : 'Add an OpenAI-compatible, Responses, Anthropic Messages, or Gemini endpoint to start chatting.'} action=${add} />`}
    ${items.length >= PROVIDER_SEARCH_FROM && html`<div class="relative mb-3">
      <span class="absolute left-2.5 top-2 text-faint pointer-events-none"><${Icon} name="search" size=${15} /></span>
      <${TextInput} class="pl-8" type="search" aria-label="Search providers" placeholder="Search providers" value=${search}
        onInput=${(e) => { setSearch(e.target.value); setShown(PROVIDER_ROWS); }} />
    </div>`}
    ${items.length > 0 && !found.length && html`<${EmptyState} title=${`No providers match “${search.trim()}”`} />`}
    ${found.length > 0 && html`<${Card} class="overflow-hidden">
      ${found.slice(0, shown).map((x) => {
        const badge = x.managed ? { text: 'Run by NusaShell', cls: 'text-muted' } : credentialBadge(x.credential);
        // Helpers are not in the chat picker, and here they are what is installed.
        const listed = x.managed ? x.models.length : x.models.filter((m) => m.listed !== false).length;
        return html`<div key=${x.id} class="hover:bg-hover px-4 py-3 flex flex-wrap items-center gap-x-4 gap-y-2">
          <button type="button" onClick=${() => navigate('#/settings/' + tabPath + '/' + encodeURIComponent(x.id))}
            class="flex-1 min-w-0 text-left flex flex-col sm:flex-row sm:items-center gap-x-4 gap-y-0.5">
            <div class="sm:flex-1 min-w-0">
              <div class="flex items-center gap-2"><span class="font-medium truncate">${x.name || x.id}</span>
                ${x.name && x.name !== x.id && html`<span class="text-xs text-faint font-mono truncate">${x.id}</span>`}
                ${x.broken && html`<span class="text-xs text-bad">broken</span>`}</div>
              <div class="text-xs text-muted truncate mt-0.5">${STYLE_SHORT[x.style] || x.style} · ${x.endpoint}</div>
            </div>
            <div class="flex sm:flex-col sm:items-end gap-x-2 text-xs gap-y-0.5">
              <span class=${badge.cls}>${badge.text}</span><span class="text-faint">${listed} model${listed === 1 ? '' : 's'}</span>
            </div>
          </button>
          <${ConnectAction} provider=${x} autoStart=${x.id === autoConnect} onDone=${() => setAutoConnect('')} />
          <${Icon} name="chevronRight" class="text-faint shrink-0" />
        </div>`;
      })}
      ${found.length > shown && html`<div class="p-2 text-center"><${Button} kind="ghost" onClick=${() => setShown(shown + PROVIDER_ROWS)}>Show ${Math.min(PROVIDER_ROWS, found.length - shown)} more</${Button}></div>`}
    </${Card}>`}
    ${head && head !== 'new' && g.status === 'ready' && !editing && html`<${ErrorBlock} class="mt-4" title="Provider not found" message=${`No provider named “${head}”.`} />`}
    <${PresetChoices} connection=${connection} onConnected=${(id) => setAutoConnect(id)} />
    <${ProviderDialog} key=${(arg || '') + (editing ? ':1' : ':0')} provider=${editing} onClose=${close} />
  </div>`;
}

// PresetChoices suggests the tab's connection presets under the owner's own
// providers — the same presets the Models cards show, filtered by the server's
// connection field like the provider list itself. An OAuth preset's
// Connect writes the provider and starts its sign-in in one click; an
// api_key preset keeps the form route.
function PresetChoices({ connection, onConnected }) {
  const s = useStore();
  const providers = s.providers;
  const [st, setSt] = useState({ status: 'loading', presets: [] });
  const [busyId, setBusyId] = useState('');
  const [err, setErr] = useState('');
  useEffect(() => {
    let live = true;
    modelPresets().then(
      (list) => { if (live) setSt({ status: 'ready', presets: presetsForTab(list, connection) }); },
      () => { if (live) setSt({ status: 'ready', presets: [] }); },
    );
    return () => { live = false; };
  }, [connection]);

  const connect = async (p) => {
    setBusyId(p.id); setErr('');
    // `id` names the provider for the path; the strict decoder refuses it
    // in the body, so the wire document is the rest of the fields.
    const { id, ...body } = presetProviderDocument(p);
    try {
      await api.saveProvider(id, body);
      await loadProviders();
      onConnected?.(id);
    } catch (e) { setErr(errorText(e)); }
    setBusyId('');
  };

  // A preset whose id is already a provider is not a New choice: the
  // provider row carries the one Connect for it.
  const visible = providers.status === 'ready' ? presetsWithoutProviders(st.presets, providers.items) : st.presets;
  if (st.status !== 'ready' || !visible.length) return null;
  return html`<${Section} title="Suggested" class="mt-8">
    ${err && html`<${ErrorBlock} class="mb-3" title="Could not create the provider" message=${err} />`}
    <div class="grid sm:grid-cols-2 gap-2">
      ${visible.map((p) => html`<div key=${p.id} class="flex items-center gap-3 rounded-xl border border-line px-4 py-3">
        <div class="flex-1 min-w-0">
          <div class="text-sm font-medium">${p.title}</div>
          <p class="text-xs text-muted mt-0.5">${p.why}</p>
        </div>
        <${Button} aria-label=${'Connect ' + p.title} busy=${busyId === p.id} disabled=${connection === 'oauth' && (!!busyId || providers.status !== 'ready')}
          onClick=${() => (connection === 'oauth' ? connect(p) : navigate(presetHref(p)))}>Connect</${Button}>
      </div>`)}
    </div>
  </${Section}>`;
}

// ConnectAction is the OAuth tab's one-click sign-in, shared by the provider
// row and a preset that already has its provider: Connect or Sign in again
// by the server's credential state, then the key consent or the device
// flow by the provider's own flags. signed_in renders nothing — the badge
// shows the state and the editor keeps Sign out.
function ConnectAction({ provider, autoStart, onDone }) {
  const label = connectLabel(provider);
  const flow = provider?.keySignInSupported ? 'key' : provider?.signInSupported ? 'device' : null;
  const signIn = useProviderSignIn(provider?.id || '');
  const [keyBusy, setKeyBusy] = useState(false);
  const [keyErr, setKeyErr] = useState('');
  const auto = useRef(false);

  const startKey = async () => {
    if (keyBusy) return;
    setKeyErr('');
    setKeyBusy(true);
    try {
      const res = await api.startKeySignIn(provider.id);
      window.location.assign(res.authorizeUrl);
    } catch (e) { setKeyErr(errorText(e)); }
    setKeyBusy(false);
  };

  // autoStart comes from a preset's Connect: the provider was just written,
  // so its flow begins without a second click — once, by the same flags.
  useEffect(() => {
    if (!autoStart || auto.current || !label || !flow) return;
    auto.current = true;
    if (flow === 'key') startKey(); else signIn.start();
    onDone?.();
  }, [autoStart, label, flow]);

  if (!label || !flow) return null;
  // display:contents keeps the button in the row's actions column while the
  // sign-in block wraps to a full-width line under the row's text — the row
  // is a wrapping flex row, so w-full is what drops it below.
  const block = ((flow === 'key' && keyErr) || (flow === 'device' && signIn.view))
    ? html`<div class="w-full flex flex-col items-start gap-1">
      ${flow === 'key' && keyErr && html`<${ErrorBlock} title="Sign-in failed" message=${keyErr} />`}
      ${flow === 'device' && html`<${SignInView} view=${signIn.view} />`}
    </div>`
    : null;
  return html`<span class="contents">
    <${Button} disabled=${signIn.busy || keyBusy}
      onClick=${flow === 'key' ? startKey : signIn.start}>${label}</${Button}>
    ${block}
  </span>`;
}

// SignInView is the device sign-in session's one block — the pending
// instructions, the expired notice, or the server's failure text — shared
// by the provider dialog and the OAuth tab's Connect action.
function SignInView({ view }) {
  if (!view) return null;
  if (view.kind === 'pending') {
    const url = view.verificationUrl || '';
    const safe = url.startsWith('https://') || url.startsWith('http://');
    const link = safe
      ? html`<${ExternalLink} href=${url} class="text-accent hover:underline break-all">${url}</${ExternalLink}>`
      : url;
    return html`<div class="flex flex-col gap-1 text-xs text-muted">
      <p>Open ${link} and enter the code ${view.userCode}.</p>
      <p>Keep this page open until it finishes.</p>
    </div>`;
  }
  if (view.kind === 'expired') {
    return html`<p class="text-xs text-muted">The code expired. Start sign-in again.</p>`;
  }
  return html`<${ErrorBlock} title="Sign-in failed" message=${view.text} />`;
}

function stripModel(m) {
  // Read-only facts the server derives; the write schema refuses them.
  const { listed, free, variant, away, ...rest } = m;
  // An empty or unknown token is not a declaration. Absent clears it.
  const ttl = promptCacheTtlValue(rest.promptCacheTtl);
  if (ttl) rest.promptCacheTtl = ttl;
  else delete rest.promptCacheTtl;
  // requestUsd is server-owned like free/listed: the write schema is
  // strict, so the read-only field must not echo back inside pricing.
  if (rest.pricing) {
    const pricing = { ...rest.pricing };
    delete pricing.requestUsd;
    rest.pricing = pricing;
  }
  return rest;
}

// modelKeyOf is the windowed list's row key — hoisted so the list's
// layout memo keeps a stable keyOf dependency across renders.
const modelKeyOf = (m) => m.id;

function ProviderDialog({ provider, onClose }) {
  const open = !!provider;
  const isNew = !!provider?.isNew;
  const providerId = provider?.id || '';
  const s = useStore();
  const signIn = useProviderSignIn(providerId);
  const [f, setF] = useState(() => ({
    id: provider?.id || '', name: provider?.name || '', style: provider?.style || 'completion',
    endpoint: provider?.endpoint || '', stream: provider?.stream ?? true, aggregator: provider?.aggregator || '', apiKey: '', clearKey: false,
    balanceWarn: provider?.balanceThresholds?.warn || '', balanceBad: provider?.balanceThresholds?.bad || '',
  }));
  const [models, setModels] = useState(provider?.models || []);
  // The filter text and the list scroll survive a same-session reopen of
  // this provider's dialog; the kept record flushes on close.
  const [q, setQ] = useState(() => providerDialogKept(providerId).query);
  const keptRef = useRef(null);
  if (keptRef.current === null) keptRef.current = providerDialogKept(providerId);
  const listWrap = useRef(null);
  const [freeOnly, setFreeOnly] = useState(false);
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [keyErr, setKeyErr] = useState('');
  const [keyBusy, setKeyBusy] = useState(false);
  const [note, setNote] = useState('');
  const [confirmDelete, setConfirmDelete] = useState(false);
  // The dialog splits into a Provider section (the fields) and a Models
  // section (the catalog list). Both stay mounted so switching keeps every
  // draft, the filter, and the list's scroll; an existing provider opens on
  // Models, a new one on Provider. `picked` stays empty until the owner
  // chooses, so a provider that resolves after mount still lands right.
  const [picked, setPicked] = useState('');
  const section = picked || (isNew ? 'provider' : 'models');
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));

  const idOk = /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(f.id);
  const valid = idOk && /^https?:\/\/\S+$/.test(f.endpoint);
  // The Balance alerts row belongs to billing-based providers only: the
  // server sends no host list, so the row shows for a provider whose saved
  // usage reading carries balance or spend — or that already stores a
  // threshold pair, so it can always be seen and cleared.
  const balanceReading = (s.usage || []).find((r) => r.kind === 'provider' && r.id === providerId);
  const showBalanceAlerts = !!(balanceReading?.balance || balanceReading?.spend || provider?.balanceThresholds);

  const save = async () => {
    setBusy('save'); setErr(''); setNote('');
    const doc = { name: f.name, style: f.style, endpoint: f.endpoint.trim(), stream: f.stream, aggregator: f.aggregator, models: models.map(stripModel) };
    if (showBalanceAlerts) doc.balanceThresholds = { warn: f.balanceWarn.trim(), bad: f.balanceBad.trim() };
    if (f.clearKey) doc.apiKey = '';
    else if (f.apiKey) doc.apiKey = f.apiKey;
    try {
      const res = await api.saveProvider(f.id, doc);
      await loadProviders();
      await loadUsage();
      const added = res.added?.length || 0;
      const removed = res.removed?.length || 0;
      const msg = `Saved ${res.name || res.id}` +
        (added ? ` · imported ${added} model${added === 1 ? '' : 's'}` : '') +
        (removed ? ` · removed ${removed} stale model${removed === 1 ? '' : 's'}` : '');
      // The dialog closing says it saved; the model counts are the news.
      if (added || removed) toast(msg + '.', 'info', undefined, null, { wide: true });
      if (res.catalogError) toast('Saved, but the model catalog could not be fetched: ' + res.catalogError, 'error');
      onClose();
    } catch (e) { setErr(errorText(e)); }
    setBusy('');
  };

  const refresh = async () => {
    setBusy('import'); setErr(''); setNote('');
    try {
      const res = await api.importModels(f.id);
      setModels(res.models);
      await loadProviders();
      if (res.catalogError) {
        setNote('Catalog fetch failed: ' + res.catalogError);
      } else {
        const added = res.added?.length || 0;
        const removed = res.removed?.length || 0;
        const parts = [];
        if (added) parts.push(`Imported ${added} new model${added === 1 ? '' : 's'}.`);
        if (removed) parts.push(`Removed ${removed} stale model${removed === 1 ? '' : 's'}.`);
        setNote(parts.length ? parts.join(' ') : 'Catalog is already up to date.');
      }
    } catch (e) { setErr(errorText(e)); }
    setBusy('');
  };

  const remove = async () => {
    setBusy('delete'); setErr('');
    try {
      await api.deleteProvider(f.id);
      await loadProviders();
      await loadUsage();
      onClose();
    } catch (e) { setErr(errorText(e)); setConfirmDelete(false); }
    setBusy('');
  };

  // The key sign-in button renders only when the server says this provider
  // has a key authorizer — keySignInSupported is the whole rule. A click
  // leaves for the vendor's consent page; the callback is a fresh page
  // load, so nothing here waits for it.
  const keyBtn = keySignInLabel(provider);
  const startKeySignIn = async () => {
    if (!provider?.id || keyBusy) return;
    setKeyErr('');
    setKeyBusy(true);
    try {
      const res = await api.startKeySignIn(provider.id);
      window.location.assign(res.authorizeUrl);
    } catch (e) { setKeyErr(errorText(e)); }
    setKeyBusy(false);
  };

  // Sign out clears the stored credential server-side; the list reload
  // replaces the provider with what the server now reports — the dialog
  // never patches the credential by hand.
  const signOut = async () => {
    setBusy('signout'); setErr('');
    try {
      await api.signOutProvider(f.id);
      await loadProviders();
    } catch (e) { setErr(errorText(e)); }
    setBusy('');
  };

  // The two derived lists are memoized on their own inputs: typing in
  // Display name, API key, or any other field re-renders the dialog but
  // recomputes neither. The filter uses the picker's normal form — every
  // whitespace-separated word must appear in the normalized "id name"
  // haystack.
  const freeModels = useMemo(
    () => (freeOnly ? models.filter((m) => m.free === true) : models),
    [models, freeOnly],
  );
  const shown = useMemo(
    () => freeModels.filter((m) => searchMatches(m.id + ' ' + (m.name || ''), q)),
    [freeModels, q],
  );
  // Models the free filter hides for having no price at all: they match
  // the same search, are not free, and declare no card. A model on this
  // machine is free by the server's verdict, so it never lands in this
  // count.
  const hiddenNoPrice = useMemo(
    () => (freeOnly ? models.filter((m) =>
      m.free !== true && !m.pricing &&
      searchMatches(m.id + ' ' + (m.name || ''), q)).length : 0),
    [models, freeOnly, q],
  );
  const hiddenText = hiddenNoPrice > 0
    ? `${hiddenNoPrice} ${hiddenNoPrice === 1 ? 'model' : 'models'} without a price ${hiddenNoPrice === 1 ? 'is' : 'are'} hidden.`
    : '';
  const badge = credentialBadge(provider?.credential);
  // An account sign-in owns the credential block: the api-key field and
  // its clear checkbox stay for none/api_key, and an oauth provider gets
  // Sign out instead — never a second clear path.
  const isOAuth = provider?.credential?.kind === 'oauth';
  const isCloud = provider?.credential?.kind === 'cloud_identity';
  const hasStoredKey = provider?.credential?.kind === 'api_key';
  // The sign-in button renders only when the server says this provider has
  // an authorizer — signInSupported is the whole rule.
  const signInBtn = signInLabel(provider);
  // The session's one block is the shared SignInView: pending
  // instructions, the expired notice, or the server's failure text.

  // Scroll the windowed list reports through capture — scroll does not
  // bubble, but a capture listener on the wrapper still sees it — lands
  // in the kept record, flushed when the dialog closes or unmounts.
  useEffect(() => {
    const el = listWrap.current;
    if (!el || !providerId) return undefined;
    const onScroll = (e) => { if (e.target && e.target !== el) keptRef.current.scrollTop = e.target.scrollTop || 0; };
    el.addEventListener('scroll', onScroll, true);
    return () => el.removeEventListener('scroll', onScroll, true);
  });
  useEffect(() => () => {
    if (providerId) keepProviderDialog(providerId, keptRef.current);
  }, [providerId]);

  // The kept scroll is applied here, not through WindowedList's
  // restoreKey: this effect runs after Dialog's showModal effect (a
  // parent's effects run after its children's), so the list element is
  // visible and the assignment is not clamped away on a hidden dialog.
  useEffect(() => {
    const kept = providerDialogKept(providerId);
    const el = listWrap.current?.querySelector('.windowed-list');
    if (el && kept.scrollTop > 0) el.scrollTop = kept.scrollTop;
  }, [providerId]);

  // A remounted or clamped list emits no scroll event — an empty filter
  // result unmounts it — so the record is synced from the element after
  // every render, keeping the section switch below truthful. While the
  // section is hidden the element has no scroll box and reads 0, so the
  // sync waits for Models to be the visible section again.
  useEffect(() => {
    if (!providerId || section !== 'models') return;
    const el = listWrap.current?.querySelector('.windowed-list');
    if (el) keptRef.current.scrollTop = el.scrollTop || 0;
  });

  // Hiding the Models section can drop the list's scroll offset; coming
  // back re-applies the kept one before paint. keptRef holds the live
  // value — the LRU record only flushes on close.
  useLayoutEffect(() => {
    if (section !== 'models') return;
    const top = keptRef.current?.scrollTop || 0;
    const el = listWrap.current?.querySelector('.windowed-list');
    if (el && top > 0) el.scrollTop = top;
  }, [section]);

  // The list wrapper keeps a 108px floor: at ordinary heights flex-1
  // fills the section, and on a very short viewport the Models section
  // scrolls to reach the bounded list rather than collapsing it away.
  return html`<${Dialog} open=${open} onClose=${() => !busy && onClose()} title=${isNew ? 'Add provider' : `Edit ${provider?.name || provider?.id || ''}`}
    contentClass="h-[min(85dvh,900px)]" bodyClass="flex flex-col"
    footer=${html`
      ${!isNew && !provider?.managed && html`<${Button} kind="danger" class="mr-auto" disabled=${!!busy} onClick=${() => setConfirmDelete(true)}>Delete</${Button}>`}
      <${Button} kind="ghost" disabled=${!!busy} onClick=${onClose}>Cancel</${Button}>
      <${Button} kind="primary" busy=${busy === 'save'} disabled=${!valid || !!busy} onClick=${save}>${isNew ? 'Add provider' : 'Save'}</${Button}>`}>
    <form noValidate class="flex flex-col flex-1 min-h-0 gap-4" onSubmit=${(e) => { e.preventDefault(); if (valid) save(); }}>
      <div class="flex gap-1 p-0.5 w-fit rounded-lg bg-raised border border-line text-sm shrink-0" role="group" aria-label="Provider dialog section">
        ${[['provider', 'Provider'], ['models', 'Models']].map(([v, t]) => html`<button key=${v} type="button" aria-pressed=${section === v}
          onClick=${() => setPicked(v)}
          class=${cx('px-3 h-7 rounded-md', section === v ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')}>${t}</button>`)}
      </div>
      ${err && html`<${ErrorBlock} title="Could not save" message=${err} />`}
      <div data-section="provider" class=${section === 'provider' ? 'flex-1 min-h-0 flex flex-col gap-4 overflow-y-auto' : 'hidden'}>
        ${provider?.managed && html`<p class="rounded-lg border border-line bg-raised px-3 py-2 text-sm text-muted">NusaShell runs this provider itself. Its address, key, and models follow <a href="#/settings/llama/runtime" class="text-accent hover:underline">llama.cpp</a>.</p>`}
        <div class="grid sm:grid-cols-2 gap-3">
          <${Field} label="ID" error=${isNew && f.id && !idOk ? 'Letters, digits, dot, dash, underscore.' : undefined}>
            <${TextInput} value=${f.id} disabled=${!isNew} onInput=${(e) => set('id')(e.target.value)} placeholder="openrouter" autofocus=${isNew} />
          </${Field}>
          <${Field} label="Display name">
            <${TextInput} value=${f.name} onInput=${(e) => set('name')(e.target.value)} placeholder="Optional" />
          </${Field}>
        </div>
        <label class="flex flex-col gap-1.5 text-sm"><span class="text-muted">API style</span>
          <${Select} label="API style" disabled=${!!provider?.managed} value=${f.style} options=${API_STYLES} onChange=${set('style')} />
        </label>
        <${Field} label="Endpoint">
          <${TextInput} value=${f.endpoint} disabled=${!!provider?.managed} onInput=${(e) => set('endpoint')(e.target.value)} placeholder="https://api.example.com/v1" inputmode="url" />
        </${Field}>
        <label class="flex flex-col gap-1.5 text-sm"><span class="text-muted">Aggregator</span>
          <${Select} label="Aggregator" value=${f.aggregator} options=${AGGREGATORS} onChange=${set('aggregator')} />
          <span class="text-xs text-faint">Choose the program when this endpoint is your own OmniRoute or 9router. Its image, video, and web search work differently from a direct provider.</span>
        </label>
        ${isOAuth ? html`
          <div class="flex flex-col gap-1.5 text-sm">
            <div class="flex items-center justify-between"><span class="text-muted">Credential</span><span class=${cx('text-xs', badge.cls)}>${badge.text}</span></div>
            <div class="flex gap-2">
              <${Button} kind="ghost" disabled=${!!busy} onClick=${signOut}>Sign out</${Button}>
              ${signInBtn && html`<${Button} kind="ghost" disabled=${signIn.busy || !!busy} onClick=${signIn.start}>${signInBtn}</${Button}>`}
            </div>
            <${SignInView} view=${signIn.view} />
          </div>
        ` : isCloud ? html`
          <div class="flex flex-col gap-1.5 text-sm">
            <div class="flex items-center justify-between"><span class="text-muted">Credential</span><span class=${cx('text-xs', badge.cls)}>${badge.text}</span></div>
            <div class="flex gap-2">
              <${Button} kind="ghost" disabled=${!!busy} onClick=${signOut}>Sign out</${Button}>
            </div>
            <span class="text-xs text-faint">The identity comes from this machine's cloud credentials or the vaulted service account — there is no key to paste here.</span>
          </div>
        ` : !provider?.managed && html`
          <div class="flex flex-col gap-1.5 text-sm">
            <div class="flex items-center justify-between"><span class="text-muted">API key</span>${!isNew && html`<span class=${cx('text-xs', badge.cls)}>${badge.text}</span>`}</div>
            <${TextInput} type="password" autocomplete="off" value=${f.apiKey} disabled=${f.clearKey}
              onInput=${(e) => set('apiKey')(e.target.value)} placeholder=${isNew ? 'Paste a key, or env:VAR_NAME' : 'Leave blank to keep the stored key'} />
            ${!isNew && hasStoredKey && html`<${Checkbox} checked=${f.clearKey} onChange=${set('clearKey')} class="text-xs text-muted">Remove the stored key on save</${Checkbox}>`}
            ${keyBtn && html`<div class="flex flex-col gap-1">
              <div><${Button} kind="ghost" disabled=${keyBusy || !!busy} onClick=${startKeySignIn}>${keyBtn}</${Button}></div>
              ${keyErr && html`<${ErrorBlock} title="Sign-in failed" message=${keyErr} />`}
              <span class="text-xs text-faint">${KEY_SIGN_IN_HINT}</span>
            </div>`}
            ${signInBtn && html`<div><${Button} kind="ghost" disabled=${signIn.busy || !!busy} onClick=${signIn.start}>${signInBtn}</${Button}></div>`}
            <${SignInView} view=${signIn.view} />
          </div>
        `}
        <div class="flex items-center justify-between text-sm">
          <div><div>Stream responses</div><div class="text-xs text-muted">Turn off only for providers that reject streaming.</div></div>
          <${Toggle} label="Stream responses" checked=${f.stream} onChange=${set('stream')} />
        </div>
        ${showBalanceAlerts && html`<${Row} title="Balance alerts"
          desc="The chip turns amber at or below the warn amount and red at or below the bad amount, in the balance's currency. Set both, or neither.">
          <${Field} label="Warn at or below" class="w-32">
            <${TextInput} inputmode="decimal" value=${f.balanceWarn} onInput=${(e) => set('balanceWarn')(e.target.value)} placeholder="none" />
          </${Field}>
          <${Field} label="Bad at or below" class="w-32">
            <${TextInput} inputmode="decimal" value=${f.balanceBad} onInput=${(e) => set('balanceBad')(e.target.value)} placeholder="none" />
          </${Field}>
        </${Row}>`}
      </div>

      <div data-section="models" class=${section === 'models' ? 'flex-1 min-h-0 flex flex-col gap-2 text-sm overflow-y-auto' : 'hidden'}>
        <div class="flex items-center justify-between gap-2">
          <span class="text-muted">Models <span class="text-faint">(${models.length})</span></span>
          ${!isNew && !provider?.managed && html`<${Button} kind="ghost" busy=${busy === 'import'} disabled=${!!busy} onClick=${refresh}><${Icon} name="refresh" size=${14} /> Refresh from provider</${Button}>`}
        </div>
        ${provider?.managed && html`<p class="text-xs text-muted">Install and remove models in <a href="#/settings/llama" class="text-accent hover:underline">llama.cpp</a>.</p>`}
        ${note && html`<div class="text-xs text-muted break-words">${note}</div>`}
        ${isNew && html`<p class="text-xs text-muted">Models are imported from the provider's catalog when you save.</p>`}
        <div class="flex gap-2">
          ${models.length > 0 && html`<${TextInput} value=${q} onInput=${(e) => {
            const v = e.target.value;
            setQ(v);
            keptRef.current.query = v;
            keepProviderDialog(providerId, { query: v });
          }} placeholder="Filter models" />`}
          ${!provider?.managed && html`<${AddModel} models=${models} onAdd=${(id) => {
            setModels([...models, { id }]);
            setFreeOnly(false);
            setQ(id);
            keptRef.current.query = id;
            keepProviderDialog(providerId, { query: id });
          }} />`}
        </div>
        ${models.length > 0 && html`<${Checkbox} checked=${freeOnly} onChange=${setFreeOnly} class="text-xs text-muted">Free models only</${Checkbox}>`}
        ${shown.length > 0 && hiddenText !== '' && html`<p class="text-xs text-faint">${hiddenText}</p>`}
        ${models.length > 0 && html`<div ref=${listWrap} class=${cx('rounded-lg border border-line [&_[data-windowed-row]+[data-windowed-row]]:border-t [&_[data-windowed-row]+[data-windowed-row]]:border-line',
            shown.length ? 'flex-1 min-h-[108px] grid grid-rows-1' : 'shrink-0')}>
          ${shown.length
            ? html`<${WindowedList} items=${shown} keyOf=${modelKeyOf} height="100%" estimateRowHeight=${36}
                ariaLabel="Models"
                renderRow=${(m) => html`<${ModelRow} model=${m} providerStyle=${f.style}
                  onChange=${(next) => setModels(models.map((x) => (x === m ? next : x)))}
                  onRemove=${provider?.managed ? undefined : () => setModels(models.filter((x) => x !== m))} />`} />`
            : html`<div class="px-3 py-2 text-faint">${freeOnly && !freeModels.length ? 'No free model from this provider.' : 'No model matches.'}</div>`}
        </div>`}
        ${models.length > 0 && shown.length === 0 && hiddenText !== '' && html`<p class="text-xs text-faint">${hiddenText}</p>`}
        ${models.length > 0 && html`<p class="text-xs text-faint">Model changes apply when you save the provider. A media model's options are set in Models.</p>`}
      </div>
    </form>
    <${Dialog} open=${confirmDelete} onClose=${() => setConfirmDelete(false)} title="Delete provider?"
      footer=${html`<${Button} kind="ghost" onClick=${() => setConfirmDelete(false)}>Keep</${Button}>
        <${Button} kind="danger" busy=${busy === 'delete'} onClick=${remove}>Delete</${Button}>`}>
      <p class="text-muted">Removes ${f.name || f.id} and its stored key. Threads bound to it need another model before their next turn.</p>
    </${Dialog}>
  </${Dialog}>`;
}

function AddModel({ models, onAdd }) {
  const [open, setOpen] = useState(false);
  const [id, setId] = useState('');
  const dup = models.some((m) => m.id === id.trim());
  const add = () => { const v = id.trim(); if (!v || dup) return; onAdd(v); setId(''); setOpen(false); };
  if (!open) return html`<${Button} kind="ghost" onClick=${() => setOpen(true)}><${Icon} name="plus" size=${14} /> Add model</${Button}>`;
  return html`<div class="flex gap-2 shrink-0">
    <${TextInput} invalid=${dup} class="sm:w-48" autofocus value=${id} placeholder="model id" aria-label="New model id"
      onInput=${(e) => setId(e.target.value)} onKeyDown=${(e) => { if (e.key === 'Enter') { e.preventDefault(); add(); } if (e.key === 'Escape') { e.stopPropagation(); setOpen(false); } }} />
    <${Button} onClick=${add} disabled=${!id.trim() || dup}>Add</${Button}>
  </div>`;
}

const EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];

// DraftInput is one typed model value. The raw text lives in its own state
// and is parsed into the model when the field is left: the provider dialog
// re-renders on every store tick (a running room streams frames into the
// store), and Preact writes a controlled input's value back on each render —
// bound straight to the saved number, the field wiped what was being typed.
function DraftInput({ label, value, placeholder, inputmode, hint, parse, onCommit }) {
  const show = (v) => (v === undefined || v === null ? '' : String(v));
  const [text, setText] = useState(() => show(value));
  useEffect(() => setText(show(value)), [value]);
  return html`<label class="flex flex-col gap-1">
    <span class="text-xs text-muted">${label}</span>
    <${TextInput} inputmode=${inputmode} value=${text} placeholder=${placeholder}
      onInput=${(e) => setText(e.target.value)} onChange=${(e) => onCommit(parse(e.target.value))} />
    ${hint && html`<span class="text-xs text-faint">${hint}</span>`}
  </label>`;
}

// ModelRow: one catalog entry with an inline editor for the per-model
// overrides the provider document carries (API style pin, defaults, limits).
function ModelRow({ model: m, providerStyle, onChange, onRemove }) {
  const [open, setOpen] = useState(false);
  const kind = mediaKind(m);
  // The Free badge already says the verdict, so a free row carries no
  // price label; every other row shows its three-state price at the right.
  const label = m.free === true ? '' : priceLabel(m);
  const media = kind === 'image' || kind === 'video' || kind === 'music';
  const set = optionCount(m.mediaOptions);
  const put = (k, v) => {
    const next = { ...m };
    if (v === '' || v === undefined || v === null || Number.isNaN(v)) delete next[k]; else next[k] = v;
    onChange(next);
  };
  const parseNum = (int) => (raw) => {
    const t = raw.trim();
    // A comma decimal (0,7) is read as 0.7; parseFloat alone would give 0.
    return t === '' ? '' : int ? parseInt(t, 10) : parseFloat(t.replace(',', '.'));
  };
  const field = (label, k, opts = {}) => html`<${DraftInput} label=${label} value=${m[k]}
    inputmode=${opts.int ? 'numeric' : 'decimal'} placeholder=${opts.ph || 'Provider default'} hint=${opts.hint}
    parse=${parseNum(opts.int)} onCommit=${(v) => put(k, v)} />`;
  return html`<div class=${cx(m.listed === false && !open && 'opacity-50')}>
    <div class="flex items-center gap-2 px-3 h-9">
      <button type="button" data-model-toggle onClick=${() => setOpen(!open)} aria-expanded=${open} class="flex-1 min-w-0 flex items-center gap-2 text-left">
        <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${13} class="text-faint" />
        <span class="truncate">${m.name || m.id}${m.name && m.name !== m.id && html`<span class="ml-2 text-faint font-mono text-xs">${m.id}</span>`}</span>
      </button>
      ${m.free === true && html`<span class="text-2xs text-ok border border-ok/40 rounded px-1.5 shrink-0" title=${m.pricing ? 'The provider lists a price of $0' : (m.away || '') === '' ? 'Runs on this machine' : 'Free by its name; the provider lists no price'}>Free</span>`}
      ${m.addedBy === 'owner' && html`<span class="text-2xs text-muted border border-line rounded px-1.5 shrink-0" title="Hand-entered">owner</span>`}
      ${m.addedBy === 'api' && html`<span class="hidden sm:inline text-2xs text-muted border border-line rounded px-1.5 shrink-0" title="Catalog import">catalog</span>`}
      ${m.style && m.style !== providerStyle && html`<span class="text-2xs text-accent border border-accent/40 rounded px-1.5 shrink-0" title="Uses its own API style">${STYLE_SHORT[m.style]}</span>`}
      ${m.modelType && m.modelType !== 'text' && html`<span class="text-2xs text-muted border border-line rounded px-1.5 shrink-0">${m.modelType}</span>`}
      ${set > 0 && html`<span class="hidden sm:inline text-2xs text-muted border border-line rounded px-1.5 shrink-0">${set} option${set === 1 ? '' : 's'} set</span>`}
      ${m.listed === false && html`<span class="text-2xs text-faint shrink-0" title="Not offered in the chat picker">hidden</span>`}
      ${m.contextWindow > 0 && html`<span class="hidden sm:inline text-xs text-faint shrink-0">${fmtTokens(m.contextWindow)}</span>`}
      ${label !== '' && html`<span class="hidden sm:inline text-xs text-muted shrink-0">${label}</span>`}
      ${onRemove && html`<button type="button" aria-label=${'Remove ' + m.id} title="Remove from this provider"
        onClick=${onRemove} class="size-6 inline-flex items-center justify-center rounded text-faint hover:text-fg hover:bg-hover shrink-0">
        <${Icon} name="x" size=${13} /></button>`}
    </div>
    ${open && html`<div class="px-3 pb-3 pt-1 grid sm:grid-cols-2 gap-3 bg-bg/40">
      <label class="flex flex-col gap-1 sm:col-span-2">
        <span class="text-xs text-muted">API style for this model</span>
        <${Select} label="API style for this model" value=${m.style || ''}
          options=${[{ value: '', text: `Same as provider (${STYLE_SHORT[providerStyle]})` }, ...API_STYLES]}
          onChange=${(v) => put('style', v)} />
        <span class="text-xs text-faint">Pin when this model only works on another protocol — e.g. GPT models on Responses, Claude on Messages.</span>
      </label>
      <label class="flex flex-col gap-1 sm:col-span-2">
        <span class="text-xs text-muted">Model type</span>
        <${Select} label="Model type" value=${m.modelType || ''} options=${MODEL_TYPES} onChange=${(v) => put('modelType', v)} />
        <span class="text-xs text-faint">Imported from the provider's catalog when it declares one. The type decides where a model can be used — a type no role uses yet appears in no picker.</span>
        ${UNUSED_MODEL_TYPES.has(m.modelType) && html`<span class="text-xs text-faint">A model with this type stays out of every picker.</span>`}
      </label>
      <${DraftInput} label="Display name" value=${m.name} placeholder=${m.id}
        parse=${(raw) => raw.trim()} onCommit=${(v) => put('name', v)} />
      ${kind && html`<p class="sm:col-span-2 text-xs text-muted border-t border-line pt-3">
        ${set > 0 ? `${set} option${set === 1 ? '' : 's'} saved. ` : ''}${media ? 'Generation options' : 'Voice and language defaults'} are set where the model is used:
        <a class="underline" href=${'#/settings/models/' + MEDIA_TAB[kind]}>Models → ${MEDIA_TAB[kind][0].toUpperCase() + MEDIA_TAB[kind].slice(1)}</a>.
      </p>`}
      ${!media && html`<label class="flex flex-col gap-1 sm:col-span-2">
        <span class="text-xs text-muted">Cache lifetime</span>
        <${Select} label="Cache lifetime" value=${promptCacheTtlValue(m.promptCacheTtl)}
          options=${PROMPT_CACHE_TTLS} onChange=${(v) => put('promptCacheTtl', v)} />
        <span class="text-xs text-faint">How long the provider keeps this model’s context cached. An idle thread is compacted shortly before that. Automatic uses what the provider publishes, or 5 minutes.</span>
      </label>
      <label class="flex flex-col gap-1">
        <span class="text-xs text-muted">Default reasoning effort</span>
        <${Select} label="Default reasoning effort" value=${m.effort || 'default'}
          options=${[{ value: 'default', text: 'Provider default' }, ...EFFORTS.map((e) => ({ value: e, text: e[0].toUpperCase() + e.slice(1) }))]}
          onChange=${(v) => put('effort', v === 'default' ? '' : v)} />
      </label>
      ${['responses', 'completion'].includes(m.style || providerStyle) && html`<label class="flex flex-col gap-1">
        <span class="text-xs text-muted">Thinking summary</span>
        <${Select} label="Thinking summary" value=${m.reasoningSummary || ''} options=${REASONING_SUMMARIES} onChange=${(v) => put('reasoningSummary', v)} />
        ${(m.style || providerStyle) === 'completion' && html`<span class="text-xs text-faint">Sent to OpenRouter only.</span>`}
      </label>`}
      ${['responses', 'completion'].includes(m.style || providerStyle) && html`<label class="flex flex-col gap-1">
        <span class="text-xs text-muted">Answer verbosity</span>
        <${Select} label="Answer verbosity" value=${m.verbosity || ''} options=${VERBOSITIES} onChange=${(v) => put('verbosity', v)} />
        <span class="text-xs text-faint">Length of the answer, not of the thinking. GPT-5 and newer.</span>
      </label>`}
      ${field('Context window (tokens)', 'contextWindow', { int: true, ph: 'Unknown' })}
      ${field('Usable window (tokens)', 'usableContextWindow', { int: true, ph: 'Same as maximum',
        hint: 'Below the maximum; compaction budgets from it. Leave empty to use the maximum.' })}
      ${field('Max output tokens', 'maxOutputTokens', { int: true })}
      ${field('Temperature', 'temperature')}
      ${field('Top P', 'topP')}`}
    </div>`}
  </div>`;
}

// A media model is one a media role runs: image, video, speech,
// speech-to-text, or music — plus text-speech, whose speech options live
// on the Audio tab while the model stays a chat model too. Its options
// are edited where the role is picked (Settings → Models); image, video,
// and music take no text-generation fields.
const MEDIA_TAB = { image: 'image', video: 'video', speech: 'audio', 'text-speech': 'audio', transcription: 'audio', music: 'audio' };
const mediaKind = (m) => m.modelType in MEDIA_TAB ? m.modelType
  : !m.modelType && (m.outputModalities || []).includes('image') ? 'image'
    : !m.modelType && (m.outputModalities || []).includes('video') ? 'video' : '';

// ---------------- General ----------------

// SettingField is one settings leaf. A leaf with a unit is a NumberField
// with the unit word beside it — a duration reads in the unit it is whole
// in ("90s" as 90 seconds, "5m0s" as 5 minutes) and writes back in the same
// unit, so the box never shows the server's spelling. A select writes the
// moment an option is picked; a text, unitless int, or list box saves on
// blur or Enter. Every write shows 'Saving…' then 'Saved' in a space that
// is always there, and a refusal keeps the draft with the server's reason
// under the control. It is exported for the pages that own a card of their
// own (Settings → Channels keeps its chat folders), so every leaf reads
// alike.
const DUR_WORD = { ms: 'milliseconds', s: 'seconds', m: 'minutes', h: 'hours' };

export function SettingField({ field, value, onSaved }) {
  const show = (v) => (field.type === 'list' ? (v || []).join(', ') : v ?? '');
  // text is always a string so a typed draft and an incoming value compare
  // the same way — show() can answer a number for an int leaf.
  const [text, setText] = useState(() => String(show(value) ?? ''));
  const textRef = useRef(text);
  textRef.current = text;
  const [st, setSt] = useState({ s: 'idle' });
  // pwAsk holds a refused server.* write while the owner sets the
  // password the candidate's login policy demands; null when none waits.
  const [pwAsk, setPwAsk] = useState(null);
  // inFlight guards the commit paths — Enter and blur can both fire
  // while a write is still pending, and a second PATCH must not race
  // the first. The draft and the dialog's cancel stay untouched.
  const inFlight = useRef(false);
  // pending is the value this field's own write carries while it is in
  // flight (or queued behind one): a notice re-read of the pre-write
  // document must not flip a toggle, select, or number back. It is
  // undefined whenever the field follows the document.
  const pending = useRef(undefined);
  // A number or a select has no draft to keep, so its latest value waits for
  // the write in flight and goes out after it. The answer to the earlier
  // write is held back then, or the control would jump back for a moment.
  const waiting = useRef(null);
  const held = useRef(null);
  // adopted is the value the field last took from the document. A refresh
  // carrying a new value adopts it only while the text still shows that
  // last adopted one — or already is the new one, which a save's own
  // answer makes it — so a draft the owner is editing is never replaced.
  const adopted = useRef(String(show(value) ?? ''));
  useEffect(() => {
    const next = String(show(value) ?? '');
    if (text === adopted.current || text === next) {
      adopted.current = next;
      if (text !== next) setText(next);
    }
  }, [JSON.stringify(value)]);
  const write = async (v, queue = false, sent) => {
    if (inFlight.current) {
      if (queue) { waiting.current = { v }; pending.current = v; }
      return;
    }
    inFlight.current = true;
    pending.current = v;
    setSt({ s: 'saving' });
    try {
      const answer = await api.setSetting(field.key, v);
      if (sent !== undefined) {
        // The write landed: the adopted value is the server's answer. A
        // draft still holding exactly what was sent takes the canonical
        // form; anything newer the owner typed stays a draft.
        adopted.current = String(show(v) ?? '');
        if (textRef.current === sent) setText(adopted.current);
      }
      if (waiting.current?.v === v) waiting.current = null;
      held.current = waiting.current ? answer : null;
      if (!waiting.current) { pending.current = undefined; onSaved(answer); }
      setSt({ s: 'saved' });
      setTimeout(() => setSt((x) => (x.s === 'saved' ? { s: 'idle' } : x)), 2000);
    } catch (e) {
      const m = errorText(e);
      setSt({ s: 'error', m });
      // The candidate would require a login no password can pass: the
      // dialog sets one, then this exact leaf is sent again. Any other
      // refusal — a 409 that means something else included — stays the
      // field's own error.
      if (e?.status === 409 && e?.code === 'owner_password_required') setPwAsk({ v, reason: m });
      if (held.current) { onSaved(held.current); held.current = null; }
    } finally {
      inFlight.current = false;
    }
    const next = waiting.current;
    waiting.current = null;
    if (next) await write(next.v, true);
  };
  const save = async (e) => {
    // The box holds the commit. Reading it here keeps a keypress that lands
    // before the typed state has rendered from saving the previous value.
    const raw = e?.target && typeof e.target.value === 'string' ? e.target.value : text;
    if (raw !== text) setText(raw);
    if (raw === show(value)) return;
    let v = raw.trim();
    if (field.type === 'int') {
      if (!/^\d+$/.test(v)) { setSt({ s: 'error', m: 'Enter a whole number.' }); return; }
      v = Number(v);
    } else if (field.type === 'list') v = v.split(',').map((x) => x.trim()).filter(Boolean);
    await write(v, false, raw);
  };
  const flip = async (on) => { await write(field.type === 'onoff' ? (on ? 'on' : 'off') : on === true); };
  const pwDialog = pwAsk && html`<${PasswordDialog} hasPassword=${state.auth.hasPassword} reason=${pwAsk.reason}
    onClose=${() => setPwAsk(null)}
    onSet=${() => { const pending = pwAsk; setPwAsk(null); write(pending.v); }} />`;
  // The status column is always there, so the control never moves when the
  // words arrive. It sits left of the control, which stays flush with the
  // card's edge; on a phone it follows the control in its row.
  const status = html`<span class="w-16 shrink-0 inline-flex items-center sm:justify-end sm:order-first gap-1 text-xs text-muted whitespace-nowrap" role="status">
    ${st.s === 'saving' && html`<${Spinner} size=${12} /> Saving…`}
    ${st.s === 'saved' && html`<${Icon} name="check" size=${13} class="text-ok" /> <span class="text-ok">Saved</span>`}
  </span>`;
  // shown is what a control without a text draft renders: the document's
  // value, except while this field's own write is in flight or queued —
  // then the value that write carries, so a notice re-read of the old
  // document cannot flip it back.
  const shown = (inFlight.current || waiting.current) && pending.current !== undefined ? pending.current : value;
  if (field.type === 'bool' || field.type === 'onoff') {
    return html`<${Row} inline title=${field.label} desc=${field.desc}>
      <div class="flex items-center gap-2">
        <${Toggle} label=${field.label} checked=${field.type === 'onoff' ? shown === 'on' : shown === true} disabled=${st.s === 'saving'} onChange=${flip} />
        <span class="hidden sm:contents">${status}</span>
      </div>
      ${pwDialog}
    </${Row}>`;
  }
  // A duration with a unit reads as a number in the largest unit it is whole
  // in, capped at the field's own; min/max/step are declared in the field's
  // unit and convert with the display unit. An unparseable duration falls
  // back to the plain text box below. The number box reads the document
  // value, not shown: it keeps its own draft across a notice or a refused
  // write, and the pending echo would only round-trip its prop.
  const dur = field.type === 'duration' && field.unit ? durationIn(value, field.unit) : null;
  if ((field.type === 'int' || field.type === 'duration') && field.unit && (field.type === 'int' || dur)) {
    const factor = field.type === 'int' ? 1 : DUR_UNIT_MS[field.unit] / DUR_UNIT_MS[dur.unit];
    const numVal = field.type === 'int' ? (value ?? 0) : dur.n;
    const unitWord = field.type === 'int' ? field.unit : DUR_WORD[dur.unit];
    const commitNumber = (n) => {
      if (field.type === 'int') { if (n !== value) write(n, true); return; }
      const out = durationText(n, dur.unit);
      if (out !== value) write(out, true);
    };
    return html`<${Row} title=${field.label} desc=${field.desc}>
      <div class="flex flex-col items-stretch sm:items-end gap-1 w-full sm:w-auto">
        <div class="flex items-center gap-2">
          <${NumberField} label=${field.label} width="w-16" value=${numVal}
            min=${field.min != null ? field.min * factor : -Infinity} max=${field.max != null ? field.max * factor : Infinity}
            step=${(field.step ?? 1) * factor} onCommit=${commitNumber} />
          <span class="w-20 shrink-0 text-xs text-muted">${unitWord}</span>
          ${status}
        </div>
        ${st.s === 'error' && html`<span class="text-xs text-bad max-w-72">${st.m}</span>`}
        ${pwDialog}
      </div>
    </${Row}>`;
  }
  if (field.type === 'select') {
    return html`<${Row} title=${field.label} desc=${field.desc}>
      <div class="flex flex-col items-stretch sm:items-end gap-1 w-full sm:w-auto">
        <div class="flex items-center gap-2">
          <${Select} label=${field.label} class="w-full sm:w-48" value=${shown ?? ''} options=${field.options} disabled=${st.s === 'saving'}
            onChange=${(v) => { if (v !== (shown ?? '')) write(v, true); }} />
          ${status}
        </div>
        ${st.s === 'error' && html`<span class="text-xs text-bad max-w-72">${st.m}</span>`}
        ${pwDialog}
      </div>
    </${Row}>`;
  }
  return html`<${Row} title=${field.label} desc=${field.desc}>
    <div class="flex flex-col items-stretch sm:items-end gap-1 w-full sm:w-auto">
      <div class="flex items-center gap-2">
        <${TextInput} invalid=${st.s === 'error'} class=${field.type === 'list' || field.type === 'text' ? 'sm:w-64' : 'sm:w-32'} value=${text}
          inputmode=${field.type === 'int' ? 'numeric' : undefined} aria-label=${field.label}
          spellcheck=${field.key === 'server.bind' ? false : undefined} autocapitalize=${field.key === 'server.bind' ? 'none' : undefined}
          onInput=${(e) => setText(e.target.value)} onBlur=${save}
          onKeyDown=${(e) => { if (e.key !== 'Enter') return; e.preventDefault(); save(e); }} />
        ${status}
      </div>
      ${st.s === 'error' && html`<span class="text-xs text-bad max-w-72">${st.m}</span>`}
      ${pwDialog}
    </div>
  </${Row}>`;
}

// PasswordDialog sets or changes the owner password. The server ends every
// other session and hands this page a new one. reason explains why the
// dialog opened unasked — a refused settings write names it — and onSet
// runs after the password lands, before the dialog closes, so a caller
// can retry what it was refused.
function PasswordDialog({ hasPassword, reason, onClose, onSet }) {
  const [f, setF] = useState({ current: '', next: '', again: '' });
  const [st, setSt] = useState({ busy: false, error: '' });
  const inFlight = useRef(false);
  const set = (k) => (e) => setF({ ...f, [k]: e.target.value });
  const mismatch = f.again && f.next !== f.again;
  const submit = async (e) => {
    e.preventDefault();
    if (f.next !== f.again) { setSt({ busy: false, error: 'The new passwords do not match.' }); return; }
    if (inFlight.current) return;
    inFlight.current = true;
    setSt({ busy: true, error: '' });
    try {
      const res = await api.changePassword(f.current, f.next);
      if (res?.csrfToken) setCsrf(res.csrfToken);
      state.auth.hasPassword = true;
      emit();
      toast(hasPassword ? 'Password changed. Other browsers were logged out.' : 'Password set.');
      onSet?.();
      onClose();
    } catch (err) {
      setSt({ busy: false, error: errorText(err) });
    } finally {
      inFlight.current = false;
    }
  };
  const field = (k, label, auto, autofocus) => html`<${Field} label=${label}>
    <${TextInput} type="password" value=${f[k]} onInput=${set(k)} autocomplete=${auto} autofocus=${autofocus} required />
  </${Field}>`;
  return html`<${Dialog} open title=${hasPassword ? 'Change password' : 'Set password'} onClose=${onClose} class="w-[min(420px,calc(100vw-24px))]">
    <form class="flex flex-col gap-3" onSubmit=${submit} noValidate>
      ${reason && html`<p class="text-sm text-muted">${reason}</p>`}
      ${hasPassword && field('current', 'Current password', 'current-password', true)}
      ${field('next', 'New password', 'new-password', !hasPassword)}
      ${field('again', 'Repeat the new password', 'new-password', false)}
      ${(st.error || mismatch) && html`<p role="alert" class="text-sm text-bad">${st.error || 'The new passwords do not match.'}</p>`}
      <div class="flex justify-end gap-2 pt-1">
        <${Button} kind="ghost" type="button" onClick=${onClose}>Cancel</${Button}>
        <${Button} kind="primary" type="submit" busy=${st.busy}
          disabled=${!f.next || !f.again || mismatch || (hasPassword && !f.current)}>${hasPassword ? 'Change password' : 'Set password'}</${Button}>
      </div>
    </form>
  </${Dialog}>`;
}

function General({ tab }) {
  const s = useStore();
  const [pwOpen, setPwOpen] = useState(false);
  const [doc, { reload, saved }] = useSettingsDoc();
  // The settings document loads once for all four tabs — the component
  // stays mounted across a tab switch — but the account tab never waits
  // for it: nothing there reads it.
  const loading = html`<div class="flex flex-col gap-2"><div class="skeleton h-5 w-40"></div><div class="skeleton h-40 rounded-xl"></div></div>`;
  const failed = html`<${ErrorBlock} title="Could not load settings" message=${doc.error} onRetry=${reload} />`;
  const fieldGroups = (tabId) => {
    const groups = FIELDS.filter((g) => g.tab === tabId);
    const adv = groups.find((g) => g.advanced);
    const card = (g) => html`<${Card}>${g.items.map((f) => html`<${SettingField} key=${f.key} field=${f} value=${getPath(doc.d, f.key)} onSaved=${saved} />`)}</${Card}>`;
    return html`
      ${groups.filter((g) => !g.advanced).map((g) => html`<${Section} key=${g.group} title=${g.group} desc=${g.note}>${card(g)}</${Section}>`)}
      ${adv && html`<${Disclosure} key=${tabId} label="Advanced">
        <div class="mt-2">
          ${adv.note && html`<p class="text-xs text-muted mb-3">${adv.note}</p>`}
          ${card(adv)}
        </div>
      </${Disclosure}>`}
    `;
  };
  return html`<div>
    <${PageHeader} title="General" desc="Your account, how NusaShell looks, and how it runs." />
    <${Tabs} label="General settings" current=${tab} tabs=${[
      { id: 'general', label: 'Account & appearance', icon: 'user', href: '#/settings/general' },
      { id: 'notifications', label: 'Notifications', icon: 'bell', href: '#/settings/notifications' },
      { id: 'conversation', label: 'Conversation', icon: 'message', href: '#/settings/conversation' },
      { id: 'server', label: 'Server', icon: 'server', href: '#/settings/server' },
    ]} class="mb-6" />
    <div class="flex flex-col gap-8">
    ${tab === 'general' && html`
    <${Section} title="Account" desc=${s.auth.required
        ? 'This server asks for the owner password.'
        : 'Logins are off while only this machine can reach the server. The password is asked once the server is reachable from the network.'}>
      <${Card}>
        <${Row} title="Password" desc=${s.auth.hasPassword ? 'Changing it logs out every other browser.' : 'No password is set yet.'}>
          <${Button} onClick=${() => setPwOpen(true)}>${s.auth.hasPassword ? 'Change password' : 'Set password'}</${Button}>
        </${Row}>
        ${s.auth.required && html`<${Row} title="Session" desc="Logging out ends this browser's session.">
          <${Button} onClick=${async () => { try { await api.logout(); } catch { /* the cookie may already be gone */ } location.reload(); }}>Log out</${Button}>
        </${Row}>`}
      </${Card}>
      ${pwOpen && html`<${PasswordDialog} hasPassword=${s.auth.hasPassword} onClose=${() => setPwOpen(false)} />`}
    </${Section}>
    <${Section} title="Appearance" desc="Stored in this browser only.">
      <${Card}>
        <${Row} title="Theme">
          <${Select} label="Theme" class="w-40" value=${s.prefs.theme}
            options=${[{ value: 'system', text: 'System' }, { value: 'dark', text: 'Dark' }, { value: 'light', text: 'Light' }]}
            onChange=${(v) => setPref('theme', v)} />
        </${Row}>
        <${Row} title="Interface font" desc="Code and terminals keep their monospace font.">
          <${Select} label="Interface font" class="w-48" value=${s.prefs.font || ''}
            options=${[{ value: '', text: 'System default' }, { value: 'inter', text: 'Inter' }, { value: 'serif', text: 'Tinos (serif)' }]}
            onChange=${(v) => setPref('font', v)} />
        </${Row}>
      </${Card}>
    </${Section}>
    <div class="border-t border-line pt-8"><${DeleteAllData} /></div>
    `}
    ${tab === 'notifications' && html`
      ${doc.status === 'loading' && loading}
      ${doc.status === 'error' && failed}
      ${doc.status === 'ready' && html`<${Notifications} on=${getPath(doc.d, 'notifications.desktop') !== 'off'} sidekick=${getPath(doc.d, 'notifications.sidekick') === 'on'} onSaved=${saved} />`}
    `}
    ${(tab === 'conversation' || tab === 'server') && html`
      ${doc.status === 'loading' && loading}
      ${doc.status === 'error' && failed}
      ${doc.status === 'ready' && fieldGroups(tab)}
    `}
    </div>
  </div>`;
}

// DeleteAllData purges every thread and its files — uploads, page picks,
// saved views — after the owner types DELETE. A
// failed purge reports honestly; nothing local is cleared on error.
function DeleteAllData() {
  const [open, setOpen] = useState(false);
  const [text, setText] = useState('');
  const [st, setSt] = useState({ busy: false, error: '' });
  const run = async () => {
    setSt({ busy: true, error: '' });
    try {
      const res = await deleteAllRooms();
      setOpen(false);
      setText('');
      setSt({ busy: false, error: '' });
      toast(`Deleted ${res.deleted} threads and their files.`);
    } catch (e) {
      setSt({ busy: false, error: errorText(e) });
    }
  };
  return html`<${Section} title="Data" desc="Deleting threads removes their history, uploads, page marks, and saved views — everywhere, permanently.">
    <${Card}>
      <${Row} title="Delete all threads" desc="Every conversation and its artifacts. Running turns are cancelled first.">
        <${Button} kind="danger" onClick=${() => setOpen(true)}>Delete all…</${Button}>
      </${Row}>
    </${Card}>
    ${open && html`<${Dialog} open title="Delete all threads?" onClose=${() => !st.busy && setOpen(false)} class="w-[min(420px,calc(100vw-24px))]">
      <div class="flex flex-col gap-3">
        <p class="text-sm text-muted">This deletes every thread, its history, uploads, page marks, and saved views. There is no undo.</p>
        <${Field} label=${html`Type <code class="font-mono">DELETE</code> to confirm.`}>
          <${TextInput} value=${text} onInput=${(e) => setText(e.target.value)} autocomplete="off" spellcheck=${false} autofocus />
        </${Field}>
        ${st.error && html`<p role="alert" class="text-sm text-bad">${st.error}</p>`}
        <div class="flex justify-end gap-2 pt-1">
          <${Button} kind="ghost" type="button" onClick=${() => setOpen(false)} disabled=${st.busy}>Cancel</${Button}>
          <${Button} kind="danger" type="button" busy=${st.busy} disabled=${text !== 'DELETE' || st.busy} onClick=${run}>Delete all</${Button}>
        </div>
      </div>
    </${Dialog}>`}
  </${Section}>`;
}

// ---------------- NusaBoss ----------------

const BOSS_DELIVERY = {
  sent: ['Sent', 'text-ok'],
  pending: ['Retrying', 'text-muted'],
  sending: ['Sending', 'text-muted'],
  failed: ['Not delivered', 'text-bad'],
  unknown: ['Unconfirmed', 'text-warn'],
};

const BOSS_SOURCE = {
  limited: ['Partly', 'text-warn'],
  unavailable: ['Not available', 'text-faint'],
};

// SOURCE_SWITCH maps a watching source to the settings leaf its toggle
// writes and the toggle's label; every source row is a switch.
const SOURCE_SWITCH = {
  disk: ['boss.watch_disk', 'Watch the data disk'],
  crash: ['boss.watch_crashes', 'Watch the host crash log'],
  turns: ['boss.watch_turns', 'Watch failing turns'],
};

const SOURCE_DESC = {
  disk: 'Urgent below 1 GiB or 2% free — NusaBoss is told at once.',
  crash: 'A process killed for memory, or one crashing 3 times in 10 minutes, is urgent; other crashes wait for the next heartbeat.',
  turns: 'NusaBoss is told once and looks for the cause. If NusaBoss itself fails, NusaShell messages you directly, also when this is off.',
};

// PROFILE_FILES are the two files the Profile page edits, soul first: who the
// assistant is frames how it reads who the owner is.
const PROFILE_FILES = [
  { key: 'soul', file: 'soul.md', title: 'Your assistant', desc: 'Its voice, tone, manner, and character.',
    placeholder: 'Tone: casual and warm, straight to the point\nLanguage: Indonesian in chat, English for code\nAvoid: emoji, long preambles, repeating my question back' },
  { key: 'user', file: 'user.md', title: 'You', desc: 'Who you are, how you work, what you prefer.',
    placeholder: 'Name: Sam — call me Sam\nWork: product designer at a small studio\nHours: 09:00–18:00; only urgent things at night\nPrefer: short answers; show a command before running it' },
];

const byteLength = (s) => new TextEncoder().encode(s.trim()).length;

// Profile is the owner's user.md and soul.md: every thread reads them —
// harness threads, agents, and NusaBoss — and only the owner changes them.
function Profile() {
  const [load, setLoad] = useState({ status: 'loading' });
  const [drafts, setDrafts] = useState({});
  const [busy, setBusy] = useState('');
  // seq orders the reads against each other and against the writes' own
  // answers: an older GET never lands after a save or a promote.
  const seq = useRef(0);
  const fetchProfile = async (quiet = false) => {
    const mine = ++seq.current;
    if (!quiet) setLoad({ status: 'loading' });
    try {
      const d = await api.profile();
      if (mine === seq.current) setLoad({ status: 'ready', doc: d });
    } catch (e) {
      if (mine !== seq.current) return;
      // A quiet re-read that fails keeps the files on screen — drafts
      // included — unless no read has ever answered.
      setLoad((s) => (quiet && s.status === 'ready' ? s : { status: 'error', error: errorText(e) }));
    }
  };
  useEffect(() => { void fetchProfile(); }, []);
  useFreshness(['profile'], () => { void fetchProfile(true); });
  // adoptProfile is a write's own answer — a save or a learned-line
  // promote — the newest truth the reads must not overwrite.
  const adoptProfile = (d) => { seq.current += 1; setLoad({ status: 'ready', doc: d }); };
  const doc = load.doc;
  const save = async (key) => {
    setBusy(key);
    try {
      const next = await api.saveProfile({ [key]: drafts[key] });
      adoptProfile(next);
      setDrafts((d) => ({ ...d, [key]: undefined }));
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  return html`<div>
    <${PageHeader} title="Profile" desc="Who you are, and the assistant you want. Every thread reads both — threads on a provider, agents, and NusaBoss — from its next message. Only you change them; the assistant suggests, it never edits." />
    <div class="flex flex-col gap-8">
    ${load.status === 'loading' && html`<div class="flex flex-col gap-2"><div class="skeleton h-5 w-40"></div><div class="skeleton h-40 rounded-xl"></div></div>`}
    ${load.status === 'error' && html`<${ErrorBlock} title="Could not load your profile" message=${load.error} onRetry=${() => fetchProfile()} />`}
    ${doc && PROFILE_FILES.map((f) => {
      const value = drafts[f.key] ?? doc[f.key];
      const size = byteLength(value);
      const over = size > doc.maxBytes;
      const dirty = drafts[f.key] !== undefined && drafts[f.key].trim() !== doc[f.key];
      const clipped = doc.clipped.includes(f.file);
      return html`<${Section} key=${f.key} title=${html`${f.title} <span class="font-mono text-xs font-normal text-faint">${f.file}</span>`} desc=${f.desc}>
        <div class="flex flex-col gap-2">
          ${clipped && html`<p class="text-xs text-warn">This file is longer than ${fmtKiB(doc.maxBytes)}: threads read only its beginning. Shorten it here to save the whole of it.</p>`}
          <${TextArea} class="font-mono min-h-40"
            rows="8" value=${value} placeholder=${f.placeholder} aria-label=${f.file}
            onInput=${(e) => { const v = e.target.value; setDrafts((d) => ({ ...d, [f.key]: v })); }}></${TextArea}>
          <div class="flex items-center justify-between gap-3">
            <span class=${cx('text-xs', over ? 'text-bad' : 'text-faint')}>${over ? `Too long: ${fmtKiB(size)} of ${fmtKiB(doc.maxBytes)}` : `${fmtKiB(size)} of ${fmtKiB(doc.maxBytes)}`}${!value.trim() ? ' · not written yet' : ''}</span>
            <div class="flex items-center gap-2">
              ${dirty && html`<${Button} kind="ghost" disabled=${busy === f.key} onClick=${() => setDrafts((d) => ({ ...d, [f.key]: undefined }))}>Discard</${Button}>`}
              <${Button} kind="primary" busy=${busy === f.key} disabled=${!dirty || over} onClick=${() => save(f.key)}>Save</${Button}>
            </div>
          </div>
        </div>
      </${Section}>`;
    })}
    <${LearnedAboutYou} onProfile=${adoptProfile} />
    ${doc && html`<p class="text-xs text-faint">Both are plain Markdown files in <span class="font-mono break-all">${doc.dir}</span> — edit them by hand if you prefer; threads pick up the change from their next message. Your time zone is read from this machine.</p>`}
    </div>
  </div>`;
}

// LearnedAboutYou is the Profile page's third card: what the nightly pass
// learned from the owner's own messages. About lines ride every thread;
// style lines reach only a persona with Use learned style on. The owner
// reads each line, forgets it, or moves it into user.md / soul.md — the
// promote answers the updated profile, which the page adopts. The checkbox
// is memory.learn; the lists dim while learning is off and the whole card
// is disabled while memory itself is off.
function LearnedAboutYou({ onProfile }) {
  const [load, setLoad] = useState({ status: 'loading' });
  const [sett, setSett] = useState({ status: 'loading' });
  const [maintAt, setMaintAt] = useState(null);
  const [busy, setBusy] = useState(() => new Set());
  const [learnBusy, setLearnBusy] = useState(false);
  // seq orders the reads against each other and against the card's own
  // writes: a forget, a promote, or the learn switch answers newer than
  // any GET issued before it, so an older answer never lands last.
  const seq = useRef(0);

  const fetchLearned = (quiet = false) => {
    const mine = ++seq.current;
    api.memoryLearned().then(
      (view) => { if (mine === seq.current) setLoad({ status: 'ready', view }); },
      (e) => {
        if (mine !== seq.current) return;
        setLoad((s) => (quiet && s.status === 'ready' ? s : { status: 'error', error: errorText(e) }));
      },
    );
  };
  const fetchAll = async (quiet = false) => {
    const mine = ++seq.current;
    if (!quiet) {
      setLoad({ status: 'loading' });
      setSett({ status: 'loading' });
    }
    try {
      const [view, doc, maint] = await Promise.all([api.memoryLearned(), api.settings(), api.memoryMaintenance()]);
      if (mine !== seq.current) return;
      setLoad({ status: 'ready', view });
      setSett({ status: 'ready', doc });
      setMaintAt(maint?.at || '03:00');
    } catch (e) {
      if (mine !== seq.current) return;
      setLoad((s) => (quiet && s.status === 'ready' ? s : { status: 'error', error: errorText(e) }));
      setSett((s) => (quiet && s.status === 'ready' ? s : { status: 'error' }));
    }
  };
  useEffect(() => { void fetchAll(); }, []);
  // Learned lines ride the memory notices their writes now emit, the
  // profile notice a promote's file write fires, and the setting notice
  // the learn switch and memory.enabled writes fire.
  useFreshness(['profile', 'memory', 'setting'], () => { void fetchAll(true); });

  const view = load.status === 'ready' ? load.view : null;
  const about = view?.about || [];
  const style = view?.style || [];
  const empty = about.length === 0 && style.length === 0;
  const memoryOff = sett.status === 'ready' && sett.doc?.memory?.enabled === 'off';
  // The view's enabled is the server's word — memory and learning both on.
  // The checkbox reads memory.learn from the settings document.
  const learningOff = view !== null && !view.enabled && !memoryOff;
  const learnOn = sett.status === 'ready' ? sett.doc?.memory?.learn !== 'off' : view?.enabled !== false;

  const drop = (id) => setLoad((x) => x.status === 'ready' ? {
    ...x,
    view: { ...x.view, about: x.view.about.filter((l) => l.id !== id), style: x.view.style.filter((l) => l.id !== id) },
  } : x);

  const act = async (line, kind) => {
    if (busy.has(line.id)) return;
    setBusy((s) => new Set(s).add(line.id));
    try {
      if (kind === 'forget') {
        await api.forgetLearned(line.id);
        seq.current += 1;
        drop(line.id);
      } else {
        // Promote answers the updated profile; the page's file editors
        // adopt it so a later save does not write the line back out.
        const doc = await api.promoteLearned(line.id);
        seq.current += 1;
        drop(line.id);
        onProfile?.(doc);
      }
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy((s) => { const n = new Set(s); n.delete(line.id); return n; });
  };

  const setLearn = async (on) => {
    if (learnBusy) return;
    setLearnBusy(true);
    try {
      const d = await api.setSetting('memory.learn', on ? 'on' : 'off');
      seq.current += 1;
      setSett({ status: 'ready', doc: d });
      void fetchLearned();
    } catch (e) { toast(errorText(e), 'error'); }
    setLearnBusy(false);
  };

  const lineRow = (l, promote) => html`<div key=${l.id} class="flex items-start gap-3 max-sm:flex-col max-sm:gap-1.5 px-4 py-3">
    <p class="flex-1 min-w-0 text-sm leading-relaxed break-words max-sm:w-full">${l.text}</p>
    <div class="flex items-center gap-1.5 shrink-0 max-sm:-ml-3">
      <${Button} kind="ghost" disabled=${busy.has(l.id) || memoryOff} onClick=${() => act(l, 'forget')}>Forget</${Button}>
      <${Button} kind="ghost" disabled=${busy.has(l.id) || memoryOff} onClick=${() => act(l, promote)}>${promote === 'user.md' ? 'Move to user.md' : 'Move to soul.md'}</${Button}>
    </div>
  </div>`;

  const lists = html`<div class=${cx('flex flex-col gap-5', (learningOff || memoryOff) && 'opacity-60')}>
    ${about.length > 0 && html`<div>
      <div class="px-1 pb-1.5 text-xs font-medium text-muted">About you</div>
      <${Card}>${about.map((l) => lineRow(l, 'user.md'))}</${Card}>
    </div>`}
    ${style.length > 0 && html`<div>
      <div class="px-1 pb-1.5 text-xs font-medium text-muted">Style</div>
      <${Card}>${style.map((l) => lineRow(l, 'soul.md'))}</${Card}>
    </div>`}
    ${empty && view?.enabled && html`<p class="text-sm text-muted px-1">${maintAt === 'off'
      ? html`Nothing learned yet. The nightly pass is off in <a class="text-accent hover:underline" href="#/settings/memory">Settings → Memory</a>.`
      : `Nothing learned yet. NusaShell learns from your messages each night at ${maintAt || '…'}.`}</p>`}
  </div>`;

  return html`<${Section} title="Learned about you">
    ${load.status === 'loading' && html`<div class="flex flex-col gap-2"><div class="skeleton h-5 w-40"></div><div class="skeleton h-32 rounded-xl"></div></div>`}
    ${load.status === 'error' && html`<${ErrorBlock} title="Could not load learned lines" message=${load.error} onRetry=${() => fetchAll()} />`}
    ${load.status === 'ready' && html`<${Card}>
      <div class="px-4 py-3.5 flex items-center gap-4">
        <div class="flex-1 min-w-0">
          <div class="text-sm font-medium">Let NusaShell learn from my messages</div>
        </div>
        <${Toggle} label="Let NusaShell learn from my messages" checked=${learnOn} disabled=${learnBusy || memoryOff} onChange=${setLearn} />
      </div>
      ${memoryOff && html`<div class="px-4 py-3.5">
        <p class="text-sm text-muted">Memory is off. Turn it on in <a class="text-accent hover:underline" href="#/settings/memory">Settings → Memory</a> to learn from your messages.</p>
      </div>`}
      ${learningOff && html`<div class="px-4 py-3.5">
        <p class="text-sm text-muted">Learning is off. Nothing new is learned, and nothing here is sent to the model.</p>
      </div>`}
      <div class="px-4 py-3.5">${lists}</div>
    </${Card}>`}
  </${Section}>`;
}

const fmtKiB = (n) => (n < 1024 ? `${n} B` : `${(n / 1024).toFixed(1)} KiB`);

// BossSettings is NusaBoss's page: where it works, how often it checks in,
// and where its reports went. The assistant itself is permanent, so there is
// nothing to create or remove here.
function BossSettings() {
  const s = useStore();
  const [doc, { reload, saved }] = useSettingsDoc();
  const [busy, setBusy] = useState('');
  useEffect(() => { loadBoss(); }, []);
  const b = s.boss;
  const hb = b?.heartbeat || {};
  const afterSave = (d) => { saved(d); loadBoss(); };
  const setSwitch = async (key, v) => {
    setBusy(key);
    try { afterSave(await api.setSetting(key, v ? 'on' : 'off')); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const check = async () => {
    setBusy('check');
    try {
      const how = await bossHeartbeat();
      toast(how === 'dropped' ? 'NusaBoss is busy — this check was skipped.' : 'NusaBoss is checking now.');
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const off = doc.status === 'ready' && getPath(doc.d, 'boss.enabled') === 'off';
  const last = hb.lastAt
    ? `${new Date(hb.lastAt).toLocaleString()} — ${({ ran: 'checked', skipped_busy: 'skipped, it was busy', failed: 'failed' })[hb.lastOutcome] || hb.lastOutcome}${hb.lastError ? ': ' + hb.lastError : ''}`
    : 'No check yet.';
  return html`<div>
    <${PageHeader} title="NusaBoss" desc="Your resident assistant: one permanent thread that watches over this NusaShell and reports what needs you. It can be cleared or compacted, never deleted."
      action=${b?.conversationId && html`<a href=${'#/c/' + encodeURIComponent(b.conversationId)}
        class="inline-flex items-center gap-1.5 h-8 px-3 rounded-lg border border-line bg-raised text-sm hover:bg-hover shrink-0"><${Icon} name="message" size=${14} /> Open</a>`} />
    <div class="flex flex-col gap-8">
    ${doc.status === 'ready' && html`<${Card}>
      <${Row} inline title="NusaBoss" desc="Off stops every watcher, the heartbeat, and every incident trigger. The thread stays.">
        <${Toggle} checked=${!off} disabled=${busy === 'boss.enabled'} onChange=${(v) => setSwitch('boss.enabled', v)} label="NusaBoss" />
      </${Row}>
    </${Card}>`}
    <fieldset disabled=${off} class="contents">
    ${doc.status === 'loading' && html`<div class="flex flex-col gap-2"><div class="skeleton h-5 w-40"></div><div class="skeleton h-32 rounded-xl"></div></div>`}
    ${doc.status === 'error' && html`<${ErrorBlock} title="Could not load settings" message=${doc.error} onRetry=${reload} />`}
    ${doc.status === 'ready' && html`<${Section} title="Workspace" desc="Applies the next time NusaBoss is idle.">
      <${Card}>
        <${SettingField} field=${{ key: 'boss.workspace', label: 'Folder', desc: 'Where NusaBoss works. ~ is your home folder; the folder is created if missing.', type: 'text' }}
          value=${getPath(doc.d, 'boss.workspace')} onSaved=${afterSave} />
        ${b?.workspace && html`<${Row} title="Resolved path" desc=${b.workspaceError || 'The folder its turns run in.'}>
          <span class=${cx('font-mono text-xs break-all', b.workspaceError ? 'text-bad' : 'text-muted')}>${b.workspace}</span>
        </${Row}>`}
      </${Card}>
    </${Section}>
    <${Section} title="Heartbeat" desc="A scheduled check for what raises no alert of its own — stuck threads, automations that did not run, tightening resources. A check due while NusaBoss is working is skipped, not queued.">
      <${Card}>
        <${Row} inline title="Check in on its own" desc=${hb.on && hb.nextAt ? 'Next check at ' + new Date(hb.nextAt).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) + '.' : 'Each check is one model turn in the heartbeat’s own thread.'}>
          <${Toggle} checked=${getPath(doc.d, 'boss.heartbeat') !== 'off'} disabled=${off || busy === 'boss.heartbeat'} onChange=${(v) => setSwitch('boss.heartbeat', v)} label="Heartbeat" />
        </${Row}>
        <${Row} inline title="Model" desc=${hb.needsModel
          ? 'None yet, so no check can run. Pick a model for NusaBoss and the heartbeat takes it too.'
          : hb.binding?.default ? 'Your default for new threads. A model you pick for NusaBoss before the first check is taken instead.'
          : 'The heartbeat has its own model. Change it in its thread; changing NusaBoss’s does not move it.'}>
          <span class="flex min-w-0 items-center gap-3">
            ${hb.binding && html`<span class="min-w-0 truncate text-sm" data-heartbeat-model>${heartbeatModel(s)}</span>`}
            ${b?.conversationId && html`<a href=${'#/c/' + encodeURIComponent(hb.needsModel ? b.conversationId : b.watchRoomId || b.conversationId)}
              class="text-sm text-accent hover:underline shrink-0">${hb.needsModel ? 'Pick a model' : 'Change'}</a>`}
          </span>
        </${Row}>
        <${SettingField} field=${{ key: 'boss.heartbeat_interval', label: 'Every', desc: 'Time between checks. At least 5 minutes.', type: 'duration', unit: 'm', min: 5, step: 5 }}
          value=${getPath(doc.d, 'boss.heartbeat_interval')} onSaved=${afterSave} />
        <${Row} title="Last check" desc=${last}>
          <${Button} busy=${busy === 'check'} disabled=${off || !b?.conversationId} onClick=${check}><${Icon} name="refresh" size=${13} /> Check now</${Button}>
        </${Row}>
      </${Card}>
    </${Section}>`}
    <${Section} title="Watching" desc="What NusaShell itself watches and reports to NusaBoss.">
      <${Card}>
        ${!b && s.bossLoad?.status === 'error' && html`<div class="p-3"><${ErrorBlock} title="Could not load NusaBoss" message=${s.bossLoad.error} onRetry=${loadBoss} /></div>`}
        ${!b && s.bossLoad?.status !== 'error' && html`<div class="px-4 py-3.5"><div class="skeleton h-4 w-1/2" data-boss-loading></div></div>`}
        ${b && doc.status === 'ready' && html`<${Row} inline title="NusaShell itself" desc="An exit without a clean shutdown — a crash, an out-of-memory kill, a power loss — is reported when it starts again.">
          <${Toggle} checked=${getPath(doc.d, 'boss.watch_exit') !== 'off'}
            disabled=${off || busy === 'boss.watch_exit'}
            onChange=${(v) => setSwitch('boss.watch_exit', v)} label="Watch NusaShell itself" />
        </${Row}>`}
        ${(b?.sources || []).map((src) => {
          const [label, tone] = BOSS_SOURCE[src.state] || [];
          const sw = SOURCE_SWITCH[src.kind];
          return html`<${Row} inline key=${src.kind} title=${src.name}
            desc=${html`${src.detail && html`<span class=${cx('block', (src.state === 'limited' || src.state === 'unavailable') && 'text-warn')}>${src.detail}</span>`}<span class="block">${SOURCE_DESC[src.kind] || ''}</span>`}>
            ${label && html`<span class=${cx('text-xs font-medium', tone)}>${label}</span>`}
            ${sw && doc.status === 'ready' && html`<${Toggle} checked=${getPath(doc.d, sw[0]) !== 'off'}
                disabled=${off || busy === sw[0]}
                onChange=${(v) => setSwitch(sw[0], v)} label=${sw[1]} />`}
          </${Row}>`;
        })}
      </${Card}>
    </${Section}>
    <${Watchers} />
    <${Section} title="Reports" desc="Reports show on this machine's desktop. NusaBoss sends one to your linked chats only when it chooses notify_owner; delivery is tracked here.">
      <${Card}>
        ${!b && s.bossLoad?.status === 'error' && html`<div class="p-3"><${ErrorBlock} title="Could not load NusaBoss" message=${s.bossLoad.error} onRetry=${loadBoss} /></div>`}
        ${!b && s.bossLoad?.status !== 'error' && html`<div class="px-4 py-3.5"><div class="skeleton h-4 w-1/2" data-boss-loading></div></div>`}
        ${b && !b.deliveries?.length && html`<p class="px-4 py-3.5 text-sm text-faint">No report has gone to a chat yet.</p>`}
        ${b?.deliveries?.slice(0, 8).map((d) => {
          const [label, tone] = BOSS_DELIVERY[d.state] || BOSS_DELIVERY.unknown;
          return html`<${Row} key=${d.messageId + d.chat} title=${(d.chat || d.channel) + ' · ' + d.channel}
            desc=${new Date(d.createdAt).toLocaleString() + (d.reason ? ' — ' + d.reason : '')}>
            <span class=${cx('text-xs font-medium', tone)}>${label}${d.attempts > 1 ? ` · ${d.attempts} tries` : ''}</span>
          </${Row}>`;
        })}
      </${Card}>
    </${Section}>
    ${(b?.incidents || []).length > 0 && html`<${Section} title="Open incidents" desc="Conditions a monitor reported that have not cleared. A repeat of the same incident updates it instead of alerting again.">
      <${Card}>${b.incidents.map((i) => html`<${Row} key=${i.key} title=${i.title} desc=${i.key + ' · since ' + new Date(i.since).toLocaleString() + (i.count > 1 ? ` · ${i.count} times` : '')}>
        <span class=${cx('text-xs font-medium', i.severity === 'urgent' ? 'text-bad' : 'text-muted')}>${i.severity === 'urgent' ? 'Urgent' : 'Routine'}</span>
      </${Row}>`)}</${Card}>
    </${Section}>`}
    </fieldset>
    </div>
  </div>`;
}

const categoryLabel = (id) => {
  const words = id.replace(/_/g, ' ');
  return words.charAt(0).toUpperCase() + words.slice(1);
};

// Desktop notifications show on the machine the server runs on — useful
// when that is this computer, silent on a headless server. Below it the
// owner picks which events may notify at all, and whether turns the owner
// did not ask for still reach the desktop in sidekick, critic, and watch rooms — the category list comes from the server, never a copy here.
function Notifications({ on, sidekick, onSaved }) {
  const [st, setSt] = useState({ status: 'loading' });
  const [busy, setBusy] = useState('');
  // seq orders the category reads against each other and against the
  // writes' own follow-up reads: an older answer never lands last.
  const seq = useRef(0);
  const load = (quiet = false) => {
    const mine = ++seq.current;
    api.notifications().then(
      (d) => { if (mine === seq.current) setSt({ status: 'ready', d }); },
      (e) => {
        if (mine !== seq.current) return;
        // A quiet re-read that fails keeps the categories on screen; one
        // over a first load nobody has seen still shows its error.
        setSt((s) => (quiet && s.status === 'ready' ? s : { status: 'error', error: errorText(e) }));
      },
    );
  };
  useEffect(() => { load(); }, []);
  useFreshness(['setting'], () => load(true));
  const toggle = async (v) => {
    setBusy('toggle');
    try { onSaved(await api.setSetting('notifications.desktop', v ? 'on' : 'off')); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const toggleLeaf = async (leaf, v) => {
    setBusy(leaf);
    try {
      onSaved(await api.setSetting(leaf, v ? 'on' : 'off'));
      load(true);
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const test = async () => {
    setBusy('test');
    try { await api.testNotification(); toast('Sent a test notification.'); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const d = st.d;
  const desc = st.status === 'loading' ? 'Checking this machine…'
    : st.status === 'error' ? 'Could not check this machine.'
    : d.available ? 'Shown on the computer the server runs on.'
    : `Not available on the server: ${d.reason || 'no notification service'}.`;
  // The category card answers to the main switch and to the machine: with
  // desktop notifications off, or no service to show them on, its rows are
  // dimmed. Until the machine has answered they are only disabled.
  const dimmed = st.status === 'ready' && (!on || !d.available);
  const locked = dimmed || st.status !== 'ready';
  const categories = (d?.categories || []).filter((c) => c.id !== 'test');
  return html`<div class="flex flex-col gap-8">
    <${Card}>
        <${Row} inline title="Desktop notifications" desc=${desc}>
          ${d?.available && html`<${Button} kind="ghost" busy=${busy === 'test'} onClick=${test}><${Icon} name="bell" size=${13} /> Test</${Button}>`}
          <${Toggle} checked=${on} disabled=${busy === 'toggle' || (st.status === 'ready' && !d.available)} onChange=${toggle} label="Desktop notifications" />
        </${Row}>
    </${Card}>
    <${Section} title="Notify me about" class=${dimmed ? 'opacity-50' : ''}>
      <${Card} aria-disabled=${dimmed || undefined}>
        ${st.status === 'loading' && html`<div class="px-4 py-3 flex flex-col gap-2">${[1, 2, 3].map((i) => html`<div key=${i} class="skeleton h-6 rounded"></div>`)}</div>`}
        ${st.status === 'error' && html`<${ErrorBlock} title="Could not load the categories" message=${st.error} onRetry=${() => load()} />`}
        ${categories.map((c) => {
          const known = NOTIFY_LABELS[c.id];
          return html`<${Row} inline key=${c.id} title=${known ? known[0] : categoryLabel(c.id)} desc=${known ? known[1] : undefined}>
            <${Toggle} checked=${c.on} disabled=${locked || busy === 'notifications.events.' + c.id} onChange=${(v) => toggleLeaf('notifications.events.' + c.id, v)} label=${known ? known[0] : categoryLabel(c.id)} />
          </${Row}>`;
        })}
        <${Row} inline title="Sidekick turns" desc="Also for turns you did not start, in sidekick, critic, and watch rooms.">
          <${Toggle} checked=${sidekick} disabled=${locked || busy === 'notifications.sidekick'} onChange=${(v) => toggleLeaf('notifications.sidekick', v)} label="Sidekick turns" />
        </${Row}>
      </${Card}>
    </${Section}>
  </div>`;
}

// ---------------- Tools ----------------

const TOOL_TABS = [
  { id: 'tools', label: 'MCP servers', icon: 'plug', href: '#/settings/tools' },
  { id: 'browser', label: 'Browser', icon: 'globe', href: '#/settings/browser' },
  { id: 'catalog', label: 'Tool catalog', icon: 'tool', href: '#/settings/catalog' },
];

function Tools({ tab }) {
  return html`<div>
    <${PageHeader} title="Tools" desc="What threads can use besides the model itself." />
    <${Tabs} label="Tools" tabs=${TOOL_TABS} current=${tab} class="mb-5" />
    ${tab === 'tools' && html`<${McpServers} />`}
    ${tab === 'browser' && html`<div class="flex flex-col gap-8">
      <${BrowserSetup} />
      <${BrowserAgentPages} />
      <${BrowserProfiles} />
      <${BrowserLogins} />
    </div>`}
    ${tab === 'catalog' && html`<${ToolCatalog} />`}
  </div>`;
}

// UpdateProgress is the install bar both update sections share. doneText is
// what a succeeded job says; restartText, when given, replaces the running
// text while the job sits on the restart phase — the Desktop installer is not
// this server restarting.
function UpdateProgress({ prog, doneText, restartText }) {
  if (!prog) return null;
  const pct = prog.bytesTotal ? Math.round((prog.bytesDone / prog.bytesTotal) * 100) : null;
  const text = prog.state === 'failed'
    ? html`<span class="text-bad">${prog.error || 'Install failed.'}</span>`
    : prog.state === 'succeeded'
      ? doneText
      : prog.phase === 'restart' && restartText
        ? restartText
        : `${prog.phase || 'Working'}${pct != null ? ` · ${pct}%` : ''}`;
  return html`<div class="flex flex-col gap-1.5" role="status">
    <div class="h-1.5 rounded-full bg-line overflow-hidden"><div class="h-full bg-accent transition-all" style=${{ width: (pct ?? (prog.state === 'succeeded' ? 100 : 5)) + '%' }}></div></div>
    <div class="text-xs text-muted">${text}</div>
  </div>`;
}

// ---------------- About ----------------

const REPO = 'https://github.com/jahrulnr/NusaShell';
const ABOUT_LINKS = [
  { label: 'Documentation', icon: 'book', href: 'https://jahrulnr.github.io/NusaShell/' },
  { label: 'Source code', icon: 'code', href: REPO },
  { label: 'Changelog', icon: 'clock', href: REPO + '/blob/master/CHANGELOG.md' },
  { label: 'License: GPLv3', icon: 'file', href: REPO + '/blob/master/LICENSE' },
];

function About() {
  const s = useStore();
  const u = s.update;
  const [busy, setBusy] = useState('');
  const [prog, setProg] = useState(null);
  // The install ended without the server coming back as a new version: the
  // page says so and offers the one thing it can still do.
  const [stuck, setStuck] = useState(false);

  // Only what the server already reports: no paths, names, or settings.
  const copyDiagnostics = async () => {
    setBusy('copy');
    try {
      const sys = await api.telemetrySystem();
      const lines = [`NusaShell ${u?.current || 'unknown'} · ${sys.os}/${sys.arch} · ${sys.goVersion}`];
      if (s.desktopUpdate?.current) lines.push(`Desktop ${s.desktopUpdate.current}`);
      if (!navigator.clipboard) throw new Error('This browser does not let a page without HTTPS copy.');
      await navigator.clipboard.writeText(lines.join('\n'));
      toast('Copied.');
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const check = async () => {
    setBusy('check');
    try { state.update = await api.checkUpdate(); emit(); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  // settle follows the install past the point where the server replaces
  // itself: the install state dies with the old process, so the version the
  // new one answers with is what the page reloads on (lib/install.js).
  const install = async () => {
    const ok = await askConfirm({
      title: 'Install update?',
      body: `NusaShell will download ${u?.latest ? 'v' + u.latest : 'the latest release'}, verify it, replace the binary and restart. This page reloads itself once the new version answers; if it does not come back, it offers you a reload instead.`,
      confirm: 'Update',
    });
    if (!ok) return;
    setBusy('install');
    setStuck(false);
    try {
      setProg(await api.installUpdate());
      const out = await settleInstall({
        progress: api.installProgress,
        version: api.update,
        sleep: (ms) => new Promise((r) => setTimeout(r, ms)),
        reload: () => location.reload(),
        onProgress: (p) => setProg(p),
        from: u?.current || '',
      });
      if (out.outcome === 'failed') {
        setProg({ ...(out.progress || {}), state: 'failed', error: out.error || 'Install failed.' });
        toast('Update failed: ' + (out.error || 'the installer reported an error'), 'error');
      } else if (out.outcome === 'timeout') {
        setStuck(true);
        toast(out.version
          ? `The server answers ${out.version} — the update did not take effect. Reload to retry.`
          : 'The server has not answered yet. Reload once it is back.', 'error');
      }
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };

  return html`<div>
    <${PageHeader} title="About" desc="A local agent harness. Everything runs on this machine." />
    <div class="flex flex-col gap-8">
    <div class="flex flex-col gap-3">
      <${LogoWave} state="chosen" />
      <${Card}>
        <${Row} inline title="Version" desc=${u?.enabled === false ? 'Development build — update checks are off.' : null}>
          <span class="font-mono text-sm">${u?.current || '—'}</span>
        </${Row}>
        ${u?.enabled !== false && html`<${Row} title="Latest release"
          desc=${u?.error ? u.error : u?.checkedAt ? 'Checked ' + new Date(u.checkedAt).toLocaleString() : 'Not checked yet'}>
          ${u?.latest && html`<span class="font-mono text-sm">${u.latest}</span>`}
          <${Button} busy=${busy === 'check'} disabled=${!!busy} onClick=${check}>Check now</${Button}>
        </${Row}>`}
        ${u?.available && html`<div class="px-4 py-3.5 flex flex-col gap-3">
          <div class="flex items-center justify-between gap-4">
            <div><div class="text-sm font-medium">Update to ${u.latest}</div>
              ${u.releaseUrl && html`<${ExternalLink} class="text-xs text-accent underline" href=${u.releaseUrl}>Release notes</${ExternalLink}>`}</div>
            ${u.installable
              ? html`<${Button} kind="primary" busy=${busy === 'install'} disabled=${!!busy} onClick=${install}><${Icon} name="download" size=${14} /> Install & restart</${Button}>`
              : html`<code class="text-xs text-muted">${u.installCommand}</code>`}
          </div>
          <${UpdateProgress} prog=${prog} doneText="Installed — restarting the server…" />
          ${stuck && html`<div class="flex items-center justify-between gap-3 rounded-lg border border-line bg-panel px-3 py-2 text-sm">
            <span class="text-muted">The server did not report a new version. Reload to check where the update stands.</span>
            <${Button} onClick=${() => location.reload()}><${Icon} name="refresh" size=${14} /> Reload</${Button}>
          </div>`}
          ${u.notes && html`<details class="text-sm" open>
            <summary class="cursor-pointer text-muted">What's new</summary>
            <div class="mt-2 max-h-72 overflow-y-auto overflow-x-hidden min-w-0">
              <${Markdown} text=${u.notes} />
            </div>
          </details>`}
        </div>`}
        <${Row} inline title="Diagnostics" desc="Version and platform, to paste into a bug report.">
          <${Button} busy=${busy === 'copy'} disabled=${!!busy} onClick=${copyDiagnostics}><${Icon} name="copy" size=${14} /> Copy</${Button}>
        </${Row}>
      </${Card}>
    </div>
    <${DesktopUpdate} />
    <${Section} title="Links">
      <div class="grid grid-cols-2 sm:grid-cols-4 gap-2">
        ${ABOUT_LINKS.map((l) => html`<${ExternalLink} key=${l.label} href=${l.href}
          class="flex items-center gap-2 h-10 px-3 rounded-lg border border-line bg-panel hover:bg-hover text-sm">
          <${Icon} name=${l.icon} size=${15} class="text-muted shrink-0" /><span class="truncate">${l.label}</span></${ExternalLink}>`)}
      </div>
    </${Section}>
    </div>
  </div>`;
}

// DesktopUpdate is About's second section: the NusaShell Desktop app's own
// release line. It shows only when the server reports `enabled` — Desktop is
// installed and this platform updates it here (Windows); Linux updates it
// through apt. A succeeded install means the NSIS installer finished; the Desktop window
// closes and reopens itself, so this page keeps running and just re-reads.
function DesktopUpdate() {
  const s = useStore();
  const d = s.desktopUpdate;
  const [busy, setBusy] = useState('');
  const [prog, setProg] = useState(null);

  const check = async () => {
    setBusy('check');
    try { state.desktopUpdate = await api.checkDesktopUpdate(); emit(); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  const install = async () => {
    const ok = await askConfirm({
      title: 'Update Desktop app?',
      body: `NusaShell will download Desktop ${d?.latest ? 'v' + d.latest : 'the latest release'}, verify it, and run its installer. The Desktop window closes and reopens on the new version; Core and your threads keep running.`,
      confirm: 'Update',
    });
    if (!ok) return;
    setBusy('install');
    try {
      let p = await api.installDesktopUpdate();
      setProg(p);
      while (p?.state === 'running') {
        await new Promise((r) => setTimeout(r, 1000));
        // A poll that fails ends the loop quietly: the Desktop window may be
        // closing for its installer, and the page has nothing left to say.
        try { p = await api.desktopInstallProgress(); } catch { break; }
        setProg(p);
      }
      if (p?.state === 'succeeded') {
        state.desktopUpdate = await api.desktopUpdate();
        emit();
      } else if (p?.state === 'failed') {
        toast('Desktop update failed: ' + (p.error || 'the installer reported an error'), 'error');
      }
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };

  if (!d?.enabled) return null;
  return html`<${Section} title="Desktop app" desc="The NusaShell window app on this computer. Updating it leaves Core and your threads running.">
    <${Card}>
      <${Row} inline title="Version"><span class="font-mono text-sm">${d.current || '—'}</span></${Row}>
      <${Row} title="Latest release"
        desc=${d.error ? d.error : d.checkedAt ? 'Checked ' + new Date(d.checkedAt).toLocaleString() : 'Not checked yet'}>
        ${d.latest && html`<span class="font-mono text-sm">${d.latest}</span>`}
        <${Button} busy=${busy === 'check'} disabled=${!!busy} onClick=${check}>Check now</${Button}>
      </${Row}>
      ${d.available && html`<div class="px-4 py-3.5 flex flex-col gap-3">
        <div class="flex items-center justify-between gap-4">
          <div><div class="text-sm font-medium">Update to ${d.latest}</div>
            ${d.releaseUrl && html`<${ExternalLink} class="text-xs text-accent underline" href=${d.releaseUrl}>Release notes</${ExternalLink}>`}</div>
          ${d.installable
            ? html`<${Button} kind="primary" busy=${busy === 'install'} disabled=${!!busy} onClick=${install}><${Icon} name="download" size=${14} /> Install & reopen</${Button}>`
            : html`<code class="text-xs text-muted">${d.installCommand}</code>`}
        </div>
        <${UpdateProgress} prog=${prog} doneText="Updated — Desktop reopens on the new version." restartText="Running the installer…" />
        ${d.notes && html`<details class="text-sm" open>
          <summary class="cursor-pointer text-muted">What's new</summary>
          <div class="mt-2 max-h-72 overflow-y-auto overflow-x-hidden min-w-0">
            <${Markdown} text=${d.notes} />
          </div>
        </details>`}
      </div>`}
    </${Card}>
  </${Section}>`;
}
