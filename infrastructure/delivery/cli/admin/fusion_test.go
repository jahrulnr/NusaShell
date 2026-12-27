package admin

import (
	"encoding/json"
	"strings"
	"testing"

	appfusion "github.com/jahrulnr/nusashell/application/fusion"
)

func runFusion(args ...string) (int, string, string) {
	var out, errs strings.Builder
	code := Fusion(args, strings.NewReader(""), &out, &errs)
	return code, out.String(), errs.String()
}

func showFusion(t *testing.T, ref string) appfusion.View {
	t.Helper()
	code, out, errs := runFusion("show", ref, "--json")
	if code != 0 {
		t.Fatalf("show %s: code=%d stderr=%q", ref, code, errs)
	}
	var v appfusion.View
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("show %s JSON: %v\n%s", ref, err, out)
	}
	return v
}

func createFusion(t *testing.T, args ...string) appfusion.View {
	t.Helper()
	code, out, errs := runFusion(append([]string{"create"}, args...)...)
	if code != 0 {
		t.Fatalf("create %v: code=%d stderr=%q", args, code, errs)
	}
	line := strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	if !strings.HasPrefix(line, "fusion ") || !strings.HasSuffix(line, " created") {
		t.Fatalf("create output = %q", out)
	}
	id := strings.TrimSuffix(strings.TrimPrefix(line, "fusion "), " created")
	return showFusion(t, id)
}

func listFusions(t *testing.T) []appfusion.View {
	t.Helper()
	code, out, errs := runFusion("list", "--json")
	if code != 0 {
		t.Fatalf("list: code=%d stderr=%q", code, errs)
	}
	var views []appfusion.View
	if err := json.Unmarshal([]byte(out), &views); err != nil {
		t.Fatalf("list JSON: %v\n%s", err, out)
	}
	return views
}

// The full CRUD path through the real CLI: an agent lead with session
// options and a provider sidekick with an effort round-trip through
// local storage, and every render — JSON, human show, human list —
// names the same pair.
func TestFusionCreateListShow(t *testing.T) {
	storeSandbox(t, "fusion-cli-")
	created := createFusion(t, "--name", "Lead + Sidekick", "--description", "pairs them",
		"--lead-agent", "claude", "--lead-model", "opus", "--lead-option", "mode=plan",
		"--sidekick-provider", "gw", "--sidekick-model", "m1", "--sidekick-effort", "high")

	if created.Lead.AgentID != "claude" || created.Lead.ModelID != "opus" ||
		len(created.Lead.Options) != 1 || created.Lead.Options[0].ID != "mode" ||
		created.Lead.Options[0].Value != "plan" {
		t.Fatalf("lead view = %+v", created.Lead)
	}
	if created.Sidekick.ProviderID != "gw" || created.Sidekick.ModelID != "m1" ||
		created.Sidekick.Effort != "high" {
		t.Fatalf("sidekick view = %+v", created.Sidekick)
	}

	// Human show renders the bindings and the runtime-specific settings.
	code, out, errs := runFusion("show", created.ID)
	if code != 0 {
		t.Fatalf("show: code=%d stderr=%q", code, errs)
	}
	for _, want := range []string{"agent:claude/opus", "gw/m1", "mode=plan", "sidekick effort:"} {
		if !strings.Contains(out, want) {
			t.Fatalf("show output missing %q:\n%s", want, out)
		}
	}

	// List carries the same pair in both renderings.
	code, out, _ = runFusion("list")
	if code != 0 {
		t.Fatalf("list: code=%d", code)
	}
	for _, want := range []string{created.ID, "Lead + Sidekick", "agent:claude/opus", "gw/m1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list output missing %q:\n%s", want, out)
		}
	}
	found := false
	for _, v := range listFusions(t) {
		if v.ID == created.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("created fusion %s missing from list --json", created.ID)
	}
}

