// Settings → Contacts is one directory of everybody the assistant can meet on
// WhatsApp and Telegram (ADR-0015 §1). The list is for scanning; every
// decision lives on an entry's own page. Visibility is not permission: the
// page renders the server's directory pages (`GET /api/contacts/directory`)
// as they are, and only the effect sentence for a draft is composed here — the one
// place client text may be computed, because it describes what is not saved
// yet.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { askConfirm, toast, useStore } from '../lib/store.js';
import { api, errorText } from '../lib/api.js';
import { useFreshness } from '../lib/freshness.js';
import { loadAgents, loadProviders } from '../lib/chat.js';
import { COMBO_PROVIDER } from '../lib/combos.js';
import { ACP_CONTACT_NOTICE, BROWSER_IDENTITY, EXEC_GUARD_ADVICE, GRANT_ABSENT, GRANT_EFFECT, GRANT_INERT, GRANT_MCP_RULE, GRANT_NO_PROMISE, GUARD_MATRIX_ACP, GUARD_MATRIX_PROVIDER, GUARD_OFF, GUARD_OFF_GRANTS } from '../lib/disclosures.js';
import { Icon } from './icons.js';
import { cx, Button, Card, Checkbox, ErrorBlock, Field, PageHeader, Select, Spinner, TextArea, TextInput, Toggle, relTime } from './ui.js';
import { EnhanceButton } from './enhance.js';

const CHANNELS = [{ value: 'whatsapp', text: 'WhatsApp' }, { value: 'telegram', text: 'Telegram' }];
// A People page always has a place for the owner. Before an owner contact exists
// that place opens this blank entry, which no server list holds.
export const OWNER_KEY = 'owner:new';
export const blankOwner = () => ({
  key: OWNER_KEY, kind: 'person', name: 'Owner', policy: 'owner', status: 'owner', recorded: false, configured: false,
  enabled: true, channels: [], identities: [], sources: [], health: [],
});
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
const RULE_LABEL = { refuse: 'Refuse', ask: 'Refuse and tell me', guest: 'Answer as a guest' };

// draftIdentities is the address set a save sends: the ones on the page plus
// what was typed in an empty channel field. Text that is no address has an
// empty id here, so the draft counts as changed and Save says what is wrong.
export function draftIdentities(draft) {
  return [
    ...draft.identities,
    ...Object.entries(draft.typed || {}).filter(([, v]) => v.trim())
      .map(([channel, v]) => ({ channel, externalId: channel === 'whatsapp' ? waIdentity(v) : v.trim() })),
  ];
}

// waIdentity turns what the owner typed for WhatsApp into a JID: a phone
// number with its country code becomes its number JID; a JID stays.
export function waIdentity(raw) {
  const v = raw.trim();
  if (v.includes('@')) return v.toLowerCase();
  const digits = v.replace(/[^0-9]/g, '');
  return digits ? `${digits}@s.whatsapp.net` : '';
}

export const identityText = (i) => (i.channel === 'whatsapp' && i.externalId.endsWith('@s.whatsapp.net')
  ? '+' + i.externalId.slice(0, -'@s.whatsapp.net'.length)
  : i.externalId);

// ── status and names ────────────────────────────────────────────────────

// TONES are the one place a status word's color is decided: the decision is
// the accent for the owner, green for an allowed person, amber for a guest,
// red for blocked, and grey for Off — never a health tone.
const TONES = {
  accent: { chip: 'border-accent text-accent', dot: 'bg-accent' },
  ok: { chip: 'border-ok text-ok', dot: 'bg-ok' },
  warn: { chip: 'border-warn text-warn', dot: 'bg-warn' },
  bad: { chip: 'border-bad text-bad', dot: 'bg-bad' },
  faint: { chip: 'border-line text-faint', dot: 'bg-faint' },
  muted: { chip: 'border-line text-muted', dot: 'bg-muted' },
};

const POLICY_STATUS = {
  owner: { label: 'Owner', tone: 'accent', reason: 'This is you.' },
  trusted: { label: 'Trusted', tone: 'ok', reason: 'A contact with the Trusted policy.' },
  guest: { label: 'Guest', tone: 'warn', reason: 'A contact with the Guest policy.' },
  blocked: { label: 'Blocked', tone: 'bad', reason: 'Blocked. Never answered — not in direct messages, not in any group.' },
  off: { label: 'Off', tone: 'faint', reason: 'Turned off; the record keeps its settings for when you turn it back on.' },
};

const GROUP_STATUS = {
  contacts_only: { label: 'Contacts only', tone: 'ok', reason: 'Only members who are your contacts are answered; unknown members follow the rule below.' },
  guests_allowed: { label: 'Guests allowed', tone: 'warn', reason: 'Unknown members are answered as guests, inside this group’s ceiling.' },
  off: { label: 'Off', tone: 'faint', reason: 'Nobody in this group is answered; its settings are kept.' },
  not_added: { label: 'Off', tone: 'faint', reason: 'No record — nobody in this group is answered.' },
};

// fallbackName never shows a raw address: an unnamed entry is named by its
// channel and kind, never by the id.
export function fallbackName(entry) {
  const ch = primaryChannel(entry) ? channelName(primaryChannel(entry)) + ' ' : '';
  return entry?.kind === 'group' ? `Unnamed ${ch}group` : `Unnamed ${ch}contact`;
}

// primaryChannel is the channel an entry belongs to: its first identity's,
// else the first channel any source named.
export const primaryChannel = (entry) => entry?.identities?.[0]?.channel || entry?.channels?.[0] || '';

export const entryName = (entry) => entry?.name || fallbackName(entry);

// offState is the one Off rule a person's status, sentence, and switches
// read. `addressed` are the channels the person has an address on, and `off`
// the ones among them they are Off on; a stored Off channel without an
// address is not in either. `full` is Off everywhere: the switch, or every
// addressed channel — the server's own word when no draft stands in.
function offState(entry, draft) {
  const from = draft || entry;
  const addressed = CHANNELS.map((c) => c.value).filter((c) => (from?.identities || []).some((i) => i.channel === c));
  const off = addressed.filter((c) => (from?.offChannels || []).includes(c));
  const full = !draft && entry?.recorded
    ? entry.status === 'off'
    : from?.enabled === false || (addressed.length > 0 && off.length === addressed.length);
  return { addressed, off, full, partly: !full && off.length > 0, names: off.map(channelName) };
}

// statusOf is the permission decision for an entry, with a draft's choices
// standing in when one exists. It is deliberately not derived from `health`.
export function statusOf(entry, draft, policies = []) {
  if (entry.kind === 'group') {
    const first = GROUP_STATUS[entry.status] || GROUP_STATUS.off;
    if (!draft) return { key: entry.status, ...first };
    if (draft.enabled === false) return { key: 'off', ...GROUP_STATUS.off };
    if (draft.recorded === false) return { key: 'not_added', ...GROUP_STATUS.not_added };
    if (draft.memberDefault === 'guest') return { key: 'guests_allowed', ...GROUP_STATUS.guests_allowed };
    return { key: 'contacts_only', ...GROUP_STATUS.contacts_only };
  }
  const { full, partly, names } = offState(entry, draft);
  const offOn = names.join(' and ');
  if (entry.recorded && (draft?.policy ?? entry.policy) === 'owner') {
    const owner = { key: 'owner', ...POLICY_STATUS.owner };
    if (full) return { key: 'off', label: 'Owner · Off', tone: 'faint', reason: 'This is you. The assistant isn’t answering your messages.' };
    if (partly) return { ...owner, label: `Owner · Off on ${offOn}`, reason: `This is you. Your messages on ${offOn} aren’t answered.` };
    return owner;
  }
  if (!entry.recorded && !draft) {
    // What happens if this person writes now: their channel's stranger rule.
    if (entry.status === 'guest') return { key: 'guest', ...POLICY_STATUS.guest, reason: `Not a contact — ${channelName(primaryChannel(entry))}’s stranger rule answers their direct messages as a Guest.` };
    return { key: 'off', ...POLICY_STATUS.off, reason: `Not a contact — ${channelName(primaryChannel(entry))}’s stranger rule doesn’t answer their direct messages.` };
  }
  const policy = draft?.policy ?? entry.policy;
  if (policy === 'blocked') return { key: 'blocked', ...POLICY_STATUS.blocked };
  if (full) return { key: 'off', ...POLICY_STATUS.off };
  const status = POLICY_STATUS[policy]
    ? { key: policy, ...POLICY_STATUS[policy] }
    : { key: 'custom', label: policyName(policies, policy), tone: 'muted', reason: `A contact with the ${policyName(policies, policy)} policy.` };
  if (partly) return { ...status, label: `${status.label} · Off on ${offOn}`, reason: `${status.reason} Off on ${offOn}.` };
  return status;
}

// HEALTH is the metadata badge vocabulary; each one explains itself on the
// detail page, and none of them is ever drawn like a status.
const HEALTH = {
  unnamed: { label: 'No name', why: 'No name is known for this address yet; it appears when the channel or you give one.' },
  lid_only: { label: 'LID only', why: 'WhatsApp only gave a private LID address; no phone number or name is known.' },
  duplicate: { label: 'Possible duplicate', why: 'Looks like the same person or group as another entry.' },
  not_joined: { label: 'Not joined', why: 'This group is no longer among the account’s joined groups.' },
  stale: { label: 'May be outdated', why: 'The channel isn’t reachable now, so this may be out of date.' },
  model_missing: { label: 'Model missing', why: 'The model chosen here is no longer offered; the Chat channels model answers instead.' },
};
export function healthChips(entry) {
  return (entry?.health || []).filter((h) => HEALTH[h]).map((h) => ({ key: h, ...HEALTH[h] }));
}

// effectSentence is the security effect of the DRAFT, in the owner's words —
// the one sentence a decision page opens with. Marked nouns carry ** so the
// renderer can emphasise them without a Markdown pass.
export function effectSentence(kind, entry, draft, coverage = []) {
  if (kind === 'group' || entry?.kind === 'group') {
    if (!draft || draft.recorded === false) {
      return 'Not added. Nobody in this group is answered. Adding it never lets anyone in by itself — each member still needs rights of their own or the group’s guest setting.';
    }
    if (draft.enabled === false) return 'Turned off. Nobody in this group is answered. Its settings are kept for when you turn it back on.';
    const ceiling = policyShort(draft.ceiling);
    if (draft.memberDefault === 'guest') {
      return `Members who are your contacts are answered with their own rights, capped by **${ceiling}**. Unknown members are answered as **Guests**.`;
    }
    const told = draft.memberDefault === 'ask' ? ' You’re told when one writes.' : '';
    return `Only members who are your contacts are answered — each with their own rights, capped by this group’s ceiling (**${ceiling}**). Unknown members are **refused**.${told}`;
  }
  const channel = channelName(primaryChannel(entry));
  const rule = coverage.find((c) => c.channel === primaryChannel(entry))?.strangerRule || 'refuse';
  if (!entry?.recorded && !draft) {
    if (rule === 'guest') return `Not a contact. ${channel}’s stranger rule answers their direct messages as a **Guest**.`;
    return `Not a contact. Their direct messages aren’t answered (${channel}’s stranger rule: ${RULE_LABEL[rule] || 'Refuse'}).`;
  }
  // A new contact's draft reads the same way: what saving would do.
  const policy = draft?.policy ?? entry?.policy;
  if (policy === 'blocked') return POLICY_STATUS.blocked.reason;
  const { full, partly, names } = offState(entry, draft);
  const offOn = names.map((n) => `**${n}**`).join(' and ');
  if (policy === 'owner') {
    const ids = draft ? draftIdentities(draft) : (entry?.identities || []);
    if (!ids.some((i) => i.externalId)) return 'You have no address here yet. Until you add one, your own messages are treated like a stranger’s.';
    if (full) return 'Turned off. The assistant doesn’t answer your messages on any channel. In a group that allows guests you speak as a guest. Your settings are kept for when you turn it back on.';
    if (partly) return `This is you. You can use everything here, except on ${offOn}, where your messages aren’t answered.`;
    return 'This is you. You can use everything here.';
  }
  if (full) {
    return 'Turned off. Their direct messages aren’t answered. In a group that allows guests they speak as a guest, like anyone who isn’t a contact. Their settings are kept for when you turn them back on.';
  }
  return `This person can write direct messages as **${policyShort(policy)}**${partly ? `, but not on ${offOn}, where they’re turned off` : ''}. In groups, the group’s ceiling still applies.`;
}

const policyShort = (id) => (POLICY_LABELS.get(id) || id || '').replace(' — you', '').replace(' — never answered', '');

// emph renders the **marked** nouns of an effect sentence as emphasis. The
// text itself is never Markdown-parsed.
export function emph(text) {
  return String(text || '').split(/\*\*(.+?)\*\*/g).filter((s) => s !== '').map((part, i) => (i % 2 ? html`<strong key=${i} class="font-semibold text-fg">${part}</strong>` : part));
}

// ── drafts ──────────────────────────────────────────────────────────────
// A draft is a decision in progress. It lives here, keyed by entry, so
// leaving the page, the tab, or the detail never loses typed text; only
// Discard (or a save) throws it away.
const drafts = new Map();
// draftBases freezes the record a draft opened with: a quiet refresh can
// replace the live record under an open editor, but the draft's diffs and
// its save's updatedAt must keep describing what the owner saw — a remote
// change still answers 409 instead of silently overwriting.
const draftBases = new Map();
// resetDrafts forgets every draft — a test's fresh page load; the app never
// calls it, because nothing but Discard or a save throws a draft away.
export const resetDrafts = () => { drafts.clear(); draftBases.clear(); };
const draftOf = (key) => drafts.get(key) || null;
const dropDraft = (key) => { drafts.delete(key); draftBases.delete(key); };
// draftBase is the record a draft's math reads: the frozen one while a
// draft exists, the live record while none does.
const draftBase = (key, live) => draftBases.get(key) || live;

