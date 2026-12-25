package appmemory

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
)

// projectLearnRooms is one thread in each of two projects and one in none.
// Both project threads hold the same words, so only the message tells
// which project they were said in.
func projectLearnRooms(t *testing.T) *shortRooms {
	t.Helper()
	return &shortRooms{
		updated:  []string{"c_work", "c_solo", "c_free"},
		projects: map[string]string{"c_work": "p_work", "c_solo": "p_solo"},
		msgs: map[string][]entity.Message{
			"c_work": {ownerLine(t, "m_work", "Stay in scope, only report other bugs.", t0)},
			"c_solo": {ownerLine(t, "m_solo", "Stay in scope, only report other bugs. Just kidding, fix them.", t0)},
			"c_free": {ownerLine(t, "m_free", "I write in casual Indonesian.", t0)},
		},
	}
}

func projectOp(message, name, evidence string) string {
	return `{"op":"project","message":"` + message + `","type":"feedback","name":"` + name +
		`","description":"Report bugs outside the task.","body":"Do not fix them.","evidence":"` + evidence + `"}`
}

func TestLearnStepSuggestsForTheMessagesProject(t *testing.T) {
	f := learnSetup(t, projectLearnRooms(t))
	f.model.learnReply = ops(
		projectOp("m_work", "report-out-of-scope", "only report other bugs"),
		`{"op":"add","kind":"about","text":"Writes in casual Indonesian.","evidence":"casual Indonesian"}`,
	)
	if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`[owner #m_work project="p_work"] Stay`, `[owner #m_solo project="p_solo"] Stay`, "[owner #m_free] I write"} {
		if !strings.Contains(f.model.learnIn, want) {
			t.Fatalf("the learn prompt lacks %q:\n%s", want, f.model.learnIn)
		}
	}
	if strings.Contains(f.model.shortIn, "project=") {
		t.Fatalf("the short-memory prompt changed:\n%s", f.model.shortIn)
	}
	list, err := f.app.Proposals(t.Context(), "pending", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("suggestions = %+v", list.Items)
	}
	if got := list.Items[0]; got.Scope != "project:p_work" || got.ConversationID != "c_work" || got.MessageID != "m_work" {
		t.Fatalf("suggestion landed at %s from %s %s", got.Scope, got.ConversationID, got.MessageID)
	}
	if lines := f.lines(t); len(lines) != 1 || lines[0].Text() != "Writes in casual Indonesian." {
		t.Fatalf("learned lines = %+v", lines)
	}

	// The next pass is told what was already suggested, also once the
	// owner said no.
	if _, err := f.app.DecideProposal(t.Context(), list.Items[0].ID, "dismiss", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.learnStep(t.Context(), f.now, t0.Add(-1), f.model.generate); err != nil {
		t.Fatal(err)
	}
	work := between(f.model.learnIn, `<project_memory project="p_work">`, `<owner_messages>`)
	if !strings.Contains(work, "(suggested) report-out-of-scope") {
		t.Fatalf("the prompt does not list the earlier suggestion:\n%s", f.model.learnIn)
	}
}

func TestLearnStepRefusesProjectOps(t *testing.T) {
	for name, tc := range map[string]struct {
		op            string
		consolidation string
		gates         map[string][2]bool
	}{
		"a message in no project":         {op: projectOp("m_free", "x", "casual Indonesian")},
		"an unknown message":              {op: projectOp("m_gone", "x", "only report other bugs")},
		"words from another message":      {op: projectOp("m_work", "x", "Just kidding, fix them")},
		"suggestions turned off":          {op: projectOp("m_work", "x", "only report other bugs"), consolidation: "off"},
		"project memory off for the room": {op: projectOp("m_work", "x", "only report other bugs"), gates: map[string][2]bool{"p_work": {true, false}}},
	} {
		t.Run(name, func(t *testing.T) {
			f := learnSetup(t, projectLearnRooms(t))
			f.app.projects = testProjects{gates: tc.gates}
			if tc.consolidation != "" {
				f.app.consolidation = func() string { return tc.consolidation }
			}
			f.model.learnReply = ops(tc.op)
			if err := f.app.RunMaintenance(t.Context(), f.now); err != nil {
				t.Fatal(err)
			}
			list, err := f.app.Proposals(t.Context(), "pending", 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(list.Items) != 0 || len(f.lines(t)) != 0 {
				t.Fatalf("stored %+v and %+v", list.Items, f.lines(t))
			}
			if off := tc.consolidation == "off"; off == strings.Contains(f.model.learnIn, "<project_memory") {
				t.Fatalf("project_memory block with consolidation %q:\n%s", tc.consolidation, f.model.learnIn)
			}
		})
	}
}
