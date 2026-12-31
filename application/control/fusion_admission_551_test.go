package appcontrol

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// #551 admission reproduction, tests only — no production change. The
// first handoff of a role opens the side room through openSide →
// awaitAdmission, which waits on its own 5s bound for the side's first
// turn to go busy and never consults the lead turn's steering mailbox.
// A steer the lead already accepted — or accepts while admission is
// parked — must release the call as new_input within five seconds, and
// the call must never claim an unadmitted side is ready. These tests
// pin that contract; today they fail with the admission bound's 504.

// stalledAdmissionTurns parks every Run on gate before the real turn
// starts, so awaitAdmission never sees the side room busy inside its
// bound — the deterministic stand-in for a first-room admission slower
// than five seconds. entered names each room whose turn was asked to
// start, so a test can steer after the call is parked in admission.
type stalledAdmissionTurns struct {
	*fakeTurns
	gate    chan struct{}
	entered chan string
	once    sync.Once
}

// release opens the gate exactly once; the test and its cleanup both call
// it, so whichever runs first wins.
func (s *stalledAdmissionTurns) release() { s.once.Do(func() { close(s.gate) }) }

func (s *stalledAdmissionTurns) Run(ctx context.Context, convID, providerID, modelID, content string, attachments []valueobject.Attachment, opts appjob.SendOptions, observe event.TurnEventHandler) (string, appconversation.SendResult, error) {
	select {
	case s.entered <- convID:
	default:
	}
	select {
	case <-s.gate:
	case <-ctx.Done():
		return "", appconversation.SendResult{}, ctx.Err()
	}
	return s.fakeTurns.Run(ctx, convID, providerID, modelID, content, attachments, opts, observe)
}

