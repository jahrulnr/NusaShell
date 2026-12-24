package aggregate

import (
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestAutomationCronClaimSkipsMissedRuns(t *testing.T) {
	now := time.Date(2026, 11, 22, 8, 30, 0, 0, time.UTC)
	a, err := NewAutomation("", "Daily", "Summarize", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetRuntime("claude", "", "", ""); err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewCronSchedule("0 9 * * *", "Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSchedule(s, now); err != nil {
		t.Fatal(err)
	}
	// 09:00 Jakarta is 02:00 UTC; the next one after 08:30 UTC is tomorrow.
	want := time.Date(2026, 11, 23, 2, 0, 0, 0, time.UTC)
	if !a.NextRunAt().Equal(want) {
		t.Fatalf("next = %v, want %v", a.NextRunAt().UTC(), want)
	}
	late := want.Add(72 * time.Hour) // the server was down three days
	if !a.Due(late) {
		t.Fatal("a missed run is due")
	}
	if got := a.Claim(late); !got.Equal(want) {
		t.Fatalf("claimed %v", got)
	}
	if !a.NextRunAt().After(late) || a.Due(late) {
		t.Fatalf("missed runs must collapse into one; next = %v", a.NextRunAt())
	}
}

func TestAutomationOnceAndEdits(t *testing.T) {
	now := time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)
	a, _ := NewAutomation("", "Remind", "Ping", now)
	_ = a.SetRuntime("", "openrouter", "openrouter/auto", "")
	past, _ := valueobject.NewOnceSchedule(now.Add(-time.Hour), "UTC")
	if err := a.SetSchedule(past, now); err == nil {
		t.Fatal("a one-time run in the past must be refused")
	}
	at := now.Add(time.Hour)
	once, _ := valueobject.NewOnceSchedule(at, "UTC")
	if err := a.SetSchedule(once, now); err != nil {
		t.Fatal(err)
	}
	a.Claim(at)
	if !a.NextRunAt().IsZero() {
		t.Fatal("a one-time run fires once")
	}
	// Editing other fields later keeps the spent schedule valid.
	if err := a.SetSchedule(once, at.Add(24*time.Hour)); err != nil {
		t.Fatalf("an unchanged spent schedule must stay: %v", err)
	}
	a.SetThread(enum.AutomationThreadSame)
	a.KeepConversation("c_1")
	if err := a.SetRuntime("claude", "", "", ""); err != nil || a.ConversationID() != "" {
		t.Fatalf("a new runtime starts a new kept thread: %v %q", err, a.ConversationID())
	}
	if err := a.SetRuntime("claude", "openrouter", "x", ""); err == nil {
		t.Fatal("agent and provider together must be refused")
	}
	if err := a.SetExpiry(now.Add(30*time.Minute), now); err != nil {
		t.Fatal(err)
	}
	if !a.Expired(now.Add(time.Hour)) {
		t.Fatal("expiry")
	}
}

func TestAutomationSetExpiry(t *testing.T) {
	now := time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)
	a, _ := NewAutomation("", "Hourly", "Check", now)
	s, _ := valueobject.NewCronSchedule("0 * * * *", "UTC")
	_ = a.SetSchedule(s, now) // next = 09:00

	// A non-zero expiry that is not after now is refused.
	if err := a.SetExpiry(now, now); err == nil {
		t.Fatal("an expiry already passed must be refused")
	}
	if err := a.SetExpiry(now.Add(-time.Hour), now); err == nil {
		t.Fatal("a past expiry must be refused")
	}
	if !a.ExpiresAt().IsZero() {
		t.Fatal("a refused expiry must not stick")
	}

	// Expire the automation at 09:30 and look at it at 10:00: its stored
	// next run (09:00) is stale and would catch up the moment the expiry
	// lifted. Extending the expiry re-plans from now instead.
	if err := a.SetExpiry(now.Add(90*time.Minute), now); err != nil {
		t.Fatal(err)
	}
	later := now.Add(2 * time.Hour)
	if !a.Expired(later) {
		t.Fatal("the automation should be expired")
	}
	if err := a.SetExpiry(later.Add(24*time.Hour), later); err != nil {
		t.Fatal(err)
	}
	if want := later.Add(time.Hour); !a.NextRunAt().Equal(want) {
		t.Fatalf("re-planned next = %v, want %v", a.NextRunAt(), want)
	}

	// Clearing the expiry of an expired automation re-plans too.
	beyond := later.Add(25 * time.Hour)
	if !a.Expired(beyond) {
		t.Fatal("the automation should be expired again")
	}
	// Keeping the passed expiry unchanged is not a new expiry: other
	// fields of an expired automation stay editable.
	if err := a.SetExpiry(a.ExpiresAt(), beyond); err != nil {
		t.Fatalf("an unchanged passed expiry must be kept: %v", err)
	}
	if err := a.SetExpiry(time.Time{}, beyond); err != nil {
		t.Fatal(err)
	}
	if want := beyond.Add(time.Hour); !a.NextRunAt().Equal(want) {
		t.Fatalf("re-planned next = %v, want %v", a.NextRunAt(), want)
	}
}

