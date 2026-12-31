package appcontrol

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// #551 regression coverage, fake-mailbox half: sides.boxes.mailbox stands
// in for the lead's running turn, and SubmitBefore into it is the steer
// the broker accepted before the blocking call began. The wait attributes
// that input to the turn's own cursor, so it releases as new_input —
// the bug this covers snapshotted the room-level arrival only when the
// wait started, leaving pre-wait input reading as already-old. The
// real-broker half lives in
// application/conversation/steer_prewait_551_test.go.

// prewaitSteerInto stands in for the broker's deliverSteer: the input is
// buffered into the lead turn's mailbox — which records its own arrival —
// and the room keeps its latest-arrival echo, exactly as the real path
// writes both.
func prewaitSteerInto(t *testing.T, sides roomSidekicks, in valueobject.UserInput) {
	t.Helper()
	if _, err := sides.boxes.mailbox("c_self").SubmitBefore(in, 0, nil); err != nil {
		t.Fatalf("the steer into the lead's turn mailbox: %v", err)
	}
	sides.arriveInput("c_self", in, "steer")
}

// prewaitSteer is the input a steer into the lead's running turn accepts
// before the blocking call starts.
func prewaitSteer(inputID, text string) valueobject.UserInput {
	return valueobject.UserInput{Text: text, InputID: inputID}
}

func prewaitHandoff(role enum.RoomRole, msg string) HandoffInput {
	in := HandoffInput{Message: msg}
	if role.TakesCheckpoint() {
		in.Checkpoint = "plan"
	}
	return in
}

// A steer the lead's turn accepted before sidekick_wait/critic_wait (or
// the handoff call itself) begins must still release that wait as
// new_input — the same release a steer arriving mid-wait gets.
func TestPreWaitSteerReleasesAwaitHandoff(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			prewaitSteerInto(t, sides, prewaitSteer("req-pre-"+role.String(), "steer accepted before the wait"))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			out, err := app.AwaitHandoff(ctx, "c_self", role, false)
			if err != nil {
				t.Fatalf("the %s wait never released on the pre-wait steer: %v", role, err)
			}
			if out["released"] != "new_input" || out["status"] != "running" {
				t.Fatalf("out = %v, want released new_input while the %s still works", out, role)
			}
			input, ok := out["input"].(map[string]any)
			if !ok || input["via"] != "steer" || input["inputId"] != "req-pre-"+role.String() ||
				input["preview"] != "steer accepted before the wait" {
				t.Fatalf("input = %v, want the pre-wait steer named", out["input"])
			}
		})
	}
}

// The same contract on the handoff call itself: the blocking call is
// HandOff, and a steer already accepted into the lead's turn must release
// the wait it parks in — for a fresh side room (opened) just as for an
// existing one.
func TestPreWaitSteerReleasesHandOff(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupSidesFusion(t, &fakeSteers{})
			// The side's first turn never finishes inside the test, so the
			// handoff's own wait stays parked on a busy side.
			gate := make(chan struct{})
			turns.mu.Lock()
			turns.gate = gate
			turns.mu.Unlock()
			t.Cleanup(func() { close(gate) })
			prewaitSteerInto(t, sides, prewaitSteer("req-pre-"+role.String(), "steer accepted before the handoff"))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			out, err := app.HandOff(ctx, "c_self", role, prewaitHandoff(role, "brief for the "+role.String()), false)
			if err != nil {
				t.Fatalf("the %s handoff never released on the pre-wait steer: %v", role, err)
			}
			if out["released"] != "new_input" || out["status"] != "running" {
				t.Fatalf("out = %v, want released new_input while the %s still works", out, role)
			}
		})
	}
}

