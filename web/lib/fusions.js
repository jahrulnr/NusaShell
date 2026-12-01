// Fusions, as the editor and the model picker read them: how a side runs in
// words, what a side saves and what it keeps when its runtime changes. Pure,
// so the rules are testable without a page.

const cap = (s) => (s ? s[0].toUpperCase() + s.slice(1) : s);

// The agent option catalogs the editor has read, by agent id: each option's
// name and its choices' names, so a summary says "Bypass permissions" rather
// than the raw value. A catalog the editor has not read is absent, and the
// summary keeps the raw value.
const catalogs = new Map();

// rememberOptionCatalog keeps the options an agent offered when they were read.
export function rememberOptionCatalog(agentId, options) {
  if (agentId && Array.isArray(options)) catalogs.set(agentId, options);
}

// sideSummary says how a side runs, in words: its effort on a provider model,
// its picked options on an agent (display names when the catalog is known).
// "Defaults" when nothing is set.
export function sideSummary(side) {
  if (side?.agentId) {
    const picks = side.options || [];
    if (!picks.length) return 'Defaults';
    const catalog = catalogs.get(side.agentId) || [];
    return picks.map(({ id, value }) => {
      const opt = catalog.find((o) => o.id === id);
      if (opt?.type === 'boolean') return value === 'true' ? 'On' : 'Off';
      return opt?.choices?.find((c) => c.value === value)?.name || value;
    }).join(' · ');
  }
  if (side?.providerId && side.effort) return cap(side.effort);
  return 'Defaults';
}

// sideBody is a side as the fusion API takes it: a provider side keeps its
// effort, an agent side keeps its options; the other kind's settings are
// dropped.
export function sideBody(side) {
  if (side.agentId) return { agentId: side.agentId, modelId: side.modelId || '', options: side.options || [] };
  return { providerId: side.providerId || '', modelId: side.modelId || '', effort: side.effort || '' };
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