func TestAutomationResumePlansFromNow(t *testing.T) {
	now := time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)
	a, _ := NewAutomation("", "Hourly", "Check", now)
	_ = a.SetRuntime("claude", "", "", "")
	s, _ := valueobject.NewCronSchedule("0 * * * *", "UTC")
	_ = a.SetSchedule(s, now)
	a.SetEnabled(false, now)
	later := now.Add(5*time.Hour + 30*time.Minute)
	a.SetEnabled(true, later)
	if want := time.Date(2026, 11, 22, 14, 0, 0, 0, time.UTC); !a.NextRunAt().Equal(want) {
		t.Fatalf("resumed next = %v, want %v", a.NextRunAt(), want)
	}
}

func webhookTestAutomation(t *testing.T, now time.Time) *Automation {
	t.Helper()
	a, err := NewAutomation("", "Hook", "Handle the event", now)
	if err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewWebhookSchedule("UTC")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSchedule(s, now); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestWebhookAccepts(t *testing.T) {
	now := time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)
	a := webhookTestAutomation(t, now)
	if !a.Accepts("anything", "") {
		t.Fatal("an empty filter takes every event")
	}
	if err := a.SetEvents([]string{"pull_request.opened", "payment_intent.succeeded", "Push"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name          string
		event, action string
		want          bool
	}{
		{"exact event", "push", "", true},
		{"event and action", "pull_request", "opened", true},
		{"stripe dotted event", "payment_intent.succeeded", "", true},
		{"case insensitive", "PULL_REQUEST", "OPENED", true},
		{"wrong action", "pull_request", "closed", false},
		{"unknown event", "issues", "opened", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := a.Accepts(c.event, c.action); got != c.want {
				t.Fatalf("Accepts(%q, %q) = %v, want %v", c.event, c.action, got, c.want)
			}
		})
	}
}

func TestAutomationSetEventsValidation(t *testing.T) {
	now := time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)
	a := webhookTestAutomation(t, now)
	if err := a.SetEvents([]string{" Pull_Request ", "pull_request", "", "push"}); err != nil {
		t.Fatal(err)
	}
	if got := a.Events(); len(got) != 2 || got[0] != "Pull_Request" || got[1] != "push" {
		t.Fatalf("deduped events = %v", got)
	}
	got := a.Events()
	got[0] = "mutated"
	if a.Events()[0] != "Pull_Request" {
		t.Fatal("Events must return a copy")
	}

	plain, err := NewAutomation("", "Clock", "Ping", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.SetEvents([]string{"push"}); err == nil || err.Error() != "only a webhook automation filters events" {
		t.Fatalf("a non-webhook filter must be refused: %v", err)
	}
	if err := plain.SetEvents(nil); err != nil {
		t.Fatalf("an empty filter is valid everywhere: %v", err)
	}

	tooMany := make([]string, MaxWebhookEvents+1)
	for i := range tooMany {
		tooMany[i] = "event" + string(rune('a'+i))
	}
	if err := a.SetEvents(tooMany); err == nil {
		t.Fatal("more than MaxWebhookEvents must be refused")
	}
	for _, bad := range []string{"bad event", ".leading", "trailing.", "double..dot", "ümlaut", strings.Repeat("x", 101)} {
		if err := a.SetEvents([]string{bad}); err == nil || !strings.Contains(err.Error(), bad) {
			t.Fatalf("bad entry %q must be named in the error: %v", bad, err)
		}
	}
}

