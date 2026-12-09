// Settings → Contacts: who may talk to the assistant on WhatsApp and
// Telegram (ADR-0015). A contact is one person with their addresses on each
// channel and a policy; a group is a chat the assistant may answer in; a
// stranger's direct chat follows each channel's rule. Senders turned away
// wait here until they are added or dismissed.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { askConfirm, toast } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { Icon } from './icons.js';
import { cx, Button, Checkbox, ErrorBlock, Select, Spinner, Toggle, relTime } from './ui.js';

const CHANNELS = [{ value: 'whatsapp', text: 'WhatsApp' }, { value: 'telegram', text: 'Telegram' }];
const channelName = (c) => CHANNELS.find((x) => x.value === c)?.text || c;
const POLICY_LABELS = new Map([
  ['owner', 'Owner — you'],
  ['trusted', 'Trusted'],
  ['guest', 'Guest'],
  ['blocked', 'Blocked — never answered'],
]);
const RULES = [
  { value: 'refuse', text: 'Refuse' },
  { value: 'ask', text: 'Refuse and tell me' },
  { value: 'guest', text: 'Answer as a guest' },
];
const inputCls = 'h-8 rounded-lg bg-raised border border-line px-2.5 text-[13px] outline-none focus:border-accent w-full';
const areaCls = 'rounded-lg bg-raised border border-line px-2.5 py-2 text-[13px] outline-none focus:border-accent w-full';

// waIdentity turns what the owner typed for WhatsApp into a JID: a phone
// number with its country code becomes its number JID; a JID stays.
function waIdentity(raw) {
  const v = raw.trim();
  if (v.includes('@')) return v.toLowerCase();
  const digits = v.replace(/[^0-9]/g, '');
  return digits ? `${digits}@s.whatsapp.net` : '';
}

const identityText = (i) => (i.channel === 'whatsapp' && i.externalId.endsWith('@s.whatsapp.net')
  ? '+' + i.externalId.slice(0, -'@s.whatsapp.net'.length)
  : i.externalId);

export function Contacts() {
  const [data, setData] = useState({ status: 'loading', error: '' });
  const load = async () => {
    try {
      const [contacts, groups, requests, suggestions, wa, tg, policies, settings] = await Promise.all([
        api.contacts(), api.contactGroups(), api.contactRequests(), api.contactSuggestions(),
        api.contactRule('whatsapp'), api.contactRule('telegram'), api.accessPolicies(),
        api.settings().catch(() => null),
      ]);
      setData({ status: 'ready', error: '', contacts: contacts.items, groups: groups.items, requests: requests.items,
        suggestions: suggestions.items, rules: { whatsapp: wa.unknownSender, telegram: tg.unknownSender },
        guardAssigned: !!(settings?.models?.guard?.provider && settings?.models?.guard?.model),
        policies: policies.items.map(({ id, builtIn, rules }) => ({ value: id, text: POLICY_LABELS.get(id) || id, builtIn: !!builtIn, rules })) });
    } catch (e) {
      setData((d) => (d.status === 'ready' ? { ...d, error: errorText(e) } : { status: 'error', error: errorText(e) }));
    }
  };
  useEffect(() => { load(); }, []);
  const [adding, setAdding] = useState(null);
  return html`<div class="flex flex-col gap-6">
    <div class="flex items-start gap-3">
      <div class="flex-1 min-w-0">
        <h2 class="text-[17px] font-semibold">Contacts</h2>
        <p class="text-muted text-[13px] mt-0.5">Who may talk to the assistant on WhatsApp and Telegram. A contact is one person, with their address on each channel. Policies decide which tools, workspaces, and runtimes a contact can use. A group ceiling can only narrow those rights.</p>
      </div>
      ${data.status === 'ready' && !adding && html`<${Button} kind="primary" onClick=${() => setAdding({ name: '', policy: 'trusted', notes: '', identities: [] })}><${Icon} name="plus" size=${14} /> New contact</${Button}>`}
    </div>
    ${data.status === 'loading' && html`<div class="flex flex-col gap-3">${[1, 2, 3].map((i) => html`<div key=${i} class="skeleton h-16 rounded-xl"></div>`)}</div>`}
    ${data.status === 'error' && html`<${ErrorBlock} title="Could not load contacts" message=${data.error} onRetry=${load} />`}
    ${data.status === 'ready' && html`
      ${data.error && html`<${ErrorBlock} title="Could not refresh contacts" message=${data.error} onRetry=${load} />`}
      ${!data.guardAssigned && data.policies.some((p) => p.value !== 'owner' && guardOn(p.rules?.guard)) && html`<div class="rounded-xl border border-warn/40 bg-warn/10 px-4 py-3 text-[13px] flex items-center gap-3">
        <${Icon} name="shield" size=${16} class="text-warn shrink-0" />
        <p class="flex-1 min-w-0">No guard model is assigned, so every guarded checkpoint asks you. Assign one in Settings → Models.</p>
        <${Button} onClick=${() => { location.hash = '#/settings/models'; }}>Open Models</${Button}>
      </div>`}
      ${adding && html`<section class="rounded-xl border border-accent bg-panel px-4 py-3">
        <${ContactForm} initial=${adding} policies=${data.policies} onCancel=${() => setAdding(null)}
          onSave=${async (body) => { await api.createContact(body); toast('Contact added.'); setAdding(null); load(); }} />
      </section>`}
      <${Requests} items=${data.requests} reload=${load} onAdd=${(r) => setAdding({ name: r.name || '', policy: 'trusted', notes: '', identities: [{ channel: r.channel, externalId: r.externalId }] })} />
      <${GuardLog} contacts=${data.contacts} />
      <${Policies} policies=${data.policies} reload=${load} />
      <${Suggestions} items=${data.suggestions} reload=${load} />
      <${ContactList} contacts=${data.contacts} policies=${data.policies} reload=${load} />
      <${Groups} groups=${data.groups} policies=${data.policies} reload=${load} />
      <${Strangers} rules=${data.rules} reload=${load} />`}
  </div>`;
}

