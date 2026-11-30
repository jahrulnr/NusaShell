package job

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	appserviceagent "github.com/jahrulnr/nusashell/infrastructure/service/agent"
)

// Live wire proof: the fake agent advertises fake-smart[max] but refuses any
// composite id with -32602. The first send must normalize before select_model,
// store the base plus its effort option, and a resend with no model override
// must keep that room model instead of falling back to the agent default.
func TestCompositeAgentModelNormalizesAndResendKeepsRoomModel(t *testing.T) {
	trace := t.TempDir() + "/trace.txt"
	a, err := aggregate.NewAgent("fake", "Fake", liveFake(t), nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_ACP_COMPOSITE_MODELS", "1")
	t.Setenv("FAKE_ACP_REJECT_COMPOSITE_MODEL", "1")
	t.Setenv("FAKE_ACP_TRACE", trace)
	agents := repoagent.New(t.TempDir(), nil)
	if err := agents.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	rt := appserviceagent.New(appserviceagent.Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	d := hydrationDeps(t, nil)
	d.Agents = agents
	d.AgentRuntime = rt

	first := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(),
		ModelID: "fake-smart[max]", Message: "first", Opts: SendOptions{Agent: "fake"}}
	first.Bind("room", nil)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := first.Execute(ctx); err != nil {
		t.Fatalf("first composite send = %v, want success after normalization", err)
	}
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	if conv.ModelID() != "fake-smart" {
		t.Fatalf("stored model = %q, want base fake-smart", conv.ModelID())
	}
	if got, ok := conv.AgentOptions().Value("reasoning_effort"); !ok || got != "max" {
		t.Fatalf("reasoning_effort pick = %q/%v in %#v", got, ok, conv.AgentOptions())
	}

	// Start the resend on a fresh session whose current model is the agent
	// default. The omitted override must still select the room's fake-smart.
	rt.Release(t.Context(), "room")
	conv.ForgetAgentSession()
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	second := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(),
		Message: "resend", Opts: SendOptions{Agent: "fake"}}
	second.Bind("room", nil)
	if err := second.Execute(ctx); err != nil {
		t.Fatalf("resend without model = %v", err)
	}
	raw, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	lines := string(raw)
	if strings.Contains(lines, "config model fake-smart[") {
		t.Fatalf("composite id reached the agent:\n%s", lines)
	}
	if got := strings.Count(lines, "config model fake-smart"); got < 2 {
		t.Fatalf("base model selections = %d, want first send and resend:\n%s", got, lines)
	}
	if !strings.Contains(lines, "config reasoning_effort max") {
		t.Fatalf("effort option was not applied:\n%s", lines)
	}
}

// The room's explicit model wins over the agent's registered default pick:
// the default is a session option, and applying it after select_model would
// switch the session back before the prompt. Across a live resend and a
// fresh session the trace must show the room model selected once per new
// session and the default never sent.
func TestRoomAgentModelWinsOverAgentDefault(t *testing.T) {
	trace := t.TempDir() + "/trace.txt"
	a, err := aggregate.NewAgent("fake", "Fake", liveFake(t), nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetDefaults(valueobject.ConfigSelections{{ID: "model", Value: "fake-fast"}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_ACP_TRACE", trace)
	agents := repoagent.New(t.TempDir(), nil)
	if err := agents.Save(t.Context(), &a); err != nil {
		t.Fatal(err)
	}
	rt := appserviceagent.New(appserviceagent.Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	d := hydrationDeps(t, nil)
	d.Agents = agents
	d.AgentRuntime = rt

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	send := func(model, message string) {
		t.Helper()
		j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(),
			ModelID: model, Message: message, Opts: SendOptions{Agent: "fake"}}
		j.Bind("room", nil)
		if err := j.Execute(ctx); err != nil {
			t.Fatalf("send %q = %v", message, err)
		}
	}
	send("fake-smart", "first")
	send("", "resend live")

	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	rt.Release(t.Context(), "room")
	conv.ForgetAgentSession()
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	send("", "resend fresh session")

	if conv.ModelID() != "fake-smart" {
		t.Fatalf("room model = %q, want fake-smart", conv.ModelID())
	}
	raw, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	lines := string(raw)
	if got := strings.Count(lines, "config model fake-smart\n"); got != 2 {
		t.Fatalf("config model fake-smart count = %d, want 2 (one per session):\n%s", got, lines)
	}
	if strings.Contains(lines, "config model fake-fast\n") {
		t.Fatalf("the agent default must never reach the wire ahead of the room model:\n%s", lines)
	}
	if got := strings.Count(lines, "prompt_start"); got != 3 {
		t.Fatalf("prompt_start count = %d, want 3:\n%s", got, lines)
	}
}
