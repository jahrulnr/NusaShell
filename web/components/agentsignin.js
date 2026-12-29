// The agent sign-in panel: it shows program, args, and env before any
// socket exists, approves sensitive keys by name, and only then mounts the
// terminal. Moved out of agents.js unchanged; the settings runtime and the
// install/connect flows share it.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api } from '../lib/api.js';
import { Icon } from './icons.js';
import { Button, CommandsBlock, Dialog, Spinner } from './ui.js';
import { useXterm } from './terminal.js';

// Sensitive keys need an explicit approval that names them before the
// sign-in socket may open. The set is closed; the contract names it.
export const SENSITIVE_ENV_KEYS = Object.freeze([
  'PATH', 'LD_PRELOAD', 'LD_LIBRARY_PATH', 'NODE_OPTIONS',
  'HTTP_PROXY', 'HTTPS_PROXY', 'SSL_CERT_FILE', 'SSL_CERT_DIR',
]);

const SENSITIVE_WHAT = {
  PATH: 'which program is found',
  LD_PRELOAD: 'how libraries load',
  LD_LIBRARY_PATH: 'how libraries load',
  NODE_OPTIONS: 'how Node starts',
  HTTP_PROXY: 'where traffic is sent',
  HTTPS_PROXY: 'where traffic is sent',
  SSL_CERT_FILE: 'which certificates are trusted',
  SSL_CERT_DIR: 'which certificates are trusted',
};

export const ENV_EMPTY = 'No extra environment. The terminal runs with the program and args above.';
export const ENV_MASKED_NOTE = '(hidden here; the terminal receives the real value)';
export const SENSITIVE_HEADING = 'This sign-in changes how the agent runs';
export const SENSITIVE_ASK = 'Allow these keys for this sign-in?';
export const SENSITIVE_EXACT = 'The terminal gets them exactly as stored.';
export const REFUSED = 'No terminal was opened.';
export const METHOD_GONE = 'The agent no longer offers this sign-in.';
export const TERMINAL_FAILED = 'The terminal did not start.';
export const OPENED_HINT = 'Closing this ends the sign-in. When it ends the agent stops, and its next start reads the new login.';

export function isMaskedEnvValue(value) {
  return value === '***' || (typeof value === 'string' && /^\*+$/.test(value));
}

// Keys that need approval: the closed set by name, plus any name the client
// could not read (masked key), because approval must not depend on a name
// the owner never saw.
export function sensitiveEnvKeys(env) {
  const out = [];
  for (const [key] of Object.entries(env || {})) {
    if (SENSITIVE_ENV_KEYS.includes(key) || isMaskedEnvValue(key) || key === '') out.push(key);
  }
  return out;
}

export function formatEnvLine(key, value) {
  if (isMaskedEnvValue(value)) return `${key}=*** ${ENV_MASKED_NOTE}`;
  return `${key}=${value}`;
}

export function sensitiveLine(key) {
  const what = SENSITIVE_WHAT[key] || 'how the agent runs';
  return `${key} — ${what}`;
}

export function runningLine(command) {
  const parts = Array.isArray(command) ? command.filter((p) => p != null && p !== '') : [];
  return parts.length ? `Running: ${parts.join(' ')}` : 'Running:';
}

function envEntries(env) {
  if (!env || typeof env !== 'object' || Array.isArray(env)) return [];
  return Object.entries(env);
}

// SignInPanel shows program, args, and env before any socket exists. The
// terminal opens only after that display (and any sensitive-key approval).
export function SignInPanel({ id, method, onClose, onRefresh }) {
  const cmd = Array.isArray(method.command) ? method.command : [];
  const program = cmd[0] || '';
  const args = cmd.slice(1);
  const entries = envEntries(method.env);
  const sensitive = sensitiveEnvKeys(method.env);
  const needsApproval = sensitive.length > 0;
  const [opened, setOpened] = useState(false);
  const [refused, setRefused] = useState(false);
  const [gone, setGone] = useState(false);

  const openTerminal = () => {
    setRefused(false);
    setOpened(true);
  };
  const refuse = () => {
    setRefused(true);
    setOpened(false);
  };
  const close = () => {
    // Refusing never claims the sign-in succeeded; a finished run reloads.
    if (opened) onRefresh?.();
    onClose();
  };

  if (opened) {
    return html`<${SignInTerminal} id=${id} method=${method} command=${cmd}
      onClose=${close} onGone=${() => { setOpened(false); setGone(true); }} />`;
  }

  return html`<${Dialog} open title=${'Sign in — ' + method.name} onClose=${close}
    class="w-[min(820px,calc(100vw-24px))]"
    footer=${html`
      ${needsApproval
        ? html`<${Button} kind="ghost" class="w-full sm:w-auto" onClick=${refuse}>Cancel</${Button}>
            <${Button} kind="primary" class="w-full sm:w-auto" onClick=${openTerminal}>Allow and open</${Button}>`
        : html`<${Button} kind="ghost" class="w-full sm:w-auto" onClick=${close}>Close</${Button}>
            <${Button} kind="primary" class="w-full sm:w-auto" onClick=${openTerminal}><${Icon} name="terminal" size=${13} /> Open terminal</${Button}>`}`}>
    <div class="flex flex-col gap-4 lg:flex-row lg:items-start">
      <div class="min-w-0 flex-1 flex flex-col gap-3">
        <div>
          <p class="text-xs text-muted mb-1">Program</p>
          <code class="block rounded-lg bg-raised border border-line px-2.5 py-2 font-mono text-sm break-all">${program || '—'}</code>
        </div>
        <div>
          <p class="text-xs text-muted mb-1">Args</p>
          ${args.length === 0
            ? html`<p class="text-sm text-faint">No args.</p>`
            : html`<ul class="rounded-lg bg-raised border border-line divide-y divide-line font-mono text-sm">
                ${args.map((a, i) => html`<li key=${i} class="px-2.5 py-1.5 break-all">${a}</li>`)}
              </ul>`}
        </div>
      </div>
      <div class="min-w-0 flex-1 flex flex-col gap-2">
        <div class="flex items-baseline justify-between gap-2">
          <p class="text-xs text-muted">Environment</p>
          ${entries.length > 0 && html`<p class="text-xs text-faint">${entries.length} ${entries.length === 1 ? 'key' : 'keys'}</p>`}
        </div>
        ${entries.length === 0
          ? html`<p class="text-sm text-muted">${ENV_EMPTY}</p>`
          : html`<pre class="max-h-48 overflow-auto rounded-lg bg-raised border border-line px-2.5 py-2 font-mono text-sm whitespace-pre-wrap break-all">${entries.map(([k, v]) => formatEnvLine(k, v)).join('\n')}</pre>`}
      </div>
    </div>
    ${needsApproval && html`<div class="mt-4 rounded-xl border border-warn/40 bg-warn/10 px-4 py-3">
      <p class="text-sm font-medium">${SENSITIVE_HEADING}</p>
      <ul class="mt-2 text-sm list-disc ps-4">${sensitive.map((key) => html`<li key=${key}>${sensitiveLine(key)}</li>`)}</ul>
      <p class="mt-3 text-sm">${SENSITIVE_ASK}</p>
      <p class="mt-1 text-sm text-muted">${sensitive.join(', ')}</p>
      <p class="mt-1 text-sm text-muted">${SENSITIVE_EXACT}</p>
    </div>`}
    ${refused && html`<p role="status" class="mt-3 text-sm">${REFUSED}</p>`}
    ${gone && html`<div class="mt-3">
      <p role="alert" class="text-sm">${METHOD_GONE}</p>
      <div class="mt-2"><${Button} kind="ghost" onClick=${() => { setGone(false); onRefresh?.(); }}>Read again</${Button}></div>
    </div>`}
  </${Dialog}>`;
}

