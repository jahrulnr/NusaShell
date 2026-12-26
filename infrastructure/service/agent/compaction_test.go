package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoprofile "github.com/jahrulnr/nusashell/infrastructure/repository/profile"
	workspacerepo "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/infrastructure/service/agent/acp"
)

const (
	personaBlockPrefix = "Persona from NusaShell"
	briefBlockPrefix   = "Contact brief from NusaShell"
)

// compactionRig is a runtime with an owner profile store and one live
// session wired into its proc's session map, so session/update
// notifications resolve to it the way the wire handler resolves them.
func compactionRig(t *testing.T) (*Runtime, *session, *handler) {
	t.Helper()
	store := repoprofile.New(t.TempDir())
	ctx := context.Background()
	if err := store.Write(ctx, valueobject.OwnerSoulFile, "SOUL-CANARY-233"); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, valueobject.OwnerUserFile, "USER-CANARY-233"); err != nil {
		t.Fatal(err)
	}
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0", Profile: store, Workspace: workspacerepo.NewLocal()})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	s := quietSession()
	s.acpID = "acp-compaction"
	s.proc.sessions = map[string]*session{s.acpID: s}
	s.proc.early = map[string][]earlyUpdate{}
	return rt, s, &handler{runtime: rt, proc: s.proc}
}

// deliverCompaction sends one compaction_update frame through the
// session-level notification path, live turn or not.
func deliverCompaction(h *handler, acpID, compactionID, status string) {
	raw, _ := json.Marshal(map[string]any{
		"sessionUpdate": "compaction_update",
		"compactionId":  compactionID,
		"status":        status,
	})
	h.OnNotification("session/update", acpID, raw, 1)
}

// standingBlocks prompts with every standing-context field populated, the
// way a room turn does.
func standingBlocks(t *testing.T, rt *Runtime, s *session) []acp.ContentBlock {
	t.Helper()
	msg, err := entity.NewMessage(enum.RoleUser, "hello")
	if err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	blocks, _ := rt.promptBlocks(context.Background(), dservice.AgentPrompt{
		Conversation:        conv,
		Inputs:              []entity.Message{msg},
		Persona:             "PERSONA-CANARY-233",
		ProjectInstructions: "PROJECT-CANARY-233",
		ContactBrief:        "BRIEF-CANARY-233",
	}, s)
	return blocks
}

func countPrefix(blocks []acp.ContentBlock, prefix string) int {
	n := 0
	for _, b := range blocks {
		if strings.HasPrefix(b.Text, prefix) {
			n++
		}
	}
	return n
}

func blockWithPrefix(blocks []acp.ContentBlock, prefix string) (string, bool) {
	for _, b := range blocks {
		if strings.HasPrefix(b.Text, prefix) {
			return b.Text, true
		}
	}
	return "", false
}

// noticeSink attaches a capturing sink as the session's live turn, the way
// Prompt does, and returns the notices it emitted.
func noticeSink(s *session) func() [][2]string {
	var got [][2]string
	sink := newTurnSink(context.Background(), func(ev event.TurnEvent) {
		if ev.Kind() == enum.TurnEventNotice {
			got = append(got, [2]string{ev.NoticeTitle(), ev.Delta()})
		}
	}, nil)
	s.turn = sink
	return func() [][2]string { return got }
}

