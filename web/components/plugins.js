// Packages made for Claude Code, Codex, and Cursor: installed plugins,
// package-specific settings, direct installs, and marketplace browsing.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { toast } from '../lib/store.js';
import { Icon } from './icons.js';
import { cx, Button, Checkbox, Dialog, ErrorBlock, Spinner, Toggle } from './ui.js';

const inputCls = 'h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full disabled:opacity-60';
const card = 'rounded-xl border border-line bg-panel';
const LONG_COPY = 'Downloading… this can take a minute.';
const FORMAT = { claude: 'Claude Code', codex: 'Codex', cursor: 'Cursor', 'agent-plugins': 'Agent Plugins', bare: 'Plain' };
const arr = (x) => Array.isArray(x) ? x : [];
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

function Section({ title, desc, children, aside }) {
  return html`<section class="mb-7">
    <div class="flex items-end justify-between gap-3 mb-2.5">
      <div class="min-w-0"><h3 class="text-[14px] font-semibold">${title}</h3>${desc && html`<p class="text-xs text-muted mt-0.5">${desc}</p>`}</div>${aside}
    </div>${children}
  </section>`;
}

function Header() {
  return html`<div class="mb-4"><h2 class="text-[17px] font-semibold">Plugins</h2>
    <p class="text-muted text-[13px] mt-0.5">Packages made for Claude Code, Codex, and Cursor. Their skills and commands join the / menu, and their MCP servers join every thread's tools.</p></div>`;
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
  const [plugins, setPlugins] = useState({ status: 'loading' });
  const [markets, setMarkets] = useState({ status: 'loading' });
  const [expanded, setExpanded] = useState('');
  const [runtime, setRuntime] = useState({});
  const [catalog, setCatalog] = useState(null);
  const [drafts, setDrafts] = useState({});
  const [busy, setBusy] = useState('');
  const [installBusy, setInstallBusy] = useState(false);
  const [enableAsk, setEnableAsk] = useState(null);
  const [removeAsk, setRemoveAsk] = useState(null);
  const configRefs = useRef({});

  const loadPlugins = () => {
    api.plugins().then((d) => setPlugins({ status: 'ready', data: arr(d.data) }), (e) => setPlugins({ status: 'error', error: errorText(e) }));
  };
  const loadMarkets = () => {
    api.marketplaces().then((d) => setMarkets({ status: 'ready', data: arr(d.data) }), (e) => setMarkets({ status: 'error', error: errorText(e) }));
  };
  const loadAll = () => { loadPlugins(); loadMarkets(); };
  useEffect(loadAll, []);
  useEffect(() => { api.skills({ group: 'plugin', limit: 200 }).then((d) => setCatalog(arr(d.data)), () => setCatalog([])); }, []);

  const plist = plugins.data || [];
  const enabledCount = plist.filter((p) => p.enabled).length;
  const expandedPlugin = plist.find((p) => p.id === expanded);
  const waitingRuntime = expandedPlugin?.enabled && arr(expandedPlugin.components?.mcpServers).some((s) => !runtime[s.runtimeName]);

  useEffect(() => {
    let stop = false, timer;
    const read = () => api.mcpRuntime().then((d) => { if (!stop) setRuntime(d.data || {}); }, () => {});
    read();
    if (waitingRuntime) {
      const started = Date.now();
      const tick = () => {
        if (Date.now() - started > 60_000) return;
        read();
        timer = setTimeout(tick, 3000);
      };
      timer = setTimeout(tick, 3000);
    }
    return () => { stop = true; clearTimeout(timer); };
  }, [expanded, waitingRuntime, plist.map((p) => p.id + p.enabled).join('|')]);

  const refreshPlugin = async (pid) => {
    const one = await api.plugin(pid);
    setPlugins((st) => ({ ...st, data: (st.data || []).map((p) => p.id === pid ? one : p) }));
    return one;
  };

  const enable = async (p) => {
    setBusy('enable:' + p.id);
    try {
      await api.enablePlugin(p.id);
      await refreshPlugin(p.id);
      toast(`${p.name} is enabled.`);
    } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); setEnableAsk(null); }
  };

  const togglePlugin = async (p, on) => {
    if (!on) {
      setBusy('disable:' + p.id);
      try { await api.disablePlugin(p.id); await refreshPlugin(p.id); } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
      return;
    }
    if (arr(p.config).some((r) => r.missing)) {
      setExpanded(p.id);
      setTimeout(() => configRefs.current[p.id]?.scrollIntoView({ block: 'start', behavior: 'smooth' }), 30);
      toast('Fill in the required settings first.', 'error');
      return;
    }
    const stdio = arr(p.components?.mcpServers).filter((s) => s.type === 'stdio' && s.command);
    if (stdio.length) setEnableAsk({ plugin: p, servers: stdio });
    else enable(p);
  };

  const updatePlugin = async (p) => {
    setBusy('update:' + p.id);
    try {
      const r = await api.updatePlugin(p.id);
      setPlugins((st) => ({ ...st, data: (st.data || []).map((x) => x.id === p.id ? r.view : x) }));
      toast(r.upToDate ? `${p.name} is up to date.` : `Updated to ${r.view.version}.`);
    } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
  };

  const saveConfig = async (p) => {
    const set = {}, unset = [];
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
      const one = await api.configurePlugin(p.id, { set, unset });
      setPlugins((st) => ({ ...st, data: (st.data || []).map((x) => x.id === p.id ? one : x) }));
      setDrafts((d) => {
        const next = { ...d };
        for (const row of arr(p.config)) delete next[p.id + '\0' + row.key];
        return next;
      });
      toast('Settings saved.');
    } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
  };

  const clearConfig = async (p, row) => {
    setBusy('config:' + p.id);
    try {
      const one = await api.configurePlugin(p.id, { set: {}, unset: [row.key] });
      setPlugins((st) => ({ ...st, data: (st.data || []).map((x) => x.id === p.id ? one : x) }));
      setDrafts((d) => ({ ...d, [p.id + '\0' + row.key]: undefined }));
      toast('Settings saved.');
    } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
  };

  const uninstall = async (p, deleteData) => {
    setBusy('uninstall:' + p.id);
    try {
      await api.uninstallPlugin(p.id, !deleteData);
      setRemoveAsk(null);
      if (expanded === p.id) setExpanded('');
      await Promise.all([api.plugins().then((d) => setPlugins({ status: 'ready', data: arr(d.data) })), api.marketplaces().then((d) => setMarkets({ status: 'ready', data: arr(d.data) }))]);
      toast(`Uninstalled ${p.name}.`);
    } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
  };

  if (plugins.status === 'loading') return html`<div><${Header} /><div class="flex flex-col gap-3">${[72, 72, 72].map((h, i) => html`<div key=${i} class="skeleton rounded-xl" style=${`height:${h}px`}></div>`)}</div></div>`;
  if (plugins.status === 'error') return html`<div><${Header} /><${ErrorBlock} title="Could not load plugins" message=${plugins.error} onRetry=${loadPlugins} /></div>`;

  return html`<div>
    <${Header} />
    <${Section} title="Installed" aside=${html`<span class="text-xs text-faint shrink-0">${enabledCount} enabled</span>`}>
      ${!plist.length ? html`<div class=${cx(card, 'p-5 text-[13px] text-muted')}>No plugins installed yet. Add a marketplace below, or install one from a Git URL or a folder.</div>` : html`
        <div class=${cx(card, 'divide-y divide-line overflow-hidden')}>${plist.map((p) => html`<${PluginRow} key=${p.id} p=${p} expanded=${expanded === p.id}
          runtime=${runtime} catalog=${catalog} drafts=${drafts} setDrafts=${setDrafts} busy=${busy}
          onExpand=${() => setExpanded(expanded === p.id ? '' : p.id)} onToggle=${togglePlugin} onUpdate=${updatePlugin}
          onSaveConfig=${saveConfig} onClearConfig=${clearConfig} onUninstall=${() => setRemoveAsk({ plugin: p, deleteData: false })}
          configRef=${(el) => { configRefs.current[p.id] = el; }} />`)}
        </div>`}
    </${Section}>
    <${DirectInstall} busy=${installBusy} setBusy=${setInstallBusy} onDone=${async (p) => { await loadAll(); setExpanded(p.id); }} onMarketAdded=${loadAll} />
    <${Marketplaces} st=${markets} retry=${loadMarkets} reload=${loadAll} />
    <${Dialog} open=${!!enableAsk} onClose=${() => setEnableAsk(null)} title=${enableAsk ? `Enable ${enableAsk.plugin.name}?` : ''}
      footer=${html`<${Button} kind="ghost" onClick=${() => setEnableAsk(null)}>Cancel</${Button}><${Button} kind="primary" busy=${busy === 'enable:' + enableAsk?.plugin.id} onClick=${() => enable(enableAsk.plugin)}>Enable</${Button}>`}>
      ${enableAsk && html`<div><p class="text-muted text-[13px]">This plugin starts these programs on this computer, with your account's permissions:</p>
        <div class="mt-3 rounded-lg bg-raised border border-line p-3 font-mono text-xs flex flex-col gap-1.5">${enableAsk.servers.map((s) => html`<div key=${s.name} class="break-all">${s.command} ${arr(s.args).join(' ')}</div>`)}</div></div>`}
    </${Dialog}>
    <${Dialog} open=${!!removeAsk} onClose=${() => setRemoveAsk(null)} title=${removeAsk ? `Uninstall ${removeAsk.plugin.name}?` : ''}
      footer=${html`<${Button} kind="ghost" onClick=${() => setRemoveAsk(null)}>Cancel</${Button}><${Button} kind="danger" busy=${busy === 'uninstall:' + removeAsk?.plugin.id} onClick=${() => uninstall(removeAsk.plugin, removeAsk.deleteData)}>Uninstall</${Button}>`}>
      ${removeAsk && html`<div class="flex flex-col gap-3"><p class="text-muted text-[13px]">Its files are removed. Its skills, commands, and MCP servers leave every thread.</p>
        <${Checkbox} checked=${removeAsk.deleteData} onChange=${(v) => setRemoveAsk({ ...removeAsk, deleteData: v })}>Also delete the data it saved</${Checkbox}></div>`}
    </${Dialog}>
  </div>`;
}

