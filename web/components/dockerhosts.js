// Settings → Docker machines, the Dockers on other computers: a list that is
// shown at once, with each host's own look at it filled in when it answers.
// One that is off keeps neither the page nor the others waiting.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { askConfirm, emit, state, toast } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { loadSSHTargets } from '../lib/chat.js';
import { loadDockerContainers, loadDockerHosts, loadDockerTemplates } from '../lib/docker.js';
import { formatBytes } from '../lib/offline.js';
import { Icon } from './icons.js';
import { cx, Button, Dialog, Disclosure, EmptyState, ErrorBlock, Field, Section, Select, Spinner, TextInput } from './ui.js';

const rowButton = 'h-7 px-2 rounded-md text-xs text-muted hover:bg-hover hover:text-fg disabled:opacity-50';
const count = (n, one) => `${n} ${one}${n === 1 ? '' : 's'}`;

// OPEN_NOTE is what an unencrypted address means, said before it is saved
// and for as long as it is used. NusaShell warns; the choice is the owner's.
const OPEN_NOTE = 'Without certificates, anyone who can reach this address is root on that computer, programs in its own containers included. Use it on a network you trust, or go through an SSH machine.';
const OpenNote = ({ short }) => html`<p class="text-xs flex gap-2 text-warn"><${Icon} name="alert" size=${14} class="mt-px shrink-0" />
  <span class="text-muted">${short ? 'Not protected: anyone who can reach this address is root on that computer.' : OPEN_NOTE}</span></p>`;

// overTCP says that what is typed is a host and port, where certificates
// matter: not a path, and no other scheme.
const overTCP = (address) => { const a = address.trim(); return !!a && !a.startsWith('/') && (!a.includes('://') || /^tcp:/i.test(a)); };

const MACHINE = 'machine', ADDRESS = 'address';

function HostDialog({ base, onClose, onSaved }) {
  const machines = state.sshTargets.items || [];
  const [f, setF] = useState(() => ({
    name: base?.name || '', via: !base || base.machineId ? MACHINE : ADDRESS, machineId: base?.machineId || machines[0]?.id || '',
    socket: base?.machineId ? base.address : '', address: base && !base.machineId ? base.address : '', certs: base?.certs || '',
  }));
  const [version, setVersion] = useState(base?.updatedAt);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const set = (patch) => setF((x) => ({ ...x, ...patch }));
  const onMachine = f.via === MACHINE;
  const machineId = f.machineId || machines[0]?.id || '';
  const tcp = !onMachine && overTCP(f.address);
  const ready = f.name.trim() && (onMachine ? machineId : f.address.trim());
  const save = async (e) => {
    e.preventDefault();
    if (busy || !ready) return;
    const body = onMachine ? { name: f.name.trim(), machineId, address: f.socket.trim(), certs: '' }
      : { name: f.name.trim(), machineId: '', address: f.address.trim(), certs: tcp ? f.certs.trim() : '' };
    setBusy(true);
    setError('');
    try {
      onSaved(base ? await api.updateDockerHost(base.id, { ...body, updatedAt: version }) : await api.createDockerHost(body));
    } catch (err) {
      if (err.status === 409 && base) {
        await loadDockerHosts({ quiet: true });
        setVersion(state.dockerHosts.items.find((h) => h.id === base.id)?.updatedAt);
        setError('This host changed elsewhere. Your edits are kept. Save again to overwrite it.');
      } else setError(errorText(err));
      setBusy(false);
    }
  };
  return html`<${Dialog} open title=${base ? `Edit ${base.name}` : 'Add a Docker host'} onClose=${() => !busy && onClose()} footer=${html`
      <${Button} onClick=${onClose} disabled=${busy}>Cancel</${Button}>
      <${Button} kind="primary" type="submit" form="docker-host-form" busy=${busy} disabled=${!ready}>${base ? 'Save' : 'Add host'}</${Button}>`}>
    <form id="docker-host-form" noValidate onSubmit=${save} class="flex flex-col gap-4">
      <${Field} label="Name" id="dh-name"><${TextInput} id="dh-name" value=${f.name} maxLength=${60} placeholder="e.g. Home server" onInput=${(e) => set({ name: e.target.value })} /></${Field}>
      <${Field} label="Connect through"><${Select} label="Connect through" value=${f.via} onChange=${(via) => set({ via })}
        options=${[{ value: MACHINE, text: 'An SSH machine' }, { value: ADDRESS, text: 'An address' }]} /></${Field}>
      ${onMachine && (machines.length
        ? html`<${Field} label="SSH machine"><${Select} label="SSH machine" value=${machineId} onChange=${(id) => set({ machineId: id })} options=${machines.map((m) => ({ value: m.id, text: `${m.name} (${m.username}@${m.host})` }))} /></${Field}>
            <${Disclosure} label="Advanced"><div class="pt-3"><${Field} label="Docker’s socket" id="dh-socket" hint="Empty finds it, rootless Docker included."><${TextInput} id="dh-socket" value=${f.socket} placeholder="/var/run/docker.sock" spellcheck="false" autocapitalize="off" onInput=${(e) => set({ socket: e.target.value })} /></${Field}></div></${Disclosure}>`
        : html`<p class="text-sm text-muted">There is no SSH machine yet. <a class="text-accent hover:underline" href="#/settings/ssh">Add one under SSH machines</a>, then come back here.</p>`)}
      ${!onMachine && html`<${Field} label="Address" id="dh-address" hint="A host and port, ssh://user@host, or the path of a socket on this computer.">
        <${TextInput} id="dh-address" value=${f.address} placeholder="server.example.com:2376" spellcheck="false" autocapitalize="off" onInput=${(e) => set({ address: e.target.value })} /></${Field}>`}
      ${tcp && html`<${Field} label="Folder with certificates" id="dh-certs" hint="On this computer, with ca.pem, cert.pem, and key.pem. Empty connects without protection.">
        <${TextInput} id="dh-certs" value=${f.certs} placeholder="/home/you/.docker/server" spellcheck="false" autocapitalize="off" onInput=${(e) => set({ certs: e.target.value })} /></${Field}>`}
      ${tcp && !f.certs.trim() && html`<${OpenNote} />`}
      ${base && html`<p class="text-xs text-faint">Containers made on this host are looked for at the new address.</p>`}
      ${error && html`<p role="alert" class="text-sm text-bad break-words">${error}</p>`}
    </form>
  </${Dialog}>`;
}