func TestWebhookAutomationMaxRunsGoingAndNeverDue(t *testing.T) {
	now := time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)
	a := webhookTestAutomation(t, now)
	if got := a.MaxRunsGoing(); got != MaxWebhookRunsGoing {
		t.Fatalf("webhook MaxRunsGoing = %d", got)
	}
	if !a.NextRunAt().IsZero() {
		t.Fatalf("a webhook must not plan a clock run, got %v", a.NextRunAt())
	}
	for _, at := range []time.Time{now, now.Add(time.Hour), now.Add(24 * time.Hour)} {
		if a.Due(at) {
			t.Fatalf("a webhook automation must never be due at %v", at)
		}
	}

	clock, err := NewAutomation("", "Clock", "Ping", now)
	if err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewCronSchedule("* * * * *", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if err := clock.SetSchedule(s, now); err != nil {
		t.Fatal(err)
	}
	if got := clock.MaxRunsGoing(); got != 1 {
		t.Fatalf("clock MaxRunsGoing = %d", got)
	}
}

func TestAutomationFusionRuntime(t *testing.T) {
	now := time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)
	a, err := NewAutomation("", "Pair", "Summarize", now)
	if err != nil {
		t.Fatal(err)
	}
	// A fusion excludes each explicit runtime field by name.
	for _, tc := range []struct {
		agent, provider, model string
		want                   string
	}{
		{"claude", "", "", "fusion cannot be combined with agent"},
		{"", "openrouter", "", "fusion cannot be combined with provider"},
		{"", "", "openrouter/auto", "fusion cannot be combined with model"},
	} {
		if err := a.SetRuntime(tc.agent, tc.provider, tc.model, "fus_1"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("SetRuntime(%q,%q,%q,fusion) = %v, want %q", tc.agent, tc.provider, tc.model, err, tc.want)
		}
	}
	if err := a.SetRuntime("", "", "", "fus_1"); err != nil {
		t.Fatalf("a fusion alone is a valid runtime: %v", err)
	}
	if a.FusionID() != "fus_1" || a.AgentID() != "" || a.ProviderID() != "" || a.ModelID() != "" {
		t.Fatalf("fusion runtime = %q %q %q %q", a.AgentID(), a.ProviderID(), a.ModelID(), a.FusionID())
	}
	a.SetThread(enum.AutomationThreadSame)
	a.KeepConversation("c_1")
	// The same fusion keeps the kept thread; leaving or changing it resets.
	if err := a.SetRuntime("", "", "", "fus_1"); err != nil || a.ConversationID() != "c_1" {
		t.Fatalf("an unchanged fusion keeps the thread: %v %q", err, a.ConversationID())
	}
	if err := a.SetRuntime("", "", "", "fus_2"); err != nil || a.ConversationID() != "" {
		t.Fatalf("a new fusion starts a new kept thread: %v %q", err, a.ConversationID())
	}
	if err := a.SetRuntime("claude", "", "", ""); err != nil || a.ConversationID() != "" {
		t.Fatalf("leaving the fusion starts a new kept thread: %v %q", err, a.ConversationID())
	}
}

