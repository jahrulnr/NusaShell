package admin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	appauth "github.com/jahrulnr/nusashell/application/auth"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoauth "github.com/jahrulnr/nusashell/infrastructure/repository/auth"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/infrastructure/service/password"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"github.com/jahrulnr/nusashell/migration"
)

// writeLoginConfig places a user config whose server requires a login
// and whose storage.dir is the given absolute path. The port is a free
// one so `serve start` never trips the held-port check.
func writeLoginConfig(t *testing.T, home, storageDir string) string {
	t.Helper()
	cfgPath := filepath.Join(home, ".config", "nusashell", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf("{\"server\":{\"auth\":\"on\",\"port\":%d},\"storage\":{\"dir\":%q}}\n", freePort(t), storageDir)
	if err := os.WriteFile(cfgPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

// openOwnerRepo opens the storage's application database the way the
// service does, for assertions about what the password bootstrap wrote.
func openOwnerRepo(t *testing.T, storageDir string) (*repoauth.Repository, func()) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(storageDir, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	return repoauth.New(db), func() { _ = db.Close() }
}

// `serve start` settles the owner password before the manager is
// asked: the generated one prints even when Start then fails, because
// the database already holds it — and `serve status` later reports the
// generated marker instead of minting another.
func TestServeStartPrintsPasswordBeforeManager(t *testing.T) {
	home := isolateInstallHome(t)
	storage := storageTempDir(t)
	writeLoginConfig(t, home, storage)
	svc := &fakeService{startErr: errors.New("manager gone")}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"start"}, nil, &out, &errs, svc); code != 1 {
		t.Fatalf("start exit %d, want 1\nstdout:\n%s\nstderr:\n%s", code, out.String(), errs.String())
	}
	if svc.startCalls != 1 {
		t.Fatalf("Start calls = %d, want 1", svc.startCalls)
	}
	if !strings.Contains(out.String(), "generated owner password (shown once):") ||
		!strings.Contains(out.String(), "`nusashell password`") {
		t.Fatalf("stdout = %q, want the one-time password and the reset hint", out.String())
	}

	// The password is really stored, marked generated.
	repo, done := openOwnerRepo(t, storage)
	defer done()
	if has, err := repo.OwnerPasswordHash(context.Background()); err != nil || has == "" {
		t.Fatalf("stored hash = %q %v", has, err)
	}
	if generated, err := repo.OwnerPasswordGenerated(context.Background()); err != nil || !generated {
		t.Fatalf("marker = %v %v, want generated", generated, err)
	}

	// Status observes the marker — it must not mint another password.
	var out2, errs2 bytes.Buffer
	svc2 := &fakeService{state: system.StateRunning}
	if code := ServeAdmin([]string{"status"}, nil, &out2, &errs2, svc2); code != 0 {
		t.Fatalf("status exit %d\nstdout:\n%s\nstderr:\n%s", code, out2.String(), errs2.String())
	}
	if strings.Contains(out2.String(), "shown once") {
		t.Fatalf("status minted a password: %q", out2.String())
	}
	if !strings.Contains(out2.String(), "generated") || !strings.Contains(out2.String(), "`nusashell password`") {
		t.Fatalf("status = %q, want the generated-password hint", out2.String())
	}
}

// `serve status` observes the marker for the installed config but must
// never create the database or a password to do it.
func TestServeStatusDoesNotCreateDatabase(t *testing.T) {
	home := isolateInstallHome(t)
	storage := storageTempDir(t)
	writeLoginConfig(t, home, storage)
	svc := &fakeService{state: system.StateStopped}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"status"}, nil, &out, &errs, svc); code != 3 {
		t.Fatalf("status exit %d, want 3\nstdout:\n%s\nstderr:\n%s", code, out.String(), errs.String())
	}
	if _, err := os.Stat(filepath.Join(storage, "nusashell.db")); !os.IsNotExist(err) {
		t.Fatalf("status created the database: %v", err)
	}
	if strings.Contains(out.String(), "password") {
		t.Fatalf("status reported a password with no database: %q", out.String())
	}
}

