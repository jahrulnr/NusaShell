package appmemory

import (
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// activityRooms is one on thread whose owner chat spans the five chat
// days the activity block needs, ending inside the learn window.
func activityRooms(t *testing.T) *shortRooms {
	t.Helper()
	at := func(day int, hour, min int) time.Time {
		return time.Date(2026, 3, day, hour, min, 0, 0, time.UTC)
	}
	return &shortRooms{
		updated: []string{"c_web"},
		msgs: map[string][]entity.Message{
			"c_web": {
				ownerLine(t, "m_act5", "early week words", at(5, 10, 0)),
				ownerLine(t, "m_act6", "friday words", at(6, 10, 0)),
				ownerLine(t, "m_act7", "saturday words", at(7, 11, 0)),
				ownerLine(t, "m_act8", "sunday words", at(8, 12, 0)),
				ownerLine(t, "m_act9", "monday words", at(9, 13, 0)),
				ownerLine(t, "m_1", "I write in casual Indonesian.", t0),
			},
		},
	}
}

// Five chat days of owner chat put the activity block into the learn
// prompt, and an about op may quote one of its lines as evidence.
func TestLearnStepActivityBlockPresent(t *testing.T) {
	f := learnSetup(t, activityRooms(t))
	f.model.learnReply = ops(`{"op":"add","kind":"about","text":"Chats on Friday mornings.","evidence":"2026-03-06 10:00"}`)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.model.learnIn, "<owner_activity>") {
		t.Fatalf("the activity block is missing from the learn prompt:\n%s", f.model.learnIn)
	}
	if !strings.Contains(f.model.learnIn, "Fri 2026-03-06 10:00") {
		t.Fatalf("the Friday first-chat line is missing:\n%s", f.model.learnIn)
	}
	lines := f.lines(t)
	if len(lines) != 1 || lines[0].Text() != "Chats on Friday mornings." {
		t.Fatalf("lines = %+v", lines)
	}
	if lines[0].EvidenceMessageID() != "m_act6" {
		t.Fatalf("evidence message id = %q, want the activity line's m_act6", lines[0].EvidenceMessageID())
	}
}

// Under five chat days there is no block — and an about op quoting an
// activity stamp finds no evidence and is refused.
func TestLearnStepActivityBlockAbsent(t *testing.T) {
	rooms := &shortRooms{
		updated: []string{"c_web"},
		msgs: map[string][]entity.Message{
			"c_web": {
				ownerLine(t, "m_1", "I write in casual Indonesian.", t0),
				ownerLine(t, "m_2", "another day", t0.Add(-26*time.Hour)),
			},
		},
	}
	f := learnSetup(t, rooms)
	f.model.learnReply = ops(`{"op":"add","kind":"about","text":"Chats on Friday mornings.","evidence":"2026-03-06 10:00"}`)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.model.learnIn, "<owner_activity>") {
		t.Fatalf("an activity block appeared below five days:\n%s", f.model.learnIn)
	}
	if got := len(f.lines(t)); got != 0 {
		t.Fatalf("an activity-quoted op applied with no block: %d lines", got)
	}
}

// A style op never quotes the activity block: when the owner was around
// is not how they like to be answered.
func TestLearnStepStyleOpRejectsActivityEvidence(t *testing.T) {
	f := learnSetup(t, activityRooms(t))
	f.model.learnReply = ops(`{"op":"add","kind":"style","text":"Likes early-morning chats.","evidence":"2026-03-06 10:00"}`)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	for _, l := range f.lines(t) {
		if l.Kind() == enum.LearnedKindStyle {
			t.Fatalf("a style line learned from the activity block: %+v", l)
		}
	}
}

// Automation runs and channel contacts are not the owner's chat: their
// lines feed neither the owner_messages window nor the activity days.
func TestLearnStepNonOwnerFeedsNeither(t *testing.T) {
	automation := msg(t, enum.RoleUser, "m_auto", "automation secret words")
	automation.SetOrigin(enum.TurnOriginAutomation)
	contact := msg(t, enum.RoleUser, "m_contact", "contact secret words")
	contact.SetOrigin(enum.TurnOriginChannel)
	contact.SetChat(valueobject.ChatSource{
		Channel: "telegram",
		Owner:   false,
		Actor:   &valueobject.ChannelActor{ChatID: "someone-else"},
	})
	rooms := &shortRooms{
		updated: []string{"c_web"},
		msgs: map[string][]entity.Message{
			"c_web": {
				ownerLine(t, "m_1", "I write in casual Indonesian.", t0),
				automation,
				contact,
			},
		},
	}
	f := learnSetup(t, rooms)
	f.model.learnReply = ops()

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.model.learnIn, "automation secret words") || strings.Contains(f.model.learnIn, "contact secret words") {
		t.Fatalf("a non-owner line reached the learn prompt:\n%s", f.model.learnIn)
	}
	if strings.Contains(f.model.learnIn, "<owner_activity>") {
		t.Fatalf("non-owner chats counted toward the activity days:\n%s", f.model.learnIn)
	}
}

// On a full about list a pass still lands a new fact: an update rewrites
// a line, a merge folds two into one and frees the slot the add takes.
func TestLearnStepFullListUpdateAndMergeAdd(t *testing.T) {
	f := learnSetup(t, activityRooms(t))
	var ids []string
	for i := 0; i < aggregate.LearnedProfileMaxPerKind; i++ {
		ids = append(ids, f.seed(t, enum.LearnedKindAbout, "seeded fact "+string(rune('a'+i))))
	}
	f.model.learnReply = ops(
		`{"op":"update","id":"`+ids[0]+`","text":"Seeded fact A, sharpened.","evidence":"casual Indonesian"}`,
		`{"op":"merge","id":"`+ids[1]+`","from":"`+ids[2]+`","text":"Seeded facts B and C."}`,
		`{"op":"add","kind":"about","text":"Brand new fact.","evidence":"casual Indonesian"}`,
	)

	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	lines := f.lines(t)
	if len(lines) != aggregate.LearnedProfileMaxPerKind {
		t.Fatalf("lines = %d, want the cap %d", len(lines), aggregate.LearnedProfileMaxPerKind)
	}
	var updated, merged, added bool
	for _, l := range lines {
		switch l.Text() {
		case "Seeded fact A, sharpened.":
			updated = true
		case "Seeded facts B and C.":
			merged = true
		case "Brand new fact.":
			added = true
		}
		if l.ID() == ids[2] {
			t.Fatal("the merge's from line survived")
		}
	}
	if !updated || !merged || !added {
		t.Fatalf("ops not applied: %+v", lines)
	}
}
