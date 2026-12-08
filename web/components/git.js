// The Git tab of a thread's side pane: the source control of the folders the
// thread works in. The server answers which folders git serves, one reading
// per repository, and every operation's fresh reading — the pane renders those
// answers and never guesses a state. A path is only operable while the reading
// holds it, so a move the pane did not see is refused by the server, not by a
// rule copied here.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { askConfirm, toast } from '../lib/store.js';
import { changeBadge, changeDeleted, changeName, changeTone, commitBlock, repoChoices, splitChanges, useGitRepos } from '../lib/git.js';
import { diffSides } from '../lib/gitdiff.js';
import { Icon } from './icons.js';
import { cx, Button, IconButton, Spinner, ErrorBlock, Dialog } from './ui.js';
import { RootPicker } from './pickers.js';

// revealCls keeps an action out of the way until the pointer rests on its row
// or the keyboard reaches it; a touch screen has no hover, so there the
// actions simply stay visible.
const revealCls = 'transition-opacity pointer-fine:opacity-0 pointer-fine:group-hover:opacity-100 pointer-fine:group-focus-within:opacity-100';

const baseName = (path) => String(path || '').replace(/\/+$/, '').split('/').pop() || path;

// lastLine is the line of git's own output worth a toast: the verdict git
// writes last ("Already up to date.", "To /path", "Everything up-to-date").
function lastLine(output) {
  const lines = String(output || '').trim().split('\n').map((l) => l.trim()).filter(Boolean);
  return lines.length ? lines[lines.length - 1] : '';
}

// TransferButton is Pull or Push: a plain icon button, or — when the reading
// says the branch is behind or ahead — the same button with the count inside
// it, and a label that says what the count means.
function TransferButton({ kind, count, busy, onClick }) {
  const pull = kind === 'pull';
  const name = pull ? 'Pull' : 'Push';
  const label = count ? name + ' ' + count + (count === 1 ? ' commit' : ' commits') : name;
  return html`<button type="button" title=${label} aria-label=${label} onClick=${onClick} disabled=${busy}
    class=${cx('inline-flex items-center justify-center rounded-md text-muted hover:bg-hover hover:text-fg disabled:opacity-40 disabled:hover:bg-transparent transition-colors',
      count ? 'h-7 gap-0.5 px-1.5' : 'size-7')}>
    <${Icon} name=${pull ? 'arrowDown' : 'arrowUp'} size=${14} />
    ${count ? html`<span class="text-[11px] font-mono leading-none">${count}</span>` : null}
  </button>`;
}

