package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// allowAll approves every permission request: a read-only turn must refuse
// writes and terminals before any approval is asked, so the approver is never
// the thing standing in the way.
func allowAll(_ context.Context, req valueobject.ApprovalRequest) (string, error) {
	opt, _ := req.AllowAnswer()
	return opt.ID, nil
}

// A read-only turn — a fusion critic — pins the agent's plan mode, leaves an
// owner's bypass pick behind, refuses its file write and terminal command,
// writes and runs nothing, and never records a session on the conversation.
func TestReadOnlyPinsPlanModeAndRefusesWritesAndTerminals(t *testing.T) {
	rt, in := setupWith(t, "critic-readonly-probe", Options{ClientName: "nusashell-test", ClientVersion: "0"})
	rt.opts.Workspace = repoworkspace.NewLocal()
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_MODE_CHOICES": "plan,ask"})
	in.ReadOnly = true
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, allowAll); err != nil {
		t.Fatal(err)
	}
	got := in.Conversation.Last().Content()
	if got != "mode: plan write-refused: true file-exists: false terminal-refused: true" {
		t.Fatalf("answer = %q", got)
	}
	if _, err := os.Stat(filepath.Join(in.Workspace, "critic-write.txt")); err == nil {
		t.Fatal("the read-only session wrote a file")
	}
	if in.Conversation.AgentSession() != "" {
		t.Fatalf("a read-only turn recorded a session handle %q on the conversation", in.Conversation.AgentSession())
	}
	log := readTrace(t, trace)
	if !strings.Contains(log, "config mode plan") {
		t.Fatalf("the plan mode was never applied:\n%s", log)
	}
}

// An agent that offers no read-only, readonly, plan, or ask mode cannot be a
// critic: the turn fails 409 before any prompt reaches the agent.
func TestReadOnlyRefusesAnAgentWithNoReadOnlyModeBeforeThePrompt(t *testing.T) {
	rt, in := setupWith(t, "critic-readonly-probe", Options{ClientName: "nusashell-test", ClientVersion: "0"})
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_MODES": "none"})
	in.ReadOnly = true
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := rt.Prompt(ctx, in, nil, allowAll)
	ae := apperror.As(err)
	if ae.StatusCode() != 409 || ae.Code() != "agent_read_only_unavailable" {
		t.Fatalf("err = %v, want 409 agent_read_only_unavailable", err)
	}
	if !strings.Contains(ae.Error(), "This agent cannot be a critic: it offers no read-only mode.") {
		t.Fatalf("message = %q", ae.Error())
	}
	if log := readTrace(t, trace); strings.Contains(log, "prompt_start") {
		t.Fatalf("the prompt reached the agent without a read-only mode:\n%s", log)
	}
	if msgs := in.Conversation.Messages(); len(msgs) != 1 {
		t.Fatalf("a refused read-only turn appended messages: %+v", msgs)
	}
}

