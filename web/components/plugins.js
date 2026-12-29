// Packages made for Claude Code, Codex, and Cursor: installed plugins, the
// recommended catalog, suggested and added marketplaces, direct installs,
// and the one setup dialog every install and enable passes through.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { useLiveRead } from '../lib/freshness.js';
import { useGitInstallOffer } from '../lib/git.js';
import { toast } from '../lib/store.js';
import { searchItems } from '../lib/search.js';
import { pollMCPRuntime } from '../lib/mcpruntime.js';
import { Icon } from './icons.js';
import { cx, Button, Card, Checkbox, Dialog, Disclosure, ErrorBlock, ExternalLink, PageHeader, Section, Spinner, TextInput, Toggle } from './ui.js';
import { ConfigField, LONG_COPY, PluginSetup, pluginConfigMissing, pluginNeedsDialog } from './pluginsetup.js';
import { GitInstallPrompt } from './gitinstall.js';
import { HookText, HookIgnoredList } from './hookrow.js';
import { PLUGIN_HOOKS } from '../lib/disclosures.js';

const card = 'rounded-xl border border-line bg-panel';
const FORMAT = { claude: 'Claude Code', codex: 'Codex', cursor: 'Cursor', 'agent-plugins': 'Agent Plugins', bare: 'Plain' };
const arr = (x) => Array.isArray(x) ? x : [];
const isFolder = (value) => /^(\/|~|[A-Za-z]:[\\/])/.test(value);
const base = (path) => (path || '').split('/').pop().replace(/\.[^.]+$/, '');
const sourceText = (s) => s?.kind === 'path' ? s.path : [s?.url || '', s?.subdir || ''].filter(Boolean).join(' · ');
// originText is the direct-install source line on a plugin card: the folder
// path, the npm package, or the Git URL with its ref/sha pin shortened.
const originText = (s) => {
  if (!s) return '';
  if (s.kind === 'path') return s.path || '';
  if (s.kind === 'npm') return s.package ? `npm ${s.package}${s.version ? '@' + s.version : ''}` : '';
  const pins = [s.ref && `ref ${s.ref.slice(0, 12)}`, s.sha && `sha ${s.sha.slice(0, 12)}`].filter(Boolean);
  return [s.url || '', ...pins, s.subdir || ''].filter(Boolean).join(' · ');
};
const count = (x) => arr(x).length;
const fmtMB = (v) => (Number.isInteger(v) ? String(v) : String(Math.round(v * 10) / 10));
// programDownloadLine is the recommended card's one-line program summary:
// what the pinned download is and this machine's build size, both server
// data — the page never computes the size itself.
const programDownloadLine = (program) => {
  const name = program?.title || program?.name || 'the program';
  const size = program?.size > 0 ? `, ${Math.max(1, Math.round(program.size / 1048576))} MB` : '';
  return `Downloads ${name} ${program?.version || ''}${size}.`;
};
// programStateLine is the installed row's program status word.
const programStateLine = (program) => {
  if (program.state === 'ready') return 'ready';
  if (program.state === 'installing') return 'downloading…';
  if (program.state === 'unsupported') return 'no build for this system';
  return 'not downloaded';
};
// suggestedFacts is the "316 plugins · about 10 MB download" tail a suggested
// marketplace carries; each part drops out when the manifest did not say.
const suggestedFacts = (s) => [
  s.plugins > 0 ? `${s.plugins} plugin${s.plugins === 1 ? '' : 's'}` : '',
  s.downloadMB > 0 ? `about ${fmtMB(s.downloadMB)} MB download` : '',
].filter(Boolean).join(' · ');
// suggestedLine is the same facts as a sentence under the no-match search
// button: "316 plugins, about 10 MB to download."
const suggestedLine = (s) => {
  const line = [
    s.plugins > 0 ? `${s.plugins} plugin${s.plugins === 1 ? '' : 's'}` : '',
    s.downloadMB > 0 ? `about ${fmtMB(s.downloadMB)} MB to download` : '',
  ].filter(Boolean).join(', ');
  return line ? `${line}.` : '';
};
// displayName is what the owner sees for a plugin everywhere: the catalog
// title when there is one, else the package name.
const displayName = (p) => p?.title || p?.name || '';
const REC_MARKET = 'nusashell-recommended';
// connectShort words a runtime failure on an installed row; the raw reason
// stays behind the Details disclosure. Unknown kinds read as a plain failure.
const connectShort = (kind) => ({ unreachable: 'Did not answer', unauthorized: 'Sign-in refused' })[kind] || 'Could not start';
// hookTag is the row's one hooks chip, from the server's hooks view: a
// plugin that runs with its hooks still off is worth a look, and one whose
// files moved since the owner allowed them has its hooks off until they
// read the commands again (ADR-0023 §9). Allowed hooks, or a plugin with
// none, carry no chip.
const hookTag = (p) => {
  if (!arr(p.hooks?.items).length) return null;
  if (p.hooks.state === 'changed') return { text: 'Hooks changed', title: "The plugin's files changed, so its hooks are off.", cls: 'bg-warn/10 text-warn' };
  if (p.hooks.state === 'off' && p.enabled) return { text: 'Hooks off', title: 'Open the plugin to read and allow its hooks.', cls: 'bg-raised text-muted' };
  return null;
};

function Header() {
  return html`<${PageHeader} title="Plugins" desc="Add abilities to every thread. A plugin can bring skills, commands, and tools." />`;
}

function relTime(t) {
  const s = Math.max(0, (Date.now() - Date.parse(t)) / 1000);
  if (!Number.isFinite(s) || !t) return '';
  if (s < 60) return 'just now';
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}

