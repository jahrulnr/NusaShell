package appconversation

import (
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A room counts each input it accepted — a steer its turn took, a message its
// queue took — so a lead parked on its sidekick can tell input that arrived
// after it parked. A refused steer is not an arrival.
func TestArrivalsCountAcceptedInput(t *testing.T) {
	p := newProbeTurn(t, 1)
	app, _ := fixture(t, p.handler)
	if taken, _, _ := app.SteerInput(t.Context(), "c_in", valueobject.UserInput{Text: "nobody runs"}); taken {
		t.Fatal("a steer with no running turn was taken")
	}
	if n := app.Arrivals("c_in"); n != 0 {
		t.Fatalf("arrivals before any input = %d", n)
	}
	done := startTurn(t, app, p, "c_in", "first")
	if taken, _, err := app.SteerInput(t.Context(), "c_in", valueobject.UserInput{Text: "also this"}); err != nil || !taken {
		t.Fatalf("steer = %v, %v", taken, err)
	}
	if n := app.Arrivals("c_in"); n != 1 {
		t.Fatalf("arrivals after a steer = %d, want 1", n)
	}
	if _, err := app.Enqueue(t.Context(), "c_in", "", "", "after it", nil, appjob.SendOptions{
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
	}); err != nil {
		t.Fatal(err)
	}
	if n := app.Arrivals("c_in"); n != 2 {
		t.Fatalf("arrivals after a queued message = %d, want 2", n)
	}
	release(t, app, p, done, "c_in")
	waitIdle(t, app, "c_in")
	if err := app.Delete(t.Context(), "c_in"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for app.Arrivals("c_in") != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := app.Arrivals("c_in"); n != 0 {
		t.Fatalf("a deleted room kept %d arrivals", n)
	}
}
