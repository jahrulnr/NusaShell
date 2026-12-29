package system

import (
	"strings"
	"testing"
)

func TestMergeEnvCanonicalizesPathCaseVariants(t *testing.T) {
	env := MergeEnv(
		[]string{"Path=C:\\inherited", "PATH=/inherited-too", "HOME=/home/test"},
		map[string]string{"PATH": `C:\Users\Test User\AppData\Roaming\npm`, "A": "1"},
	)
	var paths []string
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		if strings.EqualFold(name, "PATH") {
			paths = append(paths, value)
		}
	}
	if len(paths) != 1 || paths[0] != `C:\Users\Test User\AppData\Roaming\npm` {
		t.Fatalf("PATH entries = %v, env=%v", paths, env)
	}

	env = MergeEnv([]string{"Path=C:\\inherited"}, nil)
	paths = paths[:0]
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		if strings.EqualFold(name, "PATH") {
			paths = append(paths, value)
		}
	}
	if len(paths) != 1 || paths[0] != `C:\inherited` {
		t.Fatalf("inherited PATH entries = %v, env=%v", paths, env)
	}
}

func TestPathInEnvUsesTheLastPathSpelling(t *testing.T) {
	got := PathInEnv([]string{"PATH=/first", "OTHER=1", "Path=/last"})
	if got != "/last" {
		t.Fatalf("PathInEnv() = %q", got)
	}
}

func TestLookPathInNamesTheMissingExecutable(t *testing.T) {
	_, err := LookPathIn("definitely-missing-nusashell-test-tool", t.TempDir(), "")
	if err == nil || !strings.Contains(err.Error(), "definitely-missing-nusashell-test-tool") {
		t.Fatalf("LookPathIn() error = %v", err)
	}
}
