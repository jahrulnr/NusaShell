package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	apprestore "github.com/jahrulnr/nusashell/application/restore"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/cli/admin"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	reporestore "github.com/jahrulnr/nusashell/infrastructure/repository/restore"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// applyPendingRestore is the boot-time half of "Import & restart": when
// the staging area carries pending.json, this process takes the
// exclusive storage lease, applies a "staged" marker or rolls back an
// "applying" one, and reloads the config the apply may have rewritten.
// It runs before the shared server lease is taken. The only error it
// returns is an unreadable config — every apply failure is recorded in
// restore-result.json and serve starts anyway, because a failed restore
// must never brick the install.
var (
	restorerLeaseTries = 10
	restorerLeaseDelay = time.Second
)

func applyPendingRestore(cfg config.Config, configPath string, version string, log *slog.Logger) (config.Config, string, error) {
	dir := cfg.Storage.Dir
	lease, err := acquireRestorerLease(dir, version, restorerLeaseTries, restorerLeaseDelay)
	if err != nil {
		// Another process holds the storage — possibly the restorer
		// that owns this very staging area. Nothing here may touch the
		// marker, the staged tree, or the result record: this boot
		// simply proceeds as a normal server, and a later boot that
		// can take the exclusive lease applies or rolls back by facts.
		log.Warn("restore: storage lease busy; leaving pending restore for a later boot", "error", err)
		return cfg, configPath, nil
	}
	defer lease.Close()

	storage := reporestore.NewStorage(dir, reporestore.OSFS{},
		func(ctx context.Context, path string) (*sql.DB, error) {
			return store.Open(ctx, path, migration.Files)
		},
		func(db *sql.DB) drepo.Auth { return repoauth.New(db) },
		fileMigrationSteps())
	marker, err := storage.Marker()
	if err != nil {
		log.Error("restore: cannot read pending marker", "error", err)
	}
	deps := apprestore.ApplyDeps{
		StorageDir: dir,
		ConfigPath: configPath,
		FS:         reporestore.OSFS{},
		Storage:    storage,
		ValidateConfig: func(raw []byte) (config.Config, error) {
			return config.Validate(raw)
		},
		Now: time.Now,
		Log: log,
	}
	var outcome apprestore.Outcome
	if marker != nil && marker.State == valueobject.RestoreMarkerApplying {
		outcome = apprestore.Recover(context.Background(), deps)
	} else if marker != nil && marker.Mode == valueobject.RestoreModeExtend {
		outcome = apprestore.ApplyExtend(context.Background(), deps)
	} else {
		outcome = apprestore.Apply(context.Background(), deps)
	}
	log.Info("restore boot apply finished", "applied", outcome.Applied,
		"rolledBack", outcome.RolledBack, "state", outcome.Result.State)

	// Step 10 may have rewritten the config — reload before serve
	// continues. An unreadable config is the one thing serve refuses.
	newCfg, newPath, err := admin.LoadConfig(true)
	if err != nil {
		return cfg, configPath, err
	}
	return newCfg, newPath, nil
}

// acquireRestorerLease takes the exclusive storage lease for the
// restorer role, retrying while another holder is mid-shutdown. tries
// and delay are parameters so tests do not wait on real seconds.
func acquireRestorerLease(dir, version string, tries int, delay time.Duration) (*storagelease.Lease, error) {
	var last error
	for i := range tries {
		lease, err := storagelease.Acquire(dir, storagelease.Exclusive, storagelease.Options{
			Role:    storagelease.RoleRestorer,
			Command: admin.CLIName,
			Version: version,
		})
		if err == nil {
			return lease, nil
		}
		last = err
		var se *storagelease.Error
		if !errors.As(err, &se) || se.Code != storagelease.CodeBusy {
			return nil, err
		}
		if i+1 < tries {
			time.Sleep(delay)
		}
	}
	return nil, last
}
