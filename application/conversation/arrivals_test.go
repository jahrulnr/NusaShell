package appconversation

import (
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// An exact transport turn reaches the bound mailbox branch rather than the
// worker's generic one. Its arrival is the same shape, and a recorded steer
// with no submitting id is recognized by the acceptance line's id.
func TestExactTurnSteerRecordsArrival(t *testing.T) {
	p := newProbeTurn(t, 1)
	app, _ := fixture(t, p.handler)
	box := appjob.NewSteeringInput()
	done := make(chan error, 1)
	go func() {
		_, err := app.Send(t.Context(), "c_exact", "gw1", "m1", "first", nil, appjob.SendOptions{
			Steering: box,
			LiveTurn: "turn-live",
		}, nil)
		done <- err
	}()
	select {
	case <-p.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the exact turn never reached the provider")
	}

	relay := valueobject.NewRelay("c_sender", "", "sender room")
	receipt, ok := app.AcceptSteer(t.Context(), "c_exact", "turn-live", valueobject.UserInput{
		Text: "exact relay", Relay: &relay,
	})
	if !ok || receipt == nil {
		t.Fatalf("exact steer receipt=%v ok=%v", receipt, ok)
	}
	got := app.LastArrival("c_exact")
	if got.Seq != 1 || got.Via != "steer" || got.Source != "thread" || got.Preview != "exact relay" || got.InputID == "" {
		t.Fatalf("exact-turn arrival = %+v", got)
	}
	conv, err := app.deps.Convs.Load(t.Context(), "c_exact")
	if err != nil {
		t.Fatal(err)
	}
	acceptedID := ""
	for _, m := range conv.Messages() {
		if m.Content() == "exact relay" {
			acceptedID = m.ID()
		}
	}
	if acceptedID == "" || got.InputID != acceptedID {
		t.Fatalf("exact steer inputId = %q, accepted line id = %q", got.InputID, acceptedID)
	}
	release(t, app, p, done, "c_exact")
}

// A room remembers the newest input it accepted — a steer its turn took, a
// message its queue took — with enough provenance for a lead parked on its
// sidekick to recognize what released the wait. A refused steer is not an
// arrival, and Seq counts every accepted input.
func TestArrivalsCountAcceptedInput(t *testing.T) {
	p := newProbeTurn(t, 1)
	app, _ := fixture(t, p.handler)
	if taken, _, _ := app.SteerInput(t.Context(), "c_in", valueobject.UserInput{Text: "nobody runs"}); taken {
		t.Fatal("a steer with no running turn was taken")
	}
	if got := app.LastArrival("c_in"); got.Seq != 0 || got.Source != "" || got.Via != "" {
		t.Fatalf("arrival before any input = %+v, want zero", got)
	}
	done := startTurn(t, app, p, "c_in", "first")

	relay := valueobject.NewRelay("c_sender", "", "sender room")
	if taken, _, err := app.SteerInput(t.Context(), "c_in", valueobject.UserInput{
		Text: "also this", InputID: "req-steer", Relay: &relay,
	}); err != nil || !taken {
		t.Fatalf("steer = %v, %v", taken, err)
	}
	got := app.LastArrival("c_in")
	if got.Seq != 1 || got.Via != "steer" || got.InputID != "req-steer" || got.Source != "thread" || got.Preview != "also this" {
		t.Fatalf("arrival after a steer = %+v", got)
	}

	if _, err := app.Enqueue(t.Context(), "c_in", "", "", "after it", nil, appjob.SendOptions{
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
		Relay:  &relay,
	}); err != nil {
		t.Fatal(err)
	}
	got = app.LastArrival("c_in")
	if got.Seq != 2 || got.Via != "queued" || got.Source != "thread" || got.Preview != "after it" || got.InputID == "" {
		t.Fatalf("arrival after a queued relay = %+v", got)
	}
	conv, err := app.deps.Convs.Load(t.Context(), "c_in")
	if err != nil {
		t.Fatal(err)
	}
	acceptedID := ""
	for _, m := range conv.Messages() {
		if m.Content() == "after it" {
			acceptedID = m.ID()
		}
	}
	if acceptedID == "" || got.InputID != acceptedID {
		t.Fatalf("queued relay inputId = %q, accepted line id = %q", got.InputID, acceptedID)
	}

	if _, err := app.Enqueue(t.Context(), "c_in", "", "", "plain owner follow-up", nil, appjob.SendOptions{
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
	}); err != nil {
		t.Fatal(err)
	}
	got = app.LastArrival("c_in")
	if got.Seq != 3 || got.Via != "queued" || got.Source != "owner" || got.Preview != "plain owner follow-up" || got.InputID == "" {
		t.Fatalf("arrival after a queued plain send = %+v", got)
	}

	release(t, app, p, done, "c_in")
	waitIdle(t, app, "c_in")
	if err := app.Delete(t.Context(), "c_in"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for app.LastArrival("c_in").Seq != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := app.LastArrival("c_in"); got.Seq != 0 {
		t.Fatalf("a deleted room kept arrival %+v", got)
	}
}
