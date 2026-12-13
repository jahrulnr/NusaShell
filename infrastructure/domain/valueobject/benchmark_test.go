package valueobject

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestNameKey(t *testing.T) {
	for name, tc := range map[string]struct {
		raw  string
		want string
	}{
		"provider prefix stripped":          {"anthropic/claude-sonnet-4.5", "4 5 claude sonnet"},
		"bare id same key":                  {"claude-sonnet-4.5", "4 5 claude sonnet"},
		"display name same key":             {"Claude Sonnet 4.5", "4 5 claude sonnet"},
		"order and punctuation insensitive": {"Claude Sonnet 4.5 (20250929)", "20250929 4 5 claude sonnet"},
		"thinking suffix differs":           {"claude-sonnet-4.5-thinking", "4 5 claude sonnet thinking"},
		"preview differs":                   {"gemini-2.5-pro-preview", "2 5 gemini preview pro"},
		"effort token differs":              {"o3 high", "high o3"},
		"arena style name":                  {"Gemini 4 Carbon (High)", "4 carbon gemini high"},
		"last slash wins":                   {"Qwen3-Coder 480B/A35B Instruct", "a35b instruct"},
		"underscore is a separator":         {"claude_sonnet_4_5", "4 5 claude sonnet"},
		"plus sign is the plus token":       {"Command R+", "command plus r"},
		"plus word is the same token":       {"cohere/command-r-plus", "command plus r"},
		"plus sign alone":                   {"+", "plus"},
		"empty":                             {"", ""},
		"slashes only":                      {"///", ""},
		"punctuation only":                  {"!@#$%^&*()", ""},
	} {
		if got := NameKey(tc.raw); got != tc.want {
			t.Errorf("%s: NameKey(%q) = %q, want %q", name, tc.raw, got, tc.want)
		}
	}
}

func f64p(v float64) *float64 { return &v }

func arenaEntry(key string, effort enum.Effort, score float64) BenchmarkEntry {
	return BenchmarkEntry{Source: SourceArena, ModelDisplay: "M", Key: key, Score: score, Effort: effort}
}

func srcInput(source BenchmarkSource, entries []BenchmarkEntry, fetched time.Time, th Thresholds) SourceInput {
	return SourceInput{Source: source, Entries: entries, FetchedAt: fetched, Thresholds: th}
}

func arenaInput(entries []BenchmarkEntry, fetched time.Time, th Thresholds) SourceInput {
	return srcInput(SourceArena, entries, fetched, th)
}