function PluginRow({ p, expanded, runtime, catalog, drafts, setDrafts, busy, onExpand, onToggle, onUpdate, onSaveConfig, onClearConfig, onUninstall, configRef }) {
  const skills = arr(p.components?.skills), commands = arr(p.components?.commands), mcps = arr(p.components?.mcpServers);
  const chips = [[skills.length, 'skill', 'skills'], [commands.length, 'command', 'commands'], [mcps.length, 'MCP server', 'MCP servers']].filter(([n]) => n);
  const direct = p.marketplace === 'direct';
  const origin = direct ? originText(p.source) : '';
  const missing = arr(p.components?.missing);
  const missingText = missing.length ? `Missing from this package: ${missing.join(', ')}.` + (direct ? ' The published package may include them — install it from its marketplace if one exists.' : '') : '';
  return html`<div class="px-4 py-3">
    <div class="flex flex-wrap items-start gap-3">
      <button type="button" class="flex-1 min-w-0 text-left" onClick=${onExpand}>
        <div class="flex flex-wrap items-center gap-x-2 gap-y-1 min-w-0">
          <span class="font-medium text-[13px]">${p.name}</span>${!direct && html`<span class="text-xs text-faint">@${p.marketplace}</span>`}
          <span class="text-[11px] px-1.5 py-0.5 rounded bg-raised text-muted">${FORMAT[p.format] || p.format}</span>
          <span class="text-xs text-faint font-mono">${p.version}</span>
        </div>
        ${origin && html`<div class="text-xs text-faint truncate mt-0.5" title=${origin}>${origin}</div>`}
        ${p.description && html`<div class="text-xs text-muted truncate mt-1">${p.description}</div>`}
        ${!!chips.length && html`<div class="flex flex-wrap gap-1.5 mt-2">${chips.map(([n, one, many]) => html`<span key=${many} class="text-[11px] px-1.5 py-0.5 rounded bg-raised text-muted">${n} ${n === 1 ? one : many}</span>`)}</div>`}
      </button>
      <div class="ml-auto flex items-center gap-2">${busy === 'enable:' + p.id || busy === 'disable:' + p.id ? html`<${Spinner} size=${14} />` : html`<${Toggle} label=${'Enable ' + p.name} checked=${p.enabled} disabled=${!!p.problem} onChange=${(on) => onToggle(p, on)} />`}</div>
    </div>
    ${p.problem && html`<div class="mt-2 text-xs text-warn flex gap-1.5"><${Icon} name="alert" size=${14} class="mt-px" /><span>${p.problem}</span></div>`}
    ${missingText && html`<div class="mt-2 text-xs text-warn flex gap-1.5"><${Icon} name="alert" size=${14} class="mt-px" /><span>${missingText}</span></div>`}
    ${expanded && html`<${Details} p=${p} runtime=${runtime} catalog=${catalog} drafts=${drafts} setDrafts=${setDrafts} busy=${busy} onUpdate=${onUpdate} onSaveConfig=${onSaveConfig} onClearConfig=${onClearConfig} onUninstall=${onUninstall} configRef=${configRef} />`}
  </div>`;
}

