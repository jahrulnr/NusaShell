// ZoomView is the preview popup's one zoom control for pictures and
// diagrams: Zoom in / Zoom out / Reset zoom buttons, + - 0 keys, Ctrl+wheel
// centred on the pointer, and drag-pan above fit (lib/zoom.js owns the
// math). The content keeps its natural size inside a transformed box, so
// an SVG diagram stays vector-crisp at any zoom.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { IconButton, cx } from './ui.js';
import { clampZoom, stepZoom, contentTransform, wheelZoom, panAllowed, ZOOM_MIN, ZOOM_MAX } from '../lib/zoom.js';

// measureContent reads the natural pixel size of what the box holds: an
// <img>'s natural size, an <svg>'s width/height or viewBox, else the box.
function measureContent(inner) {
  const c = inner?.querySelector?.('img') || inner?.querySelector?.('svg') || inner?.firstElementChild || null;
  if (!c) return null;
  let w = 0;
  let h = 0;
  if (c.tagName === 'IMG') {
    w = c.naturalWidth || c.offsetWidth;
    h = c.naturalHeight || c.offsetHeight;
  } else if (c.localName === 'svg') {
    const vb = (c.getAttribute('viewBox') || '').trim().split(/[\s,]+/).map(Number);
    if (vb[2] > 0 && vb[3] > 0) {
      [w, h] = [vb[2], vb[3]];
    } else {
      w = Number(c.getAttribute('width'));
      h = Number(c.getAttribute('height'));
    }
  } else {
    w = c.offsetWidth;
    h = c.offsetHeight;
  }
  return w > 0 && h > 0 ? { w, h } : null;
}

export function ZoomView({ label, children, actions, class: cls = '', viewportClass = '' }) {
  const vpRef = useRef();
  const innerRef = useRef();
  const drag = useRef(null);
  const [view, setView] = useState({ z: 1, panX: 0, panY: 0 });
  const [nat, setNat] = useState(null);
  const [vp, setVp] = useState({ w: 0, h: 0 });
  const [dragging, setDragging] = useState(false);

  // Content size and viewport size drive fit; re-measure when the subtree
  // changes (a diagram's SVG mounts asynchronously), an image loads, or the
  // window resizes.
  useEffect(() => {
    const inner = innerRef.current;
    const vpEl = vpRef.current;
    if (!inner || !vpEl) return;
    const measure = () => {
      const n = measureContent(inner);
      if (n) setNat((p) => (p && p.w === n.w && p.h === n.h ? p : n));
      const w = vpEl.clientWidth || 0;
      const h = vpEl.clientHeight || 0;
      setVp((p) => (p.w === w && p.h === h ? p : { w, h }));
    };
    measure();
    const mo = typeof MutationObserver === 'function' ? new MutationObserver(measure) : null;
    mo?.observe(inner, { childList: true, subtree: true });
    inner.addEventListener('load', measure, true);
    window.addEventListener('resize', measure);
    return () => {
      mo?.disconnect();
      inner.removeEventListener('load', measure, true);
      window.removeEventListener('resize', measure);
    };
  }, []);

  // + - 0 work while the popup is open; typing targets keep their keys.
  useEffect(() => {
    const onKey = (e) => {
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      const t = e.target;
      if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable)) return;
      if (e.key === '+' || e.key === '=') { e.preventDefault(); setView((v) => stepZoom(v, 1)); }
      else if (e.key === '-' || e.key === '_') { e.preventDefault(); setView((v) => stepZoom(v, -1)); }
      else if (e.key === '0') { e.preventDefault(); setView({ z: 1, panX: 0, panY: 0 }); }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  const onWheel = (e) => {
    if (!e.ctrlKey) return;
    e.preventDefault();
    const r = vpRef.current?.getBoundingClientRect?.() || { left: 0, top: 0 };
    setView((v) => wheelZoom({
      vw: vp.w, vh: vp.h, w: nat?.w || 0, h: nat?.h || 0, view: v,
      px: (e.clientX || 0) - r.left, py: (e.clientY || 0) - r.top, deltaY: e.deltaY || 0,
    }));
  };

  const onPointerDown = (e) => {
    if (!panAllowed(view.z)) return;
    drag.current = { id: e.pointerId, x: e.clientX || 0, y: e.clientY || 0, panX: view.panX, panY: view.panY };
    setDragging(true);
    vpRef.current?.setPointerCapture?.(e.pointerId);
    e.preventDefault?.();
  };
  const onPointerMove = (e) => {
    const d = drag.current;
    if (!d || (e.pointerId != null && e.pointerId !== d.id)) return;
    setView((v) => ({ ...v, panX: d.panX + ((e.clientX || 0) - d.x), panY: d.panY + ((e.clientY || 0) - d.y) }));
  };
  const endDrag = () => { drag.current = null; setDragging(false); };

  const t = nat ? contentTransform({ vw: vp.w, vh: vp.h, w: nat.w, h: nat.h, z: view.z, panX: view.panX, panY: view.panY }) : null;
  const innerStyle = nat && t
    ? { width: nat.w + 'px', height: nat.h + 'px', transform: `translate(${t.x}px, ${t.y}px) scale(${t.scale})`, transformOrigin: '0 0' }
    : { width: 'max-content', height: 'max-content' };
  const pct = Math.round(clampZoom(view.z) * 100);

  return html`<div class=${cx('flex flex-col rounded-xl border border-line overflow-hidden', cls)} style="background:var(--code-bg)" data-zoom-view=${label || ''}>
    <div class="flex items-center gap-1 px-2 py-1 border-b border-line shrink-0">
      <${IconButton} icon="minus" label="Zoom out" onClick=${() => setView((v) => stepZoom(v, -1))} disabled=${view.z <= ZOOM_MIN} />
      <span class="text-2xs text-muted w-9 text-center tabular-nums" aria-hidden="true">${pct}%</span>
      <${IconButton} icon="plus" label="Zoom in" onClick=${() => setView((v) => stepZoom(v, 1))} disabled=${view.z >= ZOOM_MAX} />
      <${IconButton} icon="fit" label="Reset zoom" onClick=${() => setView({ z: 1, panX: 0, panY: 0 })}
        disabled=${view.z === 1 && view.panX === 0 && view.panY === 0} />
      ${actions}
    </div>
    <div ref=${vpRef} data-zoom=${view.z} class=${cx('relative flex-1 min-h-0 overflow-hidden', viewportClass)}
      style=${{ touchAction: panAllowed(view.z) ? 'none' : 'pan-y', cursor: dragging ? 'grabbing' : panAllowed(view.z) ? 'grab' : '' }}
      onWheel=${onWheel} onPointerDown=${onPointerDown} onPointerMove=${onPointerMove} onPointerUp=${endDrag} onPointerCancel=${endDrag}>
      <div ref=${innerRef} class="absolute left-0 top-0" style=${innerStyle}>${children}</div>
    </div>
  </div>`;
}
