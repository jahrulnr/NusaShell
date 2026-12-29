package appboss

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type memState struct {
	st    drepo.BossState
	saves int
}

func (m *memState) Load(context.Context) (drepo.BossState, error) { return m.st, nil }
func (m *memState) Save(_ context.Context, st drepo.BossState) error {
	m.st = st
	m.saves++
	return nil
}

type fakeCrashLog struct {
	records []dservice.HostCrash
	limit   string
	err     error
	asked   []time.Time
}

func (f *fakeCrashLog) Name() string { return "test log" }
func (f *fakeCrashLog) Since(_ context.Context, t time.Time) ([]dservice.HostCrash, string, error) {
	f.asked = append(f.asked, t)
	var out []dservice.HostCrash
	for _, r := range f.records {
		if r.At.After(t) {
			out = append(out, r)
		}
	}
	return out, f.limit, f.err
}

// withState wires a store and a crash log into a rig and restores, as Start
// does before its loop.
func withState(t *testing.T, r *rig, st *memState, crashes *fakeCrashLog, boot time.Time) {
	t.Helper()
	r.app.state = st
	if crashes != nil {
		r.app.crashes = crashes
	}
	r.app.bootTime = func() (time.Time, error) { return boot, nil }
	r.app.restore(context.Background())
}

func TestRestoreSettlesDeliveriesTheProcessLeft(t *testing.T) {
	r := newRig(t, link(t))
	now := *r.now
	chat := link(t).Chat()
	st := &memState{st: drepo.BossState{
		Heartbeat: drepo.BossHeartbeat{LastAt: now.Add(-10 * time.Minute), LastOutcome: HeartbeatRan},
		Deliveries: []*drepo.BossDelivery{
			{MessageID: "sending", Chat: chat, State: DeliverySending, Attempts: 1, CreatedAt: now.Add(-time.Minute), Text: "a"},
			{MessageID: "old", Chat: chat, State: DeliveryPending, Attempts: 1, CreatedAt: now.Add(-11 * time.Minute), Text: "b"},
			{MessageID: "live", Chat: chat, State: DeliveryPending, Attempts: 1, CreatedAt: now.Add(-2 * time.Minute), NextAt: now, Text: "c"},
		},
	}}
	withState(t, r, st, nil, time.Time{})
	states := map[string]string{}
	for _, d := range r.app.Status().Deliveries {
		states[d.MessageID] = d.State
	}
	if states["sending"] != DeliveryUnknown || states["old"] != DeliveryFailed || states["live"] != DeliveryPending {
		t.Fatalf("restored states = %v", states)
	}
	r.app.retryDeliveries(context.Background())
	if len(r.sender.sent) != 1 || r.sender.sent[0] != "c" {
		t.Fatalf("sent %v; want only the live record, resent from its stored text", r.sender.sent)
	}
	if hb := r.app.Status().Heartbeat; !hb.LastAt.Equal(now.Add(-10 * time.Minute)) {
		t.Fatalf("heartbeat last = %v; want it restored", hb.LastAt)
	}
	for _, d := range st.st.Deliveries {
		if d.MessageID == "live" && d.State != DeliverySent {
			t.Fatalf("saved live delivery = %s, want sent", d.State)
		}
	}
}

// A send is written as "sending" before it is made: the saved document a
// crash would leave reads as unknown on the next start.
func TestSendIsSavedAsSendingFirst(t *testing.T) {
	r := newRig(t, link(t))
	st := &memState{}
	withState(t, r, st, nil, time.Time{})
	var during string
	r.sender.onSend = func() { during = st.st.Deliveries[0].State }
	notifyOwner(t, r, "report")
	if during != DeliverySending {
		t.Fatalf("saved state during the send = %q, want sending", during)
	}
}

