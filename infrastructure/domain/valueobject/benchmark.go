package valueobject

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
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
	ReasonAmbiguousMatch TierReason = "ambiguous_match"
	ReasonAliasNotFound  TierReason = "alias_not_found"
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
	Effort       enum.Effort      `json:"effort,omitempty"`    // "" = effort not stated
	Submitted    string           `json:"submitted,omitempty"` // SWE-bench submit date
	RatingLower  *float64         `json:"ratingLower,omitempty"`
	RatingUpper  *float64         `json:"ratingUpper,omitempty"`
	VoteCount    *int             `json:"voteCount,omitempty"`
	Ambiguous    bool             `json:"ambiguous,omitempty"`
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

// TierInput is everything Decide reads: the model's normalized key and
// effort, the owner's override when one exists, and both sources' inputs.
type TierInput struct {
	Key      string
	Effort   enum.Effort
	Override *Tier
	// ArenaAlias is the exact upstream Arena display name the owner
	// pinned for this provider row; nil means the key+effort lookup.
	// It replaces only the Arena step — SWE-bench never reads it.
	ArenaAlias *string
	Swebench   SourceInput
	Arena      SourceInput
}

// Verdict is the outcome of one tier decision. Source, Score, Harness,
// and Match describe the benchmark match whenever one exists — including
// a match left unclassified by unset thresholds — and stay empty when no
// source matched. Candidates lists every row an ambiguous match could
// have meant; it is set only with ReasonAmbiguousMatch.
type Verdict struct {
	Tier       Tier
	Reason     TierReason
	Source     *BenchmarkSource
	Score      *float64
	Harness    string
	Match      *BenchmarkEntry
	Candidates []BenchmarkEntry
}

