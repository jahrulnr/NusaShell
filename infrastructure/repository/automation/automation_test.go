package repoautomation

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

var t0 = time.Date(2026, 11, 22, 8, 0, 0, 0, time.UTC)

func setup(t *testing.T) (*Repository, context.Context) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db), context.Background()
}

// auto builds an enabled every-minute cron automation.
func auto(t *testing.T, name string, at time.Time) *aggregate.Automation {
	t.Helper()
	a, err := aggregate.NewAutomation("", name, "prompt", at)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetRuntime("", "prov", "model", ""); err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewCronSchedule("* * * * *", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSchedule(s, at); err != nil {
		t.Fatal(err)
	}
	return a
}

func run(t *testing.T, automationID string, at time.Time) *entity.AutomationRun {
	t.Helper()
	r, err := entity.NewAutomationRun(automationID, at, at)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func claim(t *testing.T, repo *Repository, ctx context.Context, a *aggregate.Automation, at time.Time) bool {
	t.Helper()
	a.Claim(at)
	ok, err := repo.Claim(ctx, a, run(t, a.ID(), at))
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestCreateGetList(t *testing.T) {
	repo, ctx := setup(t)
	a := auto(t, "Hourly", t0)
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Name() != "Hourly" || !got.Enabled() || got.Version() != 0 || !got.UpdatedAt().Equal(t0) {
		t.Fatalf("got %+v", got)
	}
	list, err := repo.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}
	if err := repo.Create(ctx, a); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("a duplicate id must be 409: %v", err)
	}
	if _, err := repo.Get(ctx, "au_missing"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing must be 404: %v", err)
	}
}

func TestOwnerEditSurvivesAClaim(t *testing.T) {
	repo, ctx := setup(t)
	a := auto(t, "Hourly", t0)
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	// The edit form reads the row at t0; a firing claims it meanwhile.
	form, _ := repo.Get(ctx, a.ID())
	readAt := form.UpdatedAt()
	due, err := repo.Due(ctx, t0.Add(time.Minute))
	if err != nil || len(due) != 1 {
		t.Fatalf("due = %v, %v", due, err)
	}
	if !claim(t, repo, ctx, &due[0], t0.Add(time.Minute)) {
		t.Fatal("the claim should land")
	}
	// The claim bumped the version but not updated_at: a save refetched
	// on the client's readAt succeeds — the firing did not stale the form.
	fresh, err := repo.Get(ctx, a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.UpdatedAt().Equal(readAt) || fresh.Version() != 1 {
		t.Fatalf("claim must not look like an edit: updated=%v version=%d", fresh.UpdatedAt(), fresh.Version())
	}
	if err := fresh.Describe("Renamed", "prompt"); err != nil {
		t.Fatal(err)
	}
	fresh.Touch(t0.Add(2 * time.Minute))
	if err := repo.Update(ctx, fresh, readAt); err != nil {
		t.Fatalf("a save after a claim must succeed: %v", err)
	}
	got, _ := repo.Get(ctx, a.ID())
	if got.Name() != "Renamed" || got.Version() != 2 {
		t.Fatalf("got name=%q version=%d", got.Name(), got.Version())
	}
}

func TestStaleWriteLosesOnVersion(t *testing.T) {
	repo, ctx := setup(t)
	a := auto(t, "Hourly", t0)
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	edit, _ := repo.Get(ctx, a.ID())
	firing, _ := repo.Get(ctx, a.ID())

	// The claim wins; an edit holding the older version loses even though
	// updated_at still matches its read.
	if !claim(t, repo, ctx, firing, t0.Add(time.Minute)) {
		t.Fatal("the claim should land")
	}
	readAt := edit.UpdatedAt()
	edit.Touch(t0.Add(time.Minute))
	if err := repo.Update(ctx, edit, readAt); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("a stale-version edit must lose: %v", err)
	}

	// And the reverse: the edit wins, a claim based on the older version
	// writes nothing. The first run is ended so only the version guard
	// can refuse this claim.
	stored, _ := repo.Runs(ctx, a.ID(), 1)
	stored[0].Finish(enum.RunCompleted, "", t0.Add(90*time.Second))
	if err := repo.SaveRun(ctx, &stored[0]); err != nil {
		t.Fatal(err)
	}
	edit2, _ := repo.Get(ctx, a.ID())
	firing2, _ := repo.Get(ctx, a.ID())
	readAt = edit2.UpdatedAt()
	edit2.Touch(t0.Add(2 * time.Minute))
	if err := repo.Update(ctx, edit2, readAt); err != nil {
		t.Fatal(err)
	}
	firing2.Claim(t0.Add(2 * time.Minute))
	ok, err := repo.Claim(ctx, firing2, run(t, a.ID(), t0.Add(2*time.Minute)))
	if err != nil || ok {
		t.Fatalf("a stale-version claim must write nothing: ok=%v err=%v", ok, err)
	}
	runs, _ := repo.Runs(ctx, a.ID(), 10)
	if len(runs) != 1 { // only the first claim's run
		t.Fatalf("runs = %d", len(runs))
	}
}

func TestUpdateNotFound(t *testing.T) {
	repo, ctx := setup(t)
	a := auto(t, "Ghost", t0)
	a.Touch(t0)
	if err := repo.Update(ctx, a, t0); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("updating a missing automation must be 404: %v", err)
	}
}

