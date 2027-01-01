package appcontrol

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// setupSidesFusion is setupFusionAggregate with a critic on the fusion
// too: the lead c_self leads a sidekick (agent codex on gpt-x) and a
// critic (model prov/m2 at high effort).
func setupSidesFusion(t *testing.T, steers Steers) (*App, *fakeRooms, *fakeTurns, roomSidekicks, *aggregate.Fusion) {
	t.Helper()
	return setupSidesFusionQueue(t, nil, steers)
}

// setupSidesFusionQueue is setupSidesFusion with the caller's queue, so a
// test can stage a waiting depth the shared fake otherwise hides.
func setupSidesFusionQueue(t *testing.T, queue Queue, steers Steers) (*App, *fakeRooms, *fakeTurns, roomSidekicks, *aggregate.Fusion) {
	t.Helper()
	app, rooms, turns := setupSteer(t, queue, nil, steers)
	f, err := aggregate.NewFusion("fusion_pair", "Pair", time.Now())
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
	rooms.mu.Lock()
	rooms.infos[0].FusionID = f.ID()
	rooms.infos[0].ProjectID = "p1"
	rooms.mu.Unlock()
	sides := roomSidekicks{rooms: rooms, arrivals: &arrivalCount{n: map[string]valueobject.InputArrival{}, q: map[string]valueobject.InputArrival{}}, boxes: &steerBoxes{}}
	sides.busy = func(id string) bool { return turns.Busy(id) || app.queue.QueueDepth(id) > 0 }
	app.UseFusions(fakeFusions{f: f}, sides)
	return app, rooms, turns, sides, f
}

// sideHandoff sends one brief to the lead's side of role; a role that
// takes a checkpoint gets plan. Safe from any goroutine: it reports the
// error instead of failing the test.
func sideHandoff(app *App, role enum.RoomRole, msg string) (map[string]any, error) {
	in := HandoffInput{Message: msg}
	if role.TakesCheckpoint() {
		in.Checkpoint = "plan"
	}
	return app.HandOff(context.Background(), "c_self", role, in, false)
}

// wantSideRuntime is the runtime text the fixture's sides report.
func wantSideRuntime(role enum.RoomRole) string {
	if role == enum.RoomSidekick {
		return "agent codex · model gpt-x"
	}
	return "model prov/m2 · effort high"
}

// sideRoomOf finds the lead's live room of role, or fails. It reads the
// list projection so MessageCount is the computed one, not the stored zero.
func sideRoomOf(t *testing.T, rooms *fakeRooms, role enum.RoomRole) drepo.ConversationInfo {
	t.Helper()
	rows, err := rooms.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var found []drepo.ConversationInfo
	for _, i := range rows {
		if i.Role() == role && i.Marks.Parent() == "c_self" {
			found = append(found, i)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s rooms for c_self = %d, want exactly one", role, len(found))
	}
	return found[0]
}

// drainRuns collects every turn the fake started, up to a bound.
func drainRuns(t *testing.T, turns *fakeTurns, n int) []run {
	t.Helper()
	out := make([]run, 0, n)
	deadline := time.After(5 * time.Second)
	for len(out) < n {
		select {
		case r := <-turns.runs:
			out = append(out, r)
		case <-deadline:
			return out
		}
	}
	return out
}

// The first handoff opens the role's one room — marks, title, label base,
// project, handoff record with its checkpoint — and a second one
// continues the same room as kind next.
func TestSideHandoffOpensAndContinues(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, rooms, turns, _, f := setupSidesFusion(t, &fakeSteers{})
			out, err := sideHandoff(app, role, "do the thing")
			if err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			info := sideRoomOf(t, rooms, role)
			if info.ID != first.conv {
				t.Fatalf("room %s is not the run's %s", info.ID, first.conv)
			}
			if info.Title != role.TitlePrefix()+"Planner" {
				t.Fatalf("title = %q, want %q", info.Title, role.TitlePrefix()+"Planner")
			}
			if first.opts.LabelBase != valueobject.RoleLabelSuffix("otter", role.String()) {
				t.Fatalf("label base = %q", first.opts.LabelBase)
			}
			if first.opts.Project != "p1" || first.opts.Handoff == nil || first.opts.Handoff.Kind != enum.HandoffFirst {
				t.Fatalf("open opts = %+v handoff = %+v", first.opts, first.opts.Handoff)
			}
			if role.TakesCheckpoint() {
				if first.opts.Handoff.Checkpoint != enum.CheckpointPlan {
					t.Fatalf("handoff checkpoint = %q, want plan", first.opts.Handoff.Checkpoint)
				}
				if out["checkpoint"] != "plan" {
					t.Fatalf("checkpoint = %v, want plan", out["checkpoint"])
				}
			} else {
				if first.opts.Handoff.Checkpoint != "" {
					t.Fatalf("a folding role stored a checkpoint: %+v", first.opts.Handoff)
				}
				if _, ok := out["checkpoint"]; ok {
					t.Fatalf("checkpoint leaked into a %s answer: %v", role, out["checkpoint"])
				}
			}
			if out["delivery"] != "opened" || out["runtime"] != wantSideRuntime(role) || out["status"] != "completed" {
				t.Fatalf("out = %v", out)
			}
			if _, ok := out[role.String()]; !ok {
				t.Fatalf("answer has no %s row: %v", role, out)
			}
			text, _ := out[dservice.SideToolsOf(role).Result].(string)
			if !strings.Contains(text, "done: do the thing") {
				t.Fatalf("%s = %q, want the side's closing text", dservice.SideToolsOf(role).Result, text)
			}

			clears := len(rooms.clears)
			if _, err := sideHandoff(app, role, "and more"); err != nil {
				t.Fatal(err)
			}
			second := <-turns.runs
			if second.conv != first.conv {
				t.Fatalf("a second %s room opened: %s then %s", role, first.conv, second.conv)
			}
			// A room mode that clears empties the thread first, so the
			// brief lands as first again; every other role continues.
			wantKind := enum.HandoffNext
			if f.ClearsRoom(role) {
				wantKind = enum.HandoffFirst
				if len(rooms.clears) != clears+1 || rooms.clears[clears] != first.conv {
					t.Fatalf("clears = %v, want one clear of %s", rooms.clears, first.conv)
				}
			} else if len(rooms.clears) != clears {
				t.Fatalf("clears = %v, want none", rooms.clears)
			}
			if second.opts.Handoff == nil || second.opts.Handoff.Kind != wantKind {
				t.Fatalf("continuing handoff = %+v, want kind %s", second.opts.Handoff, wantKind)
			}
			if role.TakesCheckpoint() && second.opts.Handoff.Checkpoint != enum.CheckpointPlan {
				t.Fatalf("continuing checkpoint = %q", second.opts.Handoff.Checkpoint)
			}
		})
	}
}

