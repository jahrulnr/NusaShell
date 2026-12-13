package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
)

// leaseCapableDir finds a temp dir on a filesystem the storage lease
// accepts (tmpfs and friends are refused as non-durable).
func leaseCapableDir(t *testing.T) string {
	t.Helper()
	candidates := []string{os.TempDir(), "/var/tmp"}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, home)
	}
	for _, base := range candidates {
		dir, err := os.MkdirTemp(base, "restore-boot-test-")
		if err != nil {
			continue
		}
		probe, err := storagelease.Acquire(dir, storagelease.Shared, storagelease.Options{
			Role: storagelease.RoleServer, Command: "test", Version: "0",
		})
		if err != nil {
			_ = os.RemoveAll(dir)
			continue
		}
		_ = probe.Close()
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		return dir
	}
	t.Skip("no lease-capable filesystem available")
	return ""
}

// TestApplyPendingRestoreLeaseBusy: while another process holds the
// storage, the boot hook must not apply — and must not touch the
// staging area either: the marker, journal, and any existing result
// record belong to the lease holder, so this boot only warns and
// serve continues on the install that is actually there.
func TestApplyPendingRestoreLeaseBusy(t *testing.T) {
	tmp := leaseCapableDir(t)
	dir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	staging := reporestore.Dir(dir)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := reporestore.WritePending(staging, &reporestore.PendingMarker{
		State: reporestore.PendingStaged, Mode: "replace", SourceName: "a.zip",
	}); err != nil {
		t.Fatal(err)
	}

	held, err := storagelease.Acquire(dir, storagelease.Shared, storagelease.Options{
		Role: storagelease.RoleServer, Command: "test", Version: "0",
	})
	if err != nil {
		t.Fatalf("hold shared lease: %v", err)
	}
	defer held.Close()

	oldTries, oldDelay := restorerLeaseTries, restorerLeaseDelay
	restorerLeaseTries, restorerLeaseDelay = 2, time.Millisecond
	defer func() { restorerLeaseTries, restorerLeaseDelay = oldTries, oldDelay }()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{}
	cfg.Storage.Dir = dir
	configPath := filepath.Join(tmp, "config.json")
	got, gotPath, err := applyPendingRestore(cfg, configPath, "test", log)
	if err != nil {
		t.Fatalf("busy lease must not fail serve: %v", err)
	}
	if got.Storage.Dir != dir || gotPath != configPath {
		t.Fatal("config must pass through untouched on the busy path")
	}
	// The pending restore survives intact for a later eligible boot:
	// marker, staging tree, and journal all stay, and no result record
	// is written or removed by a process that never held the lease.
	if !reporestore.PendingExists(dir) {
		t.Fatal("staging marker must survive the busy path")
	}
	if res, err := reporestore.ReadResult(dir); err != nil || res != nil {
		t.Fatalf("busy boot must not write a result record: %v %v", res, err)
	}
	if _, err := os.Stat(staging); err != nil {
		t.Fatalf("staging dir must remain: %v", err)
	}
}
