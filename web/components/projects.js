// Projects: named groups of threads that work on the same folders. The
// first folder is the primary one — every thread in the project works
// there; agents may also reach the others.
import { html, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, toast, state, emit, askConfirm } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { loadProjects, loadConversations, newThreadIn } from '../lib/chat.js';
import { Icon } from './icons.js';
import { cx, Button, Dialog, ErrorBlock, Field, TextArea, TextInput, Toggle } from './ui.js';
import { EnhanceButton } from './enhance.js';
import { FolderBrowser } from './folders.js';
import { LOCAL_MODELS_HINT, LOCAL_MODELS_SIDES, LOCAL_MODELS_NO_LOCAL } from '../lib/disclosures.js';

// The instructions field is the shared multiline box:
// grows from six rows to a ceiling and is resized by the owner, never fixed.
const base = (p) => (p ? p.replace(/[\\/]+$/, '').split(/[\\/]/).pop() || p : '');
// ProjectInstructionsMax mirrors the server's cap (aggregate.ProjectInstructionsMax).
const INSTRUCTIONS_MAX = 16 * 1024;
// byteLength counts what the server counts: the UTF-8 bytes as written.
const byteLength = (s) => new TextEncoder().encode(s).length;
// fmtKB is the counter's number: whole kilobytes, rounded up, so a value that
// only just passes the cap reads as the next whole one.
const fmtKB = (n) => String(Math.ceil(n / 1024));

// editProject opens the project editor over whatever view is showing:
// { isNew: true } for a new project, or a project to edit. Projects are
// part of the thread list, not of Settings, so the editor has no page.
export function editProject(project) {
  state.projectEdit = project;
  emit();
}

// ProjectEditor hosts the editor once for the whole app.
export function ProjectEditor() {
  const s = useStore();
  const p = s.projectEdit;
  // An edit follows the stored project, so a reload elsewhere shows here.
  const project = p && !p.isNew ? s.projects.items.find((x) => x.id === p.id) || p : p;
  const close = () => editProject(null);
  return html`<${ProjectDialog} key=${p ? (p.isNew ? 'new' : p.id) : 'none'} project=${project} onClose=${close} />`;
}

import { hasLocalTextModel } from '../lib/models.js';