// rebaseDraft is the owner's "Reload latest" after a 409: the draft's
// fields the owner moved keep their values, every other field takes the
// freshly landed record's, and the frozen base becomes that record — so
// the next save stamps the new updatedAt instead of conflicting again.
// It answers whether a rebase happened; a missing fresh record or no
// draft leaves everything as it was.
const rebaseDraft = (entry, fresh) => {
  const key = entry.key;
  const draft = drafts.get(key);
  const oldBase = draftBases.get(key);
  if (!draft || !oldBase || !fresh || fresh === oldBase) return false;
  const oldInit = initialDraft(entry, oldBase);
  const freshInit = initialDraft(entry, fresh);
  const next = { ...draft };
  for (const k of Object.keys(next)) {
    if (k in freshInit && sig(draft[k]) === sig(oldInit[k])) next[k] = freshInit[k];
  }
  drafts.set(key, next);
  draftBases.set(key, fresh);
  return true;
};

function initialDraft(entry, record) {
  if (entry.kind === 'group') {
    return {
      kind: 'group', recorded: entry.recorded, channel: entry.channels[0] || '', chatId: entry.chatId || '',
      name: record?.name ?? entry.name, brief: record?.brief || '', model: record?.model || {},
      ceiling: record?.ceiling || entry.ceiling || 'guest',
      memberDefault: record?.memberDefault || entry.memberDefault || 'refuse',
      guard: record?.guard ? { input: !!record.guard.input, tool: !!record.guard.tool, reply: !!record.guard.reply } : { input: false, tool: false, reply: false },
      enabled: record ? record.enabled !== false : entry.recorded ? entry.enabled : true,
    };
  }
  if (entry.recorded && record) {
    return {
      kind: 'person', recorded: true, contactId: record.id, name: record.name, policy: record.policy,
      enabled: record.enabled !== false, offChannels: [...(record.offChannels || [])].sort(), notes: record.notes || '', brief: record.brief || '', model: record.model || {},
      identities: record.identities || [], typed: {},
      override: record.accessOverride || {},
      overrideTools: record.accessOverride?.tools ?? null,
      guardOn: !!record.accessOverride?.guard,
      guard: guardValue(record.accessOverride?.guard),
    };
  }
  return {
    kind: 'person', recorded: false, name: entry.name || '', policy: entry.policy === 'owner' ? 'owner' : 'guest', enabled: true, offChannels: [],
    notes: '', brief: '', model: {}, typed: {},
    identities: entry.identities?.length ? entry.identities : entry.externalId ? [{ channel: entry.channels[0], externalId: entry.externalId }] : [],
    override: {}, overrideTools: null, guardOn: false, guard: guardValue(null),
  };
}

const sig = (v) => JSON.stringify(v);

// dirty reports whether the draft differs from what the entry holds — the
// save bar, the row's Draft chip, and the request body all read this.
export function dirty(entry, record, draft) {
  return !!draft && sig(draft) !== sig(initialDraft(entry, record));
}

// personBody is the ONE PATCH a person save sends: only the fields that moved,
// plus the updatedAt the editor opened. A new contact sends the same shape as
// a create.
export function personBody(entry, record, draft) {
  const base = initialDraft(entry, record);
  if (!draft.recorded) {
    const body = { name: draft.name.trim(), policy: draft.policy, enabled: draft.enabled, identities: draftIdentities(draft) };
    if (draft.offChannels.length) body.offChannels = draft.offChannels;
    if (draft.notes) body.notes = draft.notes;
    if (draft.brief) body.brief = draft.brief;
    if (!isEmptyModel(draft.model)) body.model = draft.model;
    // An explicitly edited guard override or tool list rides the create
    // (#126, #209): the endpoint accepts accessOverride, and dropping it
    // here would lose the edit the controls just made.
    if (draft.guardOn || draft.overrideTools != null) {
      body.accessOverride = {};
      if (draft.guardOn) body.accessOverride.guard = draft.guard;
      if (draft.overrideTools != null) body.accessOverride.tools = draft.overrideTools;
    }
    if (body.policy === 'blocked') body.policy = 'blocked';
    return { create: true, body };
  }
  const body = {};
  if (draft.name !== base.name) body.name = draft.name.trim();
  if (draft.notes !== base.notes) body.notes = draft.notes;
  if (draft.brief !== base.brief) body.brief = draft.brief;
  if (sig(draft.model) !== sig(base.model)) body.model = draft.model;
  if (sig(draftIdentities(draft)) !== sig(draftIdentities(base))) body.identities = draftIdentities(draft);
  if (draft.policy !== base.policy) body.policy = draft.policy;
  if (draft.enabled !== base.enabled) body.enabled = draft.enabled;
  if (sig(draft.offChannels) !== sig(base.offChannels)) body.offChannels = draft.offChannels;
  const toolsMoved = sig(draft.overrideTools ?? null) !== sig(base.overrideTools ?? null);
  if (draft.guardOn !== base.guardOn || (draft.guardOn && sig(draft.guard) !== sig(base.guard)) || toolsMoved) {
    // The override is replaced whole, so every field this page does not edit
    // rides along from the record.
    const override = { ...(record.accessOverride || {}) };
    if (draft.guardOn) override.guard = draft.guard;
    else delete override.guard;
    if (draft.overrideTools != null) override.tools = draft.overrideTools;
    else delete override.tools;
    body.accessOverride = override;
  }
  if (record.updatedAt) body.expectUpdatedAt = record.updatedAt;
  return { create: false, body };
}

// groupBody is the PUT a group save sends: the whole record (a group save is
// a full replace), with the stamp when one is stored.
export function groupBody(record, draft) {
  const body = {
    channel: draft.channel, chatId: draft.chatId, name: draft.name.trim(), brief: draft.brief, model: draft.model,
    ceiling: draft.ceiling, memberDefault: draft.memberDefault, guard: draft.guard, enabled: draft.enabled,
  };
  if (record?.updatedAt) body.expectUpdatedAt = record.updatedAt;
  return body;
}

const isEmptyModel = (m) => !m || (!m.agent && !m.provider);

// ── page ────────────────────────────────────────────────────────────────

const PAGE = 50;
const KIND_OF_TAB = { people: 'person', groups: 'group' };
const emptyList = () => ({ items: [], next: '', matched: 0, status: 'idle', error: '', more: 'idle', stale: false });

// pageSnapshot is the one-slot memory of the last visit: unmounting writes
// it, the next mount renders it at once and refreshes the shown kind
// quietly. resetContactsSnapshot is a test's fresh page load.
let pageSnapshot = null;
export const resetContactsSnapshot = () => { pageSnapshot = null; };

