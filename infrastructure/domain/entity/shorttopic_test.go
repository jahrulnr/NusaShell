package entity

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestNewShortTopicValidation(t *testing.T) {
	now := time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC)
	if _, err := NewShortTopic("", "  ", "does things", "2026-03-10", now); err == nil {
		t.Fatal("an empty label was accepted")
	}
	if _, err := NewShortTopic("", "deploys", "  ", "2026-03-10", now); err == nil {
		t.Fatal("an empty summary was accepted")
	}
	label60 := strings.Repeat("l", ShortTopicLabelMax)
	if _, err := NewShortTopic("", label60, "s", "2026-03-10", now); err != nil {
		t.Fatalf("a %d-rune label was refused: %v", ShortTopicLabelMax, err)
	}
	if _, err := NewShortTopic("", label60+"x", "s", "2026-03-10", now); err == nil {
		t.Fatal("a label past the maximum was accepted")
	}
	summary200 := strings.Repeat("s", ShortTopicSummaryMax)
	if _, err := NewShortTopic("", "l", summary200, "2026-03-10", now); err != nil {
		t.Fatalf("a %d-rune summary was refused: %v", ShortTopicSummaryMax, err)
	}
	if _, err := NewShortTopic("", "l", summary200+"x", "2026-03-10", now); err == nil {
		t.Fatal("a summary past the maximum was accepted")
	}
}

func TestNewShortTopicDefaults(t *testing.T) {
	now := time.Date(2026, 3, 10, 4, 0, 0, 0, time.UTC)
	topic, err := NewShortTopic("", "  Friday deploys  ", "  ships on Fridays  ", "2026-03-10", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(topic.ID(), "stt_") {
		t.Fatalf("id %q lacks the stt prefix", topic.ID())
	}
	if topic.Label() != "Friday deploys" || topic.Summary() != "ships on Fridays" {
		t.Fatalf("texts not trimmed: %q %q", topic.Label(), topic.Summary())
	}
	if topic.Weight() != 1 || topic.DaysSeen() != 1 || topic.LastSeen() != "2026-03-10" {
		t.Fatalf("defaults: weight %v days %d lastSeen %q", topic.Weight(), topic.DaysSeen(), topic.LastSeen())
	}
	if !topic.CreatedAt().Equal(now) || !topic.UpdatedAt().Equal(now) {
		t.Fatal("timestamps not set to now")
	}
}

func TestShortTopicRuneBoundaries(t *testing.T) {
	now := time.Now()
	// The bounds count runes, not bytes: a label of 60 two-byte runes is
	// at the limit, 61 is over.
	label := strings.Repeat("é", ShortTopicLabelMax)
	if utf8.RuneCountInString(label) != ShortTopicLabelMax {
		t.Fatal("fixture is not 60 runes")
	}
	if _, err := NewShortTopic("", label, "s", "d", now); err != nil {
		t.Fatalf("60 two-byte runes refused: %v", err)
	}
	if _, err := NewShortTopic("", label+"x", "s", "d", now); err == nil {
		t.Fatal("61 runes accepted")
	}
}
