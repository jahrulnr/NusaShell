package workload

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// fakeBackend scripts the platform mechanism so the lease lifecycle is
// testable without systemd.
type fakeBackend struct {
	probeErr   error
	hostMem    int64
	cgroup     string
	cgroupErr  error
	events     func() (uint64, uint64, error)
	ensureErr  error
	stopped    []string
	sliceStops []string
}

func (f *fakeBackend) Probe() error { return f.probeErr }
func (f *fakeBackend) Argv(unit string, memoryMax int64, argv []string) []string {
	return append([]string{"fake-scope", unit, strconv.FormatInt(memoryMax, 10), "--"}, argv...)
}
func (f *fakeBackend) EnsureSlice(unit string) error { return f.ensureErr }
func (f *fakeBackend) SliceCgroup(unit string) (string, error) {
	return f.cgroup, f.cgroupErr
}
func (f *fakeBackend) Events(cgroup string) (uint64, uint64, error) {
	if f.events == nil {
		return 0, 0, nil
	}
	return f.events()
}
func (f *fakeBackend) Stop(unit string) { f.stopped = append(f.stopped, unit) }
func (f *fakeBackend) StopSlice(unit string) error {
	f.sliceStops = append(f.sliceStops, unit)
	return nil
}
func (f *fakeBackend) HostMemory() int64  { return f.hostMem }
func (f *fakeBackend) RuntimeDir() string { return "/run/user/1000" }

// newTestSupervisor builds a supervisor directly — bypassing New's probe
// — with the given mode.
func newTestSupervisor(t *testing.T, b scopeBackend, perJob int64, maxWorkloads int, mode dservice.WorkloadMode) *Supervisor {
	t.Helper()
	return &Supervisor{
		log:        testLogger(),
		backend:    b,
		limits:     dservice.WorkloadLimits{PerJob: perJob, MaxWorkloads: maxWorkloads},
		budget:     dservice.NewWorkloadBudget(maxWorkloads),
		mode:       mode,
		runtimeDir: "/run/user/1000",
		leases:     map[*Lease]struct{}{},
	}
}

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestNewAutoPerJobFollowsHostMemory(t *testing.T) {
	b := &fakeBackend{hostMem: 10 << 30}
	s := newSupervisor(b, 0, 4, testLogger())
	if s == nil || s.Mode() != dservice.WorkloadHard {
		t.Fatalf("supervisor mode = %v, want hard", s.Mode())
	}
	want := int64(float64(10<<30) * autoPerJobFraction)
	if s.limits.PerJob != want || s.limits.MaxWorkloads != 4 {
		t.Fatalf("limits = %+v, want per-job %d and 4 workloads", s.limits, want)
	}
	// The derived cap is what the kernel gets as the scope's memory.max.
	l, err := s.Lease()
	if err != nil {
		t.Fatal(err)
	}
	defer l.Finish()
	cmd := exec.Command("sh", "-c", "true")
	l.applyScope(cmd, b)
	if len(cmd.Args) < 3 || cmd.Args[2] != strconv.FormatInt(want, 10) {
		t.Fatalf("scope argv = %v, want memory cap %d", cmd.Args, want)
	}
}

func TestNewExplicitPerJobIsKept(t *testing.T) {
	b := &fakeBackend{hostMem: 10 << 30}
	s := newSupervisor(b, 3<<30, 4, testLogger())
	if s.limits.PerJob != 3<<30 {
		t.Fatalf("per-job = %d, want the configured 3GiB", s.limits.PerJob)
	}
}

func TestNewAutoPerJobFallsBackWhenHostMemoryUnknown(t *testing.T) {
	b := &fakeBackend{}
	s := newSupervisor(b, 0, 4, testLogger())
	if s.limits.PerJob != fallbackPerJobBytes {
		t.Fatalf("per-job = %d, want fallback %d", s.limits.PerJob, fallbackPerJobBytes)
	}
}

func TestNewNilBackendHasNoSupervisor(t *testing.T) {
	if s := newSupervisor(nil, 0, 4, testLogger()); s != nil {
		t.Fatal("a platform without a boundary must return a nil supervisor")
	}
}

