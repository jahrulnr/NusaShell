package appconversation

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The queued arrival keeps its own sequence: steers accepted between queued
// inputs must not inflate the count a parked wait reports for them, while
// LastArrival still counts everything the room accepted.
func TestQueuedArrivalSequenceSkipsSteers(t *testing.T) {
	app, _ := fixture(t, okHandler)
	app.noteArrival("room", valueobject.UserInput{Text: "relay one", InputID: "q1"}, "queued")
	app.noteArrival("room", valueobject.UserInput{Text: "steer one", InputID: "s1"}, "steer")
	app.noteArrival("room", valueobject.UserInput{Text: "steer two", InputID: "s2"}, "steer")
	app.noteArrival("room", valueobject.UserInput{Text: "relay two", InputID: "q2"}, "queued")

	queued := app.LastQueuedArrival("room")
	if queued.Seq != 2 || queued.Via != "queued" || queued.InputID != "q2" || queued.Preview != "relay two" {
		t.Fatalf("queued arrival = %+v, want the second relay at queued seq 2", queued)
	}
	if got := app.LastArrival("room"); got.Seq != 4 || got.Via != "queued" {
		t.Fatalf("last arrival = %+v, want room seq 4", got)
	}
}
