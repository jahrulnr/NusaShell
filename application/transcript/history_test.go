package transcript

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

func historyFolder(t *testing.T) (drepo.RoomHistory, string) {
	t.Helper()
	root := t.TempDir()
	room := filepath.Join(root, "c1")
	if err := os.MkdirAll(filepath.Join(room, "tool-output"), 0o700); err != nil {
		t.Fatal(err)
	}
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := outputs.History(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	return dir, room
}

func say(t *testing.T, role enum.Role, text string) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(role, text)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func checkpointMessage(t *testing.T, summary string) entity.Message {
	t.Helper()
	m := say(t, enum.RoleUser, strings.NewReplacer("{{checkpoint_anchor}}", "", "{{compacted_summaries}}", summary).Replace(prompt.UserPrompt("compacted-continue")))
	m.SetUserType(enum.LLMUserTypeCompaction)
	return m
}

func call(t *testing.T, m *entity.Message, id, name, input, output, spill string) {
	t.Helper()
	c, err := entity.NewToolCall(id, name, input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	c.SetOutput(output)
	c.SetSpillRef(spill)
	if err := m.AddToolCall(c); err != nil {
		t.Fatal(err)
	}
}

// sync writes the folder for a whole thread and fails on a second read of the
// store unless one is due.
func sync(t *testing.T, dir drepo.RoomHistory, all []entity.Message, base int, rebuild bool) {
	t.Helper()
	read := false
	err := SyncHistory(dir, Thread{ID: "c1", Title: "Fix the\nferry page", Base: base, Live: all[base:], Whole: func() ([]entity.Message, error) {
		read = true
		return all, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if read != rebuild {
		t.Fatalf("whole thread read = %v, want %v", read, rebuild)
	}
}

func content(t *testing.T, dir drepo.RoomHistory, name string) string {
	t.Helper()
	raw, err := dir.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A message keeps its seq from the dialogue to its JSONL lines and to the
// files that hold what is too long for them.
func TestHistoryFollowsOneSeqAcrossItsFiles(t *testing.T) {
	dir, room := historyFolder(t)
	spill := filepath.Join(room, "tool-output", "nusashell-exec-1.log")
	if err := os.WriteFile(spill, []byte("whole"), 0o600); err != nil {
		t.Fatal(err)
	}
	ask := say(t, enum.RoleUser, "why does `a && b` fail?")
	reply := say(t, enum.RoleAssistant, strings.Repeat("prose ", 2000)+"THE-END")
	reply.SetAuthor(valueobject.Author{AgentID: "devin", ModelID: "swe"})
	call(t, &reply, "t1", "exec", `{"command":"a && b"}`, "short", "")
	call(t, &reply, "t2", "mcp__x/../y__run", `{"q":"`+strings.Repeat("i", 3000)+`"}`, strings.Repeat("line of output\n", 20000)+"NEEDLE-AT-THE-END\n", "")
	// exec stores the two ends of a long output and names its own copy there.
	call(t, &reply, "t3", "exec", `{"command":"big"}`, strings.Repeat("x", 5000)+"\n[... 9 bytes omitted — "+entity.SpillRef(spill, 0)+" ...]\n", "")
	reply.SetParts(append(reply.Parts(),
		entity.MessagePart{Kind: entity.MessagePartReasoning, Text: "PRIVATE-REASONING"},
		entity.MessagePart{Kind: entity.MessagePartSteer, Text: "check the cache\ntoo"},
		entity.MessagePart{Kind: entity.MessagePartElicitation, Text: `{"id":"e","message":"Which port?","action":"accept","content":{"answer":"8080"}}`}))
	sync(t, dir, []entity.Message{ask, reply}, 0, true)

	text := content(t, dir, "part-001.md")
	for _, want := range []string{
		"## seq 0 · ", "· User\n\nwhy does `a && b` fail?", "## seq 1 · ", "· Assistant (devin · swe)\n",
		"THE-END", "[the whole text is in files/1-text.md]",
		"- the user, while this reply was written: check the cache too",
		`- asked the user: Which port? → accept {"answer":"8080"}`,
		"- call 1, exec: Ran a && b\n",
		"→ files/1-2-mcp__x----y__run.txt\n", "→ ../tool-output/nusashell-exec-1.log\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("the dialogue lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "line of output") || len(text) > 12<<10 {
		t.Fatalf("the dialogue is %d bytes and carries tool output", len(text))
	}
	if got := content(t, dir, "files/1-2-mcp__x----y__run.txt"); !strings.HasSuffix(got, "NEEDLE-AT-THE-END\n") {
		t.Fatal("the long output is not whole in its file")
	}
	if got := content(t, dir, "files/1-text.md"); !strings.HasSuffix(got, "THE-END") {
		t.Fatal("the long reply is not whole in its file")
	}

	lines := strings.Split(strings.TrimSpace(content(t, dir, "part-001.jsonl")), "\n")
	if len(lines) != 7 { // the ask, the reply, two records in it, three calls
		t.Fatalf("%d lines:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for i, line := range lines {
		if want := fmt.Sprintf(`{"seq":%d,`, min(i, 1)); !strings.HasPrefix(line, want) {
			t.Fatalf("line %d does not start with %s: %s", i, want, line)
		}
		if !json.Valid([]byte(line)) || len(line) > 3*historyInline {
			t.Fatalf("line %d is %d bytes: %s", i, len(line), line)
		}
	}
	if !strings.Contains(lines[4], `"input":"{\"command\":\"a && b\"}"`) {
		t.Fatalf("a command is not searchable as it was typed: %s", lines[4])
	}
	all := text + strings.Join(lines, "\n") + content(t, dir, "index.md")
	if strings.Contains(all, "PRIVATE-REASONING") {
		t.Fatal("reasoning is in the history")
	}
	if index := content(t, dir, "index.md"); !strings.Contains(index, `# History of "Fix the ferry page"`) || !strings.Contains(index, "| part-001.md | dialogue, the newest | 0–1 |") {
		t.Fatalf("index:\n%s", index)
	}
}

// A compaction's summary is a file of its own, without the words that speak
// to the model it was sent to, and the thread is cut there. The messages kept
// after it moved by one, so their seqs must be the new ones everywhere.
func TestHistoryIsWrittenAnewAfterACompaction(t *testing.T) {
	dir, _ := historyFolder(t)
	var all []entity.Message
	for i := range 6 {
		m := say(t, enum.RoleAssistant, fmt.Sprintf("message-%d", i))
		call(t, &m, "t", "exec", `{"command":"x"}`, strings.Repeat(fmt.Sprintf("out-%d ", i), 1000), "")
		all = append(all, m)
	}
	sync(t, dir, all, 0, true)
	if got := content(t, dir, "files/5-1-exec.txt"); !strings.HasPrefix(got, "out-5") {
		t.Fatalf("seq 5 holds %.10q", got)
	}

	// Seal four, keep two: [0..3] checkpoint [4 5].
	all = slices.Insert(slices.Clone(all), 4, checkpointMessage(t, "SUMMARY-ONE"))
	sync(t, dir, all, 4, true)
	if got := content(t, dir, "checkpoint-001.md"); !strings.Contains(got, "before seq 4.") || !strings.HasSuffix(got, "\nSUMMARY-ONE\n") || strings.Contains(got, "automation message") {
		t.Fatalf("checkpoint:\n%s", got)
	}
	if got := content(t, dir, "files/5-1-exec.txt"); !strings.HasPrefix(got, "out-4") {
		t.Fatalf("seq 5 still holds %.10q from before the compaction", got)
	}
	if got := content(t, dir, "part-002.md"); !strings.Contains(got, "## seq 4 · ") || !strings.Contains(got, "The summary is in checkpoint-001.md.") || !strings.Contains(got, "message-5") {
		t.Fatalf("part 2:\n%s", got)
	}

	all = append(slices.Clone(all), checkpointMessage(t, "SUMMARY-TWO"), say(t, enum.RoleUser, "and now?"))
	sync(t, dir, all, 7, true)
	index := content(t, dir, "index.md")
	for _, want := range []string{"| part-003.md | dialogue, the newest | 7–8 |", "| checkpoint-002.md | summary of everything before it | 0–6 |", "| part-002.md | dialogue | 4–6 |", "| checkpoint-001.md | summary of everything before it | 0–3 |", "| part-001.md | dialogue | 0–3 |"} {
		if !strings.Contains(index, want) {
			t.Fatalf("the index lacks %q:\n%s", want, index)
		}
	}

	// A summary in a wording this version does not write is kept as it is.
	if got := checkpointBody("another wording\nSUMMARY"); got != "another wording\nSUMMARY" {
		t.Fatalf("checkpoint body = %q", got)
	}
}

// A thread that goes on writes its last part and the index, never the parts
// before. A folder that lost a file, or was written for other messages, is
// written from the start, and nothing of the old one stays.
func TestHistoryGrowsWithoutRereadingTheThread(t *testing.T) {
	dir, _ := historyFolder(t)
	var all []entity.Message
	for i := range 40 {
		all = append(all, say(t, enum.RoleAssistant, fmt.Sprintf("message-%02d %s", i, strings.Repeat("w", 7000))))
	}
	sync(t, dir, all[:30], 0, true)
	first := content(t, dir, "part-001.md")
	if len(first) > historyPartText+historyMessageText+1<<10 {
		t.Fatalf("a part is %d bytes", len(first))
	}
	// Marking a closed part shows whether it is written again.
	if err := dir.Write("part-001.md", []byte(first+"MARK")); err != nil {
		t.Fatal(err)
	}
	sync(t, dir, all, 0, false)
	if !strings.HasSuffix(content(t, dir, "part-001.md"), "MARK") {
		t.Fatal("a closed part was written again")
	}
	headings := 0
	names, err := dir.Names()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasPrefix(name, "part-") && strings.HasSuffix(name, ".md") {
			headings += strings.Count(content(t, dir, name), "\n## seq ")
		}
	}
	if headings != len(all) {
		t.Fatalf("%d messages in the dialogue, want %d", headings, len(all))
	}

	if err := dir.Remove("part-002.jsonl"); err != nil {
		t.Fatal(err)
	}
	sync(t, dir, all, 0, true)
	content(t, dir, "part-002.jsonl")

	other := []entity.Message{say(t, enum.RoleUser, "another thread's words")}
	sync(t, dir, other, 0, true)
	names, err = dir.Names()
	slices.Sort(names)
	if err != nil || !slices.Equal(names, []string{".state.json", "index.md", "part-001.jsonl", "part-001.md"}) {
		t.Fatalf("the folder holds %v, %v", names, err)
	}
	sync(t, dir, other, 0, false)
}

// What the app itself wrote into the thread is context there: its long
// payloads stay out of the dialogue and whole in their file.
func TestHistoryKeepsMachineLinesShort(t *testing.T) {
	dir, _ := historyFolder(t)
	event := say(t, enum.RoleUser, strings.Repeat("snapshot ", 2000))
	event.SetUserType(enum.LLMUserTypeHarness)
	sync(t, dir, []entity.Message{event}, 0, true)
	if got := content(t, dir, "part-001.md"); len(got) > 2*historyMachineText {
		t.Fatalf("the dialogue is %d bytes", len(got))
	}
	if got := content(t, dir, "files/0-text.md"); len(got) < 17000 {
		t.Fatalf("the payload's file is %d bytes", len(got))
	}
}
