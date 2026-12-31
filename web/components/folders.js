// FolderBrowser: a directory-only browser over /api/fs/browse, used to
// pick a room's working directory and a project's folders. Its caller names
// the scroll owner: scroll="panel" inside a popover, where the listing fills
// the space between the header and footer and scrolls itself, so the footer
// sits at the panel's bottom; scroll="list" inside a dialog body, where the
// list has a height cap and scrolls itself. There is no default.
import { html, useEffect, useLayoutEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { drivesAbove } from '../lib/place.js';
import { Icon } from './icons.js';
import { cx, Checkbox, Spinner, ErrorBlock } from './ui.js';

export function FolderBrowser({ start = '', title = 'Folder', pickLabel = 'Use this folder', onPick, onCancel, onWorkspace, scroll }) {
  const [dir, setDir] = useState({ status: 'idle' });
  const [showHidden, setShowHidden] = useState(false);
  const [pathText, setPathText] = useState('');
  const [drives, setDrives] = useState(false);
  const [workspacePending, setWorkspacePending] = useState('');
  const [workspaceError, setWorkspaceError] = useState('');
  const req = useRef(0);
  const workspaceReq = useRef('');
  const list = useRef();
  const browse = async (path) => {
    setDrives(false);
    const n = ++req.current;
    workspaceReq.current = '';
    setWorkspacePending('');
    setWorkspaceError('');
    setDir((d) => ({ ...d, status: 'loading' }));
    try {
      const r = await api.browse(path, { workspaceFiles: !!onWorkspace });
      if (n !== req.current) return null;
      setDir({ status: 'ready', ...r });
      setPathText(r.path);
      return r.path;
    } catch (err) {
      if (n === req.current) setDir((d) => ({ ...d, status: 'error', error: errorText(err), notFound: err.status === 404 }));
      return null;
    }
  };
  useEffect(() => { browse(start); }, []);
  // A navigation or unmount retires every in-flight read: a late workspace
  // answer must not mutate a picker the owner has already left.
  useEffect(() => () => { req.current++; workspaceReq.current = ''; }, []);
  const importWorkspace = async (path) => {
    if (!onWorkspace || workspaceReq.current) return;
    workspaceReq.current = path;
    const n = req.current;
    setWorkspacePending(path);
    setWorkspaceError('');
    try {
      const result = await api.readCodeWorkspace(path);
      if (n !== req.current) return;
      await onWorkspace(result, path);
      if (n === req.current) {
        workspaceReq.current = '';
        setWorkspacePending('');
      }
    } catch (err) {
      if (n === req.current) {
        workspaceReq.current = '';
        setWorkspacePending('');
        setWorkspaceError(errorText(err));
      }
    }
  };
  // The pick button commits typed text first: a path the owner typed but has
  // not navigated to yet is browsed, and only a folder that lists picks. A
  // failed browse leaves the error on screen instead of picking the old one.
  const pick = async () => {
    if (pathText !== (dir.path || '')) {
      const p = await browse(pathText);
      if (p) onPick(p);
      return;
    }
    onPick(dir.path);
  };
  // A new listing starts at its top of the region that scrolls it: the list
  // in both modes.
  useLayoutEffect(() => {
    if (list.current) list.current.scrollTop = 0;
  }, [dir.path]);
  if (scroll !== 'panel' && scroll !== 'list') throw new Error('FolderBrowser: scroll must be "panel" or "list"');
  const entries = (dir.entries || []).filter((e) => showHidden || !e.hidden);
  return html`<div class=${cx('flex flex-col min-h-0', scroll === 'panel' && 'flex-1')}>
    <div class="px-3 pt-2.5 pb-2 border-b border-line flex flex-col gap-2 shrink-0">
      <div class="flex items-center justify-between">
        <span class="text-faint text-xs">${title}</span>
        <${Checkbox} checked=${showHidden} onChange=${setShowHidden} class="text-xs text-faint">Hidden</${Checkbox}>
      </div>
      <div class="flex items-center gap-1">
        <button type="button" disabled=${drives || (!dir.parent && !drivesAbove(dir)) || dir.status === 'loading' || !!workspacePending}
          onClick=${() => { if (!dir.parent && drivesAbove(dir)) { setDrives(true); setPathText(''); } else browse(dir.parent); }} title="Parent folder" aria-label="Parent folder"
          class="size-7 inline-flex items-center justify-center rounded-md text-muted hover:bg-hover hover:text-fg disabled:opacity-30"><${Icon} name="folderUp" size=${15} /></button>
        <${PathInput} value=${pathText} shown=${drives ? '' : (dir.path || '')} onChange=${setPathText} onGo=${browse} placeholder=${drives ? 'Drives' : undefined} />
      </div>
    </div>
    <div ref=${list} class=${cx('py-1', scroll === 'panel' ? 'flex-1 min-h-0 overflow-y-auto' : 'flex-1 min-h-0 max-h-[min(18rem,34dvh)] overflow-y-auto')}>
      ${drives && (dir.roots || []).map((r) => html`<button key=${r.path} type="button" onClick=${() => browse(r.path)}
        class="w-full flex items-center gap-2 px-3 h-8 text-left hover:bg-hover">
        <${Icon} name="folder" size=${15} class="text-faint" /><span class="truncate">${r.name}</span>
      </button>`)}
      ${!drives && dir.status === 'loading' && !dir.entries && html`<div class="flex items-center gap-2 px-3 py-3 text-muted"><${Spinner} /> Reading folder…</div>`}
      ${!drives && dir.status === 'error' && html`<div class="p-2"><${ErrorBlock} title=${dir.notFound ? 'Folder not found' : 'Cannot open folder'} message=${dir.error} onRetry=${() => browse(dir.notFound ? '' : dir.path || '')} /></div>`}
      ${!drives && dir.status !== 'error' && dir.entries && !entries.length && html`<div class="px-3 py-3 text-faint">${onWorkspace ? 'No subfolders or workspace files here.' : 'No subfolders here.'}</div>`}
      ${!drives && workspaceError && html`<div class="p-2"><${ErrorBlock} title="Could not import workspace" message=${workspaceError} /></div>`}
      ${!drives && dir.status !== 'error' && entries.map((e) => html`<button key=${e.path} type="button" disabled=${!!workspacePending} onClick=${() => (e.workspaceFile ? importWorkspace(e.path) : browse(e.path))}
        class=${cx('w-full flex items-center gap-2 px-3 h-8 text-left hover:bg-hover disabled:opacity-60', dir.status === 'loading' && 'opacity-60', e.hidden && 'text-muted')}>
        <${Icon} name=${e.workspaceFile ? 'file' : 'folder'} size=${15} class="text-faint" /><span class="truncate">${e.name}</span>
        ${workspacePending === e.path && html`<span class="ml-auto"><${Spinner} /></span>`}
      </button>`)}
      ${!drives && dir.truncated && html`<div class="px-3 py-2 text-xs text-faint">Showing the first 1000 ${onWorkspace ? 'folders and workspace files' : 'folders'}.</div>`}
    </div>
    <div class="flex items-center justify-end gap-2 px-3 py-2 border-t border-line shrink-0">
      <button type="button" onClick=${onCancel} class="h-8 px-3 rounded-lg text-muted hover:bg-hover">Cancel</button>
      <button type="button" disabled=${drives || !dir.path || dir.status !== 'ready'} onClick=${pick}
        class="h-8 px-3 rounded-lg bg-primary text-primary-fg font-medium disabled:opacity-50">${pickLabel}</button>
    </div>
  </div>`;
}

// PathInput is the typed folder path both folder views share: Enter and blur
// go to the typed path, Escape puts the shown path back.
export function PathInput({ value, shown, onChange, onGo, class: cls = '', placeholder = '…' }) {
  return html`<input type="text" value=${value} placeholder=${placeholder} aria-label="Folder path" autocomplete="off" spellcheck=${false}
    class=${cx('flex-1 min-w-0 h-7 px-1.5 rounded-md bg-raised border border-line font-mono text-xs text-fg outline-none focus:border-accent', cls)}
    onInput=${(e) => onChange(e.target.value)}
    onKeyDown=${(e) => {
      if (e.key === 'Enter') onGo(value);
      // Escape restores the typed path, not the popover: the
      // default is canceled so a top-layer popover stays open,
      // and the event stops so flow-mode dismiss skips it.
      else if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); onChange(shown); }
    }}
    onBlur=${() => { if (value !== shown) onGo(value); }} />`;
}