function Details({ p, runtime, catalog, drafts, setDrafts, busy, onUpdate, onSaveConfig, onClearConfig, onUninstall, configRef }) {
  const prefix = p.name + ':';
  const rows = arr(catalog).filter((r) => r.source === 'plugin' && r.name.startsWith(prefix));
  const names = rows.length ? rows : arr(p.components?.skills).concat(arr(p.components?.commands)).map((path) => ({ name: prefix + base(path), command: arr(p.components?.commands).includes(path) }));
  const skillNames = names.filter((r) => !r.command).map((r) => r.name);
  const commandNames = names.filter((r) => r.command).map((r) => r.name);
  const mcps = arr(p.components?.mcpServers);
  const unused = [];
  if (count(p.components?.hooks)) unused.push('hooks');
  if (count(p.components?.agents)) unused.push('agents');
  unused.push(...arr(p.components?.unsupported));
  return html`<div class="mt-3 pt-3 border-t border-line flex flex-col gap-4" ref=${configRef}>
    <${NameList} title="Skills" names=${skillNames} />
    <${NameList} title="Commands" names=${commandNames} />
    ${!!mcps.length && html`<div><div class="text-xs text-faint mb-1.5">MCP servers</div><div class="flex flex-col gap-1.5">${mcps.map((s) => {
      const r = runtime[s.runtimeName];
      return html`<div key=${s.name} class="text-[13px] flex flex-wrap items-center gap-x-2 gap-y-1"><span class="font-mono text-xs">${s.name}</span><${ServerStatus} enabled=${p.enabled} state=${r} /></div>`;
    })}</div></div>`}
    ${!!unused.length && html`<div class="text-xs text-faint" title="NusaShell reads these but does not run them yet.">Not used yet: ${unused.join(', ')}</div>`}
    ${!!arr(p.config).length && html`<div><div class="text-xs text-faint mb-2">Config</div><div class="grid gap-3 sm:grid-cols-2">${arr(p.config).map((row) => html`<${ConfigField} key=${row.key} p=${p} row=${row} drafts=${drafts} setDrafts=${setDrafts} onClear=${onClearConfig} />`)}</div>
      <div class="mt-3"><${Button} kind="primary" busy=${busy === 'config:' + p.id} onClick=${() => onSaveConfig(p)}>Save settings</${Button}></div></div>`}
    <div class="flex flex-wrap gap-2"><${Button} busy=${busy === 'update:' + p.id} onClick=${() => onUpdate(p)}>${busy === 'update:' + p.id ? 'Updating…' : 'Update'}</${Button}><${Button} kind="danger" onClick=${onUninstall}>Uninstall</${Button}></div>
  </div>`;
}