export function GitPane({ place }) {
  const repos = useGitRepos(place);
  const available = repoChoices(repos.roots);
  const [root, setRoot] = useState('');
  const [view, setView] = useState({ status: 'idle', key: '', data: null, error: null });
  const [message, setMessage] = useState('');
  const [op, setOp] = useState(null);
  const [note, setNote] = useState(null);
  const [diff, setDiff] = useState(null);
  const box = useRef(null);
  const noteBox = useRef(null);
  const gen = useRef(0);
  const keyRef = useRef('');

  // git's verdict is the last thing it prints, so a long message shows its end
  // when it appears instead of its first hint.
  useEffect(() => {
    if (noteBox.current) noteBox.current.scrollTop = noteBox.current.scrollHeight;
  }, [note]);

  // grow keeps the message box as tall as its text, up to six lines: a
  // generated message usually carries a body, and clipping it would hide the
  // very thing the owner is asked to review.
  const grow = () => {
    const el = box.current;
    if (!el) return;
    el.style.height = 'auto';
    el.style.height = Math.min(el.scrollHeight || 0, 132) + 'px';
  };

  // The default repository is the place's primary folder when git serves it,
  // else the first one that is served — the server lists roots primary first.
  // It is derived, not stored, so the pane never paints a frame without a
  // folder while a keystroke's worth of state settles; a pick replaces it.
  const active = available.some((r) => r.path === root) ? root : available[0]?.path || '';
  const key = JSON.stringify([place, active]);
  keyRef.current = key;
  const load = async () => {
    const wanted = active;
    if (!wanted) { setView({ status: 'idle', key: '', data: null, error: null }); return; }
    const n = ++gen.current;
    setView((v) => ({ ...v, status: v.key === key ? v.status : 'loading', key, error: null }));
    try {
      const data = await api.gitStatus(place, wanted);
      if (n === gen.current) setView({ status: 'ready', key, data, error: null });
    } catch (e) {
      if (n === gen.current) setView({ status: 'error', key, data: null, error: errorText(e) });
    }
  };
  useEffect(() => { load(); }, [key]);
  useEffect(() => () => { gen.current++; }, []);

  const reading = view.key === key ? view : { status: 'loading', key, data: null, error: null };
  const status = reading.data;
  const groups = splitChanges(status?.changes);
  const conflicts = groups.changes.filter((c) => c.conflict);
  const busy = !!op;
  const canCommit = !!status && groups.staged.length > 0 && !!message.trim() && !conflicts.length && !busy;
  // block is the reason Commit cannot run, for the tooltip a disabled button
  // cannot show itself; '' while the gate is open.
  const block = commitBlock(status, groups, message);

  // apply takes the reading a mutation answered: the server already re-read
  // the repository after acting, so the pane shows that, not a local guess. A
  // reply for a folder the owner has left is dropped rather than shown under
  // another folder, and a load still in flight is superseded by this reading.
  const apply = (next) => {
    if (!next || key !== keyRef.current) return;
    gen.current++;
    setView({ status: 'ready', key, data: next, error: null });
  };

  const act = async (kind, path, run) => {
    if (busy) return null;
    setOp({ kind, path });
    setNote(null);
    try {
      const res = await run();
      apply(res?.status);
      return res;
    } catch (e) {
      setNote({ kind: 'error', text: errorText(e) });
      return null;
    } finally {
      setOp(null);
    }
  };

  // asStatus wraps an answer that is the reading itself, so every mutation
  // takes the same path through act.
  const asStatus = (answer) => answer.then((status) => ({ status }));
  const stage = (path) => act('stage', path, () => asStatus(api.gitStage(place, { root: active, paths: [path] })));
  const unstage = (path) => act('unstage', path, () => asStatus(api.gitUnstage(place, { root: active, paths: [path] })));
  const stageAll = () => act('stageAll', '', () => asStatus(api.gitStage(place, { root: active, all: true })));
  const unstageAll = () => act('unstageAll', '', () => asStatus(api.gitUnstage(place, { root: active, all: true })));

  const discard = async (change) => {
    if (busy) return;
    const directory = change.untracked && change.path.endsWith('/');
    const yes = change.untracked
      ? await askConfirm({
        title: (directory ? 'Delete untracked folder ' : 'Delete untracked file ') + change.path + '?',
        body: directory ? 'This deletes the folder and everything in it. It cannot be undone.' : 'This deletes the file from disk. It cannot be undone.',
        confirm: 'Delete',
        danger: true,
      })
      : await askConfirm({
        title: 'Discard changes to ' + change.path + '?',
        body: 'This throws away the working-tree change. It cannot be undone.',
        confirm: 'Discard',
        danger: true,
      });
    if (!yes) return;
    await act('discard', change.path, () => asStatus(api.gitDiscard(place, { root: active, paths: [change.path], untracked: !!change.untracked })));
  };

  const commit = async () => {
    // The gate holds in the handler too: a click that reaches it with the gate
    // closed must not post the box's text, which may not be what the owner sees.
    if (!canCommit) return;
    const res = await act('commit', '', () => api.gitCommit(place, { root: active, message }));
    if (!res) return;
    setMessage('');
    if (box.current) box.current.value = '';
    grow();
    toast('Committed ' + (res.hash || '') + (res.subject ? ' — ' + res.subject : ''));
  };

  const generate = async () => {
    await act('generate', '', async () => {
      const res = await api.gitMessage(place, { root: active });
      const text = res?.message || '';
      setMessage(text);
      if (box.current) box.current.value = text;
      grow();
      return res;
    });
  };

  const transfer = async (kind) => {
    const res = await act(kind, '', () => (kind === 'pull' ? api.gitPull : api.gitPush)(place, { root: active }));
    if (res) toast(lastLine(res.output) || 'Up to date.');
  };

  if (repos.status === 'error') {
    return html`<div class="p-3"><${ErrorBlock} title="Could not check this thread's folders" message=${repos.error} onRetry=${repos.reload} /></div>`;
  }
  if (!available.length) {
    if (repos.status === 'idle' || repos.status === 'loading') {
      return html`<div class="flex items-center gap-2 p-4 text-muted text-[13px]" role="status"><${Spinner} size=${12} /> Looking for a repository…</div>`;
    }
    return html`<div class="p-4 text-[13px] text-muted">
      <p>No folder of this thread is a git repository.</p>
      <p class="mt-2">A folder becomes one with <code class="font-mono text-[12px]">git init</code>; the tab appears as soon as the server finds one.</p>
    </div>`;
  }

  const generating = op?.kind === 'generate';
  const genLabel = generating ? 'Writing…' : 'Generate message';
  const genTip = generating ? 'Writing…' : (groups.staged.length ? 'Generate message' : 'Stage changes to generate a message');

  return html`<div class="flex flex-col h-full min-h-0">
    <div class="flex items-center gap-1 h-9 px-2 border-b border-line shrink-0">
      <div class="flex-1 min-w-0">
        ${available.length > 1
          ? html`<${RootPicker} roots=${{ list: available.map((r) => r.path) }} path=${active} onPick=${setRoot} />`
          : html`<span class="flex items-center gap-1.5 min-w-0 text-[12px] text-muted" title=${status?.repoRoot || active}><${Icon} name="folder" size=${13} class="shrink-0" /><bdi class="truncate">${baseName(status?.repoRoot || active)}</bdi></span>`}
      </div>
      ${status && html`<span class="flex items-center gap-1 shrink-0 text-[12px] text-muted min-w-0" title=${status.upstream || 'No upstream branch'}>
        <${Icon} name="branch" size=${12} class="shrink-0" />
        <bdi class="truncate max-w-28">${status.detached ? '(detached)' : status.branch}</bdi>
      </span>`}
      ${op?.kind === 'pull'
        ? html`<span class="inline-flex items-center justify-center size-7"><${Spinner} size=${13} /></span>`
        : html`<${TransferButton} kind="pull" count=${status?.behind || 0} busy=${busy} onClick=${() => transfer('pull')} />`}
      ${op?.kind === 'push'
        ? html`<span class="inline-flex items-center justify-center size-7"><${Spinner} size=${13} /></span>`
        : html`<${TransferButton} kind="push" count=${status?.ahead || 0} busy=${busy} onClick=${() => transfer('push')} />`}
      <${IconButton} icon="refresh" size=${14} label="Refresh" class="size-7" disabled=${busy} onClick=${() => load()} />
    </div>

    <div class="px-2 pt-2 pb-2 shrink-0">
      <div class="rounded-lg border border-line bg-raised focus-within:border-accent">
        <textarea ref=${box} rows="2" aria-label="Commit message" placeholder="Message (Ctrl+Enter to commit)" class="block w-full resize-none bg-transparent border-0 outline-none px-2.5 pt-1.5 pb-1.5 text-[13px] placeholder:text-faint disabled:opacity-60"
          value=${message} disabled=${generating}
          onInput=${(e) => { setMessage(e.target.value); grow(); }}
          onKeyDown=${(e) => {
            if (e.key === 'Enter' && (e.ctrlKey || e.metaKey) && !e.isComposing) { e.preventDefault(); commit(); }
          }}></textarea>
        <div class="flex justify-end px-1.5 pb-1.5">
          <span class="inline-flex" title=${genTip}>
            <button type="button" aria-label=${genLabel} onClick=${generate} disabled=${busy || !groups.staged.length}
              class="h-6 px-2 rounded-md text-[11.5px] text-muted hover:bg-hover hover:text-fg inline-flex items-center gap-1 disabled:opacity-40 disabled:hover:bg-transparent transition-colors">
              ${generating ? html`<${Spinner} size=${11} />Writing…` : html`<${Icon} name="spark" size=${12} />Generate`}
            </button>
          </span>
        </div>
      </div>
      <span class="mt-1.5 block" title=${block || null}>
        <${Button} kind="primary" class="w-full" disabled=${!canCommit} busy=${op?.kind === 'commit'} onClick=${commit}>Commit<//>
      </span>
    </div>

    <div class="flex-1 min-h-0 overflow-y-auto border-t border-line">
      ${note && html`<div class="flex items-start gap-2 px-2 py-2 text-[12px] text-bad border-b border-line" role="alert">
        <${Icon} name="alert" size=${13} class="shrink-0 mt-0.5" />
        <span ref=${noteBox} class="flex-1 max-h-48 overflow-y-auto whitespace-pre-wrap break-words">${note.text}</span>
        <${IconButton} icon="x" size=${12} label="Dismiss" class="size-5 shrink-0" onClick=${() => setNote(null)} />
      </div>`}
      ${conflicts.length > 0 && html`<div class="flex items-start gap-2 px-2 py-2 text-[12px] text-warn border-b border-line" role="alert">
        <${Icon} name="alert" size=${13} class="shrink-0 mt-0.5" />
        <span class="flex-1">${conflicts.length === 1 ? 'One conflicted file' : conflicts.length + ' conflicted files'} — resolve ${conflicts.length === 1 ? 'it' : 'them'} in a terminal; Commit stays disabled until then.</span>
      </div>`}
      ${reading.status === 'loading' && html`<div class="flex items-center gap-2 px-3 py-3 text-muted text-[13px]" role="status"><${Spinner} size=${12} /> Reading the repository…</div>`}
      ${reading.status === 'error' && html`<div class="p-3"><${ErrorBlock} title="Could not read the repository" message=${reading.error} onRetry=${() => load()} /></div>`}
      ${reading.status === 'ready' && html`
        ${groups.staged.length > 0 && html`<${ChangeGroup} key=${key + '|staged'} title="Staged Changes" count=${groups.staged.length}
          actionIcon="minus" actionLabel="Unstage all" actionReason="" busy=${busy} onAction=${unstageAll}>
          ${groups.staged.map((c) => html`<${ChangeRow} key=${'s' + c.path} change=${c} staged=${true} busy=${busy} op=${op}
            onOpen=${() => setDiff({ change: c, staged: true })} onAct=${unstage} onDiscard=${discard} />`)}
        <//>`}
        ${groups.changes.length > 0 && html`<${ChangeGroup} key=${key + '|changes'} title="Changes" count=${groups.changes.length}
          actionIcon="plus" actionLabel="Stage all changes" actionReason=${conflicts.length ? 'Resolve the conflicts first' : ''} busy=${busy} onAction=${stageAll}>
          ${groups.changes.map((c) => html`<${ChangeRow} key=${'c' + c.path} change=${c} staged=${false} busy=${busy} op=${op}
            onOpen=${() => setDiff({ change: c, staged: false })} onAct=${stage} onDiscard=${discard} />`)}
        <//>`}
        ${!groups.staged.length && !groups.changes.length && html`<div class="flex flex-col items-center gap-1.5 px-4 py-10 text-muted text-[13px]">
          <${Icon} name="check" size=${18} class="text-ok" />
          <p>Nothing to commit — the working tree is clean.</p>
        </div>`}
        ${status?.truncated && html`<p class="px-3 py-2 text-[11px] text-faint">Showing the first changes git reported.</p>`}
      `}
    </div>
    <${DiffDialog} place=${place} root=${active} target=${diff} onClose=${() => setDiff(null)} />
  </div>`;
}