// Parallel first handoffs of one role still open one room; a sidekick and
// a critic at once open two — the lock is per (lead, role), never shared.
// The second brief may meet the first one's turn still running, so the queue
// must start it afterwards as a room's worker does.
func TestSideParallelFirstHandoffs(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, rooms, turns, _, _ := setupSidesFusionQueue(t, &fakeQueue{drains: true}, &fakeSteers{})
			errs := make([]error, 2)
			var wg sync.WaitGroup
			for i := range 2 {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					_, errs[i] = sideHandoff(app, role, fmt.Sprintf("brief %d", i))
				}(i)
			}
			wg.Wait()
			landed := 0
			for i, err := range errs {
				if err == nil {
					landed++
					continue
				}
				// A role that takes one brief at a time may refuse the second.
				if role.FoldsBriefs() || apperror.As(err).Code() != "busy" {
					t.Fatalf("parallel handoff %d = %v", i, err)
				}
			}
			if landed == 0 {
				t.Fatal("both parallel handoffs were refused")
			}
			if runs := drainRuns(t, turns, landed); len(runs) != landed {
				t.Fatalf("%d briefs landed, %d ran", landed, len(runs))
			}
			sideRoomOf(t, rooms, role)
		})
	}

	t.Run("both roles at once", func(t *testing.T) {
		app, rooms, turns, _, _ := setupSidesFusionQueue(t, &fakeQueue{drains: true}, &fakeSteers{})
		errs := make([]error, len(enum.SideRoles()))
		var wg sync.WaitGroup
		for i, role := range enum.SideRoles() {
			wg.Add(1)
			go func(i int, role enum.RoomRole) {
				defer wg.Done()
				_, errs[i] = sideHandoff(app, role, "brief "+role.String())
			}(i, role)
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("parallel %s handoff = %v", enum.SideRoles()[i], err)
			}
		}
		drainRuns(t, turns, 2)
		for _, role := range enum.SideRoles() {
			sideRoomOf(t, rooms, role)
		}
	})
}

// noWait hands off without waiting for the report: a busy side's answer
// is the delivery, not the work's end.
func noWaitHandoff(app *App, role enum.RoomRole, msg string) (map[string]any, error) {
	wait := false
	in := HandoffInput{Message: msg, Wait: &wait}
	if role.TakesCheckpoint() {
		in.Checkpoint = "plan"
	}
	return app.HandOff(context.Background(), "c_self", role, in, false)
}

