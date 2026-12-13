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

func entry(key, display, agent string, score float64) BenchmarkEntry {
	return BenchmarkEntry{
		Source:       SourceSwebench,
		ModelDisplay: display,
		Key:          key,
		Score:        score,
		Agent:        agent,
	}
}

func srcInput(source BenchmarkSource, entries []BenchmarkEntry, fetched time.Time, th Thresholds) SourceInput {
	return SourceInput{Source: source, Entries: entries, FetchedAt: fetched, Thresholds: th}
}

func TestDecide(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	th := Thresholds{FrontierMin: f64p(70), MidMin: f64p(40)}
	matched := []BenchmarkEntry{entry("4 5 claude sonnet", "Claude Sonnet 4.5", "AgentA", 72.5)}

	t.Run("override wins without any score", func(t *testing.T) {
		tier := TierFrontier
		v := Decide(TierInput{
			Key:      "nonexistent",
			Override: &tier,
			Swebench: srcInput(SourceSwebench, nil, time.Time{}, Thresholds{}),
			Arena:    srcInput(SourceArena, nil, time.Time{}, Thresholds{}),
		})
		if v.Tier != TierFrontier || v.Reason != ReasonOverride || v.Source != nil || v.Score != nil {
			t.Fatalf("override verdict = %+v", v)
		}
	})

	t.Run("swebench classifies by thresholds", func(t *testing.T) {
		for name, tc := range map[string]struct {
			score float64
			want  Tier
		}{
			"above frontier":       {80, TierFrontier},
			"at frontier boundary": {70, TierFrontier},
			"between":              {55, TierMid},
			"at mid boundary":      {40, TierMid},
			"below mid":            {10, TierSmall},
		} {
			entries := []BenchmarkEntry{entry("k", "M", "AgentA", tc.score)}
			v := Decide(TierInput{
				Key:      "k",
				Swebench: srcInput(SourceSwebench, entries, now, th),
				Arena:    srcInput(SourceArena, nil, now, th),
			})
			if v.Tier != tc.want || v.Reason != ReasonSwebench {
				t.Errorf("%s: tier=%s reason=%s, want %s/swebench", name, v.Tier, v.Reason, tc.want)
			}
			if v.Source == nil || *v.Source != SourceSwebench || v.Score == nil || *v.Score != tc.score || v.Harness != "AgentA" {
				t.Errorf("%s: match fields = %+v", name, v)
			}
		}
	})

	t.Run("swebench matched but threshold unset does not fall back to arena", func(t *testing.T) {
		swe := []BenchmarkEntry{entry("k", "M", "AgentA", 72.5)}
		arena := []BenchmarkEntry{{Source: SourceArena, ModelDisplay: "M", Key: "k", Score: 1500, Agent: ""}}
		v := Decide(TierInput{
			Key:      "k",
			Swebench: srcInput(SourceSwebench, swe, now, Thresholds{}),
			Arena:    srcInput(SourceArena, arena, now, Thresholds{FrontierMin: f64p(1400), MidMin: f64p(1200)}),
		})
		if v.Tier != TierUnknown || v.Reason != ReasonThresholdUnset {
			t.Fatalf("verdict = %+v, want unknown/threshold_unset", v)
		}
		if v.Source == nil || *v.Source != SourceSwebench {
			t.Fatalf("matched source lost: %+v", v)
		}
	})

	t.Run("arena consulted only when swebench unmatched", func(t *testing.T) {
		arena := []BenchmarkEntry{{Source: SourceArena, ModelDisplay: "M", Key: "k", Score: 1500}}
		v := Decide(TierInput{
			Key:      "k",
			Swebench: srcInput(SourceSwebench, nil, now, th),
			Arena:    srcInput(SourceArena, arena, now, Thresholds{FrontierMin: f64p(1400), MidMin: f64p(1200)}),
		})
		if v.Tier != TierFrontier || v.Reason != ReasonArena {
			t.Fatalf("verdict = %+v, want frontier/arena", v)
		}
		if v.Source == nil || *v.Source != SourceArena || v.Score == nil || *v.Score != 1500 {
			t.Fatalf("arena match fields = %+v", v)
		}
	})

	t.Run("arena threshold unset also reports threshold_unset", func(t *testing.T) {
		arena := []BenchmarkEntry{{Source: SourceArena, ModelDisplay: "M", Key: "k", Score: 1500}}
		v := Decide(TierInput{
			Key:      "k",
			Swebench: srcInput(SourceSwebench, nil, now, th),
			Arena:    srcInput(SourceArena, arena, now, Thresholds{FrontierMin: f64p(1400)}),
		})
		if v.Tier != TierUnknown || v.Reason != ReasonThresholdUnset {
			t.Fatalf("verdict = %+v", v)
		}
	})

	t.Run("unmatched when both fetched", func(t *testing.T) {
		v := Decide(TierInput{
			Key:      "k",
			Swebench: srcInput(SourceSwebench, nil, now, th),
			Arena:    srcInput(SourceArena, nil, now, th),
		})
		if v.Tier != TierUnknown || v.Reason != ReasonUnmatched || v.Source != nil {
			t.Fatalf("verdict = %+v", v)
		}
	})

	t.Run("not_fetched when either source never fetched", func(t *testing.T) {
		for name, in := range map[string]TierInput{
			"swebench missing": {
				Key:      "k",
				Swebench: srcInput(SourceSwebench, nil, time.Time{}, th),
				Arena:    srcInput(SourceArena, nil, now, th),
			},
			"arena missing": {
				Key:      "k",
				Swebench: srcInput(SourceSwebench, nil, now, th),
				Arena:    srcInput(SourceArena, nil, time.Time{}, th),
			},
			"both missing": {
				Key:      "k",
				Swebench: srcInput(SourceSwebench, nil, time.Time{}, th),
				Arena:    srcInput(SourceArena, nil, time.Time{}, th),
			},
		} {
			v := Decide(in)
			if v.Tier != TierUnknown || v.Reason != ReasonNotFetched {
				t.Errorf("%s: verdict = %+v, want unknown/not_fetched", name, v)
			}
		}
	})

	t.Run("empty key never matches", func(t *testing.T) {
		v := Decide(TierInput{
			Key:      "",
			Swebench: srcInput(SourceSwebench, matched, now, th),
			Arena:    srcInput(SourceArena, nil, now, th),
		})
		if v.Reason == ReasonSwebench {
			t.Fatalf("empty key matched: %+v", v)
		}
	})
}