func TestDecide(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	th := Thresholds{FrontierMin: f64p(1400), MidMin: f64p(1200)}

	t.Run("override wins without any score", func(t *testing.T) {
		tier := TierFrontier
		v := Decide(TierInput{
			Key:      "nonexistent",
			Override: &tier,
			Arena:    arenaInput(nil, time.Time{}, Thresholds{}),
		})
		if v.Tier != TierFrontier || v.Reason != ReasonOverride || v.Source != nil || v.Score != nil {
			t.Fatalf("override verdict = %+v", v)
		}
	})

	t.Run("arena classifies by thresholds", func(t *testing.T) {
		for name, tc := range map[string]struct {
			score float64
			want  Tier
		}{
			"above frontier":       {1500, TierFrontier},
			"at frontier boundary": {1400, TierFrontier},
			"between":              {1300, TierMid},
			"at mid boundary":      {1200, TierMid},
			"below mid":            {900, TierSmall},
		} {
			entries := []BenchmarkEntry{arenaEntry("k", "", tc.score)}
			v := Decide(TierInput{
				Key:   "k",
				Arena: arenaInput(entries, now, th),
			})
			if v.Tier != tc.want || v.Reason != ReasonArena {
				t.Errorf("%s: tier=%s reason=%s, want %s/arena", name, v.Tier, v.Reason, tc.want)
			}
			if v.Source == nil || *v.Source != SourceArena || v.Score == nil || *v.Score != tc.score {
				t.Errorf("%s: match fields = %+v", name, v)
			}
		}
	})

	t.Run("arena matched but threshold unset", func(t *testing.T) {
		arena := []BenchmarkEntry{arenaEntry("k", "", 1500)}
		v := Decide(TierInput{
			Key:   "k",
			Arena: arenaInput(arena, now, Thresholds{}),
		})
		if v.Tier != TierUnknown || v.Reason != ReasonThresholdUnset {
			t.Fatalf("verdict = %+v, want unknown/threshold_unset", v)
		}
		if v.Source == nil || *v.Source != SourceArena {
			t.Fatalf("matched source lost: %+v", v)
		}
	})

	t.Run("unmatched when fetched", func(t *testing.T) {
		v := Decide(TierInput{
			Key:   "k",
			Arena: arenaInput(nil, now, th),
		})
		if v.Tier != TierUnknown || v.Reason != ReasonUnmatched || v.Source != nil {
			t.Fatalf("verdict = %+v", v)
		}
	})

	t.Run("not_fetched when arena never fetched", func(t *testing.T) {
		v := Decide(TierInput{
			Key:   "k",
			Arena: arenaInput(nil, time.Time{}, th),
		})
		if v.Tier != TierUnknown || v.Reason != ReasonNotFetched {
			t.Fatalf("verdict = %+v, want unknown/not_fetched", v)
		}
	})

	t.Run("empty key never matches", func(t *testing.T) {
		v := Decide(TierInput{
			Key:   "",
			Arena: arenaInput([]BenchmarkEntry{arenaEntry("k", "", 1500)}, now, th),
		})
		if v.Reason == ReasonArena {
			t.Fatalf("empty key matched: %+v", v)
		}
	})
}

func TestDedupeBenchmarkEntries(t *testing.T) {
	newArena := func(display, key string, effort enum.Effort, score float64) BenchmarkEntry {
		return BenchmarkEntry{Source: SourceArena, ModelDisplay: display, Key: key, Score: score, Effort: effort}
	}

	t.Run("arena efforts split into separate rows", func(t *testing.T) {
		out := DedupeBenchmarkEntries([]BenchmarkEntry{
			newArena("Claude Opus 5 (High)", "5 claude opus", enum.EffortHigh, 1500),
			newArena("Claude Opus 5 (Max)", "5 claude opus", enum.EffortMax, 1520),
		})
		if len(out) != 2 {
			t.Fatalf("rows = %+v, want one per effort", out)
		}
		for _, r := range out {
			if r.Ambiguous {
				t.Fatalf("effort rows must not be ambiguous: %+v", r)
			}
		}
	})

	t.Run("same key and effort rows are ambiguous, never dropped", func(t *testing.T) {
		out := DedupeBenchmarkEntries([]BenchmarkEntry{
			newArena("Claude 4 Sonnet", "4 claude sonnet", "", 70),
			newArena("Claude Sonnet 4", "4 claude sonnet", "", 80),
			newArena("Other Model", "other", "", 50),
		})
		if len(out) != 3 {
			t.Fatalf("rows = %+v, want both ambiguous members plus the clear key", out)
		}
		var amb int
		for _, r := range out {
			if r.Key == "4 claude sonnet" {
				amb++
				if !r.Ambiguous {
					t.Fatalf("ambiguous row not flagged: %+v", r)
				}
			}
		}
		if amb != 2 {
			t.Fatalf("ambiguous rows = %d, want 2", amb)
		}
	})

	t.Run("arena duplicate row flagged ambiguous", func(t *testing.T) {
		out := DedupeBenchmarkEntries([]BenchmarkEntry{
			newArena("Claude Opus 5 (High)", "5 claude opus", enum.EffortHigh, 1500),
			newArena("Claude Opus 5 (High)", "5 claude opus", enum.EffortHigh, 1490),
		})
		if len(out) != 2 {
			t.Fatalf("rows = %+v, want both duplicates kept", out)
		}
		for _, r := range out {
			if !r.Ambiguous {
				t.Fatalf("duplicate arena row not flagged: %+v", r)
			}
		}
	})

	t.Run("empty key dropped", func(t *testing.T) {
		out := DedupeBenchmarkEntries([]BenchmarkEntry{
			newArena("!!!", "", "", 70),
			newArena("M", "k", "", 50),
		})
		if len(out) != 1 || out[0].Key != "k" {
			t.Fatalf("rows = %+v", out)
		}
	})

	t.Run("output sorted by score desc then key", func(t *testing.T) {
		out := DedupeBenchmarkEntries([]BenchmarkEntry{
			newArena("B", "b", "", 50),
			newArena("A", "a", "", 70),
			newArena("C", "c", "", 70),
		})
		if out[0].Key != "a" && out[0].Key != "c" {
			t.Fatalf("first row = %s", out[0].Key)
		}
		if out[2].Key != "b" || out[2].Score != 50 {
			t.Fatalf("last row = %+v", out[2])
		}
	})
}