// A brief to a busy folding side joins its work; the same brief to the
// other role is refused busy — and nothing is cleared. Queue depth
// alone counts as busy for it too.
func TestSideBusyHandoff(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String()+" busy turn", func(t *testing.T) {
			steers := &fakeSteers{taken: role.FoldsBriefs()}
			app, rooms, turns, _, _ := setupSidesFusion(t, steers)
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			out, err := noWaitHandoff(app, role, "two")
			if role.FoldsBriefs() {
				if err != nil {
					t.Fatal(err)
				}
				if out["delivery"] != "update" || out["status"] != "running" {
					t.Fatalf("out = %v, want a running update", out)
				}
			} else {
				ae := apperror.As(err)
				if err == nil || ae.StatusCode() != 409 || ae.Code() != "busy" {
					t.Fatalf("err = %v, want 409 busy", err)
				}
				if !strings.Contains(err.Error(), "critic_wait") {
					t.Fatalf("busy text = %q", err.Error())
				}
			}
			if len(rooms.clears) != 0 {
				t.Fatalf("a busy handoff cleared %v", rooms.clears)
			}
		})

		t.Run(role.String()+" queued depth", func(t *testing.T) {
			fq := &fakeQueue{}
			app, rooms, turns, _, _ := setupSidesFusionQueue(t, fq, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			<-turns.runs
			// Queue depth alone is busy for a role that takes one review
			// at a time; the folding role still queues behind it.
			fq.mu.Lock()
			fq.depth = 1
			fq.mu.Unlock()
			out, err := noWaitHandoff(app, role, "two")
			if role.FoldsBriefs() {
				if err != nil {
					t.Fatal(err)
				}
				fq.mu.Lock()
				n := len(fq.enqueued)
				fq.mu.Unlock()
				if out["delivery"] != "continued" || out["status"] != "running" || n == 0 {
					t.Fatalf("a folding role did not queue behind depth: out=%v enqueued=%d", out, n)
				}
			} else {
				ae := apperror.As(err)
				if err == nil || ae.StatusCode() != 409 || ae.Code() != "busy" {
					t.Fatalf("err = %v, want 409 busy", err)
				}
			}
			if len(rooms.clears) != 0 {
				t.Fatalf("a depth-busy handoff cleared %v", rooms.clears)
			}
		})
	}
}

// wait:false returns running once the brief lands; the wait tool then
// collects the same report, and on an idle side it answers the last one
// again.
func TestSideWaitDeliversTheReport(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, _, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
			wait := false
			in := HandoffInput{Message: "one", Wait: &wait}
			if role.TakesCheckpoint() {
				in.Checkpoint = "plan"
			}
			out, err := app.HandOff(t.Context(), "c_self", role, in, false)
			if err != nil {
				t.Fatal(err)
			}
			<-turns.runs
			if out["status"] != "running" || out["delivery"] != "opened" {
				t.Fatalf("wait:false out = %v", out)
			}
			tools := dservice.SideToolsOf(role)
			if next, _ := out["next"].(string); !strings.Contains(next, tools.Wait) {
				t.Fatalf("next = %q, want it to name %s", next, tools.Wait)
			}
			again, err := app.AwaitHandoff(t.Context(), "c_self", role, false)
			if err != nil {
				t.Fatal(err)
			}
			if again["status"] != "completed" {
				t.Fatalf("await = %v", again)
			}
			text, _ := again[tools.Result].(string)
			if !strings.Contains(text, "done: one") {
				t.Fatalf("%s = %q", tools.Result, text)
			}
			// Idle: the same report answers again.
			last, err := app.AwaitHandoff(t.Context(), "c_self", role, false)
			if err != nil || last["status"] != "completed" {
				t.Fatalf("idle await = %v, %v", last, err)
			}
		})
	}
}

