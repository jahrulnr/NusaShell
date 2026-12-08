// Settings → Contacts: who may talk to the assistant on WhatsApp and
// Telegram (ADR-0015). A contact is one person with their addresses on each
// channel and a policy; a group is a chat the assistant may answer in; a
// stranger's direct chat follows each channel's rule. Senders turned away
// wait here until they are added or dismissed.
import { html, useEffect, useState } from '/vendor/preact/htm-preact.mjs';
import { askConfirm, toast } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { Icon } from './icons.js';
import { cx, Button, ErrorBlock, Select, Spinner, relTime } from './ui.js';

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
      const [contacts, groups, requests, suggestions, wa, tg, policies] = await Promise.all([
        api.contacts(), api.contactGroups(), api.contactRequests(), api.contactSuggestions(),
        api.contactRule('whatsapp'), api.contactRule('telegram'), api.accessPolicies(),
      ]);
      setData({ status: 'ready', error: '', contacts: contacts.items, groups: groups.items, requests: requests.items,
        suggestions: suggestions.items, rules: { whatsapp: wa.unknownSender, telegram: tg.unknownSender },
        policies: policies.items.map(({ id }) => ({ value: id, text: POLICY_LABELS.get(id) || id })) });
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
      ${adding && html`<section class="rounded-xl border border-accent bg-panel px-4 py-3">
        <${ContactForm} initial=${adding} policies=${data.policies} onCancel=${() => setAdding(null)}
          onSave=${async (body) => { await api.createContact(body); toast('Contact added.'); setAdding(null); load(); }} />
      </section>`}
      <${Requests} items=${data.requests} reload=${load} onAdd=${(r) => setAdding({ name: r.name || '', policy: 'trusted', notes: '', identities: [{ channel: r.channel, externalId: r.externalId }] })} />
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
    try { await api.saveContactGroup({ channel: r.channel, chatId: r.chatId, name: '', ceiling: 'trusted', memberDefault: 'refuse' }); toast('Group added: only its members who are contacts are answered.'); reload(); }
    catch (e) { toast(errorText(e), 'error'); }
  };
  const dismiss = async (r) => {
    try { await api.dismissContactRequest(r.channel, r.externalId); reload(); } catch (e) { toast(errorText(e), 'error'); }
  };
  return html`<${Section} title="Waiting to be let in" hint="Senders the assistant turned away. Add one as a contact, or add the group they wrote in.">
    <div class="rounded-xl border border-line bg-panel divide-y divide-line">
      ${items.map((r) => html`<div key=${r.channel + r.externalId + r.chatId} class="flex items-center gap-3 px-4 py-2.5 text-[13px]">
        <div class="flex-1 min-w-0">
          <div class="truncate">${r.name || identityText(r)} <span class="text-faint">· ${channelName(r.channel)}${r.group ? ' · in a group' : ''}</span></div>
          <div class="text-[11px] text-faint font-mono truncate">${r.externalId}${r.group ? ` in ${r.chatId}` : ''} · ${r.count > 1 ? `${r.count} messages · ` : ''}${relTime(r.lastAt)}</div>
        </div>
        ${r.group && html`<${Button} onClick=${() => addGroup(r)}>Add group</${Button}>`}
        <${Button} onClick=${() => onAdd(r)}>Add contact</${Button}>
        <${Button} kind="ghost" onClick=${() => dismiss(r)}>Dismiss</${Button}>
      </div>`)}
    </div>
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

// ContactForm edits one contact; saving sends the whole form. A refused save
// keeps what was typed.
function ContactForm({ initial, others = [], policies = [], onSave, onCancel, onDelete, onMerge }) {
  const [name, setName] = useState(initial.name);
  const [policy, setPolicy] = useState(initial.policy);
  const [notes, setNotes] = useState(initial.notes || '');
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
  const save = async () => {
    setBusy(true);
    try { await onSave({ name: name.trim(), policy, notes, identities: ids }); } catch (e) { toast(errorText(e), 'error'); }
    setBusy(false);
  };
  return html`<div class="flex flex-col gap-3 text-[13px]">
    <div class="grid sm:grid-cols-2 gap-3">
      <label class="flex flex-col gap-1.5"><span class="text-muted">Name</span>
        <input class=${inputCls} value=${name} onInput=${(e) => setName(e.target.value)} placeholder="Ana" /></label>
      <div class="flex flex-col gap-1.5"><span class="text-muted">Policy</span>
        <${Select} label="Policy" value=${policy} options=${policies} onChange=${setPolicy} /></div>
    </div>
    <label class="flex flex-col gap-1.5"><span class="text-muted">Notes <span class="text-faint">· for you; the assistant does not read them yet</span></span>
      <textarea class=${areaCls} rows="2" value=${notes} onInput=${(e) => setNotes(e.target.value)}></textarea></label>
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

function Groups({ groups, policies = [], reload }) {
  const ceilings = policies.filter((p) => p.value !== 'blocked');
  const [adding, setAdding] = useState(false);
  const save = async (g, patch) => {
    try { await api.saveContactGroup({ ...g, ...patch }); reload(); } catch (e) { toast(errorText(e), 'error'); }
  };
  const remove = async (g) => {
    if (!(await askConfirm({ title: `Stop answering in ${g.name || g.chatId}?`, body: 'Messages in this group are turned away, even yours.', confirm: 'Remove', danger: true }))) return;
    try { await api.deleteContactGroup(g.channel, g.chatId); reload(); } catch (e) { toast(errorText(e), 'error'); }
  };
  return html`<${Section} title="Groups" hint="Groups the assistant may answer in. Members who are contacts get their own policy, never more than the group's ceiling; the rest get the member rule."
    action=${!adding && html`<${Button} onClick=${() => setAdding(true)}><${Icon} name="plus" size=${14} /> Add group</${Button}>`}>
    ${adding && html`<${AddGroup} existing=${groups} onDone=${() => { setAdding(false); reload(); }} />`}
    ${groups.length > 0
      ? html`<div class="rounded-xl border border-line bg-panel divide-y divide-line">
          ${groups.map((g) => html`<div key=${g.channel + g.chatId} class="flex flex-wrap items-center gap-3 px-4 py-2.5 text-[13px]">
            <div class="flex-1 min-w-40">
              <div class="truncate">${g.name || g.chatId} <span class="text-faint">· ${channelName(g.channel)}</span></div>
              <div class="text-[11px] text-faint font-mono truncate">${g.chatId}</div>
            </div>
            <${Select} label=${'Ceiling for ' + (g.name || g.chatId)} class="w-40" dense value=${g.ceiling} options=${ceilings} onChange=${(v) => save(g, { ceiling: v })} />
            <${Select} label=${'Members who are not contacts in ' + (g.name || g.chatId)} class="w-48" dense value=${g.memberDefault} options=${RULES} onChange=${(v) => save(g, { memberDefault: v })} />
            <button type="button" class="text-faint hover:text-bad" aria-label=${'Remove ' + (g.name || g.chatId)} onClick=${() => remove(g)}><${Icon} name="trash" size=${14} /></button>
          </div>`)}
        </div>`
      : !adding && html`<p class="text-xs text-faint">No groups: the assistant answers no group, yours included.</p>`}
  </${Section}>`;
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
