package config

import "testing"

func TestLeaderboardConfigParses(t *testing.T) {
	c, err := Validate([]byte(`{
		"leaderboard": {
			"thresholds": {
				"arena": {"frontier_min": 1400, "mid_min": 1200}
			},
			"overrides": {"prov_a:claude-sonnet-4.5": "frontier", "prov_b:gpt-5": "small"}
		}
	}`))
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	lb := c.Leaderboard
	if lb.Thresholds.Arena.FrontierMin == nil || *lb.Thresholds.Arena.FrontierMin != 1400 ||
		lb.Thresholds.Arena.MidMin == nil || *lb.Thresholds.Arena.MidMin != 1200 {
		t.Fatalf("arena thresholds = %+v", lb.Thresholds.Arena)
	}
	if lb.Overrides["prov_a:claude-sonnet-4.5"] != "frontier" || lb.Overrides["prov_b:gpt-5"] != "small" {
		t.Fatalf("overrides = %+v", lb.Overrides)
	}
}

func TestLeaderboardConfigDefaultsEmpty(t *testing.T) {
	c := NewConfig()
	lb := c.Leaderboard
	if lb.Thresholds.Arena.FrontierMin != nil || lb.Thresholds.Arena.MidMin != nil {
		t.Fatalf("default thresholds must be unset: %+v", lb.Thresholds)
	}
	if len(lb.Overrides) != 0 {
		t.Fatalf("default overrides = %+v", lb.Overrides)
	}
}

func TestLeaderboardConfigValidation(t *testing.T) {
	for name, tc := range map[string]struct {
		doc string
	}{
		"negative frontier":        {`{"leaderboard":{"thresholds":{"arena":{"frontier_min":-1}}}}`},
		"negative mid":             {`{"leaderboard":{"thresholds":{"arena":{"mid_min":-0.5}}}}`},
		"mid above frontier":       {`{"leaderboard":{"thresholds":{"arena":{"frontier_min":1200,"mid_min":1400}}}}`},
		"removed source key":       {`{"leaderboard":{"thresholds":{"swebench":{"frontier_min":1}}}}`},
		"unknown source key":       {`{"leaderboard":{"thresholds":{"bogus":{"frontier_min":1}}}}`},
		"unknown threshold field":  {`{"leaderboard":{"thresholds":{"arena":{"bogus_min":1}}}}`},
		"override bad tier":        {`{"leaderboard":{"overrides":{"p:m":"bogus"}}}`},
		"override unknown tier":    {`{"leaderboard":{"overrides":{"p:m":"unknown"}}}`},
		"override missing colon":   {`{"leaderboard":{"overrides":{"pm":"frontier"}}}`},
		"override empty provider":  {`{"leaderboard":{"overrides":{":m":"frontier"}}}`},
		"override empty model":     {`{"leaderboard":{"overrides":{"p:":"frontier"}}}`},
		"override non-string tier": {`{"leaderboard":{"overrides":{"p:m":3}}}`},
	} {
		if _, err := Validate([]byte(tc.doc)); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
}

func TestLeaderboardConfigValidEdgeCases(t *testing.T) {
	// mid_min == frontier_min is allowed; a lone bound is allowed (the
	// source stays unclassifiable until both are set, which is a runtime
	// rule, not a config error).
	for name, doc := range map[string]string{
		"equal bounds":      `{"leaderboard":{"thresholds":{"arena":{"frontier_min":1400,"mid_min":1400}}}}`,
		"frontier only":     `{"leaderboard":{"thresholds":{"arena":{"frontier_min":1400}}}}`,
		"mid only":          `{"leaderboard":{"thresholds":{"arena":{"mid_min":1200}}}}`,
		"zero bounds":       `{"leaderboard":{"thresholds":{"arena":{"frontier_min":0,"mid_min":0}}}}`,
		"model id with dot": `{"leaderboard":{"overrides":{"prov_x:anthropic/claude-sonnet-4.5":"mid"}}}`,
	} {
		if _, err := Validate([]byte(doc)); err != nil {
			t.Errorf("%s: unexpected error: %v", name, err)
		}
	}
}

func TestLeaderboardAliasesParse(t *testing.T) {
	c, err := Validate([]byte(`{
		"leaderboard": {
			"aliases": {
				"prov_a:anthropic/claude-opus-5.5:high": "Claude Opus 5.5 (High)",
				"prov_b:openrouter/x:free:default": "Qwen3 Coder (2025-07-31)",
				"prov_c:m:max": "  Padded Name  "
			}
		}
	}`))
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	aliases := c.Leaderboard.Aliases
	if aliases["prov_a:anthropic/claude-opus-5.5:high"] != "Claude Opus 5.5 (High)" {
		t.Fatalf("aliases = %+v", aliases)
	}
	// Model ids may contain ":" — provider is the first segment, effort
	// the last, model everything between.
	if aliases["prov_b:openrouter/x:free:default"] != "Qwen3 Coder (2025-07-31)" {
		t.Fatalf("colon model id not preserved: %+v", aliases)
	}
	// Normalize trims the pinned display name.
	if aliases["prov_c:m:max"] != "Padded Name" {
		t.Fatalf("alias value not trimmed: %+v", aliases)
	}
}

func TestLeaderboardAliasesValidation(t *testing.T) {
	for name, tc := range map[string]struct {
		doc string
	}{
		"missing effort":       {`{"leaderboard":{"aliases":{"p:m":"X"}}}`},
		"empty provider":       {`{"leaderboard":{"aliases":{"": "X"}}}`},
		"empty provider colon": {`{"leaderboard":{"aliases":{":m:high":"X"}}}`},
		"empty model":          {`{"leaderboard":{"aliases":{"p::high":"X"}}}`},
		"empty effort":         {`{"leaderboard":{"aliases":{"p:m:":"X"}}}`},
		"invalid effort":       {`{"leaderboard":{"aliases":{"p:m:bogus":"X"}}}`},
		"uppercase effort":     {`{"leaderboard":{"aliases":{"p:m:High":"X"}}}`},
		"empty value":          {`{"leaderboard":{"aliases":{"p:m:high":""}}}`},
		"whitespace value":     {`{"leaderboard":{"aliases":{"p:m:high":"   "}}}`},
		"non-string value":     {`{"leaderboard":{"aliases":{"p:m:high":3}}}`},
	} {
		if _, err := Validate([]byte(tc.doc)); err == nil {
			t.Errorf("%s: expected validation error for %s", name, tc.doc)
		}
	}
}

func TestLeaderboardAliasesValidEdgeCases(t *testing.T) {
	for name, doc := range map[string]string{
		"default effort": `{"leaderboard":{"aliases":{"p:m:default":"X"}}}`,
		"every level":    `{"leaderboard":{"aliases":{"p:m:none":"A","p:m:minimal":"B","p:m:low":"C","p:m:medium":"D","p:m:xhigh":"E"}}}`,
		"colon in model": `{"leaderboard":{"aliases":{"p:a:b:c:high":"X"}}}`,
	} {
		if _, err := Validate([]byte(doc)); err != nil {
			t.Errorf("%s: unexpected error: %v", name, err)
		}
	}
}
