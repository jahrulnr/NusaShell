package config

import (
	"encoding/json"
	"strings"
	"testing"
)

// The settable leaf comes from the marshaled defaults (application/setting
// schemaLeaf), so a fresh config must carry the default on the wire. The
// skill loop's sections are gone with it: only runtime_prefetch remains.
func TestSkillsDefaultsCarryOnlyRuntimePrefetch(t *testing.T) {
	raw, err := json.Marshal(NewConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"skills":{"runtime_prefetch":"on"}`) {
		t.Fatalf("defaults do not carry the documented skills default: %s", raw)
	}
}

// The loop's four sections — improvement, the catalog budget, review, and
// builder — are retired keys: a released config.json still carrying them
// loads, the sections drop in memory, the file is never rewritten, and
// runtime_prefetch beside them decodes untouched.
func TestSkillsRetiredSectionsLoad(t *testing.T) {
	cfg, err := Validate([]byte(`{"skills":{"improvement":"suggest","catalog_max_bytes":4096,"review":{"cadence":9,"budget_percent":55},"builder":{"daily_nominations":3},"runtime_prefetch":"off"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Skills.RuntimePrefetch != "off" {
		t.Fatalf("runtime_prefetch = %q, want off", cfg.Skills.RuntimePrefetch)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"improvement", "catalog_max_bytes", "cadence", "budget_percent", "daily_nominations"} {
		if strings.Contains(string(raw), gone) {
			t.Fatalf("loaded config still carries %s: %s", gone, raw)
		}
	}
}

// Only the exact retired paths drop: a near-miss leaf or any other unknown
// key inside skills still fails the strict decode.
func TestSkillsRetiredKeysAreExact(t *testing.T) {
	for _, body := range []string{
		`{"skills":{"improvement2":"off"}}`,
		`{"skills":{"review2":{"cadence":9}}}`,
		`{"skills":{"catalog_max_bytes2":4096}}`,
		`{"skills":{"bogus":true}}`,
	} {
		if _, err := Validate([]byte(body)); err == nil {
			t.Fatalf("%s must fail — only the four loop paths are retired", body)
		}
	}
}

func TestSkillsRuntimePrefetch(t *testing.T) {
	for raw, want := range map[string]string{`{}`: "on", `{"skills":{"runtime_prefetch":"off"}}`: "off"} {
		cfg, err := Validate([]byte(raw))
		if err != nil || cfg.Skills.RuntimePrefetch != want {
			t.Errorf("%s = %q %v", raw, cfg.Skills.RuntimePrefetch, err)
		}
	}
	if _, err := Validate([]byte(`{"skills":{"runtime_prefetch":"later"}}`)); err == nil {
		t.Error("accepted an unknown token")
	}
}
