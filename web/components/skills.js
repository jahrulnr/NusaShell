// Skills: the catalog of every skill a thread can use, and the learned
// library the agents write themselves — its folder, its count, and the
// owner's reset. The catalog browses, searches, and previews; the Settings
// tab is where the learned root is managed.
import { html, useEffect, useLayoutEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, toast } from '../lib/store.js';
import { api, ApiError, errorText } from '../lib/api.js';
import { renderInto, disposeTree, handleCopyClick } from '../lib/markdown.js';
import { openFileLink, openDiagramLink, openDiagramKey } from './preview.js';
import { bytesText } from '../lib/browserprofiles.js';
import { createPagedCollection } from '../lib/paged.js';
import { useFreshness } from '../lib/freshness.js';
import { useWide } from '../lib/breakpoint.js';
import { WindowedList } from './windowed-list.js';
import { Icon } from './icons.js';
import { cx, Button, CopyButton, Dialog, Disclosure, EmptyState, ErrorBlock, IconButton, PageHeader, Popover, Select, Tabs, TextInput } from './ui.js';
import { ReferenceMenuItem, ReferenceSource } from './reference-source.js';
import {
  DELETE_ACTION, DELETE_BUSY, DELETE_KEEP,
  RESET_ACTION, RESET_BUSY, RESET_KEEP, RESET_RELOAD, RESET_TITLE,
  SKILL_COMMAND, SKILL_DETAIL_FAILED, SKILL_DETAIL_GONE, SKILL_FILE_FAILED, SKILL_FILE_TRUNCATED, SKILL_FILES,
  SKILL_FORMATTED, SKILL_GROUPS, SKILL_GROUPS_LABEL, SKILL_NOT_PREVIEWABLE_BINARY, SKILL_NOT_PREVIEWABLE_OVERSIZE,
  SKILL_RAW, SKILL_SELECT_HINT, SKILL_TREE_EMPTY, SKILL_TREE_TRUNCATED,
  SKILLS_CLEAR_FILTER, SKILLS_NO_MATCH, SKILLS_SEARCH, SKILLS_SEARCH_PLACEHOLDER,
  buildSkillTree, defaultSkillFile, deleteConfirmBody, deleteConfirmTitle, deleteFailure, deleteWaitNote,
  findSkillNode, frontmatterRows, learnedCountLine, noteSkillsRoute, previewKind, resetConfirmBody,
  resetFailure, resetNotice, resetWaitNote, skillBodyText, skillDeletable, skillGroupLabel,
  skillRouteMissing, sourceLabel, workspaceChoices,
} from '../lib/skills.js';

