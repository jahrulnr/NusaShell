// viewers.js holds the file viewers the preview dialog and the document
// page share: code, Markdown, image, media, PDF, and diagram. Nothing
// here reads app state — every behavior a host owns (file links, diagram
// opens, toasts) arrives as a prop, so the same components mount on the
// document origin where no store exists.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import hljs from '/vendor/highlight/highlight.min.mjs';
import { renderInto, disposeTree, handleCopyClick } from '../lib/markdown.js';
import { Player } from './player.js';
import { DiagramPreview } from './diagramview.js';
import { ZoomView } from './zoom.js';
import { Spinner, cx } from './ui.js';

const ext = (name) => (/\.([a-z0-9]+)$/i.exec(name)?.[1] || '').toLowerCase();
const LANG = { js: 'javascript', mjs: 'javascript', cjs: 'javascript', ts: 'typescript', tsx: 'typescript', jsx: 'javascript', py: 'python', rb: 'ruby', rs: 'rust', sh: 'bash', zsh: 'bash', yml: 'yaml', md: 'markdown', htm: 'xml', html: 'xml', svg: 'xml', vue: 'xml', h: 'c', hpp: 'cpp', cc: 'cpp', kt: 'kotlin', cs: 'csharp', ps1: 'powershell', toml: 'ini', conf: 'ini', env: 'ini', dockerfile: 'dockerfile', mod: 'go', sum: 'plaintext' };
function language(name) {
  const e = ext(name) || name.toLowerCase();
  const l = LANG[e] || e;
  return hljs.getLanguage(l) ? l : '';
}

// CodeView is syntax-highlighted text: one highlighted line per row so
// spans never straddle lines, a line number gutter, and the optional
// target line marked and scrolled to.
export function CodeView({ name, text, line = 0, truncated = false }) {
  const ref = useRef();
  const rows = text.endsWith('\n') ? text.slice(0, -1).split('\n') : text.split('\n');
  const target = line > 0 && line <= rows.length ? line : 0;
  const beyond = line > 0 && line > rows.length;
  const lang = text.length <= 512 * 1024 ? language(name) : '';
  let lines = rows.map((r) => ({ __html: null, text: r }));
  if (lang) {
    // Highlight each line on its own: spans never straddle rows, at the
    // cost of multi-line constructs (block comments) losing some color.
    lines = rows.map((r) => {
      try { return { __html: hljs.highlight(r, { language: lang, ignoreIllegals: true }).value }; } catch { return { text: r }; }
    });
  }
  // After the dialog has opened: a child's effect runs before its parent's.
  useEffect(() => {
    const id = requestAnimationFrame(() => ref.current?.querySelector('[data-selected]')?.scrollIntoView({ block: 'center' }));
    return () => cancelAnimationFrame(id);
  }, [target, text]);
  const width = String(rows.length).length;
  return html`<div class="flex flex-col gap-2">
    ${beyond && html`<div class="text-xs text-muted">${truncated
      ? `Line ${line} is past the part of this file the preview loaded (${rows.length} lines).`
      : `Line ${line} is past the end of the file (${rows.length} lines).`}</div>`}
    <pre ref=${ref} class="text-xs leading-[1.55] font-mono overflow-auto"><code class="block min-w-max">${lines.map((l, i) => html`<div key=${i}
        class=${cx('flex border-l-2', i + 1 === target ? 'border-accent bg-[color-mix(in_srgb,var(--accent)_14%,transparent)]' : 'border-transparent')} data-selected=${i + 1 === target ? '1' : undefined}>
        <span class=${cx('select-none text-right pr-3 shrink-0', i + 1 === target ? 'text-accent font-semibold' : 'text-faint')} style=${{ width: width + 2 + 'ch' }}>${i + 1}</span>
        ${l.__html != null ? html`<span class="whitespace-pre" dangerouslySetInnerHTML=${{ __html: l.__html }}></span>` : html`<span class="whitespace-pre">${l.text}</span>`}
      </div>`)}</code></pre>
  </div>`;
}

// MarkdownView renders sanitized Markdown; onActivate gets first claim
// on clicks (file links, media buttons, diagram opens — whatever the host
// owns), and copy buttons work everywhere through handleCopyClick.
export function MarkdownView({ text, docURL = '', onActivate, onKeyDown }) {
  const ref = useRef();
  useEffect(() => { renderInto(ref.current, text, { docURL }); return () => disposeTree(ref.current); }, [text, docURL]);
  const click = (e) => {
    if (onActivate?.(e)) return;
    handleCopyClick(e);
  };
  return html`<div ref=${ref} class="md" onClick=${click} onKeyDown=${onKeyDown}></div>`;
}

export function ImageView({ src, name, class: cls = 'h-[62dvh]' }) {
  return html`<${ZoomView} label="Image" class=${cls}><img src=${src} alt=${name} class="block max-w-none" /></${ZoomView}>`;
}

export function MediaView({ kind, src }) {
  return html`<${Player} kind=${kind} src=${src} />`;
}

// PdfView uses the browser's own viewer when it has one; pdf.js renders
// the pages itself otherwise — lazily, one canvas per page as it nears
// the viewport. isEvalSupported stays off and FontFace stays off: the
// document page's CSP allows fonts from 'self' and data: only, so glyph
// paths are the render that cannot be blocked.
export function PdfView({ src, name, class: cls = 'w-full h-[70dvh] rounded-lg border border-line bg-white' }) {
  if (typeof navigator !== 'undefined' && navigator.pdfViewerEnabled) {
    return html`<iframe src=${src} title=${name} class=${cls}></iframe>`;
  }
  return html`<${PdfJs} src=${src} name=${name} />`;
}

