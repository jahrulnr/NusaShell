package appboss

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoboss "github.com/jahrulnr/nusashell/infrastructure/repository/boss"
)

// fakeProbe answers each check with the result set for its target and records
// the calls that actually reached the adapter.
type fakeProbe struct {
	mu      sync.Mutex
	results map[string]valueobject.WatchResult
	calls   []probeCall
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

type probeCall struct {
	check  enum.WatchCheck
	target string
}

func (p *fakeProbe) Probe(ctx context.Context, check enum.WatchCheck, target string) valueobject.WatchResult {
	p.mu.Lock()
	p.calls = append(p.calls, probeCall{check: check, target: target})
	r := p.results[target]
	started, release := p.started, p.release
	p.mu.Unlock()
	if started != nil {
		p.once.Do(func() { close(started) })
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	return r
}

func (p *fakeProbe) set(target string, r valueobject.WatchResult) {
	p.mu.Lock()
	p.results[target] = r
	p.mu.Unlock()
}

func (p *fakeProbe) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

type watchRig struct {
	*rig
	probe *fakeProbe
	path  string
}

// newWatchRig wires NusaBoss through New, with a real watcher store.
func newWatchRig(t *testing.T) *watchRig {
	return newWatchRigWithStore(t, nil)
}

func newWatchRigWithStore(t *testing.T, store drepo.WatcherRepository) *watchRig {
	t.Helper()
	cfg := config.BossConfig{Workspace: t.TempDir(), Heartbeat: "on", HeartbeatInterval: config.Duration(30 * time.Minute)}
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	r := &rig{rooms: &fakeRooms{convs: map[string]*aggregate.Conversation{}}, inbox: &fakeInbox{},
		runner: &fakeRunner{runs: make(chan appjob.SendOptions, 8)}, sender: &fakeSender{up: true}, alerts: &fakeAlerts{}, now: &now, cfg: &cfg}
	probe := &fakeProbe{results: map[string]valueobject.WatchResult{}}
	path := filepath.Join(t.TempDir(), "watchers.json")
	if store == nil {
		store = repoboss.NewWatchers(path)
	}
	r.app = New(Deps{Rooms: r.rooms, Inbox: r.inbox, Runner: r.runner, Chats: &fakeLinks{}, Sender: r.sender, Alerts: r.alerts,
		Settings: func() (config.BossConfig, error) { return *r.cfg, nil },
		Route:    func() Route { return Route{Provider: "p", Model: "m"} },
		Watchers: store, Probe: probe})
	r.app.now = func() time.Time { return *r.now }
	if _, err := r.app.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &watchRig{rig: r, probe: probe, path: path}
}

func (r *watchRig) incident(key string) *Incident {
	r.app.mu.Lock()
	defer r.app.mu.Unlock()
	if in := r.app.incidents[key]; in != nil {
		c := *in
		return &c
	}
	return nil
}

func TestWatcherCatalogIsServerDeclared(t *testing.T) {
	r := newWatchRig(t)
	got := r.app.WatcherCatalog()
	if len(got) != 2 || got[0].ID != "tcp" || got[1].ID != "url" ||
		got[0].TargetPlaceholder != "127.0.0.1:5432" || got[1].TargetPlaceholder != "https://example.com/health" {
		t.Fatalf("catalog = %+v", got)
	}
	got[0].ID = "command"
	if again := r.app.WatcherCatalog(); again[0].ID != "tcp" {
		t.Fatalf("catalog was mutable stored data: %+v", again)
	}
}

func TestWatcherInputIsValidated(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	for _, in := range []WatcherInput{
		{Name: new("API Prod"), Check: new("command"), Target: new("true")},
		{Name: new("legacy"), Check: new("command"), Target: new("true")},
		{Name: new("api"), Check: new("ping"), Target: new("true")},
		{Name: new("api"), Check: new("tcp"), Target: new("localhost")},
		{Name: new("api"), Check: new("tcp"), Target: new("localhost:0")},
		{Name: new("api"), Check: new("tcp"), Target: new("[::1]:65536")},
		{Name: new("api"), Check: new("url"), Target: new("ftp://x")},
		{Name: new("api"), Check: new("tcp"), Target: new("127.0.0.1:5432"), Every: new("30s")},
		{Name: new("api"), Check: new("tcp"), Target: new("127.0.0.1:5432"), FireOn: new("match")},
		{Name: new("api"), Check: new("tcp"), Target: new("127.0.0.1:5432"), FireOn: new("match"), Pattern: new("(")},
		{Name: new("api"), Check: new("tcp"), Target: new("127.0.0.1:5432"), Wake: new("later")},
	} {
		if _, err := r.app.AddWatcher(ctx, in); err == nil {
			t.Fatalf("AddWatcher(%+v) succeeded, want a refusal", in)
		}
	}
	if _, err := os.Stat(r.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused registration wrote the store: %v", err)
	}
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("tcp"), Target: new("127.0.0.1:5432")}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("url"), Target: new("https://x")}); err == nil {
		t.Fatal("a second watcher took the same name")
	}
}