function ServerStatus({ enabled, state: r }) {
  const [late, setLate] = useState(false);
  useEffect(() => {
    setLate(false);
    if (!enabled || r) return;
    const timer = setTimeout(() => setLate(true), 60_000);
    return () => clearTimeout(timer);
  }, [enabled, !!r]);
  if (!enabled) return html`<span class="text-xs text-faint">Off</span>`;
  if (r?.connected) return html`<span class="text-xs text-ok flex items-center gap-1"><span class="size-1.5 rounded-full bg-ok"></span>Connected · ${r.tools} tools</span>`;
  if (r?.error) return html`<span class="text-xs text-bad flex items-center gap-1"><span class="size-1.5 rounded-full bg-bad"></span>${r.error}</span>`;
  return html`<span class="text-xs text-faint">${late ? "Not started — check the server's command" : 'Starting…'}</span>`;
}

function NameList({ title, names }) {
  if (!names.length) return null;
  return html`<div><div class="text-xs text-faint mb-1.5">${title}</div><div class="flex flex-wrap gap-1.5">${names.map((n) => html`<code key=${n} class="text-xs bg-raised rounded px-1.5 py-0.5">${n}</code>`)}</div></div>`;
}

function ConfigField({ p, row, drafts, setDrafts, onClear }) {
  const key = p.id + '\0' + row.key;
  const value = drafts[key] !== undefined ? drafts[key] : row.sensitive ? '' : (row.value || (row.type === 'boolean' ? row.default || '' : ''));
  const setValue = (v) => setDrafts((d) => ({ ...d, [key]: String(v) }));
  const label = row.title || row.key;
  return html`<label class="block min-w-0">
    <span class="flex items-center gap-2 text-xs text-muted mb-1">${label}${row.required && html`<span class="text-[11px] text-warn">Required</span>`}${row.set && !row.required && html`<button type="button" class="text-accent hover:underline" onClick=${(e) => { e.preventDefault(); onClear(p, row); }}>Clear</button>`}</span>
    ${row.type === 'boolean' ? html`<${Checkbox} checked=${value === 'true'} onChange=${(v) => setValue(v ? 'true' : 'false')}>${label}</${Checkbox}>` : html`<input class=${inputCls} type=${row.type === 'number' ? 'number' : row.sensitive ? 'password' : 'text'} value=${value}
      placeholder=${row.sensitive ? row.set ? 'Saved — type to replace' : 'Not set' : row.default || ''} onInput=${(e) => setValue(e.target.value)} />`}
    ${row.description && html`<span class="block text-xs text-faint mt-1">${row.description}</span>`}
  </label>`;
}

