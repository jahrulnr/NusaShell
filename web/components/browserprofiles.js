// Browser profiles: the named profiles a thread's browser runs in. Each one
// keeps its own logins, cookies, and identity. The section lists them, edits
// one at a time, restarts or deletes them, and imports a profile from another
// browser on this computer (or from a folder) as a snapshot.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { toast, askConfirm } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import {
  UA_PRESETS, LANGUAGES, emptyHeader, settingsToForm, formToSettings, slugProfileName, validProfileName,
  sourceLine, bytesText, browserLabel,
} from '../lib/browserprofiles.js';
import { Icon } from './icons.js';
import { cx, Button, Checkbox, Dialog, ErrorBlock, IconButton, Select, Spinner, Toggle } from './ui.js';
import { BROWSER_IDENTITY } from '../lib/disclosures.js';

const inputCls = 'h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full';
const areaCls = 'rounded-lg bg-raised border border-line px-2.5 py-1.5 text-[13px] font-mono outline-none focus:border-accent w-full';
const TIME_ZONES = (() => {
  try { return Intl.supportedValuesOf ? Intl.supportedValuesOf('timeZone') : []; } catch { return []; }
})();

export function BrowserProfiles() {
  const [list, setList] = useState({ status: 'loading', items: [] });
  const [editing, setEditing] = useState(null); // a profile name, or null
  const [creating, setCreating] = useState(false);
  const [importing, setImporting] = useState(null); // null | { key, refresh? }
  const load = async () => {
    try { const r = await api.browserProfiles(); setList({ status: 'ready', items: r.data || [] }); }
    catch (e) { setList({ status: 'error', items: [], error: errorText(e) }); }
  };
  useEffect(() => { load(); }, []);
  const names = list.items.map((p) => p.name);
  const restart = async (p) => {
    try { await api.restartBrowserProfile(p.name); toast(`Restarted ${p.name}; its tabs closed.`); load(); }
    catch (e) { toast(errorText(e), 'error'); }
  };
  const remove = async (p) => {
    const yes = await askConfirm({
      title: `Delete profile ${p.name}?`,
      body: 'Its cookies, site data, saved logins and address history are removed. Open tabs in it close.',
      confirm: 'Delete profile', danger: true,
    });
    if (!yes) return;
    try {
      await api.deleteBrowserProfile(p.name);
      toast(`Deleted ${p.name}.`);
      if (editing === p.name) setEditing(null);
      load();
    } catch (e) { toast(errorText(e), 'error'); }
  };
  const refresh = async (p) => {
    const from = browserLabel(p.settings.source.browser);
    const yes = await askConfirm({
      title: `Refresh ${p.name} from ${from}?`,
      body: `Replace ${p.name}’s cookies and site data with a fresh copy from ${from}? Its settings stay.`,
      confirm: 'Replace with a fresh copy', danger: true,
    });
    if (yes) setImporting({ key: 'refresh-' + p.name, refresh: p });
  };
  return html`<section class="mb-8">
    <div class="flex items-end justify-between gap-4 mb-4 flex-wrap">
      <div><h2 class="text-[17px] font-semibold">Browser profiles</h2>
        <p class="text-muted text-[13px] mt-0.5">Each profile keeps its own logins, cookies, and identity. A thread picks its profile in the browser panel. ${BROWSER_IDENTITY}</p></div>
      <div class="flex items-center gap-2">
        <${Button} onClick=${() => setImporting({ key: 'import-' + Date.now() })}><${Icon} name="download" size=${14} /> Import from a browser</${Button}>
        <${Button} kind="primary" onClick=${() => setCreating(true)}><${Icon} name="plus" size=${14} /> New profile</${Button}>
      </div>
    </div>
    ${creating && html`<${NewProfile} names=${names} onCancel=${() => setCreating(false)} onCreated=${(name) => { setCreating(false); setEditing(name); load(); }} />`}
    <div class="rounded-xl border border-line bg-panel divide-y divide-line">
      ${list.status === 'loading' && html`<div class="px-4 py-3 flex items-center gap-2 text-muted text-[13px]"><${Spinner} size=${12} /> Loading profiles…</div>`}
      ${list.status === 'error' && html`<div class="p-3"><${ErrorBlock} title="Could not load profiles" message=${list.error} onRetry=${load} /></div>`}
      ${list.status === 'ready' && !list.items.length && html`<p class="px-4 py-3 text-[13px] text-muted">No profiles yet. Create one, or import one from a browser.</p>`}
      ${list.items.map((p) => html`<div key=${p.name} class="px-4 py-3">
        <div class="flex items-center gap-3 flex-wrap">
          <div class="flex-1 min-w-0">
            <div class="flex items-center gap-2 flex-wrap">
              <span class="font-mono text-[13px]">${p.name}</span>
              ${p.running && html`<span class="text-[11px] text-ok border border-line rounded px-1.5">running${p.tabs ? ` · ${p.tabs} tab${p.tabs === 1 ? '' : 's'}` : ''}</span>`}
            </div>
            ${p.settings.source && html`<div class="text-xs text-muted truncate mt-0.5">${sourceLine(p.settings.source)}</div>`}
          </div>
          <div class="flex items-center gap-1 text-[12px] shrink-0">
            <button type="button" class="h-7 px-2 rounded-md hover:bg-hover text-accent" aria-expanded=${editing === p.name}
              onClick=${() => setEditing(editing === p.name ? null : p.name)}>${editing === p.name ? 'Close' : 'Edit'}</button>
            ${p.settings.source && html`<button type="button" class="h-7 px-2 rounded-md hover:bg-hover text-muted hover:text-fg" onClick=${() => refresh(p)}>Refresh from source</button>`}
            ${p.running && html`<button type="button" class="h-7 px-2 rounded-md hover:bg-hover text-muted hover:text-fg" onClick=${() => restart(p)}>Restart</button>`}
            ${p.name !== 'default' && html`<button type="button" class="h-7 px-2 rounded-md hover:bg-hover text-muted hover:text-bad" onClick=${() => remove(p)}>Delete</button>`}
          </div>
        </div>
        ${editing === p.name && html`<${ProfileEditor} key=${p.name} profile=${p} onSaved=${load} />`}
      </div>`)}
    </div>
    ${importing && html`<${ImportDialog} key=${importing.key} refresh=${importing.refresh} names=${names}
      onClose=${() => setImporting(null)} onDone=${load} />`}
  </section>`;
}

