// Skills: the catalog, who may change each skill, and the changes the loop
// made. A level move records the owner's decision against the digest the page
// showed; it does not rewrite the file. The loop applies what it learns at
// once, and the Changes section is where the owner reads and reverts it.
import { html, useEffect, useLayoutEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, toast } from '../lib/store.js';
import { api, ApiError, errorText } from '../lib/api.js';
import { renderInto, disposeTree, handleCopyClick } from '../lib/markdown.js';
import { openFileLink } from './preview.js';
import { bytesText } from '../lib/browserprofiles.js';
import { Icon } from './icons.js';
import { Button, Dialog, ErrorBlock, Select, Spinner, cx, relTime } from './ui.js';
import {
  CHANGE_AFTER, CHANGE_BEFORE, CHANGE_READ_FAILED, CHANGE_REVERTED, CHANGE_UNREADABLE,
  CHANGES_EMPTY, CHANGES_FAILED, CHANGES_HEADING, CHANGES_READING, CHANGES_SUB,
  DELETE_ACTION, DELETE_BUSY, DELETE_KEEP,
  MODE_LABEL, MODE_NO_MODEL, MODE_READ_FAILED, MODE_UPDATED, MODE_VALUES,
  REVERT_ACTION, REVERT_KEEP, REVERT_REASON, REVERT_REASON_HINT, REVIEW_HEADING, REVIEW_OPEN_THREAD,
  REVIEW_SUB, REVIEW_SINCE, REVIEW_VIEW_CHANGE, SKILL_GONE, UNTRACKED_REASON,
  SKILL_COMMAND, SKILL_DETAIL_FAILED, SKILL_DETAIL_GONE, SKILL_FILE_FAILED, SKILL_FILE_TRUNCATED, SKILL_FILES,
  SKILL_FORMATTED, SKILL_GROUPS_LABEL, SKILL_NOT_PREVIEWABLE_BINARY, SKILL_NOT_PREVIEWABLE_OVERSIZE,
  SKILL_RAW, SKILL_SELECT_HINT, SKILL_TREE_EMPTY, SKILL_TREE_TRUNCATED,
  SKILLS_CLEAR_FILTER, SKILLS_NO_MATCH, SKILLS_SEARCH, SKILLS_SEARCH_PLACEHOLDER,
  buildSkillTree, changeTitle, defaultSkillFile, deleteConfirmBody, deleteConfirmTitle, deleteFailure, deleteWaitNote, deletedNotice,
  catalogBudgetLine, filterSkills, findSkillNode, frontmatterRows, modeSaveNote, modeSentence, noteSkillsRoute, previewKind, resetConfirmBody,
  resetFailure, resetNotice, resetStripNote, resetSummaryReady, resetWaitNote, reviewLine,
  revertBody, revertFailure, revertTitle, revertedNotice, savedImprovement, skillBodyText,
  skillDeletable, skillGroups, skillLabel, skillMovable, skillMoveFailure, skillMoveUnknown, skillRouteMissing, sourceLabel, utilityAssigned, workspaceChoices,
  RESET_ACTION, RESET_BUSY, RESET_KEEP, RESET_RELOAD, RESET_TITLE,
} from '../lib/skills.js';

const inputCls = 'h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full';