// Edit overlays only the flags given: the named side's fields move, the
// other side and the unnamed fields stay as stored.
func TestFusionEditChangesOnlyGivenFields(t *testing.T) {
	storeSandbox(t, "fusion-cli-")
	created := createFusion(t, "--name", "Pair", "--description", "d",
		"--lead-agent", "claude", "--lead-model", "opus", "--lead-option", "mode=plan",
		"--sidekick-provider", "gw", "--sidekick-model", "m1", "--sidekick-effort", "high")

	code, _, errs := runFusion("edit", created.ID, "--lead-model", "opus-4", "--sidekick-effort", "low")
	if code != 0 {
		t.Fatalf("edit: code=%d stderr=%q", code, errs)
	}
	after := showFusion(t, created.ID)
	if after.Lead.ModelID != "opus-4" || after.Sidekick.Effort != "low" {
		t.Fatalf("edited fields = lead %+v sidekick %+v", after.Lead, after.Sidekick)
	}
	if after.Lead.AgentID != "claude" || len(after.Lead.Options) != 1 ||
		after.Sidekick.ProviderID != "gw" || after.Sidekick.ModelID != "m1" ||
		after.Name != "Pair" || after.Description != "d" {
		t.Fatalf("edit moved more than the named flags: %+v", after)
	}
}

// An empty --*-option= clears that side's whole option list — the only
// way to empty it, since an omitted flag keeps the stored picks. The
// rest of the side and the other side stay as stored.
func TestFusionEditEmptyOptionClearsTheList(t *testing.T) {
	storeSandbox(t, "fusion-cli-")
	created := createFusion(t, "--name", "Pair", "--lead-agent", "claude",
		"--lead-model", "opus", "--lead-option", "mode=plan", "--lead-option", "effort=high",
		"--sidekick-provider", "gw", "--sidekick-model", "m1")

	code, _, errs := runFusion("edit", created.ID, "--lead-option=")
	if code != 0 {
		t.Fatalf("edit: code=%d stderr=%q", code, errs)
	}
	after := showFusion(t, created.ID)
	if len(after.Lead.Options) != 0 {
		t.Fatalf("lead options = %+v, want cleared", after.Lead.Options)
	}
	if after.Lead.AgentID != "claude" || after.Lead.ModelID != "opus" ||
		after.Sidekick.ProviderID != "gw" || after.Sidekick.ModelID != "m1" {
		t.Fatalf("edit moved more than the option list: %+v", after)
	}

	// Ordering is natural for a repeatable flag: a clear followed by a
	// pick leaves exactly that pick.
	code, _, errs = runFusion("edit", created.ID, "--lead-option=", "--lead-option", "mode=plan")
	if code != 0 {
		t.Fatalf("edit reorder: code=%d stderr=%q", code, errs)
	}
	after = showFusion(t, created.ID)
	if len(after.Lead.Options) != 1 || after.Lead.Options[0].ID != "mode" {
		t.Fatalf("lead options = %+v, want [mode=plan]", after.Lead.Options)
	}
}

// Clearing the options is also what makes an agent→provider runtime
// switch possible through edit: the stored agent id, options, and the
// new provider ids land in one write the domain accepts.
func TestFusionEditSwitchesRuntimeKind(t *testing.T) {
	storeSandbox(t, "fusion-cli-")
	created := createFusion(t, "--name", "Switch", "--lead-agent", "claude",
		"--lead-model", "opus", "--lead-option", "mode=plan",
		"--sidekick-provider", "gw", "--sidekick-model", "m1")

	code, _, errs := runFusion("edit", created.ID,
		"--lead-agent=", "--lead-provider", "gw2", "--lead-model", "m2", "--lead-option=")
	if code != 0 {
		t.Fatalf("runtime switch: code=%d stderr=%q", code, errs)
	}
	after := showFusion(t, created.ID)
	if after.Lead.AgentID != "" || after.Lead.ProviderID != "gw2" ||
		after.Lead.ModelID != "m2" || len(after.Lead.Options) != 0 {
		t.Fatalf("lead after switch = %+v, want provider gw2/m2 no options", after.Lead)
	}
	if after.Sidekick.ProviderID != "gw" || after.Sidekick.ModelID != "m1" {
		t.Fatalf("sidekick moved: %+v", after.Sidekick)
	}
}

