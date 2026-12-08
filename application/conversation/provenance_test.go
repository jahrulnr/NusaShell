package appconversation

import (
	"strings"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A lead's update steered into its sidekick's running turn is one line of the
// lead's words — the brief alone, its handoff as the record — and the model
// reads it framed as the update it is. It is never folded as an owner line.
func TestHandoffUpdateSteersTheLeadsLine(t *testing.T) {
	p := newProbeTurn(t, 1)
	app, _ := fixture(t, p.handler)
	done := startTurn(t, app, p, "c_side", "first brief")
	taken, _, err := app.SteerInput(t.Context(), "c_side", valueobject.UserInput{
		Text:    "stop at the API",
		Handoff: &valueobject.Handoff{Kind: enum.HandoffUpdate},
	})
	if err != nil || !taken {
		t.Fatalf("steer into the running turn = %v, %v", taken, err)
	}
	release(t, app, p, done, "c_side")
	rows := userRowsWithText(t, app, "c_side", "stop at the API")
	if len(rows) != 1 {
		t.Fatalf("the update has %d lines, want one", len(rows))
	}
	row := rows[0]
	if row.Content() != "stop at the API" || row.Handoff().Kind != enum.HandoffUpdate ||
		row.UserType() != enum.LLMUserTypeRelay || row.Editable() {
		t.Fatalf("the update reads as %q %+v %s editable=%v; want the lead's brief with its record",
			row.Content(), row.Handoff(), row.UserType(), row.Editable())
	}
	// Steered: the line pairs with its live bubble by its own id, and the
	// record says it arrived mid-turn.
	if row.InputID() != row.ID() {
		t.Fatalf("a steered line carries inputId %q, want its own id %q", row.InputID(), row.ID())
	}
	if !row.Steer() {
		t.Fatal("the steered line is not marked as a steer")
	}
	body := p.bodyAfter(1)
	if !strings.Contains(body, "The lead sent an update") || !strings.Contains(body, "lead_update") {
		t.Fatalf("the model read the update without its frame: %s", body)
	}
}

// A brief accepted into the queue is the next turn's prompt, not a steer: its
// line carries the handoff and no inputId, so no surface calls it steered.
func TestQueuedHandoffIsNotASteer(t *testing.T) {
	app, _ := fixture(t, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_next", "gw1", "m1", "first brief", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	hold := newWedgeJob()
	app.post("c_next", hold)
	select {
	case <-hold.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the holding job never started")
	}
	if _, err := app.Enqueue(ctx, "c_next", "", "", "two", nil, appjob.SendOptions{
		Origin:  valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
		Handoff: &valueobject.Handoff{Kind: enum.HandoffNext},
	}); err != nil {
		t.Fatal(err)
	}
	rows := userRowsWithText(t, app, "c_next", "two")
	if len(rows) != 1 {
		t.Fatalf("the queued brief has %d lines, want one", len(rows))
	}
	if rows[0].Handoff().Kind != enum.HandoffNext || rows[0].InputID() != "" || rows[0].Steer() {
		t.Fatalf("queued brief = %+v inputId %q steer %v; want its handoff, no inputId, no steer",
			rows[0].Handoff(), rows[0].InputID(), rows[0].Steer())
	}
	close(hold.release)
	waitIdle(t, app, "c_next")
}

// A chat message steered into a running turn keeps the sender's words as the
// line and the chat as its record; the model still reads the owner marker.
func TestChatSteerKeepsTheSendersWords(t *testing.T) {
	p := newProbeTurn(t, 1)
	app, _ := fixture(t, p.handler)
	done := startTurn(t, app, p, "c_chat", "owner question")
	chat := valueobject.NewChatSource("whatsapp", "", true, "", 0)
	taken, _, err := app.SteerInput(t.Context(), "c_chat", valueobject.UserInput{Text: "deploy it", Chat: &chat})
	if err != nil || !taken {
		t.Fatalf("steer into the running turn = %v, %v", taken, err)
	}
	release(t, app, p, done, "c_chat")
	rows := userRowsWithText(t, app, "c_chat", "deploy it")
	if len(rows) != 1 {
		t.Fatalf("the chat steer has %d lines, want one", len(rows))
	}
	if c := rows[0].Chat(); rows[0].Content() != "deploy it" || c.Channel != "whatsapp" || !c.Owner {
		t.Fatalf("the line = %q chat %+v; want the words with the chat record", rows[0].Content(), c)
	}
	if body := p.bodyAfter(1); !strings.Contains(body, valueobject.OwnerMarker) {
		t.Fatalf("the model read the steer without the owner marker: %s", body)
	}
}
