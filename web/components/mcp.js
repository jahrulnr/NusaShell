// MCP servers the owner adds; NusaShell's own show in the Tool catalog. The
// model runtime connects at once, and its connection state shows here; an agent
// that is already working reaches the change through NusaShell.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { toast } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { useLiveRead } from '../lib/freshness.js';
import { useSettingsDoc, getPath } from '../lib/settings.js';
import { Icon } from './icons.js';
import { ReferenceMenuItem, ReferenceSource } from './reference-source.js';
import { cx, Button, Card, CommandsBlock, Dialog, EmptyState, ErrorBlock, Field, IconButton, Popover, Row, Section, Spinner, TabIntro, TextInput, Toggle, TextArea } from './ui.js';

// RefMenu is the hover "more" a server row carries for its one action —
// the same popover the Files rows use. The button hides until the wrapper
// is hovered; the popover stays a sibling so an open menu does not vanish
// on pointer leave. It sits in the row's flex layout just left of the
// enable toggle, so its space is reserved whether the button shows or not.
function RefMenu({ name, candidate }) {
  const [open, setOpen] = useState(false);
  return html`<span class="relative shrink-0">
    <${IconButton} icon="more" size=${13} label=${'Server actions: ' + name}
      class="size-6 rounded-full border border-line bg-panel text-faint shadow-sm invisible group-hover/ref:visible group-focus-within/ref:visible [@media(pointer:coarse)]:visible"
      onClick=${() => setOpen(!open)} />
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="bottom-end" label="Server actions" class="sm:w-52 py-1">
      <${ReferenceMenuItem} candidate=${candidate} onDone=${() => setOpen(false)} />
    </${Popover}>
  </span>`;
}

export function McpServers() {
  const live = useLiveRead(['mcp-server'], () => api.mcpServers().then((r) => r.data));
  const [editing, setEditing] = useState(null); // null | {} (new) | server
  const items = live.data || [];
  // A new server connects in the background; follow it for a bit.
  useEffect(() => {
    if (!items.some((s) => s.enabled && (!s.status || s.status.starting))) return;
    const t = setTimeout(() => live.reload(), 2000);
    return () => clearTimeout(t);
  }, [live.data]);
  const saved = () => { setEditing(null); live.reload(); };
  const toggle = async (s, on) => {
    try { await api.enableMcpServer(s.id, on); live.reload(); } catch (e) { toast(errorText(e), 'error'); }
  };
  const add = html`<${Button} kind="primary" onClick=${() => setEditing({})}><${Icon} name="plus" size=${14} /> Add server</${Button}>`;
  const none = live.status === 'ready' && !items.length;
  return html`<div>
    <${TabIntro} desc="Tool servers you add, for every agent session and model thread. A change also reaches agents that are already working." action=${!none && add} />
    ${live.status === 'loading' && html`<div class="skeleton h-20 rounded-xl"></div>`}
    ${live.status === 'error' && html`<${ErrorBlock} class="mb-3" title=${items.length ? 'Could not refresh MCP servers' : 'Could not load MCP servers'} message=${live.error} onRetry=${live.reload} />`}
    ${none && html`<${EmptyState} icon="plug" title="No MCP servers yet" desc="Connect a tool server, such as one for GitHub or a database, and threads can use its tools." action=${add} />`}
    ${items.length > 0 && html`<${Card}>
      ${items.map((s) => {
        const st = s.status?.starting ? null : s.status;
        const tone = !s.enabled ? 'bg-faint' : !st ? 'bg-warn' : st.connected ? 'bg-ok' : 'bg-bad';
        const note = !s.enabled ? 'Off' : !st ? 'Connecting…' : st.connected ? `${st.tools} tool${st.tools === 1 ? '' : 's'}` : (st.error || 'Not connected');
        const target = s.transport === 'stdio' ? [s.command, ...(s.args || [])].join(' ') : s.url;
        // Global pages offer the action only — no drag, the composer is not
        // on screen here; referenceInMessage routes to the last thread.
        const candidate = s.name ? { kind: 'mcp', id: s.name, name: s.name, detail: 'MCP server' } : null;
        const row = html`<div class="flex items-center gap-3 px-4 py-3">
          <span class=${cx('size-2 rounded-full shrink-0', tone)}></span>
          <button type="button" class="flex-1 min-w-0 text-left" onClick=${() => setEditing(s)}>
            <div class="flex items-center gap-2"><span class="font-mono text-sm">${s.name}</span>
              <span class="text-2xs text-faint border border-line rounded px-1">${s.transport}</span></div>
            <div class="text-xs text-muted truncate font-mono mt-0.5">${target}</div>
            <div class=${cx('text-xs truncate mt-0.5', s.enabled && st && !st.connected ? 'text-bad' : 'text-faint')} title=${note}>${note}</div>
          </button>
          ${candidate && html`<${RefMenu} name=${s.name} candidate=${candidate} />`}
          <${Toggle} checked=${s.enabled} label=${'Enable ' + s.name} onChange=${(v) => toggle(s, v)} />
        </div>`;
        return candidate
          ? html`<${ReferenceSource} key=${s.id} candidate=${candidate} drag=${false}>${row}</${ReferenceSource}>`
          : html`<div key=${s.id}>${row}</div>`;
      })}
    </${Card}>`}
    <${ServerDialog} key=${editing ? editing.id || 'new' : 'closed'} server=${editing} onClose=${() => setEditing(null)} onSaved=${saved} />
  </div>`;
}

