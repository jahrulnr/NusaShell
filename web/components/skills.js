// Skills: the catalog, who may change each skill, and the changes the loop
// made. A level move records the owner's decision against the digest the page
// showed; it does not rewrite the file. The loop applies what it learns at
// once, and the Changes section is where the owner reads and reverts it.
import { html, useEffect, useLayoutEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, toast } from '../lib/store.js';
import { api, ApiError, errorText } from '../lib/api.js';
import { navigate, fusionPeerState } from '../lib/chat.js';
import { renderInto, disposeTree, handleCopyClick } from '../lib/markdown.js';
import { openFileLink, openDiagramLink, openDiagramKey } from './preview.js';
import { bytesText } from '../lib/browserprofiles.js';
import { createPagedCollection } from '../lib/paged.js';
import { useFreshness } from '../lib/freshness.js';
import { useWide } from '../lib/breakpoint.js';
import { WindowedList } from './windowed-list.js';
import { OptionSearch } from './option-search.js';
import { Icon } from './icons.js';
import { cx, Button, Dialog, Disclosure, ErrorBlock, EmptyState, Field, IconButton, PageHeader, Popover, Select, Tabs, TextArea, TextInput, relTime } from './ui.js';
import { ReferenceMenuItem, ReferenceSource } from './reference-source.js';
import {
  BUILD_BRIEF_LABEL, BUILD_BRIEF_PLACEHOLDER, BUILD_HEADING, BUILD_LIST, BUILD_LIST_FAILED, BUILD_NO_SKILL, BUILD_OPEN_THREAD, BUILD_PROJECT_HINT,
  BUILD_PROJECT_LABEL, BUILD_PROJECT_NONE, BUILD_START, BUILD_STARTED, BUILD_STARTING, BUILD_STILL_REFUSED, BUILD_SUB, BUILD_SUBMITTING,
  BUILD_TOPIC_LABEL, BUILD_TOPIC_PLACEHOLDER, BUILD_SUBMIT_AGAIN, buildInstalledNotice,
  CHANGE_AFTER, CHANGE_BEFORE, CHANGE_READ_FAILED, CHANGE_REVERTED, CHANGE_UNREADABLE,
  CHANGES_EMPTY, CHANGES_FAILED, CHANGES_HEADING, CHANGES_READING, CHANGES_SUB,
  DELETE_ACTION, DELETE_BUSY, DELETE_KEEP,
  MODE_LABEL, MODE_NO_MODEL, MODE_READ_FAILED, MODE_VALUES,
  REVERT_ACTION, REVERT_KEEP, REVERT_REASON, REVERT_REASON_HINT, REVIEW_HEADING, REVIEW_NEVER, REVIEW_OPEN_THREAD,
  REVIEW_SUB, REVIEW_SINCE, REVIEW_VIEW_CHANGE, SKILL_GONE, UNTRACKED_REASON,
  SKILL_COMMAND, SKILL_DETAIL_FAILED, SKILL_DETAIL_GONE, SKILL_FILE_FAILED, SKILL_FILE_TRUNCATED, SKILL_FILES,
  SKILL_FORMATTED, SKILL_GROUPS, SKILL_GROUPS_LABEL, SKILL_NOT_PREVIEWABLE_BINARY, SKILL_NOT_PREVIEWABLE_OVERSIZE,
  SKILL_RAW, SKILL_ROW_CHANGED, SKILL_SELECT_HINT, SKILL_TREE_EMPTY, SKILL_TREE_TRUNCATED,
  SKILLS_CLEAR_FILTER, SKILLS_NO_MATCH, SKILLS_SEARCH, SKILLS_SEARCH_PLACEHOLDER,
  buildSkillTree, changeTitle, defaultSkillFile, deleteConfirmBody, deleteConfirmTitle, deleteFailure, deleteWaitNote,
  findSkillNode, frontmatterRows, modeSaveNote, modeSentence, noteSkillsRoute, previewKind, resetConfirmBody,
  resetFailure, resetNotice, resetStripNote, resetSummaryReady, resetWaitNote, reviewLine, skillGroupLabel,
  revertBody, revertFailure, revertTitle, revertedNotice, savedImprovement, skillBodyText,
  skillBuildDraftState, keepSkillBuildDraft,
  skillDeletable, skillLabel, skillMovable, skillMoveFailure, skillMoveUnknown, skillRouteMissing, sourceLabel, utilityAssigned, workspaceChoices,
  RESET_ACTION, RESET_BUSY, RESET_KEEP, RESET_RELOAD, RESET_TITLE,
} from '../lib/skills.js';


// SKILL_TABS are the Skills page's tabs, one per route arg: a bare
// #/settings/skills and an unknown arg open Browse; the others sit at
// #/settings/skills/<id>.
const SKILL_TABS = [
  { id: 'browse', label: 'Browse', href: '#/settings/skills/browse' },
  { id: 'changes', label: 'Changes the loop made', href: '#/settings/skills/changes' },
  { id: 'review', label: 'Skill review', href: '#/settings/skills/review' },
  { id: 'settings', label: 'Settings', href: '#/settings/skills/settings' },
];

