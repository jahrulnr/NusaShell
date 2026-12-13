package admin

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repobackup "github.com/jahrulnr/nusashell/infrastructure/repository/backup"
)

// backupEnv points CONFIG_PATH at a config whose storage.dir is a fresh
// dir on a lease-certified filesystem and keeps job temp files inside
// the test's TMPDIR.
func backupEnv(t *testing.T) string {
	t.Helper()
	storageDir := storageTempDir(t)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	raw, err := json.Marshal(map[string]any{
		"storage": map[string]string{"dir": storageDir},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_PATH", cfgPath)
	t.Setenv("TMPDIR", t.TempDir())
	return storageDir
}

func runBackup(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Backup(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func TestBackupUsage(t *testing.T) {
	code, _, errOut := runBackup(t, "")
	if code != 2 || !strings.Contains(errOut, "usage:") {
		t.Fatalf("no args = %d %q", code, errOut)
	}
	code, out, _ := runBackup(t, "", "help")
	if code != 0 || !strings.Contains(out, "preflight") || !strings.Contains(out, "create") {
		t.Fatalf("help = %d %q", code, out)
	}
	code, _, _ = runBackup(t, "", "bogus")
	if code != 2 {
		t.Fatalf("unknown op = %d", code)
	}
}

func TestParseBackupCategories(t *testing.T) {
	cats, err := parseBackupCategories("")
	if err != nil || len(cats) != len(valueobject.AllBackupCategories) {
		t.Fatalf("default = %v, %v", cats, err)
	}
	cats, err = parseBackupCategories(" uploads ,settings,uploads ")
	if err != nil || len(cats) != 3 {
		t.Fatalf("list = %v, %v", cats, err)
	}
	if _, err := parseBackupCategories("uploads,bogus"); err == nil {
		t.Fatal("unknown category accepted")
	}
	if _, err := parseBackupCategories("uploads,,logs"); err == nil {
		t.Fatal("empty element accepted")
	}
}

func TestBackupUnknownCategory(t *testing.T) {
	backupEnv(t)
	code, out, _ := runBackup(t, "", "preflight", "--categories", "uploads,bogus")
	if code != 2 {
		t.Fatalf("unknown category = %d", code)
	}
	if out != "" {
		t.Fatalf("stdout not empty on usage error: %q", out)
	}
	code, _, _ = runBackup(t, "", "create", "--categories", "bogus")
	if code != 2 {
		t.Fatalf("create unknown category = %d", code)
	}
	// There is no --password flag: a password can only arrive on stdin.
	code, _, _ = runBackup(t, "", "create", "--categories", "uploads", "--password", "x")
	if code != 2 {
		t.Fatalf("--password argv = %d, want 2", code)
	}
}

func TestBackupPreflight(t *testing.T) {
	backupEnv(t)

	code, out, errOut := runBackup(t, "", "preflight")
	if code != 0 {
		t.Fatalf("preflight = %d %s", code, errOut)
	}
	var p struct {
		Categories []struct {
			Category string `json:"category"`
			Size     int64  `json:"size"`
			Units    int    `json:"units"`
		} `json:"categories"`
		Whole               bool  `json:"whole"`
		IncludesCredentials bool  `json:"includesCredentials"`
		BusyThreads         []any `json:"busyThreads"`
	}
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatalf("preflight stdout not JSON: %v\n%s", err, out)
	}
	if !p.Whole || !p.IncludesCredentials || len(p.Categories) != 6 {
		t.Fatalf("default preflight = %+v", p)
	}

	code, out, _ = runBackup(t, "", "preflight", "--categories", "uploads,credentials")
	if code != 0 {
		t.Fatalf("scoped preflight = %d", code)
	}
	p = struct {
		Categories []struct {
			Category string `json:"category"`
			Size     int64  `json:"size"`
			Units    int    `json:"units"`
		} `json:"categories"`
		Whole               bool  `json:"whole"`
		IncludesCredentials bool  `json:"includesCredentials"`
		BusyThreads         []any `json:"busyThreads"`
	}{}
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatal(err)
	}
	if p.Whole || !p.IncludesCredentials || len(p.Categories) != 2 {
		t.Fatalf("scoped preflight = %+v", p)
	}
}

// TestBackupCreateEndToEnd runs the real use case over a temp storage
// dir: a plain archive and a sealed one, both verified by reading them
// back.
func TestBackupCreateEndToEnd(t *testing.T) {
	storageDir := backupEnv(t)

	// Seed content the archive must carry: an upload, a provider doc.
	if err := os.MkdirAll(filepath.Join(storageDir, "uploads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storageDir, "uploads", "u_1.txt"), []byte("hello upload"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(storageDir, "providers"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storageDir, "providers", "p_openrouter.json"), []byte(`{"id":"openrouter"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	outDir := t.TempDir()

	// Plain archive.
	plain := filepath.Join(outDir, "plain.zip")
	code, out, errOut := runBackup(t, "", "create",
		"--categories", "settings,uploads", "--out", plain)
	if code != 0 {
		t.Fatalf("create = %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	var result struct {
		File    string `json:"file"`
		Size    int64  `json:"size"`
		Sealed  bool   `json:"sealed"`
		Skipped int    `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("create stdout not JSON: %v\n%s", err, out)
	}
	if result.File != plain || result.Sealed || result.Size == 0 {
		t.Fatalf("result = %+v", result)
	}
	entries := zipEntryNames(t, plain)
	for _, want := range []string{"manifest.json", "config.json", "storage/uploads/u_1.txt", "storage/providers/p_openrouter.json"} {
		if !entries[want] {
			t.Fatalf("plain archive missing %q (have %v)", want, entries)
		}
	}
	// A partial selection never carries the whole database or domain docs
	// it did not select — settings DOES carry its four domain documents.
	for _, absent := range []string{"storage/nusashell.db", "domains/memories.json"} {
		if entries[absent] {
			t.Fatalf("partial archive carries %q", absent)
		}
	}
	for _, want := range []string{"domains/projects.json", "domains/automations.json", "domains/mcp_servers.json", "domains/channel_settings.json"} {
		if !entries[want] {
			t.Fatalf("settings archive missing %q", want)
		}
	}

	// Sealed archive: password on stdin only.
	sealed := filepath.Join(outDir, "sealed.nsbak")
	code, out, errOut = runBackup(t, "test-password-123\n", "create",
		"--categories", "uploads", "--password-stdin", "--out", sealed)
	if code != 0 {
		t.Fatalf("sealed create = %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	if strings.Contains(out, "test-password-123") || strings.Contains(errOut, "test-password-123") {
		t.Fatal("password leaked to stdout or stderr")
	}
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("sealed stdout not JSON: %v", err)
	}
	if !result.Sealed || !strings.HasSuffix(sealed, ".nsbak") && result.File != sealed {
		t.Fatalf("sealed result = %+v", result)
	}
	raw, err := os.ReadFile(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte("NSBAK\x00")) {
		t.Fatal("sealed archive lacks the NSBAK envelope")
	}
	zr, err := repobackup.Unseal(bytes.NewReader(raw), "test-password-123")
	if err != nil {
		t.Fatalf("Unseal: %v", err)
	}
	zipData, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	zreader, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		t.Fatalf("sealed payload is not a zip: %v", err)
	}
	var sawUpload bool
	for _, f := range zreader.File {
		if f.Name == "storage/uploads/u_1.txt" {
			sawUpload = true
		}
	}
	if !sawUpload {
		t.Fatal("sealed archive missing the upload")
	}
	if _, err := repobackup.Unseal(bytes.NewReader(raw), "wrong-password"); err == nil {
		t.Fatal("wrong password unsealed the archive")
	}
}

// TestBackupCreateEmptyStdinPassword: --password-stdin with an empty
// line means no password — a plain .zip.
func TestBackupCreateEmptyStdinPassword(t *testing.T) {
	backupEnv(t)
	outDir := t.TempDir()
	out := filepath.Join(outDir, "plain.zip")
	code, stdout, errOut := runBackup(t, "\n", "create",
		"--categories", "uploads", "--password-stdin", "--out", out)
	if code != 0 {
		t.Fatalf("create = %d %s %s", code, stdout, errOut)
	}
	var result struct {
		Sealed bool `json:"sealed"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.Sealed {
		t.Fatal("empty stdin line sealed the archive")
	}
	raw, _ := os.ReadFile(out)
	if !bytes.HasPrefix(raw, []byte("PK\x03\x04")) {
		t.Fatal("unsealed archive is not a zip")
	}
}

func zipEntryNames(t *testing.T, path string) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]bool, len(zr.File))
	for _, f := range zr.File {
		out[f.Name] = true
	}
	return out
}