// One accepted input releases one wait: the wait after the release must
// not report the same steer again, and a later accepted steer must release
// the next wait. Atomic consumption is what keeps repeated waits from
// re-reporting it.
func TestPreWaitSteerReleasesOnlyOncePerInput(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			prewaitSteerInto(t, sides, prewaitSteer("req-one-"+role.String(), "first steer"))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			out, err := app.AwaitHandoff(ctx, "c_self", role, false)
			if err != nil {
				t.Fatalf("the first %s wait never released on the pre-wait steer: %v", role, err)
			}
			if out["released"] != "new_input" {
				t.Fatalf("first wait = %v, want released new_input", out)
			}
			// The same input must not release the next wait: the side is
			// still busy and nothing newer arrived, so this one parks.
			short, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
			defer stop()
			if _, err := app.AwaitHandoff(short, "c_self", role, false); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("the second %s wait released on the same input again: %v", role, err)
			}
			prewaitSteerInto(t, sides, prewaitSteer("req-two-"+role.String(), "second steer"))
			out, err = app.AwaitHandoff(ctx, "c_self", role, false)
			if err != nil {
				t.Fatalf("the %s wait never released on the later steer: %v", role, err)
			}
			input, ok := out["input"].(map[string]any)
			if !ok || input["inputId"] != "req-two-"+role.String() || input["preview"] != "second steer" {
				t.Fatalf("input = %v, want the later steer named", out["input"])
			}
		})
	}
}

// Every wait parked when one steer lands releases on it — each captured
// its own cursor before the input arrived — while a wait that starts
// after the release begins past the acknowledged cursor and parks.
func TestPreWaitSteerReleasesEveryWaitParkedOnIt(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			// The turn mailbox must exist before the waits capture their
			// cursor — an absent one would read as "no steerable turn" and
			// keep the legacy room-level path.
			sides.boxes.mailbox("c_self")

			var wg sync.WaitGroup
			outs := make([]map[string]any, 2)
			errs := make([]error, 2)
			for i := range outs {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					outs[i], errs[i] = app.AwaitHandoff(ctx, "c_self", role, false)
				}(i)
			}
			// Both waits are parked — their cursors captured — before the
			// steer is accepted into the lead's turn.
			time.Sleep(300 * time.Millisecond)
			prewaitSteerInto(t, sides, prewaitSteer("req-shared-"+role.String(), "one steer, two waits"))
			wg.Wait()
			for i := range outs {
				if errs[i] != nil {
					t.Fatalf("wait %d never released on the shared steer: %v", i, errs[i])
				}
				if outs[i]["released"] != "new_input" {
					t.Fatalf("wait %d = %v, want released new_input", i, outs[i])
				}
			}
			short, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
			defer stop()
			if _, err := app.AwaitHandoff(short, "c_self", role, false); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("a wait started after the release repeated the same input: %v", err)
			}
		})
	}
}

// A report that fails leaves the accepted steer unacknowledged: the next
// wait finds it still unreported and releases on it.
func TestPreWaitSteerSurvivesAFailedReport(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, rooms, turns, sides, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			prewaitSteerInto(t, sides, prewaitSteer("req-retry-"+role.String(), "steer the report failed on"))
			rooms.mu.Lock()
			rooms.histErr = map[string]error{first.conv: errors.New("history unavailable")}
			rooms.mu.Unlock()
			t.Cleanup(func() {
				rooms.mu.Lock()
				delete(rooms.histErr, first.conv)
				rooms.mu.Unlock()
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if _, err := app.AwaitHandoff(ctx, "c_self", role, false); err == nil {
				t.Fatal("the wait reported success while the side's history was unreadable")
			}
			rooms.mu.Lock()
			delete(rooms.histErr, first.conv)
			rooms.mu.Unlock()
			out, err := app.AwaitHandoff(ctx, "c_self", role, false)
			if err != nil {
				t.Fatalf("the retry never released on the unacknowledged steer: %v", err)
			}
			input, ok := out["input"].(map[string]any)
			if !ok || input["inputId"] != "req-retry-"+role.String() {
				t.Fatalf("input = %v, want the same steer named again", out["input"])
			}
		})
	}
}