function Section({ title, hint, children, action }) {
  return html`<section class="flex flex-col gap-2">
    <div class="flex items-end gap-3">
      <div class="flex-1 min-w-0"><h3 class="text-[14px] font-medium">${title}</h3>${hint && html`<p class="text-xs text-muted">${hint}</p>`}</div>
      ${action}
    </div>
    ${children}
  </section>`;
}

function Requests({ items, reload, onAdd }) {
  if (!items.length) return null;
  const addGroup = async (r) => {
    try { await api.saveContactGroup({ channel: r.channel, chatId: r.chatId, name: r.chatName || '', ceiling: 'trusted', memberDefault: 'refuse' }); toast('Group added: only its members who are contacts are answered.'); reload(); }
    catch (e) { toast(errorText(e), 'error'); }
  };
  const dismiss = async (r) => {
    try { await api.dismissContactRequest(r.channel, r.externalId); reload(); } catch (e) { toast(errorText(e), 'error'); }
  };
  return html`<${Section} title="Waiting to be let in" hint="Senders the assistant turned away. Add one as a contact, or add the group they wrote in.">
    <div class="rounded-xl border border-line bg-panel divide-y divide-line">
      ${items.map((r) => html`<div key=${r.channel + r.externalId + r.chatId} class="flex items-center gap-3 px-4 py-2.5 text-[13px]">
        <div class="flex-1 min-w-0">
          <div class="truncate">${r.name || identityText(r)} <span class="text-faint">· ${channelName(r.channel)}${r.group ? ` · in ${r.chatName || 'a group'}` : ''}</span></div>
          <div class="text-[11px] text-faint font-mono truncate">${r.externalId}${r.group ? ` in ${r.chatName || r.chatId}` : ''} · ${r.count > 1 ? `${r.count} messages · ` : ''}${relTime(r.lastAt)}</div>
        </div>
        ${r.group && html`<${Button} onClick=${() => addGroup(r)}>Add group</${Button}>`}
        <${Button} onClick=${() => onAdd(r)}>Add contact</${Button}>
        <${Button} kind="ghost" onClick=${() => dismiss(r)}>Dismiss</${Button}>
      </div>`)}
    </div>
  </${Section}>`;
}

// GuardLog is the guard's audit trail (ADR-0015 §4): every decision,
// newest first, optionally one contact's. Loading, error, empty, and
// end-of-list are each stated on their own terms.
function GuardLog({ contacts = [] }) {
  const [data, setData] = useState({ status: 'loading', error: '', rows: [], contact: '', end: false, more: false });
  const load = async (contact, before) => {
    const appending = !!before;
    setData((d) => (appending ? { ...d, more: true } : { status: 'loading', error: '', rows: [], contact, end: false, more: false }));
    try {
      const r = await api.guardDecisions({ contact: contact || undefined, before: before || undefined, limit: 50 });
      const rows = r.decisions || [];
      setData((d) => ({ status: 'ready', error: '', contact, end: rows.length < 50,
        more: false, rows: appending ? [...d.rows, ...rows] : rows }));
    } catch (e) {
      setData((d) => (appending
        ? { ...d, more: false, error: errorText(e) }
        : { status: 'error', error: errorText(e), rows: [], contact, end: false, more: false }));
    }
  };
  useEffect(() => { load('', null); }, []);
  const row = (d) => {
    const badge = d.decision === 'allow' ? 'border-accent text-accent' : d.decision === 'deny' ? 'border-bad text-bad' : 'border-warn text-warn';
    return html`<div key=${d.id} class="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2.5 text-[13px]">
      <span class="text-faint text-xs whitespace-nowrap" title=${d.at}>${new Date(d.at).toLocaleString()}</span>
      <span class="font-medium">${d.contactName || d.contactId || 'Unknown sender'}</span>
      <span class="text-faint">${d.checkpoint}</span>
      <span class=${cx('text-[11px] px-1.5 py-0.5 rounded border', badge)}>${d.decision}${!d.failed && d.confidence ? ` · ${d.confidence.toFixed(2)}` : ''}</span>
      ${d.failed && d.decision === 'escalate' && html`<span class="text-[11px] text-warn">fail-closed</span>`}
      <span class="flex-1 min-w-40 text-muted">${d.reason || ''}</span>
      <span class="text-faint text-xs whitespace-nowrap">${d.latencyMs} ms · in ${d.inputTokens} · out ${d.outputTokens}</span>
      ${d.model && html`<span class="text-faint text-xs font-mono">${d.model}</span>`}
      ${d.resolution && html`<span class="text-xs text-muted">answered: ${d.resolution}</span>`}
    </div>`;
  };
  return html`<${Section} title="Guard log" hint="Every decision the guard made for a contact's turn, newest first."
    action=${html`<${Select} label="Guard log contact" class="w-44" dense value=${data.contact}
      options=${[{ value: '', text: 'All contacts' }, ...contacts.map((c) => ({ value: c.id, text: c.name }))]}
      onChange=${(v) => load(v, null)} />`}>
    ${data.status === 'loading' && html`<div class="flex flex-col gap-3">${[1, 2].map((i) => html`<div key=${i} class="skeleton h-11 rounded-xl"></div>`)}</div>`}
    ${data.status === 'error' && html`<${ErrorBlock} title="Could not load the guard log" message=${data.error} onRetry=${() => load(data.contact, null)} />`}
    ${data.status === 'ready' && (data.rows.length
      ? html`<div class="rounded-xl border border-line bg-panel divide-y divide-line">
          ${data.rows.map(row)}
          <div class="px-4 py-2.5 text-center">
            ${data.end
              ? html`<span class="text-xs text-faint">End of the log.</span>`
              : html`<${Button} busy=${data.more} onClick=${() => load(data.contact, data.rows[data.rows.length - 1].at)}>Load more</${Button}>`}
          </div>
          ${data.error && html`<p class="px-4 pb-2.5 text-xs text-bad">${data.error}</p>`}
        </div>`
      : html`<p class="text-xs text-faint">No guard decisions yet.</p>`)}
  </${Section}>`;
}

