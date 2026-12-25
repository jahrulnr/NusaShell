// StudioReferences is a studio room's attachment strip: the files a turn
// carries as references, each captioned by the role its position gives it
// — Reference N for an image studio, first frame, last frame, or audio
// for a video one. The composer feeds it the draft's files; the edit
// sheet feeds it the kept stored files and the ones being added. Files
// leave through onRemove — the composer passes none and they go through
// removeFile, the same as the chat chips.
import { html, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore } from '../lib/store.js';
import { sourceOf } from '../lib/api.js';
import { removeFile, studioEvidence } from '../lib/chat.js';
import { attachmentCandidate } from '../lib/references.js';
import { classifyStudioReferences, mediaKindOf, studioReferenceNoticeLines } from '../lib/studio-intake.js';
import { Icon } from './icons.js';
import { ReferenceMenuItem, ReferenceSource } from './reference-source.js';
import { IconButton, Popover, cx, Spinner } from './ui.js';

// RefThumb is a tile's picture: the image sourceOf resolves — a local
// preview, the files API for a stored file: URI — or the file icon when
// there is none or the image fails to load.
function RefThumb({ room, f, image }) {
  const [broken, setBroken] = useState(false);
  const src = image ? sourceOf(room, f) : '';
  if (!src || broken) {
    return html`<span class="absolute inset-0 flex items-center justify-center text-muted"><${Icon} name="file" size=${22} /></span>`;
  }
  return html`<img src=${src} alt="" class="size-full object-cover" onError=${() => setBroken(true)} />`;
}

// RefMenu is the hover "more" a referenced tile carries — the same popover
// the Files rows use. The button hides until the wrapper is hovered; the
// popover stays a sibling so an open menu does not vanish on pointer leave.
function RefMenu({ name, candidate }) {
  const [open, setOpen] = useState(false);
  return html`<span class="absolute start-0.5 top-0.5">
    <${IconButton} icon="more" size=${13} label=${'Attachment actions: ' + name}
      class="size-5 rounded-full border border-line bg-panel text-faint shadow-sm invisible group-hover/ref:visible group-focus-within/ref:visible [@media(pointer:coarse)]:visible"
      onClick=${() => setOpen(!open)} />
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="bottom-start" label="Attachment actions" class="sm:w-52 py-1">
      <${ReferenceMenuItem} candidate=${candidate} onDone=${() => setOpen(false)} />
    </${Popover}>
  </span>`;
}

// RefItem is one tile: thumb, remove, role caption. A kept stored file —
// one whose file: URI names a workspace path — is also a reference source;
// a pending upload's preview is not.
function RefItem({ room, f, kindOf, role, onRemove }) {
  const candidate = attachmentCandidate(room, f);
  const tile = html`<div class="flex w-16 flex-col gap-1">
    <div class=${cx('relative size-16 overflow-hidden rounded-lg border bg-panel', f.status === 'error' ? 'border-bad/60' : 'border-line')}>
      ${f.status === 'uploading'
        ? html`<span class="absolute inset-0 flex items-center justify-center"><${Spinner} size=${18} /></span>`
        : html`<${RefThumb} room=${room} f=${f} image=${kindOf(f) === 'image'} />`}
      <button type="button" aria-label=${'Remove ' + f.name} onClick=${() => onRemove(f)}
        class="absolute right-1 top-1 size-6 inline-flex items-center justify-center rounded text-faint hover:text-fg hover:bg-hover"><${Icon} name="x" size=${12} /></button>
    </div>
    <div class=${cx('truncate text-center text-[11px]', f.status === 'error' ? 'text-bad' : 'text-muted')}>${f.status === 'error' ? f.error : role || f.name}</div>
  </div>`;
  return candidate
    ? html`<${ReferenceSource} candidate=${candidate}>${tile}<${RefMenu} name=${f.name} candidate=${candidate} /></${ReferenceSource}>`
    : tile;
}

export function StudioReferences({ room, files, kind, onRemove }) {
  // The capability cache emits through the store when its answer lands. The
  // strip subscribes itself because an edit sheet is not a child of the
  // composer whose settings chip triggered the read.
  useStore();
  const kindOf = (f) => mediaKindOf(f.mediaType || f.name);
  const images = files.filter((f) => kindOf(f) === 'image');
  const audios = files.filter((f) => kindOf(f) === 'audio');
  const role = (f) => {
    const k = kindOf(f);
    if (kind === 'image' || kind === 'music') { const i = images.indexOf(f); return i >= 0 ? 'Reference ' + (i + 1) : ''; }
    if (k === 'image') return images.indexOf(f) === 0 ? 'First frame' : 'Last frame';
    if (k === 'audio') { const i = audios.indexOf(f); return i === 0 ? 'Audio' : 'Audio ' + (i + 1); }
    return '';
  };
  const drop = onRemove || ((f) => removeFile(room, f.key));
  const evidence = studioEvidence(room) || {};
  const lines = studioReferenceNoticeLines(classifyStudioReferences(kind, files, evidence));
  const tiles = html`<div class="flex flex-wrap gap-2" role="group" aria-label="References">
    ${files.map((f) => html`<${RefItem} key=${f.key} room=${room} f=${f} kindOf=${kindOf} role=${role(f)} onRemove=${drop} />`)}
  </div>`;
  if (!lines.length) return html`<div class="px-3 pt-2.5">${tiles}</div>`;
  return html`<div class="flex flex-col gap-1.5 px-3 pt-2.5">
    ${lines.map((line) => html`<div key=${line.text} class=${cx('flex items-start gap-1.5 text-xs', line.type === 'blocked' ? 'text-bad' : 'text-warn')}
      role=${line.type === 'blocked' ? 'alert' : 'status'}>
      <${Icon} name="alert" size=${13} class="mt-px shrink-0" />
      <span class="min-w-0 flex-1">${line.text}</span>
    </div>`)}
    ${tiles}
  </div>`;
}