// ChangeGroup is one collapsible section of the change list. Its open state is
// local, so a fresh reading keeps it and a repository switch — the key —
// starts it open again. The whole header row sticks while its rows scroll.
function ChangeGroup({ title, count, actionIcon, actionLabel, actionReason, busy, onAction, children }) {
  const [open, setOpen] = useState(true);
  return html`<div class="py-1">
    <div class="group sticky top-0 z-10 flex items-center gap-0.5 h-6 pl-2.5 pr-1.5 rounded bg-bg hover:bg-hover">
      <button type="button" aria-expanded=${open} onClick=${() => setOpen(!open)}
        class="flex-1 min-w-0 flex items-center gap-1.5 h-full rounded text-left">
        <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${12} class="shrink-0 text-faint" />
        <span class="text-[11px] uppercase tracking-wide font-medium text-muted">${title}</span>
      </button>
      ${actionIcon && html`<span class="${revealCls} inline-flex" title=${actionReason || null}>
        <button type="button" aria-label=${actionLabel} disabled=${!!actionReason || busy} onClick=${onAction}
          class="inline-flex items-center justify-center size-5 rounded text-muted hover:bg-hover hover:text-fg disabled:opacity-40 disabled:hover:bg-transparent transition-colors">
          <${Icon} name=${actionIcon} size=${12} />
        </button>
      </span>`}
      <span class="ml-auto shrink-0 rounded-full min-w-5 px-1.5 text-center bg-raised text-[10px] text-muted">${count}</span>
    </div>
    ${open && children}
  </div>`;
}