function Suggestions({ items, reload }) {
  if (!items.length) return null;
  // The owner's contact, when it is one of them, keeps its place: an owner
  // is merged into, never away.
  const merge = async (s) => {
    const into = s.contacts.find((c) => c.policy === 'owner') || s.contacts[0];
    const rest = s.contacts.filter((c) => c.id !== into.id);
    if (!(await askConfirm({ title: `Merge into ${into.name}?`, body: `${rest.map((c) => c.name).join(', ')} will be removed; their addresses move to ${into.name}, who keeps their own name, notes, and policy.`, confirm: 'Merge' }))) return;
    try { for (const c of rest) await api.mergeContact(into.id, c.id); toast('Merged.'); reload(); }
    catch (e) { toast(errorText(e), 'error'); }
  };
  return html`<${Section} title="Possibly the same person" hint="Same name on different contacts. Nothing is merged until you say so.">
    <div class="rounded-xl border border-line bg-panel divide-y divide-line">
      ${items.map((s) => html`<div key=${s.contacts.map((c) => c.id).join()} class="flex items-center gap-3 px-4 py-2.5 text-[13px]">
        <div class="flex-1 min-w-0 truncate">${s.contacts.map((c) => `${c.name} (${c.identities.map((i) => channelName(i.channel)).join(', ') || 'no address'})`).join(' · ')}</div>
        <${Button} onClick=${() => merge(s)}>Merge</${Button}>
      </div>`)}
    </div>
  </${Section}>`;
}

function ContactList({ contacts, policies, reload }) {
  const [open, setOpen] = useState('');
  return html`<${Section} title="People" hint=${contacts.length ? '' : 'No contacts yet. Add yourself as the owner first, then the people who may write in.'}>
    ${contacts.length > 0 && html`<div class="rounded-xl border border-line bg-panel divide-y divide-line">
      ${contacts.map((c) => html`<div key=${c.id}>
        <button type="button" class="w-full flex items-center gap-3 px-4 py-2.5 text-left text-[13px] hover:bg-raised"
          aria-expanded=${open === c.id} onClick=${() => setOpen(open === c.id ? '' : c.id)}>
          <span class="flex-1 min-w-0">
            <span class="block truncate">${c.name}</span>
            <span class="block text-[11px] text-faint truncate">${c.identities.map((i) => `${channelName(i.channel)} ${identityText(i)}`).join(' · ') || 'No address yet'}</span>
          </span>
          <span class=${cx('text-[11px] px-1.5 py-0.5 rounded border', c.policy === 'owner' ? 'border-accent text-accent' : c.policy === 'blocked' ? 'border-bad text-bad' : 'border-line text-muted')}>${c.policy}</span>
          <${Icon} name=${open === c.id ? 'chevronUp' : 'chevronDown'} size=${14} class="text-faint" />
        </button>
        ${open === c.id && html`<div class="px-4 pb-4 pt-1">
          <${ContactForm} initial=${c} others=${contacts.filter((x) => x.id !== c.id)} policies=${policies} onCancel=${() => setOpen('')}
            onSave=${async (body) => { await api.saveContact(c.id, body); toast('Saved.'); reload(); }}
            onDelete=${c.policy === 'owner' ? null : async () => {
              if (!(await askConfirm({ title: `Delete ${c.name}?`, body: 'Their messages are turned away again, by the rule for strangers.', confirm: 'Delete', danger: true }))) return;
              try { await api.deleteContact(c.id); setOpen(''); reload(); } catch (e) { toast(errorText(e), 'error'); }
            }}
            onMerge=${async (from) => {
              const other = contacts.find((x) => x.id === from);
              if (!(await askConfirm({ title: `Merge ${other?.name} into ${c.name}?`, body: `${other?.name} is removed; their addresses move to ${c.name}, who keeps their own name, notes, and policy.`, confirm: 'Merge' }))) return;
              try { await api.mergeContact(c.id, from); toast('Merged.'); reload(); } catch (e) { toast(errorText(e), 'error'); }
            }} />
        </div>`}
      </div>`)}
    </div>`}
  </${Section}>`;
}

