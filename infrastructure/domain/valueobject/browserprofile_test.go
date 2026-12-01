package valueobject

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserProfileSettingsValidate(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "ext")
	cases := []struct {
		name string
		s    BrowserProfileSettings
		want string // substring of the error; "" means valid
	}{
		{name: "empty is valid", s: BrowserProfileSettings{}},
		{name: "full settings", s: BrowserProfileSettings{Window: true, Locale: "id-ID", Timezone: "Asia/Jakarta",
			Proxy: "http://127.0.0.1:8080", UserAgent: "Mozilla/5.0", Extensions: []string{abs},
			Args:    []string{"--mute-audio", "--window-size=1280,800"},
			Headers: []BrowserHeaderRule{{BrowserHeaderOp: BrowserHeaderOp{Op: "set", Name: "X-Nusa", Value: "one"}, Pattern: "https://api.example/**"}}}},
		{name: "bad header op", s: BrowserProfileSettings{Headers: []BrowserHeaderRule{{BrowserHeaderOp: BrowserHeaderOp{Op: "replace", Name: "X"}}}}, want: "header op"},
		{name: "header name not a token", s: BrowserProfileSettings{Headers: []BrowserHeaderRule{{BrowserHeaderOp: BrowserHeaderOp{Op: "set", Name: "X Bad"}}}}, want: "not a valid HTTP token"},
		{name: "header value line break", s: BrowserProfileSettings{Headers: []BrowserHeaderRule{{BrowserHeaderOp: BrowserHeaderOp{Op: "set", Name: "X", Value: "a\r\nb"}}}}, want: "line break"},
		{name: "header value too long", s: BrowserProfileSettings{Headers: []BrowserHeaderRule{{BrowserHeaderOp: BrowserHeaderOp{Op: "set", Name: "X", Value: strings.Repeat("a", 8<<10+1)}}}}, want: "longer than"},
		{name: "too many header rules", s: BrowserProfileSettings{Headers: make([]BrowserHeaderRule, 65)}, want: "at most 64"},
		{name: "pattern too long", s: BrowserProfileSettings{Headers: []BrowserHeaderRule{{BrowserHeaderOp: BrowserHeaderOp{Op: "remove", Name: "X"}, Pattern: strings.Repeat("a", 4<<10+1)}}}, want: "pattern is longer"},
		{name: "arg without dashes", s: BrowserProfileSettings{Args: []string{"mute-audio"}}, want: "must start with --"},
		{name: "arg with whitespace in name", s: BrowserProfileSettings{Args: []string{"--mute audio"}}, want: "not a switch"},
		{name: "reserved debugging port", s: BrowserProfileSettings{Args: []string{"--remote-debugging-port=9222"}}, want: "owned by NusaShell"},
		{name: "reserved proxy names the field", s: BrowserProfileSettings{Args: []string{"--proxy-server=x"}}, want: "use the proxy field"},
		{name: "reserved lang names the field", s: BrowserProfileSettings{Args: []string{"--lang=id"}}, want: "use the locale field"},
		{name: "relative extension", s: BrowserProfileSettings{Extensions: []string{"ext/adblock"}}, want: "absolute path"},
		{name: "bad locale", s: BrowserProfileSettings{Locale: "indonesia"}, want: "BCP 47"},
		{name: "bad timezone", s: BrowserProfileSettings{Timezone: "Jakarta; rm"}, want: "IANA"},
		{name: "proxy with whitespace", s: BrowserProfileSettings{Proxy: "http://a b"}, want: "proxy must"},
		{name: "user agent line break", s: BrowserProfileSettings{UserAgent: "a\nb"}, want: "userAgent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.s.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("want valid, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestValidBrowserProfileName(t *testing.T) {
	for name, want := range map[string]bool{"work": true, "a-1_b": true, "": false, "Work": false, "-x": false, "../x": false, strings.Repeat("a", 33): false, strings.Repeat("a", 32): true} {
		if got := ValidBrowserProfileName(name); got != want {
			t.Errorf("ValidBrowserProfileName(%q) = %v, want %v", name, got, want)
		}
	}
}
