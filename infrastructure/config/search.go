package config

// SearchConfig holds thread-search settings. The embedding role decides
// whether meaning search runs; these switches only shape what is indexed.
type SearchConfig struct {
	// Backfill indexes thread messages written before the embedding role was
	// set. Off: only messages written after it are searchable by meaning.
	Backfill bool `json:"backfill"`
}

func (c *SearchConfig) Normalize() { ApplyDefaults(c) }
