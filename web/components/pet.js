// Settings → Desktop pet, inside NusaShell Desktop only: show or hide the
// pet, pick which one, and copy pets in from ChatGPT desktop. The shell
// owns all of it; the page renders what the bridge's list says.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { desktopPet, onDesktopPetChanged } from '../lib/desktopshell.js';
import { searchMatches } from '../lib/search.js';
import { toast, askConfirm } from '../lib/store.js';
import { Button, ErrorBlock, IconButton, Toggle, cx } from './ui.js';
import { WindowedList } from './windowed-list.js';

const ROW_PX = 72;
const VISIBLE_ROWS = 6;
// A list this short is read at a glance; a longer one gets a search box.
const SEARCH_FROM = 8;
const CELL = { width: 192, height: 208 };
// Drawn at twice its 48×52 size, for dense screens.
const PORTRAIT = { width: 96, height: 104 };

// The bridge wraps a refusal in Electron's own sentence; the reason is
// what follows it.
const reason = (error) => String(error?.message || error).replace(/^Error invoking remote method '[^']*': (Error: )?/, '');

// Portrait draws the sheet's first idle frame. The sheet is read when the
// row mounts, so a long list only loads the pets on screen.
function Portrait({ of }) {
  const ref = useRef(null);
  const { key, folder } = of;
  useEffect(() => {
    let gone = false;
    (async () => {
      const sheet = await desktopPet('sheet', key ? { key } : { folder });
      if (!sheet || gone) return;
      const frame = await createImageBitmap(new Blob([sheet], { type: 'image/webp' }), 0, 0, CELL.width, CELL.height,
        { resizeWidth: PORTRAIT.width, resizeHeight: PORTRAIT.height, resizeQuality: 'high' });
      if (!gone) ref.current?.getContext('2d').drawImage(frame, 0, 0);
      frame.close();
    })().catch(() => { /* the row reads without its picture */ });
    return () => { gone = true; };
  }, [key, folder]);
  return html`<canvas ref=${ref} width=${PORTRAIT.width} height=${PORTRAIT.height} aria-hidden="true" class="w-12 h-[52px] shrink-0"></canvas>`;
}

function PetList({ title, pets, renderAction, isCurrent = () => false }) {
  const [query, setQuery] = useState('');
  const shown = useMemo(
    () => pets.filter((pet) => searchMatches(`${pet.name} ${pet.description}`, query)),
    [pets, query],
  );
  return html`<section class="rounded-xl border border-line bg-panel overflow-hidden" aria-label=${title}>
    <div class="flex items-center gap-3 px-4 pt-3.5 pb-2">
      <h3 class="flex-1 text-[13px] font-medium">${title}</h3>
      ${pets.length >= SEARCH_FROM && html`<input value=${query} placeholder="Search" aria-label=${`Search ${title}`}
        onInput=${(e) => setQuery(e.target.value)}
        class="w-40 h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent" />`}
    </div>
    ${shown.length === 0 ? html`<p class="px-4 pb-4 text-[13px] text-muted">No pet matches.</p>`
      : html`<${WindowedList} items=${shown} keyOf=${(pet) => pet.key || pet.folder} ariaLabel=${title}
        height=${Math.min(shown.length, VISIBLE_ROWS) * ROW_PX + 'px'} estimateRowHeight=${ROW_PX} resetKey=${query}
        renderRow=${(pet) => html`<div class="flex items-center gap-3 px-4 h-[72px] border-t border-line">
          <${Portrait} of=${pet} />
          <div class="flex-1 min-w-0">
            <div class="text-[13px] font-medium truncate">${pet.name}</div>
            <div class=${cx('text-xs truncate', pet.error ? 'text-bad' : 'text-muted')}>${pet.error || pet.description}</div>
          </div>
          ${isCurrent(pet) ? html`<span class="text-xs text-accent">In use</span>` : null}
          ${renderAction(pet)}
        </div>`} />`}
  </section>`;
}

export function DesktopPet() {
  const [data, setData] = useState(undefined);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState('');
  const load = async () => {
    try { setData(await desktopPet('list')); setError(''); } catch (e) { setError(reason(e)); }
  };
  useEffect(() => { void load(); return onDesktopPetChanged(load); }, []);

  const act = async (name, action, arg) => {
    setBusy(name);
    try { await desktopPet(action, arg); } catch (e) { toast(reason(e), 'error'); }
    await load();
    setBusy('');
  };
  const importPet = async (pet) => {
    if (pet.installed && !await askConfirm({
      title: `Replace ${pet.name}?`,
      body: 'The copy in NusaShell is overwritten with the one from ChatGPT.',
      confirm: 'Replace',
    })) return;
    await act(`import ${pet.folder}`, 'import', { folder: pet.folder, replace: pet.installed });
  };
  const removePet = async (pet) => {
    if (await askConfirm({
      title: `Remove ${pet.name}?`, body: 'Its files are deleted from NusaShell.', confirm: 'Remove', danger: true,
    })) await act(`remove ${pet.key}`, 'remove', { key: pet.key });
  };

  const header = html`<div class="mb-4">
    <h2 class="text-[17px] font-semibold">Desktop pet</h2>
    <p class="text-muted text-[13px] mt-0.5">A companion on your desktop that shows when threads work. Click it to chat.</p>
  </div>`;
  if (error && !data) return html`<div>${header}<${ErrorBlock} title="Could not load the desktop pet" message=${error} onRetry=${load} /></div>`;
  if (data === undefined) {
    return html`<div>${header}<section class="rounded-xl border border-line bg-panel px-4 py-3.5" aria-busy="true">
      <div class="skeleton h-5 w-44 rounded"></div></section></div>`;
  }
  if (data === null) return html`<div>${header}<p class="text-[13px] text-muted">Not available here. The pet needs the latest NusaShell Desktop on Windows, macOS, or Linux with an X11 session.</p></div>`;

  return html`<div>${header}
    <div class="flex flex-col gap-3">
      <section class="rounded-xl border border-line bg-panel px-4 py-3.5 flex items-center gap-3">
        <div class="flex-1 text-[13px] font-medium">Show the pet</div>
        <${Toggle} label="Show the pet" checked=${data.enabled} disabled=${!!busy} onChange=${(enabled) => act('enable', 'enable', { enabled })} />
      </section>
      <${PetList} title="Pets" pets=${data.pets} isCurrent=${(pet) => pet.key === data.pet} renderAction=${(pet) => html`
        ${pet.key !== data.pet && html`<${Button} busy=${busy === `choose ${pet.key}`} disabled=${!!busy} aria-label=${`Use ${pet.name}`}
          onClick=${() => act(`choose ${pet.key}`, 'choose', { key: pet.key })}>Use</${Button}>`}
        ${!pet.builtin && html`<${IconButton} icon="trash" label=${`Remove ${pet.name}`} disabled=${!!busy} onClick=${() => removePet(pet)} />`}`} />
      ${data.importable.length > 0 && html`<${PetList} title="From ChatGPT desktop" pets=${data.importable} renderAction=${(pet) => !pet.error && html`
        <${Button} busy=${busy === `import ${pet.folder}`} disabled=${!!busy} aria-label=${`${pet.installed ? 'Replace' : 'Import'} ${pet.name}`}
          onClick=${() => importPet(pet)}>${pet.installed ? 'Replace' : 'Import'}</${Button}>`} />`}
    </div>
  </div>`;
}
