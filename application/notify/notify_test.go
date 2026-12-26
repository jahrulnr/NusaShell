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

	appcontact "github.com/jahrulnr/nusashell/application/contact"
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
	roles  map[string]drepo.ConversationInfo
}

func (r *fakeRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	title, hasTitle := r.titles[id]
	role, hasRole := r.roles[id]
	if !hasTitle && !hasRole {
		return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
	}
	info := drepo.ConversationInfo{ID: id, Title: title, SidekickOf: role.SidekickOf, WorkerOf: role.WorkerOf, WatchOf: role.WatchOf}
	return info, nil
}

// failingRooms answers every lookup with an error, for the fail-open path.
type failingRooms struct{}

func (failingRooms) Info(context.Context, string) (drepo.ConversationInfo, error) {
	return drepo.ConversationInfo{}, errors.New("store unavailable")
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

func waitForMatch(t *testing.T, s *fakeSender, match func(dservice.Notification) bool) dservice.Notification {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, n := range s.take() {
			if match(n) {
				return n
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for matching notification; got %+v", s.take())
	return dservice.Notification{}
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

func TestSilentChannelTurnDoesNotNotify(t *testing.T) {
	app, s := setup(t, true)
	src := valueobject.ChatSource{Channel: "telegram", Actor: &valueobject.ChannelActor{ChatID: "1"}}
	fact := valueobject.TurnFact{Channel: &valueobject.ChannelTurnFact{
		Source: src, ReplyID: "m1", ReplyText: "",
	}}
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, false, nil, fact)
	assertSilent(t, s)
	spoken := valueobject.TurnFact{Channel: &valueobject.ChannelTurnFact{
		Source: src, ReplyID: "m2", ReplyText: "hello",
	}}
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, false, nil, spoken)
	waitFor(t, s, 1)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, false, apperror.New(502, "boom", nil), spoken)
	waitForMatch(t, s, func(n dservice.Notification) bool { return n.Title == "Turn failed" })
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
	patterns := map[enum.NotificationCategory]*regexp.Regexp{
		enum.NotificationReplyReady: regexp.MustCompile(`^reply-ready$`),
		enum.NotificationTurnFailed: regexp.MustCompile(`^turn-failed:c_1:[0-9a-f]{32}:[0-9]+$`),
		enum.NotificationApproval:   regexp.MustCompile(`^approval:apr_1:[0-9a-f]{32}:[0-9]+$`),
		enum.NotificationBossReport: regexp.MustCompile(`^boss-report$`),
		enum.NotificationBossUrgent: regexp.MustCompile(`^boss-urgent:[0-9a-f]{32}:[0-9]+$`),
		enum.NotificationAutomation: regexp.MustCompile(`^automation$`),
		enum.NotificationUpdate:     regexp.MustCompile(`^update$`),
		enum.NotificationTest:       regexp.MustCompile(`^test:[0-9a-f]{32}:[0-9]+$`),
	}
	seen := map[enum.NotificationCategory]bool{}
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
	app1.Report("c_1", "one", true)
	app2.Report("c_1", "two", true)
	first := waitFor(t, s1, 1)[0]
	second := waitFor(t, s2, 1)[0]
	if first.Key == second.Key {
		t.Fatalf("process sequence repeated across App instances: %q", first.Key)
	}
}

func TestReplyRollupUsesOneStableKeyAcrossRooms(t *testing.T) {
	app, s := setup(t, true)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	first := waitFor(t, s, 1)[0]
	app.TurnFinished("c_1", "edit", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	second := waitFor(t, s, 2)[1]
	app.TurnFinished("c_2", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	third := waitFor(t, s, 3)[2]
	if first.Key != "reply-ready" || second.Key != first.Key || third.Key != first.Key {
		t.Fatalf("reply rollup keys = %q, %q, %q", first.Key, second.Key, third.Key)
	}
	if third.Title != "3 replies ready" || !strings.Contains(third.Body, "Other room") || !strings.Contains(third.Body, "3 replies across 2 rooms since startup") {
		t.Fatalf("third rollup presentation = %+v", third)
	}
}

func TestReplyRollupListsLatestRoomsAndCount(t *testing.T) {
	s := newFakeSender()
	rooms := &fakeRooms{titles: map[string]string{
		"c_1": "First room", "c_2": "Second room", "c_3": "Third room", "c_4": "Fourth room",
	}}
	app := New(s, func() bool { return true }, rooms, "NusaShell", nil)
	for _, id := range []string{"c_1", "c_2", "c_3", "c_4"} {
		app.TurnFinished(id, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	}
	rollup := waitForMatch(t, s, func(n dservice.Notification) bool {
		return n.Category == enum.NotificationReplyReady && n.Title == "4 replies ready"
	})
	if rollup.Key != "reply-ready" {
		t.Fatalf("reply rollup key = %q", rollup.Key)
	}
	for _, part := range []string{"Fourth room", "Third room", "Second room", "+1 more rooms", "4 replies across 4 rooms since startup"} {
		if !strings.Contains(rollup.Body, part) {
			t.Fatalf("reply rollup body missing %q: %+v", part, rollup)
		}
	}
	if strings.Contains(rollup.Body, "First room") {
		t.Fatalf("older room was not bounded out of the visible list: %+v", rollup)
	}
	for _, n := range s.take() {
		if n.Key != "reply-ready" {
			t.Fatalf("reply burst used multiple logical keys: %+v", s.take())
		}
	}
}

func TestMachineTurnsStaySilent(t *testing.T) {
	app, s := setup(t, true)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginCompletion}, false, nil, valueobject.TurnFact{})
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginAutomation, Name: "nightly"}, false, nil, valueobject.TurnFact{})
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginEvent}, false, nil, valueobject.TurnFact{})
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginContinue}, false, nil, valueobject.TurnFact{})
	app.TurnEvent("c_1", event.TurnEvent{})
	assertSilent(t, s)
}

