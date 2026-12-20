package pagescript

import (
	"encoding/json"
	"fmt"
)

// SecretPrep is the secret-type prepare step re-expressed for the
// bridge's evaluate: where the chromedp path resolves the target once
// into an object handle and runs secretPrepJS against it, the native
// path resolves the same element inside each expression — a ref through
// __nusaRefs, or the deep active element when ref is empty. The body is
// secretPrepJS verbatim: editable/focus/maxlength validation, the focus
// proof, the selection measure, and the staged replacement (select-all,
// or an empty native-setter clear). It answers {status, cur, ss, se};
// the secret never appears — only its UTF-16 length arrives as insLen.
func SecretPrep(ref string, replace bool, insLen int) string {
	q, _ := json.Marshal(ref)
	return fmt.Sprintf(`/*secret-prep*/((replace, insLen) => {
  const el = (%s) ? ((window.__nusaRefs && window.__nusaRefs.get(%s)) || null) : (() => {
    let node = document.activeElement;
    while (node && node.shadowRoot && node.shadowRoot.activeElement) node = node.shadowRoot.activeElement;
    return node;
  })();
  if (!el || !el.isConnected) return {status: 'missing'};
  if (el.matches(':disabled') || el.getAttribute('aria-disabled') === 'true') return {status: 'disabled'};
  const tag = el.tagName;
  const ce = !!el.isContentEditable;
  const ty = (el.getAttribute('type') || '').toLowerCase();
  const nonText = ['checkbox','radio','button','submit','file','range','color','image','hidden','reset'].includes(ty);
  if (!ce && tag !== 'TEXTAREA' && (tag !== 'INPUT' || nonText)) return {status: 'noteditable'};
  if (el.readOnly || el.getAttribute('aria-readonly') === 'true') return {status: 'readonly'};
  el.scrollIntoView({block: 'center', inline: 'center', behavior: 'instant'});
  try { el.focus({preventScroll: true}); } catch (e) { el.focus(); }
  const deepActive = (root) => {
    let node = root.activeElement;
    while (node && node.shadowRoot && node.shadowRoot.activeElement) node = node.shadowRoot.activeElement;
    return node;
  };
  if (deepActive(document) !== el) return {status: 'focusmiss'};
  const cur = ce ? (el.textContent || '') : (el.value || '');
  let ss = cur.length, se = cur.length;
  if (ce) {
    const sel = window.getSelection();
    if (sel && sel.rangeCount && el.contains(sel.anchorNode)) {
      const r = sel.getRangeAt(0).cloneRange();
      const pre = document.createRange();
      pre.selectNodeContents(el);
      try { pre.setEnd(r.startContainer, r.startOffset); ss = pre.toString().length; se = ss + r.toString().length; } catch (e) {}
    }
  } else if (typeof el.selectionStart === 'number' && el.selectionStart !== null) {
    ss = el.selectionStart;
    se = el.selectionEnd;
  }
  const ml = typeof el.maxLength === 'number' ? el.maxLength : -1;
  const needed = replace ? insLen : (cur.length - (se - ss) + insLen);
  if (ml >= 0 && needed > ml) return {status: 'maxlength'};
  try { el.style.setProperty('-webkit-text-security', 'disc', 'important'); } catch (e) {}
  if (replace) {
    if (ce) {
      try {
        const r = document.createRange();
        r.selectNodeContents(el);
        const sel = window.getSelection();
        sel.removeAllRanges();
        sel.addRange(r);
      } catch (e) {}
    } else {
      let covered = false;
      try { el.select(); covered = el.selectionStart === 0 && el.selectionEnd === cur.length; } catch (e) {}
      if (!covered) { try { el.setSelectionRange(0, cur.length); covered = el.selectionStart === 0 && el.selectionEnd === cur.length; } catch (e) {} }
      if (!covered) {
        const proto = tag === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
        const d = Object.getOwnPropertyDescriptor(proto, 'value');
        try { if (d && d.set) d.set.call(el, ''); else el.value = ''; } catch (e) { el.value = ''; }
        try { el.dispatchEvent(new Event('input', {bubbles: true})); } catch (e) {}
      }
    }
  }
  return {status: 'ok', cur: cur, ss: ss, se: se};
})(%t, %d)`, q, q, replace, insLen)
}

// SecretFinish is the secret-type verify step for the bridge's evaluate:
// where the chromedp path calls secretFinishJS with the secret as an
// argument, the native expression cannot carry it — it resolves the same
// element, fires the change event a replace fill owes, and answers the
// element's actual text as {status, value}. The caller compares the
// value against the intended result in Go, so the secret stays out of
// every expression. Status is 'gone' when the element vanished.
func SecretFinish(ref string, replace bool) string {
	q, _ := json.Marshal(ref)
	return fmt.Sprintf(`/*secret-finish*/((replace) => {
  const el = (%s) ? ((window.__nusaRefs && window.__nusaRefs.get(%s)) || null) : (() => {
    let node = document.activeElement;
    while (node && node.shadowRoot && node.shadowRoot.activeElement) node = node.shadowRoot.activeElement;
    return node;
  })();
  if (!el || !el.isConnected) return {status: 'gone'};
  if (replace) { try { el.dispatchEvent(new Event('change', {bubbles: true})); } catch (e) {} }
  const ce = !!el.isContentEditable;
  const actual = ce ? (el.textContent || '') : (el.value !== undefined ? el.value : '');
  return {status: 'ok', value: actual};
})(%t)`, q, q, replace)
}
