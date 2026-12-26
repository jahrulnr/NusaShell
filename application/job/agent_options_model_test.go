package job

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A new agent room's first send names a model and session-option picks.
// Those picks belong on that model's bucket, not the empty-string key a
// room has before the model is stored.
func TestFirstSendStoresAgentOptionsUnderNamedModel(t *testing.T) {
	d := hydrationDeps(t, nil)
	useAgent(t, &d)
	j := &Send{
		Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(),
		ModelID: "composer-2.5", Message: "hello",
		Opts: SendOptions{
			Agent:        "claude",
			AgentOptions: valueobject.ConfigSelections{{ID: "mode", Value: "plan"}},
		},
	}
	j.Bind("room", nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := conv.AgentOptions().Value("mode"); got != "plan" {
		t.Fatalf("AgentOptions mode = %q, want plan (picks=%v model=%q)", got, conv.AgentOptions(), conv.ModelID())
	}
	byModel := conv.AgentOptionsByModel()
	picks := byModel["composer-2.5"]
	if got, _ := picks.Value("mode"); got != "plan" {
		t.Fatalf("composer-2.5 bucket = %v, want mode=plan (map=%v)", picks, byModel)
	}
	if empty, _ := byModel[""].Value("mode"); empty == "plan" && len(byModel) == 1 {
		t.Fatalf("pick lives only on the empty-string bucket: %v", byModel)
	}
}