// NewProfile creates an empty profile by name and opens its editor.
function NewProfile({ names, onCancel, onCreated }) {
  const [name, setName] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const create = async () => {
    const n = name.trim();
    if (!validProfileName(n)) return setErr('Use 1 to 32 lowercase letters, digits, - or _.');
    if (names.includes(n)) return setErr(`A profile named ${n} already exists.`);
    setBusy(true); setErr('');
    try { await api.saveBrowserProfile(n, {}); toast(`Created ${n}.`); onCreated(n); }
    catch (e) { setErr(errorText(e)); }
    setBusy(false);
  };
  return html`<form noValidate class="mb-3 rounded-xl border border-line bg-panel p-4 flex flex-col gap-2"
    onSubmit=${(e) => { e.preventDefault(); create(); }}>
    <label class="flex flex-col gap-1.5 text-[13px]"><span class="text-muted">Profile name</span>
      <input class=${cx(inputCls, 'font-mono')} value=${name} placeholder="work" autofocus onInput=${(e) => { setName(e.target.value); setErr(''); }} /></label>
    <span class="text-xs text-faint">Lowercase letters, digits, - and _. Up to 32 characters.</span>
    ${err && html`<p class="text-xs text-bad" role="alert">${err}</p>`}
    <div class="flex justify-end gap-2">
      <${Button} kind="ghost" onClick=${onCancel}>Cancel</${Button}>
      <${Button} kind="primary" type="submit" busy=${busy} disabled=${busy || !name.trim()}>Create</${Button}>
    </div>
  </form>`;
}