func TestConversationTurnStillNotifies(t *testing.T) {
	for _, kind := range []enum.TurnOriginKind{enum.TurnOriginConversation, enum.TurnOriginBoard} {
		t.Run(kind.String(), func(t *testing.T) {
			app, s := setup(t, true)
			app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: kind}, false, nil, valueobject.TurnFact{})
			got := waitFor(t, s, 1)
			if len(got) != 1 || got[0].Category != enum.NotificationReplyReady {
				t.Fatalf("a %s turn's reply should notify: %+v", kind, got)
			}
		})
	}
}

// An agent-started run is the result the agent promised the owner — a
// background task it launched finishing and it continuing on its own — so
// its finish notifies like any owner-facing reply, never silenced as a
// machine turn.
func TestAgentOriginTurnNotifies(t *testing.T) {
	app, s := setup(t, true)
	app.TurnFinished("c_1", "follow", valueobject.TurnOrigin{Kind: enum.TurnOriginAgent}, false, nil, valueobject.TurnFact{})
	got := waitFor(t, s, 1)
	if len(got) != 1 || got[0].Category != enum.NotificationReplyReady {
		t.Fatalf("an agent-origin turn's reply should notify: %+v", got)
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

// A message whose sender the owner turned Off, blocked, or removed was turned
// away as asked; every other refusal is still a failed turn.
func TestRefusedSenderSendsNoFailedTurn(t *testing.T) {
	app, s := setup(t, true)
	chat := valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "telegram"}
	app.TurnFinished("c_1", "send", chat, false, apperror.NewCoded(403, appcontact.CodeSenderRefused, "channel contact is no longer admitted", nil), valueobject.TurnFact{})
	assertSilent(t, s)
	app.TurnFinished("c_1", "send", chat, false, apperror.NewCoded(403, "channel_access", "this contact cannot use this runtime", nil), valueobject.TurnFact{})
	if got := waitFor(t, s, 1); len(got) != 1 || got[0].Category != enum.NotificationTurnFailed {
		t.Fatalf("another refusal must notify: %+v", got)
	}
}

func TestFailedTurnIsProtectedNormalUrgencyError(t *testing.T) {
	app, s := setup(t, true)
	app.TurnFinished("c_1", "edit", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, apperror.New(502, "upstream is down", nil), valueobject.TurnFact{})
	got := waitFor(t, s, 1)
	if len(got) != 1 || got[0].Title != "Turn failed" || got[0].Category != enum.NotificationTurnFailed {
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
	if len(got) != 1 || got[0].Title != "Approval needed" || got[0].Category != enum.NotificationApproval {
		t.Fatalf("got %+v", got)
	}
	if !got[0].Category.Protected() || got[0].Urgency != dservice.UrgencyCritical {
		t.Fatalf("approval policy/presentation = %+v", got[0])
	}
}

func TestBossReportsRollUpWhileUrgentStaysProtected(t *testing.T) {
	app, s := setup(t, true)
	app.Report("c_1", "first routine report", false)
	app.Report("c_1", "second routine report", false)
	app.Report("c_1", "urgent incident", true)

	rollup := waitForMatch(t, s, func(n dservice.Notification) bool {
		return n.Category == enum.NotificationBossReport && strings.Contains(n.Body, "2 routine reports since startup")
	})
	if rollup.Key != "boss-report" || !strings.Contains(rollup.Body, "Latest: second routine report") {
		t.Fatalf("boss report rollup = %+v", rollup)
	}
	urgent := waitForMatch(t, s, func(n dservice.Notification) bool {
		return n.Category == enum.NotificationBossUrgent
	})
	if urgent.Key == rollup.Key || !urgent.Category.Protected() || urgent.Body != "urgent incident" || urgent.Urgency != dservice.UrgencyCritical {
		t.Fatalf("urgent boss notification was rolled up or changed: %+v", urgent)
	}
	for _, n := range s.take() {
		if n.Category == enum.NotificationBossReport && n.Key != "boss-report" {
			t.Fatalf("routine boss reports used multiple logical keys: %+v", s.take())
		}
	}
}

func TestAutomationOutcomesRollIntoOneLogicalItem(t *testing.T) {
	app, s := setup(t, true)
	app.AutomationRan("Cleanup", enum.RunCompleted, "")
	app.AutomationRan("Nightly", enum.RunFailed, "the agent died")
	app.AutomationRan("Nightly", enum.RunInterrupted, "server stopped")
	rollup := waitForMatch(t, s, func(n dservice.Notification) bool {
		return n.Category == enum.NotificationAutomation && strings.Contains(n.Body, "2 automation runs since startup")
	})
	if rollup.Key != "automation" || rollup.Title != "Automation runs" || rollup.Urgency != dservice.UrgencyNormal {
		t.Fatalf("automation rollup identity/presentation = %+v", rollup)
	}
	for _, part := range []string{"1 failed", "Nightly failed — the agent died", "Cleanup finished"} {
		if !strings.Contains(rollup.Body, part) {
			t.Fatalf("automation rollup body missing %q: %+v", part, rollup)
		}
	}
	for _, n := range s.take() {
		if n.Key != "automation" {
			t.Fatalf("automation burst used multiple logical keys: %+v", s.take())
		}
	}
}

func TestAutomationRollupReportsEarlierRunsBeyondTheVisibleList(t *testing.T) {
	app, s := setup(t, true)
	for _, name := range []string{"One", "Two", "Three", "Four"} {
		app.AutomationRan(name, enum.RunCompleted, "")
	}
	rollup := waitForMatch(t, s, func(n dservice.Notification) bool {
		return n.Category == enum.NotificationAutomation && strings.Contains(n.Body, "4 automation runs since startup")
	})
	for _, part := range []string{"Four finished", "Three finished", "Two finished", "+1 earlier runs"} {
		if !strings.Contains(rollup.Body, part) {
			t.Fatalf("automation rollup body missing %q: %+v", part, rollup)
		}
	}
	if strings.Contains(rollup.Body, "One finished") {
		t.Fatalf("oldest automation should be bounded out of the visible list: %+v", rollup)
	}
}

func TestGateRejectedRoutineEventsAreNotCounted(t *testing.T) {
	enabled := false
	s := newFakeSender()
	rooms := &fakeRooms{titles: map[string]string{"c_1": "Refactor the hub", "c_2": "Other room"}}
	app := New(s, func() bool { return enabled }, rooms, "NusaShell", nil)
	app.TurnFinished("c_1", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	assertSilent(t, s)
	enabled = true
	app.TurnFinished("c_2", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	got := waitFor(t, s, 1)
	if got[0].Title != "Reply ready" || strings.Contains(got[0].Body, "since startup") {
		t.Fatalf("gate-rejected event leaked into the rollup count: %+v", got[0])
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
	if got := waitFor(t, s, 1); len(got) != 1 || got[0].Category != enum.NotificationTest {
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
	if len(got) != 1 || got[0].Title != "Update available" || got[0].Category != enum.NotificationUpdate {
		t.Fatalf("got %+v", got)
	}
	if got[0].Body == "" || got[0].Icon != "system-software-update" || got[0].Urgency != dservice.UrgencyLow {
		t.Fatalf("update notification body/icon/urgency = %+v", got[0])
	}
}

func TestUpdateNotificationsUseOneLogicalItemWithTheLatestVersion(t *testing.T) {
	app, s := setup(t, true)
	app.UpdateAvailable("1.2.3")
	app.UpdateAvailable("1.2.4")
	latest := waitForMatch(t, s, func(n dservice.Notification) bool {
		return n.Category == enum.NotificationUpdate && strings.Contains(n.Body, "1.2.4")
	})
	if latest.Key != "update" {
		t.Fatalf("update key = %q", latest.Key)
	}
	for _, n := range s.take() {
		if n.Key != "update" {
			t.Fatalf("update notifications used multiple logical keys: %+v", s.take())
		}
	}
}

func TestRoomTitleFailureKeepsRoutineIdentity(t *testing.T) {
	s := newFakeSender()
	rooms := &fakeRooms{titles: map[string]string{}}
	app := New(s, func() bool { return true }, rooms, "NusaShell", nil)
	app.TurnFinished("missing", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	got := waitFor(t, s, 1)
	if got[0].Body != "Untitled thread" || got[0].Key != "reply-ready" {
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
	if len(got) != 2 || got[0].Body != "first" || !strings.Contains(got[1].Body, "successor ×3") {
		t.Fatalf("in-flight/pending routine order = %+v", got)
	}
	if !strings.Contains(got[1].Body, "3 replies across 1 room since startup") {
		t.Fatalf("superseded replies were not represented in the rollup: %+v", got[1])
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

func TestDifferentRoutineCategoriesDoNotShareALossyQueue(t *testing.T) {
	s := newFakeSender()
	started := make(chan struct{})
	release := make(chan struct{})
	s.hook = func(_ context.Context, n dservice.Notification) error {
		if n.Key == "reply-ready" {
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
		t.Fatal("reply routine did not start")
	}
	app.AutomationRan("Nightly", enum.RunCompleted, "")
	got := waitFor(t, s, 2)
	if len(got) != 2 || got[1].Key != "automation" {
		t.Fatalf("automation waited behind the reply rollup: %+v", got)
	}
	close(release)
}

func TestProtectedAndStandaloneDeliveriesBypassRoutineLane(t *testing.T) {
	s := newFakeSender()
	started := make(chan struct{})
	release := make(chan struct{})
	s.hook = func(_ context.Context, n dservice.Notification) error {
		if n.Category == enum.NotificationReplyReady {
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

func TestContactRequestNotification(t *testing.T) {
	app, s := setup(t, true)
	app.ContactRequest("whatsapp", "Budi")
	n := waitForMatch(t, s, func(n dservice.Notification) bool { return n.Category == enum.NotificationContactRequest })
	if n.Title != "NusaShell" || n.Body != "Budi on WhatsApp wants to talk to you — add them in Contacts." || n.Urgency != dservice.UrgencyNormal {
		t.Fatalf("notification = %+v", n)
	}
	if n.Category.Replaceable() || !strings.HasPrefix(n.Key, "contact-request:") {
		t.Fatalf("category/key = %v %q", n.Category.Replaceable(), n.Key)
	}
}

// roleRooms names the rooms the silent-turn tests use. The role itself rides
// the TurnFact the job hands the listener — the finished-turn hook reads no
// store — so this fake answers titles only.
func roleRooms() *fakeRooms {
	return &fakeRooms{titles: map[string]string{
		"lead": "Lead room", "sidekick": "Sidekick room",
		"worker": "Worker room", "watch": "Watch room",
	}}
}

// sidekickFact, workerFact and watchFact are the facts a role room's turn
// publishes: the role links the job loaded with the room.
func sidekickFact() valueobject.TurnFact { return valueobject.TurnFact{SidekickOf: "lead"} }
func workerFact() valueobject.TurnFact   { return valueobject.TurnFact{WorkerOf: "lead"} }
func watchFact() valueobject.TurnFact    { return valueobject.TurnFact{WatchOf: "lead"} }

func conversationOrigin() valueobject.TurnOrigin {
	return valueobject.TurnOrigin{Kind: enum.TurnOriginConversation}
}

// A turn the owner did not ask for stays silent in a room that is not
// owner-facing — success and failure alike — while the lead's own
// conversation-origin turn still notifies.
func TestRoleRoomTurnsStaySilent(t *testing.T) {
	s := newFakeSender()
	app := New(s, func() bool { return true }, roleRooms(), "NusaShell", nil)
	app.TurnFinished("sidekick", "send", conversationOrigin(), false, nil, sidekickFact())
	app.TurnFinished("sidekick", "send", conversationOrigin(), false, apperror.New(502, "handoff failed", nil), sidekickFact())
	app.TurnFinished("worker", "send", conversationOrigin(), false, nil, workerFact())
	app.TurnFinished("watch", "send", conversationOrigin(), false, nil, watchFact())
	app.TurnFinished("lead", "send", conversationOrigin(), false, nil, valueobject.TurnFact{})
	got := waitFor(t, s, 1)
	if len(got) != 1 || got[0].Category != enum.NotificationReplyReady {
		t.Fatalf("only the lead's turn may notify: %+v", got)
	}
	assertNoNewNotifications(t, s, 1)
}

// assertNoNewNotifications waits briefly and fails when the sender holds
// more than the count already observed — take() is cumulative, so this is
// the "nothing else arrived" check for tests that did see deliveries.
func assertNoNewNotifications(t *testing.T, s *fakeSender, seen int) {
	t.Helper()
	time.Sleep(30 * time.Millisecond)
	if got := s.take(); len(got) != seen {
		t.Fatalf("unexpected extra notifications: %+v", got[seen:])
	}
}

// The owner asking — a web turn in a sidekick room — still notifies.
func TestRoleRoomOwnerAskedTurnNotifies(t *testing.T) {
	s := newFakeSender()
	app := New(s, func() bool { return true }, roleRooms(), "NusaShell", nil)
	app.TurnFinished("sidekick", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, sidekickFact())
	app.TurnFinished("worker", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel, Name: "whatsapp"}, false, nil, workerFact())
	got := waitForMatch(t, s, func(n dservice.Notification) bool {
		return n.Category == enum.NotificationReplyReady && strings.Contains(n.Body, "2 replies across 2 rooms")
	})
	if got.Title != "2 replies ready" {
		t.Fatalf("owner-asked turns in role rooms must notify: %+v", got)
	}
}

// notifications.sidekick restores the old behaviour: the same
// conversation-origin turn in the sidekick room delivers again.
func TestSidekickOnRestoresRoleRoomNotifications(t *testing.T) {
	s := newFakeSender()
	app := New(s, func() bool { return true }, roleRooms(), "NusaShell", nil)
	app.UsePolicy(Policy{SidekickOn: func() bool { return true }})
	app.TurnFinished("sidekick", "send", conversationOrigin(), false, nil, sidekickFact())
	got := waitFor(t, s, 1)
	if len(got) != 1 || got[0].Category != enum.NotificationReplyReady {
		t.Fatalf("sidekick-on delivery = %+v", got)
	}
}

// A category the policy turns off is refused at admission: the approval
// never arrives while an ordinary reply still does.
func TestCategoryOffSilencesOnlyThatCategory(t *testing.T) {
	s := newFakeSender()
	app := New(s, func() bool { return true }, roleRooms(), "NusaShell", nil)
	app.UsePolicy(Policy{Category: func(c enum.NotificationCategory) bool {
		return c != enum.NotificationApproval
	}})
	app.TurnEvent("lead", approvalEvent(t, "apr_off"))
	app.TurnFinished("lead", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, false, nil, valueobject.TurnFact{})
	got := waitFor(t, s, 1)
	if len(got) != 1 || got[0].Category != enum.NotificationReplyReady {
		t.Fatalf("reply_ready must still deliver: %+v", got)
	}
	assertNoNewNotifications(t, s, 1)
}

// The role comes from the fact, not from a lookup: a room the store cannot
// even describe still decides from what the job loaded, so the finished-turn
// hook never touches storage.
func TestRoleDecisionNeverLooksTheRoomUp(t *testing.T) {
	s := newFakeSender()
	// failingRooms answers every Info with an error; a listener that read the
	// store for the role would have to guess here.
	app := New(s, func() bool { return true }, failingRooms{}, "NusaShell", nil)
	app.TurnFinished("sidekick", "send", conversationOrigin(), false, nil, sidekickFact())
	app.TurnFinished("lead", "send", conversationOrigin(), false, nil, valueobject.TurnFact{})
	got := waitFor(t, s, 1)
	if len(got) != 1 || got[0].Category != enum.NotificationReplyReady {
		t.Fatalf("the fact must decide the role: %+v", got)
	}
	assertNoNewNotifications(t, s, 1)
}

// Status reports the sidekick switch and every category's effective state;
// no policy wired means role turns are silent and every category is on.
func TestStatusReportsPolicy(t *testing.T) {
	s := newFakeSender()
	app := New(s, func() bool { return true }, roleRooms(), "NusaShell", nil)
	st := app.Status()
	if st.Sidekick {
		t.Fatal("no policy: sidekick turns must read silent")
	}
	if len(st.Categories) != len(enum.NotificationCategories()) {
		t.Fatalf("categories = %+v", st.Categories)
	}
	for _, c := range st.Categories {
		if !c.On {
			t.Fatalf("no policy: %s reads off", c.ID)
		}
	}
	app.UsePolicy(Policy{
		Category:   func(c enum.NotificationCategory) bool { return c != enum.NotificationApproval },
		SidekickOn: func() bool { return true },
	})
	st = app.Status()
	if !st.Sidekick {
		t.Fatal("policy on: sidekick must read on")
	}
	for _, c := range st.Categories {
		want := c.ID != string(enum.NotificationApproval)
		if c.On != want {
			t.Fatalf("category %s on=%v, want %v", c.ID, c.On, want)
		}
	}
}

// The key shape is this package's alone: routine categories keep their
// constant logical key, every other category is identified per delivery and
// never repeats for two sequences.
func TestNotificationKeyNamesEveryCategory(t *testing.T) {
	exact := map[enum.NotificationCategory]string{
		enum.NotificationReplyReady: "reply-ready",
		enum.NotificationAutomation: "automation",
		enum.NotificationUpdate:     "update",
		enum.NotificationBossReport: "boss-report",
	}
	prefixed := map[enum.NotificationCategory]string{
		enum.NotificationApproval:       "approval:",
		enum.NotificationTurnFailed:     "turn-failed:",
		enum.NotificationBossUrgent:     "boss-urgent:",
		enum.NotificationContactRequest: "contact-request:",
		enum.NotificationTest:           "test:",
	}
	for _, category := range enum.NotificationCategories() {
		key := notificationKey(category, "src", 7)
		if key == "" {
			t.Errorf("%s: notificationKey = %q, want a non-empty key", category, key)
			continue
		}
		if want, ok := exact[category]; ok {
			if key != want {
				t.Errorf("%s: notificationKey = %q, want exactly %q", category, key, want)
			}
			continue
		}
		wantPrefix, ok := prefixed[category]
		if !ok {
			t.Errorf("%s: no expected key shape recorded", category)
			continue
		}
		if !strings.HasPrefix(key, wantPrefix) {
			t.Errorf("%s: notificationKey = %q, want prefix %q", category, key, wantPrefix)
		}
		if other := notificationKey(category, "src", 8); other == key {
			t.Errorf("%s: notificationKey repeats across sequences: %q", category, key)
		}
	}
}
