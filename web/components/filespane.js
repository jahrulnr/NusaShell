// The Files pane: a windowed, server-paged listing of the folders a
// thread works in, with create/rename/copy/cut/paste/delete, uploads,
// and drag moves. The listing, clipboard, upload queue, and actions
// live in lib/files.js; this file renders them.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, placeFileURL } from '../lib/api.js';
import { emit, toast, askConfirm } from '../lib/store.js';
import { nearestListable } from '../lib/pane-state.js';
import { Icon } from './icons.js';
import { cx, IconButton, Spinner, ErrorBlock, Popover, Select, Button, TextInput } from './ui.js';
import { rootOptions } from './pickers.js';
import { PathInput } from './folders.js';
import { drivesAbove, rootOf } from '../lib/place.js';
import { fileCandidate } from '../lib/references.js';
import { referenceInMessage } from '../lib/reference-target.js';
import { openPreview } from './preview.js';
import { attachWorkspaceFile, studioIntakeState } from '../lib/chat.js';
import { intakeFor } from '../lib/studio-intake.js';
import { WindowedList } from './windowed-list.js';
import { ReferenceSource } from './reference-source.js';
import { clearPaneDrag, notePaneDrag, paneDragInfo } from '../lib/dnd.js';
import {
  createFileListing, subscribeFiles, filesSnapshot, setClipboard, clearClipboard,
  pasteClipboard, moveEntries, deleteFiles, enqueueUploads, cancelUploads, cancelFileAction,
  noteFolderChanged, baseName, dirName, fmtSize, fileErrorText, busyAction,
  collectDropped, DROPPED_FOLDER_TEXT, openFileInBrowser,
} from '../lib/files.js';

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform);
const coarsePointer = () => typeof matchMedia === 'function' && matchMedia('(pointer:coarse)').matches;

// The copy modifier is Ctrl — Alt on a Mac — for a drag that may move;
// the Command key is not a copy modifier.
const copyDrag = (e) => !!(e.ctrlKey || (e.altKey && isMac));

const MORE_ROW = { __more: true };
const rowKey = (it) => (it.__more ? '__more__' : it.path);
const rowSelectable = (it) => !it.__more;

// MenuItem is one row of the pane's shared menu.
function MenuItem({ item, onPick }) {
  if (item.sep) return html`<div class="my-1 border-t border-line"></div>`;
  return html`<button type="button" onClick=${() => onPick(item)}
    class=${cx('w-full flex items-center gap-2.5 px-3 h-9 text-left hover:bg-hover', item.danger && 'text-bad')}>
    ${item.icon && html`<${Icon} name=${item.icon} size=${15} class="shrink-0 ${item.danger ? '' : 'text-muted'}" />`}
    <span class="truncate">${item.label}</span>
  </button>`;
}

// FilesMenu is the one menu the pane opens — at the pointer for a
// right-click, at the button for ⋯ and New — through a zero-size fixed
// anchor so Popover places it like any other popover.
function FilesMenu({ x, y, items, onClose }) {
  return html`<span class="fixed" style=${{ left: x + 'px', top: y + 'px', width: 0, height: 0 }}>
    <${Popover} open=${true} onClose=${onClose} layer="top" placement="bottom-start" label="File actions" class="w-[calc(100vw-1rem)] sm:w-60 py-1">
      ${items.map((item, i) => html`<${MenuItem} key=${item.sep ? 'sep' + i : item.label} item=${item} onPick=${(it) => { onClose(); it.run(); }} />`)}
    <//>
  </span>`;
}

