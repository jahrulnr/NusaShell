package appboss

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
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
	r.app.TurnFinished(conv.ID(), "send", valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: ev.Source}, true, err, eventFact(line, nil))
	r.deliver()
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
	if len(r.sender.sent) != 0 || len(r.app.Status().Deliveries) != 0 {
		t.Fatalf("sent = %v deliveries %+v; harness failures no longer go to chats", r.sender.sent, r.app.Status().Deliveries)
	}
	if len(r.alerts.reports) != 1 || !r.alerts.reports[0] {
		t.Fatalf("alerts = %v; want one urgent alert", r.alerts.reports)
	}
	_ = lineID
	// Every urgent event is news on the desktop, even while NusaBoss is known broken.
	failWith(t, r, valueobject.NewSystemEvent("crash.oom", "crash", enum.EventUrgent, "OOM kill"), errors.New("boom"))
	if len(r.alerts.reports) != 2 {
		t.Fatalf("alerts = %v; want the second urgent event alerted too", r.alerts.reports)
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
	if len(r.alerts.reports) != 1 {
		t.Fatalf("alerts = %v; want one desktop report at the threshold", r.alerts.reports)
	}
	failWith(t, r, beat, errors.New("429 rate limited"))
	if len(r.alerts.reports) != 1 {
		t.Fatalf("alerts = %v; the report must not repeat", r.alerts.reports)
	}
	finishWith(t, r, enum.EventRoutine, valueobject.QuietReply)
	if len(r.alerts.reports) != 2 || len(r.sender.sent) != 0 {
		t.Fatalf("alerts = %v sent %v; want a recovery desktop note and no chat sends", r.alerts.reports, r.sender.sent)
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
	if !reportable(apperror.FromStatus(408, "provider timed out", errors.New("upstream HTTP 408"))) {
		t.Fatal("an upstream HTTP 408 must remain a reportable provider failure")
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
	if len(r.alerts.reports) != 1 || len(r.sender.sent) != 0 || len(r.app.Status().Deliveries) != 0 {
		t.Fatalf("alerts = %v sent %v; want a desktop harness report and no chat delivery", r.alerts.reports, r.sender.sent)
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
		r.alerts.mu.Lock()
		n := len(r.alerts.reports)
		r.alerts.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no harness alert for a refused turn; deliveries %+v", r.app.Status().Deliveries)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(r.sender.sent) != 0 || len(r.app.Status().Deliveries) != 0 {
		t.Fatalf("sent %v deliveries %+v; refused turns no longer go to chats", r.sender.sent, r.app.Status().Deliveries)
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

// providerFact is the finished-turn fact a turn on otherRoom's binding
// publishes: resolved on provider p, model m — what the job reports, so the
// listener never reads the store for it.
func providerFact() valueobject.TurnFact {
	return valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeHarness, ProviderID: "p", ModelID: "m"}
}

// agentFact is the same for a room bound to agent id.
func agentFact(id string) valueobject.TurnFact {
	return valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, AgentID: id}
}

// eventFact is the finished-turn fact an event turn's job publishes: the
// event line it answered and, when the turn replied, that reply's closing
// text — so the delivery worker reports this turn's own outcome rather
// than scanning the room's tail at delivery time. reply may be nil for a
// turn that failed before answering.
func eventFact(line entity.Message, reply *entity.Message) valueobject.TurnFact {
	fact := valueobject.TurnFact{Resolution: enum.TurnFactResolved, Runtime: enum.RuntimeAgent, EventLineID: line.ID()}
	if ev := line.Event(); ev.Set() {
		fact.EventName = ev.Source
		fact.EventSeverity = ev.Severity.String()
	}
	if reply != nil {
		fact.ReplyID = reply.ID()
		fact.ReplyText = reply.Closing()
	}
	return fact
}

func TestRuntimeFailingInOtherThreadsReachesNusaBoss(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	auto := valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}
	for i := 1; i < threadFailingAfter; i++ {
		r.app.TurnFinished(room, "send", auto, true, apperror.New(401, "invalid api key", nil), providerFact())
	}
	r.app.TurnFinished(room, "send", auto, true, apperror.New(408, "stopped", nil), providerFact())
	if len(r.runner.runs) != 0 || incident(r, "runtime.failing.provider.p") != nil {
		t.Fatal("NusaBoss was told before the streak reached its threshold")
	}
	r.app.TurnFinished(room, "send", auto, true, apperror.New(401, "invalid api key", nil), providerFact())
	r.deliver()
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
	r.app.TurnFinished(room, "send", auto, true, apperror.New(401, "invalid api key", nil), providerFact())
	r.deliver()
	if len(r.runner.runs) != 0 {
		t.Fatal("a repeat started another turn")
	}
	r.app.TurnFinished(room, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, true, nil, providerFact())
	if incident(r, "runtime.failing.provider.p") != nil {
		t.Fatal("a success left the runtime incident open")
	}
}

func TestRuntimeFailureSampleNamesInternalErrorAndRedirectsDiagnosis(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	for range threadFailingAfter - 1 {
		r.app.TurnFinished(room, "send", origin, true, apperror.FromStatus(502, "provider bad gateway", errors.New("EOF")), providerFact())
	}
	r.app.TurnFinished(room, "send", origin, true, apperror.New(500, "internal broken", errors.New("panic: boom")), providerFact())
	r.deliver()
	select {
	case opts := <-r.runner.runs:
		body := opts.AcceptedRecord.Content()
		for _, want := range []string{
			"[internal NusaShell error, not the provider]",
			"[upstream 502]",
			"Samples marked internal are NusaShell's own failure, not the provider's",
			"read the panic and stack in `journalctl --user -u nusashell` by the conversation id",
			"credentials and quota are not the cause",
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("incident body lacks %q:\n%s", want, body)
			}
		}
		if strings.Contains(body, "Find out why — credentials, quota, the upstream, the binding —") {
			t.Fatalf("internal incident kept the provider-diagnosis instruction:\n%s", body)
		}
	case <-time.After(time.Second):
		t.Fatal("a runtime failing in a row never reached NusaBoss")
	}
}