export function ProjectDialog({ project, onClose }) {
  const open = !!project;
  const isNew = !!project?.isNew;
  const s = useStore();
  const [name, setName] = useState(project?.name || '');
  const [folders, setFolders] = useState(project?.folders || []);
  const [instructions, setInstructions] = useState(project?.instructions || '');
  const [pinned, setPinned] = useState(!!project?.pinned);
  const [memoryGlobal, setMemoryGlobal] = useState(project?.memoryGlobalEnabled !== false);
  const [memoryProject, setMemoryProject] = useState(project?.memoryProjectEnabled !== false);
  const [localOnly, setLocalOnly] = useState(!!project?.localModelsOnly);
  const [browsing, setBrowsing] = useState(isNew);
  const [busy, setBusy] = useState('');
  const [err, setErr] = useState('');
  const [conflict, setConflict] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [workspaceSkipped, setWorkspaceSkipped] = useState([]);
  const [workspaceSave, setWorkspaceSave] = useState(null);
  const [workspaceSaveErr, setWorkspaceSaveErr] = useState('');
  const instructionsArea = useRef(null);
  const added = isNew ? folders : folders.filter((f) => !(project?.folders || []).includes(f));
  const size = byteLength(instructions);
  const over = size > INSTRUCTIONS_MAX;
  // The counter appears only as the cap comes into view, so a short
  // instruction is not framed as a budget to fill.
  const nearCap = size >= INSTRUCTIONS_MAX * 0.8;
  // Dirty compares what a save would write — the name is saved trimmed, the
  // folders in order, and the text exactly as typed.
  const dirty = !isNew && (name.trim() !== (project?.name || '')
    || folders.join('\n') !== (project?.folders || []).join('\n')
    || pinned !== !!project?.pinned
    || instructions !== (project?.instructions || '')
    || memoryGlobal !== (project?.memoryGlobalEnabled !== false)
    || memoryProject !== (project?.memoryProjectEnabled !== false)
    || localOnly !== !!project?.localModelsOnly);

  const save = async () => {
    setBusy('save'); setErr(''); setConflict(false);
    try {
      // A full edit always carries the instructions: the field is the whole
      // of them, so leaving it out of the document would clear them.
      const doc = {
        name: name.trim(), folders, pinned, instructions,
        memoryGlobalEnabled: memoryGlobal, memoryProjectEnabled: memoryProject, localModelsOnly: localOnly,
      };
      const saved = isNew ? await api.createProject(doc) : await api.updateProject(project.id, { ...doc, updatedAt: project.updatedAt });
      await loadProjects();
      onClose();
      if (isNew) newThreadIn(saved.id);
    } catch (e) {
      if (e?.status === 409) {
        // Someone saved this project after this editor opened: keep the
        // draft and re-read the projects so the next Save carries the
        // fresh updatedAt instead of failing on the old one again.
        setConflict(true);
        await loadProjects();
      } else { setErr(errorText(e)); }
    }
    setBusy('');
  };
  const remove = async () => {
    setBusy('delete'); setErr('');
    try {
      const r = await api.deleteProject(project.id);
      await Promise.all([loadProjects(), loadConversations()]);
      toast(`Removed ${project.name}. ${r.released.length} ${r.released.length === 1 ? 'thread was' : 'threads were'} kept outside any project.`,
        'info', 12000, { label: 'Undo', run: () => restoreProject(project, r.released) });
      onClose();
    } catch (e) { setErr(errorText(e)); setConfirmDelete(false); }
    setBusy('');
  };
  const move = (i, to) => setFolders((fs) => { const n = fs.slice(); const [f] = n.splice(i, 1); n.splice(to, 0, f); return n; });

  const importWorkspace = (result) => {
    setFolders((fs) => [...new Set([...fs, ...result.folders])]);
    const p = result.nusashell;
    if (p?.name !== undefined) setName(p.name);
    if (p?.instructions !== undefined) setInstructions(p.instructions);
    if (p?.pinned !== undefined) setPinned(p.pinned);
    if (p?.memoryGlobalEnabled !== undefined) setMemoryGlobal(p.memoryGlobalEnabled);
    if (p?.memoryProjectEnabled !== undefined) setMemoryProject(p.memoryProjectEnabled);
    if (p?.localModelsOnly !== undefined) setLocalOnly(p.localModelsOnly);
    setWorkspaceSkipped(result.skipped || []);
    setBrowsing(false);
  };

  const workspaceFileName = () => `${(name.trim() || base(folders[0]) || 'project').replace(/[\\/]+/g, '-')}.code-workspace`;
  const saveWorkspaceFile = async () => {
    if (!workspaceSave?.dir || busy) return;
    setBusy('workspace');
    setWorkspaceSaveErr('');
    const body = {
      dir: workspaceSave.dir,
      name: workspaceSave.name.trim(),
      folders,
      nusashell: {
        name: name.trim(), instructions, pinned,
        memoryGlobalEnabled: memoryGlobal, memoryProjectEnabled: memoryProject, localModelsOnly: localOnly,
      },
    };
    try {
      let out;
      try {
        out = await api.writeCodeWorkspace(body);
      } catch (e) {
        if (e?.status !== 409 || e.code !== 'name_exists' || !e.data?.digest) throw e;
        const yes = await askConfirm({ title: 'Replace workspace file?', body: workspaceSave.name.trim(), confirm: 'Replace', danger: true });
        if (!yes) return;
        out = await api.writeCodeWorkspace({ ...body, digest: e.data.digest });
      }
      toast(`Saved workspace file ${out.path}.`);
      setWorkspaceSave(null);
    } catch (e) {
      setWorkspaceSaveErr(errorText(e));
    } finally {
      setBusy('');
    }
  };

  return html`<${Dialog} open=${open} onClose=${() => !busy && onClose()} title=${isNew ? 'New project' : `Edit ${project?.name || ''}`}
    footer=${html`
      ${!isNew && (confirmDelete
        ? html`<span class="mr-auto flex items-center gap-2 text-sm">Delete this project?
            <${Button} kind="danger" busy=${busy === 'delete'} onClick=${remove}>Delete</${Button}>
            <${Button} kind="ghost" onClick=${() => setConfirmDelete(false)}>Keep</${Button}></span>`
        : html`<${Button} kind="danger" class="mr-auto" disabled=${!!busy} onClick=${() => setConfirmDelete(true)}>Delete</${Button}>`)}
      ${dirty && !busy && html`<span class="text-xs text-muted">Unsaved changes</span>`}
      <${Button} kind="ghost" disabled=${!!busy} onClick=${onClose}>Cancel</${Button}>
      <${Button} kind="primary" busy=${busy === 'save'} disabled=${!folders.length || !!busy || over} onClick=${save}>${isNew ? 'Create project' : 'Save'}</${Button}>`}>
    <form noValidate class="flex flex-col gap-4" onSubmit=${(e) => { e.preventDefault(); if (folders.length && !over && !busy) save(); }}>
      ${conflict && html`<${ErrorBlock} title="Changed elsewhere" message="Someone saved this project after you opened it. Your draft is still here — Save again to replace their version, or Cancel to keep theirs." />`}
      ${err && html`<${ErrorBlock} title="Could not save" message=${err} />`}
      <${Field} label="Name">
        <${TextInput} value=${name} onInput=${(e) => setName(e.target.value)} placeholder=${base(folders[0]) || 'Defaults to the primary folder’s name'} />
      </${Field}>
      <div class="flex flex-col gap-1.5 text-sm">
        <span class="text-muted">Folders</span>
        ${folders.length > 0 && html`<div class="rounded-lg border border-line divide-y divide-line">
          ${folders.map((f, i) => html`<div key=${f} class="flex items-center gap-2 px-3 py-1.5">
            <${Icon} name="folder" size=${15} class=${i === 0 ? 'text-accent' : 'text-faint'} />
            <span class="flex-1 min-w-0 flex flex-col" title=${f}>
              <span class="truncate">${base(f)}</span>
              <span class="truncate font-mono text-2xs text-faint" dir="rtl"><bdi>${f}</bdi></span>
            </span>
            ${i === 0
              ? html`<span class="text-2xs text-accent">primary</span>`
              : html`<button type="button" class="text-2xs text-muted hover:text-fg" onClick=${() => move(i, 0)}>Make primary</button>`}
            <button type="button" aria-label=${'Remove ' + f} title="Remove folder" class="size-7 inline-flex items-center justify-center rounded-md text-muted hover:bg-hover hover:text-bad"
              onClick=${() => setFolders((fs) => fs.filter((x) => x !== f))}><${Icon} name="x" size=${14} /></button>
          </div>`)}
        </div>`}
        ${browsing
          ? html`<div class="rounded-lg border border-line bg-panel">
              <${FolderBrowser} scroll="list" start=${folders[folders.length - 1] || ''} title="Add a folder" pickLabel="Add folder"
                onWorkspace=${importWorkspace}
                onPick=${(p) => { setFolders((fs) => (fs.includes(p) ? fs : [...fs, p])); setBrowsing(false); }} onCancel=${() => setBrowsing(false)} />
            </div>`
          : html`<div class="flex flex-wrap items-center gap-2">
              <${Button} onClick=${() => { setWorkspaceSave(null); setBrowsing(true); }}><${Icon} name="plus" size=${14} /> Add folder</${Button}>
              <${Button} disabled=${!folders.length || over || !!busy} onClick=${() => { setBrowsing(false); setWorkspaceSaveErr(''); setWorkspaceSave({ dir: '', name: workspaceFileName() }); }}><${Icon} name="file" size=${14} /> Save workspace</${Button}>
            </div>`}
        ${workspaceSkipped.length > 0 && html`<p class="text-xs text-warn">Skipped: ${workspaceSkipped.join(', ')}</p>`}
        ${added.length > 0 && html`<p class="text-xs text-warn">Threads in this project — and the agents they run — will be able to read and change files in ${added.length === 1 ? 'this folder' : 'these folders'}.</p>`}
      </div>
      ${workspaceSave && html`<div class="rounded-lg border border-line bg-panel text-sm">
        ${!workspaceSave.dir
          ? html`<${FolderBrowser} scroll="list" start=${folders[0] || ''} title="Save workspace in" pickLabel="Choose folder"
              onPick=${(p) => setWorkspaceSave((w) => ({ ...w, dir: p }))} onCancel=${() => setWorkspaceSave(null)} />`
          : html`<div class="flex flex-col gap-3 p-3">
              <div class="min-w-0">
                <div class="text-muted">Save workspace</div>
                <div class="truncate font-mono text-xs text-faint" title=${workspaceSave.dir}>${workspaceSave.dir}</div>
              </div>
              <${Field} label="File name" error=${workspaceSaveErr || undefined}>
                <${TextInput} value=${workspaceSave.name} disabled=${busy === 'workspace'} onInput=${(e) => setWorkspaceSave((w) => ({ ...w, name: e.target.value }))} />
              </${Field}>
              <div class="flex flex-wrap items-center justify-end gap-2">
                <${Button} kind="ghost" disabled=${busy === 'workspace'} onClick=${() => setWorkspaceSave(null)}>Cancel</${Button}>
                <${Button} kind="primary" busy=${busy === 'workspace'} disabled=${!workspaceSave.name.trim()} onClick=${saveWorkspaceFile}>Save workspace</${Button}>
              </div>
            </div>`}
      </div>`}
      <div class="flex flex-col gap-1.5 text-sm">
        <${Field} label="Instructions">
          <${TextArea} inputRef=${instructionsArea} class="min-h-28 max-h-80" rows="6" value=${instructions} disabled=${!!busy}
                      onInput=${(e) => setInstructions(e.target.value)}
                      placeholder='Optional — e.g. "Answer in Indonesian. Run make check before saying a change is done."'></${TextArea}>
        </${Field}>
        <${EnhanceButton} key=${isNew ? 'new' : project?.id} kind="project" id=${isNew ? undefined : project?.id} name=${name.trim()} value=${instructions}
          onChange=${setInstructions} field=${instructionsArea} disabled=${!!busy} projectId=${isNew ? undefined : project?.id} />
        <span class="text-xs text-muted">Every thread in this project follows these from its next turn. Your message in a thread and NusaShell's access rules still come first.</span>
        ${nearCap && html`<span class=${cx('text-xs text-right tabular-nums', over ? 'text-bad' : 'text-faint')}>${fmtKB(size)} / 16 KB${over ? ' · Too long — trim to 16 KB to save.' : ''}</span>`}
      </div>
      <div class="flex flex-col gap-3 text-sm">
        <div class="flex items-center justify-between gap-3">
          <div><div>Enable global memory</div><div class="text-xs text-muted">Agents in this project can use global-scope memories shared across projects.</div></div>
          <${Toggle} checked=${memoryGlobal} onChange=${setMemoryGlobal} label="Enable global memory" disabled=${!!busy} />
        </div>
        <div class="flex items-center justify-between gap-3">
          <div><div>Enable project memory</div><div class="text-xs text-muted">Agents in this project can use project-scope memories shared by its threads.</div></div>
          <${Toggle} checked=${memoryProject} onChange=${setMemoryProject} label="Enable project memory" disabled=${!!busy} />
        </div>
        <p class="text-xs text-muted -mt-1">Turning a scope off does not delete its saved memories; agents cannot use that scope here until it is on again.</p>
      </div>
      <div class="flex flex-col gap-1.5 text-sm">
        <div class="flex items-center justify-between gap-3">
          <div><div>Local models only</div><div class="text-xs text-muted">${LOCAL_MODELS_HINT}</div></div>
          <${Toggle} checked=${localOnly} onChange=${setLocalOnly} label="Local models only" disabled=${!!busy} />
        </div>
        ${localOnly && html`<div class="flex flex-col gap-1">
          <p class="text-xs text-muted">${LOCAL_MODELS_SIDES}</p>
          ${!hasLocalTextModel(s) && html`<p class="text-xs text-warn">${LOCAL_MODELS_NO_LOCAL}</p>`}
        </div>`}
      </div>
      <div class="flex items-center justify-between text-sm">
        <div><div>Pin to the top</div><div class="text-xs text-muted">Pinned projects lead the sidebar.</div></div>
        <${Toggle} checked=${pinned} onChange=${setPinned} label="Pin project" disabled=${!!busy} />
      </div>
    </form>
  </${Dialog}>`;
}

// restoreProject undoes a delete: the project comes back under its id with
// the threads the delete released, except ones moved or deleted since.
async function restoreProject(project, released) {
  try {
    const r = await api.restoreProject(project.id, {
      name: project.name, folders: project.folders, instructions: project.instructions || '', pinned: !!project.pinned,
      memoryGlobalEnabled: project.memoryGlobalEnabled !== false, memoryProjectEnabled: project.memoryProjectEnabled !== false,
      localModelsOnly: !!project.localModelsOnly, released,
    });
    await Promise.all([loadProjects(), loadConversations()]);
    const left = released.length - r.rejoined.length;
    if (left) toast(`Restored ${project.name}. ${left} ${left === 1 ? 'thread' : 'threads'} had moved and stayed put.`);
  } catch (e) { toast(`Could not restore ${project.name}: ${errorText(e)}`, 'error'); }
}
