// Settings → SSH machines: the machines a thread can run on over SSH.
// The list names each machine with the state of the last check made on
// this page visit as a badge — nothing dials on load; Check is the
// owner's call. Add and edit happen in a Dialog, and a new machine's
// first check runs the moment the form closes. Trust accepts only the
// fingerprint the check just showed, and a changed key never gets one.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { useStore, askConfirm, toast } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { loadSSHTargets } from '../lib/chat.js';
import { searchMatches } from '../lib/search.js';
import { Icon } from './icons.js';
import { cx, Button, Dialog, Disclosure, EmptyState, ErrorBlock, Field, PageHeader, Select, Spinner, TextArea, TextInput } from './ui.js';
import { WindowedList } from './windowed-list.js';

// CHECK_LABEL is the badge's one word per state; CHECK_TONE its color.
const CHECK_LABEL = {
  ready: 'Ready', unknown_host: 'Unknown host', changed_host: 'Changed host',
  auth_failed: 'Sign-in failed', unreachable: 'Unreachable', unsupported: 'Not supported',
};
const CHECK_TONE = {
  ready: 'text-ok', unknown_host: 'text-warn', changed_host: 'text-bad',
  auth_failed: 'text-bad', unreachable: 'text-warn', unsupported: 'text-muted',
};

// SIGN_IN is how NusaShell signs in to a machine, one way each.
const SIGN_IN = [
  { value: 'local', text: 'This computer\u2019s keys' },
  { value: 'private_key', text: 'Private key' },
  { value: 'password', text: 'Password' },
];

const userAt = (t) => `${t.username}@${t.host}${t.port && t.port !== 22 ? ':' + t.port : ''}`;

// CheckResult is the block a finished check leaves in its row: the ready
// system string, the unknown host's key to verify and trust, or the
// failure's own words with a way to try again.
function CheckResult({ t, entry, onCheck, onTrust }) {
  if (entry?.phase === 'checking') {
    return html`<div class="flex items-center gap-2 text-xs text-muted"><${Spinner} size=${12} /> Connecting…</div>`;
  }
  if (entry?.phase === 'error') {
    return html`<div class="flex items-center gap-2 text-xs">
      <span class="flex-1 min-w-0 text-bad break-words">${entry.message}</span>
      <button type="button" class="shrink-0 text-accent hover:underline" onClick=${() => onCheck(t)}>Check again</button>
    </div>`;
  }
  const c = entry?.check;
  if (!c) return null;
  if (c.state === 'ready') {
    if (!c.system) return null;
    return html`<div class="text-xs text-ok truncate" title=${[c.system, c.home].filter(Boolean).join(' · ')}>${c.system}</div>`;
  }
  if (c.state === 'unknown_host') {
    return html`<div class="rounded-lg border border-warn/40 bg-warn/5 px-3 py-2.5 flex flex-col gap-2">
      <div class="text-xs text-fg">First connection. Check that this is the machine's key:</div>
      <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-xs">
        <span class="text-muted">${c.hostKey?.type || 'key'}</span>
        <code class="font-mono text-2xs sm:text-xs break-all select-all">${c.hostKey?.fingerprint || ''}</code>
      </div>
      <div class="flex justify-end">
        <${Button} kind="primary" onClick=${() => onTrust(t, c.hostKey?.fingerprint)}>Trust this key</${Button}>
      </div>
    </div>`;
  }
  const retry = c.state !== 'changed_host';
  return html`<div class="flex items-start gap-2 text-xs">
    <span class=${cx('shrink-0 font-medium', CHECK_TONE[c.state] || 'text-muted')}>${CHECK_LABEL[c.state] || c.state}</span>
    ${c.message && html`<span class="flex-1 min-w-0 text-muted break-words">${c.message}</span>`}
    ${retry && html`<button type="button" class="shrink-0 text-accent hover:underline" onClick=${() => onCheck(t)}>Check again</button>`}
  </div>`;
}

