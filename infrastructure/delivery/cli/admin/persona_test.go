package admin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	apppersona "github.com/jahrulnr/nusashell/application/persona"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// storeSandbox gives a CLI command an isolated HOME + config + storage
// dir, the way personaSandbox did for personas — shared by every offline
// admin command's tests.
func storeSandbox(t *testing.T, prefix string) {
	t.Helper()
	base, err := os.MkdirTemp("/var/tmp", prefix)
	if err != nil {
		t.Skipf("certified /var/tmp is unavailable: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	home := filepath.Join(base, "home")
	storage := filepath.Join(base, "storage")
	configPath := filepath.Join(base, "config.json")
	for _, dir := range []string{home, storage} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.NewConfig()
	cfg.Storage.Dir = storage
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CONFIG_PATH", configPath)
}

func runPersona(args ...string) (int, string, string) {
	var out, errs strings.Builder
	code := Persona(args, strings.NewReader(""), &out, &errs)
	return code, out.String(), errs.String()
}

func showPersona(t *testing.T, ref string) apppersona.View {
	t.Helper()
	code, out, errs := runPersona("show", ref, "--json")
	if code != 0 {
		t.Fatalf("show %s: code=%d stderr=%q", ref, code, errs)
	}
	var v apppersona.View
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("show %s JSON: %v\n%s", ref, err, out)
	}
	return v
}

func createPersona(t *testing.T, args ...string) apppersona.View {
	t.Helper()
	code, out, errs := runPersona(append([]string{"create"}, args...)...)
	if code != 0 {
		t.Fatalf("create %v: code=%d stderr=%q", args, code, errs)
	}
	if !strings.HasPrefix(out, "persona persona_") {
		t.Fatalf("create output = %q", out)
	}
	line := strings.TrimSpace(out)
	id := strings.TrimSuffix(strings.TrimPrefix(line, "persona "), " created")
	return showPersona(t, id)
}

func listPersonas(t *testing.T) []apppersona.View {
	t.Helper()
	code, out, errs := runPersona("list", "--json")
	if code != 0 {
		t.Fatalf("list: code=%d stderr=%q", code, errs)
	}
	var views []apppersona.View
	if err := json.Unmarshal([]byte(out), &views); err != nil {
		t.Fatalf("list JSON: %v\n%s", err, out)
	}
	return views
}

func TestPersonaCreateListShow(t *testing.T) {
	storeSandbox(t, "persona-cli-")
	created := createPersona(t, "--name", "Release Scribe", "--description", "writes release notes",
		"--instructions", "Keep notes short.", "--provider", "gw", "--model", "m1")

	found := false
	for _, v := range listPersonas(t) {
		if v.ID == created.ID {
			found = true
			if v.Name != "Release Scribe" || v.ProviderID != "gw" || v.ModelID != "m1" {
				t.Fatalf("listed view = %+v", v)
			}
		}
	}
	if !found {
		t.Fatalf("created persona %s missing from list", created.ID)
	}

	// The name resolves to the same id, case-insensitively.
	byName := showPersona(t, "release scribe")
	if byName.ID != created.ID {
		t.Fatalf("show by name id = %q, want %q", byName.ID, created.ID)
	}

	code, _, errs := runPersona("show", "ghost", "--json")
	if code != 1 || !strings.Contains(errs, `no persona named "ghost"`) {
		t.Fatalf("show ghost: code=%d stderr=%q", code, errs)
	}
}

func TestPersonaEditChangesOnlyGivenFields(t *testing.T) {
	storeSandbox(t, "persona-cli-")
	before := createPersona(t, "--name", "Editor", "--description", "old",
		"--instructions", "body", "--provider", "gw", "--model", "m1", "--effort", "high")

	code, _, errs := runPersona("edit", before.ID, "--description", "new")
	if code != 0 {
		t.Fatalf("edit: code=%d stderr=%q", code, errs)
	}
	after := showPersona(t, before.ID)
	if after.Description != "new" {
		t.Fatalf("description = %q", after.Description)
	}
	strip := func(v apppersona.View) apppersona.View {
		v.Description = ""
		v.UpdatedAt = time.Time{}
		return v
	}
	want, _ := json.Marshal(strip(before))
	got, _ := json.Marshal(strip(after))
	if string(want) != string(got) {
		t.Fatalf("edit moved more than description/updatedAt:\nbefore %s\nafter  %s", want, got)
	}
}

func TestPersonaDeleteRequiresYes(t *testing.T) {
	storeSandbox(t, "persona-cli-")
	created := createPersona(t, "--name", "Doomed", "--description", "x")

	code, _, errs := runPersona("delete", created.ID)
	if code != 2 || !strings.Contains(errs, "--yes") {
		t.Fatalf("delete without --yes: code=%d stderr=%q", code, errs)
	}
	present := false
	for _, v := range listPersonas(t) {
		if v.ID == created.ID {
			present = true
		}
	}
	if !present {
		t.Fatalf("persona %s vanished on a refused delete", created.ID)
	}

	code, _, errs = runPersona("delete", created.ID, "--yes")
	if code != 0 {
		t.Fatalf("delete --yes: code=%d stderr=%q", code, errs)
	}
	for _, v := range listPersonas(t) {
		if v.ID == created.ID {
			t.Fatalf("persona %s still listed after delete", created.ID)
		}
	}
}

func TestPersonaRefusesAgentAndProvider(t *testing.T) {
	storeSandbox(t, "persona-cli-")
	code, _, errs := runPersona("create", "--name", "X", "--agent", "a", "--provider", "p", "--model", "m")
	if code != 1 {
		t.Fatalf("code=%d stderr=%q", code, errs)
	}
	if !strings.Contains(errs, "a persona suggests an agent or a provider, not both") {
		t.Fatalf("stderr = %q", errs)
	}
}

func TestPersonaEditStaleUpdatedAt(t *testing.T) {
	storeSandbox(t, "persona-cli-")
	created := createPersona(t, "--name", "Stale", "--description", "x")
	code, _, errs := runPersona("edit", created.ID, "--description", "y", "--updated-at", "2000-01-01T00:00:00Z")
	if code != 1 {
		t.Fatalf("code=%d stderr=%q", code, errs)
	}
	if !strings.Contains(errs, "the persona was changed elsewhere") {
		t.Fatalf("stderr = %q", errs)
	}
}

func TestPersonaResetRestoresBuiltin(t *testing.T) {
	storeSandbox(t, "persona-cli-")
	before := showPersona(t, "default")
	code, _, errs := runPersona("edit", "default", "--description", "rewritten")
	if code != 0 {
		t.Fatalf("edit default: code=%d stderr=%q", code, errs)
	}
	if got := showPersona(t, "default"); !got.Modified {
		t.Fatalf("edited builtin not marked modified: %+v", got)
	}
	code, _, errs = runPersona("reset", "default")
	if code != 0 {
		t.Fatalf("reset default: code=%d stderr=%q", code, errs)
	}
	after := showPersona(t, "default")
	want, _ := json.Marshal(before)
	got, _ := json.Marshal(after)
	if string(want) != string(got) {
		t.Fatalf("reset did not restore the shipped view:\nbefore %s\nafter  %s", want, got)
	}
}

// personaModel's binding shape is what `show` prints: an agent suggestion
// renders agent:<id>[/<model>], a provider one <provider>/<model>, and no
// binding an em dash. The kind comes from the domain's binding derivation,
// not from testing the agent id for emptiness.
// seedAgentCatalog writes the negotiated catalog openPersonas reads for the
// create-time model check: <storage>/agents/<id>.catalog.json.
func seedAgentCatalog(t *testing.T, agentID string, cat drepo.AgentCatalog) {
	t.Helper()
	cfg, _, err := LoadConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cfg.Storage.Dir, "agents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(cat)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, agentID+".catalog.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPersonaShowRendersSuggestedBinding(t *testing.T) {
	storeSandbox(t, "persona-cli-")
	seedAgentCatalog(t, "claude", drepo.AgentCatalog{
		ModelsReported: true,
		Models:         []dservice.AgentModel{{ID: "opus", Name: "opus"}},
	})

	agent := createPersona(t, "--name", "Agent Scribe", "--agent", "claude", "--model", "opus")
	code, out, errs := runPersona("show", agent.ID)
	if code != 0 {
		t.Fatalf("show agent persona: code=%d stderr=%q", code, errs)
	}
	if !strings.Contains(out, "model:") || !strings.Contains(out, "agent:claude/opus") {
		t.Fatalf("agent binding render = %q", out)
	}

	prov := createPersona(t, "--name", "Provider Scribe", "--provider", "gw", "--model", "m1")
	code, out, errs = runPersona("show", prov.ID)
	if code != 0 {
		t.Fatalf("show provider persona: code=%d stderr=%q", code, errs)
	}
	if !strings.Contains(out, "model:") || !strings.Contains(out, "gw/m1") {
		t.Fatalf("provider binding render = %q", out)
	}

	plain := createPersona(t, "--name", "Plain Scribe", "--description", "x")
	code, out, errs = runPersona("show", plain.ID)
	if code != 0 {
		t.Fatalf("show plain persona: code=%d stderr=%q", code, errs)
	}
	if !strings.Contains(out, "model:") || !strings.Contains(out, "—") {
		t.Fatalf("unbound render = %q", out)
	}
}

func TestPersonaUsage(t *testing.T) {
	var out, errs strings.Builder
	code := Persona(nil, strings.NewReader(""), &out, &errs)
	if code != 2 || !strings.Contains(errs.String(), "usage: "+CLIName+" persona") {
		t.Fatalf("nil args: code=%d errs=%q", code, errs.String())
	}
	code, _, errs2 := runPersona("bogus")
	if code != 2 || !strings.Contains(errs2, `unknown persona command "bogus"`) {
		t.Fatalf("bogus: code=%d errs=%q", code, errs2)
	}
	out.Reset()
	code = Persona([]string{"--help"}, strings.NewReader(""), &out, &errs)
	if code != 0 || !strings.Contains(out.String(), "usage: "+CLIName+" persona") {
		t.Fatalf("--help: code=%d out=%q", code, out.String())
	}
}

// A bracketed agent model id carries no session picks for the options check
// — the runtime resolves split and member ids itself (#285 design B) — so
// only the explicit option list is validated, for bracketed and plain model
// ids alike.
func TestPersonaOptionsTargetsValidateExplicitOptionsOnly(t *testing.T) {
	in := apppersona.Input{
		AgentID:      "claude",
		ModelID:      "claude-opus-5-5[context=300k,effort=max,fast=true]",
		AgentOptions: valueobject.ConfigSelections{{ID: "mode", Value: "plan"}},
	}
	targets := personaOptionsTargets(in, true)
	if len(targets) != 1 {
		t.Fatalf("targets = %d, want 1", len(targets))
	}
	got := targets[0].agent
	if len(got) != 1 || got[0].ID != "mode" || got[0].Value != "plan" {
		t.Fatalf("validated picks = %v, want only the explicit mode=plan", got)
	}

	in.ModelID = "claude-opus-5-5"
	targets = personaOptionsTargets(in, true)
	if len(targets) != 1 || len(targets[0].agent) != 1 || targets[0].agent[0].ID != "mode" {
		t.Fatalf("plain id targets = %+v", targets)
	}
}

// learnedStyle round-trips through create and edit; a builtin reset
// restores the shipped value — true for default, false for the rest.
func TestPersonaLearnedStyleFlag(t *testing.T) {
	storeSandbox(t, "persona-cli-")

	created := createPersona(t, "--name", "Style Scribe", "--learned-style")
	if !created.LearnedStyle {
		t.Fatalf("create --learned-style view = %+v", created)
	}
	code, _, errs := runPersona("edit", created.ID, "--no-learned-style")
	if code != 0 {
		t.Fatalf("edit --no-learned-style: code=%d stderr=%q", code, errs)
	}
	if got := showPersona(t, created.ID); got.LearnedStyle {
		t.Fatalf("edit --no-learned-style kept the flag: %+v", got)
	}
	code, _, errs = runPersona("edit", created.ID, "--learned-style", "--no-learned-style")
	if code != 2 || !strings.Contains(errs, "mutually exclusive") {
		t.Fatalf("both flags: code=%d stderr=%q", code, errs)
	}

	// Owner-created personas default to off.
	plain := createPersona(t, "--name", "Plain", "--description", "x")
	if plain.LearnedStyle {
		t.Fatalf("create without the flag defaulted on: %+v", plain)
	}

	// The shipped default opts in; editing it off and resetting restores.
	def := showPersona(t, "default")
	if !def.LearnedStyle {
		t.Fatalf("shipped default learnedStyle = false, want true: %+v", def)
	}
	if code, _, errs := runPersona("edit", "default", "--no-learned-style"); code != 0 {
		t.Fatalf("edit default --no-learned-style: code=%d stderr=%q", code, errs)
	}
	if got := showPersona(t, "default"); got.LearnedStyle {
		t.Fatal("edit --no-learned-style did not land on the builtin")
	}
	if code, _, errs := runPersona("reset", "default"); code != 0 {
		t.Fatalf("reset default: code=%d stderr=%q", code, errs)
	}
	if got := showPersona(t, "default"); !got.LearnedStyle {
		t.Fatal("reset did not restore the shipped learnedStyle")
	}
}
