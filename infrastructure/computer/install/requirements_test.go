package install

import "testing"

func TestParseMajorMinor(t *testing.T) {
	cases := []struct {
		text               string
		wantMajor, wantMin int
		wantOK             bool
	}{
		{"glibc 2.36", 2, 36, true},
		{"glibc 2.39\n", 2, 39, true},
		{"14.2.1", 14, 2, true},
		{"12.0", 12, 0, true},
		{"2.39", 2, 39, true},
		{"", 0, 0, false},
		{"musl libc", 0, 0, false},
		{"version 2", 0, 0, false},
		{"glibc", 0, 0, false},
	}
	for _, tc := range cases {
		major, minor, ok := parseMajorMinor(tc.text)
		if ok != tc.wantOK || (ok && (major != tc.wantMajor || minor != tc.wantMin)) {
			t.Fatalf("parseMajorMinor(%q) = %d.%d ok=%v, want %d.%d ok=%v",
				tc.text, major, minor, ok, tc.wantMajor, tc.wantMin, tc.wantOK)
		}
	}
}

func TestVersionAtLeast(t *testing.T) {
	cases := []struct {
		major, minor       int
		wantMajor, wantMin int
		want               bool
	}{
		{2, 38, 2, 39, false}, // older minor
		{2, 39, 2, 39, true},  // equal
		{2, 40, 2, 39, true},  // newer minor
		{3, 0, 2, 39, true},   // future major
		{1, 99, 2, 39, false}, // older major
		{11, 7, 12, 0, false}, // macOS 11 vs floor 12
		{12, 0, 12, 0, true},  // macOS 12 exactly
		{14, 2, 12, 0, true},  // newer macOS
	}
	for _, tc := range cases {
		if got := versionAtLeast(tc.major, tc.minor, tc.wantMajor, tc.wantMin); got != tc.want {
			t.Fatalf("versionAtLeast(%d.%d, %d.%d) = %v, want %v",
				tc.major, tc.minor, tc.wantMajor, tc.wantMin, got, tc.want)
		}
	}
}