export function Skills() {
  const s = useStore();
  const [workspace, setWorkspace] = useState('');
  const [list, setList] = useState({ status: 'loading', items: [], diagnostics: [], budget: null, review: [], reset: null, error: '' });
  // The browse state is client-side only: the search text, the source chip
  // (a group key, '' for all), the collapsed groups, and the selected skill
  // the detail pane reads.
  const [query, setQuery] = useState('');
  const [group, setGroup] = useState('');
  const [closed, setClosed] = useState({});
  const [sel, setSel] = useState('');
  const [goneNote, setGoneNote] = useState('');
  // focusChange is the change id a review row asked the Changes section to
  // open; it clears once the section has answered so a second click on the
  // same change re-opens it.
  const [focusChange, setFocusChange] = useState('');
  const [session, setSession] = useState(null);
  const [fault, setFault] = useState('');
  // The move's outcome is unknown (no answer): the fault says so, and the
  // owner's way to see the server's state is a reload of the list.
  const [unknown, setUnknown] = useState(false);
  const [busy, setBusy] = useState(false);
  // changesRev bumps after a level move or a delete, so the Changes section
  // re-reads whether each change can still be reverted.
  const [changesRev, setChangesRev] = useState(0);
  const seq = useRef(0);
  const had = useRef(false);

  // load resolves true only when a read answered with the list.
  const load = async (quiet) => {
    const mine = ++seq.current;
    const ws = workspace;
    if (!quiet) setList((l) => ({ ...l, status: l.status === 'ready' || l.status === 'refreshing' ? 'refreshing' : 'loading' }));
    try {
      const r = await api.skills(ws);
      if (mine !== seq.current) return false;
      noteSkillsRoute();
      if (!Array.isArray(r?.data)) {
        setList((l) => ({ ...l, status: 'error', error: 'The skills list did not come back as a list.' }));
        return false;
      }
      had.current = r.data.length > 0;
      setList({
        status: 'ready',
        items: r.data,
        diagnostics: Array.isArray(r.diagnostics) ? r.diagnostics : [],
        budget: r?.budget ?? null,
        review: Array.isArray(r.review) ? r.review : [],
        reset: r?.reset ?? null,
        error: '',
      });
      return true;
    } catch (e) {
      if (mine !== seq.current) return false;
      if (skillRouteMissing(e)) {
        noteSkillsRoute(e);
        setList((l) => ({ ...l, status: 'absent', error: '' }));
        return false;
      }
      noteSkillsRoute(e);
      const message = errorText(e);
      if (quiet && had.current) {
        setList((l) => ({ ...l, status: 'ready' }));
        toast(message, 'error');
        return false;
      }
      setList((l) => ({ ...l, status: 'error', error: message }));
      return false;
    }
  };
  useEffect(() => { load(); }, [workspace]);
  // A refresh that drops the selected skill — deleted, or moved under a
  // workspace the list no longer shows — falls back to the first visible
  // row and says so; the pane is never left blank.
  useEffect(() => {
    if (!sel || list.status !== 'ready') return;
    if (list.items.some((row) => row.name === sel)) return;
    setGoneNote(SKILL_DETAIL_GONE);
    setSel(filterSkills(list.items, { query, group })[0]?.name || '');
  }, [list.items, list.status, sel, query, group]);

  const pickWorkspace = (value) => {
    setSession(null);
    setFault('');
    setUnknown(false);
    setQuery('');
    setGroup('');
    setClosed({});
    setSel('');
    setGoneNote('');
    setWorkspace(value);
  };
  const pick = (row) => {
    setGoneNote('');
    setSel(row.name);
  };
  // The detail read answered 404: the skill left the catalog since the list
  // was read. Fall back to the first visible row that is not it.
  const detailGone = (name) => {
    setGoneNote(SKILL_DETAIL_GONE);
    setSel(filterSkills(list.items, { query, group }).find((row) => row.name !== name)?.name || '');
  };
  const open = (row) => {
    setFault('');
    setUnknown(false);
    setSession({ name: row.name, digest: row.digest, workspace });
  };
  const save = async (level) => {
    if (!session || busy) return;
    const live = list.items.find((row) => row.name === session.name);
    if (!live || live.digest !== session.digest || level === live.level) return;
    setBusy(true);
    setFault('');
    setUnknown(false);
    try {
      await api.moveSkillLevel(session.name, { workspace: session.workspace, level, digest: session.digest });
      const name = session.name;
      setSession(null);
      toast(level === 'agent' ? `The loop may change ${name}.` : `Only you can change ${name}.`);
      await load(true);
      setChangesRev((n) => n + 1);
    } catch (err) {
      const message = skillMoveFailure(err);
      setFault(message);
      if (skillMoveUnknown(err)) {
        // No answer: no error toast, and no automatic reload that would
        // look like a verdict. The owner reloads to see what was saved.
        setUnknown(true);
        return;
      }
      toast(message, 'error');
      await load(true);
    } finally {
      setBusy(false);
    }
  };
  // After an unknown outcome the fault stays until a read answers: a
  // failed reload must not look like the move was settled.
  const reloadAfterUnknown = async () => {
    if (await load()) {
      setFault('');
      setUnknown(false);
    }
  };
  // A finished reset or a reload offer reads the list and the changes
  // again: the summary the reset action gates on is part of the list
  // answer, and the wipe retired every proposal the Changes section lists.
  const reloadAll = async () => {
    setChangesRev((n) => n + 1);
    await load(true);
  };
  const resetDone = async (result) => {
    toast(resetNotice(result));
    await reloadAll();
  };

  const choices = workspaceChoices(s.projects.items);
  if (workspace && !choices.some((opt) => opt.value === workspace)) choices.push({ value: workspace, text: workspace });
  const live = session ? list.items.find((row) => row.name === session.name) : null;
  const selRow = sel ? list.items.find((row) => row.name === sel) : null;
  const shown = list.status === 'ready' || list.status === 'refreshing';
  const budgetLine = catalogBudgetLine(list.budget);
  const searched = filterSkills(list.items, { query });
  const chipGroups = skillGroups(searched);
  const visible = filterSkills(list.items, { query, group });
  const groups = skillGroups(visible);
  if (list.status === 'absent') return null;

  const hidePage = (err) => {
    noteSkillsRoute(err);
    setList((l) => ({ ...l, status: 'absent', error: '' }));
  };

  return html`<div>
    <div class="mb-4">
      <h2 class="text-[17px] font-semibold">Skills</h2>
      <p class="text-muted text-[13px] mt-0.5">The skills every thread can use, and what the loop learned. Take a skill back to stop the loop from changing it.</p>
    </div>

    <${ModeStrip} />

    <search class="mb-4 max-w-sm">
      <span class="block text-xs text-muted mb-1">Workspace</span>
      <${Select} label="Workspace" value=${workspace} options=${choices} onChange=${pickWorkspace} />
      <p class="text-xs text-faint mt-1">A project adds the skills in its folder. The other roots stay in the list.</p>
    </search>

    ${list.diagnostics.length > 0 && html`<div role="status" class="mb-4 rounded-xl border border-line bg-panel px-4 py-3 text-[13px]">
      <p class="font-medium">Some skills could not be read</p>
      <ul class="mt-1 text-muted list-disc ps-4">${list.diagnostics.map((line, i) => html`<li key=${i} class="break-words">${line}</li>`)}</ul>
    </div>`}

    ${list.review.length > 0 && html`<${ReviewSection} rows=${list.review} onViewChange=${setFocusChange} />`}

    <${ChangesSection} workspace=${workspace} revision=${changesRev} focus=${focusChange}
      onFocusHandled=${() => setFocusChange('')} onReverted=${() => load(true)} onRouteMissing=${hidePage} />

    ${list.status === 'loading' && html`<div aria-busy="true" class="flex flex-col gap-2">${[0, 1, 2].map((i) => html`<div key=${i} class="skeleton h-[68px] rounded-xl"></div>`)}</div>`}
    ${list.status === 'error' && html`<${ErrorBlock} title="Could not load skills" message=${list.error} onRetry=${() => load()} />`}

    ${shown && html`<div class="flex flex-col gap-4 xl:flex-row xl:items-start">
      <div class="min-w-0 w-full xl:w-[22rem] shrink-0">
        <div class="mb-3">
          <p class="text-xs text-faint flex items-center gap-1.5 mb-2">
            ${list.status === 'refreshing' && html`<${Spinner} size=${11} />`}
            ${list.items.length} ${list.items.length === 1 ? 'skill' : 'skills'}
          </p>
          ${budgetLine && html`<p class="text-xs text-faint mb-2">${budgetLine}</p>`}
          <div class="relative">
            <${Icon} name="search" size=${13} class="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint pointer-events-none" />
            <input class=${cx(inputCls, 'pl-7')} placeholder=${SKILLS_SEARCH_PLACEHOLDER} aria-label=${SKILLS_SEARCH}
              value=${query} onInput=${(e) => setQuery(e.target.value)} />
          </div>
          ${chipGroups.length > 1 && html`<div class="mt-2 flex flex-wrap gap-1.5" role="group" aria-label=${SKILL_GROUPS_LABEL}>
            ${chipGroups.map((g) => html`<button key=${g.key} type="button" aria-pressed=${group === g.key}
              class=${cx('h-7 px-2.5 rounded-full border text-xs', group === g.key ? 'border-accent text-accent' : 'border-line text-muted hover:text-fg')}
              onClick=${() => setGroup((cur) => (cur === g.key ? '' : g.key))}>${g.label} · ${g.rows.length}</button>`)}
          </div>`}
        </div>
        ${list.items.length === 0
          ? html`<div class="rounded-xl border border-dashed border-line p-8 text-center">
              <${Icon} name="file" size=${22} class="text-faint mx-auto" />
              <p class="font-medium mt-2">No skills in this list</p>
              <p class="text-muted text-[13px] mt-1">Nothing is installed in the roots this list reads.</p>
            </div>`
          : visible.length === 0
            ? html`<div class="rounded-xl border border-dashed border-line p-8 text-center">
                <${Icon} name="search" size=${22} class="text-faint mx-auto" />
                <p class="font-medium mt-2">${SKILLS_NO_MATCH}</p>
                <div class="mt-3"><${Button} kind="ghost" onClick=${() => { setQuery(''); setGroup(''); }}>${SKILLS_CLEAR_FILTER}</${Button}></div>
              </div>`
            : html`<div class="flex flex-col gap-3">${groups.map((g) => {
                const isClosed = closed[g.key] === true;
                return html`<section key=${g.key} aria-label=${g.label}>
                  <button type="button" class="flex w-full items-center gap-1.5 px-1 py-1 text-left text-xs font-medium text-muted hover:text-fg"
                    aria-expanded=${!isClosed} onClick=${() => setClosed((c) => ({ ...c, [g.key]: !isClosed }))}>
                    <${Icon} name=${isClosed ? 'chevronRight' : 'chevronDown'} size=${12} class="shrink-0" />
                    ${g.label}
                    <span class="text-faint font-normal">${g.rows.length}</span>
                  </button>
                  ${!isClosed && html`<ul class="rounded-xl border border-line bg-panel divide-y divide-line">
                    ${g.rows.map((row) => html`<${SkillRow} key=${row.name} row=${row} selected=${sel === row.name}
                      workspace=${workspace} onPick=${pick} onMove=${open}
                      onGone=${(name) => {
                        setList((l) => ({ ...l, items: l.items.filter((r) => r.name !== name) }));
                        setChangesRev((n) => n + 1);
                        // The quiet read refreshes the reset summary the
                        // library action gates on — the deleted skill and
                        // its retired proposals are part of that count.
                        load(true);
                      }}
                      onReload=${() => load(true)} />`)}
                  </ul>`}
                </section>`;
              })}</div>`}
      </div>
      <div class="min-w-0 flex-1">
        ${goneNote && html`<p role="status" class="mb-3 text-[13px] text-muted">${goneNote}</p>`}
        ${sel
          ? html`<${SkillDetail} key=${`${sel}|${workspace}`} name=${sel} workspace=${workspace} digest=${selRow?.digest} row=${selRow} onGone=${detailGone} />`
          : html`<div class="rounded-xl border border-dashed border-line p-8 text-center">
              <${Icon} name="eye" size=${22} class="text-faint mx-auto" />
              <p class="mt-2 text-[13px] text-muted">${SKILL_SELECT_HINT}</p>
            </div>`}
      </div>
    </div>`}

    <${SkillLibraryReset} summary=${list.reset} onDone=${resetDone} onReload=${reloadAll} />

    ${session && html`<${MoveDialog} key=${session.name} session=${session} live=${live} fault=${fault} unknown=${unknown} busy=${busy}
      onClose=${() => !busy && setSession(null)} onSave=${save} onReload=${reloadAfterUnknown} />`}
  </div>`;
}