// A steer recalled after a later one landed must not hide the earlier
// still-valid steer: the wait releases on the newest arrival that can
// still be delivered, never on the recalled one's preview.
func TestPreWaitSteerRecalledLatestReleasesEarlierValid(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			box := sides.boxes.mailbox("c_self")
			if _, err := box.SubmitBefore(prewaitSteer("req-keep-"+role.String(), "first steer"), 0, nil); err != nil {
				t.Fatal(err)
			}
			drop, err := box.SubmitBefore(prewaitSteer("req-drop-"+role.String(), "recalled steer"), 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			sides.arriveInput("c_self", prewaitSteer("req-keep-"+role.String(), "first steer"), "steer")
			sides.arriveInput("c_self", prewaitSteer("req-drop-"+role.String(), "recalled steer"), "steer")
			if !box.Recall(drop) {
				t.Fatal("the second steer could not be recalled")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			out, err := app.AwaitHandoff(ctx, "c_self", role, false)
			if err != nil {
				t.Fatalf("the %s wait never released on the earlier valid steer: %v", role, err)
			}
			input, ok := out["input"].(map[string]any)
			if !ok || input["inputId"] != "req-keep-"+role.String() || input["preview"] != "first steer" {
				t.Fatalf("input = %v, want the still-valid first steer, not the recalled one", out["input"])
			}
		})
	}
}

// When every steer the turn accepted was recalled the wait has nothing
// left to release on and stays parked.
func TestPreWaitSteerAllRecalledStaysBlocked(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			box := sides.boxes.mailbox("c_self")
			r1, err := box.SubmitBefore(prewaitSteer("req-gone-1-"+role.String(), "first steer"), 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			r2, err := box.SubmitBefore(prewaitSteer("req-gone-2-"+role.String(), "second steer"), 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			sides.arriveInput("c_self", prewaitSteer("req-gone-1-"+role.String(), "first steer"), "steer")
			sides.arriveInput("c_self", prewaitSteer("req-gone-2-"+role.String(), "second steer"), "steer")
			if !box.Recall(r1) || !box.Recall(r2) {
				t.Fatal("a steer could not be recalled")
			}
			short, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
			defer stop()
			if _, err := app.AwaitHandoff(short, "c_self", role, false); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("the %s wait released on recalled steers: %v", role, err)
			}
		})
	}
}

// A queued relay followed by a steer into another turn must not hide the
// relay: the queue keeps its own arrival record, so the wait still
// releases naming the queued input — the steer echo is not the room's
// latest queued arrival.
func TestPreWaitQueuedRelaySurvivesSteerIntoAnotherTurn(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			// This room's running turn mailbox exists but stays empty: the
			// steer below belongs to a different turn's mailbox.
			sides.boxes.mailbox("c_self")
			other := appjob.NewSteeringInput()

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			type result struct {
				out map[string]any
				err error
			}
			done := make(chan result, 1)
			go func() {
				out, err := app.AwaitHandoff(ctx, "c_self", role, false)
				done <- result{out, err}
			}()
			// Both waits are parked before the relay and the foreign
			// steer land, so the poll sees them together.
			time.Sleep(300 * time.Millisecond)
			sides.arriveInput("c_self", valueobject.UserInput{Text: "relay for the lead", InputID: "req-relay"}, "queued")
			if _, err := other.SubmitBefore(prewaitSteer("req-other-turn", "steer for another turn"), 0, nil); err != nil {
				t.Fatal(err)
			}
			sides.arriveInput("c_self", prewaitSteer("req-other-turn", "steer for another turn"), "steer")
			res := <-done
			if res.err != nil {
				t.Fatalf("the %s wait never released on the queued relay: %v", role, res.err)
			}
			input, ok := res.out["input"].(map[string]any)
			if !ok || input["via"] != "queued" || input["preview"] != "relay for the lead" {
				t.Fatalf("input = %v, want the queued relay named, not the foreign steer", res.out["input"])
			}
		})
	}
}

// A wait cancelled as its release commits must not consume the steer:
// the input stays unacknowledged and the next wait still finds it.
func TestPreWaitSteerSurvivesCancelledWait(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			prewaitSteerInto(t, sides, prewaitSteer("req-cancel-"+role.String(), "steer a cancelled wait saw"))
			dead, deadCancel := context.WithCancel(context.Background())
			deadCancel()
			if _, err := app.AwaitHandoff(dead, "c_self", role, false); !errors.Is(err, context.Canceled) {
				t.Fatalf("the cancelled %s wait = %v, want context.Canceled", role, err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			out, err := app.AwaitHandoff(ctx, "c_self", role, false)
			if err != nil {
				t.Fatalf("the retry never released on the unacknowledged steer: %v", err)
			}
			input, ok := out["input"].(map[string]any)
			if !ok || input["inputId"] != "req-cancel-"+role.String() {
				t.Fatalf("input = %v, want the same steer named again", out["input"])
			}
		})
	}
}