export function Skills({ arg }) {
  const s = useStore();
  // Below md the catalog pages its loaded rows in document flow instead of
  // nesting the windowed list's own scroller inside the Settings scroll.
  const wide = useWide();
  const tab = SKILL_TABS.find((t) => t.id === arg) || SKILL_TABS[0];
  const [workspace, setWorkspace] = useState('');
  // The browse state the owner steers: the search text (debounced into the
  // server query), the group filter ('' for all), and the selected skill
  // the detail pane reads.
  const collRef = useRef(null);
  if (!collRef.current || collRef.current.ws !== workspace) {
    const entry = { ws: workspace, ctl: null };
    entry.ctl = createPagedCollection({
      key: 'skills:' + workspace,
      paging: 'offset',
      pageSize: 100,
      keyOf: skillRowKey,
      fetchPage: async ({ offset, limit, params, signal }) => {
        const ctl = entry.ctl;
        const gen = ctl.getState().generation;
        let r;
        try {
          r = await api.skills({ workspace, q: params?.q || '', group: params?.group || '', offset, limit, signal });
        } catch (err) {
          if (skillRouteMissing(err)) {
            noteSkillsRoute(err);
            setAbsent(true);
          }
          throw err;
        }
        noteSkillsRoute();
        // A page from an older generation — a filter changed mid-flight —
        // must not overwrite the catalog numbers the newest answer carries.
        if (ctl.getState().generation !== gen || ctl.getState().params !== params) {
          return { items: [], hasMore: false };
        }
        const items = Array.isArray(r?.data) ? r.data : null;
        if (items === null) throw new Error('The skills list did not come back as a list.');
        metaRef.current = {
          answered: true,
          counts: r?.counts && typeof r.counts === 'object' ? r.counts : {},
          catalog: typeof r?.catalog === 'number' ? r.catalog : 0,
          total: typeof r?.total === 'number' ? r.total : 0,
          diagnostics: Array.isArray(r?.diagnostics) ? r.diagnostics : [],
          review: Array.isArray(r?.review) ? r.review : [],
          reset: r?.reset ?? null,
        };
        return { items, hasMore: offset + items.length < metaRef.current.total };
      },
    });
    collRef.current = entry;
  }
  const ctl = collRef.current.ctl;
  // query and group seed from a cache-restored collection's params, so a
  // revisit shows the same filter the owner left.
  const [query, setQuery] = useState(() => ctl.getState().params?.q || '');
  const [group, setGroup] = useState(() => ctl.getState().params?.group || '');
  const [sel, setSel] = useState('');
  // view is the narrow-pane pick: 'list' shows the catalog, 'detail' the
  // open skill. The pane's container query ignores it where catalog and
  // detail sit side by side, so it only matters below 880px of pane width.
  const [view, setView] = useState('list');
  const [refocus, setRefocus] = useState('');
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
  // listRev bumps after every catalog reload so the open detail re-reads —
  // its digest is the move and delete witness, and a refreshed catalog is
  // the page's chance to see a changed file.
  const [listRev, setListRev] = useState(0);
  // page is the narrow layout's slice of the loaded items — it lives here,
  // not in the list, so a detail round-trip or a viewport resize keeps it.
  // narrowBusy marks the one server read Next can still need.
  const [page, setPage] = useState(0);
  const [narrowBusy, setNarrowBusy] = useState(false);
  // detailDigest is the last digest the open detail read answered; the move
  // dialog compares it with the digest it opened on to spot a changed file.
  const [detailDigest, setDetailDigest] = useState(null);
  const [absent, setAbsent] = useState(false);
  const [snap, setSnap] = useState(null);
  // metaRef holds the catalog-level fields every page answer carries —
  // counts, catalog, total, diagnostics, review, reset — written by
  // the fetch above and read at render. sentRef is the last params the
  // collection was asked for, so a filter change can tell a real change
  // from a re-render. hiddenRef hides rows a delete or a 404 already
  // retired until the next head read drops them for good.
  const metaRef = useRef({ answered: false, counts: {}, catalog: 0, total: 0, diagnostics: [], review: [], reset: null });
  const sentRef = useRef(null);
  const hiddenRef = useRef(new Set());
  const lastErrToast = useRef('');
  const searchRef = useRef(null);
  const rootRef = useRef(null);
  const narrowTopRef = useRef(null);
  const narrowBusyRef = useRef(false);

  // The render reads the collection snapshot and the last page answer's
  // catalog numbers; settled is "the catalog has answered at least once" —
  // by this mount or a cache restore — so the pane replaces the first-load
  // skeleton and stays mounted through filter reloads.
  const meta = metaRef.current;
  const status = snap?.status || 'loading';
  const rows = snap?.rows || [];
  const counts = meta.counts;
  const catalog = meta.catalog;
  const total = meta.total;
  const settled = meta.answered || rows.length > 0 || status === 'error';
  // The review tab's rows ride the catalog answer, so until one lands — or
  // fails — the tab shows the catalog's own skeleton or error rather than
  // claim no pass has run.
  const reviewPending = !meta.answered && status !== 'error';
  const reviewFailed = !meta.answered && status === 'error';

  // One subscription and one first read per workspace. A cache-restored
  // collection refreshes its head quietly and adopts the cached params
  // into the filter fields; a fresh one loads the unfiltered first page.
  // A failed refresh over held rows keeps them on screen and toasts once.
  useEffect(() => {
    hiddenRef.current = new Set();
    const c = collRef.current.ctl;
    setSnap(c.getState());
    const unsub = c.subscribe(() => {
      const st = c.getState();
      setSnap(st);
      if (st.status === 'error' && st.rows.length > 0 && st.error !== lastErrToast.current) {
        lastErrToast.current = st.error;
        toast(st.error || 'Could not refresh the skills list.', 'error');
      }
    });
    const st = c.getState();
    if (st.params === undefined) {
      sentRef.current = { q: '', group: '' };
      void c.loadFirst({ q: '', group: '' }).then(() => setListRev((n) => n + 1));
    } else {
      const p = { q: st.params.q || '', group: st.params.group || '' };
      sentRef.current = p;
      setQuery(p.q);
      setGroup(p.group);
      void c.refreshHead().then(() => setListRev((n) => n + 1));
    }
    return () => { unsub(); c.dispose(); };
  }, [workspace]);

  // skill, plugin, and setting notices re-read the catalog's head
  // quietly: the held rows, the open detail's own subscription, the
  // filters, and the scroll all stay, and a failed read keeps the last
  // good page — refreshHead merges by key so a moved or new row lands in
  // place and a deleted one drops out.
  useFreshness(['skill', 'plugin', 'setting'], () => {
    const c = collRef.current?.ctl;
    if (c) void c.refreshHead(true);
  });

  // q and group are the server's filters: a group pick applies at once, the
  // search text waits out its debounce so a burst of keystrokes is one read.
  useEffect(() => {
    const c = collRef.current?.ctl;
    const sent = sentRef.current;
    if (!c || !sent || (sent.q === query && sent.group === group)) return;
    const fire = () => {
      sentRef.current = { q: query, group };
      setPage(0);
      void c.loadFirst({ q: query, group }).then(() => setListRev((n) => n + 1));
    };
    if (sent.group !== group) {
      fire();
      return;
    }
    const timer = setTimeout(fire, 200);
    return () => clearTimeout(timer);
  }, [query, group, workspace]);

  // The search box takes focus when a wide page opens — it mounts with the
  // first settled catalog, so the effect waits for that. Phones keep their
  // keyboard out of the way, and the focus never scrolls the page.
  useEffect(() => { if (settled && wide) searchRef.current?.focus({ preventScroll: true }); }, [settled, wide]);
  // A refresh that drops the selected skill — deleted, or moved under a
  // workspace the list no longer shows — falls back to the first loaded row
  // and says so; the pane is never left blank. A skill whose move dialog
  // is open keeps its selection: the dialog is deciding on it.
  useEffect(() => {
    const rows = snap?.rows;
    if (!sel || !rows || (snap.status !== 'idle' && snap.status !== 'more')) return;
    if (rows.some((row) => row.name === sel && !hiddenRef.current.has(row.name))) return;
    if (session?.name === sel) return;
    setGoneNote(SKILL_DETAIL_GONE);
    setSel(rows.find((row) => !hiddenRef.current.has(row.name))?.name || '');
  }, [snap, sel, session]);
  // Back returns keyboard focus to the selected catalog row once the
  // catalog is back on screen.
  useEffect(() => {
    if (view !== 'list' || !refocus) return;
    const rows = rootRef.current?.querySelectorAll('[data-catalog-row]');
    const el = rows && [...rows].find((n) => n.getAttribute('data-catalog-row') === refocus);
    el?.focus?.();
    setRefocus('');
  }, [view, refocus]);

  const pickWorkspace = (value) => {
    setSession(null);
    setFault('');
    setUnknown(false);
    setQuery('');
    setGroup('');
    setSel('');
    setView('list');
    setRefocus('');
    setGoneNote('');
    setDetailDigest(null);
    setPage(0);
    setWorkspace(value);
  };
  // A catalog row activates the detail; a group header is not selectable,
  // so onActivate only ever sees rows.
  const pick = (row) => {
    if (!row || row.header || !row.name) return;
    setGoneNote('');
    setSel(row.name);
    setView('detail');
  };
  // Back leaves the narrow detail for the catalog with the same filter,
  // the same selection, and the focus on its row.
  const back = () => {
    setView('list');
    setRefocus(sel);
  };
  // reloadCatalog re-reads every loaded page under the sent filters: a row
  // anywhere in them may have moved groups or levels. The list stays on
  // screen, so the owner keeps their place in it.
  const reloadCatalog = async () => {
    const c = collRef.current?.ctl;
    if (!c) return false;
    await c.reload();
    setListRev((n) => n + 1);
    return c.getState().status === 'idle';
  };
  // forgetRow is the catalog's answer to a delete, shared with the detail
  // header's Delete: the row leaves the list, the changes re-read, and the
  // reset summary refreshes with the next head.
  const forgetRow = (name) => {
    hiddenRef.current.add(name);
    setChangesRev((n) => n + 1);
    void reloadCatalog();
  };
  // The detail read answered 404: the skill left the catalog since the list
  // was read. Fall back to the first loaded row that is not it — unless its
  // move dialog is open, which keeps the detail (and its not-found state)
  // under the dialog until the owner closes it.
  const detailGone = (name) => {
    hiddenRef.current.add(name);
    setGoneNote(SKILL_DETAIL_GONE);
    if (session?.name === name) return;
    const rows = collRef.current?.ctl.getState().rows || [];
    setSel(rows.find((row) => row.name !== name && !hiddenRef.current.has(row.name))?.name || '');
  };
  const open = (row, digest) => {
    setFault('');
    setUnknown(false);
    setSession({ name: row.name, digest: digest || '', workspace });
  };
  const save = async (level) => {
    if (!session || busy) return;
    const live = (snap?.rows || []).find((row) => row.name === session.name && !hiddenRef.current.has(row.name));
    if (!live || level === live.level) return;
    setBusy(true);
    setFault('');
    setUnknown(false);
    try {
      await api.moveSkillLevel(session.name, { workspace: session.workspace, level, digest: session.digest });
      setSession(null);
      await reloadCatalog();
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
      await reloadCatalog();
    } finally {
      setBusy(false);
    }
  };
  // After an unknown outcome the fault stays until a read answers: a
  // failed reload must not look like the move was settled.
  const reloadAfterUnknown = async () => {
    if (await reloadCatalog()) {
      setFault('');
      setUnknown(false);
    }
  };
  // A build that installed its skill changed the catalog and the changes
  // list the way a revert does: both re-read under the sent filters.
  const buildInstalled = () => {
    setChangesRev((n) => n + 1);
    void reloadCatalog();
  };
  // A finished reset or a reload offer reads the list and the changes
  // again: the summary the reset action gates on is part of the page
  // answer, and the wipe retired every proposal the Changes section lists.
  const reloadAll = async () => {
    setChangesRev((n) => n + 1);
    await reloadCatalog();
  };
  const resetDone = async (result) => {
    toast(resetNotice(result));
    await reloadAll();
  };

  const choices = workspaceChoices(s.projects.items);
  if (workspace && !choices.some((opt) => opt.value === workspace)) choices.push({ value: workspace, text: workspace });
  const filtered = query.trim() !== '' || group !== '';
  const live = session ? rows.find((row) => row.name === session.name && !hiddenRef.current.has(row.name)) : null;
  const selRow = sel ? rows.find((row) => row.name === sel && !hiddenRef.current.has(row.name)) : null;
  // items is the list's row set: the loaded rows in the server's group
  // order with a header item wherever row.group changes.
  const items = useMemo(() => {
    const out = [];
    let prev = null;
    for (const row of rows) {
      if (hiddenRef.current.has(row.name)) continue;
      const g = typeof row.group === 'string' ? row.group : '';
      if (g !== prev) {
        if (g !== '') out.push({ header: true, group: g });
        prev = g;
      }
      out.push(row);
    }
    return out;
  }, [rows]);
  // groupOptions is the group filter: every group the server counted, plus
  // the active one even when its count is zero.
  const groupOptions = [{ value: '', text: 'All groups' }, ...SKILL_GROUPS
    .filter(([key]) => group === key || (counts[key] ?? 0) > 0)
    .map(([key, label]) => ({ value: key, text: `${label} (${counts[key] ?? 0})` }))];
  // The narrow layout shows one bounded slice of items at a time; the
  // slice index clamps when rows shrink the list.
  const pageCount = Math.max(1, Math.ceil(items.length / NARROW_PAGE));
  const curPage = Math.min(page, pageCount - 1);
  const pageItems = items.slice(curPage * NARROW_PAGE, (curPage + 1) * NARROW_PAGE);
  const nextDisabled = narrowBusy || (curPage >= pageCount - 1 && !snap?.hasMore);
  // listResetKey is the wide list's "new filter is a new target" signal:
  // it names the params the last head read answered with, so a filter
  // change returns the scroll to the top once while a paging append or a
  // same-filter reload keeps it.
  const listResetKey = snap?.params ? JSON.stringify([snap.params.q, snap.params.group]) : undefined;
  if (absent) return null;

  const hidePage = (err) => {
    noteSkillsRoute(err);
    setAbsent(true);
  };

  // renderGroupHeader is the plain group label both layouts share; the
  // narrow pager inlines the same header inside its bounded slice.
  const renderGroupHeader = (item) => html`<div class="flex w-full items-center px-3 pt-3 pb-1 text-xs font-medium text-muted" data-group-header=${item.group}>${skillGroupLabel(item.group) || item.group}</div>`;

  const renderItem = (item) => (item.header
    ? renderGroupHeader(item)
    : html`<${SkillRow} row=${item} selected=${sel === item.name} />`);

  // renderNarrowItem is the document-flow row: SkillRow carries its own
  // click because no windowed wrapper sits above it.
  const renderNarrowItem = (item) => (item.header
    ? renderGroupHeader(item)
    : html`<${SkillRow} row=${item} selected=${sel === item.name} onClick=${() => pick(item)} />`);

  // The narrow pager's moves are slice changes, never fetches: only Next
  // on the last loaded slice can still need the next server page.
  // Previous never refetches.
  const focusNarrowTop = () => {
    requestAnimationFrame(() => narrowTopRef.current?.focus());
  };
  const narrowPrev = () => {
    if (curPage === 0) return;
    setPage(curPage - 1);
    focusNarrowTop();
  };
  const narrowNext = async () => {
    if (narrowBusyRef.current) return;
    if (curPage < pageCount - 1) {
      setPage(curPage + 1);
      focusNarrowTop();
      return;
    }
    const c = collRef.current?.ctl;
    if (!c || !snap?.hasMore) return;
    narrowBusyRef.current = true;
    setNarrowBusy(true);
    const before = c.getState().rows.length;
    await c.loadNext();
    narrowBusyRef.current = false;
    setNarrowBusy(false);
    // Rows that did not grow — an error, an aborted read — leave the page
    // where it is so Next stays a retry.
    if (c.getState().rows.length > before) {
      setPage(curPage + 1);
      focusNarrowTop();
    }
  };

  const retryFirst = () => {
    const c = collRef.current?.ctl;
    if (!c) return;
    const p = { q: query, group };
    sentRef.current = p;
    void c.loadFirst(p).then(() => setListRev((n) => n + 1));
  };

  return html`<div ref=${rootRef} data-fill=${wide && tab.id === 'browse' ? '' : undefined}>
    <${PageHeader} title="Skills" desc="The skills every thread can use, and what the loop learned." class="mb-4"
      action=${(tab.id === 'browse' || tab.id === 'changes') && html`<search class="w-full sm:w-64">
        <${Select} label="Workspace" value=${workspace} options=${choices} search=${choices.length > 8} onChange=${pickWorkspace} />
      </search>`} />

    <${Tabs} label="Skills" tabs=${SKILL_TABS} current=${tab.id} class="mb-4 shrink-0" />

    ${tab.id === 'browse' && meta.diagnostics.length > 0 && html`<div role="status" class="mb-4 shrink-0">
      <${Disclosure} label=${`Some skills could not be read (${meta.diagnostics.length})`}>
        <ul class="mt-1 max-h-32 overflow-y-auto text-sm text-muted list-disc ps-8">${meta.diagnostics.map((line, i) => html`<li key=${i} class="break-words">${line}</li>`)}</ul>
      </${Disclosure}>
    </div>`}

    ${tab.id === 'settings' && html`<${ModeStrip} />`}
    ${tab.id === 'settings' && !reviewFailed && html`<${SkillLibraryReset} summary=${meta.reset} onDone=${resetDone} onReload=${reloadAll} />`}

    ${tab.id === 'changes' && html`<${ChangesSection} workspace=${workspace} revision=${changesRev} focus=${focusChange}
      onFocusHandled=${() => setFocusChange('')} onReverted=${() => void reloadCatalog()} onRouteMissing=${hidePage} />`}

    ${tab.id === 'review' && reviewPending && html`<div aria-busy="true" class="flex flex-col gap-2">${[0, 1, 2].map((i) => html`<div key=${i} class="skeleton h-[68px] rounded-xl"></div>`)}</div>`}
    ${(tab.id === 'review' || tab.id === 'settings') && reviewFailed && html`<${ErrorBlock} title="Could not load skills" message=${snap?.error || ''} onRetry=${retryFirst} />`}
    ${tab.id === 'review' && !reviewPending && !reviewFailed && html`<${ReviewSection} rows=${meta.review}
      onViewChange=${(id) => { setFocusChange(id); navigate('#/settings/skills/changes'); }} />`}

    ${tab.id === 'review' && html`<${BuildSection} projects=${s.projects.items} onInstalled=${buildInstalled} />`}

    ${tab.id === 'browse' && !settled && html`<div aria-busy="true" class="flex flex-col gap-2">${[0, 1, 2].map((i) => html`<div key=${i} class="skeleton h-[68px] rounded-xl"></div>`)}</div>`}

    ${tab.id === 'browse' && settled && html`<div class="skills-pane" data-view=${sel && view === 'detail' ? 'detail' : 'list'}>
      <div class="skills-split">
      <div class="skills-catalog">
        <div class="mb-2 shrink-0 flex flex-col gap-2">
          <div class="relative">
            <${Icon} name="search" size=${13} class="absolute left-2.5 top-1/2 -translate-y-1/2 text-faint pointer-events-none" />
            <${TextInput} inputRef=${searchRef} class="pl-7" placeholder=${SKILLS_SEARCH_PLACEHOLDER} aria-label=${SKILLS_SEARCH}
              value=${query} onInput=${(e) => setQuery(e.target.value)} />
          </div>
          <${Select} label=${SKILL_GROUPS_LABEL} value=${group} options=${groupOptions} onChange=${setGroup} />
        </div>
        ${status === 'loading' && html`<div aria-busy="true" class="flex flex-col gap-2">${[0, 1, 2].map((i) => html`<div key=${i} class="skeleton h-[68px] rounded-xl"></div>`)}</div>`}
        ${status === 'error' && rows.length === 0 && html`<${ErrorBlock} title="Could not load skills" message=${snap?.error || ''} onRetry=${retryFirst} />`}
        ${status !== 'loading' && !(status === 'error' && rows.length === 0) && (catalog === 0
          ? html`<${EmptyState} icon="file" title="No skills in this list"
                desc="Nothing is installed in the roots this list reads." />`
          : filtered && total === 0
            ? html`<${EmptyState} icon="search" title=${SKILLS_NO_MATCH}
                action=${html`<${Button} kind="ghost" onClick=${() => { setQuery(''); setGroup(''); }}>${SKILLS_CLEAR_FILTER}</${Button}>`} />`
            : wide
              ? html`<div class="flex-1 min-h-0"><${WindowedList}
                key=${workspace} items=${items} keyOf=${skillItemKey} renderRow=${renderItem} height="100%" estimateRowHeight=${52}
                isSelectable=${skillItemSelectable} onActivate=${pick} activeKey=${sel}
                restoreKey=${'skills:' + workspace} resetKey=${listResetKey} ariaLabel="Skills"
                onEndReached=${() => void collRef.current?.ctl.loadNext()} /></div>`
              : html`<div>
                <div ref=${narrowTopRef} role="list" aria-label="Skills" tabIndex=${-1} class="skills-narrow-list outline-none">
                  ${pageItems.map((item) => html`<div key=${skillItemKey(item)} role="listitem">${renderNarrowItem(item)}</div>`)}
                </div>
                <div class="mt-3 flex items-center justify-between gap-2">
                  <${Button} kind="ghost" disabled=${curPage === 0} onClick=${narrowPrev}>Previous</${Button}>
                  <span class="text-xs text-faint">Page ${curPage + 1}</span>
                  <${Button} kind="ghost" busy=${narrowBusy} disabled=${nextDisabled} onClick=${narrowNext}>${narrowBusy ? 'Loading…' : 'Next'}</${Button}>
                </div>
              </div>`)}
      </div>
      <div class="skills-detail">
        <${Button} kind="ghost" class="skills-back mb-3 -ms-2" onClick=${back}><${Icon} name="chevronLeft" size=${14} />Back</${Button}>
        ${goneNote && html`<p role="status" class="mb-3 text-sm text-muted">${goneNote}</p>`}
        ${sel
          ? html`<${SkillDetail} key=${`${sel}|${workspace}`} name=${sel} workspace=${workspace} rev=${listRev} row=${selRow}
            onGone=${detailGone} onMove=${open} onDeleted=${forgetRow} onReload=${reloadCatalog} onDigest=${setDetailDigest} />`
          : html`<${EmptyState} icon="eye" desc=${SKILL_SELECT_HINT} />`}
      </div>
      </div>
    </div>`}

    ${session && html`<${MoveDialog} key=${session.name} session=${session} live=${live}
      freshDigest=${detailDigest?.name === session.name ? detailDigest.digest : undefined}
      fault=${fault} unknown=${unknown} busy=${busy}
      onClose=${() => !busy && setSession(null)} onSave=${save} onReload=${reloadAfterUnknown} />`}
  </div>`;
}