// SkillRow is one catalog line: the whole text block selects the skill for
// the preview pane; Change and Delete stay their own buttons.
function SkillRow({ row, selected, workspace, onPick, onMove, onGone, onReload }) {
  const canMove = skillMovable(row);
  const canDelete = skillDeletable(row);
  return html`<li class=${cx('flex flex-col gap-3 px-4 py-3.5 sm:flex-row sm:items-start', selected && 'bg-raised')}>
    <button type="button" aria-current=${selected ? 'true' : undefined}
      class="min-w-0 flex-1 flex flex-col gap-1 text-left rounded-md focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent"
      onClick=${() => onPick(row)}>
      <span class="flex flex-wrap items-center gap-2">
        <span class="text-[13px] font-medium break-words">${row.name}</span>
        <span class="inline-flex items-center gap-1 text-xs rounded-md border border-line px-1.5 py-0.5">${skillLabel(row)}</span>
        <span class="text-xs text-faint">${sourceLabel(row.source)}</span>
      </span>
      ${row.description && html`<span class="block text-[13px] text-muted break-words">${row.description}</span>`}
      ${row.path && html`<span class="block text-xs text-faint break-all">${row.path}</span>`}
      ${row.tracked === false && html`<span class="block text-xs text-muted">${UNTRACKED_REASON}</span>`}
    </button>
    ${(canMove || canDelete) && html`<div class="flex w-full sm:w-auto flex-col sm:flex-row gap-2 shrink-0">
      ${canMove && html`<${Button} class="w-full sm:w-auto" onClick=${() => onMove(row)}>Change</${Button}>`}
      ${canDelete && html`<${DeleteSkill} row=${row} workspace=${workspace} onGone=${onGone} onReload=${onReload} />`}
    </div>`}
  </li>`;
}

// SkillDetail reads one skill once per selection — and again only when the
// row's digest moves, which means the file changed since. The tree lists
// what the server walked; a supporting file's text is read on selection,
// never for the whole tree at once.
function SkillDetail({ name, workspace, digest, row, onGone }) {
  const [st, setSt] = useState({ status: 'loading', doc: null, error: '' });
  const seq = useRef(0);

  const load = async () => {
    const mine = ++seq.current;
    setSt((s) => ({ ...s, status: 'loading', error: '' }));
    try {
      const r = await api.skill(name, workspace);
      if (mine !== seq.current) return;
      const doc = r?.data;
      if (!doc || typeof doc !== 'object' || typeof doc.name !== 'string') {
        setSt({ status: 'error', doc: null, error: 'The skill did not come back as a document.' });
        return;
      }
      setSt({ status: 'ready', doc, error: '' });
    } catch (err) {
      if (mine !== seq.current) return;
      if (err instanceof ApiError && err.status === 404) {
        setSt({ status: 'error', doc: null, error: SKILL_DETAIL_GONE });
        onGone?.(name);
        return;
      }
      setSt({ status: 'error', doc: null, error: errorText(err) });
    }
  };
  useEffect(() => { load(); }, [name, workspace, digest]);

  if (st.status === 'loading') {
    return html`<div aria-busy="true" class="rounded-xl border border-line bg-panel">
      <div class="border-b border-line px-4 py-3 flex flex-col gap-2">
        <div class="skeleton h-4 w-40 rounded"></div>
        <div class="skeleton h-3 w-64 rounded"></div>
      </div>
      <div class="flex flex-col md:flex-row">
        <div class="md:w-60 shrink-0 border-b md:border-b-0 md:border-e border-line p-3 flex flex-col gap-2">${[0, 1, 2].map((i) => html`<div key=${i} class="skeleton h-6 rounded"></div>`)}</div>
        <div class="flex-1 p-4"><div class="skeleton h-40 rounded-lg"></div></div>
      </div>
    </div>`;
  }
  if (st.status === 'error') {
    return html`<div class="rounded-xl border border-line bg-panel p-4"><${ErrorBlock} title=${SKILL_DETAIL_FAILED} message=${st.error} onRetry=${load} /></div>`;
  }
  // key= digest remounts the body when the file changed, so cached file
  // text and the open file never describe bytes the server replaced.
  return html`<${SkillDetailBody} key=${digest || name} doc=${st.doc} name=${name} workspace=${workspace} row=${row} />`;
}