// admissionFusion is the pair-plus-critic fusion every stalled setup
// binds; name keeps two of them distinct for the fusion-change case.
func admissionFusion(t *testing.T, name string) *aggregate.Fusion {
	t.Helper()
	f, err := aggregate.NewFusion(name, "Pair", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	leadRuntime, _ := valueobject.NewHarnessBinding("prov", "m1")
	lead, _ := valueobject.NewFusionSide(leadRuntime, "", nil)
	sideRuntime, _ := valueobject.NewAgentBinding("codex", "gpt-x")
	side, _ := valueobject.NewFusionSide(sideRuntime, "", nil)
	if err := f.SetPair(lead, side); err != nil {
		t.Fatal(err)
	}
	criticRuntime, err := valueobject.NewHarnessBinding("prov", "m2")
	if err != nil {
		t.Fatal(err)
	}
	critic, err := valueobject.NewFusionSide(criticRuntime, "high", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.SetCritic(critic)
	return f
}

// twoFusions serves a pair of fusions so a test can move the lead to a
// newly selected one while an old opening is still pending.
type twoFusions struct {
	drepo.Fusion
	f1, f2 *aggregate.Fusion
}

func (t twoFusions) Get(_ context.Context, id string) (*aggregate.Fusion, error) {
	if t.f1 != nil && t.f1.ID() == id {
		return t.f1, nil
	}
	if t.f2 != nil && t.f2.ID() == id {
		return t.f2, nil
	}
	return nil, apperror.NewNotFoundError("fusion "+id, nil)
}

// setupAdmissionStall is setupSidesFusionQueue with the stalled turns:
// the same lead c_self, fusion, side bindings, and steer mailbox fakes,
// but every turn — the side room's first included — waits on the gate.
func setupAdmissionStall(t *testing.T, steers Steers) (*App, *fakeRooms, *stalledAdmissionTurns, roomSidekicks, *aggregate.Fusion) {
	t.Helper()
	rooms := &fakeRooms{
		msgs:  map[string][]entity.Message{},
		named: map[string]string{},
		infos: []drepo.ConversationInfo{
			{ID: "c_self", Label: "otter", Title: "Planner", ProviderID: "prov", ModelID: "m1"},
			{ID: "c_other", Label: "crow", Title: "Builder", AgentID: "claude", ProjectID: "p1"},
		},
	}
	rooms.add("c_other", enum.RoleUser, "build it")
	rooms.add("c_other", enum.RoleAssistant, "built")
	ft := &fakeTurns{runs: make(chan run, 4), busy: map[string]bool{}, rooms: rooms}
	turns := &stalledAdmissionTurns{fakeTurns: ft, gate: make(chan struct{}), entered: make(chan string, 8)}
	t.Cleanup(turns.release)
	queue := &fakeQueue{}
	// The worker contract setupSteer gives every queue: an idle room takes
	// the first accepted message at once. Without it a folded brief's
	// queueHandoff would sit at depth forever and never run.
	queue.onIdle = func(convID, text string, attachments []valueobject.Attachment, opts appjob.SendOptions) {
		_, _, _ = turns.Run(context.Background(), convID, "", "", text, attachments, opts, nil)
	}
	queue.canStart = func(convID string) bool { return !turns.Busy(convID) }
	app := New(context.Background(), rooms, turns, nil, queue, steers, nil, fakeProjects{}, nil, nil, nil, nil, nil, nil)
	app.UseThreadDefault(func() (ThreadDefault, error) {
		return ThreadDefault{Provider: "prov", Model: "m1"}, nil
	})
	f := admissionFusion(t, "fusion_pair")
	rooms.mu.Lock()
	rooms.infos[0].FusionID = f.ID()
	rooms.infos[0].ProjectID = "p1"
	rooms.mu.Unlock()
	sides := roomSidekicks{rooms: rooms, arrivals: &arrivalCount{n: map[string]valueobject.InputArrival{}, q: map[string]valueobject.InputArrival{}}, boxes: &steerBoxes{}}
	sides.busy = func(id string) bool { return turns.Busy(id) || app.queue.QueueDepth(id) > 0 }
	app.UseFusions(fakeFusions{f: f}, sides)
	return app, rooms, turns, sides, f
}

// admissionHandoffInput is the first handoff of a role with the wait flag
// the case names; a checkpoint-taking role gets plan.
func admissionHandoffInput(role enum.RoomRole, wait bool) HandoffInput {
	in := prewaitHandoff(role, "first brief for the "+role.String())
	in.Wait = &wait
	return in
}

// wantAdmissionRelease is the contract every stalled-first-admission case
// asserts: the call answers released new_input within five seconds, naming
// the accepted steer — never a ready claim for a side that never opened.
func wantAdmissionRelease(t *testing.T, role enum.RoomRole, wait bool, inputID, preview string, start time.Time, out map[string]any, err error) {
	t.Helper()
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("first %s handoff (wait=%v) returned %v after %v — want released:new_input within 5s", role, wait, err, elapsed)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("first %s handoff (wait=%v) took %v — over the 5s release bound", role, wait, elapsed)
	}
	if out["released"] != "new_input" || out["status"] != "running" {
		t.Fatalf("first %s handoff (wait=%v) = %v, want released new_input while running", role, wait, out)
	}
	input, ok := out["input"].(map[string]any)
	if !ok || input["via"] != "steer" || input["inputId"] != inputID || input["preview"] != preview {
		t.Fatalf("first %s handoff (wait=%v) input = %v, want the accepted steer named", role, wait, out["input"])
	}
}

// A steer the lead's turn accepted before its first handoff call must
// release that call while the side room's admission is still parked —
// for both roles and both wait modes. Today openSide's awaitAdmission
// never looks at the mailbox, so the call sits out the whole 5s bound and
// returns the admission timeout instead.
func TestFirstSideAdmissionReleasesPreWaitSteer(t *testing.T) {
	for _, role := range enum.SideRoles() {
		for _, wait := range []bool{true, false} {
			name := role.String() + "/wait-" + map[bool]string{true: "true", false: "false"}[wait]
			t.Run(name, func(t *testing.T) {
				app, _, _, sides, _ := setupAdmissionStall(t, &fakeSteers{})
				// The lead's turn is live: its mailbox exists before the
				// call captures the wait cursor.
				sides.boxes.mailbox("c_self")
				inputID := "req-adm-pre-" + role.String()
				preview := "steer accepted before the first handoff"
				prewaitSteerInto(t, sides, prewaitSteer(inputID, preview))
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				start := time.Now()
				out, err := app.HandOff(ctx, "c_self", role, admissionHandoffInput(role, wait), false)
				wantAdmissionRelease(t, role, wait, inputID, preview, start, out, err)
			})
		}
	}
}

// A steer accepted while the first handoff is already parked inside
// admission must release it the same way — the wait cursor was captured
// at call entry, so the later arrival is newer than it.
func TestFirstSideAdmissionReleasesMidAdmissionSteer(t *testing.T) {
	for _, role := range enum.SideRoles() {
		for _, wait := range []bool{true, false} {
			name := role.String() + "/wait-" + map[bool]string{true: "true", false: "false"}[wait]
			t.Run(name, func(t *testing.T) {
				app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
				sides.boxes.mailbox("c_self")
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				type result struct {
					out map[string]any
					err error
				}
				done := make(chan result, 1)
				go func() {
					out, err := app.HandOff(ctx, "c_self", role, admissionHandoffInput(role, wait), false)
					done <- result{out, err}
				}()
				// Parked in admission: the side's first turn was asked to
				// start and is held on the gate, so the 5s bound is all
				// that can end the call — the steer must end it first.
				select {
				case <-turns.entered:
				case <-time.After(3 * time.Second):
					t.Fatal("the first handoff never reached the stalled turn")
				}
				time.Sleep(200 * time.Millisecond)
				inputID := "req-adm-mid-" + role.String()
				preview := "steer accepted during admission"
				start := time.Now()
				prewaitSteerInto(t, sides, prewaitSteer(inputID, preview))
				select {
				case res := <-done:
					wantAdmissionRelease(t, role, wait, inputID, preview, start, res.out, res.err)
				case <-time.After(8 * time.Second):
					t.Fatal("the first handoff never returned — admission outlived its bound and the steer")
				}
			})
		}
	}
}

// Control: with no steer at all a stalled first admission must keep its
// honest answer — an error, never a ready claim for a room that was never
// admitted. This passes today and guards the fix from overreaching.
func TestFirstSideAdmissionWithoutSteerNeverClaimsReady(t *testing.T) {
	for _, role := range enum.SideRoles() {
		for _, wait := range []bool{true, false} {
			name := role.String() + "/wait-" + map[bool]string{true: "true", false: "false"}[wait]
			t.Run(name, func(t *testing.T) {
				app, _, _, _, _ := setupAdmissionStall(t, &fakeSteers{})
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				out, err := app.HandOff(ctx, "c_self", role, admissionHandoffInput(role, wait), false)
				if err == nil {
					t.Fatalf("stalled first %s admission (wait=%v) claimed success for an unadmitted side: %v", role, wait, out)
				}
				if out != nil && (out["status"] == "completed" || out["released"] == "new_input") {
					t.Fatalf("stalled first %s admission (wait=%v) answered %v — a ready claim for an unadmitted side", role, wait, out)
				}
			})
		}
	}
}

// handoffAnswer is one parked HandOff call's result.
type handoffAnswer struct {
	out map[string]any
	err error
}

// handoffAsync runs HandOff on its own goroutine and answers once.
func handoffAsync(ctx context.Context, app *App, role enum.RoomRole, in HandoffInput) <-chan handoffAnswer {
	ch := make(chan handoffAnswer, 1)
	go func() {
		out, err := app.HandOff(ctx, "c_self", role, in, false)
		ch <- handoffAnswer{out, err}
	}()
	return ch
}

// awaitAsync runs the wait tool on its own goroutine and answers once.
func awaitAsync(ctx context.Context, app *App, role enum.RoomRole) <-chan handoffAnswer {
	ch := make(chan handoffAnswer, 1)
	go func() {
		out, err := app.AwaitHandoff(ctx, "c_self", role, false)
		ch <- handoffAnswer{out, err}
	}()
	return ch
}

// enteredIDs drains the stalled turns' entered notices without blocking,
// returning every side room id a turn was asked to start.
func enteredIDs(turns *stalledAdmissionTurns) []string {
	var ids []string
	for {
		select {
		case id := <-turns.entered:
			ids = append(ids, id)
		default:
			return ids
		}
	}
}

// wantQueuedBriefs waits until the lead's sidekick opening attempt holds n
// folded briefs — proof each parallel call reached its park in order.
func wantQueuedBriefs(t *testing.T, app *App, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		app.mu.Lock()
		att := app.openings[sideLockKey{lead: "c_self", role: enum.RoomSidekick}]
		app.mu.Unlock()
		if att != nil {
			att.mu.Lock()
			got := len(att.briefs)
			att.mu.Unlock()
			if got >= n {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the opening attempt never queued %d folded briefs", n)
}

// wantRun waits for a turn the queue or the update path started on convID
// carrying text — the folded brief's proof of delivery — and fails when
// none starts inside the bound.
func wantRun(t *testing.T, turns *stalledAdmissionTurns, convID, text string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case r := <-turns.runs:
			if r.conv == convID && r.text == text {
				return
			}
		case <-deadline:
			t.Fatalf("no turn on %s carried %q", convID, text)
		}
	}
}

// wantEntered waits for the stalled side turn to be asked to start and
// answers its room id — the generated side id the opening contract names.
func wantEntered(t *testing.T, turns *stalledAdmissionTurns) string {
	t.Helper()
	select {
	case id := <-turns.entered:
		return id
	case <-time.After(3 * time.Second):
		t.Fatal("the first handoff never reached the stalled turn")
		return ""
	}
}

// A second handoff while the first side is still opening splits by role:
// the critic reviews one brief at a time and stays refused busy, while the
// sidekick folds — its brief joins the opening attempt's queue and the call
// parks for the delivery instead of erroring or spawning a second room.
func TestFirstSideAdmissionSecondHandoff(t *testing.T) {
	t.Run("critic stays busy", func(t *testing.T) {
		app, _, turns, _, _ := setupAdmissionStall(t, &fakeSteers{})
		sides := app.sides.(roomSidekicks)
		sides.boxes.mailbox("c_self")
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		first := handoffAsync(ctx, app, enum.RoomCritic, admissionHandoffInput(enum.RoomCritic, true))
		wantEntered(t, turns)
		out, err := app.HandOff(ctx, "c_self", enum.RoomCritic, admissionHandoffInput(enum.RoomCritic, true), false)
		ae := apperror.As(err)
		if out != nil || err == nil || ae.StatusCode() != 409 || ae.Code() != "busy" {
			t.Fatalf("second critic handoff while opening = %v, %v — want 409 busy", out, err)
		}
		if ids := enteredIDs(turns); len(ids) != 0 {
			t.Fatalf("the refused handoff started turns: %v", ids)
		}
		cancel()
		<-first
	})
	t.Run("sidekick folds onto the opening", func(t *testing.T) {
		app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
		sides.boxes.mailbox("c_self")
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		first := handoffAsync(ctx, app, enum.RoomSidekick, admissionHandoffInput(enum.RoomSidekick, true))
		sideID := wantEntered(t, turns)
		secondIn := prewaitHandoff(enum.RoomSidekick, "second brief while the first opens")
		wait := true
		secondIn.Wait = &wait
		second := handoffAsync(ctx, app, enum.RoomSidekick, secondIn)
		// The folded call parks: no answer yet, and no second room starts.
		select {
		case a := <-second:
			t.Fatalf("folded handoff answered early: %v, %v", a.out, a.err)
		case <-time.After(300 * time.Millisecond):
		}
		if ids := enteredIDs(turns); len(ids) != 0 {
			t.Fatalf("the folded handoff started turns: %v", ids)
		}
		// Admission lands: the queued brief goes through the ordinary
		// update path into the same side — a real turn on the same room —
		// and the call reports the delivery the path accepted.
		turns.release()
		wantRun(t, turns, sideID, "second brief while the first opens")
		// Both calls finish their ordinary waits on the admitted side.
		for _, ch := range []<-chan handoffAnswer{first, second} {
			select {
			case a := <-ch:
				if a.err != nil {
					t.Fatalf("parallel handoff = %v", a.err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("a parallel handoff never answered")
			}
		}
	})
}

// A timed-out or canceled handoff call leaves the opening attempt running:
// nothing respawns, the side turn is not canceled, and the wait tool
// later collects the admitted side's ordinary report.
func TestFirstSideAdmissionCallCancelKeepsStart(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
			sides.boxes.mailbox("c_self")
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			out, err := app.HandOff(ctx, "c_self", role, admissionHandoffInput(role, true), false)
			if err == nil {
				t.Fatalf("canceled-context handoff claimed success: %v", out)
			}
			sideID := wantEntered(t, turns)
			if ids := enteredIDs(turns); len(ids) != 0 {
				t.Fatalf("the canceled call respawned the side: %v", ids)
			}
			// The attempt is still pending; opening the gate admits it and
			// the wait tool answers the ordinary report — proof the start
			// survived the call's deadline.
			turns.release()
			wctx, wcancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer wcancel()
			out, err = app.AwaitHandoff(wctx, "c_self", role, false)
			if err != nil {
				t.Fatalf("wait after admission: %v", err)
			}
			if out["status"] != "completed" || out["released"] == "new_input" {
				t.Fatalf("wait after admission = %v, want the ordinary completed report", out)
			}
			if row, _ := out[role.String()].(Thread); row.ID != sideID {
				t.Fatalf("report names %q, want the attempt's room %s", row.ID, sideID)
			}
			if n := len(turns.cancels()); n != 0 {
				t.Fatalf("the canceled call canceled %d turns: %v", n, turns.cancels())
			}
		})
	}
}