export function Contacts() {
  const snap = pageSnapshot;
  pageSnapshot = null;
  const [data, setData] = useState(snap
    ? { status: 'ready', error: '', groups: [], policies: [], rules: {}, guardAssigned: false, chatModel: null }
    : { status: 'loading', error: '' });
  const [, bump] = useState(0);
  // The lists' own state lives here per kind, so coming back from a detail
  // restores the search, the filter, and the loaded pages without a refetch.
  const [search, setSearch] = useState(snap?.search || { person: '', group: '' });
  const [filter, setFilter] = useState(snap?.filter || { person: 'all', group: 'all' });
  const [tab, setTab] = useState(snap?.tab || 'people');
  const [open, setOpen] = useState(null); // { key, entry? } — entry is the row's, until the entry page answers
  const initialLists = useRef(null);
  if (initialLists.current === null) {
    const base = { person: emptyList(), group: emptyList() };
    if (snap?.lists) {
      for (const k of ['person', 'group']) {
        const s = snap.lists[k];
        if (s) base[k] = { ...emptyList(), items: s.items || [], next: s.next || '', matched: s.matched ?? (s.items || []).length, status: 'ready' };
      }
    }
    initialLists.current = base;
  }
  const listsRef = useRef(initialLists.current);
  const [lists, setListsState] = useState(listsRef.current);
  const [counts, setCounts] = useState(snap?.counts ?? null);
  const [coverage, setCoverage] = useState(snap?.coverage || []);
  const [owner, setOwner] = useState(snap?.owner);
  const [detailSeq, setDetailSeq] = useState(0);
  const page = useRef(null);
  const scroller = useRef(null);
  const scrollAt = useRef(0);
  const sentinel = useRef(null);
  const sentinelSeen = useRef(false);
  // What the server is asked: the applied query per kind, read by every
  // fetch so a page never mixes two searches.
  const queryRef = useRef({
    person: { q: snap?.search?.person || '', filter: snap?.filter?.person || 'all' },
    group: { q: snap?.search?.group || '', filter: snap?.filter?.group || 'all' },
  });
  const inflight = useRef({ person: null, group: null });
  const seq = useRef({ person: 0, group: 0 });
  const timers = useRef({});
  // Contact records are read one at a time — never as a list: the opened
  // entry and rows carrying a draft. recordsRef is the per-visit cache;
  // recordState tracks each id's read so Detail can tell loading from a
  // failure. reload() clears both.
  const recordsRef = useRef(new Map());
  const recordState = useRef(new Map());
  // live mirrors the render's state for the unmount snapshot; snapScroll
  // tracks the scroller for it alone — scrollAt stays openEntry's frozen
  // list position, which back() restores.
  const live = useRef({});
  const snapScroll = useRef(0);
  live.current = { tab, search, filter, counts, coverage, owner };

  // setList is the one writer of a kind's list state; listsRef mirrors it
  // synchronously so guards (loadMore, the tab effect) never read a stale
  // frame behind a state update still in flight.
  const setList = (kind, patch) => {
    listsRef.current = { ...listsRef.current, [kind]: { ...listsRef.current[kind], ...patch } };
    setListsState(listsRef.current);
  };

  const loadSeq = useRef(0);
  const dataRef = useRef(data);
  dataRef.current = data;
  const load = async (quiet = false) => {
    const my = ++loadSeq.current;
    try {
      const [groups, policies, settings, wa, tg] = await Promise.all([
        api.contactGroups(), api.accessPolicies(),
        api.settings().catch(() => null), api.contactRule('whatsapp'), api.contactRule('telegram'),
      ]);
      if (my !== loadSeq.current) return;
      setData({
        status: 'ready', error: '',
        groups: groups.items || [],
        policies: (policies.items || []).map(({ id, builtIn, rules }) => ({ value: id, text: POLICY_LABELS.get(id) || id, builtIn: !!builtIn, rules })),
        guardAssigned: !!(settings?.models?.guard?.provider && settings?.models?.guard?.model),
        // null means the settings read failed; {} is the known automatic
        // default. The model pickers need the difference: an unavailable
        // settings doc must not guess what the Chat channels model resolves to.
        chatModel: settings ? settings.models?.chat ?? {} : null,
        rules: { whatsapp: wa.unknownSender, telegram: tg.unknownSender },
      });
    } catch (e) {
      if (my !== loadSeq.current) return;
      // A quiet read keeps the page data it had — but one that supersedes
      // a read nobody has seen the answer of is not quiet, so its failure
      // still shows rather than leaving a skeleton forever.
      if (quiet && dataRef.current.status === 'ready') return;
      setData((d) => (d.status === 'ready' ? { ...d, error: errorText(e) } : { status: 'error', error: errorText(e) }));
    }
  };
  useEffect(() => { load(); }, []);
  useEffect(() => () => { for (const k in timers.current) clearTimeout(timers.current[k]); }, []);
  // The scroller's position is the snapshot's scrollTop; snapScroll tracks
  // it on its own so back()'s frozen list position is untouched.
  useEffect(() => {
    const el = page.current?.closest?.('.overflow-y-auto');
    if (!el || typeof el.addEventListener !== 'function') return;
    const onScroll = () => { snapScroll.current = el.scrollTop; };
    el.addEventListener('scroll', onScroll, { passive: true });
    return () => el.removeEventListener('scroll', onScroll);
  }, []);
  // Unmount writes the one-slot snapshot the next mount restores from.
  useEffect(() => () => {
    const pick = (s) => ({ items: s.items, next: s.next, matched: s.matched });
    const lv = live.current;
    pageSnapshot = {
      tab: lv.tab, search: lv.search, filter: lv.filter,
      lists: { person: pick(listsRef.current.person), group: pick(listsRef.current.group) },
      counts: lv.counts, coverage: lv.coverage, owner: lv.owner,
      scrollTop: snapScroll.current,
    };
  }, []);
  // A returning visit renders the snapshot at once (the state above), puts
  // the scroller back after first paint — the same lookup openEntry uses —
  // and quietly refreshes the shown kind deep enough to keep its rows; the
  // other kind is stale for its next showing, as reload() marks it.
  useEffect(() => {
    if (!snap) return;
    const el = page.current?.closest?.('.overflow-y-auto');
    if (el && snap.scrollTop) requestAnimationFrame(() => { el.scrollTop = snap.scrollTop; });
    const kind = KIND_OF_TAB[snap.tab];
    if (!kind) return;
    const s = listsRef.current[kind];
    fetchFirst(kind, Math.min(200, Math.max(PAGE, s.items.length)), true);
    setList(kind === 'person' ? 'group' : 'person', { stale: true });
  }, []);
  // A draft is unsaved work: closing the tab asks first.
  useEffect(() => {
    const guard = (e) => { if (drafts.size) { e.preventDefault(); e.returnValue = ''; } };
    window.addEventListener('beforeunload', guard);
    return () => window.removeEventListener('beforeunload', guard);
  }, []);

  // fetchFirst (re)reads a kind's first page under the applied query and
  // resolves when the answer has landed or dropped. keep holds the loaded
  // rows on screen while the fresh page lands — a mutation refetch and a
  // notice refresh use it so scroll depth survives; with more rows loaded
  // than the page carries, the fresh page replaces the head it covers and
  // the held tail stays, minus duplicates, under its own cursor — the same
  // merge refreshHead applies in lib/paged.js. A new search or filter
  // resets the list.
  const fetchFirst = (kind, limit = PAGE, keep = false) => {
    inflight.current[kind]?.abort();
    const ctrl = new AbortController();
    inflight.current[kind] = ctrl;
    const my = ++seq.current[kind];
    const { q, filter: f } = queryRef.current[kind];
    const params = { kind, limit };
    const needle = (q || '').trim();
    if (needle) params.q = needle;
    if (f && f !== 'all') params.filter = f;
    setList(kind, keep
      ? { status: 'loading', error: '', more: 'idle', stale: false }
      : { items: [], next: '', matched: 0, status: 'loading', error: '', more: 'idle', stale: false });
    const settle = () => { if (inflight.current[kind] === ctrl) inflight.current[kind] = null; };
    return api.contactsDirectory(params, ctrl.signal)
      .then((page) => {
        settle();
        if (my !== seq.current[kind] || ctrl.signal.aborted) return;
        const fresh = page.items || [];
        const cur = listsRef.current[kind];
        let items = fresh, next = page.next || '', matched = page.matched || 0;
        if (keep && cur.items.length) {
          // refreshHead's merge, append side: the head range reaches to
          // the last held row the page still carries; held rows inside it
          // are replaced or dropped, rows beyond it kept, and page rows
          // nobody holds join the head. No shared key means the result set
          // moved, so the page stands alone.
          const pageByKey = new Map(fresh.map((e) => [e.key, e]));
          const heldKeys = new Set(cur.items.map((e) => e.key));
          let boundary = -1;
          for (let i = cur.items.length - 1; i >= 0; i--) {
            if (pageByKey.has(cur.items[i].key)) { boundary = i; break; }
          }
          if (boundary >= 0) {
            const merged = [];
            for (let i = 0; i < cur.items.length; i++) {
              if (i > boundary) { merged.push(cur.items[i]); continue; }
              const f2 = pageByKey.get(cur.items[i].key);
              if (f2) merged.push(f2);
            }
            items = [...fresh.filter((e) => !heldKeys.has(e.key)), ...merged];
            next = cur.next || '';
            matched = page.matched ?? cur.matched;
          }
        }
        setList(kind, { items, next, matched, status: 'ready', error: '', more: 'idle', stale: false });
        if (kind === 'person') setOwner(page.owner ?? null);
        setCounts(page.counts || null);
        setCoverage(page.coverage || []);
      })
      .catch((e) => {
        settle();
        if (my !== seq.current[kind] || ctrl.signal.aborted) return;
        setList(kind, { status: 'error', error: errorText(e) });
      });
  };

  // loadMore appends the page after the cursor, deduped by key. It carries
  // the same query and filter as the first page — the cursor only has
  // meaning inside that result set.
  const loadMore = (kind) => {
    const s = listsRef.current[kind];
    if (!s.next || s.more === 'loading' || s.status === 'loading') return;
    const cursor = s.next;
    const my = seq.current[kind];
    const { q, filter: f } = queryRef.current[kind];
    const params = { kind, cursor, limit: PAGE };
    const needle = (q || '').trim();
    if (needle) params.q = needle;
    if (f && f !== 'all') params.filter = f;
    setList(kind, { more: 'loading' });
    api.contactsDirectory(params)
      .then((page) => {
        if (my !== seq.current[kind]) return;
        const cur = listsRef.current[kind];
        const seen = new Set(cur.items.map((e) => e.key));
        setList(kind, {
          items: [...cur.items, ...(page.items || []).filter((e) => !seen.has(e.key))],
          next: page.next || '',
          matched: page.matched ?? cur.matched,
          more: 'idle',
        });
        if (kind === 'person') setOwner(page.owner ?? null);
        setCounts(page.counts || null);
        setCoverage(page.coverage || []);
      })
      .catch(() => {
        if (my !== seq.current[kind]) return;
        setList(kind, { more: 'error' });
      });
  };

  // A kind's first page loads the first time its tab shows, and again when a
  // mutation marked it stale; groups wait for their tab so the people page
  // is the only directory read on mount.
  useEffect(() => {
    const kind = KIND_OF_TAB[tab];
    if (!kind) return;
    const s = lists[kind];
    if (s.status === 'idle' || s.stale) fetchFirst(kind, PAGE, s.items.length > 0);
  }, [tab, lists]);

  // The sentinel after the list asks for the next page before it scrolls
  // into view; without IntersectionObserver (node tests) the Load more
  // button is the way. The deps are the moments EntryList (and so the
  // sentinel) remounts — a tab switch, a detail opening or closing, the
  // records landing — not every appended page, which keeps the same node.
  useEffect(() => {
    const el = sentinel.current;
    if (!el || typeof IntersectionObserver === 'undefined') return;
    const io = new IntersectionObserver((entries) => {
      sentinelSeen.current = entries.some((e) => e.isIntersecting);
      if (!sentinelSeen.current) return;
      const kind = KIND_OF_TAB[tab];
      if (kind) loadMore(kind);
    }, { root: page.current?.closest?.('.overflow-y-auto') || null, rootMargin: '600px' });
    io.observe(el);
    return () => { sentinelSeen.current = false; io.disconnect(); };
  }, [tab, open, data.status]);

  // A page that lands with the sentinel still in view (a short page, or the
  // scroll anchor holding the bottom after a filter) crosses no threshold, so
  // the observer stays quiet; continue from here instead.
  useEffect(() => {
    const kind = KIND_OF_TAB[tab];
    if (!kind || !sentinelSeen.current) return;
    const s = lists[kind];
    if (s.status === 'ready' && s.more === 'idle' && s.next) loadMore(kind);
  }, [tab, lists]);

  const openEntry = (entry) => {
    const el = page.current?.closest?.('.overflow-y-auto');
    scroller.current = el || null;
    scrollAt.current = el?.scrollTop || 0;
    setOpen({ key: entry.key, entry });
  };
  const openKey = (key) => setOpen({ key });
  const back = () => {
    setOpen(null);
    bump((n) => n + 1);
    const el = scroller.current;
    if (el) requestAnimationFrame(() => { el.scrollTop = scrollAt.current; });
  };

  const onSearch = (kind, v) => {
    setSearch((s) => ({ ...s, [kind]: v }));
    queryRef.current[kind].q = v;
    clearTimeout(timers.current[kind]);
    timers.current[kind] = setTimeout(() => fetchFirst(kind), 250);
  };
  const onFilter = (kind, v) => {
    setFilter((f) => ({ ...f, [kind]: v }));
    queryRef.current[kind].filter = v;
    clearTimeout(timers.current[kind]);
    fetchFirst(kind);
  };

  // requestRecord reads one contact record. force re-reads after a failure
  // (Detail's Retry); without it an id is read once — a landing record or an
  // in-flight read answers every later ask.
  const requestRecord = (cid, force = false) => {
    if (!cid) return;
    const st = recordState.current.get(cid);
    if (st?.status === 'loading' || st?.status === 'ready' || (st && !force)) return;
    recordState.current.set(cid, { status: 'loading' });
    bump((n) => n + 1);
    api.contact(cid).then((rec) => {
      recordsRef.current.set(cid, rec);
      recordState.current.set(cid, { status: 'ready' });
      bump((n) => n + 1);
    }).catch((e) => {
      recordState.current.set(cid, { status: 'error', error: errorText(e) });
      bump((n) => n + 1);
    });
  };
  const recordStateOf = (entry) => (entry?.kind === 'person' && entry.contactId
    ? recordState.current.get(entry.contactId) : undefined);

  // The reads a page owes: the opened entry's record, and the record of any
  // row carrying a draft (dirty() needs it to compare). Rows with neither
  // trigger nothing. The scan runs every render; requestRecord dedupes.
  useEffect(() => {
    for (const kind of ['person', 'group']) {
      for (const e of listsRef.current[kind].items) {
        if (e?.kind === 'person' && e.contactId && draftOf(e.key)) requestRecord(e.contactId);
      }
    }
    const oe = open?.entry;
    if (oe?.kind === 'person' && oe.contactId) requestRecord(oe.contactId);
    const ow = owner;
    if (ow?.kind === 'person' && ow.contactId && draftOf(ow.key)) requestRecord(ow.contactId);
  });

  // After any mutation the records reload, the open entry refetches, the
  // current tab's first page comes back deep enough to keep the loaded
  // rows, and the other kind is marked stale for its next showing.
  const reload = async () => {
    recordsRef.current = new Map();
    recordState.current = new Map();
    await load();
    setDetailSeq((n) => n + 1);
    const kind = KIND_OF_TAB[tab];
    if (kind) {
      fetchFirst(kind, Math.min(200, Math.max(PAGE, listsRef.current[kind].items.length)), true);
      setList(kind === 'person' ? 'group' : 'person', { stale: true });
    } else {
      setList('person', { stale: true });
      setList('group', { stale: true });
    }
  };

  // pendingKind is the one-queued slot refreshKind leaves while a read is
  // in flight: a burst of notices collapses into at most one running read
  // plus one queued, never a pile of them.
  const pendingKind = useRef({ person: false, group: false });
  // refreshKind quietly re-reads a kind's head for a notice — deep enough
  // to keep a loaded tail — exactly like reload()'s list half but with no
  // skeleton and no lost scroll.
  const refreshKind = (kind) => {
    if (inflight.current[kind]) { pendingKind.current[kind] = true; return; }
    const limit = Math.min(200, Math.max(PAGE, listsRef.current[kind].items.length));
    void fetchFirst(kind, limit, true).then(() => {
      if (!pendingKind.current[kind]) return;
      pendingKind.current[kind] = false;
      refreshKind(kind);
    });
  };
  // refreshRecord quietly re-reads one record the screen already shows:
  // the old one stays until the fresh lands, and a failed read keeps it —
  // a notice never flashes the detail's spinner or an error over held
  // data. Records not yet 'ready' are left to requestRecord's own reads.
  // recordReads is the one-running-plus-one-queued rule refreshKind
  // already keeps: a notice during a read queues exactly one more, since
  // the running read may predate the write that notice announced.
  const recordReads = useRef(new Map());
  const refreshRecord = (cid) => {
    if (!cid) return;
    if (recordState.current.get(cid)?.status !== 'ready') return;
    const slot = recordReads.current.get(cid) || { busy: false, queued: false };
    recordReads.current.set(cid, slot);
    if (slot.busy) { slot.queued = true; return; }
    slot.busy = true;
    const run = () => {
      // reload() swaps both maps; an answer read before the swap must not
      // land in the fresh ones — the reload's own reads decide instead.
      const map = recordsRef.current;
      const state = recordState.current;
      api.contact(cid).then((rec) => {
        if (recordsRef.current !== map || recordState.current !== state) return;
        map.set(cid, rec);
        state.set(cid, { status: 'ready' });
        bump((n) => n + 1);
      }).catch(() => {}).finally(() => {
        slot.busy = false;
        if (slot.queued) { slot.queued = false; run(); }
        else recordReads.current.delete(cid);
      });
    };
    run();
  };
  // contact and setting notices nudge quiet re-reads: the page data, the
  // shown kind's head, the other kind marked stale — reload()'s shape —
  // plus the records on screen. Drafts, scroll, filters, and the open
  // editor all stay.
  useFreshness(['contact', 'setting'], () => {
    void load(true);
    const kind = KIND_OF_TAB[tab];
    if (kind) {
      refreshKind(kind);
      setList(kind === 'person' ? 'group' : 'person', { stale: true });
    } else {
      setList('person', { stale: true });
      setList('group', { stale: true });
    }
    const cids = new Set();
    const oe = open?.entry;
    if (oe?.kind === 'person' && oe.contactId) cids.add(oe.contactId);
    const ow = owner;
    if (ow?.kind === 'person' && ow.contactId && draftOf(ow.key)) cids.add(ow.contactId);
    for (const k of ['person', 'group']) {
      for (const e of listsRef.current[k].items) {
        if (e?.kind === 'person' && e.contactId && draftOf(e.key)) cids.add(e.contactId);
      }
    }
    for (const cid of cids) refreshRecord(cid);
  });

  const recordOf = (entry) => (entry?.kind === 'group'
    ? data.groups?.find((g) => g.channel === entry.channels?.[0] && g.chatId === entry.chatId)
    : recordsRef.current.get(entry?.contactId));

  return html`<div ref=${page}>
    ${!open && html`<${PageHeader} title="Contacts" desc="Everyone NusaShell can see on WhatsApp and Telegram. Seeing someone here never lets them in — only what you set on their page does." />`}
    <div class="flex flex-col gap-5">
    ${data.status === 'loading' && html`<div class="flex flex-col gap-2" aria-busy="true">
      ${[1, 2, 3, 4].map((i) => html`<div key=${i} class="skeleton h-14 rounded-xl"></div>`)}
    </div>`}
    ${data.status === 'error' && html`<${ErrorBlock} title="Could not load contacts" message=${data.error} onRetry=${reload} />`}
    ${data.status === 'ready' && html`
      ${data.error && html`<${ErrorBlock} title="Could not refresh contacts" message=${data.error} onRetry=${load} />`}
      ${!data.guardAssigned && data.policies.some((p) => p.value !== 'owner' && guardOn(p.rules?.guard)) && html`<div class="rounded-xl border border-warn/40 bg-warn/10 px-4 py-3 text-sm flex items-center gap-3">
        <${Icon} name="shield" size=${16} class="text-warn shrink-0" />
        <p class="flex-1 min-w-0">No guard model is assigned, so every guarded checkpoint denies. Assign one in Settings → Models.</p>
        <${Button} onClick=${() => { location.hash = '#/settings/models'; }}>Open Models</${Button}>
      </div>`}
      ${!open && html`<${Coverage} coverage=${coverage} rules=${data.rules} reload=${reload} />`}
      ${!open && html`<div role="tablist" aria-label="Contacts" class="flex gap-1 border-b border-line">
        ${[['people', counts ? `People (${counts.people})` : 'People'], ['groups', counts ? `Groups (${counts.groups})` : 'Groups'], ['policies', 'Policies']].map(([id, label]) => html`<button key=${id} type="button" role="tab" aria-selected=${tab === id}
          class=${cx('inline-flex items-center h-9 px-2.5 -mb-px border-b-2 text-sm whitespace-nowrap', tab === id ? 'border-accent text-fg font-medium' : 'border-transparent text-muted hover:text-fg')}
          onClick=${() => setTab(id)}>${label}</button>`)}
      </div>`}
      ${!open && tab === 'people' && html`<${EntryList} kind="person" list=${lists.person} owner=${owner} recordOf=${recordOf} policies=${data.policies}
        q=${search.person} filter=${filter.person} onSearch=${(v) => onSearch('person', v)} onFilter=${(v) => onFilter('person', v)}
        onOpen=${openEntry} onMore=${loadMore} onRetry=${() => fetchFirst('person', PAGE, lists.person.items.length > 0)} sentinel=${sentinel} />`}
      ${!open && tab === 'groups' && html`<${EntryList} kind="group" list=${lists.group} recordOf=${recordOf} policies=${data.policies}
        q=${search.group} filter=${filter.group} onSearch=${(v) => onSearch('group', v)} onFilter=${(v) => onFilter('group', v)}
        onOpen=${openEntry} onMore=${loadMore} onRetry=${() => fetchFirst('group', PAGE, lists.group.items.length > 0)} sentinel=${sentinel} />`}
      ${!open && tab === 'policies' && html`<${Policies} policies=${data.policies} reload=${reload} />`}
      ${open && html`<${Detail} key=${open.key} open=${open} recordOf=${recordOf} recordStateOf=${recordStateOf}
        onRecordRead=${(cid) => requestRecord(cid)} onRecordRetry=${(cid) => requestRecord(cid, true)}
        policies=${data.policies} coverage=${coverage} guardAssigned=${data.guardAssigned}
        chatModel=${data.chatModel} onBack=${back} onReload=${reload} onOpenKey=${openKey} bump=${bump} detailSeq=${detailSeq} />`}
    `}
    </div>
  </div>`;
}