export function Plugins() {
  // The three reads are independent live reads: a plugin notice re-reads
  // each quietly, an older answer never lands over a newer one, and a
  // failed quiet read keeps the last good data — including while the
  // first load is still out, where the failure must show.
  const pluginsLive = useLiveRead(['plugin'], () => api.plugins());
  const marketsLive = useLiveRead(['plugin'], () => api.marketplaces());
  const catalogLive = useLiveRead(['plugin'], () => api.skills({ group: 'plugin', limit: 200 }));
  const gitOffer = useGitInstallOffer();
  const gitReady = gitOffer.data?.installed === true;
  const gitWasMissing = useRef(false);
  useEffect(() => {
    if (gitOffer.data?.installed === false) gitWasMissing.current = true;
    if (gitReady && gitWasMissing.current) {
      gitWasMissing.current = false;
      marketsLive.reload();
    }
  }, [gitOffer.data?.installed]);
  const [query, setQuery] = useState('');
  const [shown, setShown] = useState(50);
  const [setup, setSetup] = useState(null);
  const [expanded, setExpanded] = useState('');
  const [runtime, setRuntime] = useState({});
  const [drafts, setDrafts] = useState({});
  const [busy, setBusy] = useState('');
  const [removeAsk, setRemoveAsk] = useState(null);
  const [suggestBusy, setSuggestBusy] = useState('');
  const [openMarket, setOpenMarket] = useState('');
  // rowErrors holds each expanded row's last refused settings check, keyed
  // by plugin id — the same red block the setup dialog shows.
  const [rowErrors, setRowErrors] = useState({});
  // programViews holds each installing plugin's latest program state from
  // the per-second poll; the list read stays the rows' source of truth.
  const [programViews, setProgramViews] = useState({});
  // listDataRef mirrors the latest list read so a poll answer can tell
  // whether a newer list read has landed since it was written.
  const listDataRef = useRef(pluginsLive.data);
  listDataRef.current = pluginsLive.data;
  const waitingRef = useRef(false);

  // loadAll is the visible re-read every mutation and the setup dialog's
  // onChanged funnel through; it never throws.
  const loadAll = () => Promise.all([pluginsLive.reload(), marketsLive.reload(), catalogLive.reload()]);

  // The per-second program poll lands in programViews: { program, base }
  // where base is the list read it was written against. An 'installing'
  // view always overlays — the poll is still the freshest word and the
  // list can lag a start — while a settled view yields once a newer list
  // read lands, so a later change is never masked by a stale poll.
  const plist = (pluginsLive.data?.data || []).map((p) => {
    const v = p.program ? programViews[p.id] : undefined;
    return v?.program && (v.program.state === 'installing' || v.base === pluginsLive.data)
      ? { ...p, program: v.program } : p;
  });
  const marketList = marketsLive.data?.data || [];
  const suggested = marketsLive.data?.suggested || [];
  const recommended = marketList.find((m) => m.builtin) || null;
  const recEntries = arr(recommended?.entries);
  const addedMarkets = marketList.filter((m) => !m.builtin);
  const byId = useMemo(() => new Map(plist.map((p) => [p.id, p])), [pluginsLive.data, programViews]);
  const recByName = useMemo(() => new Map(recEntries.map((e) => [e.name, e])), [marketsLive.data]);
  const findPlugin = (market, name) => byId.get(name + '@' + market);
  const enabledCount = plist.filter((p) => p.enabled).length;
  const q = query.trim();
  const catalog = catalogLive.data?.data || [];

  const expandedPlugin = plist.find((p) => p.id === expanded);
  const waitingRuntime = !!(expandedPlugin?.enabled && arr(expandedPlugin.components?.mcpServers).some((s) => {
    const r = runtime[s.runtimeName];
    return !r || r.starting;
  }));
  waitingRef.current = waitingRuntime;
  useEffect(() => pollMCPRuntime({
    onData: (d) => setRuntime(d),
    done: () => !waitingRef.current,
    timeoutMs: 60_000,
  }), [expanded, waitingRuntime, plist.map((p) => p.id + p.enabled).join('|')]);

  // While a pinned program downloads the page re-reads its plugin about
  // once a second; program.state on the view is the only progress source.
  // Each poll lands in programViews — the list read stays the rows'
  // source of truth and the poll never covers it.
  const programIds = plist.filter((p) => p.program?.state === 'installing').map((p) => p.id).join('|');
  useEffect(() => {
    if (!programIds) return;
    const timer = setInterval(() => {
      for (const pid of programIds.split('|')) {
        api.plugin(pid).then((one) => setProgramViews((m) => ({ ...m, [pid]: { program: one?.program, base: listDataRef.current } })), () => {});
      }
    }, 1000);
    return () => clearInterval(timer);
  }, [programIds]);

  const programAction = async (p) => {
    setBusy('program:' + p.id);
    try {
      const view = await api.startProgram(p.id);
      // The POST's program view is the freshest state — land it against
      // the current list read; the per-second poll takes over from here.
      if (view?.program) setProgramViews((m) => ({ ...m, [p.id]: { program: view.program, base: listDataRef.current } }));
    } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
  };

  const enable = async (p) => {
    setBusy('enable:' + p.id);
    try {
      await api.enablePlugin(p.id);
      await pluginsLive.reload();
    } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
  };

  // A plugin's hooks answer (ADR-0023 §9): allow sends the digest of the view
  // the owner is looking at, so the answer holds for the commands they read.
  // Nothing is patched locally — the reload brings the view's new state. A
  // 409 plugin_hooks_changed reloads too, so the new commands are on screen.
  const allowHooks = async (p) => {
    setBusy('hooks:' + p.id);
    try {
      await api.allowPluginHooks(p.id, p.hooks?.digest || '');
      await pluginsLive.reload();
    } catch (e) {
      toast(errorText(e), 'error');
      if (e?.code === 'plugin_hooks_changed') await pluginsLive.reload();
    } finally { setBusy(''); }
  };

  const stopHooks = async (p) => {
    setBusy('hooks:' + p.id);
    try {
      await api.blockPluginHooks(p.id);
      await pluginsLive.reload();
    } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
  };

  const togglePlugin = async (p, on) => {
    if (!on) {
      setBusy('disable:' + p.id);
      try { await api.disablePlugin(p.id); await pluginsLive.reload(); } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
      return;
    }
    if (pluginNeedsDialog(p)) {
      setSetup({ plugin: p, label: displayName(p) });
      return;
    }
    enable(p);
  };

  // openSetup resolves a catalog entry to the dialog's target: an install
  // when the plugin is not installed, the plugin itself when it is.
  const openSetup = ({ market, entry }) => {
    const pid = entry.name + '@' + market.name;
    const p = byId.get(pid);
    if (entry.installed) {
      if (p) {
        setSetup({ plugin: p, label: p.title || entry.title || p.name });
      } else {
        api.plugin(pid).then((v) => setSetup({ plugin: v, label: v.title || entry.title || v.name }), (e) => toast(errorText(e), 'error'));
      }
      return;
    }
    setSetup({ install: {
      body: { marketplace: market.name, name: entry.name },
      label: entry.title || entry.name,
      long: entry.source?.kind === 'git' || entry.source?.kind === 'npm',
    } });
  };

  const updatePlugin = async (p) => {
    setBusy('update:' + p.id);
    try {
      const r = await api.updatePlugin(p.id);
      await pluginsLive.reload();
      toast(r.upToDate ? `${p.name} is up to date.` : `Updated to ${r.view.version}.`);
    } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
  };

  const saveConfig = async (p) => {
    const set = {}, unset = [];
    setRowErrors((m) => {
      if (!m[p.id]) return m;
      const next = { ...m };
      delete next[p.id];
      return next;
    });
    for (const row of arr(p.config)) {
      const key = p.id + '\0' + row.key;
      const v = drafts[key];
      if (v === undefined) continue;
      if (row.type === 'boolean') {
        const current = row.value || row.default || '';
        if (v !== current) set[row.key] = v;
      } else if (row.sensitive) {
        if (v !== '') set[row.key] = v;
      } else if (v !== (row.value || '')) set[row.key] = v;
    }
    if (!Object.keys(set).length && !unset.length) return;
    setBusy('config:' + p.id);
    try {
      await api.configurePlugin(p.id, { set, unset });
      await pluginsLive.reload();
      setDrafts((d) => {
        const next = { ...d };
        for (const row of arr(p.config)) delete next[p.id + '\0' + row.key];
        return next;
      });
      toast('Settings saved.');
    } catch (e) {
      // A refused program check gets the dialog's display — message, masked
      // output behind Details, focus back on the form; anything else toasts.
      if (e?.data?.output || e?.code === 'plugin_check_failed') {
        setRowErrors((m) => ({ ...m, [p.id]: { message: errorText(e), output: e?.data?.output || '' } }));
      } else {
        toast(errorText(e), 'error');
      }
    } finally { setBusy(''); }
  };

  const clearConfig = async (p, row) => {
    setBusy('config:' + p.id);
    try {
      await api.configurePlugin(p.id, { set: {}, unset: [row.key] });
      await pluginsLive.reload();
      setDrafts((d) => ({ ...d, [p.id + '\0' + row.key]: undefined }));
    } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
  };

  const uninstall = async (p, deleteData) => {
    setBusy('uninstall:' + p.id);
    try {
      await api.uninstallPlugin(p.id, !deleteData);
      setRemoveAsk(null);
      setRowErrors((m) => {
        if (!m[p.id]) return m;
        const next = { ...m };
        delete next[p.id];
        return next;
      });
      if (expanded === p.id) setExpanded('');
      await Promise.all([pluginsLive.reload(), marketsLive.reload()]);
    } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
  };

  // Browse on a suggested marketplace: add it, then open its list — nothing
  // is fetched before that click.
  const addSuggested = async (s) => {
    setSuggestBusy(s.name);
    try {
      const v = await api.addMarketplace({ kind: 'git', url: s.url });
      await marketsLive.reload();
      setOpenMarket(v.name);
    } catch (e) { toast(errorText(e), 'error'); } finally { setSuggestBusy(''); }
  };

  // The flat search list: installed plugins once, then every catalog entry
  // that is not installed, labelled by where it comes from.
  const results = useMemo(() => {
    if (!q) return [];
    const items = [];
    for (const p of plist) items.push({ kind: 'plugin', plugin: p, text: [p.title, p.name, p.description, p.marketplace].filter(Boolean).join(' ') });
    const pushEntries = (m) => {
      for (const e of arr(m?.entries)) {
        if (e.installed) continue;
        items.push({ kind: 'entry', market: m, entry: e, text: [e.title, e.name, e.description, e.category, e.publisher].filter(Boolean).join(' ') });
      }
    };
    pushEntries(recommended);
    for (const m of addedMarkets) pushEntries(m);
    return searchItems(items, q, { text: (r) => r.text });
  }, [q, pluginsLive.data, marketsLive.data]);
  const visibleResults = results.slice(0, shown);

  const pluginRow = (p, tag) => html`<${PluginRow} key=${p.id} p=${p} tag=${tag} expanded=${expanded === p.id}
    updateDisabled=${p.source?.kind === 'git' && !gitReady}
    runtime=${runtime} catalog=${catalog} drafts=${drafts} setDrafts=${setDrafts} busy=${busy} rowError=${rowErrors[p.id]}
    updateTo=${p.marketplace === REC_MARKET && recByName.get(p.name)?.updateAvailable ? recByName.get(p.name).version : ''}
    onExpand=${() => setExpanded(expanded === p.id ? '' : p.id)} onToggle=${togglePlugin} onUpdate=${updatePlugin}
    onSaveConfig=${saveConfig} onClearConfig=${clearConfig} onUninstall=${() => setRemoveAsk({ plugin: p, deleteData: false })}
    onManageAccounts=${() => setSetup({ plugin: p, label: displayName(p) })}
    onEnable=${enable} onProgram=${programAction} onAllowHooks=${allowHooks} onStopHooks=${stopHooks} />`;

  const resultRow = (r) => {
    if (r.kind === 'plugin') {
      return html`<div class=${cx(card, 'overflow-hidden')} key=${'p:' + r.plugin.id}>${pluginRow(r.plugin, 'Installed')}</div>`;
    }
    return html`<${EntryRow} key=${r.market.name + ':' + r.entry.name} entry=${r.entry}
      plugin=${null} origin=${r.market.builtin ? 'Recommended' : r.market.name}
      onOpen=${() => openSetup({ market: r.market, entry: r.entry })} onUpdate=${updatePlugin} busy=${busy} />`;
  };

  const installedSection = () => {
    if (pluginsLive.status === 'loading') return html`<${Section} title="Installed"><div class="flex flex-col gap-3">${[72, 72].map((h, i) => html`<div key=${i} class="skeleton rounded-xl" style=${`height:${h}px`}></div>`)}</div></${Section}>`;
    if (pluginsLive.status === 'error') return html`<${Section} title="Installed"><${ErrorBlock} title="Could not load plugins" message=${pluginsLive.error} onRetry=${pluginsLive.reload} /></${Section}>`;
    if (!plist.length) return null;
    return html`<${Section} title="Installed" action=${html`<span class="text-xs text-faint shrink-0">${enabledCount} enabled</span>`}>
      <div class=${cx(card, 'divide-y divide-line overflow-hidden')}>${plist.map((p) => pluginRow(p))}</div>
    </${Section}>`;
  };

  // Recommended lists only what is not installed — an installed plugin's
  // row in Installed carries its state, so nothing shows twice.
  const recommendedSection = () => {
    const open = recEntries.filter((e) => !e.installed);
    if (marketsLive.status === 'loading') return html`<${Section} title="Recommended"><div class="skeleton rounded-xl h-24"></div></${Section}>`;
    if (marketsLive.status === 'error' || !open.length) return null;
    return html`<${Section} title="Recommended"><div class="flex flex-col gap-2">${open.map((e) => html`<${EntryCard} key=${e.name} entry=${e}
      plugin=${null}
      onOpen=${() => openSetup({ market: recommended, entry: e })} onUpdate=${updatePlugin} busy=${busy} />`)}</div></${Section}>`;
  };

  return html`<div>
    <${Header} />
    ${!gitReady && gitOffer.status !== 'loading' && html`<div class="mb-4"><${GitInstallPrompt} live=${gitOffer} /></div>`}
    <div class="relative mb-4">
      <div class="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint"><${Icon} name="search" size=${15} /></div>
      <${TextInput} class="pl-8" type="search" aria-label="Search plugins" placeholder="Search plugins"
        value=${query} onInput=${(e) => { setQuery(e.target.value); setShown(50); }} />
    </div>
    ${q ? html`
      ${!results.length ? html`<div class=${cx(card, 'p-5')}>
        <p class="text-sm text-muted">Nothing matches “${q}”.</p>
        ${!!suggested.length && html`<div class="mt-3 flex flex-col gap-3">${suggested.map((s) => html`<div key=${s.name} class="flex flex-col items-start gap-1">
          <${Button} disabled=${!gitReady} onClick=${() => addSuggested(s)}>${`Search ${s.title || s.name}`}</${Button}>
          ${!!suggestedLine(s) && html`<span class="text-xs text-faint">${suggestedLine(s)}</span>`}
        </div>`)}</div>`}
      </div>` : html`
        <div class="mb-3 text-xs text-muted">${results.length} result${results.length === 1 ? '' : 's'}</div>
        <div class="flex flex-col gap-2">${visibleResults.map(resultRow)}</div>
        ${results.length > visibleResults.length && html`<div class="mt-3"><${Button} onClick=${() => setShown(shown + 50)}>Show ${Math.min(50, results.length - visibleResults.length)} more</${Button}></div>`}`}
    ` : html`
      <div class="flex flex-col gap-8">
        ${installedSection()}
        ${recommendedSection()}
        <${MorePlugins} st=${{ status: marketsLive.status, data: marketList, error: marketsLive.error }} suggested=${suggested} suggestBusy=${suggestBusy} onBrowseSuggested=${addSuggested}
          openMarket=${openMarket} setOpenMarket=${setOpenMarket} reload=${loadAll} findPlugin=${findPlugin}
          onOpen=${openSetup} onUpdate=${updatePlugin} busy=${busy} gitReady=${gitReady} />
        <${DirectInstall} gitReady=${gitReady} onInstall=${(inst) => setSetup({ install: inst })} />
      </div>
    `}
    ${setup && html`<${PluginSetup} target=${setup} onClose=${() => setSetup(null)} onChanged=${loadAll} />`}
    <${Dialog} open=${!!removeAsk} onClose=${() => setRemoveAsk(null)} title=${removeAsk ? `Uninstall ${removeAsk.plugin.name}?` : ''}
      footer=${html`<${Button} kind="ghost" onClick=${() => setRemoveAsk(null)}>Cancel</${Button}><${Button} kind="danger" busy=${busy === 'uninstall:' + removeAsk?.plugin.id} onClick=${() => uninstall(removeAsk.plugin, removeAsk.deleteData)}>Uninstall</${Button}>`}>
      ${removeAsk && html`<div class="flex flex-col gap-3"><p class="text-muted text-sm">Its files are removed. Its skills, commands, and MCP servers leave every thread.</p>
        <${Checkbox} checked=${removeAsk.deleteData} onChange=${(v) => setRemoveAsk({ ...removeAsk, deleteData: v })}>Also delete the data it saved</${Checkbox}></div>`}
    </${Dialog}>
  </div>`;
}

