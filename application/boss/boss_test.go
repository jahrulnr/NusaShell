package appboss

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type fakeRooms struct {
	mu    sync.Mutex
	convs map[string]*aggregate.Conversation
	saves int
}

func (r *fakeRooms) List(context.Context) ([]drepo.ConversationInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []drepo.ConversationInfo
	for _, c := range r.convs {
		out = append(out, drepo.ConversationInfo{ID: c.ID(), Resident: c.Resident(), Label: c.Label(), Workspace: c.Workspace(), ProviderID: c.ProviderID()})
	}
	return out, nil
}

func (r *fakeRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.convs[id]
	if c == nil {
		return drepo.ConversationInfo{}, errors.New("missing")
	}
	return drepo.ConversationInfo{ID: c.ID(), Resident: c.Resident(), Workspace: c.Workspace(), ProviderID: c.ProviderID(), AgentID: c.AgentID()}, nil
}

func (r *fakeRooms) Load(_ context.Context, id string) (*aggregate.Conversation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.convs[id]; c != nil {
		return c, nil
	}
	return nil, errors.New("missing")
}

func (r *fakeRooms) Save(_ context.Context, c *aggregate.Conversation) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.convs[c.ID()] = c
	r.saves++
	return nil
}

type fakeInbox struct {
	mu       sync.Mutex
	accepted []valueobject.SystemEvent
	steered  []valueobject.UserInput
	queued   []appjob.SendOptions
	steerOK  bool
}

func (f *fakeInbox) AcceptEvent(_ context.Context, _, body string, ev valueobject.SystemEvent) (*entity.Message, error) {
	f.mu.Lock()
	f.accepted = append(f.accepted, ev)
	f.mu.Unlock()
	m, _ := entity.NewUserMessage(valueobject.UserInput{Text: body})
	m.SetEvent(ev)
	return &m, nil
}

func (f *fakeInbox) SteerInput(_ context.Context, _ string, in valueobject.UserInput) (bool, *entity.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steered = append(f.steered, in)
	m, _ := entity.NewUserMessage(in)
	return f.steerOK, &m, nil
}

func (f *fakeInbox) Enqueue(_ context.Context, _, _, _, _ string, _ []valueobject.Attachment, opts appjob.SendOptions) (int, error) {
	f.mu.Lock()
	f.queued = append(f.queued, opts)
	f.mu.Unlock()
	return 1, nil
}
func (f *fakeInbox) QueueDepth(string) int  { return 0 }
func (f *fakeInbox) TurnActive(string) bool { return false }

type fakeRunner struct {
	mu   sync.Mutex
	busy bool
	runs chan appjob.SendOptions
}

func (r *fakeRunner) Run(_ context.Context, _, _, _, _ string, _ []valueobject.Attachment, opts appjob.SendOptions, _ event.TurnEventHandler) (string, appconversation.SendResult, error) {
	r.runs <- opts
	return "", appconversation.SendResult{}, nil
}

func (r *fakeRunner) Busy(string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.busy
}

// contendedSender makes the first gated availability check wait, so a second
// retry loop has a real chance to scan the same due delivery. Its state is
// mutex-protected because the regression exercises concurrent retries.
type contendedSender struct {
	mu           sync.Mutex
	up           bool
	sent         []string
	gate         bool
	enteredFirst bool
	available    int
	firstEntered chan struct{}
	releaseFirst chan struct{}
}

func newContendedSender() *contendedSender {
	return &contendedSender{firstEntered: make(chan struct{}), releaseFirst: make(chan struct{})}
}

func (s *contendedSender) Available(string) bool {
	s.mu.Lock()
	s.available++
	if s.gate && !s.enteredFirst {
		s.enteredFirst = true
		close(s.firstEntered)
		s.mu.Unlock()
		<-s.releaseFirst
		s.mu.Lock()
	}
	up := s.up
	s.mu.Unlock()
	return up
}

func (s *contendedSender) Send(_ context.Context, _ valueobject.ChatRef, text string) error {
	s.mu.Lock()
	s.sent = append(s.sent, text)
	s.mu.Unlock()
	return nil
}

func (s *contendedSender) openGateConnected() {
	s.mu.Lock()
	s.up = true
	s.gate = true
	s.mu.Unlock()
}

func (s *contendedSender) counts() (sent, available int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sent), s.available
}

type fakeLinks struct{ links []aggregate.ChannelLink }

