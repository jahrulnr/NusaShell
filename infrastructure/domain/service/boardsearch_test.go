package service

import "testing"

func TestBoardMeaningFilter(t *testing.T) {
	word := map[string]bool{"t-word": true}
	hits := []BoardMeaningHit{
		{TicketID: "t-low", Score: 0.29},
		{TicketID: "t-word", Score: 0.99},
		{TicketID: "t-mid", Score: 0.30},
		{TicketID: "t-high", Score: 0.87},
		{TicketID: "t-neg", Score: -0.5},
	}
	got := BoardMeaningFilter(hits, word)
	want := []BoardMeaningHit{
		{TicketID: "t-high", Score: 0.87},
		{TicketID: "t-mid", Score: 0.30},
	}
	if len(got) != len(want) {
		t.Fatalf("filter = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("filter[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	// Threshold is ThreadMeaningMinScore, not a restated number.
	if ThreadMeaningMinScore != 0.30 {
		t.Fatalf("ThreadMeaningMinScore = %v", ThreadMeaningMinScore)
	}
}

func TestBoardSearchOrder(t *testing.T) {
	meaning := []BoardMeaningHit{
		{TicketID: "t-m1", Score: 0.9},
		{TicketID: "t-m2", Score: 0.8},
		{TicketID: "t-word", Score: 0.7},
		{TicketID: "t-m3", Score: 0.6},
	}
	// Word hits keep stored order; meaning follows, deduplicated, capped.
	got := BoardSearchOrder([]string{"t-w1", "t-w2"}, meaning, 4)
	want := []string{"t-w1", "t-w2", "t-m1", "t-m2"}
	if len(got) != len(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order[%d] = %q, want %q (%v)", i, got[i], want[i], got)
		}
	}
	// A full word page leaves no room for meaning.
	got = BoardSearchOrder([]string{"t-w1", "t-w2"}, meaning, 2)
	if len(got) != 2 || got[0] != "t-w1" || got[1] != "t-w2" {
		t.Fatalf("full page order = %v", got)
	}
	// Duplicate word ids collapse.
	got = BoardSearchOrder([]string{"t-w1", "t-w1"}, nil, 10)
	if len(got) != 1 {
		t.Fatalf("dedup order = %v", got)
	}
}
