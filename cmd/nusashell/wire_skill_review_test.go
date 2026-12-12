package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	repoconfig "github.com/jahrulnr/nusashell/infrastructure/repository/config"
)

// resolveReviewModel reads live settings: skills.review.model wins, the
// utility role is the fallback — and an agent-bound utility cannot serve
// the pass, which needs the harness tool surface, so the fallback refuses
// explicitly instead of handing the room an empty provider/model pair.
func TestResolveReviewModel(t *testing.T) {
	engineWith := func(t *testing.T, body string) *engine {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return &engine{configStore: repoconfig.NewLocal(), configPath: path}
	}

	provider, model, err := engineWith(t, `{"models":{"utility":{"provider":"or","model":"m"}}}`).resolveReviewModel(t.Context())
	if err != nil || provider != "or" || model != "m" {
		t.Fatalf("utility provider fallback = (%q, %q, %v)", provider, model, err)
	}

	provider, model, err = engineWith(t, `{"skills":{"review":{"model":{"provider":"or","model":"r"}}},"models":{"utility":{"agent":"claude"}}}`).resolveReviewModel(t.Context())
	if err != nil || provider != "or" || model != "r" {
		t.Fatalf("skills.review.model must win over an agent-bound utility = (%q, %q, %v)", provider, model, err)
	}

	_, _, err = engineWith(t, `{"models":{"utility":{"agent":"claude"}}}`).resolveReviewModel(t.Context())
	if err == nil || !strings.Contains(err.Error(), `models.utility names agent "claude"`) ||
		!strings.Contains(err.Error(), "cannot serve the review pass") || !strings.Contains(err.Error(), "skills.review.model") {
		t.Fatalf("agent-bound utility fallback err = %v, want the explicit refusal", err)
	}
}