function ChangeRow({ change, staged, busy, op, onOpen, onAct, onDiscard }) {
  const { dir, name } = changeName(change.path);
  const working = op?.path === change.path;
  const deleted = changeDeleted(change, staged);
  return html`<div class="group flex items-center h-6 min-w-0 pl-2 pr-1.5 rounded hover:bg-hover">
    <button type="button" onClick=${onOpen} aria-label=${'Open the diff of ' + change.path}
      class="flex-1 min-w-0 flex items-center gap-1 h-full rounded text-left">
      <${Icon} name=${change.untracked && change.path.endsWith('/') ? 'folder' : 'file'} size=${13} class="shrink-0 text-faint" />
      <span class=${cx('min-w-0 truncate text-[12.5px]', deleted && 'line-through text-muted')}>${name}</span>
      <span class="min-w-0 flex-1 truncate ml-1.5 text-faint text-[11.5px]">${dir}</span>
    </button>
    ${working
      ? html`<${Spinner} size=${11} class="shrink-0" />`
      : html`<span class="${revealCls} flex items-center gap-0.5 shrink-0">
          ${staged
            ? html`<${IconButton} icon="minus" size=${13} label=${'Unstage ' + change.path} class="size-6" disabled=${busy} onClick=${() => onAct(change.path)} />`
            : html`${!change.conflict && html`<${IconButton} icon="undo" size=${13} label=${(change.untracked ? 'Delete ' : 'Discard ') + change.path} class="size-6" disabled=${busy} onClick=${() => onDiscard(change)} />`}
              <${IconButton} icon="plus" size=${13} label=${'Stage ' + change.path} class="size-6" disabled=${busy} onClick=${() => onAct(change.path)} />`}
        </span>`}
    <span class=${cx('w-5 shrink-0 text-right font-mono text-[11px]', changeTone(change, staged))}>${changeBadge(change, staged)}</span>
  </div>`;
}

