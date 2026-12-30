package admin

import (
	"encoding/json"
	"net/http/httptest"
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
	if !strings.Contains(out, "only the definition was removed — a room on it runs on its lead alone from the next turn; its sidekick and critic threads leave the thread list then and stay available for that lead to read or export for 24 hours before cleanup") {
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
	for _, want := range []string{"ErrSideLeads", "sidekick thread cannot lead a fusion",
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

// Critic flags: create sets the optional reviewer; list and show render it;
// edit keeps an unmentioned critic, moves it when named, and --no-critic
// removes it. The critic may repeat the sidekick's model.
func TestFusionCriticFlags(t *testing.T) {
	storeSandbox(t, "fusion-cli-")
	created := createFusion(t, "--name", "With critic", "--lead-agent", "claude",
		"--sidekick-provider", "gw", "--sidekick-model", "m1",
		"--critic-provider", "gw", "--critic-model", "m1", "--critic-effort", "high")
	if created.Critic == nil || created.Critic.ProviderID != "gw" || created.Critic.ModelID != "m1" || created.Critic.Effort != "high" {
		t.Fatalf("critic = %+v, want the sidekick's own model at effort high", created.Critic)
	}
	code, out, errs := runFusion("show", created.ID)
	if code != 0 {
		t.Fatalf("show: code=%d stderr=%q", code, errs)
	}
	for _, want := range []string{"critic:", "gw/m1", "critic effort:", "high"} {
		if !strings.Contains(out, want) {
			t.Fatalf("show output missing %q:\n%s", want, out)
		}
	}
	// An agent critic renders its options too.
	agentCritic := createFusion(t, "--name", "Agent critic", "--lead-agent", "claude",
		"--sidekick-provider", "gw", "--sidekick-model", "m1",
		"--critic-agent", "claude", "--critic-model", "sonnet", "--critic-option", "mode=plan")
	if agentCritic.Critic == nil || agentCritic.Critic.AgentID != "claude" || len(agentCritic.Critic.Options) != 1 {
		t.Fatalf("agent critic = %+v", agentCritic.Critic)
	}
	_, out, _ = runFusion("show", agentCritic.ID)
	for _, want := range []string{"critic:", "agent:claude/sonnet", "critic options:", "mode=plan"} {
		if !strings.Contains(out, want) {
			t.Fatalf("show agent critic missing %q:\n%s", want, out)
		}
	}

	// List carries the CRITIC column; a fusion without one shows a dash and
	// its show prints no critic lines at all.
	plain := createFusion(t, "--name", "Plain pair", "--lead-agent", "claude",
		"--sidekick-provider", "gw", "--sidekick-model", "m1")
	code, out, errs = runFusion("list")
	if code != 0 {
		t.Fatalf("list: code=%d stderr=%q", code, errs)
	}
	header := strings.SplitN(out, "\n", 2)[0]
	if !strings.Contains(header, "CRITIC") {
		t.Fatalf("list header = %q, want a CRITIC column", header)
	}
	var row string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, plain.ID) {
			row = line
		}
	}
	if row == "" || !strings.Contains(row, "—") {
		t.Fatalf("row for a fusion without a critic = %q, want a dash", row)
	}
	_, out, _ = runFusion("show", plain.ID)
	if strings.Contains(out, "critic") {
		t.Fatalf("a fusion without a critic printed critic lines:\n%s", out)
	}

	// Edit not mentioning the critic keeps it; naming a flag moves it.
	code, _, errs = runFusion("edit", created.ID, "--name", "Renamed")
	if code != 0 {
		t.Fatalf("edit: code=%d stderr=%q", code, errs)
	}
	after := showFusion(t, created.ID)
	if after.Critic == nil || after.Critic.ProviderID != "gw" || after.Critic.Effort != "high" {
		t.Fatalf("an edit not mentioning the critic moved it: %+v", after.Critic)
	}
	code, _, errs = runFusion("edit", created.ID, "--critic-effort", "low")
	if code != 0 {
		t.Fatalf("edit critic effort: code=%d stderr=%q", code, errs)
	}
	after = showFusion(t, created.ID)
	if after.Critic == nil || after.Critic.Effort != "low" || after.Critic.ModelID != "m1" {
		t.Fatalf("critic after effort edit = %+v", after.Critic)
	}

	// --no-critic clears the side; combining it with another critic flag or
	// passing it to create is a usage error before storage.
	code, _, errs = runFusion("edit", created.ID, "--no-critic", "--critic-model", "m2")
	if code != 2 || !strings.Contains(errs, "--no-critic") {
		t.Fatalf("--no-critic with another flag: code=%d stderr=%q", code, errs)
	}
	if v := showFusion(t, created.ID); v.Critic == nil {
		t.Fatal("the refused edit cleared the critic")
	}
	code, _, _ = runFusion("create", "--name", "Nope", "--lead-agent", "claude", "--sidekick-provider", "gw", "--sidekick-model", "m1", "--no-critic")
	if code != 2 {
		t.Fatalf("create --no-critic: code=%d, want the unknown-flag exit 2", code)
	}
	code, _, errs = runFusion("edit", created.ID, "--no-critic")
	if code != 0 {
		t.Fatalf("--no-critic: code=%d stderr=%q", code, errs)
	}
	if v := showFusion(t, created.ID); v.Critic != nil {
		t.Fatalf("--no-critic left %+v", v.Critic)
	}

	// Usage names the critic rule and the flag.
	var usage strings.Builder
	code = Fusion([]string{"--help"}, strings.NewReader(""), &usage, &strings.Builder{})
	if code != 0 {
		t.Fatalf("--help: code=%d", code)
	}
	for _, want := range []string{"The critic is optional: it reviews the lead's plan and the finished change, and reports. --no-critic removes it (edit only).", "--critic-agent", "--critic-room new|reuse"} {
		if !strings.Contains(usage.String(), want) {
			t.Fatalf("usage missing %q:\n%s", want, usage.String())
		}
	}
}

// --critic-room sets what the critic keeps between reviews: create stores
// it, show and create print it beside the critic, an edit that does not
// name it carries the stored value (the app's apply would default an
// absent field to "new"), and an unknown value or a --no-critic pairing
// is a usage error before storage opens.
func TestFusionCriticRoomFlag(t *testing.T) {
	storeSandbox(t, "fusion-cli-")
	created := createFusion(t, "--name", "Rooms", "--lead-agent", "claude",
		"--sidekick-provider", "gw", "--sidekick-model", "m1",
		"--critic-provider", "gw", "--critic-model", "m1", "--critic-room", "reuse")
	if created.CriticRoom != "reuse" {
		t.Fatalf("criticRoom = %q, want reuse", created.CriticRoom)
	}
	code, out, errs := runFusion("show", created.ID)
	if code != 0 {
		t.Fatalf("show: code=%d stderr=%q", code, errs)
	}
	if !strings.Contains(out, "critic room:") || !strings.Contains(out, "reuse") {
		t.Fatalf("show missing the critic room line:\n%s", out)
	}

	// An edit naming no critic flag keeps the stored room; naming one moves it.
	code, _, errs = runFusion("edit", created.ID, "--name", "Renamed")
	if code != 0 {
		t.Fatalf("edit: code=%d stderr=%q", code, errs)
	}
	if after := showFusion(t, created.ID); after.CriticRoom != "reuse" {
		t.Fatalf("an edit not naming --critic-room reset it to %q", after.CriticRoom)
	}
	code, _, errs = runFusion("edit", created.ID, "--critic-room", "new")
	if code != 0 {
		t.Fatalf("edit --critic-room: code=%d stderr=%q", code, errs)
	}
	if after := showFusion(t, created.ID); after.CriticRoom != "new" {
		t.Fatalf("criticRoom after edit = %q, want new", after.CriticRoom)
	}

	// The flag prints on create too, and only beside a critic.
	code, out, _ = runFusion("create", "--name", "Printed", "--lead-agent", "claude",
		"--sidekick-provider", "gw", "--sidekick-model", "m1",
		"--critic-provider", "gw", "--critic-model", "m1", "--critic-room", "reuse")
	if code != 0 {
		t.Fatalf("create: code=%d", code)
	}
	if !strings.Contains(out, "critic room:") || !strings.Contains(out, "reuse") {
		t.Fatalf("create output missing the critic room line:\n%s", out)
	}

	// An unknown value and a --no-critic pairing are usage errors before storage.
	code, _, errs = runFusion("create", "--name", "Bad", "--lead-agent", "claude",
		"--sidekick-provider", "gw", "--sidekick-model", "m1",
		"--critic-provider", "gw", "--critic-model", "m1", "--critic-room", "keep")
	if code != 2 || !strings.Contains(errs, "--critic-room") {
		t.Fatalf("unknown --critic-room: code=%d stderr=%q", code, errs)
	}
	code, _, errs = runFusion("edit", created.ID, "--no-critic", "--critic-room", "reuse")
	if code != 2 || !strings.Contains(errs, "--no-critic") {
		t.Fatalf("--no-critic with --critic-room: code=%d stderr=%q", code, errs)
	}
}

// The custom-option check covers the critic: an invalid critic option pick
// warns on a plain write and refuses under --require-options.
func TestFusionCriticOptionsAreChecked(t *testing.T) {
	f := newOptionsFakeServer()
	srv := httptest.NewServer(f)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	storeSandbox(t, "fusion-options-cli-")
	code, out, errs := runFusion("create", "--name", "Critic opts", "--lead-agent", "claude",
		"--sidekick-provider", "gw", "--sidekick-model", "m1",
		"--critic-agent", "claude", "--critic-option", "mode=weird", "--addr", addr)
	if code != 0 || !strings.HasPrefix(out, "fusion fusion_") {
		t.Fatalf("create: code=%d stdout=%q stderr=%q", code, out, errs)
	}
	if !strings.Contains(errs, "critic agent claude options warning") {
		t.Fatalf("warning = %q, want the critic agent checked", errs)
	}
	code, _, errs = runFusion("create", "--name", "Strict critic", "--lead-agent", "claude",
		"--sidekick-provider", "gw", "--sidekick-model", "m1",
		"--critic-agent", "claude", "--critic-option", "mode=weird", "--addr", addr, "--require-options")
	if code != 1 || !strings.Contains(errs, "critic agent claude") || !strings.Contains(errs, "write refused by --require-options") {
		t.Fatalf("strict create: code=%d stderr=%q", code, errs)
	}
}
