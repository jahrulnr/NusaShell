package appboss

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	wsconversation "github.com/jahrulnr/nusashell/infrastructure/delivery/websocket/conversation"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// failWith appends an event line to the resident room and finishes its turn
// with err, the way the hub does when the model fails.
func failWith(t *testing.T, r *rig, ev valueobject.SystemEvent, err error) string {
	t.Helper()
	conv := r.rooms.convs[r.app.ConversationID()]
	line, _ := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	line.SetUserType(enum.LLMUserTypeEvent)
	line.SetEvent(ev)
	conv.Append(line)
	r.app.TurnFinished(conv.ID(), "send", valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: ev.Source}, true, err)
	r.worker()
	return line.ID()
}

func incident(r *rig, key string) *Incident {
	for _, in := range r.app.Status().Incidents {
		if in.Key == key {
			return &in
		}
	}
	return nil
}

func TestFailedUrgentEventTurnIsReportedByTheHarness(t *testing.T) {
	r := newRig(t, link(t))
	ev := valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Data disk almost full")
	lineID := failWith(t, r, ev, apperror.New(401, "provider p: invalid api key", nil))
	if len(r.sender.sent) != 1 {
		t.Fatalf("sent = %v; want one harness report", r.sender.sent)
	}
	msg := r.sender.sent[0]
	if !strings.Contains(msg, "Data disk almost full") || !strings.Contains(msg, "invalid api key") {
		t.Fatalf("report = %q; want the event title and the model's error", msg)
	}
	if len(r.alerts.reports) != 1 || !r.alerts.reports[0] {
		t.Fatalf("alerts = %v; want one urgent alert", r.alerts.reports)
	}
	d := r.app.Status().Deliveries
	if len(d) != 1 || d[0].MessageID != lineID || d[0].State != DeliverySent {
		t.Fatalf("deliveries = %+v; want one sent record anchored on the event line %s", d, lineID)
	}
	// Every urgent event is news, even while NusaBoss is known broken.
	failWith(t, r, valueobject.NewSystemEvent("crash.oom", "crash", enum.EventUrgent, "OOM kill"), errors.New("boom"))
	if len(r.sender.sent) != 2 || !strings.Contains(r.sender.sent[1], "OOM kill") {
		t.Fatalf("sent = %v; want the second urgent event reported too", r.sender.sent)
	}
	if in := incident(r, failingKey); in == nil || in.Count != 2 || in.Severity != enum.EventUrgent {
		t.Fatalf("failing incident = %+v; want urgent with 2 samples", in)
	}
}

func TestRoutineFailuresReportOnceThenRecovery(t *testing.T) {
	r := newRig(t, link(t))
	beat := valueobject.NewSystemEvent("heartbeat", valueobject.EventSourceHeartbeat, enum.EventRoutine, "Scheduled heartbeat check")
	for i := 1; i <= failingRoutineReport-1; i++ {
		failWith(t, r, beat, errors.New("429 rate limited"))
	}
	if len(r.sender.sent) != 0 || len(r.alerts.reports) != 0 {
		t.Fatalf("after %d routine failures sent %v alerts %v; want silence", failingRoutineReport-1, r.sender.sent, r.alerts.reports)
	}
	failWith(t, r, beat, errors.New("429 rate limited"))
	if len(r.sender.sent) != 1 || !strings.Contains(r.sender.sent[0], fmt.Sprintf("failed %d checks in a row", failingRoutineReport)) {
		t.Fatalf("sent = %v; want one report at the threshold", r.sender.sent)
	}
	failWith(t, r, beat, errors.New("429 rate limited"))
	if len(r.sender.sent) != 1 {
		t.Fatalf("sent = %v; the report must not repeat", r.sender.sent)
	}
	finishWith(t, r, enum.EventRoutine, valueobject.QuietReply)
	if len(r.sender.sent) != 2 || !strings.Contains(r.sender.sent[1], "works again") {
		t.Fatalf("sent = %v; want a recovery note after the first success", r.sender.sent)
	}
	if in := incident(r, failingKey); in != nil {
		t.Fatalf("failing incident still open after recovery: %+v", in)
	}
}

func TestUnreportedFailuresRecoverSilently(t *testing.T) {
	r := newRig(t, link(t))
	beat := valueobject.NewSystemEvent("heartbeat", valueobject.EventSourceHeartbeat, enum.EventRoutine, "check")
	failWith(t, r, beat, errors.New("flaky"))
	if incident(r, failingKey) == nil {
		t.Fatal("a failure opened no incident")
	}
	finishWith(t, r, enum.EventRoutine, valueobject.QuietReply)
	if len(r.sender.sent) != 0 || incident(r, failingKey) != nil {
		t.Fatalf("sent %v; want no note for a failure the owner never heard of, and the incident closed", r.sender.sent)
	}
}