// skillItemSelectable keeps group headers out of the windowed list's
// keyboard and activation path.
const skillItemSelectable = (item) => !item?.header;

// NARROW_PAGE bounds the document-flow slice a phone shows at once;
// skillRowKey is the collection's row identity — the name the server
// guarantees unique. skillItemKey keys the list items; a header borrows
// a '/'-prefixed key no skill name can carry (a name is one path segment).
const NARROW_PAGE = 20;
const skillRowKey = (row) => row?.name || '';
const skillItemKey = (item) => (item?.header ? '/' + item.group : skillRowKey(item));

// SkillRefMenu is the hover "more" a catalog row carries for its one
// action — the same popover the Files rows use. The button hides until the
// wrapper is hovered; the popover stays a sibling so an open menu does not
// vanish on pointer leave.
function SkillRefMenu({ name, candidate }) {
  const [open, setOpen] = useState(false);
  return html`<span class="relative shrink-0">
    <${IconButton} icon="more" size=${13} label=${'Skill actions: ' + name}
      class="size-7 text-faint invisible group-hover/ref:visible group-focus-within/ref:visible [@media(pointer:coarse)]:visible"
      onClick=${() => setOpen(!open)} />
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="bottom-end" label="Skill actions" class="sm:w-52 py-1">
      <${ReferenceMenuItem} candidate=${candidate} onDone=${() => setOpen(false)} />
    </${Popover}>
  </span>`;
}

