// Binding health for the model chip and the turn's fallback notice (BL-35).
//
// Every sentence here is the one in design/model-fallback/ACCEPTANCE.txt; the
// surfaces only choose which one applies. Nothing is claimed from a catalog
// that has not answered: a broken binding is only marked once the catalog the
// room's runtime reads is ready, and a failed read says it could not check.
const BROKEN = new Set(['missing_provider', 'missing_model', 'missing_agent']);

export const COULD_NOT_CHECK = 'Could not check this model.';

export function bindingStatus(info) {
  const s = info && typeof info.bindingStatus === 'string' ? info.bindingStatus : '';
  return s || 'ok';
}

export function isBindingBroken(info) {
  return BROKEN.has(bindingStatus(info));
}

export function isAgentGone(info) {
  return bindingStatus(info) === 'missing_agent';
}

// The catalog a room's binding is judged against.
export function bindingCatalog(runtime) {
  return runtime === 'agent' ? 'agents' : 'providers';
}

// catalogState answers the loader's own word for that catalog: 'loading',
// 'ready', or 'error'. Absent state is 'loading' — nothing has answered yet.
export function catalogState(state, runtime) {
  const box = state && state[bindingCatalog(runtime)];
  return (box && box.status) || 'loading';
}

export const catalogChecked = (state, runtime) => catalogState(state, runtime) === 'ready';
export const catalogFailed = (state, runtime) => catalogState(state, runtime) === 'error';

// modelLabel is the name a person reads for a stored model id: the catalog's
// own name when it is there, else the id the room still points at.
export function modelLabel(providers, providerId, modelId) {
  const rows = (providers && providers.items) || [];
  const p = rows.find((x) => x && x.id === providerId);
  const m = p && (p.models || []).find((x) => x && x.id === modelId);
  return (m && (m.name || m.id)) || modelId || '';
}

// agentLabel is an agent's display name from the agents catalog, else its id.
export function agentLabel(agents, agentId) {
  const rows = (agents && agents.items) || [];
  const a = rows.find((x) => x && x.id === agentId);
  return (a && (a.name || a.id)) || agentId || '';
}

// providerLabel is a provider's display name from the catalog, else its id.
export function providerLabel(providers, providerId) {
  const rows = (providers && providers.items) || [];
  const p = rows.find((x) => x && x.id === providerId);
  return (p && (p.name || p.id)) || providerId || '';
}

// replyName names who wrote a stored reply as "provider/model". An agent's
// model id is shown as the agent reports it.
export function replyName(author, catalogs) {
  if (!author) return '';
  const agent = !!author.agentId;
  const who = agent ? agentLabel(catalogs && catalogs.agents, author.agentId) : providerLabel(catalogs && catalogs.providers, author.providerId);
  const model = agent ? author.modelId || '' : modelLabel(catalogs && catalogs.providers, author.providerId, author.modelId);
  return [who, model].filter(Boolean).join('/');
}

// bindingName names what the room points at, in the words a person reads.
export function bindingName(info, catalogs) {
  if (!info) return '';
  if (info.runtime === 'agent') return agentLabel(catalogs && catalogs.agents, info.agentId);
  return modelLabel(catalogs && catalogs.providers, info.providerId, info.modelId);
}

// previewName names the role's binding a send would use.
export function previewName(preview, catalogs) {
  if (!preview) return '';
  if (preview.agentId) return agentLabel(catalogs && catalogs.agents, preview.agentId);
  return modelLabel(catalogs && catalogs.providers, preview.providerId, preview.modelId);
}

// chipName is what the model chip says. The stored name always; the marker
// only once the catalog answered, so a pending read never flashes "unavailable"
// and a failed one never claims the model is gone.
export function chipName(label, info, checked) {
  const name = label || '';
  return isBindingBroken(info) && checked ? `${name} · unavailable` : name;
}

// bindingSentence is the composer's own line, and only while the binding is
// broken. Empty when there is nothing truthful to say.
//
// links is 'none' when the room has no chat linked, 'some' when it has one,
// and 'unknown' while that read is in flight or failed. A channel-linked room
// gets no preview on the wire (the role depends on where the turn comes from),
// and claiming "nothing is set to fall back to" there would be a guess.
export function bindingSentence({ info, catalogs, checked, links = 'unknown' } = {}) {
  if (!isBindingBroken(info)) return '';
  if (!checked) return '';
  if (isAgentGone(info)) {
    return 'This room\'s agent is gone. A provider model cannot stand in for an agent, and nothing will run until you choose one.';
  }
  const preview = info.bindingFallback;
  if (preview && (preview.modelId || preview.agentId)) {
    return `This room's model is no longer in the catalog. Your next message will use ${previewName(preview, catalogs)} from your ${preview.role} setting; this room keeps its own binding.`;
  }
  if (links === 'none') {
    return 'This room\'s model is no longer in the catalog, and nothing is set to fall back to. Pick a model to send again.';
  }
  return '';
}

// missingRowTitle is the picker's first line for the stored choice.
export function missingRowTitle(name) {
  return `${name} — no longer available`;
}

// fallbackOffer is the one-click rebind the picker offers, and '' when the
// preview names nothing.
export function fallbackOffer(info, catalogs) {
  const preview = info && info.bindingFallback;
  if (!isBindingBroken(info) || !preview) return '';
  const name = previewName(preview, catalogs);
  return name ? `Use ${name}` : '';
}

// bindingEndName names one end of a stored record: an agent with the model it
// ran, or a provider's model.
export function bindingEndName(end, catalogs) {
  if (!end) return '';
  if (!end.agentId) return modelLabel(catalogs && catalogs.providers, end.providerId, end.modelId);
  const name = agentLabel(catalogs && catalogs.agents, end.agentId);
  return end.modelId ? `${name} · ${end.modelId}` : name;
}

// fallbackNoticeText is the turn's own row (S7), rendered from the record —
// never from the message text. Empty when the record is not a fallback.
export function fallbackNoticeText(record, catalogs) {
  if (!record || !record.to) return '';
  const used = record.to.agentId
    ? agentLabel(catalogs && catalogs.agents, record.to.agentId)
    : modelLabel(catalogs && catalogs.providers, record.to.providerId, record.to.modelId);
  const missing = record.from && record.from.agentId
    ? agentLabel(catalogs && catalogs.agents, record.from.agentId)
    : modelLabel(catalogs && catalogs.providers, record.from && record.from.providerId, record.from && record.from.modelId);
  if (!used || !missing) return '';
  return `This turn ran on ${used} from your ${record.role} setting. ${missing} is no longer available; this room still points at it.`;
}

// bindingFact is the sidebar badge's sentence: the fact, not the role. A role
// only matters to a preview, and the list projection withholds one for a
// linked room — so the badge never needs a second read.
export function bindingFact(info) {
  const st = bindingStatus(info);
  if (st === 'missing_agent') return 'This room\'s agent is gone.';
  if (st === 'missing_provider' || st === 'missing_model') return 'This room\'s model is no longer in the catalog.';
  return '';
}