// A sandboxed automation needs a project — its folders are what a run may
// touch — and a runtime the harness drives itself: an agent runs its own
// tools the sandbox does not cover, and a fusion may lead or delegate to
// one. Flipping the switch in either direction drops the kept thread, so
// confined and unconfined history never share a room (#395).
func TestAutomationSandboxed(t *testing.T) {
	now := time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)
	a, err := NewAutomation("", "Brief", "Summarize", now)
	if err != nil {
		t.Fatal(err)
	}
	if a.Sandboxed() {
		t.Fatal("a fresh automation must not be sandboxed")
	}

	// No project yet.
	if err := a.SetRuntime("", "openrouter", "openrouter/auto", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.SetSandboxed(true); err == nil || !strings.Contains(err.Error(), "needs a project") {
		t.Fatalf("sandboxed without a project = %v", err)
	}
	a.SetProject("p_work")
	if err := a.SetSandboxed(true); err != nil {
		t.Fatalf("harness runtime + project must sandbox: %v", err)
	}
	if !a.Sandboxed() {
		t.Fatal("SetSandboxed(true) did not land")
	}

	// Agent and fusion runtimes refuse — at the runtime move itself, so
	// the sandboxed ⇒ harness-runtime invariant can never be left half
	// applied in memory.
	if err := a.SetRuntime("claude", "", "", ""); err == nil || !strings.Contains(err.Error(), "cannot run on an agent or a fusion") {
		t.Fatalf("agent runtime on a sandboxed automation = %v", err)
	}
	if a.AgentID() != "" || !a.Sandboxed() {
		t.Fatalf("state after refusal: sandboxed=%v agent=%q", a.Sandboxed(), a.AgentID())
	}
	if err := a.SetRuntime("", "", "", "fus_1"); err == nil {
		t.Fatal("fusion runtime on a sandboxed automation must be refused")
	}
	// And SetSandboxed itself refuses the same runtimes for a document
	// that arrives with them already bound.
	b, err := NewAutomation("", "Brief", "Summarize", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SetRuntime("claude", "", "", ""); err != nil {
		t.Fatal(err)
	}
	b.SetProject("p_work")
	if err := b.SetSandboxed(true); err == nil || !strings.Contains(err.Error(), "cannot run on an agent") {
		t.Fatalf("SetSandboxed over an agent = %v", err)
	}
	if err := a.SetRuntime("", "openrouter", "openrouter/auto", ""); err != nil {
		t.Fatal(err)
	}

	// The kept thread drops on every flip.
	a.SetThread(enum.AutomationThreadSame)
	a.KeepConversation("c_kept")
	if err := a.SetSandboxed(false); err != nil {
		t.Fatal(err)
	}
	if a.ConversationID() != "" {
		t.Fatal("turning the sandbox off must drop the kept thread")
	}
	a.KeepConversation("c_kept2")
	if err := a.SetSandboxed(true); err != nil {
		t.Fatal(err)
	}
	if a.ConversationID() != "" {
		t.Fatal("turning the sandbox on must drop the kept thread")
	}
	// An unchanged value keeps it.
	a.KeepConversation("c_kept3")
	if err := a.SetSandboxed(true); err != nil {
		t.Fatal(err)
	}
	if a.ConversationID() != "c_kept3" {
		t.Fatal("an unchanged sandboxed value must keep the kept thread")
	}

	// A project change on a sandboxed automation starts a new kept
	// thread: the kept room is marked and bound to its project, and a
	// marked room cannot move — reusing it would fail every run
	// (#395 review).
	a.KeepConversation("c_kept4")
	a.SetProject("p_other")
	if a.ConversationID() != "" {
		t.Fatal("a project change on a sandboxed automation must drop the kept thread")
	}
	a.KeepConversation("c_kept5")
	a.SetProject("p_other")
	if a.ConversationID() != "c_kept5" {
		t.Fatal("an unchanged project must keep the kept thread")
	}

	// The same change on an unmarked automation keeps its thread — the
	// rule is the mark's, not the project's.
	if err := a.SetSandboxed(false); err != nil {
		t.Fatal(err)
	}
	a.KeepConversation("c_plain")
	a.SetProject("p_third")
	if a.ConversationID() != "c_plain" {
		t.Fatal("an unmarked automation's project change must keep the kept thread")
	}
}