func TestUncleanExitIsReportedAndCleanCloseIsNot(t *testing.T) {
	boot := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		prevBoot time.Time
		key      string
	}{
		{"same boot", boot, "nusashell.unclean_exit"},
		{"host rebooted", boot.Add(-6 * time.Hour), "host.unexpected_shutdown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			st := &memState{st: drepo.BossState{Run: drepo.BossRun{Running: true, PID: 41, StartedAt: r.now.Add(-time.Hour), AliveAt: r.now.Add(-5 * time.Minute), BootAt: tc.prevBoot}}}
			withState(t, r, st, nil, boot)
			if !st.st.Run.Running || st.st.Run.PID == 41 {
				t.Fatalf("restore must write this run's marker: %+v", st.st.Run)
			}
			r.app.step(context.Background())
			opts := <-r.runner.runs
			ev := opts.AcceptedRecord.Event()
			if ev.Key != tc.key || ev.Severity != enum.EventUrgent || ev.Source != SourceNusaShell {
				t.Fatalf("event = %+v; want urgent %s", ev, tc.key)
			}
			if !strings.Contains(opts.AcceptedRecord.Content(), "PID 41") {
				t.Fatalf("body does not name the previous process: %q", opts.AcceptedRecord.Content())
			}
			r.app.Close(context.Background())
			if st.st.Run.Running {
				t.Fatal("a clean close must clear the run marker")
			}
			next := newRig(t)
			withState(t, next, st, nil, boot)
			next.app.step(context.Background())
			if len(next.runner.runs) != 0 {
				t.Fatal("a clean exit was reported as a crash")
			}
		})
	}
}

type fakeShutdownLog struct {
	ending dservice.ShutdownEnding
	err    error
	since  []time.Time
	until  []time.Time
}

func (f *fakeShutdownLog) Name() string { return "test shutdown log" }
func (f *fakeShutdownLog) Ending(_ context.Context, since, until time.Time) (dservice.ShutdownEnding, error) {
	f.since = append(f.since, since)
	f.until = append(f.until, until)
	return f.ending, f.err
}

// A host reboot the OS itself initiated — a user restart, an update — is a
// routine record for the heartbeat, not an urgent turn. Only a shutdown the
// host logged as a crash or power loss stays urgent, and so does a log that
// cannot be read.
func TestPlannedHostRestartIsARoutineRecord(t *testing.T) {
	boot := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	prevBoot := boot.Add(-6 * time.Hour)
	for _, tc := range []struct {
		name    string
		ending  dservice.ShutdownEnding
		err     error
		wantKey string
		wantSev enum.EventSeverity
	}{
		{"planned restart", dservice.ShutdownPlanned, nil, "host.planned_restart", enum.EventRoutine},
		{"unexpected ending", dservice.ShutdownUnexpected, nil, "host.unexpected_shutdown", enum.EventUrgent},
		{"no evidence", dservice.ShutdownUnknown, nil, "host.unexpected_shutdown", enum.EventUrgent},
		{"unreadable log", dservice.ShutdownUnknown, errors.New("denied"), "host.unexpected_shutdown", enum.EventUrgent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			logs := &fakeShutdownLog{ending: tc.ending, err: tc.err}
			st := &memState{st: drepo.BossState{Run: drepo.BossRun{Running: true, PID: 41, StartedAt: r.now.Add(-time.Hour), AliveAt: r.now.Add(-5 * time.Minute), BootAt: prevBoot}}}
			withState(t, r, st, nil, boot)
			r.app.shutdowns = logs
			r.app.step(context.Background())
			if len(logs.since) != 1 || !logs.since[0].Equal(prevBoot) {
				t.Fatalf("shutdown probe window = %v, want since %v", logs.since, prevBoot)
			}
			inc := r.app.Status().Incidents
			if len(inc) != 1 || inc[0].Key != tc.wantKey || inc[0].Severity != tc.wantSev {
				t.Fatalf("incidents = %+v; want one %s %s", inc, tc.wantSev, tc.wantKey)
			}
			if tc.wantSev == enum.EventRoutine {
				// A planned restart is a record for the heartbeat, not a turn.
				if len(r.runner.runs) != 0 {
					t.Fatal("a planned restart cost a turn")
				}
				return
			}
			opts := <-r.runner.runs
			if ev := opts.AcceptedRecord.Event(); ev.Key != tc.wantKey || ev.Severity != tc.wantSev {
				t.Fatalf("event = %+v; want urgent %s delivered", ev, tc.wantKey)
			}
		})
	}

	// Same boot never consults the shutdown log: nothing rebooted.
	r := newRig(t)
	logs := &fakeShutdownLog{ending: dservice.ShutdownPlanned}
	st := &memState{st: drepo.BossState{Run: drepo.BossRun{Running: true, PID: 41, StartedAt: r.now.Add(-time.Hour), AliveAt: r.now.Add(-5 * time.Minute), BootAt: boot}}}
	withState(t, r, st, nil, boot)
	r.app.shutdowns = logs
	r.app.step(context.Background())
	if len(logs.since) != 0 {
		t.Fatal("the shutdown log was read for a same-boot exit")
	}
	opts := <-r.runner.runs
	if ev := opts.AcceptedRecord.Event(); ev.Key != "nusashell.unclean_exit" || ev.Severity != enum.EventUrgent {
		t.Fatalf("event = %+v; want urgent nusashell.unclean_exit", ev)
	}
}

