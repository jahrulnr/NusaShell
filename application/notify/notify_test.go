package appnotify

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeSender records deliveries made through the production App constructor.
type fakeSender struct {
	mu        sync.Mutex
	available atomic.Bool
	got       []dservice.Notification
	deadlines []time.Duration
	hook      func(context.Context, dservice.Notification) error
}

func newFakeSender() *fakeSender {
	f := &fakeSender{}
	f.available.Store(true)
	return f
}

func (f *fakeSender) Name() string    { return "fake" }
func (f *fakeSender) Available() bool { return f.available.Load() }
func (f *fakeSender) Reason() string  { return "nowhere" }
func (f *fakeSender) Notify(ctx context.Context, n dservice.Notification) (dservice.NotificationReceipt, error) {
	f.mu.Lock()
	f.got = append(f.got, n)
	if deadline, ok := ctx.Deadline(); ok {
		f.deadlines = append(f.deadlines, time.Until(deadline))
	}
	hook := f.hook
	f.mu.Unlock()
	if hook != nil {
		return dservice.NotificationReceipt{}, hook(ctx, n)
	}
	return dservice.NotificationReceipt{}, nil
}

func (f *fakeSender) take() []dservice.Notification {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]dservice.Notification(nil), f.got...)
}

func (f *fakeSender) remaining() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Duration(nil), f.deadlines...)
}

type fakeRooms struct {
	mu     sync.Mutex
	titles map[string]string
}

func (r *fakeRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, ok := r.titles[id]; ok {
		return drepo.ConversationInfo{ID: id, Title: t}, nil
	}
	return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
}

type changingRooms struct {
	mu     sync.Mutex
	titles []string
	calls  int
}

func (r *changingRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	title := "missing revision"
	if len(r.titles) > 0 {
		title = r.titles[0]
		r.titles = r.titles[1:]
	}
	return drepo.ConversationInfo{ID: id, Title: title}, nil
}

func (r *changingRooms) lookedUp() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func setupWithSender(t *testing.T, enabled bool, s *fakeSender) *App {
	t.Helper()
	rooms := &fakeRooms{titles: map[string]string{"c_1": "Refactor the hub", "c_2": "Other room"}}
	return New(s, func() bool { return enabled }, rooms, "NusaShell", nil)
}

func setup(t *testing.T, enabled bool) (*App, *fakeSender) {
	t.Helper()
	s := newFakeSender()
	return setupWithSender(t, enabled, s), s
}

func waitFor(t *testing.T, s *fakeSender, count int) []dservice.Notification {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := s.take(); len(got) >= count {
			return got
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d notifications; got %+v", count, s.take())
	return nil
}

func assertSilent(t *testing.T, senders ...*fakeSender) {
	t.Helper()
	time.Sleep(30 * time.Millisecond)
	for _, s := range senders {
		if got := s.take(); len(got) != 0 {
			t.Fatalf("must not notify: %+v", got)
		}
	}
}

func approvalEvent(t *testing.T, id string) event.TurnEvent {
	t.Helper()
	req, err := valueobject.NewApprovalRequest(id, "call_1", "Run go test", "", enum.ToolActionExecute,
		[]valueobject.ApprovalOption{{ID: "yes", Name: "Allow", Choice: enum.ApprovalAllowOnce}})
	if err != nil {
		t.Fatal(err)
	}
	return event.NewApprovalEvent(req)
}

func TestSourceClassificationAndStandaloneKeyShapes(t *testing.T) {
	app, s := setup(t, true)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	app.TurnFinished("c_1", "edit", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, apperror.New(502, "upstream is down", nil), valueobject.TurnFact{})
	app.TurnEvent("c_1", approvalEvent(t, "apr_1"))
	app.Report("c_1", "routine report", false)
	app.Report("c_1", "urgent report", true)
	app.AutomationRan("Nightly", enum.RunCompleted, "")
	app.UpdateAvailable("1.2.3")
	if err := app.Test(context.Background()); err != nil {
		t.Fatal(err)
	}

	got := waitFor(t, s, 8)
	if len(got) != 8 {
		t.Fatalf("got %d notifications, want 8: %+v", len(got), got)
	}
	patterns := map[dservice.NotificationCategory]*regexp.Regexp{
		dservice.CategoryReplyReady: regexp.MustCompile(`^reply-ready:c_1$`),
		dservice.CategoryTurnFailed: regexp.MustCompile(`^turn-failed:c_1:[0-9a-f]{32}:[0-9]+$`),
		dservice.CategoryApproval:   regexp.MustCompile(`^approval:apr_1:[0-9a-f]{32}:[0-9]+$`),
		dservice.CategoryBossReport: regexp.MustCompile(`^boss-report:[0-9a-f]{32}:[0-9]+$`),
		dservice.CategoryBossUrgent: regexp.MustCompile(`^boss-urgent:[0-9a-f]{32}:[0-9]+$`),
		dservice.CategoryAutomation: regexp.MustCompile(`^automation:[0-9a-f]{32}:[0-9]+$`),
		dservice.CategoryUpdate:     regexp.MustCompile(`^update:1\.2\.3:[0-9a-f]{32}:[0-9]+$`),
		dservice.CategoryTest:       regexp.MustCompile(`^test:[0-9a-f]{32}:[0-9]+$`),
	}
	seen := map[dservice.NotificationCategory]bool{}
	for _, n := range got {
		pattern := patterns[n.Category]
		if pattern == nil || !pattern.MatchString(n.Key) {
			t.Errorf("category/key = %s/%q, want %v", n.Category, n.Key, pattern)
		}
		if err := n.Validate(); err != nil {
			t.Errorf("production notification invalid: %+v: %v", n, err)
		}
		seen[n.Category] = true
	}
	for category := range patterns {
		if !seen[category] {
			t.Errorf("missing category %s", category)
		}
	}
}

func TestStandaloneDeliveriesAreUniqueAndContainNoPresentation(t *testing.T) {
	app, s := setup(t, true)
	secret := "credential-must-not-be-in-key"
	for range 3 {
		app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, apperror.New(502, secret, nil), valueobject.TurnFact{})
		app.TurnEvent("c_1", approvalEvent(t, "apr_same"))
		app.Report("c_1", secret, true)
	}
	got := waitFor(t, s, 9)
	keys := make(map[string]bool)
	for _, n := range got {
		if keys[n.Key] {
			t.Fatalf("standalone key repeated: %q", n.Key)
		}
		keys[n.Key] = true
		if strings.Contains(n.Key, secret) {
			t.Fatalf("presentation leaked into key: %q", n.Key)
		}
	}
}

