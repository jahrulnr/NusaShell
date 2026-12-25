package valueobject

import (
	"fmt"
	"strings"
)

// PlanStep is one step of the plan a model recorded with update_plan.
type PlanStep struct {
	Step   string
	Status string // pending, in_progress, or completed
}

// CheckpointAnchor is what a compaction checkpoint carries forward by code,
// never through the model's summary: the requests the room was given, in the
// requester's own words, and the steps of the last plan the model recorded.
// Each fold starts from the previous checkpoint's anchor, so the goal
// survives any number of folds without being paraphrased.
type CheckpointAnchor struct {
	// Requests are verbatim request texts, oldest first. Requests[0] is the
	// first request the room was given; a fold never drops it.
	Requests []string
	// Omitted counts the requests left out between Requests[0] and Requests[1].
	Omitted int
	// Plan is the last recorded plan while it has an open step; nil when none.
	Plan []PlanStep
}

// Set reports whether the anchor carries anything.
func (a CheckpointAnchor) Set() bool { return len(a.Requests) > 0 || len(a.Plan) > 0 }

// RequestsText renders Requests for the checkpoint.
func (a CheckpointAnchor) RequestsText() string {
	if len(a.Requests) == 0 {
		return ""
	}
	parts := make([]string, 0, len(a.Requests)+1)
	parts = append(parts, "<request>\n"+a.Requests[0]+"\n</request>")
	if a.Omitted > 0 {
		if a.Omitted == 1 {
			parts = append(parts, "[1 request in between is left out]")
		} else {
			parts = append(parts, fmt.Sprintf("[%d requests in between are left out]", a.Omitted))
		}
	}
	for _, r := range a.Requests[1:] {
		parts = append(parts, "<request>\n"+r+"\n</request>")
	}
	return strings.Join(parts, "\n\n")
}

// PlanText renders Plan for the checkpoint.
func (a CheckpointAnchor) PlanText() string {
	if len(a.Plan) == 0 {
		return ""
	}
	lines := make([]string, len(a.Plan))
	for i, s := range a.Plan {
		lines[i] = fmt.Sprintf("%d. [%s] %s", i+1, s.Status, s.Step)
	}
	return strings.Join(lines, "\n")
}