function PluginRow({ p, expanded, runtime, catalog, drafts, setDrafts, busy, rowError, tag, updateTo, updateDisabled, onExpand, onToggle, onUpdate, onSaveConfig, onClearConfig, onUninstall, onManageAccounts, onEnable, onProgram, onAllowHooks, onStopHooks }) {
  const skills = arr(p.components?.skills), commands = arr(p.components?.commands), mcps = arr(p.components?.mcpServers);
  const chips = [[skills.length, 'skill', 'skills'], [commands.length, 'command', 'commands'], [mcps.length, 'MCP server', 'MCP servers']].filter(([n]) => n);
  const htag = hookTag(p);
  const direct = p.marketplace === 'direct';
  const recommended = p.marketplace === REC_MARKET;
  const name = displayName(p) || p.name;
  const origin = direct ? originText(p.source) : '';
  const missing = arr(p.components?.missing);
  const missingText = missing.length ? `Missing from this package: ${missing.join(', ')}.` + (direct ? ' The published package may include them — install it from its marketplace if one exists.' : '') : '';
  return html`<div class="px-4 py-3">
    <div class="flex flex-wrap items-start gap-3">
      <button type="button" class="flex-1 min-w-0 text-left" onClick=${onExpand}>
        <div class="flex flex-wrap items-center gap-x-2 gap-y-1 min-w-0">
          <span class="font-medium text-sm">${name}</span>${tag && html`<span class="text-2xs px-1.5 py-0.5 rounded bg-raised text-faint">${tag}</span>`}${recommended ? html`<span class="text-2xs px-1.5 py-0.5 rounded bg-raised text-muted">Recommended</span>` : !direct && html`<span class="text-xs text-faint">@${p.marketplace}</span>`}
          ${!recommended && html`<span class="text-2xs px-1.5 py-0.5 rounded bg-raised text-muted">${FORMAT[p.format] || p.format}</span>`}
          <span class="text-xs text-faint font-mono">${p.version}</span>
        </div>
        ${origin && html`<div class="text-xs text-faint truncate mt-0.5" title=${origin}>${origin}</div>`}
        ${p.description && html`<div class="text-xs text-muted truncate mt-1">${p.description}</div>`}
        ${(!!chips.length || htag) && html`<div class="flex flex-wrap gap-1.5 mt-2">${chips.map(([n, one, many]) => html`<span key=${many} class="text-2xs px-1.5 py-0.5 rounded bg-raised text-muted">${n} ${n === 1 ? one : many}</span>`)}${htag && html`<span class=${cx('text-2xs px-1.5 py-0.5 rounded', htag.cls)} title=${htag.title}>${htag.text}</span>`}</div>`}
      </button>
      <div class="ml-auto flex items-center gap-2 shrink-0">${updateTo && html`<${Button} disabled=${updateDisabled} busy=${busy === 'update:' + p.id} onClick=${() => onUpdate(p)}>${busy === 'update:' + p.id ? 'Updating…' : 'Update to ' + updateTo}</${Button}>`}${busy === 'enable:' + p.id || busy === 'disable:' + p.id ? html`<${Spinner} size=${14} />` : !p.enabled && !p.problem && pluginConfigMissing(p) ? html`<${Button} kind="primary" onClick=${() => onToggle(p, true)}>Finish setup</${Button}>` : html`<${Toggle} label=${'Enable ' + name} checked=${p.enabled} disabled=${!!p.problem} onChange=${(on) => onToggle(p, on)} />`}</div>
    </div>
    ${p.problem && html`<div class="mt-2 text-xs text-warn flex gap-1.5"><${Icon} name="alert" size=${14} class="mt-px" /><span>${p.problem}</span></div>`}
    ${missingText && html`<div class="mt-2 text-xs text-warn flex gap-1.5"><${Icon} name="alert" size=${14} class="mt-px" /><span>${missingText}</span></div>`}
    ${expanded && html`<${Details} p=${p} runtime=${runtime} catalog=${catalog} drafts=${drafts} setDrafts=${setDrafts} busy=${busy} rowError=${rowError} updateDisabled=${updateDisabled}
      onUpdate=${onUpdate} onSaveConfig=${onSaveConfig} onClearConfig=${onClearConfig} onUninstall=${onUninstall} onManageAccounts=${onManageAccounts} onEnable=${onEnable} onProgram=${onProgram} onAllowHooks=${onAllowHooks} onStopHooks=${onStopHooks} />`}
  </div>`;
}

