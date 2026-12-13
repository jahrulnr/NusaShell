package admin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	appauth "github.com/jahrulnr/nusashell/application/auth"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	"github.com/jahrulnr/nusashell/infrastructure/repository/storagelease"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/infrastructure/service/password"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"github.com/jahrulnr/nusashell/migration"
)

// serviceLogin applies the owner-password policy the installed WebUI
// service's config requires, before the manager is asked to start it.
// With ensure it mints the generated password when login is required
// and none exists — printed once on stdout with the reset hint, so the
// secret survives a manager that then fails — and, when the stored
// password was itself generated, says `nusashell password` resets it.
// Without ensure it only reports that marker: status must never create
// the database, migrate it, or mint a password — the file opens
// read-only and a database that predates the marker simply says
// nothing. A missing config file means the defaults, which ask for no
// login on loopback, so there is nothing to settle and no storage to
// touch. spec carries the unit's working directory — a relative
// storage.dir resolves against it exactly as the service resolves it.
func serviceLogin(spec system.Spec, configPath string, ensure bool, stdout io.Writer) error {
	var cfg config.Config
	raw, err := os.ReadFile(configPath)
	switch {
	case err == nil:
		cfg, err = config.Validate(raw)
		if err != nil {
			return err
		}
	case errors.Is(err, os.ErrNotExist):
		cfg = config.NewConfig()
	default:
		return err
	}
	required, err := appauth.LoginRequired(cfg.Server)
	if err != nil || !required {
		return err
	}
	storageDir := cfg.Storage.Dir
	if !filepath.IsAbs(storageDir) {
		storageDir = filepath.Join(spec.WorkingDir, storageDir)
	}
	if storageDir == "" || storageDir == "." {
		return errors.New("storage.dir does not resolve to a directory")
	}
	cfg.Storage.Dir = storageDir
	dbPath := filepath.Join(cfg.Storage.Dir, "nusashell.db")
	if !ensure {
		// Status observes only: no database, no write, no password —
		// and no lease or directory created for a storage that has none.
		if _, err := os.Stat(dbPath); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
	}
	lease, err := AcquireStorageLease(&cfg, storagelease.RoleStorageCLI)
	if err != nil {
		return err
	}
	defer func() { _ = lease.Close() }()
	dbPath = filepath.Join(cfg.Storage.Dir, "nusashell.db")
	ctx := context.Background()
	if ensure {
		opened, err := store.Open(ctx, dbPath, migration.Files)
		if err != nil {
			return err
		}
		defer opened.Close()
		repo := repoauth.New(opened)
		auth, err := appauth.NewServer(repo, password.Bcrypt{}, cfg.Server)
		if err != nil {
			return err
		}
		generated, err := auth.EnsurePassword(ctx)
		if err != nil {
			return err
		}
		if generated != "" {
			fmt.Fprintf(stdout, "%s: login is required; generated owner password (shown once): %s\n", CLIName, generated)
			fmt.Fprintf(stdout, "%s: change it with `%s password`\n", CLIName, CLIName)
			return nil
		}
		return reportGeneratedMarker(ctx, repo, stdout)
	}
	opened, err := store.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return err
	}
	defer opened.Close()
	return reportGeneratedMarker(ctx, repoauth.New(opened), stdout)
}

// reportGeneratedMarker prints the reset hint when the stored password
// was itself generated — the one fact `serve status` exists to surface.
// A missing row or a schema that predates the marker is no hint.
func reportGeneratedMarker(ctx context.Context, repo *repoauth.Repository, stdout io.Writer) error {
	generated, err := repo.OwnerPasswordGenerated(ctx)
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return nil
		}
		return err
	}
	if generated {
		fmt.Fprintf(stdout, "%s: the owner password in effect was generated — `%s password` sets a new one\n", CLIName, CLIName)
	}
	return nil
}

// serverWriteGuard is the settings-write guard for `config set/unset`:
// a server.* candidate that would require a login is refused while the
// storage it resolves to holds no owner password. The database opens
// only when the candidate actually requires one — a loopback write
// must not create nusashell.db as a side effect.
func serverWriteGuard() func(config.ServerConfig) error {
	return func(srv config.ServerConfig) error {
		required, err := appauth.LoginRequired(srv)
		if err != nil || !required {
			return err
		}
		cfg, configPath, err := LoadConfig(false)
		if err != nil {
			return err
		}
		storageDir := cfg.Storage.Dir
		if !filepath.IsAbs(storageDir) {
			base, err := launchStorageBase(configPath)
			if err != nil {
				return err
			}
			storageDir = filepath.Join(base, storageDir)
		}
		cfg.Storage.Dir = storageDir
		lease, err := AcquireStorageLease(&cfg, storagelease.RoleStorageCLI)
		if err != nil {
			return err
		}
		defer func() { _ = lease.Close() }()
		db, err := store.Open(context.Background(), filepath.Join(cfg.Storage.Dir, "nusashell.db"), migration.Files)
		if err != nil {
			return err
		}
		defer db.Close()
		return appauth.CheckServerWrite(repoauth.New(db), srv)
	}
}

// launchStorageBase is the directory a relative storage.dir resolves
// against for the server this config will run under — the same rule
// serve's own resolution applies. The registered install's service runs
// with the home directory as its working directory (serviceWorkingDir),
// so its relative storage lands under home; every other launch — a
// source build, a custom CONFIG_PATH, a .env — resolves it against the
// process working directory, the filepath.Abs compose and the storage
// lease already use. A foreign binary editing the user config is not
// the installed service: only the installed image gets the service
// working directory, so the running image decides when the config path
// alone is ambiguous.
func launchStorageBase(configPath string) (string, error) {
	if configPath != "" && runningFromInstall() {
		if userPath, err := userConfigPath(); err == nil && samePath(configPath, userPath) {
			return os.UserHomeDir()
		}
	}
	return os.Getwd()
}
