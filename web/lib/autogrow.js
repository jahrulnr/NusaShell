// The textarea auto-grow rule the composer draft and the Git commit box share:
// the field is as tall as its text, up to 40% of the window, and then it
// scrolls. The caller renders a measure mirror beside the field — the same box
// and typography, rows=1, out of flow in a relative container. The mirror
// carries the text, so the field's own height is never reset mid-keystroke: a
// transient collapse clamps the scroller around the field, and nothing repins
// until the next render.
import { useEffect, useLayoutEffect } from '/vendor/preact/htm-preact.mjs';

// fitField sets the field's height to the mirror's measured content, capped
// at capPx pixels or, unset, 40% of the window height.
export function fitField(field, mirror, capPx) {
  if (!field || !mirror) return;
  if (mirror.value !== field.value) mirror.value = field.value;
  const cap = capPx ?? Math.round(window.innerHeight * 0.4);
  const next = Math.min(mirror.scrollHeight, cap) + 'px';
  if (field.style.height !== next) field.style.height = next;
}

// useAutoGrow refits the field when its text changes and when the mirror's
// width does: wrapping depends on width, so a pane resize regrows it too.
// mountKey names the field's mount — pass a new value whenever a fresh field
// renders, so its first fit and its observer attach to that field. capPx is
// fitField's optional pixel cap.
export function useAutoGrow(field, mirror, text, mountKey, capPx) {
  useLayoutEffect(() => { fitField(field.current, mirror.current, capPx); }, [text, mountKey, capPx]);
  useEffect(() => {
    const sample = mirror.current;
    if (!sample || typeof ResizeObserver === 'undefined') return undefined;
    // The mirror's width tracks the field's (same box, same typography); its
    // box height is fixed by rows=1 while scrollHeight carries the content, so
    // observing it cannot loop on the height written here. RO callbacks run
    // during layout — defer the measure to a frame so it does not update an
    // ancestor's geometry mid-notification.
    let frame = 0;
    const fit = () => fitField(field.current, sample, capPx);
    const onSample = () => {
      if (frame) return;
      frame = requestAnimationFrame(() => { frame = 0; fit(); });
    };
    const ro = new ResizeObserver(onSample);
    ro.observe(sample);
    window.addEventListener('resize', fit);
    return () => {
      ro.disconnect();
      window.removeEventListener('resize', fit);
      if (frame) cancelAnimationFrame(frame);
    };
  }, [mountKey, capPx]);
}