func TestStandaloneSequenceIsUniqueAcrossAppInstances(t *testing.T) {
	s1 := newFakeSender()
	s2 := newFakeSender()
	app1 := setupWithSender(t, true, s1)
	app2 := setupWithSender(t, true, s2)
	app1.Report("c_1", "one", false)
	app2.Report("c_1", "two", false)
	first := waitFor(t, s1, 1)[0]
	second := waitFor(t, s2, 1)[0]
	if first.Key == second.Key {
		t.Fatalf("process sequence repeated across App instances: %q", first.Key)
	}
}

func TestRoutineKeyIsStablePerRoom(t *testing.T) {
	app, s := setup(t, true)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	first := waitFor(t, s, 1)[0]
	app.TurnFinished("c_1", "edit", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	second := waitFor(t, s, 2)[1]
	app.TurnFinished("c_2", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	third := waitFor(t, s, 3)[2]
	if first.Key != "reply-ready:c_1" || second.Key != first.Key {
		t.Fatalf("same-room routine keys = %q, %q", first.Key, second.Key)
	}
	if third.Key != "reply-ready:c_2" || third.Key == first.Key {
		t.Fatalf("different-room routine keys = %q, %q", first.Key, third.Key)
	}
}

func TestMachineTurnsStaySilent(t *testing.T) {
	app, s := setup(t, true)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginCompletion}, false, nil, valueobject.TurnFact{})
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}, false, nil, valueobject.TurnFact{})
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginEvent}, false, nil, valueobject.TurnFact{})
	app.TurnEvent("c_1", event.TurnEvent{})
	assertSilent(t, s)
}

func TestConversationTurnStillNotifies(t *testing.T) {
	for _, kind := range []enum.TurnOriginKind{enum.TurnOriginConversation, enum.TurnOriginBoard} {
		t.Run(kind.String(), func(t *testing.T) {
			app, s := setup(t, true)
			app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: kind}, false, nil, valueobject.TurnFact{})
			got := waitFor(t, s, 1)
			if len(got) != 1 || got[0].Category != dservice.CategoryReplyReady {
				t.Fatalf("a %s turn's reply should notify: %+v", kind, got)
			}
		})
	}
}

func TestWebTurnEndNotifiesWithRoomTitle(t *testing.T) {
	app, s := setup(t, true)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	got := waitFor(t, s, 1)
	if len(got) != 1 || got[0].Title != "Reply ready" || got[0].Body != "Refactor the hub" {
		t.Fatalf("got %+v", got)
	}
	if got[0].Urgency != dservice.UrgencyNormal {
		t.Fatalf("a finished turn is plain info: %+v", got[0])
	}
}

