// A small least-recently-used map for the module-level caches the web
// client keeps per key — paged collection state, list scroll position.
// `get` marks the key most recent; `set` past the limit evicts the least
// recent key. `has` does not change recency.
export function createLru(limit = 50) {
  const entries = new Map();
  return {
    get(key) {
      if (!entries.has(key)) return undefined;
      const value = entries.get(key);
      entries.delete(key);
      entries.set(key, value);
      return value;
    },
    set(key, value) {
      entries.delete(key);
      entries.set(key, value);
      while (entries.size > limit) entries.delete(entries.keys().next().value);
    },
    delete(key) {
      return entries.delete(key);
    },
    has(key) {
      return entries.has(key);
    },
    get size() {
      return entries.size;
    },
  };
}
