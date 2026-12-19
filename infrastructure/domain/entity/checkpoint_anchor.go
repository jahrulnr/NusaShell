package entity

import (
	"strings"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// CheckpointRequestChars is how many characters (runes) of one request a
// checkpoint keeps; CheckpointRequestsBudget is the characters (runes) all
// kept requests may fill together.
const (
	CheckpointRequestChars   = 4000
	CheckpointRequestsBudget = 12000
)

// checkpointClipMarker ends a request clipped to CheckpointRequestChars.
const checkpointClipMarker = "\n[… clipped]"

// NextCheckpointAnchor decides what the checkpoint a fold writes carries
// forward. sealed is what the fold seals and may read, oldest first; plan and
// planFound are the newest recorded plan in the fold's visible history
// (planFound false: no plan call was found).
func NextCheckpointAnchor(sealed []Message, plan []valueobject.PlanStep, planFound bool) valueobject.CheckpointAnchor {
	prev := valueobject.CheckpointAnchor{}
	start := 0
	for i := len(sealed) - 1; i >= 0; i-- {
		if sealed[i].Role() == enum.RoleUser && sealed[i].UserType() == enum.LLMUserTypeCompaction {
			prev = sealed[i].CheckpointAnchor()
			start = i + 1
			break
		}
	}
	var fresh []string
	for _, m := range sealed[start:] {
		if m.Role() != enum.RoleUser || m.UserType().SystemPayload() {
			continue
		}
		text := strings.TrimSpace(m.Content())
		if text == "" {
			continue
		}
		if utf8.RuneCountInString(text) > CheckpointRequestChars {
			text = string([]rune(text)[:CheckpointRequestChars]) + checkpointClipMarker
		}
		fresh = append(fresh, text)
	}
	var out valueobject.CheckpointAnchor
	candidates := make([]string, 0, len(prev.Requests)+len(fresh))
	candidates = append(candidates, prev.Requests...)
	candidates = append(candidates, fresh...)
	if len(candidates) > 0 {
		used := utf8.RuneCountInString(candidates[0])
		kept := 0
		for i := len(candidates) - 1; i > 0; i-- {
			n := utf8.RuneCountInString(candidates[i])
			if used+n > CheckpointRequestsBudget {
				break
			}
			used += n
			kept++
		}
		out.Requests = make([]string, 0, kept+1)
		out.Requests = append(out.Requests, candidates[0])
		out.Requests = append(out.Requests, candidates[len(candidates)-kept:]...)
		out.Omitted = prev.Omitted + len(candidates) - 1 - kept
	}
	out.Plan = prev.Plan
	if planFound {
		out.Plan = nil
		for _, s := range plan {
			if s.Status != "completed" {
				out.Plan = plan
				break
			}
		}
	}
	return out
}