// A wait releases for the things the lead must act on; every release's
// next names only tools the role has — never the other side's, never an
// empty name.
func TestSideWaitReleases(t *testing.T) {
	for _, role := range enum.SideRoles() {
		tools := dservice.SideToolsOf(role)
		other := enum.RoomSidekick
		if role == enum.RoomSidekick {
			other = enum.RoomCritic
		}
		otherTools := dservice.SideToolsOf(other)

		t.Run(role.String()+" new input", func(t *testing.T) {
			app, _, turns, sides, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			done := make(chan struct {
				out map[string]any
				err error
			}, 1)
			go func() {
				out, err := app.AwaitHandoff(context.Background(), "c_self", role, false)
				done <- struct {
					out map[string]any
					err error
				}{out, err}
			}()
			// The wait seeds its arrival mark on entry: the input must
			// land after that, not before the call parks.
			time.Sleep(400 * time.Millisecond)
			sides.arriveInput("c_self", valueobject.UserInput{Text: "owner note"}, "queued")
			var got struct {
				out map[string]any
				err error
			}
			select {
			case got = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the wait never released on the new input")
			}
			if got.err != nil {
				t.Fatal(got.err)
			}
			if got.out["released"] != "new_input" || got.out["status"] != "running" {
				t.Fatalf("release = %v", got.out)
			}
			next, _ := got.out["next"].(string)
			for _, banned := range []string{otherTools.Handoff, otherTools.Wait, otherTools.Stop, otherTools.Answer} {
				if banned != "" && strings.Contains(next, banned) {
					t.Fatalf("next names the other side's tool %s: %q", banned, next)
				}
			}
			if tools.Wait != "" && !strings.Contains(next, tools.Wait) {
				t.Fatalf("next = %q, want it to name %s", next, tools.Wait)
			}
		})

		t.Run(role.String()+" permission", func(t *testing.T) {
			app, rooms, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			req, err := valueobject.NewApprovalRequest("apr_1", "call-1", "Run tests", "", enum.ToolActionExecute,
				[]valueobject.ApprovalOption{{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct {
				out map[string]any
				err error
			}, 1)
			go func() {
				out, err := app.AwaitHandoff(context.Background(), "c_self", role, false)
				done <- struct {
					out map[string]any
					err error
				}{out, err}
			}()
			// A permission already pending when the wait starts is the
			// owner's earlier ask, not this wait's release: stage it once
			// the wait has parked.
			time.Sleep(400 * time.Millisecond)
			rooms.mu.Lock()
			rooms.approvals = map[string][]valueobject.ApprovalRequest{first.conv: {req}}
			rooms.mu.Unlock()
			var got struct {
				out map[string]any
				err error
			}
			select {
			case got = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the wait never released on the permission")
			}
			if got.err != nil {
				t.Fatal(got.err)
			}
			out := got.out
			if out["released"] != "waiting_on_owner" {
				t.Fatalf("release = %v", out)
			}
			next, _ := out["next"].(string)
			if !strings.Contains(next, role.String()) {
				t.Fatalf("next = %q, want the %s noun", next, role)
			}
		})

		t.Run(role.String()+" question", func(t *testing.T) {
			app, rooms, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
			if _, err := sideHandoff(app, role, "one"); err != nil {
				t.Fatal(err)
			}
			first := <-turns.runs
			turns.setBusy(first.conv)
			rooms.mu.Lock()
			rooms.questions = map[string][]valueobject.Elicitation{first.conv: {sidekickQuestion(t, "eli_1")}}
			rooms.mu.Unlock()
			done := make(chan struct {
				out map[string]any
				err error
			}, 1)
			go func() {
				out, err := app.AwaitHandoff(context.Background(), "c_self", role, false)
				done <- struct {
					out map[string]any
					err error
				}{out, err}
			}()
			var got struct {
				out map[string]any
				err error
			}
			select {
			case got = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the wait never released on the question")
			}
			if got.err != nil {
				t.Fatal(got.err)
			}
			out := got.out
			if out["released"] != "waiting_on_question" {
				t.Fatalf("release = %v", out)
			}
			if _, ok := out["question"]; !ok {
				t.Fatalf("no question in %v", out)
			}
			next, _ := out["next"].(string)
			// Every side role has an answer tool (#547): the release names
			// the role's own and never the other side's.
			if !strings.Contains(next, tools.Answer) {
				t.Fatalf("next = %q, want it to name %s", next, tools.Answer)
			}
			if strings.Contains(next, otherTools.Answer) {
				t.Fatalf("next names the other side's answer tool %s: %q", otherTools.Answer, next)
			}
		})
	}
}

// The critic's room mode decides whether a brief empties the thread first:
// new clears once before the brief lands — acknowledging the previous
// completion the clear removes — and the brief arrives as first; reuse
// keeps the history and the brief continues it. The sidekick never
// clears, under either setting, and a failed clear queues nothing.
func TestSideClearCases(t *testing.T) {
	t.Run("critic new clears a used room", func(t *testing.T) {
		app, rooms, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
		if _, err := sideHandoff(app, enum.RoomCritic, "review one"); err != nil {
			t.Fatal(err)
		}
		first := <-turns.runs
		info := sideRoomOf(t, rooms, enum.RoomCritic)
		if info.MessageCount == 0 {
			t.Fatal("the fixture's first handoff left the room empty")
		}
		// The last finished turn's completion is what the clear removes:
		// the handoff must acknowledge it before the room empties.
		turns.finished = map[string]valueobject.TurnFact{first.conv: {HandoffTurnID: "t_prev"}}
		var reads [][]dservice.Completion
		app.UseSideCompletions(func(string, dservice.Completion) {},
			func(_ string, cs []dservice.Completion) { reads = append(reads, cs) })

		if _, err := sideHandoff(app, enum.RoomCritic, "review two"); err != nil {
			t.Fatal(err)
		}
		second := <-turns.runs
		if len(rooms.clears) != 1 || rooms.clears[0] != first.conv {
			t.Fatalf("clears = %v, want one clear of %s", rooms.clears, first.conv)
		}
		if second.conv != first.conv {
			t.Fatalf("the cleared room changed id: %s then %s", first.conv, second.conv)
		}
		if second.opts.Handoff == nil || second.opts.Handoff.Kind != enum.HandoffFirst {
			t.Fatalf("handoff = %+v, want kind first after the clear", second.opts.Handoff)
		}
		found := false
		for _, cs := range reads {
			for _, c := range cs {
				if c.Source == enum.RoomCritic.String() && c.ID == first.conv && c.Occurrence == "turn:t_prev" {
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("the previous completion was not acknowledged: %v", reads)
		}
	})

	t.Run("critic new on an empty room clears nothing", func(t *testing.T) {
		app, rooms, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
		// A prepared-but-never-run room holds no messages: the first real
		// brief is already first, so there is nothing to clear.
		if _, err := sideHandoff(app, enum.RoomCritic, "review one"); err != nil {
			t.Fatal(err)
		}
		<-turns.runs
		// Simulate the owner's own /clear: the room exists, empty.
		rooms.mu.Lock()
		for i := range rooms.infos {
			if rooms.infos[i].Role() == enum.RoomCritic {
				rooms.infos[i].MessageCount = 0
				rooms.msgs[rooms.infos[i].ID] = nil
			}
		}
		rooms.mu.Unlock()
		if _, err := sideHandoff(app, enum.RoomCritic, "review two"); err != nil {
			t.Fatal(err)
		}
		second := <-turns.runs
		if len(rooms.clears) != 0 {
			t.Fatalf("clears = %v on an empty room", rooms.clears)
		}
		if second.opts.Handoff == nil || second.opts.Handoff.Kind != enum.HandoffFirst {
			t.Fatalf("handoff = %+v, want kind first", second.opts.Handoff)
		}
	})

	t.Run("critic reuse keeps the thread", func(t *testing.T) {
		app, rooms, turns, _, f := setupSidesFusion(t, &fakeSteers{})
		if err := f.SetCriticRoom(enum.CriticRoomReuse); err != nil {
			t.Fatal(err)
		}
		if _, err := sideHandoff(app, enum.RoomCritic, "review one"); err != nil {
			t.Fatal(err)
		}
		first := <-turns.runs
		if _, err := sideHandoff(app, enum.RoomCritic, "review two"); err != nil {
			t.Fatal(err)
		}
		second := <-turns.runs
		if len(rooms.clears) != 0 {
			t.Fatalf("clears = %v under reuse", rooms.clears)
		}
		if second.conv != first.conv {
			t.Fatalf("the room changed id: %s then %s", first.conv, second.conv)
		}
		if second.opts.Handoff == nil || second.opts.Handoff.Kind != enum.HandoffNext {
			t.Fatalf("handoff = %+v, want kind next under reuse", second.opts.Handoff)
		}
	})

	t.Run("a failed clear queues nothing", func(t *testing.T) {
		app, rooms, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
		if _, err := sideHandoff(app, enum.RoomCritic, "review one"); err != nil {
			t.Fatal(err)
		}
		<-turns.runs
		rooms.mu.Lock()
		rooms.clearErr = errors.New("disk full")
		rooms.mu.Unlock()
		if _, err := sideHandoff(app, enum.RoomCritic, "review two"); err == nil {
			t.Fatal("the handoff succeeded over a failed clear")
		}
		select {
		case r := <-turns.runs:
			t.Fatalf("a turn started after the failed clear: %+v", r)
		case <-time.After(200 * time.Millisecond):
		}
		if len(rooms.clears) != 0 {
			t.Fatalf("clears = %v", rooms.clears)
		}
	})

	t.Run("the sidekick never clears", func(t *testing.T) {
		for _, room := range []enum.CriticRoom{enum.CriticRoomNew, enum.CriticRoomReuse} {
			app, rooms, turns, _, f := setupSidesFusion(t, &fakeSteers{})
			if err := f.SetCriticRoom(room); err != nil {
				t.Fatal(err)
			}
			if _, err := sideHandoff(app, enum.RoomSidekick, "work one"); err != nil {
				t.Fatal(err)
			}
			<-turns.runs
			if _, err := sideHandoff(app, enum.RoomSidekick, "work two"); err != nil {
				t.Fatal(err)
			}
			second := <-turns.runs
			if len(rooms.clears) != 0 {
				t.Fatalf("criticRoom %s: clears = %v for the sidekick", room, rooms.clears)
			}
			if second.opts.Handoff == nil || second.opts.Handoff.Kind != enum.HandoffNext {
				t.Fatalf("criticRoom %s: handoff = %+v, want kind next", room, second.opts.Handoff)
			}
		}
	})
}

// A review queued a moment ago has no live turn and no queue depth for an
// instant. The room's worker still knows about it: the next request is
// refused instead of clearing the room under it.
func TestCriticRefusesWhileTheWorkerHoldsAReview(t *testing.T) {
	app, rooms, turns, sides, f := setupSidesFusion(t, &fakeSteers{})
	if _, err := sideHandoff(app, enum.RoomCritic, "review one"); err != nil {
		t.Fatal(err)
	}
	first := <-turns.runs
	sides.busy = func(id string) bool { return id == first.conv }
	app.UseFusions(fakeFusions{f: f}, sides)
	if turns.Busy(first.conv) {
		t.Fatal("the fixture's turn is still live; the gap is not staged")
	}
	_, err := noWaitHandoff(app, enum.RoomCritic, "review two")
	if ae := apperror.As(err); err == nil || ae.StatusCode() != 409 || ae.Code() != "busy" {
		t.Fatalf("err = %v, want 409 busy", err)
	}
	if len(rooms.clears) != 0 {
		t.Fatalf("cleared %v under a held review", rooms.clears)
	}
}

// Work that failed or was stopped says so, with text or without: error is
// the turn's public reason, and next is what the role's lead does about it.
func TestSideLostWork(t *testing.T) {
	for _, role := range enum.SideRoles() {
		for _, tc := range []struct {
			name, terminal, status string
			failure                *valueobject.TurnFailure
			silent                 bool
		}{
			{name: "failed with text", terminal: "failed", status: "failed", failure: &valueobject.TurnFailure{Status: 502, Message: "the provider is down"}},
			{name: "failed without text", terminal: "failed", status: "failed", failure: &valueobject.TurnFailure{Status: 502, Message: "the provider is down"}, silent: true},
			{name: "stopped without text", terminal: "interrupted", status: "stopped", silent: true},
		} {
			t.Run(role.String()+" "+tc.name, func(t *testing.T) {
				app, rooms, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
				if _, err := sideHandoff(app, role, "one"); err != nil {
					t.Fatal(err)
				}
				conv := (<-turns.runs).conv
				rooms.mu.Lock()
				for i := range rooms.infos {
					if rooms.infos[i].ID == conv {
						rooms.infos[i].Terminal, rooms.infos[i].Failure = tc.terminal, tc.failure
					}
				}
				if tc.silent {
					rooms.msgs[conv] = rooms.msgs[conv][:1]
				}
				rooms.mu.Unlock()

				out, err := app.AwaitHandoff(t.Context(), "c_self", role, false)
				if err != nil {
					t.Fatal(err)
				}
				if out["status"] != tc.status {
					t.Fatalf("status = %v, want %s", out["status"], tc.status)
				}
				if tc.failure != nil && out["error"] != tc.failure.Message {
					t.Fatalf("error = %v, want the turn's reason", out["error"])
				}
				if _, set := out["error"]; set && tc.failure == nil {
					t.Fatalf("a stop carries error %v", out["error"])
				}
				tools := dservice.SideToolsOf(role)
				if next, _ := out["next"].(string); next != tools.Missed {
					t.Fatalf("next = %q, want %q", next, tools.Missed)
				}
				if text, _ := out[tools.Result].(string); text == "" {
					t.Fatalf("no %s in %v", tools.Result, out)
				}
			})
		}
	}
}

// Every call asks the fusion first: a fusion that lost its critic refuses
// the critic's tools even while the old room is still attached.
func TestSideTheFusionLost(t *testing.T) {
	app, rooms, turns, _, f := setupSidesFusion(t, &fakeSteers{})
	if _, err := sideHandoff(app, enum.RoomCritic, "review one"); err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	sideRoomOf(t, rooms, enum.RoomCritic)
	f.SetCritic(valueobject.FusionSide{})
	_, handErr := sideHandoff(app, enum.RoomCritic, "review two")
	_, waitErr := app.AwaitHandoff(t.Context(), "c_self", enum.RoomCritic, false)
	for name, err := range map[string]error{"critic": handErr, "critic_wait": waitErr} {
		if err == nil || apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), "this fusion has no critic") {
			t.Fatalf("%s = %v, want 400 naming the missing critic", name, err)
		}
	}
}

// Agents run on this computer only, so a lead on another machine cannot
// reach an agent side; no room is opened for the refused brief.
func TestSideAgentNeedsALocalLead(t *testing.T) {
	for _, role := range enum.SideRoles() {
		t.Run(role.String(), func(t *testing.T) {
			app, rooms, _, _, f := setupSidesFusion(t, &fakeSteers{})
			agent, _ := valueobject.NewAgentBinding("codex", "gpt-x")
			side, _ := valueobject.NewFusionSide(agent, "", nil)
			f.SetCritic(side)
			rooms.mu.Lock()
			rooms.infos[0].Environment = enum.EnvironmentSSH
			before := len(rooms.infos)
			rooms.mu.Unlock()
			_, err := sideHandoff(app, role, "one")
			if err == nil || apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "the "+role.String()+" is an agent") {
				t.Fatalf("err = %v, want 409 naming the side", err)
			}
			rooms.mu.Lock()
			defer rooms.mu.Unlock()
			if len(rooms.infos) != before {
				t.Fatal("a refused handoff opened a room")
			}
		})
	}
}

// The checkpoint is the critic's alone: required there, refused when
// malformed, ignored by a role that folds briefs.
func TestSideCheckpointRules(t *testing.T) {
	app, _, turns, _, _ := setupSidesFusion(t, &fakeSteers{})

	// A critic handoff without one is refused before any room opens.
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomCritic,
		HandoffInput{Message: "review"}, false); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("critic without checkpoint = %v, want 400", err)
	}
	if _, err := app.HandOff(t.Context(), "c_self", enum.RoomCritic,
		HandoffInput{Message: "review", Checkpoint: "middle"}, false); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("critic with a bad checkpoint = %v, want 400", err)
	}

	// The sidekick ignores the field entirely: no checkpoint is stored.
	out, err := app.HandOff(t.Context(), "c_self", enum.RoomSidekick,
		HandoffInput{Message: "work", Checkpoint: "plan"}, false)
	if err != nil {
		t.Fatal(err)
	}
	<-turns.runs
	if _, ok := out["checkpoint"]; ok {
		t.Fatalf("a folding role answered a checkpoint: %v", out)
	}
}

