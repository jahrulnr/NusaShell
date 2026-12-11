package modelpreset

import (
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

var presetIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// The presets are app knowledge the Utility card and the provider dialog
// share; these tests lock the invariants both sides rely on, not the list's
// length.
func TestPresetIDsAreSlugUniqueAndDescribed(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range List() {
		if !presetIDPattern.MatchString(p.ID) {
			t.Fatalf("preset id %q is not a slug", p.ID)
		}
		if seen[p.ID] {
			t.Fatalf("preset id %q listed twice", p.ID)
		}
		seen[p.ID] = true
		if strings.TrimSpace(p.Title) == "" {
			t.Fatalf("preset %q has no title", p.ID)
		}
		if strings.TrimSpace(p.Why) == "" {
			t.Fatalf("preset %q has no reason", p.ID)
		}
		// A preset must never promise a quota the provider does not give.
		// The one allowed mention is a disclaimer — "rate-limited, not
		// unlimited" — so the negated form is scrubbed before the check.
		lower := strings.ToLower(p.Why)
		scrubbed := strings.ReplaceAll(lower, "not unlimited", "")
		for _, claim := range []string{"unlimited", "gratis tanpa batas"} {
			if strings.Contains(scrubbed, claim) {
				t.Fatalf("preset %q claims %q", p.ID, claim)
			}
		}
	}
}

func TestNonCustomPresetsNameARealEndpointAndStyle(t *testing.T) {
	for _, p := range List() {
		if _, ok := enum.ParseStyle(string(p.Style)); !ok {
			t.Fatalf("preset %q style %q does not parse", p.ID, p.Style)
		}
		if p.Custom {
			continue
		}
		u, err := url.Parse(p.Endpoint)
		if err != nil || !u.IsAbs() || u.Hostname() == "" {
			t.Fatalf("preset %q endpoint %q is not an absolute URL with a host", p.ID, p.Endpoint)
		}
		if u.Scheme != "https" && u.Scheme != "http" {
			t.Fatalf("preset %q endpoint scheme %q is not http(s)", p.ID, u.Scheme)
		}
	}
}

func TestCustomPresetNamesNoEndpointButKeepsAStyle(t *testing.T) {
	custom := 0
	for _, p := range List() {
		if !p.Custom {
			continue
		}
		custom++
		if p.Endpoint != "" {
			t.Fatalf("custom preset %q names endpoint %q — it must open the empty form", p.ID, p.Endpoint)
		}
		if _, ok := enum.ParseStyle(string(p.Style)); !ok {
			t.Fatalf("custom preset %q style %q does not parse — the dialog needs a default", p.ID, p.Style)
		}
	}
	if custom == 0 {
		t.Fatal("no custom preset — the open form entry is missing")
	}
}

func TestLocalPresetsStayOnThisMachine(t *testing.T) {
	for _, p := range List() {
		if !p.Local {
			continue
		}
		u, err := url.Parse(p.Endpoint)
		if err != nil {
			t.Fatalf("local preset %q endpoint does not parse: %v", p.ID, err)
		}
		host := u.Hostname()
		if host != "localhost" && host != "127.0.0.1" {
			t.Fatalf("local preset %q points at %q — nothing may leave the machine", p.ID, host)
		}
		if p.NeedsKey {
			t.Fatalf("local preset %q asks for a key — a local server needs none", p.ID)
		}
	}
}

// A preset names a connection, never a model: a model id or a per-model
// action inside Title, Why, or Endpoint would be a claim about somebody
// else's catalog this build cannot check.
func TestPresetsNameNoModel(t *testing.T) {
	for _, p := range List() {
		for _, field := range []struct{ name, value string }{
			{"title", p.Title}, {"why", p.Why}, {"endpoint", p.Endpoint},
		} {
			if strings.Contains(field.value, "/models/") || strings.Contains(field.value, ":generateContent") {
				t.Fatalf("preset %q %s %q names a model or action — presets name connections only", p.ID, field.name, field.value)
			}
		}
	}
}