// ProfileEditor edits one profile's settings in three groups: identity, the
// request headers, and the advanced knobs.
function ProfileEditor({ profile, onSaved }) {
  const [f, setF] = useState(() => settingsToForm(profile.settings));
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [saved, setSaved] = useState(false);
  const set = (k) => (v) => setF((x) => ({ ...x, [k]: v }));
  const save = async () => {
    setBusy('save'); setErr(''); setSaved(false);
    try {
      await api.saveBrowserProfile(profile.name, formToSettings(f));
      if (profile.running) setSaved(true); else toast('Saved.');
      onSaved();
    } catch (e) { setErr(errorText(e)); }
    setBusy('');
  };
  const restart = async () => {
    setBusy('restart');
    try { await api.restartBrowserProfile(profile.name); toast(`Restarted ${profile.name}; its tabs closed.`); setSaved(false); onSaved(); }
    catch (e) { setErr(errorText(e)); }
    setBusy('');
  };
  const listId = `nusa-zones-${profile.name}`;
  const langId = `nusa-langs-${profile.name}`;
  return html`<form noValidate class="mt-3 pt-3 border-t border-line flex flex-col gap-5 text-[13px]" onSubmit=${(e) => { e.preventDefault(); save(); }}>
    <fieldset class="flex flex-col gap-3">
      <legend class="font-medium">Identity</legend>
      <div class="grid gap-3 sm:grid-cols-2">
        <div class="flex flex-col gap-1.5"><span class="text-muted">User agent</span>
          <${Select} dense label="User agent" value=${f.userAgentPreset} onChange=${set('userAgentPreset')}
            options=${UA_PRESETS.map((p) => ({ value: p.id, text: p.label }))} />
          ${f.userAgentPreset === 'custom' && html`<input class=${cx(inputCls, 'font-mono mt-1')} aria-label="Custom user agent" value=${f.userAgent}
            placeholder="Mozilla/5.0 …" onInput=${(e) => set('userAgent')(e.target.value)} />`}
        </div>
        <label class="flex flex-col gap-1.5"><span class="text-muted">Language</span>
          <input class=${inputCls} list=${langId} value=${f.locale} placeholder="Browser default" onInput=${(e) => set('locale')(e.target.value)} />
          <datalist id=${langId}>${LANGUAGES.map((l) => html`<option key=${l} value=${l}></option>`)}</datalist></label>
        <label class="flex flex-col gap-1.5 sm:col-span-2"><span class="text-muted">Time zone</span>
          <input class=${inputCls} list=${listId} value=${f.timezone} placeholder="This computer’s" onInput=${(e) => set('timezone')(e.target.value)} />
          <datalist id=${listId}>${TIME_ZONES.map((z) => html`<option key=${z} value=${z}></option>`)}</datalist></label>
      </div>
    </fieldset>
    <fieldset class="flex flex-col gap-2">
      <legend class="font-medium">Request headers</legend>
      <p class="text-xs text-muted">Add, change, or remove HTTP headers on every request this profile makes — or only on URLs matching a pattern.</p>
      <${HeaderRules} rows=${f.headers} onChange=${set('headers')} />
    </fieldset>
    <details class="rounded-lg border border-line px-3 py-2">
      <summary class="cursor-pointer text-muted select-none">Advanced</summary>
      <div class="flex flex-col gap-3 pt-3">
        <label class="flex flex-col gap-1.5"><span class="text-muted">Browser program</span>
          <input class=${cx(inputCls, 'font-mono')} value=${f.exec} placeholder="Detected automatically" onInput=${(e) => set('exec')(e.target.value)} /></label>
        <div class="flex flex-col gap-1"><${Checkbox} checked=${f.window} onChange=${set('window')}>Show a browser window</${Checkbox}>
          <span class="text-xs text-faint pl-6">Needs a desktop session on this machine; headless otherwise.</span></div>
        <label class="flex flex-col gap-1.5"><span class="text-muted">Proxy</span>
          <input class=${cx(inputCls, 'font-mono')} value=${f.proxy} placeholder="http://host:port or socks5://host:port" onInput=${(e) => set('proxy')(e.target.value)} /></label>
        <label class="flex flex-col gap-1.5"><span class="text-muted">Extensions</span>
          <textarea rows="2" class=${areaCls} value=${f.extensions} placeholder="/home/you/extensions/adblock" onInput=${(e) => set('extensions')(e.target.value)}></textarea>
          <span class="text-xs text-faint">Unpacked extension folders, one per line. Google Chrome 137+ ignores them — use Chromium or Chrome for Testing as the browser program.</span></label>
        <label class="flex flex-col gap-1.5"><span class="text-muted">Extra Chrome flags</span>
          <textarea rows="2" class=${areaCls} value=${f.args} placeholder="--autoplay-policy=no-user-gesture-required" onInput=${(e) => set('args')(e.target.value)}></textarea>
          <span class="text-xs text-faint">One per line, e.g. --autoplay-policy=no-user-gesture-required.</span></label>
      </div>
    </details>
    ${err && html`<${ErrorBlock} title="Could not save" message=${err} />`}
    ${saved && html`<div role="status" class="flex items-center gap-3 rounded-lg border border-line px-3 py-2">
      <span class="flex-1">Saved. Its open tabs keep the old settings until it restarts.</span>
      <${Button} busy=${busy === 'restart'} disabled=${!!busy} onClick=${restart}>Restart now</${Button}>
    </div>`}
    <div class="flex justify-end">
      <${Button} kind="primary" type="submit" busy=${busy === 'save'} disabled=${!!busy}>Save</${Button}>
    </div>
  </form>`;
}