// The wait tool parks on a pending opening: a later steer releases the
// same opening contract, and admission turns the next wait into the
// ordinary report wait.
func TestFirstSideAdmissionPendingWaitContracts(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
			sides.boxes.mailbox("c_self")
			// The opening handoff is called and its context dropped: the
			// attempt outlives the call, which is what the wait tool then
			// parks on.
			callCtx, callCancel := context.WithCancel(context.Background())
			first := handoffAsync(callCtx, app, role, admissionHandoffInput(role, true))
			sideID := wantEntered(t, turns)
			callCancel()
			<-first

			wctx, wcancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer wcancel()
			waiting := awaitAsync(wctx, app, role)
			time.Sleep(300 * time.Millisecond)
			prewaitSteerInto(t, sides, prewaitSteer("req-open-"+role.String(), "steer during opening"))
			select {
			case got := <-waiting:
				if got.err != nil {
					t.Fatalf("pending wait: %v", got.err)
				}
				out := got.out
				if out["released"] != "new_input" || out["status"] != "running" || out["delivery"] != "opening" {
					t.Fatalf("pending wait release = %v, want the opening contract", out)
				}
				if out["next"] != "The side room is still starting. Answer the new input, then call the wait tool; do not repeat the handoff." {
					t.Fatalf("opening next = %q", out["next"])
				}
				input, _ := out["input"].(map[string]any)
				if input["via"] != "steer" || input["inputId"] != "req-open-"+role.String() {
					t.Fatalf("opening input = %v", out["input"])
				}
				row, _ := out[role.String()].(map[string]any)
				if len(row) != 1 || row["id"] != sideID {
					t.Fatalf("opening %s row = %v, want only the generated id %s", role, row, sideID)
				}
				if _, has := out["runtime"]; has {
					t.Fatalf("opening release claims a runtime: %v", out)
				}
			case <-time.After(6 * time.Second):
				t.Fatal("the pending wait never released on the steer")
			}

			// A second steer releases a later wait the same way while the
			// room is still opening.
			waiting = awaitAsync(wctx, app, role)
			time.Sleep(300 * time.Millisecond)
			prewaitSteerInto(t, sides, prewaitSteer("req-open2-"+role.String(), "another steer during opening"))
			select {
			case got := <-waiting:
				if got.err != nil || got.out["delivery"] != "opening" {
					t.Fatalf("second pending wait = %v, %v", got.out, got.err)
				}
			case <-time.After(6 * time.Second):
				t.Fatal("the second pending wait never released on the steer")
			}

			// Admission lands: the next wait is the ordinary report wait.
			turns.release()
			waiting = awaitAsync(wctx, app, role)
			select {
			case got := <-waiting:
				if got.err != nil {
					t.Fatalf("wait after admission: %v", got.err)
				}
				if got.out["status"] != "completed" || got.out["released"] == "new_input" {
					t.Fatalf("wait after admission = %v, want the ordinary report", got.out)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the wait never saw the admission")
			}
		})
	}
}