// Coverage is the honesty strip: what each channel can list, what it cannot,
// and what a stranger's direct message gets there.
function Coverage({ coverage, rules, reload }) {
  if (!coverage.length) return null;
  const setRule = async (channel, rule) => {
    try { await api.saveContactRule(channel, { unknownSender: rule }); toast('Saved.'); reload(); }
    catch (e) { toast(errorText(e), 'error'); }
  };
  const describe = (c) => {
    const name = channelName(c.channel);
    if (c.people === 'address_book' && c.groups === 'joined') return `${name} · address book and joined groups`;
    if (c.error) return `${name} · ${c.error} — showing only chats seen before`;
    if (c.channel === 'telegram') return `${name} · only people and groups that wrote to the bot — Telegram can’t list contacts`;
    return `${name} · showing only chats seen before`;
  };
  return html`<section class="flex flex-col gap-2">
    ${coverage.map((c) => html`<div key=${c.channel} class=${cx('rounded-xl border px-3 py-2.5 text-xs flex flex-wrap items-center gap-2',
      c.error ? 'border-warn/40 bg-warn/10 text-warn' : 'border-line bg-panel text-muted')}>
      <${Icon} name=${c.error ? 'alert' : 'message'} size=${13} class="shrink-0" />
      <span class="flex-1 min-w-[14rem]">${describe(c)}</span>
      <span class="flex items-center gap-2 shrink-0 ml-auto">
        <span class="whitespace-nowrap">Strangers’ direct messages:</span>
        <${Select} dense class="w-44 max-w-full" label=${'Strangers’ direct messages on ' + channelName(c.channel)} value=${rules[c.channel] || c.strangerRule}
          options=${RULES} onChange=${(v) => setRule(c.channel, v)} />
      </span>
    </div>`)}
  </section>`;
}

const PEOPLE_FILTERS = [
  { value: 'all', text: 'All' },
  { value: 'allowed', text: 'Allowed' },
  { value: 'off', text: 'Off' },
  { value: 'blocked', text: 'Blocked' },
  { value: 'attention', text: 'Needs attention' },
];
const GROUP_FILTERS = [
  { value: 'all', text: 'All' },
  { value: 'answering', text: 'Answering' },
  { value: 'off', text: 'Off' },
  { value: 'attention', text: 'Needs attention' },
];

function channelAddress(entry, channel) {
  const ids = (entry?.identities || []).filter((i) => i.channel === channel);
  return ids.length ? ids.map(identityText).join(', ') : '';
}

function OwnerSlot({ owner, draft, onOpen }) {
  if (owner === undefined) return html`<div class="skeleton h-20 rounded-xl" aria-hidden="true"></div>`;
  const entry = owner || blankOwner();
  const st = statusOf(entry, null, []);
  const tone = TONES[st.tone] || TONES.muted;
  const chipLabel = owner ? st.label : 'Not set';
  const chipTone = owner ? tone : TONES.warn;
  const missing = CHANNELS.some((c) => !channelAddress(entry, c.value));
  return html`<button type="button" aria-label="Owner: you" onClick=${() => onOpen(entry)}
    class="w-full text-left rounded-xl border border-line bg-panel px-3 py-2.5 flex items-start gap-3 hover:bg-raised focus-visible:ring-1 ring-accent">
    <span class="mt-1.5 size-2 shrink-0 rounded-full ${chipTone.dot}" aria-hidden="true"></span>
    <span class="flex-1 min-w-0 flex flex-col gap-1.5">
      <span class="flex flex-wrap items-center gap-2">
        <span class="truncate text-sm font-medium">${owner ? entryName(entry) : 'Owner'}</span>
        <span class=${cx('text-2xs px-1.5 py-0.5 rounded border min-w-0 break-words', chipTone.chip)}>${chipLabel}</span>
        ${draft && html`<span class="text-2xs px-1 rounded border border-accent text-accent shrink-0">Draft</span>`}
      </span>
      ${CHANNELS.map((c) => html`<span key=${c.value} class="flex gap-2 text-2xs">
        <span class="w-20 shrink-0 text-muted">${c.text}</span>
        <span class=${cx('min-w-0 truncate font-mono', channelAddress(entry, c.value) ? '' : 'text-faint')}>${channelAddress(entry, c.value) || 'Not set'}</span>
      </span>`)}
      ${missing && html`<span class="text-xs text-muted">Add the number or id you write from, so your messages are answered as yours.</span>`}
    </span>
    <${Icon} name="chevronRight" size=${13} class="text-faint mt-1 shrink-0" />
  </button>`;
}

// EntryList is one tab's list: the server owns the search, the filter, and
// the order; this draws one page at a time and asks for more as it scrolls.
// Nothing here mutates a decision — a row opens the entry.
function EntryList({ kind, list, owner, recordOf, policies, q, filter, onSearch, onFilter, onOpen, onMore, onRetry, sentinel }) {
  const filters = kind === 'group' ? GROUP_FILTERS : PEOPLE_FILTERS;
  const items = (list.items || []).filter((e) => e.policy !== 'owner');
  const pristine = !q.trim() && filter === 'all';
  const empty = pristine && !list.next && items.length === 0 && (kind === 'group' || owner !== undefined)
    ? (kind === 'group'
      ? 'No groups yet. Groups appear when WhatsApp is connected or a group writes to NusaShell.'
      : 'No one yet. People appear here when they’re in your WhatsApp address book or write to NusaShell.')
    : (kind === 'group' ? 'No group matches.' : 'No one matches.');
  const ownerEntry = owner || blankOwner();
  const ownerDraft = draftOf(ownerEntry.key);
  const ownerDirty = ownerDraft && dirty(ownerEntry, draftBase(ownerEntry.key, recordOf(ownerEntry)), ownerDraft);
  return html`<section class="flex flex-col gap-3">
    ${kind === 'person' && (owner !== undefined || list.status !== 'error') && html`<${OwnerSlot} owner=${owner} draft=${ownerDirty}
      onOpen=${onOpen} />`}
    <div class="flex flex-wrap items-center gap-2">
      <${TextInput} class="sm:w-64" aria-label=${kind === 'group' ? 'Search groups' : 'Search people'} value=${q}
        onInput=${(ev) => onSearch(ev.target.value)} placeholder=${kind === 'group' ? 'Search groups by name or id' : 'Search people by name or address'} />
      <div class="flex flex-wrap gap-1" role="group" aria-label="Filter">
        ${filters.map((f) => html`<button key=${f.value} type="button" aria-pressed=${filter === f.value} onClick=${() => onFilter(f.value)}
          class=${cx('h-7 px-2.5 rounded-full border text-xs', filter === f.value ? 'border-accent text-accent bg-accent/10' : 'border-line text-muted hover:text-fg')}>${f.text}</button>`)}
      </div>
    </div>
    ${(list.status === 'idle' || list.status === 'loading') && !items.length && html`<div class="flex flex-col gap-2" aria-busy="true">
      ${[1, 2, 3].map((i) => html`<div key=${i} class="skeleton h-14 rounded-xl"></div>`)}
    </div>`}
    ${list.status === 'error' && !items.length && html`<${ErrorBlock} title="Could not load the directory" message=${list.error} onRetry=${onRetry} />`}
    ${list.status === 'ready' && !items.length && html`<p class="text-sm text-faint px-1">${empty}</p>`}
    ${items.length > 0 && html`<ul class="rounded-xl border border-line bg-panel divide-y divide-line">
      ${items.map((e) => html`<li key=${e.key}><${ContactRow} entry=${e} status=${statusOf(e, null, policies)} draft=${dirty(e, draftBase(e.key, recordOf(e)), draftOf(e.key))} onOpen=${() => onOpen(e)} /></li>`)}
    </ul>`}
    ${list.status === 'error' && items.length > 0 && html`<p class="text-xs text-bad text-center">Couldn’t refresh — <button type="button" class="underline" onClick=${onRetry}>Retry</button></p>`}
    ${list.next && html`<div class="flex flex-col items-center gap-1.5">
      <${Button} kind="ghost" onClick=${() => onMore(kind)}>Load more</${Button}>
      <p class="text-2xs text-faint">Showing ${items.length} of ${list.matched}</p>
    </div>`}
    ${list.more === 'error' && html`<p class="text-xs text-bad text-center">Couldn’t load more · <button type="button" class="underline" onClick=${() => onMore(kind)}>Retry</button></p>`}
    <div ref=${sentinel} />
  </section>`;
}

// ContactRow is one entry as the list draws it: the decision first, the identity
// second, and the metadata badges apart from both.
function ContactRow({ entry, status, draft, onOpen }) {
  const tone = TONES[status.tone] || TONES.muted;
  const id = primaryID(entry);
  return html`<button type="button" onClick=${onOpen} class="w-full text-left px-3 py-2.5 flex items-start gap-3 hover:bg-raised focus-visible:ring-1 ring-accent rounded-xl">
    <span class="mt-1.5 size-2 shrink-0 rounded-full ${tone.dot}" aria-hidden="true"></span>
    <span class="flex-1 min-w-0 flex flex-col gap-1">
      <span class="flex flex-wrap items-center gap-2">
        <span class="truncate text-sm font-medium">${entryName(entry)}</span>
        <span class=${cx('text-2xs px-1.5 py-0.5 rounded border min-w-0 break-words', tone.chip)} title=${status.reason || ''}>${status.label}</span>
        ${draft && html`<span class="text-2xs px-1 rounded border border-accent text-accent shrink-0">Draft</span>`}
      </span>
      <span class="flex flex-wrap items-center gap-x-2 gap-y-1 text-2xs text-faint">
        ${id && html`<span class="font-mono truncate">${id}</span>`}
        ${id && html`<${Copy} text=${id} label=${'Copy ' + id} />`}
        <span>· ${(entry.channels || []).map(channelName).join(', ')}</span>
        ${entry.lastSeenAt && html`<span>· last seen ${relTime(entry.lastSeenAt)}</span>`}
        ${entry.participants ? html`<span>· ${entry.participants} members</span>` : null}
      </span>
      ${(healthChips(entry).length > 0 || entry.request) && html`<span class="flex flex-wrap gap-1">
        ${healthChips(entry).map((h) => html`<span key=${h.key} title=${h.why} class="text-2xs px-1 rounded border border-warn/50 text-warn">${h.label}</span>`)}
        ${entry.request && html`<span class="text-2xs px-1 rounded border border-line text-muted" title=${'A message from them was turned away ' + relTime(entry.request.lastAt)}>Wrote ${relTime(entry.request.lastAt)}</span>`}
      </span>`}
    </span>
    <${Icon} name="chevronRight" size=${13} class="text-faint mt-1 shrink-0" />
  </button>`;
}

// primaryID is the address the row shows: a person's own address (a WhatsApp
// phone number as +62…), a group's chat id.
export function primaryID(entry) {
  if (entry.kind === 'group') return entry.chatId || '';
  const first = entry.identities?.[0];
  return first ? identityText(first) : entry.externalId || '';
}

function Copy({ text, label }) {
  const [done, setDone] = useState(false);
  return html`<span onClick=${(e) => e.stopPropagation()} onPointerDown=${(e) => e.stopPropagation()}>
    <${IconBtn} done=${done} label=${label} onClick=${async () => {
      try { await globalThis.navigator?.clipboard?.writeText?.(text); } catch { /* the address stays selectable */ }
      toast('Copied'); setDone(true); setTimeout(() => setDone(false), 1200);
    }} />
  </span>`;
}