func TestFailWatcherWaitsForTheHeartbeatAndClears(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	v, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("tcp"), Target: new("127.0.0.1:5432"),
		Note: new("restart the api container once")})
	if err != nil || v.Status != "new" || v.Every != "5m0s" || v.FireOn != "fail" || v.Wake != "heartbeat" {
		t.Fatalf("added = %+v, %v; want the defaults", v, err)
	}
	r.probe.set("127.0.0.1:5432", valueobject.WatchResult{Output: "connection refused"})
	v, err = r.app.RunWatcher(ctx, "api")
	if err != nil || v.Status != "firing" || v.Detail != "connection refused" {
		t.Fatalf("run = %+v, %v; want firing with the output", v, err)
	}
	if in := r.incident("watch.api"); in == nil || in.Severity != enum.EventRoutine || in.Source != EventSourceWatcher {
		t.Fatalf("incident = %+v; want a routine watcher incident", in)
	}
	if len(r.inbox.accepted) != 0 {
		t.Fatalf("a heartbeat watcher delivered at once: %+v", r.inbox.accepted)
	}
	if got := r.probe.calls[0]; got.check != enum.WatchTCP || got.target != "127.0.0.1:5432" {
		t.Fatalf("probe call = %+v", got)
	}
	body := r.app.heartbeatBody()
	for _, want := range []string{"- api [tcp, every 5m0s, fires on fail, wakes heartbeat]: firing", "connection refused", "owner's note: restart the api container once", "api: check failed"} {
		if !strings.Contains(body, want) {
			t.Fatalf("heartbeat lacks %q:\n%s", want, body)
		}
	}

	r.probe.set("127.0.0.1:5432", valueobject.WatchResult{Passed: true, Output: "connected"})
	if v, _ := r.app.RunWatcher(ctx, "api"); v.Status != "ok" {
		t.Fatalf("after recovery status = %q", v.Status)
	}
	if in := r.incident("watch.api"); in != nil {
		t.Fatalf("incident still open after recovery: %+v", in)
	}
}

func TestWakeNowWatcherDeliversAnUrgentEvent(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("site"), Check: new("url"), Target: new("https://example.test"),
		FireOn: new("match"), Pattern: new("HTTP 5\\d\\d"), Wake: new("now")}); err != nil {
		t.Fatal(err)
	}
	r.probe.set("https://example.test", valueobject.WatchResult{Output: "HTTP 503\nmaintenance"})
	if _, err := r.app.RunWatcher(ctx, "site"); err != nil {
		t.Fatal(err)
	}
	<-r.runner.runs
	if len(r.inbox.accepted) != 1 {
		t.Fatalf("accepted = %+v; want one event", r.inbox.accepted)
	}
	ev := r.inbox.accepted[0]
	if ev.Key != "watch.site" || ev.Severity != enum.EventUrgent || ev.Source != EventSourceWatcher {
		t.Fatalf("event = %+v", ev)
	}
}