// Room metadata without the brief's history line is still opening: the
// steer releases the opening contract, never a ready claim.
func TestFirstSideAdmissionMetadataOnlyStaysPending(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, rooms, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
			sides.boxes.mailbox("c_self")
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			first := handoffAsync(ctx, app, role, admissionHandoffInput(role, true))
			sideID := wantEntered(t, turns)
			// The room record is visible — saved ahead of its brief — but
			// no history line carries the handoff yet.
			rooms.mu.Lock()
			rooms.infos = append(rooms.infos, drepo.ConversationInfo{ID: sideID, Marks: valueobject.SideMarks(role, "c_self")})
			rooms.mu.Unlock()
			time.Sleep(300 * time.Millisecond)
			prewaitSteerInto(t, sides, prewaitSteer("req-meta-"+role.String(), "steer while metadata only"))
			select {
			case got := <-first:
				if got.err != nil {
					t.Fatalf("handoff: %v", got.err)
				}
				if got.out["delivery"] != "opening" || got.out["released"] != "new_input" {
					t.Fatalf("metadata-only opening released %v, want the opening contract", got.out)
				}
			case <-time.After(6 * time.Second):
				t.Fatal("the handoff never released on the steer")
			}
		})
	}
}

// A startup failure before any side room exists notifies the lead once
// through the completion sink — and a wait that already reported the
// failure marks that completion read.
func TestFirstSideAdmissionFailureCompletion(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
			sides.boxes.mailbox("c_self")
			rec := &completionCapture{}
			var reads [][]dservice.Completion
			var readMu sync.Mutex
			app.UseSideCompletions(rec.sink, func(_ string, cs []dservice.Completion) {
				readMu.Lock()
				reads = append(reads, cs)
				readMu.Unlock()
			})
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			// The handoff releases on a steer while opening; the turn then
			// fails before its room is ever saved — the lead's turn has
			// already ended, so only the completion can tell it.
			prewaitSteerInto(t, sides, prewaitSteer("req-fail-"+role.String(), "steer before failure"))
			out, err := app.HandOff(ctx, "c_self", role, admissionHandoffInput(role, true), false)
			if err != nil || out["delivery"] != "opening" {
				t.Fatalf("opening handoff = %v, %v", out, err)
			}
			sideID, _ := out[role.String()].(map[string]any)["id"].(string)
			if sideID == "" {
				t.Fatalf("opening release named no side id: %v", out)
			}
			wantEntered(t, turns)
			turns.fakeTurns.fail = errors.New("provider refused the first turn")
			turns.release()

			got := rec.wait(t, 1)
			c := got[0].c
			if got[0].room != "c_self" || c.Source != role.String() || c.ID != sideID ||
				c.Occurrence != "opening:"+sideID || c.Status != "failed" {
				t.Fatalf("failure completion = room %s %+v, want role %s opening:%s failed", got[0].room, c, role, sideID)
			}
			if c.Detail == "" {
				t.Fatal("the failure completion carries no public error")
			}
			// Exactly one: nothing else may report this attempt.
			time.Sleep(300 * time.Millisecond)
			rec.mu.Lock()
			n := len(rec.got)
			rec.mu.Unlock()
			if n != 1 {
				t.Fatalf("completion sink heard %d reports, want exactly one", n)
			}
		})
	}
}