func TestRuntimeFailureSampleNamesUpstreamStatus(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", origin, true, apperror.FromStatus(502, "provider bad gateway", errors.New("EOF")), providerFact())
	}
	r.deliver()
	select {
	case opts := <-r.runner.runs:
		body := opts.AcceptedRecord.Content()
		if !strings.Contains(body, "[upstream 502]") {
			t.Fatalf("incident body lacks the upstream class:\n%s", body)
		}
		if !strings.Contains(body, "Find out why — credentials, quota, the upstream, the binding —") {
			t.Fatalf("upstream incident lost the provider-diagnosis instruction:\n%s", body)
		}
		if strings.Contains(body, internalFailureSampleTag) || strings.Contains(body, "Samples marked internal") {
			t.Fatalf("upstream incident was misclassified as internal:\n%s", body)
		}
	case <-time.After(time.Second):
		t.Fatal("a runtime failing in a row never reached NusaBoss")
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
		r.app.TurnFinished(providerRoom, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, true, apperror.New(401, "invalid api key", nil), providerFact())
		r.app.TurnFinished(agentConv.ID(), "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, true, apperror.New(401, "invalid api key", nil), agentFact("claude"))
	}
	r.deliver()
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
	for range threadFailingAfter {
		r.app.AutomationRan("Nightly report", enum.RunFailed, "the thread's provider is gone")
	}
	r.deliver()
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
	hub := wsconversation.NewHub(t.Context(), nil)
	t.Cleanup(hub.Shutdown)
	hub.OnFinishedInOrder(func(convID, kind string, origin valueobject.TurnOrigin, external bool, err error, fact valueobject.TurnFact) {
		if calls.Add(1) == 1 {
			<-release
		}
		r.app.TurnFinished(convID, kind, origin, external, err, fact)
	})
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}
	for _, err := range []error{
		apperror.New(401, "invalid api key", nil),
		apperror.New(401, "invalid api key", nil),
		apperror.New(401, "invalid api key", nil),
		nil,
	} {
		_, seal, turnID := hub.Open(room, "send", origin)
		if seal == nil {
			t.Fatal("the hub refused a turn")
		}
		if !hub.PublishTurnFact(turnID, providerFact()) {
			t.Fatal("the hub refused the turn's fact")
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
	r.deliver()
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
	if _, err := r.app.NotifyOwner(ctx, resident, "urgent report", true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the urgent report never reached the chat sender")
	}

	room := otherRoom(t, r)
	auto := valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}
	for range threadFailingAfter {
		_, seal, turnID := hub.Open(room, "send", auto)
		if !hub.PublishTurnFact(turnID, providerFact()) {
			t.Fatal("the hub refused the turn's fact")
		}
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
		if d := r.app.Status().Deliveries; len(d) == 1 && d[0].State == DeliverySent {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the held send never landed: %+v", r.app.Status().Deliveries)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A chat sender the owner no longer admits is not the runtime failing: it
// opens no streak and no incident, while another refusal still counts.
func TestRefusedSenderIsNoRuntimeFailure(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	chat := valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"}
	streaks := func() int {
		r.app.mu.Lock()
		defer r.app.mu.Unlock()
		return len(r.app.streaks)
	}
	refused := apperror.NewCoded(403, appcontact.CodeSenderRefused, "channel contact is no longer admitted", nil)
	for range threadFailingAfter + 1 {
		r.app.TurnFinished(room, "send", chat, true, refused, providerFact())
	}
	if n := streaks(); n != 0 || incident(r, "runtime.failing.provider.p") != nil {
		t.Fatalf("a refused sender counted as a runtime failure: %d streak(s)", n)
	}
	r.app.TurnFinished(room, "send", chat, true, apperror.NewCoded(403, "channel_access", "this contact cannot use this runtime", nil), providerFact())
	if n := streaks(); n != 1 {
		t.Fatalf("streaks after another refusal = %d, want 1", n)
	}
}

// threadFinished builds its streak key and sample from the turn's fact; it
// never reads the room's store projection. This rig records every Info call:
// a turn that reaches the listener must make none.
func TestThreadFinishedReadsNoStoreForTheFact(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	var infos atomic.Int32
	r.rooms.onInfo = func(id string) {
		if id == room {
			infos.Add(1)
		}
	}
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), providerFact())
	}
	r.deliver()
	select {
	case opts := <-r.runner.runs:
		if ev := opts.AcceptedRecord.Event(); ev.Key != "runtime.failing.provider.p" {
			t.Fatalf("event = %+v; want the provider incident", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("the fact-fed streak never reached NusaBoss")
	}
	if n := infos.Load(); n != 0 {
		t.Fatalf("threadFinished called Info %d times; want zero", n)
	}
}

// A turn that ended before its room was read has no binding to count: no
// streak entry, no sample, no store read — the one deliberate silence, and
// distinguishable from a lost fact by factsLost staying false.
func TestNoneBeforeLoadFactIsSilent(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	var infos atomic.Int32
	r.rooms.onInfo = func(id string) {
		if id == room {
			infos.Add(1)
		}
	}
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	fact := valueobject.TurnFact{Resolution: enum.TurnFactNoneBeforeLoad}
	for range threadFailingAfter + 1 {
		r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), fact)
	}
	r.app.mu.Lock()
	streaks := len(r.app.streaks)
	r.app.mu.Unlock()
	if streaks != 0 {
		t.Fatalf("%d streak(s) opened for a none-before-load fact; want none", streaks)
	}
	if incident(r, "runtime.failing.provider.p") != nil {
		t.Fatal("a none-before-load fact opened an incident")
	}
	if n := infos.Load(); n != 0 {
		t.Fatalf("threadFinished called Info %d times; want zero", n)
	}
	if fact.FactsLost {
		t.Fatal("the test fact claims factsLost; the silent case must not")
	}
}