export function FilesPane({ room: r, place, roots, container = '', active = true }) {
  const [path, setPath] = useState('');
  const [hidden, setHiddenState] = useState(false);
  const [typed, setTyped] = useState('');
  const [drives, setDrives] = useState(false);
  const [gone, setGone] = useState(false);
  const [decided, setDecided] = useState(false);
  const [query, setQueryText] = useState('');
  const [snap, setSnap] = useState(null);
  const [fileUi, setFileUi] = useState(filesSnapshot);
  const [selected, setSelected] = useState(() => new Set());
  const [activeKey, setActiveKey] = useState(null);
  const [menu, setMenu] = useState(null);
  const [newOpen, setNewOpen] = useState(false);
  const [creating, setCreating] = useState(null);
  const [renaming, setRenaming] = useState(null);
  const [busy, setBusy] = useState('');
  const [selecting, setSelecting] = useState(false);
  const [dropDir, setDropDir] = useState('');
  const [dropRow, setDropRow] = useState('');
  const listingRef = useRef(null);
  if (!listingRef.current) listingRef.current = createFileListing(container);
  const listing = listingRef.current;
  const anchorRef = useRef('');
  const fileInput = useRef(null);
  const createInput = useRef(null);
  const renameInput = useRef(null);
  const listArea = useRef(null);
  const createEscaped = useRef(false);
  const renameEscaped = useRef(false);

  useEffect(() => {
    setSnap(listing.snapshot());
    return listing.subscribe(() => setSnap(listing.snapshot()));
  }, [listing]);
  useEffect(() => subscribeFiles(() => setFileUi(filesSnapshot())), []);
  useEffect(() => () => listing.dispose(), [listing]);

  const st = snap || listing.snapshot();
  const entries = st.entries || [];
  const shown = st.path || path;
  // Folder actions only exist while a listing is on screen — the drives
  // view and the error state must not act on the previous folder.
  const listReady = st.status === 'ready' && !drives;

  // writeFiles keeps the folder and the dotfile toggle on the room, so the
  // view save — sync() in views.js, fed by emit the way the composer's
  // draft changes reach it — carries them across a room switch and a
  // reload. There is no second save path.
  const writeFiles = (p, h) => {
    r.panes = { ...(r.panes || {}), files: { path: p || '', hidden: !!h } };
    emit();
  };
  // show is the one place a folder lands: state, the kept slice, and the
  // gone-note all move together. Owner navigation clears the note, the
  // filter, the selection, and the active row.
  const show = (p, h, note = false) => {
    setDecided(true);
    setGone(note);
    setHiddenState(h);
    setDrives(false);
    setPath(p);
    setQueryText('');
    setSelected(new Set());
    setActiveKey(null);
    anchorRef.current = '';
    writeFiles(p, h);
  };
  const go = (p) => show(p, hidden);

  // The kept view decides the folder once, after the roots and the view
  // are in: a saved path inside a root is listed — walking up to the
  // nearest folder that still lists, with the note — anything else falls
  // back to the first root with no note. Once decided, the owner's own
  // navigation is never overridden. A folder a Markdown link resolved is
  // different: r.filesNav is explicit navigation on this room, so it wins
  // over the kept folder, lists without waiting on the roots read, and is
  // spent once — only this room's own record is ever read here.
  useEffect(() => {
    const nav = r.filesNav;
    if (nav) {
      r.filesNav = null;
      show(nav.path, r.panes?.files?.hidden === true);
      return;
    }
    if (decided || roots.status !== 'ready') return;
    if (r.view && !r.view.ready) return;
    const saved = r.panes?.files;
    const h = saved?.hidden === true;
    const wanted = typeof saved?.path === 'string' ? saved.path : '';
    if (wanted && rootOf(roots.list, wanted)) {
      let live = true;
      nearestListable(wanted, (p, opts) => api.list(p, { ...opts, container })).then(({ path: p, note }) => {
        if (!live) return;
        if (p) show(p, h, note);
        else show(roots.list[0] || '', h, true);
      });
      return () => { live = false; };
    }
    show(roots.list[0] || '', h);
  }, [decided, roots.status, roots.list, r.view?.ready, r.filesNav]);

  // A folder lands in the listing once decided; the dotfile toggle and
  // the debounced filter are server parameters, so they reread quietly.
  useEffect(() => {
    if (!decided || !path) return;
    listing.open(path, { hidden, query: '' });
  }, [path, decided]);
  useEffect(() => {
    const t = setTimeout(() => listing.setQuery(query), 150);
    return () => clearTimeout(t);
  }, [query, listing]);
  // Coming back to a visible pane refreshes quietly — another room's
  // pane showing the same folder does not have to update live.
  const wasActive = useRef(false);
  useEffect(() => {
    if (active && !wasActive.current && st.status === 'ready') void listing.refresh();
    wasActive.current = !!active;
  }, [active, st.status, listing]);

  useEffect(() => { setTyped(shown); }, [shown]);

  const kindByPath = useMemo(() => {
    const m = {};
    for (const e of entries) m[e.path] = e.kind;
    return m;
  }, [entries]);
  const pathSet = useMemo(() => new Set(entries.map((e) => e.path)), [entries]);
  const byPath = useMemo(() => new Map(entries.map((e) => [e.path, e])), [entries]);
  const clipPaths = useMemo(() => new Set(fileUi.clipboard.paths), [fileUi.clipboard]);

  // Selection keeps only paths that still exist after a refresh swaps
  // the rows; the active row clears when its path is gone.
  useEffect(() => {
    setSelected((prev) => {
      if (!prev.size) return prev;
      const next = new Set([...prev].filter((p) => pathSet.has(p)));
      return next.size === prev.size ? prev : next;
    });
    setActiveKey((k) => (k && pathSet.has(k) ? k : null));
  }, [pathSet]);

  const refresh = () => listing.refresh();
  const kindsOf = (paths) => Object.fromEntries(paths.map((p) => [p, kindByPath[p] || 'file']));
  const candidateOf = (e) => fileCandidate(roots, e.kind === 'folder' ? 'folder' : 'file', e);
  // A row dragged out of a multi-row selection carries the rest of it, in
  // list order; a row outside the selection carries nothing extra.
  const alsoFor = (e) => {
    if (selected.size < 2 || !selected.has(e.path)) return [];
    return entries.filter((x) => x.path !== e.path && selected.has(x.path)).map(candidateOf);
  };
  const canAttachFile = (e) => {
    if (e.kind === 'folder') return false;
    const intake = studioIntakeState(r);
    return intakeFor(r, { kind: 'file', name: e.name, path: e.path }, intake).action === 'attach';
  };
  // Files opened here carry their absolute path as the editor's target;
  // every other openPreview caller stays a plain preview.
  const preview = (e) => openPreview(placeFileURL(r, e.path, place), e.name, 0, null, candidateOf(e), { path: e.path, container });
  const openEntry = (e) => (e.kind === 'folder' ? go(e.path) : preview(e));

  // ---------- selection ----------

  const toggleSelect = (e, anchor = true) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(e.path)) next.delete(e.path); else next.add(e.path);
      return next;
    });
    setActiveKey(e.path);
    if (anchor) anchorRef.current = e.path;
  };
  const rangeSelect = (e) => {
    // Shift extends the range from the last anchor and replaces the
    // selection with it — the anchor itself does not move.
    const paths = entries.map((x) => x.path);
    const a = anchorRef.current ? paths.indexOf(anchorRef.current) : -1;
    const b = paths.indexOf(e.path);
    if (a < 0 || b < 0) { setSelected(new Set([e.path])); setActiveKey(e.path); return; }
    const [lo, hi] = a < b ? [a, b] : [b, a];
    setSelected(new Set(paths.slice(lo, hi + 1)));
    setActiveKey(e.path);
  };
  const selectAll = async () => {
    if (selecting) return;
    setSelecting(true);
    try {
      const all = await listing.loadAll();
      // A failed or superseded load-all selects nothing.
      setSelected(all ? new Set(all.map((e) => e.path)) : new Set());
    } finally {
      setSelecting(false);
    }
  };
  const actionPaths = () => (selected.size ? [...selected] : activeKey ? [activeKey] : []);

  // ---------- row interactions ----------

  const rowClick = (ev, e) => {
    // Action buttons (attach, ⋯) and editable controls handle themselves;
    // the name button and row body fall through to the selection rules,
    // and a plain click bubbles on to the windowed row, which activates
    // and opens.
    if (ev.target?.closest?.('button[data-act],input,textarea,select,[contenteditable]')) return;
    if (coarsePointer() && selected.size) {
      // On a coarse pointer a tap toggles while something is selected;
      // with nothing selected it falls through and opens like a click.
      ev.stopPropagation();
      toggleSelect(e);
      return;
    }
    if (ev.ctrlKey || ev.metaKey) { ev.stopPropagation(); toggleSelect(e); return; }
    if (ev.shiftKey) { ev.stopPropagation(); rangeSelect(e); return; }
    anchorRef.current = e.path;
    // A plain click that opens clears the selection.
    if (selected.size) setSelected(new Set());
  };

  const startRowDrag = (_ev, e) => {
    const paths = selected.size > 1 && selected.has(e.path) ? [...selected] : [e.path];
    notePaneDrag({ paths, kinds: kindsOf(paths) });
  };

  // ---------- menus ----------

  // Linux and macOS send contextmenu on press, Windows on release. The menu
  // is a popover="auto", so one opened while the button is still down is
  // dismissed by the release that follows. A press waits for its release.
  const afterRelease = (ev, open) => {
    if (!ev.buttons) { open(); return; }
    const done = (e) => {
      for (const type of ['pointerup', 'pointerdown', 'pointercancel']) document.removeEventListener(type, done, true);
      if (e.type === 'pointerup') open();
    };
    for (const type of ['pointerup', 'pointerdown', 'pointercancel']) document.addEventListener(type, done, true);
  };

  const openMenuAt = (x, y, e) => {
    const multi = selected.size > 1 && selected.has(e.path);
    // The menu must not select its row — that would flip the bottom bar
    // and make "Select" deselect it. The row gets the active marker.
    if (!multi) { setActiveKey(e.path); anchorRef.current = e.path; }
    const rows = multi ? entries.filter((x) => selected.has(x.path)) : [e];
    setMenu({ x, y, rows, empty: false });
  };
  const openButtonMenu = (ev, e) => {
    ev.stopPropagation();
    const rect = ev.currentTarget.getBoundingClientRect();
    openMenuAt(rect.left, rect.bottom + 4, e);
  };
  const openEmptyMenu = (ev) => {
    if (!listReady) return;
    ev.preventDefault();
    setMenu({ x: ev.clientX, y: ev.clientY, rows: [], empty: true });
  };
  const closeMenu = () => setMenu(null);

  const copyRows = (paths) => { if (!listReady) return; setClipboard('copy', paths, kindsOf(paths), shown, container); setSelected(new Set()); };
  const cutRows = (paths) => { if (!listReady) return; setClipboard('move', paths, kindsOf(paths), shown, container); setSelected(new Set()); };

  const copyPath = async (e) => {
    try { await navigator.clipboard.writeText(e.path); } catch { /* clipboard refused */ }
  };
  const downloadFile = (e) => {
    const url = placeFileURL(r, e.path, place);
    const a = document.createElement('a');
    a.href = url + (url.includes('?') ? '&' : '?') + 'download=1';
    a.download = e.name;
    a.click();
  };

  const askDeleteRows = async (paths, permanent = false) => {
    if (!paths.length || !listReady || busyAction() || busy) return;
    const n = paths.length;
    const hasFolder = paths.some((p) => kindByPath[p] === 'folder');
    const name = baseName(paths[0]);
    const ok = permanent
      ? await askConfirm({ title: n === 1 ? `Delete “${name}” permanently?` : `Delete ${n} items permanently?`, body: 'This cannot be undone.', confirm: 'Delete permanently', danger: true })
      : await askConfirm({ title: n === 1 ? `Move “${name}” to the trash?` : `Move ${n} items to the trash?`, body: hasFolder ? 'Everything inside goes with it.' : '', confirm: 'Move to trash', danger: true });
    if (!ok) return;
    setSelected(new Set(paths));
    setBusy('delete');
    try {
      await deleteFiles(paths, { permanent, container });
    } catch (e2) {
      toast(fileErrorText(e2, paths.length === 1 ? baseName(paths[0]) : ''), 'error');
    } finally {
      setBusy('');
      setSelected(new Set());
    }
  };

  const pasteHere = async (dir = shown) => {
    // The clipboard is module state; a render-time snapshot can still be
    // empty the tick after Copy — read it live.
    if (!listReady || !filesSnapshot().clipboard.paths.length || busyAction() || busy) return;
    setBusy('paste');
    try {
      await pasteClipboard(dir, container);
    } catch (e) {
      toast(fileErrorText(e, dirName(dir)), 'error');
    } finally {
      setBusy('');
    }
  };

  const menuItems = () => {
    if (menu.empty) {
      const items = [
        { label: 'New file', icon: 'file', run: () => startCreate('file') },
        { label: 'New folder', icon: 'folder', run: () => startCreate('folder') },
        { label: 'Upload files…', icon: 'arrowUp', run: () => fileInput.current?.click() },
      ];
      if (fileUi.clipboard.paths.length) items.push({ label: 'Paste', icon: 'enter', run: () => pasteHere() });
      items.push(
        { label: 'Select all', icon: 'checks', run: () => void selectAll() },
        { label: 'Refresh', icon: 'refresh', run: () => void refresh() },
      );
      return items;
    }
    if (menu.rows.length > 1) {
      const n = menu.rows.length;
      const paths = menu.rows.map((x) => x.path);
      return [
        { label: `Copy ${n} items`, icon: 'copy', run: () => copyRows(paths) },
        { label: `Cut ${n} items`, icon: 'scissors', run: () => cutRows(paths) },
        { label: `Delete ${n} items`, icon: 'trash', danger: true, run: () => void askDeleteRows(paths) },
      ];
    }
    const e = menu.rows[0];
    if (!e) return [];
    const isDir = e.kind === 'folder';
    const items = [
      { label: 'Open', icon: isDir ? 'folder' : 'external', run: () => openEntry(e) },
    ];
    // A saved thread's browser opens the file as a document tab; a draft
    // has no thread yet, so the item stays away until the first send.
    if (!isDir && r.id && !container) items.push({ label: 'Open in browser', icon: 'globe', run: () => void openFileInBrowser(r, e.path) });
    if (canAttachFile(e)) items.push({ label: 'Attach', icon: 'paperclip', run: () => attachWorkspaceFile(r, e, place) });
    items.push({ label: 'Reference in message', icon: 'message', run: () => referenceInMessage(candidateOf(e)) });
    items.push({ sep: true });
    items.push(
      { label: 'Rename', icon: 'pencil', run: () => startRename(e) },
      { label: 'Copy', icon: 'copy', run: () => copyRows([e.path]) },
      { label: 'Cut', icon: 'scissors', run: () => cutRows([e.path]) },
    );
    if (isDir && fileUi.clipboard.paths.length) items.push({ label: 'Paste into this folder', icon: 'enter', run: () => pasteHere(e.path) });
    items.push(
      { label: 'Copy path', icon: 'link', run: () => void copyPath(e) },
    );
    if (!isDir) items.push({ label: 'Download', icon: 'download', run: () => downloadFile(e) });
    items.push({ label: 'Select', icon: 'check', run: () => toggleSelect(e, false) });
    items.push({ sep: true });
    items.push({ label: 'Delete', icon: 'trash', danger: true, run: () => void askDeleteRows([e.path]) });
    return items;
  };

  // ---------- create / rename ----------

  // focusList hands the keyboard back to the listing after an inline
  // field closes — success, Escape, or a cancelled blur.
  const focusList = () => listArea.current?.querySelector?.('[role="list"]')?.focus({ preventScroll: true });
  const startCreate = (kind) => {
    if (!listReady) return;
    createEscaped.current = false;
    setCreating({ kind, value: '', error: null, failed: '' });
  };

  const finishCreate = async (kind, value) => {
    const name = (value || '').trim();
    if (!name || !shown) { setCreating(null); focusList(); return; }
    setBusy('create');
    try {
      const res = await api.createEntry(shown, name, kind, container);
      setCreating(null);
      // Other panes showing this folder refresh on the signal; this one
      // awaits its own reread for the active-row check below.
      noteFolderChanged([shown], { skip: listing, container });
      await listing.refresh();
      focusList();
      if (res?.path && listing.snapshot().entries.some((x) => x.path === res.path)) setActiveKey(res.path);
      else if (res?.name) toast(`Created “${res.name}”.`);
      // A new file opens in the editor directly.
      if (kind === 'file' && res?.path) {
        openPreview(placeFileURL(r, res.path, place), res.name || name, 0, null,
          fileCandidate(roots, 'file', res), { path: res.path, container, now: true });
      }
    } catch (e) {
      // The input keeps the text and the message under it, focused —
      // a refused name is not thrown away.
      setCreating((c) => (c ? { ...c, value, error: fileErrorText(e, name), failed: name } : c));
      createInput.current?.focus();
    } finally {
      setBusy('');
    }
  };
  const createKey = (ev) => {
    if (ev.key === 'Enter') { ev.preventDefault(); ev.currentTarget.blur(); }
    else if (ev.key === 'Escape') { createEscaped.current = true; setCreating(null); focusList(); }
  };
  const createBlur = (ev) => {
    if (createEscaped.current) { createEscaped.current = false; return; }
    const c = creating;
    if (!c) return;
    const name = (ev.target.value || '').trim();
    // An unchanged value that already failed cancels instead of asking
    // the server the same refused name again.
    if (!name || (c.error && name === c.failed)) { setCreating(null); focusList(); return; }
    void finishCreate(c.kind, ev.target.value);
  };

  const startRename = (e) => {
    if (!listReady) return;
    const m = e.kind === 'file' && !e.name.startsWith('.') ? e.name.match(/\.[^\s.]{1,16}$/) : null;
    const stemEnd = m ? e.name.length - m[0].length : e.name.length;
    renameEscaped.current = false;
    setRenaming({ path: e.path, kind: e.kind, name: e.name, value: e.name, error: null, failed: '', sel: [0, stemEnd] });
  };
  const finishRename = async (value) => {
    const rn = renaming;
    if (!rn) return;
    const name = (value || '').trim();
    if (!name || name === rn.name) { setRenaming(null); focusList(); return; }
    setBusy('rename');
    try {
      const res = await api.renameEntry(rn.path, name, container);
      setRenaming(null);
      noteFolderChanged([shown], { skip: listing, container });
      await listing.refresh();
      focusList();
      if (res?.path) setActiveKey(res.path);
    } catch (e2) {
      // The input stays with the text; the message lands under it and
      // the focus goes back into the field.
      setRenaming({ ...rn, value, error: fileErrorText(e2, name), failed: name });
      renameInput.current?.focus();
    } finally {
      setBusy('');
    }
  };
  const renameKey = (ev) => {
    if (ev.key === 'Enter') { ev.preventDefault(); ev.currentTarget.blur(); }
    else if (ev.key === 'Escape') { renameEscaped.current = true; setRenaming(null); focusList(); }
  };
  const renameBlur = (ev) => {
    if (renameEscaped.current) { renameEscaped.current = false; return; }
    const rn = renaming;
    if (!rn) return;
    const name = (ev.target.value || '').trim();
    if (rn.error && name === rn.failed) { setRenaming(null); focusList(); return; }
    void finishRename(ev.target.value);
  };
  const focusInput = (sel) => (el) => {
    if (el && !el.dataset.focused) {
      el.dataset.focused = '1';
      el.focus();
      if (sel) el.setSelectionRange(sel[0], sel[1]);
    }
  };

  // ---------- keyboard ----------

  const focusFilter = () => document.getElementById('files-filter')?.focus();
  const referenceActive = () => {
    const e = activeKey ? byPath.get(activeKey) : null;
    if (e) referenceInMessage(candidateOf(e));
  };
  const openActiveMenu = () => {
    const e = activeKey ? byPath.get(activeKey) : null;
    if (!e) return;
    const sel = typeof CSS !== 'undefined' && CSS.escape ? `[data-file-row="${CSS.escape(e.path)}"]` : null;
    const rect = sel ? document.querySelector(sel)?.getBoundingClientRect() : null;
    setMenu({ x: rect ? rect.left : 40, y: rect ? rect.bottom : 80, rows: [e], empty: false });
  };

  const listKeys = (e) => {
    // Keys handled somewhere inside the list already, composition in
    // progress, and keys from an editable or action control are not the
    // list's — but a key bubbled up from a row's own button is.
    if (e.defaultPrevented || e.isComposing || e.keyCode === 229) return false;
    const t = e.target;
    if (t !== e.currentTarget && t?.closest?.('input,textarea,select,[contenteditable],[data-act]')) return false;
    const mod = e.ctrlKey || e.metaKey;
    if (mod && !e.altKey) {
      const k = e.key.toLowerCase();
      if (k === 'a') { e.preventDefault(); void selectAll(); return true; }
      // Cmd+Backspace deletes to the trash like Delete; only
      // Shift+Delete asks the permanent question.
      if (k === 'backspace' && isMac) { e.preventDefault(); void askDeleteRows(actionPaths()); return true; }
      if (k === 'c' || k === 'x' || k === 'v') {
        // Only Ctrl+C yields to a real text selection; X and V are the
        // pane's own, and V pastes into the shown folder even with
        // nothing selected.
        if (k === 'c') {
          const sel = typeof getSelection === 'function' ? getSelection() : null;
          if (sel && !sel.isCollapsed && sel.toString()) return false;
        }
        const paths = actionPaths();
        e.preventDefault();
        if (k === 'c') { if (paths.length) copyRows(paths); }
        else if (k === 'x') { if (paths.length) cutRows(paths); }
        else void pasteHere();
        return true;
      }
      return false;
    }
    if (e.altKey) return false;
    switch (e.key) {
      case ' ':
        e.preventDefault();
        if (activeKey) { const en = byPath.get(activeKey); if (en) toggleSelect(en); }
        return true;
      case 'Backspace':
        e.preventDefault();
        if (st.parent && !drives) go(st.parent);
        return true;
      case 'Delete':
        e.preventDefault();
        void askDeleteRows(actionPaths(), e.shiftKey);
        return true;
      case 'F2': {
        const en = activeKey ? byPath.get(activeKey) : null;
        if (en) { e.preventDefault(); startRename(en); }
        return !!en;
      }
      case '/':
        e.preventDefault();
        focusFilter();
        return true;
      case 'r': case 'R':
        e.preventDefault();
        referenceActive();
        return true;
      case 'Escape':
        if (selected.size) { e.preventDefault(); setSelected(new Set()); }
        return !!selected.size;
      case 'F10':
        if (e.shiftKey) { e.preventDefault(); openActiveMenu(); return true; }
        return false;
      case 'ContextMenu':
        e.preventDefault();
        openActiveMenu();
        return true;
      case 'ArrowDown': case 'ArrowUp':
        if (e.shiftKey) {
          e.preventDefault();
          const dir = e.key === 'ArrowDown' ? 1 : -1;
          const paths = entries.map((x) => x.path);
          let i = activeKey ? paths.indexOf(activeKey) : (dir > 0 ? -1 : paths.length);
          i += dir;
          while (i >= 0 && i < paths.length) {
            const en = byPath.get(paths[i]);
            if (en) { rangeSelect(en); break; }
            i += dir;
          }
          return true;
        }
        return false;
      default:
        return false;
    }
  };

  // ---------- drag & drop ----------

  const onListDragOver = (ev) => {
    if (!listReady) return;
    const types = [...(ev.dataTransfer?.types || [])];
    if (!types.includes('Files')) return;
    ev.preventDefault();
    setDropDir(shown);
  };
  const onListDrop = (ev) => {
    setDropDir('');
    if (!listReady) return;
    const { files, skippedDir } = collectDropped(ev.dataTransfer);
    if (!files.length && !skippedDir) return;
    ev.preventDefault();
    ev.stopPropagation();
    if (skippedDir) toast(DROPPED_FOLDER_TEXT, 'info');
    if (files.length) {
      enqueueUploads(shown, files, container);
    }
  };
  const rowDragOver = (ev, e) => {
    const info = paneDragInfo();
    if (info) {
      if (info.paths.includes(e.path)) return;
      ev.preventDefault();
      ev.stopPropagation();
      ev.dataTransfer.dropEffect = copyDrag(ev) ? 'copy' : 'move';
      setDropRow(e.path);
      return;
    }
    const types = [...(ev.dataTransfer?.types || [])];
    if (!types.includes('Files')) return;
    ev.preventDefault();
    ev.stopPropagation();
    setDropDir(e.path);
  };
  const rowDrop = (ev, e) => {
    setDropRow('');
    setDropDir('');
    ev.preventDefault();
    ev.stopPropagation();
    const info = paneDragInfo();
    if (info) {
      const isCopy = copyDrag(ev);
      clearPaneDrag();
      void runTransfer(isCopy ? 'copy' : 'move', info.paths, e.path, info.kinds, shown);
      return;
    }
    const { files, skippedDir } = collectDropped(ev.dataTransfer);
    if (skippedDir) toast(DROPPED_FOLDER_TEXT, 'info');
    if (files.length) enqueueUploads(e.path, files, container);
  };
  const runTransfer = async (action, paths, dir, kinds, srcDir) => {
    if (busyAction() || busy) return;
    setBusy('transfer');
    try {
      await moveEntries({ action, paths, dir, srcDir, kinds, container });
    } catch (e2) {
      toast(fileErrorText(e2, dirName(dir)), 'error');
    } finally {
      setBusy('');
    }
  };

  // ---------- render ----------

  const createRow = creating && html`<div class="px-3 py-1" onContextMenu=${(ev) => ev.stopPropagation()}>
    <div class="flex items-center gap-2 h-8 rounded-lg hover:bg-hover">
      <${Icon} name=${creating.kind === 'folder' ? 'folder' : 'file'} size=${14} class="text-muted shrink-0" />
      <input value=${creating.value} placeholder=${creating.kind === 'folder' ? 'Folder name' : 'File name'}
        aria-label=${creating.kind === 'folder' ? 'Folder name' : 'File name'}
        class="flex-1 min-w-0 bg-transparent outline-none text-sm"
        onInput=${(ev) => setCreating((c) => c && { ...c, value: ev.target.value, error: null })}
        onKeyDown=${createKey} onBlur=${createBlur}
        ref=${(el) => { createInput.current = el; focusInput(null)(el); }} />
    </div>
    ${creating.error && html`<p class="px-9 pb-1 text-xs text-bad">${creating.error}</p>`}
  </div>`;

  const renderEntry = (e) => {
    if (e.__more) return html`<div class="px-3 py-2" onContextMenu=${(ev) => ev.stopPropagation()}>
      <button type="button" class="text-xs text-muted hover:text-fg" onClick=${() => void listing.loadMore()}>Could not load more — Retry</button>
    </div>`;
    const isDir = e.kind === 'folder';
    const renamingThis = renaming && renaming.path === e.path;
    const candidate = candidateOf(e);
    const sel = selected.has(e.path);
    const cut = fileUi.clipboard.action === 'move' && clipPaths.has(e.path);
    const modifiedAt = e.modifiedAt ? new Date(e.modifiedAt) : null;
    const modified = modifiedAt && !Number.isNaN(modifiedAt.getTime()) ? modifiedAt.toLocaleString() : '';
    const title = e.path + (modified ? ' — ' + modified : '');
    return html`<${ReferenceSource} candidate=${candidate} also=${() => alsoFor(e)} data-file-row=${e.path}
      class=${cx('group/row w-full rounded-lg', renamingThis ? 'flex flex-col' : 'flex items-center',
        sel
          ? 'bg-[color-mix(in_srgb,var(--accent)_14%,transparent)] hover:bg-[color-mix(in_srgb,var(--accent)_22%,transparent)]'
          : 'hover:bg-hover',
        cut && 'opacity-50', dropRow === e.path && 'ring-1 ring-accent')}
      onDragStart=${(ev) => startRowDrag(ev, e)} onDragEnd=${clearPaneDrag}
      onContextMenu=${(ev) => {
        ev.preventDefault();
        ev.stopPropagation();
        const { clientX, clientY } = ev;
        afterRelease(ev, () => openMenuAt(clientX, clientY, e));
      }}
      ...${isDir ? {
        onDragOver: (ev) => rowDragOver(ev, e),
        onDragLeave: () => { setDropRow((d) => (d === e.path ? '' : d)); setDropDir((d) => (d === e.path ? '' : d)); },
        onDrop: (ev) => rowDrop(ev, e),
      } : {}}>
      <div class="flex-1 min-w-0 flex items-center gap-2 px-3 h-8 cursor-default" title=${title} onClick=${(ev) => rowClick(ev, e)}>
        ${sel
          ? html`<${Icon} name="check" size=${14} class="text-accent shrink-0" />`
          : html`<${Icon} name=${isDir ? 'folder' : 'file'} size=${14} class=${isDir ? 'text-muted shrink-0' : 'text-faint shrink-0'} />`}
        ${renamingThis
          ? html`<input value=${renaming.value} aria-label=${'Rename ' + e.name} tabIndex=${-1}
              class="flex-1 min-w-0 bg-transparent outline-none text-sm border-b border-accent"
              onInput=${(ev) => setRenaming((rn) => rn && { ...rn, value: ev.target.value, error: null })}
              onKeyDown=${renameKey} onBlur=${renameBlur}
              ref=${(el) => { renameInput.current = el; focusInput(renaming.sel)(el); }} />`
          : html`<button type="button" tabIndex=${-1} class="flex-1 min-w-0 truncate text-left">${e.name}</button>`}
        ${!isDir && !renamingThis && html`<span class="text-xs text-faint shrink-0">${fmtSize(e.size)}</span>`}
      </div>
      ${renamingThis && renaming.error && html`<div class="px-3 pb-1.5 text-xs text-bad">${renaming.error}</div>`}
      ${!isDir && !renamingThis && canAttachFile(e) && html`<${IconButton} icon="paperclip" size=${14} label=${'Attach ' + e.name} data-act class="size-8 mr-1 shrink-0"
        onClick=${(ev) => { ev.stopPropagation(); attachWorkspaceFile(r, e, place); }} />`}
      ${!renamingThis && html`<${IconButton} icon="more" size=${14} label=${'Actions for ' + e.name} data-act class="size-8 mr-1 shrink-0"
        onClick=${(ev) => openButtonMenu(ev, e)} />`}
    </${ReferenceSource}>`;
  };

  const items = useMemo(() => {
    const rows = entries.slice();
    if (st.pageError) rows.push(MORE_ROW);
    return rows;
  }, [entries, st.pageError]);

  const viewPending = !!(r.view && !r.view.ready);
  if (roots.status === 'loading' && !path) return html`<div class="flex items-center gap-2 p-4 text-muted text-sm"><${Spinner} size=${12} /> Finding the thread's folders…</div>`;
  if (roots.status === 'error') return html`<div class="p-3"><${ErrorBlock} title="Could not find the thread's folders" message=${roots.error} onRetry=${roots.reload} /></div>`;
  if (roots.status === 'ready' && (viewPending || !decided)) {
    return html`<div class="flex items-center gap-2 p-4 text-muted text-sm"><${Spinner} size=${12} /> Loading…</div>`;
  }
  if (!path) return html`<p class="p-4 text-sm text-muted">This thread has no folder to show. Pick a workspace for it first.</p>`;

  const uploadCurrent = fileUi.uploads.items.find((i) => i.status === 'uploading') || fileUi.uploads.items[0];
  const uploadPct = uploadCurrent ? Math.round((uploadCurrent.progress || 0) * 100) : 0;
  const moreCount = Math.max(0, fileUi.uploads.items.length - 1);
  const clip = fileUi.clipboard;
  const action = fileUi.action;
  const barBusy = busy !== '';
  const actionVerb = action ? ({ copy: 'Copying', move: 'Moving', delete: 'Deleting' }[action.verb] || 'Working') : '';

  return html`
  <div class="files-pane flex flex-col flex-1 min-h-0 min-w-0">
    <div class="flex items-center gap-1 h-9 px-2 border-b border-line shrink-0">
      <${IconButton} icon="chevronUp" size=${14} label="Up one folder" disabled=${drives || (!st.parent && !drivesAbove(st))}
        onClick=${() => { if (!st.parent && drivesAbove(st)) { setDrives(true); setTyped(''); } else go(st.parent); }} class="size-7" />
      ${roots.list.length >= 2 && html`<${Select} dense label="Folder" class="w-32 shrink-0" value=${rootOf(roots.list, shown)} onChange=${go} options=${rootOptions(roots.list, shown)} />`}
      <${PathInput} value=${typed} shown=${drives ? '' : shown} onChange=${setTyped} onGo=${go} placeholder=${drives ? 'Drives' : undefined} class="flex-1 min-w-0" />
      <${IconButton} icon="refresh" size=${14} label="Refresh" onClick=${() => void refresh()} class="size-7" />
    </div>
    <div class="flex items-center gap-1 h-9 px-2 border-b border-line shrink-0">
      <${TextInput} dense id="files-filter" value=${query} placeholder="Filter this folder" aria-label="Filter this folder"
        class="flex-1 min-w-0 text-sm"
        onInput=${(ev) => setQueryText(ev.target.value)}
        onKeyDown=${(ev) => { if (ev.key === 'Escape') { ev.preventDefault(); setQueryText(''); ev.currentTarget.blur(); } }} />
      <${IconButton} icon=${hidden ? 'eyeOff' : 'eye'} size=${14} label=${hidden ? 'Hide dotfiles' : 'Show dotfiles'} active=${hidden} aria-pressed=${hidden}
        onClick=${() => { const h = !hidden; setHiddenState(h); writeFiles(path, h); listing.setHidden(h); }} class="size-7" />
      <span class="relative shrink-0">
        <${Button} kind="ghost" aria-label="New" title="New" class="h-7 px-2 text-sm" onClick=${(ev) => { ev.stopPropagation(); setNewOpen((o) => !o); }}>
          <${Icon} name="plus" size=${13} /><span class="filesbar-label">New</span>
        </${Button}>
        <${Popover} open=${newOpen} onClose=${() => setNewOpen(false)} placement="bottom-end" label="New" class="w-44 py-1">
          <button type="button" class="w-full flex items-center gap-2.5 px-3 h-9 text-left hover:bg-hover" onClick=${() => { setNewOpen(false); startCreate('file'); }}>
            <${Icon} name="file" size=${15} class="text-muted" /><span>New file</span></button>
          <button type="button" class="w-full flex items-center gap-2.5 px-3 h-9 text-left hover:bg-hover" onClick=${() => { setNewOpen(false); startCreate('folder'); }}>
            <${Icon} name="folder" size=${15} class="text-muted" /><span>New folder</span></button>
          <button type="button" class="w-full flex items-center gap-2.5 px-3 h-9 text-left hover:bg-hover" onClick=${() => { setNewOpen(false); fileInput.current?.click(); }}>
            <${Icon} name="arrowUp" size=${15} class="text-muted" /><span>Upload files…</span></button>
        <//>
      </span>
    </div>
    ${gone && html`<p class="px-3 py-2 text-xs text-muted border-b border-line shrink-0">That folder is gone. Showing its nearest parent.</p>`}
    <div class="relative flex-1 min-h-0 flex flex-col" ref=${listArea}
      onDragOver=${onListDragOver} onDrop=${onListDrop}
      onDragLeave=${(ev) => { if (!ev.currentTarget.contains(ev.relatedTarget)) setDropDir(''); }}
      onContextMenu=${(ev) => {
        // Right-click on rows opens their menu themselves; anywhere else
        // in the list area — an empty folder included — gets the
        // empty-space menu.
        if (ev.target?.closest?.('[data-file-row],[role="dialog"],[popover]')) return;
        ev.preventDefault();
        afterRelease(ev, () => openEmptyMenu(ev));
      }}>
      ${drives && html`<div class="flex-1 min-h-0 overflow-y-auto py-1 text-sm">
        ${(st.roots || []).map((d) => html`<div key=${d.path} class="flex items-center w-full rounded-lg hover:bg-hover">
          <button type="button" onClick=${() => go(d.path)} title=${d.path}
            class="flex-1 min-w-0 flex items-center gap-2 px-3 h-8 text-left"><${Icon} name="folder" size=${14} class="text-muted shrink-0" /><span class="truncate">${d.name}</span></button>
        </div>`)}
      </div>`}
      ${!drives && html`
        ${st.status === 'loading' && !entries.length && html`<div class="flex items-center gap-2 px-3 py-3 text-muted"><${Spinner} size=${12} /> Loading…</div>`}
        ${st.status === 'error' && html`<div class="p-3"><${ErrorBlock} title="Could not open this folder" message=${st.error} onRetry=${() => void refresh()} /></div>`}
        ${st.status === 'ready' && !entries.length && !creating && html`<p class="px-3 py-3 text-muted">${query ? 'No matches.' : 'This folder is empty.'}</p>`}
        ${st.status === 'ready' && html`${creating && createRow}<div class="flex-1 min-h-0 grid grid-rows-1">
          <${WindowedList}
            items=${items} keyOf=${rowKey} renderRow=${renderEntry} isSelectable=${rowSelectable}
            height="100%" estimateRowHeight=${32} overscan=${10}
            activeKey=${activeKey} onActiveChange=${(k) => { setActiveKey(k); if (k) anchorRef.current = k; }} onActivate=${openEntry}
            onKeyDown=${listKeys} onEndReached=${() => { if (st.hasMore) void listing.loadMore(); }}
            focusOnActivate
            restoreKey=${'files:' + shown} resetKey=${shown + '|' + (st.hidden ? 1 : 0) + '|' + query}
            ariaLabel="Files" />
        </div>`}
      `}
      ${dropDir && html`<div class="absolute inset-0 z-10 grid place-items-center bg-bg/70 pointer-events-none">
        <div class="rounded-xl border border-accent bg-panel px-4 py-3 text-sm shadow-pop">Drop to upload to “${dirName(dropDir)}”</div>
      </div>`}
      ${menu && html`<${FilesMenu} x=${menu.x} y=${menu.y} items=${menuItems()} onClose=${closeMenu} />`}
      <input type="file" multiple class="hidden" ref=${fileInput}
        onChange=${(ev) => {
          const files = [...(ev.target.files || [])].map((f) => ({ name: f.name, file: f }));
          ev.target.value = '';
          if (files.length) enqueueUploads(shown, files, container);
        }} />
    </div>
    ${fileUi.uploads.items.length > 0 && html`<div class="flex items-center gap-2 h-9 px-2 border-t border-line shrink-0 text-sm">
      ${barBusy ? html`<${Spinner} size=${12} />` : html`<${Icon} name="arrowUp" size=${14} class="text-muted" />`}
      <span class="flex-1 min-w-0 truncate text-muted">Uploading ${uploadCurrent?.name || ''} · ${uploadPct}%${moreCount ? ` · ${moreCount} more` : ''}</span>
      <${IconButton} icon="x" size=${14} label="Cancel upload" class="size-7" onClick=${cancelUploads} />
    </div>`}
    ${action && html`<div class="flex items-center gap-2 h-9 px-2 border-t border-line shrink-0 text-sm">
      <${Spinner} size=${12} />
      <span class="flex-1 min-w-0 truncate text-muted">${actionVerb} ${action.count} item${action.count === 1 ? '' : 's'}…</span>
      <${IconButton} icon="x" size=${14} label="Cancel" class="size-7" onClick=${cancelFileAction} />
    </div>`}
    ${(selected.size > 0 || selecting) && html`<div class="flex items-center gap-1 h-9 px-2 border-t border-line shrink-0 text-sm">
      ${barBusy ? html`<${Spinner} size=${12} />` : null}
      <span class="flex-1 min-w-0 truncate text-muted">${selecting ? 'Selecting…' : `${selected.size} selected`}</span>
      <button type="button" aria-label="Copy" title="Copy" class="filesbar-btn h-7 px-2 rounded-md text-muted hover:text-fg hover:bg-hover disabled:opacity-50 inline-flex items-center gap-1" disabled=${barBusy}
        onClick=${() => copyRows([...selected])}><${Icon} name="copy" size=${13} /><span class="filesbar-label">Copy</span></button>
      <button type="button" aria-label="Cut" title="Cut" class="filesbar-btn h-7 px-2 rounded-md text-muted hover:text-fg hover:bg-hover disabled:opacity-50 inline-flex items-center gap-1" disabled=${barBusy}
        onClick=${() => cutRows([...selected])}><${Icon} name="scissors" size=${13} /><span class="filesbar-label">Cut</span></button>
      <button type="button" aria-label="Delete" title="Delete" class="filesbar-btn h-7 px-2 rounded-md text-bad hover:bg-hover disabled:opacity-50 inline-flex items-center gap-1" disabled=${barBusy || !!action}
        onClick=${() => void askDeleteRows([...selected])}><${Icon} name="trash" size=${13} /><span class="filesbar-label">Delete</span></button>
      <${IconButton} icon="x" size=${14} label="Clear selection" class="size-7" onClick=${() => setSelected(new Set())} />
    </div>`}
    ${clip.paths.length > 0 && !action && html`<div class="flex items-center gap-1 h-9 px-2 border-t border-line shrink-0 text-sm">
      ${barBusy ? html`<${Spinner} size=${12} />` : null}
      <span class="flex-1 min-w-0 truncate text-muted">${clip.paths.length} item${clip.paths.length === 1 ? '' : 's'} to ${clip.action === 'move' ? 'move' : 'copy'}</span>
      <button type="button" class="filesbar-btn h-7 px-2 rounded-md text-muted hover:text-fg hover:bg-hover disabled:opacity-50" disabled=${barBusy}
        onClick=${() => void pasteHere()}>Paste here</button>
      <${IconButton} icon="x" size=${14} label="Clear clipboard" class="size-7" onClick=${clearClipboard} />
    </div>`}
  </div>`;
}

