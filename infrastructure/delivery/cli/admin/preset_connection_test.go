package admin

import (
	"os"
	"testing"

	"github.com/jahrulnr/nusashell/application/modelpreset"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// TestPresetConnectionMatchesSignInSeams is the drift guard for the
// preset table's Connection field: for every preset, the classification
// the provider seams produce for an aggregate on the preset's endpoint
// must equal the preset's declared Connection. A preset that claims
// oauth without a wired sign-in — or the reverse — fails here.
func TestPresetConnectionMatchesSignInSeams(t *testing.T) {
	device := deviceAuthorizerFor(t.TempDir(), func(string) (string, error) { return "", os.ErrNotExist })
	for _, p := range modelpreset.List() {
		want := enum.ConnectionAPIKey
		if p.Endpoint != "" {
			prov, err := aggregate.NewProvider("preset-"+p.ID, p.Title, p.Endpoint, p.Style)
			if err != nil {
				t.Fatalf("preset %s: bad endpoint %q: %v", p.ID, p.Endpoint, err)
			}
			_, deviceOK := device(&prov)
			// The key seam LoadBoot wires answers for OpenRouter by
			// endpoint host — the same predicate it applies.
			keyOK := enum.OpenRouter.MatchesEndpoint(prov.Endpoint())
			if deviceOK || keyOK {
				want = enum.ConnectionOAuth
			}
		}
		if p.Connection != want {
			t.Errorf("preset %s declares connection %q, seams classify %q", p.ID, p.Connection, want)
		}
	}
}