func TestCrashLogPolicy(t *testing.T) {
	r := newRig(t)
	logs := &fakeCrashLog{}
	withState(t, r, &memState{}, logs, time.Time{})
	ctx := context.Background()
	at := func(d time.Duration) time.Time { return r.now.Add(d) }

	// A routine app crash is an open incident for the next heartbeat, not a turn.
	*r.now = at(time.Minute)
	logs.records = append(logs.records, dservice.HostCrash{ID: "1", Kind: dservice.CrashApp, Process: "gedit", At: at(-10 * time.Second)})
	r.app.readCrashes(ctx)
	if len(r.runner.runs) != 0 {
		t.Fatal("a routine crash started a turn")
	}
	if inc := r.app.Status().Incidents; len(inc) != 1 || inc[0].Key != "crash.app.gedit" || inc[0].Severity != enum.EventRoutine {
		t.Fatalf("incidents = %+v", inc)
	}
	if body := r.app.heartbeatBody(); !strings.Contains(body, "gedit crashed") {
		t.Fatalf("heartbeat does not carry the crash: %q", body)
	}
	// A reread of the same record is not a second crash.
	r.app.readCrashes(ctx)
	if inc := r.app.Status().Incidents; inc[0].Count != 1 {
		t.Fatalf("reread counted twice: %+v", inc)
	}

	// Two more crashes of it inside the window are a crash loop: urgent.
	*r.now = at(2 * time.Minute)
	logs.records = append(logs.records,
		dservice.HostCrash{ID: "2", Kind: dservice.CrashApp, Process: "gedit", At: at(-20 * time.Second)},
		dservice.HostCrash{ID: "3", Kind: dservice.CrashApp, Process: "gedit", At: at(-10 * time.Second)})
	r.app.readCrashes(ctx)
	opts := <-r.runner.runs
	if ev := opts.AcceptedRecord.Event(); ev.Key != "crash.app.gedit" || ev.Severity != enum.EventUrgent || !strings.Contains(ev.Title, "3 times") {
		t.Fatalf("crash loop event = %+v", ev)
	}

	// A memory kill is urgent at once.
	*r.now = at(3 * time.Minute)
	logs.records = append(logs.records, dservice.HostCrash{ID: "4", Kind: dservice.CrashOOM, Process: "node", PID: 9, At: at(-5 * time.Second), Detail: "Killed process 9 (node)"})
	r.app.readCrashes(ctx)
	opts = <-r.runner.runs
	if ev := opts.AcceptedRecord.Event(); ev.Key != "crash.oom.node" || ev.Severity != enum.EventUrgent {
		t.Fatalf("oom event = %+v", ev)
	}
	if !strings.Contains(opts.AcceptedRecord.Content(), "PID 9") {
		t.Fatalf("body lacks the record: %q", opts.AcceptedRecord.Content())
	}

	// A log it cannot read shows as unavailable, and nothing is delivered.
	logs.err = errors.New("no journal")
	r.app.readCrashes(ctx)
	var crash Source
	for _, s := range r.app.Status().Sources {
		if s.Kind == SourceCrash {
			crash = s
		}
	}
	if crash.State != SourceUnavailable || crash.Detail != "no journal" {
		t.Fatalf("crash source = %+v", crash)
	}
}

// The first read ever looks at nothing from before NusaShell started.
func TestFirstCrashReadStartsNow(t *testing.T) {
	r := newRig(t)
	logs := &fakeCrashLog{records: []dservice.HostCrash{{ID: "old", Kind: dservice.CrashOOM, Process: "x", At: r.now.Add(-time.Hour)}}}
	withState(t, r, &memState{}, logs, time.Time{})
	r.app.readCrashes(context.Background())
	if len(r.runner.runs) != 0 || len(r.app.Status().Incidents) != 0 {
		t.Fatal("a crash from before the first start was reported")
	}
}