func TestDueExcludesDisabledExpiredAndRunning(t *testing.T) {
	repo, ctx := setup(t)
	at := t0.Add(time.Minute) // every-minute crons are due here
	seed := func(name string) *aggregate.Automation {
		a := auto(t, name, t0)
		if err := repo.Create(ctx, a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	live := seed("Live")
	paused := seed("Paused")
	paused.SetEnabled(false, t0)
	if err := repo.Update(ctx, paused, t0); err != nil {
		t.Fatal(err)
	}
	expiring := seed("Expiring")
	if err := expiring.SetExpiry(t0.Add(30*time.Second), t0); err != nil {
		t.Fatal(err)
	}
	if err := repo.Update(ctx, expiring, t0); err != nil {
		t.Fatal(err)
	}
	running := seed("Running")
	if ok, err := repo.StartRun(ctx, run(t, running.ID(), t0), 1); err != nil || !ok {
		t.Fatalf("startrun: %v %v", ok, err)
	}

	due, err := repo.Due(ctx, at)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ID() != live.ID() {
		names := []string{}
		for _, d := range due {
			names = append(names, d.Name())
		}
		t.Fatalf("due = %v", names)
	}

	// Once the run ends the automation is due again — the missed firing
	// stays due and collapses into one run.
	stored, _ := repo.Runs(ctx, running.ID(), 1)
	stored[0].Finish(enum.RunCompleted, "", at)
	if err := repo.SaveRun(ctx, &stored[0]); err != nil {
		t.Fatal(err)
	}
	due, err = repo.Due(ctx, at.Add(time.Second))
	if err != nil || len(due) != 2 {
		t.Fatalf("due after finish = %v, %v", due, err)
	}
}

func TestStartRunRefusesWhileRunning(t *testing.T) {
	repo, ctx := setup(t)
	a := auto(t, "Hourly", t0)
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	ok, err := repo.StartRun(ctx, run(t, a.ID(), t0), 1)
	if err != nil || !ok {
		t.Fatalf("first run must start: %v %v", ok, err)
	}
	ok, err = repo.StartRun(ctx, run(t, a.ID(), t0.Add(time.Second)), 1)
	if err != nil || ok {
		t.Fatalf("a second run while one is going must be refused: %v %v", ok, err)
	}
	runs, _ := repo.Runs(ctx, a.ID(), 10)
	if len(runs) != 1 {
		t.Fatalf("runs = %d", len(runs))
	}
	stored, _ := repo.Runs(ctx, a.ID(), 1)
	stored[0].Finish(enum.RunCompleted, "", t0.Add(time.Minute))
	if err := repo.SaveRun(ctx, &stored[0]); err != nil {
		t.Fatal(err)
	}
	ok, err = repo.StartRun(ctx, run(t, a.ID(), t0.Add(2*time.Minute)), 1)
	if err != nil || !ok {
		t.Fatalf("after the run ends a new one must start: %v %v", ok, err)
	}
}

func TestClaimRefusesWhileRunning(t *testing.T) {
	repo, ctx := setup(t)
	a := auto(t, "Hourly", t0)
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	at := t0.Add(time.Minute)
	due, _ := repo.Due(ctx, at)
	if !claim(t, repo, ctx, &due[0], at) {
		t.Fatal("the claim should land")
	}
	// The first run is still going: a second claim writes nothing and
	// reports false — the firing stays due for after the run.
	later, _ := repo.Get(ctx, a.ID())
	later.Claim(at.Add(2 * time.Minute))
	ok, err := repo.Claim(ctx, later, run(t, a.ID(), at.Add(time.Minute)))
	if err != nil || ok {
		t.Fatalf("claim while running must be refused: %v %v", ok, err)
	}
	runs, _ := repo.Runs(ctx, a.ID(), 10)
	if len(runs) != 1 {
		t.Fatalf("runs = %d", len(runs))
	}
	got, _ := repo.Get(ctx, a.ID())
	if want := t0.Add(2 * time.Minute); !got.NextRunAt().Equal(want) {
		t.Fatalf("a refused claim must leave the firing due: next=%v want %v", got.NextRunAt(), want)
	}
}

func TestKeepConversation(t *testing.T) {
	repo, ctx := setup(t)
	a := auto(t, "Hourly", t0)
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	ok, err := repo.KeepConversation(ctx, a.ID(), "c_1", a.Version())
	if err != nil || !ok {
		t.Fatalf("keep: %v %v", ok, err)
	}
	got, _ := repo.Get(ctx, a.ID())
	if got.ConversationID() != "c_1" || !got.UpdatedAt().Equal(t0) {
		t.Fatalf("keeping a thread must not be an edit: %q updated=%v", got.ConversationID(), got.UpdatedAt())
	}
	// A write based on a stale version loses — the edit's thread wins.
	ok, err = repo.KeepConversation(ctx, a.ID(), "c_2", a.Version())
	if err != nil || ok {
		t.Fatalf("a stale keep must lose: %v %v", ok, err)
	}
	if got, _ := repo.Get(ctx, a.ID()); got.ConversationID() != "c_1" {
		t.Fatalf("conv = %q", got.ConversationID())
	}
}

func TestPruneRuns(t *testing.T) {
	repo, ctx := setup(t)
	a := auto(t, "Hourly", t0)
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		r := run(t, a.ID(), t0.Add(time.Duration(i)*time.Minute))
		r.Finish(enum.RunCompleted, "", t0.Add(time.Duration(i)*time.Minute+time.Second))
		if err := repo.SaveRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.PruneRuns(ctx, a.ID(), 2); err != nil {
		t.Fatal(err)
	}
	runs, err := repo.Runs(ctx, a.ID(), 10)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs = %d, %v", len(runs), err)
	}
	if !runs[0].StartedAt().Equal(t0.Add(4 * time.Minute)) {
		t.Fatalf("the newest runs must be kept: %v", runs[0].StartedAt())
	}
}

func TestDeleteCascadesRuns(t *testing.T) {
	repo, ctx := setup(t)
	a := auto(t, "Hourly", t0)
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveRun(ctx, run(t, a.ID(), t0)); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, a.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, a.ID()); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("deleted must be 404: %v", err)
	}
	runs, err := repo.Runs(ctx, a.ID(), 10)
	if err != nil || len(runs) != 0 {
		t.Fatalf("runs after delete = %v, %v", runs, err)
	}
	if err := repo.Delete(ctx, a.ID()); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("deleting twice must be 404: %v", err)
	}
}

