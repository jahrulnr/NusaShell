package agent

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoprofile "github.com/jahrulnr/nusashell/infrastructure/repository/profile"
)

// wirePromptLine is one FAKE_ACP_PROMPT_LOG record: the initialize
// capability answer or one session/prompt with its block texts.
type wirePromptLine struct {
	Event      string   `json:"event"`
	Compaction bool     `json:"compaction"`
	SessionID  string   `json:"sessionId"`
	Blocks     []string `json:"blocks"`
}

// compactionWireRoom builds a room whose agent logs every prompt's blocks
// to a JSONL file, with the owner profile, persona, project instructions
// and contact brief all populated — the standing context a compaction
// folds away.
func compactionWireRoom(t *testing.T, extraEnv map[string]string) (*Runtime, dservice.AgentPrompt, string) {
	t.Helper()
	store := repoprofile.New(t.TempDir())
	ctx := context.Background()
	if err := store.Write(ctx, valueobject.OwnerSoulFile, "SOUL-WIRE-233"); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, valueobject.OwnerUserFile, "USER-WIRE-233"); err != nil {
		t.Fatal(err)
	}
	a, err := aggregate.NewAgent("fake", "Fake", buildFake(t), nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent(a.ID()); err != nil {
		t.Fatal(err)
	}
	user, err := entity.NewMessage(enum.RoleUser, "seed")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0", Profile: store})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	in := dservice.AgentPrompt{Agent: &a, Conversation: conv, Workspace: t.TempDir(), Inputs: []entity.Message{user},
		Persona: "PERSONA-WIRE-233", ProjectInstructions: "PROJECT-WIRE-233", ContactBrief: "BRIEF-WIRE-233"}
	logPath := filepath.Join(t.TempDir(), "prompts.jsonl")
	env := map[string]string{"FAKE_ACP_PROMPT_LOG": logPath}
	maps.Copy(env, extraEnv)
	traceTo(t, &a, env)
	return rt, in, logPath
}

func wirePrompt(t *testing.T, rt *Runtime, in *dservice.AgentPrompt, rec *recorder, text string) {
	t.Helper()
	next(t, in, text)
	if err := rt.Prompt(timeout(t), *in, rec.handle, nil); err != nil {
		t.Fatalf("prompt %q: %v", text, err)
	}
}

func readWireLog(t *testing.T, path string) []wirePromptLine {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("prompt log: %v", err)
	}
	var out []wirePromptLine
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var e wirePromptLine
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("prompt log line %q: %v", line, err)
		}
		out = append(out, e)
	}
	return out
}

// promptBlocks returns the block texts of the nth session/prompt record.
func promptBlocks(t *testing.T, lines []wirePromptLine, n int) []string {
	t.Helper()
	var prompts [][]string
	for _, l := range lines {
		if l.Event == "prompt" {
			prompts = append(prompts, l.Blocks)
		}
	}
	if n >= len(prompts) {
		t.Fatalf("prompt log has %d prompt records, want index %d", len(prompts), n)
	}
	return prompts[n]
}

func countTextPrefix(blocks []string, prefix string) int {
	n := 0
	for _, b := range blocks {
		if strings.HasPrefix(b, prefix) {
			n++
		}
	}
	return n
}

var standingPrefixes = []string{profileHead, personaBlockPrefix, projectBlockPrefix, briefBlockPrefix}

func noticeTitles(rec *recorder) []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var out []string
	for _, ev := range rec.events {
		if ev.Kind() == enum.TurnEventNotice {
			out = append(out, ev.NoticeTitle())
		}
	}
	return out
}

func hasTitle(titles []string, want string) bool {
	return slices.Contains(titles, want)
}

// W1 (T1 on the wire): initialize advertises session.compaction.
func TestCompactionWireW1Capability(t *testing.T) {
	rt, in, logPath := compactionWireRoom(t, nil)
	wirePrompt(t, rt, &in, &recorder{}, "hello")
	lines := readWireLog(t, logPath)
	if len(lines) == 0 || lines[0].Event != "initialize" || !lines[0].Compaction {
		t.Fatalf("initialize log = %+v, want compaction true", lines)
	}
}

// W2 (T2, T4) + W4: a prompt first marks the standing context seen; after
// /compact-ok the next prompt re-sends every standing block once (the
// reset, not a first send — the slash command itself carries no standing
// context); the prompt after that sends none again.
func TestCompactionWireW2ResendOnce(t *testing.T) {
	rt, in, logPath := compactionWireRoom(t, nil)
	wirePrompt(t, rt, &in, &recorder{}, "hello")
	wirePrompt(t, rt, &in, &recorder{}, "/compact-ok")
	wirePrompt(t, rt, &in, &recorder{}, "hello2")
	wirePrompt(t, rt, &in, &recorder{}, "again")
	lines := readWireLog(t, logPath)

	hello2 := promptBlocks(t, lines, 2)
	for _, prefix := range standingPrefixes {
		if n := countTextPrefix(hello2, prefix); n != 1 {
			t.Fatalf("hello2: %s blocks = %d, want 1", prefix, n)
		}
	}
	again := promptBlocks(t, lines, 3)
	for _, prefix := range standingPrefixes {
		if n := countTextPrefix(again, prefix); n != 0 {
			t.Fatalf("again: %s blocks = %d, want 0", prefix, n)
		}
	}
}

