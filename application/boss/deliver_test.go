package appboss

import (
	"context"
	"strings"
	"testing"
	"time"

	wsconversation "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// appendEventTurn adds an event line and its reply to a room the way a
// finished event turn leaves them, and returns the fact its job published.
func appendEventTurn(t *testing.T, r *rig, convID string, ev valueobject.SystemEvent, reply string) (valueobject.TurnFact, *entity.Message) {
	t.Helper()
	conv := r.rooms.convs[convID]
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	if err != nil {
		t.Fatal(err)
	}
	line.SetUserType(enum.LLMUserTypeEvent)
	line.SetEvent(ev)
	conv.Append(line)
	ans, err := entity.NewMessage(enum.RoleAssistant, reply)
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(ans)
	return eventFact(line, &ans), &ans
}

// Phase 2, item 1 — and item 5 with it: with the store lock held, the hook
// decides in memory and returns in microseconds; it makes no repository
// call, incident included. B-149's harness was a manual ext4 measurement,
// not a committed test, so this is the held-lock rig: fakeRooms.mu is the
// store lock every repository method takes.
func TestTurnFinishedNeverWaitsOnTheStoreLock(t *testing.T) {
	r := newRig(t, link(t))
	room := otherRoom(t, r)
	resident := r.app.ConversationID()
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	// One below the threshold, so the held-lock call crosses it and queues
	// the incident — the heaviest hook path.
	for i := 1; i < threadFailingAfter; i++ {
		r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), providerFact())
	}
	eventOrigin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "disk"}
	fact, _ := appendEventTurn(t, r, resident, valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Disk full"), "the disk is almost full")

	r.rooms.mu.Lock()
	defer r.rooms.mu.Unlock()
	before := r.rooms.calls.Load()
	linksBefore := r.links.calls.Load()

	start := time.Now()
	r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), providerFact())
	incidentFor := time.Since(start)
	start = time.Now()
	r.app.TurnFinished(resident, "send", eventOrigin, true, nil, fact)
	outcomeFor := time.Since(start)
	start = time.Now()
	lost := providerFact()
	lost.FactsLost = true
	r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), lost)
	lostFor := time.Since(start)

	for name, d := range map[string]time.Duration{"incident": incidentFor, "outcome": outcomeFor, "fact-lost": lostFor} {
		if d >= 5*time.Millisecond {
			t.Fatalf("TurnFinished (%s) took %v under the held store lock; want < 5ms", name, d)
		}
	}
	if n := r.rooms.calls.Load() - before; n != 0 {
		t.Fatalf("TurnFinished made %d repository calls under the held lock; want zero", n)
	}
	if n := r.links.calls.Load() - linksBefore; n != 0 {
		t.Fatalf("TurnFinished made %d chats calls; want zero", n)
	}
}