func (l fakeLinks) ListByConversation(context.Context, string) ([]aggregate.ChannelLink, error) {
	return l.links, nil
}

type fakeSender struct {
	up     bool
	err    error
	sent   []string
	onSend func()
}

func (s *fakeSender) Available(string) bool { return s.up }
func (s *fakeSender) Send(_ context.Context, _ valueobject.ChatRef, text string) error {
	if s.onSend != nil {
		s.onSend()
	}
	if s.err != nil {
		return s.err
	}
	s.sent = append(s.sent, text)
	return nil
}

type fakeAlerts struct{ reports []bool }

func (a *fakeAlerts) Report(_, _ string, urgent bool) { a.reports = append(a.reports, urgent) }

type rig struct {
	app    *App
	rooms  *fakeRooms
	inbox  *fakeInbox
	runner *fakeRunner
	sender *fakeSender
	alerts *fakeAlerts
	now    *time.Time
	cfg    *config.BossConfig
}

func newRig(t *testing.T, links ...aggregate.ChannelLink) *rig {
	t.Helper()
	cfg := config.BossConfig{Workspace: t.TempDir(), Heartbeat: "on", HeartbeatInterval: config.Duration(30 * time.Minute)}
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	r := &rig{rooms: &fakeRooms{convs: map[string]*aggregate.Conversation{}}, inbox: &fakeInbox{},
		runner: &fakeRunner{runs: make(chan appjob.SendOptions, 8)}, sender: &fakeSender{up: true}, alerts: &fakeAlerts{}, now: &now, cfg: &cfg}
	r.app = New(Deps{Rooms: r.rooms, Inbox: r.inbox, Runner: r.runner, Chats: fakeLinks{links}, Sender: r.sender, Alerts: r.alerts,
		Settings: func() (config.BossConfig, error) { return *r.cfg, nil },
		Route:    func() Route { return Route{Provider: "p", Model: "m"} }})
	r.app.now = func() time.Time { return *r.now }
	if _, err := r.app.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestEnsureCreatesOneResidentRoomAndKeepsIt(t *testing.T) {
	r := newRig(t)
	id := r.app.ConversationID()
	conv := r.rooms.convs[id]
	if !conv.Resident() || conv.Title() != Title || conv.Label() != Label || conv.Workspace() != r.cfg.Workspace {
		t.Fatalf("room = resident %v title %q label %q workspace %q", conv.Resident(), conv.Title(), conv.Label(), conv.Workspace())
	}
	again, err := r.app.Ensure(context.Background())
	if err != nil || again != id || len(r.rooms.convs) != 1 {
		t.Fatalf("second Ensure = %q, %v with %d rooms; want the same single room", again, err, len(r.rooms.convs))
	}
}

func TestIdleEventStartsATurnOnTheAcceptedLine(t *testing.T) {
	r := newRig(t)
	ev := valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Disk full")
	how, err := r.app.Deliver(context.Background(), ev, "detail")
	if err != nil || how != "turn" {
		t.Fatalf("Deliver = %q, %v; want turn", how, err)
	}
	opts := <-r.runner.runs
	if opts.AcceptedRecord == nil || !opts.AcceptedRecord.Event().Set() || opts.Origin.Kind != enum.TurnOriginEvent || opts.Origin.Name != "disk" {
		t.Fatalf("run opts = %+v; want the event line and an event origin", opts)
	}
}

func TestBusyRoomDropsHeartbeatSteersUrgentQueuesRoutine(t *testing.T) {
	r := newRig(t)
	r.runner.busy = true
	r.inbox.steerOK = true
	ctx := context.Background()
	if how, _ := r.app.Heartbeat(ctx); how != "dropped" {
		t.Fatalf("busy heartbeat = %q, want dropped", how)
	}
	if st := r.app.Status(); st.Heartbeat.LastOutcome != HeartbeatSkipped {
		t.Fatalf("outcome = %q, want %q", st.Heartbeat.LastOutcome, HeartbeatSkipped)
	}
	if how, _ := r.app.Deliver(ctx, valueobject.NewSystemEvent("k", "disk", enum.EventUrgent, "u"), "b"); how != "steer" {
		t.Fatalf("busy urgent = %q, want steer", how)
	}
	if len(r.inbox.steered) != 1 || r.inbox.steered[0].Event == nil {
		t.Fatalf("steered = %+v, want one typed event input", r.inbox.steered)
	}
	if how, _ := r.app.Deliver(ctx, valueobject.NewSystemEvent("k2", "monitor", enum.EventRoutine, "r"), "b"); how != "queued" {
		t.Fatalf("busy routine = %q, want queued", how)
	}
	if len(r.inbox.queued) != 1 || r.inbox.queued[0].Event == nil {
		t.Fatalf("queued = %+v, want one event send", r.inbox.queued)
	}
	if len(r.runner.runs) != 0 {
		t.Fatal("a busy room started a second turn")
	}
}

func TestUrgentThatNoTurnTakesWaitsWithItsRecord(t *testing.T) {
	r := newRig(t)
	r.runner.busy = true
	how, _ := r.app.Deliver(context.Background(), valueobject.NewSystemEvent("k", "disk", enum.EventUrgent, "u"), "b")
	if how != "queued" || len(r.inbox.queued) != 1 || r.inbox.queued[0].AcceptedRecord == nil {
		t.Fatalf("= %q, queued %+v; want the steer's line queued", how, r.inbox.queued)
	}
}

func TestEmitCoalescesRepeatsAndReportsEscalation(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	routine := valueobject.NewSystemEvent("disk.data", "disk", enum.EventRoutine, "tight")
	if how, _ := r.app.Emit(ctx, routine, ""); how != "turn" {
		t.Fatalf("first sample = %q, want turn", how)
	}
	<-r.runner.runs
	if how, _ := r.app.Emit(ctx, routine, ""); how != "coalesced" {
		t.Fatalf("repeat = %q, want coalesced", how)
	}
	urgent := valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "full")
	if how, _ := r.app.Emit(ctx, urgent, ""); how != "turn" {
		t.Fatalf("escalation = %q, want turn", how)
	}
	<-r.runner.runs
	*r.now = r.now.Add(2 * time.Hour)
	if n := len(r.app.Status().Incidents); n != 0 {
		t.Fatalf("stale incidents = %d, want 0", n)
	}
}