// ProgramLine is the installed row's expanded program status: the pinned
// name and version with its state word, and Download/Try again while the
// program is not on disk. The dialog's ProgramStatus owns the in-flight
// wording; this row only needs the verdict and the way to ask again.
function ProgramLine({ program, busy, onRetry }) {
  const name = program.title || program.name || 'program';
  const meta = `${name} ${program.version}`;
  if (program.state === 'ready') {
    return html`<div class="text-sm text-muted">${meta} · ready</div>`;
  }
  if (program.state === 'installing') {
    return html`<div class="text-sm text-muted flex items-center gap-2"><${Spinner} size=${14} />${meta} · downloading…</div>`;
  }
  if (program.state === 'unsupported') {
    return html`<div class="text-sm text-faint">${meta} · no build for this system</div>`;
  }
  return html`<div class="text-sm text-muted flex flex-wrap items-center gap-x-2 gap-y-1">
    <span>${meta} · ${programStateLine(program)}</span>
    ${program.error && html`<span class="text-xs text-bad break-words">${program.error}</span>`}
    <${Button} busy=${busy === 'program'} onClick=${onRetry}>${program.error ? 'Try again' : 'Download'}</${Button}>
  </div>`;
}

function Details({ p, runtime, catalog, drafts, setDrafts, busy, rowError, updateDisabled, onUpdate, onSaveConfig, onClearConfig, onUninstall, onManageAccounts, onEnable, onProgram, onAllowHooks, onStopHooks }) {
  const prefix = p.name + ':';
  const rows = arr(catalog).filter((r) => r.source === 'plugin' && r.name.startsWith(prefix));
  const names = rows.length ? rows : arr(p.components?.skills).concat(arr(p.components?.commands)).map((path) => ({ name: prefix + base(path), command: arr(p.components?.commands).includes(path) }));
  const skillNames = names.filter((r) => !r.command).map((r) => r.name);
  const commandNames = names.filter((r) => r.command).map((r) => r.name);
  const mcps = arr(p.components?.mcpServers);
  const configRef = useRef(null);
  // A refused settings check returns focus to the first config input, the
  // same recovery the setup dialog gives.
  useEffect(() => {
    if (rowError) configRef.current?.querySelector('input')?.focus();
  }, [rowError]);
  const unused = [];
  if (count(p.components?.agents)) unused.push('agents');
  unused.push(...arr(p.components?.unsupported));
  return html`<div class="mt-3 pt-3 border-t border-line flex flex-col gap-4">
    <${NameList} title="Skills" names=${skillNames} />
    <${NameList} title="Commands" names=${commandNames} />
    ${!!mcps.length && html`<div><div class="text-xs text-faint mb-1.5">MCP servers</div><div class="flex flex-col gap-1.5">${mcps.map((s) => {
      const r = runtime[s.runtimeName];
      return html`<div key=${s.name} class="text-sm flex flex-wrap items-center gap-x-2 gap-y-1"><span class="font-mono text-xs">${s.name}</span><${ServerStatus} enabled=${p.enabled} state=${r} onRetry=${() => onEnable(p)} /></div>`;
    })}</div></div>`}
    <${HookSection} p=${p} busy=${busy} onAllowHooks=${onAllowHooks} onStopHooks=${onStopHooks} />
    ${!!unused.length && html`<div class="text-xs text-faint" title="NusaShell reads these but does not run them yet.">Not used yet: ${unused.join(', ')}</div>`}
    ${p.program && html`<div><div class="text-xs text-faint mb-1.5">Program</div><${ProgramLine} program=${p.program} busy=${'program:' + p.id} onRetry=${() => onProgram(p)} /></div>`}
    ${!p.accountScoped && !!arr(p.config).length && html`<div><div class="text-xs text-faint mb-2">Config</div><div ref=${configRef} class="grid gap-3 sm:grid-cols-2">${arr(p.config).map((row) => html`<${ConfigField} key=${row.key} p=${p} row=${row} drafts=${drafts} setDrafts=${setDrafts} onClear=${onClearConfig} />`)}</div>
      ${rowError && html`<div class="mt-3 rounded-lg border border-bad/30 bg-bad/10 p-3">
        <p class="text-xs text-bad">${rowError.message}</p>
        ${rowError.output && html`<details class="mt-2 text-xs"><summary class="cursor-pointer text-muted select-none">Details</summary><pre class="mt-1 text-faint whitespace-pre-wrap break-words">${rowError.output}</pre></details>`}
      </div>`}
      <div class="mt-3"><${Button} kind="primary" busy=${busy === 'config:' + p.id} onClick=${() => onSaveConfig(p)}>Save settings</${Button}></div></div>`}
    <div class="flex flex-wrap gap-2">${p.accountScoped && html`<${Button} onClick=${() => onManageAccounts(p)}>Manage accounts</${Button}>`}<${Button} disabled=${updateDisabled} busy=${busy === 'update:' + p.id} onClick=${() => onUpdate(p)}>${busy === 'update:' + p.id ? 'Updating…' : 'Update'}</${Button}><${Button} kind="danger" onClick=${onUninstall}>Uninstall</${Button}></div>
  </div>`;
}


