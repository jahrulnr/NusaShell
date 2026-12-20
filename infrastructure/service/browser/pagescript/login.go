package pagescript

import (
	"encoding/json"
	"fmt"
)

// LoginDrain is the expression the native login-capture loop evaluates
// on its tick: it splices the tap's buffer and answers the payload
// strings — the same splice-and-clear the recording drain performs. An
// absent tap answers an empty array.
const LoginDrain = `(window.__nusaLogins ? window.__nusaLogins.splice(0) : [])`

// LoginLocate is the vault fill's locate step, the fillLoginJS field
// search re-expressed for the bridge's evaluate: same origin guard,
// same __nusaLoginTarget scope, same password-then-username selection.
// It stashes the two elements on window.__nusaLoginFill for the focus
// steps and answers {status, hasU, curU, curPw} — the current field
// values so the caller can apply fillLoginJS's don't-clobber rules
// without the secrets ever entering an expression.
func LoginLocate(origin string) string {
	o, _ := json.Marshal(origin)
	return fmt.Sprintf(`/*login-locate*/(() => {
  if (location.origin !== %s) return {status: 'other-origin'};
  const target = window.__nusaLoginTarget;
  const scope = target && target.isConnected ? (target.form || document) : document;
  const pw = [...scope.querySelectorAll('input[type=password]')].find(i => !i.disabled && !i.readOnly);
  if (!pw) return {status: 'no-field'};
  const form = pw.form || scope;
  const u = form.querySelector('input[type=email],input[name*=user i],input[name*=email i],input[name*=login i],input[autocomplete*=username i]')
    || [...form.querySelectorAll('input[type=text],input:not([type])')].find(i => !i.disabled && !i.readOnly);
  window.__nusaLoginFill = {u: u || null, pw: pw};
  return {status: 'ready', hasU: !!u, curU: u ? String(u.value || '') : '', curPw: String(pw.value || '')};
})()`, o)
}

// LoginFocus focuses one stashed login field — "u" or "pw" — with the
// same scrollIntoView + focus + deep-active proof the secret prep runs.
// It answers {status:'ok', focused} or {status:'gone'}.
func LoginFocus(which string) string {
	w, _ := json.Marshal(which)
	return fmt.Sprintf(`/*login-focus*/(() => {
  const el = (window.__nusaLoginFill || {})[%s];
  if (!el || !el.isConnected) return {status: 'gone'};
  el.scrollIntoView({block: 'center', inline: 'center', behavior: 'instant'});
  try { el.focus({preventScroll: true}); } catch (e) { el.focus(); }
  const deepActive = (root) => {
    let node = root.activeElement;
    while (node && node.shadowRoot && node.shadowRoot.activeElement) node = node.shadowRoot.activeElement;
    return node;
  };
  return {status: 'ok', focused: deepActive(document) === el};
})()`, w)
}

// LoginCommit fires the change event fillLoginJS's put() dispatches
// after a value lands — insert_text produces the input event itself;
// change rides this step so framework listeners see the same contract.
func LoginCommit(which string) string {
	w, _ := json.Marshal(which)
	return fmt.Sprintf(`/*login-commit*/(() => {
  const el = (window.__nusaLoginFill || {})[%s];
  if (el && el.isConnected) { try { el.dispatchEvent(new Event('change', {bubbles: true})); } catch (e) {} }
  return true;
})()`, w)
}
