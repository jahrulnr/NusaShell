package config

import "testing"

// Backfill is opt-in: it defaults off, and it takes a JSON boolean.
func TestSearchBackfillIsOptIn(t *testing.T) {
	if NewConfig().Search.Backfill {
		t.Fatal("backfill defaults on")
	}
	on, err := Validate([]byte(`{"search":{"backfill":true}}`))
	if err != nil || !on.Search.Backfill {
		t.Fatalf("backfill true: %v, %v", on.Search.Backfill, err)
	}
	if _, err := Validate([]byte(`{"search":{"backfill":"true"}}`)); err == nil {
		t.Fatal("a string accepted for the backfill switch")
	}
}
