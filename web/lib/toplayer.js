// Which element a floating surface must live inside so the top layer keeps
// it reachable: a dialog wins, then the nearest open popover, then the
// document. A select list or a tooltip appended to the body would sit under
// a modal or a [popover] panel and be unreachable.
export function topLayerHost(el) {
  const dialog = el.closest?.('dialog');
  if (dialog) return dialog;
  let n = el.parentElement;
  while (n) {
    if (n.getAttribute?.('popover') != null) return n;
    n = n.parentElement;
  }
  return document.body;
}
