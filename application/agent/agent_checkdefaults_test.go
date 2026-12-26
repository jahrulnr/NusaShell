package appagent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// recordingRuntime remembers the exact agent definition each probe ran with,
// keyed per method, and can be told to fail a launch by command path.
type recordingRuntime struct {
	dservice.AgentRuntime

	mu           sync.Mutex
	probed       []*aggregate.Agent
	optionModels []string
	modelsErr    map[string]error
}

func (r *recordingRuntime) Options(_ context.Context, a *aggregate.Agent, _, modelID string) ([]dservice.AgentOption, dservice.OptionsState, dservice.OptionsSource, error) {
	r.mu.Lock()
	r.probed = append(r.probed, a)
	r.optionModels = append(r.optionModels, modelID)
	r.mu.Unlock()
	return []dservice.AgentOption{
		{ID: "mode", Name: "Mode", Type: "select", Choices: []dservice.OptionChoice{{Value: "bypass"}, {Value: "plan"}}},
	}, dservice.OptionsReady, dservice.OptionsSourceAgentDefault, nil
}

func (r *recordingRuntime) Models(_ context.Context, a *aggregate.Agent) ([]dservice.AgentModel, error) {
	r.mu.Lock()
	r.probed = append(r.probed, a)
	err := r.modelsErr[a.Command()]
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return []dservice.AgentModel{{ID: "m1", Name: "M1"}}, nil
}

func (r *recordingRuntime) Reload(string) {}

func (r *recordingRuntime) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}
func (r *recordingRuntime) Status(string) dservice.AgentStatus {
	return dservice.AgentStatus{}
}
func (r *recordingRuntime) Warm(context.Context, *aggregate.Agent) error {
	return nil
}

func (r *recordingRuntime) lastProbe() *aggregate.Agent {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.probed) == 0 {
		return nil
	}
	return r.probed[len(r.probed)-1]
}

func envFixture(t *testing.T) (*AgentApp, *recordingRuntime) {
	t.Helper()
	dir := t.TempDir()
	secrets, err := reposecret.New(dir + "/secrets.db")
	if err != nil {
		t.Fatal(err)
	}
	rt := &recordingRuntime{modelsErr: map[string]error{}}
	return New(repoagent.New(dir+"/agents", secrets), rt, nil, nil), rt
}

func upsert(t *testing.T, app *AgentApp, in Input) error {
	t.Helper()
	if in.ID == "" {
		in.ID = "devin"
	}
	if in.Name == "" {
		in.Name = "Devin"
	}
	_, err := app.Upsert(context.Background(), in)
	return err
}

// The phone deadlock: the stored command is broken, and the save that would
// fix it must be probed against the NEW command, not the stored one.
func TestUpsertProbesDefaultsAgainstTheCandidateDefinition(t *testing.T) {
	app, rt := envFixture(t)
	// Store the agent with the old command; no defaults yet, nothing probes.
	if err := upsert(t, app, Input{Command: "/old/devin"}); err != nil {
		t.Fatal(err)
	}
	// Give it a default through a definition whose probe passes.
	if err := upsert(t, app, Input{Command: "/old/devin", Defaults: valueobject.ConfigSelections{{ID: "model", Value: "m1"}}}); err != nil {
		t.Fatalf("storing the default failed: %v", err)
	}
	// Now the phone case: the old command breaks, and the save carries the fix.
	rt.modelsErr["/old/devin"] = errProbe404
	if err := upsert(t, app, Input{Command: "/new/devin", Defaults: valueobject.ConfigSelections{{ID: "model", Value: "m1"}}}); err != nil {
		t.Fatalf("the fix save must pass against the new command: %v", err)
	}
	last := rt.lastProbe()
	if last == nil || last.Command() != "/new/devin" {
		t.Fatalf("probe ran with %v, want /new/devin", last)
	}
}

var errProbe404 = errString("spawn: no such file or directory")

type errString string