// SkillRow is one catalog line: name and state, then the description's first
// line. Everything else about the skill is in the detail pane, which the
// windowed row around it opens. A row with a path is also a reference source
// — action and R key only, no drag: the composer is not on this page.
function SkillRow({ row, selected, onClick }) {
  const candidate = row.path ? { kind: 'skill', id: row.path, name: row.name, detail: row.description || '' } : null;
  const btn = html`<button type="button" aria-current=${selected ? 'true' : undefined} data-catalog-row=${row.name}
    onClick=${onClick}
    class=${cx('min-w-0 w-full flex flex-col gap-0.5 text-left rounded-md px-3 py-2 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent', selected ? 'bg-raised' : 'hover:bg-hover')}>
    <span class="w-full flex items-baseline gap-2">
      <span class="flex-1 min-w-0 truncate text-sm font-medium" title=${row.name}>${row.name}</span>
      <span class=${cx('shrink-0 text-2xs', row.changedCause ? 'text-warn' : 'text-faint')}>${row.changedCause ? SKILL_ROW_CHANGED : skillLabel(row)}</span>
    </span>
    ${row.description && html`<span class="w-full truncate text-xs text-muted">${row.description}</span>`}
  </button>`;
  return candidate
    ? html`<${ReferenceSource} candidate=${candidate} drag=${false} class="flex items-center gap-1">${btn}<${SkillRefMenu} name=${row.name} candidate=${candidate} /></${ReferenceSource}>`
    : btn;
}

// SkillDetail reads one skill once per selection — and again when the
// catalog reloads (rev) or the selection changes, since the detail answer
// carries the digest the move and delete witness against. Only that
// first read may skeleton: a rev bump or a notice re-reads quietly, and
// the document on screen stays until the fresh one lands. The tree lists
// what the server walked; a supporting file's text is read on selection,
// never for the whole tree at once.
function SkillDetail({ name, workspace, rev, row, onGone, onMove, onDeleted, onReload, onDigest }) {
  const [st, setSt] = useState({ status: 'loading', doc: null, error: '' });
  const seq = useRef(0);
  // docRef is the last document this detail showed: a quiet read that
  // fails over one is silent, while one with nothing shown must surface
  // its error — the same rule useLiveRead applies.
  const docRef = useRef(null);

  const load = async (quiet = false) => {
    const mine = ++seq.current;
    if (!quiet) setSt((s) => ({ ...s, status: 'loading', error: '' }));
    try {
      const r = await api.skill(name, workspace);
      if (mine !== seq.current) return;
      const doc = r?.data;
      if (!doc || typeof doc !== 'object' || typeof doc.name !== 'string') {
        setSt({ status: 'error', doc: null, error: 'The skill did not come back as a document.' });
        return;
      }
      docRef.current = doc;
      onDigest?.({ name: doc.name, digest: typeof doc.digest === 'string' ? doc.digest : '' });
      setSt({ status: 'ready', doc, error: '' });
    } catch (err) {
      if (mine !== seq.current) return;
      if (err instanceof ApiError && err.status === 404) {
        setSt({ status: 'error', doc: null, error: SKILL_DETAIL_GONE });
        onGone?.(name);
        return;
      }
      if (quiet && docRef.current) return;
      setSt({ status: 'error', doc: null, error: errorText(err) });
    }
  };
  useEffect(() => { load(); }, [name, workspace]);
  // rev is the page's own catalog reload — a move, a delete, a reset — so
  // the detail re-reads quietly; the document stays until it lands.
  const seenRev = useRef(rev);
  useEffect(() => {
    if (rev === seenRev.current) return;
    seenRev.current = rev;
    void load(true);
  }, [rev]);
  // skill, plugin, and setting notices re-read the open skill the same
  // quiet way.
  useFreshness(['skill', 'plugin', 'setting'], () => { void load(true); });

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
    return html`<div class="rounded-xl border border-line bg-panel p-4"><${ErrorBlock} title=${SKILL_DETAIL_FAILED} message=${st.error} onRetry=${() => load()} /></div>`;
  }
  // key= digest remounts the body when the file changed, so cached file
  // text and the open file never describe bytes the server replaced.
  return html`<${SkillDetailBody} key=${st.doc.digest || name} doc=${st.doc} name=${name} workspace=${workspace} row=${row}
    onMove=${onMove} onDeleted=${onDeleted} onReload=${onReload} />`;
}