const STATE = { ready: ['Ready', 'text-ok'], no_access: ['No access', 'text-bad'], windows_containers: ['Windows containers', 'text-warn'], missing: ['No docker command here', 'text-warn'] };

function HostRow({ h, look, onTest, onEdit, onRemove }) {
  const st = look?.data;
  const [word, tone] = st ? STATE[st.state] || ['Does not answer', 'text-bad'] : [];
  const machine = h.machineId ? state.sshTargets.items.find((m) => m.id === h.machineId) : null;
  const where = !h.machineId ? h.address : machine ? `SSH machine ${machine.name}` : state.sshTargets.status === 'ready' ? 'Its SSH machine was removed' : 'SSH machine';
  const facts = st?.state === 'ready' ? [[st.product, st.version].filter(Boolean).join(' '), st.arch, st.cpus && count(st.cpus, 'processor'), st.memory && formatBytes(st.memory), st.rootless && 'rootless'].filter(Boolean).join(' · ') : '';
  const problem = look?.error || (st && st.state !== 'ready' ? st.message || word : '');
  return html`<div class="rounded-xl border border-line bg-panel px-3.5 py-3 flex flex-col gap-2">
    <div class="flex flex-wrap items-start gap-x-3 gap-y-2 min-w-0">
      <span class="shrink-0 size-9 inline-flex items-center justify-center rounded-lg bg-raised text-muted"><${Icon} name="server" size=${18} /></span>
      <span class="flex-1 min-w-0 basis-40">
        <span class="flex items-center gap-2 min-w-0"><span class="font-medium truncate">${h.name}</span>
          ${look?.busy ? html`<span role="status" aria-label=${`Connecting to ${h.name}`}><${Spinner} size=${12} /></span>` : word && html`<span class=${cx('shrink-0 rounded px-1.5 border border-line text-2xs leading-4', tone)}>${word}</span>`}</span>
        <span class="block text-xs text-muted truncate mt-0.5" title=${where}>${where}${facts ? ` · ${facts}` : ''}</span>
      </span>
      <span class="flex items-center gap-0.5 shrink-0 max-sm:order-3 max-sm:basis-full max-sm:ps-12" data-act>
        <button type="button" class=${rowButton} disabled=${look?.busy} onClick=${onTest}>Test</button>
        <button type="button" class=${rowButton} onClick=${onEdit}>Edit</button>
        <button type="button" class=${cx(rowButton, 'hover:text-bad')} onClick=${onRemove}>Remove</button>
      </span>
    </div>
    ${!look?.busy && problem && html`<p role="alert" class="text-xs text-bad break-words">${problem}${h.machineId ? html` <a class="text-accent hover:underline" href="#/settings/ssh">SSH machines</a>` : null}</p>`}
    ${st?.needsLogin && html`<p class="text-xs text-muted">This is this computer. Containers with internet start there once <a class="text-accent hover:underline" href="#/settings/server">a login is always asked for</a>.</p>`}
    ${h.open && html`<${OpenNote} short />`}
  </div>`;
}