// servingModelKey encodes a ServingModel for the picker: '' is the Chat
// channels default, 'agent:<id>' an ACP agent, '<provider>/<model>' a
// provider model.
const servingModelKey = (m) => (!m || (!m.agent && !m.provider) ? '' : m.agent ? `agent:${m.agent}` : `${m.provider}/${m.model || ''}`);
const servingModelFromKey = (k) => {
  if (!k) return {};
  if (k.startsWith('agent:')) return { agent: k.slice('agent:'.length) };
  const i = k.indexOf('/');
  return i < 0 ? {} : { provider: k.slice(0, i), model: k.slice(i + 1) };
};
const servingModelKind = (m) => (m?.agent ? 'agent' : m?.provider ? 'harness' : '');

// ServingModelPicker picks what serves a contact's or a group's rooms:
// the Chat channels default, an agent, or a provider model. Loading,
// error, and empty catalogs are stated, never silent; a pick whose
// runtime kind the effective runtimes do not allow warns that the Chat
// channels model serves instead (ADR-0015 §5 bounds the choice by policy).
function ServingModelPicker({ value, onChange, runtimes }) {
  const [cat, setCat] = useState({ status: 'loading', error: '', options: [] });
  const load = () => {
    setCat((c) => ({ ...c, status: 'loading', error: '' }));
    Promise.all([api.agents(), api.providers()])
      .then(([agents, providers]) => {
        const options = [{ value: '', text: 'Default (Chat channels model)' }];
        for (const a of agents.data || []) if (a.id) options.push({ value: `agent:${a.id}`, text: `${a.name || a.id} (agent)` });
        for (const p of providers.data || []) {
          if (p.broken) continue;
          for (const m of p.models || []) if (m.id) options.push({ value: `${p.id}/${m.id}`, text: `${m.name || m.id} — ${p.name || p.id}` });
        }
        // A pick the catalog no longer offers stays visible, so saving an
        // unrelated edit does not silently clear it.
        const cur = servingModelKey(value);
        if (cur && !options.some((o) => o.value === cur)) options.push({ value: cur, text: cur });
        setCat({ status: 'ready', error: '', options });
      })
      .catch((e) => setCat({ status: 'error', error: errorText(e), options: [] }));
  };
  useEffect(load, []);
  const kind = servingModelKind(value);
  const denied = kind !== '' && Array.isArray(runtimes) && !runtimes.includes(kind);
  return html`<div class="flex flex-col gap-1.5">
    <span class="text-muted">Model</span>
    ${cat.status === 'loading' && html`<div class="flex items-center gap-2 text-xs text-muted"><${Spinner} size=${12} /> Loading agents and models…</div>`}
    ${cat.status === 'error' && html`<div class="flex items-center gap-2 text-xs"><span class="text-bad">${cat.error}</span><${Button} onClick=${load}>Retry</${Button}></div>`}
    ${cat.status === 'ready' && (cat.options.length > 1
      ? html`<${Select} label="Model" value=${servingModelKey(value)} options=${cat.options} onChange=${(k) => onChange(servingModelFromKey(k))} search=${cat.options.length > 8} />`
      : html`<p class="text-xs text-faint">No agent or provider model is configured — the Chat channels model serves this chat.</p>`)}
    <p class="text-[11px] text-faint">Applies to rooms opened after the change; /use switches an existing room.</p>
    ${denied && html`<p class="text-[11px] text-bad">This policy does not allow that kind of runtime — the Chat channels model is used instead.</p>`}
  </div>`;
}

// The guard block (ADR-0015 §4): which checkpoints ask the guard, the
// owner's instructions to it, and which MCP servers are always
// sensitive. guardValue normalizes whatever the server sent (or did not)
// into the editor's shape.
const GUARD_CHECKS = [
  { key: 'input', label: 'Check messages' },
  { key: 'tool', label: 'Check sensitive tool calls' },
  { key: 'reply', label: 'Check replies' },
];
const guardValue = (g) => ({ input: !!g?.input, tool: !!g?.tool, reply: !!g?.reply, prompt: g?.prompt || '', sensitiveMcp: [...(g?.sensitiveMcp || [])] });
const guardOn = (g) => !!(g && (g.input || g.tool || g.reply));
const guardSummary = (g) => {
  const on = GUARD_CHECKS.filter((c) => g?.[c.key]).map((c) => c.label.replace(/^Check /, ''));
  return on.length ? on.join(', ') : 'off';
};

// ServerList edits a list of server names as chips over an add field —
// the same shape as the identity editor below.
function ServerList({ label, hint, value, onChange, readOnly = false }) {
  const [draft, setDraft] = useState('');
  const add = () => {
    const v = draft.trim();
    setDraft('');
    if (!v || value.includes(v)) return;
    onChange([...value, v]);
  };
  return html`<div class="flex flex-col gap-1.5">
    <span class="text-muted">${label}</span>
    ${value.length > 0 && html`<div class="flex flex-wrap gap-1.5">${value.map((s) => html`<span key=${s} class="inline-flex items-center gap-1 rounded-full border border-line px-2 py-0.5 text-xs">
      <span class="font-mono">${s}</span>
      ${!readOnly && html`<button type="button" aria-label=${'Remove ' + s} class="text-faint hover:text-bad" onClick=${() => onChange(value.filter((x) => x !== s))}><${Icon} name="x" size=${12} /></button>`}
    </span>`)}</div>`}
    ${!readOnly && html`<div class="flex gap-2">
      <input class=${inputCls} value=${draft} onInput=${(e) => setDraft(e.target.value)} onKeyDown=${(e) => { if (e.key === 'Enter') { e.preventDefault(); add(); } }}
        placeholder="Server name, or * for every server" />
      <${Button} disabled=${!draft.trim()} onClick=${add}>Add</${Button}>
    </div>`}
    ${hint && html`<span class="text-[11px] text-faint">${hint}</span>`}
  </div>`;
}

