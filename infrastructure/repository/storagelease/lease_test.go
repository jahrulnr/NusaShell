package storagelease

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testOptions(role Role) Options {
	return Options{Role: role, Command: "nusashell-test", Version: "test-version"}
}

func certifiedTempDir(t *testing.T) string {
	t.Helper()
	if forced := os.Getenv("NUSASHELL_LEASE_TEST_DIR"); forced != "" {
		dir, err := os.MkdirTemp(forced, "storagelease-test-")
		if err != nil {
			t.Fatalf("NUSASHELL_LEASE_TEST_DIR %q: cannot create temp dir: %v", forced, err)
		}
		fs, err := filesystemType(dir)
		if err != nil {
			_ = os.RemoveAll(dir)
			t.Fatalf("NUSASHELL_LEASE_TEST_DIR %q: cannot identify filesystem: %v", forced, err)
		}
		t.Logf("lease test dir %s on filesystem %q (forced by NUSASHELL_LEASE_TEST_DIR)", dir, fs)
		if !certifiedFilesystem(fs) {
			_ = os.RemoveAll(dir)
			t.Fatalf("NUSASHELL_LEASE_TEST_DIR %q is on filesystem %q, which is not certified — the override must point at the storage under test", forced, fs)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		return dir
	}
	candidates := []string{os.TempDir(), "/var/tmp"}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, home)
	}
	for _, base := range candidates {
		dir, err := os.MkdirTemp(base, "storagelease-test-")
		if err != nil {
			continue
		}
		fs, err := filesystemType(dir)
		if err == nil && certifiedFilesystem(fs) {
			t.Logf("lease test dir %s on filesystem %q", dir, fs)
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			return dir
		}
		_ = os.RemoveAll(dir)
	}
	t.Skip("no certified local filesystem is available for the storage-lease test")
	return ""
}

func holderFiles(t *testing.T, storage string) []string {
	t.Helper()
	parent, leaf := filepath.Dir(storage), filepath.Base(storage)
	entries, err := os.ReadDir(filepath.Join(parent, "."+leaf+".nusashell.lock.holders"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			out = append(out, entry.Name())
		}
	}
	return out
}

func sidecarPath(storage string) string {
	parent, leaf := filepath.Dir(storage), filepath.Base(storage)
	return filepath.Join(parent, "."+leaf+".nusashell.lock")
}

func serverSidecarPath(storage string) string {
	parent, leaf := filepath.Dir(storage), filepath.Base(storage)
	return filepath.Join(parent, "."+leaf+".nusashell.server.lock")
}

func TestSharedLeaseLifecycle(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "missing parent", "data with spaces")
	lease, err := Acquire(storage, Shared, testOptions(RoleStorageCLI))
	if err != nil {
		t.Fatalf("Acquire shared: %v", err)
	}
	if lease.Path() != storage {
		t.Fatalf("canonical path = %q, want %q", lease.Path(), storage)
	}
	if _, err := os.Stat(storage); !os.IsNotExist(err) {
		t.Fatalf("lease created the storage root: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(storage)); err != nil {
		t.Fatalf("coordination parent missing: %v", err)
	}
	if fi, err := os.Lstat(sidecarPath(storage)); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("sidecar missing or not regular: fi=%v err=%v", fi, err)
	}
	holders := holderFiles(t, storage)
	if len(holders) != 1 {
		t.Fatalf("holders while lease is open = %v, want one", holders)
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(storage), "."+filepath.Base(storage)+".nusashell.lock.holders", holders[0]))
	if err != nil {
		t.Fatal(err)
	}
	var h holderInfo
	if err := json.Unmarshal(raw, &h); err != nil {
		t.Fatal(err)
	}
	if h.ProtocolVersion != ProtocolVersion || h.HolderID != strings.TrimSuffix(holders[0], ".json") ||
		h.PID != os.Getpid() || h.Command != "nusashell-test" || h.Version != "test-version" || h.Role != RoleStorageCLI {
		t.Fatalf("holder record = %+v", h)
	}
	if h.Storage != lease.Identity() || h.Storage.Path != storage || h.Storage.Volume == "" || h.Storage.File == "" {
		t.Fatalf("holder identity = %+v, lease identity %+v", h.Storage, lease.Identity())
	}
	if h.StartedAt.IsZero() || h.StartedAt.After(time.Now().UTC()) {
		t.Fatalf("holder startedAt = %v", h.StartedAt)
	}
	if err := lease.Close(); err != nil {
		t.Fatalf("close lease: %v", err)
	}
	if got := holderFiles(t, storage); len(got) != 0 {
		t.Fatalf("holders after close = %v, want none", got)
	}
	if _, err := os.Lstat(sidecarPath(storage)); err != nil {
		t.Fatalf("close removed the permanent sidecar: %v", err)
	}
	if err := lease.Close(); err != nil {
		t.Fatalf("second close = %v, want idempotent nil", err)
	}
}

