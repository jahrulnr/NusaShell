package valueobject

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func testDB() ModelDatabase {
	return ModelDatabase{Models: map[string]ModelRecord{
		"anthropic/claude-opus-5-6":            {Inputs: []enum.Modality{enum.ModalityText, enum.ModalityImage}, Released: "2026-01-01"},
		"anthropic/claude-opus-4-5":            {Inputs: []enum.Modality{enum.ModalityText}, Released: "2025-11-01"},
		"anthropic/claude-3-5-sonnet":          {Inputs: []enum.Modality{enum.ModalityText, enum.ModalityImage}, Released: "2024-10-22"},
		"openai/gpt-6-sol":                     {Inputs: []enum.Modality{enum.ModalityText}, Released: "2026-02-01"},
		"google/gemini-helium":                 {Inputs: []enum.Modality{enum.ModalityText, enum.ModalityImage, enum.ModalityFile}, Released: "2026-03-01"},
		"opencode/big-pickle":                  {Inputs: []enum.Modality{enum.ModalityText}, Released: "2026-01-15"},
		"llmgateway/gpt-6.1-sol":               {Inputs: []enum.Modality{enum.ModalityText, enum.ModalityImage}, Released: "2026-04-01"},
		"openrouter/anthropic/claude-opus-4-5": {Inputs: []enum.Modality{enum.ModalityText}, Released: "2025-12-01"},
	}}
}

func TestModelDatabaseResolve(t *testing.T) {
	db := testDB()
	cases := []struct {
		id        string
		wantMatch string // "" = not found
	}{
		// A bracketed caller spelling resolves to the bare vendor entry.
		{"claude-opus-5-6[context=300k,reasoning_effort=high]", "claude-opus-5-6"},
		// The bare family name takes the newest anthropic release.
		{"opus", "claude-opus-5-6"},
		{"Opus", "claude-opus-5-6"},
		{"sonnet", "claude-3-5-sonnet"},
		// An effort suffix rides on the spelled id; the model under it resolves.
		{"gpt-6-sol-high", "gpt-6-sol"},
		{"gpt-6-sol-xhigh", "gpt-6-sol"},
		{"gemini-helium[context=300k]", "gemini-helium"},
		// An id that already carries its provider matches its own key.
		{"opencode/big-pickle", "big-pickle"},
		{"OPENCODE/BIG-PICKLE", "big-pickle"},
		// A name that exists only under a reseller is not found: the
		// vendor table never reaches into another provider's shelf.
		{"big-pickle", ""},
		{"gpt-6.1-sol", ""},
		// Caller syntax with nothing under it, and ids no rule covers.
		{"default[]", ""},
		{"composer-2.5[fast=true]", ""},
		{"", ""},
		{"   ", ""},
	}
	for _, tc := range cases {
		match, rec, ok := db.Resolve(tc.id)
		if tc.wantMatch == "" {
			if ok {
				t.Fatalf("Resolve(%q) = %q/%v, want not found", tc.id, match, rec)
			}
			continue
		}
		if !ok {
			t.Fatalf("Resolve(%q) not found, want match %q", tc.id, tc.wantMatch)
		}
		if match != tc.wantMatch {
			t.Fatalf("Resolve(%q) match = %q, want %q", tc.id, match, tc.wantMatch)
		}
		if len(rec.Inputs) == 0 {
			t.Fatalf("Resolve(%q) record has no inputs", tc.id)
		}
	}
}

// The family-name rule stops dead when anthropic lists no such model —
// it never falls through to another vendor's entry for the same word.
func TestModelDatabaseResolveFamilyMissStops(t *testing.T) {
	db := ModelDatabase{Models: map[string]ModelRecord{
		"openai/opus-9": {Inputs: []enum.Modality{enum.ModalityText}},
	}}
	if _, _, ok := db.Resolve("opus"); ok {
		t.Fatal("a bare family name resolved to another vendor's entry")
	}
}

// Ties on Released go to the shortest key, then the lexicographically
// greatest.
func TestModelDatabaseResolveFamilyTieBreak(t *testing.T) {
	db := ModelDatabase{Models: map[string]ModelRecord{
		"anthropic/claude-opus-4-5": {Inputs: []enum.Modality{enum.ModalityText}, Released: "2025-01-01"},
		"anthropic/claude-4-opus":   {Inputs: []enum.Modality{enum.ModalityText}, Released: "2025-01-01"},
	}}
	match, _, ok := db.Resolve("OPUS")
	if !ok {
		t.Fatal("opus not found")
	}
	// Same Released: "claude-4-opus" is the shortest key.
	if match != "claude-4-opus" {
		t.Fatalf("tie match = %q, want claude-4-opus", match)
	}
}
