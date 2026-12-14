package job

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// A steer writes an ordinary user message, and that message names the request
// that submitted it: after a reload, the history line and the journal's live
// steering bubble are the same submission. An ordinary send keeps no such
// name.
func TestSteerMessageCarriesInputID(t *testing.T) {
	base := repoconversation.NewConversationRepository(t.TempDir())
	conv, d := seedSteerRoom(t, base)
	steers := NewSteeringInput()
	steers.Submit(valueobject.UserInput{Text: "steer me", InputID: "req-42"})

	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, doneSvc{}, nil, steers, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}

	loaded, err := base.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	var steer, sent bool
	for _, m := range loaded.Messages() {
		switch m.Content() {
		case "steer me":
			steer = true
			if m.InputID() != "req-42" {
				t.Fatalf("steer message inputId = %q, want req-42", m.InputID())
			}
		case "hi":
			sent = true
			if m.InputID() != "" {
				t.Fatalf("sent message carries inputId %q", m.InputID())
			}
		}
	}
	if !steer || !sent {
		t.Fatalf("history lacks the sent or the steered line: %+v", loaded.Messages())
	}
}

// The fold announces the line it just persisted: the steer event's record id
// is that line's message id — the transcript join key — and its input id is
// the request id the input was submitted under.
func TestSteerFoldEventNamesLineAndSubmission(t *testing.T) {
	base := repoconversation.NewConversationRepository(t.TempDir())
	conv, d := seedSteerRoom(t, base)
	steers := NewSteeringInput()
	steers.Submit(valueobject.UserInput{Text: "steer me", InputID: "req-42"})
	var folds []event.TurnEvent
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventSteer {
			folds = append(folds, ev)
		}
	}

	if err := d.runTurn(t.Context(), "room", conv, EnvironmentBundle{}, nil, entity.Model{}, doneSvc{}, onEvent, steers, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}

	lineID := ""
	for _, m := range conv.Messages() {
		if m.Content() == "steer me" && m.Steer() {
			lineID = m.ID()
		}
	}
	if lineID == "" {
		t.Fatal("the fold wrote no steer line")
	}
	if len(folds) != 1 {
		t.Fatalf("steer events = %d, want 1", len(folds))
	}
	if got := folds[0].SteerRecordID(); got != lineID {
		t.Fatalf("SteerRecordID = %q, want the persisted line %q", got, lineID)
	}
	if got := folds[0].SteerInputID(); got != "req-42" {
		t.Fatalf("SteerInputID = %q, want req-42", got)
	}
}