// A fact the hub marked lost counts nothing toward any streak — there is
// no binding the listener can honestly name — but the loss is loud: exactly
// one harness incident, queued through the worker, naming the room and the
// turn's kind. Repeats coalesce into it.
func TestFactsLostFactRaisesOneHarnessIncident(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	fact := providerFact()
	fact.FactsLost = true
	fact.Title = "Room that lost its fact"
	for range threadFailingAfter + 1 {
		r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), fact)
	}
	// The hook noted the incident in memory and queued its delivery; no
	// streak opened and nothing reached NusaBoss yet.
	key := "turn.fact.lost." + slug(room)
	in := incident(r, key)
	if in == nil || in.Source != SourceHarness {
		t.Fatalf("incident = %+v; want one harness incident under %q", in, key)
	}
	r.app.mu.Lock()
	streaks := len(r.app.streaks)
	r.app.mu.Unlock()
	if streaks != 0 {
		t.Fatalf("%d streak(s) opened for a lost fact; want none", streaks)
	}
	if len(r.runner.runs) != 0 {
		t.Fatal("the incident was delivered before the worker drained")
	}
	r.deliver()
	select {
	case opts := <-r.runner.runs:
		if ev := opts.AcceptedRecord.Event(); ev.Key != key {
			t.Fatalf("event = %+v; want the fact-loss incident", ev)
		}
		body := opts.AcceptedRecord.Content()
		for _, want := range []string{"Room that lost its fact", "send", room} {
			if !strings.Contains(body, want) {
				t.Fatalf("incident body lacks %q:\n%s", want, body)
			}
		}
	case <-time.After(time.Second):
		t.Fatal("the fact-loss incident never reached NusaBoss")
	}
	// A second drain delivers nothing more: repeats coalesced, not requeued.
	r.deliver()
	if len(r.runner.runs) != 0 {
		t.Fatal("a repeated lost fact queued another incident")
	}
}

