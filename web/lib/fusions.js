// Fusions, as the editor and the model picker read them: how a side runs in
// words, what a side saves and what it keeps when its runtime changes. Pure,
// so the rules are testable without a page.

import { comboOf } from './combos.js';

const cap = (s) => (s ? s[0].toUpperCase() + s.slice(1) : s);

// The agent option catalogs the editor has read, by agent id: each option's
// name, category, and its choices' names, so the picker footer says "Medium"
// rather than the raw value. A catalog the editor has not read is absent, and
// the footer keeps the raw value.
const catalogs = new Map();

// rememberOptionCatalog keeps the options an agent offered when they were read.
export function rememberOptionCatalog(agentId, options) {
  if (agentId && Array.isArray(options)) catalogs.set(agentId, options);
}

// sideEffort says how hard a side thinks: its effort on a provider model, or
// the effort-like pick an agent carries. The catalog's display name wins when
// it is known; the raw value is better than inventing one when it is not.
export function sideEffort(side) {
  if (side?.agentId) {
    const picks = side.options || [];
    const catalog = catalogs.get(side.agentId) || [];
    const optionOf = (pick) => catalog.find((o) => o.id === pick.id);
    const pick = picks.find((p) => optionOf(p)?.category === 'thought_level')
      || picks.find((p) => /effort|thought|reason/i.test(p.id));
    if (!pick) return 'Default effort';
    return optionOf(pick)?.choices?.find((c) => c.value === pick.value)?.name || pick.value || 'Default effort';
  }
  if (comboOf(side)) return 'Each model its own';
  if (side?.providerId && side.effort) return cap(side.effort);
  return 'Default effort';
}

// sideBody is a side as the fusion API takes it: a provider side keeps its
// effort, an agent side keeps its options; the other kind's settings are
// dropped.
export function sideBody(side) {
  if (side.agentId) return { agentId: side.agentId, modelId: side.modelId || '', options: side.options || [] };
  return { providerId: side.providerId || '', modelId: side.modelId || '', effort: side.effort || '' };
}

// NO_SIDE is a side with nothing picked, as the editor drafts it.
export const NO_SIDE = Object.freeze({ agentId: '', providerId: '', modelId: '' });

// sidePicked says a side names a whole runtime: an agent, or a provider and
// its model.
export const sidePicked = (side) => !!(side?.agentId || (side?.providerId && side?.modelId));

// fusionSides lists the sides a fusion has, each with the name the owner reads:
// the lead, the sidekick, and the critic when there is one.
export function fusionSides(f) {
  const sides = [['Lead', f.lead], ['Sidekick', f.sidekick]];
  if (sidePicked(f.critic)) sides.push(['Critic', f.critic]);
  return sides;
}

// sideFromPick is the side a runtime pick makes. The settings of the side it
// replaces survive only when the runtime is the same (a new model on the same
// agent or provider keeps its options or effort); a new runtime starts clear.
export function sideFromPick(prev, pick) {
  const same = (prev.agentId || '') === (pick.agentId || '') && (prev.providerId || '') === (pick.providerId || '');
  if (!same) return { ...pick };
  const out = { ...pick };
  if (prev.effort) out.effort = prev.effort;
  if (prev.options?.length) out.options = prev.options;
  return out;
}

// The sidekick wait settings the fusion editor drafts. The server owns the
// rules — a whole number of minutes from 1 to 1440, a 30-second margin only
// from 5 minutes up, and unlimited waits only for progress-capable clients —
// and rejects what these helpers refuse to coerce.
export const WAIT_TARGET_DEFAULT_MINUTES = 5;
export const WAIT_UNLIMITED_DEFAULT = true;

// parseWaitTarget reads the editor's draft: ASCII digits forming a whole
// number from 1 to 1440, or null for anything else. Empty, fractional,
// signed, and out-of-range drafts stay drafts — never coerced values.
export function parseWaitTarget(draft) {
  if (typeof draft !== 'string' || !/^[0-9]+$/.test(draft)) return null;
  const minutes = Number(draft);
  return minutes >= 1 && minutes <= 1440 ? minutes : null;
}

