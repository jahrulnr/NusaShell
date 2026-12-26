package job

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func recordedFollow(t *testing.T, steers *SteeringInput, in valueobject.UserInput) {
	t.Helper()
	rec, err := entity.NewUserMessage(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := steers.SubmitBefore(in, 0, &rec); err != nil {
		t.Fatal(err)
	}
}

func TestAgentFollowUpEventAndRelayShareOnePrompt(t *testing.T) {
	stub := &followStub{}
	d := honestDeps(t, stub)
	steers := NewSteeringInput()
	steers.bindGate(func(valueobject.UserInput) bool { return true })
	ev := valueobject.NewSystemEvent("k", "disk", enum.EventRoutine, "Disk")
	relay := valueobject.NewRelay("c_pa", "hawk", "Lead")
	recordedFollow(t, steers, valueobject.UserInput{Text: "disk event", Event: &ev, Origin: enum.TurnOriginEvent})
	recordedFollow(t, steers, valueobject.UserInput{Text: "please review", Relay: &relay, Origin: enum.TurnOriginConversation})
	conv, input := agentRoom(t, d, "room-follow-event", "go")
	followRun(t, d, conv, input, steers)
	runs := stub.promptRuns()
	if len(runs) != 2 || len(runs[1]) != 2 {
		t.Fatalf("follow-up inputs = %+v, want one prompt with both records", runs)
	}
	if runs[1][0].Event().Source != "disk" || runs[1][1].Relay().ID != "c_pa" {
		t.Fatalf("records = %s / %s", runs[1][0].Content(), runs[1][1].Content())
	}
}

func TestAgentFollowUpTwoHandoffUpdates(t *testing.T) {
	stub := &followStub{}
	d := honestDeps(t, stub)
	steers := NewSteeringInput()
	steers.bindGate(func(valueobject.UserInput) bool { return true })
	first := valueobject.NewHandoff(enum.HandoffUpdate, "c_lead", "dragonfly", "Lead")
	second := valueobject.NewHandoff(enum.HandoffUpdate, "c_lead", "dragonfly", "Lead")
	recordedFollow(t, steers, valueobject.UserInput{Text: "update one", Handoff: &first, Origin: enum.TurnOriginConversation})
	recordedFollow(t, steers, valueobject.UserInput{Text: "update two", Handoff: &second, Origin: enum.TurnOriginConversation})
	conv, input := agentRoom(t, d, "room-follow-handoff", "go")
	followRun(t, d, conv, input, steers)
	runs := stub.promptRuns()
	if len(runs) != 2 || len(runs[1]) != 2 || runs[1][0].Content() != "update one" || runs[1][1].Content() != "update two" {
		t.Fatalf("handoff follow-up = %+v", runs)
	}
}

func TestAgentFollowUpRelayThenOwnerIsTwoPrompts(t *testing.T) {
	stub := &followStub{}
	d := honestDeps(t, stub)
	steers := NewSteeringInput()
	steers.bindGate(func(valueobject.UserInput) bool { return true })
	relay := valueobject.NewRelay("c_pa", "hawk", "Lead")
	recordedFollow(t, steers, valueobject.UserInput{Text: "from the thread", Relay: &relay, Origin: enum.TurnOriginConversation})
	if _, err := steers.SubmitBefore(valueobject.UserInput{Text: "owner words", Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
		t.Fatal(err)
	}
	conv, input := agentRoom(t, d, "room-follow-mix", "go")
	followRun(t, d, conv, input, steers)
	runs := stub.promptRuns()
	if len(runs) != 3 {
		t.Fatalf("prompts = %d, want the turn, the relay, then the owner", len(runs))
	}
	if runs[1][0].Content() != "from the thread" || runs[2][0].Content() != "owner words" {
		t.Fatalf("prompt order = %q then %q", runs[1][0].Content(), runs[2][0].Content())
	}
}

func TestAgentFollowUpOwnerTextsJoinWithShiftedReferences(t *testing.T) {
	stub := &followStub{}
	d := honestDeps(t, stub)
	steers := NewSteeringInput()
	steers.bindGate(func(valueobject.UserInput) bool { return true })
	ref, err := valueobject.NewReference("file", "/work/a.go", "@a.go", "", 0, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := steers.SubmitBefore(valueobject.UserInput{Text: "first", Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := steers.SubmitBefore(valueobject.UserInput{Text: "@a.go later", References: []valueobject.Reference{ref}, Origin: enum.TurnOriginWeb}, 0, nil); err != nil {
		t.Fatal(err)
	}
	conv, input := agentRoom(t, d, "room-follow-owner", "go")
	followRun(t, d, conv, input, steers)
	runs := stub.promptRuns()
	if len(runs) != 2 || len(runs[1]) != 1 {
		t.Fatalf("owner follow-up = %+v, want one joined line", runs)
	}
	joined := runs[1][0]
	if joined.Content() != "first\n\n@a.go later" {
		t.Fatalf("joined = %q", joined.Content())
	}
	refs := joined.References()
	if len(refs) != 1 || refs[0].Start() != len("first\n\n") {
		t.Fatalf("shifted reference = %+v", refs)
	}
}
