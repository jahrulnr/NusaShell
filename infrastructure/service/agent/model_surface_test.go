package agent

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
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
	in.Inputs = []entity.Message{again}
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
	in.Inputs = []entity.Message{third}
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

// groupSetup opens a session on the fake agent's #285 design-B surface:
// bracketed model ids whose keys the session options do not declare, so the
// catalog groups them by base and the member id is the sendable value. It
// returns the runtime, the prompt input, the live session, and the trace
// file the agent writes its set_config_option calls to.
func groupSetup(t *testing.T, current string) (*Runtime, dservice.AgentPrompt, *session, string) {
	t.Helper()
	trace := filepath.Join(t.TempDir(), "trace.txt")
	t.Setenv("FAKE_ACP_GROUP_MODELS", "1")
	t.Setenv("FAKE_ACP_GROUP_CURRENT", current)
	t.Setenv("FAKE_ACP_TRACE", trace)
	rt, in := setup(t, "hello")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatalf("open the session: %v", err)
	}
	s := rt.sessions[in.Conversation.ID()]
	if s == nil {
		t.Fatal("no live session after the prompt")
	}
	return rt, in, s, trace
}

func traceLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("trace: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func countConfigModel(lines []string) int {
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, "config model ") {
			n++
		}
	}
	return n
}

// T1 (#285 design B): a bare group key resolves to a member — the session's
// current member when it is one, else the first advertised. The session sits
// on "default[]", which is no member of "claude-opus-5-5", so the first
// member goes on the wire verbatim.
func TestSelectModelGroupKeySendsFirstMember(t *testing.T) {
	rt, _, s, trace := groupSetup(t, "default[]")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := rt.selectModel(ctx, s, "claude-opus-5-5"); err != nil {
		t.Fatalf("selectModel group key: %v", err)
	}
	lines := traceLines(t, trace)
	if !slicesContains(lines, "config model claude-opus-5-5[context=300k,effort=medium,fast=false]") {
		t.Fatalf("trace = %v, want the first member sent verbatim", lines)
	}
}

// T2: the session already runs the max member, so the group key resolves to
// it — DefaultAgentMember prefers the current member of the group.
func TestSelectModelGroupKeyKeepsCurrentMember(t *testing.T) {
	current := "claude-opus-5-5[context=300k,effort=max,fast=true]"
	rt, _, s, trace := groupSetup(t, current)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := rt.selectModel(ctx, s, "claude-opus-5-5"); err != nil {
		t.Fatalf("selectModel group key: %v", err)
	}
	lines := traceLines(t, trace)
	if !slicesContains(lines, "config model "+current) {
		t.Fatalf("trace = %v, want the current member %q sent", lines, current)
	}
}

// T3: an advertised member id is sent verbatim — no resolution, no picks.
func TestSelectModelMemberIDSentVerbatim(t *testing.T) {
	rt, _, s, trace := groupSetup(t, "default[]")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	member := "claude-opus-5-5[context=300k,effort=medium,fast=false]"
	if err := rt.selectModel(ctx, s, member); err != nil {
		t.Fatalf("selectModel member id: %v", err)
	}
	lines := traceLines(t, trace)
	if !slicesContains(lines, "config model "+member) {
		t.Fatalf("trace = %v, want %q sent verbatim", lines, member)
	}
}

// T4: a bracket id the agent does not advertise is refused before the wire.
func TestSelectModelUnadvertisedBracketIDRefused(t *testing.T) {
	rt, _, s, trace := groupSetup(t, "default[]")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	before := countConfigModel(traceLines(t, trace))
	err := rt.selectModel(ctx, s, "claude-opus-5-5[context=999k,effort=max,fast=true]")
	if err == nil {
		t.Fatal("an unadvertised bracket id was accepted")
	}
	if code := apperror.As(err).StatusCode(); code != 400 {
		t.Fatalf("status = %d, want 400 (%v)", code, err)
	}
	if got := countConfigModel(traceLines(t, trace)); got != before {
		t.Fatalf("config model calls = %d, want %d — nothing may reach the wire", got, before)
	}
}

// T5: a split id applies its base as the model, then each bracket pick
// through the option path — in that order.
func TestSelectModelSplitIDAppliesBaseThenPicks(t *testing.T) {
	rt, _, s, trace := groupSetup(t, "default[]")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := rt.selectModel(ctx, s, "gpt-6.2-sol[high]"); err != nil {
		t.Fatalf("selectModel split id: %v", err)
	}
	lines := traceLines(t, trace)
	modelAt, effortAt := -1, -1
	for i, l := range lines {
		if l == "config model gpt-6.2-sol" {
			modelAt = i
		}
		if l == "config reasoning_effort high" {
			effortAt = i
		}
	}
	if modelAt < 0 || effortAt < 0 || modelAt > effortAt {
		t.Fatalf("trace = %v, want config model gpt-6.2-sol before config reasoning_effort high", lines)
	}
}

// T6: a split pick the agent does not offer is skipped — no warning event,
// a Debug log only, and the turn still runs.
func TestSplitPickNotOfferedIsDebugOnly(t *testing.T) {
	var logs bytes.Buffer
	t.Setenv("FAKE_ACP_GROUP_MODELS", "1")
	t.Setenv("FAKE_ACP_GROUP_CURRENT", "default[]")
	rt, in := setupWith(t, "hello", Options{
		ClientName: "nusashell-test", ClientVersion: "0",
		Log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	in.Model = "gpt-6.2-sol[medium]" // reasoning_effort=medium: the agent offers only low and high
	rec := &recorder{}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := rt.Prompt(ctx, in, rec.handle, nil); err != nil {
		t.Fatalf("turn with an unoffered split pick: %v", err)
	}
	for _, ev := range rec.events {
		if ev.Kind() == enum.TurnEventNotice && ev.NoticeSeverity() == enum.NoticeWarning {
			t.Fatalf("a warning notice was emitted for the skipped pick: %q", ev.Delta())
		}
	}
	if !strings.Contains(logs.String(), "reasoning_effort") {
		t.Fatalf("debug log = %q, want the skipped pick named", logs.String())
	}
}

func slicesContains(lines []string, want string) bool {
	return slices.Contains(lines, want)
}