func TestChangeWatcherFiresOncePerChange(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	const target = "https://example.test/release"
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("release"), Check: new("url"), Target: new(target), FireOn: new("change")}); err != nil {
		t.Fatal(err)
	}
	run := func(out string) string {
		r.probe.set(target, valueobject.WatchResult{Passed: true, Output: out})
		v, err := r.app.RunWatcher(ctx, "release")
		if err != nil {
			t.Fatal(err)
		}
		return v.Status
	}
	if got := run("v1"); got != "ok" {
		t.Fatalf("baseline = %q, want ok", got)
	}
	if got := run("v2"); got != "firing" || r.incident("watch.release") == nil {
		t.Fatalf("change = %q, incident %+v; want firing", got, r.incident("watch.release"))
	}
	if got := run("v2"); got != "ok" || r.incident("watch.release") != nil {
		t.Fatalf("unchanged = %q, incident %+v; want cleared", got, r.incident("watch.release"))
	}
}

func TestBrokenWatcherIsItsOwnIncident(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	const target = "db.internal:5432"
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("db"), Check: new("tcp"), Target: new(target)}); err != nil {
		t.Fatal(err)
	}
	r.probe.set(target, valueobject.WatchResult{Err: "lookup db.internal: no such host"})
	if v, _ := r.app.RunWatcher(ctx, "db"); v.Status != "broken" {
		t.Fatalf("status = %q, want broken", v.Status)
	}
	if r.incident("watch.db.broken") == nil || r.incident("watch.db") != nil {
		t.Fatal("a broken check must open its own incident and never the firing one")
	}
	r.probe.set(target, valueobject.WatchResult{Passed: true})
	r.app.RunWatcher(ctx, "db")
	if r.incident("watch.db.broken") != nil {
		t.Fatal("the broken incident outlived the mended check")
	}
}

func TestWatcherEditsDeletesAndPersists(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	const target = "127.0.0.1:5432"
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("tcp"), Target: new(target)}); err != nil {
		t.Fatal(err)
	}
	r.probe.set(target, valueobject.WatchResult{Output: "connection refused"})
	r.app.RunWatcher(ctx, "api")

	// A refused edit changes nothing.
	if _, err := r.app.UpdateWatcher(ctx, "api", WatcherInput{Every: new("10s")}); err == nil {
		t.Fatal("an interval under a minute was accepted")
	}
	if _, err := r.app.UpdateWatcher(ctx, "api", WatcherInput{Check: new("command"), Target: new("true")}); err == nil {
		t.Fatal("a supported watcher was edited into a command")
	}
	// Turning it off starts it over and closes what it had open.
	v, err := r.app.UpdateWatcher(ctx, "api", WatcherInput{Enabled: new(false), Every: new("1h")})
	if err != nil || v.Status != "off" || v.Every != "1h0m0s" || !v.NextRunAt.IsZero() {
		t.Fatalf("disabled = %+v, %v", v, err)
	}
	if r.incident("watch.api") != nil {
		t.Fatal("the incident outlived the disabled watcher")
	}

	// What was saved comes back in a new process.
	again := repoboss.NewWatchers(r.path)
	list, err := again.List(ctx)
	if err != nil || len(list) != 1 || list[0].Name() != "api" || list[0].Enabled() || list[0].Every() != time.Hour {
		t.Fatalf("reloaded = %+v, %v", list, err)
	}

	if err := r.app.DeleteWatcher(ctx, "api"); err != nil {
		t.Fatal(err)
	}
	if len(r.app.Watchers()) != 0 {
		t.Fatal("the watcher is still listed")
	}
	if list, _ := again.List(ctx); len(list) != 0 {
		t.Fatalf("the store still holds %d watchers", len(list))
	}
}