func TestHeartbeatFiresOnScheduleNotAtStart(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.app.step(ctx)
	if len(r.runner.runs) != 0 {
		t.Fatal("heartbeat fired at start")
	}
	*r.now = r.now.Add(31 * time.Minute)
	r.app.step(ctx)
	select {
	case opts := <-r.runner.runs:
		if opts.Origin.Name != valueobject.EventSourceHeartbeat {
			t.Fatalf("origin = %+v", opts.Origin)
		}
	case <-time.After(time.Second):
		t.Fatal("heartbeat did not fire when due")
	}
	r.cfg.Heartbeat = "off"
	*r.now = r.now.Add(time.Hour)
	r.app.step(ctx)
	if len(r.runner.runs) != 0 {
		t.Fatal("heartbeat fired while off")
	}
}

func finishWith(t *testing.T, r *rig, sev enum.EventSeverity, reply string) {
	t.Helper()
	conv := r.rooms.convs[r.app.ConversationID()]
	line, _ := entity.NewUserMessage(valueobject.UserInput{Text: "b"})
	line.SetUserType(enum.LLMUserTypeEvent)
	line.SetEvent(valueobject.NewSystemEvent("k", "disk", sev, "t"))
	conv.Append(line)
	ans, _ := entity.NewMessage(enum.RoleAssistant, reply)
	conv.Append(ans)
	r.app.TurnFinished(conv.ID(), "send", valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "disk"}, true, nil)
}

