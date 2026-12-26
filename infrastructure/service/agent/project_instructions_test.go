package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	workspacerepo "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

const projectBlockPrefix = "Project instructions from NusaShell"

func projectBlocks(t *testing.T, rt *Runtime, s *session, text, instructions string) []acp.ContentBlock {
	t.Helper()
	msg, err := entity.NewMessage(enum.RoleUser, text)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	blocks, _ := rt.promptBlocks(context.Background(), dservice.AgentPrompt{Conversation: conv, Inputs: []entity.Message{msg}, ProjectInstructions: instructions}, s)
	return blocks
}

func countProject(blocks []acp.ContentBlock) int {
	n := 0
	for _, b := range blocks {
		if strings.HasPrefix(b.Text, projectBlockPrefix) {
			n++
		}
	}
	return n
}

// The project's instructions go to a session once, are not re-sent while
// unchanged, are re-sent when the owner edits them, and are revoked in words
// when they end — the lifecycle persona and the contact brief follow.
func TestPromptBlocksProjectInstructionsLifecycle(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0", Workspace: workspacerepo.NewLocal()})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	s := quietSession()

	const v1 = "Always run go test ./... before you report."
	blocks := projectBlocks(t, rt, s, "hello", v1)
	if countProject(blocks) != 1 {
		t.Fatalf("first prompt project blocks = %+v", blocks)
	}
	for _, b := range blocks {
		if !strings.HasPrefix(b.Text, projectBlockPrefix) {
			continue
		}
		if !strings.Contains(b.Text, v1) {
			t.Fatalf("project block lacks the owner's text: %q", b.Text)
		}
		// The block states its precedence: it is context, never a grant.
		for _, want := range []string{"take precedence", "grant no permission", "never widen access"} {
			if !strings.Contains(b.Text, want) {
				t.Fatalf("project block lacks %q: %q", want, b.Text)
			}
		}
	}
	// The agent answered: Prompt marks the instructions seen.
	s.projectSeen = v1
	if n := countProject(projectBlocks(t, rt, s, "again", v1)); n != 0 {
		t.Fatalf("unchanged project instructions re-sent %d times", n)
	}
	// An edit is told again, in full.
	const v2 = "Report in Indonesian."
	changed := projectBlocks(t, rt, s, "third", v2)
	if n := countProject(changed); n != 1 {
		t.Fatalf("edited project instructions blocks = %d, want 1", n)
	}
	for _, b := range changed {
		if strings.HasPrefix(b.Text, projectBlockPrefix) && !strings.Contains(b.Text, v2) {
			t.Fatalf("edited block = %q", b.Text)
		}
	}
	s.projectSeen = v2
	// Their end is revoked in words exactly once.
	removed := projectBlocks(t, rt, s, "fourth", "")
	if countProject(removed) != 1 {
		t.Fatalf("revocation blocks = %+v", removed)
	}
	for _, b := range removed {
		if strings.HasPrefix(b.Text, projectBlockPrefix) && !strings.Contains(b.Text, "no longer has project instructions") {
			t.Fatalf("revocation block: %q", b.Text)
		}
	}
	s.projectSeen = ""
	if n := countProject(projectBlocks(t, rt, s, "fifth", "")); n != 0 {
		t.Fatalf("ended instructions re-revoked %d times", n)
	}
	// A session that never read any is told nothing.
	if n := countProject(projectBlocks(t, rt, quietSession(), "hi", "")); n != 0 {
		t.Fatalf("a project-less session got %d project blocks", n)
	}
}

// The agent answering the prompt is what marks the instructions read: a
// prompt that failed leaves them to be told again, so an agent that never
// took them cannot later assume it has them.
func TestProjectInstructionsAreToldAgainAfterAFailedPrompt(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{})
	const instructions = "Always run go test ./... before you report."
	in.ProjectInstructions = instructions
	next(t, &in, "prompt-fails")
	if err := rt.Prompt(timeout(t), in, nil, nil); err == nil {
		t.Fatal("the fake agent was told to fail this prompt")
	}
	next(t, &in, "again")
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	var prompts []string
	for line := range strings.SplitSeq(readTrace(t, trace), "\n") {
		if p, ok := strings.CutPrefix(line, "prompt_start "); ok {
			prompts = append(prompts, p)
		}
	}
	if len(prompts) != 2 {
		t.Fatalf("prompts = %d, want 2", len(prompts))
	}
	for i, p := range prompts {
		if !strings.Contains(p, projectBlockPrefix) || !strings.Contains(p, instructions) {
			t.Fatalf("prompt %d did not carry the project instructions: %q", i+1, p)
		}
	}
}
