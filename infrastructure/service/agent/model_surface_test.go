package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// agy's split surface (#151): the session's models block advertises the
// variant ids while the config-options model list names only the base. A
// catalog-only pick runs, the model set moves thought_level, and the
// agent's own thought_level default does not undo it on the next turn —
// the per-turn set re-runs because the config current stays pinned to the
// base, and the option the set moved is owned by the pick.
func TestCatalogOnlyModelPickRunsAndKeepsItsLevel(t *testing.T) {
	rt, in := setup(t, "hello")
	if err := in.Agent.SetEnv(map[string]string{"FAKE_ACP_SPLIT_MODELS": "1"}); err != nil {
		t.Fatal(err)
	}
	if err := in.Agent.SetDefaults(valueobject.ConfigSelections{{ID: "thought_level", Value: "high"}}); err != nil {
		t.Fatal(err)
	}
	in.Model = "fake-base-xhigh"
	in.Options = in.Agent.SessionOptions(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatalf("catalog-only model pick: %v", err)
	}
	if got := currentOption(t, ctx, rt, in, "thought_level"); got != "xhigh" {
		t.Fatalf("thought_level after the xhigh pick = %q, want xhigh", got)
	}

	again, err := entity.NewMessage(enum.RoleUser, "again")
	if err != nil {
		t.Fatal(err)
	}
	in.Conversation.Append(again)
	in.Input = again
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := currentOption(t, ctx, rt, in, "thought_level"); got != "xhigh" {
		t.Fatalf("thought_level on the second turn = %q, want xhigh kept", got)
	}

	in.Model = "fake-base-high"
	third, err := entity.NewMessage(enum.RoleUser, "third")
	if err != nil {
		t.Fatal(err)
	}
	in.Conversation.Append(third)
	in.Input = third
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := currentOption(t, ctx, rt, in, "thought_level"); got != "high" {
		t.Fatalf("thought_level after the high pick = %q, want high", got)
	}
}

// The same dual-surface acceptance on the other entry: a model pick that
// arrives as a session option (no turn model) must not be gated on the
// config-options list alone. The option path's set moves thought_level and
// earns the ownership, so the agent's default does not undo it.
func TestModelPickAsASessionOptionAcceptsACatalogOnlyId(t *testing.T) {
	rt, in := setup(t, "hello")
	if err := in.Agent.SetEnv(map[string]string{"FAKE_ACP_SPLIT_MODELS": "1"}); err != nil {
		t.Fatal(err)
	}
	if err := in.Agent.SetDefaults(valueobject.ConfigSelections{{ID: "thought_level", Value: "high"}}); err != nil {
		t.Fatal(err)
	}
	in.Model = ""
	in.Options = valueobject.ConfigSelections{{ID: "model", Value: "fake-base-xhigh"}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatalf("catalog-only model pick as a session option: %v", err)
	}
	if got := currentOption(t, ctx, rt, in, "thought_level"); got != "xhigh" {
		t.Fatalf("thought_level after the option-path xhigh pick = %q, want xhigh", got)
	}
}

// An id in neither advertised surface is still refused before the wire,
// with the sentinel the job layer keys the binding clear on.
func TestModelPickInNeitherSurfaceIsStillRefused(t *testing.T) {
	rt, in := setup(t, "hello")
	if err := in.Agent.SetEnv(map[string]string{"FAKE_ACP_SPLIT_MODELS": "1"}); err != nil {
		t.Fatal(err)
	}
	in.Model = "fake-base-ultra"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	err := rt.Prompt(ctx, in, nil, nil)
	if err == nil {
		t.Fatal("an unadvertised model pick ran")
	}
	if code := apperror.As(err).StatusCode(); code != 400 {
		t.Fatalf("status = %d, want 400 (%v)", code, err)
	}
	if !strings.Contains(err.Error(), "the agent does not offer this model") {
		t.Fatalf("message = %q", err.Error())
	}
	if !errors.Is(err, dservice.ErrAgentModelRefused) {
		t.Fatalf("err = %v, want it to wrap ErrAgentModelRefused", err)
	}
}

// An advertised id the agent refuses on the wire is a 502 model refusal —
// the same sentinel, so the room clears the binding either way.
func TestRefusedModelChangeIsAModelRefusal(t *testing.T) {
	rt, in := setup(t, "hello")
	if err := in.Agent.SetEnv(map[string]string{
		"FAKE_ACP_SPLIT_MODELS": "1",
		"FAKE_ACP_REFUSE_MODEL": "fake-base-xhigh",
	}); err != nil {
		t.Fatal(err)
	}
	in.Model = "fake-base-xhigh"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	err := rt.Prompt(ctx, in, nil, nil)
	if err == nil {
		t.Fatal("a wire-refused model pick ran")
	}
	if code := apperror.As(err).StatusCode(); code != 502 {
		t.Fatalf("status = %d, want 502 (%v)", code, err)
	}
	if !errors.Is(err, dservice.ErrAgentModelRefused) {
		t.Fatalf("err = %v, want it to wrap ErrAgentModelRefused", err)
	}
	// Prompt's error classification rewrites a 502 to the agent's own words,
	// so the surface message is the refusal the agent sent; selectModel's
	// "agent refused the model change" is the wrapped cause underneath.
	if !strings.Contains(err.Error(), "model refused") {
		t.Fatalf("message = %q", err.Error())
	}
}