// SKILL_TABS are the Skills page's tabs, one per route arg: a bare
// #/settings/skills and an unknown arg open Browse; Settings sits at
// #/settings/skills/settings.
const SKILL_TABS = [
  { id: 'browse', label: 'Browse', href: '#/settings/skills/browse' },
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
          learned: r?.learned && typeof r.learned === 'object'
            ? { dir: typeof r.learned.dir === 'string' ? r.learned.dir : '', count: typeof r.learned.count === 'number' ? r.learned.count : 0 }
            : { dir: '', count: 0 },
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
  // listRev bumps after every catalog reload so the open detail re-reads —
  // its digest is the delete witness, and a refreshed catalog is the page's
  // chance to see a changed file.
  const [listRev, setListRev] = useState(0);
  // page is the narrow layout's slice of the loaded items — it lives here,
  // not in the list, so a detail round-trip or a viewport resize keeps it.
  // narrowBusy marks the one server read Next can still need.
  const [page, setPage] = useState(0);
  const [narrowBusy, setNarrowBusy] = useState(false);
  const [absent, setAbsent] = useState(false);
  const [snap, setSnap] = useState(null);
  // metaRef holds the catalog-level fields every page answer carries —
  // counts, catalog, total, diagnostics, learned — written by the fetch
  // above and read at render. sentRef is the last params the collection
  // was asked for, so a filter change can tell a real change from a
  // re-render. hiddenRef hides rows a delete or a 404 already retired
  // until the next head read drops them for good.
  const metaRef = useRef({ answered: false, counts: {}, catalog: 0, total: 0, diagnostics: [], learned: null });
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
  // The Settings card's learned block rides the same page answer as the
  // catalog rows. Until one lands the card is a skeleton; a failed first
  // read is the page's own error — never "Nothing learned yet." before the
  // server answered.
  const learnedPending = !meta.answered && status !== 'error';
  const learnedFailed = !meta.answered && status === 'error';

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
  // place and a deleted one drops out. The learned block rides the same
  // answer, so a reset or a learned write refreshes the card too.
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
  // and says so; the pane is never left blank.
  useEffect(() => {
    const rows = snap?.rows;
    if (!sel || !rows || (snap.status !== 'idle' && snap.status !== 'more')) return;
    if (rows.some((row) => row.name === sel && !hiddenRef.current.has(row.name))) return;
    setGoneNote(SKILL_DETAIL_GONE);
    setSel(rows.find((row) => !hiddenRef.current.has(row.name))?.name || '');
  }, [snap, sel]);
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
    setQuery('');
    setGroup('');
    setSel('');
    setView('list');
    setRefocus('');
    setGoneNote('');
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
  // anywhere in them may have moved groups. The list stays on screen, so
  // the owner keeps their place in it.
  const reloadCatalog = async () => {
    const c = collRef.current?.ctl;
    if (!c) return false;
    await c.reload();
    setListRev((n) => n + 1);
    return c.getState().status === 'idle';
  };
  // forgetRow is the catalog's answer to a delete, shared with the detail
  // header's Delete: the row leaves the list and the catalog re-reads —
  // its head answer carries the learned count the Settings card shows.
  const forgetRow = (name) => {
    hiddenRef.current.add(name);
    void reloadCatalog();
  };
  // The detail read answered 404: the skill left the catalog since the list
  // was read. Fall back to the first loaded row that is not it.
  const detailGone = (name) => {
    hiddenRef.current.add(name);
    setGoneNote(SKILL_DETAIL_GONE);
    const rows = collRef.current?.ctl.getState().rows || [];
    setSel(rows.find((row) => row.name !== name && !hiddenRef.current.has(row.name))?.name || '');
  };
  // A finished reset or a reload offer re-reads the catalog: the learned
  // count the card gates on rides the same page answer.
  const resetDone = async (result) => {
    toast(resetNotice(result));
    await reloadCatalog();
  };

  const choices = workspaceChoices(s.projects.items);
  if (workspace && !choices.some((opt) => opt.value === workspace)) choices.push({ value: workspace, text: workspace });
  const filtered = query.trim() !== '' || group !== '';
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
    <${PageHeader} title="Skills" desc="The skills every thread can use." class="mb-4"
      action=${tab.id === 'browse' && html`<search class="w-full sm:w-64">
        <${Select} label="Workspace" value=${workspace} options=${choices} search=${choices.length > 8} onChange=${pickWorkspace} />
      </search>`} />

    <${Tabs} label="Skills" tabs=${SKILL_TABS} current=${tab.id} class="mb-4 shrink-0" />

    ${tab.id === 'browse' && meta.diagnostics.length > 0 && html`<div role="status" class="mb-4 shrink-0">
      <${Disclosure} label=${`Some skills could not be read (${meta.diagnostics.length})`}>
        <ul class="mt-1 max-h-32 overflow-y-auto text-sm text-muted list-disc ps-8">${meta.diagnostics.map((line, i) => html`<li key=${i} class="break-words">${line}</li>`)}</ul>
      </${Disclosure}>
    </div>`}

    ${tab.id === 'settings' && learnedPending && html`<div aria-busy="true" class="rounded-xl border border-line bg-panel px-4 py-3.5 flex flex-col gap-2">
      <div class="skeleton h-4 w-32 rounded"></div>
      <div class="skeleton h-3 w-full rounded"></div>
      <div class="skeleton h-3 w-2/3 rounded"></div>
      <div class="skeleton h-3 w-48 rounded"></div>
      <div class="skeleton h-8 w-full sm:w-28 rounded-lg"></div>
    </div>`}
    ${tab.id === 'settings' && learnedFailed && html`<${ErrorBlock} title="Could not load skills" message=${snap?.error || ''} onRetry=${retryFirst} />`}
    ${tab.id === 'settings' && meta.answered && html`<${LearnedSkillsCard} learned=${meta.learned} onReload=${reloadCatalog} onDone=${resetDone} />`}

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
            onGone=${detailGone} onDeleted=${forgetRow} onReload=${reloadCatalog} />`
          : html`<${EmptyState} icon="eye" desc=${SKILL_SELECT_HINT} />`}
      </div>
      </div>
    </div>`}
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

// SkillRow is one catalog line: the name and the description's first line.
// Everything else about the skill is in the detail pane, which the
// windowed row around it opens. A row with a path is also a reference
// source — action and R key only, no drag: the composer is not on this
// page.
function SkillRow({ row, selected, onClick }) {
  const candidate = row.path ? { kind: 'skill', id: row.path, name: row.name, detail: row.description || '' } : null;
  const btn = html`<button type="button" aria-current=${selected ? 'true' : undefined} data-catalog-row=${row.name}
    onClick=${onClick}
    class=${cx('min-w-0 w-full flex flex-col gap-0.5 text-left rounded-md px-3 py-2 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent', selected ? 'bg-raised' : 'hover:bg-hover')}>
    <span class="w-full truncate text-sm font-medium" title=${row.name}>${row.name}</span>
    ${row.description && html`<span class="w-full truncate text-xs text-muted">${row.description}</span>`}
  </button>`;
  return candidate
    ? html`<${ReferenceSource} candidate=${candidate} drag=${false} class="flex items-center gap-1">${btn}<${SkillRefMenu} name=${row.name} candidate=${candidate} /></${ReferenceSource}>`
    : btn;
}

