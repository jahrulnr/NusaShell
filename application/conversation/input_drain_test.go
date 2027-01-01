package appconversation

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// acceptRecord writes a durable acceptance straight to the queue — the
// state a restart leaves behind: the record committed, the job that
// carried it gone with the old process.
func acceptRecord(t *testing.T, app *ConversationApp, convID, text string, acceptedAt time.Time) string {
	t.Helper()
	ctx := context.Background()
	gen, err := app.deps.Convs.RoomGeneration(ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	id, err := valueobject.NewID("in", "")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(appjob.InputDoc{Kind: "send"})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := entity.NewAcceptedInput(id.String(), convID, gen, "app", "", text, string(payload), nil, acceptedAt)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.deps.Inputs.Accept(ctx, rec); err != nil {
		t.Fatal(err)
	}
	return id.String()
}

// holdRoom wedges the room's worker so the drain's guarded post refuses —
// the deterministic "room is busy" a fabricated acceptance needs while a
// test sets up state no live send would leave behind. The returned func
// releases the wedge; it is idempotent and runs at cleanup regardless.
func holdRoom(t *testing.T, app *ConversationApp, convID string) func() {
	t.Helper()
	hold := newWedgeJob()
	app.post(convID, hold)
	select {
	case <-hold.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the holding job never started")
	}
	var once sync.Once
	release := func() { once.Do(func() { close(hold.release) }) }
	t.Cleanup(release)
	return release
}

func recordStatus(t *testing.T, app *ConversationApp, inputID string) enum.InputStatus {
	t.Helper()
	rec, err := app.deps.Inputs.Get(context.Background(), inputID)
	if err != nil {
		t.Fatal(err)
	}
	return rec.Status()
}

// The boot drain is the restart promise: records committed before the
// process died run FIFO once their room is idle, each becoming the
// canonical line carrying its inputId.
func TestInputSweepDrainsFIFOAfterRestart(t *testing.T) {
	dir := t.TempDir()
	app, _, _ := durableFixtureAt(t, dir, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_fifo", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	release := holdRoom(t, app, "c_fifo")
	first := acceptRecord(t, app, "c_fifo", "first survivor", time.Now())
	second := acceptRecord(t, app, "c_fifo", "second survivor", time.Now())

	restarted, _, _ := durableFixtureAt(t, dir, okHandler)
	restarted.InputSweep(ctx)

	for _, id := range []string{first, second} {
		waitForWithin(t, 20*time.Second, "acceptance "+id+" persisting", func() bool {
			return recordStatus(t, restarted, id) == enum.InputStatusPersisted
		})
	}
	// FIFO: the first acceptance's line precedes the second's in history.
	conv, err := restarted.deps.Convs.Load(ctx, "c_fifo")
	if err != nil {
		t.Fatal(err)
	}
	pos := map[string]int{}
	for i, m := range conv.Messages() {
		if id := m.InputID(); id != "" {
			pos[id] = i
		}
	}
	if pos[first] == 0 || pos[second] == 0 || pos[first] > pos[second] {
		t.Fatalf("line order first=%d second=%d, want first before second", pos[first], pos[second])
	}
	release()
}

// The drain and the ADR-0005 continuation never claim the same room: a
// genuinely pending continuation holds the head until it resolves, then
// the drain offers it — continuation first, input second.
func TestDrainWaitsWhileContinuationPending(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	// An interrupted room owes an automatic continuation; the busy worker
	// parks that debt as pending — the state the drain must yield to.
	seedInterruptedRoom(t, app, "c_excl", enum.InterruptCauseRestart, time.Now().Add(-time.Minute), "reply")
	release := holdRoom(t, app, "c_excl")
	app.ContinueSweep(ctx)

	inputID := acceptRecord(t, app, "c_excl", "waits for the continuation", time.Now())
	app.drainIfPending("c_excl")
	if depth := app.QueueDepth("c_excl"); depth != 0 {
		t.Fatalf("drain posted %d jobs under a pending continuation", depth)
	}
	if got := recordStatus(t, app, inputID); got != enum.InputStatusWaiting {
		t.Fatalf("record status = %s under a pending continuation, want waiting", got)
	}

	// The wedge lifts: the continuation claims the room, runs, resolves —
	// and only then does the idle chain offer the waiting input. The chain
	// is continuation settle → pending drop → drain → send turn, so it gets
	// a wider budget than a single turn under a loaded suite.
	release()
	waitForWithin(t, 20*time.Second, "the drained acceptance persisting", func() bool {
		return recordStatus(t, app, inputID) == enum.InputStatusPersisted
	})
	// The continuation ran first: its nudge precedes the drained line.
	conv, err := app.deps.Convs.Load(ctx, "c_excl")
	if err != nil {
		t.Fatal(err)
	}
	nudgeAt, lineAt := -1, -1
	for i, m := range conv.Messages() {
		if m.InputID() == inputID {
			lineAt = i
		}
		if m.Role() == enum.RoleUser && m.UserType() == enum.LLMUserTypeHarness {
			nudgeAt = i
		}
	}
	if nudgeAt < 0 || lineAt < 0 || nudgeAt > lineAt {
		t.Fatalf("order nudge=%d line=%d, want the continuation before the drained input", nudgeAt, lineAt)
	}
}

// §3 recovery: a claim whose line never committed returns to waiting and
// drains; a claim whose line is already in history becomes persisted and
// never re-runs.
func TestRecoverInputsResolvesOrphanedClaims(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_rec", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	release := holdRoom(t, app, "c_rec")
	orphan := acceptRecord(t, app, "c_rec", "orphaned claim", time.Now())
	ghost := acceptRecord(t, app, "c_rec", "line already stored", time.Now())

	// The ghost's canonical line exists — as if the process died between
	// the append and the persisted mark.
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "line already stored"})
	if err != nil {
		t.Fatal(err)
	}
	line.SetInputID(ghost)
	if _, err := app.deps.Convs.AppendMessage(ctx, "c_rec", line); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{orphan, ghost} {
		if _, err := app.deps.Inputs.Claim(ctx, id, "claim-restart", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	release()

	app.InputSweep(ctx)

	// The sweep recovered both claims; the orphan then drained in the
	// same pass, the ghost stayed persisted without a second turn.
	waitForWithin(t, 20*time.Second, "the orphan draining to persisted", func() bool {
		return recordStatus(t, app, orphan) == enum.InputStatusPersisted
	})
	if got := recordStatus(t, app, ghost); got != enum.InputStatusPersisted {
		t.Fatalf("ghost record = %s, want persisted without re-running", got)
	}
	// The ghost never became a second turn: exactly one line carries it.
	if rows := userRowsWithText(t, app, "c_rec", "line already stored"); len(rows) != 1 {
		t.Fatalf("ghost lines = %d, want the one stored before the restart", len(rows))
	}
}

// Delete purges the room generation's open records with the room.
func TestDeletePurgesWaitingInputs(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_del", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	release := holdRoom(t, app, "c_del")
	inputID := acceptRecord(t, app, "c_del", "doomed words", time.Now())

	done := make(chan error, 1)
	go func() { done <- app.Delete(ctx, "c_del") }()
	release() // the wedge's Interrupt is a no-op; let it finish so Delete runs
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := app.deps.Inputs.Get(ctx, inputID); err == nil {
		t.Fatal("a deleted room's acceptance survived the purge")
	}
}

// §5: an acceptance older than the hold rule flips to held at the drain's
// own evaluation, blocks the room head, and runs only when the owner
// resumes it.
func TestHeldHeadBlocksDrainUntilResume(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_hold", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	release := holdRoom(t, app, "c_hold")
	stale := acceptRecord(t, app, "c_hold", "waited twelve hours", time.Now().Add(-13*time.Hour))
	fresh := acceptRecord(t, app, "c_hold", "fresh behind it", time.Now())

	// The sweep's own hold evaluation flips the stale head; the held head
	// then blocks the room — nothing behind it may pass.
	app.InputSweep(ctx)

	if got := recordStatus(t, app, stale); got != enum.InputStatusHeld {
		t.Fatalf("stale record = %s, want held", got)
	}
	if got := recordStatus(t, app, fresh); got != enum.InputStatusWaiting {
		t.Fatalf("fresh record = %s, want waiting behind the held head", got)
	}
	if depth := app.QueueDepth("c_hold"); depth != 0 {
		t.Fatalf("the held head let %d jobs through", depth)
	}
	release()

	if err := app.deps.Inputs.Resume(ctx, stale); err != nil {
		t.Fatal(err)
	}
	app.drainIfPending("c_hold")
	for _, id := range []string{stale, fresh} {
		waitForWithin(t, 20*time.Second, "acceptance "+id+" persisting after resume", func() bool {
			return recordStatus(t, app, id) == enum.InputStatusPersisted
		})
	}
}

// An acceptance that has to wait offers the drain itself (#71). The room
// here is idle with older records already waiting and no worker left to
// announce another idle moment — exactly the state a stall leaves — so the
// third input's own offer is the only thing that can deliver the queue.
func TestAnAcceptanceThatWaitsOffersTheDrain(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_offer", "gw1", "m1", "seed", nil, webSend(), nil); err != nil {
		t.Fatal(err)
	}
	// The seed turn must be over and its idle moment gone: a record accepted
	// after that moment is what a stall is made of.
	waitForWithin(t, 10*time.Second, "the seed turn and its idle moment finishing", func() bool {
		app.mu.Lock()
		w := app.workers["c_offer"]
		app.mu.Unlock()
		return !app.running("c_offer") && app.QueueDepth("c_offer") == 0 && (w == nil || w.Idle())
	})
	first := acceptRecord(t, app, "c_offer", "first waiting", time.Now())
	second := acceptRecord(t, app, "c_offer", "second waiting", time.Now())

	res, err := app.Send(ctx, "c_offer", "gw1", "m1", "third", nil, webSend(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Queued {
		t.Fatalf("the third input ran instead of waiting behind two records: %+v", res)
	}
	for _, id := range []string{first, second, res.InputID} {
		waitForWithin(t, 15*time.Second, "acceptance "+id+" persisting", func() bool {
			return recordStatus(t, app, id) == enum.InputStatusPersisted
		})
	}
	conv, err := app.deps.Convs.Load(ctx, "c_offer")
	if err != nil {
		t.Fatal(err)
	}
	pos := map[string]int{}
	for i, m := range conv.Messages() {
		if id := m.InputID(); id != "" {
			pos[id] = i
		}
	}
	for _, id := range []string{first, second, res.InputID} {
		if _, ok := pos[id]; !ok {
			t.Fatalf("a waiting input produced no line: %v", pos)
		}
	}
	if !(pos[first] < pos[second] && pos[second] < pos[res.InputID]) {
		t.Fatalf("line order = %v, want the acceptances in FIFO order", pos)
	}
}

// A room going idle between a submission's acceptance commit and its own
// post leaves the record to that submission; one that never posts makes the
// offer it turned away, so the record is not stranded.
func TestReservedDrainLeavesTheRecordToItsSubmission(t *testing.T) {
	app, _, _ := durableFixtureAt(t, t.TempDir(), okHandler)
	if _, err := app.Send(t.Context(), "c_reserve", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	settle := app.reserveDrain("c_reserve")
	id := acceptRecord(t, app, "c_reserve", "still posting", time.Now())
	app.drainIfPending("c_reserve")
	app.mu.Lock()
	offered := app.drainOffered["c_reserve"]
	app.mu.Unlock()
	if offered != nil {
		t.Fatal("the drain offered a record whose submission was still posting")
	}
	if got := recordStatus(t, app, id); got != enum.InputStatusWaiting {
		t.Fatalf("reserved record = %s, want waiting", got)
	}
	settle(false)
	settle(true)
	waitInputState(t, app, id, enum.InputStatusPersisted, "")
}

// A steer acceptance whose turn died before its fold is still the
// room's queue entry across a restart: the sweep claims and delivers it
// once, under the original id — the same promise every waiting
// acceptance keeps (ADR-0006 §3).
func TestOrphanedSteerRecordDrainsOnceAfterRestart(t *testing.T) {
	dir := t.TempDir()
	app, _, _ := durableFixtureAt(t, dir, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_sterd", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	// Same dead-process restart as the channel replay below: a live first
	// app's idle drain would race the sweep on the shared store, so the
	// process is gone before the acceptance is committed — the record the
	// new process finds is the dead one's.
	if err := app.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	gen, err := app.deps.Convs.RoomGeneration(ctx, "c_sterd")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(appjob.SteerInputPayload(&valueobject.UserInput{Text: "orphaned steer words", InputID: "in_orphan"}))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := entity.NewAcceptedInput("in_orphan", "c_sterd", gen, "app", "turn-dead", "orphaned steer words", string(payload), nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.deps.Inputs.Accept(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if got := recordStatus(t, app, "in_orphan"); got != enum.InputStatusWaiting {
		t.Fatalf("committed record = %s, want waiting", got)
	}

	restarted, _, _ := durableFixtureAt(t, dir, okHandler)
	restarted.InputSweep(ctx)

	waitForWithin(t, 20*time.Second, "the orphaned steer persisting after restart", func() bool {
		got, err := restarted.deps.Inputs.Get(ctx, "in_orphan")
		return err == nil && got.Status() == enum.InputStatusPersisted
	})
	rows := userRowsWithText(t, restarted, "c_sterd", "orphaned steer words")
	if len(rows) != 1 || rows[0].InputID() != "in_orphan" {
		t.Fatalf("orphaned steer lines = %+v, want exactly one carrying in_orphan", rows)
	}
	if got := recordStatus(t, restarted, "in_orphan"); got != enum.InputStatusPersisted {
		t.Fatalf("record = %s, want persisted", got)
	}
}

// The channel replay's other half across a restart: the stored chat
// source rebuilds the channel origin, so the turn that delivers the
// acceptance opens as a channel turn with the original sender's identity
// — never an owner turn.
func TestChannelSteerReplayRestoresOriginAfterRestart(t *testing.T) {
	dir := t.TempDir()
	app, _, _ := durableFixtureAt(t, dir, okHandler)
	ctx := t.Context()
	if _, err := app.Send(ctx, "c_chand", "gw1", "m1", "seed", nil, appjob.SendOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	// The restart is a dead process, not a second live app: while app1's
	// workers run, its idle drain can claim the acceptance this test is
	// about to commit — its nil Contacts refuses the channel replay and
	// holds the record before the new process ever sweeps. The process is
	// gone before the acceptance commits, so the record the new process
	// finds is the dead one's.
	if err := app.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	chat := &valueobject.ChatSource{
		Channel: "telegram",
		Actor: &valueobject.ChannelActor{
			ChatID:     "-100456",
			Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "u2"}},
		},
		Sender: "U Two",
	}
	gen, err := app.deps.Convs.RoomGeneration(ctx, "c_chand")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(appjob.SteerInputPayload(&valueobject.UserInput{
		Text: "channel words after restart", InputID: "in_chanr", Chat: chat, Origin: enum.TurnOriginChannel,
	}))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := entity.NewAcceptedInput("in_chanr", "c_chand", gen, "app", "turn-dead", "channel words after restart", string(payload), nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.deps.Inputs.Accept(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if got := recordStatus(t, app, "in_chanr"); got != enum.InputStatusWaiting {
		t.Fatalf("committed record = %s, want waiting", got)
	}

	restarted, _, _ := durableFixtureAt(t, dir, okHandler)
	contacts := &tightenedContacts{}
	contacts.allow.Store(true)
	WithContacts(contacts)(restarted)
	capture := &turnOriginCapture{}
	restarted.deps.TurnSurface = capture
	restarted.InputSweep(ctx)

	waitForWithin(t, 20*time.Second, "the channel steer persisting after restart", func() bool {
		got, err := restarted.deps.Inputs.Get(ctx, "in_chanr")
		return err == nil && got.Status() == enum.InputStatusPersisted
	})

	want := valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"}
	var opened []valueobject.TurnOrigin
	for _, o := range capture.origins() {
		if o.Kind == enum.TurnOriginChannel {
			opened = append(opened, o)
		}
	}
	if len(opened) != 1 || opened[0] != want {
		t.Fatalf("channel turn origins after restart = %+v, want exactly one %v", opened, want)
	}

	rows := userRowsWithText(t, restarted, "c_chand", "channel words after restart")
	if len(rows) != 1 {
		t.Fatalf("channel steer lines = %d, want exactly one", len(rows))
	}
	line := rows[0]
	if line.InputID() != "in_chanr" || line.Origin() != enum.TurnOriginChannel {
		t.Fatalf("line inputId=%q origin=%q, want in_chanr channel", line.InputID(), line.Origin())
	}
	got := line.Chat()
	if !got.Set() || got.Channel != "telegram" || got.Actor == nil ||
		len(got.Actor.Identities) != 1 || got.Actor.Identities[0].ExternalID != "u2" || got.Sender != "U Two" {
		t.Fatalf("line chat = %+v, want the original telegram sender", got)
	}
}