func TestLeaseNilSupervisorIsNoOp(t *testing.T) {
	var s *Supervisor
	l, err := s.Lease()
	if err != nil || l != nil {
		t.Fatalf("nil supervisor lease = %v, %v", l, err)
	}
	var lease *Lease
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := lease.Start(cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if lease.Finish() || lease.OOMKilled() {
		t.Fatal("nil lease reported an OOM kill")
	}
}

func TestLeaseRefusedWhenUnavailable(t *testing.T) {
	b := &fakeBackend{probeErr: errors.New("no user bus")}
	s := newTestSupervisor(t, b, 100, 10, dservice.WorkloadUnavailable)
	s.probeErr = b.probeErr
	_, err := s.Lease()
	if !errors.Is(err, dservice.ErrWorkloadUnavailable) {
		t.Fatalf("lease = %v, want ErrWorkloadUnavailable", err)
	}
	if got := err.Error(); !strings.Contains(got, "no user bus") {
		t.Fatalf("refusal must name the cause, got %q", got)
	}
}

func TestLeaseBudgetExhaustedAndReleased(t *testing.T) {
	b := &fakeBackend{}
	s := newTestSupervisor(t, b, 100, 2, dservice.WorkloadHard)
	l1, err := s.Lease()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lease(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lease(); !errors.Is(err, dservice.ErrWorkloadBudgetExhausted) {
		t.Fatalf("third lease = %v, want ErrWorkloadBudgetExhausted", err)
	}
	if !l1.Finish() {
		// Finish returns the OOM flag, not admission — false is correct.
	}
	if _, err := s.Lease(); err != nil {
		t.Fatalf("lease after release: %v", err)
	}
}

func TestLeaseApplyWrapsArgvAndEnv(t *testing.T) {
	b := &fakeBackend{}
	s := newTestSupervisor(t, b, 1<<20, 10, dservice.WorkloadHard)
	l, err := s.Lease()
	if err != nil {
		t.Fatal(err)
	}
	defer l.Finish()
	cmd := exec.Command("sh", "-c", "echo hi")
	cmd.Env = []string{"PATH=/usr/bin"}
	l.applyScope(cmd, b)
	if len(cmd.Args) < 4 || cmd.Args[0] != "fake-scope" {
		t.Fatalf("argv not wrapped: %v", cmd.Args)
	}
	if cmd.Args[len(cmd.Args)-4] != "--" {
		t.Fatalf("wrapped argv missing -- separator: %v", cmd.Args)
	}
	found := false
	for _, kv := range cmd.Env {
		if kv == "XDG_RUNTIME_DIR=/run/user/1000" {
			found = true
		}
	}
	if !found {
		t.Fatalf("XDG_RUNTIME_DIR not injected: %v", cmd.Env)
	}
}

func TestLeaseOOMKilledConfirmedByEvents(t *testing.T) {
	b := &fakeBackend{
		cgroup: "/user.slice/x.scope",
		events: func() (uint64, uint64, error) { return 1, 0, nil },
	}
	s := newTestSupervisor(t, b, 100, 10, dservice.WorkloadHard)
	l, err := s.Lease()
	if err != nil {
		t.Fatal(err)
	}
	l.startScopeWatch(b)
	deadline := time.Now().Add(2 * time.Second)
	for !l.OOMKilled() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !l.Finish() {
		t.Fatal("Finish must report the confirmed memory-limit kill")
	}
}

func TestLeaseNormalExitNotOOM(t *testing.T) {
	b := &fakeBackend{
		cgroup: "/user.slice/x.scope",
		events: func() (uint64, uint64, error) { return 0, 0, nil },
	}
	s := newTestSupervisor(t, b, 100, 10, dservice.WorkloadHard)
	l, err := s.Lease()
	if err != nil {
		t.Fatal(err)
	}
	l.startScopeWatch(b)
	time.Sleep(120 * time.Millisecond) // let the poller read at least once
	if l.Finish() {
		t.Fatal("clean run must not report a memory-limit kill")
	}
}

func TestLeaseEventsFailureIsNotOOM(t *testing.T) {
	// The cgroup vanishing before any read means "unknown" — never a kill.
	b := &fakeBackend{cgroupErr: errors.New("unit gone")}
	s := newTestSupervisor(t, b, 100, 10, dservice.WorkloadHard)
	l, err := s.Lease()
	if err != nil {
		t.Fatal(err)
	}
	l.startScopeWatch(b)
	time.Sleep(120 * time.Millisecond)
	if l.Finish() {
		t.Fatal("unreadable events must not report a memory-limit kill")
	}
}

func TestCloseStopsLiveScopesAndRefusesNewLeases(t *testing.T) {
	b := &fakeBackend{cgroup: "/user.slice/x.slice"}
	s := newTestSupervisor(t, b, 100, 10, dservice.WorkloadHard)
	l, err := s.Lease()
	if err != nil {
		t.Fatal(err)
	}
	l.sliceReady = true // the slice exists once Start ensured it
	l.startScopeWatch(b)
	s.Close()
	if len(b.stopped) != 1 {
		t.Fatalf("Close stopped %d scopes, want 1", len(b.stopped))
	}
	if len(b.sliceStops) != 1 {
		t.Fatalf("Close stopped %d slices, want 1", len(b.sliceStops))
	}
	if _, err := s.Lease(); !errors.Is(err, dservice.ErrWorkloadUnavailable) {
		t.Fatalf("lease after Close = %v, want ErrWorkloadUnavailable", err)
	}
}

func TestLeaseFinishStopsSlice(t *testing.T) {
	b := &fakeBackend{cgroup: "/user.slice/x.slice"}
	s := newTestSupervisor(t, b, 100, 10, dservice.WorkloadHard)
	l, err := s.Lease()
	if err != nil {
		t.Fatal(err)
	}
	l.sliceReady = true
	l.startScopeWatch(b)
	time.Sleep(120 * time.Millisecond) // let the poller read at least once
	if l.Finish() {
		t.Fatal("clean run must not report a memory-limit kill")
	}
	if len(b.sliceStops) != 1 || b.sliceStops[0] != l.unit {
		t.Fatalf("Finish slice stops = %v, want the lease's slice stopped once", b.sliceStops)
	}
	if len(b.stopped) != 0 {
		t.Fatalf("Finish stopped scopes %v — the scope dies with its process", b.stopped)
	}
}

func TestLeaseStartFailsWhenSliceUnavailable(t *testing.T) {
	b := &fakeBackend{ensureErr: errors.New("no user bus")}
	s := newTestSupervisor(t, b, 100, 10, dservice.WorkloadHard)
	l, err := s.Lease()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", "true")
	if err := l.Start(cmd); err == nil || !strings.Contains(err.Error(), "no user bus") {
		t.Fatalf("start = %v, want the slice failure", err)
	}
	l.Finish()
	if len(b.sliceStops) != 0 {
		t.Fatalf("Finish stopped %d slices for a slice that never started", len(b.sliceStops))
	}
}
