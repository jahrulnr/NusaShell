//go:build !windows

package runtime

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	reporuntime "github.com/jahrulnr/nusashell/infrastructure/repository/runtime"
)

// A stand-in CPython: it answers the version probe, "creates" a venv by
// copying itself, and accepts pip and the import check unless told to fail.
const fakeCPython = `#!/bin/sh
case "$*" in
  "-I -m venv "*) mkdir -p "$4/bin" && cp "$0" "$4/bin/python3" ;;
  "-I -m pip install "*"--require-hashes -r "*) [ ! -e "$FAIL_PIP" ] || { echo "no matching wheel" >&2; exit 1; } ;;
  "-I -c "*) ;;
  *) printf '{"executable":"%s","version":"3.13.17"}\n' "$0" ;;
esac
`

func TestSkillPythonIgnoresHostBuildsOnceAndRebuildsForNewLock(t *testing.T) {
	raw := pythonArchive(t, fakeCPython)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { requests.Add(1); w.Write(raw) }))
	defer server.Close()
	root := t.TempDir()
	fail := filepath.Join(t.TempDir(), "fail")
	t.Setenv("FAIL_PIP", fail)
	store := reporuntime.NewLocal(root)
	s := NewSkillPython(store, root).(*SkillPython)
	s.python.candidates = func() []candidate { return []candidate{{path: writeInterpreter(t, fakeInterpreter)}} }
	s.python.artifact = func(context.Context) (artifact, error) {
		return artifact{url: server.URL, sha256: fmt.Sprintf("%x", sha256.Sum256(raw)), version: "3.13.17"}, nil
	}

	if err := os.WriteFile(fail, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Ensure(t.Context(), io.Discard); err == nil || !strings.Contains(err.Error(), "no matching wheel") {
		t.Fatalf("failed install=%q %v", got, err)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "skills-*")); len(left) != 0 {
		t.Fatalf("failed build left %v", left)
	}
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}

	first, err := s.Ensure(t.Context(), nil)
	if err != nil || !strings.HasPrefix(first, filepath.Join(root, "skills-env-")) {
		t.Fatalf("ensure=%q %v", first, err)
	}
	if again, err := s.Ensure(t.Context(), nil); err != nil || again != first {
		t.Fatalf("reuse=%q %v", again, err)
	}
	s.lock = []byte("another lock")
	if rebuilt, err := s.Ensure(t.Context(), nil); err != nil || rebuilt == first {
		t.Fatalf("new lock=%q %v", rebuilt, err)
	}
	if requests.Load() != 1 {
		t.Fatalf("CPython downloaded %d times", requests.Load())
	}
}
