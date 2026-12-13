package valueobject

import (
	"testing"
	"time"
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
		"empty":                             {"", ""},
		"slashes only":                      {"///", ""},
		"punctuation only":                  {"!@#$%", ""},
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

	t.Run("ambiguous key dropped", func(t *testing.T) {
		out := DedupeBenchmarkEntries([]BenchmarkEntry{
			entry("4 claude sonnet", "Claude 4 Sonnet", "AgentA", 70),
			entry("4 claude sonnet", "Claude Sonnet 4", "AgentB", 80),
			entry("other", "Other Model", "AgentA", 50),
		})
		if len(out) != 1 || out[0].Key != "other" {
			t.Fatalf("rows = %+v, want only the unambiguous key", out)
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