// --- watch_exit and the source switches ------------------------------------

// With watch_exit off a start after an unclean exit emits nothing: the
// marker is still consumed, and only a warning is logged. The turns source
// keeps working, and a later clean start reports nothing either.
func TestWatchExitOffSkipsTheUncleanReport(t *testing.T) {
	boot := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	r := newRig(t)
	r.cfg.WatchExit = "off"
	st := &memState{st: drepo.BossState{Run: drepo.BossRun{Running: true, PID: 41, StartedAt: (*r.now).Add(-time.Hour), AliveAt: (*r.now).Add(-5 * time.Minute), BootAt: boot}}}
	withState(t, r, st, nil, boot)
	r.app.step(context.Background())
	if len(r.runner.runs) != 0 {
		t.Fatal("an unclean exit was reported while watch_exit is off")
	}
	if r.app.unclean != nil {
		t.Fatal("the marker was not consumed")
	}
	// The exit switch does not touch the turns source.
	room := otherRoom(t, r)
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, true, apperror.New(401, "invalid api key", nil), providerFact())
	}
	r.deliver()
	if in := incident(r, "runtime.failing.provider.p"); in == nil {
		t.Fatal("watch_exit off also silenced failing turns")
	}
	// A clean close, then a start with the switch on, emits nothing.
	r.app.Close(context.Background())
	next := newRig(t)
	withState(t, next, st, nil, boot)
	next.app.step(context.Background())
	if len(next.runner.runs) != 0 {
		t.Fatal("a clean close was reported as a crash")
	}
}

// The "Failing turns" source row reads off while watch_turns is off.
func TestFailingTurnsSourceShowsOff(t *testing.T) {
	r := newRig(t)
	state := func() string {
		for _, s := range r.app.Status().Sources {
			if s.Kind == "turns" {
				return s.State
			}
		}
		return ""
	}
	if got := state(); got != SourceWatching {
		t.Fatalf("turns source = %q, want watching", got)
	}
	r.cfg.WatchTurns = "off"
	if got := state(); got != SourceOff {
		t.Fatalf("turns source = %q, want off", got)
	}
	r.cfg.WatchTurns = "on"
	if got := state(); got != SourceWatching {
		t.Fatalf("turns source = %q, want watching again", got)
	}
}

// A settings read failure fails open, like the master switch: both sources
// still watch and the streak path still counts.
func TestWatchSwitchesFailOpenOnSettingsError(t *testing.T) {
	r := newRig(t)
	r.app.settings = func() (config.BossConfig, error) { return config.BossConfig{}, errors.New("config unreadable") }
	if !r.app.watching(SourceNusaShell) || !r.app.watching(SourceThreads) {
		t.Fatal("a settings read failure must fail open")
	}
	for _, s := range r.app.Status().Sources {
		if s.Kind == "turns" && s.State != SourceWatching {
			t.Fatalf("turns source = %q, want watching", s.State)
		}
	}
	room := otherRoom(t, r)
	for range threadFailingAfter {
		r.app.TurnFinished(room, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}, true, apperror.New(401, "invalid api key", nil), providerFact())
	}
	r.deliver()
	if in := incident(r, "runtime.failing.provider.p"); in == nil {
		t.Fatal("a settings read failure silenced failing turns")
	}
}

// --- Watching rows ---------------------------------------------------------

// sourceStates answers each listed source's state by kind.
func sourceStates(st Status) map[string]Source {
	out := map[string]Source{}
	for _, s := range st.Sources {
		out[s.Kind] = s
	}
	return out
}

// With NusaBoss off from the start no step has populated the disk and crash
// readings, but the Watching card still lists every row — all off, and only
// the turns row carries its standing detail.
func TestWatchingRowsListedWhileBossOffAtStart(t *testing.T) {
	r := newRig(t)
	r.cfg.Enabled = "off"
	r.app.dataDir = t.TempDir()
	withState(t, r, &memState{}, &fakeCrashLog{}, time.Time{})
	st := r.app.Status()
	var kinds []string
	for _, s := range st.Sources {
		kinds = append(kinds, s.Kind)
	}
	if strings.Join(kinds, ",") != "disk,crash,turns" {
		t.Fatalf("sources = %v, want disk,crash,turns", kinds)
	}
	by := sourceStates(st)
	for _, k := range []string{"disk", "crash", "turns"} {
		if by[k].State != SourceOff {
			t.Fatalf("%s source = %q, want off", k, by[k].State)
		}
	}
	if by["disk"].Detail != "" || by["crash"].Detail != "" {
		t.Fatalf("disk/crash kept a detail while off: %+v %+v", by["disk"], by["crash"])
	}
	if by["turns"].Detail == "" {
		t.Fatal("the turns row lost its standing detail")
	}
}