// LearnedSkillsCard is the Settings tab's one card: what the learned root
// is, where it lives on disk, how many skills it holds, and the owner's
// reset. The count is the server's own — never the client's effective
// rows — and the reset stays disabled while it is zero.
function LearnedSkillsCard({ learned, onReload, onDone }) {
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

  const count = learned?.count ?? 0;
  const empty = count === 0;

  const confirm = async () => {
    if (busy || unknown || empty) return;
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
  return html`<section aria-label="Learned skills" class="rounded-xl border border-line bg-panel px-4 py-3.5">
    <div class="flex flex-col gap-3">
      <div class="min-w-0">
        <p class="text-sm font-medium">Learned skills</p>
        <p class="mt-1 text-sm text-muted">Agents save the procedures they work out here, one folder per skill. You can edit the files yourself.</p>
        ${learned?.dir && html`<div class="mt-1 flex items-center gap-1">
          <p class="min-w-0 font-mono text-xs break-all text-faint">${learned.dir}</p>
          <span class="shrink-0"><${CopyButton} text=${learned.dir} label="Copy path" /></span>
        </div>`}
        <p class="mt-1 text-sm">${learnedCountLine(learned)}</p>
      </div>
      <div><${Button} kind="danger" class="w-full sm:w-auto" disabled=${empty || busy}
        onClick=${() => { setFault(''); setUnknown(false); setOpen(true); }}>${RESET_ACTION}</${Button}></div>
    </div>
    ${open && html`<${Dialog} open=${true} onClose=${() => !busy && setOpen(false)} title=${RESET_TITLE}
      footer=${html`<${Button} kind="ghost" disabled=${busy} onClick=${() => setOpen(false)}>${RESET_KEEP}</${Button}>
        <${Button} kind="danger" busy=${busy} disabled=${busy || unknown || empty} onClick=${confirm}>${label}</${Button}>`}>
      <p class="text-sm text-muted">${resetConfirmBody(learned)}</p>
      ${fault && html`<p role="alert" class="mt-3 text-sm">${fault}</p>`}
      ${still && html`<p role="status" class="mt-3 text-sm text-muted">${still}</p>`}
      ${unknown && html`<div class="mt-2"><${Button} kind="ghost" disabled=${busy} onClick=${async () => { setOpen(false); await onReload?.(); }}>${RESET_RELOAD}</${Button}></div>`}
    </${Dialog}>`}
  </section>`;
}

// SkillDetail reads one skill once per selection — and again when the
// catalog reloads (rev) or the selection changes, since the detail answer
// carries the digest the delete witnesses against. Only that first read
// may skeleton: a rev bump or a notice re-reads quietly, and the document
// on screen stays until the fresh one lands. The tree lists what the
// server walked; a supporting file's text is read on selection, never for
// the whole tree at once.
function SkillDetail({ name, workspace, rev, row, onGone, onDeleted, onReload }) {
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
  // rev is the page's own catalog reload — a delete, a reset — so the
  // detail re-reads quietly; the document stays until it lands.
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
    onDeleted=${onDeleted} onReload=${onReload} />`;
}

// SkillDetailBody is the ready detail: header, file tree, and the preview.
// It mounts once per skill read, so its hooks never change order. The
// header's action slot carries the learned row's Delete.
function SkillDetailBody({ doc, name, workspace, row, onDeleted, onReload }) {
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

  const canDelete = row ? skillDeletable(row) : false;

  return html`<div class="overflow-hidden rounded-xl border border-line bg-panel">
    <div class="border-b border-line px-4 py-3">
      <div class="flex flex-wrap items-center gap-2">
        <span class="min-w-0 text-base font-semibold break-words">${doc.name}</span>
        ${doc.command && html`<span class="text-xs rounded-md border border-line px-1.5 py-0.5">${SKILL_COMMAND}</span>`}
        <span class="text-xs text-faint">${sourceLabel(doc.source)}</span>
        ${canDelete && html`<div class="ms-auto"><${DeleteSkill} row=${row} digest=${doc.digest} workspace=${workspace} onGone=${onDeleted} onReload=${onReload} /></div>`}
      </div>
      ${doc.description && html`<p class="mt-1 text-sm text-muted break-words">${doc.description}</p>`}
      ${row?.path && html`<p class="mt-1 text-xs text-faint break-all">${row.path}</p>`}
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

// DeleteSkill is the learned-row action. Confirmation names the folder and
// what goes with it; the row leaves only after 2xx or 404. The digest the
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
