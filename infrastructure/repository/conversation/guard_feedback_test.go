package repoconversation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A guard denial whose check failed persists its checkFailed flag through
// the message record and reads back intact — the flag rides the feedback
// struct's own JSON tags, so the writer and reader need no extra code.
func TestGuardFeedbackCheckFailedRoundTrip(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	ctx := t.Context()
	conv, err := aggregate.NewConversation("c1")
	if err != nil {
		t.Fatal(err)
	}
	line, err := entity.NewMessage(enum.RoleUser, "<guard_feedback checkpoint=\"input\" verdict=\"deny\" withheld=\"true\">\nbody\n</guard_feedback>")
	if err != nil {
		t.Fatal(err)
	}
	line.SetUserType(enum.LLMUserTypeSystem)
	line.SetGuardFeedback(valueobject.GuardFeedback{
		DecisionID: "guard_1", Checkpoint: enum.GuardInput, Verdict: enum.GuardDeny,
		Reason: "guard call failed", Withheld: true, CheckFailed: true,
	})
	conv.Append(line)
	if err := repo.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AppendMessage(ctx, "c1", line); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "c1", activeFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"checkFailed":true`) {
		t.Fatalf("stored record lacks checkFailed: %s", raw)
	}

	loaded, err := repo.Load(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	msgs := loaded.Messages()
	if len(msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msgs))
	}
	g, ok := msgs[0].GuardFeedback()
	if !ok {
		t.Fatal("loaded line lost its guard record")
	}
	if !g.CheckFailed || g.Misconfigured {
		t.Fatalf("loaded guard = %+v, want CheckFailed true only", g)
	}
}

// A record written before checkFailed existed loads with the flag false —
// the field is optional and its absence means no failed check, so old
// files need no migration.
func TestGuardFeedbackWithoutCheckFailedLoadsFalse(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	ctx := t.Context()
	conv, err := aggregate.NewConversation("c1")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}

	// The exact shape a released build wrote: the guard record stops at
	// withheld — no checkFailed key at all.
	old := `{"type":"message","data":{"id":"m_guard_old","role":"user","content":"<guard_feedback checkpoint=\"input\" verdict=\"deny\" withheld=\"true\">\nbody\n</guard_feedback>","userType":"system","guard":{"decisionId":"guard_old","checkpoint":"input","verdict":"deny","reason":"guard call failed","withheld":true},"createdAt":"2026-01-01T00:00:00Z"}}`
	f, err := os.OpenFile(filepath.Join(dir, "c1", activeFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(old + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	loaded, err := repo.Load(ctx, "c1")
	if err != nil {
		t.Fatalf("an old guard record must still load: %v", err)
	}
	msgs := loaded.Messages()
	if len(msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msgs))
	}
	g, ok := msgs[0].GuardFeedback()
	if !ok {
		t.Fatal("old line lost its guard record")
	}
	if g.CheckFailed || g.Misconfigured {
		t.Fatalf("old record invented flags: %+v", g)
	}
	if g.Reason != "guard call failed" || !g.Withheld {
		t.Fatalf("old record fields = %+v", g)
	}
}
