package valueobject

import "testing"

func TestCheckpointAnchorRequestsText(t *testing.T) {
	if got := (CheckpointAnchor{}).RequestsText(); got != "" {
		t.Fatalf("empty anchor renders %q, want empty", got)
	}
	a := CheckpointAnchor{Requests: []string{"first", "second"}}
	want := "<request>\nfirst\n</request>\n\n<request>\nsecond\n</request>"
	if got := a.RequestsText(); got != want {
		t.Fatalf("RequestsText = %q, want %q", got, want)
	}
}

// The omitted line sits between the first block and the rest, singular and
// plural agreeing with the count.
func TestCheckpointAnchorRequestsTextOmitted(t *testing.T) {
	for _, tc := range []struct {
		omitted int
		want    string
	}{
		{1, "<request>\nfirst\n</request>\n\n[1 request in between is left out]\n\n<request>\nsecond\n</request>"},
		{3, "<request>\nfirst\n</request>\n\n[3 requests in between are left out]\n\n<request>\nsecond\n</request>\n\n<request>\nthird\n</request>"},
	} {
		requests := []string{"first", "second"}
		if tc.omitted == 3 {
			requests = append(requests, "third")
		}
		a := CheckpointAnchor{Requests: requests, Omitted: tc.omitted}
		if got := a.RequestsText(); got != tc.want {
			t.Fatalf("Omitted %d: RequestsText = %q, want %q", tc.omitted, got, tc.want)
		}
	}
}

func TestCheckpointAnchorPlanText(t *testing.T) {
	if got := (CheckpointAnchor{}).PlanText(); got != "" {
		t.Fatalf("empty plan renders %q, want empty", got)
	}
	a := CheckpointAnchor{Plan: []PlanStep{
		{Step: "Read the code", Status: "completed"},
		{Step: "Write the test", Status: "in_progress"},
		{Step: "Run the suite", Status: "pending"},
	}}
	want := "1. [completed] Read the code\n2. [in_progress] Write the test\n3. [pending] Run the suite"
	if got := a.PlanText(); got != want {
		t.Fatalf("PlanText = %q, want %q", got, want)
	}
}
