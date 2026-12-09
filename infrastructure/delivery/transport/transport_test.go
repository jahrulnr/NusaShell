package transport

import (
	"net/http"
	"testing"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// A 409 is the contract's conflict unless it names a narrower code: several
// conflicts share the status but not the meaning, and a client routes on the
// code, never on the detail text.
func TestClassifyErrorMapsConflict(t *testing.T) {
	status, code, _ := ClassifyError(apperror.New(http.StatusConflict, "the skill changed since this change was applied", nil))
	if status != http.StatusConflict || code != "conflict" {
		t.Fatalf("a plain 409 = %d %q, want 409 conflict", status, code)
	}
	status, code, _ = ClassifyError(apperror.NewCoded(http.StatusConflict, "busy", "a turn is running", nil))
	if status != http.StatusConflict || code != "busy" {
		t.Fatalf("a named 409 = %d %q, want 409 busy", status, code)
	}
}
