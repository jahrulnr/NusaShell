package valueobject

import (
	"slices"
	"strings"
	"time"
	"unicode"
)

// BenchmarkSource identifies one leaderboard feed the installation
// caches: SWE-bench Verified (% resolved) and LMArena Text overall
// (rating). The set is closed — a new source is a new constant here and
// a new fetcher, never a string a caller invents.
type BenchmarkSource string

const (
	SourceSwebench BenchmarkSource = "swebench"
	SourceArena    BenchmarkSource = "arena"
)

func (s BenchmarkSource) String() string { return string(s) }

// Name is the display label a view shows for the source.
func (s BenchmarkSource) Name() string {
	switch s {
	case SourceSwebench:
		return "SWE-bench"
	case SourceArena:
		return "LMArena"
	}
	return string(s)
}

// URL is the canonical public page of the leaderboard — the attribution
// link a view renders, not the fetch endpoint.
func (s BenchmarkSource) URL() string {
	switch s {
	case SourceSwebench:
		return "https://www.swebench.com"
	case SourceArena:
		return "https://huggingface.co/datasets/lmarena-ai/leaderboard-dataset"
	}
	return ""
}

// Tier is the capability bucket a model lands in. Unknown is a verdict,
// not an absence: it says the sources ran and could not place the model.
type Tier string

const (
	TierFrontier Tier = "frontier"
	TierMid      Tier = "mid"
	TierSmall    Tier = "small"
	TierUnknown  Tier = "unknown"
)

func (t Tier) String() string { return string(t) }

// ParseTier reads a tier from configuration input. Every declared value
// parses, including unknown — callers deciding what an owner may write
// apply their own narrower rule.
func ParseTier(raw string) (Tier, bool) {
	switch t := Tier(raw); t {
	case TierFrontier, TierMid, TierSmall, TierUnknown:
		return t, true
	}
	return "", false
}

// TierReason says why a Verdict carries its tier. The classified reasons
// double as the basis label: swebench and arena name the source whose
// score decided the tier; override names the owner's config; the rest
// name why no source could.
type TierReason string

const (
	ReasonOverride       TierReason = "override"
	ReasonSwebench       TierReason = "swebench"
	ReasonArena          TierReason = "arena"
	ReasonThresholdUnset TierReason = "threshold_unset"
	ReasonUnmatched      TierReason = "unmatched"
	ReasonNotFetched     TierReason = "not_fetched"
)

func (r TierReason) String() string { return string(r) }

// Thresholds are the opt-in cutoffs of one source, in that source's own
// score units — percent resolved for SWE-bench, rating for LMArena. A nil
// bound leaves the source unclassifiable: matching it yields
// threshold_unset rather than a guessed tier.
type Thresholds struct {
	FrontierMin *float64
	MidMin      *float64
}

// BenchmarkEntry is one deduplicated leaderboard row: the best single-
// model result for a normalized model key, with the harness that earned
// it as the score's basis and the sibling results kept as Variants. Score
// is the source's native unit — % resolved or rating.
type BenchmarkEntry struct {
	Source       BenchmarkSource  `json:"source"`
	ModelDisplay string           `json:"modelDisplay"`
	Key          string           `json:"key"`
	Score        float64          `json:"score"`
	Agent        string           `json:"agent,omitempty"`
	Variants     []BenchmarkEntry `json:"variants,omitempty"`
}

// FetchedBenchmark is what one fetch produced: the parsed entries and
// the upstream publication date when the source exposes one.
type FetchedBenchmark struct {
	Entries      []BenchmarkEntry
	UpstreamDate string
}

// SourceSnapshot is the cached state of one benchmark source: the last
// good entries, when they were fetched, the upstream's own publication
// date, and the last failed refresh's error.
type SourceSnapshot struct {
	Entries      []BenchmarkEntry `json:"entries"`
	FetchedAt    time.Time        `json:"fetchedAt"`
	UpstreamDate string           `json:"upstreamDate,omitempty"`
	LastError    string           `json:"lastError,omitempty"`
	LastErrorAt  time.Time        `json:"lastErrorAt,omitempty"`
}

// SourceInput is what Decide needs from one source: its deduplicated
// entries, whether it was ever fetched, and the configured thresholds.
type SourceInput struct {
	Source     BenchmarkSource
	Entries    []BenchmarkEntry
	FetchedAt  time.Time
	Thresholds Thresholds
}

// TierInput is everything Decide reads: the model's normalized key, the
// owner's override when one exists, and both sources' inputs.
type TierInput struct {
	Key      string
	Override *Tier
	Swebench SourceInput
	Arena    SourceInput
}

// Verdict is the outcome of one tier decision. Source, Score, and Harness
// describe the benchmark match whenever one exists — including a match
// left unclassified by unset thresholds — and stay empty when no source
// matched.
type Verdict struct {
	Tier    Tier
	Reason  TierReason
	Source  *BenchmarkSource
	Score   *float64
	Harness string
}

