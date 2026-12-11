package appgit

import (
	"context"
	"testing"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The commit-message flow asks the utility model through the same seam
// thread titles use. When that seam has no model — its 409 — Message
// answers the refusal unchanged: the model is never asked, and the only
// repository touch is locate, which resolves which repo the place names
// before the model is asked. No status, diff, or commit read runs for a
// prompt that cannot be sent, and nothing falls back to another model.
func TestMessageUtilityRefusalReachesNoModelAndNoRepoRead(t *testing.T) {
	ctx := context.Background()
	r := newRig()
	r.text.windowErr = apperror.New(409, "no utility model is assigned — Settings → Models", nil)

	_, err := r.app.Message(ctx, thread, folder)
	wantAppError(t, err, 409, "Settings → Models")
	if r.text.calls != 0 {
		t.Fatalf("the utility model was asked %d times", r.text.calls)
	}
	wantCalls(t, r.git.calls, "Locate "+folder)
}