// waitEffectiveSeconds is the window a valid target produces: the full
// minute count under 5, and 30 seconds less from 5 minutes up.
export function waitEffectiveSeconds(minutes) {
  return minutes < 5 ? minutes * 60 : minutes * 60 - 30;
}

// fusionHasAgent says whether the lead or the sidekick runs an agent. Agents
// run on this computer only, so a fusion carrying one can never leave the
// local machine — the picker's "away" mark and the Runs on field read this. The
// critic does not count: a thread runs without it.
export function fusionHasAgent(f) {
  return !!(f?.lead?.agentId || f?.sidekick?.agentId);
}

// SIDES is what the client knows about the two rooms that work for a
// fusion's lead: the sidekick does the hands-on work, the critic reviews.
// `of` names the lead's room id on a side room's info, `id` the side
// room's id on the lead's. The copy that differs per side — the stop
// dialog, the strip, the open hints — lives here too, so a row or a view
// reads it instead of branching on the role.
export const SIDES = {
  sidekick: {
    noun: 'Sidekick',
    of: 'sidekickOf',
    id: 'sidekickId',
    stopTitle: 'Stop the sidekick?',
    stopBody: 'Its current work ends here. What it has read and done stays for the next handoff.',
    openHint: "Open the sidekick's thread",
    opensHint: 'Sidekick opens on first handoff',
    stripWide: 'Fusion sidekick. Its lead hands it work here; a message you type goes to the sidekick only.',
    stripNarrow: 'Sidekick thread — what you type here goes to the sidekick, not the lead.',
  },
  critic: {
    noun: 'Critic',
    of: 'criticOf',
    id: 'criticId',
    stopTitle: 'Stop the critic?',
    stopBody: 'This review ends here and the lead goes on without it.',
    openHint: "Open the critic's thread",
    stripWide: 'Fusion critic. Its lead asks for reviews here; a message you type goes to the critic only.',
    stripWideCleared: 'Fusion critic. Its lead asks for reviews here, and the room is emptied before each one. A message you type goes to the critic only.',
    stripNarrow: 'Critic thread — what you type here goes to the critic, not the lead.',
  },
};

// sideRole answers which fusion side a room works for, from the marks its
// record carries — '' for every other room. A record naming both keeps the
// sidekick, the same precedence the domain's RoomMarks.Role gives.
export function sideRole(info) {
  if (info?.sidekickOf) return 'sidekick';
  if (info?.criticOf) return 'critic';
  return '';
}

// leadOf answers the lead's room id a side room names, or ''.
export function leadOf(info) {
  const role = sideRole(info);
  return role ? info[SIDES[role].of] || '' : '';
}

// parentField names the info field that points a room at the one it belongs
// to: a side room's lead, or NusaBoss for its heartbeat watch room. '' for a
// room that stands alone.
export function parentField(info) {
  const role = sideRole(info);
  if (role) return SIDES[role].of;
  return info?.watchOf ? 'watchOf' : '';
}

// parentOf answers the id of the room this one belongs to, or ''.
export const parentOf = (info) => info?.[parentField(info)] || '';

// roomFusion says which fusion decides how a room runs, or null when the room
// runs its own picks. A side room names its fusion in sideFusionId and runs
// the side its role marks; a lead names it in the selection and runs the lead
// side. `fusion` and `side` are null while the fusion list is still unread:
// the room is fusion-owned either way, so no caller offers or shows its own
// picks in the meantime. A lead's fusion missing from a list that was read is
// gone, and the room runs its own picks.
export function roomFusion(info, sel, fusions) {
  info = info || {};
  sel = sel || {};
  const items = fusions?.items || [];
  const role = sideRole(info);
  if (role) {
    if (!info.sideFusionId) return null;
    const fusion = items.find((f) => f.id === info.sideFusionId) || null;
    return { role, id: info.sideFusionId, fusion, side: fusion?.[role] || null };
  }
  if (sel.fusionId) {
    const fusion = items.find((f) => f.id === sel.fusionId) || null;
    if (fusions?.status === 'ready' && !fusion) return null;
    return { role: 'lead', id: sel.fusionId, fusion, side: fusion?.lead || null };
  }
  return null;
}