// HookSection is the plugin's hooks in Details (ADR-0023 §9): what the
// package wants to run, the commands, and the owner's one answer for all of
// them. Which buttons show follows the server's state word — off (allow),
// changed (read again, then allow), allowed (stop) — and a plugin with a
// hydration problem offers none. The last run shows only once the hooks are
// allowed; before that the row would claim a hook did not run though it may
// not run at all.
function HookSection({ p, busy, onAllowHooks, onStopHooks }) {
  const hooks = p.hooks;
  if (!hooks) return null;
  const items = arr(hooks.items);
  const ignored = arr(hooks.ignored);
  const state = hooks.state;
  const allowed = state === 'allowed';
  const working = busy === 'hooks:' + p.id;
  return html`<div>
    <div class="text-xs text-faint mb-1.5">Hooks</div>
    ${items.length > 0 ? html`<div class="flex flex-col gap-2">
      ${state === 'changed' && html`<p class="text-xs text-warn">The plugin's files changed since you allowed its hooks, so they are off. Read the commands again.</p>`}
      ${(state === 'off' || state === 'changed') && html`<p class="text-xs text-muted">${PLUGIN_HOOKS}</p>`}
      ${allowed && html`<p class="text-xs text-muted">Allowed. They run while the plugin is on.</p>`}
      <${Card}>
        ${items.map((h, i) => html`<div key=${i} data-hook-row class="px-4 py-3">
          <${HookText} hook=${h} event=${h.event} showLast=${allowed} />
        </div>`)}
      </${Card}>
      ${!p.problem && html`<div class="flex flex-wrap gap-2">
        ${allowed
          ? html`<${Button} busy=${working} onClick=${() => onStopHooks(p)}>Stop hooks</${Button}>`
          : html`<${Button} kind="primary" busy=${working} onClick=${() => onAllowHooks(p)}>Allow hooks</${Button}>`}
      </div>`}
    </div>` : html`
      ${hooks.problem && html`<p class="text-xs text-muted">${hooks.problem}</p>`}
    `}
    ${ignored.length > 0 && html`<details class="mt-3 text-xs">
      <summary class="cursor-pointer text-muted select-none">Not used (${ignored.length})</summary>
      <div class="mt-1.5"><${HookIgnoredList} items=${ignored} /></div>
    </details>`}
  </div>`;
}

