package job

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// namedCall is callTool with a caller-chosen call id, so two calls to the
// same tool in one turn do not share an identity.
func namedCall(id, name, input string) func(*aggregate.Conversation) {
	return func(conv *aggregate.Conversation) {
		m, err := entity.NewMessage(enum.RoleAssistant, "calling "+name)
		if err != nil {
			return
		}
		call, cerr := entity.NewToolCall(id, name, input, enum.TooltypeOrigin)
		if cerr != nil {
			return
		}
		if err := m.AddToolCall(call); err != nil {
			return
		}
		m.SetFinishReason(enum.FinishReasonToolCalls)
		conv.Append(m)
	}
}

// TestNativeTurnMalformedCallSelfCorrects drives the real finishPending
// path end to end: the model's first call misses a required argument, the
// recorded schema error rides the next provider request, and the corrected
// call runs the guard and the executor. The malformed call's recorded
// pair is written to /tmp/nusashell-189/e2e-pair.json as evidence.
func TestNativeTurnMalformedCallSelfCorrects(t *testing.T) {
	dir := t.TempDir()
	schema, err := valueobject.NewToolSchema("web_fetch", "", json.RawMessage(
		`{"type":"object","properties":{"url":{"type":"string"}},"required":["url"]}`), true, enum.ToolPermissionAgent)
	if err != nil {
		t.Fatal(err)
	}
	spy := &schemaSpy{schema: schema}
	// secondSaw records what the corrected call's provider request was
	// handed: the malformed call's recorded result must already be on its
	// tool call when the model answers again.
	var secondSaw string
	second := func(conv *aggregate.Conversation) {
		for _, m := range conv.Messages() {
			for _, tc := range m.ToolCalls() {
				if tc.ID() == "call_bad" {
					secondSaw = tc.Output()
				}
			}
		}
		namedCall("call_good", "web_fetch", `{"url":"https://x"}`)(conv)
	}
	svc := &guardTurn{steps: []func(*aggregate.Conversation){
		namedCall("call_bad", "web_fetch", `{}`),
		second,
		reply("done"),
	}}
	guard := &fakeGuard{}
	d := contactJobDeps(t, svc, &fakeContactAccess{adm: admittedContact(guardRules(dir, valueobject.GuardCheckpoints{Tool: true}))}, dir)
	d.Guard = guard
	bundle := d.Environments[enum.EnvironmentLocal].(EnvironmentBundle)
	bundle.Tools["web_fetch"] = spy
	d.Environments[enum.EnvironmentLocal] = bundle
	if err := runGuardSend(t, guardSendJob(d, "fetch it", channelOpts(), nil, nil)); err != nil {
		t.Fatal(err)
	}
	if svc.count() != 3 {
		t.Fatalf("provider calls = %d, want malformed call, corrected call, final answer", svc.count())
	}
	// The second provider request carried the recorded schema error on the
	// malformed call.
	want := "error: invalid web_fetch input: arguments.url: required property missing"
	if secondSaw != want {
		t.Fatalf("second provider input saw %q, want the recorded error %q", secondSaw, want)
	}
	calls := toolCallsNamed(guardMessages(t, d, "room"), "web_fetch")
	if len(calls) != 2 {
		t.Fatalf("web_fetch calls = %d, want the malformed and the corrected call", len(calls))
	}
	bad, good := calls[0], calls[1]
	if bad.Output() != want || !bad.Failed() {
		t.Fatalf("malformed result = %q failed=%v, want %q failed=true", bad.Output(), bad.Failed(), want)
	}
	if good.Output() != "spy-ok" || good.Failed() {
		t.Fatalf("corrected result = %q failed=%v, want spy-ok", good.Output(), good.Failed())
	}
	if spy.calls != 1 {
		t.Fatalf("executor ran %d times, want only the corrected call", spy.calls)
	}
	if qs := guard.called(enum.GuardTool); len(qs) != 1 {
		t.Fatalf("guard tool queries = %d, want only the corrected call judged", len(qs))
	}

	outDir := "/tmp/nusashell-189"
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pair := map[string]any{
		"malformed": map[string]any{
			"id": bad.ID(), "name": bad.Name(), "arguments": bad.Input(),
			"output": bad.Output(), "failed": bad.Failed(),
		},
		"corrected": map[string]any{
			"id": good.ID(), "name": good.Name(), "arguments": good.Input(),
			"output": good.Output(), "failed": good.Failed(),
		},
	}
	raw, err := json.MarshalIndent(pair, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "e2e-pair.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}
