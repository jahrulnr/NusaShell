package appboss

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoboss "github.com/jahrulnr/nusashell/infrastructure/repository/boss"
)

// fakeProbe answers each check with the result set for its target.
type fakeProbe struct {
	mu      sync.Mutex
	results map[string]valueobject.WatchResult
	dirs    []string
}

func (p *fakeProbe) Probe(_ context.Context, _ enum.WatchCheck, target, dir string) valueobject.WatchResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dirs = append(p.dirs, dir)
	return p.results[target]
}

func (p *fakeProbe) set(target string, r valueobject.WatchResult) {
	p.mu.Lock()
	p.results[target] = r
	p.mu.Unlock()
}

type watchRig struct {
	*rig
	probe *fakeProbe
	path  string
}

// newWatchRig wires NusaBoss through New, with a real watcher store.
func newWatchRig(t *testing.T) *watchRig {
	t.Helper()
	cfg := config.BossConfig{Workspace: t.TempDir(), Heartbeat: "on", HeartbeatInterval: config.Duration(30 * time.Minute)}
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	r := &rig{rooms: &fakeRooms{convs: map[string]*aggregate.Conversation{}}, inbox: &fakeInbox{},
		runner: &fakeRunner{runs: make(chan appjob.SendOptions, 8)}, sender: &fakeSender{up: true}, alerts: &fakeAlerts{}, now: &now, cfg: &cfg}
	probe := &fakeProbe{results: map[string]valueobject.WatchResult{}}
	path := filepath.Join(t.TempDir(), "watchers.json")
	r.app = New(Deps{Rooms: r.rooms, Inbox: r.inbox, Runner: r.runner, Chats: fakeLinks{}, Sender: r.sender, Alerts: r.alerts,
		Settings: func() (config.BossConfig, error) { return *r.cfg, nil },
		Route:    func() Route { return Route{Provider: "p", Model: "m"} },
		Watchers: repoboss.NewWatchers(path), Probe: probe})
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

func TestWatcherInputIsValidated(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	for _, in := range []WatcherInput{
		{Name: new("API Prod"), Check: new("command"), Target: new("true")},
		{Name: new("api"), Check: new("ping"), Target: new("true")},
		{Name: new("api"), Check: new("url"), Target: new("ftp://x")},
		{Name: new("api"), Check: new("command"), Target: new("true"), Every: new("30s")},
		{Name: new("api"), Check: new("command"), Target: new("true"), FireOn: new("match")},
		{Name: new("api"), Check: new("command"), Target: new("true"), FireOn: new("match"), Pattern: new("(")},
		{Name: new("api"), Check: new("command"), Target: new("true"), Wake: new("later")},
	} {
		if _, err := r.app.AddWatcher(ctx, in); err == nil {
			t.Fatalf("AddWatcher(%+v) succeeded, want a refusal", in)
		}
	}
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("command"), Target: new("true")}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("url"), Target: new("https://x")}); err == nil {
		t.Fatal("a second watcher took the same name")
	}
}

func TestFailWatcherWaitsForTheHeartbeatAndClears(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	v, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("command"), Target: new("curl api"),
		Note: new("restart the api container once")})
	if err != nil || v.Status != "new" || v.Every != "5m0s" || v.FireOn != "fail" || v.Wake != "heartbeat" {
		t.Fatalf("added = %+v, %v; want the defaults", v, err)
	}
	r.probe.set("curl api", valueobject.WatchResult{Output: "connection refused\n(exit 7)"})
	v, err = r.app.RunWatcher(ctx, "api")
	if err != nil || v.Status != "firing" || v.Detail != "connection refused\n(exit 7)" {
		t.Fatalf("run = %+v, %v; want firing with the output", v, err)
	}
	if in := r.incident("watch.api"); in == nil || in.Severity != enum.EventRoutine || in.Source != EventSourceWatcher {
		t.Fatalf("incident = %+v; want a routine watcher incident", in)
	}
	if len(r.inbox.accepted) != 0 {
		t.Fatalf("a heartbeat watcher delivered at once: %+v", r.inbox.accepted)
	}
	if r.probe.dirs[0] != r.cfg.Workspace {
		t.Fatalf("check ran in %q, want the NusaBoss workspace", r.probe.dirs[0])
	}
	body := r.app.heartbeatBody()
	for _, want := range []string{"- api [command, every 5m0s, fires on fail, wakes heartbeat]: firing", "connection refused", "owner's note: restart the api container once", "api: check failed"} {
		if !strings.Contains(body, want) {
			t.Fatalf("heartbeat lacks %q:\n%s", want, body)
		}
	}

	r.probe.set("curl api", valueobject.WatchResult{Passed: true, Output: "ok"})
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
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("release"), Check: new("command"), Target: new("latest"), FireOn: new("change")}); err != nil {
		t.Fatal(err)
	}
	run := func(out string) string {
		r.probe.set("latest", valueobject.WatchResult{Passed: true, Output: out})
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
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("db"), Check: new("command"), Target: new("pg_isready")}); err != nil {
		t.Fatal(err)
	}
	r.probe.set("pg_isready", valueobject.WatchResult{Err: "command not found"})
	if v, _ := r.app.RunWatcher(ctx, "db"); v.Status != "broken" {
		t.Fatalf("status = %q, want broken", v.Status)
	}
	if r.incident("watch.db.broken") == nil || r.incident("watch.db") != nil {
		t.Fatal("a broken check must open its own incident and never the firing one")
	}
	r.probe.set("pg_isready", valueobject.WatchResult{Passed: true})
	r.app.RunWatcher(ctx, "db")
	if r.incident("watch.db.broken") != nil {
		t.Fatal("the broken incident outlived the mended check")
	}
}

func TestWatcherEditsDeletesAndPersists(t *testing.T) {
	r := newWatchRig(t)
	ctx := context.Background()
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("command"), Target: new("curl api")}); err != nil {
		t.Fatal(err)
	}
	r.probe.set("curl api", valueobject.WatchResult{Output: "down"})
	r.app.RunWatcher(ctx, "api")

	// A refused edit changes nothing.
	if _, err := r.app.UpdateWatcher(ctx, "api", WatcherInput{Every: new("10s")}); err == nil {
		t.Fatal("an interval under a minute was accepted")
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
	if _, err := r.app.AddWatcher(ctx, WatcherInput{Name: new("api"), Check: new("command"), Target: new("curl api"), Every: new("5m")}); err != nil {
		t.Fatal(err)
	}
	r.probe.set("curl api", valueobject.WatchResult{Passed: true})
	ran := func() int {
		r.probe.mu.Lock()
		defer r.probe.mu.Unlock()
		return len(r.probe.dirs)
	}
	wait := func(n int) {
		deadline := time.Now().Add(2 * time.Second)
		for ran() < n && time.Now().Before(deadline) {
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
	if ran() != 1 {
		t.Fatalf("ran %d times before its interval, want 1", ran())
	}
	*r.now = r.now.Add(time.Minute)
	r.app.runDueWatchers(ctx)
	wait(2)
	if ran() != 2 {
		t.Fatalf("ran %d times, want 2 once due", ran())
	}
}
