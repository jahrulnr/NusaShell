// Settings → Hooks (ADR-0023): the owner's hooks.json, grouped by the event
// that runs each hook, with the last run of every hook since the server
// started. The form edits one hook at a time — adding, rewriting, or deleting
// it — and writes the whole text back under the revision it read. Edit file is
// the raw text, for a file the form cannot parse and for anything the form
// does not show.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText, ApiError } from '../lib/api.js';
import { askConfirm, toast } from '../lib/store.js';
import {
  HOOK_EVENTS, HOOK_USES_MATCHER, HOOK_TIMEOUT_DEFAULT, HOOK_TIMEOUT_MAX, EMPTY_HOOKS_TEXT,
  parseHooksDoc, hookEntries, addHook, updateHook, deleteHook, setHooksDisabled,
} from '../lib/hooks.js';
import { Icon } from './icons.js';
import { Button, Card, Dialog, ErrorBlock, ExternalLink, Field, PageHeader, Row, Select, TextArea, TextInput, Toggle } from './ui.js';
import { NumberField } from './fields.js';
import { HookText, HookIgnoredList } from './hookrow.js';

const EVENT_OPTIONS = HOOK_EVENTS.map((e) => ({ value: e.id, text: e.id }));

const arr = (x) => (Array.isArray(x) ? x : []);

function problemText(problem, fallback = '') {
  if (!problem) return fallback;
  const message = problem.message || fallback;
  if (!problem.line) return message;
  return `${message} (line ${problem.line}${problem.column ? `, column ${problem.column}` : ''})`;
}

// problemOf reads the problem a 400 hooks_invalid answer carries beside
// detail, or the one the last read reported.
function problemOf(err, fallback) {
  const p = err instanceof ApiError && err.data?.problem ? err.data.problem : null;
  return problemText(p, errorText(err) || fallback);
}