export function DockerHosts() {
  const list = state.dockerHosts;
  const [looks, setLooks] = useState({}); // by host id: { busy, data, error }
  const [dialog, setDialog] = useState(null); // { base }
  const look = async (id) => {
    const put = (v) => setLooks((x) => ({ ...x, [id]: v }));
    put({ busy: true });
    try { put({ data: await api.dockerHostStatus(id) }); } catch (e) { put({ error: errorText(e) }); }
  };
  useEffect(() => { void loadSSHTargets({ quiet: true }); }, []);
  // An edit anywhere gives a host another version, and with it another look.
  const versions = list.items.map((h) => `${h.id} ${h.updatedAt}`).join();
  const seen = useRef({});
  useEffect(() => {
    for (const h of list.items) if (seen.current[h.id] !== h.updatedAt) void look(h.id);
    seen.current = Object.fromEntries(list.items.map((h) => [h.id, h.updatedAt]));
  }, [versions]);
  const saved = (h) => {
    setDialog(null);
    list.items = list.items.some((x) => x.id === h.id) ? list.items.map((x) => (x.id === h.id ? h : x)) : [...list.items, h];
    emit();
  };
  const remove = async (h) => {
    const containers = state.dockerContainers.items.filter((c) => c.hostId === h.id).length;
    const templates = state.dockerTemplates.items.filter((t) => t.hostId === h.id).length;
    const body = [
      containers ? `${count(containers, 'container')} on it ${containers === 1 ? 'leaves' : 'leave'} the list but ${containers === 1 ? 'stays' : 'stay'} on that computer. Delete ${containers === 1 ? 'it' : 'them'} first if you don’t want that. Threads that worked there need another place.` : 'Nothing on that computer changes.',
      templates ? `${count(templates, 'template')} will run on this computer again.` : '',
    ].filter(Boolean).join(' ');
    if (!await askConfirm({ title: `Remove ${h.name}?`, body, confirm: 'Remove', danger: true })) return;
    try {
      await api.deleteDockerHost(h.id, true);
      list.items = list.items.filter((x) => x.id !== h.id);
      emit();
      void loadDockerTemplates({ quiet: true });
      void loadDockerContainers({ quiet: true });
    } catch (e) { toast(errorText(e), 'error'); }
  };
  const add = html`<${Button} disabled=${list.status !== 'ready'} onClick=${() => setDialog({})}><${Icon} name="plus" size=${14} /> Add host</${Button}>`;
  return html`<${Section} title="Other hosts" desc="Dockers on other computers. A template says which one its containers run on." action=${list.items.length ? add : null}>
    ${list.status === 'loading' && !list.items.length && html`<div class="skeleton h-[72px] rounded-xl"></div>`}
    ${list.status === 'error' && html`<${ErrorBlock} title="Could not load the hosts" message=${list.error} onRetry=${loadDockerHosts} />`}
    ${list.status === 'ready' && !list.items.length && html`<${EmptyState} icon="server" title="Only this computer" desc="Add a server over SSH or at its address, and run containers there instead." action=${add} />`}
    ${list.items.length > 0 && html`<div class="flex flex-col gap-2">${list.items.map((h) => html`<${HostRow} key=${h.id} h=${h} look=${looks[h.id]} onTest=${() => look(h.id)} onEdit=${() => setDialog({ base: h })} onRemove=${() => remove(h)} />`)}</div>`}
    ${dialog && html`<${HostDialog} base=${dialog.base} onClose=${() => setDialog(null)} onSaved=${saved} />`}
  </${Section}>`;
}