func TestExclusiveLeaseAcquiresWhenUncontended(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	lease, err := Acquire(storage, Exclusive, testOptions(RoleMigrator))
	if err != nil {
		t.Fatalf("exclusive acquire without holders: %v", err)
	}
	if lease.Mode() != Exclusive {
		t.Fatalf("lease mode = %v, want Exclusive", lease.Mode())
	}
	if got := holderFiles(t, storage); len(got) != 1 {
		t.Fatalf("holders while exclusive lease is open = %v, want one", got)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if got := holderFiles(t, storage); len(got) != 0 {
		t.Fatalf("holders after close = %v, want none", got)
	}
}

func TestExclusiveLeaseRejectedWhileSharedLeaseHeld(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	child, stdin, waitLine := startHelperProcess(t, storage, "shared", false)
	select {
	case line := <-waitLine:
		if line != "ready" {
			t.Fatalf("helper first line = %q, want ready", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not acquire its lease")
	}
	lease, err := Acquire(storage, Exclusive, testOptions(RoleMigrator))
	if lease != nil {
		_ = lease.Close()
	}
	if err == nil {
		t.Fatal("exclusive lease succeeded while a shared holder was active")
	}
	var leaseErr *Error
	if !errors.As(err, &leaseErr) || leaseErr.Code != CodeBusy {
		t.Fatalf("exclusive contention error = %v, want STORAGE_LEASE_BUSY", err)
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("helper exit: %v", err)
	}
}

func TestServerLeaseRejectsSecondServer(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	server, err := Acquire(storage, Shared, testOptions(RoleServer))
	if err != nil {
		t.Fatalf("first server acquire: %v", err)
	}
	contender, err := Acquire(storage, Shared, testOptions(RoleServer))
	if contender != nil {
		_ = contender.Close()
	}
	if err == nil {
		t.Fatal("second server acquired the storage lease")
	}
	var leaseErr *Error
	if !errors.As(err, &leaseErr) || leaseErr.Code != CodeBusy {
		t.Fatalf("second server error = %v, want STORAGE_LEASE_BUSY", err)
	}
	if !strings.Contains(err.Error(), `role "server"`) {
		t.Fatalf("busy error %q does not name the serving holder", err)
	}
	if err := server.Close(); err != nil {
		t.Fatalf("first server close: %v", err)
	}
}

func TestServerLeaseSharesMainSidecarWithStorageCLI(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	server, err := Acquire(storage, Shared, testOptions(RoleServer))
	if err != nil {
		t.Fatalf("server acquire: %v", err)
	}
	cli, err := Acquire(storage, Shared, testOptions(RoleStorageCLI))
	if err != nil {
		_ = server.Close()
		t.Fatalf("storage-cli acquire beside server: %v", err)
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	if err := cli.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestServerLeaseReacquiresAfterClose(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	first, err := Acquire(storage, Shared, testOptions(RoleServer))
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := Acquire(storage, Shared, testOptions(RoleServer))
	if err != nil {
		t.Fatalf("server reacquire after close: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLeaseCloseNeverRemovesEitherSidecar(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	server, err := Acquire(storage, Shared, testOptions(RoleServer))
	if err != nil {
		t.Fatal(err)
	}
	cli, err := Acquire(storage, Shared, testOptions(RoleStorageCLI))
	if err != nil {
		_ = server.Close()
		t.Fatal(err)
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{sidecarPath(storage), serverSidecarPath(storage)} {
		if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() {
			t.Fatalf("sidecar %s missing or not regular after server close: fi=%v err=%v", path, fi, err)
		}
	}
	if err := cli.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{sidecarPath(storage), serverSidecarPath(storage)} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("sidecar %s missing after cli close: %v", path, err)
		}
	}
}

func TestServerLeaseStillExcludesExclusiveMigrator(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	server, err := Acquire(storage, Shared, testOptions(RoleServer))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	migrator, err := Acquire(storage, Exclusive, testOptions(RoleMigrator))
	if migrator != nil {
		_ = migrator.Close()
	}
	if err == nil {
		t.Fatal("exclusive migrator lease succeeded while a server held shared")
	}
	var leaseErr *Error
	if !errors.As(err, &leaseErr) || leaseErr.Code != CodeBusy {
		t.Fatalf("migrator contention error = %v, want STORAGE_LEASE_BUSY", err)
	}
}

func TestSecondServerBusyErrorListsOnlyServerHolders(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	server, err := Acquire(storage, Shared, testOptions(RoleServer))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	cli, err := Acquire(storage, Shared, testOptions(RoleStorageCLI))
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	contender, err := Acquire(storage, Shared, testOptions(RoleServer))
	if contender != nil {
		_ = contender.Close()
	}
	if err == nil {
		t.Fatal("second server acquired while a server and a storage-cli held the storage")
	}
	var leaseErr *Error
	if !errors.As(err, &leaseErr) || leaseErr.Code != CodeBusy {
		t.Fatalf("second server error = %v, want STORAGE_LEASE_BUSY", err)
	}
	message := err.Error()
	if !strings.Contains(message, `role "server"`) {
		t.Fatalf("busy error %q does not name the serving holder", message)
	}
	if strings.Contains(message, "storage-cli") || strings.Count(message, "pid ") != 1 {
		t.Fatalf("busy error %q lists a non-server holder", message)
	}
}

func TestWriteMarkerRejectsSharedLease(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	lease, err := Acquire(storage, Shared, testOptions(RoleStorageCLI))
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	m := Marker{
		FormatVersion: MarkerFormatVersion,
		MigrationID:   strings.Repeat("c", 32),
		Target:        lease.Identity(),
		StartedAt:     time.Now().UTC(),
		Status:        MarkerStatusInProgress,
	}
	if err := lease.WriteMarker(m); err == nil || !strings.Contains(err.Error(), "exclusive") {
		t.Fatalf("shared WriteMarker error = %v, want exclusive-lease refusal", err)
	}
}

func TestCanonicalPathResolvesRelativeDotSegmentsAndSymlinkAlias(t *testing.T) {
	base := certifiedTempDir(t)
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(base)
	lease, err := Acquire(filepath.Join(".", "x", "..", "storage"), Shared, testOptions(RoleStorageCLI))
	if err != nil {
		t.Fatalf("relative acquire: %v", err)
	}
	if want := filepath.Join(realBase, "storage"); lease.Path() != want {
		t.Fatalf("relative canonical path = %q, want %q", lease.Path(), want)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}

	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	viaAlias, err := Acquire(filepath.Join(alias, "data"), Shared, testOptions(RoleStorageCLI))
	if err != nil {
		t.Fatalf("alias acquire: %v", err)
	}
	if want := filepath.Join(real, "data"); viaAlias.Path() != want {
		t.Fatalf("alias canonical path = %q, want %q", viaAlias.Path(), want)
	}
	contender, err := Acquire(filepath.Join(real, "data"), Exclusive, testOptions(RoleMigrator))
	if err == nil {
		_ = contender.Close()
		t.Fatal("exclusive lease through the real path succeeded while the alias held shared")
	}
	var leaseErr *Error
	if !errors.As(err, &leaseErr) || leaseErr.Code != CodeBusy {
		t.Fatalf("alias contention error = %v, want STORAGE_LEASE_BUSY", err)
	}
	if err := viaAlias.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExclusiveConflictNamesVerifiedHolderAcrossProcesses(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	child, stdin, waitLine := startHelperProcess(t, storage, "shared", false)
	pid := child.Process.Pid
	select {
	case line := <-waitLine:
		if line != "ready" {
			t.Fatalf("helper first line = %q, want ready", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not acquire its lease")
	}
	started := time.Now()
	contender, err := Acquire(storage, Exclusive, testOptions(RoleMigrator))
	if err == nil {
		_ = contender.Close()
		t.Fatal("exclusive lease succeeded while child held shared")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("exclusive contention waited %s; acquisition must be nonblocking", elapsed)
	}
	var leaseErr *Error
	if !errors.As(err, &leaseErr) || leaseErr.Code != CodeBusy {
		t.Fatalf("contention error = %v, want STORAGE_LEASE_BUSY", err)
	}
	message := err.Error()
	for _, want := range []string{"STORAGE_LEASE_BUSY", fmt.Sprintf("pid %d", pid), "nusashell-test", "test-version", string(RoleStorageCLI), "Do not delete the lock sidecar"} {
		if !strings.Contains(message, want) {
			t.Fatalf("busy error %q does not contain %q", message, want)
		}
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("helper exit: %v", err)
	}
}

func TestProcessDeathReleasesLockAndExclusiveSweepRemovesStaleHolder(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	child, stdin, waitLine := startHelperProcess(t, storage, "shared", true)
	_ = stdin.Close()
	select {
	case line := <-waitLine:
		if line != "ready" {
			t.Fatalf("helper first line = %q, want ready", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not acquire its lease")
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("crashed helper exit: %v", err)
	}
	if got := holderFiles(t, storage); len(got) != 1 {
		t.Fatalf("stale holders after unclosed process exit = %v, want one", got)
	}
	lease, err := Acquire(storage, Exclusive, testOptions(RoleMigrator))
	if err != nil {
		t.Fatalf("exclusive after process death: %v", err)
	}
	if got := holderFiles(t, storage); len(got) != 1 {
		t.Fatalf("holders during exclusive sweep = %v, want only the new holder", got)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if got := holderFiles(t, storage); len(got) != 0 {
		t.Fatalf("holders after close = %v, want none", got)
	}
	if _, err := os.Lstat(sidecarPath(storage)); err != nil {
		t.Fatalf("permanent sidecar missing: %v", err)
	}
}

func TestMarkerStillBlocksAfterHolderDeathReleasesLock(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	probe, err := Acquire(storage, Shared, testOptions(RoleStorageCLI))
	if err != nil {
		t.Fatal(err)
	}
	identity := probe.Identity()
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	writeMarkerFile(t, storage, validMarkerRaw(t, identity))

	child, stdin, waitLine := startHelperProcess(t, storage, "shared", true)
	_ = stdin.Close()
	select {
	case line := <-waitLine:
		if line != "ready" {
			t.Fatalf("helper first line = %q, want ready", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("helper did not acquire its lease")
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("crashed helper exit: %v", err)
	}
	lease, err := Acquire(storage, Exclusive, testOptions(RoleMigrator))
	if err != nil {
		t.Fatalf("exclusive after process death: %v", err)
	}
	defer lease.Close()
	err = lease.CheckNoMarker()
	if err == nil {
		t.Fatal("marker left by dead process did not block the next open")
	}
	var leaseErr *Error
	if !errors.As(err, &leaseErr) || leaseErr.Code != CodeIncomplete {
		t.Fatalf("post-crash marker error = %v, want MIGRATION_INCOMPLETE", err)
	}
}

func startHelperProcess(t *testing.T, storage, mode string, crash bool) (*exec.Cmd, *os.File, <-chan string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestStorageLeaseHelperProcess")
	cmd.Env = append(os.Environ(),
		"GO_STORAGELEASE_HELPER=1",
		"GO_STORAGELEASE_STORAGE="+storage,
		"GO_STORAGELEASE_MODE="+mode,
	)
	if crash {
		cmd.Env = append(cmd.Env, "GO_STORAGELEASE_CRASH=1")
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			lines <- scanner.Text()
			return
		}
		lines <- "helper produced no readiness line: " + stderr.String()
	}()
	t.Cleanup(func() {
		_ = stdin.Close()
		if childRunning(cmd) {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	return cmd, stdin.(*os.File), lines
}

func childRunning(cmd *exec.Cmd) bool {
	return cmd.ProcessState == nil
}

func TestStorageLeaseHelperProcess(t *testing.T) {
	if os.Getenv("GO_STORAGELEASE_HELPER") != "1" {
		return
	}
	mode := Shared
	if os.Getenv("GO_STORAGELEASE_MODE") == "exclusive" {
		mode = Exclusive
	}
	lease, err := Acquire(os.Getenv("GO_STORAGELEASE_STORAGE"), mode, testOptions(RoleStorageCLI))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Println("ready")
	if os.Getenv("GO_STORAGELEASE_CRASH") == "1" {
		os.Exit(0)
	}
	_, _ = ioCopyEOF()
	_ = lease.Close()
}

func ioCopyEOF() ([]byte, error) {
	buf := make([]byte, 1)
	_, err := os.Stdin.Read(buf)
	return buf, err
}

func writeMarkerFile(t *testing.T, storage string, raw []byte) {
	t.Helper()
	dir := filepath.Join(storage, "migrations")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "in-progress.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func validMarkerRaw(t *testing.T, identity Identity) []byte {
	t.Helper()
	raw, err := json.Marshal(Marker{
		FormatVersion: MarkerFormatVersion,
		MigrationID:   strings.Repeat("a", 32),
		Target:        identity,
		StartedAt:     time.Now().UTC(),
		Status:        MarkerStatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestWriteMarkerRequiresExclusiveAndMatchingTarget(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	shared, err := Acquire(storage, Shared, testOptions(RoleStorageCLI))
	if err != nil {
		t.Fatal(err)
	}
	m := Marker{
		FormatVersion: MarkerFormatVersion,
		MigrationID:   strings.Repeat("b", 32),
		Target:        shared.Identity(),
		StartedAt:     time.Now().UTC(),
		Status:        MarkerStatusInProgress,
	}
	if err := shared.WriteMarker(m); err == nil || !strings.Contains(err.Error(), "exclusive") {
		t.Fatalf("shared WriteMarker error = %v, want exclusive-lease refusal", err)
	}
	if err := shared.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(storage, "migrations", "in-progress.json")); !os.IsNotExist(err) {
		t.Fatalf("shared write created marker: %v", err)
	}

	exclusive, err := Acquire(storage, Exclusive, testOptions(RoleMigrator))
	if err != nil {
		t.Fatal(err)
	}
	wrong := m
	wrong.Target = Identity{Path: storage, Volume: "wrong", File: "wrong"}
	if err := exclusive.WriteMarker(wrong); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("mismatched WriteMarker error = %v, want target refusal", err)
	}
	m.Target = exclusive.Identity()
	if err := exclusive.WriteMarker(m); err != nil {
		t.Fatalf("exclusive WriteMarker: %v", err)
	}
	fi, err := os.Stat(filepath.Join(storage, "migrations", "in-progress.json"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("marker mode = %o, want 600", fi.Mode().Perm())
	}
	read, err := ReadMarker(storage)
	if err != nil {
		t.Fatal(err)
	}
	if read == nil || *read != m {
		t.Fatalf("read marker = %+v, want %+v", read, m)
	}
	if err := exclusive.WriteMarker(m); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second WriteMarker error = %v, want existing-marker refusal", err)
	}
	if err := exclusive.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCloseMarkerRequiresMatchingExclusiveMarker(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	shared, err := Acquire(storage, Shared, testOptions(RoleStorageCLI))
	if err != nil {
		t.Fatal(err)
	}
	m := Marker{
		FormatVersion: MarkerFormatVersion,
		MigrationID:   strings.Repeat("c", 32),
		Target:        shared.Identity(),
		StartedAt:     time.Now().UTC(),
		Status:        MarkerStatusInProgress,
	}
	if err := shared.CloseMarker(m); err == nil || !strings.Contains(err.Error(), "exclusive") {
		t.Fatalf("shared CloseMarker error = %v, want exclusive-lease refusal", err)
	}
	if err := shared.Close(); err != nil {
		t.Fatal(err)
	}

	exclusive, err := Acquire(storage, Exclusive, testOptions(RoleMigrator))
	if err != nil {
		t.Fatal(err)
	}
	defer exclusive.Close()
	m.Target = exclusive.Identity()
	if err := exclusive.CloseMarker(m); err == nil || !strings.Contains(err.Error(), "existing") {
		t.Fatalf("missing CloseMarker error = %v, want existing-marker refusal", err)
	}
	invalid := m
	invalid.MigrationID = "not-a-migration-id"
	if err := exclusive.CloseMarker(invalid); err == nil {
		t.Fatal("invalid marker passed CloseMarker validation")
	}
	wrongTarget := m
	wrongTarget.Target = Identity{Path: storage, Volume: "wrong", File: "wrong"}
	if err := exclusive.CloseMarker(wrongTarget); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("lease mismatch CloseMarker error = %v, want target refusal", err)
	}
	if err := exclusive.WriteMarker(m); err != nil {
		t.Fatal(err)
	}
	other := m
	other.MigrationID = strings.Repeat("d", 32)
	if err := exclusive.CloseMarker(other); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("migration mismatch CloseMarker error = %v, want mismatch refusal", err)
	}
	if _, err := os.Stat(filepath.Join(storage, "migrations", "in-progress.json")); err != nil {
		t.Fatalf("mismatch removed marker: %v", err)
	}
	if err := exclusive.CloseMarker(m); err != nil {
		t.Fatalf("CloseMarker: %v", err)
	}
	if _, err := os.Stat(filepath.Join(storage, "migrations", "in-progress.json")); !os.IsNotExist(err) {
		t.Fatalf("marker still exists after close: %v", err)
	}
	if err := exclusive.CloseMarker(m); err == nil || !strings.Contains(err.Error(), "existing") {
		t.Fatalf("second CloseMarker error = %v, want existing-marker refusal", err)
	}
}

func TestCheckNoMarkerReportsIncompleteWithoutCommand(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	lease, err := Acquire(storage, Shared, testOptions(RoleServer))
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	writeMarkerFile(t, storage, validMarkerRaw(t, lease.Identity()))
	err = lease.CheckNoMarker()
	if err == nil {
		t.Fatal("valid in-progress marker did not block normal storage open")
	}
	var leaseErr *Error
	if !errors.As(err, &leaseErr) || leaseErr.Code != CodeIncomplete {
		t.Fatalf("marker error = %v, want MIGRATION_INCOMPLETE", err)
	}
	message := err.Error()
	for _, want := range []string{"MIGRATION_INCOMPLETE", strings.Repeat("a", 32), "this command did not open storage", "migrator that created it", "validated lifecycle", "Do not remove the marker manually"} {
		if !strings.Contains(message, want) {
			t.Fatalf("incomplete error %q does not contain %q", message, want)
		}
	}
	for _, unwanted := range []string{"--resume", "quarantine", "migrate recover"} {
		if strings.Contains(message, unwanted) {
			t.Fatalf("incomplete error %q names BL-34 command %q", message, unwanted)
		}
	}
}

func TestCorruptMarkerFailsClosed(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	lease, err := Acquire(storage, Shared, testOptions(RoleServer))
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	cases := []struct {
		name string
		raw  []byte
	}{
		{"malformed json", []byte("{not-json")},
		{"wrong status", []byte(`{"formatVersion":1,"migrationID":"` + strings.Repeat("a", 32) + `"}`)},
		{"unknown field", append(validMarkerRaw(t, lease.Identity())[:len(validMarkerRaw(t, lease.Identity()))-1], []byte(`,"sourceFingerprint":"x"}`)...)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeMarkerFile(t, storage, tc.raw)
			err := lease.CheckNoMarker()
			if err == nil {
				t.Fatal("corrupt marker did not block")
			}
			var leaseErr *Error
			if !errors.As(err, &leaseErr) || leaseErr.Code != CodeMarkerCorrupt {
				t.Fatalf("corrupt marker error = %v, want MIGRATION_MARKER_CORRUPT", err)
			}
			if !strings.Contains(err.Error(), "MIGRATION_MARKER_CORRUPT") || !strings.Contains(err.Error(), "Do not edit or remove the marker manually") {
				t.Fatalf("corrupt marker message = %q", err.Error())
			}
		})
	}
}

func TestUnsupportedFilesystemFailsBeforeCreatingCoordinationFiles(t *testing.T) {
	dir, err := os.MkdirTemp("", "storagelease-unsupported-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	fs, err := filesystemType(dir)
	if err != nil {
		t.Skipf("cannot identify temporary filesystem: %v", err)
	}
	if certifiedFilesystem(fs) {
		t.Skipf("temporary filesystem %s is certified; no unsupported fixture available", fs)
	}
	storage := filepath.Join(dir, "data")
	lease, err := Acquire(storage, Shared, testOptions(RoleStorageCLI))
	if lease != nil {
		_ = lease.Close()
	}
	if err == nil {
		t.Fatalf("Acquire succeeded on unsupported filesystem %s", fs)
	}
	var leaseErr *Error
	if !errors.As(err, &leaseErr) || leaseErr.Code != CodeUnsupported {
		t.Fatalf("unsupported error = %v, want STORAGE_LEASE_UNSUPPORTED", err)
	}
	if !strings.Contains(err.Error(), fs) || !strings.Contains(err.Error(), "durable-storage") || !strings.Contains(err.Error(), "persistent local filesystem") || !strings.Contains(err.Error(), "no storage was opened") {
		t.Fatalf("unsupported message = %q, filesystem %q", err.Error(), fs)
	}
	if _, statErr := os.Lstat(sidecarPath(storage)); !os.IsNotExist(statErr) {
		t.Fatalf("unsupported filesystem still created sidecar: %v", statErr)
	}
}

func TestSidecarPathErrorsFailClosed(t *testing.T) {
	base := certifiedTempDir(t)
	storage := filepath.Join(base, "data")
	target := filepath.Join(base, "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, sidecarPath(storage)); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if lease, err := Acquire(storage, Shared, testOptions(RoleStorageCLI)); err == nil {
		_ = lease.Close()
		t.Fatal("symlink sidecar was accepted")
	} else {
		var leaseErr *Error
		if !errors.As(err, &leaseErr) || leaseErr.Code != CodePath || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("symlink sidecar error = %v, want STORAGE_LEASE_PATH", err)
		}
	}
	if err := os.Remove(sidecarPath(storage)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sidecarPath(storage), 0o700); err != nil {
		t.Fatal(err)
	}
	if lease, err := Acquire(storage, Shared, testOptions(RoleStorageCLI)); err == nil {
		_ = lease.Close()
		t.Fatal("directory sidecar was accepted")
	} else {
		var leaseErr *Error
		if !errors.As(err, &leaseErr) || leaseErr.Code != CodePath || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("directory sidecar error = %v, want STORAGE_LEASE_PATH", err)
		}
	}
}
