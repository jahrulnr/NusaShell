package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSymbolsDefaults(t *testing.T) {
	cfg := NewConfig()
	if cfg.Symbols.BudgetTokens != 3000 || cfg.Symbols.Workers != 1 || cfg.Symbols.MaxFileBytes != 262144 {
		t.Fatalf("defaults: %+v", cfg.Symbols)
	}
	if cfg.Symbols.IncludeTests {
		t.Fatalf("include_tests must default false (test symbols hidden), got %+v", cfg.Symbols)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"include_tests":false`) {
		t.Fatalf("default config must expose include_tests as a settable leaf: %s", raw)
	}
}

func TestSymbolsLoadIncludeTests(t *testing.T) {
	var c Config
	if err := c.Load(testStore{}, writeConfig(t, `{"symbols":{"budget_tokens":900,"include_tests":true}}`)); err != nil {
		t.Fatal(err)
	}
	if !c.Symbols.IncludeTests || c.Symbols.BudgetTokens != 900 {
		t.Fatalf("symbols.include_tests must load true, got %+v", c.Symbols)
	}
	// Absent stays false (no tag default needed for a bool).
	var d Config
	if err := d.Load(testStore{}, writeConfig(t, `{"symbols":{"budget_tokens":900}}`)); err != nil {
		t.Fatal(err)
	}
	if d.Symbols.IncludeTests {
		t.Fatalf("absent include_tests must stay false, got %+v", d.Symbols)
	}
}

func TestSymbolsNormalizeClamps(t *testing.T) {
	cfg := SymbolsConfig{BudgetTokens: 1, Workers: 0, MaxFileBytes: 3}
	cfg.Normalize()
	if cfg.BudgetTokens != 500 || cfg.Workers != 1 || cfg.MaxFileBytes != 16<<10 {
		t.Fatalf("clamps: %+v", cfg)
	}
	cfg = SymbolsConfig{BudgetTokens: 1 << 30, Workers: 99}
	cfg.Normalize()
	if cfg.BudgetTokens != 20000 || cfg.Workers != 8 {
		t.Fatalf("upper clamps: %+v", cfg)
	}
}