func TestDueWatchersRunOnTheirSchedule(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	const target = "127.0.0.1:5432"
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("tcp"), Target: new(target), Every: new("5m")}); err != nil {
		t.Fatal(err)
	}
	r.probe.set(target, valueobject.WatchResult{Passed: true})
	wait := func(n int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for r.probe.count() < n && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		// Let the run settle its record before the next decision.
		for {
			r.app.watchMu.Lock()
			busy := len(r.app.watchRunning) > 0
			r.app.watchMu.Unlock()
			if !busy {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
	r.app.runDueWatchers(ctx) // never run: due at once
	wait(1)
	*r.now = r.now.Add(4 * time.Minute)
	r.app.runDueWatchers(ctx)
	time.Sleep(20 * time.Millisecond)
	if got := r.probe.count(); got != 1 {
		t.Fatalf("ran %d times before its interval, want 1", got)
	}
	*r.now = r.now.Add(time.Minute)
	r.app.runDueWatchers(ctx)
	wait(2)
	if got := r.probe.count(); got != 2 {
		t.Fatalf("ran %d times, want 2 once due", got)
	}
}

func TestLateResultFromAnEditedDefinitionIsDiscarded(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	const target = "127.0.0.1:5432"
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("tcp"), Target: new(target)}); err != nil {
		t.Fatal(err)
	}
	r.probe.set(target, valueobject.WatchResult{Output: "connection refused"})
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	r.probe.started, r.probe.release = started, release
	go func() {
		_, err := r.app.RunWatcher(ctx, "api")
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not start")
	}
	if _, err := r.app.UpdateWatcher(ctx, "api", WatcherInput{FireOn: new("change")}); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run did not finish")
	}
	v, err := r.app.Watcher("api")
	if err != nil || v.Status != "new" || !v.LastRunAt.IsZero() || v.FireOn != "change" {
		t.Fatalf("edited watcher adopted a late result: %+v, %v", v, err)
	}
	if r.incident("watch.api") != nil {
		t.Fatal("a late result opened an incident for the edited definition")
	}
}

func TestLegacyWatcherMigratesClosesIncidentsAndNeverRuns(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	created := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	record := map[string]any{"id": "wa_old", "name": "old", "check": "command", "target": "printf old > proof.txt",
		"every": (5 * time.Minute).Nanoseconds(), "fireOn": "fail", "wake": "now", "note": "owner note", "enabled": true, "status": "firing",
		"detail": "old output", "digest": "old-digest", "lastRunAt": created.Add(time.Hour), "firingSince": created.Add(time.Hour),
		"createdAt": created, "updatedAt": created.Add(2 * time.Hour)}
	raw, err := json.Marshal([]any{record})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	r.app.note(valueobject.NewSystemEvent("watch.old", EventSourceWatcher, enum.EventUrgent, "old condition"))
	r.app.note(valueobject.NewSystemEvent("watch.old.broken", EventSourceWatcher, enum.EventRoutine, "old break"))
	r.probe.set("printf old > proof.txt", valueobject.WatchResult{Passed: true, Output: "must not run"})

	r.app.loadWatchers(ctx)
	v, err := r.app.Watcher("old")
	if err != nil || v.Check != "command" || v.Target != "printf old > proof.txt" || v.Enabled || v.Status != "unsupported" ||
		v.Detail != aggregate.UnsupportedWatchDetail || v.Running || !v.LastRunAt.IsZero() || !v.FiringSince.IsZero() || !v.NextRunAt.IsZero() {
		t.Fatalf("migrated view = %+v, %v", v, err)
	}
	if r.incident("watch.old") != nil || r.incident("watch.old.broken") != nil {
		t.Fatal("legacy incidents survived migration")
	}
	if len(r.inbox.accepted) != 0 {
		t.Fatalf("migration emitted an event: %+v", r.inbox.accepted)
	}
	r.app.runDueWatchers(ctx)
	if r.app.runWatcher(ctx, "wa_old") {
		t.Fatal("legacy watcher reached the probe runner")
	}
	if _, err := r.app.RunWatcher(ctx, "old"); err == nil {
		t.Fatal("run-now accepted a legacy watcher")
	}
	if _, err := r.app.UpdateWatcher(ctx, "old", WatcherInput{Enabled: new(true)}); err == nil {
		t.Fatal("enable accepted a legacy watcher")
	}
	if _, err := r.app.UpdateWatcher(ctx, "old", WatcherInput{Check: new("command"), Target: new("true")}); err == nil {
		t.Fatal("edit accepted a legacy watcher")
	}
	if got := r.probe.count(); got != 0 {
		t.Fatalf("legacy watcher reached the probe %d times", got)
	}

	list, err := repoboss.NewWatchers(r.path).List(ctx)
	if err != nil || len(list) != 1 || !list[0].Unsupported() || list[0].Enabled() {
		t.Fatalf("legacy watcher did not survive reload: %+v, %v", list, err)
	}
	if err := r.app.DeleteWatcher(ctx, "old"); err != nil {
		t.Fatalf("delete legacy watcher: %v", err)
	}
	if len(r.app.Watchers()) != 0 {
		t.Fatal("legacy watcher remained listed after delete")
	}
}

