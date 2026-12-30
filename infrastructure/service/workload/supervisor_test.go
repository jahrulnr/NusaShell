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
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// fakeBackend scripts the platform mechanism so the lease lifecycle is
// testable without systemd.
type fakeBackend struct {
	probeErr     error
	probes       int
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
	ensureOOM    []dservice.WorkloadOOM
}

func (f *fakeBackend) Probe(memoryMax int64) error {
	f.probeMax = memoryMax
	f.probes++
	return f.probeErr
}
func (f *fakeBackend) Argv(unit string, oom dservice.WorkloadOOM, argv []string) []string {
	f.argvOOM = append(f.argvOOM, oom)
	return append([]string{"fake-scope", unit, "--"}, argv...)
}
func (f *fakeBackend) EnsureSlice(unit string, oom dservice.WorkloadOOM) error {
	f.ensureOOM = append(f.ensureOOM, oom)
	return f.ensureErr
}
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
		log:       testLogger(),
		backend:   b,
		memoryMax: memoryMax,
		mode:      mode,
		leases:    map[*Lease]struct{}{},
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

// A workload launched into a systemd scope loses the session bus address
// that names that same bus — Chrome would otherwise move itself into a
// scope of its own — while every other entry, including an address for a
// different bus, passes through and XDG_RUNTIME_DIR is set.
func TestUserBusEnvDropsOnlyTheOwnBusAddress(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
		want []string
	}{
		{
			"own bus address",
			[]string{"PATH=/usr/bin", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus", "HOME=/home/u"},
			[]string{"PATH=/usr/bin", "HOME=/home/u", "XDG_RUNTIME_DIR=/run/user/1000"},
		},
		{
			"own bus address with guid",
			[]string{"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus,guid=abc"},
			[]string{"XDG_RUNTIME_DIR=/run/user/1000"},
		},
		{
			"another bus address is kept",
			[]string{"DBUS_SESSION_BUS_ADDRESS=unix:path=/tmp/other-bus"},
			[]string{"DBUS_SESSION_BUS_ADDRESS=unix:path=/tmp/other-bus", "XDG_RUNTIME_DIR=/run/user/1000"},
		},
		{
			"a path sharing only the prefix is kept",
			[]string{"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus2"},
			[]string{"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus2", "XDG_RUNTIME_DIR=/run/user/1000"},
		},
		{
			"existing runtime dir is replaced",
			[]string{"XDG_RUNTIME_DIR=/old", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus"},
			[]string{"XDG_RUNTIME_DIR=/run/user/1000"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := userBusEnv(tc.env, "/run/user/1000"); !slices.Equal(got, tc.want) {
				t.Fatalf("userBusEnv = %v, want %v", got, tc.want)
			}
		})
	}
}

// dir "" is the own-cgroup boundary: the environment passes through
// untouched, own-bus address included.
func TestUserBusEnvEmptyDirReturnsEnvUnchanged(t *testing.T) {
	env := []string{"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus", "PATH=/usr/bin"}
	if got := userBusEnv(env, ""); !slices.Equal(got, env) {
		t.Fatalf("userBusEnv(_, \"\") = %v, want the env unchanged %v", got, env)
	}
}

// The returned environment is a new slice: dropping the bus address and
// setting XDG_RUNTIME_DIR must not rewrite the caller's array.
func TestUserBusEnvDoesNotMutateItsInput(t *testing.T) {
	env := []string{"XDG_RUNTIME_DIR=/old", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus", "KEEP=1"}
	snapshot := slices.Clone(env)
	if got := userBusEnv(env, "/run/user/1000"); !slices.Equal(got,
		[]string{"XDG_RUNTIME_DIR=/run/user/1000", "KEEP=1"}) {
		t.Fatalf("userBusEnv = %v", got)
	}
	if !slices.Equal(env, snapshot) {
		t.Fatalf("input mutated to %v, want %v", env, snapshot)
	}
}

// applyScope is the launch path's contract: the own-bus address is gone
// from the command's environment while an address for another bus stays.
func TestLeaseApplyScopeDropsOwnBusAddress(t *testing.T) {
	b := &fakeBackend{}
	s := newTestSupervisor(t, b, 1<<20, dservice.WorkloadHard)
	l, err := s.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Finish(nil)
	cmd := exec.Command("sh", "-c", "echo hi")
	cmd.Env = []string{
		"PATH=/usr/bin",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/tmp/other-bus",
	}
	l.applyScope(cmd, b)
	if !slices.Contains(cmd.Env, "DBUS_SESSION_BUS_ADDRESS=unix:path=/tmp/other-bus") {
		t.Fatalf("other-bus address dropped: %v", cmd.Env)
	}
	for _, kv := range cmd.Env {
		if strings.HasPrefix(kv, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus") {
			t.Fatalf("own-bus address survived applyScope: %v", cmd.Env)
		}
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

// An unavailable supervisor names the host's diagnosis — Blocked() for the
// API and the UI, and the block error's text for a model relaying it — and
// a host fixed while the server runs recovers on the next ask, without a
// restart.
func TestUnavailableSupervisorCarriesTheBlockAndRecoversOnRecheck(t *testing.T) {
	old := recheckInterval
	recheckInterval = time.Millisecond
	t.Cleanup(func() { recheckInterval = old })

	block := dservice.WorkloadBlock{
		Code:     dservice.WorkloadBlockCPUNotDelegated,
		Message:  "systemd does not let nsaudit's services limit CPU use, so NusaShell will not start local commands.",
		Commands: []string{"sudo systemctl restart user@1000.service"},
		Note:     "The last command restarts user@1000.service.",
	}
	b := &fakeBackend{probeErr: &dservice.WorkloadBlockError{Block: block}}
	var logs strings.Builder
	s := newSupervisor(b, 64<<20, slog.New(slog.NewTextHandler(&logs, nil)))
	if line := logs.String(); !strings.Contains(line, "code=cpu_not_delegated") {
		t.Fatalf("startup log = %q, want the block code named", line)
	}
	if s.Mode() != dservice.WorkloadUnavailable {
		t.Fatalf("mode = %v, want unavailable", s.Mode())
	}
	got := s.Blocked()
	if got == nil || got.Code != dservice.WorkloadBlockCPUNotDelegated || len(got.Commands) != 1 {
		t.Fatalf("Blocked = %+v, want the host's diagnosis", got)
	}
	if got == s.block {
		t.Fatal("Blocked must answer a copy, not the supervisor's own block")
	}
	_, err := s.Lease(dservice.WorkloadEndsWhole)
	if !errors.Is(err, dservice.ErrWorkloadUnavailable) {
		t.Fatalf("lease = %v, want ErrWorkloadUnavailable", err)
	}
	if err.Error() != block.Message+" An administrator can fix this; the Terminal tab shows the commands." {
		t.Fatalf("error text = %q, want the relayable sentence", err.Error())
	}
	if dservice.BlockedBy(err) == nil || dservice.BlockedBy(err).Code != dservice.WorkloadBlockCPUNotDelegated {
		t.Fatalf("BlockedBy = %+v", dservice.BlockedBy(err))
	}

	// A burst of asks within the interval pays one probe, not one each.
	before := b.probes
	for range 5 {
		if _, err := s.Lease(dservice.WorkloadEndsWhole); !errors.Is(err, dservice.ErrWorkloadUnavailable) {
			t.Fatalf("lease while blocked = %v", err)
		}
	}
	if b.probes-before > 1 {
		t.Fatalf("probes in a burst = %d, want at most one", b.probes-before)
	}

	// The administrator applies the fix: the next ask probes again and the
	// boundary comes up.
	b.probeErr = nil
	time.Sleep(3 * time.Millisecond)
	l, err := s.Lease(dservice.WorkloadEndsWhole)
	if err != nil || l == nil {
		t.Fatalf("lease after the fix = %v, %v", l, err)
	}
	l.Finish(nil)
	if s.Mode() != dservice.WorkloadHard || s.Blocked() != nil {
		t.Fatalf("mode = %v block = %+v, want hard and no block", s.Mode(), s.Blocked())
	}
	// A hard supervisor is not probed again by Recheck.
	probes := b.probes
	s.Recheck()
	if b.probes != probes {
		t.Fatalf("Recheck probed a hard host: %d probes became %d", probes, b.probes)
	}
}

// A blocked host is probed again on every list read and every launch: the
// same diagnosis is logged once — an open Terminal pane must not fill the
// log — a changed diagnosis is logged, and a recovery is announced.
func TestUnavailableSupervisorLogsOnlyNewDiagnosesAndRecovery(t *testing.T) {
	old := recheckInterval
	recheckInterval = time.Millisecond
	t.Cleanup(func() { recheckInterval = old })

	cpu := dservice.WorkloadBlock{Code: dservice.WorkloadBlockCPUNotDelegated, Message: "cpu not delegated"}
	mem := dservice.WorkloadBlock{Code: dservice.WorkloadBlockMemoryNotDelegated, Message: "memory not delegated"}
	b := &fakeBackend{probeErr: &dservice.WorkloadBlockError{Block: cpu}}
	var logs strings.Builder
	s := newSupervisor(b, 64<<20, slog.New(slog.NewTextHandler(&logs, nil)))
	count := func(sub string) int { return strings.Count(logs.String(), sub) }
	if n := count("workload isolation unavailable"); n != 1 {
		t.Fatalf("startup warnings = %d, want 1: %s", n, logs.String())
	}
	for range 3 {
		time.Sleep(2 * time.Millisecond)
		_, _ = s.Lease(dservice.WorkloadEndsWhole)
		s.Recheck()
	}
	if n := count("workload isolation unavailable"); n != 1 {
		t.Fatalf("recheck warnings = %d, want still 1 for the same diagnosis", n)
	}
	b.probeErr = &dservice.WorkloadBlockError{Block: mem}
	time.Sleep(2 * time.Millisecond)
	s.Recheck()
	if n := count("workload isolation unavailable"); n != 2 {
		t.Fatalf("changed-diagnosis warnings = %d, want 2", n)
	}
	if !strings.Contains(logs.String(), "code=memory_not_delegated") {
		t.Fatalf("log = %s, want the new code named", logs.String())
	}
	b.probeErr = nil
	time.Sleep(2 * time.Millisecond)
	s.Recheck()
	if n := count("workload isolation recovered"); n != 1 {
		t.Fatalf("recovery lines = %d, want 1: %s", n, logs.String())
	}
	if s.Blocked() != nil || s.Mode() != dservice.WorkloadHard {
		t.Fatalf("after recovery: mode %v block %+v", s.Mode(), s.Blocked())
	}
}

// A probe error that names no block becomes the "other" code with the
// failure as its sentence.
func TestUnavailableSupervisorWrapsAnUnnamedFailureAsOther(t *testing.T) {
	b := &fakeBackend{probeErr: errors.New("no user bus")}
	s := newSupervisor(b, 64<<20, testLogger())
	got := s.Blocked()
	if got == nil || got.Code != dservice.WorkloadBlockOther {
		t.Fatalf("Blocked = %+v, want other", got)
	}
	if !strings.Contains(got.Message, "no user bus") || len(got.Commands) != 0 {
		t.Fatalf("block = %+v", got)
	}
	_, err := s.Lease(dservice.WorkloadEndsWhole)
	if dservice.BlockedBy(err) == nil || err.Error() != got.Message {
		t.Fatalf("error = %v, want the block's sentence alone (no commands)", err)
	}
}

// A nil supervisor has no diagnosis: callers pass it through unchanged.
func TestNilSupervisorBlockedIsNil(t *testing.T) {
	var s *Supervisor
	if s.Blocked() != nil {
		t.Fatal("nil supervisor must read as unblocked")
	}
	s.Recheck()
	l, err := s.Lease(dservice.WorkloadEndsWhole)
	if l != nil || err != nil {
		t.Fatalf("nil supervisor lease = %v, %v", l, err)
	}
}
