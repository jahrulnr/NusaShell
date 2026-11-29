package appboss

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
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
	finishWith(t, r, enum.EventRoutine, "report")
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