// MachineRow is one saved machine: its name and address, the last check's
// badge, and the Check/Edit/Remove actions. The check block keeps its own
// space so a Trust answer grows the row without moving the list.
function MachineRow({ t, entry, onCheck, onEdit, onRemove, onTrust }) {
  const c = entry?.phase === 'done' ? entry.check : null;
  return html`<div class="rounded-xl border border-line bg-panel px-3.5 py-3 flex flex-col gap-2">
    <div class="flex flex-wrap items-start gap-x-3 gap-y-2 min-w-0">
      <span class="shrink-0 size-9 inline-flex items-center justify-center rounded-lg bg-[color-mix(in_srgb,var(--accent)_14%,transparent)] text-accent">
        <${Icon} name="server" size=${18} />
      </span>
      <span class="flex-1 min-w-0 basis-40">
        <span class="flex items-center gap-2 min-w-0">
          <span class="font-medium truncate">${t.name}</span>
          ${c && html`<span class=${cx('shrink-0 rounded px-1.5 border border-line text-2xs leading-4', CHECK_TONE[c.state] || 'text-muted')}
            title=${c.state === 'ready' ? (c.system || '') : (c.message || '')}>${CHECK_LABEL[c.state] || c.state}</span>`}
        </span>
        <span class="block text-xs text-muted sm:truncate font-mono mt-0.5 max-sm:whitespace-normal max-sm:break-all">${userAt(t)} · ${t.workspace || '~'}</span>
      </span>
      <span class="flex items-center gap-0.5 shrink-0 max-sm:order-3 max-sm:basis-full max-sm:ps-12" data-act>
        <button type="button" onClick=${() => onCheck(t)} class="h-7 px-2 rounded-md text-xs text-muted hover:bg-hover hover:text-fg">Check</button>
        <button type="button" onClick=${() => onEdit(t)} class="h-7 px-2 rounded-md text-xs text-muted hover:bg-hover hover:text-fg">Edit</button>
        <button type="button" onClick=${() => onRemove(t)} class="h-7 px-2 rounded-md text-xs text-muted hover:bg-hover hover:text-bad">Remove</button>
      </span>
    </div>
    <${CheckResult} t=${t} entry=${entry} onCheck=${onCheck} onTrust=${onTrust} />
  </div>`;
}