func TestArenaKey(t *testing.T) {
	for name, tc := range map[string]struct {
		raw       string
		wantKey   string // literal, or "" to compare against wantKeyOf
		wantKeyOf string
		effort    enum.Effort
	}{
		"high effort":             {"Claude Opus 5 (High)", "5 claude opus", "", enum.EffortHigh},
		"max effort":              {"Claude Opus 5 (Max)", "5 claude opus", "", enum.EffortMax},
		"xhigh lowercase token":   {"GPT-5.6 Luna (xHigh)", "", "gpt-5.6-luna", enum.EffortXHigh},
		"effort plus metadata":    {"Claude Opus 4.5 (High, 32K, 20251101)", "", "Claude Opus 4.5 32K 20251101", enum.EffortHigh},
		"non-effort tokens only":  {"Claude 3.7 Sonnet (Thinking 32K, 20250219)", "", "Claude 3.7 Sonnet Thinking 32K 20250219", ""},
		"date token stays in key": {"Gemini 1.5 Flash (001)", "", "Gemini 1.5 Flash 001", ""},
		"default is not stated":   {"Claude X (Default)", "claude x", "", ""},
		"two efforts never match": {"Claude X (High, Max)", "", "Claude X (High, Max)", ""},
		"no parens":               {"Claude X", "claude x", "", ""},
		"paren not trailing":      {"Claude X (High) extra", "", "Claude X (High) extra", ""},
	} {
		key, effort := ArenaKey(tc.raw)
		want := tc.wantKey
		if tc.wantKeyOf != "" {
			want = NameKey(tc.wantKeyOf)
		}
		if key != want || effort != tc.effort {
			t.Errorf("%s: ArenaKey(%q) = (%q, %q), want (%q, %q)", name, tc.raw, key, effort, want, tc.effort)
		}
	}
}

func TestMatchEntries(t *testing.T) {
	arena := []BenchmarkEntry{
		arenaEntry("k", "", 1400),
		arenaEntry("k", enum.EffortHigh, 1500),
	}

	t.Run("arena requires equal effort", func(t *testing.T) {
		if got := MatchEntries(arena, "k", enum.EffortHigh); len(got) != 1 || got[0].Score != 1500 {
			t.Fatalf("high matches = %+v", got)
		}
		if got := MatchEntries(arena, "k", enum.EffortMax); len(got) != 0 {
			t.Fatalf("max matched high/empty rows: %+v", got)
		}
	})
	t.Run("empty effort matches only unstated rows", func(t *testing.T) {
		got := MatchEntries(arena, "k", "")
		if len(got) != 1 || got[0].Score != 1400 {
			t.Fatalf("default matches = %+v, want only the unstated row", got)
		}
	})
	t.Run("empty key matches nothing", func(t *testing.T) {
		if got := MatchEntries(arena, "", enum.EffortHigh); got != nil {
			t.Fatalf("empty key matched: %+v", got)
		}
	})
}