// stubDisk gives the disk probe a reading so the disk row shows watching
// with a detail after a step.
func stubDisk(t *testing.T) {
	t.Helper()
	old := diskSpace
	UseDiskProbe(func(string) (uint64, uint64, error) { return 5 << 30, 20 << 30, nil })
	t.Cleanup(func() { diskSpace = old })
}

// Rows that already read once go quiet with the switch: switched off later,
// they say off and carry no reading from before it.
func TestWatchingRowsGoOffWithBoss(t *testing.T) {
	r := newRig(t)
	stubDisk(t)
	r.app.dataDir = t.TempDir()
	withState(t, r, &memState{}, &fakeCrashLog{}, time.Time{})
	r.app.step(context.Background())
	by := sourceStates(r.app.Status())
	if by["disk"].Detail == "" {
		t.Fatal("the step left the disk row without a reading")
	}
	r.cfg.Enabled = "off"
	by = sourceStates(r.app.Status())
	for _, k := range []string{"disk", "crash", "turns"} {
		if by[k].State != SourceOff {
			t.Fatalf("%s source = %q after boss off, want off", k, by[k].State)
		}
	}
	if by["disk"].Detail != "" || by["crash"].Detail != "" {
		t.Fatalf("disk/crash kept a detail while off: %+v %+v", by["disk"], by["crash"])
	}
}

// Switched on before the first step, the disk and crash rows are listed as
// watching with no reading yet; the step fills the disk detail in.
func TestWatchingRowsReturnWhenBossComesBackOn(t *testing.T) {
	r := newRig(t)
	stubDisk(t)
	r.cfg.Enabled = "off"
	r.app.dataDir = t.TempDir()
	withState(t, r, &memState{}, &fakeCrashLog{}, time.Time{})
	r.cfg.Enabled = "on"
	by := sourceStates(r.app.Status())
	for _, k := range []string{"disk", "crash"} {
		if by[k].State != SourceWatching {
			t.Fatalf("%s source = %q before the first step, want watching", k, by[k].State)
		}
		if by[k].Detail != "" {
			t.Fatalf("%s source has a detail before the first step: %q", k, by[k].Detail)
		}
	}
	r.app.step(context.Background())
	by = sourceStates(r.app.Status())
	if by["disk"].Detail == "" {
		t.Fatal("the step did not fill the disk reading")
	}
	if by["crash"].State != SourceWatching {
		t.Fatalf("crash source = %q after the step, want watching", by["crash"].State)
	}
}

// The watch_turns switch still reaches only its own row.
func TestWatchingRowsWithTurnsSwitchOff(t *testing.T) {
	r := newRig(t)
	stubDisk(t)
	r.cfg.WatchTurns = "off"
	r.app.dataDir = t.TempDir()
	withState(t, r, &memState{}, &fakeCrashLog{}, time.Time{})
	r.app.step(context.Background())
	by := sourceStates(r.app.Status())
	if by["disk"].State != SourceWatching || by["crash"].State != SourceWatching {
		t.Fatalf("disk/crash = %q/%q, want watching", by["disk"].State, by["crash"].State)
	}
	if by["turns"].State != SourceOff {
		t.Fatalf("turns source = %q, want off", by["turns"].State)
	}
}

// Without a data directory or a crash log there is nothing to list but the
// turns row.
func TestWatchingRowsWithoutDiskOrCrashLog(t *testing.T) {
	r := newRig(t)
	withState(t, r, &memState{}, nil, time.Time{})
	st := r.app.Status()
	if len(st.Sources) != 1 || st.Sources[0].Kind != "turns" {
		t.Fatalf("sources = %+v, want only turns", st.Sources)
	}
}

// --- watch_disk and watch_crashes -------------------------------------------