func TestInterruptRuns(t *testing.T) {
	repo, ctx := setup(t)
	a := auto(t, "Hourly", t0)
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveRun(ctx, run(t, a.ID(), t0)); err != nil {
		t.Fatal(err)
	}
	done := run(t, a.ID(), t0)
	done.Finish(enum.RunCompleted, "", t0.Add(time.Minute))
	if err := repo.SaveRun(ctx, done); err != nil {
		t.Fatal(err)
	}
	at := t0.Add(2 * time.Minute)
	if err := repo.InterruptRuns(ctx, at); err != nil {
		t.Fatal(err)
	}
	runs, err := repo.Runs(ctx, a.ID(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var interrupted, completed int
	for _, r := range runs {
		switch r.Status() {
		case enum.RunInterrupted:
			interrupted++
			if !r.EndedAt().Equal(at) || r.Note() == "" {
				t.Fatalf("interrupted run = %+v", r)
			}
		case enum.RunCompleted:
			completed++
		}
	}
	if interrupted != 1 || completed != 1 {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestWebhookEventsAndRunEventRoundTrip(t *testing.T) {
	repo, ctx := setup(t)
	a, err := aggregate.NewAutomation("", "Hook", "Handle it", t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetRuntime("agent", "", "", ""); err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewWebhookSchedule("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSchedule(s, t0); err != nil {
		t.Fatal(err)
	}
	if err := a.SetEvents([]string{"pull_request.opened", "Push"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Schedule().Kind() != valueobject.ScheduleWebhook || got.Schedule().Zone() != "Asia/Jakarta" {
		t.Fatalf("schedule = %+v", got.Schedule())
	}
	if events := got.Events(); len(events) != 2 || events[0] != "pull_request.opened" || events[1] != "Push" {
		t.Fatalf("events = %v", events)
	}
	if !got.NextRunAt().IsZero() || got.Due(t0.Add(24*time.Hour)) {
		t.Fatalf("a stored webhook must stay off the clock: next=%v", got.NextRunAt())
	}

	r := run(t, a.ID(), t0)
	r.SetEvent("pull_request.opened")
	if err := repo.SaveRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	runs, err := repo.Runs(ctx, a.ID(), 1)
	if err != nil || len(runs) != 1 || runs[0].Event() != "pull_request.opened" {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
}

func TestStartRunHonorsTheGivenLimit(t *testing.T) {
	repo, ctx := setup(t)
	a := auto(t, "Hourly", t0)
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		ok, err := repo.StartRun(ctx, run(t, a.ID(), t0.Add(time.Duration(i)*time.Second)), 3)
		if err != nil || !ok {
			t.Fatalf("run %d within limit 3 must start: ok=%v err=%v", i+1, ok, err)
		}
	}
	ok, err := repo.StartRun(ctx, run(t, a.ID(), t0.Add(4*time.Second)), 3)
	if err != nil || ok {
		t.Fatalf("the fourth concurrent run must be refused: ok=%v err=%v", ok, err)
	}
	runs, _ := repo.Runs(ctx, a.ID(), 10)
	if len(runs) != 3 {
		t.Fatalf("runs = %d", len(runs))
	}
}

func TestFusionRuntimeRoundTrip(t *testing.T) {
	repo, ctx := setup(t)
	a := auto(t, "Pair", t0)
	if err := a.SetRuntime("", "", "", "fus_1"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.FusionID() != "fus_1" || got.AgentID() != "" || got.ProviderID() != "" || got.ModelID() != "" {
		t.Fatalf("got fusion=%q agent=%q provider=%q model=%q", got.FusionID(), got.AgentID(), got.ProviderID(), got.ModelID())
	}
	// Update carries fusion_id like every other column.
	if err := a.Describe("Pair renamed", "prompt"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Update(ctx, a, t0); err != nil {
		t.Fatal(err)
	}
	got, err = repo.Get(ctx, a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.FusionID() != "fus_1" || got.Name() != "Pair renamed" {
		t.Fatalf("after update fusion=%q name=%q", got.FusionID(), got.Name())
	}
}

// Search is a literal substring, case-insensitive, in name order — and a
// query's LIKE wildcards are data, not pattern: "a%" must not match "a_b"
// or "axb", while "a_" matches only the literal underscore name.
func TestSearch(t *testing.T) {
	repo, ctx := setup(t)
	mk := func(name string) {
		t.Helper()
		if err := repo.Create(ctx, auto(t, name, t0)); err != nil {
			t.Fatal(err)
		}
	}
	mk("axb")
	mk("a_b")
	mk("Nightly Sync")

	got, err := repo.Search(ctx, "a%", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf(`query "a%%" matched %v — the wildcard must stay literal`, got)
	}
	got, err = repo.Search(ctx, "a_", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name() != "a_b" {
		t.Fatalf(`query "a_" = %v, want only "a_b"`, got)
	}
	got, err = repo.Search(ctx, "nightly", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name() != "Nightly Sync" {
		t.Fatalf("query nightly = %v, want Nightly Sync", got)
	}
	got, err = repo.Search(ctx, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name() > got[1].Name() {
		t.Fatalf("empty query must answer the first %d by name: %v", 2, got)
	}
}

func TestImportDigestSeparatesFusionRows(t *testing.T) {
	repo, ctx := setup(t)
	s, err := valueobject.NewCronSchedule("* * * * *", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	a, err := aggregate.NewAutomation("", "Pair", "prompt", t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetRuntime("", "", "", "fus_1"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetSchedule(s, t0); err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(ctx, a); err != nil {
		t.Fatal(err)
	}
	// Same id and fields but no fusion: the digests differ, so the import
	// conflicts instead of no-oping over the stored row.
	twinSame, err := aggregate.NewAutomation(a.ID(), "Pair", "prompt", t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := twinSame.SetRuntime("", "prov", "model", ""); err != nil {
		t.Fatal(err)
	}
	if err := twinSame.SetSchedule(s, t0); err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(ctx, twinSame); err == nil {
		t.Fatal("a non-fusion twin of a fusion row must conflict, not no-op")
	}
	// Re-importing the same fusion row is the no-op the ledger expects.
	again, err := aggregate.NewAutomation(a.ID(), "Pair", "prompt", t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := again.SetRuntime("", "", "", "fus_1"); err != nil {
		t.Fatal(err)
	}
	if err := again.SetSchedule(s, t0); err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(ctx, again); err != nil {
		t.Fatalf("identical fusion re-import must no-op: %v", err)
	}
}

func checkedAuto(t *testing.T, repo *Repository, ctx context.Context, at time.Time) *aggregate.Automation {
	t.Helper()
	a := auto(t, "Checked", at)
	if err := a.SetCheck(aggregate.AutomationCheck{Kind: enum.WatchURL, Target: "https://example.com/feed", When: enum.WatchOnChange}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestCheckRoundTrip(t *testing.T) {
	repo, ctx := setup(t)
	a := checkedAuto(t, repo, ctx, t0)
	got, err := repo.Get(ctx, a.ID())
	if err != nil {
		t.Fatal(err)
	}
	c := got.Check()
	if c.IsZero() || c.Kind != enum.WatchURL || c.Target != "https://example.com/feed" || c.When != enum.WatchOnChange {
		t.Fatalf("check = %+v", c)
	}
	// An automation without one reads back zero.
	plain := auto(t, "Plain", t0)
	if err := repo.Create(ctx, plain); err != nil {
		t.Fatal(err)
	}
	got, err = repo.Get(ctx, plain.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !got.Check().IsZero() {
		t.Fatalf("plain check = %+v", got.Check())
	}
}

func TestSkipAndCheckState(t *testing.T) {
	repo, ctx := setup(t)
	a := checkedAuto(t, repo, ctx, t0)
	key := a.Check().Key()
	at := t0.Add(time.Minute)

	// The first look is new; nothing stored yet.
	st, err := repo.CheckState(ctx, a.ID(), key)
	if err != nil || st.Status != enum.AutomationCheckNew {
		t.Fatalf("state = %+v, %v", st, err)
	}

	// Skip spends the firing like a claim but opens no run.
	a.Claim(at)
	ok, err := repo.Skip(ctx, a)
	if err != nil || !ok {
		t.Fatalf("skip = %v, %v", ok, err)
	}
	if n := len(mustRuns(t, repo, ctx, a.ID())); n != 0 {
		t.Fatalf("skip opened %d runs", n)
	}
	if err := repo.SaveCheck(ctx, a.ID(), key, enum.AutomationCheckIdle, "", at); err != nil {
		t.Fatal(err)
	}
	st, err = repo.CheckState(ctx, a.ID(), key)
	if err != nil || st.Status != enum.AutomationCheckIdle || st.CheckedAt.IsZero() {
		t.Fatalf("state = %+v, %v", st, err)
	}

	// A run going refuses the skip; the firing stays due.
	r := run(t, a.ID(), at)
	if ok, err := repo.StartRun(ctx, r, 1); err != nil || !ok {
		t.Fatalf("start run = %v, %v", ok, err)
	}
	a2, err := repo.Get(ctx, a.ID())
	if err != nil {
		t.Fatal(err)
	}
	a2.Claim(at)
	if ok, err := repo.Skip(ctx, a2); err != nil || ok {
		t.Fatalf("skip while running = %v, %v", ok, err)
	}
	r.Finish(enum.RunCompleted, "", at.Add(time.Second))
	if err := repo.SaveRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	// A changed version refuses it too: hold one read back while another
	// write bumps the stored version.
	stale, _ := repo.Get(ctx, a.ID())
	stale.Claim(at)
	fresh, _ := repo.Get(ctx, a.ID())
	fresh.Claim(at)
	if err := repo.Update(ctx, fresh, fresh.UpdatedAt()); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.Skip(ctx, stale); err != nil {
		t.Fatal(err)
	} else if ok {
		t.Fatal("skip on a stale version must refuse")
	}
	cur, _ := repo.Get(ctx, a.ID())
	cur.Claim(at)
	if ok, err := repo.Skip(ctx, cur); err != nil {
		t.Fatal(err)
	} else if !ok {
		t.Fatal("fresh skip refused")
	}

	// SaveCheck keeps the baseline for the same key, drops it for another.
	if err := repo.KeepCheckBaseline(ctx, a.ID(), key, "digest-one"); err != nil {
		t.Fatal(err)
	}
	st, _ = repo.CheckState(ctx, a.ID(), key)
	if st.Baseline != "digest-one" {
		t.Fatalf("baseline = %q", st.Baseline)
	}
	if err := repo.SaveCheck(ctx, a.ID(), key, enum.AutomationCheckStarted, "", at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	st, _ = repo.CheckState(ctx, a.ID(), key)
	if st.Baseline != "digest-one" {
		t.Fatalf("same key lost baseline: %+v", st)
	}
	other := "another-definition-key"
	if err := repo.SaveCheck(ctx, a.ID(), other, enum.AutomationCheckIdle, "", at.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	st, _ = repo.CheckState(ctx, a.ID(), key)
	if st.Status != enum.AutomationCheckNew || st.Baseline != "" {
		t.Fatalf("old key state = %+v", st)
	}
	st, _ = repo.CheckState(ctx, a.ID(), other)
	if st.Status != enum.AutomationCheckIdle || st.Baseline != "" {
		t.Fatalf("new key state = %+v", st)
	}

	// KeepCheckBaseline writes only while the state belongs to the key.
	if err := repo.KeepCheckBaseline(ctx, a.ID(), key, "late-digest"); err != nil {
		t.Fatal(err)
	}
	st, _ = repo.CheckState(ctx, a.ID(), other)
	if st.Baseline != "" {
		t.Fatalf("outdated key wrote baseline: %+v", st)
	}

	// None of the state writes touch the automation row.
	row, err := repo.Get(ctx, a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if row.UpdatedAt() != cur.UpdatedAt() {
		t.Fatalf("updated_at moved: %v vs %v", row.UpdatedAt(), cur.UpdatedAt())
	}
}

func mustRuns(t *testing.T, repo *Repository, ctx context.Context, id string) []entity.AutomationRun {
	t.Helper()
	runs, err := repo.Runs(ctx, id, 100)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestCheckStateDeleteCascade(t *testing.T) {
	repo, ctx := setup(t)
	a := checkedAuto(t, repo, ctx, t0)
	key := a.Check().Key()
	if err := repo.SaveCheck(ctx, a.ID(), key, enum.AutomationCheckBroken, "dns", t0); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, a.ID()); err != nil {
		t.Fatal(err)
	}
	st, err := repo.CheckState(ctx, a.ID(), key)
	if err != nil || st.Status != enum.AutomationCheckNew {
		t.Fatalf("state after delete = %+v, %v", st, err)
	}
}

func TestMergeKeepsCheckState(t *testing.T) {
	repo, ctx := setup(t)
	a := checkedAuto(t, repo, ctx, t0)
	key := a.Check().Key()
	if err := repo.SaveCheck(ctx, a.ID(), key, enum.AutomationCheckIdle, "", t0); err != nil {
		t.Fatal(err)
	}
	if err := repo.KeepCheckBaseline(ctx, a.ID(), key, "base"); err != nil {
		t.Fatal(err)
	}
	// Merge the same definition: the state row survives untouched.
	if err := repo.Merge(ctx, a); err != nil {
		t.Fatal(err)
	}
	st, err := repo.CheckState(ctx, a.ID(), key)
	if err != nil || st.Status != enum.AutomationCheckIdle || st.Baseline != "base" {
		t.Fatalf("state after merge = %+v, %v", st, err)
	}
	got, _ := repo.Get(ctx, a.ID())
	if got.Check().Key() != key {
		t.Fatal("merge lost the check definition")
	}
}

// A row without a check digests exactly as it did before checks existed:
// the four check fields join the digest only when a check is set.
func TestImportDigestUnchangedWithoutCheck(t *testing.T) {
	a, err := aggregate.NewAutomation("au_fixed", "Pair", "prompt", t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetRuntime("", "prov", "model", ""); err != nil {
		t.Fatal(err)
	}
	s, err := valueobject.NewCronSchedule("* * * * *", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetSchedule(s, t0); err != nil {
		t.Fatal(err)
	}
	// sha256 of the pre-check field list for this row — the value the
	// importer compared against before #393.
	const want = "27346d2a04d2e0e3ea25efe3c0de6a40f3633e95a64d406c5129a5cfb9558869"
	if got := automationDigest(a); got != want {
		t.Fatalf("digest = %s, want %s", got, want)
	}
	// Setting a check changes it, and clearing restores it.
	if err := a.SetCheck(aggregate.AutomationCheck{Kind: enum.WatchURL, Target: "https://x.example", When: enum.WatchOnChange}); err != nil {
		t.Fatal(err)
	}
	checked := automationDigest(a)
	if checked == want {
		t.Fatal("a checked row kept the unchecked digest")
	}
	if err := a.SetCheck(aggregate.AutomationCheck{}); err != nil {
		t.Fatal(err)
	}
	if got := automationDigest(a); got != want {
		t.Fatalf("cleared check digest = %s, want %s", got, want)
	}
}

func TestChangeNotices(t *testing.T) {
	repo, ctx := setup(t)
	type notice struct {
		id      string
		deleted bool
	}
	var got []notice
	repo.OnChange(func(id string, deleted bool) { got = append(got, notice{id, deleted}) })

	a := auto(t, "Hourly", t0)
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	// A refused write — the id is taken — says nothing.
	if err := repo.Create(ctx, a); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("duplicate: %v", err)
	}
	// A run starting and finishing each announce the automation.
	r := run(t, a.ID(), t0)
	if ok, err := repo.StartRun(ctx, r, 2); err != nil || !ok {
		t.Fatalf("start run = %v, %v", ok, err)
	}
	r.Finish(enum.RunCompleted, "", t0.Add(time.Minute))
	if err := repo.SaveRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	// A claim lands and announces; an edit read before it then loses on
	// the version guard and announces nothing.
	edit, _ := repo.Get(ctx, a.ID())
	readAt := edit.UpdatedAt()
	edit.Touch(t0.Add(2 * time.Minute))
	if !claim(t, repo, ctx, a, t0.Add(2*time.Minute)) {
		t.Fatal("the claim should land")
	}
	if err := repo.Update(ctx, edit, readAt); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("stale edit: %v", err)
	}
	if err := repo.Delete(ctx, "au_missing"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing delete: %v", err)
	}
	want := []notice{{a.ID(), false}, {a.ID(), false}, {a.ID(), false}, {a.ID(), false}}
	if len(got) != len(want) {
		t.Fatalf("notices = %+v, want %d", got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("notice %d = %+v, want %+v (all: %+v)", i, got[i], want[i], got)
		}
	}
	if err := repo.Delete(ctx, a.ID()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 || got[4] != (notice{a.ID(), true}) {
		t.Fatalf("delete notice = %+v", got)
	}
}
