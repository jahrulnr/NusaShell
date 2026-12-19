package entity

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func anchorUser(t *testing.T, text string, ut enum.LLMUserType) Message {
	t.Helper()
	m, err := NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	m.SetUserType(ut)
	return m
}

func anchorAssistant(t *testing.T, text string) Message {
	t.Helper()
	m, err := NewMessage(enum.RoleAssistant, text)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func anchorCheckpoint(t *testing.T, a valueobject.CheckpointAnchor) Message {
	t.Helper()
	m := anchorUser(t, "[COMPACTION CHECKPOINT]", enum.LLMUserTypeCompaction)
	m.SetCheckpointAnchor(a)
	return m
}

// The first fold collects every request the sealed history holds — owner
// input and relays — while system payloads and non-user lines stay out.
func TestNextCheckpointAnchorFirstFold(t *testing.T) {
	sealed := []Message{
		anchorUser(t, "A", enum.LLMUserTypeOrigin),
		anchorAssistant(t, "reply"),
		anchorUser(t, "H", enum.LLMUserTypeHarness),
		anchorUser(t, "S", enum.LLMUserTypeSystem),
		anchorUser(t, "R", enum.LLMUserTypeRelay),
		anchorUser(t, "B", enum.LLMUserTypeOrigin),
		anchorUser(t, "   ", enum.LLMUserTypeOrigin), // blank content is no request
	}
	got := NextCheckpointAnchor(sealed, nil, false)
	want := []string{"A", "R", "B"}
	if len(got.Requests) != len(want) {
		t.Fatalf("Requests = %q, want %q", got.Requests, want)
	}
	for i := range want {
		if got.Requests[i] != want[i] {
			t.Fatalf("Requests = %q, want %q", got.Requests, want)
		}
	}
	if got.Omitted != 0 || got.Plan != nil {
		t.Fatalf("anchor = %+v, want Omitted 0 and no plan", got)
	}
}

// A fold starts from the previous checkpoint's anchor: its requests carry
// forward and only the newly sealed requests append.
func TestNextCheckpointAnchorCarriesForward(t *testing.T) {
	sealed := []Message{
		anchorCheckpoint(t, valueobject.CheckpointAnchor{Requests: []string{"A", "B"}}),
		anchorUser(t, "C", enum.LLMUserTypeOrigin),
	}
	got := NextCheckpointAnchor(sealed, nil, false)
	want := []string{"A", "B", "C"}
	if len(got.Requests) != len(want) {
		t.Fatalf("Requests = %q, want %q", got.Requests, want)
	}
	for i := range want {
		if got.Requests[i] != want[i] {
			t.Fatalf("Requests = %q, want %q", got.Requests, want)
		}
	}
}

// The budget keeps the first request always and the newest run that fits;
// everything older between them counts as omitted on top of the previous
// checkpoint's own omissions.
func TestNextCheckpointAnchorBudget(t *testing.T) {
	sealed := []Message{
		anchorCheckpoint(t, valueobject.CheckpointAnchor{Requests: []string{"A"}, Omitted: 2}),
	}
	for i := range 5 {
		text := string(rune('a'+i)) + strings.Repeat("x", 2999) // 3000 runes each
		sealed = append(sealed, anchorUser(t, text, enum.LLMUserTypeOrigin))
	}
	got := NextCheckpointAnchor(sealed, nil, false)
	if len(got.Requests) != 4 || got.Requests[0] != "A" {
		t.Fatalf("Requests = %d entries %q…, want first + three newest", len(got.Requests), got.Requests)
	}
	// The kept run is the newest three in chronological order.
	for i, want := range []string{"c", "d", "e"} {
		if got.Requests[i+1][0] != want[0] {
			t.Fatalf("Requests[%d] = %q…, want the newest-three run", i+1, got.Requests[i+1][:1])
		}
	}
	if got.Omitted != 4 {
		t.Fatalf("Omitted = %d, want 4", got.Omitted)
	}
}

// A request longer than CheckpointRequestChars is clipped on a rune
// boundary — a multibyte string must not lose half a character.
func TestNextCheckpointAnchorClipsLongRequest(t *testing.T) {
	long := strings.Repeat("é", 10000) // 10000 runes, 20000 bytes
	sealed := []Message{anchorUser(t, long, enum.LLMUserTypeOrigin)}
	got := NextCheckpointAnchor(sealed, nil, false)
	if len(got.Requests) != 1 {
		t.Fatalf("Requests = %d entries, want 1", len(got.Requests))
	}
	want := string([]rune(long)[:CheckpointRequestChars]) + "\n[… clipped]"
	if got.Requests[0] != want {
		t.Fatalf("clipped request = %d runes, want first %d + marker", utf8.RuneCountInString(got.Requests[0]), CheckpointRequestChars)
	}
	if utf8.RuneCountInString(got.Requests[0]) != CheckpointRequestChars+utf8.RuneCountInString("\n[… clipped]") {
		t.Fatal("the clip must not split a rune")
	}
}

// A found plan with an open step replaces the previous checkpoint's plan.
func TestNextCheckpointAnchorPlanReplaced(t *testing.T) {
	prev := valueobject.CheckpointAnchor{
		Requests: []string{"A"},
		Plan:     []valueobject.PlanStep{{Step: "old step", Status: "pending"}},
	}
	sealed := []Message{
		anchorCheckpoint(t, prev),
		anchorUser(t, "B", enum.LLMUserTypeOrigin),
	}
	plan := []valueobject.PlanStep{{Step: "new step", Status: "in_progress"}}
	got := NextCheckpointAnchor(sealed, plan, true)
	if len(got.Plan) != 1 || got.Plan[0].Step != "new step" {
		t.Fatalf("Plan = %+v, want the new plan", got.Plan)
	}
}

// A plan whose every step completed drops the anchor's plan even though the
// previous checkpoint carried one.
func TestNextCheckpointAnchorPlanFinished(t *testing.T) {
	prev := valueobject.CheckpointAnchor{
		Requests: []string{"A"},
		Plan:     []valueobject.PlanStep{{Step: "old step", Status: "pending"}},
	}
	sealed := []Message{anchorCheckpoint(t, prev)}
	plan := []valueobject.PlanStep{{Step: "done", Status: "completed"}}
	got := NextCheckpointAnchor(sealed, plan, true)
	if got.Plan != nil {
		t.Fatalf("Plan = %+v, want nil for an all-completed plan", got.Plan)
	}
}

// With no plan call in the fold's visible history the previous checkpoint's
// plan carries forward untouched.
func TestNextCheckpointAnchorPlanCarried(t *testing.T) {
	prevPlan := []valueobject.PlanStep{{Step: "old step", Status: "in_progress"}}
	prev := valueobject.CheckpointAnchor{Requests: []string{"A"}, Plan: prevPlan}
	sealed := []Message{
		anchorCheckpoint(t, prev),
		anchorUser(t, "B", enum.LLMUserTypeOrigin),
	}
	got := NextCheckpointAnchor(sealed, nil, false)
	if len(got.Plan) != 1 || got.Plan[0].Step != "old step" {
		t.Fatalf("Plan = %+v, want the carried plan", got.Plan)
	}
}