// `serve install` prints the generated password before Register is
// asked — a manager failure cannot lose it.
func TestServeInstallPrintsPasswordBeforeRegister(t *testing.T) {
	home := isolateInstallHome(t)
	storage := storageTempDir(t)
	writeLoginConfig(t, home, storage)
	svc := &fakeService{regErr: errors.New("register boom")}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install", "--no-migrate"}, nil, &out, &errs, svc); code != 1 {
		t.Fatalf("install exit %d, want 1\nstdout:\n%s\nstderr:\n%s", code, out.String(), errs.String())
	}
	if !strings.Contains(out.String(), "generated owner password (shown once):") {
		t.Fatalf("stdout = %q, want the one-time password", out.String())
	}
	repo, done := openOwnerRepo(t, storage)
	defer done()
	if has, err := repo.OwnerPasswordHash(context.Background()); err != nil || has == "" {
		t.Fatalf("no password stored behind the printed one: %q %v", has, err)
	}
}

// `config set` applies the same refusal the WebUI's settings PATCH
// gets: an exposed candidate with no owner password is refused, and
// the write passes once one exists. A candidate that needs no login
// never opens the database at all.
func TestConfigSetServerWriteGuard(t *testing.T) {
	home := isolateInstallHome(t)
	storage := storageTempDir(t)
	cfgPath := writeLoginConfig(t, home, storage)
	t.Setenv("CONFIG_PATH", cfgPath)

	var out, errs bytes.Buffer
	if code := Config([]string{"set", "server.bind", "0.0.0.0"}, &out, &errs); code != 1 {
		t.Fatalf("set exit %d, want the refusal\nstdout:\n%s\nstderr:\n%s", code, out.String(), errs.String())
	}
	if !strings.Contains(errs.String(), "owner password") {
		t.Fatalf("stderr = %q, want the reason", errs.String())
	}

	// Give the storage an owner password the way `nusashell password` does.
	db, err := store.Open(context.Background(), filepath.Join(storage, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := appauth.New(repoauth.New(db), password.Bcrypt{Cost: 4}, enum.AuthModeOn, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.SetPassword(context.Background(), "owner-chosen"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	out.Reset()
	errs.Reset()
	if code := Config([]string{"set", "server.bind", "0.0.0.0"}, &out, &errs); code != 0 {
		t.Fatalf("set with a password exit %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errs.String())
	}

	// A loopback-only config never consults the password: point the
	// file at auto auth and watch server.port write without a database.
	fresh := filepath.Join(home, "fresh")
	freshStorage := storageTempDir(t)
	freshCfg := writeLoginConfig(t, fresh, freshStorage)
	t.Setenv("CONFIG_PATH", freshCfg)
	raw, err := os.ReadFile(freshCfg)
	if err != nil {
		t.Fatal(err)
	}
	raw = []byte(strings.Replace(string(raw), `"auth":"on"`, `"auth":"auto"`, 1))
	if err := os.WriteFile(freshCfg, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errs.Reset()
	if code := Config([]string{"set", "server.port", "10996"}, &out, &errs); code != 0 {
		t.Fatalf("loopback set exit %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errs.String())
	}
	if _, err := os.Stat(filepath.Join(freshStorage, "nusashell.db")); !os.IsNotExist(err) {
		t.Fatalf("a loopback write created the database: %v", err)
	}
}

// setOwnerPassword stores an owner password the way `nusashell
// password` does, for fixtures that need a login-passing storage.
func setOwnerPassword(t *testing.T, storageDir, pw string) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(storageDir, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	auth, err := appauth.New(repoauth.New(db), password.Bcrypt{Cost: 4}, enum.AuthModeOn, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.SetPassword(context.Background(), pw); err != nil {
		t.Fatal(err)
	}
}

// `serve install` refuses to register the service when the password
// bootstrap fails — an unreadable config must not leave a unit that
// can demand a login nobody holds the password to.
func TestServeInstallRefusesWhenBootstrapFails(t *testing.T) {
	home := isolateInstallHome(t)
	cfgPath := filepath.Join(home, ".config", "nusashell", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("{\"server\":{\"auth\":\"bogus\"}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install", "--no-migrate"}, nil, &out, &errs, svc); code != 1 {
		t.Fatalf("install exit %d, want 1\nstderr:\n%s", code, errs.String())
	}
	for _, c := range svc.calls {
		if c == "register" {
			t.Fatalf("register ran after a failed bootstrap: %v", svc.calls)
		}
	}
	if !strings.Contains(errs.String(), "server.auth") {
		t.Fatalf("stderr = %q, want the config failure named", errs.String())
	}
}

// `serve start` refuses before Start on the same class of failure —
// here a storage.dir that is a file, which the lease rejects.
func TestServeStartRefusesWhenBootstrapFails(t *testing.T) {
	home := isolateInstallHome(t)
	storage := storageTempDir(t)
	fileStorage := filepath.Join(storage, "not-a-dir")
	if err := os.WriteFile(fileStorage, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(home, ".config", "nusashell", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf("{\"server\":{\"auth\":\"on\",\"port\":%d},\"storage\":{\"dir\":%q}}\n", freePort(t), fileStorage)
	if err := os.WriteFile(cfgPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"start"}, nil, &out, &errs, svc); code != 1 {
		t.Fatalf("start exit %d, want 1\nstderr:\n%s", code, errs.String())
	}
	if svc.startCalls != 0 {
		t.Fatalf("Start ran after a failed bootstrap: %v", svc.calls)
	}
	if errs.String() == "" {
		t.Fatal("stderr empty — the bootstrap failure was not reported")
	}
}

// A successful install prints the generated password once; the value
// verifies against the stored hash and the same EnsurePassword serve
// runs answers empty afterwards — the password stands. Failure output
// never carries the password or the hash.
func TestServeInstallPasswordVerifiesAndSettles(t *testing.T) {
	home := isolateInstallHome(t)
	storage := storageTempDir(t)
	cfgPath := writeLoginConfig(t, home, storage)
	svc := &fakeService{}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"install", "--no-migrate"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("install exit %d\nstderr:\n%s", code, errs.String())
	}
	const marker = "generated owner password (shown once): "
	idx := strings.Index(out.String(), marker)
	if idx < 0 {
		t.Fatalf("stdout lacks the one-time password line (%d bytes)", out.Len())
	}
	pw, _, _ := strings.Cut(out.String()[idx+len(marker):], "\n")
	if pw == "" {
		t.Fatal("the password line carried an empty password")
	}

	repo, done := openOwnerRepo(t, storage)
	defer done()
	ctx := context.Background()
	hash, err := repo.OwnerPasswordHash(ctx)
	if err != nil || hash == "" {
		t.Fatalf("stored hash missing: %v", err)
	}
	if !(password.Bcrypt{}).Verify(hash, pw) {
		t.Fatal("the printed password does not verify against the stored hash")
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := appauth.NewServer(repo, password.Bcrypt{}, cfg.Server)
	if err != nil {
		t.Fatal(err)
	}
	if generated, err := auth.EnsurePassword(ctx); err != nil || generated != "" {
		t.Fatalf("EnsurePassword returned %d bytes, err %v — want empty", len(generated), err)
	}
}

// `serve status` on a database that predates the generated marker
// reports nothing and changes nothing — the read is read-only and the
// schema version is untouched.
func TestServeStatusOldSchemaReportsNothing(t *testing.T) {
	home := isolateInstallHome(t)
	storage := storageTempDir(t)
	writeLoginConfig(t, home, storage)

	// A database at the schema before 0054: every migration but the
	// marker column's.
	preMarker := fstest.MapFS{}
	entries, err := fs.ReadDir(migration.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	applied := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		num, _, _ := strings.Cut(e.Name(), "_")
		if num >= "0054" {
			continue
		}
		data, err := fs.ReadFile(migration.Files, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		preMarker[e.Name()] = &fstest.MapFile{Data: data}
		applied++
	}
	dbPath := filepath.Join(storage, "nusashell.db")
	db, err := store.Open(context.Background(), dbPath, preMarker)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	svc := &fakeService{state: system.StateRunning}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"status"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("status exit %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errs.String())
	}
	if strings.Contains(out.String(), "password") || strings.Contains(out.String(), "generated") {
		t.Fatalf("status hinted on a pre-marker schema: %q", out.String())
	}
	if errs.String() != "" {
		t.Fatalf("status reported an error on a readable old database: %q", errs.String())
	}

	// The probe left the schema exactly as it found it.
	ro, err := store.OpenReadOnly(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ro.Close() }()
	var version int
	if err := ro.QueryRowContext(context.Background(), `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != applied {
		t.Fatalf("user_version = %d, want %d", version, applied)
	}
	if _, err := repoauth.New(ro).OwnerPasswordGenerated(context.Background()); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("marker on a pre-0054 schema = %v, want NotFound", err)
	}
}

// A storage path that cannot even be stat'ed is reported, not
// swallowed — observe-only does not mean observe-blind.
func TestServeStatusStorageStatErrorSurfaced(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod-based stat failure needs a non-root unix user")
	}
	home := isolateInstallHome(t)
	storage := storageTempDir(t)
	writeLoginConfig(t, home, storage)
	if err := os.Chmod(storage, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(storage, 0o755) }()
	svc := &fakeService{state: system.StateRunning}
	var out, errs bytes.Buffer
	if code := ServeAdmin([]string{"status"}, nil, &out, &errs, svc); code != 0 {
		t.Fatalf("status exit %d\nstderr:\n%s", code, errs.String())
	}
	if errs.String() == "" {
		t.Fatal("status swallowed a stat failure on the storage path")
	}
}

// isolateGuardHome places HOME and the working directory on a
// lease-certified filesystem — the write guard takes the storage lease
// on the resolved dir, and tmpfs is refused. It returns both so tests
// can plant decoy databases at either resolution.
func isolateGuardHome(t *testing.T) (home, cwd string) {
	t.Helper()
	root := storageTempDir(t)
	home = filepath.Join(root, "home")
	cwd = filepath.Join(root, "cwd")
	for _, dir := range []string{home, cwd} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("CONFIG_PATH", "")
	t.Setenv("NUSAMATION_DATA_DIR", "")
	t.Setenv("PATH", "/usr/bin")
	t.Chdir(cwd)
	return home, cwd
}

// writeRelativeStorageConfig places a config whose storage.dir is
// relative — the case the launch-semantics rule exists for.
func writeRelativeStorageConfig(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\"storage\":{\"dir\":\"data\"}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The registered install's service runs with the home directory as its
// working directory, so a relative storage.dir in the user config
// resolves under home — the guard checks that store even when the
// caller's cwd holds a different database.
func TestConfigSetGuardUsesInstalledStorageDir(t *testing.T) {
	home, cwd := isolateGuardHome(t)
	prev := runningFromInstall
	runningFromInstall = func() bool { return true }
	t.Cleanup(func() { runningFromInstall = prev })

	userPath, err := userConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	writeRelativeStorageConfig(t, userPath)
	t.Setenv("CONFIG_PATH", userPath)

	// The password lives where the service resolves storage: home/data.
	setOwnerPassword(t, filepath.Join(home, "data"), "owner-chosen")

	// Decoy: a migrated database at the process cwd with no password —
	// a cwd-resolved guard would refuse the write.
	decoy, err := store.Open(context.Background(), filepath.Join(cwd, "data", "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	_ = decoy.Close()

	var out, errs bytes.Buffer
	if code := Config([]string{"set", "server.bind", "0.0.0.0"}, &out, &errs); code != 0 {
		t.Fatalf("set exit %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errs.String())
	}
}

// A custom CONFIG_PATH is not the registered install: its relative
// storage.dir resolves against the process working directory, the same
// filepath.Abs the server and the lease apply.
func TestConfigSetGuardUsesCwdStorageDir(t *testing.T) {
	home, cwd := isolateGuardHome(t)
	custom := filepath.Join(cwd, "custom.json")
	writeRelativeStorageConfig(t, custom)
	t.Setenv("CONFIG_PATH", custom)

	// The password lives at cwd/data — where a foreground serve from
	// this directory resolves storage.
	setOwnerPassword(t, filepath.Join(cwd, "data"), "owner-chosen")

	// Decoy: a migrated database at home/data with no password — a
	// home-resolved guard would refuse the write.
	decoy, err := store.Open(context.Background(), filepath.Join(home, "data", "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	_ = decoy.Close()

	var out, errs bytes.Buffer
	if code := Config([]string{"set", "server.bind", "0.0.0.0"}, &out, &errs); code != 0 {
		t.Fatalf("set exit %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errs.String())
	}
}

// A foreign binary editing the user config is not the installed
// service: when the config path alone cannot say which launch semantics
// apply, the running image decides — a source build resolves storage
// against its own working directory.
func TestConfigSetGuardForeignImageUsesCwd(t *testing.T) {
	home, cwd := isolateGuardHome(t)
	userPath, err := userConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	writeRelativeStorageConfig(t, userPath)
	t.Setenv("CONFIG_PATH", userPath)

	setOwnerPassword(t, filepath.Join(cwd, "data"), "owner-chosen")
	decoy, err := store.Open(context.Background(), filepath.Join(home, "data", "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	_ = decoy.Close()

	var out, errs bytes.Buffer
	if code := Config([]string{"set", "server.bind", "0.0.0.0"}, &out, &errs); code != 0 {
		t.Fatalf("set exit %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errs.String())
	}
}