function ServerStatus({ enabled, state: r, onRetry }) {
  const [late, setLate] = useState(false);
  useEffect(() => {
    setLate(false);
    if (!enabled || (r && !r.starting)) return;
    const timer = setTimeout(() => setLate(true), 60_000);
    return () => clearTimeout(timer);
  }, [enabled, !r || !!r.starting]);
  if (!enabled) return html`<span class="text-xs text-faint">Off</span>`;
  if (r?.connected) return html`<span class="text-xs text-ok flex items-center gap-1"><span class="size-1.5 rounded-full bg-ok"></span>Connected · ${r.tools} tools</span>`;
  if (r?.error) return html`<span class="text-xs text-bad flex items-center gap-1.5"><span class="size-1.5 rounded-full bg-bad"></span>${connectShort(r.errorKind)}</span>
    <details class="text-xs"><summary class="cursor-pointer text-muted select-none">Details</summary><span class="text-faint break-all">${r.error}</span></details>
    <${Button} onClick=${onRetry}>Retry</${Button}>`;
  if (r && !r.starting) return html`<span class="text-xs text-faint">Not connected. It reconnects the next time a thread uses it.</span>`;
  return html`<span class="text-xs text-faint">${late ? "Not started — check the server's command" : 'Starting…'}</span>`;
}

function NameList({ title, names }) {
  if (!names.length) return null;
  return html`<div><div class="text-xs text-faint mb-1.5">${title}</div><div class="flex flex-wrap gap-1.5">${names.map((n) => html`<code key=${n} class="text-xs bg-raised rounded px-1.5 py-0.5">${n}</code>`)}</div></div>`;
}

// EntryActions is the one action column every catalog entry shares — the
// recommended card, the flat search rows, and a marketplace's browse list
// all render the same server-driven states.
function EntryActions({ entry, plugin, onOpen, onUpdate, busy }) {
  const missing = arr(entry.missing);
  let action = null;
  if (!entry.installed) {
    if (entry.installable) {
      action = missing.length
        ? html`<${Button} kind="primary" disabled>Install</${Button}>`
        : html`<${Button} kind="primary" onClick=${onOpen}>Install</${Button}>`;
    }
  } else if (!entry.enabled) {
    action = plugin && pluginConfigMissing(plugin)
      ? html`<${Button} kind="primary" onClick=${onOpen}>Finish setup</${Button}>`
      : html`<${Button} kind="primary" onClick=${onOpen}>Turn on</${Button}>`;
  } else {
    action = html`<span class="text-2xs px-1.5 py-0.5 rounded bg-ok/10 text-ok self-start sm:self-end">On</span>`;
  }
  return html`<div class="flex flex-col gap-2 items-stretch sm:items-end shrink-0">
    ${action}
    ${entry.updateAvailable && plugin && html`<${Button} disabled=${missing.some((m) => m.name === 'git')} busy=${busy === 'update:' + plugin.id} onClick=${() => onUpdate(plugin)}>Update to ${entry.version}</${Button}>`}
  </div>`;
}