type watcherListStore struct {
	list []*aggregate.Watcher
	err  error
}

func (s watcherListStore) List(context.Context) ([]*aggregate.Watcher, error) { return s.list, s.err }
func (s watcherListStore) Save(context.Context, []*aggregate.Watcher) error   { return nil }

func TestMigrationPersistenceErrorDoesNotReenableLegacyWatcher(t *testing.T) {
	legacy, err := aggregate.NewWatcher("", "old", enum.WatchCommand, "printf old", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	store := watcherListStore{list: []*aggregate.Watcher{legacy}, err: errors.New("migration write failed")}
	r := newWatchRigWithStore(t, store)
	r.app.loadWatchers(context.Background())
	v, err := r.app.Watcher("old")
	if err != nil || v.Status != "unsupported" || v.Enabled {
		t.Fatalf("failed migration view = %+v, %v", v, err)
	}
	if r.app.runWatcher(context.Background(), legacy.ID()) {
		t.Fatal("failed migration made the legacy watcher runnable")
	}
}

func TestWatcherChangeNotices(t *testing.T) {
	r := newWatchRig(t)
	var mu sync.Mutex
	var got []string
	// The capture only records — it never calls back into the app, so it
	// is safe wherever the emit lands relative to watchMu.
	r.app.watcherChanged = func(id string) { mu.Lock(); got = append(got, id); mu.Unlock() }
	ctx := context.Background()

	v, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("tcp"), Target: new("127.0.0.1:5432")})
	if err != nil {
		t.Fatal(err)
	}
	// The collection write announces broadly — no id.
	if len(got) != 1 || got[0] != "" {
		t.Fatalf("add notices = %v, want one broad notice", got)
	}

	// A run announces its start before the probe blocks, and its finish
	// after — the page sees Checking… then the verdict without polling.
	started := make(chan struct{})
	release := make(chan struct{})
	r.probe.started = started
	r.probe.release = release
	result := make(chan error, 1)
	go func() {
		_, err := r.app.RunWatcher(ctx, v.ID)
		result <- err
	}()
	<-started
	mu.Lock()
	n, ids := len(got), append([]string(nil), got...)
	mu.Unlock()
	if n != 2 || ids[1] != v.ID {
		t.Fatalf("start notices = %v, want broad + %q", ids, v.ID)
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	ids = append([]string(nil), got...)
	mu.Unlock()
	if len(ids) != 3 || ids[2] != v.ID {
		t.Fatalf("finish notices = %v, want %q again", ids, v.ID)
	}

	if err := r.app.DeleteWatcher(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	ids = append([]string(nil), got...)
	mu.Unlock()
	if len(ids) != 4 || ids[3] != "" {
		t.Fatalf("delete notices = %v, want a closing broad notice", ids)
	}
}