// A wait parked on the pending opening returns the real startup failure
// itself and marks the completion read, so the lead is not woken twice.
func TestFirstSideAdmissionPendingWaitReadsFailure(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
			sides.boxes.mailbox("c_self")
			rec := &completionCapture{}
			var reads [][]dservice.Completion
			var readMu sync.Mutex
			app.UseSideCompletions(rec.sink, func(_ string, cs []dservice.Completion) {
				readMu.Lock()
				reads = append(reads, cs)
				readMu.Unlock()
			})
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			callCtx, callCancel := context.WithCancel(context.Background())
			first := handoffAsync(callCtx, app, role, admissionHandoffInput(role, true))
			sideID := wantEntered(t, turns)
			callCancel()
			<-first

			waiting := awaitAsync(ctx, app, role)
			time.Sleep(300 * time.Millisecond)
			turns.fakeTurns.fail = errors.New("provider refused the first turn")
			turns.release()

			select {
			case got := <-waiting:
				if got.err == nil {
					t.Fatalf("pending wait on a failed opening = %v, want the failure", got.out)
				}
			case <-time.After(8 * time.Second):
				t.Fatal("the pending wait never saw the startup failure")
			}
			deadline := time.Now().Add(2 * time.Second)
			for {
				readMu.Lock()
				n := len(reads)
				readMu.Unlock()
				if n > 0 || time.Now().After(deadline) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			readMu.Lock()
			defer readMu.Unlock()
			if len(reads) == 0 {
				t.Fatal("the wait's failure report did not mark the completion read")
			}
			found := false
			for _, cs := range reads {
				for _, c := range cs {
					if c.ID == sideID && c.Occurrence == "opening:"+sideID {
						found = true
					}
				}
			}
			if !found {
				t.Fatalf("completion reads = %v, want opening:%s acknowledged", reads, sideID)
			}
		})
	}
}

// The owner's stop of the lead that opened the side cancels the pending
// attempt: no completion wakes the stopped lead, nothing respawns, and a
// caller-side cancel alone never does this.
func TestFirstSideAdmissionOwnerStopCancels(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
			sides.boxes.mailbox("c_self")
			rec := &completionCapture{}
			app.UseSideCompletions(rec.sink, nil)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			first := handoffAsync(ctx, app, role, admissionHandoffInput(role, true))
			wantEntered(t, turns)
			app.TurnEnded("c_self", dservice.ErrInterruptedByUser)
			select {
			case got := <-first:
				if got.err == nil {
					t.Fatalf("handoff on an owner-stopped opening = %v, want the cancellation", got.out)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the handoff never answered the owner stop")
			}
			key := sideLockKey{lead: "c_self", role: role}
			app.mu.Lock()
			att := app.openings[key]
			app.mu.Unlock()
			if att == nil || att.pending() {
				t.Fatalf("the pending attempt survived the owner's stop: %+v", att)
			}
			if ids := enteredIDs(turns); len(ids) != 0 {
				t.Fatalf("the canceled attempt respawned: %v", ids)
			}
			time.Sleep(300 * time.Millisecond)
			rec.mu.Lock()
			n := len(rec.got)
			rec.mu.Unlock()
			if n != 0 {
				t.Fatalf("an owner stop woke the lead with %d completions", n)
			}
		})
	}
}

