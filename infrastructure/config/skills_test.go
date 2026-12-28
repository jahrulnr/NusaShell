package config

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The settable leaves come from the marshaled defaults (application/setting
// schemaLeaf), so a fresh config must carry the default on the wire.
func TestSkillsImprovementDefaultsSuggestAndIsSettable(t *testing.T) {
	raw, err := json.Marshal(NewConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"skills":{"improvement":"suggest","catalog_max_bytes":32768,"review":{"model":{"agent":"","provider":"","model":"","fusion":""},"cadence":15,"budget_percent":60},"builder":{"model":{"agent":"","provider":"","model":"","fusion":""},"daily_nominations":2},"runtime_prefetch":"on"}`) {
		t.Fatalf("defaults do not carry the documented skills defaults: %s", raw)
	}
}

// The catalog budget is the owner's. An omitted leaf takes the design
// default; an explicit 0 is a real choice — "no budget", so the loop cannot
// learn a skill — and a pointer is what tells the two apart, because the
// defaults pass fills every zero int leaf. A negative is a value, and it is
// refused.
func TestSkillsCatalogBudgetIsSettable(t *testing.T) {
	cfg, err := Validate([]byte(`{"skills":{"improvement":"off"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Skills.CatalogBudget() != 32768 || cfg.Skills.CatalogMaxBytes == nil || *cfg.Skills.CatalogMaxBytes != 32768 {
		t.Fatalf("omitted budget = %v (%v), want 32768", cfg.Skills.CatalogBudget(), cfg.Skills.CatalogMaxBytes)
	}
	cfg, err = Validate([]byte(`{"skills":{"catalog_max_bytes":0}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Skills.CatalogBudget() != 0 || cfg.Skills.CatalogMaxBytes == nil || *cfg.Skills.CatalogMaxBytes != 0 {
		t.Fatalf("explicit zero = %v (%v), want 0 kept: zero is the owner's no-budget", cfg.Skills.CatalogBudget(), cfg.Skills.CatalogMaxBytes)
	}
	cfg, err = Validate([]byte(`{"skills":{"catalog_max_bytes":4096}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Skills.CatalogBudget() != 4096 {
		t.Fatalf("budget = %d, want 4096", cfg.Skills.CatalogBudget())
	}
	if _, err := Validate([]byte(`{"skills":{"catalog_max_bytes":-1}}`)); err == nil || !strings.Contains(apperror.As(err).Caused(), "must not be negative") {
		t.Fatalf("a negative catalog budget: %v; want a refusal naming it", err)
	}
}

// The leaf round-trips what the owner wrote: an explicit 0 stays 0 on the
// wire — not null, not the default — and an absent leaf marshals the default
// Normalize filled.
func TestSkillsCatalogBudgetRoundTrips(t *testing.T) {
	zero, err := Validate([]byte(`{"skills":{"catalog_max_bytes":0}}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(zero)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"catalog_max_bytes":0`) {
		t.Fatalf("explicit zero did not round-trip as 0: %s", raw)
	}
	absent, err := Validate([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(absent)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"catalog_max_bytes":32768`) {
		t.Fatalf("an absent leaf did not marshal the default: %s", raw)
	}
}

// CatalogBudget answers the number the surfaces consume: the default while
// the leaf was never set — a zero SkillsConfig included — and the owner's
// value, including an explicit 0, once it was.
func TestSkillsCatalogBudgetMethod(t *testing.T) {
	if got := (SkillsConfig{}).CatalogBudget(); got != 32768 {
		t.Fatalf("zero SkillsConfig budget = %d, want 32768", got)
	}
	zero := 0
	if got := (SkillsConfig{CatalogMaxBytes: &zero}).CatalogBudget(); got != 0 {
		t.Fatalf("explicit zero budget = %d, want 0", got)
	}
}

// The review leaves are the pass's surface: an empty model falls back to
// the utility role, and cadence and budget window carry their documented
// defaults until the owner sets them.
func TestSkillsReviewDefaultsAndModelShapes(t *testing.T) {
	cfg, err := Validate([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	r := cfg.Skills.Review
	if r.Cadence == nil || *r.Cadence != 15 || r.BudgetPercent != 60 {
		t.Fatalf("review defaults = %+v, want cadence 15, budget 60", r)
	}
	// An explicit 0 is the owner's off switch — it must survive normalization
	// rather than collapse into the default like an absent leaf would.
	off, err := Validate([]byte(`{"skills":{"review":{"cadence":0}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if off.Skills.Review.Cadence == nil || *off.Skills.Review.Cadence != 0 {
		t.Fatalf("explicit cadence 0 normalized to %v, want 0 (off)", off.Skills.Review.Cadence)
	}
	if r.Model.Assigned() {
		t.Fatalf("review model default is assigned: %+v", r.Model)
	}
	for _, tc := range []struct {
		name string
		json string
		ok   bool
	}{
		{"agent", `{"skills":{"review":{"model":{"agent":"claude"}}}}`, true},
		{"provider model", `{"skills":{"review":{"model":{"provider":"openrouter","model":"qwen"}}}}`, true},
		{"both", `{"skills":{"review":{"model":{"agent":"claude","provider":"openrouter","model":"qwen"}}}}`, false},
		{"provider alone", `{"skills":{"review":{"model":{"provider":"openrouter"}}}}`, false},
		{"model alone", `{"skills":{"review":{"model":{"model":"qwen"}}}}`, false},
		{"fusion", `{"skills":{"review":{"model":{"fusion":"pair"}}}}`, false},
	} {
		if _, err := Validate([]byte(tc.json)); (err == nil) != tc.ok {
			t.Fatalf("%s: accepted = %v, want %v (err %v)", tc.name, err == nil, tc.ok, err)
		}
	}
}

// The cadence knobs are non-negative counts and the budget a share of the
// window: zero is unset and takes the default — except cadence, where an
// explicit 0 is the owner's off switch — a negative or an over-100 share is
// a value and refused.
func TestSkillsReviewKnobsValidate(t *testing.T) {
	for _, tc := range []struct {
		name string
		json string
		ok   bool
	}{
		{"cadence zero", `{"skills":{"review":{"cadence":0}}}`, true},
		{"cadence set", `{"skills":{"review":{"cadence":30}}}`, true},
		{"cadence negative", `{"skills":{"review":{"cadence":-1}}}`, false},
		{"budget zero", `{"skills":{"review":{"budget_percent":0}}}`, true},
		{"budget full", `{"skills":{"review":{"budget_percent":100}}}`, true},
		{"budget over", `{"skills":{"review":{"budget_percent":101}}}`, false},
		{"budget negative", `{"skills":{"review":{"budget_percent":-5}}}`, false},
	} {
		if _, err := Validate([]byte(tc.json)); (err == nil) != tc.ok {
			t.Fatalf("%s: accepted = %v, want %v (err %v)", tc.name, err == nil, tc.ok, err)
		}
	}
}

// The builder's daily nomination cap is the owner's: an omitted leaf takes
// the default 2, an explicit 0 is "nominations off" and must survive
// normalization, and a negative is refused.
func TestSkillsBuilderNominations(t *testing.T) {
	cfg, err := Validate([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Skills.Builder.Nominations() != 2 {
		t.Fatalf("absent daily_nominations = %d, want 2", cfg.Skills.Builder.Nominations())
	}
	off, err := Validate([]byte(`{"skills":{"builder":{"daily_nominations":0}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if off.Skills.Builder.Nominations() != 0 || off.Skills.Builder.DailyNominations == nil || *off.Skills.Builder.DailyNominations != 0 {
		t.Fatalf("explicit 0 normalized to %v, want 0 (off)", off.Skills.Builder.DailyNominations)
	}
	set, err := Validate([]byte(`{"skills":{"builder":{"daily_nominations":5}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if set.Skills.Builder.Nominations() != 5 {
		t.Fatalf("daily_nominations = %d, want 5", set.Skills.Builder.Nominations())
	}
	if _, err := Validate([]byte(`{"skills":{"builder":{"daily_nominations":-1}}}`)); err == nil || !strings.Contains(apperror.As(err).Caused(), "must not be negative") {
		t.Fatalf("a negative daily_nominations: %v; want a refusal naming it", err)
	}
	// A zero-value config — never normalized — still answers the default.
	if got := (SkillBuilderConfig{}).Nominations(); got != 2 {
		t.Fatalf("zero SkillBuilderConfig nominations = %d, want 2", got)
	}
}

// off, observe, and suggest are the modes this build can honor. Anything
// else is refused, so a typo cannot select a mode that does not exist.
func TestSkillsImprovementAcceptsTheThreeModes(t *testing.T) {
	for _, tc := range []struct {
		mode string
		ok   bool
	}{{"off", true}, {"observe", true}, {"suggest", true}, {"on", false}} {
		cfg, err := Validate(fmt.Appendf(nil, `{"skills":{"improvement":%q}}`, tc.mode))
		if got := err == nil; got != tc.ok {
			t.Fatalf("improvement %q accepted = %v, want %v (err %v)", tc.mode, got, tc.ok, err)
		}
		if !tc.ok {
			continue
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), fmt.Sprintf(`"improvement":%q`, tc.mode)) {
			t.Fatalf("the written config lost improvement %q: %s", tc.mode, raw)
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
