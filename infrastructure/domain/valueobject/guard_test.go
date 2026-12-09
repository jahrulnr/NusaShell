package valueobject

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestGuardRulesIntersectValidateAndJSON(t *testing.T) {
	r := AccessRules{Guard: GuardRules{
		GuardCheckpoints: GuardCheckpoints{Input: true},
		Prompt:           "receiver prompt",
		SensitiveMCP:     []string{"a", "shared"},
	}}
	c := AccessRules{Guard: GuardRules{
		GuardCheckpoints: GuardCheckpoints{Tool: true, Reply: true},
		Prompt:           "ceiling prompt",
		SensitiveMCP:     []string{"shared", "b"},
	}}
	got := r.Intersect(c)
	if got.Guard.GuardCheckpoints != AllGuardCheckpoints {
		t.Fatalf("intersect checkpoints %+v, want OR (all on)", got.Guard.GuardCheckpoints)
	}
	if got.Guard.Prompt != "receiver prompt" {
		t.Fatalf("intersect prompt %q, want the receiver's", got.Guard.Prompt)
	}
	if len(got.Guard.SensitiveMCP) != 3 {
		t.Fatalf("intersect sensitive union %v", got.Guard.SensitiveMCP)
	}
	// The union does not alias either side.
	got.Guard.SensitiveMCP[0] = "mutated"
	if r.Guard.SensitiveMCP[0] != "a" {
		t.Fatal("intersect union aliases the receiver")
	}

	if err := (AccessRules{Guard: GuardRules{Prompt: strings.Repeat("x", 4001)}}).Validate(ContactPolicyGuest); err == nil {
		t.Fatal("4001-rune guard prompt accepted")
	}
	if err := (AccessRules{Guard: GuardRules{Prompt: strings.Repeat("x", 4000)}}).Validate(ContactPolicyGuest); err != nil {
		t.Fatalf("4000-rune guard prompt refused: %v", err)
	}
	for _, bad := range []string{"", " padded", "padded "} {
		if err := (AccessRules{Guard: GuardRules{SensitiveMCP: []string{bad}}}).Validate(ContactPolicyGuest); err == nil {
			t.Fatalf("sensitive name %q accepted", bad)
		}
	}

	// An override's guard block replaces the whole block; absent inherits.
	rules := AccessRules{Guard: GuardRules{GuardCheckpoints: AllGuardCheckpoints, Prompt: "policy"}}
	replacement := GuardRules{GuardCheckpoints: GuardCheckpoints{Reply: true}, Prompt: "contact"}
	applied := AccessOverride{Guard: &replacement}.Apply(rules)
	if applied.Guard.Prompt != "contact" || applied.Guard.Input || !applied.Guard.Reply {
		t.Fatalf("override guard %+v", applied.Guard)
	}
	inherited := AccessOverride{}.Apply(rules)
	if inherited.Guard.Prompt != "policy" || !inherited.Guard.Input {
		t.Fatalf("inherited guard %+v", inherited.Guard)
	}
	// Clone detaches.
	replacement.SensitiveMCP = append(replacement.SensitiveMCP, "other")
	if len(applied.Guard.SensitiveMCP) != 0 {
		t.Fatal("applied guard aliases the override")
	}

	// JSON flattens the checkpoints under "guard".
	raw, err := json.Marshal(AccessRules{Guard: GuardRules{GuardCheckpoints: AllGuardCheckpoints, Prompt: "p"}})
	if err != nil {
		t.Fatal(err)
	}
	want := `"guard":{"input":true,"tool":true,"reply":true,"prompt":"p"}`
	if !strings.Contains(string(raw), want) {
		t.Fatalf("rules json %s lacks %s", raw, want)
	}
	var back AccessRules
	if err := json.Unmarshal(raw, &back); err != nil || back.Guard.GuardCheckpoints != AllGuardCheckpoints || back.Guard.Prompt != "p" {
		t.Fatalf("round trip %+v %v", back.Guard, err)
	}
}

func TestUnrestrictedIgnoresGuard(t *testing.T) {
	r := AccessRules{
		Tools: []AccessCategory{
			AccessReadWorkspace, AccessWriteWorkspace, AccessExec, AccessNetwork,
			AccessSendFiles, AccessBrowser, AccessMemory,
		},
		MCPServers: []string{"*"}, Folders: []string{"*"}, Projects: []string{"*"},
		Runtimes:    []enum.Runtime{enum.RuntimeHarness, enum.RuntimeAgent, enum.RuntimeStudio},
		MemoryScope: MemoryScopeOwner,
		Guard:       GuardRules{GuardCheckpoints: AllGuardCheckpoints},
	}
	if !r.Unrestricted() {
		t.Fatal("owner rules with the guard on must still be Unrestricted")
	}
	if !r.AllowsHostExec() {
		t.Fatal("owner rules with the guard on must still AllowsHostExec")
	}
}

func TestGuardRulesMarksSensitive(t *testing.T) {
	g := GuardRules{SensitiveMCP: []string{"files", "*"}}
	if !g.MarksSensitive("anything") || !g.MarksSensitive("files") {
		t.Fatal("wildcard/exact sensitive marks missed")
	}
	if (GuardRules{}).MarksSensitive("files") {
		t.Fatal("empty sensitive list marks a server")
	}
	if g.MarksSensitive("") {
		t.Fatal("empty server name marked sensitive")
	}
}