func TestExternalAndCancelledTurnsStaySilent(t *testing.T) {
	app, s := setup(t, true)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, true, nil, valueobject.TurnFact{})
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, apperror.New(408, "turn canceled", nil), valueobject.TurnFact{})
	assertSilent(t, s)
}

func TestFailedTurnIsProtectedNormalUrgencyError(t *testing.T) {
	app, s := setup(t, true)
	app.TurnFinished("c_1", "edit", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, apperror.New(502, "upstream is down", nil), valueobject.TurnFact{})
	got := waitFor(t, s, 1)
	if len(got) != 1 || got[0].Title != "Turn failed" || got[0].Category != dservice.CategoryTurnFailed {
		t.Fatalf("got %+v", got)
	}
	if !got[0].Category.Protected() || got[0].Urgency != dservice.UrgencyNormal {
		t.Fatalf("failed turn policy/presentation = %+v", got[0])
	}
}

func TestApprovalIsCriticalProtectedQuestion(t *testing.T) {
	app, s := setup(t, true)
	app.TurnEvent("c_1", approvalEvent(t, "apr_1"))
	got := waitFor(t, s, 1)
	if len(got) != 1 || got[0].Title != "Approval needed" || got[0].Category != dservice.CategoryApproval {
		t.Fatalf("got %+v", got)
	}
	if !got[0].Category.Protected() || got[0].Urgency != dservice.UrgencyCritical {
		t.Fatalf("approval policy/presentation = %+v", got[0])
	}
}

func TestAutomationOutcomes(t *testing.T) {
	app, s := setup(t, true)
	app.AutomationRan("Nightly", enum.RunCompleted, "")
	app.AutomationRan("Nightly", enum.RunFailed, "the agent died")
	app.AutomationRan("Nightly", enum.RunInterrupted, "server stopped")
	got := waitFor(t, s, 2)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	byTitle := map[string]dservice.Notification{}
	for _, n := range got {
		byTitle[n.Title] = n
	}
	finished, failed := byTitle["Automation finished"], byTitle["Automation failed"]
	if finished.Category != dservice.CategoryAutomation || finished.Urgency != dservice.UrgencyNormal {
		t.Fatalf("completed = %+v", finished)
	}
	if failed.Category != dservice.CategoryAutomation || failed.Urgency != dservice.UrgencyNormal {
		t.Fatalf("a failing schedule must not stack sticky notifications: %+v", failed)
	}
}

func TestMutedDisabledAndUnavailableSendNothing(t *testing.T) {
	app, s := setup(t, false)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	app2, s2 := setup(t, true)
	app2.Mute()
	app2.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	app3, s3 := setup(t, true)
	s3.available.Store(false)
	app3.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	assertSilent(t, s, s2, s3)
}

