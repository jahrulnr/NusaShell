package aggregate

import (
	"strings"
	"testing"
	"time"
)

func TestSSHTargetWorkspaceForms(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		in, want string
	}{
		{"/srv/app/../app", "/srv/app"},
		{`C:\Users\Administrator`, `C:\Users\Administrator`},
		{`C:/Users/x/`, `C:/Users/x/`}, // stored as typed; CheckRoot canonicalizes
		{`c:\a\..\b`, `c:\a\..\b`},
		{`C:\`, `C:\`},
		{`~\code`, `~\code`},
	} {
		target, err := NewSSHTarget("ssh_"+strings.NewReplacer(`\`, "_", "/", "_", " ", "_").Replace(tc.in), SSHTargetSpec{
			Name: "box", Host: "example.com", Port: 22, Username: "me", Workspace: tc.in,
		}, now, now)
		if err != nil {
			t.Fatalf("Workspace %q: %v", tc.in, err)
		}
		if got := target.Spec().Workspace; got != tc.want {
			t.Errorf("Workspace %q stored as %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, in := range []string{"C:relative", `\\server\share`, "rel/x", "~/x"} {
		if _, err := NewSSHTarget("ssh_bad", SSHTargetSpec{
			Name: "box", Host: "example.com", Port: 22, Username: "me", Workspace: in,
		}, now, now); err == nil {
			t.Errorf("Workspace %q accepted", in)
		}
	}
}