func (e errString) Error() string { return string(e) }

// Environment resolution for the probe: a kept stored ref resolves to the
// secret value; a literal input goes as-is.
func TestUpsertProbeEnvResolvesKeptRefsAndPassesLiterals(t *testing.T) {
	app, rt := envFixture(t)
	literal := "abc"
	if err := upsert(t, app, Input{Command: "/new/devin", Env: map[string]string{"TOKEN": literal}}); err != nil {
		t.Fatal(err)
	}
	// Read the stored record's ref for TOKEN through a fresh Get.
	v, err := app.Get(context.Background(), "devin")
	if err != nil {
		t.Fatal(err)
	}
	var ref string
	for _, ev := range v.Env {
		if ev.Name == "TOKEN" {
			ref = ev.Ref
		}
	}
	if ref == "" || ref == literal {
		t.Fatalf("TOKEN was not moved to a ref: %q", ref)
	}
	// Keep the ref: probe must see the resolved literal.
	if err := upsert(t, app, Input{Command: "/new/devin", Env: map[string]string{"TOKEN": ref}, Defaults: valueobject.ConfigSelections{{ID: "model", Value: "m1"}}}); err != nil {
		t.Fatalf("kept-ref upsert: %v", err)
	}
	if got := rt.lastProbe().Env()["TOKEN"]; got != literal {
		t.Fatalf("kept ref probed as %q, want resolved %q", got, literal)
	}
	// New literal: probe must see the new value as-is.
	if err := upsert(t, app, Input{Command: "/new/devin", Env: map[string]string{"TOKEN": "xyz"}, Defaults: valueobject.ConfigSelections{{ID: "model", Value: "m1"}}}); err != nil {
		t.Fatalf("literal upsert: %v", err)
	}
	if got := rt.lastProbe().Env()["TOKEN"]; got != "xyz" {
		t.Fatalf("literal probed as %q, want xyz", got)
	}
}

func TestCheckDefaultsReadsOptionsForTheNamedModel(t *testing.T) {
	app, rt := envFixture(t)
	if err := upsert(t, app, Input{Command: "/new/devin"}); err != nil {
		t.Fatal(err)
	}
	if err := upsert(t, app, Input{Command: "/new/devin", Defaults: valueobject.ConfigSelections{
		{ID: "model", Value: "m1"},
		{ID: "mode", Value: "plan"},
	}}); err != nil {
		t.Fatalf("model+mode defaults: %v", err)
	}
	rt.mu.Lock()
	got := append([]string(nil), rt.optionModels...)
	rt.mu.Unlock()
	if len(got) == 0 || got[len(got)-1] != "m1" {
		t.Fatalf("Options modelID = %v, want last call m1", got)
	}
}

func TestUpsertStillRefusesADefaultTheNewDefinitionDoesNotOffer(t *testing.T) {
	app, _ := envFixture(t)
	if err := upsert(t, app, Input{Command: "/new/devin"}); err != nil {
		t.Fatal(err)
	}
	err := upsert(t, app, Input{Command: "/new/devin", Defaults: valueobject.ConfigSelections{{ID: "model", Value: "nope"}}})
	if err == nil || !strings.Contains(err.Error(), "does not offer") {
		t.Fatalf("unsupported default = %v, want a 400 does-not-offer", err)
	}
	if apperror.As(err).StatusCode() != 400 {
		t.Fatalf("status = %d, want 400", apperror.As(err).StatusCode())
	}
}

func TestUpsertNewAgentWithDefaultsDoesNotProbe(t *testing.T) {
	app, rt := envFixture(t)
	if err := upsert(t, app, Input{Command: "/whatever", Defaults: valueobject.ConfigSelections{{ID: "model", Value: "m1"}}}); err != nil {
		t.Fatalf("new agent with defaults must save unchecked: %v", err)
	}
	if rt.lastProbe() != nil {
		t.Fatal("a brand-new agent must not be probed")
	}
}
