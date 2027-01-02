// Model combos, as the editor, the pickers, and the thread read them. A
// combo is an ordered list of models; each turn starts at one and goes on to
// the next when it cannot answer. Everywhere a provider and a model are
// stored, the provider "combo" and the combo's id name one.
import { bindingEndName } from './binding.js';

export const COMBO_PROVIDER = 'combo';

// comboOf is the combo a stored provider and model name, '' for a real model.
export const comboOf = (x) => (x?.providerId === COMBO_PROVIDER ? x.modelId || '' : '');

// comboPick is the picker's own shape for a combo.
export const comboPick = (id) => ({ runtime: 'harness', agentId: '', providerId: COMBO_PROVIDER, modelId: id, effort: 'default', upstream: '' });

// boundTo is what a room record runs on: its combo when it has one, else the
// model it names. A room on a combo also names the member that served last.
export const boundTo = (info) => (info?.comboId
  ? { providerId: COMBO_PROVIDER, modelId: info.comboId }
  : { providerId: info?.providerId || '', modelId: info?.modelId || '' });

export const findCombo = (s, id) => (id ? (s.combos?.items || []).find((c) => c.id === id) || null : null);

// comboName is a combo's name; a list that answered without it says the combo
// is gone, one still loading shows the id.
export function comboName(s, id) {
  const c = findCombo(s, id);
  if (c) return c.name;
  return s.combos?.status === 'ready' ? 'Deleted combo' : id;
}
export const comboGone = (s, id) => !!id && s.combos?.status === 'ready' && !findCombo(s, id);

// MODES are the ways a combo picks the model a turn starts at.
export const MODES = [
  { id: 'ordered', label: 'In order', icon: 'listNumber',
    desc: 'Every turn starts at the first model. The next ones answer only when it cannot.' },
  { id: 'round_robin', label: 'Round robin', icon: 'refresh',
    desc: 'Each turn starts at the next model in the list, so the work is spread evenly.' },
  { id: 'random', label: 'Random', icon: 'shuffle',
    desc: 'Each turn starts at a model picked at random.' },
];
export const modeOf = (id) => MODES.find((m) => m.id === id) || MODES[0];
// MODE_CACHE_NOTE is the price of changing models from turn to turn.
export const MODE_CACHE_NOTE = 'Changing models from turn to turn loses the prompt cache: each model reads the whole thread again, so long threads cost more and start slower.';

// REASON says why a member did not answer, after its name.
const REASON = {
  missing_provider: 'has lost its provider',
  missing_model: 'is no longer offered',
  missing_agent: 'is no longer set up',
  agent_place: 'is an agent and runs on this computer only',
  not_allowed: 'is not allowed for this contact',
  not_local: 'does not run on this computer',
  rate_limited: 'is at its rate limit',
  quota: 'is out of quota',
  credential: 'was refused its sign-in',
  unreachable: 'could not be reached',
  timeout: 'did not answer in time',
  refused: 'would not take the request',
  failed: 'failed',
  broke_off: 'stopped partway through its answer',
  too_long: 'cannot hold this much history',
  no_images: 'cannot see images',
};
export const reasonText = (r) => REASON[r] || 'could not answer';

// MISSING marks the reasons a member is broken everywhere, not only skipped
// in one place.
const MISSING = { missing_provider: 'Provider removed', missing_model: 'No longer offered', missing_agent: 'Agent removed' };
// memberBadges says where a member is passed over: one broken everywhere says
// only that.
export function memberBadges(m) {
  const k = m?.skips || {};
  if (MISSING[k.here]) return [{ tone: 'warn', text: MISSING[k.here], title: 'Every turn passes this model over.' }];
  const out = [];
  if (k.remote === 'agent_place') out.push({ tone: 'faint', text: 'Not on SSH or Docker', title: 'Agents run on this computer only, so a thread elsewhere passes it over.' });
  if (k.localOnly) out.push({ tone: 'faint', text: 'Not in local-only projects', title: 'A project that uses local models only passes it over.' });
  return out;
}

// comboAway is why a combo cannot be picked for a place, '' where one of its
// models can run there. The word is short enough for a row; comboAwayText is
// the server's sentence.
export function comboAway(c, { remote = false, moving = false, localOnly = false } = {}) {
  const r = c?.refused || {};
  if (r.here) return 'combo_empty';
  if (r.remote && remote) return 'ssh';
  if (r.remote && moving) return 'ssh_move';
  if (r.localOnly && localOnly) return 'combo_cloud';
  return '';
}
export function comboAwayText(c, away) {
  const r = c?.refused || {};
  return away === 'combo_empty' ? r.here : away === 'combo_cloud' ? r.localOnly : away === 'ssh' ? r.remote : '';
}

// switchText is the thread's line for a turn another member took over.
export function switchText(record, catalogs) {
  const used = bindingEndName(record?.to, catalogs);
  const passed = (record?.combo?.passed || []).map((p) => `${bindingEndName(p, catalogs)} ${reasonText(p.reason)}`);
  if (!used || !passed.length) return '';
  return `Switched to ${used}: ${passed.join(', ')}.`;
}

// memberKey names a member by what it runs; a combo lists each one once.
export const memberKey = (m) => JSON.stringify([m?.agentId || '', m?.providerId || '', m?.modelId || '']);

// moveMember is the list with one member moved to another place.
export function moveMember(list, from, to) {
  if (from === to || from < 0 || to < 0 || from >= list.length || to >= list.length) return list;
  const out = [...list];
  out.splice(to, 0, ...out.splice(from, 1));
  return out;
}

// dropIndex is the place a dragged row lands: past every row whose middle its
// own middle has crossed. rects are the rows' tops and heights before the
// drag, from is the row held, and dy how far it moved.
export function dropIndex(rects, from, dy) {
  const middle = (r) => r.top + r.height / 2;
  const held = middle(rects[from]) + dy;
  let to = from;
  while (to < rects.length - 1 && held > middle(rects[to + 1])) to++;
  while (to > 0 && held < middle(rects[to - 1])) to--;
  return to;
}
