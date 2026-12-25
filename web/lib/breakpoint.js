// The app's phone-shell breakpoint is md: at or past it the page is wide. A
// component picks one layout by it and mounts only that one — the other is
// never in the DOM.
import { useEffect, useState } from '/vendor/preact/htm-preact.mjs';

const WIDE = '(min-width: 768px)';

export function useWide() {
  const [wide, setWide] = useState(() => matchMedia(WIDE).matches);
  useEffect(() => {
    const mq = matchMedia(WIDE);
    if (typeof mq.addEventListener !== 'function') return;
    const on = () => setWide(mq.matches);
    mq.addEventListener('change', on);
    return () => mq.removeEventListener('change', on);
  }, []);
  return wide;
}