// SkillDetailBody is the ready detail: header, file tree, and the preview.
// It mounts once per skill read, so its hooks never change order. The
// header's action slot carries the catalog's old row actions — Change and
// Delete — for the selected skill until the detail layout places them.
function SkillDetailBody({ doc, name, workspace, row, onMove, onDeleted, onReload }) {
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
    if (!node) return html`<p class="text-sm text-muted">${SKILL_TREE_EMPTY}</p>`;
    if (kind === 'binary' || kind === 'oversize') {
      return html`<div class="flex flex-col gap-1">
        <p class="text-sm font-medium break-words">${node.name}</p>
        <p class="text-xs text-faint break-words">${bytesText(node.size)} · ${kind === 'binary' ? SKILL_NOT_PREVIEWABLE_BINARY : SKILL_NOT_PREVIEWABLE_OVERSIZE}</p>
      </div>`;
    }
    if (served) {
      return html`<${ServedPreview} doc=${doc} kind=${kind} raw=${raw} onRaw=${setRaw} docPath=${row?.path || ''} />`;
    }
    if (!fstate || fstate.status === 'loading') {
      return html`<div aria-busy="true" class="skeleton h-40 rounded-lg"></div>`;
    }
    if (fstate.status === 'error') {
      return html`<${ErrorBlock} title=${SKILL_FILE_FAILED} message=${fstate.error} onRetry=${() => loadFile(node.path)} />`;
    }
    // The supporting file's own path — the skill's folder plus its tree
    // path — is the document relative links inside it resolve from.
    const docPath = row?.path ? row.path.replace(/[^\\/]+$/, '') + node.path : '';
    return html`<${FileBody} kind=${kind} text=${fstate.content} truncated=${fstate.truncated} docPath=${docPath} />`;
  })();

  const canMove = row ? skillMovable(row) : false;
  const canDelete = row ? skillDeletable(row) : false;

  return html`<div class="overflow-hidden rounded-xl border border-line bg-panel">
    <div class="border-b border-line px-4 py-3">
      <div class="flex flex-wrap items-center gap-2">
        <span class="min-w-0 text-base font-semibold break-words">${doc.name}</span>
        ${doc.command && html`<span class="text-xs rounded-md border border-line px-1.5 py-0.5">${SKILL_COMMAND}</span>`}
        ${row && html`<span class="inline-flex items-center gap-1 text-xs rounded-md border border-line px-1.5 py-0.5">${skillLabel(row)}</span>`}
        <span class="text-xs text-faint">${sourceLabel(doc.source)}</span>
        ${(canMove || canDelete) && html`<div class="ms-auto flex items-center gap-2">
          ${canMove && html`<${Button} onClick=${() => onMove?.(row, doc.digest)}>Change</${Button}>`}
          ${canDelete && html`<${DeleteSkill} row=${row} digest=${doc.digest} workspace=${workspace} onGone=${onDeleted} onReload=${onReload} />`}
        </div>`}
      </div>
      ${doc.description && html`<p class="mt-1 text-sm text-muted break-words">${doc.description}</p>`}
      ${row?.path && html`<p class="mt-1 text-xs text-faint break-all">${row.path}</p>`}
      ${row?.tracked === false && html`<p class="mt-1 text-xs text-faint">${UNTRACKED_REASON}</p>`}
    </div>
    <div class="flex flex-col">
      <div class="border-b border-line p-2 max-h-96 overflow-auto">
        <p class="px-2 pb-1 text-xs font-medium text-faint">${SKILL_FILES}</p>
        ${tree.length === 0
          ? html`<p class="px-2 text-xs text-faint">${SKILL_TREE_EMPTY}</p>`
          : html`<${SkillTree} nodes=${tree} selected=${node?.kind === 'file' ? node.path : ''} onOpen=${(n) => n.kind === 'file' && setFile(n.path)} />`}
        ${doc.truncated && html`<p class="px-2 pt-2 text-xs text-faint">${SKILL_TREE_TRUNCATED}</p>`}
      </div>
      <div class="min-w-0 p-4">${preview}</div>
    </div>
  </div>`;
}

// SkillTree draws the server's flat rows as nested folders. Folders expand
// and collapse; every node is a button, so the tree is keyboard-readable.
function SkillTree({ nodes, selected, onOpen }) {
  return html`<ul class="flex flex-col">${nodes.map((n) => html`<${TreeNode} key=${n.path} node=${n} selected=${selected} onOpen=${onOpen} />`)}</ul>`;
}

const treeBtn = 'flex w-full items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-sm text-muted hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent';