// NameKey is the only model-matching rule: strip everything up to and
// including the last "/" (the provider prefix of ids like
// "anthropic/claude-sonnet-4.5"), turn every "+" into the token "plus"
// — it is a model identity marker, not punctuation, which is what
// separates "Command R+" from "Command R" — then lowercase, split on
// any non-alphanumeric run, drop empties, sort the tokens, and join
// with single spaces. "claude-sonnet-4.5" and "Claude Sonnet 4.5"
// share a key; preview, thinking, effort, or date tokens make a
// different key on purpose — there is no fuzzy matching and no version
// stripping. An empty input, or one carrying no letters, digits, or
// "+", yields the empty key, which never matches.
func NameKey(raw string) string {
	if i := strings.LastIndex(raw, "/"); i >= 0 {
		raw = raw[i+1:]
	}
	raw = strings.ReplaceAll(raw, "+", " plus ")
	tokens := strings.FieldsFunc(strings.ToLower(raw), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	slices.Sort(tokens)
	return strings.Join(tokens, " ")
}

// ArenaKey splits an upstream Arena name into its base match key and
// effort — the only Arena parser; adapters hand it the raw model_name.
// Only a TRAILING parenthesized group is read: "Claude Opus 5 (High)"
// keys as "5 claude opus" at effort high, while "(High) extra" leaves
// the whole name as the key. Inside the group, tokens that parse as an
// enum.Effort (case-insensitive) are effort tokens and "default" counts
// as effort-not-stated; every other token (dates, "32K", "Thinking") is
// folded into the base key. Exactly one non-default effort token sets
// the effort; zero sets "". Two or more effort tokens is a contradiction
// the parser refuses to resolve: effort stays "" and the key becomes
// NameKey of the whole raw name, so the row can never match a provider
// row — ambiguity is shown, never silently resolved.
func ArenaKey(raw string) (key string, effort enum.Effort) {
	raw = strings.TrimSpace(raw)
	if !strings.HasSuffix(raw, ")") {
		return NameKey(raw), ""
	}
	open := strings.LastIndex(raw, "(")
	if open < 0 {
		return NameKey(raw), ""
	}
	base, group := raw[:open], raw[open+1:len(raw)-1]
	var effortTokens, other []string
	for _, tok := range strings.Split(group, ",") {
		tok = strings.ToLower(strings.TrimSpace(tok))
		if tok == "" {
			continue
		}
		if e, ok := enum.ParseEffort(tok); ok {
			effortTokens = append(effortTokens, string(e))
			continue
		}
		other = append(other, tok)
	}
	if len(effortTokens) > 1 {
		return NameKey(raw), ""
	}
	if len(effortTokens) == 1 && effortTokens[0] != string(enum.EffortDefault) {
		effort = enum.Effort(effortTokens[0])
	}
	if len(other) > 0 {
		base += " " + strings.Join(other, " ")
	}
	return NameKey(base), effort
}

// MatchEntries returns the entries a model row matches in one source.
// SWE-bench keys on the base key alone — upstream states no effort —
// while Arena requires the effort to be equal, so an effort "" row
// matches only entries whose effort is also unstated. An empty key
// matches nothing.
func MatchEntries(entries []BenchmarkEntry, key string, effort enum.Effort, source BenchmarkSource) []BenchmarkEntry {
	if key == "" {
		return nil
	}
	var out []BenchmarkEntry
	for _, e := range entries {
		if e.Key != key {
			continue
		}
		if source == SourceArena && e.Effort != effort {
			continue
		}
		out = append(out, e)
	}
	return out
}

// Decide applies the bucket rule once, in order: owner override, then
// SWE-bench Verified, then LMArena only when SWE-bench did not match,
// then the never-classified reasons. A matched source with unset
// thresholds ends the decision as unknown/threshold_unset — the other
// source is never consulted as a fallback. A match that could mean more
// than one row ends as unknown/ambiguous_match with every candidate
// listed; nothing is picked silently. Match and Score are filled on
// every verdict that had a match to show — including override — so the
// display reads the same entry Decide used.
func Decide(in TierInput) Verdict {
	swe := MatchEntries(in.Swebench.Entries, in.Key, "", SourceSwebench)
	arena := ArenaMatches(in)
	if in.Override != nil {
		v := Verdict{Tier: *in.Override, Reason: ReasonOverride}
		fillMatch(&v, swe, in.Swebench)
		if v.Match == nil {
			fillMatch(&v, arena, in.Arena)
		}
		return v
	}
	if v, ok := decideSource(swe, in.Swebench); ok {
		return v
	}
	if in.ArenaAlias != nil {
		// The pin replaces the Arena lookup entirely: no rows under the
		// pinned display is alias_not_found once Arena was fetched —
		// an unfetched Arena still ends at not_fetched below.
		if len(arena) == 0 {
			if !in.Arena.FetchedAt.IsZero() {
				return Verdict{Tier: TierUnknown, Reason: ReasonAliasNotFound}
			}
		} else if v, ok := decideSource(arena, in.Arena); ok {
			return v
		}
	} else if v, ok := decideSource(arena, in.Arena); ok {
		return v
	}
	if in.Swebench.FetchedAt.IsZero() || in.Arena.FetchedAt.IsZero() {
		return Verdict{Tier: TierUnknown, Reason: ReasonNotFetched}
	}
	return Verdict{Tier: TierUnknown, Reason: ReasonUnmatched}
}

// arenaMatches is the Arena step's candidate set: an owner-pinned alias
// matches the exact upstream display name — no normalization — while an
// unpinned row uses the key+effort lookup. It is the one definition the
// decision and the snapshot's Arena card share.
func ArenaMatches(in TierInput) []BenchmarkEntry {
	if in.ArenaAlias == nil {
		return MatchEntries(in.Arena.Entries, in.Key, in.Effort, SourceArena)
	}
	var out []BenchmarkEntry
	for _, e := range in.Arena.Entries {
		if e.ModelDisplay == *in.ArenaAlias {
			out = append(out, e)
		}
	}
	return out
}

// decideSource answers for one source's matches: none reports false so
// the caller may try the next source; an ambiguous set reports
// ambiguous_match with every candidate; a single row is classified.
func decideSource(matches []BenchmarkEntry, src SourceInput) (Verdict, bool) {
	if len(matches) == 0 {
		return Verdict{}, false
	}
	if len(matches) > 1 || matches[0].Ambiguous {
		source := src.Source
		return Verdict{
			Tier:       TierUnknown,
			Reason:     ReasonAmbiguousMatch,
			Source:     &source,
			Candidates: matches,
		}, true
	}
	return classifyEntry(matches[0], src), true
}

// classifyEntry turns one matched row into a verdict: the score, source,
// harness, and the entry itself always ride along; the tier stays
// unknown with threshold_unset when the source's bounds are unset.
func classifyEntry(e BenchmarkEntry, src SourceInput) Verdict {
	source := src.Source
	score := e.Score
	match := e
	v := Verdict{
		Tier:    TierUnknown,
		Reason:  ReasonThresholdUnset,
		Source:  &source,
		Score:   &score,
		Harness: e.Agent,
		Match:   &match,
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
	return v
}

// fillMatch copies the first match's display fields onto an override
// verdict so the page can still show which benchmark row the model hit.
func fillMatch(v *Verdict, matches []BenchmarkEntry, src SourceInput) {
	if len(matches) == 0 {
		return
	}
	e := matches[0]
	source, score, match := src.Source, e.Score, e
	v.Source, v.Score, v.Harness, v.Match = &source, &score, e.Agent, &match
}

// DedupeBenchmarkEntries collapses raw fetch rows into leaderboard rows.
// Entries with an empty key never match and are dropped. Rows group by
// (source, key, effort): SWE-bench upstream states no effort so its
// groups key on (source, key) in practice. A group whose members carry
// more than one display name is ambiguous — every member is returned
// flagged Ambiguous, with no primary and no variants, because picking
// one would silently resolve what upstream left open. Arena groups with
// several same-display members are duplicate upstream rows and get the
// same treatment. A SWE-bench group with one display and several
// harnesses keeps the existing shape: the best row (score desc, agent
// asc, display asc) is the primary and the rest sorted Variants. Call
// it per source; the group key carries Source so a mixed slice still
// dedupes correctly.
func DedupeBenchmarkEntries(entries []BenchmarkEntry) []BenchmarkEntry {
	type groupKey struct {
		source BenchmarkSource
		key    string
		effort enum.Effort
	}
	groups := make(map[groupKey][]BenchmarkEntry)
	for _, e := range entries {
		if e.Key == "" {
			continue
		}
		gk := groupKey{source: e.Source, key: e.Key, effort: e.Effort}
		groups[gk] = append(groups[gk], e)
	}
	out := make([]BenchmarkEntry, 0, len(groups))
	for _, members := range groups {
		displays := make(map[string]bool, len(members))
		for _, m := range members {
			displays[m.ModelDisplay] = true
		}
		if len(displays) > 1 || (members[0].Source == SourceArena && len(members) > 1) {
			for _, m := range members {
				m.Ambiguous = true
				m.Variants = nil
				out = append(out, m)
			}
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
	slices.SortStableFunc(out, func(a, b BenchmarkEntry) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		if a.Key != b.Key {
			return strings.Compare(a.Key, b.Key)
		}
		return strings.Compare(string(a.Effort), string(b.Effort))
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