function DirectInstall({ busy, setBusy, onDone, onMarketAdded }) {
  const [value, setValue] = useState(''), [ref, setRef] = useState(''), [subfolder, setSubfolder] = useState(''), [open, setOpen] = useState(false);
  const [marketErr, setMarketErr] = useState(null), [marketBusy, setMarketBusy] = useState(false);
  const typedSource = (typed, withOptions) => /^(\/|~|[A-Za-z]:[\\/])/.test(typed)
    ? { kind: 'path', path: typed }
    : { kind: 'git', url: typed, ...(withOptions && ref.trim() && { ref: ref.trim() }), ...(withOptions && subfolder.trim() && { subdir: subfolder.trim() }) };
  const install = async () => {
    if (!value.trim()) return;
    setBusy(true); setMarketErr(null);
    const typed = value.trim();
    try { const p = await api.installPlugin({ source: typedSource(typed, true) }); toast(`Installed ${p.name} — turn it on when you're ready.`); await onDone(p); setValue(''); }
    catch (e) {
      if (e?.code === 'plugin_source_is_marketplace') setMarketErr({ message: errorText(e), typed });
      else toast(errorText(e), 'error');
    } finally { setBusy(false); }
  };
  const addMarket = async () => {
    if (!marketErr) return;
    setMarketBusy(true);
    try { await api.addMarketplace(typedSource(marketErr.typed, false)); setMarketErr(null); toast('Marketplace added.'); onMarketAdded?.(); }
    catch (e) { toast(errorText(e), 'error'); } finally { setMarketBusy(false); }
  };
  return html`<${Section} title="Install from a link or folder"><div class=${cx(card, 'p-4')}>
    <div class="flex flex-col sm:flex-row gap-2"><input class=${inputCls} placeholder="Git URL or folder path" value=${value} onInput=${(e) => { setValue(e.target.value); setMarketErr(null); }} /><${Button} kind="primary" busy=${busy} onClick=${install}>Install</${Button}></div>
    ${busy && html`<p class="text-xs text-muted mt-2">${LONG_COPY}</p>`}
    ${marketErr && html`<div class="mt-2 text-xs text-warn flex flex-wrap items-center gap-x-2 gap-y-1.5"><${Icon} name="alert" size=${14} class="mt-px" /><span class="min-w-0 flex-1">${marketErr.message}</span><${Button} onClick=${addMarket} busy=${marketBusy}>Add marketplace</${Button}></div>`}
    <button type="button" class="mt-2 text-xs text-muted hover:text-fg flex items-center gap-1" onClick=${() => setOpen(!open)}><${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${13} />Options</button>
    ${open && html`<div class="grid sm:grid-cols-2 gap-2 mt-2"><input class=${inputCls} placeholder="Ref" value=${ref} onInput=${(e) => setRef(e.target.value)} /><input class=${inputCls} placeholder="Subfolder" value=${subfolder} onInput=${(e) => setSubfolder(e.target.value)} /></div>`}
  </div></${Section}>`;
}