// Two turns on one room carry their own facts: a rebind between them puts
// each failure on the binding that turn actually ran, never the room's
// current one.
func TestEachTurnKeysOnItsOwnFact(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	other := providerFact()
	other.ProviderID, other.ModelID = "q", "m2"
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), providerFact())
		r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), other)
	}
	r.deliver()
	seen := map[string]bool{}
	for range 2 {
		select {
		case opts := <-r.runner.runs:
			seen[opts.AcceptedRecord.Event().Key] = true
		case <-time.After(time.Second):
			t.Fatalf("missing runtime incident; saw %v", seen)
		}
	}
	if !seen["runtime.failing.provider.p"] || !seen["runtime.failing.provider.q"] {
		t.Fatalf("incidents = %v; want one per turn's own binding", seen)
	}
}

// A turn that ran on a per-turn pick fails against the pick, marked override
// — not against the room's stored binding.
func TestOverrideFactKeysOnThePick(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	fact := providerFact()
	fact.ProviderID, fact.ModelID = "gw2", "m2"
	fact.BindingSource = enum.TurnBindingOverride
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), fact)
	}
	r.deliver()
	select {
	case opts := <-r.runner.runs:
		body := opts.AcceptedRecord.Content()
		if ev := opts.AcceptedRecord.Event(); ev.Key != "runtime.failing.provider.gw2" {
			t.Fatalf("event = %+v; want the override provider's incident", ev)
		}
		if !strings.Contains(body, "picked for this turn") {
			t.Fatalf("incident body lacks the override mark:\n%s", body)
		}
	case <-time.After(time.Second):
		t.Fatal("an override turn's failures never reached NusaBoss")
	}
}

