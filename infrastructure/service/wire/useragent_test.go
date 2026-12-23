package wire

import "testing"

func TestUserAgentDefaultAndVersion(t *testing.T) {
	if got, want := UserAgent(), "NusaShell/dev (+https://github.com/jahrulnr/NusaShell)"; got != want {
		t.Fatalf("UserAgent() = %q, want %q", got, want)
	}
	UseVersion("1.2.3")
	t.Cleanup(func() { UseVersion("dev") })
	if got, want := UserAgent(), "NusaShell/1.2.3 (+https://github.com/jahrulnr/NusaShell)"; got != want {
		t.Fatalf("UserAgent() after UseVersion = %q, want %q", got, want)
	}
}