// stubDiskFull gives the probe a reading under the urgent line, so a step
// emits the disk.data incident.
func stubDiskFull(t *testing.T) {
	t.Helper()
	old := diskSpace
	UseDiskProbe(func(string) (uint64, uint64, error) { return 512 << 20, 20 << 30, nil })
	t.Cleanup(func() { diskSpace = old })
}

func oomRecord(id string, at time.Time) dservice.HostCrash {
	return dservice.HostCrash{ID: id, Kind: dservice.CrashOOM, Process: "node", PID: 9, At: at}
}

// acceptedEvents counts the event lines the inbox took — the synchronous
// half of a delivered turn, so it is exact where the runner channel is not.
func acceptedEvents(r *rig) int {
	r.inbox.mu.Lock()
	defer r.inbox.mu.Unlock()
	return len(r.inbox.accepted)
}

// nextRun receives the next event turn the runner starts, bounded so a
// missing turn fails instead of hanging.
func nextRun(t *testing.T, r *rig) appjob.SendOptions {
	t.Helper()
	select {
	case opts := <-r.runner.runs:
		return opts
	case <-time.After(2 * time.Second):
		t.Fatal("the event started no turn")
		return appjob.SendOptions{}
	}
}

// With watch_disk off a step does not probe: an almost full disk gives no
// incident, no event, and the row reads off without a detail. On again the
// next step reports it.
func TestWatchDiskOffSkipsTheProbe(t *testing.T) {
	r := newRig(t)
	stubDiskFull(t)
	r.app.dataDir = t.TempDir()
	r.cfg.WatchDisk = "off"
	withState(t, r, &memState{}, &fakeCrashLog{}, time.Time{})
	r.app.step(context.Background())
	if in := incident(r, "disk.data"); in != nil {
		t.Fatalf("disk.data incident = %+v while watch_disk is off", in)
	}
	if n := acceptedEvents(r); n != 0 {
		t.Fatalf("%d event lines were accepted while watch_disk is off", n)
	}
	by := sourceStates(r.app.Status())
	if by["disk"].State != SourceOff || by["disk"].Detail != "" {
		t.Fatalf("disk source = %+v, want off without detail", by["disk"])
	}
	r.cfg.WatchDisk = "on"
	r.app.step(context.Background())
	if in := incident(r, "disk.data"); in == nil {
		t.Fatal("watch_disk on again did not report the full disk")
	}
	opts := nextRun(t, r)
	if ev := opts.AcceptedRecord.Event(); ev.Key != "disk.data" || ev.Severity != enum.EventUrgent {
		t.Fatalf("disk event = %+v", ev)
	}
}

// An open disk.data incident is closed when its switch goes off; the other
// sources' incidents stay, and the saved state agrees.
func TestWatchDiskOffClosesOnlyItsIncidents(t *testing.T) {
	r := newRig(t)
	stubDiskFull(t)
	r.app.dataDir = t.TempDir()
	logs := &fakeCrashLog{}
	st := &memState{}
	withState(t, r, st, logs, time.Time{})
	ctx := context.Background()
	r.app.step(ctx)
	if incident(r, "disk.data") == nil {
		t.Fatal("the full disk left no incident")
	}
	// A routine crash opens a second, unrelated incident.
	*r.now = (*r.now).Add(time.Minute)
	logs.records = append(logs.records, dservice.HostCrash{ID: "c1", Kind: dservice.CrashApp, Process: "gedit", At: *r.now})
	r.app.readCrashes(ctx)
	if incident(r, "crash.app.gedit") == nil {
		t.Fatal("the crash log left no incident")
	}
	r.cfg.WatchDisk = "off"
	stInc := map[string]bool{}
	for _, in := range r.app.Status().Incidents {
		stInc[in.Key] = true
	}
	if stInc["disk.data"] {
		t.Fatal("disk.data stayed open after watch_disk went off")
	}
	if !stInc["crash.app.gedit"] {
		t.Fatal("watch_disk off also closed the crash incident")
	}
	saved := map[string]bool{}
	for _, in := range st.st.Incidents {
		saved[in.Key] = true
	}
	if saved["disk.data"] || !saved["crash.app.gedit"] {
		t.Fatalf("saved incidents = %v; want disk.data closed, crash.app.gedit open", saved)
	}
}

