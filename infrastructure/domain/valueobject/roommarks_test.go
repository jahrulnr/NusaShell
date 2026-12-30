package valueobject

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// Each single mark names its role; no marks is the owner's own thread.
func TestRoomMarksRole(t *testing.T) {
	for _, tc := range []struct {
		name  string
		marks RoomMarks
		want  enum.RoomRole
	}{
		{"none", RoomMarks{}, enum.RoomOwner},
		{"resident", RoomMarks{Resident: true}, enum.RoomResident},
		{"watch", RoomMarks{WatchOf: "c_res"}, enum.RoomWatch},
		{"sidekick", RoomMarks{SidekickOf: "c_lead"}, enum.RoomSidekick},
		{"critic", RoomMarks{CriticOf: "c_lead"}, enum.RoomCritic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.marks.Role(); got != tc.want {
				t.Fatalf("Role() = %v, want %v", got, tc.want)
			}
			if tc.marks.Conflict() {
				t.Fatal("a single mark is not a conflict")
			}
		})
	}
}

// Every pair of role marks is a conflict, and the room opens as the more
// confined one: sidekick, watch, resident.
func TestRoomMarksPairsConflict(t *testing.T) {
	marks := map[string]RoomMarks{
		"resident": {Resident: true},
		"watch":    {WatchOf: "c_res"},
		"sidekick": {SidekickOf: "c_lead"},
		"critic":   {CriticOf: "c_lead"},
	}
	precedence := []string{"sidekick", "critic", "watch", "resident"}
	names := []string{"resident", "watch", "sidekick", "critic"}
	for _, a := range names {
		for _, z := range names {
			if a == z {
				continue
			}
			t.Run(a+"+"+z, func(t *testing.T) {
				m := marks[a]
				switch z {
				case "resident":
					m.Resident = true
				case "watch":
					m.WatchOf = "c_res"
				case "sidekick":
					m.SidekickOf = "c_lead"
				case "critic":
					m.CriticOf = "c_lead"
				}
				if !m.Conflict() {
					t.Fatal("two role marks did not conflict")
				}
				// The winner is the earlier of the two in precedence order.
				ai, zi := -1, -1
				for i, p := range precedence {
					if p == a {
						ai = i
					}
					if p == z {
						zi = i
					}
				}
				want := marks[a].Role()
				if zi < ai {
					want = marks[z].Role()
				}
				if got := m.Role(); got != want {
					t.Fatalf("Role() = %v, want %v", got, want)
				}
			})
		}
	}
}

// The sandbox mark alone is an owner room, not a conflict; combined with
// any role mark it is one, and every combined answer follows the mark.
func TestRoomMarksSandboxed(t *testing.T) {
	m := RoomMarks{Sandboxed: true}
	if m.Role() != enum.RoomOwner {
		t.Fatalf("sandboxed alone Role() = %v, want owner", m.Role())
	}
	if m.Conflict() {
		t.Fatal("sandboxed alone conflicts")
	}
	if m.RunsOn(enum.RuntimeHarness) != true || m.RunsOn(enum.RuntimeAgent) || m.RunsOn(enum.RuntimeStudio) {
		t.Fatal("sandboxed runs only on the harness")
	}
	if m.LeadsFusion() || !m.LocalOnly() || !m.Confined() || !m.ImportProtected() || m.FeedsMemory() || m.LearnsSkills() {
		t.Fatal("sandboxed combined answers wrong")
	}
	for _, role := range []RoomMarks{{Resident: true}, {WatchOf: "c_res"}, {SidekickOf: "c_lead"}, {CriticOf: "c_lead"}} {
		combined := role
		combined.Sandboxed = true
		if !combined.Conflict() {
			t.Fatalf("sandboxed + %s did not conflict", combined.Role())
		}
	}
}

// Parent names the room a child works for: a sidekick's lead, a watch
// room's resident, nothing for the rest.
func TestRoomMarksParent(t *testing.T) {
	if got := (RoomMarks{SidekickOf: "c_lead"}).Parent(); got != "c_lead" {
		t.Fatalf("sidekick Parent() = %q", got)
	}
	if got := (RoomMarks{CriticOf: "c_lead"}).Parent(); got != "c_lead" {
		t.Fatalf("critic Parent() = %q", got)
	}
	if got := (RoomMarks{WatchOf: "c_res"}).Parent(); got != "c_res" {
		t.Fatalf("watch Parent() = %q", got)
	}
	for _, m := range []RoomMarks{{}, {Resident: true}, {Sandboxed: true}} {
		if got := m.Parent(); got != "" {
			t.Fatalf("%+v Parent() = %q, want empty", m, got)
		}
	}
}
