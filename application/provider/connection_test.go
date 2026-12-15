package appprovider

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestConnectionOf(t *testing.T) {
	for _, tc := range []struct {
		signIn, keySignIn bool
		want              enum.Connection
	}{
		{false, false, enum.ConnectionAPIKey},
		{true, false, enum.ConnectionOAuth},
		{false, true, enum.ConnectionOAuth},
		{true, true, enum.ConnectionOAuth},
	} {
		if got := connectionOf(tc.signIn, tc.keySignIn); got != tc.want {
			t.Fatalf("connectionOf(%v, %v) = %q, want %q", tc.signIn, tc.keySignIn, got, tc.want)
		}
	}
}