// EntryCard is the recommended catalog's rich row: title, publisher, the
// needs line with its hints behind a disclosure, and the About link.
function EntryCard({ entry, plugin, onOpen, onUpdate, busy }) {
  const title = entry.title || entry.name;
  const needs = arr(entry.needs);
  const missing = arr(entry.missing);
  const hintList = [...new Set([...needs.map((n) => n.hint), ...missing.map((m) => m.hint)].filter(Boolean))];
  const others = [...new Set(arr(entry.otherInstalls).map((id) => id.slice(id.indexOf('@') + 1)))];
  return html`<div class=${cx(card, 'p-4')}>
    <div class="flex flex-col sm:flex-row gap-3 items-start">
      <div class="flex-1 min-w-0">
        <div class="flex flex-wrap items-center gap-x-2 gap-y-1 min-w-0">
          <span class="font-medium text-base">${title}</span>
          ${entry.publisher && html`<span class="text-xs text-faint">by ${entry.publisher}</span>`}
        </div>
        ${entry.description && html`<p class="text-sm text-muted mt-1">${entry.description}</p>`}
        ${needs.length > 0 && html`<div class="text-xs text-muted mt-2">Needs: ${needs.map((n) => n.name || n.command || n.kind).join(' · ')}</div>`}
        ${entry.program && html`<div class="text-xs text-faint mt-1">${programDownloadLine(entry.program)}</div>`}
        ${!!hintList.length && html`<div class="mt-1.5">
          <${Disclosure} label="How to get these">
            <ul class="mt-1.5 flex flex-col gap-1 text-xs text-muted pl-5 list-disc">${hintList.map((h) => html`<li key=${h}>${h}</li>`)}</ul>
          </${Disclosure}>
        </div>`}
        <div class="flex flex-wrap items-center gap-x-3 gap-y-1 mt-2">
          ${entry.homepage && html`<${ExternalLink} href=${entry.homepage} rel="noreferrer" class="text-xs text-accent hover:underline">About</${ExternalLink}>`}
          ${!!others.length && html`<span class="text-2xs text-faint">Also installed from ${others.join(', ')}.</span>`}
        </div>
        ${!entry.installable && entry.reason && html`<p class="mt-2 text-xs text-faint">${entry.reason}</p>`}
        ${missing.map((m) => html`<p key=${m.name} class="mt-2 text-xs text-warn flex gap-1.5"><${Icon} name="alert" size=${14} class="mt-px shrink-0" /><span>${m.hint || m.name}</span></p>`)}
      </div>
      <div class="w-full sm:w-auto"><${EntryActions} entry=${entry} plugin=${plugin} onOpen=${onOpen} onUpdate=${onUpdate} busy=${busy} /></div>
    </div>
  </div>`;
}

// EntryRow is the compact catalog row the flat search results and a
// marketplace's browse list share; origin names where it comes from.
function EntryRow({ entry, plugin, origin, onOpen, onUpdate, busy }) {
  const title = entry.title || entry.name;
  const missing = arr(entry.missing);
  return html`<div class=${cx(card, 'p-3 flex flex-col sm:flex-row gap-3 items-start')}>
    <div class="flex-1 min-w-0">
      <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span class="font-medium text-sm">${title}</span>
        ${entry.publisher && html`<span class="text-2xs text-faint">by ${entry.publisher}</span>`}
        ${entry.category && html`<span class="text-2xs px-1.5 py-0.5 rounded bg-raised text-muted">${entry.category}</span>`}
        ${entry.version && html`<span class="text-xs text-faint font-mono">${entry.version}</span>`}
        <span class="text-2xs px-1.5 py-0.5 rounded bg-raised text-faint">${origin}</span>
      </div>
      ${entry.description && html`<p class="text-xs text-muted mt-1 line-clamp-2">${entry.description}</p>`}
      ${!entry.installable && entry.reason && html`<p class="text-xs text-faint mt-1">${entry.reason}</p>`}
      ${missing.map((m) => html`<p key=${m.name} class="mt-1 text-xs text-warn flex gap-1.5"><${Icon} name="alert" size=${14} class="mt-px shrink-0" /><span>${m.hint || m.name}</span></p>`)}
    </div>
    <${EntryActions} entry=${entry} plugin=${plugin} onOpen=${onOpen} onUpdate=${onUpdate} busy=${busy} />
  </div>`;
}