// Delete is definition-only: it refuses without --yes, and its confirmation
// says what the rooms on it do from the next turn.
func TestFusionDeleteNeedsYesAndSaysDefinitionOnly(t *testing.T) {
	storeSandbox(t, "fusion-cli-")
	created := createFusion(t, "--name", "Doomed", "--lead-agent", "a",
		"--sidekick-provider", "p", "--sidekick-model", "m")

	code, _, errs := runFusion("delete", created.ID)
	if code != 2 || !strings.Contains(errs, "--yes") {
		t.Fatalf("delete without --yes: code=%d stderr=%q", code, errs)
	}
	if v := showFusion(t, created.ID); v.ID != created.ID {
		t.Fatalf("fusion vanished on a refused delete: %+v", v)
	}

	code, out, errs := runFusion("delete", created.ID, "--yes")
	if code != 0 {
		t.Fatalf("delete --yes: code=%d stderr=%q", code, errs)
	}
	if !strings.Contains(out, "only the definition was removed — a room on it runs on its lead alone from the next turn; its sidekick leaves the thread list then and stays available for that lead to read or export for 24 hours before cleanup") {
		t.Fatalf("delete output = %q", out)
	}
	for _, v := range listFusions(t) {
		if v.ID == created.ID {
			t.Fatalf("fusion %s still listed after delete", created.ID)
		}
	}
}

// --updated-at is edit's concurrency token; create refuses it before
// storage opens, so nothing is stored.
func TestFusionCreateRejectsUpdatedAt(t *testing.T) {
	storeSandbox(t, "fusion-cli-")
	code, out, errs := runFusion("create", "--name", "Dated",
		"--lead-agent", "a", "--sidekick-provider", "p", "--sidekick-model", "m",
		"--updated-at", "2025-01-01T00:00:00Z")
	if code != 2 || !strings.Contains(errs, CLIName+": fusion create does not take --updated-at") {
		t.Fatalf("create --updated-at: code=%d stdout=%q stderr=%q", code, out, errs)
	}
	if out != "" {
		t.Fatalf("rejected create printed %q", out)
	}
	for _, v := range listFusions(t) {
		if v.Name == "Dated" {
			t.Fatalf("rejected create stored %s", v.ID)
		}
	}
}

// The domain's rules surface through the CLI unchanged: a side that names
// an agent and a provider together is a 400, and an edit based on a stale
// version is a 409.
func TestFusionDomainErrorsReachTheOperator(t *testing.T) {
	storeSandbox(t, "fusion-cli-")
	code, _, errs := runFusion("create", "--name", "Mixed",
		"--lead-agent", "a", "--lead-provider", "p",
		"--sidekick-provider", "gw", "--sidekick-model", "m")
	if code != 1 || !strings.Contains(errs, "error 400") {
		t.Fatalf("mixed side: code=%d stderr=%q", code, errs)
	}

	created := createFusion(t, "--name", "Versioned", "--lead-agent", "a",
		"--sidekick-provider", "gw", "--sidekick-model", "m")
	code, _, errs = runFusion("edit", created.ID, "--name", "Renamed",
		"--updated-at", "2000-01-01T00:00:00Z")
	if code != 1 || !strings.Contains(errs, "error 409") {
		t.Fatalf("stale edit: code=%d stderr=%q", code, errs)
	}
	if v := showFusion(t, created.ID); v.Name != "Versioned" {
		t.Fatalf("stale edit moved the fusion: %+v", v)
	}
}

// Help states the one-level pairing rule and that these commands manage
// definitions, never rooms.
func TestFusionUsage(t *testing.T) {
	var out, errs strings.Builder
	code := Fusion(nil, strings.NewReader(""), &out, &errs)
	if code != 2 || !strings.Contains(errs.String(), "usage: "+CLIName+" fusion") {
		t.Fatalf("nil args: code=%d errs=%q", code, errs.String())
	}
	out.Reset()
	code = Fusion([]string{"--help"}, strings.NewReader(""), &out, &errs)
	if code != 0 {
		t.Fatalf("--help: code=%d errs=%q", code, errs.String())
	}
	text := out.String()
	for _, want := range []string{"ErrSidekickLeads", "sidekick thread cannot lead a fusion",
		"definitions only", "no room is created", "--lead-option=/--sidekick-option= to clear"} {
		if !strings.Contains(text, want) {
			t.Fatalf("help missing %q:\n%s", want, text)
		}
	}
	code, _, errs2 := runFusion("bogus")
	if code != 2 || !strings.Contains(errs2, `unknown fusion command "bogus"`) {
		t.Fatalf("bogus: code=%d errs=%q", code, errs2)
	}
}
