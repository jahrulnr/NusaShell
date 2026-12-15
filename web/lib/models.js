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
    // An aggregator variant entry groups by the canonical id the server
    // sent; the client never parses the model id for it. Entries without
    // both fields keep the composite-base key.
    const variant = m.variant && typeof m.variant === 'object' ? m.variant : null;
    const keyed = !!(variant && m.canonical);
    const { base, params, composite } = parseCompositeModelId(m.id);
    const key = keyed ? String(m.canonical) : base;
    let g = map.get(key);
    if (!g) {
      g = {
        id: keyed ? '' : base,
        name: keyed ? '' : shortModelName(m.name, base),
        current: false,
        contextWindow: m.contextWindow || 0,
        efforts: [],
        source,
        fromComposite: false,
        hasShort: false,
      };
      if (keyed) {
        g.variantGroup = true;
        g.memberIds = {};
        g._members = [];
      }
      map.set(key, g);
    }
    if (keyed) {
      g._members.push(m);
      if (m.current) g.current = true;
      if ((m.contextWindow || 0) > (g.contextWindow || 0)) g.contextWindow = m.contextWindow;
      continue;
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
  // Variant groups resolve their fields from the members' server-sent
  // variant markers: id is a concrete member id (the default pick), and
  // memberIds maps each effort — '' for the no-effort member — to the
  // member the turn should send, preferring a non-fast member on ties.
  for (const [key, g] of map) {
    const members = g._members;
    if (!members) continue;
    const effortOf = (m) => (m.variant && m.variant.effort) || '';
    const isFast = (m) => m.variant.fast === true;
    const seen = new Set();
    for (const m of members) {
      const e = effortOf(m);
      if (e && !seen.has(e)) { seen.add(e); g.efforts.push(e); }
    }
    const memberIds = {};
    const slot = (effort) => {
      const cands = members.filter((m) => effortOf(m) === effort);
      const pick = cands.find((m) => !isFast(m)) || cands[0];
      if (pick) memberIds[effort] = pick.id;
    };
    slot('');
    for (const e of g.efforts) slot(e);
    g.memberIds = memberIds;
    g.id = (members.find((m) => !effortOf(m) && !isFast(m))
      || members.find((m) => !isFast(m))
      || members[0]).id;
    g.name = shortModelName(members[0].name, key);
    g.hasShort = true;
    delete g._members;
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

// variantModelId resolves a variant group's effort choice to the concrete
// member id the turn sends. It reads memberIds only — it never builds an
// id string — and falls back to the group's default member id.
export function variantModelId(group, effort) {
  const ids = (group && group.memberIds) || {};
  const id = ids[effort || ''];
  return id || (group ? group.id : '');
}

// modelRowId is the short id the picker stores and the turn accepts —
// never a composite with "[".
export function modelRowId(id) {
  return parseCompositeModelId(id).base;
}

// normalizeSearch is the picker's query normal form: lower-case, the
// separators - _ . / : become spaces, and whitespace runs collapse.
export function normalizeSearch(text) {
  return String(text || '')
    .toLowerCase()
    .replace(/[-_./:]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();
}

// rankModels filters a flat catalog to the rows matching query and orders
// them for the picker. Every whitespace-separated token of the normalized
// query must match (AND). A row's tier is the first that applies:
//   0 exact    — normalized name or id equals the normalized query
//   1 prefix   — normalized name or id starts with the normalized query
//   2 contains — every token appears in the normalized "name id" haystack
//   3 provider — every token appears in the name/id haystack plus the
//                normalized provider name, but not all in name/id alone
// Within a tier, pinned rows come first, then recent, then the rest; ties
// keep input order (the sort is stable). opts.scope narrows to one
// providerId before matching; an empty query returns the scoped rows in
// input order with no reordering. The input array and its rows are never
// mutated.
export function rankModels(models, query, opts) {
  const { scope = '', pins = [], recents = [] } = opts || {};
  const list = (models || []).filter((m) => !scope || m.providerId === scope);
  const q = normalizeSearch(query);
  const tokens = q ? q.split(' ') : [];
  if (!tokens.length) return list;

  const pinSet = new Set(pins || []);
  const recentSet = new Set(recents || []);
  const hits = [];
  for (const m of list) {
    const nameN = normalizeSearch(m.name);
    const idN = normalizeSearch(m.id);
    const nameHay = normalizeSearch(`${m.name || ''} ${m.id || ''}`);
    const provHay = `${nameHay} ${normalizeSearch(m.providerName)}`;
    let tier = -1;
    if (nameN === q || idN === q) tier = 0;
    else if (nameN.startsWith(q) || idN.startsWith(q)) tier = 1;
    else if (tokens.every((t) => nameHay.includes(t))) tier = 2;
    else if (tokens.every((t) => provHay.includes(t))) tier = 3;
    if (tier < 0) continue;
    hits.push({ m, tier, cls: pinSet.has(m.id) ? 0 : recentSet.has(m.id) ? 1 : 2 });
  }
  hits.sort((a, b) => a.tier - b.tier || a.cls - b.cls);
  return hits.map((h) => h.m);
}