const IconBtn = ({ done, label, onClick }) => html`<button type="button" aria-label=${label} title="Copy"
  class="inline-flex items-center justify-center size-6 rounded-md text-faint hover:text-fg hover:bg-hover" onClick=${onClick}>
  <${Icon} name=${done ? 'check' : 'copy'} size=${12} />
</button>`;

// ── detail ──────────────────────────────────────────────────────────────

// Detail is one entry's own page. It opens on the row's entry at once when
// the list had it, then `GET /directory/entry` replaces it with the fresh
// view — the entry plus its duplicates resolved — or says the entry is gone.
function Detail({ open, recordOf, recordStateOf, onRecordRead, onRecordRetry, policies, coverage, guardAssigned, chatModel, onBack, onReload, onOpenKey, bump, detailSeq }) {
  const [view, setView] = useState({ status: 'loading', entry: null, duplicates: [], error: '' });
  const [conflict, setConflict] = useState(false);
  const [failure, setFailure] = useState('');
  const [busy, setBusy] = useState(false);
  const [showAll, setShowAll] = useState(false);
  const entrySeq = useRef(0);
  const loadEntry = (quiet = false) => {
    const my = ++entrySeq.current;
    api.contactsDirectoryEntry(open.key)
      .then((v) => { if (my === entrySeq.current) setView({ status: 'ready', entry: v.entry, duplicates: v.duplicates || [], error: '' }); })
      .catch((e) => {
        if (my !== entrySeq.current) return;
        // A draft pins the editor open: an entry deleted elsewhere keeps
        // its page until the draft is saved or discarded.
        if (e?.status === 404 && draftOf(open.key)) return;
        if (e?.status === 404) {
          setView({ status: 'missing', entry: null, duplicates: [], error: '' });
          return;
        }
        // A quiet re-read that fails keeps the entry on screen — but only
        // once one has landed: one that supersedes a read nobody has seen
        // the answer of is not quiet, so its failure still shows rather
        // than leaving the spinner forever.
        if (quiet) {
          setView((v) => (v.status === 'ready' ? v : { ...v, status: 'error', error: errorText(e) }));
          return;
        }
        setView((v) => ({ ...v, status: 'error', error: errorText(e) }));
      });
  };
  useEffect(() => {
    if (open.key === OWNER_KEY) {
      setView({ status: 'ready', entry: open.entry || blankOwner(), duplicates: [], error: '' });
      return;
    }
    // Another entry's view never stands in for this one while it loads.
    if (view.entry && view.entry.key !== open.key) setView({ status: 'loading', entry: null, duplicates: [], error: '' });
    loadEntry();
  }, [open.key, detailSeq]);
  // A notice re-reads the entry quietly: the view on screen stays until
  // the fresh one lands, a 404 still reaches the missing state, and a
  // failed read changes nothing.
  useFreshness(['contact', 'setting'], () => { if (open.key !== OWNER_KEY) loadEntry(true); });

  const entry = view.entry || open.entry;
  // A person entry's record is read on demand; the entry page may name a
  // contactId the row never had, so Detail asks for it too.
  useEffect(() => {
    if (entry?.kind === 'person' && entry.contactId) onRecordRead(entry.contactId);
  }, [entry?.kind, entry?.contactId, detailSeq]);
  // rebasing arms on "Reload latest" after a 409: the draft folds onto the
  // fresh record when it actually lands — a plain notice never does this,
  // and a gone entry leaves the draft and the page as they were.
  const rebasing = useRef(false);
  const maybeRebase = () => {
    if (!rebasing.current || !entry) return;
    const fresh = recordOf(entry);
    if (fresh && fresh !== draftBases.get(entry.key)) {
      rebasing.current = false;
      if (rebaseDraft(entry, fresh)) { setConflict(false); bump((n) => n + 1); }
      return;
    }
    if (!fresh && entry.kind === 'person' && recordStateOf(entry)?.status === 'error') rebasing.current = false;
  };
  useEffect(maybeRebase);
  const kindLabel = open.entry?.kind === 'group' || view.entry?.kind === 'group' ? 'Groups' : 'People';
  if (view.status === 'missing') return html`<div class="flex flex-col gap-4">
    <div class="flex items-center gap-2">
      <${Button} kind="ghost" onClick=${onBack}><${Icon} name="arrowLeft" size=${14} /> ${kindLabel}</${Button}>
    </div>
    <p class="text-sm text-muted">This entry is no longer in the directory.</p>
  </div>`;
  if (!entry) {
    if (view.status === 'error') return html`<div class="flex flex-col gap-4">
      <div class="flex items-center gap-2">
        <${Button} kind="ghost" onClick=${onBack}><${Icon} name="arrowLeft" size=${14} /> ${kindLabel}</${Button}>
      </div>
      <${ErrorBlock} title="Could not load this entry" message=${view.error} onRetry=${() => loadEntry()} />
    </div>`;
    return html`<div class="flex items-center gap-2 text-muted py-8"><${Spinner} /> Loading…</div>`;
  }

  const record = recordOf(entry);
  // A recorded person's page cannot draw its fields before the record
  // lands: loading holds the spinner, a failed read offers Retry.
  const recState = recordStateOf(entry);
  if (entry.kind === 'person' && entry.contactId && !record) {
    if (recState?.status === 'error') return html`<div class="flex flex-col gap-4">
      <div class="flex items-center gap-2">
        <${Button} kind="ghost" onClick=${onBack}><${Icon} name="arrowLeft" size=${14} /> ${kindLabel}</${Button}>
      </div>
      <${ErrorBlock} title="Could not load this contact" message=${recState.error || ''} onRetry=${() => onRecordRetry(entry.contactId)} />
    </div>`;
    return html`<div class="flex items-center gap-2 text-muted py-8"><${Spinner} /> Loading…</div>`;
  }
  // base is the record the draft's math reads: frozen when the draft
  // opened, so a quietly refreshed record can never turn the save's
  // updatedAt into an overwrite of a change the owner never saw.
  const base = draftBase(entry.key, record);
  const draft = draftOf(entry.key) || initialDraft(entry, record);
  // An entry with no record is not saved yet, so its page always offers the
  // one action that creates it; a recorded one offers Save only when the
  // draft actually differs.
  const touched = !draft.recorded || dirty(entry, base, draft);
  const edit = (patch) => {
    const cur = drafts.get(entry.key) ?? draft;
    if (!drafts.has(entry.key) && record) draftBases.set(entry.key, record);
    const next = { ...cur, ...patch };
    if (patch.typed) next.typed = { ...(cur.typed || {}), ...patch.typed };
    drafts.set(entry.key, next);
    setConflict(false); setFailure(''); bump((n) => n + 1);
  };
  const status = statusOf(entry, draft, policies);
  const tone = TONES[status.tone] || TONES.muted;
  const ids = entry.kind === 'group' ? [entry.chatId] : (entry.identities || []).map((i) => identityText(i));

  const save = async () => {
    const typed = draft.typed || {};
    const problem = (typed.whatsapp?.trim() && !waIdentity(typed.whatsapp) && 'Enter the WhatsApp number with its country code, like +62 812 3456 7890.')
      || (typed.telegram?.trim() && !/^\d+$/.test(typed.telegram.trim()) && 'A Telegram user id is digits only, like 123456789. It is not the @username.');
    if (problem) { setConflict(false); setFailure(problem); return; }
    setBusy(true);
    setConflict(false);
    setFailure('');
    try {
      if (entry.kind === 'group') {
        await api.saveContactGroup(groupBody(base, draft));
        toast('Saved.');
        dropDraft(entry.key);
        await onReload();
      } else if (!draft.recorded) {
        if (draft.policy === 'owner' && !draftIdentities(draft).length) {
          setFailure('Enter your WhatsApp number or your Telegram user id.');
          setBusy(false);
          bump((n) => n + 1);
          return;
        }
        const created = await api.createContact(personBody(entry, base, draft).body);
        toast(draft.policy === 'owner' ? 'Saved.' : 'Contact added.');
        dropDraft(entry.key);
        await onReload();
        // The record has its own key now; the same person stays open.
        if (created?.id) onOpenKey('contact:' + created.id);
      } else {
        const { body } = personBody(entry, base, draft);
        if (Object.keys(body).length) await api.saveContact(entry.contactId, body);
        toast('Saved.');
        dropDraft(entry.key);
        await onReload();
      }
    } catch (e) {
      if (e?.status === 409 && e?.code === 'save_conflict') setConflict(true);
      else setFailure(errorText(e));
    }
    setBusy(false);
    bump((n) => n + 1);
  };
  const discard = async () => {
    if (!(await askConfirm({ title: 'Discard these changes?', body: 'Everything you typed on this page is thrown away.', confirm: 'Discard', danger: true }))) return;
    dropDraft(entry.key);
    setConflict(false);
    setFailure('');
    bump((n) => n + 1);
  };

  const shownIds = ids.filter(Boolean);
  const meta = [
    (entry.channels || []).map(channelName).join(', '),
    entry.lastSeenAt && `last seen ${relTime(entry.lastSeenAt)}`,
    entry.participants ? `${entry.participants} members` : '',
  ].filter(Boolean);
  const chips = healthChips(entry);
  const hasHealth = chips.length > 0 || (entry.recorded && !entry.configured);

  return html`<div class="flex flex-col">
    <div class="flex items-center gap-2 mb-4">
      <${Button} kind="ghost" onClick=${onBack}><${Icon} name="arrowLeft" size=${14} /> ${kindLabel}</${Button}>
    </div>
    <${PageHeader}
      title=${html`<span class="inline-flex flex-wrap items-center gap-2 min-w-0">${entryName(entry)}<span class=${cx('text-2xs px-1.5 py-0.5 rounded border min-w-0 break-words', tone.chip)} title=${status.reason || ''}>${status.label}</span></span>`}
      desc=${(shownIds.length > 0 || meta.length > 0) && html`<span class="flex flex-wrap items-center gap-2 text-xs text-faint">
        ${shownIds.map((x) => html`<span key=${x} class="font-mono">${x}</span><${Copy} text=${x} label=${'Copy ' + x} />`)}
        ${meta.map((m, i) => html`<span key=${m}>${i > 0 || shownIds.length > 0 ? '· ' : ''}${m}</span>`)}
      </span>`} />
    <div class="flex flex-col gap-4">
    ${hasHealth && html`<div class="flex flex-col gap-1">
      ${chips.length > 0 && html`<div class="flex flex-col gap-1">
        ${chips.map((h) => html`<span key=${h.key} class="text-2xs text-warn flex items-start gap-1.5">
          <${Icon} name="alert" size=${12} class="shrink-0 mt-0.5" /><span><span class="font-medium">${h.label}:</span> ${h.why}</span>
        </span>`)}
      </div>`}
      ${entry.recorded && !entry.configured && html`<p class="text-2xs text-faint">Imported and never configured — unlinking ${channelName(primaryChannel(entry))} forgets this record.</p>`}
    </div>`}

    <div class="rounded-xl border border-accent/40 bg-accent/5 px-4 py-3">
      <p class="text-sm leading-relaxed">${emph(effectSentence(entry.kind, entry, draft, coverage))}</p>
    </div>

    ${entry.kind === 'group'
      ? html`<${GroupForm} entry=${entry} record=${base} draft=${draft} edit=${edit} policies=${policies} guardAssigned=${guardAssigned} chatModel=${chatModel} showAll=${showAll} setShowAll=${setShowAll} onBack=${onBack} onReload=${onReload} />`
      : html`<${PersonForm} entry=${entry} record=${base} draft=${draft} edit=${edit} policies=${policies} guardAssigned=${guardAssigned} chatModel=${chatModel} duplicates=${view.duplicates} showAll=${showAll} setShowAll=${setShowAll} onBack=${onBack} onReload=${onReload} />`}

    ${entry.request && html`<div class="rounded-xl border border-line bg-panel px-4 py-3 text-xs flex flex-wrap items-center gap-2">
      <span class="flex-1 min-w-0">Wrote ${entry.request.count} ${entry.request.count === 1 ? 'time' : 'times'}, last ${relTime(entry.request.lastAt)}${entry.request.chatName ? ` in ${entry.request.chatName}` : ''}.</span>
      <${Button} kind="ghost" onClick=${async () => { try { await api.dismissContactRequest(entry.request.channel, entry.request.externalId); toast('Dismissed.'); onReload(); } catch (e) { toast(errorText(e), 'error'); } }}>Dismiss</${Button}>
    </div>`}

    ${view.status === 'error' && html`<p class="text-xs text-bad">Couldn’t refresh this entry — <button type="button" class="underline" onClick=${() => loadEntry()}>Retry</button></p>`}
    ${(touched || failure) && html`<div class="sticky bottom-0 -mx-1 px-1 py-2 bg-panel border-t border-line flex flex-col gap-2">
      ${failure && html`<p role="alert" class="text-xs text-bad">${failure}</p>`}
      ${touched && conflict && html`<div role="alert" class="rounded-xl border border-warn/40 bg-warn/10 px-4 py-3 text-xs flex flex-wrap items-center gap-2">
        <span class="flex-1 min-w-48">This ${entry.kind === 'group' ? 'group' : 'contact'} changed somewhere else. Your edits are still here — reload to see the latest, then save again.</span>
        <${Button} onClick=${async () => { rebasing.current = true; await onReload(); maybeRebase(); bump((n) => n + 1); }}>Reload latest</${Button}>
      </div>`}
      ${touched && html`<div class="flex flex-wrap items-center gap-2">
        <span class="text-xs text-muted">${draft.recorded ? 'Unsaved changes' : draft.policy === 'owner' ? 'Not set yet' : entry.kind === 'group' ? 'Not added yet' : 'Not a contact yet'}</span>
        <span class="flex-1"></span>
        <${Button} kind="ghost" onClick=${discard}>Discard</${Button}>
        <${Button} kind="primary" busy=${busy} onClick=${save}>${!draft.recorded ? (entry.kind === 'group' ? 'Add group' : draft.policy === 'owner' ? 'Save' : 'Add as contact') : 'Save'}</${Button}>
      </div>`}
    </div>`}
    </div>
  </div>`;
}

