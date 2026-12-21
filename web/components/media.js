// Media a thread shows: what the owner attached, what a reply sent to a chat,
// and what a tool put in front of the model (a read_media file, a browser
// screenshot). Every piece opens in the preview overlay when clicked; none of
// it is a link to a new tab. A file is served through the files API by its
// stored reference, so what shows is what the model was given.
import { html, useState } from '/vendor/preact/htm-preact.mjs';
import { sourceOf } from '../lib/api.js';
import { attachmentCandidate } from '../lib/references.js';
import { Icon } from './icons.js';
import { openPreview } from './preview.js';
import { Player } from './player.js';
import { ReferenceMenuItem, ReferenceSource } from './reference-source.js';
import { IconButton, Popover, cx } from './ui.js';

const nameOf = (a) => a.name || (a.uri || '').split('/').pop() || 'file';
const kindOf = (a) => (a.modality || (a.mediaType === 'application/pdf' ? 'pdf' : (a.mediaType || '').split('/')[0]) || 'file');
const CHIP_ICON = { audio: 'volume', video: 'video', image: 'image', file: 'file', pdf: 'file' };

// Sizes: a message's own files, a tool's output in its card, and the strip
// under a collapsed run of tools.
const SIZE = {
  message: { img: 'h-28 max-w-[min(14rem,100%)]', video: 'h-28 max-w-[min(14rem,100%)]' },
  tool: { img: 'max-h-56 max-w-full', video: 'max-h-56 max-w-full' },
  strip: { img: 'h-12 max-w-[min(6rem,100%)]', video: 'h-12 max-w-[min(6rem,100%)]' },
};

function Chip({ icon, name, onClick, title }) {
  const inner = html`<${Icon} name=${icon} size=${13} class="shrink-0 text-muted" /><span class="truncate">${name}</span>`;
  const cls = 'inline-flex items-center gap-1.5 h-8 max-w-64 min-w-0 px-2.5 rounded-lg border border-line bg-panel text-[13px]';
  return onClick
    ? html`<button type="button" onClick=${onClick} title=${title || name} class=${cx(cls, 'hover:bg-hover')}>${inner}</button>`
    : html`<span class=${cls} title=${title || name}>${inner}</span>`;
}

// MediaMenu is the hover "more" a referenced attachment carries — the same
// popover the Files rows use, in the source row's flex layout beside the
// media so its space is reserved whether the button shows or not. The button
// hides until the wrapper is hovered; the popover stays a sibling so an open
// menu does not vanish when the pointer leaves. No transform on the wrapper:
// a transformed element is the containing block for the popover's fixed
// bottom sheet.
function MediaMenu({ name, candidate }) {
  const [open, setOpen] = useState(false);
  return html`<span class="relative shrink-0">
    <${IconButton} icon="more" size=${13} label=${'Attachment actions: ' + name}
      class="size-5 rounded-full border border-line bg-panel text-faint shadow-sm invisible group-hover/ref:visible group-focus-within/ref:visible [@media(pointer:coarse)]:visible"
      onClick=${() => setOpen(!open)} />
    <${Popover} open=${open} onClose=${() => setOpen(false)} layer="top" placement="bottom-end" label="Attachment actions" class="sm:w-52 py-1">
      <${ReferenceMenuItem} candidate=${candidate} onDone=${() => setOpen(false)} />
    </${Popover}>
  </span>`;
}

// Media is one piece of media: a thumbnail for a picture or a video, a chip
// for anything else, and a click that opens the overlay. actions, when a
// caller gives one, renders under it — a studio reply's "use as reference".
// player, when a caller gives one, plays a reply's audio inline instead of
// behind the overlay — the same Player the preview uses, with its own
// labels. A stored file: URI makes the item a reference source; a pending
// upload or a remote address does not.
export function Media({ room, a, size = 'message', actions, player }) {
  const [broken, setBroken] = useState(false);
  const src = sourceOf(room, a);
  const name = nameOf(a);
  const kind = kindOf(a);
  const candidate = attachmentCandidate(room, a);
  let view;
  if (!src) view = html`<${Chip} icon=${CHIP_ICON[kind] || 'paperclip'} name=${name} title=${a.uri} />`;
  else if (kind === 'image' && !broken) {
    view = html`<button type="button" onClick=${(e) => openPreview(src, name, 0, e.currentTarget)} title=${name} class="relative block min-w-0 rounded-xl overflow-hidden border border-line bg-panel">
      <img src=${src} alt=${name} loading="lazy" onError=${() => setBroken(true)} class=${cx(SIZE[size].img, 'object-cover')} />
    </button>`;
  } else if (kind === 'video' && !broken) {
    // The first frame stands in for the clip; the overlay plays it.
    view = html`<button type="button" onClick=${(e) => openPreview(src, name, 0, e.currentTarget)} title=${name} class="relative block min-w-0 rounded-xl overflow-hidden border border-line bg-panel">
      <video src=${src + '#t=0.1'} muted playsinline preload="metadata" onError=${() => setBroken(true)} class=${cx(SIZE[size].video, 'object-cover pointer-events-none')}></video>
      <span class="absolute inset-0 flex items-center justify-center bg-black/25 text-white"><${Icon} name="play" size=${size === 'strip' ? 14 : 22} /></span>
    </button>`;
  } else if (kind === 'audio' && player) {
    view = html`<div class="min-w-0 max-w-full"><${Player} kind="audio" src=${src} /></div>`;
  } else {
    view = html`<${Chip} icon=${broken ? 'alert' : CHIP_ICON[kind] || 'paperclip'} name=${name} onClick=${(e) => openPreview(src, name, 0, e.currentTarget)}
      title=${broken ? name + ' — the file is no longer there' : name} />`;
  }
  const body = candidate
    ? html`<${ReferenceSource} candidate=${candidate} class="flex items-center gap-1 min-w-0 max-w-full">${view}<${MediaMenu} name=${name} candidate=${candidate} /></${ReferenceSource}>`
    : view;
  if (!actions) return body;
  return html`<div class="flex flex-col items-start gap-1">${body}${actions}</div>`;
}

// Attachments of a message: stored ones by their file URI, pending ones by
// their local preview. User files sit right, files a reply sent left.
// actions, when given, is called per attachment for the slot under it;
// player lets a reply's audio attachments play inline.
export function Attachments({ room, list, start = false, actions, player }) {
  if (!list?.length) return null;
  return html`<div class=${cx('flex flex-wrap gap-1.5 max-w-[85%]', start ? 'justify-start' : 'justify-end')}>
    ${list.map((a, i) => html`<${Media} key=${i} room=${room} a=${a} actions=${actions?.(a)} player=${player} />`)}
  </div>`;
}

// ToolMedia is what a tool showed the model. In a tool's card it is large;
// under a collapsed run of tools it is a strip of thumbnails, so the owner
// sees what the model saw without opening each call.
export function ToolMedia({ room, list, size = 'tool' }) {
  if (!list?.length) return null;
  return html`<div class="flex flex-wrap gap-2">
    ${list.map((a, i) => html`<${Media} key=${i} room=${room} a=${a} size=${size} />`)}
  </div>`;
}