const pairsOf = (names) => (names || []).map((name) => ({ name, value: '', kept: true }));

function Pairs({ label, rows, onChange, placeholder }) {
  const set = (i, k, v) => onChange(rows.map((r, j) => (j === i ? { ...r, [k]: v, ...(k === 'value' ? { kept: false } : {}) } : r)));
  return html`<div class="flex flex-col gap-1.5 text-sm">
    <span class="text-muted">${label}</span>
    ${rows.map((r, i) => html`<div key=${i} class="flex items-center gap-2">
      <${TextInput} full=${false} class="font-mono w-2/5" aria-label=${label + ' name'} placeholder=${placeholder} value=${r.name} onInput=${(e) => set(i, 'name', e.target.value)} />
      <${TextInput} class="font-mono" type="password" aria-label=${label + ' value'} autocomplete="off"
        placeholder=${r.kept ? 'Saved — type to replace' : 'Value'} value=${r.value} onInput=${(e) => set(i, 'value', e.target.value)} />
      <${IconButton} icon="x" size=${13} label=${'Remove ' + (r.name || 'row')} class="size-8 shrink-0" onClick=${() => onChange(rows.filter((_, j) => j !== i))} />
    </div>`)}
    <button type="button" class="self-start text-xs text-accent" onClick=${() => onChange([...rows, { name: '', value: '', kept: false }])}>+ Add</button>
  </div>`;
}