// With watch_crashes off the log is not read at all: an OOM record gives no
// incident and no event. On again, a record from the off period stays
// unread — the cursor moved while it was off — and a new one reports.
func TestWatchCrashesOffSkipsOldRecords(t *testing.T) {
	r := newRig(t)
	logs := &fakeCrashLog{}
	withState(t, r, &memState{}, logs, time.Time{})
	ctx := context.Background()
	t0 := *r.now
	r.cfg.WatchCrashes = "off"
	// After the first-run cursor, so an ungated read would take it.
	logs.records = append(logs.records, oomRecord("old", t0.Add(30*time.Second)))
	r.app.step(ctx)
	if in := incident(r, "crash.oom.node"); in != nil {
		t.Fatalf("crash.oom.node = %+v while watch_crashes is off", in)
	}
	if n := acceptedEvents(r); n != 0 {
		t.Fatalf("%d event lines were accepted while watch_crashes is off", n)
	}
	// The off period keeps moving the read cursor forward.
	*r.now = t0.Add(10 * time.Minute)
	logs.records = append(logs.records, oomRecord("offperiod", t0.Add(9*time.Minute)))
	r.app.Status()
	// On again: the off-period record is before the cursor, the new one after.
	r.cfg.WatchCrashes = "on"
	*r.now = t0.Add(20 * time.Minute)
	logs.records = append(logs.records, oomRecord("new", t0.Add(15*time.Minute)))
	r.app.step(ctx)
	in := incident(r, "crash.oom.node")
	if in == nil {
		t.Fatal("watch_crashes on again did not report the new OOM record")
	}
	// The read resumed at the cursor the off period left, not at the last
	// read before it: only "new" was since-able.
	if asked := logs.asked[len(logs.asked)-1]; !asked.Equal(t0.Add(10 * time.Minute)) {
		t.Fatalf("crash log was read since %v; want the cursor the off period left, %v", asked, t0.Add(10*time.Minute))
	}
	opts := nextRun(t, r)
	if ev := opts.AcceptedRecord.Event(); ev.Key != "crash.oom.node" || ev.Severity != enum.EventUrgent {
		t.Fatalf("crash event = %+v", ev)
	}
}

// The moved cursor is saved: a restart with watch_crashes back on does not
// report a record from before the last step.
func TestWatchCrashesOffCursorSurvivesRestart(t *testing.T) {
	r := newRig(t)
	logs := &fakeCrashLog{}
	st := &memState{}
	withState(t, r, st, logs, time.Time{})
	ctx := context.Background()
	t0 := *r.now
	r.app.step(ctx)
	*r.now = t0.Add(10 * time.Minute)
	r.cfg.WatchCrashes = "off"
	r.app.step(ctx)
	r.app.Close(ctx)
	// A record from the off period's tail: past the cursor an ungated read
	// would leave (one minute behind the step), before the one the switch
	// leaves.
	logs.records = append(logs.records, oomRecord("old", t0.Add(9*time.Minute+30*time.Second)))
	next := newRig(t)
	withState(t, next, st, logs, time.Time{})
	*next.now = t0.Add(20 * time.Minute)
	next.app.step(ctx)
	if in := incident(next, "crash.oom.node"); in != nil {
		t.Fatalf("crash.oom.node = %+v; a record from before the off step was reported after restart", in)
	}
	if n := acceptedEvents(next); n != 0 {
		t.Fatalf("%d event lines were accepted for a stale crash record", n)
	}
}

// crashTimes is forgotten with the switch: two crashes, off, on, one more —
// the count restarted, so it is not a crash loop.
func TestWatchCrashesOffResetsTheCrashLoopCount(t *testing.T) {
	r := newRig(t)
	logs := &fakeCrashLog{}
	withState(t, r, &memState{}, logs, time.Time{})
	ctx := context.Background()
	t0 := *r.now
	app := func(id string, at time.Time) dservice.HostCrash {
		return dservice.HostCrash{ID: id, Kind: dservice.CrashApp, Process: "gedit", At: at}
	}
	// Move the first-run cursor behind the records: the read cursor never
	// goes back, so each record must postdate it.
	r.app.readCrashes(ctx)
	logs.records = append(logs.records, app("c1", t0.Add(30*time.Second)))
	r.app.readCrashes(ctx)
	*r.now = t0.Add(time.Minute)
	logs.records = append(logs.records, app("c2", t0.Add(90*time.Second)))
	r.app.readCrashes(ctx)
	r.cfg.WatchCrashes = "off"
	r.app.Status()
	r.cfg.WatchCrashes = "on"
	*r.now = t0.Add(2 * time.Minute)
	logs.records = append(logs.records, app("c3", t0.Add(2*time.Minute)))
	r.app.readCrashes(ctx)
	in := incident(r, "crash.app.gedit")
	if in == nil || in.Severity != enum.EventRoutine {
		t.Fatalf("crash.app.gedit = %+v; want a routine incident, not a crash loop", in)
	}
	if n := acceptedEvents(r); n != 0 {
		t.Fatalf("%d event lines were accepted; the restarted count still reached the crash loop", n)
	}
}