function TreeNode({ node, selected, onOpen }) {
  const [open, setOpen] = useState(false);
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
      ${note && html`<span class="ms-auto shrink-0 truncate text-2xs text-faint">${bytesText(node.size)} · ${note}</span>`}
    </button>
  </li>`;
}

// ServedPreview is the skill's own file — SKILL.md, or a plugin command
// row's one file: the declared frontmatter keys as stacked lines (name and
// description already sit in the header, so they are not repeated), a
// raw/formatted toggle, and the body through the shared Markdown profile.
function ServedPreview({ doc, kind, raw, onRaw, docPath = '' }) {
  const fm = frontmatterRows(doc);
  return html`<div class="flex flex-col gap-3">
    ${fm.length > 0 && html`<div class="rounded-lg border border-line bg-raised/60 px-3 py-2.5">
      <div class="flex flex-col gap-1">
        ${fm.map((r) => html`<p key=${r.key} class="text-sm"><span class="text-faint">${r.key}:</span> <span class="break-words">${r.value}</span></p>`)}
      </div>
    </div>`}
    <div><${Button} kind="ghost" class="h-7 px-2 text-xs" onClick=${() => onRaw(!raw)}>${raw ? SKILL_FORMATTED : SKILL_RAW}</${Button}></div>
    ${raw
      ? html`<pre class="max-h-[36rem] overflow-auto whitespace-pre-wrap break-words rounded-lg border border-line bg-raised p-3 font-mono text-xs">${typeof doc.body === 'string' ? doc.body : ''}</pre>`
      : kind === 'markdown'
        ? html`<${MdBody} text=${skillBodyText(doc.body)} docPath=${docPath} />`
        : html`<pre class="max-h-[36rem] overflow-auto whitespace-pre-wrap break-words rounded-lg border border-line bg-raised p-3 font-mono text-xs">${typeof doc.body === 'string' ? doc.body : ''}</pre>`}
  </div>`;
}

// FileBody renders one fetched supporting file: Markdown through the shared
// profile, other text plain in a scroll region, with the cut note when the
// server says the read was truncated.
function FileBody({ kind, text, truncated, docPath = '' }) {
  return html`<div class="flex flex-col gap-2">
    ${kind === 'markdown'
      ? html`<${MdBody} text=${text} docPath=${docPath} />`
      : html`<pre class="max-h-[36rem] overflow-auto whitespace-pre-wrap break-words rounded-lg border border-line bg-raised p-3 font-mono text-xs">${text}</pre>`}
    ${truncated && html`<p class="text-xs text-faint">${SKILL_FILE_TRUNCATED}</p>`}
  </div>`;
}

// MdBody renders Markdown through the app's one profile — the same
// sanitizer, code highlighting, and copy delegation the transcript uses.
// docPath is the absolute path of the file being shown: a relative link or
// picture inside it then resolves from that file's folder, not nowhere.
function MdBody({ text, cls = '', docPath = '' }) {
  const ref = useRef(null);
  const docURL = docPath ? '/api/files?' + new URLSearchParams({ path: docPath }) : '';
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    renderInto(el, text || '', { docURL });
    return () => disposeTree(el);
  }, [text, docURL]);
  return html`<div ref=${ref} class=${cx('md text-sm', cls)} onClick=${(e) => { if (!openFileLink(e) && !openDiagramLink(e)) handleCopyClick(e); }} onKeyDown=${openDiagramKey}></div>`;
}

// ModeStrip shows the mode the finished-turn hooks read from live settings.
function ModeStrip() {
  const [mode, setMode] = useState({ status: 'loading', value: '', utility: false, error: '', refused: '' });
  const [busy, setBusy] = useState(false);
  const [waited, setWaited] = useState(0);
  const seq = useRef(0);
  const modeRef = useRef(mode);
  modeRef.current = mode;

  const load = async (quiet = false) => {
    const mine = ++seq.current;
    if (!quiet) setMode((m) => ({ ...m, status: 'loading', error: '', refused: '' }));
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
      // A quiet read that fails keeps the strip it had — 'ready' and
      // 'absent' are both answers it already showed; with neither, the
      // error must show.
      if (quiet && (modeRef.current.status === 'ready' || modeRef.current.status === 'absent')) return;
      setMode({ status: 'error', value: '', utility: false, error: errorText(err), refused: '' });
    }
  };
  useEffect(() => { load(); }, []);
  // setting notices — this strip's own save included — re-read quietly.
  useFreshness(['setting'], () => { void load(true); });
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
    return html`<div class="mb-6"><${ErrorBlock} title=${MODE_READ_FAILED} message=${mode.error} onRetry=${() => load()} /></div>`;
  }
  const saveNote = modeSaveNote(busy ? waited : 0);
  const noModel = mode.value === 'suggest' && !mode.utility;
  return html`<section aria-label="Skill improvement mode" class="mb-6 rounded-xl border border-line bg-panel px-4 py-3.5">
    <div class="flex flex-col gap-3 lg:flex-row lg:items-start lg:gap-4">
      <div class="min-w-0 flex-1">
        <p class="text-sm font-medium">Skill improvement</p>
        <p class="mt-1 text-sm text-muted">${modeSentence(mode.value)}</p>
      </div>
      <div class="flex w-full lg:w-auto gap-1 p-0.5 rounded-lg bg-raised border border-line text-sm" role="radiogroup" aria-label="Skill improvement mode">
        ${MODE_VALUES.map((value) => html`<button key=${value} type="button" role="radio" aria-checked=${mode.value === value}
          disabled=${busy} class=${cx('flex-1 lg:flex-none px-3 h-8 rounded-md disabled:opacity-60', mode.value === value ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')}
          onClick=${() => choose(value)}>${MODE_LABEL[value]}</button>`)}
      </div>
    </div>
    ${noModel && html`<p class="mt-2 text-sm">${MODE_NO_MODEL}</p>`}
    ${mode.refused && html`<p role="alert" class="mt-2 text-sm">${mode.refused}</p>`}
    ${saveNote && html`<p role="status" class="mt-2 text-sm text-muted">${saveNote}</p>`}
  </section>`;
}

// DeleteSkill is the Learned-row action. Confirmation names the file and the
// ownership record; the row leaves only after 2xx or 404. The digest the
// server compares is the detail read's, never a list row's.
function DeleteSkill({ row, digest, workspace, onGone, onReload }) {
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
      await api.deleteSkill(row.name, { workspace, digest });
      setOpen(false);
      onGone(row.name);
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
    <${Button} kind="danger" disabled=${busy} onClick=${() => { setFault(''); setUnknown(false); setOpen(true); }}>${DELETE_ACTION}</${Button}>
    ${open && html`<${Dialog} open=${true} onClose=${() => !busy && setOpen(false)} title=${deleteConfirmTitle(row.name)}
      footer=${html`<${Button} kind="ghost" disabled=${busy} onClick=${() => setOpen(false)}>${DELETE_KEEP}</${Button}>
        <${Button} kind="danger" busy=${busy} disabled=${busy} onClick=${confirm}>${label}</${Button}>`}>
      <p class="text-sm text-muted">${deleteConfirmBody(row.name)}</p>
      ${fault && html`<p role="alert" class="mt-3 text-sm">${fault}</p>`}
      ${still && html`<p role="status" class="mt-3 text-sm text-muted">${still}</p>`}
      ${unknown && html`<div class="mt-2"><${Button} kind="ghost" disabled=${busy} onClick=${async () => { setOpen(false); await onReload(); }}>Reload list</${Button}></div>`}
    </${Dialog}>`}
  </div>`;
}