function FormSection({ title, children, hint }) {
  return html`<section class="rounded-xl border border-line bg-panel px-4 py-3 flex flex-col gap-3">
    ${title && html`<div><h3 class="text-sm font-medium">${title}</h3>${hint && html`<p class="text-2xs text-faint">${hint}</p>`}</div>`}
    ${children}
  </section>`;
}

// PersonForm is a person's page: the decision first, then everything a
// contact carries. Every control edits the draft; nothing writes until Save.
function PersonForm({ entry, record, draft, edit, policies, guardAssigned, chatModel, duplicates, showAll, setShowAll, onBack, onReload }) {
  const briefArea = useRef(null);
  const owner = draft.policy === 'owner';
  const policyOptions = policies.filter((p) => p.value !== 'owner');
  const policyRules = policies.find((p) => p.value === draft.policy)?.rules;
  const runtimes = policyRules?.runtimes;
  const candidates = duplicates || [];
  const answering = draft.policy === 'blocked' ? 'blocked' : draft.enabled === false ? 'off' : 'on';
  const { addressed, off } = offState(entry, draft);
  // One answered channel needs no switch; an Off one always keeps its own, so
  // it can be turned back on.
  const channelSwitches = answering === 'on' && (addressed.length > 1 || off.length > 0);
  const policyGuard = (id) => guardValue(policies.find((p) => p.value === id)?.rules?.guard);
  // The exec box edits the contact's tool override (#209): the checked
  // state reads the effective tools — the override when set, else the
  // policy's — and the warn reads the effective guard the same way.
  const policyTools = grantList(policyRules?.tools);
  const effTools = draft.overrideTools ?? policyTools;
  const execOn = effTools.includes('exec');
  const effGuard = draft.guardOn ? draft.guard : policyGuard(draft.policy);
  const setExec = (on) => {
    // Ticking adds exec to the effective set, so an override that narrows
    // the policy stays narrowed.
    const next = on ? [...new Set([...effTools, 'exec'])] : effTools.filter((t) => t !== 'exec');
    const same = next.length === policyTools.length && next.every((t) => policyTools.includes(t));
    edit({ overrideTools: same ? null : next });
  };
  // The guard the save would replace, for the off-matrix (#126): a recorded
  // contact's stored effective set — its own override when it has one, else
  // its stored policy's — and for a new contact the guard it would inherit
  // from the policy the draft picked. Compared against the draft's effective
  // set, this covers a removed override, a policy swap, and a collapsed
  // section alike, because it reads the draft, not the DOM.
  const stored = initialDraft(entry, record);
  const guardBaseline = draft.recorded
    ? (stored.guardOn ? stored.guard : policyGuard(stored.policy))
    : policyGuard(draft.policy);
  const hasChannel = (ch) => draft.identities.some((i) => i.channel === ch);
  const removeIdentity = (i) => edit({
    identities: draft.identities.filter((x) => !(x.channel === i.channel && x.externalId === i.externalId)),
    typed: { [i.channel]: '' },
  });
  const addIdentity = (i) => edit({
    identities: [...draft.identities, i],
    typed: { [i.channel]: '' },
  });
  const addresses = html`<${FormSection} title=${owner ? 'Your addresses' : 'Addresses'} hint=${owner ? 'The number or id you write from, not the number linked to the assistant.' : 'The same person on each channel.'}>
      ${draft.identities.length > 0 && html`<div class="flex flex-wrap gap-1.5">${draft.identities.map((i) => html`<span key=${i.channel + i.externalId} class="inline-flex items-center gap-1 rounded-full border border-line px-2 py-0.5 text-xs">
        <span class="text-muted">${channelName(i.channel)}</span><span class="font-mono">${identityText(i)}</span>
        <button type="button" aria-label=${'Remove ' + i.externalId} class="text-faint hover:text-bad"
          onClick=${() => removeIdentity(i)}><${Icon} name="x" size=${12} /></button>
      </span>`)}</div>`}
      ${owner && !hasChannel('whatsapp') && html`<${Field} label="WhatsApp number">
        <${TextInput} aria-label="WhatsApp number" value=${draft.typed?.whatsapp || ''} placeholder="+62 812 3456 7890"
          onInput=${(e) => edit({ typed: { whatsapp: e.target.value } })} />
      </${Field}>`}
      ${owner && !hasChannel('telegram') && html`<${Field} label="Telegram user id">
        <${TextInput} aria-label="Telegram user id" inputmode="numeric" value=${draft.typed?.telegram || ''} placeholder="123456789"
          onInput=${(e) => edit({ typed: { telegram: e.target.value } })} />
      </${Field}>`}
      ${(!owner || draft.identities.length > 0) && html`<div class="flex flex-col gap-1.5">
        ${owner && html`<span class="text-2xs text-muted">Another address</span>`}
        <${IdentityAdd} onAdd=${addIdentity} />
      </div>`}
      ${candidates.length > 0 && html`<div class="flex flex-col gap-1.5 pt-1 border-t border-line">
        <span class="text-2xs text-warn">Looks like the same person as ${candidates.map((c) => entryName(c)).join(', ')}.</span>
        ${candidates.map((c) => html`<div key=${c.key} class="flex items-center gap-2 text-xs">
          <span class="flex-1 min-w-0 truncate">${entryName(c)} <span class="text-faint">· ${(c.identities || []).map(identityText).join(', ')}</span></span>
          ${c.recorded && draft.recorded && c.contactId && c.contactId !== draft.contactId
            ? html`<${Button} kind="ghost" onClick=${async () => {
                if (!(await askConfirm({ title: `Merge ${entryName(c)} into this contact?`, body: `${entryName(c)} is removed; their addresses move here, and this contact keeps its own name, notes, and policy.`, confirm: 'Merge' }))) return;
                try { await api.mergeContact(draft.contactId, c.contactId); toast('Merged.'); dropDraft(entry.key); onBack(); await onReload(); } catch (e) { toast(errorText(e), 'error'); }
              }}>Merge into this contact</${Button}>`
            : html`<${Button} kind="ghost" onClick=${() => edit({ identities: unionIdentities(draft.identities, c.identities || []) })}>Add this address here</${Button}>`}
        </div>`)}
      </div>`}
    </${FormSection}>`;
  return html`<div class="flex flex-col gap-3">
    ${owner && addresses}
    <${FormSection} title="Answering">
      <div class="flex gap-1 p-0.5 rounded-lg bg-raised border border-line w-fit" role="radiogroup" aria-label="Answering">
        ${[['on', 'On'], ['off', 'Off'], ...(owner ? [] : [['blocked', 'Blocked']])].map(([v, t]) => html`<button key=${v} type="button" role="radio" aria-checked=${answering === v}
            class=${cx('px-3 h-7 rounded-md text-sm', answering === v ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')}
            onClick=${() => {
              if (v === 'blocked') edit({ policy: 'blocked', enabled: true });
              else edit({ enabled: v === 'on', policy: draft.policy === 'blocked' ? 'guest' : draft.policy });
            }}>${t}</button>`)}
      </div>
      ${channelSwitches && html`<div class="flex flex-col gap-1.5 max-w-xs" role="group" aria-label="Answer on">
        <span class="text-muted text-xs">Answer on</span>
        <div class="flex flex-col">
          ${addressed.map((c) => html`<label key=${c} class="flex items-center justify-between gap-3 min-h-10 text-sm">
            <span>${channelName(c)}</span>
            <${Toggle} label=${channelName(c)} checked=${!off.includes(c)}
              onChange=${(on) => edit({ offChannels: on ? draft.offChannels.filter((x) => x !== c) : [...draft.offChannels, c].sort() })} />
          </label>`)}
        </div>
      </div>`}
      ${owner
        ? html`<p class="text-2xs text-faint">Off stops answers to your messages. This app keeps working, and NusaBoss’s reports still arrive there.</p>`
        : html`<div class="flex flex-col gap-1.5 max-w-xs">
            <span class="text-muted text-xs">Policy</span>
            <${Select} label="Policy" value=${draft.policy === 'blocked' ? 'blocked' : draft.policy} disabled=${draft.enabled === false}
              options=${policyOptions} onChange=${(v) => edit({ policy: v, enabled: v === 'blocked' ? true : draft.enabled, overrideTools: null })} />
            ${draft.enabled === false && html`<span class="text-2xs text-faint">Kept for when you turn them back on.</span>`}
          </div>`}
      ${!owner && html`<${ExecGrant} checked=${execOn} guarded=${effGuard.input && effGuard.tool && effGuard.reply} onChange=${setExec} />`}
      ${!draft.recorded && !owner && html`<p class="text-2xs text-faint">Not added yet — saving turns this into a contact with these settings.</p>`}
    </${FormSection}>

    <${FormSection} title="Who they are">
      <${Field} label="Name">
        <${TextInput} aria-label="Name" value=${draft.name} onInput=${(e) => edit({ name: e.target.value })} placeholder="Ana" />
      </${Field}>
      <${Field} label=${html`Notes <span class="text-faint">· for you; the assistant does not read them</span>`}>
        <${TextArea} aria-label="Notes" rows="2" value=${draft.notes} onInput=${(e) => edit({ notes: e.target.value })}></${TextArea}>
      </${Field}>
      <div class="flex flex-col gap-1.5">
        <${Field} label="Contact persona">
          <${TextArea} inputRef=${briefArea} aria-label="Contact persona" rows="3" value=${draft.brief} onInput=${(e) => edit({ brief: e.target.value })}
                      placeholder="My manager; formal Indonesian, precise numbers, no small talk"></${TextArea}>
        </${Field}>
        <${EnhanceButton} key=${'person:' + entry.key} kind="contact-brief" id=${'person:' + entry.key} name=${(draft.name || '').trim()}
          value=${draft.brief} onChange=${(t) => edit({ brief: t })} field=${briefArea} />
        <span class="text-2xs text-faint">How the assistant talks to them — relation, language, register. Shapes tone only; grants nothing.</span>
      </div>
    </${FormSection}>

    ${!owner && addresses}

    <${FormSection} title="How it answers">
      <${ServingModelPicker} value=${draft.model} runtimes=${runtimes} chatModel=${chatModel} onChange=${(m) => edit({ model: m })} />
    </${FormSection}>

    <${FormSection}>
      <button type="button" class="flex items-center gap-2 text-xs text-muted hover:text-fg" aria-expanded=${showAll} onClick=${() => setShowAll(!showAll)}>
        <${Icon} name=${showAll ? 'chevronDown' : 'chevronRight'} size=${13} /> Guard checks for this person
      </button>
      ${showAll && html`<div class="flex flex-col gap-2">
        <${Checkbox} checked=${draft.guardOn} onChange=${(v) => edit({ guardOn: v, guard: v ? guardValue(draft.guardOn ? draft.guard : policies.find((p) => p.value === draft.policy)?.rules?.guard) : draft.guard })}>Override the policy’s guard</${Checkbox}>
        <p class="text-2xs text-faint">${draft.guardOn ? 'Replaces the policy’s guard entirely.' : 'Inherited from ' + policyName(policies, draft.policy) + '.'}</p>
        ${!guardAssigned && (draft.guardOn ? guardOn(draft.guard) : guardOn(policies.find((p) => p.value === draft.policy)?.rules?.guard)) && html`<p class="rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-xs text-warn">No guard model is assigned — every guarded checkpoint denies. Assign one in Settings → Models or turn this guard off.</p>`}
        ${draft.guardOn
          ? html`<${GuardBlock} value=${draft.guard} baseline=${guardBaseline} onChange=${(g) => edit({ guard: g })}
              enhanceId=${'person:' + entry.key} name=${(draft.name || '').trim()} />`
          : html`<${GuardBlock} value=${policyGuard(draft.policy)} baseline=${guardBaseline} readOnly onChange=${() => {}} />`}
      </div>`}
    </${FormSection}>

    ${draft.recorded && entry.policy !== 'owner' && html`<${FormSection} title="Danger zone">
      <div class="flex flex-wrap items-center gap-2 text-xs">
        <span class="flex-1 min-w-0 text-muted">Deleting forgets this person; their messages are turned away again by the stranger rule.</span>
        <${Button} kind="danger" onClick=${async () => {
          if (!(await askConfirm({ title: `Delete ${entryName(entry)}?`, body: 'Their messages are turned away again, by the rule for strangers.', confirm: 'Delete', danger: true }))) return;
          try { await api.deleteContact(entry.contactId); toast('Contact deleted.'); dropDraft(entry.key); onBack(); await onReload(); } catch (e) { toast(errorText(e), 'error'); }
        }}>Delete contact</${Button}>
      </div>
    </${FormSection}>`}
  </div>`;
}

const unionIdentities = (a, b) => {
  const out = [...a];
  for (const i of b) if (!out.some((x) => x.channel === i.channel && x.externalId === i.externalId)) out.push(i);
  return out;
};

function IdentityAdd({ onAdd }) {
  const [channel, setChannel] = useState('whatsapp');
  const [address, setAddress] = useState('');
  const add = () => {
    const externalId = channel === 'whatsapp' ? waIdentity(address) : address.trim();
    if (!externalId) return;
    onAdd({ channel, externalId });
    setAddress('');
  };
  return html`<div class="flex gap-2">
    <${Select} label="Channel" class="w-36 shrink-0" value=${channel} options=${CHANNELS} onChange=${setChannel} />
    <${TextInput} aria-label="Address" value=${address} onInput=${(e) => setAddress(e.target.value)}
      onKeyDown=${(e) => { if (e.key === 'Enter') { e.preventDefault(); add(); } }}
      placeholder=${channel === 'whatsapp' ? '+62 812 3456 7890, or a JID such as 1234@lid' : 'Telegram user id, e.g. 123456789'} />
    <${Button} disabled=${!address.trim()} onClick=${add}>Add</${Button}>
  </div>`;
}

// GroupForm is a group's page: its audience, then what serves it.
function GroupForm({ entry, record, draft, edit, policies, guardAssigned, chatModel, showAll, setShowAll, onBack, onReload }) {
  const briefArea = useRef(null);
  const ceilings = policies.filter((p) => p.value !== 'blocked');
  // The group's stored toggles are the matrix baseline (#126); a group that
  // does not exist yet compares against the all-off default it would get.
  const guardBaseline = record?.guard
    ? { input: !!record.guard.input, tool: !!record.guard.tool, reply: !!record.guard.reply }
    : { input: false, tool: false, reply: false };
  return html`<div class="flex flex-col gap-3">
    <${FormSection} title="Answering">
      <div class="flex gap-1 p-0.5 rounded-lg bg-raised border border-line w-fit" role="radiogroup" aria-label="Answering">
        ${[['on', 'On'], ['off', 'Off']].map(([v, t]) => html`<button key=${v} type="button" role="radio" aria-checked=${(draft.enabled !== false) === (v === 'on')}
          class=${cx('px-3 h-7 rounded-md text-sm', (draft.enabled !== false) === (v === 'on') ? 'bg-panel text-fg shadow-sm' : 'text-muted hover:text-fg')}
          onClick=${() => edit({ enabled: v === 'on' })}>${t}</button>`)}
      </div>
      ${!draft.recorded && html`<p class="text-2xs text-faint">Not added yet — saving records this group with these settings.</p>`}
    </${FormSection}>

    <${FormSection} title="Audience" hint="Who in this group is answered, and with what rights.">
      <div role="radiogroup" aria-label="Audience" class="flex flex-col gap-1.5 text-sm">
        ${[['refuse', 'Contacts only', 'Members who are your contacts are answered; everyone else is refused.'],
           ['ask', 'Contacts only, and tell me about others', 'Like Contacts only, and a message from an unknown member tells you.'],
           ['guest', 'Guests allowed', 'Unknown members are answered as guests, inside the ceiling.']].map(([v, t, d]) => html`<button key=${v} type="button" role="radio" aria-checked=${draft.memberDefault === v}
          class=${cx('flex items-start gap-2 rounded-lg border px-3 py-2 text-left', draft.memberDefault === v ? 'border-accent bg-accent/5' : 'border-line hover:bg-raised')}
          onClick=${() => edit({ memberDefault: v })}>
          <span class=${cx('mt-1 size-3 shrink-0 rounded-full border', draft.memberDefault === v ? 'border-accent bg-accent' : 'border-line')}></span>
          <span class="min-w-0"><span class="block">${t}</span><span class="block text-2xs text-faint">${d}</span></span>
        </button>`)}
      </div>
      <label class="flex flex-col gap-1.5 max-w-xs"><span class="text-muted text-xs">Ceiling — the most any member can get here</span>
        <${Select} label="Ceiling" value=${draft.ceiling} options=${ceilings} onChange=${(v) => edit({ ceiling: v })} /></label>
    </${FormSection}>

    <${FormSection} title="What serves this group">
      <div class="flex flex-col gap-1.5">
        <${Field} label="Group persona">
          <${TextArea} inputRef=${briefArea} aria-label="Group persona" rows="3" value=${draft.brief} onInput=${(e) => edit({ brief: e.target.value })}
                      placeholder="The team stand-up; concise, English, no small talk"></${TextArea}>
        </${Field}>
        <${EnhanceButton} key=${'group:' + entry.key} kind="contact-brief" id=${'group:' + entry.key} name=${(draft.name || '').trim()}
          value=${draft.brief} onChange=${(t) => edit({ brief: t })} field=${briefArea} />
        <span class="text-2xs text-faint">How the assistant talks in this group — relation, language, register. Shapes tone only; grants nothing.</span>
      </div>
      <${ServingModelPicker} value=${draft.model} runtimes=${policies.find((p) => p.value === draft.ceiling)?.rules?.runtimes} chatModel=${chatModel} onChange=${(m) => edit({ model: m })} />
    </${FormSection}>

    <${FormSection}>
      <button type="button" class="flex items-center gap-2 text-xs text-muted hover:text-fg" aria-expanded=${showAll} onClick=${() => setShowAll(!showAll)}>
        <${Icon} name=${showAll ? 'chevronDown' : 'chevronRight'} size=${13} /> Guard checks in this group
      </button>
      ${showAll && html`<div class="flex flex-col gap-2">
        ${GUARD_CHECKS.map((c) => html`<div key=${c.key} class="flex items-center gap-2.5 text-sm">
          <${Toggle} checked=${!!draft.guard[c.key]} label=${c.label} onChange=${(v) => edit({ guard: { ...draft.guard, [c.key]: v } })} />
          <span>${c.label}</span>
        </div>`)}
        ${!guardOn(draft.guard) && guardOn(guardBaseline) && html`<${GuardMatrix} />`}
        ${!guardAssigned && guardOn(draft.guard) && html`<p class="rounded-lg border border-warn/40 bg-warn/10 px-3 py-2 text-xs text-warn">No guard model is assigned — every guarded checkpoint denies. Assign one in Settings → Models or turn this group's guard off.</p>`}
        <span class="text-2xs text-faint">In a group these replace each member’s own toggles.</span>
      </div>`}
    </${FormSection}>

    <${FormSection} title="This group">
      <${Field} label="Name">
        <${TextInput} aria-label="Group name" value=${draft.name} onInput=${(e) => edit({ name: e.target.value })} />
      </${Field}>
      <div class="text-2xs text-faint flex flex-wrap items-center gap-2">
        <span class="font-mono">${draft.chatId}</span><${Copy} text=${draft.chatId} label=${'Copy ' + draft.chatId} />
        <span>· ${channelName(draft.channel)}</span>
        ${entry.participants ? html`<span>· ${entry.participants} members</span>` : null}
        ${entry.lastSeenAt && html`<span>· last seen ${relTime(entry.lastSeenAt)}</span>`}
      </div>
    </${FormSection}>

    ${draft.recorded && html`<${FormSection} title="Danger zone">
      <div class="flex flex-wrap items-center gap-2 text-xs">
        <span class="flex-1 min-w-0 text-muted">Removing this group stops answering in it; its settings are not kept.</span>
        <${Button} kind="danger" onClick=${async () => {
          if (!(await askConfirm({ title: `Remove ${entryName(entry)}?`, body: 'Messages in this group are turned away, even yours.', confirm: 'Remove', danger: true }))) return;
          try { await api.deleteContactGroup(draft.channel, draft.chatId); toast('Group removed.'); dropDraft(entry.key); onBack(); await onReload(); } catch (e) { toast(errorText(e), 'error'); }
        }}>Remove group</${Button}>
      </div>
    </${FormSection}>`}
  </div>`;
}

// ── policies (unchanged from the previous screen) ───────────────────────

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
function ServingModelPicker({ value, onChange, runtimes, chatModel }) {
  const s = useStore();
  const options = [{ value: '', text: 'Default (Chat channels model)' }];
  for (const c of s.combos.items || []) options.push({ value: `${COMBO_PROVIDER}/${c.id}`, text: `${c.name} (combo)` });
  for (const a of s.agents.items || []) if (a.id) options.push({ value: `agent:${a.id}`, text: `${a.name || a.id} (agent)` });
  for (const p of s.providers.items || []) {
    if (p.broken) continue;
    for (const m of p.models || []) {
      if (m.id && m.listed !== false) options.push({ value: `${p.id}/${m.id}`, text: `${m.name || m.id} — ${p.name || p.id}`, search: m.id });
    }
  }
  // A pick the catalog no longer offers stays visible, so saving an
  // unrelated edit does not silently clear it.
  const cur = servingModelKey(value);
  if (cur && !options.some((o) => o.value === cur)) options.push({ value: cur, text: cur });
  const error = s.providers.status === 'error' ? s.providers.error : s.agents.status === 'error' ? s.agents.error : '';
  const loading = !error && (s.providers.status === 'loading' || s.agents.status === 'loading');
  const retry = () => { loadProviders(); loadAgents(); };
  const kind = servingModelKind(value);
  const denied = kind !== '' && Array.isArray(runtimes) && !runtimes.includes(kind);
  // The "Default (Chat channels model)" entry inherits whatever the Chat
  // channels setting resolves to (ConfiguredCatalog.Default's order): an
  // assigned agent, or — unassigned — the first agent before any provider
  // model. chatModel is null when the settings read failed, and then nothing
  // is guessed.
  const defaultUsesAgent = !!chatModel && (chatModel.agent
    || (!(chatModel.provider && chatModel.model) && s.agents.status === 'ready' && s.agents.items.some((a) => a.id)));
  const acpNotice = kind === 'agent' || (!cur && defaultUsesAgent);
  return html`<div class="flex flex-col gap-1.5">
    <span class="text-muted text-xs">Model</span>
    ${loading && html`<div class="flex items-center gap-2 text-xs text-muted"><${Spinner} size=${12} /> Loading agents and models…</div>`}
    ${error && html`<div class="flex items-center gap-2 text-xs"><span class="text-bad">${error}</span><${Button} onClick=${retry}>Retry</${Button}></div>`}
    ${!loading && !error && (options.length > 1
      ? html`<${Select} label="Model" value=${cur} options=${options} onChange=${(k) => onChange(servingModelFromKey(k))} search=${options.length > 8} />`
      : html`<p class="text-xs text-faint">No agent or provider model is configured — the Chat channels model serves this chat.</p>`)}
    <p class="text-2xs text-faint">Applies to rooms opened after the change; /use switches an existing room.</p>
    ${acpNotice && html`<p class="text-2xs text-warn"><strong>ACP permissions:</strong> ${ACP_CONTACT_NOTICE}</p>`}
    ${denied && html`<p class="text-2xs text-bad">This policy does not allow that kind of runtime — the Chat channels model is used instead.</p>`}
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
// policyName is the display name of the picked policy id.
const policyName = (policies, id) => policies.find((p) => p.value === id)?.text || id;

// ServerList edits a list of server names as chips over an add field —
// the same shape as the identity editor above.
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
      <${TextInput} value=${draft} onInput=${(e) => setDraft(e.target.value)} onKeyDown=${(e) => { if (e.key === 'Enter') { e.preventDefault(); add(); } }}
        placeholder="Server name, or * for every server" />
      <${Button} disabled=${!draft.trim()} onClick=${add}>Add</${Button}>
    </div>`}
    ${hint && html`<span class="text-2xs text-faint">${hint}</span>`}
  </div>`;
}

// GuardMatrix is the runtime-split consequence pair shown at the moment a
// draft turns the last checkpoint off (ticket #126): what the policy still
// decides on each runtime and what nothing judges. The sentences live in
// lib/disclosures.js; GuardBlock and the group toggles both render it, and
// it appears before save, never after.
function GuardMatrix() {
  return html`<div class="flex flex-col gap-1">
    <p class="text-2xs text-faint">${GUARD_MATRIX_PROVIDER}</p>
    <p class="text-2xs text-faint">${GUARD_MATRIX_ACP}</p>
  </div>`;
}

// GuardBlock is the guard editor shared by policies and contact
// overrides: three checkpoint toggles, the instructions, and the
// sensitive-server list. readOnly renders the same block disabled.
// baseline is the guard the draft would replace — the runtime matrix shows
// only while the draft's last active checkpoint goes off against it.
function GuardBlock({ value, onChange, readOnly = false, baseline, enhanceId, name }) {
  const set = (patch) => onChange({ ...value, ...patch });
  const count = [...(value.prompt || '')].length;
  const promptArea = useRef(null);
  return html`<div class="flex flex-col gap-3">
    ${GUARD_CHECKS.map((c) => html`<div key=${c.key} class="flex items-center gap-2.5">
      <${Toggle} checked=${!!value[c.key]} label=${c.label} disabled=${readOnly} onChange=${(v) => set({ [c.key]: v })} />
      <span>${c.label}</span>
    </div>`)}
    ${!guardOn(value) && html`<p class="text-2xs text-faint">${GUARD_OFF} ${GUARD_OFF_GRANTS}</p>`}
    ${!guardOn(value) && guardOn(baseline) && html`<${GuardMatrix} />`}
    <div class="flex flex-col gap-1.5">
      <${Field} label=${html`Instructions to the guard <span class="text-faint">· ${count}/4000</span>`}>
        <${TextArea} inputRef=${promptArea} rows="3" disabled=${readOnly} value=${value.prompt || ''} onInput=${(e) => set({ prompt: e.target.value })}
                  placeholder="e.g. Never let them read credential files"></${TextArea}>
      </${Field}>
      ${!readOnly && html`<${EnhanceButton} key=${enhanceId} kind="guard" id=${enhanceId} name=${name || ''}
        value=${value.prompt || ''} onChange=${(t) => set({ prompt: t })} field=${promptArea} />`}
    </div>
    <${ServerList} label="Sensitive MCP servers" hint="* marks every server sensitive." readOnly=${readOnly}
      value=${value.sensitiveMcp || []} onChange=${(v) => set({ sensitiveMcp: v })} />
  </div>`;
}

// ExecGrant is the dedicated run-commands box a contact's override uses
// (#209): exec sits outside the grant list, so the box carries its own
// help text and shows the guard advice — from the guard the caller
// passes — while the grant is held and any checkpoint is off. The policy
// editor keeps exec inside its grant list instead, with the same advice
// on the row.
function ExecGrant({ checked, guarded, onChange }) {
  return html`<div class="flex flex-col gap-1.5">
    <${Checkbox} checked=${checked} onChange=${onChange}>Run commands on this computer</${Checkbox}>
    <span class="text-2xs text-faint">Commands run as you, with no sandbox: anything your account can read, change, or send, a command can too.</span>
    ${checked && !guarded && html`<p class="text-2xs text-muted">${EXEC_GUARD_ADVICE}</p>`}
  </div>`;
}

// PolicyGrants lists what a policy holds, present or absent, and what each
// grant reaches (docs/risk-surfaces.md). Built-ins render it read-only;
// PolicyForm passes editable + onToggleTool so the seven tool categories
// become checkboxes over the draft's tools list, and the chips and
// sentences follow the draft at once. Every consequence sentence lives in
// web/lib/disclosures.js.
const GRANT_CATEGORIES = [
  { key: 'read_workspace', label: 'Read files' },
  { key: 'write_workspace', label: 'Write files' },
  { key: 'exec', label: 'Run commands' },
  { key: 'network_egress', label: 'Network' },
  { key: 'send_files', label: 'Send files' },
  { key: 'browser', label: 'Browser' },
  { key: 'memory', label: 'Memory' },
];
const grantList = (v) => (Array.isArray(v) ? v : []);
const hasGrant = (list, v) => list.includes('*') || list.includes(v);
// hostExec mirrors valueobject.AllowsHostExec: only the owner policy's rules
// satisfy it. Such a turn drives the owner's own browser.
export const hostExec = (rules = {}) => GRANT_CATEGORIES.every((c) => hasGrant(grantList(rules.tools), c.key))
  && hasGrant(grantList(rules.mcpServers), '*')
  && hasGrant(grantList(rules.folders), '*')
  && hasGrant(grantList(rules.projects), '*')
  && rules.memoryScope === 'owner';
// inertGrant mirrors the server's inert tests: memory needs the owner scope
// and browser the network grant beside it. Exec is never inert — the grant
// works as soon as it is held.
export const inertGrant = (key, rules) => {
  if (key === 'memory') return rules.memoryScope !== 'owner';
  return !hasGrant(grantList(rules.tools), 'network_egress');
};
const grantNames = (list, all) => (list.length === 0 ? 'none' : list.includes('*') ? all : list.join(', '));

function PolicyGrants({ rules = {}, editable = false, onToggleTool }) {
  const tools = grantList(rules.tools);
  // The exec advice reads the same three checkpoints ExecGrant's guarded
  // prop did: it shows while any checkpoint is off.
  const guarded = !!(rules.guard?.input && rules.guard?.tool && rules.guard?.reply);
  const stateOf = (key) => {
    if (!hasGrant(tools, key)) return 'absent';
    // Only browser and memory can be inert — the grants GRANT_INERT
    // names; every other grant works as soon as it is held.
    if (GRANT_INERT[key] && inertGrant(key, rules)) return 'inert';
    return 'granted';
  };
  const chip = {
    granted: { text: 'granted', cls: 'border-ok text-ok' },
    inert: { text: 'granted, inert', cls: 'border-warn text-warn' },
    absent: { text: 'not granted', cls: 'border-line text-faint' },
  };
  const sentence = { granted: GRANT_EFFECT, inert: GRANT_INERT, absent: GRANT_ABSENT };
  const folders = grantList(rules.folders).map((f) => (f === ROOM_FOLDER ? "the chat's own folder" : f));
  const fields = [
    { label: 'MCP servers', value: grantNames(grantList(rules.mcpServers), 'all servers'), note: GRANT_MCP_RULE },
    { label: 'Folders', value: grantNames(folders, 'all folders') },
    { label: 'Projects', value: grantNames(grantList(rules.projects), 'all projects') },
    { label: 'Runtimes', value: grantNames(grantList(rules.runtimes), 'all runtimes') },
    { label: 'Memory scope', value: rules.memoryScope === 'owner' ? 'owner' : 'none' },
    { label: 'Daily turns', value: rules.turnsPerDay > 0 ? `${rules.turnsPerDay} a day` : 'unlimited' },
  ];
  // Editable rows indent their consequence under the label text — the
  // checkbox's box and gap measure 22px.
  const indent = editable ? 'pl-[22px]' : '';
  return html`<div class=${cx('policy-grants rounded-xl border border-line bg-panel px-4 py-3 flex flex-col gap-2.5', editable ? '' : 'mb-3')}>
    <span class="text-xs font-medium text-muted">Grants</span>
    ${GRANT_CATEGORIES.map((c) => {
      const state = stateOf(c.key);
      return html`<div key=${c.key} class="flex flex-col gap-0.5">
        <div class="flex items-center gap-2 text-sm">
          ${editable
            ? html`<${Checkbox} checked=${tools.includes(c.key)} onChange=${() => onToggleTool?.(c.key)} class="flex-1 min-w-0">${c.label}</${Checkbox}>`
            : html`<span class="flex-1 min-w-0">${c.label}</span>`}
          <span class=${cx('text-2xs px-1.5 py-0.5 rounded border shrink-0', chip[state].cls)}>${chip[state].text}</span>
        </div>
        <p class=${cx('text-2xs text-faint', indent)}>${sentence[state][c.key]}${c.key === 'browser' && state === 'granted' && hostExec(rules) ? ` ${BROWSER_IDENTITY}` : ''}</p>
        ${editable && c.key === 'exec' && tools.includes('exec') && !guarded && html`<p class=${cx('text-2xs text-muted', indent)}>${EXEC_GUARD_ADVICE}</p>`}
      </div>`;
    })}
    <div class="border-t border-line pt-2 flex flex-col gap-1.5">
      ${fields.map((f) => html`<div key=${f.label} class="flex flex-col gap-0.5">
        <div class="flex items-baseline gap-2 text-sm">
          <span class="text-muted w-28 shrink-0">${f.label}</span>
          <span class="flex-1 min-w-0 break-words">${f.value}</span>
        </div>
        ${f.note && html`<p class="text-2xs text-faint pl-[7.5rem]">${f.note}</p>`}
      </div>`)}
    </div>
    <p class="text-2xs text-faint border-t border-line pt-2">${GRANT_NO_PROMISE}</p>
  </div>`;
}

// Policies lists the access policies with their guard blocks. The
// built-ins are read-only; a custom policy's grants and guard block edit
// in PolicyForm (its other fields ride along unchanged on save). A new
// policy starts from no grants and every checkpoint off — the guard is
// opt-in (#127).
function Policies({ policies = [], reload }) {
  const [open, setOpen] = useState('');
  const [adding, setAdding] = useState(false);
  return html`<section class="flex flex-col gap-2">
    <div class="flex items-end gap-3">
      <div class="flex-1 min-w-0"><h3 class="text-base font-medium">Policies</h3>
        <p class="text-xs text-muted">What each policy allows — and how the guard judges it. The built-ins cannot change.</p></div>
      ${!adding && html`<${Button} onClick=${() => setAdding(true)}><${Icon} name="plus" size=${14} /> New policy</${Button}>`}
    </div>
    ${adding && html`<${PolicyForm} taken=${policies.map((p) => p.value)} onCancel=${() => setAdding(false)}
      onSave=${async (id, rules) => { await api.saveAccessPolicy(id, rules); toast('Policy saved.'); setAdding(false); reload(); }} />`}
    ${policies.length > 0 && html`<${Card}>
      ${policies.map((p) => {
        const key = p.value;
        const guard = guardValue(p.rules?.guard);
        return html`<div key=${key}>
          <button type="button" class="w-full flex items-center gap-3 px-4 py-2.5 text-left text-sm hover:bg-raised"
            aria-expanded=${open === key} onClick=${() => setOpen(open === key ? '' : key)}>
            <span class="flex-1 min-w-0">
              <span class="block truncate">${p.text}</span>
              <span class="block text-2xs text-faint truncate">Guard: ${guardSummary(guard)}${guard.sensitiveMcp.length ? ` · sensitive: ${guard.sensitiveMcp.join(', ')}` : ''}</span>
            </span>
            <span class=${cx('text-2xs px-1.5 py-0.5 rounded border', p.builtIn ? 'border-line text-muted' : 'border-accent text-accent')}>${p.builtIn ? 'built-in' : 'custom'}</span>
            <${Icon} name=${open === key ? 'chevronUp' : 'chevronDown'} size=${14} class="text-faint" />
          </button>
          ${open === key && html`<div class="px-4 pb-4 pt-1">
            ${p.builtIn
              ? html`<${PolicyGrants} rules=${p.rules || {}} />
                ${key === 'owner' && html`<p class="text-xs text-muted mb-3">Dormant — the owner policy guards nothing. These instructions apply only where a group's checkpoints or a contact override turn the guard on for the owner.</p>`}
                ${key === 'blocked'
                  ? html`<p class="text-xs text-muted">Blocked contacts are never answered, so the guard never runs.</p>`
                  : html`<${GuardBlock} value=${guard} readOnly onChange=${() => {}} />`}`
              : html`<${PolicyForm} id=${p.value} rules=${p.rules || {}} onCancel=${() => setOpen('')}
                  onSave=${async (id, rules) => { await api.saveAccessPolicy(id, rules); toast('Policy saved.'); setOpen(''); reload(); }} />`}
          </div>`}
        </div>`;
      })}
    </${Card}>`}
  </section>`;
}

// ROOM_FOLDER is the grant that means "the chat's own folder" (server:
// valueobject.AccessRoomFolder). It is a name, never a path, so the form shows
// it as the checkbox below and keeps it out of the folder listing.
const ROOM_FOLDER = '@room';

// NEW_POLICY_RULES is the fixed part of a policy that does not exist yet —
// the fields PolicyForm does not edit — so the grants preview and the save
// body describe the same rules.
const NEW_POLICY_RULES = { mcpServers: [], projects: [], runtimes: ['harness'], memoryScope: 'none', turnsPerDay: 0 };

// PolicyForm edits one custom policy's tool grants, room grant, and guard
// block; saving sends the policy's full rules with those replaced. A new
// policy (no id) is named by the owner — the id is derived from the name,
// shown under the field, and refused when another policy already holds it —
// and starts from no grants and every checkpoint off: the guard is opt-in
// (#127).
function PolicyForm({ id = '', rules = {}, taken = [], onSave, onCancel }) {
  const [name, setName] = useState('');
  const pid = id || name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^[^a-z]+/, '').slice(0, 80).replace(/-+$/, '');
  const [guard, setGuard] = useState(() => (id ? guardValue(rules.guard) : guardValue(null)));
  // Every other folder the policy grants rides along untouched; this form only
  // adds or removes the chat-workspace grant. The grant checkboxes edit the
  // tools list the same way — every other entry and field rides along.
  const [folders, setFolders] = useState(() => (Array.isArray(rules.folders) ? rules.folders : []));
  const [tools, setTools] = useState(() => (Array.isArray(rules.tools) ? rules.tools : []));
  const toggleTool = (key) => setTools(tools.includes(key) ? tools.filter((t) => t !== key) : [...tools, key]);
  const roomFolder = folders.includes(ROOM_FOLDER);
  const otherFolders = folders.filter((f) => f !== ROOM_FOLDER);
  // draftRules is what the grants block previews and the save sends: the
  // policy's rules with the fields this form edits replaced — a new policy's
  // fixed fields are the defaults it would be created with.
  const draftRules = { ...(id ? rules : NEW_POLICY_RULES), tools, folders, guard };
  const [busy, setBusy] = useState(false);
  const save = async () => {
    setBusy(true);
    try {
      await onSave(pid, draftRules);
    } catch (e) { toast(errorText(e), 'error'); }
    setBusy(false);
  };
  // The line under the name field: nothing while the name is empty or is
  // already its own id; an error when no id can be derived or the id is
  // taken; otherwise the id the name will save as.
  const note = !name.trim() ? null
    : !pid ? { bad: true, text: 'Use at least one letter from a to z.' }
    : taken.includes(pid) ? { bad: true, text: `A policy named ${pid} already exists. Choose another name.` }
    : pid !== name ? { bad: false }
    : null;
  return html`<div class="flex flex-col gap-3 text-sm">
    ${!id && html`<${Field} label="Name">
      <${TextInput} value=${name} onInput=${(e) => setName(e.target.value)} placeholder="e.g. Family"
        aria-invalid=${note?.bad || undefined} aria-describedby=${note?.bad ? 'policy-name-note' : undefined} />
      ${note && html`<span id="policy-name-note" class=${note.bad ? 'text-xs text-bad' : 'text-2xs text-faint'}>${note.bad ? note.text : html`Saved as <span class="font-mono">${pid}</span>`}</span>`}
    </${Field}>`}
    <${PolicyGrants} rules=${draftRules} editable onToggleTool=${toggleTool} />
    <div class="flex flex-col gap-1.5">
      <span class="text-muted">Folders</span>
      <${Checkbox} checked=${roomFolder}
        onChange=${(v) => setFolders(v ? [...otherFolders, ROOM_FOLDER] : otherFolders)}>This chat's own folder</${Checkbox}>
      <span class="text-2xs text-faint">Each chat's room works in its own folder; this grants that folder only — combine with Read/Write files.</span>
      ${otherFolders.length > 0 && html`<span class="text-2xs text-faint break-all">Other folders granted: ${otherFolders.join(', ')}</span>`}
    </div>
    <span class="text-muted">Guard</span>
    <${GuardBlock} value=${guard} baseline=${guardValue(rules.guard)} onChange=${setGuard}
      enhanceId=${id ? 'policy:' + id : undefined} name=${id || name.trim()} />
    <div class="flex flex-wrap items-center gap-2">
      <${Button} kind="primary" busy=${busy} disabled=${!pid || taken.includes(pid)} onClick=${save}>Save</${Button}>
      <${Button} kind="ghost" onClick=${onCancel}>Cancel</${Button}>
    </div>
  </div>`;
}