// HeaderRules is the ModHeader-style table: on/off, where, action, name,
// value, and the URLs it applies to.
function HeaderRules({ rows, onChange }) {
  const set = (i, k, v) => onChange(rows.map((r, j) => (j === i ? { ...r, [k]: v } : r)));
  const pick = (opts) => opts.map(([value, text]) => ({ value, text }));
  return html`<div class="flex flex-col gap-2">
    ${!rows.length && html`<p class="text-xs text-faint">No header changes.</p>`}
    ${rows.map((r, i) => html`<div key=${i} class="flex flex-wrap items-center gap-2 rounded-lg border border-line p-2">
      <${Toggle} checked=${r.on} label=${`Header ${i + 1} on`} onChange=${(v) => set(i, 'on', v)} />
      <${Select} dense label=${`Header ${i + 1} where`} value=${r.where} onChange=${(v) => set(i, 'where', v)}
        options=${pick([['request', 'Request'], ['response', 'Response']])} />
      <${Select} dense label=${`Header ${i + 1} action`} value=${r.action} onChange=${(v) => set(i, 'action', v)}
        options=${pick([['set', 'Set'], ['add', 'Add'], ['remove', 'Remove']])} />
      <input class=${cx(inputCls, 'font-mono w-36')} aria-label=${`Header ${i + 1} name`} placeholder="X-Header" value=${r.name} onInput=${(e) => set(i, 'name', e.target.value)} />
      <input class=${cx(inputCls, 'font-mono flex-1 min-w-40')} aria-label=${`Header ${i + 1} value`} placeholder=${r.action === 'remove' ? 'Not used' : 'Value'}
        disabled=${r.action === 'remove'} value=${r.value} onInput=${(e) => set(i, 'value', e.target.value)} />
      <input class=${cx(inputCls, 'font-mono flex-1 min-w-40')} aria-label=${`Header ${i + 1} URLs`} placeholder="All sites — or e.g. https://api.example.com/**"
        value=${r.pattern} onInput=${(e) => set(i, 'pattern', e.target.value)} />
      <${IconButton} icon="x" size=${13} label=${`Remove header ${i + 1}`} class="size-8 shrink-0" onClick=${() => onChange(rows.filter((_, j) => j !== i))} />
    </div>`)}
    <button type="button" class="self-start text-xs text-accent" onClick=${() => onChange([...rows, emptyHeader()])}>+ Add header</button>
  </div>`;
}