function PdfJs({ src }) {
  const [st, setSt] = useState({ status: 'loading' });
  const docRef = useRef(null);
  const taskRef = useRef(null);
  const hostRef = useRef(null);
  const renderedRef = useRef(new Set());

  useEffect(() => {
    let dead = false;
    setSt({ status: 'loading' });
    renderedRef.current = new Set();
    (async () => {
      try {
        const pdfjs = await import('/vendor/pdfjs/pdf.min.mjs');
        pdfjs.GlobalWorkerOptions.workerSrc = '/vendor/pdfjs/pdf.worker.min.mjs';
        const task = pdfjs.getDocument({
          url: src,
          isEvalSupported: false,
          disableFontFace: true,
          cMapUrl: '/vendor/pdfjs/cmaps/',
          cMapPacked: true,
          standardFontDataUrl: '/vendor/pdfjs/standard_fonts/',
          wasmUrl: '/vendor/pdfjs/wasm/',
        });
        taskRef.current = task;
        const pdf = await task.promise;
        if (dead) { void task.destroy(); return; }
        docRef.current = pdf;
        // Page boxes first: every placeholder gets its real proportions
        // before its canvas renders, so scrolling never jumps.
        const boxes = await Promise.all(
          Array.from({ length: pdf.numPages }, (_, i) => pdf.getPage(i + 1).then((p) => {
            const v = p.getViewport({ scale: 1 });
            return `${v.width} / ${v.height}`;
          })),
        );
        if (dead) return;
        setSt({ status: 'ready', numPages: pdf.numPages, boxes });
      } catch (e) {
        if (!dead) setSt({ status: 'error', error: e?.message || 'Could not render this PDF.' });
      }
    })();
    return () => {
      dead = true;
      const pdf = docRef.current;
      docRef.current = null;
      void taskRef.current?.destroy();
      taskRef.current = null;
      void pdf?.destroy?.();
    };
  }, [src]);

  // A page canvas renders the first time its placeholder nears the
  // viewport; a window resize re-renders what is already on screen.
  useEffect(() => {
    const host = hostRef.current;
    const pdf = docRef.current;
    if (st.status !== 'ready' || !host || !pdf) return undefined;
    const renderPage = async (el) => {
      const idx = Number(el.dataset.page);
      if (!idx || el.dataset.done || el.dataset.busy) return;
      el.dataset.busy = '1';
      try {
        const page = await pdf.getPage(idx);
        const base = page.getViewport({ scale: 1 });
        const cssW = el.clientWidth || 720;
        const dpr = Math.min(globalThis.devicePixelRatio || 1, 2);
        const viewport = page.getViewport({ scale: (cssW / base.width) * dpr });
        const canvas = el.querySelector('canvas');
        canvas.width = Math.max(1, Math.floor(viewport.width));
        canvas.height = Math.max(1, Math.floor(viewport.height));
        await page.render({ canvasContext: canvas.getContext('2d'), viewport }).promise;
        el.dataset.done = '1';
        renderedRef.current.add(idx);
      } catch { /* a page that fails stays a placeholder */ }
      delete el.dataset.busy;
    };
    const io = new IntersectionObserver((entries) => {
      for (const en of entries) {
        if (en.isIntersecting) void renderPage(en.target);
      }
    }, { root: host, rootMargin: '400px' });
    host.querySelectorAll('.pdf-page').forEach((el) => io.observe(el));
    let timer = 0;
    const ro = new ResizeObserver(() => {
      clearTimeout(timer);
      timer = setTimeout(() => {
        for (const idx of renderedRef.current) {
          const el = host.querySelector(`.pdf-page[data-page="${idx}"]`);
          if (el) { delete el.dataset.done; renderedRef.current.delete(idx); void renderPage(el); }
        }
      }, 200);
    });
    ro.observe(host);
    return () => { io.disconnect(); ro.disconnect(); clearTimeout(timer); };
  }, [st.status, st.numPages]);

  if (st.status === 'loading') {
    return html`<div class="flex items-center gap-2 text-muted text-sm py-8 justify-center"><${Spinner} /> Loading the file…</div>`;
  }
  if (st.status === 'error') {
    return html`<div class="text-sm text-muted py-6">${st.error}</div>`;
  }
  return html`<div ref=${hostRef} class="flex flex-col gap-3 overflow-auto flex-1 min-h-0">
    ${Array.from({ length: st.numPages }, (_, i) => html`<div key=${i} class="pdf-page mx-auto w-full max-w-[820px] bg-white shadow-sm"
      data-page=${i + 1} style=${{ aspectRatio: st.boxes?.[i] }}>
      <canvas class="block w-full h-auto"></canvas>
    </div>`)}
  </div>`;
}

export function DiagramView({ source }) {
  return html`<${DiagramPreview} source=${source} />`;
}

// Viewer dispatches on the kind the host resolved: image, video, audio,
// pdf, markdown, text (code), diagram. Table, office, and unsupported
// kinds are the document page's own states and never reach it.
export function Viewer({ kind, name, url, text, source, line = 0, truncated = false, docURL = '', onActivate, onKeyDown, class: cls }) {
  switch (kind) {
    case 'image': return html`<${ImageView} src=${url} name=${name} class=${cls} />`;
    case 'video':
    case 'audio': return html`<${MediaView} kind=${kind} src=${url} />`;
    case 'pdf': return html`<${PdfView} src=${url} name=${name} class=${cls} />`;
    case 'markdown': return html`<${MarkdownView} text=${text} docURL=${docURL} onActivate=${onActivate} onKeyDown=${onKeyDown} />`;
    case 'diagram': return html`<${DiagramView} source=${source} />`;
    default: return html`<${CodeView} name=${name} text=${text} line=${line} truncated=${truncated} />`;
  }
}
