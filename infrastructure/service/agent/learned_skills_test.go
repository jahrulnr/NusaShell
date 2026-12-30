package agent

import (
	"path/filepath"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// The learned-skill folder rides the wire like a room store: named in
// additionalDirectories, annotated "(learned skills)" in the workspace
// note — and alone it never triggers the room-store sentence.
func TestLearnedSkillsFolderReachesTheAgent(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{
		"FAKE_ACP_ADDITIONAL_DIRS": "1", "FAKE_ACP_SYSTEM_PROMPT": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1",
	})
	learned := t.TempDir()
	in.ExtraFolders = []string{learned}
	in.LearnedSkills = dservice.LearnedSkills{Dir: learned, Rule: "# Learned skills\n\nWrite them under " + learned + "."}
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := readTrace(t, trace)
	line := lineWith(got, "lifecycle session/new")
	if !strings.Contains(line, `"additionalDirectories"`) || !strings.Contains(line, learned) {
		t.Fatalf("session/new lacks the learned folder in additionalDirectories: %s", line)
	}
	if !strings.Contains(got, "(learned skills)") {
		t.Fatalf("the workspace note does not annotate the learned folder: %s", got)
	}
	if strings.Contains(got, "(NusaShell room store)") || strings.Contains(got, "The NusaShell room store folders contain history JSONL") {
		t.Fatalf("the learned folder alone produced the room-store sentence: %s", got)
	}
	mode, instructions := sessionSystemPrompt(t, trace)
	if mode != "append" || !strings.Contains(instructions, in.LearnedSkills.Rule) {
		t.Fatalf("instructions lack the learned-skills rule once: mode=%q\n%s", mode, instructions)
	}
	if strings.Count(instructions, in.LearnedSkills.Rule) != 1 {
		t.Fatalf("the rule appears %d times in the instructions", strings.Count(instructions, in.LearnedSkills.Rule))
	}
}

// An agent without additionalDirectories keeps the learned folder in its
// client-side roots and the fallback text names it.
func TestLearnedSkillsFallbackForAgentWithoutAdditionalDirectories(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	learned := t.TempDir()
	in.ExtraFolders = []string{learned}
	in.LearnedSkills = dservice.LearnedSkills{Dir: learned, Rule: "# Learned skills\n\nWrite them under " + learned + "."}
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := readTrace(t, trace)
	if strings.Contains(got, "additionalDirectories") {
		t.Fatalf("the wire carried directories the agent did not advertise: %s", got)
	}
	line := lineWith(got, "prompt_start")
	if !strings.Contains(line, learned) || !strings.Contains(line, "(learned skills)") {
		t.Fatalf("fallback input lacks the annotated learned folder: %s", line)
	}
	rt.mu.Lock()
	s := rt.sessions[in.Conversation.ID()]
	rt.mu.Unlock()
	if s == nil || len(s.folders) != 2 || filepath.Clean(s.folders[1]) != filepath.Clean(learned) {
		t.Fatalf("client roots = %+v, want the learned folder retained", s.folders)
	}
}

// An isolated turn drops the learned folder and its rule with the room
// stores, before the session key is built.
func TestIsolatedTurnDropsLearnedSkills(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_ADDITIONAL_DIRS": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	learned := t.TempDir()
	in.ExtraFolders = []string{learned}
	in.LearnedSkills = dservice.LearnedSkills{Dir: learned, Rule: "# Learned skills\n\nWrite them under " + learned + "."}
	in.AlwaysAsk = true
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := readTrace(t, trace)
	line := lineWith(got, "lifecycle session/new")
	if strings.Contains(line, learned) {
		t.Fatalf("isolated session/new carried the learned folder: %s", line)
	}
	if strings.Contains(got, "Write them under "+learned) {
		t.Fatalf("isolated turn carried the learned-skills rule: %s", got)
	}
}

// A one-off instruction replaces the standing guidance wholesale: the
// learned-skills rule does not join it.
func TestInstructionOverrideSkipsLearnedRule(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{"FAKE_ACP_SYSTEM_PROMPT": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1"})
	learned := t.TempDir()
	in.ExtraFolders = []string{learned}
	in.LearnedSkills = dservice.LearnedSkills{Dir: learned, Rule: "# Learned skills\n\nWrite them under " + learned + "."}
	in.Instructions = "CUSTOM INSTRUCTIONS\nStay read-only."
	if err := rt.Prompt(timeout(t), in, nil, nil); err != nil {
		t.Fatal(err)
	}
	_, instructions := sessionSystemPrompt(t, trace)
	if instructions != in.Instructions {
		t.Fatalf("system prompt = %q, want the override byte-for-byte", instructions)
	}
	for _, text := range promptBlockTexts(t, trace) {
		if strings.Contains(text, "Write them under "+learned) {
			t.Fatalf("override prompt carried the learned-skills rule: %q", text)
		}
	}
}

// The second prompt of an unchanged room reuses the session: one
// session/new for two turns.
func TestLearnedSkillsSessionReusedOnSecondPrompt(t *testing.T) {
	rt, in := setup(t, "hello")
	trace := traceTo(t, in.Agent, map[string]string{
		"FAKE_ACP_ADDITIONAL_DIRS": "1", "FAKE_ACP_SYSTEM_PROMPT": "1", "FAKE_ACP_TRACE_SESSION_PROMPT": "1",
	})
	learned := t.TempDir()
	in.ExtraFolders = []string{learned}
	in.LearnedSkills = dservice.LearnedSkills{Dir: learned, Rule: "# Learned skills\n\nWrite them under " + learned + "."}
	ctx := timeout(t)
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	next(t, &in, "again")
	if err := rt.Prompt(ctx, in, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := readTrace(t, trace)
	if n := strings.Count(got, "lifecycle session/new "); n != 1 {
		t.Fatalf("session/new count = %d, want 1 — the second prompt must reuse the session", n)
	}
}