// An intended fact — the room was read and the turn ended before a runtime
// ran — still counts: the binding is broken or unreachable, which is exactly
// what the streak exists to surface.
func TestIntendedFactCountsAsFailure(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	fact := valueobject.TurnFact{Resolution: enum.TurnFactIntended, Runtime: enum.RuntimeAgent, AgentID: "claude"}
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", origin, true, apperror.New(400, "agent unavailable", nil), fact)
	}
	r.deliver()
	select {
	case opts := <-r.runner.runs:
		if ev := opts.AcceptedRecord.Event(); ev.Key != "runtime.failing.agent.claude" {
			t.Fatalf("event = %+v; want the agent incident", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("an intended binding's failures never reached NusaBoss")
	}
}

// --- watch_turns: the owner's switch for failing-turn watching ------------

// With watch_turns off nothing of the watched sources is counted: no streak,
// no incident, no event turn — for other rooms' turns and for automations.
func TestWatchTurnsOffCountsNoFailures(t *testing.T) {
	r := newRig(t)
	r.cfg.WatchTurns = "off"
	room := otherRoom(t, r)
	auto := valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", auto, true, apperror.New(401, "invalid api key", nil), providerFact())
	}
	for range threadFailingAfter {
		r.app.AutomationRan("nightly", enum.RunFailed, "boom")
	}
	r.deliver()
	if in := incident(r, "runtime.failing.provider.p"); in != nil {
		t.Fatalf("turns off still opened %+v", in)
	}
	if in := incident(r, "automation.failing.nightly"); in != nil {
		t.Fatalf("turns off still opened %+v", in)
	}
	if len(r.runner.runs) != 0 {
		t.Fatal("a watched-off source started an event turn")
	}
}

// The lost-turn-fact incident is a watched source too: watch_turns off
// silences it the same way.
func TestWatchTurnsOffRaisesNoFactLossIncident(t *testing.T) {
	r := newRig(t)
	r.cfg.WatchTurns = "off"
	room := otherRoom(t, r)
	fact := providerFact()
	fact.FactsLost = true
	fact.Title = "Room that lost its fact"
	r.app.TurnFinished(room, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, true, nil, fact)
	r.deliver()
	for _, in := range r.app.Status().Incidents {
		if in.Source == SourceHarness {
			t.Fatalf("turns off still raised %+v", in)
		}
	}
	if len(r.runner.runs) != 0 {
		t.Fatal("a watched-off source started an event turn")
	}
}

// Switching the source off forgets its counts: failures counted while on do
// not carry over, so the streak starts from zero when it is on again.
func TestWatchTurnsOffThenOnRestartsTheCount(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	fail := func() {
		r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), providerFact())
	}
	fail()
	fail()
	r.cfg.WatchTurns = "off"
	r.app.Status() // reading the status is what drops what the off source had open
	r.cfg.WatchTurns = "on"
	fail()
	if in := incident(r, "runtime.failing.provider.p"); in != nil {
		t.Fatalf("the count survived the switch: %+v", in)
	}
	fail()
	fail()
	r.deliver()
	select {
	case opts := <-r.runner.runs:
		if ev := opts.AcceptedRecord.Event(); ev.Key != "runtime.failing.provider.p" {
			t.Fatalf("event = %+v; want the runtime incident", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("the streak never reached NusaBoss after switching back on")
	}
	r.deliver()
	if len(r.runner.runs) != 0 {
		t.Fatal("the reopened streak delivered twice")
	}
}

// Switching watch_turns off closes the incidents its sources had open and
// leaves every other source's alone; the saved state agrees.
func TestWatchTurnsOffClosesItsOpenIncidents(t *testing.T) {
	r := newRig(t, link(t))
	st := &memState{}
	withState(t, r, st, nil, time.Time{})
	room := otherRoom(t, r)
	auto := valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", auto, true, apperror.New(401, "invalid api key", nil), providerFact())
		r.app.AutomationRan("nightly", enum.RunFailed, "boom")
	}
	r.app.note(valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Disk full"))
	r.deliver()
	keys := map[string]bool{}
	for _, in := range r.app.Status().Incidents {
		keys[in.Key] = true
	}
	for _, want := range []string{"runtime.failing.provider.p", "automation.failing.nightly", "disk.data"} {
		if !keys[want] {
			t.Fatalf("incidents = %v; want %q open", keys, want)
		}
	}
	r.cfg.WatchTurns = "off"
	got := r.app.Status().Incidents
	if len(got) != 1 || got[0].Key != "disk.data" {
		t.Fatalf("turns off incidents = %+v; want only disk.data", got)
	}
	if len(st.st.Incidents) != 1 || st.st.Incidents[0].Key != "disk.data" {
		t.Fatalf("saved incidents = %+v; want only disk.data", st.st.Incidents)
	}
}

// An incident the hook queued while the source was on starts no turn once
// the switch is off by the time the worker drains it.
func TestWatchTurnsOffDropsAQueuedIncident(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, true, apperror.New(401, "invalid api key", nil), providerFact())
	}
	r.cfg.WatchTurns = "off"
	r.deliver()
	if len(r.runner.runs) != 0 {
		t.Fatal("a queued incident from a switched-off source started a turn")
	}
}

