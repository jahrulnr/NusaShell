// StudioReferences is a studio room's attachment strip: the files a turn
// carries as references, each captioned by the role its position gives it
// — Reference N for an image studio, first frame, last frame, or audio
// for a video one. The composer feeds it the draft's files; the edit
// sheet feeds it the kept stored files and the ones being added. Files
// leave through onRemove — the composer passes none and they go through
// removeFile, the same as the chat chips.
import { html, useState } from '/vendor/preact/htm-preact.mjs';
import { sourceOf } from '../lib/api.js';
import { removeFile } from '../lib/chat.js';
import { mediaKindOf } from '../lib/studio-intake.js';
import { Icon } from './icons.js';
import { cx, Spinner } from './ui.js';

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

export function StudioReferences({ room, files, kind, onRemove }) {
  const kindOf = (f) => mediaKindOf(f.mediaType || f.name);
  const images = files.filter((f) => kindOf(f) === 'image');
  const audios = files.filter((f) => kindOf(f) === 'audio');
  const role = (f) => {
    const k = kindOf(f);
    if (kind === 'image') { const i = images.indexOf(f); return i >= 0 ? 'Reference ' + (i + 1) : ''; }
    if (k === 'image') return images.indexOf(f) === 0 ? 'First frame' : 'Last frame';
    if (k === 'audio') { const i = audios.indexOf(f); return i === 0 ? 'Audio' : 'Audio ' + (i + 1); }
    return '';
  };
  const drop = onRemove || ((f) => removeFile(room, f.key));
  return html`<div class="flex flex-wrap gap-2 px-3 pt-2.5" role="group" aria-label="References">
    ${files.map((f) => html`<div key=${f.key} class="flex w-16 flex-col gap-1">
      <div class=${cx('relative size-16 overflow-hidden rounded-lg border bg-panel', f.status === 'error' ? 'border-bad/60' : 'border-line')}>
        ${f.status === 'uploading'
          ? html`<span class="absolute inset-0 flex items-center justify-center"><${Spinner} size=${18} /></span>`
          : html`<${RefThumb} room=${room} f=${f} image=${kindOf(f) === 'image'} />`}
        <button type="button" aria-label=${'Remove ' + f.name} onClick=${() => drop(f)}
          class="absolute right-1 top-1 size-6 inline-flex items-center justify-center rounded text-faint hover:text-fg hover:bg-hover"><${Icon} name="x" size=${12} /></button>
      </div>
      <div class=${cx('truncate text-center text-[11px]', f.status === 'error' ? 'text-bad' : 'text-muted')}>${f.status === 'error' ? f.error : role(f) || f.name}</div>
    </div>`)}
  </div>`;
}
