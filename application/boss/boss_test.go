package appboss

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type fakeRooms struct {
	mu    sync.Mutex
	convs map[string]*aggregate.Conversation
	saves int
	// calls counts every repository entry — the held-lock and zero-call
	// tests read it before and after a hook to prove it never reached here.
	calls atomic.Int32
	// onInfo, when set, runs before every Info, off the lock.
	onInfo func(id string)
}

func (r *fakeRooms) List(context.Context) ([]drepo.ConversationInfo, error) {
	r.calls.Add(1)
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []drepo.ConversationInfo
	for _, c := range r.convs {
		out = append(out, drepo.ConversationInfo{ID: c.ID(),
			Label:        c.Label(),
			Title:        c.Title(),
			Workspace:    c.Workspace(),
			ProviderID:   c.ProviderID(),
			FusionID:     c.FusionID(),
			Marks:        c.Marks(),
			SidePrepared: c.SidePrepared(),
		})
	}
	return out, nil
}

func (r *fakeRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	r.calls.Add(1)
	if r.onInfo != nil {
		r.onInfo(id)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.convs[id]
	if c == nil {
		return drepo.ConversationInfo{}, errors.New("missing")
	}
	return drepo.ConversationInfo{ID: c.ID(),
		Workspace:  c.Workspace(),
		ProviderID: c.ProviderID(),
		AgentID:    c.AgentID(), Marks: valueobject.RoomMarks{Resident: c.Marks().Resident, WatchOf: c.Marks().WatchOf}}, nil
}

func (r *fakeRooms) Load(_ context.Context, id string) (*aggregate.Conversation, error) {
	r.calls.Add(1)
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.convs[id]; c != nil {
		return c, nil
	}
	return nil, errors.New("missing")
}

func (r *fakeRooms) Save(_ context.Context, c *aggregate.Conversation) error {
	r.calls.Add(1)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.convs[c.ID()] = c
	r.saves++
	return nil
}

func (r *fakeRooms) AppendMessage(_ context.Context, id string, m entity.Message) (bool, error) {
	r.calls.Add(1)
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.convs[id]
	if c == nil {
		return false, errors.New("missing")
	}
	c.Append(m)
	return true, nil
}

type fakeInbox struct {
	mu            sync.Mutex
	accepted      []valueobject.SystemEvent
	acceptedRoom  []string
	agentOverride string
	acceptErr     error
	steered       []valueobject.UserInput
	queued        []appjob.SendOptions
	steerOK       bool
}

func (f *fakeInbox) AcceptEvent(_ context.Context, convID, body string, ev valueobject.SystemEvent, agent string) (*entity.Message, error) {
	f.mu.Lock()
	f.agentOverride = agent
	if f.acceptErr != nil {
		err := f.acceptErr
		f.mu.Unlock()
		return nil, err
	}
	f.accepted = append(f.accepted, ev)
	f.acceptedRoom = append(f.acceptedRoom, convID)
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
	mu      sync.Mutex
	busy    bool
	changed []string
	// busyRooms, when non-nil, answers Busy per room instead of busy.
	busyRooms map[string]bool
	runs      chan appjob.SendOptions
	// refuse is an error Run answers before any turn opens.
	refuse error
}

func (r *fakeRunner) Run(_ context.Context, convID, _, _, _ string, _ []valueobject.Attachment, opts appjob.SendOptions, _ event.TurnEventHandler) (string, appconversation.SendResult, error) {
	r.runs <- opts
	r.mu.Lock()
	refuse := r.refuse
	r.mu.Unlock()
	if refuse != nil {
		return "", appconversation.SendResult{}, refuse
	}
	return convID, appconversation.SendResult{}, nil
}

func (r *fakeRunner) RoomChanged(id string) {
	r.mu.Lock()
	r.changed = append(r.changed, id)
	r.mu.Unlock()
}

func (r *fakeRunner) Busy(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.busyRooms != nil {
		return r.busyRooms[id]
	}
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

type fakeLinks struct {
	links []aggregate.ChannelLink
	// calls counts ListByConversation — the hook must never reach it; the
	// worker calls it once per reportable event turn.
	calls atomic.Int32
	// room, when set, is the only room the links belong to.
	room string
}

func (l *fakeLinks) ListByConversation(_ context.Context, convID string) ([]aggregate.ChannelLink, error) {
	l.calls.Add(1)
	if l.room != "" && convID != l.room {
		return nil, nil
	}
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

// fakeAlerts is locked: a refused turn reports from its own goroutine.
type fakeAlerts struct {
	mu      sync.Mutex
	reports []bool
}

func (a *fakeAlerts) Report(_, _ string, urgent bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reports = append(a.reports, urgent)
}

type rig struct {
	app    *App
	rooms  *fakeRooms
	inbox  *fakeInbox
	runner *fakeRunner
	sender *fakeSender
	alerts *fakeAlerts
	links  *fakeLinks
	now    *time.Time
	cfg    *config.BossConfig
}

func newRig(t *testing.T, links ...aggregate.ChannelLink) *rig {
	t.Helper()
	cfg := config.BossConfig{Workspace: t.TempDir(), Heartbeat: "on", HeartbeatInterval: config.Duration(30 * time.Minute)}
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	r := &rig{rooms: &fakeRooms{convs: map[string]*aggregate.Conversation{}}, inbox: &fakeInbox{},
		runner: &fakeRunner{runs: make(chan appjob.SendOptions, 8)}, sender: &fakeSender{up: true}, alerts: &fakeAlerts{}, now: &now, cfg: &cfg}
	r.links = &fakeLinks{links: links}
	r.app = New(Deps{Rooms: r.rooms, Inbox: r.inbox, Runner: r.runner, Chats: r.links, Sender: r.sender, Alerts: r.alerts,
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
	if !conv.Marks().Resident || conv.Title() != Title || conv.Label() != Label || conv.Workspace() != r.cfg.Workspace {
		t.Fatalf("room = resident %v title %q label %q workspace %q", conv.Marks().Resident, conv.Title(), conv.Label(), conv.Workspace())
	}
	again, err := r.app.Ensure(context.Background())
	if err != nil || again != id || len(r.rooms.convs) != 2 {
		t.Fatalf("second Ensure = %q, %v with %d rooms; want the same room and its one watch room", again, err, len(r.rooms.convs))
	}
	watch := r.app.WatchRoomID()
	if watch == "" || watch == id {
		t.Fatalf("watch room = %q, want a room other than %q", watch, id)
	}
	wconv := r.rooms.convs[watch]
	if wconv == nil || wconv.Marks().WatchOf != id || wconv.Marks().Resident {
		t.Fatalf("watch room = %+v; want owned by the resident, not resident itself", wconv)
	}
	if wconv.Workspace() != conv.Workspace() {
		t.Fatalf("watch workspace = %q, want the resident's %q", wconv.Workspace(), conv.Workspace())
	}
	if got := wconv.LabelBase(); got != "nusaboss-heartbeat" {
		t.Fatalf("watch label base = %q, want nusaboss-heartbeat", got)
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

// The owner's threads default may name a fusion: an event on the still
// unbound resident room carries the id into the turn's send options — the
// first send resolves the lead, so no agent or provider is invented here.
func TestFusionRouteDeliversEventTurn(t *testing.T) {
	r := newRig(t)
	r.app.route = func() Route { return Route{Fusion: "fusion_pair"} }
	how, err := r.app.Deliver(context.Background(), valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Disk full"), "detail")
	if err != nil || how != "turn" {
		t.Fatalf("Deliver = %q, %v; want turn", how, err)
	}
	opts := <-r.runner.runs
	if opts.Fusion != "fusion_pair" || opts.Agent != "" {
		t.Fatalf("run opts = %+v; want the fusion and no agent", opts)
	}
	if !opts.FusionFirstBinding {
		t.Fatal("the unbound resident room's send did not opt into first binding")
	}
}

// An empty route on the still-unbound resident room keeps the refusal: the
// event fails before any line is accepted or any turn starts.
func TestEmptyRouteRefusesUnboundRoom(t *testing.T) {
	r := newRig(t)
	r.app.route = func() Route { return Route{} }
	how, err := r.app.Deliver(context.Background(), valueobject.NewSystemEvent("k", "disk", enum.EventUrgent, "u"), "b")
	if how != "" {
		t.Fatalf("Deliver = %q, want no delivery", how)
	}
	if ae := apperror.As(err); ae.StatusCode() != 409 {
		t.Fatalf("err = %v, want the no-model 409", err)
	}
	select {
	case <-r.runner.runs:
		t.Fatal("a refused event started a turn")
	default:
	}
	r.inbox.mu.Lock()
	accepted := len(r.inbox.accepted)
	r.inbox.mu.Unlock()
	if accepted != 0 {
		t.Fatalf("a refused event recorded %d lines", accepted)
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

// A room whose agent is gone refuses the event's line at acceptance: Deliver
// surfaces the refusal as the event's failure — no line, no turn, no queue.
func TestDeliverSurfacesAgentUnavailableBeforeAnyLine(t *testing.T) {
	r := newRig(t)
	r.app.route = func() Route { return Route{Agent: "fake"} }
	r.inbox.acceptErr = apperror.NewCoded(400, "agent_unavailable", "conversation agent unavailable", errors.New("gone"))

	how, err := r.app.Deliver(context.Background(), valueobject.NewSystemEvent("k", "disk", enum.EventRoutine, "u"), "b")
	if how != "" {
		t.Fatalf("Deliver = %q, want no delivery", how)
	}
	ae := apperror.As(err)
	if ae.StatusCode() != 400 || ae.Code() != "agent_unavailable" {
		t.Fatalf("err = %v (%d/%s), want 400 agent_unavailable", err, ae.StatusCode(), ae.Code())
	}
	r.inbox.mu.Lock()
	override, accepted := r.inbox.agentOverride, len(r.inbox.accepted)
	r.inbox.mu.Unlock()
	if override != "fake" {
		t.Fatalf("agentOverride = %q, want the route's agent", override)
	}
	if accepted != 0 {
		t.Fatalf("accepted = %d events, want none recorded", accepted)
	}
	select {
	case <-r.runner.runs:
		t.Fatal("a turn opened on a refused event")
	default:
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
	r.app.TurnFinished(conv.ID(), "send", valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "disk"}, true, nil, eventFact(line, &ans))
	r.deliver()
	r.worker()
}

func notifyOwner(t *testing.T, r *rig, text string) {
	t.Helper()
	if _, err := r.app.NotifyOwner(context.Background(), r.app.ConversationID(), text, false); err != nil {
		t.Fatal(err)
	}
	r.worker()
}

// worker is one turn of the delivery worker Start runs: it attempts what is
// due only when a report woke it, so a report that forgot to wake it sends
// nothing here either.
func (r *rig) worker() {
	select {
	case <-r.app.wake:
		r.app.retryDeliveries(context.Background())
	default:
	}
}

// deliver runs the finished-turn delivery queue the way deliverWorker would,
// synchronously: the hook only enqueues, so a test that did not Start the
// app drains by hand before asserting what the worker would have sent.
func (r *rig) deliver() {
	r.app.drainDeliverQueue(context.Background())
}

func link(t *testing.T) aggregate.ChannelLink { return linkChat(t, "42") }

func linkChat(t *testing.T, id string) aggregate.ChannelLink {
	t.Helper()
	chat, err := valueobject.NewChatRef("telegram", id, "")
	if err != nil {
		t.Fatal(err)
	}
	l, err := aggregate.NewChannelLink(chat, "x", "Owner "+id, false, time.Now())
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

func TestEventNoReplyRaisesNoAlert(t *testing.T) {
	r := newRig(t, link(t))
	finishWith(t, r, enum.EventUrgent, valueobject.NoReply)
	if len(r.alerts.reports) != 0 || len(r.sender.sent) != 0 {
		t.Fatalf("NO_REPLY event alerted: alerts %v sent %v", r.alerts.reports, r.sender.sent)
	}
}

func TestEventReplyAlertsButDoesNotReportItselfToChats(t *testing.T) {
	r := newRig(t, link(t))
	finishWith(t, r, enum.EventUrgent, "Disk is full")
	if len(r.alerts.reports) != 1 || !r.alerts.reports[0] {
		t.Fatalf("alerts = %v, want one urgent", r.alerts.reports)
	}
	if len(r.sender.sent) != 0 || len(r.app.Status().Deliveries) != 0 {
		t.Fatalf("automatic chat report: sent %v deliveries %+v", r.sender.sent, r.app.Status().Deliveries)
	}
	notifyOwner(t, r, "Disk is full")
	d := r.app.Status().Deliveries
	if len(r.sender.sent) != 1 || len(d) != 1 || d[0].State != DeliverySent || d[0].ID == "" {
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
	notifyOwner(t, r, "report")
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
	notifyOwner(t, r, "report")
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

func TestSendingDeliveryIsNotEvictedMidSendAndFinishesSent(t *testing.T) {
	r := newRig(t, linkChat(t, "42"), linkChat(t, "43"), linkChat(t, "44"))
	st := &memState{}
	withState(t, r, st, nil, time.Time{})
	ctx := context.Background()
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	r.sender.onSend = func() {
		once.Do(func() { close(entered) })
		<-release
	}
	r.app.report(ctx, r.app.ConversationID(), "held", "held report", true)
	done := make(chan struct{})
	go func() {
		r.app.retryDeliveries(ctx)
		close(done)
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the held report never entered its send")
	}
	for i := range 51 {
		r.app.report(ctx, r.app.ConversationID(), fmt.Sprintf("flood-%02d", i), "flood", false)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the held send never finished")
	}
	inMemory, persisted := 0, 0
	for _, d := range r.app.Status().Deliveries {
		if d.MessageID == "held" && d.State == DeliverySent {
			inMemory++
		}
	}
	for _, d := range st.st.Deliveries {
		if d.MessageID == "held" && d.State == DeliverySent {
			persisted++
		}
	}
	if inMemory != 3 || persisted != 3 || len(r.sender.sent) != 3 {
		t.Fatalf("held deliveries after a 51-report flood on 3 chats: in memory %d, persisted %d, sends %d; want all 3 sent", inMemory, persisted, len(r.sender.sent))
	}
}

func TestSendingDeliverySurvivesCapAndRestartsUnknown(t *testing.T) {
	r := newRig(t, link(t))
	st := &memState{}
	withState(t, r, st, nil, time.Time{})
	ctx := context.Background()
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	r.sender.onSend = func() {
		once.Do(func() { close(entered) })
		<-release
	}
	r.app.report(ctx, r.app.ConversationID(), "held", "held report", false)
	done := make(chan struct{})
	go func() {
		r.app.retryDeliveries(ctx)
		close(done)
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the held report never entered its send")
	}
	for i := range 51 {
		r.app.report(ctx, r.app.ConversationID(), fmt.Sprintf("flood-%02d", i), "flood", false)
	}
	persistedSending := false
	for _, d := range st.st.Deliveries {
		if d.MessageID == "held" && d.State == DeliverySending {
			persistedSending = true
		}
	}
	if !persistedSending {
		close(release)
		<-done
		t.Fatal("the in-flight record was missing from the saved state before the restart")
	}
	left := &memState{st: st.st}
	next := newRig(t, link(t))
	withState(t, next, left, nil, time.Time{})
	foundUnknown := false
	for _, d := range next.app.Status().Deliveries {
		if d.MessageID == "held" && d.State == DeliveryUnknown {
			foundUnknown = true
		}
	}
	close(release)
	<-done
	if !foundUnknown {
		t.Fatalf("after restart deliveries = %+v; want the in-flight record as unknown, not missing", next.app.Status().Deliveries)
	}
}

func TestSupersedeKeepsTenRoutinePendingPerChat(t *testing.T) {
	r := newRig(t, linkChat(t, "42"), linkChat(t, "43"), linkChat(t, "44"))
	ctx := context.Background()
	for i := range 51 {
		r.app.report(ctx, r.app.ConversationID(), fmt.Sprintf("routine-%02d", i), "routine", false)
	}
	pending := map[string]int{}
	capacityFailures := 0
	for _, d := range r.app.Status().Deliveries {
		if d.State == DeliveryPending {
			pending[d.Chat]++
		}
		if d.State == DeliveryFailed && strings.Contains(d.Reason, "superseded by newer reports") && strings.Contains(d.Reason, "backlog") {
			capacityFailures++
		}
	}
	if len(pending) != 3 {
		t.Fatalf("pending chats = %v, want all three linked chats", pending)
	}
	for chat, count := range pending {
		if count != deliveryPendingPerChat {
			t.Fatalf("chat %s has %d pending, want exactly %d after 51 reports", chat, count, deliveryPendingPerChat)
		}
	}
	if capacityFailures == 0 {
		t.Fatalf("no superseded routine remained visible as failed with a capacity reason: %+v", r.app.Status().Deliveries)
	}
}

func TestSupersedeAcrossDistinctIncidentsKeepsNewestStates(t *testing.T) {
	r := newRig(t, link(t))
	ctx := context.Background()
	keys := []string{}
	for _, prefix := range []string{"runtime-failing-provider-", "runtime-failing-agent-"} {
		for _, id := range []string{"a", "b", "c", "d", "e"} {
			keys = append(keys, prefix+id)
		}
	}
	for _, key := range keys {
		r.app.report(ctx, r.app.ConversationID(), key, "incident "+key, false)
		*r.now = r.now.Add(time.Second)
	}
	r.app.report(ctx, r.app.ConversationID(), "runtime-failing-provider-f", "incident provider f", false)
	states := map[string]string{}
	reasons := map[string]string{}
	for _, d := range r.app.Status().Deliveries {
		states[d.MessageID] = d.State
		reasons[d.MessageID] = d.Reason
	}
	if states[keys[0]] != DeliveryFailed || !strings.Contains(reasons[keys[0]], "superseded by newer reports") || !strings.Contains(reasons[keys[0]], "backlog") {
		t.Fatalf("oldest distinct incident = state %q reason %q; want failed as a capacity supersede", states[keys[0]], reasons[keys[0]])
	}
	for _, key := range append(keys[1:], "runtime-failing-provider-f") {
		if states[key] != DeliveryPending {
			t.Fatalf("newest incident %s = %q; want pending", key, states[key])
		}
	}
	pending, failed := 0, 0
	for _, state := range states {
		if state == DeliveryPending {
			pending++
		}
		if state == DeliveryFailed {
			failed++
		}
	}
	if pending != deliveryPendingPerChat || failed != 1 {
		t.Fatalf("distinct incidents pending=%d failed=%d; want %d pending plus the oldest retained as failed", pending, failed, deliveryPendingPerChat)
	}
}

func TestUrgentPendingIsNeverSuperseded(t *testing.T) {
	r := newRig(t, link(t))
	ctx := context.Background()
	for i := range deliveryPendingPerChat + 1 {
		r.app.report(ctx, r.app.ConversationID(), fmt.Sprintf("urgent-%02d", i), "urgent", true)
	}
	pending, failed := 0, 0
	for _, d := range r.app.Status().Deliveries {
		if d.State == DeliveryPending {
			pending++
		}
		if d.State == DeliveryFailed {
			failed++
		}
	}
	if pending != deliveryPendingPerChat+1 || failed != 0 {
		t.Fatalf("urgent-only backlog pending=%d failed=%d; want %d pending and none superseded", pending, failed, deliveryPendingPerChat+1)
	}
}

func TestRuntimePendingAgesOutEvenBeforeItsRetryTime(t *testing.T) {
	r := newRig(t, link(t))
	chat := link(t).Chat()
	now := *r.now
	st := &memState{st: drepo.BossState{Deliveries: []*drepo.BossDelivery{{MessageID: "old", Chat: chat,
		State: DeliveryPending, Attempts: 1, CreatedAt: now.Add(-9 * time.Minute), NextAt: now.Add(2 * time.Hour), Text: "old"}}}}
	withState(t, r, st, nil, time.Time{})
	*r.now = now.Add(2*time.Minute + time.Second)
	r.app.retryDeliveries(context.Background())
	d := r.app.Status().Deliveries[0]
	if d.State != DeliveryFailed || !strings.Contains(d.Reason, deliveryMaxAge.String()) {
		t.Fatalf("aged pending = %+v; want failed with the maximum age named", d)
	}
}

func TestDeliveryCapStillTrimsTerminalRecords(t *testing.T) {
	r := newRig(t, link(t))
	chat := link(t).Chat()
	now := *r.now
	st := &memState{st: drepo.BossState{}}
	for i := range 55 {
		st.st.Deliveries = append(st.st.Deliveries, &drepo.BossDelivery{MessageID: fmt.Sprintf("terminal-%02d", i), Chat: chat,
			State: DeliverySent, Attempts: 1, CreatedAt: now.Add(time.Duration(i) * time.Second), Text: "old"})
	}
	withState(t, r, st, nil, time.Time{})
	r.app.report(context.Background(), r.app.ConversationID(), "new", "new report", false)
	d := r.app.Status().Deliveries
	if len(d) != 50 {
		t.Fatalf("deliveries after trimming terminal records = %d, want 50", len(d))
	}
	states := map[string]string{}
	for _, one := range d {
		states[one.MessageID] = one.State
	}
	if states["new"] != DeliveryPending || states["terminal-00"] != "" || states["terminal-06"] != DeliverySent {
		t.Fatalf("trimmed states missing new pending or kept the wrong terminal edge: len %d new %q terminal-00 %q terminal-06 %q", len(d), states["new"], states["terminal-00"], states["terminal-06"])
	}
}

func TestUnavailableChannelRetriesOnTheLadderThenFails(t *testing.T) {
	r := newRig(t, link(t))
	r.sender.up = false
	ctx := context.Background()
	notifyOwner(t, r, "report")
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
	notifyOwner(t, r, "report")
	*r.now = r.now.Add(time.Minute)
	r.app.retryDeliveries(context.Background())
	d := r.app.Status().Deliveries[0]
	if d.State != DeliveryUnknown || d.Attempts != 1 {
		t.Fatalf("= %+v; want unknown after one attempt", d)
	}
}

func TestHeartbeatCarriesWhereTheOwnerStandsAndTheChecklist(t *testing.T) {
	r := newRig(t)
	conv := r.rooms.convs[r.app.ConversationID()]
	add := func(role enum.Role, text string, at time.Time, ev bool) {
		m, _ := entity.NewMessage(role, text)
		m.SetCreatedAt(at)
		if ev {
			m.SetUserType(enum.LLMUserTypeEvent)
			m.SetEvent(valueobject.NewSystemEvent("disk.data", "disk", enum.EventRoutine, "Disk low"))
		} else if role == enum.RoleUser {
			m.SetUserType(enum.LLMUserTypeOrigin)
		}
		conv.Append(m)
	}
	base := *r.now
	add(enum.RoleUser, "deploy the site tonight", base.Add(-5*time.Hour), false)
	add(enum.RoleAssistant, "Will do.", base.Add(-5*time.Hour+time.Minute), false)
	add(enum.RoleUser, "disk detail", base.Add(-3*time.Hour), true)
	add(enum.RoleAssistant, "Disk /data is at 91%; cleaned the build cache.", base.Add(-3*time.Hour+2*time.Minute), false)
	add(enum.RoleUser, "beat", base.Add(-time.Hour), true)
	add(enum.RoleAssistant, valueobject.QuietReply, base.Add(-time.Hour+time.Minute), false)

	body := r.app.heartbeatBody()
	for _, want := range []string{
		"Sunday 2026-11-29 10:00", // the local clock, with the day
		"Owner last wrote to you: Sun 2026-11-29 05:00 (5h0m0s ago)",
		"You last said anything to the owner: Sun 2026-11-29 07:02 (2h58m0s ago)", // the quiet reply does not count
		"Disk /data is at 91%; cleaned the build cache.",
		"Your checklist (" + filepath.Join(r.cfg.Workspace, ChecklistFile) + ") is empty.",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("heartbeat body lacks %q:\n%s", want, body)
		}
	}

	if err := os.WriteFile(filepath.Join(r.cfg.Workspace, ChecklistFile), []byte("- confirm tonight's deploy finished\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if body := r.app.heartbeatBody(); !strings.Contains(body, "- confirm tonight's deploy finished") {
		t.Fatalf("heartbeat body lacks the checklist:\n%s", body)
	}
}

func TestHeartbeatIdentifiesBusyFusionRooms(t *testing.T) {
	r := newRig(t)
	const leadID = "c_lead"
	r.runner.busyRooms = map[string]bool{
		leadID: true, "c_sidekick": true, "c_critic": true, "c_prepared": true,
		"c_plain": true, r.app.WatchRoomID(): true,
	}
	for _, tc := range []struct {
		id, title string
		role      enum.RoomRole
	}{
		{leadID, "Lead", enum.RoomOwner},
		{"c_sidekick", "Sidekick", enum.RoomSidekick},
		{"c_critic", "Critic", enum.RoomCritic},
		{"c_prepared", "Reserved side", enum.RoomSidekick},
		{"c_plain", "Plain", enum.RoomOwner},
	} {
		conv, err := aggregate.NewConversation(tc.id)
		if err != nil {
			t.Fatal(err)
		}
		conv.SetTitle(tc.title)
		if tc.id == leadID {
			if err := conv.SetFusion("f_pair"); err != nil {
				t.Fatal(err)
			}
		}
		if tc.role.WorksForLead() {
			if err := conv.SetSideOf(tc.role, leadID); err != nil {
				t.Fatal(err)
			}
		}
		if tc.id == "c_prepared" {
			if err := conv.MarkSidePrepared(); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.rooms.Save(t.Context(), conv); err != nil {
			t.Fatal(err)
		}
	}
	body := r.app.heartbeatBody()
	rows := map[string]string{}
	for line := range strings.SplitSeq(body, "\n") {
		if name, details, ok := strings.Cut(line, ", last saved update "); ok {
			_, fusionRole, _ := strings.Cut(details, " — ")
			rows[name] = fusionRole
		}
	}
	want := map[string]string{
		"- Lead (" + leadID + ")": "fusion lead",
		"- Sidekick (c_sidekick)": "fusion sidekick of lead " + leadID,
		"- Critic (c_critic)":     "fusion critic of lead " + leadID,
		"- Plain (c_plain)":       "",
	}
	if !maps.Equal(rows, want) {
		t.Fatalf("snapshot rooms = %v, want %v\n%s", rows, want, body)
	}
}

func TestHeartbeatRunsInTheWatchRoomNotTheResident(t *testing.T) {
	r := newRig(t)
	watch := r.app.WatchRoomID()
	boss := r.app.ConversationID()
	if how, err := r.app.Heartbeat(context.Background()); err != nil || how != "turn" {
		t.Fatalf("Heartbeat = %q, %v; want turn", how, err)
	}
	if len(r.inbox.accepted) != 1 {
		t.Fatalf("accepted = %d, want the one heartbeat event", len(r.inbox.accepted))
	}
	if r.inbox.acceptedRoom[0] != watch {
		t.Fatalf("heartbeat accepted in %q, want the watch room %q", r.inbox.acceptedRoom[0], watch)
	}
	// The event line and the turn belong to the watch room; nothing may
	// land in the owner's thread. The turn opens on its own goroutine.
	<-r.runner.runs
	bossConv := r.rooms.convs[boss]
	for _, m := range bossConv.Messages() {
		if m.Event().Source == valueobject.EventSourceHeartbeat {
			t.Fatal("a heartbeat event line landed in the NusaBoss thread")
		}
	}
}

func TestBusyNusaBossDoesNotSkipHeartbeatBusyWatchDoes(t *testing.T) {
	r := newRig(t)
	watch := r.app.WatchRoomID()
	boss := r.app.ConversationID()
	// NusaBoss busy with the owner is no reason to skip: the run opens in
	// the watch room.
	r.runner.busyRooms = map[string]bool{boss: true}
	if how, _ := r.app.Heartbeat(context.Background()); how != "turn" {
		t.Fatalf("heartbeat with NusaBoss busy = %q, want turn", how)
	}
	<-r.runner.runs
	// The previous watch-room run still going is the one reason to skip.
	r.runner.busyRooms = map[string]bool{watch: true}
	if how, _ := r.app.Heartbeat(context.Background()); how != "dropped" {
		t.Fatalf("heartbeat with the watch run busy = %q, want dropped", how)
	}
	if st := r.app.Status(); st.Heartbeat.LastOutcome != HeartbeatSkipped {
		t.Fatalf("outcome = %q, want %q", st.Heartbeat.LastOutcome, HeartbeatSkipped)
	}
}

func TestQuietHoursSkipWithoutPressingIncident(t *testing.T) {
	r := newRig(t)
	n := time.Now()
	*r.now = time.Date(n.Year(), n.Month(), n.Day(), 2, 0, 0, 0, time.Local) // 02:00 owner-local
	if how, err := r.app.Heartbeat(context.Background()); err != nil || how != "" {
		t.Fatalf("night heartbeat = %q, %v; want a quiet skip", how, err)
	}
	if st := r.app.Status(); st.Heartbeat.LastOutcome != HeartbeatQuiet {
		t.Fatalf("outcome = %q, want %q", st.Heartbeat.LastOutcome, HeartbeatQuiet)
	}
	if len(r.inbox.accepted) != 0 {
		t.Fatal("a quiet-hours skip still wrote an event line")
	}
}

func TestQuietHoursRunWithUrgentOrNewIncident(t *testing.T) {
	r := newRig(t)
	n := time.Now()
	*r.now = time.Date(n.Year(), n.Month(), n.Day(), 2, 0, 0, 0, time.Local)
	// An urgent incident presses through the quiet hours.
	r.app.note(valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "disk full"))
	if how, _ := r.app.Heartbeat(context.Background()); how != "turn" {
		t.Fatalf("night heartbeat with urgent incident = %q, want turn", how)
	}
	<-r.runner.runs
}

func TestHeartbeatBodyTailIsBoundedAndTextOnly(t *testing.T) {
	r := newRig(t)
	boss := r.app.ConversationID()
	conv := r.rooms.convs[boss]
	// Ten owner exchanges, each with tool noise in between; the tail keeps
	// the newest six, text only.
	for i := range 10 {
		u, _ := entity.NewUserMessage(valueobject.UserInput{Text: fmt.Sprintf("owner line %d", i)})
		u.SetUserType(enum.LLMUserTypeOrigin)
		conv.Append(u)
		a, _ := entity.NewMessage(enum.RoleAssistant, fmt.Sprintf("reply %d", i))
		conv.Append(a)
	}
	body := r.app.heartbeatBody()
	if strings.Contains(body, "owner line 3") {
		t.Fatal("the tail reaches past six exchanges")
	}
	for _, want := range []string{"owner line 9", "reply 9", "owner line 4"} {
		if !strings.Contains(body, want) {
			t.Fatalf("tail misses %q", want)
		}
	}
	if len(body) > 20000 {
		t.Fatalf("heartbeat body = %d chars, want bounded", len(body))
	}
}

// heartbeatCopy is the report a finished watch-room turn left in the
// NusaBoss thread, or nil when none was copied.
func heartbeatCopy(t *testing.T, conv *aggregate.Conversation) *entity.Message {
	t.Helper()
	for _, m := range conv.Messages() {
		if m.Heartbeat().Set() {
			cp := m
			return &cp
		}
	}
	return nil
}

func TestHeartbeatReportCopiedIntoNusaBossWithMarker(t *testing.T) {
	r := newRig(t)
	watch := r.app.WatchRoomID()
	boss := r.app.ConversationID()
	// Simulate a finished heartbeat run in the watch room: the event line,
	// then a non-quiet reply.
	wconv := r.rooms.convs[watch]
	ev := valueobject.NewSystemEvent("heartbeat", valueobject.EventSourceHeartbeat, enum.EventRoutine, "Scheduled heartbeat check")
	u, _ := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	u.SetEvent(ev)
	wconv.Append(u)
	a, _ := entity.NewMessage(enum.RoleAssistant, "the disk is almost full")
	wconv.Append(a)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: valueobject.EventSourceHeartbeat}
	r.app.TurnFinished(watch, "send", origin, false, nil, eventFact(u, &a))
	r.deliver()
	copied := heartbeatCopy(t, r.rooms.convs[boss])
	if copied == nil {
		t.Fatal("no heartbeat-marked report in the NusaBoss thread")
	}
	if copied.Heartbeat().Room != watch || copied.Heartbeat().Run != a.ID() || copied.Heartbeat().Routine {
		t.Fatalf("marker = %+v, want room %q run %q finding", copied.Heartbeat(), watch, a.ID())
	}
	if copied.Content() != "the disk is almost full" {
		t.Fatalf("copied text = %q", copied.Content())
	}
	if len(r.alerts.reports) != 1 {
		t.Fatalf("alerts = %d, want the one report", len(r.alerts.reports))
	}
}

// A run that narrated mid-turn and closed with the report copies only the
// closing text — the mid-turn narration is not part of the answer.
func TestHeartbeatReportCopiesOnlyTheClosingText(t *testing.T) {
	r := newRig(t)
	watch := r.app.WatchRoomID()
	boss := r.app.ConversationID()
	wconv := r.rooms.convs[watch]
	ev := valueobject.NewSystemEvent("heartbeat", valueobject.EventSourceHeartbeat, enum.EventRoutine, "Scheduled heartbeat check")
	u, _ := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	u.SetEvent(ev)
	wconv.Append(u)
	a, _ := entity.NewMessage(enum.RoleAssistant, "mid-turn narrationthe disk is almost full")
	a.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "mid-turn narration"},
		{Kind: entity.MessagePartToolCall, ToolCallID: "c1"},
		{Kind: entity.MessagePartText, Text: "the disk is almost full"},
	})
	wconv.Append(a)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: valueobject.EventSourceHeartbeat}
	r.app.TurnFinished(watch, "send", origin, false, nil, eventFact(u, &a))
	r.deliver()
	copied := heartbeatCopy(t, r.rooms.convs[boss])
	if copied == nil {
		t.Fatal("no heartbeat-marked report in the NusaBoss thread")
	}
	if copied.Heartbeat().Routine {
		t.Fatal("a finding copy was flagged routine")
	}
	if copied.Content() != "the disk is almost full" {
		t.Fatalf("copied text = %q; want only the closing text", copied.Content())
	}
}

// A run that narrated mid-turn and closed with HEARTBEAT_OK is routine:
// exactly one flagged copy reaches the thread for the fold — the closing
// text only — nothing alerts, and the copy stays out of replay and the
// token estimate.
func TestNarratedQuietHeartbeatWritesOneRoutineCopy(t *testing.T) {
	r := newRig(t)
	watch := r.app.WatchRoomID()
	boss := r.app.ConversationID()
	wconv := r.rooms.convs[watch]
	ev := valueobject.NewSystemEvent("heartbeat", valueobject.EventSourceHeartbeat, enum.EventRoutine, "Scheduled heartbeat check")
	u, _ := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	u.SetEvent(ev)
	wconv.Append(u)
	a, _ := entity.NewMessage(enum.RoleAssistant, "checking thingsHEARTBEAT_OK")
	a.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "checking things"},
		{Kind: entity.MessagePartToolCall, ToolCallID: "c1"},
		{Kind: entity.MessagePartText, Text: valueobject.QuietReply},
	})
	wconv.Append(a)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: valueobject.EventSourceHeartbeat}
	before := r.rooms.convs[boss].EstimatedTokens()
	r.app.TurnFinished(watch, "send", origin, false, nil, eventFact(u, &a))
	r.deliver()
	bconv := r.rooms.convs[boss]
	copied := heartbeatCopy(t, bconv)
	if copied == nil {
		t.Fatal("no heartbeat-marked copy in the NusaBoss thread")
	}
	if !copied.Heartbeat().IsRoutine() {
		t.Fatalf("copy heartbeat = %+v, want routine", copied.Heartbeat())
	}
	if copied.Content() != valueobject.QuietReply {
		t.Fatalf("copied text = %q; want only the closing ack", copied.Content())
	}
	if len(r.alerts.reports) != 0 {
		t.Fatal("a routine heartbeat raised an alert")
	}
	for _, m := range bconv.ModelReplay() {
		if m.Heartbeat().IsRoutine() {
			t.Fatal("the routine copy reached model replay")
		}
	}
	if got := bconv.EstimatedTokens(); got != before {
		t.Fatalf("EstimatedTokens = %d, want unchanged %d", got, before)
	}
}

// The bare quiet token is the same routine copy: one flagged line for the
// fold, no alert, nothing else in the thread.
func TestQuietHeartbeatWritesOneRoutineCopy(t *testing.T) {
	r := newRig(t)
	watch := r.app.WatchRoomID()
	boss := r.app.ConversationID()
	wconv := r.rooms.convs[watch]
	ev := valueobject.NewSystemEvent("heartbeat", valueobject.EventSourceHeartbeat, enum.EventRoutine, "Scheduled heartbeat check")
	u, _ := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	u.SetEvent(ev)
	wconv.Append(u)
	a, _ := entity.NewMessage(enum.RoleAssistant, valueobject.QuietReply)
	wconv.Append(a)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: valueobject.EventSourceHeartbeat}
	r.app.TurnFinished(watch, "send", origin, false, nil, eventFact(u, &a))
	r.deliver()
	msgs := r.rooms.convs[boss].Messages()
	if len(msgs) != 1 {
		t.Fatalf("NusaBoss thread = %d messages after a quiet heartbeat, want the one routine copy", len(msgs))
	}
	if hb := msgs[0].Heartbeat(); !hb.IsRoutine() || hb.Room != watch || hb.Run != a.ID() {
		t.Fatalf("copy heartbeat = %+v, want the routine ref to run %q", hb, a.ID())
	}
	if len(r.alerts.reports) != 0 {
		t.Fatal("a quiet heartbeat raised an alert")
	}
}

// A finding closes with its report link: the copy keeps the closing text
// verbatim — the shared-workspace Markdown link included — flagged as a
// finding, and it alerts once.
func TestHeartbeatFindingCopyKeepsClosingLink(t *testing.T) {
	r := newRig(t)
	watch := r.app.WatchRoomID()
	boss := r.app.ConversationID()
	wconv := r.rooms.convs[watch]
	ev := valueobject.NewSystemEvent("heartbeat", valueobject.EventSourceHeartbeat, enum.EventRoutine, "Scheduled heartbeat check")
	u, _ := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	u.SetEvent(ev)
	wconv.Append(u)
	closing := "Disk /data is at 91%.\n\nFull check: [heartbeat report](reports/2026-11-29.md)"
	a, _ := entity.NewMessage(enum.RoleAssistant, "narration"+closing)
	a.SetParts([]entity.MessagePart{
		{Kind: entity.MessagePartText, Text: "narration"},
		{Kind: entity.MessagePartToolCall, ToolCallID: "c1"},
		{Kind: entity.MessagePartText, Text: closing},
	})
	wconv.Append(a)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: valueobject.EventSourceHeartbeat}
	r.app.TurnFinished(watch, "send", origin, false, nil, eventFact(u, &a))
	r.deliver()
	copied := heartbeatCopy(t, r.rooms.convs[boss])
	if copied == nil {
		t.Fatal("no heartbeat-marked copy in the NusaBoss thread")
	}
	if copied.Heartbeat().Routine || !copied.Heartbeat().Set() {
		t.Fatalf("copy heartbeat = %+v, want a set finding ref", copied.Heartbeat())
	}
	if copied.Content() != closing {
		t.Fatalf("copied text = %q; want the closing text with its link", copied.Content())
	}
	if len(r.alerts.reports) != 1 {
		t.Fatalf("alerts = %d, want the one finding report", len(r.alerts.reports))
	}
}

// A heartbeat run that never answered copies nothing and alerts nothing;
// a failed one takes the unchanged failure path.
func TestHeartbeatBlankAndFailedWritesNothing(t *testing.T) {
	r := newRig(t)
	watch := r.app.WatchRoomID()
	boss := r.app.ConversationID()
	wconv := r.rooms.convs[watch]
	ev := valueobject.NewSystemEvent("heartbeat", valueobject.EventSourceHeartbeat, enum.EventRoutine, "Scheduled heartbeat check")
	u, _ := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	u.SetEvent(ev)
	wconv.Append(u)
	origin := valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: valueobject.EventSourceHeartbeat}
	r.app.TurnFinished(watch, "send", origin, false, nil, eventFact(u, nil))
	r.deliver()
	if n := len(r.rooms.convs[boss].Messages()); n != 0 {
		t.Fatalf("NusaBoss thread = %d messages after a silent run, want none", n)
	}
	if len(r.alerts.reports) != 0 {
		t.Fatal("a silent run raised an alert")
	}
	// A failed run takes the unchanged harness path: counted as an incident,
	// no copy, no alert below the routine threshold.
	r.app.TurnFinished(watch, "send", origin, false, errors.New("429 rate limited"), eventFact(u, nil))
	r.deliver()
	if n := len(r.rooms.convs[boss].Messages()); n != 0 {
		t.Fatalf("NusaBoss thread = %d messages after a failed run, want none", n)
	}
	if incident(r, failingKey) == nil {
		t.Fatal("a failed run opened no failing incident")
	}
	if len(r.alerts.reports) != 0 {
		t.Fatal("one routine failure raised an alert")
	}
}

// After a routine copy lands, the next heartbeat's snapshot still names
// the last finding — the acknowledgement is not a report and never enters
// the tail the model reads.
func TestHeartbeatSnapshotNamesFindingNotRoutineAck(t *testing.T) {
	r := newRig(t)
	boss := r.app.ConversationID()
	conv := r.rooms.convs[boss]
	report := "Deploy finished; the site is live.\n\nDetails: [check](reports/deploy.md)"
	// The shape the resident room holds: an event line answered by a
	// finding copy, then a routine acknowledgement copy.
	line, _ := entity.NewUserMessage(valueobject.UserInput{Text: "body"})
	line.SetUserType(enum.LLMUserTypeEvent)
	line.SetEvent(valueobject.NewSystemEvent("disk.data", "disk", enum.EventRoutine, "Disk low"))
	conv.Append(line)
	finding, _ := entity.NewMessage(enum.RoleAssistant, report)
	finding.SetHeartbeat(valueobject.HeartbeatRef{Room: "c_watch", Run: "run_finding"})
	conv.Append(finding)
	routine, _ := entity.NewMessage(enum.RoleAssistant, valueobject.QuietReply)
	routine.SetHeartbeat(valueobject.HeartbeatRef{Room: "c_watch", Run: "run_routine", Routine: true})
	conv.Append(routine)

	body := r.app.heartbeatBody()
	if !strings.Contains(body, "Your last event report") || !strings.Contains(body, report) {
		t.Fatalf("snapshot lost the finding report:\n%s", body)
	}
	// The token appears once — in the run instruction itself; the routine
	// copy's line never reaches the snapshot.
	if n := strings.Count(body, valueobject.QuietReply); n != 1 {
		t.Fatalf("snapshot carries the routine acknowledgement %d times:\n%s", n, body)
	}
}

func TestHeartbeatResetsTheWatchRoomsAgentSession(t *testing.T) {
	r := newRig(t)
	watch := r.app.WatchRoomID()
	wconv := r.rooms.convs[watch]
	if err := wconv.BindAgent("claude"); err != nil {
		t.Fatal(err)
	}
	wconv.SetAgentSession("session-from-last-run")
	if how, err := r.app.Heartbeat(context.Background()); err != nil || how != "turn" {
		t.Fatalf("Heartbeat = %q, %v; want turn", how, err)
	}
	<-r.runner.runs
	if got := wconv.AgentSession(); got != "" {
		t.Fatalf("agent session = %q, want dropped before the run", got)
	}
}

func TestNonHeartbeatEventsStillRunInTheResident(t *testing.T) {
	r := newRig(t)
	boss := r.app.ConversationID()
	watch := r.app.WatchRoomID()
	ev := valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Disk full")
	how, err := r.app.Deliver(context.Background(), ev, "detail")
	if err != nil || how != "turn" {
		t.Fatalf("Deliver = %q, %v; want turn", how, err)
	}
	<-r.runner.runs
	if len(r.inbox.acceptedRoom) != 1 || r.inbox.acceptedRoom[0] != boss {
		t.Fatalf("event accepted in %v, want the resident %q, never the watch room %q", r.inbox.acceptedRoom, boss, watch)
	}
}
