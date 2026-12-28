package system

import (
	"strings"
)

// gitBashRoots lists where Git for Windows may live, best evidence first:
// what its installer recorded, the folders above git.exe on PATH, then the
// usual install folders.
func gitBashRoots(recorded []string, gitExe string, getenv func(string) string) []string {
	var roots []string
	add := func(dir string) {
		dir = strings.TrimRight(dir, `/\`)
		if dir == "" {
			return
		}
		for _, r := range roots {
			if strings.EqualFold(r, dir) {
				return
			}
		}
		roots = append(roots, dir)
	}
	for _, dir := range recorded {
		add(dir)
	}
	// git.exe sits at <Git>\cmd\git.exe or <Git>\mingw64\bin\git.exe; the
	// roots above it cover both layouts, and the existence check in
	// GitBash discards the ones that are not a Git root.
	var parents []string
	for d := gitExe; len(parents) < 3; {
		i := strings.LastIndexAny(d, `/\`)
		if i < 0 {
			break
		}
		d = strings.TrimRight(d[:i], `/\`)
		if d == "" {
			break
		}
		parents = append(parents, d)
	}
	if len(parents) > 1 {
		add(parents[1])
	}
	if len(parents) > 2 {
		add(parents[2])
	}
	for _, env := range []struct{ key, sub string }{
		{"ProgramFiles", `Git`},
		{"ProgramFiles(x86)", `Git`},
		{"LocalAppData", `Programs\Git`},
		{"USERPROFILE", `scoop\apps\git\current`},
	} {
		if v := getenv(env.key); v != "" {
			add(v + `\` + env.sub)
		}
	}
	return roots
}