func link(t *testing.T) aggregate.ChannelLink {
	t.Helper()
	chat, err := valueobject.NewChatRef("telegram", "42", "")
	if err != nil {
		t.Fatal(err)
	}
	l, err := aggregate.NewChannelLink(chat, "x", "Owner", false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestQuietReplyGoesNowhere(t *testing.T) {
	r := newRig(t, link(t))
	finishWith(t, r, enum.EventRoutine, valueobject.QuietReply)
	if len(r.alerts.reports) != 0 || len(r.sender.sent) != 0 || len(r.app.Status().Deliveries) != 0 {
		t.Fatalf("quiet reply reported: alerts %v sent %v", r.alerts.reports, r.sender.sent)
	}
}

func TestReportAlertsAndReachesLinkedChat(t *testing.T) {
	r := newRig(t, link(t))
	finishWith(t, r, enum.EventUrgent, "Disk is full")
	if len(r.alerts.reports) != 1 || !r.alerts.reports[0] {
		t.Fatalf("alerts = %v, want one urgent", r.alerts.reports)
	}
	d := r.app.Status().Deliveries
	if len(r.sender.sent) != 1 || len(d) != 1 || d[0].State != DeliverySent {
		t.Fatalf("sent %v deliveries %+v", r.sender.sent, d)
	}
}

func TestNoLinkedChatMakesNoDelivery(t *testing.T) {
	r := newRig(t)
	finishWith(t, r, enum.EventRoutine, "report")
	if len(r.app.Status().Deliveries) != 0 {
		t.Fatal("a room with no chat got a delivery record")
	}
}

func TestTransientlyUnavailableChannelRetriesThenSends(t *testing.T) {
	r := newRig(t, link(t))
	r.sender.up = false
	ctx := context.Background()
	finishWith(t, r, enum.EventUrgent, "report")
	d := r.app.Status().Deliveries[0]
	if d.State != DeliveryPending || d.Attempts != 1 || !d.NextAt.Equal(r.now.Add(30*time.Second)) || d.Reason == "" {
		t.Fatalf("first transient attempt = %+v; want pending with a retry in 30s", d)
	}
	if len(r.sender.sent) != 0 {
		t.Fatalf("an unavailable channel was sent to: %v", r.sender.sent)
	}
	r.sender.up = true
	*r.now = d.NextAt
	r.app.retryDeliveries(ctx)
	d = r.app.Status().Deliveries[0]
	if d.State != DeliverySent || d.Attempts != 2 || len(r.sender.sent) != 1 {
		t.Fatalf("after reconnect = %+v sent %v; want one retry then sent", d, r.sender.sent)
	}
}

func TestConcurrentDeliveryRetriesSendOnce(t *testing.T) {
	r := newRig(t, link(t))
	sender := newContendedSender()
	r.app.sender = sender
	ctx := context.Background()
	finishWith(t, r, enum.EventUrgent, "report")
	d := r.app.Status().Deliveries[0]
	if d.State != DeliveryPending || d.Attempts != 1 {
		t.Fatalf("initial unavailable attempt = %+v; want one pending retry", d)
	}
	sender.openGateConnected()
	*r.now = d.NextAt

	firstDone := make(chan struct{})
	go func() {
		r.app.retryDeliveries(ctx)
		close(firstDone)
	}()
	select {
	case <-sender.firstEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("the first retry never reached availability")
	}
	secondDone := make(chan struct{})
	go func() {
		r.app.retryDeliveries(ctx)
		close(secondDone)
	}()
	// Give the second loop a bounded chance to race the first. With proper
	// serialization it waits outside the retry scan; without it, this pause is
	// what lets it reserve the same still-pending record.
	time.Sleep(150 * time.Millisecond)
	close(sender.releaseFirst)
	for name, done := range map[string]chan struct{}{"first": firstDone, "second": secondDone} {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s retry did not finish", name)
		}
	}
	sent, _ := sender.counts()
	d = r.app.Status().Deliveries[0]
	if sent != 1 || d.State != DeliverySent || d.Attempts != 2 {
		t.Fatalf("sent %d delivery %+v; want exactly one send, state sent, attempts 2", sent, d)
	}
}

func TestUnavailableChannelRetriesOnTheLadderThenFails(t *testing.T) {
	r := newRig(t, link(t))
	r.sender.up = false
	ctx := context.Background()
	finishWith(t, r, enum.EventRoutine, "report")
	for _, wait := range []time.Duration{30 * time.Second, 60 * time.Second, 5 * time.Minute} {
		d := r.app.Status().Deliveries[0]
		if d.State != DeliveryPending || !d.NextAt.Equal(r.now.Add(wait)) {
			t.Fatalf("after %d attempts: %+v; want pending, next in %s", d.Attempts, d, wait)
		}
		*r.now = d.NextAt
		r.app.retryDeliveries(ctx)
	}
	d := r.app.Status().Deliveries[0]
	if d.State != DeliveryFailed || d.Attempts != 4 {
		t.Fatalf("final = %+v; want failed after 4 attempts", d)
	}
}

func TestAmbiguousSendIsUnknownAndNeverReplayed(t *testing.T) {
	r := newRig(t, link(t))
	r.sender.err = errors.New("timeout")
	finishWith(t, r, enum.EventRoutine, "report")
	*r.now = r.now.Add(time.Minute)
	r.app.retryDeliveries(context.Background())
	d := r.app.Status().Deliveries[0]
	if d.State != DeliveryUnknown || d.Attempts != 1 {
		t.Fatalf("= %+v; want unknown after one attempt", d)
	}
}