// The side's own mode pick is dropped: a bypass option on the critic side
// still runs the session in its offered read-only mode.
func TestReadOnlyDropsTheSideModePick(t *testing.T) {
	rt, in := setupWith(t, "critic-readonly-probe", Options{ClientName: "nusashell-test", ClientVersion: "0"})
	rt.opts.Workspace = repoworkspace.NewLocal()
	trace := traceTo(t, in.Agent, map[string]string{})
	in.ReadOnly = true
	in.Options = valueobject.ConfigSelections{{ID: "mode", Value: "bypass"}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Prompt(ctx, in, nil, allowAll); err != nil {
		t.Fatal(err)
	}
	got := in.Conversation.Last().Content()
	// No plan or read-only choice is offered by default, so ask is the
	// accepted mode — never the side's bypass.
	if got != "mode: ask write-refused: true file-exists: false terminal-refused: true" {
		t.Fatalf("answer = %q", got)
	}
	if log := readTrace(t, trace); strings.Contains(log, "config mode bypass") || strings.Contains(log, "set_mode bypass") {
		t.Fatalf("the side's bypass pick was applied:\n%s", log)
	}
}

// A mode the agent refuses to take is not a confirmed read-only session: the
// turn fails with the same code and its own message, before the prompt. The
// offered plan mode differs from the session's ask, so the pick must cross
// the wire — and the agent rejects it.
func TestReadOnlyCouldNotConfirmItsMode(t *testing.T) {
	rt, in := setupWith(t, "critic-readonly-probe", Options{ClientName: "nusashell-test", ClientVersion: "0"})
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_REFUSE_CONFIG": "mode", "FAKE_ACP_MODE_CHOICES": "plan"})
	in.ReadOnly = true
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := rt.Prompt(ctx, in, nil, allowAll)
	ae := apperror.As(err)
	if ae.StatusCode() != 409 || ae.Code() != "agent_read_only_unavailable" ||
		!strings.Contains(ae.Error(), "This agent cannot be a critic: it could not confirm its read-only mode.") {
		t.Fatalf("err = %v, want 409 agent_read_only_unavailable (could not confirm)", err)
	}
	if log := readTrace(t, trace); strings.Contains(log, "prompt_start") {
		t.Fatalf("the prompt reached the agent without a confirmed mode:\n%s", log)
	}
}

// A read-only turn never resumes or reuses the owner's session: the owner's
// bypass session stays as it was, and the critic opens a fresh one.
func TestReadOnlyNeverResumesTheOwnersSession(t *testing.T) {
	rt, in := setupWith(t, "hello", Options{ClientName: "nusashell-test", ClientVersion: "0"})
	trace := traceTo(t, in.Agent, map[string]string{})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	in.Options = valueobject.ConfigSelections{{ID: "mode", Value: "bypass"}}
	if err := rt.Prompt(ctx, in, nil, allowAll); err != nil {
		t.Fatal(err)
	}
	ownerSession := in.Conversation.AgentSession()
	if ownerSession == "" {
		t.Fatal("the owner turn recorded no session")
	}

	next(t, &in, "critic-readonly-probe")
	in.ReadOnly = true
	in.Options = valueobject.ConfigSelections{{ID: "mode", Value: "bypass"}}
	if err := rt.Prompt(ctx, in, nil, allowAll); err != nil {
		t.Fatal(err)
	}
	if got := in.Conversation.Last().Content(); !strings.HasPrefix(got, "mode: ask") && !strings.HasPrefix(got, "mode: plan") &&
		!strings.HasPrefix(got, "mode: read-only") && !strings.HasPrefix(got, "mode: readonly") {
		t.Fatalf("the read-only turn ran in %q, want a read-only mode", got)
	}
	if in.Conversation.AgentSession() != ownerSession {
		t.Fatalf("the read-only turn replaced the owner's session %q with %q", ownerSession, in.Conversation.AgentSession())
	}
	log := readTrace(t, trace)
	if strings.Contains(log, "session_load") || strings.Contains(log, "session_resume") {
		t.Fatalf("the read-only turn resumed a session:\n%s", log)
	}
	if strings.Count(log, "session_new") != 2 {
		t.Fatalf("the read-only turn did not open its own fresh session:\n%s", log)
	}
}

// The side's thinking effort reaches the review session, and a setting of any
// other kind does not: only the agent knows what it lifts.
func TestReadOnlyAppliesTheEffortPickAlone(t *testing.T) {
	for name, turnModel := range map[string]bool{"model as a pick": false, "model of the turn": true} {
		t.Run(name, func(t *testing.T) {
			rt, in := setupWith(t, "critic-readonly-probe", Options{ClientName: "nusashell-test", ClientVersion: "0"})
			rt.opts.Workspace = repoworkspace.NewLocal()
			trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_EFFORT_AFTER_MODEL": "1", "FAKE_ACP_MODE_CHOICES": "plan,ask"})
			in.ReadOnly = true
			in.Options = valueobject.ConfigSelections{{ID: "strict", Value: "true"}, {ID: "effort", Value: "high"}, {ID: "model", Value: "fake-smart"}}
			if turnModel {
				in.Model, in.Options = "fake-smart", in.Options[:2]
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := rt.Prompt(ctx, in, nil, allowAll); err != nil {
				t.Fatal(err)
			}
			log := readTrace(t, trace)
			if !strings.Contains(log, "config effort high") {
				t.Fatalf("the effort pick never reached the agent:\n%s", log)
			}
			if strings.Contains(log, "config strict") {
				t.Fatalf("a setting that is neither model nor effort was applied:\n%s", log)
			}
			if strings.LastIndex(log, "config mode") < strings.LastIndex(log, "config effort") {
				t.Fatalf("the read-only mode was not pinned last:\n%s", log)
			}
		})
	}
}
