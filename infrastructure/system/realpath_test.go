package system

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestRealPathFollowsLinks(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if got := RealPath(link); got != filepath.Clean(real) {
		t.Fatalf("RealPath(%q) = %q, want %q", link, got, real)
	}
	// A missing path keeps its cleaned spelling.
	missing := filepath.Join(base, "missing", "dir")
	if got := RealPath(missing); got != filepath.Clean(missing) {
		t.Fatalf("RealPath(%q) = %q, want the cleaned spelling", missing, got)
	}
}

// TestOutermostFolders covers the #395 rule: every folder resolves to its
// real path, only the outermost survive, and a folder whose parent chain
// passes through another project folder is dropped even when the folder
// itself now points somewhere else entirely.
func TestOutermostFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on Windows")
	}
	base := t.TempDir()
	real := func(parts ...string) string {
		return filepath.Join(append([]string{base}, parts...)...)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(real("outer", "sub"), 0o700))
	must(os.MkdirAll(real("secret"), 0o700))
	must(os.MkdirAll(real("other"), 0o700))
	// A link spelled as its own project folder, pointing inside another.
	must(os.Symlink(real("outer", "sub"), real("alias")))

	outer := real("outer")
	sub := real("outer", "sub")
	check := func(name string, folders, want []string) {
		t.Helper()
		got := OutermostFolders(folders)
		wantReal := make([]string, 0, len(want))
		for _, w := range want {
			wantReal = append(wantReal, RealPath(w))
		}
		if !slices.Equal(got, wantReal) {
			t.Errorf("%s: OutermostFolders(%v) = %v, want %v", name, folders, got, wantReal)
		}
	}

	// A real nested folder adds nothing its parent does not grant.
	check("nested real folders keep the parent",
		[]string{outer, sub}, []string{outer})
	check("nested folder first still keeps the parent",
		[]string{sub, outer}, []string{outer})
	check("unrelated folders both stay",
		[]string{outer, real("other")}, []string{outer, real("other")})
	check("link into another folder resolves inside it",
		[]string{outer, real("alias")}, []string{outer})
	check("a lone link resolves to its target",
		[]string{real("alias")}, []string{sub})

	// The attack shape: the nested folder is swapped for a link to a
	// folder outside every project folder. Its parent chain still passes
	// through the parent project folder, so it is dropped — the grant
	// never reaches the link's target.
	must(os.RemoveAll(sub))
	must(os.Symlink(real("secret"), sub))
	check("swapped link drops by its parent chain",
		[]string{outer, sub}, []string{outer})

	// The same swap when the nested folder is spelled through a link to
	// the parent project folder.
	must(os.Symlink(outer, real("door")))
	check("swapped link drops when its parent is itself a link",
		[]string{outer, real("door", "sub")}, []string{outer})
}
