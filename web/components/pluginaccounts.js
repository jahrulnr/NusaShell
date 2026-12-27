// The accounts step of an account-scoped plugin's setup dialog (#432): one
// page of named accounts at a time, an add/edit form per account, and a
// remove that only ever touches NusaShell — the provider inbox is the
// owner's mail server, not ours. Settings live on the account, so this
// form never touches the plugin-level config endpoint.
import { html, useEffect, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { useFreshness } from '../lib/freshness.js';
import { Button, ErrorBlock, ExternalLink, TextInput, Toggle } from './ui.js';

const arr = (x) => Array.isArray(x) ? x : [];
const accountPageSize = 25;
const accountAliasPattern = /^[a-z][a-z0-9_]{0,15}$/;

// rowValue reads one stored setting off an account's config projection.
const rowValue = (account, key) => account?.config?.find((row) => row.key === key)?.value || '';

// accountFields are the manifest's non-sensitive field definitions — the
// same rows the plugin view carries for a scoped plugin, minus the
// password, which this form handles on its own write-only field.
const accountFields = (plugin) => arr(plugin?.config).filter((row) => !row.sensitive);

// accountDraft seeds the form: stored values for an edit, manifest defaults
// for a new account. Booleans stay 'true'/'false' strings, the wire shape.
const accountDraft = (plugin, account) => {
  const draft = { alias: account?.id || '', password: '' };
  for (const row of accountFields(plugin)) {
    const stored = account ? rowValue(account, row.key) : '';
    draft[row.key] = row.type === 'boolean' ? (String(stored || row.default) === 'true' ? 'true' : 'false') : (stored || row.default || '');
  }
  return draft;
};

// presetMatch finds the provider preset an address domain selects, the same
// rule the singleton settings form applies — blocked providers refuse, known
// domains fill only fields the owner has not typed into.
const presetMatch = (plugin, draft) => {
  const setting = plugin?.presets?.setting || '';
  if (!setting) return null;
  const domain = String(draft[setting] || '').split('@')[1]?.trim().toLowerCase() || '';
  if (!domain) return null;
  return arr(plugin?.presets?.options).find((o) => arr(o.domains).map((d) => String(d).toLowerCase()).includes(domain)) || null;
};

export function PluginAccounts({ plugin, headingRef, programGate, onChanged }) {
  const pid = plugin?.id || '';
  const fields = useMemo(() => accountFields(plugin), [plugin]);
  const fieldByKey = useMemo(() => new Map(fields.map((row) => [row.key, row])), [fields]);

  const [query, setQuery] = useState('');
  const [offset, setOffset] = useState(0);
  const [pages, setPages] = useState(() => new Map());
  const [listState, setListState] = useState({ status: 'loading' });
  const [editing, setEditing] = useState(null); // 'new' or an account id
  const [draft, setDraft] = useState(null);
  const [busy, setBusy] = useState('');
  const [formError, setFormError] = useState(null);
  const [notice, setNotice] = useState('');
  const [confirmAlias, setConfirmAlias] = useState('');
  const seq = useRef(0);
  const pagesRef = useRef(pages);
  pagesRef.current = pages;
  const formRef = useRef(null);
  const alertRef = useRef(null);
  const presetFilled = useRef(new Set());

  const page = pages.get(offset) || null;
  const accounts = page?.data || [];

  // load fetches one page; the sequence guard drops answers that arrive
  // after a newer query or offset already moved on. force skips the cache —
  // a mutation reload must see what the server now holds, not the page the
  // owner clicked away from. quiet is the notice-driven re-read: no
  // skeleton, a failed read keeps the rows and shows no error.
  const load = async (off, q, force = false, quiet = false) => {
    const mine = ++seq.current;
    const cached = !force && pagesRef.current.get(off);
    if (cached && cached.q === q) {
      if (!quiet) setListState({ status: 'ready' });
      return;
    }
    if (!quiet) setListState({ status: 'loading' });
    try {
      const params = { limit: accountPageSize, offset: off };
      if (q) params.q = q;
      const result = await api.pluginAccounts(pid, params);
      if (mine !== seq.current) return;
      const data = arr(result?.data);
      setPages((prev) => {
        const next = new Map(prev);
        next.set(off, { q, data, nextOffset: result?.nextOffset ?? null });
        return next;
      });
      setListState({ status: 'ready' });
    } catch (e) {
      if (mine !== seq.current || quiet) return;
      setListState({ status: 'error', error: errorText(e) });
    }
  };

  // A plugin write — this plugin's or a bulk one — drops every cached page
  // but the one on screen and re-reads it; another plugin's notice is none
  // of this list's business. The re-read is quiet only once the list has
  // shown rows: one that supersedes a still-loading first read is visible,
  // so its failure can show instead of leaving a skeleton forever. An
  // account open for editing keeps its draft: the reload only replaces
  // the rows beneath it.
  useFreshness(['plugin'], ({ all, changes }) => {
    if (!all && !changes.some((c) => c.id === pid)) return;
    setPages((prev) => {
      const next = new Map();
      const cur = prev.get(offset);
      if (cur) next.set(offset, cur);
      return next;
    });
    void load(offset, query.trim(), true, listState.status !== 'loading');
  });

  // A new plugin or query restarts paging; the cache stays keyed by query
  // so back-navigation never refetches a page it already holds.
  useEffect(() => {
    setOffset(0);
    setEditing(null);
    setConfirmAlias('');
    setFormError(null);
    setNotice('');
    presetFilled.current = new Set();
    const timer = setTimeout(() => { void load(0, query.trim()); }, query ? 250 : 0);
    return () => clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pid, query]);

  // Page turns fetch once and keep every visited page for instant Back.
  const goOffset = (off) => {
    setOffset(off);
    setEditing(null);
    setConfirmAlias('');
    setFormError(null);
    void load(off, query.trim());
  };

  const openEditor = (account) => {
    presetFilled.current = new Set();
    setDraft(accountDraft(plugin, account));
    setEditing(account ? account.id : 'new');
    setFormError(null);
    setConfirmAlias('');
  };

  // The refusal is the form's last row; on a phone it sits below the fold.
  useEffect(() => { if (formError) alertRef.current?.scrollIntoView?.({ block: 'nearest' }); }, [formError]);
  useEffect(() => { if (editing) formRef.current?.querySelector('input')?.focus(); }, [editing]);

  const match = editing ? presetMatch(plugin, draft || {}) : null;
  // Presets fill only empty or previously preset-filled fields — an owner
  // edit is never overwritten, and a domain change releases what it filled.
  useEffect(() => {
    if (!editing || !match || match.blocked) return;
    const values = match.values || {};
    setDraft((prev) => {
      if (!prev) return prev;
      const next = { ...prev };
      const nowFilled = new Set();
      for (const [key, value] of Object.entries(values)) {
        if (key === (plugin?.presets?.setting || '')) continue;
        if (!(key in next)) continue;
        const current = prev[key];
        if (current === '' || current === 'false' && fieldByKey.get(key)?.type === 'boolean' || presetFilled.current.has(key)) {
          next[key] = value;
          nowFilled.add(key);
        }
      }
      for (const key of presetFilled.current) {
        if (!nowFilled.has(key) && !(key in values)) next[key] = fieldByKey.get(key)?.type === 'boolean' ? 'false' : '';
      }
      presetFilled.current = nowFilled;
      return next;
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editing, match?.title, match?.blocked, pid]);

  const editingAccount = editing && editing !== 'new' ? accounts.find((a) => a.id === editing) || null : null;

  // requiredWhen is server data, the same rule the singleton settings form
  // applies: a `requires` row is required while its `setting` switch is on
  // and hidden while it is off, unless the manifest itself requires it.
  const condRequired = new Set();
  const hiddenKeys = new Set();
  for (const rule of arr(plugin?.requiredWhen)) {
    const row = fieldByKey.get(rule.requires);
    if (!row) continue;
    if (draft?.[rule.setting] === 'true') condRequired.add(rule.requires);
    else if (!row.required) hiddenKeys.add(rule.requires);
  }
  const isRequired = (key) => !!fieldByKey.get(key)?.required || condRequired.has(key);

  // The server runs its connectivity check when the account becomes ready
  // or a check input changes; a password on the form always means one will.
  // For a ready account any settings edit may re-check, so the program gate
  // applies — a pending metadata edit never probes and stays allowed.
  const dirty = (() => {
    if (!draft) return false;
    if (editing === 'new') return true;
    if (!editingAccount) return false;
    for (const row of fields) {
      const current = row.type === 'boolean'
        ? (String(rowValue(editingAccount, row.key) || row.default) === 'true' ? 'true' : 'false')
        : (rowValue(editingAccount, row.key) || row.default || '');
      if (draft[row.key] !== current) return true;
    }
    return false;
  })();
  const passwordGiven = !!(draft?.password || '').trim();
  // A stored password — ready or needs_setup — means a settings edit can
  // re-check, so the program gate applies; needs_password never probes
  // without a new password.
  const willCheck = passwordGiven || (editingAccount && editingAccount.state !== 'needs_password' && dirty);
  const needsProgram = !!(programGate && willCheck);

  const aliasOK = editing !== 'new' || accountAliasPattern.test(draft?.alias || '');
  const canSubmit = !!draft && aliasOK && !busy
    && fields.every((row) => !isRequired(row.key) || String(draft[row.key] || '').trim() !== '')
    && !match?.blocked && (dirty || passwordGiven) && !needsProgram;

  const setField = (key, value) => {
    presetFilled.current.delete(key);
    setDraft((d) => ({ ...d, [key]: value }));
  };

  const submit = async (e) => {
    e?.preventDefault?.();
    if (!canSubmit) return;
    setBusy('save');
    setFormError(null);
    setNotice('');
    const set = {};
    if (editing === 'new') {
      for (const row of fields) {
        const value = String(draft[row.key] || '');
        if (value !== '') set[row.key] = value;
      }
    } else if (editingAccount) {
      for (const row of fields) {
        const value = String(draft[row.key] ?? '');
        const current = row.type === 'boolean'
          ? (String(rowValue(editingAccount, row.key) || row.default) === 'true' ? 'true' : 'false')
          : (rowValue(editingAccount, row.key) || row.default || '');
        if (value !== current) set[row.key] = value;
      }
    }
    const password = (draft.password || '').trim();
    const body = { set, ...(password ? { password } : {}) };
    const alias = editing;
    try {
      if (editing === 'new') {
        await api.addPluginAccount(pid, { id: draft.alias, ...body });
      } else {
        await api.editPluginAccount(pid, editing, body);
      }
    } catch (err) {
      // A refused check keeps the editor and every typed value; the masked
      // program output renders behind Details, like the settings form.
      setFormError({ message: errorText(err), output: err?.data?.output || '' });
      setBusy('');
      return;
    }
    setEditing(null);
    setDraft(null);
    presetFilled.current = new Set();
    setNotice(editing === 'new' ? `Account ${draft.alias} saved.` : `Account ${alias} saved.`);
    // An insert or removal shifts every offset, so no cached page survives.
    setPages(new Map());
    setBusy('');
    // The list reload never throws; the plugin refresh is a separate
    // concern — its failure must not read as a failed save.
    await load(offset, query.trim(), true);
    try {
      await onChanged?.();
    } catch (err) {
      setFormError({ message: errorText(err), output: '' });
    }
  };

  const remove = async (alias) => {
    setBusy('remove:' + alias);
    setFormError(null);
    try {
      await api.removePluginAccount(pid, alias);
    } catch (err) {
      setFormError({ message: errorText(err), output: '' });
      setBusy('');
      return;
    }
    setConfirmAlias('');
    if (editing === alias) { setEditing(null); setDraft(null); }
    setNotice(`Removed ${alias}.`);
    setPages(new Map());
    setBusy('');
    await load(offset, query.trim(), true);
    try {
      await onChanged?.();
    } catch (err) {
      setFormError({ message: errorText(err), output: '' });
    }
  };

  const fieldInput = (row) => {
    const value = draft?.[row.key] ?? '';
    if (row.type === 'boolean') {
      return html`<${Toggle} checked=${value === 'true'} disabled=${!!busy}
        onChange=${(v) => setField(row.key, v ? 'true' : 'false')} label=${row.title || row.key} />`;
    }
    const isAddress = row.key === (plugin?.presets?.setting || '');
    return html`<${TextInput} type=${isAddress ? 'email' : 'text'} autocomplete=${isAddress ? 'username' : 'off'}
      value=${value} disabled=${!!busy} required=${isRequired(row.key)}
      placeholder=${row.default || ''} onInput=${(e) => setField(row.key, e.target.value)} />`;
  };

  const editor = editing && draft ? html`<form ref=${formRef} class="mt-4 rounded-xl border border-line bg-raised/50 p-4"
    onSubmit=${submit} aria-label=${editing === 'new' ? 'Add account' : `Edit ${editing}`}>
    <div class="text-sm font-medium mb-3">${editing === 'new' ? 'Add account' : `Edit ${editing}`}</div>
    <div class="grid gap-3 sm:grid-cols-2">
      ${editing === 'new' && html`<label class="block min-w-0 sm:col-span-2">
        <span class="flex items-center gap-2 text-xs text-muted mb-1">Account name <span class="text-2xs text-warn">Required</span></span>
        <${TextInput} value=${draft.alias} disabled=${!!busy} required
          pattern="[a-z][a-z0-9_]{0,15}" placeholder="e.g. work" autocomplete="off"
          aria-label="Account name" onInput=${(e) => setField('alias', e.target.value)} />
        <span class="block text-xs text-faint mt-1">Lowercase letters, digits and underscores — how you will name this account, like “check work email”.</span>
      </label>`}
      ${fields.filter((row) => !hiddenKeys.has(row.key)).map((row) => html`<div key=${row.key} class="min-w-0 ${row.type === 'boolean' ? 'sm:col-span-2' : ''}">
        ${row.type === 'boolean'
          ? html`<div class="flex items-center gap-2 text-xs text-muted">${fieldInput(row)}<span>${row.title || row.key}</span></div>`
          : html`<label class="block min-w-0">
              <span class="flex items-center gap-2 text-xs text-muted mb-1">${row.title || row.key}${isRequired(row.key) && html` <span class="text-2xs text-warn">Required</span>`}</span>
              ${fieldInput(row)}
            </label>`}
        ${row.description && html`<span class="block text-xs text-faint mt-1">${row.description}</span>`}
      </div>`)}
      <label class="block min-w-0 sm:col-span-2">
        <span class="flex items-center gap-2 text-xs text-muted mb-1">Password <span class="text-2xs text-faint">Optional</span></span>
        <${TextInput} type="password" autocomplete="current-password" value=${draft.password} disabled=${!!busy}
          placeholder=${editingAccount && editingAccount.state !== 'needs_password' ? 'Saved — type to replace' : 'App password'}
          aria-label="Password" onInput=${(e) => setField('password', e.target.value)} />
        <span class="block text-xs text-faint mt-1">${editing === 'new'
          ? (passwordGiven ? 'NusaShell checks the sign-in against the server when you save.' : 'Leave empty to finish setup later — the account waits as “Needs password”.')
          : 'Leave empty to keep the stored one.'}</span>
      </label>
    </div>
    ${match?.blocked && html`<p class="mt-3 text-xs text-warn">${match.blocked}</p>`}
    ${match && !match.blocked && html`<p class="mt-3 text-xs text-muted">${match.title} settings filled in.${match.help && html` <${ExternalLink} href=${match.help} class="text-accent hover:underline">Get an app password</${ExternalLink}>`}</p>`}
    ${needsProgram && html`<p class="mt-3 text-xs text-faint">Download the program above before saving — the settings check needs it.</p>`}
    <div class="mt-4 flex flex-wrap items-center gap-2">
      <${Button} type="submit" kind="primary" busy=${busy === 'save'} disabled=${!canSubmit}>${busy === 'save' ? 'Saving…' : editing === 'new' ? 'Add account' : 'Save'}</${Button}>
      <${Button} kind="ghost" disabled=${!!busy} onClick=${() => { setEditing(null); setDraft(null); setFormError(null); }}>Cancel</${Button}>
    </div>
  </form>` : null;
  // The alert sits outside the form so a refused remove — which has no
  // editor open — still surfaces where the owner is looking.
  const alert = formError ? html`<div ref=${alertRef} role="alert" class="mt-3 rounded-lg border border-bad/30 bg-bad/10 p-3">
    <p class="text-xs text-bad">${formError.message}</p>
    ${formError.output && html`<details class="mt-2 text-xs"><summary class="cursor-pointer text-muted select-none">Details</summary><pre class="mt-1 text-faint whitespace-pre-wrap break-words">${formError.output}</pre></details>`}
  </div>` : null;

  return html`<div class="mt-4">
    <h3 ref=${headingRef} tabIndex=${-1} class="text-lg font-semibold outline-none">Accounts</h3>
    <p class="text-muted text-sm mt-1">Each account gets its own mail tools. Choose an account by name in chat, like “check work email”.</p>
    <div class="mt-3 flex flex-wrap items-center gap-2">
      <div class="flex-1 min-w-40"><${TextInput} type="search" aria-label="Search accounts" placeholder="Search accounts"
        value=${query} disabled=${!!busy || !!editing}
        onInput=${(e) => {
          // A new query invalidates every in-flight answer at once — the
          // debounced fetch must never land a stale page over the draft.
          seq.current++;
          setOffset(0);
          setListState({ status: 'loading' });
          setQuery(e.target.value);
        }} /></div>
      <${Button} kind="primary" disabled=${!!busy || !!editing} onClick=${() => openEditor(null)}>Add account</${Button}>
    </div>
    ${editor}
    ${alert}
    <div class="mt-3" aria-live="polite">
      ${notice && html`<p role="status" class="text-xs text-ok mb-2">${notice}</p>`}
    </div>
    <div class="mt-2">
      ${listState.status === 'loading' && html`<div class="flex flex-col gap-2">${[0, 1, 2].map((i) => html`<div key=${i} class="skeleton rounded-lg h-12"></div>`)}</div>`}
      ${listState.status === 'error' && html`<${ErrorBlock} title="Could not load accounts" message=${listState.error} onRetry=${() => void load(offset, query.trim())} />`}
      ${listState.status === 'ready' && !accounts.length && html`<div class="rounded-xl border border-dashed border-line px-4 py-6 text-center">
        <p class="text-sm text-muted">${query.trim() ? `No accounts match “${query.trim()}”.` : 'No accounts yet — add one to get started.'}</p>
      </div>`}
      ${listState.status === 'ready' && !!accounts.length && html`<div class="flex flex-col gap-2">
        ${accounts.map((account) => {
          const ready = account.state === 'ready';
          const address = rowValue(account, 'address');
          const badge = ready ? 'Ready' : account.state === 'needs_setup' ? 'Needs setup' : 'Needs password';
          return html`<div key=${account.id} class="rounded-xl border border-line bg-panel px-4 py-3">
            <div class="grid gap-2 sm:flex sm:items-start sm:gap-x-3">
              <div class="min-w-0 flex-1">
                <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
                  <span class="font-medium text-sm break-all">${account.id}</span>
                  <span class=${ready ? 'text-2xs px-1.5 py-0.5 rounded bg-ok/10 text-ok' : 'text-2xs px-1.5 py-0.5 rounded bg-warn/10 text-warn'}>${badge}</span>
                </div>
                ${address && html`<div class="text-xs text-muted break-all mt-0.5">${address}</div>`}
              </div>
              <div class="flex flex-wrap items-center gap-2 shrink-0">
                ${confirmAlias === account.id
                  ? html`<span class="text-xs text-muted">Remove ${account.id}? This removes it from NusaShell — the provider inbox is unchanged.</span>
                      <${Button} kind="danger" busy=${busy === 'remove:' + account.id} onClick=${() => remove(account.id)}>Remove</${Button}>
                      <${Button} kind="ghost" disabled=${!!busy} onClick=${() => setConfirmAlias('')}>Cancel</${Button}>`
                  : html`<${Button} disabled=${!!busy || !!editing} onClick=${() => openEditor(account)}>${ready ? 'Edit' : 'Finish setup'}</${Button}>
                        <${Button} kind="ghost" disabled=${!!busy || !!editing} onClick=${() => setConfirmAlias(account.id)}>Remove</${Button}>`}
              </div>
            </div>
          </div>`;
        })}
      </div>`}
      ${listState.status === 'ready' && (offset > 0 || page?.nextOffset != null) && html`<div class="mt-3 flex items-center gap-2">
        <${Button} disabled=${offset <= 0 || !!busy || !!editing} onClick=${() => goOffset(Math.max(0, offset - accountPageSize))}>Previous</${Button}>
        <span class="text-xs text-faint">${offset / accountPageSize + 1}</span>
        <${Button} disabled=${page?.nextOffset == null || !!busy || !!editing} onClick=${() => page?.nextOffset != null && goOffset(page.nextOffset)}>Next</${Button}>
      </div>`}
    </div>
  </div>`;
}