// NameKey is the only model-matching rule: strip everything up to and
// including the last "/" (the provider prefix of ids like
// "anthropic/claude-sonnet-4.5"), lowercase, split on any non-alphanumeric
// run, drop empties, sort the tokens, and join with single spaces.
// "claude-sonnet-4.5" and "Claude Sonnet 4.5" share a key; preview,
// thinking, effort, or date tokens make a different key on purpose —
// there is no fuzzy matching and no version stripping. An empty or
// punctuation-only input yields the empty key, which never matches.
func NameKey(raw string) string {
	if i := strings.LastIndex(raw, "/"); i >= 0 {
		raw = raw[i+1:]
	}
	tokens := strings.FieldsFunc(strings.ToLower(raw), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	slices.Sort(tokens)
	return strings.Join(tokens, " ")
}

// Decide applies the bucket rule once, in order: owner override, then
// SWE-bench Verified, then LMArena only when SWE-bench did not match, then
// the never-classified reasons. A matched source with unset thresholds
// ends the decision as unknown/threshold_unset — the other source is never
// consulted as a fallback.
func Decide(in TierInput) Verdict {
	if in.Override != nil {
		return Verdict{Tier: *in.Override, Reason: ReasonOverride}
	}
	if v, ok := classify(in.Key, in.Swebench); ok {
		return v
	}
	if v, ok := classify(in.Key, in.Arena); ok {
		return v
	}
	if in.Swebench.FetchedAt.IsZero() || in.Arena.FetchedAt.IsZero() {
		return Verdict{Tier: TierUnknown, Reason: ReasonNotFetched}
	}
	return Verdict{Tier: TierUnknown, Reason: ReasonUnmatched}
}

// classify answers for one source: no match reports false so the caller
// may try the next source; a match always reports true, with the tier
// still unknown when the source's thresholds are unset.
func classify(key string, src SourceInput) (Verdict, bool) {
	if key == "" {
		return Verdict{}, false
	}
	for _, e := range src.Entries {
		if e.Key != key {
			continue
		}
		source, score := src.Source, e.Score
		v := Verdict{
			Tier:    TierUnknown,
			Reason:  ReasonThresholdUnset,
			Source:  &source,
			Score:   &score,
			Harness: e.Agent,
		}
		if src.Thresholds.FrontierMin != nil && src.Thresholds.MidMin != nil {
			switch {
			case e.Score >= *src.Thresholds.FrontierMin:
				v.Tier = TierFrontier
			case e.Score >= *src.Thresholds.MidMin:
				v.Tier = TierMid
			default:
				v.Tier = TierSmall
			}
			v.Reason = TierReason(src.Source)
		}
		return v, true
	}
	return Verdict{}, false
}

// DedupeBenchmarkEntries collapses raw fetch rows into one row per
// (source, key): entries with an empty key never match and are dropped;
// a key claimed by two different display names is ambiguous and dropped
// entirely; otherwise the highest score wins — ties break lexically on
// agent, then display — and the rest are kept as sorted Variants. Call it
// per source; the group key carries Source so a mixed slice still dedupes
// correctly.
func DedupeBenchmarkEntries(entries []BenchmarkEntry) []BenchmarkEntry {
	type groupKey struct {
		source BenchmarkSource
		key    string
	}
	groups := make(map[groupKey][]BenchmarkEntry)
	for _, e := range entries {
		if e.Key == "" {
			continue
		}
		gk := groupKey{source: e.Source, key: e.Key}
		groups[gk] = append(groups[gk], e)
	}
	out := make([]BenchmarkEntry, 0, len(groups))
	for _, members := range groups {
		displays := make(map[string]bool, len(members))
		for _, m := range members {
			displays[m.ModelDisplay] = true
		}
		if len(displays) > 1 {
			continue
		}
		best := 0
		for i := range members {
			if benchmarkEntryRank(members[i], members[best]) < 0 {
				best = i
			}
		}
		primary := members[best]
		variants := make([]BenchmarkEntry, 0, len(members)-1)
		for i, m := range members {
			if i != best {
				variants = append(variants, m)
			}
		}
		slices.SortFunc(variants, benchmarkEntryRank)
		if len(variants) == 0 {
			variants = nil
		}
		primary.Variants = variants
		out = append(out, primary)
	}
	slices.SortFunc(out, func(a, b BenchmarkEntry) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Key, b.Key)
	})
	return out
}

// benchmarkEntryRank orders rows best-first — higher score, then lexical
// agent, then lexical display. The primary pick and the variant list
// share it so "best" and "sorted" mean the same thing everywhere.
func benchmarkEntryRank(a, b BenchmarkEntry) int {
	if a.Score != b.Score {
		if a.Score > b.Score {
			return -1
		}
		return 1
	}
	if a.Agent != b.Agent {
		return strings.Compare(a.Agent, b.Agent)
	}
	return strings.Compare(a.ModelDisplay, b.ModelDisplay)
}