// A limited crash reading is a stale fact once the switch is off: the
// heartbeat body must not carry it.
func TestWatchCrashesOffDropsTheLimitedReading(t *testing.T) {
	r := newRig(t)
	logs := &fakeCrashLog{limit: "the log was truncated"}
	withState(t, r, &memState{}, logs, time.Time{})
	ctx := context.Background()
	r.app.step(ctx)
	if body := r.app.heartbeatBody(); !strings.Contains(body, "the log was truncated") {
		t.Fatalf("heartbeat does not show the limited reading: %q", body)
	}
	r.cfg.WatchCrashes = "off"
	r.app.Status()
	if body := r.app.heartbeatBody(); strings.Contains(body, "the log was truncated") {
		t.Fatalf("heartbeat still shows the off crash log: %q", body)
	}
}

// NusaBoss off does not read the log either: a record logged meanwhile is
// before the cursor the switch-on sets, so it is never reported; one logged
// after the switch is.
func TestCrashLoggedWhileBossOffIsNotReported(t *testing.T) {
	r := newRig(t)
	logs := &fakeCrashLog{}
	st := &memState{}
	r.cfg.Enabled = "off"
	withState(t, r, st, logs, time.Time{})
	ctx := context.Background()
	t0 := *r.now
	// The OOM lands while NusaBoss is off.
	*r.now = t0.Add(5 * time.Minute)
	logs.records = append(logs.records, oomRecord("whileoff", t0.Add(4*time.Minute)))
	r.cfg.Enabled = "on"
	r.app.step(ctx)
	if in := incident(r, "crash.oom.node"); in != nil {
		t.Fatalf("crash.oom.node = %+v; a crash from NusaBoss's off time was reported", in)
	}
	if n := acceptedEvents(r); n != 0 {
		t.Fatalf("%d event lines were accepted for a crash from NusaBoss's off time", n)
	}
	// A record after the switch is read normally.
	*r.now = t0.Add(10 * time.Minute)
	logs.records = append(logs.records, oomRecord("after", t0.Add(9*time.Minute)))
	r.app.step(ctx)
	if in := incident(r, "crash.oom.node"); in == nil {
		t.Fatal("a crash after the switch was not reported")
	}
	opts := nextRun(t, r)
	if ev := opts.AcceptedRecord.Event(); ev.Key != "crash.oom.node" {
		t.Fatalf("crash event = %+v", ev)
	}
}

// Everything on across a restart still reports what crashed during the
// downtime: the saved cursor is the authority, not the switch.
func TestCrashFromDowntimeIsReportedAfterRestart(t *testing.T) {
	r := newRig(t)
	logs := &fakeCrashLog{}
	st := &memState{}
	withState(t, r, st, logs, time.Time{})
	ctx := context.Background()
	t0 := *r.now
	r.app.step(ctx)
	r.app.Close(ctx)
	// Downtime: no steps run; a crash is logged meanwhile.
	*r.now = t0.Add(30 * time.Minute)
	logs.records = append(logs.records, oomRecord("down", t0.Add(20*time.Minute)))
	next := newRig(t)
	withState(t, next, st, logs, time.Time{})
	*next.now = t0.Add(30 * time.Minute)
	next.app.step(ctx)
	if in := incident(next, "crash.oom.node"); in == nil {
		t.Fatal("a crash from the downtime was not reported after restart")
	}
	opts := nextRun(t, next)
	if ev := opts.AcceptedRecord.Event(); ev.Key != "crash.oom.node" || ev.Severity != enum.EventUrgent {
		t.Fatalf("crash event = %+v", ev)
	}
}