// The queue keeps its own arrival sequence: steer echoes accepted between
// queued inputs must not inflate the count a wait reports for them. One
// queued relay behind steer echoes counts one; two queued relays around an
// echo count two — the room sequence would say five.
func TestQueuedArrivalCountSkipsSteerEchoes(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String()+"/one relay", func(t *testing.T) {
			prewaitQueuedCount(t, role, []string{"queued"}, 1)
		})
		t.Run(role.String()+"/two relays", func(t *testing.T) {
			prewaitQueuedCount(t, role, []string{"queued", "steer", "queued", "steer"}, 2)
		})
	}
}

// prewaitQueuedCount parks a wait on a busy side, lands the given room
// arrivals while it waits, and checks the released input's count.
func prewaitQueuedCount(t *testing.T, role enum.RoomRole, vias []string, wantCount uint64) {
	t.Helper()
	app, _, turns, sides, _ := setupSidesFusion(t, &fakeSteers{})
	if _, err := sideHandoff(app, role, "one"); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	turns.setBusy(first.conv)
	// The lead's turn mailbox exists but takes no steer: the room-level
	// steer echoes below are all the mailbox path must ignore.
	sides.boxes.mailbox("c_self")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type result struct {
		out map[string]any
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := app.AwaitHandoff(ctx, "c_self", role, false)
		done <- result{out, err}
	}()
	time.Sleep(300 * time.Millisecond)
	texts := []string{"relay one", "steer echo", "relay two", "steer echo two"}
	for i, via := range vias {
		sides.arriveInput("c_self", valueobject.UserInput{Text: texts[i], InputID: "req-" + texts[i]}, via)
	}
	res := <-done
	if res.err != nil {
		t.Fatalf("the %s wait never released on the queued relay: %v", role, res.err)
	}
	input, ok := res.out["input"].(map[string]any)
	if !ok || input["via"] != "queued" {
		t.Fatalf("input = %v, want the queued relay named", res.out["input"])
	}
	if got := input["count"]; got != wantCount {
		t.Fatalf("count = %v, want %d — steer echoes must not inflate the queued count", got, wantCount)
	}
}

// waitFalseHandoff is a nonblocking handoff: the call returns once the
// brief lands, or on a steer into the lead's turn.
func waitFalseHandoff(app *App, role enum.RoomRole, msg string) (map[string]any, error) {
	in := prewaitHandoff(role, msg)
	wait := false
	in.Wait = &wait
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return app.HandOff(ctx, "c_self", role, in, false)
}

// openIdleSide runs the role's first handoff and leaves its room idle, so
// the next handoff dispatches through the queue. stalled decides whether
// the queue's accepted brief starts a turn (landing) or vanishes into a
// room that never answers. dispatched snapshots the briefs the queue took.
func openIdleSide(t *testing.T, role enum.RoomRole, stalled bool) (*App, *fakeRooms, *fakeTurns, roomSidekicks, func() []string) {
	t.Helper()
	var dispatched []string
	var mu sync.Mutex
	var turnsRef *fakeTurns
	q := &fakeQueue{onIdle: func(convID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions) {
		mu.Lock()
		dispatched = append(dispatched, text)
		mu.Unlock()
		if !stalled && turnsRef != nil {
			_, _, _ = turnsRef.Run(context.Background(), convID, "", "", text, attachments, opts, nil)
		}
	}}
	app, rooms, turns, sides, _ := setupSidesFusionQueue(t, q, &fakeSteers{})
	turnsRef = turns
	out, err := waitFalseHandoff(app, role, "first brief for the "+role.String())
	if err != nil {
		t.Fatalf("the first %s handoff: %v", role, err)
	}
	if out["released"] == "new_input" {
		t.Fatalf("the first %s handoff released on input nobody sent: %v", role, out)
	}
	first := <-turns.runs
	// The first turn ends so the side is idle for the next handoff.
	deadline := time.Now().Add(2 * time.Second)
	for turns.Busy(first.conv) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	snapshot := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), dispatched...)
	}
	return app, rooms, turns, sides, snapshot
}

