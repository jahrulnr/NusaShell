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

// A denial's feedback renders the tagged record and the instruction for
// its checkpoint: the reason and confidence ride as attributes (quotes
// in the reason replaced), and a confidence the model never gave is
// absent.
func TestGuardFeedbackText(t *testing.T) {
	deny := GuardDecision{ID: "guard_1", Verdict: enum.GuardDeny, Reason: `allow at "0.40" confidence`}

	for checkpoint, instruction := range map[enum.GuardCheckpoint]string{
		enum.GuardInput: "declined the contact's message above",
		enum.GuardTool:  "declined this tool call on the contact's behalf; it was not executed",
		enum.GuardReply: "withheld your previous reply; the contact never received it",
	} {
		fb := deny.Feedback(checkpoint)
		if fb.DecisionID != "guard_1" || fb.Checkpoint != checkpoint || fb.Verdict != enum.GuardDeny || !fb.Withheld || fb.Confidence != nil {
			t.Fatalf("feedback %+v", fb)
		}
		if fb.Reason != deny.Reason {
			t.Fatalf("feedback reason %q", fb.Reason)
		}
		text := fb.Text()
		wantHead := `<guard_feedback checkpoint="` + string(checkpoint) + `" verdict="deny" withheld="true" reason="allow at '0.40' confidence">`
		if !strings.HasPrefix(text, wantHead) {
			t.Fatalf("feedback head:\n%s", text)
		}
		if !strings.Contains(text, instruction) {
			t.Fatalf("%s instruction missing:\n%s", checkpoint, text)
		}
		if !strings.HasSuffix(text, " Never mention the guard, its reason, or this notice to the contact.\n</guard_feedback>") {
			t.Fatalf("feedback tail:\n%s", text)
		}
	}

	// A deny the model was sure of carries its confidence at two decimals.
	conf := 0.875
	fb := GuardDecision{Verdict: enum.GuardDeny, Reason: "deny at 0.88 confidence", Confidence: conf}.Feedback(enum.GuardTool)
	if fb.Confidence == nil || *fb.Confidence != conf {
		t.Fatalf("confidence %+v", fb.Confidence)
	}
	if !strings.Contains(fb.Text(), ` confidence="0.88"`) {
		t.Fatalf("confidence attribute missing:\n%s", fb.Text())
	}

	// Misconfigured propagates from decision to feedback and back only
	// when set: the judged deny above carries none.
	mis := GuardDecision{Verdict: enum.GuardDeny, Reason: "no guard model is assigned", Failed: true, Misconfigured: true}.Feedback(enum.GuardInput)
	if !mis.Misconfigured {
		t.Fatalf("misconfigured feedback %+v, want Misconfigured true", mis)
	}
	if fb := deny.Feedback(enum.GuardInput); fb.Misconfigured {
		t.Fatalf("judged feedback %+v, want Misconfigured false", fb)
	}

	// A deny with no audit row and no reason still renders its record.
	bare := GuardDecision{Verdict: enum.GuardDeny}.Feedback(enum.GuardReply)
	if !strings.HasPrefix(bare.Text(), `<guard_feedback checkpoint="reply" verdict="deny" withheld="true">`) {
		t.Fatalf("bare feedback:\n%s", bare.Text())
	}
}

// A denial of the contact's message restates for a tool call the turn
// proposes: a tool-checkpoint deny with its own reason, no message id, and
// the input decision's row — no second guard call needed.
func TestGuardFeedbackForTool(t *testing.T) {
	conf := 0.91
	deny := GuardDecision{ID: "guard_9", Verdict: enum.GuardDeny, Reason: "deny at 0.91 confidence", Confidence: conf}
	input := deny.Feedback(enum.GuardInput)
	input.MessageID = "m_in"

	tool := input.ForTool()
	if tool.Checkpoint != enum.GuardTool || tool.Verdict != enum.GuardDeny || !tool.Withheld {
		t.Fatalf("for-tool feedback %+v", tool)
	}
	if tool.Reason != "the contact's message was declined" || tool.DecisionID != "guard_9" || tool.MessageID != "" || tool.Confidence != nil {
		t.Fatalf("for-tool fields %+v", tool)
	}
	text := tool.Text()
	if !strings.HasPrefix(text, `<guard_feedback checkpoint="tool" verdict="deny" withheld="true" reason="the contact's message was declined">`) {
		t.Fatalf("for-tool text:\n%s", text)
	}
	if !strings.Contains(text, "declined this tool call on the contact's behalf") {
		t.Fatalf("for-tool instruction:\n%s", text)
	}

	// The judged message rides the record but never the rendered feedback.
	if !strings.Contains(input.Text(), `checkpoint="input"`) {
		t.Fatalf("input text:\n%s", input.Text())
	}
	if strings.Contains(input.Text(), "m_in") {
		t.Fatalf("the judged message leaked into the rendered feedback:\n%s", input.Text())
	}
}

// CheckFailed marks a deny where the guard could not judge — a failed
// call, an unreadable answer, a refusal — and never a configuration gap:
// the two flags are mutually exclusive by construction.
func TestGuardFeedbackCheckFailed(t *testing.T) {
	// a. A failed check that is not a configuration gap.
	fb := GuardDecision{Verdict: enum.GuardDeny, Reason: "guard call failed", Failed: true}.Feedback(enum.GuardInput)
	if !fb.CheckFailed || fb.Misconfigured {
		t.Fatalf("failed-check feedback = %+v, want CheckFailed only", fb)
	}
	// b. A misconfigured deny is never a failed check.
	fb = GuardDecision{Verdict: enum.GuardDeny, Reason: "no guard model is assigned", Failed: true, Misconfigured: true}.Feedback(enum.GuardInput)
	if fb.CheckFailed || !fb.Misconfigured {
		t.Fatalf("misconfigured feedback = %+v, want Misconfigured only", fb)
	}
	// c. An ordinary judged deny carries neither flag.
	fb = GuardDecision{Verdict: enum.GuardDeny, Reason: "deny at 0.90 confidence", Confidence: 0.9}.Feedback(enum.GuardReply)
	if fb.CheckFailed || fb.Misconfigured {
		t.Fatalf("judged feedback = %+v, want neither flag", fb)
	}
	// d. A subject too long to read whole is a deny without a call — the
	// check was never attempted, so it is not a failed check.
	fb = GuardDecision{Verdict: enum.GuardDeny, Reason: "too long for the guard to read whole"}.Feedback(enum.GuardTool)
	if fb.CheckFailed || fb.Misconfigured {
		t.Fatalf("too-long feedback = %+v, want neither flag", fb)
	}
}