func TestDecideEffortAware(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	arenaTh := Thresholds{FrontierMin: f64p(1400), MidMin: f64p(1200)}
	arenaRows := []BenchmarkEntry{
		arenaEntry("k", "", 1300),
		arenaEntry("k", enum.EffortHigh, 1500),
		arenaEntry("k", enum.EffortMax, 1480),
	}

	t.Run("arena high row matches only the high effort", func(t *testing.T) {
		v := Decide(TierInput{
			Key: "k", Effort: enum.EffortHigh,
			Arena: arenaInput(arenaRows, now, arenaTh),
		})
		if v.Tier != TierFrontier || v.Reason != ReasonArena || v.Score == nil || *v.Score != 1500 {
			t.Fatalf("high verdict = %+v", v)
		}
		if v.Match == nil || v.Match.Effort != enum.EffortHigh {
			t.Fatalf("match = %+v, want the high row", v.Match)
		}
	})

	t.Run("default row unmatched when only effort rows exist", func(t *testing.T) {
		v := Decide(TierInput{
			Key: "k", Effort: "",
			Arena: arenaInput(arenaRows[1:], now, arenaTh),
		})
		if v.Reason != ReasonUnmatched {
			t.Fatalf("default verdict = %+v, want unmatched", v)
		}
	})

	t.Run("override applies to every effort and keeps the match", func(t *testing.T) {
		tier := TierSmall
		v := Decide(TierInput{
			Key: "k", Effort: enum.EffortHigh, Override: &tier,
			Arena: arenaInput(arenaRows, now, arenaTh),
		})
		if v.Tier != TierSmall || v.Reason != ReasonOverride {
			t.Fatalf("override verdict = %+v", v)
		}
		if v.Match == nil || v.Score == nil || *v.Score != 1500 || v.Source == nil || *v.Source != SourceArena {
			t.Fatalf("override lost the match display: %+v", v)
		}
	})

	t.Run("two arena rows same key and effort are ambiguous", func(t *testing.T) {
		dups := []BenchmarkEntry{
			arenaEntry("k", enum.EffortHigh, 1500),
			arenaEntry("k", enum.EffortHigh, 1490),
		}
		v := Decide(TierInput{
			Key: "k", Effort: enum.EffortHigh,
			Arena: arenaInput(dups, now, arenaTh),
		})
		if v.Reason != ReasonAmbiguousMatch || v.Tier != TierUnknown {
			t.Fatalf("verdict = %+v, want unknown/ambiguous_match", v)
		}
		if len(v.Candidates) != 2 {
			t.Fatalf("candidates = %+v, want both rows", v.Candidates)
		}
	})

	t.Run("override over an ambiguous match keeps no provenance", func(t *testing.T) {
		tier := TierSmall
		dups := []BenchmarkEntry{
			arenaEntry("k", enum.EffortHigh, 1500),
			arenaEntry("k", enum.EffortHigh, 1490),
		}
		v := Decide(TierInput{
			Key: "k", Effort: enum.EffortHigh, Override: &tier,
			Arena: arenaInput(dups, now, arenaTh),
		})
		if v.Tier != TierSmall || v.Reason != ReasonOverride {
			t.Fatalf("verdict = %+v, want override", v)
		}
		// Two rows could be the match — attaching either one's score or
		// entry would be arbitrary provenance, so none rides along.
		if v.Source != nil || v.Score != nil || v.Match != nil {
			t.Fatalf("ambiguous override must carry no match fields: %+v", v)
		}
	})
}