function MorePlugins({ st, suggested, suggestBusy, onBrowseSuggested, openMarket, setOpenMarket, reload, findPlugin, onOpen, onUpdate, busy, gitReady }) {
  const [localBusy, setLocalBusy] = useState('');
  const [url, setUrl] = useState('');
  // The built-in recommended catalog is not an added marketplace: it never
  // gets Refresh/Remove rows here.
  const markets = (st.data || []).filter((m) => !m.builtin);
  const refresh = async (m) => {
    setLocalBusy('refresh:' + m.name);
    try { await api.refreshMarketplace(m.name); reload(); } catch (e) { toast(errorText(e), 'error'); } finally { setLocalBusy(''); }
  };
  const remove = async (m) => {
    setLocalBusy('remove:' + m.name);
    try { await api.removeMarketplace(m.name); reload(); } catch (e) { toast(errorText(e), 'error'); } finally { setLocalBusy(''); }
  };
  const add = async () => {
    const v = url.trim();
    if (!v || (!gitReady && !isFolder(v))) return;
    setLocalBusy('add');
    const source = isFolder(v) ? { kind: 'path', path: v } : { kind: 'git', url: v };
    try { await api.addMarketplace(source); setUrl(''); reload(); } catch (e) { toast(errorText(e), 'error'); } finally { setLocalBusy(''); }
  };
  return html`<${Section} title="More plugins">
    ${st.status === 'loading' ? html`<div class="skeleton rounded-xl h-24"></div>` : st.status === 'error' ? html`<${ErrorBlock} title="Could not load marketplaces" message=${st.error} onRetry=${reload} />` : html`
      <div class=${cx(card, 'divide-y divide-line overflow-hidden')}>
        ${suggested.map((s) => html`<div key=${'s:' + s.name} class="px-4 py-3 flex flex-wrap items-start gap-3">
          <div class="flex-1 min-w-0">
            <div class="font-medium text-sm">${s.title || s.name}</div>
            ${s.description && html`<div class="text-xs text-muted mt-0.5">${s.description}</div>`}
            ${!!suggestedFacts(s) && html`<div class="text-xs text-faint mt-1">${suggestedFacts(s)}</div>`}
          </div>
          <${Button} disabled=${!gitReady} busy=${suggestBusy === s.name} onClick=${() => onBrowseSuggested(s)}>${suggestBusy === s.name ? 'Downloading…' : 'Browse'}</${Button}>
        </div>`)}
        ${markets.map((m) => html`<div key=${m.name} class="px-4 py-3">
          <div class="flex flex-wrap items-start gap-3">
            <button type="button" class="flex-1 min-w-0 text-left" onClick=${() => setOpenMarket(openMarket === m.name ? '' : m.name)}>
              <div class="font-medium text-sm">${m.name}</div>
              <div class="text-xs text-faint truncate mt-0.5">${sourceText(m.source)}</div>
              <div class="text-xs text-muted mt-1">${arr(m.entries).length} plugins${m.updatedAt ? ` · updated ${relTime(m.updatedAt)}` : ''}</div>
              ${m.problem && html`<div class="mt-2 text-xs text-warn flex gap-1.5"><${Icon} name="alert" size=${14} class="mt-px" />${m.problem}</div>`}
            </button>
            <div class="flex gap-2 ml-auto"><${Button} disabled=${m.source?.kind === 'git' && !gitReady} busy=${localBusy === 'refresh:' + m.name} onClick=${() => refresh(m)}>Refresh</${Button}><${Button} kind="danger" busy=${localBusy === 'remove:' + m.name} onClick=${() => remove(m)}>Remove</${Button}></div>
          </div>
          ${openMarket === m.name && html`<${Browse} m=${m} findPlugin=${findPlugin} onOpen=${onOpen} onUpdate=${onUpdate} busy=${busy} />`}
        </div>`)}
        ${!suggested.length && !markets.length && html`<div class="px-4 py-5 text-sm text-muted">No marketplaces yet.</div>`}
        <div class="px-4 py-3">
          <${Disclosure} label="Add another marketplace">
            <div class="flex flex-col sm:flex-row gap-2 mt-2">
              <${TextInput} placeholder=${gitReady ? 'Marketplace Git URL or folder' : 'Marketplace folder path'} value=${url} onInput=${(e) => setUrl(e.target.value)} />
              <${Button} disabled=${!url.trim() || (!gitReady && !isFolder(url.trim()))} busy=${localBusy === 'add'} onClick=${add}>Add</${Button}>
              ${localBusy === 'add' && html`<p class="text-xs text-muted sm:basis-full">${LONG_COPY}</p>`}
            </div>
          </${Disclosure}>
        </div>
      </div>`}
  </${Section}>`;
}

function Browse({ m, findPlugin, onOpen, onUpdate, busy }) {
  const [q, setQ] = useState(''), [shown, setShown] = useState(50);
  const needle = q.trim().toLowerCase();
  const entries = arr(m.entries).slice().sort((a, b) => a.name.localeCompare(b.name))
    .filter((e) => !needle || [e.name, e.title, e.description, e.category, e.publisher].filter(Boolean).join(' ').toLowerCase().includes(needle));
  const visible = entries.slice(0, shown);
  return html`<div class="mt-3 pt-3 border-t border-line">
    <${TextInput} class="mb-3" placeholder=${`Search ${arr(m.entries).length} plugins`} value=${q} onInput=${(e) => { setQ(e.target.value); setShown(50); }} />
    <div class="flex flex-col gap-2">${visible.map((e) => html`<${EntryRow} key=${e.name} entry=${e}
      plugin=${e.installed ? findPlugin(m.name, e.name) : null} origin=${m.name}
      onOpen=${() => onOpen({ market: m, entry: e })} onUpdate=${onUpdate} busy=${busy} />`)}</div>
    ${entries.length > visible.length && html`<div class="mt-2"><${Button} onClick=${() => setShown(shown + 50)}>Show ${Math.min(50, entries.length - visible.length)} more</${Button}></div>`}
    ${!entries.length && html`<p class="text-xs text-faint">No plugins match.</p>`}
  </div>`;
}

function DirectInstall({ onInstall, gitReady }) {
  const [value, setValue] = useState(''), [ref, setRef] = useState(''), [subfolder, setSubfolder] = useState('');
  const typed = value.trim();
  const folder = isFolder(typed);
  const disabled = !typed || (!gitReady && !folder);
  const install = () => {
    if (disabled) return;
    const source = folder ? { kind: 'path', path: typed }
      : { kind: 'git', url: typed, ...(ref.trim() && { ref: ref.trim() }), ...(subfolder.trim() && { subdir: subfolder.trim() }) };
    onInstall({ body: { source }, source, long: source.kind === 'git' });
  };
  return html`<${Section} title="Install from a link or folder"><div class=${card}>
    <div class="px-4 py-3">
      <${Disclosure} label=${gitReady ? 'Paste a Git URL or folder path' : 'Paste a folder path'}>
        <div class="mt-3">
          <div class="flex flex-col sm:flex-row gap-2"><${TextInput} placeholder=${gitReady ? 'Git URL or folder path' : 'Folder path'} value=${value} onInput=${(e) => setValue(e.target.value)} /><${Button} kind="primary" disabled=${disabled} onClick=${install}>Install</${Button}></div>
          ${gitReady && html`<${Disclosure} label="Options" class="mt-2">
            <div class="grid sm:grid-cols-2 gap-2 mt-2"><${TextInput} placeholder="Ref" value=${ref} onInput=${(e) => setRef(e.target.value)} /><${TextInput} placeholder="Subfolder" value=${subfolder} onInput=${(e) => setSubfolder(e.target.value)} /></div>
          </${Disclosure}>`}
        </div>
      </${Disclosure}>
    </div>
  </div></${Section}>`;
}