// MachineDialog is the add/edit form. On edit the address fields are
// read-only — a machine's host, port, and user are fixed at creation, so
// another address means another machine. `base` is the record the save is
// versioned against: a 409 refreshes it while every typed field stays.
function MachineDialog({ dialog, freshOf, onClose, onSaved, onRefresh }) {
  const isNew = dialog.mode === 'add';
  const base = dialog.target || null;
  const [f, setF] = useState(() => ({
    name: base?.name || '', host: base?.host || '', port: base?.port ? String(base.port) : '22',
    username: base?.username || '', identityFile: base?.identityFile || '',
    // The secrets are write-only: the server never sends one back.
    auth: base?.auth || 'local', password: '', privateKey: '', passphrase: '',
    knownHostsFile: base?.knownHostsFile || '', workspace: base?.workspace || '',
  }));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const set = (patch) => setF((x) => ({ ...x, ...patch }));
  const port = f.port.trim() === '' ? 22 : Number(f.port);
  const portOk = Number.isInteger(port) && port > 0 && port <= 65535;
  // kept says the server already holds this method's secret, so an empty
  // field keeps it.
  const kept = !!base && (base.auth || 'local') === f.auth;
  const secretOk = f.auth === 'local' || kept || (f.auth === 'password' ? !!f.password : !!f.privateKey.trim());
  const ready = f.name.trim() && f.host.trim() && f.username.trim() && portOk && secretOk;

  const save = async (e) => {
    e?.preventDefault();
    if (busy || !ready) {
      if (!ready) setError(secretOk ? 'Give the machine a name, host, port, and user.' : 'Enter what it signs in with.');
      return;
    }
    setBusy(true);
    setError('');
    const body = {
      name: f.name.trim(), host: f.host.trim(), port, username: f.username.trim(),
      auth: f.auth, identityFile: f.auth === 'local' ? f.identityFile.trim() : '',
      knownHostsFile: f.knownHostsFile.trim(), workspace: f.workspace.trim(),
      ...(f.auth === 'password' ? { password: f.password } : {}),
      ...(f.auth === 'private_key' ? { privateKey: f.privateKey, passphrase: f.passphrase } : {}),
      ...(base ? { updatedAt: base.updatedAt } : {}),
    };
    try {
      if (isNew) {
        const created = await api.createSSHTarget(body);
        onClose();
        onSaved(created);
      } else {
        await api.saveSSHTarget(base.id, body);
        await loadSSHTargets();
        onClose();
      }
    } catch (err) {
      if (err.status === 409 && base) {
        // The machine changed elsewhere: re-read the list, keep every
        // typed field, take the fresh version as the save's base, and let
        // the next save land — the Contacts reload pattern in a dialog.
        await loadSSHTargets({ quiet: true });
        const fresh = freshOf(base.id);
        if (fresh) onRefresh(fresh);
        setError('This machine changed elsewhere. Your edits are kept — save again to overwrite it.');
      } else {
        setError(errorText(err));
      }
    }
    setBusy(false);
  };

  return html`<${Dialog} open onClose=${() => !busy && onClose()} title=${isNew ? 'Add machine' : `Edit ${base?.name || 'machine'}`}
    footer=${html`
      <${Button} onClick=${onClose} disabled=${busy}>Cancel</${Button}>
      <${Button} kind="primary" type="submit" form="ssh-machine-form" busy=${busy} disabled=${!ready}>${isNew ? 'Add machine' : 'Save'}</${Button}>`}>
    <form id="ssh-machine-form" noValidate onSubmit=${save} class="flex flex-col gap-4">
      <div class="grid sm:grid-cols-2 gap-4">
        <${Field} label="Name" id="ssh-name">
          <${TextInput} id="ssh-name" value=${f.name} maxLength=${60} placeholder="e.g. Build box"
            onInput=${(e) => set({ name: e.target.value })} />
        </${Field}>
        <${Field} label="User" id="ssh-user">
          <${TextInput} id="ssh-user" value=${f.username} disabled=${!isNew} placeholder="deploy"
            onInput=${(e) => set({ username: e.target.value })} />
        </${Field}>
      </div>
      <div class="grid sm:grid-cols-[1fr_7rem] gap-4">
        <${Field} label="Host" id="ssh-host" hint=${isNew ? 'A host name or IP; ~/.ssh/config aliases are not read.' : ''}>
          <${TextInput} id="ssh-host" value=${f.host} disabled=${!isNew} placeholder="192.168.1.20"
            onInput=${(e) => set({ host: e.target.value })} />
        </${Field}>
        <${Field} label="Port" id="ssh-port">
          <${TextInput} id="ssh-port" inputmode="numeric" value=${f.port} disabled=${!isNew}
            onInput=${(e) => set({ port: e.target.value.replace(/[^0-9]/g, '') })} />
        </${Field}>
      </div>
      ${!isNew && html`<p class="text-2xs text-faint -mt-2">Fixed after adding. Add another machine for another address.</p>`}
      <${Field} label="Sign in with">
        <${Select} label="Sign in with" value=${f.auth} onChange=${(auth) => set({ auth })} options=${SIGN_IN} />
      </${Field}>
      ${f.auth === 'local' && html`<${Field} label="Key file" id="ssh-key" hint="Empty uses ssh-agent and the default keys in ~/.ssh.">
        <${TextInput} id="ssh-key" value=${f.identityFile} placeholder="~/.ssh/id_ed25519"
          onInput=${(e) => set({ identityFile: e.target.value })} />
      </${Field}>`}
      ${f.auth === 'private_key' && html`<${Field} label="Private key" id="ssh-private-key" hint="Stored encrypted and never shown again.">
        <${TextArea} id="ssh-private-key" class="font-mono !text-xs" rows=${5} resize=${false} value=${f.privateKey}
          spellcheck="false" autocomplete="off" autocapitalize="off"
          placeholder=${kept ? 'Saved. Paste a new key to replace it.' : '-----BEGIN OPENSSH PRIVATE KEY-----'}
          onInput=${(e) => set({ privateKey: e.target.value })} />
      </${Field}>
      <${Field} label="Passphrase" id="ssh-passphrase" hint="Only for a protected key.">
        <${TextInput} id="ssh-passphrase" type="password" autocomplete="new-password" value=${f.passphrase}
          onInput=${(e) => set({ passphrase: e.target.value })} />
      </${Field}>`}
      ${f.auth === 'password' && html`<${Field} label="Password" id="ssh-password" hint="Stored encrypted and never shown again.">
        <${TextInput} id="ssh-password" type="password" autocomplete="new-password" value=${f.password}
          placeholder=${kept ? 'Saved. Type to replace it.' : ''}
          onInput=${(e) => set({ password: e.target.value })} />
      </${Field}>`}
      <${Field} label="Folder" id="ssh-folder" hint="Where threads work. Empty is the user's home.">
        <${TextInput} id="ssh-folder" value=${f.workspace} placeholder="/srv/app"
          onInput=${(e) => set({ workspace: e.target.value })} />
      </${Field}>
      <${Disclosure} label="Advanced">
        <div class="pt-3">
          <${Field} label="Known hosts file" id="ssh-known" hint="Where accepted host keys are kept. Empty is ~/.ssh/known_hosts.">
            <${TextInput} id="ssh-known" value=${f.knownHostsFile} placeholder="~/.ssh/known_hosts"
              onInput=${(e) => set({ knownHostsFile: e.target.value })} />
          </${Field}>
        </div>
      </${Disclosure}>
      ${error && html`<p role="alert" class="text-sm text-bad">${error}</p>`}
    </form>
  </${Dialog}>`;
}