func TestDecideArenaAlias(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	arenaTh := Thresholds{FrontierMin: f64p(1400), MidMin: f64p(1200)}
	pin := func(s string) *string { return &s }

	// The key lookup would find the 1300 mid row; the pin names a
	// different upstream display that keys elsewhere entirely.
	entries := []BenchmarkEntry{
		arenaEntry("k", enum.EffortHigh, 1300),
		{Source: SourceArena, ModelDisplay: "Pinned Name (High)", Key: "pinned key", Score: 1550, Effort: enum.EffortHigh},
	}

	t.Run("alias resolves the pinned row over the key match", func(t *testing.T) {
		v := Decide(TierInput{
			Key: "k", Effort: enum.EffortHigh, ArenaAlias: pin("Pinned Name (High)"),
			Arena: arenaInput(entries, now, arenaTh),
		})
		if v.Tier != TierFrontier || v.Reason != ReasonArena || v.Score == nil || *v.Score != 1550 {
			t.Fatalf("verdict = %+v, want frontier/arena on the pinned row", v)
		}
		if v.Match == nil || v.Match.ModelDisplay != "Pinned Name (High)" {
			t.Fatalf("match = %+v, want the pinned display", v.Match)
		}
	})

	t.Run("alias target absent is alias_not_found", func(t *testing.T) {
		v := Decide(TierInput{
			Key: "k", Effort: enum.EffortHigh, ArenaAlias: pin("No Such Model"),
			Arena: arenaInput(entries, now, arenaTh),
		})
		if v.Tier != TierUnknown || v.Reason != ReasonAliasNotFound {
			t.Fatalf("verdict = %+v, want unknown/alias_not_found", v)
		}
	})

	t.Run("alias matching two displays is ambiguous", func(t *testing.T) {
		dups := []BenchmarkEntry{
			{Source: SourceArena, ModelDisplay: "Dup", Key: "a", Score: 1500},
			{Source: SourceArena, ModelDisplay: "Dup", Key: "b", Score: 1490},
		}
		v := Decide(TierInput{
			Key: "k", ArenaAlias: pin("Dup"),
			Arena: arenaInput(dups, now, arenaTh),
		})
		if v.Reason != ReasonAmbiguousMatch || len(v.Candidates) != 2 {
			t.Fatalf("verdict = %+v, want ambiguous_match with 2 candidates", v)
		}
	})

	t.Run("override still wins over an alias", func(t *testing.T) {
		tier := TierMid
		v := Decide(TierInput{
			Key: "k", Override: &tier, ArenaAlias: pin("No Such Model"),
			Arena: arenaInput(entries, now, arenaTh),
		})
		if v.Reason != ReasonOverride || v.Tier != TierMid {
			t.Fatalf("verdict = %+v, want override", v)
		}
	})

	t.Run("alias with unfetched arena is not_fetched", func(t *testing.T) {
		v := Decide(TierInput{
			Key: "k", ArenaAlias: pin("Pinned Name (High)"),
			Arena: arenaInput(nil, time.Time{}, arenaTh),
		})
		if v.Reason != ReasonNotFetched {
			t.Fatalf("verdict = %+v, want not_fetched", v)
		}
	})
}

func TestDecidePlusKey(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	arenaTh := Thresholds{FrontierMin: f64p(1400), MidMin: f64p(1200)}
	// The upstream pair that used to collide: "+" is the token "plus",
	// so the two rows key differently and each resolves alone.
	rows := []BenchmarkEntry{
		{Source: SourceArena, ModelDisplay: "Command R+", Key: NameKey("Command R+"), Score: 1203},
		{Source: SourceArena, ModelDisplay: "Command R", Key: NameKey("Command R"), Score: 1163},
	}
	decide := func(modelID string) Verdict {
		return Decide(TierInput{
			Key:   NameKey(modelID),
			Arena: arenaInput(rows, now, arenaTh),
		})
	}

	t.Run("command-r matches Command R alone", func(t *testing.T) {
		v := decide("cohere/command-r")
		if v.Reason != ReasonArena || v.Match == nil || v.Match.ModelDisplay != "Command R" {
			t.Fatalf("verdict = %+v, want arena match on Command R", v)
		}
		if len(v.Candidates) != 0 {
			t.Fatalf("candidates = %+v, want none — the pair no longer collides", v.Candidates)
		}
	})

	t.Run("command-r-plus matches Command R+ alone", func(t *testing.T) {
		v := decide("cohere/command-r-plus")
		if v.Reason != ReasonArena || v.Match == nil || v.Match.ModelDisplay != "Command R+" {
			t.Fatalf("verdict = %+v, want arena match on Command R+", v)
		}
		if len(v.Candidates) != 0 {
			t.Fatalf("candidates = %+v, want none", v.Candidates)
		}
	})
}