// wantDispatched polls the queue's accepted briefs until want arrives —
// the worker starts an idle-position message on its own goroutine, so the
// accept is recorded a moment after the call returns.
func wantDispatched(t *testing.T, dispatched func() []string, want ...string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := dispatched()
		if len(got) >= len(want) {
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("dispatched = %v, want %v", got, want)
				}
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("dispatched = %v, want %v", got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A steer the lead's turn accepted before a wait:false handoff releases
// the landing wait at once — the brief still dispatched once, and the
// release keeps the delivery and runtime facts.
func TestPreWaitSteerReleasesNonblockingHandoff(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			stalled := true
			app, _, _, sides, dispatched := openIdleSide(t, role, stalled)
			prewaitSteerInto(t, sides, prewaitSteer("req-nb-"+role.String(), "steer before the handoff"))
			start := time.Now()
			out, err := waitFalseHandoff(app, role, "second brief for the "+role.String())
			if err != nil {
				t.Fatalf("the %s handoff never released on the pre-wait steer: %v", role, err)
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Fatalf("the release took %v, want well under the 5s landing bound", elapsed)
			}
			if out["released"] != "new_input" || out["status"] != "running" {
				t.Fatalf("out = %v, want released new_input", out)
			}
			if out["delivery"] != "continued" || out["runtime"] != wantSideRuntime(role) {
				t.Fatalf("out lost the dispatch facts: delivery=%v runtime=%v", out["delivery"], out["runtime"])
			}
			input, ok := out["input"].(map[string]any)
			if !ok || input["via"] != "steer" || input["inputId"] != "req-nb-"+role.String() {
				t.Fatalf("input = %v, want the pre-wait steer named", out["input"])
			}
			wantDispatched(t, dispatched, "second brief for the "+role.String())
		})
	}
}

// A steer accepted while a wait:false handoff sits on a landing that never
// completes still releases the call — the stalled landing is the point:
// without the steer check the call would sit out the whole bound.
func TestSteerDuringStalledLandingReleasesNonblockingHandoff(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			stalled := true
			app, _, _, sides, dispatched := openIdleSide(t, role, stalled)
			sides.boxes.mailbox("c_self")

			type result struct {
				out map[string]any
				err error
			}
			done := make(chan result, 1)
			go func() {
				out, err := waitFalseHandoff(app, role, "second brief for the "+role.String())
				done <- result{out, err}
			}()
			// The landing is stalled: nothing marks the side busy, its
			// queue stays empty, and its room never grows — the steer is
			// the only thing that can end the wait.
			time.Sleep(300 * time.Millisecond)
			prewaitSteerInto(t, sides, prewaitSteer("req-land-"+role.String(), "steer mid-landing"))
			start := time.Now()
			res := <-done
			if res.err != nil {
				t.Fatalf("the %s handoff never released on the mid-landing steer: %v", role, res.err)
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Fatalf("the release took %v against a landing that never completes, want under 5s", elapsed)
			}
			if res.out["released"] != "new_input" {
				t.Fatalf("out = %v, want released new_input", res.out)
			}
			input, ok := res.out["input"].(map[string]any)
			if !ok || input["via"] != "steer" || input["preview"] != "steer mid-landing" {
				t.Fatalf("input = %v, want the mid-landing steer named", res.out["input"])
			}
			wantDispatched(t, dispatched, "second brief for the "+role.String())
		})
	}
}

// With no steer the nonblocking handoff keeps its landing contract: the
// brief's turn starting ends the wait with the usual running answer.
func TestNonblockingHandoffWithoutSteerLandsNormally(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, _, _, dispatched := openIdleSide(t, role, false)
			out, err := waitFalseHandoff(app, role, "second brief for the "+role.String())
			if err != nil {
				t.Fatalf("the %s handoff: %v", role, err)
			}
			if out["released"] == "new_input" {
				t.Fatalf("out = %v, want the normal landing answer with no steer", out)
			}
			if out["status"] != "running" || out["delivery"] != "continued" || out["runtime"] != wantSideRuntime(role) {
				t.Fatalf("out = %v, want the usual running handoff answer", out)
			}
			wantDispatched(t, dispatched, "second brief for the "+role.String())
		})
	}
}