// A pending opening of a fusion the lead no longer leads answers nothing
// for the new one: the wait says there is no side yet, and the next
// handoff retires the orphan and opens under the new fusion.
func TestFirstSideAdmissionFusionChange(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, rooms, turns, sides, f1 := setupAdmissionStall(t, &fakeSteers{})
			sides.boxes.mailbox("c_self")
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			callCtx, callCancel := context.WithCancel(context.Background())
			first := handoffAsync(callCtx, app, role, admissionHandoffInput(role, true))
			oldID := wantEntered(t, turns)
			callCancel()
			<-first

			f2 := admissionFusion(t, "fusion_pair_2")
			rooms.mu.Lock()
			rooms.infos[0].FusionID = f2.ID()
			rooms.mu.Unlock()
			app.UseFusions(twoFusions{f1: f1, f2: f2}, sides)

			if out, err := app.AwaitHandoff(ctx, "c_self", role, false); err == nil {
				t.Fatalf("wait under the new fusion attached the old opening: %v", out)
			} else if ae := apperror.As(err); ae.StatusCode() != 400 {
				t.Fatalf("wait under the new fusion = %v, want the no-side 400", err)
			}

			second := handoffAsync(ctx, app, role, admissionHandoffInput(role, true))
			newID := wantEntered(t, turns)
			if newID == oldID {
				t.Fatalf("the new fusion's handoff reused the old opening's room %s", oldID)
			}
			prewaitSteerInto(t, sides, prewaitSteer("req-fuse-"+role.String(), "steer under new fusion"))
			select {
			case got := <-second:
				if got.err != nil {
					t.Fatalf("handoff under the new fusion: %v", got.err)
				}
				row, _ := got.out[role.String()].(map[string]any)
				if row["id"] != newID {
					t.Fatalf("new fusion's opening named %v, want %s", row, newID)
				}
			case <-time.After(6 * time.Second):
				t.Fatal("the new fusion's handoff never released on the steer")
			}
		})
	}
}

