package admin

import (
	"encoding/json"
	"strings"
	"testing"

	appcombo "github.com/jahrulnr/nusashell/application/combo"
)

func runComboCLI(t *testing.T, want int, args ...string) (string, string) {
	t.Helper()
	var out, errs strings.Builder
	if code := Combo(args, &out, &errs); code != want {
		t.Fatalf("combo %v: code = %d, want %d; stderr = %q", args, code, want, errs.String())
	}
	return out.String(), errs.String()
}

func showCombo(t *testing.T, ref string) appcombo.View {
	t.Helper()
	out, _ := runComboCLI(t, 0, "show", ref, "--json")
	var v appcombo.View
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("show JSON: %v\n%s", err, out)
	}
	return v
}

// Members keep the order they are named in, and an effort or an option goes
// to the member before it.
func TestComboCreateEditDelete(t *testing.T) {
	storeSandbox(t, "combo-cli-")
	out, _ := runComboCLI(t, 0, "create", "--name", "Always answers", "--member", "gw/vendor/big", "--effort", "high",
		"--member", "agent:claude/opus", "--option", "mode=plan", "--member", "gw/small", "--no-options-check")
	if !strings.HasPrefix(out, "combo combo_") || !strings.HasSuffix(out, " created\n") {
		t.Fatalf("create output = %q", out)
	}
	v := showCombo(t, "always answers")
	if v.Mode != "ordered" || len(v.Members) != 3 {
		t.Fatalf("combo = %+v", v)
	}
	big, opus, small := v.Members[0], v.Members[1], v.Members[2]
	if big.ProviderID != "gw" || big.ModelID != "vendor/big" || big.Effort != "high" ||
		opus.AgentID != "claude" || opus.ModelID != "opus" || len(opus.Options) != 1 || opus.Options[0].Value != "plan" ||
		small.ModelID != "small" || small.Effort == "high" {
		t.Fatalf("members = %+v", v.Members)
	}

	runComboCLI(t, 0, "edit", v.ID, "--mode", "round_robin")
	if got := showCombo(t, v.ID); got.Mode != "round_robin" || got.Name != "Always answers" || len(got.Members) != 3 || got.Members[0].Effort != "high" {
		t.Fatalf("after a mode edit: %+v", got)
	}
	runComboCLI(t, 0, "edit", v.ID, "--member", "gw/small")
	if got := showCombo(t, v.ID); len(got.Members) != 1 || got.Members[0].ModelID != "small" {
		t.Fatalf("after a member edit: %+v", got)
	}
	_, errs := runComboCLI(t, 1, "edit", v.ID, "--name", "x", "--updated-at", "2020-01-01T00:00:00Z")
	if !strings.Contains(errs, "changed elsewhere") {
		t.Fatalf("a stale edit says %q", errs)
	}
	if out, _ := runComboCLI(t, 0, "list"); !strings.Contains(out, "Always answers") || !strings.Contains(out, "gw/small") {
		t.Fatalf("list = %q", out)
	}
	if out, _ := runComboCLI(t, 0, "show", v.ID); !strings.Contains(out, "missing_provider") {
		t.Fatalf("show does not say the provider is gone: %q", out)
	}

	runComboCLI(t, 2, "delete", v.ID)
	runComboCLI(t, 0, "delete", v.ID, "--yes")
	runComboCLI(t, 1, "show", v.ID)
}

// A combo a Settings role runs on is not deleted.
func TestComboDeleteRefusedWhileARoleUsesIt(t *testing.T) {
	storeSandbox(t, "combo-role-")
	out, _ := runComboCLI(t, 0, "create", "--name", "Chats", "--member", "gw/m")
	id := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(out), "combo "), " created")
	for _, kv := range [][2]string{{"models.chat.provider", "combo"}, {"models.chat.model", id}} {
		var cfgOut, cfgErr strings.Builder
		if code := Config([]string{"set", kv[0], kv[1]}, &cfgOut, &cfgErr); code != 0 {
			t.Fatalf("config set: %s", cfgErr.String())
		}
	}
	if _, errs := runComboCLI(t, 1, "delete", id, "--yes"); !strings.Contains(errs, "Chat channels") {
		t.Fatalf("delete says %q", errs)
	}
}

func TestComboUsageErrors(t *testing.T) {
	storeSandbox(t, "combo-usage-")
	for _, args := range [][]string{
		{},
		{"nope"},
		{"create", "--name", "x"},
		{"create", "--member", "gw/m"},
		{"create", "--name", "x", "--effort", "high", "--member", "gw/m"},
		{"create", "--name", "x", "--member", "justamodel"},
		{"create", "--name", "x", "--member", "agent:"},
		{"create", "--name", "x", "--member", "gw/m", "--option", "novalue"},
		{"show"},
		{"edit", "x", "--require-options", "--no-options-check"},
	} {
		runComboCLI(t, 2, args...)
	}
	runComboCLI(t, 1, "create", "--name", "x", "--member", "combo/other")
	runComboCLI(t, 1, "create", "--name", "x", "--mode", "sometimes", "--member", "gw/m")
	if out, _ := runComboCLI(t, 0, "--help"); !strings.Contains(out, "round_robin") {
		t.Fatalf("help = %q", out)
	}
}
