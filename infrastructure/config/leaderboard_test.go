package config

import "testing"

func TestLeaderboardConfigParses(t *testing.T) {
	c, err := Validate([]byte(`{
		"leaderboard": {
			"thresholds": {
				"swebench": {"frontier_min": 70, "mid_min": 40},
				"arena": {"frontier_min": 1400, "mid_min": 1200}
			},
			"overrides": {"prov_a:claude-sonnet-4.5": "frontier", "prov_b:gpt-5": "small"}
		}
	}`))
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	lb := c.Leaderboard
	if lb.Thresholds.Swebench.FrontierMin == nil || *lb.Thresholds.Swebench.FrontierMin != 70 ||
		lb.Thresholds.Swebench.MidMin == nil || *lb.Thresholds.Swebench.MidMin != 40 {
		t.Fatalf("swebench thresholds = %+v", lb.Thresholds.Swebench)
	}
	if lb.Thresholds.Arena.FrontierMin == nil || *lb.Thresholds.Arena.FrontierMin != 1400 {
		t.Fatalf("arena thresholds = %+v", lb.Thresholds.Arena)
	}
	if lb.Overrides["prov_a:claude-sonnet-4.5"] != "frontier" || lb.Overrides["prov_b:gpt-5"] != "small" {
		t.Fatalf("overrides = %+v", lb.Overrides)
	}
}

func TestLeaderboardConfigDefaultsEmpty(t *testing.T) {
	c := NewConfig()
	lb := c.Leaderboard
	if lb.Thresholds.Swebench.FrontierMin != nil || lb.Thresholds.Swebench.MidMin != nil ||
		lb.Thresholds.Arena.FrontierMin != nil || lb.Thresholds.Arena.MidMin != nil {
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
		"negative frontier":        {`{"leaderboard":{"thresholds":{"swebench":{"frontier_min":-1}}}}`},
		"negative mid":             {`{"leaderboard":{"thresholds":{"arena":{"mid_min":-0.5}}}}`},
		"mid above frontier":       {`{"leaderboard":{"thresholds":{"swebench":{"frontier_min":40,"mid_min":70}}}}`},
		"unknown source key":       {`{"leaderboard":{"thresholds":{"bogus":{"frontier_min":1}}}}`},
		"unknown threshold field":  {`{"leaderboard":{"thresholds":{"swebench":{"bogus_min":1}}}}`},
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
		"equal bounds":      `{"leaderboard":{"thresholds":{"swebench":{"frontier_min":50,"mid_min":50}}}}`,
		"frontier only":     `{"leaderboard":{"thresholds":{"arena":{"frontier_min":1400}}}}`,
		"mid only":          `{"leaderboard":{"thresholds":{"arena":{"mid_min":1200}}}}`,
		"zero bounds":       `{"leaderboard":{"thresholds":{"swebench":{"frontier_min":0,"mid_min":0}}}}`,
		"model id with dot": `{"leaderboard":{"overrides":{"prov_x:anthropic/claude-sonnet-4.5":"mid"}}}`,
	} {
		if _, err := Validate([]byte(doc)); err != nil {
			t.Errorf("%s: unexpected error: %v", name, err)
		}
	}
}