// A steer into the lead's turn releases a folded handoff with the opening
// contract inside the bound — and the queued brief still delivers on the
// attempt's context after both calls have answered.
func TestFirstSideAdmissionFoldedSteerReleasesBoth(t *testing.T) {
	app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
	sides.boxes.mailbox("c_self")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	first := handoffAsync(ctx, app, enum.RoomSidekick, admissionHandoffInput(enum.RoomSidekick, true))
	sideID := wantEntered(t, turns)
	secondIn := prewaitHandoff(enum.RoomSidekick, "folded brief outlives its call")
	wait := true
	secondIn.Wait = &wait
	second := handoffAsync(ctx, app, enum.RoomSidekick, secondIn)
	time.Sleep(200 * time.Millisecond)

	start := time.Now()
	prewaitSteerInto(t, sides, prewaitSteer("req-fold-steer", "steer while both park"))
	for i, ch := range []<-chan handoffAnswer{first, second} {
		select {
		case got := <-ch:
			if got.err != nil {
				t.Fatalf("call %d = %v", i, got.err)
			}
			if got.out["released"] != "new_input" || got.out["delivery"] != "opening" || got.out["status"] != "running" {
				t.Fatalf("call %d = %v, want the opening release", i, got.out)
			}
			row, _ := got.out[enum.RoomSidekick.String()].(map[string]any)
			if row["id"] != sideID {
				t.Fatalf("call %d named side %v, want %s", i, row["id"], sideID)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("call %d did not release on the steer within 5s", i)
		}
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the steer release took %v", elapsed)
	}
	// Both calls are done; the brief they carried still delivers.
	turns.release()
	wantRun(t, turns, sideID, "folded brief outlives its call")
}

// A folded handoff whose tool call is canceled still delivers its brief:
// the attempt's context, not the call's, carries the queued work.
func TestFirstSideAdmissionFoldedCallCancelKeepsDelivery(t *testing.T) {
	app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
	sides.boxes.mailbox("c_self")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	first := handoffAsync(ctx, app, enum.RoomSidekick, admissionHandoffInput(enum.RoomSidekick, true))
	sideID := wantEntered(t, turns)
	callCtx, callCancel := context.WithCancel(context.Background())
	secondIn := prewaitHandoff(enum.RoomSidekick, "brief survives its canceled call")
	wait := true
	secondIn.Wait = &wait
	second := handoffAsync(callCtx, app, enum.RoomSidekick, secondIn)
	time.Sleep(200 * time.Millisecond)
	callCancel()
	select {
	case got := <-second:
		if got.err == nil {
			t.Fatalf("canceled folded call = %v, want an error", got.out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the canceled folded call never answered")
	}
	turns.release()
	wantRun(t, turns, sideID, "brief survives its canceled call")
	// The first call still collects the ordinary report.
	select {
	case got := <-first:
		if got.err != nil {
			t.Fatalf("first handoff = %v", got.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first handoff never answered")
	}
}

// Several folded handoffs queue in arrival order and deliver FIFO once
// the first brief is admitted — no brief dropped, none duplicated. The
// steer path carries the ordering assertion: the shared fake queue cannot
// drain a depth behind a running turn, while updateSide's steer branch
// records every accepted brief in order.
func TestFirstSideAdmissionFoldedBriefsStayFIFO(t *testing.T) {
	steers := &fakeSteers{taken: true}
	app, _, turns, sides, _ := setupAdmissionStall(t, steers)
	sides.boxes.mailbox("c_self")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	first := handoffAsync(ctx, app, enum.RoomSidekick, admissionHandoffInput(enum.RoomSidekick, true))
	wantEntered(t, turns)
	var folded []<-chan handoffAnswer
	for _, msg := range []string{"folded one", "folded two", "folded three"} {
		in := prewaitHandoff(enum.RoomSidekick, msg)
		wait := true
		in.Wait = &wait
		folded = append(folded, handoffAsync(ctx, app, enum.RoomSidekick, in))
		// Parallel calls order by arrival at the side lock, not launch
		// order: wait for each brief to land in the attempt's queue so the
		// FIFO assertion below is deterministic.
		wantQueuedBriefs(t, app, len(folded))
	}
	// Let every call reach its park before admission.
	time.Sleep(300 * time.Millisecond)
	turns.release()
	// All three briefs reach the update path in enqueue order, each
	// exactly once.
	deadline := time.After(10 * time.Second)
	for {
		steers.mu.Lock()
		n := len(steers.inputs)
		steers.mu.Unlock()
		if n >= 3 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("update path took %d folded briefs, want 3", n)
		case <-time.After(20 * time.Millisecond):
		}
	}
	steers.mu.Lock()
	var got []string
	for _, in := range steers.inputs {
		got = append(got, in.Text)
	}
	steers.mu.Unlock()
	want := []string{"folded one", "folded two", "folded three"}
	if len(got) != 3 {
		t.Fatalf("update path took %v, want exactly the three briefs", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("folded delivery order = %v, want %v", got, want)
		}
	}
	// The calls now wait on reports that a steer releases.
	prewaitSteerInto(t, sides, prewaitSteer("req-fifo-done", "release the folded waits"))
	for _, ch := range append([]<-chan handoffAnswer{first}, folded...) {
		select {
		case a := <-ch:
			if a.err != nil {
				t.Fatalf("parallel handoff = %v", a.err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a parallel handoff never answered")
		}
	}
}

// A delivery the ordinary path refuses is not swallowed: the lead's
// completion sink hears it once under the brief's own occurrence, and the
// parked call returns the error.
func TestFirstSideAdmissionFoldedDeliveryFailureCompletion(t *testing.T) {
	app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
	sides.boxes.mailbox("c_self")
	queue := app.queue.(*fakeQueue)
	rec := &completionCapture{}
	var reads [][]dservice.Completion
	var readMu sync.Mutex
	app.UseSideCompletions(rec.sink, func(_ string, cs []dservice.Completion) {
		readMu.Lock()
		reads = append(reads, cs)
		readMu.Unlock()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	first := handoffAsync(ctx, app, enum.RoomSidekick, admissionHandoffInput(enum.RoomSidekick, true))
	sideID := wantEntered(t, turns)
	secondIn := prewaitHandoff(enum.RoomSidekick, "brief the queue refuses")
	wait := true
	secondIn.Wait = &wait
	second := handoffAsync(ctx, app, enum.RoomSidekick, secondIn)
	time.Sleep(200 * time.Millisecond)
	queue.mu.Lock()
	queue.full = true
	queue.mu.Unlock()
	turns.release()

	select {
	case got := <-second:
		if got.err == nil {
			t.Fatalf("refused folded delivery = %v, want the error", got.out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the refused folded call never answered")
	}
	got := rec.wait(t, 1)
	c := got[0].c
	if c.Status != "failed" || c.ID != sideID || c.Occurrence != "delivery:"+sideID+":1" {
		t.Fatalf("delivery failure completion = %+v, want delivery:%s:1 failed", c, sideID)
	}
	// The live caller marked its own report read.
	deadline := time.Now().Add(2 * time.Second)
	for {
		readMu.Lock()
		n := len(reads)
		readMu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	readMu.Lock()
	defer readMu.Unlock()
	found := false
	for _, cs := range reads {
		for _, rc := range cs {
			if rc.Occurrence == "delivery:"+sideID+":1" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("completion reads = %v, want delivery:%s:1 acknowledged", reads, sideID)
	}
	select {
	case got := <-first:
		if got.err != nil {
			t.Fatalf("first handoff = %v", got.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first handoff never answered")
	}
}

// The owner's stop of the lead cancels the attempt's context: queued
// briefs fail with their callers and nothing is delivered afterwards.
func TestFirstSideAdmissionFoldedOwnerStop(t *testing.T) {
	app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
	sides.boxes.mailbox("c_self")
	rec := &completionCapture{}
	app.UseSideCompletions(rec.sink, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	first := handoffAsync(ctx, app, enum.RoomSidekick, admissionHandoffInput(enum.RoomSidekick, true))
	wantEntered(t, turns)
	secondIn := prewaitHandoff(enum.RoomSidekick, "brief the stop must kill")
	wait := true
	secondIn.Wait = &wait
	second := handoffAsync(ctx, app, enum.RoomSidekick, secondIn)
	time.Sleep(200 * time.Millisecond)
	app.TurnEnded("c_self", dservice.ErrInterruptedByUser)
	for i, ch := range []<-chan handoffAnswer{first, second} {
		select {
		case got := <-ch:
			if got.err == nil {
				t.Fatalf("call %d on a stopped opening = %v, want an error", i, got.out)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("call %d never answered the owner stop", i)
		}
	}
	// Even with the stall lifted, no brief may be delivered now.
	turns.release()
	time.Sleep(400 * time.Millisecond)
	for {
		select {
		case r := <-turns.runs:
			if r.text == "brief the stop must kill" {
				t.Fatal("a brief delivered after the owner's stop")
			}
		default:
			goto drained
		}
	}
drained:
	rec.mu.Lock()
	n := len(rec.got)
	rec.mu.Unlock()
	if n != 0 {
		t.Fatalf("an owner stop woke the lead with %d completions", n)
	}
}

// A startup failure fails the queued briefs with their callers: the same
// error the first call heard, delivered once through the opening
// completion — never a silent drop.
func TestFirstSideAdmissionFoldedAdmissionFailure(t *testing.T) {
	app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
	sides.boxes.mailbox("c_self")
	rec := &completionCapture{}
	app.UseSideCompletions(rec.sink, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	first := handoffAsync(ctx, app, enum.RoomSidekick, admissionHandoffInput(enum.RoomSidekick, true))
	sideID := wantEntered(t, turns)
	secondIn := prewaitHandoff(enum.RoomSidekick, "brief behind a dead opening")
	wait := true
	secondIn.Wait = &wait
	second := handoffAsync(ctx, app, enum.RoomSidekick, secondIn)
	time.Sleep(200 * time.Millisecond)
	turns.fakeTurns.fail = errors.New("provider refused the first turn")
	turns.release()

	for i, ch := range []<-chan handoffAnswer{first, second} {
		select {
		case got := <-ch:
			if got.err == nil {
				t.Fatalf("call %d on a failed opening = %v, want the failure", i, got.out)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("call %d never saw the startup failure", i)
		}
	}
	got := rec.wait(t, 1)
	if c := got[0].c; c.Occurrence != "opening:"+sideID || c.Status != "failed" {
		t.Fatalf("failure completion = %+v, want opening:%s failed", c, sideID)
	}
	time.Sleep(300 * time.Millisecond)
	for {
		select {
		case r := <-turns.runs:
			if r.text == "brief behind a dead opening" {
				t.Fatal("a brief delivered behind a failed opening")
			}
		default:
			return
		}
	}
}

// wait:false takes the same fold: the call parks on its brief's delivery,
// then answers running with the delivery the path actually accepted.
func TestFirstSideAdmissionFoldedNonblocking(t *testing.T) {
	app, _, turns, sides, _ := setupAdmissionStall(t, &fakeSteers{})
	sides.boxes.mailbox("c_self")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	first := handoffAsync(ctx, app, enum.RoomSidekick, admissionHandoffInput(enum.RoomSidekick, false))
	sideID := wantEntered(t, turns)
	secondIn := prewaitHandoff(enum.RoomSidekick, "nonblocking folded brief")
	wait := false
	secondIn.Wait = &wait
	second := handoffAsync(ctx, app, enum.RoomSidekick, secondIn)
	time.Sleep(200 * time.Millisecond)
	turns.release()
	wantRun(t, turns, sideID, "nonblocking folded brief")

	select {
	case got := <-second:
		if got.err != nil {
			t.Fatalf("nonblocking folded handoff = %v", got.err)
		}
		if got.out["status"] != "running" || got.out["released"] == "new_input" {
			t.Fatalf("nonblocking folded handoff = %v, want a running answer", got.out)
		}
		if got.out["delivery"] != "turn" && got.out["delivery"] != "queued" && got.out["delivery"] != "update" {
			t.Fatalf("nonblocking folded handoff delivery = %v, want the accepted dispatch", got.out["delivery"])
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the nonblocking folded call never answered")
	}
	select {
	case got := <-first:
		if got.err != nil {
			t.Fatalf("first handoff = %v", got.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first handoff never answered")
	}
}

// A folded brief queued on the opening must reach the side before any
// later ordinary handoff, whichever goroutine reaches the side lock
// first: deliverOpening used to pop and deliver without lockSide, so an
// ordinary handoff admitted inside the driver's tick window could
// overtake it. Here the folded brief is accepted first, admission lands,
// and the ordinary handoff arrives before the driver's next 100ms tick —
// the side must still take the briefs in accepted order.
func TestFirstSideAdmissionFoldedBriefBeatsLaterHandoff(t *testing.T) {
	steers := &fakeSteers{taken: true}
	app, _, turns, sides, _ := setupAdmissionStall(t, steers)
	sides.boxes.mailbox("c_self")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// The side's first turn stays parked after writing its admission
	// evidence: the room is busy, openingAdmitted sees the attempt
	// admitted, and the delivery driver's next tick is the only thing
	// between the folded brief and the update path.
	hold := make(chan struct{})
	turns.fakeTurns.gate = hold
	defer close(hold)

	first := handoffAsync(ctx, app, enum.RoomSidekick, admissionHandoffInput(enum.RoomSidekick, false))
	sideID := wantEntered(t, turns)

	// The folded second handoff queues on the still-pending attempt.
	secondIn := prewaitHandoff(enum.RoomSidekick, "folded brief first")
	wait := false
	secondIn.Wait = &wait
	second := handoffAsync(ctx, app, enum.RoomSidekick, secondIn)
	wantQueuedBriefs(t, app, 1)

	// Admission lands: the stalled wrapper releases, the first turn
	// writes the room and its brief, then parks on the inner gate.
	turns.release()
	wantRun(t, turns, sideID, "first brief for the sidekick")

	// The ordinary handoff arrives inside the driver's tick window —
	// before its next admission check can drain the queue.
	thirdIn := prewaitHandoff(enum.RoomSidekick, "ordinary brief later")
	wait = false
	thirdIn.Wait = &wait
	third := handoffAsync(ctx, app, enum.RoomSidekick, thirdIn)

	// Both briefs must reach the update path in accepted order, no
	// matter which goroutine took the side lock first.
	deadline := time.After(10 * time.Second)
	for {
		steers.mu.Lock()
		n := len(steers.inputs)
		steers.mu.Unlock()
		if n >= 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("update path took %d briefs, want 2", n)
		case <-time.After(20 * time.Millisecond):
		}
	}
	steers.mu.Lock()
	var got []string
	for _, in := range steers.inputs {
		got = append(got, in.Text)
	}
	steers.mu.Unlock()
	want := []string{"folded brief first", "ordinary brief later"}
	if len(got) != len(want) {
		t.Fatalf("update path took %v, want exactly %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("brief delivery order = %v, want %v", got, want)
		}
	}

	// Every call answers its nonblocking result once its brief landed.
	for i, ch := range []<-chan handoffAnswer{first, second, third} {
		select {
		case a := <-ch:
			if a.err != nil {
				t.Fatalf("call %d = %v", i, a.err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("call %d never answered", i)
		}
	}
}
