package conversation

import (
	"strings"
	"testing"
)

// The link's form is judged here; expanding it belongs to the machine the
// thread works on (application/conversation OpenFile).
func TestLocalPath(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr string
	}{
		{"empty", "", "", "a file path is required"},
		{"nul", "a\x00b", "", "a file path is required"},
		{"relative", "notes.md", "notes.md", ""},
		{"home path", "~/notes.md", "~/notes.md", ""},
		{"file url", "file:///tmp/a.md", "file:///tmp/a.md", ""},
		{"file url with a hash", "file:///tmp/a#b.md", "file:///tmp/a%23b.md", ""},
		{"remote scheme", "https://example.com/a.md", "", "expected a local file path"},
		{"hash is a filename character", "a#b.md", "a#b.md", ""},
		{"percent is a filename character", "50% off.md", "50% off.md", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := localPath(tc.in)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("localPath(%q) = %q, %v; want error containing %q", tc.in, got, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("localPath(%q): %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("localPath(%q) = %q; want %q", tc.in, got, tc.want)
			}
		})
	}
}