// SkillDetailBody is the ready detail: header, file tree, and the preview.
// It mounts once per skill read, so its hooks never change order.
function SkillDetailBody({ doc, name, workspace, row }) {
  const [file, setFile] = useState('');
  const [raw, setRaw] = useState(false);
  const [files, setFiles] = useState({});

  const loadFile = async (path) => {
    setFiles((f) => ({ ...f, [path]: { status: 'loading', content: '', error: '', truncated: false } }));
    try {
      const r = await api.skillFile(name, path, workspace);
      const d = r?.data || {};
      setFiles((f) => ({ ...f, [path]: { status: 'ready', content: typeof d.content === 'string' ? d.content : '', error: '', truncated: d.truncated === true } }));
    } catch (err) {
      setFiles((f) => ({ ...f, [path]: { status: 'error', content: '', error: errorText(err), truncated: false } }));
    }
  };

  const tree = buildSkillTree(Array.isArray(doc.tree) ? doc.tree : []);
  const defPath = defaultSkillFile(doc);
  const curPath = file && findSkillNode(tree, file) ? file : defPath;
  const node = findSkillNode(tree, curPath);
  const kind = previewKind(node);
  // The served file needs no sub-read: SKILL.md's text is the read's `body`,
  // and a plugin command row's one file answers the same `body`.
  const mainPath = doc.command
    ? (Array.isArray(doc.tree) ? doc.tree.find((t) => t.kind === 'file')?.path : '')
    : 'SKILL.md';
  const served = !!node && node.path === mainPath;
  const fstate = node ? files[node.path] : null;

  // The shown file reads itself once; a refused read waits for Retry.
  useEffect(() => {
    if (!node || served || (kind !== 'markdown' && kind !== 'text')) return;
    if (files[node.path]) return;
    loadFile(node.path);
  }, [node?.path, served, kind, files]);

  const preview = (() => {
    if (!node) return html`<p class="text-[13px] text-muted">${SKILL_TREE_EMPTY}</p>`;
    if (kind === 'binary' || kind === 'oversize') {
      return html`<div class="flex flex-col gap-1">
        <p class="text-[13px] font-medium break-words">${node.name}</p>
        <p class="text-xs text-faint break-words">${bytesText(node.size)} · ${kind === 'binary' ? SKILL_NOT_PREVIEWABLE_BINARY : SKILL_NOT_PREVIEWABLE_OVERSIZE}</p>
      </div>`;
    }
    if (served) {
      return html`<${ServedPreview} doc=${doc} kind=${kind} raw=${raw} onRaw=${setRaw} />`;
    }
    if (!fstate || fstate.status === 'loading') {
      return html`<div aria-busy="true" class="skeleton h-40 rounded-lg"></div>`;
    }
    if (fstate.status === 'error') {
      return html`<${ErrorBlock} title=${SKILL_FILE_FAILED} message=${fstate.error} onRetry=${() => loadFile(node.path)} />`;
    }
    return html`<${FileBody} kind=${kind} text=${fstate.content} truncated=${fstate.truncated} />`;
  })();

  return html`<div class="overflow-hidden rounded-xl border border-line bg-panel">
    <div class="border-b border-line px-4 py-3">
      <div class="flex flex-wrap items-center gap-2">
        <span class="text-[14px] font-semibold break-words">${doc.name}</span>
        ${doc.command && html`<span class="text-xs rounded-md border border-line px-1.5 py-0.5">${SKILL_COMMAND}</span>`}
        ${row && html`<span class="inline-flex items-center gap-1 text-xs rounded-md border border-line px-1.5 py-0.5">${skillLabel(row)}</span>`}
        <span class="text-xs text-faint">${sourceLabel(doc.source)}</span>
      </div>
      ${doc.description && html`<p class="mt-1 text-[13px] text-muted break-words">${doc.description}</p>`}
    </div>
    <div class="flex flex-col md:flex-row md:items-start">
      <div class="md:w-60 shrink-0 border-b md:border-b-0 md:border-e border-line p-2 md:max-h-[36rem] md:overflow-auto">
        <p class="px-2 pb-1 text-xs font-medium text-faint">${SKILL_FILES}</p>
        ${tree.length === 0
          ? html`<p class="px-2 text-xs text-faint">${SKILL_TREE_EMPTY}</p>`
          : html`<${SkillTree} nodes=${tree} selected=${node?.kind === 'file' ? node.path : ''} onOpen=${(n) => n.kind === 'file' && setFile(n.path)} />`}
        ${doc.truncated && html`<p class="px-2 pt-2 text-xs text-faint">${SKILL_TREE_TRUNCATED}</p>`}
      </div>
      <div class="min-w-0 flex-1 p-4">${preview}</div>
    </div>
  </div>`;
}

// SkillTree draws the server's flat rows as nested folders. Folders expand
// and collapse; every node is a button, so the tree is keyboard-readable.
function SkillTree({ nodes, selected, onOpen }) {
  return html`<ul class="flex flex-col">${nodes.map((n) => html`<${TreeNode} key=${n.path} node=${n} selected=${selected} onOpen=${onOpen} />`)}</ul>`;
}

const treeBtn = 'flex w-full items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-[13px] text-muted hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent';

function TreeNode({ node, selected, onOpen }) {
  const [open, setOpen] = useState(true);
  if (node.kind === 'dir') {
    return html`<li>
      <button type="button" class=${treeBtn} aria-expanded=${open} onClick=${() => setOpen(!open)}>
        <${Icon} name=${open ? 'chevronDown' : 'chevronRight'} size=${12} class="shrink-0" />
        <${Icon} name="folder" size=${13} class="shrink-0 text-faint" />
        <span class="truncate">${node.name}</span>
        <span class="ms-auto shrink-0 text-xs text-faint">${node.children.length}</span>
      </button>
      ${open && html`<ul class="flex flex-col ps-4">${node.children.map((c) => html`<${TreeNode} key=${c.path} node=${c} selected=${selected} onOpen=${onOpen} />`)}</ul>`}
    </li>`;
  }
  const kind = previewKind(node);
  const note = kind === 'binary' ? SKILL_NOT_PREVIEWABLE_BINARY : kind === 'oversize' ? SKILL_NOT_PREVIEWABLE_OVERSIZE : '';
  return html`<li>
    <button type="button" class=${cx(treeBtn, selected === node.path && 'bg-raised text-fg')} aria-current=${selected === node.path ? 'true' : undefined}
      onClick=${() => onOpen(node)}>
      <span class="w-3 shrink-0"></span>
      <${Icon} name="file" size=${13} class="shrink-0 text-faint" />
      <span class="truncate">${node.name}</span>
      ${note && html`<span class="ms-auto shrink-0 truncate text-[11px] text-faint">${bytesText(node.size)} · ${note}</span>`}
    </button>
  </li>`;
}

