// EnhanceButton rewrites one instruction field's draft with the utility
// model. The request outlives the component through lib/generate.js: an
// untouched draft takes the rewrite at once, an edit made meanwhile wins
// and the rewrite waits behind "Use it", and Undo restores the exact text
// the rewrite replaced. Nothing here saves — the form's own Save does.
import { html, useEffect, useLayoutEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api } from '../lib/api.js';
import { generateKey, pendingGenerate, startGenerate, subscribeGenerate, takeSettled } from '../lib/generate.js';
import { Icon } from './icons.js';
import { Spinner } from './ui.js';

// localSeq gives a record that does not exist yet its own key per mount,
// so a cancelled "new" form never receives an older form's result.
let localSeq = 0;

const actionCls = 'inline-flex items-center gap-1 h-7 max-sm:h-9 px-2 rounded-md text-[11.5px] text-muted hover:bg-hover hover:text-fg disabled:opacity-40 disabled:hover:bg-transparent transition-colors';

export function EnhanceButton({ kind, id, name, value, onChange, field, disabled, projectId }) {
  const [localId] = useState(() => 'local-' + ++localSeq);
  const key = generateKey('enhance', kind, id || localId);
  const keyRef = useRef(key);
  keyRef.current = key;
  const rootEl = useRef(null);
  const valueRef = useRef(value);
  const changeRef = useRef(onChange);
  valueRef.current = value;
  changeRef.current = onChange;
  const [, setTick] = useState(0);
  const [undo, setUndo] = useState(null);
  // same is the draft the no-change line is about: it shows only while the
  // field still holds that text, so an edit afterwards clears it.
  const [same, setSame] = useState(null);
  const [ready, setReady] = useState(null);
  const [error, setError] = useState(null);
  // growPending marks that the next rendered value came from a rewrite;
  // the layout effect below measures the field once that value is in the
  // DOM — measuring here would read the old text's height.
  const growPending = useRef(false);

  // grow lets the field show the rewrite it just took, up to 40% of the
  // window — once per apply, never shrinking. The persona editor grows its
  // own box, so it passes no field.
  const grow = () => {
    const el = field?.current;
    if (!el) return;
    const cap = Math.round((window.innerHeight || 0) * 0.4);
    el.style.height = Math.max(el.offsetHeight || 0, Math.min((el.scrollHeight || 0) + 2, cap)) + 'px';
  };

  useLayoutEffect(() => {
    if (!growPending.current) return;
    growPending.current = false;
    grow();
  }, [value]);

  const apply = (text, source) => {
    growPending.current = true;
    changeRef.current(text);
    setUndo(source);
    setSame(null);
    setReady(null);
    setError(null);
  };

  const take = () => {
    const job = takeSettled(keyRef.current);
    if (!job) return;
    if (job.status === 'failed') {
      setError({ text: job.error || 'The request failed.', code: job.code || '' });
      setSame(null);
      setReady(null);
      return;
    }
    const cur = valueRef.current;
    const text = job.text ?? '';
    if (cur === job.source && text !== cur) {
      apply(text, job.source);
    } else if (text === cur) {
      setSame(text);
      setReady(null);
      setError(null);
    } else {
      setReady(text);
      setSame(null);
      setError(null);
    }
  };

  // A job that settled while this field was away — or while the form was
  // closed — is taken on mount; the live subscription takes the rest.
  useEffect(() => { take(); }, [key]);
  useEffect(() => subscribeGenerate(() => {
    // A root that left the document is gone for good — it must not
    // consume the result the next live field is owed.
    if (!rootEl.current?.isConnected) return;
    setTick((t) => t + 1);
    take();
  }), []);

  const run = () => {
    setError(null);
    setSame(null);
    setReady(null);
    setUndo(null);
    const text = valueRef.current;
    const body = { kind, text };
    if (name) body.name = name;
    if (projectId) body.projectId = projectId;
    startGenerate(keyRef.current, async () => (await api.enhance(body))?.text || '', { source: text });
    setTick((t) => t + 1);
  };

  const waiting = pendingGenerate(key);
  const empty = !(value || '').trim();
  const busy = waiting || !!disabled || empty;

  return html`<div ref=${rootEl} class="flex flex-col gap-1">
    <div class="flex flex-wrap items-center gap-1 -ml-2">
      <button type="button" disabled=${busy} onClick=${run} class=${actionCls}>
        ${waiting ? html`<${Spinner} size=${11} />Enhancing…` : html`<${Icon} name="spark" size=${12} />Enhance`}
      </button>
      ${undo !== null && !waiting && html`<button type="button" class=${actionCls}
        onClick=${() => { const text = undo; growPending.current = true; setUndo(null); changeRef.current(text); }}>Undo</button>`}
      ${waiting && html`<span class="sr-only" role="status">Enhancing…</span>`}
    </div>
    ${same !== null && same === value && html`<p class="text-xs text-faint" role="status">No changes. The text already reads well.</p>`}
    ${ready !== null && html`<div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted" role="status"><span>The enhanced text is ready, but this field changed in the meantime.</span>
      <button type="button" class="text-accent hover:underline" onClick=${() => {
        const text = ready;
        const was = valueRef.current;
        growPending.current = true;
        setReady(null);
        changeRef.current(text);
        setUndo(was);
        setSame(null);
        setError(null);
      }}>Use it</button>
      <button type="button" class="text-muted hover:text-fg hover:underline" onClick=${() => setReady(null)}>Dismiss</button></div>`}
    ${error && html`<p class="text-xs text-bad break-words" role="alert">${error.code === 'utility_unassigned'
      ? html`Enhance needs a utility model — <a href="#/settings/models" target="_blank" rel="noopener" class="text-accent hover:underline">assign one in Models</a>`
      : html`${error.text} <button type="button" class="text-accent hover:underline" onClick=${run}>Try again</button>`}</p>`}
  </div>`;
}
