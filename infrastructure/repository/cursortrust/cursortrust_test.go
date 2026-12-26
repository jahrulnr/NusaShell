package cursortrust_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/repository/cursortrust"
)

func TestSlugExamples(t *testing.T) {
	cases := map[string]string{
		"/tmp":                             "tmp",
		"/home/jahrulnr/.config/nusashell": "home-jahrulnr-config-nusashell",
		"/media/jahrulnr/storage/business/intresia/intresia.com": "media-jahrulnr-storage-business-intresia-intresia-com",
		"/tmp/nusashell-trust-recheck-455/folder.d_under":        "tmp-nusashell-trust-recheck-455-folder-d-under",
	}
	for in, want := range cases {
		if got := cursortrust.Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWriteRefusesRoot(t *testing.T) {
	root := string(filepath.Separator)
	_, err := cursortrust.Write(t.TempDir(), root)
	if err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("Write(root) err = %v, want refused root", err)
	}
}

func TestWriteRefusesSymlinkMarker(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(dir, "ws")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := cursortrust.Write(dir, ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(real); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(real), ".workspace-trusted")
	if err := os.Symlink("/elsewhere", link); err != nil {
		t.Skip("symlink:", err)
	}
	_, err = cursortrust.Write(dir, ws)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("second Write err = %v, want symlink refused", err)
	}
}

func TestExistingMarkerNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(dir, "ws")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	marker, err := cursortrust.Write(dir, ws)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	marker2, err := cursortrust.Write(dir, ws)
	if err != nil {
		t.Fatal(err)
	}
	if marker != marker2 {
		t.Fatalf("marker path changed: %s -> %s", marker, marker2)
	}
	got, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("marker changed:\nwant %q\ngot  %q", want, got)
	}
}

func TestIsCursorAgent(t *testing.T) {
	dir := t.TempDir()
	cursor := filepath.Join(dir, "cursor-agent")
	if err := os.WriteFile(cursor, []byte{}, 0o755); err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(dir, "agent")
	if err := os.Symlink(cursor, agent); err != nil {
		t.Fatal(err)
	}
	if !cursortrust.IsCursorAgent("cursor-agent", "") {
		t.Fatal("bare name should match")
	}
	if !cursortrust.IsCursorAgent("agent", agent) {
		t.Fatal("resolved agent symlink should match")
	}
	if cursortrust.IsCursorAgent("claude", "claude") {
		t.Fatal("claude should not match")
	}
	if cursortrust.IsCursorAgent("agent", filepath.Join(dir, "not-cursor")) {
		t.Fatal("agent name without cursor resolution should not match")
	}
}

func TestEnsureSkipsNonCursor(t *testing.T) {
	root := t.TempDir()
	trust := cursortrust.WithDataDir(root)
	ws := filepath.Join(root, "ws")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := trust.Ensure(t.Context(), "codex-acp", "codex-acp", ws); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Join(root, "projects"))
	if len(entries) != 0 {
		t.Fatalf("projects dir = %+v, want empty", entries)
	}
}

func TestEnsureWritesForCursor(t *testing.T) {
	root := t.TempDir()
	trust := cursortrust.WithDataDir(root)
	ws := filepath.Join(root, "ws")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := trust.Ensure(t.Context(), "cursor-agent", "", ws); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "projects", cursortrust.Slug(ws), ".workspace-trusted")
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
}

func TestMarkerPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions")
	}
	root := t.TempDir()
	ws := filepath.Join(root, "ws")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	marker, err := cursortrust.Write(root, ws)
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Dir(marker)
	pi, _ := os.Stat(proj)
	if pi.Mode().Perm() != 0o700 {
		t.Fatalf("project dir mode = %o, want 0700", pi.Mode().Perm())
	}
	mi, _ := os.Stat(marker)
	if mi.Mode().Perm() != 0o600 {
		t.Fatalf("marker mode = %o, want 0600", mi.Mode().Perm())
	}
}
