package workload

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// fakeBackend scripts the platform mechanism so the lease lifecycle is
// testable without systemd.
type fakeBackend struct {
	probeErr     error
	probeMax     int64
	hostMem      int64
	cgroup       string
	cgroupErr    error
	events       func() (uint64, uint64, error)
	ensureErr    error
	allowSwapErr error
	releaseErr   error
	releases     int
	sliceStops   []string
	allowSwaps   []string
	calls        []string
	argvOOM      []dservice.WorkloadOOM
}

func (f *fakeBackend) Probe(memoryMax int64) error {
	f.probeMax = memoryMax
	return f.probeErr
}
func (f *fakeBackend) Argv(unit string, oom dservice.WorkloadOOM, argv []string) []string {
	f.argvOOM = append(f.argvOOM, oom)
	return append([]string{"fake-scope", unit, "--"}, argv...)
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
func (f *fakeBackend) AllowSwap(unit string) error {
	f.calls = append(f.calls, "allowSwap")
	f.allowSwaps = append(f.allowSwaps, unit)
	return f.allowSwapErr
}
func (f *fakeBackend) PreferOOMKill(pid int) error { return nil }
func (f *fakeBackend) Release() error {
	f.calls = append(f.calls, "release")
	f.releases++
	return f.releaseErr
}
func (f *fakeBackend) StopSlice(unit string) error {
	f.calls = append(f.calls, "stopSlice")
	f.sliceStops = append(f.sliceStops, unit)
	return nil
}
func (f *fakeBackend) HostMemory() int64  { return f.hostMem }
func (f *fakeBackend) RuntimeDir() string { return "/run/user/1000" }

// newTestSupervisor builds a supervisor directly — bypassing New's probe
// — with the given mode.
func newTestSupervisor(t *testing.T, b scopeBackend, memoryMax int64, mode dservice.WorkloadMode) *Supervisor {
	t.Helper()
	return &Supervisor{
		log:        testLogger(),
		backend:    b,
		memoryMax:  memoryMax,
		mode:       mode,
		runtimeDir: "/run/user/1000",
		leases:     map[*Lease]struct{}{},
	}
}

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestNewAutomaticMemoryFollowsHostMemory(t *testing.T) {
	b := &fakeBackend{hostMem: 10 << 30}
	s := newSupervisor(b, 0, testLogger())
	if s == nil || s.Mode() != dservice.WorkloadHard {
		t.Fatalf("supervisor mode = %v, want hard", s.Mode())
	}
	want := int64(float64(10<<30) * autoMemoryFraction)
	if s.memoryMax != want {
		t.Fatalf("memoryMax = %d, want 80%% of host memory %d", s.memoryMax, want)
	}
	if b.probeMax != want {
		t.Fatalf("Probe received %d, want the resolved cap %d", b.probeMax, want)
	}
}

func TestNewExplicitMemoryIsKept(t *testing.T) {
	b := &fakeBackend{hostMem: 10 << 30}
	s := newSupervisor(b, 3<<30, testLogger())
	if s.memoryMax != 3<<30 || b.probeMax != 3<<30 {
		t.Fatalf("memoryMax = %d (probe %d), want the configured 3GiB kept", s.memoryMax, b.probeMax)
	}
}

func TestNewAutomaticMemoryFallsBackWhenHostMemoryUnknown(t *testing.T) {
	b := &fakeBackend{}
	s := newSupervisor(b, 0, testLogger())
	if s.memoryMax != fallbackMemoryBytes || b.probeMax != fallbackMemoryBytes {
		t.Fatalf("memoryMax = %d (probe %d), want fallback %d", s.memoryMax, b.probeMax, fallbackMemoryBytes)
	}
}

func TestNewNilBackendHasNoSupervisor(t *testing.T) {
	if s := newSupervisor(nil, 0, testLogger()); s != nil {
		t.Fatal("a platform without a boundary must return a nil supervisor")
	}
}

func TestLeaseNilSupervisorIsNoOp(t *testing.T) {
	var s *Supervisor
	l, err := s.Lease(dservice.WorkloadEndsWhole)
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
	if lease.Finish(nil) {
		t.Fatal("nil lease reported an OOM kill")
	}
}

func TestLeaseStartWith(t *testing.T) {
	// A nil lease runs start itself and returns its error.
	var lease *Lease
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	calls := 0
	startErr := errors.New("start failed")
	if err := lease.StartWith(cmd, func() error { calls++; return startErr }); !errors.Is(err, startErr) {
		t.Fatalf("nil lease StartWith err = %v, want %v", err, startErr)
	}
	if calls != 1 {
		t.Fatalf("start called %d times, want 1", calls)
	}
	// Lease.Start on a nil lease still starts the command.
	cmd = exec.Command(os.Args[0], "-test.run=^$")
	if err := lease.Start(cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestLeaseRefusedWhenUnavailable(t *testing.T) {
	b := &fakeBackend{probeErr: errors.New("no user bus")}
	s := newSupervisor(b, 100, testLogger())
	if s.Mode() != dservice.WorkloadUnavailable {
		t.Fatalf("mode = %v, want unavailable", s.Mode())
	}
	_, err := s.Lease(dservice.WorkloadEndsWhole)
	if !errors.Is(err, dservice.ErrWorkloadUnavailable) {
		t.Fatalf("lease = %v, want ErrWorkloadUnavailable", err)
	}
	if got := err.Error(); !strings.Contains(got, "no user bus") {
		t.Fatalf("refusal must name the cause, got %q", got)
	}
}

func TestLeaseRefusedAfterClose(t *testing.T) {
	b := &fakeBackend{}
	s := newTestSupervisor(t, b, 100, dservice.WorkloadHard)
	s.Close()
	if _, err := s.Lease(dservice.WorkloadEndsWhole); !errors.Is(err, dservice.ErrWorkloadUnavailable) {
		t.Fatalf("lease after Close = %v, want ErrWorkloadUnavailable", err)
	}
}

func TestFiftyLeasesLiveAtOnce(t *testing.T) {
	b := &fakeBackend{}
	s := newTestSupervisor(t, b, 100, dservice.WorkloadHard)
	leases := make([]*Lease, 0, 50)
	for i := 0; i < 50; i++ {
		l, err := s.Lease(dservice.WorkloadEndsWhole)
		if err != nil {
			t.Fatalf("lease %d: %v", i, err)
		}
		leases = append(leases, l)
	}
	for _, l := range leases {
		l.Finish(nil)
	}
}

func TestLeaseApplyWrapsArgvAndEnv(t *testing.T) {
	b := &fakeBackend{}
	s := newTestSupervisor(t, b, 1<<20, dservice.WorkloadHard)
	l, err := s.Lease(dservice.WorkloadSurvives)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Finish(nil)
	cmd := exec.Command("sh", "-c", "echo hi")
	cmd.Env = []string{"PATH=/usr/bin"}
	l.applyScope(cmd, b)
	if len(cmd.Args) < 4 || cmd.Args[0] != "fake-scope" {
		t.Fatalf("argv not wrapped: %v", cmd.Args)
	}
	if cmd.Args[len(cmd.Args)-4] != "--" {
		t.Fatalf("wrapped argv missing -- separator: %v", cmd.Args)
	}
	if len(b.argvOOM) != 1 || b.argvOOM[0] != dservice.WorkloadSurvives {
		t.Fatalf("Argv policies = %v, want the lease's survives policy", b.argvOOM)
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

func TestEndsWholeKillConfirmedByEvents(t *testing.T) {
	for _, tc := range []struct {
		name         string
		oomKill      uint64
		oomGroupKill uint64
		want         bool
	}{
		{"oom_kill", 1, 0, true},
		{"oom_group_kill", 0, 1, true},
		{"no kill", 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &fakeBackend{
				cgroup: "/user.slice/x.slice",
				events: func() (uint64, uint64, error) { return tc.oomKill, tc.oomGroupKill, nil },
			}
			s := newTestSupervisor(t, b, 100, dservice.WorkloadHard)
			l, err := s.Lease(dservice.WorkloadEndsWhole)
			if err != nil {
				t.Fatal(err)
			}
			l.sliceReady = true
			if got := l.Finish(nil); got != tc.want {
				t.Fatalf("Finish = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEndsWholeUnreadableEventsIsNotKill(t *testing.T) {
	b := &fakeBackend{
		cgroup: "/user.slice/x.slice",
		events: func() (uint64, uint64, error) { return 0, 0, errors.New("read failed") },
	}
	s := newTestSupervisor(t, b, 100, dservice.WorkloadHard)
	l, err := s.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatal(err)
	}
	l.sliceReady = true
	if l.Finish(nil) {
		t.Fatal("unreadable events must not report a kill")
	}
}

func TestFinishAllowSwapBeforeStopSlice(t *testing.T) {
	b := &fakeBackend{
		cgroup: "/user.slice/x.slice",
		events: func() (uint64, uint64, error) { return 0, 0, nil },
	}
	s := newTestSupervisor(t, b, 100, dservice.WorkloadHard)
	l, err := s.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatal(err)
	}
	l.sliceReady = true
	l.Finish(nil)
	if want := []string{"allowSwap", "stopSlice"}; !slices.Equal(b.calls, want) {
		t.Fatalf("backend calls = %v, want %v", b.calls, want)
	}
	if len(b.allowSwaps) != 1 || b.allowSwaps[0] != l.unit {
		t.Fatalf("AllowSwap units = %v, want the lease's unit %q", b.allowSwaps, l.unit)
	}
}

func TestCloseReleasesInstanceSliceOnce(t *testing.T) {
	b := &fakeBackend{cgroup: "/user.slice/x.slice"}
	s := newTestSupervisor(t, b, 100, dservice.WorkloadHard)
	l, err := s.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatal(err)
	}
	l.sliceReady = true // the slice exists once Start ensured it
	s.Close()
	s.Close()
	if b.releases != 1 {
		t.Fatalf("Close released the instance slice %d times, want 1", b.releases)
	}
	if l.Finish(nil) {
		t.Fatal("a lease finished after Close must not report an out-of-memory kill")
	}
	if len(b.sliceStops) != 0 || len(b.allowSwaps) != 0 {
		t.Fatalf("finish after Close touched the gone slice: stops=%v swaps=%v",
			b.sliceStops, b.allowSwaps)
	}
	if _, err := s.Lease(dservice.WorkloadEndsWhole); !errors.Is(err, dservice.ErrWorkloadUnavailable) {
		t.Fatalf("lease after Close = %v, want ErrWorkloadUnavailable", err)
	}
}

func TestLeaseFinishStopsSlice(t *testing.T) {
	b := &fakeBackend{cgroup: "/user.slice/x.slice"}
	s := newTestSupervisor(t, b, 100, dservice.WorkloadHard)
	l, err := s.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatal(err)
	}
	l.sliceReady = true
	if l.Finish(nil) {
		t.Fatal("clean run must not report an out-of-memory kill")
	}
	if len(b.sliceStops) != 1 || b.sliceStops[0] != l.unit {
		t.Fatalf("Finish slice stops = %v, want the lease's slice stopped once", b.sliceStops)
	}
}

func TestLeaseStartFailsWhenSliceUnavailable(t *testing.T) {
	b := &fakeBackend{ensureErr: errors.New("no user bus")}
	s := newTestSupervisor(t, b, 100, dservice.WorkloadHard)
	l, err := s.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", "true")
	if err := l.Start(cmd); err == nil || !strings.Contains(err.Error(), "no user bus") {
		t.Fatalf("start = %v, want the slice failure", err)
	}
	l.Finish(nil)
	if len(b.sliceStops) != 0 {
		t.Fatalf("Finish stopped %d slices for a slice that never started", len(b.sliceStops))
	}
}