// ImportDialog imports a profile from a browser on this computer, or from a
// folder; with refresh it replaces an imported profile's data from its source.
function ImportDialog({ refresh, names, onClose, onDone }) {
  const [src, setSrc] = useState({ status: refresh ? 'skip' : 'loading', items: [] });
  const [pick, setPick] = useState(refresh ? { key: 'refresh' } : null); // { key: 'folder' } or a source
  const [folder, setFolder] = useState({ kind: 'chromium', path: '', profile: 'Default' });
  const [name, setName] = useState(refresh ? refresh.name : '');
  const [replace, setReplace] = useState(!!refresh);
  const [phase, setPhase] = useState(refresh ? 'busy' : 'pick'); // pick | busy | done | failed
  const [result, setResult] = useState(null);
  const [err, setErr] = useState('');
  const loadSources = () => {
    setSrc({ status: 'loading', items: [] });
    api.browserImportSources().then((r) => setSrc({ status: 'ready', items: r.data || [] }),
      (e) => setSrc({ status: 'error', items: [], error: errorText(e) }));
  };
  useEffect(() => { if (!refresh) loadSources(); }, []);
  useEffect(() => { if (refresh) run(); }, []);
  const exists = names.includes(name.trim());
  // choose: a source's suggested name; the folder's own, when it is picked.
  const choose = (p) => {
    setPick(p);
    setErr('');
    setReplace(false);
    setName(p.key === 'folder' ? slugProfileName('custom', '', names) : slugProfileName(p.browser, p.label, names));
  };
  const body = () => {
    if (refresh) {
      const s = refresh.settings.source;
      return { name: refresh.name, kind: s.kind, browser: s.browser === 'firefox' || s.browser === 'custom' ? '' : s.browser,
        userDataDir: s.userDataDir, profile: s.profile || '', replace: true };
    }
    if (pick.key === 'folder') {
      return { name: name.trim(), kind: folder.kind, browser: '', userDataDir: folder.path.trim(),
        profile: folder.kind === 'chromium' ? folder.profile.trim() || 'Default' : '', replace };
    }
    return { name: name.trim(), kind: pick.kind, browser: pick.kind === 'chromium' ? pick.browser : '', userDataDir: pick.userDataDir,
      profile: pick.profile || '', replace };
  };
  const run = async () => {
    setPhase('busy'); setErr('');
    const sent = body();
    try { const r = await api.importBrowserProfile(sent); setResult({ ...r.data, kind: sent.kind }); setPhase('done'); }
    catch (e) { setErr(errorText(e)); setPhase('failed'); }
  };
  const ready = !!pick && validProfileName(name.trim()) && (!exists || replace)
    && (pick.key !== 'folder' || !!folder.path.trim());
  const busy = phase === 'busy';
  const explain = (kind, running, label) => html`<p class="text-xs text-muted">
    ${kind === 'firefox'
      ? 'Only cookies come over. Sites that tie a login to the browser may ask you to sign in again.'
      : 'Copies cookies, saved site data and extensions’ data into a new profile. Your browser is not changed. It is a snapshot — use Refresh from source later to update it.'}
    ${running && html`<span class="block mt-1 text-warn">${label} is open — the copy is taken as it is right now.</span>`}
  </p>`;
  const groups = {};
  for (const s of src.items) (groups[s.browser] ||= []).push(s);
  const title = refresh ? `Refresh ${refresh.name}` : 'Import a browser profile';
  const sourceCard = (s) => {
    const chosen = pick && pick !== 'folder' && pick.userDataDir === s.userDataDir && pick.profile === s.profile;
    return html`<button key=${s.userDataDir + '|' + s.profile} type="button" role="radio" aria-checked=${!!chosen}
      class=${cx('w-full flex items-center gap-3 rounded-lg border px-3 py-2 text-left', chosen ? 'border-accent bg-accent/10' : 'border-line hover:bg-hover')}
      onClick=${() => choose({ ...s, key: 'source' })}>
      <span class=${cx('size-3 rounded-full border shrink-0', chosen ? 'border-accent bg-accent' : 'border-line')}></span>
      <span class="flex-1 min-w-0">
        <span class="block text-[13px] truncate">${s.label}</span>
        <span class="block text-xs text-muted truncate font-mono">${s.userDataDir}</span>
      </span>
      ${s.running && html`<span class="text-[11px] text-warn border border-line rounded px-1.5 shrink-0">open now</span>`}
      ${s.kind === 'chromium' && !s.exec && html`<span class="text-[11px] text-faint shrink-0">browser not installed here</span>`}
    </button>`;
  };
  return html`<${Dialog} open=${true} onClose=${() => { if (!busy) onClose(); }} title=${title}
    footer=${phase === 'done' ? html`<${Button} kind="primary" onClick=${() => { onDone(); onClose(); }}>Done</${Button}>`
      : phase === 'failed' ? html`<${Button} kind="ghost" onClick=${onClose}>Close</${Button}>
        <${Button} onClick=${() => (refresh ? run() : setPhase('pick'))}>${refresh ? 'Try again' : 'Back'}</${Button}>`
      : busy ? null
      : html`<${Button} kind="ghost" onClick=${onClose}>Cancel</${Button}>
        <${Button} kind="primary" disabled=${!ready} onClick=${run}>Import</${Button}>`}>
    <div class="flex flex-col gap-4 text-[13px]">
      ${phase === 'busy' && html`<div class="flex items-center gap-3 text-muted" role="status"><${Spinner} size=${14} />
        <span>${refresh ? 'Copying again… large profiles can take a minute' : 'Copying… large profiles can take a minute'}</span></div>`}
      ${phase === 'failed' && html`<${ErrorBlock} title="The import did not finish" message=${err} />`}
      ${phase === 'done' && result && html`<div class="flex flex-col gap-2">
        <p class="text-[15px] font-medium">${refresh ? 'Refreshed' : 'Imported'} ${result.profile.name}</p>
        <p class="text-muted">${result.kind === 'firefox'
          ? `${result.cookies || 0} cookies${result.skipped ? `, ${result.skipped} skipped` : ''}`
          : `${bytesText(result.copiedBytes)} copied`}</p>
        ${result.warnings?.length ? html`<ul class="list-disc pl-5 text-warn text-xs flex flex-col gap-1">${result.warnings.map((w) => html`<li key=${w}>${w}</li>`)}</ul>` : null}
      </div>`}
      ${phase === 'pick' && !refresh && html`
        ${src.status === 'loading' && html`<div class="flex items-center gap-2 text-muted"><${Spinner} size=${12} /> Looking for browsers on this computer…</div>`}
        ${src.status === 'error' && html`<${ErrorBlock} title="Could not look for browsers" message=${src.error} onRetry=${loadSources} />`}
        ${src.status === 'ready' && !src.items.length && html`<p class="text-muted">No Chrome, Brave, Edge, Chromium, Vivaldi, Opera, or Firefox profiles found.</p>`}
        ${src.status === 'ready' && Object.keys(groups).map((b) => html`<div key=${b} class="flex flex-col gap-1.5" role="radiogroup" aria-label=${browserLabel(b)}>
          <span class="text-xs text-muted">${browserLabel(b)}</span>
          ${groups[b].map(sourceCard)}
        </div>`)}
        <div class="flex flex-col gap-2 rounded-lg border border-line p-3">
          <span class="text-muted">From a folder…</span>
          <div class="grid gap-2 sm:grid-cols-[10rem_1fr]">
            <${Select} dense label="Folder kind" value=${folder.kind} onChange=${(v) => setFolder((x) => ({ ...x, kind: v }))}
              options=${[{ value: 'chromium', text: 'Chromium-based' }, { value: 'firefox', text: 'Firefox' }]} />
            <input class=${cx(inputCls, 'font-mono')} aria-label="Folder path" placeholder="/home/you/.config/BraveSoftware/Brave-Browser"
              value=${folder.path} onFocus=${() => pick?.key !== 'folder' && choose({ key: 'folder' })}
              onInput=${(e) => { setFolder((x) => ({ ...x, path: e.target.value })); if (pick?.key !== 'folder') choose({ key: 'folder' }); }} />
            ${folder.kind === 'chromium' && html`<input class=${cx(inputCls, 'font-mono sm:col-span-2')} aria-label="Profile folder" placeholder="Default"
              value=${folder.profile} onInput=${(e) => setFolder((x) => ({ ...x, profile: e.target.value }))} />`}
          </div>
          <span class="text-xs text-faint">Also works for the data folders of Electron apps.</span>
        </div>
        ${pick && html`<div class="flex flex-col gap-3 border-t border-line pt-3">
          ${pick.key === 'folder' ? explain(folder.kind, false) : explain(pick.kind, pick.running, browserLabel(pick.browser))}
          <label class="flex flex-col gap-1.5"><span class="text-muted">Profile name</span>
            <input class=${cx(inputCls, 'font-mono')} aria-label="Profile name" value=${name} onInput=${(e) => { setName(e.target.value); setReplace(false); }} />
            ${name && !validProfileName(name.trim()) && html`<span class="text-xs text-bad">Use 1 to 32 lowercase letters, digits, - or _.</span>`}</label>
          ${exists && html`<${Checkbox} checked=${replace} onChange=${setReplace}>Replace the existing profile ${name.trim()}; its cookies and site data are cleared first</${Checkbox}>`}
        </div>`}
      `}
    </div>
  </${Dialog}>`;
}
