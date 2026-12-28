package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestManagedInvocationLeavesTheProgramItsArguments(t *testing.T) {
	// A file with the command's name in the working folder is no reason to
	// read the program's arguments as NusaShell's own.
	t.Chdir(t.TempDir())
	if err := os.WriteFile("python", nil, 0644); err != nil {
		t.Fatal(err)
	}
	command, args, ok := managedInvocation([]string{"python", "serve", "A&B.docx"})
	if !ok || command != "python" || !slices.Equal(args, []string{"serve", "A&B.docx"}) {
		t.Fatalf("%q %q %v", command, args, ok)
	}
	for _, args := range [][]string{nil, {"serve"}, {"skill", "python"}} {
		if command, _, ok := managedInvocation(args); ok {
			t.Fatalf("%q ran %s", args, command)
		}
	}
	for name, want := range map[string]string{"nusashell-python.exe": "skill-python", "Python3.EXE": "python", "office2pdf.exe": "office2pdf", "nusashell.exe": ""} {
		if got, _ := launcherCommand(filepath.Join("runtimes", "bin", name)); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}