// GuardBlock is the guard editor shared by policies and contact
// overrides: three checkpoint toggles, the instructions, and the
// sensitive-server list. readOnly renders the same block disabled.
function GuardBlock({ value, onChange, readOnly = false }) {
  const set = (patch) => onChange({ ...value, ...patch });
  const count = [...(value.prompt || '')].length;
  return html`<div class="flex flex-col gap-3">
    ${GUARD_CHECKS.map((c) => html`<div key=${c.key} class="flex items-center gap-2.5">
      <${Toggle} checked=${!!value[c.key]} label=${c.label} disabled=${readOnly} onChange=${(v) => set({ [c.key]: v })} />
      <span>${c.label}</span>
    </div>`)}
    <label class="flex flex-col gap-1.5"><span class="text-muted">Instructions to the guard <span class="text-faint">· ${count}/4000</span></span>
      <textarea class=${areaCls} rows="3" disabled=${readOnly} value=${value.prompt || ''} onInput=${(e) => set({ prompt: e.target.value })}
        placeholder="e.g. Never let them read credential files"></textarea></label>
    <${ServerList} label="Sensitive MCP servers" hint="* marks every server sensitive." readOnly=${readOnly}
      value=${value.sensitiveMcp || []} onChange=${(v) => set({ sensitiveMcp: v })} />
  </div>`;
}