// Phase 2, item 2 — StopTurns with the same lock held and an incident
// queued returns well inside turnGrace: the ordered hook only enqueues, so
// the settle cannot be held by the store.
func TestStopTurnsReturnsInsideBudgetWithHeldLock(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	hub := wsconversation.NewHub(ctx, nil)
	t.Cleanup(hub.Shutdown)
	hub.OnFinishedInOrder(r.app.TurnFinished)
	auto := valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}

	r.rooms.mu.Lock()
	for range threadFailingAfter {
		_, seal, turnID := hub.Open(room, "send", auto)
		if !hub.PublishTurnFact(turnID, providerFact()) {
			t.Fatal("the hub refused the turn's fact")
		}
		seal(true, apperror.New(401, "invalid api key", nil))
	}
	start := time.Now()
	hub.StopTurns()
	elapsed := time.Since(start)
	r.rooms.mu.Unlock()
	if elapsed > 300*time.Millisecond {
		t.Fatalf("StopTurns took %v with the store lock held; want ≤ 300ms", elapsed)
	}
	r.deliver()
	select {
	case opts := <-r.runner.runs:
		if ev := opts.AcceptedRecord.Event(); ev.Key != "runtime.failing.provider.p" {
			t.Fatalf("event = %+v; want the queued incident", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("the incident queued before shutdown never delivered")
	}
}

// Phase 2, items 3 and 4 — the queued incident is delivered once, after the
// lock is released, in FIFO order, and its sample comes from the fact: two
// rooms' streaks crossing back to back arrive pa-then-pb, each body naming
// its own fact's title, never a re-read of the room.
func TestQueuedIncidentsDeliverOnceInFIFOOrder(t *testing.T) {
	r := newRig(t)
	roomA, roomB := otherRoom(t, r), otherRoom(t, r)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	factA := providerFact()
	factA.ProviderID, factA.Title = "pa", "Room A's own title"
	factB := providerFact()
	factB.ProviderID, factB.Title = "pb", "Room B's own title"

	r.rooms.mu.Lock()
	for range threadFailingAfter {
		r.app.TurnFinished(roomA, "send", origin, true, apperror.New(401, "invalid api key", nil), factA)
	}
	r.rooms.mu.Unlock()
	for range threadFailingAfter {
		r.app.TurnFinished(roomB, "send", origin, true, apperror.New(401, "invalid api key", nil), factB)
	}
	if len(r.runner.runs) != 0 {
		t.Fatal("an incident was delivered while the store lock was still deciding")
	}
	r.deliver()
	// AcceptEvent runs synchronously inside Deliver, so the inbox's record
	// is the drain's true order — the runner's turn starts are Deliver's
	// own goroutines and were never ordered against each other.
	var accepted []string
	for _, ev := range r.inbox.accepted {
		accepted = append(accepted, ev.Key)
	}
	wantKeys := []string{"runtime.failing.provider.pa", "runtime.failing.provider.pb"}
	if len(accepted) != 2 || accepted[0] != wantKeys[0] || accepted[1] != wantKeys[1] {
		t.Fatalf("drain order = %v; want FIFO %v", accepted, wantKeys)
	}
	wantTitles := map[string]string{"runtime.failing.provider.pa": "Room A's own title", "runtime.failing.provider.pb": "Room B's own title"}
	seen := map[string]bool{}
	for range 2 {
		select {
		case opts := <-r.runner.runs:
			key := opts.AcceptedRecord.Event().Key
			seen[key] = true
			if body := opts.AcceptedRecord.Content(); !strings.Contains(body, wantTitles[key]) {
				t.Fatalf("incident %s body lacks the fact's title %q:\n%s", key, wantTitles[key], body)
			}
		case <-time.After(time.Second):
			t.Fatal("a queued incident never reached NusaBoss")
		}
	}
	if !seen[wantKeys[0]] || !seen[wantKeys[1]] {
		t.Fatalf("delivered incidents = %v; want both, once", seen)
	}
	r.deliver()
	if len(r.runner.runs) != 0 || r.app.deliverDepth() != 0 {
		t.Fatal("a second drain delivered an incident twice")
	}
}

// Phase 3 plus the final acceptance — TurnFinished makes zero repository
// calls on every path, the incident included; the worker then runs the
// event outcome with the fact's event and reply. Event replies alert the
// desktop only — they deliberately never report themselves to chats — so
// the worker's chats reads for this path are zero too; the alert fires
// once, which is the report that remains.
func TestTurnFinishedLeavesEveryReadToTheWorker(t *testing.T) {
	r := newRig(t, link(t))
	resident := r.app.ConversationID()
	room := otherRoom(t, r)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	eventOrigin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "disk"}

	fact, _ := appendEventTurn(t, r, resident, valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Disk full"), "the disk is almost full; free some space")
	lost := providerFact()
	lost.FactsLost = true

	roomsBefore, linksBefore := r.rooms.calls.Load(), r.links.calls.Load()
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), providerFact())
	}
	r.app.TurnFinished(resident, "send", eventOrigin, true, nil, fact)
	r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), lost)

	if n := r.rooms.calls.Load() - roomsBefore; n != 0 {
		t.Fatalf("TurnFinished made %d rooms calls; want zero", n)
	}
	if n := r.links.calls.Load() - linksBefore; n != 0 {
		t.Fatalf("TurnFinished made %d chats calls; want zero", n)
	}

	r.deliver()
	// Event replies alert only — no chats read, no delivery record — so
	// the worker's chats calls for this path are zero, same as the hook's.
	if n := r.links.calls.Load() - linksBefore; n != 0 {
		t.Fatalf("worker made %d chats calls for event turns; want zero (alert-only by design)", n)
	}
	if len(r.alerts.reports) != 1 || !r.alerts.reports[0] {
		t.Fatalf("alerts = %v; want the one urgent report", r.alerts.reports)
	}
	// The incidents reached NusaBoss as turns, in drain order — the inbox's
	// synchronous record proves it: the streak incident first, then the
	// fact-loss one; the event turn's report is not a turn at all.
	var keys []string
	for _, ev := range r.inbox.accepted {
		keys = append(keys, ev.Key)
	}
	if len(keys) != 2 || keys[0] != "runtime.failing.provider.p" || keys[1] != "turn.fact.lost."+slug(room) {
		t.Fatalf("incident turns = %v; want streak then fact-loss, FIFO", keys)
	}
	for range 2 {
		select {
		case <-r.runner.runs:
		case <-time.After(time.Second):
			t.Fatal("a queued incident never reached NusaBoss")
		}
	}
}

// Phase 3, item 3 — a failure report names the event line the fact carries,
// not the one a later Load would find: the room's tail already holds a
// newer event, and the fact still points at the first.
func TestFailureReportNamesTheFactsEventLine(t *testing.T) {
	r := newRig(t, link(t))
	resident := r.app.ConversationID()
	conv := r.rooms.convs[resident]

	first := valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Data disk almost full")
	line1, _ := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	line1.SetUserType(enum.LLMUserTypeEvent)
	line1.SetEvent(first)
	conv.Append(line1)
	// A later event lands after the turn's line — a Load-scan for "the last
	// event message" would name this one instead.
	second := valueobject.NewSystemEvent("crash.oom", "crash", enum.EventUrgent, "OOM killer struck")
	line2, _ := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	line2.SetUserType(enum.LLMUserTypeEvent)
	line2.SetEvent(second)
	conv.Append(line2)

	fact := eventFact(line1, nil)
	err := apperror.New(401, "provider p: invalid api key", nil)
	r.app.TurnFinished(resident, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "disk"}, true, err, fact)
	r.deliver()

	in := incident(r, failingKey)
	if in == nil {
		t.Fatal("the failed event turn opened no harness incident")
	}
	if !strings.Contains(in.Title, "Data disk almost full") || strings.Contains(in.Title, "OOM killer") {
		t.Fatalf("incident title = %q; want the fact's event line, not the later Load's", in.Title)
	}
	if len(r.alerts.reports) != 1 || !r.alerts.reports[0] {
		t.Fatalf("alerts = %v; want the urgent failure reported", r.alerts.reports)
	}
}