// W3 (T3): with the standing context already seen, /compact-fail re-sends
// nothing — the next prompt carries no standing blocks.
func TestCompactionWireW3FailedResendsNothing(t *testing.T) {
	rt, in, logPath := compactionWireRoom(t, nil)
	wirePrompt(t, rt, &in, &recorder{}, "hello")
	wirePrompt(t, rt, &in, &recorder{}, "/compact-fail")
	wirePrompt(t, rt, &in, &recorder{}, "hello2")
	lines := readWireLog(t, logPath)
	hello := promptBlocks(t, lines, 2)
	t.Logf("hello2 blocks: %q", hello)
	for _, prefix := range standingPrefixes {
		if n := countTextPrefix(hello, prefix); n != 0 {
			t.Fatalf("hello2 after failed compaction: %s blocks = %d, want 0", prefix, n)
		}
	}
}

// W5 (F): the wire delivers the exact notice titles per status.
func TestCompactionWireW5Notices(t *testing.T) {
	rt, in, _ := compactionWireRoom(t, nil)
	recOK := &recorder{}
	wirePrompt(t, rt, &in, recOK, "/compact-ok")
	titles := noticeTitles(recOK)
	if !hasTitle(titles, "Compacting context") || !hasTitle(titles, "Context compacted") {
		t.Fatalf("compact-ok notices = %v", titles)
	}
	recFail := &recorder{}
	wirePrompt(t, rt, &in, recFail, "/compact-fail")
	titles = noticeTitles(recFail)
	if !hasTitle(titles, "Context compaction failed") {
		t.Fatalf("compact-fail notices = %v", titles)
	}
}

// W6 (T7): a preamble session re-sends its standing instructions after a
// completed compaction, text identical to the first send: the agent reads
// again where the thread's history folder is.
func TestCompactionWireW6PreambleInstructions(t *testing.T) {
	rt, in, logPath := compactionWireRoom(t, map[string]string{"FAKE_ACP_NO_SYSTEM_PROMPT": "1"})
	roomStore := t.TempDir()
	in.ExtraFolders, in.RoomFolders = []string{roomStore}, []string{roomStore}
	wirePrompt(t, rt, &in, &recorder{}, "hello")
	wirePrompt(t, rt, &in, &recorder{}, "/compact-ok")
	wirePrompt(t, rt, &in, &recorder{}, "hello2")
	lines := readWireLog(t, logPath)

	instructionsBlock := func(blocks []string) string {
		for _, b := range blocks {
			if strings.HasPrefix(b, "Standing instructions for this session") {
				return b
			}
		}
		return ""
	}
	first := instructionsBlock(promptBlocks(t, lines, 0))
	if first == "" {
		t.Fatal("first prompt carried no instructions block")
	}
	if !strings.Contains(first, roomStore) || !strings.Contains(first, "history/index.md") {
		t.Fatalf("the standing instructions do not name the history folder: %q", first)
	}
	if second := instructionsBlock(promptBlocks(t, lines, 2)); second != first {
		t.Fatalf("instructions block after compaction differs or is missing:\nfirst:  %q\nsecond: %q", first, second)
	}
}

// W7 (T5): a compaction completed on a second session of the same agent
// process does not reset the first session's seen state.
func TestCompactionWireW7OtherSession(t *testing.T) {
	rt, in, logPath := compactionWireRoom(t, nil)
	wirePrompt(t, rt, &in, &recorder{}, "hello")

	// A second conversation on the same agent opens a second session in
	// the same process.
	a := in.Agent
	conv2, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	if err := conv2.BindAgent(a.ID()); err != nil {
		t.Fatal(err)
	}
	user2, err := entity.NewMessage(enum.RoleUser, "seed2")
	if err != nil {
		t.Fatal(err)
	}
	conv2.Append(user2)
	in2 := in
	in2.Conversation = conv2
	in2.Inputs = []entity.Message{user2}
	in2.Persona, in2.ProjectInstructions, in2.ContactBrief = "", "", ""

	wirePrompt(t, rt, &in2, &recorder{}, "/compact-ok")
	wirePrompt(t, rt, &in, &recorder{}, "again")
	lines := readWireLog(t, logPath)

	// Prompt records: 0 hello(s1), 1 compact-ok(s2), 2 again(s1).
	again := promptBlocks(t, lines, 2)
	for _, prefix := range standingPrefixes {
		if n := countTextPrefix(again, prefix); n != 0 {
			t.Fatalf("session 1 after session 2's compaction: %s blocks = %d, want 0", prefix, n)
		}
	}
}
