// The Git tab of a thread's side pane: the source control of the folders the
// thread works in. The server answers which folders git serves, one reading
// per repository, and every operation's fresh reading — the pane renders those
// answers and never guesses a state. A path is only operable while the reading
// holds it, so a move the pane did not see is refused by the server, not by a
// rule copied here.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { askConfirm, toast, emit } from '../lib/store.js';
import { changeBadge, changeDeleted, changeName, changeTone, commitBlock, repoChoices, splitChanges, useGitRepos } from '../lib/git.js';
import { generateKey, pendingGenerate, startGenerate, subscribeGenerate, takeSettled } from '../lib/git-generate.js';
import { diffSides } from '../lib/gitdiff.js';
import { useAutoGrow } from '../lib/autogrow.js';
import { useWide } from '../lib/breakpoint.js';
import { Icon } from './icons.js';
import { cx, Button, IconButton, Spinner, ErrorBlock, Dialog, Popover } from './ui.js';
import { RootPicker } from './pickers.js';
import { Player } from './player.js';
import { fileCandidate } from '../lib/references.js';
import { ReferenceSource, ReferenceMenuItem } from './reference-source.js';

// revealCls keeps an action out of the way until the pointer rests on its row
// or the keyboard reaches it; a touch screen has no hover, so there the
// actions simply stay visible. The rule is in styles/app.css because this
// build's Tailwind emits no pointer-* variant.
const revealCls = 'git-row-actions';

// boxCls is the commit message's editor; its measure mirror shares the box and type.
const boxCls = 'block w-full resize-none bg-transparent border-0 outline-none px-2.5 pt-1.5 pb-1.5 text-[13px] placeholder:text-faint disabled:opacity-60';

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

// keepGit writes the room's git slice — the selected root and the message
// draft — and emits, so the view save (views.js sync, fed by emit) carries
// them across a room switch and a reload. It sits at module scope because a
// generate that settles after its pane unmounted still has a room to write
// to; a pane mounted without a room keeps its answer local only.
function keepGit(r, patch) {
  if (r) {
    const cur = r.panes?.git || {};
    r.panes = { ...(r.panes || {}), git: { root: cur.root || '', message: cur.message || '', ...patch } };
  }
  emit();
}