function Marketplaces({ st, retry, reload }) {
  const [busy, setBusy] = useState(''), [url, setUrl] = useState(''), [open, setOpen] = useState('');
  const add = async (sourceTextValue) => {
    const v = sourceTextValue.trim(); if (!v) return;
    setBusy('add');
    const source = /^(\/|~|[A-Za-z]:[\\/])/.test(v) ? { kind: 'path', path: v } : { kind: 'git', url: v };
    try { await api.addMarketplace(source); setUrl(''); toast('Marketplace added.'); reload(); } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); }
  };
  const refresh = async (m) => { setBusy('refresh:' + m.name); try { await api.refreshMarketplace(m.name); reload(); } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); } };
  const remove = async (m) => { setBusy('remove:' + m.name); try { await api.removeMarketplace(m.name); reload(); toast(`Removed ${m.name}.`); } catch (e) { toast(errorText(e), 'error'); } finally { setBusy(''); } };
  const form = html`<div class=${cx(card, 'p-4 mt-3')}><div class="flex flex-col sm:flex-row gap-2"><input class=${inputCls} placeholder="Marketplace Git URL or folder" value=${url} onInput=${(e) => setUrl(e.target.value)} /><${Button} busy=${busy === 'add'} onClick=${() => add(url)}>Add</${Button}></div>${busy === 'add' && html`<p class="text-xs text-muted mt-2">${LONG_COPY}</p>`}</div>`;
  return html`<${Section} title="Marketplaces">
    ${st.status === 'loading' ? html`<div class="skeleton rounded-xl h-24"></div>` : st.status === 'error' ? html`<${ErrorBlock} title="Could not load marketplaces" message=${st.error} onRetry=${retry} />` : html`
      ${!st.data.length && html`<div class=${cx(card, 'p-5')}><p class="text-[13px] text-muted mb-3">No marketplaces yet.</p><${Button} onClick=${() => add('https://github.com/anthropics/claude-plugins-official')}>Add Anthropic's official marketplace</${Button}></div>`}
      ${!!st.data.length && html`<div class=${cx(card, 'divide-y divide-line')}>${st.data.map((m) => html`<div key=${m.name} class="px-4 py-3">
        <div class="flex flex-wrap items-start gap-3"><button type="button" class="flex-1 min-w-0 text-left" onClick=${() => setOpen(open === m.name ? '' : m.name)}>
          <div class="font-medium text-[13px]">${m.name}</div><div class="text-xs text-faint truncate mt-0.5">${sourceText(m.source)}</div>
          <div class="text-xs text-muted mt-1">${arr(m.entries).length} plugins · updated ${relTime(m.updatedAt)}</div>${m.problem && html`<div class="mt-2 text-xs text-warn flex gap-1.5"><${Icon} name="alert" size=${14} class="mt-px" />${m.problem}</div>`}
        </button><div class="flex gap-2 ml-auto"><${Button} busy=${busy === 'refresh:' + m.name} onClick=${() => refresh(m)}>Refresh</${Button}><${Button} kind="danger" busy=${busy === 'remove:' + m.name} onClick=${() => remove(m)}>Remove</${Button}></div></div>
        ${open === m.name && html`<${Browse} m=${m} reload=${reload} />`}
      </div>`)}</div>`}
      ${form}`}
  </${Section}>`;
}