func TestDedupeBenchmarkEntries(t *testing.T) {
	t.Run("best score wins, rest become sorted variants", func(t *testing.T) {
		out := DedupeBenchmarkEntries([]BenchmarkEntry{
			entry("k", "Claude Sonnet 4.5", "AgentB", 60),
			entry("k", "Claude Sonnet 4.5", "AgentA", 72),
			entry("k", "Claude Sonnet 4.5", "AgentC", 66),
		})
		if len(out) != 1 {
			t.Fatalf("rows = %d, want 1", len(out))
		}
		p := out[0]
		if p.Agent != "AgentA" || p.Score != 72 {
			t.Fatalf("primary = %s/%v, want AgentA/72", p.Agent, p.Score)
		}
		if len(p.Variants) != 2 || p.Variants[0].Agent != "AgentC" || p.Variants[1].Agent != "AgentB" {
			t.Fatalf("variants = %+v, want AgentC then AgentB", p.Variants)
		}
	})

	t.Run("score tie breaks lexically on agent", func(t *testing.T) {
		out := DedupeBenchmarkEntries([]BenchmarkEntry{
			entry("k", "M", "AgentB", 70),
			entry("k", "M", "AgentA", 70),
		})
		if out[0].Agent != "AgentA" {
			t.Fatalf("primary agent = %s, want AgentA", out[0].Agent)
		}
	})

	t.Run("ambiguous key kept flagged, never dropped", func(t *testing.T) {
		out := DedupeBenchmarkEntries([]BenchmarkEntry{
			entry("4 claude sonnet", "Claude 4 Sonnet", "AgentA", 70),
			entry("4 claude sonnet", "Claude Sonnet 4", "AgentB", 80),
			entry("other", "Other Model", "AgentA", 50),
		})
		if len(out) != 3 {
			t.Fatalf("rows = %+v, want both ambiguous members plus the clear key", out)
		}
		var amb int
		for _, r := range out {
			if r.Key == "4 claude sonnet" {
				amb++
				if !r.Ambiguous || len(r.Variants) != 0 {
					t.Fatalf("ambiguous row = %+v", r)
				}
			}
		}
		if amb != 2 {
			t.Fatalf("ambiguous rows = %d, want 2", amb)
		}
	})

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
			entry("", "!!!", "AgentA", 70),
			entry("k", "M", "AgentA", 50),
		})
		if len(out) != 1 || out[0].Key != "k" {
			t.Fatalf("rows = %+v", out)
		}
	})

	t.Run("output sorted by score desc then key", func(t *testing.T) {
		out := DedupeBenchmarkEntries([]BenchmarkEntry{
			entry("b", "B", "A", 50),
			entry("a", "A", "A", 70),
			entry("c", "C", "A", 70),
		})
		if out[0].Key != "a" && out[0].Key != "c" {
			t.Fatalf("first row = %s", out[0].Key)
		}
		if out[2].Key != "b" || out[2].Score != 50 {
			t.Fatalf("last row = %+v", out[2])
		}
	})

	t.Run("same key across sources stays separate", func(t *testing.T) {
		arena := BenchmarkEntry{Source: SourceArena, ModelDisplay: "M", Key: "k", Score: 1500}
		swe := entry("k", "M", "AgentA", 70)
		out := DedupeBenchmarkEntries([]BenchmarkEntry{swe, arena})
		if len(out) != 2 {
			t.Fatalf("rows = %d, want 2 (one per source)", len(out))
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

func arenaEntry(key string, effort enum.Effort, score float64) BenchmarkEntry {
	return BenchmarkEntry{Source: SourceArena, ModelDisplay: "M", Key: key, Score: score, Effort: effort}
}

func TestMatchEntries(t *testing.T) {
	swe := []BenchmarkEntry{entry("k", "M", "A", 70)}
	arena := []BenchmarkEntry{
		arenaEntry("k", "", 1400),
		arenaEntry("k", enum.EffortHigh, 1500),
	}

	t.Run("swebench ignores effort", func(t *testing.T) {
		got := MatchEntries(swe, "k", enum.EffortMax, SourceSwebench)
		if len(got) != 1 {
			t.Fatalf("swebench matches = %d, want 1 regardless of effort", len(got))
		}
	})
	t.Run("arena requires equal effort", func(t *testing.T) {
		if got := MatchEntries(arena, "k", enum.EffortHigh, SourceArena); len(got) != 1 || got[0].Score != 1500 {
			t.Fatalf("high matches = %+v", got)
		}
		if got := MatchEntries(arena, "k", enum.EffortMax, SourceArena); len(got) != 0 {
			t.Fatalf("max matched high/empty rows: %+v", got)
		}
	})
	t.Run("empty effort matches only unstated rows", func(t *testing.T) {
		got := MatchEntries(arena, "k", "", SourceArena)
		if len(got) != 1 || got[0].Score != 1400 {
			t.Fatalf("default matches = %+v, want only the unstated row", got)
		}
	})
	t.Run("empty key matches nothing", func(t *testing.T) {
		if got := MatchEntries(swe, "", "", SourceSwebench); got != nil {
			t.Fatalf("empty key matched: %+v", got)
		}
		if got := MatchEntries(arena, "", enum.EffortHigh, SourceArena); got != nil {
			t.Fatalf("empty key matched: %+v", got)
		}
	})
}

func TestDecideEffortAware(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	th := Thresholds{FrontierMin: f64p(70), MidMin: f64p(40)}
	arenaTh := Thresholds{FrontierMin: f64p(1400), MidMin: f64p(1200)}
	sweHit := []BenchmarkEntry{entry("k", "M", "AgentA", 72.5)}
	arenaRows := []BenchmarkEntry{
		arenaEntry("k", "", 1300),
		arenaEntry("k", enum.EffortHigh, 1500),
		arenaEntry("k", enum.EffortMax, 1480),
	}

	t.Run("swebench match decides every effort row", func(t *testing.T) {
		for _, effort := range []enum.Effort{"", enum.EffortHigh, enum.EffortMax} {
			v := Decide(TierInput{
				Key: "k", Effort: effort,
				Swebench: srcInput(SourceSwebench, sweHit, now, th),
				Arena:    srcInput(SourceArena, arenaRows, now, arenaTh),
			})
			if v.Tier != TierFrontier || v.Reason != ReasonSwebench {
				t.Errorf("effort %q: verdict = %+v, want frontier/swebench", effort, v)
			}
		}
	})

	t.Run("arena high row matches only the high effort", func(t *testing.T) {
		v := Decide(TierInput{
			Key: "k", Effort: enum.EffortHigh,
			Swebench: srcInput(SourceSwebench, nil, now, th),
			Arena:    srcInput(SourceArena, arenaRows, now, arenaTh),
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
			Swebench: srcInput(SourceSwebench, nil, now, th),
			Arena:    srcInput(SourceArena, arenaRows[1:], now, arenaTh),
		})
		if v.Reason != ReasonUnmatched {
			t.Fatalf("default verdict = %+v, want unmatched", v)
		}
	})

	t.Run("override applies to every effort and keeps the match", func(t *testing.T) {
		tier := TierSmall
		v := Decide(TierInput{
			Key: "k", Effort: enum.EffortHigh, Override: &tier,
			Swebench: srcInput(SourceSwebench, sweHit, now, th),
			Arena:    srcInput(SourceArena, arenaRows, now, arenaTh),
		})
		if v.Tier != TierSmall || v.Reason != ReasonOverride {
			t.Fatalf("override verdict = %+v", v)
		}
		if v.Match == nil || v.Score == nil || *v.Score != 72.5 || v.Source == nil || *v.Source != SourceSwebench {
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
			Swebench: srcInput(SourceSwebench, nil, now, th),
			Arena:    srcInput(SourceArena, dups, now, arenaTh),
		})
		if v.Reason != ReasonAmbiguousMatch || v.Tier != TierUnknown {
			t.Fatalf("verdict = %+v, want unknown/ambiguous_match", v)
		}
		if len(v.Candidates) != 2 {
			t.Fatalf("candidates = %+v, want both rows", v.Candidates)
		}
	})

	t.Run("swebench ambiguous key is ambiguous_match", func(t *testing.T) {
		dups := []BenchmarkEntry{
			entry("k", "Claude 4 Sonnet", "AgentA", 70),
			entry("k", "Claude Sonnet 4", "AgentB", 80),
		}
		v := Decide(TierInput{
			Key:      "k",
			Swebench: srcInput(SourceSwebench, dups, now, th),
			Arena:    srcInput(SourceArena, nil, now, arenaTh),
		})
		if v.Reason != ReasonAmbiguousMatch || len(v.Candidates) != 2 {
			t.Fatalf("verdict = %+v, want ambiguous_match with 2 candidates", v)
		}
	})

	t.Run("swebench threshold unset ignores arena score", func(t *testing.T) {
		v := Decide(TierInput{
			Key:      "k",
			Swebench: srcInput(SourceSwebench, sweHit, now, Thresholds{}),
			Arena:    srcInput(SourceArena, arenaRows, now, arenaTh),
		})
		if v.Reason != ReasonThresholdUnset {
			t.Fatalf("verdict = %+v, want threshold_unset without arena fallback", v)
		}
	})
}

func TestDecideArenaAlias(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	th := Thresholds{FrontierMin: f64p(70), MidMin: f64p(40)}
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
			Swebench: srcInput(SourceSwebench, nil, now, th),
			Arena:    srcInput(SourceArena, entries, now, arenaTh),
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
			Swebench: srcInput(SourceSwebench, nil, now, th),
			Arena:    srcInput(SourceArena, entries, now, arenaTh),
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
			Swebench: srcInput(SourceSwebench, nil, now, th),
			Arena:    srcInput(SourceArena, dups, now, arenaTh),
		})
		if v.Reason != ReasonAmbiguousMatch || len(v.Candidates) != 2 {
			t.Fatalf("verdict = %+v, want ambiguous_match with 2 candidates", v)
		}
	})

	t.Run("swebench still wins over an alias", func(t *testing.T) {
		swe := []BenchmarkEntry{entry("k", "M", "AgentA", 72.5)}
		v := Decide(TierInput{
			Key: "k", ArenaAlias: pin("Pinned Name (High)"),
			Swebench: srcInput(SourceSwebench, swe, now, th),
			Arena:    srcInput(SourceArena, entries, now, arenaTh),
		})
		if v.Reason != ReasonSwebench || v.Tier != TierFrontier {
			t.Fatalf("verdict = %+v, want swebench to decide", v)
		}
	})

	t.Run("override still wins over an alias", func(t *testing.T) {
		tier := TierMid
		v := Decide(TierInput{
			Key: "k", Override: &tier, ArenaAlias: pin("No Such Model"),
			Swebench: srcInput(SourceSwebench, nil, now, th),
			Arena:    srcInput(SourceArena, entries, now, arenaTh),
		})
		if v.Reason != ReasonOverride || v.Tier != TierMid {
			t.Fatalf("verdict = %+v, want override", v)
		}
	})

	t.Run("alias with unfetched arena is not_fetched", func(t *testing.T) {
		v := Decide(TierInput{
			Key: "k", ArenaAlias: pin("Pinned Name (High)"),
			Swebench: srcInput(SourceSwebench, nil, now, th),
			Arena:    srcInput(SourceArena, nil, time.Time{}, arenaTh),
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
			Key:      NameKey(modelID),
			Swebench: srcInput(SourceSwebench, nil, now, Thresholds{}),
			Arena:    srcInput(SourceArena, rows, now, arenaTh),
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