// ServedPreview is the skill's own file — SKILL.md, or a plugin command
// row's one file: the info block (name, description, and each declared
// frontmatter key as a readable row), a raw/formatted toggle, and the body
// through the shared Markdown profile.
function ServedPreview({ doc, kind, raw, onRaw }) {
  const fm = frontmatterRows(doc);
  return html`<div class="flex flex-col gap-3">
    <div class="rounded-lg border border-line bg-raised/60 px-3 py-2.5">
      <dl class="flex flex-col gap-1">
        <div class="flex gap-2 text-[13px]"><dt class="w-24 shrink-0 text-faint">Name</dt><dd class="min-w-0 break-words">${doc.name}</dd></div>
        ${doc.description && html`<div class="flex gap-2 text-[13px]"><dt class="w-24 shrink-0 text-faint">Description</dt><dd class="min-w-0 break-words text-muted">${doc.description}</dd></div>`}
        ${fm.map((r) => html`<div key=${r.key} class="flex gap-2 text-[13px]"><dt class="w-24 shrink-0 break-words text-faint">${r.key}</dt><dd class="min-w-0 break-words font-mono text-xs self-center">${r.value}</dd></div>`)}
      </dl>
    </div>
    <div><${Button} kind="ghost" class="h-7 px-2 text-xs" onClick=${() => onRaw(!raw)}>${raw ? SKILL_FORMATTED : SKILL_RAW}</${Button}></div>
    ${raw
      ? html`<pre class="max-h-[36rem] overflow-auto whitespace-pre-wrap break-words rounded-lg border border-line bg-raised p-3 font-mono text-xs">${typeof doc.body === 'string' ? doc.body : ''}</pre>`
      : kind === 'markdown'
        ? html`<${MdBody} text=${skillBodyText(doc.body)} />`
        : html`<pre class="max-h-[36rem] overflow-auto whitespace-pre-wrap break-words rounded-lg border border-line bg-raised p-3 font-mono text-xs">${typeof doc.body === 'string' ? doc.body : ''}</pre>`}
  </div>`;
}

// FileBody renders one fetched supporting file: Markdown through the shared
// profile, other text plain in a scroll region, with the cut note when the
// server says the read was truncated.
function FileBody({ kind, text, truncated }) {
  return html`<div class="flex flex-col gap-2">
    ${kind === 'markdown'
      ? html`<${MdBody} text=${text} />`
      : html`<pre class="max-h-[36rem] overflow-auto whitespace-pre-wrap break-words rounded-lg border border-line bg-raised p-3 font-mono text-xs">${text}</pre>`}
    ${truncated && html`<p class="text-xs text-faint">${SKILL_FILE_TRUNCATED}</p>`}
  </div>`;
}

// MdBody renders Markdown through the app's one profile — the same
// sanitizer, code highlighting, and copy delegation the transcript uses.
function MdBody({ text, cls = '' }) {
  const ref = useRef(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    renderInto(el, text || '');
    return () => disposeTree(el);
  }, [text]);
  return html`<div ref=${ref} class=${cx('md text-[13px]', cls)} onClick=${(e) => { if (!openFileLink(e)) handleCopyClick(e); }}></div>`;
}

