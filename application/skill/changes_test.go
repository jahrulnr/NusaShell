package skill

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// failingChanges answers the audit read with the store's hydration failure;
// every other port method is unreachable because the read fails first.
type failingChanges struct {
	repository.SkillProposals
	err error
}

func (f failingChanges) Changes(context.Context, int) ([]*aggregate.SkillProposal, error) {
	return nil, f.err
}

// A stored row the draft rule refuses must not surface as a bare internal
// error: the problem the Skills page shows names the row and the rule, so the
// owner can find the record instead of staring at "internal error".
func TestListChangesNamesTheBrokenStoredRow(t *testing.T) {
	cause := fmt.Errorf("stored skill change %q: %w", "sprop_broken",
		errors.New("the body opens its own frontmatter (name, description): the writer renders the file's frontmatter from the name and description, so a body-level key is read by nobody"))
	_, err := ListChanges(context.Background(), ListDeps{Proposals: failingChanges{err: cause}}, "", 10)
	ae := apperror.As(err)
	if ae.StatusCode() != 500 {
		t.Fatalf("status = %d, want 500", ae.StatusCode())
	}
	for _, want := range []string{"sprop_broken", "frontmatter"} {
		if !strings.Contains(ae.Error(), want) {
			t.Fatalf("message %q does not name %q", ae.Error(), want)
		}
	}
}