// A wait, a stop, or an answer the role does not have is refused as an
// unknown tool — the critic has no stop, and a room that is no side has
// none of the four. A tool the role does have but whose room is not open
// yet gets the role's own refusal text.
func TestSideToolsTheRoleLacks(t *testing.T) {
	app, _, _, _, _ := setupSidesFusion(t, &fakeSteers{})
	ctx := t.Context()

	if _, err := app.StopHandoff(ctx, "c_self", enum.RoomCritic); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("critic stop = %v, want 400", err)
	}
	// The critic answers questions on the shared path (#547): with no
	// critic room open yet the call reaches the same no-room refusal its
	// wait gets.
	if _, err := app.AnswerSide(ctx, "c_self", enum.RoomCritic, AnswerInput{ID: "eli_1", Action: "accept"}); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("critic answer = %v, want 400", err)
	} else if !strings.Contains(err.Error(), "there is no critic yet") {
		t.Fatalf("critic answer text = %q, want the no-room refusal", err.Error())
	}
	// A wait with no room of the role is the role's own refusal text.
	if _, err := app.AwaitHandoff(ctx, "c_self", enum.RoomCritic, false); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("critic wait with no room = %v, want 400", err)
	} else if !strings.Contains(err.Error(), "there is no critic yet") {
		t.Fatalf("critic wait text = %q", err.Error())
	}
	if _, err := app.AwaitHandoff(ctx, "c_self", enum.RoomSidekick, false); apperror.As(err).StatusCode() != 400 {
		t.Fatalf("sidekick wait with no room = %v, want 400", err)
	} else if !strings.Contains(err.Error(), "there is no sidekick yet") {
		t.Fatalf("sidekick wait text = %q", err.Error())
	}
	// The owner's own room has no side tools at all: every call is the
	// unknown-tool refusal.
	if _, err := app.HandOff(ctx, "c_self", enum.RoomOwner, HandoffInput{Message: "x"}, false); apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("owner handoff = %v, want unknown tool", err)
	}
	if _, err := app.AwaitHandoff(ctx, "c_self", enum.RoomOwner, false); apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("owner wait = %v, want unknown tool", err)
	}
	if _, err := app.StopHandoff(ctx, "c_self", enum.RoomOwner); apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("owner stop = %v, want unknown tool", err)
	}
	if _, err := app.AnswerSide(ctx, "c_self", enum.RoomOwner, AnswerInput{ID: "eli_1", Action: "accept"}); apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("owner answer = %v, want unknown tool", err)
	}
}