function ServerDialog({ server: s, onClose, onSaved }) {
  const open = !!s;
  const isNew = open && !s.id;
  const [f, setF] = useState(() => ({
    name: s?.name || '', transport: s?.transport || 'stdio', command: s?.command || '', args: (s?.args || []).join('\n'),
    url: s?.url || '', env: pairsOf(s?.env), headers: pairsOf(s?.headers), enabled: s ? s.enabled !== false : true,
  }));
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [confirm, setConfirm] = useState(false);
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));
  const remote = f.transport !== 'stdio';
  const save = async () => {
    setBusy('save'); setErr('');
    const rows = (list) => list.filter((r) => r.name.trim()).map((r) => ({ name: r.name.trim(), value: r.kept ? '' : r.value }));
    const body = {
      name: f.name.trim(), transport: f.transport, enabled: f.enabled,
      command: remote ? '' : f.command.trim(), args: remote ? [] : f.args.split('\n').map((a) => a.trim()).filter(Boolean),
      env: remote ? [] : rows(f.env), url: remote ? f.url.trim() : '', headers: remote ? rows(f.headers) : [],
    };
    try {
      if (isNew) await api.createMcpServer(body); else await api.updateMcpServer(s.id, { ...body, updatedAt: s.updatedAt });
      onSaved();
    } catch (e) { setErr(errorText(e)); }
    setBusy('');
  };
  const remove = async () => {
    setBusy('delete');
    try { await api.deleteMcpServer(s.id); onSaved(); } catch (e) { setErr(errorText(e)); setBusy(''); }
  };
  return html`<${Dialog} open=${open} onClose=${onClose} title=${isNew ? 'Add MCP server' : 'Edit ' + (s?.name || '')}
    footer=${html`${!isNew && html`<${Button} kind="danger" class="mr-auto" busy=${busy === 'delete'} disabled=${!!busy}
        onClick=${() => (confirm ? remove() : setConfirm(true))}>${confirm ? 'Remove for good' : 'Remove'}</${Button}>`}
      <${Button} kind="ghost" onClick=${onClose}>Cancel</${Button}>
      <${Button} kind="primary" busy=${busy === 'save'} disabled=${!!busy || !f.name.trim() || (remote ? !f.url.trim() : !f.command.trim())} onClick=${save}>${isNew ? 'Add' : 'Save'}</${Button}>`}>
    <div class="flex flex-col gap-4">
      ${err && html`<${ErrorBlock} title="Could not save" message=${err} />`}
      <${Field} label="Name" hint=${html`Lowercase letters, digits, - and _. Model tools are named <code class="font-mono">${(f.name || 'name') + '_tool'}</code>.`}>
        <${TextInput} class="font-mono" value=${f.name} placeholder="github" onInput=${(e) => set('name')(e.target.value)} />
      </${Field}>
      <div class="flex flex-col gap-1.5 text-sm"><span class="text-muted">Transport</span>
        <div class="flex gap-1 p-0.5 rounded-lg bg-raised border border-line w-fit" role="radiogroup" aria-label="Transport">
          ${[['stdio', 'Command'], ['http', 'HTTP'], ['sse', 'SSE']].map(([v, t]) => html`<button key=${v} type="button" role="radio" aria-checked=${f.transport === v}
            class=${cx('px-3 h-7 rounded-md', f.transport === v ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')} onClick=${() => set('transport')(v)}>${t}</button>`)}
        </div></div>
      ${remote ? html`
        <${Field} label="URL">
          <${TextInput} class="font-mono" value=${f.url} placeholder="https://example.com/mcp" onInput=${(e) => set('url')(e.target.value)} />
        </${Field}>
        <${Pairs} label="Headers" placeholder="Authorization" rows=${f.headers} onChange=${set('headers')} />
        ${f.transport === 'sse' && html`<p class="text-xs text-faint">SSE is the older transport; agents that cannot speak it go without this server.</p>`}`
      : html`
        <${Field} label="Command">
          <${TextInput} class="font-mono" value=${f.command} placeholder="npx" onInput=${(e) => set('command')(e.target.value)} />
        </${Field}>
        <${Field} label="Arguments, one per line">
          <${TextArea} rows="3" class="font-mono"
                      value=${f.args} placeholder=${'-y\n@modelcontextprotocol/server-github'} onInput=${(e) => set('args')(e.target.value)}></${TextArea}>
        </${Field}>
        <${Pairs} label="Environment" placeholder="GITHUB_TOKEN" rows=${f.env} onChange=${set('env')} />`}
      <div class="flex items-center justify-between gap-3 text-sm pt-1 border-t border-line">
        <span>Enabled<span class="block text-xs text-muted">Off keeps it here without offering its tools.</span></span>
        <${Toggle} checked=${f.enabled} label="Enabled" onChange=${set('enabled')} />
      </div>
    </div>
  </${Dialog}>`;
}

// reasonClause is the why of an unusable browser as a sentence's clause:
// the server's line without its own trailing full stop, so the sentence
// adds exactly one.
const reasonClause = (reason) => String(reason || '').replace(/\.+$/, '');

// BrowserSetup shows the Chrome the threads' browser runs, or installs
// one: the one dependency the binary cannot carry. A browser that was
// found but cannot start is explained before the ways to install one, one
// the server has not seen start yet is shown as found and not as working, and
// a method NusaShell cannot run on this host shows its commands for an
// administrator instead of a button.
export function BrowserSetup() {
  const [offer, setOffer] = useState({ status: 'loading' });
  const [busy, setBusy] = useState('');
  const [failure, setFailure] = useState(null);
  const load = async () => {
    try { setOffer({ status: 'ready', ...(await api.browserInstallOffer()) }); }
    catch (e) { setOffer({ status: 'error', error: errorText(e) }); }
  };
  useEffect(() => { load(); }, []);
  const install = async (m) => {
    setBusy(m.id); setFailure(null);
    try {
      const r = await api.browserInstall(m.id);
      if (r.error) setFailure(r);
      else { toast(`Installed. Threads now use ${r.execPath}.`); await load(); }
    } catch (e) { setFailure({ error: errorText(e), log: '' }); }
    setBusy('');
  };
  const recheck = async () => { setBusy('check'); setFailure(null); await load(); setBusy(''); };
  const unusable = offer.unusable || [];
  const primary = (offer.methods || []).find((m) => m.canRun);
  return html`<${Section} title="Browser" desc="The Chrome or Chromium that threads drive with the browser tools.">
    <div class="rounded-xl border border-line bg-panel">
      ${offer.status === 'loading' && html`<div class="px-4 py-3 flex items-center gap-2 text-muted text-sm"><${Spinner} size=${12} /> Looking for a browser…</div>`}
      ${offer.status === 'error' && html`<div class="p-3"><${ErrorBlock} title="Could not check the browser" message=${offer.error} onRetry=${load} /></div>`}
      ${offer.status === 'ready' && !offer.missing && html`<div class="flex items-center gap-3 px-4 py-3">
        <span class=${`size-2 rounded-full shrink-0 ${offer.verified ? 'bg-ok' : 'border border-muted'}`}></span>
        <div class="flex-1 min-w-0">
          <div class="text-sm font-mono truncate" title=${offer.execPath}>${offer.execPath}</div>
          ${!offer.verified && html`<p class="text-xs text-muted mt-0.5">Found, but not started yet. The first page a thread opens shows whether it works.</p>`}
        </div>
      </div>`}
      ${offer.status === 'ready' && offer.missing && html`<div class="px-4 py-3 flex flex-col gap-3">
        ${unusable.length > 0
          ? unusable.map((u) => html`<div key=${u.path} class="flex items-start gap-2 text-sm"><${Icon} name="alert" size=${14} class="text-warn mt-0.5 shrink-0" />
              <span class="min-w-0">Found <span class="font-mono break-all">${u.path}</span>, but it cannot start: ${reasonClause(u.reason)}.</span></div>`)
          : html`<div class="flex items-start gap-2 text-sm"><${Icon} name="alert" size=${14} class="text-warn mt-0.5 shrink-0" />
              <span>No Chrome or Chromium found, so threads cannot use a browser. Searched ${offer.searched}.</span></div>`}
        ${(offer.methods || []).map((m) => html`<div key=${m.id} class="flex flex-col gap-2 rounded-lg border border-line px-3 py-2">
          <div class="flex items-center gap-3">
            <div class="flex-1 min-w-0">
              <div class="text-sm font-medium">${m.label}${m.needsRoot ? ' (needs root)' : ''}</div>
              <div class="text-xs text-muted font-mono break-all">${m.detail}</div>
            </div>
            ${m.canRun && html`<${Button} kind=${m === primary ? 'primary' : 'default'} busy=${busy === m.id} disabled=${!!busy && busy !== m.id} onClick=${() => install(m)}>Install</${Button}>`}
          </div>
          ${!m.canRun && m.commands?.length > 0 && html`<${CommandsBlock} commands=${m.commands} />`}
        </div>`)}
        ${offer.guide && html`<p class="text-xs text-muted">${offer.guide}</p>`}
        ${offer.commands?.length > 0 && html`<${CommandsBlock} commands=${offer.commands} />`}
        <div class="flex items-center gap-2">
          <${Button} kind="ghost" busy=${busy === 'check'} disabled=${!!busy} onClick=${recheck}>Check again</${Button}>
        </div>
        <p class="text-xs text-muted">${offer.methods?.length ? 'Or install' : 'Install'} Chrome or Chromium yourself, then put it on PATH or set <code>browser.exec</code>.${offer.proot ? ' Under proot only a package manager works (there is no linux/arm64 Chrome build).' : ''}</p>
        ${busy && busy !== 'check' && html`<p class="text-xs text-muted">This can take a few minutes; keep this page open.</p>`}
        ${failure && html`<div class="rounded-lg border border-bad/40 p-3 text-sm">
          <div class="text-bad">${failure.error}</div>
          ${failure.log && html`<pre class="mt-2 max-h-48 overflow-auto text-2xs text-muted whitespace-pre-wrap">${failure.log}</pre>`}
        </div>`}
      </div>`}
    </div>
  </${Section}>`;
}

// BrowserAgentPages is the switch for NusaShell opening, by itself, the
// local page a task's agent starts in the thread's browser tab.
export function BrowserAgentPages() {
  const [doc, { reload, saved }] = useSettingsDoc();
  const [busy, setBusy] = useState('');
  // The leaf is a boolean; unset is the default — on.
  const on = doc.status === 'ready' && getPath(doc.d, 'browser.showAgentPages') !== false;
  const toggle = async (v) => {
    setBusy('browser.showAgentPages');
    try { saved(await api.setSetting('browser.showAgentPages', v)); } catch (e) { toast(errorText(e), 'error'); }
    setBusy('');
  };
  return html`<${Section} title="Agent pages" desc="What NusaShell opens by itself in a thread’s browser tab.">
    <${Card}>
      ${doc.status === 'loading' && html`<div class="px-4 py-3 flex items-center gap-2 text-muted text-sm"><${Spinner} size=${12} /> Loading…</div>`}
      ${doc.status === 'error' && html`<div class="p-3"><${ErrorBlock} title="Could not load settings" message=${doc.error} onRetry=${reload} /></div>`}
      ${doc.status === 'ready' && html`<${Row} inline title="Show pages the agent starts" desc="When a task starts a local web page, NusaShell opens it in the thread’s browser tab. The page’s scripts run in the thread’s browser profile, with its sign-ins.">
        <${Toggle} checked=${on} disabled=${busy === 'browser.showAgentPages'} onChange=${toggle} label="Show pages the agent starts" />
      </${Row}>`}
    </${Card}>
  </${Section}>`;
}

// Logins the browser profiles saved; the agent fills them without seeing
// the password.
export function BrowserLogins() {
  const live = useLiveRead(['browser-login'], () => api.browserLogins().then((r) => r.data));
  const items = live.data || [];
  const remove = async (l) => {
    try { await api.deleteBrowserLogin(l.id); live.reload(); }
    catch (e) { toast(errorText(e), 'error'); }
  };
  return html`<${Section} title="Browser logins" desc="Saved when you agree in a thread’s browser. They fill the page again; agents fill them — and answer HTTP sign-in prompts — with browser_vault_fill and never see the password.">
    <${Card}>
      ${live.status === 'loading' && html`<div class="px-4 py-3 flex items-center gap-2 text-muted text-sm"><${Spinner} size=${12} /> Loading logins…</div>`}
      ${live.status === 'error' && html`<div class="p-3"><${ErrorBlock} title=${items.length ? 'Could not refresh logins' : 'Could not load logins'} message=${live.error} onRetry=${live.reload} /></div>`}
      ${live.status === 'ready' && !items.length && html`<p class="px-4 py-3 text-sm text-muted">No saved logins yet.</p>`}
      ${items.map((l) => html`<div key=${l.id} class="flex items-center gap-3 px-4 py-2.5">
        <${Icon} name="key" size=${14} class="text-faint shrink-0" />
        <div class="flex-1 min-w-0">
          <div class="text-sm truncate">${l.username || '(no username)'}</div>
          <div class="text-xs text-muted truncate font-mono">${l.origin}</div>
        </div>
        <span class="text-2xs text-faint border border-line rounded px-1.5">${l.profile}</span>
        <${IconButton} icon="trash" size=${14} label=${'Remove the login for ' + (l.username || l.origin)} onClick=${() => remove(l)} />
      </div>`)}
    </${Card}>
  </${Section}>`;
}