// baseline names which two versions the dialog compares, from the record the
// row was drawn from — the server's own answer, spelled out so the owner
// knows what "before" and "after" mean here.
function baseline(target) {
  if (!target) return '';
  if (target.staged) return 'HEAD → index (the staged change)';
  if (target.change?.conflict) return 'HEAD → working tree (the conflicted file)';
  if (target.change?.untracked) return 'No file → working tree (untracked)';
  if (target.change?.worktree === 'D') return 'index → no file (deleted)';
  return 'index → working tree (the unstaged change)';
}

function DiffDialog({ place, root, target, onClose }) {
  const [got, setGot] = useState({ status: 'idle', key: '', data: null, error: null });
  const path = target?.change?.path || '';
  const key = target ? JSON.stringify([root, path, target.staged]) : '';
  const gen = useRef(0);
  const load = async () => {
    if (!target) return;
    const n = ++gen.current;
    setGot({ status: 'loading', key, data: null, error: null });
    try {
      const data = await api.gitDiff(place, root, path, target.staged);
      if (n === gen.current) setGot({ status: 'ready', key, data, error: null });
    } catch (e) {
      if (n === gen.current) setGot({ status: 'error', key, data: null, error: errorText(e) });
    }
  };
  useEffect(() => { if (target) load(); }, [key]);
  useEffect(() => () => { gen.current++; }, []);
  const view = got.key === key ? got : { status: target ? 'loading' : 'idle', key, data: null, error: null };
  const sides = view.data ? diffSides(view.data.before?.text || '', view.data.after?.text || '') : null;
  return html`<${Dialog} open=${!!target} onClose=${onClose} size="wide" title=${path || 'Diff'}
    footer=${html`<${Button} onClick=${onClose}>Close<//>`}>
    <p class="text-[12px] text-muted mb-3">${baseline(target)}</p>
    ${view.status === 'loading' && html`<div class="flex items-center gap-2 py-6 text-muted text-[13px]" role="status"><${Spinner} size=${12} /> Loading the diff…</div>`}
    ${view.status === 'error' && html`<${ErrorBlock} title="Could not read the diff" message=${view.error} onRetry=${() => load()} />`}
    ${view.status === 'ready' && sides && html`<div class="grid grid-cols-1 md:grid-cols-2 gap-3">
      <${DiffPanel} title="Before" side=${view.data.before} rows=${sides.left} tone="del" />
      <${DiffPanel} title="After" side=${view.data.after} rows=${sides.right} tone="add" />
    </div>`}
  <//>`;
}

