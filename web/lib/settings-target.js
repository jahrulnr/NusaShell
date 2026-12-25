// openSetting goes to a setting the search found and shows its row: it opens
// Advanced when the row is inside it, scrolls to the row, and marks it. The
// row is found by the text it shows, inside the page that owns the route.
import { navigate } from './chat.js';

const LOOK_EVERY = 50;
const LOOK_FOR = 5000; // a page may still be loading its data
const SETTLE = 400;    // what loads above the row can push it away once

let timer = null;

const ownText = (el) => [...el.childNodes].filter((n) => n.nodeType === 3).map((n) => n.data).join('').trim();

// A tab and an open list can show the same words as the row; neither is it.
function rowOf(page, text) {
  const el = [...page.querySelectorAll('*')].find((x) => ownText(x) === text && !x.closest('[role="tab"], [role="listbox"]'));
  return el && (el.closest('[data-setting-row]') || el.parentElement);
}

function mark(row) {
  document.querySelector('[data-found]')?.removeAttribute('data-found');
  // Read the layout between the two so marking the same row again restarts the tint.
  void row.offsetWidth;
  row.setAttribute('data-found', '');
  row.setAttribute('tabindex', '-1');
  row.focus({ preventScroll: true });
}

export function openSetting(href, target) {
  clearTimeout(timer);
  navigate(href);
  if (!target) return;
  const section = href.split('/')[2];
  const until = Date.now() + LOOK_FOR;
  const find = () => {
    const page = document.querySelector('[data-settings-page]');
    // The page before this one stays on screen for a moment and may show the same text.
    return page?.getAttribute('data-settings-page') === section ? { page, row: rowOf(page, target.text) } : {};
  };
  const look = () => {
    if (location.hash !== href) return;
    const { page, row } = find();
    if (row) {
      row.scrollIntoView?.({ block: 'center' });
      mark(row);
      timer = setTimeout(() => { if (location.hash === href) find().row?.scrollIntoView?.({ block: 'center' }); }, SETTLE);
      return;
    }
    if (page && target.advanced) {
      [...page.querySelectorAll('button')].find((b) => b.getAttribute('aria-expanded') === 'false' && b.textContent.trim() === 'Advanced')?.click();
    }
    if (Date.now() < until) timer = setTimeout(look, LOOK_EVERY);
  };
  timer = setTimeout(look, 0);
}
