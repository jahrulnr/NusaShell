package repository

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Every mark combination answers every room policy the same way: the
// methods on ConversationInfo are the only reads callers make, so the
// table pins what each stored shape means.
func TestConversationInfoRoomPolicy(t *testing.T) {
	parentGone := func(string) bool { return false }
	parentThere := func(string) bool { return true }

	for _, tc := range []struct {
		name           string
		info           ConversationInfo
		listedOrphan   bool
		listedParent   bool
		feedsMemory    bool
		ledFusion      string
		worksFor       string
		worksForResult bool
		activeSide     bool
	}{
		{
			name:         "owner",
			info:         ConversationInfo{FusionID: "fusion_t"},
			listedOrphan: true, listedParent: true,
			feedsMemory: true,
			ledFusion:   "fusion_t",
		},
		{
			name:         "resident",
			info:         ConversationInfo{Marks: valueobject.RoomMarks{Resident: true}, FusionID: "fusion_t"},
			listedOrphan: true, listedParent: true,
			feedsMemory: true,
			ledFusion:   "fusion_t",
		},
		{
			name:         "watch lists only once its resident is gone",
			info:         ConversationInfo{Marks: valueobject.RoomMarks{WatchOf: "res"}},
			listedOrphan: true, listedParent: false,
			feedsMemory: true,
		},
		{
			name:         "sidekick lists only once its lead is gone, and never while prepared or detached",
			info:         ConversationInfo{Marks: valueobject.RoomMarks{SidekickOf: "lead"}},
			listedOrphan: true, listedParent: false,
			feedsMemory: true,
			worksFor:    "lead", worksForResult: true,
			activeSide: true,
		},
		{
			name: "prepared sidekick never lists",
			info: ConversationInfo{Marks: valueobject.RoomMarks{SidekickOf: "lead"},
				SidePrepared: true},
			feedsMemory: true,
			worksFor:    "lead", worksForResult: true,
			activeSide: true,
		},
		{
			name: "detached sidekick is retained, not active",
			info: ConversationInfo{Marks: valueobject.RoomMarks{SidekickOf: "lead"},
				SideDetachedAt: time.Now()},
			feedsMemory: true,
			worksFor:    "lead", worksForResult: true,
		},
		{
			name:         "sandboxed owner feeds no memory and never leads a fusion",
			info:         ConversationInfo{Marks: valueobject.RoomMarks{Sandboxed: true}, FusionID: "fusion_t", MemoryOff: false},
			listedOrphan: true, listedParent: true,
			feedsMemory: false,
		},
		{
			name:         "memory off silences a feeding role",
			info:         ConversationInfo{Marks: valueobject.RoomMarks{Resident: true}, MemoryOff: true},
			listedOrphan: true, listedParent: true,
			feedsMemory: false,
		},
		{
			name: "sidekick never leads its stored fusion",
			info: ConversationInfo{Marks: valueobject.RoomMarks{SidekickOf: "lead"},
				FusionID: "fusion_t", SideFusionID: "fusion_t"},
			listedOrphan: true, feedsMemory: true,
			worksFor: "lead", worksForResult: true,
			activeSide: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := tc.info
			if got := i.Listed(parentGone); got != tc.listedOrphan {
				t.Errorf("Listed(parent gone) = %v, want %v", got, tc.listedOrphan)
			}
			if got := i.Listed(parentThere); got != tc.listedParent {
				t.Errorf("Listed(parent there) = %v, want %v", got, tc.listedParent)
			}
			if got := i.FeedsMemory(); got != tc.feedsMemory {
				t.Errorf("FeedsMemory() = %v, want %v", got, tc.feedsMemory)
			}
			if got := i.LedFusion(); got != tc.ledFusion {
				t.Errorf("LedFusion() = %q, want %q", got, tc.ledFusion)
			}
			if got := i.WorksFor(tc.worksFor); got != tc.worksForResult {
				t.Errorf("WorksFor(%q) = %v, want %v", tc.worksFor, got, tc.worksForResult)
			}
			if got := i.WorksFor(""); got {
				t.Errorf("WorksFor(\"\") = true, want false")
			}
			if got := i.ActiveSide(); got != tc.activeSide {
				t.Errorf("ActiveSide() = %v, want %v", got, tc.activeSide)
			}
			if i.Role() != i.Marks.Role() {
				t.Errorf("Role() = %v, want marks' %v", i.Role(), i.Marks.Role())
			}
		})
	}
}

// A stored record that carries two marks opens as the most confined role;
// its policy answers follow that role, not the extra mark.
func TestConversationInfoDualMarksFollowTheRole(t *testing.T) {
	i := ConversationInfo{Marks: valueobject.RoomMarks{Resident: true, WatchOf: "res"}}
	if got := i.Role(); got != enum.RoomWatch {
		t.Fatalf("Role() = %v, want watch (most confined wins)", got)
	}
	if i.Listed(func(string) bool { return true }) {
		t.Error("a watch room lists while its resident exists")
	}
	if i.WorksFor("res") {
		t.Error("a resident+watch record works for nothing — it is a watch")
	}
}