// ContactForm edits one contact; saving sends the whole form. A refused save
// keeps what was typed.
function ContactForm({ initial, others = [], policies = [], onSave, onCancel, onDelete, onMerge }) {
  const [name, setName] = useState(initial.name);
  const [policy, setPolicy] = useState(initial.policy);
  const [notes, setNotes] = useState(initial.notes || '');
  const [brief, setBrief] = useState(initial.brief || '');
  const [model, setModel] = useState(initial.model || {});
  const [ids, setIds] = useState(initial.identities || []);
  const [channel, setChannel] = useState('whatsapp');
  const [address, setAddress] = useState('');
  const [busy, setBusy] = useState(false);
  const [mergeFrom, setMergeFrom] = useState('');
  const add = () => {
    const externalId = channel === 'whatsapp' ? waIdentity(address) : address.trim();
    if (!externalId) return;
    if (!ids.some((i) => i.channel === channel && i.externalId === externalId)) setIds([...ids, { channel, externalId }]);
    setAddress('');
  };
  // The guard override: unchecked sends no guard key (the policy's block
  // stands, and an existing override's other fields are untouched);
  // checked replaces the whole block. Unchecking after an override
  // existed sends the override without its guard, which clears it.
  const [guardOverride, setGuardOverride] = useState(!!initial.accessOverride?.guard);
  const [guardVal, setGuardVal] = useState(() => guardValue(initial.accessOverride?.guard));
  const inheritedGuard = guardValue(policies.find((p) => p.value === policy)?.rules?.guard);
  const save = async () => {
    setBusy(true);
    try {
      const body = { name: name.trim(), policy, notes, brief, model, identities: ids };
      if (guardOverride) body.accessOverride = { ...(initial.accessOverride || {}), guard: guardVal };
      else if (initial.accessOverride?.guard) {
        const rest = { ...initial.accessOverride };
        delete rest.guard;
        body.accessOverride = rest;
      }
      await onSave(body);
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy(false);
  };
  // The runtimes the picked model may use: the contact's override when it
  // sets them, else the selected policy's. Unknown policy data warns
  // about nothing.
  const runtimes = Array.isArray(initial.accessOverride?.runtimes)
    ? initial.accessOverride.runtimes
    : policies.find((p) => p.value === policy)?.rules?.runtimes;
  return html`<div class="flex flex-col gap-3 text-[13px]">
    <div class="grid sm:grid-cols-2 gap-3">
      <label class="flex flex-col gap-1.5"><span class="text-muted">Name</span>
        <input class=${inputCls} value=${name} onInput=${(e) => setName(e.target.value)} placeholder="Ana" /></label>
      <div class="flex flex-col gap-1.5"><span class="text-muted">Policy</span>
        <${Select} label="Policy" value=${policy} options=${policies} onChange=${setPolicy} /></div>
    </div>
    <label class="flex flex-col gap-1.5"><span class="text-muted">Notes <span class="text-faint">· for you; the assistant does not read them</span></span>
      <textarea class=${areaCls} rows="2" value=${notes} onInput=${(e) => setNotes(e.target.value)}></textarea></label>
    <label class="flex flex-col gap-1.5"><span class="text-muted">Contact persona</span>
      <textarea class=${areaCls} rows="3" value=${brief} onInput=${(e) => setBrief(e.target.value)}
        placeholder="My manager; formal Indonesian, precise numbers, no small talk"></textarea>
      <span class="text-[11px] text-faint">How the assistant talks to them — relation, language, register. Shapes tone only; grants nothing.</span></label>
    <${ServingModelPicker} value=${model} runtimes=${runtimes} onChange=${setModel} />
    <div class="flex flex-col gap-2 rounded-lg border border-line px-3 py-2.5">
      <${Checkbox} checked=${guardOverride} onChange=${(v) => { if (v) setGuardVal(guardValue(inheritedGuard)); setGuardOverride(v); }}>Override the policy's guard</${Checkbox}>
      ${guardOverride
        ? html`<${GuardBlock} value=${guardVal} onChange=${setGuardVal} />`
        : html`<p class="text-xs text-muted">Inherited from the policy: ${guardSummary(inheritedGuard)}${inheritedGuard.prompt ? html` · instructions set` : ''}${inheritedGuard.sensitiveMcp.length ? html` · sensitive: ${inheritedGuard.sensitiveMcp.join(', ')}` : ''}</p>`}
    </div>
    <div class="flex flex-col gap-1.5">
      <span class="text-muted">Addresses <span class="text-faint">· the same person on each channel</span></span>
      ${ids.length > 0 && html`<div class="flex flex-wrap gap-1.5">${ids.map((i) => html`<span key=${i.channel + i.externalId} class="inline-flex items-center gap-1 rounded-full border border-line px-2 py-0.5 text-xs">
        <span class="text-muted">${channelName(i.channel)}</span><span class="font-mono">${identityText(i)}</span>
        <button type="button" aria-label=${'Remove ' + i.externalId} class="text-faint hover:text-bad" onClick=${() => setIds(ids.filter((x) => x !== i))}><${Icon} name="x" size=${12} /></button>
      </span>`)}</div>`}
      <div class="flex gap-2">
        <${Select} label="Channel" class="w-36 shrink-0" value=${channel} options=${CHANNELS} onChange=${setChannel} />
        <input class=${inputCls} value=${address} onInput=${(e) => setAddress(e.target.value)} onKeyDown=${(e) => { if (e.key === 'Enter') { e.preventDefault(); add(); } }}
          placeholder=${channel === 'whatsapp' ? '+62 812 3456 7890, or a JID such as 1234@lid' : 'Telegram user id, e.g. 123456789'} />
        <${Button} disabled=${!address.trim()} onClick=${add}>Add</${Button}>
      </div>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <${Button} kind="primary" busy=${busy} disabled=${!name.trim()} onClick=${save}>Save</${Button}>
      <${Button} kind="ghost" onClick=${onCancel}>Cancel</${Button}>
      <span class="flex-1"></span>
      ${onMerge && others.length > 0 && html`<${Select} label="Merge another contact into this one" class="w-56" value=${mergeFrom}
        options=${[{ value: '', text: 'Merge another into this…' }, ...others.filter((o) => o.policy !== 'owner').map((o) => ({ value: o.id, text: o.name }))]}
        onChange=${(v) => { setMergeFrom(''); if (v) onMerge(v); }} />`}
      ${onDelete && html`<${Button} kind="danger" onClick=${onDelete}>Delete</${Button}>`}
    </div>
  </div>`;
}

// Policies lists the access policies with their guard blocks. The
// built-ins are read-only; a custom policy's guard block edits here
// (its other grants ride along unchanged on save). A new policy starts
// from no grants and every checkpoint on.
function Policies({ policies = [], reload }) {
  const [open, setOpen] = useState('');
  const [adding, setAdding] = useState(false);
  return html`<${Section} title="Policies" hint="What each policy allows — and how the guard judges it. The built-ins cannot change."
    action=${!adding && html`<${Button} onClick=${() => setAdding(true)}><${Icon} name="plus" size=${14} /> New policy</${Button}>`}>
    ${adding && html`<${PolicyForm} onCancel=${() => setAdding(false)}
      onSave=${async (id, rules) => { await api.saveAccessPolicy(id, rules); toast('Policy saved.'); setAdding(false); reload(); }} />`}
    ${policies.length > 0 && html`<div class="rounded-xl border border-line bg-panel divide-y divide-line">
      ${policies.map((p) => {
        const key = p.value;
        const guard = guardValue(p.rules?.guard);
        return html`<div key=${key}>
          <button type="button" class="w-full flex items-center gap-3 px-4 py-2.5 text-left text-[13px] hover:bg-raised"
            aria-expanded=${open === key} onClick=${() => setOpen(open === key ? '' : key)}>
            <span class="flex-1 min-w-0">
              <span class="block truncate">${p.text}</span>
              <span class="block text-[11px] text-faint truncate">Guard: ${guardSummary(guard)}${guard.sensitiveMcp.length ? ` · sensitive: ${guard.sensitiveMcp.join(', ')}` : ''}</span>
            </span>
            <span class=${cx('text-[11px] px-1.5 py-0.5 rounded border', p.builtIn ? 'border-line text-muted' : 'border-accent text-accent')}>${p.builtIn ? 'built-in' : 'custom'}</span>
            <${Icon} name=${open === key ? 'chevronUp' : 'chevronDown'} size=${14} class="text-faint" />
          </button>
          ${open === key && html`<div class="px-4 pb-4 pt-1">
            ${p.builtIn
              ? html`<${GuardBlock} value=${guard} readOnly onChange=${() => {}} />`
              : html`<${PolicyForm} id=${p.value} rules=${p.rules || {}} onCancel=${() => setOpen('')}
                  onSave=${async (id, rules) => { await api.saveAccessPolicy(id, rules); toast('Policy saved.'); setOpen(''); reload(); }} />`}
          </div>`}
        </div>`;
      })}
    </div>`}
  </${Section}>`;
}

// PolicyForm edits one custom policy's guard block; saving sends the
// policy's full rules with the guard replaced. A new policy (no id)
// starts from no grants and every checkpoint on.
function PolicyForm({ id = '', rules = {}, onSave, onCancel }) {
  const [pid, setPid] = useState(id);
  const [guard, setGuard] = useState(() => (id ? guardValue(rules.guard) : { input: true, tool: true, reply: true, prompt: '', sensitiveMcp: [] }));
  const [busy, setBusy] = useState(false);
  const save = async () => {
    setBusy(true);
    try {
      const base = id
        ? { ...rules, guard }
        : { tools: [], mcpServers: [], folders: [], projects: [], runtimes: ['harness'], memoryScope: 'none', turnsPerDay: 0, guard };
      await onSave(pid.trim(), base);
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy(false);
  };
  return html`<div class="flex flex-col gap-3 text-[13px]">
    ${!id && html`<label class="flex flex-col gap-1.5"><span class="text-muted">Policy id</span>
      <input class=${inputCls} value=${pid} onInput=${(e) => setPid(e.target.value)} placeholder="e.g. family" /></label>`}
    <span class="text-muted">Guard</span>
    <${GuardBlock} value=${guard} onChange=${setGuard} />
    <div class="flex flex-wrap items-center gap-2">
      <${Button} kind="primary" busy=${busy} disabled=${!pid.trim()} onClick=${save}>Save</${Button}>
      <${Button} kind="ghost" onClick=${onCancel}>Cancel</${Button}>
    </div>
  </div>`;
}

function Groups({ groups, policies = [], reload }) {
  const ceilings = policies.filter((p) => p.value !== 'blocked');
  const [adding, setAdding] = useState(false);
  const [open, setOpen] = useState('');
  const remove = async (g) => {
    if (!(await askConfirm({ title: `Stop answering in ${g.name || 'this group'}?`, body: 'Messages in this group are turned away, even yours.', confirm: 'Remove', danger: true }))) return;
    try { await api.deleteContactGroup(g.channel, g.chatId); setOpen(''); reload(); } catch (e) { toast(errorText(e), 'error'); }
  };
  return html`<${Section} title="Groups" hint="Groups the assistant may answer in. Members who are contacts get their own policy, never more than the group's ceiling; the rest get the member rule. The group's persona and model serve the whole room."
    action=${!adding && html`<${Button} onClick=${() => setAdding(true)}><${Icon} name="plus" size=${14} /> Add group</${Button}>`}>
    ${adding && html`<${AddGroup} existing=${groups} onDone=${() => { setAdding(false); reload(); }} />`}
    ${groups.length > 0
      ? html`<div class="rounded-xl border border-line bg-panel divide-y divide-line">
          ${groups.map((g) => {
            const key = g.channel + g.chatId;
            return html`<div key=${key}>
              <button type="button" class="w-full flex items-center gap-3 px-4 py-2.5 text-left text-[13px] hover:bg-raised"
                aria-expanded=${open === key} onClick=${() => setOpen(open === key ? '' : key)}>
                <span class="flex-1 min-w-0">
                  <span class="block truncate">${g.name || 'Unnamed group'} <span class="text-faint">· ${channelName(g.channel)}</span></span>
                  ${!g.name && html`<span class="block text-[11px] text-faint truncate">${g.chatId} · its name shows with the group's next message</span>`}
                </span>
                <span class="text-[11px] px-1.5 py-0.5 rounded border border-line text-muted">${g.ceiling}</span>
                <${Icon} name=${open === key ? 'chevronUp' : 'chevronDown'} size=${14} class="text-faint" />
              </button>
              ${open === key && html`<div class="px-4 pb-4 pt-1">
                <${GroupForm} initial=${g} ceilings=${ceilings} policies=${policies}
                  onCancel=${() => setOpen('')}
                  onSave=${async (body) => { await api.saveContactGroup({ ...g, ...body }); toast('Saved.'); reload(); }}
                  onRemove=${() => remove(g)} />
              </div>`}
            </div>`;
          })}
        </div>`
      : !adding && html`<p class="text-xs text-faint">No groups: the assistant answers no group, yours included.</p>`}
  </${Section}>`;
}

// GroupForm edits one group: its ceiling, member rule, persona, and model.
// Saving sends the whole form. A refused save keeps what was typed.
function GroupForm({ initial, ceilings = [], policies = [], onSave, onCancel, onRemove }) {
  const [ceiling, setCeiling] = useState(initial.ceiling);
  const [memberDefault, setMemberDefault] = useState(initial.memberDefault);
  const [brief, setBrief] = useState(initial.brief || '');
  const [model, setModel] = useState(initial.model || {});
  const [guard, setGuard] = useState(() => (initial.guard ? { input: !!initial.guard.input, tool: !!initial.guard.tool, reply: !!initial.guard.reply } : { input: true, tool: true, reply: true }));
  const [busy, setBusy] = useState(false);
  const save = async () => {
    setBusy(true);
    try { await onSave({ ceiling, memberDefault, brief, model, guard }); } catch (e) { toast(errorText(e), 'error'); }
    setBusy(false);
  };
  const runtimes = policies.find((p) => p.value === ceiling)?.rules?.runtimes;
  return html`<div class="flex flex-col gap-3 text-[13px]">
    <div class="flex flex-wrap gap-3">
      <label class="flex flex-col gap-1.5"><span class="text-muted">Ceiling</span>
        <${Select} label=${'Ceiling for ' + (initial.name || 'this group')} class="w-40" value=${ceiling} options=${ceilings} onChange=${setCeiling} /></label>
      <label class="flex flex-col gap-1.5"><span class="text-muted">Members who are not contacts</span>
        <${Select} label=${'Members who are not contacts in ' + (initial.name || 'this group')} class="w-48" value=${memberDefault} options=${RULES} onChange=${setMemberDefault} /></label>
    </div>
    <label class="flex flex-col gap-1.5"><span class="text-muted">Group persona</span>
      <textarea class=${areaCls} rows="3" value=${brief} onInput=${(e) => setBrief(e.target.value)}
        placeholder="The team stand-up; concise, English, no small talk"></textarea>
      <span class="text-[11px] text-faint">How the assistant talks in this group — relation, language, register. Shapes tone only; grants nothing.</span></label>
    <${ServingModelPicker} value=${model} runtimes=${runtimes} onChange=${setModel} />
    <div class="flex flex-col gap-1.5">
      <span class="text-muted">Guard checks in this group</span>
      ${GUARD_CHECKS.map((c) => html`<div key=${c.key} class="flex items-center gap-2.5">
        <${Toggle} checked=${!!guard[c.key]} label=${c.label} onChange=${(v) => setGuard({ ...guard, [c.key]: v })} />
        <span>${c.label}</span>
      </div>`)}
      <span class="text-[11px] text-faint">In a group these replace each member's own toggles.</span>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <${Button} kind="primary" busy=${busy} onClick=${save}>Save</${Button}>
      <${Button} kind="ghost" onClick=${onCancel}>Cancel</${Button}>
      <span class="flex-1"></span>
      ${onRemove && html`<${Button} kind="danger" onClick=${onRemove}>Remove group</${Button}>`}
    </div>
  </div>`;
}

// AddGroup picks a WhatsApp group from those the account joined, or takes a
// Telegram group id.
function AddGroup({ existing, onDone }) {
  const [channel, setChannel] = useState('whatsapp');
  const [joined, setJoined] = useState({ status: 'idle', list: [], error: '' });
  const [chatId, setChatId] = useState('');
  const [memberDefault, setMemberDefault] = useState('refuse');
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (channel !== 'whatsapp') return;
    setJoined({ status: 'loading', list: [], error: '' });
    api.channelGroups('whatsapp')
      .then((r) => setJoined({ status: 'ready', list: r.data.filter((g) => !existing.some((x) => x.channel === 'whatsapp' && x.chatId === g.jid)), error: '' }))
      .catch((e) => setJoined({ status: 'error', list: [], error: errorText(e) }));
  }, [channel]);
  const add = async (id, name = '') => {
    setBusy(true);
    try { await api.saveContactGroup({ channel, chatId: id.trim(), name, ceiling: 'trusted', memberDefault }); toast('Group added.'); onDone(); }
    catch (e) { toast(errorText(e), 'error'); }
    setBusy(false);
  };
  return html`<div class="rounded-xl border border-accent bg-panel px-4 py-3 flex flex-col gap-3 text-[13px]">
    <div class="flex flex-wrap gap-2 items-center">
      <${Select} label="Channel" class="w-36" value=${channel} options=${CHANNELS} onChange=${setChannel} />
      <span class="text-muted">Members who are not contacts:</span>
      <${Select} label="Members who are not contacts" class="w-48" value=${memberDefault} options=${RULES} onChange=${setMemberDefault} />
      <span class="flex-1"></span>
      <${Button} kind="ghost" onClick=${onDone}>Cancel</${Button}>
    </div>
    ${channel === 'whatsapp' && html`
      ${joined.status === 'loading' && html`<div class="flex items-center gap-2 text-muted text-xs"><${Spinner} size=${12} /> Loading the groups this account joined…</div>`}
      ${joined.status === 'error' && html`<p class="text-xs text-bad">${joined.error}</p>`}
      ${joined.status === 'ready' && (joined.list.length
        ? html`<div class="rounded-lg border border-line divide-y divide-line max-h-56 overflow-y-auto">
            ${joined.list.map((g) => html`<div key=${g.jid} class="flex items-center gap-3 px-3 h-10">
              <span class="flex-1 min-w-0 truncate">${g.name || g.jid}</span>
              <span class="text-[11px] text-faint">${g.participants} members</span>
              <${Button} busy=${busy} onClick=${() => add(g.jid, g.name)}>Add</${Button}>
            </div>`)}
          </div>`
        : html`<p class="text-xs text-faint">Every group this account joined is already here.</p>`)}`}
    ${channel === 'telegram' && html`<div class="flex gap-2">
      <input class=${inputCls} value=${chatId} onInput=${(e) => setChatId(e.target.value)} placeholder="Group id, e.g. -1001234567890 (it shows under Waiting to be let in)" />
      <${Button} kind="primary" busy=${busy} disabled=${!chatId.trim()} onClick=${() => add(chatId)}>Add</${Button}>
    </div>`}
  </div>`;
}

function Strangers({ rules, reload }) {
  const save = async (channel, rule) => {
    try { await api.saveContactRule(channel, rule); reload(); } catch (e) { toast(errorText(e), 'error'); }
  };
  return html`<${Section} title="Strangers" hint="A direct chat from someone who is not a contact. Whoever is turned away waits above.">
    <div class="rounded-xl border border-line bg-panel divide-y divide-line">
      ${CHANNELS.map((c) => html`<div key=${c.value} class="flex items-center justify-between gap-4 px-4 py-2.5 text-[13px]">
        <span>${c.text}</span>
        <${Select} label=${c.text + ' strangers'} class="w-56" value=${rules[c.value]} options=${RULES} onChange=${(v) => save(c.value, v)} />
      </div>`)}
    </div>
  </${Section}>`;
}