function Browse({ m, reload }) {
  const [q, setQ] = useState(''), [shown, setShown] = useState(50), [busy, setBusy] = useState('');
  const needle = q.trim().toLowerCase();
  const entries = arr(m.entries).slice().sort((a, b) => a.name.localeCompare(b.name)).filter((e) => !needle || [e.name, e.description, e.category].join(' ').toLowerCase().includes(needle));
  const visible = entries.slice(0, shown);
  const install = async (e) => {
    setBusy(e.name);
    try { const p = await api.installPlugin({ marketplace: m.name, name: e.name }); toast(`Installed ${p.name} — turn it on when you're ready.`); reload(); }
    catch (err) { toast(errorText(err), 'error'); } finally { setBusy(''); }
  };
  return html`<div class="mt-3 pt-3 border-t border-line"><input class=${cx(inputCls, 'mb-3')} placeholder=${`Search ${arr(m.entries).length} plugins`} value=${q} onInput=${(e) => { setQ(e.target.value); setShown(50); }} />
    <div class="flex flex-col gap-2">${visible.map((e) => html`<div key=${e.name} class="rounded-lg border border-line bg-raised/50 p-3 flex flex-col sm:flex-row gap-3 items-start">
      <div class="flex-1 min-w-0"><div class="flex flex-wrap items-center gap-2"><span class="font-medium text-[13px]">${e.name}</span>${e.category && html`<span class="text-[11px] px-1.5 py-0.5 rounded bg-panel text-muted">${e.category}</span>`}${e.version && html`<span class="text-xs text-faint font-mono">${e.version}</span>`}</div>
        ${e.description && html`<p class="text-xs text-muted mt-1 line-clamp-2">${e.description}</p>`}${!e.installable && html`<p class="text-xs text-faint mt-1">${e.reason}</p>`}</div>
      <div class="sm:ml-auto shrink-0">${e.installed && e.enabled ? html`<span class="text-[11px] px-1.5 py-0.5 rounded bg-ok/10 text-ok">On</span>` : e.installed ? html`<span class="text-[11px] px-1.5 py-0.5 rounded bg-panel text-muted">Installed</span>` : e.installable ? html`<${Button} busy=${busy === e.name} onClick=${() => install(e)}>Install</${Button}>` : null}</div>
    </div>`)}
    ${entries.length > visible.length && html`<${Button} onClick=${() => setShown(shown + 50)}>Show ${Math.min(50, entries.length - visible.length)} more</${Button}>`}
    ${!entries.length && html`<p class="text-xs text-faint">No plugins match.</p>`}</div></div>`;
}