// U1 (T1): initialize advertises session.compaction as an empty object.
func TestCompactionCapabilityAdvertised(t *testing.T) {
	raw, err := json.Marshal(clientCapabilities())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"compaction":{}`) {
		t.Fatalf("initialize capabilities lack \"compaction\":{}: %s", raw)
	}
}

// U2 (T2): a completed compaction re-sends profile, persona, project and
// brief with their current texts on the next prompt.
func TestCompactionCompletedResendsStandingContext(t *testing.T) {
	rt, s, h := compactionRig(t)
	ctx := context.Background()
	record, has := rt.profileRecord(ctx, s)
	if !has {
		t.Fatal("profile record unavailable")
	}
	s.profileSeen, s.personaSeen, s.projectSeen, s.briefSeen = record,
		"PERSONA-CANARY-233", "PROJECT-CANARY-233", "BRIEF-CANARY-233"

	before := standingBlocks(t, rt, s)
	for _, prefix := range []string{profileHead, personaBlockPrefix, projectBlockPrefix, briefBlockPrefix} {
		if n := countPrefix(before, prefix); n != 0 {
			t.Fatalf("seen context re-sent before compaction: %s x%d", prefix, n)
		}
	}

	deliverCompaction(h, s.acpID, "c1", "completed")

	blocks := standingBlocks(t, rt, s)
	for _, prefix := range []string{profileHead, personaBlockPrefix, projectBlockPrefix, briefBlockPrefix} {
		if n := countPrefix(blocks, prefix); n != 1 {
			t.Fatalf("after compaction %s blocks = %d, want 1", prefix, n)
		}
	}
	for _, want := range []string{"PERSONA-CANARY-233", "PROJECT-CANARY-233", "BRIEF-CANARY-233"} {
		found := false
		for _, b := range blocks {
			if strings.Contains(b.Text, want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("no block carries %q", want)
		}
	}
	if text, ok := blockWithPrefix(blocks, profileHead); !ok || !strings.Contains(text, record) {
		t.Fatalf("profile block lacks the current record: %q", text)
	}
}

// U3 (T3): in_progress, failed and cancelled change no seen state.
func TestCompactionNonCompletedLeavesSeenState(t *testing.T) {
	for _, status := range []string{"in_progress", "failed", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			_, s, h := compactionRig(t)
			s.profileSeen, s.personaSeen, s.projectSeen, s.briefSeen = "p", "pe", "pr", "b"
			s.preamble.instructions = false
			deliverCompaction(h, s.acpID, "c1", status)
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.profileSeen != "p" || s.personaSeen != "pe" || s.projectSeen != "pr" || s.briefSeen != "b" {
				t.Fatalf("%s changed seen state: %+v", status, s)
			}
			if s.preamble.instructions {
				t.Fatalf("%s re-armed the instructions preamble", status)
			}
		})
	}
}

// U4 (T4): a repeated completed frame for one compactionId resets once and
// notices once; a second compactionId notices again.
func TestCompactionCompletedDedupesPerCompaction(t *testing.T) {
	rt, s, h := compactionRig(t)
	notices := noticeSink(s)

	deliverCompaction(h, s.acpID, "c1", "completed")
	deliverCompaction(h, s.acpID, "c1", "completed")
	if got := notices(); len(got) != 1 {
		t.Fatalf("two completed frames for c1 emitted %d notices, want 1", len(got))
	} else if got[0] != [2]string{"Context compacted", "The owner profile and standing instructions will be sent again with the next message."} {
		t.Fatalf("notice = %v", got[0])
	}

	deliverCompaction(h, s.acpID, "c2", "completed")
	if got := notices(); len(got) != 2 {
		t.Fatalf("a second compactionId emitted %d notices total, want 2", len(got))
	}

	// The reset itself is idempotent: seen state stays cleared.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.profileSeen != "" || s.personaSeen != "" || s.projectSeen != "" || s.briefSeen != "" {
		t.Fatalf("seen state not cleared: %+v", s)
	}
	_ = rt
}

// U5 (T5): a completed frame for another session id leaves this session
// untouched.
func TestCompactionCompletedOtherSessionIgnored(t *testing.T) {
	_, s, h := compactionRig(t)
	s.profileSeen, s.personaSeen, s.projectSeen, s.briefSeen = "p", "pe", "pr", "b"
	deliverCompaction(h, "other-acp-session", "c1", "completed")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.profileSeen != "p" || s.personaSeen != "pe" || s.projectSeen != "pr" || s.briefSeen != "b" {
		t.Fatalf("foreign session frame changed seen state: %+v", s)
	}
}

// U6 (T6): a completed frame before the first prompt does not duplicate
// any block — each standing block still arrives exactly once.
func TestCompactionCompletedBeforeFirstPrompt(t *testing.T) {
	rt, s, h := compactionRig(t)
	deliverCompaction(h, s.acpID, "c1", "completed")
	blocks := standingBlocks(t, rt, s)
	for _, prefix := range []string{profileHead, personaBlockPrefix, projectBlockPrefix, briefBlockPrefix} {
		if n := countPrefix(blocks, prefix); n != 1 {
			t.Fatalf("first prompt after early compaction: %s blocks = %d, want 1", prefix, n)
		}
	}
}

// U7 (T7): a preamble session re-arms its instructions on completed; a
// system-prompt session does not grow a preamble flag it never had.
func TestCompactionCompletedRearmsPreambleInstructions(t *testing.T) {
	t.Run("by preamble", func(t *testing.T) {
		_, s, h := compactionRig(t)
		s.instructionsByPreamble = true
		deliverCompaction(h, s.acpID, "c1", "completed")
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.preamble.instructions {
			t.Fatal("completed compaction did not re-arm the instructions preamble")
		}
	})
	t.Run("system prompt", func(t *testing.T) {
		_, s, h := compactionRig(t)
		deliverCompaction(h, s.acpID, "c1", "completed")
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.preamble.instructions {
			t.Fatal("system-prompt session grew an instructions preamble")
		}
	})
}

// U8 (F): the turn sink emits the four exact notice texts, one per
// (compactionId, status) pair.
func TestCompactionNotices(t *testing.T) {
	_, s, h := compactionRig(t)
	notices := noticeSink(s)

	deliverCompaction(h, s.acpID, "c1", "in_progress")
	deliverCompaction(h, s.acpID, "c1", "in_progress")
	deliverCompaction(h, s.acpID, "c1", "completed")
	deliverCompaction(h, s.acpID, "c1", "failed")
	deliverCompaction(h, s.acpID, "c1", "cancelled")
	deliverCompaction(h, s.acpID, "c2", "in_progress")

	want := [][2]string{
		{"Compacting context", "The agent is compacting its context window."},
		{"Context compacted", "The owner profile and standing instructions will be sent again with the next message."},
		{"Context compaction failed", "The agent could not compact its context."},
		{"Context compaction was cancelled.", ""},
		{"Compacting context", "The agent is compacting its context window."},
	}
	got := notices()
	if len(got) != len(want) {
		t.Fatalf("notices = %v, want %d entries", got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("notice %d = %v, want %v", i, got[i], want[i])
		}
	}
}
