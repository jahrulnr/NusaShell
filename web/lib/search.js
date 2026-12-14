// Search helper for collections that can grow to thousands of rows.
// normalizeSearchText folds case and every run of - _ . / : or
// whitespace into one space; searchItems AND-matches each query token
// against an item's normalized text and ranks exact hits, then prefix
// hits, then the rest — pinned first and newer first inside a tier. The
// normalized text is cached per (text function, item) in nested
// WeakMaps, so text(item) runs at most once per item per function: text
// must be a module-level function or memoized — an inline arrow gets its
// own cache and pays once per call site. Items must be objects.
const normalizedText = new WeakMap();

const normalizedFor = (text, item) => {
  let byItem = normalizedText.get(text);
  if (!byItem) {
    byItem = new WeakMap();
    normalizedText.set(text, byItem);
  }
  let value = byItem.get(item);
  if (value === undefined) {
    value = normalizeSearchText(text(item));
    byItem.set(item, value);
  }
  return value;
};

export function normalizeSearchText(text) {
  return String(text ?? '')
    .toLowerCase()
    .replace(/[-_.:/\s]+/g, ' ')
    .trim();
}

export function searchItems(items, query, { text, pinned, recency }) {
  const pinnedFn = pinned || (() => false);
  const recencyFn = recency || (() => 0);
  const normalizedQuery = normalizeSearchText(query);
  const tokens = normalizedQuery ? normalizedQuery.split(' ') : [];
  const rows = (items || [])
    .map((item, index) => {
      const row = { item, index, pinned: !!pinnedFn(item), recency: recencyFn(item) ?? 0, tier: 2 };
      if (tokens.length === 0) return row;
      const norm = normalizedFor(text, item);
      if (!tokens.every((token) => norm.includes(token))) return null;
      row.tier = norm === normalizedQuery ? 0 : norm.startsWith(normalizedQuery) ? 1 : 2;
      return row;
    })
    .filter(Boolean);
  rows.sort((a, b) => a.tier - b.tier || Number(b.pinned) - Number(a.pinned) || b.recency - a.recency || a.index - b.index);
  return rows.map((row) => row.item);
}