func TestTestRouteIgnoresDisabledSettingButHonorsMute(t *testing.T) {
	app, s := setup(t, false)
	if err := app.Test(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := waitFor(t, s, 1); len(got) != 1 || got[0].Category != dservice.CategoryTest {
		t.Fatalf("test delivery = %+v", got)
	}
	app.Mute()
	if err := app.Test(context.Background()); err == nil {
		t.Fatal("muted test route must not send")
	}
}

func TestUpdateAvailableNotifies(t *testing.T) {
	app, s := setup(t, true)
	app.UpdateAvailable("1.2.3")
	got := waitFor(t, s, 1)
	if len(got) != 1 || got[0].Title != "Update available" || got[0].Category != dservice.CategoryUpdate {
		t.Fatalf("got %+v", got)
	}
	if got[0].Body == "" || got[0].Icon != "system-software-update" || got[0].Urgency != dservice.UrgencyLow {
		t.Fatalf("update notification body/icon/urgency = %+v", got[0])
	}
}

func TestRoomTitleFailureKeepsRoutineIdentity(t *testing.T) {
	s := newFakeSender()
	rooms := &fakeRooms{titles: map[string]string{}}
	app := New(s, func() bool { return true }, rooms, "NusaShell", nil)
	app.TurnFinished("missing", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	got := waitFor(t, s, 1)
	if got[0].Body != "Untitled thread" || got[0].Key != "reply-ready:missing" {
		t.Fatalf("fallback changed identity or title: %+v", got[0])
	}
}

func TestRoutineSuccessorSupersedesOnlyPendingRevision(t *testing.T) {
	s := newFakeSender()
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	s.hook = func(context.Context, dservice.Notification) error {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return nil
	}
	rooms := &changingRooms{titles: []string{"first", "successor", "must-not-lookup"}}
	app := New(s, func() bool { return true }, rooms, "NusaShell", nil)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first routine send did not start")
	}
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	if got := s.take(); len(got) != 1 {
		t.Fatalf("routine sends overlapped: %+v", got)
	}
	// The successor waits, so its 20-second backend timeout has not started.
	time.Sleep(100 * time.Millisecond)
	close(release)
	got := waitFor(t, s, 2)
	if len(got) != 2 || got[0].Body != "first" || got[1].Body != "successor" {
		t.Fatalf("in-flight/pending routine order = %+v", got)
	}
	time.Sleep(30 * time.Millisecond)
	if len(s.take()) != 2 || rooms.lookedUp() != 2 {
		t.Fatalf("superseded pending revision was delivered: sends=%+v lookups=%v", s.take(), rooms.lookedUp())
	}
	if got[0].Key != got[1].Key {
		t.Fatalf("routine replacement key changed: %q, %q", got[0].Key, got[1].Key)
	}
	remaining := s.remaining()
	if len(remaining) != 2 || remaining[1] < 19*time.Second {
		t.Fatalf("successor timeout started while queued: %v", remaining)
	}
}

func TestDifferentRoutineRoomsDoNotShareALossyQueue(t *testing.T) {
	s := newFakeSender()
	started := make(chan struct{})
	release := make(chan struct{})
	s.hook = func(_ context.Context, n dservice.Notification) error {
		if n.Key == "reply-ready:c_1" {
			close(started)
			<-release
		}
		return nil
	}
	app := setupWithSender(t, true, s)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first room did not start")
	}
	app.TurnFinished("c_2", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	got := waitFor(t, s, 2)
	if len(got) != 2 || got[1].Key != "reply-ready:c_2" {
		t.Fatalf("second room waited behind first: %+v", got)
	}
	close(release)
}

func TestProtectedAndStandaloneDeliveriesBypassRoutineLane(t *testing.T) {
	s := newFakeSender()
	started := make(chan struct{})
	release := make(chan struct{})
	s.hook = func(_ context.Context, n dservice.Notification) error {
		if n.Category == dservice.CategoryReplyReady {
			close(started)
			<-release
		}
		return nil
	}
	app := setupWithSender(t, true, s)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("routine did not start")
	}
	app.TurnEvent("c_1", approvalEvent(t, "apr_1"))
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, apperror.New(502, "boom", nil), valueobject.TurnFact{})
	app.Report("c_1", "urgent", true)
	got := waitFor(t, s, 4)
	if len(got) != 4 {
		t.Fatalf("protected/standalone deliveries were collapsed: %+v", got)
	}
	keys := make(map[string]bool)
	for _, n := range got {
		if keys[n.Key] {
			t.Fatalf("delivery key repeated: %q", n.Key)
		}
		keys[n.Key] = true
	}
	close(release)
}

func TestBackendFailureIsNotRetried(t *testing.T) {
	s := newFakeSender()
	s.hook = func(context.Context, dservice.Notification) error { return errors.New("daemon rejected") }
	app := setupWithSender(t, true, s)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	waitFor(t, s, 1)
	time.Sleep(30 * time.Millisecond)
	if got := s.take(); len(got) != 1 {
		t.Fatalf("backend failure was retried: %+v", got)
	}
}

func TestConcurrentRoutineAdmissionKeepsOneInFlightAndOneSuccessor(t *testing.T) {
	s := newFakeSender()
	started := make(chan struct{})
	release := make(chan struct{})
	var active, maxActive atomic.Int32
	s.hook = func(context.Context, dservice.Notification) error {
		n := active.Add(1)
		for old := maxActive.Load(); n > old && !maxActive.CompareAndSwap(old, n); old = maxActive.Load() {
		}
		defer active.Add(-1)
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		return nil
	}
	app := setupWithSender(t, true, s)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("routine did not start")
	}
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			app.TurnFinished("c_1", fmt.Sprintf("send-%d", i), valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
		})
	}
	wg.Wait()
	if got := s.take(); len(got) != 1 {
		t.Fatalf("concurrent routine sends overlapped: %+v", got)
	}
	close(release)
	waitFor(t, s, 2)
	time.Sleep(20 * time.Millisecond)
	if got := s.take(); len(got) != 2 {
		t.Fatalf("pending successor was not capped at one: %+v", got)
	}
	if maxActive.Load() != 1 {
		t.Fatalf("max concurrent routine sends = %d, want 1", maxActive.Load())
	}
}