// The owner's stop of a lead's turn cancels only the sides that turn
// handed work to: a critic room an earlier turn used is left working when
// this turn only reached the sidekick.
func TestSideTurnEndedStopsOnlyTheHandedRole(t *testing.T) {
	app, _, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
	ctx := t.Context()

	// An earlier turn's critic handoff ends normally: its mark is
	// forgotten, and nothing is canceled.
	if _, err := sideHandoff(app, enum.RoomCritic, "review one"); err != nil {
		t.Fatal(err)
	}
	criticFirst := <-turns.runs
	app.TurnEnded("c_self", nil)
	if got := turns.cancels(); len(got) != 0 {
		t.Fatalf("a completed turn canceled %v", got)
	}

	// This turn hands only to the sidekick; the critic room still works.
	wait := false
	in := HandoffInput{Message: "work", Wait: &wait}
	if _, err := app.HandOff(ctx, "c_self", enum.RoomSidekick, in, false); err != nil {
		t.Fatal(err)
	}
	sidekickRun := <-turns.runs
	turns.setBusy(criticFirst.conv)
	turns.setBusy(sidekickRun.conv)
	app.TurnEnded("c_self", apperror.New(408, "turn canceled", dservice.ErrInterruptedByUser))
	got := turns.cancels()
	if len(got) != 1 || got[0] != sidekickRun.conv {
		t.Fatalf("the owner's stop reached %v, want only the sidekick %s", got, sidekickRun.conv)
	}
}

