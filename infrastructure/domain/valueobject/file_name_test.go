package valueobject

import (
	"strings"
	"testing"
)

func TestValidFileName(t *testing.T) {
	valid := []struct{ name, goos string }{
		{"report.pdf", "linux"}, {".env", "linux"}, {"a b(c)", "linux"},
		{".txt", "linux"}, {"ünïcodé.txt", "linux"},
		{"x", "windows"}, {"a.b.c", "windows"}, {"with space", "windows"},
		{"COM10", "windows"}, {"console", "windows"},
	}
	for _, tc := range valid {
		if err := ValidFileName(tc.name, tc.goos); err != nil {
			t.Errorf("ValidFileName(%q, %s) = %v, want nil", tc.name, tc.goos, err)
		}
	}

	invalidEverywhere := []string{
		"", ".", "..", "a/b", `a\b`, "a\x00b", "a\nb",
		string([]byte{0xff, 0xfe}), // invalid UTF-8
		strings.Repeat("a", 256),
	}
	for _, name := range invalidEverywhere {
		for _, goos := range []string{"linux", "windows", "darwin"} {
			if err := ValidFileName(name, goos); err == nil {
				t.Errorf("ValidFileName(%q, %s) = nil, want error", name, goos)
			}
		}
	}
}

func TestValidFileNameWindowsOnly(t *testing.T) {
	windowsOnly := []string{
		"a<b", "a>b", "a:b", `a"b`, "a|b", "a?b", "a*b",
		"trail.", "trail ", "CON", "con.txt", "PRN", "AUX", "NUL",
		"COM1", "com9.log", "LPT1", "lpt9", "CON.foo.bar", "nul.txt.bak",
	}
	for _, name := range windowsOnly {
		if err := ValidFileName(name, "windows"); err == nil {
			t.Errorf("ValidFileName(%q, windows) = nil, want error", name)
		}
		// The same names are legal on unix — the rule is per-OS.
		if err := ValidFileName(name, "linux"); err != nil {
			t.Errorf("ValidFileName(%q, linux) = %v, want nil", name, err)
		}
	}
}

func TestFileNameBoundary(t *testing.T) {
	// 255 bytes is the cap — multibyte runes count by byte.
	name := strings.Repeat("é", 127) + "a" // 255 bytes exactly
	if err := ValidFileName(name, "linux"); err != nil {
		t.Fatalf("255-byte name = %v", err)
	}
	if err := ValidFileName(name+"a", "linux"); err == nil {
		t.Fatal("256-byte name accepted")
	}
}
