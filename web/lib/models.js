// Agent/provider model ids under the parameterized picker: a composite
// wire form such as "gpt-6-luna[max]" or
// "gpt-6-luna[context=256k,reasoning_effort=high]" is not a model id the
// turn accepts. It splits into a short base id plus session parameters.
// The picker shows one row per base; effort and related knobs stay in
// the session panel.
import { normalizeSearchText } from './search.js';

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
        // away is the server's local-models verdict for the row (ADR-0021):
        // a group takes the first member's non-empty one — variant members
        // of one model share provider and endpoint, so they agree.
        away: m.away || '',
      };
      if (keyed) {
        g.variantGroup = true;
        g.variants = [];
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
    // A server-sent members row is already a group: its id is the group
    // key — the value the picker selects — and each member carries the
    // advertised composite id plus its undeclared option picks. The client
    // never parses those ids; the fields the server sent are the contract.
    if (Array.isArray(m.members) && m.members.length > 0) {
      if (!g._acpMembers) {
        g._acpMembers = [];
        g.variantGroup = true;
        g.memberGroup = true;
      }
      for (const mm of m.members) g._acpMembers.push(mm);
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
  // Every group resolves to one internal shape: variantKeys lists the
  // group's keys in control order and variantMembers lists each member's
  // advertised id with its values keyed by those keys. A member's values
  // equal the selection on every key — a key a member does not carry
  // compares as absent.
  for (const [key, g] of map) {
    // Server member rows: keys are the option ids in order of first
    // appearance across members; values are each member's options verbatim.
    const acpMembers = g._acpMembers;
    if (acpMembers) {
      const keys = [];
      const seenKeys = new Set();
      const members = [];
      for (const mm of acpMembers) {
        if (!mm || typeof mm.id !== 'string' || !mm.id) continue;
        const values = {};
        for (const o of Array.isArray(mm.options) ? mm.options : []) {
          if (!o || typeof o.id !== 'string' || !o.id) continue;
          values[o.id] = String(o.value ?? '');
          if (!seenKeys.has(o.id)) {
            seenKeys.add(o.id);
            keys.push({ key: o.id });
          }
        }
        members.push({ id: mm.id, values });
      }
      g.variantKeys = keys;
      g.variantMembers = members;
      g.hasShort = true;
      delete g._acpMembers;
      continue;
    }
    const members = g._members;
    if (!members) continue;
    const effortOf = (m) => (m.variant && m.variant.effort) || '';
    const routeOf = (m) => (m.variant && m.variant.route) || '';
    const isFast = (m) => m.variant.fast === true;
    const seen = new Set();
    const routes = new Set();
    const fasts = new Set();
    for (const m of members) {
      const e = effortOf(m);
      if (e && !seen.has(e)) { seen.add(e); g.efforts.push(e); }
      const f = isFast(m);
      routes.add(routeOf(m));
      fasts.add(f);
      g.variants.push({ id: m.id, effort: e, fast: f, route: routeOf(m) });
    }
    g.routes = [...routes];
    g.fasts = [...fasts].sort();
    g.id = (members.find((m) => !effortOf(m) && !isFast(m))
      || members.find((m) => !isFast(m))
      || members[0]).id;
    g.name = shortModelName(members[0].name, key);
    g.hasShort = true;
    // The same internal shape the server member rows produce: keys in
    // the order the picker's controls already draw them (effort, route,
    // fast) and each member's marker values keyed by those keys.
    g.variantKeys = [{ key: 'effort' }, { key: 'route' }, { key: 'fast' }];
    g.variantMembers = g.variants.map((v) => ({
      id: v.id,
      values: { effort: v.effort, fast: v.fast, route: v.route },
    }));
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

// variantModelId resolves a group's key→value selection to the concrete
// member id the turn sends. A selection resolves only when a member's
// values equal it on every key the group has — a key a member does not
// carry compares as absent. The answer is an advertised member id or
// null: it never builds an id string and never falls back to another
// member, so a combination the members do not carry is not selectable.
export function variantModelId(group, selection) {
  const g = group || {};
  const sel = selection || {};
  const keys = g.variantKeys || [];
  const hit = (g.variantMembers || []).find((m) =>
    keys.every((k) => (m.values[k.key] ?? '') === (sel[k.key] ?? '')));
  return hit ? hit.id : null;
}

// variantOptions lists, for each of a group's keys, every value any member
// carries — the offered set is the group's own, not the values reachable
// from one selection (#285 design B re-pick). A member that does not carry
// a key compares as absent: the empty value is offered only when some
// member lacks the key. Values follow the group's canonical order where
// one exists (efforts sorted, routes and fasts in first-appearance order)
// and advertised member order otherwise. keys lists every group key —
// a key whose whole group carries one value offers no choice, and the
// picker's one-value rule hides its control.
export function variantOptions(group) {
  const g = group || {};
  const keys = g.variantKeys || [];
  const members = g.variantMembers || [];
  const at = (m, k) => m.values[k] ?? '';
  const orderOf = { effort: g.efforts, route: g.routes, fast: g.fasts };
  const out = [];
  for (const k of keys) {
    const vals = [];
    const seen = new Set();
    for (const m of members) {
      const v = at(m, k.key);
      if (!seen.has(v)) {
        seen.add(v);
        vals.push(v);
      }
    }
    if (!vals.length) continue;
    const canon = orderOf[k.key];
    if (canon && canon.length) {
      const pos = new Map(canon.map((v, i) => [v, i]));
      vals.sort((a, b) => (pos.get(a) ?? vals.length) - (pos.get(b) ?? vals.length));
    }
    out.push({ key: k.key, values: vals });
  }
  return { keys: out };
}

// variantRepick resolves one control change to the member the turn sends
// (#285 design B re-pick, owner-approved). Given the current selection —
// a key→value map over the group's keys, absent comparing as '' — and a
// change of key to value:
//   a. S' = S with S'[key] = value. A member matching S' on every group
//      key wins outright; every other value stays as it is.
//   b. Otherwise the candidates are the members carrying value for key —
//      step b always finds one because a control offers only values some
//      member carries; when it does not, the function returns null and
//      the picker sends nothing rather than building an id. The winner
//      matches the most of S's other keys (absent compares as absent);
//      ties go to the earlier member in advertised order.
// The answer is { id, member, changed }: id is the advertised member id —
// never a built string — member is that member's {id, values} record, and
// changed lists the group keys, other than the one changed, whose value
// the new member carries differently than S. An exact hit has changed [].
export function variantRepick(group, selection, key, value) {
  const g = group || {};
  const sel = selection || {};
  const keys = g.variantKeys || [];
  const members = g.variantMembers || [];
  if (!keys.some((k) => k.key === key)) return null;
  const at = (m, k) => m.values[k] ?? '';
  const selAt = (k) => sel[k] ?? '';
  const s2 = { ...sel, [key]: value };
  const exactId = variantModelId(g, s2);
  if (exactId) {
    return { id: exactId, member: members.find((m) => m.id === exactId), changed: [] };
  }
  let best = null;
  let bestScore = -1;
  for (const m of members) {
    if (at(m, key) !== value) continue;
    let score = 0;
    for (const k of keys) {
      if (k.key !== key && at(m, k.key) === selAt(k.key)) score++;
    }
    if (score > bestScore) {
      bestScore = score;
      best = m;
    }
  }
  if (!best) return null;
  const changed = keys
    .filter((k) => k.key !== key && at(best, k.key) !== selAt(k.key))
    .map((k) => k.key);
  return { id: best.id, member: best, changed };
}

// hasLocalTextModel answers whether any listed provider model can serve a
// local-models-only project's text calls: admissible under the wire's `away`
// verdict and carrying the text modality.
export const hasLocalTextModel = (s) => (s.providers?.items || []).some((p) =>
  (p.models || []).some((m) => !m.away && (m.inputModalities || []).includes('text')));

// modelRowId is the short id the picker stores and the turn accepts —
// never a composite with "[".
export function modelRowId(id) {
  return parseCompositeModelId(id).base;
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
  const q = normalizeSearchText(query);
  const tokens = q ? q.split(' ') : [];
  if (!tokens.length) return list;

  const pinSet = new Set(pins || []);
  const recentSet = new Set(recents || []);
  const hits = [];
  for (const m of list) {
    const nameN = normalizeSearchText(m.name);
    const idN = normalizeSearchText(m.id);
    const nameHay = normalizeSearchText(`${m.name || ''} ${m.id || ''}`);
    const provHay = `${nameHay} ${normalizeSearchText(m.providerName)}`;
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