// A turn that reached both sides takes both down with the owner's stop, and
// only that stop: a failure, a restart, and a dropped caller leave them.
func TestSideTurnEndedWithBothSides(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"owner stop": {apperror.New(408, "turn canceled", dservice.ErrInterruptedByUser), 2},
		"completed":  {nil, 0},
		"failed":     {apperror.New(502, "upstream", nil), 0},
		"restart":    {apperror.New(503, "restarted", dservice.ErrServerRestarted), 0},
	} {
		t.Run(name, func(t *testing.T) {
			app, _, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
			for _, role := range enum.SideRoles() {
				if _, err := sideHandoff(app, role, "one"); err != nil {
					t.Fatal(err)
				}
				<-turns.runs
			}
			app.TurnEnded("c_self", tc.err)
			if got := turns.cancels(); len(got) != tc.want {
				t.Fatalf("canceled %v, want %d sides", got, tc.want)
			}
		})
	}
}

// A side that went down with the owner's stop of its lead reports quietly,
// so the lead does not start again right after that stop. The mark covers
// that one turn: a later stop of the side alone wakes the lead as usual,
// and so does a side whose work was already over when the lead stopped.
func TestSideStoppedWithItsLeadReportsQuietly(t *testing.T) {
	stop := apperror.New(408, "turn canceled", dservice.ErrInterruptedByUser)
	for _, role := range enum.SideRoles() {
		for _, tc := range []struct {
			name     string
			working  bool
			leadStop error
			want     []bool
		}{
			{name: "stopped with the lead", working: true, leadStop: stop, want: []bool{true, false}},
			{name: "lead stopped after the side was done", leadStop: stop, want: []bool{false, false}},
			{name: "lead ended by itself", working: true, want: []bool{false, false}},
		} {
			t.Run(role.String()+"/"+tc.name, func(t *testing.T) {
				app, _, turns, _, _ := setupSidesFusion(t, &fakeSteers{})
				rec := &completionCapture{}
				app.UseSideCompletions(rec.sink, nil)
				if _, err := sideHandoff(app, role, "one"); err != nil {
					t.Fatal(err)
				}
				room := (<-turns.runs).conv
				if tc.working {
					turns.setBusy(room)
				}
				app.TurnEnded("c_self", tc.leadStop)
				for i, want := range tc.want {
					app.SideSettled(room, valueobject.TurnOrigin{}, stop,
						valueobject.TurnFact{Role: role, HandoffTurnID: fmt.Sprintf("t_%d", i)})
					got := rec.wait(t, i+1)[i]
					if got.room != "c_self" || got.c.Status != "stopped" || got.c.Quiet != want {
						t.Fatalf("report %d = %+v to %s, want stopped with quiet=%v", i, got.c, got.room, want)
					}
				}
			})
		}
	}
}
