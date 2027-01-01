package main

import (
	"os"
	"slices"
	"testing"
)

func TestCommandArgsKeepsACommandNamedLikeAFile(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{"config", "version", "main.go"} {
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ argv, want []string }{
		{[]string{"/bin/nusashell", "config", "path"}, []string{"config", "path"}},
		{[]string{"nusashell", "version"}, []string{"version"}},
		{[]string{"/tmp/go-build/nusashell", "main.go", "version"}, []string{"version"}},
		{[]string{"nusashell", "gone.go"}, []string{"gone.go"}},
		{[]string{"ns", "ns", "nusashell", "core", "config"}, []string{"config"}},
		{[]string{"nusashell"}, nil},
	} {
		if got := commandArgs(tc.argv); !slices.Equal(got, tc.want) {
			t.Errorf("commandArgs(%q) = %q, want %q", tc.argv, got, tc.want)
		}
	}
}