// DecidedSection is read-only history under the catalog. A missing route
// removes the section entirely — never the empty sentence, and never the page.
// revision bumps after Accept/Dismiss so the list refreshes without a remount.
function MoveDialog({ session, live, freshDigest, fault, unknown, busy, onClose, onSave, onReload }) {
  const [choice, setChoice] = useState(live?.level === 'agent' ? 'agent' : 'user');
  const faultRef = useRef(null);
  // Stale is a row that left the loaded pages, or a file whose digest moved
  // since the dialog opened — the detail read's freshest answer wins over
  // the digest the dialog opened on.
  const stale = !live || (freshDigest != null && session.digest !== '' && freshDigest !== session.digest);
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
      ${live?.description && html`<p class="text-sm text-muted break-words">${live.description}</p>`}
      ${live?.path && html`<p class="mt-1 text-xs text-faint break-all">${live.path}</p>`}
      ${causeShown && html`<p id="skill-hand-back" class="mt-3 text-sm">${cause}</p>`}
      ${fault && html`<p ref=${faultRef} tabIndex=${-1} role="alert" class="mt-3 text-sm">${fault}</p>`}
      ${fault && unknown && html`<div class="mt-2"><${Button} kind="ghost" disabled=${busy} onClick=${onReload}>Reload list</${Button}></div>`}
      ${!fault && !live && html`<p role="alert" class="mt-3 text-sm">${SKILL_GONE}</p>`}
      ${!fault && live && stale && html`<p role="status" class="mt-3 text-sm">This file changed after you opened it. Close this and open it again to decide on the current file.</p>`}
      ${live && html`<fieldset class="mt-4 border-0 p-0 m-0" aria-describedby=${causeShown ? 'skill-hand-back' : undefined}>
        <legend class="text-sm font-medium mb-1">Who may change it</legend>
        <div class="flex gap-1 p-0.5 rounded-lg bg-raised border border-line w-fit text-sm" role="radiogroup" aria-label="Who may change it">
          ${[['user', 'Only you'], ['agent', 'Loop may change']].map(([value, text]) => html`<button key=${value} data-level=${value} type="button" role="radio"
            aria-checked=${choice === value} disabled=${stale || busy}
            class=${cx('px-3 h-8 rounded-md disabled:opacity-60', choice === value ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')}
            onClick=${() => setChoice(value)}>${text}</button>`)}
        </div>
      </fieldset>`}
    </form>
  </${Dialog}>`;
}

// ReviewSection shows each scope's last review pass from the contract: the
// result sentence, the server's reason, the pass's age, the iteration count
// toward the next one, and links to the review thread and the change it
// applied. The tab mounts it even with no rows — an answered empty review
// list is the one line saying no pass has run yet.
function ReviewSection({ rows, onViewChange }) {
  return html`<section aria-label=${REVIEW_HEADING} class="mb-6">
    <h3 class="text-lg font-semibold">${REVIEW_HEADING}</h3>
    <p class="text-xs text-faint mt-0.5">${REVIEW_SUB}</p>
    ${rows.length === 0 && html`<${EmptyState} class="mt-3" desc=${REVIEW_NEVER} />`}
    ${rows.length > 0 && html`<ul class="mt-3 rounded-xl border border-line bg-panel divide-y divide-line">
      ${rows.map((row) => html`<li key=${row.scope} class="px-4 py-3.5">
        <div class="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
          <div class="min-w-0 flex flex-col gap-1">
            <div class="flex flex-wrap items-center gap-2">
              <span class="text-sm font-medium break-words">${row.label || row.scope}</span>
              ${row.lastPassAt && html`<span class="text-xs text-faint">${relTime(row.lastPassAt)}</span>`}
            </div>
            <p class="text-sm text-muted break-words">${reviewLine(row)}</p>
            ${(row.progress || []).filter((p) => p.iterations > 0).map((p) => html`<p key=${p.roomId} class="text-xs text-faint">${p.name} — ${p.iterations} ${REVIEW_SINCE}</p>`)}
          </div>
          <div class="flex w-full sm:w-auto flex-col sm:flex-row sm:items-center gap-2 shrink-0">
            ${row.roomId && html`<a class="text-xs text-accent hover:underline self-center" href=${'#/c/' + encodeURIComponent(row.roomId)}>${REVIEW_OPEN_THREAD}</a>`}
            ${row.lastChangeId && html`<${Button} class="w-full sm:w-auto" onClick=${() => onViewChange?.(row.lastChangeId)}>${REVIEW_VIEW_CHANGE}</${Button}>`}
          </div>
        </div>
      </li>`)}
    </ul>`}
  </section>`;
}

// BuildSection is the owner's way to start a skill build without waiting
// for the review pass: a topic, an optional brief, and an optional
// reference project picked through the shared searchable picker — the
// project list grows without bound, so the picker windows its rows and the
// caller filters. The draft and the last started room's link are kept in
// lib/skills.js, so leaving the page and coming back lands where the owner
// left it. A refused start keeps the draft; an accepted one clears it.
function BuildSection({ projects, onInstalled }) {
  const kept = skillBuildDraftState();
  const [topic, setTopic] = useState(kept.topic);
  const [brief, setBrief] = useState(kept.brief);
  const [project, setProject] = useState(kept.project);
  const [started, setStarted] = useState(kept.started);
  const [query, setQuery] = useState('');
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState('');

  useEffect(() => {
    keepSkillBuildDraft({ topic, brief, project, started });
  }, [topic, brief, project, started]);

  const projectItems = useMemo(() => {
    const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
    return (projects || [])
      .filter((p) => words.every((w) => (p.name || '').toLowerCase().includes(w)))
      .map((p) => ({ value: p.id, text: p.name }));
  }, [projects, query]);

  const projectText = project
    ? ((projects || []).find((p) => p.id === project)?.name || project)
    : BUILD_PROJECT_NONE;

  const start = async () => {
    const t = topic.trim();
    if (!t || busy) return;
    setBusy(true);
    setFault('');
    try {
      const r = await api.startSkillBuild({ topic: t, brief: brief.trim(), project });
      setStarted(r?.conversationId || '');
      setTopic('');
      setBrief('');
      setProject('');
      setQuery('');
    } catch (err) {
      setFault(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  // An edit clears a shown refusal, so a stale error never sits beside a
  // draft it did not refuse; the kept started link may show again after.
  const edit = (set) => (v) => { set(v); setFault(''); };

  return html`<section aria-label=${BUILD_HEADING} class="mb-6">
    <h3 class="text-lg font-semibold">${BUILD_HEADING}</h3>
    <p class="text-xs text-faint mt-0.5">${BUILD_SUB}</p>
    <form class="mt-3 rounded-xl border border-line bg-panel px-4 py-3.5 flex flex-col gap-3" onSubmit=${(e) => { e.preventDefault(); void start(); }}>
      <${Field} label=${BUILD_TOPIC_LABEL}>
        <${TextInput} maxlength="200" value=${topic} placeholder=${BUILD_TOPIC_PLACEHOLDER}
          onInput=${(e) => edit(setTopic)(e.target.value)} />
      </${Field}>
      <${Field} label=${BUILD_BRIEF_LABEL}>
        <${TextArea} class="h-auto min-h-16" maxlength="8000" rows="3" value=${brief}
          placeholder=${BUILD_BRIEF_PLACEHOLDER} onInput=${(e) => edit(setBrief)(e.target.value)} />
      </${Field}>
      <div class="flex flex-col gap-1">
        <span class="text-sm font-medium">${BUILD_PROJECT_LABEL}</span>
        <${OptionSearch} label=${BUILD_PROJECT_LABEL} value=${project} text=${projectText}
          none=${{ value: '', text: BUILD_PROJECT_NONE }} items=${projectItems} query=${query} onQuery=${setQuery}
          status="ready" placeholder="Search projects" emptyText="No projects match."
          onPick=${edit(setProject)} />
        <p class="text-xs text-faint">${BUILD_PROJECT_HINT}</p>
      </div>
      ${fault && html`<p role="alert" class="text-sm text-bad">${fault}</p>`}
      <div class="flex flex-wrap items-center gap-3">
        <${Button} kind="primary" type="submit" busy=${busy} disabled=${!topic.trim()}>${busy ? BUILD_STARTING : BUILD_START}</${Button}>
        ${!fault && started && html`<span class="flex items-center gap-2 text-sm">
          <span class="text-muted">${BUILD_STARTED}</span>
          <a class="text-accent hover:underline" href=${'#/c/' + encodeURIComponent(started)}>${BUILD_OPEN_THREAD}</a>
        </span>`}
      </div>
    </form>
    <${BuildList} started=${started} onInstalled=${onInstalled} />
  </section>`;
}

// The status word a build row carries is the fusion peer read — Working,
// Waiting on you, Failed — so a build in flight or one that died says so
// without opening its thread. Idle and empty say nothing.
const BUILD_STATE_TONE = { accent: 'text-accent', muted: 'text-muted', warn: 'text-warn', bad: 'text-bad', faint: 'text-faint' };

// buildRowTitle drops the room-title prefix the builder stamps on, so the
// row names the topic; a room with no usable title falls back like the
// thread list's own.
function buildRowTitle(row) {
  return (row?.title || '').replace(/^Skill build · /, '') || 'Untitled thread';
}

// BuildList is the Skill review tab's index of builder rooms: the threads
// the ordinary list hides as machinery, newest first, paged like the rest
// of the app. A row opens its room. It loads on mount, re-reads its head
// quietly on a conversation notice, on a turn opening or ending, and once
// after a build starts — the started room is saved by a goroutine after the
// 202, so the post-start read can still miss it; its turn's opening brings
// the row, and the section's started link covers a build that never opens.
// An answered empty list renders nothing at all.
function BuildList({ started, onInstalled }) {
  const collRef = useRef(null);
  if (!collRef.current) {
    const entry = { ctl: null };
    entry.ctl = createPagedCollection({
      key: 'skill-builds',
      paging: 'offset',
      pageSize: 10,
      keyOf: (row) => row.id,
      fetchPage: async ({ offset, limit, signal }) => {
        const r = await api.conversations(offset, limit, { skillBuilds: true, signal });
        const items = Array.isArray(r?.data) ? r.data : null;
        if (items === null) throw new Error('The skill builds list did not come back as a list.');
        const total = typeof r?.page?.total === 'number' ? r.page.total : items.length;
        return { items, hasMore: offset + items.length < total };
      },
    });
    collRef.current = entry;
  }
  const ctl = collRef.current.ctl;
  const [snap, setSnap] = useState(() => ctl.getState());
  useEffect(() => {
    const push = () => setSnap(ctl.getState());
    push();
    const unsub = ctl.subscribe(push);
    const st = ctl.getState();
    if (st.params === undefined) void ctl.loadFirst();
    else void ctl.refreshHead(true);
    return () => { unsub(); ctl.dispose(); };
  }, []);
  // A conversation notice, or a turn opening or ending anywhere, re-reads the
  // head quietly; a failed quiet read keeps the held rows. `started` changing means this section's own build
  // just began — one more quiet head read for the room it minted.
  useFreshness(['conversation', 'activity'], () => { void ctl.refreshHead(true); });
  const seenStart = useRef(started);
  useEffect(() => {
    if (started === seenStart.current) return;
    seenStart.current = started;
    void ctl.refreshHead(true);
  }, [started]);

  const { rows, hasMore, status, error } = snap;
  if (status === 'idle' && rows.length === 0) return null;
  if (status === 'error' && rows.length === 0) {
    return html`<div class="mt-3"><${ErrorBlock} title=${BUILD_LIST_FAILED} message=${error} onRetry=${() => void ctl.loadFirst()} /></div>`;
  }
  return html`<div class="mt-3">
    <h4 class="text-sm font-medium">${BUILD_LIST}</h4>
    ${status === 'loading' && rows.length === 0 && html`<div class="mt-2 flex flex-col gap-2" aria-busy="true">
      ${[1, 2].map((i) => html`<div key=${i} class="skeleton h-14 rounded-xl"></div>`)}
    </div>`}
    ${rows.length > 0 && html`<ul class="mt-2 rounded-xl border border-line bg-panel divide-y divide-line">
      ${rows.map((row) => html`<${BuildRow} key=${row.id} row=${row}
        refreshHead=${() => ctl.refreshHead(true)} onInstalled=${onInstalled} />`)}
    </ul>`}
    ${hasMore && html`<div class="mt-2 flex justify-center">
      <${Button} kind="ghost" onClick=${() => void ctl.loadNext()}>Load more</${Button}>
    </div>`}
    ${status === 'error' && rows.length > 0 && html`<p class="mt-2 text-xs text-bad text-center">Couldn’t refresh — <button type="button" class="underline" onClick=${() => void ctl.refreshHead(true)}>Retry</button></p>`}
  </div>`;
}

// BuildRow is one builder room on the builds list. At rest — the state word
// Idle, empty, or Failed — it says what the build came to: the installed
// skill, the refusal's reason, or that nothing was submitted. A refused
// build offers Submit again: the same recorded create runs again through
// the same rules with no model call. While the room works the row shows
// only its state word — no outcome, no button.
function BuildRow({ row, refreshHead, onInstalled }) {
  const state = fusionPeerState(row);
  const atRest = !state.word || state.word === 'Idle' || state.word === 'Failed';
  const showState = state.word && state.word !== 'Idle';
  const serverOutcome = row.build?.outcome || null;
  // answered is the outcome a submit just returned; it stands until the
  // head re-read carries one at least as new.
  const [answered, setAnswered] = useState(null);
  const outcome = answered && (!serverOutcome || Date.parse(answered.at || '') >= Date.parse(serverOutcome.at || ''))
    ? answered : serverOutcome;
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState('');
  // inFlight guards the same tick a state flag cannot: two clicks before
  // the re-render still send one request.
  const inFlight = useRef(false);

  const submit = async () => {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    setFault('');
    try {
      const r = await api.submitSkillBuild(row.id);
      const o = r?.outcome || null;
      setAnswered(o);
      void refreshHead?.();
      if (o?.result === 'installed') {
        toast(buildInstalledNotice(o.skill));
        onInstalled?.();
      } else {
        toast(BUILD_STILL_REFUSED);
      }
    } catch (err) {
      setFault(errorText(err));
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  };

  const refused = atRest && outcome?.result === 'refused';
  return html`<li class="px-4 py-3.5">
    <div class="flex flex-col gap-2 sm:flex-row sm:items-start sm:justify-between">
      <div class="min-w-0 flex-1 flex flex-col gap-1">
        <div class="flex flex-wrap items-center gap-2">
          <span class="text-sm font-medium break-words">${buildRowTitle(row)}</span>
          ${row.updatedAt && html`<span class="text-xs text-faint">${relTime(row.updatedAt)}</span>`}
          ${showState && html`<span class=${cx('text-xs', BUILD_STATE_TONE[state.tone] || 'text-muted')}>${state.word}</span>`}
        </div>
        ${atRest && outcome?.result === 'installed' && html`<p class="text-xs text-muted break-words">Installed as <span class="font-mono">${outcome.skill}</span></p>`}
        ${refused && html`<p class="text-xs text-warn break-words">Not installed: ${outcome.reason}</p>`}
        ${atRest && !outcome && (state.word === 'Idle' || !state.word) && html`<p class="text-xs text-faint">${BUILD_NO_SKILL}</p>`}
      </div>
      <div class="flex items-center gap-3 shrink-0 self-center sm:self-auto">
        ${refused && html`<${Button} class="h-7 px-2 text-xs" busy=${busy} onClick=${submit}>${busy ? BUILD_SUBMITTING : BUILD_SUBMIT_AGAIN}</${Button}>`}
        <a class="text-xs text-accent hover:underline" href=${'#/c/' + encodeURIComponent(row.id)}>${BUILD_OPEN_THREAD}</a>
      </div>
    </div>
    ${fault && html`<p class="mt-1 text-xs text-bad break-words">${fault}</p>`}
  </li>`;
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
  const stateRef = useRef(state);
  stateRef.current = state;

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
        // A quiet read that answers garbage keeps the list it had; with
        // nothing read yet the error must show.
        if (quiet && stateRef.current.status === 'ready') return;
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
      // A quiet read that fails keeps the items on screen — unless there
      // are none, where the error must show.
      if (quiet && stateRef.current.status === 'ready') return;
      setState({ status: 'error', items: [], error: errorText(err) });
    }
  };
  useEffect(() => { load(revision > 0); }, [workspace, revision]);
  // skill, plugin, and setting notices re-read the changes quietly: the
  // list, the open row's files, and the revert dialog all stay.
  useFreshness(['skill', 'plugin', 'setting'], () => { void load(true); });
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
    <h3 class="text-lg font-semibold">${CHANGES_HEADING}</h3>
    <p class="text-xs text-faint mt-0.5">${CHANGES_SUB}</p>
    ${state.status === 'loading' && html`<div aria-busy="true" class="mt-3">
      ${elapsed >= 1000 && html`<p class="mb-2 text-sm text-muted">${CHANGES_READING}</p>`}
      <div class="flex flex-col gap-2">${[0, 1].map((i) => html`<div key=${i} class="skeleton h-[60px] rounded-xl"></div>`)}</div>
    </div>`}
    ${state.status === 'error' && html`<div class="mt-3"><${ErrorBlock} title=${CHANGES_FAILED} message=${state.error} onRetry=${retry} /></div>`}
    ${state.status === 'ready' && state.items.length === 0 && html`<${EmptyState} class="mt-3" desc=${CHANGES_EMPTY} />`}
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
          <span class="text-sm font-medium break-words">${changeTitle(row)}</span>
          ${reverted && html`<span class="text-xs rounded-md border border-line px-1.5 py-0.5">${CHANGE_REVERTED}</span>`}
          ${row.appliedAt && html`<span class="text-xs text-faint">${relTime(row.appliedAt)}</span>`}
        </div>
        ${row.reason && html`<p class="text-sm text-muted break-words">${row.reason}</p>`}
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
      ? html`<div class="min-w-0 flex-1"><p class="text-sm">${CHANGE_UNREADABLE}</p>${doc.unreadableCause && html`<p class="mt-1 text-sm text-muted break-words">${doc.unreadableCause}</p>`}</div>`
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
      <p class="text-sm">${revertBody(row)}</p>
      <label for="revert-reason" class="mt-4 block text-sm font-medium">${REVERT_REASON}</label>
      <${TextArea} id="revert-reason" name="reason" rows="3" disabled=${busy} value=${reason}
        onInput=${(e) => setReason(e.target.value)} aria-describedby="revert-reason-hint"
        class="mt-1"></${TextArea}>
      <p id="revert-reason-hint" class="mt-1 text-xs text-faint">${REVERT_REASON_HINT}</p>
      ${fault && html`<p ref=${faultRef} tabIndex=${-1} role="alert" class="mt-3 text-sm">${fault}</p>`}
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
  return html`<div class="rounded-xl border border-line bg-panel px-4 py-3.5">
    <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
      <div class="min-w-0">
        <p class="text-sm font-medium">Learned library</p>
        ${note && html`<p class="mt-0.5 text-xs text-faint">${note}</p>`}
      </div>
      <${Button} kind="danger" class="w-full sm:w-auto shrink-0" disabled=${!available || busy}
        onClick=${() => { setFault(''); setUnknown(false); setOpen(true); }}>${RESET_ACTION}</${Button}>
    </div>
    ${open && html`<${Dialog} open=${true} onClose=${() => !busy && setOpen(false)} title=${RESET_TITLE}
      footer=${html`<${Button} kind="ghost" disabled=${busy} onClick=${() => setOpen(false)}>${RESET_KEEP}</${Button}>
        <${Button} kind="danger" busy=${busy} disabled=${busy || unknown || !available} onClick=${confirm}>${label}</${Button}>`}>
      <p class="text-sm text-muted">${resetConfirmBody(summary)}</p>
      ${fault && html`<p role="alert" class="mt-3 text-sm">${fault}</p>`}
      ${still && html`<p role="status" class="mt-3 text-sm text-muted">${still}</p>`}
      ${unknown && html`<div class="mt-2"><${Button} kind="ghost" disabled=${busy} onClick=${async () => { setOpen(false); await onReload?.(); }}>${RESET_RELOAD}</${Button}></div>`}
    </${Dialog}>`}
  </div>`;
}