// ModeStrip shows the mode the finished-turn hooks read from live settings.
function ModeStrip() {
  const [mode, setMode] = useState({ status: 'loading', value: '', utility: false, error: '', refused: '' });
  const [busy, setBusy] = useState(false);
  const [waited, setWaited] = useState(0);
  const seq = useRef(0);

  const load = async () => {
    const mine = ++seq.current;
    setMode((m) => ({ ...m, status: 'loading', error: '', refused: '' }));
    try {
      const doc = await api.settings();
      if (mine !== seq.current) return;
      const value = savedImprovement(doc);
      if (!value) {
        setMode({ status: 'absent', value: '', utility: false, error: '', refused: '' });
        return;
      }
      setMode({ status: 'ready', value, utility: utilityAssigned(doc), error: '', refused: '' });
    } catch (err) {
      if (mine !== seq.current) return;
      setMode({ status: 'error', value: '', utility: false, error: errorText(err), refused: '' });
    }
  };
  useEffect(() => { load(); }, []);
  useEffect(() => {
    if (!busy) { setWaited(0); return; }
    const start = Date.now();
    const timer = setInterval(() => setWaited(Date.now() - start), 200);
    return () => clearInterval(timer);
  }, [busy]);

  const choose = async (next) => {
    if (busy || mode.status !== 'ready' || next === mode.value) return;
    const prev = mode.value;
    setBusy(true);
    setMode((m) => ({ ...m, value: next, refused: '' }));
    try {
      const doc = await api.setSetting('skills.improvement', next);
      const value = savedImprovement(doc) || next;
      setMode({ status: 'ready', value, utility: utilityAssigned(doc), error: '', refused: '' });
      toast(MODE_UPDATED);
    } catch (err) {
      setMode((m) => ({ ...m, value: prev, refused: errorText(err) }));
    } finally {
      setBusy(false);
    }
  };

  if (mode.status === 'absent') return null;
  if (mode.status === 'loading') {
    return html`<div aria-busy="true" class="mb-6 skeleton h-20 rounded-xl"></div>`;
  }
  if (mode.status === 'error') {
    return html`<div class="mb-6"><${ErrorBlock} title=${MODE_READ_FAILED} message=${mode.error} onRetry=${load} /></div>`;
  }
  const saveNote = modeSaveNote(busy ? waited : 0);
  const noModel = mode.value === 'suggest' && !mode.utility;
  return html`<section aria-label="Skill improvement mode" class="mb-6 rounded-xl border border-line bg-panel px-4 py-3.5">
    <div class="flex flex-col gap-3 lg:flex-row lg:items-start lg:gap-4">
      <div class="min-w-0 flex-1">
        <p class="text-[13px] font-medium">Skill improvement</p>
        <p class="mt-1 text-[13px] text-muted">${modeSentence(mode.value)}</p>
      </div>
      <div class="flex w-full lg:w-auto gap-1 p-0.5 rounded-lg bg-raised border border-line text-[13px]" role="radiogroup" aria-label="Skill improvement mode">
        ${MODE_VALUES.map((value) => html`<button key=${value} type="button" role="radio" aria-checked=${mode.value === value}
          disabled=${busy} class=${cx('flex-1 lg:flex-none px-3 h-8 rounded-md disabled:opacity-60', mode.value === value ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')}
          onClick=${() => choose(value)}>${MODE_LABEL[value]}</button>`)}
      </div>
    </div>
    ${noModel && html`<p class="mt-2 text-[13px]">${MODE_NO_MODEL}</p>`}
    ${mode.refused && html`<p role="alert" class="mt-2 text-[13px]">${mode.refused}</p>`}
    ${saveNote && html`<p role="status" class="mt-2 text-[13px] text-muted">${saveNote}</p>`}
  </section>`;
}

// DeleteSkill is the Learned-row action. Confirmation names the file and the
// ownership record; the row leaves only after 2xx or 404.
function DeleteSkill({ row, workspace, onGone, onReload }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [waited, setWaited] = useState(0);
  const [fault, setFault] = useState('');
  const [unknown, setUnknown] = useState(false);

  useEffect(() => {
    if (!busy) { setWaited(0); return; }
    const start = Date.now();
    const timer = setInterval(() => setWaited(Date.now() - start), 200);
    return () => clearInterval(timer);
  }, [busy]);

  const confirm = async () => {
    if (busy) return;
    setBusy(true);
    setFault('');
    setUnknown(false);
    try {
      await api.deleteSkill(row.name, { workspace, digest: row.digest });
      setOpen(false);
      onGone(row.name);
      toast(deletedNotice(row.name));
    } catch (err) {
      const outcome = deleteFailure(err);
      if (outcome.kind === 'gone') {
        setOpen(false);
        onGone(row.name);
        toast(outcome.message);
        return;
      }
      setFault(outcome.message);
      if (outcome.kind === 'unknown') setUnknown(true);
    } finally {
      setBusy(false);
    }
  };

  const label = busy ? DELETE_BUSY : DELETE_ACTION;
  const still = deleteWaitNote(busy ? waited : 0);
  return html`<div class="contents">
    <${Button} kind="danger" class="w-full sm:w-auto" disabled=${busy} onClick=${() => { setFault(''); setUnknown(false); setOpen(true); }}>${DELETE_ACTION}</${Button}>
    ${open && html`<${Dialog} open=${true} onClose=${() => !busy && setOpen(false)} title=${deleteConfirmTitle(row.name)}
      footer=${html`<${Button} kind="ghost" disabled=${busy} onClick=${() => setOpen(false)}>${DELETE_KEEP}</${Button}>
        <${Button} kind="danger" busy=${busy} disabled=${busy} onClick=${confirm}>${label}</${Button}>`}>
      <p class="text-[13px] text-muted">${deleteConfirmBody(row.name)}</p>
      ${fault && html`<p role="alert" class="mt-3 text-[13px]">${fault}</p>`}
      ${still && html`<p role="status" class="mt-3 text-[13px] text-muted">${still}</p>`}
      ${unknown && html`<div class="mt-2"><${Button} kind="ghost" disabled=${busy} onClick=${async () => { setOpen(false); await onReload(); }}>Reload list</${Button}></div>`}
    </${Dialog}>`}
  </div>`;
}

// DecidedSection is read-only history under the catalog. A missing route
// removes the section entirely — never the empty sentence, and never the page.
// revision bumps after Accept/Dismiss so the list refreshes without a remount.
function MoveDialog({ session, live, fault, unknown, busy, onClose, onSave, onReload }) {
  const [choice, setChoice] = useState(live?.level === 'agent' ? 'agent' : 'user');
  const faultRef = useRef(null);
  const stale = !live || live.digest !== session.digest;
  const unchanged = !!live && choice === live.level;
  const cause = typeof live?.changedCause === 'string' ? live.changedCause : '';
  const causeShown = !stale && cause.trim() !== '';
  useEffect(() => { if (fault) faultRef.current?.focus(); }, [fault]);
  const submit = (e) => {
    e.preventDefault();
    if (!stale && !unchanged && !busy) onSave(choice);
  };
  return html`<${Dialog} open=${true} onClose=${onClose} title=${session.name}
    footer=${html`<${Button} kind="ghost" disabled=${busy} onClick=${onClose}>Cancel</${Button}>
      <${Button} kind="primary" type="submit" form="skill-move" busy=${busy} disabled=${stale || unchanged || busy}>Save changes</${Button}>`}>
    <form id="skill-move" method="post" noValidate onSubmit=${submit}>
      ${live?.description && html`<p class="text-[13px] text-muted break-words">${live.description}</p>`}
      ${live?.path && html`<p class="mt-1 text-xs text-faint break-all">${live.path}</p>`}
      ${causeShown && html`<p id="skill-hand-back" class="mt-3 text-[13px]">${cause}</p>`}
      ${fault && html`<p ref=${faultRef} tabIndex=${-1} role="alert" class="mt-3 text-[13px]">${fault}</p>`}
      ${fault && unknown && html`<div class="mt-2"><${Button} kind="ghost" disabled=${busy} onClick=${onReload}>Reload list</${Button}></div>`}
      ${!fault && !live && html`<p role="alert" class="mt-3 text-[13px]">${SKILL_GONE}</p>`}
      ${!fault && live && stale && html`<p role="status" class="mt-3 text-[13px]">This file changed after you opened it. Close this and open it again to decide on the current file.</p>`}
      ${live && html`<fieldset class="mt-4 border-0 p-0 m-0" disabled=${stale || busy} aria-describedby=${causeShown ? 'skill-hand-back' : undefined}>
        <legend class="text-[13px] font-medium mb-1">Who may change it</legend>
        ${[['user', 'Only you'], ['agent', 'Loop may change']].map(([value, text]) => html`<label key=${value} class="flex items-center gap-2 min-h-12">
          <input type="radio" name="skill-level" value=${value} checked=${choice === value} disabled=${stale || busy}
            onChange=${() => setChoice(value)} />
          <span class="text-[13px]">${text}</span>
        </label>`)}
      </fieldset>`}
    </form>
  </${Dialog}>`;
}

// ReviewSection shows each scope's last review pass from the contract: the
// result sentence, the server's reason, the pass's age, the iteration count
// toward the next one, and links to the review thread and the change it
// applied. It renders only when the server sent rows — an empty review list
// is a server with no cadence state, not an empty pass.
function ReviewSection({ rows, onViewChange }) {
  return html`<section aria-label=${REVIEW_HEADING} class="mb-6">
    <h3 class="text-[15px] font-semibold">${REVIEW_HEADING}</h3>
    <p class="text-xs text-faint mt-0.5">${REVIEW_SUB}</p>
    <ul class="mt-3 rounded-xl border border-line bg-panel divide-y divide-line">
      ${rows.map((row) => html`<li key=${row.scope} class="px-4 py-3.5">
        <div class="flex flex-col gap-2 sm:flex-row sm:items-start sm:justify-between">
          <div class="min-w-0 flex flex-col gap-1">
            <div class="flex flex-wrap items-center gap-2">
              <span class="text-[13px] font-medium break-words">${row.label || row.scope}</span>
              ${row.lastPassAt && html`<span class="text-xs text-faint">${relTime(row.lastPassAt)}</span>`}
            </div>
            <p class="text-[13px] text-muted break-words">${reviewLine(row)}</p>
            ${(row.progress || []).filter((p) => p.iterations > 0).map((p) => html`<p key=${p.roomId} class="text-xs text-faint">${p.name} — ${p.iterations} ${REVIEW_SINCE}</p>`)}
          </div>
          <div class="flex w-full sm:w-auto flex-col sm:flex-row gap-2 shrink-0">
            ${row.roomId && html`<a class="text-xs text-accent hover:underline self-center sm:self-auto" href=${'#/c/' + encodeURIComponent(row.roomId)}>${REVIEW_OPEN_THREAD}</a>`}
            ${row.lastChangeId && html`<${Button} class="w-full sm:w-auto" onClick=${() => onViewChange?.(row.lastChangeId)}>${REVIEW_VIEW_CHANGE}</${Button}>`}
          </div>
        </div>
      </li>`)}
    </ul>
  </section>`;
}

// ChangesSection lists the changes the loop applied, newest first. It loads on
// its own, so a slow read never blocks the catalog. A row opens into the file
// the change wrote beside the one it replaced; Revert asks for an optional
// reason and sends it. A change the server says cannot be reverted shows why
// instead of the button. focus names a change id another section asked to
// open — the review row's View change — and opens it once the list holds it.
function ChangesSection({ workspace, revision = 0, focus = '', onFocusHandled, onReverted, onRouteMissing }) {
  const [state, setState] = useState({ status: 'loading', items: [], error: '' });
  const [elapsed, setElapsed] = useState(0);
  const [openID, setOpenID] = useState('');
  const [reverting, setReverting] = useState(null);
  const seq = useRef(0);

  const load = async (quiet = false) => {
    const mine = ++seq.current;
    if (!quiet) {
      setState((st) => ({ ...st, status: 'loading', error: '' }));
      setElapsed(0);
    }
    try {
      const r = await api.skillChanges({ workspace });
      if (mine !== seq.current) return;
      if (!Array.isArray(r?.data)) {
        setState({ status: 'error', items: [], error: 'The changes did not come back as a list.' });
        return;
      }
      setState({ status: 'ready', items: r.data, error: '' });
    } catch (err) {
      if (mine !== seq.current) return;
      if (skillRouteMissing(err)) {
        onRouteMissing?.(err);
        return;
      }
      setState({ status: 'error', items: [], error: errorText(err) });
    }
  };
  useEffect(() => { load(revision > 0); }, [workspace, revision]);
  useEffect(() => {
    if (state.status !== 'loading') return;
    const start = Date.now();
    const timer = setInterval(() => setElapsed(Date.now() - start), 200);
    return () => clearInterval(timer);
  }, [state.status]);
  useEffect(() => {
    if (!focus || state.status !== 'ready') return;
    if (state.items.some((row) => row.id === focus)) setOpenID(focus);
    onFocusHandled?.();
  }, [focus, state.status, state.items, onFocusHandled]);

  const retry = () => load();
  const done = async (row) => {
    setReverting(null);
    toast(revertedNotice(row));
    await load(true);
    onReverted?.();
  };
  return html`<section aria-label=${CHANGES_HEADING} class="mb-6">
    <h3 class="text-[15px] font-semibold">${CHANGES_HEADING}</h3>
    <p class="text-xs text-faint mt-0.5">${CHANGES_SUB}</p>
    ${state.status === 'loading' && html`<div aria-busy="true" class="mt-3">
      ${elapsed >= 1000 && html`<p class="mb-2 text-[13px] text-muted">${CHANGES_READING}</p>`}
      <div class="flex flex-col gap-2">${[0, 1].map((i) => html`<div key=${i} class="skeleton h-[60px] rounded-xl"></div>`)}</div>
    </div>`}
    ${state.status === 'error' && html`<div class="mt-3"><${ErrorBlock} title=${CHANGES_FAILED} message=${state.error} onRetry=${retry} /></div>`}
    ${state.status === 'ready' && state.items.length === 0 && html`<p class="mt-3 rounded-xl border border-dashed border-line px-4 py-5 text-[13px] text-muted">${CHANGES_EMPTY}</p>`}
    ${state.status === 'ready' && state.items.length > 0 && html`<ul class="mt-3 rounded-xl border border-line bg-panel divide-y divide-line">
      ${state.items.map((row) => html`<li key=${row.id} class="px-4 py-3.5">
        <${ChangeRow} row=${row} workspace=${workspace} open=${openID === row.id}
          onToggle=${() => setOpenID((cur) => (cur === row.id ? '' : row.id))}
          onRevert=${() => setReverting(row)} />
      </li>`)}
    </ul>`}
    ${reverting && html`<${RevertDialog} key=${reverting.id} row=${reverting} workspace=${workspace}
      onClose=${() => setReverting(null)} onDone=${() => done(reverting)} onStale=${() => load(true)} />`}
  </section>`;
}

// ChangeRow is one applied change: what it did, why, and when, with the
// evidence it rests on. Open reads the files it moved between.
function ChangeRow({ row, workspace, open, onToggle, onRevert }) {
  const reverted = row.status === 'reverted';
  const quote = row.evidence?.kind === 'quote' && row.evidence.quote ? row.evidence.quote : '';
  return html`<div class="flex flex-col gap-1">
    <div class="flex flex-col gap-2 sm:flex-row sm:items-start sm:justify-between">
      <div class="min-w-0 flex flex-col gap-1">
        <div class="flex flex-wrap items-center gap-2">
          <span class="text-[13px] font-medium break-words">${changeTitle(row)}</span>
          ${reverted && html`<span class="text-xs rounded-md border border-line px-1.5 py-0.5">${CHANGE_REVERTED}</span>`}
          ${row.appliedAt && html`<span class="text-xs text-faint">${relTime(row.appliedAt)}</span>`}
        </div>
        ${row.reason && html`<p class="text-[13px] text-muted break-words">${row.reason}</p>`}
        ${quote && html`<p class="text-xs text-faint break-words">From your words: “${quote}”</p>`}
        ${reverted && row.revertReason && html`<p class="text-xs text-muted break-words">You said: ${row.revertReason}</p>`}
        ${!reverted && !row.revertable && row.revertBlock && html`<p class="text-xs text-muted break-words">${row.revertBlock}</p>`}
      </div>
      <div class="flex w-full sm:w-auto flex-col sm:flex-row gap-2 shrink-0">
        <${Button} class="w-full sm:w-auto" aria-expanded=${open ? 'true' : 'false'} onClick=${onToggle}>${open ? 'Hide' : 'View'}</${Button}>
        ${!reverted && row.revertable && html`<${Button} class="w-full sm:w-auto" onClick=${onRevert}>${REVERT_ACTION}</${Button}>`}
      </div>
    </div>
    ${open && html`<${ChangeFiles} id=${row.id} workspace=${workspace} />`}
  </div>`;
}

// ChangeFiles reads one change and shows the file it wrote, and for a patch
// the file it replaced, so the owner judges the change on the bytes.
function ChangeFiles({ id, workspace }) {
  const [read, setRead] = useState({ status: 'loading', doc: null, error: '' });
  const load = async () => {
    setRead({ status: 'loading', doc: null, error: '' });
    try {
      const doc = await api.skillChange(id, workspace);
      setRead({ status: 'ready', doc, error: '' });
    } catch (err) {
      setRead({ status: 'error', doc: null, error: errorText(err) });
    }
  };
  useEffect(() => { load(); }, [id, workspace]);
  if (read.status === 'loading') return html`<div aria-busy="true" class="skeleton mt-3 h-24 rounded-lg"></div>`;
  if (read.status === 'error') return html`<div class="mt-3"><${ErrorBlock} title=${CHANGE_READ_FAILED} message=${read.error} onRetry=${load} /></div>`;
  const doc = read.doc || {};
  // Both sides are whole SKILL.md bodies: they render through the same
  // Markdown profile the preview pane uses, frontmatter fence stripped the
  // same way. An unreadable change keeps the plain fallback it always had.
  const file = (label, text) => html`<figure class="m-0 min-w-0 flex-1">
    <figcaption class="text-xs text-faint mb-1">${label}</figcaption>
    <div class="max-h-72 overflow-auto rounded-lg border border-line bg-raised p-2"><${MdBody} text=${skillBodyText(text)} cls="text-xs" /></div>
  </figure>`;
  return html`<div class="mt-3 flex flex-col gap-3 lg:flex-row">
    ${doc.previousFile && file(CHANGE_BEFORE, doc.previousFile)}
    ${doc.unreadable
      ? html`<div class="min-w-0 flex-1"><p class="text-[13px]">${CHANGE_UNREADABLE}</p>${doc.unreadableCause && html`<p class="mt-1 text-[13px] text-muted break-words">${doc.unreadableCause}</p>`}</div>`
      : file(CHANGE_AFTER, doc.file || '')}
  </div>`;
}

// RevertDialog says what the revert does, takes the owner's optional reason,
// and sends it. A refusal keeps the dialog with the server's reason; an
// unknown outcome says so and leaves the list to the owner's reload.
function RevertDialog({ row, workspace, onClose, onDone, onStale }) {
  const [reason, setReason] = useState('');
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState('');
  const faultRef = useRef(null);
  useEffect(() => { if (fault) faultRef.current?.focus(); }, [fault]);
  const submit = async (e) => {
    e.preventDefault();
    if (busy) return;
    setBusy(true);
    setFault('');
    try {
      await api.revertSkillChange(row.id, { workspace, reason: reason.trim() });
      onDone();
    } catch (err) {
      setFault(revertFailure(err));
      if (!skillMoveUnknown(err)) onStale?.();
    } finally {
      setBusy(false);
    }
  };
  return html`<${Dialog} open=${true} onClose=${() => !busy && onClose()} title=${revertTitle(row)}
    footer=${html`<${Button} kind="ghost" disabled=${busy} onClick=${onClose}>${REVERT_KEEP}</${Button}>
      <${Button} kind="danger" type="submit" form="skill-revert" busy=${busy} disabled=${busy}>${REVERT_ACTION}</${Button}>`}>
    <form id="skill-revert" method="post" noValidate onSubmit=${submit}>
      <p class="text-[13px]">${revertBody(row)}</p>
      <label for="revert-reason" class="mt-4 block text-[13px] font-medium">${REVERT_REASON}</label>
      <textarea id="revert-reason" name="reason" rows="3" disabled=${busy} value=${reason}
        onInput=${(e) => setReason(e.target.value)} aria-describedby="revert-reason-hint"
        class="mt-1 w-full rounded-lg bg-raised border border-line px-2.5 py-2 text-[13px] outline-none focus:border-accent"></textarea>
      <p id="revert-reason-hint" class="mt-1 text-xs text-faint">${REVERT_REASON_HINT}</p>
      ${fault && html`<p ref=${faultRef} tabIndex=${-1} role="alert" class="mt-3 text-[13px]">${fault}</p>`}
    </form>
  </${Dialog}>`;
}

// SkillLibraryReset is the page's one danger action for the whole learned
// library. It reads the server's reset summary off the list answer — never
// the client's effective rows — and stays disabled until that summary says
// a reset has something to remove. A confirmed wipe toasts the counts the
// server returned and re-reads the list and the changes; an answer that
// never came keeps the dialog open with the reload offer, because the wipe
// may have committed.
function SkillLibraryReset({ summary, onDone, onReload }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [waited, setWaited] = useState(0);
  const [fault, setFault] = useState('');
  const [unknown, setUnknown] = useState(false);

  useEffect(() => {
    if (!busy) { setWaited(0); return; }
    const start = Date.now();
    const timer = setInterval(() => setWaited(Date.now() - start), 200);
    return () => clearInterval(timer);
  }, [busy]);

  const ready = resetSummaryReady(summary);
  const available = ready && summary.available === true;
  const note = resetStripNote(summary);

  const confirm = async () => {
    if (busy || unknown || !available) return;
    setBusy(true);
    setFault('');
    setUnknown(false);
    try {
      const result = await api.resetSkills();
      setOpen(false);
      onDone?.(result);
    } catch (err) {
      const outcome = resetFailure(err);
      setFault(outcome.message);
      if (outcome.kind === 'unknown') setUnknown(true);
    } finally {
      setBusy(false);
    }
  };

  const label = busy ? RESET_BUSY : RESET_ACTION;
  const still = resetWaitNote(busy ? waited : 0);
  return html`<div class="mt-6 rounded-xl border border-line bg-panel px-4 py-3.5">
    <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
      <div class="min-w-0">
        <p class="text-[13px] font-medium">Learned library</p>
        ${note && html`<p class="mt-0.5 text-xs text-faint">${note}</p>`}
      </div>
      <${Button} kind="danger" class="w-full sm:w-auto shrink-0" disabled=${!available || busy}
        onClick=${() => { setFault(''); setUnknown(false); setOpen(true); }}>${RESET_ACTION}</${Button}>
    </div>
    ${open && html`<${Dialog} open=${true} onClose=${() => !busy && setOpen(false)} title=${RESET_TITLE}
      footer=${html`<${Button} kind="ghost" disabled=${busy} onClick=${() => setOpen(false)}>${RESET_KEEP}</${Button}>
        <${Button} kind="danger" busy=${busy} disabled=${busy || unknown || !available} onClick=${confirm}>${label}</${Button}>`}>
      <p class="text-[13px] text-muted">${resetConfirmBody(summary)}</p>
      ${fault && html`<p role="alert" class="mt-3 text-[13px]">${fault}</p>`}
      ${still && html`<p role="status" class="mt-3 text-[13px] text-muted">${still}</p>`}
      ${unknown && html`<div class="mt-2"><${Button} kind="ghost" disabled=${busy} onClick=${async () => { setOpen(false); await onReload?.(); }}>${RESET_RELOAD}</${Button}></div>`}
    </${Dialog}>`}
  </div>`;
}