// watch_turns covers other rooms' failures only: NusaBoss's own event turns
// failing still write the harness note and alert the owner.
func TestWatchTurnsOffStillReportsNusaBossFailures(t *testing.T) {
	r := newRig(t, link(t))
	r.cfg.WatchTurns = "off"
	beat := valueobject.NewSystemEvent("heartbeat", valueobject.EventSourceHeartbeat, enum.EventRoutine, "check")
	for range failingRoutineReport {
		failWith(t, r, beat, errors.New("429 rate limited"))
	}
	if len(r.alerts.reports) != 1 {
		t.Fatalf("alerts = %v; want the third routine failure reported", r.alerts.reports)
	}
	if in := incident(r, failingKey); in == nil {
		t.Fatal("the harness incident is missing")
	}
	conv := r.rooms.convs[r.app.ConversationID()]
	found := false
	for _, m := range conv.Messages() {
		if strings.Contains(m.Closing(), "NusaBoss failed") {
			found = true
		}
	}
	if !found {
		t.Fatal("the harness note was not written in the resident room")
	}
}

// A room whose project keeps model calls on this machine still reports its
// failures — the incident keeps the notice and drops the title
// (ADR-0021 point 5).
func TestLocalOnlyRoomTitleStaysOutOfIncidents(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}
	fact := providerFact()
	fact.Title = "Secret project thread"
	fact.LocalOnly = true
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", origin, true, apperror.New(401, "invalid api key", nil), fact)
	}
	r.deliver()
	select {
	case opts := <-r.runner.runs:
		body := opts.AcceptedRecord.Content()
		if strings.Contains(body, "Secret project thread") {
			t.Fatalf("incident carried a local-only room's title: %q", body)
		}
		if !strings.Contains(body, "local-models-only") {
			t.Fatalf("incident lost its notice: %q", body)
		}
	case <-time.After(time.Second):
		t.Fatal("the incident never reached NusaBoss")
	}
}

// One member of a combo failing is what the combo is for: the streak counts
// the turns nobody answered, against the combo and not against its members.
func TestRuntimeFailingNamesTheCombo(t *testing.T) {
	r := newRig(t)
	room := otherRoom(t, r)
	auto := valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}
	for i := range threadFailingAfter {
		fact := providerFact()
		fact.ProviderID = fmt.Sprintf("p%d", i) // whoever was asked last
		fact.ComboID, fact.ComboName = "combo_t", "Always answers"
		r.app.TurnFinished(room, "send", auto, true, apperror.New(503, "none of the models could answer", nil), fact)
	}
	r.deliver()
	select {
	case opts := <-r.runner.runs:
		if ev := opts.AcceptedRecord.Event(); ev.Key != "runtime.failing.combo.combo-t" && ev.Key != "runtime.failing.combo.combo_t" {
			t.Fatalf("event key = %q; want the combo's", ev.Key)
		}
		if !strings.Contains(opts.AcceptedRecord.Content(), "the model combo “Always answers”") {
			t.Fatalf("event body = %q; want the combo named", opts.AcceptedRecord.Content())
		}
	case <-time.After(time.Second):
		t.Fatal("a combo failing in a row never reached NusaBoss")
	}
}