// SignInTerminal is the socket session. It mounts only after the panel has
// shown argv and env and any sensitive keys were approved.
function SignInTerminal({ id, method, command, onClose, onGone }) {
  const box = useRef();
  const [gen, setGen] = useState(0);
  const { st } = useXterm(box, `/api/agents/${encodeURIComponent(id)}/sign-in`, { methodId: method.id }, gen, TERMINAL_FAILED);
  const done = st.status === 'exited';
  const failed = st.status === 'error';
  // A socket that never opened cannot be read by the browser: the host's
  // workload diagnosis arrives on the terminal list instead, so a host
  // that refuses local commands says why here rather than a generic
  // failure.
  const [block, setBlock] = useState(null);
  useEffect(() => {
    if (!failed) return;
    let live = true;
    api.terminals({}).then((res) => { if (live && res.blocked) setBlock(res.blocked); }, () => { /* the generic failure stands */ });
    return () => { live = false; };
  }, [failed, gen]);
  useEffect(() => {
    // A 400 for an unknown/non-terminal method surfaces as a failed open
    // before ready. Re-read so the panel can say the method is gone.
    if (failed && /no longer|not offered|unknown|not a terminal|400/i.test(st.message || '')) onGone?.();
  }, [failed, st.message]);
  return html`<${Dialog} open title=${'Sign in — ' + method.name} onClose=${onClose} class="w-[min(820px,calc(100vw-24px))]"
    footer=${html`
      <span class="flex-1 text-xs text-faint">${done || failed ? '' : 'Type into the terminal. Links open in a new tab.'}</span>
      ${failed && html`<${Button} kind="ghost" onClick=${() => setGen((n) => n + 1)}>Try again</${Button}>`}
      ${done && html`<${Button} kind="ghost" onClick=${() => setGen((n) => n + 1)}>Run again</${Button}>`}
      <${Button} kind=${done && st.ok ? 'primary' : 'ghost'} onClick=${onClose}>${done ? 'Done' : 'Close'}</${Button}>`}>
    <p class="mb-2 text-sm font-mono break-all">${runningLine(command)}</p>
    <p class="mb-3 text-sm text-muted">${OPENED_HINT}</p>
    ${failed && html`<div role="status" class="mb-3 rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-sm">
      ${block
        ? html`<p>${block.message}</p>
          ${block.commands?.length > 0 && html`<${CommandsBlock} commands=${block.commands} class="mt-2" />`}
          ${block.note && html`<p class="mt-2 text-xs text-muted">${block.note}</p>`}`
        : html`<p>${TERMINAL_FAILED}</p>
          ${st.message && st.message !== TERMINAL_FAILED && html`<p class="mt-1 text-muted break-words">${st.message}</p>`}`}
    </div>`}
    ${done && html`<div role="status" class=${'mb-3 rounded-lg border px-3 py-2 text-sm ' + (st.ok ? 'border-ok/40 bg-ok/10' : 'border-warn/40 bg-warn/10')}>
      ${st.ok ? OPENED_HINT : (st.message || 'The sign-in ended.')}
    </div>`}
    <div class="relative h-[min(420px,55dvh)] rounded-lg border border-line bg-bg overflow-hidden">
      ${st.status === 'connecting' && html`<div class="absolute inset-0 grid place-items-center text-muted text-sm pointer-events-none"><span class="flex items-center gap-2"><${Spinner} size=${12} /> Starting the sign-in…</span></div>`}
      <div ref=${box} class="absolute inset-0 pl-2 pt-1"></div>
    </div>
  </${Dialog}>`;
}
