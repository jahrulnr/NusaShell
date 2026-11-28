// Agent/provider model ids under the parameterized picker: a composite
// wire form such as "gpt-6-luna[max]" or
// "gpt-6-luna[context=256k,reasoning_effort=high]" is not a model id the
// turn accepts. It splits into a short base id plus session parameters.
// The picker shows one row per base; effort and related knobs stay in
// the session panel.

const EFFORTS = new Set(['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']);

// parseCompositeModelId splits an id that carries bracket parameters.
// A bare short id returns itself with empty params.
export function parseCompositeModelId(id) {
  const raw = String(id || '');
  const m = /^([^\[\]]+)\[([^\]]*)\]$/.exec(raw);
  if (!m) return { base: raw, params: {}, composite: false };
  const base = m[1];
  const inner = m[2].trim();
  const params = {};
  if (!inner) return { base, params, composite: true };
  if (!inner.includes('=')) {
    params.reasoning_effort = inner;
    return { base, params, composite: true };
  }
  for (const part of inner.split(',')) {
    const eq = part.indexOf('=');
    if (eq < 0) {
      const key = part.trim();
      if (key) params[key] = 'true';
      continue;
    }
    params[part.slice(0, eq).trim()] = part.slice(eq + 1).trim();
  }
  return { base, params, composite: true };
}

// shortModelName strips a trailing "(effort)" label from a display name
// so five Luna effort rows share one title.
export function shortModelName(name, baseId = '') {
  const n = String(name || '').trim();
  if (!n) return baseId || '';
  const stripped = n.replace(/\s*\((?:none|minimal|low|medium|high|xhigh|max)\)\s*$/i, '').trim();
  return stripped || n;
}

// groupCatalogModels collapses per-effort composite rows into one row per
// base id. source is "agent" or "provider" — the panel names where the
// effort choices came from when they were split out of the catalog.
export function groupCatalogModels(models, { source = 'agent' } = {}) {
  const map = new Map();
  for (const m of models || []) {
    const { base, params, composite } = parseCompositeModelId(m.id);
    let g = map.get(base);
    if (!g) {
      g = {
        id: base,
        name: shortModelName(m.name, base),
        current: false,
        contextWindow: m.contextWindow || 0,
        efforts: [],
        source,
        fromComposite: false,
        hasShort: false,
      };
      map.set(base, g);
    }
    if (!composite) {
      g.hasShort = true;
      if (m.name) g.name = m.name;
    } else {
      g.fromComposite = true;
      if (!g.hasShort) g.name = shortModelName(m.name, base);
    }
    const effort = params.reasoning_effort || '';
    if (effort && !g.efforts.includes(effort)) g.efforts.push(effort);
    if (m.current) g.current = true;
    if ((m.contextWindow || 0) > (g.contextWindow || 0)) g.contextWindow = m.contextWindow;
  }
  // Prefer a stable effort order when the catalog listed them out of order.
  const order = [...EFFORTS];
  for (const g of map.values()) {
    g.efforts.sort((a, b) => {
      const ia = order.indexOf(a);
      const ib = order.indexOf(b);
      if (ia < 0 && ib < 0) return a.localeCompare(b);
      if (ia < 0) return 1;
      if (ib < 0) return -1;
      return ia - ib;
    });
  }
  return [...map.values()];
}

// modelRowId is the short id the picker stores and the turn accepts —
// never a composite with "[".
export function modelRowId(id) {
  return parseCompositeModelId(id).base;
}
