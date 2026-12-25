// Login screen: shown when the server requires a login and this browser
// has no live session. The password goes to /api/auth/login once; the
// session lives in an HttpOnly cookie.
import { html, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { Button, ErrorBlock, Field, TextInput } from './ui.js';
import { LogoWave } from './wave.js';

export function LoginView({ onLoggedIn }) {
  const [pw, setPw] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const submit = async (e) => {
    e.preventDefault();
    if (!pw || busy) return;
    setBusy(true); setErr('');
    try {
      const r = await api.login(pw);
      onLoggedIn(r.csrfToken);
    } catch (e2) {
      setErr(errorText(e2));
      setBusy(false);
    }
  };
  return html`<div class="h-full flex items-center justify-center px-4">
    <form noValidate onSubmit=${submit} class="w-full max-w-sm flex flex-col gap-4 rounded-2xl border border-line bg-panel px-6 pt-4 pb-6">
      <${LogoWave} state=${busy ? 'asking' : err ? 'failed' : 'chosen'} />
      <div class="text-center">
        <h1 class="text-xl font-semibold tracking-tight">Log in to NusaShell</h1>
        <p class="text-muted text-sm mt-0.5">Enter the owner password for this server.</p>
      </div>
      ${err && html`<${ErrorBlock} title="Could not log in" message=${err} />`}
      <${Field} label="Password">
        <${TextInput} type="password" autocomplete="current-password" autofocus value=${pw} onInput=${(e) => setPw(e.target.value)}
          class="h-9 px-3" />
      </${Field}>
      <${Button} kind="primary" type="submit" busy=${busy} disabled=${!pw}>Log in</${Button}>
      <p class="text-faint text-xs text-center">Forgot it? Run <code class="font-mono">nusashell password</code> on the server.</p>
    </form>
  </div>`;
}