export function SSHMachines() {
  const s = useStore();
  const list = s.sshTargets;
  const [checks, setChecks] = useState({});
  const [dialog, setDialog] = useState(null);
  const [query, setQuery] = useState('');
  useEffect(() => { loadSSHTargets(); }, []);
  // A machine added, edited, or removed anywhere re-reads the list quietly:
  // chat.js owns the 'ssh-target' notice subscription for the whole app
  // (the composer reads the same store), so this page adds none of its own
  // — a second one would double every notice's GET. Rows, scroll, the
  // search text, and an open form all stay as they are.

  const runCheck = async (t) => {
    setChecks((c) => ({ ...c, [t.id]: { phase: 'checking' } }));
    try {
      const check = await api.checkSSHTarget(t.id);
      setChecks((c) => ({ ...c, [t.id]: { phase: 'done', check } }));
    } catch (err) {
      setChecks((c) => ({ ...c, [t.id]: { phase: 'error', message: errorText(err) } }));
    }
  };
  const trust = async (t, fingerprint) => {
    if (!fingerprint) return;
    setChecks((c) => ({ ...c, [t.id]: { phase: 'checking' } }));
    try {
      const check = await api.trustSSHTarget(t.id, fingerprint);
      setChecks((c) => ({ ...c, [t.id]: { phase: 'done', check } }));
    } catch (err) {
      setChecks((c) => ({ ...c, [t.id]: { phase: 'error', message: errorText(err) } }));
      toast(errorText(err), 'error');
    }
  };
  const remove = async (t) => {
    if (!await askConfirm({ title: `Remove ${t.name}?`, body: 'Threads that work on it stay, but need another machine or this computer to continue. What was remembered about it is forgotten, and can be restored for 30 days in Settings → Memory.', confirm: 'Remove', danger: true })) return;
    try {
      await api.deleteSSHTarget(t.id);
      setChecks((c) => { const n = { ...c }; delete n[t.id]; return n; });
      await loadSSHTargets();
    } catch (err) {
      toast(errorText(err), 'error');
    }
  };
  // A new machine's form closes onto its first check already running.
  const saved = async (created) => {
    await loadSSHTargets();
    if (created?.id) runCheck(created);
  };

  const items = list.items || [];
  const filtered = query.trim()
    ? items.filter((t) => searchMatches(`${t.name} ${t.host} ${t.username} ${t.workspace}`, query))
    : items;
  const renderRow = (t) => html`<${MachineRow} key=${t.id} t=${t} entry=${checks[t.id]}
    onCheck=${runCheck} onEdit=${(x) => setDialog({ mode: 'edit', target: { ...x } })}
    onRemove=${remove} onTrust=${trust} />`;

  return html`<div>
    <${PageHeader} title="SSH machines" desc="Where threads can work over SSH"
      action=${html`<${Button} kind="primary" class="shrink-0" onClick=${() => setDialog({ mode: 'add' })}><${Icon} name="plus" size=${14} /> Add machine</${Button}>`} />
    ${items.length > 8 && html`<div class="mb-3">
      <${TextInput} value=${query} placeholder="Search machines" aria-label="Search machines"
        onInput=${(e) => setQuery(e.target.value)} />
    </div>`}
    ${list.status === 'loading' && !items.length && html`<div class="flex flex-col gap-2">${[1, 2, 3].map((i) => html`<div key=${i} class="skeleton h-[72px] rounded-xl"></div>`)}</div>`}
    ${list.status === 'error' && html`<${ErrorBlock} title="Could not load machines" message=${list.error} onRetry=${loadSSHTargets} />`}
    ${list.status === 'ready' && !items.length && html`<${EmptyState} icon="server" title="No machines yet"
      desc="Add a machine to let threads work on it over SSH — its files, commands, and tools run there instead of on this computer."
      action=${html`<${Button} kind="primary" onClick=${() => setDialog({ mode: 'add' })}>Add machine</${Button}>`} />`}
    ${items.length > 0 && filtered.length === 0 && html`<div class="px-3 py-6 text-sm text-faint text-center">No machines match “${query.trim()}”.</div>`}
    ${items.length > 0 && filtered.length > 0 && (items.length > 8
      ? html`<div class="h-[min(62dvh,540px)] min-h-48"><${WindowedList}
          items=${filtered} keyOf=${(t) => t.id} renderRow=${renderRow} height="100%" estimateRowHeight=${72}
          isSelectable=${() => false} ariaLabel="SSH machines" /></div>`
      : html`<div class="flex flex-col gap-2">${filtered.map(renderRow)}</div>`)}
    ${dialog && html`<${MachineDialog} dialog=${dialog}
      freshOf=${(id) => s.sshTargets.items.find((t) => t.id === id)}
      onRefresh=${(fresh) => setDialog((d) => (d && d.mode === 'edit' ? { ...d, target: fresh } : d))}
      onClose=${() => setDialog(null)} onSaved=${saved} />`}
  </div>`;
}