function DiffPanel({ title, side, rows, tone }) {
  const changed = tone === 'del' ? 'del' : 'add';
  return html`<section class="min-w-0 rounded-lg border border-line overflow-hidden">
    <header class="flex items-center justify-between gap-2 px-2.5 h-7 border-b border-line bg-raised text-[11px] uppercase tracking-wide text-faint">
      <span>${title}</span>
    </header>
    ${side?.missing
      ? html`<p class="px-3 py-6 text-[13px] text-muted italic">No file</p>`
      : side?.binary
        ? html`<p class="px-3 py-6 text-[13px] text-muted">Binary file — nothing to show.</p>`
        : html`<pre class="max-h-[55vh] overflow-auto px-0 py-1 text-[12px] leading-5 font-mono"><code>${rows.map((row, i) => html`<span key=${i}
          class=${cx('flex', row.kind === changed && (tone === 'del' ? 'bg-bad/10' : 'bg-ok/10'))}><span class="w-9 shrink-0 pr-2 text-right text-faint select-none">${i + 1}</span><span class="whitespace-pre min-w-0">${row.text === '' ? ' ' : row.text}</span></span>`)}</code></pre>`}
    ${side?.truncated && html`<p class="px-3 py-2 text-[11px] text-faint">Showing the first 256 KiB.</p>`}
  </section>`;
}
