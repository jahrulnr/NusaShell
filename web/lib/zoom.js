// Zoom math for the preview popup's image and diagram views. The factor z
// is relative to fit: z = 1 shows the content fitted inside the viewport,
// clamped to [ZOOM_MIN, ZOOM_MAX]; each step multiplies or divides by
// ZOOM_STEP, and reset returns to fit with no pan.
export const ZOOM_MIN = 0.25;
export const ZOOM_MAX = 4;
export const ZOOM_STEP = 1.25;

export const clampZoom = (z) => Math.min(ZOOM_MAX, Math.max(ZOOM_MIN, Number.isFinite(z) ? z : 1));
export const zoomIn = (z) => clampZoom(z * ZOOM_STEP);
export const zoomOut = (z) => clampZoom(z / ZOOM_STEP);

// fitScale is the scale that contains a w×h box inside a vw×vh viewport.
// Unmeasurable input answers 1 so callers render the content untransformed.
export const fitScale = (vw, vh, w, h) =>
  vw > 0 && vh > 0 && w > 0 && h > 0 ? Math.min(vw / w, vh / h) : 1;

// contentTransform places the content box: the element sits at natural
// size with transform-origin 0 0, translated so it is centred and panned
// (screen px), then scaled by fit × z.
export function contentTransform({ vw, vh, w, h, z, panX = 0, panY = 0 }) {
  const k = fitScale(vw, vh, w, h) * clampZoom(z);
  return { scale: k, x: (vw - w * k) / 2 + panX, y: (vh - h * k) / 2 + panY };
}

// panAllowed is the drag-pan gate: panning exists only above fit.
export const panAllowed = (z) => clampZoom(z) > 1;

// stepZoom is one button/key step on a view { z, panX, panY }: at or below
// fit the pan clears, since there is nothing to pan across.
export const stepZoom = (view, dir) => {
  const z = dir > 0 ? zoomIn(view.z) : zoomOut(view.z);
  return z <= 1 ? { z, panX: 0, panY: 0 } : { ...view, z };
};

// wheelZoom applies a Ctrl+wheel delta centred on the pointer: the content
// point under (px, py) — viewport coordinates — stays under it. geo is
// { vw, vh, w, h }; view is { z, panX, panY }.
export function wheelZoom({ vw, vh, w, h, view, px, py, deltaY }) {
  const z2 = clampZoom(view.z * Math.exp(-deltaY * 0.002));
  if (z2 === view.z) return view;
  if (z2 <= 1) return { z: z2, panX: 0, panY: 0 };
  const fit = fitScale(vw, vh, w, h);
  const k1 = fit * view.z;
  const k2 = fit * z2;
  const x1 = (vw - w * k1) / 2 + view.panX;
  const y1 = (vh - h * k1) / 2 + view.panY;
  const cx = (px - x1) / k1;
  const cy = (py - y1) / k1;
  const x2 = px - cx * k2;
  const y2 = py - cy * k2;
  return { z: z2, panX: x2 - (vw - w * k2) / 2, panY: y2 - (vh - h * k2) / 2 };
}