export function GitPane({ place, room: r, roots }) {
  const repos = useGitRepos(place);
  const available = repoChoices(repos.roots);
  const scan = repos.roots.find((x) => x.scan)?.scan;
  const [root, setRootState] = useState(() => r?.panes?.git?.root || '');
  const [view, setView] = useState({ status: 'idle', key: '', data: null, error: null });
  const [message, setMessage] = useState(() => r?.panes?.git?.message || '');
  const [op, setOp] = useState(null);
  const [note, setNote] = useState(null);
  const [diff, setDiff] = useState(null);
  const box = useRef(null);
  const mirror = useRef(null);
  const noteBox = useRef(null);
  const gen = useRef(0);
  const keyRef = useRef('');
  const genKeyRef = useRef('');
  const rootEl = useRef(null);
  // genTick re-renders the pane when a generate settles so pendingGenerate
  // is read again — the request itself lives in lib/git-generate.js and
  // does not need this pane to still be mounted.
  const [, setGenTick] = useState(0);
  // touched marks fields the owner already changed, so the kept view's git
  // slice — which can land after mount — never overwrites their work;
  // applied makes that restore a one-shot.
  const touched = useRef({ root: false, message: false });
  const applied = useRef(false);

  const pickRoot = (p) => {
    touched.current.root = true;
    setRootState(p);
    keepGit(r, { root: p });
  };
  const writeMessage = (text) => {
    touched.current.message = true;
    setMessage(text);
    keepGit(r, { message: text });
  };

  // git's verdict is the last thing it prints, so a long message shows its end
  // when it appears instead of its first hint.
  useEffect(() => {
    if (noteBox.current) noteBox.current.scrollTop = noteBox.current.scrollHeight;
  }, [note]);

  // The default repository is the place's primary folder when git serves it,
  // else the first one that is served — the server lists roots primary first.
  // It is derived, not stored, so the pane never paints a frame without a
  // folder while a keystroke's worth of state settles; a pick replaces it.
  const active = available.some((x) => x.path === root) ? root : available[0]?.path || '';
  // A changed file drags as the file the Files pane would name it: the repo's
  // own root makes the path repo-relative, and fileCandidate resolves it
  // against the place's folders the same way.
  const rowCandidate = (change) => {
    const rel = String(change.path || '').replace(/\/+$/, '');
    return fileCandidate(roots, 'file', { name: baseName(rel), path: active ? active + '/' + rel : rel });
  };
  const key = JSON.stringify([place, active]);
  keyRef.current = key;
  const genKey = generateKey(place, active);
  genKeyRef.current = genKey;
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

  // A generate that failed while this pane was away left its failure in the
  // controller; the first render on the key shows it once. Done jobs need
  // no note — their text is already the room's message draft.
  useEffect(() => {
    const failed = takeSettled(genKey);
    if (failed) setNote({ kind: 'error', text: failed.error });
  }, [genKey]);
  useEffect(() => subscribeGenerate(() => {
    // A pane whose root left the document is gone for good — it must not
    // consume the failure the next live pane is owed.
    if (!rootEl.current?.isConnected) return;
    setGenTick((t) => t + 1);
    const failed = takeSettled(genKeyRef.current);
    if (failed) {
      setNote({ kind: 'error', text: failed.error });
      return;
    }
    // A done settle wrote the room's message draft; show it unless the
    // owner has typed since — typing marks touched and wins.
    if (!touched.current.message) setMessage(r?.panes?.git?.message || '');
  }), []);

  // The kept view's git slice can land after this pane mounted: apply it
  // once — a root only while the place still serves it, the message only
  // while the owner has not typed — and never over an in-page value.
  useEffect(() => {
    if (applied.current || (r?.view && !r.view.ready)) return;
    if (repos.status === 'idle' || repos.status === 'loading') return;
    applied.current = true;
    const g = r?.panes?.git;
    if (!g) return;
    if (!touched.current.root && g.root && available.some((x) => x.path === g.root)) setRootState(g.root);
    if (!touched.current.message && g.message) setMessage(g.message);
  }, [r?.view?.ready, repos.status]);

  const reading = view.key === key ? view : { status: 'loading', key, data: null, error: null };
  const status = reading.data;
  const groups = splitChanges(status?.changes);
  const conflicts = groups.changes.filter((c) => c.conflict);
  const busy = !!op;
  const canCommit = !!status && groups.staged.length > 0 && !!message.trim() && !conflicts.length && !busy;
  // block is the reason Commit cannot run, for the tooltip a disabled button
  // cannot show itself; '' while the gate is open.
  const block = commitBlock(status, groups, message);
  // The message box grows with its text, as the composer draft does: a
  // generated message usually carries a body, and clipping it would hide the
  // very thing the owner is asked to review. It is mounted only while the pane
  // has a folder to write for, so that mount is its key.
  useAutoGrow(box, mirror, message, repos.status === 'error' || !available.length ? '' : key);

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
    writeMessage('');
    toast('Committed ' + (res.hash || '') + (res.subject ? ' — ' + res.subject : ''));
  };

  const generate = () => act('generate', '', async () => {
    // The request lives in the controller, keyed by place and repository:
    // it keeps running if this pane unmounts, apply lands the text on the
    // room, and a remount reads pendingGenerate/takeSettled for the state.
    const job = startGenerate(genKeyRef.current, () => api.gitMessage(place, { root: active }), (text) => keepGit(r, { message: text }));
    const text = await job.promise;
    if (typeof text === 'string') setMessage(text);
    return null;
  });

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

  const generating = pendingGenerate(genKey) || op?.kind === 'generate';
  const genLabel = generating ? 'Writing…' : 'Generate message';
  const genTip = generating ? 'Writing…' : (groups.staged.length ? 'Generate message' : 'Stage changes to generate a message');

  return html`<div ref=${rootEl} class="flex flex-col h-full min-h-0">
    <div class="flex items-center gap-1 h-9 px-2 border-b border-line shrink-0">
      <div class="flex-1 min-w-0">
        ${available.length > 1
          ? html`<${RootPicker} roots=${{ list: available.map((x) => x.path) }} path=${active} onPick=${pickRoot} />`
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
      <div class="relative rounded-lg border border-line bg-raised focus-within:border-accent">
        <textarea ref=${box} rows="2" aria-label="Commit message" placeholder="Message (Ctrl+Enter to commit)" class=${boxCls}
          value=${message} disabled=${generating}
          onInput=${(e) => writeMessage(e.target.value)}
          onKeyDown=${(e) => {
            if (e.key === 'Enter' && (e.ctrlKey || e.metaKey) && !e.isComposing) { e.preventDefault(); commit(); }
          }}></textarea>
        <textarea ref=${mirror} rows="2" aria-hidden="true" tabIndex=${-1} readOnly class=${cx(boxCls, 'absolute left-0 top-0 invisible pointer-events-none overflow-hidden')}></textarea>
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
      ${scan && html`<div class="px-3 py-2 text-xs text-warn" role="status" data-git-scan>${scan.truncated
        ? 'The scan stopped early, so some nested repositories may be missing.'
        : 'Nested repositories could not be scanned: ' + scan.detail}</div>`}
      ${reading.status === 'loading' && html`<div class="flex items-center gap-2 px-3 py-3 text-muted text-[13px]" role="status"><${Spinner} size=${12} /> Reading the repository…</div>`}
      ${reading.status === 'error' && html`<div class="p-3"><${ErrorBlock} title="Could not read the repository" message=${reading.error} onRetry=${() => load()} /></div>`}
      ${reading.status === 'ready' && html`
        ${groups.staged.length > 0 && html`<${ChangeGroup} key=${key + '|staged'} title="Staged Changes" count=${groups.staged.length}
          actionIcon="minus" actionLabel="Unstage all" actionReason="" busy=${busy} onAction=${unstageAll}>
          ${groups.staged.map((c) => html`<${ChangeRow} key=${'s' + c.path} change=${c} staged=${true} busy=${busy} op=${op} candidate=${rowCandidate(c)}
            onOpen=${() => setDiff({ change: c, staged: true })} onAct=${unstage} onDiscard=${discard} />`)}
        <//>`}
        ${groups.changes.length > 0 && html`<${ChangeGroup} key=${key + '|changes'} title="Changes" count=${groups.changes.length}
          actionIcon="plus" actionLabel="Stage all changes" actionReason=${conflicts.length ? 'Resolve the conflicts first' : ''} busy=${busy} onAction=${stageAll}>
          ${groups.changes.map((c) => html`<${ChangeRow} key=${'c' + c.path} change=${c} staged=${false} busy=${busy} op=${op} candidate=${rowCandidate(c)}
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

function ChangeRow({ change, staged, busy, op, onOpen, onAct, onDiscard, candidate }) {
  const { dir, name } = changeName(change.path);
  const [menu, setMenu] = useState(false);
  const working = op?.path === change.path;
  const deleted = changeDeleted(change, staged);
  return html`<${ReferenceSource} candidate=${candidate} class="group flex items-center h-6 min-w-0 pl-2 pr-1.5 rounded hover:bg-hover">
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
    <span class="relative shrink-0">
      <${IconButton} icon="more" size=${12} label="File actions"
        class="size-6 invisible group-hover:visible group-focus-within:visible [@media(pointer:coarse)]:visible"
        onClick=${() => setMenu(!menu)} />
      <${Popover} open=${menu} onClose=${() => setMenu(false)} layer="top" placement="bottom-end" label="File actions" class="sm:w-52 py-1">
        <${ReferenceMenuItem} candidate=${candidate} onDone=${() => setMenu(false)} />
      </${Popover}>
    </span>
    <span class=${cx('w-5 shrink-0 text-right font-mono text-[11px]', changeTone(change, staged))}>${changeBadge(change, staged)}</span>
  </${ReferenceSource}>`;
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
  const [wrap, setWrap] = useState(false);
  const wide = useWide();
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
  const d = view.data;
  const sides = useMemo(() => (d ? diffSides(d.before?.text || '', d.after?.text || '') : null), [d]);
  // A side the other one lacks is not drawn: a new file's Before and a deleted
  // file's After would only say "No file" beside the text that exists.
  const panels = d ? [
    !(d.before?.missing && !d.after?.missing) && { title: 'Before', side: d.before, rows: sides.left, tone: 'del' },
    !(d.after?.missing && !d.before?.missing) && { title: 'After', side: d.after, rows: sides.right, tone: 'add' },
  ].filter(Boolean) : [];
  const textual = panels.some(textSide);
  // From md up the text sides share one box, so their rows stay level when a
  // wrapped line makes one side taller; below md each side is its own box.
  const boxes = wide && panels.every(textSide) ? [panels] : panels.map((p) => [p]);
  return html`<${Dialog} open=${!!target} onClose=${onClose} size="wide" title=${path || 'Diff'}
    footer=${html`<${Button} onClick=${onClose}>Close<//>`}>
    <div class="flex items-center justify-between gap-3 mb-3">
      <p class="text-[12px] text-muted">${baseline(target)}</p>
      ${textual && html`<button type="button" aria-pressed=${wrap} aria-label="Wrap long lines" title="Wrap long lines" onClick=${() => setWrap(!wrap)}
        class=${cx('h-6 px-2 shrink-0 rounded-md text-[11.5px] transition-colors', wrap ? 'bg-hover text-fg' : 'text-muted hover:bg-hover hover:text-fg')}>Wrap</button>`}
    </div>
    ${view.status === 'loading' && html`<div class="flex items-center gap-2 py-6 text-muted text-[13px]" role="status"><${Spinner} size=${12} /> Loading the diff…</div>`}
    ${view.status === 'error' && html`<${ErrorBlock} title="Could not read the diff" message=${view.error} onRetry=${() => load()} />`}
    ${view.status === 'ready' && sides && html`<div class=${cx('grid gap-3', wide && boxes.length > 1 && 'grid-cols-2')}>
      ${boxes.map((box) => textSide(box[0])
        ? html`<${DiffText} key=${box[0].title} columns=${box} wrap=${wrap} />`
        : html`<${DiffPanel} key=${box[0].title} title=${box[0].title} side=${box[0].side} place=${place} root=${root} path=${path} staged=${target.staged} />`)}
    </div>`}
  <//>`;
}

function mediaKind(type = '') {
  if (type.startsWith('image/')) return 'image';
  if (type.startsWith('video/')) return 'video';
  if (type.startsWith('audio/')) return 'audio';
  return type === 'application/pdf' ? 'pdf' : '';
}

// textSide is a side drawn as lines: present, and neither media nor binary.
const textSide = (p) => !p.side?.missing && !mediaKind(p.side?.mediaType) && !p.side?.binary;

// diffTint marks a changed row on its side: removed lines red, added green.
const diffTint = { del: 'bg-bad/10', add: 'bg-ok/10' };

// DiffText draws the text sides as one grid of rows, so a row's sides sit side
// by side and share a height however many lines wrap. Without wrap each column
// sizes to its widest line and the box scrolls sideways; with wrap the columns
// split the width.
function DiffText({ columns, wrap }) {
  return html`<section class="min-w-0 rounded-lg border border-line overflow-hidden">
    <pre class="max-h-[55vh] overflow-auto text-[12px] leading-5 font-mono"><code class=${cx('grid', !wrap && 'w-max min-w-full')}
      style=${{ gridTemplateColumns: `repeat(${columns.length}, ${wrap ? 'minmax(0, 1fr)' : 'minmax(max-content, 1fr)'})` }}>${columns.map((c, j) => html`<span key=${'h' + j}
      class=${cx('sticky top-0 z-10 flex items-center h-7 px-2.5 bg-raised border-b border-line font-sans text-[11px] uppercase tracking-wide text-faint', j && 'border-l')}>${c.title}</span>`)}${columns[0].rows.map((_, i) => html`<span key=${i} class="contents">${columns.map((c, j) => html`<span key=${j}
      class=${cx('flex min-w-0', j && 'border-l border-line', c.rows[i].kind === c.tone && diffTint[c.tone])}><span class="w-9 shrink-0 pr-2 text-right text-faint select-none">${c.rows[i].line || ''}</span><span class=${cx('min-w-0', wrap ? 'whitespace-pre-wrap break-words' : 'whitespace-pre')}>${c.rows[i].text === '' ? ' ' : c.rows[i].text}</span></span>`)}</span>`)}</code></pre>
    ${columns.some((c) => c.side.truncated) && html`<p class="px-3 py-2 text-[11px] text-faint">Showing the first 256 KiB.</p>`}
  </section>`;
}

// DiffPanel draws a side that is not lines: a media preview, a binary note, or
// "No file" when the revision holds no path at all.
function DiffPanel({ title, side, place, root, path, staged }) {
  const kind = mediaKind(side?.mediaType);
  let body;
  if (side?.missing) body = html`<p class="px-3 py-6 text-[13px] text-muted italic">No file</p>`;
  else if (kind) body = html`<${DiffMediaPanel} place=${place} root=${root} path=${path} staged=${staged} side=${title.toLowerCase()} name=${baseName(path)} kind=${kind} />`;
  else body = html`<p class="px-3 py-6 text-[13px] text-muted">Binary file — nothing to show.</p>`;
  return html`<section class="min-w-0 rounded-lg border border-line overflow-hidden">
    <header class="flex items-center justify-between gap-2 px-2.5 h-7 border-b border-line bg-raised text-[11px] uppercase tracking-wide text-faint">
      <span>${title}</span>
    </header>
    ${body}
    ${!kind && side?.truncated && html`<p class="px-3 py-2 text-[11px] text-faint">Showing the first 256 KiB.</p>`}
  </section>`;
}

function DiffMediaPanel({ place, root, path, staged, side, name, kind }) {
  const [attempt, setAttempt] = useState(0);
  const [view, setView] = useState({ status: 'loading', src: '', error: '' });
  const url = api.gitDiffMediaURL(place, root, path, staged, side);
  useEffect(() => {
    setView({ status: 'loading', src: '', error: '' });
    const ctl = new AbortController();
    let objectURL = '';
    const timer = setTimeout(() => ctl.abort(new DOMException('timeout', 'TimeoutError')), 20_000);
    (async () => {
      try {
        const res = await fetch(url, { signal: ctl.signal });
        if (!res.ok) {
          let message = `Could not load the ${side} media preview (HTTP ${res.status}).`;
          try {
            const problem = await res.json();
            message = problem.detail || problem.title || message;
          } catch { /* response was not a problem document */ }
          throw new Error(message);
        }
        const blob = await res.blob();
        if (ctl.signal.aborted) return;
        objectURL = URL.createObjectURL(blob);
        setView({ status: 'ready', src: objectURL, error: '' });
      } catch (e) {
        if (ctl.signal.aborted && ctl.signal.reason?.name !== 'TimeoutError') return;
        setView({ status: 'error', src: '', error: ctl.signal.aborted ? 'The media preview took too long to load.' : e.message || 'Could not load the media preview.' });
      } finally {
        clearTimeout(timer);
      }
    })();
    return () => {
      clearTimeout(timer);
      ctl.abort();
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [url, attempt]);

  if (view.status === 'loading') return html`<div class="flex items-center justify-center gap-2 min-h-40 max-h-[55vh] text-[13px] text-muted" role="status"><${Spinner} size=${13} /> Loading media preview…</div>`;
  if (view.status === 'error') return html`<div class="px-3 py-5"><${ErrorBlock} title="Could not load this media" message=${view.error} onRetry=${() => setAttempt((n) => n + 1)} /></div>`;
  if (kind === 'image') return html`<div class="flex items-center justify-center min-h-40 max-h-[55vh] overflow-auto bg-panel"><img src=${view.src} alt=${name}
    onError=${() => { URL.revokeObjectURL(view.src); setView({ status: 'error', src: '', error: 'This image could not be displayed.' }); }}
    class="max-w-full max-h-[55vh] object-contain" /></div>`;
  if (kind === 'video' || kind === 'audio') return html`<div class="p-2"><${Player} key=${view.src} kind=${kind} src=${view.src} /></div>`;
  return html`<iframe src=${view.src} title=${name} class="w-full h-[55vh] border-0 bg-white"></iframe>`;
}