func TestStoppedOrRestartedTurnIsNoFailure(t *testing.T) {
	r := newRig(t, link(t))
	ev := valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "full")
	for _, err := range []error{
		apperror.New(408, "turn stopped", nil),
		fmt.Errorf("turn: %w", dservice.ErrInterruptedByUser),
		fmt.Errorf("turn: %w", dservice.ErrServerRestarted),
		context.Canceled,
	} {
		failWith(t, r, ev, err)
	}
	if len(r.sender.sent) != 0 || len(r.alerts.reports) != 0 || incident(r, failingKey) != nil {
		t.Fatalf("sent %v alerts %v; a stop is not a failure", r.sender.sent, r.alerts.reports)
	}
}

func TestEventThatCannotBeHandedOverIsReported(t *testing.T) {
	r := newRig(t, link(t))
	r.app.route = nil // no default for new threads, and the room is unbound
	_, err := r.app.Deliver(context.Background(), valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Disk full"), "b")
	if err == nil {
		t.Fatal("Deliver on an unbound room succeeded")
	}
	r.worker()
	if len(r.sender.sent) != 1 || !strings.Contains(r.sender.sent[0], "Disk full") || !strings.Contains(r.sender.sent[0], "no model") {
		t.Fatalf("sent = %v; want the harness to report the event it could not hand over", r.sender.sent)
	}
}

func TestTurnRefusedBeforeItOpenedIsReported(t *testing.T) {
	r := newRig(t, link(t))
	r.runner.refuse = apperror.New(429, "too many active turns", nil)
	how, err := r.app.Deliver(context.Background(), valueobject.NewSystemEvent("crash.oom", "crash", enum.EventUrgent, "OOM kill"), "b")
	if err != nil || how != "turn" {
		t.Fatalf("Deliver = %q, %v; want turn", how, err)
	}
	<-r.runner.runs
	deadline := time.Now().Add(2 * time.Second)
	for {
		r.worker()
		if d := r.app.Status().Deliveries; len(d) == 1 && d[0].State == DeliverySent {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no harness report for a refused turn; deliveries %+v", r.app.Status().Deliveries)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(r.sender.sent[0], "too many active turns") {
		t.Fatalf("report = %q; want the refusal named", r.sender.sent[0])
	}
}

// otherRoom is an ordinary thread bound to provider p.
func otherRoom(t *testing.T, r *rig) string {
	t.Helper()
	c, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	c.SetProviderID("p")
	c.SetModelID("m")
	r.rooms.mu.Lock()
	r.rooms.convs[c.ID()] = c
	r.rooms.mu.Unlock()
	return c.ID()
}

func TestRuntimeFailingInOtherThreadsReachesNusaBoss(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	auto := valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}
	for i := 1; i < threadFailingAfter; i++ {
		r.app.TurnFinished(room, "send", auto, true, apperror.New(401, "invalid api key", nil))
	}
	r.app.TurnFinished(room, "send", auto, true, apperror.New(408, "stopped", nil))
	if len(r.runner.runs) != 0 || incident(r, "runtime.failing.provider.p") != nil {
		t.Fatal("NusaBoss was told before the streak reached its threshold")
	}
	r.app.TurnFinished(room, "send", auto, true, apperror.New(401, "invalid api key", nil))
	select {
	case opts := <-r.runner.runs:
		ev := opts.AcceptedRecord.Event()
		if ev.Key != "runtime.failing.provider.p" || ev.Severity != enum.EventRoutine {
			t.Fatalf("event = %+v; want the routine runtime incident", ev)
		}
		if !strings.Contains(opts.AcceptedRecord.Content(), "invalid api key") {
			t.Fatalf("event body = %q; want the failures quoted", opts.AcceptedRecord.Content())
		}
	case <-time.After(time.Second):
		t.Fatal("a runtime failing in a row never reached NusaBoss")
	}
	// Repeats coalesce into the open incident.
	r.app.TurnFinished(room, "send", auto, true, apperror.New(401, "invalid api key", nil))
	if len(r.runner.runs) != 0 {
		t.Fatal("a repeat started another turn")
	}
	r.app.TurnFinished(room, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, true, nil)
	if incident(r, "runtime.failing.provider.p") != nil {
		t.Fatal("a success left the runtime incident open")
	}
}

func TestRuntimeFailingKindSelectsAgentOrProviderIncident(t *testing.T) {
	r := newRig(t)
	providerRoom := otherRoom(t, r)
	agentConv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := agentConv.BindAgent("claude"); err != nil {
		t.Fatal(err)
	}
	r.rooms.mu.Lock()
	r.rooms.convs[agentConv.ID()] = agentConv
	r.rooms.mu.Unlock()
	for range threadFailingAfter {
		r.app.TurnFinished(providerRoom, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, true, apperror.New(401, "invalid api key", nil))
		r.app.TurnFinished(agentConv.ID(), "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, true, apperror.New(401, "invalid api key", nil))
	}
	seen := map[string]bool{}
	for range 2 {
		select {
		case opts := <-r.runner.runs:
			seen[opts.AcceptedRecord.Event().Key] = true
		case <-time.After(time.Second):
			t.Fatalf("missing runtime incident; saw %v", seen)
		}
	}
	if !seen["runtime.failing.provider.p"] || !seen["runtime.failing.agent.claude"] {
		t.Fatalf("incidents = %v; want both provider and agent keys", seen)
	}
}

func TestAutomationFailingInARowReachesNusaBoss(t *testing.T) {
	r := newRig(t)
	for i := 0; i < threadFailingAfter; i++ {
		r.app.AutomationRan("Nightly report", enum.RunFailed, "the thread's provider is gone")
	}
	select {
	case opts := <-r.runner.runs:
		if ev := opts.AcceptedRecord.Event(); ev.Key != "automation.failing.nightly_report" {
			t.Fatalf("event = %+v; want the automation incident", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("a failing automation never reached NusaBoss")
	}
	r.app.AutomationRan("Nightly report", enum.RunCompleted, "")
	if incident(r, "automation.failing.nightly_report") != nil {
		t.Fatal("a completed run left the automation incident open")
	}
}

// On the real hub, a runtime's streak reads turns in the order they sealed.
// The first failure's call is held while three more turns seal — two
// failures and a success — so a hook heard out of order would count the
// held failure after the success and leave a streak open.
func TestStreakOnTheHubReadsTurnsInSealOrder(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	var calls atomic.Int32
	release := make(chan struct{})
	r.rooms.onInfo = func(id string) {
		if id == room && calls.Add(1) == 1 {
			<-release
		}
	}
	hub := wsconversation.NewHub(t.Context(), nil)
	t.Cleanup(hub.Shutdown)
	hub.OnFinishedInOrder(r.app.TurnFinished)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}
	for _, err := range []error{
		apperror.New(401, "invalid api key", nil),
		apperror.New(401, "invalid api key", nil),
		apperror.New(401, "invalid api key", nil),
		nil,
	} {
		_, seal := hub.Open(room, "send", origin)
		if seal == nil {
			t.Fatal("the hub refused a turn")
		}
		seal(true, err)
	}
	// An unordered hook runs the three later calls now; an ordered one holds
	// them behind the first. Either way, give them the chance.
	deadline := time.Now().Add(500 * time.Millisecond)
	for calls.Load() < 4 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	deadline = time.Now().Add(3 * time.Second)
	for calls.Load() < 4 {
		if time.Now().After(deadline) {
			t.Fatalf("the hook heard %d of 4 turns", calls.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case opts := <-r.runner.runs:
		if ev := opts.AcceptedRecord.Event(); ev.Key != "runtime.failing.provider.p" {
			t.Fatalf("event = %+v; want the runtime incident the three failures opened", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("three failures in a row never reached NusaBoss")
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		r.app.mu.Lock()
		open := len(r.app.streaks)
		r.app.mu.Unlock()
		if open == 0 && incident(r, "runtime.failing.provider.p") == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after fail, fail, fail, success: %d streak(s) and incident %+v; want both closed", open, incident(r, "runtime.failing.provider.p"))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A chat send that hangs holds up nothing else: on the real hub, with the
// worker Start runs, the urgent report's send is held open while the next
// finished turns — three failures elsewhere — still reach NusaBoss, and the
// held send lands once it returns.
func TestHeldChatSendDoesNotHoldTheNextFinishedTurns(t *testing.T) {
	r := newRig(t, link(t))
	entered, release := make(chan struct{}), make(chan struct{})
	var once atomic.Bool
	r.sender.onSend = func() {
		if once.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	hub := wsconversation.NewHub(ctx, nil)
	t.Cleanup(hub.Shutdown)
	hub.OnFinishedInOrder(r.app.TurnFinished)
	r.app.Start(ctx)

	resident := r.app.ConversationID()
	line, _ := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	line.SetUserType(enum.LLMUserTypeEvent)
	line.SetEvent(valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Data disk almost full"))
	r.rooms.mu.Lock()
	r.rooms.convs[resident].Append(line)
	r.rooms.mu.Unlock()
	_, seal := hub.Open(resident, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "disk"})
	seal(true, apperror.New(401, "invalid api key", nil))
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the urgent report never reached the chat sender")
	}

	room := otherRoom(t, r)
	auto := valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}
	for range threadFailingAfter {
		_, seal := hub.Open(room, "send", auto)
		seal(true, apperror.New(401, "invalid api key", nil))
	}
	select {
	case opts := <-r.runner.runs:
		if ev := opts.AcceptedRecord.Event(); ev.Key != "runtime.failing.provider.p" {
			t.Fatalf("event = %+v; want the runtime incident", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the finished turns behind a held chat send never reached NusaBoss")
	}
	close(release)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if d := r.app.Status().Deliveries; len(d) == 1 && d[0].State == DeliverySent && d[0].MessageID == line.ID() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the held send never landed: %+v", r.app.Status().Deliveries)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