// HookDialog edits one hook: the event it runs on, the matcher of the tool
// events, the command, and the timeout in seconds.
function HookDialog({ open, entry, onClose, onSave, busy, err }) {
  const editing = !!entry;
  const [event, setEvent] = useState(entry?.event || 'PreToolUse');
  const [matcher, setMatcher] = useState(entry?.matcher || '');
  const [command, setCommand] = useState(entry?.command || '');
  const [timeout, setTimeoutValue] = useState(entry?.timeout || HOOK_TIMEOUT_DEFAULT);
  useEffect(() => {
    if (!open) return;
    setEvent(entry?.event || 'PreToolUse');
    setMatcher(entry?.matcher || '');
    setCommand(entry?.command || '');
    setTimeoutValue(entry?.timeout || HOOK_TIMEOUT_DEFAULT);
  }, [open, entry]);
  const usesMatcher = HOOK_USES_MATCHER[event];
  const submit = (e) => {
    if (e) e.preventDefault();
    onSave({ event, matcher: usesMatcher ? matcher : '', command, timeout });
  };
  return html`<${Dialog} open=${open} onClose=${() => !busy && onClose()} title=${editing ? 'Edit hook' : 'Add hook'}
    footer=${html`
      <${Button} kind="ghost" disabled=${!!busy} onClick=${onClose}>Cancel</${Button}>
      <${Button} kind="primary" busy=${busy} disabled=${!!busy || !command.trim()} onClick=${submit}>${editing ? 'Save' : 'Add hook'}</${Button}>`}>
    <form noValidate class="flex flex-col gap-4" onSubmit=${submit}>
      ${err && html`<${ErrorBlock} title="Could not save" message=${err} />`}
      <${Field} label="Event">
        <${Select} value=${event} options=${EVENT_OPTIONS} disabled=${editing} onChange=${(v) => { setEvent(v); if (!HOOK_USES_MATCHER[v]) setMatcher(''); }} />
      </${Field}>
      ${usesMatcher && html`<${Field} label="Matcher" hint="A pattern for the whole tool name, such as exec or mcp__github__.*. Empty means every tool.">
        <${TextInput} value=${matcher} onInput=${(e) => setMatcher(e.target.value)} placeholder="exec" />
      </${Field}>`}
      <${Field} label="Command">
        <${TextArea} value=${command} rows=${3} onInput=${(e) => setCommand(e.target.value)} placeholder="~/.nusashell/hooks/guard.sh" />
      </${Field}>
      <${Field} label="Timeout (seconds)" hint=${`Default ${HOOK_TIMEOUT_DEFAULT}, at most ${HOOK_TIMEOUT_MAX}. Past it the command's whole process tree ends.`}>
        <${NumberField} label="Timeout (seconds)" min=${1} max=${HOOK_TIMEOUT_MAX} value=${timeout} onChange=${setTimeoutValue} />
      </${Field}>
      <p class="text-xs text-faint">It runs as the user NusaShell runs as, with no sandbox.</p>
    </form>
  </${Dialog}>`;
}

// FileDialog edits the file's whole text. A save the server refuses keeps
// the text and shows the problem, so the owner can fix the one line.
function FileDialog({ open, text, onClose, onSave, busy, err, problem }) {
  const [value, setValue] = useState(text || '');
  useEffect(() => { if (open) setValue(text || ''); }, [open, text]);
  return html`<${Dialog} open=${open} onClose=${() => !busy && onClose()} title="Edit file" size="wide"
    footer=${html`
      <${Button} kind="ghost" disabled=${!!busy} onClick=${onClose}>Cancel</${Button}>
      <${Button} kind="primary" busy=${busy} disabled=${!!busy} onClick=${() => onSave(value)}>Save</${Button}>`}>
    <div class="flex flex-col gap-3">
      ${err && html`<${ErrorBlock} title="Could not save" message=${err} />`}
      ${problem && !err && html`<p class="text-sm text-bad" role="alert">${problem}</p>`}
      <${TextArea} value=${value} rows=${18} spellcheck="false" class="font-mono text-xs" onInput=${(e) => setValue(e.target.value)} aria-label="Hooks file" />
    </div>
  </${Dialog}>`;
}

export function Hooks() {
  const [st, setSt] = useState(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState('');
  const [conflict, setConflict] = useState(false);
  const [dialog, setDialog] = useState(null); // { kind: 'add' } | { kind: 'edit', entry } | { kind: 'file' }
  const [dialogErr, setDialogErr] = useState('');

  const load = async () => {
    setLoading(true);
    setError('');
    setConflict(false);
    try {
      const next = await api.lifecycleHooks();
      setSt(next);
    } catch (e) {
      setError(errorText(e));
    }
    setLoading(false);
  };
  useEffect(() => { void load(); }, []);

  // save writes the whole text under the revision this page read. A stale
  // revision answers 409 and stops the edit until the file is read again; an
  // invalid file answers 400 with the problem, and the text stays on screen.
  const save = async (text, { onInvalid } = {}) => {
    setBusy('save');
    setDialogErr('');
    setConflict(false);
    try {
      const next = await api.saveLifecycleHooks(text, st?.revision ?? '');
      setSt(next);
      setDialog(null);
      return true;
    } catch (e) {
      if (e instanceof ApiError && e.code === 'hooks_changed') {
        // The dialog keeps what the owner typed; the page behind it offers
        // the reload.
        setConflict(true);
        setDialogErr('The file changed since you opened it. Copy what you need, close this, and select Reload.');
      } else if (e instanceof ApiError && (e.code === 'hooks_invalid' || e.status === 400)) {
        const msg = problemOf(e, 'The hooks file cannot run.');
        if (onInvalid) onInvalid(msg);
        else setDialogErr(msg);
      } else {
        if (onInvalid) onInvalid(errorText(e));
        else setDialogErr(errorText(e));
      }
      return false;
    } finally {
      setBusy('');
      setLoading(false);
    }
  };

  const header = html`<${PageHeader} title="Hooks" desc="Commands NusaShell runs at fixed points of a thread's turn."
    action=${html`
      <${Button} kind="ghost" disabled=${!!busy || !st} onClick=${() => { setDialogErr(''); setDialog({ kind: 'file' }); }}>Edit file</${Button}>
      <${Button} kind="primary" disabled=${!!busy || !st || !!st.problem} onClick=${() => { setDialogErr(''); setDialog({ kind: 'add' }); }}>Add hook</${Button}>`} />`;

  if (loading && !st) {
    return html`<div>${header}
      <section class="rounded-xl border border-line bg-panel px-4 py-3.5" aria-busy="true">
        <div class="skeleton h-5 w-44 rounded"></div>
        <div class="skeleton h-3.5 w-64 rounded mt-2"></div>
      </section></div>`;
  }
  if (error && !st) {
    return html`<div>${header}<${ErrorBlock} title="Could not load hooks" message=${error} onRetry=${load} /></div>`;
  }

  const problem = st?.problem ? problemText(st.problem, 'The hooks file cannot run.') : '';
  const entries = st?.hooks || [];
  // The plugins whose hooks run now, as the server's status lists them —
  // read once with the page, never polled.
  const pluginHooks = arr(st?.plugins);
  const doc = parseHooksDoc(st?.text || '');
  const refs = doc.doc ? hookEntries(doc.doc) : [];
  const disabled = !!st?.disabled;

  const toggleDisabled = async (next) => {
    const out = setHooksDisabled(st?.text || '', next);
    if (out.error) { toast(out.error, 'error'); return; }
    await save(out.text);
  };
  const removeHook = async (idx) => {
    const ref = refs[idx]?.ref;
    if (!ref) return;
    const yes = await askConfirm({
      title: 'Delete this hook?',
      body: 'This removes it from hooks.json. A script it runs stays on disk.',
      confirm: 'Delete',
      danger: true,
    });
    if (!yes) return;
    const out = deleteHook(st?.text || '', ref);
    if (out.error) { toast(out.error, 'error'); return; }
    await save(out.text);
  };
  const submitHook = async (fields) => {
    const editing = dialog?.kind === 'edit' ? refs[dialog.index]?.ref : null;
    const out = editing ? updateHook(st?.text || '', editing, fields) : addHook(st?.text || EMPTY_HOOKS_TEXT, fields);
    if (out.error) { setDialogErr(out.error); return; }
    const ok = await save(out.text);
    if (!ok) return;
    toast(dialog?.kind === 'edit' ? 'Hook saved' : 'Hook added', 'success');
  };

  const groups = HOOK_EVENTS.map((ev) => ({
    ...ev,
    rows: entries.map((h, i) => ({ ...h, i })).filter((h) => h.event === ev.id),
  })).filter((g) => g.rows.length > 0);

  return html`<div>
    ${header}
    <div class="flex flex-col gap-4">
      ${conflict && html`<div class="rounded-xl border border-warn/40 bg-warn/10 px-4 py-3 text-sm flex flex-col sm:flex-row sm:items-center gap-2" role="alert">
        <span class="flex-1">The file changed since you opened it.</span>
        <${Button} onClick=${load}>Reload</${Button}>
      </div>`}
      ${problem && html`<div class="rounded-xl border border-bad/30 bg-bad/10 px-4 py-3 text-sm flex flex-col gap-2" role="alert">
        <div class="flex items-start gap-2.5">
          <${Icon} name="alert" class="text-bad mt-0.5" />
          <div class="flex-1 min-w-0">
            <div class="font-medium">The hooks file cannot run</div>
            <p class="text-muted mt-1 break-words">${problem}</p>
            <p class="text-muted mt-1">No hooks run until this is fixed.</p>
          </div>
        </div>
        <div class="flex justify-end">
          <${Button} onClick=${() => { setDialogErr(''); setDialog({ kind: 'file' }); }}>Edit file</${Button}>
        </div>
      </div>`}

      ${!problem && html`<${Card}>
        <${Row} title="Run hooks" desc="Turns every hook off without deleting any of them." inline=${true}>
          <${Toggle} checked=${!disabled} disabled=${!!busy || !st} onChange=${(on) => toggleDisabled(!on)} label="Run hooks" />
        </${Row}>
      </${Card}>
      <p class="text-xs text-faint">In a thread that runs an agent, a tool the agent uses without asking first cannot be blocked. <${ExternalLink} href="https://github.com/jahrulnr/NusaShell/blob/master/docs/tutorials/hooks.md#threads-that-run-an-agent" class="text-accent hover:underline">What hooks can do there</${ExternalLink}></p>`}

      ${!problem && entries.length === 0 && html`<section class="rounded-xl border border-line bg-panel px-5 py-8 text-center">
        <div class="text-sm text-muted max-w-md mx-auto">No hooks yet. A hook can block a tool call, add context, or keep a turn going.</div>
        <div class="mt-4 flex flex-wrap items-center justify-center gap-2">
          <${Button} kind="primary" onClick=${() => { setDialogErr(''); setDialog({ kind: 'add' }); }}>Add hook</${Button}>
          <${ExternalLink} href="https://github.com/jahrulnr/NusaShell/blob/master/docs/tutorials/hooks.md" class="text-sm text-accent hover:underline">Read the hooks tutorial</${ExternalLink}>
        </div>
      </section>`}

      ${groups.map((g) => html`<section key=${g.id} aria-label=${g.id}>
        <div class="flex items-baseline gap-2 mb-2">
          <h2 class="text-sm font-semibold font-mono">${g.id}</h2>
          <span class="text-xs text-faint">${g.desc}</span>
        </div>
        <${Card}>
          ${g.rows.map((h) => html`<div key=${h.i} data-hook-row class="flex flex-col sm:flex-row sm:items-start gap-2 px-4 py-3">
            <${HookText} hook=${h} />
            <div class="flex items-center gap-1 shrink-0">
              <${Button} kind="ghost" disabled=${!!busy} aria-label=${'Edit ' + h.command} onClick=${() => { setDialogErr(''); setDialog({ kind: 'edit', index: h.i }); }}>Edit</${Button}>
              <${Button} kind="ghost" disabled=${!!busy} aria-label=${'Delete ' + h.command} onClick=${() => removeHook(h.i)}>Delete</${Button}>
            </div>
          </div>`)}
        </${Card}>
      </section>`)}

      ${pluginHooks.length > 0 && html`<section aria-label="From plugins">
        <h2 class="text-sm font-semibold mb-1">From plugins</h2>
        <p class="text-xs text-faint mb-3">You allowed these in <a class="text-accent hover:underline" href="#/settings/plugins">Settings → Plugins</a>.</p>
        <div class="flex flex-col gap-3">
          ${pluginHooks.map((pl) => html`<div key=${pl.id}>
            <div class="text-xs text-muted mb-1.5">${pl.name}</div>
            <${Card}>
              ${arr(pl.hooks).map((h, i) => html`<div key=${i} data-hook-row class="px-4 py-3">
                <${HookText} hook=${h} event=${h.event} />
              </div>`)}
            </${Card}>
          </div>`)}
        </div>
      </section>`}

      ${st?.ignored?.length > 0 && html`<section>
        <h2 class="text-sm font-semibold mb-2">Not used</h2>
        <${HookIgnoredList} items=${st.ignored} />
      </section>`}
    </div>

    ${dialog?.kind === 'add' && html`<${HookDialog} open=${true} entry=${null} busy=${busy === 'save'} err=${dialogErr}
      onClose=${() => setDialog(null)} onSave=${submitHook} />`}
    ${dialog?.kind === 'edit' && html`<${HookDialog} open=${true} entry=${entries[dialog.index]} busy=${busy === 'save'} err=${dialogErr}
      onClose=${() => setDialog(null)} onSave=${submitHook} />`}
    ${dialog?.kind === 'file' && html`<${FileDialog} open=${true} text=${st?.text ?? ''} busy=${busy === 'save'} err=${dialogErr} problem=${problem}
      onClose=${() => setDialog(null)}
      onSave=${(text) => save(text, { onInvalid: (msg) => setDialogErr(msg) })} />`}
  </div>`;
}
